package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// ============================================================================
// Test Models for Eloquent v2.0 Verification
// ============================================================================

type eloquentAuthor struct {
	ID           string            `db:"id,primary"`
	Name         string            `db:"name,required,cast=trim"`
	Email        string            `db:"email,required,unique,cast=lowercase"`
	RoleCode     string            `db:"role_code,cast=uppercase"`
	PasswordHash string            `db:"password_hash,hidden"`
	APIToken     string            `db:"api_token,encrypted,hidden"`
	Preferences  map[string]string `db:"preferences,cast=json"`
	LoginCount   int               `db:"login_count,default=0"`
	Version      int               `db:"version,version"`
	TenantID     string            `db:"tenant_id,index"`
	CreatedAt    time.Time         `db:"created_at,auto_now_add"`
	UpdatedAt    time.Time         `db:"updated_at,auto_now"`
	DeletedAt    string            `db:"deleted_at,soft_delete"`

	Posts      []eloquentPost `db:"has_many=eloquent_posts,foreign_key=author_id"`
	Roles      []eloquentRole `db:"many_to_many=eloquent_author_roles,foreign_key=author_id,related_key=role_id"`
	PostsCount int            `db:"count_of=Posts" json:"posts_count"`
	RolesCount int            `db:"count_of=Roles" json:"roles_count"`
}

func (a eloquentAuthor) TableName() string { return "eloquent_authors" }

func (a eloquentAuthor) Appends() map[string]any {
	return map[string]any{
		"display_badge": a.Name + " <" + a.Email + ">",
	}
}

type eloquentRole struct {
	ID   string `db:"id,primary"`
	Name string `db:"name,required,unique"`
}

func (eloquentRole) TableName() string { return "eloquent_roles" }

type eloquentPost struct {
	ID            string            `db:"id,primary"`
	AuthorID      string            `db:"author_id,required,index"`
	Title         string            `db:"title,required"`
	Status        string            `db:"status,default=draft"`
	Views         int               `db:"views,default=0"`
	Rating        float64           `db:"rating,default=0"`
	PublishedDate string            `db:"published_date"`
	CreatedAt     time.Time         `db:"created_at,auto_now_add"`
	UpdatedAt     time.Time         `db:"updated_at,auto_now"`
	Author        *eloquentAuthor   `db:"belongs_to=eloquent_authors,foreign_key=author_id,touches=Author"`
	Comments      []eloquentComment `db:"morph_many=eloquent_comments,morph=commentable"`
	CoverImage    *eloquentImage    `db:"morph_one=eloquent_images,morph=imageable"`
	Tags          []eloquentTag     `db:"morph_to_many=eloquent_taggables,morph=taggable,related_key=tag_id"`
	CommentsCount int               `db:"count_of=Comments"`
	TagsCount     int               `db:"count_of=Tags"`
}

func (eloquentPost) TableName() string { return "eloquent_posts" }

type eloquentVideo struct {
	ID         string            `db:"id,primary"`
	Title      string            `db:"title,required"`
	Comments   []eloquentComment `db:"morph_many=eloquent_comments,morph=commentable"`
	CoverImage *eloquentImage    `db:"morph_one=eloquent_images,morph=imageable"`
	Tags       []eloquentTag     `db:"morph_to_many=eloquent_taggables,morph=taggable,related_key=tag_id"`
	TagsCount  int               `db:"count_of=Tags"`
}

func (eloquentVideo) TableName() string { return "eloquent_videos" }

type eloquentTag struct {
	ID          string          `db:"id,primary"`
	Name        string          `db:"name,required,unique"`
	Slug        string          `db:"slug,required,unique"`
	Posts       []eloquentPost  `db:"morphed_by_many=eloquent_taggables,morph=taggable,foreign_key=tag_id"`
	Videos      []eloquentVideo `db:"morphed_by_many=eloquent_taggables,morph=taggable,foreign_key=tag_id"`
	PostsCount  int             `db:"count_of=Posts"`
	VideosCount int             `db:"count_of=Videos"`
}

func (eloquentTag) TableName() string { return "eloquent_tags" }

type eloquentComment struct {
	ID              string          `db:"id,primary"`
	AuthorID        string          `db:"author_id,index"`
	CommentableType string          `db:"commentable_type,index"`
	CommentableID   string          `db:"commentable_id,index"`
	Body            string          `db:"body,required"`
	Approved        bool            `db:"approved,default=true"`
	Author          *eloquentAuthor `db:"belongs_to=eloquent_authors,foreign_key=author_id"`
	Commentable     Record          `db:"morph_to=commentable"`
}

func (eloquentComment) TableName() string { return "eloquent_comments" }

type eloquentImage struct {
	ID            string `db:"id,primary"`
	ImageableType string `db:"imageable_type,index"`
	ImageableID   string `db:"imageable_id,index"`
	URL           string `db:"url,required"`
}

func (eloquentImage) TableName() string { return "eloquent_images" }

type eloquentProject struct {
	ID               string               `db:"id,primary"`
	Name             string               `db:"name,required"`
	Deployments      []eloquentDeployment `db:"has_many_through=eloquent_deployments,through=eloquent_environments,through_fk=project_id,second_key=environment_id"`
	LatestDeployment *eloquentDeployment  `db:"has_one_through=eloquent_deployments,through=eloquent_environments,through_fk=project_id,second_key=environment_id"`
	DeploymentsCount int                  `db:"count_of=Deployments"`
}

func (eloquentProject) TableName() string { return "eloquent_projects" }

type eloquentEnvironment struct {
	ID        string `db:"id,primary"`
	ProjectID string `db:"project_id,required,index"`
	Name      string `db:"name,required"`
}

func (eloquentEnvironment) TableName() string { return "eloquent_environments" }

type eloquentDeployment struct {
	ID            string `db:"id,primary"`
	EnvironmentID string `db:"environment_id,required,index"`
	CommitHash    string `db:"commit_hash,required"`
}

func (eloquentDeployment) TableName() string { return "eloquent_deployments" }

type auditObserver struct {
	BaseObserver[eloquentAuthor]
	events       []string
	lastDirty    []string
	oldEmail     string
	newEmail     string
	rejectTitle  string
}

func (o *auditObserver) Retrieved(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "retrieved")
	return nil
}
func (o *auditObserver) Creating(_ context.Context, m *eloquentAuthor) error {
	o.events = append(o.events, "creating")
	if m.Name == o.rejectTitle && o.rejectTitle != "" {
		return errors.New("observer rejected author creation")
	}
	return nil
}
func (o *auditObserver) Created(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "created")
	return nil
}
func (o *auditObserver) Updating(_ context.Context, _ *eloquentAuthor, changes *DirtyChanges) error {
	o.events = append(o.events, "updating")
	if changes != nil {
		o.lastDirty = changes.ChangedColumns()
		o.oldEmail = strings.TrimSpace(changes.Original("email").(string))
		o.newEmail = strings.TrimSpace(changes.Current("email").(string))
	}
	return nil
}
func (o *auditObserver) Updated(_ context.Context, _ *eloquentAuthor, _ *DirtyChanges) error {
	o.events = append(o.events, "updated")
	return nil
}
func (o *auditObserver) Saving(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "saving")
	return nil
}
func (o *auditObserver) Saved(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "saved")
	return nil
}
func (o *auditObserver) Deleting(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "deleting")
	return nil
}
func (o *auditObserver) Deleted(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "deleted")
	return nil
}
func (o *auditObserver) Restoring(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "restoring")
	return nil
}
func (o *auditObserver) Restored(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "restored")
	return nil
}
func (o *auditObserver) ForceDeleting(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "force_deleting")
	return nil
}
func (o *auditObserver) ForceDeleted(_ context.Context, _ *eloquentAuthor) error {
	o.events = append(o.events, "force_deleted")
	return nil
}

// ============================================================================
// Pillar 1 & 4 Test: Observers, Dirty Tracking, Quiet Execution, Casts, Encryption, Version Lock & Serialization
// ============================================================================

func TestEloquentPillar1And4ObserversDirtyTrackingCastsEncryptionAndOptimisticLocking(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate eloquentAuthor: %v", err)
	}

	obs := &auditObserver{rejectTitle: "BlockedUser"}
	Observe[eloquentAuthor](db, obs)

	funcCalled := 0
	Observe[eloquentAuthor](db, FuncObserver[eloquentAuthor]{
		OnCreated: func(_ context.Context, _ *eloquentAuthor) error {
			funcCalled++
			return nil
		},
	})

	// 1. Observer rejection aborts Create
	blocked := eloquentAuthor{Name: "BlockedUser", Email: "blocked@example.com"}
	if err := Model[eloquentAuthor](db).Create(ctx, &blocked); err == nil {
		t.Fatalf("expected observer rejection error, got nil")
	}

	// 2. Create with attribute casts (trim, lowercase, uppercase, json, encrypted) and initial version = 1
	obs.events = nil
	author := eloquentAuthor{
		Name:         "  Ada Lovelace  ",
		Email:        "ADA@EXAMPLE.COM",
		RoleCode:     "principal_architect",
		PasswordHash: "argon2id$secret",
		APIToken:     "tok_live_super_secret_999",
		Preferences:  map[string]string{"theme": "solarized", "tz": "UTC"},
		TenantID:     "t1",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &author); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if author.Name != "Ada Lovelace" {
		t.Fatalf("expected trimmed Name 'Ada Lovelace', got %q", author.Name)
	}
	if author.Email != "ada@example.com" {
		t.Fatalf("expected lowercased Email 'ada@example.com', got %q", author.Email)
	}
	if author.RoleCode != "PRINCIPAL_ARCHITECT" {
		t.Fatalf("expected uppercased RoleCode 'PRINCIPAL_ARCHITECT', got %q", author.RoleCode)
	}
	if author.Version != 1 {
		t.Fatalf("expected initial Version 1, got %d", author.Version)
	}
	if author.APIToken != "tok_live_super_secret_999" {
		t.Fatalf("expected decrypted APIToken on struct, got %q", author.APIToken)
	}
	if funcCalled != 1 {
		t.Fatalf("expected FuncObserver OnCreated count 1, got %d", funcCalled)
	}

	// Verify encryption-at-rest in raw storage
	_ = db.WithReadTx(ctx, func(tx *Tx) error {
		raw, rerr := tx.Get("eloquent_authors", author.ID)
		if rerr != nil {
			t.Fatalf("raw tx.Get failed: %v", rerr)
		}
		cipherToken := raw.String("api_token")
		if !strings.HasPrefix(cipherToken, encryptedValuePrefix) || strings.Contains(cipherToken, "super_secret") {
			t.Fatalf("expected AES-256-GCM ciphertext in storage, got %q", cipherToken)
		}
		return nil
	})

	// 3. Save with DirtyChanges inspection and Optimistic Locking version increment
	obs.events = nil
	author.Email = "ADA.LOVELACE@ AnalyticalEngine.ORG"
	author.Preferences = map[string]string{"theme": "dark", "tz": "Europe/London"}
	if err := Model[eloquentAuthor](db).Save(ctx, &author); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if author.Version != 2 {
		t.Fatalf("expected incremented Version 2 after Save, got %d", author.Version)
	}
	if obs.oldEmail != "ada@example.com" {
		t.Fatalf("expected dirty Original('email') = 'ada@example.com', got %q", obs.oldEmail)
	}
	if len(obs.lastDirty) == 0 {
		t.Fatalf("expected dirty columns recorded during Updating observer")
	}

	// 4. Optimistic lock conflict when saving stale version
	staleCopy := author
	staleCopy.Version = 1 // stale!
	staleCopy.Name = "Stale Write"
	if err := Model[eloquentAuthor](db).Save(ctx, &staleCopy); !errors.Is(err, ErrOptimisticLock) {
		t.Fatalf("expected ErrOptimisticLock on stale version save, got %v", err)
	}

	// 5. Quiet execution suppresses observer events
	beforeQuietLen := len(obs.events)
	quietAuthor := eloquentAuthor{Name: "Quiet Writer", Email: "quiet@example.com", TenantID: "t1"}
	if err := Model[eloquentAuthor](db).CreateQuietly(ctx, &quietAuthor); err != nil {
		t.Fatalf("CreateQuietly failed: %v", err)
	}
	if _, err := Model[eloquentAuthor](db).UpdateQuietly(ctx, quietAuthor.ID, map[string]any{"name": "Still Quiet"}); err != nil {
		t.Fatalf("UpdateQuietly failed: %v", err)
	}
	if err := Model[eloquentAuthor](db).DeleteQuietly(ctx, quietAuthor.ID); err != nil {
		t.Fatalf("DeleteQuietly failed: %v", err)
	}
	if len(obs.events) != beforeQuietLen {
		t.Fatalf("expected zero observer events during Quiet operations, got %v", obs.events[beforeQuietLen:])
	}

	// 6. Delete, Restore, ForceDelete lifecycle pipeline
	obs.events = nil
	if err := Model[eloquentAuthor](db).Delete(ctx, author.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := Model[eloquentAuthor](db).Restore(ctx, author.ID); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	fetched, err := Model[eloquentAuthor](db).Find(ctx, author.ID)
	if err != nil {
		t.Fatalf("Find after Restore failed: %v", err)
	}
	if fetched.Preferences["tz"] != "Europe/London" {
		t.Fatalf("expected JSON cast preferences tz=Europe/London, got %v", fetched.Preferences)
	}

	// 7. Serialization: ToMap / ToJSON respects db:"hidden" and includes Appends()
	serializedMap := ToMap(fetched)
	if _, hasPass := serializedMap["password_hash"]; hasPass {
		t.Fatalf("expected hidden field password_hash to be omitted from ToMap")
	}
	if _, hasToken := serializedMap["api_token"]; hasToken {
		t.Fatalf("expected hidden field api_token to be omitted from ToMap")
	}
	if badge, _ := serializedMap["display_badge"].(string); !strings.Contains(badge, "Ada Lovelace") {
		t.Fatalf("expected Appends() display_badge in ToMap, got %v", serializedMap["display_badge"])
	}
	jsonBytes, err := ToJSON(fetched)
	if err != nil {
		t.Fatalf("ToJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(jsonBytes, &parsed); err != nil {
		t.Fatalf("Unmarshal ToJSON failed: %v", err)
	}
	if _, exists := parsed["password_hash"]; exists {
		t.Fatalf("expected password_hash absent from JSON output")
	}

	if err := Model[eloquentAuthor](db).ForceDelete(ctx, author.ID); err != nil {
		t.Fatalf("ForceDelete failed: %v", err)
	}
	wantStages := []string{"deleting", "deleted", "restoring", "restored", "retrieved", "deleting", "force_deleting", "deleted", "force_deleted"}
	if strings.Join(obs.events, ",") != strings.Join(wantStages, ",") {
		t.Fatalf("unexpected lifecycle stage sequence:\ngot:  %v\nwant: %v", obs.events, wantStages)
	}
}

// ============================================================================
// Pillar 2 Test: Deep Nested Eager Loading, Polymorphic, Through, WhereHas, WithCount, Pivot & Touches
// ============================================================================

func TestEloquentPillar2DeepRelationsPolymorphicThroughWhereHasWithCountAndPivot(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	for _, migrateFn := range []func() error{
		func() error { return AutoMigrate[eloquentAuthor](ctx, db) },
		func() error { return AutoMigrate[eloquentRole](ctx, db) },
		func() error { return AutoMigrate[eloquentPost](ctx, db) },
		func() error { return AutoMigrate[eloquentVideo](ctx, db) },
		func() error { return AutoMigrate[eloquentComment](ctx, db) },
		func() error { return AutoMigrate[eloquentImage](ctx, db) },
		func() error { return AutoMigrate[eloquentProject](ctx, db) },
		func() error { return AutoMigrate[eloquentEnvironment](ctx, db) },
		func() error { return AutoMigrate[eloquentDeployment](ctx, db) },
	} {
		if err := migrateFn(); err != nil {
			t.Fatalf("AutoMigrate failed: %v", err)
		}
	}

	// Create Authors
	alice := eloquentAuthor{Name: "Alice", Email: "alice@example.com", TenantID: "t1"}
	bob := eloquentAuthor{Name: "Bob", Email: "bob@example.com", TenantID: "t1"}
	_ = Model[eloquentAuthor](db).Create(ctx, &alice)
	_ = Model[eloquentAuthor](db).Create(ctx, &bob)
	initialAliceUpdatedAt := alice.UpdatedAt

	// Create Roles & test BelongsToMany Pivot Attach / Sync / Toggle / Detach
	roleAdmin := eloquentRole{Name: "Admin"}
	roleEditor := eloquentRole{Name: "Editor"}
	roleViewer := eloquentRole{Name: "Viewer"}
	_ = Model[eloquentRole](db).Create(ctx, &roleAdmin)
	_ = Model[eloquentRole](db).Create(ctx, &roleEditor)
	_ = Model[eloquentRole](db).Create(ctx, &roleViewer)

	piv := Pivot[eloquentAuthor](db, alice, "Roles")
	if err := piv.Attach(ctx, []string{roleAdmin.ID, roleEditor.ID}, map[string]any{"granted_by": "system"}); err != nil {
		t.Fatalf("Pivot.Attach failed: %v", err)
	}
	if err := piv.UpdateExistingPivot(ctx, roleAdmin.ID, map[string]any{"granted_by": "founder"}); err != nil {
		t.Fatalf("Pivot.UpdateExistingPivot failed: %v", err)
	}
	pivRows, err := piv.PivotRecords(ctx)
	if err != nil || len(pivRows) != 2 {
		t.Fatalf("expected 2 pivot rows after Attach, got %d (%v)", len(pivRows), err)
	}
	syncRes, err := piv.Sync(ctx, []string{roleEditor.ID, roleViewer.ID})
	if err != nil {
		t.Fatalf("Pivot.Sync failed: %v", err)
	}
	if len(syncRes.Attached) != 1 || syncRes.Attached[0] != roleViewer.ID || len(syncRes.Detached) != 1 || syncRes.Detached[0] != roleAdmin.ID {
		t.Fatalf("unexpected SyncResult: %+v", syncRes)
	}
	toggleRes, err := piv.Toggle(ctx, []string{roleAdmin.ID, roleViewer.ID})
	if err != nil {
		t.Fatalf("Pivot.Toggle failed: %v", err)
	}
	if len(toggleRes.Attached) != 1 || len(toggleRes.Detached) != 1 {
		t.Fatalf("unexpected ToggleResult: %+v", toggleRes)
	}

	// Create Post (which has touches=Author on its BelongsTo relation!)
	time.Sleep(5 * time.Millisecond)
	post := eloquentPost{AuthorID: alice.ID, Title: "RawGo Eloquent Deep Dive", Status: "published", Views: 250}
	if err := Model[eloquentPost](db).Create(ctx, &post); err != nil {
		t.Fatalf("Create post failed: %v", err)
	}
	refreshedAlice, _ := Model[eloquentAuthor](db).Find(ctx, alice.ID)
	if !refreshedAlice.UpdatedAt.After(initialAliceUpdatedAt) {
		t.Fatalf("expected child post creation with touches=Author to advance parent UpdatedAt (%v vs %v)", refreshedAlice.UpdatedAt, initialAliceUpdatedAt)
	}

	// Create Video & Polymorphic Comments + Images
	video := eloquentVideo{Title: "Keynote Stream"}
	_ = Model[eloquentVideo](db).Create(ctx, &video)

	c1 := eloquentComment{ID: "c-1", AuthorID: bob.ID, CommentableType: "eloquent_posts", CommentableID: post.ID, Body: "First approved comment", Approved: true}
	c2 := eloquentComment{ID: "c-2", AuthorID: alice.ID, CommentableType: "eloquent_posts", CommentableID: post.ID, Body: "Hidden unapproved comment", Approved: false}
	c3 := eloquentComment{ID: "c-3", AuthorID: alice.ID, CommentableType: "eloquent_videos", CommentableID: video.ID, Body: "Video comment", Approved: true}
	_ = Model[eloquentComment](db).Create(ctx, &c1)
	_ = Model[eloquentComment](db).Create(ctx, &c2)
	_ = Model[eloquentComment](db).Create(ctx, &c3)

	img := eloquentImage{ImageableType: "eloquent_posts", ImageableID: post.ID, URL: "https://example.com/banner.png"}
	_ = Model[eloquentImage](db).Create(ctx, &img)

	// Test 3-level nested dot-path eager loading: Author -> Posts -> Comments -> Author + Roles + CoverImage + WithCount
	loadedAlice, err := Model[eloquentAuthor](db).
		With("Roles", "Posts.Comments.Author", "Posts.CoverImage").
		WithCount("Posts", "Roles").
		Find(ctx, alice.ID)
	if err != nil {
		t.Fatalf("nested With Find failed: %v", err)
	}
	if loadedAlice.PostsCount != 1 || loadedAlice.RolesCount != 2 {
		t.Fatalf("expected PostsCount=1 and RolesCount=2, got %d and %d", loadedAlice.PostsCount, loadedAlice.RolesCount)
	}
	if len(loadedAlice.Posts) != 1 || len(loadedAlice.Posts[0].Comments) != 2 {
		t.Fatalf("expected 1 post with 2 morph_many comments, got %+v", loadedAlice.Posts)
	}
	if loadedAlice.Posts[0].CoverImage == nil || loadedAlice.Posts[0].CoverImage.URL != "https://example.com/banner.png" {
		t.Fatalf("expected morph_one CoverImage hydrated, got %+v", loadedAlice.Posts[0].CoverImage)
	}
	if loadedAlice.Posts[0].Comments[0].Author == nil || loadedAlice.Posts[0].Comments[0].Author.Name != "Bob" {
		t.Fatalf("expected 3rd-level nested Posts.Comments.Author to be Bob, got %+v", loadedAlice.Posts[0].Comments[0].Author)
	}

	// Test MorphTo eager loading on Comment
	loadedComment, err := Model[eloquentComment](db).With("Commentable").Find(ctx, c1.ID)
	if err != nil {
		t.Fatalf("Find comment with MorphTo failed: %v", err)
	}
	if loadedComment.Commentable.String("title") != "RawGo Eloquent Deep Dive" {
		t.Fatalf("expected MorphTo Commentable title 'RawGo Eloquent Deep Dive', got %v", loadedComment.Commentable)
	}

	// Test Constrained Eager Loading (only Approved comments)
	constrainedPost, err := Model[eloquentPost](db).
		WithConstrained("Comments", func(qb *QueryBuilder) {
			qb.WhereEq("approved", "true")
		}).
		WithCount("Comments").
		Find(ctx, post.ID)
	if err != nil {
		t.Fatalf("WithConstrained Find failed: %v", err)
	}
	if len(constrainedPost.Comments) != 1 || constrainedPost.Comments[0].Body != "First approved comment" {
		t.Fatalf("expected 1 approved comment from WithConstrained, got %+v", constrainedPost.Comments)
	}

	// Test WhereHas and WhereDoesntHave
	authorsWithPublishedPosts, err := Model[eloquentAuthor](db).
		WhereHas("Posts", func(qb *QueryBuilder) {
			qb.WhereEq("status", "published")
		}).
		Get(ctx)
	if err != nil || len(authorsWithPublishedPosts) != 1 || authorsWithPublishedPosts[0].ID != alice.ID {
		t.Fatalf("expected only Alice from WhereHas(Posts, published), got %+v (%v)", authorsWithPublishedPosts, err)
	}

	authorsWithoutPosts, err := Model[eloquentAuthor](db).
		WhereDoesntHave("Posts", nil).
		Get(ctx)
	if err != nil || len(authorsWithoutPosts) != 1 || authorsWithoutPosts[0].ID != bob.ID {
		t.Fatalf("expected only Bob from WhereDoesntHave(Posts), got %+v (%v)", authorsWithoutPosts, err)
	}

	// Test HasManyThrough & HasOneThrough (Project -> Environment -> Deployment)
	proj := eloquentProject{Name: "RawGo Cloud"}
	_ = Model[eloquentProject](db).Create(ctx, &proj)
	envProd := eloquentEnvironment{ProjectID: proj.ID, Name: "production"}
	envStage := eloquentEnvironment{ProjectID: proj.ID, Name: "staging"}
	_ = Model[eloquentEnvironment](db).Create(ctx, &envProd)
	_ = Model[eloquentEnvironment](db).Create(ctx, &envStage)
	dep1 := eloquentDeployment{EnvironmentID: envProd.ID, CommitHash: "sha-111"}
	dep2 := eloquentDeployment{EnvironmentID: envStage.ID, CommitHash: "sha-222"}
	_ = Model[eloquentDeployment](db).Create(ctx, &dep1)
	_ = Model[eloquentDeployment](db).Create(ctx, &dep2)

	loadedProj, err := Model[eloquentProject](db).
		With("Deployments", "LatestDeployment").
		WithCount("Deployments").
		Find(ctx, proj.ID)
	if err != nil {
		t.Fatalf("HasManyThrough Find failed: %v", err)
	}
	if loadedProj.DeploymentsCount != 2 || len(loadedProj.Deployments) != 2 || loadedProj.LatestDeployment == nil {
		t.Fatalf("expected 2 HasManyThrough deployments and non-nil HasOneThrough LatestDeployment, got %+v", loadedProj)
	}
}

// ============================================================================
// Pillar 3 Test: Full Eloquent Query Builder, Global Scopes, Aggregates & Cursor Pagination
// ============================================================================

func TestEloquentPillar3QueryBuilderGlobalScopesAggregatesUpsertsAndCursorPagination(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate eloquentPost: %v", err)
	}

	// Seed 5 posts
	posts := []eloquentPost{
		{ID: "post-1", AuthorID: "a1", Title: "Alpha", Status: "published", Views: 100, Rating: 4.5, PublishedDate: "2026-11-01T10:00:00Z"},
		{ID: "post-2", AuthorID: "a1", Title: "Beta", Status: "published", Views: 200, Rating: 4.0, PublishedDate: "2026-11-02T10:00:00Z"},
		{ID: "post-3", AuthorID: "a2", Title: "Gamma", Status: "published", Views: 300, Rating: 5.0, PublishedDate: "2026-11-03T10:00:00Z"},
		{ID: "post-4", AuthorID: "a2", Title: "Delta", Status: "draft", Views: 50, Rating: 3.5, PublishedDate: ""},
		{ID: "post-5", AuthorID: "a3", Title: "Epsilon", Status: "archived", Views: 400, Rating: 4.8, PublishedDate: "2026-11-05T10:00:00Z"},
	}
	for i := range posts {
		if err := Model[eloquentPost](db).Create(ctx, &posts[i]); err != nil {
			t.Fatalf("seed post %d: %v", i, err)
		}
	}

	// 1. RegisterGlobalScope & WithoutGlobalScopes
	RegisterGlobalScope[eloquentPost](db, "published_only", func(q *ModelQuery[eloquentPost]) *ModelQuery[eloquentPost] {
		return q.WhereEq("status", "published")
	})

	pubCount, err := Model[eloquentPost](db).Count(ctx)
	if err != nil || pubCount != 3 {
		t.Fatalf("expected global scope published_only to return 3 posts, got %d (%v)", pubCount, err)
	}
	allCount, err := Model[eloquentPost](db).WithoutGlobalScopes("published_only").Count(ctx)
	if err != nil || allCount != 5 {
		t.Fatalf("expected WithoutGlobalScopes to return 5 posts, got %d (%v)", allCount, err)
	}

	// 2. Rich clauses: OrWhere, WhereGroup, WhereBetween, WhereNull, WhereNotNull, WhereNotIn, WhereDate, When, Unless
	grouped, err := Model[eloquentPost](db).
		WithoutGlobalScopes().
		WhereGroup(func(q *ModelQuery[eloquentPost]) {
			q.WhereBetween("views", 150, 350)
		}).
		OrWhere("status", "=", "draft").
		OrderBy("id", false).
		PluckStrings(ctx, "title")
	if err != nil || strings.Join(grouped, ",") != "Beta,Gamma,Delta" {
		t.Fatalf("expected [Beta,Gamma,Delta] from WhereGroup+OrWhere, got %v (%v)", grouped, err)
	}

	dateFiltered, err := Model[eloquentPost](db).
		WhereDate("published_date", "2026-11-02").
		When(true, func(q *ModelQuery[eloquentPost]) *ModelQuery[eloquentPost] {
			return q.WhereNotNull("published_date")
		}).
		Unless(false, func(q *ModelQuery[eloquentPost]) *ModelQuery[eloquentPost] {
			return q.WhereNotIn("title", "Excluded")
		}).
		FirstOrFail(ctx)
	if err != nil || dateFiltered.Title != "Beta" {
		t.Fatalf("expected Beta from WhereDate+When+Unless, got %+v (%v)", dateFiltered, err)
	}

	// 3. Aggregates: Sum, Avg, Min, Max
	totalViews, _ := Model[eloquentPost](db).Sum(ctx, "views")
	avgRating, _ := Model[eloquentPost](db).Avg(ctx, "rating")
	minViews, _ := Model[eloquentPost](db).Min(ctx, "views")
	maxViews, _ := Model[eloquentPost](db).Max(ctx, "views")
	if totalViews != 600 || avgRating != 4.5 || minViews != 100 || maxViews != 300 {
		t.Fatalf("unexpected aggregates on published posts: sum=%v avg=%v min=%v max=%v", totalViews, avgRating, minViews, maxViews)
	}

	// 4. FirstOrCreate, UpdateOrCreate, Increment, Decrement
	createdPost, wasCreated, err := Model[eloquentPost](db).WithoutGlobalScopes().FirstOrCreate(
		ctx,
		map[string]any{"title": "Zeta"},
		map[string]any{"author_id": "a1", "status": "published", "views": 10},
	)
	if err != nil || !wasCreated || createdPost.Views != 10 {
		t.Fatalf("FirstOrCreate failed: created=%v post=%+v err=%v", wasCreated, createdPost, err)
	}
	incPost, err := Model[eloquentPost](db).Increment(ctx, createdPost.ID, "views", 15)
	if err != nil || incPost.Views != 25 {
		t.Fatalf("Increment failed: views=%d err=%v", incPost.Views, err)
	}
	decPost, err := Model[eloquentPost](db).Decrement(ctx, createdPost.ID, "views", 5)
	if err != nil || decPost.Views != 20 {
		t.Fatalf("Decrement failed: views=%d err=%v", decPost.Views, err)
	}
	uocPost, wasCreated2, err := Model[eloquentPost](db).WithoutGlobalScopes().UpdateOrCreate(
		ctx,
		map[string]any{"title": "Zeta"},
		map[string]any{"views": 99},
	)
	if err != nil || wasCreated2 || uocPost.Views != 99 {
		t.Fatalf("UpdateOrCreate failed: created=%v views=%d err=%v", wasCreated2, uocPost.Views, err)
	}

	// 5. Chunk & CursorPaginate
	var chunkPages int
	var chunkTotal int
	if err := Model[eloquentPost](db).WithoutGlobalScopes().OrderBy("id", false).Chunk(ctx, 2, func(batch []eloquentPost, page int) error {
		chunkPages = page
		chunkTotal += len(batch)
		return nil
	}); err != nil {
		t.Fatalf("Chunk failed: %v", err)
	}
	if chunkPages != 3 || chunkTotal != 6 {
		t.Fatalf("expected 3 chunk pages and 6 total items, got pages=%d total=%d", chunkPages, chunkTotal)
	}

	cp1, err := Model[eloquentPost](db).WithoutGlobalScopes().Where("id", "LIKE", "post-%").OrderBy("id", false).CursorPaginate(ctx, "", 2)
	if err != nil || len(cp1.Items) != 2 || !cp1.HasMore || cp1.NextCursor == "" {
		t.Fatalf("CursorPaginate page 1 failed: %+v (%v)", cp1, err)
	}
	cp2, err := Model[eloquentPost](db).WithoutGlobalScopes().Where("id", "LIKE", "post-%").OrderBy("id", false).CursorPaginate(ctx, cp1.NextCursor, 2)
	if err != nil || len(cp2.Items) != 2 || cp2.Items[0].ID != "post-3" {
		t.Fatalf("CursorPaginate page 2 failed: %+v (%v)", cp2, err)
	}
}

func TestEloquentModelEventHubPatternFilteringRedactionAndAfterCommitSafety(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	var received []ModelEvent
	unsub := db.ModelEvents().Subscribe("eloquent.eloquent_authors.*", func(_ context.Context, ev ModelEvent) {
		received = append(received, ev)
	})
	defer unsub()

	// 1. Rolled-back transaction must NOT emit any committed post-mutation events (created/saved/updated/deleted)
	err = db.WithTx(ctx, func(tx *Tx) error {
		ghost := eloquentAuthor{
			ID:           "ghost-1",
			Name:         "Ghost Author",
			Email:        "ghost@example.com",
			PasswordHash: "secret_hash",
			APIToken:     "secret_token",
		}
		if err := ModelTx[eloquentAuthor](tx).Create(ctx, &ghost); err != nil {
			return err
		}
		return errors.New("abort transaction before commit")
	})
	if err == nil {
		t.Fatalf("expected transaction rollback error")
	}
	if len(received) != 0 {
		t.Fatalf("expected 0 committed ModelEvents after transaction rollback, got %d: %+v", len(received), received)
	}

	// 2. Committed transaction emits post-mutation events strictly after commit with hidden fields redacted
	err = db.WithTx(ctx, func(tx *Tx) error {
		realAuthor := eloquentAuthor{
			ID:           "real-1",
			Name:         "Grace Hopper",
			Email:        "grace@example.com",
			PasswordHash: "argon2id$do_not_leak",
			APIToken:     "tok_live_do_not_leak",
		}
		if err := ModelTx[eloquentAuthor](tx).Create(ctx, &realAuthor); err != nil {
			return err
		}
		// Inside the uncommitted transaction, received must still be 0!
		if len(received) != 0 {
			t.Fatalf("expected 0 events before WithTx returns/commits, got %d", len(received))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithTx failed: %v", err)
	}
	if len(received) != 2 || received[0].Stage != "created" || received[1].Stage != "saved" {
		t.Fatalf("expected [created, saved] after transaction commit, got %+v", received)
	}
	createdEv := received[0]
	if createdEv.ModelID != "real-1" || !createdEv.Committed {
		t.Fatalf("unexpected created ModelEvent: %+v", createdEv)
	}
	if _, hasPW := createdEv.Model["password_hash"]; hasPW {
		t.Fatalf("expected password_hash (db:hidden) to be redacted from ModelEvent.Model")
	}
	if _, hasTok := createdEv.Model["api_token"]; hasTok {
		t.Fatalf("expected api_token (db:hidden) to be redacted from ModelEvent.Model")
	}
	if createdEv.Model["display_badge"] != "Grace Hopper <grace@example.com>" {
		t.Fatalf("expected Appends display_badge in ModelEvent.Model, got %v", createdEv.Model["display_badge"])
	}

	// 3. Update redacts hidden columns from DirtyColumns and Diff
	received = nil
	if _, err := Model[eloquentAuthor](db).Update(ctx, "real-1", map[string]any{
		"name":          "Admiral Grace Hopper",
		"password_hash": "rotated_secret_hash",
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if len(received) == 0 || received[0].Stage != "updated" {
		t.Fatalf("expected updated event, got %+v", received)
	}
	updEv := received[0]
	for _, col := range updEv.DirtyColumns {
		if col == "password_hash" {
			t.Fatalf("expected password_hash (db:hidden) redacted from DirtyColumns, got %v", updEv.DirtyColumns)
		}
	}
	if _, hasName := updEv.Diff["name"]; !hasName {
		t.Fatalf("expected 'name' in ModelEvent.Diff, got %+v", updEv.Diff)
	}
	if _, leakedPW := updEv.Diff["password_hash"]; leakedPW {
		t.Fatalf("expected password_hash redacted from ModelEvent.Diff")
	}
}

func TestEloquentLiveQueryWatchAndHubIncrementalDiffsAndRelations(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate author: %v", err)
	}
	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate post: %v", err)
	}

	seed := eloquentAuthor{
		ID:           "arch-1",
		Name:         "Barbara Liskov",
		Email:        "liskov@mit.edu",
		RoleCode:     "architect",
		PasswordHash: "secret_hash_1",
		APIToken:     "tok_secret_1",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &seed); err != nil {
		t.Fatalf("seed Create: %v", err)
	}

	var watchEvents []LiveQueryEvent[eloquentAuthor]
	unsubWatch, err := Model[eloquentAuthor](db).
		Where("role_code", "=", "ARCHITECT").
		With("Posts").
		WithCount("Posts").
		OrderBy("name", false).
		Watch(ctx, func(ev LiveQueryEvent[eloquentAuthor]) {
			watchEvents = append(watchEvents, ev)
		})
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	defer unsubWatch()

	if len(watchEvents) != 1 || watchEvents[0].Kind != "snapshot" || len(watchEvents[0].Items) != 1 {
		t.Fatalf("expected initial snapshot with 1 item, got %+v", watchEvents)
	}

	var hubDeltas []LiveQueryDelta
	snap, unsubHub, err := db.LiveQueries().Subscribe(ctx, LiveQuerySpec{
		SubscriptionID: "sub-arch",
		Table:          "eloquent_authors",
		Filters: []LiveQueryFilter{
			{Column: "role_code", Operator: "=", Value: "ARCHITECT"},
		},
		With:      []string{"Posts"},
		WithCount: []string{"Posts"},
		OrderBy:   "name",
	}, func(_ context.Context, delta LiveQueryDelta) {
		hubDeltas = append(hubDeltas, delta)
	})
	if err != nil {
		t.Fatalf("LiveQueries().Subscribe failed: %v", err)
	}
	defer unsubHub()
	if snap.Kind != "snapshot" || snap.Revision != 1 || snap.Total != 1 {
		t.Fatalf("unexpected initial hub snapshot: %+v", snap)
	}
	if _, leaked := snap.Items[0]["password_hash"]; leaked {
		t.Fatalf("expected password_hash redacted in LiveQuery snapshot")
	}

	// 1. Non-matching create (role_code = VIEWER) and rolled-back tx must NOT emit any delta
	nonMatch := eloquentAuthor{
		ID:       "viewer-1",
		Name:     "Viewer User",
		Email:    "viewer@example.com",
		RoleCode: "viewer",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &nonMatch); err != nil {
		t.Fatalf("Create viewer: %v", err)
	}
	if len(hubDeltas) != 0 || len(watchEvents) != 1 {
		t.Fatalf("expected 0 deltas for non-matching row, got hub=%d watch=%d", len(hubDeltas), len(watchEvents))
	}

	// 2. Matching create emits Added delta (Revision 2)
	arch2 := eloquentAuthor{
		ID:           "arch-2",
		Name:         "Alan Kay",
		Email:        "alan@parc.xerox.com",
		RoleCode:     "architect",
		PasswordHash: "secret_hash_2",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &arch2); err != nil {
		t.Fatalf("Create arch-2: %v", err)
	}
	if len(hubDeltas) != 1 || hubDeltas[0].Revision != 2 || len(hubDeltas[0].Added) != 1 || hubDeltas[0].Added[0]["id"] != "arch-2" {
		t.Fatalf("expected Revision 2 Added=[arch-2], got %+v", hubDeltas)
	}
	// Because OrderBy("name", false) is active, "Alan Kay" ("arch-2") is now first in Items!
	if hubDeltas[0].Items[0]["id"] != "arch-2" || hubDeltas[0].Items[1]["id"] != "arch-1" {
		t.Fatalf("expected sorted Items [arch-2, arch-1], got %+v", hubDeltas[0].Items)
	}

	// 3. Mutating a related table (eloquent_posts) watched via With("Posts") / WithCount("Posts") emits Updated delta (Revision 3)!
	post := eloquentPost{
		ID:       "post-arch-2",
		AuthorID: "arch-2",
		Title:    "Smalltalk-80 Messaging",
		Status:   "published",
	}
	if err := Model[eloquentPost](db).Create(ctx, &post); err != nil {
		t.Fatalf("Create post: %v", err)
	}
	if len(hubDeltas) != 2 || hubDeltas[1].Revision != 3 || len(hubDeltas[1].Updated) != 1 {
		t.Fatalf("expected Revision 3 Updated delta when related post was created, got %+v", hubDeltas)
	}
	updItem := hubDeltas[1].Updated[0]
	if updItem["id"] != "arch-2" || updItem["posts_count"] != 1 {
		t.Fatalf("expected arch-2 posts_count=1 in Updated delta, got %+v", updItem)
	}
	relPosts, ok := updItem["posts"].([]map[string]any)
	if !ok || len(relPosts) != 1 || relPosts[0]["title"] != "Smalltalk-80 Messaging" {
		t.Fatalf("expected hydrated posts slice in Updated delta, got %+v", updItem["posts"])
	}

	// 4. Updating arch-1's role_code to "EMERITUS" removes it from the filtered query -> emits RemovedIDs=["arch-1"] (Revision 4)
	if _, err := Model[eloquentAuthor](db).Update(ctx, "arch-1", map[string]any{"role_code": "EMERITUS"}); err != nil {
		t.Fatalf("Update arch-1: %v", err)
	}
	if len(hubDeltas) != 3 || hubDeltas[2].Revision != 4 || len(hubDeltas[2].RemovedIDs) != 1 || hubDeltas[2].RemovedIDs[0] != "arch-1" || hubDeltas[2].Total != 1 {
		t.Fatalf("expected Revision 4 RemovedIDs=[arch-1] Total=1, got %+v", hubDeltas[2])
	}
}

func TestEloquentCursorPaginationChunkByIdStreamingUpsertAndPluck(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate author: %v", err)
	}
	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate post: %v", err)
	}
	RegisterModel[eloquentAuthor](db)
	RegisterModel[eloquentPost](db)

	author := eloquentAuthor{
		ID:       "auth-batch-1",
		Name:     "Barbara Liskov",
		Email:    "liskov@mit.edu",
		RoleCode: "architect",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &author); err != nil {
		t.Fatalf("Create author: %v", err)
	}

	// 1. CreateMany & Batch Upsert + InsertOrIgnore
	seedPosts := []eloquentPost{
		{ID: "post-01", AuthorID: author.ID, Title: "CLU Clusters", Status: "queued", Views: 100},
		{ID: "post-02", AuthorID: author.ID, Title: "Thor Object DB", Status: "queued", Views: 100},
		{ID: "post-03", AuthorID: author.ID, Title: "Argus Guardians", Status: "queued", Views: 250},
	}
	createdBatch, err := Model[eloquentPost](db).CreateMany(ctx, seedPosts)
	if err != nil {
		t.Fatalf("CreateMany failed: %v", err)
	}
	if len(createdBatch) != 3 || createdBatch[0].CreatedAt.IsZero() {
		t.Fatalf("unexpected CreateMany result: %+v", createdBatch)
	}

	// Upsert: update post-01 (views changed), leave post-02 unchanged, update post-03 (title changed, status ignored via updateColumns), insert post-04 & post-05
	upsertInput := []eloquentPost{
		{ID: "post-01", AuthorID: author.ID, Title: "CLU Abstract Types", Status: "ignored_status", Views: 150},
		{ID: "post-02", AuthorID: author.ID, Title: "Thor Object DB", Status: "queued", Views: 100},
		{ID: "post-03", AuthorID: author.ID, Title: "Argus Distributed", Status: "ignored_status", Views: 250},
		{ID: "post-04", AuthorID: author.ID, Title: "Viewstamped Replication", Status: "queued", Views: 150},
		{ID: "post-05", AuthorID: author.ID, Title: "Practical BFT", Status: "queued", Views: 400},
	}
	upRes, err := Model[eloquentPost](db).Upsert(ctx, upsertInput, []string{"id"}, "title", "views")
	if err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}
	if upRes.Inserted != 2 || upRes.Updated != 2 || upRes.Unchanged != 1 || len(upRes.Items) != 5 {
		t.Fatalf("expected Inserted=2 Updated=2 Unchanged=1 len=5, got %+v", upRes)
	}
	// Verify post-01's status remained "queued" because "status" was not in updateColumns
	p1, err := Model[eloquentPost](db).Find(ctx, "post-01")
	if err != nil {
		t.Fatalf("Find post-01: %v", err)
	}
	if p1.Title != "CLU Abstract Types" || p1.Views != 150 || p1.Status != "queued" {
		t.Fatalf("expected post-01 Title='CLU Abstract Types' Views=150 Status='queued', got %+v", p1)
	}

	// InsertOrIgnore: post-01 and post-05 already exist, post-06 is new
	insertedCount, err := Model[eloquentPost](db).InsertOrIgnore(ctx, []eloquentPost{
		{ID: "post-01", AuthorID: author.ID, Title: "Duplicate 1", Status: "queued", Views: 10},
		{ID: "post-05", AuthorID: author.ID, Title: "Duplicate 5", Status: "queued", Views: 10},
		{ID: "post-06", AuthorID: author.ID, Title: "Behavioral Subtyping", Status: "queued", Views: 150},
	}, "id")
	if err != nil {
		t.Fatalf("InsertOrIgnore failed: %v", err)
	}
	if insertedCount != 1 {
		t.Fatalf("expected InsertOrIgnore insertedCount=1, got %d", insertedCount)
	}

	// 2. Bidirectional Tuple Keyset Cursor Pagination with duplicate sort column values (Views = 150 on post-01, post-04, post-06)
	// Descending by Views, tie-broken by ID descending:
	// Expected order:
	// 1. post-05 (Views=400)
	// 2. post-03 (Views=250)
	// 3. post-06 (Views=150, id=post-06)
	// 4. post-04 (Views=150, id=post-04)
	// 5. post-01 (Views=150, id=post-01)
	// 6. post-02 (Views=100, id=post-02)
	qDesc := Model[eloquentPost](db).OrderBy("views", true)
	page1, err := qDesc.CursorPaginate(ctx, "", 2)
	if err != nil {
		t.Fatalf("CursorPaginate page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.Items[0].ID != "post-05" || page1.Items[1].ID != "post-03" || !page1.HasMore || page1.HasPrev {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	page2, err := qDesc.CursorPaginate(ctx, page1.NextCursor, 2)
	if err != nil {
		t.Fatalf("CursorPaginate page2: %v", err)
	}
	if len(page2.Items) != 2 || page2.Items[0].ID != "post-06" || page2.Items[1].ID != "post-04" || !page2.HasMore || !page2.HasPrev {
		t.Fatalf("unexpected page2 (tie-breaker on duplicate Views=150 failed): %+v", page2)
	}

	page3, err := qDesc.CursorPaginate(ctx, page2.NextCursor, 2)
	if err != nil {
		t.Fatalf("CursorPaginate page3: %v", err)
	}
	if len(page3.Items) != 2 || page3.Items[0].ID != "post-01" || page3.Items[1].ID != "post-02" || page3.HasMore || !page3.HasPrev {
		t.Fatalf("unexpected page3: %+v", page3)
	}

	// Navigate backward from page3 -> page2 using page3.PrevCursor
	backToPage2, err := qDesc.CursorPaginate(ctx, page3.PrevCursor, 2)
	if err != nil {
		t.Fatalf("CursorPaginate backward to page2: %v", err)
	}
	if len(backToPage2.Items) != 2 || backToPage2.Items[0].ID != "post-06" || backToPage2.Items[1].ID != "post-04" || !backToPage2.HasPrev || !backToPage2.HasMore {
		t.Fatalf("unexpected backToPage2: %+v", backToPage2)
	}

	// Navigate backward from page2 -> page1 using CursorPaginateBefore
	backToPage1, err := qDesc.CursorPaginateBefore(ctx, backToPage2.PrevCursor, 2)
	if err != nil {
		t.Fatalf("CursorPaginateBefore to page1: %v", err)
	}
	if len(backToPage1.Items) != 2 || backToPage1.Items[0].ID != "post-05" || backToPage1.Items[1].ID != "post-03" || backToPage1.HasPrev || !backToPage1.HasMore {
		t.Fatalf("unexpected backToPage1: %+v", backToPage1)
	}

	// 3. Rich Pluck, PluckInts, PluckMap, Value, generic Pluck[T,V] & PluckKeyed[T,K,V], and virtual Appends() Pluck
	titles, err := Model[eloquentPost](db).OrderBy("id", false).PluckStrings(ctx, "title")
	if err != nil || len(titles) != 6 || titles[0] != "CLU Abstract Types" {
		t.Fatalf("PluckStrings failed: %v (%v)", titles, err)
	}
	viewsSlice, err := Pluck[eloquentPost, int](ctx, Model[eloquentPost](db).OrderBy("id", false), "views")
	if err != nil || len(viewsSlice) != 6 || viewsSlice[0] != 150 || viewsSlice[4] != 400 {
		t.Fatalf("generic Pluck[eloquentPost, int] failed: %v (%v)", viewsSlice, err)
	}
	viewsByID, err := PluckKeyed[eloquentPost, string, int](ctx, Model[eloquentPost](db), "id", "views")
	if err != nil || viewsByID["post-05"] != 400 || viewsByID["post-02"] != 100 {
		t.Fatalf("PluckKeyed failed: %v (%v)", viewsByID, err)
	}
	badges, err := Model[eloquentAuthor](db).PluckStrings(ctx, "display_badge")
	if err != nil || len(badges) != 1 || badges[0] != "Barbara Liskov <liskov@mit.edu>" {
		t.Fatalf("PluckStrings on virtual Appends() attribute 'display_badge' failed: %v (%v)", badges, err)
	}
	topTitle, err := Model[eloquentPost](db).OrderBy("views", true).ValueString(ctx, "title")
	if err != nil || topTitle != "Practical BFT" {
		t.Fatalf("ValueString failed: got %q (%v)", topTitle, err)
	}

	// 4. Streaming Iterators: Cursor(ctx), Lazy(ctx, 2), LazyById(ctx, 2), and ErrStopChunk
	var cursorIDs []string
	for item, cErr := range Model[eloquentPost](db).OrderBy("id", false).Cursor(ctx) {
		if cErr != nil {
			t.Fatalf("Cursor error: %v", cErr)
		}
		cursorIDs = append(cursorIDs, item.ID)
		if len(cursorIDs) == 3 {
			break // test early termination
		}
	}
	if len(cursorIDs) != 3 || cursorIDs[0] != "post-01" || cursorIDs[2] != "post-03" {
		t.Fatalf("unexpected Cursor early-break IDs: %v", cursorIDs)
	}

	var lazyIDs []string
	for item, lErr := range Model[eloquentPost](db).OrderBy("id", false).Lazy(ctx, 2) {
		if lErr != nil {
			t.Fatalf("Lazy error: %v", lErr)
		}
		lazyIDs = append(lazyIDs, item.ID)
	}
	if len(lazyIDs) != 6 {
		t.Fatalf("expected 6 items from Lazy(ctx, 2), got %v", lazyIDs)
	}

	// 5. Mutation-Safe ChunkById: mutate the filtered column ("status": "queued" -> "processed") inside the callback!
	// With 6 "queued" rows and chunk size 2, offset-based Chunk would skip half the rows after mutating status,
	// whereas ChunkById visits all 6 rows across 3 pages!
	var processedIDs []string
	var pagesVisited int
	err = Model[eloquentPost](db).WhereEq("status", "queued").ChunkById(ctx, 2, func(batch []eloquentPost, page int) error {
		pagesVisited++
		for _, p := range batch {
			processedIDs = append(processedIDs, p.ID)
			if _, uErr := Model[eloquentPost](db).Update(ctx, p.ID, map[string]any{"status": "processed"}); uErr != nil {
				return uErr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChunkById failed: %v", err)
	}
	if len(processedIDs) != 6 || pagesVisited != 3 {
		t.Fatalf("expected ChunkById to process all 6 mutated rows across 3 pages without skipping, got %d rows (%v) across %d pages", len(processedIDs), processedIDs, pagesVisited)
	}

	// Verify ErrStopChunk stops ChunkByIdDesc cleanly after 1 batch
	var descBatchIDs []string
	err = Model[eloquentPost](db).ChunkByIdDesc(ctx, 2, func(batch []eloquentPost, _ int) error {
		for _, p := range batch {
			descBatchIDs = append(descBatchIDs, p.ID)
		}
		return ErrStopChunk
	})
	if err != nil {
		t.Fatalf("ChunkByIdDesc with ErrStopChunk returned error: %v", err)
	}
	if len(descBatchIDs) != 2 || descBatchIDs[0] != "post-06" || descBatchIDs[1] != "post-05" {
		t.Fatalf("expected [post-06, post-05] from ChunkByIdDesc first batch, got %v", descBatchIDs)
	}

	// 6. Verify LiveQueryHub Spec helpers: CursorPaginateSpec, PluckSpec, StreamSpec
	specPage1, err := db.LiveQueries().CursorPaginateSpec(ctx, CursorPaginateSpec{
		Query: LiveQuerySpec{
			Table:     "eloquent_posts",
			OrderBy:   "views",
			OrderDesc: true,
		},
		PerPage: 2,
	})
	if err != nil || len(specPage1.Items) != 2 || specPage1.Items[0]["id"] != "post-05" || !specPage1.HasMore {
		t.Fatalf("CursorPaginateSpec failed: %+v (%v)", specPage1, err)
	}
	pluckedSpec, err := db.LiveQueries().PluckSpec(ctx, PluckSpec{
		Query:     LiveQuerySpec{Table: "eloquent_posts"},
		KeyColumn: "id",
		Column:    "views",
	})
	if err != nil {
		t.Fatalf("PluckSpec failed: %v", err)
	}
	if pm, ok := pluckedSpec.(map[string]any); !ok || len(pm) != 6 {
		t.Fatalf("unexpected PluckSpec result: %#v", pluckedSpec)
	}
	var streamedPages int
	var streamedTotal int
	summary, err := db.LiveQueries().StreamSpec(ctx, StreamSpec{
		StreamID:  "test-stream-1",
		Query:     LiveQuerySpec{Table: "eloquent_posts"},
		ChunkSize: 2,
		ByID:      true,
	}, func(frame StreamChunkFrame) error {
		streamedPages++
		streamedTotal += frame.Count
		return nil
	})
	if err != nil || summary.TotalItems != 6 || summary.TotalChunks != 3 || streamedPages != 3 || streamedTotal != 6 {
		t.Fatalf("StreamSpec failed: summary=%+v pages=%d total=%d err=%v", summary, streamedPages, streamedTotal, err)
	}
}

func TestEloquentPolymorphicManyToManyMorphToManyAndMorphedByMany(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate author failed: %v", err)
	}
	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate post failed: %v", err)
	}
	if err := AutoMigrate[eloquentVideo](ctx, db); err != nil {
		t.Fatalf("AutoMigrate video failed: %v", err)
	}
	if err := AutoMigrate[eloquentTag](ctx, db); err != nil {
		t.Fatalf("AutoMigrate tag failed: %v", err)
	}

	author := &eloquentAuthor{
		ID:    "auth-poly-1",
		Name:  "Grace Hopper",
		Email: "grace@rawgo.dev",
	}
	if err := Model[eloquentAuthor](db).Create(ctx, author); err != nil {
		t.Fatalf("create author failed: %v", err)
	}

	// Deliberately use the same ID ("entity-1") for both a Post and a Video to prove polymorphic isolation
	// via taggable_type + taggable_id in the shared eloquent_taggables table!
	post1 := &eloquentPost{
		ID:       "entity-1",
		AuthorID: author.ID,
		Title:    "Compiler Design in Go",
		Status:   "published",
	}
	if err := Model[eloquentPost](db).Create(ctx, post1); err != nil {
		t.Fatalf("create post1 failed: %v", err)
	}
	post2 := &eloquentPost{
		ID:       "post-poly-2",
		AuthorID: author.ID,
		Title:    "Zero-Dependency Architecture",
		Status:   "published",
	}
	if err := Model[eloquentPost](db).Create(ctx, post2); err != nil {
		t.Fatalf("create post2 failed: %v", err)
	}

	video1 := &eloquentVideo{
		ID:    "entity-1",
		Title: "Live Keynote: Multiprotocol Servers",
	}
	if err := Model[eloquentVideo](db).Create(ctx, video1); err != nil {
		t.Fatalf("create video1 failed: %v", err)
	}

	tagGo := &eloquentTag{ID: "tag-go", Name: "GoLang", Slug: "golang"}
	tagSys := &eloquentTag{ID: "tag-sys", Name: "Systems", Slug: "systems"}
	tagAI := &eloquentTag{ID: "tag-ai", Name: "Hybrid RAG", Slug: "hybrid-rag"}
	if err := Model[eloquentTag](db).Create(ctx, tagGo); err != nil {
		t.Fatalf("create tagGo failed: %v", err)
	}
	if err := Model[eloquentTag](db).Create(ctx, tagSys); err != nil {
		t.Fatalf("create tagSys failed: %v", err)
	}
	if err := Model[eloquentTag](db).Create(ctx, tagAI); err != nil {
		t.Fatalf("create tagAI failed: %v", err)
	}

	// 1. Subscribe a LiveQuery watcher on eloquentPost with With("Tags") and WithCount("Tags")
	watchCh := make(chan LiveQueryEvent[eloquentPost], 8)
	cancelWatch, err := Model[eloquentPost](db).
		WhereEq("id", post1.ID).
		With("Tags").
		WithCount("Tags").
		Watch(ctx, func(ev LiveQueryEvent[eloquentPost]) {
			watchCh <- ev
		})
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	defer cancelWatch()

	// Drain initial snapshot
	select {
	case snap := <-watchCh:
		if snap.Kind != "snapshot" || len(snap.Items) != 1 || snap.Items[0].TagsCount != 0 {
			t.Fatalf("unexpected initial snapshot: %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial live query snapshot")
	}

	// 2. Attach tags to post1 ("entity-1") and video1 ("entity-1") via MorphToMany
	if err := MorphToMany[eloquentPost](db, post1, "Tags").Attach(ctx, []string{tagGo.ID, tagSys.ID}, map[string]any{
		"added_by": "editor",
	}); err != nil {
		t.Fatalf("MorphToMany Attach on post1 failed: %v", err)
	}

	// Verify LiveQuery watcher immediately receives a delta with Tags preloaded and TagsCount == 2!
	select {
	case delta := <-watchCh:
		if delta.Kind != "delta" || len(delta.Items) != 1 || delta.Items[0].TagsCount != 2 || len(delta.Items[0].Tags) != 2 {
			t.Fatalf("expected live query delta with 2 tags on post1, got %+v", delta)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live query delta after MorphToMany Attach")
	}

	if err := MorphToMany[eloquentVideo](db, video1, "Tags").Attach(ctx, []string{tagGo.ID, tagAI.ID}, map[string]any{
		"added_by": "producer",
	}); err != nil {
		t.Fatalf("MorphToMany Attach on video1 failed: %v", err)
	}

	// 3. Verify PivotRecords & UpdateExistingPivot isolate by taggable_type even though post1.ID == video1.ID == "entity-1"
	if err := MorphToMany[eloquentPost](db, post1, "Tags").UpdateExistingPivot(ctx, tagGo.ID, map[string]any{
		"added_by": "chief-editor",
	}); err != nil {
		t.Fatalf("UpdateExistingPivot failed: %v", err)
	}

	postPivots, err := MorphToMany[eloquentPost](db, post1, "Tags").PivotRecords(ctx)
	if err != nil || len(postPivots) != 2 {
		t.Fatalf("expected 2 post pivot records, got %d (%v)", len(postPivots), err)
	}
	videoPivots, err := MorphToMany[eloquentVideo](db, video1, "Tags").PivotRecords(ctx)
	if err != nil || len(videoPivots) != 2 {
		t.Fatalf("expected 2 video pivot records, got %d (%v)", len(videoPivots), err)
	}
	for _, r := range videoPivots {
		if r.String("tag_id") == tagGo.ID && r.String("added_by") != "producer" {
			t.Fatalf("expected video pivot added_by to remain 'producer', got %v", r["added_by"])
		}
	}

	// 4. Inverse MorphedByMany: attach post2 to tagAI from the Tag side!
	if err := MorphedByMany[eloquentTag](db, tagAI, "Posts").Attach(ctx, []string{post2.ID}, map[string]any{
		"added_by": "rag-indexer",
	}); err != nil {
		t.Fatalf("MorphedByMany Attach failed: %v", err)
	}

	// 5. Eager load MorphedByMany on Tag (With("Posts", "Videos") + WithCount("Posts", "Videos"))
	tags, err := Model[eloquentTag](db).
		With("Posts", "Videos").
		WithCount("Posts", "Videos").
		OrderBy("id", false).
		Get(ctx)
	if err != nil {
		t.Fatalf("Get tags with Posts and Videos failed: %v", err)
	}
	if len(tags) != 3 {
		t.Fatalf("expected 3 tags, got %d", len(tags))
	}
	// tag-ai: 1 post (post2), 1 video (video1)
	// tag-go: 1 post (post1), 1 video (video1)
	// tag-sys: 1 post (post1), 0 videos
	for _, tg := range tags {
		switch tg.ID {
		case "tag-ai":
			if tg.PostsCount != 1 || tg.VideosCount != 1 || len(tg.Posts) != 1 || tg.Posts[0].ID != post2.ID || len(tg.Videos) != 1 || tg.Videos[0].ID != video1.ID {
				t.Fatalf("unexpected tag-ai relations: %+v", tg)
			}
		case "tag-go":
			if tg.PostsCount != 1 || tg.VideosCount != 1 || len(tg.Posts) != 1 || tg.Posts[0].ID != post1.ID || len(tg.Videos) != 1 || tg.Videos[0].ID != video1.ID {
				t.Fatalf("unexpected tag-go relations: %+v", tg)
			}
		case "tag-sys":
			if tg.PostsCount != 1 || tg.VideosCount != 0 || len(tg.Posts) != 1 || tg.Posts[0].ID != post1.ID || len(tg.Videos) != 0 {
				t.Fatalf("unexpected tag-sys relations: %+v", tg)
			}
		}
	}

	// 6. Deep nested polymorphic eager loading: Post -> Tags -> Videos
	loadedPost1, err := Model[eloquentPost](db).
		With("Tags.Videos").
		WithCount("Tags").
		Find(ctx, post1.ID)
	if err != nil {
		t.Fatalf("Find post1 with Tags.Videos failed: %v", err)
	}
	if loadedPost1.TagsCount != 2 || len(loadedPost1.Tags) != 2 {
		t.Fatalf("expected 2 tags on loadedPost1, got count=%d len=%d", loadedPost1.TagsCount, len(loadedPost1.Tags))
	}
	foundVideoViaTag := false
	for _, tg := range loadedPost1.Tags {
		if tg.ID == tagGo.ID && len(tg.Videos) == 1 && tg.Videos[0].ID == video1.ID {
			foundVideoViaTag = true
		}
	}
	if !foundVideoViaTag {
		t.Fatalf("expected nested Tags.Videos preload to populate video1 under tag-go, got %+v", loadedPost1.Tags)
	}

	// 7. WhereHas & WhereDoesntHave across MorphToMany and MorphedByMany
	aiPosts, err := Model[eloquentPost](db).
		WhereHas("Tags", func(qb *QueryBuilder) {
			qb.WhereEq("slug", "hybrid-rag")
		}).
		Get(ctx)
	if err != nil || len(aiPosts) != 1 || aiPosts[0].ID != post2.ID {
		t.Fatalf("expected WhereHas(Tags, slug=hybrid-rag) to return [post2], got %+v (err=%v)", aiPosts, err)
	}

	tagsWithVideos, err := Model[eloquentTag](db).
		WhereHas("Videos", nil).
		OrderBy("id", false).
		Get(ctx)
	if err != nil || len(tagsWithVideos) != 2 || tagsWithVideos[0].ID != "tag-ai" || tagsWithVideos[1].ID != "tag-go" {
		t.Fatalf("expected WhereHas(Videos) to return [tag-ai, tag-go], got %+v (err=%v)", tagsWithVideos, err)
	}

	tagsWithoutVideos, err := Model[eloquentTag](db).
		WhereDoesntHave("Videos", nil).
		Get(ctx)
	if err != nil || len(tagsWithoutVideos) != 1 || tagsWithoutVideos[0].ID != "tag-sys" {
		t.Fatalf("expected WhereDoesntHave(Videos) to return [tag-sys], got %+v (err=%v)", tagsWithoutVideos, err)
	}

	// 8. Toggle & Sync on MorphToMany without disturbing video1's rows in eloquent_taggables
	toggleRes, err := MorphToMany[eloquentPost](db, post1, "Tags").Toggle(ctx, []string{tagSys.ID, tagAI.ID})
	if err != nil {
		t.Fatalf("Toggle failed: %v", err)
	}
	if len(toggleRes.Detached) != 1 || toggleRes.Detached[0] != tagSys.ID || len(toggleRes.Attached) != 1 || toggleRes.Attached[0] != tagAI.ID {
		t.Fatalf("unexpected Toggle result: %+v", toggleRes)
	}

	syncRes, err := MorphToMany[eloquentPost](db, post1, "Tags").Sync(ctx, []string{tagGo.ID})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if len(syncRes.Detached) != 1 || syncRes.Detached[0] != tagAI.ID {
		t.Fatalf("unexpected Sync result: %+v", syncRes)
	}

	// Verify video1 still has both tagGo and tagAI intact!
	reloadedVideo1, err := Model[eloquentVideo](db).With("Tags").WithCount("Tags").Find(ctx, video1.ID)
	if err != nil || reloadedVideo1.TagsCount != 2 || len(reloadedVideo1.Tags) != 2 {
		t.Fatalf("expected video1 to still have 2 tags after post1 Sync, got %+v (err=%v)", reloadedVideo1, err)
	}
}

func TestStoreWALReplicationSnapshotCatchUpAndLiveQueryCascade(t *testing.T) {
	ctx := context.Background()
	primaryDB, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open primaryDB: %v", err)
	}
	defer primaryDB.Close()
	primaryDB.SetNodeID("node-primary")
	primaryDB.SetReplicationTerm(1)

	replicaDB, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open replicaDB: %v", err)
	}
	defer replicaDB.Close()
	replicaDB.SetNodeID("node-replica-1")

	if err := AutoMigrate[eloquentAuthor](ctx, primaryDB); err != nil {
		t.Fatalf("AutoMigrate primary: %v", err)
	}
	if err := AutoMigrate[eloquentAuthor](ctx, replicaDB); err != nil {
		t.Fatalf("AutoMigrate replica: %v", err)
	}

	// Subscribe to ModelEvents and LiveQueries on replicaDB
	var replicaEvents []ModelEvent
	var evMu sync.Mutex
	unsubEv := replicaDB.ModelEvents().Subscribe("eloquent.eloquent_authors.*", func(_ context.Context, ev ModelEvent) {
		evMu.Lock()
		replicaEvents = append(replicaEvents, ev)
		evMu.Unlock()
	})
	defer unsubEv()

	var liveDeltas []LiveQueryEvent[eloquentAuthor]
	unsubWatch, err := Model[eloquentAuthor](replicaDB).
		Where("role_code", "=", "ARCHITECT").
		OrderBy("id", false).
		Watch(ctx, func(ev LiveQueryEvent[eloquentAuthor]) {
			evMu.Lock()
			liveDeltas = append(liveDeltas, ev)
			evMu.Unlock()
		})
	if err != nil {
		t.Fatalf("Watch on replicaDB: %v", err)
	}
	defer unsubWatch()

	// Wire real-time WAL frame replication from primaryDB -> replicaDB
	_, unsubWAL := primaryDB.WALReplication().Subscribe(func(wCtx context.Context, frame WALReplicationFrame) {
		applied, applyErr := replicaDB.ApplyWALFrame(wCtx, frame)
		if applyErr != nil {
			t.Errorf("replicaDB.ApplyWALFrame error: %v", applyErr)
		}
		if !applied {
			t.Errorf("expected frame TxID=%d to be applied on replicaDB", frame.TxID)
		}
	})
	defer unsubWAL()

	// 1. Create on primaryDB -> automatically replicated to replicaDB!
	alice := eloquentAuthor{
		ID:           "auth-rep-1",
		Name:         "Alice Cluster",
		Email:        "alice@cluster.rawgo.local",
		RoleCode:     "architect",
		PasswordHash: "argon2id$supersecret",
		APIToken:     "sk_live_hidden_secret",
	}
	if err := Model[eloquentAuthor](primaryDB).Create(ctx, &alice); err != nil {
		t.Fatalf("Create alice on primaryDB: %v", err)
	}

	// Verify replicaDB has Alice and hidden fields were redacted on replicaDB's ModelEvents
	repAlice, err := Model[eloquentAuthor](replicaDB).Find(ctx, "auth-rep-1")
	if err != nil || repAlice.Name != "Alice Cluster" || repAlice.PasswordHash != "argon2id$supersecret" {
		t.Fatalf("expected Alice replicated in replicaDB with full DB columns, got %+v (err=%v)", repAlice, err)
	}

	// 2. Update Alice on primaryDB
	if _, err := Model[eloquentAuthor](primaryDB).Update(ctx, "auth-rep-1", map[string]any{
		"name": "Alice Principal Architect",
	}); err != nil {
		t.Fatalf("Update alice on primaryDB: %v", err)
	}
	repAliceUpdated, err := Model[eloquentAuthor](replicaDB).Find(ctx, "auth-rep-1")
	if err != nil || repAliceUpdated.Name != "Alice Principal Architect" {
		t.Fatalf("expected updated Alice in replicaDB, got %+v (err=%v)", repAliceUpdated, err)
	}

	// 3. Verify idempotency (re-applying an already applied frame is a no-op) and checksum tamper rejection
	frames, ok := primaryDB.WALReplication().FramesSince(1)
	if !ok || len(frames) == 0 {
		t.Fatalf("expected contiguous WAL frames since TxID=1, got ok=%v len=%d", ok, len(frames))
	}
	reApplied, err := replicaDB.ApplyWALFrame(ctx, frames[len(frames)-1])
	if err != nil || reApplied {
		t.Fatalf("expected duplicate WAL frame to be idempotently skipped (applied=false, err=nil), got applied=%v err=%v", reApplied, err)
	}

	tampered := frames[len(frames)-1]
	tampered.TxID = 999
	if _, err := replicaDB.ApplyWALFrame(ctx, tampered); !errors.Is(err, ErrReplicationChecksumMismatch) {
		t.Fatalf("expected ErrReplicationChecksumMismatch on tampered WAL frame, got %v", err)
	}

	// 4. Verify replicaDB ModelEvents and LiveQuery Watch fired with db:"hidden" stripped
	evMu.Lock()
	evCount := len(replicaEvents)
	deltaCount := len(liveDeltas)
	var firstEv ModelEvent
	if evCount > 0 {
		firstEv = replicaEvents[0]
	}
	evMu.Unlock()

	if evCount < 2 {
		t.Fatalf("expected at least 2 replicated ModelEvents on replicaDB (created + updated), got %d", evCount)
	}
	if !firstEv.Replicated || firstEv.OriginNodeID != "node-primary" {
		t.Fatalf("expected Replicated=true and OriginNodeID=node-primary, got %+v", firstEv)
	}
	if _, leaked := firstEv.Model["password_hash"]; leaked {
		t.Fatalf("SECURITY VIOLATION: password_hash leaked in replicated ModelEvent: %+v", firstEv.Model)
	}
	if deltaCount < 3 { // initial snapshot + added + updated
		t.Fatalf("expected at least 3 LiveQuery Watch events on replicaDB, got %d", deltaCount)
	}

	// 5. Bootstrap a brand-new late-joining node2DB via ExportReplicationSnapshot + ApplyReplicationSnapshot
	node2DB, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open node2DB: %v", err)
	}
	defer node2DB.Close()
	node2DB.SetNodeID("node-replica-2")

	snap, err := primaryDB.ExportReplicationSnapshot()
	if err != nil {
		t.Fatalf("ExportReplicationSnapshot: %v", err)
	}
	if applied, err := node2DB.ApplyReplicationSnapshot(ctx, snap); err != nil || !applied {
		t.Fatalf("ApplyReplicationSnapshot on node2DB: applied=%v err=%v", applied, err)
	}
	node2Alice, err := Model[eloquentAuthor](node2DB).Find(ctx, "auth-rep-1")
	if err != nil || node2Alice.Name != "Alice Principal Architect" {
		t.Fatalf("expected node2DB to have Alice after snapshot sync, got %+v (err=%v)", node2Alice, err)
	}
}

func TestStoreConsensusFencingTokensReadOnlyReplicaAndQuorumCommit(t *testing.T) {
	ctx := context.Background()

	leaderDB, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open leaderDB: %v", err)
	}
	defer leaderDB.Close()
	leaderDB.SetNodeID("node-leader-1")
	leaderDB.SetReplicationTerm(2)
	leaderDB.SetFencingToken(200)

	replicaDB, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open replicaDB: %v", err)
	}
	defer replicaDB.Close()
	replicaDB.SetNodeID("node-replica-1")
	replicaDB.SetReplicationTerm(2)
	replicaDB.SetFencingToken(200)
	replicaDB.SetRejectStaleFencing(true)

	if err := AutoMigrate[eloquentAuthor](ctx, leaderDB); err != nil {
		t.Fatalf("AutoMigrate leaderDB: %v", err)
	}
	if err := AutoMigrate[eloquentAuthor](ctx, replicaDB); err != nil {
		t.Fatalf("AutoMigrate replicaDB: %v", err)
	}

	// 1. Fence replicaDB as read-only replica: local writes must fail with ErrReadOnlyReplica
	replicaDB.SetReadOnlyReplica(true)
	if !replicaDB.IsReadOnlyReplica() {
		t.Fatalf("expected replicaDB.IsReadOnlyReplica() == true")
	}
	blockedAuthor := eloquentAuthor{
		ID:       "auth-blocked",
		Name:     "Should Fail on Replica",
		Email:    "blocked@rawgo.dev",
		RoleCode: "staff",
	}
	if err := Model[eloquentAuthor](replicaDB).Create(ctx, &blockedAuthor); !errors.Is(err, ErrReadOnlyReplica) {
		t.Fatalf("expected ErrReadOnlyReplica on fenced read-only replica, got %v", err)
	}

	// 2. Configure synchronous WriteConcernMajority on leaderDB:
	// First verify that when quorum succeeds, the frame is replicated to replicaDB (even while replicaDB is read-only for local writes).
	leaderDB.SetWriteConcern(WriteConcernMajority)
	var quorumCalls int
	var simulateQuorumFailure bool
	leaderDB.SetQuorumCommitter(func(qCtx context.Context, frame WALReplicationFrame, concern WriteConcern) error {
		quorumCalls++
		if concern != WriteConcernMajority {
			return errors.New("expected WriteConcernMajority")
		}
		if simulateQuorumFailure {
			return ErrWriteQuorumFailed
		}
		applied, applyErr := replicaDB.ApplyWALFrame(qCtx, frame)
		if applyErr != nil {
			return applyErr
		}
		if !applied {
			return ErrWriteQuorumFailed
		}
		return nil
	})

	committedAuthor := eloquentAuthor{
		ID:       "auth-quorum-1",
		Name:     "Quorum Verified Leader Write",
		Email:    "quorum1@rawgo.dev",
		RoleCode: "principal",
	}
	if err := Model[eloquentAuthor](leaderDB).Create(ctx, &committedAuthor); err != nil {
		t.Fatalf("Create committedAuthor with WriteConcernMajority failed: %v", err)
	}
	if quorumCalls != 1 {
		t.Fatalf("expected 1 quorumCommitter invocation, got %d", quorumCalls)
	}
	repFound, err := Model[eloquentAuthor](replicaDB).Find(ctx, "auth-quorum-1")
	if err != nil || repFound.Name != "Quorum Verified Leader Write" {
		t.Fatalf("expected replicaDB to have synchronously replicated auth-quorum-1, got %+v (err=%v)", repFound, err)
	}

	// 3. Simulate quorum failure (minority partition): transaction must abort & roll back cleanly on leaderDB!
	simulateQuorumFailure = true
	txBeforeFail := leaderDB.LastTxID()
	uncommittedAuthor := eloquentAuthor{
		ID:       "auth-quorum-fail",
		Name:     "Minority Partition Write",
		Email:    "partition@rawgo.dev",
		RoleCode: "staff",
	}
	if err := Model[eloquentAuthor](leaderDB).Create(ctx, &uncommittedAuthor); !errors.Is(err, ErrWriteQuorumFailed) {
		t.Fatalf("expected ErrWriteQuorumFailed on minority partition write, got %v", err)
	}
	if leaderDB.LastTxID() != txBeforeFail {
		t.Fatalf("expected leaderDB LastTxID unchanged (%d) after failed quorum, got %d", txBeforeFail, leaderDB.LastTxID())
	}
	if _, err := Model[eloquentAuthor](leaderDB).Find(ctx, "auth-quorum-fail"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected auth-quorum-fail rolled back on leaderDB, got err=%v", err)
	}

	// 4. Advance replicaDB to Term=3, FencingToken=300 and verify stale Term=2 / FencingToken=200 frames & snapshots from deposed leader are rejected!
	replicaDB.SetReplicationTerm(3)
	if nextTok := replicaDB.AdvanceFencingToken(300); nextTok != 300 {
		t.Fatalf("expected AdvanceFencingToken(300) == 300, got %d", nextTok)
	}

	staleSnap, err := leaderDB.ExportReplicationSnapshot()
	if err != nil {
		t.Fatalf("ExportReplicationSnapshot from deposed leader: %v", err)
	}
	if _, err := replicaDB.ApplyReplicationSnapshot(ctx, staleSnap); !errors.Is(err, ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken when applying stale snapshot (term=%d token=%d), got %v", staleSnap.Term, staleSnap.FencingToken, err)
	}

	frames, _ := leaderDB.WALReplication().FramesSince(0)
	if len(frames) == 0 {
		t.Fatalf("expected leaderDB frames > 0")
	}
	staleFrame := frames[len(frames)-1]
	staleFrame.TxID = 999
	staleFrame.Checksum, _ = ComputeWALReplicationChecksum(staleFrame.TxID, staleFrame.Tables)
	if _, err := replicaDB.ApplyWALFrame(ctx, staleFrame); !errors.Is(err, ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken when applying stale WAL frame (term=%d token=%d), got %v", staleFrame.Term, staleFrame.FencingToken, err)
	}
}

func TestEloquentTimeTravelAsOfTxAsOfTimeDiffInspectionAuditReplayAndPITR(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open db: %v", err)
	}
	defer func() {
		if db != nil {
			_ = db.Close()
		}
	}()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate author: %v", err)
	}
	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate post: %v", err)
	}

	// Step 1 (Tx 1): Create author and initial post
	author := eloquentAuthor{
		ID:           "auth-tt-1",
		Name:         "Ada V1",
		Email:        "ada@rawgo.dev",
		RoleCode:     "admin",
		PasswordHash: "secret-v1",
		APIToken:     "tok-v1",
		LoginCount:   1,
	}
	if err := Model[eloquentAuthor](db).Create(ctx, &author); err != nil {
		t.Fatalf("Create author v1: %v", err)
	}
	post1 := eloquentPost{
		ID:       "post-tt-1",
		AuthorID: author.ID,
		Title:    "Chronicle V1",
		Status:   "draft",
		Views:    10,
	}
	if err := Model[eloquentPost](db).WithoutEvents().Create(ctx, &post1); err != nil {
		t.Fatalf("Create post1: %v", err)
	}
	tx1 := db.LastTxID()
	time.Sleep(15 * time.Millisecond)
	ts1 := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)

	// Step 2 (Tx 2): Update author and create second post
	if _, err := Model[eloquentAuthor](db).Update(ctx, author.ID, map[string]any{
		"name":          "Ada V2",
		"login_count":   5,
		"password_hash": "secret-v2",
	}); err != nil {
		t.Fatalf("Update author v2: %v", err)
	}
	txAuthorV2 := db.LastTxID()
	post2 := eloquentPost{
		ID:       "post-tt-2",
		AuthorID: author.ID,
		Title:    "Chronicle V2",
		Status:   "published",
		Views:    50,
	}
	if err := Model[eloquentPost](db).WithoutEvents().Create(ctx, &post2); err != nil {
		t.Fatalf("Create post2: %v", err)
	}
	tx2 := db.LastTxID()
	time.Sleep(15 * time.Millisecond)
	ts2 := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)

	// Step 3 (Tx 3 & Tx 4): Mutate post1, add post3, and soft-delete author
	if _, err := Model[eloquentPost](db).WithoutEvents().Update(ctx, post1.ID, map[string]any{
		"status": "published",
		"views":  100,
	}); err != nil {
		t.Fatalf("Update post1: %v", err)
	}
	post3 := eloquentPost{
		ID:       "post-tt-3",
		AuthorID: author.ID,
		Title:    "Chronicle V3",
		Status:   "published",
		Views:    200,
	}
	if err := Model[eloquentPost](db).WithoutEvents().Create(ctx, &post3); err != nil {
		t.Fatalf("Create post3: %v", err)
	}
	tx3 := db.LastTxID()

	if err := Model[eloquentAuthor](db).Delete(ctx, author.ID); err != nil {
		t.Fatalf("Soft-delete author: %v", err)
	}
	tx4 := db.LastTxID()

	// Verify current head state: author is soft-deleted, 3 posts exist
	if _, err := Model[eloquentAuthor](db).Find(ctx, author.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected author soft-deleted at head tx4, got err=%v", err)
	}
	headPosts, err := Model[eloquentPost](db).OrderBy("id", false).Get(ctx)
	if err != nil || len(headPosts) != 3 {
		t.Fatalf("expected 3 posts at head tx4, got %d (err=%v)", len(headPosts), err)
	}

	// 1. Time-Travel Query via AsOfTx(tx1) with With("Posts") and WithCount("Posts")
	atTx1, err := Model[eloquentAuthor](db).
		AsOfTx(tx1).
		With("Posts").
		WithCount("Posts").
		Find(ctx, author.ID)
	if err != nil {
		t.Fatalf("AsOfTx(tx1).Find failed: %v", err)
	}
	if atTx1.Name != "Ada V1" || atTx1.LoginCount != 1 || atTx1.PostsCount != 1 || len(atTx1.Posts) != 1 {
		t.Fatalf("AsOfTx(tx1) mismatch: name=%q login=%d postsCount=%d posts=%+v", atTx1.Name, atTx1.LoginCount, atTx1.PostsCount, atTx1.Posts)
	}
	if atTx1.Posts[0].Title != "Chronicle V1" || atTx1.Posts[0].Status != "draft" {
		t.Fatalf("AsOfTx(tx1) eager-loaded post mismatch: %+v", atTx1.Posts[0])
	}

	// 2. Time-Travel Query via AsOfTime(ts1) and AsOfTime(ts2)
	atTs1, err := Model[eloquentAuthor](db).
		AsOfTime(ts1).
		With("Posts").
		WithCount("Posts").
		Find(ctx, author.ID)
	if err != nil {
		t.Fatalf("AsOfTime(ts1).Find failed: %v", err)
	}
	if atTs1.Name != "Ada V1" || len(atTs1.Posts) != 1 {
		t.Fatalf("AsOfTime(ts1) mismatch: %+v", atTs1)
	}

	atTs2, err := Model[eloquentAuthor](db).
		AsOfTime(ts2).
		With("Posts").
		WithCount("Posts").
		Find(ctx, author.ID)
	if err != nil {
		t.Fatalf("AsOfTime(ts2).Find failed: %v", err)
	}
	if atTs2.Name != "Ada V2" || atTs2.LoginCount != 5 || atTs2.PostsCount != 2 || len(atTs2.Posts) != 2 {
		t.Fatalf("AsOfTime(ts2) mismatch: name=%q login=%d postsCount=%d posts=%+v", atTs2.Name, atTs2.LoginCount, atTs2.PostsCount, atTs2.Posts)
	}

	// Verify PluckStrings, WhereHas, CursorPaginate, and Cursor on AsOfTx(tx2)
	titlesAtTx2, err := Model[eloquentPost](db).AsOfTx(tx2).OrderBy("id", false).PluckStrings(ctx, "title")
	if err != nil || len(titlesAtTx2) != 2 || titlesAtTx2[0] != "Chronicle V1" || titlesAtTx2[1] != "Chronicle V2" {
		t.Fatalf("AsOfTx(tx2).PluckStrings mismatch: %v (err=%v)", titlesAtTx2, err)
	}
	authorsWithPubAtTx1, err := Model[eloquentAuthor](db).AsOfTx(tx1).WhereHas("Posts", func(qb *QueryBuilder) {
		qb.WhereEq("status", "published")
	}).Count(ctx)
	if err != nil || authorsWithPubAtTx1 != 0 {
		t.Fatalf("expected 0 authors with published posts at tx1, got %d (err=%v)", authorsWithPubAtTx1, err)
	}
	authorsWithPubAtTx2, err := Model[eloquentAuthor](db).AsOfTx(tx2).WhereHas("Posts", func(qb *QueryBuilder) {
		qb.WhereEq("status", "published")
	}).Count(ctx)
	if err != nil || authorsWithPubAtTx2 != 1 {
		t.Fatalf("expected 1 author with published posts at tx2, got %d (err=%v)", authorsWithPubAtTx2, err)
	}

	// 3. Verify write operations on time-travel queries are rejected with ErrTimeTravelReadOnly
	ttQuery := Model[eloquentAuthor](db).AsOfTx(tx2)
	dummy := author
	if err := ttQuery.Create(ctx, &dummy); !errors.Is(err, ErrTimeTravelReadOnly) {
		t.Fatalf("expected ErrTimeTravelReadOnly on Create, got %v", err)
	}
	if err := ttQuery.Save(ctx, &dummy); !errors.Is(err, ErrTimeTravelReadOnly) {
		t.Fatalf("expected ErrTimeTravelReadOnly on Save, got %v", err)
	}
	if _, err := ttQuery.Update(ctx, author.ID, map[string]any{"name": "Mutated"}); !errors.Is(err, ErrTimeTravelReadOnly) {
		t.Fatalf("expected ErrTimeTravelReadOnly on Update, got %v", err)
	}
	if err := ttQuery.Delete(ctx, author.ID); !errors.Is(err, ErrTimeTravelReadOnly) {
		t.Fatalf("expected ErrTimeTravelReadOnly on Delete, got %v", err)
	}
	if _, err := ttQuery.Upsert(ctx, []eloquentAuthor{dummy}, []string{"id"}); !errors.Is(err, ErrTimeTravelReadOnly) {
		t.Fatalf("expected ErrTimeTravelReadOnly on Upsert, got %v", err)
	}

	// 4. Verify Model[T](db).History(ctx, id)
	versions, err := Model[eloquentAuthor](db).History(ctx, author.ID)
	if err != nil {
		t.Fatalf("Model.History failed: %v", err)
	}
	if len(versions) < 3 {
		t.Fatalf("expected at least 3 versions in author history (create, update, soft-delete), got %d", len(versions))
	}
	if versions[0].ChangeType != "created" || versions[0].Model == nil || versions[0].Model.Name != "Ada V1" {
		t.Fatalf("unexpected first version in history: %+v", versions[0])
	}
	foundV2 := false
	for _, v := range versions {
		if v.TxID == txAuthorV2 {
			foundV2 = true
			if v.Model == nil || v.Model.Name != "Ada V2" || v.Model.LoginCount != 5 {
				t.Fatalf("unexpected v2 model in history: %+v", v.Model)
			}
			// Verify hidden password_hash column is redacted in ColumnDiffs
			if cd, ok := v.ColumnDiffs["password_hash"]; !ok || cd.Old != "[REDACTED]" || cd.New != "[REDACTED]" {
				t.Fatalf("expected password_hash redacted in ColumnDiffs, got %+v", v.ColumnDiffs)
			}
		}
	}
	if !foundV2 {
		t.Fatalf("expected version for txAuthorV2 (%d) in history", txAuthorV2)
	}

	// 5. Verify InspectTxDiff, DiffBetweenTx, and ReplayAuditLog
	txDiff, err := db.InspectTxDiff(txAuthorV2)
	if err != nil {
		t.Fatalf("InspectTxDiff(%d) failed: %v", txAuthorV2, err)
	}
	if len(txDiff.Diffs) != 1 || txDiff.Diffs[0].Table != "eloquent_authors" || txDiff.Diffs[0].RecordID != author.ID {
		t.Fatalf("unexpected InspectTxDiff diffs: %+v", txDiff.Diffs)
	}

	betweenDiffs, err := db.DiffBetweenTx(tx1, tx3)
	if err != nil {
		t.Fatalf("DiffBetweenTx(%d, %d) failed: %v", tx1, tx3, err)
	}
	if len(betweenDiffs) != 4 {
		// Between tx1 and tx3: author updated, post1 updated, post2 created, post3 created
		t.Fatalf("expected 4 record diffs between tx1 and tx3, got %d: %+v", len(betweenDiffs), betweenDiffs)
	}

	var replayedTxIDs []uint64
	replayedCount, err := db.ReplayAuditLog(ctx, tx1, tx4, func(entry TxAuditEntry) error {
		replayedTxIDs = append(replayedTxIDs, entry.TxID)
		return nil
	})
	if err != nil || replayedCount == 0 || len(replayedTxIDs) != replayedCount {
		t.Fatalf("ReplayAuditLog failed: count=%d ids=%v err=%v", replayedCount, replayedTxIDs, err)
	}

	// 6. Point-in-Time Recovery (RecoverToTx) + Watch / LiveQueryHub reactive notification
	watchEvents := make(chan LiveQueryEvent[eloquentAuthor], 8)
	unsubWatch, err := Model[eloquentAuthor](db).OrderBy("id", false).Watch(ctx, func(ev LiveQueryEvent[eloquentAuthor]) {
		watchEvents <- ev
	})
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	defer unsubWatch()
	// Drain initial snapshot (at tx4 author is soft-deleted, so 0 items)
	select {
	case initEv := <-watchEvents:
		if initEv.Kind != "snapshot" || len(initEv.Items) != 0 {
			t.Fatalf("expected empty initial snapshot at tx4 before PITR, got %+v", initEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for initial live query snapshot")
	}

	pitrTxID, err := db.RecoverToTx(ctx, tx2)
	if err != nil {
		t.Fatalf("RecoverToTx(%d) failed: %v", tx2, err)
	}
	if pitrTxID <= tx4 {
		t.Fatalf("expected pitrTxID > tx4 (%d), got %d", tx4, pitrTxID)
	}

	// Watch subscriber should immediately receive the restored author!
	select {
	case diffEv := <-watchEvents:
		if diffEv.Kind != "delta" || len(diffEv.Added) != 1 || diffEv.Added[0].Name != "Ada V2" {
			t.Fatalf("expected Watch delta with restored Ada V2 after PITR, got %+v", diffEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Watch delta after PITR")
	}

	// Verify current head state after PITR matches tx2
	restoredAuthor, err := Model[eloquentAuthor](db).With("Posts").WithCount("Posts").Find(ctx, author.ID)
	if err != nil {
		t.Fatalf("Find author after PITR failed: %v", err)
	}
	if restoredAuthor.Name != "Ada V2" || restoredAuthor.LoginCount != 5 || len(restoredAuthor.Posts) != 2 {
		t.Fatalf("unexpected author state after PITR to tx2: %+v", restoredAuthor)
	}
	if _, err := Model[eloquentPost](db).Find(ctx, "post-tt-3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected post-tt-3 removed after PITR to tx2, got err=%v", err)
	}

	// 7. Close and reopen DB from disk to verify MVCC history and PITR persistence across restarts
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}
	db = nil

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Open reopened db: %v", err)
	}
	defer reopened.Close()
	reopened.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	reopenedHead, err := Model[eloquentAuthor](reopened).With("Posts").Find(ctx, author.ID)
	if err != nil || reopenedHead.Name != "Ada V2" || len(reopenedHead.Posts) != 2 {
		t.Fatalf("reopened head mismatch after restart: %+v (err=%v)", reopenedHead, err)
	}
	reopenedAtTx1, err := Model[eloquentAuthor](reopened).AsOfTx(tx1).With("Posts").Find(ctx, author.ID)
	if err != nil || reopenedAtTx1.Name != "Ada V1" || len(reopenedAtTx1.Posts) != 1 {
		t.Fatalf("reopened AsOfTx(tx1) mismatch after restart: %+v (err=%v)", reopenedAtTx1, err)
	}
}

type vaultPatient struct {
	ID            string            `db:"id,primary"`
	Name          string            `db:"name,required"`
	Email         string            `db:"encrypted,blind_index=email_bidx,unique"`
	SSN           string            `db:"ssn,encrypted=chacha20-poly1305,blind_index=ssn_bidx"`
	SSNBlindIndex string            `db:"ssn_bidx,hidden"`
	RecoveryNote  string            `db:"recovery_note,encrypted=xchacha20-poly1305"`
	SecretMeta    map[string]string `db:"secret_meta,cast=encrypted_json,cipher=chacha20-poly1305"`
	CreatedAt     time.Time         `db:"created_at,auto_now_add"`
	UpdatedAt     time.Time         `db:"updated_at,auto_now"`
}

func (vaultPatient) TableName() string { return "vault_patients" }

func TestEloquentEncryptedAtRestAES256GCMChaCha20Poly1305BlindIndexingAndKeyRotation(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	keyK1 := []byte("k1-master-key-32-bytes-012345678")
	keyK2 := []byte("k2-rotated-key-32-bytes-87654321")
	if err := db.AddEncryptionKey("k1", keyK1, CipherAES256GCM); err != nil {
		t.Fatalf("AddEncryptionKey k1: %v", err)
	}

	if err := AutoMigrate[vaultPatient](ctx, db); err != nil {
		t.Fatalf("AutoMigrate[vaultPatient]: %v", err)
	}

	// 1. Verify schema automatically includes implicit email_bidx (Unique + Index) and explicit ssn_bidx (Index)
	schema, err := BuildTableSchema[vaultPatient]()
	if err != nil {
		t.Fatalf("BuildTableSchema: %v", err)
	}
	colMap := make(map[string]ColumnDef)
	for _, c := range schema.Columns {
		colMap[c.Name] = c
	}
	if !colMap["email_bidx"].Index || !colMap["email_bidx"].Unique {
		t.Fatalf("expected implicit email_bidx column to have Index=true and Unique=true, got %+v", colMap["email_bidx"])
	}
	if colMap["email"].Unique {
		t.Fatalf("expected randomized ciphertext column email to have Unique=false (uniqueness enforced on email_bidx)")
	}
	if !colMap["ssn_bidx"].Index {
		t.Fatalf("expected ssn_bidx column to have Index=true, got %+v", colMap["ssn_bidx"])
	}

	// 2. Create Alice & Bob and verify raw storage has AEAD envelopes + HMAC blind indexes
	alice := vaultPatient{
		Name:         "Alice Hopper",
		Email:        "Alice@Hospital.org",
		SSN:          "123-45-6789",
		RecoveryNote: "hardware-key-slot-7",
		SecretMeta:   map[string]string{"blood_type": "O-", "clearance": "level-5"},
	}
	if err := Model[vaultPatient](db).Create(ctx, &alice); err != nil {
		t.Fatalf("Create alice: %v", err)
	}
	if alice.Email != "Alice@Hospital.org" || alice.SSN != "123-45-6789" || alice.SecretMeta["blood_type"] != "O-" {
		t.Fatalf("hydrated alice mismatch: %+v", alice)
	}
	if !strings.HasPrefix(alice.SSNBlindIndex, "bidx:v1:k1:") {
		t.Fatalf("expected populated SSNBlindIndex with bidx:v1:k1:, got %q", alice.SSNBlindIndex)
	}

	bob := vaultPatient{
		Name:         "Bob Turing",
		Email:        "bob@hospital.org",
		SSN:          "987-65-4321",
		RecoveryNote: "yubikey-backup-9",
		SecretMeta:   map[string]string{"blood_type": "A+", "clearance": "level-4"},
	}
	if err := Model[vaultPatient](db).Create(ctx, &bob); err != nil {
		t.Fatalf("Create bob: %v", err)
	}

	// Inspect raw record on disk/memory to confirm zero plaintext leakage and exact cipher tags
	_ = db.WithReadTx(ctx, func(tx *Tx) error {
		raw, err := tx.Get("vault_patients", alice.ID)
		if err != nil {
			t.Fatalf("raw tx.Get alice: %v", err)
		}
		rawEmail := raw.String("email")
		rawSSN := raw.String("ssn")
		rawNote := raw.String("recovery_note")
		rawMeta := raw.String("secret_meta")
		rawEmailBidx := raw.String("email_bidx")
		rawSSNBidx := raw.String("ssn_bidx")

		if !strings.HasPrefix(rawEmail, "enc:v1:k1:aes-256-gcm:") || strings.Contains(strings.ToLower(rawEmail), "alice") {
			t.Fatalf("expected enc:v1:k1:aes-256-gcm: envelope for email, got %q", rawEmail)
		}
		if !strings.HasPrefix(rawSSN, "enc:v1:k1:chacha20-poly1305:") || strings.Contains(rawSSN, "123-45") {
			t.Fatalf("expected enc:v1:k1:chacha20-poly1305: envelope for ssn, got %q", rawSSN)
		}
		if !strings.HasPrefix(rawNote, "enc:v1:k1:xchacha20-poly1305:") || strings.Contains(rawNote, "hardware-key") {
			t.Fatalf("expected enc:v1:k1:xchacha20-poly1305: envelope for recovery_note, got %q", rawNote)
		}
		if !strings.HasPrefix(rawMeta, "enc:v1:k1:chacha20-poly1305:") || strings.Contains(rawMeta, "O-") {
			t.Fatalf("expected enc:v1:k1:chacha20-poly1305: envelope for secret_meta, got %q", rawMeta)
		}
		if !strings.HasPrefix(rawEmailBidx, "bidx:v1:k1:") || !strings.HasPrefix(rawSSNBidx, "bidx:v1:k1:") {
			t.Fatalf("expected bidx:v1:k1: blind indexes, got email_bidx=%q ssn_bidx=%q", rawEmailBidx, rawSSNBidx)
		}
		return nil
	})

	// 3. Verify unique constraint on blind index rejects duplicate plaintext email even with randomized AEAD nonces
	dupAlice := vaultPatient{
		Name:  "Duplicate Alice",
		Email: "  alice@hospital.org ",
		SSN:   "555-00-1111",
	}
	if err := Model[vaultPatient](db).Create(ctx, &dupAlice); !errors.Is(err, ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation on duplicate blind-indexed email, got %v", err)
	}

	// 4. Verify searchable blind-index queries (WhereEq, Where, WhereBlind, WhereIn, WhereNotIn, OrWhere, LiveQueryHub)
	foundByEmail, err := Model[vaultPatient](db).WhereEq("email", "ALICE@hospital.org").First(ctx)
	if err != nil || foundByEmail.ID != alice.ID || foundByEmail.SSN != "123-45-6789" {
		t.Fatalf("WhereEq('email') blind index lookup failed: %+v (err=%v)", foundByEmail, err)
	}
	foundBySSN, err := Model[vaultPatient](db).Where("ssn", "=", "987-65-4321").First(ctx)
	if err != nil || foundBySSN.ID != bob.ID || foundBySSN.Email != "bob@hospital.org" {
		t.Fatalf("Where('ssn', '=') blind index lookup failed: %+v (err=%v)", foundBySSN, err)
	}
	foundByBlind, err := Model[vaultPatient](db).WhereBlind("email", "bob@hospital.org").First(ctx)
	if err != nil || foundByBlind.ID != bob.ID {
		t.Fatalf("WhereBlind('email') lookup failed: %+v (err=%v)", foundByBlind, err)
	}
	inResults, err := Model[vaultPatient](db).WhereIn("email", "alice@hospital.org", "bob@hospital.org").Get(ctx)
	if err != nil || len(inResults) != 2 {
		t.Fatalf("WhereIn('email') expected 2 results, got %d (err=%v)", len(inResults), err)
	}
	notInResults, err := Model[vaultPatient](db).WhereNotIn("email", "alice@hospital.org").Get(ctx)
	if err != nil || len(notInResults) != 1 || notInResults[0].ID != bob.ID {
		t.Fatalf("WhereNotIn('email') expected bob only, got %+v (err=%v)", notInResults, err)
	}
	lqRows, err := db.LiveQueries().QuerySpec(ctx, LiveQuerySpec{
		Table: "vault_patients",
		Where: map[string]any{"email": "alice@hospital.org"},
	})
	if err != nil || len(lqRows) != 1 || lqRows[0]["email"] != "Alice@Hospital.org" {
		t.Fatalf("LiveQueries().QuerySpec blind index lookup failed: %+v (err=%v)", lqRows, err)
	}

	// 5. Rotate key to k2 (ChaCha20-Poly1305 default) and verify zero-downtime dual-key search BEFORE re-encrypting rows
	if err := db.RotateEncryptionKey("k2", keyK2, CipherChaCha20Poly1305); err != nil {
		t.Fatalf("RotateEncryptionKey k2: %v", err)
	}
	claire := vaultPatient{
		Name:         "Claire Shannon",
		Email:        "claire@hospital.org",
		SSN:          "444-55-6666",
		RecoveryNote: "passkey-enclave-2",
		SecretMeta:   map[string]string{"blood_type": "AB+", "clearance": "level-5"},
	}
	if err := Model[vaultPatient](db).Create(ctx, &claire); err != nil {
		t.Fatalf("Create claire under k2: %v", err)
	}

	// Before online rotation of historical rows, Alice is still on k1 while Claire is on k2; both must be searchable!
	stillFoundAlice, err := Model[vaultPatient](db).WhereEq("email", "alice@hospital.org").First(ctx)
	if err != nil || stillFoundAlice.ID != alice.ID || stillFoundAlice.RecoveryNote != "hardware-key-slot-7" {
		t.Fatalf("expected Alice (k1) to remain searchable after rotating to k2, got %+v (err=%v)", stillFoundAlice, err)
	}
	foundClaire, err := Model[vaultPatient](db).WhereEq("email", "claire@hospital.org").First(ctx)
	if err != nil || foundClaire.ID != claire.ID {
		t.Fatalf("expected Claire (k2) searchable, got %+v (err=%v)", foundClaire, err)
	}

	// 6. Execute online key rotation across vault_patients and verify all rows are upgraded to k2
	rotReport, err := RotateModelEncryption[vaultPatient](ctx, db)
	if err != nil {
		t.Fatalf("RotateModelEncryption: %v", err)
	}
	if rotReport.ActiveKeyID != "k2" || rotReport.RecordsScanned != 3 || rotReport.RecordsRotated != 2 {
		t.Fatalf("expected 3 scanned and 2 rotated (Alice & Bob) to k2, got %+v", rotReport)
	}
	if rotReport.ColumnsRotated < 8 || rotReport.BlindIndexesUpdated < 4 {
		t.Fatalf("expected >=8 columns rotated and >=4 blind indexes updated, got %+v", rotReport)
	}

	// Verify raw storage for Alice now uses k2 for both ciphertexts and blind indexes
	_ = db.WithReadTx(ctx, func(tx *Tx) error {
		raw, err := tx.Get("vault_patients", alice.ID)
		if err != nil {
			t.Fatalf("raw tx.Get alice after rotation: %v", err)
		}
		if !strings.HasPrefix(raw.String("email"), "enc:v1:k2:") {
			t.Fatalf("expected rotated email to use enc:v1:k2:, got %q", raw.String("email"))
		}
		if !strings.HasPrefix(raw.String("ssn"), "enc:v1:k2:chacha20-poly1305:") {
			t.Fatalf("expected rotated ssn to use enc:v1:k2:chacha20-poly1305:, got %q", raw.String("ssn"))
		}
		if !strings.HasPrefix(raw.String("email_bidx"), "bidx:v1:k2:") || !strings.HasPrefix(raw.String("ssn_bidx"), "bidx:v1:k2:") {
			t.Fatalf("expected rotated blind indexes to use bidx:v1:k2:, got email_bidx=%q ssn_bidx=%q", raw.String("email_bidx"), raw.String("ssn_bidx"))
		}
		return nil
	})

	// 7. Verify Upsert on blind-indexed unique column (email) after key rotation
	upsertRes, err := Model[vaultPatient](db).Upsert(ctx, []vaultPatient{
		{
			Name:         "Alice Hopper MD",
			Email:        "alice@hospital.org",
			SSN:          "123-45-6789",
			RecoveryNote: "hardware-key-slot-8",
			SecretMeta:   map[string]string{"blood_type": "O-", "clearance": "level-6"},
		},
	}, []string{"email"})
	if err != nil {
		t.Fatalf("Upsert by blind-indexed email failed: %v", err)
	}
	if upsertRes.Updated != 1 || upsertRes.Inserted != 0 {
		t.Fatalf("expected Upsert Updated=1 Inserted=0, got %+v", upsertRes)
	}
	afterUpsert, err := Model[vaultPatient](db).WhereEq("email", "alice@hospital.org").First(ctx)
	if err != nil || afterUpsert.Name != "Alice Hopper MD" || afterUpsert.SecretMeta["clearance"] != "level-6" {
		t.Fatalf("unexpected Alice state after Upsert: %+v (err=%v)", afterUpsert, err)
	}
}

type rlsCustomer struct {
	ID            string            `db:"id,primary"`
	TenantID      string            `db:"tenant_id,rls"`
	Name          string            `db:"name,required,index"`
	Email         string            `db:"email,encrypted,blind_index=email_bidx,unique"`
	EmailBidx     string            `db:"email_bidx"`
	TaxID         string            `db:"tax_id,encrypted=chacha20-poly1305,blind_index=tax_id_bidx"`
	SecretProfile map[string]string `db:"secret_profile,cast=encrypted_json"`
	Credits       int               `db:"credits"`
	Invoices      []rlsInvoice      `db:"has_many=rls_invoices,foreign_key=customer_id"`
	InvoicesCount int               `db:"count_of=Invoices"`
	CreatedAt     time.Time         `db:"created_at,auto_now_add"`
	UpdatedAt     time.Time         `db:"updated_at,auto_now"`
	DeletedAt     string            `db:"deleted_at,soft_delete"`
}

func (rlsCustomer) TableName() string { return "rls_customers" }

type rlsInvoice struct {
	ID         string       `db:"id,primary"`
	TenantID   string       `db:"tenant_id,rls"`
	CustomerID string       `db:"customer_id,index"`
	Amount     int          `db:"amount"`
	Memo       string       `db:"memo,encrypted"`
	Customer   *rlsCustomer `db:"belongs_to=rls_customers,foreign_key=customer_id"`
	CreatedAt  time.Time    `db:"created_at,auto_now_add"`
	UpdatedAt  time.Time    `db:"updated_at,auto_now"`
}

func (rlsInvoice) TableName() string { return "rls_invoices" }

func TestEloquentMultiTenantRLSAndCryptographicTenantIsolation(t *testing.T) {
	rootKey := []byte("0123456789abcdef0123456789abcdef")
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open db: %v", err)
	}
	defer db.Close()
	db.SetEncryptionKey(rootKey)

	baseCtx := context.Background()
	if err := AutoMigrate[rlsCustomer](baseCtx, db); err != nil {
		t.Fatalf("AutoMigrate rlsCustomer: %v", err)
	}
	if err := AutoMigrate[rlsInvoice](baseCtx, db); err != nil {
		t.Fatalf("AutoMigrate rlsInvoice: %v", err)
	}

	// 1. Verify fail-closed ErrTenantRequired when querying or mutating without tenant context
	if _, err := Model[rlsCustomer](db).Get(baseCtx); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("expected ErrTenantRequired on Get without tenant context, got %v", err)
	}
	if err := Model[rlsCustomer](db).Create(baseCtx, &rlsCustomer{Name: "NoTenant"}); !errors.Is(err, ErrTenantRequired) {
		t.Fatalf("expected ErrTenantRequired on Create without tenant context, got %v", err)
	}

	acmeCtx := WithTenant(baseCtx, "acme")
	globexCtx := WithTenant(baseCtx, "globex")

	// 2. Create customers with IDENTICAL plaintext Email and TaxID in both tenants
	acmeCust := rlsCustomer{
		Name:          "Acme Ops",
		Email:         "billing@company.org",
		TaxID:         "EIN-99-1234567",
		SecretProfile: map[string]string{"tier": "enterprise", "region": "us-east"},
		Credits:       100,
	}
	if err := Model[rlsCustomer](db).Create(acmeCtx, &acmeCust); err != nil {
		t.Fatalf("Create acmeCust: %v", err)
	}
	if acmeCust.TenantID != "acme" {
		t.Fatalf("expected acmeCust.TenantID='acme', got %q", acmeCust.TenantID)
	}

	globexCust := rlsCustomer{
		Name:          "Globex Corp",
		Email:         "billing@company.org",
		TaxID:         "EIN-99-1234567",
		SecretProfile: map[string]string{"tier": "strategic", "region": "eu-west"},
		Credits:       250,
	}
	if err := Model[rlsCustomer](db).Create(globexCtx, &globexCust); err != nil {
		t.Fatalf("Create globexCust with identical email in second tenant: %v", err)
	}
	if globexCust.TenantID != "globex" {
		t.Fatalf("expected globexCust.TenantID='globex', got %q", globexCust.TenantID)
	}

	// Verify per-tenant HKDF blind indexes and ciphertexts are distinct on disk
	_ = db.WithReadTx(baseCtx, func(tx *Tx) error {
		rawAcme, err := tx.Get("rls_customers", acmeCust.ID)
		if err != nil {
			t.Fatalf("raw Get acme: %v", err)
		}
		rawGlobex, err := tx.Get("rls_customers", globexCust.ID)
		if err != nil {
			t.Fatalf("raw Get globex: %v", err)
		}
		if rawAcme.String("email_bidx") == rawGlobex.String("email_bidx") {
			t.Fatalf("expected distinct per-tenant HKDF blind indexes for identical email, both were %q", rawAcme.String("email_bidx"))
		}
		if rawAcme.String("tax_id_bidx") == rawGlobex.String("tax_id_bidx") {
			t.Fatalf("expected distinct per-tenant HKDF blind indexes for identical tax_id, both were %q", rawAcme.String("tax_id_bidx"))
		}
		return nil
	})

	// Create related invoices for each tenant
	acmeInv := rlsInvoice{CustomerID: acmeCust.ID, Amount: 1500, Memo: "Acme Q1"}
	if err := Model[rlsInvoice](db).Create(acmeCtx, &acmeInv); err != nil {
		t.Fatalf("Create acmeInv: %v", err)
	}
	globexInv := rlsInvoice{CustomerID: globexCust.ID, Amount: 4200, Memo: "Globex Q1"}
	if err := Model[rlsInvoice](db).Create(globexCtx, &globexInv); err != nil {
		t.Fatalf("Create globexInv: %v", err)
	}

	// 3. Verify query isolation, blind-index search isolation, OrWhere containment, and eager-loading isolation
	acmeFound, err := Model[rlsCustomer](db).
		With("Invoices").
		WithCount("Invoices").
		WhereEq("email", "billing@company.org").
		OrWhere("name", "=", "Globex Corp").
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("Get acmeFound: %v", err)
	}
	if len(acmeFound) != 1 || acmeFound[0].ID != acmeCust.ID || acmeFound[0].Name != "Acme Ops" {
		t.Fatalf("expected only acmeCust (OrWhere must not escape tenant boundary), got %+v", acmeFound)
	}
	if len(acmeFound[0].Invoices) != 1 || acmeFound[0].Invoices[0].Memo != "Acme Q1" || acmeFound[0].InvoicesCount != 1 {
		t.Fatalf("expected 1 hydrated Acme invoice, got %+v (count=%d)", acmeFound[0].Invoices, acmeFound[0].InvoicesCount)
	}

	// Cross-tenant Find returns ErrNotFound
	if _, err := Model[rlsCustomer](db).Find(acmeCtx, globexCust.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when acme Finds globexCust.ID, got %v", err)
	}

	// 4. Verify cross-tenant write/mutation/delete rejection (ErrCrossTenantAccess)
	spoofCust := rlsCustomer{TenantID: "globex", Name: "Spoof", Email: "spoof@acme.org"}
	if err := Model[rlsCustomer](db).Create(acmeCtx, &spoofCust); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when creating globex row in acme context, got %v", err)
	}
	if _, err := Model[rlsCustomer](db).Update(acmeCtx, globexCust.ID, map[string]any{"name": "Pwned"}); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when acme updates globex record, got %v", err)
	}
	if _, err := Model[rlsCustomer](db).Update(acmeCtx, acmeCust.ID, map[string]any{"tenant_id": "globex"}); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when reassigning tenant_id on Update, got %v", err)
	}
	if _, err := Model[rlsCustomer](db).Increment(acmeCtx, globexCust.ID, "credits", 50); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when acme increments globex record, got %v", err)
	}
	if err := Model[rlsCustomer](db).Delete(acmeCtx, globexCust.ID); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when acme deletes globex record, got %v", err)
	}
	if err := Model[rlsCustomer](db).ForceDelete(acmeCtx, globexCust.ID); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when acme force-deletes globex record, got %v", err)
	}

	// 5. Verify disk-level tenant_id tampering is caught by per-tenant AEAD AAD & subkey verification
	_ = db.WithTx(baseCtx, func(tx *Tx) error {
		_, err := tx.Update("rls_customers", globexCust.ID, map[string]any{"tenant_id": "acme"})
		return err
	})
	if _, err := Model[rlsCustomer](db).Find(acmeCtx, globexCust.ID); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when reading record with tampered tenant_id, got %v", err)
	}
	if _, err := Model[rlsCustomer](db).Get(acmeCtx); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on Get when a row has tampered tenant_id, got %v", err)
	}
	// Restore globexCust's legitimate tenant_id
	_ = db.WithTx(baseCtx, func(tx *Tx) error {
		_, err := tx.Update("rls_customers", globexCust.ID, map[string]any{"tenant_id": "globex"})
		return err
	})

	// 6. Verify WithoutRLS / WithRLSBypass administrative inspection decrypts each row with its own tenant subkey
	allCusts, err := Model[rlsCustomer](db).WithoutRLS().OrderBy("tenant_id", false).Get(baseCtx)
	if err != nil || len(allCusts) != 2 {
		t.Fatalf("WithoutRLS Get expected 2 customers, got %d (err=%v)", len(allCusts), err)
	}
	if allCusts[0].Email != "billing@company.org" || allCusts[1].Email != "billing@company.org" {
		t.Fatalf("WithoutRLS failed to decrypt per-tenant emails: %+v", allCusts)
	}

	// 7. Verify reactive Watch & LiveQueryHub tenant isolation
	var acmeEvents []LiveQueryDelta
	var lqMu sync.Mutex
	snap, unsub, err := db.LiveQueries().Subscribe(acmeCtx, LiveQuerySpec{
		Table: "rls_customers",
	}, func(_ context.Context, delta LiveQueryDelta) {
		lqMu.Lock()
		acmeEvents = append(acmeEvents, delta)
		lqMu.Unlock()
	})
	if err != nil {
		t.Fatalf("LiveQueries.Subscribe acme: %v", err)
	}
	defer unsub()
	if len(snap.Items) != 1 || snap.Items[0]["name"] != "Acme Ops" {
		t.Fatalf("expected acme LiveQuery snapshot to contain only Acme Ops, got %+v", snap.Items)
	}

	// Mutating globex must NOT trigger a delta for acme subscriber
	if _, err := Model[rlsCustomer](db).Increment(globexCtx, globexCust.ID, "credits", 10); err != nil {
		t.Fatalf("Increment globex credits: %v", err)
	}
	lqMu.Lock()
	if len(acmeEvents) != 0 {
		t.Fatalf("expected 0 acme LiveQuery deltas after globex mutation, got %d", len(acmeEvents))
	}
	lqMu.Unlock()

	// Mutating acme MUST trigger a delta for acme subscriber
	if _, err := Model[rlsCustomer](db).Increment(acmeCtx, acmeCust.ID, "credits", 25); err != nil {
		t.Fatalf("Increment acme credits: %v", err)
	}
	lqMu.Lock()
	if len(acmeEvents) != 1 || len(acmeEvents[0].Updated) != 1 {
		t.Fatalf("expected 1 acme LiveQuery delta after acme mutation, got %+v", acmeEvents)
	}
	lqMu.Unlock()

	// 8. Verify independent per-tenant key rotation (rotating only "acme" to "acme-k2")
	acmeKey2 := []byte("99998888777766665555444433332222")
	if err := db.RotateTenantEncryptionKey("acme", "acme-k2", acmeKey2, CipherChaCha20Poly1305); err != nil {
		t.Fatalf("RotateTenantEncryptionKey: %v", err)
	}
	rotReport, err := RotateTenantModelEncryption[rlsCustomer](baseCtx, db, "acme")
	if err != nil {
		t.Fatalf("RotateTenantModelEncryption acme: %v", err)
	}
	if rotReport.TenantID != "acme" || rotReport.ActiveKeyID != "acme-k2" || rotReport.RecordsScanned != 1 || rotReport.RecordsRotated != 1 {
		t.Fatalf("unexpected RotateTenantModelEncryption report: %+v", rotReport)
	}

	// Verify acme is now encrypted with acme-k2 while globex remains on k1, and both remain searchable!
	_ = db.WithReadTx(baseCtx, func(tx *Tx) error {
		rawAcme, _ := tx.Get("rls_customers", acmeCust.ID)
		rawGlobex, _ := tx.Get("rls_customers", globexCust.ID)
		if !strings.HasPrefix(rawAcme.String("email"), "enc:v1:acme-k2:") || !strings.HasPrefix(rawAcme.String("email_bidx"), "bidx:v1:acme-k2:") {
			t.Fatalf("expected acme row rotated to acme-k2, got email=%q bidx=%q", rawAcme.String("email"), rawAcme.String("email_bidx"))
		}
		if !strings.HasPrefix(rawGlobex.String("email"), "enc:v1:k1:") || !strings.HasPrefix(rawGlobex.String("email_bidx"), "bidx:v1:k1:") {
			t.Fatalf("expected globex row untouched on k1, got email=%q bidx=%q", rawGlobex.String("email"), rawGlobex.String("email_bidx"))
		}
		return nil
	})

	acmeAfterRot, err := Model[rlsCustomer](db).WhereEq("email", "billing@company.org").First(acmeCtx)
	if err != nil || acmeAfterRot.ID != acmeCust.ID || acmeAfterRot.SecretProfile["tier"] != "enterprise" {
		t.Fatalf("acme WhereEq after tenant key rotation failed: %+v (err=%v)", acmeAfterRot, err)
	}
	globexAfterRot, err := Model[rlsCustomer](db).WhereEq("email", "billing@company.org").First(globexCtx)
	if err != nil || globexAfterRot.ID != globexCust.ID || globexAfterRot.SecretProfile["tier"] != "strategic" {
		t.Fatalf("globex WhereEq after acme key rotation failed: %+v (err=%v)", globexAfterRot, err)
	}
}

func TestEloquentColumnarRollupTimeSeriesAndWindowFunctions(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open db: %v", err)
	}
	defer db.Close()
	db.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	baseCtx := context.Background()
	if err := AutoMigrate[rlsInvoice](baseCtx, db); err != nil {
		t.Fatalf("AutoMigrate rlsInvoice: %v", err)
	}

	acmeCtx := WithTenant(baseCtx, "acme")
	globexCtx := WithTenant(baseCtx, "globex")

	t1 := time.Date(2026, 7, 1, 10, 5, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 1, 10, 25, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 1, 11, 15, 0, 0, time.UTC)

	// Seed multi-tenant invoices
	acmeInvoices := []rlsInvoice{
		{ID: "inv-a1", CustomerID: "cust-paid", Amount: 1000, Memo: "Q1 Paid", CreatedAt: t1},
		{ID: "inv-a2", CustomerID: "cust-paid", Amount: 3000, Memo: "Q2 Paid", CreatedAt: t2},
		{ID: "inv-a3", CustomerID: "cust-pend", Amount: 2000, Memo: "Q3 Pending", CreatedAt: t3},
	}
	for i := range acmeInvoices {
		if err := Model[rlsInvoice](db).Create(acmeCtx, &acmeInvoices[i]); err != nil {
			t.Fatalf("create acme invoice: %v", err)
		}
	}
	globexInv := rlsInvoice{ID: "inv-g1", CustomerID: "cust-paid", Amount: 99000, Memo: "Globex", CreatedAt: t1}
	if err := Model[rlsInvoice](db).Create(globexCtx, &globexInv); err != nil {
		t.Fatalf("create globex invoice: %v", err)
	}

	// 1. Hierarchical Rollup under acme tenant (must exclude globex's 99000!)
	rollupRes, err := Model[rlsInvoice](db).Rollup(acmeCtx, RollupSpec{
		GroupBy: []string{"customer_id"},
		Rollup:  true,
		Aggregations: []ColumnarAggSpec{
			{Function: "count", Alias: "cnt"},
			{Function: "sum", Column: "amount", Alias: "total_cents"},
			{Function: "avg", Column: "amount", Alias: "avg_cents"},
		},
	})
	if err != nil {
		t.Fatalf("Eloquent Rollup failed: %v", err)
	}
	if rollupRes.TenantID != "acme" || len(rollupRes.Rows) != 3 {
		t.Fatalf("expected 3 rollup rows (cust-paid, cust-pend, grand total) for acme, got %+v", rollupRes)
	}
	grand := rollupRes.Rows[2]
	if grand["customer_id"] != "ALL" || grand["total_cents"] != 6000.0 {
		t.Fatalf("expected grand total 6000.0 for acme, got %+v", grand)
	}

	// 2. TimeSeries bucketing by hour for acme
	tsRes, err := Model[rlsInvoice](db).TimeSeries(acmeCtx, "created_at", "hour",
		ColumnarAggSpec{Function: "count", Alias: "invoices"},
		ColumnarAggSpec{Function: "sum", Column: "amount", Alias: "hourly_cents"},
	)
	if err != nil {
		t.Fatalf("Eloquent TimeSeries failed: %v", err)
	}
	if len(tsRes.Rows) != 2 || tsRes.Rows[0]["hourly_cents"] != 4000.0 || tsRes.Rows[1]["hourly_cents"] != 2000.0 {
		t.Fatalf("unexpected hourly time series: %+v", tsRes.Rows)
	}

	// 3. WindowQuery over acme invoices
	winRows, err := Model[rlsInvoice](db).WindowQuery(acmeCtx,
		ColumnarWindowSpec{
			Function: "row_number",
			Alias:    "seq",
			OrderBy:  "created_at",
		},
		ColumnarWindowSpec{
			Function: "running_sum",
			Column:   "amount",
			Alias:    "cum_cents",
			OrderBy:  "created_at",
		},
		ColumnarWindowSpec{
			Function: "pct_of_total",
			Column:   "amount",
			Alias:    "share_pct",
		},
	)
	if err != nil {
		t.Fatalf("Eloquent WindowQuery failed: %v", err)
	}
	if len(winRows) != 3 || winRows[2]["cum_cents"] != 6000.0 {
		t.Fatalf("unexpected WindowQuery rows: %+v", winRows)
	}
}

type cdcSubscription struct {
	ID            string     `json:"id" db:"primary,outbox=billing.subscriptions"`
	TenantID      string     `json:"tenant_id" db:"tenant_id,rls"`
	Plan          string     `json:"plan" db:"required"`
	AmountCents   int        `json:"amount_cents"`
	WebhookSecret string     `json:"webhook_secret,omitempty" db:"hidden"`
	CreatedAt     time.Time  `json:"created_at" db:"auto_now_add"`
	UpdatedAt     time.Time  `json:"updated_at" db:"auto_now"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty" db:"soft_delete"`
}

func (cdcSubscription) TableName() string {
	return "subscriptions"
}

func TestEloquentDeclarativeCDCOutboxAfterCommitAndRollbackSafety(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open db: %v", err)
	}
	defer db.Close()

	baseCtx := context.Background()
	if err := AutoMigrate[cdcSubscription](baseCtx, db); err != nil {
		t.Fatalf("AutoMigrate cdcSubscription: %v", err)
	}

	var committedEvents []CDCOutboxEvent
	_, unsub := db.Outbox().SubscribeCommitted(func(_ context.Context, ev CDCOutboxEvent) {
		committedEvents = append(committedEvents, ev)
	})
	defer unsub()

	acmeCtx := WithTenant(baseCtx, "acme")
	globexCtx := WithTenant(baseCtx, "globex")

	// 1. Rolled-back transaction MUST NOT persist an outbox row or fire SubscribeCommitted!
	_ = db.WithTx(acmeCtx, func(tx *Tx) error {
		subRollback := cdcSubscription{
			ID:            "sub_rollback_1",
			Plan:          "pro",
			AmountCents:   4900,
			WebhookSecret: "top-secret-never-leak",
		}
		if err := ModelTx[cdcSubscription](tx).Create(acmeCtx, &subRollback); err != nil {
			t.Fatalf("ModelTx Create inside rollback tx: %v", err)
		}
		return errors.New("abort transaction before commit")
	})

	if len(committedEvents) != 0 {
		t.Fatalf("expected 0 committed outbox events after rolled-back transaction, got %d", len(committedEvents))
	}
	outboxAfterRollback, err := db.ListOutboxEvents(WithRLSBypass(baseCtx), "", "subscriptions", 100)
	if err != nil {
		t.Fatalf("ListOutboxEvents after rollback: %v", err)
	}
	if len(outboxAfterRollback) != 0 {
		t.Fatalf("expected 0 persisted outbox rows after rolled-back transaction, got %d", len(outboxAfterRollback))
	}

	// 2. Committed transaction atomically persists the model and `_rawgo_cdc_outbox` row, then fires AfterCommit!
	err = db.WithTx(acmeCtx, func(tx *Tx) error {
		sub1 := cdcSubscription{
			ID:            "sub_acme_1",
			Plan:          "starter",
			AmountCents:   1900,
			WebhookSecret: "hidden-secret-value",
		}
		return ModelTx[cdcSubscription](tx).Create(acmeCtx, &sub1)
	})
	if err != nil {
		t.Fatalf("WithTx Create sub_acme_1: %v", err)
	}
	if len(committedEvents) != 1 {
		t.Fatalf("expected 1 committed outbox event after commit, got %d", len(committedEvents))
	}
	evCreated := committedEvents[0]
	if evCreated.Topic != "billing.subscriptions.created" || evCreated.EventName != "eloquent.subscriptions.created" || evCreated.TenantID != "acme" || evCreated.ModelID != "sub_acme_1" {
		t.Fatalf("unexpected created outbox event metadata: %+v", evCreated)
	}
	if _, leaked := evCreated.Model["webhook_secret"]; leaked {
		t.Fatalf("expected db:\"hidden\" field webhook_secret to be redacted from outbox payload, got %+v", evCreated.Model)
	}

	// 3. Update & soft-delete sub_acme_1, plus create a globex subscription to verify dirty diffs and RLS tenant isolation.
	if _, err := Model[cdcSubscription](db).Update(acmeCtx, "sub_acme_1", map[string]any{
		"plan":         "enterprise",
		"amount_cents": 29900,
	}); err != nil {
		t.Fatalf("Update sub_acme_1: %v", err)
	}
	if err := Model[cdcSubscription](db).Delete(acmeCtx, "sub_acme_1"); err != nil {
		t.Fatalf("SoftDelete sub_acme_1: %v", err)
	}

	globexSub := cdcSubscription{
		ID:          "sub_globex_1",
		Plan:        "growth",
		AmountCents: 9900,
	}
	if err := Model[cdcSubscription](db).Create(globexCtx, &globexSub); err != nil {
		t.Fatalf("Create sub_globex_1: %v", err)
	}

	if len(committedEvents) != 4 {
		t.Fatalf("expected 4 total committed outbox events (acme create/update/delete + globex create), got %d", len(committedEvents))
	}
	evUpdated := committedEvents[1]
	if evUpdated.Topic != "billing.subscriptions.updated" || len(evUpdated.DirtyColumns) == 0 || evUpdated.Diff["plan"].New != "enterprise" {
		t.Fatalf("expected dirty diff on updated outbox event, got %+v", evUpdated)
	}

	// 4. Verify RLS tenant scoping on ListOutboxEvents
	acmeOutbox, err := db.ListOutboxEvents(acmeCtx, "pending", "subscriptions", 100)
	if err != nil {
		t.Fatalf("ListOutboxEvents acmeCtx: %v", err)
	}
	if len(acmeOutbox) != 3 {
		t.Fatalf("expected 3 acme outbox events, got %d", len(acmeOutbox))
	}
	globexOutbox, err := db.ListOutboxEvents(globexCtx, "pending", "subscriptions", 100)
	if err != nil {
		t.Fatalf("ListOutboxEvents globexCtx: %v", err)
	}
	if len(globexOutbox) != 1 || globexOutbox[0].ModelID != "sub_globex_1" {
		t.Fatalf("expected 1 globex outbox event for sub_globex_1, got %+v", globexOutbox)
	}
}

type geoStoreHub struct {
	ID              string   `db:"id,primary" json:"id"`
	TenantID        string   `db:"tenant_id,rls" json:"tenant_id"`
	Name            string   `db:"name,required" json:"name"`
	Location        GeoPoint `db:"location,geo,geohash=location_geohash" json:"location"`
	LocationGeohash string   `db:"location_geohash,index" json:"location_geohash"`
	Status          string   `db:"status,default=active" json:"status"`
}

func (geoStoreHub) TableName() string { return "geo_hubs" }

func TestEloquentDeclarativeGeoSpatialQueriesRadiusPolygonAndOrderByDistance(t *testing.T) {
	baseCtx := context.Background()
	acmeCtx := WithTenant(baseCtx, "acme")
	globexCtx := WithTenant(baseCtx, "globex")

	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open db: %v", err)
	}
	defer db.Close()

	if err := AutoMigrate[geoStoreHub](baseCtx, db); err != nil {
		t.Fatalf("AutoMigrate[geoStoreHub]: %v", err)
	}

	hubs := []geoStoreHub{
		{ID: "hub_sf_ferry", Name: "SF Ferry Building", Location: NewGeoPoint(37.7955, -122.3937)},
		{ID: "hub_sf_soma", Name: "SF SoMa Depot", Location: NewGeoPoint(37.7785, -122.4056)},
		{ID: "hub_sf_mission", Name: "SF Mission Hub", Location: NewGeoPoint(37.7599, -122.4148)},
		{ID: "hub_oak_port", Name: "Oakland Port Hub", Location: NewGeoPoint(37.7952, -122.2791)},
		{ID: "hub_sjc_airport", Name: "San Jose Airport Hub", Location: NewGeoPoint(37.3639, -121.9289)},
	}
	for i := range hubs {
		if err := Model[geoStoreHub](db).Create(acmeCtx, &hubs[i]); err != nil {
			t.Fatalf("Create %s: %v", hubs[i].ID, err)
		}
		if hubs[i].LocationGeohash == "" || !strings.HasPrefix(hubs[i].LocationGeohash, "9q") {
			t.Fatalf("expected auto-populated Base-32 geohash starting with '9q' for %s, got %q", hubs[i].ID, hubs[i].LocationGeohash)
		}
	}

	// Create a rival tenant hub right at SF Ferry Building to verify Multi-Tenant RLS isolation on spatial queries!
	globexHub := geoStoreHub{
		ID:       "hub_globex_sf",
		Name:     "Globex SF Hub",
		Location: NewGeoPoint(37.7955, -122.3937),
	}
	if err := Model[geoStoreHub](db).Create(globexCtx, &globexHub); err != nil {
		t.Fatalf("Create globexHub: %v", err)
	}

	// 1. WhereWithinRadius (5km around SF Ferry Building) + OrderByDistance ascending
	nearFerry, err := Model[geoStoreHub](db).
		WhereWithinRadius("location", 37.7955, -122.3937, 5000).
		OrderByDistance("location", 37.7955, -122.3937).
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("WhereWithinRadius + OrderByDistance: %v", err)
	}
	if len(nearFerry) != 3 {
		t.Fatalf("expected 3 acme hubs within 5km of SF Ferry Building (Ferry, SoMa, Mission), got %d: %+v", len(nearFerry), nearFerry)
	}
	if nearFerry[0].ID != "hub_sf_ferry" || nearFerry[1].ID != "hub_sf_soma" || nearFerry[2].ID != "hub_sf_mission" {
		t.Fatalf("expected distance-ordered [hub_sf_ferry, hub_sf_soma, hub_sf_mission], got [%s, %s, %s]",
			nearFerry[0].ID, nearFerry[1].ID, nearFerry[2].ID)
	}

	// 2. WhereWithinVincentyRadius (15km around SF Ferry Building — includes Oakland across the bay, excludes San Jose)
	bayAreaHubs, err := Model[geoStoreHub](db).
		WhereWithinVincentyRadius("location", 37.7955, -122.3937, 15000).
		OrderByDistance("location", 37.7955, -122.3937, true). // descending
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("WhereWithinVincentyRadius: %v", err)
	}
	if len(bayAreaHubs) != 4 || bayAreaHubs[0].ID != "hub_oak_port" || bayAreaHubs[3].ID != "hub_sf_ferry" {
		t.Fatalf("expected 4 hubs ordered farthest-to-nearest [hub_oak_port ... hub_sf_ferry], got %+v", bayAreaHubs)
	}

	// 3. WhereInPolygon (San Francisco peninsula polygon — excludes Oakland & San Jose)
	sfPolygon := [][2]float64{
		{37.8150, -122.5200},
		{37.8150, -122.3500},
		{37.7000, -122.3500},
		{37.7000, -122.5200},
	}
	inSF, err := Model[geoStoreHub](db).
		WhereInPolygon("location", sfPolygon).
		OrderByDistance("location", 37.7955, -122.3937).
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("WhereInPolygon: %v", err)
	}
	if len(inSF) != 3 {
		t.Fatalf("expected 3 SF peninsula hubs inside polygon, got %d: %+v", len(inSF), inSF)
	}

	// 4. WhereGeohashPrefix ("9q8" covers all 3 San Francisco hubs; "9q8y" narrows to SoMa + Mission)
	sfGeohashHubs, err := Model[geoStoreHub](db).
		WhereGeohashPrefix("location", "9q8").
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("WhereGeohashPrefix(9q8): %v", err)
	}
	if len(sfGeohashHubs) != 3 {
		t.Fatalf("expected 3 SF hubs with geohash prefix '9q8', got %d", len(sfGeohashHubs))
	}
	southSFGeohashHubs, err := Model[geoStoreHub](db).
		WhereGeohashPrefix("location", "9q8y").
		Get(acmeCtx)
	if err != nil {
		t.Fatalf("WhereGeohashPrefix(9q8y): %v", err)
	}
	if len(southSFGeohashHubs) != 2 {
		t.Fatalf("expected 2 southern SF hubs (SoMa + Mission) with geohash prefix '9q8y', got %d", len(southSFGeohashHubs))
	}

	// 5. Verify Globex tenant only sees its own hub in the exact same radius query
	globexNearFerry, err := Model[geoStoreHub](db).
		WhereWithinRadius("location", 37.7955, -122.3937, 5000).
		Get(globexCtx)
	if err != nil {
		t.Fatalf("WhereWithinRadius globexCtx: %v", err)
	}
	if len(globexNearFerry) != 1 || globexNearFerry[0].ID != "hub_globex_sf" {
		t.Fatalf("expected only hub_globex_sf for globex tenant, got %+v", globexNearFerry)
	}
}

func TestStoreORMFixes_CloneConcurrentFirstPaginateOrWhereHasTxAndPivotTx(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	if err := AutoMigrate[eloquentAuthor](ctx, db); err != nil {
		t.Fatalf("AutoMigrate author: %v", err)
	}
	if err := AutoMigrate[eloquentPost](ctx, db); err != nil {
		t.Fatalf("AutoMigrate post: %v", err)
	}
	if err := AutoMigrate[eloquentRole](ctx, db); err != nil {
		t.Fatalf("AutoMigrate role: %v", err)
	}

	a1 := eloquentAuthor{ID: "auth_1", Name: "Ada", Email: "ada@example.org", RoleCode: "ENG"}
	a2 := eloquentAuthor{ID: "auth_2", Name: "Grace", Email: "grace@example.org", RoleCode: "ENG"}
	for _, a := range []*eloquentAuthor{&a1, &a2} {
		if err := Model[eloquentAuthor](db).Create(ctx, a); err != nil {
			t.Fatalf("Create author: %v", err)
		}
	}
	r1 := eloquentRole{ID: "role_admin", Name: "Admin"}
	if err := Model[eloquentRole](db).Create(ctx, &r1); err != nil {
		t.Fatalf("Create role: %v", err)
	}

	// 1. Concurrent First() and Paginate() on a shared base query + Clone() branch isolation
	base := Model[eloquentAuthor](db).WhereEq("role_code", "ENG").OrderBy("id", false)
	branch := base.Clone().WhereEq("id", "auth_2")
	gotBranch, err := branch.Get(ctx)
	if err != nil || len(gotBranch) != 1 || gotBranch[0].ID != "auth_2" {
		t.Fatalf("branch Get failed: %+v (%v)", gotBranch, err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				first, err := base.First(ctx)
				if err != nil || first.ID != "auth_1" {
					t.Errorf("concurrent First: %+v (%v)", first, err)
					return
				}
				page, err := base.Paginate(ctx, 1, 1)
				if err != nil || page.Total != 2 || len(page.Items) != 1 {
					t.Errorf("concurrent Paginate: %+v (%v)", page, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	// 2. OrWhereHas inside an uncommitted transaction (ModelTx) and PivotTx transaction binding
	err = db.WithTx(ctx, func(tx *Tx) error {
		// Uncommitted post for auth_2 inside tx
		p := eloquentPost{ID: "post_tx_1", AuthorID: "auth_2", Title: "Transactional Post", Status: "published"}
		if err := ModelTx[eloquentPost](tx).Create(ctx, &p); err != nil {
			return err
		}

		// OrWhereHas on ModelTx must see the uncommitted post inside tx without deadlocking!
		matched, err := ModelTx[eloquentAuthor](tx).
			WhereEq("id", "auth_1").
			OrWhereHas("Posts", func(qb *QueryBuilder) {
				qb.WhereEq("status", "published")
			}).
			OrderBy("id", false).
			Get(ctx)
		if err != nil {
			return err
		}
		if len(matched) != 2 {
			t.Fatalf("expected OrWhereHas inside tx to match both auth_1 and auth_2 (with uncommitted post), got %d", len(matched))
		}

		// PivotTx must attach role inside the same active transaction tx without deadlocking!
		if err := PivotTx[eloquentAuthor](tx, a1, "Roles").Attach(ctx, []string{r1.ID}); err != nil {
			return err
		}
		pivRows, err := PivotTx[eloquentAuthor](tx, a1, "Roles").PivotRecords(ctx)
		if err != nil || len(pivRows) != 1 {
			t.Fatalf("expected 1 pivot row inside tx via PivotTx, got %d (%v)", len(pivRows), err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithTx OrWhereHas + PivotTx failed: %v", err)
	}
}

type rebacSecureDocument struct {
	ID       string `json:"id" db:"id,primary,rebac=doc"`
	TenantID string `json:"tenant_id" db:"tenant_id,rls"`
	OwnerID  string `json:"owner_id" db:"owner_id,owner"`
	Title    string `json:"title" db:"title,required"`
}

func (rebacSecureDocument) TableName() string {
	return "rebac_secure_documents"
}

func TestStoreReBACTuplesMultiTenantRLSAndEloquentWhereAuthorized(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	if err := AutoMigrate[rebacSecureDocument](ctx, db); err != nil {
		t.Fatalf("AutoMigrate rebacSecureDocument failed: %v", err)
	}
	if err := db.EnsureReBACTables(ctx); err != nil {
		t.Fatalf("EnsureReBACTables failed: %v", err)
	}

	alphaCtx := WithTenant(ctx, "tenant-alpha")
	betaCtx := WithTenant(ctx, "tenant-beta")

	// 1. Multi-Tenant RLS on _rawgo_rebac_tuples: cross-tenant write or list must fail with ErrCrossTenantAccess
	if _, err := db.WriteReBACTuple(alphaCtx, ReBACTupleRecord{
		TenantID:     "tenant-beta",
		ResourceType: "doc",
		ResourceID:   "d1",
		Relation:     "viewer",
		SubjectType:  "user",
		SubjectID:    "alice",
	}); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on cross-tenant tuple write, got %v", err)
	}
	if _, err := db.ListReBACTuples(alphaCtx, ReBACTupleFilter{TenantID: "tenant-beta"}); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess on cross-tenant tuple list, got %v", err)
	}

	// 2. Save Zanzibar schema in _rawgo_rebac_schemas for tenant-alpha
	baseViewUnion := ReBACRewriteRule{
		Op: "union",
		Children: []ReBACRewriteRule{
			{Op: "this"},
			{Op: "computed_userset", Relation: "owner"},
			{Op: "computed_userset", Relation: "edit"},
			{Op: "tuple_to_userset", TuplesetRelation: "parent", ComputedUsersetRelation: "viewer"},
		},
	}
	blockedRule := ReBACRewriteRule{Op: "computed_userset", Relation: "blocked"}
	if _, err := db.SaveReBACSchema(alphaCtx, ReBACSchemaRecord{
		ResourceType: "doc",
		Relations: map[string]ReBACRewriteRule{
			"owner":      {Op: "this"},
			"editor":     {Op: "this"},
			"nda_signed": {Op: "this"},
			"blocked":    {Op: "this"},
		},
		ComputedPermissions: map[string]ReBACRewriteRule{
			"edit": {
				Op: "union",
				Children: []ReBACRewriteRule{
					{Op: "computed_userset", Relation: "owner"},
					{
						Op: "intersection",
						Children: []ReBACRewriteRule{
							{Op: "computed_userset", Relation: "editor"},
							{Op: "computed_userset", Relation: "nda_signed"},
						},
					},
				},
			},
			"view": {
				Op:       "exclusion",
				Base:     &baseViewUnion,
				Subtract: &blockedRule,
			},
		},
		ParentRelations: []string{"parent"},
	}); err != nil {
		t.Fatalf("SaveReBACSchema failed: %v", err)
	}

	// 3. Seed documents in tenant-alpha and tenant-beta
	docsAlpha := []rebacSecureDocument{
		{ID: "doc-1", OwnerID: "alice", Title: "Alpha Architecture Spec"},
		{ID: "doc-2", OwnerID: "alice", Title: "Alpha Platform Roadmap"},
		{ID: "doc-3", OwnerID: "alice", Title: "Alpha Board Confidential"},
	}
	for i := range docsAlpha {
		if err := Model[rebacSecureDocument](db).Create(alphaCtx, &docsAlpha[i]); err != nil {
			t.Fatalf("Create alpha doc failed: %v", err)
		}
	}
	docBeta := rebacSecureDocument{ID: "doc-beta-1", OwnerID: "bob", Title: "Beta Secret"}
	if err := Model[rebacSecureDocument](db).Create(betaCtx, &docBeta); err != nil {
		t.Fatalf("Create beta doc failed: %v", err)
	}

	// 4. Write Zanzibar tuples in tenant-alpha and tenant-beta (including overlapping resource ID "doc-1")
	alphaTuples := []string{
		"group:platform#member@user:bob",
		"folder:eng#viewer@group:platform#member",
		"doc:doc-1#parent@folder:eng",
		"doc:doc-2#parent@folder:eng",
		"doc:doc-2#editor@user:carol",
		"doc:doc-2#nda_signed@user:carol",
		"doc:doc-3#editor@user:carol", // carol has NOT signed NDA on doc-3
	}
	for _, ts := range alphaTuples {
		if _, err := db.WriteReBACTupleString(alphaCtx, ts); err != nil {
			t.Fatalf("WriteReBACTupleString(%q) failed: %v", ts, err)
		}
	}
	if _, err := db.WriteReBACTupleString(betaCtx, "doc:doc-1#viewer@user:eve"); err != nil {
		t.Fatalf("WriteReBACTupleString beta failed: %v", err)
	}

	// Verify tenant-beta sees only its own 1 tuple and 0 tuples from tenant-alpha
	betaTuples, err := db.ListReBACTuples(betaCtx, ReBACTupleFilter{})
	if err != nil || len(betaTuples) != 1 || betaTuples[0].SubjectID != "eve" {
		t.Fatalf("expected 1 tuple (eve) in tenant-beta, got %+v (err=%v)", betaTuples, err)
	}

	// 5. Eloquent WhereAuthorized(ctx, "view") and WhereAuthorized(ctx, "edit")
	aliceCtx := WithSubject(alphaCtx, "user:alice")
	bobCtx := WithSubject(alphaCtx, "user:bob")
	carolCtx := WithSubject(alphaCtx, "user:carol")

	// Alice owns all 3 alpha docs -> sees [doc-1, doc-2, doc-3]
	aliceDocs, err := Model[rebacSecureDocument](db).WhereAuthorized(aliceCtx, "view").OrderBy("id", false).Get(aliceCtx)
	if err != nil || len(aliceDocs) != 3 {
		t.Fatalf("expected alice to see 3 docs, got %+v (err=%v)", aliceDocs, err)
	}

	// Bob inherits viewer on folder:eng via group:platform#member -> sees [doc-1, doc-2]
	bobDocs, err := Model[rebacSecureDocument](db).WhereAuthorized(bobCtx, "view").OrderBy("id", false).Get(bobCtx)
	if err != nil || len(bobDocs) != 2 || bobDocs[0].ID != "doc-1" || bobDocs[1].ID != "doc-2" {
		t.Fatalf("expected bob to see [doc-1 doc-2], got %+v (err=%v)", bobDocs, err)
	}

	// Block Bob on doc-1 -> Exclusion immediately filters doc-1 out of Bob's WhereAuthorized query!
	if _, err := db.WriteReBACTupleString(alphaCtx, "doc:doc-1#blocked@user:bob"); err != nil {
		t.Fatalf("WriteReBACTupleString blocked failed: %v", err)
	}
	bobDocsAfterBlock, err := Model[rebacSecureDocument](db).WhereAuthorized(bobCtx, "view").OrderBy("id", false).Get(bobCtx)
	if err != nil || len(bobDocsAfterBlock) != 1 || bobDocsAfterBlock[0].ID != "doc-2" {
		t.Fatalf("expected bob to see [doc-2] after block on doc-1, got %+v (err=%v)", bobDocsAfterBlock, err)
	}

	// Carol has (editor & nda_signed) only on doc-2 -> WhereAuthorized(carolCtx, "edit") returns only [doc-2]
	carolEditable, err := Model[rebacSecureDocument](db).WhereAuthorized(carolCtx, "edit").OrderBy("id", false).Get(carolCtx)
	if err != nil || len(carolEditable) != 1 || carolEditable[0].ID != "doc-2" {
		t.Fatalf("expected carol editable=[doc-2], got %+v (err=%v)", carolEditable, err)
	}

	// Carol attempting to Update doc-3 with WhereAuthorized(carolCtx, "edit") must fail with ErrUnauthorized
	if _, err := Model[rebacSecureDocument](db).WhereAuthorized(carolCtx, "edit").Update(carolCtx, "doc-3", map[string]any{"title": "Tampered"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized when carol updates doc-3 without nda_signed, got %v", err)
	}
	// Carol updating doc-2 with WhereAuthorized(carolCtx, "edit") succeeds
	updatedDoc2, err := Model[rebacSecureDocument](db).WhereAuthorized(carolCtx, "edit").Update(carolCtx, "doc-2", map[string]any{"title": "Alpha Platform Roadmap v2"})
	if err != nil || updatedDoc2.Title != "Alpha Platform Roadmap v2" {
		t.Fatalf("expected carol authorized update on doc-2 to succeed, got %+v (err=%v)", updatedDoc2, err)
	}

	// Unauthenticated context fails closed (0 results)
	unauthDocs, err := Model[rebacSecureDocument](db).WhereAuthorized(alphaCtx, "view").Get(alphaCtx)
	if err != nil || len(unauthDocs) != 0 {
		t.Fatalf("expected 0 docs for unauthenticated context, got %+v (err=%v)", unauthDocs, err)
	}
}



