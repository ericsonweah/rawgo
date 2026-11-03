package mvc_test

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/mvc/testkit"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/live"
	"rawgo.local/primitives/observe"
	"rawgo.local/primitives/queue"
	"rawgo.local/primitives/sdspa"
	"rawgo.local/primitives/security"
	"rawgo.local/primitives/session"
	"rawgo.local/primitives/store"
)

func TestMVCCompositionReusableOperationsAndInstanceIsolation(t *testing.T) {
	ctx := context.Background()

	// Verify all 17 standalone primitives are inventoried
	if len(mvc.IntegratedPrimitives()) != 17 {
		t.Fatalf("IntegratedPrimitives count = %d, want 17", len(mvc.IntegratedPrimitives()))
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

type mvcLiveCounter struct {
	live.ComponentBase `live:"-"`
	Count              int `live:"count"`
}

func (c *mvcLiveCounter) Name() string { return "mvc-counter" }

func (c *mvcLiveCounter) Increment() { c.Count++ }

func (c *mvcLiveCounter) Render(_ context.Context) (live.HTML, error) {
	return live.RenderTemplate("mvc-counter", `<section><span data-count>{{.Count}}</span><form method="POST" action="/_live/action" live:submit="Increment">{{.FallbackInputs "Increment" "/counter"}}<button type="submit">+1</button></form></section>`, c)
}

func TestMVCLiveEngineIntegration(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MVCLiveApp",
		"APP_SECRET": "mvc-live-integration-secret-key-32b",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	app.RegisterLiveComponent("mvc-counter", func() live.Component { return &mvcLiveCounter{} })
	app.Router.Get("/counter", func(w http.ResponseWriter, r *http.Request) {
		mounted, err := app.LiveEngine.Mount(r.Context(), w, r, "mvc-counter", "ctr-1", nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live.WriteStandalonePage(w, r, app.LiveEngine, "MVC Counter", mounted.HTML, http.StatusOK)
	})

	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	client := testkit.NewClient(t, app)
	page := client.Get("/counter")
	if page.Code != http.StatusOK || !strings.Contains(page.Body, `data-count>0</span>`) {
		t.Fatalf("GET /counter code=%d body=%s", page.Code, page.Body)
	}

	// Verify embedded vanilla JS asset is served directly from /_live/client.js
	jsRes := client.Get("/_live/client.js")
	if jsRes.Code != http.StatusOK || !strings.Contains(jsRes.Body, "RawGoLive") {
		t.Fatalf("GET /_live/client.js code=%d", jsRes.Code)
	}

	// Extract _live_snapshot from rendered form and submit non-JS fallback POST through MVC's full CSRF + Session stack
	snapIdx := strings.Index(page.Body, `name="_live_snapshot" value="`)
	if snapIdx < 0 {
		t.Fatalf("missing _live_snapshot in rendered page: %s", page.Body)
	}
	sub := page.Body[snapIdx+len(`name="_live_snapshot" value="`):]
	snapVal := sub[:strings.IndexByte(sub, '"')]

	postRes := client.PostForm("/_live/action", url.Values{
		"_live_component": {"mvc-counter"},
		"_live_id":        {"ctr-1"},
		"_live_action":    {"Increment"},
		"_live_snapshot":  {snapVal},
	}, true)
	if postRes.Code != http.StatusOK || !strings.Contains(postRes.Body, `data-count>1</span>`) {
		t.Fatalf("POST /_live/action code=%d body=%s", postRes.Code, postRes.Body)
	}

	// Verify telemetry events reached app.Events
	if len(app.Events.RecentByPattern("live.mounted", 5)) == 0 {
		t.Fatalf("expected live.mounted telemetry event in MVC Event Bus")
	}
	if len(app.Events.RecentByPattern("live.action", 5)) == 0 {
		t.Fatalf("expected live.action telemetry event in MVC Event Bus")
	}
}

func TestMVCSDSPAIntegration(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MVCSDSPAApp",
		"APP_SECRET": "mvc-sdspa-integration-secret-key-32",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "dana", Roles: []string{"member"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	shellNoise := strings.Repeat("<span>persistent-mvc-shell-chrome </span>", 25)
	app.Router.Get("/projects", func(w http.ResponseWriter, r *http.Request) {
		_ = app.SDSPA.RenderPage(w, r, sdspa.Page{
			Title:  "Projects — MVC SDSPA",
			Layout: "mvc-shell",
			ShellFunc: func(outlets map[string]template.HTML, headTags template.HTML) (string, error) {
				return `<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="mvc-shell"><head><meta charset="utf-8"><title>Projects — MVC SDSPA</title>` +
					string(headTags) + `<input type="hidden" name="_csrf" value="` + security.CSRFTokenFromContext(r.Context()) + `"></head><body><header>` + shellNoise + `</header><main data-sdspa-outlet="main">` +
					string(outlets["main"]) + `</main></body></html>`, nil
			},
			Outlets: map[string]string{
				"main": `<section><h1>Active Projects</h1><p>Zero-dependency SDSPA in MVC</p></section>`,
			},
		})
	})
	app.Router.Get("/reports", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="mvc-shell"><head><title>Reports — MVC SDSPA</title></head><body><header>` +
			shellNoise + `</header><main data-sdspa-outlet="main"><h1>Quarterly Reports</h1></main></body></html>`))
	})
	app.Router.Post("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Regenerate(r.Context())
			sess.SetUserID("u-42")
		}
		sdspa.Redirect(w, r, "/projects", http.StatusSeeOther)
	})

	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	client := testkit.NewClient(t, app)
	doWithHeaders := func(method, path string, hdrs map[string]string) testkit.Response {
		req := httptest.NewRequest(method, path, nil)
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		return client.Do(req)
	}

	// 1. Serve embedded SDSPA client.js & client.css via /_sdspa
	jsRes := client.Get("/_sdspa/client.js")
	if jsRes.Code != http.StatusOK || !strings.Contains(jsRes.Body, "RawGoSDSPA") {
		t.Fatalf("GET /_sdspa/client.js code=%d", jsRes.Code)
	}
	cssRes := client.Get("/_sdspa/client.css")
	if cssRes.Code != http.StatusOK || !strings.Contains(cssRes.Body, "sdspa-progress") {
		t.Fatalf("GET /_sdspa/client.css code=%d", cssRes.Code)
	}

	// 2. Full-page baseline GET /projects (guest epoch)
	fullRes := client.Get("/projects")
	if fullRes.Code != http.StatusOK || !strings.Contains(fullRes.Body, shellNoise) {
		t.Fatalf("GET /projects full baseline failed: code=%d", fullRes.Code)
	}
	if fullRes.Headers.Get(sdspa.HeaderSessionEpoch) != "guest" {
		t.Fatalf("expected guest session epoch, got %q", fullRes.Headers.Get(sdspa.HeaderSessionEpoch))
	}

	// 3. Automatic HTML5 outlet extraction via mvc's global sdspaEngine.Wrap middleware on GET /reports
	spaHeaders := map[string]string{
		sdspa.HeaderSPA:     "1",
		sdspa.HeaderLayout:  "mvc-shell",
		sdspa.HeaderOutlets: "main",
		sdspa.HeaderVersion: app.SDSPA.Version(),
	}
	spaRes := doWithHeaders(http.MethodGet, "/reports", spaHeaders)
	if spaRes.Code != http.StatusOK || spaRes.Headers.Get(sdspa.HeaderExtracted) != "1" {
		t.Fatalf("SPA GET /reports code=%d partial=%q", spaRes.Code, spaRes.Headers.Get(sdspa.HeaderExtracted))
	}
	if strings.Contains(spaRes.Body, shellNoise) || !strings.Contains(spaRes.Body, "Quarterly Reports") {
		t.Fatalf("expected outer shell stripped and main outlet preserved: %s", spaRes.Body)
	}

	// 4. Cross-site Fetch Metadata rejection
	crossRes := doWithHeaders(http.MethodGet, "/reports", map[string]string{
		sdspa.HeaderSPA:  "1",
		"Sec-Fetch-Site": "cross-site",
	})
	if crossRes.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-site SDSPA subrequest, got %d", crossRes.Code)
	}

	// 5. Login session transition updates X-RawGo-SPA-Epoch to user:u-42 and enforces CacheNoStore!
	loginRes := client.PostForm("/auth/login", url.Values{}, true)
	if loginRes.Code != http.StatusSeeOther {
		t.Fatalf("POST /auth/login code=%d body=%s", loginRes.Code, loginRes.Body)
	}
	authSpa := doWithHeaders(http.MethodGet, "/projects", spaHeaders)
	if authSpa.Headers.Get(sdspa.HeaderSessionEpoch) != "user:u-42" {
		t.Fatalf("expected X-RawGo-SPA-Epoch=user:u-42 after login, got %q", authSpa.Headers.Get(sdspa.HeaderSessionEpoch))
	}
	if authSpa.Headers.Get(sdspa.HeaderCache) != string(sdspa.CacheNoStore) {
		t.Fatalf("expected authenticated SDSPA response to enforce X-RawGo-SPA-Cache=no-store, got %q", authSpa.Headers.Get(sdspa.HeaderCache))
	}

	// 6. Unauthorized SSE user topic subscription rejected with 403 Forbidden
	unauthSSE := client.Get("/_sdspa/events?topics=user:u-99")
	if unauthSSE.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign SSE topic user:u-99, got %d", unauthSSE.Code)
	}

	// 7. Verify sdspa.navigation telemetry reached app.Events
	if len(app.Events.RecentByPattern("sdspa.navigation", 5)) == 0 {
		t.Fatalf("expected sdspa.navigation telemetry event in MVC Event Bus")
	}
}



