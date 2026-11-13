package rawsql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

func TestDecimalExactnessAndArithmetic(t *testing.T) {
	t.Parallel()

	a, err := rawsql.ParseDecimal("12345678901234567890.123456789012345678")
	if err != nil {
		t.Fatalf("ParseDecimal failed: %v", err)
	}
	b, err := rawsql.ParseDecimal("0.876543210987654322")
	if err != nil {
		t.Fatalf("ParseDecimal b failed: %v", err)
	}
	sum := a.Add(b)
	if got := sum.String(); got != "12345678901234567891.000000000000000000" {
		t.Fatalf("sum = %q, want exact 18-scale string", got)
	}
	if sum.NormalizedString() != "12345678901234567891" {
		t.Fatalf("NormalizedString = %q, want 12345678901234567891", sum.NormalizedString())
	}

	price := rawsql.MustParseDecimal("19.99")
	qty := rawsql.NewDecimal(3, 0)
	total := price.Mul(qty)
	if total.String() != "59.97" {
		t.Fatalf("Mul = %q, want 59.97", total.String())
	}

	rounded := rawsql.MustParseDecimal("2.345").RoundHalfUp(2)
	if rounded.String() != "2.35" {
		t.Fatalf("RoundHalfUp(2.345, 2) = %q, want 2.35", rounded.String())
	}
	negRounded := rawsql.MustParseDecimal("-2.345").RoundHalfUp(2)
	if negRounded.String() != "-2.35" {
		t.Fatalf("RoundHalfUp(-2.345, 2) = %q, want -2.35", negRounded.String())
	}

	// Refuse float64 scanning to prevent silent binary floating-point precision loss.
	var dec rawsql.Decimal
	if err := dec.Scan(float64(19.99)); !errors.Is(err, rawsql.ErrPrecisionLoss) {
		t.Fatalf("Decimal.Scan(float64) err = %v, want ErrPrecisionLoss", err)
	}

	// JSON round-trip preserves exact string representation.
	payload, err := json.Marshal(struct {
		Amount rawsql.Decimal `json:"amount"`
	}{Amount: a})
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if !strings.Contains(string(payload), `"12345678901234567890.123456789012345678"`) {
		t.Fatalf("JSON payload %s lost exact decimal string", payload)
	}
	var decoded struct {
		Amount rawsql.Decimal `json:"amount"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if decoded.Amount.Cmp(a) != 0 {
		t.Fatalf("round-trip mismatch: got %s want %s", decoded.Amount, a)
	}

	// Int64Exact rejects fractional values and int64 overflow.
	if _, err := price.Int64Exact(); !errors.Is(err, rawsql.ErrPrecisionLoss) {
		t.Fatalf("Int64Exact fractional = %v, want ErrPrecisionLoss", err)
	}
	huge := rawsql.MustParseDecimal("99999999999999999999999999999")
	if _, err := huge.Int64Exact(); !errors.Is(err, rawsql.ErrOverflow) {
		t.Fatalf("Int64Exact huge = %v, want ErrOverflow", err)
	}
}

func TestNullAndJSONColumnSemantics(t *testing.T) {
	t.Parallel()

	var nStr rawsql.Null[string]
	if nStr.Valid {
		t.Fatal("zero Null[string] must be invalid (SQL NULL)")
	}
	val, err := nStr.Value()
	if err != nil || val != nil {
		t.Fatalf("Null.Value() = (%v, %v), want (nil, nil)", val, err)
	}

	// Empty string "" is NOT NULL when Some("") is used.
	emptyValid := rawsql.Some("")
	if !emptyValid.Valid || emptyValid.V != "" {
		t.Fatalf("Some(\"\") = %+v, want Valid=true V=\"\"", emptyValid)
	}
	v2, err := emptyValid.Value()
	if err != nil || v2 != "" {
		t.Fatalf("Some(\"\").Value() = (%v, %v), want (\"\", nil)", v2, err)
	}

	// Defensive copy on Null[[]byte]
	rawBuf := []byte("borrowed-driver-slice")
	var nBytes rawsql.Null[[]byte]
	if err := nBytes.Scan(rawBuf); err != nil {
		t.Fatalf("Null[[]byte].Scan failed: %v", err)
	}
	rawBuf[0] = 'X' // Mutate driver buffer after Scan!
	if string(nBytes.V) != "borrowed-driver-slice" {
		t.Fatalf("Null[[]byte] retained borrowed buffer: got %q", string(nBytes.V))
	}

	type meta struct {
		Role string `json:"role"`
		Tier int    `json:"tier"`
	}
	var jc rawsql.JSONColumn[meta]
	if err := jc.Scan([]byte(`{"role":"admin","tier":2}`)); err != nil {
		t.Fatalf("JSONColumn.Scan failed: %v", err)
	}
	if !jc.Valid || jc.V.Role != "admin" || jc.V.Tier != 2 {
		t.Fatalf("JSONColumn decoded unexpected %+v", jc)
	}
	if err := jc.Scan(nil); err != nil || jc.Valid {
		t.Fatalf("JSONColumn.Scan(nil) = (%v, Valid=%v), want Valid=false", err, jc.Valid)
	}
}

func TestDialectLexicalRebindAndSplitStatements(t *testing.T) {
	t.Parallel()

	query := `SELECT '?' AS lit, "col?name", -- ? line comment
/* block ? comment */ $tag$dollar ? body$tag$, a, b FROM items WHERE x = ? AND meta ?? 'key' AND y = ?`

	pgSQL, count := rawsql.Rebind(rawsql.Postgres, query)
	if count != 2 {
		t.Fatalf("Postgres Rebind count = %d, want 2; sql=%s", count, pgSQL)
	}
	if !strings.Contains(pgSQL, "WHERE x = $1 AND meta ? 'key' AND y = $2") {
		t.Fatalf("unexpected Postgres rebound SQL: %s", pgSQL)
	}
	if !strings.Contains(pgSQL, `'?' AS lit`) || !strings.Contains(pgSQL, `$tag$dollar ? body$tag$`) {
		t.Fatalf("Rebind corrupted string literal or dollar quote: %s", pgSQL)
	}

	mySQLStr, myCount := rawsql.Rebind(rawsql.MySQL, "SELECT * FROM `t?1` WHERE a = ? AND b = 'c?d' # trailing ? comment\n AND e = ?")
	if myCount != 2 || !strings.Contains(mySQLStr, "WHERE a = ? AND b = 'c?d'") {
		t.Fatalf("unexpected MySQL Rebind (%d): %s", myCount, mySQLStr)
	}

	// SplitStatements: MySQL DELIMITER + compound trigger BEGIN...END + /*!80400 ... */
	mysqlMigration := `
CREATE TABLE accounts (
    id BIGINT PRIMARY KEY,
    note VARCHAR(64) DEFAULT 'a;b;c'
);
-- comment with ; semicolon
DELIMITER $$
CREATE TRIGGER trg_accounts BEFORE INSERT ON accounts
FOR EACH ROW
BEGIN
    SET NEW.note = COALESCE(NEW.note, 'default;val');
END$$
DELIMITER ;
INSERT INTO accounts (id, note) VALUES (1, 'hello;world');
`
	stmts, err := rawsql.SplitStatements(rawsql.MySQL, mysqlMigration)
	if err != nil {
		t.Fatalf("SplitStatements MySQL failed: %v", err)
	}
	if len(stmts) != 3 {
		t.Fatalf("MySQL SplitStatements count = %d, want 3: %#v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[1], "CREATE TRIGGER") || !strings.HasSuffix(stmts[1], "END") {
		t.Fatalf("unexpected trigger statement: %q", stmts[1])
	}

	// SplitStatements: Postgres dollar-quoted PL/pgSQL function containing semicolons
	pgMigration := `
CREATE TABLE audit_log (id BIGSERIAL PRIMARY KEY, msg TEXT);
CREATE FUNCTION record_audit() RETURNS TRIGGER AS $fn$
BEGIN
    INSERT INTO audit_log(msg) VALUES ('inserted;row');
    RETURN NEW;
END;
$fn$ LANGUAGE plpgsql;
`
	pgStmts, err := rawsql.SplitStatements(rawsql.Postgres, pgMigration)
	if err != nil {
		t.Fatalf("SplitStatements Postgres failed: %v", err)
	}
	if len(pgStmts) != 2 {
		t.Fatalf("Postgres SplitStatements count = %d, want 2: %#v", len(pgStmts), pgStmts)
	}

	// Unterminated quote must fail explicitly
	if _, err := rawsql.SplitStatements(rawsql.MySQL, "SELECT 'unterminated;"); rawsql.ClassifyKind(err) != rawsql.KindMigration {
		t.Fatalf("expected KindMigration error on unterminated literal, got %v", err)
	}
}

func TestComposableQueriesSafetyAndDialectDifferences(t *testing.T) {
	t.Parallel()

	// 1. Identifier injection rejected across builders
	badSel := rawsql.Select("id; DROP TABLE users").From("users")
	if _, _, err := badSel.Build(rawsql.MySQL); !errors.Is(err, rawsql.ErrInvalidIdentifier) {
		t.Fatalf("expected ErrInvalidIdentifier, got %v", err)
	}

	// 2. Empty IN / NOT IN deterministic behavior
	emptyIn := rawsql.Select("id").From("orders").WhereIn("status", []string{})
	sqlIn, argsIn, err := emptyIn.Build(rawsql.MySQL)
	if err != nil {
		t.Fatalf("empty WhereIn Build failed: %v", err)
	}
	if sqlIn != "SELECT `id` FROM `orders` WHERE 1 = 0" || len(argsIn) != 0 {
		t.Fatalf("unexpected empty WhereIn: %s (%v)", sqlIn, argsIn)
	}

	emptyNotIn := rawsql.Select("id").From("orders").WhereNotIn("status")
	sqlNotIn, _, err := emptyNotIn.Build(rawsql.Postgres)
	if err != nil || sqlNotIn != `SELECT "id" FROM "orders" WHERE 1 = 1` {
		t.Fatalf("unexpected empty WhereNotIn: %s (%v)", sqlNotIn, err)
	}

	// 3. Nested Subqueries + Joins + GroupBy + Having + Pagination with sequential $1..$N on Postgres!
	sub := rawsql.Select("acct.id").From("accounts AS acct").WhereEq("acct.region", "us-west").WhereOp("acct.tier", ">=", 2)
	complexQ := rawsql.Select("o.account_id").
		SelectAggregate("COUNT", "*", "order_count").
		From("orders AS o").
		InnerJoin("customers AS c", "o.customer_id", "=", "c.id").
		WhereInSubquery("o.account_id", sub).
		WhereGroup(func(g *rawsql.PredicateGroup) {
			g.WhereEq("o.state", "paid").OrWhereEq("o.state", "settled")
		}).
		WhereNull("o.deleted_at").
		GroupBy("o.account_id").
		HavingRaw("COUNT(*) >= ?", 5).
		OrderBy("order_count", true).
		Limit(20).
		Offset(40)

	pgBuilt, pgArgs, err := complexQ.Build(rawsql.Postgres)
	if err != nil {
		t.Fatalf("complexQ Postgres Build failed: %v", err)
	}
	wantPG := `SELECT "o"."account_id", COUNT(*) AS "order_count" FROM "orders" AS "o" INNER JOIN "customers" AS "c" ON "o"."customer_id" = "c"."id" WHERE "o"."account_id" IN (SELECT "acct"."id" FROM "accounts" AS "acct" WHERE "acct"."region" = $1 AND "acct"."tier" >= $2) AND ("o"."state" = $3 OR "o"."state" = $4) AND "o"."deleted_at" IS NULL GROUP BY "o"."account_id" HAVING (COUNT(*) >= $5) ORDER BY "order_count" DESC LIMIT $6 OFFSET $7`
	if pgBuilt != wantPG {
		t.Fatalf("Postgres complex SQL mismatch:\ngot:  %s\nwant: %s", pgBuilt, wantPG)
	}
	if len(pgArgs) != 7 {
		t.Fatalf("len(pgArgs) = %d, want 7", len(pgArgs))
	}

	// 4. Concurrent copy-on-write safety on shared base SelectQuery (-race check)
	base := rawsql.Select("id", "email").From("users").WhereEq("active", true)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			q := base.WhereEq("tenant_id", worker).Limit(worker + 1)
			s, a, err := q.Build(rawsql.MySQL)
			if err != nil || len(a) != 3 || !strings.Contains(s, "`tenant_id` = ?") {
				t.Errorf("worker %d concurrent build failed: %s / %v / %v", worker, s, a, err)
			}
		}(i)
	}
	wg.Wait()

	// 5. Unrestricted UPDATE / DELETE guard + intentional AllowUnrestricted()
	if _, _, err := rawsql.Update("users").Set("active", false).Build(rawsql.MySQL); !errors.Is(err, rawsql.ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on unrestricted Update, got %v", err)
	}
	if _, _, err := rawsql.DeleteFrom("users").Build(rawsql.MySQL); !errors.Is(err, rawsql.ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on unrestricted Delete, got %v", err)
	}
	if sqlDel, _, err := rawsql.DeleteFrom("users").AllowUnrestricted().Build(rawsql.MySQL); err != nil || sqlDel != "DELETE FROM `users`" {
		t.Fatalf("AllowUnrestricted Delete failed: %s (%v)", sqlDel, err)
	}

	// 6. Dialect-specific Upsert & RETURNING verification
	ins := rawsql.InsertInto("balances").
		Columns("account_id", "amount", "updated_at").
		Values(42, rawsql.MustParseDecimal("100.50"), rawsql.DefaultVal()).
		OnConflict(rawsql.UpsertSpec{
			ConflictColumns: []string{"account_id"},
			UpdateColumns:   []string{"amount"},
		})

	myIns, _, err := ins.Build(rawsql.MySQL)
	if err != nil || !strings.Contains(myIns, "AS `_rawgo_new` ON DUPLICATE KEY UPDATE `amount` = `_rawgo_new`.`amount`") {
		t.Fatalf("MySQL 8.4 upsert syntax mismatch: %s (%v)", myIns, err)
	}
	mariaIns, _, err := ins.Returning("account_id", "amount").Build(rawsql.MariaDB)
	if err != nil || !strings.Contains(mariaIns, "ON DUPLICATE KEY UPDATE `amount` = VALUES(`amount`) RETURNING `account_id`, `amount`") {
		t.Fatalf("MariaDB 12.3 upsert+RETURNING mismatch: %s (%v)", mariaIns, err)
	}
	pgIns, _, err := ins.Returning("account_id").Build(rawsql.Postgres)
	if err != nil || !strings.Contains(pgIns, `ON CONFLICT ("account_id") DO UPDATE SET "amount" = EXCLUDED."amount" RETURNING "account_id"`) {
		t.Fatalf("Postgres upsert+RETURNING mismatch: %s (%v)", pgIns, err)
	}
	// MySQL 8.4 does NOT support INSERT ... RETURNING: must fail explicitly!
	if _, _, err := ins.Returning("account_id").Build(rawsql.MySQL); !errors.Is(err, rawsql.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature for RETURNING on MySQL 8.4, got %v", err)
	}
}

func TestRedactionAndObserverPanicSafety(t *testing.T) {
	t.Parallel()

	cases := []string{
		"mysql://admin:SuperSecret!123@127.0.0.1:3306/prod?tls=verify-full",
		"postgres://svc_user:my_pg_pass@db.internal:5432/ledger?sslmode=verify-full",
		"appuser:PlainPass99@tcp(10.0.0.5:3306)/appdb?timeout=5s",
		"host=localhost user=postgres password='secret space' dbname=app token=tok_live_999",
	}
	for _, raw := range cases {
		redacted := rawsql.RedactDSN(raw)
		for _, secret := range []string{"SuperSecret!123", "my_pg_pass", "PlainPass99", "secret space", "tok_live_999"} {
			if strings.Contains(redacted, secret) {
				t.Fatalf("RedactDSN(%q) leaked secret %q -> %q", raw, secret, redacted)
			}
		}
	}

	// LoadMigrationsFS on in-memory fstest.MapFS
	memFS := fstest.MapFS{
		"migrations/0002_add_idx.up.sql": &fstest.MapFile{Data: []byte("-- rawgo:irreversible=true\nCREATE INDEX idx_a ON t(a);")},
		"migrations/0001_init.up.sql":    &fstest.MapFile{Data: []byte("CREATE TABLE t (a INT PRIMARY KEY);")},
		"migrations/0001_init.down.sql":  &fstest.MapFile{Data: []byte("DROP TABLE t;")},
		"migrations/README.txt":          &fstest.MapFile{Data: []byte("ignored")},
	}
	migs, err := rawsql.LoadMigrationsFS(memFS, "migrations")
	if err != nil {
		t.Fatalf("LoadMigrationsFS failed: %v", err)
	}
	if len(migs) != 2 || migs[0].Version != "0001" || migs[1].Version != "0002" || !migs[1].Irreversible {
		t.Fatalf("unexpected loaded migrations: %+v", migs)
	}
}

// ============================================================================
// Synthetic In-Process Driver for Handle Ownership, Mapper, Tx & Retry Tests
// ============================================================================

type synthConnector struct {
	mu          sync.Mutex
	commitErrFn func(attempt int) error
	execErrFn   func(query string, attempt int) error
	rowsData    map[string]*synthResultSet
	commits     int
	rollbacks   int
	prepares    atomic.Int32
	stmtCloses  atomic.Int32
}

type synthResultSet struct {
	cols []string
	rows [][]driver.Value
}

func (c *synthConnector) Connect(_ context.Context) (driver.Conn, error) {
	return &synthConn{parent: c}, nil
}
func (c *synthConnector) Driver() driver.Driver { return synthDriver{c} }

type synthDriver struct{ c *synthConnector }

func (d synthDriver) Open(_ string) (driver.Conn, error) { return &synthConn{parent: d.c}, nil }

type synthConn struct {
	parent *synthConnector
	inTx   bool
}

func (c *synthConn) Prepare(query string) (driver.Stmt, error) {
	c.parent.prepares.Add(1)
	return &synthStmt{conn: c, query: query}, nil
}
func (c *synthConn) Close() error { return nil }
func (c *synthConn) Begin() (driver.Tx, error) {
	c.inTx = true
	return &synthTx{conn: c}, nil
}
func (c *synthConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	c.inTx = true
	return &synthTx{conn: c}, nil
}

type synthTx struct{ conn *synthConn }

func (tx *synthTx) Commit() error {
	tx.conn.inTx = false
	tx.conn.parent.mu.Lock()
	tx.conn.parent.commits++
	attempt := tx.conn.parent.commits
	fn := tx.conn.parent.commitErrFn
	tx.conn.parent.mu.Unlock()
	if fn != nil {
		return fn(attempt)
	}
	return nil
}

func (tx *synthTx) Rollback() error {
	tx.conn.inTx = false
	tx.conn.parent.mu.Lock()
	tx.conn.parent.rollbacks++
	tx.conn.parent.mu.Unlock()
	return nil
}

type synthStmt struct {
	conn  *synthConn
	query string
}

func (s *synthStmt) Close() error {
	s.conn.parent.stmtCloses.Add(1)
	return nil
}
func (s *synthStmt) NumInput() int { return -1 }
func (s *synthStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.conn.parent.mu.Lock()
	fn := s.conn.parent.execErrFn
	att := s.conn.parent.commits + s.conn.parent.rollbacks + 1
	s.conn.parent.mu.Unlock()
	if fn != nil {
		if err := fn(s.query, att); err != nil {
			return nil, err
		}
	}
	return driver.RowsAffected(1), nil
}
func (s *synthStmt) Query(_ []driver.Value) (driver.Rows, error) {
	s.conn.parent.mu.Lock()
	rs, ok := s.conn.parent.rowsData[s.query]
	s.conn.parent.mu.Unlock()
	if !ok {
		return &synthRows{cols: []string{"val"}, rows: nil}, nil
	}
	return &synthRows{cols: rs.cols, rows: rs.rows}, nil
}

type synthRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *synthRows) Columns() []string { return r.cols }
func (r *synthRows) Close() error      { return nil }
func (r *synthRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type synthServerErr struct {
	sqlState  string
	vendor    int
	uncertain bool
	msg       string
}

func (e synthServerErr) Error() string                { return e.msg }
func (e synthServerErr) SQLStateCode() string         { return e.sqlState }
func (e synthServerErr) VendorErrorCode() int         { return e.vendor }
func (e synthServerErr) IsUncertainWireOutcome() bool { return e.uncertain }
func (e synthServerErr) ErrorCategory() string        { return "server" }

func TestHandleOwnershipMapperStrictnessAndUncertainCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	type BaseAudit struct {
		CreatedAt time.Time `db:"created_at"`
		Shadowed  string    `db:"label"`
	}
	type LedgerRow struct {
		BaseAudit
		ID      int64               `db:"id"`
		Label   string              `db:"label"` // Outer field shadows embedded BaseAudit.Shadowed!
		Balance rawsql.Decimal      `db:"balance"`
		Note    rawsql.Null[string] `db:"note"`
		Small   int8                `db:"small_num"`
		Ignored string              `db:"-"`
	}

	nowUTC := time.Date(2026, 11, 6, 9, 0, 0, 123456000, time.FixedZone("EST", -5*3600))
	connStub := &synthConnector{
		rowsData: map[string]*synthResultSet{
			"SELECT ok": {
				cols: []string{"id", "label", "balance", "note", "small_num", "created_at"},
				rows: [][]driver.Value{
					{int64(7), "outer-wins", []byte("9001.2500"), nil, int64(127), nowUTC},
				},
			},
			"SELECT dup": {
				cols: []string{"id", "id"},
				rows: [][]driver.Value{{int64(1), int64(2)}},
			},
			"SELECT unmapped": {
				cols: []string{"id", "mystery_col"},
				rows: [][]driver.Value{{int64(1), "extra"}},
			},
			"SELECT overflow": {
				cols: []string{"id", "small_num"},
				rows: [][]driver.Value{{int64(1), int64(200)}}, // > math.MaxInt8 (127)!
			},
		},
	}

	// Verify BORROWED FromSQL handle does NOT close caller's *sql.DB, and panic in Observer never crashes caller!
	callerSQLDB := sql.OpenDB(connStub)
	defer callerSQLDB.Close()

	panickingObs := rawsql.ObserverFuncs{
		OperationFunc: func(rawsql.OperationEvent) { panic("observer bug must be recovered") },
	}
	borrowedDB, err := rawsql.FromSQL(callerSQLDB, rawsql.MySQL,
		rawsql.WithObserver(panickingObs),
		rawsql.WithStatementCache(2),
		rawsql.WithRedactedTarget("mysql://root:secret@localhost/db"),
	)
	if err != nil {
		t.Fatalf("FromSQL failed: %v", err)
	}
	if !borrowedDB.IsBorrowed() || strings.Contains(borrowedDB.RedactedTarget(), "secret") {
		t.Fatalf("unexpected borrowed state or target: borrowed=%v target=%s", borrowedDB.IsBorrowed(), borrowedDB.RedactedTarget())
	}

	// Strict struct scan: outer field wins over embedded, UTC normalization, exact Decimal, Null[string]
	got, err := rawsql.SelectOne[LedgerRow](ctx, borrowedDB, "SELECT ok")
	if err != nil {
		t.Fatalf("SelectOne ok failed: %v", err)
	}
	if got.ID != 7 || got.Label != "outer-wins" || got.Balance.String() != "9001.2500" || got.Note.Valid || got.Small != 127 {
		t.Fatalf("unexpected mapped row: %+v", got)
	}
	// Location must be preserved without silent/implicit timezone mutation!
	if !got.CreatedAt.Equal(nowUTC) || got.CreatedAt.Location().String() != "EST" {
		t.Fatalf("CreatedAt instant/location mutated: got %v (%v), want %v (EST)", got.CreatedAt, got.CreatedAt.Location(), nowUTC)
	}

	// Duplicate column rejected
	if _, err := rawsql.SelectOne[LedgerRow](ctx, borrowedDB, "SELECT dup"); !errors.Is(err, rawsql.ErrDuplicateColumn) {
		t.Fatalf("expected ErrDuplicateColumn, got %v", err)
	}

	// Unmapped column rejected by default, allowed when AllowUnmappedColumns = true
	if _, err := rawsql.SelectOne[LedgerRow](ctx, borrowedDB, "SELECT unmapped"); !errors.Is(err, rawsql.ErrUnmappedColumn) {
		t.Fatalf("expected ErrUnmappedColumn, got %v", err)
	}
	rowsAllow, err := borrowedDB.Query(ctx, "SELECT unmapped")
	if err != nil {
		t.Fatalf("Query unmapped failed: %v", err)
	}
	if _, err := rawsql.ScanOne[LedgerRow](ctx, rowsAllow.WithScanOptions(rawsql.ScanOptions{AllowUnmappedColumns: true})); err != nil {
		t.Fatalf("AllowUnmappedColumns ScanOne failed: %v", err)
	}

	// Integer range overflow rejected explicitly
	if _, err := rawsql.SelectOne[LedgerRow](ctx, borrowedDB, "SELECT overflow"); !errors.Is(err, rawsql.ErrOverflow) {
		t.Fatalf("expected ErrOverflow for 200 -> int8, got %v", err)
	}
	_ = math.MaxInt8

	// Concurrent statement cache thrashing (capacity=2 across 8 distinct parameterized queries)
	var cwg sync.WaitGroup
	for g := 0; g < 8; g++ {
		cwg.Add(1)
		go func(id int) {
			defer cwg.Done()
			for iter := 0; iter < 15; iter++ {
				q := fmt.Sprintf("UPDATE items SET v = ? WHERE slot_%d = ?", id%5)
				if _, err := borrowedDB.Exec(ctx, q, iter, id); err != nil {
					t.Errorf("concurrent cached Exec failed: %v", err)
				}
			}
		}(g)
	}
	cwg.Wait()
	if borrowedDB.StatementCacheLen() > 2 {
		t.Fatalf("StatementCacheLen = %d, exceeded capacity 2", borrowedDB.StatementCacheLen())
	}

	// Closing borrowedDB must NOT close callerSQLDB
	if err := borrowedDB.Close(); err != nil {
		t.Fatalf("borrowedDB.Close failed: %v", err)
	}
	if err := callerSQLDB.PingContext(ctx); err != nil {
		t.Fatalf("callerSQLDB was unexpectedly closed by borrowedDB.Close(): %v", err)
	}

	// Owned DB test for uncertain commit & opt-in deadlock retry
	ownedDB, err := rawsql.Open(rawsql.Config{
		Dialect:   rawsql.Postgres,
		Connector: connStub,
	})
	if err != nil {
		t.Fatalf("Open ownedDB failed: %v", err)
	}
	defer ownedDB.Close()

	// 1. Mid-commit EOF must surface ErrUncertainCommit and NEVER retry in WithRetryTx!
	connStub.mu.Lock()
	connStub.commits = 0
	connStub.commitErrFn = func(_ int) error { return io.ErrUnexpectedEOF }
	connStub.mu.Unlock()

	retryCalls := 0
	_, uncertainErr := rawsql.WithRetryTx(ctx, ownedDB, rawsql.RetryPolicy{
		MaxAttempts:                 4,
		BaseBackoff:                 time.Millisecond,
		IdempotentCallbackConfirmed: true,
	}, rawsql.TxOptions{}, func(tx *rawsql.Tx) (int, error) {
		retryCalls++
		_, err := tx.Exec(ctx, "INSERT INTO ledger(id) VALUES (?)", 1)
		return 1, err
	})
	if !errors.Is(uncertainErr, rawsql.ErrUncertainCommit) || !rawsql.IsUncertainOutcome(uncertainErr) {
		t.Fatalf("expected ErrUncertainCommit, got %v", uncertainErr)
	}
	if retryCalls != 1 {
		t.Fatalf("WithRetryTx retried %d times on uncertain commit; MUST stop at 1!", retryCalls)
	}

	// 2. Definite deadlock (SQLSTATE 40P01) retries cleanly when IdempotentCallbackConfirmed=true
	connStub.mu.Lock()
	connStub.commitErrFn = nil
	execAttempts := 0
	connStub.execErrFn = func(_ string, _ int) error {
		execAttempts++
		if execAttempts < 3 {
			return synthServerErr{sqlState: "40P01", msg: "deadlock detected"}
		}
		return nil
	}
	connStub.mu.Unlock()

	val, err := rawsql.WithRetryTx(ctx, ownedDB, rawsql.RetryPolicy{
		MaxAttempts:                 4,
		BaseBackoff:                 time.Millisecond,
		MaxBackoff:                  5 * time.Millisecond,
		IdempotentCallbackConfirmed: true,
	}, rawsql.TxOptions{}, func(tx *rawsql.Tx) (string, error) {
		_, err := tx.Exec(ctx, "UPDATE accounts SET bal = bal - ? WHERE id = ?", 10, 1)
		return "committed", err
	})
	if err != nil || val != "committed" || execAttempts != 3 {
		t.Fatalf("WithRetryTx deadlock recovery = (%q, %v), attempts=%d; want committed, nil, 3", val, err, execAttempts)
	}
}
