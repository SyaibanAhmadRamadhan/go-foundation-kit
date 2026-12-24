package sqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
)

func TestDoTxContextRollsBackWhenBeginAfterHookPanics(t *testing.T) {
	const panicMessage = "begin hook panic"
	tx := &beginTestTx{}
	rawDB := sql.OpenDB(beginTestConnector{tx: tx})
	rawDB.SetMaxOpenConns(1)
	db := NewRDBMS(rawDB, UseHook(BaseHook{
		AfterFunc: func(_ context.Context, info *HookInfo) {
			if info.Op == OpTxBegin {
				panic(panicMessage)
			}
		},
	}))
	defer db.Close()

	func() {
		defer func() {
			if got := recover(); got != panicMessage {
				t.Errorf("got panic %v, want %q", got, panicMessage)
			}
		}()
		_ = db.DoTxContext(t.Context(), nil, func(context.Context, RDBMS) error {
			t.Error("transaction callback ran after the begin hook panicked")
			return nil
		})
	}()

	if !tx.rolledBack {
		t.Error("transaction was not rolled back")
	}
	if got := rawDB.Stats().InUse; got != 0 {
		t.Errorf("in-use connections after rollback = %d, want 0", got)
	}
}

type beginTestConnector struct {
	tx driver.Tx
}

func (c beginTestConnector) Connect(context.Context) (driver.Conn, error) {
	return beginTestConn{tx: c.tx}, nil
}

func (beginTestConnector) Driver() driver.Driver { return nil }

type beginTestConn struct {
	driver.Conn
	tx driver.Tx
}

func (c beginTestConn) Begin() (driver.Tx, error) { return c.tx, nil }

func (beginTestConn) Close() error { return nil }

type beginTestTx struct {
	rolledBack bool
}

func (*beginTestTx) Commit() error { return nil }

func (tx *beginTestTx) Rollback() error {
	tx.rolledBack = true
	return nil
}
