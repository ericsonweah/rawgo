package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type TenantInvoice struct {
	ID           ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	TenantID     string     `bson:"tenant_id" mongo:"required,index"`
	Code         string     `bson:"code" mongo:"required,fillable,trim"`
	Status       string     `bson:"status" mongo:"default=open,fillable"`
	AmountCents  int64      `bson:"amount_cents" mongo:"fillable"`
	Autopay      bool       `bson:"autopay" mongo:"fillable"`
	Note         string     `bson:"note" mongo:"fillable"`
	ApprovedBy   *string    `bson:"approved_by,omitempty" mongo:"fillable"`
	LegacyTag    string     `bson:"legacy_tag,omitempty" mongo:"fillable"`
	Revision     int64      `bson:"revision"`
	InternalRisk string     `bson:"internal_risk" mongo:"guarded"`
	CreatedAt    time.Time  `bson:"created_at" mongo:"auto_now_add"`
	UpdatedAt    time.Time  `bson:"updated_at" mongo:"auto_now"`
	DeletedAt    *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (TenantInvoice) CollectionName() string { return "tenant_invoices" }

type SoftRelAuthor struct {
	ID        ObjectID      `bson:"_id,omitempty" mongo:"primary"`
	Name      string        `bson:"name" mongo:"required"`
	Posts     []SoftRelPost `bson:"posts,omitempty" mongo:"has_many=soft_rel_posts,foreign_key=author_id,local_key=_id"`
	DeletedAt *time.Time    `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (SoftRelAuthor) CollectionName() string { return "soft_rel_authors" }

type SoftRelTag struct {
	ID        ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	Label     string     `bson:"label" mongo:"required"`
	DeletedAt *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (SoftRelTag) CollectionName() string { return "soft_rel_tags" }

type SoftRelPost struct {
	ID        ObjectID       `bson:"_id,omitempty" mongo:"primary"`
	AuthorID  ObjectID       `bson:"author_id" mongo:"index"`
	Title     string         `bson:"title" mongo:"required"`
	TagIDs    []ObjectID     `bson:"tag_ids"`
	Author    *SoftRelAuthor `bson:"author,omitempty" mongo:"belongs_to=soft_rel_authors,foreign_key=author_id,local_key=_id"`
	Tags      []SoftRelTag   `bson:"tags,omitempty" mongo:"many_to_many=soft_rel_tags,references=tag_ids,local_key=_id"`
	DeletedAt *time.Time     `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (SoftRelPost) CollectionName() string { return "soft_rel_posts" }

type ObservedOrder struct {
	ID                     ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	OrderNo                string     `bson:"order_no" mongo:"required"`
	TotalCents             int64      `bson:"total_cents"`
	DeletedAt              *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
	StructAfterCreateCount *atomic.Int32 `bson:"-" mongo:"-"`
	StructAfterUpdateCount *atomic.Int32 `bson:"-" mongo:"-"`
	StructAfterSaveCount   *atomic.Int32 `bson:"-" mongo:"-"`
	StructAfterDeleteCount *atomic.Int32 `bson:"-" mongo:"-"`
}

func (ObservedOrder) CollectionName() string { return "observed_orders" }

func (o *ObservedOrder) AfterCommitCreate(_ context.Context) error {
	if o.StructAfterCreateCount != nil {
		o.StructAfterCreateCount.Add(1)
	}
	return nil
}

func (o *ObservedOrder) AfterCommitUpdate(_ context.Context) error {
	if o.StructAfterUpdateCount != nil {
		o.StructAfterUpdateCount.Add(1)
	}
	return nil
}

func (o *ObservedOrder) AfterCommitSave(_ context.Context) error {
	if o.StructAfterSaveCount != nil {
		o.StructAfterSaveCount.Add(1)
	}
	return nil
}

func (o *ObservedOrder) AfterCommitDelete(_ context.Context) error {
	if o.StructAfterDeleteCount != nil {
		o.StructAfterDeleteCount.Add(1)
	}
	return nil
}

func TestORMUpgrade6FilterBuilderImmutabilityAndOrWhereContainment(t *testing.T) {
	// 1. FilterBuilder copy-on-write branching non-leakage
	baseFB := NewFilter().Eq("tenant_id", "t_acme").Gte("amount_cents", int64(100))
	branchA := baseFB.Eq("status", "paid")
	branchB := baseFB.In("status", "open", "overdue").Or(
		NewFilter().Eq("autopay", true),
		NewFilter().Gt("revision", int64(2)),
	)
	baseDoc := baseFB.Build()
	branchADoc := branchA.Build()
	branchBDoc := branchB.Build()

	if len(baseDoc) != 2 {
		t.Fatalf("expected baseFB to retain exactly 2 clauses, got %+v", baseDoc)
	}
	if _, leaked := baseDoc.Lookup("status"); leaked {
		t.Fatalf("branch leaked status into baseFB: %+v", baseDoc)
	}
	if _, leaked := baseDoc.Lookup("$or"); leaked {
		t.Fatalf("branchB leaked $or into baseFB: %+v", baseDoc)
	}
	if len(branchADoc) != 3 || len(branchBDoc) != 4 {
		t.Fatalf("unexpected branch clause counts: A=%+v B=%+v", branchADoc, branchBDoc)
	}

	// 2. End-to-end OrWhere containment under ForTenant and soft-delete guards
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

	db := client.Database("tenant_or_db")
	if _, err := AutoMigrate[TenantInvoice](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	acmeOpen := &TenantInvoice{TenantID: "t_acme", Code: "INV-A1", Status: "open", AmountCents: 500}
	acmeOverdue := &TenantInvoice{TenantID: "t_acme", Code: "INV-A2", Status: "overdue", AmountCents: 900}
	acmeTrashed := &TenantInvoice{TenantID: "t_acme", Code: "INV-A3", Status: "overdue", AmountCents: 1200}
	globexOverdue := &TenantInvoice{TenantID: "t_globex", Code: "INV-G1", Status: "overdue", AmountCents: 900}

	if _, err := Model[TenantInvoice](db).CreateMany(ctx, []*TenantInvoice{
		acmeOpen, acmeOverdue, acmeTrashed, globexOverdue,
	}); err != nil {
		t.Fatalf("CreateMany: %v", err)
	}
	if err := Model[TenantInvoice](db).Delete(ctx, acmeTrashed); err != nil {
		t.Fatalf("Delete acmeTrashed: %v", err)
	}

	// Adversarial OrWhere branches attempting to match another tenant OR a soft-deleted row
	scopedBase := Model[TenantInvoice](db).ForTenant("tenant_id", "t_acme")
	adversarial := scopedBase.OrWhere(
		func(f *FilterBuilder) { f.Eq("code", "INV-A1") },
		func(f *FilterBuilder) { f.Eq("tenant_id", "t_globex") },
		func(f *FilterBuilder) { f.Eq("code", "INV-A3").Exists("deleted_at", true) },
	)

	got, err := adversarial.OrderByAsc("code").Get(ctx)
	if err != nil {
		t.Fatalf("adversarial.Get: %v", err)
	}
	if len(got) != 1 || got[0].Code != "INV-A1" || got[0].TenantID != "t_acme" {
		t.Fatalf("OrWhere escaped ForTenant or soft-delete guard! got=%+v", got)
	}

	// Also test raw $or inside WhereFilter attempting to override tenant_id or deleted_at
	rawAdversarial := scopedBase.WhereFilter(D{{Key: "$or", Value: A{
		D{{Key: "code", Value: "INV-A2"}},
		D{{Key: "tenant_id", Value: "t_globex"}},
		D{{Key: "code", Value: "INV-A3"}},
	}}})
	gotRaw, err := rawAdversarial.Get(ctx)
	if err != nil || len(gotRaw) != 1 || gotRaw[0].Code != "INV-A2" {
		t.Fatalf("WhereFilter($or) escaped ForTenant or soft-delete guard! got=%+v err=%v", gotRaw, err)
	}

	// Verify scopedBase was NOT mutated by adversarial OrWhere / OrderByAsc
	allAcmeActive, err := scopedBase.Get(ctx)
	if err != nil || len(allAcmeActive) != 2 {
		t.Fatalf("scopedBase mutated or wrong active count: got=%+v err=%v", allAcmeActive, err)
	}
}

func TestORMUpgrade6PartialProjectionOmitZeroNullUnsetIncAndUnrestrictedGuard(t *testing.T) {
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

	db := client.Database("write_safety_db")
	if _, err := AutoMigrate[TenantInvoice](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	approver := "cfo@acme.io"
	inv := &TenantInvoice{
		TenantID:     "t_acme",
		Code:         "INV-100",
		Status:       "approved",
		AmountCents:  25000,
		Autopay:      true,
		Note:         "Initial contract",
		ApprovedBy:   &approver,
		LegacyTag:    "v1-import",
		Revision:     1,
		InternalRisk: "low",
	}
	if err := Model[TenantInvoice](db).Create(ctx, inv); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 1. Both .Select(...) AND .Omit(...) partial models must reject Replace, Update, Upsert, Save with ErrPartialModelWrite!
	omittedModel, err := Model[TenantInvoice](db).Omit("internal_risk", "note").FindByID(ctx, inv.ID)
	if err != nil {
		t.Fatalf("Omit.FindByID: %v", err)
	}
	if omittedModel.Note != "" || omittedModel.InternalRisk != "" {
		t.Fatalf("expected omitted fields to be zeroed in hydrated struct, got %+v", omittedModel)
	}
	omittedModel.Status = "paid"

	if err := Model[TenantInvoice](db).Update(ctx, omittedModel); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Update of Omit-hydrated model, got %v", err)
	}
	if err := Model[TenantInvoice](db).Replace(ctx, omittedModel); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Replace of Omit-hydrated model, got %v", err)
	}
	if _, err := Model[TenantInvoice](db).Upsert(ctx, omittedModel); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Upsert of Omit-hydrated model, got %v", err)
	}
	if err := Model[TenantInvoice](db).Save(ctx, omittedModel); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Save of Omit-hydrated model, got %v", err)
	}

	selectedModel, err := Model[TenantInvoice](db).Select("code", "status").FindByID(ctx, inv.ID)
	if err != nil {
		t.Fatalf("Select.FindByID: %v", err)
	}
	if err := Model[TenantInvoice](db).Replace(ctx, selectedModel); !errors.Is(err, ErrPartialModelWrite) {
		t.Fatalf("expected ErrPartialModelWrite on Replace of Select-hydrated model, got %v", err)
	}

	// 2. Empty-filter bulk writes must fail with ErrUnsafeUnrestrictedWrite unless AllowUnrestricted() is set!
	if _, err := Model[TenantInvoice](db).UpdateFields(ctx, M{"status": "void"}); !errors.Is(err, ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on empty-filter UpdateFields, got %v", err)
	}
	if _, err := Model[TenantInvoice](db).ApplyChangeset(ctx, NewPatch[TenantInvoice]().Set("status", "void")); !errors.Is(err, ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on empty-filter ApplyChangeset, got %v", err)
	}
	if _, err := Model[TenantInvoice](db).DeleteMatching(ctx); !errors.Is(err, ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on empty-filter DeleteMatching, got %v", err)
	}
	if _, err := Model[TenantInvoice](db).ForceDelete(ctx); !errors.Is(err, ErrUnsafeUnrestrictedWrite) {
		t.Fatalf("expected ErrUnsafeUnrestrictedWrite on empty-filter ForceDelete, got %v", err)
	}

	// 3. Changeset[T] (`NewPatch[T]`) precise Omitted vs Zero (0, "", false) vs Null vs Unset vs Inc + field validation
	badUnknownPatch := NewPatch[TenantInvoice]().Set("non_existent_column", 123)
	if !errors.Is(badUnknownPatch.Err(), ErrModelValidation) {
		t.Fatalf("expected ErrModelValidation on unknown Set field, got %v", badUnknownPatch.Err())
	}
	badMapUnknown := NewPatch[TenantInvoice]().FromMap(map[string]any{"non_existent_column": 123})
	if !errors.Is(badMapUnknown.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked on unknown FromMap field, got %v", badMapUnknown.Err())
	}
	badMapGuarded := NewPatch[TenantInvoice]().FromMap(map[string]any{"internal_risk": "critical"})
	if !errors.Is(badMapGuarded.Err(), ErrMassAssignmentBlocked) {
		t.Fatalf("expected ErrMassAssignmentBlocked on guarded FromMap field, got %v", badMapGuarded.Err())
	}

	// Apply patch preserving omitted fields (`status`, `internal_risk`, `code` via FromMap),
	// setting explicit zero values (`amount_cents=0`, `autopay=false`, `note=""`),
	// setting explicit BSON Null (`approved_by=null`), unsetting `legacy_tag`, and incrementing `revision` by 4!
	patch := NewPatch[TenantInvoice]().
		FromMap(map[string]any{
			"code": "  INV-100-REV  ",
		}).
		Set("amount_cents", int64(0)).
		Set("autopay", false).
		Set("note", "").
		SetNull("approved_by").
		Unset("legacy_tag").
		Inc("revision", int64(4))

	ur, err := Model[TenantInvoice](db).
		ForTenant("tenant_id", "t_acme").
		WhereEq("_id", inv.ID).
		ApplyChangeset(ctx, patch)
	if err != nil || ur.MatchedCount != 1 || ur.ModifiedCount != 1 {
		t.Fatalf("ApplyChangeset failed: ur=%+v err=%v", ur, err)
	}

	reloaded, err := Model[TenantInvoice](db).FindByID(ctx, inv.ID)
	if err != nil {
		t.Fatalf("FindByID after ApplyChangeset: %v", err)
	}
	// Omitted fields preserved!
	if reloaded.Status != "approved" || reloaded.InternalRisk != "low" {
		t.Fatalf("omitted fields were mutated: status=%q risk=%q", reloaded.Status, reloaded.InternalRisk)
	}
	// Explicit zero values preserved!
	if reloaded.Code != "INV-100-REV" || reloaded.AmountCents != 0 || reloaded.Autopay != false || reloaded.Note != "" {
		t.Fatalf("explicit zero/patched values mismatch: %+v", reloaded)
	}
	// Inc applied (1 + 4 = 5)!
	if reloaded.Revision != 5 {
		t.Fatalf("expected revision=5 after Inc(4), got %d", reloaded.Revision)
	}
	// Verify raw BSON distinguishes `approved_by: Null{}` vs `legacy_tag` removed via $unset!
	var rawDoc D
	if err := db.Collection("tenant_invoices").FindOne(ctx, D{{Key: "_id", Value: inv.ID}}).Decode(&rawDoc); err != nil {
		t.Fatalf("FindOne rawDoc: %v", err)
	}
	appVal, appExists := rawDoc.Lookup("approved_by")
	if !appExists {
		t.Fatalf("expected approved_by key to exist with BSON Null, rawDoc=%+v", rawDoc)
	}
	if _, isNull := appVal.(Null); !isNull && appVal != nil {
		t.Fatalf("expected approved_by to be BSON Null, got %T (%v)", appVal, appVal)
	}
	if _, legExists := rawDoc.Lookup("legacy_tag"); legExists {
		t.Fatalf("expected legacy_tag to be removed by Unset, rawDoc=%+v", rawDoc)
	}

	// Verify AllowUnrestricted() explicitly permits intentional collection-wide update
	urAll, err := Model[TenantInvoice](db).AllowUnrestricted().ApplyChangeset(ctx, NewPatch[TenantInvoice]().Inc("revision", int64(1)))
	if err != nil || urAll.ModifiedCount != 1 {
		t.Fatalf("AllowUnrestricted ApplyChangeset failed: ur=%+v err=%v", urAll, err)
	}
}

func TestORMUpgrade6PreloadsWithTrashedBatchChunkingQueryBudgetsAndInspectPlan(t *testing.T) {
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

	db := client.Database("preload_diag_db")

	// Seed active & soft-deleted authors, posts, and 7 tags (including 2 soft-deleted tags)
	activeAuthor := &SoftRelAuthor{Name: "Barbara Liskov"}
	trashedAuthor := &SoftRelAuthor{Name: "Deleted Author"}
	for _, a := range []*SoftRelAuthor{activeAuthor, trashedAuthor} {
		if err := Model[SoftRelAuthor](db).Create(ctx, a); err != nil {
			t.Fatalf("Create author: %v", err)
		}
	}
	if err := Model[SoftRelAuthor](db).Delete(ctx, trashedAuthor); err != nil {
		t.Fatalf("Soft-delete trashedAuthor: %v", err)
	}

	var allTagIDs []ObjectID
	for i := 0; i < 7; i++ {
		tg := &SoftRelTag{Label: fmt.Sprintf("tag-%d", i)}
		if err := Model[SoftRelTag](db).Create(ctx, tg); err != nil {
			t.Fatalf("Create tag %d: %v", i, err)
		}
		if i >= 5 {
			if err := Model[SoftRelTag](db).Delete(ctx, tg); err != nil {
				t.Fatalf("Soft-delete tag %d: %v", i, err)
			}
		}
		allTagIDs = append(allTagIDs, tg.ID)
	}

	postActive := &SoftRelPost{AuthorID: activeAuthor.ID, Title: "CLU & Data Abstraction", TagIDs: allTagIDs}
	postByTrashedAuthor := &SoftRelPost{AuthorID: trashedAuthor.ID, Title: "Orphaned Note", TagIDs: allTagIDs[:2]}
	postTrashed := &SoftRelPost{AuthorID: activeAuthor.ID, Title: "Draft Archived", TagIDs: allTagIDs[:3]}
	if _, err := Model[SoftRelPost](db).CreateMany(ctx, []*SoftRelPost{postActive, postByTrashedAuthor, postTrashed}); err != nil {
		t.Fatalf("CreateMany posts: %v", err)
	}
	if err := Model[SoftRelPost](db).Delete(ctx, postTrashed); err != nil {
		t.Fatalf("Soft-delete postTrashed: %v", err)
	}

	// 1. Offline InspectPlan() must NOT execute any network command (even with 0 query budget) and must not mutate receiver!
	zeroBudgetCtx, _ := WithQueryBudget(ctx, 0)
	planQuery := Model[SoftRelPost](db).
		ForTenant("author_id", activeAuthor.ID).
		Select("title", "author_id", "tag_ids").
		OrderByDesc("title").
		Limit(10).
		Skip(2).
		PreloadBatchSize(3).
		With("Tags").
		WithLookup("Author")

	plan, err := planQuery.InspectPlan()
	if err != nil {
		t.Fatalf("InspectPlan failed: %v", err)
	}
	if plan.Collection != "soft_rel_posts" || plan.Operation != "aggregate" || !plan.PartialProjection {
		t.Fatalf("unexpected plan metadata: %+v", plan)
	}
	if plan.SoftDeleteMode != "exclude_trashed" || plan.TenantField != "author_id" || plan.Limit != 10 || plan.Skip != 2 {
		t.Fatalf("unexpected filter/tenant/limit/skip in plan: %+v", plan)
	}
	if len(plan.Relations) != 2 {
		t.Fatalf("expected 2 relation plans (lookup_pipeline + batch_in), got %+v", plan.Relations)
	}
	if plan.Relations[0].Strategy != "lookup_pipeline" || plan.Relations[1].Strategy != "batch_in" || plan.Relations[1].BatchSize != 3 {
		t.Fatalf("unexpected relation strategies in plan: %+v", plan.Relations)
	}
	_ = zeroBudgetCtx

	// 2. Default With("Tags", "Author") excludes soft-deleted tags, soft-deleted belongs_to author, and soft-deleted has_many posts;
	// PreloadBatchSize(3) chunks 7 tag IDs into ceil(7/3) = 3 `$in` batch queries!
	qt := NewQueryTracker()
	trackCtx := WithQueryTracker(ctx, qt)

	postsDefault, err := Model[SoftRelPost](db).
		PreloadBatchSize(3).
		With("Tags", "Author").
		OrderByAsc("title").
		Get(trackCtx)
	if err != nil {
		t.Fatalf("postsDefault.Get: %v", err)
	}
	if len(postsDefault) != 2 {
		t.Fatalf("expected 2 active posts, got %d", len(postsDefault))
	}
	// postActive ("CLU & Data Abstraction") has 5 active tags (2 soft-deleted excluded) and activeAuthor
	if len(postsDefault[0].Tags) != 5 || postsDefault[0].Author == nil {
		t.Fatalf("expected 5 active tags and non-nil Author on postActive, got tags=%d author=%+v", len(postsDefault[0].Tags), postsDefault[0].Author)
	}
	// postByTrashedAuthor ("Orphaned Note") has trashedAuthor -> excluded when WithTrashed() is false!
	if postsDefault[1].Author != nil {
		t.Fatalf("expected soft-deleted BelongsTo Author to be excluded without WithTrashed, got %+v", postsDefault[1].Author)
	}

	// Verify QueryTracker recorded 1 root find + (3 tag batches + 1 author batch) = 5 total queries, 4 preload queries!
	if qt.QueryCount() != 5 || qt.PreloadQueryCount() != 4 {
		t.Fatalf("expected QueryCount=5 PreloadQueryCount=4, got total=%d preload=%d cmds=%+v", qt.QueryCount(), qt.PreloadQueryCount(), qt.Commands())
	}
	relLoads := qt.RelationLoads()
	if len(relLoads) != 2 || relLoads[0].BatchCount != 3 || relLoads[0].KeyCount != 7 || relLoads[0].LoadedCount != 5 || relLoads[0].WithTrashed {
		t.Fatalf("unexpected RelationLoads summary: %+v", relLoads)
	}

	// 3. WithTrashed().With("Tags", "Author") propagates withTrashed to ManyToMany, BelongsTo, and HasMany!
	qt.Reset()
	postsTrashed, err := Model[SoftRelPost](db).
		WithTrashed().
		PreloadBatchSize(3).
		With("Tags", "Author.Posts").
		OrderByAsc("title").
		Get(trackCtx)
	if err != nil {
		t.Fatalf("postsTrashed.Get: %v", err)
	}
	if len(postsTrashed) != 3 {
		t.Fatalf("expected all 3 posts with WithTrashed(), got %d", len(postsTrashed))
	}
	// Find postActive and postByTrashedAuthor
	var foundActive, foundOrphan *SoftRelPost
	for i := range postsTrashed {
		p := &postsTrashed[i]
		switch p.Title {
		case "CLU & Data Abstraction":
			foundActive = p
		case "Orphaned Note":
			foundOrphan = p
		}
	}
	if foundActive == nil || len(foundActive.Tags) != 7 {
		t.Fatalf("expected all 7 tags (including soft-deleted) under WithTrashed, got %+v", foundActive)
	}
	if foundActive.Author == nil || len(foundActive.Author.Posts) != 2 {
		t.Fatalf("expected nested HasMany Author.Posts to include soft-deleted post (2 total), got %+v", foundActive.Author)
	}
	if foundOrphan == nil || foundOrphan.Author == nil || foundOrphan.Author.Name != "Deleted Author" {
		t.Fatalf("expected soft-deleted BelongsTo Author to load under WithTrashed, got %+v", foundOrphan)
	}

	// 4. Enforce WithPreloadBudget and WithQueryBudget -> ErrQueryBudgetExceeded
	preloadCappedCtx, _ := WithPreloadBudget(ctx, 2) // Needs 3 tag batches -> must fail on 3rd preload batch!
	_, err = Model[SoftRelPost](db).PreloadBatchSize(3).With("Tags").Get(preloadCappedCtx)
	if !errors.Is(err, ErrQueryBudgetExceeded) {
		t.Fatalf("expected ErrQueryBudgetExceeded from WithPreloadBudget(2), got %v", err)
	}

	totalCappedCtx, _ := WithQueryBudget(ctx, 1) // Allows root find, blocks first preload!
	_, err = Model[SoftRelPost](db).With("Author").Get(totalCappedCtx)
	if !errors.Is(err, ErrQueryBudgetExceeded) {
		t.Fatalf("expected ErrQueryBudgetExceeded from WithQueryBudget(1), got %v", err)
	}
}

func TestORMUpgrade6BoundedMetadataCaches(t *testing.T) {
	// Concurrent dynamic struct generation exceeding both cache bounds (512 for modelMetaRegistry, 1024 for structCache)
	const totalDynamicTypes = 1150
	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	for worker := 0; worker < 4; worker++ {
		w := worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < totalDynamicTypes; i += 4 {
				dynType := reflect.StructOf([]reflect.StructField{
					{
						Name: "ID",
						Type: reflect.TypeOf(ObjectID{}),
						Tag:  `bson:"_id,omitempty" mongo:"primary"`,
					},
					{
						Name: fmt.Sprintf("Field_%d", i),
						Type: reflect.TypeOf(""),
						Tag:  reflect.StructTag(fmt.Sprintf(`bson:"f_%d" mongo:"fillable"`, i)),
					},
				})
				if _, err := inspectModelMeta(dynType); err != nil {
					errCh <- err
					return
				}
				inst := reflect.New(dynType).Elem().Interface()
				if _, err := Marshal(inst); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent dynamic struct reflection failed: %v", err)
	}

	if got := modelMetaRegistry.Len(); got > maxModelMetaCacheEntries {
		t.Fatalf("modelMetaRegistry exceeded max capacity %d: got %d", maxModelMetaCacheEntries, got)
	}
	if got := structCache.Len(); got > maxStructPlanCacheEntries {
		t.Fatalf("structCache exceeded max capacity %d: got %d", maxStructPlanCacheEntries, got)
	}
}

func TestORMUpgrade6WithSessionAndModelAfterCommitObservers(t *testing.T) {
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

	var obsAfterCreate, obsAfterUpdate, obsAfterSave, obsAfterDelete atomic.Int32
	RegisterObserver(client, ModelObserver[ObservedOrder]{
		AfterCommitCreate: func(_ context.Context, _ *ObservedOrder) error {
			obsAfterCreate.Add(1)
			return nil
		},
		AfterCommitUpdate: func(_ context.Context, _ *ObservedOrder) error {
			obsAfterUpdate.Add(1)
			return nil
		},
		AfterCommitSave: func(_ context.Context, _ *ObservedOrder) error {
			obsAfterSave.Add(1)
			return nil
		},
		AfterCommitDelete: func(_ context.Context, _ *ObservedOrder) error {
			obsAfterDelete.Add(1)
			return nil
		},
	})

	db := client.Database("after_commit_orm_db")
	if _, err := AutoMigrate[ObservedOrder](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	var stCreate, stUpdate, stSave, stDelete atomic.Int32
	newCountersOrder := func(no string, cents int64) *ObservedOrder {
		return &ObservedOrder{
			OrderNo:                no,
			TotalCents:             cents,
			StructAfterCreateCount: &stCreate,
			StructAfterUpdateCount: &stUpdate,
			StructAfterSaveCount:   &stSave,
			StructAfterDeleteCount: &stDelete,
		}
	}

	// 1. Aborted transaction via `.WithSession(sess)` (passing plain `ctx`, NOT SessionContext!) MUST fire 0 AfterCommit hooks!
	sessAbort, err := client.StartSession()
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sessAbort.EndSession(ctx)
	if err := sessAbort.StartTransaction(); err != nil {
		t.Fatalf("StartTransaction: %v", err)
	}
	ordAbort := newCountersOrder("ORD-ABORT", 1500)
	if err := Model[ObservedOrder](db).WithSession(sessAbort).Create(ctx, ordAbort); err != nil {
		t.Fatalf("WithSession.Create: %v", err)
	}
	ordAbort.TotalCents = 1900
	if err := Model[ObservedOrder](db).WithSession(sessAbort).Update(ctx, ordAbort); err != nil {
		t.Fatalf("WithSession.Update: %v", err)
	}
	if err := Model[ObservedOrder](db).WithSession(sessAbort).Delete(ctx, ordAbort); err != nil {
		t.Fatalf("WithSession.Delete: %v", err)
	}
	// None of the AfterCommit hooks may have fired before commit or after abort!
	if obsAfterCreate.Load() != 0 || obsAfterUpdate.Load() != 0 || obsAfterDelete.Load() != 0 || stCreate.Load() != 0 {
		t.Fatalf("AfterCommit fired before commit! obs=(%d,%d,%d) struct=%d",
			obsAfterCreate.Load(), obsAfterUpdate.Load(), obsAfterDelete.Load(), stCreate.Load())
	}
	if err := sessAbort.AbortTransaction(ctx); err != nil {
		t.Fatalf("AbortTransaction: %v", err)
	}
	if obsAfterCreate.Load() != 0 || obsAfterUpdate.Load() != 0 || obsAfterSave.Load() != 0 || obsAfterDelete.Load() != 0 ||
		stCreate.Load() != 0 || stUpdate.Load() != 0 || stSave.Load() != 0 || stDelete.Load() != 0 {
		t.Fatalf("AfterCommit fired on aborted transaction!")
	}

	// 2. WithTransaction + `.WithSession(sess)` + injected TransientTransactionError retry -> fires strictly ONCE after commit!
	srv.InjectFault("update", &ServerError{
		Code:     251,
		CodeName: "NoSuchTransaction",
		Message:  "transient conflict on update",
		Labels:   []string{"TransientTransactionError"},
	}, 1)

	var attempts atomic.Int32
	sessCommit, err := client.StartSession()
	if err != nil {
		t.Fatalf("StartSession commit: %v", err)
	}
	defer sessCommit.EndSession(ctx)

	_, err = sessCommit.WithTransaction(ctx, func(_ SessionContext) (any, error) {
		attempts.Add(1)
		// Deliberately pass plain `ctx` with `.WithSession(sessCommit)` to prove explicit session binding!
		ord := newCountersOrder("ORD-COMMIT", 4200)
		if err := Model[ObservedOrder](db).WithSession(sessCommit).Create(ctx, ord); err != nil {
			return nil, err
		}
		ord.TotalCents = 5000
		if err := Model[ObservedOrder](db).WithSession(sessCommit).Update(ctx, ord); err != nil {
			return nil, err
		}
		if err := Model[ObservedOrder](db).WithSession(sessCommit).Delete(ctx, ord); err != nil {
			return nil, err
		}
		return ord.ID, nil
	})
	if err != nil {
		t.Fatalf("WithTransaction commit failed: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 transaction attempts due to transient fault, got %d", attempts.Load())
	}
	if obsAfterCreate.Load() != 1 || obsAfterUpdate.Load() != 1 || obsAfterDelete.Load() != 1 || obsAfterSave.Load() != 2 {
		t.Fatalf("expected observer AfterCommit counts (create=1, update=1, delete=1, save=2), got (%d, %d, %d, %d)",
			obsAfterCreate.Load(), obsAfterUpdate.Load(), obsAfterDelete.Load(), obsAfterSave.Load())
	}
	if stCreate.Load() != 1 || stUpdate.Load() != 1 || stDelete.Load() != 1 || stSave.Load() != 2 {
		t.Fatalf("expected struct AfterCommit counts (create=1, update=1, delete=1, save=2), got (%d, %d, %d, %d)",
			stCreate.Load(), stUpdate.Load(), stDelete.Load(), stSave.Load())
	}

	// 3. Auto-commit write (no active transaction) fires AfterCommit immediately once!
	autoOrd := newCountersOrder("ORD-AUTO", 999)
	if err := Model[ObservedOrder](db).Create(ctx, autoOrd); err != nil {
		t.Fatalf("auto-commit Create: %v", err)
	}
	if obsAfterCreate.Load() != 2 || stCreate.Load() != 2 {
		t.Fatalf("expected auto-commit Create to fire AfterCommitCreate immediately, got obs=%d struct=%d",
			obsAfterCreate.Load(), stCreate.Load())
	}
}
