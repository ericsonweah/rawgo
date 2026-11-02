package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/mvc/testkit"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/observe"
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

func TestFullSystemEventDrivenObservabilityOutboxAndRealTimeBroadcast(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "ObservableApp",
		"APP_SECRET":    "observable-secret-key-12345",
		"DATA_DIR":      t.TempDir(),
		"QUEUE_WORKERS": "0",
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := app.Views.RegisterPage("home", `@if($Title)<h1>{{ $Title }}</h1>@endif`); err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}
	app.Router.Get("/home", func(w http.ResponseWriter, r *http.Request) {
		app.RenderView(w, r, http.StatusOK, "home", "Observable Home", nil, nil, nil)
	})

	// Subscribe to wildcard "*" on app.Events to verify full-system telemetry
	var observedEvents []string
	app.Events.Subscribe("*", func(ctx context.Context, ev event.Event) error {
		observedEvents = append(observedEvents, ev.Name)
		return nil
	})

	// Enable automatic real-time broadcasting for "incident.*"
	app.EnableEventBroadcasting("incident.*")

	// 1. Create table and test Transactional Outbox (PublishAfterCommit) on Rollback vs Commit
	_ = app.Schema().Create(ctx, "incidents", func(bp *store.Blueprint) {
		bp.ID("id")
		bp.String("title").NotNull()
	})

	tc := observe.NewTraceContext()
	tracedCtx := observe.WithTraceContext(ctx, tc)

	// Aborted transaction must NOT publish incident.aborted
	_ = app.DB.WithTx(tracedCtx, func(tx *store.Tx) error {
		_, _ = tx.Insert("incidents", store.Record{"id": "inc-abort", "title": "Should Rollback"})
		app.PublishAfterCommit(tracedCtx, tx, event.Event{
			Name:    "incident.aborted",
			Payload: map[string]string{"id": "inc-abort"},
		})
		return errors.New("simulated rollback")
	})

	for _, name := range observedEvents {
		if name == "incident.aborted" {
			t.Fatal("incident.aborted should never be published when transaction rolls back")
		}
	}

	// Committed transaction MUST publish store.record.inserted, incident.created, and store.tx.committed
	_ = app.DB.WithTx(tracedCtx, func(tx *store.Tx) error {
		_, ierr := tx.Insert("incidents", store.Record{"id": "inc-ok", "title": "Committed Incident"})
		app.PublishAfterCommit(tracedCtx, tx, event.Event{
			Name:           "incident.created",
			BroadcastTopic: "public",
			Payload:        map[string]string{"id": "inc-ok"},
		})
		return ierr
	})

	// 2. Trigger Cache miss, set, and hit + RedisEngine command, lock, and pubsub
	_, _, _ = app.Cache.Get(tracedCtx, "dash:stats")
	_ = app.Cache.Set(tracedCtx, "dash:stats", 42, time.Minute, "stats")
	_, _, _ = app.Cache.Get(tracedCtx, "dash:stats")
	_, _ = app.Cache.InvalidateTag(tracedCtx, "stats")

	_ = app.RedisClient().Set(tracedCtx, "redis:leader", "node-1", time.Minute)
	_, _ = app.Redis.AcquireLock(tracedCtx, "lock:deploy", "tok-1", time.Second)
	_ = app.Redis.ReleaseLock(tracedCtx, "lock:deploy", "tok-1")
	_ = app.Redis.Publish(tracedCtx, "ops:alerts", "deploy-complete")

	// 3. Trigger Queue job enqueue & completion
	app.Queue.Register("digest.send", func(ctx context.Context, job queue.Job) error {
		return nil
	})
	_, _ = app.Queue.Enqueue(tracedCtx, queue.Job{Type: "digest.send"})
	_, _ = app.Queue.ProcessNext(tracedCtx)

	// 4. Trigger View render via HTTP request
	client := testkit.NewClient(t, app)
	homeRes := client.Get("/home")
	if homeRes.Code != http.StatusOK {
		t.Fatalf("GET /home status=%d", homeRes.Code)
	}

	// Verify all subsystem events were captured in the Event Bus Flight Recorder
	joined := strings.Join(observedEvents, ",")
	requiredEvents := []string{
		"store.tx.rolled_back",
		"store.record.inserted",
		"incident.created",
		"store.tx.committed",
		"cache.miss",
		"cache.set",
		"cache.hit",
		"cache.invalidated",
		"redis.command.executed",
		"redis.lock.acquired",
		"redis.lock.released",
		"redis.pubsub.published",
		"queue.job.enqueued",
		"queue.job.completed",
		"view.rendered",
	}
	for _, reqEv := range requiredEvents {
		if !strings.Contains(joined, reqEv) {
			t.Errorf("missing expected system event %q in observed stream: %s", reqEv, joined)
		}
	}

	// Verify W3C TraceID was automatically attached to incident.created in the Flight Recorder
	incEvents := app.Events.RecentByPattern("incident.created", 1)
	if len(incEvents) != 1 || incEvents[0].Event.TraceID != tc.TraceID {
		t.Fatalf("expected W3C TraceID %q on incident.created, got %+v", tc.TraceID, incEvents)
	}

	// Verify Prometheus metrics counters were incremented
	if app.Metrics.Counter("rawgo_events_published_total").Value() < int64(len(requiredEvents)) {
		t.Errorf("expected rawgo_events_published_total >= %d, got %d",
			len(requiredEvents), app.Metrics.Counter("rawgo_events_published_total").Value())
	}
}

