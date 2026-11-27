package mvc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dotenv"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestMVCCompositionReusableOperationsAndInstanceIsolation(t *testing.T) {
	ctx := context.Background()

	// Verify all standalone primitives are inventoried
	if len(mvc.IntegratedPrimitives()) < 42 {
		t.Fatalf("IntegratedPrimitives count = %d, want >= 42", len(mvc.IntegratedPrimitives()))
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

	// Verify AppA has all 3 items (waiting briefly if background worker claimed item-job) while AppB has 0 items
	var gotCount int
	for i := 0; i < 30; i++ {
		_ = appA.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			gotCount, _ = tx.Count("items", nil)
			return nil
		})
		if gotCount == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if gotCount != 3 {
		t.Errorf("AppA items count = %d, want 3", gotCount)
	}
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
	var (
		obsMu          sync.Mutex
		observedEvents []string
	)
	app.Events.Subscribe("*", func(ctx context.Context, ev event.Event) error {
		obsMu.Lock()
		observedEvents = append(observedEvents, ev.Name)
		obsMu.Unlock()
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

	obsMu.Lock()
	abortedSnap := append([]string(nil), observedEvents...)
	obsMu.Unlock()
	for _, name := range abortedSnap {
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
	obsMu.Lock()
	joined := strings.Join(observedEvents, ",")
	obsMu.Unlock()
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

func TestMVCPolymorphicRouterAndResourceIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "mvc-polymorphic-router-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Register Laravel-style MVC APIResource using built-in "api" MiddlewareGroup and "auth" AliasMiddleware
	api := app.Router.Group("/api/v1").WithMiddleware("api", "auth").NamePrefix("v1.")
	api.APIResource("deployments", router.APIResourceFuncs{
		IndexFunc: func(w http.ResponseWriter, _ *http.Request) {
			_ = router.JSON(w, http.StatusOK, []string{"dep-1", "dep-2"})
		},
		ShowFunc: func(w http.ResponseWriter, r *http.Request) {
			id, err := router.ParamInt(r, "deployment")
			if err != nil {
				_ = router.WriteProblem(w, r, router.ProblemDetails{Status: http.StatusBadRequest, Detail: err.Error()})
				return
			}
			_ = router.JSON(w, http.StatusOK, map[string]any{"id": id})
		},
	}, router.ResourceOptions{
		Where: map[string]string{"deployment": "^[0-9]+$"},
	})

	// 2. Wire MessageDispatcher and CommandDispatcher via rawgo-routes public APIs
	var wsGot, cmdGot, probeGot string
	app.MessageDispatcher.Handle("deploy.:action", func(ctx context.Context, _ map[string]any) error {
		wsGot = router.DispatchParam(ctx, "action")
		return nil
	})
	app.CommandDispatcher.Handle("DEPLOY :env", func(ctx context.Context, _ map[string]any) error {
		cmdGot = router.DispatchParam(ctx, "env")
		return nil
	})
	app.CommandDispatcher.Handle("PROBE :region", func(ctx context.Context, _ map[string]any) error {
		probeGot = router.DispatchParam(ctx, "region")
		return nil
	})

	// Unauthenticated HTTP request redirected/rejected by "auth" alias middleware
	client := testkit.NewClient(t, app)
	unauth := client.Get("/api/v1/deployments/42")
	if unauth.Code != http.StatusSeeOther && unauth.Code != http.StatusFound && unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauth redirect/401 on auth-aliased resource, got %d", unauth.Code)
	}

	// Authenticated Bearer token request succeeds and enforces numeric constraint
	tok, err := app.TokenSigner.Sign("u-admin", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/deployments/42", nil)
	reqOK.Header.Set("Authorization", "Bearer "+tok)
	recOK := httptest.NewRecorder()
	app.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), `"id":42`) {
		t.Fatalf("authed APIResource Show = %d %s", recOK.Code, recOK.Body.String())
	}

	// Non-numeric :deployment misses constrained route -> 404
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/deployments/not-num", nil)
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	recBad := httptest.NewRecorder()
	app.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusNotFound {
		t.Fatalf("non-numeric constrained resource got %d, want 404", recBad.Code)
	}

	// Verify reverse URL generation from MVC view helper / Router.URL
	u, err := app.Router.URL("v1.deployments.show", "deployment", "42")
	if err != nil || u != "/api/v1/deployments/42" {
		t.Fatalf("Router.URL = %q err=%v", u, err)
	}

	// Verify MessageDispatcher and CommandDispatcher wired on mvc.App
	ctx := context.Background()
	if err := app.MessageDispatcher.Dispatch(ctx, "deploy.promote", map[string]any{}); err != nil {
		t.Fatalf("MessageDispatcher.Dispatch: %v", err)
	}
	if err := app.CommandDispatcher.Dispatch(ctx, "DEPLOY production", map[string]any{}); err != nil {
		t.Fatalf("CommandDispatcher.Dispatch DEPLOY: %v", err)
	}
	if err := app.CommandDispatcher.Dispatch(ctx, "PROBE us-west-2", map[string]any{}); err != nil {
		t.Fatalf("CommandDispatcher.Dispatch PROBE: %v", err)
	}
	if wsGot != "promote" || cmdGot != "production" || probeGot != "us-west-2" {
		t.Fatalf("dispatcher mismatch: ws=%q cmd=%q probe=%q", wsGot, cmdGot, probeGot)
	}
}

func TestMVCRedisPrimitiveCompositionCacheCoherenceAndSessionStore(t *testing.T) {
	ctx := context.Background()
	mini, err := redis.NewMiniServer(redis.MiniServerOptions{
		Username: "mvc-svc",
		Password: "mvc-redis-secret-value",
	})
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer func() { _ = mini.Close() }()

	sharedSecret := "mvc-distributed-redis-secret-32b"
	var redisEventsA atomic.Int64

	newNode := func(nodeName string) *mvc.App {
		cfg, _ := config.Load(config.WithMap(map[string]string{
			"APP_NAME":   nodeName,
			"APP_SECRET": sharedSecret,
			"DATA_DIR":   t.TempDir(),
		}))
		app, err := mvc.New(mvc.Options{
			Config: cfg,
			RedisOptions: &redis.Options{
				Addr:         mini.Addr(),
				Username:     "mvc-svc",
				Password:     "mvc-redis-secret-value",
				MaxConns:     8,
				MinIdleConns: 1,
			},
			EnableRedisCacheTier:    true,
			EnableRedisSessionStore: true,
		})
		if err != nil {
			t.Fatalf("mvc.New(%s): %v", nodeName, err)
		}
		app.Router.Post("/cart/set", func(w http.ResponseWriter, r *http.Request) {
			sess := session.FromContext(r.Context())
			if sess == nil {
				http.Error(w, "missing session", http.StatusInternalServerError)
				return
			}
			sess.Set("sku", r.FormValue("sku"))
			w.WriteHeader(http.StatusNoContent)
		})
		app.Router.Get("/cart/get", func(w http.ResponseWriter, r *http.Request) {
			sess := session.FromContext(r.Context())
			if sess == nil {
				http.Error(w, "missing session", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(sess.Get("sku")))
		})
		app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(security.CSRFTokenFromContext(r.Context())))
		})
		return app
	}

	appA := newNode("mvc-node-a")
	appB := newNode("mvc-node-b")
	appA.Events.Subscribe("redis.command.executed", func(_ context.Context, _ event.Event) error {
		redisEventsA.Add(1)
		return nil
	})

	if err := appA.Start(ctx); err != nil {
		t.Fatalf("appA.Start: %v", err)
	}
	defer func() { _ = appA.Shutdown(ctx) }()
	if err := appB.Start(ctx); err != nil {
		t.Fatalf("appB.Start: %v", err)
	}
	defer func() { _ = appB.Shutdown(ctx) }()

	// 1. Verify /healthz reports redis_pool healthy via rawgo-redis HealthCheck
	clientA := testkit.NewClient(t, appA)
	healthRes := clientA.Get("/healthz")
	if healthRes.Code != http.StatusOK || !strings.Contains(healthRes.Body, `"redis_pool"`) {
		t.Fatalf("/healthz = %d %s", healthRes.Code, healthRes.Body)
	}

	// 2. Verify L1 -> L2 promotion and wire Pub/Sub tag invalidation coherence across appA and appB
	if err := appA.Cache.Set(ctx, "product:77", "Titanium Server", time.Minute, "catalog"); err != nil {
		t.Fatalf("appA.Cache.Set: %v", err)
	}
	gotB, foundB, err := appB.Cache.Get(ctx, "product:77")
	if err != nil || !foundB || gotB != "Titanium Server" {
		t.Fatalf("appB L2 promotion failed: got=%v found=%v err=%v", gotB, foundB, err)
	}
	if appB.Cache.Stats().L2Promotions < 1 {
		t.Fatalf("expected L2Promotions >= 1 on appB, got %+v", appB.Cache.Stats())
	}

	// Tag invalidation on appA evicts L2 and broadcasts wire Pub/Sub invalidation to appB's L1
	if _, err := appA.Cache.InvalidateTag(ctx, "catalog"); err != nil {
		t.Fatalf("appA.Cache.InvalidateTag: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if appB.Cache.Stats().CoherentEvicts >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if appB.Cache.Stats().CoherentEvicts < 1 {
		t.Fatalf("expected wire Pub/Sub CoherentEvicts >= 1 on appB, got %+v", appB.Cache.Stats())
	}
	if _, stillThere, _ := appB.Cache.Get(ctx, "product:77"); stillThere {
		t.Fatalf("product:77 remained cached after cross-node InvalidateTag")
	}

	// 3. Verify distributed HTTP session persistence across appA and appB via RedisSessionBackend
	recCSRF := httptest.NewRecorder()
	appA.ServeHTTP(recCSRF, httptest.NewRequest(http.MethodGet, "/csrf", nil))
	csrfToken := strings.TrimSpace(recCSRF.Body.String())
	cookieMap := make(map[string]*http.Cookie)
	for _, ck := range recCSRF.Result().Cookies() {
		cookieMap[ck.Name] = ck
	}

	form := url.Values{"sku": {"SKU-REDIS-900"}, "_csrf": {csrfToken}}
	reqSet := httptest.NewRequest(http.MethodPost, "/cart/set", strings.NewReader(form.Encode()))
	reqSet.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, ck := range cookieMap {
		reqSet.AddCookie(ck)
	}
	recSet := httptest.NewRecorder()
	appA.ServeHTTP(recSet, reqSet)
	if recSet.Code != http.StatusNoContent {
		t.Fatalf("POST /cart/set on appA = %d %s", recSet.Code, recSet.Body.String())
	}
	for _, ck := range recSet.Result().Cookies() {
		cookieMap[ck.Name] = ck
	}

	// Read session from completely separate appB instance sharing only Redis + APP_SECRET
	reqGetB := httptest.NewRequest(http.MethodGet, "/cart/get", nil)
	for _, ck := range cookieMap {
		reqGetB.AddCookie(ck)
	}
	recGetB := httptest.NewRecorder()
	appB.ServeHTTP(recGetB, reqGetB)
	if recGetB.Code != http.StatusOK || recGetB.Body.String() != "SKU-REDIS-900" {
		t.Fatalf("GET /cart/get on appB = %d %q, want SKU-REDIS-900", recGetB.Code, recGetB.Body.String())
	}

	// 4. Verify Redis telemetry flowed into MVC Events & Metrics
	if redisEventsA.Load() == 0 {
		t.Fatalf("expected redis.command.executed events on appA.Events")
	}
}

func BenchmarkBaselineLegacyCacheRESPClientGet(b *testing.B) {
	ctx := context.Background()
	mini, err := redis.NewMiniServer(redis.MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = mini.Close() }()

	legacy := cache.NewRESPClient(mini.Addr(), "", 2*time.Second)
	if err := legacy.Set(ctx, "bench:key", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 0); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok, err := legacy.Get(ctx, "bench:key"); err != nil || !ok {
			b.Fatalf("legacy.Get: ok=%v err=%v", ok, err)
		}
	}
}

func BenchmarkRawGoRedisClientPooledGet(b *testing.B) {
	ctx := context.Background()
	mini, err := redis.NewMiniServer(redis.MiniServerOptions{})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = mini.Close() }()

	rc := redis.NewClient(redis.Options{Addr: mini.Addr(), MaxConns: 16, MinIdleConns: 4})
	defer func() { _ = rc.Close() }()
	if err := rc.Set(ctx, "bench:key", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", 0); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok, err := rc.GetFound(ctx, "bench:key"); err != nil || !ok {
			b.Fatalf("rc.GetFound: ok=%v err=%v", ok, err)
		}
	}
}

func TestMVCCacheCompositionEncryptedFileL2AndHTTPMiddleware(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	newMVCApp := func() (*mvc.App, *atomic.Int64) {
		cfg := config.New()
		cfg.Set("APP_SECRET", "mvc-cache-integration-secret-key-2026")
		cfg.Set("DATA_DIR", dataDir)

		app, err := mvc.New(mvc.Options{
			Config:                    cfg,
			EnablePersistentFileCache: true,
			CacheOptions: &cache.Options{
				MaxCapacity:            1024,
				Policy:                 cache.PolicyClockTinyLFU,
				RejectColdAdmissions:   true,
				CompressThresholdBytes: 64,
			},
		})
		if err != nil {
			t.Fatalf("mvc.New: %v", err)
		}
		var cacheEvents atomic.Int64
		app.Events.Subscribe("cache.*", func(_ context.Context, _ event.Event) error {
			cacheEvents.Add(1)
			return nil
		})
		var gen atomic.Int32
		app.Router.Get("/api/public-summary", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"summary":"ok","gen":` + fmt.Sprint(gen.Add(1)) + `}`))
		}, app.CacheMiddleware(cache.HTTPCacheOptions{
			TTL:  time.Minute,
			Tags: []string{"public-summary"},
		}))
		if err := app.Start(ctx); err != nil {
			t.Fatalf("app.Start: %v", err)
		}
		return app, &cacheEvents
	}

	app1, events1 := newMVCApp()

	// 1. /healthz includes the "cache" probe
	recHealth := httptest.NewRecorder()
	app1.ServeHTTP(recHealth, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recHealth.Code != http.StatusOK || !strings.Contains(recHealth.Body.String(), `"cache"`) {
		t.Fatalf("/healthz = %d %s", recHealth.Code, recHealth.Body.String())
	}

	// 2. MVC CacheMiddleware MISS -> HIT -> 304 Not Modified -> Auth BYPASS -> Tag Invalidation
	recMiss := httptest.NewRecorder()
	app1.ServeHTTP(recMiss, httptest.NewRequest(http.MethodGet, "/api/public-summary", nil))
	if recMiss.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("expected MISS, got %q", recMiss.Header().Get("X-RawGo-Cache"))
	}
	etag := recMiss.Header().Get("ETag")

	recHit := httptest.NewRecorder()
	app1.ServeHTTP(recHit, httptest.NewRequest(http.MethodGet, "/api/public-summary", nil))
	if recHit.Header().Get("X-RawGo-Cache") != "HIT" || !strings.Contains(recHit.Body.String(), `"gen":1`) {
		t.Fatalf("expected HIT gen:1, got %q %s", recHit.Header().Get("X-RawGo-Cache"), recHit.Body.String())
	}

	req304 := httptest.NewRequest(http.MethodGet, "/api/public-summary", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	app1.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", rec304.Code)
	}

	reqAuth := httptest.NewRequest(http.MethodGet, "/api/public-summary", nil)
	reqAuth.Header.Set("Authorization", "Bearer fake-token")
	recAuth := httptest.NewRecorder()
	app1.ServeHTTP(recAuth, reqAuth)
	if recAuth.Header().Get("X-RawGo-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS on Authorization request, got %q", recAuth.Header().Get("X-RawGo-Cache"))
	}

	_, _ = app1.Cache.InvalidateTag(ctx, "public-summary")
	recAfterInv := httptest.NewRecorder()
	app1.ServeHTTP(recAfterInv, httptest.NewRequest(http.MethodGet, "/api/public-summary", nil))
	if !strings.Contains(recAfterInv.Body.String(), `"gen":3`) {
		t.Fatalf("expected fresh generation 3 after InvalidateTag, got %s", recAfterInv.Body.String())
	}
	if events1.Load() == 0 {
		t.Fatal("expected cache.* telemetry events on app1.Events")
	}

	// 3. Persist encrypted entry in FileBackend L2 across full MVC App shutdown & restart
	_ = app1.Cache.Set(ctx, "mvc:persisted:secret", "confidential-mvc-payload", 5*time.Minute)
	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	app2, _ := newMVCApp()
	defer func() { _ = app2.Shutdown(ctx) }()

	val, ok, err := app2.Cache.Get(ctx, "mvc:persisted:secret")
	if err != nil || !ok || val != "confidential-mvc-payload" {
		t.Fatalf("app2 encrypted FileBackend L2 promotion = %v, ok=%v, err=%v", val, ok, err)
	}
}

func TestMVCDotEnvLayeredCompositionExampleValidationAndIsolation(t *testing.T) {
	ctx := context.Background()
	envDir := t.TempDir()
	dataDir := t.TempDir()

	const appSecret = "mvc-dotenv-super-secret-signing-key-2026"
	writeEnv := func(name, content string, perm os.FileMode) {
		t.Helper()
		p := filepath.Join(envDir, name)
		if err := os.WriteFile(p, []byte(content), perm); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, perm)
	}

	writeEnv(".env.example", strings.Join([]string{
		"# @required",
		"APP_NAME=ExampleMVC",
		"APP_ENV=development",
		"# @required",
		"APP_SECRET=<replace-with-16-plus-chars>",
		"HTTP_PORT=8080",
		"HTTP_ADDR=127.0.0.1:8080",
		"OPTIONAL_TAG=",
	}, "\n")+"\n", 0o600)

	writeEnv(".env", strings.Join([]string{
		"APP_NAME=BaseMVCApp",
		"APP_ENV=development",
		"APP_SECRET=" + appSecret,
		"HTTP_PORT=8080",
		"HTTP_ADDR=127.0.0.1:${HTTP_PORT}",
		"OPTIONAL_TAG=",
	}, "\n")+"\n", 0o600)

	writeEnv(".env.development", "APP_NAME=DevMVCApp\n", 0o600)
	writeEnv(".env.local", "HTTP_PORT=9191\n", 0o644) // 0644 emits DiagInsecurePermissions warning

	var logBuf bytes.Buffer
	app, err := mvc.New(mvc.Options{
		DotEnvDir:         envDir,
		DotEnvExampleFile: filepath.Join(envDir, ".env.example"),
		DataDir:           dataDir,
		LogWriter:         &logBuf,
	})
	if err != nil {
		t.Fatalf("mvc.New with DotEnvDir failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Verify layered + cross-file interpolated values flowed cleanly into app.DotEnv and app.Config
	if got := app.Config.String("APP_NAME", ""); got != "DevMVCApp" {
		t.Fatalf("APP_NAME = %q, want DevMVCApp", got)
	}
	if got := app.Config.String("HTTP_ADDR", ""); got != "127.0.0.1:9191" {
		t.Fatalf("HTTP_ADDR = %q, want 127.0.0.1:9191", got)
	}

	// Verify app.DotEnv retains absent vs empty vs overridden provenance via public API
	if app.DotEnv == nil {
		t.Fatal("expected non-nil app.DotEnv")
	}
	if app.DotEnv.State("OPTIONAL_TAG") != dotenv.StateEmpty {
		t.Errorf("OPTIONAL_TAG state = %s, want empty", app.DotEnv.State("OPTIONAL_TAG"))
	}
	if app.DotEnv.State("UNDECLARED_KEY") != dotenv.StateAbsent {
		t.Errorf("UNDECLARED_KEY state = %s, want absent", app.DotEnv.State("UNDECLARED_KEY"))
	}
	portMeta, ok := app.DotEnv.Lookup("HTTP_PORT")
	if !ok || !portMeta.Overridden {
		t.Errorf("expected HTTP_PORT Overridden=true, got %+v", portMeta)
	}

	// Verify sensitive redaction across both app.Config and app.DotEnv + structured log safety
	snap := app.Config.RedactedSnapshot()
	if snap["APP_SECRET"] != "[REDACTED]" {
		t.Fatalf("APP_SECRET not redacted in Config snapshot: %+v", snap)
	}
	if strings.Contains(logBuf.String(), appSecret) {
		t.Fatalf("SECURITY VIOLATION: MVC log leaked APP_SECRET: %s", logBuf.String())
	}

	// Verify mvc.WithDotEnv adapter composes cleanly with config.Load
	composedCfg, err := config.Load(
		mvc.WithDotEnv(app.DotEnv),
		config.WithMap(map[string]string{"APP_NAME": "ExplicitOverride"}),
	)
	if err != nil {
		t.Fatalf("config.Load(mvc.WithDotEnv) failed: %v", err)
	}
	if composedCfg.String("APP_NAME", "") != "ExplicitOverride" || composedCfg.String("HTTP_ADDR", "") != "127.0.0.1:9191" {
		t.Fatalf("unexpected composedCfg values: %+v", composedCfg.RedactedSnapshot())
	}
}

func BenchmarkDotEnvVsLegacyConfigParseDotEnv(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		if i%5 == 0 {
			fmt.Fprintf(&sb, "QUOTED_KEY_%03d=\"value with \\\"escaped\\\" text %d\"\n", i, i)
		} else {
			fmt.Fprintf(&sb, "PLAIN_KEY_%03d=endpoint_%03d.internal.rawgo.local # inline comment\n", i, i)
		}
	}
	fixture := sb.String()

	b.Run("LegacyConfigParseDotEnv_200Keys", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(fixture)))
		for i := 0; i < b.N; i++ {
			m, err := config.ParseDotEnv(strings.NewReader(fixture))
			if err != nil || len(m) != 200 {
				b.Fatal(err)
			}
		}
	})

	b.Run("RawGoDotEnvParseString_200Keys", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(fixture)))
		for i := 0; i < b.N; i++ {
			m, err := dotenv.ParseString(fixture)
			if err != nil || len(m) != 200 {
				b.Fatal(err)
			}
		}
	})

	b.Run("RawGoDotEnvParseReader_200Keys", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(fixture)))
		for i := 0; i < b.N; i++ {
			m, err := dotenv.Parse(strings.NewReader(fixture))
			if err != nil || len(m) != 200 {
				b.Fatal(err)
			}
		}
	})
}

func TestMVCHTTPInteroperabilityDefaultOverrideCancellationAndCleanup(t *testing.T) {
	ctx := context.Background()

	// 1. Construct MVC App with a customized default (Options.TemplateFuncs & Options.RateLimitPerMin)
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "InteropMVCApp",
		"APP_SECRET": "interop-mvc-secret-key-2026-test",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{
		Config:          cfg,
		RateLimitPerMin: 250,
		TemplateFuncs: template.FuncMap{
			"customBadge": func(label string) string {
				return "[CUSTOM:" + strings.ToUpper(strings.TrimSpace(label)) + "]"
			},
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	if err := app.Views.RegisterPage("interop/badge", `{{-- Blade --}}<div>{{ customBadge($Data) }}</div>`); err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}

	// 2. Direction A: Register ordinary Go http.Handler and standard func(http.Handler) http.Handler middleware in MVC
	var traceOrder []string
	groupMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			traceOrder = append(traceOrder, "group-mw")
			w.Header().Set("X-Group-MW", "applied")
			next.ServeHTTP(w, r)
		})
	}
	routeMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			traceOrder = append(traceOrder, "route-mw")
			w.Header().Set("X-Route-MW", "applied")
			next.ServeHTTP(w, r)
		})
	}
	stdHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceOrder = append(traceOrder, "handler")
		app.RenderView(w, r, http.StatusOK, "interop/badge", "Interop", "ops-ready", nil, nil)
	})

	grp := app.Router.Group("/std", groupMW)
	grp.Handle(http.MethodGet, "/badge", stdHandler, routeMW).Name("std.badge")

	if gotURL, err := app.Router.URL("std.badge"); err != nil || gotURL != "/std/badge" {
		t.Fatalf("Router.URL(std.badge) = %q, %v; want /std/badge", gotURL, err)
	}

	// 3. Direction B: Mount MVC (app implements http.Handler) inside an existing net/http ServeMux alongside an ordinary handler
	rootMux := http.NewServeMux()
	rootMux.HandleFunc("/native-go/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Native-Mux", "true")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("native-net-http-ok"))
	})
	rootMux.Handle("/mvc/", http.StripPrefix("/mvc", app))

	reqNative := httptest.NewRequest(http.MethodGet, "/native-go/health", nil)
	recNative := httptest.NewRecorder()
	rootMux.ServeHTTP(recNative, reqNative)
	if recNative.Code != http.StatusOK || recNative.Body.String() != "native-net-http-ok" {
		t.Fatalf("native mux handler = %d %q", recNative.Code, recNative.Body.String())
	}

	reqMVC := httptest.NewRequest(http.MethodGet, "/mvc/std/badge", nil)
	recMVC := httptest.NewRecorder()
	rootMux.ServeHTTP(recMVC, reqMVC)
	if recMVC.Code != http.StatusOK || !strings.Contains(recMVC.Body.String(), "[CUSTOM:OPS-READY]") {
		t.Fatalf("mounted MVC handler = %d %q", recMVC.Code, recMVC.Body.String())
	}
	if recMVC.Header().Get("X-Group-MW") != "applied" || recMVC.Header().Get("X-Route-MW") != "applied" {
		t.Fatalf("expected group and route middleware headers, got %+v", recMVC.Header())
	}
	if strings.Join(traceOrder, "->") != "group-mw->route-mw->handler" {
		t.Fatalf("middleware execution order = %v, want [group-mw route-mw handler]", traceOrder)
	}

	// 4. Context cancellation propagation through HTTP -> ExecuteOperation -> store.DB.WithTx
	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateTable(store.TableSchema{
			Name:    "items",
			Columns: []store.ColumnDef{{Name: "code", Required: true}},
		}); err != nil {
			return err
		}
		_, err := tx.Insert("items", store.Record{"id": "item-1", "code": "INITIAL"})
		return err
	}); err != nil {
		t.Fatalf("seed items: %v", err)
	}
	app.RegisterOperation("item.update_cancellable", func(opCtx context.Context, a *mvc.App, input map[string]any) (any, error) {
		if err := opCtx.Err(); err != nil {
			return nil, err
		}
		return nil, a.DB.WithTx(opCtx, func(tx *store.Tx) error {
			_, err := tx.Update("items", "item-1", map[string]any{"code": "MUTATED"})
			return err
		})
	})
	app.Router.Get("/std/cancellable", func(w http.ResponseWriter, r *http.Request) {
		_, err := app.ExecuteOperation(r.Context(), "item.update_cancellable", nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestTimeout)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel() // pre-cancel request context
	reqCancel := httptest.NewRequest(http.MethodGet, "/std/cancellable", nil).WithContext(cancelCtx)
	recCancel := httptest.NewRecorder()
	app.ServeHTTP(recCancel, reqCancel)
	if recCancel.Code != http.StatusRequestTimeout {
		t.Fatalf("cancelled request status = %d, want 408", recCancel.Code)
	}
	var itemRec store.Record
	_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		var gerr error
		itemRec, gerr = tx.Get("items", "item-1")
		return gerr
	})
	if itemRec.String("code") != "INITIAL" {
		t.Fatalf("cancelled request mutated stored record: got %q, want INITIAL", itemRec.String("code"))
	}

	// 5. Startup-failure resource cleanup: a failing migration during Start(ctx) cleans up opened resources
	failCfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "FailStartMVCApp",
		"APP_SECRET": "fail-start-mvc-secret-key-2026-test",
		"DATA_DIR":   t.TempDir(),
	}))
	failApp, err := mvc.New(mvc.Options{Config: failCfg})
	if err != nil {
		t.Fatalf("mvc.New(failApp): %v", err)
	}
	if err := failApp.RegisterMigrations(store.Migration{
		Version: 1,
		Name:    "broken_migration",
		Up: func(tx *store.Tx) error {
			return errors.New("simulated migration failure")
		},
	}); err != nil {
		t.Fatalf("RegisterMigrations: %v", err)
	}
	startErr := failApp.Start(ctx)
	if startErr == nil || !strings.Contains(startErr.Error(), "simulated migration failure") {
		t.Fatalf("expected simulated migration failure from Start(ctx), got %v", startErr)
	}
	if failApp.IsStarted() {
		t.Fatalf("expected failApp.IsStarted() == false after failed Start")
	}
	if !failApp.IsStopped() {
		t.Fatalf("expected failApp.IsStopped() == true (resources cleaned up) after failed Start")
	}
}

