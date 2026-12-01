package scheduler_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

// ============================================================================
// 1. Isolated Zero-Dependency AtomicLeaseKV & SQL Driver Test Harnesses
// ============================================================================

type memAtomicLeaseKV struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemAtomicLeaseKV() *memAtomicLeaseKV {
	return &memAtomicLeaseKV{data: make(map[string]string)}
}

func (m *memAtomicLeaseKV) GetContext(_ context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	return v, ok, nil
}

func (m *memAtomicLeaseKV) SetNXContext(_ context.Context, key, val string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.data[key]; exists {
		return false, nil
	}
	m.data[key] = val
	return true, nil
}

func (m *memAtomicLeaseKV) CompareAndSwapContext(_ context.Context, key, expectedVal, nextVal string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.data[key]
	if !ok || cur != expectedVal {
		return false, nil
	}
	m.data[key] = nextVal
	return true, nil
}

type memLeaseSQLRow struct {
	scheduleID   string
	epoch        int64
	held         int
	ownerID      string
	occurrenceID string
	expiresNs    int64
}

type memLeaseSQLState struct {
	mu   sync.Mutex
	rows map[string]memLeaseSQLRow
}

var (
	memLeaseSQLOnce sync.Once
	memLeaseSQLMu   sync.Mutex
	memLeaseSQLMap  = make(map[string]*memLeaseSQLState)
	memLeaseSQLSeq  atomic.Uint64
)

type memLeaseSQLDriver struct{}

func (d *memLeaseSQLDriver) Open(dsn string) (driver.Conn, error) {
	memLeaseSQLMu.Lock()
	st := memLeaseSQLMap[dsn]
	if st == nil {
		st = &memLeaseSQLState{rows: make(map[string]memLeaseSQLRow)}
		memLeaseSQLMap[dsn] = st
	}
	memLeaseSQLMu.Unlock()
	return &memLeaseSQLConn{st: st}, nil
}

type memLeaseSQLConn struct {
	st *memLeaseSQLState
}

func (c *memLeaseSQLConn) Prepare(q string) (driver.Stmt, error) {
	return &memLeaseSQLStmt{conn: c, q: q}, nil
}
func (c *memLeaseSQLConn) Close() error              { return nil }
func (c *memLeaseSQLConn) Begin() (driver.Tx, error) { return &memLeaseSQLTx{}, nil }

type memLeaseSQLTx struct{}

func (t *memLeaseSQLTx) Commit() error   { return nil }
func (t *memLeaseSQLTx) Rollback() error { return nil }

type memLeaseSQLStmt struct {
	conn *memLeaseSQLConn
	q    string
}

func (s *memLeaseSQLStmt) Close() error  { return nil }
func (s *memLeaseSQLStmt) NumInput() int { return -1 }

func (s *memLeaseSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.ExecContext(context.Background(), s.q, nv)
}

func (s *memLeaseSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.QueryContext(context.Background(), s.q, nv)
}

type memLeaseSQLResult int64

func (r memLeaseSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (r memLeaseSQLResult) RowsAffected() (int64, error) { return int64(r), nil }

func toLeaseInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case uint64:
		return int64(x)
	default:
		n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64)
		return n
	}
}

func (c *memLeaseSQLConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	q := strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	upper := strings.ToUpper(q)

	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "CREATE TABLE"):
		return memLeaseSQLResult(0), nil

	case strings.HasPrefix(upper, "INSERT INTO"):
		sid := fmt.Sprint(args[0].Value)
		if _, exists := c.st.rows[sid]; exists {
			return nil, errors.New("unique constraint violation on schedule_id")
		}
		c.st.rows[sid] = memLeaseSQLRow{
			scheduleID:   sid,
			epoch:        toLeaseInt64(args[1].Value),
			held:         int(toLeaseInt64(args[2].Value)),
			ownerID:      fmt.Sprint(args[3].Value),
			occurrenceID: fmt.Sprint(args[4].Value),
			expiresNs:    toLeaseInt64(args[5].Value),
		}
		return memLeaseSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET EXPIRES_UNIX_NS ="):
		nextExp := toLeaseInt64(args[0].Value)
		sid := fmt.Sprint(args[1].Value)
		ep := toLeaseInt64(args[2].Value)
		owner := fmt.Sprint(args[3].Value)
		nowNs := toLeaseInt64(args[4].Value)
		row, ok := c.st.rows[sid]
		if !ok || row.held != 1 || row.epoch != ep || row.ownerID != owner || row.expiresNs <= nowNs {
			return memLeaseSQLResult(0), nil
		}
		row.expiresNs = nextExp
		c.st.rows[sid] = row
		return memLeaseSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET HELD = 0"):
		sid := fmt.Sprint(args[0].Value)
		ep := toLeaseInt64(args[1].Value)
		row, ok := c.st.rows[sid]
		if !ok || row.epoch != ep {
			return memLeaseSQLResult(0), nil
		}
		row.held = 0
		c.st.rows[sid] = row
		return memLeaseSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET EPOCH =") && len(args) == 7:
		nextEp := toLeaseInt64(args[0].Value)
		held := int(toLeaseInt64(args[1].Value))
		owner := fmt.Sprint(args[2].Value)
		occ := fmt.Sprint(args[3].Value)
		expNs := toLeaseInt64(args[4].Value)
		sid := fmt.Sprint(args[5].Value)
		expectEp := toLeaseInt64(args[6].Value)
		row, ok := c.st.rows[sid]
		if !ok || row.epoch != expectEp {
			return memLeaseSQLResult(0), nil
		}
		c.st.rows[sid] = memLeaseSQLRow{
			scheduleID:   sid,
			epoch:        nextEp,
			held:         held,
			ownerID:      owner,
			occurrenceID: occ,
			expiresNs:    expNs,
		}
		return memLeaseSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET EPOCH =") && len(args) == 6:
		nextEp := toLeaseInt64(args[0].Value)
		owner := fmt.Sprint(args[1].Value)
		occ := fmt.Sprint(args[2].Value)
		expNs := toLeaseInt64(args[3].Value)
		sid := fmt.Sprint(args[4].Value)
		expectEp := toLeaseInt64(args[5].Value)
		row, ok := c.st.rows[sid]
		if !ok || row.epoch != expectEp {
			return memLeaseSQLResult(0), nil
		}
		c.st.rows[sid] = memLeaseSQLRow{
			scheduleID:   sid,
			epoch:        nextEp,
			held:         1,
			ownerID:      owner,
			occurrenceID: occ,
			expiresNs:    expNs,
		}
		return memLeaseSQLResult(1), nil
	}
	return nil, fmt.Errorf("unsupported SQL exec in scheduler test harness: %s", q)
}

func (c *memLeaseSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q := strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	upper := strings.ToUpper(q)

	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	sid := fmt.Sprint(args[0].Value)
	row, ok := c.st.rows[sid]

	switch {
	case strings.HasPrefix(upper, "SELECT EPOCH, HELD, OWNER_ID, OCCURRENCE_ID, EXPIRES_UNIX_NS"):
		if !ok {
			return &memLeaseSQLRows{cols: []string{"epoch", "held", "owner_id", "occurrence_id", "expires_unix_ns"}}, nil
		}
		return &memLeaseSQLRows{
			cols: []string{"epoch", "held", "owner_id", "occurrence_id", "expires_unix_ns"},
			rows: [][]driver.Value{{row.epoch, int64(row.held), row.ownerID, row.occurrenceID, row.expiresNs}},
		}, nil

	case strings.HasPrefix(upper, "SELECT EPOCH, HELD, OWNER_ID"):
		if !ok {
			return &memLeaseSQLRows{cols: []string{"epoch", "held", "owner_id"}}, nil
		}
		return &memLeaseSQLRows{
			cols: []string{"epoch", "held", "owner_id"},
			rows: [][]driver.Value{{row.epoch, int64(row.held), row.ownerID}},
		}, nil

	case strings.HasPrefix(upper, "SELECT EPOCH FROM"):
		if !ok {
			return &memLeaseSQLRows{cols: []string{"epoch"}}, nil
		}
		return &memLeaseSQLRows{
			cols: []string{"epoch"},
			rows: [][]driver.Value{{row.epoch}},
		}, nil
	}
	return nil, fmt.Errorf("unsupported SQL query in scheduler test harness: %s", q)
}

type memLeaseSQLRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *memLeaseSQLRows) Columns() []string { return r.cols }
func (r *memLeaseSQLRows) Close() error      { return nil }
func (r *memLeaseSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openTestLeaseSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	memLeaseSQLOnce.Do(func() {
		sql.Register("rawgo_sched_mem_sql", &memLeaseSQLDriver{})
	})
	db, err := sql.Open("rawgo_sched_mem_sql", fmt.Sprintf("sched_lease_%d", memLeaseSQLSeq.Add(1)))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// ============================================================================
// 2. Distributed Lease Contention, Split-Brain Fencing & Multi-Node Scheduler Tests
// ============================================================================

func TestDistributedKVAndSQLLeaseCoordinatorsContentionAndSplitBrainFencing(t *testing.T) {
	t.Run("KVLeaseCoordinator", func(t *testing.T) {
		clk := scheduler.NewManualClock(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
		kv := newMemAtomicLeaseKV()
		base := scheduler.NewKVLeaseCoordinator(kv, scheduler.KVLeaseOptions{
			KeyPrefix: "sched:test:",
			OwnerID:   "node-0",
			Clock:     clk,
		})
		runDistributedLeaseContract(t, clk,
			func(owner string) scheduler.LeaseCoordinator { return base.WithOwner(owner) },
			func(ctx context.Context, sid, occ string, ttl time.Duration) (scheduler.LeaseToken, error) {
				return base.WithOwner("preemptor").ForcePreempt(ctx, sid, occ, ttl)
			},
			func(ctx context.Context, sid string, tok uint64) error {
				return base.ValidateFencingToken(ctx, sid, tok)
			},
		)
	})

	t.Run("SQLLeaseCoordinator_QuestionAndDollarDialects", func(t *testing.T) {
		db := openTestLeaseSQLDB(t)
		if _, err := scheduler.NewSQLLeaseCoordinator(context.Background(), db, scheduler.SQLLeaseOptions{
			TablePrefix: "bad; DROP TABLE--",
		}); err == nil {
			t.Fatal("expected SQL injection table prefix to be rejected")
		}

		clk := scheduler.NewManualClock(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
		sqlQ, err := scheduler.NewSQLLeaseCoordinator(context.Background(), db, scheduler.SQLLeaseOptions{
			TablePrefix: "cluster_",
			Dialect:     scheduler.SQLDialectQuestion,
			OwnerID:     "sql-node-q",
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewSQLLeaseCoordinator(?): %v", err)
		}
		sqlD, err := scheduler.NewSQLLeaseCoordinator(context.Background(), db, scheduler.SQLLeaseOptions{
			TablePrefix:    "cluster_",
			Dialect:        scheduler.SQLDialectDollar,
			OwnerID:        "sql-node-d",
			Clock:          clk,
			SkipSchemaInit: true,
		})
		if err != nil {
			t.Fatalf("NewSQLLeaseCoordinator($): %v", err)
		}

		var idx atomic.Uint64
		runDistributedLeaseContract(t, clk,
			func(owner string) scheduler.LeaseCoordinator {
				if idx.Add(1)%2 == 1 {
					return sqlQ.WithOwner(owner)
				}
				return sqlD.WithOwner(owner)
			},
			func(ctx context.Context, sid, occ string, ttl time.Duration) (scheduler.LeaseToken, error) {
				return sqlD.WithOwner("preemptor").ForcePreempt(ctx, sid, occ, ttl)
			},
			func(ctx context.Context, sid string, tok uint64) error {
				return sqlQ.ValidateFencingToken(ctx, sid, tok)
			},
		)
	})
}

func runDistributedLeaseContract(
	t *testing.T,
	clk *scheduler.ManualClock,
	makeNode func(owner string) scheduler.LeaseCoordinator,
	forcePreempt func(ctx context.Context, sid, occ string, ttl time.Duration) (scheduler.LeaseToken, error),
	validateFence func(ctx context.Context, sid string, tok uint64) error,
) {
	t.Helper()
	ctx := context.Background()

	// 1. 16-node concurrent Acquire contention yields exactly 1 winner at FencingToken=1
	const nodes = 16
	coords := make([]scheduler.LeaseCoordinator, nodes)
	for i := 0; i < nodes; i++ {
		coords[i] = makeNode(fmt.Sprintf("node-%02d", i))
	}

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var winners atomic.Int32
	var winningTok scheduler.LeaseToken
	var winMu sync.Mutex
	var winningCoord scheduler.LeaseCoordinator

	for i := 0; i < nodes; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			tok, ok, err := coords[idx].Acquire(ctx, "nightly-settlement", "occ-1", 10*time.Second)
			if err != nil {
				t.Errorf("Acquire %d error: %v", idx, err)
				return
			}
			if ok {
				winners.Add(1)
				winMu.Lock()
				winningTok = tok
				winningCoord = coords[idx]
				winMu.Unlock()
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 distributed lease winner, got %d", winners.Load())
	}
	if winningTok.FencingToken != 1 {
		t.Fatalf("expected initial FencingToken=1, got %d", winningTok.FencingToken)
	}

	// 2. Active leader renews successfully; after TTL expiry, new leader takes over at FencingToken=2
	renewed, err := winningCoord.Renew(ctx, winningTok, 15*time.Second)
	if err != nil || renewed.FencingToken != 1 {
		t.Fatalf("Renew failed: tok=%+v err=%v", renewed, err)
	}

	clk.Advance(16 * time.Second) // Lease expires ( simulating GC pause on Leader 1 )
	leader2 := makeNode("leader-2")
	tok2, ok, err := leader2.Acquire(ctx, "nightly-settlement", "occ-2", 10*time.Second)
	if err != nil || !ok || tok2.FencingToken != 2 {
		t.Fatalf("expected leader-2 takeover at FencingToken=2, got ok=%v tok=%+v err=%v", ok, tok2, err)
	}

	// 3. Stale Leader 1 wakes up from GC pause: Renew, Release, and ValidateFencingToken MUST ALL reject!
	if _, err := winningCoord.Renew(ctx, renewed, 10*time.Second); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected stale leader Renew to fail with ErrStaleFencingToken, got %v", err)
	}
	if err := winningCoord.Release(ctx, renewed); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected stale leader Release to fail with ErrStaleFencingToken, got %v", err)
	}
	if err := validateFence(ctx, "nightly-settlement", renewed.FencingToken); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected ValidateFencingToken(1 < 2) to fail with ErrStaleFencingToken, got %v", err)
	}
	if err := validateFence(ctx, "nightly-settlement", tok2.FencingToken); err != nil {
		t.Fatalf("expected ValidateFencingToken(2) to succeed, got %v", err)
	}

	// 4. Leader 2 releases cleanly; ForcePreempt advances to FencingToken=3
	if err := leader2.Release(ctx, tok2); err != nil {
		t.Fatalf("leader2.Release: %v", err)
	}
	tok3, err := forcePreempt(ctx, "nightly-settlement", "occ-3", 10*time.Second)
	if err != nil || tok3.FencingToken != 3 {
		t.Fatalf("ForcePreempt = (%+v, %v), want FencingToken=3", tok3, err)
	}
}

func TestTwoNodeSchedulerClusterOnOneServerFailover(t *testing.T) {
	kv := newMemAtomicLeaseKV()
	coordA := scheduler.NewKVLeaseCoordinator(kv, scheduler.KVLeaseOptions{OwnerID: "sched-node-a"})
	coordB := coordA.WithOwner("sched-node-b")

	schedA, err := scheduler.New(scheduler.Options{
		TickResolution:   10 * time.Millisecond,
		LeaseCoordinator: coordA,
		LeaseTTL:         80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("scheduler.New A: %v", err)
	}
	schedB, err := scheduler.New(scheduler.Options{
		TickResolution:   10 * time.Millisecond,
		LeaseCoordinator: coordB,
		LeaseTTL:         80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("scheduler.New B: %v", err)
	}

	var runsA, runsB atomic.Int32
	var maxFence atomic.Uint64
	register := func(s *scheduler.Scheduler, counter *atomic.Int32) {
		_, rErr := s.Register(scheduler.Definition{
			ID:          "cluster-heartbeat",
			Interval:    35 * time.Millisecond,
			OnOneServer: true,
			LeaseTTL:    60 * time.Millisecond,
			Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
				counter.Add(1)
				for {
					cur := maxFence.Load()
					if exec.FencingToken <= cur || maxFence.CompareAndSwap(cur, exec.FencingToken) {
						break
					}
				}
				return nil
			},
		})
		if rErr != nil {
			t.Fatalf("Register: %v", rErr)
		}
	}
	register(schedA, &runsA)
	register(schedB, &runsB)

	ctx := context.Background()
	if err := schedA.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := schedB.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = schedB.Shutdown(ctx) }()

	time.Sleep(130 * time.Millisecond)
	if err := schedA.Shutdown(ctx); err != nil {
		t.Fatalf("schedA.Shutdown: %v", err)
	}

	// After Node A shuts down, Node B continues executing occurrences seamlessly
	beforeB := runsB.Load()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && runsB.Load() <= beforeB {
		time.Sleep(15 * time.Millisecond)
	}
	if runsB.Load() <= beforeB {
		t.Fatalf("expected schedB to take over OnOneServer execution after schedA shutdown (runsA=%d runsB=%d)", runsA.Load(), runsB.Load())
	}
	if maxFence.Load() == 0 {
		t.Fatal("expected positive FencingToken on executed occurrences")
	}
}
