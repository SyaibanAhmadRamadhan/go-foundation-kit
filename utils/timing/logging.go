package timing

import (
	"context"
	"maps"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/rs/zerolog"
)

// Log writes the recorded phases and counters through the configured logger.
// It adds total_ms, durations_ms, and counts to the event. Optional callbacks
// can add more fields before the message is sent. A nil recorder does not log.
func (r *Recorder) Log(ctx context.Context, level zerolog.Level, message string, fields ...func(*zerolog.Event)) {
	if r == nil {
		return
	}
	total := r.Elapsed()
	event := observability.LogEvent(ctx, level)
	if !event.Enabled() {
		return
	}

	r.mu.Lock()
	durations := make(map[string]float64, len(r.durations))
	for name, duration := range r.durations {
		durations[name] = float64(duration) / float64(time.Millisecond)
	}
	counts := maps.Clone(r.counts)
	r.mu.Unlock()

	event.Float64("total_ms", float64(total)/float64(time.Millisecond)).
		Interface("durations_ms", durations)
	if len(counts) > 0 {
		event.Interface("counts", counts)
	}
	for _, addFields := range fields {
		if addFields != nil {
			addFields(event)
		}
	}
	event.Msg(message)
}
