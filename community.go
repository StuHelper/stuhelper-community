// Package community provides the public StuHelper social module covering
// campus community posts, mutual aid, Boya course materials, and in-app chat.
package community

import "errors"

const (
	// ModuleID identifies this module in platform manifests and host assembly.
	ModuleID = "community"
	// APIVersion is the major contract version exposed by this module.
	APIVersion = 1
)

var (
	// ErrNotImplemented indicates a planned module capability whose business
	// implementation has not started yet.
	ErrNotImplemented = errors.New("community: not implemented")
	// ErrInvalidConfig indicates missing required host ports during assembly.
	ErrInvalidConfig = errors.New("community: invalid configuration")
	// ErrInput indicates invalid client parameters or payload fields.
	ErrInput = errors.New("community: invalid input")
	// ErrBlocked indicates content rejected by moderation screening.
	ErrBlocked = errors.New("community: content blocked")
	// ErrUnauthenticated indicates missing or invalid caller identity.
	ErrUnauthenticated = errors.New("community: unauthenticated")
	// ErrForbidden indicates insufficient capability or school scope.
	ErrForbidden = errors.New("community: forbidden")
	// ErrNotFound indicates a missing, deleted, or invisible resource.
	ErrNotFound = errors.New("community: not found")
	// ErrConflict indicates stale revision, invalid transition, or idempotency mismatch.
	ErrConflict = errors.New("community: conflict")
	// ErrRateLimited indicates caller exceeded a configured rate limit.
	ErrRateLimited = errors.New("community: rate limited")
	// ErrUnavailable indicates a required backing dependency is unavailable.
	ErrUnavailable = errors.New("community: unavailable")
)

// Module holds the assembled community sub-domains wired against narrow host ports.
type Module struct {
	ports HostPorts
}

// New validates required host dependencies and returns a Module handle.
func New(ports HostPorts) (*Module, error) {
	if err := ports.Validate(); err != nil {
		return nil, err
	}
	return &Module{ports: ports}, nil
}

// Ports returns the configured host ports for internal sub-package wiring.
func (m *Module) Ports() HostPorts {
	return m.ports
}
