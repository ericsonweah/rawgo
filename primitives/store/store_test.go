package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestTransactionsDurabilityWALRecoveryAndRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	ctx := context.Background()
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name: "users",
			Columns: []store.ColumnDef{
				{Name: "email", Required: true, Unique: true},
				{Name: "role", Required: true, Default: "member"},
			},
		}); err != nil {
			return err
		}
		_, err := tx.Insert("users", store.Record{
			"id":    "u-1",
			"email": "alice@example.com",
		})
		return err
	})
	if err != nil {
		t.Fatalf("initial tx: %v", err)
	}

	// 1. Verify unique constraint violation causes full transaction rollback
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Insert("users", store.Record{
			"id":    "u-2",
			"email": "bob@example.com",
		}); err != nil {
			return err
		}
		// Duplicate email must fail and roll back u-2 as well!
		_, err := tx.Insert("users", store.Record{
			"id":    "u-3",
			"email": "alice@example.com",
		})
		return err
	})
	if !errors.Is(err, store.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation, got %v", err)
	}

	// Confirm u-2 was rolled back
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Get("users", "u-2"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("u-2 should have been rolled back, got err=%v", err)
		}
		return nil
	})

	// 2. Simulate crash after WAL sync but before checkpoint, plus truncated WAL tail
	db.SetFaultHook(func(stage string) error {
		if stage == "pre_checkpoint" {
			return errors.New("simulated checkpoint interruption")
		}
		return nil
	})
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		_, err := tx.Insert("users", store.Record{
			"id":    "u-2",
			"email": "bob@example.com",
			"role":  "admin",
		})
		return err
	})
	if err != nil {
		t.Fatalf("wal-committed tx: %v", err)
	}
	_ = db.Close()

	// Append a partial/corrupt trailing line to store.wal to simulate mid-write power loss
	walPath := filepath.Join(dir, "store.wal")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	_, _ = wf.WriteString(`{"tx_id":999,"tables":{"users":`)
	_ = wf.Close()

	// Reopen database and verify WAL replay recovers u-2 and ignores corrupt tail
	db2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen after crash: %v", err)
	}
	defer db2.Close()

	err = db2.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("users", "u-2")
		if err != nil {
			return err
		}
		if rec.String("email") != "bob@example.com" || rec.String("role") != "admin" {
			t.Errorf("recovered record mismatch: %+v", rec)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read recovered u-2: %v", err)
	}
}

func TestMigrationsEvolutionIdempotencyRollbackAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	m1 := store.Migration{
		Version: 1,
		Name:    "create_projects",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{
				Name: "projects",
				Columns: []store.ColumnDef{
					{Name: "name", Required: true, Unique: true},
				},
			}); err != nil {
				return err
			}
			_, err := tx.Insert("projects", store.Record{"id": "p-1", "name": "Core Platform"})
			return err
		},
	}
	m2 := store.Migration{
		Version: 2,
		Name:    "add_projects_tier_column",
		Up: func(tx *store.Tx) error {
			return tx.AlterTableAddColumn("projects", store.ColumnDef{
				Name:     "tier",
				Required: true,
				Default:  "tier-1",
			})
		},
	}

	migrator, err := store.NewMigrator(db, m2, m1)
	if err != nil {
		t.Fatalf("NewMigrator: %v", err)
	}
	applied, err := migrator.Up(ctx)
	if err != nil || applied != 2 {
		t.Fatalf("Up(1): applied=%d, err=%v", applied, err)
	}

	// Repeat execution must be a no-op (applied == 0)
	appliedAgain, err := migrator.Up(ctx)
	if err != nil || appliedAgain != 0 {
		t.Fatalf("repeat Up: applied=%d, err=%v", appliedAgain, err)
	}

	// Verify existing row p-1 received default value "tier-1" from migration v2
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("projects", "p-1")
		if err != nil {
			t.Fatalf("Get p-1: %v", err)
		}
		if rec.String("tier") != "tier-1" {
			t.Errorf("p-1 tier = %q, want tier-1", rec.String("tier"))
		}
		return nil
	})

	// Failing migration v3 must roll back its partial table changes and not mark v3 applied
	m3Fail := store.Migration{
		Version: 3,
		Name:    "broken_migration",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{Name: "temp_table"}); err != nil {
				return err
			}
			return errors.New("simulated step failure")
		},
	}
	migratorFail, _ := store.NewMigrator(db, m1, m2, m3Fail)
	if _, err := migratorFail.Up(ctx); err == nil {
		t.Fatal("expected failing migration v3 to return error")
	}
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if tx.HasTable("temp_table") {
			t.Error("temp_table should have been rolled back when migration v3 failed")
		}
		return nil
	})

	// Tampered migration history (changing m1 name/checksum) must fail with ErrMigrationIncompatible
	m1Tampered := m1
	m1Tampered.Name = "tampered_name"
	migratorTampered, _ := store.NewMigrator(db, m1Tampered, m2)
	if _, err := migratorTampered.Up(ctx); !errors.Is(err, store.ErrMigrationIncompatible) {
		t.Errorf("expected ErrMigrationIncompatible for tampered migration, got %v", err)
	}
}

func TestSecondaryIndexesReversibleMigrationsAndCompact(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	m1 := store.Migration{
		Version: 1,
		Name:    "create_incidents_with_index",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "incidents",
				Columns: []store.ColumnDef{
					{Name: "code", Required: true, Unique: true},
					{Name: "severity", Required: true, Index: true},
					{Name: "notes", Required: false},
				},
			})
		},
		Down: func(tx *store.Tx) error {
			return tx.DropTable("incidents")
		},
	}
	m2 := store.Migration{
		Version: 2,
		Name:    "create_audit_logs",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "audit_logs",
				Columns: []store.ColumnDef{
					{Name: "action", Required: true, Index: true},
				},
			})
		},
		Down: func(tx *store.Tx) error {
			return tx.DropTable("audit_logs")
		},
	}

	mg, err := store.NewMigrator(db, m1, m2)
	if err != nil {
		t.Fatalf("NewMigrator: %v", err)
	}
	if n, err := mg.Up(ctx); err != nil || n != 2 {
		t.Fatalf("Up: n=%d, err=%v", n, err)
	}

	// Insert rows and verify FindByIndex O(1) lookup across Insert, Update, and Delete
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-1", "code": "INC-101", "severity": "critical"}); err != nil {
			return err
		}
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-2", "code": "INC-102", "severity": "critical"}); err != nil {
			return err
		}
		if _, err := tx.Insert("incidents", store.Record{"id": "inc-3", "code": "INC-103", "severity": "low"}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("insert incidents: %v", err)
	}

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		crit, err := tx.FindByIndex("incidents", "severity", "critical")
		if err != nil || len(crit) != 2 {
			t.Fatalf("FindByIndex(severity=critical): len=%d, err=%v", len(crit), err)
		}
		byCode, err := tx.FindByIndex("incidents", "code", "INC-102")
		if err != nil || len(byCode) != 1 || byCode[0].String("id") != "inc-2" {
			t.Fatalf("FindByIndex(code=INC-102): %+v, err=%v", byCode, err)
		}
		if _, err := tx.FindByIndex("incidents", "notes", "unindexed"); !errors.Is(err, store.ErrSchemaViolation) {
			t.Errorf("expected ErrSchemaViolation on unindexed column lookup, got %v", err)
		}
		return nil
	})

	// Update inc-2 severity -> high and delete inc-1; index must reflect both changes
	_ = db.WithTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Update("incidents", "inc-2", map[string]any{"severity": "high"}); err != nil {
			return err
		}
		return tx.Delete("incidents", "inc-1")
	})

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		crit, _ := tx.FindByIndex("incidents", "severity", "critical")
		if len(crit) != 0 {
			t.Errorf("expected 0 critical incidents after update+delete, got %d", len(crit))
		}
		high, _ := tx.FindByIndex("incidents", "severity", "high")
		if len(high) != 1 || high[0].String("id") != "inc-2" {
			t.Errorf("expected inc-2 in high index, got %+v", high)
		}
		return nil
	})

	// Test Compact
	if err := db.Compact(ctx); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	// Test Down(1) -> rolls back v2 (audit_logs), keeps v1 (incidents)
	rolledBack, err := mg.Down(ctx, 1)
	if err != nil || rolledBack != 1 {
		t.Fatalf("Down(1): rolledBack=%d, err=%v", rolledBack, err)
	}
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		if tx.HasTable("audit_logs") {
			t.Error("audit_logs should have been dropped by v2 Down migration")
		}
		if !tx.HasTable("incidents") {
			t.Error("incidents should still exist after rolling back only 1 step")
		}
		return nil
	})

	// Re-apply Up() -> should re-run v2 only (applied == 1)
	reapplied, err := mg.Up(ctx)
	if err != nil || reapplied != 1 {
		t.Fatalf("re-apply Up: reapplied=%d, err=%v", reapplied, err)
	}
}

func TestFluentQueryBuilderIndexAccelerationAndPagination(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	err = db.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name: "incidents",
			Columns: []store.ColumnDef{
				{Name: "code", Required: true, Unique: true},
				{Name: "severity", Required: true, Index: true},
				{Name: "status", Required: true},
			},
		}); err != nil {
			return err
		}
		rows := []store.Record{
			{"id": "inc-1", "code": "INC-101", "severity": "critical", "status": "open"},
			{"id": "inc-2", "code": "INC-102", "severity": "critical", "status": "open"},
			{"id": "inc-3", "code": "INC-103", "severity": "critical", "status": "resolved"},
			{"id": "inc-4", "code": "INC-104", "severity": "high", "status": "open"},
			{"id": "inc-5", "code": "INC-105", "severity": "Critical", "status": "open"},
			{"id": "inc-6", "code": "INC-106", "severity": "critical", "status": "open"},
		}
		for _, r := range rows {
			if _, err := tx.Insert("incidents", r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed incidents: %v", err)
	}

	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		// Indexed WhereEq("severity", "critical") + unindexed WhereEq("status", "open") + OrderBy("code", true)
		qb := tx.Query("incidents").
			WhereEq("severity", "critical").
			WhereEq("status", "open").
			OrderBy("code", true)

		total, err := qb.Count()
		if err != nil || total != 3 {
			t.Fatalf("Count = %d, err = %v (want 3: inc-6, inc-2, inc-1)", total, err)
		}

		page1, err := qb.Paginate(1, 2)
		if err != nil {
			t.Fatalf("Paginate(1, 2): %v", err)
		}
		if page1.Total != 3 || page1.TotalPages != 2 || !page1.HasNext || page1.HasPrev || len(page1.Items) != 2 {
			t.Fatalf("unexpected page1 metadata: %+v", page1)
		}
		if page1.Items[0].String("code") != "INC-106" || page1.Items[1].String("code") != "INC-102" {
			t.Errorf("page1 items = %+v, want INC-106 then INC-102", page1.Items)
		}

		page2, err := qb.Paginate(2, 2)
		if err != nil {
			t.Fatalf("Paginate(2, 2): %v", err)
		}
		if page2.HasNext || !page2.HasPrev || len(page2.Items) != 1 || page2.Items[0].String("code") != "INC-101" {
			t.Errorf("unexpected page2: %+v", page2)
		}
		return nil
	})
}

type ORMUser struct {
	ID          string      `db:"id,primary"`
	Email       string      `db:"email,required,unique"`
	Name        string      `db:"name,required,index"`
	Role        string      `db:"role,default=member,index"`
	HookTrace   string      `db:"hook_trace"`
	CreatedAt   time.Time   `db:"created_at,auto_now_add"`
	UpdatedAt   time.Time   `db:"updated_at,auto_now"`
	DeletedAt   *time.Time  `db:"deleted_at,soft_delete"`
	Profile     *ORMProfile `db:"-,has_one,foreign_key=user_id"`
	Posts       []ORMPost   `db:"-,has_many,foreign_key=user_id"`
}

func (ORMUser) TableName() string { return "orm_users" }

func (u *ORMUser) BeforeCreate(ctx context.Context) error {
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	u.HookTrace += "+before_create"
	return nil
}

func (u *ORMUser) AfterCreate(ctx context.Context) error {
	u.HookTrace += "+after_create"
	return nil
}

func (u *ORMUser) BeforeSave(ctx context.Context) error {
	if !strings.Contains(u.HookTrace, "before_save") {
		u.HookTrace += "+before_save"
	}
	return nil
}

type ORMProfile struct {
	ID     string `db:"id,primary"`
	UserID string `db:"user_id,required,index"`
	Bio    string `db:"bio,required"`
}

func (ORMProfile) TableName() string { return "orm_profiles" }

type ORMTag struct {
	ID   string `db:"id,primary"`
	Name string `db:"name,required,unique"`
}

func (ORMTag) TableName() string { return "orm_tags" }

type ORMPost struct {
	ID      string   `db:"id,primary"`
	UserID  string   `db:"user_id,required,index"`
	Title   string   `db:"title,required"`
	Status  string   `db:"status,default=draft,index"`
	Author  *ORMUser `db:"-,belongs_to,foreign_key=user_id"`
	Tags    []ORMTag `db:"-,many_to_many,pivot=orm_post_tags,foreign_key=post_id,related_key=tag_id"`
}

func (ORMPost) TableName() string { return "orm_posts" }

func TestORMModelsHooksSoftDeletesScopesAndEagerLoading(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	// 1. AutoMigrate struct models + pivot table
	if err := store.AutoMigrate[ORMUser](ctx, db); err != nil {
		t.Fatalf("AutoMigrate ORMUser: %v", err)
	}
	if err := store.AutoMigrate[ORMProfile](ctx, db); err != nil {
		t.Fatalf("AutoMigrate ORMProfile: %v", err)
	}
	if err := store.AutoMigrate[ORMTag](ctx, db); err != nil {
		t.Fatalf("AutoMigrate ORMTag: %v", err)
	}
	if err := store.AutoMigrate[ORMPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate ORMPost: %v", err)
	}
	err = db.Schema().Create(ctx, "orm_post_tags", func(bp *store.Blueprint) {
		bp.ID("id")
		bp.String("post_id").NotNull().Index()
		bp.String("tag_id").NotNull().Index()
	})
	if err != nil {
		t.Fatalf("create pivot table: %v", err)
	}

	// 2. Create users with lifecycle hooks & auto timestamps
	alice := &ORMUser{Email: "  ALICE@RAWGO.DEV ", Name: "Alice Commander", Role: "admin"}
	if err := store.Model[ORMUser](db).Create(ctx, alice); err != nil {
		t.Fatalf("Create alice: %v", err)
	}
	if alice.ID == "" || alice.Email != "alice@rawgo.dev" {
		t.Fatalf("expected generated ID and normalized email, got ID=%q Email=%q", alice.ID, alice.Email)
	}
	if !strings.Contains(alice.HookTrace, "before_create") || !strings.Contains(alice.HookTrace, "after_create") || !strings.Contains(alice.HookTrace, "before_save") {
		t.Fatalf("expected lifecycle hooks to run, got HookTrace=%q", alice.HookTrace)
	}
	if alice.CreatedAt.IsZero() || alice.UpdatedAt.IsZero() {
		t.Fatalf("expected auto timestamps to be populated, got CreatedAt=%v UpdatedAt=%v", alice.CreatedAt, alice.UpdatedAt)
	}

	bob := &ORMUser{Email: "bob@rawgo.dev", Name: "Bob Operator"}
	if err := store.Model[ORMUser](db).Create(ctx, bob); err != nil {
		t.Fatalf("Create bob: %v", err)
	}

	// 3. Seed profile, tags, and posts for zero-N+1 Eager Loading
	if err := store.Model[ORMProfile](db).Create(ctx, &ORMProfile{UserID: alice.ID, Bio: "Principal Systems Architect"}); err != nil {
		t.Fatalf("Create profile: %v", err)
	}
	tagGo := &ORMTag{Name: "golang"}
	tagZeroDep := &ORMTag{Name: "zero-dep"}
	_ = store.Model[ORMTag](db).Create(ctx, tagGo)
	_ = store.Model[ORMTag](db).Create(ctx, tagZeroDep)

	post1 := &ORMPost{UserID: alice.ID, Title: "RawGo ORM Architecture", Status: "published"}
	post2 := &ORMPost{UserID: alice.ID, Title: "Draft Notes", Status: "draft"}
	_ = store.Model[ORMPost](db).Create(ctx, post1)
	_ = store.Model[ORMPost](db).Create(ctx, post2)

	_, err = db.ExecSQL(ctx, `INSERT INTO orm_post_tags (id, post_id, tag_id) VALUES (?, ?, ?)`, "pt-1", post1.ID, tagGo.ID)
	if err != nil {
		t.Fatalf("insert pivot 1: %v", err)
	}
	_, err = db.ExecSQL(ctx, `INSERT INTO orm_post_tags (id, post_id, tag_id) VALUES (?, ?, ?)`, "pt-2", post1.ID, tagZeroDep.ID)
	if err != nil {
		t.Fatalf("insert pivot 2: %v", err)
	}

	// 4. Test Eager Loading: User -> With("Profile", "Posts")
	loadedAlice, err := store.Model[ORMUser](db).With("Profile", "Posts").Find(ctx, alice.ID)
	if err != nil {
		t.Fatalf("Find alice with relations: %v", err)
	}
	if loadedAlice.Profile == nil || loadedAlice.Profile.Bio != "Principal Systems Architect" {
		t.Fatalf("expected eager-loaded Profile, got %+v", loadedAlice.Profile)
	}
	if len(loadedAlice.Posts) != 2 {
		t.Fatalf("expected 2 eager-loaded Posts on Alice, got %d", len(loadedAlice.Posts))
	}

	// 5. Test Eager Loading: Post -> With("Author", "Tags") + Reusable Scope
	publishedScope := func(q *store.ModelQuery[ORMPost]) *store.ModelQuery[ORMPost] {
		return q.WhereEq("status", "published")
	}
	publishedPosts, err := store.Model[ORMPost](db).
		Scopes(publishedScope).
		With("Author", "Tags").
		Get(ctx)
	if err != nil {
		t.Fatalf("Get published posts: %v", err)
	}
	if len(publishedPosts) != 1 || publishedPosts[0].Title != "RawGo ORM Architecture" {
		t.Fatalf("expected 1 published post, got %+v", publishedPosts)
	}
	if publishedPosts[0].Author == nil || publishedPosts[0].Author.Email != "alice@rawgo.dev" {
		t.Fatalf("expected eager-loaded Author alice@rawgo.dev, got %+v", publishedPosts[0].Author)
	}
	if len(publishedPosts[0].Tags) != 2 {
		t.Fatalf("expected 2 eager-loaded many_to_many Tags on post1, got %+v", publishedPosts[0].Tags)
	}

	// 6. Test Soft Deletes, WithTrashed, OnlyTrashed, Restore, and ForceDelete
	if err := store.Model[ORMUser](db).Delete(ctx, bob.ID); err != nil {
		t.Fatalf("Soft delete bob: %v", err)
	}
	activeUsers, err := store.Model[ORMUser](db).Get(ctx)
	if err != nil || len(activeUsers) != 1 {
		t.Fatalf("expected 1 active user after soft-deleting bob, got %d (err=%v)", len(activeUsers), err)
	}
	allUsers, err := store.Model[ORMUser](db).WithTrashed().Get(ctx)
	if err != nil || len(allUsers) != 2 {
		t.Fatalf("expected 2 users with WithTrashed(), got %d", len(allUsers))
	}
	trashedUsers, err := store.Model[ORMUser](db).OnlyTrashed().Get(ctx)
	if err != nil || len(trashedUsers) != 1 || trashedUsers[0].ID != bob.ID {
		t.Fatalf("expected bob in OnlyTrashed(), got %+v", trashedUsers)
	}
	if err := store.Model[ORMUser](db).Restore(ctx, bob.ID); err != nil {
		t.Fatalf("Restore bob: %v", err)
	}
	activeAfterRestore, _ := store.Model[ORMUser](db).Count(ctx)
	if activeAfterRestore != 2 {
		t.Fatalf("expected 2 active users after Restore, got %d", activeAfterRestore)
	}
	if err := store.Model[ORMUser](db).ForceDelete(ctx, bob.ID); err != nil {
		t.Fatalf("ForceDelete bob: %v", err)
	}
	totalAfterForce, _ := store.Model[ORMUser](db).WithTrashed().Count(ctx)
	if totalAfterForce != 1 {
		t.Fatalf("expected 1 total user after ForceDelete, got %d", totalAfterForce)
	}
}

func TestEmbeddedSQLEngineJoinsGroupByHavingAndTransactions(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	sqlDB := db.OpenSQL()
	defer sqlDB.Close()

	ctx := context.Background()

	// 1. DDL: CREATE TABLE & ALTER TABLE
	_, err = sqlDB.ExecContext(ctx, `
		CREATE TABLE departments (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL UNIQUE
		)
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE departments: %v", err)
	}
	_, err = sqlDB.ExecContext(ctx, `
		CREATE TABLE employees (
			id TEXT PRIMARY KEY,
			dept_id TEXT NOT NULL INDEX,
			name TEXT NOT NULL,
			salary INT NOT NULL DEFAULT 100
		)
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE employees: %v", err)
	}
	_, err = sqlDB.ExecContext(ctx, `ALTER TABLE employees ADD COLUMN level TEXT DEFAULT 'L4'`)
	if err != nil {
		t.Fatalf("ALTER TABLE employees: %v", err)
	}

	// 2. DML: Parameterized INSERT & INSERT ... RETURNING
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO departments (id, name) VALUES ($1, $2), ($3, $4)`,
		"d-eng", "Engineering", "d-ops", "Operations")
	if err != nil {
		t.Fatalf("INSERT departments: %v", err)
	}

	var returnedID, returnedLevel string
	err = sqlDB.QueryRowContext(ctx,
		`INSERT INTO employees (id, dept_id, name, salary) VALUES ($1, $2, $3, $4) RETURNING id, level`,
		"e-1", "d-eng", "Alice", 180).Scan(&returnedID, &returnedLevel)
	if err != nil {
		t.Fatalf("INSERT ... RETURNING: %v", err)
	}
	if returnedID != "e-1" || returnedLevel != "L4" {
		t.Fatalf("RETURNING got id=%q level=%q, want e-1 / L4", returnedID, returnedLevel)
	}

	_, err = sqlDB.ExecContext(ctx, `INSERT INTO employees (id, dept_id, name, salary, level) VALUES (?, ?, ?, ?, ?), (?, ?, ?, ?, ?)`,
		"e-2", "d-eng", "Bob", 160, "L5",
		"e-3", "d-ops", "Charlie", 120, "L4",
	)
	if err != nil {
		t.Fatalf("INSERT e-2, e-3: %v", err)
	}

	// 3. SELECT with INNER JOIN, WHERE, ORDER BY
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT e.name, d.name AS dept_name, e.salary
		FROM employees e
		INNER JOIN departments d ON e.dept_id = d.id
		WHERE e.salary >= $1
		ORDER BY e.salary DESC
	`, 150)
	if err != nil {
		t.Fatalf("SELECT JOIN: %v", err)
	}
	defer rows.Close()

	var joined []string
	for rows.Next() {
		var empName, deptName string
		var sal int
		if err := rows.Scan(&empName, &deptName, &sal); err != nil {
			t.Fatalf("Scan joined row: %v", err)
		}
		joined = append(joined, fmt.Sprintf("%s:%s:%d", empName, deptName, sal))
	}
	if len(joined) != 2 || joined[0] != "Alice:Engineering:180" || joined[1] != "Bob:Engineering:160" {
		t.Fatalf("unexpected JOIN result: %+v", joined)
	}

	// 4. SELECT with GROUP BY, HAVING, and Aggregates (COUNT, SUM, AVG, MAX)
	var deptID string
	var headcount int
	var totalSal, maxSal float64
	err = sqlDB.QueryRowContext(ctx, `
		SELECT dept_id, COUNT(*) AS cnt, SUM(salary) AS total_sal, MAX(salary) AS max_sal
		FROM employees
		GROUP BY dept_id
		HAVING COUNT(*) >= 2
	`).Scan(&deptID, &headcount, &totalSal, &maxSal)
	if err != nil {
		t.Fatalf("GROUP BY HAVING query: %v", err)
	}
	if deptID != "d-eng" || headcount != 2 || totalSal != 340 || maxSal != 180 {
		t.Fatalf("unexpected GROUP BY aggregate: dept=%q cnt=%d sum=%v max=%v", deptID, headcount, totalSal, maxSal)
	}

	// 5. Transactions via database/sql (BeginTx, Rollback, Commit)
	sqlTx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := sqlTx.ExecContext(ctx, `UPDATE employees SET salary = 999 WHERE id = 'e-1'`); err != nil {
		t.Fatalf("tx UPDATE: %v", err)
	}
	if err := sqlTx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	var salAfterRollback int
	_ = sqlDB.QueryRowContext(ctx, `SELECT salary FROM employees WHERE id = 'e-1'`).Scan(&salAfterRollback)
	if salAfterRollback != 180 {
		t.Fatalf("expected salary=180 after Rollback, got %d", salAfterRollback)
	}
}

func TestPGWireProtocolSCRAMSHA256DriverAndServer(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	// Start in-process PostgreSQL v3.0 wire-protocol server with SCRAM-SHA-256 auth
	pgSrv, err := store.NewTestPGServer(db, "rawgo_pg", "s3cr3t-scram-key", store.PGAuthSCRAMSHA256)
	if err != nil {
		t.Fatalf("NewTestPGServer: %v", err)
	}
	defer pgSrv.Close()

	ctx := context.Background()

	// 1. Negative test: wrong SCRAM-SHA-256 password must fail with 28P01
	badDSN := fmt.Sprintf("postgres://rawgo_pg:wrong-password@%s/opsdb?sslmode=disable", pgSrv.Addr())
	badDB, err := sql.Open("rawgo-postgres", badDSN)
	if err != nil {
		t.Fatalf("sql.Open badDSN: %v", err)
	}
	defer badDB.Close()
	if err := badDB.PingContext(ctx); err == nil || !strings.Contains(err.Error(), "28P01") {
		t.Fatalf("expected SCRAM-SHA-256 auth failure 28P01, got %v", err)
	}

	// 2. Positive test: valid SCRAM-SHA-256 authentication & full SQL lifecycle over TCP PGv3 wire protocol
	pgDB, err := sql.Open("rawgo-postgres", pgSrv.DSN("opsdb"))
	if err != nil {
		t.Fatalf("sql.Open pgSrv: %v", err)
	}
	defer pgDB.Close()
	pgDB.SetMaxOpenConns(1)

	if _, err := pgDB.ExecContext(ctx, `CREATE TABLE nodes (id TEXT PRIMARY KEY, hostname TEXT NOT NULL UNIQUE, cpu INT NOT NULL)`); err != nil {
		t.Fatalf("PGWire CREATE TABLE: %v", err)
	}
	if _, err := pgDB.ExecContext(ctx, `INSERT INTO nodes (id, hostname, cpu) VALUES ($1, $2, $3), ($4, $5, $6)`,
		"n-1", "edge-us-east-1", 64,
		"n-2", "edge-eu-west-1", 32,
	); err != nil {
		t.Fatalf("PGWire INSERT: %v", err)
	}

	// Verify transactional rollback over PGv3 wire protocol
	tx, err := pgDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("PGWire BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = $1`, "n-1"); err != nil {
		t.Fatalf("PGWire tx DELETE: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("PGWire Rollback: %v", err)
	}

	var host string
	var cpu int
	err = pgDB.QueryRowContext(ctx, `SELECT hostname, cpu FROM nodes WHERE id = $1`, "n-1").Scan(&host, &cpu)
	if err != nil {
		t.Fatalf("PGWire SELECT after rollback: %v", err)
	}
	if host != "edge-us-east-1" || cpu != 64 {
		t.Fatalf("PGWire unexpected row: host=%q cpu=%d", host, cpu)
	}
}

func TestSchemaBlueprintModelFactoryAndSeederRunner(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	// 1. Schema Blueprint DSL
	err = db.Schema().Create(ctx, "orm_tags", func(table *store.Blueprint) {
		table.ID("id")
		table.String("name").NotNull().Unique()
	})
	if err != nil {
		t.Fatalf("Schema().Create: %v", err)
	}
	if !db.Schema().HasTable(ctx, "orm_tags") {
		t.Fatal("expected HasTable(orm_tags) == true")
	}

	// 2. Model Factory with sequence & State override
	tagFactory := store.NewFactory[ORMTag](db, func(seq int) ORMTag {
		return ORMTag{
			Name: fmt.Sprintf("tag-%d", seq),
		}
	})
	createdTags, err := tagFactory.Count(4).Create(ctx)
	if err != nil || len(createdTags) != 4 {
		t.Fatalf("tagFactory.Count(4).Create: len=%d, err=%v", len(createdTags), err)
	}
	customTags, err := tagFactory.State(func(m *ORMTag) {
		m.Name = "featured-tag"
	}).Count(1).Create(ctx)
	if err != nil || len(customTags) != 1 || customTags[0].Name != "featured-tag" {
		t.Fatalf("tagFactory.State: %+v, err=%v", customTags, err)
	}

	// 3. Idempotent SeederRunner
	seedRuns := 0
	runner := store.NewSeederRunner(db).Register("2026_seed_default_tags", func(ctx context.Context, db *store.DB) error {
		seedRuns++
		return store.Model[ORMTag](db).Create(ctx, &ORMTag{Name: "seeded-production"})
	})
	n1, err := runner.Run(ctx)
	if err != nil || n1 != 1 || seedRuns != 1 {
		t.Fatalf("first SeederRunner.Run: n=%d runs=%d err=%v", n1, seedRuns, err)
	}
	n2, err := runner.Run(ctx)
	if err != nil || n2 != 0 || seedRuns != 1 {
		t.Fatalf("second SeederRunner.Run (idempotent): n=%d runs=%d err=%v", n2, seedRuns, err)
	}
}

func TestTransactionalCommitRollbackHooksAndObserverTelemetry(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()
	ctx := context.Background()

	var observed []string
	db.SetObserver(func(ctx context.Context, eventName string, meta map[string]any) {
		observed = append(observed, eventName)
	})

	if err := store.AutoMigrate[ORMTag](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	// 1. Committed transaction: AfterCommit runs, AfterRollback does NOT run, store.record.inserted + store.tx.committed fire
	var commitHookRan, rollbackHookRan bool
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		tx.AfterCommit(func(ctx context.Context) {
			commitHookRan = true
		})
		tx.AfterRollback(func(ctx context.Context) {
			rollbackHookRan = true
		})
		_, err := tx.Insert("orm_tags", store.Record{"id": "t-1", "name": "alpha"})
		return err
	})
	if err != nil {
		t.Fatalf("committed WithTx: %v", err)
	}
	if !commitHookRan || rollbackHookRan {
		t.Fatalf("expected commitHookRan=true and rollbackHookRan=false, got %v / %v", commitHookRan, rollbackHookRan)
	}

	// 2. Rolled-back transaction: AfterCommit does NOT run, AfterRollback runs, store.record.inserted is NOT emitted for t-2!
	observed = nil
	commitHookRan = false
	rollbackHookRan = false
	err = db.WithTx(ctx, func(tx *store.Tx) error {
		tx.AfterCommit(func(ctx context.Context) {
			commitHookRan = true
		})
		tx.AfterRollback(func(ctx context.Context) {
			rollbackHookRan = true
		})
		if _, err := tx.Insert("orm_tags", store.Record{"id": "t-2", "name": "beta"}); err != nil {
			return err
		}
		return errors.New("abort transaction")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	if commitHookRan || !rollbackHookRan {
		t.Fatalf("expected commitHookRan=false and rollbackHookRan=true on rollback, got %v / %v", commitHookRan, rollbackHookRan)
	}
	if strings.Join(observed, ",") != "store.tx.rolled_back" {
		t.Fatalf("expected only store.tx.rolled_back on aborted tx (no store.record.inserted leak), got %v", observed)
	}

	// 3. SQL execution & query telemetry
	observed = nil
	_, _ = db.ExecSQL(ctx, `INSERT INTO orm_tags (id, name) VALUES (?, ?)`, "t-3", "gamma")
	_, _ = db.QuerySQL(ctx, `SELECT id, name FROM orm_tags WHERE id = ?`, "t-3")
	joined := strings.Join(observed, ",")
	if !strings.Contains(joined, "store.sql.executed") || !strings.Contains(joined, "store.sql.queried") {
		t.Fatalf("expected store.sql.executed and store.sql.queried in observer telemetry, got %v", observed)
	}
}

func TestStoreAgentCheckpointsPersistenceAndMultiTenantRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	tenantAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	tenantBeta := store.WithTenant(context.Background(), "tenant-beta")

	cp1 := store.AgentCheckpointRecord{
		CheckpointID: "run-1:rev-1",
		RunID:        "run-1",
		GraphID:      "triage-graph",
		Revision:     1,
		NodeID:       "intake",
		Reason:       "run.initialized",
		StateJSON:    []byte(`{"run_id":"run-1","status":"running","revision":1}`),
	}
	if err := db.SaveAgentCheckpoint(tenantAlpha, cp1); err != nil {
		t.Fatalf("SaveAgentCheckpoint rev-1: %v", err)
	}

	cp2 := store.AgentCheckpointRecord{
		CheckpointID: "run-1:rev-2",
		RunID:        "run-1",
		GraphID:      "triage-graph",
		Revision:     2,
		NodeID:       "resolve",
		Reason:       "run.completed",
		StateJSON:    []byte(`{"run_id":"run-1","status":"completed","revision":2}`),
	}
	if err := db.SaveAgentCheckpoint(tenantAlpha, cp2); err != nil {
		t.Fatalf("SaveAgentCheckpoint rev-2: %v", err)
	}

	latest, err := db.LoadLatestAgentRun(tenantAlpha, "run-1")
	if err != nil || latest.Revision != 2 || latest.TenantID != "tenant-alpha" {
		t.Fatalf("LoadLatestAgentRun: got %+v err=%v", latest, err)
	}

	rev1, err := db.LoadAgentCheckpoint(tenantAlpha, "run-1", 1)
	if err != nil || rev1.NodeID != "intake" {
		t.Fatalf("LoadAgentCheckpoint(rev=1): got %+v err=%v", rev1, err)
	}

	cps, err := db.ListAgentCheckpoints(tenantAlpha, "run-1")
	if err != nil || len(cps) != 2 || cps[0].Revision != 1 || cps[1].Revision != 2 {
		t.Fatalf("ListAgentCheckpoints: got %+v err=%v", cps, err)
	}

	// Cross-tenant RLS isolation: tenant-beta cannot load or list tenant-alpha's checkpoints
	if _, err := db.LoadLatestAgentRun(tenantBeta, "run-1"); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on LoadLatestAgentRun from tenant-beta, got %v", err)
	}
	if _, err := db.LoadAgentCheckpoint(tenantBeta, "run-1", 1); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on LoadAgentCheckpoint from tenant-beta, got %v", err)
	}
	betaRuns, err := db.ListAgentRuns(tenantBeta, "triage-graph")
	if err != nil || len(betaRuns) != 0 {
		t.Fatalf("expected 0 runs visible to tenant-beta, got %+v (err=%v)", betaRuns, err)
	}
}

func TestStoreSagaExecutionsAndStepIdempotencyWithMultiTenantRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	tenantAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	tenantBeta := store.WithTenant(context.Background(), "tenant-beta")

	execRec := store.SagaExecutionRecord{
		SagaID:        "saga-100",
		SagaName:      "checkout_saga",
		Status:        "pivot_passed",
		PivotIndex:    2,
		PivotPassed:   true,
		CurrentStep:   3,
		Version:       4,
		ExecutionJSON: []byte(`{"saga_id":"saga-100","saga_name":"checkout_saga","status":"pivot_passed","pivot_passed":true}`),
	}
	if err := db.SaveSagaExecution(tenantAlpha, execRec); err != nil {
		t.Fatalf("SaveSagaExecution: %v", err)
	}

	loaded, err := db.LoadSagaExecution(tenantAlpha, "saga-100")
	if err != nil || loaded.SagaID != "saga-100" || loaded.TenantID != "tenant-alpha" || !loaded.PivotPassed {
		t.Fatalf("LoadSagaExecution: got %+v err=%v", loaded, err)
	}

	idemRec := store.SagaIdempotencyRecord{
		IdempotencyKey: "saga-100:forward:0:create_order",
		SagaID:         "saga-100",
		SagaName:       "checkout_saga",
		StepName:       "create_order",
		Phase:          "forward",
		OutputJSON:     []byte(`{"order_id":"ord-100"}`),
	}
	if err := db.SaveSagaStepIdempotency(tenantAlpha, idemRec); err != nil {
		t.Fatalf("SaveSagaStepIdempotency: %v", err)
	}

	loadedIdem, err := db.LoadSagaStepIdempotency(tenantAlpha, "saga-100:forward:0:create_order")
	if err != nil || loadedIdem.StepName != "create_order" || loadedIdem.TenantID != "tenant-alpha" {
		t.Fatalf("LoadSagaStepIdempotency: got %+v err=%v", loadedIdem, err)
	}

	// Cross-tenant RLS isolation: tenant-beta cannot load or overwrite tenant-alpha's saga execution or step idempotency
	if _, err := db.LoadSagaExecution(tenantBeta, "saga-100"); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on LoadSagaExecution from tenant-beta, got %v", err)
	}
	if _, err := db.LoadSagaStepIdempotency(tenantBeta, "saga-100:forward:0:create_order"); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on LoadSagaStepIdempotency from tenant-beta, got %v", err)
	}
	betaList, err := db.ListSagaExecutions(tenantBeta, "checkout_saga", "", 10)
	if err != nil || len(betaList) != 0 {
		t.Fatalf("expected 0 saga executions visible to tenant-beta, got %+v (err=%v)", betaList, err)
	}
}

func TestStoreWorkflowTablesPersistenceAndMultiTenantRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	tenantAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	tenantBeta := store.WithTenant(context.Background(), "tenant-beta")

	runRec := store.WorkflowRunRecord{
		RunID:         "wf-run-1",
		WorkflowName:  "subscription_onboarding",
		Status:        "waiting_signal",
		HistoryLength: 2,
		RunJSON:       []byte(`{"run_id":"wf-run-1","workflow_name":"subscription_onboarding","status":"waiting_signal"}`),
	}
	if err := db.SaveWorkflowRun(tenantAlpha, runRec); err != nil {
		t.Fatalf("SaveWorkflowRun: %v", err)
	}

	loadedRun, found, err := db.LoadWorkflowRun(tenantAlpha, "wf-run-1")
	if err != nil || !found || loadedRun.RunID != "wf-run-1" || loadedRun.TenantID != "tenant-alpha" {
		t.Fatalf("LoadWorkflowRun: found=%v got %+v err=%v", found, loadedRun, err)
	}

	// Cross-tenant RLS isolation
	if _, _, err := db.LoadWorkflowRun(tenantBeta, "wf-run-1"); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on LoadWorkflowRun from tenant-beta, got %v", err)
	}

	// History events
	if _, err := db.AppendWorkflowEvent(tenantAlpha, store.WorkflowEventRecord{
		RunID:     "wf-run-1",
		EventType: "workflow_started",
		StepKey:   "start",
		EventJSON: []byte(`{"event_id":1,"event_type":"workflow_started"}`),
	}); err != nil {
		t.Fatalf("AppendWorkflowEvent: %v", err)
	}
	events, err := db.ListWorkflowEvents(tenantAlpha, "wf-run-1")
	if err != nil || len(events) != 1 || events[0].EventID != 1 {
		t.Fatalf("ListWorkflowEvents: got %+v err=%v", events, err)
	}

	// Signals
	if err := db.SaveWorkflowSignal(tenantAlpha, store.WorkflowSignalRecord{
		ID:         "wf-run-1:kyc_approved:1",
		RunID:      "wf-run-1",
		SignalName: "kyc_approved",
		SignalJSON: []byte(`{"verified":true}`),
	}); err != nil {
		t.Fatalf("SaveWorkflowSignal: %v", err)
	}
	sig, ok, err := db.ConsumeWorkflowSignal(tenantAlpha, "wf-run-1", "kyc_approved")
	if err != nil || !ok || sig.SignalName != "kyc_approved" {
		t.Fatalf("ConsumeWorkflowSignal: ok=%v sig=%+v err=%v", ok, sig, err)
	}
	_, ok2, err := db.ConsumeWorkflowSignal(tenantAlpha, "wf-run-1", "kyc_approved")
	if err != nil || ok2 {
		t.Fatalf("expected second ConsumeWorkflowSignal to return ok=false, got ok=%v err=%v", ok2, err)
	}
}

func TestStoreRaftTablesPersistenceAndMultiTenantRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	tenantAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	tenantBeta := store.WithTenant(context.Background(), "tenant-beta")

	if err := db.SaveRaftHardState(tenantAlpha, store.RaftHardStateRecord{
		NodeID:      "raft-1",
		Term:        3,
		VotedFor:    "raft-1",
		CommitIndex: 5,
	}); err != nil {
		t.Fatalf("SaveRaftHardState: %v", err)
	}
	hs, found, err := db.LoadRaftHardState(tenantAlpha, "raft-1")
	if err != nil || !found || hs.Term != 3 || hs.VotedFor != "raft-1" || hs.CommitIndex != 5 {
		t.Fatalf("LoadRaftHardState: found=%v hs=%+v err=%v", found, hs, err)
	}
	if _, foundBeta, err := db.LoadRaftHardState(tenantBeta, "raft-1"); err != nil || foundBeta {
		t.Fatalf("expected tenant-beta not to see tenant-alpha hard state, got found=%v err=%v", foundBeta, err)
	}

	for i := uint64(1); i <= 4; i++ {
		if err := db.AppendRaftLogEntry(tenantAlpha, store.RaftLogRecord{
			NodeID:      "raft-1",
			Index:       i,
			Term:        1,
			EntryType:   "command",
			Key:         "k",
			CommandJSON: []byte(`{"op":"kv_put","key":"k"}`),
		}); err != nil {
			t.Fatalf("AppendRaftLogEntry(%d): %v", i, err)
		}
	}
	entries, err := db.ListRaftLogEntries(tenantAlpha, "raft-1", 1)
	if err != nil || len(entries) != 4 {
		t.Fatalf("expected 4 log entries, got %d (err=%v)", len(entries), err)
	}

	// Save snapshot at index 3 -> should compact log entries <= 3
	if err := db.SaveRaftSnapshot(tenantAlpha, store.RaftSnapshotRecord{
		NodeID:            "raft-1",
		LastIncludedIndex: 3,
		LastIncludedTerm:  1,
		Peers:             []string{"raft-1", "raft-2", "raft-3"},
		StateJSON:         []byte(`{"kv":{"k":"v"}}`),
	}); err != nil {
		t.Fatalf("SaveRaftSnapshot: %v", err)
	}
	snap, foundSnap, err := db.LoadRaftSnapshot(tenantAlpha, "raft-1")
	if err != nil || !foundSnap || snap.LastIncludedIndex != 3 {
		t.Fatalf("LoadRaftSnapshot: found=%v snap=%+v err=%v", foundSnap, snap, err)
	}
	remaining, err := db.ListRaftLogEntries(tenantAlpha, "raft-1", 1)
	if err != nil || len(remaining) != 1 || remaining[0].Index != 4 {
		t.Fatalf("expected only entry #4 after snapshot compaction, got %+v (err=%v)", remaining, err)
	}

	// Lease persistence
	if err := db.SaveRaftLease(tenantAlpha, store.RaftLeaseRecord{
		Resource:          "lock:orders",
		Owner:             "worker-1",
		FencingToken:      12,
		AcquiredTerm:      3,
		ExpiresAtUnixNano: 9999999999,
	}); err != nil {
		t.Fatalf("SaveRaftLease: %v", err)
	}
	leases, err := db.ListRaftLeases(tenantAlpha)
	if err != nil || len(leases) != 1 || leases[0].FencingToken != 12 {
		t.Fatalf("ListRaftLeases: got %+v err=%v", leases, err)
	}
}

type hybridArticleModel struct {
	ID        string    `db:"id,primary"`
	TenantID  string    `db:"tenant_id,rls"`
	Title     string    `db:"title"`
	Summary   string    `db:"summary"`
	Body      string    `db:"body"`
	Embedding []float32 `db:"embedding"`
}

func (hybridArticleModel) TableName() string { return "hybrid_articles" }

func TestEloquentDeclarativeSearchHybridBM25AndVectorRRFFusionWithRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctxAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	ctxBeta := store.WithTenant(context.Background(), "tenant-beta")
	if err := store.AutoMigrate[hybridArticleModel](ctxAlpha, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	docs := []hybridArticleModel{
		{
			ID:        "art-raft",
			Title:     "Distributed Raft Consensus Engine",
			Summary:   "Leader election, log replication, and linearizable ReadIndex lease reads",
			Body:      "Raft achieves consensus across a quorum of replicated state machines with monotonic fencing tokens.",
			Embedding: []float32{0.95, 0.15, 0.05, 0.0},
		},
		{
			ID:        "art-vector",
			Title:     "Hierarchical Navigable Small World Vector Index",
			Summary:   "Approximate nearest neighbor HNSW graphs and Reciprocal Rank Fusion",
			Body:      "Hybrid retrieval combines lexical BM25F phrase scoring with dense vector embeddings.",
			Embedding: []float32{0.10, 0.92, 0.12, 0.0},
		},
		{
			ID:        "art-otlp",
			Title:     "OpenTelemetry OTLP Binary Wire Protocol",
			Summary:   "Continuous CPU and heap profiler with differential flamegraphs",
			Body:      "Correlates distributed trace spans, slow database queries, and runtime probes.",
			Embedding: []float32{0.05, 0.10, 0.96, 0.0},
		},
	}
	for i := range docs {
		if err := store.Model[hybridArticleModel](db).Create(ctxAlpha, &docs[i]); err != nil {
			t.Fatalf("Create(%s): %v", docs[i].ID, err)
		}
	}
	// Create a doc in tenant-beta to verify RLS isolation
	betaDoc := hybridArticleModel{
		ID:        "art-beta-secret",
		Title:     "Distributed Raft Consensus Engine Secret",
		Summary:   "Leader election and linearizable ReadIndex lease reads",
		Body:      "Confidential tenant-beta document.",
		Embedding: []float32{0.99, 0.05, 0.0, 0.0},
	}
	if err := store.Model[hybridArticleModel](db).Create(ctxBeta, &betaDoc); err != nil {
		t.Fatalf("Create betaDoc: %v", err)
	}

	// Execute declarative SearchHybrid combining exact phrase + BM25F + vector embedding
	q := store.Model[hybridArticleModel](db).SearchHybrid(
		ctxAlpha,
		`"leader election" raft consensus`,
		[]float32{0.92, 0.18, 0.02, 0.0},
	)
	results, err := q.Get(ctxAlpha)
	if err != nil {
		t.Fatalf("SearchHybrid Get: %v", err)
	}
	if len(results) == 0 || results[0].ID != "art-raft" {
		t.Fatalf("expected top hybrid match to be art-raft, got %+v", results)
	}
	for _, r := range results {
		if r.ID == "art-beta-secret" {
			t.Fatalf("RLS violation: tenant-beta record leaked into tenant-alpha SearchHybrid")
		}
	}
	scores := q.LastHybridScores()
	raftScore, ok := scores["art-raft"]
	if !ok || !raftScore.PhraseMatched || raftScore.RRFScore <= 0 || raftScore.LexicalRank != 1 || raftScore.VectorRank != 1 {
		t.Fatalf("expected art-raft to have PhraseMatched=true, LexicalRank=1, VectorRank=1, got %+v", raftScore)
	}
}

func TestStoreLSMAndStreamTablesPersistenceWithMultiTenantRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctxAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	ctxBeta := store.WithTenant(context.Background(), "tenant-beta")

	if err := db.EnsureLSMTables(ctxAlpha); err != nil {
		t.Fatalf("EnsureLSMTables: %v", err)
	}
	if err := db.SaveLSMManifestEntry(ctxAlpha, store.LSMManifestRecord{
		SSTableID:  "sst_L1_000001",
		Level:      1,
		EntryCount: 120,
		ByteSize:   4096,
		MinKey:     "a",
		MaxKey:     "z",
		MaxSeq:     120,
	}); err != nil {
		t.Fatalf("SaveLSMManifestEntry: %v", err)
	}
	if err := db.PutLSMKeyValue(ctxAlpha, store.LSMKVRecord{
		Key:    "cache:user:1",
		Value:  `{"name":"Ada"}`,
		SeqNum: 10,
	}); err != nil {
		t.Fatalf("PutLSMKeyValue: %v", err)
	}
	kv, found, err := db.GetLSMKeyValue(ctxAlpha, "cache:user:1")
	if err != nil || !found || kv.Value != `{"name":"Ada"}` {
		t.Fatalf("GetLSMKeyValue alpha: found=%v kv=%+v err=%v", found, kv, err)
	}
	if _, foundBeta, _ := db.GetLSMKeyValue(ctxBeta, "cache:user:1"); foundBeta {
		t.Fatalf("expected tenant-beta not to see tenant-alpha LSM KV")
	}

	if err := db.EnsureStreamTables(ctxAlpha); err != nil {
		t.Fatalf("EnsureStreamTables: %v", err)
	}
	if err := db.AppendStreamRecord(ctxAlpha, store.StreamLogRecord{
		Topic:     "orders.events",
		Partition: 0,
		Offset:    0,
		Key:       "ord-1",
		ValueJSON: []byte(`{"id":"ord-1"}`),
	}); err != nil {
		t.Fatalf("AppendStreamRecord: %v", err)
	}
	if err := db.SaveStreamConsumerOffset(ctxAlpha, store.StreamConsumerOffsetRecord{
		GroupID:      "cg-orders",
		Topic:        "orders.events",
		Partition:    0,
		NextOffset:   1,
		GenerationID: 1,
		MemberID:     "worker-1",
	}); err != nil {
		t.Fatalf("SaveStreamConsumerOffset: %v", err)
	}
	recsAlpha, err := db.ListStreamRecords(ctxAlpha, "orders.events", 0, 0)
	if err != nil || len(recsAlpha) != 1 {
		t.Fatalf("expected 1 stream record for alpha, got %d err=%v", len(recsAlpha), err)
	}
	recsBeta, err := db.ListStreamRecords(ctxBeta, "orders.events", 0, 0)
	if err != nil || len(recsBeta) != 0 {
		t.Fatalf("expected 0 stream records for beta, got %d err=%v", len(recsBeta), err)
	}
}

type graphMemberModel struct {
	ID       string `db:"id,primary"`
	TenantID string `db:"tenant_id,rls"`
	Name     string `db:"name"`
	Role     string `db:"role"`
}

func (graphMemberModel) TableName() string { return "graph_members" }

func TestStoreGraphPersistenceAndEloquentWhereGraphConnectedWithRLS(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctxAlpha := store.WithTenant(context.Background(), "tenant-alpha")
	ctxBeta := store.WithTenant(context.Background(), "tenant-beta")

	if err := store.AutoMigrate[graphMemberModel](ctxAlpha, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	members := []graphMemberModel{
		{ID: "u-alice", Name: "Alice", Role: "staff"},
		{ID: "u-bob", Name: "Bob", Role: "senior"},
		{ID: "u-carol", Name: "Carol", Role: "principal"},
		{ID: "u-isolated", Name: "Isolated", Role: "guest"},
	}
	for i := range members {
		if err := store.Model[graphMemberModel](db).Create(ctxAlpha, &members[i]); err != nil {
			t.Fatalf("Create(%s): %v", members[i].ID, err)
		}
	}
	betaMember := graphMemberModel{ID: "u-beta", Name: "Beta", Role: "admin"}
	if err := store.Model[graphMemberModel](db).Create(ctxBeta, &betaMember); err != nil {
		t.Fatalf("Create betaMember: %v", err)
	}

	// Persist nodes and edges in _rawgo_graph_* for tenant-alpha
	for _, m := range members {
		if err := db.SaveGraphNode(ctxAlpha, store.GraphNodeRecord{
			NodeID:     m.ID,
			Labels:     []string{"User"},
			Properties: map[string]any{"name": m.Name, "role": m.Role},
		}); err != nil {
			t.Fatalf("SaveGraphNode(%s): %v", m.ID, err)
		}
	}
	if err := db.SaveGraphEdge(ctxAlpha, store.GraphEdgeRecord{
		FromNodeID: "u-alice",
		ToNodeID:   "u-bob",
		EdgeType:   "FOLLOWS",
		Weight:     1.0,
	}); err != nil {
		t.Fatalf("SaveGraphEdge(alice->bob): %v", err)
	}
	if err := db.SaveGraphEdge(ctxAlpha, store.GraphEdgeRecord{
		FromNodeID: "u-bob",
		ToNodeID:   "u-carol",
		EdgeType:   "FOLLOWS",
		Weight:     1.0,
	}); err != nil {
		t.Fatalf("SaveGraphEdge(bob->carol): %v", err)
	}
	if err := db.SaveGraphEdge(ctxBeta, store.GraphEdgeRecord{
		FromNodeID: "u-alice",
		ToNodeID:   "u-beta",
		EdgeType:   "FOLLOWS",
		Weight:     1.0,
	}); err != nil {
		t.Fatalf("SaveGraphEdge beta: %v", err)
	}

	// Query Eloquent models reachable from u-alice in 1..2 FOLLOWS hops
	connected, err := store.Model[graphMemberModel](db).
		Scopes(store.GraphTraversalScope[graphMemberModel](ctxAlpha, "u-alice", "FOLLOWS", 1, 2)).
		OrderBy("id", false).
		Get(ctxAlpha)
	if err != nil {
		t.Fatalf("WhereGraphConnected Get: %v", err)
	}
	if len(connected) != 2 || connected[0].ID != "u-bob" || connected[1].ID != "u-carol" {
		t.Fatalf("expected [u-bob, u-carol] reachable in 1..2 hops, got %+v", connected)
	}
}







