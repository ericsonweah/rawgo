package rawsql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

type sqliteHookRecord struct {
	ID        int64                  `db:"id,pk,auto"`
	TenantID  int64                  `db:"tenant_id,tenant"`
	Title     string                 `db:"title,fillable"`
	Count     int64                  `db:"count,fillable"`
	CreatedAt time.Time              `db:"created_at,created_at"`
	UpdatedAt time.Time              `db:"updated_at,updated_at"`
	DeletedAt rawsql.Null[time.Time] `db:"deleted_at,soft_delete"`

	mu     *sync.Mutex `db:"-"`
	events *[]string   `db:"-"`
}

func (sqliteHookRecord) TableName() string { return "hook_records" }

func (r *sqliteHookRecord) recordEvent(ev string) {
	if r.events == nil {
		return
	}
	if r.mu != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	*r.events = append(*r.events, ev+":"+r.Title)
}

func (r *sqliteHookRecord) AfterCommitCreate(_ context.Context) error {
	r.recordEvent("struct.AfterCommitCreate")
	return nil
}

func (r *sqliteHookRecord) AfterCommitUpdate(_ context.Context) error {
	r.recordEvent("struct.AfterCommitUpdate")
	return nil
}

func (r *sqliteHookRecord) AfterCommitSave(_ context.Context) error {
	r.recordEvent("struct.AfterCommitSave")
	return nil
}

func (r *sqliteHookRecord) AfterCommitDelete(_ context.Context) error {
	r.recordEvent("struct.AfterCommitDelete")
	return nil
}

func TestUpgrade6_SQLiteDialectCompilationORMChangesetAndPreload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. ParseDialect aliases ("sqlite", "sqlite3", "rawgo-sqlite") & Capabilities
	for _, alias := range []string{"sqlite", "SQLite3", " rawgo-sqlite "} {
		d, err := rawsql.ParseDialect(alias)
		if err != nil {
			t.Fatalf("ParseDialect(%q) failed: %v", alias, err)
		}
		if d.Name() != "sqlite" {
			t.Fatalf("ParseDialect(%q).Name() = %q, want sqlite", alias, d.Name())
		}
	}

	caps := rawsql.SQLite.Capabilities()
	if !caps.SupportsReturning || !caps.SupportsSavepoints || !caps.SupportsTransactionalDDL ||
		!caps.SupportsOnConflictTarget || !caps.SupportsAutoIncrement {
		t.Fatalf("unexpected SQLite capabilities: %+v", caps)
	}
	if caps.SupportsOnDuplicateKey || caps.SupportsSkipLocked {
		t.Fatalf("SQLite must not advertise MySQL ON DUPLICATE KEY or FOR UPDATE SKIP LOCKED: %+v", caps)
	}
	if got := rawsql.AutoIncrementColumnType(rawsql.SQLite); got != "INTEGER PRIMARY KEY AUTOINCREMENT" {
		t.Fatalf("AutoIncrementColumnType(SQLite) = %q, want INTEGER PRIMARY KEY AUTOINCREMENT", got)
	}

	// 2. Identifier double-quoting, standard SQL '' escaping (not backslash \'), and SplitStatements
	quoted, err := rawsql.SQLite.QuoteIdent("main.user_accounts")
	if err != nil || quoted != `"main"."user_accounts"` {
		t.Fatalf("SQLite QuoteIdent = (%q, %v), want \"main\".\"user_accounts\"", quoted, err)
	}
	rebound, n := rawsql.Rebind(rawsql.SQLite, `SELECT 'C:\' AS path, "col?x", a FROM "items" WHERE tag = '#not_a_comment?' AND k ?? 'x' AND b = ?`)
	if n != 1 || !strings.Contains(rebound, `AND k ? 'x' AND b = ?`) {
		t.Fatalf("SQLite Rebind unexpected (%d): %s", n, rebound)
	}

	sqliteMig := `
BEGIN IMMEDIATE;
CREATE TABLE "notes" ("id" INTEGER PRIMARY KEY AUTOINCREMENT, "body" TEXT NOT NULL);
CREATE TRIGGER "trg_notes" AFTER INSERT ON "notes"
BEGIN
    UPDATE "notes" SET "body" = "body" || ';ok' WHERE "id" = NEW."id";
END;
COMMIT;
`
	stmts, err := rawsql.SplitStatements(rawsql.SQLite, sqliteMig)
	if err != nil || len(stmts) != 4 {
		t.Fatalf("SplitStatements(SQLite) = (%d stmts, err=%v): %#v", len(stmts), err, stmts)
	}

	// 3. Query compilation: SELECT ... LIMIT ? OFFSET ?, standalone OFFSET -> LIMIT -1 OFFSET ?,
	//    INSERT/UPDATE/DELETE ... RETURNING, and ON CONFLICT (...) DO UPDATE
	selSQL, selArgs, err := rawsql.Select("id", "email").
		From("users").
		WhereEq("active", true).
		OrderBy("id", false).
		Limit(25).
		Offset(50).
		Build(rawsql.SQLite)
	if err != nil {
		t.Fatalf("Select.Build(SQLite) failed: %v", err)
	}
	wantSel := `SELECT "id", "email" FROM "users" WHERE "active" = ? ORDER BY "id" ASC LIMIT ? OFFSET ?`
	if selSQL != wantSel || !slices.Equal(selArgs, []any{true, 25, 50}) {
		t.Fatalf("Select.Build(SQLite) = (%s, %v), want (%s, [true 25 50])", selSQL, selArgs, wantSel)
	}

	offsetOnlySQL, offsetOnlyArgs, err := rawsql.Select("id").From("users").Offset(10).Build(rawsql.SQLite)
	if err != nil || offsetOnlySQL != `SELECT "id" FROM "users" LIMIT -1 OFFSET ?` || len(offsetOnlyArgs) != 1 || offsetOnlyArgs[0] != 10 {
		t.Fatalf("Offset-only SQLite query = (%s, %v, %v)", offsetOnlySQL, offsetOnlyArgs, err)
	}

	upsertSQL, upsertArgs, err := rawsql.InsertInto("users").
		Columns("email", "name").
		Values("ada@rawgo.dev", "Ada").
		OnConflict(rawsql.UpsertSpec{
			ConflictColumns: []string{"email"},
			UpdateColumns:   []string{"name"},
		}).
		Returning("id").
		Build(rawsql.SQLite)
	if err != nil {
		t.Fatalf("Insert Upsert+Returning Build(SQLite) failed: %v", err)
	}
	wantUpsert := `INSERT INTO "users" ("email", "name") VALUES (?, ?) ON CONFLICT ("email") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id"`
	if upsertSQL != wantUpsert || len(upsertArgs) != 2 {
		t.Fatalf("SQLite Upsert+Returning = (%s, %v), want %s", upsertSQL, upsertArgs, wantUpsert)
	}

	updRetSQL, _, err := rawsql.Update("users").Set("name", "Grace").WhereEq("id", 1).Returning("id", "name").Build(rawsql.SQLite)
	if err != nil || updRetSQL != `UPDATE "users" SET "name" = ? WHERE "id" = ? RETURNING "id", "name"` {
		t.Fatalf("SQLite Update Returning = (%s, %v)", updRetSQL, err)
	}

	delRetSQL, _, err := rawsql.DeleteFrom("users").WhereEq("id", 1).Returning("id").Build(rawsql.SQLite)
	if err != nil || delRetSQL != `DELETE FROM "users" WHERE "id" = ? RETURNING "id"` {
		t.Fatalf("SQLite Delete Returning = (%s, %v)", delRetSQL, err)
	}

	// 4. Standalone Go caller passing *sql.DB to rawsql.OpenDB(stdDB, rawsql.SQLite):
	//    Verify ORM Create (RETURNING), Changeset PatchModel, Preload (With + PerParentLimit window), and Savepoints!
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	conn := &ormMockConnector{
		execFn: func(_ string, _ []driver.Value, _ bool) (int64, int64, error) {
			return 0, 1, nil
		},
		queryFn: func(q string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			switch {
			case strings.HasPrefix(q, `INSERT INTO "orders"`):
				return []string{"id"}, [][]driver.Value{{int64(901)}}, nil
			case strings.Contains(q, `FROM "orders"`):
				return []string{
						"id", "tenant_id", "customer_id", "order_number", "status",
						"discount_cents", "tax_exempt", "notes", "coupon_code", "total",
						"internal_flag", "version", "created_at", "updated_at", "deleted_at",
					}, [][]driver.Value{
						{int64(901), int64(7), int64(42), "SQLITE-901", "paid", int64(0), false, "", nil, "99.95", "", int64(1), now, now, nil},
					}, nil
			case strings.Contains(q, `FROM "customers"`):
				return []string{"id", "tenant_id", "name", "email", "tier", "is_vip", "created_at", "updated_at", "deleted_at"},
					[][]driver.Value{{int64(42), int64(7), "SQLite Co", "ops@sqlite.example", "enterprise", true, now, now, nil}}, nil
			case strings.Contains(q, `ROW_NUMBER() OVER (PARTITION BY "order_id"`):
				return []string{"id", "order_id", "sku", "quantity", "unit_price"},
					[][]driver.Value{{int64(5001), int64(901), "EDGE-NVME", int64(2), "49.975"}}, nil
			default:
				return nil, nil, errors.New("unexpected SQLite query: " + q)
			}
		},
	}

	stdDB := sql.OpenDB(conn)
	defer stdDB.Close()

	db, err := rawsql.OpenDB(stdDB, rawsql.SQLite, rawsql.WithStatementCache(32))
	if err != nil {
		t.Fatalf("rawsql.OpenDB(stdDB, rawsql.SQLite) failed: %v", err)
	}
	defer db.Close()

	ord := ormOrder{
		TenantID:    7,
		CustomerID:  42,
		OrderNumber: "SQLITE-901",
		Status:      "pending",
		Total:       rawsql.MustParseDecimal("99.95"),
	}
	if err := rawsql.Model[ormOrder](db).ForTenant(int64(7)).Create(ctx, &ord); err != nil {
		t.Fatalf("SQLite ORM Create failed: %v", err)
	}
	if ord.ID != 901 {
		t.Fatalf("ord.ID = %d, want 901 from INSERT ... RETURNING \"id\"", ord.ID)
	}

	patch := rawsql.NewChangeset[ormOrder]().
		Set("discount_cents", int64(0)).
		Set("notes", "").
		SetNull("coupon_code").
		Set("status", "paid")
	if err := rawsql.Model[ormOrder](db).ForTenant(int64(7)).PatchModel(ctx, &ord, patch); err != nil {
		t.Fatalf("SQLite ORM PatchModel failed: %v", err)
	}

	orders, err := rawsql.Model[ormOrder](db).
		ForTenant(int64(7)).
		With("Customer").
		WithConstrained("Items", func(rq *rawsql.RelationQuery) *rawsql.RelationQuery {
			return rq.OrderBy("id", rawsql.Asc).PerParentLimit(2)
		}).
		Limit(10).
		Offset(0).
		Get(ctx)
	if err != nil {
		t.Fatalf("SQLite ORM Get+Preload failed: %v", err)
	}
	if len(orders) != 1 || orders[0].Customer == nil || orders[0].Customer.Name != "SQLite Co" || len(orders[0].Items) != 1 {
		t.Fatalf("unexpected hydrated SQLite order graph: %+v", orders)
	}

	// Verify Savepoints on SQLite emit double-quoted SAVEPOINT / ROLLBACK TO SAVEPOINT / RELEASE SAVEPOINT
	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		_ = tx.WithSavepoint(ctx, "sp_sqlite_1", func(sp *rawsql.Tx) error {
			_, _ = sp.Exec(ctx, `INSERT INTO "audit_log" ("msg") VALUES (?)`, "rolled-back")
			return errors.New("rollback savepoint")
		})
		return tx.WithSavepoint(ctx, "sp_sqlite_2", func(sp *rawsql.Tx) error {
			_, execErr := sp.Exec(ctx, `INSERT INTO "audit_log" ("msg") VALUES (?)`, "kept")
			return execErr
		})
	})
	if err != nil {
		t.Fatalf("SQLite WithTx + WithSavepoint failed: %v", err)
	}

	var sawRollbackSP, sawReleaseSP bool
	for _, rq := range conn.recordedQueries() {
		if strings.Contains(rq.SQL, "`") || strings.Contains(rq.SQL, "$1") {
			t.Fatalf("SQLite query leaked non-SQLite quoting or dollar placeholder: %s", rq.SQL)
		}
		if rq.SQL == `ROLLBACK TO SAVEPOINT "sp_sqlite_1"` {
			sawRollbackSP = true
		}
		if rq.SQL == `RELEASE SAVEPOINT "sp_sqlite_2"` {
			sawReleaseSP = true
		}
	}
	if !sawRollbackSP || !sawReleaseSP {
		t.Fatalf("missing SQLite savepoint statements: sawRollback=%v sawRelease=%v", sawRollbackSP, sawReleaseSP)
	}
}

func TestUpgrade6_ModelLevelAfterCommitObserversAndNestedSavepoints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var nextID int64 = 100
	var idMu sync.Mutex
	conn := &ormMockConnector{
		execFn: func(_ string, _ []driver.Value, _ bool) (int64, int64, error) {
			return 0, 1, nil
		},
		queryFn: func(q string, _ []driver.Value, _ bool) ([]string, [][]driver.Value, error) {
			if strings.HasPrefix(q, `INSERT INTO "hook_records"`) {
				idMu.Lock()
				nextID++
				id := nextID
				idMu.Unlock()
				return []string{"id"}, [][]driver.Value{{id}}, nil
			}
			return []string{"id"}, nil, nil
		},
	}

	stdDB := sql.OpenDB(conn)
	defer stdDB.Close()
	db, err := rawsql.OpenDB(stdDB, rawsql.SQLite)
	if err != nil {
		t.Fatalf("OpenDB failed: %v", err)
	}
	defer db.Close()

	var evMu sync.Mutex
	var events []string
	pushEvent := func(ev string) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	}
	snapshotEvents := func() []string {
		evMu.Lock()
		defer evMu.Unlock()
		return slices.Clone(events)
	}
	resetEvents := func() {
		evMu.Lock()
		events = nil
		evMu.Unlock()
	}

	rawsql.RegisterModelObserver(db, rawsql.ModelObserver[sqliteHookRecord]{
		AfterCommitCreate: func(_ context.Context, m *sqliteHookRecord) error {
			pushEvent("obs.AfterCommitCreate:" + m.Title)
			return nil
		},
		AfterCommitUpdate: func(_ context.Context, m *sqliteHookRecord) error {
			pushEvent("obs.AfterCommitUpdate:" + m.Title)
			return nil
		},
		AfterCommitSave: func(_ context.Context, m *sqliteHookRecord) error {
			pushEvent("obs.AfterCommitSave:" + m.Title)
			return nil
		},
		AfterCommitDelete: func(_ context.Context, m *sqliteHookRecord) error {
			pushEvent("obs.AfterCommitDelete:" + m.Title)
			return nil
		},
	})

	// Case A: Auto-commit execution on *DB fires AfterCommitCreate/Save, AfterCommitUpdate/Save, and AfterCommitDelete immediately.
	autoRec := sqliteHookRecord{TenantID: 1, Title: "auto", mu: &evMu, events: &events}
	if err := rawsql.Model[sqliteHookRecord](db).ForTenant(int64(1)).Create(ctx, &autoRec); err != nil {
		t.Fatalf("auto-commit Create failed: %v", err)
	}
	if err := rawsql.Model[sqliteHookRecord](db).ForTenant(int64(1)).PatchModel(ctx, &autoRec, rawsql.NewPatch[sqliteHookRecord]().Set("title", "auto-v2")); err != nil {
		t.Fatalf("auto-commit PatchModel failed: %v", err)
	}
	if err := rawsql.Model[sqliteHookRecord](db).ForTenant(int64(1)).DeleteModel(ctx, &autoRec); err != nil {
		t.Fatalf("auto-commit DeleteModel failed: %v", err)
	}
	wantAuto := []string{
		"struct.AfterCommitCreate:auto",
		"obs.AfterCommitCreate:auto",
		"struct.AfterCommitSave:auto",
		"obs.AfterCommitSave:auto",
		"struct.AfterCommitUpdate:auto-v2",
		"obs.AfterCommitUpdate:auto-v2",
		"struct.AfterCommitSave:auto-v2",
		"obs.AfterCommitSave:auto-v2",
		"struct.AfterCommitDelete:auto-v2",
		"obs.AfterCommitDelete:auto-v2",
	}
	if got := snapshotEvents(); !slices.Equal(got, wantAuto) {
		t.Fatalf("auto-commit events = %v, want %v", got, wantAuto)
	}

	// Case B: Rolled-back *Tx MUST NOT fire any AfterCommit* observers!
	resetEvents()
	rbErr := rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		rec := sqliteHookRecord{TenantID: 1, Title: "rolled-back-tx", mu: &evMu, events: &events}
		if err := rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).Create(ctx, &rec); err != nil {
			return err
		}
		if err := rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).PatchModel(ctx, &rec, rawsql.NewPatch[sqliteHookRecord]().Set("count", int64(5))); err != nil {
			return err
		}
		if err := rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).DeleteModel(ctx, &rec); err != nil {
			return err
		}
		if len(snapshotEvents()) != 0 {
			t.Fatalf("AfterCommit* fired prematurely inside uncommitted Tx: %v", snapshotEvents())
		}
		return errors.New("abort outer tx")
	})
	if rbErr == nil {
		t.Fatal("expected rollback error")
	}
	if got := snapshotEvents(); len(got) != 0 {
		t.Fatalf("rolled-back Tx MUST fire 0 AfterCommit* events, got %v", got)
	}

	// Case C: ErrUncertainCommit MUST NOT fire AfterCommit* observers!
	conn.mu.Lock()
	conn.commitErr = io.ErrUnexpectedEOF
	conn.mu.Unlock()
	uncertainErr := rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		rec := sqliteHookRecord{TenantID: 1, Title: "uncertain-tx", mu: &evMu, events: &events}
		return rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).Create(ctx, &rec)
	})
	conn.mu.Lock()
	conn.commitErr = nil
	conn.mu.Unlock()
	if !errors.Is(uncertainErr, rawsql.ErrUncertainCommit) {
		t.Fatalf("expected ErrUncertainCommit, got %v", uncertainErr)
	}
	if got := snapshotEvents(); len(got) != 0 {
		t.Fatalf("ErrUncertainCommit MUST fire 0 AfterCommit* events, got %v", got)
	}

	// Case D: Confirmed *Tx with committed NestedTx + rolled-back NestedTx + rolled-back WithSavepoint:
	//   - Rolled-back NestedTx and rolled-back WithSavepoint AfterCommit* hooks are truncated!
	//   - Committed NestedTx AfterCommit* hooks DO NOT fire upon NestedTx.Commit(), and DO fire once after outermost Tx.Commit()!
	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		outerRec := sqliteHookRecord{TenantID: 1, Title: "outer", mu: &evMu, events: &events}
		if err := rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).Create(ctx, &outerRec); err != nil {
			return err
		}

		// 1. NestedTx that commits (releases savepoint): must defer AfterCommit until outer Tx commits!
		ntxKeep, err := tx.BeginNested(ctx, "sp_nested_keep")
		if err != nil {
			return err
		}
		keptRec := sqliteHookRecord{TenantID: 1, Title: "nested-kept", mu: &evMu, events: &events}
		if err := rawsql.Model[sqliteHookRecord](ntxKeep).ForTenant(int64(1)).Create(ctx, &keptRec); err != nil {
			return err
		}
		if err := ntxKeep.Commit(ctx); err != nil {
			return err
		}
		if len(snapshotEvents()) != 0 {
			t.Fatalf("NestedTx.Commit() fired AfterCommit prematurely before outermost Tx.Commit(): %v", snapshotEvents())
		}

		// 2. NestedTx that rolls back via RollbackTo: must truncate its AfterCommit hooks!
		ntxAbort, err := tx.BeginNested(ctx, "sp_nested_abort")
		if err != nil {
			return err
		}
		abortedRec := sqliteHookRecord{TenantID: 1, Title: "nested-aborted", mu: &evMu, events: &events}
		if err := rawsql.Model[sqliteHookRecord](ntxAbort).ForTenant(int64(1)).Create(ctx, &abortedRec); err != nil {
			return err
		}
		if err := ntxAbort.Rollback(ctx); err != nil {
			return err
		}

		// 3. WithSavepoint that fails: must also truncate its AfterCommit hooks!
		_ = tx.WithSavepoint(ctx, "sp_with_abort", func(spTx *rawsql.Tx) error {
			spRec := sqliteHookRecord{TenantID: 1, Title: "sp-aborted", mu: &evMu, events: &events}
			if err := rawsql.Model[sqliteHookRecord](spTx).ForTenant(int64(1)).Create(ctx, &spRec); err != nil {
				return err
			}
			return errors.New("rollback sp_with_abort")
		})

		// 4. Update outerRec after savepoint rollbacks and verify nothing has fired before outer Commit
		if err := rawsql.Model[sqliteHookRecord](tx).ForTenant(int64(1)).PatchModel(ctx, &outerRec, rawsql.NewPatch[sqliteHookRecord]().Set("title", "outer-final")); err != nil {
			return err
		}
		if len(snapshotEvents()) != 0 {
			t.Fatalf("AfterCommit* fired before outer Tx.Commit(): %v", snapshotEvents())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer WithTx failed: %v", err)
	}

	// Note: outerRec's Title was updated in-place to "outer-final" before outer Commit ran,
	// and neither "nested-aborted" nor "sp-aborted" may appear anywhere!
	got := snapshotEvents()
	for _, ev := range got {
		if strings.Contains(ev, "nested-aborted") || strings.Contains(ev, "sp-aborted") {
			t.Fatalf("rolled-back savepoint leaked AfterCommit event %q in %v", ev, got)
		}
	}
	wantCommitted := []string{
		"struct.AfterCommitCreate:outer-final",
		"obs.AfterCommitCreate:outer-final",
		"struct.AfterCommitSave:outer-final",
		"obs.AfterCommitSave:outer-final",
		"struct.AfterCommitCreate:nested-kept",
		"obs.AfterCommitCreate:nested-kept",
		"struct.AfterCommitSave:nested-kept",
		"obs.AfterCommitSave:nested-kept",
		"struct.AfterCommitUpdate:outer-final",
		"obs.AfterCommitUpdate:outer-final",
		"struct.AfterCommitSave:outer-final",
		"obs.AfterCommitSave:outer-final",
	}
	if !slices.Equal(got, wantCommitted) {
		t.Fatalf("committed events = %v, want %v", got, wantCommitted)
	}
}
