package httpapi_test

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/httpapi"
	"github.com/StuHelper/stuhelper-community/posts"
)

type qrFixture struct {
	posts.Repository
	community.ProfilePort
	community.MediaPort
	community.ModerationPort
	community.ReferencePort
	payload string
	portErr error
	decoded bool
}

func (*qrFixture) Authenticate(r *http.Request) (community.Principal, error) {
	if r.Header.Get("Authorization") != "Bearer fixture" {
		return community.Principal{}, community.ErrUnauthenticated
	}
	return community.Principal{Issuer: "fixture", Subject: "fixture-user"}, nil
}

func (*qrFixture) Authorize(_ context.Context, actor community.Principal, action, school string) error {
	if actor.Subject != "fixture-user" || action != community.Write || school != "fixture-school" {
		return community.ErrForbidden
	}
	return nil
}

func (f *qrFixture) DecodeQRCode(_ context.Context, _ []byte, _ string) (string, bool, error) {
	f.decoded = true
	return f.payload, f.payload != "", f.portErr
}

type failingQRBody struct{}

func (failingQRBody) Read([]byte) (int, error) { return 0, errors.New("synthetic read error") }

func TestDecodeBoyaQRCodeHTTP(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\n"
	const school = "fixture-school"
	for _, tc := range []struct {
		name, school, media, input string
		anonymous, noDecoder       bool
		badRead                    bool
		payload                    string
		portErr                    error
		status                     int
		want                       string
		decoded                    bool
	}{
		{name: "login required", anonymous: true, status: 401, want: "community_unauthenticated"},
		{name: "school access", school: "other-school", media: "image/png", input: png, status: 403, want: "community_forbidden"},
		{name: "unsupported media", media: "text/plain", input: png, status: 400, want: "community_invalid_input"},
		{name: "malformed media", media: "image/png; broken", input: png, status: 400, want: "community_invalid_input"},
		{name: "unsupported magic", media: "image/png", input: "GIFfake", status: 400, want: "community_invalid_input"},
		{name: "empty body", media: "image/png", status: 400, want: "community_invalid_input"},
		{name: "one byte over limit", media: "image/png", input: png + strings.Repeat("0", (2<<20)+1-len(png)), status: 400, want: "community_invalid_input"},
		{name: "body beyond read bound", media: "image/png", input: png + strings.Repeat("0", 2<<20), status: 400, want: "community_invalid_input"},
		{name: "read failure", media: "image/png", badRead: true, status: 400, want: "community_invalid_input"},
		{name: "decoder unavailable", media: "image/png", input: png, noDecoder: true, status: 503, want: "community_unavailable"},
		{name: "rate limited", media: "image/png", input: png, portErr: community.ErrRateLimited, status: 429, want: "community_rate_limited", decoded: true},
		{name: "matched at size limit", media: "application/octet-stream", input: png + strings.Repeat("0", (2<<20)-len(png)), payload: " fixture-code ", status: 200, want: `{"matched":true,"qr_payload":"fixture-code"}`, decoded: true},
		{name: "dangerous payload omitted", media: "image/png; fixture=value", input: png, payload: "javascript:alert(1)", status: 200, want: `{"matched":false}`, decoded: true},
		{name: "unmatched", media: "image/png", input: png, status: 200, want: `{"matched":false}`, decoded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &qrFixture{payload: tc.payload, portErr: tc.portErr}
			ports := community.HostPorts{Authorizer: fixture, Profiles: fixture, Media: fixture, Moderation: fixture, References: fixture}
			if !tc.noDecoder {
				ports.QrDecoder = fixture
			}
			service, err := posts.New(fixture, ports)
			if err != nil {
				t.Fatal(err)
			}
			var body io.Reader = strings.NewReader(tc.input)
			if tc.badRead {
				body = failingQRBody{}
			}
			req := httptest.NewRequest(http.MethodPost, httpapi.Prefix+"/boya/qr-decode?school_id="+cmp.Or(tc.school, school), body)
			req.Header.Set("Content-Type", tc.media)
			if !tc.anonymous {
				req.Header.Set("Authorization", "Bearer fixture")
			}
			rec := httptest.NewRecorder()
			httpapi.New(service, fixture).ServeHTTP(rec, req)
			if rec.Code != tc.status || fixture.decoded != tc.decoded || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d, decoded=%v, headers=%v, body=%s", rec.Code, fixture.decoded, rec.Header(), rec.Body.String())
			}
			if tc.status == 200 {
				if strings.TrimSpace(rec.Body.String()) != tc.want {
					t.Fatalf("response = %s", rec.Body.String())
				}
			} else if rec.Header().Get("Content-Type") != "application/problem+json" ||
				!strings.Contains(rec.Body.String(), `"code":"`+tc.want+`"`) {
				t.Fatalf("problem response = %s", rec.Body.String())
			}
		})
	}
}
