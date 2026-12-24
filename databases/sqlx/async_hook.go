package sqlx

import (
	"context"
	"fmt"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/databases/internal/asynchook"
)

// AsyncHookConfig controls background delivery for a hook's After events.
// Non-positive values use the defaults.
type AsyncHookConfig struct {
	QueueCapacity int           // Default: 1024 events.
	BatchSize     int           // Default: 64 events.
	FlushInterval time.Duration // Default: 100 ms.
}

// HookEvent is a completed operation and its context. The context retains
// values for tracing and logging, but has no cancellation or deadline.
// Args are copied, including byte slices; other reference values must be
// safe to read after the database operation returns.
type HookEvent struct {
	Context context.Context
	Info    HookInfo
}

// BatchDBHook receives a whole batch in place of individual After calls
// when registered with UseAsyncHook. The batch slice is valid until AfterBatch returns.
type BatchDBHook interface {
	DBHook
	AfterBatch([]HookEvent)
}

// UseAsyncHook registers a hook whose Before runs inline and whose After runs
// on a worker. When the queue is full, new events are dropped and counted.
// Close the RDBMS to drain accepted events and stop the worker. Callbacks must
// return before Close can finish.
func UseAsyncHook(hook DBHook, cfg AsyncHookConfig) Option {
	if hook == nil {
		return UseHook()
	}
	return optFunc(func(rc *rdbmsConfig) {
		var afterBatch func([]HookEvent)
		if batchHook, ok := hook.(BatchDBHook); ok {
			afterBatch = batchHook.AfterBatch
		}
		queue := asynchook.New(
			fmt.Sprintf("sqlx async hook (%T)", hook),
			asynchook.Config(cfg),
			func(event HookEvent) { hook.After(event.Context, &event.Info) },
			afterBatch,
		)
		rc.hooks = append(rc.hooks, &asyncHook{DBHook: hook, queue: queue})
	})
}

type asyncHook struct {
	DBHook
	queue *asynchook.Queue[HookEvent]
}

func (h *asyncHook) After(ctx context.Context, info *HookInfo) {
	event := HookEvent{
		Context: context.WithoutCancel(ctx),
		Info:    *info,
	}
	event.Info.Args = asynchook.CloneArgs(info.Args)
	if info.Rows != nil {
		rows := *info.Rows
		event.Info.Rows = &rows
	}
	if info.CacheHit != nil {
		cacheHit := *info.CacheHit
		event.Info.CacheHit = &cacheHit
	}

	h.queue.Enqueue(event)
}
