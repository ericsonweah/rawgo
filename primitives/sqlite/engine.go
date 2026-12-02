package sqlite

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// Version is the semantic version of RawGo's standalone SQLite3 engine primitive.
const Version = "v0.17.0"

type savepointFrame struct {
	name     string
	snap     pagerSnapshot
	attSnaps map[string]pagerSnapshot
	lastID   int64
}

type readTxSession struct {
	eng     *Engine
	release func()
}

type dsnConfig struct {
	path             string
	readOnly         bool
	foreignKeys      bool
	memoryOnlyAttach bool
	hexKey           string
}

func parseDSN(dsn string) dsnConfig {
	cfg := dsnConfig{path: dsn}
	if dsn == "" || dsn == ":memory:" {
		cfg.path = ":memory:"
		return cfg
	}
	raw := dsn
	isURI := strings.HasPrefix(raw, "file:")
	if isURI {
		raw = strings.TrimPrefix(raw, "file:")
	}
	if qIdx := strings.IndexByte(raw, '?'); qIdx >= 0 {
		pathPart := raw[:qIdx]
		queryPart := raw[qIdx+1:]
		if isURI {
			if unesc, err := url.PathUnescape(pathPart); err == nil {
				pathPart = unesc
			}
		}
		cfg.path = pathPart
		vals, err := url.ParseQuery(queryPart)
		if err == nil {
			if strings.EqualFold(vals.Get("mode"), "memory") {
				cfg.path = ":memory:"
			}
			if strings.EqualFold(vals.Get("mode"), "ro") {
				cfg.readOnly = true
			}
			fk := strings.ToUpper(vals.Get("_foreign_keys"))
			if fk == "" {
				fk = strings.ToUpper(vals.Get("foreign_keys"))
			}
			if fk == "1" || fk == "ON" || fk == "TRUE" {
				cfg.foreignKeys = true
			}
			mo := strings.ToUpper(vals.Get("_memory_only"))
			if mo == "1" || mo == "ON" || mo == "TRUE" {
				cfg.memoryOnlyAttach = true
			}
			hk := vals.Get("_hexkey")
			if hk == "" {
				hk = vals.Get("hexkey")
			}
			if hk != "" {
				cfg.hexKey = hk
			}
		}
	} else if isURI {
		if unesc, err := url.PathUnescape(raw); err == nil {
			cfg.path = unesc
		} else {
			cfg.path = raw
		}
	}
	if cfg.path == "" {
		cfg.path = ":memory:"
	}
	return cfg
}

type engineShared struct {
	dsn       dsnConfig
	writeSem  chan struct{} // 1-slot semaphore serializing writers, checkpoints, mode switches, and non-WAL ops
	snapMu    sync.RWMutex  // RLock to mint a concurrent WAL read snapshot; Lock only on Close or journal_mode switch
	wal       *walManager
	dbFile    *os.File
	baseStore *basePageStore
	cipher    *pageCipher

	sessionsMu         sync.Mutex
	sessions           []*Session
	activeSessionCount atomic.Int32

	catMu         sync.RWMutex
	committedCat  *catalog
	committedCook uint32

	stateMu    sync.Mutex
	closed     bool
	writeOwner uint64                    // callerID owning active write tx (0 when none)
	readTxs    map[uint64]*readTxSession // callerID -> active concurrent WAL read-only tx

	foreignKeys                atomic.Bool
	recursiveTriggers          atomic.Bool
	preferMergeJoin            atomic.Bool
	disableBloomJoin           atomic.Bool
	disableVectorizedExec      atomic.Bool
	joinOrderFixed             atomic.Bool
	lastInsertID               atomic.Int64
	lastChanges                atomic.Int64
	lastQueryTableLookups      atomic.Int64
	vectorizedBatchCounter     atomic.Int64
	lastQueryVectorizedBatches atomic.Int64
	lastBloomJoinMu            sync.Mutex
	lastBloomJoinStats         BloomJoinStats

	attachMu   sync.RWMutex
	tempEngine *Engine
	attached   []*attachedDB
	nextAttSeq int

	repl                  *walReplState
	rtreeGeomReg          *rtreeGeomRegistry
	ivm                   *ivmRegistry
	disableAdaptiveExec   atomic.Bool
	lastAdaptiveJoinMu    sync.Mutex
	lastAdaptiveJoinStats AdaptiveJoinStats
}

// Engine is RawGo's standalone, pure-Go SQLite3 storage and SQL execution engine.
type Engine struct {
	dsn             dsnConfig
	pager           *pager
	catalog         *catalog
	shared          *engineShared
	coord           *Engine
	schemaName      string
	explicitTx      bool
	savepoints      []savepointFrame
	pendingWALSyncs *[]pendingWALSyncReq
}

// WALGroupCommitStats returns WAL group-sync batching statistics when the engine is in WAL mode.
func (e *Engine) WALGroupCommitStats() WALGroupCommitStats {
	if e == nil || e.shared == nil {
		return WALGroupCommitStats{}
	}
	e.shared.snapMu.RLock()
	w := e.shared.wal
	e.shared.snapMu.RUnlock()
	if w == nil {
		return WALGroupCommitStats{}
	}
	return w.groupCommitStats()
}

const directCallerID uint64 = 1

// OpenEngine opens or creates a SQLite3 database file at path (or ":memory:" for an in-memory database).
func OpenEngine(path string) (*Engine, error) {
	cfg := parseDSN(path)
	var rawKey []byte
	if cfg.hexKey != "" {
		var err error
		rawKey, err = decodeHexKeyString(cfg.hexKey)
		if err != nil {
			return nil, err
		}
	}
	return openEngineWithConfig(cfg, rawKey)
}

func openEngineWithConfig(cfg dsnConfig, rawKey []byte) (*Engine, error) {
	p, err := openPagerWithKey(cfg.path, cfg.readOnly, rawKey)
	if err != nil {
		return nil, err
	}
	cat, err := p.loadCatalog()
	if err != nil {
		_ = p.close()
		return nil, err
	}
	sh := &engineShared{
		dsn:           cfg,
		writeSem:      make(chan struct{}, 1),
		wal:           p.wal,
		dbFile:        p.file,
		baseStore:     p.baseStore,
		cipher:        p.cipher,
		committedCat:  cat,
		committedCook: p.header.SchemaCookie,
		readTxs:       make(map[uint64]*readTxSession),
	}
	sh.foreignKeys.Store(cfg.foreignKeys)
	initEngineV0110State(sh, p, cat)
	eng := &Engine{
		dsn:     cfg,
		pager:   p,
		catalog: cat,
		shared:  sh,
	}
	initEngineV0160State(eng)
	return eng, nil
}

func (e *Engine) isClosed() bool {
	e.shared.stateMu.Lock()
	closed := e.shared.closed
	e.shared.stateMu.Unlock()
	return closed
}

func (e *Engine) getLastInsertID() int64 {
	return e.shared.lastInsertID.Load()
}

func (e *Engine) setLastInsertID(v int64) {
	e.shared.lastInsertID.Store(v)
}

func (e *Engine) getLastChanges() int64 {
	return e.shared.lastChanges.Load()
}

func (e *Engine) setLastChanges(v int64) {
	e.shared.lastChanges.Store(v)
}

func (e *Engine) foreignKeysEnabled() bool {
	return e.shared.foreignKeys.Load()
}

func (e *Engine) setForeignKeysEnabled(v bool) {
	e.shared.foreignKeys.Store(v)
}

func (e *Engine) recursiveTriggersEnabled() bool {
	return e.rootCoordinator().shared.recursiveTriggers.Load()
}

func (e *Engine) setRecursiveTriggersEnabled(v bool) {
	root := e.rootCoordinator()
	root.shared.recursiveTriggers.Store(v)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil {
		root.shared.tempEngine.shared.recursiveTriggers.Store(v)
	}
	for _, att := range root.shared.attached {
		att.engine.shared.recursiveTriggers.Store(v)
	}
	root.shared.attachMu.RUnlock()
}

func (e *Engine) preferMergeJoinEnabled() bool {
	if e == nil || e.shared == nil {
		return false
	}
	return e.rootCoordinator().shared.preferMergeJoin.Load()
}

func (e *Engine) setPreferMergeJoinEnabled(v bool) {
	root := e.rootCoordinator()
	root.shared.preferMergeJoin.Store(v)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil {
		root.shared.tempEngine.shared.preferMergeJoin.Store(v)
	}
	for _, att := range root.shared.attached {
		att.engine.shared.preferMergeJoin.Store(v)
	}
	root.shared.attachMu.RUnlock()
}

func (e *Engine) bloomJoinEnabled() bool {
	if e == nil || e.shared == nil {
		return true
	}
	return !e.rootCoordinator().shared.disableBloomJoin.Load()
}

func (e *Engine) setBloomJoinEnabled(v bool) {
	root := e.rootCoordinator()
	root.shared.disableBloomJoin.Store(!v)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil {
		root.shared.tempEngine.shared.disableBloomJoin.Store(!v)
	}
	for _, att := range root.shared.attached {
		att.engine.shared.disableBloomJoin.Store(!v)
	}
	root.shared.attachMu.RUnlock()
}

func (e *Engine) publishCommittedCatalog() {
	e.shared.catMu.Lock()
	e.shared.committedCat = e.catalog
	e.shared.committedCook = e.pager.header.SchemaCookie
	e.shared.catMu.Unlock()
}

func (e *Engine) switchJournalMode(reqMode string) (string, error) {
	e.shared.snapMu.Lock()
	defer e.shared.snapMu.Unlock()

	newMode, err := e.pager.setJournalMode(reqMode)
	e.shared.wal = e.pager.wal
	e.shared.dbFile = e.pager.file
	e.shared.baseStore = e.pager.baseStore
	e.shared.cipher = e.pager.cipher
	return newMode, err
}

// Close rolls back any uncommitted transaction and closes the underlying database file.
func (e *Engine) Close() error {
	e.shared.stateMu.Lock()
	if e.shared.closed {
		e.shared.stateMu.Unlock()
		return nil
	}
	e.shared.closed = true
	hadWriteOwner := e.shared.writeOwner != 0
	var readReleases []func()
	for id, sess := range e.shared.readTxs {
		if sess != nil && sess.release != nil {
			readReleases = append(readReleases, sess.release)
		}
		delete(e.shared.readTxs, id)
	}
	e.shared.stateMu.Unlock()

	for _, rel := range readReleases {
		rel()
	}

	if !hadWriteOwner {
		e.shared.writeSem <- struct{}{}
	}

	e.shared.snapMu.Lock()
	if e.pager.inTx {
		e.pager.rollbackTx()
	}
	e.detachAllSessionsOnClose()
	shPersistV0110OnClose(e.shared, e.pager)
	e.explicitTx = false
	e.savepoints = nil
	err := e.pager.close()
	e.shared.wal = nil
	e.shared.dbFile = nil
	e.shared.snapMu.Unlock()

	e.shared.stateMu.Lock()
	e.shared.writeOwner = 0
	e.shared.stateMu.Unlock()
	<-e.shared.writeSem
	e.closeAttachedEngines()
	return err
}

func (e *Engine) reloadCatalog() error {
	cat, err := e.pager.loadCatalog()
	if err != nil {
		return err
	}
	e.catalog = cat
	return nil
}

// tryAcquireWALReadSnapshot mints a lock-free concurrent read-only Engine pinned at maxCommittedFrame
// when the database is operating in WAL mode.
func (e *Engine) tryAcquireWALReadSnapshot() (*Engine, func(), bool, error) {
	sh := e.shared
	sh.snapMu.RLock()
	if sh.closed {
		sh.snapMu.RUnlock()
		return nil, nil, false, fmt.Errorf("sqlite: database is closed")
	}
	wal := sh.wal
	if wal == nil {
		sh.snapMu.RUnlock()
		return nil, nil, false, nil
	}
	pinID, maxF, dbPages, dbHdr := wal.acquirePin()
	snapPager := &pager{
		path:         sh.dsn.path,
		inMemory:     false,
		readOnly:     true,
		journalMode:  "wal",
		file:         sh.dbFile,
		header:       dbHdr,
		pageCount:    dbPages,
		baseStore:    sh.baseStore,
		wal:          wal,
		cipher:       sh.cipher,
		isSnapshot:   true,
		snapWALFrame: maxF,
	}
	sh.snapMu.RUnlock()

	release := func() {
		wal.releasePin(pinID)
	}

	sh.catMu.RLock()
	snapCat := sh.committedCat
	cook := sh.committedCook
	sh.catMu.RUnlock()

	if snapCat == nil || cook != dbHdr.SchemaCookie {
		loaded, err := snapPager.loadCatalog()
		if err != nil {
			release()
			return nil, nil, false, err
		}
		snapCat = loaded
	}

	readEng := &Engine{
		dsn:     e.dsn,
		pager:   snapPager,
		catalog: snapCat,
		shared:  sh,
	}
	return readEng, release, true, nil
}

func (e *Engine) beginReadOnlyTx(ctx context.Context, callerID uint64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	e.shared.stateMu.Lock()
	if e.shared.closed {
		e.shared.stateMu.Unlock()
		return fmt.Errorf("sqlite: database is closed")
	}
	if e.shared.writeOwner == callerID || e.shared.readTxs[callerID] != nil {
		e.shared.stateMu.Unlock()
		return fmt.Errorf("%w: cannot start a transaction within a transaction", ErrTransactionState)
	}
	e.shared.stateMu.Unlock()

	if !e.hasAttachedOrTemp() {
		readEng, release, ok, err := e.tryAcquireWALReadSnapshot()
		if err != nil {
			return err
		}
		if ok {
			e.shared.stateMu.Lock()
			if e.shared.closed {
				e.shared.stateMu.Unlock()
				release()
				return fmt.Errorf("sqlite: database is closed")
			}
			if e.shared.writeOwner == callerID || e.shared.readTxs[callerID] != nil {
				e.shared.stateMu.Unlock()
				release()
				return fmt.Errorf("%w: cannot start a transaction within a transaction", ErrTransactionState)
			}
			e.shared.readTxs[callerID] = &readTxSession{
				eng:     readEng,
				release: release,
			}
			e.shared.stateMu.Unlock()
			return nil
		}
	}

	_, err := e.execWithCaller(ctx, callerID, "BEGIN DEFERRED", nil)
	return err
}

func isReadOnlyStatement(stmt Statement) bool {
	switch s := stmt.(type) {
	case *SelectStmt, *ExplainStmt:
		return true
	case *PragmaStmt:
		up := strings.ToUpper(s.Name)
		if s.HasValue || s.Arg != "" {
			switch up {
			case "TABLE_INFO", "FOREIGN_KEY_CHECK", "INTEGRITY_CHECK", "QUICK_CHECK":
				return true
			default:
				return false
			}
		}
		if up == "WAL_CHECKPOINT" || up == "INCREMENTAL_VACUUM" || up == "HEXKEY" || up == "REKEY" {
			return false
		}
		return true
	default:
		return false
	}
}

func allStatementsReadOnly(stmts []Statement) bool {
	for _, st := range stmts {
		if !isReadOnlyStatement(st) {
			return false
		}
	}
	return true
}

func (e *Engine) acquireForCaller(ctx context.Context, callerID uint64) (alreadyOwned bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	e.shared.stateMu.Lock()
	if e.shared.closed {
		e.shared.stateMu.Unlock()
		return false, fmt.Errorf("sqlite: database is closed")
	}
	if e.shared.writeOwner == callerID {
		e.shared.stateMu.Unlock()
		return true, nil
	}
	e.shared.stateMu.Unlock()

	select {
	case e.shared.writeSem <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}

	e.shared.stateMu.Lock()
	if e.shared.closed {
		e.shared.stateMu.Unlock()
		<-e.shared.writeSem
		return false, fmt.Errorf("sqlite: database is closed")
	}
	e.shared.stateMu.Unlock()

	// Refresh catalog if an external process updated the database file while idle.
	if !e.pager.inTx && !e.pager.inMemory {
		oldCookie := e.pager.header.SchemaCookie
		oldCounter := e.pager.header.FileChangeCounter
		oldWAL := e.pager.wal
		if err := e.pager.refreshFromDiskIfChanged(); err != nil {
			<-e.shared.writeSem
			return false, err
		}
		if e.pager.wal != oldWAL {
			e.shared.snapMu.Lock()
			e.shared.wal = e.pager.wal
			e.shared.baseStore = e.pager.baseStore
			e.shared.dbFile = e.pager.file
			e.shared.snapMu.Unlock()
		}
		if e.pager.header.SchemaCookie != oldCookie || e.pager.header.FileChangeCounter != oldCounter {
			if err := e.reloadCatalog(); err != nil {
				<-e.shared.writeSem
				return false, err
			}
			e.publishCommittedCatalog()
		}
	}
	return false, nil
}

func (e *Engine) finishForCaller(callerID uint64) {
	keepHeld := e.explicitTx || len(e.savepoints) > 0
	e.shared.stateMu.Lock()
	if keepHeld {
		e.shared.writeOwner = callerID
		e.shared.stateMu.Unlock()
		return
	}
	wasHeld := (e.shared.writeOwner == callerID || e.shared.writeOwner == 0)
	e.shared.writeOwner = 0
	e.shared.stateMu.Unlock()
	if wasHeld {
		select {
		case <-e.shared.writeSem:
		default:
		}
	}
}

func (e *Engine) abortCallerTxIfOwned(callerID uint64) {
	e.shared.stateMu.Lock()
	if sess, ok := e.shared.readTxs[callerID]; ok {
		delete(e.shared.readTxs, callerID)
		e.shared.stateMu.Unlock()
		if sess != nil && sess.release != nil {
			sess.release()
		}
		return
	}
	if e.shared.writeOwner != callerID {
		e.shared.stateMu.Unlock()
		return
	}
	e.shared.stateMu.Unlock()

	if e.pager.inTx {
		e.pager.rollbackTx()
		_ = e.reloadCatalog()
	}
	_ = e.rollbackAllManagedEngines()
	e.explicitTx = false
	e.savepoints = nil

	e.shared.stateMu.Lock()
	e.shared.writeOwner = 0
	e.shared.stateMu.Unlock()
	select {
	case <-e.shared.writeSem:
	default:
	}
}

func convertAnyArgsInto(dst []NamedParam, args []any) ([]NamedParam, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var params []NamedParam
	if cap(dst) >= len(args) {
		params = dst[:len(args)]
	} else {
		params = make([]NamedParam, len(args))
	}
	for i, a := range args {
		if np, ok := a.(NamedParam); ok {
			if np.Ordinal == 0 {
				np.Ordinal = i + 1
			}
			params[i] = np
			continue
		}
		v, err := ValueFromAny(a)
		if err != nil {
			return nil, err
		}
		params[i] = NamedParam{Ordinal: i + 1, Val: v}
	}
	return params, nil
}

// Exec parses and executes one or more SQL statements, returning LastInsertID and RowsAffected.
func (e *Engine) Exec(ctx context.Context, sqlText string, args ...any) (ExecResult, error) {
	var paramBuf [8]NamedParam
	params, err := convertAnyArgsInto(paramBuf[:0], args)
	if err != nil {
		return ExecResult{}, err
	}
	qr, err := e.execWithCaller(ctx, directCallerID, sqlText, params)
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{
		LastInsertID: qr.LastID,
		RowsAffected: qr.Affected,
	}, nil
}

// Query parses and executes a SQL statement (SELECT, PRAGMA, or DML with RETURNING), returning a *QueryResult.
func (e *Engine) Query(ctx context.Context, sqlText string, args ...any) (*QueryResult, error) {
	var paramBuf [8]NamedParam
	params, err := convertAnyArgsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	return e.execWithCaller(ctx, directCallerID, sqlText, params)
}

// Header returns a snapshot of the 100-byte SQLite3 database header.
func (e *Engine) Header() Header {
	e.shared.stateMu.Lock()
	isWriter := e.shared.writeOwner == directCallerID
	e.shared.stateMu.Unlock()
	if !isWriter {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			hdr := readEng.pager.currentHeader()
			release()
			return hdr
		}
	}
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return e.pager.currentHeader()
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.currentHeader()
}

// PageCount returns the current size of the database in pages.
func (e *Engine) PageCount() uint32 {
	e.shared.stateMu.Lock()
	isWriter := e.shared.writeOwner == directCallerID
	e.shared.stateMu.Unlock()
	if !isWriter {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			pc := readEng.pager.currentPageCount()
			release()
			return pc
		}
	}
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return e.pager.currentPageCount()
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.currentPageCount()
}

// Schema returns all table and index entries currently stored in sqlite_schema on Page 1.
func (e *Engine) Schema() ([]SchemaObject, error) {
	e.shared.stateMu.Lock()
	isWriter := e.shared.writeOwner == directCallerID
	e.shared.stateMu.Unlock()
	if !isWriter {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			out := make([]SchemaObject, len(readEng.catalog.objects))
			copy(out, readEng.catalog.objects)
			release()
			return out, nil
		}
	}
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return nil, err
	}
	defer e.finishForCaller(directCallerID)
	out := make([]SchemaObject, len(e.catalog.objects))
	copy(out, e.catalog.objects)
	return out, nil
}

// IntegrityCheck runs a full structural B-Tree, freelist, overflow, record, constraint, and index consistency check.
// Returns []string{"ok"} when healthy.
func (e *Engine) IntegrityCheck() ([]string, error) {
	e.shared.stateMu.Lock()
	isWriter := e.shared.writeOwner == directCallerID
	e.shared.stateMu.Unlock()
	if !isWriter {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			defer release()
			return readEng.pager.runIntegrityCheck()
		}
	}
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return nil, err
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.runIntegrityCheck()
}

func (e *Engine) execWithCaller(ctx context.Context, callerID uint64, sqlText string, params []NamedParam) (*QueryResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	stmts, err := ParseSQL(sqlText)
	if err != nil {
		return nil, err
	}
	return e.execPreparedWithCaller(ctx, callerID, stmts, params)
}

func (e *Engine) execPreparedWithCaller(ctx context.Context, callerID uint64, stmts []Statement, params []NamedParam) (*QueryResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if len(stmts) == 0 {
		return &QueryResult{}, nil
	}

	e.shared.stateMu.Lock()
	if e.shared.closed {
		e.shared.stateMu.Unlock()
		return nil, fmt.Errorf("sqlite: database is closed")
	}
	ownsWriteTx := e.shared.writeOwner == callerID
	readSess := e.shared.readTxs[callerID]
	e.shared.stateMu.Unlock()

	// Active WAL read-only transaction session (BeginTx with ReadOnly: true).
	if readSess != nil {
		var lastRes *QueryResult
		for _, stmt := range stmts {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			switch s := stmt.(type) {
			case *CommitStmt:
				e.abortCallerTxIfOwned(callerID)
				lastRes = &QueryResult{LastID: e.getLastInsertID()}
			case *RollbackStmt:
				if s.ToSavepoint != "" {
					return nil, fmt.Errorf("%w: no such savepoint: %s", ErrTransactionState, s.ToSavepoint)
				}
				e.abortCallerTxIfOwned(callerID)
				lastRes = &QueryResult{LastID: e.getLastInsertID()}
			default:
				if !isReadOnlyStatement(stmt) {
					return nil, fmt.Errorf("%w: attempt to write a readonly database", ErrTransactionState)
				}
				res, err := readSess.eng.execSingleStatement(ctx, stmt, params)
				if err != nil {
					return nil, err
				}
				lastRes = res
			}
		}
		if lastRes == nil {
			lastRes = &QueryResult{}
		}
		return lastRes, nil
	}

	// Lock-free concurrent WAL snapshot path for read-only statements when caller does not own an active write tx.
	if !ownsWriteTx && !e.hasAttachedOrTemp() && allStatementsReadOnly(stmts) {
		readEng, release, ok, err := e.tryAcquireWALReadSnapshot()
		if err != nil {
			return nil, err
		}
		if ok {
			defer release()
			var lastRes *QueryResult
			for _, stmt := range stmts {
				if ctx != nil {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				res, err := readEng.execSingleStatement(ctx, stmt, params)
				if err != nil {
					return nil, err
				}
				lastRes = res
			}
			if lastRes == nil {
				lastRes = &QueryResult{}
			}
			return lastRes, nil
		}
	}

	if _, err := e.acquireForCaller(ctx, callerID); err != nil {
		return nil, err
	}

	var pendingSyncs []pendingWALSyncReq
	root := e.rootCoordinator()
	prevPending := root.pendingWALSyncs
	if prevPending == nil {
		root.pendingWALSyncs = &pendingSyncs
	}

	var lastRes *QueryResult
	var execErr error
	for _, stmt := range stmts {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				execErr = err
				break
			}
		}
		res, err := e.execSingleStatement(ctx, stmt, params)
		if err != nil {
			execErr = err
			break
		}
		lastRes = res
	}
	root.pendingWALSyncs = prevPending
	e.finishForCaller(callerID)

	for _, req := range pendingSyncs {
		if sErr := req.wal.waitForDurableSync(req.targetFrame); sErr != nil && execErr == nil {
			execErr = sErr
		}
	}
	if execErr != nil {
		return nil, execErr
	}
	if lastRes == nil {
		lastRes = &QueryResult{}
	}
	return lastRes, nil
}

func (e *Engine) execSingleStatement(ctx context.Context, stmt Statement, params []NamedParam) (*QueryResult, error) {
	switch s := stmt.(type) {
	case *BeginStmt:
		if e.explicitTx {
			return nil, fmt.Errorf("%w: cannot start a transaction within a transaction", ErrTransactionState)
		}
		if !e.pager.inTx {
			if err := e.pager.beginTx(); err != nil {
				return nil, err
			}
		}
		e.explicitTx = true
		return &QueryResult{LastID: e.getLastInsertID()}, nil

	case *CommitStmt:
		if !e.explicitTx && len(e.savepoints) == 0 {
			return nil, fmt.Errorf("%w: cannot commit - no transaction is active", ErrTransactionState)
		}
		if err := e.commitAllManagedEngines(); err != nil {
			return nil, err
		}
		e.explicitTx = false
		e.savepoints = nil
		return &QueryResult{LastID: e.getLastInsertID()}, nil

	case *RollbackStmt:
		if s.ToSavepoint != "" {
			idx := e.findSavepoint(s.ToSavepoint)
			if idx < 0 {
				return nil, fmt.Errorf("%w: no such savepoint: %s", ErrTransactionState, s.ToSavepoint)
			}
			frame := e.savepoints[idx]
			e.pager.restore(frame.snap)
			e.setLastInsertID(frame.lastID)
			if err := e.restoreAuxMap(frame.attSnaps); err != nil {
				return nil, err
			}
			// Keep the target savepoint active on top of the stack; discard inner savepoints.
			e.savepoints = e.savepoints[:idx+1]
			if err := e.reloadCatalog(); err != nil {
				return nil, err
			}
			e.resyncIVMViewsAfterRollback(ctx)
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		}

		if !e.explicitTx && len(e.savepoints) == 0 {
			return nil, fmt.Errorf("%w: cannot rollback - no transaction is active", ErrTransactionState)
		}
		err := e.rollbackAllManagedEngines()
		e.explicitTx = false
		e.savepoints = nil
		if err != nil {
			return nil, err
		}
		e.resyncIVMViewsAfterRollback(ctx)
		return &QueryResult{LastID: e.getLastInsertID()}, nil

	case *SavepointStmt:
		if !e.pager.inTx {
			if err := e.pager.beginTx(); err != nil {
				return nil, err
			}
		}
		e.savepoints = append(e.savepoints, savepointFrame{
			name:     s.Name,
			snap:     e.pager.snapshot(),
			attSnaps: e.snapshotAuxMap(),
			lastID:   e.getLastInsertID(),
		})
		return &QueryResult{LastID: e.getLastInsertID()}, nil

	case *ReleaseStmt:
		idx := e.findSavepoint(s.Name)
		if idx < 0 {
			return nil, fmt.Errorf("%w: no such savepoint: %s", ErrTransactionState, s.Name)
		}
		e.savepoints = e.savepoints[:idx]
		if !e.explicitTx && len(e.savepoints) == 0 {
			if err := e.commitAllManagedEngines(); err != nil {
				return nil, err
			}
		}
		return &QueryResult{LastID: e.getLastInsertID()}, nil

	case *AttachStmt:
		return e.execAttach(ctx, s, params)

	case *DetachStmt:
		return e.execDetach(s)

	case *AnalyzeStmt:
		return e.execAnalyzeStmt(ctx, s)

	case *VacuumStmt:
		return e.execVacuumStmt(ctx, s, params)

	case *SelectStmt:
		beforeLookups := e.sumManagedTableLookups()
		beforeVec := e.sumManagedVectorizedBatches()
		res, err := e.execSelectInternal(ctx, s, params)
		delta := e.sumManagedTableLookups() - beforeLookups
		if delta < 0 {
			delta = 0
		}
		vecDelta := e.sumManagedVectorizedBatches() - beforeVec
		if vecDelta < 0 {
			vecDelta = 0
		}
		e.rootCoordinator().shared.lastQueryTableLookups.Store(delta)
		e.rootCoordinator().shared.lastQueryVectorizedBatches.Store(vecDelta)
		if e.shared != nil {
			e.shared.lastQueryTableLookups.Store(delta)
			e.shared.lastQueryVectorizedBatches.Store(vecDelta)
		}
		return res, err

	case *ExplainStmt:
		return e.execExplain(ctx, s, params)

	case *PragmaStmt:
		if strings.EqualFold(s.Name, "database_list") {
			return e.execPragmaDatabaseList(), nil
		}
		target := e
		if s.Schema != "" {
			var err error
			target, _, err = e.resolveDatabase(s.Schema)
			if err != nil {
				return nil, err
			}
		}
		if strings.EqualFold(s.Name, "user_version") && (s.HasValue || s.Arg != "") {
			return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
				_, _, err := target.execPragma(ctx, s, params)
				if err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
		}
		if strings.EqualFold(s.Name, "auto_vacuum") && (s.HasValue || s.Arg != "") {
			return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
				_, _, err := target.execPragma(ctx, s, params)
				if err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
		}
		if strings.EqualFold(s.Name, "incremental_vacuum") {
			qr, err := e.runTargetMutatingOp(target, func() (*QueryResult, error) {
				_, _, perr := target.execPragma(ctx, s, params)
				if perr != nil {
					return nil, perr
				}
				return &QueryResult{LastID: e.getLastInsertID()}, nil
			})
			if err != nil {
				return nil, err
			}
			if !e.rootCoordinator().explicitTx && len(e.rootCoordinator().savepoints) == 0 && target.pager.wal != nil {
				_, _, _, _ = target.pager.walCheckpoint("TRUNCATE")
			}
			return qr, nil
		}
		res, _, err := target.execPragma(ctx, s, params)
		return res, err

	case *CreateTableStmt:
		sch := s.Schema
		if s.Temp && sch == "" {
			sch = "temp"
		}
		target, _, err := e.resolveDatabase(sch)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateTable(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *CreateVirtualTableStmt:
		target, _, err := e.resolveDatabase(s.Schema)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateVirtualTable(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *CreateIncrementalViewStmt:
		target, _, err := e.resolveDatabase(s.Schema)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateIncrementalViewStmt(ctx, s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *DropIncrementalViewStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Name)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execDropIncrementalViewStmt(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *CreateViewStmt:
		sch := s.Schema
		if s.Temp && sch == "" {
			sch = "temp"
		}
		target, _, err := e.resolveDatabase(sch)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateView(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *DropViewStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Name)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execDropView(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *CreateTriggerStmt:
		var (
			target *Engine
			err    error
		)
		sch := s.Schema
		if s.Temp && sch == "" {
			sch = "temp"
		}
		if sch != "" {
			target, _, err = e.resolveDatabase(sch)
		} else {
			target, _, err = e.resolveRelationEngine("", s.Table)
		}
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateTrigger(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *DropTriggerStmt:
		target, _, err := e.resolveTriggerEngine(s.Schema, s.Name)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execDropTrigger(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *AlterTableStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execAlterTable(ctx, s, params); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *DropTableStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Name)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execDropTable(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *CreateIndexStmt:
		var (
			target *Engine
			err    error
		)
		if s.Schema != "" {
			target, _, err = e.resolveDatabase(s.Schema)
		} else {
			target, _, err = e.resolveRelationEngine("", s.Table)
		}
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execCreateIndex(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *DropIndexStmt:
		target, _, err := e.resolveIndexEngine(s.Schema, s.Name)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			if err := target.execDropIndex(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.getLastInsertID()}, nil
		})

	case *InsertStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			return target.execInsert(ctx, s, params)
		})

	case *UpdateStmt:
		if s.From != nil || s.With != nil {
			return e.execUpdateFromStmt(ctx, s, params)
		}
		target, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			return target.execUpdate(ctx, s, params)
		})

	case *DeleteStmt:
		target, _, err := e.resolveRelationEngine(s.Schema, s.Table)
		if err != nil {
			return nil, err
		}
		return e.runTargetMutatingOp(target, func() (*QueryResult, error) {
			return target.execDelete(ctx, s, params)
		})

	case *MergeStmt:
		return e.execMergeStmt(ctx, s, params)

	default:
		return nil, fmt.Errorf("sqlite: unsupported statement %T", stmt)
	}
}

func (e *Engine) findSavepoint(name string) int {
	for i := len(e.savepoints) - 1; i >= 0; i-- {
		if strings.EqualFold(e.savepoints[i].name, name) {
			return i
		}
	}
	return -1
}

// runMutatingOp provides auto-commit atomicity and statement-level savepoint rollback on e.
func (e *Engine) runMutatingOp(fn func() (*QueryResult, error)) (*QueryResult, error) {
	return e.runTargetMutatingOp(e, fn)
}

// runTargetMutatingOp coordinates statement-level and multi-database transaction atomicity across main,
// temp, and attached engines, including trigger RAISE(ROLLBACK) full-transaction aborts.
func (e *Engine) runTargetMutatingOp(target *Engine, fn func() (*QueryResult, error)) (*QueryResult, error) {
	root := e.rootCoordinator()
	inExplicit := root.explicitTx || len(root.savepoints) > 0 || root.pager.inTx

	if inExplicit {
		snaps := root.snapshotManagedEngines()
		prevLastID := root.getLastInsertID()
		if err := root.ensureEngineInTx(target); err != nil {
			return nil, err
		}
		res, err := fn()
		if err != nil {
			target.discardPendingIVMDeltas()
			if isRaiseRollback(err) {
				_ = root.rollbackAllManagedEngines()
				root.explicitTx = false
				root.savepoints = nil
				root.setLastInsertID(prevLastID)
				root.resyncIVMViewsAfterRollback(context.Background())
				return nil, err
			}
			root.restoreManagedEngines(snaps)
			root.setLastInsertID(prevLastID)
			return nil, err
		}
		if err := root.flushAllManagedIVMDeltas(); err != nil {
			root.restoreManagedEngines(snaps)
			root.setLastInsertID(prevLastID)
			root.resyncIVMViewsAfterRollback(context.Background())
			return nil, err
		}
		for _, eng := range root.allManagedEngines() {
			if eng.pager.inTx {
				if err := eng.pager.spillUncommittedWAL(); err != nil {
					root.restoreManagedEngines(snaps)
					root.setLastInsertID(prevLastID)
					root.resyncIVMViewsAfterRollback(context.Background())
					return nil, err
				}
			}
		}
		return res, nil
	}

	prevLastID := root.getLastInsertID()
	if err := root.ensureEngineInTx(target); err != nil {
		return nil, err
	}
	res, err := fn()
	if err != nil {
		target.discardPendingIVMDeltas()
		_ = root.rollbackAllManagedEngines()
		root.setLastInsertID(prevLastID)
		return nil, err
	}
	if err := root.flushAllManagedIVMDeltas(); err != nil {
		_ = root.rollbackAllManagedEngines()
		root.setLastInsertID(prevLastID)
		root.resyncIVMViewsAfterRollback(context.Background())
		return nil, err
	}
	if err := root.commitAllManagedEngines(); err != nil {
		_ = root.rollbackAllManagedEngines()
		root.setLastInsertID(prevLastID)
		root.resyncIVMViewsAfterRollback(context.Background())
		return nil, err
	}
	return res, nil
}
