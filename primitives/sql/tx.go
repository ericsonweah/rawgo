package rawsql

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// TxOptions configures transaction isolation and read-only enforcement.
type TxOptions struct {
	Isolation sql.IsolationLevel
	ReadOnly  bool
}

// toSQL converts TxOptions to standard *sql.TxOptions.
func (o TxOptions) toSQL() *sql.TxOptions {
	return &sql.TxOptions{
		Isolation: o.Isolation,
		ReadOnly:  o.ReadOnly,
	}
}

// Tx wraps a single database transaction (*sql.Tx), keeping all statements and
// savepoint operations strictly pinned to the transaction's connection.
type Tx struct {
	sqlTx                   *sql.Tx
	ownedConn               *sql.Conn
	connOnce                sync.Once
	dialect                 Dialect
	borrowed                bool
	settings                handleSettings
	poolRef                 *sql.DB
	done                    atomic.Bool
	afterCommitMu           sync.Mutex
	afterCommit             []func(context.Context) error
	savepointAfterCommitIdx map[string]int
}

func (tx *Tx) releaseOwnedConn() {
	if tx.ownedConn != nil {
		tx.connOnce.Do(func() {
			_ = tx.ownedConn.Close()
		})
	}
}

// FromTx wraps an existing caller-owned *sql.Tx as a BORROWED *Tx handle (tx.IsBorrowed() == true).
func FromTx(sqlTx *sql.Tx, dialect Dialect, opts ...HandleOption) (*Tx, error) {
	if sqlTx == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_tx", Message: "sqlTx must not be nil"}
	}
	if dialect == nil {
		return nil, &Error{Kind: KindConfig, Operation: "from_tx", Message: "dialect must not be nil"}
	}
	settings := defaultHandleSettings()
	for _, opt := range opts {
		if opt != nil {
			opt(&settings)
		}
	}
	return &Tx{
		sqlTx:    sqlTx,
		dialect:  dialect,
		borrowed: true,
		settings: settings,
	}, nil
}

// BeginTx starts a new transaction on db, validating dialect support for opts.Isolation
// and opts.ReadOnly first and bounding pool wait time via Config.AcquireTimeout.
func (db *DB) BeginTx(ctx context.Context, opts TxOptions) (*Tx, error) {
	if db.closed.Load() {
		return nil, ErrClosedHandle
	}
	if err := db.dialect.SupportsIsolation(opts.Isolation, opts.ReadOnly); err != nil {
		return nil, err
	}
	start := time.Now()
	beforeWait := db.sqlDB.Stats().WaitCount

	acqCtx := ctx
	var acqCancel context.CancelFunc
	if db.settings.acquireTimeout > 0 {
		acqCtx, acqCancel = context.WithTimeout(ctx, db.settings.acquireTimeout)
	}
	sqlConn, err := db.sqlDB.Conn(acqCtx)
	if acqCancel != nil {
		acqCancel()
	}
	if err != nil {
		wrapped := db.classifyAcquireError("begin_tx", ctx, acqCtx, beforeWait, err)
		db.emitOp(OpBeginTx, start, 0, 0, ctx, wrapped)
		return nil, wrapped
	}

	sqlTx, err := sqlConn.BeginTx(ctx, opts.toSQL())
	if err != nil {
		_ = sqlConn.Close()
		wrapped := WrapError("begin_tx", db.dialect.Name(), db.settings.redactedTarget, err)
		db.emitOp(OpBeginTx, start, 0, 0, ctx, wrapped)
		return nil, wrapped
	}
	db.emitOp(OpBeginTx, start, 0, 0, ctx, nil)
	return &Tx{
		sqlTx:     sqlTx,
		ownedConn: sqlConn,
		dialect:   db.dialect,
		borrowed:  false,
		settings:  db.settings,
		poolRef:   db.sqlDB,
	}, nil
}

// BeginTx starts a transaction on this pinned *Conn session.
func (c *Conn) BeginTx(ctx context.Context, opts TxOptions) (*Tx, error) {
	if c.closed.Load() {
		return nil, ErrClosedHandle
	}
	if err := c.dialect.SupportsIsolation(opts.Isolation, opts.ReadOnly); err != nil {
		return nil, err
	}
	start := time.Now()
	sqlTx, err := c.sqlConn.BeginTx(ctx, opts.toSQL())
	wrapped := WrapError("begin_tx", c.dialect.Name(), c.settings.redactedTarget, err)
	c.emitOp(OpBeginTx, start, 0, 0, ctx, wrapped)
	if wrapped != nil {
		return nil, wrapped
	}
	return &Tx{
		sqlTx:    sqlTx,
		dialect:  c.dialect,
		borrowed: false,
		settings: c.settings,
		poolRef:  c.poolRef,
	}, nil
}

// SQLTx returns the underlying standard-library *sql.Tx.
func (tx *Tx) SQLTx() *sql.Tx { return tx.sqlTx }

// Dialect returns the transaction's SQL Dialect.
func (tx *Tx) Dialect() Dialect { return tx.dialect }

// IsBorrowed reports whether the transaction lifecycle belongs to an external caller.
func (tx *Tx) IsBorrowed() bool { return tx.borrowed }

// OnAfterCommit registers a callback to be invoked strictly AFTER this transaction
// commits durably on the database server.
//
// Lifecycle Guarantees:
//   - If the transaction is rolled back (via Rollback or a savepoint RollbackTo covering
//     the registration point), or if Commit fails (including ErrUncertainCommit),
//     fn is NEVER invoked.
//   - If the database transaction commits durably and fn returns a non-nil error,
//     Commit returns an *AfterCommitError (Committed: true, matching ErrAfterCommitFailed)
//     so callers know the database state is committed and only the post-commit callback failed.
func (tx *Tx) OnAfterCommit(fn func(ctx context.Context) error) {
	if tx == nil || fn == nil {
		return
	}
	tx.afterCommitMu.Lock()
	tx.afterCommit = append(tx.afterCommit, fn)
	tx.afterCommitMu.Unlock()
}

// afterCommitRegistrar may be implemented by transactional Executor types (*Tx, *NestedTx,
// or custom wrappers) that defer callbacks until the outermost transaction commits durably.
type afterCommitRegistrar interface {
	OnAfterCommit(fn func(ctx context.Context) error)
}

// RegisterAfterCommit queues fn on exec.OnAfterCommit when exec is transactional (*Tx / *NestedTx),
// or executes fn immediately after statement completion when exec is a non-transactional *DB or *Conn.
// When fn fails in auto-commit mode, RegisterAfterCommit returns an *AfterCommitError (Committed: true)
// so callers know the database write committed and only the post-commit observer failed.
func RegisterAfterCommit(ctx context.Context, exec Executor, fn func(ctx context.Context) error) error {
	if fn == nil {
		return nil
	}
	switch e := exec.(type) {
	case *Tx:
		if e != nil {
			e.OnAfterCommit(fn)
			return nil
		}
	case *NestedTx:
		if e != nil {
			e.OnAfterCommit(fn)
			return nil
		}
	default:
		if reg, ok := exec.(afterCommitRegistrar); ok && reg != nil {
			reg.OnAfterCommit(fn)
			return nil
		}
	}
	cbCtx := ctx
	if cbCtx == nil {
		cbCtx = context.Background()
	}
	if err := fn(cbCtx); err != nil {
		return &AfterCommitError{
			Committed: true,
			Cause:     err,
		}
	}
	return nil
}

// Exec executes a parameterized statement on the transaction's pinned connection.
func (tx *Tx) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	rebound, _ := Rebind(tx.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "tx_exec", tx.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()
	res, err := tx.sqlTx.ExecContext(ctx, rebound, args...)
	var affected int64
	if err == nil && res != nil {
		affected, _ = res.RowsAffected()
	}
	wrapped := WrapError("tx_exec", tx.dialect.Name(), tx.settings.redactedTarget, err)
	recordQueryExecution(ctx, "tx_exec", tx.dialect.Name(), rebound, len(args), affected, time.Since(start), true, wrapped)
	tx.emitOp(OpExec, start, len(args), affected, ctx, wrapped)
	return res, wrapped
}

// Query executes a parameterized query on the transaction's pinned connection.
func (tx *Tx) Query(ctx context.Context, query string, args ...any) (*Rows, error) {
	rebound, _ := Rebind(tx.dialect, query)
	if budgetErr := checkQueryBudgetBefore(ctx, "tx_query", tx.dialect.Name(), rebound); budgetErr != nil {
		return nil, budgetErr
	}
	start := time.Now()
	sqlRows, err := tx.sqlTx.QueryContext(ctx, rebound, args...)
	wrapped := WrapError("tx_query", tx.dialect.Name(), tx.settings.redactedTarget, err)
	recordQueryExecution(ctx, "tx_query", tx.dialect.Name(), rebound, len(args), 0, time.Since(start), true, wrapped)
	tx.emitOp(OpQuery, start, len(args), 0, ctx, wrapped)
	if wrapped != nil {
		return nil, wrapped
	}
	return &Rows{
		Rows:     sqlRows,
		dialect:  tx.dialect,
		target:   tx.settings.redactedTarget,
		scanOpts: tx.settings.scanOptions,
	}, nil
}

// Commit commits the transaction.
//
// Outcome Certainty Contract:
//   - If the database explicitly rejected the commit (for example serialization failure
//     SQLSTATE 40001 or sql.ErrTxDone before commit), Commit returns a definite error
//     (IsUncertainOutcome(err) == false).
//   - If ctx was already canceled BEFORE Commit began, database/sql rolls back the
//     transaction before sending COMMIT unless the race occurred mid-commit. When
//     a transport error, EOF, or context cancellation occurs during Commit(), Commit
//     returns an *Error wrapping ErrUncertainCommit (IsUncertainOutcome(err) == true)
//     and NEVER describes the ambiguous commit as a confirmed rollback.
func (tx *Tx) Commit(ctx context.Context) error {
	if ctx != nil {
		if preErr := ctx.Err(); preErr != nil {
			_ = tx.Rollback()
			return &Error{
				Kind:           ClassifyKind(preErr),
				Operation:      "commit_tx",
				Dialect:        tx.dialect.Name(),
				RedactedTarget: tx.settings.redactedTarget,
				Uncertain:      false,
				Message:        "context canceled before COMMIT was sent; transaction rolled back",
				Cause:          preErr,
			}
		}
	}

	tx.done.Store(true)
	start := time.Now()
	err := tx.sqlTx.Commit()
	tx.releaseOwnedConn()
	if err == nil {
		tx.emitOp(OpCommitTx, start, 0, 0, ctx, nil)
		tx.afterCommitMu.Lock()
		callbacks := tx.afterCommit
		tx.afterCommit = nil
		tx.savepointAfterCommitIdx = nil
		tx.afterCommitMu.Unlock()

		var cbErrs []error
		cbCtx := ctx
		if cbCtx == nil {
			cbCtx = context.Background()
		}
		for _, fn := range callbacks {
			if fn != nil {
				if cbErr := fn(cbCtx); cbErr != nil {
					cbErrs = append(cbErrs, cbErr)
				}
			}
		}
		if len(cbErrs) > 0 {
			return &AfterCommitError{
				Committed: true,
				Cause:     errors.Join(cbErrs...),
			}
		}
		return nil
	}

	tx.afterCommitMu.Lock()
	tx.afterCommit = nil
	tx.savepointAfterCommitIdx = nil
	tx.afterCommitMu.Unlock()

	wrapped := classifyCommitFailure(tx.dialect.Name(), tx.settings.redactedTarget, ctx, err)
	tx.emitOp(OpCommitTx, start, 0, 0, ctx, wrapped)
	return wrapped
}

func classifyCommitFailure(dialect, target string, ctx context.Context, err error) error {
	if errors.Is(err, sql.ErrTxDone) {
		// Note: database/sql may asynchronously roll back a transaction if the context passed
		// to BeginTx is canceled concurrently with Commit(), returning sql.ErrTxDone or context.Canceled.
		// Because a concurrent cancel race during Commit() cannot prove COMMIT did not land on the server,
		// if ctx.Err() != nil here, mark it uncertain!
		if ctx != nil && ctx.Err() != nil {
			return &Error{
				Kind:           KindUncertainOutcome,
				Operation:      "commit_tx",
				Dialect:        dialect,
				RedactedTarget: target,
				Uncertain:      true,
				Message:        "transaction context expired/canceled concurrently with COMMIT; commit outcome is uncertain",
				Sentinel:       ErrUncertainCommit,
				Cause:          errors.Join(err, ctx.Err()),
			}
		}
		return WrapError("commit_tx", dialect, target, err)
	}

	var se ServerErrorer
	if errors.As(err, &se) {
		if se.IsUncertainWireOutcome() {
			return &Error{
				Kind:           KindUncertainOutcome,
				Operation:      "commit_tx",
				Dialect:        dialect,
				SQLState:       se.SQLStateCode(),
				VendorCode:     se.VendorErrorCode(),
				RedactedTarget: target,
				Uncertain:      true,
				Message:        "transport interrupted after sending COMMIT; commit outcome is uncertain",
				Sentinel:       ErrUncertainCommit,
				Cause:          err,
			}
		}
		// Server returned a structured SQL error packet (e.g., 40001 serialization failure on commit):
		// the server definitively rejected COMMIT!
		if se.SQLStateCode() != "" || se.VendorErrorCode() != 0 {
			return WrapError("commit_tx", dialect, target, err)
		}
	}

	// Transport/EOF/net.Error/context cancellation during Commit() is inherently ambiguous!
	var netErr net.Error
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{
			Kind:           KindUncertainOutcome,
			Operation:      "commit_tx",
			Dialect:        dialect,
			RedactedTarget: target,
			Uncertain:      true,
			Message:        "connection lost or timed out during COMMIT; commit outcome is uncertain",
			Sentinel:       ErrUncertainCommit,
			Cause:          err,
		}
	}

	return WrapError("commit_tx", dialect, target, err)
}

// Rollback aborts the transaction. Calling Rollback after a completed Commit or Rollback
// returns nil (treating sql.ErrTxDone as already-closed cleanup).
func (tx *Tx) Rollback() error {
	tx.done.Store(true)
	tx.afterCommitMu.Lock()
	tx.afterCommit = nil
	tx.savepointAfterCommitIdx = nil
	tx.afterCommitMu.Unlock()
	start := time.Now()
	err := tx.sqlTx.Rollback()
	tx.releaseOwnedConn()
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}
	wrapped := WrapError("rollback_tx", tx.dialect.Name(), tx.settings.redactedTarget, err)
	tx.emitOp(OpRollbackTx, start, 0, 0, nil, wrapped)
	return wrapped
}

// Savepoint creates a named SQL SAVEPOINT within tx on the same connection.
//
// Important Semantics Disclosure:
// Savepoints provide partial rollback within a single outer SQL transaction; they
// share the outer transaction's connection, isolation snapshot, and locks, and
// changes after a released savepoint are NOT durable until the outer Tx commits.
// Savepoints do NOT emulate independent nested transactions.
func (tx *Tx) Savepoint(ctx context.Context, name string) error {
	ident, err := tx.prepareSavepointIdent(name)
	if err != nil {
		return err
	}
	start := time.Now()
	_, execErr := tx.sqlTx.ExecContext(ctx, "SAVEPOINT "+ident)
	wrapped := WrapError("savepoint", tx.dialect.Name(), tx.settings.redactedTarget, execErr)
	if wrapped == nil {
		tx.afterCommitMu.Lock()
		if tx.savepointAfterCommitIdx == nil {
			tx.savepointAfterCommitIdx = make(map[string]int)
		}
		tx.savepointAfterCommitIdx[name] = len(tx.afterCommit)
		tx.afterCommitMu.Unlock()
	}
	tx.emitOp(OpSavepoint, start, 0, 0, ctx, wrapped)
	return wrapped
}

// RollbackTo rolls back work within tx to the named SQL SAVEPOINT while keeping the outer transaction open.
func (tx *Tx) RollbackTo(ctx context.Context, name string) error {
	ident, err := tx.prepareSavepointIdent(name)
	if err != nil {
		return err
	}
	start := time.Now()
	_, execErr := tx.sqlTx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+ident)
	wrapped := WrapError("rollback_to_savepoint", tx.dialect.Name(), tx.settings.redactedTarget, execErr)
	if wrapped == nil {
		tx.afterCommitMu.Lock()
		if idx, ok := tx.savepointAfterCommitIdx[name]; ok && idx >= 0 && idx <= len(tx.afterCommit) {
			tx.afterCommit = tx.afterCommit[:idx]
		}
		tx.afterCommitMu.Unlock()
	}
	tx.emitOp(OpSavepoint, start, 0, 0, ctx, wrapped)
	return wrapped
}

// ReleaseSavepoint destroys a previously created SQL SAVEPOINT within tx without rolling back its changes.
func (tx *Tx) ReleaseSavepoint(ctx context.Context, name string) error {
	ident, err := tx.prepareSavepointIdent(name)
	if err != nil {
		return err
	}
	start := time.Now()
	_, execErr := tx.sqlTx.ExecContext(ctx, "RELEASE SAVEPOINT "+ident)
	wrapped := WrapError("release_savepoint", tx.dialect.Name(), tx.settings.redactedTarget, execErr)
	tx.emitOp(OpSavepoint, start, 0, 0, ctx, wrapped)
	return wrapped
}

// WithSavepoint executes fn inside a named SQL SAVEPOINT on tx:
//   - If fn panics, attempts ROLLBACK TO SAVEPOINT and re-panics.
//   - If fn returns a non-nil error, executes ROLLBACK TO SAVEPOINT (joining any rollback failure).
//   - If fn returns nil, executes RELEASE SAVEPOINT.
func (tx *Tx) WithSavepoint(ctx context.Context, name string, fn func(tx *Tx) error) (err error) {
	if fn == nil {
		return &Error{Kind: KindConfig, Operation: "with_savepoint", Message: "savepoint callback fn must not be nil"}
	}
	if err := tx.Savepoint(ctx, name); err != nil {
		return err
	}
	panicked := true
	defer func() {
		if panicked {
			rbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = tx.RollbackTo(rbCtx, name)
			cancel()
		}
	}()
	fnErr := fn(tx)
	panicked = false
	if fnErr != nil {
		rbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		rbErr := tx.RollbackTo(rbCtx, name)
		cancel()
		if rbErr != nil {
			return errors.Join(fnErr, rbErr)
		}
		return fnErr
	}
	return tx.ReleaseSavepoint(ctx, name)
}

// NestedTx represents a savepoint-backed nested unit of work inside an outer *Tx.
//
// Any OnAfterCommit or model AfterCommit* callbacks registered while running on a *NestedTx
// are deferred to the outermost *Tx's durable Commit — they do NOT fire when NestedTx.Commit
// releases its savepoint, and they are truncated/discarded if NestedTx.Rollback (or an
// enclosing savepoint RollbackTo) rolls back the savepoint.
type NestedTx struct {
	parent *Tx
	name   string
	done   atomic.Bool
}

// BeginNested starts a savepoint-backed *NestedTx within tx.
func (tx *Tx) BeginNested(ctx context.Context, name string) (*NestedTx, error) {
	if tx == nil || tx.done.Load() {
		return nil, ErrClosedHandle
	}
	if err := tx.Savepoint(ctx, name); err != nil {
		return nil, err
	}
	return &NestedTx{
		parent: tx,
		name:   name,
	}, nil
}

// BeginNested starts a deeper savepoint-backed *NestedTx within ntx's outermost *Tx.
func (ntx *NestedTx) BeginNested(ctx context.Context, name string) (*NestedTx, error) {
	if ntx == nil || ntx.parent == nil || ntx.done.Load() {
		return nil, ErrClosedHandle
	}
	return ntx.parent.BeginNested(ctx, name)
}

// Dialect returns the outermost transaction's SQL Dialect.
func (ntx *NestedTx) Dialect() Dialect {
	if ntx == nil || ntx.parent == nil {
		return MySQL
	}
	return ntx.parent.Dialect()
}

// SavepointName returns the SQL savepoint identifier backing ntx.
func (ntx *NestedTx) SavepointName() string {
	if ntx == nil {
		return ""
	}
	return ntx.name
}

// OnAfterCommit registers fn on the outermost *Tx so it runs strictly after the outermost
// transaction commits durably, and is discarded if ntx (or an enclosing savepoint/tx) rolls back.
func (ntx *NestedTx) OnAfterCommit(fn func(ctx context.Context) error) {
	if ntx == nil || ntx.parent == nil || fn == nil || ntx.done.Load() {
		return
	}
	ntx.parent.OnAfterCommit(fn)
}

// Exec executes a parameterized statement on the outermost transaction's pinned connection.
func (ntx *NestedTx) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if ntx == nil || ntx.parent == nil || ntx.done.Load() {
		return nil, ErrClosedHandle
	}
	return ntx.parent.Exec(ctx, query, args...)
}

// Query executes a parameterized query on the outermost transaction's pinned connection.
func (ntx *NestedTx) Query(ctx context.Context, query string, args ...any) (*Rows, error) {
	if ntx == nil || ntx.parent == nil || ntx.done.Load() {
		return nil, ErrClosedHandle
	}
	return ntx.parent.Query(ctx, query, args...)
}

// Commit releases ntx's SQL savepoint without firing after-commit hooks prematurely
// (they remain queued until the outermost *Tx commits).
func (ntx *NestedTx) Commit(ctx context.Context) error {
	if ntx == nil || ntx.parent == nil {
		return ErrClosedHandle
	}
	if !ntx.done.CompareAndSwap(false, true) {
		return sql.ErrTxDone
	}
	return ntx.parent.ReleaseSavepoint(ctx, ntx.name)
}

// Rollback rolls back work within the outermost *Tx to ntx's savepoint via RollbackTo,
// truncating any after-commit callbacks registered since ntx began. Calling Rollback after
// Commit or Rollback is a safe no-op returning nil.
func (ntx *NestedTx) Rollback(ctx context.Context) error {
	if ntx == nil || ntx.parent == nil {
		return nil
	}
	if !ntx.done.CompareAndSwap(false, true) {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	return ntx.parent.RollbackTo(ctx, ntx.name)
}

func (tx *Tx) prepareSavepointIdent(name string) (string, error) {
	if !tx.dialect.Capabilities().SupportsSavepoints {
		return "", &Error{
			Kind:      KindUnsupported,
			Operation: "savepoint",
			Dialect:   tx.dialect.Name(),
			Message:   "savepoints are not supported by dialect",
			Sentinel:  ErrUnsupportedFeature,
		}
	}
	if err := ValidateSimpleIdent(name); err != nil {
		return "", &Error{
			Kind:      KindConfig,
			Operation: "savepoint",
			Dialect:   tx.dialect.Name(),
			Message:   "invalid savepoint identifier",
			Sentinel:  ErrInvalidIdentifier,
			Cause:     err,
		}
	}
	return tx.dialect.QuoteIdent(name)
}

func (tx *Tx) emitOp(op OperationType, start time.Time, argCount int, rowsAffected int64, ctx context.Context, err error) {
	if tx.settings.observer == nil {
		return
	}
	dur := time.Since(start)
	ev := OperationEvent{
		Operation:      op,
		Dialect:        tx.dialect.Name(),
		RedactedTarget: tx.settings.redactedTarget,
		Duration:       dur,
		Slow:           tx.settings.slowThreshold > 0 && dur >= tx.settings.slowThreshold,
		ArgCount:       argCount,
		RowsAffected:   rowsAffected,
		Canceled:       errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)),
		Uncertain:      IsUncertainOutcome(err),
		ErrorKind:      ClassifyKind(err),
		Err:            err,
		PoolStats:      snapshotPoolStats(tx.poolRef),
	}
	safeEmitOperation(tx.settings.observer, ev)
}

// WithTx executes fn inside a scoped SQL transaction started from starter (*DB or *Conn):
//   - All statements executed on the *Tx argument stay on the single transaction connection.
//   - If fn returns an error, Rollback() is called; if Rollback() also fails, both errors
//     are preserved via errors.Join so errors.Is/errors.As inspect either error.
//   - If fn panics, Rollback() is attempted and the original panic value is re-raised.
//   - If fn succeeds, Commit(ctx) is called; ambiguous commit failures return ErrUncertainCommit.
//   - WithTx NEVER retries automatically.
func WithTx(ctx context.Context, starter TxStarter, opts TxOptions, fn func(tx *Tx) error) error {
	_, err := WithTxValue(ctx, starter, opts, func(tx *Tx) (struct{}, error) {
		return struct{}{}, fn(tx)
	})
	return err
}

// WithTxValue is the generic value-returning counterpart to WithTx.
func WithTxValue[T any](ctx context.Context, starter TxStarter, opts TxOptions, fn func(tx *Tx) (T, error)) (zero T, err error) {
	if starter == nil {
		return zero, &Error{Kind: KindConfig, Operation: "with_tx", Message: "TxStarter must not be nil"}
	}
	if fn == nil {
		return zero, &Error{Kind: KindConfig, Operation: "with_tx", Dialect: starter.Dialect().Name(), Message: "transaction callback fn must not be nil"}
	}

	tx, err := starter.BeginTx(ctx, opts)
	if err != nil {
		return zero, err
	}

	panicked := true
	defer func() {
		if panicked {
			_ = tx.Rollback()
		}
	}()

	val, fnErr := fn(tx)
	panicked = false
	if fnErr != nil {
		rbErr := tx.Rollback()
		if rbErr != nil {
			return zero, errors.Join(fnErr, rbErr)
		}
		return zero, fnErr
	}

	if commitErr := tx.Commit(ctx); commitErr != nil {
		return zero, commitErr
	}
	return val, nil
}

// RetryPolicy configures opt-in bounded retries for transient serialization/deadlock aborts.
type RetryPolicy struct {
	// MaxAttempts bounds total executions (including the initial attempt). Must be in [1, 16].
	MaxAttempts int

	// BaseBackoff and MaxBackoff control jittered exponential backoff between attempts.
	BaseBackoff time.Duration
	MaxBackoff  time.Duration

	// MaxElapsed bounds total wall-clock time across all attempts (0 relies on ctx deadline).
	MaxElapsed time.Duration

	// IdempotentCallbackConfirmed MUST be set to true by the caller to acknowledge that
	// fn has no unguarded external side effects (such as sending emails or charging cards)
	// and can safely re-run from scratch after a database deadlock/serialization rollback.
	IdempotentCallbackConfirmed bool
}

// WithRetryTx executes fn via WithTxValue and retries ONLY definite database deadlock
// (KindDeadlock) or serialization (KindSerialization) aborts within bounded RetryPolicy limits.
// Uncertain outcomes (ErrUncertainCommit / ErrUncertainExec), constraint errors, and
// application errors are NEVER retried.
func WithRetryTx[T any](ctx context.Context, starter TxStarter, policy RetryPolicy, opts TxOptions, fn func(tx *Tx) (T, error)) (T, error) {
	var zero T
	if !policy.IdempotentCallbackConfirmed {
		return zero, &Error{
			Kind:      KindConfig,
			Operation: "with_retry_tx",
			Message:   "RetryPolicy.IdempotentCallbackConfirmed must be true to opt into transaction retries",
		}
	}
	if policy.MaxAttempts < 1 || policy.MaxAttempts > 16 {
		return zero, &Error{
			Kind:      KindConfig,
			Operation: "with_retry_tx",
			Message:   fmt.Sprintf("RetryPolicy.MaxAttempts (%d) must be in [1, 16]", policy.MaxAttempts),
		}
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if policy.MaxElapsed > 0 {
		runCtx, cancel = context.WithTimeout(ctx, policy.MaxElapsed)
		defer cancel()
	}

	base := policy.BaseBackoff
	if base <= 0 {
		base = 10 * time.Millisecond
	}
	maxWait := policy.MaxBackoff
	if maxWait <= 0 {
		maxWait = 250 * time.Millisecond
	}

	var lastErr error
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		if err := runCtx.Err(); err != nil {
			if lastErr != nil {
				return zero, errors.Join(lastErr, err)
			}
			return zero, err
		}

		res, err := WithTxValue(runCtx, starter, opts, fn)
		if err == nil {
			return res, nil
		}
		lastErr = err

		// NEVER retry uncertain outcomes or non-transient errors!
		if !IsTransientConflict(err) || attempt == policy.MaxAttempts {
			return zero, err
		}

		backoff := base << min(attempt-1, 8)
		if backoff > maxWait {
			backoff = maxWait
		}
		jittered := jitterDuration(backoff)
		timer := time.NewTimer(jittered)
		select {
		case <-runCtx.Done():
			timer.Stop()
			return zero, errors.Join(lastErr, runCtx.Err())
		case <-timer.C:
		}
	}
	return zero, lastErr
}

func jitterDuration(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return d / 2
	}
	half := uint64(d) / 2
	if half == 0 {
		return d
	}
	return time.Duration(half + (binary.LittleEndian.Uint64(b[:]) % half))
}
