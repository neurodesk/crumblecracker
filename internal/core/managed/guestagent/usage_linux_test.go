//go:build linux

package guestagent

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestUsageFromProcessStateCapturesRealProcessMetrics(t *testing.T) {
	cmd := exec.Command("sh", "-c", ":")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run subprocess: %v", err)
	}
	usage := UsageFromProcessState(cmd.ProcessState, 1500*time.Millisecond)
	if usage == nil {
		t.Fatalf("UsageFromProcessState returned nil")
	}
	if usage.WallSeconds != 1.5 {
		t.Fatalf("wall seconds = %v, want 1.5", usage.WallSeconds)
	}
	if usage.MaxRSSBytes <= 0 {
		t.Fatalf("expected positive MaxRSSBytes from real process, got %d", usage.MaxRSSBytes)
	}
}

func TestProcessExitCodeUsesSignalStatus(t *testing.T) {
	cmd := exec.Command("sh", "-c", "kill -TERM $$")
	err := cmd.Run()
	if err == nil {
		t.Fatalf("signaled command unexpectedly succeeded")
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("command error = %T %v, want ExitError", err, err)
	}
	got := ProcessExitCode(cmd.ProcessState, exitErr.ExitCode())
	want := 128 + int(syscall.SIGTERM)
	if got != want {
		t.Fatalf("ProcessExitCode = %d, want %d", got, want)
	}
}
