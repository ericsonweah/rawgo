package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	maxTriggerDepth = 32
	maxViewDepth    = 32
)

var errTriggerRaiseIgnore = errors.New("sqlite: trigger RAISE(IGNORE)")

type triggerRaiseError struct {
	kind RaiseKind
	msg  string
}

func (e *triggerRaiseError) Error() string {
	return fmt.Sprintf("%s: %s", ErrConstraint.Error(), e.msg)
}

func (e *triggerRaiseError) Unwrap() error {
	return ErrConstraint
}

func isRaiseRollback(err error) bool {
	var re *triggerRaiseError
	return errors.As(err, &re) && re.kind == RaiseRollback
}

type viewSchema struct {
	SchemaRowID int64
	Name        string
	Columns     []string
	Select      *SelectStmt
	SQL         string
}

type triggerSchema struct {
	SchemaRowID int64
	Name        string
	TblName     string
	Timing      TriggerTiming
	Event       TriggerEvent
	UpdateCols  []string
	ForEachRow  bool
	When        Expr
	Body        []Statement
	SQL         string
}

type triggerRowScope struct {
	withoutRowID bool
	hasOld       bool
	oldRowID     int64
	hasOldRowID  bool
	oldCols      map[string]Value

	hasNew      bool
	newRowID    int64
	hasNewRowID bool
	newCols     map[string]Value
}

type triggerActiveFrame struct {
	trgSchema   string
	tblSchema   string
	triggerName string
	tableName   string
	event       TriggerEvent
	ownerEng    *Engine
}

type triggerCallStack struct {
	frames []triggerActiveFrame
}

type (
	triggerScopeCtxKey struct{}
	triggerStackCtxKey struct{}
	viewDepthCtxKey    struct{}
)

func withTriggerRowScope(ctx context.Context, scope *triggerRowScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, triggerScopeCtxKey{}, scope)
}

func triggerScopeFromContext(ctx context.Context) *triggerRowScope {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(triggerScopeCtxKey{}).(*triggerRowScope)
	return sc
}

func withTriggerStack(ctx context.Context, stack *triggerCallStack) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, triggerStackCtxKey{}, stack)
}

func triggerStackFromContext(ctx context.Context) *triggerCallStack {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(triggerStackCtxKey{}).(*triggerCallStack)
	return st
}

func inTriggerExecution(ctx context.Context) bool {
	st := triggerStackFromContext(ctx)
	return st != nil && len(st.frames) > 0
}

func viewDepthFromContext(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	d, _ := ctx.Value(viewDepthCtxKey{}).(int)
	return d
}

func withViewDepth(ctx context.Context, d int) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, viewDepthCtxKey{}, d)
}

func evalRaiseExpr(ec *evalContext, r *RaiseExpr) (Value, error) {
	if !inTriggerExecution(ec.ctx) {
		return Value{}, fmt.Errorf("%w: RAISE() may only be used within a trigger-program", ErrSyntax)
	}
	if r.Kind == RaiseIgnore {
		return Value{}, errTriggerRaiseIgnore
	}
	msg := "abort"
	if r.Message != nil {
		mv, err := evalExpr(ec, r.Message)
		if err != nil {
			return Value{}, err
		}
		msg = mv.AsString()
	}
	return Value{}, &triggerRaiseError{
		kind: r.Kind,
		msg:  msg,
	}
}

func buildTriggerColMap(cols []columnSchema, vals []Value) map[string]Value {
	m := make(map[string]Value, len(cols))
	for i, c := range cols {
		if i < len(vals) {
			m[strings.ToLower(c.Name)] = vals[i]
		} else {
			m[strings.ToLower(c.Name)] = NullValue()
		}
	}
	return m
}

func buildTriggerNamedColMap(colNames []string, vals []Value) map[string]Value {
	m := make(map[string]Value, len(colNames))
	for i, name := range colNames {
		if i < len(vals) {
			m[strings.ToLower(name)] = vals[i]
		} else {
			m[strings.ToLower(name)] = NullValue()
		}
	}
	return m
}

// ============================================================================
// Trigger & View DDL Execution
// ============================================================================

func (e *Engine) execCreateView(stmt *CreateViewStmt) error {
	if isReservedSystemTable(stmt.Name) {
		return fmt.Errorf("%w: view %s may not be created", ErrSyntax, stmt.Name)
	}
	low := strings.ToLower(stmt.Name)
	if e.catalog.tables[low] != nil || e.catalog.views[low] != nil || e.catalog.vtabs[low] != nil {
		if stmt.IfNotExists {
			return nil
		}
		return fmt.Errorf("sqlite: table or view %s already exists", stmt.Name)
	}
	if _, err := e.pager.insertSchemaEntry("view", stmt.Name, stmt.Name, 0, TextValue(stmt.RawSQL)); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) execDropView(stmt *DropViewStmt) error {
	if e.hasIncrementalView(stmt.Name) {
		return e.execDropIncrementalViewStmt(&DropIncrementalViewStmt{
			IfExists: stmt.IfExists,
			Schema:   stmt.Schema,
			Name:     stmt.Name,
		})
	}
	low := strings.ToLower(stmt.Name)
	if e.catalog.tables[low] != nil || e.catalog.vtabs[low] != nil {
		return fmt.Errorf("sqlite: use DROP TABLE to delete table %s", stmt.Name)
	}
	vs := e.catalog.views[low]
	if vs == nil {
		if stmt.IfExists {
			return nil
		}
		return fmt.Errorf("sqlite: no such view: %s", stmt.Name)
	}
	if err := e.dropTriggersForObject(vs.Name); err != nil {
		return err
	}
	if err := e.pager.deleteSchemaEntry(vs.SchemaRowID); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) execCreateTrigger(stmt *CreateTriggerStmt) error {
	if isReservedSystemTable(stmt.Name) {
		return fmt.Errorf("%w: trigger %s may not be created", ErrSyntax, stmt.Name)
	}
	low := strings.ToLower(stmt.Name)
	if e.catalog.triggers[low] != nil {
		if stmt.IfNotExists {
			return nil
		}
		return fmt.Errorf("sqlite: trigger %s already exists", stmt.Name)
	}

	tblLow := strings.ToLower(stmt.Table)
	var targetTS *tableSchema
	var targetVS *viewSchema
	var targetVT *vtabSchema

	targetTS = e.catalog.tables[tblLow]
	targetVS = e.catalog.views[tblLow]
	targetVT = e.catalog.vtabs[tblLow]

	// A TEMP trigger may target an object in main or an attached database.
	if targetTS == nil && targetVS == nil && targetVT == nil && strings.EqualFold(e.effectiveSchemaName(), "temp") {
		if relEng, _, err := e.rootCoordinator().resolveRelationEngine("", stmt.Table); err == nil && relEng != nil {
			targetTS = relEng.catalog.tables[tblLow]
			targetVS = relEng.catalog.views[tblLow]
			targetVT = relEng.catalog.vtabs[tblLow]
		}
	}

	if targetTS == nil && targetVS == nil && targetVT == nil {
		return fmt.Errorf("%w: %s", ErrNoSuchTable, stmt.Table)
	}
	if targetVT != nil {
		return fmt.Errorf("sqlite: cannot create triggers on virtual tables: %s", stmt.Table)
	}
	if stmt.Timing == TriggerInsteadOf && targetVS == nil {
		return fmt.Errorf("sqlite: cannot create INSTEAD OF trigger on table: %s", stmt.Table)
	}
	if stmt.Timing != TriggerInsteadOf && targetVS != nil {
		return fmt.Errorf("sqlite: cannot create BEFORE/AFTER trigger on view: %s", stmt.Table)
	}

	if targetTS != nil && len(stmt.UpdateCols) > 0 {
		for _, uc := range stmt.UpdateCols {
			if _, ok := targetTS.ColIndex[strings.ToLower(uc)]; !ok {
				return fmt.Errorf("%w: %s", ErrNoSuchColumn, uc)
			}
		}
	}

	canonicalTbl := stmt.Table
	if targetTS != nil {
		canonicalTbl = targetTS.Name
	} else if targetVS != nil {
		canonicalTbl = targetVS.Name
	}

	if _, err := e.pager.insertSchemaEntry("trigger", stmt.Name, canonicalTbl, 0, TextValue(stmt.RawSQL)); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) execDropTrigger(stmt *DropTriggerStmt) error {
	trg := e.catalog.triggers[strings.ToLower(stmt.Name)]
	if trg == nil {
		if stmt.IfExists {
			return nil
		}
		return fmt.Errorf("sqlite: no such trigger: %s", stmt.Name)
	}
	if err := e.pager.deleteSchemaEntry(trg.SchemaRowID); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) dropTriggersForObject(objName string) error {
	for _, trg := range e.catalog.triggerOrder {
		if strings.EqualFold(trg.TblName, objName) {
			if err := e.pager.deleteSchemaEntry(trg.SchemaRowID); err != nil {
				return err
			}
		}
	}
	// Also clean up any TEMP triggers pointing to objName if tempEngine is initialized.
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	root.shared.attachMu.RUnlock()
	if te != nil && te != e {
		removedTemp := false
		for _, trg := range te.catalog.triggerOrder {
			if strings.EqualFold(trg.TblName, objName) {
				if err := e.ensureEngineInTx(te); err != nil {
					return err
				}
				if err := te.pager.deleteSchemaEntry(trg.SchemaRowID); err != nil {
					return err
				}
				removedTemp = true
			}
		}
		if removedTemp {
			if err := te.reloadCatalog(); err != nil {
				return err
			}
		}
	}
	return nil
}

// ============================================================================
// Trigger Matching & Execution
// ============================================================================

type candidateTrigger struct {
	ownerEng *Engine
	schema   string
	trg      *triggerSchema
}

func (e *Engine) collectMatchingTriggers(
	tblName string,
	timing TriggerTiming,
	event TriggerEvent,
	modifiedCols map[string]bool,
) []candidateTrigger {
	var out []candidateTrigger

	matchFromEngine := func(owner *Engine, sch string) {
		for _, trg := range owner.catalog.triggerOrder {
			if !strings.EqualFold(trg.TblName, tblName) || trg.Timing != timing || trg.Event != event {
				continue
			}
			if event == TriggerUpdate && len(trg.UpdateCols) > 0 && modifiedCols != nil {
				anyCol := false
				for _, uc := range trg.UpdateCols {
					if modifiedCols[strings.ToLower(uc)] {
						anyCol = true
						break
					}
				}
				if !anyCol {
					continue
				}
			}
			out = append(out, candidateTrigger{
				ownerEng: owner,
				schema:   sch,
				trg:      trg,
			})
		}
	}

	matchFromEngine(e, e.effectiveSchemaName())

	// Include TEMP triggers attached to this table if e is not itself temp.
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	root.shared.attachMu.RUnlock()
	if te != nil && te != e {
		matchFromEngine(te, "temp")
	}
	return out
}

// fireRowTriggers executes all matching triggers for a single row event.
// Returns skippedRow=true if a BEFORE or INSTEAD OF trigger raised RAISE(IGNORE).
func (e *Engine) fireRowTriggers(
	ctx context.Context,
	tblName string,
	timing TriggerTiming,
	event TriggerEvent,
	modifiedCols map[string]bool,
	scope *triggerRowScope,
) (skippedRow bool, err error) {
	candidates := e.collectMatchingTriggers(tblName, timing, event, modifiedCols)
	if len(candidates) == 0 {
		return false, nil
	}

	root := e.rootCoordinator()
	savedRootLastID := root.getLastInsertID()
	savedRootChanges := root.getLastChanges()
	savedLocalLastID := e.getLastInsertID()
	savedLocalChanges := e.getLastChanges()
	defer func() {
		root.setLastInsertID(savedRootLastID)
		root.setLastChanges(savedRootChanges)
		if e != root {
			e.setLastInsertID(savedLocalLastID)
			e.setLastChanges(savedLocalChanges)
		}
	}()

	curStack := triggerStackFromContext(ctx)
	var baseFrames []triggerActiveFrame
	if curStack != nil {
		baseFrames = curStack.frames
	}
	recEnabled := root.recursiveTriggersEnabled()
	targetSch := e.effectiveSchemaName()

	for _, cand := range candidates {
		if !recEnabled {
			alreadyActive := false
			for _, f := range baseFrames {
				if strings.EqualFold(f.trgSchema, cand.schema) && strings.EqualFold(f.triggerName, cand.trg.Name) {
					alreadyActive = true
					break
				}
				if strings.EqualFold(f.tblSchema, targetSch) && strings.EqualFold(f.tableName, tblName) && f.event == event {
					alreadyActive = true
					break
				}
			}
			if alreadyActive {
				continue
			}
		}

		if len(baseFrames) >= maxTriggerDepth {
			return false, fmt.Errorf("sqlite: too many levels of trigger recursion")
		}

		nextFrames := make([]triggerActiveFrame, len(baseFrames)+1)
		copy(nextFrames, baseFrames)
		nextFrames[len(baseFrames)] = triggerActiveFrame{
			trgSchema:   cand.schema,
			tblSchema:   targetSch,
			triggerName: cand.trg.Name,
			tableName:   tblName,
			event:       event,
			ownerEng:    cand.ownerEng,
		}
		trgCtx := withTriggerRowScope(ctx, scope)
		trgCtx = withTriggerStack(trgCtx, &triggerCallStack{frames: nextFrames})

		if cand.trg.When != nil {
			ec := &evalContext{
				ctx:    trgCtx,
				engine: cand.ownerEng,
			}
			wv, werr := evalExpr(ec, cand.trg.When)
			if werr != nil {
				if errors.Is(werr, errTriggerRaiseIgnore) {
					if timing == TriggerBefore || timing == TriggerInsteadOf {
						return true, nil
					}
					continue
				}
				return false, werr
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}

		for _, bodyStmt := range cand.trg.Body {
			berr := cand.ownerEng.execTriggerBodyStatement(trgCtx, bodyStmt)
			if berr != nil {
				if errors.Is(berr, errTriggerRaiseIgnore) {
					if timing == TriggerBefore || timing == TriggerInsteadOf {
						return true, nil
					}
					break
				}
				return false, berr
			}
		}
	}
	return false, nil
}

func (e *Engine) execTriggerBodyStatement(ctx context.Context, stmt Statement) error {
	switch s := stmt.(type) {
	case *SelectStmt:
		_, err := e.execSelectInternal(ctx, s, nil)
		return err
	case *InsertStmt:
		targetEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		if err := e.ensureEngineInTx(targetEng); err != nil {
			return err
		}
		_, err = targetEng.execInsert(ctx, s, nil)
		return err
	case *UpdateStmt:
		targetEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		if err := e.ensureEngineInTx(targetEng); err != nil {
			return err
		}
		_, err = targetEng.execUpdate(ctx, s, nil)
		return err
	case *DeleteStmt:
		targetEng, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return err
		}
		if err := e.ensureEngineInTx(targetEng); err != nil {
			return err
		}
		_, err = targetEng.execDelete(ctx, s, nil)
		return err
	default:
		return fmt.Errorf("%w: unsupported statement %T in trigger", ErrSyntax, stmt)
	}
}

// ============================================================================
// View Expansion & INSTEAD OF View DML
// ============================================================================

func (e *Engine) materializeView(ctx context.Context, vs *viewSchema) ([]string, [][]Value, error) {
	depth := viewDepthFromContext(ctx)
	if depth >= maxViewDepth {
		return nil, nil, fmt.Errorf("sqlite: view %s is circularly defined", vs.Name)
	}
	vCtx := withViewDepth(ctx, depth+1)
	// Strip trigger row scope so view query column resolution never accidentally resolves OLD/NEW.
	vCtx = withTriggerRowScope(vCtx, nil)

	qr, err := e.execSelectWithCTEs(vCtx, vs.Select, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	cols := qr.Columns
	if len(vs.Columns) > 0 {
		if len(vs.Columns) != len(qr.Columns) {
			return nil, nil, fmt.Errorf("%w: view %s has %d column names but query returns %d columns",
				ErrSyntax, vs.Name, len(vs.Columns), len(qr.Columns))
		}
		cols = make([]string, len(vs.Columns))
		copy(cols, vs.Columns)
	}
	return cols, qr.Rows, nil
}

func (e *Engine) loadViewTableRef(
	ctx context.Context,
	vs *viewSchema,
	schemaName string,
	alias string,
	singleWhere Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	colNames, rows, err := e.materializeView(ctx, vs)
	if err != nil {
		return tableBinding{}, nil, err
	}
	colIdx := make(map[string]int, len(colNames))
	for i, c := range colNames {
		low := strings.ToLower(c)
		if _, exists := colIdx[low]; !exists {
			colIdx[low] = i
		}
	}
	b := tableBinding{
		schemaName: schemaName,
		tableName:  vs.Name,
		alias:      alias,
		colNames:   colNames,
		colIndex:   colIdx,
	}
	if singleWhere == nil {
		slices := make([]rowSlice, len(rows))
		for i, r := range rows {
			slices[i] = rowSlice{values: r}
		}
		return b, slices, nil
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{b},
		cteScope: cteScope,
	}
	var slices []rowSlice
	for _, r := range rows {
		rs := rowSlice{values: r}
		ec.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(ec, singleWhere)
		if err != nil {
			return tableBinding{}, nil, err
		}
		if isTruthyWhere(v) {
			slices = append(slices, rs)
		}
	}
	return b, slices, nil
}

func (e *Engine) execInsertView(ctx context.Context, vs *viewSchema, stmt *InsertStmt, params []NamedParam) (*QueryResult, error) {
	candidates := e.collectMatchingTriggers(vs.Name, TriggerInsteadOf, TriggerInsert, nil)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("sqlite: cannot modify %s because it is a view", vs.Name)
	}

	colNames, _, err := e.materializeView(ctx, vs)
	if err != nil {
		return nil, err
	}
	colIdx := make(map[string]int, len(colNames))
	for i, c := range colNames {
		colIdx[strings.ToLower(c)] = i
	}

	var targetColIdx []int
	if len(stmt.Columns) == 0 {
		targetColIdx = make([]int, len(colNames))
		for i := range colNames {
			targetColIdx[i] = i
		}
	} else {
		targetColIdx = make([]int, len(stmt.Columns))
		for i, cname := range stmt.Columns {
			ci, ok := colIdx[strings.ToLower(cname)]
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, cname)
			}
			targetColIdx[i] = ci
		}
	}

	baseEC := &evalContext{ctx: ctx, engine: e.rootCoordinator(), params: params}
	var inputRows [][]Value
	if stmt.DefaultValues {
		inputRows = [][]Value{nil}
	} else if stmt.Select != nil {
		selRes, err := e.rootCoordinator().execSelectInternal(ctx, stmt.Select, params)
		if err != nil {
			return nil, err
		}
		if len(selRes.Columns) != len(targetColIdx) {
			return nil, fmt.Errorf("%w: INSERT has %d target columns but SELECT returns %d",
				ErrSyntax, len(targetColIdx), len(selRes.Columns))
		}
		inputRows = selRes.Rows
	} else {
		inputRows = make([][]Value, len(stmt.Values))
		for ri, exprList := range stmt.Values {
			if len(exprList) != len(targetColIdx) {
				return nil, fmt.Errorf("%w: %d values for %d columns", ErrSyntax, len(exprList), len(targetColIdx))
			}
			vals := make([]Value, len(exprList))
			for ci, ex := range exprList {
				v, err := evalExpr(baseEC, ex)
				if err != nil {
					return nil, err
				}
				vals[ci] = v
			}
			inputRows[ri] = vals
		}
	}

	var affected int64
	for _, tup := range inputRows {
		newVals := make([]Value, len(colNames))
		for i := range newVals {
			newVals[i] = NullValue()
		}
		if !stmt.DefaultValues {
			for i, ci := range targetColIdx {
				newVals[ci] = tup[i]
			}
		}
		scope := &triggerRowScope{
			hasNew:  true,
			newCols: buildTriggerNamedColMap(colNames, newVals),
		}
		skipped, err := e.fireRowTriggers(ctx, vs.Name, TriggerInsteadOf, TriggerInsert, nil, scope)
		if err != nil {
			return nil, err
		}
		if !skipped {
			affected++
		}
	}

	return &QueryResult{
		LastID:   e.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execUpdateView(ctx context.Context, vs *viewSchema, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	modCols := make(map[string]bool, len(stmt.Assignments))
	for _, a := range stmt.Assignments {
		modCols[strings.ToLower(a.Column)] = true
	}
	if len(e.collectMatchingTriggers(vs.Name, TriggerInsteadOf, TriggerUpdate, nil)) == 0 {
		return nil, fmt.Errorf("sqlite: cannot modify %s because it is a view", vs.Name)
	}

	bind, slices, err := e.loadViewTableRef(ctx, vs, e.effectiveSchemaName(), stmt.Alias, stmt.Where, params, nil)
	if err != nil {
		return nil, err
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   e.rootCoordinator(),
		params:   params,
		bindings: []tableBinding{bind},
	}

	var affected int64
	for _, rs := range slices {
		ec.row = &evalRow{slices: []rowSlice{rs}}
		newVals := make([]Value, len(rs.values))
		copy(newVals, rs.values)
		for _, a := range stmt.Assignments {
			ci, ok := bind.colIndex[strings.ToLower(a.Column)]
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
			}
			val, err := evalExpr(ec, a.Expr)
			if err != nil {
				return nil, err
			}
			newVals[ci] = val
		}
		scope := &triggerRowScope{
			hasOld:  true,
			oldCols: buildTriggerNamedColMap(bind.colNames, rs.values),
			hasNew:  true,
			newCols: buildTriggerNamedColMap(bind.colNames, newVals),
		}
		skipped, err := e.fireRowTriggers(ctx, vs.Name, TriggerInsteadOf, TriggerUpdate, modCols, scope)
		if err != nil {
			return nil, err
		}
		if !skipped {
			affected++
		}
	}

	return &QueryResult{
		LastID:   e.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execDeleteView(ctx context.Context, vs *viewSchema, stmt *DeleteStmt, params []NamedParam) (*QueryResult, error) {
	if len(e.collectMatchingTriggers(vs.Name, TriggerInsteadOf, TriggerDelete, nil)) == 0 {
		return nil, fmt.Errorf("sqlite: cannot modify %s because it is a view", vs.Name)
	}

	bind, slices, err := e.loadViewTableRef(ctx, vs, e.effectiveSchemaName(), stmt.Alias, stmt.Where, params, nil)
	if err != nil {
		return nil, err
	}

	var affected int64
	for _, rs := range slices {
		scope := &triggerRowScope{
			hasOld:  true,
			oldCols: buildTriggerNamedColMap(bind.colNames, rs.values),
		}
		skipped, err := e.fireRowTriggers(ctx, vs.Name, TriggerInsteadOf, TriggerDelete, nil, scope)
		if err != nil {
			return nil, err
		}
		if !skipped {
			affected++
		}
	}

	return &QueryResult{
		LastID:   e.getLastInsertID(),
		Affected: affected,
	}, nil
}
