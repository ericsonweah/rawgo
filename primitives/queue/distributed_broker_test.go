package queue_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/queue"
)

// ============================================================================
// 1. Isolated Zero-Dependency AtomicQueueKV & SQL Driver Test Harnesses
// ============================================================================

type memAtomicQueueKV struct {
	mu      sync.Mutex
	strings map[string]string
	sets    map[string]map[string]struct{}
}

func newMemAtomicQueueKV() *memAtomicQueueKV {
	return &memAtomicQueueKV{
		strings: make(map[string]string),
		sets:    make(map[string]map[string]struct{}),
	}
}

func (b *memAtomicQueueKV) GetContext(_ context.Context, key string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.strings[key]
	return v, ok, nil
}

func (b *memAtomicQueueKV) SetContext(_ context.Context, key, val string, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.strings[key] = val
	return nil
}

func (b *memAtomicQueueKV) DelContext(_ context.Context, keys ...string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, k := range keys {
		if _, ok := b.strings[k]; ok {
			delete(b.strings, k)
			n++
		}
		if _, ok := b.sets[k]; ok {
			delete(b.sets, k)
			n++
		}
	}
	return n, nil
}

func (b *memAtomicQueueKV) SetNXContext(_ context.Context, key, val string, _ time.Duration) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.strings[key]; ok {
		return false, nil
	}
	b.strings[key] = val
	return true, nil
}

func (b *memAtomicQueueKV) CompareAndSwapContext(_ context.Context, key, expectedVal, nextVal string, _ time.Duration) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.strings[key]
	if !ok || cur != expectedVal {
		return false, nil
	}
	b.strings[key] = nextVal
	return true, nil
}

func (b *memAtomicQueueKV) IncrContext(_ context.Context, key string, _ time.Duration) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var cur uint64
	if raw, ok := b.strings[key]; ok && raw != "" {
		cur, _ = strconv.ParseUint(raw, 10, 64)
	}
	next := cur + 1
	b.strings[key] = strconv.FormatUint(next, 10)
	return next, nil
}

func (b *memAtomicQueueKV) SetAddContext(_ context.Context, key string, members []string, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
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

func (b *memAtomicQueueKV) SetRemContext(_ context.Context, key string, members ...string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sets[key]; s != nil {
		for _, m := range members {
			delete(s, m)
		}
	}
	return nil
}

func (b *memAtomicQueueKV) SetMembersContext(_ context.Context, key string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sets[key]
	out := make([]string, 0, len(s))
	for m := range s {
		out = append(out, m)
	}
	slices.Sort(out)
	return out, nil
}

type memQueueSQLJobRow struct {
	id             string
	queueName      string
	status         string
	priority       int64
	seq            int64
	runAtNs        int64
	leaseExpiresNs int64
	leaseEpoch     int64
	leaseToken     string
	dedupScope     string
	payload        string
}

type memQueueSQLIdemRow struct {
	scope       string
	jobID       string
	fingerprint string
	expiresNs   int64
}

type memQueueSQLState struct {
	mu   sync.Mutex
	jobs map[string]memQueueSQLJobRow
	idem map[string]memQueueSQLIdemRow
	seq  map[string]int64
}

var (
	memQueueSQLOnce sync.Once
	memQueueSQLMu   sync.Mutex
	memQueueSQLMap  = make(map[string]*memQueueSQLState)
	memQueueSQLSeq  atomic.Uint64
)

type memQueueSQLDriver struct{}

func (d *memQueueSQLDriver) Open(dsn string) (driver.Conn, error) {
	memQueueSQLMu.Lock()
	st := memQueueSQLMap[dsn]
	if st == nil {
		st = &memQueueSQLState{
			jobs: make(map[string]memQueueSQLJobRow),
			idem: make(map[string]memQueueSQLIdemRow),
			seq:  make(map[string]int64),
		}
		memQueueSQLMap[dsn] = st
	}
	memQueueSQLMu.Unlock()
	return &memQueueSQLConn{st: st}, nil
}

type memQueueSQLConn struct{ st *memQueueSQLState }

func (c *memQueueSQLConn) Prepare(q string) (driver.Stmt, error) {
	return &memQueueSQLStmt{conn: c, q: q}, nil
}
func (c *memQueueSQLConn) Close() error              { return nil }
func (c *memQueueSQLConn) Begin() (driver.Tx, error) { return &memQueueSQLTx{}, nil }

type memQueueSQLTx struct{}

func (t *memQueueSQLTx) Commit() error   { return nil }
func (t *memQueueSQLTx) Rollback() error { return nil }

type memQueueSQLStmt struct {
	conn *memQueueSQLConn
	q    string
}

func (s *memQueueSQLStmt) Close() error  { return nil }
func (s *memQueueSQLStmt) NumInput() int { return -1 }

func (s *memQueueSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.ExecContext(context.Background(), s.q, nv)
}

func (s *memQueueSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return s.conn.QueryContext(context.Background(), s.q, nv)
}

type memQueueSQLRes int64

func (r memQueueSQLRes) LastInsertId() (int64, error) { return 0, nil }
func (r memQueueSQLRes) RowsAffected() (int64, error) { return int64(r), nil }

func toQInt64(v any) int64 {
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

func normalizeMockQueueSQL(query string) string {
	var b strings.Builder
	b.Grow(len(query))
	for i := 0; i < len(query); i++ {
		if query[i] == '$' && i+1 < len(query) && query[i+1] >= '0' && query[i+1] <= '9' {
			b.WriteByte('?')
			for i+1 < len(query) && query[i+1] >= '0' && query[i+1] <= '9' {
				i++
			}
		} else {
			b.WriteByte(query[i])
		}
	}
	return strings.ToUpper(strings.Join(strings.Fields(strings.TrimSpace(b.String())), " "))
}

func (c *memQueueSQLConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	upper := normalizeMockQueueSQL(query)

	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "CREATE TABLE"), strings.HasPrefix(upper, "CREATE INDEX"):
		return memQueueSQLRes(0), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "QUEUE_SEQ"):
		name := fmt.Sprint(args[0].Value)
		if _, ok := c.st.seq[name]; ok {
			return nil, errors.New("unique seq violation")
		}
		c.st.seq[name] = toQInt64(args[1].Value)
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "QUEUE_SEQ"):
		next := toQInt64(args[0].Value)
		name := fmt.Sprint(args[1].Value)
		expect := toQInt64(args[2].Value)
		if cur, ok := c.st.seq[name]; !ok || cur != expect {
			return memQueueSQLRes(0), nil
		}
		c.st.seq[name] = next
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "QUEUE_IDEMPOTENCY"):
		sc := fmt.Sprint(args[0].Value)
		if _, ok := c.st.idem[sc]; ok {
			return nil, errors.New("unique idem violation")
		}
		c.st.idem[sc] = memQueueSQLIdemRow{
			scope:       sc,
			jobID:       fmt.Sprint(args[1].Value),
			fingerprint: fmt.Sprint(args[2].Value),
			expiresNs:   toQInt64(args[3].Value),
		}
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "DELETE FROM") && strings.Contains(upper, "QUEUE_IDEMPOTENCY"):
		sc := fmt.Sprint(args[0].Value)
		nowNs := toQInt64(args[1].Value)
		if row, ok := c.st.idem[sc]; ok && row.expiresNs <= nowNs {
			delete(c.st.idem, sc)
			return memQueueSQLRes(1), nil
		}
		return memQueueSQLRes(0), nil

	case strings.HasPrefix(upper, "INSERT INTO") && strings.Contains(upper, "QUEUE_JOBS"):
		id := fmt.Sprint(args[0].Value)
		if _, ok := c.st.jobs[id]; ok {
			return nil, errors.New("unique job id violation")
		}
		c.st.jobs[id] = memQueueSQLJobRow{
			id:             id,
			queueName:      fmt.Sprint(args[1].Value),
			status:         fmt.Sprint(args[2].Value),
			priority:       toQInt64(args[3].Value),
			seq:            toQInt64(args[4].Value),
			runAtNs:        toQInt64(args[5].Value),
			leaseExpiresNs: toQInt64(args[6].Value),
			leaseEpoch:     toQInt64(args[7].Value),
			leaseToken:     fmt.Sprint(args[8].Value),
			dedupScope:     fmt.Sprint(args[9].Value),
			payload:        fmt.Sprint(args[10].Value),
		}
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, LEASE_EPOCH = ?, LEASE_TOKEN = ?, LEASE_EXPIRES_NS = ?, PAYLOAD = ?"):
		id := fmt.Sprint(args[5].Value)
		expectSt := fmt.Sprint(args[6].Value)
		expectEp := toQInt64(args[7].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.status != expectSt || row.leaseEpoch != expectEp {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.leaseEpoch = toQInt64(args[1].Value)
		row.leaseToken = fmt.Sprint(args[2].Value)
		row.leaseExpiresNs = toQInt64(args[3].Value)
		row.payload = fmt.Sprint(args[4].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, SEQ = ?, RUN_AT_NS = ?"):
		id := fmt.Sprint(args[5].Value)
		expectSt := fmt.Sprint(args[6].Value)
		expectEp := toQInt64(args[7].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.status != expectSt || row.leaseEpoch != expectEp {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.seq = toQInt64(args[1].Value)
		row.runAtNs = toQInt64(args[2].Value)
		row.leaseExpiresNs = 0
		row.leaseToken = fmt.Sprint(args[3].Value)
		row.payload = fmt.Sprint(args[4].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, RUN_AT_NS = ?, LEASE_EXPIRES_NS = 0, LEASE_TOKEN = ?, PAYLOAD = ? WHERE ID = ? AND STATUS = ?"):
		id := fmt.Sprint(args[4].Value)
		expectSt := fmt.Sprint(args[5].Value)
		expectEp := toQInt64(args[6].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.status != expectSt || row.leaseEpoch != expectEp {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.runAtNs = toQInt64(args[1].Value)
		row.leaseExpiresNs = 0
		row.leaseToken = fmt.Sprint(args[2].Value)
		row.payload = fmt.Sprint(args[3].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, RUN_AT_NS = ?, LEASE_EXPIRES_NS = 0, LEASE_TOKEN = ?, PAYLOAD = ? WHERE ID = ? AND LEASE_EPOCH = ?"):
		id := fmt.Sprint(args[4].Value)
		expectEp := toQInt64(args[5].Value)
		expectTok := fmt.Sprint(args[6].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.leaseEpoch != expectEp || row.leaseToken != expectTok {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.runAtNs = toQInt64(args[1].Value)
		row.leaseExpiresNs = 0
		row.leaseToken = fmt.Sprint(args[2].Value)
		row.payload = fmt.Sprint(args[3].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET LEASE_EXPIRES_NS = ?, PAYLOAD = ?"):
		id := fmt.Sprint(args[2].Value)
		expectSt := fmt.Sprint(args[3].Value)
		expectEp := toQInt64(args[4].Value)
		expectTok := fmt.Sprint(args[5].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.status != expectSt || row.leaseEpoch != expectEp || row.leaseToken != expectTok {
			return memQueueSQLRes(0), nil
		}
		row.leaseExpiresNs = toQInt64(args[0].Value)
		row.payload = fmt.Sprint(args[1].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, LEASE_EXPIRES_NS = 0, LEASE_TOKEN = ?, PAYLOAD = ?"):
		id := fmt.Sprint(args[3].Value)
		expectEp := toQInt64(args[4].Value)
		expectTok := fmt.Sprint(args[5].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.leaseEpoch != expectEp || row.leaseToken != expectTok {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.leaseExpiresNs = 0
		row.leaseToken = fmt.Sprint(args[1].Value)
		row.payload = fmt.Sprint(args[2].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil

	case strings.HasPrefix(upper, "UPDATE") && strings.Contains(upper, "SET STATUS = ?, PAYLOAD = ?"):
		id := fmt.Sprint(args[2].Value)
		expectSt := fmt.Sprint(args[3].Value)
		expectEp := toQInt64(args[4].Value)
		row, ok := c.st.jobs[id]
		if !ok || row.status != expectSt || row.leaseEpoch != expectEp {
			return memQueueSQLRes(0), nil
		}
		row.status = fmt.Sprint(args[0].Value)
		row.payload = fmt.Sprint(args[1].Value)
		c.st.jobs[id] = row
		return memQueueSQLRes(1), nil
	}
	return nil, fmt.Errorf("unsupported SQL exec in queue test harness: %s", query)
}

func (c *memQueueSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	upper := normalizeMockQueueSQL(query)

	c.st.mu.Lock()
	defer c.st.mu.Unlock()

	switch {
	case strings.HasPrefix(upper, "SELECT SEQ FROM"):
		name := fmt.Sprint(args[0].Value)
		v, ok := c.st.seq[name]
		if !ok {
			return &memQueueSQLRows{cols: []string{"seq"}}, nil
		}
		return &memQueueSQLRows{cols: []string{"seq"}, rows: [][]driver.Value{{v}}}, nil

	case strings.HasPrefix(upper, "SELECT JOB_ID, FINGERPRINT, EXPIRES_NS FROM"):
		sc := fmt.Sprint(args[0].Value)
		r, ok := c.st.idem[sc]
		if !ok {
			return &memQueueSQLRows{cols: []string{"job_id", "fingerprint", "expires_ns"}}, nil
		}
		return &memQueueSQLRows{
			cols: []string{"job_id", "fingerprint", "expires_ns"},
			rows: [][]driver.Value{{r.jobID, r.fingerprint, r.expiresNs}},
		}, nil

	case strings.HasPrefix(upper, "SELECT ID, STATUS FROM") && strings.Contains(upper, "WHERE DEDUP_SCOPE ="):
		ds := fmt.Sprint(args[0].Value)
		var out [][]driver.Value
		for _, r := range c.st.jobs {
			if r.dedupScope == ds {
				out = append(out, []driver.Value{r.id, r.status})
			}
		}
		return &memQueueSQLRows{cols: []string{"id", "status"}, rows: out}, nil

	case strings.HasPrefix(upper, "SELECT ID, LEASE_EPOCH, PAYLOAD FROM") && strings.Contains(upper, "LEASE_EXPIRES_NS <="):
		st := fmt.Sprint(args[0].Value)
		nowNs := toQInt64(args[1].Value)
		var out [][]driver.Value
		for _, r := range c.st.jobs {
			if r.status == st && r.leaseExpiresNs > 0 && r.leaseExpiresNs <= nowNs {
				out = append(out, []driver.Value{r.id, r.leaseEpoch, r.payload})
			}
		}
		return &memQueueSQLRows{cols: []string{"id", "lease_epoch", "payload"}, rows: out}, nil

	case strings.HasPrefix(upper, "SELECT ID, QUEUE_NAME, LEASE_EPOCH, PAYLOAD FROM"):
		st := fmt.Sprint(args[0].Value)
		nowNs := toQInt64(args[1].Value)
		var matched []memQueueSQLJobRow
		for _, r := range c.st.jobs {
			if r.status == st && r.runAtNs <= nowNs {
				matched = append(matched, r)
			}
		}
		slices.SortFunc(matched, func(a, b memQueueSQLJobRow) int {
			if a.priority != b.priority {
				if a.priority > b.priority {
					return -1
				}
				return 1
			}
			if a.runAtNs != b.runAtNs {
				if a.runAtNs < b.runAtNs {
					return -1
				}
				return 1
			}
			if a.seq < b.seq {
				return -1
			}
			return 1
		})
		out := make([][]driver.Value, len(matched))
		for i, r := range matched {
			out[i] = []driver.Value{r.id, r.queueName, r.leaseEpoch, r.payload}
		}
		return &memQueueSQLRows{cols: []string{"id", "queue_name", "lease_epoch", "payload"}, rows: out}, nil

	case strings.HasPrefix(upper, "SELECT STATUS, LEASE_EPOCH, LEASE_TOKEN, LEASE_EXPIRES_NS, PAYLOAD FROM"):
		id := fmt.Sprint(args[0].Value)
		r, ok := c.st.jobs[id]
		if !ok {
			return &memQueueSQLRows{cols: []string{"status", "lease_epoch", "lease_token", "lease_expires_ns", "payload"}}, nil
		}
		return &memQueueSQLRows{
			cols: []string{"status", "lease_epoch", "lease_token", "lease_expires_ns", "payload"},
			rows: [][]driver.Value{{r.status, r.leaseEpoch, r.leaseToken, r.leaseExpiresNs, r.payload}},
		}, nil

	case strings.HasPrefix(upper, "SELECT STATUS, LEASE_EPOCH, LEASE_TOKEN, LEASE_EXPIRES_NS FROM"):
		id := fmt.Sprint(args[0].Value)
		r, ok := c.st.jobs[id]
		if !ok {
			return &memQueueSQLRows{cols: []string{"status", "lease_epoch", "lease_token", "lease_expires_ns"}}, nil
		}
		return &memQueueSQLRows{
			cols: []string{"status", "lease_epoch", "lease_token", "lease_expires_ns"},
			rows: [][]driver.Value{{r.status, r.leaseEpoch, r.leaseToken, r.leaseExpiresNs}},
		}, nil

	case strings.HasPrefix(upper, "SELECT STATUS, LEASE_EPOCH, PAYLOAD FROM"):
		id := fmt.Sprint(args[0].Value)
		r, ok := c.st.jobs[id]
		if !ok {
			return &memQueueSQLRows{cols: []string{"status", "lease_epoch", "payload"}}, nil
		}
		return &memQueueSQLRows{
			cols: []string{"status", "lease_epoch", "payload"},
			rows: [][]driver.Value{{r.status, r.leaseEpoch, r.payload}},
		}, nil

	case strings.HasPrefix(upper, "SELECT PAYLOAD FROM") && strings.Contains(upper, "WHERE ID ="):
		id := fmt.Sprint(args[0].Value)
		r, ok := c.st.jobs[id]
		if !ok {
			return &memQueueSQLRows{cols: []string{"payload"}}, nil
		}
		return &memQueueSQLRows{cols: []string{"payload"}, rows: [][]driver.Value{{r.payload}}}, nil

	case strings.HasPrefix(upper, "SELECT PAYLOAD FROM"):
		var matched []memQueueSQLJobRow
		filterSt := ""
		if len(args) == 1 {
			filterSt = fmt.Sprint(args[0].Value)
		}
		for _, r := range c.st.jobs {
			if filterSt == "" || r.status == filterSt {
				matched = append(matched, r)
			}
		}
		slices.SortFunc(matched, func(a, b memQueueSQLJobRow) int {
			if b.seq > a.seq {
				return 1
			}
			return -1
		})
		out := make([][]driver.Value, len(matched))
		for i, r := range matched {
			out[i] = []driver.Value{r.payload}
		}
		return &memQueueSQLRows{cols: []string{"payload"}, rows: out}, nil
	}
	return nil, fmt.Errorf("unsupported SQL query in queue test harness: %s", query)
}

type memQueueSQLRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *memQueueSQLRows) Columns() []string { return r.cols }
func (r *memQueueSQLRows) Close() error      { return nil }
func (r *memQueueSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openTestQueueSQLDB(t *testing.T) *sql.DB {
	t.Helper()
	memQueueSQLOnce.Do(func() {
		sql.Register("rawgo_queue_mem_sql", &memQueueSQLDriver{})
	})
	db, err := sql.Open("rawgo_queue_mem_sql", fmt.Sprintf("queue_sql_%d", memQueueSQLSeq.Add(1)))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// ============================================================================
// 2. Multi-Node KVBroker & SQLBroker Worker Pool, Fencing & Failover Suite
// ============================================================================

func TestDistributedKVAndSQLBrokersMultiWorkerFencingRetryAndCrashFailover(t *testing.T) {
	t.Run("KVBroker_MultiNodeWorkers", func(t *testing.T) {
		kv := newMemAtomicQueueKV()
		clockNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		var clkMu sync.Mutex
		nowFn := func() time.Time {
			clkMu.Lock()
			defer clkMu.Unlock()
			return clockNow
		}
		advance := func(d time.Duration) {
			clkMu.Lock()
			clockNow = clockNow.Add(d)
			clkMu.Unlock()
		}
		bA := queue.NewKVBroker(kv, queue.KVBrokerOptions{KeyPrefix: "cluster:q:", Now: nowFn})
		bB := queue.NewKVBroker(kv, queue.KVBrokerOptions{KeyPrefix: "cluster:q:", Now: nowFn})
		runDistributedQueueBrokerScenario(t, bA, bB, advance)
	})

	t.Run("SQLBroker_MultiNodeWorkers_QuestionAndDollarDialects", func(t *testing.T) {
		db := openTestQueueSQLDB(t)
		if _, err := queue.NewSQLBroker(context.Background(), db, queue.SQLBrokerOptions{
			TablePrefix: "bad; DROP TABLE--",
		}); err == nil {
			t.Fatal("expected invalid SQL table prefix to be rejected")
		}

		clockNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		var clkMu sync.Mutex
		nowFn := func() time.Time {
			clkMu.Lock()
			defer clkMu.Unlock()
			return clockNow
		}
		advance := func(d time.Duration) {
			clkMu.Lock()
			clockNow = clockNow.Add(d)
			clkMu.Unlock()
		}

		bA, err := queue.NewSQLBroker(context.Background(), db, queue.SQLBrokerOptions{
			TablePrefix: "cluster_",
			Dialect:     queue.SQLDialectQuestion,
			Now:         nowFn,
		})
		if err != nil {
			t.Fatalf("NewSQLBroker(?): %v", err)
		}
		bB, err := queue.NewSQLBroker(context.Background(), db, queue.SQLBrokerOptions{
			TablePrefix:    "cluster_",
			Dialect:        queue.SQLDialectDollar,
			SkipSchemaInit: true,
			Now:            nowFn,
		})
		if err != nil {
			t.Fatalf("NewSQLBroker($): %v", err)
		}
		runDistributedQueueBrokerScenario(t, bA, bB, advance)
	})
}

func runDistributedQueueBrokerScenario(
	t *testing.T,
	brokerA, brokerB queue.DistributedBroker,
	advance func(time.Duration),
) {
	t.Helper()
	ctx := context.Background()

	qA, err := queue.New(queue.Options{
		Broker:            brokerA,
		PollInterval:      10 * time.Millisecond,
		LeaseDuration:     5 * time.Second,
		DefaultMaxRetries: 3,
		RetryBackoff:      5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("queue.New A: %v", err)
	}
	defer func() { _ = qA.Shutdown(ctx) }()

	qB, err := queue.New(queue.Options{
		Broker:            brokerB,
		PollInterval:      10 * time.Millisecond,
		LeaseDuration:     5 * time.Second,
		DefaultMaxRetries: 3,
		RetryBackoff:      5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("queue.New B: %v", err)
	}
	defer func() { _ = qB.Shutdown(ctx) }()

	// 1. Cross-node IdempotencyKey & DedupKey guarantees
	j1, err := qA.Enqueue(ctx, queue.Job{
		Type:           "invoice.charge",
		IdempotencyKey: "idem-inv-1",
		DedupKey:       "dedup-inv-1",
		Payload:        map[string]string{"amount": "4900"},
	})
	if err != nil {
		t.Fatalf("Enqueue j1: %v", err)
	}
	// Duplicate IdempotencyKey with identical payload on Node B returns existing Job idempotently
	j1Dup, err := qB.Enqueue(ctx, queue.Job{
		Type:           "invoice.charge",
		IdempotencyKey: "idem-inv-1",
		Payload:        map[string]string{"amount": "4900"},
	})
	if err != nil || j1Dup.ID != j1.ID {
		t.Fatalf("expected idempotent return of %s, got %+v err=%v", j1.ID, j1Dup, err)
	}
	// Conflicting payload on same IdempotencyKey fails with ErrIdempotencyConflict
	if _, err := qB.Enqueue(ctx, queue.Job{
		Type:           "invoice.charge",
		IdempotencyKey: "idem-inv-1",
		Payload:        map[string]string{"amount": "9999"},
	}); !errors.Is(err, queue.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}
	// Active DedupKey rejects duplicate submission with ErrDuplicateJob
	if _, err := qB.Enqueue(ctx, queue.Job{
		Type:     "invoice.charge",
		DedupKey: "dedup-inv-1",
		Payload:  map[string]string{"amount": "4900"},
	}); !errors.Is(err, queue.ErrDuplicateJob) {
		t.Fatalf("expected ErrDuplicateJob on active DedupKey, got %v", err)
	}

	// 2. Crash / stalled-worker lease expiry recovery + stale-worker fencing (ErrLeaseLost)
	res1, ok, err := qB.Reserve(ctx)
	if err != nil || !ok || res1.Job.ID != j1.ID || res1.Receipt.LeaseEpoch != 1 {
		t.Fatalf("Reserve on Node B failed: ok=%v res=%+v err=%v", ok, res1, err)
	}
	// Advance clock past 5s LeaseDuration simulating Node B crash/stall!
	advance(6 * time.Second)

	// Node A reaps expired lease and claims j1 at LeaseEpoch == 2!
	res2, ok, err := qA.Reserve(ctx)
	if err != nil || !ok || res2.Job.ID != j1.ID || res2.Receipt.LeaseEpoch != 2 {
		t.Fatalf("expected Node A takeover at LeaseEpoch=2, got ok=%v res=%+v err=%v", ok, res2, err)
	}
	// Stalled Node B waking up and attempting Ack / RenewLease with stale LeaseEpoch=1 MUST fail with ErrLeaseLost!
	if _, err := qB.Ack(ctx, res1.Receipt); !errors.Is(err, queue.ErrLeaseLost) {
		t.Fatalf("expected stale Node B Ack to fail with ErrLeaseLost, got %v", err)
	}
	if _, err := qB.RenewLease(ctx, res1.Receipt, 5*time.Second); !errors.Is(err, queue.ErrLeaseLost) {
		t.Fatalf("expected stale Node B RenewLease to fail with ErrLeaseLost, got %v", err)
	}
	// Node A Acks cleanly (and duplicate Ack at LeaseEpoch=2 is idempotent!)
	ackRes, err := qA.Ack(ctx, res2.Receipt)
	if err != nil || ackRes.AlreadyCompleted {
		t.Fatalf("Node A Ack failed: %+v err=%v", ackRes, err)
	}
	ackDup, err := qA.Ack(ctx, res2.Receipt)
	if err != nil || !ackDup.AlreadyCompleted {
		t.Fatalf("expected duplicate Node A Ack to be idempotent, got %+v err=%v", ackDup, err)
	}

	// 3. 24-Job Multi-Node Concurrent Worker Pool Execution + VerifyLease(ctx) + DLQ Replay
	var executed sync.Map
	var doubleRuns atomic.Int32
	var dlqAttempts atomic.Int32
	registerHandlers := func(q *queue.Queue) {
		q.Register("cluster.work", func(hCtx context.Context, job queue.Job) error {
			if err := queue.VerifyLease(hCtx); err != nil {
				return err
			}
			if _, loaded := executed.LoadOrStore(job.ID, true); loaded {
				doubleRuns.Add(1)
			}
			return nil
		})
		q.Register("cluster.poison", func(_ context.Context, _ queue.Job) error {
			dlqAttempts.Add(1)
			return queue.PermanentError(errors.New("unrecoverable upstream error"))
		})
	}
	registerHandlers(qA)
	registerHandlers(qB)

	const totalWork = 24
	for i := 0; i < totalWork; i++ {
		enqNode := qA
		if i%2 == 1 {
			enqNode = qB
		}
		if _, err := enqNode.Enqueue(ctx, queue.Job{
			Type:     "cluster.work",
			Priority: i % 3,
			Payload:  map[string]string{"idx": strconv.Itoa(i)},
		}); err != nil {
			t.Fatalf("Enqueue work %d: %v", i, err)
		}
	}
	poisonJob, err := qA.Enqueue(ctx, queue.Job{Type: "cluster.poison"})
	if err != nil {
		t.Fatalf("Enqueue poison: %v", err)
	}

	qA.StartWorkers(ctx, 3)
	qB.StartWorkers(ctx, 3)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := qB.Stats()
		if st.Completed >= 1+totalWork && st.Failed >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	st := qA.Stats()
	if st.Completed != 1+totalWork || st.Failed != 1 {
		t.Fatalf("unexpected distributed QueueStats: %+v", st)
	}
	if doubleRuns.Load() != 0 {
		t.Fatalf("detected %d duplicate concurrent job executions across nodes!", doubleRuns.Load())
	}

	// Replay dead-letter job from Node B and verify it re-executes
	replayed, err := qB.ReplayDeadLetter(ctx, poisonJob.ID)
	if err != nil || replayed.ReplayCount != 1 {
		t.Fatalf("ReplayDeadLetter failed: %+v err=%v", replayed, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && dlqAttempts.Load() < 2 {
		time.Sleep(15 * time.Millisecond)
	}
	if dlqAttempts.Load() < 2 {
		t.Fatalf("expected replayed DLQ job to execute a second time, got attempts=%d", dlqAttempts.Load())
	}
}
