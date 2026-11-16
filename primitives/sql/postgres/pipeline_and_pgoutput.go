package postgres

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// 1. PostgreSQL 14+ Wire Protocol v3 Extended-Query Pipeline Mode
// ============================================================================

var (
	// ErrPipelineAborted marks operations queued after a failed operation within
	// the same PostgreSQL v3 pipeline batch before Sync ('S'). When operation i
	// returns an ErrorResponse ('E'), PostgreSQL discards subsequent extended-query
	// frames until Sync ('S') and resynchronizes at ReadyForQuery ('Z').
	ErrPipelineAborted = errors.New("postgres: pipeline aborted by earlier error before Sync")

	// ErrPipelineClosed indicates an operation was attempted on a closed Pipeline.
	ErrPipelineClosed = errors.New("postgres: pipeline connection is closed")
)

// PipelineOpKind distinguishes Exec (command tag / rows affected) from Query (row-set) pipeline items.
type PipelineOpKind uint8

const (
	PipelineOpExec PipelineOpKind = iota + 1
	PipelineOpQuery
)

// PipelineOp describes a declarative operation for ExecutePipelineOps.
type PipelineOp struct {
	Kind  PipelineOpKind
	Query string
	Args  []any
}

// PipelineResult holds the FIFO-ordered outcome for one queued operation in a Pipeline batch.
type PipelineResult struct {
	CommandTag   string
	RowsAffected int64
	Columns      []string
	Rows         [][]any
	Err          error
}

// FirstPipelineError returns the first non-nil operation error in results (typically the root
// server ErrorResponse before any subsequent ErrPipelineAborted entries), or nil if all succeeded.
func FirstPipelineError(results []PipelineResult) error {
	for i := range results {
		if results[i].Err != nil {
			return results[i].Err
		}
	}
	return nil
}

type pendingPipelineStmt struct {
	query string
	name  string
}

type queuedPipelineOp struct {
	kind           PipelineOpKind
	query          string
	mutating       bool
	sentClose      bool
	sentParse      bool
	sentStmtDesc   bool
	sentBind       bool
	sentPortalDesc bool
	prepMeta       *pendingPipelineStmt
	prepParamOIDs  []uint32
	prepCols       []pgColDesc
}

// Pipeline implements PostgreSQL 14+ Wire Protocol v3 Extended-Query Pipeline Mode
// over a rawgo-pg wire connection (either dedicated via DialPipeline / DialPipelineConfig,
// or borrowed from *sql.Conn / *rawsql.Conn via Conn.Raw / NewPipeline / ExecutePipeline).
//
// Queued operations write Extended Query frames ('P' when uncached, 'B', 'D', 'E', and optional 'H')
// back-to-back onto a buffered writer without waiting for intermediate round-trips, then flush a
// single terminal 'S' (Sync) frame and drain all K responses in exact FIFO order up to ReadyForQuery ('Z').
type Pipeline struct {
	mu          sync.Mutex
	conn        *pgConn
	owned       bool
	sendBuf     bytes.Buffer
	bw          *bufio.Writer
	bindScratch bytes.Buffer
	ops         []queuedPipelineOp
	inBatchStmt map[string]string
	buildErr    error
	lastAborted bool
	closed      atomic.Bool
}

// DialPipeline parses dsn and establishes an owned, dedicated PostgreSQL v3 connection
// wrapped in a *Pipeline. The caller owns calling Close() on the returned *Pipeline.
func DialPipeline(ctx context.Context, dsn string) (*Pipeline, error) {
	cfg, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	return DialPipelineConfig(ctx, cfg)
}

// DialPipelineConfig validates cfg and establishes an owned, dedicated PostgreSQL v3
// connection wrapped in a *Pipeline. The caller owns calling Close() on the returned *Pipeline.
func DialPipelineConfig(ctx context.Context, cfg Config) (*Pipeline, error) {
	connector, err := NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	dc, err := connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pc, ok := dc.(*pgConn)
	if !ok {
		_ = dc.Close()
		return nil, newPGError("protocol", "", false, "unexpected driver connection type for Pipeline", nil)
	}
	return newPipelineWithConn(pc, true), nil
}

// NewPipeline wraps a rawgo-pg driver.Conn (for example inside `*sql.Conn.Raw(func(dc any) error { ... })`)
// as a borrowed *Pipeline. Calling Close() on a borrowed *Pipeline clears unsent batch state
// without closing the caller's underlying connection.
func NewPipeline(driverConn any) (*Pipeline, error) {
	pc, ok := driverConn.(*pgConn)
	if !ok || pc == nil {
		return nil, newPGError("config", "", false,
			fmt.Sprintf("unsupported driver connection %T for NewPipeline (expected rawgo-pg driver.Conn)", driverConn), nil)
	}
	return newPipelineWithConn(pc, false), nil
}

func newPipelineWithConn(pc *pgConn, owned bool) *Pipeline {
	p := &Pipeline{
		conn:        pc,
		owned:       owned,
		inBatchStmt: make(map[string]string, 16),
	}
	p.bw = bufio.NewWriterSize(&p.sendBuf, 32*1024)
	return p
}

// WithPipeline acquires or extracts a rawgo-pg wire connection from dbOrConn (*Pipeline,
// *sql.Conn, *rawsql.Conn, *sql.DB, *rawsql.DB, or driver.Conn via Conn.Raw) and invokes fn.
func WithPipeline(ctx context.Context, dbOrConn any, fn func(p *Pipeline) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return newPGError("config", "", false, "Pipeline callback fn must not be nil", nil)
	}
	if existing, ok := dbOrConn.(*Pipeline); ok {
		if existing == nil {
			return newPGError("config", "", false, "Pipeline handle must not be nil", nil)
		}
		return fn(existing)
	}
	return withPGConn(ctx, dbOrConn, func(pc *pgConn) error {
		p := newPipelineWithConn(pc, false)
		return fn(p)
	})
}

// ExecutePipeline queues operations inside build(p) and executes them in a single terminal
// Sync ('S') round-trip over dbOrConn (*Pipeline, *sql.Conn, *rawsql.Conn, *sql.DB, *rawsql.DB,
// or rawgo-pg driver.Conn extracted via Conn.Raw).
func ExecutePipeline(ctx context.Context, dbOrConn any, build func(p *Pipeline)) ([]PipelineResult, error) {
	if build == nil {
		return nil, newPGError("config", "", false, "ExecutePipeline build callback must not be nil", nil)
	}
	var results []PipelineResult
	err := WithPipeline(ctx, dbOrConn, func(p *Pipeline) error {
		p.ResetBatch()
		build(p)
		var syncErr error
		results, syncErr = p.Sync(ctx)
		return syncErr
	})
	return results, err
}

// ExecutePipelineOps queues ops onto a Pipeline over dbOrConn and executes them in a single Sync round-trip.
func ExecutePipelineOps(ctx context.Context, dbOrConn any, ops []PipelineOp) ([]PipelineResult, error) {
	return ExecutePipeline(ctx, dbOrConn, func(p *Pipeline) {
		for _, op := range ops {
			switch op.Kind {
			case PipelineOpQuery:
				p.QueueQuery(op.Query, op.Args...)
			default:
				p.QueueExec(op.Query, op.Args...)
			}
		}
	})
}

// QueuedLen returns the number of operations currently buffered awaiting Sync.
func (p *Pipeline) QueuedLen() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ops)
}

// LastBatchAborted reports whether the most recent Sync batch encountered an operation ErrorResponse ('E')
// before resynchronizing at ReadyForQuery ('Z').
func (p *Pipeline) LastBatchAborted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastAborted
}

// TxStatus returns the latest PostgreSQL backend transaction status indicator ('I', 'T', or 'E')
// observed at ReadyForQuery ('Z').
func (p *Pipeline) TxStatus() byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return 0
	}
	p.conn.mu.Lock()
	st := p.conn.txStatus
	p.conn.mu.Unlock()
	return st
}

// ResetBatch discards any unsent queued frames in the current batch without touching the wire.
func (p *Pipeline) ResetBatch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resetBatchLocked()
}

func (p *Pipeline) resetBatchLocked() {
	p.bw.Reset(&p.sendBuf)
	p.sendBuf.Reset()
	p.bindScratch.Reset()
	clear(p.ops)
	p.ops = p.ops[:0]
	clear(p.inBatchStmt)
	p.buildErr = nil
}

// Close releases resources associated with p. If p owns a dedicated connection (created via
// DialPipeline / DialPipelineConfig), Close sends Terminate ('X') and closes the socket.
// If p wraps a borrowed connection (NewPipeline / Conn.Raw), Close leaves the underlying connection open.
func (p *Pipeline) Close() error {
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	p.mu.Lock()
	p.resetBatchLocked()
	owned := p.owned
	pc := p.conn
	p.mu.Unlock()
	if owned && pc != nil {
		return pc.Close()
	}
	return nil
}

// QueueExec appends an Extended-Query DML/DDL operation ('P' if uncached, 'B', 'E') onto the
// pipeline's buffered writer without performing a network round-trip. Returns the 0-based index
// of the operation in the current batch.
func (p *Pipeline) QueueExec(query string, args ...any) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.queueOpLocked(PipelineOpExec, query, args)
}

// QueueQuery appends an Extended-Query row-returning operation ('P' if uncached, 'B', 'D', 'E')
// onto the pipeline's buffered writer without performing a network round-trip. Returns the 0-based
// index of the operation in the current batch.
func (p *Pipeline) QueueQuery(query string, args ...any) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.queueOpLocked(PipelineOpQuery, query, args)
}

// QueueFlush writes a PostgreSQL Flush ('H') message into the buffered pipeline stream,
// requesting that the backend flush its output buffer prior to reaching the terminal Sync ('S').
func (p *Pipeline) QueueFlush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() || p.buildErr != nil {
		return
	}
	var flushFrame = [5]byte{'H', 0, 0, 0, 4}
	_, _ = p.bw.Write(flushFrame[:])
}

// Flush is an alias for QueueFlush writing an Extended-Query Flush ('H') frame into the pipeline stream.
func (p *Pipeline) Flush() {
	p.QueueFlush()
}

func (p *Pipeline) queueOpLocked(kind PipelineOpKind, query string, rawArgs []any) int {
	idx := len(p.ops)
	if p.closed.Load() {
		if p.buildErr == nil {
			p.buildErr = ErrPipelineClosed
		}
		p.ops = append(p.ops, queuedPipelineOp{kind: kind, query: query})
		return idx
	}
	if strings.IndexByte(query, 0) >= 0 {
		if p.buildErr == nil {
			p.buildErr = newPGError("protocol", "22021", false, "PostgreSQL pipeline query cannot contain NUL byte", nil)
		}
		p.ops = append(p.ops, queuedPipelineOp{kind: kind, query: query})
		return idx
	}

	namedArgs, err := normalizePipelineArgs(rawArgs)
	if err != nil {
		if p.buildErr == nil {
			p.buildErr = err
		}
		p.ops = append(p.ops, queuedPipelineOp{kind: kind, query: query})
		return idx
	}

	pc := p.conn
	pc.mu.Lock()
	preferBinary := pc.cfg.PreferBinaryProtocol
	loc := pc.cfg.Loc

	var (
		stmtName     string
		paramOIDs    []uint32
		knownCols    []pgColDesc
		sentClose    bool
		sentParse    bool
		sentStmtDesc bool
		prepMeta     *pendingPipelineStmt
	)

	if pc.stmtCache != nil && pc.stmtCache.capacity > 0 {
		if cached, ok := pc.stmtCache.get(query); ok {
			stmtName = cached.name
			paramOIDs = cached.paramOIDs
			knownCols = cached.cols
		} else if batchName, ok := p.inBatchStmt[query]; ok {
			stmtName = batchName
		} else {
			pc.stmtCounter++
			stmtName = fmt.Sprintf("rawgo_p_%d", pc.stmtCounter)
			if evicted := pc.stmtCache.evictIfFull(); evicted != "" {
				writeCloseFrameBW(p.bw, 'S', evicted)
				sentClose = true
			}
			writeParseFrameBW(p.bw, stmtName, query)
			writeDescribeFrameBW(p.bw, 'S', stmtName)
			sentParse = true
			sentStmtDesc = true
			p.inBatchStmt[query] = stmtName
			prepMeta = &pendingPipelineStmt{query: query, name: stmtName}
		}
	} else {
		// Unnamed statement when statement caching is disabled.
		stmtName = ""
		writeParseFrameBW(p.bw, "", query)
		sentParse = true
	}
	pc.mu.Unlock()

	resFormats := buildResultFormatCodes(knownCols, preferBinary)
	if bindErr := writeBindFrameBW(p.bw, &p.bindScratch, "", stmtName, namedArgs, paramOIDs, resFormats, preferBinary, loc); bindErr != nil {
		if p.buildErr == nil {
			p.buildErr = bindErr
		}
		p.ops = append(p.ops, queuedPipelineOp{kind: kind, query: query})
		return idx
	}

	sentPortalDesc := false
	if kind == PipelineOpQuery {
		writeDescribeFrameBW(p.bw, 'P', "")
		sentPortalDesc = true
	}
	writeExecuteFrameBW(p.bw, "", 0)

	op := queuedPipelineOp{
		kind:           kind,
		query:          query,
		mutating:       isMutatingPGSQL(query),
		sentClose:      sentClose,
		sentParse:      sentParse,
		sentStmtDesc:   sentStmtDesc,
		sentBind:       true,
		sentPortalDesc: sentPortalDesc,
		prepMeta:       prepMeta,
	}
	if op.sentParse && int(len(p.sendBuf.Bytes())+p.bw.Buffered()) > pc.cfg.MaxMessageBytes*4 {
		if p.buildErr == nil {
			p.buildErr = newPGError("protocol", "", false, "queued pipeline batch exceeds maximum buffered byte cap", nil)
		}
	}
	p.ops = append(p.ops, op)
	return idx
}

func normalizePipelineArgs(rawArgs []any) ([]driver.NamedValue, error) {
	if len(rawArgs) == 0 {
		return nil, nil
	}
	out := make([]driver.NamedValue, len(rawArgs))
	for i, v := range rawArgs {
		nv := driver.NamedValue{Ordinal: i + 1, Value: v}
		err := checkPGNamedValue(&nv)
		if err != nil && !errors.Is(err, driver.ErrSkip) {
			return nil, err
		}
		out[i] = nv
	}
	return out, nil
}

func writeParseFrameBW(bw *bufio.Writer, stmtName, query string) {
	// 'P' + int32(4 + len(stmtName) + 1 + len(query) + 1 + 2) + stmtName\0 + query\0 + int16(0)
	frameLen := uint32(4 + len(stmtName) + 1 + len(query) + 1 + 2)
	var hdr [5]byte
	hdr[0] = 'P'
	binary.BigEndian.PutUint32(hdr[1:5], frameLen)
	_, _ = bw.Write(hdr[:])
	_, _ = bw.WriteString(stmtName)
	_ = bw.WriteByte(0)
	_, _ = bw.WriteString(query)
	var tail [3]byte // trailing NUL for query + uint16(0) prespecified param OIDs
	_, _ = bw.Write(tail[:])
}

func writeDescribeFrameBW(bw *bufio.Writer, kind byte, name string) {
	frameLen := uint32(4 + 1 + len(name) + 1)
	var hdr [6]byte
	hdr[0] = 'D'
	binary.BigEndian.PutUint32(hdr[1:5], frameLen)
	hdr[5] = kind
	_, _ = bw.Write(hdr[:])
	if name != "" {
		_, _ = bw.WriteString(name)
	}
	_ = bw.WriteByte(0)
}

func writeCloseFrameBW(bw *bufio.Writer, kind byte, name string) {
	frameLen := uint32(4 + 1 + len(name) + 1)
	var hdr [6]byte
	hdr[0] = 'C'
	binary.BigEndian.PutUint32(hdr[1:5], frameLen)
	hdr[5] = kind
	_, _ = bw.Write(hdr[:])
	if name != "" {
		_, _ = bw.WriteString(name)
	}
	_ = bw.WriteByte(0)
}

func writeExecuteFrameBW(bw *bufio.Writer, portalName string, maxRows uint32) {
	if portalName == "" && maxRows == 0 {
		var unnamedExec = [10]byte{'E', 0, 0, 0, 9, 0, 0, 0, 0, 0}
		_, _ = bw.Write(unnamedExec[:])
		return
	}
	frameLen := uint32(4 + len(portalName) + 1 + 4)
	var hdr [5]byte
	hdr[0] = 'E'
	binary.BigEndian.PutUint32(hdr[1:5], frameLen)
	_, _ = bw.Write(hdr[:])
	_, _ = bw.WriteString(portalName)
	var tail [5]byte
	binary.BigEndian.PutUint32(tail[1:5], maxRows)
	_, _ = bw.Write(tail[:])
}

func writeBindFrameBW(
	bw *bufio.Writer,
	scratch *bytes.Buffer,
	portalName, stmtName string,
	args []driver.NamedValue,
	paramOIDs []uint32,
	resultFormats []uint16,
	preferBinary bool,
	loc *time.Location,
) error {
	scratch.Reset()
	scratch.WriteString(portalName)
	scratch.WriteByte(0)
	scratch.WriteString(stmtName)
	scratch.WriteByte(0)

	var u16 [2]byte
	var i32 [4]byte

	if len(args) == 0 {
		// 0 param format codes + 0 param values = 4 zero bytes
		var zero4 [4]byte
		scratch.Write(zero4[:])
	} else {
		// Reserve space for format codes first, then encode values directly into a second segment or inline
		type encParam struct {
			isNull bool
			fmt    uint16
			raw    []byte
		}
		var stackParams [8]encParam
		var params []encParam
		if len(args) <= len(stackParams) {
			params = stackParams[:len(args)]
		} else {
			params = make([]encParam, len(args))
		}
		for i, a := range args {
			if a.Value == nil {
				params[i] = encParam{isNull: true, fmt: 0}
				continue
			}
			var pOID uint32
			if i < len(paramOIDs) {
				pOID = paramOIDs[i]
			}
			fmtCode, rawBytes, err := encodePGParamForOID(a.Value, pOID, preferBinary, loc)
			if err != nil {
				return err
			}
			params[i] = encParam{fmt: fmtCode, raw: rawBytes}
		}

		binary.BigEndian.PutUint16(u16[:], uint16(len(params)))
		scratch.Write(u16[:])
		for _, ep := range params {
			binary.BigEndian.PutUint16(u16[:], ep.fmt)
			scratch.Write(u16[:])
		}

		binary.BigEndian.PutUint16(u16[:], uint16(len(params)))
		scratch.Write(u16[:])
		for _, ep := range params {
			if ep.isNull {
				binary.BigEndian.PutUint32(i32[:], 0xffffffff)
				scratch.Write(i32[:])
				continue
			}
			binary.BigEndian.PutUint32(i32[:], uint32(len(ep.raw)))
			scratch.Write(i32[:])
			scratch.Write(ep.raw)
		}
	}

	if len(resultFormats) == 0 {
		resultFormats = []uint16{0}
	}
	binary.BigEndian.PutUint16(u16[:], uint16(len(resultFormats)))
	scratch.Write(u16[:])
	for _, rf := range resultFormats {
		binary.BigEndian.PutUint16(u16[:], rf)
		scratch.Write(u16[:])
	}

	body := scratch.Bytes()
	var hdr [5]byte
	hdr[0] = 'B'
	binary.BigEndian.PutUint32(hdr[1:5], uint32(4+len(body)))
	_, _ = bw.Write(hdr[:])
	_, _ = bw.Write(body)
	return nil
}

// Sync appends the terminal PostgreSQL Sync ('S') message, flushes all buffered Extended-Query
// frames to the wire in a single batch write, and drains all K operation responses in exact FIFO
// order up to ReadyForQuery ('Z').
//
// Pipeline-Abort Semantics:
//   - If operation i returns an ErrorResponse ('E'), results[i].Err is set to that *DriverError,
//     results[i+1..K-1].Err are marked with ErrPipelineAborted, and Sync drains until
//     ReadyForQuery ('Z') so the connection is cleanly resynchronized and immediately reusable
//     for subsequent pipelines!
//   - Top-level err is non-nil only when the pipeline could not be transmitted or wire
//     synchronization was lost (e.g., ErrPipelineClosed, client parameter encoding error,
//     transport failure, context cancellation without resync, or FATAL server termination).
func (p *Pipeline) Sync(ctx context.Context) ([]PipelineResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if p.closed.Load() {
		return nil, ErrPipelineClosed
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed.Load() {
		return nil, ErrPipelineClosed
	}
	if p.buildErr != nil {
		err := p.buildErr
		p.resetBatchLocked()
		return nil, err
	}

	pc := p.conn
	pc.mu.Lock()
	defer pc.mu.Unlock()

	if err := pc.ensureReadyLocked(ctx); err != nil {
		p.resetBatchLocked()
		return nil, err
	}

	var syncFrame = [5]byte{'S', 0, 0, 0, 4}
	_, _ = p.bw.Write(syncFrame[:])
	if err := p.bw.Flush(); err != nil {
		p.resetBatchLocked()
		return nil, err
	}

	wireBytes := p.sendBuf.Bytes()
	ops := make([]queuedPipelineOp, len(p.ops))
	copy(ops, p.ops)
	anyMutating := false
	for i := range ops {
		if ops[i].mutating {
			anyMutating = true
			break
		}
	}

	results := make([]PipelineResult, len(ops))
	p.lastAborted = false

	pc.bytesSent = false
	watch := pc.startWatch(ctx, true)

	writeErr := p.writePipelineBatchLocked(pc, wireBytes)
	p.resetBatchLocked()
	if writeErr != nil {
		watch.stop()
		if !pc.bytesSent && !pc.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, attachPGCtxOutcome(ctx, anyMutating, writeErr)
	}

	curOp := 0
	k := len(ops)
	bindDone := false
	var portalCols []pgColDesc
	pipelineAborted := false
	var fatalServerErr error

	for {
		typ, body, err := pc.readMsg()
		if err != nil {
			drainedErr := pc.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return results, attachPGCtxOutcome(ctx, anyMutating, drainedErr)
			}
			return results, attachPGCtxOutcome(ctx, anyMutating, err)
		}

		switch typ {
		case 'N', 'S':
			// NoticeResponse or ParameterStatus — asynchronous and non-state-advancing.
			continue

		case '3': // CloseComplete
			continue

		case '1': // ParseComplete
			continue

		case 't': // ParameterDescription (from Describe Statement 'S')
			if !pipelineAborted && curOp < k && !bindDone {
				ops[curOp].prepParamOIDs = parsePGParameterDescription(body)
			}

		case '2': // BindComplete
			if !pipelineAborted && curOp < k {
				bindDone = true
				if ops[curOp].prepMeta != nil && pc.stmtCache != nil && pc.stmtCache.capacity > 0 {
					pc.stmtCache.put(&pgCachedStmt{
						query:     ops[curOp].prepMeta.query,
						name:      ops[curOp].prepMeta.name,
						paramOIDs: ops[curOp].prepParamOIDs,
						cols:      ops[curOp].prepCols,
					})
					ops[curOp].prepMeta = nil
				}
			}

		case 'T': // RowDescription
			if pipelineAborted || curOp >= k {
				continue
			}
			parsedCols := parsePGRowDescription(body)
			if !bindDone && ops[curOp].sentStmtDesc {
				ops[curOp].prepCols = parsedCols
			} else {
				portalCols = parsedCols
				colNames := make([]string, len(parsedCols))
				for i, c := range parsedCols {
					colNames[i] = c.name
				}
				results[curOp].Columns = colNames
				if ops[curOp].kind == PipelineOpQuery && results[curOp].Rows == nil {
					results[curOp].Rows = [][]any{}
				}
			}

		case 'n': // NoData
			if pipelineAborted || curOp >= k {
				continue
			}
			if !bindDone && ops[curOp].sentStmtDesc {
				ops[curOp].prepCols = nil
			} else {
				portalCols = nil
			}

		case 'D': // DataRow
			if pipelineAborted || curOp >= k {
				continue
			}
			if ops[curOp].kind == PipelineOpQuery {
				row, decErr := decodePipelineDataRow(body, portalCols, pc.cfg.Loc)
				if decErr != nil {
					pc.poisoned.Store(true)
					watch.stop()
					return results, decErr
				}
				results[curOp].Rows = append(results[curOp].Rows, row)
			}

		case 'C': // CommandComplete
			if !pipelineAborted && curOp < k {
				tag := extractCString(body)
				results[curOp].CommandTag = tag
				results[curOp].RowsAffected = parseTagRows(tag)
				curOp++
				bindDone = false
				portalCols = nil
			}

		case 'I': // EmptyQueryResponse
			if !pipelineAborted && curOp < k {
				results[curOp].RowsAffected = 0
				curOp++
				bindDone = false
				portalCols = nil
			}

		case 's': // PortalSuspended
			if !pipelineAborted && curOp < k {
				curOp++
				bindDone = false
				portalCols = nil
			}

		case 'E': // ErrorResponse
			srvErr := parsePGServerError(body, "")
			pc.maybePoisonOnServerError(srvErr)
			if pc.poisoned.Load() {
				fatalServerErr = srvErr
			}
			if !pipelineAborted {
				pipelineAborted = true
				p.lastAborted = true
				if curOp < k {
					if ops[curOp].sentBind && !ops[curOp].sentParse && shouldEvictCachedPlan(srvErr) && pc.stmtCache != nil {
						pc.stmtCache.remove(ops[curOp].query)
					}
					results[curOp].Err = srvErr
					for j := curOp + 1; j < k; j++ {
						results[j].Err = ErrPipelineAborted
					}
					curOp = k
				} else if fatalServerErr == nil {
					fatalServerErr = srvErr
				}
			}

		case 'Z': // ReadyForQuery — terminal resynchronization point!
			watch.stop()
			pc.updateTxStatusLocked(body)
			if fatalServerErr != nil {
				return results, attachPGCtxOutcome(ctx, anyMutating, fatalServerErr)
			}
			if !pipelineAborted && curOp < k {
				for j := curOp; j < k; j++ {
					results[j].Err = ErrPipelineAborted
				}
			}
			if watch.canceled.Load() && ctx.Err() != nil && pipelineAborted {
				return results, ctx.Err()
			}
			return results, nil
		}
	}
}

func (p *Pipeline) writePipelineBatchLocked(pc *pgConn, b []byte) error {
	for len(b) > 0 {
		n, err := pc.netConn.Write(b)
		if n > 0 {
			pc.bytesSent = true
			b = b[n:]
		}
		if err != nil {
			pc.poisoned.Store(true)
			return pc.wrapNetErr("failed writing PG pipeline batch", err)
		}
	}
	return nil
}

func decodePipelineDataRow(body []byte, cols []pgColDesc, loc *time.Location) ([]any, error) {
	if len(body) < 2 {
		return nil, newPGError("protocol", "08P01", false, "short DataRow in pipeline", io.ErrUnexpectedEOF)
	}
	count := int(binary.BigEndian.Uint16(body[0:2]))
	if count < 0 || count > (len(body)-2)/4 {
		return nil, newPGError("protocol", "08P01", false, "invalid column count in pipeline DataRow", io.ErrUnexpectedEOF)
	}
	row := make([]any, count)
	pos := 2
	for i := 0; i < count; i++ {
		if pos+4 > len(body) {
			return nil, newPGError("protocol", "08P01", false, "truncated column length in pipeline DataRow", io.ErrUnexpectedEOF)
		}
		valLen := int(int32(binary.BigEndian.Uint32(body[pos : pos+4])))
		pos += 4
		if valLen == -1 {
			row[i] = nil
			continue
		}
		if valLen < -1 || pos+valLen > len(body) {
			return nil, newPGError("protocol", "08P01", false, "invalid column payload length in pipeline DataRow", io.ErrUnexpectedEOF)
		}
		raw := body[pos : pos+valLen]
		pos += valLen

		var oid uint32
		var fmtCode uint16
		if i < len(cols) {
			oid = cols[i].oid
			fmtCode = cols[i].format
		}
		val, err := decodePGColValueWithFormat(raw, oid, fmtCode, loc)
		if err != nil {
			return nil, err
		}
		row[i] = val
	}
	return row, nil
}

// ============================================================================
// 2. PostgreSQL Logical Replication `pgoutput` v1/v2 Binary Stream Codec
// ============================================================================

const (
	// DefaultMaxPGOutputRelations bounds the stateful RelationID -> PGOutputRelation LRU map
	// inside PGOutputStreamDecoder so dynamic/temp tables never grow memory unboundedly.
	DefaultMaxPGOutputRelations = 4096
	MaxPGOutputRelationsCap     = 65536

	// TupleData column kind tags per PostgreSQL logical replication protocol (proto.c).
	PGOutputTupleNull           byte = 'n' // NULL value
	PGOutputTupleUnchangedToast byte = 'u' // Unchanged TOASTed attribute
	PGOutputTupleText           byte = 't' // UTF-8 text formatted attribute
	PGOutputTupleBinary         byte = 'b' // Native network-byte-order binary attribute (PG 14+)

	// PGOutputColumnFlagKey marks a column that belongs to the relation's replica identity key.
	PGOutputColumnFlagKey uint8 = 0x01

	// PGOutputTruncate flags.
	PGOutputTruncateCascade         uint8 = 0x01
	PGOutputTruncateRestartIdentity uint8 = 0x02

	maxPGOutputFrameBytes = 128 * 1024 * 1024
)

// ErrUnknownPGOutputRelation is returned by PGOutputStreamDecoder when an Insert/Update/Delete
// references a RelationID for which no preceding 'R' (Relation) schema definition exists.
var ErrUnknownPGOutputRelation = errors.New("postgres: unknown pgoutput RelationID in stream")

// FormatLSN formats a 64-bit PostgreSQL WAL LSN in canonical "X/Y" uppercase hexadecimal notation
// (for example, 0x16B3748 -> "0/16B3748").
func FormatLSN(lsn uint64) string {
	var buf [17]byte
	b := strconv.AppendUint(buf[:0], uint64(uint32(lsn>>32)), 16)
	b = append(b, '/')
	b = strconv.AppendUint(b, uint64(uint32(lsn)), 16)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'f' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

// ParseLSN parses a canonical PostgreSQL "X/Y" hexadecimal WAL LSN string into a uint64.
func ParseLSN(s string) (uint64, error) {
	slash := strings.IndexByte(s, '/')
	if slash <= 0 || slash >= len(s)-1 {
		return 0, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid PostgreSQL LSN %q", s), nil)
	}
	hiPart := s[:slash]
	loPart := s[slash+1:]
	if len(hiPart) > 8 || len(loPart) > 8 || !isAllHexASCII(hiPart) || !isAllHexASCII(loPart) {
		return 0, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid PostgreSQL LSN hex components in %q", s), nil)
	}
	hi, err := strconv.ParseUint(hiPart, 16, 32)
	if err != nil {
		return 0, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid LSN upper word in %q", s), err)
	}
	lo, err := strconv.ParseUint(loPart, 16, 32)
	if err != nil {
		return 0, newPGError("protocol", "22P02", false, fmt.Sprintf("invalid LSN lower word in %q", s), err)
	}
	return (hi << 32) | lo, nil
}

func isAllHexASCII(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// pgEpochMicrosToTime converts PostgreSQL microseconds since 2000-01-01T00:00:00Z into UTC time.Time.
func pgEpochMicrosToTime(micros int64) time.Time {
	sec := micros / 1_000_000
	remMicros := micros % 1_000_000
	return time.Unix(pgEpochUnix+sec, remMicros*1000).UTC()
}

// timeToPGEpochMicros converts t into microseconds since PostgreSQL epoch 2000-01-01T00:00:00Z.
func timeToPGEpochMicros(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	u := t.UTC()
	return (u.Unix()-pgEpochUnix)*1_000_000 + int64(u.Nanosecond()/1000)
}

// XLogDataFrame represents a PostgreSQL streaming replication 'w' CopyData wrapper frame:
// ['w' (1B)][WALStart uint64][WALEnd uint64][ServerTime int64 micros since 2000-01-01Z][Payload].
type XLogDataFrame struct {
	WALStart   uint64
	WALEnd     uint64
	ServerTime time.Time
	Payload    []byte
}

// EncodeXLogDataFrame serializes f into a streaming replication 'w' CopyData payload.
func EncodeXLogDataFrame(f XLogDataFrame) ([]byte, error) {
	if len(f.Payload) > maxPGOutputFrameBytes {
		return nil, newPGError("protocol", "08P01", false, "XLogDataFrame payload exceeds maximum frame size", nil)
	}
	out := make([]byte, 25+len(f.Payload))
	out[0] = 'w'
	binary.BigEndian.PutUint64(out[1:9], f.WALStart)
	binary.BigEndian.PutUint64(out[9:17], f.WALEnd)
	binary.BigEndian.PutUint64(out[17:25], uint64(timeToPGEpochMicros(f.ServerTime)))
	copy(out[25:], f.Payload)
	return out, nil
}

// DecodeXLogDataFrame parses a streaming replication 'w' CopyData payload.
func DecodeXLogDataFrame(raw []byte) (XLogDataFrame, error) {
	if len(raw) < 25 {
		return XLogDataFrame{}, newPGError("protocol", "08P01", false, fmt.Sprintf("short XLogDataFrame (%d bytes, need >= 25)", len(raw)), io.ErrUnexpectedEOF)
	}
	if raw[0] != 'w' {
		return XLogDataFrame{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid XLogDataFrame tag %q (expected 'w')", raw[0]), nil)
	}
	payload := make([]byte, len(raw)-25)
	copy(payload, raw[25:])
	return XLogDataFrame{
		WALStart:   binary.BigEndian.Uint64(raw[1:9]),
		WALEnd:     binary.BigEndian.Uint64(raw[9:17]),
		ServerTime: pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[17:25]))),
		Payload:    payload,
	}, nil
}

// StandbyStatusUpdate represents a PostgreSQL client-to-server 'r' CopyData replication progress ack:
// ['r' (1B)][WriteLSN uint64][FlushLSN uint64][ApplyLSN uint64][ClientTime int64 micros][ReplyRequested byte].
type StandbyStatusUpdate struct {
	WriteLSN       uint64
	FlushLSN       uint64
	ApplyLSN       uint64
	ClientTime     time.Time
	ReplyRequested bool
}

// EncodeStandbyStatusUpdate serializes u into a 34-byte 'r' CopyData payload.
func EncodeStandbyStatusUpdate(u StandbyStatusUpdate) ([]byte, error) {
	var out [34]byte
	out[0] = 'r'
	binary.BigEndian.PutUint64(out[1:9], u.WriteLSN)
	binary.BigEndian.PutUint64(out[9:17], u.FlushLSN)
	binary.BigEndian.PutUint64(out[17:25], u.ApplyLSN)
	binary.BigEndian.PutUint64(out[25:33], uint64(timeToPGEpochMicros(u.ClientTime)))
	if u.ReplyRequested {
		out[33] = 1
	}
	return out[:], nil
}

// DecodeStandbyStatusUpdate parses a 34-byte 'r' CopyData replication progress payload.
func DecodeStandbyStatusUpdate(raw []byte) (StandbyStatusUpdate, error) {
	if len(raw) != 34 {
		return StandbyStatusUpdate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid StandbyStatusUpdate length %d (expected 34)", len(raw)), io.ErrUnexpectedEOF)
	}
	if raw[0] != 'r' {
		return StandbyStatusUpdate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid StandbyStatusUpdate tag %q (expected 'r')", raw[0]), nil)
	}
	if raw[33] > 1 {
		return StandbyStatusUpdate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid StandbyStatusUpdate ReplyRequested flag %d", raw[33]), nil)
	}
	return StandbyStatusUpdate{
		WriteLSN:       binary.BigEndian.Uint64(raw[1:9]),
		FlushLSN:       binary.BigEndian.Uint64(raw[9:17]),
		ApplyLSN:       binary.BigEndian.Uint64(raw[17:25]),
		ClientTime:     pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[25:33]))),
		ReplyRequested: raw[33] == 1,
	}, nil
}

// PrimaryKeepaliveMessage represents a PostgreSQL 'k' CopyData heartbeat from walsender.
type PrimaryKeepaliveMessage struct {
	WALEnd         uint64
	ServerTime     time.Time
	ReplyRequested bool
}

// EncodePrimaryKeepalive serializes m into an 18-byte 'k' CopyData heartbeat payload.
func EncodePrimaryKeepalive(m PrimaryKeepaliveMessage) ([]byte, error) {
	var out [18]byte
	out[0] = 'k'
	binary.BigEndian.PutUint64(out[1:9], m.WALEnd)
	binary.BigEndian.PutUint64(out[9:17], uint64(timeToPGEpochMicros(m.ServerTime)))
	if m.ReplyRequested {
		out[17] = 1
	}
	return out[:], nil
}

// DecodePrimaryKeepalive parses an 18-byte 'k' CopyData heartbeat payload.
func DecodePrimaryKeepalive(raw []byte) (PrimaryKeepaliveMessage, error) {
	if len(raw) != 18 {
		return PrimaryKeepaliveMessage{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PrimaryKeepaliveMessage length %d (expected 18)", len(raw)), io.ErrUnexpectedEOF)
	}
	if raw[0] != 'k' {
		return PrimaryKeepaliveMessage{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PrimaryKeepaliveMessage tag %q (expected 'k')", raw[0]), nil)
	}
	if raw[17] > 1 {
		return PrimaryKeepaliveMessage{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PrimaryKeepaliveMessage ReplyRequested flag %d", raw[17]), nil)
	}
	return PrimaryKeepaliveMessage{
		WALEnd:         binary.BigEndian.Uint64(raw[1:9]),
		ServerTime:     pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[9:17]))),
		ReplyRequested: raw[17] == 1,
	}, nil
}

// PGOutputColumn describes one column in a PGOutputRelation ('R') schema message.
type PGOutputColumn struct {
	Flags        uint8
	Name         string
	DataTypeOID  uint32
	TypeModifier int32
}

// IsKey reports whether PGOutputColumnFlagKey (bit 0) is set on c.
func (c PGOutputColumn) IsKey() bool {
	return c.Flags&PGOutputColumnFlagKey != 0
}

// PGOutputRelation represents a 'R' logical replication relation descriptor message.
// When StreamXid != 0, the message uses pgoutput v2 in-progress streamed transaction framing.
type PGOutputRelation struct {
	StreamXid       uint32
	RelationID      uint32
	Namespace       string
	Name            string
	ReplicaIdentity byte
	Columns         []PGOutputColumn
}

// PGOutputBegin represents a 'B' logical replication transaction begin message.
type PGOutputBegin struct {
	FinalLSN   uint64
	CommitTime time.Time
	Xid        uint32
}

// PGOutputCommit represents a 'C' logical replication transaction commit message.
type PGOutputCommit struct {
	Flags             uint8
	CommitLSN         uint64
	TransactionEndLSN uint64
	CommitTime        time.Time
}

// TupleColumn represents one column value inside a pgoutput TupleData block.
type TupleColumn struct {
	Kind byte   // 'n' (NULL), 'u' (unchanged TOASTed), 't' (text), 'b' (binary)
	Data []byte // populated only for 't' and 'b'
}

// TupleData represents a sequence of encoded column values in 'I', 'U', and 'D' messages.
type TupleData struct {
	Columns []TupleColumn
}

// PGOutputInsert represents an 'I' logical replication INSERT message.
type PGOutputInsert struct {
	StreamXid  uint32
	RelationID uint32
	NewTuple   TupleData
}

// PGOutputUpdate represents a 'U' logical replication UPDATE message with optional
// old key ('K') or old full ('O') TupleData followed by mandatory new ('N') TupleData.
type PGOutputUpdate struct {
	StreamXid    uint32
	RelationID   uint32
	OldTupleType byte // 0 (none), 'K' (key), or 'O' (old full tuple)
	OldTuple     *TupleData
	NewTuple     TupleData
}

// PGOutputDelete represents a 'D' logical replication DELETE message.
type PGOutputDelete struct {
	StreamXid    uint32
	RelationID   uint32
	OldTupleType byte // 'K' (key) or 'O' (old full tuple)
	OldTuple     TupleData
}

// PGOutputTruncate represents a 'T' logical replication TRUNCATE message.
type PGOutputTruncate struct {
	StreamXid   uint32
	OptionFlags uint8
	RelationIDs []uint32
}

// PGOutputStreamStart represents a pgoutput v2 'S' stream-start message for in-progress transactions.
type PGOutputStreamStart struct {
	Xid          uint32
	FirstSegment bool
}

// PGOutputStreamStop represents a pgoutput v2 'E' stream-stop message.
type PGOutputStreamStop struct{}

// PGOutputStreamCommit represents a pgoutput v2 'c' streamed-transaction commit message.
type PGOutputStreamCommit struct {
	Xid               uint32
	Flags             uint8
	CommitLSN         uint64
	TransactionEndLSN uint64
	CommitTime        time.Time
}

// PGOutputStreamAbort represents a pgoutput v2 'A' streamed-transaction abort message.
type PGOutputStreamAbort struct {
	Xid    uint32
	SubXid uint32
}

func writePGOutputCString(b *bytes.Buffer, s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return newPGError("protocol", "22021", false, "pgoutput identifier/string must not contain NUL byte", nil)
	}
	b.WriteString(s)
	b.WriteByte(0)
	return nil
}

func readPGOutputCString(raw []byte, pos int) (string, int, error) {
	if pos > len(raw) {
		return "", pos, newPGError("protocol", "08P01", false, "truncated pgoutput CString", io.ErrUnexpectedEOF)
	}
	idx := bytes.IndexByte(raw[pos:], 0)
	if idx < 0 {
		return "", pos, newPGError("protocol", "08P01", false, "unterminated CString in pgoutput message", io.ErrUnexpectedEOF)
	}
	return string(raw[pos : pos+idx]), pos + idx + 1, nil
}

func appendTupleData(dst *bytes.Buffer, td TupleData) error {
	if len(td.Columns) > 65535 {
		return newPGError("protocol", "08P01", false, "TupleData exceeds uint16 column limit", nil)
	}
	var u16 [2]byte
	var i32 [4]byte
	binary.BigEndian.PutUint16(u16[:], uint16(len(td.Columns)))
	dst.Write(u16[:])
	for i, c := range td.Columns {
		switch c.Kind {
		case PGOutputTupleNull, PGOutputTupleUnchangedToast:
			if len(c.Data) != 0 {
				return newPGError("protocol", "08P01", false, fmt.Sprintf("TupleData column %d kind %q must not carry payload bytes", i, c.Kind), nil)
			}
			dst.WriteByte(c.Kind)
		case PGOutputTupleText, PGOutputTupleBinary:
			if len(c.Data) > maxPGOutputFrameBytes {
				return newPGError("protocol", "08P01", false, fmt.Sprintf("TupleData column %d exceeds maximum size", i), nil)
			}
			dst.WriteByte(c.Kind)
			binary.BigEndian.PutUint32(i32[:], uint32(len(c.Data)))
			dst.Write(i32[:])
			dst.Write(c.Data)
		default:
			return newPGError("protocol", "08P01", false, fmt.Sprintf("invalid TupleData column kind %q at index %d", c.Kind, i), nil)
		}
	}
	return nil
}

func parseTupleData(raw []byte, pos int) (TupleData, int, error) {
	if pos+2 > len(raw) {
		return TupleData{}, pos, newPGError("protocol", "08P01", false, "truncated pgoutput TupleData header", io.ErrUnexpectedEOF)
	}
	nCols := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
	pos += 2
	// Every column requires at least 1 byte (its kind tag).
	if nCols > len(raw)-pos {
		return TupleData{}, pos, newPGError("protocol", "08P01", false, fmt.Sprintf("truncated pgoutput TupleData: %d columns exceeds remaining %d bytes", nCols, len(raw)-pos), io.ErrUnexpectedEOF)
	}
	cols := make([]TupleColumn, nCols)
	for i := 0; i < nCols; i++ {
		if pos >= len(raw) {
			return TupleData{}, pos, newPGError("protocol", "08P01", false, "unexpected EOF reading TupleData column kind", io.ErrUnexpectedEOF)
		}
		kind := raw[pos]
		pos++
		switch kind {
		case PGOutputTupleNull, PGOutputTupleUnchangedToast:
			cols[i] = TupleColumn{Kind: kind}
		case PGOutputTupleText, PGOutputTupleBinary:
			if pos+4 > len(raw) {
				return TupleData{}, pos, newPGError("protocol", "08P01", false, "truncated TupleData column length", io.ErrUnexpectedEOF)
			}
			cLen := int(int32(binary.BigEndian.Uint32(raw[pos : pos+4])))
			pos += 4
			if cLen < 0 || cLen > len(raw)-pos {
				return TupleData{}, pos, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid TupleData column length %d", cLen), io.ErrUnexpectedEOF)
			}
			cp := make([]byte, cLen)
			copy(cp, raw[pos:pos+cLen])
			pos += cLen
			cols[i] = TupleColumn{Kind: kind, Data: cp}
		default:
			return TupleData{}, pos, newPGError("protocol", "08P01", false, fmt.Sprintf("unknown TupleData column kind %q (0x%02x)", kind, kind), nil)
		}
	}
	return TupleData{Columns: cols}, pos, nil
}

// EncodePGOutputBegin encodes a 'B' Begin message (21 bytes).
func EncodePGOutputBegin(m PGOutputBegin) ([]byte, error) {
	var out [21]byte
	out[0] = 'B'
	binary.BigEndian.PutUint64(out[1:9], m.FinalLSN)
	binary.BigEndian.PutUint64(out[9:17], uint64(timeToPGEpochMicros(m.CommitTime)))
	binary.BigEndian.PutUint32(out[17:21], m.Xid)
	return out[:], nil
}

// DecodePGOutputBegin decodes a 21-byte 'B' Begin message.
func DecodePGOutputBegin(raw []byte) (PGOutputBegin, error) {
	if len(raw) != 21 || raw[0] != 'B' {
		return PGOutputBegin{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputBegin frame (len=%d)", len(raw)), io.ErrUnexpectedEOF)
	}
	return PGOutputBegin{
		FinalLSN:   binary.BigEndian.Uint64(raw[1:9]),
		CommitTime: pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[9:17]))),
		Xid:        binary.BigEndian.Uint32(raw[17:21]),
	}, nil
}

// EncodePGOutputCommit encodes a 'C' Commit message (26 bytes).
func EncodePGOutputCommit(m PGOutputCommit) ([]byte, error) {
	var out [26]byte
	out[0] = 'C'
	out[1] = m.Flags
	binary.BigEndian.PutUint64(out[2:10], m.CommitLSN)
	binary.BigEndian.PutUint64(out[10:18], m.TransactionEndLSN)
	binary.BigEndian.PutUint64(out[18:26], uint64(timeToPGEpochMicros(m.CommitTime)))
	return out[:], nil
}

// DecodePGOutputCommit decodes a 26-byte 'C' Commit message.
func DecodePGOutputCommit(raw []byte) (PGOutputCommit, error) {
	if len(raw) != 26 || raw[0] != 'C' {
		return PGOutputCommit{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputCommit frame (len=%d)", len(raw)), io.ErrUnexpectedEOF)
	}
	return PGOutputCommit{
		Flags:             raw[1],
		CommitLSN:         binary.BigEndian.Uint64(raw[2:10]),
		TransactionEndLSN: binary.BigEndian.Uint64(raw[10:18]),
		CommitTime:        pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[18:26]))),
	}, nil
}

// EncodePGOutputRelation encodes a 'R' Relation message (v1, or v2 in-stream when m.StreamXid != 0).
func EncodePGOutputRelation(m PGOutputRelation) ([]byte, error) {
	if len(m.Columns) > 65535 {
		return nil, newPGError("protocol", "08P01", false, "PGOutputRelation exceeds uint16 column limit", nil)
	}
	ri := m.ReplicaIdentity
	if ri == 0 {
		ri = 'd'
	}
	switch ri {
	case 'd', 'n', 'f', 'i':
	default:
		return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputRelation ReplicaIdentity %q", ri), nil)
	}

	var b bytes.Buffer
	b.Grow(16 + len(m.Namespace) + len(m.Name) + len(m.Columns)*16)
	b.WriteByte('R')
	var u32 [4]byte
	if m.StreamXid != 0 {
		binary.BigEndian.PutUint32(u32[:], m.StreamXid)
		b.Write(u32[:])
	}
	binary.BigEndian.PutUint32(u32[:], m.RelationID)
	b.Write(u32[:])
	if err := writePGOutputCString(&b, m.Namespace); err != nil {
		return nil, err
	}
	if err := writePGOutputCString(&b, m.Name); err != nil {
		return nil, err
	}
	b.WriteByte(ri)
	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], uint16(len(m.Columns)))
	b.Write(u16[:])
	for _, col := range m.Columns {
		b.WriteByte(col.Flags)
		if err := writePGOutputCString(&b, col.Name); err != nil {
			return nil, err
		}
		var meta [8]byte
		binary.BigEndian.PutUint32(meta[0:4], col.DataTypeOID)
		binary.BigEndian.PutUint32(meta[4:8], uint32(col.TypeModifier))
		b.Write(meta[:])
	}
	return b.Bytes(), nil
}

// DecodePGOutputRelation decodes a 'R' Relation message (inStreamV2=false for standard v1/v2,
// or inStreamV2=true when inside a pgoutput v2 'S'..'E' streamed transaction block).
func DecodePGOutputRelation(raw []byte) (PGOutputRelation, error) {
	return decodePGOutputRelationMode(raw, false)
}

func decodePGOutputRelationMode(raw []byte, inStreamV2 bool) (PGOutputRelation, error) {
	minHdr := 1 + 4 + 1 + 1 + 1 + 2
	if inStreamV2 {
		minHdr += 4
	}
	if len(raw) < minHdr || raw[0] != 'R' {
		return PGOutputRelation{}, newPGError("protocol", "08P01", false, "short or invalid PGOutputRelation frame", io.ErrUnexpectedEOF)
	}
	pos := 1
	var streamXid uint32
	if inStreamV2 {
		streamXid = binary.BigEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}
	relID := binary.BigEndian.Uint32(raw[pos : pos+4])
	pos += 4

	ns, nextPos, err := readPGOutputCString(raw, pos)
	if err != nil {
		return PGOutputRelation{}, err
	}
	pos = nextPos

	name, nextPos, err := readPGOutputCString(raw, pos)
	if err != nil {
		return PGOutputRelation{}, err
	}
	pos = nextPos

	if pos+3 > len(raw) {
		return PGOutputRelation{}, newPGError("protocol", "08P01", false, "truncated PGOutputRelation header after name", io.ErrUnexpectedEOF)
	}
	ri := raw[pos]
	switch ri {
	case 'd', 'n', 'f', 'i':
	default:
		return PGOutputRelation{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputRelation ReplicaIdentity %q", ri), nil)
	}
	nCols := int(binary.BigEndian.Uint16(raw[pos+1 : pos+3]))
	pos += 3

	// Each column requires at minimum: 1B flags + 1B NUL name + 4B OID + 4B typmod = 10 bytes.
	if nCols > (len(raw)-pos)/10 {
		return PGOutputRelation{}, newPGError("protocol", "08P01", false, fmt.Sprintf("truncated PGOutputRelation columns (count=%d)", nCols), io.ErrUnexpectedEOF)
	}
	cols := make([]PGOutputColumn, nCols)
	for i := 0; i < nCols; i++ {
		if pos >= len(raw) {
			return PGOutputRelation{}, newPGError("protocol", "08P01", false, "truncated PGOutputRelation column flags", io.ErrUnexpectedEOF)
		}
		flags := raw[pos]
		pos++
		colName, nextColPos, colErr := readPGOutputCString(raw, pos)
		if colErr != nil {
			return PGOutputRelation{}, colErr
		}
		pos = nextColPos
		if pos+8 > len(raw) {
			return PGOutputRelation{}, newPGError("protocol", "08P01", false, "truncated PGOutputRelation column OID/typmod", io.ErrUnexpectedEOF)
		}
		oid := binary.BigEndian.Uint32(raw[pos : pos+4])
		typmod := int32(binary.BigEndian.Uint32(raw[pos+4 : pos+8]))
		pos += 8
		cols[i] = PGOutputColumn{
			Flags:        flags,
			Name:         colName,
			DataTypeOID:  oid,
			TypeModifier: typmod,
		}
	}
	if pos != len(raw) {
		return PGOutputRelation{}, newPGError("protocol", "08P01", false, fmt.Sprintf("trailing %d bytes in PGOutputRelation", len(raw)-pos), nil)
	}
	return PGOutputRelation{
		StreamXid:       streamXid,
		RelationID:      relID,
		Namespace:       ns,
		Name:            name,
		ReplicaIdentity: ri,
		Columns:         cols,
	}, nil
}

// EncodePGOutputInsert encodes an 'I' Insert message.
func EncodePGOutputInsert(m PGOutputInsert) ([]byte, error) {
	var b bytes.Buffer
	b.Grow(16 + len(m.NewTuple.Columns)*12)
	b.WriteByte('I')
	var u32 [4]byte
	if m.StreamXid != 0 {
		binary.BigEndian.PutUint32(u32[:], m.StreamXid)
		b.Write(u32[:])
	}
	binary.BigEndian.PutUint32(u32[:], m.RelationID)
	b.Write(u32[:])
	b.WriteByte('N')
	if err := appendTupleData(&b, m.NewTuple); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// DecodePGOutputInsert decodes an 'I' Insert message.
func DecodePGOutputInsert(raw []byte) (PGOutputInsert, error) {
	return decodePGOutputInsertMode(raw, false)
}

func decodePGOutputInsertMode(raw []byte, inStreamV2 bool) (PGOutputInsert, error) {
	minLen := 1 + 4 + 1 + 2
	if inStreamV2 {
		minLen += 4
	}
	if len(raw) < minLen || raw[0] != 'I' {
		return PGOutputInsert{}, newPGError("protocol", "08P01", false, "short or invalid PGOutputInsert frame", io.ErrUnexpectedEOF)
	}
	pos := 1
	var streamXid uint32
	if inStreamV2 {
		streamXid = binary.BigEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}
	relID := binary.BigEndian.Uint32(raw[pos : pos+4])
	pos += 4
	if raw[pos] != 'N' {
		return PGOutputInsert{}, newPGError("protocol", "08P01", false, fmt.Sprintf("expected 'N' tuple tag in PGOutputInsert, got %q", raw[pos]), nil)
	}
	pos++
	tup, nextPos, err := parseTupleData(raw, pos)
	if err != nil {
		return PGOutputInsert{}, err
	}
	if nextPos != len(raw) {
		return PGOutputInsert{}, newPGError("protocol", "08P01", false, fmt.Sprintf("trailing %d bytes in PGOutputInsert", len(raw)-nextPos), nil)
	}
	return PGOutputInsert{
		StreamXid:  streamXid,
		RelationID: relID,
		NewTuple:   tup,
	}, nil
}

// EncodePGOutputUpdate encodes a 'U' Update message (with optional 'K'/'O' OldTuple + 'N' NewTuple).
func EncodePGOutputUpdate(m PGOutputUpdate) ([]byte, error) {
	var b bytes.Buffer
	b.Grow(24 + len(m.NewTuple.Columns)*12)
	b.WriteByte('U')
	var u32 [4]byte
	if m.StreamXid != 0 {
		binary.BigEndian.PutUint32(u32[:], m.StreamXid)
		b.Write(u32[:])
	}
	binary.BigEndian.PutUint32(u32[:], m.RelationID)
	b.Write(u32[:])
	if m.OldTuple != nil || m.OldTupleType != 0 {
		if m.OldTuple == nil {
			return nil, newPGError("protocol", "08P01", false, "PGOutputUpdate OldTupleType set without OldTuple", nil)
		}
		tag := m.OldTupleType
		if tag == 0 {
			tag = 'K'
		}
		if tag != 'K' && tag != 'O' {
			return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputUpdate OldTupleType %q (expected 'K' or 'O')", tag), nil)
		}
		b.WriteByte(tag)
		if err := appendTupleData(&b, *m.OldTuple); err != nil {
			return nil, err
		}
	}
	b.WriteByte('N')
	if err := appendTupleData(&b, m.NewTuple); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// DecodePGOutputUpdate decodes a 'U' Update message.
func DecodePGOutputUpdate(raw []byte) (PGOutputUpdate, error) {
	return decodePGOutputUpdateMode(raw, false)
}

func decodePGOutputUpdateMode(raw []byte, inStreamV2 bool) (PGOutputUpdate, error) {
	minLen := 1 + 4 + 1 + 2
	if inStreamV2 {
		minLen += 4
	}
	if len(raw) < minLen || raw[0] != 'U' {
		return PGOutputUpdate{}, newPGError("protocol", "08P01", false, "short or invalid PGOutputUpdate frame", io.ErrUnexpectedEOF)
	}
	pos := 1
	var streamXid uint32
	if inStreamV2 {
		streamXid = binary.BigEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}
	relID := binary.BigEndian.Uint32(raw[pos : pos+4])
	pos += 4

	var oldTag byte
	var oldTuple *TupleData
	if raw[pos] == 'K' || raw[pos] == 'O' {
		oldTag = raw[pos]
		pos++
		parsedOld, nextPos, err := parseTupleData(raw, pos)
		if err != nil {
			return PGOutputUpdate{}, err
		}
		oldTuple = &parsedOld
		pos = nextPos
		if pos >= len(raw) {
			return PGOutputUpdate{}, newPGError("protocol", "08P01", false, "missing 'N' tuple after old tuple in PGOutputUpdate", io.ErrUnexpectedEOF)
		}
	}
	if raw[pos] != 'N' {
		return PGOutputUpdate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("expected 'N' tuple tag in PGOutputUpdate, got %q", raw[pos]), nil)
	}
	pos++
	newTuple, nextPos, err := parseTupleData(raw, pos)
	if err != nil {
		return PGOutputUpdate{}, err
	}
	if nextPos != len(raw) {
		return PGOutputUpdate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("trailing %d bytes in PGOutputUpdate", len(raw)-nextPos), nil)
	}
	return PGOutputUpdate{
		StreamXid:    streamXid,
		RelationID:   relID,
		OldTupleType: oldTag,
		OldTuple:     oldTuple,
		NewTuple:     newTuple,
	}, nil
}

// EncodePGOutputDelete encodes a 'D' Delete message ('K' key or 'O' old full tuple).
func EncodePGOutputDelete(m PGOutputDelete) ([]byte, error) {
	tag := m.OldTupleType
	if tag == 0 {
		tag = 'K'
	}
	if tag != 'K' && tag != 'O' {
		return nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputDelete OldTupleType %q (expected 'K' or 'O')", tag), nil)
	}
	var b bytes.Buffer
	b.Grow(16 + len(m.OldTuple.Columns)*12)
	b.WriteByte('D')
	var u32 [4]byte
	if m.StreamXid != 0 {
		binary.BigEndian.PutUint32(u32[:], m.StreamXid)
		b.Write(u32[:])
	}
	binary.BigEndian.PutUint32(u32[:], m.RelationID)
	b.Write(u32[:])
	b.WriteByte(tag)
	if err := appendTupleData(&b, m.OldTuple); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// DecodePGOutputDelete decodes a 'D' Delete message.
func DecodePGOutputDelete(raw []byte) (PGOutputDelete, error) {
	return decodePGOutputDeleteMode(raw, false)
}

func decodePGOutputDeleteMode(raw []byte, inStreamV2 bool) (PGOutputDelete, error) {
	minLen := 1 + 4 + 1 + 2
	if inStreamV2 {
		minLen += 4
	}
	if len(raw) < minLen || raw[0] != 'D' {
		return PGOutputDelete{}, newPGError("protocol", "08P01", false, "short or invalid PGOutputDelete frame", io.ErrUnexpectedEOF)
	}
	pos := 1
	var streamXid uint32
	if inStreamV2 {
		streamXid = binary.BigEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}
	relID := binary.BigEndian.Uint32(raw[pos : pos+4])
	pos += 4
	tag := raw[pos]
	if tag != 'K' && tag != 'O' {
		return PGOutputDelete{}, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid PGOutputDelete tuple tag %q (expected 'K' or 'O')", tag), nil)
	}
	pos++
	oldTup, nextPos, err := parseTupleData(raw, pos)
	if err != nil {
		return PGOutputDelete{}, err
	}
	if nextPos != len(raw) {
		return PGOutputDelete{}, newPGError("protocol", "08P01", false, fmt.Sprintf("trailing %d bytes in PGOutputDelete", len(raw)-nextPos), nil)
	}
	return PGOutputDelete{
		StreamXid:    streamXid,
		RelationID:   relID,
		OldTupleType: tag,
		OldTuple:     oldTup,
	}, nil
}

// EncodePGOutputTruncate encodes a 'T' Truncate message.
func EncodePGOutputTruncate(m PGOutputTruncate) ([]byte, error) {
	var b bytes.Buffer
	b.Grow(10 + len(m.RelationIDs)*4)
	b.WriteByte('T')
	var u32 [4]byte
	if m.StreamXid != 0 {
		binary.BigEndian.PutUint32(u32[:], m.StreamXid)
		b.Write(u32[:])
	}
	binary.BigEndian.PutUint32(u32[:], uint32(len(m.RelationIDs)))
	b.Write(u32[:])
	b.WriteByte(m.OptionFlags)
	for _, rid := range m.RelationIDs {
		binary.BigEndian.PutUint32(u32[:], rid)
		b.Write(u32[:])
	}
	return b.Bytes(), nil
}

// DecodePGOutputTruncate decodes a 'T' Truncate message.
func DecodePGOutputTruncate(raw []byte) (PGOutputTruncate, error) {
	return decodePGOutputTruncateMode(raw, false)
}

func decodePGOutputTruncateMode(raw []byte, inStreamV2 bool) (PGOutputTruncate, error) {
	minLen := 1 + 4 + 1
	if inStreamV2 {
		minLen += 4
	}
	if len(raw) < minLen || raw[0] != 'T' {
		return PGOutputTruncate{}, newPGError("protocol", "08P01", false, "short or invalid PGOutputTruncate frame", io.ErrUnexpectedEOF)
	}
	pos := 1
	var streamXid uint32
	if inStreamV2 {
		streamXid = binary.BigEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}
	nRels := binary.BigEndian.Uint32(raw[pos : pos+4])
	flags := raw[pos+4]
	pos += 5

	rem := len(raw) - pos
	if rem%4 != 0 || uint64(nRels) != uint64(rem/4) {
		return PGOutputTruncate{}, newPGError("protocol", "08P01", false, fmt.Sprintf("PGOutputTruncate relation count %d does not match %d remaining bytes", nRels, rem), io.ErrUnexpectedEOF)
	}
	ids := make([]uint32, int(nRels))
	for i := 0; i < int(nRels); i++ {
		ids[i] = binary.BigEndian.Uint32(raw[pos+i*4 : pos+(i+1)*4])
	}
	return PGOutputTruncate{
		StreamXid:   streamXid,
		OptionFlags: flags,
		RelationIDs: ids,
	}, nil
}

// EncodePGOutputStreamStart encodes a pgoutput v2 'S' stream-start message (6 bytes).
func EncodePGOutputStreamStart(m PGOutputStreamStart) ([]byte, error) {
	var out [6]byte
	out[0] = 'S'
	binary.BigEndian.PutUint32(out[1:5], m.Xid)
	if m.FirstSegment {
		out[5] = 1
	}
	return out[:], nil
}

// DecodePGOutputStreamStart decodes a pgoutput v2 'S' stream-start message.
func DecodePGOutputStreamStart(raw []byte) (PGOutputStreamStart, error) {
	if len(raw) != 6 || raw[0] != 'S' || raw[5] > 1 {
		return PGOutputStreamStart{}, newPGError("protocol", "08P01", false, "invalid PGOutputStreamStart frame", io.ErrUnexpectedEOF)
	}
	return PGOutputStreamStart{
		Xid:          binary.BigEndian.Uint32(raw[1:5]),
		FirstSegment: raw[5] == 1,
	}, nil
}

// EncodePGOutputStreamStop encodes a pgoutput v2 'E' stream-stop message (1 byte).
func EncodePGOutputStreamStop() []byte {
	return []byte{'E'}
}

// DecodePGOutputStreamStop decodes a pgoutput v2 'E' stream-stop message.
func DecodePGOutputStreamStop(raw []byte) (PGOutputStreamStop, error) {
	if len(raw) != 1 || raw[0] != 'E' {
		return PGOutputStreamStop{}, newPGError("protocol", "08P01", false, "invalid PGOutputStreamStop frame", io.ErrUnexpectedEOF)
	}
	return PGOutputStreamStop{}, nil
}

// EncodePGOutputStreamCommit encodes a pgoutput v2 'c' streamed-transaction commit message (30 bytes).
func EncodePGOutputStreamCommit(m PGOutputStreamCommit) ([]byte, error) {
	var out [30]byte
	out[0] = 'c'
	binary.BigEndian.PutUint32(out[1:5], m.Xid)
	out[5] = m.Flags
	binary.BigEndian.PutUint64(out[6:14], m.CommitLSN)
	binary.BigEndian.PutUint64(out[14:22], m.TransactionEndLSN)
	binary.BigEndian.PutUint64(out[22:30], uint64(timeToPGEpochMicros(m.CommitTime)))
	return out[:], nil
}

// DecodePGOutputStreamCommit decodes a pgoutput v2 'c' streamed-transaction commit message.
func DecodePGOutputStreamCommit(raw []byte) (PGOutputStreamCommit, error) {
	if len(raw) != 30 || raw[0] != 'c' {
		return PGOutputStreamCommit{}, newPGError("protocol", "08P01", false, "invalid PGOutputStreamCommit frame", io.ErrUnexpectedEOF)
	}
	return PGOutputStreamCommit{
		Xid:               binary.BigEndian.Uint32(raw[1:5]),
		Flags:             raw[5],
		CommitLSN:         binary.BigEndian.Uint64(raw[6:14]),
		TransactionEndLSN: binary.BigEndian.Uint64(raw[14:22]),
		CommitTime:        pgEpochMicrosToTime(int64(binary.BigEndian.Uint64(raw[22:30]))),
	}, nil
}

// EncodePGOutputStreamAbort encodes a pgoutput v2 'A' streamed-transaction abort message (9 bytes).
func EncodePGOutputStreamAbort(m PGOutputStreamAbort) ([]byte, error) {
	var out [9]byte
	out[0] = 'A'
	binary.BigEndian.PutUint32(out[1:5], m.Xid)
	binary.BigEndian.PutUint32(out[5:9], m.SubXid)
	return out[:], nil
}

// DecodePGOutputStreamAbort decodes a pgoutput v2 'A' streamed-transaction abort message (9 bytes; or 29 bytes in v4).
func DecodePGOutputStreamAbort(raw []byte) (PGOutputStreamAbort, error) {
	if (len(raw) != 9 && len(raw) != 29) || raw[0] != 'A' {
		return PGOutputStreamAbort{}, newPGError("protocol", "08P01", false, "invalid PGOutputStreamAbort frame", io.ErrUnexpectedEOF)
	}
	return PGOutputStreamAbort{
		Xid:    binary.BigEndian.Uint32(raw[1:5]),
		SubXid: binary.BigEndian.Uint32(raw[5:9]),
	}, nil
}

// DecodedColumnValue holds a schema-resolved, typed column value in a DecodedChangeEvent.
type DecodedColumnValue struct {
	Name           string
	DataTypeOID    uint32
	TypeModifier   int32
	IsKey          bool
	Kind           byte
	Null           bool
	UnchangedToast bool
	Value          any
}

// DecodedChangeEvent represents a stateful, schema-hydrated logical replication event emitted
// by PGOutputStreamDecoder.
type DecodedChangeEvent struct {
	Type         byte // 'B', 'C', 'R', 'I', 'U', 'D', 'T', 'S', 'E', 'c', 'A'
	WALStart     uint64
	WALEnd       uint64
	ServerTime   time.Time
	Xid          uint32
	RelationID   uint32
	Namespace    string
	RelationName string

	Columns    []DecodedColumnValue
	OldColumns []DecodedColumnValue
	Values     map[string]any
	OldValues  map[string]any

	Begin        *PGOutputBegin
	Commit       *PGOutputCommit
	Relation     *PGOutputRelation
	Insert       *PGOutputInsert
	Update       *PGOutputUpdate
	Delete       *PGOutputDelete
	Truncate     *PGOutputTruncate
	StreamStart  *PGOutputStreamStart
	StreamStop   *PGOutputStreamStop
	StreamCommit *PGOutputStreamCommit
	StreamAbort  *PGOutputStreamAbort
}

type pgOutputRelEntry struct {
	rel PGOutputRelation
}

// PGOutputDecoderConfig configures a stateful PGOutputStreamDecoder.
type PGOutputDecoderConfig struct {
	// MaxRelations bounds the number of RelationID schemas cached in the LRU map (default 4096).
	MaxRelations int
	// Loc specifies the timezone location for decoding text TIMESTAMP without time zone (default UTC).
	Loc *time.Location
}

// PGOutputStreamDecoder decodes PostgreSQL logical replication pgoutput v1/v2 streams while
// maintaining a bounded LRU RelationID -> PGOutputRelation schema cache so row events carry
// column names and typed Go values.
type PGOutputStreamDecoder struct {
	mu            sync.Mutex
	maxRelations  int
	loc           *time.Location
	order         *list.List
	relations     map[uint32]*list.Element
	activeXid     uint32
	inStreamBlock bool
	streamXid     uint32
}

// NewPGOutputStreamDecoder constructs a stateful PGOutputStreamDecoder with bounded schema memory.
func NewPGOutputStreamDecoder(cfg PGOutputDecoderConfig) *PGOutputStreamDecoder {
	maxRel := cfg.MaxRelations
	if maxRel <= 0 {
		maxRel = DefaultMaxPGOutputRelations
	}
	if maxRel > MaxPGOutputRelationsCap {
		maxRel = MaxPGOutputRelationsCap
	}
	loc := cfg.Loc
	if loc == nil {
		loc = time.UTC
	}
	return &PGOutputStreamDecoder{
		maxRelations: maxRel,
		loc:          loc,
		order:        list.New(),
		relations:    make(map[uint32]*list.Element, min(maxRel, 64)),
	}
}

// CachedRelationCount returns the number of RelationIDs currently retained in the bounded schema cache.
func (d *PGOutputStreamDecoder) CachedRelationCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.order.Len()
}

// Relation looks up a cached PGOutputRelation by RelationID without mutating LRU order.
func (d *PGOutputStreamDecoder) Relation(relationID uint32) (PGOutputRelation, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	el, ok := d.relations[relationID]
	if !ok {
		return PGOutputRelation{}, false
	}
	return el.Value.(*pgOutputRelEntry).rel, true
}

func (d *PGOutputStreamDecoder) putRelationLocked(rel PGOutputRelation) {
	if el, ok := d.relations[rel.RelationID]; ok {
		el.Value.(*pgOutputRelEntry).rel = rel
		d.order.MoveToFront(el)
		return
	}
	if d.order.Len() >= d.maxRelations {
		if back := d.order.Back(); back != nil {
			victim := back.Value.(*pgOutputRelEntry)
			d.order.Remove(back)
			delete(d.relations, victim.rel.RelationID)
		}
	}
	el := d.order.PushFront(&pgOutputRelEntry{rel: rel})
	d.relations[rel.RelationID] = el
}

func (d *PGOutputStreamDecoder) getRelationLocked(relationID uint32) (PGOutputRelation, bool) {
	el, ok := d.relations[relationID]
	if !ok {
		return PGOutputRelation{}, false
	}
	d.order.MoveToFront(el)
	return el.Value.(*pgOutputRelEntry).rel, true
}

// DecodeXLogData unwraps a streaming replication 'w' XLogDataFrame CopyData message and decodes
// its embedded pgoutput v1/v2 payload into a schema-hydrated DecodedChangeEvent.
func (d *PGOutputStreamDecoder) DecodeXLogData(copyData []byte) (DecodedChangeEvent, error) {
	frame, err := DecodeXLogDataFrame(copyData)
	if err != nil {
		return DecodedChangeEvent{}, err
	}
	ev, err := d.DecodePayload(frame.Payload)
	if err != nil {
		return DecodedChangeEvent{}, err
	}
	ev.WALStart = frame.WALStart
	ev.WALEnd = frame.WALEnd
	ev.ServerTime = frame.ServerTime
	return ev, nil
}

// DecodePayload decodes a single raw pgoutput v1/v2 message payload into a DecodedChangeEvent.
func (d *PGOutputStreamDecoder) DecodePayload(payload []byte) (DecodedChangeEvent, error) {
	if len(payload) == 0 {
		return DecodedChangeEvent{}, newPGError("protocol", "08P01", false, "empty pgoutput message payload", io.ErrUnexpectedEOF)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	msgType := payload[0]
	switch msgType {
	case 'B':
		m, err := DecodePGOutputBegin(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		d.activeXid = m.Xid
		return DecodedChangeEvent{
			Type:  'B',
			Xid:   m.Xid,
			Begin: &m,
		}, nil

	case 'C':
		m, err := DecodePGOutputCommit(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		xid := d.activeXid
		d.activeXid = 0
		return DecodedChangeEvent{
			Type:   'C',
			Xid:    xid,
			Commit: &m,
		}, nil

	case 'S': // pgoutput v2 Stream Start
		m, err := DecodePGOutputStreamStart(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		d.inStreamBlock = true
		d.streamXid = m.Xid
		return DecodedChangeEvent{
			Type:        'S',
			Xid:         m.Xid,
			StreamStart: &m,
		}, nil

	case 'E': // pgoutput v2 Stream Stop
		m, err := DecodePGOutputStreamStop(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		xid := d.streamXid
		d.inStreamBlock = false
		d.streamXid = 0
		return DecodedChangeEvent{
			Type:       'E',
			Xid:        xid,
			StreamStop: &m,
		}, nil

	case 'c': // pgoutput v2 Stream Commit
		m, err := DecodePGOutputStreamCommit(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		d.inStreamBlock = false
		d.streamXid = 0
		return DecodedChangeEvent{
			Type:         'c',
			Xid:          m.Xid,
			StreamCommit: &m,
		}, nil

	case 'A': // pgoutput v2 Stream Abort
		m, err := DecodePGOutputStreamAbort(payload)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		return DecodedChangeEvent{
			Type:        'A',
			Xid:         m.Xid,
			StreamAbort: &m,
		}, nil

	case 'R':
		m, err := decodePGOutputRelationMode(payload, d.inStreamBlock)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		d.putRelationLocked(m)
		xid := d.currentXidLocked(m.StreamXid)
		return DecodedChangeEvent{
			Type:         'R',
			Xid:          xid,
			RelationID:   m.RelationID,
			Namespace:    m.Namespace,
			RelationName: m.Name,
			Relation:     &m,
		}, nil

	case 'I':
		m, err := decodePGOutputInsertMode(payload, d.inStreamBlock)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		rel, ok := d.getRelationLocked(m.RelationID)
		if !ok {
			return DecodedChangeEvent{}, fmt.Errorf("%w: RelationID=%d", ErrUnknownPGOutputRelation, m.RelationID)
		}
		cols, valMap, err := hydrateTupleColumns(rel, m.NewTuple, d.loc)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		return DecodedChangeEvent{
			Type:         'I',
			Xid:          d.currentXidLocked(m.StreamXid),
			RelationID:   m.RelationID,
			Namespace:    rel.Namespace,
			RelationName: rel.Name,
			Columns:      cols,
			Values:       valMap,
			Insert:       &m,
		}, nil

	case 'U':
		m, err := decodePGOutputUpdateMode(payload, d.inStreamBlock)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		rel, ok := d.getRelationLocked(m.RelationID)
		if !ok {
			return DecodedChangeEvent{}, fmt.Errorf("%w: RelationID=%d", ErrUnknownPGOutputRelation, m.RelationID)
		}
		newCols, newMap, err := hydrateTupleColumns(rel, m.NewTuple, d.loc)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		var oldCols []DecodedColumnValue
		var oldMap map[string]any
		if m.OldTuple != nil {
			oldCols, oldMap, err = hydrateTupleColumns(rel, *m.OldTuple, d.loc)
			if err != nil {
				return DecodedChangeEvent{}, err
			}
		}
		return DecodedChangeEvent{
			Type:         'U',
			Xid:          d.currentXidLocked(m.StreamXid),
			RelationID:   m.RelationID,
			Namespace:    rel.Namespace,
			RelationName: rel.Name,
			Columns:      newCols,
			OldColumns:   oldCols,
			Values:       newMap,
			OldValues:    oldMap,
			Update:       &m,
		}, nil

	case 'D':
		m, err := decodePGOutputDeleteMode(payload, d.inStreamBlock)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		rel, ok := d.getRelationLocked(m.RelationID)
		if !ok {
			return DecodedChangeEvent{}, fmt.Errorf("%w: RelationID=%d", ErrUnknownPGOutputRelation, m.RelationID)
		}
		oldCols, oldMap, err := hydrateTupleColumns(rel, m.OldTuple, d.loc)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		return DecodedChangeEvent{
			Type:         'D',
			Xid:          d.currentXidLocked(m.StreamXid),
			RelationID:   m.RelationID,
			Namespace:    rel.Namespace,
			RelationName: rel.Name,
			OldColumns:   oldCols,
			OldValues:    oldMap,
			Delete:       &m,
		}, nil

	case 'T':
		m, err := decodePGOutputTruncateMode(payload, d.inStreamBlock)
		if err != nil {
			return DecodedChangeEvent{}, err
		}
		var relID uint32
		var ns, rName string
		if len(m.RelationIDs) > 0 {
			relID = m.RelationIDs[0]
			if rel, ok := d.getRelationLocked(relID); ok {
				ns = rel.Namespace
				rName = rel.Name
			}
		}
		return DecodedChangeEvent{
			Type:         'T',
			Xid:          d.currentXidLocked(m.StreamXid),
			RelationID:   relID,
			Namespace:    ns,
			RelationName: rName,
			Truncate:     &m,
		}, nil

	default:
		return DecodedChangeEvent{}, newPGError("protocol", "08P01", false, fmt.Sprintf("unsupported pgoutput message type %q (0x%02x)", msgType, msgType), nil)
	}
}

func (d *PGOutputStreamDecoder) currentXidLocked(streamXid uint32) uint32 {
	if streamXid != 0 {
		return streamXid
	}
	if d.inStreamBlock && d.streamXid != 0 {
		return d.streamXid
	}
	return d.activeXid
}

func hydrateTupleColumns(rel PGOutputRelation, tup TupleData, loc *time.Location) ([]DecodedColumnValue, map[string]any, error) {
	if len(tup.Columns) != len(rel.Columns) {
		return nil, nil, newPGError("protocol", "08P01", false,
			fmt.Sprintf("pgoutput TupleData column count (%d) does not match Relation %q (%d columns)", len(tup.Columns), rel.Name, len(rel.Columns)), nil)
	}
	cols := make([]DecodedColumnValue, len(tup.Columns))
	valMap := make(map[string]any, len(tup.Columns))

	for i, tc := range tup.Columns {
		rc := rel.Columns[i]
		cv := DecodedColumnValue{
			Name:         rc.Name,
			DataTypeOID:  rc.DataTypeOID,
			TypeModifier: rc.TypeModifier,
			IsKey:        rc.IsKey(),
			Kind:         tc.Kind,
		}
		switch tc.Kind {
		case PGOutputTupleNull:
			cv.Null = true
			cv.Value = nil
			valMap[rc.Name] = nil
		case PGOutputTupleUnchangedToast:
			cv.UnchangedToast = true
			cv.Value = nil
		case PGOutputTupleText:
			decoded, err := decodePGOutputTypedValue(tc.Data, rc.DataTypeOID, 0, loc)
			if err != nil {
				return nil, nil, err
			}
			cv.Value = decoded
			valMap[rc.Name] = decoded
		case PGOutputTupleBinary:
			decoded, err := decodePGOutputTypedValue(tc.Data, rc.DataTypeOID, 1, loc)
			if err != nil {
				return nil, nil, err
			}
			cv.Value = decoded
			valMap[rc.Name] = decoded
		default:
			return nil, nil, newPGError("protocol", "08P01", false, fmt.Sprintf("invalid TupleData kind %q", tc.Kind), nil)
		}
		cols[i] = cv
	}
	return cols, valMap, nil
}

func decodePGOutputTypedValue(raw []byte, oid uint32, fmtCode uint16, loc *time.Location) (any, error) {
	val, err := decodePGColValueWithFormat(raw, oid, fmtCode, loc)
	if err != nil {
		return nil, err
	}
	if oid == OIDNumeric {
		if b, ok := val.([]byte); ok {
			return string(b), nil
		}
	}
	return val, nil
}
