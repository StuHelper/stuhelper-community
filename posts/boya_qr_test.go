package posts

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/StuHelper/stuhelper-community"
)

type qrAuthorizer struct {
	community.Authorizer
	authorize func(community.Principal, string, string) error
}

func (a qrAuthorizer) Authorize(_ context.Context, actor community.Principal, action, school string) error {
	return a.authorize(actor, action, school)
}

type qrDecodeFunc func([]byte, string) (string, bool, error)

func (f qrDecodeFunc) DecodeQRCode(_ context.Context, image []byte, kind string) (string, bool, error) {
	return f(image, kind)
}

func TestDecodeBoyaQRCode(t *testing.T) {
	const school = "fixture-school"
	actor := community.Principal{Issuer: "fixture", Subject: "fixture-user"}
	png := []byte("\x89PNG\r\n\x1a\n")
	const limit = 2 << 20
	maxPNG := make([]byte, limit)
	copy(maxPNG, png)
	overSize := append(bytes.Clone(maxPNG), 0)
	upstream := errors.New("synthetic decoder error")
	for _, tc := range []struct {
		name       string
		image      []byte
		authErr    error
		noDecoder  bool
		payload    string
		matched    bool
		portErr    error
		wantErr    error
		wantDecode bool
		want       string
	}{
		{name: "school denied before image checks", authErr: community.ErrForbidden, wantErr: community.ErrForbidden},
		{name: "empty image", wantErr: community.ErrInput},
		{name: "oversized image", image: overSize, wantErr: community.ErrInput},
		{name: "fake PNG", image: []byte("<svg/>"), wantErr: community.ErrInput},
		{name: "decoder absent", image: png, noDecoder: true, wantErr: community.ErrUnavailable},
		{name: "decoder error", image: png, portErr: upstream, wantErr: upstream, wantDecode: true},
		{name: "not recognized", image: png, payload: "ignored", wantDecode: true},
		{name: "cleaned payload at image size limit", image: maxPNG, payload: "  fixture-code  ", matched: true, wantDecode: true, want: "fixture-code"},
		{name: "dangerous javascript", image: png, payload: " JaVaScRiPt:alert(1) ", matched: true, wantDecode: true},
		{name: "dangerous data", image: png, payload: "data:text/html,fixture", matched: true, wantDecode: true},
		{name: "dangerous vbscript", image: png, payload: "vbscript:fixture", matched: true, wantDecode: true},
		{name: "control before trimming", image: png, payload: "\tfixture", matched: true, wantDecode: true},
		{name: "C1 control", image: png, payload: "fixture\u0080code", matched: true, wantDecode: true},
		{name: "invalid UTF-8", image: png, payload: "fixture\xff", matched: true, wantDecode: true},
		{name: "payload exceeds byte limit", image: png, payload: strings.Repeat("码", 683), matched: true, wantDecode: true},
		{name: "blank payload", image: png, payload: "   ", matched: true, wantDecode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authorized, decoded := false, false
			service := Service{host: community.HostPorts{Authorizer: qrAuthorizer{authorize: func(got community.Principal, action, scope string) error {
				if got != actor || action != community.Write || scope != school {
					t.Fatalf("authorization = %+v, %s, %s", got, action, scope)
				}
				authorized = true
				return tc.authErr
			}}}}
			if !tc.noDecoder {
				service.host.QrDecoder = qrDecodeFunc(func(image []byte, kind string) (string, bool, error) {
					if !authorized || kind != "image/png" || !bytes.Equal(image, tc.image) {
						t.Fatalf("incorrect decoder call: authorized=%v, type=%q, size=%d", authorized, kind, len(image))
					}
					decoded = true
					return tc.payload, tc.matched, tc.portErr
				})
			}
			result, err := service.DecodeBoyaQRCode(t.Context(), actor, school, tc.image, "image/jpeg")
			if !errors.Is(err, tc.wantErr) || !authorized || decoded != tc.wantDecode ||
				result.Matched != (tc.want != "") || value(result.QrPayload) != tc.want ||
				(result.QrPayload != nil) != result.Matched {
				t.Fatalf("result=%+v, err=%v, authorized=%v, decoded=%v", result, err, authorized, decoded)
			}
		})
	}
}

func TestDecodeBoyaQRCodeAllowsImageMagic(t *testing.T) {
	actor := community.Principal{Issuer: "fixture", Subject: "fixture-user"}
	for kind, magic := range map[string]string{
		"image/jpeg": "\xff\xd8\xff",
		"image/png":  "\x89PNG\r\n\x1a\n",
		"image/webp": "RIFF\x00\x00\x00\x00WEBPVP8 ",
		"image/gif":  "GIF89a",
	} {
		t.Run(kind, func(t *testing.T) {
			service := Service{host: community.HostPorts{
				Authorizer: qrAuthorizer{authorize: func(community.Principal, string, string) error { return nil }},
				QrDecoder: qrDecodeFunc(func(image []byte, detected string) (string, bool, error) {
					if detected != kind || string(image) != magic {
						t.Fatalf("decoded %q as %s, want %s", image, detected, kind)
					}
					return "fixture", true, nil
				}),
			}}
			result, err := service.DecodeBoyaQRCode(t.Context(), actor, "fixture-school", []byte(magic), "application/octet-stream")
			if err != nil || !result.Matched {
				t.Fatalf("image type %s: result=%+v, err=%v (magic detected as %s)", kind, result, err, http.DetectContentType([]byte(magic)))
			}
		})
	}
}
