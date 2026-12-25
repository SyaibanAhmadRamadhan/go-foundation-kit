// Package timing records elapsed time and counters for debugging an operation.
package timing

import (
	"sync"
	"time"
)

// Recorder measures named phases and counters for one operation. It is safe
// to use from multiple goroutines. A nil recorder disables measurements.
type Recorder struct {
	startedAt time.Time
	mu        sync.Mutex
	durations map[string]time.Duration
	counts    map[string]int64
}

// Start creates a recorder and starts its total elapsed timer.
func Start() *Recorder {
	return &Recorder{startedAt: time.Now()}
}

// Span measures one occurrence of a named phase. Stop it once the phase
// finishes. A span should not be copied or stopped concurrently.
type Span struct {
	recorder  *Recorder
	name      string
	startedAt time.Time
}

// Begin starts measuring a named phase. Phases may overlap or be nested.
func (r *Recorder) Begin(name string) Span {
	if r == nil {
		return Span{}
	}
	return Span{recorder: r, name: name, startedAt: time.Now()}
}

// Stop adds the elapsed time to the named phase. Repeated calls on the same
// span do nothing, so Stop can be both deferred and called explicitly.
func (s *Span) Stop() {
	r := s.recorder
	if r == nil {
		return
	}
	elapsed := time.Since(s.startedAt)
	s.recorder = nil

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.durations == nil {
		r.durations = make(map[string]time.Duration)
	}
	r.durations[s.name] += elapsed
}

// Duration returns the accumulated duration of completed spans with this name.
func (r *Recorder) Duration(name string) time.Duration {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.durations[name]
}

// AddCount adds to a named counter, for example the number of bytes read.
func (r *Recorder) AddCount(name string, delta int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.counts == nil {
		r.counts = make(map[string]int64)
	}
	r.counts[name] += delta
}

// Count returns the current value of a named counter.
func (r *Recorder) Count(name string) int64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[name]
}

// Elapsed returns the time since Start, independent of the sum of the phases.
func (r *Recorder) Elapsed() time.Duration {
	if r == nil || r.startedAt.IsZero() {
		return 0
	}
	return time.Since(r.startedAt)
}
