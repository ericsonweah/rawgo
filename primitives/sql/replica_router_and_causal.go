package rawsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultReplicaFailureThreshold is the default number of consecutive replica query
	// failures required to trip that replica's circuit breaker into the open state.
	DefaultReplicaFailureThreshold = 3

	// DefaultReplicaCooldown is the default duration an unhealthy replica's circuit remains
	// open before allowing a half-open recovery probe.
	DefaultReplicaCooldown = 5 * time.Second

	maxNormalizedWRRSlots = 256
)

// CausalToken is a monotonically increasing causal write watermark (such as a logical sequence
// number or PostgreSQL 64-bit WAL LSN) used to enforce strict Read-Your-Writes consistency
// across asynchronous read replicas.
type CausalToken = uint64

type forcePrimaryCtxKey struct{}
type causalTokenCtxKey struct{}

// WithForcePrimary returns a derived Context instructing *ReplicaRouter to route all read
// Query operations to the Primary database handle.
func WithForcePrimary(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, forcePrimaryCtxKey{}, true)
}

// IsForcePrimary reports whether WithForcePrimary was enabled on ctx.
func IsForcePrimary(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(forcePrimaryCtxKey{}).(bool)
	return ok && v
}

// WithCausalToken attaches a monotonic CausalToken watermark to ctx. When passed to
// ReplicaRouter.Query, only healthy replicas whose AppliedToken >= token are eligible;
// if no replica has caught up yet, ReplicaRouter transparently falls back to Primary
// to guarantee strict Read-Your-Writes consistency with zero stale reads.
func WithCausalToken(ctx context.Context, token CausalToken) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if prev, ok := CausalTokenFromContext(ctx); ok && prev >= token {
		return ctx
	}
	return context.WithValue(ctx, causalTokenCtxKey{}, token)
}

// CausalTokenFromContext extracts the active CausalToken from ctx, if present.
func CausalTokenFromContext(ctx context.Context) (CausalToken, bool) {
	if ctx == nil {
		return 0, false
	}
	tok, ok := ctx.Value(causalTokenCtxKey{}).(uint64)
	return tok, ok
}

// ReplicaEndpoint configures a single read-replica pool in ReplicaRouterConfig.
type ReplicaEndpoint struct {
	// Name uniquely identifies this replica for UpdateReplicaToken and Snapshot diagnostics.
	Name string
	// DB is the replica's *DB connection pool. Must share the Primary's Dialect.
	DB *DB
	// Weight controls proportional read routing share (>= 1; values <= 0 default to 1).
	Weight int
	// AppliedLSN sets the replica's initial causal watermark / applied WAL LSN.
	AppliedLSN uint64
}

// ReplicaRouterConfig configures a causal Read-Your-Writes Primary/Replica router.
type ReplicaRouterConfig struct {
	// Primary is the read-write primary *DB handle. Required.
	Primary *DB

	// Replicas lists 1..N read-only replica endpoints. Required.
	Replicas []ReplicaEndpoint

	// FailureThreshold sets consecutive replica query errors before tripping its circuit breaker
	// (<= 0 defaults to DefaultReplicaFailureThreshold = 3).
	FailureThreshold int

	// Cooldown sets how long an open replica circuit suppresses traffic before permitting a
	// single half-open recovery probe (<= 0 defaults to DefaultReplicaCooldown = 5s).
	Cooldown time.Duration

	// FallbackOnReplicaError, when true, retries a failed idempotent replica read Query once
	// on Primary after recording the replica failure.
	FallbackOnReplicaError bool

	// InitialPrimaryToken optionally seeds the primary write watermark (raised to at least the
	// maximum initial AppliedLSN across configured replicas).
	InitialPrimaryToken uint64

	// NowFunc optionally overrides time.Now for deterministic circuit-breaker testing.
	NowFunc func() time.Time
}

// ReplicaCircuitState describes a replica endpoint's current circuit-breaker health state.
type ReplicaCircuitState string

const (
	ReplicaCircuitClosed   ReplicaCircuitState = "closed"
	ReplicaCircuitOpen     ReplicaCircuitState = "open"
	ReplicaCircuitHalfOpen ReplicaCircuitState = "half_open"
)

// ReplicaEndpointSnapshot reports point-in-time health, causal lag, and traffic counters for one replica.
type ReplicaEndpointSnapshot struct {
	Name                string
	RedactedTarget      string
	Weight              int
	Healthy             bool
	CircuitState        ReplicaCircuitState
	AppliedToken        uint64
	LagTokens           uint64
	InFlight            int64
	ConsecutiveFailures int64
	RoutedQueries       uint64
	FailedQueries       uint64
	CircuitTrips        uint64
	CooldownRemaining   time.Duration
}

// ReplicaRouterSnapshot exposes point-in-time routing, fallback, causal watermark, and circuit-breaker diagnostics.
type ReplicaRouterSnapshot struct {
	PrimaryRedactedTarget  string
	LastPrimaryWriteToken  uint64
	PrimaryExecCount       uint64
	PrimaryTxCount         uint64
	PrimaryQueryCount      uint64
	ReplicaQueryCount      uint64
	FallbackToPrimaryCount uint64
	CausalFallbackCount    uint64
	UnhealthyFallbackCount uint64
	ReplicaErrorRetryCount uint64
	ForcePrimaryQueryCount uint64
	Replicas               []ReplicaEndpointSnapshot
}

type replicaNode struct {
	name                string
	db                  *DB
	weight              int
	appliedToken        atomic.Uint64
	inFlight            atomic.Int64
	consecutiveFailures atomic.Int64
	openUntilUnixNano   atomic.Int64
	halfOpenProbeActive atomic.Bool
	routedQueries       atomic.Uint64
	failedQueries       atomic.Uint64
	circuitTrips        atomic.Uint64
}

// ReplicaRouter routes writes, transactions, locking selects, write CTEs, and causally un-caught-up
// reads to Primary while load-balancing eligible reads across healthy replicas using smooth weighted
// round-robin combined with lowest weighted in-flight load.
type ReplicaRouter struct {
	primary                *DB
	replicas               []*replicaNode
	byName                 map[string]*replicaNode
	wrrRing                []int
	rrCursor               atomic.Uint64
	failureThreshold       int
	cooldown               time.Duration
	fallbackOnReplicaError bool
	nowFn                  func() time.Time

	primaryToken           atomic.Uint64
	primaryExecCount       atomic.Uint64
	primaryTxCount         atomic.Uint64
	primaryQueryCount      atomic.Uint64
	replicaQueryCount      atomic.Uint64
	fallbackToPrimaryCount atomic.Uint64
	causalFallbackCount    atomic.Uint64
	unhealthyFallbackCount atomic.Uint64
	replicaErrorRetryCount atomic.Uint64
	forcePrimaryQueryCount atomic.Uint64

	closed atomic.Bool
}

var (
	_ Executor  = (*ReplicaRouter)(nil)
	_ TxStarter = (*ReplicaRouter)(nil)
)

// NewReplicaRouter validates cfg and constructs a concurrency-safe *ReplicaRouter.
// Zero background goroutines or network connections are started on construction.
func NewReplicaRouter(cfg ReplicaRouterConfig) (*ReplicaRouter, error) {
	if cfg.Primary == nil {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "new_replica_router",
			Message:   "ReplicaRouterConfig.Primary must not be nil",
		}
	}
	if len(cfg.Replicas) == 0 {
		return nil, &Error{
			Kind:      KindConfig,
			Operation: "new_replica_router",
			Dialect:   cfg.Primary.Dialect().Name(),
			Message:   "ReplicaRouterConfig.Replicas must contain at least one ReplicaEndpoint",
		}
	}

	primaryDialect := cfg.Primary.Dialect().Name()
	nodes := make([]*replicaNode, len(cfg.Replicas))
	byName := make(map[string]*replicaNode, len(cfg.Replicas))
	weights := make([]int, len(cfg.Replicas))
	maxInitToken := cfg.InitialPrimaryToken

	for i, ep := range cfg.Replicas {
		name := strings.TrimSpace(ep.Name)
		if name == "" {
			return nil, &Error{
				Kind:      KindConfig,
				Operation: "new_replica_router",
				Dialect:   primaryDialect,
				Message:   fmt.Sprintf("ReplicaEndpoint[%d].Name must not be empty", i),
			}
		}
		if _, dup := byName[name]; dup {
			return nil, &Error{
				Kind:      KindConfig,
				Operation: "new_replica_router",
				Dialect:   primaryDialect,
				Message:   fmt.Sprintf("duplicate ReplicaEndpoint name %q", name),
			}
		}
		if ep.DB == nil {
			return nil, &Error{
				Kind:      KindConfig,
				Operation: "new_replica_router",
				Dialect:   primaryDialect,
				Message:   fmt.Sprintf("ReplicaEndpoint %q DB must not be nil", name),
			}
		}
		if ep.DB.Dialect().Name() != primaryDialect {
			return nil, &Error{
				Kind:      KindConfig,
				Operation: "new_replica_router",
				Dialect:   primaryDialect,
				Message:   fmt.Sprintf("ReplicaEndpoint %q dialect %q does not match Primary dialect %q", name, ep.DB.Dialect().Name(), primaryDialect),
			}
		}
		w := ep.Weight
		if w <= 0 {
			w = 1
		}
		weights[i] = w
		if ep.AppliedLSN > maxInitToken {
			maxInitToken = ep.AppliedLSN
		}
		node := &replicaNode{
			name:   name,
			db:     ep.DB,
			weight: w,
		}
		node.appliedToken.Store(ep.AppliedLSN)
		nodes[i] = node
		byName[name] = node
	}

	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = DefaultReplicaFailureThreshold
	}
	cooldown := cfg.Cooldown
	if cooldown <= 0 {
		cooldown = DefaultReplicaCooldown
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	router := &ReplicaRouter{
		primary:                cfg.Primary,
		replicas:               nodes,
		byName:                 byName,
		wrrRing:                buildSmoothWRRRing(weights),
		failureThreshold:       threshold,
		cooldown:               cooldown,
		fallbackOnReplicaError: cfg.FallbackOnReplicaError,
		nowFn:                  nowFn,
	}
	router.primaryToken.Store(maxInitToken)
	return router, nil
}

// buildSmoothWRRRing precomputes Nginx-style smooth weighted round-robin replica indices
// normalized by GCD and bounded to maxNormalizedWRRSlots.
func buildSmoothWRRRing(rawWeights []int) []int {
	n := len(rawWeights)
	if n == 1 {
		return []int{0}
	}
	norm := make([]int, n)
	g := 0
	total := 0
	for i, w := range rawWeights {
		norm[i] = w
		g = gcdInt(g, w)
		total += w
	}
	if g > 1 {
		total = 0
		for i := range norm {
			norm[i] /= g
			total += norm[i]
		}
	}
	if total > maxNormalizedWRRSlots {
		scale := float64(maxNormalizedWRRSlots) / float64(total)
		total = 0
		for i, w := range norm {
			scaled := int(float64(w) * scale)
			if scaled < 1 {
				scaled = 1
			}
			norm[i] = scaled
			total += scaled
		}
	}

	ring := make([]int, total)
	current := make([]int, n)
	for slot := 0; slot < total; slot++ {
		bestIdx := 0
		for i := 0; i < n; i++ {
			current[i] += norm[i]
			if i == 0 || current[i] > current[bestIdx] {
				bestIdx = i
			}
		}
		current[bestIdx] -= total
		ring[slot] = bestIdx
	}
	return ring
}

func gcdInt(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// Dialect returns the Primary handle's SQL Dialect.
func (r *ReplicaRouter) Dialect() Dialect {
	return r.primary.Dialect()
}

// Primary returns the underlying Primary *DB handle.
func (r *ReplicaRouter) Primary() *DB {
	return r.primary
}

// Close marks the router closed so subsequent operations return ErrClosedHandle.
// It does not close the caller-supplied Primary or Replica *DB pools (use CloseAll to close all pools).
func (r *ReplicaRouter) Close() error {
	r.closed.Store(true)
	return nil
}

// CloseAll marks the router closed and closes Primary plus all configured Replica *DB handles.
func (r *ReplicaRouter) CloseAll() error {
	r.closed.Store(true)
	var errs []error
	if err := r.primary.Close(); err != nil {
		errs = append(errs, err)
	}
	for _, rep := range r.replicas {
		if err := rep.db.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// AdvancePrimaryToken atomically increments and returns the monotonic primary causal write token.
func (r *ReplicaRouter) AdvancePrimaryToken() CausalToken {
	return r.primaryToken.Add(1)
}

// AdvancePrimaryTokenTo monotonically advances the primary causal write token to at least token
// (for example, after observing a physical/logical PostgreSQL WAL LSN).
func (r *ReplicaRouter) AdvancePrimaryTokenTo(token CausalToken) CausalToken {
	for {
		cur := r.primaryToken.Load()
		if token <= cur {
			return cur
		}
		if r.primaryToken.CompareAndSwap(cur, token) {
			return token
		}
	}
}

// LastPrimaryWriteToken returns the latest monotonic causal write token recorded on Primary.
func (r *ReplicaRouter) LastPrimaryWriteToken() CausalToken {
	return r.primaryToken.Load()
}

// UpdateReplicaToken monotonically updates the named replica's applied causal watermark / LSN.
// If token exceeds LastPrimaryWriteToken, Primary's watermark is also raised to token so future
// AdvancePrimaryToken() calls stay strictly ahead of already-replicated state.
func (r *ReplicaRouter) UpdateReplicaToken(name string, token CausalToken) {
	node, ok := r.byName[strings.TrimSpace(name)]
	if !ok {
		return
	}
	for {
		cur := node.appliedToken.Load()
		if token <= cur {
			break
		}
		if node.appliedToken.CompareAndSwap(cur, token) {
			break
		}
	}
	r.AdvancePrimaryTokenTo(token)
}

// ReplicaToken returns the named replica's current AppliedToken watermark.
func (r *ReplicaRouter) ReplicaToken(name string) (CausalToken, bool) {
	node, ok := r.byName[strings.TrimSpace(name)]
	if !ok {
		return 0, false
	}
	return node.appliedToken.Load(), true
}

// Exec always routes DML/DDL execution to Primary and advances the monotonic primary write token on success.
func (r *ReplicaRouter) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if r.closed.Load() {
		return nil, ErrClosedHandle
	}
	r.primaryExecCount.Add(1)
	res, err := r.primary.Exec(ctx, query, args...)
	if err == nil {
		r.AdvancePrimaryToken()
	}
	return res, err
}

// BeginTx always starts transactions on Primary and registers an internal post-commit hook to
// advance the monotonic primary write token once Commit succeeds durably.
func (r *ReplicaRouter) BeginTx(ctx context.Context, opts TxOptions) (*Tx, error) {
	if r.closed.Load() {
		return nil, ErrClosedHandle
	}
	r.primaryTxCount.Add(1)
	tx, err := r.primary.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	tx.OnAfterCommit(func(context.Context) error {
		r.AdvancePrimaryToken()
		return nil
	})
	return tx, nil
}

// Query routes read-only SELECT queries to an eligible, healthy, causally caught-up replica
// while routing forced-primary contexts, locking reads (SELECT ... FOR UPDATE / FOR SHARE),
// write CTEs (WITH ... INSERT/UPDATE/DELETE), and RETURNING DML statements directly to Primary.
func (r *ReplicaRouter) Query(ctx context.Context, query string, args ...any) (*Rows, error) {
	if r.closed.Load() {
		return nil, ErrClosedHandle
	}
	if IsForcePrimary(ctx) || requiresPrimarySQL(query) {
		r.forcePrimaryQueryCount.Add(1)
		r.primaryQueryCount.Add(1)
		return r.primary.Query(ctx, query, args...)
	}

	minToken, hasCausal := CausalTokenFromContext(ctx)
	nowNano := r.nowFn().UnixNano()

	selected, isProbe, fallbackReason := r.selectReplica(nowNano, hasCausal, minToken)
	if selected == nil {
		r.fallbackToPrimaryCount.Add(1)
		if fallbackReason == fallbackCausalLag {
			r.causalFallbackCount.Add(1)
		} else {
			r.unhealthyFallbackCount.Add(1)
		}
		r.primaryQueryCount.Add(1)
		return r.primary.Query(ctx, query, args...)
	}

	selected.routedQueries.Add(1)
	selected.inFlight.Add(1)
	rows, err := selected.db.Query(ctx, query, args...)
	if err != nil {
		selected.inFlight.Add(-1)
		if shouldCountReplicaFailure(ctx, err) {
			r.recordReplicaFailure(selected, nowNano)
			if r.fallbackOnReplicaError && (ctx == nil || ctx.Err() == nil) {
				r.replicaErrorRetryCount.Add(1)
				r.fallbackToPrimaryCount.Add(1)
				r.primaryQueryCount.Add(1)
				return r.primary.Query(ctx, query, args...)
			}
		} else if isProbe {
			selected.halfOpenProbeActive.Store(false)
		}
		return nil, err
	}

	r.recordReplicaSuccess(selected)
	r.replicaQueryCount.Add(1)
	attachReplicaInFlightRelease(rows, selected)
	return rows, nil
}

type replicaFallbackReason uint8

const (
	fallbackNone replicaFallbackReason = iota
	fallbackCausalLag
	fallbackAllUnhealthy
)

func (r *ReplicaRouter) selectReplica(nowNano int64, hasCausal bool, minToken uint64) (*replicaNode, bool, replicaFallbackReason) {
	ringLen := len(r.wrrRing)
	start := int((r.rrCursor.Add(1) - 1) % uint64(ringLen))

	var (
		bestNode     *replicaNode
		bestInFlight int64
		bestWeight   int
		bestIsProbe  bool
		anyHealthy   bool
		seenBitmask  uint64
		seenMap      map[int]struct{}
	)
	if len(r.replicas) > 64 {
		seenMap = make(map[int]struct{}, len(r.replicas))
	}

	for step := 0; step < ringLen; step++ {
		repIdx := r.wrrRing[(start+step)%ringLen]
		if len(r.replicas) <= 64 {
			bit := uint64(1) << uint(repIdx)
			if seenBitmask&bit != 0 {
				continue
			}
			seenBitmask |= bit
		} else {
			if _, ok := seenMap[repIdx]; ok {
				continue
			}
			seenMap[repIdx] = struct{}{}
		}

		cand := r.replicas[repIdx]
		if cand.db == nil || cand.db.closed.Load() {
			continue
		}

		openUntil := cand.openUntilUnixNano.Load()
		candProbe := false
		if openUntil > 0 {
			if nowNano < openUntil {
				continue
			}
			// Cooldown elapsed: half-open candidate if no probe is already active.
			if cand.halfOpenProbeActive.Load() {
				continue
			}
			candProbe = true
		}
		anyHealthy = true

		if hasCausal && cand.appliedToken.Load() < minToken {
			continue
		}

		inf := cand.inFlight.Load()
		w := cand.weight
		if bestNode == nil || inf*int64(bestWeight) < bestInFlight*int64(w) {
			bestNode = cand
			bestInFlight = inf
			bestWeight = w
			bestIsProbe = candProbe
		}
	}

	if bestNode == nil {
		if anyHealthy && hasCausal {
			return nil, false, fallbackCausalLag
		}
		return nil, false, fallbackAllUnhealthy
	}

	if bestIsProbe {
		if !bestNode.halfOpenProbeActive.CompareAndSwap(false, true) {
			// Another goroutine claimed the single half-open probe slot concurrently;
			// retry selection once so remaining healthy replicas or primary fallback handle this read.
			return r.selectReplicaNonProbe(nowNano, hasCausal, minToken)
		}
	}
	return bestNode, bestIsProbe, fallbackNone
}

func (r *ReplicaRouter) selectReplicaNonProbe(nowNano int64, hasCausal bool, minToken uint64) (*replicaNode, bool, replicaFallbackReason) {
	var (
		bestNode     *replicaNode
		bestInFlight int64
		bestWeight   int
		anyHealthy   bool
	)
	for _, cand := range r.replicas {
		if cand.db == nil || cand.db.closed.Load() {
			continue
		}
		openUntil := cand.openUntilUnixNano.Load()
		if openUntil > 0 {
			if nowNano >= openUntil && !cand.halfOpenProbeActive.Load() {
				anyHealthy = true
			}
			continue
		}
		anyHealthy = true
		if hasCausal && cand.appliedToken.Load() < minToken {
			continue
		}
		inf := cand.inFlight.Load()
		w := cand.weight
		if bestNode == nil || inf*int64(bestWeight) < bestInFlight*int64(w) {
			bestNode = cand
			bestInFlight = inf
			bestWeight = w
		}
	}
	if bestNode == nil {
		if anyHealthy && hasCausal {
			return nil, false, fallbackCausalLag
		}
		return nil, false, fallbackAllUnhealthy
	}
	return bestNode, false, fallbackNone
}

func (r *ReplicaRouter) recordReplicaFailure(node *replicaNode, nowNano int64) {
	node.failedQueries.Add(1)
	fails := node.consecutiveFailures.Add(1)
	wasProbe := node.halfOpenProbeActive.Swap(false)
	if wasProbe || int(fails) >= r.failureThreshold {
		deadline := nowNano + r.cooldown.Nanoseconds()
		prev := node.openUntilUnixNano.Swap(deadline)
		if prev == 0 {
			node.circuitTrips.Add(1)
		}
	}
}

func (r *ReplicaRouter) recordReplicaSuccess(node *replicaNode) {
	if node.consecutiveFailures.Load() != 0 {
		node.consecutiveFailures.Store(0)
	}
	if node.openUntilUnixNano.Load() != 0 {
		node.openUntilUnixNano.Store(0)
	}
	if node.halfOpenProbeActive.Load() {
		node.halfOpenProbeActive.Store(false)
	}
}

func shouldCountReplicaFailure(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrQueryBudgetExceeded) {
		return false
	}
	kind := ClassifyKind(err)
	if kind == KindSyntax || kind == KindSafetyGuard || kind == KindConfig {
		return false
	}
	return true
}

func attachReplicaInFlightRelease(rows *Rows, node *replicaNode) {
	if rows == nil {
		node.inFlight.Add(-1)
		return
	}
	prevOnce := rows.releaseOnce
	prevFn := rows.releaseFn
	rows.releaseOnce = &sync.Once{}
	rows.releaseFn = func() {
		node.inFlight.Add(-1)
		if prevOnce != nil && prevFn != nil {
			prevOnce.Do(prevFn)
		}
	}
}

// Snapshot returns point-in-time diagnostics across Primary and all configured Replicas.
func (r *ReplicaRouter) Snapshot() ReplicaRouterSnapshot {
	nowNano := r.nowFn().UnixNano()
	primaryTok := r.primaryToken.Load()

	repSnaps := make([]ReplicaEndpointSnapshot, len(r.replicas))
	for i, node := range r.replicas {
		applied := node.appliedToken.Load()
		var lag uint64
		if primaryTok > applied {
			lag = primaryTok - applied
		}
		openUntil := node.openUntilUnixNano.Load()
		state := ReplicaCircuitClosed
		healthy := true
		var rem time.Duration
		if openUntil > 0 {
			if nowNano < openUntil {
				state = ReplicaCircuitOpen
				healthy = false
				rem = time.Duration(openUntil - nowNano)
			} else {
				state = ReplicaCircuitHalfOpen
				healthy = true
			}
		}
		if node.db == nil || node.db.closed.Load() {
			healthy = false
		}
		var target string
		if node.db != nil {
			target = node.db.RedactedTarget()
		}
		repSnaps[i] = ReplicaEndpointSnapshot{
			Name:                node.name,
			RedactedTarget:      target,
			Weight:              node.weight,
			Healthy:             healthy,
			CircuitState:        state,
			AppliedToken:        applied,
			LagTokens:           lag,
			InFlight:            node.inFlight.Load(),
			ConsecutiveFailures: node.consecutiveFailures.Load(),
			RoutedQueries:       node.routedQueries.Load(),
			FailedQueries:       node.failedQueries.Load(),
			CircuitTrips:        node.circuitTrips.Load(),
			CooldownRemaining:   rem,
		}
	}

	return ReplicaRouterSnapshot{
		PrimaryRedactedTarget:  r.primary.RedactedTarget(),
		LastPrimaryWriteToken:  primaryTok,
		PrimaryExecCount:       r.primaryExecCount.Load(),
		PrimaryTxCount:         r.primaryTxCount.Load(),
		PrimaryQueryCount:      r.primaryQueryCount.Load(),
		ReplicaQueryCount:      r.replicaQueryCount.Load(),
		FallbackToPrimaryCount: r.fallbackToPrimaryCount.Load(),
		CausalFallbackCount:    r.causalFallbackCount.Load(),
		UnhealthyFallbackCount: r.unhealthyFallbackCount.Load(),
		ReplicaErrorRetryCount: r.replicaErrorRetryCount.Load(),
		ForcePrimaryQueryCount: r.forcePrimaryQueryCount.Load(),
		Replicas:               repSnaps,
	}
}

// ============================================================================
// Zero-Allocation Lexical SQL Classifier for Primary-Only Query Detection
// ============================================================================

// requiresPrimarySQL inspects query lexically (ignoring string literals, quoted identifiers,
// dollar-quoted bodies, and SQL comments) and returns true when query MUST execute on Primary:
//   - Non-read top-level statements (e.g. INSERT/UPDATE/DELETE/MERGE ... RETURNING)
//   - Locking SELECT clauses (FOR UPDATE, FOR NO KEY UPDATE, FOR SHARE, FOR KEY SHARE, LOCK IN SHARE MODE)
//   - Data-modifying CTEs (INSERT, UPDATE, DELETE, or MERGE inside WITH ...)
//   - EXPLAIN ANALYZE of mutating statements
func requiresPrimarySQL(query string) bool {
	firstTok, pos := nextSQLWordToken(query, 0)
	if firstTok == "" {
		return true
	}

	isCTE := eqFoldASCII(firstTok, "WITH")
	isReadHead := isCTE ||
		eqFoldASCII(firstTok, "SELECT") ||
		eqFoldASCII(firstTok, "VALUES") ||
		eqFoldASCII(firstTok, "SHOW") ||
		eqFoldASCII(firstTok, "EXPLAIN")
	if !isReadHead {
		return true
	}

	prevTok := firstTok
	prevPrevTok := ""
	for {
		tok, nextPos := nextSQLWordToken(query, pos)
		if tok == "" {
			return false
		}
		pos = nextPos

		// Any standalone INSERT / UPDATE / DELETE / MERGE keyword outside quotes/comments:
		//   - Catches WITH moved AS (DELETE ... / INSERT ... / UPDATE ...)
		//   - Catches SELECT ... FOR UPDATE / FOR NO KEY UPDATE
		//   - Catches EXPLAIN ANALYZE INSERT/UPDATE/DELETE
		if eqFoldASCII(tok, "INSERT") || eqFoldASCII(tok, "UPDATE") || eqFoldASCII(tok, "DELETE") || eqFoldASCII(tok, "MERGE") {
			return true
		}

		// SELECT ... FOR SHARE / FOR KEY SHARE
		if eqFoldASCII(tok, "SHARE") && (eqFoldASCII(prevTok, "FOR") || (eqFoldASCII(prevPrevTok, "FOR") && eqFoldASCII(prevTok, "KEY")) || eqFoldASCII(prevTok, "IN")) {
			return true
		}

		prevPrevTok = prevTok
		prevTok = tok
	}
}

func nextSQLWordToken(s string, i int) (string, int) {
	n := len(s)
	for i < n {
		c := s[i]
		// Skip whitespace and punctuation that cannot begin a comment/quote/identifier
		if c <= ' ' || c == '(' || c == ')' || c == ',' || c == ';' || c == '=' || c == '+' || c == '*' || c == '<' || c == '>' {
			i++
			continue
		}
		// Line comment: -- ...
		if c == '-' && i+1 < n && s[i+1] == '-' {
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		// MySQL line comment: # ...
		if c == '#' {
			i++
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment: /* ... */ (Note: MySQL conditional comments /*! ... */ are NOT skipped!)
		if c == '/' && i+1 < n && s[i+1] == '*' {
			if i+2 < n && s[i+2] == '!' {
				i += 3
				for i < n && s[i] >= '0' && s[i] <= '9' {
					i++
				}
				continue
			}
			i += 2
			for i+1 < n && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i += 2
			continue
		}
		// Single-quoted string literal: '...' (handling '' and \' escapes)
		if c == '\'' {
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == '\'' {
					if i+1 < n && s[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Double-quoted or backtick-quoted SQL identifier: "..." or `...`
		if c == '"' || c == '`' {
			quote := c
			i++
			for i < n {
				if s[i] == quote {
					if i+1 < n && s[i+1] == quote {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// PostgreSQL dollar-quoted string literal: $$...$$ or $tag$...$tag$
		if c == '$' {
			if tagLen := matchDollarTagLen(s[i:]); tagLen > 0 {
				tag := s[i : i+tagLen]
				i += tagLen
				end := strings.Index(s[i:], tag)
				if end < 0 {
					return "", n
				}
				i += end + tagLen
				continue
			}
			// Positional parameter $1..$N
			i++
			for i < n && s[i] >= '0' && s[i] <= '9' {
				i++
			}
			continue
		}

		if isSQLWordStart(c) {
			start := i
			i++
			for i < n && isSQLWordPart(s[i]) {
				i++
			}
			return s[start:i], i
		}
		i++
	}
	return "", n
}

func matchDollarTagLen(s string) int {
	if len(s) < 2 || s[0] != '$' {
		return 0
	}
	if s[1] == '$' {
		return 2
	}
	if !isSQLWordStart(s[1]) {
		return 0
	}
	for i := 2; i < len(s); i++ {
		if s[i] == '$' {
			return i + 1
		}
		if !isSQLWordPart(s[i]) {
			return 0
		}
	}
	return 0
}

func isSQLWordStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isSQLWordPart(c byte) bool {
	return isSQLWordStart(c) || (c >= '0' && c <= '9')
}

func eqFoldASCII(a, upperB string) bool {
	if len(a) != len(upperB) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca := a[i]
		if ca >= 'a' && ca <= 'z' {
			ca -= 'a' - 'A'
		}
		if ca != upperB[i] {
			return false
		}
	}
	return true
}
