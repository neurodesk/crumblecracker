package managed

import (
	"context"
	"errors"
	"testing"

	"github.com/tinyrange/crumblecracker/internal/protocol"
)

type sessionHelper struct {
	closeErr error
}

func (s *sessionHelper) Exec(context.Context, client.ExecRequest) (client.ExecResponse, error) {
	return client.ExecResponse{}, nil
}

func (s *sessionHelper) ExecStream(context.Context, client.ExecRequest, <-chan client.ExecInput, func(client.ExecEvent) error) error {
	return nil
}

func (s *sessionHelper) Flush(context.Context) error { return nil }

func (s *sessionHelper) ConsoleHistory(context.Context) (string, error) { return "", nil }

func (s *sessionHelper) Wait() error { return nil }

func (s *sessionHelper) Close() error { return s.closeErr }

func TestCloseSessionRunsAllCleanupsAndPreservesFirstError(t *testing.T) {
	sessionErr := errors.New("session close failed")
	cleanupErr := errors.New("cleanup failed")

	var ran []string
	err := CloseSession(
		&sessionHelper{closeErr: sessionErr},
		nil,
		func() error {
			ran = append(ran, "first")
			return cleanupErr
		},
		func() error {
			ran = append(ran, "second")
			return nil
		},
	)
	if !errors.Is(err, sessionErr) {
		t.Fatalf("CloseSession error = %v, want %v", err, sessionErr)
	}
	if len(ran) != 2 || ran[0] != "first" || ran[1] != "second" {
		t.Fatalf("cleanups ran = %v, want [first second]", ran)
	}

	// When session.Close succeeds, the first cleanup error is returned while later cleanups still run.
	ran = nil
	secondErr := errors.New("second cleanup failed")
	err = CloseSession(
		&sessionHelper{},
		func() error {
			ran = append(ran, "first")
			return cleanupErr
		},
		func() error {
			ran = append(ran, "second")
			return secondErr
		},
	)
	if !errors.Is(err, cleanupErr) {
		t.Fatalf("CloseSession cleanup error = %v, want %v", err, cleanupErr)
	}
	if len(ran) != 2 || ran[0] != "first" || ran[1] != "second" {
		t.Fatalf("cleanups ran = %v, want [first second]", ran)
	}
}

func TestCloseSessionWithNetwork(t *testing.T) {
	network := &networkCloserHelper{}
	if err := CloseSessionWithNetwork(nil, network); err != nil {
		t.Fatalf("close nil session with network: %v", err)
	}
	if network.closes != 1 {
		t.Fatalf("network closes = %d, want 1", network.closes)
	}

	network = &networkCloserHelper{}
	if err := CloseSessionWithNetwork(&sessionHelper{}, network); err != nil {
		t.Fatalf("close session with network: %v", err)
	}
	if network.closes != 1 {
		t.Fatalf("network closes with session = %d, want 1", network.closes)
	}
}

type networkCloserHelper struct {
	closes int
}

func (n *networkCloserHelper) Close() error {
	n.closes++
	return nil
}
