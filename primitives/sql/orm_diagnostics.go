package rawsql

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DefaultMaxRecordedQueries bounds the number of SQL statements retained in a QueryTracker
// so attaching a tracker never causes unbounded slice growth.
const DefaultMaxRecordedQueries = 256

// QueryRecord captures a single parameterized SQL statement execution without exposing
// raw bound parameter values.
type QueryRecord struct {
	Index         int           `json:"index"`
	Operation     string        `json:"operation"`
	Dialect       string        `json:"dialect"`
	SQL           string        `json:"sql"`
	ArgCount      int           `json:"arg_count"`
	RowsAffected  int64         `json:"rows_affected"`
	Duration      time.Duration `json:"duration"`
	InTransaction bool          `json:"in_transaction"`
	IsPreload     bool          `json:"is_preload"`
	RelationPath  string        `json:"relation_path,omitempty"`
	Err           error         `json:"-"`
}

// RelationLoadSummary describes how an eager-loaded relationship path was resolved,
// making parent key deduplication, batch splits, window-function per-parent limits,
// and round-trip counts observable in tests and diagnostics.
type RelationLoadSummary struct {
	RelationPath    string        `json:"relation_path"`
	RelationKind    string        `json:"relation_kind"`
	Strategy        string        `json:"strategy"`
	ParentCount     int           `json:"parent_count"`
	UniqueKeys      int           `json:"unique_keys"`
	BatchSplits     int           `json:"batch_splits"`
	QueriesExecuted int           `json:"queries_executed"`
	RowsLoaded      int           `json:"rows_loaded"`
	Duration        time.Duration `json:"duration"`
}

// QueryTracker enforces optional per-workflow query and preload budgets and records
// a bounded list of parameterized SQL executions and relation load summaries.
type QueryTracker struct {
	mu                sync.Mutex
	maxQueries        int // <= 0 means unlimited
	maxPreloadQueries int // <= 0 means unlimited
	maxRecorded       int
	totalQueries      int
	preloadQueries    int
	txQueries         int
	records           []QueryRecord
	relations         []RelationLoadSummary
}

type queryTrackerCtxKey struct{}
type preloadAnnotationCtxKey struct{}
type tenantScopeCtxKey struct{}

// WithQueryBudget attaches a *QueryTracker to ctx that fails with ErrQueryBudgetExceeded
// immediately before executing any query that would exceed maxQueries.
// Passing maxQueries == 0 forbids all database queries in the covered scope.
// Passing maxQueries < 0 disables the limit while still recording queries.
func WithQueryBudget(ctx context.Context, maxQueries int) (context.Context, *QueryTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := &QueryTracker{
		maxQueries:        maxQueries,
		maxPreloadQueries: -1,
		maxRecorded:       DefaultMaxRecordedQueries,
	}
	return context.WithValue(ctx, queryTrackerCtxKey{}, t), t
}

// WithPreloadBudget attaches a *QueryTracker to ctx with both a total query ceiling
// (maxQueries, or -1 for unlimited) and a relationship preload query ceiling (maxPreloadQueries).
func WithPreloadBudget(ctx context.Context, maxQueries, maxPreloadQueries int) (context.Context, *QueryTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := &QueryTracker{
		maxQueries:        maxQueries,
		maxPreloadQueries: maxPreloadQueries,
		maxRecorded:       DefaultMaxRecordedQueries,
	}
	return context.WithValue(ctx, queryTrackerCtxKey{}, t), t
}

// WithQueryRecorder attaches a bounded *QueryTracker to ctx without enforcing a query limit.
func WithQueryRecorder(ctx context.Context, maxRecorded ...int) (context.Context, *QueryTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	capLimit := DefaultMaxRecordedQueries
	if len(maxRecorded) > 0 && maxRecorded[0] > 0 {
		capLimit = maxRecorded[0]
	}
	t := &QueryTracker{
		maxQueries:        -1,
		maxPreloadQueries: -1,
		maxRecorded:       capLimit,
	}
	return context.WithValue(ctx, queryTrackerCtxKey{}, t), t
}

// TrackerFromContext retrieves the active *QueryTracker from ctx, or nil if none is attached.
func TrackerFromContext(ctx context.Context) *QueryTracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(queryTrackerCtxKey{}).(*QueryTracker)
	return t
}

// WithTenant attaches a default tenant identifier to ctx for tenant-scoped ORM models.
func WithTenant(ctx context.Context, tenantID any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantScopeCtxKey{}, tenantID)
}

// TenantFromContext returns the tenant identifier stored in ctx, if any.
func TenantFromContext(ctx context.Context) (any, bool) {
	if ctx == nil {
		return nil, false
	}
	v := ctx.Value(tenantScopeCtxKey{})
	if v == nil {
		return nil, false
	}
	return v, true
}

func withPreloadAnnotation(ctx context.Context, relationPath string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, preloadAnnotationCtxKey{}, relationPath)
}

func preloadAnnotationFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	rel, ok := ctx.Value(preloadAnnotationCtxKey{}).(string)
	return rel, ok && rel != ""
}

// QueryCount returns the total number of SQL queries executed under this tracker.
func (t *QueryTracker) QueryCount() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.totalQueries
}

// PreloadQueryCount returns the number of relationship eager-loading queries executed under this tracker.
func (t *QueryTracker) PreloadQueryCount() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.preloadQueries
}

// PreloadCount is a concise alias for PreloadQueryCount.
func (t *QueryTracker) PreloadCount() int {
	return t.PreloadQueryCount()
}

// TxQueryCount returns the number of queries executed inside a SQL transaction (*Tx) under this tracker.
func (t *QueryTracker) TxQueryCount() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.txQueries
}

// Queries returns a snapshot copy of the bounded recorded QueryRecord entries.
func (t *QueryTracker) Queries() []QueryRecord {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]QueryRecord, len(t.records))
	copy(out, t.records)
	return out
}

// RelationSummaries returns a snapshot copy of all recorded RelationLoadSummary entries.
func (t *QueryTracker) RelationSummaries() []RelationLoadSummary {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]RelationLoadSummary, len(t.relations))
	copy(out, t.relations)
	return out
}

// Reset clears recorded counts and entries on t so it can be reused across test phases.
func (t *QueryTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.totalQueries = 0
	t.preloadQueries = 0
	t.txQueries = 0
	t.records = t.records[:0]
	t.relations = t.relations[:0]
}

func (t *QueryTracker) recordRelationSummary(summary RelationLoadSummary) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.relations) < t.maxRecorded {
		t.relations = append(t.relations, summary)
	}
}

// checkQueryBudgetBefore verifies that executing the next SQL statement does not exceed
// any active query or preload budget on ctx. When exceeded, it returns a structured *Error
// wrapping ErrQueryBudgetExceeded BEFORE the statement is sent to the database.
func checkQueryBudgetBefore(ctx context.Context, op, dialect, reboundSQL string) error {
	t := TrackerFromContext(ctx)
	if t == nil {
		return nil
	}
	relPath, isPreload := preloadAnnotationFromContext(ctx)

	t.mu.Lock()
	defer t.mu.Unlock()

	nextTotal := t.totalQueries + 1
	if t.maxQueries >= 0 && nextTotal > t.maxQueries {
		return &Error{
			Kind:      KindSafetyGuard,
			Operation: op,
			Dialect:   dialect,
			Message:   fmt.Sprintf("query budget exceeded: attempted query #%d with budget=%d (sql=%s)", nextTotal, t.maxQueries, SanitizeText(reboundSQL)),
			Sentinel:  ErrQueryBudgetExceeded,
		}
	}
	if isPreload && t.maxPreloadQueries >= 0 && (t.preloadQueries+1) > t.maxPreloadQueries {
		return &Error{
			Kind:      KindSafetyGuard,
			Operation: op,
			Dialect:   dialect,
			Message:   fmt.Sprintf("preload query budget exceeded on relation %q: attempted preload #%d with preload_budget=%d", relPath, t.preloadQueries+1, t.maxPreloadQueries),
			Sentinel:  ErrQueryBudgetExceeded,
		}
	}
	return nil
}

func recordQueryExecution(ctx context.Context, op, dialect, reboundSQL string, argCount int, rowsAffected int64, dur time.Duration, inTx bool, err error) {
	t := TrackerFromContext(ctx)
	if t == nil {
		return
	}
	relPath, isPreload := preloadAnnotationFromContext(ctx)

	t.mu.Lock()
	defer t.mu.Unlock()

	t.totalQueries++
	if isPreload {
		t.preloadQueries++
	}
	if inTx {
		t.txQueries++
	}
	if len(t.records) < t.maxRecorded {
		t.records = append(t.records, QueryRecord{
			Index:         t.totalQueries,
			Operation:     op,
			Dialect:       dialect,
			SQL:           SanitizeText(reboundSQL),
			ArgCount:      argCount,
			RowsAffected:  rowsAffected,
			Duration:      dur,
			InTransaction: inTx,
			IsPreload:     isPreload,
			RelationPath:  relPath,
			Err:           err,
		})
	}
}
