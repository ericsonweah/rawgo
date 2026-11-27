package rawmongo

import (
	"context"
	"errors"
	"sync"
	"time"
)

// TransactionState represents the lifecycle state of a Session's multi-document transaction.
type TransactionState string

const (
	TxnNone       TransactionState = "none"
	TxnStarting   TransactionState = "starting"
	TxnInProgress TransactionState = "in_progress"
	TxnCommitted  TransactionState = "committed"
	TxnAborted    TransactionState = "aborted"
)

type serverSession struct {
	id         UUID
	lsid       D
	txnNumber  int64
	lastUsedAt time.Time
	dirty      bool
}

type sessionPool struct {
	mu       sync.Mutex
	sessions []*serverSession
}

func newSessionPool() *sessionPool {
	return &sessionPool{}
}

func (sp *sessionPool) acquire(timeoutMin int) (*serverSession, error) {
	if timeoutMin <= 0 {
		timeoutMin = 30
	}
	now := time.Now()
	maxAge := time.Duration(timeoutMin-1) * time.Minute
	if maxAge <= 0 {
		maxAge = time.Minute
	}

	sp.mu.Lock()
	for len(sp.sessions) > 0 {
		idx := len(sp.sessions) - 1
		cand := sp.sessions[idx]
		sp.sessions = sp.sessions[:idx]
		if !cand.dirty && now.Sub(cand.lastUsedAt) < maxAge {
			sp.mu.Unlock()
			cand.lastUsedAt = now
			return cand, nil
		}
	}
	sp.mu.Unlock()

	u, err := NewUUIDV4()
	if err != nil {
		return nil, err
	}
	return &serverSession{
		id:         u,
		lsid:       D{{Key: "id", Value: u.Binary()}},
		lastUsedAt: now,
	}, nil
}

func (sp *sessionPool) release(ss *serverSession) {
	if ss == nil || ss.dirty {
		return
	}
	ss.lastUsedAt = time.Now()
	sp.mu.Lock()
	sp.sessions = append(sp.sessions, ss)
	sp.mu.Unlock()
}

func (sp *sessionPool) drainIDs() A {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if len(sp.sessions) == 0 {
		return nil
	}
	out := make(A, len(sp.sessions))
	for i, s := range sp.sessions {
		out[i] = s.lsid
	}
	sp.sessions = nil
	return out
}

// SessionOptions configures a logical client Session.
type SessionOptions struct {
	CausalConsistency     *bool
	DefaultReadConcern    *ReadConcern
	DefaultWriteConcern   *WriteConcern
	DefaultReadPreference *ReadPreference
	DefaultMaxCommitTime  *time.Duration
}

// TransactionOptions configures a single multi-document transaction.
type TransactionOptions struct {
	ReadConcern    *ReadConcern
	WriteConcern   *WriteConcern
	ReadPreference *ReadPreference
	MaxCommitTime  *time.Duration
}

// Session represents a MongoDB logical client session supporting causal consistency,
// retryable writes, and multi-document ACID transactions.
type Session struct {
	client *Client
	opts   SessionOptions

	mu              sync.Mutex
	ss              *serverSession
	ended           bool
	causal          bool
	operationTime   Timestamp
	clusterTime     Raw
	txnState         TransactionState
	txnOpts          TransactionOptions
	pinnedServerAddr string
	afterCommitHooks []func()
}

type sessionCtxKey struct{}

// SessionContext embeds a context.Context and carries a bound *Session.
type SessionContext struct {
	context.Context
	session *Session
}

// Session returns the *Session bound to sc.
func (sc SessionContext) Session() *Session {
	return sc.session
}

// WithSession binds sess to ctx and returns a SessionContext.
func WithSession(ctx context.Context, sess *Session) SessionContext {
	if ctx == nil {
		ctx = context.Background()
	}
	return SessionContext{
		Context: context.WithValue(ctx, sessionCtxKey{}, sess),
		session: sess,
	}
}

// SessionFromContext extracts the *Session bound to ctx, or nil if none is bound.
func SessionFromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	if sc, ok := ctx.(SessionContext); ok && sc.session != nil {
		return sc.session
	}
	if s, ok := ctx.Value(sessionCtxKey{}).(*Session); ok {
		return s
	}
	return nil
}

// ID returns the 16-byte logical session UUID.
func (s *Session) ID() UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ss == nil {
		return UUID{}
	}
	return s.ss.id
}

// LSID returns the BSON `{id: Binary(0x04, uuid)}` document for this session.
func (s *Session) LSID() D {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ss == nil {
		return nil
	}
	return s.ss.lsid
}

// TransactionState returns the current state of any multi-document transaction on s.
func (s *Session) TransactionState() TransactionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.txnState
}

// InTransaction reports whether a multi-document transaction is currently starting or in progress.
func (s *Session) InTransaction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.txnState == TxnStarting || s.txnState == TxnInProgress
}

// OperationTime returns the highest causal operation timestamp observed by this session.
func (s *Session) OperationTime() Timestamp {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.operationTime
}

// AdvanceOperationTime advances the session's operationTime if ts is newer.
func (s *Session) AdvanceOperationTime(ts Timestamp) {
	s.mu.Lock()
	if ts.Compare(s.operationTime) > 0 {
		s.operationTime = ts
	}
	s.mu.Unlock()
}

// ClusterTime returns the highest $clusterTime document observed by this session.
func (s *Session) ClusterTime() Raw {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clusterTime
}

// AdvanceClusterTime updates the session's $clusterTime if ct has a newer clusterTime timestamp.
func (s *Session) AdvanceClusterTime(ct Raw) {
	if len(ct) == 0 {
		return
	}
	newTS, ok := extractClusterTimestamp(ct)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clusterTime) == 0 {
		s.clusterTime = ct.Clone()
		return
	}
	if curTS, ok := extractClusterTimestamp(s.clusterTime); !ok || newTS.Compare(curTS) > 0 {
		s.clusterTime = ct.Clone()
	}
}

func extractClusterTimestamp(ct Raw) (Timestamp, bool) {
	rv, err := ct.Lookup("clusterTime")
	if err != nil || rv.Type != TypeTimestamp {
		return Timestamp{}, false
	}
	ts, err := rv.Timestamp()
	if err != nil {
		return Timestamp{}, false
	}
	return ts, true
}

// OnAfterCommit registers a callback fn to execute strictly once after the active
// transaction on s is durably committed. Callbacks are discarded if the transaction
// is aborted, rolled back, ended without commit, or retried after a transient error.
func (s *Session) OnAfterCommit(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if s.txnState == TxnStarting || s.txnState == TxnInProgress {
		s.afterCommitHooks = append(s.afterCommitHooks, fn)
	}
}

// StartTransaction begins a new multi-document transaction on the session.
func (s *Session) StartTransaction(opts ...TransactionOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return ErrSessionEnded
	}
	if s.txnState == TxnStarting || s.txnState == TxnInProgress {
		return ErrTransactionInvalidState
	}

	var resolved TransactionOptions
	if s.opts.DefaultReadConcern != nil {
		rc := *s.opts.DefaultReadConcern
		resolved.ReadConcern = &rc
	}
	if s.opts.DefaultWriteConcern != nil {
		wc := *s.opts.DefaultWriteConcern
		resolved.WriteConcern = &wc
	}
	if s.opts.DefaultReadPreference != nil {
		rp := *s.opts.DefaultReadPreference
		resolved.ReadPreference = &rp
	}
	if s.opts.DefaultMaxCommitTime != nil {
		mc := *s.opts.DefaultMaxCommitTime
		resolved.MaxCommitTime = &mc
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.ReadConcern != nil {
			resolved.ReadConcern = o.ReadConcern
		}
		if o.WriteConcern != nil {
			resolved.WriteConcern = o.WriteConcern
		}
		if o.ReadPreference != nil {
			resolved.ReadPreference = o.ReadPreference
		}
		if o.MaxCommitTime != nil {
			resolved.MaxCommitTime = o.MaxCommitTime
		}
	}
	if resolved.WriteConcern != nil && !resolved.WriteConcern.IsAcknowledged() {
		return ErrInvalidWriteConcern
	}

	s.ss.txnNumber++
	s.txnState = TxnStarting
	s.txnOpts = resolved
	s.pinnedServerAddr = ""
	s.afterCommitHooks = nil
	if s.client != nil {
		s.client.metrics.transactionsStarted.Add(1)
	}
	return nil
}

// CommitTransaction commits the active multi-document transaction on the session.
func (s *Session) CommitTransaction(ctx context.Context) error {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	switch s.txnState {
	case TxnNone, TxnAborted:
		s.mu.Unlock()
		return ErrTransactionInvalidState
	case TxnStarting:
		// Empty transaction with zero operations sent to server transitions directly to committed.
		s.txnState = TxnCommitted
		hooks := s.afterCommitHooks
		s.afterCommitHooks = nil
		s.mu.Unlock()
		if s.client != nil {
			s.client.metrics.transactionsCommitted.Add(1)
		}
		for _, fn := range hooks {
			fn()
		}
		return nil
	case TxnInProgress, TxnCommitted:
	}

	txnNum := s.ss.txnNumber
	lsid := s.ss.lsid
	txnOpts := s.txnOpts
	s.mu.Unlock()

	cmd := D{
		{Key: "commitTransaction", Value: int32(1)},
		{Key: "lsid", Value: lsid},
		{Key: "txnNumber", Value: txnNum},
		{Key: "autocommit", Value: false},
	}
	if txnOpts.WriteConcern != nil {
		if wcDoc, ok := txnOpts.WriteConcern.ToBSON(); ok {
			cmd = append(cmd, E{Key: "writeConcern", Value: wcDoc})
		}
	} else if wcDoc, ok := s.client.opts.WriteConcern.ToBSON(); ok {
		cmd = append(cmd, E{Key: "writeConcern", Value: wcDoc})
	}
	if txnOpts.MaxCommitTime != nil && *txnOpts.MaxCommitTime > 0 {
		cmd = append(cmd, E{Key: "maxTimeMS", Value: int64(*txnOpts.MaxCommitTime / time.Millisecond)})
	}

	_, err := s.client.executeRawAdminCommand(ctx, cmd, true)
	var hooks []func()
	s.mu.Lock()
	if err == nil {
		s.txnState = TxnCommitted
		hooks = s.afterCommitHooks
		s.afterCommitHooks = nil
	} else if hasUnknownCommitResultLabel(err) {
		// Allow CommitTransaction retry per MongoDB Transactions specification while keeping hooks pending.
		s.txnState = TxnCommitted
	} else {
		// Non-retryable or transient-abort commit failure: never execute after-commit hooks.
		s.txnState = TxnAborted
		s.afterCommitHooks = nil
	}
	s.mu.Unlock()
	if err == nil {
		if s.client != nil {
			s.client.metrics.transactionsCommitted.Add(1)
		}
		for _, fn := range hooks {
			fn()
		}
	}
	return err
}

// AbortTransaction aborts the active multi-document transaction on the session.
func (s *Session) AbortTransaction(ctx context.Context) error {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	switch s.txnState {
	case TxnNone, TxnCommitted, TxnAborted:
		s.mu.Unlock()
		return ErrTransactionInvalidState
	case TxnStarting:
		s.txnState = TxnAborted
		s.afterCommitHooks = nil
		s.mu.Unlock()
		if s.client != nil {
			s.client.metrics.transactionsAborted.Add(1)
		}
		return nil
	case TxnInProgress:
	}

	txnNum := s.ss.txnNumber
	lsid := s.ss.lsid
	txnOpts := s.txnOpts
	s.txnState = TxnAborted
	s.afterCommitHooks = nil
	s.mu.Unlock()

	cmd := D{
		{Key: "abortTransaction", Value: int32(1)},
		{Key: "lsid", Value: lsid},
		{Key: "txnNumber", Value: txnNum},
		{Key: "autocommit", Value: false},
	}
	if txnOpts.WriteConcern != nil {
		if wcDoc, ok := txnOpts.WriteConcern.ToBSON(); ok {
			cmd = append(cmd, E{Key: "writeConcern", Value: wcDoc})
		}
	}
	_, err := s.client.executeRawAdminCommand(ctx, cmd, true)
	if s.client != nil {
		s.client.metrics.transactionsAborted.Add(1)
	}
	return err
}

// WithTransaction executes fn inside a multi-document transaction, automatically retrying
// on TransientTransactionError and retrying CommitTransaction on UnknownTransactionCommitResult
// per the MongoDB Transactions specification.
func (s *Session) WithTransaction(
	ctx context.Context,
	fn func(sessCtx SessionContext) (any, error),
	opts ...TransactionOptions,
) (any, error) {
	const retryTimeout = 120 * time.Second
	start := time.Now()
	sessCtx := WithSession(ctx, s)

	for {
		if err := s.StartTransaction(opts...); err != nil {
			return nil, err
		}

		res, fnErr := fn(sessCtx)
		if fnErr != nil {
			if s.InTransaction() {
				_ = s.AbortTransaction(ctx)
			} else {
				s.mu.Lock()
				s.afterCommitHooks = nil
				s.mu.Unlock()
			}
			if hasTransientTransactionLabel(fnErr) && time.Since(start) < retryTimeout && ctx.Err() == nil {
				if s.client != nil {
					s.client.metrics.retriesTotal.Add(1)
				}
				continue
			}
			return nil, fnErr
		}

		// If the callback manually committed or aborted the transaction, return immediately.
		state := s.TransactionState()
		if state == TxnNone || state == TxnCommitted || state == TxnAborted {
			return res, nil
		}

		commitLoop:
		for {
			commitErr := s.CommitTransaction(ctx)
			if commitErr == nil {
				return res, nil
			}
			if hasUnknownCommitResultLabel(commitErr) && time.Since(start) < retryTimeout && ctx.Err() == nil {
				if s.client != nil {
					s.client.metrics.retriesTotal.Add(1)
				}
				continue commitLoop
			}
			if hasTransientTransactionLabel(commitErr) && time.Since(start) < retryTimeout && ctx.Err() == nil {
				if s.client != nil {
					s.client.metrics.retriesTotal.Add(1)
				}
				break commitLoop // retry whole transaction
			}
			s.mu.Lock()
			s.afterCommitHooks = nil
			s.mu.Unlock()
			return nil, commitErr
		}
	}
}

func hasTransientTransactionLabel(err error) bool {
	var se *ServerError
	if errors.As(err, &se) && se.HasErrorLabel("TransientTransactionError") {
		return true
	}
	var bwe *BulkWriteException
	if errors.As(err, &bwe) && bwe.HasErrorLabel("TransientTransactionError") {
		return true
	}
	return false
}

func hasUnknownCommitResultLabel(err error) bool {
	var se *ServerError
	if errors.As(err, &se) {
		if se.IsMaxTimeMSExpired() {
			return false
		}
		if se.HasErrorLabel("UnknownTransactionCommitResult") || se.IsRetryableWriteError() {
			return true
		}
	}
	return false
}

// IsMaxTimeMSExpired reports whether e is a MaxTimeMSExpired error (code 50).
func (e *ServerError) IsMaxTimeMSExpired() bool {
	return e.Code == 50
}

// EndSession aborts any in-progress transaction and returns the underlying logical
// serverSession to the client pool.
func (s *Session) EndSession(ctx context.Context) {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	inProg := s.txnState == TxnInProgress
	s.mu.Unlock()

	if inProg {
		_ = s.AbortTransaction(ctx)
	}

	s.mu.Lock()
	s.ended = true
	s.afterCommitHooks = nil
	ss := s.ss
	s.ss = nil
	s.mu.Unlock()

	if s.client != nil && ss != nil {
		s.client.sessions.release(ss)
	}
}
