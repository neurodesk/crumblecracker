package netstate

import (
	"context"
	"testing"

	"github.com/tinyrange/crumblecracker/internal/protocol"
)

func TestManagedNetworkStatePortForwardRoutingAndFallback(t *testing.T) {
	forward := client.PortForward{HostPort: 8080, GuestPort: 80}

	rt := &recordingRuntime{addr: "10.42.0.2"}
	fb := &recordingFallback{}
	if err := (State{Runtime: rt}).AddPortForwardWithFallback(context.Background(), forward, fb); err != nil {
		t.Fatalf("AddPortForwardWithFallback with runtime: %v", err)
	}
	if len(rt.forwards) != 1 || rt.forwards[0] != forward || len(fb.forwards) != 0 {
		t.Fatalf("runtime/fallback forwards = %+v / %+v, want runtime only", rt.forwards, fb.forwards)
	}

	if err := (State{}).AddPortForwardWithFallback(context.Background(), forward, fb); err != nil {
		t.Fatalf("AddPortForwardWithFallback without runtime: %v", err)
	}
	if len(fb.forwards) != 1 || fb.forwards[0] != forward {
		t.Fatalf("fallback forwards = %+v, want %+v", fb.forwards, forward)
	}

	if err := (State{}).AddPortForwardWithFallback(context.Background(), forward, nil); err == nil {
		t.Fatal("AddPortForwardWithFallback succeeded with neither runtime nor fallback")
	}

	if got := (State{Runtime: rt, IPv4Addr: "   "}).IPv4(); got != "10.42.0.2" {
		t.Fatalf("whitespace IPv4Addr = %q, want runtime fallback 10.42.0.2", got)
	}
	if got := (State{Runtime: rt, IPv4Addr: "10.42.0.99"}).IPv4(); got != "10.42.0.99" {
		t.Fatalf("explicit IPv4Addr = %q, want 10.42.0.99", got)
	}
}

type recordingRuntime struct {
	addr     string
	forwards []client.PortForward
}

func (r *recordingRuntime) AddPortForward(f client.PortForward) error {
	r.forwards = append(r.forwards, f)
	return nil
}

func (*recordingRuntime) AllowServiceProxyPort(int) error { return nil }

func (r *recordingRuntime) GuestAddress() string { return r.addr }

type recordingFallback struct {
	forwards []client.PortForward
}

func (f *recordingFallback) AddPortForward(_ context.Context, forward client.PortForward) error {
	f.forwards = append(f.forwards, forward)
	return nil
}
