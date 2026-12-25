package timing

import "context"

type recorderKey struct{}

// StartContext starts a recorder and stores it in a derived context.
// The parent context is unchanged.
func StartContext(ctx context.Context) (context.Context, *Recorder) {
	recorder := Start()
	return context.WithValue(ctx, recorderKey{}, recorder), recorder
}

// FromContext returns the recorder attached to ctx, or nil if timing is disabled.
func FromContext(ctx context.Context) *Recorder {
	recorder, _ := ctx.Value(recorderKey{}).(*Recorder)
	return recorder
}
