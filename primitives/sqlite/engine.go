package sqlite

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

type savepointFrame struct {
	name   string
	snap   pagerSnapshot
	lastID int64
}

type dsnConfig struct {
	path        string
	readOnly    bool
	foreignKeys bool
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

// Engine is RawGo's standalone, pure-Go SQLite3 storage and SQL execution engine.
type Engine struct {
	dsn         dsnConfig
	pager       *pager
	catalog     *catalog
	foreignKeys bool

	opSem        chan struct{}
	stateMu      sync.Mutex
	closed       bool
	txOwner      uint64 // 0 when no multi-call transaction is active
	explicitTx   bool
	savepoints   []savepointFrame
	lastInsertID int64
	lastChanges  int64
}

const directCallerID uint64 = 1

// OpenEngine opens or creates a SQLite3 database file at path (or ":memory:" for an in-memory database).
func OpenEngine(path string) (*Engine, error) {
	cfg := parseDSN(path)
	p, err := openPager(cfg.path, cfg.readOnly)
	if err != nil {
		return nil, err
	}
	cat, err := p.loadCatalog()
	if err != nil {
		_ = p.close()
		return nil, err
	}
	return &Engine{
		dsn:         cfg,
		pager:       p,
		catalog:     cat,
		foreignKeys: cfg.foreignKeys,
		opSem:       make(chan struct{}, 1),
	}, nil
}

// Close rolls back any uncommitted transaction and closes the underlying database file.
func (e *Engine) Close() error {
	e.stateMu.Lock()
	if e.closed {
		e.stateMu.Unlock()
		return nil
	}
	e.closed = true
	hadOwner := e.txOwner != 0
	e.stateMu.Unlock()

	if !hadOwner {
		e.opSem <- struct{}{}
	}
	if e.pager.inTx {
		e.pager.rollbackTx()
	}
	e.explicitTx = false
	e.savepoints = nil
	err := e.pager.close()

	e.stateMu.Lock()
	e.txOwner = 0
	e.stateMu.Unlock()
	<-e.opSem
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

func (e *Engine) acquireForCaller(ctx context.Context, callerID uint64) (alreadyOwned bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	e.stateMu.Lock()
	if e.closed {
		e.stateMu.Unlock()
		return false, fmt.Errorf("sqlite: database is closed")
	}
	if e.txOwner == callerID {
		e.stateMu.Unlock()
		return true, nil
	}
	e.stateMu.Unlock()

	select {
	case e.opSem <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}

	e.stateMu.Lock()
	if e.closed {
		e.stateMu.Unlock()
		<-e.opSem
		return false, fmt.Errorf("sqlite: database is closed")
	}
	e.stateMu.Unlock()

	// Refresh catalog if external process updated the database file while idle.
	if !e.pager.inTx && !e.pager.inMemory {
		oldCookie := e.pager.header.SchemaCookie
		oldCounter := e.pager.header.FileChangeCounter
		if err := e.pager.refreshFromDiskIfChanged(); err != nil {
			<-e.opSem
			return false, err
		}
		if e.pager.header.SchemaCookie != oldCookie || e.pager.header.FileChangeCounter != oldCounter {
			if err := e.reloadCatalog(); err != nil {
				<-e.opSem
				return false, err
			}
		}
	}
	return false, nil
}

func (e *Engine) finishForCaller(callerID uint64) {
	keepHeld := e.explicitTx || len(e.savepoints) > 0
	e.stateMu.Lock()
	if keepHeld {
		e.txOwner = callerID
		e.stateMu.Unlock()
		return
	}
	wasHeld := (e.txOwner == callerID || e.txOwner == 0)
	e.txOwner = 0
	e.stateMu.Unlock()
	if wasHeld {
		select {
		case <-e.opSem:
		default:
		}
	}
}

func (e *Engine) abortCallerTxIfOwned(callerID uint64) {
	e.stateMu.Lock()
	if e.txOwner != callerID {
		e.stateMu.Unlock()
		return
	}
	e.stateMu.Unlock()

	if e.pager.inTx {
		e.pager.rollbackTx()
		_ = e.reloadCatalog()
	}
	e.explicitTx = false
	e.savepoints = nil

	e.stateMu.Lock()
	e.txOwner = 0
	e.stateMu.Unlock()
	select {
	case <-e.opSem:
	default:
	}
}

func convertAnyArgs(args []any) ([]NamedParam, error) {
	params := make([]NamedParam, len(args))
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
	params, err := convertAnyArgs(args)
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
	params, err := convertAnyArgs(args)
	if err != nil {
		return nil, err
	}
	return e.execWithCaller(ctx, directCallerID, sqlText, params)
}

// Header returns a snapshot of the 100-byte SQLite3 database header.
func (e *Engine) Header() Header {
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return e.pager.currentHeader()
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.currentHeader()
}

// PageCount returns the current size of the database in pages.
func (e *Engine) PageCount() uint32 {
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return e.pager.currentPageCount()
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.currentPageCount()
}

// Schema returns all table and index entries currently stored in sqlite_schema on Page 1.
func (e *Engine) Schema() ([]SchemaObject, error) {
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
	if _, err := e.acquireForCaller(context.Background(), directCallerID); err != nil {
		return nil, err
	}
	defer e.finishForCaller(directCallerID)
	return e.pager.runIntegrityCheck()
}

func (e *Engine) execWithCaller(ctx context.Context, callerID uint64, sqlText string, params []NamedParam) (*QueryResult, error) {
	stmts, err := ParseSQL(sqlText)
	if err != nil {
		return nil, err
	}
	if len(stmts) == 0 {
		return &QueryResult{}, nil
	}

	if _, err := e.acquireForCaller(ctx, callerID); err != nil {
		return nil, err
	}
	defer e.finishForCaller(callerID)

	var lastRes *QueryResult
	for _, stmt := range stmts {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		res, err := e.execSingleStatement(ctx, stmt, params)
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
		return &QueryResult{LastID: e.lastInsertID}, nil

	case *CommitStmt:
		if !e.explicitTx && len(e.savepoints) == 0 {
			return nil, fmt.Errorf("%w: cannot commit - no transaction is active", ErrTransactionState)
		}
		if err := e.pager.commitTx(); err != nil {
			return nil, err
		}
		e.explicitTx = false
		e.savepoints = nil
		return &QueryResult{LastID: e.lastInsertID}, nil

	case *RollbackStmt:
		if s.ToSavepoint != "" {
			idx := e.findSavepoint(s.ToSavepoint)
			if idx < 0 {
				return nil, fmt.Errorf("%w: no such savepoint: %s", ErrTransactionState, s.ToSavepoint)
			}
			frame := e.savepoints[idx]
			e.pager.restore(frame.snap)
			e.lastInsertID = frame.lastID
			// Keep the target savepoint active on top of the stack; discard inner savepoints.
			e.savepoints = e.savepoints[:idx+1]
			if err := e.reloadCatalog(); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.lastInsertID}, nil
		}

		if !e.explicitTx && len(e.savepoints) == 0 {
			return nil, fmt.Errorf("%w: cannot rollback - no transaction is active", ErrTransactionState)
		}
		e.pager.rollbackTx()
		e.explicitTx = false
		e.savepoints = nil
		if err := e.reloadCatalog(); err != nil {
			return nil, err
		}
		return &QueryResult{LastID: e.lastInsertID}, nil

	case *SavepointStmt:
		if !e.pager.inTx {
			if err := e.pager.beginTx(); err != nil {
				return nil, err
			}
		}
		e.savepoints = append(e.savepoints, savepointFrame{
			name:   s.Name,
			snap:   e.pager.snapshot(),
			lastID: e.lastInsertID,
		})
		return &QueryResult{LastID: e.lastInsertID}, nil

	case *ReleaseStmt:
		idx := e.findSavepoint(s.Name)
		if idx < 0 {
			return nil, fmt.Errorf("%w: no such savepoint: %s", ErrTransactionState, s.Name)
		}
		e.savepoints = e.savepoints[:idx]
		if !e.explicitTx && len(e.savepoints) == 0 {
			if err := e.pager.commitTx(); err != nil {
				return nil, err
			}
		}
		return &QueryResult{LastID: e.lastInsertID}, nil

	case *SelectStmt:
		return e.execSelectInternal(ctx, s, params)

	case *PragmaStmt:
		// Check if this PRAGMA mutates persistent header state (e.g. PRAGMA user_version = N)
		if strings.EqualFold(s.Name, "user_version") && s.HasValue {
			return e.runMutatingOp(func() (*QueryResult, error) {
				_, _, err := e.execPragma(ctx, s, params)
				if err != nil {
					return nil, err
				}
				return &QueryResult{LastID: e.lastInsertID}, nil
			})
		}
		res, _, err := e.execPragma(ctx, s, params)
		return res, err

	case *CreateTableStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			if err := e.execCreateTable(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.lastInsertID}, nil
		})

	case *DropTableStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			if err := e.execDropTable(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.lastInsertID}, nil
		})

	case *CreateIndexStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			if err := e.execCreateIndex(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.lastInsertID}, nil
		})

	case *DropIndexStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			if err := e.execDropIndex(s); err != nil {
				return nil, err
			}
			return &QueryResult{LastID: e.lastInsertID}, nil
		})

	case *InsertStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			return e.execInsert(ctx, s, params)
		})

	case *UpdateStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			return e.execUpdate(ctx, s, params)
		})

	case *DeleteStmt:
		return e.runMutatingOp(func() (*QueryResult, error) {
			return e.execDelete(ctx, s, params)
		})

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

// runMutatingOp provides both auto-commit atomicity (when outside an explicit transaction)
// and statement-level savepoint rollback (when inside an active transaction).
func (e *Engine) runMutatingOp(fn func() (*QueryResult, error)) (*QueryResult, error) {
	if e.pager.inTx {
		stmtSnap := e.pager.snapshot()
		prevLastID := e.lastInsertID
		res, err := fn()
		if err != nil {
			e.pager.restore(stmtSnap)
			e.lastInsertID = prevLastID
			_ = e.reloadCatalog()
			return nil, err
		}
		return res, nil
	}

	if err := e.pager.beginTx(); err != nil {
		return nil, err
	}
	prevLastID := e.lastInsertID
	res, err := fn()
	if err != nil {
		e.pager.rollbackTx()
		e.lastInsertID = prevLastID
		_ = e.reloadCatalog()
		return nil, err
	}
	if err := e.pager.commitTx(); err != nil {
		e.pager.rollbackTx()
		e.lastInsertID = prevLastID
		_ = e.reloadCatalog()
		return nil, err
	}
	return res, nil
}
