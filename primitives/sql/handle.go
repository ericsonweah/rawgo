package rawsql

import (
	"container/list"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultMaxOpenConns           = 25
	DefaultMaxIdleConns           = 10
	DefaultConnMaxLifetime        = 30 * time.Minute
	DefaultConnMaxIdleTime        = 5 * time.Minute
	DefaultAcquireTimeout         = 10 * time.Second
	DefaultSlowOperationThreshold = 250 * time.Millisecond
	DefaultMaxBatchRows           = 500
	MaxStatementCacheCapacity     = 4096
)

// Executor is the common query and statement execution contract implemented by
// *DB (connection pool), *Conn (pinned session), and *Tx (pinned transaction).
type Executor interface {
	Dialect() Dialect
	Exec(ctx context.Context, query string, args ...any) (sql.Result, error)
	Query(ctx context.Context, query string, args ...any) (*Rows, error)
}

// TxStarter is implemented by *DB and *Conn for starting scoped or explicit transactions.
type TxStarter interface {
	Executor
	BeginTx(ctx context.Context, opts TxOptions) (*Tx, error)
}

// Config configures an owned *DB handle created via Open or OpenAndVerify.
type Config struct {
	// Dialect specifies the SQL dialect (MySQL, MariaDB, or Postgres). Required.
	Dialect Dialect

	// Connector is an optional driver.Connector (for example mysql.NewConnector(...)
	// or postgres.NewConnector(...)) used via sql.OpenDB with zero global state.
	// Either Connector OR (DriverName + DSN) must be supplied.
	Connector driver.Connector

	// DriverName and DSN are passed to standard database/sql.Open when Connector is nil.
	DriverName string
	DSN        string

	// RedactedTarget overrides RedactDSN(DSN) for diagnostics when Connector is used directly.
	RedactedTarget string

	// Standard database/sql connection pool bounds (0 applies safe bounded defaults;
	// set DisableDefaultPoolBounds to keep database/sql's unlimited zero defaults).
	MaxOpenConns             int
	MaxIdleConns             int
	ConnMaxLifetime          time.Duration
	ConnMaxIdleTime          time.Duration
	DisableDefaultPoolBounds bool

	// AcquireTimeout bounds waiting for a pooled connection when acquiring *Conn or starting *Tx.
	AcquireTimeout time.Duration

	// StatementCacheCapacity enables a bounded LRU cache of *sql.Stmt on *DB when > 0
	// (capped at MaxStatementCacheCapacity). Zero disables *DB-level statement caching.
	StatementCacheCapacity int

	// MaxBatchRows bounds the maximum rows per multi-row INSERT statement in ExecBatch.
	MaxBatchRows int

	// SlowOperationThreshold marks OperationEvent.Slow = true when exceeded.
	SlowOperationThreshold time.Duration

	// DefaultScanOptions sets default mapping behavior for SelectAll/SelectOne/Stream on this handle.
	DefaultScanOptions ScanOptions

	// Observer receives redacted operation and migration telemetry events.
	Observer Observer
}

// Validate checks Config for invalid bounds, missing dialect, or missing driver/connector details.
func (c Config) Validate() error {
	if c.Dialect == nil {
		return &Error{Kind: KindConfig, Operation: "validate_config", Message: "Config.Dialect is required"}
	}
	if c.Connector == nil && c.DriverName == "" {
		return &Error{Kind: KindConfig, Operation: "validate_config", Dialect: c.Dialect.Name(), Message: "either Config.Connector or Config.DriverName must be provided"}
	}
	if c.MaxOpenConns < 0 || c.MaxIdleConns < 0 {
		return &Error{Kind: KindConfig, Operation: "validate_config", Dialect: c.Dialect.Name(), Message: "MaxOpenConns and MaxIdleConns must be >= 0"}
	}
	if c.ConnMaxLifetime < 0 || c.ConnMaxIdleTime < 0 || c.AcquireTimeout < 0 {
		return &Error{Kind: KindConfig, Operation: "validate_config", Dialect: c.Dialect.Name(), Message: "durations in Config must be >= 0"}
	}
	if c.StatementCacheCapacity < 0 || c.StatementCacheCapacity > MaxStatementCacheCapacity {
		return &Error{
			Kind:      KindConfig,
			Operation: "validate_config",
			Dialect:   c.Dialect.Name(),
			Message:   fmt.Sprintf("StatementCacheCapacity must be in [0, %d]", MaxStatementCacheCapacity),
		}
	}
	if c.MaxBatchRows < 0 {
		return &Error{Kind: KindConfig, Operation: "validate_config", Dialect: c.Dialect.Name(), Message: "MaxBatchRows must be >= 0"}
	}
	return nil
}

// HandleOption customizes borrowed handles created via FromSQL, FromConn, or FromTx.
type HandleOption func(*handleSettings)

type handleSettings struct {
	redactedTarget string
	acquireTimeout time.Duration
	stmtCacheCap   int
	maxBatchRows   int
	slowThreshold  time.Duration
	scanOptions    ScanOptions
	observer       Observer
	modelObservers *sync.Map
	sqliteMigSem   chan struct{}
}

func defaultHandleSettings() handleSettings {
	return handleSettings{
		acquireTimeout: DefaultAcquireTimeout,
		maxBatchRows:   DefaultMaxBatchRows,
		slowThreshold:  DefaultSlowOperationThreshold,
		modelObservers: &sync.Map{},
		sqliteMigSem:   make(chan struct{}, 1),
	}
}

// WithObserver attaches an Observer to a borrowed handle.
func WithObserver(obs Observer) HandleOption {
	return func(s *handleSettings) { s.observer = obs }
}

// WithRedactedTarget attaches a redacted diagnostic target string to a borrowed handle.
func WithRedactedTarget(target string) HandleOption {
	return func(s *handleSettings) { s.redactedTarget = RedactDSN(target) }
}

// WithStatementCache enables a bounded *sql.Stmt LRU cache on a borrowed *DB handle.
func WithStatementCache(capacity int) HandleOption {
	return func(s *handleSettings) {
		if capacity > MaxStatementCacheCapacity {
			capacity = MaxStatementCacheCapacity
		}
		if capacity > 0 {
			s.stmtCacheCap = capacity
		}
	}
}

// WithDefaultScanOptions sets default struct/scalar scan rules on a handle.
func WithDefaultScanOptions(opts ScanOptions) HandleOption {
	return func(s *handleSettings) { s.scanOptions = opts }
}

// WithAcquireTimeout sets the connection pool acquisition timeout on a borrowed *DB handle.
func WithAcquireTimeout(d time.Duration) HandleOption {
	return func(s *handleSettings) {
		if d >= 0 {
			s.acquireTimeout = d
		}
	}
}

// DB wraps a standard *sql.DB connection pool with dialect-aware query execution,
// strict mapping, bounded prepared-statement caching, scoped transactions, and
// redacted diagnostics without creating a duplicate connection pool.
type DB struct {
	sqlDB     *sql.DB
	dialect   Dialect
	borrowed  bool
	settings  handleSettings
	stmtCache *boundedStmtCache
	closed    atomic.Bool
}

// Open validates cfg and constructs an OWNED *DB pool around database/sql.
// Consistent with database/sql.Open, Open does NOT establish a network connection;
// use OpenAndVerify(ctx, cfg) or call db.Ping(ctx) to verify live connectivity.
func Open(cfg Config) (*DB, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	var sqlDB *sql.DB
	if cfg.Connector != nil {
		sqlDB = sql.OpenDB(cfg.Connector)
	} else {
		var err error
		sqlDB, err = sql.Open(cfg.DriverName, cfg.DSN)
		if err != nil {
			return nil, WrapError("open", cfg.Dialect.Name(), RedactDSN(cfg.DSN), err)
		}
	}

	if !cfg.DisableDefaultPoolBounds {
		maxOpen := cfg.MaxOpenConns
		if maxOpen == 0 {
			maxOpen = DefaultMaxOpenConns
		}
		maxIdle := cfg.MaxIdleConns
		if maxIdle == 0 {
			maxIdle = DefaultMaxIdleConns
		}
		if maxIdle > maxOpen {
			maxIdle = maxOpen
		}
		lifetime := cfg.ConnMaxLifetime
		if lifetime == 0 {
			lifetime = DefaultConnMaxLifetime
		}
		idleTime := cfg.ConnMaxIdleTime
		if idleTime == 0 {
			idleTime = DefaultConnMaxIdleTime
		}
		sqlDB.SetMaxOpenConns(maxOpen)
		sqlDB.SetMaxIdleConns(maxIdle)
		sqlDB.SetConnMaxLifetime(lifetime)
		sqlDB.SetConnMaxIdleTime(idleTime)
	} else {
		if cfg.MaxOpenConns > 0 {
			sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
		}
		if cfg.MaxIdleConns > 0 {
			sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
		}
		if cfg.ConnMaxLifetime > 0 {
			sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
		}
		if cfg.ConnMaxIdleTime > 0 {
			sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
		}
	}

	settings := defaultHandleSettings()
	if cfg.RedactedTarget != "" {
		settings.redactedTarget = RedactDSN(cfg.RedactedTarget)
	} else if cfg.DSN != "" {
		settings.redactedTarget = RedactDSN(cfg.DSN)
	}
	if cfg.AcquireTimeout > 0 {
		settings.acquireTimeout = cfg.AcquireTimeout
	}
	if cfg.StatementCacheCapacity > 0 {
		settings.stmtCacheCap = cfg.StatementCacheCapacity
	}
	if cfg.MaxBatchRows > 0 {
		settings.maxBatchRows = cfg.MaxBatchRows
	}
	if cfg.SlowOperationThreshold > 0 {
		settings.slowThreshold = cfg.SlowOperationThreshold
	}
	settings.scanOptions = cfg.DefaultScanOptions
	settings.observer = cfg.Observer

	db := &DB{
		sqlDB:    sqlDB,
		dialect:  cfg.Dialect,
		borrowed: false,
		settings: settings,
	}
	if settings.stmtCacheCap > 0 {
		db.stmtCache = newBoundedStmtCache(settings.stmtCacheCap)
	}
	return db, nil
}

// OpenAndVerify constructs an owned *DB handle via Open(cfg) and immediately verifies
// live connectivity, authentication, and transport security via Ping(ctx). If Ping
// fails, the underlying *sql.DB pool is closed before returning the error.
func OpenAndVerify(ctx context.Context, cfg Config) (*DB, error) {
	db, err := Open(cfg)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// FromSQL wraps a caller-owned *sql.DB as a BORROWED *DB handle (db.IsBorrowed() == true).
// Calling db.Close() clears rawgo-sql's own statement cache (if configured) and NEVER
// closes the caller's underlying *sql.DB.
func FromSQL(sqlDB *sql.DB, dialect Dialect, opts ...HandleOption) (*DB, error) {
	if sqlDB == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_sql", Message: "sqlDB must not be nil"}
	}
	if dialect == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_sql", Message: "dialect must not be nil"}
	}
	settings := defaultHandleSettings()
	for _, opt := range opts {
		if opt != nil {
			opt(&settings)
		}
	}
	db := &DB{
		sqlDB:    sqlDB,
		dialect:  dialect,
		borrowed: true,
		settings: settings,
	}
	if settings.stmtCacheCap > 0 {
		db.stmtCache = newBoundedStmtCache(settings.stmtCacheCap)
	}
	return db, nil
}

// OpenDB wraps a caller-owned standard *sql.DB with the specified Dialect (such as
// rawsql.SQLite, rawsql.Postgres, rawsql.MySQL, or rawsql.MariaDB) as a borrowed *DB handle.
// It is an ergonomic alias for FromSQL so standalone Go callers can pass any *sql.DB
// directly to rawsql.OpenDB(db, rawsql.SQLite).
func OpenDB(sqlDB *sql.DB, dialect Dialect, opts ...HandleOption) (*DB, error) {
	return FromSQL(sqlDB, dialect, opts...)
}

// SQLDB returns the underlying standard-library *sql.DB pool for direct interoperability.
func (db *DB) SQLDB() *sql.DB { return db.sqlDB }

// Dialect returns the handle's SQL Dialect.
func (db *DB) Dialect() Dialect { return db.dialect }

// IsBorrowed reports whether the underlying *sql.DB is owned by the caller (true)
// or owned and closed by this *DB handle (false).
func (db *DB) IsBorrowed() bool { return db.borrowed }

// RedactedTarget returns the secret-scrubbed target identifier for diagnostics.
func (db *DB) RedactedTarget() string { return db.settings.redactedTarget }

// PoolStats returns a snapshot of database/sql pool utilization and wait metrics.
func (db *DB) PoolStats() PoolSnapshot { return snapshotPoolStats(db.sqlDB) }

// StatementCacheLen returns the number of prepared statements currently retained in the bounded cache.
func (db *DB) StatementCacheLen() int {
	if db.stmtCache == nil {
		return 0
	}
	return db.stmtCache.Len()
}

// InvalidateStmtCache closes and evicts all cached *sql.Stmt instances owned by db
// (deferring actual stmt.Close() for any statement currently leased by an in-flight Exec or open Rows).
func (db *DB) InvalidateStmtCache() error {
	if db.stmtCache == nil {
		return nil
	}
	return db.stmtCache.InvalidateAll(false)
}

// Close releases resources owned by db.
//   - If db is OWNED (created via Open / OpenAndVerify), Close invalidates any
//     statement cache and closes the underlying *sql.DB pool.
//   - If db is BORROWED (created via FromSQL), Close invalidates only rawgo-sql's
//     statement cache and leaves the caller's *sql.DB open.
//
// Close is idempotent and safe to call multiple times concurrently.
func (db *DB) Close() error {
	if !db.closed.CompareAndSwap(false, true) {
		return nil
	}
	var errs []error
	if db.stmtCache != nil {
		if err := db.stmtCache.InvalidateAll(true); err != nil {
			errs = append(errs, err)
		}
	}
	if !db.borrowed && db.sqlDB != nil {
		if err := db.sqlDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Ping verifies live connectivity to the database server while honoring ctx deadlines.
func (db *DB) Ping(ctx context.Context) error {
	if db.closed.Load() {
		return ErrClosedHandle
	}
	start := time.Now()
	err := db.sqlDB.PingContext(ctx)
	wrapped := WrapError("ping", db.dialect.Name(), db.settings.redactedTarget, err)
	db.emitOp(OpPing, start, 0, 0, ctx, wrapped)
	return wrapped
}

// Exec executes a parameterized DML/DDL SQL statement (`?` placeholders are automatically
// rebound to the active dialect's native placeholder syntax outside quotes/comments).
func (db *DB) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if db.closed.Load() {
		return nil, ErrClosedHandle
	}
	rebound, _ := Rebind(db.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "exec", db.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()

	var (
		res sql.Result
		err error
	)
	if db.stmtCache != nil && len(args) > 0 {
		stmt, release, prepErr := db.stmtCache.Acquire(ctx, db.sqlDB, rebound)
		if prepErr == nil {
			res, err = stmt.ExecContext(ctx, args...)
			release()
		} else {
			err = prepErr
		}
	} else {
		res, err = db.sqlDB.ExecContext(ctx, rebound, args...)
	}

	var affected int64
	if err == nil && res != nil {
		affected, _ = res.RowsAffected()
	}
	wrapped := WrapError("exec", db.dialect.Name(), db.settings.redactedTarget, err)
	recordQueryExecution(ctx, "exec", db.dialect.Name(), rebound, len(args), affected, time.Since(start), false, wrapped)
	db.emitOp(OpExec, start, len(args), affected, ctx, wrapped)
	return res, wrapped
}

// Query executes a parameterized SELECT/RETURNING SQL query (`?` placeholders are
// rebound to the dialect's native syntax) and returns streaming *Rows.
// Caller owns closing the returned *Rows when err == nil.
func (db *DB) Query(ctx context.Context, query string, args ...any) (*Rows, error) {
	if db.closed.Load() {
		return nil, ErrClosedHandle
	}
	rebound, _ := Rebind(db.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "query", db.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()

	var (
		sqlRows *sql.Rows
		release func()
		err     error
	)
	if db.stmtCache != nil && len(args) > 0 {
		var stmt *sql.Stmt
		var prepErr error
		stmt, release, prepErr = db.stmtCache.Acquire(ctx, db.sqlDB, rebound)
		if prepErr == nil {
			sqlRows, err = stmt.QueryContext(ctx, args...)
			if err != nil {
				release()
				release = nil
			}
		} else {
			err = prepErr
		}
	} else {
		sqlRows, err = db.sqlDB.QueryContext(ctx, rebound, args...)
	}

	wrapped := WrapError("query", db.dialect.Name(), db.settings.redactedTarget, err)
	recordQueryExecution(ctx, "query", db.dialect.Name(), rebound, len(args), 0, time.Since(start), false, wrapped)
	db.emitOp(OpQuery, start, len(args), 0, ctx, wrapped)
	if wrapped != nil {
		if release != nil {
			release()
		}
		return nil, wrapped
	}
	r := &Rows{
		Rows:     sqlRows,
		dialect:  db.dialect,
		target:   db.settings.redactedTarget,
		scanOpts: db.settings.scanOptions,
	}
	if release != nil {
		r.releaseOnce = &sync.Once{}
		r.releaseFn = release
	}
	return r, nil
}

// Conn acquires a dedicated, session-pinned *Conn from the pool, bounding pool wait
// time by Config.AcquireTimeout and distinguishing pool exhaustion (KindPoolTimeout)
// from caller context cancellation (KindCanceled) and network dial failures.
// The caller owns calling conn.Close() to return the session to the pool.
func (db *DB) Conn(ctx context.Context) (*Conn, error) {
	if db.closed.Load() {
		return nil, ErrClosedHandle
	}
	start := time.Now()
	beforeWait := db.sqlDB.Stats().WaitCount

	acqCtx := ctx
	var cancel context.CancelFunc
	if db.settings.acquireTimeout > 0 {
		acqCtx, cancel = context.WithTimeout(ctx, db.settings.acquireTimeout)
		defer cancel()
	}

	sqlConn, err := db.sqlDB.Conn(acqCtx)
	if err != nil {
		wrapped := db.classifyAcquireError("acquire_conn", ctx, acqCtx, beforeWait, err)
		db.emitOp(OpAcquireConn, start, 0, 0, ctx, wrapped)
		return nil, wrapped
	}
	db.emitOp(OpAcquireConn, start, 0, 0, ctx, nil)
	return &Conn{
		sqlConn:  sqlConn,
		dialect:  db.dialect,
		borrowed: false,
		settings: db.settings,
		poolRef:  db.sqlDB,
	}, nil
}

func (db *DB) classifyAcquireError(op string, callerCtx, acqCtx context.Context, beforeWait int64, err error) error {
	// If caller's own context was not canceled, or pool WaitCount increased while saturated,
	// classify deadline exceedance during pool wait as KindPoolTimeout!
	st := db.sqlDB.Stats()
	poolWaited := st.WaitCount > beforeWait || (st.MaxOpenConnections > 0 && st.InUse >= st.MaxOpenConnections)
	if errors.Is(err, context.DeadlineExceeded) && (callerCtx.Err() == nil || poolWaited) && acqCtx.Err() != nil {
		return &Error{
			Kind:           KindPoolTimeout,
			Operation:      op,
			Dialect:        db.dialect.Name(),
			RedactedTarget: db.settings.redactedTarget,
			Message:        fmt.Sprintf("timed out acquiring connection from pool (in_use=%d max_open=%d)", st.InUse, st.MaxOpenConnections),
			Sentinel:       context.DeadlineExceeded,
			Cause:          err,
		}
	}
	return WrapError(op, db.dialect.Name(), db.settings.redactedTarget, err)
}

func (db *DB) emitOp(op OperationType, start time.Time, argCount int, rowsAffected int64, ctx context.Context, err error) {
	if db.settings.observer == nil {
		return
	}
	dur := time.Since(start)
	ev := OperationEvent{
		Operation:      op,
		Dialect:        db.dialect.Name(),
		RedactedTarget: db.settings.redactedTarget,
		Duration:       dur,
		Slow:           db.settings.slowThreshold > 0 && dur >= db.settings.slowThreshold,
		ArgCount:       argCount,
		RowsAffected:   rowsAffected,
		Canceled:       errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)),
		Uncertain:      IsUncertainOutcome(err),
		ErrorKind:      ClassifyKind(err),
		Err:            err,
		PoolStats:      snapshotPoolStats(db.sqlDB),
	}
	safeEmitOperation(db.settings.observer, ev)
}

// Conn wraps a single session-pinned *sql.Conn (for example for session advisory locks
// or multi-statement session workflows).
type Conn struct {
	sqlConn  *sql.Conn
	dialect  Dialect
	borrowed bool
	settings handleSettings
	poolRef  *sql.DB
	closed   atomic.Bool
}

// FromConn wraps a caller-owned *sql.Conn as a BORROWED *Conn handle.
// Calling conn.Close() on a borrowed *Conn is a no-op and leaves the caller's *sql.Conn open.
func FromConn(sqlConn *sql.Conn, dialect Dialect, opts ...HandleOption) (*Conn, error) {
	if sqlConn == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_conn", Message: "sqlConn must not be nil"}
	}
	if dialect == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_conn", Message: "dialect must not be nil"}
	}
	settings := defaultHandleSettings()
	for _, opt := range opts {
		if opt != nil {
			opt(&settings)
		}
	}
	return &Conn{
		sqlConn:  sqlConn,
		dialect:  dialect,
		borrowed: true,
		settings: settings,
	}, nil
}

// SQLConn returns the underlying *sql.Conn.
func (c *Conn) SQLConn() *sql.Conn { return c.sqlConn }

// Dialect returns the session's Dialect.
func (c *Conn) Dialect() Dialect { return c.dialect }

// IsBorrowed reports whether the caller owns closing the underlying *sql.Conn.
func (c *Conn) IsBorrowed() bool { return c.borrowed }

// Close returns an owned *sql.Conn to the pool (idempotent). On a borrowed *Conn, Close is a no-op.
func (c *Conn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	if c.borrowed || c.sqlConn == nil {
		return nil
	}
	return c.sqlConn.Close()
}

// Exec executes a parameterized statement on this pinned session.
func (c *Conn) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if c.closed.Load() {
		return nil, ErrClosedHandle
	}
	rebound, _ := Rebind(c.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "conn_exec", c.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()
	res, err := c.sqlConn.ExecContext(ctx, rebound, args...)
	var affected int64
	if err == nil && res != nil {
		affected, _ = res.RowsAffected()
	}
	wrapped := WrapError("conn_exec", c.dialect.Name(), c.settings.redactedTarget, err)
	recordQueryExecution(ctx, "conn_exec", c.dialect.Name(), rebound, len(args), affected, time.Since(start), false, wrapped)
	c.emitOp(OpExec, start, len(args), affected, ctx, wrapped)
	return res, wrapped
}

// Query executes a parameterized query on this pinned session.
func (c *Conn) Query(ctx context.Context, query string, args ...any) (*Rows, error) {
	if c.closed.Load() {
		return nil, ErrClosedHandle
	}
	rebound, _ := Rebind(c.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "conn_query", c.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()
	sqlRows, err := c.sqlConn.QueryContext(ctx, rebound, args...)
	wrapped := WrapError("conn_query", c.dialect.Name(), c.settings.redactedTarget, err)
	recordQueryExecution(ctx, "conn_query", c.dialect.Name(), rebound, len(args), 0, time.Since(start), false, wrapped)
	c.emitOp(OpQuery, start, len(args), 0, ctx, wrapped)
	if wrapped != nil {
		return nil, wrapped
	}
	return &Rows{
		Rows:     sqlRows,
		dialect:  c.dialect,
		target:   c.settings.redactedTarget,
		scanOpts: c.settings.scanOptions,
	}, nil
}

func (c *Conn) emitOp(op OperationType, start time.Time, argCount int, rowsAffected int64, ctx context.Context, err error) {
	if c.settings.observer == nil {
		return
	}
	dur := time.Since(start)
	ev := OperationEvent{
		Operation:      op,
		Dialect:        c.dialect.Name(),
		RedactedTarget: c.settings.redactedTarget,
		Duration:       dur,
		Slow:           c.settings.slowThreshold > 0 && dur >= c.settings.slowThreshold,
		ArgCount:       argCount,
		RowsAffected:   rowsAffected,
		Canceled:       errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)),
		Uncertain:      IsUncertainOutcome(err),
		ErrorKind:      ClassifyKind(err),
		Err:            err,
		PoolStats:      snapshotPoolStats(c.poolRef),
	}
	safeEmitOperation(c.settings.observer, ev)
}

// boundedStmtCache is a concurrency-safe, capacity-bounded LRU cache of *sql.Stmt handles.
// Reference counting ensures an active Exec/Query never races with an LRU eviction Close().
type boundedStmtCache struct {
	mu       sync.Mutex
	capacity int
	closed   bool
	order    *list.List
	items    map[string]*list.Element
}

type cachedStmtEntry struct {
	query   string
	stmt    *sql.Stmt
	refs    int
	evicted bool
}

func newBoundedStmtCache(capacity int) *boundedStmtCache {
	return &boundedStmtCache{
		capacity: capacity,
		order:    list.New(),
		items:    make(map[string]*list.Element, capacity),
	}
}

func (sc *boundedStmtCache) Len() int {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.order.Len()
}

func (sc *boundedStmtCache) makeRelease(entry *cachedStmtEntry) func() {
	var released atomic.Bool
	return func() {
		if released.Swap(true) {
			return
		}
		var toClose *sql.Stmt
		sc.mu.Lock()
		entry.refs--
		if entry.evicted && entry.refs <= 0 {
			toClose = entry.stmt
		}
		sc.mu.Unlock()
		if toClose != nil {
			_ = toClose.Close()
		}
	}
}

func (sc *boundedStmtCache) Acquire(ctx context.Context, sqlDB *sql.DB, query string) (*sql.Stmt, func(), error) {
	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		return nil, nil, ErrClosedHandle
	}
	if el, ok := sc.items[query]; ok {
		sc.order.MoveToFront(el)
		entry := el.Value.(*cachedStmtEntry)
		entry.refs++
		rel := sc.makeRelease(entry)
		stmt := entry.stmt
		sc.mu.Unlock()
		return stmt, rel, nil
	}
	sc.mu.Unlock()

	stmt, err := sqlDB.PrepareContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}

	var evictedToClose *sql.Stmt
	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		_ = stmt.Close()
		return nil, nil, ErrClosedHandle
	}
	if existing, ok := sc.items[query]; ok {
		sc.order.MoveToFront(existing)
		winner := existing.Value.(*cachedStmtEntry)
		winner.refs++
		rel := sc.makeRelease(winner)
		winStmt := winner.stmt
		sc.mu.Unlock()
		_ = stmt.Close()
		return winStmt, rel, nil
	}
	if sc.order.Len() >= sc.capacity {
		back := sc.order.Back()
		if back != nil {
			sc.order.Remove(back)
			old := back.Value.(*cachedStmtEntry)
			delete(sc.items, old.query)
			old.evicted = true
			if old.refs <= 0 {
				evictedToClose = old.stmt
			}
		}
	}
	entry := &cachedStmtEntry{query: query, stmt: stmt, refs: 1}
	el := sc.order.PushFront(entry)
	sc.items[query] = el
	rel := sc.makeRelease(entry)
	sc.mu.Unlock()

	if evictedToClose != nil {
		_ = evictedToClose.Close()
	}
	return stmt, rel, nil
}

func (sc *boundedStmtCache) InvalidateAll(shutdown bool) error {
	sc.mu.Lock()
	if shutdown {
		sc.closed = true
	}
	var toClose []*sql.Stmt
	for _, el := range sc.items {
		entry := el.Value.(*cachedStmtEntry)
		entry.evicted = true
		if entry.refs <= 0 {
			toClose = append(toClose, entry.stmt)
		}
	}
	sc.items = make(map[string]*list.Element)
	sc.order.Init()
	sc.mu.Unlock()

	var errs []error
	for _, s := range toClose {
		if err := s.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
