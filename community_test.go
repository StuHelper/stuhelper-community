package community_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/StuHelper/stuhelper-community"
)

type stubAuthorizer struct{}

func (stubAuthorizer) Authenticate(*http.Request) (community.Principal, error) {
	return community.Principal{Issuer: "test", Subject: "user-1"}, nil
}

func (stubAuthorizer) Authorize(context.Context, community.Principal, string, string) error {
	return nil
}

func TestNewValidatesRequiredPorts(t *testing.T) {
	if _, err := community.New(community.HostPorts{}); !errors.Is(err, community.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
	mod, err := community.New(community.HostPorts{Authorizer: stubAuthorizer{}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mod.Ports().Authorizer == nil {
		t.Fatal("expected Authorizer to be retained")
	}
}
