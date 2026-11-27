package rawmongo

import (
	"context"
	"strings"
	"sync/atomic"
	"time"
)

// CommandEvent describes a MongoDB wire command execution lifecycle event.
// Sensitive commands (authenticate, saslStart, saslContinue, createUser, updateUser)
// automatically have their Command and Reply BSON bodies redacted before delivery.
type CommandEvent struct {
	CommandName    string
	Database       string
	RequestID      int32
	ConnectionID   uint64
	ConnectionAddr string
	Duration       time.Duration
	Command        Raw
	Reply          Raw
	Error          error
	Redacted       bool
}

// CommandMonitor receives structured callbacks for command start, success, and failure.
type CommandMonitor struct {
	Started   func(ctx context.Context, evt CommandEvent)
	Succeeded func(ctx context.Context, evt CommandEvent)
	Failed    func(ctx context.Context, evt CommandEvent)
}

// PoolEventType identifies a connection pool lifecycle transition.
type PoolEventType string

const (
	PoolCreated           PoolEventType = "ConnectionPoolCreated"
	PoolCleared           PoolEventType = "ConnectionPoolCleared"
	PoolClosed            PoolEventType = "ConnectionPoolClosed"
	ConnectionCreated     PoolEventType = "ConnectionCreated"
	ConnectionReady       PoolEventType = "ConnectionReady"
	ConnectionClosed      PoolEventType = "ConnectionClosed"
	ConnectionCheckedOut  PoolEventType = "ConnectionCheckedOut"
	ConnectionCheckedIn   PoolEventType = "ConnectionCheckedIn"
	ConnectionCheckoutErr PoolEventType = "ConnectionCheckOutFailed"
)

// PoolEvent describes a connection pool event for observability.
type PoolEvent struct {
	Type         PoolEventType
	Address      string
	ConnectionID uint64
	Reason       string
	Duration     time.Duration
}

// PoolMonitor receives connection pool lifecycle events.
type PoolMonitor struct {
	Event func(evt PoolEvent)
}

// PoolStats reports live and cumulative metrics for a server connection pool.
type PoolStats struct {
	Address            string `json:"address"`
	TotalConnections   int    `json:"total_connections"`
	IdleConnections    int    `json:"idle_connections"`
	InUseConnections   int    `json:"in_use_connections"`
	MaxPoolSize        int    `json:"max_pool_size"`
	Generation         uint64 `json:"generation"`
	CreatedTotal       uint64 `json:"created_total"`
	ClosedTotal        uint64 `json:"closed_total"`
	CheckedOutTotal    uint64 `json:"checked_out_total"`
	WaitCountTotal     uint64 `json:"wait_count_total"`
	WaitDurationNs     int64  `json:"wait_duration_ns"`
	PoolExhaustedTotal uint64 `json:"pool_exhausted_total"`
}

// ClientMetricsSnapshot provides a point-in-time view of Client command, retry,
// transaction, and connection-pool metrics.
type ClientMetricsSnapshot struct {
	CommandsStarted        uint64      `json:"commands_started"`
	CommandsSucceeded      uint64      `json:"commands_succeeded"`
	CommandsFailed         uint64      `json:"commands_failed"`
	SlowQueries            uint64      `json:"slow_queries"`
	RetriesTotal           uint64      `json:"retries_total"`
	TransactionsStarted    uint64      `json:"transactions_started"`
	TransactionsCommitted  uint64      `json:"transactions_committed"`
	TransactionsAborted    uint64      `json:"transactions_aborted"`
	TotalCommandDurationNs int64       `json:"total_command_duration_ns"`
	Pools                  []PoolStats `json:"pools"`
}

type clientMetrics struct {
	commandsStarted        atomic.Uint64
	commandsSucceeded      atomic.Uint64
	commandsFailed         atomic.Uint64
	slowQueries            atomic.Uint64
	retriesTotal           atomic.Uint64
	transactionsStarted    atomic.Uint64
	transactionsCommitted  atomic.Uint64
	transactionsAborted    atomic.Uint64
	totalCommandDurationNs atomic.Int64
}

var redactedPlaceholderRaw = func() Raw {
	b, _ := Marshal(D{{Key: "REDACTED", Value: true}})
	return Raw(b)
}()

// isSensitiveCommand reports whether cmdName must have its command and reply bodies redacted
// per the MongoDB Command Monitoring specification.
func isSensitiveCommand(cmdName string, cmdBody Raw) bool {
	switch strings.ToLower(cmdName) {
	case "authenticate", "saslstart", "saslcontinue", "getnonce",
		"createuser", "updateuser", "copydbgetnonce", "copydbsaslstart", "copydb":
		return true
	case "hello", "ismaster":
		if _, err := cmdBody.Lookup("speculativeAuthenticate"); err == nil {
			return true
		}
		return false
	default:
		return false
	}
}
