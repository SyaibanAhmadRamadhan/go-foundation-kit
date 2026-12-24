package asynchook

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Config controls background hook delivery. Non-positive values use the defaults.
type Config struct {
	QueueCapacity int           // Default: 1024 events.
	BatchSize     int           // Default: 64 events.
	FlushInterval time.Duration // Default: 100 ms.
}

// Queue delivers hook events on one worker and drops new events when full.
type Queue[T any] struct {
	name       string
	after      func(T)
	afterBatch func([]T)
	events     chan T
	done       chan struct{}
	mu         sync.RWMutex
	closed     bool
	dropped    atomic.Uint64
}

// New starts a worker. If afterBatch is set, it replaces individual after calls.
func New[T any](name string, cfg Config, after func(T), afterBatch func([]T)) *Queue[T] {
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = 1024
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 64
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 100 * time.Millisecond
	}
	q := &Queue[T]{
		name:       name,
		after:      after,
		afterBatch: afterBatch,
		events:     make(chan T, cfg.QueueCapacity),
		done:       make(chan struct{}),
	}
	go q.run(cfg)
	return q
}

func (q *Queue[T]) Enqueue(event T) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.closed {
		return
	}
	select {
	case q.events <- event:
	default:
		q.dropped.Add(1)
	}
}

func (q *Queue[T]) Close() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.events)
	}
	q.mu.Unlock()
	<-q.done
}

func (q *Queue[T]) run(cfg Config) {
	defer close(q.done)
	ticker := time.NewTicker(cfg.FlushInterval)
	defer ticker.Stop()

	var batch []T
	flush := func() {
		q.flush(batch)
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case event, ok := <-q.events:
			if !ok {
				flush()
				return
			}
			batch = append(batch, event)
			if len(batch) >= cfg.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (q *Queue[T]) flush(batch []T) {
	if dropped := q.dropped.Swap(0); dropped > 0 {
		fmt.Fprintf(os.Stderr, "%s: queue full, dropped %d events\n", q.name, dropped)
	}
	if len(batch) == 0 {
		return
	}
	if q.afterBatch != nil {
		q.call(func() { q.afterBatch(batch) })
		return
	}
	for _, event := range batch {
		q.call(func() { q.after(event) })
	}
}

func (q *Queue[T]) call(callback func()) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(os.Stderr, "%s: callback panicked: %v\n", q.name, p)
		}
	}()
	callback()
}

// CloneArgs copies the argument list and byte slices for background delivery.
func CloneArgs(args []any) []any {
	args = slices.Clone(args)
	for i, arg := range args {
		switch value := arg.(type) {
		case []byte:
			args[i] = slices.Clone(value)
		case sql.RawBytes:
			args[i] = slices.Clone(value)
		}
	}
	return args
}
