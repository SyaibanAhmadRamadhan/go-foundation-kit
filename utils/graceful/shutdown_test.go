package graceful

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestShutdownClosesInReverseOrderAndContinuesAfterFailure(t *testing.T) {
	m := newManager()
	closeErr := errors.New("close failed")
	var order []string
	for _, name := range []string{"database", "worker", "server"} {
		err := m.register(name, func(context.Context) error {
			order = append(order, name)
			switch name {
			case "server":
				return closeErr
			case "worker":
				panic("worker panic")
			default:
				return nil
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	err := m.shutdown()
	if err == nil || !errors.Is(err, closeErr) || !strings.Contains(err.Error(), "worker: close panicked") {
		t.Fatalf("shutdown error = %v, want close failure and panic", err)
	}
	if got := m.wait(); got != err {
		t.Errorf("wait error = %v, want the shutdown result", got)
	}
	if got := m.shutdown(); got != err {
		t.Errorf("repeated shutdown error = %v, want the first result", got)
	}
	if want := []string{"server", "worker", "database"}; !slices.Equal(order, want) {
		t.Errorf("close order = %v, want %v", order, want)
	}
}

func TestShutdownDeadlineSkipsRemainingResources(t *testing.T) {
	m := newManager()
	if err := m.configure(WithTimeout(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var databaseClosed atomic.Bool
	if err := m.register("database", func(context.Context) error {
		databaseClosed.Store(true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	if err := m.register("blocked worker", func(context.Context) error {
		close(entered)
		<-release
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 2)
	go func() { result <- m.shutdown() }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker callback never started")
	}
	if err := m.register("late resource", func(context.Context) error { return nil }); err == nil {
		t.Error("registration succeeded during shutdown")
	}
	go func() { result <- m.shutdown() }()

	for range 2 {
		select {
		case err := <-result:
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "blocked worker") {
				t.Fatalf("shutdown error = %v, want deadline for blocked worker", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("shutdown did not stop waiting at its deadline")
		}
	}
	if databaseClosed.Load() {
		t.Error("database was closed while the worker was still running")
	}
}

func TestSignalTriggersShutdown(t *testing.T) {
	m := newManager()
	if err := m.configure(WithSignals()); err == nil {
		t.Fatal("empty signal list was accepted")
	}
	if err := m.configure(WithSignals(syscall.SIGTERM)); err != nil {
		t.Fatal(err)
	}
	closed := false
	if err := m.register("resource", func(context.Context) error {
		closed = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.configure(WithTimeout(time.Second)); err == nil {
		t.Error("configuration changed after the listener started")
	}

	m.signals <- syscall.SIGTERM
	select {
	case <-m.done:
		if err := m.wait(); err != nil || !closed {
			t.Errorf("signal shutdown = (%v, closed=%t), want successful cleanup", err, closed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("signal did not finish shutdown")
	}
}

func TestTriggerShutdownAndExit(t *testing.T) {
	const childMode = "GRACEFUL_TEST_EXIT"
	switch os.Getenv(childMode) {
	case "success":
		TriggerShutdownAndExit()
	case "failure":
		if err := RegisterCloseResource("resource", func(context.Context) error {
			return errors.New("test close failure")
		}); err != nil {
			t.Fatal(err)
		}
		TriggerShutdownAndExit()
	}

	for _, tc := range []struct {
		mode string
		code int
	}{{"success", 0}, {"failure", 1}} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTriggerShutdownAndExit$")
			cmd.Env = append(os.Environ(), childMode+"="+tc.mode)
			output, err := cmd.CombinedOutput()
			if got := cmd.ProcessState.ExitCode(); got != tc.code {
				t.Errorf("exit code = %d, want %d (error: %v, output: %s)", got, tc.code, err, output)
			}
		})
	}
}
