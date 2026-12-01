package sqlite

import (
	"context"
	"fmt"
	"strings"
)

// MaxAttachedDatabases is the maximum number of auxiliary databases that may be attached simultaneously.
const MaxAttachedDatabases = 10

type attachedDB struct {
	seq    int
	name   string
	file   string
	engine *Engine
}

func (e *Engine) rootCoordinator() *Engine {
	if e.coord != nil {
		return e.coord
	}
	return e
}

func (e *Engine) effectiveSchemaName() string {
	if e.schemaName != "" {
		return e.schemaName
	}
	return "main"
}

func (e *Engine) mainFilePath() string {
	if e.dsn.path == ":memory:" {
		return ""
	}
	return e.dsn.path
}

func (e *Engine) hasAttachedOrTemp() bool {
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	has := root.shared.tempEngine != nil || len(root.shared.attached) > 0
	root.shared.attachMu.RUnlock()
	return has
}

func (e *Engine) ensureTempEngine() (*Engine, error) {
	root := e.rootCoordinator()
	root.shared.attachMu.Lock()
	defer root.shared.attachMu.Unlock()

	if root.shared.tempEngine == nil {
		te, err := OpenEngine(":memory:")
		if err != nil {
			return nil, err
		}
		te.coord = root
		te.schemaName = "temp"
		root.shared.tempEngine = te
	}
	te := root.shared.tempEngine
	if (root.explicitTx || len(root.savepoints) > 0) && !te.pager.inTx {
		if err := te.pager.beginTx(); err != nil {
			return nil, err
		}
	}
	return te, nil
}

// resolveDatabase resolves an explicit or empty schema name to its *Engine and canonical schema name.
func (e *Engine) resolveDatabase(schema string) (*Engine, string, error) {
	root := e.rootCoordinator()
	if schema == "" {
		if e.coord != nil {
			return e, e.effectiveSchemaName(), nil
		}
		return root, "main", nil
	}
	low := strings.ToLower(schema)
	if low == "main" {
		return root, "main", nil
	}
	if low == "temp" {
		te, err := root.ensureTempEngine()
		if err != nil {
			return nil, "", err
		}
		return te, "temp", nil
	}

	root.shared.attachMu.RLock()
	for _, att := range root.shared.attached {
		if strings.EqualFold(att.name, schema) {
			eng := att.engine
			name := att.name
			root.shared.attachMu.RUnlock()
			return eng, name, nil
		}
	}
	root.shared.attachMu.RUnlock()
	return nil, "", fmt.Errorf("sqlite: unknown database %s", schema)
}

func (c *catalog) hasRelation(name string) bool {
	low := strings.ToLower(name)
	if low == "sqlite_schema" || low == "sqlite_master" {
		return true
	}
	return c.tables[low] != nil || c.views[low] != nil || c.vtabs[low] != nil
}

func (c *catalog) hasIndex(name string) bool {
	return c.indexes[strings.ToLower(name)] != nil
}

func (c *catalog) hasTrigger(name string) bool {
	return c.triggers[strings.ToLower(name)] != nil
}

// resolveRelationEngine resolves a table, view, or virtual table across schemas.
// If schema is explicit, only that schema is searched; otherwise SQLite's standard
// search order (owning DB if inside attached trigger/view, then temp -> main -> attached...) is used.
func (e *Engine) resolveRelationEngine(schema, name string) (*Engine, string, error) {
	if schema != "" {
		return e.resolveDatabase(schema)
	}
	low := strings.ToLower(name)
	if low == "sqlite_temp_schema" || low == "sqlite_temp_master" {
		te, err := e.ensureTempEngine()
		if err != nil {
			return nil, "", err
		}
		return te, "temp", nil
	}
	if e.coord != nil && e.catalog.hasRelation(name) {
		return e, e.effectiveSchemaName(), nil
	}

	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	atts := make([]*attachedDB, len(root.shared.attached))
	copy(atts, root.shared.attached)
	root.shared.attachMu.RUnlock()

	if te != nil && te.catalog.hasRelation(name) {
		return te, "temp", nil
	}
	if root.catalog.hasRelation(name) {
		return root, "main", nil
	}
	for _, att := range atts {
		if att.engine.catalog.hasRelation(name) {
			return att.engine, att.name, nil
		}
	}
	if e.coord != nil {
		return e, e.effectiveSchemaName(), nil
	}
	return root, "main", nil
}

func (e *Engine) resolveIndexEngine(schema, idxName string) (*Engine, string, error) {
	if schema != "" {
		return e.resolveDatabase(schema)
	}
	if e.coord != nil && e.catalog.hasIndex(idxName) {
		return e, e.effectiveSchemaName(), nil
	}
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	atts := make([]*attachedDB, len(root.shared.attached))
	copy(atts, root.shared.attached)
	root.shared.attachMu.RUnlock()

	if te != nil && te.catalog.hasIndex(idxName) {
		return te, "temp", nil
	}
	if root.catalog.hasIndex(idxName) {
		return root, "main", nil
	}
	for _, att := range atts {
		if att.engine.catalog.hasIndex(idxName) {
			return att.engine, att.name, nil
		}
	}
	return root, "main", nil
}

func (e *Engine) resolveTriggerEngine(schema, trgName string) (*Engine, string, error) {
	if schema != "" {
		return e.resolveDatabase(schema)
	}
	if e.coord != nil && e.catalog.hasTrigger(trgName) {
		return e, e.effectiveSchemaName(), nil
	}
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	atts := make([]*attachedDB, len(root.shared.attached))
	copy(atts, root.shared.attached)
	root.shared.attachMu.RUnlock()

	if te != nil && te.catalog.hasTrigger(trgName) {
		return te, "temp", nil
	}
	if root.catalog.hasTrigger(trgName) {
		return root, "main", nil
	}
	for _, att := range atts {
		if att.engine.catalog.hasTrigger(trgName) {
			return att.engine, att.name, nil
		}
	}
	return root, "main", nil
}

func (e *Engine) allManagedEngines() []*Engine {
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	out := make([]*Engine, 0, 2+len(root.shared.attached))
	out = append(out, root)
	if root.shared.tempEngine != nil {
		out = append(out, root.shared.tempEngine)
	}
	for _, att := range root.shared.attached {
		out = append(out, att.engine)
	}
	root.shared.attachMu.RUnlock()
	return out
}

func (e *Engine) ensureEngineInTx(target *Engine) error {
	if !target.pager.inTx {
		return target.pager.beginTx()
	}
	return nil
}

type multiEngineSnapshot struct {
	eng  *Engine
	inTx bool
	snap pagerSnapshot
}

func (e *Engine) snapshotManagedEngines() []multiEngineSnapshot {
	engs := e.allManagedEngines()
	snaps := make([]multiEngineSnapshot, len(engs))
	for i, eng := range engs {
		ms := multiEngineSnapshot{eng: eng, inTx: eng.pager.inTx}
		if eng.pager.inTx {
			ms.snap = eng.pager.snapshot()
		}
		snaps[i] = ms
	}
	return snaps
}

func (e *Engine) restoreManagedEngines(snaps []multiEngineSnapshot) {
	for _, ms := range snaps {
		if ms.inTx {
			ms.eng.pager.restore(ms.snap)
			_ = ms.eng.reloadCatalog()
		} else if ms.eng.pager.inTx {
			ms.eng.pager.rollbackTx()
			_ = ms.eng.reloadCatalog()
		}
	}
}

type pendingWALSyncReq struct {
	wal         *walManager
	targetFrame uint32
}

func (e *Engine) commitAllManagedEngines() error {
	root := e.rootCoordinator()
	deferSync := root.pendingWALSyncs != nil
	for _, eng := range e.allManagedEngines() {
		if eng.pager.inTx {
			if err := eng.pager.commitTxWithMode(deferSync); err != nil {
				return err
			}
			if deferSync && eng.pager.pendingWALSyncTarget > 0 && eng.pager.wal != nil {
				*root.pendingWALSyncs = append(*root.pendingWALSyncs, pendingWALSyncReq{
					wal:         eng.pager.wal,
					targetFrame: eng.pager.pendingWALSyncTarget,
				})
				eng.pager.pendingWALSyncTarget = 0
			}
			eng.publishCommittedCatalog()
		}
	}
	return nil
}

func (e *Engine) rollbackAllManagedEngines() error {
	var firstErr error
	for _, eng := range e.allManagedEngines() {
		if eng.pager.inTx {
			eng.pager.rollbackTx()
			if err := eng.reloadCatalog(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (e *Engine) snapshotAuxMap() map[string]pagerSnapshot {
	root := e.rootCoordinator()
	m := make(map[string]pagerSnapshot)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil && root.shared.tempEngine.pager.inTx {
		m["temp"] = root.shared.tempEngine.pager.snapshot()
	}
	for _, att := range root.shared.attached {
		if att.engine.pager.inTx {
			m[strings.ToLower(att.name)] = att.engine.pager.snapshot()
		}
	}
	root.shared.attachMu.RUnlock()
	return m
}

func (e *Engine) restoreAuxMap(m map[string]pagerSnapshot) error {
	root := e.rootCoordinator()
	root.shared.attachMu.RLock()
	te := root.shared.tempEngine
	atts := make([]*attachedDB, len(root.shared.attached))
	copy(atts, root.shared.attached)
	root.shared.attachMu.RUnlock()

	if te != nil && te.pager.inTx {
		if snap, ok := m["temp"]; ok {
			te.pager.restore(snap)
			if err := te.reloadCatalog(); err != nil {
				return err
			}
		} else {
			te.pager.rollbackTx()
			if err := te.reloadCatalog(); err != nil {
				return err
			}
			if err := te.pager.beginTx(); err != nil {
				return err
			}
		}
	}
	for _, att := range atts {
		if !att.engine.pager.inTx {
			continue
		}
		if snap, ok := m[strings.ToLower(att.name)]; ok {
			att.engine.pager.restore(snap)
			if err := att.engine.reloadCatalog(); err != nil {
				return err
			}
		} else {
			att.engine.pager.rollbackTx()
			if err := att.engine.reloadCatalog(); err != nil {
				return err
			}
			if err := att.engine.pager.beginTx(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) closeAttachedEngines() {
	if e.coord != nil {
		return
	}
	e.shared.attachMu.Lock()
	te := e.shared.tempEngine
	e.shared.tempEngine = nil
	atts := e.shared.attached
	e.shared.attached = nil
	e.shared.attachMu.Unlock()

	if te != nil {
		_ = te.Close()
	}
	for _, att := range atts {
		if att != nil && att.engine != nil {
			_ = att.engine.Close()
		}
	}
}

func (e *Engine) execAttach(ctx context.Context, stmt *AttachStmt, params []NamedParam) (*QueryResult, error) {
	root := e.rootCoordinator()
	if root.explicitTx || len(root.savepoints) > 0 {
		return nil, fmt.Errorf("%w: cannot ATTACH database within transaction", ErrTransactionState)
	}

	alias := strings.TrimSpace(stmt.SchemaName)
	lowAlias := strings.ToLower(alias)
	if lowAlias == "main" || lowAlias == "temp" {
		return nil, fmt.Errorf("sqlite: database %s is already in use", alias)
	}

	ec := &evalContext{ctx: ctx, engine: root, params: params}
	val, err := evalExpr(ec, stmt.Expr)
	if err != nil {
		return nil, err
	}
	dsn := ""
	if !val.IsNull() {
		dsn = val.AsString()
	}
	if dsn == "" {
		dsn = ":memory:"
	}
	if root.dsn.memoryOnlyAttach && dsn != ":memory:" {
		return nil, fmt.Errorf("sqlite: disk ATTACH disabled in memory-only mode")
	}

	root.shared.attachMu.Lock()
	for _, att := range root.shared.attached {
		if strings.EqualFold(att.name, alias) {
			root.shared.attachMu.Unlock()
			return nil, fmt.Errorf("sqlite: database %s is already in use", alias)
		}
	}
	if len(root.shared.attached) >= MaxAttachedDatabases {
		root.shared.attachMu.Unlock()
		return nil, fmt.Errorf("sqlite: too many attached databases - max %d", MaxAttachedDatabases)
	}
	root.shared.attachMu.Unlock()

	attEng, err := OpenEngine(dsn)
	if err != nil {
		return nil, err
	}
	attEng.coord = root
	attEng.schemaName = alias
	attEng.setForeignKeysEnabled(root.foreignKeysEnabled())
	attEng.setRecursiveTriggersEnabled(root.recursiveTriggersEnabled())

	fileStr := attEng.mainFilePath()

	root.shared.attachMu.Lock()
	for _, att := range root.shared.attached {
		if strings.EqualFold(att.name, alias) {
			root.shared.attachMu.Unlock()
			_ = attEng.Close()
			return nil, fmt.Errorf("sqlite: database %s is already in use", alias)
		}
	}
	if len(root.shared.attached) >= MaxAttachedDatabases {
		root.shared.attachMu.Unlock()
		_ = attEng.Close()
		return nil, fmt.Errorf("sqlite: too many attached databases - max %d", MaxAttachedDatabases)
	}
	if root.shared.nextAttSeq < 2 {
		root.shared.nextAttSeq = 2
	}
	seq := root.shared.nextAttSeq
	root.shared.nextAttSeq++
	root.shared.attached = append(root.shared.attached, &attachedDB{
		seq:    seq,
		name:   alias,
		file:   fileStr,
		engine: attEng,
	})
	root.shared.attachMu.Unlock()

	return &QueryResult{LastID: root.getLastInsertID()}, nil
}

func (e *Engine) execDetach(stmt *DetachStmt) (*QueryResult, error) {
	root := e.rootCoordinator()
	alias := strings.TrimSpace(stmt.SchemaName)
	lowAlias := strings.ToLower(alias)

	if lowAlias == "main" || lowAlias == "temp" {
		return nil, fmt.Errorf("sqlite: cannot detach database %s", alias)
	}
	if root.explicitTx || len(root.savepoints) > 0 {
		return nil, fmt.Errorf("%w: cannot detach database %s within transaction", ErrTransactionState, alias)
	}

	root.shared.attachMu.Lock()
	foundIdx := -1
	var removed *attachedDB
	for i, att := range root.shared.attached {
		if strings.EqualFold(att.name, alias) {
			foundIdx = i
			removed = att
			break
		}
	}
	if foundIdx < 0 {
		root.shared.attachMu.Unlock()
		return nil, fmt.Errorf("sqlite: no such database: %s", alias)
	}
	root.shared.attached = append(root.shared.attached[:foundIdx], root.shared.attached[foundIdx+1:]...)
	root.shared.attachMu.Unlock()

	var closeErr error
	if removed != nil && removed.engine != nil {
		closeErr = removed.engine.Close()
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return &QueryResult{LastID: root.getLastInsertID()}, nil
}

func (e *Engine) execPragmaDatabaseList() *QueryResult {
	root := e.rootCoordinator()
	rows := [][]Value{
		{IntValue(0), TextValue("main"), TextValue(root.mainFilePath())},
		{IntValue(1), TextValue("temp"), TextValue("")},
	}
	root.shared.attachMu.RLock()
	for _, att := range root.shared.attached {
		rows = append(rows, []Value{
			IntValue(int64(att.seq)),
			TextValue(att.name),
			TextValue(att.file),
		})
	}
	root.shared.attachMu.RUnlock()
	return &QueryResult{
		Columns: []string{"seq", "name", "file"},
		Rows:    rows,
	}
}
