package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type u6User struct {
	ID        string     `db:"id,primary"`
	TenantID  string     `db:"tenant_id,rls,index"`
	Email     string     `db:"email,unique,fillable"`
	Name      string     `db:"name,fillable"`
	Bio       *string    `db:"bio,fillable"`
	Role      string     `db:"role,index,guarded"`
	SSN       string     `db:"ssn,encrypted,blind_index"`
	SSNBidx   string     `db:"ssn_bidx,index"`
	Points    int        `db:"points"`
	Active    bool       `db:"active,index,fillable"`
	Posts     []u6Post   `db:"has_many,foreign_key=author_id"`
	Roles     []u6Role   `db:"many_to_many,pivot=u6_user_roles,foreign_key=user_id,related_key=role_id"`
	CreatedAt time.Time  `db:"created_at,auto_now_add"`
	UpdatedAt time.Time  `db:"updated_at,auto_now"`
	DeletedAt *time.Time `db:"deleted_at,soft_delete"`
}

func (u6User) TableName() string { return "u6_users" }

type u6Post struct {
	ID       string `db:"id,primary"`
	TenantID string `db:"tenant_id,rls,index"`
	AuthorID string `db:"author_id,index"`
	Title    string `db:"title,fillable"`
}

func (u6Post) TableName() string { return "u6_posts" }

type u6Role struct {
	ID   string `db:"id,primary"`
	Slug string `db:"slug,unique"`
}

func (u6Role) TableName() string { return "u6_roles" }

type u6AuditLog struct {
	ID      string `db:"id,primary"`
	ActorID string `db:"actor_id,index"`
	Action  string `db:"action"`
}

func (u6AuditLog) TableName() string { return "u6_audit_logs" }

type u6HookOrder struct {
	ID         string `db:"id,primary"`
	Code       string `db:"code,unique"`
	Amount     int    `db:"amount"`
	FailAfter  bool   `db:"-"`
	bindDB     *DB    `db:"-"`
}

func (u6HookOrder) TableName() string { return "u6_hook_orders" }

func (o *u6HookOrder) BeforeCreate(ctx context.Context) error {
	if TxFromContext(ctx) == nil {
		return errors.New("expected active Tx in BeforeCreate context")
	}
	if o.bindDB != nil {
		audit := u6AuditLog{ActorID: o.ID, Action: "before_create:" + o.Code}
		if err := Model[u6AuditLog](o.bindDB).Create(ctx, &audit); err != nil {
			return err
		}
	}
	return nil
}

func (o *u6HookOrder) AfterCreate(ctx context.Context) error {
	if TxFromContext(ctx) == nil {
		return errors.New("expected active Tx in AfterCreate context")
	}
	if o.bindDB != nil {
		audit := u6AuditLog{ActorID: o.ID, Action: "after_create:" + o.Code}
		if err := Model[u6AuditLog](o.bindDB).Create(ctx, &audit); err != nil {
			return err
		}
		cnt, err := Model[u6AuditLog](o.bindDB).WhereEq("actor_id", o.ID).Count(ctx)
		if err != nil {
			return err
		}
		if cnt != 2 {
			return errors.New("expected nested read inside AfterCreate to observe uncommitted audit rows")
		}
	}
	if o.FailAfter {
		return errors.New("simulated AfterCreate failure")
	}
	return nil
}

func TestUpgrade6StoreCopyOnWriteQueryBranching(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := WithTenant(context.Background(), "t1")
	if err := AutoMigrate[u6User](ctx, db); err != nil {
		t.Fatalf("AutoMigrate u6User: %v", err)
	}
	if err := AutoMigrate[u6Post](ctx, db); err != nil {
		t.Fatalf("AutoMigrate u6Post: %v", err)
	}

	bioA := "Lead Architect"
	seed := []u6User{
		{ID: "u1", TenantID: "t1", Email: "a@rawgo.dev", Name: "Ada", Bio: &bioA, Role: "admin", Points: 100, Active: true},
		{ID: "u2", TenantID: "t1", Email: "b@rawgo.dev", Name: "Bob", Role: "member", Points: 80, Active: true},
		{ID: "u3", TenantID: "t1", Email: "c@rawgo.dev", Name: "Cy", Role: "member", Points: 40, Active: true},
		{ID: "u4", TenantID: "t1", Email: "d@rawgo.dev", Name: "Di", Role: "admin", Points: 90, Active: false},
	}
	for i := range seed {
		if err := Model[u6User](db).Create(ctx, &seed[i]); err != nil {
			t.Fatalf("seed Create %d: %v", i, err)
		}
	}
	p1 := u6Post{ID: "p1", TenantID: "t1", AuthorID: "u1", Title: "Post 1"}
	if err := Model[u6Post](db).Create(ctx, &p1); err != nil {
		t.Fatalf("seed post: %v", err)
	}

	// Base query shared across divergent branches
	base := Model[u6User](db).ForTenant("t1").WhereEq("active", true)

	qAdmin := base.WhereEq("role", "admin").With("Posts").Select("id", "email")
	qMembers := base.WhereEq("role", "member").OrderByDesc("points").Limit(1)
	qOr := base.OrWhere("id", "=", "u4")
	qOffset := base.OrderBy("id", false).Offset(1).Limit(1)

	admins, err := qAdmin.Get(ctx)
	if err != nil || len(admins) != 1 || admins[0].ID != "u1" {
		t.Fatalf("qAdmin failed: %+v (err=%v)", admins, err)
	}
	if admins[0].Name != "" || len(admins[0].Posts) != 1 {
		t.Fatalf("qAdmin expected partial select + Posts preload, got name=%q posts=%d", admins[0].Name, len(admins[0].Posts))
	}

	members, err := qMembers.Get(ctx)
	if err != nil || len(members) != 1 || members[0].ID != "u2" || members[0].Name != "Bob" {
		t.Fatalf("qMembers leaked projection/filter: %+v (err=%v)", members, err)
	}

	orAll, err := qOr.OrderBy("id", false).Get(ctx)
	if err != nil || len(orAll) != 4 {
		t.Fatalf("qOr expected 4 rows, got %d (err=%v)", len(orAll), err)
	}

	mid, err := qOffset.Get(ctx)
	if err != nil || len(mid) != 1 || mid[0].ID != "u2" {
		t.Fatalf("qOffset expected u2, got %+v (err=%v)", mid, err)
	}

	// Verify terminal operations on base do not mutate base
	if _, err := base.First(ctx); err != nil {
		t.Fatalf("base.First: %v", err)
	}
	if page, err := base.Paginate(ctx, 1, 1); err != nil || page.Total != 3 || len(page.Items) != 1 {
		t.Fatalf("base.Paginate: %+v (err=%v)", page, err)
	}

	// Base must still return all 3 active users with full columns and zero preloads!
	baseRows, err := base.OrderBy("id", false).Get(ctx)
	if err != nil || len(baseRows) != 3 {
		t.Fatalf("base query was mutated: len=%d err=%v", len(baseRows), err)
	}
	if baseRows[0].Name != "Ada" || len(baseRows[0].Posts) != 0 {
		t.Fatalf("base query leaked Select or With: %+v", baseRows[0])
	}

	// Also verify low-level QueryBuilder copy-on-write branching inside WithReadTx
	if err := db.WithReadTx(ctx, func(tx *Tx) error {
		qbBase := tx.Query("u6_users").WhereEq("active", "true")
		qb1 := qbBase.WhereEq("role", "admin").Select("email")
		qb2 := qbBase.WhereEq("role", "member").OrderBy("id", true).Limit(1)

		r1, err := qb1.All()
		if err != nil || len(r1) != 1 || r1[0].String("name") != "" || r1[0].String("email") != "a@rawgo.dev" {
			t.Fatalf("qb1 unexpected: %+v (err=%v)", r1, err)
		}
		r2, err := qb2.All()
		if err != nil || len(r2) != 1 || r2[0].String("id") != "u3" || r2[0].String("name") != "Cy" {
			t.Fatalf("qb2 leaked from qb1: %+v (err=%v)", r2, err)
		}
		rAll, err := qbBase.All()
		if err != nil || len(rAll) != 3 {
			t.Fatalf("qbBase mutated: len=%d err=%v", len(rAll), err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithReadTx QueryBuilder test: %v", err)
	}
}

func TestUpgrade6StoreChangesetNullVsEmptyAndPartialWriteGuard(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	ctx := WithTenant(context.Background(), "t1")
	if err := AutoMigrate[u6User](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	emptyStr := ""
	nonEmpty := "Compiler engineer"
	uNull := u6User{ID: "n1", TenantID: "t1", Email: "null@rawgo.dev", Name: "NullBio", Bio: nil, Role: "member", Active: true}
	uEmpty := u6User{ID: "n2", TenantID: "t1", Email: "empty@rawgo.dev", Name: "EmptyBio", Bio: &emptyStr, Role: "member", Active: true}
	uText := u6User{ID: "n3", TenantID: "t1", Email: "text@rawgo.dev", Name: "TextBio", Bio: &nonEmpty, Role: "admin", Points: 77, SSN: "111-22-3333", Active: true}

	for _, u := range []*u6User{&uNull, &uEmpty, &uText} {
		if err := Model[u6User](db).Create(ctx, u); err != nil {
			t.Fatalf("Create %s: %v", u.ID, err)
		}
	}

	// 1. IS NULL / IS NOT NULL must strictly distinguish explicit nil (NULL) from empty string ""
	nullRows, err := Model[u6User](db).WhereNull("bio").Get(ctx)
	if err != nil || len(nullRows) != 1 || nullRows[0].ID != "n1" {
		t.Fatalf("WhereNull(bio) expected only [n1], got %+v (err=%v)", nullRows, err)
	}
	notNullRows, err := Model[u6User](db).WhereNotNull("bio").OrderBy("id", false).Get(ctx)
	if err != nil || len(notNullRows) != 2 || notNullRows[0].ID != "n2" || notNullRows[1].ID != "n3" {
		t.Fatalf("WhereNotNull(bio) expected [n2, n3] (including empty string), got %+v (err=%v)", notNullRows, err)
	}
	if notNullRows[0].Bio == nil || *notNullRows[0].Bio != "" {
		t.Fatalf("expected n2 Bio pointer to preserve non-nil empty string, got %v", notNullRows[0].Bio)
	}

	sqlNullRes, err := db.QuerySQL(ctx, "SELECT id FROM u6_users WHERE bio IS NULL")
	if err != nil || len(sqlNullRes.Rows) != 1 || sqlNullRes.Rows[0][0] != "n1" {
		t.Fatalf("SQL IS NULL expected [n1], got %+v (err=%v)", sqlNullRes.Rows, err)
	}
	sqlNotNullRes, err := db.QuerySQL(ctx, "SELECT id FROM u6_users WHERE bio IS NOT NULL ORDER BY id ASC")
	if err != nil || len(sqlNotNullRes.Rows) != 2 {
		t.Fatalf("SQL IS NOT NULL expected 2 rows, got %+v (err=%v)", sqlNotNullRes.Rows, err)
	}

	// 2. Partial-Projection Write Guard: loading via .Select(...) must block Save with ErrPartialModelWrite
	partial, err := Model[u6User](db).Select("email").Find(ctx, "n3")
	if err != nil {
		t.Fatalf("Select(email).Find: %v", err)
	}
	if partial.Name != "" || partial.Points != 0 {
		t.Fatalf("expected unprojected fields to be zeroed in memory, got %+v", partial)
	}
	partial.Email = "overwrite-attempt@rawgo.dev"
	if err := Model[u6User](db).Save(ctx, &partial); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Save of partial model, got %v", err)
	}

	// Verify unprojected columns in DB were NOT overwritten with zero values
	intact, err := Model[u6User](db).Find(ctx, "n3")
	if err != nil {
		t.Fatalf("full Find(n3): %v", err)
	}
	if intact.Name != "TextBio" || intact.Role != "admin" || intact.Points != 77 || intact.SSN != "111-22-3333" {
		t.Fatalf("unprojected columns were corrupted: %+v", intact)
	}

	// Full reload clears partial marker so Save works again
	intact.Points = 88
	if err := Model[u6User](db).Save(ctx, &intact); err != nil {
		t.Fatalf("expected Save after full reload to succeed, got %v", err)
	}

	// 3. Typed Changeset[T] mass-assignment protection (fillable / guarded) + ApplyPatch
	badGuarded := NewPatch[u6User]().FromMap(map[string]any{
		"name": "Allowed",
		"role": "superadmin", // guarded!
	})
	if !errors.Is(badGuarded.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked for guarded role, got %v", badGuarded.Err())
	}
	if _, err := Model[u6User](db).ApplyPatch(ctx, "n3", badGuarded); !errors.Is(err, ErrMassAssignmentBlocked) {
		t.Fatalf("ApplyPatch must reject tainted Changeset with ErrMassAssignmentBlocked, got %v", err)
	}

	badNonFillable := NewPatch[u6User]().FromMap(map[string]any{
		"points": 99999, // not fillable!
	})
	if !errors.Is(badNonFillable.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked for non-fillable points, got %v", badNonFillable.Err())
	}

	// Valid patch combining Omit + FromMap + explicit trusted Set + SetNull
	validPatch := NewPatch[u6User]().
		Omit("role").
		FromMap(map[string]any{
			"name": "Updated Via Patch",
			"role": "ignored_untrusted_role",
		}).
		Set("points", 150).
		SetNull("bio")

	patched, err := Model[u6User](db).ApplyPatch(ctx, "n3", validPatch)
	if err != nil {
		t.Fatalf("ApplyPatch valid: %v", err)
	}
	if patched.Name != "Updated Via Patch" || patched.Points != 150 || patched.Role != "admin" || patched.Bio != nil {
		t.Fatalf("unexpected patched state: %+v", patched)
	}
	// Confirm n3 is now matched by WhereNull("bio")!
	nullAfterPatch, err := Model[u6User](db).WhereNull("bio").OrderBy("id", false).Get(ctx)
	if err != nil || len(nullAfterPatch) != 2 || nullAfterPatch[1].ID != "n3" {
		t.Fatalf("expected SetNull(bio) to make n3 match WhereNull, got %+v (err=%v)", nullAfterPatch, err)
	}
}

func TestUpgrade6StoreHookNestedTxNoDeadlockAtomicBatchesAndAfterCommit(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	if err := AutoMigrate[u6HookOrder](ctx, db); err != nil {
		t.Fatalf("AutoMigrate u6HookOrder: %v", err)
	}
	if err := AutoMigrate[u6AuditLog](ctx, db); err != nil {
		t.Fatalf("AutoMigrate u6AuditLog: %v", err)
	}

	var afterCommitCreated atomic.Int32
	var afterCommitUpdated atomic.Int32
	var mu sync.Mutex
	var committedCodes []string

	ObserveAfterCommitFunc[u6HookOrder](db, func(cCtx context.Context, stage string, model *u6HookOrder, _ *DirtyChanges) {
		switch stage {
		case "created":
			afterCommitCreated.Add(1)
			mu.Lock()
			committedCodes = append(committedCodes, model.Code)
			mu.Unlock()
			// Also verify querying db inside AfterCommitObserver does not deadlock!
			_, _ = Model[u6HookOrder](db).Count(cCtx)
		case "updated":
			afterCommitUpdated.Add(1)
		}
	})

	// 1. Nested Model[u6AuditLog](db) writes & reads inside BeforeCreate/AfterCreate hooks must NOT deadlock!
	ordOK := u6HookOrder{ID: "o1", Code: "ORD-100", Amount: 50, bindDB: db}
	if err := Model[u6HookOrder](db).Create(ctx, &ordOK); err != nil {
		t.Fatalf("Create with nested hook queries failed: %v", err)
	}
	if afterCommitCreated.Load() != 1 {
		t.Fatalf("expected AfterCommitObserver created=1, got %d", afterCommitCreated.Load())
	}
	audits, err := Model[u6AuditLog](db).WhereEq("actor_id", "o1").Get(ctx)
	if err != nil || len(audits) != 2 {
		t.Fatalf("expected 2 committed audit rows from hooks, got %d (err=%v)", len(audits), err)
	}

	// 2. When AfterCreate returns an error, BOTH outer model AND BeforeCreate/AfterCreate nested writes roll back,
	// and AfterCommitObserver MUST NOT fire!
	ordFail := u6HookOrder{ID: "o2", Code: "ORD-FAIL", Amount: 99, FailAfter: true, bindDB: db}
	if err := Model[u6HookOrder](db).Create(ctx, &ordFail); err == nil {
		t.Fatalf("expected error from simulated AfterCreate failure")
	}
	if afterCommitCreated.Load() != 1 {
		t.Fatalf("AfterCommitObserver fired on rolled-back Create! count=%d", afterCommitCreated.Load())
	}
	if leakedAudits, _ := Model[u6AuditLog](db).WhereEq("actor_id", "o2").Count(ctx); leakedAudits != 0 {
		t.Fatalf("expected 0 audit rows after hook rollback, got %d", leakedAudits)
	}

	// 3. Explicit db.WithTx rollback after inner Model.Create must ALSO suppress AfterCommitObserver!
	_ = db.WithTx(ctx, func(tx *Tx) error {
		ordTx := u6HookOrder{ID: "o3", Code: "ORD-TX-RB", Amount: 10, bindDB: db}
		if err := Model[u6HookOrder](db).Create(tx.Context(), &ordTx); err != nil {
			return err
		}
		return errors.New("abort outer WithTx")
	})
	if afterCommitCreated.Load() != 1 {
		t.Fatalf("AfterCommitObserver must NOT fire when enclosing WithTx rolls back, got %d", afterCommitCreated.Load())
	}

	// 4. Atomic CreateMany: mid-batch unique violation must roll back earlier items in the batch!
	batch := []u6HookOrder{
		{ID: "b1", Code: "BATCH-NEW-1", Amount: 10, bindDB: db},
		{ID: "b2", Code: "ORD-100", Amount: 20, bindDB: db}, // collides with ordOK's unique Code!
	}
	if _, err := Model[u6HookOrder](db).CreateMany(ctx, batch); err == nil {
		t.Fatalf("expected CreateMany unique collision error")
	}
	if exists, _ := Model[u6HookOrder](db).WhereEq("id", "b1").Exists(ctx); exists {
		t.Fatalf("CreateMany was not atomic: b1 survived mid-batch failure!")
	}
	if afterCommitCreated.Load() != 1 {
		t.Fatalf("AfterCommitObserver fired on failed CreateMany!")
	}

	// 5. Atomic Upsert rollback on mid-batch hook failure
	upsertBatch := []u6HookOrder{
		{ID: "u_ok", Code: "UPSERT-1", Amount: 30, bindDB: db},
		{ID: "u_bad", Code: "UPSERT-2", Amount: 40, FailAfter: true, bindDB: db},
	}
	if _, err := Model[u6HookOrder](db).Upsert(ctx, upsertBatch, []string{"code"}); err == nil {
		t.Fatalf("expected Upsert mid-batch error")
	}
	if exists, _ := Model[u6HookOrder](db).WhereEq("id", "u_ok").Exists(ctx); exists {
		t.Fatalf("Upsert was not atomic: u_ok survived mid-batch failure!")
	}
}

func TestUpgrade6StoreQueryPlanExplain(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	ctx := WithTenant(context.Background(), "acme")
	if err := AutoMigrate[u6User](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	pkPlan := Model[u6User](db).WhereEq("id", "u1").Explain(ctx)
	if pkPlan.Strategy != "PRIMARY_KEY_LOOKUP" || pkPlan.FullScan || !pkPlan.RLSEnforced || pkPlan.RLSTenantID != "acme" {
		t.Fatalf("unexpected PK plan: %+v", pkPlan)
	}

	idxPlan := Model[u6User](db).WhereEq("email", "a@acme.io").InspectPlan(ctx)
	if idxPlan.Strategy != "SECONDARY_INDEX_SCAN" || idxPlan.IndexUsed != "email" || idxPlan.FullScan {
		t.Fatalf("unexpected secondary index plan: %+v", idxPlan)
	}

	blindPlan := Model[u6User](db).WhereEq("ssn", "123-45-6789").Explain(ctx)
	if blindPlan.Strategy != "BLIND_INDEX_SCAN" || !blindPlan.BlindIndexUsed || blindPlan.IndexUsed != "ssn_bidx" {
		t.Fatalf("unexpected blind index plan: %+v", blindPlan)
	}

	scanPlan := Model[u6User](db).WithoutRLS().Where("points", ">", 50).With("Posts", "Roles").Select("id", "email").Explain(ctx)
	if !scanPlan.FullScan || scanPlan.Strategy != "FULL_SCAN" || !scanPlan.PartialProjection {
		t.Fatalf("unexpected full scan plan: %+v", scanPlan)
	}
	// 1 root query + 1 has_many (Posts) + 2 many_to_many (Roles pivot + target) = 4 queries
	if len(scanPlan.Preloads) != 2 || scanPlan.EstimatedQueries != 4 {
		t.Fatalf("expected 2 preload steps and EstimatedQueries=4, got preloads=%+v est=%d", scanPlan.Preloads, scanPlan.EstimatedQueries)
	}

	sqlExplain, err := db.QuerySQL(ctx, "EXPLAIN QUERY PLAN SELECT id, email FROM u6_users WHERE email = ?", "a@acme.io")
	if err != nil || len(sqlExplain.Rows) == 0 {
		t.Fatalf("SQL EXPLAIN QUERY PLAN failed: %+v (err=%v)", sqlExplain, err)
	}
	detail := strings.ToUpper(sqlExplain.Rows[0][3].(string))
	if !strings.Contains(detail, "SEARCH") || !strings.Contains(detail, "EMAIL") {
		t.Fatalf("expected SQL EXPLAIN detail to report index SEARCH on email, got %q", detail)
	}
}
