package sqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestAsyncHookBatchesAndDrainsOnClose(t *testing.T) {
	batches := make(chan []HookEvent, 3)
	hook := &batchTestHook{
		BaseHook: BaseHook{
			BeforeFunc: func(ctx context.Context, _ *HookInfo) context.Context {
				return context.WithValue(ctx, asyncTestKey{}, "trace")
			},
			AfterFunc: func(context.Context, *HookInfo) {
				t.Error("batch hook should not receive individual After calls")
			},
		},
		batches: batches,
	}
	db := NewRDBMS(sql.OpenDB(asyncTestConnector{}), UseAsyncHook(hook, AsyncHookConfig{
		QueueCapacity: 3,
		BatchSize:     2,
		FlushInterval: time.Hour,
	}))
	defer db.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	arg := []byte("original")
	if _, err := db.ExecContext(ctx, "first", arg); err != nil {
		t.Fatal(err)
	}
	arg[0] = 'X'
	cancel()
	if _, err := db.ExecContext(t.Context(), "second"); err != nil {
		t.Fatal(err)
	}

	select {
	case batch := <-batches:
		if len(batch) != 2 || batch[0].Info.SQL != "first" || batch[1].Info.SQL != "second" {
			t.Fatalf("unexpected first batch: %+v", batch)
		}
		if got := string(batch[0].Info.Args[0].([]byte)); got != "original" {
			t.Errorf("queued arg = %q, want original", got)
		}
		if ctx := batch[0].Context; ctx.Err() != nil || ctx.Value(asyncTestKey{}) != "trace" {
			t.Errorf("queued context lost trace data or was canceled: %v", ctx)
		}
		if info := batch[0].Info; info.End.Before(info.Start) || info.Rows == nil || *info.Rows != 1 {
			t.Errorf("unexpected completed operation: %+v", info)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("full batch was not dispatched")
	}

	if _, err := db.ExecContext(t.Context(), "last"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case batch := <-batches:
		if len(batch) != 1 || batch[0].Info.SQL != "last" {
			t.Fatalf("unexpected final batch: %+v", batch)
		}
	default:
		t.Fatal("pending event was not drained on close")
	}
}

type batchTestHook struct {
	BaseHook
	batches chan []HookEvent
}

func (h *batchTestHook) AfterBatch(batch []HookEvent) {
	h.batches <- slices.Clone(batch)
}

type asyncTestKey struct{}

type asyncTestConnector struct{}

func (asyncTestConnector) Connect(context.Context) (driver.Conn, error) {
	return asyncTestConn{}, nil
}

func (asyncTestConnector) Driver() driver.Driver { return nil }

type asyncTestConn struct{ driver.Conn }

func (asyncTestConn) Close() error { return nil }

func (asyncTestConn) ExecContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	if ctx.Value(asyncTestKey{}) != "trace" {
		return nil, errors.New("Before context was not passed to the driver")
	}
	return driver.RowsAffected(1), nil
}
