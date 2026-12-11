package community_test

import (
	"errors"
	"testing"

	"github.com/StuHelper/stuhelper-community"
)

func TestValidatesRequiredPorts(t *testing.T) {
	if err := (community.HostPorts{}).Validate(); !errors.Is(err, community.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}
