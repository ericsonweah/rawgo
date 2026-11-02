package mvc_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"rawgo.local/mvc"
	"rawgo.local/mvc/testkit"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/queue"
	"rawgo.local/primitives/security"
	"rawgo.local/primitives/store"
)

func TestMVCCompositionReusableOperationsAndInstanceIsolation(t *testing.T) {
	ctx := context.Background()

	// Verify all 15 standalone primitives are inventoried
	if len(mvc.IntegratedPrimitives()) != 15 {
		t.Fatalf("IntegratedPrimitives count = %d, want 15", len(mvc.IntegratedPrimitives()))
	}

	newIsolatedApp := func(name string) *mvc.App {
		cfg, _ := config.Load(config.WithMap(map[string]string{
			"APP_NAME":   name,
			"APP_SECRET": "isolated-secret-key-for-" + name,
			"DATA_DIR":   t.TempDir(),
		}))
		app, err := mvc.New(mvc.Options{
			Config: cfg,
			PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
				return &security.Principal{ID: userID, Username: "alice", Roles: []string{"admin"}}, nil
			},
		})
		if err != nil {
			t.Fatalf("mvc.New(%s): %v", name, err)
		}
		err = app.RegisterMigrations(store.Migration{
			Version: 1,
			Name:    "create_items",
			Up: func(tx *store.Tx) error {
				return tx.CreateTable(store.TableSchema{
					Name:    "items",
					Columns: []store.ColumnDef{{Name: "title", Required: true}},
				})
			},
		})
		if err != nil {
			t.Fatalf("RegisterMigrations: %v", err)
		}

		// Register a single shared business operation reusable from HTTP, CLI, and Queue
		app.RegisterOperation("item.create", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
			id := input["id"].(string)
			title := input["title"].(string)
			var created store.Record
			err := a.DB.WithTx(ctx, func(tx *store.Tx) error {
				var ierr error
				created, ierr = tx.Insert("items", store.Record{"id": id, "title": title})
				return ierr
			})
			return created, err
		})

		app.Queue.Register("job.create_item", func(ctx context.Context, job queue.Job) error {
			_, err := app.ExecuteOperation(ctx, "item.create", map[string]any{
				"id":    job.Payload["id"],
				"title": job.Payload["title"],
			})
			return err
		})

		app.Router.Get("/form", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<form><input type="hidden" name="_csrf" value="` + security.CSRFTokenFromContext(r.Context()) + `"></form>`))
		})
		app.Router.Post("/items", func(w http.ResponseWriter, r *http.Request) {
			_, err := app.ExecuteOperation(r.Context(), "item.create", map[string]any{
				"id":    r.FormValue("id"),
				"title": r.FormValue("title"),
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
		})

		if err := app.Start(ctx); err != nil {
			t.Fatalf("Start(%s): %v", name, err)
		}
		return app
	}

	appA := newIsolatedApp("AppA")
	appB := newIsolatedApp("AppB")
	defer appA.Shutdown(ctx)
	defer appB.Shutdown(ctx)

	// 1. Invoke shared business operation via HTTP controller on AppA
	clientA := testkit.NewClient(t, appA)
	clientA.Get("/form")
	res := clientA.PostForm("/items", url.Values{"id": {"item-http"}, "title": {"Created via HTTP"}}, true)
	if res.Code != http.StatusCreated {
		t.Fatalf("HTTP POST /items code=%d body=%s", res.Code, res.Body)
	}

	// 2. Invoke the exact same business operation via CLI/direct call on AppA
	if _, err := appA.ExecuteOperation(ctx, "item.create", map[string]any{"id": "item-cli", "title": "Created via CLI"}); err != nil {
		t.Fatalf("ExecuteOperation CLI: %v", err)
	}

	// 3. Invoke the exact same business operation via Background Job on AppA
	if _, err := appA.Queue.Enqueue(ctx, queue.Job{
		Type:    "job.create_item",
		Payload: map[string]string{"id": "item-job", "title": "Created via Queue"},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	_, _ = appA.Queue.ProcessNext(ctx)

	// Verify AppA has all 3 items while AppB has 0 items (complete instance isolation)
	_ = appA.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		count, _ := tx.Count("items", nil)
		if count != 3 {
			t.Errorf("AppA items count = %d, want 3", count)
		}
		return nil
	})
	_ = appB.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		count, _ := tx.Count("items", nil)
		if count != 0 {
			t.Errorf("AppB items count = %d, want 0 (instance isolation violated)", count)
		}
		return nil
	})

	// Verify healthz endpoint
	healthRes := clientA.Get("/healthz")
	if healthRes.Code != http.StatusOK || !strings.Contains(healthRes.Body, `"status":"ok"`) {
		t.Errorf("healthz code=%d body=%s", healthRes.Code, healthRes.Body)
	}
}
