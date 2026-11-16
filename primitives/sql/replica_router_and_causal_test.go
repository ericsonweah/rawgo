package rawsql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

// ============================================================================
// Stateful Mock Driver for Causal Read-Your-Writes & Fault-Injection Router Tests
// ============================================================================

type routerMockBackend struct {
	name       string
	execCount  atomic.Int64
	queryCount atomic.Int64
	txCommits  atomic.Int64
	txRolls    atomic.Int64

	mu       sync.RWMutex
	kv       map[int64]int64
	queryHook func(ctx context.Context, query string, args []driver.NamedValue) ([][]driver.Value, error)
}

func newRouterMockBackend(name string) *routerMockBackend {
	return &routerMockBackend{
		name: name,
		kv:   make(map[int64]int64),
	}
}

func (b *routerMockBackend) openDB(tb testing.TB, dialect rawsql.Dialect) *rawsql.DB {
	tb.Helper()
	db, err := rawsql.Open(rawsql.Config{
		Dialect:        dialect,
		Connector:      &routerMockConnector{backend: b},
		RedactedTarget: "mock://" + b.name,
		MaxOpenConns:   64,
		MaxIdleConns:   32,
	})
	if err != nil {
		tb.Fatalf("open mock DB %s: %v", b.name, err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	return db
}

func (b *routerMockBackend) setVersion(key, ver int64) {
	b.mu.Lock()
	if ver > b.kv[key] {
		b.kv[key] = ver
	}
	b.mu.Unlock()
}

func (b *routerMockBackend) getVersion(key int64) int64 {
	b.mu.RLock()
	v := b.kv[key]
	b.mu.RUnlock()
	return v
}

func (b *routerMockBackend) snapshotKV() map[int64]int64 {
	b.mu.RLock()
	cp := make(map[int64]int64, len(b.kv))
	for k, v := range b.kv {
		cp[k] = v
	}
	b.mu.RUnlock()
	return cp
}

func (b *routerMockBackend) applySnapshot(snap map[int64]int64) {
	b.mu.Lock()
	for k, v := range snap {
		if v > b.kv[k] {
			b.kv[k] = v
		}
	}
	b.mu.Unlock()
}

type routerMockConnector struct {
	backend *routerMockBackend
}

func (c *routerMockConnector) Connect(_ context.Context) (driver.Conn, error) {
	return &routerMockConn{b: c.backend}, nil
}

func (c *routerMockConnector) Driver() driver.Driver {
	return routerMockDriver{b: c.backend}
}

type routerMockDriver struct {
	b *routerMockBackend
}

func (d routerMockDriver) Open(_ string) (driver.Conn, error) {
	return &routerMockConn{b: d.b}, nil
}

type routerMockConn struct {
	b *routerMockBackend
}

func (c *routerMockConn) Prepare(query string) (driver.Stmt, error) {
	return &routerMockStmt{b: c.b, query: query}, nil
}

func (c *routerMockConn) Close() error { return nil }

func (c *routerMockConn) Begin() (driver.Tx, error) {
	return &routerMockTx{b: c.b}, nil
}

func (c *routerMockConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	return &routerMockTx{b: c.b}, nil
}

func (c *routerMockConn) ExecContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Result, error) {
	c.b.execCount.Add(1)
	if len(args) >= 2 {
		if k, ok1 := args[0].Value.(int64); ok1 {
			if v, ok2 := args[1].Value.(int64); ok2 {
				c.b.setVersion(k, v)
			}
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *routerMockConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.b.queryCount.Add(1)
	c.b.mu.RLock()
	hook := c.b.queryHook
	c.b.mu.RUnlock()
	if hook != nil {
		rows, err := hook(ctx, query, args)
		if err != nil {
			return nil, err
		}
		return &routerMockRows{
			cols: []string{"node", "ver"},
			rows: rows,
		}, nil
	}

	var ver int64 = 1
	if len(args) >= 1 {
		if k, ok := args[0].Value.(int64); ok {
			ver = c.b.getVersion(k)
		}
	}
	return &routerMockRows{
		cols: []string{"node", "ver"},
		rows: [][]driver.Value{{c.b.name, ver}},
	}, nil
}

type routerMockTx struct {
	b *routerMockBackend
}

func (tx *routerMockTx) Commit() error {
	tx.b.txCommits.Add(1)
	return nil
}

func (tx *routerMockTx) Rollback() error {
	tx.b.txRolls.Add(1)
	return nil
}

type routerMockStmt struct {
	b     *routerMockBackend
	query string
}

func (s *routerMockStmt) Close() error  { return nil }
func (s *routerMockStmt) NumInput() int { return -1 }

func (s *routerMockStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return (&routerMockConn{b: s.b}).ExecContext(context.Background(), s.query, nv)
}

func (s *routerMockStmt) Query(args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return (&routerMockConn{b: s.b}).QueryContext(context.Background(), s.query, nv)
}

type routerMockRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *routerMockRows) Columns() []string { return r.cols }
func (r *routerMockRows) Close() error      { return nil }
func (r *routerMockRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type nodeVerRow struct {
	Node string `db:"node"`
	Ver  int64  `db:"ver"`
}

// ============================================================================
// 1. Config Validation, Primary-Forced SQL Classification & Context Routing
// ============================================================================

func TestReplicaRouter_ConfigValidationAndPrimaryRoutingRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	primaryBackend := newRouterMockBackend("primary")
	rep1Backend := newRouterMockBackend("replica-1")
	primaryDB := primaryBackend.openDB(t, rawsql.Postgres)
	rep1DB := rep1Backend.openDB(t, rawsql.Postgres)
	mysqlDB := newRouterMockBackend("mysql-mismatch").openDB(t, rawsql.MySQL)

	if _, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{}); rawsql.ClassifyKind(err) != rawsql.KindConfig {
		t.Fatalf("expected KindConfig for nil Primary, got %v", err)
	}
	if _, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{Primary: primaryDB}); rawsql.ClassifyKind(err) != rawsql.KindConfig {
		t.Fatalf("expected KindConfig for empty Replicas, got %v", err)
	}
	if _, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary:  primaryDB,
		Replicas: []rawsql.ReplicaEndpoint{{Name: "r1", DB: mysqlDB}},
	}); rawsql.ClassifyKind(err) != rawsql.KindConfig {
		t.Fatalf("expected KindConfig for dialect mismatch, got %v", err)
	}
	if _, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primaryDB,
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "dup", DB: rep1DB},
			{Name: "dup", DB: rep1DB},
		},
	}); rawsql.ClassifyKind(err) != rawsql.KindConfig {
		t.Fatalf("expected KindConfig for duplicate replica name, got %v", err)
	}

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primaryDB,
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "replica-1", DB: rep1DB, Weight: 1, AppliedLSN: 10},
		},
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter: %v", err)
	}

	// 1. Exec always routes to Primary and advances token (10 -> 11).
	if _, err := router.Exec(ctx, "INSERT INTO items (id, ver) VALUES (?, ?)", int64(1), int64(1)); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if primaryBackend.execCount.Load() != 1 || rep1Backend.execCount.Load() != 0 {
		t.Fatalf("Exec routed unexpectedly: primary=%d rep1=%d", primaryBackend.execCount.Load(), rep1Backend.execCount.Load())
	}
	if got := router.LastPrimaryWriteToken(); got != 11 {
		t.Fatalf("LastPrimaryWriteToken after Exec = %d, want 11", got)
	}

	// 2. BeginTx / WithTx always routes to Primary; rollback does NOT advance token; commit DOES advance token!
	_ = rawsql.WithTx(ctx, router, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		return errors.New("intentional rollback")
	})
	if got := router.LastPrimaryWriteToken(); got != 11 {
		t.Fatalf("LastPrimaryWriteToken after rollback = %d, want unchanged 11", got)
	}
	if err := rawsql.WithTx(ctx, router, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		_, txErr := tx.Exec(ctx, "UPDATE items SET ver = ? WHERE id = ?", int64(2), int64(1))
		return txErr
	}); err != nil {
		t.Fatalf("WithTx commit: %v", err)
	}
	if got := router.LastPrimaryWriteToken(); got != 12 {
		t.Fatalf("LastPrimaryWriteToken after Tx Commit = %d, want 12", got)
	}

	// 3. WithForcePrimary(ctx) routes Query to Primary.
	gotForce, err := rawsql.SelectOne[nodeVerRow](rawsql.WithForcePrimary(ctx), router, "SELECT node, ver FROM items WHERE id = ?", int64(1))
	if err != nil || gotForce.Node != "primary" {
		t.Fatalf("WithForcePrimary expected primary, got %+v (%v)", gotForce, err)
	}

	// 4. Locking SELECTs, RETURNING DML, and write CTEs MUST route to Primary!
	primaryOnlyQueries := []string{
		"SELECT node, ver FROM items WHERE id = ? FOR UPDATE",
		"SELECT node, ver FROM items WHERE id = ? FOR NO KEY UPDATE SKIP LOCKED",
		"SELECT node, ver FROM items WHERE id = ? FOR SHARE",
		"SELECT node, ver FROM items WHERE id = ? FOR KEY SHARE",
		"SELECT node, ver FROM items WHERE id = ? LOCK IN SHARE MODE",
		"WITH moved AS (DELETE FROM queue WHERE id = ? RETURNING node, ver) SELECT node, ver FROM moved",
		"WITH ins AS (INSERT INTO audit(id) VALUES (?) RETURNING id) SELECT 'primary' AS node, 1 AS ver FROM ins",
		"WITH upd AS (UPDATE items SET ver = ver + 1 WHERE id = ? RETURNING node, ver) SELECT node, ver FROM upd",
		"INSERT INTO items(id) VALUES (?) RETURNING node, ver",
		"UPDATE items SET ver = 3 WHERE id = ? RETURNING node, ver",
		"DELETE FROM items WHERE id = ? RETURNING node, ver",
	}
	for _, pq := range primaryOnlyQueries {
		row, qErr := rawsql.SelectOne[nodeVerRow](ctx, router, pq, int64(1))
		if qErr != nil || row.Node != "primary" {
			t.Fatalf("query %q routed to %q (err=%v), MUST route to primary!", pq, row.Node, qErr)
		}
	}

	// 5. Read SELECTs (including CTEs without writes and literals/comments mentioning FOR UPDATE / DELETE) MUST route to Replica!
	replicaEligibleQueries := []string{
		"SELECT node, ver FROM items WHERE id = ?",
		"WITH active_items AS (SELECT node, ver FROM items WHERE id = ?) SELECT node, ver FROM active_items",
		`SELECT node, ver FROM items WHERE 'FOR UPDATE' = 'FOR UPDATE' AND "update" = $tag$DELETE FROM x$tag$ -- FOR UPDATE comment
		 /* INSERT INTO items */ AND id = ?`,
	}
	for _, rq := range replicaEligibleQueries {
		row, qErr := rawsql.SelectOne[nodeVerRow](ctx, router, rq, int64(1))
		if qErr != nil || row.Node != "replica-1" {
			t.Fatalf("read query %q routed to %q (err=%v), want replica-1!", rq, row.Node, qErr)
		}
	}
}

// ============================================================================
// 2. Causal Read-Your-Writes Consistency & Concurrent Zero-Stale-Read Stress
// ============================================================================

func TestReplicaRouter_CausalReadYourWritesAndZeroStaleReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	primary := newRouterMockBackend("primary")
	rep1 := newRouterMockBackend("replica-1")
	rep2 := newRouterMockBackend("replica-2")

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(t, rawsql.Postgres),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "replica-1", DB: rep1.openDB(t, rawsql.Postgres), Weight: 1, AppliedLSN: 100},
			{Name: "replica-2", DB: rep2.openDB(t, rawsql.Postgres), Weight: 1, AppliedLSN: 100},
		},
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter: %v", err)
	}

	// Write version 50 on Primary and capture causal token (101).
	if _, err := router.Exec(ctx, "INSERT INTO kv(id, ver) VALUES (?, ?)", int64(7), int64(50)); err != nil {
		t.Fatalf("Exec write: %v", err)
	}
	tok := router.LastPrimaryWriteToken()
	if tok <= 100 {
		t.Fatalf("expected causal token > 100, got %d", tok)
	}

	// Neither replica has caught up to tok=101 yet -> causal query MUST fall back to Primary!
	causalCtx := rawsql.WithCausalToken(ctx, tok)
	r0, err := rawsql.SelectOne[nodeVerRow](causalCtx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(7))
	if err != nil {
		t.Fatalf("causal query fallback failed: %v", err)
	}
	if r0.Node != "primary" || r0.Ver != 50 {
		t.Fatalf("expected primary fallback with ver=50, got %+v", r0)
	}
	snap1 := router.Snapshot()
	if snap1.FallbackToPrimaryCount != 1 || snap1.CausalFallbackCount != 1 {
		t.Fatalf("unexpected fallback counters: %+v", snap1)
	}

	// Replicate state ONLY to replica-1 and advance replica-1's token to tok.
	rep1.applySnapshot(primary.snapshotKV())
	router.UpdateReplicaToken("replica-1", tok)

	// 20 causal reads must route 100% to caught-up replica-1 and NEVER to lagging replica-2!
	for i := 0; i < 20; i++ {
		got, err := rawsql.SelectOne[nodeVerRow](causalCtx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(7))
		if err != nil {
			t.Fatalf("caught-up causal read %d: %v", i, err)
		}
		if got.Node != "replica-1" || got.Ver != 50 {
			t.Fatalf("expected caught-up replica-1 with ver=50, got %+v", got)
		}
	}
	if rep2.queryCount.Load() != 0 {
		t.Fatalf("lagging replica-2 received %d causal queries, want 0!", rep2.queryCount.Load())
	}

	// Replicate state to replica-2 and catch up its token -> now both replicas serve causal reads!
	rep2.applySnapshot(primary.snapshotKV())
	router.UpdateReplicaToken("replica-2", tok)
	for i := 0; i < 10; i++ {
		got, err := rawsql.SelectOne[nodeVerRow](causalCtx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(7))
		if err != nil || got.Ver != 50 {
			t.Fatalf("dual caught-up read failed: %+v (%v)", got, err)
		}
	}
	if rep2.queryCount.Load() == 0 {
		t.Fatal("expected replica-2 to receive traffic once caught up")
	}

	// Concurrent Read-Your-Writes Stress Test (16 writers/readers + background async replicator):
	// Every reader carrying its own causal write token MUST observe version >= its own write!
	stopRepl := make(chan struct{})
	var replWG sync.WaitGroup
	replWG.Add(1)
	go func() {
		defer replWG.Done()
		for {
			select {
			case <-stopRepl:
				return
			default:
				// Capture primary token BEFORE snapshotting KV so any write <= targetTok is definitely in snap!
				targetTok := router.LastPrimaryWriteToken()
				snap := primary.snapshotKV()
				rep1.applySnapshot(snap)
				router.UpdateReplicaToken("replica-1", targetTok)
				time.Sleep(100 * time.Microsecond)
				rep2.applySnapshot(snap)
				router.UpdateReplicaToken("replica-2", targetTok)
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()

	var wg sync.WaitGroup
	var staleReads atomic.Int64
	var versionSeq atomic.Int64
	versionSeq.Store(100)

	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(key int64) {
			defer wg.Done()
			for iter := 0; iter < 60; iter++ {
				ver := versionSeq.Add(1)
				if _, err := router.Exec(ctx, "UPDATE kv SET ver = ? WHERE id = ?", key, ver); err != nil {
					t.Errorf("concurrent Exec failed: %v", err)
					return
				}
				writeTok := router.AdvancePrimaryToken()
				rCtx := rawsql.WithCausalToken(ctx, writeTok)
				row, err := rawsql.SelectOne[nodeVerRow](rCtx, router, "SELECT node, ver FROM kv WHERE id = ?", key)
				if err != nil {
					t.Errorf("concurrent causal SelectOne failed: %v", err)
					return
				}
				if row.Ver < ver {
					staleReads.Add(1)
				}
			}
		}(int64(1000 + worker))
	}
	wg.Wait()
	close(stopRepl)
	replWG.Wait()

	if staleReads.Load() != 0 {
		t.Fatalf("detected %d stale reads under concurrent Read-Your-Writes stress; want 0!", staleReads.Load())
	}
}

// ============================================================================
// 3. Smooth Weighted Round-Robin + Lowest In-Flight Steering
// ============================================================================

func TestReplicaRouter_WeightedRoundRobinAndLowestInFlight(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	primary := newRouterMockBackend("primary")
	heavy := newRouterMockBackend("heavy")
	light := newRouterMockBackend("light")

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(t, rawsql.Postgres),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "heavy", DB: heavy.openDB(t, rawsql.Postgres), Weight: 3, AppliedLSN: 1},
			{Name: "light", DB: light.openDB(t, rawsql.Postgres), Weight: 1, AppliedLSN: 1},
		},
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter: %v", err)
	}

	// A. 400 sequential reads with 0 concurrent contention -> exact 300 : 100 (3:1) smooth WRR!
	for i := 0; i < 400; i++ {
		if _, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(1)); err != nil {
			t.Fatalf("WRR read %d: %v", i, err)
		}
	}
	if heavy.queryCount.Load() != 300 || light.queryCount.Load() != 100 {
		t.Fatalf("WRR 3:1 distribution mismatch: heavy=%d light=%d, want 300 and 100", heavy.queryCount.Load(), light.queryCount.Load())
	}

	// B1. Pin 1 active stream on "heavy" (InFlight=1, normalized load 1/3) while "light" is idle (InFlight=0):
	// all 12 sequential reads must steer to idle "light" instead of queueing behind busy "heavy"!
	pinnedHeavy, err := router.Query(ctx, "SELECT node, ver FROM kv WHERE id = ?", int64(1))
	if err != nil {
		t.Fatalf("Query pinnedHeavy: %v", err)
	}
	if gotInf := router.Snapshot().Replicas[0].InFlight; gotInf != 1 {
		t.Fatalf("expected heavy InFlight=1 while row open, got %d", gotInf)
	}

	beforeLight := light.queryCount.Load()
	for i := 0; i < 12; i++ {
		got, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(1))
		if err != nil {
			t.Fatalf("steered read %d: %v", i, err)
		}
		if got.Node != "light" {
			t.Fatalf("expected busy heavy (inFlight=1) to steer to idle light (inFlight=0), got %s", got.Node)
		}
	}
	if light.queryCount.Load()-beforeLight != 12 {
		t.Fatalf("expected all 12 steered reads on light")
	}

	// B2. Hold 4 concurrent streams open simultaneously -> normalized in-flight balances 3 on heavy : 1 on light!
	openStreams := []*rawsql.Rows{pinnedHeavy}
	for i := 0; i < 3; i++ {
		r, qErr := router.Query(ctx, "SELECT node, ver FROM kv WHERE id = ?", int64(1))
		if qErr != nil {
			t.Fatalf("Query concurrent stream %d: %v", i, qErr)
		}
		openStreams = append(openStreams, r)
	}
	midSnap := router.Snapshot()
	if midSnap.Replicas[0].InFlight != 3 || midSnap.Replicas[1].InFlight != 1 {
		t.Fatalf("4 concurrent open streams distributed (%d, %d), want (3, 1)",
			midSnap.Replicas[0].InFlight, midSnap.Replicas[1].InFlight)
	}

	for _, r := range openStreams {
		_ = r.Close()
		_ = r.Close() // idempotent Close must only decrement InFlight once!
	}
	snap := router.Snapshot()
	if snap.Replicas[0].InFlight != 0 || snap.Replicas[1].InFlight != 0 {
		t.Fatalf("expected InFlight=0 after closing all rows, got heavy=%d light=%d",
			snap.Replicas[0].InFlight, snap.Replicas[1].InFlight)
	}
}

// ============================================================================
// 4. Circuit Breaker, Cooldown, Half-Open Recovery & FallbackOnReplicaError
// ============================================================================

func TestReplicaRouter_CircuitBreakerAndReplicaErrorFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var fakeNowNano atomic.Int64
	fakeNowNano.Store(time.Date(2026, 11, 16, 5, 0, 0, 0, time.UTC).UnixNano())
	nowFn := func() time.Time { return time.Unix(0, fakeNowNano.Load()) }
	advanceClock := func(d time.Duration) { fakeNowNano.Add(d.Nanoseconds()) }

	primary := newRouterMockBackend("primary")
	flaky := newRouterMockBackend("flaky-replica")
	primary.setVersion(99, 777)
	flaky.setVersion(99, 777)

	var failReplica atomic.Bool
	flaky.queryHook = func(_ context.Context, _ string, _ []driver.NamedValue) ([][]driver.Value, error) {
		if failReplica.Load() {
			return nil, errors.New("simulated replica TCP reset")
		}
		return [][]driver.Value{{"flaky-replica", int64(777)}}, nil
	}

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(t, rawsql.Postgres),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "flaky-replica", DB: flaky.openDB(t, rawsql.Postgres), Weight: 1, AppliedLSN: 10},
		},
		FailureThreshold:       2,
		Cooldown:               10 * time.Second,
		FallbackOnReplicaError: true,
		NowFunc:                nowFn,
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter: %v", err)
	}

	// Verify sql.ErrNoRows does NOT count as a replica health failure!
	flaky.mu.Lock()
	origHook := flaky.queryHook
	flaky.queryHook = func(context.Context, string, []driver.NamedValue) ([][]driver.Value, error) {
		return [][]driver.Value{}, nil
	}
	flaky.mu.Unlock()
	if _, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(404)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows, got %v", err)
	}
	if router.Snapshot().Replicas[0].ConsecutiveFailures != 0 {
		t.Fatal("sql.ErrNoRows must not increment replica ConsecutiveFailures")
	}
	flaky.mu.Lock()
	flaky.queryHook = origHook
	flaky.mu.Unlock()

	// Trip circuit breaker after FailureThreshold=2 consecutive errors, while FallbackOnReplicaError=true
	// transparently retries each failed read once on Primary!
	failReplica.Store(true)
	for i := 0; i < 2; i++ {
		got, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(99))
		if err != nil {
			t.Fatalf("attempt %d expected transparent Primary retry to succeed, got %v", i+1, err)
		}
		if got.Node != "primary" || got.Ver != 777 {
			t.Fatalf("attempt %d expected primary fallback result, got %+v", i+1, got)
		}
	}

	snapOpen := router.Snapshot()
	repSnap := snapOpen.Replicas[0]
	if repSnap.Healthy || repSnap.CircuitState != rawsql.ReplicaCircuitOpen || repSnap.CircuitTrips != 1 {
		t.Fatalf("expected open circuit after 2 failures, got %+v", repSnap)
	}
	if snapOpen.ReplicaErrorRetryCount != 2 || snapOpen.FallbackToPrimaryCount != 2 {
		t.Fatalf("unexpected retry/fallback metrics: %+v", snapOpen)
	}

	// While circuit is Open (< 10s cooldown), reads MUST bypass flaky-replica completely and hit Primary directly!
	beforeFlakyCount := flaky.queryCount.Load()
	for i := 0; i < 5; i++ {
		got, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(99))
		if err != nil || got.Node != "primary" {
			t.Fatalf("open-circuit read %d failed: %+v (%v)", i, got, err)
		}
	}
	if flaky.queryCount.Load() != beforeFlakyCount {
		t.Fatalf("open circuit leaked %d queries to unhealthy replica!", flaky.queryCount.Load()-beforeFlakyCount)
	}
	if router.Snapshot().UnhealthyFallbackCount != 5 {
		t.Fatalf("expected UnhealthyFallbackCount=5, got %d", router.Snapshot().UnhealthyFallbackCount)
	}

	// Advance clock past Cooldown -> Half-Open! Probe while still broken -> re-opens immediately!
	advanceClock(11 * time.Second)
	if st := router.Snapshot().Replicas[0].CircuitState; st != rawsql.ReplicaCircuitHalfOpen {
		t.Fatalf("expected HalfOpen after cooldown, got %s", st)
	}
	if _, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(99)); err != nil {
		t.Fatalf("failed half-open probe should still retry on Primary: %v", err)
	}
	if st := router.Snapshot().Replicas[0].CircuitState; st != rawsql.ReplicaCircuitOpen {
		t.Fatalf("failed half-open probe must re-open circuit, got %s", st)
	}

	// Advance clock past Cooldown again and heal replica -> Half-Open probe succeeds -> Closed!
	advanceClock(11 * time.Second)
	failReplica.Store(false)
	recovered, err := rawsql.SelectOne[nodeVerRow](ctx, router, "SELECT node, ver FROM kv WHERE id = ?", int64(99))
	if err != nil || recovered.Node != "flaky-replica" {
		t.Fatalf("expected recovered flaky-replica to serve probe, got %+v (%v)", recovered, err)
	}
	snapHealed := router.Snapshot().Replicas[0]
	if !snapHealed.Healthy || snapHealed.CircuitState != rawsql.ReplicaCircuitClosed || snapHealed.ConsecutiveFailures != 0 {
		t.Fatalf("expected Closed healthy replica after successful probe, got %+v", snapHealed)
	}

	// Also verify FallbackOnReplicaError: false surfaces replica error directly without retrying Primary.
	noRetryRouter, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary:                primary.openDB(t, rawsql.Postgres),
		Replicas:               []rawsql.ReplicaEndpoint{{Name: "flaky-replica", DB: flaky.openDB(t, rawsql.Postgres)}},
		FailureThreshold:       1,
		FallbackOnReplicaError: false,
		NowFunc:                nowFn,
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter noRetry: %v", err)
	}
	failReplica.Store(true)
	if _, err := rawsql.SelectOne[nodeVerRow](ctx, noRetryRouter, "SELECT node, ver FROM kv WHERE id = ?", int64(99)); err == nil {
		t.Fatal("expected error when FallbackOnReplicaError=false")
	}
}

type routerORMRecord struct {
	ID   int64  `db:"id,pk"`
	Node string `db:"node,fillable"`
	Ver  int64  `db:"ver,fillable"`
}

func (routerORMRecord) TableName() string { return "kv" }

func TestReplicaRouter_ORMModelIntegration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	primary := newRouterMockBackend("primary")
	replica := newRouterMockBackend("replica-1")
	hookRow := func(name string) func(context.Context, string, []driver.NamedValue) ([][]driver.Value, error) {
		return func(context.Context, string, []driver.NamedValue) ([][]driver.Value, error) {
			return [][]driver.Value{{name, int64(42)}}, nil
		}
	}
	primary.queryHook = hookRow("primary")
	replica.queryHook = hookRow("replica-1")

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(t, rawsql.MySQL),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "replica-1", DB: replica.openDB(t, rawsql.MySQL), Weight: 1, AppliedLSN: 5},
		},
	})
	if err != nil {
		t.Fatalf("NewReplicaRouter: %v", err)
	}

	// ORM Create routes to Primary and advances write token (5 -> 6).
	rec := routerORMRecord{ID: 1, Node: "seed", Ver: 42}
	if err := rawsql.Model[routerORMRecord](router).Create(ctx, &rec); err != nil {
		t.Fatalf("Model.Create: %v", err)
	}
	if primary.execCount.Load() != 1 || replica.execCount.Load() != 0 {
		t.Fatalf("ORM Create misrouted: primary=%d replica=%d", primary.execCount.Load(), replica.execCount.Load())
	}

	// Unfenced ORM read routes to replica-1.
	gotUnfenced, err := rawsql.Model[routerORMRecord](router).Select("node", "ver").First(ctx)
	if err != nil || gotUnfenced.Node != "replica-1" {
		t.Fatalf("ORM unfenced First expected replica-1, got %+v (%v)", gotUnfenced, err)
	}

	// Causally fenced ORM read before replica catches up falls back to Primary.
	tok := router.LastPrimaryWriteToken()
	gotCausal, err := rawsql.Model[routerORMRecord](router).Select("node", "ver").First(rawsql.WithCausalToken(ctx, tok))
	if err != nil || gotCausal.Node != "primary" {
		t.Fatalf("ORM causal First before catchup expected primary, got %+v (%v)", gotCausal, err)
	}

	// ORM ForUpdate() emits FOR UPDATE -> always routes to Primary even after replica catches up!
	router.UpdateReplicaToken("replica-1", tok)
	gotLocked, err := rawsql.Model[routerORMRecord](router).Select("node", "ver").ForUpdate().First(ctx)
	if err != nil || gotLocked.Node != "primary" {
		t.Fatalf("ORM ForUpdate First expected primary, got %+v (%v)", gotLocked, err)
	}
}

// ============================================================================
// 5. Benchmarks (`BenchmarkReplicaRouter*`)
// ============================================================================

func BenchmarkReplicaRouterRead(b *testing.B) {
	ctx := context.Background()
	primary := newRouterMockBackend("primary")
	r1 := newRouterMockBackend("r1")
	r2 := newRouterMockBackend("r2")
	r3 := newRouterMockBackend("r3")

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(b, rawsql.Postgres),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "r1", DB: r1.openDB(b, rawsql.Postgres), Weight: 3, AppliedLSN: 100},
			{Name: "r2", DB: r2.openDB(b, rawsql.Postgres), Weight: 2, AppliedLSN: 100},
			{Name: "r3", DB: r3.openDB(b, rawsql.Postgres), Weight: 1, AppliedLSN: 100},
		},
	})
	if err != nil {
		b.Fatalf("NewReplicaRouter: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := router.Query(ctx, "SELECT node, ver FROM kv WHERE id = ?", int64(1))
		if err != nil {
			b.Fatalf("Query: %v", err)
		}
		_ = rows.Close()
	}
}

func BenchmarkReplicaRouterCausalReadYourWrites(b *testing.B) {
	primary := newRouterMockBackend("primary")
	r1 := newRouterMockBackend("r1")
	r2 := newRouterMockBackend("r2")

	router, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary: primary.openDB(b, rawsql.Postgres),
		Replicas: []rawsql.ReplicaEndpoint{
			{Name: "r1", DB: r1.openDB(b, rawsql.Postgres), Weight: 2, AppliedLSN: 500},
			{Name: "r2", DB: r2.openDB(b, rawsql.Postgres), Weight: 1, AppliedLSN: 450},
		},
	})
	if err != nil {
		b.Fatalf("NewReplicaRouter: %v", err)
	}
	causalCtx := rawsql.WithCausalToken(context.Background(), 500)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := router.Query(causalCtx, "SELECT node, ver FROM kv WHERE id = ?", int64(1))
		if err != nil {
			b.Fatalf("Query: %v", err)
		}
		_ = rows.Close()
	}
}
