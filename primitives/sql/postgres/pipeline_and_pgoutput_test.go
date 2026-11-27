package postgres_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

// ============================================================================
// Deterministic Loopback PostgreSQL v3 Pipeline Wire Server
// ============================================================================

type pipelineLoopbackServer struct {
	tb      testing.TB
	ln      net.Listener
	syncRTT atomic.Int64 // nanoseconds of simulated network RTT per Sync ('S')

	syncCount  atomic.Int64
	flushCount atomic.Int64
	parseCount atomic.Int64
	bindCount  atomic.Int64
	execCount  atomic.Int64

	kvMu sync.RWMutex
	kv   map[int64]string
}

type pipelineLoopbackSession struct {
	srv      *pipelineLoopbackServer
	conn     net.Conn
	rd       *bufio.Reader
	outBuf   bytes.Buffer
	txStatus byte
	stmts    map[string]mockStmtDef
	portals  map[string]mockPortalDef
}

func startPipelineLoopbackServer(tb testing.TB, syncRTT time.Duration) *pipelineLoopbackServer {
	tb.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("listen pipeline loopback: %v", err)
	}
	s := &pipelineLoopbackServer{
		tb: tb,
		ln: ln,
		kv: make(map[int64]string),
	}
	s.syncRTT.Store(syncRTT.Nanoseconds())
	tb.Cleanup(func() { _ = ln.Close() })
	go s.acceptLoop()
	return s
}

func (s *pipelineLoopbackServer) hostPort() (string, string) {
	h, p, _ := net.SplitHostPort(s.ln.Addr().String())
	return h, p
}

func (s *pipelineLoopbackServer) config() postgres.Config {
	host, port := s.hostPort()
	cfg := postgres.DefaultConfig()
	cfg.Host = host
	cfg.Port = port
	cfg.User = "app"
	cfg.Password = "pw"
	cfg.Database = "pipelinedb"
	cfg.SSLMode = postgres.SSLModeDisable
	cfg.AllowCleartextNoTLS = true
	return cfg
}

func (s *pipelineLoopbackServer) acceptLoop() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serveConn(nc)
	}
}

func (s *pipelineLoopbackServer) queueFrame(sess *pipelineLoopbackSession, typ byte, body []byte) {
	sess.outBuf.WriteByte(typ)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(4+len(body)))
	sess.outBuf.Write(l[:])
	sess.outBuf.Write(body)
}

func (s *pipelineLoopbackServer) queueError(sess *pipelineLoopbackSession, sev, code, msg string) {
	var b bytes.Buffer
	b.WriteByte('S')
	b.WriteString(sev)
	b.WriteByte(0)
	b.WriteByte('C')
	b.WriteString(code)
	b.WriteByte(0)
	b.WriteByte('M')
	b.WriteString(msg)
	b.WriteByte(0)
	b.WriteByte(0)
	s.queueFrame(sess, 'E', b.Bytes())
}

func (s *pipelineLoopbackServer) flushOut(sess *pipelineLoopbackSession) error {
	if sess.outBuf.Len() == 0 {
		return nil
	}
	_, err := sess.conn.Write(sess.outBuf.Bytes())
	sess.outBuf.Reset()
	return err
}

func (s *pipelineLoopbackServer) serveConn(nc net.Conn) {
	defer func() { _ = nc.Close() }()
	rd := bufio.NewReaderSize(nc, 32*1024)

	code, _, err := readPGStartup(rd)
	if err != nil {
		return
	}
	if code == 80877103 {
		// Decline SSLRequest when SSLModeDisable is not set
		_, _ = nc.Write([]byte{'N'})
		code, _, err = readPGStartup(rd)
		if err != nil {
			return
		}
	}
	if code != 196608 {
		return
	}

	sess := &pipelineLoopbackSession{
		srv:      s,
		conn:     nc,
		rd:       rd,
		txStatus: 'I',
		stmts:    make(map[string]mockStmtDef),
		portals:  make(map[string]mockPortalDef),
	}

	// Cleartext auth handshake for fast deterministic loopback
	var authReq [4]byte
	binary.BigEndian.PutUint32(authReq[:], 3)
	s.queueFrame(sess, 'R', authReq[:])
	if err := s.flushOut(sess); err != nil {
		return
	}
	ft, pwBody, err := readPGFrontendMsg(sess.rd)
	if err != nil || ft != 'p' || strings.TrimSuffix(string(pwBody), "\x00") != "pw" {
		return
	}

	// AuthenticationOk + BackendKeyData + ReadyForQuery
	s.queueFrame(sess, 'R', []byte{0, 0, 0, 0})
	s.queueFrame(sess, 'K', []byte{0, 0, 0x10, 0x01, 0x11, 0x22, 0x33, 0x44})
	s.queueFrame(sess, 'Z', []byte{sess.txStatus})
	if err := s.flushOut(sess); err != nil {
		return
	}

	abortedUntilSync := false

	for {
		ft, body, err := readPGFrontendMsg(sess.rd)
		if err != nil {
			return
		}

		// PostgreSQL v3 Pipeline-Abort rule: discard all Extended-Query messages until Sync ('S')!
		if abortedUntilSync && ft != 'S' && ft != 'X' {
			continue
		}

		switch ft {
		case 'X':
			return

		case 'H': // Flush
			s.flushCount.Add(1)
			if err := s.flushOut(sess); err != nil {
				return
			}

		case 'S': // Sync — apply simulated per-Sync RTT here!
			s.syncCount.Add(1)
			if rtt := time.Duration(s.syncRTT.Load()); rtt > 0 {
				time.Sleep(rtt)
			}
			abortedUntilSync = false
			s.queueFrame(sess, 'Z', []byte{sess.txStatus})
			if err := s.flushOut(sess); err != nil {
				return
			}

		case 'C': // Close
			if len(body) >= 2 {
				kind := body[0]
				name := extractNullStr(body[1:])
				if kind == 'S' {
					delete(sess.stmts, name)
				} else if kind == 'P' {
					delete(sess.portals, name)
				}
			}
			s.queueFrame(sess, '3', nil)

		case 'P': // Parse
			if sess.txStatus == 'E' {
				s.queueError(sess, "ERROR", "25P02", "current transaction is aborted")
				abortedUntilSync = true
				continue
			}
			s.parseCount.Add(1)
			stmtName, rest := readNullStr(body)
			query, _ := readNullStr(rest)
			if sqlState, msg := checkForcedSQLState(query); sqlState != "" && strings.Contains(query, "FAIL_ON_PARSE") {
				if sess.txStatus == 'T' {
					sess.txStatus = 'E'
				}
				s.queueError(sess, "ERROR", sqlState, msg)
				abortedUntilSync = true
				continue
			}
			sess.stmts[stmtName] = inferPipelineStmt(query)
			s.queueFrame(sess, '1', nil)

		case 'D': // Describe
			if sess.txStatus == 'E' {
				s.queueError(sess, "ERROR", "25P02", "current transaction is aborted")
				abortedUntilSync = true
				continue
			}
			if len(body) < 2 {
				continue
			}
			kind := body[0]
			name := extractNullStr(body[1:])
			if kind == 'S' {
				st, ok := sess.stmts[name]
				if !ok {
					s.queueError(sess, "ERROR", "26000", "prepared statement does not exist: "+name)
					abortedUntilSync = true
					continue
				}
				var pd bytes.Buffer
				_ = binary.Write(&pd, binary.BigEndian, uint16(len(st.paramOIDs)))
				for _, oid := range st.paramOIDs {
					_ = binary.Write(&pd, binary.BigEndian, oid)
				}
				s.queueFrame(sess, 't', pd.Bytes())
				if len(st.colOIDs) == 0 {
					s.queueFrame(sess, 'n', nil)
				} else {
					s.queueFrame(sess, 'T', buildRowDescBytes(st.colNames, st.colOIDs, nil))
				}
			} else if kind == 'P' {
				pt := sess.portals[name]
				if len(pt.stmt.colOIDs) == 0 {
					s.queueFrame(sess, 'n', nil)
				} else {
					s.queueFrame(sess, 'T', buildRowDescBytes(pt.stmt.colNames, pt.stmt.colOIDs, pt.resultFormats))
				}
			}

		case 'B': // Bind
			if sess.txStatus == 'E' {
				s.queueError(sess, "ERROR", "25P02", "current transaction is aborted")
				abortedUntilSync = true
				continue
			}
			s.bindCount.Add(1)
			_, rest := readNullStr(body)
			stmtName, _ := readNullStr(rest)
			if _, ok := sess.stmts[stmtName]; !ok {
				s.queueError(sess, "ERROR", "26000", "prepared statement does not exist: "+stmtName)
				abortedUntilSync = true
				continue
			}
			portal, bindErr := parseBindBody(body, sess.stmts)
			if bindErr != nil {
				s.queueError(sess, "ERROR", "08P01", bindErr.Error())
				abortedUntilSync = true
				continue
			}
			if sqlState, msg := checkForcedSQLState(portal.stmt.query); sqlState != "" && strings.Contains(portal.stmt.query, "FAIL_ON_BIND") {
				if sess.txStatus == 'T' {
					sess.txStatus = 'E'
				}
				s.queueError(sess, "ERROR", sqlState, msg)
				abortedUntilSync = true
				continue
			}
			portalName, _ := readNullStr(body)
			sess.portals[portalName] = portal
			s.queueFrame(sess, '2', nil)

		case 'E': // Execute
			if sess.txStatus == 'E' {
				s.queueError(sess, "ERROR", "25P02", "current transaction is aborted")
				abortedUntilSync = true
				continue
			}
			s.execCount.Add(1)
			portalName, _ := readNullStr(body)
			pt := sess.portals[portalName]
			if !s.executePipelinePortal(sess, pt) {
				abortedUntilSync = true
			}

		case 'Q': // Simple Query (for BEGIN/COMMIT/ROLLBACK)
			q := strings.ToUpper(strings.TrimSpace(extractNullStr(body)))
			switch {
			case strings.HasPrefix(q, "BEGIN"):
				sess.txStatus = 'T'
				s.queueFrame(sess, 'C', []byte("BEGIN\x00"))
			case strings.HasPrefix(q, "COMMIT"):
				sess.txStatus = 'I'
				s.queueFrame(sess, 'C', []byte("COMMIT\x00"))
			case strings.HasPrefix(q, "ROLLBACK"):
				sess.txStatus = 'I'
				s.queueFrame(sess, 'C', []byte("ROLLBACK\x00"))
			default:
				s.queueFrame(sess, 'C', []byte("OK\x00"))
			}
			s.queueFrame(sess, 'Z', []byte{sess.txStatus})
			_ = s.flushOut(sess)
		}
	}
}

func inferPipelineStmt(query string) mockStmtDef {
	u := strings.ToUpper(strings.TrimSpace(query))
	switch {
	case strings.HasPrefix(u, "INSERT INTO KV"):
		return mockStmtDef{
			query:     query,
			paramOIDs: []uint32{postgres.OIDInt8, postgres.OIDText},
		}
	case strings.HasPrefix(u, "SELECT ID, VAL FROM KV"):
		return mockStmtDef{
			query:     query,
			paramOIDs: []uint32{postgres.OIDInt8},
			colNames:  []string{"id", "val"},
			colOIDs:   []uint32{postgres.OIDInt8, postgres.OIDText},
		}
	case strings.HasPrefix(u, "DELETE FROM KV"):
		return mockStmtDef{
			query:     query,
			paramOIDs: []uint32{postgres.OIDInt8},
		}
	default:
		return inferMockStmt(query)
	}
}

func decodeMockInt64Param(raw []byte, fmtCode uint16) (int64, error) {
	if fmtCode == 1 {
		if len(raw) != 8 {
			return 0, fmt.Errorf("expected 8-byte binary int8, got %d", len(raw))
		}
		return int64(binary.BigEndian.Uint64(raw)), nil
	}
	return strconv.ParseInt(string(raw), 10, 64)
}

func encodeMockInt64Col(v int64, fmtCode uint16) []byte {
	if fmtCode == 1 {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(v))
		return b[:]
	}
	return strconv.AppendInt(nil, v, 10)
}

func (s *pipelineLoopbackServer) executePipelinePortal(sess *pipelineLoopbackSession, pt mockPortalDef) bool {
	q := pt.stmt.query
	u := strings.ToUpper(strings.TrimSpace(q))

	if sqlState, msg := checkForcedSQLState(q); sqlState != "" {
		if sess.txStatus == 'T' {
			sess.txStatus = 'E'
		}
		s.queueError(sess, "ERROR", sqlState, msg)
		return false
	}

	if strings.HasPrefix(u, "INSERT INTO KV") && len(pt.params) >= 2 {
		k, err := decodeMockInt64Param(pt.params[0], pt.paramFormats[0])
		if err != nil {
			s.queueError(sess, "ERROR", "22P02", err.Error())
			return false
		}
		v := string(pt.params[1])
		s.kvMu.Lock()
		s.kv[k] = v
		s.kvMu.Unlock()
		s.queueFrame(sess, 'C', []byte("INSERT 0 1\x00"))
		return true
	}

	if strings.HasPrefix(u, "DELETE FROM KV") && len(pt.params) >= 1 {
		k, err := decodeMockInt64Param(pt.params[0], pt.paramFormats[0])
		if err != nil {
			s.queueError(sess, "ERROR", "22P02", err.Error())
			return false
		}
		s.kvMu.Lock()
		_, existed := s.kv[k]
		delete(s.kv, k)
		s.kvMu.Unlock()
		if existed {
			s.queueFrame(sess, 'C', []byte("DELETE 1\x00"))
		} else {
			s.queueFrame(sess, 'C', []byte("DELETE 0\x00"))
		}
		return true
	}

	if strings.HasPrefix(u, "SELECT ID, VAL FROM KV") && len(pt.params) >= 1 {
		k, err := decodeMockInt64Param(pt.params[0], pt.paramFormats[0])
		if err != nil {
			s.queueError(sess, "ERROR", "22P02", err.Error())
			return false
		}
		s.kvMu.RLock()
		v, ok := s.kv[k]
		s.kvMu.RUnlock()
		if ok {
			f0 := resolveColFormat(pt.resultFormats, 0)
			col0 := encodeMockInt64Col(k, f0)
			col1 := []byte(v)
			s.queueFrame(sess, 'D', buildDataRowBytes([][]byte{col0, col1}, []bool{false, false}))
			s.queueFrame(sess, 'C', []byte("SELECT 1\x00"))
		} else {
			s.queueFrame(sess, 'C', []byte("SELECT 0\x00"))
		}
		return true
	}

	if len(pt.stmt.colOIDs) == 0 {
		s.queueFrame(sess, 'C', []byte("UPDATE 1\x00"))
		return true
	}
	f0 := resolveColFormat(pt.resultFormats, 0)
	var echoVal int64 = 42
	if len(pt.params) >= 1 && !pt.paramNulls[0] {
		if parsed, err := decodeMockInt64Param(pt.params[0], pt.paramFormats[0]); err == nil {
			echoVal = parsed
		}
	}
	s.queueFrame(sess, 'D', buildDataRowBytes([][]byte{encodeMockInt64Col(echoVal, f0)}, []bool{false}))
	s.queueFrame(sess, 'C', []byte("SELECT 1\x00"))
	return true
}

// ============================================================================
// 1. Pipeline Mode 16-Statement Single-Sync RTT vs Sequential RTT Proof
// ============================================================================

func TestPipelineMode_16StatementSingleSyncRTT(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Configure deterministic 250µs simulated per-Sync RTT on loopback server.
	srv := startPipelineLoopbackServer(t, 250*time.Microsecond)
	cfg := srv.config()

	sqlDB, err := postgres.OpenDB(cfg)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer sqlDB.Close()

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("Conn: %v", err)
	}
	defer conn.Close()

	// Warm statement cache for fair apples-to-apples 16 sequential vs 16 pipelined comparison.
	if _, err := conn.ExecContext(ctx, "INSERT INTO kv (id, val) VALUES ($1, $2)", int64(0), "warmup"); err != nil {
		t.Fatalf("warmup exec: %v", err)
	}
	var warmID int64
	var warmVal string
	if err := conn.QueryRowContext(ctx, "SELECT id, val FROM kv WHERE id = $1", int64(0)).Scan(&warmID, &warmVal); err != nil {
		t.Fatalf("warmup query: %v", err)
	}

	// A. 16 Sequential operations over Extended Query protocol -> 16 Sync RTTs!
	beforeSeqSync := srv.syncCount.Load()
	seqStart := time.Now()
	for i := 1; i <= 8; i++ {
		id := int64(i)
		label := fmt.Sprintf("seq-%d", i)
		if _, err := conn.ExecContext(ctx, "INSERT INTO kv (id, val) VALUES ($1, $2)", id, label); err != nil {
			t.Fatalf("seq insert %d: %v", i, err)
		}
		var gotID int64
		var gotVal string
		if err := conn.QueryRowContext(ctx, "SELECT id, val FROM kv WHERE id = $1", id).Scan(&gotID, &gotVal); err != nil {
			t.Fatalf("seq query %d: %v", i, err)
		}
		if gotID != id || gotVal != label {
			t.Fatalf("seq mismatch at %d: got (%d, %q)", i, gotID, gotVal)
		}
	}
	seqElapsed := time.Since(seqStart)
	seqSyncDelta := srv.syncCount.Load() - beforeSeqSync
	if seqSyncDelta != 16 {
		t.Fatalf("sequential Sync count = %d, want 16", seqSyncDelta)
	}

	// B. 16 Pipelined operations via Conn.Raw + ExecutePipeline -> 1 Sync RTT!
	beforePipeSync := srv.syncCount.Load()
	pipeStart := time.Now()
	results, err := postgres.ExecutePipeline(ctx, conn, func(p *postgres.Pipeline) {
		for i := 1; i <= 8; i++ {
			id := int64(100 + i)
			label := fmt.Sprintf("pipe-%d", i)
			p.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", id, label)
			p.QueueQuery("SELECT id, val FROM kv WHERE id = $1", id)
		}
	})
	pipeElapsed := time.Since(pipeStart)
	if err != nil {
		t.Fatalf("ExecutePipeline failed: %v", err)
	}
	pipeSyncDelta := srv.syncCount.Load() - beforePipeSync
	if pipeSyncDelta != 1 {
		t.Fatalf("pipelined Sync count = %d, want exactly 1!", pipeSyncDelta)
	}
	if len(results) != 16 {
		t.Fatalf("len(results) = %d, want 16", len(results))
	}

	// Verify exact FIFO ordering across all 16 results.
	for i := 0; i < 8; i++ {
		execRes := results[2*i]
		queryRes := results[2*i+1]
		wantID := int64(101 + i)
		wantVal := fmt.Sprintf("pipe-%d", i+1)

		if execRes.Err != nil || execRes.RowsAffected != 1 {
			t.Fatalf("op %d (Exec) unexpected: %+v", 2*i, execRes)
		}
		if queryRes.Err != nil || len(queryRes.Columns) != 2 || len(queryRes.Rows) != 1 {
			t.Fatalf("op %d (Query) unexpected: %+v", 2*i+1, queryRes)
		}
		if queryRes.Columns[0] != "id" || queryRes.Columns[1] != "val" {
			t.Fatalf("unexpected columns: %v", queryRes.Columns)
		}
		if queryRes.Rows[0][0] != wantID || queryRes.Rows[0][1] != wantVal {
			t.Fatalf("FIFO row mismatch at op %d: got %v, want [%d %q]", 2*i+1, queryRes.Rows[0], wantID, wantVal)
		}
	}

	if pipeElapsed >= seqElapsed/2 {
		t.Fatalf("expected 1-RTT pipeline (%v) to be >2x faster than 16-RTT sequential (%v)", pipeElapsed, seqElapsed)
	}
	t.Logf("16-op RTT proof: sequential=%v (%d Syncs) vs pipelined=%v (%d Sync) — %.1fx speedup",
		seqElapsed, seqSyncDelta, pipeElapsed, pipeSyncDelta, float64(seqElapsed)/float64(pipeElapsed))
}

func TestPipelineMode_DialPipelineStatementCacheAndAbortRecovery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	srv := startPipelineLoopbackServer(t, 0)
	cfg := srv.config()
	dsn := fmt.Sprintf("postgres://app:pw@%s:%s/pipelinedb?sslmode=disable&allow_cleartext_no_tls=true", cfg.Host, cfg.Port)

	pipe, err := postgres.DialPipeline(ctx, dsn)
	if err != nil {
		t.Fatalf("DialPipeline: %v", err)
	}
	defer pipe.Close()

	// Batch 1: Cold pipeline with 8 identical SQL statements -> must Parse ('P') ONLY ONCE in-batch!
	beforeParse := srv.parseCount.Load()
	for i := 1; i <= 8; i++ {
		pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(i), fmt.Sprintf("v-%d", i))
	}
	pipe.QueueFlush()
	res1, err := pipe.Sync(ctx)
	if err != nil {
		t.Fatalf("Batch 1 Sync failed: %v", err)
	}
	if postgres.FirstPipelineError(res1) != nil {
		t.Fatalf("Batch 1 op error: %v", postgres.FirstPipelineError(res1))
	}
	if gotParses := srv.parseCount.Load() - beforeParse; gotParses != 1 {
		t.Fatalf("in-batch identical SQL parseCount = %d, want 1", gotParses)
	}
	if srv.flushCount.Load() != 1 {
		t.Fatalf("flushCount = %d, want 1", srv.flushCount.Load())
	}

	// Batch 2: Warm pipeline reusing cached statement -> 0 additional Parse ('P') frames!
	beforeWarmParse := srv.parseCount.Load()
	pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(9), "v-9")
	res2, err := pipe.Sync(ctx)
	if err != nil || postgres.FirstPipelineError(res2) != nil {
		t.Fatalf("Batch 2 warm Sync failed: err=%v opErr=%v", err, postgres.FirstPipelineError(res2))
	}
	if gotWarmParses := srv.parseCount.Load() - beforeWarmParse; gotWarmParses != 0 {
		t.Fatalf("warm cached SQL parseCount = %d, want 0", gotWarmParses)
	}

	// Batch 3: Pipeline-Abort Semantics!
	//   Op 0: INSERT id=50 -> succeeds
	//   Op 1: SELECT id=50 -> succeeds, returns "before-abort"
	//   Op 2: Execute error (SQLSTATE 23505 unique_violation) -> fails with *DriverError
	//   Op 3: INSERT id=51 -> skipped by server, marked ErrPipelineAborted
	//   Op 4: Brand-new uncached SQL (DELETE FROM kv WHERE id = $1) -> skipped by server, marked ErrPipelineAborted, NOT polluted into stmtCache!
	//   Op 5: SELECT id=50 -> skipped by server, marked ErrPipelineAborted
	pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(50), "before-abort")
	pipe.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(50))
	pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2) /* FORCE_SQLSTATE_23505 */", int64(50), "dup")
	pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(51), "must-not-run")
	pipe.QueueExec("DELETE FROM kv WHERE id = $1", int64(1))
	pipe.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(50))

	res3, err := pipe.Sync(ctx)
	if err != nil {
		t.Fatalf("Batch 3 resynchronization failed with transport error: %v", err)
	}
	if !pipe.LastBatchAborted() {
		t.Fatal("expected pipe.LastBatchAborted() == true")
	}
	if pipe.TxStatus() != 'I' {
		t.Fatalf("expected ReadyForQuery txStatus 'I', got %q", pipe.TxStatus())
	}
	if len(res3) != 6 {
		t.Fatalf("len(res3) = %d, want 6", len(res3))
	}
	if res3[0].Err != nil || res3[0].RowsAffected != 1 {
		t.Fatalf("Op 0 should succeed: %+v", res3[0])
	}
	if res3[1].Err != nil || len(res3[1].Rows) != 1 || res3[1].Rows[0][1] != "before-abort" {
		t.Fatalf("Op 1 should succeed with before-abort: %+v", res3[1])
	}
	var de *postgres.DriverError
	if !errors.As(res3[2].Err, &de) || de.SQLState != "23505" {
		t.Fatalf("Op 2 expected *DriverError SQLSTATE 23505, got %v", res3[2].Err)
	}
	for idx := 3; idx <= 5; idx++ {
		if !errors.Is(res3[idx].Err, postgres.ErrPipelineAborted) {
			t.Fatalf("Op %d expected ErrPipelineAborted, got %v", idx, res3[idx].Err)
		}
	}

	// Verify Op 3 ("must-not-run") was actually discarded by the server!
	// And verify Batch 4 immediately works on the SAME connection, including Op 4's previously skipped DELETE SQL!
	res4, err := postgres.ExecutePipelineOps(ctx, pipe, []postgres.PipelineOp{
		{Kind: postgres.PipelineOpQuery, Query: "SELECT id, val FROM kv WHERE id = $1", Args: []any{int64(51)}},
		{Kind: postgres.PipelineOpExec, Query: "DELETE FROM kv WHERE id = $1", Args: []any{int64(1)}},
		{Kind: postgres.PipelineOpQuery, Query: "SELECT id, val FROM kv WHERE id = $1", Args: []any{int64(2)}},
	})
	if err != nil {
		t.Fatalf("Batch 4 recovery pipeline failed: %v", err)
	}
	if postgres.FirstPipelineError(res4) != nil {
		t.Fatalf("Batch 4 unexpected op error after resync: %v", postgres.FirstPipelineError(res4))
	}
	if len(res4[0].Rows) != 0 {
		t.Fatalf("id=51 should not have been inserted after pipeline abort, got %v", res4[0].Rows)
	}
	if res4[1].RowsAffected != 1 {
		t.Fatalf("previously skipped DELETE SQL should parse & delete 1 row cleanly, got %d", res4[1].RowsAffected)
	}
	if len(res4[2].Rows) != 1 || res4[2].Rows[0][1] != "v-2" {
		t.Fatalf("expected v-2 on recovered connection, got %+v", res4[2])
	}

	// Batch 5: Parse-stage failure on Op 1 + clean recovery on Batch 6.
	pipe.QueueQuery("SELECT $1::bigint", int64(777))
	pipe.QueueQuery("SELEC BROKEN /* FORCE_SQLSTATE_42601 FAIL_ON_PARSE */")
	pipe.QueueQuery("SELECT $1::bigint", int64(888))
	res5, err := pipe.Sync(ctx)
	if err != nil {
		t.Fatalf("Batch 5 parse-abort Sync failed: %v", err)
	}
	if res5[0].Err != nil || res5[0].Rows[0][0] != int64(777) {
		t.Fatalf("Batch 5 Op 0 unexpected: %+v", res5[0])
	}
	if !errors.As(res5[1].Err, &de) || de.SQLState != "42601" {
		t.Fatalf("Batch 5 Op 1 expected 42601 syntax error, got %v", res5[1].Err)
	}
	if !errors.Is(res5[2].Err, postgres.ErrPipelineAborted) {
		t.Fatalf("Batch 5 Op 2 expected ErrPipelineAborted, got %v", res5[2].Err)
	}

	pipe.QueueQuery("SELECT $1::bigint", int64(999))
	res6, err := pipe.Sync(ctx)
	if err != nil || res6[0].Err != nil || res6[0].Rows[0][0] != int64(999) {
		t.Fatalf("Batch 6 post-parse-error recovery failed: err=%v res=%+v", err, res6)
	}

	// Also verify Conn.Raw + NewPipeline direct extraction from standard *sql.DB.
	stdDB, err := sql.Open("rawgo-pg", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer stdDB.Close()
	stdConn, err := stdDB.Conn(ctx)
	if err != nil {
		t.Fatalf("stdDB.Conn: %v", err)
	}
	defer stdConn.Close()

	if err := stdConn.Raw(func(dc any) error {
		borrowedPipe, pErr := postgres.NewPipeline(dc)
		if pErr != nil {
			return pErr
		}
		defer borrowedPipe.Close() // must NOT close stdConn!
		borrowedPipe.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(9))
		r, sErr := borrowedPipe.Sync(ctx)
		if sErr != nil {
			return sErr
		}
		if len(r) != 1 || len(r[0].Rows) != 1 || r[0].Rows[0][1] != "v-9" {
			return fmt.Errorf("unexpected Raw pipeline result: %+v", r)
		}
		return nil
	}); err != nil {
		t.Fatalf("Conn.Raw NewPipeline failed: %v", err)
	}
	if err := stdConn.PingContext(ctx); err != nil {
		t.Fatalf("borrowed NewPipeline.Close() unexpectedly closed underlying *sql.Conn: %v", err)
	}

	// Verify ExecutePipeline over *rawsql.DB and *rawsql.Conn handles as well.
	rawDB, err := rawsql.FromSQL(stdDB, rawsql.Postgres)
	if err != nil {
		t.Fatalf("rawsql.FromSQL: %v", err)
	}
	defer rawDB.Close()

	rawRes, err := postgres.ExecutePipeline(ctx, rawDB, func(p *postgres.Pipeline) {
		p.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(50))
	})
	if err != nil || len(rawRes) != 1 || len(rawRes[0].Rows) != 1 || rawRes[0].Rows[0][1] != "before-abort" {
		t.Fatalf("ExecutePipeline(*rawsql.DB) failed: err=%v res=%+v", err, rawRes)
	}
}

// ============================================================================
// 2. Logical Replication `pgoutput` v1/v2 Binary Stream Codec & Decoder Tests
// ============================================================================

func TestPGOutputLSNAndReplicationWrappers(t *testing.T) {
	t.Parallel()

	// LSN round-trip including exact prompt canonical example "0/16B3748".
	lsn, err := postgres.ParseLSN("0/16B3748")
	if err != nil {
		t.Fatalf("ParseLSN(0/16B3748): %v", err)
	}
	if lsn != 0x16B3748 {
		t.Fatalf("ParseLSN = 0x%X, want 0x16B3748", lsn)
	}
	if got := postgres.FormatLSN(lsn); got != "0/16B3748" {
		t.Fatalf("FormatLSN = %q, want 0/16B3748", got)
	}

	for _, tc := range []struct {
		str string
		val uint64
	}{
		{"0/0", 0},
		{"1/A", 0x000000010000000A},
		{"FFFFFFFF/FFFFFFFF", 0xFFFFFFFFFFFFFFFF},
		{"12AB/00ef01", 0x000012AB0000EF01},
	} {
		parsed, err := postgres.ParseLSN(tc.str)
		if err != nil || parsed != tc.val {
			t.Fatalf("ParseLSN(%q) = (0x%X, %v), want 0x%X", tc.str, parsed, err, tc.val)
		}
		formatted := postgres.FormatLSN(parsed)
		reparsed, err := postgres.ParseLSN(formatted)
		if err != nil || reparsed != tc.val {
			t.Fatalf("round-trip LSN %q -> %q -> (0x%X, %v)", tc.str, formatted, reparsed, err)
		}
	}

	for _, bad := range []string{"", "16B3748", "/16B3748", "0/", "0/1/2", "123456789/0", "0/123456789", "0/XYZ", "-1/0"} {
		if _, err := postgres.ParseLSN(bad); err == nil {
			t.Fatalf("expected ParseLSN(%q) to fail", bad)
		}
	}

	// Postgres epoch (2000-01-01T00:00:00Z) microsecond conversion across pre-2000, exact epoch, and 2026 timestamps.
	times := []time.Time{
		time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(1999, 12, 31, 23, 59, 59, 999999000, time.UTC),
		time.Date(2026, 11, 16, 4, 24, 45, 654321000, time.UTC),
	}
	for _, ts := range times {
		wRaw, err := postgres.EncodeXLogDataFrame(postgres.XLogDataFrame{
			WALStart:   0x16B3748,
			WALEnd:     0x16B3800,
			ServerTime: ts,
			Payload:    []byte{'E'},
		})
		if err != nil {
			t.Fatalf("EncodeXLogDataFrame: %v", err)
		}
		wDec, err := postgres.DecodeXLogDataFrame(wRaw)
		if err != nil {
			t.Fatalf("DecodeXLogDataFrame: %v", err)
		}
		if wDec.WALStart != 0x16B3748 || wDec.WALEnd != 0x16B3800 || !wDec.ServerTime.Equal(ts) || !bytes.Equal(wDec.Payload, []byte{'E'}) {
			t.Fatalf("XLogDataFrame mismatch: got %+v, want ts=%v", wDec, ts)
		}

		rRaw, err := postgres.EncodeStandbyStatusUpdate(postgres.StandbyStatusUpdate{
			WriteLSN:       0x16B3800,
			FlushLSN:       0x16B3790,
			ApplyLSN:       0x16B3748,
			ClientTime:     ts,
			ReplyRequested: true,
		})
		if err != nil {
			t.Fatalf("EncodeStandbyStatusUpdate: %v", err)
		}
		rDec, err := postgres.DecodeStandbyStatusUpdate(rRaw)
		if err != nil {
			t.Fatalf("DecodeStandbyStatusUpdate: %v", err)
		}
		if rDec.WriteLSN != 0x16B3800 || rDec.FlushLSN != 0x16B3790 || rDec.ApplyLSN != 0x16B3748 || !rDec.ClientTime.Equal(ts) || !rDec.ReplyRequested {
			t.Fatalf("StandbyStatusUpdate mismatch: %+v", rDec)
		}

		kRaw, err := postgres.EncodePrimaryKeepalive(postgres.PrimaryKeepaliveMessage{
			WALEnd:         0x16B3900,
			ServerTime:     ts,
			ReplyRequested: false,
		})
		if err != nil {
			t.Fatalf("EncodePrimaryKeepalive: %v", err)
		}
		kDec, err := postgres.DecodePrimaryKeepalive(kRaw)
		if err != nil || kDec.WALEnd != 0x16B3900 || !kDec.ServerTime.Equal(ts) || kDec.ReplyRequested {
			t.Fatalf("PrimaryKeepalive mismatch: %+v (%v)", kDec, err)
		}
	}
}

func TestPGOutputStreamDecoder_V1AndV2EndToEndAndBoundedLRU(t *testing.T) {
	t.Parallel()

	commitTS := time.Date(2026, 11, 16, 4, 30, 0, 123456000, time.UTC)
	serverTS := commitTS.Add(500 * time.Microsecond)

	// Prepare binary payloads for binary TupleData columns ('b'):
	var binInt8 [8]byte
	binary.BigEndian.PutUint64(binInt8[:], uint64(9001))
	binNumeric, err := postgres.EncodeNumericBinary("12345.6789")
	if err != nil {
		t.Fatalf("EncodeNumericBinary: %v", err)
	}
	sampleUUID, err := postgres.ParseUUID("550e8400-e29b-41d4-a716-446655440000")
	if err != nil {
		t.Fatalf("ParseUUID: %v", err)
	}

	relLedger := postgres.PGOutputRelation{
		RelationID:      16384,
		Namespace:       "public",
		Name:            "ledger_entries",
		ReplicaIdentity: 'f',
		Columns: []postgres.PGOutputColumn{
			{Flags: postgres.PGOutputColumnFlagKey, Name: "id", DataTypeOID: postgres.OIDInt8, TypeModifier: -1},
			{Flags: 0, Name: "account_uuid", DataTypeOID: postgres.OIDUUID, TypeModifier: -1},
			{Flags: 0, Name: "amount", DataTypeOID: postgres.OIDNumeric, TypeModifier: -1},
			{Flags: 0, Name: "memo", DataTypeOID: postgres.OIDText, TypeModifier: -1},
			{Flags: 0, Name: "large_blob", DataTypeOID: postgres.OIDBytea, TypeModifier: -1},
		},
	}

	wrapXLog := func(lsn uint64, payload []byte) []byte {
		w, err := postgres.EncodeXLogDataFrame(postgres.XLogDataFrame{
			WALStart:   lsn,
			WALEnd:     lsn + uint64(len(payload)),
			ServerTime: serverTS,
			Payload:    payload,
		})
		if err != nil {
			t.Fatalf("EncodeXLogDataFrame: %v", err)
		}
		return w
	}

	beginBytes, err := postgres.EncodePGOutputBegin(postgres.PGOutputBegin{
		FinalLSN:   0x16B3748,
		CommitTime: commitTS,
		Xid:        701,
	})
	if err != nil {
		t.Fatalf("EncodePGOutputBegin: %v", err)
	}
	relBytes, err := postgres.EncodePGOutputRelation(relLedger)
	if err != nil {
		t.Fatalf("EncodePGOutputRelation: %v", err)
	}
	insBytes, err := postgres.EncodePGOutputInsert(postgres.PGOutputInsert{
		RelationID: 16384,
		NewTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: binInt8[:]},
				{Kind: postgres.PGOutputTupleBinary, Data: sampleUUID.Bytes()},
				{Kind: postgres.PGOutputTupleBinary, Data: binNumeric},
				{Kind: postgres.PGOutputTupleNull},
				{Kind: postgres.PGOutputTupleText, Data: []byte(`\xdeadbeef`)},
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputInsert: %v", err)
	}

	// Update with 'O' old tuple + 'N' new tuple and 'u' unchanged TOASTed blob!
	updBytes, err := postgres.EncodePGOutputUpdate(postgres.PGOutputUpdate{
		RelationID:   16384,
		OldTupleType: 'O',
		OldTuple: &postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleText, Data: []byte("9001")},
				{Kind: postgres.PGOutputTupleText, Data: []byte("550e8400-e29b-41d4-a716-446655440000")},
				{Kind: postgres.PGOutputTupleText, Data: []byte("12345.6789")},
				{Kind: postgres.PGOutputTupleNull},
				{Kind: postgres.PGOutputTupleNull},
			},
		},
		NewTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: binInt8[:]},
				{Kind: postgres.PGOutputTupleBinary, Data: sampleUUID.Bytes()},
				{Kind: postgres.PGOutputTupleText, Data: []byte("99999.0001")},
				{Kind: postgres.PGOutputTupleText, Data: []byte("settled")},
				{Kind: postgres.PGOutputTupleUnchangedToast},
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputUpdate: %v", err)
	}

	delBytes, err := postgres.EncodePGOutputDelete(postgres.PGOutputDelete{
		RelationID:   16384,
		OldTupleType: 'K',
		OldTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: binInt8[:]},
				{Kind: postgres.PGOutputTupleNull},
				{Kind: postgres.PGOutputTupleNull},
				{Kind: postgres.PGOutputTupleNull},
				{Kind: postgres.PGOutputTupleNull},
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputDelete: %v", err)
	}

	truncBytes, err := postgres.EncodePGOutputTruncate(postgres.PGOutputTruncate{
		OptionFlags: postgres.PGOutputTruncateCascade | postgres.PGOutputTruncateRestartIdentity,
		RelationIDs: []uint32{16384},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputTruncate: %v", err)
	}

	commitBytes, err := postgres.EncodePGOutputCommit(postgres.PGOutputCommit{
		Flags:             0,
		CommitLSN:         0x16B3748,
		TransactionEndLSN: 0x16B3900,
		CommitTime:        commitTS,
	})
	if err != nil {
		t.Fatalf("EncodePGOutputCommit: %v", err)
	}

	dec := postgres.NewPGOutputStreamDecoder(postgres.PGOutputDecoderConfig{MaxRelations: 2})

	evBegin, err := dec.DecodeXLogData(wrapXLog(0x16B3000, beginBytes))
	if err != nil || evBegin.Type != 'B' || evBegin.Xid != 701 || !evBegin.Begin.CommitTime.Equal(commitTS) {
		t.Fatalf("Decode Begin failed: %+v (%v)", evBegin, err)
	}

	evRel, err := dec.DecodeXLogData(wrapXLog(0x16B3100, relBytes))
	if err != nil || evRel.Type != 'R' || evRel.RelationName != "ledger_entries" || dec.CachedRelationCount() != 1 {
		t.Fatalf("Decode Relation failed: %+v (%v)", evRel, err)
	}

	evIns, err := dec.DecodeXLogData(wrapXLog(0x16B3200, insBytes))
	if err != nil {
		t.Fatalf("Decode Insert failed: %v", err)
	}
	if evIns.Xid != 701 || evIns.Values["id"] != int64(9001) ||
		evIns.Values["account_uuid"] != "550e8400-e29b-41d4-a716-446655440000" ||
		evIns.Values["amount"] != "12345.6789" ||
		evIns.Values["memo"] != nil || !evIns.Columns[3].Null ||
		!bytes.Equal(evIns.Values["large_blob"].([]byte), []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("unexpected hydrated Insert event: %+v", evIns)
	}

	evUpd, err := dec.DecodeXLogData(wrapXLog(0x16B3300, updBytes))
	if err != nil {
		t.Fatalf("Decode Update failed: %v", err)
	}
	if evUpd.OldValues["amount"] != "12345.6789" || evUpd.Values["amount"] != "99999.0001" ||
		evUpd.Values["memo"] != "settled" || !evUpd.Columns[4].UnchangedToast {
		t.Fatalf("unexpected hydrated Update event: %+v", evUpd)
	}
	if _, exists := evUpd.Values["large_blob"]; exists {
		t.Fatal("unchanged TOAST column must not overwrite Values map with nil")
	}

	evDel, err := dec.DecodeXLogData(wrapXLog(0x16B3400, delBytes))
	if err != nil || evDel.OldValues["id"] != int64(9001) || evDel.Delete.OldTupleType != 'K' {
		t.Fatalf("Decode Delete failed: %+v (%v)", evDel, err)
	}

	evTrunc, err := dec.DecodeXLogData(wrapXLog(0x16B3500, truncBytes))
	if err != nil || evTrunc.Truncate.OptionFlags != 3 || evTrunc.RelationName != "ledger_entries" {
		t.Fatalf("Decode Truncate failed: %+v (%v)", evTrunc, err)
	}

	evCom, err := dec.DecodeXLogData(wrapXLog(0x16B3748, commitBytes))
	if err != nil || evCom.Type != 'C' || evCom.Xid != 701 || evCom.Commit.TransactionEndLSN != 0x16B3900 {
		t.Fatalf("Decode Commit failed: %+v (%v)", evCom, err)
	}

	// pgoutput v2 streamed transaction ('S' -> in-stream 'R' & 'I' with StreamXid -> 'E' -> 'c')
	// AND verify bounded MaxRelations=2 LRU eviction!
	sStart, _ := postgres.EncodePGOutputStreamStart(postgres.PGOutputStreamStart{Xid: 888, FirstSegment: true})
	rel2, _ := postgres.EncodePGOutputRelation(postgres.PGOutputRelation{
		StreamXid:       888,
		RelationID:      20001,
		Namespace:       "audit",
		Name:            "events_a",
		ReplicaIdentity: 'd',
		Columns:         []postgres.PGOutputColumn{{Flags: 1, Name: "id", DataTypeOID: postgres.OIDInt8, TypeModifier: -1}},
	})
	rel3, _ := postgres.EncodePGOutputRelation(postgres.PGOutputRelation{
		StreamXid:       888,
		RelationID:      20002,
		Namespace:       "audit",
		Name:            "events_b",
		ReplicaIdentity: 'd',
		Columns:         []postgres.PGOutputColumn{{Flags: 1, Name: "id", DataTypeOID: postgres.OIDInt8, TypeModifier: -1}},
	})
	insV2, _ := postgres.EncodePGOutputInsert(postgres.PGOutputInsert{
		StreamXid:  888,
		RelationID: 20002,
		NewTuple:   postgres.TupleData{Columns: []postgres.TupleColumn{{Kind: postgres.PGOutputTupleText, Data: []byte("42")}}},
	})
	sStop := postgres.EncodePGOutputStreamStop()
	sCommit, _ := postgres.EncodePGOutputStreamCommit(postgres.PGOutputStreamCommit{
		Xid:               888,
		CommitLSN:         0x2000000,
		TransactionEndLSN: 0x2000100,
		CommitTime:        commitTS,
	})

	if _, err := dec.DecodePayload(sStart); err != nil {
		t.Fatalf("v2 StreamStart: %v", err)
	}
	if _, err := dec.DecodePayload(rel2); err != nil {
		t.Fatalf("v2 rel2: %v", err)
	}
	if _, err := dec.DecodePayload(rel3); err != nil {
		t.Fatalf("v2 rel3: %v", err)
	}
	if dec.CachedRelationCount() != 2 {
		t.Fatalf("CachedRelationCount = %d, want bounded 2", dec.CachedRelationCount())
	}
	// Relation 16384 was LRU-evicted when 20001 and 20002 were inserted!
	if _, ok := dec.Relation(16384); ok {
		t.Fatal("expected RelationID 16384 to be evicted by MaxRelations=2 LRU")
	}
	evInsV2, err := dec.DecodePayload(insV2)
	if err != nil || evInsV2.Xid != 888 || evInsV2.Values["id"] != int64(42) {
		t.Fatalf("v2 in-stream Insert failed: %+v (%v)", evInsV2, err)
	}
	if _, err := dec.DecodePayload(sStop); err != nil {
		t.Fatalf("v2 StreamStop: %v", err)
	}
	if _, err := dec.DecodePayload(sCommit); err != nil {
		t.Fatalf("v2 StreamCommit: %v", err)
	}

	// Referencing evicted RelationID 16384 now returns ErrUnknownPGOutputRelation cleanly.
	if _, err := dec.DecodePayload(insBytes); !errors.Is(err, postgres.ErrUnknownPGOutputRelation) {
		t.Fatalf("expected ErrUnknownPGOutputRelation for evicted schema, got %v", err)
	}
}

func TestPGOutputCodec_MalformedAndTruncatedFramesNeverPanic(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	relFrame, _ := postgres.EncodePGOutputRelation(postgres.PGOutputRelation{
		RelationID:      1,
		Namespace:       "public",
		Name:            "t",
		ReplicaIdentity: 'd',
		Columns:         []postgres.PGOutputColumn{{Flags: 1, Name: "id", DataTypeOID: postgres.OIDInt8, TypeModifier: -1}},
	})
	insFrame, _ := postgres.EncodePGOutputInsert(postgres.PGOutputInsert{
		RelationID: 1,
		NewTuple:   postgres.TupleData{Columns: []postgres.TupleColumn{{Kind: 't', Data: []byte("123")}}},
	})
	updFrame, _ := postgres.EncodePGOutputUpdate(postgres.PGOutputUpdate{
		RelationID:   1,
		OldTupleType: 'K',
		OldTuple:     &postgres.TupleData{Columns: []postgres.TupleColumn{{Kind: 't', Data: []byte("123")}}},
		NewTuple:     postgres.TupleData{Columns: []postgres.TupleColumn{{Kind: 't', Data: []byte("456")}}},
	})
	delFrame, _ := postgres.EncodePGOutputDelete(postgres.PGOutputDelete{
		RelationID:   1,
		OldTupleType: 'K',
		OldTuple:     postgres.TupleData{Columns: []postgres.TupleColumn{{Kind: 't', Data: []byte("123")}}},
	})
	truncFrame, _ := postgres.EncodePGOutputTruncate(postgres.PGOutputTruncate{RelationIDs: []uint32{1, 2}})
	beginFrame, _ := postgres.EncodePGOutputBegin(postgres.PGOutputBegin{FinalLSN: 10, CommitTime: ts, Xid: 1})
	commitFrame, _ := postgres.EncodePGOutputCommit(postgres.PGOutputCommit{CommitLSN: 10, TransactionEndLSN: 20, CommitTime: ts})
	xlogFrame, _ := postgres.EncodeXLogDataFrame(postgres.XLogDataFrame{WALStart: 1, WALEnd: 2, ServerTime: ts, Payload: insFrame})
	ackFrame, _ := postgres.EncodeStandbyStatusUpdate(postgres.StandbyStatusUpdate{WriteLSN: 1, ClientTime: ts})

	dec := postgres.NewPGOutputStreamDecoder(postgres.PGOutputDecoderConfig{MaxRelations: 8})
	_, _ = dec.DecodePayload(relFrame)

	validFrames := [][]byte{relFrame, insFrame, updFrame, delFrame, truncFrame, beginFrame, commitFrame}
	for _, vf := range validFrames {
		// Every truncated prefix must return an error without panicking!
		for cut := 0; cut < len(vf); cut++ {
			if _, err := dec.DecodePayload(vf[:cut]); err == nil {
				t.Fatalf("expected error on truncated %q prefix len=%d/%d", vf[0], cut, len(vf))
			}
		}
		// Appending trailing garbage byte must also be rejected!
		withTrailing := append(append([]byte(nil), vf...), 0x99)
		if _, err := dec.DecodePayload(withTrailing); err == nil {
			t.Fatalf("expected error on trailing byte for %q", vf[0])
		}
	}

	for cut := 0; cut < 25; cut++ {
		if _, err := postgres.DecodeXLogDataFrame(xlogFrame[:cut]); err == nil {
			t.Fatalf("expected error on short XLogDataFrame len=%d", cut)
		}
	}
	for cut := 0; cut < len(ackFrame); cut++ {
		if _, err := postgres.DecodeStandbyStatusUpdate(ackFrame[:cut]); err == nil {
			t.Fatalf("expected error on short StandbyStatusUpdate len=%d", cut)
		}
	}

	// Forged huge counts must fail immediately without OOM panic:
	forgedTrunc := []byte{'T', 0xff, 0xff, 0xff, 0xff, 0x00, 0, 0, 0, 1}
	if _, err := postgres.DecodePGOutputTruncate(forgedTrunc); err == nil {
		t.Fatal("expected forged Truncate NumRelations=0xFFFFFFFF to fail")
	}
	forgedInsertLen := []byte{'I', 0, 0, 0, 1, 'N', 0, 1, 't', 0x7f, 0xff, 0xff, 0xff, 'a'}
	if _, err := postgres.DecodePGOutputInsert(forgedInsertLen); err == nil {
		t.Fatal("expected forged TupleData column length=0x7FFFFFFF to fail")
	}
	unterminatedRel := []byte{'R', 0, 0, 0, 1, 'p', 'u', 'b'} // no NUL terminator
	if _, err := postgres.DecodePGOutputRelation(unterminatedRel); err == nil {
		t.Fatal("expected unterminated CString in Relation to fail")
	}
}

// ============================================================================
// 3. Benchmarks (`BenchmarkPGPipeline*` and `BenchmarkPGOutput*`)
// ============================================================================

func BenchmarkPGPipeline_16Ops(b *testing.B) {
	ctx := context.Background()
	srv := startPipelineLoopbackServer(b, 0)
	pipe, err := postgres.DialPipelineConfig(ctx, srv.config())
	if err != nil {
		b.Fatalf("DialPipelineConfig: %v", err)
	}
	defer pipe.Close()

	// Prime prepared statement cache once before timing loop.
	pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(1), "seed")
	pipe.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(1))
	if _, err := pipe.Sync(ctx); err != nil {
		b.Fatalf("warmup Sync: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for k := 0; k < 8; k++ {
			pipe.QueueExec("INSERT INTO kv (id, val) VALUES ($1, $2)", int64(1), "bench")
			pipe.QueueQuery("SELECT id, val FROM kv WHERE id = $1", int64(1))
		}
		res, err := pipe.Sync(ctx)
		if err != nil || len(res) != 16 {
			b.Fatalf("Sync failed: %v (len=%d)", err, len(res))
		}
	}
}

func BenchmarkPGOutputEncodeInsert(b *testing.B) {
	var idBuf [8]byte
	binary.BigEndian.PutUint64(idBuf[:], 42)
	msg := postgres.PGOutputInsert{
		RelationID: 16384,
		NewTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: idBuf[:]},
				{Kind: postgres.PGOutputTupleText, Data: []byte("acct_prod_us_east_001")},
				{Kind: postgres.PGOutputTupleText, Data: []byte("1999.9500")},
				{Kind: postgres.PGOutputTupleUnchangedToast},
			},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := postgres.EncodePGOutputInsert(msg)
		if err != nil || len(raw) == 0 {
			b.Fatalf("EncodePGOutputInsert: %v", err)
		}
	}
}

func BenchmarkPGOutputDecodeInsert(b *testing.B) {
	var idBuf [8]byte
	binary.BigEndian.PutUint64(idBuf[:], 42)
	raw, err := postgres.EncodePGOutputInsert(postgres.PGOutputInsert{
		RelationID: 16384,
		NewTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: idBuf[:]},
				{Kind: postgres.PGOutputTupleText, Data: []byte("acct_prod_us_east_001")},
				{Kind: postgres.PGOutputTupleText, Data: []byte("1999.9500")},
				{Kind: postgres.PGOutputTupleUnchangedToast},
			},
		},
	})
	if err != nil {
		b.Fatalf("EncodePGOutputInsert: %v", err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec, err := postgres.DecodePGOutputInsert(raw)
		if err != nil || len(dec.NewTuple.Columns) != 4 {
			b.Fatalf("DecodePGOutputInsert: %v", err)
		}
	}
}

func BenchmarkPGOutputStreamDecoder(b *testing.B) {
	dec := postgres.NewPGOutputStreamDecoder(postgres.PGOutputDecoderConfig{MaxRelations: 128})
	relRaw, _ := postgres.EncodePGOutputRelation(postgres.PGOutputRelation{
		RelationID:      16384,
		Namespace:       "public",
		Name:            "accounts",
		ReplicaIdentity: 'd',
		Columns: []postgres.PGOutputColumn{
			{Flags: postgres.PGOutputColumnFlagKey, Name: "id", DataTypeOID: postgres.OIDInt8, TypeModifier: -1},
			{Flags: 0, Name: "code", DataTypeOID: postgres.OIDText, TypeModifier: -1},
			{Flags: 0, Name: "active", DataTypeOID: postgres.OIDBool, TypeModifier: -1},
		},
	})
	if _, err := dec.DecodePayload(relRaw); err != nil {
		b.Fatalf("seed relation: %v", err)
	}

	var idBuf [8]byte
	binary.BigEndian.PutUint64(idBuf[:], 777)
	insPayload, _ := postgres.EncodePGOutputInsert(postgres.PGOutputInsert{
		RelationID: 16384,
		NewTuple: postgres.TupleData{
			Columns: []postgres.TupleColumn{
				{Kind: postgres.PGOutputTupleBinary, Data: idBuf[:]},
				{Kind: postgres.PGOutputTupleText, Data: []byte("ACC-777")},
				{Kind: postgres.PGOutputTupleBinary, Data: []byte{1}},
			},
		},
	})
	xlogRaw, _ := postgres.EncodeXLogDataFrame(postgres.XLogDataFrame{
		WALStart:   0x16B3748,
		WALEnd:     0x16B3800,
		ServerTime: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
		Payload:    insPayload,
	})

	b.SetBytes(int64(len(xlogRaw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ev, err := dec.DecodeXLogData(xlogRaw)
		if err != nil || ev.Values["id"] != int64(777) {
			b.Fatalf("DecodeXLogData: %v", err)
		}
	}
}
