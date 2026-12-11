package contracts_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/StuHelper/stuhelper-community/contracts"
	"github.com/getkin/kin-openapi/openapi3"
)

func TestBoyaQrDecodeContract(t *testing.T) {
	spec, err := openapi3.NewLoader().LoadFromData(contracts.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	path := spec.Paths.Find("/api/v1/community/boya/qr-decode")
	if path == nil || path.Post == nil {
		t.Fatal("QR decode POST operation is missing")
	}
	op := path.Post
	if op.OperationID != "decodeBoyaQrCode" || len(op.Parameters) != 1 ||
		op.Parameters[0].Ref != "#/components/parameters/SchoolID" ||
		op.Parameters[0].Value.Name != "school_id" || !op.Parameters[0].Value.Required {
		t.Fatal("QR decode operation must require school_id")
	}
	if op.RequestBody == nil || !op.RequestBody.Value.Required || len(op.RequestBody.Value.Content) != 5 {
		t.Fatal("QR decode operation must require one of five binary media types")
	}
	for _, kind := range []string{"application/octet-stream", "image/jpeg", "image/png", "image/webp", "image/gif"} {
		media := op.RequestBody.Value.Content[kind]
		if media == nil || !media.Schema.Value.Type.Is("string") || media.Schema.Value.Format != "binary" {
			t.Fatalf("invalid binary request schema for %s", kind)
		}
	}
	for _, status := range []int{400, 401, 403, 429, 503} {
		res := op.Responses.Status(status)
		if res == nil || res.Ref == "" || res.Value.Content["application/problem+json"].Schema.Ref != "#/components/schemas/Problem" {
			t.Fatalf("HTTP %d must reference a Problem response", status)
		}
	}
	result := op.Responses.Status(http.StatusOK).Value.Content["application/json"].Schema
	if result.Ref != "#/components/schemas/BoyaQrDecodeResult" {
		t.Fatalf("unexpected response schema: %s", result.Ref)
	}
	for _, tc := range []struct {
		name  string
		body  map[string]any
		valid bool
	}{
		{"matched", map[string]any{"matched": true, "qr_payload": "fixture-code"}, true},
		{"unmatched", map[string]any{"matched": false}, true},
		{"missing matched", map[string]any{"qr_payload": "fixture-code"}, false},
		{"invalid matched", map[string]any{"matched": "yes"}, false},
		{"empty payload", map[string]any{"matched": true, "qr_payload": ""}, false},
		{"long payload", map[string]any{"matched": true, "qr_payload": strings.Repeat("x", 2049)}, false},
		{"extra field", map[string]any{"matched": false, "raw": ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := result.Value.VisitJSON(tc.body); (err == nil) != tc.valid {
				t.Fatalf("contract validity, want %v: %v", tc.valid, err)
			}
		})
	}
}

func TestBoyaQrAttachmentContract(t *testing.T) {
	spec, err := openapi3.NewLoader().LoadFromData(contracts.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	for _, schemaName := range []string{"CreateBoyaMaterial", "BoyaMaterial"} {
		t.Run(schemaName, func(t *testing.T) {
			schema := spec.Components.Schemas[schemaName].Value
			qrCode := map[string]any{"qr_payload": "fixture-code"}
			image := map[string]any{"image": "fixture-image"}
			check := func(tags []any, extra map[string]any, valid bool) {
				t.Helper()
				body := map[string]any{"attendance_tags": tags}
				if schemaName == "BoyaMaterial" {
					body["id"], body["school_id"], body["boya_course_id"] = "fixture-material", "fixture-school", "fixture-course"
					body["author"] = map[string]any{"display_name": "合成用户", "anonymous": false, "is_viewer": false}
					body["state"], body["revision"], body["created_at"] = "published", 1, "2026-12-07T00:00:00Z"
				}
				for key, value := range extra {
					body[key] = value
				}
				if err := schema.VisitJSON(body); (err == nil) != valid {
					t.Fatalf("contract result for tags %v, valid %v: %v", tags, valid, err)
				}
			}
			tag := func(method string, stages ...any) map[string]any {
				out := map[string]any{"method": method}
				if stages != nil {
					out["stages"] = stages
				}
				return out
			}
			in := []any{tag("qr", "check_in"), tag("roll_call", "check_out")}
			out := []any{tag("qr", "check_out"), tag("roll_call", "check_in")}
			both := tag("qr", "check_in", "check_out")
			both["has_location"] = true
			check(in, nil, true)
			check(in, map[string]any{"check_in_attachment": qrCode}, true)
			check(in, map[string]any{"check_in_attachment": image}, true)
			check(out, map[string]any{"check_out_attachment": image}, true)
			check([]any{both, tag("roll_call", "check_in")}, map[string]any{"check_in_attachment": qrCode, "check_out_attachment": image}, true)
			check([]any{tag("self", "check_in")}, map[string]any{"check_in_attachment": qrCode}, false)
			check([]any{tag("self", "check_out")}, map[string]any{"check_out_attachment": image}, false)
			check(in, map[string]any{"check_out_attachment": image}, false)
			check(out, map[string]any{"check_in_attachment": image}, false)
			check([]any{tag("qr")}, nil, false)
			check([]any{tag("qr")}, map[string]any{"check_in_attachment": qrCode}, false)
			emptyStages := map[string]any{"method": "qr", "stages": []any{}}
			check([]any{emptyStages}, nil, false)
			check([]any{emptyStages}, map[string]any{"check_out_attachment": image}, false)
			check([]any{map[string]any{"method": "qr", "stages": nil}}, nil, false)
			check([]any{tag("qr", "check_in", "check_in")}, nil, false)
			check([]any{tag("qr", "unknown")}, nil, false)
			check([]any{tag("unknown")}, nil, false)
			check([]any{}, nil, false)
			check(nil, nil, false)
			check([]any{tag("self", "check_in"), tag("qr", "check_in"), tag("signature", "check_in"), tag("roll_call", "check_in"), tag("self", "check_in")}, nil, false)
			check([]any{map[string]any{"method": "self", "stages": []any{"check_in"}, "has_location": false}}, nil, false)
			check([]any{map[string]any{"method": "qr", "stages": []any{"check_in"}, "has_location": nil}}, nil, false)
			check(in, map[string]any{"attendance_methods": []any{"qr"}}, false)
			check(in, map[string]any{"attendance_stages": []any{"check_in"}}, false)
			check(in, map[string]any{"qr_has_location": false}, false)
			check(in, map[string]any{"images": []any{"fixture-image"}}, false)
			check(in, map[string]any{"check_in_attachment": nil}, false)
			for _, field := range []map[string]any{
				{},
				{"qr_payload": "fixture-code", "image": "fixture-image"},
				{"qr_payload": nil},
				{"qr_payload": " JaVaScRiPt:alert(1)"},
				{"qr_payload": "data:fixture"},
				{"qr_payload": "vbscript:fixture"},
				{"qr_payload": "fixture\ncode"},
				{"qr_payload": "   "},
				{"qr_payload": strings.Repeat("x", 2049)},
			} {
				check(in, map[string]any{"check_in_attachment": field}, false)
			}
		})
	}
}
