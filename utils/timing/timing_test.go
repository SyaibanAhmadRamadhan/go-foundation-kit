package timing

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestStartContext(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, recorder := StartContext(parent)
	if got := FromContext(ctx); got != recorder {
		t.Fatal("derived context does not carry its recorder")
	}
	if FromContext(parent) != nil {
		t.Fatal("parent context should not have a recorder")
	}
	nested, nestedRecorder := StartContext(ctx)
	if nestedRecorder == recorder || FromContext(nested) != nestedRecorder || FromContext(ctx) != recorder {
		t.Fatal("nested context should have an independent recorder")
	}
	cancel()
	if ctx.Err() != context.Canceled {
		t.Errorf("derived context error = %v, want canceled", ctx.Err())
	}
}

func TestRecorderAccumulatesPhases(t *testing.T) {
	r := Start()
	phase := r.Begin("decode")
	phase.startedAt = time.Now().Add(-time.Millisecond)
	phase.Stop()
	first := r.Duration("decode")
	if first < time.Millisecond {
		t.Fatalf("first decode = %v, want at least 1 ms", first)
	}
	phase.Stop()
	if got := r.Duration("decode"); got != first {
		t.Fatalf("repeated Stop changed duration: %v, want %v", got, first)
	}

	second := r.Begin("decode")
	second.startedAt = time.Now().Add(-time.Millisecond)
	second.Stop()
	if got := r.Duration("decode"); got < first+time.Millisecond {
		t.Errorf("accumulated decode = %v, want at least %v", got, first+time.Millisecond)
	}
	if got := r.Duration("query"); got != 0 {
		t.Errorf("unrecorded query = %v, want 0", got)
	}
	if got := r.Elapsed(); got <= 0 {
		t.Errorf("elapsed = %v, want positive", got)
	}
}

func TestRecorderCanBeDisabled(t *testing.T) {
	var r *Recorder
	phase := r.Begin("query")
	phase.Stop()
	r.AddCount("bytes", 5)
	if r.Duration("query") != 0 || r.Count("bytes") != 0 || r.Elapsed() != 0 {
		t.Fatal("disabled recorder should not collect measurements")
	}
}

func TestRecorderConcurrentPhases(t *testing.T) {
	r := Start()
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			phase := r.Begin("decode")
			r.AddCount("bytes", 10)
			phase.Stop()
		})
	}
	workers.Wait()

	if got := r.Count("bytes"); got != 80 {
		t.Errorf("bytes = %d, want 80", got)
	}
	if got := r.Duration("decode"); got <= 0 {
		t.Errorf("decode duration = %v, want positive", got)
	}
}
