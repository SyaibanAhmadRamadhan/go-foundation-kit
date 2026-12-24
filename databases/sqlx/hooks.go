//go:generate go tool mockgen -destination=../../.mocking/sqlx_mock/sqlx_hook_mock.go -package=sqlx_mock . DBHook
package sqlx

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SyaibanAhmadRamadhan/go-foundation-kit/observability"
	"github.com/rs/zerolog"
)

// Op represents the type of database operation being executed.
// This can be used by hooks to differentiate logging or metrics by operation type.
type Op string

// Possible Op values for different SQL operations.
const (
	OpQuery      Op = "query"       // Query returning multiple rows
	OpQueryRow   Op = "query_row"   // Query returning a single row
	OpExec       Op = "exec"        // Executing a statement without returning rows
	OpPrepare    Op = "prepare"     // Preparing a SQL statement
	OpTxBegin    Op = "tx_begin"    // Beginning a transaction
	OpTxCommit   Op = "tx_commit"   // Committing a transaction
	OpTxRollback Op = "tx_rollback" // Rolling back a transaction
)

// HookInfo contains detailed information about a database operation,
// passed to hooks before and after the operation is executed.
type HookInfo struct {
	Op       Op        // The type of operation (query, exec, prepare, transaction)
	SQL      string    // The SQL query string
	Args     []any     // Query arguments, if any
	InTx     bool      // True if the operation is executed inside a transaction
	Prepared bool      // True if executed using a prepared statement or cache
	CacheHit *bool     // Optional: true if the prepared statement was retrieved from cache, false if newly prepared
	Start    time.Time // Set by the wrapper before Before runs.
	End      time.Time // Set by the wrapper before After runs.
	Err      error     // Any error returned from the operation
	Rows     *int64    // Optional: number of rows affected (Exec) or returned (Query)
}

// DBHook defines the interface for database hooks.
// Hooks can be used for logging, tracing, or metrics collection.
//
// The sequence for hook calls:
//  1. Before(ctx, info) is called before the database operation starts.
//     - Can modify context or enrich HookInfo.
//  2. After(ctx, info) is called after the database operation ends.
//     - Has access to execution results, duration, and any errors.
type DBHook interface {
	// Before is called before the SQL operation begins.
	// Can modify and return a new context.
	Before(ctx context.Context, info *HookInfo) context.Context

	// After is called after the SQL operation ends.
	// Has access to the same HookInfo, now with End time and possible error.
	After(ctx context.Context, info *HookInfo)
}

// BaseHook is a DBHook with optional callbacks. Its zero value does nothing.
type BaseHook struct {
	BeforeFunc func(context.Context, *HookInfo) context.Context
	AfterFunc  func(context.Context, *HookInfo)
}

func (h BaseHook) Before(ctx context.Context, info *HookInfo) context.Context {
	if h.BeforeFunc != nil {
		return h.BeforeFunc(ctx, info)
	}
	return ctx
}

func (h BaseHook) After(ctx context.Context, info *HookInfo) {
	if h.AfterFunc != nil {
		h.AfterFunc(ctx, info)
	}
}

type ObservabilityLogMode string

const (
	ObservabilityLogAll         ObservabilityLogMode = "all"
	ObservabilityLogSlow        ObservabilityLogMode = "slow"
	ObservabilityLogError       ObservabilityLogMode = "error"
	ObservabilityLogSlowOrError ObservabilityLogMode = "slow_or_error"
)

const (
	defaultObservabilitySlowThreshold = 500 * time.Millisecond
	defaultLogFieldMaxSize            = 4 << 10
)

type DebugHook struct {
	WithArgs bool // If true, include SQL args in the log
}

func (h *DebugHook) Before(ctx context.Context, info *HookInfo) context.Context {
	return ctx
}

func (h *DebugHook) After(ctx context.Context, info *HookInfo) {
	dur := info.End.Sub(info.Start)

	// Base fields for all logs
	attrs := []slog.Attr{
		slog.String("op", string(info.Op)),
		slog.Bool("in_tx", info.InTx),
		slog.Bool("prepared", info.Prepared),
		slog.Any("cache_hit", boolPtrVal(info.CacheHit)),
		slog.Duration("duration", dur),
		slog.Any("err", truncateError(info.Err, defaultLogFieldMaxSize)),
		slog.Any("rows", rowsPtrVal(info.Rows)),
		slog.String("sql", truncateString(info.SQL, defaultLogFieldMaxSize)),
	}

	// Optionally add args
	if h.WithArgs {
		attrs = append(attrs, slog.Any("args", truncateArgs(info.Args, defaultLogFieldMaxSize)))
	}

	// Log as info
	slog.LogAttrs(ctx, slog.LevelInfo, "[SQL]", attrs...)
}

type ObservabilityHook struct {
	WithArgs      bool                 // If true, include SQL args in the log
	Mode          ObservabilityLogMode // Controls which SQL operations are logged. Default: all.
	SlowThreshold time.Duration        // Minimum duration treated as slow. Default: 500ms.
}

func (h *ObservabilityHook) Before(ctx context.Context, info *HookInfo) context.Context {
	return ctx
}

func (h *ObservabilityHook) After(ctx context.Context, info *HookInfo) {
	dur := info.End.Sub(info.Start)
	isSlow := dur >= h.slowThreshold()
	hasErr := info.Err != nil
	if !h.shouldLog(isSlow, hasErr) {
		return
	}

	e := observability.LogEvent(ctx, h.level(isSlow, hasErr)).
		Str("op", string(info.Op)).
		Bool("in_tx", info.InTx).
		Bool("prepared", info.Prepared).
		Dur("duration", dur).
		Str("sql", truncateString(info.SQL, defaultLogFieldMaxSize))

	if info.CacheHit != nil {
		e = e.Bool("cache_hit", *info.CacheHit)
	}
	if isSlow {
		e = e.Bool("slow", true).
			Dur("slow_threshold", h.slowThreshold())
	}
	if hasErr {
		e = e.Str("err", truncateString(info.Err.Error(), defaultLogFieldMaxSize))
	}
	if info.Rows != nil {
		e = e.Int64("rows", *info.Rows)
	}
	if h.WithArgs {
		e = e.Interface("args", truncateArgs(info.Args, defaultLogFieldMaxSize))
	}

	e.Msg("[SQL]")
}

func (h *ObservabilityHook) shouldLog(isSlow, hasErr bool) bool {
	switch h.logMode() {
	case ObservabilityLogSlow:
		return isSlow
	case ObservabilityLogError:
		return hasErr
	case ObservabilityLogSlowOrError:
		return isSlow || hasErr
	default:
		return true
	}
}

func (h *ObservabilityHook) level(isSlow, hasErr bool) zerolog.Level {
	switch {
	case hasErr:
		return zerolog.ErrorLevel
	case isSlow:
		return zerolog.WarnLevel
	default:
		return zerolog.InfoLevel
	}
}

func (h *ObservabilityHook) logMode() ObservabilityLogMode {
	switch h.Mode {
	case ObservabilityLogSlow, ObservabilityLogError, ObservabilityLogSlowOrError:
		return h.Mode
	default:
		return ObservabilityLogAll
	}
}

func (h *ObservabilityHook) slowThreshold() time.Duration {
	if h.SlowThreshold > 0 {
		return h.SlowThreshold
	}
	return defaultObservabilitySlowThreshold
}

func rowsPtrVal(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func boolPtrVal(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func truncateString(value string, maxSize int) string {
	if maxSize <= 0 || len(value) <= maxSize {
		return value
	}
	return value[:maxSize] + fmt.Sprintf("... [truncated, total size: %d bytes]", len(value))
}

func truncateArgs(args []any, maxSize int) []any {
	if len(args) == 0 {
		return nil
	}

	truncated := make([]any, len(args))
	for i, arg := range args {
		truncated[i] = truncateValue(arg, maxSize)
	}
	return truncated
}

func truncateValue(value any, maxSize int) any {
	switch typed := value.(type) {
	case string:
		return truncateString(typed, maxSize)
	case []byte:
		return truncateString(string(typed), maxSize)
	case fmt.Stringer:
		return truncateString(typed.String(), maxSize)
	default:
		return value
	}
}

func truncateError(err error, maxSize int) any {
	if err == nil {
		return nil
	}
	return truncateString(err.Error(), maxSize)
}
