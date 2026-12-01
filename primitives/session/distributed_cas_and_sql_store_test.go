package session_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

// ============================================================================
// 1. In-Memory AtomicKVBackend Test Harness (Simulating Multi-Node Redis CAS)
// ============================================================================

type atomicKVTestBackend struct {
	mu      sync.Mutex
	strings map[string]string
	sets    map[string]map[string]struct{}
	failErr error
}

func newAtomicKVTestBackend() *atomicKVTestBackend {
	return &atomicKVTestBackend{
		strings: make(map[string]string),
		sets:    make(map[string]map[string]struct{}),
	}
}

func (b *atomicKVTestBackend) GetContext(_ context.Context, key string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return "", false, b.failErr
	}
	v, ok := b.strings[key]
	return v, ok, nil
}

func (b *atomicKVTestBackend) SetContext(_ context.Context, key, val string, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return b.failErr
	}
	b.strings[key] = val
	return nil
}

func (b *atomicKVTestBackend) DelContext(_ context.Context, keys ...string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return 0, b.failErr
	}
	removed := 0
	for _, k := range keys {
		if _, ok := b.strings[k]; ok {
			delete(b.strings, k)
			removed++
		}
		if _, ok := b.sets[k]; ok {
			delete(b.sets, k)
			removed++
		}
	}
	return removed, nil
}

func (b *atomicKVTestBackend) SetNXContext(_ context.Context, key, val string, _ time.Duration) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return false, b.failErr
	}
	if _, exists := b.strings[key]; exists {
		return false, nil
	}
	b.strings[key] = val
	return true, nil
}

func (b *atomicKVTestBackend) CompareAndSwapContext(_ context.Context, key, expectedVal, nextVal string, _ time.Duration) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return false, b.failErr
	}
	cur, exists := b.strings[key]
	if !exists || cur != expectedVal {
		return false, nil
	}
	b.strings[key] = nextVal
	return true, nil
}

func (b *atomicKVTestBackend) IncrContext(_ context.Context, key string, _ time.Duration) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return 0, b.failErr
	}
	var cur uint64
	if raw, ok := b.strings[key]; ok && raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return 0, err
		}
		cur = v
	}
	next := cur + 1
	b.strings[key] = strconv.FormatUint(next, 10)
	return next, nil
}

func (b *atomicKVTestBackend) SetAddContext(_ context.Context, key string, members []string, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return b.failErr
	}
	s := b.sets[key]
	if s == nil {
		s = make(map[string]struct{})
		b.sets[key] = s
	}
	for _, m := range members {
		s[m] = struct{}{}
	}
	return nil
}

func (b *atomicKVTestBackend) SetRemContext(_ context.Context, key string, members ...string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return b.failErr
	}
	s := b.sets[key]
	if s == nil {
		return nil
	}
	for _, m := range members {
		delete(s, m)
	}
	return nil
}

func (b *atomicKVTestBackend) SetMembersContext(_ context.Context, key string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return nil, b.failErr
	}
	s := b.sets[key]
	out := make([]string, 0, len(s))
	for m := range s {
		out = append(out, m)
	}
	slices.Sort(out)
	return out, nil
}

var _ session.AtomicKVBackend = (*atomicKVTestBackend)(nil)

// ============================================================================
// 2. Zero-Dependency Isolated database/sql/driver Harness for SQLStore
// ============================================================================

type memSessionRow struct {
	id           string
	userID       string
	version      int64
	payload      string
	lastActiveNs int64
	expiresNs    int64
	absExpiresNs int64
}

type memSQLState struct {
	mu          sync.Mutex
	sessions    map[string]memSessionRow
	revocations map[string]int64
	epochs      map[string]int64
}

var (
	memSQLDriverOnce sync.Once
	memSQLRegistryMu sync.Mutex
	memSQLRegistry   = make(map[string]*memSQLState)
	memSQLSeq        atomic.Uint64
)

type memSQLDriver struct{}

func (d *memSQLDriver) Open(dsn string) (driver.Conn, error) {
	memSQLRegistryMu.Lock()
	st := memSQLRegistry[dsn]
	if st == nil {
		st = &memSQLState{
			sessions:    make(map[string]memSessionRow),
			revocations: make(map[string]int64),
			epochs:      make(map[string]int64),
		}
		memSQLRegistry[dsn] = st
	}
	memSQLRegistryMu.Unlock()
	return &memSQLConn{state: st}, nil
}

type memSQLConn struct {
	state *memSQLState
}

func (c *memSQLConn) Prepare(query string) (driver.Stmt, error) {
	return &memSQLStmt{conn: c, query: query}, nil
}
func (c *memSQLConn) Close() error              { return nil }
func (c *memSQLConn) Begin() (driver.Tx, error) { return &memSQLTx{}, nil }

type memSQLTx struct{}

func (t *memSQLTx) Commit() error   { return nil }
func (t *memSQLTx) Rollback() error { return nil }

type memSQLStmt struct {
	conn  *memSQLConn
	query string
}

func (s *memSQLStmt) Close() error  { return nil }
func (s *memSQLStmt) NumInput() int { return -1 }

func (s *memSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.ExecContext(context.Background(), s.query, nv)
}

func (s *memSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.QueryContext(context.Background(), s.query, nv)
}

type memSQLResult int64

func (r memSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (r memSQLResult) RowsAffected() (int64, error) { return int64(r), nil }

func asInt64(v any) int64 {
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

func (c *memSQLConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	q := strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	upper := strings.ToUpper(q)

	c.state.mu.Lock()
	defer c.state.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "CREATE TABLE"), strings.HasPrefix(upper, "CREATE INDEX"):
		return memSQLResult(0), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "SESSION_REVOCATIONS"):
		id := fmt.Sprint(args[0].Value)
		expNs := asInt64(args[1].Value)
		if _, exists := c.state.revocations[id]; exists {
			return nil, errors.New("unique constraint violation on session_revocations.id")
		}
		c.state.revocations[id] = expNs
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SESSION_REVOCATIONS"):
		expNs := asInt64(args[0].Value)
		id := fmt.Sprint(args[1].Value)
		if _, exists := c.state.revocations[id]; !exists {
			return memSQLResult(0), nil
		}
		c.state.revocations[id] = expNs
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "DELETE FROM") && strings.Contains(upper, "SESSION_REVOCATIONS"):
		if len(args) == 2 {
			id := fmt.Sprint(args[0].Value)
			cutoff := asInt64(args[1].Value)
			if exp, ok := c.state.revocations[id]; ok && exp <= cutoff {
				delete(c.state.revocations, id)
				return memSQLResult(1), nil
			}
			return memSQLResult(0), nil
		}
		cutoff := asInt64(args[0].Value)
		var n int64
		for id, exp := range c.state.revocations {
			if exp <= cutoff {
				delete(c.state.revocations, id)
				n++
			}
		}
		return memSQLResult(n), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "SESSION_EPOCHS"):
		uid := fmt.Sprint(args[0].Value)
		ep := asInt64(args[1].Value)
		if _, exists := c.state.epochs[uid]; exists {
			return nil, errors.New("unique constraint violation on session_epochs.user_id")
		}
		c.state.epochs[uid] = ep
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SESSION_EPOCHS"):
		nextEp := asInt64(args[0].Value)
		uid := fmt.Sprint(args[1].Value)
		expectEp := asInt64(args[2].Value)
		cur, exists := c.state.epochs[uid]
		if !exists || cur != expectEp {
			return memSQLResult(0), nil
		}
		c.state.epochs[uid] = nextEp
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "SESSIONS"):
		id := fmt.Sprint(args[0].Value)
		if _, exists := c.state.sessions[id]; exists {
			return nil, errors.New("unique constraint violation on sessions.id")
		}
		c.state.sessions[id] = memSessionRow{
			id:           id,
			userID:       fmt.Sprint(args[1].Value),
			version:      asInt64(args[2].Value),
			payload:      fmt.Sprint(args[3].Value),
			lastActiveNs: asInt64(args[4].Value),
			expiresNs:    asInt64(args[5].Value),
			absExpiresNs: asInt64(args[6].Value),
		}
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SESSIONS"):
		id := fmt.Sprint(args[6].Value)
		expectVer := asInt64(args[7].Value)
		cur, exists := c.state.sessions[id]
		if !exists || cur.version != expectVer {
			return memSQLResult(0), nil
		}
		c.state.sessions[id] = memSessionRow{
			id:           id,
			userID:       fmt.Sprint(args[0].Value),
			version:      asInt64(args[1].Value),
			payload:      fmt.Sprint(args[2].Value),
			lastActiveNs: asInt64(args[3].Value),
			expiresNs:    asInt64(args[4].Value),
			absExpiresNs: asInt64(args[5].Value),
		}
		return memSQLResult(1), nil

	case strings.HasPrefix(upper, "DELETE FROM") && strings.Contains(upper, "SESSIONS"):
		if strings.Contains(upper, "EXPIRES_UNIX_NS <=") {
			nowNs := asInt64(args[0].Value)
			absCutoff := asInt64(args[1].Value)
			var n int64
			for id, row := range c.state.sessions {
				if row.expiresNs <= nowNs || (row.absExpiresNs > 0 && row.absExpiresNs <= absCutoff) {
					delete(c.state.sessions, id)
					n++
				}
			}
			return memSQLResult(n), nil
		}
		id := fmt.Sprint(args[0].Value)
		if _, exists := c.state.sessions[id]; exists {
			delete(c.state.sessions, id)
			return memSQLResult(1), nil
		}
		return memSQLResult(0), nil
	}

	return nil, fmt.Errorf("unsupported SQL exec in test harness: %s", q)
}

func (c *memSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q := strings.Join(strings.Fields(strings.TrimSpace(query)), " ")
	upper := strings.ToUpper(q)

	c.state.mu.Lock()
	defer c.state.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "SELECT EXPIRES_UNIX_NS FROM") && strings.Contains(upper, "SESSION_REVOCATIONS"):
		id := fmt.Sprint(args[0].Value)
		exp, ok := c.state.revocations[id]
		if !ok {
			return &memSQLRows{cols: []string{"expires_unix_ns"}}, nil
		}
		return &memSQLRows{
			cols: []string{"expires_unix_ns"},
			rows: [][]driver.Value{{exp}},
		}, nil

	case strings.HasPrefix(upper, "SELECT EPOCH FROM") && strings.Contains(upper, "SESSION_EPOCHS"):
		uid := fmt.Sprint(args[0].Value)
		ep, ok := c.state.epochs[uid]
		if !ok {
			return &memSQLRows{cols: []string{"epoch"}}, nil
		}
		return &memSQLRows{
			cols: []string{"epoch"},
			rows: [][]driver.Value{{ep}},
		}, nil

	case strings.HasPrefix(upper, "SELECT VERSION, PAYLOAD FROM") && strings.Contains(upper, "SESSIONS"):
		id := fmt.Sprint(args[0].Value)
		row, ok := c.state.sessions[id]
		if !ok {
			return &memSQLRows{cols: []string{"version", "payload"}}, nil
		}
		return &memSQLRows{
			cols: []string{"version", "payload"},
			rows: [][]driver.Value{{row.version, row.payload}},
		}, nil

	case strings.HasPrefix(upper, "SELECT VERSION FROM") && strings.Contains(upper, "SESSIONS"):
		id := fmt.Sprint(args[0].Value)
		row, ok := c.state.sessions[id]
		if !ok {
			return &memSQLRows{cols: []string{"version"}}, nil
		}
		return &memSQLRows{
			cols: []string{"version"},
			rows: [][]driver.Value{{row.version}},
		}, nil

	case strings.HasPrefix(upper, "SELECT ID, VERSION, PAYLOAD FROM") && strings.Contains(upper, "WHERE USER_ID ="):
		uid := fmt.Sprint(args[0].Value)
		var matched []memSessionRow
		for _, r := range c.state.sessions {
			if r.userID == uid {
				matched = append(matched, r)
			}
		}
		slices.SortFunc(matched, func(a, b memSessionRow) int {
			if b.lastActiveNs > a.lastActiveNs {
				return 1
			}
			if b.lastActiveNs < a.lastActiveNs {
				return -1
			}
			return 0
		})
		out := make([][]driver.Value, len(matched))
		for i, r := range matched {
			out[i] = []driver.Value{r.id, r.version, r.payload}
		}
		return &memSQLRows{
			cols: []string{"id", "version", "payload"},
			rows: out,
		}, nil
	}

	return nil, fmt.Errorf("unsupported SQL query in test harness: %s", q)
}

type memSQLRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *memSQLRows) Columns() []string { return r.cols }
func (r *memSQLRows) Close() error      { return nil }
func (r *memSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openIsolatedTestSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	memSQLDriverOnce.Do(func() {
		sql.Register("rawgo_session_mem_sql", &memSQLDriver{})
	})
	dsn := fmt.Sprintf("mem_sql_%d", memSQLSeq.Add(1))
	db, err := sql.Open("rawgo_session_mem_sql", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newIsolatedTestSQLStore(t *testing.T, dialect session.SQLDialect) *session.SQLStore {
	t.Helper()
	db := openIsolatedTestSQLDB(t)
	st, err := session.NewSQLStore(context.Background(), db, session.SQLStoreOptions{
		TablePrefix: "test_",
		Dialect:     dialect,
	})
	if err != nil {
		t.Fatalf("NewSQLStore: %v", err)
	}
	return st
}

// ============================================================================
// 3. Multi-Node Distributed CAS, Strict Conflict & Fleet Epoch Contention Tests
// ============================================================================

func TestMultiNodeAtomicKVStoreConcurrentMergeStrictAndEpoch(t *testing.T) {
	sharedBackend := newAtomicKVTestBackend()
	storeA := session.NewContextKVStore(sharedBackend, "cluster:sess:")
	storeB := session.NewContextKVStore(sharedBackend, "cluster:sess:")
	secret := []byte("multi-node-atomic-kv-secret-32b!")

	mgrA, err := session.NewManager(session.Options{
		Store:             storeA,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
	})
	if err != nil {
		t.Fatalf("NewManager A: %v", err)
	}
	mgrB, err := session.NewManager(session.Options{
		Store:             storeB,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
	})
	if err != nil {
		t.Fatalf("NewManager B: %v", err)
	}

	// 1. Seed initial authenticated session on Node A
	reqInit := httptest.NewRequest(http.MethodPost, "/login", nil)
	sInit, err := mgrA.LoadRequest(reqInit)
	if err != nil {
		t.Fatalf("LoadRequest init: %v", err)
	}
	sInit.SetUserID("user-distributed-kv")
	sInit.Set("seed", "ok")
	recInit := httptest.NewRecorder()
	if err := mgrA.Commit(reqInit.Context(), recInit, sInit); err != nil {
		t.Fatalf("Commit init: %v", err)
	}
	cookie := recInit.Result().Cookies()[0]

	// 2. Barrier-synchronized 16 concurrent writers split across Node A and Node B
	const writers = 16
	loaded := make([]*session.Session, writers)
	for i := 0; i < writers; i++ {
		r := httptest.NewRequest(http.MethodPost, "/mutate", nil)
		r.AddCookie(cookie)
		mgr := mgrA
		if i%2 == 1 {
			mgr = mgrB
		}
		s, lErr := mgr.LoadRequest(r)
		if lErr != nil {
			t.Fatalf("LoadRequest writer %d: %v", i, lErr)
		}
		s.Set(fmt.Sprintf("k_%02d", i), fmt.Sprintf("val_%02d", i))
		loaded[i] = s
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			mgr := mgrA
			if idx%2 == 1 {
				mgr = mgrB
			}
			if cErr := mgr.Commit(context.Background(), httptest.NewRecorder(), loaded[idx]); cErr != nil {
				errs <- fmt.Errorf("writer %d commit: %w", idx, cErr)
			}
		}(i)
	}
	close(startBarrier)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// Verify Node B sees all 16 concurrent keys + seed with zero lost updates and Version == 17!
	reqVerify := httptest.NewRequest(http.MethodGet, "/verify", nil)
	reqVerify.AddCookie(cookie)
	sVerify, err := mgrB.LoadRequest(reqVerify)
	if err != nil {
		t.Fatalf("LoadRequest verify: %v", err)
	}
	for i := 0; i < writers; i++ {
		k := fmt.Sprintf("k_%02d", i)
		want := fmt.Sprintf("val_%02d", i)
		if got := sVerify.Get(k); got != want {
			t.Fatalf("lost cross-node concurrent update for %s: got %q, want %q (all=%v)", k, got, want, sVerify.All())
		}
	}
	if sVerify.Version() != uint64(1+writers) {
		t.Fatalf("expected Version=%d after %d atomic CAS merges, got %d", 1+writers, writers, sVerify.Version())
	}

	// 3. Cross-node ConcurrencyStrictVersion conflict detection
	strictA, _ := session.NewManager(session.Options{
		Store:             storeA,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyStrictVersion,
	})
	strictB, _ := session.NewManager(session.Options{
		Store:             storeB,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyStrictVersion,
	})
	rSA := httptest.NewRequest(http.MethodPost, "/strict-a", nil)
	rSA.AddCookie(cookie)
	sSA, _ := strictA.LoadRequest(rSA)

	rSB := httptest.NewRequest(http.MethodPost, "/strict-b", nil)
	rSB.AddCookie(cookie)
	sSB, _ := strictB.LoadRequest(rSB)

	sSA.Set("strict_winner", "nodeA")
	sSB.Set("strict_loser", "nodeB")

	strictBarrier := make(chan struct{})
	var strictWG sync.WaitGroup
	var errA, errB error
	strictWG.Add(2)
	go func() {
		defer strictWG.Done()
		<-strictBarrier
		errA = strictA.Commit(context.Background(), httptest.NewRecorder(), sSA)
	}()
	go func() {
		defer strictWG.Done()
		<-strictBarrier
		errB = strictB.Commit(context.Background(), httptest.NewRecorder(), sSB)
	}()
	close(strictBarrier)
	strictWG.Wait()

	if (errA == nil && errB == nil) || (errA != nil && errB != nil) {
		t.Fatalf("expected exactly one strict winner and one ErrSessionConflict loser; got errA=%v errB=%v", errA, errB)
	}
	if errA != nil && !errors.Is(errA, session.ErrSessionConflict) {
		t.Fatalf("expected loser errA to be ErrSessionConflict, got %v", errA)
	}
	if errB != nil && !errors.Is(errB, session.ErrSessionConflict) {
		t.Fatalf("expected loser errB to be ErrSessionConflict, got %v", errB)
	}

	// 4. 32 concurrent BumpUserSecurityEpoch calls across Node A & Node B produce unique 1..32
	const epochBumps = 32
	seenEpochs := make([]uint64, epochBumps)
	epBarrier := make(chan struct{})
	var epWG sync.WaitGroup
	for i := 0; i < epochBumps; i++ {
		epWG.Add(1)
		go func(idx int) {
			defer epWG.Done()
			<-epBarrier
			mgr := mgrA
			if idx%2 == 1 {
				mgr = mgrB
			}
			ep, bErr := mgr.BumpUserSecurityEpoch(context.Background(), "user-distributed-kv")
			if bErr != nil {
				t.Errorf("BumpUserSecurityEpoch %d: %v", idx, bErr)
				return
			}
			seenEpochs[idx] = ep
		}(i)
	}
	close(epBarrier)
	epWG.Wait()

	slices.Sort(seenEpochs)
	for i := 0; i < epochBumps; i++ {
		if seenEpochs[i] != uint64(i+1) {
			t.Fatalf("non-atomic epoch sequence at index %d: got %v", i, seenEpochs)
		}
	}

	// Verify cookie stamped at epoch 0 is immediately rejected on Node B with ErrSessionEpochRevoked!
	reqRevoked := httptest.NewRequest(http.MethodGet, "/after-epoch-bump", nil)
	reqRevoked.AddCookie(cookie)
	sAfterBump, revErr := mgrB.LoadRequest(reqRevoked)
	if !errors.Is(revErr, session.ErrSessionEpochRevoked) || sAfterBump != nil {
		t.Fatalf("expected ErrSessionEpochRevoked on Node B, got sess=%v err=%v", sAfterBump, revErr)
	}
}

func TestMultiNodeSQLStoreConcurrentMergeStrictEpochAndCleanup(t *testing.T) {
	db := openIsolatedTestSQLDB(t)

	// Reject SQL injection in TablePrefix
	if _, err := session.NewSQLStore(context.Background(), db, session.SQLStoreOptions{
		TablePrefix: "bad; DROP TABLE sessions;--",
	}); err == nil {
		t.Fatal("expected invalid TablePrefix to be rejected")
	}

	clock := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		clock = clock.Add(d)
		clockMu.Unlock()
	}

	// Node A uses "?" placeholders; Node B uses "$1" PostgreSQL-style numbered placeholders against the same DB.
	sqlStoreA, err := session.NewSQLStore(context.Background(), db, session.SQLStoreOptions{
		TablePrefix: "cluster_",
		Dialect:     session.SQLDialectQuestion,
		Now:         nowFn,
	})
	if err != nil {
		t.Fatalf("NewSQLStore A: %v", err)
	}
	sqlStoreB, err := session.NewSQLStore(context.Background(), db, session.SQLStoreOptions{
		TablePrefix:    "cluster_",
		Dialect:        session.SQLDialectDollar,
		SkipSchemaInit: true,
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewSQLStore B: %v", err)
	}

	secret := []byte("multi-node-sql-store-secret-32b!")
	mgrA, _ := session.NewManager(session.Options{
		Store:             sqlStoreA,
		Secret:            secret,
		IdleTimeout:       30 * time.Minute,
		AbsoluteLifetime:  2 * time.Hour,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
		Now:               nowFn,
	})
	mgrB, _ := session.NewManager(session.Options{
		Store:             sqlStoreB,
		Secret:            secret,
		IdleTimeout:       30 * time.Minute,
		AbsoluteLifetime:  2 * time.Hour,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
		Now:               nowFn,
	})

	// 1. Seed session on SQL Node A
	r0 := httptest.NewRequest(http.MethodPost, "/sql-login", nil)
	s0, _ := mgrA.LoadRequest(r0)
	s0.SetUserID("user-sql-cluster")
	s0.Set("tenant", "acme")
	rec0 := httptest.NewRecorder()
	if err := mgrA.Commit(r0.Context(), rec0, s0); err != nil {
		t.Fatalf("SQL Commit 0: %v", err)
	}
	cookie := rec0.Result().Cookies()[0]

	// 2. 16 concurrent cross-node SQL writers under ConcurrencyLastWriteWins
	const writers = 16
	sessions := make([]*session.Session, writers)
	for i := 0; i < writers; i++ {
		r := httptest.NewRequest(http.MethodPost, "/sql-write", nil)
		r.AddCookie(cookie)
		mgr := mgrA
		if i%2 == 1 {
			mgr = mgrB
		}
		s, lErr := mgr.LoadRequest(r)
		if lErr != nil {
			t.Fatalf("SQL LoadRequest %d: %v", i, lErr)
		}
		s.Set(fmt.Sprintf("sql_k_%02d", i), fmt.Sprintf("v_%02d", i))
		sessions[i] = s
	}

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			mgr := mgrA
			if idx%2 == 1 {
				mgr = mgrB
			}
			if cErr := mgr.Commit(context.Background(), httptest.NewRecorder(), sessions[idx]); cErr != nil {
				t.Errorf("SQL concurrent Commit %d: %v", idx, cErr)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	rCheck := httptest.NewRequest(http.MethodGet, "/sql-check", nil)
	rCheck.AddCookie(cookie)
	sCheck, err := mgrB.LoadRequest(rCheck)
	if err != nil {
		t.Fatalf("SQL verify LoadRequest: %v", err)
	}
	for i := 0; i < writers; i++ {
		k := fmt.Sprintf("sql_k_%02d", i)
		if got := sCheck.Get(k); got != fmt.Sprintf("v_%02d", i) {
			t.Fatalf("lost SQL concurrent update for %s: got %q", k, got)
		}
	}
	if sCheck.Version() != uint64(1+writers) {
		t.Fatalf("expected SQL Version=%d, got %d", 1+writers, sCheck.Version())
	}

	// 3. Cross-node SQL ConcurrencyStrictVersion conflict
	strictA, _ := session.NewManager(session.Options{
		Store:             sqlStoreA,
		Secret:            secret,
		IdleTimeout:       30 * time.Minute,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyStrictVersion,
		Now:               nowFn,
	})
	strictB, _ := session.NewManager(session.Options{
		Store:             sqlStoreB,
		Secret:            secret,
		IdleTimeout:       30 * time.Minute,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyStrictVersion,
		Now:               nowFn,
	})
	ra := httptest.NewRequest(http.MethodPost, "/a", nil)
	ra.AddCookie(cookie)
	sa, _ := strictA.LoadRequest(ra)
	rb := httptest.NewRequest(http.MethodPost, "/b", nil)
	rb.AddCookie(cookie)
	sb, _ := strictB.LoadRequest(rb)

	sa.Set("strict", "A")
	sb.Set("strict", "B")
	if err := strictA.Commit(context.Background(), httptest.NewRecorder(), sa); err != nil {
		t.Fatalf("strictA Commit: %v", err)
	}
	if err := strictB.Commit(context.Background(), httptest.NewRecorder(), sb); !errors.Is(err, session.ErrSessionConflict) {
		t.Fatalf("expected strictB Commit to fail with ErrSessionConflict, got %v", err)
	}

	// 4. 32 concurrent BumpUserSecurityEpoch calls across SQL Node A & Node B
	const bumps = 32
	epochs := make([]uint64, bumps)
	epBarrier := make(chan struct{})
	var epWG sync.WaitGroup
	for i := 0; i < bumps; i++ {
		epWG.Add(1)
		go func(idx int) {
			defer epWG.Done()
			<-epBarrier
			st := sqlStoreA
			if idx%2 == 1 {
				st = sqlStoreB
			}
			ep, bErr := st.BumpUserSecurityEpoch(context.Background(), "user-sql-cluster")
			if bErr != nil {
				t.Errorf("SQL BumpUserSecurityEpoch %d: %v", idx, bErr)
				return
			}
			epochs[idx] = ep
		}(i)
	}
	close(epBarrier)
	epWG.Wait()
	slices.Sort(epochs)
	for i := 0; i < bumps; i++ {
		if epochs[i] != uint64(i+1) {
			t.Fatalf("unexpected SQL epoch sequence at %d: %v", i, epochs)
		}
	}

	// 5. CleanupExpired reaps expired SQL session rows
	advance(31 * time.Minute)
	reaped, err := sqlStoreB.CleanupExpired(context.Background(), nowFn())
	if err != nil || reaped != 1 {
		t.Fatalf("SQL CleanupExpired = (%d, %v), want (1, nil)", reaped, err)
	}
}

func TestDefaultTouchIntervalZeroConcurrentMiddlewareRebasePreservesAllWrites(t *testing.T) {
	sharedBackend := newAtomicKVTestBackend()
	storeA := session.NewContextKVStore(sharedBackend, "touch0:sess:")
	storeB := session.NewContextKVStore(sharedBackend, "touch0:sess:")
	secret := []byte("touch-interval-zero-secret-32b!!")

	// Explicitly leave TouchInterval == 0 (eager touch Save inside LoadRequest)
	mgrA, _ := session.NewManager(session.Options{Store: storeA, Secret: secret})
	mgrB, _ := session.NewManager(session.Options{Store: storeB, Secret: secret})

	makeHandler := func(mgr *session.Manager) http.Handler {
		return mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := session.FromContext(r.Context())
			if r.URL.Path == "/init" {
				s.SetUserID("u-touch0")
				s.Set("seed", "1")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			k := r.URL.Query().Get("k")
			v := r.URL.Query().Get("v")
			if k != "" {
				s.Set(k, v)
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	hA := makeHandler(mgrA)
	hB := makeHandler(mgrB)

	initW := httptest.NewRecorder()
	hA.ServeHTTP(initW, httptest.NewRequest(http.MethodPost, "/init", nil))
	ck := initW.Result().Cookies()[0]

	const n = 16
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/set?k=tk_%02d&v=tv_%02d", idx, idx), nil)
			req.AddCookie(ck)
			rec := httptest.NewRecorder()
			h := hA
			if idx%2 == 1 {
				h = hB
			}
			<-barrier
			h.ServeHTTP(rec, req)
		}(i)
	}
	close(barrier)
	wg.Wait()

	checkReq := httptest.NewRequest(http.MethodGet, "/check", nil)
	checkReq.AddCookie(ck)
	sCheck, err := mgrB.LoadRequest(checkReq)
	if err != nil {
		t.Fatalf("LoadRequest check: %v", err)
	}
	for i := 0; i < n; i++ {
		k := fmt.Sprintf("tk_%02d", i)
		want := fmt.Sprintf("tv_%02d", i)
		if got := sCheck.Get(k); got != want {
			t.Fatalf("TouchInterval=0 lost concurrent key %s: got %q, want %q (all=%v)", k, got, want, sCheck.All())
		}
	}
}
