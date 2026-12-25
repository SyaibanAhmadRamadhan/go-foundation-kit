package timing

import (
	"context"
	"maps"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Log writes the recorded phases and counters through the configured logger.
// It adds total_ms, durations_ms, and counts to the event. Optional callbacks
// can add more fields before the message is sent. A nil recorder does not log.
func (r *Recorder) Log(ctx context.Context, level zerolog.Level, message string, fields ...func(*zerolog.Event)) {
	if r == nil {
		return
	}
	total := r.Elapsed()
	var event *zerolog.Event
	switch level {
	case zerolog.FatalLevel:
		event = log.Fatal()
	case zerolog.PanicLevel:
		event = log.Panic()
	case zerolog.TraceLevel, zerolog.DebugLevel, zerolog.InfoLevel, zerolog.WarnLevel, zerolog.ErrorLevel:
		event = log.WithLevel(level)
	default:
		event = log.Info()
	}
	event.Ctx(ctx)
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
