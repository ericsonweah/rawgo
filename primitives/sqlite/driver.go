package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DriverName is the registered database/sql driver identifier.
const DriverName = "rawgo-sqlite"

var nextConnID atomic.Uint64

func init() {
	nextConnID.Store(10) // 1 is reserved for directCallerID on *Engine
	sql.Register(DriverName, &Driver{})
}

// Open opens a *sql.DB backed by RawGo's pure-Go SQLite3 driver using dsn.
func Open(dsn string) (*sql.DB, error) {
	conn, err := NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(conn), nil
}

// NewConnector constructs a database/sql/driver.Connector for dsn.
// All connections pooled from the returned Connector share a coordinated *Engine
// (preserving :memory: state across pooled connections while isolating distinct Open calls).
func NewConnector(dsn string) (driver.Connector, error) {
	eng, err := OpenEngine(dsn)
	if err != nil {
		return nil, err
	}
	return &connector{
		dsn:    dsn,
		driver: &Driver{},
		engine: eng,
	}, nil
}

// Driver implements database/sql/driver.Driver and driver.DriverContext.
type Driver struct {
	mu      sync.Mutex
	engines map[string]*Engine
}

var _ driver.Driver = (*Driver)(nil)
var _ driver.DriverContext = (*Driver)(nil)

// OpenConnector implements driver.DriverContext.
func (d *Driver) OpenConnector(dsn string) (driver.Connector, error) {
	return NewConnector(dsn)
}

// Open implements driver.Driver.
func (d *Driver) Open(dsn string) (driver.Conn, error) {
	cfg := parseDSN(dsn)
	if cfg.path == ":memory:" {
		eng, err := OpenEngine(dsn)
		if err != nil {
			return nil, err
		}
		return &driverConn{
			id:         nextConnID.Add(1),
			engine:     eng,
			ownsEngine: true,
		}, nil
	}

	d.mu.Lock()
	if d.engines == nil {
		d.engines = make(map[string]*Engine)
	}
	eng, ok := d.engines[cfg.path]
	if !ok || eng.isClosed() {
		var err error
		eng, err = OpenEngine(dsn)
		if err != nil {
			d.mu.Unlock()
			return nil, err
		}
		d.engines[cfg.path] = eng
	}
	d.mu.Unlock()

	return &driverConn{
		id:         nextConnID.Add(1),
		engine:     eng,
		ownsEngine: false,
	}, nil
}

type connector struct {
	dsn       string
	driver    *Driver
	engine    *Engine
	closeOnce sync.Once
	closeErr  error
}

var _ driver.Connector = (*connector)(nil)
var _ io.Closer = (*connector)(nil)

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	return &driverConn{
		id:         nextConnID.Add(1),
		engine:     c.engine,
		ownsEngine: false,
	}, nil
}

func (c *connector) Driver() driver.Driver {
	return c.driver
}

// Close closes the underlying *Engine owned by this Connector (invoked automatically by (*sql.DB).Close in Go 1.12+).
func (c *connector) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.engine.Close()
	})
	return c.closeErr
}

type driverConn struct {
	id         uint64
	engine     *Engine
	ownsEngine bool
	closed     bool
}

var (
	_ driver.Conn               = (*driverConn)(nil)
	_ driver.ConnPrepareContext = (*driverConn)(nil)
	_ driver.ConnBeginTx        = (*driverConn)(nil)
	_ driver.ExecerContext      = (*driverConn)(nil)
	_ driver.QueryerContext     = (*driverConn)(nil)
	_ driver.NamedValueChecker  = (*driverConn)(nil)
	_ driver.Pinger             = (*driverConn)(nil)
	_ driver.SessionResetter    = (*driverConn)(nil)
	_ driver.Validator          = (*driverConn)(nil)
)

func (c *driverConn) Ping(ctx context.Context) error {
	if c.closed || c.engine.isClosed() {
		return driver.ErrBadConn
	}
	return ctx.Err()
}

func (c *driverConn) IsValid() bool {
	return !c.closed && !c.engine.isClosed()
}

func (c *driverConn) ResetSession(_ context.Context) error {
	if c.closed || c.engine.isClosed() {
		return driver.ErrBadConn
	}
	// Ensure no dangling SQL-started transaction leaks into another pooled checkout.
	c.engine.abortCallerTxIfOwned(c.id)
	return nil
}

func (c *driverConn) CheckNamedValue(nv *driver.NamedValue) error {
	if nv.Value == nil {
		return nil
	}
	switch v := nv.Value.(type) {
	case int64, float64, bool, []byte, string:
		return nil
	case int:
		nv.Value = int64(v)
		return nil
	case int8:
		nv.Value = int64(v)
		return nil
	case int16:
		nv.Value = int64(v)
		return nil
	case int32:
		nv.Value = int64(v)
		return nil
	case uint:
		nv.Value = int64(v)
		return nil
	case uint8:
		nv.Value = int64(v)
		return nil
	case uint16:
		nv.Value = int64(v)
		return nil
	case uint32:
		nv.Value = int64(v)
		return nil
	case uint64:
		if v > 1<<63-1 {
			return fmt.Errorf("%w: uint64 %d overflows int64", ErrTypeMismatch, v)
		}
		nv.Value = int64(v)
		return nil
	case float32:
		nv.Value = float64(v)
		return nil
	case time.Time:
		nv.Value = v.UTC().Format(time.RFC3339Nano)
		return nil
	default:
		return driver.ErrSkip
	}
}

func (c *driverConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *driverConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.closed || c.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	stmts, err := ParseSQL(query)
	if err != nil {
		return nil, err
	}
	numInput := -1
	if len(stmts) == 1 {
		if _, isExplain := stmts[0].(*ExplainStmt); !isExplain {
			numInput = countStmtPlaceholders(query)
		}
	}
	return &driverStmt{
		conn:     c,
		query:    query,
		stmts:    stmts,
		numInput: numInput,
	}, nil
}

func countStmtPlaceholders(query string) int {
	toks, err := tokenizeSQL(query)
	if err != nil {
		return -1
	}
	maxIdx := 0
	for _, t := range toks {
		if t.kind != tokPlaceholder {
			continue
		}
		if t.text != "?" {
			// Named or numbered ($1, ?2, :foo): return -1 so database/sql allows flexible binding.
			return -1
		}
		maxIdx++
	}
	return maxIdx
}

func (c *driverConn) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	c.engine.abortCallerTxIfOwned(c.id)
	if c.ownsEngine {
		return c.engine.Close()
	}
	return nil
}

func (c *driverConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *driverConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.closed || c.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	if opts.ReadOnly {
		if err := c.engine.beginReadOnlyTx(ctx, c.id); err != nil {
			return nil, err
		}
		return &driverTx{conn: c}, nil
	}
	if _, err := c.engine.execWithCaller(ctx, c.id, "BEGIN IMMEDIATE", nil); err != nil {
		return nil, err
	}
	return &driverTx{conn: c}, nil
}

func namedValuesToParamsInto(dst []NamedParam, args []driver.NamedValue) ([]NamedParam, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var params []NamedParam
	if cap(dst) >= len(args) {
		params = dst[:len(args)]
	} else {
		params = make([]NamedParam, len(args))
	}
	for i, nv := range args {
		v, err := ValueFromAny(nv.Value)
		if err != nil {
			return nil, err
		}
		ord := nv.Ordinal
		if ord == 0 {
			ord = i + 1
		}
		name := nv.Name
		if name != "" {
			name = strings.TrimLeft(name, ":@$")
		}
		params[i] = NamedParam{
			Name:    name,
			Ordinal: ord,
			Val:     v,
		}
	}
	return params, nil
}

func valuesToParamsInto(dst []NamedParam, args []driver.Value) ([]NamedParam, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var params []NamedParam
	if cap(dst) >= len(args) {
		params = dst[:len(args)]
	} else {
		params = make([]NamedParam, len(args))
	}
	for i, dv := range args {
		v, err := ValueFromAny(dv)
		if err != nil {
			return nil, err
		}
		params[i] = NamedParam{Ordinal: i + 1, Val: v}
	}
	return params, nil
}

var driverRowsPool = sync.Pool{
	New: func() any { return &driverRows{} },
}

func newDriverRows(qr *QueryResult) *driverRows {
	r := driverRowsPool.Get().(*driverRows)
	r.res = qr
	r.pos = 0
	r.closed = false
	return r
}

func (c *driverConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.closed || c.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := namedValuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := c.engine.execWithCaller(ctx, c.id, query, params)
	if err != nil {
		return nil, err
	}
	return driverResult{lastID: qr.LastID, affected: qr.Affected}, nil
}

func (c *driverConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.closed || c.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := namedValuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := c.engine.execWithCaller(ctx, c.id, query, params)
	if err != nil {
		return nil, err
	}
	return newDriverRows(qr), nil
}

type driverStmt struct {
	conn     *driverConn
	query    string
	stmts    []Statement
	numInput int
	closed   bool
}

var (
	_ driver.Stmt             = (*driverStmt)(nil)
	_ driver.StmtExecContext  = (*driverStmt)(nil)
	_ driver.StmtQueryContext = (*driverStmt)(nil)
)

func (s *driverStmt) Close() error {
	s.closed = true
	return nil
}

func (s *driverStmt) NumInput() int {
	return s.numInput
}

func (s *driverStmt) Exec(args []driver.Value) (driver.Result, error) {
	if s.closed {
		return nil, errors.New("sqlite: statement is closed")
	}
	if s.conn.closed || s.conn.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := valuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := s.conn.engine.execPreparedWithCaller(context.Background(), s.conn.id, s.stmts, params)
	if err != nil {
		return nil, err
	}
	return driverResult{lastID: qr.LastID, affected: qr.Affected}, nil
}

func (s *driverStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if s.closed {
		return nil, errors.New("sqlite: statement is closed")
	}
	if s.conn.closed || s.conn.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := namedValuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := s.conn.engine.execPreparedWithCaller(ctx, s.conn.id, s.stmts, params)
	if err != nil {
		return nil, err
	}
	return driverResult{lastID: qr.LastID, affected: qr.Affected}, nil
}

func (s *driverStmt) Query(args []driver.Value) (driver.Rows, error) {
	if s.closed {
		return nil, errors.New("sqlite: statement is closed")
	}
	if s.conn.closed || s.conn.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := valuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := s.conn.engine.execPreparedWithCaller(context.Background(), s.conn.id, s.stmts, params)
	if err != nil {
		return nil, err
	}
	return newDriverRows(qr), nil
}

func (s *driverStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if s.closed {
		return nil, errors.New("sqlite: statement is closed")
	}
	if s.conn.closed || s.conn.engine.isClosed() {
		return nil, driver.ErrBadConn
	}
	var paramBuf [8]NamedParam
	params, err := namedValuesToParamsInto(paramBuf[:0], args)
	if err != nil {
		return nil, err
	}
	qr, err := s.conn.engine.execPreparedWithCaller(ctx, s.conn.id, s.stmts, params)
	if err != nil {
		return nil, err
	}
	return newDriverRows(qr), nil
}

type driverTx struct {
	conn *driverConn
	done bool
}

var _ driver.Tx = (*driverTx)(nil)

func (t *driverTx) Commit() error {
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	_, err := t.conn.engine.execWithCaller(context.Background(), t.conn.id, "COMMIT", nil)
	return err
}

func (t *driverTx) Rollback() error {
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	_, err := t.conn.engine.execWithCaller(context.Background(), t.conn.id, "ROLLBACK", nil)
	return err
}

type driverResult struct {
	lastID   int64
	affected int64
}

func (r driverResult) LastInsertId() (int64, error) { return r.lastID, nil }
func (r driverResult) RowsAffected() (int64, error) { return r.affected, nil }

type driverRows struct {
	res    *QueryResult
	pos    int
	closed bool
}

var (
	_ driver.Rows                           = (*driverRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*driverRows)(nil)
)

func (r *driverRows) Columns() []string {
	if r.res == nil {
		return nil
	}
	return r.res.Columns
}

func (r *driverRows) ColumnTypeDatabaseTypeName(index int) string {
	if r.res != nil && index >= 0 && index < len(r.res.ColTypes) && r.res.ColTypes[index] != "" {
		return strings.ToUpper(r.res.ColTypes[index])
	}
	return "ANY"
}

func (r *driverRows) Close() error {
	if !r.closed {
		r.closed = true
		r.res = nil
		r.pos = 0
		driverRowsPool.Put(r)
	}
	return nil
}

func (r *driverRows) Next(dest []driver.Value) error {
	if r.closed || r.res == nil || r.pos >= len(r.res.Rows) {
		return io.EOF
	}
	row := r.res.Rows[r.pos]
	r.pos++
	for i := range dest {
		if i < len(row) {
			dest[i] = row[i].Any()
		} else {
			dest[i] = nil
		}
	}
	return nil
}
