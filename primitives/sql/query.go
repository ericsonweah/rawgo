package rawsql

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
)

// SQLBuilder can compile itself into dialect-specific SQL and bound parameter values.
type SQLBuilder interface {
	Build(d Dialect) (string, []any, error)
}

// RawExpr is an explicit trust-boundary escape hatch for verbatim SQL fragments
// with optional `?` placeholders and bound arguments. Never pass untrusted user
// strings as RawExpr.SQL; bind user data through RawExpr.Args.
type RawExpr struct {
	SQL  string
	Args []any
}

// Raw constructs an explicit RawExpr SQL fragment with bound arguments.
func Raw(sqlFragment string, args ...any) RawExpr {
	cp := make([]any, len(args))
	copy(cp, args)
	return RawExpr{SQL: sqlFragment, Args: cp}
}

type exprNode struct {
	isRaw bool
	ident string
	alias string
	op    string
	raw   RawExpr
	sub   SQLBuilder
}

type joinClause struct {
	kind    string // "INNER JOIN", "LEFT JOIN", "RIGHT JOIN"
	table   string
	alias   string
	onLeft  string
	onOp    string
	onRight string
	rawOn   *RawExpr
}

type orderClause struct {
	ident string
	desc  bool
	raw   *RawExpr
}

type predConj struct {
	or   bool
	pred predicate
}

type predicate interface {
	render(d Dialect, out *strings.Builder, args *[]any) error
}

type cmpPred struct {
	col string
	op  string
	val any
}

func (p cmpPred) render(d Dialect, out *strings.Builder, args *[]any) error {
	qCol, err := d.QuoteIdent(p.col)
	if err != nil {
		return err
	}
	out.WriteString(qCol)
	out.WriteByte(' ')
	out.WriteString(p.op)
	out.WriteByte(' ')
	switch v := p.val.(type) {
	case SQLBuilder:
		subSQL, subArgs, err := buildCanonicalSubquery(d, v)
		if err != nil {
			return err
		}
		out.WriteByte('(')
		out.WriteString(subSQL)
		out.WriteByte(')')
		*args = append(*args, subArgs...)
	default:
		out.WriteByte('?')
		*args = append(*args, p.val)
	}
	return nil
}

type nullPred struct {
	col     string
	notNull bool
}

func (p nullPred) render(d Dialect, out *strings.Builder, _ *[]any) error {
	qCol, err := d.QuoteIdent(p.col)
	if err != nil {
		return err
	}
	out.WriteString(qCol)
	if p.notNull {
		out.WriteString(" IS NOT NULL")
	} else {
		out.WriteString(" IS NULL")
	}
	return nil
}

type betweenPred struct {
	col  string
	low  any
	high any
}

func (p betweenPred) render(d Dialect, out *strings.Builder, args *[]any) error {
	qCol, err := d.QuoteIdent(p.col)
	if err != nil {
		return err
	}
	out.WriteString(qCol)
	out.WriteString(" BETWEEN ? AND ?")
	*args = append(*args, p.low, p.high)
	return nil
}

// inPred implements explicit, deterministic empty-set semantics:
//   - `WhereIn(col, [])` renders `1 = 0` (always FALSE, matching zero rows without a SQL syntax error).
//   - `WhereNotIn(col, [])` renders `1 = 1` (always TRUE).
type inPred struct {
	col   string
	notIn bool
	vals  []any
	sub   SQLBuilder
}

func (p inPred) render(d Dialect, out *strings.Builder, args *[]any) error {
	qCol, err := d.QuoteIdent(p.col)
	if err != nil {
		return err
	}
	if p.sub != nil {
		subSQL, subArgs, err := buildCanonicalSubquery(d, p.sub)
		if err != nil {
			return err
		}
		out.WriteString(qCol)
		if p.notIn {
			out.WriteString(" NOT IN (")
		} else {
			out.WriteString(" IN (")
		}
		out.WriteString(subSQL)
		out.WriteByte(')')
		*args = append(*args, subArgs...)
		return nil
	}
	if len(p.vals) == 0 {
		if p.notIn {
			out.WriteString("1 = 1")
		} else {
			out.WriteString("1 = 0")
		}
		return nil
	}
	out.WriteString(qCol)
	if p.notIn {
		out.WriteString(" NOT IN (")
	} else {
		out.WriteString(" IN (")
	}
	for i, v := range p.vals {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteByte('?')
		*args = append(*args, v)
	}
	out.WriteByte(')')
	return nil
}

type existsPred struct {
	notExists bool
	sub       SQLBuilder
}

func (p existsPred) render(d Dialect, out *strings.Builder, args *[]any) error {
	if p.sub == nil {
		return &Error{Kind: KindConfig, Message: "EXISTS predicate requires non-nil subquery"}
	}
	subSQL, subArgs, err := buildCanonicalSubquery(d, p.sub)
	if err != nil {
		return err
	}
	if p.notExists {
		out.WriteString("NOT EXISTS (")
	} else {
		out.WriteString("EXISTS (")
	}
	out.WriteString(subSQL)
	out.WriteByte(')')
	*args = append(*args, subArgs...)
	return nil
}

type rawPred struct {
	expr RawExpr
}

func (p rawPred) render(_ Dialect, out *strings.Builder, args *[]any) error {
	out.WriteByte('(')
	out.WriteString(p.expr.SQL)
	out.WriteByte(')')
	*args = append(*args, p.expr.Args...)
	return nil
}

type groupPred struct {
	items []predConj
	err   error
}

func (g groupPred) render(d Dialect, out *strings.Builder, args *[]any) error {
	if g.err != nil {
		return g.err
	}
	if len(g.items) == 0 {
		out.WriteString("1 = 1")
		return nil
	}
	out.WriteByte('(')
	if err := renderPredList(d, g.items, out, args); err != nil {
		return err
	}
	out.WriteByte(')')
	return nil
}

func renderPredList(d Dialect, items []predConj, out *strings.Builder, args *[]any) error {
	for i, item := range items {
		if i > 0 {
			if item.or {
				out.WriteString(" OR ")
			} else {
				out.WriteString(" AND ")
			}
		}
		if err := item.pred.render(d, out, args); err != nil {
			return err
		}
	}
	return nil
}

// buildCanonicalSubquery compiles a nested SQLBuilder into canonical `?`-placeholder SQL
// so the outer query's single final Rebind(d, ...) numbers `$1..$N` sequentially across
// all nested subqueries and outer clauses!
type canonicalQuestionWrapper struct {
	Dialect
}

func (w canonicalQuestionWrapper) PlaceholderStyle() PlaceholderStyle { return PlaceholderQuestion }
func (w canonicalQuestionWrapper) Placeholder(_ int) string           { return "?" }

func buildCanonicalSubquery(d Dialect, b SQLBuilder) (string, []any, error) {
	return b.Build(canonicalQuestionWrapper{Dialect: d})
}

// PredicateGroup builds parenthesized boolean predicate groups for WhereGroup / OrWhereGroup.
type PredicateGroup struct {
	items []predConj
	err   error
}

func (pg *PredicateGroup) setErr(err error) {
	if err != nil && pg.err == nil {
		pg.err = err
	}
}

func (pg *PredicateGroup) WhereEq(col string, val any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	if val == nil {
		return pg.WhereNull(col)
	}
	pg.items = append(pg.items, predConj{pred: cmpPred{col: col, op: "=", val: val}})
	return pg
}

func (pg *PredicateGroup) OrWhereEq(col string, val any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	if val == nil {
		pg.items = append(pg.items, predConj{or: true, pred: nullPred{col: col}})
		return pg
	}
	pg.items = append(pg.items, predConj{or: true, pred: cmpPred{col: col, op: "=", val: val}})
	return pg
}

func (pg *PredicateGroup) WhereOp(col, op string, val any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	if err := validateComparisonOp(op); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: cmpPred{col: col, op: strings.ToUpper(strings.TrimSpace(op)), val: val}})
	return pg
}

func (pg *PredicateGroup) OrWhereOp(col, op string, val any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	if err := validateComparisonOp(op); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{or: true, pred: cmpPred{col: col, op: strings.ToUpper(strings.TrimSpace(op)), val: val}})
	return pg
}

func (pg *PredicateGroup) WhereIn(col string, vals ...any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	expanded, err := flattenSliceArgs(vals)
	if err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: inPred{col: col, vals: expanded}})
	return pg
}

func (pg *PredicateGroup) WhereNotIn(col string, vals ...any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	expanded, err := flattenSliceArgs(vals)
	if err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: inPred{col: col, notIn: true, vals: expanded}})
	return pg
}

func (pg *PredicateGroup) WhereBetween(col string, low, high any) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: betweenPred{col: col, low: low, high: high}})
	return pg
}

func (pg *PredicateGroup) WhereNull(col string) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: nullPred{col: col}})
	return pg
}

func (pg *PredicateGroup) OrWhereNull(col string) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{or: true, pred: nullPred{col: col}})
	return pg
}

func (pg *PredicateGroup) WhereNotNull(col string) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{pred: nullPred{col: col, notNull: true}})
	return pg
}

func (pg *PredicateGroup) OrWhereNotNull(col string) *PredicateGroup {
	if err := ValidateColumnIdent(col); err != nil {
		pg.setErr(err)
		return pg
	}
	pg.items = append(pg.items, predConj{or: true, pred: nullPred{col: col, notNull: true}})
	return pg
}

func (pg *PredicateGroup) WhereGroup(fn func(*PredicateGroup)) *PredicateGroup {
	if fn == nil {
		return pg
	}
	sub := &PredicateGroup{}
	fn(sub)
	if sub.err != nil {
		pg.setErr(sub.err)
		return pg
	}
	if len(sub.items) > 0 {
		pg.items = append(pg.items, predConj{pred: groupPred{items: sub.items}})
	}
	return pg
}

func (pg *PredicateGroup) OrWhereGroup(fn func(*PredicateGroup)) *PredicateGroup {
	if fn == nil {
		return pg
	}
	sub := &PredicateGroup{}
	fn(sub)
	if sub.err != nil {
		pg.setErr(sub.err)
		return pg
	}
	if len(sub.items) > 0 {
		pg.items = append(pg.items, predConj{or: true, pred: groupPred{items: sub.items}})
	}
	return pg
}

func (pg *PredicateGroup) WhereRaw(sqlFragment string, args ...any) *PredicateGroup {
	pg.items = append(pg.items, predConj{pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return pg
}

func (pg *PredicateGroup) OrWhereRaw(sqlFragment string, args ...any) *PredicateGroup {
	pg.items = append(pg.items, predConj{or: true, pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return pg
}

// ============================================================================
// SelectQuery — Immutable Copy-on-Chain Composable SELECT Builder
// ============================================================================

// SelectQuery is an immutable, concurrency-safe composable SQL SELECT builder.
// Every builder method returns a cloned value so a shared base SelectQuery can
// be safely specialized concurrently across goroutines without locks or data races.
type SelectQuery struct {
	distinct   bool
	columns    []exprNode
	fromTable  string
	fromAlias  string
	fromSub    SQLBuilder
	joins      []joinClause
	wheres     []predConj
	groupBys   []string
	havings    []predConj
	orders     []orderClause
	limitVal   *int
	offsetVal  *int
	lockClause string
	buildErr   error
}

// Select starts a new SelectQuery projecting the specified validated column identifiers
// (supports `"id"`, `"u.email"`, `"*"`, `"u.*"`, or `"u.email AS primary_email"`).
// For SQL functions or aggregates, use SelectRaw as an explicit trust boundary or SelectAggregate.
func Select(columns ...string) SelectQuery {
	q := SelectQuery{}
	return q.Columns(columns...)
}

func (q SelectQuery) clone() SelectQuery {
	cp := q
	cp.columns = append([]exprNode(nil), q.columns...)
	cp.joins = append([]joinClause(nil), q.joins...)
	cp.wheres = append([]predConj(nil), q.wheres...)
	cp.groupBys = append([]string(nil), q.groupBys...)
	cp.havings = append([]predConj(nil), q.havings...)
	cp.orders = append([]orderClause(nil), q.orders...)
	if q.limitVal != nil {
		v := *q.limitVal
		cp.limitVal = &v
	}
	if q.offsetVal != nil {
		v := *q.offsetVal
		cp.offsetVal = &v
	}
	return cp
}

// Distinct adds SELECT DISTINCT.
func (q SelectQuery) Distinct() SelectQuery {
	cp := q.clone()
	cp.distinct = true
	return cp
}

// Columns appends validated column projections (`col` or `table.col` or `table.col AS alias`).
func (q SelectQuery) Columns(columns ...string) SelectQuery {
	cp := q.clone()
	for _, c := range columns {
		ident, alias, err := splitIdentAlias(c)
		if err != nil && cp.buildErr == nil {
			cp.buildErr = err
			continue
		}
		cp.columns = append(cp.columns, exprNode{ident: ident, alias: alias})
	}
	return cp
}

// SelectAggregate appends a validated SQL aggregate (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`)
// over col (`"*"` or validated identifier) with optional validated alias.
func (q SelectQuery) SelectAggregate(fnName, col, alias string) SelectQuery {
	cp := q.clone()
	upper := strings.ToUpper(strings.TrimSpace(fnName))
	switch upper {
	case "COUNT", "SUM", "AVG", "MIN", "MAX":
	default:
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("unsupported aggregate function %q", fnName)}
		}
		return cp
	}
	if alias != "" {
		if err := ValidateSimpleIdent(alias); err != nil && cp.buildErr == nil {
			cp.buildErr = err
			return cp
		}
	}
	cp.columns = append(cp.columns, exprNode{op: upper, ident: strings.TrimSpace(col), alias: alias})
	return cp
}

// SelectSubquery projects a scalar subquery with a required validated alias.
func (q SelectQuery) SelectSubquery(sub SQLBuilder, alias string) SelectQuery {
	cp := q.clone()
	if err := ValidateSimpleIdent(alias); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.columns = append(cp.columns, exprNode{sub: sub, alias: alias})
	return cp
}

// SelectRaw appends an explicit raw SQL projection expression (visible trust boundary).
func (q SelectQuery) SelectRaw(sqlFragment string, args ...any) SelectQuery {
	cp := q.clone()
	cp.columns = append(cp.columns, exprNode{isRaw: true, raw: Raw(sqlFragment, args...)})
	return cp
}

// From sets the target table (`"users"` or `"users AS u"` or `"users u"`).
func (q SelectQuery) From(table string) SelectQuery {
	cp := q.clone()
	ident, alias, err := splitIdentAlias(table)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.fromTable = ident
	cp.fromAlias = alias
	cp.fromSub = nil
	return cp
}

// FromSubquery sets a derived table `FROM (<subquery>) AS <alias>`.
func (q SelectQuery) FromSubquery(sub SQLBuilder, alias string) SelectQuery {
	cp := q.clone()
	if err := ValidateSimpleIdent(alias); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.fromSub = sub
	cp.fromAlias = alias
	cp.fromTable = ""
	return cp
}

// InnerJoin adds `INNER JOIN <table> ON <leftCol> = <rightCol>` with validated identifiers.
func (q SelectQuery) InnerJoin(table, leftCol, op, rightCol string) SelectQuery {
	return q.addJoin("INNER JOIN", table, leftCol, op, rightCol)
}

// LeftJoin adds `LEFT JOIN <table> ON <leftCol> = <rightCol>` with validated identifiers.
func (q SelectQuery) LeftJoin(table, leftCol, op, rightCol string) SelectQuery {
	return q.addJoin("LEFT JOIN", table, leftCol, op, rightCol)
}

// RightJoin adds `RIGHT JOIN <table> ON <leftCol> = <rightCol>` with validated identifiers.
func (q SelectQuery) RightJoin(table, leftCol, op, rightCol string) SelectQuery {
	return q.addJoin("RIGHT JOIN", table, leftCol, op, rightCol)
}

// JoinRawOn adds a join with an explicit raw ON predicate (visible trust boundary).
func (q SelectQuery) JoinRawOn(joinKind, table, onSQL string, args ...any) SelectQuery {
	cp := q.clone()
	uk := strings.ToUpper(strings.TrimSpace(joinKind))
	switch uk {
	case "JOIN", "INNER JOIN":
		uk = "INNER JOIN"
	case "LEFT JOIN", "LEFT OUTER JOIN":
		uk = "LEFT JOIN"
	case "RIGHT JOIN", "RIGHT OUTER JOIN":
		uk = "RIGHT JOIN"
	default:
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("unsupported join kind %q", joinKind)}
		}
		return cp
	}
	ident, alias, err := splitIdentAlias(table)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	raw := Raw(onSQL, args...)
	cp.joins = append(cp.joins, joinClause{kind: uk, table: ident, alias: alias, rawOn: &raw})
	return cp
}

func (q SelectQuery) addJoin(kind, table, leftCol, op, rightCol string) SelectQuery {
	cp := q.clone()
	if err := validateComparisonOp(op); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	ident, alias, err := splitIdentAlias(table)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.joins = append(cp.joins, joinClause{
		kind:    kind,
		table:   ident,
		alias:   alias,
		onLeft:  leftCol,
		onOp:    strings.TrimSpace(op),
		onRight: rightCol,
	})
	return cp
}

// WhereEq adds `col = ?` (or `col IS NULL` when val == nil).
func (q SelectQuery) WhereEq(col string, val any) SelectQuery {
	if val == nil {
		return q.WhereNull(col)
	}
	return q.WhereOp(col, "=", val)
}

// WhereNotEq adds `col <> ?` (or `col IS NOT NULL` when val == nil).
func (q SelectQuery) WhereNotEq(col string, val any) SelectQuery {
	if val == nil {
		return q.WhereNotNull(col)
	}
	return q.WhereOp(col, "<>", val)
}

func (q SelectQuery) WhereLt(col string, val any) SelectQuery   { return q.WhereOp(col, "<", val) }
func (q SelectQuery) WhereLte(col string, val any) SelectQuery  { return q.WhereOp(col, "<=", val) }
func (q SelectQuery) WhereGt(col string, val any) SelectQuery   { return q.WhereOp(col, ">", val) }
func (q SelectQuery) WhereGte(col string, val any) SelectQuery  { return q.WhereOp(col, ">=", val) }
func (q SelectQuery) WhereLike(col string, val any) SelectQuery { return q.WhereOp(col, "LIKE", val) }

// WhereOp adds `col <op> ?` (or `col <op> (<subquery>)` when val implements SQLBuilder)
// after validating that op is a permitted SQL comparison operator.
func (q SelectQuery) WhereOp(col, op string, val any) SelectQuery {
	cp := q.clone()
	if err := validateComparisonOp(op); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: cmpPred{col: col, op: strings.ToUpper(strings.TrimSpace(op)), val: val}})
	return cp
}

func (q SelectQuery) WhereNull(col string) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: nullPred{col: col}})
	return cp
}

func (q SelectQuery) WhereNotNull(col string) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: nullPred{col: col, notNull: true}})
	return cp
}

func (q SelectQuery) WhereBetween(col string, low, high any) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: betweenPred{col: col, low: low, high: high}})
	return cp
}

// WhereIn adds `col IN (?, ...)` (or deterministic `1 = 0` when vals is empty).
func (q SelectQuery) WhereIn(col string, vals ...any) SelectQuery {
	cp := q.clone()
	expanded, err := flattenSliceArgs(vals)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: col, vals: expanded}})
	return cp
}

// WhereNotIn adds `col NOT IN (?, ...)` (or deterministic `1 = 1` when vals is empty).
func (q SelectQuery) WhereNotIn(col string, vals ...any) SelectQuery {
	cp := q.clone()
	expanded, err := flattenSliceArgs(vals)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: col, notIn: true, vals: expanded}})
	return cp
}

// WhereInSubquery adds `col IN (<subquery>)`.
func (q SelectQuery) WhereInSubquery(col string, sub SQLBuilder) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: col, sub: sub}})
	return cp
}

// WhereExists adds `EXISTS (<subquery>)`.
func (q SelectQuery) WhereExists(sub SQLBuilder) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: existsPred{sub: sub}})
	return cp
}

// WhereNotExists adds `NOT EXISTS (<subquery>)`.
func (q SelectQuery) WhereNotExists(sub SQLBuilder) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: existsPred{notExists: true, sub: sub}})
	return cp
}

// WhereGroup adds `AND (<grouped predicates>)`.
func (q SelectQuery) WhereGroup(fn func(g *PredicateGroup)) SelectQuery {
	cp := q.clone()
	pg := &PredicateGroup{}
	if fn != nil {
		fn(pg)
	}
	if pg.err != nil && cp.buildErr == nil {
		cp.buildErr = pg.err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: groupPred{items: pg.items, err: pg.err}})
	return cp
}

// OrWhereGroup adds `OR (<grouped predicates>)`.
func (q SelectQuery) OrWhereGroup(fn func(g *PredicateGroup)) SelectQuery {
	cp := q.clone()
	pg := &PredicateGroup{}
	if fn != nil {
		fn(pg)
	}
	if pg.err != nil && cp.buildErr == nil {
		cp.buildErr = pg.err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{or: true, pred: groupPred{items: pg.items, err: pg.err}})
	return cp
}

// WhereRaw adds an explicit raw SQL predicate (visible trust boundary).
func (q SelectQuery) WhereRaw(sqlFragment string, args ...any) SelectQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return cp
}

// GroupBy appends validated GROUP BY column identifiers.
func (q SelectQuery) GroupBy(cols ...string) SelectQuery {
	cp := q.clone()
	cp.groupBys = append(cp.groupBys, cols...)
	return cp
}

// HavingRaw adds an explicit HAVING predicate with bound arguments.
func (q SelectQuery) HavingRaw(sqlFragment string, args ...any) SelectQuery {
	cp := q.clone()
	cp.havings = append(cp.havings, predConj{pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return cp
}

// OrderBy appends a validated ORDER BY column (`ASC` when desc == false, `DESC` when desc == true).
func (q SelectQuery) OrderBy(col string, desc bool) SelectQuery {
	cp := q.clone()
	cp.orders = append(cp.orders, orderClause{ident: col, desc: desc})
	return cp
}

// OrderByRaw appends a raw ORDER BY expression (visible trust boundary).
func (q SelectQuery) OrderByRaw(sqlFragment string, args ...any) SelectQuery {
	cp := q.clone()
	raw := Raw(sqlFragment, args...)
	cp.orders = append(cp.orders, orderClause{raw: &raw})
	return cp
}

// Limit sets a non-negative row limit.
func (q SelectQuery) Limit(n int) SelectQuery {
	cp := q.clone()
	if n < 0 {
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("LIMIT must be >= 0, got %d", n)}
		}
		return cp
	}
	cp.limitVal = &n
	return cp
}

// Offset sets a non-negative row offset.
func (q SelectQuery) Offset(n int) SelectQuery {
	cp := q.clone()
	if n < 0 {
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("OFFSET must be >= 0, got %d", n)}
		}
		return cp
	}
	cp.offsetVal = &n
	return cp
}

// Page sets 1-based pagination (`LIMIT perPage OFFSET (page-1)*perPage`), validating bounds.
func (q SelectQuery) Page(page, perPage int) SelectQuery {
	if page < 1 {
		cp := q.clone()
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("page must be >= 1, got %d", page)}
		}
		return cp
	}
	if perPage < 1 || perPage > 10000 {
		cp := q.clone()
		if cp.buildErr == nil {
			cp.buildErr = &Error{Kind: KindConfig, Message: fmt.Sprintf("perPage must be in [1, 10000], got %d", perPage)}
		}
		return cp
	}
	return q.Limit(perPage).Offset((page - 1) * perPage)
}

// ForUpdate appends `FOR UPDATE` row-level locking inside transactions.
func (q SelectQuery) ForUpdate() SelectQuery {
	cp := q.clone()
	cp.lockClause = "FOR UPDATE"
	return cp
}

// ForUpdateSkipLocked appends `FOR UPDATE SKIP LOCKED` when supported by dialect.
func (q SelectQuery) ForUpdateSkipLocked() SelectQuery {
	cp := q.clone()
	cp.lockClause = "FOR UPDATE SKIP LOCKED"
	return cp
}

// Build compiles q into dialect-specific SQL and bound parameter values.
func (q SelectQuery) Build(d Dialect) (string, []any, error) {
	if d == nil {
		return "", nil, &Error{Kind: KindConfig, Message: "Dialect is required to Build SelectQuery"}
	}
	if q.buildErr != nil {
		return "", nil, q.buildErr
	}
	if q.fromTable == "" && q.fromSub == nil {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "SelectQuery requires From(table) or FromSubquery(...)"}
	}

	var canonical strings.Builder
	var args []any

	canonical.WriteString("SELECT ")
	if q.distinct {
		canonical.WriteString("DISTINCT ")
	}
	if len(q.columns) == 0 {
		canonical.WriteByte('*')
	} else {
		for i, col := range q.columns {
			if i > 0 {
				canonical.WriteString(", ")
			}
			if err := renderSelectExpr(d, col, &canonical, &args); err != nil {
				return "", nil, err
			}
		}
	}

	canonical.WriteString(" FROM ")
	if q.fromSub != nil {
		subSQL, subArgs, err := buildCanonicalSubquery(d, q.fromSub)
		if err != nil {
			return "", nil, err
		}
		qAlias, err := d.QuoteIdent(q.fromAlias)
		if err != nil {
			return "", nil, err
		}
		canonical.WriteByte('(')
		canonical.WriteString(subSQL)
		canonical.WriteString(") AS ")
		canonical.WriteString(qAlias)
		args = append(args, subArgs...)
	} else {
		qTbl, err := d.QuoteIdent(q.fromTable)
		if err != nil {
			return "", nil, err
		}
		canonical.WriteString(qTbl)
		if q.fromAlias != "" {
			qAlias, err := d.QuoteIdent(q.fromAlias)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(" AS ")
			canonical.WriteString(qAlias)
		}
	}

	for _, j := range q.joins {
		qTbl, err := d.QuoteIdent(j.table)
		if err != nil {
			return "", nil, err
		}
		canonical.WriteByte(' ')
		canonical.WriteString(j.kind)
		canonical.WriteByte(' ')
		canonical.WriteString(qTbl)
		if j.alias != "" {
			qAlias, err := d.QuoteIdent(j.alias)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(" AS ")
			canonical.WriteString(qAlias)
		}
		canonical.WriteString(" ON ")
		if j.rawOn != nil {
			canonical.WriteString(j.rawOn.SQL)
			args = append(args, j.rawOn.Args...)
		} else {
			ql, err := d.QuoteIdent(j.onLeft)
			if err != nil {
				return "", nil, err
			}
			qr, err := d.QuoteIdent(j.onRight)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(ql)
			canonical.WriteByte(' ')
			canonical.WriteString(j.onOp)
			canonical.WriteByte(' ')
			canonical.WriteString(qr)
		}
	}

	if len(q.wheres) > 0 {
		canonical.WriteString(" WHERE ")
		if err := renderPredList(d, q.wheres, &canonical, &args); err != nil {
			return "", nil, err
		}
	}

	if len(q.groupBys) > 0 {
		canonical.WriteString(" GROUP BY ")
		for i, gb := range q.groupBys {
			if i > 0 {
				canonical.WriteString(", ")
			}
			qg, err := d.QuoteIdent(gb)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(qg)
		}
	}

	if len(q.havings) > 0 {
		canonical.WriteString(" HAVING ")
		if err := renderPredList(d, q.havings, &canonical, &args); err != nil {
			return "", nil, err
		}
	}

	if len(q.orders) > 0 {
		canonical.WriteString(" ORDER BY ")
		for i, ord := range q.orders {
			if i > 0 {
				canonical.WriteString(", ")
			}
			if ord.raw != nil {
				canonical.WriteString(ord.raw.SQL)
				args = append(args, ord.raw.Args...)
			} else {
				qo, err := d.QuoteIdent(ord.ident)
				if err != nil {
					return "", nil, err
				}
				canonical.WriteString(qo)
				if ord.desc {
					canonical.WriteString(" DESC")
				} else {
					canonical.WriteString(" ASC")
				}
			}
		}
	}

	if q.limitVal != nil {
		canonical.WriteString(" LIMIT ?")
		args = append(args, *q.limitVal)
	} else if q.offsetVal != nil && d.Name() == "sqlite" {
		canonical.WriteString(" LIMIT -1")
	}
	if q.offsetVal != nil {
		canonical.WriteString(" OFFSET ?")
		args = append(args, *q.offsetVal)
	}
	if q.lockClause != "" {
		if q.lockClause == "FOR UPDATE SKIP LOCKED" && !d.Capabilities().SupportsSkipLocked {
			return "", nil, &Error{
				Kind:     KindUnsupported,
				Dialect:  d.Name(),
				Message:  "FOR UPDATE SKIP LOCKED is not supported by dialect",
				Sentinel: ErrUnsupportedFeature,
			}
		}
		canonical.WriteByte(' ')
		canonical.WriteString(q.lockClause)
	}

	rebound, _ := Rebind(d, canonical.String())
	return rebound, args, nil
}

// Query executes q on exec and returns streaming *Rows (caller closes *Rows).
func (q SelectQuery) Query(ctx context.Context, exec Executor) (*Rows, error) {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return nil, err
	}
	return exec.Query(ctx, sqlStr, args...)
}

// All executes q on exec and maps all matching rows into []T.
func All[T any](ctx context.Context, exec Executor, q SQLBuilder) ([]T, error) {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return nil, err
	}
	rows, err := exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	return ScanAll[T](ctx, rows)
}

// One executes q on exec and maps the first row into T (returning ErrNoRows when empty).
func One[T any](ctx context.Context, exec Executor, q SQLBuilder) (T, error) {
	var zero T
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return zero, err
	}
	rows, err := exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return zero, err
	}
	return ScanOne[T](ctx, rows)
}

// StreamBuilder executes q on exec and streams mapped T rows into fn incrementally.
func StreamBuilder[T any](ctx context.Context, exec Executor, q SQLBuilder, fn func(item T) error) error {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return err
	}
	return Stream[T](ctx, exec, sqlStr, args, fn)
}

func renderSelectExpr(d Dialect, node exprNode, out *strings.Builder, args *[]any) error {
	if node.isRaw {
		out.WriteString(node.raw.SQL)
		*args = append(*args, node.raw.Args...)
		return nil
	}
	if node.sub != nil {
		subSQL, subArgs, err := buildCanonicalSubquery(d, node.sub)
		if err != nil {
			return err
		}
		qAlias, err := d.QuoteIdent(node.alias)
		if err != nil {
			return err
		}
		out.WriteByte('(')
		out.WriteString(subSQL)
		out.WriteString(") AS ")
		out.WriteString(qAlias)
		*args = append(*args, subArgs...)
		return nil
	}
	if node.op != "" {
		out.WriteString(node.op)
		out.WriteByte('(')
		if node.ident == "*" {
			out.WriteByte('*')
		} else {
			qc, err := d.QuoteIdent(node.ident)
			if err != nil {
				return err
			}
			out.WriteString(qc)
		}
		out.WriteByte(')')
		if node.alias != "" {
			qa, err := d.QuoteIdent(node.alias)
			if err != nil {
				return err
			}
			out.WriteString(" AS ")
			out.WriteString(qa)
		}
		return nil
	}
	qc, err := d.QuoteIdent(node.ident)
	if err != nil {
		return err
	}
	out.WriteString(qc)
	if node.alias != "" {
		qa, err := d.QuoteIdent(node.alias)
		if err != nil {
			return err
		}
		out.WriteString(" AS ")
		out.WriteString(qa)
	}
	return nil
}

// ============================================================================
// InsertQuery — Immutable Composable INSERT, Batch INSERT, Upsert & RETURNING
// ============================================================================

// StructWritePolicy defines explicit rules when extracting columns from a Go struct
// for INSERT or UPDATE operations (avoiding implicit magic around zero vs omitted vs NULL).
type StructWritePolicy struct {
	// OmitZeroColumns omits listed column names ONLY when the struct field is its Go zero value
	// (useful for database-generated auto-increment primary keys or server DEFAULT timestamps).
	OmitZeroColumns []string

	// OmitColumns unconditionally omits listed column names.
	OmitColumns []string

	// OnlyColumns restricts extracted columns to the specified column names (if non-empty).
	OnlyColumns []string

	// ZeroStringsAsNull converts empty `""` string fields in listed columns to SQL NULL.
	ZeroStringsAsNull []string
}

// UpsertSpec configures dialect-verified conflict handling on InsertQuery:
//   - On MySQL 8.4: renders `VALUES (...) AS _rawgo_new ON DUPLICATE KEY UPDATE col = _rawgo_new.col`.
//   - On MariaDB 12.3: renders `VALUES (...) ON DUPLICATE KEY UPDATE col = VALUES(col)`.
//   - On Postgres: requires ConflictColumns and renders `ON CONFLICT (cols) DO UPDATE SET col = EXCLUDED.col`
//     (or `DO NOTHING` when DoNothing == true).
type UpsertSpec struct {
	ConflictColumns []string // Required by Postgres; informational/optional on MySQL & MariaDB
	UpdateColumns   []string // Columns to overwrite with proposed insert values
	DoNothing       bool     // Ignore duplicate key conflict without modifying existing row
	BatchSize       int      // Optional maximum rows per statement when used with ModelQuery.Upsert
}

// InsertQuery is an immutable, concurrency-safe SQL INSERT builder.
type InsertQuery struct {
	table     string
	columns   []string
	rows      [][]any
	upsert    *UpsertSpec
	returning []string
	buildErr  error
}

// InsertInto starts an InsertQuery targeting table.
func InsertInto(table string) InsertQuery {
	return InsertQuery{table: strings.TrimSpace(table)}
}

func (q InsertQuery) clone() InsertQuery {
	cp := q
	cp.columns = append([]string(nil), q.columns...)
	cp.rows = make([][]any, len(q.rows))
	for i, r := range q.rows {
		cp.rows[i] = append([]any(nil), r...)
	}
	if q.upsert != nil {
		u := *q.upsert
		u.ConflictColumns = append([]string(nil), q.upsert.ConflictColumns...)
		u.UpdateColumns = append([]string(nil), q.upsert.UpdateColumns...)
		cp.upsert = &u
	}
	cp.returning = append([]string(nil), q.returning...)
	return cp
}

// Columns sets the target column list for Values(...) rows.
func (q InsertQuery) Columns(cols ...string) InsertQuery {
	cp := q.clone()
	cp.columns = append([]string(nil), cols...)
	return cp
}

// Values appends a row of parameter values (use DefaultVal() for SQL `DEFAULT`, `nil` for SQL `NULL`).
func (q InsertQuery) Values(vals ...any) InsertQuery {
	cp := q.clone()
	cp.rows = append(cp.rows, append([]any(nil), vals...))
	return cp
}

// Record extracts columns and values from a struct using explicit StructWritePolicy rules.
func (q InsertQuery) Record(record any, policy StructWritePolicy) InsertQuery {
	cp := q.clone()
	cols, vals, err := extractStructColumns(record, policy)
	if err != nil {
		if cp.buildErr == nil {
			cp.buildErr = err
		}
		return cp
	}
	if len(cp.columns) == 0 {
		cp.columns = cols
	} else if len(cols) != len(cp.columns) {
		if cp.buildErr == nil {
			cp.buildErr = &Error{
				Kind:    KindConfig,
				Message: fmt.Sprintf("Record extracted %d columns %v, expected %d %v (avoid OmitZeroColumns across heterogeneous multi-row Record calls)", len(cols), cols, len(cp.columns), cp.columns),
			}
		}
		return cp
	}
	cp.rows = append(cp.rows, vals)
	return cp
}

// OnConflict configures dialect-aware upsert behavior.
func (q InsertQuery) OnConflict(spec UpsertSpec) InsertQuery {
	cp := q.clone()
	cp.upsert = &spec
	return cp
}

// Returning requests `RETURNING <cols...>` on dialects that natively support it
// (MariaDB 12.3 and PostgreSQL; explicitly fails with ErrUnsupportedFeature on MySQL 8.4).
func (q InsertQuery) Returning(cols ...string) InsertQuery {
	cp := q.clone()
	cp.returning = append(cp.returning, cols...)
	return cp
}

// Build compiles InsertQuery into dialect-specific SQL and bound arguments.
func (q InsertQuery) Build(d Dialect) (string, []any, error) {
	if d == nil {
		return "", nil, &Error{Kind: KindConfig, Message: "Dialect is required to Build InsertQuery"}
	}
	if q.buildErr != nil {
		return "", nil, q.buildErr
	}
	if q.table == "" {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "InsertQuery requires non-empty table"}
	}
	if len(q.columns) == 0 {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "InsertQuery requires at least one column"}
	}
	if len(q.rows) == 0 {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "InsertQuery requires at least one row of values"}
	}

	caps := d.Capabilities()
	if len(q.returning) > 0 && !caps.SupportsReturning {
		return "", nil, &Error{
			Kind:     KindUnsupported,
			Dialect:  d.Name(),
			Message:  fmt.Sprintf("INSERT ... RETURNING is not supported by %s (use Result.LastInsertId() or follow-up SELECT)", d.Name()),
			Sentinel: ErrUnsupportedFeature,
		}
	}

	qTbl, err := d.QuoteIdent(q.table)
	if err != nil {
		return "", nil, err
	}

	var canonical strings.Builder
	var args []any

	if q.upsert != nil && q.upsert.DoNothing && caps.SupportsOnDuplicateKey {
		// MySQL & MariaDB canonical conflict-ignore without mutating data (note: INSERT IGNORE also suppresses other warnings,
		// so assigning first column `col = col` in ON DUPLICATE KEY UPDATE preserves strict data-type checks!).
	}

	canonical.WriteString("INSERT INTO ")
	canonical.WriteString(qTbl)
	canonical.WriteString(" (")
	quotedCols := make([]string, len(q.columns))
	for i, c := range q.columns {
		qc, err := d.QuoteIdent(c)
		if err != nil {
			return "", nil, err
		}
		quotedCols[i] = qc
		if i > 0 {
			canonical.WriteString(", ")
		}
		canonical.WriteString(qc)
	}
	canonical.WriteString(") VALUES ")

	for rIdx, row := range q.rows {
		if len(row) != len(q.columns) {
			return "", nil, &Error{
				Kind:    KindConfig,
				Dialect: d.Name(),
				Message: fmt.Sprintf("InsertQuery row %d has %d values, expected %d columns", rIdx, len(row), len(q.columns)),
			}
		}
		if rIdx > 0 {
			canonical.WriteString(", ")
		}
		canonical.WriteByte('(')
		for vIdx, v := range row {
			if vIdx > 0 {
				canonical.WriteString(", ")
			}
			switch val := v.(type) {
			case DefaultMarker:
				canonical.WriteString("DEFAULT")
			case RawExpr:
				canonical.WriteString(val.SQL)
				args = append(args, val.Args...)
			default:
				canonical.WriteByte('?')
				args = append(args, v)
			}
		}
		canonical.WriteByte(')')
	}

	if q.upsert != nil {
		if err := renderUpsertClause(d, caps, quotedCols, *q.upsert, &canonical); err != nil {
			return "", nil, err
		}
	}

	if len(q.returning) > 0 {
		canonical.WriteString(" RETURNING ")
		for i, rc := range q.returning {
			if i > 0 {
				canonical.WriteString(", ")
			}
			qrc, err := d.QuoteIdent(rc)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(qrc)
		}
	}

	rebound, _ := Rebind(d, canonical.String())
	return rebound, args, nil
}

func renderUpsertClause(d Dialect, caps DialectCapabilities, quotedInsertCols []string, spec UpsertSpec, out *strings.Builder) error {
	if !spec.DoNothing && len(spec.UpdateColumns) == 0 {
		return &Error{Kind: KindConfig, Dialect: d.Name(), Message: "UpsertSpec requires either DoNothing: true or non-empty UpdateColumns"}
	}

	if caps.SupportsOnConflictTarget {
		if len(spec.ConflictColumns) == 0 && !spec.DoNothing {
			return &Error{Kind: KindConfig, Dialect: d.Name(), Message: fmt.Sprintf("%s ON CONFLICT DO UPDATE requires ConflictColumns", d.Name())}
		}
		out.WriteString(" ON CONFLICT")
		if len(spec.ConflictColumns) > 0 {
			out.WriteString(" (")
			for i, cc := range spec.ConflictColumns {
				if i > 0 {
					out.WriteString(", ")
				}
				qcc, err := d.QuoteIdent(cc)
				if err != nil {
					return err
				}
				out.WriteString(qcc)
			}
			out.WriteByte(')')
		}
		if spec.DoNothing {
			out.WriteString(" DO NOTHING")
			return nil
		}
		out.WriteString(" DO UPDATE SET ")
		for i, uc := range spec.UpdateColumns {
			if i > 0 {
				out.WriteString(", ")
			}
			quc, err := d.QuoteIdent(uc)
			if err != nil {
				return err
			}
			out.WriteString(quc)
			out.WriteString(" = EXCLUDED.")
			out.WriteString(quc)
		}
		return nil
	}

	if caps.SupportsOnDuplicateKey {
		const rowAlias = "`_rawgo_new`"
		if caps.UsesRowAliasInUpsert && !spec.DoNothing {
			out.WriteString(" AS ")
			out.WriteString(rowAlias)
		}
		out.WriteString(" ON DUPLICATE KEY UPDATE ")
		if spec.DoNothing {
			// No-op self-assignment preserves strict SQL mode checks unlike INSERT IGNORE
			out.WriteString(quotedInsertCols[0])
			out.WriteString(" = ")
			out.WriteString(quotedInsertCols[0])
			return nil
		}
		for i, uc := range spec.UpdateColumns {
			if i > 0 {
				out.WriteString(", ")
			}
			quc, err := d.QuoteIdent(uc)
			if err != nil {
				return err
			}
			out.WriteString(quc)
			out.WriteString(" = ")
			if caps.UsesRowAliasInUpsert {
				out.WriteString(rowAlias)
				out.WriteByte('.')
				out.WriteString(quc)
			} else {
				out.WriteString("VALUES(")
				out.WriteString(quc)
				out.WriteByte(')')
			}
		}
		return nil
	}

	return &Error{
		Kind:     KindUnsupported,
		Dialect:  d.Name(),
		Message:  fmt.Sprintf("upsert is not supported by dialect %s", d.Name()),
		Sentinel: ErrUnsupportedFeature,
	}
}

// Exec compiles and executes q on exec.
func (q InsertQuery) Exec(ctx context.Context, exec Executor) (sql.Result, error) {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return nil, err
	}
	return exec.Exec(ctx, sqlStr, args...)
}

// ExecBatch executes q in bounded multi-row chunks of at most batchSize rows per
// SQL INSERT statement (defaulting to DefaultMaxBatchRows = 500 when batchSize <= 0),
// preventing oversized packets or server parameter-count overflows (such as MySQL's
// 65,535 prepared-parameter limit). Returns total RowsAffected across completed chunks.
//
// Atomicity Note: Wrap ExecBatch inside WithTx when all batches must succeed or roll back together.
func (q InsertQuery) ExecBatch(ctx context.Context, exec Executor, batchSize int) (int64, error) {
	if q.buildErr != nil {
		return 0, q.buildErr
	}
	if len(q.rows) == 0 {
		return 0, &Error{Kind: KindConfig, Dialect: exec.Dialect().Name(), Message: "ExecBatch requires at least one row"}
	}
	if len(q.returning) > 0 {
		return 0, &Error{Kind: KindConfig, Dialect: exec.Dialect().Name(), Message: "ExecBatch does not return rows; use All[T] with chunked queries when Returning is set"}
	}
	if batchSize <= 0 {
		batchSize = DefaultMaxBatchRows
	}
	// Enforce protocol 16-bit parameter bound per statement (< 60,000 params)
	if len(q.columns) > 0 {
		maxByParamLimit := 60000 / len(q.columns)
		if maxByParamLimit < 1 {
			maxByParamLimit = 1
		}
		if batchSize > maxByParamLimit {
			batchSize = maxByParamLimit
		}
	}

	var totalAffected int64
	for start := 0; start < len(q.rows); start += batchSize {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return totalAffected, err
			}
		}
		end := min(start+batchSize, len(q.rows))
		chunk := q.clone()
		chunk.rows = q.rows[start:end]
		res, err := chunk.Exec(ctx, exec)
		if err != nil {
			return totalAffected, err
		}
		if res != nil {
			if n, rErr := res.RowsAffected(); rErr == nil {
				totalAffected += n
			}
		}
	}
	return totalAffected, nil
}

// ============================================================================
// UpdateQuery — Immutable Composable UPDATE with Unrestricted-Write Guard
// ============================================================================

type setAssignment struct {
	col string
	val any
}

// UpdateQuery is an immutable, concurrency-safe SQL UPDATE builder.
// By default, Build() fails with ErrUnsafeUnrestrictedWrite if zero WHERE predicates
// are attached unless AllowUnrestricted() was explicitly called.
type UpdateQuery struct {
	table             string
	sets              []setAssignment
	wheres            []predConj
	returning         []string
	allowUnrestricted bool
	buildErr          error
}

// Update starts an UpdateQuery targeting table.
func Update(table string) UpdateQuery {
	return UpdateQuery{table: strings.TrimSpace(table)}
}

func (q UpdateQuery) clone() UpdateQuery {
	cp := q
	cp.sets = append([]setAssignment(nil), q.sets...)
	cp.wheres = append([]predConj(nil), q.wheres...)
	cp.returning = append([]string(nil), q.returning...)
	return cp
}

// Set appends `col = ?` (or `col = DEFAULT` when val is DefaultVal(), or `col = <raw>` when RawExpr).
func (q UpdateQuery) Set(col string, val any) UpdateQuery {
	cp := q.clone()
	cp.sets = append(cp.sets, setAssignment{col: col, val: val})
	return cp
}

// SetStruct extracts column assignments from record according to explicit StructWritePolicy rules.
func (q UpdateQuery) SetStruct(record any, policy StructWritePolicy) UpdateQuery {
	cp := q.clone()
	cols, vals, err := extractStructColumns(record, policy)
	if err != nil {
		if cp.buildErr == nil {
			cp.buildErr = err
		}
		return cp
	}
	for i := range cols {
		cp.sets = append(cp.sets, setAssignment{col: cols[i], val: vals[i]})
	}
	return cp
}

func (q UpdateQuery) WhereEq(col string, val any) UpdateQuery {
	cp := q.clone()
	if val == nil {
		cp.wheres = append(cp.wheres, predConj{pred: nullPred{col: col}})
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: cmpPred{col: col, op: "=", val: val}})
	return cp
}

func (q UpdateQuery) WhereOp(col, op string, val any) UpdateQuery {
	cp := q.clone()
	if err := validateComparisonOp(op); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: cmpPred{col: col, op: strings.ToUpper(strings.TrimSpace(op)), val: val}})
	return cp
}

func (q UpdateQuery) WhereIn(col string, vals ...any) UpdateQuery {
	cp := q.clone()
	expanded, err := flattenSliceArgs(vals)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: col, vals: expanded}})
	return cp
}

func (q UpdateQuery) WhereRaw(sqlFragment string, args ...any) UpdateQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return cp
}

// AllowUnrestricted explicitly authorizes an intentional full-table UPDATE without a WHERE clause.
func (q UpdateQuery) AllowUnrestricted() UpdateQuery {
	cp := q.clone()
	cp.allowUnrestricted = true
	return cp
}

// Returning appends RETURNING columns when supported by dialect (Postgres; rejected on MySQL/MariaDB UPDATE).
func (q UpdateQuery) Returning(cols ...string) UpdateQuery {
	cp := q.clone()
	cp.returning = append(cp.returning, cols...)
	return cp
}

// Build compiles UpdateQuery into dialect-specific SQL and bound arguments.
func (q UpdateQuery) Build(d Dialect) (string, []any, error) {
	if d == nil {
		return "", nil, &Error{Kind: KindConfig, Message: "Dialect is required to Build UpdateQuery"}
	}
	if q.buildErr != nil {
		return "", nil, q.buildErr
	}
	if q.table == "" {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "UpdateQuery requires non-empty table"}
	}
	if len(q.sets) == 0 {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "UpdateQuery requires at least one Set assignment"}
	}
	if len(q.wheres) == 0 && !q.allowUnrestricted {
		return "", nil, &Error{
			Kind:      KindSafetyGuard,
			Operation: "build_update",
			Dialect:   d.Name(),
			Message:   fmt.Sprintf("UPDATE on table %q has no WHERE clause; add Where(...) or call AllowUnrestricted()", q.table),
			Sentinel:  ErrUnsafeUnrestrictedWrite,
		}
	}
	// Note: MariaDB 12.3 supports INSERT/DELETE/REPLACE ... RETURNING, NOT UPDATE ... RETURNING; Postgres and SQLite 3.35+ support UPDATE ... RETURNING.
	if len(q.returning) > 0 && d.Name() != "postgres" && d.Name() != "sqlite" {
		return "", nil, &Error{
			Kind:     KindUnsupported,
			Dialect:  d.Name(),
			Message:  fmt.Sprintf("UPDATE ... RETURNING is not supported by %s", d.Name()),
			Sentinel: ErrUnsupportedFeature,
		}
	}

	qTbl, err := d.QuoteIdent(q.table)
	if err != nil {
		return "", nil, err
	}

	var canonical strings.Builder
	var args []any
	canonical.WriteString("UPDATE ")
	canonical.WriteString(qTbl)
	canonical.WriteString(" SET ")

	for i, s := range q.sets {
		if i > 0 {
			canonical.WriteString(", ")
		}
		qc, err := d.QuoteIdent(s.col)
		if err != nil {
			return "", nil, err
		}
		canonical.WriteString(qc)
		canonical.WriteString(" = ")
		switch val := s.val.(type) {
		case DefaultMarker:
			canonical.WriteString("DEFAULT")
		case RawExpr:
			canonical.WriteString(val.SQL)
			args = append(args, val.Args...)
		default:
			canonical.WriteByte('?')
			args = append(args, s.val)
		}
	}

	if len(q.wheres) > 0 {
		canonical.WriteString(" WHERE ")
		if err := renderPredList(d, q.wheres, &canonical, &args); err != nil {
			return "", nil, err
		}
	}

	if len(q.returning) > 0 {
		canonical.WriteString(" RETURNING ")
		for i, rc := range q.returning {
			if i > 0 {
				canonical.WriteString(", ")
			}
			qrc, err := d.QuoteIdent(rc)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(qrc)
		}
	}

	rebound, _ := Rebind(d, canonical.String())
	return rebound, args, nil
}

// Exec compiles and executes q on exec.
func (q UpdateQuery) Exec(ctx context.Context, exec Executor) (sql.Result, error) {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return nil, err
	}
	return exec.Exec(ctx, sqlStr, args...)
}

// ============================================================================
// DeleteQuery — Immutable Composable DELETE with Unrestricted-Write Guard
// ============================================================================

// DeleteQuery is an immutable, concurrency-safe SQL DELETE builder.
// By default, Build() fails with ErrUnsafeUnrestrictedWrite if zero WHERE predicates
// are attached unless AllowUnrestricted() was explicitly called.
type DeleteQuery struct {
	table             string
	wheres            []predConj
	returning         []string
	allowUnrestricted bool
	buildErr          error
}

// DeleteFrom starts a DeleteQuery targeting table.
func DeleteFrom(table string) DeleteQuery {
	return DeleteQuery{table: strings.TrimSpace(table)}
}

func (q DeleteQuery) clone() DeleteQuery {
	cp := q
	cp.wheres = append([]predConj(nil), q.wheres...)
	cp.returning = append([]string(nil), q.returning...)
	return cp
}

func (q DeleteQuery) WhereEq(col string, val any) DeleteQuery {
	cp := q.clone()
	if val == nil {
		cp.wheres = append(cp.wheres, predConj{pred: nullPred{col: col}})
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: cmpPred{col: col, op: "=", val: val}})
	return cp
}

func (q DeleteQuery) WhereOp(col, op string, val any) DeleteQuery {
	cp := q.clone()
	if err := validateComparisonOp(op); err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: cmpPred{col: col, op: strings.ToUpper(strings.TrimSpace(op)), val: val}})
	return cp
}

func (q DeleteQuery) WhereIn(col string, vals ...any) DeleteQuery {
	cp := q.clone()
	expanded, err := flattenSliceArgs(vals)
	if err != nil && cp.buildErr == nil {
		cp.buildErr = err
		return cp
	}
	cp.wheres = append(cp.wheres, predConj{pred: inPred{col: col, vals: expanded}})
	return cp
}

func (q DeleteQuery) WhereRaw(sqlFragment string, args ...any) DeleteQuery {
	cp := q.clone()
	cp.wheres = append(cp.wheres, predConj{pred: rawPred{expr: Raw(sqlFragment, args...)}})
	return cp
}

// AllowUnrestricted explicitly authorizes an intentional full-table DELETE without a WHERE clause.
func (q DeleteQuery) AllowUnrestricted() DeleteQuery {
	cp := q.clone()
	cp.allowUnrestricted = true
	return cp
}

// Returning appends RETURNING columns when supported by dialect (MariaDB 12.3 and Postgres; rejected on MySQL 8.4).
func (q DeleteQuery) Returning(cols ...string) DeleteQuery {
	cp := q.clone()
	cp.returning = append(cp.returning, cols...)
	return cp
}

// Build compiles DeleteQuery into dialect-specific SQL and bound arguments.
func (q DeleteQuery) Build(d Dialect) (string, []any, error) {
	if d == nil {
		return "", nil, &Error{Kind: KindConfig, Message: "Dialect is required to Build DeleteQuery"}
	}
	if q.buildErr != nil {
		return "", nil, q.buildErr
	}
	if q.table == "" {
		return "", nil, &Error{Kind: KindConfig, Dialect: d.Name(), Message: "DeleteQuery requires non-empty table"}
	}
	if len(q.wheres) == 0 && !q.allowUnrestricted {
		return "", nil, &Error{
			Kind:      KindSafetyGuard,
			Operation: "build_delete",
			Dialect:   d.Name(),
			Message:   fmt.Sprintf("DELETE on table %q has no WHERE clause; add Where(...) or call AllowUnrestricted()", q.table),
			Sentinel:  ErrUnsafeUnrestrictedWrite,
		}
	}
	if len(q.returning) > 0 && !d.Capabilities().SupportsReturning {
		return "", nil, &Error{
			Kind:     KindUnsupported,
			Dialect:  d.Name(),
			Message:  fmt.Sprintf("DELETE ... RETURNING is not supported by %s", d.Name()),
			Sentinel: ErrUnsupportedFeature,
		}
	}

	qTbl, err := d.QuoteIdent(q.table)
	if err != nil {
		return "", nil, err
	}

	var canonical strings.Builder
	var args []any
	canonical.WriteString("DELETE FROM ")
	canonical.WriteString(qTbl)

	if len(q.wheres) > 0 {
		canonical.WriteString(" WHERE ")
		if err := renderPredList(d, q.wheres, &canonical, &args); err != nil {
			return "", nil, err
		}
	}

	if len(q.returning) > 0 {
		canonical.WriteString(" RETURNING ")
		for i, rc := range q.returning {
			if i > 0 {
				canonical.WriteString(", ")
			}
			qrc, err := d.QuoteIdent(rc)
			if err != nil {
				return "", nil, err
			}
			canonical.WriteString(qrc)
		}
	}

	rebound, _ := Rebind(d, canonical.String())
	return rebound, args, nil
}

// Exec compiles and executes q on exec.
func (q DeleteQuery) Exec(ctx context.Context, exec Executor) (sql.Result, error) {
	sqlStr, args, err := q.Build(exec.Dialect())
	if err != nil {
		return nil, err
	}
	return exec.Exec(ctx, sqlStr, args...)
}

// ============================================================================
// Query Helpers (Identifier Alias Parsing, Operator Whitelist, Struct Extraction)
// ============================================================================

func splitIdentAlias(raw string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("%w: empty identifier", ErrInvalidIdentifier)
	}
	// Match case-insensitive ` AS `
	upper := strings.ToUpper(s)
	if idx := strings.Index(upper, " AS "); idx > 0 {
		left := strings.TrimSpace(s[:idx])
		right := strings.TrimSpace(s[idx+4:])
		if err := ValidateSimpleIdent(right); err != nil {
			return "", "", err
		}
		return left, right, nil
	}
	// Match whitespace-separated `table alias`
	fields := strings.Fields(s)
	if len(fields) == 2 {
		if err := ValidateSimpleIdent(fields[1]); err != nil {
			return "", "", err
		}
		return fields[0], fields[1], nil
	}
	if len(fields) > 2 {
		return "", "", fmt.Errorf("%w: unexpected whitespace in identifier %q", ErrInvalidIdentifier, raw)
	}
	return s, "", nil
}

func validateComparisonOp(op string) error {
	switch strings.ToUpper(strings.TrimSpace(op)) {
	case "=", "!=", "<>", "<", "<=", ">", ">=", "LIKE", "NOT LIKE", "ILIKE", "NOT ILIKE":
		return nil
	default:
		return &Error{Kind: KindConfig, Message: fmt.Sprintf("unsupported comparison operator %q", op)}
	}
}

func flattenSliceArgs(vals []any) ([]any, error) {
	if len(vals) == 1 {
		rv := reflect.ValueOf(vals[0])
		if rv.IsValid() && rv.Kind() == reflect.Slice && rv.Type() != byteSliceType {
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = rv.Index(i).Interface()
			}
			return out, nil
		}
	}
	out := make([]any, len(vals))
	copy(out, vals)
	return out, nil
}

func extractStructColumns(record any, policy StructWritePolicy) ([]string, []any, error) {
	if record == nil {
		return nil, nil, &Error{Kind: KindConfig, Message: "struct record must not be nil"}
	}
	rv := reflect.ValueOf(record)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil, &Error{Kind: KindConfig, Message: "struct record pointer must not be nil"}
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil, nil, &Error{Kind: KindConfig, Message: fmt.Sprintf("expected struct record, got %T", record)}
	}

	plan, err := getStructMappingPlan(rv.Type())
	if err != nil {
		return nil, nil, err
	}

	onlySet := toStringSet(policy.OnlyColumns)
	omitSet := toStringSet(policy.OmitColumns)
	omitZeroSet := toStringSet(policy.OmitZeroColumns)
	zeroStrNullSet := toStringSet(policy.ZeroStringsAsNull)

	// Walk in deterministic struct declaration order using buildOrderedPlans
	ordered := orderedPlansForStruct(rv.Type(), plan)
	cols := make([]string, 0, len(ordered))
	vals := make([]any, 0, len(ordered))

	for _, fp := range ordered {
		col := fp.column
		if len(onlySet) > 0 && !onlySet[col] {
			continue
		}
		if omitSet[col] {
			continue
		}
		fv, ok := fieldByIndexReadOnly(rv, fp.indexPath)
		if !ok {
			if omitZeroSet[col] {
				continue
			}
			cols = append(cols, col)
			vals = append(vals, nil)
			continue
		}
		if omitZeroSet[col] && isEffectiveZero(fv) {
			continue
		}
		if zeroStrNullSet[col] && fv.Kind() == reflect.String && fv.String() == "" {
			cols = append(cols, col)
			vals = append(vals, nil)
			continue
		}
		cols = append(cols, col)
		vals = append(vals, fv.Interface())
	}
	return cols, vals, nil
}

func orderedPlansForStruct(root reflect.Type, plan *structMappingPlan) []structFieldPlan {
	// Sort deterministically by indexPath lexicographically so multi-row struct calls always align!
	out := make([]structFieldPlan, 0, len(plan.byColumn))
	for _, fp := range plan.byColumn {
		out = append(out, fp)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if compareIndexPaths(out[j].indexPath, out[i].indexPath) < 0 {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func compareIndexPaths(a, b []int) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func fieldByIndexReadOnly(v reflect.Value, path []int) (reflect.Value, bool) {
	for i, x := range path {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v, true
}

func isEffectiveZero(v reflect.Value) bool {
	if v.IsZero() {
		return true
	}
	if v.Type() == decimalValueType {
		return v.Interface().(Decimal).IsZero()
	}
	return false
}

func toStringSet(items []string) map[string]bool {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}
