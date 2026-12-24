package pgxx

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestAsyncHookFlushesThroughPoolCleanup(t *testing.T) {
	events := make(chan HookEvent, 1)
	db, cleanup, err := NewRDBMS("postgres://localhost/db?pool_min_conns=0",
		UseAsyncHook(BaseHook{
			BeforeFunc: func(ctx context.Context, _ *HookInfo) context.Context {
				return context.WithValue(ctx, asyncTestKey{}, "trace")
			},
			AfterFunc: func(ctx context.Context, info *HookInfo) {
				events <- HookEvent{Context: ctx, Info: *info}
			},
		}, AsyncHookConfig{BatchSize: 2, FlushInterval: time.Hour}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	db.queryExecutor = asyncTestExecutor{}

	arg := []byte("original")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := db.Exec(ctx, "insert", arg); err != nil {
		t.Fatal(err)
	}
	cancel()
	arg[0] = 'X'

	select {
	case <-events:
		t.Fatal("partial batch was dispatched before cleanup")
	default:
	}
	cleanup()

	select {
	case event := <-events:
		if event.Context.Err() != nil || event.Context.Value(asyncTestKey{}) != "trace" {
			t.Errorf("unexpected event context: %v", event.Context)
		}
		if got := string(event.Info.Args[0].([]byte)); got != "original" {
			t.Errorf("queued arg = %q, want original", got)
		}
		if event.Info.Rows == nil || *event.Info.Rows != 1 || event.Info.End.Before(event.Info.Start) {
			t.Errorf("unexpected operation info: %+v", event.Info)
		}
	default:
		t.Fatal("cleanup did not drain the async hook")
	}
}

type asyncTestKey struct{}

type asyncTestExecutor struct{ queryExecutor }

func (asyncTestExecutor) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if ctx.Value(asyncTestKey{}) != "trace" {
		return pgconn.CommandTag{}, errors.New("Before context did not reach Exec")
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}
