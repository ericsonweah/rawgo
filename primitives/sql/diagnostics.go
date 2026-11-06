package rawsql

import (
	"database/sql"
	"time"
)

// OperationType is a bounded, low-cardinality label identifying the persistence
// operation kind for metrics and diagnostic observers (preventing unbounded SQL
// string cardinality in telemetry systems).
type OperationType string

const (
	OpConnect     OperationType = "connect"
	OpPing        OperationType = "ping"
	OpAcquireConn OperationType = "acquire_conn"
	OpPrepare     OperationType = "prepare"
	OpExec        OperationType = "exec"
	OpExecBatch   OperationType = "exec_batch"
	OpQuery       OperationType = "query"
	OpBeginTx     OperationType = "begin_tx"
	OpCommitTx    OperationType = "commit_tx"
	OpRollbackTx  OperationType = "rollback_tx"
	OpSavepoint   OperationType = "savepoint"
	OpMigrate     OperationType = "migrate"
)

// OperationEvent reports redacted, bounded diagnostic telemetry for a completed
// SQL operation. Query argument values and unredacted DSNs are NEVER included.
type OperationEvent struct {
	Operation      OperationType
	Dialect        string
	RedactedTarget string
	Duration       time.Duration
	Slow           bool
	ArgCount       int
	RowsAffected   int64
	Canceled       bool
	Uncertain      bool
	ErrorKind      ErrorKind
	Err            error
	PoolStats      PoolSnapshot
}

// MigrationEvent reports progress and failure diagnostics for schema evolution steps.
type MigrationEvent struct {
	Action         string // "lock_acquired", "apply_start", "statement_applied", "apply_done", "rollback_done", "failed"
	Version        string
	Name           string
	StatementIndex int
	TotalStmts     int
	Duration       time.Duration
	Err            error
}

// PoolSnapshot exposes bounded database/sql connection pool pressure metrics.
type PoolSnapshot struct {
	MaxOpenConnections int
	OpenConnections    int
	InUse              int
	Idle               int
	WaitCount          int64
	WaitDuration       time.Duration
	MaxIdleClosed      int64
	MaxIdleTimeClosed  int64
	MaxLifetimeClosed  int64
}

func snapshotPoolStats(db *sql.DB) PoolSnapshot {
	if db == nil {
		return PoolSnapshot{}
	}
	st := db.Stats()
	return PoolSnapshot{
		MaxOpenConnections: st.MaxOpenConnections,
		OpenConnections:    st.OpenConnections,
		InUse:              st.InUse,
		Idle:               st.Idle,
		WaitCount:          st.WaitCount,
		WaitDuration:       st.WaitDuration,
		MaxIdleClosed:      st.MaxIdleClosed,
		MaxIdleTimeClosed:  st.MaxIdleTimeClosed,
		MaxLifetimeClosed:  st.MaxLifetimeClosed,
	}
}

// Observer receives optional diagnostic callbacks from rawgo-sql without coupling
// rawgo-sql to any logging, metrics, events, or tracing primitive.
//
// Concurrency & Overhead Contract:
//   - OnOperation and OnMigration are invoked synchronously on the caller's goroutine
//     immediately after the operation finishes; implementations MUST be concurrency-safe
//     and non-blocking (avoiding slow I/O inside callbacks).
//   - Any panic raised inside an Observer callback is recovered and discarded so faulty
//     diagnostics never abort or corrupt application persistence transactions.
type Observer interface {
	OnOperation(ev OperationEvent)
	OnMigration(ev MigrationEvent)
}

// ObserverFuncs adapts plain functions to the Observer interface.
type ObserverFuncs struct {
	OperationFunc func(ev OperationEvent)
	MigrationFunc func(ev MigrationEvent)
}

func (f ObserverFuncs) OnOperation(ev OperationEvent) {
	if f.OperationFunc != nil {
		f.OperationFunc(ev)
	}
}

func (f ObserverFuncs) OnMigration(ev MigrationEvent) {
	if f.MigrationFunc != nil {
		f.MigrationFunc(ev)
	}
}

func safeEmitOperation(obs Observer, ev OperationEvent) {
	if obs == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	obs.OnOperation(ev)
}

func safeEmitMigration(obs Observer, ev MigrationEvent) {
	if obs == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	obs.OnMigration(ev)
}
