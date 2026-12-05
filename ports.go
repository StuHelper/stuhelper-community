package community

import (
	"context"
	"net/http"
)

// Principal identifies an authenticated caller supplied by the host runtime.
// Future phases will alias stuhelper-platform/account.Principal directly once
// shared platform ports are adopted.
type Principal struct {
	Issuer  string
	Subject string
}

// Authorizer abstracts host authentication and action eligibility checks so
// stuhelper-backend does not need per-module error and principal translators.
type Authorizer interface {
	Authenticate(r *http.Request) (Principal, error)
	Authorize(ctx context.Context, principal Principal, action string, schoolID string) error
}

// HostPorts declares the minimal dependencies injected by stuhelper-backend.
// Moderation, media, profile, and reference ports will be added incrementally
// as each feature phase starts.
type HostPorts struct {
	Authorizer Authorizer
}
