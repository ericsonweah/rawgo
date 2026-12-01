// Package store provides a durable, ACID-transactional storage engine with
// write-ahead logging (WAL), atomic snapshot checkpointing, schema enforcement,
// secondary unique constraints, crash recovery, and checksummed schema migrations
// using only the Go standard library.
package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrNotFound indicates a requested record or table does not exist.
	ErrNotFound = errors.New("store: record not found")
	// ErrTableExists indicates an attempt to create a table that already exists.
	ErrTableExists = errors.New("store: table already exists")
	// ErrTableNotFound indicates the target table does not exist.
	ErrTableNotFound = errors.New("store: table does not exist")
	// ErrUniqueViolation indicates a unique column constraint was violated.
	ErrUniqueViolation = errors.New("store: unique constraint violation")
	// ErrSchemaViolation indicates a required column or constraint check failed.
	ErrSchemaViolation = errors.New("store: schema constraint violation")
	// ErrReadOnlyTx indicates a write operation was attempted inside a read-only transaction.
	ErrReadOnlyTx = errors.New("store: write operation not permitted in read-only transaction")
	// ErrMigrationIncompatible indicates migration history or checksums do not match.
	ErrMigrationIncompatible = errors.New("store: incompatible migration state or checksum mismatch")
	// ErrClosed indicates the database has been closed.
	ErrClosed = errors.New("store: database is closed")
	// ErrOptimisticLock indicates an optimistic concurrency control version mismatch during Save or Update.
	ErrOptimisticLock = errors.New("store: optimistic lock version mismatch")
	// ErrStoreLocked indicates another exclusive DB handle already holds the directory lock.
	ErrStoreLocked = errors.New("store: database directory is already locked by another active writer")
	// ErrCorruptBackup indicates a backup bundle failed JSON framing or SHA-256 digest verification.
	ErrCorruptBackup = errors.New("store: backup archive failed SHA-256 integrity verification")
	// ErrMassAssignmentBlocked indicates FromMap attempted to assign a guarded, unknown, or non-fillable column.
	ErrMassAssignmentBlocked = errors.New("store: mass assignment blocked for non-fillable or guarded column")
	// ErrPartialModelWrite indicates Save was called on a model loaded via a partial Select projection.
	ErrPartialModelWrite = errors.New("store: cannot Save partially projected model loaded via Select; use ApplyPatch or Update")
	// ErrPartialProjectionWrite is an alias for ErrPartialModelWrite.
	ErrPartialProjectionWrite = ErrPartialModelWrite
)

// Record represents a row/document stored in a table. Every record has a string "id" primary key.
type Record map[string]any

// Clone returns a deep copy of Record (for primitive/string/slice/map values).
func (r Record) Clone() Record {
	if r == nil {
		return nil
	}
	out := make(Record, len(r))
	for k, v := range r {
		out[k] = cloneValue(v)
	}
	return out
}

// String returns the string representation of field k, or "".
func (r Record) String(k string) string {
	v, ok := r[k]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(tv))
		for k, val := range tv {
			m[k] = cloneValue(val)
		}
		return m
	case []any:
		s := make([]any, len(tv))
		for i, val := range tv {
			s[i] = cloneValue(val)
		}
		return s
	case []string:
		s := make([]string, len(tv))
		copy(s, tv)
		return s
	default:
		return tv
	}
}

// ColumnDef defines a column constraint within a TableSchema.
type ColumnDef struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
	Unique   bool   `json:"unique,omitempty"`
	Index    bool   `json:"index,omitempty"`
	Default  any    `json:"default,omitempty"`
}

// TableSchema describes the columns and constraints of a table.
type TableSchema struct {
	Name    string      `json:"name"`
	Columns []ColumnDef `json:"columns,omitempty"`
}

type tableData struct {
	Schema  TableSchema       `json:"schema"`
	Records map[string]Record `json:"records"`
	indexes map[string]map[string]map[string]bool
}

func (td *tableData) rebuildIndexes() {
	td.indexes = td.computeIndexesMap()
}

func (td *tableData) computeIndexesMap() map[string]map[string]map[string]bool {
	idxMap := make(map[string]map[string]map[string]bool)
	for _, col := range td.Schema.Columns {
		if col.Index || col.Unique {
			idxMap[col.Name] = make(map[string]map[string]bool)
		}
	}
	if len(idxMap) == 0 {
		return idxMap
	}
	for id, rec := range td.Records {
		for colName, valMap := range idxMap {
			val, ok := rec[colName]
			if !ok || val == nil {
				continue
			}
			strVal := fmt.Sprint(val)
			if valMap[strVal] == nil {
				valMap[strVal] = make(map[string]bool)
			}
			valMap[strVal][id] = true
		}
	}
	return idxMap
}

func (td *tableData) ensureIndexes(mutable bool) map[string]map[string]map[string]bool {
	if td.indexes != nil {
		return td.indexes
	}
	if mutable {
		td.rebuildIndexes()
		return td.indexes
	}
	return td.computeIndexesMap()
}

func (td *tableData) indexRecord(id string, rec Record) {
	if td.indexes == nil {
		td.rebuildIndexes()
		return
	}
	for colName, valMap := range td.indexes {
		val, ok := rec[colName]
		if !ok || val == nil {
			continue
		}
		strVal := fmt.Sprint(val)
		if valMap[strVal] == nil {
			valMap[strVal] = make(map[string]bool)
		}
		valMap[strVal][id] = true
	}
}

func (td *tableData) unindexRecord(id string, rec Record) {
	if td.indexes == nil || rec == nil {
		return
	}
	for colName, valMap := range td.indexes {
		val, ok := rec[colName]
		if !ok || val == nil {
			continue
		}
		strVal := fmt.Sprint(val)
		if idSet := valMap[strVal]; idSet != nil {
			delete(idSet, id)
			if len(idSet) == 0 {
				delete(valMap, strVal)
			}
		}
	}
}

func (td *tableData) clone() *tableData {
	cols := make([]ColumnDef, len(td.Schema.Columns))
	copy(cols, td.Schema.Columns)
	recs := make(map[string]Record, len(td.Records))
	for id, r := range td.Records {
		recs[id] = r.Clone()
	}
	out := &tableData{
		Schema: TableSchema{
			Name:    td.Schema.Name,
			Columns: cols,
		},
		Records: recs,
	}
	out.rebuildIndexes()
	return out
}

type snapshotState struct {
	LastTxID uint64                `json:"last_tx_id"`
	Tables   map[string]*tableData `json:"tables"`
}

type walFrame struct {
	TxID        uint64                `json:"tx_id"`
	CommittedAt time.Time             `json:"committed_at"`
	Tables      map[string]*tableData `json:"tables"`
	Checksum    string                `json:"checksum"`
}

var checksumBufPool = sync.Pool{
	New: func() any {
		return new(bytes.Buffer)
	},
}

func computeFrameChecksum(txID uint64, tables map[string]*tableData) (string, error) {
	buf := checksumBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(true)
	err := enc.Encode(struct {
		TxID   uint64                `json:"tx_id"`
		Tables map[string]*tableData `json:"tables"`
	}{TxID: txID, Tables: tables})
	if err != nil {
		checksumBufPool.Put(buf)
		return "", err
	}
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	sum := sha256.Sum256(b)
	if buf.Cap() <= 256*1024 {
		checksumBufPool.Put(buf)
	}
	var hexOut [64]byte
	hex.Encode(hexOut[:], sum[:])
	return string(hexOut[:]), nil
}

// ObserverFunc receives lifecycle and telemetry notifications from a DB instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// DB is a durable, transactional storage engine backed by a snapshot file and write-ahead log.
type DB struct {
	mu                   sync.RWMutex
	dir                  string
	closed               bool
	lastTxID             uint64
	tables               map[string]*tableData
	walFile              *os.File
	faultHook            func(stage string) error
	observerMu           sync.RWMutex
	observer             ObserverFunc
	extraObservers       map[uint64]ObserverFunc
	nextObserverID       uint64
	hasObserversFlag     atomic.Bool
	eloquentMu           sync.RWMutex
	modelObservers       map[reflect.Type][]any
	afterCommitObservers map[reflect.Type][]any
	partialModelIDs      map[string]bool
	globalScopes         map[reflect.Type]map[string]any
	globalScopeOrder     map[reflect.Type][]string
	encryptionKey        []byte
	keyRing              *StoreKeyRing
	cipherProvider       FieldCipherProvider
	modelEventHub        *ModelEventHub
	liveQueryHub         *LiveQueryHub
	outboxHub            *OutboxHub
	modelEvaluators      map[string]liveQueryEvaluatorFunc
	nodeID               string
	replicationTerm      uint64
	fencingToken         uint64
	rejectStaleFencing   bool
	readOnlyReplica      bool
	writeConcern         WriteConcern
	quorumCommitter      WALQuorumCommitFunc
	walReplicationHub    *WALReplicationHub
	peerWatermarks       map[string]uint64
	mvccRetention        int
	mvccHistory          []TxAuditEntry
	mvccFile             *os.File
	lockFile             *os.File
	queryAuthorizer      QueryAuthorizer
	rebacTupleHook       func(ctx context.Context, op string, tuple ReBACTupleRecord)
	rebacSchemaHook      func(ctx context.Context, schema ReBACSchemaRecord)

	// Binary WAL + Group Commit pipeline fields (strict lock order: walIOMu -> mu -> gcMu).
	closing            atomic.Bool
	walIOMu            sync.Mutex
	syncedTxID         uint64
	syncedTables       map[string]*tableData
	walFramesSinceCkpt int
	walBytesSinceCkpt  int64
	gcMu               sync.Mutex
	gcPending          []*walCommitTicket
	gcRunning          bool
	gcIdleCond         *sync.Cond
	gcTotalCommits     atomic.Uint64
	gcTotalBatches     atomic.Uint64
	gcTotalWALBytes    atomic.Uint64
	gcTotalCheckpoints atomic.Uint64
	gcMaxBatchSize     atomic.Uint64
}

// ModelEvents returns the realtime Eloquent ModelEventHub for subscribing to
// pattern-filtered model lifecycle events (e.g. "eloquent.users.*", "eloquent.*.updated").
func (db *DB) ModelEvents() *ModelEventHub {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	hub := db.modelEventHub
	db.eloquentMu.RUnlock()
	if hub != nil {
		return hub
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.modelEventHub == nil {
		db.modelEventHub = NewModelEventHub()
	}
	return db.modelEventHub
}

// LiveQueries returns the reactive Eloquent LiveQueryHub bound to db for subscribing to
// filtered, sorted, eager-loaded (With / WithCount) live queries that emit an initial
// snapshot plus incremental Added / Updated / Removed diffs on committed transactions.
func (db *DB) LiveQueries() *LiveQueryHub {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	hub := db.liveQueryHub
	db.eloquentMu.RUnlock()
	if hub != nil {
		return hub
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.liveQueryHub == nil {
		db.liveQueryHub = NewLiveQueryHub(db)
	}
	return db.liveQueryHub
}

// SetEncryptionKey configures the key used by Eloquent `db:"cast=encrypted"` columns
// for transparent AES-256-GCM encryption at rest. Any non-empty key is normalized to
// 32 bytes via SHA-256 if its length is not already 32 bytes.
func (db *DB) SetEncryptionKey(key []byte) {
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if len(key) == 0 {
		db.encryptionKey = nil
		db.keyRing = NewStoreKeyRing("k1", nil, CipherAES256GCM)
		return
	}
	if len(key) == 32 {
		cp := make([]byte, 32)
		copy(cp, key)
		db.encryptionKey = cp
		db.keyRing = NewStoreKeyRing("k1", cp, CipherAES256GCM)
		return
	}
	sum := sha256.Sum256(key)
	db.encryptionKey = sum[:]
	db.keyRing = NewStoreKeyRing("k1", sum[:], CipherAES256GCM)
}

func (db *DB) getEncryptionKey() []byte {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	defer db.eloquentMu.RUnlock()
	return db.encryptionKey
}

func (db *DB) refreshHasObserversLocked() {
	if db.observer != nil {
		db.hasObserversFlag.Store(true)
		return
	}
	for _, fn := range db.extraObservers {
		if fn != nil {
			db.hasObserversFlag.Store(true)
			return
		}
	}
	db.hasObserversFlag.Store(false)
}

func (db *DB) hasObservers() bool {
	return db != nil && db.hasObserversFlag.Load()
}

// SetObserver installs an optional observer hook invoked after transactions, record mutations,
// and SQL queries complete. Passing nil removes the observer.
func (db *DB) SetObserver(fn ObserverFunc) {
	db.observerMu.Lock()
	db.observer = fn
	db.refreshHasObserversLocked()
	db.observerMu.Unlock()
}

// AddObserver registers an additional observer hook without replacing any existing observer
// and returns an unsubscribe function.
func (db *DB) AddObserver(fn ObserverFunc) func() {
	if db == nil || fn == nil {
		return func() {}
	}
	db.observerMu.Lock()
	if db.extraObservers == nil {
		db.extraObservers = make(map[uint64]ObserverFunc)
	}
	db.nextObserverID++
	id := db.nextObserverID
	db.extraObservers[id] = fn
	db.hasObserversFlag.Store(true)
	db.observerMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			db.observerMu.Lock()
			delete(db.extraObservers, id)
			db.refreshHasObserversLocked()
			db.observerMu.Unlock()
		})
	}
}

func (db *DB) getObservers() []ObserverFunc {
	db.observerMu.RLock()
	defer db.observerMu.RUnlock()
	var list []ObserverFunc
	if db.observer != nil {
		list = append(list, db.observer)
	}
	for _, fn := range db.extraObservers {
		if fn != nil {
			list = append(list, fn)
		}
	}
	return list
}

func (db *DB) emitEvent(ctx context.Context, eventName string, meta map[string]any) {
	for _, obs := range db.getObservers() {
		obs(ctx, eventName, meta)
	}
}

// Open opens or initializes a durable DB rooted at dir, recovering any committed WAL frames.
func Open(dir string) (*DB, error) {
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create dir %q: %w", cleanDir, err)
	}
	db := &DB{
		dir:    cleanDir,
		tables: make(map[string]*tableData),
	}
	if err := db.recover(); err != nil {
		return nil, err
	}
	db.syncedTxID = db.lastTxID
	db.syncedTables = db.tables
	walPath := filepath.Join(cleanDir, "store.wal")
	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: open wal: %w", err)
	}
	db.walFile = wf
	mvccPath := filepath.Join(cleanDir, "mvcc.log")
	mf, err := os.OpenFile(mvccPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = wf.Close()
		return nil, fmt.Errorf("store: open mvcc log: %w", err)
	}
	db.mvccFile = mf
	return db, nil
}

// SetFaultHook installs an optional test hook invoked at stages ("pre_wal", "pre_checkpoint")
// to simulate I/O or crash faults during verification.
func (db *DB) SetFaultHook(fn func(stage string) error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.faultHook = fn
}

// Close flushes and closes the database WAL handle.
func (db *DB) Close() error {
	db.closing.Store(true)
	db.waitGroupCommitIdle()
	db.walIOMu.Lock()
	defer db.walIOMu.Unlock()
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return nil
	}
	db.closed = true
	if db.mvccFile != nil {
		_ = db.mvccFile.Sync()
		_ = db.mvccFile.Close()
		db.mvccFile = nil
	}
	if db.walFile != nil {
		_ = db.walFile.Sync()
		err := db.walFile.Close()
		db.walFile = nil
		db.releaseDirLockLocked()
		return err
	}
	db.releaseDirLockLocked()
	return nil
}

// Ping verifies that the database is open and healthy.
func (db *DB) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return ErrClosed
	}
	return nil
}

func (db *DB) recover() error {
	snapPath := filepath.Join(db.dir, "snapshot.json")
	if raw, err := os.ReadFile(snapPath); err == nil {
		var snap snapshotState
		if err := json.Unmarshal(raw, &snap); err != nil {
			return fmt.Errorf("store: corrupt snapshot.json: %w", err)
		}
		db.lastTxID = snap.LastTxID
		if snap.Tables != nil {
			db.tables = snap.Tables
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: read snapshot: %w", err)
	}

	walPath := filepath.Join(db.dir, "store.wal")
	f, err := os.Open(walPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			for _, td := range db.tables {
				if td != nil {
					td.rebuildIndexes()
				}
			}
			return db.recoverMVCCHistoryLocked()
		}
		return fmt.Errorf("store: read wal: %w", err)
	}
	defer f.Close()

	replayed, err := db.recoverWALStream(f)
	if err != nil {
		return err
	}
	if replayed {
		for _, td := range db.tables {
			if td != nil {
				td.rebuildIndexes()
			}
		}
		if err := db.writeCheckpointLocked(); err != nil {
			return err
		}
		return db.recoverMVCCHistoryLocked()
	}
	for _, td := range db.tables {
		if td != nil {
			td.rebuildIndexes()
		}
	}
	return db.recoverMVCCHistoryLocked()
}

// Compact forces an atomic snapshot checkpoint (`snapshot.json`) and truncates the write-ahead log (`store.wal`).
func (db *DB) Compact(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db.waitGroupCommitIdle()
	db.walIOMu.Lock()
	defer db.walIOMu.Unlock()
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed {
		return ErrClosed
	}
	return db.writeCheckpointLocked()
}

func (db *DB) currentReadableTablesLocked() map[string]*tableData {
	if db.syncedTables != nil {
		return db.syncedTables
	}
	return db.tables
}

func (db *DB) writeCheckpointLocked() error {
	snapTables := db.currentReadableTablesLocked()
	snapLastTx := db.syncedTxID
	if snapLastTx == 0 {
		snapLastTx = db.lastTxID
	}
	snap := snapshotState{
		LastTxID: snapLastTx,
		Tables:   snapTables,
	}
	encoded, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(db.dir, "snapshot.json.tmp")
	finalPath := filepath.Join(db.dir, "snapshot.json")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	if db.walFile != nil {
		_ = db.walFile.Truncate(0)
		_, _ = db.walFile.Seek(0, 0)
	}
	db.walFramesSinceCkpt = 0
	db.walBytesSinceCkpt = 0
	db.gcTotalCheckpoints.Add(1)
	return nil
}

// Tx represents an isolated read-only or read-write database transaction.
type Tx struct {
	ctx           context.Context
	db            *DB
	readOnly      bool
	tables        map[string]*tableData
	owned         map[string]bool
	dirty         map[string]bool
	afterCommit   []func(ctx context.Context)
	afterRollback []func(ctx context.Context)
}

func (tx *Tx) writableTable(table string) (*tableData, bool) {
	td, ok := tx.tables[table]
	if !ok || td == nil {
		return nil, false
	}
	if tx.owned == nil {
		tx.owned = make(map[string]bool, 4)
	}
	if !tx.owned[table] {
		td = td.clone()
		tx.tables[table] = td
		tx.owned[table] = true
	}
	return td, true
}

// AfterCommit registers a hook that executes only after this transaction is durably committed.
// If the transaction is read-only or rolls back, fn is never called.
func (tx *Tx) AfterCommit(fn func(ctx context.Context)) {
	if fn != nil && !tx.readOnly {
		tx.afterCommit = append(tx.afterCommit, fn)
	}
}

// AfterRollback registers a hook that executes only if this transaction fails or rolls back.
func (tx *Tx) AfterRollback(fn func(ctx context.Context)) {
	if fn != nil && !tx.readOnly {
		tx.afterRollback = append(tx.afterRollback, fn)
	}
}

type txContextKey struct{}

// WithTxContext returns a child context carrying active transaction tx so nested
// Model[T](db), WithTx, and WithReadTx calls reuse tx without deadlocking on db.mu.
func WithTxContext(ctx context.Context, tx *Tx) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx == nil {
		return ctx
	}
	return context.WithValue(ctx, txContextKey{}, tx)
}

// TxFromContext extracts the active *Tx bound to ctx by WithTx or WithTxContext, or nil if none is active.
func TxFromContext(ctx context.Context) *Tx {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(txContextKey{}).(*Tx)
	return tx
}

func runWithBoundTxContext(tx *Tx, callCtx context.Context, fn func(tx *Tx) error) error {
	prevCtx := tx.ctx
	merged := callCtx
	if merged == nil {
		merged = prevCtx
	}
	if merged == nil {
		merged = context.Background()
	}
	if prevCtx != nil {
		if CurrentTenantID(merged) == "" && CurrentTenantID(prevCtx) != "" {
			merged = WithTenant(merged, CurrentTenantID(prevCtx))
		}
		if !IsRLSBypassed(merged) && IsRLSBypassed(prevCtx) {
			merged = WithRLSBypass(merged)
		}
		if CurrentSubjectID(merged) == "" && CurrentSubjectID(prevCtx) != "" {
			merged = WithSubject(merged, CurrentSubjectID(prevCtx))
		}
	}
	tx.ctx = WithTxContext(merged, tx)
	err := fn(tx)
	tx.ctx = prevCtx
	return err
}

// WithReadTx executes fn within an isolated read-only snapshot transaction.
// If ctx already carries an active transaction belonging to db, WithReadTx reuses it directly without re-locking db.mu.
func (db *DB) WithReadTx(ctx context.Context, fn func(tx *Tx) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if activeTx := TxFromContext(ctx); activeTx != nil && activeTx.db == db {
		return runWithBoundTxContext(activeTx, ctx, fn)
	}
	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return ErrClosed
	}
	readTables := db.currentReadableTablesLocked()
	db.mu.RUnlock()
	tx := &Tx{
		db:       db,
		readOnly: true,
		tables:   readTables,
	}
	tx.ctx = WithTxContext(ctx, tx)
	return fn(tx)
}

// WithTx executes fn within an atomic read-write ACID transaction.
// If ctx already carries an active read-write transaction belonging to db, WithTx reuses it directly
// so nested writes inside hooks and observers participate atomically in the outer transaction without deadlocking.
// If fn returns an error or ctx is cancelled, all changes are discarded and AfterRollback hooks run.
// When committed, AfterCommit hooks run after the WAL frame is durably synced and the write lock is released.
func (db *DB) WithTx(ctx context.Context, fn func(tx *Tx) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if activeTx := TxFromContext(ctx); activeTx != nil && activeTx.db == db {
		if activeTx.readOnly {
			return ErrReadOnlyTx
		}
		return runWithBoundTxContext(activeTx, ctx, fn)
	}
	if db.closing.Load() {
		return ErrClosed
	}
	start := time.Now()
	var commitHooks []func(context.Context)
	var rollbackHooks []func(context.Context)
	var committedTxID uint64
	var dirtyNames []string
	var repFrame *WALReplicationFrame
	var pendingTicket *walCommitTicket

	txErr := func() error {
		db.mu.Lock()
		defer db.mu.Unlock()
		if db.closed || db.closing.Load() {
			return ErrClosed
		}
		if db.readOnlyReplica {
			return ErrReadOnlyReplica
		}

		// Copy-On-Write table map: individual tables are cloned lazily only on first write.
		staged := make(map[string]*tableData, len(db.tables))
		for k, v := range db.tables {
			staged[k] = v
		}
		tx := &Tx{
			db:       db,
			readOnly: false,
			tables:   staged,
			owned:    make(map[string]bool, 4),
			dirty:    make(map[string]bool, 4),
		}
		tx.ctx = WithTxContext(ctx, tx)

		if err := fn(tx); err != nil {
			rollbackHooks = tx.afterRollback
			return err
		}
		if err := ctx.Err(); err != nil {
			rollbackHooks = tx.afterRollback
			return err
		}
		if len(tx.dirty) == 0 {
			commitHooks = tx.afterCommit
			return nil
		}
		if db.readOnlyReplica {
			rollbackHooks = tx.afterRollback
			return ErrReadOnlyReplica
		}

		if db.faultHook != nil {
			if err := db.faultHook("pre_wal"); err != nil {
				rollbackHooks = tx.afterRollback
				return err
			}
		}

		nextTxID := db.lastTxID + 1
		committedAt := time.Now().UTC()
		changedTables := make(map[string]*tableData, len(tx.dirty))
		for tName := range tx.dirty {
			changedTables[tName] = tx.tables[tName]
			dirtyNames = append(dirtyNames, tName)
		}
		sort.Strings(dirtyNames)

		concern := db.writeConcern
		quorumFn := db.quorumCommitter
		hasQuorum := (concern == WriteConcernMajority || concern == WriteConcernAll) && quorumFn != nil
		var candidateRepFrame *WALReplicationFrame
		if db.walReplicationHub != nil || hasQuorum || db.nodeID != "" {
			checksum, err := computeFrameChecksum(nextTxID, changedTables)
			if err != nil {
				rollbackHooks = tx.afterRollback
				return err
			}
			frame := walFrame{
				TxID:        nextTxID,
				CommittedAt: committedAt,
				Tables:      changedTables,
				Checksum:    checksum,
			}
			candidateRepFrame = db.buildWALReplicationFrameLocked(frame)
		}

		// Fast pipelined path: binary WAL + group commit (unless faultHook or synchronous quorum callback is active).
		if db.faultHook == nil && !hasQuorum {
			walBuf, err := encodeBinaryWALFrame(nextTxID, committedAt, changedTables)
			if err != nil {
				rollbackHooks = tx.afterRollback
				return err
			}
			mvccBuf := db.recordMVCCCommitToBufLocked(nextTxID, committedAt, db.tables, tx.tables, dirtyNames)
			db.lastTxID = nextTxID
			db.tables = tx.tables
			committedTxID = nextTxID
			commitHooks = tx.afterCommit
			repFrame = candidateRepFrame

			tkt := &walCommitTicket{
				txID:       nextTxID,
				walBuf:     walBuf,
				mvccBuf:    mvccBuf,
				staged:     tx.tables,
				repFrame:   candidateRepFrame,
				dirtyNames: dirtyNames,
				done:       make(chan error, 1),
			}
			db.gcMu.Lock()
			db.gcPending = append(db.gcPending, tkt)
			db.gcMu.Unlock()
			pendingTicket = tkt
			return nil
		}

		// Synchronous path for fault injection tests and external quorum consensus callbacks.
		if hasQuorum {
			db.mu.Unlock()
			qErr := quorumFn(ctx, *candidateRepFrame, concern)
			db.mu.Lock()
			if qErr != nil {
				rollbackHooks = tx.afterRollback
				return qErr
			}
			if db.closed {
				rollbackHooks = tx.afterRollback
				return ErrClosed
			}
			if db.readOnlyReplica {
				rollbackHooks = tx.afterRollback
				return ErrReadOnlyReplica
			}
		}

		walBuf, err := encodeBinaryWALFrame(nextTxID, committedAt, changedTables)
		if err != nil {
			rollbackHooks = tx.afterRollback
			return err
		}
		if db.walFile != nil {
			_, wErr := db.walFile.Write(*walBuf)
			putWALBuf(walBuf)
			if wErr != nil {
				rollbackHooks = tx.afterRollback
				return fmt.Errorf("store: write wal: %w", wErr)
			}
			if sErr := db.walFile.Sync(); sErr != nil {
				rollbackHooks = tx.afterRollback
				return fmt.Errorf("store: sync wal: %w", sErr)
			}
		} else {
			putWALBuf(walBuf)
		}

		db.recordMVCCCommitLocked(nextTxID, committedAt, db.tables, tx.tables, dirtyNames)
		db.lastTxID = nextTxID
		db.tables = tx.tables
		db.syncedTxID = nextTxID
		db.syncedTables = tx.tables
		committedTxID = nextTxID
		commitHooks = tx.afterCommit
		repFrame = candidateRepFrame
		db.gcTotalCommits.Add(1)
		db.gcTotalBatches.Add(1)

		if db.faultHook != nil {
			if err := db.faultHook("pre_checkpoint"); err != nil {
				// WAL frame is already durably synced on disk; checkpoint failure is recoverable on restart
				return nil
			}
		}
		return db.writeCheckpointLocked()
	}()

	if txErr == nil && pendingTicket != nil {
		if gErr := db.commitOrWaitGroupCommit(pendingTicket); gErr != nil {
			txErr = gErr
		}
	}

	durMS := float64(time.Since(start).Microseconds()) / 1000.0
	if txErr != nil {
		for _, rh := range rollbackHooks {
			rh(ctx)
		}
		db.emitEvent(ctx, "store.tx.rolled_back", map[string]any{
			"error":       txErr.Error(),
			"duration_ms": durMS,
		})
		return txErr
	}

	for _, ch := range commitHooks {
		ch(ctx)
	}
	if repFrame != nil {
		db.WALReplication().publishLocalOwned(ctx, *repFrame)
	}
	if committedTxID > 0 {
		db.emitEvent(ctx, "store.tx.committed", map[string]any{
			"tx_id":        committedTxID,
			"dirty_tables": dirtyNames,
			"duration_ms":  durMS,
		})
	}
	return nil
}

// CreateTable creates a new table with schema if it does not already exist.
func (tx *Tx) CreateTable(schema TableSchema) error {
	if tx.readOnly {
		return ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return err
	}
	name := strings.TrimSpace(schema.Name)
	if name == "" {
		return ErrSchemaViolation
	}
	if _, exists := tx.tables[name]; exists {
		return ErrTableExists
	}
	schema.Name = name
	td := &tableData{
		Schema:  schema,
		Records: make(map[string]Record),
	}
	td.rebuildIndexes()
	tx.tables[name] = td
	if tx.owned == nil {
		tx.owned = make(map[string]bool, 4)
	}
	tx.owned[name] = true
	tx.dirty[name] = true
	return nil
}

// CreateTableIfNotExists creates a table if it does not already exist.
func (tx *Tx) CreateTableIfNotExists(schema TableSchema) error {
	err := tx.CreateTable(schema)
	if errors.Is(err, ErrTableExists) {
		return nil
	}
	return err
}

// DropTable removes table and all its records from the database.
func (tx *Tx) DropTable(table string) error {
	if tx.readOnly {
		return ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return err
	}
	if _, exists := tx.tables[table]; !exists {
		return ErrTableNotFound
	}
	delete(tx.tables, table)
	tx.dirty[table] = true
	return nil
}

// HasTable reports whether table exists.
func (tx *Tx) HasTable(table string) bool {
	_, ok := tx.tables[table]
	return ok
}

// AlterTableAddColumn adds a column definition to an existing table and populates
// Default on existing rows that lack the column.
func (tx *Tx) AlterTableAddColumn(table string, col ColumnDef) error {
	if tx.readOnly {
		return ErrReadOnlyTx
	}
	td, ok := tx.writableTable(table)
	if !ok {
		return ErrTableNotFound
	}
	for _, existing := range td.Schema.Columns {
		if existing.Name == col.Name {
			return fmt.Errorf("%w: column %q already exists on %q", ErrSchemaViolation, col.Name, table)
		}
	}
	if col.Required && col.Default == nil && len(td.Records) > 0 {
		return fmt.Errorf("%w: cannot add required column %q without default to non-empty table %q", ErrSchemaViolation, col.Name, table)
	}
	td.Schema.Columns = append(td.Schema.Columns, col)
	if col.Default != nil {
		for _, rec := range td.Records {
			if _, has := rec[col.Name]; !has {
				rec[col.Name] = cloneValue(col.Default)
			}
		}
	}
	td.rebuildIndexes()
	tx.dirty[table] = true
	return nil
}

func (tx *Tx) validateAndApplySchema(td *tableData, id string, rec Record) error {
	for _, col := range td.Schema.Columns {
		val, exists := rec[col.Name]
		if (!exists || val == nil || val == "") && col.Default != nil {
			val = cloneValue(col.Default)
			rec[col.Name] = val
			exists = true
		}
		if col.Required {
			if !exists || val == nil || strings.TrimSpace(fmt.Sprint(val)) == "" {
				return fmt.Errorf("%w: table %s column %s is required", ErrSchemaViolation, td.Schema.Name, col.Name)
			}
		}
		if col.Unique && exists && val != nil && fmt.Sprint(val) != "" {
			strVal := fmt.Sprint(val)
			if td.indexes != nil {
				if colIdx, hasIdx := td.indexes[col.Name]; hasIdx {
					for otherID := range colIdx[strVal] {
						if otherID != id {
							return fmt.Errorf("%w: table %s column %s duplicate value %q", ErrUniqueViolation, td.Schema.Name, col.Name, strVal)
						}
					}
					continue
				}
			}
			for otherID, otherRec := range td.Records {
				if otherID == id {
					continue
				}
				if fmt.Sprint(otherRec[col.Name]) == strVal {
					return fmt.Errorf("%w: table %s column %s duplicate value %q", ErrUniqueViolation, td.Schema.Name, col.Name, strVal)
				}
			}
		}
	}
	return nil
}

// Insert inserts a new record into table. The record must have a non-empty "id" field.
func (tx *Tx) Insert(table string, rec Record) (Record, error) {
	if tx.readOnly {
		return nil, ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.writableTable(table)
	if !ok {
		return nil, ErrTableNotFound
	}
	cp := rec.Clone()
	id := strings.TrimSpace(cp.String("id"))
	if id == "" {
		return nil, fmt.Errorf("%w: record 'id' is required", ErrSchemaViolation)
	}
	cp["id"] = id
	if _, exists := td.Records[id]; exists {
		return nil, fmt.Errorf("%w: primary key id %q already exists in %s", ErrUniqueViolation, id, table)
	}
	if err := tx.validateAndApplySchema(td, id, cp); err != nil {
		return nil, err
	}
	td.Records[id] = cp
	td.indexRecord(id, cp)
	tx.dirty[table] = true
	cloned := cp.Clone()
	if tx.db != nil {
		tx.AfterCommit(func(commitCtx context.Context) {
			tx.db.emitEvent(commitCtx, "store.record.inserted", map[string]any{
				"table":  table,
				"id":     id,
				"record": cloned,
			})
		})
	}
	return cloned, nil
}

// Upsert inserts or replaces a record in table.
func (tx *Tx) Upsert(table string, rec Record) (Record, error) {
	if tx.readOnly {
		return nil, ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.writableTable(table)
	if !ok {
		return nil, ErrTableNotFound
	}
	cp := rec.Clone()
	id := strings.TrimSpace(cp.String("id"))
	if id == "" {
		return nil, fmt.Errorf("%w: record 'id' is required", ErrSchemaViolation)
	}
	cp["id"] = id
	if err := tx.validateAndApplySchema(td, id, cp); err != nil {
		return nil, err
	}
	evName := "store.record.inserted"
	if old, existed := td.Records[id]; existed {
		td.unindexRecord(id, old)
		evName = "store.record.updated"
	}
	td.Records[id] = cp
	td.indexRecord(id, cp)
	tx.dirty[table] = true
	cloned := cp.Clone()
	if tx.db != nil {
		tx.AfterCommit(func(commitCtx context.Context) {
			tx.db.emitEvent(commitCtx, evName, map[string]any{
				"table":  table,
				"id":     id,
				"record": cloned,
			})
		})
	}
	return cloned, nil
}

// Update merges patch into the existing record with id in table.
func (tx *Tx) Update(table, id string, patch map[string]any) (Record, error) {
	if tx.readOnly {
		return nil, ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.writableTable(table)
	if !ok {
		return nil, ErrTableNotFound
	}
	existing, ok := td.Records[id]
	if !ok {
		return nil, ErrNotFound
	}
	merged := existing.Clone()
	for k, v := range patch {
		if k == "id" {
			continue
		}
		merged[k] = cloneValue(v)
	}
	if err := tx.validateAndApplySchema(td, id, merged); err != nil {
		return nil, err
	}
	td.unindexRecord(id, existing)
	td.Records[id] = merged
	td.indexRecord(id, merged)
	tx.dirty[table] = true
	cloned := merged.Clone()
	if tx.db != nil {
		tx.AfterCommit(func(commitCtx context.Context) {
			tx.db.emitEvent(commitCtx, "store.record.updated", map[string]any{
				"table":  table,
				"id":     id,
				"record": cloned,
			})
		})
	}
	return cloned, nil
}

// Delete removes the record with id from table.
func (tx *Tx) Delete(table, id string) error {
	if tx.readOnly {
		return ErrReadOnlyTx
	}
	if err := tx.ctx.Err(); err != nil {
		return err
	}
	td, ok := tx.writableTable(table)
	if !ok {
		return ErrTableNotFound
	}
	old, exists := td.Records[id]
	if !exists {
		return ErrNotFound
	}
	td.unindexRecord(id, old)
	delete(td.Records, id)
	tx.dirty[table] = true
	if tx.db != nil {
		tx.AfterCommit(func(commitCtx context.Context) {
			tx.db.emitEvent(commitCtx, "store.record.deleted", map[string]any{
				"table": table,
				"id":    id,
			})
		})
	}
	return nil
}

// Get retrieves a single record by id from table.
func (tx *Tx) Get(table, id string) (Record, error) {
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.tables[table]
	if !ok {
		return nil, ErrTableNotFound
	}
	rec, ok := td.Records[id]
	if !ok {
		return nil, ErrNotFound
	}
	return rec.Clone(), nil
}

// FindByIndex performs an O(1) secondary-index lookup on a column declared with Index: true or Unique: true,
// returning matching records sorted deterministically by "id" ascending.
func (tx *Tx) FindByIndex(table, column, value string) ([]Record, error) {
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.tables[table]
	if !ok {
		return nil, ErrTableNotFound
	}
	indexes := td.ensureIndexes(!tx.readOnly)
	colIdx, isIndexed := indexes[column]
	if !isIndexed {
		return nil, fmt.Errorf("%w: column %q on table %q is not indexed", ErrSchemaViolation, column, table)
	}
	idSet := colIdx[value]
	if len(idSet) == 0 {
		return nil, nil
	}
	out := make([]Record, 0, len(idSet))
	for id := range idSet {
		if rec, exists := td.Records[id]; exists {
			out = append(out, rec.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].String("id") < out[j].String("id")
	})
	return out, nil
}

// Find returns all records in table matching filter, ordered by less (or by id ascending if nil),
// capped at limit (if limit > 0).
func (tx *Tx) Find(table string, filter func(Record) bool, less func(a, b Record) bool, limit int) ([]Record, error) {
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := tx.tables[table]
	if !ok {
		return nil, ErrTableNotFound
	}
	out := make([]Record, 0, len(td.Records))
	for _, rec := range td.Records {
		if filter == nil || filter(rec) {
			out = append(out, rec.Clone())
		}
	}
	if less != nil {
		sort.Slice(out, func(i, j int) bool {
			return less(out[i], out[j])
		})
	} else {
		sort.Slice(out, func(i, j int) bool {
			return out[i].String("id") < out[j].String("id")
		})
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Count returns the number of records in table matching filter.
func (tx *Tx) Count(table string, filter func(Record) bool) (int, error) {
	if err := tx.ctx.Err(); err != nil {
		return 0, err
	}
	td, ok := tx.tables[table]
	if !ok {
		return 0, ErrTableNotFound
	}
	count := 0
	for _, rec := range td.Records {
		if filter == nil || filter(rec) {
			count++
		}
	}
	return count, nil
}

// PageResult holds a paginated slice of records and pagination metadata.
type PageResult struct {
	Items      []Record `json:"items"`
	Total      int      `json:"total"`
	Page       int      `json:"page"`
	PerPage    int      `json:"per_page"`
	TotalPages int      `json:"total_pages"`
	HasNext    bool     `json:"has_next"`
	HasPrev    bool     `json:"has_prev"`
}

type eqFilter struct {
	column   string
	value    string
	blindCol string
	plainVal string
}

// QueryBuilder provides a fluent, copy-on-write, index-aware query and pagination builder over a table within a Tx.
type QueryBuilder struct {
	tx            *Tx
	table         string
	eqFilters     []eqFilter
	predicates    []func(Record) bool
	orderCol      string
	orderDesc     bool
	limit         int
	offset        int
	selectCols    []string
	mutateInPlace bool
}

// Query starts a fluent QueryBuilder on table within tx.
func (tx *Tx) Query(table string) *QueryBuilder {
	return &QueryBuilder{
		tx:    tx,
		table: table,
	}
}

// Clone returns an isolated shallow copy of qb with independent filter and projection slices.
func (qb *QueryBuilder) Clone() *QueryBuilder {
	if qb == nil {
		return nil
	}
	cp := *qb
	cp.mutateInPlace = false
	if len(qb.eqFilters) > 0 {
		cp.eqFilters = append([]eqFilter(nil), qb.eqFilters...)
	} else {
		cp.eqFilters = nil
	}
	if len(qb.predicates) > 0 {
		cp.predicates = append([]func(Record) bool(nil), qb.predicates...)
	} else {
		cp.predicates = nil
	}
	if len(qb.selectCols) > 0 {
		cp.selectCols = append([]string(nil), qb.selectCols...)
	} else {
		cp.selectCols = nil
	}
	return &cp
}

func (qb *QueryBuilder) cow() *QueryBuilder {
	if qb == nil {
		return nil
	}
	if qb.mutateInPlace {
		return qb
	}
	return qb.Clone()
}

// WhereEq filters records where column equals value. If column is indexed (Index: true or Unique: true),
// the first indexed WhereEq filter uses the O(1) secondary index automatically.
func (qb *QueryBuilder) WhereEq(column, value string) *QueryBuilder {
	next := qb.cow()
	next.eqFilters = append(next.eqFilters, eqFilter{column: column, value: value})
	return next
}

// Where appends a custom predicate filter.
func (qb *QueryBuilder) Where(fn func(Record) bool) *QueryBuilder {
	next := qb.cow()
	if fn != nil {
		next.predicates = append(next.predicates, fn)
	}
	return next
}

// OrderBy specifies the sort column and direction (with deterministic "id" tie-breaking).
func (qb *QueryBuilder) OrderBy(column string, desc bool) *QueryBuilder {
	next := qb.cow()
	next.orderCol = column
	next.orderDesc = desc
	return next
}

// Limit caps the maximum number of records returned by All().
func (qb *QueryBuilder) Limit(n int) *QueryBuilder {
	next := qb.cow()
	next.limit = n
	return next
}

// Offset skips the first n matching records returned by All().
func (qb *QueryBuilder) Offset(n int) *QueryBuilder {
	next := qb.cow()
	next.offset = n
	return next
}

// Select restricts returned records to the specified columns (always retaining primary key "id").
func (qb *QueryBuilder) Select(columns ...string) *QueryBuilder {
	next := qb.cow()
	var cols []string
	for _, raw := range columns {
		for _, part := range strings.Split(raw, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				cols = append(cols, clean)
			}
		}
	}
	next.selectCols = cols
	return next
}

func projectRecordColumns(rec Record, cols []string, pkCol string) Record {
	if rec == nil || len(cols) == 0 {
		return rec.Clone()
	}
	for _, c := range cols {
		if c == "*" {
			return rec.Clone()
		}
	}
	if pkCol == "" {
		pkCol = "id"
	}
	out := make(Record, len(cols)+1)
	if idVal, ok := rec[pkCol]; ok {
		out[pkCol] = cloneValue(idVal)
	}
	for _, c := range cols {
		if val, ok := rec[c]; ok {
			out[c] = cloneValue(val)
		}
	}
	return out
}

func (qb *QueryBuilder) evaluateRawMatching(sortResult bool) ([]Record, error) {
	if err := qb.tx.ctx.Err(); err != nil {
		return nil, err
	}
	td, ok := qb.tx.tables[qb.table]
	if !ok {
		return nil, ErrTableNotFound
	}
	indexes := td.ensureIndexes(!qb.tx.readOnly)

	bestIndexIdx := -1
	var bestIDSet map[string]bool
	hasPKFilter := false
	var pkValue string
	pkFilterIdx := -1

	for i, eq := range qb.eqFilters {
		if eq.column == "id" {
			hasPKFilter = true
			pkValue = eq.value
			pkFilterIdx = i
			break
		}
		if colIdx, isIndexed := indexes[eq.column]; isIndexed {
			idSet := colIdx[eq.value]
			if len(idSet) == 0 {
				return nil, nil
			}
			if bestIndexIdx == -1 || len(idSet) < len(bestIDSet) {
				bestIndexIdx = i
				bestIDSet = idSet
			}
		}
	}

	matchesRemaining := func(id string, rec Record, skipIdx int) bool {
		for i, eq := range qb.eqFilters {
			if i == skipIdx {
				continue
			}
			if eq.column == "id" {
				if id != eq.value {
					return false
				}
				continue
			}
			if colIdx, isIndexed := td.indexes[eq.column]; isIndexed {
				if !colIdx[eq.value][id] {
					return false
				}
				continue
			}
			if rec.String(eq.column) != eq.value {
				return false
			}
		}
		for _, pred := range qb.predicates {
			if !pred(rec) {
				return false
			}
		}
		return true
	}

	var out []Record
	if hasPKFilter {
		if rec, exists := td.Records[pkValue]; exists && matchesRemaining(pkValue, rec, pkFilterIdx) {
			out = []Record{rec}
		}
		return out, nil
	}
	if bestIndexIdx != -1 {
		out = make([]Record, 0, len(bestIDSet))
		for id := range bestIDSet {
			if rec, exists := td.Records[id]; exists && matchesRemaining(id, rec, bestIndexIdx) {
				out = append(out, rec)
			}
		}
	} else {
		out = make([]Record, 0, len(td.Records))
		for id, rec := range td.Records {
			if matchesRemaining(id, rec, -1) {
				out = append(out, rec)
			}
		}
	}

	if sortResult && len(out) > 1 {
		orderCol := qb.orderCol
		if orderCol == "" {
			orderCol = "id"
		}
		desc := qb.orderDesc
		sort.Slice(out, func(i, j int) bool {
			vi := out[i].String(orderCol)
			vj := out[j].String(orderCol)
			if vi == vj {
				if desc {
					return out[i].String("id") > out[j].String("id")
				}
				return out[i].String("id") < out[j].String("id")
			}
			if desc {
				return vi > vj
			}
			return vi < vj
		})
	}
	return out, nil
}

func (qb *QueryBuilder) evaluateAll() ([]Record, error) {
	raw, err := qb.evaluateRawMatching(true)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	out := make([]Record, len(raw))
	for i, r := range raw {
		out[i] = r.Clone()
	}
	return out, nil
}

// All executes the query and returns all matching records (applying Offset, Limit, and Select if set).
func (qb *QueryBuilder) All() ([]Record, error) {
	raw, err := qb.evaluateRawMatching(true)
	if err != nil {
		return nil, err
	}
	if qb.offset > 0 {
		if qb.offset >= len(raw) {
			return []Record{}, nil
		}
		raw = raw[qb.offset:]
	}
	if qb.limit > 0 && len(raw) > qb.limit {
		raw = raw[:qb.limit]
	}
	out := make([]Record, len(raw))
	if len(qb.selectCols) > 0 {
		for i, r := range raw {
			out[i] = projectRecordColumns(r, qb.selectCols, "id")
		}
	} else {
		for i, r := range raw {
			out[i] = r.Clone()
		}
	}
	return out, nil
}

// Count returns the total number of records matching the query filters.
func (qb *QueryBuilder) Count() (int, error) {
	raw, err := qb.evaluateRawMatching(false)
	if err != nil {
		return 0, err
	}
	return len(raw), nil
}

// Paginate executes the query and returns the requested 1-based page of results.
func (qb *QueryBuilder) Paginate(page, perPage int) (PageResult, error) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 {
		perPage = 20
	}
	all, err := qb.evaluateRawMatching(true)
	if err != nil {
		return PageResult{}, err
	}
	total := len(all)
	totalPages := 1
	if total > 0 {
		totalPages = (total + perPage - 1) / perPage
	}
	start := (page - 1) * perPage
	var items []Record
	if start < total {
		end := start + perPage
		if end > total {
			end = total
		}
		slice := all[start:end]
		items = make([]Record, len(slice))
		if len(qb.selectCols) > 0 {
			for i, r := range slice {
				items[i] = projectRecordColumns(r, qb.selectCols, "id")
			}
		} else {
			for i, r := range slice {
				items[i] = r.Clone()
			}
		}
	} else {
		items = []Record{}
	}
	return PageResult{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: totalPages,
		HasNext:    page < totalPages,
		HasPrev:    page > 1,
	}, nil
}

const migrationsTable = "_schema_migrations"

// Migration defines a single versioned database schema or data evolution step.
type Migration struct {
	Version  int
	Name     string
	Checksum string
	Up       func(tx *Tx) error
	Down     func(tx *Tx) error
}

// MigrationStatus describes the state of a registered migration.
type MigrationStatus struct {
	Version   int       `json:"version"`
	Name      string    `json:"name"`
	Checksum  string    `json:"checksum"`
	Applied   bool      `json:"applied"`
	AppliedAt time.Time `json:"applied_at,omitempty"`
}

func (m Migration) effectiveChecksum() string {
	if m.Checksum != "" {
		return m.Checksum
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("v%d:%s", m.Version, m.Name)))
	return hex.EncodeToString(sum[:16])
}

// Migrator manages and executes ordered database migrations with checksum verification.
type Migrator struct {
	db         *DB
	migrations []Migration
}

// NewMigrator creates a Migrator for db with the provided migrations.
func NewMigrator(db *DB, migrations ...Migration) (*Migrator, error) {
	cp := make([]Migration, len(migrations))
	copy(cp, migrations)
	sort.Slice(cp, func(i, j int) bool {
		return cp[i].Version < cp[j].Version
	})
	seen := make(map[int]bool, len(cp))
	for _, m := range cp {
		if m.Version <= 0 || strings.TrimSpace(m.Name) == "" || m.Up == nil {
			return nil, fmt.Errorf("%w: invalid migration definition v%d (%s)", ErrMigrationIncompatible, m.Version, m.Name)
		}
		if seen[m.Version] {
			return nil, fmt.Errorf("%w: duplicate migration version %d", ErrMigrationIncompatible, m.Version)
		}
		seen[m.Version] = true
	}
	return &Migrator{db: db, migrations: cp}, nil
}

// Up verifies all previously applied migration checksums and executes any pending migrations.
// Each migration runs inside its own atomic transaction along with its ledger record.
func (mg *Migrator) Up(ctx context.Context) (int, error) {
	err := mg.db.WithTx(ctx, func(tx *Tx) error {
		return tx.CreateTableIfNotExists(TableSchema{
			Name: migrationsTable,
			Columns: []ColumnDef{
				{Name: "version", Required: true, Unique: true},
				{Name: "name", Required: true},
				{Name: "checksum", Required: true},
				{Name: "applied_at", Required: true},
			},
		})
	})
	if err != nil {
		return 0, err
	}

	var appliedRecords []Record
	err = mg.db.WithReadTx(ctx, func(tx *Tx) error {
		var ferr error
		appliedRecords, ferr = tx.Find(migrationsTable, nil, nil, 0)
		return ferr
	})
	if err != nil {
		return 0, err
	}

	appliedMap := make(map[int]Record, len(appliedRecords))
	maxAppliedVersion := 0
	for _, r := range appliedRecords {
		v := intFromAny(r["version"])
		appliedMap[v] = r
		if v > maxAppliedVersion {
			maxAppliedVersion = v
		}
	}

	// Verify all applied migrations exist in the registered list with matching checksums
	registeredSet := make(map[int]Migration, len(mg.migrations))
	for _, m := range mg.migrations {
		registeredSet[m.Version] = m
	}
	for v, rec := range appliedMap {
		reg, ok := registeredSet[v]
		if !ok {
			return 0, fmt.Errorf("%w: database has applied migration v%d (%s) not present in code", ErrMigrationIncompatible, v, rec.String("name"))
		}
		if rec.String("checksum") != reg.effectiveChecksum() || rec.String("name") != reg.Name {
			return 0, fmt.Errorf("%w: migration v%d checksum/name mismatch (stored=%s/%s, code=%s/%s)",
				ErrMigrationIncompatible, v, rec.String("name"), rec.String("checksum"), reg.Name, reg.effectiveChecksum())
		}
	}

	appliedCount := 0
	for _, m := range mg.migrations {
		if _, already := appliedMap[m.Version]; already {
			continue
		}
		if m.Version < maxAppliedVersion {
			return appliedCount, fmt.Errorf("%w: out-of-order pending migration v%d is below already-applied v%d",
				ErrMigrationIncompatible, m.Version, maxAppliedVersion)
		}
		err := mg.db.WithTx(ctx, func(tx *Tx) error {
			if err := m.Up(tx); err != nil {
				return err
			}
			_, err := tx.Insert(migrationsTable, Record{
				"id":         fmt.Sprintf("v%04d", m.Version),
				"version":    m.Version,
				"name":       m.Name,
				"checksum":   m.effectiveChecksum(),
				"applied_at": time.Now().UTC().Format(time.RFC3339Nano),
			})
			return err
		})
		if err != nil {
			return appliedCount, fmt.Errorf("migration v%d (%s) failed: %w", m.Version, m.Name, err)
		}
		appliedCount++
		maxAppliedVersion = m.Version
	}
	return appliedCount, nil
}

// Down rolls back up to steps applied migrations in reverse version order.
// Each migration's Down function and removal from the ledger execute inside an atomic transaction.
func (mg *Migrator) Down(ctx context.Context, steps int) (int, error) {
	if steps <= 0 {
		steps = 1
	}
	var appliedRecords []Record
	err := mg.db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(migrationsTable) {
			return nil
		}
		var ferr error
		appliedRecords, ferr = tx.Find(migrationsTable, nil, nil, 0)
		return ferr
	})
	if err != nil {
		return 0, err
	}
	if len(appliedRecords) == 0 {
		return 0, nil
	}

	registeredSet := make(map[int]Migration, len(mg.migrations))
	for _, m := range mg.migrations {
		registeredSet[m.Version] = m
	}

	var appliedVersions []int
	for _, r := range appliedRecords {
		v := intFromAny(r["version"])
		reg, ok := registeredSet[v]
		if !ok {
			return 0, fmt.Errorf("%w: database has applied migration v%d (%s) not present in code", ErrMigrationIncompatible, v, r.String("name"))
		}
		if r.String("checksum") != reg.effectiveChecksum() || r.String("name") != reg.Name {
			return 0, fmt.Errorf("%w: migration v%d checksum/name mismatch", ErrMigrationIncompatible, v)
		}
		appliedVersions = append(appliedVersions, v)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(appliedVersions)))

	rolledBack := 0
	for _, v := range appliedVersions {
		if rolledBack >= steps {
			break
		}
		m := registeredSet[v]
		if m.Down == nil {
			return rolledBack, fmt.Errorf("%w: migration v%d (%s) does not define a Down rollback function", ErrMigrationIncompatible, m.Version, m.Name)
		}
		err := mg.db.WithTx(ctx, func(tx *Tx) error {
			if err := m.Down(tx); err != nil {
				return err
			}
			return tx.Delete(migrationsTable, fmt.Sprintf("v%04d", m.Version))
		})
		if err != nil {
			return rolledBack, fmt.Errorf("rollback migration v%d (%s) failed: %w", m.Version, m.Name, err)
		}
		rolledBack++
	}
	return rolledBack, nil
}

// Status returns the ordered status of all registered migrations.
func (mg *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	appliedMap := make(map[int]Record)
	_ = mg.db.WithReadTx(ctx, func(tx *Tx) error {
		if !tx.HasTable(migrationsTable) {
			return nil
		}
		recs, err := tx.Find(migrationsTable, nil, nil, 0)
		if err != nil {
			return err
		}
		for _, r := range recs {
			appliedMap[intFromAny(r["version"])] = r
		}
		return nil
	})

	out := make([]MigrationStatus, len(mg.migrations))
	for i, m := range mg.migrations {
		st := MigrationStatus{
			Version:  m.Version,
			Name:     m.Name,
			Checksum: m.effectiveChecksum(),
		}
		if rec, ok := appliedMap[m.Version]; ok {
			st.Applied = true
			if t, err := time.Parse(time.RFC3339Nano, rec.String("applied_at")); err == nil {
				st.AppliedAt = t
			}
		}
		out[i] = st
	}
	return out, nil
}

func intFromAny(v any) int {
	switch tv := v.(type) {
	case int:
		return tv
	case int64:
		return int(tv)
	case float64:
		return int(tv)
	default:
		return 0
	}
}
