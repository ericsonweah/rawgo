package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

type PatchableProfile struct {
	ID         ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	Email      string     `bson:"email" mongo:"required,unique,trim,lowercase,fillable"`
	DisplayBio *string    `bson:"display_bio,omitempty" mongo:"fillable"`
	Nickname   string     `bson:"nickname,omitempty" mongo:"fillable,trim"`
	Role       string     `bson:"role" mongo:"default=member,guarded"`
	SecretHash string     `bson:"secret_hash" mongo:"guarded"`
	Points     int        `bson:"points" mongo:"default=0"`
	CreatedAt  time.Time  `bson:"created_at" mongo:"auto_now_add"`
	UpdatedAt  time.Time  `bson:"updated_at" mongo:"auto_now"`
	DeletedAt  *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (PatchableProfile) CollectionName() string { return "patchable_profiles" }

func TestUpgrade6ModelQueryCopyOnWriteAndTerminalNonMutation(t *testing.T) {
	srv, err := StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Connect(ctx, srv.URI())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	db := client.Database("cow_db")
	if _, err := AutoMigrate[AccountUser](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	u1 := &AccountUser{Email: "a@cow.test", Handle: "alpha", Role: "admin", LoginCount: 10}
	u2 := &AccountUser{Email: "b@cow.test", Handle: "bravo", Role: "member", LoginCount: 10}
	u3 := &AccountUser{Email: "c@cow.test", Handle: "charlie", Role: "editor", LoginCount: 10}
	u4 := &AccountUser{Email: "d@cow.test", Handle: "delta", Role: "admin", LoginCount: 5}
	if _, err := Model[AccountUser](db).CreateMany(ctx, []*AccountUser{u1, u2, u3, u4}); err != nil {
		t.Fatalf("CreateMany: %v", err)
	}

	// 1. Branching a base query must never leak filters, sorts, limits, skips, or projections.
	base := Model[AccountUser](db).WhereEq("login_count", 10)
	branchAdmin := base.WhereEq("role", "admin").Select("email")
	branchMember := base.WhereEq("role", "member").OrderByDesc("handle").Limit(1)
	branchRange := base.Where("handle", ">=", "BRAVO").Skip(1)

	admins, err := branchAdmin.Get(ctx)
	if err != nil || len(admins) != 1 || admins[0].Email != "a@cow.test" {
		t.Fatalf("branchAdmin unexpected: %+v (err=%v)", admins, err)
	}
	if admins[0].Handle != "" {
		t.Fatalf("expected branchAdmin Select(email) to omit handle, got %q", admins[0].Handle)
	}

	members, err := branchMember.Get(ctx)
	if err != nil || len(members) != 1 || members[0].Email != "b@cow.test" || members[0].Handle != "BRAVO" {
		t.Fatalf("branchMember leaked projection or filter: %+v (err=%v)", members, err)
	}

	ranged, err := branchRange.OrderByAsc("handle").Get(ctx)
	if err != nil || len(ranged) != 1 || ranged[0].Handle != "CHARLIE" {
		t.Fatalf("branchRange unexpected: %+v (err=%v)", ranged, err)
	}

	// Base query must still return all 3 login_count=10 users with full fields!
	baseAll, err := base.OrderByAsc("email").Get(ctx)
	if err != nil || len(baseAll) != 3 || baseAll[0].Handle != "ALPHA" {
		t.Fatalf("base query was mutated by branches: len=%d items=%+v err=%v", len(baseAll), baseAll, err)
	}

	// 2. Terminal methods (First, FindByID, Exists, Pluck, Paginate, CursorPaginate, Restore, ForceDelete)
	// must NEVER mutate the receiver query!
	if _, err := base.First(ctx); err != nil {
		t.Fatalf("base.First: %v", err)
	}
	if _, err := base.FindByID(ctx, u2.ID); err != nil {
		t.Fatalf("base.FindByID: %v", err)
	}
	if ok, err := base.Exists(ctx); err != nil || !ok {
		t.Fatalf("base.Exists: ok=%v err=%v", ok, err)
	}
	var handles []string
	if err := base.Pluck(ctx, "handle", &handles); err != nil || len(handles) != 3 {
		t.Fatalf("base.Pluck: handles=%v err=%v", handles, err)
	}
	if page, err := base.Paginate(ctx, 2, 1); err != nil || len(page.Items) != 1 || page.Total != 3 {
		t.Fatalf("base.Paginate: page=%+v err=%v", page, err)
	}
	if cp, err := base.CursorPaginate(ctx, u1.ID, 1, false); err != nil || len(cp.Items) != 1 {
		t.Fatalf("base.CursorPaginate: cp=%+v err=%v", cp, err)
	}

	// Soft-delete u3, call Restore on a scoped query derived from base, verify base still excludes trashed!
	if err := Model[AccountUser](db).Delete(ctx, u3); err != nil {
		t.Fatalf("soft-delete u3: %v", err)
	}
	if cnt, err := base.Count(ctx); err != nil || cnt != 2 {
		t.Fatalf("expected 2 active in base after soft-delete, got %d (err=%v)", cnt, err)
	}
	if _, err := base.WhereEq("_id", u3.ID).Restore(ctx); err != nil {
		t.Fatalf("Restore via base branch: %v", err)
	}
	// Soft-delete u3 again and check base still does NOT have withTrashed leaked onto it!
	if err := Model[AccountUser](db).Delete(ctx, u3); err != nil {
		t.Fatalf("re-soft-delete u3: %v", err)
	}
	if cnt, err := base.Count(ctx); err != nil || cnt != 2 {
		t.Fatalf("Restore leaked withTrashed onto base: count=%d err=%v", cnt, err)
	}
	if _, err := base.WhereEq("_id", u3.ID).ForceDelete(ctx); err != nil {
		t.Fatalf("ForceDelete via base branch: %v", err)
	}

	// Verify base still has zero projection, zero limit, zero skip, zero sort, and returns both remaining login_count=10 users
	afterTerminals, err := base.Get(ctx)
	if err != nil || len(afterTerminals) != 2 {
		t.Fatalf("terminal methods mutated base query: len=%d items=%+v err=%v", len(afterTerminals), afterTerminals, err)
	}
	if afterTerminals[0].Handle == "" || afterTerminals[1].Handle == "" {
		t.Fatalf("Pluck leaked projection onto base query: %+v", afterTerminals)
	}
}

func TestUpgrade6PartialProjectionGuardAndTypedChangeset(t *testing.T) {
	srv, err := StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Connect(ctx, srv.URI())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	db := client.Database("patch_db")
	if _, err := AutoMigrate[PatchableProfile](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	initialBio := "Distributed Systems Engineer"
	prof := &PatchableProfile{
		Email:      "grace@ Hopper.io ",
		DisplayBio: &initialBio,
		Nickname:   "AmazingGrace",
		Role:       "admin",
		SecretHash: "argon2id$secret",
		Points:     99,
	}
	if err := Model[PatchableProfile](db).Create(ctx, prof); err != nil {
		t.Fatalf("Create profile: %v", err)
	}

	// 1. Load via .Select("email") and verify Update / Upsert / Save reject full-doc write with ErrPartialProjectionWrite
	projected, err := Model[PatchableProfile](db).Select("email").FindByID(ctx, prof.ID)
	if err != nil {
		t.Fatalf("Select(email).FindByID: %v", err)
	}
	projected.Email = "grace.updated@hopper.io"

	if err := Model[PatchableProfile](db).Update(ctx, projected); !errors.Is(err, ErrPartialProjectionWrite) {
		t.Fatalf("expected ErrPartialProjectionWrite on Update of Select-projected model, got %v", err)
	}
	if _, err := Model[PatchableProfile](db).Upsert(ctx, projected); !errors.Is(err, ErrPartialProjectionWrite) {
		t.Fatalf("expected ErrPartialProjectionWrite on Upsert of Select-projected model, got %v", err)
	}
	if err := Model[PatchableProfile](db).Save(ctx, projected); !errors.Is(err, ErrPartialProjectionWrite) {
		t.Fatalf("expected ErrPartialProjectionWrite on Save of Select-projected model, got %v", err)
	}

	// Verify unprojected fields in MongoDB were NOT wiped out!
	fullCheck, err := Model[PatchableProfile](db).FindByID(ctx, prof.ID)
	if err != nil {
		t.Fatalf("FindByID full: %v", err)
	}
	if fullCheck.Role != "admin" || fullCheck.SecretHash != "argon2id$secret" || fullCheck.Points != 99 {
		t.Fatalf("unprojected fields were corrupted: %+v", fullCheck)
	}

	// Full reload clears partial marker so full Update works cleanly
	fullCheck.Points = 120
	if err := Model[PatchableProfile](db).Update(ctx, fullCheck); err != nil {
		t.Fatalf("expected full model Update to succeed after full reload, got %v", err)
	}

	// 2. Typed Changeset[T]: FromMap mass-assignment enforcement (`fillable` / `guarded`)
	blockedGuarded := NewChangeset[PatchableProfile]().FromMap(map[string]any{
		"email": "ok@hopper.io",
		"role":  "superadmin", // guarded!
	})
	if !errors.Is(blockedGuarded.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked on guarded field role, got %v", blockedGuarded.Err())
	}
	if _, err := Model[PatchableProfile](db).ApplyPatch(ctx, prof.ID, blockedGuarded); !errors.Is(err, ErrMassAssignmentBlocked) {
		t.Fatalf("ApplyPatch must reject tainted changeset with ErrMassAssignmentBlocked, got %v", err)
	}

	blockedNonFillable := NewChangeset[PatchableProfile]().FromMap(map[string]any{
		"points": 9999, // not marked fillable on PatchableProfile!
	})
	if !errors.Is(blockedNonFillable.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked on non-fillable field points, got %v", blockedNonFillable.Err())
	}

	blockedSystemID := NewChangeset[PatchableProfile]().FromMap(map[string]any{
		"_id": NewObjectID(),
	})
	if !errors.Is(blockedSystemID.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked on _id, got %v", blockedSystemID.Err())
	}

	// 3. Valid Changeset[T] with FromMap + Omit + SetNull + Unset + Set
	patch := NewPatch[PatchableProfile]().
		Omit("role"). // omitted before FromMap so untrusted role key is ignored
		FromMap(map[string]any{
			"email":    "  GRACE.NEW@Hopper.IO  ",
			"nickname": "  Admiral  ",
			"role":     "ignored_by_omit",
		}).
		SetNull("display_bio")

	if err := patch.Err(); err != nil {
		t.Fatalf("unexpected error on valid patch: %v", err)
	}
	ur, err := Model[PatchableProfile](db).ApplyPatch(ctx, prof.ID, patch)
	if err != nil || ur.MatchedCount != 1 || ur.ModifiedCount != 1 {
		t.Fatalf("ApplyPatch failed: ur=%+v err=%v", ur, err)
	}

	afterNull, err := Model[PatchableProfile](db).FindByID(ctx, prof.ID)
	if err != nil {
		t.Fatalf("FindByID after patch: %v", err)
	}
	if afterNull.Email != "grace.new@hopper.io" || afterNull.Nickname != "Admiral" {
		t.Fatalf("expected transformed patched fields, got email=%q nickname=%q", afterNull.Email, afterNull.Nickname)
	}
	if afterNull.DisplayBio != nil {
		t.Fatalf("expected SetNull(display_bio) to set nil, got %v", *afterNull.DisplayBio)
	}
	if afterNull.Role != "admin" || afterNull.SecretHash != "argon2id$secret" || afterNull.Points != 120 {
		t.Fatalf("expected unpatched fields to remain intact, got %+v", afterNull)
	}

	// Verify Unset removes nickname completely from BSON document
	unsetPatch := NewPatch[PatchableProfile]().Unset("nickname")
	if _, err := Model[PatchableProfile](db).ApplyPatch(ctx, prof.ID, unsetPatch); err != nil {
		t.Fatalf("ApplyPatch Unset: %v", err)
	}
	var rawDoc M
	if err := db.Collection("patchable_profiles").FindOne(ctx, D{{Key: "_id", Value: prof.ID}}).Decode(&rawDoc); err != nil {
		t.Fatalf("FindOne rawDoc: %v", err)
	}
	if _, exists := rawDoc["nickname"]; exists {
		t.Fatalf("expected Unset(nickname) to remove field from BSON document, got %+v", rawDoc)
	}
}

func TestUpgrade6SessionOnAfterCommitAndExplain(t *testing.T) {
	srv, err := StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := Connect(ctx, srv.URI())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = client.Close(ctx) }()

	db := client.Database("tx_explain_db")
	if _, err := AutoMigrate[AccountUser](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	// 1. OnAfterCommit MUST NOT fire when transaction aborts
	var abortHookFired atomic.Int32
	_ = client.UseSession(ctx, func(sc SessionContext) error {
		_, txErr := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			txCtx.Session().OnAfterCommit(func() {
				abortHookFired.Add(1)
			})
			if err := Model[AccountUser](db).Create(txCtx, &AccountUser{
				Email:  "rollback@tx.test",
				Handle: "rollback",
			}); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("intentional rollback")
		})
		return txErr
	})
	if abortHookFired.Load() != 0 {
		t.Fatalf("OnAfterCommit fired %d times on aborted transaction; want 0", abortHookFired.Load())
	}

	// 2. OnAfterCommit MUST fire strictly ONCE after CommitTransaction succeeds, even across
	// TransientTransactionError (whole-txn retry) AND UnknownTransactionCommitResult (commit retry)!
	srv.InjectFault("insert", &ServerError{
		Code:     251,
		CodeName: "NoSuchTransaction",
		Message:  "simulated transient conflict",
		Labels:   []string{"TransientTransactionError"},
	}, 1)
	srv.InjectFault("commitTransaction", &ServerError{
		Code:     64,
		CodeName: "WriteConcernFailed",
		Message:  "simulated unknown commit result",
		Labels:   []string{"UnknownTransactionCommitResult"},
	}, 1)

	var bodyRuns atomic.Int32
	var commitHookRuns atomic.Int32
	err = client.UseSession(ctx, func(sc SessionContext) error {
		_, txErr := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			attempt := bodyRuns.Add(1)
			txCtx.Session().OnAfterCommit(func() {
				commitHookRuns.Add(1)
			})
			u := &AccountUser{
				Email:      fmt.Sprintf("committed_%d@tx.test", attempt),
				Handle:     "committed",
				Role:       "admin",
				LoginCount: 25,
			}
			if err := Model[AccountUser](db).Create(txCtx, u); err != nil {
				return nil, err
			}
			return u.ID, nil
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("WithTransaction failed: %v", err)
	}
	if bodyRuns.Load() != 2 {
		t.Fatalf("expected 2 transaction body attempts due to TransientTransactionError, got %d", bodyRuns.Load())
	}
	if commitHookRuns.Load() != 1 {
		t.Fatalf("expected OnAfterCommit to fire strictly once, fired %d times", commitHookRuns.Load())
	}

	// 3. Query Plan Inspection (`ModelQuery.Explain` & `Collection.ExplainFind`)
	_, _ = Model[AccountUser](db).CreateMany(ctx, []*AccountUser{
		{Email: "idx1@tx.test", Handle: "idx_one", Role: "member", LoginCount: 3},
		{Email: "idx2@tx.test", Handle: "idx_two", Role: "editor", LoginCount: 7},
	})

	// Indexed query on unique `email` index -> IXSCAN
	idxPlan, err := Model[AccountUser](db).WhereEq("email", "idx1@tx.test").Explain(ctx)
	if err != nil {
		t.Fatalf("Explain indexed query: %v", err)
	}
	if !idxPlan.IndexUsed || idxPlan.FullCollectionScan || idxPlan.IndexName == "" {
		t.Fatalf("expected IXSCAN with IndexUsed=true on indexed email field, got %+v", idxPlan)
	}
	if idxPlan.NReturned != 1 {
		t.Fatalf("expected NReturned=1 on unique email match, got %d", idxPlan.NReturned)
	}

	// Unindexed query on `login_count` (with WithTrashed so soft_delete index isn't selected) -> COLLSCAN
	scanPlan, err := Model[AccountUser](db).WithTrashed().Where("login_count", ">=", 3).Explain(ctx)
	if err != nil {
		t.Fatalf("Explain scan query: %v", err)
	}
	if scanPlan.IndexUsed || !scanPlan.FullCollectionScan || scanPlan.WinningStage != "COLLSCAN" {
		t.Fatalf("expected COLLSCAN on unindexed login_count filter, got %+v", scanPlan)
	}
	if scanPlan.TotalDocsExamined < 3 {
		t.Fatalf("expected TotalDocsExamined >= 3 on COLLSCAN, got %d", scanPlan.TotalDocsExamined)
	}
}
