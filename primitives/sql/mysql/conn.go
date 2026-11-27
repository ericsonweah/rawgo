package mysql

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MySQL Protocol v10 command bytes
const (
	comQuit            byte = 0x01
	comQuery           byte = 0x03
	comPing            byte = 0x0e
	comStmtPrepare     byte = 0x16
	comStmtExecute     byte = 0x17
	comStmtClose       byte = 0x19
	comStmtReset       byte = 0x1a
	comResetConnection byte = 0x1f
)

// Driver implements database/sql/driver.Driver and driver.DriverContext.
type Driver struct{}

// Open establishes a new connection using Config.ConnectTimeout.
func (d *Driver) Open(name string) (driver.Conn, error) {
	conn, err := d.OpenConnector(name)
	if err != nil {
		return nil, err
	}
	return conn.Connect(context.Background())
}

// OpenConnector parses name into a validated Connector without dialing a network connection.
func (d *Driver) OpenConnector(name string) (driver.Connector, error) {
	cfg, err := ParseDSN(name)
	if err != nil {
		return nil, err
	}
	return NewConnector(cfg)
}

// Connector implements database/sql/driver.Connector for zero-global-state sql.OpenDB(conn).
type Connector struct {
	cfg Config
}

// NewConnector validates cfg and returns a reusable *Connector for sql.OpenDB.
func NewConnector(cfg Config) (*Connector, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Connector{cfg: cfg}, nil
}

// OpenDB validates cfg and returns a standard *sql.DB bound to NewConnector(cfg)
// with zero global driver registration required.
func OpenDB(cfg Config) (*sql.DB, error) {
	c, err := NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}

// Driver returns the underlying *Driver.
func (c *Connector) Driver() driver.Driver { return &Driver{} }

// Connect dials a new TCP or Unix socket session and completes the bounded TLS + auth handshake.
func (c *Connector) Connect(ctx context.Context) (driver.Conn, error) {
	return dialConnection(ctx, c.cfg)
}

func dialConnection(ctx context.Context, cfg Config) (*mysqlConn, error) {
	dialCtx := ctx
	var cancel context.CancelFunc
	if cfg.ConnectTimeout > 0 {
		dialCtx, cancel = context.WithTimeout(ctx, cfg.ConnectTimeout)
		defer cancel()
	}

	var dialer net.Dialer
	rawConn, err := dialer.DialContext(dialCtx, cfg.Network, cfg.Addr)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, newDriverError("canceled", 0, "", false, "connection dial canceled", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, newDriverError("timeout", 0, "", false, "connection dial timed out", err)
		}
		return nil, newDriverError("connect", 0, "08001", false, "failed dialing MySQL/MariaDB endpoint", err)
	}

	mc := &mysqlConn{
		cfg:     cfg,
		netConn: rawConn,
	}
	mc.resetBufferedReader()

	// Bound the entire greeting + TLS + authentication exchange to dialCtx!
	stopWatch := mc.startContextWatch(dialCtx, false)
	err = mc.performHandshake(dialCtx)
	stopWatch()
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return mc, nil
}

type mysqlConn struct {
	mu                    sync.Mutex
	cfg                   Config
	netConn               net.Conn
	rd                    *bufio.Reader
	seq                   byte
	connectionID          uint32
	serverVersion         string
	isMariaDB             bool
	isTLS                 bool
	statusFlags           uint16
	inTx                  bool
	openStmts             int
	bytesSentForCurrentOp bool
	activeRows            *mysqlRows
	poisoned              atomic.Bool
	closed                atomic.Bool
}

var (
	_ driver.Conn               = (*mysqlConn)(nil)
	_ driver.ConnPrepareContext = (*mysqlConn)(nil)
	_ driver.ConnBeginTx        = (*mysqlConn)(nil)
	_ driver.ExecerContext      = (*mysqlConn)(nil)
	_ driver.QueryerContext     = (*mysqlConn)(nil)
	_ driver.Pinger             = (*mysqlConn)(nil)
	_ driver.Validator          = (*mysqlConn)(nil)
	_ driver.SessionResetter    = (*mysqlConn)(nil)
	_ driver.NamedValueChecker  = (*mysqlConn)(nil)
)

func (c *mysqlConn) markPoisoned() {
	c.poisoned.Store(true)
}

// IsValid implements driver.Validator so database/sql immediately discards any poisoned,
// mid-stream, or closed connection when returned to the pool.
func (c *mysqlConn) IsValid() bool {
	return !c.closed.Load() && !c.poisoned.Load()
}

// ResetSession implements driver.SessionResetter.
//   - If the connection is poisoned, closed, has unread rows that cannot be cleanly drained,
//     or is still inside an uncommitted server transaction, ResetSession marks it invalid
//     and returns driver.ErrBadConn (which is 100% safe BEFORE a new query starts!).
func (c *mysqlConn) ResetSession(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed.Load() || c.poisoned.Load() {
		return driver.ErrBadConn
	}
	if c.activeRows != nil {
		if err := c.activeRows.closeLocked(); err != nil || c.poisoned.Load() {
			c.markPoisoned()
			return driver.ErrBadConn
		}
	}
	if c.inTx || (c.statusFlags&serverStatusInTrans != 0) {
		c.markPoisoned()
		return driver.ErrBadConn
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Note: COM_RESET_CONNECTION (0x1f) destroys all server-side prepared statements on
	// this connection, so only issue it when zero driver.Stmt handles are currently open!
	if c.cfg.ResetSessionVarsOnCheckout && c.openStmts == 0 {
		c.seq = 0
		c.bytesSentForCurrentOp = false
		stopWatch := c.startContextWatch(ctx, false)
		defer stopWatch()
		if err := c.writePacket([]byte{comResetConnection}); err != nil {
			c.markPoisoned()
			return driver.ErrBadConn
		}
		pkt, err := c.readPacket()
		if err != nil || len(pkt) == 0 || pkt[0] != 0x00 {
			c.markPoisoned()
			return driver.ErrBadConn
		}
		if ok, okErr := parseOKPacket(pkt); okErr == nil {
			c.statusFlags = ok.statusFlags
		}
	}
	return nil
}

// CheckNamedValue implements driver.NamedValueChecker to allow unsigned uint64 values
// and evaluate custom driver.Valuer implementations cleanly before wire encoding.
func (c *mysqlConn) CheckNamedValue(nv *driver.NamedValue) error {
	if nv.Name != "" {
		return newDriverError("unsupported", 0, "0A000", false,
			fmt.Sprintf("named SQL parameter %q is not supported by MySQL wire protocol; use positional '?' parameters", nv.Name), nil)
	}
	if valuer, ok := nv.Value.(driver.Valuer); ok {
		rv := reflect.ValueOf(valuer)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			nv.Value = nil
			return nil
		}
		v, err := valuer.Value()
		if err != nil {
			return err
		}
		nv.Value = v
	}
	switch v := nv.Value.(type) {
	case nil, int64, uint64, float64, bool, []byte, string, time.Time:
		return nil
	case int:
		nv.Value = int64(v)
		return nil
	case int32:
		nv.Value = int64(v)
		return nil
	case int16:
		nv.Value = int64(v)
		return nil
	case int8:
		nv.Value = int64(v)
		return nil
	case uint:
		nv.Value = uint64(v)
		return nil
	case uint32:
		nv.Value = uint64(v)
		return nil
	case uint16:
		nv.Value = uint64(v)
		return nil
	case uint8:
		nv.Value = uint64(v)
		return nil
	case float32:
		nv.Value = float64(v)
		return nil
	default:
		return driver.ErrSkip
	}
}

// Ping implements driver.Pinger via COM_PING (0x0E).
// If COM_PING fails BEFORE a user statement is dispatched (and outside a transaction),
// returning driver.ErrBadConn lets database/sql transparently dial a fresh pooled connection.
func (c *mysqlConn) Ping(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.IsValid() {
		return driver.ErrBadConn
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, false)
	defer stopWatch()

	if err := c.writePacket([]byte{comPing}); err != nil {
		c.markPoisoned()
		if !c.inTx {
			return driver.ErrBadConn
		}
		return err
	}
	pkt, err := c.readPacket()
	if err != nil {
		c.markPoisoned()
		if ctx.Err() != nil {
			return newDriverError("canceled", 0, "", false, "ping canceled or timed out", ctx.Err())
		}
		if !c.inTx {
			return driver.ErrBadConn
		}
		return err
	}
	if len(pkt) > 0 && pkt[0] == 0x00 {
		if ok, okErr := parseOKPacket(pkt); okErr == nil {
			c.statusFlags = ok.statusFlags
		}
		return nil
	}
	c.markPoisoned()
	return driver.ErrBadConn
}

// Close sends a best-effort COM_QUIT (when healthy) and closes the underlying net.Conn.
func (c *mysqlConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.poisoned.Load() && c.netConn != nil {
		_ = c.netConn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		c.seq = 0
		_ = c.writePacket([]byte{comQuit})
	}
	if c.netConn != nil {
		return c.netConn.Close()
	}
	return nil
}

// Prepare implements driver.Conn.
func (c *mysqlConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// PrepareContext implements driver.ConnPrepareContext via genuine COM_STMT_PREPARE (0x16).
func (c *mysqlConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}
	return c.prepareLocked(ctx, query)
}

func (c *mysqlConn) prepareLocked(ctx context.Context, query string) (*mysqlStmt, error) {
	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, false)
	defer stopWatch()

	payload := make([]byte, 1+len(query))
	payload[0] = comStmtPrepare
	copy(payload[1:], query)

	if err := c.writePacket(payload); err != nil {
		return nil, err
	}

	pkt, err := c.readPacket()
	if err != nil {
		return nil, err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "empty COM_STMT_PREPARE response", nil)
	}
	if pkt[0] == 0xff {
		return nil, parseERRPacket(pkt, "")
	}
	if pkt[0] != 0x00 || len(pkt) < 12 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "malformed COM_STMT_PREPARE_OK packet", nil)
	}

	stmtID := binary.LittleEndian.Uint32(pkt[1:5])
	numCols := int(binary.LittleEndian.Uint16(pkt[5:7]))
	numParams := int(binary.LittleEndian.Uint16(pkt[7:9]))

	// Drain parameter definition packets + EOF
	if numParams > 0 {
		for i := 0; i < numParams; i++ {
			if _, err := c.readPacket(); err != nil {
				return nil, err
			}
		}
		eofPkt, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		if !isEOFPacket(eofPkt) {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", false, "expected EOF packet after prepare parameter definitions", nil)
		}
	}

	// Drain column definition packets + EOF
	if numCols > 0 {
		for i := 0; i < numCols; i++ {
			if _, err := c.readPacket(); err != nil {
				return nil, err
			}
		}
		eofPkt, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		if !isEOFPacket(eofPkt) {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", false, "expected EOF packet after prepare column definitions", nil)
		}
	}

	c.openStmts++
	return &mysqlStmt{
		conn:      c,
		id:        stmtID,
		query:     query,
		numParams: numParams,
	}, nil
}

// ExecContext implements driver.ExecerContext:
//   - When len(args) == 0, executes COM_QUERY directly (saving two network round-trips).
//   - When len(args) > 0, ALWAYS prepares + executes via binary COM_STMT_PREPARE +
//     COM_STMT_EXECUTE + COM_STMT_CLOSE — NEVER interpolating arguments into SQL text!
func (c *mysqlConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}

	if len(args) == 0 {
		res, err := c.execSimpleLocked(ctx, query, true)
		return res, attachCtxOutcome(ctx, true, err)
	}

	stmt, err := c.prepareLocked(ctx, query)
	if err != nil {
		return nil, attachCtxOutcome(ctx, false, err)
	}
	res, execErr := c.execStmtLocked(ctx, stmt.id, stmt.numParams, args)
	c.closeStmtBestEffortLocked(stmt.id)
	return res, attachCtxOutcome(ctx, true, execErr)
}

// QueryContext implements driver.QueryerContext:
//   - When len(args) == 0, executes text-protocol COM_QUERY and streams result packets.
//   - When len(args) > 0, prepares via COM_STMT_PREPARE, binds parameters in binary via
//     COM_STMT_EXECUTE, streams binary result packets, and closes the statement on Rows.Close()!
func (c *mysqlConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}
	mutating := isLikelyMutatingSQL(query)

	if len(args) == 0 {
		rows, err := c.querySimpleLocked(ctx, query)
		return rows, attachCtxOutcome(ctx, mutating, err)
	}

	stmt, err := c.prepareLocked(ctx, query)
	if err != nil {
		return nil, attachCtxOutcome(ctx, false, err)
	}
	rows, qErr := c.queryStmtLocked(ctx, stmt.id, stmt.numParams, args, true)
	if qErr != nil {
		c.closeStmtBestEffortLocked(stmt.id)
		return nil, attachCtxOutcome(ctx, mutating, qErr)
	}
	return rows, nil
}

func attachCtxOutcome(ctx context.Context, mutating bool, err error) error {
	if err == nil {
		return nil
	}
	var de *DriverError
	if errors.As(err, &de) {
		if !mutating {
			de.Uncertain = false
		}
		if ctx != nil && ctx.Err() != nil {
			de.Cause = errors.Join(de.Cause, ctx.Err())
			if !de.Uncertain && errors.Is(ctx.Err(), context.Canceled) {
				de.Category = "canceled"
			}
		}
	}
	return err
}

func isLikelyMutatingSQL(query string) bool {
	trimmed := strings.TrimSpace(query)
	for strings.HasPrefix(trimmed, "/*") {
		if end := strings.Index(trimmed, "*/"); end >= 0 {
			trimmed = strings.TrimSpace(trimmed[end+2:])
		} else {
			break
		}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToUpper(fields[0]) {
	case "SELECT", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "VALUES":
		return false
	default:
		return true
	}
}

// Begin implements legacy driver.Conn.
func (c *mysqlConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx implements driver.ConnBeginTx, honoring Isolation and ReadOnly options explicitly
// and rejecting unsupported isolation levels instead of ignoring them.
func (c *mysqlConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}

	isoClause, err := mysqlIsolationClause(sql.IsolationLevel(opts.Isolation))
	if err != nil {
		return nil, err
	}

	if isoClause != "" {
		if _, err := c.execSimpleLocked(ctx, "SET TRANSACTION ISOLATION LEVEL "+isoClause, false); err != nil {
			return nil, err
		}
	}

	startCmd := "START TRANSACTION"
	if opts.ReadOnly {
		startCmd = "START TRANSACTION READ ONLY"
	} else if isoClause != "" {
		startCmd = "START TRANSACTION READ WRITE"
	}
	if _, err := c.execSimpleLocked(ctx, startCmd, false); err != nil {
		return nil, err
	}

	c.inTx = true
	return &mysqlTx{conn: c}, nil
}

func mysqlIsolationClause(level sql.IsolationLevel) (string, error) {
	switch level {
	case sql.LevelDefault:
		return "", nil
	case sql.LevelReadUncommitted:
		return "READ UNCOMMITTED", nil
	case sql.LevelReadCommitted:
		return "READ COMMITTED", nil
	case sql.LevelRepeatableRead:
		return "REPEATABLE READ", nil
	case sql.LevelSerializable:
		return "SERIALIZABLE", nil
	default:
		return "", newDriverError("unsupported", 0, "0A000", false,
			fmt.Sprintf("isolation level %s is not supported by MySQL/MariaDB", level.String()), nil)
	}
}

type mysqlTx struct {
	conn *mysqlConn
	done bool
}

func (tx *mysqlTx) Commit() error {
	tx.conn.mu.Lock()
	defer tx.conn.mu.Unlock()

	if tx.done {
		return sql.ErrTxDone
	}
	tx.done = true
	if tx.conn.activeRows != nil {
		_ = tx.conn.activeRows.closeLocked()
	}
	_, err := tx.conn.execSimpleLocked(context.Background(), "COMMIT", true)
	tx.conn.inTx = false
	if err != nil {
		// If COMMIT failed due to socket loss rather than a server SQLSTATE error,
		// poison the connection so it can NEVER be reused in an ambiguous transaction state!
		tx.conn.markPoisoned()
	}
	return err
}

func (tx *mysqlTx) Rollback() error {
	tx.conn.mu.Lock()
	defer tx.conn.mu.Unlock()

	if tx.done {
		return sql.ErrTxDone
	}
	tx.done = true
	if tx.conn.activeRows != nil {
		_ = tx.conn.activeRows.closeLocked()
	}
	if !tx.conn.IsValid() {
		tx.conn.inTx = false
		return nil
	}
	_, err := tx.conn.execSimpleLocked(context.Background(), "ROLLBACK", false)
	tx.conn.inTx = false
	if err != nil {
		tx.conn.markPoisoned()
	}
	return err
}

type mysqlResult struct {
	affectedRows int64
	insertID     int64
}

func (r mysqlResult) LastInsertId() (int64, error) { return r.insertID, nil }
func (r mysqlResult) RowsAffected() (int64, error) { return r.affectedRows, nil }

func (c *mysqlConn) ensureReadyBeforeWriteLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.IsValid() {
		// Safe BEFORE any bytes of the current statement are sent (unless inside an active tx)!
		if c.inTx {
			return newDriverError("connect", 0, "08003", false, "transaction connection is closed or poisoned", nil)
		}
		return driver.ErrBadConn
	}
	if c.activeRows != nil {
		if err := c.activeRows.closeLocked(); err != nil || !c.IsValid() {
			c.markPoisoned()
			if c.inTx {
				return newDriverError("protocol", 0, "08S01", false, "previous unread resultset corrupted transaction connection", err)
			}
			return driver.ErrBadConn
		}
	}
	return nil
}

func (c *mysqlConn) execSimpleLocked(ctx context.Context, query string, mutating bool) (driver.Result, error) {
	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, true)
	defer stopWatch()

	payload := make([]byte, 1+len(query))
	payload[0] = comQuery
	copy(payload[1:], query)

	if err := c.writePacket(payload); err != nil {
		// If zero bytes reached the socket and not in a transaction, database/sql may safely retry on another pooled conn!
		if !c.bytesSentForCurrentOp && !c.inTx {
			return nil, driver.ErrBadConn
		}
		if !mutating {
			if de, ok := err.(*DriverError); ok {
				de.Uncertain = false
			}
		}
		return nil, err
	}

	pkt, err := c.readPacket()
	if err != nil {
		if !mutating {
			if de, ok := err.(*DriverError); ok {
				de.Uncertain = false
			}
		}
		return nil, err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", mutating, "empty response to COM_QUERY", nil)
	}
	if pkt[0] == 0xff {
		return nil, parseERRPacket(pkt, "")
	}
	if pkt[0] == 0x00 {
		ok, err := parseOKPacket(pkt)
		if err != nil {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", mutating, "malformed OK_Packet", err)
		}
		c.statusFlags = ok.statusFlags
		for c.statusFlags&serverMoreResultsExists != 0 {
			if err := c.drainNextResultSetLocked(); err != nil {
				return nil, err
			}
		}
		return mysqlResult{
			affectedRows: int64(min(ok.affectedRows, uint64(math.MaxInt64))),
			insertID:     int64(min(ok.lastInsertID, uint64(math.MaxInt64))),
		}, nil
	}

	// Statement unexpectedly returned rows during ExecContext (e.g. CALL or SELECT): drain cleanly!
	rows, err := c.parseResultSetHeaderLocked(pkt, false, false, 0)
	if err != nil {
		return nil, err
	}
	if err := rows.closeLocked(); err != nil {
		return nil, err
	}
	return mysqlResult{}, nil
}

func (c *mysqlConn) querySimpleLocked(ctx context.Context, query string) (driver.Rows, error) {
	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, true)

	payload := make([]byte, 1+len(query))
	payload[0] = comQuery
	copy(payload[1:], query)

	if err := c.writePacket(payload); err != nil {
		stopWatch()
		if !c.bytesSentForCurrentOp && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, err
	}

	pkt, err := c.readPacket()
	stopWatch()
	if err != nil {
		return nil, err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "empty response to COM_QUERY", nil)
	}
	if pkt[0] == 0xff {
		return nil, parseERRPacket(pkt, "")
	}
	if pkt[0] == 0x00 {
		ok, err := parseOKPacket(pkt)
		if err != nil {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", false, "malformed OK_Packet", err)
		}
		c.statusFlags = ok.statusFlags
		return &emptyMySQLRows{}, nil
	}
	return c.parseResultSetHeaderLocked(pkt, false, false, 0)
}

func (c *mysqlConn) closeStmtBestEffortLocked(stmtID uint32) {
	if c.openStmts > 0 {
		c.openStmts--
	}
	if !c.IsValid() || stmtID == 0 {
		return
	}
	c.seq = 0
	var pkt [5]byte
	pkt[0] = comStmtClose
	binary.LittleEndian.PutUint32(pkt[1:5], stmtID)
	if c.cfg.WriteTimeout > 0 {
		_ = c.netConn.SetWriteDeadline(time.Now().Add(c.cfg.WriteTimeout))
	} else {
		_ = c.netConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	}
	if err := c.writePacket(pkt[:]); err != nil {
		c.markPoisoned()
	}
	_ = c.netConn.SetWriteDeadline(time.Time{})
}

// startContextWatch enforces ctx deadlines + configured Read/WriteTimeout on c.netConn,
// and if ctx is canceled mid-command (when issueKillQuery == true and connectionID > 0),
// poisons c, unblocks the socket read/write immediately, and dispatches an out-of-band
// `KILL QUERY <connectionID>` on a short-lived control connection!
func (c *mysqlConn) startContextWatch(ctx context.Context, issueKillQuery bool) func() {
	var deadline time.Time
	ioTimeout := max(c.cfg.ReadTimeout, c.cfg.WriteTimeout)
	if ioTimeout > 0 {
		deadline = time.Now().Add(ioTimeout)
	}
	_ = c.netConn.SetDeadline(deadline)

	if ctx == nil || ctx.Done() == nil {
		return func() {
			if !c.poisoned.Load() && !c.closed.Load() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
		}
	}

	done := make(chan struct{})
	var finished atomic.Bool
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
			if finished.CompareAndSwap(false, true) {
				// Poison primary connection BEFORE waking socket so partial packets are never reused!
				c.markPoisoned()
				_ = c.netConn.SetDeadline(time.Now())
				if issueKillQuery && c.connectionID != 0 {
					go c.sendKillQueryBestEffort(c.connectionID)
				}
			}
		}
	}()

	return func() {
		if finished.CompareAndSwap(false, true) {
			close(done)
			if !c.poisoned.Load() && !c.closed.Load() {
				_ = c.netConn.SetDeadline(time.Time{})
			}
			return
		}
		close(done)
	}
}

func (c *mysqlConn) sendKillQueryBestEffort(targetConnID uint32) {
	killCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ctrlCfg := c.cfg
	ctrlCfg.ConnectTimeout = 2 * time.Second
	ctrlConn, err := dialConnection(killCtx, ctrlCfg)
	if err != nil {
		return
	}
	defer func() { _ = ctrlConn.Close() }()

	ctrlConn.mu.Lock()
	_, _ = ctrlConn.execSimpleLocked(killCtx, fmt.Sprintf("KILL QUERY %d", targetConnID), false)
	ctrlConn.mu.Unlock()
}

func (c *mysqlConn) wrapIOError(msg string, err error) error {
	uncertain := c.bytesSentForCurrentOp
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return newDriverError("timeout", 0, "08S01", uncertain, msg, err)
	}
	return newDriverError("connect", 0, "08S01", uncertain, msg, err)
}
