package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	sql.Register("rawgo", &RawGoSQLDriver{})
}

var (
	sqlRegistryMu sync.RWMutex
	sqlRegistry   = make(map[string]*DB)
)

// RegisterSQLDatabase registers an existing *DB under name so it can be opened via
// sql.Open("rawgo", "mem:"+name).
func RegisterSQLDatabase(name string, db *DB) {
	sqlRegistryMu.Lock()
	defer sqlRegistryMu.Unlock()
	sqlRegistry[name] = db
}

// OpenSQL returns a standard library *sql.DB handle backed directly by this *DB instance.
func (db *DB) OpenSQL() *sql.DB {
	return sql.OpenDB(&rawgoConnector{db: db, ownsDB: false})
}

type rawgoConnector struct {
	db     *DB
	ownsDB bool
}

func (c *rawgoConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &rawgoSQLConn{db: c.db, ownsDB: false}, nil
}

func (c *rawgoConnector) Driver() driver.Driver {
	return &RawGoSQLDriver{}
}

// RawGoSQLDriver implements database/sql/driver.Driver for RawGo's embedded ACID store.
type RawGoSQLDriver struct{}

// Open opens a database/sql connection to a RawGo store directory path or a registered "mem:<name>" store.
func (d *RawGoSQLDriver) Open(dsn string) (driver.Conn, error) {
	dsn = strings.TrimSpace(dsn)
	if strings.HasPrefix(dsn, "mem:") {
		key := strings.TrimPrefix(dsn, "mem:")
		sqlRegistryMu.RLock()
		db, ok := sqlRegistry[key]
		sqlRegistryMu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("store/sql: unregistered memory store %q", key)
		}
		return &rawgoSQLConn{db: db, ownsDB: false}, nil
	}
	db, err := Open(dsn)
	if err != nil {
		return nil, err
	}
	return &rawgoSQLConn{db: db, ownsDB: true}, nil
}

type rawgoSQLConn struct {
	db       *DB
	ownsDB   bool
	inTx     bool
	txStaged map[string]*tableData
	txDirty  map[string]bool
}

func (c *rawgoSQLConn) Prepare(query string) (driver.Stmt, error) {
	stmt := &rawgoSQLStmt{conn: c, query: query}
	if tokens, err := tokenizeSQL(query); err == nil {
		stmt.tokens = tokens
		if len(tokens) > 0 && strings.EqualFold(tokens[0].val, "SELECT") {
			stmt.fastSelect = tryCompileFastSelect(tokens)
		}
	}
	return stmt, nil
}

func (c *rawgoSQLConn) Close() error {
	if c.inTx {
		c.inTx = false
		c.txStaged = nil
		c.txDirty = nil
	}
	if c.ownsDB && c.db != nil {
		return c.db.Close()
	}
	return nil
}

func (c *rawgoSQLConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *rawgoSQLConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.inTx {
		return nil, errors.New("store/sql: nested transaction not supported")
	}
	c.db.mu.RLock()
	if c.db.closed {
		c.db.mu.RUnlock()
		return nil, ErrClosed
	}
	staged := make(map[string]*tableData, len(c.db.tables))
	for k, v := range c.db.tables {
		staged[k] = v.clone()
	}
	c.db.mu.RUnlock()

	c.inTx = true
	c.txStaged = staged
	c.txDirty = make(map[string]bool)
	return &rawgoSQLDriverTx{conn: c}, nil
}

func (c *rawgoSQLConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	var stackArgs [8]any
	vals := namedValuesToSlice(args, stackArgs[:0])
	res, err := c.execInternal(ctx, query, vals)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(res.RowsAffected), nil
}

func (c *rawgoSQLConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	var stackArgs [8]any
	vals := namedValuesToSlice(args, stackArgs[:0])
	qRes, err := c.queryInternal(ctx, query, vals)
	if err != nil {
		return nil, err
	}
	rows := acquireSQLRows()
	rows.columns = qRes.Columns
	rows.rows = qRes.Rows
	return rows, nil
}

type rawgoSQLDriverTx struct {
	conn *rawgoSQLConn
}

func (t *rawgoSQLDriverTx) Commit() error {
	if !t.conn.inTx {
		return errors.New("store/sql: not in transaction")
	}
	staged := t.conn.txStaged
	dirty := t.conn.txDirty
	t.conn.inTx = false
	t.conn.txStaged = nil
	t.conn.txDirty = nil

	if len(dirty) == 0 {
		return nil
	}
	return t.conn.db.WithTx(context.Background(), func(tx *Tx) error {
		tx.tables = staged
		for k := range dirty {
			tx.dirty[k] = true
		}
		return nil
	})
}

func (t *rawgoSQLDriverTx) Rollback() error {
	if !t.conn.inTx {
		return errors.New("store/sql: not in transaction")
	}
	t.conn.inTx = false
	t.conn.txStaged = nil
	t.conn.txDirty = nil
	return nil
}

type rawgoSQLStmt struct {
	conn       *rawgoSQLConn
	query      string
	tokens     []sqlToken
	fastSelect *sqlFastSelectPlan
}

func (s *rawgoSQLStmt) Close() error  { return nil }
func (s *rawgoSQLStmt) NumInput() int { return -1 }

func (s *rawgoSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	var stackArgs [8]any
	vals := driverValuesToSlice(args, stackArgs[:0])
	res, err := s.conn.execTokens(context.Background(), s.query, s.tokens, vals)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(res.RowsAffected), nil
}

func (s *rawgoSQLStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	var stackArgs [8]any
	vals := namedValuesToSlice(args, stackArgs[:0])
	res, err := s.conn.execTokens(ctx, s.query, s.tokens, vals)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(res.RowsAffected), nil
}

func (s *rawgoSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	var stackArgs [8]any
	vals := driverValuesToSlice(args, stackArgs[:0])
	return s.queryWithVals(context.Background(), vals)
}

func (s *rawgoSQLStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	var stackArgs [8]any
	vals := namedValuesToSlice(args, stackArgs[:0])
	return s.queryWithVals(ctx, vals)
}

func (s *rawgoSQLStmt) queryWithVals(ctx context.Context, vals []any) (driver.Rows, error) {
	if s.fastSelect != nil {
		observe := s.conn.db.hasObservers()
		var start time.Time
		if observe {
			start = time.Now()
		}
		slab, numRows, err := s.fastSelect.execToSlab(ctx, s.conn, vals)
		if observe {
			meta := map[string]any{
				"command_tag": fmt.Sprintf("SELECT %d", numRows),
				"row_count":   numRows,
				"duration_ms": float64(time.Since(start).Microseconds()) / 1000.0,
			}
			if err != nil {
				meta["error"] = err.Error()
			}
			s.conn.db.emitEvent(ctx, "store.sql.queried", meta)
		}
		if err != nil {
			return nil, err
		}
		rows := acquireSQLRows()
		rows.columns = s.fastSelect.columns
		rows.slab = slab
		rows.stride = len(s.fastSelect.columns)
		rows.numRows = numRows
		return rows, nil
	}
	qRes, err := s.conn.queryTokens(ctx, s.query, s.tokens, vals)
	if err != nil {
		return nil, err
	}
	rows := acquireSQLRows()
	rows.columns = qRes.Columns
	rows.rows = qRes.Rows
	return rows, nil
}

var sqlRowsPool = sync.Pool{
	New: func() any {
		return &rawgoSQLRows{}
	},
}

func acquireSQLRows() *rawgoSQLRows {
	return sqlRowsPool.Get().(*rawgoSQLRows)
}

type rawgoSQLRows struct {
	columns []string
	rows    [][]any
	slab    []any
	stride  int
	numRows int
	cursor  int
}

func (r *rawgoSQLRows) Columns() []string { return r.columns }

func (r *rawgoSQLRows) Close() error {
	r.columns = nil
	r.rows = nil
	r.slab = nil
	r.stride = 0
	r.numRows = 0
	r.cursor = 0
	sqlRowsPool.Put(r)
	return nil
}

func (r *rawgoSQLRows) Next(dest []driver.Value) error {
	if r.slab != nil || r.stride > 0 {
		if r.cursor >= r.numRows {
			return io.EOF
		}
		base := r.cursor * r.stride
		r.cursor++
		limit := r.stride
		if len(dest) < limit {
			limit = len(dest)
		}
		for i := 0; i < limit; i++ {
			switch v := r.slab[base+i].(type) {
			case int:
				dest[i] = int64(v)
			default:
				dest[i] = v
			}
		}
		return nil
	}
	if r.cursor >= len(r.rows) {
		return io.EOF
	}
	row := r.rows[r.cursor]
	r.cursor++
	for i := 0; i < len(dest) && i < len(row); i++ {
		switch v := row[i].(type) {
		case int:
			dest[i] = int64(v)
		default:
			dest[i] = v
		}
	}
	return nil
}

func namedValuesToAny(args []driver.NamedValue) []any {
	if len(args) == 0 {
		return nil
	}
	out := make([]any, len(args))
	for i := range args {
		out[i] = args[i].Value
	}
	return out
}

func namedValuesToSlice(args []driver.NamedValue, dst []any) []any {
	if len(args) == 0 {
		return nil
	}
	if len(args) <= cap(dst) {
		out := dst[:len(args)]
		for i := range args {
			out[i] = args[i].Value
		}
		return out
	}
	out := make([]any, len(args))
	for i := range args {
		out[i] = args[i].Value
	}
	return out
}

func driverValuesToSlice(args []driver.Value, dst []any) []any {
	if len(args) == 0 {
		return nil
	}
	if len(args) <= cap(dst) {
		out := dst[:len(args)]
		for i, v := range args {
			out[i] = v
		}
		return out
	}
	out := make([]any, len(args))
	for i, v := range args {
		out[i] = v
	}
	return out
}

// SQLExecResult holds the summary of an executed DDL or DML SQL statement.
type SQLExecResult struct {
	CommandTag   string
	RowsAffected int64
	LastInsertID string
}

// SQLQueryResult holds the column names and row values produced by a SELECT or RETURNING query.
type SQLQueryResult struct {
	Columns    []string
	Rows       [][]any
	CommandTag string
}

// ExecSQL executes a DDL or DML SQL statement (`CREATE TABLE`, `ALTER TABLE`, `DROP TABLE`,
// `INSERT`, `UPDATE`, `DELETE`) directly against db with positional `?` or `$1` parameters.
func (db *DB) ExecSQL(ctx context.Context, query string, args ...any) (SQLExecResult, error) {
	conn := &rawgoSQLConn{db: db}
	return conn.execInternal(ctx, query, args)
}

// QuerySQL executes a `SELECT` (or `INSERT ... RETURNING`) SQL query directly against db
// with positional `?` or `$1` parameters.
func (db *DB) QuerySQL(ctx context.Context, query string, args ...any) (SQLQueryResult, error) {
	conn := &rawgoSQLConn{db: db}
	return conn.queryInternal(ctx, query, args)
}

func (c *rawgoSQLConn) withWriteScope(ctx context.Context, fn func(tx *Tx) error) error {
	if c.inTx {
		tx := &Tx{
			ctx:      ctx,
			readOnly: false,
			tables:   c.txStaged,
			dirty:    c.txDirty,
		}
		return fn(tx)
	}
	return c.db.WithTx(ctx, fn)
}

func (c *rawgoSQLConn) withReadScope(ctx context.Context, fn func(tx *Tx) error) error {
	if c.inTx {
		tx := &Tx{
			ctx:      ctx,
			readOnly: true,
			tables:   c.txStaged,
		}
		return fn(tx)
	}
	return c.db.WithReadTx(ctx, fn)
}

// ============================================================================
// Zero-Dependency SQL Tokenizer & Execution Engine
// ============================================================================

type sqlTokenType int

const (
	sqlTokEOF sqlTokenType = iota
	sqlTokIdent
	sqlTokString
	sqlTokNumber
	sqlTokSymbol
	sqlTokParam
)

type sqlToken struct {
	typ   sqlTokenType
	val   string
	param int // 1-based parameter index
}

func tokenizeSQL(input string) ([]sqlToken, error) {
	var tokens []sqlToken
	autoParam := 0
	i := 0
	n := len(input)

	for i < n {
		ch := input[i]
		// Skip whitespace
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		// Skip -- single-line comments
		if ch == '-' && i+1 < n && input[i+1] == '-' {
			i += 2
			for i < n && input[i] != '\n' {
				i++
			}
			continue
		}
		// Positional parameter ?
		if ch == '?' {
			autoParam++
			tokens = append(tokens, sqlToken{typ: sqlTokParam, val: "?", param: autoParam})
			i++
			continue
		}
		// Positional parameter $1, $2, ...
		if ch == '$' && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9' {
			i++
			start := i
			for i < n && input[i] >= '0' && input[i] <= '9' {
				i++
			}
			idx, _ := strconv.Atoi(input[start:i])
			tokens = append(tokens, sqlToken{typ: sqlTokParam, val: "$" + input[start:i], param: idx})
			continue
		}
		// String literal '...'
		if ch == '\'' {
			i++
			var sb strings.Builder
			for i < n {
				if input[i] == '\'' {
					if i+1 < n && input[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				if input[i] == '\\' && i+1 < n {
					i++
				}
				sb.WriteByte(input[i])
				i++
			}
			tokens = append(tokens, sqlToken{typ: sqlTokString, val: sb.String()})
			continue
		}
		// Quoted identifier "..." or `...`
		if ch == '"' || ch == '`' {
			quote := ch
			i++
			start := i
			for i < n && input[i] != quote {
				i++
			}
			ident := input[start:i]
			if i < n {
				i++
			}
			tokens = append(tokens, sqlToken{typ: sqlTokIdent, val: ident})
			continue
		}
		// Number literal
		if (ch >= '0' && ch <= '9') || (ch == '-' && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9') {
			start := i
			i++
			for i < n && ((input[i] >= '0' && input[i] <= '9') || input[i] == '.') {
				i++
			}
			tokens = append(tokens, sqlToken{typ: sqlTokNumber, val: input[start:i]})
			continue
		}
		// Multi-char operators: !=, <>, <=, >=
		if i+1 < n {
			two := input[i : i+2]
			if two == "!=" || two == "<>" || two == "<=" || two == ">=" {
				tokens = append(tokens, sqlToken{typ: sqlTokSymbol, val: two})
				i += 2
				continue
			}
		}
		// Single-char symbols
		if strings.ContainsRune("(),;=<>*.+", rune(ch)) {
			tokens = append(tokens, sqlToken{typ: sqlTokSymbol, val: string(ch)})
			i++
			continue
		}
		// Identifier or keyword (including table.column)
		if isSQLIdentStart(ch) {
			start := i
			for i < n && isSQLIdentChar(input[i]) {
				i++
			}
			tokens = append(tokens, sqlToken{typ: sqlTokIdent, val: input[start:i]})
			continue
		}
		return nil, fmt.Errorf("store/sql: unexpected character %q at offset %d", ch, i)
	}
	tokens = append(tokens, sqlToken{typ: sqlTokEOF})
	return tokens, nil
}

func isSQLIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isSQLIdentChar(ch byte) bool {
	return isSQLIdentStart(ch) || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-'
}

type sqlParser struct {
	tokens []sqlToken
	pos    int
	args   []any
}

func (p *sqlParser) peek() sqlToken {
	if p.pos >= len(p.tokens) {
		return sqlToken{typ: sqlTokEOF}
	}
	return p.tokens[p.pos]
}

func (p *sqlParser) next() sqlToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *sqlParser) matchKeyword(kw string) bool {
	tok := p.peek()
	if tok.typ == sqlTokIdent && strings.EqualFold(tok.val, kw) {
		p.pos++
		return true
	}
	return false
}

func (p *sqlParser) matchSymbol(sym string) bool {
	tok := p.peek()
	if tok.typ == sqlTokSymbol && tok.val == sym {
		p.pos++
		return true
	}
	return false
}

func (p *sqlParser) parseValue() (any, error) {
	tok := p.next()
	switch tok.typ {
	case sqlTokParam:
		idx := tok.param - 1
		if idx < 0 || idx >= len(p.args) {
			return nil, fmt.Errorf("store/sql: missing parameter $%d (have %d args)", tok.param, len(p.args))
		}
		return p.args[idx], nil
	case sqlTokString:
		return tok.val, nil
	case sqlTokNumber:
		if strings.Contains(tok.val, ".") {
			return strconv.ParseFloat(tok.val, 64)
		}
		return strconv.Atoi(tok.val)
	case sqlTokIdent:
		upper := strings.ToUpper(tok.val)
		switch upper {
		case "NULL":
			return nil, nil
		case "TRUE":
			return true, nil
		case "FALSE":
			return false, nil
		default:
			return tok.val, nil
		}
	default:
		return nil, fmt.Errorf("store/sql: expected value literal or parameter, got %q", tok.val)
	}
}

func (c *rawgoSQLConn) execInternal(ctx context.Context, query string, args []any) (SQLExecResult, error) {
	return c.execTokens(ctx, query, nil, args)
}

func (c *rawgoSQLConn) execTokens(ctx context.Context, query string, preTokens []sqlToken, args []any) (res SQLExecResult, err error) {
	observe := c.db.hasObservers()
	var start time.Time
	if observe {
		start = time.Now()
		defer func() {
			if res.CommandTag != "" && res.CommandTag != "EMPTY" {
				meta := map[string]any{
					"command_tag":   res.CommandTag,
					"rows_affected": res.RowsAffected,
					"duration_ms":   float64(time.Since(start).Microseconds()) / 1000.0,
				}
				if err != nil {
					meta["error"] = err.Error()
				}
				c.db.emitEvent(ctx, "store.sql.executed", meta)
			}
		}()
	}
	tokens := preTokens
	if tokens == nil {
		tokens, err = tokenizeSQL(query)
		if err != nil {
			return SQLExecResult{}, err
		}
	}
	p := &sqlParser{tokens: tokens, args: args}
	first := strings.ToUpper(p.peek().val)

	switch first {
	case "BEGIN", "START":
		_, err := c.BeginTx(ctx, driver.TxOptions{})
		return SQLExecResult{CommandTag: "BEGIN"}, err
	case "COMMIT":
		tx := &rawgoSQLDriverTx{conn: c}
		return SQLExecResult{CommandTag: "COMMIT"}, tx.Commit()
	case "ROLLBACK":
		tx := &rawgoSQLDriverTx{conn: c}
		return SQLExecResult{CommandTag: "ROLLBACK"}, tx.Rollback()
	case "CREATE":
		return c.execCreateTable(ctx, p)
	case "ALTER":
		return c.execAlterTable(ctx, p)
	case "DROP":
		return c.execDropTable(ctx, p)
	case "INSERT":
		res, _, err := c.execInsert(ctx, p)
		return res, err
	case "UPDATE":
		return c.execUpdate(ctx, p)
	case "DELETE":
		return c.execDelete(ctx, p)
	case "":
		return SQLExecResult{CommandTag: "EMPTY"}, nil
	default:
		return SQLExecResult{}, fmt.Errorf("store/sql: unsupported exec statement %q", first)
	}
}

func (c *rawgoSQLConn) queryInternal(ctx context.Context, query string, args []any) (SQLQueryResult, error) {
	return c.queryTokens(ctx, query, nil, args)
}

func (c *rawgoSQLConn) queryTokens(ctx context.Context, query string, preTokens []sqlToken, args []any) (qRes SQLQueryResult, err error) {
	observe := c.db.hasObservers()
	var start time.Time
	if observe {
		start = time.Now()
		defer func() {
			if qRes.CommandTag != "" {
				meta := map[string]any{
					"command_tag": qRes.CommandTag,
					"row_count":   len(qRes.Rows),
					"duration_ms": float64(time.Since(start).Microseconds()) / 1000.0,
				}
				if err != nil {
					meta["error"] = err.Error()
				}
				c.db.emitEvent(ctx, "store.sql.queried", meta)
			}
		}()
	}
	tokens := preTokens
	if tokens == nil {
		tokens, err = tokenizeSQL(query)
		if err != nil {
			return SQLQueryResult{}, err
		}
	}
	p := &sqlParser{tokens: tokens, args: args}
	first := strings.ToUpper(p.peek().val)

	switch first {
	case "EXPLAIN":
		return c.execExplain(ctx, p)
	case "SELECT":
		if fast := tryCompileFastSelect(tokens); fast != nil {
			slab, numRows, ferr := fast.execToSlab(ctx, c, args)
			if ferr != nil {
				return SQLQueryResult{}, ferr
			}
			nCols := len(fast.columns)
			var rows [][]any
			if numRows > 0 && nCols > 0 {
				rows = make([][]any, numRows)
				for i := 0; i < numRows; i++ {
					rows[i] = slab[i*nCols : (i+1)*nCols : (i+1)*nCols]
				}
			}
			tag := "SELECT"
			if observe {
				tag = fmt.Sprintf("SELECT %d", numRows)
			} else {
				tag = formatSelectTag(numRows)
			}
			return SQLQueryResult{
				Columns:    fast.columns,
				Rows:       rows,
				CommandTag: tag,
			}, nil
		}
		return c.execSelect(ctx, p)
	case "INSERT":
		_, qRes, err := c.execInsert(ctx, p)
		return qRes, err
	case "SHOW":
		// Support SHOW TABLES for introspection
		p.next()
		var rows [][]any
		_ = c.withReadScope(ctx, func(tx *Tx) error {
			names := make([]string, 0, len(tx.tables))
			for k := range tx.tables {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, name := range names {
				rows = append(rows, []any{name})
			}
			return nil
		})
		return SQLQueryResult{Columns: []string{"table_name"}, Rows: rows, CommandTag: "SHOW"}, nil
	default:
		res, err := c.execTokens(ctx, query, tokens, args)
		if err != nil {
			return SQLQueryResult{}, err
		}
		return SQLQueryResult{CommandTag: res.CommandTag}, nil
	}
}

func (c *rawgoSQLConn) execCreateTable(ctx context.Context, p *sqlParser) (SQLExecResult, error) {
	p.next() // CREATE
	if !p.matchKeyword("TABLE") {
		return SQLExecResult{}, errors.New("store/sql: expected TABLE after CREATE")
	}
	ifNotExists := false
	if p.matchKeyword("IF") {
		_ = p.matchKeyword("NOT")
		_ = p.matchKeyword("EXISTS")
		ifNotExists = true
	}
	tableName := p.next().val
	if tableName == "" {
		return SQLExecResult{}, errors.New("store/sql: missing table name in CREATE TABLE")
	}
	if !p.matchSymbol("(") {
		return SQLExecResult{}, errors.New("store/sql: expected '(' in CREATE TABLE")
	}

	var cols []ColumnDef
	for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
		colName := p.next().val
		upperCol := strings.ToUpper(colName)
		if upperCol == "PRIMARY" || upperCol == "UNIQUE" || upperCol == "CONSTRAINT" || upperCol == "FOREIGN" {
			// Skip table-level constraint clause until comma or closing paren
			depth := 0
			for p.peek().typ != sqlTokEOF {
				if p.peek().val == "(" {
					depth++
				} else if p.peek().val == ")" {
					if depth == 0 {
						break
					}
					depth--
				} else if p.peek().val == "," && depth == 0 {
					p.next()
					break
				}
				p.next()
			}
			continue
		}

		// Consume column type (e.g. TEXT, VARCHAR(255), INT, TIMESTAMP)
		if p.peek().typ == sqlTokIdent {
			p.next()
			if p.matchSymbol("(") {
				for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
					p.next()
				}
			}
		}

		col := ColumnDef{Name: colName}
		for p.peek().typ != sqlTokEOF && p.peek().val != "," && p.peek().val != ")" {
			if p.matchKeyword("PRIMARY") {
				_ = p.matchKeyword("KEY")
				col.Required = true
				col.Unique = true
				col.Index = true
			} else if p.matchKeyword("NOT") {
				if p.matchKeyword("NULL") {
					col.Required = true
				}
			} else if p.matchKeyword("NULL") {
				// nullable
			} else if p.matchKeyword("UNIQUE") {
				col.Unique = true
				col.Index = true
			} else if p.matchKeyword("INDEX") {
				col.Index = true
			} else if p.matchKeyword("DEFAULT") {
				val, err := p.parseValue()
				if err != nil {
					return SQLExecResult{}, err
				}
				col.Default = val
			} else {
				p.next()
			}
		}
		_ = p.matchSymbol(",")
		if col.Name != "id" {
			cols = append(cols, col)
		}
	}

	schema := TableSchema{Name: tableName, Columns: cols}
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		if ifNotExists {
			return tx.CreateTableIfNotExists(schema)
		}
		return tx.CreateTable(schema)
	})
	return SQLExecResult{CommandTag: "CREATE TABLE"}, err
}

func (c *rawgoSQLConn) execAlterTable(ctx context.Context, p *sqlParser) (SQLExecResult, error) {
	p.next() // ALTER
	if !p.matchKeyword("TABLE") {
		return SQLExecResult{}, errors.New("store/sql: expected TABLE after ALTER")
	}
	tableName := p.next().val
	if !p.matchKeyword("ADD") {
		return SQLExecResult{}, errors.New("store/sql: expected ADD in ALTER TABLE")
	}
	_ = p.matchKeyword("COLUMN")
	colName := p.next().val
	// Consume type
	if p.peek().typ == sqlTokIdent {
		p.next()
		if p.matchSymbol("(") {
			for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
				p.next()
			}
		}
	}
	col := ColumnDef{Name: colName}
	for p.peek().typ != sqlTokEOF && p.peek().val != ";" {
		if p.matchKeyword("NOT") && p.matchKeyword("NULL") {
			col.Required = true
		} else if p.matchKeyword("UNIQUE") {
			col.Unique = true
			col.Index = true
		} else if p.matchKeyword("INDEX") {
			col.Index = true
		} else if p.matchKeyword("DEFAULT") {
			v, err := p.parseValue()
			if err != nil {
				return SQLExecResult{}, err
			}
			col.Default = v
		} else {
			p.next()
		}
	}
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		return tx.AlterTableAddColumn(tableName, col)
	})
	return SQLExecResult{CommandTag: "ALTER TABLE"}, err
}

func (c *rawgoSQLConn) execDropTable(ctx context.Context, p *sqlParser) (SQLExecResult, error) {
	p.next() // DROP
	if !p.matchKeyword("TABLE") {
		return SQLExecResult{}, errors.New("store/sql: expected TABLE after DROP")
	}
	ifExists := false
	if p.matchKeyword("IF") {
		_ = p.matchKeyword("EXISTS")
		ifExists = true
	}
	tableName := p.next().val
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		if ifExists && !tx.HasTable(tableName) {
			return nil
		}
		return tx.DropTable(tableName)
	})
	return SQLExecResult{CommandTag: "DROP TABLE"}, err
}

func (c *rawgoSQLConn) execInsert(ctx context.Context, p *sqlParser) (SQLExecResult, SQLQueryResult, error) {
	p.next() // INSERT
	if !p.matchKeyword("INTO") {
		return SQLExecResult{}, SQLQueryResult{}, errors.New("store/sql: expected INTO after INSERT")
	}
	tableName := p.next().val

	var colNames []string
	if p.matchSymbol("(") {
		for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
			colNames = append(colNames, p.next().val)
			_ = p.matchSymbol(",")
		}
	}
	if !p.matchKeyword("VALUES") {
		return SQLExecResult{}, SQLQueryResult{}, errors.New("store/sql: expected VALUES in INSERT")
	}

	var recordsToInsert []Record
	for p.peek().typ != sqlTokEOF {
		if !p.matchSymbol("(") {
			break
		}
		var vals []any
		for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
			v, err := p.parseValue()
			if err != nil {
				return SQLExecResult{}, SQLQueryResult{}, err
			}
			vals = append(vals, v)
			_ = p.matchSymbol(",")
		}
		rec := make(Record)
		for i, col := range colNames {
			if i < len(vals) {
				rec[col] = vals[i]
			}
		}
		if strings.TrimSpace(rec.String("id")) == "" {
			rec["id"] = newModelID(singularSnake(tableName))
		}
		recordsToInsert = append(recordsToInsert, rec)
		if !p.matchSymbol(",") {
			break
		}
	}

	var returningCols []string
	if p.matchKeyword("RETURNING") {
		for p.peek().typ != sqlTokEOF && p.peek().val != ";" {
			if p.matchSymbol("*") {
				returningCols = append(returningCols, "*")
			} else {
				returningCols = append(returningCols, p.next().val)
			}
			_ = p.matchSymbol(",")
		}
	}

	var inserted []Record
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		for _, r := range recordsToInsert {
			ins, ierr := tx.Insert(tableName, r)
			if ierr != nil {
				return ierr
			}
			inserted = append(inserted, ins)
		}
		return nil
	})
	if err != nil {
		return SQLExecResult{}, SQLQueryResult{}, err
	}

	lastID := ""
	if len(inserted) > 0 {
		lastID = inserted[len(inserted)-1].String("id")
	}
	execRes := SQLExecResult{
		CommandTag:   fmt.Sprintf("INSERT 0 %d", len(inserted)),
		RowsAffected: int64(len(inserted)),
		LastInsertID: lastID,
	}

	var qRes SQLQueryResult
	if len(returningCols) > 0 && len(inserted) > 0 {
		if len(returningCols) == 1 && returningCols[0] == "*" {
			returningCols = sortedRecordKeys(inserted[0])
		}
		qRes.Columns = returningCols
		qRes.CommandTag = execRes.CommandTag
		for _, ins := range inserted {
			row := make([]any, len(returningCols))
			for i, col := range returningCols {
				row[i] = ins[col]
			}
			qRes.Rows = append(qRes.Rows, row)
		}
	}
	return execRes, qRes, nil
}

func (c *rawgoSQLConn) execUpdate(ctx context.Context, p *sqlParser) (SQLExecResult, error) {
	p.next() // UPDATE
	tableName := p.next().val
	if !p.matchKeyword("SET") {
		return SQLExecResult{}, errors.New("store/sql: expected SET in UPDATE")
	}

	patch := make(map[string]any)
	for p.peek().typ != sqlTokEOF && !strings.EqualFold(p.peek().val, "WHERE") && p.peek().val != ";" {
		col := p.next().val
		if !p.matchSymbol("=") {
			return SQLExecResult{}, fmt.Errorf("store/sql: expected '=' after column %q in UPDATE", col)
		}
		val, err := p.parseValue()
		if err != nil {
			return SQLExecResult{}, err
		}
		patch[col] = val
		if !p.matchSymbol(",") {
			break
		}
	}

	var whereFn func(Record) bool
	if p.matchKeyword("WHERE") {
		var err error
		whereFn, err = p.parseWherePredicate()
		if err != nil {
			return SQLExecResult{}, err
		}
	}

	var affected int64
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		recs, ferr := tx.Find(tableName, whereFn, nil, 0)
		if ferr != nil {
			return ferr
		}
		for _, r := range recs {
			if _, uerr := tx.Update(tableName, r.String("id"), patch); uerr != nil {
				return uerr
			}
			affected++
		}
		return nil
	})
	return SQLExecResult{
		CommandTag:   fmt.Sprintf("UPDATE %d", affected),
		RowsAffected: affected,
	}, err
}

func (c *rawgoSQLConn) execDelete(ctx context.Context, p *sqlParser) (SQLExecResult, error) {
	p.next() // DELETE
	_ = p.matchKeyword("FROM")
	tableName := p.next().val

	var whereFn func(Record) bool
	if p.matchKeyword("WHERE") {
		var err error
		whereFn, err = p.parseWherePredicate()
		if err != nil {
			return SQLExecResult{}, err
		}
	}

	var affected int64
	err := c.withWriteScope(ctx, func(tx *Tx) error {
		recs, ferr := tx.Find(tableName, whereFn, nil, 0)
		if ferr != nil {
			return ferr
		}
		for _, r := range recs {
			if derr := tx.Delete(tableName, r.String("id")); derr != nil {
				return derr
			}
			affected++
		}
		return nil
	})
	return SQLExecResult{
		CommandTag:   fmt.Sprintf("DELETE %d", affected),
		RowsAffected: affected,
	}, err
}

type sqlSelectItem struct {
	isStar  bool
	aggFunc string // COUNT, SUM, AVG, MIN, MAX
	exprCol string
	alias   string
	literal any
	hasLit  bool
}

type sqlJoinSpec struct {
	joinType   string // INNER, LEFT
	table      string
	alias      string
	leftField  string
	rightField string
}

type sqlOrderSpec struct {
	col  string
	desc bool
}

func (c *rawgoSQLConn) execSelect(ctx context.Context, p *sqlParser) (SQLQueryResult, error) {
	p.next() // SELECT
	distinct := p.matchKeyword("DISTINCT")

	var items []sqlSelectItem
	for p.peek().typ != sqlTokEOF && !strings.EqualFold(p.peek().val, "FROM") && p.peek().val != ";" {
		if p.matchSymbol("*") {
			items = append(items, sqlSelectItem{isStar: true, alias: "*"})
		} else if p.peek().typ == sqlTokNumber || p.peek().typ == sqlTokString {
			lit, err := p.parseValue()
			if err != nil {
				return SQLQueryResult{}, err
			}
			alias := fmt.Sprint(lit)
			if p.matchKeyword("AS") {
				alias = p.next().val
			}
			items = append(items, sqlSelectItem{literal: lit, hasLit: true, alias: alias})
		} else {
			ident := p.next().val
			upper := strings.ToUpper(ident)
			if (upper == "COUNT" || upper == "SUM" || upper == "AVG" || upper == "MIN" || upper == "MAX") && p.matchSymbol("(") {
				arg := "*"
				if !p.matchSymbol("*") {
					arg = p.next().val
				}
				_ = p.matchSymbol(")")
				alias := strings.ToLower(upper)
				if p.matchKeyword("AS") {
					alias = p.next().val
				} else if p.peek().typ == sqlTokIdent && !isSelectClauseKeyword(p.peek().val) {
					alias = p.next().val
				}
				items = append(items, sqlSelectItem{aggFunc: upper, exprCol: arg, alias: alias})
			} else {
				alias := bareColumnName(ident)
				if p.matchKeyword("AS") {
					alias = p.next().val
				} else if p.peek().typ == sqlTokIdent && !isSelectClauseKeyword(p.peek().val) {
					alias = p.next().val
				}
				items = append(items, sqlSelectItem{exprCol: ident, alias: alias})
			}
		}
		if !p.matchSymbol(",") {
			break
		}
	}

	// Handle table-less SELECT (e.g. SELECT 1)
	if !p.matchKeyword("FROM") {
		cols := make([]string, len(items))
		row := make([]any, len(items))
		for i, it := range items {
			cols[i] = it.alias
			row[i] = it.literal
		}
		return SQLQueryResult{
			Columns:    cols,
			Rows:       [][]any{row},
			CommandTag: "SELECT 1",
		}, nil
	}

	baseTable := p.next().val
	baseAlias := baseTable
	if p.matchKeyword("AS") {
		baseAlias = p.next().val
	} else if p.peek().typ == sqlTokIdent && !isSelectClauseKeyword(p.peek().val) {
		baseAlias = p.next().val
	}

	var joins []sqlJoinSpec
	for p.peek().typ != sqlTokEOF {
		joinType := ""
		if p.matchKeyword("INNER") {
			_ = p.matchKeyword("JOIN")
			joinType = "INNER"
		} else if p.matchKeyword("LEFT") {
			_ = p.matchKeyword("OUTER")
			_ = p.matchKeyword("JOIN")
			joinType = "LEFT"
		} else if p.matchKeyword("JOIN") {
			joinType = "INNER"
		}
		if joinType == "" {
			break
		}
		jTable := p.next().val
		jAlias := jTable
		if p.matchKeyword("AS") {
			jAlias = p.next().val
		} else if p.peek().typ == sqlTokIdent && !strings.EqualFold(p.peek().val, "ON") && !isSelectClauseKeyword(p.peek().val) {
			jAlias = p.next().val
		}
		_ = p.matchKeyword("ON")
		leftField := p.next().val
		_ = p.matchSymbol("=")
		rightField := p.next().val
		joins = append(joins, sqlJoinSpec{
			joinType:   joinType,
			table:      jTable,
			alias:      jAlias,
			leftField:  leftField,
			rightField: rightField,
		})
	}

	var whereFn func(Record) bool
	if p.matchKeyword("WHERE") {
		var err error
		whereFn, err = p.parseWherePredicate()
		if err != nil {
			return SQLQueryResult{}, err
		}
	}

	var groupByCols []string
	if p.matchKeyword("GROUP") && p.matchKeyword("BY") {
		for p.peek().typ != sqlTokEOF && !isSelectClauseKeyword(p.peek().val) && p.peek().val != ";" {
			groupByCols = append(groupByCols, p.next().val)
			if !p.matchSymbol(",") {
				break
			}
		}
	}

	var havingFn func(Record) bool
	if p.matchKeyword("HAVING") {
		var err error
		havingFn, err = p.parseWherePredicate()
		if err != nil {
			return SQLQueryResult{}, err
		}
	}

	var orderSpecs []sqlOrderSpec
	if p.matchKeyword("ORDER") && p.matchKeyword("BY") {
		for p.peek().typ != sqlTokEOF && !isSelectClauseKeyword(p.peek().val) && p.peek().val != ";" {
			col := p.next().val
			desc := false
			if p.matchKeyword("DESC") {
				desc = true
			} else {
				_ = p.matchKeyword("ASC")
			}
			orderSpecs = append(orderSpecs, sqlOrderSpec{col: col, desc: desc})
			if !p.matchSymbol(",") {
				break
			}
		}
	}

	limit := 0
	if p.matchKeyword("LIMIT") {
		v, err := p.parseValue()
		if err != nil {
			return SQLQueryResult{}, err
		}
		limit = intFromAny(v)
	}

	offset := 0
	if p.matchKeyword("OFFSET") {
		v, err := p.parseValue()
		if err != nil {
			return SQLQueryResult{}, err
		}
		offset = intFromAny(v)
	}

	var joinedRows []Record
	err := c.withReadScope(ctx, func(tx *Tx) error {
		baseRecs, ferr := tx.Find(baseTable, nil, nil, 0)
		if ferr != nil {
			return ferr
		}
		current := make([]Record, 0, len(baseRecs))
		for _, r := range baseRecs {
			row := make(Record, len(r)*2)
			for k, v := range r {
				row[k] = v
				row[baseTable+"."+k] = v
				row[baseAlias+"."+k] = v
			}
			current = append(current, row)
		}

		for _, j := range joins {
			jRecs, jerr := tx.Find(j.table, nil, nil, 0)
			if jerr != nil {
				return jerr
			}
			var nextRows []Record
			for _, leftRow := range current {
				matchedAny := false
				for _, rightRec := range jRecs {
					combined := leftRow.Clone()
					for k, v := range rightRec {
						if _, exists := combined[k]; !exists {
							combined[k] = v
						}
						combined[j.table+"."+k] = v
						combined[j.alias+"."+k] = v
					}
					if resolveRecordValue(combined, j.leftField) != nil &&
						fmt.Sprint(resolveRecordValue(combined, j.leftField)) == fmt.Sprint(resolveRecordValue(combined, j.rightField)) {
						matchedAny = true
						nextRows = append(nextRows, combined)
					}
				}
				if !matchedAny && j.joinType == "LEFT" {
					nextRows = append(nextRows, leftRow)
				}
			}
			current = nextRows
		}

		for _, row := range current {
			if whereFn == nil || whereFn(row) {
				joinedRows = append(joinedRows, row)
			}
		}
		return nil
	})
	if err != nil {
		return SQLQueryResult{}, err
	}

	hasAgg := false
	for _, it := range items {
		if it.aggFunc != "" {
			hasAgg = true
			break
		}
	}

	var projectedRecords []Record
	var outColumns []string

	if hasAgg || len(groupByCols) > 0 {
		type groupBucket struct {
			key  string
			rows []Record
		}
		var buckets []*groupBucket
		bucketMap := make(map[string]*groupBucket)

		if len(groupByCols) == 0 {
			buckets = append(buckets, &groupBucket{key: "__all__", rows: joinedRows})
		} else {
			for _, r := range joinedRows {
				var parts []string
				for _, gCol := range groupByCols {
					parts = append(parts, fmt.Sprint(resolveRecordValue(r, gCol)))
				}
				gKey := strings.Join(parts, "\x00")
				b, ok := bucketMap[gKey]
				if !ok {
					b = &groupBucket{key: gKey}
					bucketMap[gKey] = b
					buckets = append(buckets, b)
				}
				b.rows = append(b.rows, r)
			}
		}

		for _, it := range items {
			outColumns = append(outColumns, it.alias)
		}

		for _, b := range buckets {
			aggRec := make(Record)
			if len(b.rows) > 0 {
				for k, v := range b.rows[0] {
					aggRec[k] = v
				}
			}
			for _, it := range items {
				if it.aggFunc != "" {
					val := computeAggregate(it.aggFunc, it.exprCol, b.rows)
					aggRec[it.alias] = val
					aggRec[it.aggFunc+"("+it.exprCol+")"] = val
				} else if it.hasLit {
					aggRec[it.alias] = it.literal
				} else {
					aggRec[it.alias] = resolveRecordValue(aggRec, it.exprCol)
				}
			}
			if havingFn == nil || havingFn(aggRec) {
				projectedRecords = append(projectedRecords, aggRec)
			}
		}
	} else {
		// Expand * if requested
		expandedItems := make([]sqlSelectItem, 0, len(items))
		for _, it := range items {
			if it.isStar {
				if len(joinedRows) > 0 {
					for _, k := range sortedBaseRecordKeys(joinedRows[0]) {
						expandedItems = append(expandedItems, sqlSelectItem{exprCol: k, alias: k})
					}
				}
			} else {
				expandedItems = append(expandedItems, it)
			}
		}
		items = expandedItems
		for _, it := range items {
			outColumns = append(outColumns, it.alias)
		}
		for _, r := range joinedRows {
			proj := r.Clone()
			for _, it := range items {
				if it.hasLit {
					proj[it.alias] = it.literal
				} else {
					proj[it.alias] = resolveRecordValue(r, it.exprCol)
				}
			}
			projectedRecords = append(projectedRecords, proj)
		}
	}

	if len(orderSpecs) > 0 {
		sort.SliceStable(projectedRecords, func(i, j int) bool {
			for _, spec := range orderSpecs {
				vi := resolveRecordValue(projectedRecords[i], spec.col)
				vj := resolveRecordValue(projectedRecords[j], spec.col)
				if fmt.Sprint(vi) == fmt.Sprint(vj) {
					continue
				}
				less := evaluateComparison(vi, "<", vj)
				if spec.desc {
					return !less
				}
				return less
			}
			return false
		})
	}

	var resultRows [][]any
	seenDistinct := make(map[string]bool)
	for _, r := range projectedRecords {
		row := make([]any, len(items))
		var keyParts []string
		for i, it := range items {
			val := r[it.alias]
			row[i] = val
			if distinct {
				keyParts = append(keyParts, fmt.Sprint(val))
			}
		}
		if distinct {
			dKey := strings.Join(keyParts, "\x00")
			if seenDistinct[dKey] {
				continue
			}
			seenDistinct[dKey] = true
		}
		resultRows = append(resultRows, row)
	}

	if offset > 0 {
		if offset >= len(resultRows) {
			resultRows = nil
		} else {
			resultRows = resultRows[offset:]
		}
	}
	if limit > 0 && len(resultRows) > limit {
		resultRows = resultRows[:limit]
	}

	return SQLQueryResult{
		Columns:    outColumns,
		Rows:       resultRows,
		CommandTag: fmt.Sprintf("SELECT %d", len(resultRows)),
	}, nil
}

func (p *sqlParser) parseWherePredicate() (func(Record) bool, error) {
	return p.parseOrExpr()
}

func (p *sqlParser) parseOrExpr() (func(Record) bool, error) {
	left, err := p.parseAndExpr()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("OR") {
		right, err := p.parseAndExpr()
		if err != nil {
			return nil, err
		}
		lFn, rFn := left, right
		left = func(r Record) bool { return lFn(r) || rFn(r) }
	}
	return left, nil
}

func (p *sqlParser) parseAndExpr() (func(Record) bool, error) {
	left, err := p.parsePrimaryPredicate()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("AND") {
		right, err := p.parsePrimaryPredicate()
		if err != nil {
			return nil, err
		}
		lFn, rFn := left, right
		left = func(r Record) bool { return lFn(r) && rFn(r) }
	}
	return left, nil
}

func (p *sqlParser) parsePrimaryPredicate() (func(Record) bool, error) {
	if p.matchSymbol("(") {
		inner, err := p.parseOrExpr()
		if err != nil {
			return nil, err
		}
		_ = p.matchSymbol(")")
		return inner, nil
	}

	col := p.next().val
	// Support aggregate in HAVING e.g. COUNT(*) > 1
	if (strings.EqualFold(col, "COUNT") || strings.EqualFold(col, "SUM") || strings.EqualFold(col, "AVG") || strings.EqualFold(col, "MIN") || strings.EqualFold(col, "MAX")) && p.matchSymbol("(") {
		arg := "*"
		if !p.matchSymbol("*") {
			arg = p.next().val
		}
		_ = p.matchSymbol(")")
		col = strings.ToUpper(col) + "(" + arg + ")"
	}

	if p.matchKeyword("IS") {
		isNot := p.matchKeyword("NOT")
		_ = p.matchKeyword("NULL")
		op := "IS NULL"
		if isNot {
			op = "IS NOT NULL"
		}
		return func(r Record) bool {
			return evaluateComparison(resolveRecordValue(r, col), op, nil)
		}, nil
	}

	isNot := p.matchKeyword("NOT")
	if p.matchKeyword("IN") {
		if !p.matchSymbol("(") {
			return nil, errors.New("store/sql: expected '(' after IN")
		}
		var vals []any
		for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
			v, err := p.parseValue()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			_ = p.matchSymbol(",")
		}
		op := "IN"
		if isNot {
			op = "NOT IN"
		}
		return func(r Record) bool {
			return evaluateComparison(resolveRecordValue(r, col), op, vals)
		}, nil
	}

	if p.matchKeyword("LIKE") || p.matchKeyword("ILIKE") {
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		return func(r Record) bool {
			matched := evaluateComparison(resolveRecordValue(r, col), "LIKE", val)
			if isNot {
				return !matched
			}
			return matched
		}, nil
	}

	opTok := p.next()
	val, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	return func(r Record) bool {
		return evaluateComparison(resolveRecordValue(r, col), opTok.val, val)
	}, nil
}

func computeAggregate(agg, col string, rows []Record) any {
	switch agg {
	case "COUNT":
		if col == "*" {
			return int64(len(rows))
		}
		var cnt int64
		for _, r := range rows {
			if v := resolveRecordValue(r, col); v != nil && fmt.Sprint(v) != "" {
				cnt++
			}
		}
		return cnt
	case "SUM", "AVG":
		var sum float64
		var count int
		for _, r := range rows {
			v := resolveRecordValue(r, col)
			if f, err := strconv.ParseFloat(fmt.Sprint(v), 64); err == nil {
				sum += f
				count++
			}
		}
		if agg == "AVG" {
			if count == 0 {
				return 0.0
			}
			return sum / float64(count)
		}
		if sum == float64(int64(sum)) {
			return int64(sum)
		}
		return sum
	case "MIN", "MAX":
		var best any
		for _, r := range rows {
			v := resolveRecordValue(r, col)
			if v == nil {
				continue
			}
			if best == nil {
				best = v
				continue
			}
			op := "<"
			if agg == "MAX" {
				op = ">"
			}
			if evaluateComparison(v, op, best) {
				best = v
			}
		}
		return best
	default:
		return nil
	}
}

func resolveRecordValue(r Record, col string) any {
	if v, ok := r[col]; ok {
		return v
	}
	bare := bareColumnName(col)
	if v, ok := r[bare]; ok {
		return v
	}
	for k, v := range r {
		if strings.EqualFold(k, col) || strings.EqualFold(k, bare) {
			return v
		}
	}
	return nil
}

func bareColumnName(col string) string {
	if idx := strings.LastIndexByte(col, '.'); idx != -1 {
		return col[idx+1:]
	}
	return col
}

func isSelectClauseKeyword(s string) bool {
	switch strings.ToUpper(s) {
	case "FROM", "WHERE", "JOIN", "INNER", "LEFT", "ON", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "AS":
		return true
	default:
		return false
	}
}

func sortedRecordKeys(r Record) []string {
	keys := make([]string, 0, len(r))
	for k := range r {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedBaseRecordKeys(r Record) []string {
	keys := make([]string, 0, len(r))
	for k := range r {
		if !strings.Contains(k, ".") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func formatSelectTag(n int) string {
	switch n {
	case 0:
		return "SELECT 0"
	case 1:
		return "SELECT 1"
	case 20:
		return "SELECT 20"
	default:
		var b [24]byte
		out := append(b[:0], "SELECT "...)
		out = strconv.AppendInt(out, int64(n), 10)
		return string(out)
	}
}

type sqlFastVal struct {
	paramIdx int // 1-based; 0 means literal
	lit      any
}

func (v sqlFastVal) eval(args []any) (any, error) {
	if v.paramIdx <= 0 {
		return v.lit, nil
	}
	idx := v.paramIdx - 1
	if idx < 0 || idx >= len(args) {
		return nil, fmt.Errorf("store/sql: missing parameter $%d (have %d args)", v.paramIdx, len(args))
	}
	return args[idx], nil
}

type sqlFastProjItem struct {
	exprCol string
	bareCol string
	literal any
	hasLit  bool
}

type sqlFastOrderItem struct {
	exprCol  string
	bareCol  string
	desc     bool
	hasConst bool
}

type sqlFastWhereKind uint8

const (
	fastWhereAnd sqlFastWhereKind = iota + 1
	fastWhereOr
	fastWhereCmp
	fastWhereIn
)

type sqlFastWhereNode struct {
	kind    sqlFastWhereKind
	left    *sqlFastWhereNode
	right   *sqlFastWhereNode
	exprCol string
	bareCol string
	op      string
	negate  bool
	val     sqlFastVal
	inVals  []sqlFastVal
}

type sqlFastEqSpec struct {
	bareCol string
	val     sqlFastVal
}

type sqlFastSelectPlan struct {
	baseTable  string
	baseAlias  string
	columns    []string
	items      []sqlFastProjItem
	whereRoot  *sqlFastWhereNode
	topEqs     []sqlFastEqSpec
	orderSpecs []sqlFastOrderItem
	hasLimit   bool
	limitVal   sqlFastVal
	hasOffset  bool
	offsetVal  sqlFastVal
}

func parseFastVal(p *sqlParser) (sqlFastVal, bool) {
	tok := p.next()
	switch tok.typ {
	case sqlTokParam:
		if tok.param <= 0 {
			return sqlFastVal{}, false
		}
		return sqlFastVal{paramIdx: tok.param}, true
	case sqlTokString:
		return sqlFastVal{lit: tok.val}, true
	case sqlTokNumber:
		if strings.Contains(tok.val, ".") {
			fv, err := strconv.ParseFloat(tok.val, 64)
			if err != nil {
				return sqlFastVal{}, false
			}
			return sqlFastVal{lit: fv}, true
		}
		iv, err := strconv.Atoi(tok.val)
		if err != nil {
			return sqlFastVal{}, false
		}
		return sqlFastVal{lit: iv}, true
	case sqlTokIdent:
		switch strings.ToUpper(tok.val) {
		case "NULL":
			return sqlFastVal{lit: nil}, true
		case "TRUE":
			return sqlFastVal{lit: true}, true
		case "FALSE":
			return sqlFastVal{lit: false}, true
		default:
			return sqlFastVal{lit: tok.val}, true
		}
	default:
		return sqlFastVal{}, false
	}
}

func parseFastPrimaryWhere(p *sqlParser) (*sqlFastWhereNode, bool) {
	if p.matchSymbol("(") {
		inner, ok := parseFastOrWhere(p)
		if !ok || !p.matchSymbol(")") {
			return nil, false
		}
		return inner, true
	}
	colTok := p.next()
	if colTok.typ != sqlTokIdent || colTok.val == "" {
		return nil, false
	}
	col := colTok.val
	if p.peek().typ == sqlTokSymbol && p.peek().val == "(" {
		// Aggregate in WHERE/HAVING -> fall back to general executor
		return nil, false
	}
	bare := bareColumnName(col)

	if p.matchKeyword("IS") {
		isNot := p.matchKeyword("NOT")
		if !p.matchKeyword("NULL") {
			return nil, false
		}
		op := "IS NULL"
		if isNot {
			op = "IS NOT NULL"
		}
		return &sqlFastWhereNode{
			kind:    fastWhereCmp,
			exprCol: col,
			bareCol: bare,
			op:      op,
		}, true
	}

	isNot := p.matchKeyword("NOT")
	if p.matchKeyword("IN") {
		if !p.matchSymbol("(") {
			return nil, false
		}
		var vals []sqlFastVal
		for p.peek().typ != sqlTokEOF && !p.matchSymbol(")") {
			fv, ok := parseFastVal(p)
			if !ok {
				return nil, false
			}
			vals = append(vals, fv)
			_ = p.matchSymbol(",")
		}
		op := "IN"
		if isNot {
			op = "NOT IN"
		}
		return &sqlFastWhereNode{
			kind:    fastWhereIn,
			exprCol: col,
			bareCol: bare,
			op:      op,
			inVals:  vals,
		}, true
	}

	if p.matchKeyword("LIKE") || p.matchKeyword("ILIKE") {
		fv, ok := parseFastVal(p)
		if !ok {
			return nil, false
		}
		return &sqlFastWhereNode{
			kind:    fastWhereCmp,
			exprCol: col,
			bareCol: bare,
			op:      "LIKE",
			negate:  isNot,
			val:     fv,
		}, true
	}
	if isNot {
		return nil, false
	}

	opTok := p.next()
	if opTok.typ != sqlTokSymbol {
		return nil, false
	}
	fv, ok := parseFastVal(p)
	if !ok {
		return nil, false
	}
	return &sqlFastWhereNode{
		kind:    fastWhereCmp,
		exprCol: col,
		bareCol: bare,
		op:      opTok.val,
		val:     fv,
	}, true
}

func parseFastAndWhere(p *sqlParser) (*sqlFastWhereNode, bool) {
	left, ok := parseFastPrimaryWhere(p)
	if !ok {
		return nil, false
	}
	for p.matchKeyword("AND") {
		right, okR := parseFastPrimaryWhere(p)
		if !okR {
			return nil, false
		}
		left = &sqlFastWhereNode{kind: fastWhereAnd, left: left, right: right}
	}
	return left, true
}

func parseFastOrWhere(p *sqlParser) (*sqlFastWhereNode, bool) {
	left, ok := parseFastAndWhere(p)
	if !ok {
		return nil, false
	}
	for p.matchKeyword("OR") {
		right, okR := parseFastAndWhere(p)
		if !okR {
			return nil, false
		}
		left = &sqlFastWhereNode{kind: fastWhereOr, left: left, right: right}
	}
	return left, true
}

func hasValidSingleTableQualifier(col, baseTable, baseAlias string) bool {
	dot := strings.IndexByte(col, '.')
	if dot == -1 {
		return true
	}
	if dot == 0 || dot == len(col)-1 || strings.LastIndexByte(col, '.') != dot {
		return false
	}
	prefix := col[:dot]
	return strings.EqualFold(prefix, baseTable) || strings.EqualFold(prefix, baseAlias)
}

func validateFastWhereQualifiers(node *sqlFastWhereNode, baseTable, baseAlias string) bool {
	if node == nil {
		return true
	}
	if node.kind == fastWhereAnd || node.kind == fastWhereOr {
		return validateFastWhereQualifiers(node.left, baseTable, baseAlias) &&
			validateFastWhereQualifiers(node.right, baseTable, baseAlias)
	}
	return hasValidSingleTableQualifier(node.exprCol, baseTable, baseAlias)
}

func collectTopLevelEqs(node *sqlFastWhereNode, dst []sqlFastEqSpec) []sqlFastEqSpec {
	if node == nil {
		return dst
	}
	if node.kind == fastWhereAnd {
		dst = collectTopLevelEqs(node.left, dst)
		return collectTopLevelEqs(node.right, dst)
	}
	if node.kind == fastWhereCmp && (node.op == "=" || node.op == "==") && !node.negate {
		dst = append(dst, sqlFastEqSpec{bareCol: node.bareCol, val: node.val})
	}
	return dst
}

func tryCompileFastSelect(tokens []sqlToken) *sqlFastSelectPlan {
	p := &sqlParser{tokens: tokens}
	if !p.matchKeyword("SELECT") {
		return nil
	}
	if p.matchKeyword("DISTINCT") {
		return nil
	}

	var items []sqlFastProjItem
	var cols []string
	for p.peek().typ != sqlTokEOF && !strings.EqualFold(p.peek().val, "FROM") && p.peek().val != ";" {
		if p.peek().typ == sqlTokSymbol && p.peek().val == "*" {
			return nil
		}
		if p.peek().typ == sqlTokNumber || p.peek().typ == sqlTokString {
			fv, ok := parseFastVal(p)
			if !ok || fv.paramIdx > 0 {
				return nil
			}
			alias := fmt.Sprint(fv.lit)
			if p.matchKeyword("AS") {
				alias = p.next().val
			}
			items = append(items, sqlFastProjItem{literal: fv.lit, hasLit: true})
			cols = append(cols, alias)
		} else if p.peek().typ == sqlTokIdent {
			ident := p.next().val
			if p.peek().typ == sqlTokSymbol && p.peek().val == "(" {
				// Aggregate function -> fall back to general executor
				return nil
			}
			bare := bareColumnName(ident)
			alias := bare
			if p.matchKeyword("AS") {
				alias = p.next().val
			} else if p.peek().typ == sqlTokIdent && !isSelectClauseKeyword(p.peek().val) {
				alias = p.next().val
			}
			items = append(items, sqlFastProjItem{exprCol: ident, bareCol: bare})
			cols = append(cols, alias)
		} else {
			return nil
		}
		if !p.matchSymbol(",") {
			break
		}
	}
	if len(items) == 0 || !p.matchKeyword("FROM") {
		return nil
	}

	baseTable := p.next().val
	if baseTable == "" {
		return nil
	}
	baseAlias := baseTable
	if p.matchKeyword("AS") {
		baseAlias = p.next().val
	} else if p.peek().typ == sqlTokIdent && !isSelectClauseKeyword(p.peek().val) {
		baseAlias = p.next().val
	}

	// Reject JOINs for fast single-table plan
	nextUpper := strings.ToUpper(p.peek().val)
	if nextUpper == "JOIN" || nextUpper == "INNER" || nextUpper == "LEFT" {
		return nil
	}

	aliasMap := make(map[string]sqlFastProjItem, len(items))
	for i := range items {
		if !items[i].hasLit && !hasValidSingleTableQualifier(items[i].exprCol, baseTable, baseAlias) {
			return nil
		}
		if cols[i] != "" {
			aliasMap[strings.ToLower(cols[i])] = items[i]
		}
	}

	plan := &sqlFastSelectPlan{
		baseTable: baseTable,
		baseAlias: baseAlias,
		columns:   cols,
		items:     items,
	}

	if p.matchKeyword("WHERE") {
		wRoot, ok := parseFastOrWhere(p)
		if !ok || !validateFastWhereQualifiers(wRoot, baseTable, baseAlias) {
			return nil
		}
		plan.whereRoot = wRoot
		plan.topEqs = collectTopLevelEqs(wRoot, nil)
	}

	if strings.EqualFold(p.peek().val, "GROUP") || strings.EqualFold(p.peek().val, "HAVING") {
		return nil
	}

	if p.matchKeyword("ORDER") {
		if !p.matchKeyword("BY") {
			return nil
		}
		for p.peek().typ != sqlTokEOF && !isSelectClauseKeyword(p.peek().val) && p.peek().val != ";" {
			col := p.next().val
			if col == "" || !hasValidSingleTableQualifier(col, baseTable, baseAlias) {
				return nil
			}
			desc := false
			if p.matchKeyword("DESC") {
				desc = true
			} else {
				_ = p.matchKeyword("ASC")
			}
			ordItem := sqlFastOrderItem{
				exprCol: col,
				bareCol: bareColumnName(col),
				desc:    desc,
			}
			if !strings.Contains(col, ".") {
				if projIt, okAlias := aliasMap[strings.ToLower(col)]; okAlias {
					if projIt.hasLit {
						ordItem.hasConst = true
					} else {
						ordItem.exprCol = projIt.exprCol
						ordItem.bareCol = projIt.bareCol
					}
				}
			}
			plan.orderSpecs = append(plan.orderSpecs, ordItem)
			if !p.matchSymbol(",") {
				break
			}
		}
	}

	if p.matchKeyword("LIMIT") {
		lv, ok := parseFastVal(p)
		if !ok {
			return nil
		}
		plan.hasLimit = true
		plan.limitVal = lv
	}

	if p.matchKeyword("OFFSET") {
		ov, ok := parseFastVal(p)
		if !ok {
			return nil
		}
		plan.hasOffset = true
		plan.offsetVal = ov
	}

	_ = p.matchSymbol(";")
	if p.peek().typ != sqlTokEOF {
		return nil
	}
	return plan
}

func resolveFastCol(r Record, exprCol, bareCol string) any {
	if v, ok := r[bareCol]; ok {
		return v
	}
	if exprCol != bareCol {
		if v, ok := r[exprCol]; ok {
			return v
		}
	}
	for k, v := range r {
		if strings.EqualFold(k, bareCol) || strings.EqualFold(k, exprCol) {
			return v
		}
	}
	return nil
}

func (n *sqlFastWhereNode) eval(r Record, args []any) (bool, error) {
	switch n.kind {
	case fastWhereAnd:
		okL, err := n.left.eval(r, args)
		if err != nil || !okL {
			return false, err
		}
		return n.right.eval(r, args)
	case fastWhereOr:
		okL, err := n.left.eval(r, args)
		if err != nil {
			return false, err
		}
		if okL {
			return true, nil
		}
		return n.right.eval(r, args)
	case fastWhereIn:
		vals := make([]any, len(n.inVals))
		for i := range n.inVals {
			v, err := n.inVals[i].eval(args)
			if err != nil {
				return false, err
			}
			vals[i] = v
		}
		return evaluateComparison(resolveFastCol(r, n.exprCol, n.bareCol), n.op, vals), nil
	case fastWhereCmp:
		actual := resolveFastCol(r, n.exprCol, n.bareCol)
		if n.op == "IS NULL" {
			return isExplicitNullValue(actual), nil
		}
		if n.op == "IS NOT NULL" {
			return !isExplicitNullValue(actual), nil
		}
		expected, err := n.val.eval(args)
		if err != nil {
			return false, err
		}
		matched := evaluateComparison(actual, n.op, expected)
		if n.negate {
			return !matched, nil
		}
		return matched, nil
	default:
		return false, nil
	}
}

func exactIndexKeyFromVal(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	switch tv := v.(type) {
	case string:
		if strings.IndexByte(tv, '.') != -1 {
			// Avoid missing numeric coercion like "100.0" vs 100
			if _, err := strconv.ParseFloat(strings.TrimSpace(tv), 64); err == nil {
				return "", false
			}
		}
		return tv, true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case uint64:
		return strconv.FormatUint(tv, 10), true
	case uint:
		return strconv.FormatUint(uint64(tv), 10), true
	default:
		return "", false
	}
}

func compareSQLOrderValues(vi, vj any) int {
	if si, okI := vi.(string); okI {
		if sj, okJ := vj.(string); okJ && (!looksPossiblyNumericString(si) || !looksPossiblyNumericString(sj)) {
			if si < sj {
				return -1
			}
			if si > sj {
				return 1
			}
			return 0
		}
	}
	if ii, okI := tryExactSignedInt64(vi); okI {
		if ij, okJ := tryExactSignedInt64(vj); okJ {
			if ii < ij {
				return -1
			}
			if ii > ij {
				return 1
			}
			return 0
		}
	}
	if fi, okI := tryExactNumericFloat(vi); okI {
		if fj, okJ := tryExactNumericFloat(vj); okJ {
			if fi < fj {
				return -1
			}
			if fi > fj {
				return 1
			}
			return 0
		}
	}
	if fmt.Sprint(vi) == fmt.Sprint(vj) {
		return 0
	}
	if evaluateComparison(vi, "<", vj) {
		return -1
	}
	return 1
}

func recordIDStringFast(r Record) string {
	if v, ok := r["id"]; ok {
		if s, okS := v.(string); okS {
			return s
		}
		if v != nil {
			return fmt.Sprint(v)
		}
	}
	return ""
}

func compareFastRecords(a, b Record, specs []sqlFastOrderItem) int {
	for i := range specs {
		sp := &specs[i]
		if sp.hasConst {
			continue
		}
		cmp := compareSQLOrderValues(resolveFastCol(a, sp.exprCol, sp.bareCol), resolveFastCol(b, sp.exprCol, sp.bareCol))
		if cmp != 0 {
			if sp.desc {
				return -cmp
			}
			return cmp
		}
	}
	idA := recordIDStringFast(a)
	idB := recordIDStringFast(b)
	if idA < idB {
		return -1
	}
	if idA > idB {
		return 1
	}
	return 0
}

func selectTopKFastRecords(src []Record, k int, specs []sqlFastOrderItem, dst []Record) []Record {
	heap := dst[:k]
	copy(heap, src[:k])
	siftDown := func(root, n int) {
		for {
			largest := root
			l := 2*root + 1
			r := l + 1
			if l < n && compareFastRecords(heap[l], heap[largest], specs) > 0 {
				largest = l
			}
			if r < n && compareFastRecords(heap[r], heap[largest], specs) > 0 {
				largest = r
			}
			if largest == root {
				return
			}
			heap[root], heap[largest] = heap[largest], heap[root]
			root = largest
		}
	}
	for i := k/2 - 1; i >= 0; i-- {
		siftDown(i, k)
	}
	for i := k; i < len(src); i++ {
		cand := src[i]
		if compareFastRecords(cand, heap[0], specs) < 0 {
			heap[0] = cand
			siftDown(0, k)
		}
	}
	slices.SortFunc(heap, func(a, b Record) int {
		return compareFastRecords(a, b, specs)
	})
	return heap
}

func (plan *sqlFastSelectPlan) lookupReadTable(ctx context.Context, c *rawgoSQLConn) (*tableData, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
	}
	if c.inTx {
		td, ok := c.txStaged[plan.baseTable]
		if !ok {
			return nil, false, ErrTableNotFound
		}
		return td, true, nil
	}
	if activeTx := TxFromContext(ctx); activeTx != nil && activeTx.db == c.db {
		td, ok := activeTx.tables[plan.baseTable]
		if !ok {
			return nil, false, ErrTableNotFound
		}
		return td, !activeTx.readOnly, nil
	}
	c.db.mu.RLock()
	if c.db.closed {
		c.db.mu.RUnlock()
		return nil, false, ErrClosed
	}
	readTables := c.db.currentReadableTablesLocked()
	td, ok := readTables[plan.baseTable]
	c.db.mu.RUnlock()
	if !ok {
		return nil, false, ErrTableNotFound
	}
	return td, false, nil
}

func (plan *sqlFastSelectPlan) execToSlab(ctx context.Context, c *rawgoSQLConn, args []any) ([]any, int, error) {
	limit := 0
	if plan.hasLimit {
		lv, err := plan.limitVal.eval(args)
		if err != nil {
			return nil, 0, err
		}
		limit = intFromAny(lv)
	}
	offset := 0
	if plan.hasOffset {
		ov, err := plan.offsetVal.eval(args)
		if err != nil {
			return nil, 0, err
		}
		offset = intFromAny(ov)
	}

	td, mutable, err := plan.lookupReadTable(ctx, c)
	if err != nil {
		return nil, 0, err
	}
	indexes := td.ensureIndexes(mutable)

	var stackEqSets [4]map[string]bool
	var extraSets []map[string]bool
	if len(plan.topEqs) <= len(stackEqSets) {
		extraSets = stackEqSets[:0]
	}

	hasPK := false
	var pkKey string
	var bestIDSet map[string]bool

	for i := range plan.topEqs {
		eq := &plan.topEqs[i]
		val, verr := eq.val.eval(args)
		if verr != nil {
			return nil, 0, verr
		}
		idxKey, okKey := exactIndexKeyFromVal(val)
		if !okKey {
			continue
		}
		if eq.bareCol == "id" {
			if hasPK && pkKey != idxKey {
				return nil, 0, nil
			}
			hasPK = true
			pkKey = idxKey
			continue
		}
		if colIdx, isIndexed := indexes[eq.bareCol]; isIndexed {
			idSet := colIdx[idxKey]
			if len(idSet) == 0 {
				return nil, 0, nil
			}
			if bestIDSet == nil {
				bestIDSet = idSet
			} else if len(idSet) < len(bestIDSet) {
				extraSets = append(extraSets, bestIDSet)
				bestIDSet = idSet
			} else {
				extraSets = append(extraSets, idSet)
			}
		}
	}

	var stackMatched [32]Record
	var matched []Record

	if hasPK {
		if rec, exists := td.Records[pkKey]; exists {
			ok, werr := true, error(nil)
			if plan.whereRoot != nil {
				ok, werr = plan.whereRoot.eval(rec, args)
				if werr != nil {
					return nil, 0, werr
				}
			}
			if ok {
				matched = stackMatched[:1]
				matched[0] = rec
			}
		}
	} else if bestIDSet != nil {
		if len(bestIDSet) <= len(stackMatched) {
			matched = stackMatched[:0]
		} else {
			matched = make([]Record, 0, len(bestIDSet))
		}
		for id := range bestIDSet {
			inAll := true
			for _, otherSet := range extraSets {
				if !otherSet[id] {
					inAll = false
					break
				}
			}
			if !inAll {
				continue
			}
			rec, exists := td.Records[id]
			if !exists {
				continue
			}
			if plan.whereRoot != nil {
				ok, werr := plan.whereRoot.eval(rec, args)
				if werr != nil {
					return nil, 0, werr
				}
				if !ok {
					continue
				}
			}
			matched = append(matched, rec)
		}
	} else {
		if len(td.Records) <= len(stackMatched) {
			matched = stackMatched[:0]
		} else {
			matched = make([]Record, 0, len(td.Records))
		}
		for _, rec := range td.Records {
			if plan.whereRoot != nil {
				ok, werr := plan.whereRoot.eval(rec, args)
				if werr != nil {
					return nil, 0, werr
				}
				if !ok {
					continue
				}
			}
			matched = append(matched, rec)
		}
	}

	if len(matched) == 0 {
		return nil, 0, nil
	}

	if len(matched) > 1 {
		if offset >= 0 && limit > 0 {
			k := offset + limit
			if k > 0 && k <= 128 && len(matched) > 2*k {
				var heapStack [32]Record
				var heapBuf []Record
				if k <= len(heapStack) {
					heapBuf = heapStack[:k]
				} else {
					heapBuf = make([]Record, k)
				}
				matched = selectTopKFastRecords(matched, k, plan.orderSpecs, heapBuf)
			} else {
				slices.SortFunc(matched, func(a, b Record) int {
					return compareFastRecords(a, b, plan.orderSpecs)
				})
			}
		} else {
			slices.SortFunc(matched, func(a, b Record) int {
				return compareFastRecords(a, b, plan.orderSpecs)
			})
		}
	}

	if offset > 0 {
		if offset >= len(matched) {
			return nil, 0, nil
		}
		matched = matched[offset:]
	}
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}

	numRows := len(matched)
	numCols := len(plan.items)
	slab := make([]any, numRows*numCols)
	pos := 0
	for i := 0; i < numRows; i++ {
		rec := matched[i]
		for j := 0; j < numCols; j++ {
			it := &plan.items[j]
			if it.hasLit {
				slab[pos] = cloneValue(it.literal)
			} else {
				slab[pos] = cloneValue(resolveFastCol(rec, it.exprCol, it.bareCol))
			}
			pos++
		}
	}
	return slab, numRows, nil
}
