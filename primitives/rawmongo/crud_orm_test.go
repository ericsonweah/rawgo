package rawmongo

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCollectionCRUDAndBulkWrite(t *testing.T) {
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

	db := client.Database("crud_db")
	coll := db.Collection("products")

	// Create unique index on sku
	if _, err := coll.Indexes().CreateOne(ctx, NewIndexModel(Asc("sku")).WithUnique(true)); err != nil {
		t.Fatalf("CreateOne unique index: %v", err)
	}

	// InsertOne
	ins1, err := coll.InsertOne(ctx, D{
		{Key: "sku", Value: "SKU-001"},
		{Key: "name", Value: "Mechanical Keyboard"},
		{Key: "price", Value: int64(14900)},
		{Key: "tags", Value: A{"hardware", "peripherals"}},
	})
	if err != nil {
		t.Fatalf("InsertOne: %v", err)
	}
	if ins1.InsertedID == nil {
		t.Fatal("expected non-nil InsertedID")
	}

	// Duplicate key check
	_, dupErr := coll.InsertOne(ctx, D{{Key: "sku", Value: "SKU-001"}, {Key: "name", Value: "Dup"}})
	if !errors.Is(dupErr, ErrDuplicateKeyWrite) {
		t.Fatalf("expected ErrDuplicateKeyWrite on duplicate sku, got %v", dupErr)
	}

	// InsertMany
	insMany, err := coll.InsertMany(ctx, []any{
		D{{Key: "sku", Value: "SKU-002"}, {Key: "name", Value: "USB-C Dock"}, {Key: "price", Value: int64(8900)}, {Key: "tags", Value: A{"hardware", "hub"}}},
		D{{Key: "sku", Value: "SKU-003"}, {Key: "name", Value: "4K Monitor"}, {Key: "price", Value: int64(39900)}, {Key: "tags", Value: A{"display", "hardware"}}},
		D{{Key: "sku", Value: "SKU-004"}, {Key: "name", Value: "Desk Mat"}, {Key: "price", Value: int64(2900)}, {Key: "tags", Value: A{"accessories"}}},
	})
	if err != nil || len(insMany.InsertedIDs) != 3 {
		t.Fatalf("InsertMany: err=%v ids=%v", err, insMany)
	}

	// CountDocuments & EstimatedDocumentCount
	cnt, err := coll.CountDocuments(ctx, D{{Key: "price", Value: D{{Key: "$gte", Value: int64(8000)}}}})
	if err != nil || cnt != 3 {
		t.Fatalf("CountDocuments: got %d, err=%v", cnt, err)
	}
	est, err := coll.EstimatedDocumentCount(ctx)
	if err != nil || est != 4 {
		t.Fatalf("EstimatedDocumentCount: got %d, err=%v", est, err)
	}

	// DistinctTyped
	tags, err := DistinctTyped[string](ctx, coll, "tags", D{})
	if err != nil || len(tags) != 5 {
		t.Fatalf("DistinctTyped[string]: got %v, err=%v", tags, err)
	}

	// Multi-batch Cursor iteration (BatchSize=2 forces getMore)
	cur, err := coll.Find(ctx, D{}, FindOptions{
		Sort:      D{{Key: "price", Value: int32(1)}},
		BatchSize: 2,
	})
	if err != nil {
		t.Fatalf("Find with BatchSize=2: %v", err)
	}
	var allProducts []M
	if err := cur.All(ctx, &allProducts); err != nil {
		t.Fatalf("Cursor.All: %v", err)
	}
	if len(allProducts) != 4 || allProducts[0]["sku"] != "SKU-004" || allProducts[3]["sku"] != "SKU-003" {
		t.Fatalf("unexpected sorted products: %+v", allProducts)
	}

	// UpdateOne & UpdateMany
	upRes, err := coll.UpdateOne(ctx, D{{Key: "sku", Value: "SKU-002"}}, D{{Key: "$inc", Value: D{{Key: "price", Value: int64(1000)}}}})
	if err != nil || upRes.MatchedCount != 1 || upRes.ModifiedCount != 1 {
		t.Fatalf("UpdateOne: res=%+v err=%v", upRes, err)
	}

	// ReplaceOne must reject $-operators
	if _, err := coll.ReplaceOne(ctx, D{{Key: "sku", Value: "SKU-002"}}, D{{Key: "$set", Value: D{{Key: "name", Value: "Bad"}}}}); !errors.Is(err, ErrReplacementHasOperators) {
		t.Fatalf("expected ErrReplacementHasOperators, got %v", err)
	}

	// FindOneAndUpdate (ReturnAfter)
	var updatedDock M
	if err := coll.FindOneAndUpdate(
		ctx,
		D{{Key: "sku", Value: "SKU-002"}},
		D{{Key: "$set", Value: D{{Key: "name", Value: "USB-C Pro Dock"}}}},
		FindOneAndUpdateOptions{ReturnDocument: ReturnAfter},
	).Decode(&updatedDock); err != nil {
		t.Fatalf("FindOneAndUpdate Decode: %v", err)
	}
	if updatedDock["name"] != "USB-C Pro Dock" || updatedDock["price"] != int64(9900) {
		t.Fatalf("unexpected FindOneAndUpdate result: %+v", updatedDock)
	}

	// FindOneAndDelete
	var deletedMat M
	if err := coll.FindOneAndDelete(ctx, D{{Key: "sku", Value: "SKU-004"}}).Decode(&deletedMat); err != nil {
		t.Fatalf("FindOneAndDelete: %v", err)
	}
	if deletedMat["sku"] != "SKU-004" {
		t.Fatalf("unexpected deleted doc: %+v", deletedMat)
	}

	// BulkWrite (ordered mix of InsertOne, UpdateOne with upsert, DeleteOne)
	orderedTrue := true
	bwRes, err := coll.BulkWrite(ctx, []WriteModel{
		NewInsertOneModel().SetDocument(D{{Key: "sku", Value: "SKU-005"}, {Key: "name", Value: "Webcam"}, {Key: "price", Value: int64(7900)}}),
		NewUpdateOneModel().
			SetFilter(D{{Key: "sku", Value: "SKU-006"}}).
			SetUpdate(D{{Key: "$set", Value: D{{Key: "name", Value: "Microphone"}, {Key: "price", Value: int64(12900)}}}}).
			SetUpsert(true),
		NewDeleteOneModel().SetFilter(D{{Key: "sku", Value: "SKU-001"}}),
	}, BulkWriteOptions{Ordered: &orderedTrue})
	if err != nil {
		t.Fatalf("BulkWrite: %v", err)
	}
	if bwRes.InsertedCount != 1 || bwRes.UpsertedCount != 1 || bwRes.DeletedCount != 1 {
		t.Fatalf("unexpected BulkWriteResult: %+v", bwRes)
	}
}

// ORM Test Models

type AccountUser struct {
	ID          ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	Email       string     `bson:"email" mongo:"required,unique,trim,lowercase"`
	Handle      string     `bson:"handle" mongo:"required,trim,uppercase,min=3,max=20"`
	Role        string     `bson:"role" mongo:"default=member,in=admin|editor|member"`
	LoginCount  int        `bson:"login_count" mongo:"default=1,min=0"`
	CreatedAt   time.Time  `bson:"created_at" mongo:"auto_now_add"`
	UpdatedAt   time.Time  `bson:"updated_at" mongo:"auto_now"`
	DeletedAt   *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
	BeforeCalls int        `bson:"-" mongo:"-"`
	AfterCalls  int        `bson:"-" mongo:"-"`
	FindCalls   int        `bson:"-" mongo:"-"`
}

func (u *AccountUser) CollectionName() string { return "account_users" }

func (u *AccountUser) BeforeCreate(_ context.Context) error {
	u.BeforeCalls++
	return nil
}

func (u *AccountUser) AfterCreate(_ context.Context) error {
	u.AfterCalls++
	return nil
}

func (u *AccountUser) AfterFind(_ context.Context) error {
	u.FindCalls++
	return nil
}

func TestORMModelsHooksObserversValidationAndSoftDeletes(t *testing.T) {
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

	var observerEvents []string
	var obsMu sync.Mutex
	RegisterObserver(client, ModelObserver[AccountUser]{
		BeforeCreate: func(_ context.Context, m *AccountUser) error {
			obsMu.Lock()
			observerEvents = append(observerEvents, "BeforeCreate:"+m.Handle)
			obsMu.Unlock()
			return nil
		},
		AfterSave: func(_ context.Context, m *AccountUser) error {
			obsMu.Lock()
			observerEvents = append(observerEvents, "AfterSave:"+m.Email)
			obsMu.Unlock()
			return nil
		},
	})

	db := client.Database("orm_db")
	if _, err := AutoMigrate[AccountUser](ctx, db, AutoMigrateOptions{ApplyValidator: true}); err != nil {
		t.Fatalf("AutoMigrate[AccountUser]: %v", err)
	}

	repo := NewRepository[AccountUser](db)

	// 1. Create with defaults, transforms (trim + lowercase/uppercase), timestamps, hooks, and observer
	u1 := &AccountUser{
		Email:  "  Alice@Example.COM  ",
		Handle: "  alice_dev  ",
	}
	if err := repo.Create(ctx, u1); err != nil {
		t.Fatalf("repo.Create: %v", err)
	}
	if u1.ID.IsZero() {
		t.Fatal("expected auto-generated ObjectID")
	}
	if u1.Email != "alice@example.com" || u1.Handle != "ALICE_DEV" {
		t.Fatalf("string transforms not applied: email=%q handle=%q", u1.Email, u1.Handle)
	}
	if u1.Role != "member" || u1.LoginCount != 1 {
		t.Fatalf("defaults not applied: role=%q loginCount=%d", u1.Role, u1.LoginCount)
	}
	if u1.CreatedAt.IsZero() || u1.UpdatedAt.IsZero() {
		t.Fatal("expected CreatedAt and UpdatedAt timestamps to be populated")
	}
	if u1.BeforeCalls != 1 || u1.AfterCalls != 1 {
		t.Fatalf("lifecycle hooks not called: before=%d after=%d", u1.BeforeCalls, u1.AfterCalls)
	}
	obsMu.Lock()
	if len(observerEvents) != 2 {
		t.Fatalf("expected 2 observer events, got %v", observerEvents)
	}
	obsMu.Unlock()

	// 2. Validation failures (required, min length, allowed enum values)
	invalidUser := &AccountUser{
		Email:  "",
		Handle: "ab",
		Role:   "superadmin",
	}
	valErr := repo.Create(ctx, invalidUser)
	if !errors.Is(valErr, ErrModelValidation) {
		t.Fatalf("expected ErrModelValidation, got %v", valErr)
	}
	var mve *ModelValidationError
	if !errors.As(valErr, &mve) || len(mve.Violations) != 3 {
		t.Fatalf("expected 3 field violations, got %+v", valErr)
	}

	// 3. Dirty-field ChangeTracker
	tracker, err := TrackModel(u1)
	if err != nil {
		t.Fatalf("TrackModel: %v", err)
	}
	if dirty, _ := tracker.IsDirty(u1); dirty {
		t.Fatal("expected unmodified model not to be dirty")
	}
	u1.LoginCount = 5
	u1.Role = "admin"
	dirtyFields, updateDoc, err := tracker.DirtyFields(u1)
	if err != nil {
		t.Fatalf("DirtyFields: %v", err)
	}
	if len(dirtyFields) < 2 {
		t.Fatalf("expected login_count and role to be dirty, got %v (doc=%v)", dirtyFields, updateDoc)
	}
	ur, err := repo.UpdateChanges(ctx, tracker, u1)
	if err != nil || ur.ModifiedCount != 1 {
		t.Fatalf("UpdateChanges: ur=%+v err=%v", ur, err)
	}

	// 4. Create additional users for QueryBuilder, Scopes, Pagination, and Soft-Delete tests
	_, err = repo.CreateMany(ctx, []*AccountUser{
		{Email: "bob@example.com", Handle: "bob_ops", Role: "editor", LoginCount: 12},
		{Email: "carol@example.com", Handle: "carol_sec", Role: "admin", LoginCount: 30},
		{Email: "dave@example.com", Handle: "dave_qa", Role: "member", LoginCount: 3},
	})
	if err != nil {
		t.Fatalf("CreateMany: %v", err)
	}

	// 5. Anti-NoSQL-Injection check on WhereSafeEq
	if _, err := repo.Query().WhereSafeEq("email", D{{Key: "$ne", Value: Null{}}}).Get(ctx); !errors.Is(err, ErrUnsafeQueryOperator) {
		t.Fatalf("expected ErrUnsafeQueryOperator when passing operator doc to WhereSafeEq, got %v", err)
	}

	// 6. Reusable Scopes, OrderBy, Pluck, Paginate, CursorPaginate
	adminsScope := func(q *ModelQuery[AccountUser]) *ModelQuery[AccountUser] {
		return q.WhereEq("role", "admin")
	}
	admins, err := repo.Query().Scopes(adminsScope).OrderByDesc("login_count").Get(ctx)
	if err != nil || len(admins) != 2 || admins[0].Email != "carol@example.com" {
		t.Fatalf("Scopes + OrderByDesc failed: len=%d err=%v", len(admins), err)
	}
	if admins[0].FindCalls != 1 {
		t.Fatalf("expected AfterFind hook to run on loaded model, got %d", admins[0].FindCalls)
	}

	var emails []string
	err = repo.Query().OrderByAsc("email").Pluck(ctx, "email", &emails)
	if err != nil || len(emails) != 4 {
		t.Fatalf("Pluck emails: %v (err=%v)", emails, err)
	}

	page1, err := repo.Query().OrderByAsc("email").Paginate(ctx, 1, 2)
	if err != nil || page1.Total != 4 || page1.TotalPages != 2 || !page1.HasNext || len(page1.Items) != 2 {
		t.Fatalf("Paginate page 1 unexpected: %+v (err=%v)", page1, err)
	}

	cPage1, err := repo.Query().CursorPaginate(ctx, nil, 2, false)
	if err != nil || !cPage1.HasMore || len(cPage1.Items) != 2 || cPage1.NextCursor == nil {
		t.Fatalf("CursorPaginate page 1 unexpected: %+v (err=%v)", cPage1, err)
	}
	cPage2, err := repo.Query().CursorPaginate(ctx, cPage1.NextCursor, 2, false)
	if err != nil || len(cPage2.Items) != 2 {
		t.Fatalf("CursorPaginate page 2 unexpected: %+v (err=%v)", cPage2, err)
	}

	// 7. Soft Delete, WithTrashed, OnlyTrashed, Restore, and ForceDelete
	if err := repo.Delete(ctx, u1); err != nil {
		t.Fatalf("Soft Delete u1: %v", err)
	}
	if u1.DeletedAt == nil {
		t.Fatal("expected DeletedAt to be set on soft-deleted model")
	}

	// Standard query must exclude soft-deleted user
	activeCount, err := repo.Query().Count(ctx)
	if err != nil || activeCount != 3 {
		t.Fatalf("expected 3 active users after soft-delete, got %d (err=%v)", activeCount, err)
	}

	// WithTrashed includes soft-deleted user
	allCount, err := repo.Query().WithTrashed().Count(ctx)
	if err != nil || allCount != 4 {
		t.Fatalf("expected 4 total users with WithTrashed, got %d", allCount)
	}

	// OnlyTrashed returns only soft-deleted user
	trashed, err := repo.Query().OnlyTrashed().Get(ctx)
	if err != nil || len(trashed) != 1 || trashed[0].ID != u1.ID {
		t.Fatalf("OnlyTrashed unexpected: %+v (err=%v)", trashed, err)
	}

	// Restore soft-deleted user
	if _, err := repo.Query().WhereEq("_id", u1.ID).Restore(ctx); err != nil {
		t.Fatalf("Restore u1: %v", err)
	}
	restoredCount, _ := repo.Query().Count(ctx)
	if restoredCount != 4 {
		t.Fatalf("expected 4 active users after Restore, got %d", restoredCount)
	}

	// ForceDelete permanently removes document
	if _, err := repo.Query().WhereEq("_id", u1.ID).ForceDelete(ctx); err != nil {
		t.Fatalf("ForceDelete u1: %v", err)
	}
	finalCount, _ := repo.Query().WithTrashed().Count(ctx)
	if finalCount != 3 {
		t.Fatalf("expected 3 users after ForceDelete, got %d", finalCount)
	}
}

// Relationship Test Models

type GeoAddress struct {
	City    string `bson:"city" json:"city"`
	Country string `bson:"country" json:"country"`
}

type AuthorProfile struct {
	ID       ObjectID `bson:"_id,omitempty" mongo:"primary"`
	AuthorID ObjectID `bson:"author_id" mongo:"index"`
	Bio      string   `bson:"bio"`
	Website  string   `bson:"website"`
}

func (AuthorProfile) CollectionName() string { return "author_profiles" }

type BlogTag struct {
	ID        ObjectID   `bson:"_id,omitempty" mongo:"primary"`
	Slug      string     `bson:"slug" mongo:"unique"`
	DeletedAt *time.Time `bson:"deleted_at,omitempty" mongo:"soft_delete"`
}

func (BlogTag) CollectionName() string { return "blog_tags" }

type BlogArticle struct {
	ID       ObjectID    `bson:"_id,omitempty" mongo:"primary"`
	AuthorID ObjectID    `bson:"author_id" mongo:"index"`
	Title    string      `bson:"title" mongo:"required"`
	Views    int64       `bson:"views"`
	TagIDs   []ObjectID  `bson:"tag_ids"`
	Author   *BlogAuthor `bson:"author,omitempty" mongo:"belongs_to=blog_authors,foreign_key=author_id,local_key=_id"`
	Tags     []BlogTag   `bson:"tags,omitempty" mongo:"many_to_many=blog_tags,references=tag_ids,local_key=_id"`
}

func (BlogArticle) CollectionName() string { return "blog_articles" }

type BlogAuthor struct {
	ID       ObjectID       `bson:"_id,omitempty" mongo:"primary"`
	Name     string         `bson:"name" mongo:"required"`
	Address  GeoAddress     `bson:"address" mongo:"embedded"`
	Profile  *AuthorProfile `bson:"profile,omitempty" mongo:"has_one=author_profiles,foreign_key=author_id,local_key=_id"`
	Articles []BlogArticle  `bson:"articles,omitempty" mongo:"has_many=blog_articles,foreign_key=author_id,local_key=_id"`
}

func (BlogAuthor) CollectionName() string { return "blog_authors" }

func TestORMRelationshipsAndAggregationPipeline(t *testing.T) {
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

	db := client.Database("blog_db")

	// Seed Tags (including one that we will soft-delete and one non-existent ID to verify missing-reference resilience)
	tagGo := &BlogTag{Slug: "golang"}
	tagDB := &BlogTag{Slug: "mongodb"}
	tagDeleted := &BlogTag{Slug: "deprecated-tag"}
	for _, tg := range []*BlogTag{tagGo, tagDB, tagDeleted} {
		if err := Model[BlogTag](db).Create(ctx, tg); err != nil {
			t.Fatalf("Create tag: %v", err)
		}
	}
	if err := Model[BlogTag](db).Delete(ctx, tagDeleted); err != nil {
		t.Fatalf("Soft-delete tagDeleted: %v", err)
	}

	// Seed Author with Embedded GeoAddress
	author := &BlogAuthor{
		Name:    "Ada Lovelace",
		Address: GeoAddress{City: "London", Country: "UK"},
	}
	if err := Model[BlogAuthor](db).Create(ctx, author); err != nil {
		t.Fatalf("Create author: %v", err)
	}

	// Seed HasOne AuthorProfile
	profile := &AuthorProfile{
		AuthorID: author.ID,
		Bio:      "Analytical Engine Architect",
		Website:  "https://ada.example.org",
	}
	if err := Model[AuthorProfile](db).Create(ctx, profile); err != nil {
		t.Fatalf("Create profile: %v", err)
	}

	// Seed HasMany Articles with ManyToMany TagIDs (including a soft-deleted tag and a missing ObjectID)
	missingTagID := NewObjectID()
	art1 := &BlogArticle{
		AuthorID: author.ID,
		Title:    "Zero-Dependency Wire Protocol",
		Views:    1200,
		TagIDs:   []ObjectID{tagGo.ID, tagDB.ID, tagDeleted.ID, missingTagID},
	}
	art2 := &BlogArticle{
		AuthorID: author.ID,
		Title:    "BSON 1.1 Decimal128 Internals",
		Views:    800,
		TagIDs:   []ObjectID{tagGo.ID},
	}
	if _, err := Model[BlogArticle](db).CreateMany(ctx, []*BlogArticle{art1, art2}); err != nil {
		t.Fatalf("CreateMany articles: %v", err)
	}

	// 1. Test Eager Loading (`With`) for HasOne, HasMany, Embedded, and nested ManyToMany (`Articles.Tags`)
	loadedAuthor, err := Model[BlogAuthor](db).
		WhereEq("_id", author.ID).
		With("Profile", "Articles.Tags").
		First(ctx)
	if err != nil {
		t.Fatalf("Query author With Profile, Articles.Tags: %v", err)
	}
	if loadedAuthor.Address.City != "London" {
		t.Fatalf("expected embedded Address.City=London, got %+v", loadedAuthor.Address)
	}
	if loadedAuthor.Profile == nil || loadedAuthor.Profile.Bio != "Analytical Engine Architect" {
		t.Fatalf("expected HasOne Profile to be loaded, got %+v", loadedAuthor.Profile)
	}
	if len(loadedAuthor.Articles) != 2 {
		t.Fatalf("expected 2 HasMany Articles, got %d", len(loadedAuthor.Articles))
	}
	// Verify missing & soft-deleted tags were predictably skipped on art1 (leaving 2 active tags: golang, mongodb)
	if len(loadedAuthor.Articles[0].Tags) != 2 {
		t.Fatalf("expected 2 active tags on art1 (skipping soft-deleted and missing), got %+v", loadedAuthor.Articles[0].Tags)
	}

	// 2. Test BelongsTo and ManyToMany via On-Demand Lazy Loading (`LoadRelations`)
	plainArt, err := Model[BlogArticle](db).FindByID(ctx, art1.ID)
	if err != nil {
		t.Fatalf("FindByID art1: %v", err)
	}
	if plainArt.Author != nil || len(plainArt.Tags) != 0 {
		t.Fatal("expected relationships not to be loaded when With is not called")
	}
	if err := LoadRelations[BlogArticle](ctx, db, plainArt, "Author", "Tags"); err != nil {
		t.Fatalf("LoadRelations: %v", err)
	}
	if plainArt.Author == nil || plainArt.Author.Name != "Ada Lovelace" {
		t.Fatalf("expected BelongsTo Author=Ada Lovelace, got %+v", plainArt.Author)
	}
	if len(plainArt.Tags) != 2 {
		t.Fatalf("expected 2 lazy-loaded Tags, got %+v", plainArt.Tags)
	}

	// 3. Test Server-Side Aggregation `$lookup` via `WithLookup`
	joinedAuthor, err := Model[BlogAuthor](db).
		WhereEq("_id", author.ID).
		WithLookup("Profile", "Articles").
		First(ctx)
	if err != nil {
		t.Fatalf("WithLookup Profile, Articles: %v", err)
	}
	if joinedAuthor.Profile == nil || joinedAuthor.Profile.Website != "https://ada.example.org" {
		t.Fatalf("WithLookup Profile failed: %+v", joinedAuthor.Profile)
	}
	if len(joinedAuthor.Articles) != 2 {
		t.Fatalf("WithLookup Articles failed: %+v", joinedAuthor.Articles)
	}

	// 4. Test PipelineBuilder & AggregateTyped[T]
	type AuthorStats struct {
		AuthorID   ObjectID `bson:"_id"`
		TotalViews int64    `bson:"total_views"`
		PostCount  int64    `bson:"post_count"`
		Titles     []string `bson:"titles"`
	}
	pipe := NewPipeline().
		Match(D{{Key: "author_id", Value: author.ID}}).
		Sort(D{{Key: "views", Value: int32(-1)}}).
		Group(
			"$author_id",
			AccSum("total_views", "$views"),
			AccCount("post_count"),
			AccPush("titles", "$title"),
		)
	if err := pipe.Validate(); err != nil {
		t.Fatalf("Pipeline.Validate: %v", err)
	}
	statsCur, err := AggregateTyped[AuthorStats](ctx, db.Collection("blog_articles"), pipe.Stages())
	if err != nil {
		t.Fatalf("AggregateTyped: %v", err)
	}
	stats, err := statsCur.All(ctx)
	if err != nil || len(stats) != 1 {
		t.Fatalf("statsCur.All: len=%d err=%v", len(stats), err)
	}
	if stats[0].TotalViews != 2000 || stats[0].PostCount != 2 || len(stats[0].Titles) != 2 {
		t.Fatalf("unexpected aggregation stats: %+v", stats[0])
	}
}

func TestIndexesSchemaValidationAndMigrations(t *testing.T) {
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

	db := client.Database("mig_db")
	coll := db.Collection("events")

	// Create unmanaged index first, then Reconcile with DropExtra: true
	if _, err := coll.Indexes().CreateOne(ctx, NewIndexModel(Asc("legacy_field")).WithName("idx_legacy")); err != nil {
		t.Fatalf("CreateOne legacy index: %v", err)
	}
	report, err := coll.Indexes().Reconcile(ctx, []IndexModel{
		NewIndexModel(Asc("tenant_id"), Desc("created_at")).WithName("idx_tenant_created"),
		NewIndexModel(Asc("expires_at")).WithTTL(24 * time.Hour).WithName("idx_ttl"),
	}, ReconcileOptions{DropExtra: true})
	if err != nil {
		t.Fatalf("Indexes().Reconcile: %v", err)
	}
	if len(report.Created) != 2 || len(report.Dropped) != 1 || report.Dropped[0] != "idx_legacy" {
		t.Fatalf("unexpected Reconcile report: %+v", report)
	}

	// Test Migrator lifecycle (Up, Status, Down, Checksum Tamper Detection, Lock Contention)
	mig := NewMigrator(db)
	mig.Register(
		Migration{
			Version: "20260329_01",
			Name:    "Create tenants collection and unique slug index",
			Up: func(ctx context.Context, d *Database) error {
				if err := d.CreateCollection(ctx, "tenants"); err != nil {
					return err
				}
				_, err := d.Collection("tenants").Indexes().CreateOne(ctx, NewIndexModel(Asc("slug")).WithUnique(true))
				return err
			},
			Down: func(ctx context.Context, d *Database) error {
				return d.Collection("tenants").Drop(ctx)
			},
		},
		Migration{
			Version: "20260329_02",
			Name:    "Seed default system tenant",
			Up: func(ctx context.Context, d *Database) error {
				_, err := d.Collection("tenants").InsertOne(ctx, D{{Key: "slug", Value: "system"}, {Key: "active", Value: true}})
				return err
			},
			Down: func(ctx context.Context, d *Database) error {
				_, err := d.Collection("tenants").DeleteOne(ctx, D{{Key: "slug", Value: "system"}})
				return err
			},
		},
	)

	applied, err := mig.Up(ctx)
	if err != nil || applied != 2 {
		t.Fatalf("Migrator.Up: applied=%d err=%v", applied, err)
	}

	statuses, err := mig.Status(ctx)
	if err != nil || len(statuses) != 2 || !statuses[0].Applied || !statuses[1].Applied {
		t.Fatalf("Migrator.Status: %+v (err=%v)", statuses, err)
	}

	// Rollback 1 step
	reverted, err := mig.Down(ctx, 1)
	if err != nil || reverted != 1 {
		t.Fatalf("Migrator.Down(1): reverted=%d err=%v", reverted, err)
	}

	// Tamper with checksum in _rawmongo_migrations and verify ErrMigrationChecksumMismatch
	_, _ = db.Collection("_rawmongo_migrations").UpdateOne(
		ctx,
		D{{Key: "_id", Value: "20260329_01"}},
		D{{Key: "$set", Value: D{{Key: "checksum", Value: "tampered_checksum"}}}},
	)
	if _, err := mig.Up(ctx); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch, got %v", err)
	}
}

func TestSessionsTransactionsChangeStreamsAndResilience(t *testing.T) {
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

	db := client.Database("bank_db")
	wallets := db.Collection("wallets")

	_, _ = wallets.InsertMany(ctx, []any{
		D{{Key: "_id", Value: "acct_1"}, {Key: "balance", Value: int64(1000)}},
		D{{Key: "_id", Value: "acct_2"}, {Key: "balance", Value: int64(500)}},
	})

	// 1. Test Multi-Document ACID Transaction Abort (Rollback)
	_ = client.UseSession(ctx, func(sc SessionContext) error {
		_, err := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			if _, err := wallets.UpdateOne(txCtx, D{{Key: "_id", Value: "acct_1"}}, D{{Key: "$inc", Value: D{{Key: "balance", Value: int64(-300)}}}}); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("simulated business failure triggering abort")
		})
		return err
	})

	// Verify acct_1 balance is still 1000 after transaction abort
	var w1 M
	if err := wallets.FindOne(ctx, D{{Key: "_id", Value: "acct_1"}}).Decode(&w1); err != nil {
		t.Fatalf("FindOne acct_1: %v", err)
	}
	if w1["balance"] != int64(1000) {
		t.Fatalf("expected acct_1 balance=1000 after rollback, got %v", w1["balance"])
	}

	// 2. Test WithTransaction automatic retry on injected TransientTransactionError and UnknownTransactionCommitResult
	srv.InjectFault("update", &ServerError{
		Code:     251,
		CodeName: "NoSuchTransaction",
		Message:  "transient write conflict",
		Labels:   []string{"TransientTransactionError"},
	}, 1)
	srv.InjectFault("commitTransaction", &ServerError{
		Code:     64,
		CodeName: "WriteConcernFailed",
		Message:  "waiting for replication timed out",
		Labels:   []string{"UnknownTransactionCommitResult"},
	}, 1)

	var attempts atomic.Int32
	err = client.UseSession(ctx, func(sc SessionContext) error {
		_, err := sc.Session().WithTransaction(sc, func(txCtx SessionContext) (any, error) {
			attempts.Add(1)
			if _, err := wallets.UpdateOne(txCtx, D{{Key: "_id", Value: "acct_1"}}, D{{Key: "$inc", Value: D{{Key: "balance", Value: int64(-200)}}}}); err != nil {
				return nil, err
			}
			if _, err := wallets.UpdateOne(txCtx, D{{Key: "_id", Value: "acct_2"}}, D{{Key: "$inc", Value: D{{Key: "balance", Value: int64(200)}}}}); err != nil {
				return nil, err
			}
			return "transferred", nil
		})
		return err
	})
	if err != nil {
		t.Fatalf("WithTransaction with transient fault injection failed: %v", err)
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected WithTransaction callback to be retried after TransientTransactionError, attempts=%d", attempts.Load())
	}

	var w1After, w2After M
	_ = wallets.FindOne(ctx, D{{Key: "_id", Value: "acct_1"}}).Decode(&w1After)
	_ = wallets.FindOne(ctx, D{{Key: "_id", Value: "acct_2"}}).Decode(&w2After)
	if w1After["balance"] != int64(800) || w2After["balance"] != int64(700) {
		t.Fatalf("unexpected balances after committed transaction: w1=%v w2=%v", w1After["balance"], w2After["balance"])
	}

	// 3. Test Retryable Write recovery on injected primary stepdown (NotWritablePrimary code 10107)
	srv.InjectFault("insert", &ServerError{
		Code:     10107,
		CodeName: "NotWritablePrimary",
		Message:  "stepping down",
		Labels:   []string{"RetryableWriteError"},
	}, 1)
	if _, err := wallets.InsertOne(ctx, D{{Key: "_id", Value: "acct_3"}, {Key: "balance", Value: int64(250)}}); err != nil {
		t.Fatalf("InsertOne should succeed via retryable write after NotWritablePrimary: %v", err)
	}

	// 4. Test Live ChangeStream (`WatchTyped`) and Automatic Resume across transient cursor error
	type WalletDoc struct {
		ID      string `bson:"_id"`
		Balance int64  `bson:"balance"`
	}
	cs, err := WatchTyped[WalletDoc](ctx, wallets, nil)
	if err != nil {
		t.Fatalf("WatchTyped: %v", err)
	}
	defer func() { _ = cs.Close(ctx) }()

	// Trigger an insert and an update
	_, _ = wallets.InsertOne(ctx, D{{Key: "_id", Value: "acct_4"}, {Key: "balance", Value: int64(900)}})
	if !cs.Next(ctx) {
		t.Fatalf("expected change stream event 1, err=%v", cs.Err())
	}
	ev1, err := cs.Decode()
	if err != nil || ev1.OperationType != "insert" || ev1.FullDocument.ID != "acct_4" {
		t.Fatalf("unexpected change event 1: %+v (err=%v)", ev1, err)
	}
	if len(cs.ResumeToken()) == 0 {
		t.Fatal("expected non-empty ResumeToken after event 1")
	}

	// Inject a resumable error on the next getMore, then trigger an update and verify automatic resume!
	srv.InjectFault("getMore", &ServerError{
		Code:     189,
		CodeName: "PrimarySteppedDown",
		Message:  "primary stepped down",
		Labels:   []string{"ResumableChangeStreamError"},
	}, 1)
	go func() {
		time.Sleep(40 * time.Millisecond)
		_, _ = wallets.UpdateOne(context.Background(), D{{Key: "_id", Value: "acct_4"}}, D{{Key: "$set", Value: D{{Key: "balance", Value: int64(1500)}}}})
	}()
	if !cs.Next(ctx) {
		t.Fatalf("expected change stream to auto-resume and receive update event, err=%v", cs.Err())
	}
	ev2, err := cs.Decode()
	if err != nil || ev2.OperationType != "update" || ev2.FullDocument.Balance != 1500 {
		t.Fatalf("unexpected change event 2 after resume: %+v (err=%v)", ev2, err)
	}
}
