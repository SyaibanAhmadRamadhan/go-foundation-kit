package graceful

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/internal/locallog"
)

// CloseFunc releases a resource and should stop when its context is canceled.
// It must not wait for the shutdown that is running it.
type CloseFunc func(context.Context) error

type closeResource struct {
	name string
	fn   CloseFunc
}

type manager struct {
	mu           sync.Mutex
	cfg          config
	resources    []closeResource
	signals      chan os.Signal
	shuttingDown bool
	done         chan struct{}
	err          error // Read after done is closed.
}

var defaultManager = newManager()

func newManager() *manager {
	return &manager{
		cfg: config{
			timeout: 30 * time.Second,
			signals: []os.Signal{syscall.SIGINT, syscall.SIGTERM},
		},
		done: make(chan struct{}),
	}
}

// RegisterCloseResource registers cleanup in reverse registration order and
// starts the signal listener on the first registration.
func RegisterCloseResource(name string, fn CloseFunc) error {
	return defaultManager.register(name, fn)
}

func (m *manager) register(name string, fn CloseFunc) error {
	if fn == nil {
		return fmt.Errorf("graceful: resource %q has no close function", name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.shuttingDown {
		return errors.New("graceful: shutdown already started")
	}
	m.resources = append(m.resources, closeResource{name: name, fn: fn})
	if m.signals == nil {
		m.signals = make(chan os.Signal, 1)
		signal.Notify(m.signals, m.cfg.signals...)
		go m.listen(m.signals)
	}
	return nil
}

func (m *manager) listen(signals <-chan os.Signal) {
	select {
	case sig := <-signals:
		logger := locallog.New()
		if err := m.shutdown(); err != nil {
			logger.Error().Str("signal", sig.String()).Err(err).Msg("Graceful shutdown completed with errors")
		} else {
			logger.Info().Str("signal", sig.String()).Msg("Graceful shutdown completed")
		}
	case <-m.done:
	}
}

func (m *manager) shutdown() error {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return m.wait()
	}
	m.shuttingDown = true
	items := m.resources
	m.resources = nil
	timeout := m.cfg.timeout
	signals := m.signals
	m.mu.Unlock()

	if signals != nil {
		// Stop intercepting signals before waiting for cleanup.
		signal.Stop(signals)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	m.err = closeAll(ctx, items)
	close(m.done)
	return m.err
}

func closeAll(ctx context.Context, items []closeResource) error {
	var errs []error
	for i, item := range slices.Backward(items) {
		if err := ctx.Err(); err != nil {
			errs = append(errs, fmt.Errorf("graceful: %d resource(s) not closed: %w", i+1, err))
			break
		}

		resource := item
		result := make(chan error, 1)
		go func() {
			result <- closeOne(ctx, resource)
		}()
		select {
		case err := <-result:
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", resource.name, err))
			}
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("%s: %w (%d remaining resource(s) skipped)", resource.name, ctx.Err(), i))
			return errors.Join(errs...)
		}
	}
	return errors.Join(errs...)
}

func closeOne(ctx context.Context, resource closeResource) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("close panicked: %v", p)
		}
	}()
	return resource.fn(ctx)
}

// Done is closed when shutdown finishes or reaches its deadline.
func Done() <-chan struct{} {
	return defaultManager.done
}

// Wait waits for shutdown and returns its result.
func Wait() error {
	return defaultManager.wait()
}

func (m *manager) wait() error {
	<-m.done
	return m.err
}

// TriggerShutdown starts shutdown and returns its result. Concurrent callers
// receive the same result. If a callback outlives the deadline, shutdown stops
// waiting for it and skips the remaining callbacks.
func TriggerShutdown() error {
	return defaultManager.shutdown()
}

// TriggerShutdownAndExit exits with status 1 if shutdown fails, or 0 otherwise.
func TriggerShutdownAndExit() {
	if err := TriggerShutdown(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
