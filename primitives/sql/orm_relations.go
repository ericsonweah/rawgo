package rawsql

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RelationQuery configures constraints, projections, ordering, per-parent limits,
// and nested eager loads for a relationship in WithConstrained, WhereHas, WhereDoesntHave, or WithCount.
type RelationQuery struct {
	selectedCols   []string
	wheres         []predConj
	orders         []OrderSpec
	perParentLimit *int
	globalLimit    *int
	ambiguousLimit bool
	withTrashed    bool
	onlyTrashed    bool
	nestedPreloads []preloadRequest
	initErr        error
}

// NewRelationQuery returns an empty, immutable *RelationQuery.
func NewRelationQuery() *RelationQuery {
	return &RelationQuery{}
}

func (rq *RelationQuery) clone() *RelationQuery {
	if rq == nil {
		return &RelationQuery{}
	}
	cp := *rq
	cp.selectedCols = slices.Clone(rq.selectedCols)
	cp.wheres = clonePredConjs(rq.wheres)
	cp.orders = slices.Clone(rq.orders)
	if rq.perParentLimit != nil {
		v := *rq.perParentLimit
		cp.perParentLimit = &v
	}
	if rq.globalLimit != nil {
		v := *rq.globalLimit
		cp.globalLimit = &v
	}
	cp.nestedPreloads = slices.Clone(rq.nestedPreloads)
	return &cp
}

// Select restricts the columns loaded on the related model.
// Required foreign/owner keys for linking the relation to its parent are automatically
// preserved during preloading even if omitted from columns.
func (rq *RelationQuery) Select(columns ...string) *RelationQuery {
	cp := rq.clone()
	for _, col := range columns {
		if err := ValidateColumnIdent(col); err != nil && cp.initErr == nil {
			cp.initErr = err
			return cp
		}
	}
	cp.selectedCols = append(cp.selectedCols, columns...)
	return cp
}

// WhereEq appends `column = ?` to the relation query.
func (rq *RelationQuery) WhereEq(column string, value any) *RelationQuery {
	if value == nil {
		return rq.WhereNull(column)
	}
	return rq.WhereOp(column, "=", value)
}

// WhereNotEq appends `column <> ?` to the relation query.
func (rq *RelationQuery) WhereNotEq(column string, value any) *RelationQuery {
	if value == nil {
		return rq.WhereNotNull(column)
	}
	return rq.WhereOp(column, "<>", value)
}

// WhereOp appends a comparison predicate (`=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `LIKE`, `NOT LIKE`).
func (rq *RelationQuery) WhereOp(column, op string, value any) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.WhereOp(column, op, value)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereIn appends `column IN (?, ...)` to the relation query.
func (rq *RelationQuery) WhereIn(column string, values ...any) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.WhereIn(column, values...)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNotIn appends `column NOT IN (?, ...)` to the relation query.
func (rq *RelationQuery) WhereNotIn(column string, values ...any) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.WhereNotIn(column, values...)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereBetween appends `column BETWEEN ? AND ?` to the relation query.
func (rq *RelationQuery) WhereBetween(column string, low, high any) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.WhereBetween(column, low, high)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNull appends `column IS NULL` to the relation query.
func (rq *RelationQuery) WhereNull(column string) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.WhereNull(column)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereNotNull appends `column IS NOT NULL` to the relation query.
func (rq *RelationQuery) WhereNotNull(column string) *RelationQuery {
	cp := rq.clone()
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
func (rq *RelationQuery) WhereGroup(fn func(g *PredicateGroup)) *RelationQuery {
	cp := rq.clone()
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
func (rq *RelationQuery) OrWhereGroup(fn func(g *PredicateGroup)) *RelationQuery {
	cp := rq.clone()
	var g PredicateGroup
	g.OrWhereGroup(fn)
	if g.err != nil && cp.initErr == nil {
		cp.initErr = g.err
		return cp
	}
	cp.wheres = append(cp.wheres, g.items...)
	return cp
}

// WhereRaw appends a parameterized raw SQL predicate.
func (rq *RelationQuery) WhereRaw(fragment string, args ...any) *RelationQuery {
	cp := rq.clone()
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

// OrderBy appends a sort specification for the related records.
func (rq *RelationQuery) OrderBy(column string, dir OrderDirection) *RelationQuery {
	cp := rq.clone()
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
			cp.initErr = &Error{Kind: KindSafetyGuard, Operation: "relation_order_by", Message: fmt.Sprintf("invalid sort direction %q", dir), Sentinel: ErrDisallowedSort}
		}
		return cp
	}
	cp.orders = append(cp.orders, OrderSpec{Column: column, Direction: normDir})
	return cp
}

// PerParentLimit limits the number of related records returned *per parent* (e.g. top 3 items per order)
// using a single SQL `ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...)` window query per batch.
func (rq *RelationQuery) PerParentLimit(n int) *RelationQuery {
	cp := rq.clone()
	if n <= 0 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "per_parent_limit", Message: "PerParentLimit(n) requires n > 0"}
		}
		return cp
	}
	cp.perParentLimit = &n
	return cp
}

// GlobalLimit sets a global SQL `LIMIT n` across the entire preload batch query.
// Most callers want PerParentLimit(n) instead so one parent does not starve other parents.
func (rq *RelationQuery) GlobalLimit(n int) *RelationQuery {
	cp := rq.clone()
	if n <= 0 {
		if cp.initErr == nil {
			cp.initErr = &Error{Kind: KindConfig, Operation: "global_limit", Message: "GlobalLimit(n) requires n > 0"}
		}
		return cp
	}
	cp.globalLimit = &n
	return cp
}

// Limit is intentionally rejected on multi-parent preloads with ErrAmbiguousRelationLimit
// because a naive global LIMIT on `WHERE parent_id IN (...)` silently starves subsequent parents.
// Call PerParentLimit(n) for per-parent top-N semantics or GlobalLimit(n) if a global cap is intended.
func (rq *RelationQuery) Limit(_ int) *RelationQuery {
	cp := rq.clone()
	cp.ambiguousLimit = true
	return cp
}

// WithTrashed includes soft-deleted related rows.
func (rq *RelationQuery) WithTrashed() *RelationQuery {
	cp := rq.clone()
	cp.withTrashed = true
	cp.onlyTrashed = false
	return cp
}

// OnlyTrashed restricts related rows to soft-deleted records.
func (rq *RelationQuery) OnlyTrashed() *RelationQuery {
	cp := rq.clone()
	cp.onlyTrashed = true
	cp.withTrashed = true
	return cp
}

// With requests nested relationships on the related model (e.g. `rq.With("Tags")`).
func (rq *RelationQuery) With(paths ...string) *RelationQuery {
	cp := rq.clone()
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			cp.nestedPreloads = append(cp.nestedPreloads, preloadRequest{path: trimmed})
		}
	}
	return cp
}

// WithConstrained requests a constrained nested relationship on the related model.
func (rq *RelationQuery) WithConstrained(path string, fn func(*RelationQuery) *RelationQuery) *RelationQuery {
	cp := rq.clone()
	trimmed := strings.TrimSpace(path)
	if trimmed != "" {
		cp.nestedPreloads = append(cp.nestedPreloads, preloadRequest{path: trimmed, constraint: fn})
	}
	return cp
}

type preloadRequest struct {
	path       string
	constraint func(*RelationQuery) *RelationQuery
}

type whereHasSpec struct {
	connector    string // "AND" or "OR"
	negated      bool   // true for WhereDoesntHave
	relationName string
	constraint   func(*RelationQuery) *RelationQuery
}

type withCountSpec struct {
	relationName string
	alias        string
	constraint   func(*RelationQuery) *RelationQuery
}

// With schedules one or more relationships (including dot-separated nested paths such as
// `"Customer"`, `"Items"`, `"Tags"`, or `"Orders.Items"`) for batch eager loading.
func (mq *ModelQuery[T]) With(paths ...string) *ModelQuery[T] {
	cp := mq.clone()
	for _, rawPath := range paths {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		cp.preloads = append(cp.preloads, preloadRequest{path: p})
	}
	return cp
}

// WithConstrained schedules a relationship (or dot-nested relationship path) for batch eager
// loading with custom filter, sort, projection, or PerParentLimit constraints.
func (mq *ModelQuery[T]) WithConstrained(path string, fn func(*RelationQuery) *RelationQuery) *ModelQuery[T] {
	cp := mq.clone()
	p := strings.TrimSpace(path)
	if p == "" {
		return cp
	}
	cp.preloads = append(cp.preloads, preloadRequest{
		path:       p,
		constraint: fn,
	})
	return cp
}

// WhereHas appends a correlated `EXISTS (SELECT 1 FROM ...)` subquery filtering parent rows
// that have at least one matching related record on relationName.
// Executes in the same single SQL round-trip as the parent query.
func (mq *ModelQuery[T]) WhereHas(relationName string, constraint ...func(*RelationQuery) *RelationQuery) *ModelQuery[T] {
	cp := mq.clone()
	var fn func(*RelationQuery) *RelationQuery
	if len(constraint) > 0 {
		fn = constraint[0]
	}
	cp.whereHasList = append(cp.whereHasList, whereHasSpec{
		connector:    "AND",
		negated:      false,
		relationName: strings.TrimSpace(relationName),
		constraint:   fn,
	})
	return cp
}

// WhereDoesntHave appends a correlated `NOT EXISTS (SELECT 1 FROM ...)` subquery filtering
// parent rows that have zero matching related records on relationName.
func (mq *ModelQuery[T]) WhereDoesntHave(relationName string, constraint ...func(*RelationQuery) *RelationQuery) *ModelQuery[T] {
	cp := mq.clone()
	var fn func(*RelationQuery) *RelationQuery
	if len(constraint) > 0 {
		fn = constraint[0]
	}
	cp.whereHasList = append(cp.whereHasList, whereHasSpec{
		connector:    "AND",
		negated:      true,
		relationName: strings.TrimSpace(relationName),
		constraint:   fn,
	})
	return cp
}

// WithCount adds a correlated `(SELECT COUNT(*) FROM ...) AS <relation_snake>_count` subquery
// column to the parent SELECT list (0 extra round-trips!).
// If the model struct has a field tagged `db:"<relation_snake>_count"` or `orm:"count:<RelationName>"`,
// the count is scanned directly into that field.
func (mq *ModelQuery[T]) WithCount(relationName string, constraint ...func(*RelationQuery) *RelationQuery) *ModelQuery[T] {
	relName := strings.TrimSpace(relationName)
	alias := toSnakeCase(relName) + "_count"
	if mq.meta != nil {
		if cf, ok := mq.meta.countFields[relName]; ok && cf.Name != "" {
			alias = cf.Name
		}
	}
	return mq.WithCountAs(relName, alias, constraint...)
}

// WithCountAs adds a correlated `(SELECT COUNT(*) FROM ...) AS <alias>` subquery column
// to the parent SELECT list.
func (mq *ModelQuery[T]) WithCountAs(relationName, alias string, constraint ...func(*RelationQuery) *RelationQuery) *ModelQuery[T] {
	cp := mq.clone()
	if err := ValidateSimpleIdent(alias); err != nil && cp.initErr == nil {
		cp.initErr = err
		return cp
	}
	var fn func(*RelationQuery) *RelationQuery
	if len(constraint) > 0 {
		fn = constraint[0]
	}
	cp.withCounts = append(cp.withCounts, withCountSpec{
		relationName: strings.TrimSpace(relationName),
		alias:        alias,
		constraint:   fn,
	})
	return cp
}

func topRelationSegment(path string) string {
	if idx := strings.IndexByte(path, '.'); idx >= 0 {
		return path[:idx]
	}
	return path
}

func splitRelationPath(path string) (string, string) {
	if idx := strings.IndexByte(path, '.'); idx >= 0 {
		return path[:idx], path[idx+1:]
	}
	return path, ""
}

// ============================================================================
// Correlated Subquery Builders for WhereHas / WhereDoesntHave / WithCount
// ============================================================================

func (mq *ModelQuery[T]) appendWhereHasClauses(ctx context.Context, sel *SelectQuery, hasTenant bool, tenantVal any) error {
	for _, spec := range mq.whereHasList {
		subSQL, subArgs, err := mq.buildCorrelatedRelationSubquery(ctx, spec.relationName, spec.constraint, "1", hasTenant, tenantVal)
		if err != nil {
			return err
		}
		prefix := "EXISTS ("
		if spec.negated {
			prefix = "NOT EXISTS ("
		}
		*sel = (*sel).WhereRaw(prefix+subSQL+")", subArgs...)
	}
	return nil
}

func (mq *ModelQuery[T]) appendWithCountSubqueries(ctx context.Context, sel *SelectQuery, hasTenant bool, tenantVal any) error {
	d := mq.exec.Dialect()
	for _, wc := range mq.withCounts {
		subSQL, subArgs, err := mq.buildCorrelatedRelationSubquery(ctx, wc.relationName, wc.constraint, "COUNT(*)", hasTenant, tenantVal)
		if err != nil {
			return err
		}
		qAlias, err := d.QuoteIdent(wc.alias)
		if err != nil {
			return err
		}
		(*sel).columns = append((*sel).columns, exprNode{
			isRaw: true,
			raw:   Raw("("+subSQL+") AS "+qAlias, subArgs...),
		})
	}
	return nil
}

func (mq *ModelQuery[T]) buildCorrelatedRelationSubquery(
	_ context.Context,
	relationName string,
	constraint func(*RelationQuery) *RelationQuery,
	selectExprStr string,
	hasTenant bool,
	tenantVal any,
) (string, []any, error) {
	rel, ok := mq.meta.relations[relationName]
	if !ok {
		return "", nil, &Error{
			Kind:      KindMapping,
			Operation: "where_has",
			Message:   fmt.Sprintf("unknown relationship %q on model %s", relationName, mq.meta.modelType.Name()),
		}
	}
	targetMeta, err := resolveModelMeta(rel.TargetType)
	if err != nil {
		return "", nil, err
	}

	rq := NewRelationQuery()
	if constraint != nil {
		if next := constraint(rq); next != nil {
			rq = next
		}
	}
	if rq.initErr != nil {
		return "", nil, rq.initErr
	}

	d := mq.exec.Dialect()
	parentRef, err := d.QuoteIdent(mq.baseTableRef())
	if err != nil {
		return "", nil, err
	}
	targetAlias := "_rel_" + toSnakeCase(rel.Name)
	qTargetTable, err := d.QuoteIdent(targetMeta.tableName)
	if err != nil {
		return "", nil, err
	}
	qTargetAlias, err := d.QuoteIdent(targetAlias)
	if err != nil {
		return "", nil, err
	}

	var b strings.Builder
	var args []any

	b.WriteString("SELECT ")
	b.WriteString(selectExprStr)
	b.WriteString(" FROM ")
	b.WriteString(qTargetTable)
	b.WriteString(" AS ")
	b.WriteString(qTargetAlias)

	switch rel.Kind {
	case RelationBelongsTo:
		qOwner, err := d.QuoteIdent(rel.OwnerKey)
		if err != nil {
			return "", nil, err
		}
		qFK, err := d.QuoteIdent(rel.ForeignKey)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(" WHERE ")
		b.WriteString(qTargetAlias + "." + qOwner + " = " + parentRef + "." + qFK)

	case RelationHasOne, RelationHasMany:
		qFK, err := d.QuoteIdent(rel.ForeignKey)
		if err != nil {
			return "", nil, err
		}
		qLocal, err := d.QuoteIdent(rel.LocalKey)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(" WHERE ")
		b.WriteString(qTargetAlias + "." + qFK + " = " + parentRef + "." + qLocal)

	case RelationManyToMany:
		qPivot, err := d.QuoteIdent(rel.PivotTable)
		if err != nil {
			return "", nil, err
		}
		pivotAlias := "_piv_" + toSnakeCase(rel.Name)
		qPivotAlias, _ := d.QuoteIdent(pivotAlias)
		qRelPivotKey, err := d.QuoteIdent(rel.RelatedPivotKey)
		if err != nil {
			return "", nil, err
		}
		qRelKey, err := d.QuoteIdent(rel.RelatedKey)
		if err != nil {
			return "", nil, err
		}
		qFK, err := d.QuoteIdent(rel.ForeignKey)
		if err != nil {
			return "", nil, err
		}
		qLocal, err := d.QuoteIdent(rel.LocalKey)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(" INNER JOIN ")
		b.WriteString(qPivot + " AS " + qPivotAlias)
		b.WriteString(" ON " + qPivotAlias + "." + qRelPivotKey + " = " + qTargetAlias + "." + qRelKey)
		b.WriteString(" WHERE ")
		b.WriteString(qPivotAlias + "." + qFK + " = " + parentRef + "." + qLocal)
	}

	// Enforce tenant scope on related table when both parent query has tenant and related model is tenant-scoped
	if hasTenant && targetMeta.tenantCol != nil {
		qTen, err := d.QuoteIdent(targetMeta.tenantCol.Name)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(" AND " + qTargetAlias + "." + qTen + " = ?")
		args = append(args, tenantVal)
	}

	// Enforce soft-delete scope on related table
	if targetMeta.softDeleteCol != nil {
		qSD, err := d.QuoteIdent(targetMeta.softDeleteCol.Name)
		if err != nil {
			return "", nil, err
		}
		if rq.onlyTrashed {
			b.WriteString(" AND " + qTargetAlias + "." + qSD + " IS NOT NULL")
		} else if !rq.withTrashed && !mq.withTrashed {
			b.WriteString(" AND " + qTargetAlias + "." + qSD + " IS NULL")
		}
	}

	// Append user RelationQuery WHERE clauses inside a parenthesized group
	if len(rq.wheres) > 0 {
		qualified := qualifyPredsWithAlias(rq.wheres, targetAlias, targetMeta)
		var wBuf strings.Builder
		var wArgs []any
		qDialect := canonicalQuestionWrapper{Dialect: d}
		if err := renderPredList(qDialect, qualified, &wBuf, &wArgs); err != nil {
			return "", nil, err
		}
		b.WriteString(" AND (")
		b.WriteString(wBuf.String())
		b.WriteByte(')')
		args = append(args, wArgs...)
	}

	return b.String(), args, nil
}

func qualifyPredsWithAlias(items []predConj, alias string, meta *modelMeta) []predConj {
	out := make([]predConj, len(items))
	for i, item := range items {
		cp := item
		switch p := item.pred.(type) {
		case cmpPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, ok := meta.colByName[p.col]; ok {
					p.col = alias + "." + p.col
				}
			}
			cp.pred = p
		case nullPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, ok := meta.colByName[p.col]; ok {
					p.col = alias + "." + p.col
				}
			}
			cp.pred = p
		case betweenPred:
			if !strings.ContainsRune(p.col, '.') {
				if _, ok := meta.colByName[p.col]; ok {
					p.col = alias + "." + p.col
				}
			}
			cp.pred = p
		case inPred:
			p.vals = slices.Clone(p.vals)
			if !strings.ContainsRune(p.col, '.') {
				if _, ok := meta.colByName[p.col]; ok {
					p.col = alias + "." + p.col
				}
			}
			cp.pred = p
		case rawPred:
			p.expr = Raw(p.expr.SQL, p.expr.Args...)
			cp.pred = p
		case groupPred:
			p.items = qualifyPredsWithAlias(p.items, alias, meta)
			cp.pred = p
		}
		out[i] = cp
	}
	return out
}

// ============================================================================
// Batch Eager Loading (BelongsTo, HasOne, HasMany, ManyToMany + PerParentLimit)
// ============================================================================

func (mq *ModelQuery[T]) inspectPreloadPlans(ctx context.Context, hasTenant bool) ([]RelationPlanInspection, error) {
	tenantVal, _, _ := mq.effectiveTenant(ctx)
	return buildRelationPlanInspections(mq.exec.Dialect(), mq.meta, mq.preloads, mq.preloadBatchSize, hasTenant, tenantVal, mq.withTrashed, "")
}

func buildRelationPlanInspections(
	d Dialect,
	parentMeta *modelMeta,
	preloads []preloadRequest,
	batchSize int,
	hasTenant bool,
	tenantVal any,
	parentWithTrashed bool,
	prefix string,
) ([]RelationPlanInspection, error) {
	grouped, order, err := groupPreloadRequests(parentMeta, preloads)
	if err != nil {
		return nil, err
	}
	var out []RelationPlanInspection
	for _, topName := range order {
		grp := grouped[topName]
		rel := parentMeta.relations[topName]
		targetMeta, err := resolveModelMeta(rel.TargetType)
		if err != nil {
			return nil, err
		}
		rq, err := buildMergedRelationQuery(grp, parentWithTrashed)
		if err != nil {
			return nil, err
		}
		fullPath := topName
		if prefix != "" {
			fullPath = prefix + "." + topName
		}
		strategy := "where_in"
		perParent := 0
		if rq.perParentLimit != nil {
			perParent = *rq.perParentLimit
			if rel.Kind == RelationManyToMany {
				strategy = "many_to_many_window"
			} else {
				strategy = "window_per_parent"
			}
		} else if rel.Kind == RelationManyToMany {
			strategy = "many_to_many_join"
		}
		sqlStr, args, err := buildPreloadBatchSQL(d, rel, targetMeta, rq, []any{"<parent_key>"}, hasTenant, tenantVal)
		if err != nil {
			return nil, err
		}
		refKey := rel.LocalKey
		if rel.Kind == RelationBelongsTo {
			refKey = rel.OwnerKey
		}
		out = append(out, RelationPlanInspection{
			Path:            fullPath,
			Kind:            rel.Kind,
			TargetTable:     targetMeta.tableName,
			Strategy:        strategy,
			ForeignKey:      rel.ForeignKey,
			ReferenceKey:    refKey,
			PerParentLimit:  perParent,
			BatchSize:       batchSize,
			TemplateSQL:     sqlStr,
			TemplateArgBase: len(args),
		})
		if len(rq.nestedPreloads) > 0 {
			nestedPlans, err := buildRelationPlanInspections(d, targetMeta, rq.nestedPreloads, batchSize, hasTenant, tenantVal, parentWithTrashed, fullPath)
			if err != nil {
				return nil, err
			}
			out = append(out, nestedPlans...)
		}
	}
	return out, nil
}

func (mq *ModelQuery[T]) executePreloads(ctx context.Context, items []T) error {
	return executePreloadsIntoSlice(
		ctx,
		mq.exec,
		mq.meta,
		items,
		mq.preloads,
		mq.preloadBatchSize,
		mq.withTrashed,
		mq.onlyTrashed,
		mq.withoutTenantScope,
		mq.tenantValue,
		mq.hasTenantValue,
	)
}

func executePreloadsIntoSlice[S any](
	ctx context.Context,
	exec Executor,
	parentMeta *modelMeta,
	items []S,
	preloads []preloadRequest,
	batchSize int,
	withTrashed bool,
	onlyTrashed bool,
	withoutTenant bool,
	tenantVal any,
	hasTenantVal bool,
) error {
	if len(items) == 0 || len(preloads) == 0 {
		return nil
	}
	ptrs := make([]reflect.Value, len(items))
	sliceVal := reflect.ValueOf(items)
	for i := 0; i < len(items); i++ {
		ptrs[i] = sliceVal.Index(i).Addr()
	}

	effectiveTenant := tenantVal
	hasTenant := !withoutTenant && hasTenantVal && tenantVal != nil
	if !withoutTenant && !hasTenant {
		if ctxTen, ok := TenantFromContext(ctx); ok && ctxTen != nil {
			effectiveTenant = ctxTen
			hasTenant = true
		}
	}

	return executePreloadsOnReflectPtrs(ctx, exec, parentMeta, ptrs, preloads, batchSize, withTrashed, onlyTrashed, hasTenant, effectiveTenant, "")
}

type groupedPreloadSpec struct {
	topName     string
	constraints []func(*RelationQuery) *RelationQuery
	nested      []preloadRequest
}

func groupPreloadRequests(parentMeta *modelMeta, preloads []preloadRequest) (map[string]*groupedPreloadSpec, []string, error) {
	grouped := make(map[string]*groupedPreloadSpec, len(preloads))
	var order []string
	for _, pre := range preloads {
		top, rest := splitRelationPath(pre.path)
		if _, ok := parentMeta.relations[top]; !ok {
			return nil, nil, &Error{
				Kind:      KindMapping,
				Operation: "preload",
				Message:   fmt.Sprintf("unknown relationship %q on model %s", top, parentMeta.modelType.Name()),
			}
		}
		g, exists := grouped[top]
		if !exists {
			g = &groupedPreloadSpec{topName: top}
			grouped[top] = g
			order = append(order, top)
		}
		if rest == "" {
			if pre.constraint != nil {
				g.constraints = append(g.constraints, pre.constraint)
			}
		} else {
			g.nested = append(g.nested, preloadRequest{
				path:       rest,
				constraint: pre.constraint,
			})
		}
	}
	return grouped, order, nil
}

func buildMergedRelationQuery(grp *groupedPreloadSpec, parentWithTrashed bool) (*RelationQuery, error) {
	rq := NewRelationQuery()
	if parentWithTrashed {
		rq = rq.WithTrashed()
	}
	for _, fn := range grp.constraints {
		if fn != nil {
			next := fn(rq.clone())
			if next != nil {
				rq = next
			}
		}
	}
	if rq.initErr != nil {
		return nil, rq.initErr
	}
	if rq.ambiguousLimit {
		return nil, &Error{
			Kind:      KindSafetyGuard,
			Operation: "preload",
			Message:   fmt.Sprintf("preload %q called ambiguous Limit(); use PerParentLimit(n) for per-parent semantics or GlobalLimit(n)", grp.topName),
			Sentinel:  ErrAmbiguousRelationLimit,
		}
	}
	rq.nestedPreloads = append(rq.nestedPreloads, grp.nested...)
	return rq, nil
}

func executePreloadsOnReflectPtrs(
	ctx context.Context,
	exec Executor,
	parentMeta *modelMeta,
	parentPtrs []reflect.Value,
	preloads []preloadRequest,
	batchSize int,
	parentWithTrashed bool,
	_ bool,
	hasTenant bool,
	tenantVal any,
	pathPrefix string,
) error {
	if len(parentPtrs) == 0 || len(preloads) == 0 {
		return nil
	}
	if batchSize <= 0 {
		batchSize = DefaultMaxBatchRows
	}

	grouped, order, err := groupPreloadRequests(parentMeta, preloads)
	if err != nil {
		return err
	}

	for _, topName := range order {
		grp := grouped[topName]
		rel := parentMeta.relations[topName]
		targetMeta, err := resolveModelMeta(rel.TargetType)
		if err != nil {
			return err
		}
		rq, err := buildMergedRelationQuery(grp, parentWithTrashed)
		if err != nil {
			return err
		}

		fullPath := topName
		if pathPrefix != "" {
			fullPath = pathPrefix + "." + topName
		}

		// Initialize slice fields to non-nil empty slice `[]Target{}` on all parents
		// so callers can distinguish an eager-loaded empty slice (`!= nil`, `len == 0`)
		// from an unloaded relation (`== nil`).
		if rel.IsSlice {
			emptySlice := reflect.MakeSlice(rel.FieldType, 0, 0)
			for _, pPtr := range parentPtrs {
				fVal := fieldByIndexMustAlloc(pPtr.Elem(), rel.FieldIndexPath)
				if fVal.CanSet() {
					fVal.Set(emptySlice)
				}
			}
		}

		// Determine parent key column on parentMeta
		parentKeyColName := rel.LocalKey
		if rel.Kind == RelationBelongsTo {
			parentKeyColName = rel.ForeignKey
		}
		parentKeyCol, ok := parentMeta.colByName[parentKeyColName]
		if !ok {
			return &Error{
				Kind:      KindMapping,
				Operation: "preload",
				Message:   fmt.Sprintf("parent model %s lacks column %q required for relation %q", parentMeta.modelType.Name(), parentKeyColName, fullPath),
				Sentinel:  ErrMissingRelationKey,
			}
		}

		// Collect deduplicated non-null parent keys while mapping key -> parent indices
		var uniqueKeys []any
		keySeen := make(map[any]bool, len(parentPtrs))
		parentsByKey := make(map[any][]int, len(parentPtrs))

		for idx, pPtr := range parentPtrs {
			fv, ok := fieldByIndexReadOnly(pPtr.Elem(), parentKeyCol.IndexPath)
			if !ok {
				continue
			}
			keyVal, valid := unwrapComparableKey(fv)
			if !valid {
				continue
			}
			if !keySeen[keyVal] {
				keySeen[keyVal] = true
				uniqueKeys = append(uniqueKeys, keyVal)
			}
			parentsByKey[keyVal] = append(parentsByKey[keyVal], idx)
		}

		strategy := "where_in"
		if rq.perParentLimit != nil {
			if rel.Kind == RelationManyToMany {
				strategy = "many_to_many_window"
			} else {
				strategy = "window_per_parent"
			}
		} else if rel.Kind == RelationManyToMany {
			strategy = "many_to_many_join"
		}

		startRel := time.Now()
		if len(uniqueKeys) == 0 {
			if tracker := TrackerFromContext(ctx); tracker != nil {
				tracker.recordRelationSummary(RelationLoadSummary{
					RelationPath:    fullPath,
					RelationKind:    string(rel.Kind),
					Strategy:        strategy,
					ParentCount:     len(parentPtrs),
					UniqueKeys:      0,
					BatchSplits:     0,
					QueriesExecuted: 0,
					RowsLoaded:      0,
					Duration:        time.Since(startRel),
				})
			}
			continue
		}

		preloadCtx := withPreloadAnnotation(ctx, fullPath)
		var loadedChildPtrs []reflect.Value
		batches := 0
		queriesRun := 0
		rowsLoaded := 0

		for start := 0; start < len(uniqueKeys); start += batchSize {
			end := min(start+batchSize, len(uniqueKeys))
			chunkKeys := uniqueKeys[start:end]
			batches++

			sqlStr, args, err := buildPreloadBatchSQL(exec.Dialect(), rel, targetMeta, rq, chunkKeys, hasTenant, tenantVal)
			if err != nil {
				return err
			}

			rows, err := exec.Query(preloadCtx, sqlStr, args...)
			queriesRun++
			if err != nil {
				return err
			}

			batchChildren, err := scanAndAttachPreloadRows(rows, rel, targetMeta, parentPtrs, parentsByKey)
			closeErr := rows.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			rowsLoaded += len(batchChildren)
			loadedChildPtrs = append(loadedChildPtrs, batchChildren...)
		}

		if tracker := TrackerFromContext(ctx); tracker != nil {
			tracker.recordRelationSummary(RelationLoadSummary{
				RelationPath:    fullPath,
				RelationKind:    string(rel.Kind),
				Strategy:        strategy,
				ParentCount:     len(parentPtrs),
				UniqueKeys:      len(uniqueKeys),
				BatchSplits:     batches,
				QueriesExecuted: queriesRun,
				RowsLoaded:      rowsLoaded,
				Duration:        time.Since(startRel),
			})
		}

		// Execute nested preloads on all loaded children!
		if len(rq.nestedPreloads) > 0 && len(loadedChildPtrs) > 0 {
			if err := executePreloadsOnReflectPtrs(
				ctx,
				exec,
				targetMeta,
				loadedChildPtrs,
				rq.nestedPreloads,
				batchSize,
				rq.withTrashed,
				rq.onlyTrashed,
				hasTenant,
				tenantVal,
				fullPath,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func buildPreloadBatchSQL(
	d Dialect,
	rel *relationMeta,
	targetMeta *modelMeta,
	rq *RelationQuery,
	chunkKeys []any,
	hasTenant bool,
	tenantVal any,
) (string, []any, error) {
	// Determine columns to select on targetMeta
	var chosenCols []string
	if len(rq.selectedCols) > 0 {
		chosenCols = slices.Clone(rq.selectedCols)
	} else {
		for _, c := range targetMeta.columns {
			if c.CountOfRel == "" {
				chosenCols = append(chosenCols, c.Name)
			}
		}
	}

	// Ensure match key is always present in chosenCols
	matchKey := rel.ForeignKey
	if rel.Kind == RelationBelongsTo {
		matchKey = rel.OwnerKey
	} else if rel.Kind == RelationManyToMany {
		matchKey = rel.RelatedKey
	}
	hasMatchKey := false
	for _, c := range chosenCols {
		if shortColumnName(c) == matchKey {
			hasMatchKey = true
			break
		}
	}
	if !hasMatchKey {
		chosenCols = append(chosenCols, matchKey)
	}

	// Determine effective ORDER BY (defaulting to deterministic PK tie-breaker)
	orders := slices.Clone(rq.orders)
	if len(orders) == 0 && len(rel.DefaultOrder) > 0 {
		orders = slices.Clone(rel.DefaultOrder)
	}
	if len(targetMeta.pkColumns) > 0 {
		pkName := targetMeta.pkColumns[0].Name
		hasPKOrder := false
		for _, ord := range orders {
			if shortColumnName(ord.Column) == pkName {
				hasPKOrder = true
				break
			}
		}
		if !hasPKOrder {
			orders = append(orders, OrderSpec{Column: pkName, Direction: Asc})
		}
	}

	// Case 1: ManyToMany
	if rel.Kind == RelationManyToMany {
		return buildManyToManyPreloadSQL(d, rel, targetMeta, rq, chosenCols, orders, chunkKeys, hasTenant, tenantVal)
	}

	// Case 2: BelongsTo / HasOne / HasMany without PerParentLimit
	if rq.perParentLimit == nil {
		sel := Select(chosenCols...).From(targetMeta.tableName)
		if hasTenant && targetMeta.tenantCol != nil {
			sel = sel.WhereEq(targetMeta.tenantCol.Name, tenantVal)
		}
		if targetMeta.softDeleteCol != nil {
			if rq.onlyTrashed {
				sel = sel.WhereNotNull(targetMeta.softDeleteCol.Name)
			} else if !rq.withTrashed {
				sel = sel.WhereNull(targetMeta.softDeleteCol.Name)
			}
		}
		sel = sel.WhereIn(matchKey, chunkKeys...)
		if len(rq.wheres) > 0 {
			sel.wheres = append(sel.wheres, predConj{
				pred: groupPred{items: clonePredConjs(rq.wheres)},
			})
		}
		for _, ord := range orders {
			sel = sel.OrderBy(ord.Column, ord.Direction == Desc)
		}
		if rq.globalLimit != nil {
			sel = sel.Limit(*rq.globalLimit)
		}
		return sel.Build(d)
	}

	// Case 3: PerParentLimit(k) using SQL ROW_NUMBER() OVER (PARTITION BY matchKey ORDER BY ...)
	return buildWindowPerParentPreloadSQL(d, targetMeta, rq, chosenCols, matchKey, orders, chunkKeys, hasTenant, tenantVal)
}

func buildWindowPerParentPreloadSQL(
	d Dialect,
	targetMeta *modelMeta,
	rq *RelationQuery,
	chosenCols []string,
	partitionCol string,
	orders []OrderSpec,
	chunkKeys []any,
	hasTenant bool,
	tenantVal any,
) (string, []any, error) {
	qPartCol, err := d.QuoteIdent(partitionCol)
	if err != nil {
		return "", nil, err
	}
	var orderParts []string
	for _, ord := range orders {
		qOrdCol, err := d.QuoteIdent(ord.Column)
		if err != nil {
			return "", nil, err
		}
		orderParts = append(orderParts, qOrdCol+" "+string(ord.Direction))
	}
	orderClause := strings.Join(orderParts, ", ")
	rnExpr := "ROW_NUMBER() OVER (PARTITION BY " + qPartCol + " ORDER BY " + orderClause + ") AS _rawgo_rn"

	inner := Select(chosenCols...).From(targetMeta.tableName)
	inner.columns = append(inner.columns, exprNode{isRaw: true, raw: Raw(rnExpr)})
	if hasTenant && targetMeta.tenantCol != nil {
		inner = inner.WhereEq(targetMeta.tenantCol.Name, tenantVal)
	}
	if targetMeta.softDeleteCol != nil {
		if rq.onlyTrashed {
			inner = inner.WhereNotNull(targetMeta.softDeleteCol.Name)
		} else if !rq.withTrashed {
			inner = inner.WhereNull(targetMeta.softDeleteCol.Name)
		}
	}
	inner = inner.WhereIn(partitionCol, chunkKeys...)
	if len(rq.wheres) > 0 {
		inner.wheres = append(inner.wheres, predConj{
			pred: groupPred{items: clonePredConjs(rq.wheres)},
		})
	}

	// Build inner SQL with Question placeholders first, then wrap and rebind for d!
	qDialect := canonicalQuestionWrapper{Dialect: d}
	innerSQL, innerArgs, err := inner.Build(qDialect)
	if err != nil {
		return "", nil, err
	}

	var outerCols []string
	for _, c := range chosenCols {
		qc, err := d.QuoteIdent(shortColumnName(c))
		if err != nil {
			return "", nil, err
		}
		outerCols = append(outerCols, "_rawgo_win."+qc)
	}

	rawOuter := "SELECT " + strings.Join(outerCols, ", ") +
		" FROM (" + innerSQL + ") AS _rawgo_win WHERE _rawgo_win._rawgo_rn <= ? ORDER BY _rawgo_win." + qPartCol + " ASC, _rawgo_win._rawgo_rn ASC"
	allArgs := append(innerArgs, *rq.perParentLimit)
	rebound, _ := Rebind(d, rawOuter)
	return rebound, allArgs, nil
}

func buildManyToManyPreloadSQL(
	d Dialect,
	rel *relationMeta,
	targetMeta *modelMeta,
	rq *RelationQuery,
	chosenCols []string,
	orders []OrderSpec,
	chunkKeys []any,
	hasTenant bool,
	tenantVal any,
) (string, []any, error) {
	sel := Select().From(targetMeta.tableName)
	for _, c := range chosenCols {
		sel = sel.Columns(targetMeta.tableName + "." + shortColumnName(c))
	}
	qPivotTable, err := d.QuoteIdent(rel.PivotTable)
	if err != nil {
		return "", nil, err
	}
	qPivotFK, err := d.QuoteIdent(rel.ForeignKey)
	if err != nil {
		return "", nil, err
	}
	qPivotAlias, _ := d.QuoteIdent("_rawgo_pivot_fk")
	sel.columns = append(sel.columns, exprNode{
		isRaw: true,
		raw:   Raw(qPivotTable + "." + qPivotFK + " AS " + qPivotAlias),
	})

	sel = sel.InnerJoin(
		rel.PivotTable,
		rel.PivotTable+"."+rel.RelatedPivotKey,
		"=",
		targetMeta.tableName+"."+rel.RelatedKey,
	)

	if hasTenant && targetMeta.tenantCol != nil {
		sel = sel.WhereEq(targetMeta.tableName+"."+targetMeta.tenantCol.Name, tenantVal)
	}
	if targetMeta.softDeleteCol != nil {
		sdCol := targetMeta.tableName + "." + targetMeta.softDeleteCol.Name
		if rq.onlyTrashed {
			sel = sel.WhereNotNull(sdCol)
		} else if !rq.withTrashed {
			sel = sel.WhereNull(sdCol)
		}
	}
	sel = sel.WhereIn(rel.PivotTable+"."+rel.ForeignKey, chunkKeys...)

	if len(rq.wheres) > 0 {
		qualified := qualifyPredsWithAlias(rq.wheres, targetMeta.tableName, targetMeta)
		sel.wheres = append(sel.wheres, predConj{
			pred: groupPred{items: qualified},
		})
	}

	if rq.perParentLimit == nil {
		sel = sel.OrderBy(rel.PivotTable+"."+rel.ForeignKey, false)
		for _, ord := range orders {
			col := ord.Column
			if !strings.ContainsRune(col, '.') {
				col = targetMeta.tableName + "." + col
			}
			sel = sel.OrderBy(col, ord.Direction == Desc)
		}
		if rq.globalLimit != nil {
			sel = sel.Limit(*rq.globalLimit)
		}
		return sel.Build(d)
	}

	// PerParentLimit on ManyToMany via ROW_NUMBER() OVER (PARTITION BY pivot.fk ORDER BY ...)
	var orderParts []string
	for _, ord := range orders {
		col := ord.Column
		if !strings.ContainsRune(col, '.') {
			col = targetMeta.tableName + "." + col
		}
		qCol, err := d.QuoteIdent(col)
		if err != nil {
			return "", nil, err
		}
		orderParts = append(orderParts, qCol+" "+string(ord.Direction))
	}
	rnExpr := "ROW_NUMBER() OVER (PARTITION BY " + qPivotTable + "." + qPivotFK + " ORDER BY " + strings.Join(orderParts, ", ") + ") AS _rawgo_rn"
	sel.columns = append(sel.columns, exprNode{isRaw: true, raw: Raw(rnExpr)})

	qDialect := canonicalQuestionWrapper{Dialect: d}
	innerSQL, innerArgs, err := sel.Build(qDialect)
	if err != nil {
		return "", nil, err
	}

	var outerCols []string
	for _, c := range chosenCols {
		qc, err := d.QuoteIdent(shortColumnName(c))
		if err != nil {
			return "", nil, err
		}
		outerCols = append(outerCols, "_rawgo_win."+qc)
	}
	outerCols = append(outerCols, "_rawgo_win."+qPivotAlias)

	rawOuter := "SELECT " + strings.Join(outerCols, ", ") +
		" FROM (" + innerSQL + ") AS _rawgo_win WHERE _rawgo_win._rawgo_rn <= ? ORDER BY _rawgo_win." + qPivotAlias + " ASC, _rawgo_win._rawgo_rn ASC"
	allArgs := append(innerArgs, *rq.perParentLimit)
	rebound, _ := Rebind(d, rawOuter)
	return rebound, allArgs, nil
}

func scanAndAttachPreloadRows(
	rows *Rows,
	rel *relationMeta,
	targetMeta *modelMeta,
	parentPtrs []reflect.Value,
	parentsByKey map[any][]int,
) ([]reflect.Value, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, WrapError("preload_columns", rows.dialect.Name(), rows.target, err)
	}

	pivotFKIdx := -1
	fieldIndices := make([][]int, len(cols))
	for i, c := range cols {
		if strings.EqualFold(c, "_rawgo_pivot_fk") {
			pivotFKIdx = i
			continue
		}
		if cm, ok := targetMeta.colByName[c]; ok {
			fieldIndices[i] = cm.IndexPath
		} else if cm, ok := targetMeta.colByName[strings.ToLower(c)]; ok {
			fieldIndices[i] = cm.IndexPath
		} else if plan, pErr := getStructMappingPlan(rel.TargetType); pErr == nil {
			if fp, ok := plan.byColumn[c]; ok {
				fieldIndices[i] = fp.indexPath
			} else if fp, ok := plan.byLower[strings.ToLower(c)]; ok {
				fieldIndices[i] = fp.indexPath
			}
		}
	}

	matchColName := rel.ForeignKey
	if rel.Kind == RelationBelongsTo {
		matchColName = rel.OwnerKey
	}
	var matchColPath []int
	if mc, ok := targetMeta.colByName[matchColName]; ok {
		matchColPath = mc.IndexPath
	}

	rawVals := make([]any, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}

	opts := rows.scanOpts
	opts.AllowUnmappedColumns = true
	var loadedChildPtrs []reflect.Value

	for rows.Next() {
		for i := range rawVals {
			rawVals[i] = nil
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			return nil, WrapError("preload_scan", rows.dialect.Name(), rows.target, err)
		}

		childPtr := reflect.New(rel.TargetType)
		childElem := childPtr.Elem()
		var pivotKeyRaw any

		for i := range cols {
			if i == pivotFKIdx {
				pivotKeyRaw = rawVals[i]
				continue
			}
			path := fieldIndices[i]
			if path == nil {
				continue
			}
			fv := fieldByIndexMustAlloc(childElem, path)
			if err := convertAssignStrict(fv, rawVals[i], opts); err != nil {
				return nil, &Error{
					Kind:      KindMapping,
					Operation: "preload_scan_field",
					Message:   fmt.Sprintf("column %q into %s", cols[i], rel.TargetType),
					Cause:     err,
				}
			}
		}

		var matchVal any
		var validKey bool
		if rel.Kind == RelationManyToMany && pivotFKIdx >= 0 {
			matchVal, validKey = normalizeRawPivotKey(pivotKeyRaw, parentPtrs, parentsByKey)
		} else if matchColPath != nil {
			if fv, ok := fieldByIndexReadOnly(childElem, matchColPath); ok {
				matchVal, validKey = unwrapComparableKey(fv)
			}
		}
		if !validKey {
			continue
		}

		parentIdxs := parentsByKey[matchVal]
		if len(parentIdxs) == 0 {
			continue
		}

		loadedChildPtrs = append(loadedChildPtrs, childPtr)
		for _, pIdx := range parentIdxs {
			pElem := parentPtrs[pIdx].Elem()
			relField := fieldByIndexMustAlloc(pElem, rel.FieldIndexPath)
			if !relField.CanSet() {
				continue
			}
			if rel.IsSlice {
				if rel.IsPointer {
					relField.Set(reflect.Append(relField, childPtr))
				} else {
					// Append value and track address inside slice for nested preloading
					newSlice := reflect.Append(relField, childElem)
					relField.Set(newSlice)
					lastIdx := relField.Len() - 1
					loadedChildPtrs[len(loadedChildPtrs)-1] = relField.Index(lastIdx).Addr()
				}
			} else {
				// BelongsTo or HasOne: assign first matching row in deterministic order
				if rel.IsPointer {
					if relField.IsNil() {
						relField.Set(childPtr)
					}
				} else {
					if relField.IsZero() {
						relField.Set(childElem)
						loadedChildPtrs[len(loadedChildPtrs)-1] = relField.Addr()
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return loadedChildPtrs, nil
}

func normalizeRawPivotKey(raw any, _ []reflect.Value, parentsByKey map[any][]int) (any, bool) {
	if raw == nil {
		return nil, false
	}
	if b, ok := raw.([]byte); ok {
		s := string(b)
		if _, exists := parentsByKey[s]; exists {
			return s, true
		}
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			if _, exists := parentsByKey[v]; exists {
				return v, true
			}
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			if _, exists := parentsByKey[u]; exists {
				return u, true
			}
		}
		return s, true
	}
	if _, exists := parentsByKey[raw]; exists {
		return raw, true
	}
	return unwrapComparableKey(reflect.ValueOf(raw))
}

// ============================================================================
// Explicit Association Write Operations (Transaction- and Tenant-Bound)
// ============================================================================

// AttachManyToMany inserts join-table rows into the many-to-many PivotTable for parentPK
// and relatedPKs on mq.Executor() (staying inside any active *Tx).
func (mq *ModelQuery[T]) AttachManyToMany(ctx context.Context, parentPK any, relationName string, relatedPKs []any, extraPivotCols ...map[string]any) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	rel, err := mq.requireManyToManyRelation(relationName)
	if err != nil {
		return err
	}
	if len(relatedPKs) == 0 {
		return nil
	}

	// Verify tenant ownership of relatedPKs if tenant scoping is active
	if err := mq.verifyManyToManyTenantAccess(ctx, rel, relatedPKs); err != nil {
		return err
	}

	var extra map[string]any
	if len(extraPivotCols) > 0 {
		extra = extraPivotCols[0]
	}
	var extraKeys []string
	for k := range extra {
		if err := ValidateSimpleIdent(k); err != nil {
			return err
		}
		extraKeys = append(extraKeys, k)
	}
	slices.Sort(extraKeys)

	cols := append([]string{rel.ForeignKey, rel.RelatedPivotKey}, extraKeys...)
	ins := InsertInto(rel.PivotTable).Columns(cols...)
	for _, rpk := range relatedPKs {
		row := make([]any, 0, len(cols))
		row = append(row, parentPK, rpk)
		for _, k := range extraKeys {
			row = append(row, extra[k])
		}
		ins = ins.Values(row...)
	}
	_, err = ins.ExecBatch(ctx, mq.exec, mq.preloadBatchSize)
	return err
}

// DetachManyToMany deletes join-table rows for parentPK (either specific relatedPKs, or all
// join rows for parentPK when len(relatedPKs) == 0) on mq.Executor().
func (mq *ModelQuery[T]) DetachManyToMany(ctx context.Context, parentPK any, relationName string, relatedPKs ...any) (int64, error) {
	if mq.initErr != nil {
		return 0, mq.initErr
	}
	rel, err := mq.requireManyToManyRelation(relationName)
	if err != nil {
		return 0, err
	}
	del := DeleteFrom(rel.PivotTable).WhereEq(rel.ForeignKey, parentPK)
	if len(relatedPKs) > 0 {
		del = del.WhereIn(rel.RelatedPivotKey, relatedPKs...)
	}
	res, err := del.Exec(ctx, mq.exec)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return affected, nil
}

// SyncManyToMany reconciles the join-table rows for parentPK on relationName so that
// exactly relatedPKs remain attached (deleting removed links and inserting new links
// on mq.Executor()).
func (mq *ModelQuery[T]) SyncManyToMany(ctx context.Context, parentPK any, relationName string, relatedPKs []any) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	rel, err := mq.requireManyToManyRelation(relationName)
	if err != nil {
		return err
	}
	if err := mq.verifyManyToManyTenantAccess(ctx, rel, relatedPKs); err != nil {
		return err
	}

	if len(relatedPKs) == 0 {
		_, err := mq.DetachManyToMany(ctx, parentPK, relationName)
		return err
	}

	// 1. Delete pivot rows not in relatedPKs (in DeleteFrom we can use WhereRaw for NOT IN)
	var notInPred strings.Builder
	qRelCol, err := mq.exec.Dialect().QuoteIdent(rel.RelatedPivotKey)
	if err != nil {
		return err
	}
	notInPred.WriteString(qRelCol)
	notInPred.WriteString(" NOT IN (")
	for i := range relatedPKs {
		if i > 0 {
			notInPred.WriteString(", ")
		}
		notInPred.WriteByte('?')
	}
	notInPred.WriteByte(')')

	del := DeleteFrom(rel.PivotTable).
		WhereEq(rel.ForeignKey, parentPK).
		WhereRaw(notInPred.String(), relatedPKs...)
	if _, err := del.Exec(ctx, mq.exec); err != nil {
		return err
	}

	// 2. Query existing pivot rows for parentPK
	sel := Select(rel.RelatedPivotKey).From(rel.PivotTable).WhereEq(rel.ForeignKey, parentPK)
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return err
	}
	rows, err := mq.exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	existingSet := make(map[string]bool)
	for rows.Next() {
		var raw any
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return err
		}
		if b, ok := raw.([]byte); ok {
			existingSet[string(b)] = true
		} else {
			existingSet[fmt.Sprint(raw)] = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}

	var toInsert []any
	seenDesired := make(map[string]bool, len(relatedPKs))
	for _, rpk := range relatedPKs {
		k := fmt.Sprint(rpk)
		if seenDesired[k] || existingSet[k] {
			continue
		}
		seenDesired[k] = true
		toInsert = append(toInsert, rpk)
	}
	if len(toInsert) == 0 {
		return nil
	}
	return mq.AttachManyToMany(ctx, parentPK, relationName, toInsert)
}

func (mq *ModelQuery[T]) requireManyToManyRelation(relationName string) (*relationMeta, error) {
	rel, ok := mq.meta.relations[strings.TrimSpace(relationName)]
	if !ok {
		return nil, &Error{
			Kind:      KindMapping,
			Operation: "many_to_many",
			Message:   fmt.Sprintf("unknown relationship %q on model %s", relationName, mq.meta.modelType.Name()),
		}
	}
	if rel.Kind != RelationManyToMany {
		return nil, &Error{
			Kind:      KindMapping,
			Operation: "many_to_many",
			Message:   fmt.Sprintf("relationship %s.%s has kind %q, expected many_to_many", mq.meta.modelType.Name(), relationName, rel.Kind),
		}
	}
	return rel, nil
}

func (mq *ModelQuery[T]) verifyManyToManyTenantAccess(ctx context.Context, rel *relationMeta, relatedPKs []any) error {
	if len(relatedPKs) == 0 {
		return nil
	}
	tenantVal, hasTenant, err := mq.effectiveTenant(ctx)
	if err != nil || !hasTenant {
		return err
	}
	targetMeta, err := resolveModelMeta(rel.TargetType)
	if err != nil || targetMeta.tenantCol == nil {
		return err
	}
	// Verify all relatedPKs belong to tenantVal
	unique := make([]any, 0, len(relatedPKs))
	seen := make(map[string]bool, len(relatedPKs))
	for _, k := range relatedPKs {
		s := fmt.Sprint(k)
		if !seen[s] {
			seen[s] = true
			unique = append(unique, k)
		}
	}
	sel := Select().
		SelectAggregate("COUNT", "*", "cnt").
		From(targetMeta.tableName).
		WhereIn(rel.RelatedKey, unique...).
		WhereEq(targetMeta.tenantCol.Name, tenantVal)
	sqlStr, args, err := sel.Build(mq.exec.Dialect())
	if err != nil {
		return err
	}
	cnt, err := SelectScalar[int64](ctx, mq.exec, sqlStr, args...)
	if err != nil {
		return err
	}
	if int(cnt) != len(unique) {
		return &Error{
			Kind:      KindSafetyGuard,
			Operation: "many_to_many_tenant_check",
			Message:   fmt.Sprintf("refusing cross-tenant association on %s.%s (matched %d of %d related IDs in tenant)", mq.meta.modelType.Name(), rel.Name, cnt, len(unique)),
			Sentinel:  ErrCrossTenantAccess,
		}
	}
	return nil
}

// CreateRelated sets the relationship foreign key on child from parent's local key,
// propagates any active tenant scope, and inserts child on mq.Executor().
func CreateRelated[Parent any, Child any](ctx context.Context, mq *ModelQuery[Parent], parent *Parent, relationName string, child *Child) error {
	if mq.initErr != nil {
		return mq.initErr
	}
	if parent == nil || child == nil {
		return &Error{Kind: KindConfig, Operation: "create_related", Message: "parent and child pointers must not be nil"}
	}
	rel, ok := mq.meta.relations[strings.TrimSpace(relationName)]
	if !ok {
		return &Error{
			Kind:      KindMapping,
			Operation: "create_related",
			Message:   fmt.Sprintf("unknown relationship %q on model %s", relationName, mq.meta.modelType.Name()),
		}
	}
	if rel.Kind != RelationHasOne && rel.Kind != RelationHasMany {
		return &Error{
			Kind:      KindMapping,
			Operation: "create_related",
			Message:   fmt.Sprintf("CreateRelated requires has_one or has_many relationship (got %s)", rel.Kind),
		}
	}
	localCol, ok := mq.meta.colByName[rel.LocalKey]
	if !ok {
		return &Error{Kind: KindMapping, Operation: "create_related", Message: fmt.Sprintf("missing local key %q on %s", rel.LocalKey, mq.meta.modelType.Name())}
	}
	pVal := reflect.ValueOf(parent).Elem()
	localFV, ok := fieldByIndexReadOnly(pVal, localCol.IndexPath)
	if !ok || isEffectiveZero(localFV) {
		return &Error{Kind: KindConfig, Operation: "create_related", Message: "parent primary/local key must be non-zero before CreateRelated"}
	}

	childQuery := Model[Child](mq.exec)
	if childQuery.initErr != nil {
		return childQuery.initErr
	}
	if mq.hasTenantValue {
		childQuery = childQuery.ForTenant(mq.tenantValue)
	}
	if mq.withoutTimestamps {
		childQuery = childQuery.WithoutTimestamps()
	}
	if mq.withoutHooks {
		childQuery = childQuery.WithoutHooks()
	}

	fkCol, ok := childQuery.meta.colByName[rel.ForeignKey]
	if !ok {
		return &Error{Kind: KindMapping, Operation: "create_related", Message: fmt.Sprintf("related model %s lacks foreign key column %q", childQuery.meta.modelType.Name(), rel.ForeignKey)}
	}
	cVal := reflect.ValueOf(child).Elem()
	fkFV := fieldByIndexMustAlloc(cVal, fkCol.IndexPath)
	if fkFV.CanSet() && fkFV.Type() == localFV.Type() {
		fkFV.Set(localFV)
	}

	return childQuery.Create(ctx, child)
}
