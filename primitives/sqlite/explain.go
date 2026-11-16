package sqlite

import (
	"context"
	"fmt"
	"strings"
)

type explainPlanNode struct {
	id      int64
	parent  int64
	notused int64
	detail  string
}

type explainPlanBuilder struct {
	nextID int64
	nodes  []explainPlanNode
}

func newExplainPlanBuilder() *explainPlanBuilder {
	return &explainPlanBuilder{nextID: 2}
}

func (b *explainPlanBuilder) add(parent int64, detail string) int64 {
	id := b.nextID
	b.nextID++
	b.nodes = append(b.nodes, explainPlanNode{
		id:      id,
		parent:  parent,
		notused: 0,
		detail:  detail,
	})
	return id
}

func (b *explainPlanBuilder) toQueryResult() *QueryResult {
	rows := make([][]Value, len(b.nodes))
	for i, n := range b.nodes {
		rows[i] = []Value{
			IntValue(n.id),
			IntValue(n.parent),
			IntValue(n.notused),
			TextValue(n.detail),
		}
	}
	return &QueryResult{
		Columns:  []string{"id", "parent", "notused", "detail"},
		ColTypes: []string{"INTEGER", "INTEGER", "INTEGER", "TEXT"},
		Rows:     rows,
	}
}

func formatExplainTableLabel(name, alias string) string {
	if alias != "" && !strings.EqualFold(alias, name) {
		return fmt.Sprintf("%s AS %s", name, alias)
	}
	return name
}

func (e *Engine) execExplain(ctx context.Context, stmt *ExplainStmt, params []NamedParam) (*QueryResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	b := newExplainPlanBuilder()
	if err := e.explainStatementInto(ctx, b, 0, stmt.Stmt, params, nil); err != nil {
		return nil, err
	}
	return b.toQueryResult(), nil
}

func (e *Engine) explainStatementInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt Statement,
	params []NamedParam,
	cteNames map[string]bool,
) error {
	switch s := stmt.(type) {
	case *SelectStmt:
		return e.explainSelectInto(ctx, b, parentID, s, params, cteNames)

	case *UpdateStmt:
		if s.From != nil || s.With != nil {
			return e.explainUpdateFromInto(ctx, b, parentID, s, params, cteNames)
		}
		relEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		hint := indexHintSpec{indexedBy: s.IndexedBy, notIndexed: s.NotIndexed}
		if err := relEng.explainTargetRelationScanWithHint(ctx, b, parentID, s.Table, s.Alias, s.Where, params, cteNames, hint); err != nil {
			return err
		}
		for _, a := range s.Assignments {
			if err := e.explainExprSubqueries(ctx, b, parentID, a.Expr, params, cteNames); err != nil {
				return err
			}
		}
		return e.explainExprSubqueries(ctx, b, parentID, s.Where, params, cteNames)

	case *DeleteStmt:
		relEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		hint := indexHintSpec{indexedBy: s.IndexedBy, notIndexed: s.NotIndexed}
		if err := relEng.explainTargetRelationScanWithHint(ctx, b, parentID, s.Table, s.Alias, s.Where, params, cteNames, hint); err != nil {
			return err
		}
		return e.explainExprSubqueries(ctx, b, parentID, s.Where, params, cteNames)

	case *InsertStmt:
		relEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		low := strings.ToLower(s.Table)
		if relEng.catalog.getTable(s.Table) == nil && relEng.catalog.views[low] == nil && relEng.catalog.vtabs[low] == nil {
			if s.Schema != "" {
				return fmt.Errorf("%w: %s.%s", ErrNoSuchTable, s.Schema, s.Table)
			}
			return fmt.Errorf("%w: %s", ErrNoSuchTable, s.Table)
		}
		if s.Select != nil {
			return e.explainSelectInto(ctx, b, parentID, s.Select, params, cteNames)
		}
		b.add(parentID, fmt.Sprintf("INSERT INTO %s", s.Table))
		for _, row := range s.Values {
			for _, ex := range row {
				if err := e.explainExprSubqueries(ctx, b, parentID, ex, params, cteNames); err != nil {
					return err
				}
			}
		}
		return nil

	case *MergeStmt:
		return e.explainMergeInto(ctx, b, parentID, s, params, cteNames)

	case *CreateIncrementalViewStmt:
		ivmID := b.add(parentID, fmt.Sprintf("CREATE INCREMENTAL VIEW %s", s.Name))
		return e.explainSelectInto(ctx, b, ivmID, s.Select, params, cteNames)

	default:
		b.add(parentID, fmt.Sprintf("UTILITY %T", stmt))
		return nil
	}
}

func (e *Engine) explainTargetRelationScan(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	tableName string,
	alias string,
	where Expr,
	params []NamedParam,
	cteNames map[string]bool,
) error {
	return e.explainTargetRelationScanWithHint(ctx, b, parentID, tableName, alias, where, params, cteNames, indexHintSpec{})
}

func (e *Engine) explainTargetRelationScanWithHint(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	tableName string,
	alias string,
	where Expr,
	params []NamedParam,
	cteNames map[string]bool,
	hint indexHintSpec,
) error {
	low := strings.ToLower(tableName)
	if vt := e.catalog.vtabs[low]; vt != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return err
		}
		pred := where
		if hint.notIndexed {
			pred = nil
		}
		if isRTreeVTab(vt) {
			e.explainRTreeTable(ctx, b, parentID, vt, alias, pred, params)
			return nil
		}
		e.explainFTSTable(ctx, b, parentID, vt, alias, pred, params)
		return nil
	}
	if vs := e.catalog.views[low]; vs != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return err
		}
		matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", vs.Name))
		if err := e.explainSelectInto(ctx, b, matID, vs.Select, params, cteNames); err != nil {
			return err
		}
		b.add(parentID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(vs.Name, alias)))
		return nil
	}
	ts := e.catalog.getTable(tableName)
	if ts == nil {
		return fmt.Errorf("%w: %s", ErrNoSuchTable, tableName)
	}
	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs := e.extractExplainTablePredicates(ctx, ts, alias, where, params)
	concretePreds := e.extractConcreteConstantPredicates(ctx, ts, alias, where, params)
	if ts.WithoutRowID {
		_, err := e.explainWithoutRowIDTableWithHint(ctx, b, parentID, ts, alias, where, eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, nil, false, hint)
		return err
	}
	_, err := e.explainRowIDTableWithHint(ctx, b, parentID, ts, alias, where, hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, nil, false, nil, hint)
	return err
}

func cloneCTENameSet(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (e *Engine) explainSelectInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt *SelectStmt,
	params []NamedParam,
	outerCTEs map[string]bool,
) error {
	return e.explainSelectIntoWithCols(ctx, b, parentID, stmt, params, outerCTEs, nil)
}

func (e *Engine) explainSelectIntoWithCols(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt *SelectStmt,
	params []NamedParam,
	outerCTEs map[string]bool,
	outerCTECols map[string][]string,
) error {
	cteScope := cloneCTENameSet(outerCTEs)
	cteCols := make(map[string][]string, len(outerCTECols))
	for k, v := range outerCTECols {
		cteCols[k] = v
	}
	if stmt.With != nil {
		for _, cte := range stmt.With.CTEs {
			lowName := strings.ToLower(cte.Name)
			if stmt.With.Recursive {
				cteScope[lowName] = true
				if len(cte.Columns) > 0 {
					cteCols[lowName] = cte.Columns
				}
			}
			cteID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", cte.Name))
			if err := e.explainSelectIntoWithCols(ctx, b, cteID, cte.Select, params, cteScope, cteCols); err != nil {
				return err
			}
			cteScope[lowName] = true
			if len(cte.Columns) > 0 {
				cteCols[lowName] = cte.Columns
			} else {
				cteCols[lowName] = e.inferSelectColumnsReadOnly(cte.Select, cteCols, 0)
			}
		}
	}

	if len(stmt.Compounds) > 0 {
		compID := b.add(parentID, "COMPOUND QUERY")
		leftID := b.add(compID, "LEFT-MOST SUBQUERY")
		firstCore := *stmt
		firstCore.With = nil
		firstCore.Compounds = nil
		firstCore.OrderBy = nil
		firstCore.Limit = nil
		firstCore.Offset = nil
		if err := e.explainSelectIntoWithCols(ctx, b, leftID, &firstCore, params, cteScope, cteCols); err != nil {
			return err
		}
		for _, cb := range stmt.Compounds {
			var opLabel string
			switch cb.Op {
			case CompoundUnion:
				opLabel = "UNION USING TEMP B-TREE"
			case CompoundUnionAll:
				opLabel = "UNION ALL"
			case CompoundIntersect:
				opLabel = "INTERSECT USING TEMP B-TREE"
			case CompoundExcept:
				opLabel = "EXCEPT USING TEMP B-TREE"
			default:
				opLabel = "COMPOUND SUBQUERY"
			}
			brID := b.add(compID, opLabel)
			if err := e.explainSelectIntoWithCols(ctx, b, brID, cb.Core, params, cteScope, cteCols); err != nil {
				return err
			}
		}
		if len(stmt.OrderBy) > 0 {
			b.add(compID, "USE TEMP B-TREE FOR ORDER BY")
		}
		return nil
	}

	if len(stmt.ValuesRows) > 0 {
		b.add(parentID, "SCAN CONSTANT ROW")
		return nil
	}

	effectiveWhere := stmt.Where
	var semiPlans []*bloomSemiAntiPlan
	if stmt.From != nil && stmt.Where != nil && e.bloomJoinEnabled() {
		if _, preBindings, berr := e.buildJoinTableMetas(ctx, stmt, params, nil, cteCols, true); berr == nil {
			effectiveWhere, semiPlans = e.extractBloomSemiAntiPlans(ctx, preBindings, stmt.Where, cteCols)
		}
	}

	orderCovered := false
	if stmt.From == nil {
		b.add(parentID, "SCAN CONSTANT ROW")
		orderCovered = true
	} else if len(stmt.Joins) == 0 {
		covered, err := e.explainTableRefInto(ctx, b, parentID, stmt, *stmt.From, effectiveWhere, effectiveWhere, stmt.OrderBy, len(stmt.GroupBy) == 0 && !stmt.HasGroupingSets, params, cteScope)
		if err != nil {
			return err
		}
		orderCovered = covered
	} else {
		if err := e.explainSelectFromAndJoins(ctx, b, parentID, stmt, effectiveWhere, params, cteScope, cteCols); err != nil {
			return err
		}
	}

	if len(semiPlans) > 0 {
		if err := e.emitBloomSemiAntiExplain(ctx, b, parentID, semiPlans, params, cteScope, cteCols); err != nil {
			return err
		}
	}

	for _, it := range stmt.Items {
		if err := e.explainExprSubqueries(ctx, b, parentID, it.Expr, params, cteScope); err != nil {
			return err
		}
	}
	if err := e.explainExprSubqueries(ctx, b, parentID, effectiveWhere, params, cteScope); err != nil {
		return err
	}
	for _, gb := range stmt.GroupBy {
		if err := e.explainExprSubqueries(ctx, b, parentID, gb, params, cteScope); err != nil {
			return err
		}
	}
	if err := e.explainExprSubqueries(ctx, b, parentID, stmt.Having, params, cteScope); err != nil {
		return err
	}
	if err := e.explainExprSubqueries(ctx, b, parentID, stmt.Qualify, params, cteScope); err != nil {
		return err
	}

	if stmt.HasGroupingSets {
		b.add(parentID, fmt.Sprintf("USE TEMP B-TREE FOR GROUPING SETS (%d sets)", len(stmt.GroupingSets)))
	} else if len(stmt.GroupBy) > 0 {
		if e.canExplainVectorizedGroupBy(ctx, stmt, cteScope) {
			b.add(parentID, "USE VECTORIZED COLUMNAR HASH AGGREGATE FOR GROUP BY")
		} else {
			b.add(parentID, "USE TEMP B-TREE FOR GROUP BY")
		}
	}
	if stmt.Distinct {
		b.add(parentID, "USE TEMP B-TREE FOR DISTINCT")
	}
	if len(stmt.OrderBy) > 0 && !orderCovered {
		b.add(parentID, "USE TEMP B-TREE FOR ORDER BY")
	}
	return nil
}

func (e *Engine) explainTableRefInto(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	parentSelect *SelectStmt,
	ref TableRef,
	singleWhere Expr,
	vtabPushdown Expr,
	orderBy []OrderByItem,
	canCoverOrder bool,
	params []NamedParam,
	cteScope map[string]bool,
) (bool, error) {
	if ref.HasPivotOrUnpivot() {
		return false, e.explainPivotOrUnpivotInto(ctx, b, parentID, ref, params, cteScope)
	}

	if ref.Subquery != nil {
		subLabel := ref.Alias
		if subLabel == "" {
			subLabel = "subquery"
		}
		header := fmt.Sprintf("MATERIALIZE %s", subLabel)
		if ref.Lateral {
			header = fmt.Sprintf("CORRELATED LATERAL SUBQUERY %s", subLabel)
		}
		matID := b.add(parentID, header)
		if err := e.explainSelectInto(ctx, b, matID, ref.Subquery, params, cteScope); err != nil {
			return false, err
		}
		b.add(parentID, fmt.Sprintf("SCAN %s", subLabel))
		return false, nil
	}

	if ref.IsTableFunc {
		if !isSupportedTableFuncName(ref.Name) {
			return false, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
		}
		if isRTreeKNNTableFuncName(ref.Name) {
			b.add(parentID, fmt.Sprintf("SEARCH TABLE FUNCTION %s USING VIRTUAL TABLE INDEX rtree_knn", formatExplainTableLabel(ref.Name, ref.Alias)))
			return false, nil
		}
		b.add(parentID, fmt.Sprintf("SCAN TABLE FUNCTION %s", formatExplainTableLabel(ref.Name, ref.Alias)))
		return false, nil
	}

	hint := indexHintSpec{indexedBy: ref.IndexedBy, notIndexed: ref.NotIndexed}

	if ref.Schema == "" && cteScope[strings.ToLower(ref.Name)] {
		if err := validateNonTableIndexHint(hint); err != nil {
			return false, err
		}
		b.add(parentID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(ref.Name, ref.Alias)))
		return false, nil
	}

	relEng, schName, err := e.resolveRelationEngine(ref.Schema, ref.Name)
	if err != nil {
		return false, err
	}

	lowRef := strings.ToLower(ref.Name)
	if lowRef == "sqlite_schema" || lowRef == "sqlite_master" || lowRef == "sqlite_temp_schema" || lowRef == "sqlite_temp_master" {
		if err := validateNonTableIndexHint(hint); err != nil {
			return false, err
		}
		ts := sqliteSchemaVirtualTable()
		ts.Name = ref.Name
		relEng.explainRowIDTable(ctx, b, parentID, ts, ref.Alias, singleWhere, params)
		return false, nil
	}

	if isSQLiteDbPageTable(lowRef) {
		if err := validateNonTableIndexHint(hint); err != nil {
			return false, err
		}
		relEng.explainDbPageTable(ctx, b, parentID, ref.Alias, singleWhere, params)
		return false, nil
	}

	if vt := relEng.catalog.vtabs[lowRef]; vt != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return false, err
		}
		pred := singleWhere
		if vtabPushdown != nil {
			pred = vtabPushdown
		}
		if hint.notIndexed {
			pred = nil
		}
		if isRTreeVTab(vt) {
			relEng.explainRTreeTable(ctx, b, parentID, vt, ref.Alias, pred, params)
			return false, nil
		}
		relEng.explainFTSTable(ctx, b, parentID, vt, ref.Alias, pred, params)
		return false, nil
	}

	if vs := relEng.catalog.views[lowRef]; vs != nil {
		if err := validateNonTableIndexHint(hint); err != nil {
			return false, err
		}
		matID := b.add(parentID, fmt.Sprintf("MATERIALIZE %s", vs.Name))
		if err := relEng.explainSelectInto(ctx, b, matID, vs.Select, params, cteScope); err != nil {
			return false, err
		}
		b.add(parentID, fmt.Sprintf("SCAN %s", formatExplainTableLabel(vs.Name, ref.Alias)))
		return false, nil
	}

	ts := relEng.catalog.getTable(ref.Name)
	if ts == nil {
		if ref.Schema != "" {
			return false, fmt.Errorf("%w: %s.%s", ErrNoSuchTable, ref.Schema, ref.Name)
		}
		return false, fmt.Errorf("%w: %s", ErrNoSuchTable, ref.Name)
	}

	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs := relEng.extractExplainTablePredicates(ctx, ts, ref.Alias, singleWhere, params)
	concretePreds := relEng.extractConcreteConstantPredicates(ctx, ts, ref.Alias, singleWhere, params)
	covSpec := buildSelectTableCoveringSpec(parentSelect, schName, ts, ref.Alias)
	if ts.WithoutRowID {
		effOB := orderBy
		if covSpec != nil && len(covSpec.orderBy) > 0 {
			effOB = covSpec.orderBy
		}
		return relEng.explainWithoutRowIDTableWithHint(ctx, b, parentID, ts, ref.Alias, singleWhere, eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, effOB, canCoverOrder, hint)
	}
	return relEng.explainRowIDTableWithHint(ctx, b, parentID, ts, ref.Alias, singleWhere, hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, concretePreds, orderBy, canCoverOrder, covSpec, hint)
}

func exprContainsPlaceholder(ex Expr) bool {
	if ex == nil {
		return false
	}
	switch n := ex.(type) {
	case *PlaceholderExpr:
		return true
	case *UnaryExpr:
		return exprContainsPlaceholder(n.Expr)
	case *BinaryExpr:
		return exprContainsPlaceholder(n.Left) || exprContainsPlaceholder(n.Right)
	case *CastExpr:
		return exprContainsPlaceholder(n.Expr)
	case *FuncCallExpr:
		for _, a := range n.Args {
			if exprContainsPlaceholder(a) {
				return true
			}
		}
		return exprContainsPlaceholder(n.Filter)
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprContainsPlaceholder(el) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// isSargableExplainValue reports whether ex can act as a constant/parameter bound in an index seek.
// It supports both bound parameters (e.g. primitives/sql Explain(ctx) passing args...) and unbound
// `?` / `:name` placeholders (e.g. standalone `EXPLAIN QUERY PLAN SELECT ... WHERE col = ?`).
func (e *Engine) isSargableExplainValue(ctx context.Context, ex Expr, params []NamedParam) (val Value, hasConcreteVal bool, sargable bool) {
	if ex == nil || exprReferencesIdentCtx(ctx, ex) {
		return Value{}, false, false
	}
	if lit, ok := ex.(*LiteralExpr); ok && lit.Val.IsNull() {
		return NullValue(), true, false
	}
	ec := &evalContext{ctx: ctx, engine: e, params: params}
	v, err := evalExpr(ec, ex)
	if err == nil {
		if v.IsNull() {
			return NullValue(), true, false
		}
		return v, true, true
	}
	if exprContainsPlaceholder(ex) {
		return Value{}, false, true
	}
	return Value{}, false, false
}

type explainRangeFlags struct {
	hasLow  bool
	lowInc  bool
	hasHigh bool
	highInc bool
}

func (rf explainRangeFlags) formatConds(colName string) []string {
	var out []string
	if rf.hasLow {
		if rf.lowInc {
			out = append(out, colName+">=?")
		} else {
			out = append(out, colName+">?")
		}
	}
	if rf.hasHigh {
		if rf.highInc {
			out = append(out, colName+"<=?")
		} else {
			out = append(out, colName+"<?")
		}
	}
	return out
}

func (e *Engine) extractExplainTablePredicates(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (hasRowIDEq bool, eqCols map[int]bool, rangeCols map[int]*explainRangeFlags, eqExprs map[string]bool, rangeExprs map[string]*explainRangeFlags) {
	eqCols = make(map[int]bool)
	rangeCols = make(map[int]*explainRangeFlags)
	eqExprs = make(map[string]bool)
	rangeExprs = make(map[string]*explainRangeFlags)
	if where == nil {
		return false, eqCols, rangeCols, eqExprs, rangeExprs
	}

	resolveTargetCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return -1, false, false
			}
		}
		cLow := strings.ToLower(id.Name)
		if idx, exists := ts.ColIndex[cLow]; exists {
			if idx == ts.RowIDColIdx && !ts.WithoutRowID {
				return idx, true, true
			}
			return idx, false, true
		}
		if isRowIDPseudoCol(cLow) && !ts.WithoutRowID {
			return -1, true, true
		}
		return -1, false, false
	}

	getRange := func(ci int) *explainRangeFlags {
		rf := rangeCols[ci]
		if rf == nil {
			rf = &explainRangeFlags{}
			rangeCols[ci] = rf
		}
		return rf
	}

	getExprRange := func(sig string) *explainRangeFlags {
		rf := rangeExprs[sig]
		if rf == nil {
			rf = &explainRangeFlags{}
			rangeExprs[sig] = rf
		}
		return rf
	}

	recordOpFlags := func(r *explainRangeFlags, op BinaryOp) {
		switch op {
		case OpGt:
			r.hasLow = true
		case OpGte:
			if !r.hasLow {
				r.lowInc = true
			}
			r.hasLow = true
		case OpLt:
			r.hasHigh = true
		case OpLte:
			if !r.hasHigh {
				r.highInc = true
			}
			r.hasHigh = true
		}
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				ci, isRID, okCol := resolveTargetCol(n.Left)
				rhs := n.Right
				op := n.Op
				if !okCol {
					ci, isRID, okCol = resolveTargetCol(n.Right)
					rhs = n.Left
					op = flipComparisonOp(op)
				}
				if okCol {
					val, hasVal, sarg := e.isSargableExplainValue(ctx, rhs, params)
					if !sarg {
						continue
					}
					if isRID {
						if op == OpEq {
							if hasVal {
								co := ApplyAffinity(val, AffinityInteger)
								if co.Kind() != KindInt64 {
									continue
								}
							}
							hasRowIDEq = true
						}
						continue
					}
					if op == OpEq {
						eqCols[ci] = true
					} else {
						recordOpFlags(getRange(ci), op)
					}
					continue
				}

				if exprReferencesOnlyTable(ts, alias, n.Left) {
					if _, _, sarg := e.isSargableExplainValue(ctx, n.Right, params); sarg {
						sig := normalizeIndexExpr(ts, alias, n.Left)
						if n.Op == OpEq {
							eqExprs[sig] = true
						} else {
							recordOpFlags(getExprRange(sig), n.Op)
						}
						continue
					}
				}
				if exprReferencesOnlyTable(ts, alias, n.Right) {
					if _, _, sarg := e.isSargableExplainValue(ctx, n.Left, params); sarg {
						sig := normalizeIndexExpr(ts, alias, n.Right)
						fop := flipComparisonOp(n.Op)
						if fop == OpEq {
							eqExprs[sig] = true
						} else {
							recordOpFlags(getExprRange(sig), fop)
						}
						continue
					}
				}
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			_, _, sargL := e.isSargableExplainValue(ctx, n.Low, params)
			_, _, sargH := e.isSargableExplainValue(ctx, n.High, params)
			if !sargL || !sargH {
				continue
			}
			if ci, isRID, okCol := resolveTargetCol(n.Expr); okCol {
				if isRID {
					continue
				}
				r := getRange(ci)
				if !r.hasLow {
					r.lowInc = true
				}
				r.hasLow = true
				if !r.hasHigh {
					r.highInc = true
				}
				r.hasHigh = true
			} else if exprReferencesOnlyTable(ts, alias, n.Expr) {
				r := getExprRange(normalizeIndexExpr(ts, alias, n.Expr))
				if !r.hasLow {
					r.lowInc = true
				}
				r.hasLow = true
				if !r.hasHigh {
					r.highInc = true
				}
				r.hasHigh = true
			}
		}
	}
	return hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs
}

func formatExplainIndexSlotName(ts *tableSchema, idx *indexSchema, slot int) string {
	if slot >= 0 && slot < len(idx.ColIndices) {
		ci := idx.ColIndices[slot]
		if ci >= 0 && ci < len(ts.Columns) {
			return ts.Columns[ci].Name
		}
	}
	return "<expr>"
}

func (e *Engine) explainRowIDTable(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) {
	_ = e.explainRowIDTableWithOrder(ctx, b, parentID, ts, alias, where, nil, false, params, nil)
}

func (e *Engine) explainRowIDTableWithOrder(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	orderBy []OrderByItem,
	canCoverOrder bool,
	params []NamedParam,
	covSpec *coveringScanSpec,
) bool {
	tblLabel := formatExplainTableLabel(ts.Name, alias)
	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs := e.extractExplainTablePredicates(ctx, ts, alias, where, params)
	concretePreds := e.extractConcreteConstantPredicates(ctx, ts, alias, where, params)

	if hasRowIDEq {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (rowid=?)", tblLabel))
		return canCoverOrder // at most 1 row returned
	}

	if exprHasRowValuePredicate(where) {
		if covered, handled := e.tryExplainRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, params, covSpec, nil); handled {
			return covered
		}
	}

	bestIdx, bestEqCount, bestRange := chooseBestExplainRowIDIndexWithStat4(ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, covSpec, concretePreds)

	if bestIdx != nil {
		var conds []string
		for i := 0; i < bestEqCount; i++ {
			colName := formatExplainIndexSlotName(ts, bestIdx, i)
			conds = append(conds, colName+"=?")
		}
		if bestRange != nil && bestEqCount < len(bestIdx.ColIndices) {
			rColName := formatExplainIndexSlotName(ts, bestIdx, bestEqCount)
			conds = append(conds, bestRange.formatConds(rColName)...)
		}
		if isCoveringRowIDIndex(ts, bestIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		} else {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		}
		covered := canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, bestIdx, bestEqCount)
		return covered
	}

	if hasRowIDIn, inIdx, inEqLen := e.chooseExplainRowIDInPlan(ctx, ts, alias, where, params, eqCols, eqExprs, covSpec); hasRowIDIn || inIdx != nil {
		if hasRowIDIn {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INTEGER PRIMARY KEY (rowid=?)", tblLabel))
			return false
		}
		var conds []string
		for i := 0; i <= inEqLen; i++ {
			conds = append(conds, formatExplainIndexSlotName(ts, inIdx, i)+"=?")
		}
		if isCoveringRowIDIndex(ts, inIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, inIdx.Name, strings.Join(conds, " AND ")))
		} else {
			b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, inIdx.Name, strings.Join(conds, " AND ")))
		}
		return false
	}

	if orderIdx, _ := chooseBestOrderByScanIndex(ts, alias, where, covSpec); orderIdx != nil {
		if isCoveringRowIDIndex(ts, orderIdx, covSpec) {
			b.add(parentID, fmt.Sprintf("SCAN %s USING COVERING INDEX %s", tblLabel, orderIdx.Name))
		} else {
			b.add(parentID, fmt.Sprintf("SCAN %s USING INDEX %s", tblLabel, orderIdx.Name))
		}
		return canCoverOrder
	}

	if scanIdx := chooseBestCoveringScanIndex(ts, alias, where, covSpec); scanIdx != nil {
		b.add(parentID, fmt.Sprintf("SCAN %s USING COVERING INDEX %s", tblLabel, scanIdx.Name))
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, scanIdx, 0)
	}

	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
	if canCoverOrder && len(orderBy) == 1 && !orderBy[0].Desc && orderBy[0].NullsFirst == nil {
		if id, ok := orderBy[0].Expr.(*IdentExpr); ok {
			cLow := strings.ToLower(id.Name)
			if isRowIDPseudoCol(cLow) || (ts.RowIDColIdx >= 0 && strings.EqualFold(ts.Columns[ts.RowIDColIdx].Name, id.Name)) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) explainWithoutRowIDTable(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) {
	_ = e.explainWithoutRowIDTableWithOrder(ctx, b, parentID, ts, alias, where, nil, false, params)
}

func (e *Engine) explainWithoutRowIDTableWithOrder(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	orderBy []OrderByItem,
	canCoverOrder bool,
	params []NamedParam,
) bool {
	tblLabel := formatExplainTableLabel(ts.Name, alias)
	_, eqCols, rangeCols, eqExprs, rangeExprs := e.extractExplainTablePredicates(ctx, ts, alias, where, params)
	concretePreds := e.extractConcreteConstantPredicates(ctx, ts, alias, where, params)

	if exprHasRowValuePredicate(where) {
		if covered, handled := e.tryExplainWithoutRowIDCompositeTupleSeek(ctx, b, parentID, ts, alias, where, orderBy, canCoverOrder, params, nil); handled {
			return covered
		}
	}

	pkEqCount := 0
	for _, pkCol := range ts.PKColIndices {
		if eqCols[pkCol] {
			pkEqCount++
		} else {
			break
		}
	}
	var pkRange *explainRangeFlags
	if pkEqCount < len(ts.PKColIndices) {
		pkRange = rangeCols[ts.PKColIndices[pkEqCount]]
	}

	usePK, bestIdx, bestIdxEqCount, bestIdxRange := chooseBestExplainWithoutRowIDPlanWithStat4(ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, concretePreds)

	if usePK {
		var conds []string
		for i := 0; i < pkEqCount; i++ {
			colName := ts.Columns[ts.PKColIndices[i]].Name
			conds = append(conds, colName+"=?")
		}
		if pkRange != nil && pkEqCount < len(ts.PKColIndices) {
			rColName := ts.Columns[ts.PKColIndices[pkEqCount]].Name
			conds = append(conds, pkRange.formatConds(rColName)...)
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (%s)", tblLabel, strings.Join(conds, " AND ")))
		if pkEqCount == len(ts.PKColIndices) {
			return canCoverOrder
		}
		return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, pkEqCount)
	}

	if bestIdx != nil {
		var conds []string
		for i := 0; i < bestIdxEqCount; i++ {
			colName := formatExplainIndexSlotName(ts, bestIdx, i)
			conds = append(conds, colName+"=?")
		}
		if bestIdxRange != nil && bestIdxEqCount < len(bestIdx.ColIndices) {
			rColName := formatExplainIndexSlotName(ts, bestIdx, bestIdxEqCount)
			conds = append(conds, bestIdxRange.formatConds(rColName)...)
		}
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, bestIdx.Name, strings.Join(conds, " AND ")))
		return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, bestIdx, bestIdxEqCount)
	}

	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
	return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, 0)
}

func isOrderByCoveredByIndexSchema(
	ts *tableSchema,
	alias string,
	orderBy []OrderByItem,
	idx *indexSchema,
	eqPrefixLen int,
) bool {
	if len(orderBy) == 0 {
		return true
	}
	if idx == nil {
		return false
	}
	slotMatchesOrderExpr := func(slot int, ex Expr) bool {
		if slot < 0 || slot >= len(idx.ColIndices) {
			return false
		}
		ci := idx.ColIndices[slot]
		if ci >= 0 {
			id, ok := ex.(*IdentExpr)
			if !ok {
				return false
			}
			if id.Table != "" && !strings.EqualFold(id.Table, ts.Name) && (alias == "" || !strings.EqualFold(id.Table, alias)) {
				return false
			}
			 resolvedCI, exists := ts.ColIndex[strings.ToLower(id.Name)]
			return exists && resolvedCI == ci
		}
		if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
			return exprReferencesOnlyTable(ts, alias, ex) &&
				normalizeIndexExpr(ts, alias, ex) == normalizeIndexExpr(ts, "", idx.ColExprs[slot])
		}
		return false
	}

	pos := eqPrefixLen
	for _, ob := range orderBy {
		if ob.NullsFirst != nil {
			return false
		}
		alreadyPinned := false
		for p := 0; p < eqPrefixLen && p < len(idx.ColIndices); p++ {
			if slotMatchesOrderExpr(p, ob.Expr) {
				alreadyPinned = true
				break
			}
		}
		if alreadyPinned {
			continue
		}
		if pos >= len(idx.ColIndices) || !slotMatchesOrderExpr(pos, ob.Expr) {
			return false
		}
		descAtPos := pos < len(idx.Desc) && idx.Desc[pos]
		if ob.Desc != descAtPos {
			return false
		}
		pos++
	}
	return true
}

func isOrderByCoveredByIndex(
	ts *tableSchema,
	alias string,
	orderBy []OrderByItem,
	idxCols []int,
	idxDesc []bool,
	eqPrefixLen int,
) bool {
	if len(orderBy) == 0 {
		return true
	}
	pos := eqPrefixLen
	for _, ob := range orderBy {
		if ob.NullsFirst != nil {
			return false
		}
		id, ok := ob.Expr.(*IdentExpr)
		if !ok {
			return false
		}
		if id.Table != "" && !strings.EqualFold(id.Table, ts.Name) && (alias == "" || !strings.EqualFold(id.Table, alias)) {
			return false
		}
		ci, exists := ts.ColIndex[strings.ToLower(id.Name)]
		if !exists {
			return false
		}
		// Skip equality-pinned prefix columns if repeated in ORDER BY.
		alreadyPinned := false
		for p := 0; p < eqPrefixLen && p < len(idxCols); p++ {
			if idxCols[p] == ci {
				alreadyPinned = true
				break
			}
		}
		if alreadyPinned {
			continue
		}
		if pos >= len(idxCols) || idxCols[pos] != ci {
			return false
		}
		descAtPos := pos < len(idxDesc) && idxDesc[pos]
		if ob.Desc != descAtPos {
			return false
		}
		pos++
	}
	return true
}

func (e *Engine) explainFTSTable(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	vt *vtabSchema,
	alias string,
	where Expr,
	params []NamedParam,
) {
	tblLabel := formatExplainTableLabel(vt.Name, alias)
	if where == nil {
		b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
		return
	}

	effName := vt.Name
	if alias != "" {
		effName = alias
	}
	matchesRef := func(tbl string) bool {
		return strings.EqualFold(tbl, effName) || (alias == "" && strings.EqualFold(tbl, vt.Name))
	}

	for _, conj := range splitConjunctsFTS(where) {
		switch ex := conj.(type) {
		case *MatchExpr:
			if ex.Not {
				continue
			}
			id, ok := ex.Expr.(*IdentExpr)
			if !ok {
				continue
			}
			matchTarget := ""
			if id.Table == "" {
				if matchesRef(id.Name) {
					matchTarget = vt.Name
				} else if cidx, ok := vt.ColIndex[strings.ToLower(id.Name)]; ok {
					matchTarget = vt.ColNames[cidx]
				}
			} else if matchesRef(id.Table) {
				if strings.EqualFold(id.Name, vt.Name) || strings.EqualFold(id.Name, effName) {
					matchTarget = vt.Name
				} else if cidx, ok := vt.ColIndex[strings.ToLower(id.Name)]; ok {
					matchTarget = vt.ColNames[cidx]
				}
			}
			if matchTarget == "" {
				continue
			}
			if _, _, sarg := e.isSargableExplainValue(ctx, ex.Pattern, params); sarg {
				b.add(parentID, fmt.Sprintf("SEARCH %s USING VIRTUAL TABLE INDEX fts5 (%s=?)", tblLabel, matchTarget))
				return
			}

		case *BinaryExpr:
			if ex.Op != OpEq {
				continue
			}
			if id, ok := ex.Left.(*IdentExpr); ok && id.Table == "" && matchesRef(id.Name) {
				if _, isCol := vt.ColIndex[strings.ToLower(id.Name)]; !isCol {
					if _, _, sarg := e.isSargableExplainValue(ctx, ex.Right, params); sarg {
						b.add(parentID, fmt.Sprintf("SEARCH %s USING VIRTUAL TABLE INDEX fts5 (%s=?)", tblLabel, vt.Name))
						return
					}
				}
			}
		}
	}

	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
}

func (e *Engine) explainRTreeTable(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	vt *vtabSchema,
	alias string,
	where Expr,
	params []NamedParam,
) {
	tblLabel := formatExplainTableLabel(vt.Name, alias)
	if where == nil {
		b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
		return
	}

	matchCol := func(ex Expr) (int, bool) {
		id, ok := ex.(*IdentExpr)
		if !ok {
			return -1, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, vt.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return -1, false
			}
		}
		cLow := strings.ToLower(id.Name)
		if ci, exists := vt.ColIndex[cLow]; exists {
			return ci, true
		}
		if isRowIDPseudoCol(cLow) {
			return 0, true
		}
		return -1, false
	}

	hasExactID := false
	var spatialConds []string

	recordOp := func(ci int, op BinaryOp, rhs Expr) {
		if _, _, sarg := e.isSargableExplainValue(ctx, rhs, params); !sarg {
			return
		}
		if ci == 0 {
			if op == OpEq {
				hasExactID = true
			}
			return
		}
		colName := vt.ColNames[ci]
		switch op {
		case OpEq:
			spatialConds = append(spatialConds, colName+"=?")
		case OpLt:
			spatialConds = append(spatialConds, colName+"<?")
		case OpLte:
			spatialConds = append(spatialConds, colName+"<=?")
		case OpGt:
			spatialConds = append(spatialConds, colName+">?")
		case OpGte:
			spatialConds = append(spatialConds, colName+">=?")
		}
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			if ci, ok := matchCol(n.Left); ok {
				recordOp(ci, n.Op, n.Right)
			} else if ci, ok := matchCol(n.Right); ok {
				recordOp(ci, flipComparisonOp(n.Op), n.Left)
			}
		case *BetweenExpr:
			if !n.Not {
				if ci, ok := matchCol(n.Expr); ok && ci > 0 {
					_, _, sL := e.isSargableExplainValue(ctx, n.Low, params)
					_, _, sH := e.isSargableExplainValue(ctx, n.High, params)
					if sL && sH {
						colName := vt.ColNames[ci]
						spatialConds = append(spatialConds, colName+">=?", colName+"<=?")
					}
				}
			}
		case *MatchExpr:
			if cond, ok := e.explainRTreeGeometryMatchCond(ctx, vt, alias, n, params); ok {
				spatialConds = append(spatialConds, cond)
			}
		}
	}

	if hasExactID {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING VIRTUAL TABLE INDEX rtree_rowid (%s=?)", tblLabel, vt.ColNames[0]))
		return
	}
	if len(spatialConds) > 0 {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING VIRTUAL TABLE INDEX rtree (%s)", tblLabel, strings.Join(spatialConds, " AND ")))
		return
	}
	b.add(parentID, fmt.Sprintf("SCAN %s", tblLabel))
}

func (e *Engine) explainExprSubqueries(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ex Expr,
	params []NamedParam,
	cteScope map[string]bool,
) error {
	if ex == nil {
		return nil
	}
	switch n := ex.(type) {
	case *SubqueryExpr:
		if n.Select != nil {
			label := "SCALAR SUBQUERY"
			if n.Exists {
				label = "EXISTS SUBQUERY"
			}
			subID := b.add(parentID, label)
			return e.explainSelectInto(ctx, b, subID, n.Select, params, cteScope)
		}
	case *InExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope); err != nil {
			return err
		}
		if n.Subquery != nil {
			subID := b.add(parentID, "LIST SUBQUERY")
			return e.explainSelectInto(ctx, b, subID, n.Subquery, params, cteScope)
		}
		for _, item := range n.List {
			if err := e.explainExprSubqueries(ctx, b, parentID, item, params, cteScope); err != nil {
				return err
			}
		}
	case *RowValueExpr:
		for _, el := range n.Elems {
			if err := e.explainExprSubqueries(ctx, b, parentID, el, params, cteScope); err != nil {
				return err
			}
		}
	case *UnaryExpr:
		return e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope)
	case *BinaryExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Left, params, cteScope); err != nil {
			return err
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.Right, params, cteScope)
	case *IsNullExpr:
		return e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope)
	case *BetweenExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope); err != nil {
			return err
		}
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Low, params, cteScope); err != nil {
			return err
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.High, params, cteScope)
	case *LikeExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope); err != nil {
			return err
		}
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Pattern, params, cteScope); err != nil {
			return err
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.Escape, params, cteScope)
	case *MatchExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope); err != nil {
			return err
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.Pattern, params, cteScope)
	case *FuncCallExpr:
		for _, a := range n.Args {
			if err := e.explainExprSubqueries(ctx, b, parentID, a, params, cteScope); err != nil {
				return err
			}
		}
		for _, wg := range n.WithinGroup {
			if err := e.explainExprSubqueries(ctx, b, parentID, wg.Expr, params, cteScope); err != nil {
				return err
			}
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.Filter, params, cteScope)
	case *WindowExpr:
		if n.Func != nil {
			if err := e.explainExprSubqueries(ctx, b, parentID, n.Func, params, cteScope); err != nil {
				return err
			}
		}
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Filter, params, cteScope); err != nil {
			return err
		}
		for _, pe := range n.Spec.PartitionBy {
			if err := e.explainExprSubqueries(ctx, b, parentID, pe, params, cteScope); err != nil {
				return err
			}
		}
		for _, ob := range n.Spec.OrderBy {
			if err := e.explainExprSubqueries(ctx, b, parentID, ob.Expr, params, cteScope); err != nil {
				return err
			}
		}
		if n.Spec.Frame != nil {
			if err := e.explainExprSubqueries(ctx, b, parentID, n.Spec.Frame.Start.Offset, params, cteScope); err != nil {
				return err
			}
			if err := e.explainExprSubqueries(ctx, b, parentID, n.Spec.Frame.End.Offset, params, cteScope); err != nil {
				return err
			}
		}
		return nil
	case *CaseExpr:
		if err := e.explainExprSubqueries(ctx, b, parentID, n.Operand, params, cteScope); err != nil {
			return err
		}
		for _, w := range n.Whens {
			if err := e.explainExprSubqueries(ctx, b, parentID, w.Cond, params, cteScope); err != nil {
				return err
			}
			if err := e.explainExprSubqueries(ctx, b, parentID, w.Then, params, cteScope); err != nil {
				return err
			}
		}
		return e.explainExprSubqueries(ctx, b, parentID, n.Else, params, cteScope)
	case *CastExpr:
		return e.explainExprSubqueries(ctx, b, parentID, n.Expr, params, cteScope)
	}
	return nil
}
