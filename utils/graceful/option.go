package graceful

import (
	"errors"
	"os"
	"slices"
	"time"
)

type config struct {
	timeout time.Duration
	signals []os.Signal
}

type Option func(*config)

// Configure sets the options before the first resource is registered or
// shutdown starts.
func Configure(options ...Option) error {
	return defaultManager.configure(options...)
}

func (m *manager) configure(options ...Option) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.signals != nil || m.shuttingDown {
		return errors.New("graceful: already started")
	}

	cfg := m.cfg
	for _, option := range options {
		if option == nil {
			return errors.New("graceful: nil option")
		}
		option(&cfg)
	}
	if cfg.timeout <= 0 {
		return errors.New("graceful: timeout must be positive")
	}
	if len(cfg.signals) == 0 {
		return errors.New("graceful: at least one signal is required")
	}
	for _, sig := range cfg.signals {
		if sig == nil {
			return errors.New("graceful: nil signal")
		}
	}
	m.cfg = cfg
	return nil
}

func WithTimeout(timeout time.Duration) Option {
	return func(cfg *config) {
		cfg.timeout = timeout
	}
}

func WithSignals(signals ...os.Signal) Option {
	signals = slices.Clone(signals)
	return func(cfg *config) {
		cfg.signals = signals
	}
}
