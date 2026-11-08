package mvc_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/store"
)

type mvcWorkspace struct {
	ID          string       `db:"id,primary"`
	Name        string       `db:"name,required,cast=trim"`
	Slug        string       `db:"slug,required,unique,cast=lowercase"`
	WebhookKey  string       `db:"webhook_key,encrypted,hidden"`
	Settings    map[string]any `db:"settings,cast=json"`
	Active      bool         `db:"active,default=true"`
	Version     int          `db:"version,version"`
	CreatedAt   time.Time    `db:"created_at,auto_now_add"`
	UpdatedAt   time.Time    `db:"updated_at,auto_now"`
	Tickets     []mvcTicket  `db:"has_many=mvc_tickets,foreign_key=workspace_id"`
	Tags        []mvcTag     `db:"many_to_many=mvc_workspace_tags,foreign_key=workspace_id,related_key=tag_id"`
	TicketCount int          `db:"count_of=Tickets" json:"ticket_count"`
}

func (mvcWorkspace) TableName() string { return "mvc_workspaces" }

func (w mvcWorkspace) Appends() map[string]any {
	return map[string]any{
		"public_url": "https://rawgo.local/w/" + w.Slug,
	}
}

type mvcTicket struct {
	ID          string        `db:"id,primary"`
	WorkspaceID string        `db:"workspace_id,required,index"`
	Title       string        `db:"title,required"`
	Priority    int           `db:"priority,default=1"`
	Workspace   *mvcWorkspace `db:"belongs_to=mvc_workspaces,foreign_key=workspace_id,touches=Workspace"`
}

func (mvcTicket) TableName() string { return "mvc_tickets" }

type mvcTag struct {
	ID   string `db:"id,primary"`
	Name string `db:"name,required,unique"`
}

func (mvcTag) TableName() string { return "mvc_tags" }

func TestEloquentMVCCompositionObserversEventBusEncryptionAndRelations(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "EloquentMVCTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "super-secret-mvc-eloquent-key-32bytes!",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	for _, mig := range []func() error{
		func() error { return mvc.AutoMigrate[mvcWorkspace](ctx, app) },
		func() error { return mvc.AutoMigrate[mvcTicket](ctx, app) },
		func() error { return mvc.AutoMigrate[mvcTag](ctx, app) },
	} {
		if err := mig(); err != nil {
			t.Fatalf("mvc.AutoMigrate failed: %v", err)
		}
	}

	// Subscribe to app.Events to verify Eloquent lifecycle events bridge onto the MVC Event Bus
	var mu sync.Mutex
	var busEvents []string
	app.Events.Subscribe("eloquent.mvc_workspaces.*", func(_ context.Context, ev event.Event) error {
		mu.Lock()
		busEvents = append(busEvents, ev.Name)
		mu.Unlock()
		return nil
	})

	var observerDirty []string
	mvc.Observe[mvcWorkspace](app, store.FuncObserver[mvcWorkspace]{
		OnUpdating: func(_ context.Context, _ *mvcWorkspace, changes *store.DirtyChanges) error {
			observerDirty = changes.ChangedColumns()
			return nil
		},
	})

	mvc.RegisterGlobalScope[mvcWorkspace](app, "active_only", func(q *store.ModelQuery[mvcWorkspace]) *store.ModelQuery[mvcWorkspace] {
		return q.WhereEq("active", "true")
	})

	ws := mvcWorkspace{
		Name:       "  Core Platform  ",
		Slug:       "CORE-PLATFORM",
		WebhookKey: "whsec_live_987654321",
		Settings:   map[string]any{"region": "us-east", "replicas": float64(3)},
		Active:     true,
	}
	if err := mvc.Model[mvcWorkspace](app).Create(ctx, &ws); err != nil {
		t.Fatalf("mvc.Model.Create: %v", err)
	}
	if ws.Name != "Core Platform" || ws.Slug != "core-platform" || ws.Version != 1 {
		t.Fatalf("unexpected cast/version state after Create: %+v", ws)
	}

	// Update workspace and verify dirty tracking + optimistic locking
	ws.Name = "Core Platform v2"
	if err := mvc.Model[mvcWorkspace](app).Save(ctx, &ws); err != nil {
		t.Fatalf("mvc.Model.Save: %v", err)
	}
	if ws.Version != 2 || len(observerDirty) == 0 {
		t.Fatalf("expected Version=2 and non-empty observerDirty, got version=%d dirty=%v", ws.Version, observerDirty)
	}

	stale := ws
	stale.Version = 1
	if err := mvc.Model[mvcWorkspace](app).Save(ctx, &stale); !errors.Is(err, store.ErrOptimisticLock) {
		t.Fatalf("expected ErrOptimisticLock on stale MVC model save, got %v", err)
	}

	// Create tickets & pivot tags
	t1 := mvcTicket{WorkspaceID: ws.ID, Title: "Upgrade ORM", Priority: 10}
	t2 := mvcTicket{WorkspaceID: ws.ID, Title: "Add Observers", Priority: 20}
	_ = mvc.Model[mvcTicket](app).Create(ctx, &t1)
	_ = mvc.Model[mvcTicket](app).Create(ctx, &t2)

	tagGo := mvcTag{Name: "golang"}
	tagORM := mvcTag{Name: "eloquent"}
	_ = mvc.Model[mvcTag](app).Create(ctx, &tagGo)
	_ = mvc.Model[mvcTag](app).Create(ctx, &tagORM)

	if _, err := mvc.Pivot[mvcWorkspace](app, ws, "Tags").Sync(ctx, []string{tagGo.ID, tagORM.ID}); err != nil {
		t.Fatalf("mvc.Pivot.Sync failed: %v", err)
	}

	loaded, err := mvc.Model[mvcWorkspace](app).
		With("Tickets", "Tags").
		WithCount("Tickets").
		WhereHas("Tickets", func(qb *store.QueryBuilder) {
			qb.WhereEq("priority", "20")
		}).
		FirstOrFail(ctx)
	if err != nil {
		t.Fatalf("mvc.Model FirstOrFail failed: %v", err)
	}
	if loaded.TicketCount != 2 || len(loaded.Tickets) != 2 || len(loaded.Tags) != 2 {
		t.Fatalf("unexpected hydrated workspace: %+v", loaded)
	}
	if loaded.WebhookKey != "whsec_live_987654321" {
		t.Fatalf("expected decrypted WebhookKey, got %q", loaded.WebhookKey)
	}

	// Verify ToMap hides WebhookKey and appends public_url
	m := mvc.ToMap(loaded)
	if _, hasSecret := m["webhook_key"]; hasSecret {
		t.Fatalf("expected webhook_key hidden in mvc.ToMap")
	}
	if m["public_url"] != "https://rawgo.local/w/core-platform" {
		t.Fatalf("expected Appends public_url, got %v", m["public_url"])
	}

	mu.Lock()
	gotEvents := strings.Join(busEvents, ",")
	mu.Unlock()
	for _, wantEv := range []string{
		"eloquent.mvc_workspaces.saving",
		"eloquent.mvc_workspaces.creating",
		"eloquent.mvc_workspaces.created",
		"eloquent.mvc_workspaces.updating",
		"eloquent.mvc_workspaces.updated",
		"eloquent.mvc_workspaces.saved",
		"eloquent.mvc_workspaces.retrieved",
	} {
		if !strings.Contains(gotEvents, wantEv) {
			t.Fatalf("expected MVC Event Bus to receive %q, got %s", wantEv, gotEvents)
		}
	}
}
