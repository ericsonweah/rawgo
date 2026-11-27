package rawsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ScopeFunc is a reusable, composable transformation over an immutable *ModelQuery[T].
type ScopeFunc[T any] func(*ModelQuery[T]) *ModelQuery[T]

// QueryPlanInspection exposes the exact parameterized SQL and planned preload sequence
// for a ModelQuery without executing any database I/O.
type QueryPlanInspection struct {
	Dialect        string                   `json:"dialect"`
	Table          string                   `json:"table"`
	SQL            string                   `json:"sql"`
	ArgCount       int                      `json:"arg_count"`
	TenantScoped   bool                     `json:"tenant_scoped"`
	SoftDelScoped  bool                     `json:"soft_delete_scoped"`
	PlannedPreload []RelationPlanInspection `json:"planned_preload,omitempty"`
}

// RelationPlanInspection describes how a requested preload path will be executed.
type RelationPlanInspection struct {
	Path            string       `json:"path"`
	Kind            RelationKind `json:"kind"`
	TargetTable     string       `json:"target_table"`
	Strategy        string       `json:"strategy"`
	ForeignKey      string       `json:"foreign_key"`
	ReferenceKey    string       `json:"reference_key"`
	PerParentLimit  int          `json:"per_parent_limit,omitempty"`
	BatchSize       int          `json:"batch_size"`
	TemplateSQL     string       `json:"template_sql"`
	TemplateArgBase int          `json:"template_arg_base"`
}

// ModelQuery is an immutable (copy-on-write), dialect-aware, transaction-composable
// model query builder over struct T.
//
// Concurrency & Reuse Contract:
//   - Every builder method (Where*, Select, OrderBy, Limit, With, Scopes, WithExecutor, etc.)
//     returns a cloned *ModelQuery[T] with isolated predicate, argument, join, order, and
//     preload slices.
//   - A base *ModelQuery[T] is 100% safe to store in a variable and branch across multiple
//     callers or concurrent goroutines without leaking filters, arguments, or limits.
type ModelQuery[T any] struct {
	exec               Executor
	meta               *modelMeta
	opts               []ModelOption
	initErr            error
	alias              string
	distinct           bool
	selectedCols       []string
	omittedCols        []string
	rawSelects         []exprNode
	joins              []joinClause
	wheres             []predConj
	whereHasList       []whereHasSpec
	withCounts         []withCountSpec
	groupBy            []string
	havings            []predConj
	orders             []OrderSpec
	limit              *int
	offset             *int
	lockClause         string
	allowUnrestricted  bool
	withTrashed        bool
	onlyTrashed        bool
	withoutTimestamps  bool
	withoutHooks       bool
	tenantValue        any
	hasTenantValue     bool
	requireTenant      bool
	withoutTenantScope bool
	preloads           []preloadRequest
	preloadBatchSize   int
	observer           *ModelObserver[T]
}

// Model constructs a new immutable *ModelQuery[T] bound to exec (*DB, *Conn, or *Tx).
// Constructing a ModelQuery never acquires connections or executes SQL.
func Model[T any](exec Executor, opts ...ModelOption) *ModelQuery[T] {
	t := reflect.TypeFor[T]()
	meta, err := resolveModelMeta(t, opts...)
	mq := &ModelQuery[T]{
		exec:             exec,
		meta:             meta,
		opts:             slices.Clone(opts),
		initErr:          err,
		preloadBatchSize: DefaultMaxBatchRows,
	}
	if exec == nil && mq.initErr == nil {
		mq.initErr = &Error{
			Kind:      KindConfig,
			Operation: "orm_model",
			Message:   "Executor (*DB, *Conn, or *Tx) must not be nil",
		}
	}
	return mq
}

// ModelFromSQL constructs a *ModelQuery[T] directly over a caller-owned standard *sql.DB
// without closing or taking ownership of the caller's pool.
func ModelFromSQL[T any](stdDB *sql.DB, dialect Dialect, opts ...ModelOption) (*ModelQuery[T], error) {
	db, err := FromSQL(stdDB, dialect)
	if err != nil {
		return nil, err
	}
	mq := Model[T](db, opts...)
	if mq.initErr != nil {
		return nil, mq.initErr
	}
	return mq, nil
}

// ModelFromSQLTx constructs a *ModelQuery[T] directly over a caller-owned standard *sql.Tx
// so all ORM operations, hooks, and preloads execute on that transaction.
func ModelFromSQLTx[T any](stdTx *sql.Tx, dialect Dialect, opts ...ModelOption) (*ModelQuery[T], error) {
	tx, err := FromTx(stdTx, dialect)
	if err != nil {
		return nil, err
	}
	mq := Model[T](tx, opts...)
	if mq.initErr != nil {
		return nil, mq.initErr
	}
	return mq, nil
}

func (mq *ModelQuery[T]) clone() *ModelQuery[T] {
	if mq == nil {
		return &ModelQuery[T]{preloadBatchSize: DefaultMaxBatchRows}
	}
	cp := *mq
	cp.opts = slices.Clone(mq.opts)
	cp.selectedCols = slices.Clone(mq.selectedCols)
	cp.omittedCols = slices.Clone(mq.omittedCols)
	cp.rawSelects = slices.Clone(mq.rawSelects)
	cp.joins = make([]joinClause, len(mq.joins))
	for i, j := range mq.joins {
		if j.rawOn != nil {
			r := Raw(j.rawOn.SQL, j.rawOn.Args...)
			j.rawOn = &r
		}
		cp.joins[i] = j
	}
	cp.wheres = clonePredConjs(mq.wheres)
	cp.whereHasList = slices.Clone(mq.whereHasList)
	cp.withCounts = slices.Clone(mq.withCounts)
	cp.groupBy = slices.Clone(mq.groupBy)
	cp.havings = clonePredConjs(mq.havings)
	cp.orders = slices.Clone(mq.orders)
	if mq.limit != nil {
		v := *mq.limit
		cp.limit = &v
	}
	if mq.offset != nil {
		v := *mq.offset
		cp.offset = &v
	}
	cp.preloads = slices.Clone(mq.preloads)
	if mq.observer != nil {
		obsCopy := *mq.observer
		cp.observer = &obsCopy
	}
	return &cp
}

func clonePredConjs(items []predConj) []predConj {
	if len(items) == 0 {
		return nil
	}
	out := make([]predConj, len(items))
	for i, item := range items {
		cp := item
		switch p := item.pred.(type) {
		case inPred:
			p.vals = slices.Clone(p.vals)
			cp.pred = p
		case rawPred:
			p.expr = Raw(p.expr.SQL, p.expr.Args...)
			cp.pred = p
		case groupPred:
			p.items = clonePredConjs(p.items)
			cp.pred = p
		}
		out[i] = cp
	}
	return out
}

// WithExecutor returns a cloned *ModelQuery[T] bound to exec (for example binding a reusable
// query definition to an active *Tx inside WithTx).
func (mq *ModelQuery[T]) WithExecutor(exec Executor) *ModelQuery[T] {
	cp := mq.clone()
	cp.exec = exec
	if exec == nil && cp.initErr == nil {
		cp.initErr = &Error{Kind: KindConfig, Operation: "with_executor", Message: "Executor must not be nil"}
	} else if exec != nil && cp.initErr != nil && cp.meta != nil {
		cp.initErr = nil
	}
	return cp
}

// Executor returns the active Executor (*DB, *Conn, or *Tx) bound to mq.
func (mq *ModelQuery[T]) Executor() Executor {
	if mq == nil {
		return nil
	}
	return mq.exec
}

// Table overrides the table name for this query branch.
func (mq *ModelQuery[T]) Table(tableName string) *ModelQuery[T] {
	cp := mq.clone()
	cp.opts = append(cp.opts, WithTable(tableName))
	if cp.meta != nil {
		meta, err := resolveModelMeta(cp.meta.modelType, cp.opts...)
		if err != nil && cp.initErr == nil {
			cp.initErr = err
		} else if err == nil {
			cp.meta = meta
		}
	}
	return cp
}

// Alias sets a table alias (e.g. "o") for the primary model table.
func (mq *ModelQuery[T]) Alias(alias string) *ModelQuery[T] {
	cp := mq.clone()
	if err := ValidateSimpleIdent(alias); err != nil && cp.initErr == nil {
		cp.initErr = &Error{Kind: KindConfig, Operation: "alias", Message: "invalid table alias", Sentinel: ErrInvalidIdentifier, Cause: err}
		return cp
	}
	cp.alias = alias
	return cp
}

// Distinct adds SELECT DISTINCT to the query.
func (mq *ModelQuery[T]) Distinct() *ModelQuery[T] {
	cp := mq.clone()
	cp.distinct = true
	return cp
}

// Select restricts the queried scalar columns to columns (validated against SQL identifier rules).
func (mq *ModelQuery[T]) Select(columns ...string) *ModelQuery[T] {
	cp := mq.clone()
	for _, col := range columns {
		if err := ValidateColumnIdent(col); err != nil && cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "select", Message: fmt.Sprintf("invalid column %q", col), Sentinel: ErrInvalidIdentifier, Cause: err}
			return cp
		}
	}
	cp.selectedCols = append(cp.selectedCols, columns...)
	return cp
}

// Omit excludes the listed scalar columns from SELECT.
func (mq *ModelQuery[T]) Omit(columns ...string) *ModelQuery[T] {
	cp := mq.clone()
	cp.omittedCols = append(cp.omittedCols, columns...)
	return cp
}

// SelectAggregate adds an aggregate expression (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`) with an alias.
func (mq *ModelQuery[T]) SelectAggregate(fn, columnOrStar, alias string) *ModelQuery[T] {
	cp := mq.clone()
	upFn := strings.ToUpper(strings.TrimSpace(fn))
	switch upFn {
	case "COUNT", "SUM", "AVG", "MIN", "MAX":
	default:
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "select_aggregate", Message: fmt.Sprintf("unsupported aggregate function %q", fn)}
		}
		return cp
	}
	if columnOrStar != "*" {
		if err := ValidateColumnIdent(columnOrStar); err != nil && cp.initErr == nil {
			cp.initErr = err
			return cp
		}
	}
	if err := ValidateSimpleIdent(alias); err != nil && cp.initErr == nil {
		cp.initErr = err
		return cp
	}
	cp.rawSelects = append(cp.rawSelects, exprNode{
		op:    upFn,
		ident: columnOrStar,
		alias: alias,
	})
	return cp
}

// Scopes applies one or more reusable ScopeFunc[T] transformations cleanly on cloned query branches.
func (mq *ModelQuery[T]) Scopes(scopes ...ScopeFunc[T]) *ModelQuery[T] {
	cur := mq.clone()
	for _, fn := range scopes {
		if fn != nil {
			next := fn(cur.clone())
			if next != nil {
				cur = next
			}
		}
	}
	return cur
}

// WhereEq appends a parameterized `column = ?` predicate (or `IS NULL` if value is nil).
func (mq *ModelQuery[T]) WhereEq(column string, value any) *ModelQuery[T] {
	if value == nil {
		return mq.WhereNull(column)
	}
	return mq.WhereOp(column, "=", value)
}

// WhereNotEq appends a parameterized `column <> ?` predicate (or `IS NOT NULL` if value is nil).
func (mq *ModelQuery[T]) WhereNotEq(column string, value any) *ModelQuery[T] {
	if value == nil {
		return mq.WhereNotNull(column)
	}
	return mq.WhereOp(column, "<>", value)
}

// WhereOp appends a parameterized comparison predicate with a whitelisted SQL operator
// (`=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `LIKE`, `NOT LIKE`, `ILIKE`, `NOT ILIKE`).
func (mq *ModelQuery[T]) WhereOp(column, op string, value any) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereOp(column, op, value)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereIn appends a parameterized `column IN (?, ...)` predicate.
// Passing an empty values slice emits a deterministic false predicate (`1 = 0`).
func (mq *ModelQuery[T]) WhereIn(column string, values ...any) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereIn(column, values...)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNotIn appends a parameterized `column NOT IN (?, ...)` predicate.
// Passing an empty values slice emits a deterministic true predicate (`1 = 1`).
func (mq *ModelQuery[T]) WhereNotIn(column string, values ...any) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereNotIn(column, values...)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereBetween appends a parameterized `column BETWEEN ? AND ?` predicate.
func (mq *ModelQuery[T]) WhereBetween(column string, low, high any) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereBetween(column, low, high)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNull appends `column IS NULL`.
func (mq *ModelQuery[T]) WhereNull(column string) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereNull(column)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNotNull appends `column IS NOT NULL`.
func (mq *ModelQuery[T]) WhereNotNull(column string) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereNotNull(column)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereGroup appends a parenthesized `AND ( ... )` predicate group.
func (mq *ModelQuery[T]) WhereGroup(fn func(g *PredicateGroup)) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.WhereGroup(fn)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// OrWhereGroup appends a parenthesized `OR ( ... )` predicate group.
// Note: All user WHERE clauses are automatically enclosed inside an outer parenthesized
// group when combined with tenant or soft-delete scopes, so an OrWhereGroup can NEVER
// bypass tenant isolation or soft-delete filtering.
func (mq *ModelQuery[T]) OrWhereGroup(fn func(g *PredicateGroup)) *ModelQuery[T] {
	cp := mq.clone()
	var g PredicateGroup
	g.OrWhereGroup(fn)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereRaw appends a parameterized raw SQL predicate (`?` placeholders are rebound to
// the active dialect's syntax).
func (mq *ModelQuery[T]) WhereRaw(fragment string, args ...any) *ModelQuery[T] {
	cp := mq.clone()
	trimmed := strings.TrimSpace(fragment)
	if trimmed == "" {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "where_raw", Message: "empty WHERE fragment"}
		}
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: rawPred{expr: Raw(trimmed, args...)}})
	return cp
}

// WhereInSubquery appends `column IN (SELECT ...)`.
func (mq *ModelQuery[T]) WhereInSubquery(column string, sub SQLBuilder) *ModelQuery[T] {
	cp := mq.clone()
	if err := ValidateColumnIdent(column); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	if sub == nil {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "where_in_subquery", Message: "subquery must not be nil"}
		}
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: column, sub: sub}})
	return cp
}

// InnerJoin appends a validated INNER JOIN clause (`INNER JOIN table ON leftCol op rightCol`).
func (mq *ModelQuery[T]) InnerJoin(table, leftCol, op, rightCol string) *ModelQuery[T] {
	return mq.addJoin("INNER JOIN", table, leftCol, op, rightCol)
}

// LeftJoin appends a validated LEFT JOIN clause (`LEFT JOIN table ON leftCol op rightCol`).
func (mq *ModelQuery[T]) LeftJoin(table, leftCol, op, rightCol string) *ModelQuery[T] {
	return mq.addJoin("LEFT JOIN", table, leftCol, op, rightCol)
}

func (mq *ModelQuery[T]) addJoin(joinKind, table, leftCol, op, rightCol string) *ModelQuery[T] {
	cp := mq.clone()
	tblName, tblAlias, err := splitIdentAlias(table)
	if err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	if err := ValidateTableIdent(tblName); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	if err := ValidateColumnIdent(leftCol); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	if err := ValidateColumnIdent(rightCol); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	if err := validateComparisonOp(op); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	cp.joins = append(cp.joins, joinClause{
		kind:    joinKind,
		table:   tblName,
		alias:   tblAlias,
		onLeft:  leftCol,
		onOp:    strings.ToUpper(strings.TrimSpace(op)),
		onRight: rightCol,
	})
	return cp
}

// GroupBy appends GROUP BY columns.
func (mq *ModelQuery[T]) GroupBy(columns ...string) *ModelQuery[T] {
	cp := mq.clone()
	for _, col := range columns {
		if err := ValidateColumnIdent(col); err != nil && cp.initErr == nil {
			cp.initErr = err
			return cp
		}
	}
	cp.groupBy = append(cp.groupBy, columns...)
	return cp
}

// HavingRaw appends a parameterized HAVING predicate.
func (mq *ModelQuery[T]) HavingRaw(fragment string, args ...any) *ModelQuery[T] {
	cp := mq.clone()
	trimmed := strings.TrimSpace(fragment)
	if trimmed == "" {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "having_raw", Message: "empty HAVING fragment"}
		}
		return cp
	}
	cp.havings = append(cp.havings, predConj{pred: rawPred{expr: Raw(trimmed, args...)}})
	return cp
}

// OrderBy appends a deterministic sort column and direction (`Asc` or `Desc`).
func (mq *ModelQuery[T]) OrderBy(column string, dir OrderDirection) *ModelQuery[T] {
	cp := mq.clone()
	if err := ValidateColumnIdent(column); err != nil {
		if cp.initErr == nil {
			cp.initErr = err
		}
		return cp
	}
	normDir := OrderDirection(strings.ToUpper(strings.TrimSpace(string(dir))))
	if normDir == "" {
		normDir = Asc
	}
	if normDir != Asc && normDir != Desc {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindSafetyGuard, Operation: "order_by", Message: fmt.Sprintf("invalid sort direction %q", dir), Sentinel: ErrDisallowedSort}
		}
		return cp
	}
	cp.orders = append(cp.orders, OrderSpec{Column: column, Direction: normDir})
	return cp
}

// OrderByAllowed validates column against allowedColumns and dir against {"ASC", "DESC"}
// before appending an ORDER BY clause, rejecting untrusted sort inputs with ErrDisallowedSort.
func (mq *ModelQuery[T]) OrderByAllowed(column, dir string, allowedColumns ...string) *ModelQuery[T] {
	cp := mq.clone()
	colTrimmed := strings.TrimSpace(column)
	if !slices.Contains(allowedColumns, colTrimmed) {
		if cp.initErr == nil {
			cp.initErr = &Error{
				Kind:      KindSafetyGuard,
				Operation: "order_by_allowed",
				Message:   fmt.Sprintf("sort column %q is not in allowed list %v", colTrimmed, allowedColumns),
				Sentinel:  ErrDisallowedSort,
			}
		}
		return cp
	}
	normDir := OrderDirection(strings.ToUpper(strings.TrimSpace(dir)))
	if normDir == "" {
		normDir = Asc
	}
	if normDir != Asc && normDir != Desc {
		if cp.initErr == nil {
			cp.initErr = &Error{
				Kind:      KindSafetyGuard,
				Operation: "order_by_allowed",
				Message:   fmt.Sprintf("sort direction %q is not allowed (expected ASC or DESC)", dir),
				Sentinel:  ErrDisallowedSort,
			}
		}
		return cp
	}
	return cp.OrderBy(colTrimmed, normDir)
}

// Limit sets the maximum number of rows returned.
func (mq *ModelQuery[T]) Limit(n int) *ModelQuery[T] {
	cp := mq.clone()
	if n < 0 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "limit", Message: fmt.Sprintf("Limit (%d) must be >= 0", n)}
		}
		return cp
	}
	cp.limit = &n
	return cp
}

// Offset sets the number of rows skipped before returning results.
func (mq *ModelQuery[T]) Offset(n int) *ModelQuery[T] {
	cp := mq.clone()
	if n < 0 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "offset", Message: fmt.Sprintf("Offset (%d) must be >= 0", n)}
		}
		return cp
	}
	cp.offset = &n
	return cp
}

// Page sets Limit(perPage) and Offset((page-1)*perPage) for 1-based page numbers.
func (mq *ModelQuery[T]) Page(page, perPage int) *ModelQuery[T] {
	cp := mq.clone()
	if page < 1 || perPage < 1 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "page", Message: fmt.Sprintf("invalid Page(%d, %d): page and perPage must be >= 1", page, perPage)}
		}
		return cp
	}
	lim := perPage
	off := (page - 1) * perPage
	cp.limit = &lim
	cp.offset = &off
	return cp
}

// ForUpdate appends `FOR UPDATE` row locking to the SELECT query.
func (mq *ModelQuery[T]) ForUpdate() *ModelQuery[T] {
	cp := mq.clone()
	cp.lockClause = "FOR UPDATE"
	return cp
}

// ForUpdateSkipLocked appends `FOR UPDATE SKIP LOCKED` to the SELECT query.
func (mq *ModelQuery[T]) ForUpdateSkipLocked() *ModelQuery[T] {
	cp := mq.clone()
	cp.lockClause = "FOR UPDATE SKIP LOCKED"
	return cp
}

// LockInShareMode appends shared row locking (`FOR SHARE`).
func (mq *ModelQuery[T]) LockInShareMode() *ModelQuery[T] {
	cp := mq.clone()
	cp.lockClause = "FOR SHARE"
	return cp
}

// WithTrashed includes soft-deleted records in reads and relation preloads on this query branch.
func (mq *ModelQuery[T]) WithTrashed() *ModelQuery[T] {
	cp := mq.clone()
	cp.withTrashed = true
	cp.onlyTrashed = false
	return cp
}

// OnlyTrashed restricts reads to soft-deleted records (`deleted_at IS NOT NULL`).
func (mq *ModelQuery[T]) OnlyTrashed() *ModelQuery[T] {
	cp := mq.clone()
	cp.onlyTrashed = true
	cp.withTrashed = true
	return cp
}

// ForTenant binds an explicit tenant identifier to this query branch, enforcing `tenant_col = tenantID`
// across reads, writes, `WhereHas` subqueries, and tenant-aware relationship preloads.
func (mq *ModelQuery[T]) ForTenant(tenantID any) *ModelQuery[T] {
	cp := mq.clone()
	cp.tenantValue = tenantID
	cp.hasTenantValue = true
	cp.withoutTenantScope = false
	return cp
}

// RequireTenant requires that a non-empty tenant scope is present (via ForTenant or WithTenant(ctx))
// before any read or write executes on this query branch.
func (mq *ModelQuery[T]) RequireTenant() *ModelQuery[T] {
	cp := mq.clone()
	cp.requireTenant = true
	return cp
}

// WithoutTenantScope deliberately bypasses automatic tenant filtering on this query branch
// (for example for administrative cross-tenant migrations or reporting).
func (mq *ModelQuery[T]) WithoutTenantScope() *ModelQuery[T] {
	cp := mq.clone()
	cp.withoutTenantScope = true
	return cp
}

// WithoutTimestamps disables automatic created_at / updated_at assignment on this query branch.
func (mq *ModelQuery[T]) WithoutTimestamps() *ModelQuery[T] {
	cp := mq.clone()
	cp.withoutTimestamps = true
	return cp
}

// WithoutHooks (alias WithoutEvents) deliberately disables model lifecycle hooks and observers on this query branch.
func (mq *ModelQuery[T]) WithoutHooks() *ModelQuery[T] {
	cp := mq.clone()
	cp.withoutHooks = true
	return cp
}

// WithoutEvents is an Eloquent-compatible alias for WithoutHooks.
func (mq *ModelQuery[T]) WithoutEvents() *ModelQuery[T] {
	return mq.WithoutHooks()
}

// WithModelObserver attaches a typed ModelObserver[T] to this query branch.
func (mq *ModelQuery[T]) WithModelObserver(obs ModelObserver[T]) *ModelQuery[T] {
	cp := mq.clone()
	cp.observer = &obs
	return cp
}

// AllowUnrestricted explicitly permits set-based UpdateWhere or DeleteWhere without a user WHERE clause.
func (mq *ModelQuery[T]) AllowUnrestricted() *ModelQuery[T] {
	cp := mq.clone()
	cp.allowUnrestricted = true
	return cp
}

// WithPreloadBatchSize sets the maximum number of parent keys bound in a single `WHERE fk IN (...)`
// preload query before splitting into another batch (default 500).
func (mq *ModelQuery[T]) WithPreloadBatchSize(batchSize int) *ModelQuery[T] {
	cp := mq.clone()
	if batchSize <= 0 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "with_preload_batch_size", Message: "preload batch size must be > 0"}
		}
		return cp
	}
	cp.preloadBatchSize = batchSize
	return cp
}

func (mq *ModelQuery[T]) effectiveTenant(ctx context.Context) (any, bool, error) {
	if mq.withoutTenantScope || mq.meta == nil || mq.meta.tenantCol == nil {
		return nil, false, nil
	}
	if mq.hasTenantValue && mq.tenantValue != nil {
		return mq.tenantValue, true, nil
	}
	if ctxVal, ok := TenantFromContext(ctx); ok && ctxVal != nil {
		return ctxVal, true, nil
	}
	if mq.requireTenant {
		return nil, false, &Error{
			Kind:      KindSafetyGuard,
			Operation: "tenant_scope",
			Message:   fmt.Sprintf("model %s requires a tenant scope (call ForTenant or WithTenant(ctx))", mq.meta.modelType.Name()),
			Sentinel:  ErrMissingTenantScope,
		}
	}
	return nil, false, nil
}

func (mq *ModelQuery[T]) baseTableRef() string {
	if mq.alias != "" {
		return mq.alias
	}
	return mq.meta.tableName
}

func (mq *ModelQuery[T]) qualifyColIfJoined(col string) string {
	if strings.ContainsRune(col, '.') {
		return col
	}
	if len(mq.joins) > 0 || len(mq.whereHasList) > 0 || len(mq.withCounts) > 0 || mq.alias != "" {
		return mq.baseTableRef() + "." + col
	}
	return col
}

func (mq *ModelQuery[T]) buildSelectQuery(ctx context.Context, projMeta *modelMeta, ensureRelKeys bool) (*SelectQuery, []string, bool, error) {
	if mq == nil {
		return nil, nil, false, &Error{Kind: KindConfig, Operation: "build_select", Message: "ModelQuery is nil"}
	}
	if mq.initErr != nil {
		return nil, nil, false, mq.initErr
	}
	if mq.exec == nil {
		return nil, nil, false, &Error{Kind: KindConfig, Operation: "build_select", Message: "Executor is nil"}
	}

	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil {
		return nil, nil, false, err
	}

	targetMeta := mq.meta
	if projMeta != nil {
		targetMeta = projMeta
	}

	omitSet := toStringSet(mq.omittedCols)
	var chosenCols []string
	isPartialSelect := len(mq.selectedCols) > 0 || len(mq.omittedCols) > 0

	if len(mq.selectedCols) > 0 {
		for _, c := range mq.selectedCols {
			short := shortColumnName(c)
			if omitSet[short] || omitSet[c] {
				continue
			}
			chosenCols = append(chosenCols, c)
		}
	} else {
		for _, col := range targetMeta.columns {
			if col.CountOfRel != "" || omitSet[col.Name] || omitSet[col.FieldName] {
				continue
			}
			chosenCols = append(chosenCols, col.Name)
		}
	}

	// Ensure required parent foreign/local keys are present when preloads are requested.
	if ensureRelKeys && len(mq.preloads) > 0 {
		presentShort := make(map[string]bool, len(chosenCols))
		for _, c := range chosenCols {
			presentShort[shortColumnName(c)] = true
		}
		for _, pre := range mq.preloads {
			topName := topRelationSegment(pre.path)
			rel, ok := mq.meta.relations[topName]
			if !ok {
				return nil, nil, false, &Error{
					Kind:      KindMapping,
					Operation: "preload",
					Message:   fmt.Sprintf("unknown relationship %q on model %s", topName, mq.meta.modelType.Name()),
				}
			}
			reqKey := rel.LocalKey
			if rel.Kind == RelationBelongsTo {
				reqKey = rel.ForeignKey
			}
			if projMeta != nil {
				if _, hasKey := projMeta.colByName[reqKey]; !hasKey {
					return nil, nil, false, &Error{
						Kind:      KindMapping,
						Operation: "preload_projection",
						Message:   fmt.Sprintf("projection struct %s omits column %q required to eager-load relation %q", projMeta.modelType.Name(), reqKey, pre.path),
						Sentinel:  ErrMissingRelationKey,
					}
				}
			}
			if !presentShort[reqKey] {
				chosenCols = append(chosenCols, reqKey)
				presentShort[reqKey] = true
			}
		}
	}

	fromSpec := mq.meta.tableName
	if mq.alias != "" {
		fromSpec = mq.meta.tableName + " AS " + mq.alias
	}

	sel := Select().From(fromSpec)
	if mq.distinct {
		sel = sel.Distinct()
	}

	for _, c := range chosenCols {
		sel = sel.Columns(mq.qualifyColIfJoined(c))
	}
	for _, rc := range mq.rawSelects {
		colIdent := rc.ident
		if colIdent != "*" {
			colIdent = mq.qualifyColIfJoined(colIdent)
		}
		sel = sel.SelectAggregate(rc.op, colIdent, rc.alias)
	}

	// Append correlated scalar subqueries for WithCount(...)
	if len(mq.withCounts) > 0 {
		if err := mq.appendWithCountSubqueries(ctx, &sel, hasTenant, tenantVal); err != nil {
			return nil, nil, false, err
		}
	}

	// Joins
	for _, j := range mq.joins {
		tblSpec := j.table
		if j.alias != "" {
			tblSpec = j.table + " AS " + j.alias
		}
		switch j.kind {
		case "INNER JOIN":
			sel = sel.InnerJoin(tblSpec, j.onLeft, j.onOp, j.onRight)
		case "LEFT JOIN":
			sel = sel.LeftJoin(tblSpec, j.onLeft, j.onOp, j.onRight)
		}
	}

	// 1. Mandatory tenant isolation filter (always outside user OR groups!)
	if hasTenant && mq.meta.tenantCol != nil {
		sel = sel.WhereEq(mq.qualifyColIfJoined(mq.meta.tenantCol.Name), tenantVal)
	}

	// 2. Mandatory soft-delete filter (always outside user OR groups!)
	if mq.meta.softDeleteCol != nil {
		sdCol := mq.qualifyColIfJoined(mq.meta.softDeleteCol.Name)
		if mq.onlyTrashed {
			sel = sel.WhereNotNull(sdCol)
		} else if !mq.withTrashed {
			sel = sel.WhereNull(sdCol)
		}
	}

	// 3. User predicates (wrapped in a parenthesized group so OR clauses never escape tenant/soft-delete!)
	if len(mq.wheres) > 0 {
		qualifiedWheres := qualifyPredConjsIfJoined(mq.wheres, mq)
		sel.wheres = append(sel.wheres, predConj{
			pred: groupPred{items: qualifiedWheres},
		})
	}

	// 4. WhereHas / WhereDoesntHave EXISTS subqueries
	if len(mq.whereHasList) > 0 {
		if err := mq.appendWhereHasClauses(ctx, &sel, hasTenant, tenantVal); err != nil {
			return nil, nil, false, err
		}
	}

	// 5. GroupBy, Having, OrderBy, Limit, Offset, Lock
	for _, gb := range mq.groupBy {
		sel = sel.GroupBy(mq.qualifyColIfJoined(gb))
	}
	if len(mq.havings) > 0 {
		sel.havings = append(sel.havings, clonePredConjs(mq.havings)...)
	}
	for _, ord := range mq.orders {
		sel = sel.OrderBy(mq.qualifyColIfJoined(ord.Column), ord.Direction == Desc)
	}
	if mq.limit != nil {
		sel = sel.Limit(*mq.limit)
	}
	if mq.offset != nil {
		sel = sel.Offset(*mq.offset)
	}
	if mq.lockClause != "" {
		sel.lockClause = mq.lockClause
	}

	return &sel, chosenCols, isPartialSelect, nil
}

func qualifyPredConjsIfJoined[T any](items []predConj, mq *ModelQuery[T]) []predConj {
	out := make([]predConj, len(items))
	for i, item := range items {
		cp := item
		switch p := item.pred.(type) {
		case cmpPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, isBaseCol := mq.meta.colByName[p.col]; isBaseCol {
					p.col = mq.qualifyColIfJoined(p.col)
				}
			}
			cp.pred = p
		case nullPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, isBaseCol := mq.meta.colByName[p.col]; isBaseCol {
					p.col = mq.qualifyColIfJoined(p.col)
				}
			}
			cp.pred = p
		case betweenPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, isBaseCol := mq.meta.colByName[p.col]; isBaseCol {
					p.col = mq.qualifyColIfJoined(p.col)
				}
			}
			cp.pred = p
		case inPred:
			p.vals = slices.Clone(p.vals)
			if !strings.ContainsRune(p.col, '.') {
				if _, isBaseCol := mq.meta.colByName[p.col]; isBaseCol {
					p.col = mq.qualifyColIfJoined(p.col)
				}
			}
			cp.pred = p
		case rawPred:
			p.expr = Raw(p.expr.SQL, p.expr.Args...)
			cp.pred = p
		case groupPred:
			p.items = qualifyPredConjsIfJoined(p.items, mq)
			cp.pred = p
		}
		out[i] = cp
	}
	return out
}

func shortColumnName(col string) string {
	if idx := strings.LastIndexByte(col, '.'); idx >= 0 {
		return col[idx+1:]
	}
	return col
}

// ToSQL compiles and returns the parameterized SQL statement and bound arguments for mq
// without acquiring a connection or executing any database I/O.
func (mq *ModelQuery[T]) ToSQL() (string, []any, error) {
	return mq.ToSQLContext(context.Background())
}

// ToSQLContext compiles and returns the parameterized SQL statement and bound arguments,
// incorporating any tenant scope attached to ctx.
func (mq *ModelQuery[T]) ToSQLContext(ctx context.Context) (string, []any, error) {
	sel, _, _, err := mq.buildSelectQuery(ctx, nil, true)
	if err != nil {
		return "", nil, err
	}
	return sel.Build(mq.exec.Dialect())
}

// InspectPlan returns a structured QueryPlanInspection detailing the main SELECT SQL,
// parameter count, active safety scopes, and the planned preload strategy for every
// requested relationship without executing any database I/O.
func (mq *ModelQuery[T]) InspectPlan(ctx ...context.Context) (QueryPlanInspection, error) {
	c := context.Background()
	if len(ctx) > 0 && ctx[0] != nil {
		c = ctx[0]
	}
	sel, _, _, err := mq.buildSelectQuery(c, nil, true)
	if err != nil {
		return QueryPlanInspection{}, err
	}
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return QueryPlanInspection{}, err
	}
	_, hasTenant, _ := mq.effectiveTenant(c)
	softScoped := mq.meta.softDeleteCol != nil && (!mq.withTrashed || mq.onlyTrashed)

	plan := QueryPlanInspection{
		Dialect:       mq.exec.Dialect().Name(),
		Table:         mq.meta.tableName,
		SQL:           sqlStr,
		ArgCount:      len(args),
		TenantScoped:  hasTenant,
		SoftDelScoped: softScoped,
	}

	if len(mq.preloads) > 0 {
		relPlans, err := mq.inspectPreloadPlans(c, hasTenant)
		if err != nil {
			return QueryPlanInspection{}, err
		}
		plan.PlannedPreload = relPlans
	}
	return plan, nil
}

// Explain executes `EXPLAIN <query>` on the active Executor and returns the database's
// query execution plan rows as `[]map[string]any`.
func (mq *ModelQuery[T]) Explain(ctx context.Context) ([]map[string]any, error) {
	sqlStr, args, err := mq.ToSQLContext(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := mq.exec.Query(ctx, "EXPLAIN "+sqlStr, args...)
	if err != nil {
		return nil, err
	}
	return ScanMaps(ctx, rows)
}

// Get executes the query on mq.Executor(), runs any requested eager loads in bounded batches,
// invokes AfterFind hooks, and returns the resulting slice (an empty non-nil slice `[]T{}` when 0 rows match).
func (mq *ModelQuery[T]) Get(ctx context.Context) ([]T, error) {
	sel, chosenCols, isPartial, err := mq.buildSelectQuery(ctx, nil, true)
	if err != nil {
		return nil, err
	}
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return nil, err
	}
	rows, err := mq.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	items, scanErr := scanModelRows[T](ctx, rows, mq.meta)
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	if isPartial && len(items) > 0 {
		loadedSet := make(map[string]bool, len(chosenCols))
		for _, c := range chosenCols {
			loadedSet[shortColumnName(c)] = true
		}
		for i := range items {
			markStructPartialProjection(reflect.ValueOf(&items[i]), mq.meta, loadedSet)
		}
	}

	if len(mq.preloads) > 0 && len(items) > 0 {
		if err := mq.executePreloads(ctx, items); err != nil {
			return nil, err
		}
	}

	if err := runAfterFindHooks(ctx, mq.exec, items, mq.observer, mq.withoutHooks); err != nil {
		return nil, err
	}
	if items == nil {
		items = []T{}
	}
	return items, nil
}

// First executes a cloned query with `LIMIT 1` (never mutating mq) and returns the first row,
// or ErrNotFound (which aliases sql.ErrNoRows) if no row matches.
func (mq *ModelQuery[T]) First(ctx context.Context) (T, error) {
	var zero T
	items, err := mq.Limit(1).Get(ctx)
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, &Error{
			Kind:      KindNotFound,
			Operation: "orm_first",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("%s record not found", mq.modelTypeName()),
			Sentinel:  ErrNotFound,
		}
	}
	return items[0], nil
}

// Sole executes a cloned query with `LIMIT 2`:
//   - Returns ErrNotFound if 0 rows match.
//   - Returns the single row if 1 row matches.
//   - Returns ErrMultipleRows if more than 1 row matches.
func (mq *ModelQuery[T]) Sole(ctx context.Context) (T, error) {
	var zero T
	items, err := mq.Limit(2).Get(ctx)
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, &Error{
			Kind:      KindNotFound,
			Operation: "orm_sole",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("%s record not found", mq.modelTypeName()),
			Sentinel:  ErrNotFound,
		}
	}
	if len(items) > 1 {
		return zero, &Error{
			Kind:      KindSafetyGuard,
			Operation: "orm_sole",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("expected at most 1 %s record, but multiple matched", mq.modelTypeName()),
			Sentinel:  ErrMultipleRows,
		}
	}
	return items[0], nil
}

// Find looks up a single model by its primary key value, returning ErrNotFound when absent.
func (mq *ModelQuery[T]) Find(ctx context.Context, pkValue any) (T, error) {
	var zero T
	if mq.initErr != nil {
		return zero, mq.initErr
	}
	if len(mq.meta.pkColumns) != 1 {
		return zero, &Error{
			Kind:      KindConfig,
			Operation: "orm_find",
			Message:   fmt.Sprintf("model %s has %d primary key columns; use WhereEq for composite keys", mq.meta.modelType.Name(), len(mq.meta.pkColumns)),
		}
	}
	pkCol := mq.meta.pkColumns[0].Name
	return mq.WhereEq(pkCol, pkValue).First(ctx)
}

// Exists reports whether at least one row matches mq's predicates.
func (mq *ModelQuery[T]) Exists(ctx context.Context) (bool, error) {
	sel, _, _, err := mq.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return false, err
	}
	sel.columns = nil
	sel.orders = nil
	one := 1
	sel.limitVal = &one
	sel.offsetVal = nil

	subSQL, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return false, err
	}
	// Replace `SELECT *` in subSQL with `SELECT 1` for minimal projection overhead
	if strings.HasPrefix(subSQL, "SELECT * FROM ") {
		subSQL = "SELECT 1 FROM " + strings.TrimPrefix(subSQL, "SELECT * FROM ")
	}
	rows, err := mq.exec.Query(ctx, subSQL, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	hasRow := rows.Next()
	if err := rows.Err(); err != nil {
		return false, err
	}
	return hasRow, nil
}

// DoesntExist reports whether zero rows match mq's predicates.
func (mq *ModelQuery[T]) DoesntExist(ctx context.Context) (bool, error) {
	exists, err := mq.Exists(ctx)
	if err != nil {
		return false, err
	}
	return !exists, nil
}

// Count returns the total number of rows matching mq's predicates (ignoring Limit/Offset/OrderBy).
func (mq *ModelQuery[T]) Count(ctx context.Context) (int64, error) {
	cp := mq.clone()
	cp.orders = nil
	cp.limit = nil
	cp.offset = nil
	cp.withCounts = nil

	sel, _, _, err := cp.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return 0, err
	}
	if !cp.distinct && len(cp.groupBy) == 0 {
		sel.columns = []exprNode{{op: "COUNT", ident: "*", alias: "_rawgo_cnt"}}
		sqlStr, args, err := sel.Build(cp.exec.Dialect())
		if err != nil {
			return 0, err
		}
		return SelectScalar[int64](ctx, cp.exec, sqlStr, args...)
	}

	// For DISTINCT or GROUP BY queries, count rows of the subquery:
	subSQL, args, err := sel.Build(cp.exec.Dialect())
	if err != nil {
		return 0, err
	}
	wrapSQL := "SELECT COUNT(*) FROM (" + subSQL + ") AS _rawgo_cnt_sub"
	return SelectScalar[int64](ctx, cp.exec, wrapSQL, args...)
}

// SumDecimal computes `COALESCE(SUM(column), 0)` as an exact fixed-point Decimal.
func (mq *ModelQuery[T]) SumDecimal(ctx context.Context, column string) (Decimal, error) {
	return mq.aggregateDecimal(ctx, "SUM", column)
}

// AvgDecimal computes `AVG(column)` as an exact fixed-point Decimal (returning zero Decimal if 0 rows match).
func (mq *ModelQuery[T]) AvgDecimal(ctx context.Context, column string) (Decimal, error) {
	return mq.aggregateDecimal(ctx, "AVG", column)
}

func (mq *ModelQuery[T]) aggregateDecimal(ctx context.Context, fn, column string) (Decimal, error) {
	if err := ValidateColumnIdent(column); err != nil {
		return Decimal{}, err
	}
	cp := mq.clone()
	cp.orders = nil
	cp.limit = nil
	cp.offset = nil
	cp.withCounts = nil
	sel, _, _, err := cp.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return Decimal{}, err
	}
	sel.columns = []exprNode{{op: fn, ident: cp.qualifyColIfJoined(column), alias: "_rawgo_agg"}}
	sqlStr, args, err := sel.Build(cp.exec.Dialect())
	if err != nil {
		return Decimal{}, err
	}
	nd, err := SelectScalar[Null[Decimal]](ctx, cp.exec, sqlStr, args...)
	if err != nil {
		return Decimal{}, err
	}
	if !nd.Valid {
		return Decimal{}, nil
	}
	return nd.V, nil
}

// Min scans `MIN(column)` into dest (e.g. `*int64`, `*Decimal`, `*Null[Time]`).
func (mq *ModelQuery[T]) Min(ctx context.Context, column string, dest any) error {
	return mq.aggregateInto(ctx, "MIN", column, dest)
}

// Max scans `MAX(column)` into dest (e.g. `*int64`, `*Decimal`, `*Null[Time]`).
func (mq *ModelQuery[T]) Max(ctx context.Context, column string, dest any) error {
	return mq.aggregateInto(ctx, "MAX", column, dest)
}

func (mq *ModelQuery[T]) aggregateInto(ctx context.Context, fn, column string, dest any) error {
	if err := ValidateColumnIdent(column); err != nil {
		return err
	}
	cp := mq.clone()
	cp.orders = nil
	cp.limit = nil
	cp.offset = nil
	cp.withCounts = nil
	sel, _, _, err := cp.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return err
	}
	sel.columns = []exprNode{{op: fn, ident: cp.qualifyColIfJoined(column), alias: "_rawgo_agg"}}
	sqlStr, args, err := sel.Build(cp.exec.Dialect())
	if err != nil {
		return err
	}
	rows, err := cp.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		return ErrNotFound
	}
	if err := rows.Scan(dest); err != nil {
		return err
	}
	return rows.Close()
}

// Pluck extracts a single column from mq into a typed slice `[]V`.
func Pluck[T any, V any](ctx context.Context, mq *ModelQuery[T], column string) ([]V, error) {
	if err := ValidateColumnIdent(column); err != nil {
		return nil, err
	}
	cp := mq.clone()
	cp.selectedCols = []string{column}
	cp.rawSelects = nil
	cp.withCounts = nil
	cp.preloads = nil

	sel, _, _, err := cp.buildSelectQuery(ctx, nil, false)
	if err != nil {
		return nil, err
	}
	sqlStr, args, err := sel.Build(cp.exec.Dialect())
	if err != nil {
		return nil, err
	}
	rows, err := cp.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	return ScanAll[V](ctx, rows)
}

// SelectInto executes mq projecting only the columns mapped by ordinary struct P
// (or mq's explicit Select list if provided), and also executes any requested eager loads
// that are declared on P!
//
// Why SelectInto[T, P] is recommended for projections:
//   - Only the columns needed by P are fetched over the wire.
//   - P is a distinct Go struct type from the full write model T, making it impossible
//     at compile time to pass a partial projection P into Model[T].ReplaceModel!
func SelectInto[T any, P any](ctx context.Context, mq *ModelQuery[T]) ([]P, error) {
	pType := reflect.TypeFor[P]()
	projMeta, err := resolveModelMeta(pType)
	if err != nil {
		return nil, err
	}

	sel, _, _, err := mq.buildSelectQuery(ctx, projMeta, len(mq.preloads) > 0)
	if err != nil {
		return nil, err
	}
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return nil, err
	}
	rows, err := mq.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	items, scanErr := scanModelRows[P](ctx, rows, projMeta)
	closeErr := rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	if len(mq.preloads) > 0 && len(items) > 0 {
		if err := executePreloadsIntoSlice(ctx, mq.exec, projMeta, items, mq.preloads, mq.preloadBatchSize, mq.withTrashed, mq.onlyTrashed, mq.withoutTenantScope, mq.tenantValue, mq.hasTenantValue); err != nil {
			return nil, err
		}
	}
	if items == nil {
		items = []P{}
	}
	return items, nil
}

// FirstInto executes mq with `LIMIT 1` projecting into ordinary struct P.
func FirstInto[T any, P any](ctx context.Context, mq *ModelQuery[T]) (P, error) {
	var zero P
	items, err := SelectInto[T, P](ctx, mq.Limit(1))
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, &Error{
			Kind:      KindNotFound,
			Operation: "orm_first_into",
			Dialect:   mq.dialectName(),
			Message:   fmt.Sprintf("%s projection record not found", mq.modelTypeName()),
			Sentinel:  ErrNotFound,
		}
	}
	return items[0], nil
}

func scanModelRows[M any](ctx context.Context, rows *Rows, meta *modelMeta) ([]M, error) {
	if rows == nil || rows.Rows == nil {
		return []M{}, nil
	}
	defer rows.Close()

	if meta == nil {
		opts := rows.scanOpts
		opts.AllowUnmappedColumns = true
		return ScanAll[M](ctx, rows.WithScanOptions(opts))
	}

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	targetType := reflect.TypeFor[M]()
	isPtr := targetType.Kind() == reflect.Pointer
	elemType := targetType
	if isPtr {
		elemType = elemType.Elem()
	}

	paths := make([][]int, len(cols))
	for i, c := range cols {
		if cm, ok := meta.colByName[c]; ok {
			paths[i] = cm.IndexPath
		} else if cm, ok := meta.colByName[strings.ToLower(c)]; ok {
			paths[i] = cm.IndexPath
		} else if plan, pErr := getStructMappingPlan(elemType); pErr == nil {
			if fp, ok := plan.byColumn[c]; ok {
				paths[i] = fp.indexPath
			} else if fp, ok := plan.byLower[strings.ToLower(c)]; ok {
				paths[i] = fp.indexPath
			}
		}
	}

	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}

	opts := rows.scanOpts
	opts.AllowUnmappedColumns = true
	out := make([]M, 0, 16)

	for rows.Next() {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for i := range rawVals {
			rawVals[i] = nil
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			return nil, &Error{Kind: KindMapping, Operation: "scan_row", Cause: err}
		}
		structPtr := reflect.New(elemType)
		structVal := structPtr.Elem()
		for i, path := range paths {
			if path == nil {
				continue
			}
			fv := fieldByIndexMustAlloc(structVal, path)
			if err := convertAssignStrict(fv, rawVals[i], opts); err != nil {
				return nil, &Error{
					Kind:      KindMapping,
					Operation: "scan_field",
					Message:   fmt.Sprintf("column %q into %s", cols[i], elemType),
					Cause:     err,
				}
			}
		}
		if isPtr {
			out = append(out, structPtr.Interface().(M))
		} else {
			out = append(out, structVal.Interface().(M))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (mq *ModelQuery[T]) dialectName() string {
	if mq != nil && mq.exec != nil && mq.exec.Dialect() != nil {
		return mq.exec.Dialect().Name()
	}
	return ""
}

func (mq *ModelQuery[T]) modelTypeName() string {
	if mq != nil && mq.meta != nil {
		return mq.meta.modelType.Name()
	}
	return "model"
}

func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}
