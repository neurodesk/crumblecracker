package guestinit

import (
	"context"
	"runtime"
	"testing"
)

func TestReleasePayloadIsEmbedded(t *testing.T) {
	arch := runtime.GOARCH
	payload, err := BuildForArch(context.Background(), t.TempDir(), arch)
	if err != nil {
		t.Fatalf("%s: %v", arch, err)
	}
	if err := validateGuestInitPayload(arch, payload); err != nil {
		t.Errorf("%s: %v", arch, err)
	}
}
