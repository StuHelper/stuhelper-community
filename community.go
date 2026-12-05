// Package community provides the public StuHelper social module covering
// campus wall posts and in-app group chat under one coarse-grained repository.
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
)

// Module holds the assembled community sub-domains (posts and chat) wired
// against narrow host ports so stuhelper-backend stays thin.
type Module struct {
	ports HostPorts
}

// New validates required host dependencies and returns a skeleton Module handle.
func New(ports HostPorts) (*Module, error) {
	if ports.Authorizer == nil {
		return nil, ErrInvalidConfig
	}
	return &Module{ports: ports}, nil
}

// Ports returns the configured host ports for internal sub-package wiring.
func (m *Module) Ports() HostPorts {
	return m.ports
}
