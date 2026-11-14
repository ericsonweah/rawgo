package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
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
	db     *DB
	ownsDB bool
	inTx   bool
	txStaged map[string]*tableData
	txDirty  map[string]bool
}

func (c *rawgoSQLConn) Prepare(query string) (driver.Stmt, error) {
	return &rawgoSQLStmt{conn: c, query: query}, nil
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
	vals := namedValuesToAny(args)
	res, err := c.execInternal(ctx, query, vals)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(res.RowsAffected), nil
}

func (c *rawgoSQLConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	vals := namedValuesToAny(args)
	qRes, err := c.queryInternal(ctx, query, vals)
	if err != nil {
		return nil, err
	}
	return &rawgoSQLRows{
		columns: qRes.Columns,
		rows:    qRes.Rows,
	}, nil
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
	conn  *rawgoSQLConn
	query string
}

func (s *rawgoSQLStmt) Close() error  { return nil }
func (s *rawgoSQLStmt) NumInput() int { return -1 }

func (s *rawgoSQLStmt) Exec(args []driver.Value) (driver.Result, error) {
	vals := make([]any, len(args))
	for i, v := range args {
		vals[i] = v
	}
	res, err := s.conn.execInternal(context.Background(), s.query, vals)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(res.RowsAffected), nil
}

func (s *rawgoSQLStmt) Query(args []driver.Value) (driver.Rows, error) {
	vals := make([]any, len(args))
	for i, v := range args {
		vals[i] = v
	}
	qRes, err := s.conn.queryInternal(context.Background(), s.query, vals)
	if err != nil {
		return nil, err
	}
	return &rawgoSQLRows{
		columns: qRes.Columns,
		rows:    qRes.Rows,
	}, nil
}

type rawgoSQLRows struct {
	columns []string
	rows    [][]any
	cursor  int
}

func (r *rawgoSQLRows) Columns() []string { return r.columns }
func (r *rawgoSQLRows) Close() error      { return nil }

func (r *rawgoSQLRows) Next(dest []driver.Value) error {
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
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a.Value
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

func (c *rawgoSQLConn) execInternal(ctx context.Context, query string, args []any) (res SQLExecResult, err error) {
	start := time.Now()
	defer func() {
		if c.db != nil && res.CommandTag != "" && res.CommandTag != "EMPTY" {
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
	tokens, err := tokenizeSQL(query)
	if err != nil {
		return SQLExecResult{}, err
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

func (c *rawgoSQLConn) queryInternal(ctx context.Context, query string, args []any) (qRes SQLQueryResult, err error) {
	start := time.Now()
	defer func() {
		if c.db != nil && qRes.CommandTag != "" {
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
	tokens, err := tokenizeSQL(query)
	if err != nil {
		return SQLQueryResult{}, err
	}
	p := &sqlParser{tokens: tokens, args: args}
	first := strings.ToUpper(p.peek().val)

	switch first {
	case "EXPLAIN":
		return c.execExplain(ctx, p)
	case "SELECT":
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
		res, err := c.execInternal(ctx, query, args)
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
	isStar   bool
	aggFunc  string // COUNT, SUM, AVG, MIN, MAX
	exprCol  string
	alias    string
	literal  any
	hasLit   bool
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
