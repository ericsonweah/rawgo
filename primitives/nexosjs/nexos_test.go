package nexosjs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestContractSafeDataHeadAndSanitization(t *testing.T) {
	limits := DefaultRenderLimits()

	// Deterministic sorted keys and valid data
	norm, err := SafeData(map[string]any{"z": 1, "a": "hello", "nested": []any{true, 3.5}}, limits)
	if err != nil {
		t.Fatalf("SafeData failed: %v", err)
	}
	stable, err := StableJSON(norm)
	if err != nil {
		t.Fatalf("StableJSON failed: %v", err)
	}
	if stable != `{"a":"hello","nested":[true,3.5],"z":1}` {
		t.Fatalf("unexpected StableJSON: %s", stable)
	}

	// Reject forbidden keys (__proto__, constructor, prototype)
	for _, badKey := range []string{"__proto__", "constructor", "prototype"} {
		_, err := SafeData(map[string]any{badKey: "polluted"}, limits)
		if ErrorCode(err, "") != "NEXOS_STATE_FORBIDDEN_KEY" {
			t.Fatalf("expected NEXOS_STATE_FORBIDDEN_KEY for %s, got %v", badKey, err)
		}
	}

	// Reject circular reference
	cyclic := map[string]any{"name": "root"}
	cyclic["self"] = cyclic
	if _, err := SafeData(cyclic, limits); ErrorCode(err, "") != "NEXOS_STATE_CYCLE" {
		t.Fatalf("expected NEXOS_STATE_CYCLE, got %v", err)
	}

	// SafeJSONScript escapes <, >, &
	scriptJSON, err := SafeJSONScript(map[string]any{"xss": "</script><script>alert(1)</script>"}, limits)
	if err != nil {
		t.Fatalf("SafeJSONScript failed: %v", err)
	}
	if strings.Contains(scriptJSON, "</script>") {
		t.Fatalf("SafeJSONScript did not escape </script>: %s", scriptJSON)
	}

	// SanitizeUntrustedHTML strips executable tags, inline event handlers, and javascript: URLs
	dirty := `<div onclick="alert(1)"><p>Safe</p><script>evil()</script><a href="javascript:evil()">Link</a></div>`
	cleaned := SanitizeUntrustedHTML(dirty)
	if strings.Contains(cleaned, "<script") || strings.Contains(cleaned, "onclick") || strings.Contains(cleaned, "javascript:") {
		t.Fatalf("SanitizeUntrustedHTML left dangerous content: %s", cleaned)
	}
	if !strings.Contains(cleaned, "<p>Safe</p>") {
		t.Fatalf("SanitizeUntrustedHTML removed safe markup: %s", cleaned)
	}

	// NormalizeHead & RenderHeadHTML
	head, err := NormalizeHead([]HeadContribution{
		{Title: "Base Title", Description: "Base Desc", Canonical: "/items"},
		{Title: "Page Title", Meta: []HeadMeta{{Property: "og:title", Content: "OG Title"}}},
	}, limits)
	if err != nil {
		t.Fatalf("NormalizeHead failed: %v", err)
	}
	if head.Title != "Page Title" || head.Canonical == nil || *head.Canonical != "/items" {
		t.Fatalf("unexpected head: %+v", head)
	}
	headHTML := RenderHeadHTML(head)
	if !strings.Contains(headHTML, "<title>Page Title</title>") || !strings.Contains(headHTML, `property="og:title"`) {
		t.Fatalf("unexpected headHTML: %s", headHTML)
	}

	// Reject external canonical href
	if _, err := NormalizeHead([]HeadContribution{{Canonical: "https://evil.example/path"}}, limits); ErrorCode(err, "") != "NEXOS_HEAD_CANONICAL_INVALID" {
		t.Fatalf("expected NEXOS_HEAD_CANONICAL_INVALID, got %v", err)
	}

	// Redirect validation
	if err := Redirect("//evil.example", 307); ErrorCode(err, "") != "NEXOS_REDIRECT_LOCATION_INVALID" {
		t.Fatalf("expected NEXOS_REDIRECT_LOCATION_INVALID, got %v", err)
	}
}

func TestCompilerAtomicBuildAndManifestOnlyProductionBoot(t *testing.T) {
	tmpDir := t.TempDir()
	appRoutesDir := filepath.Join(tmpDir, "app", "routes")
	if err := os.MkdirAll(filepath.Join(appRoutesDir, "dashboard"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appRoutesDir, "page.js"), []byte("export const renderMode = 'server';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appRoutesDir, "dashboard", "page.js"), []byte("export const renderMode = 'static';\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outputDir := filepath.Join(tmpDir, ".nexos")
	coord := NewBuildCoordinator(BuildCoordinatorOptions{
		OutputDir: outputDir,
		Compiler: CompilerOptions{
			Root:             tmpDir,
			Name:             "test-app",
			Profile:          "production",
			PublicConfig:     map[string]any{"env": "prod", "featureX": true},
			SensitiveStrings: []string{"SUPER_SECRET_CANARY_TOKEN_999"},
			Protocols: []ProtocolContractSpec{
				{
					ID:          "reference.echo",
					Protocol:    "tcp",
					Guard:       "session",
					Ability:     "tcp:echo",
					Concurrency: ConcurrencyLimits{Max: 8, MaxQueued: 16},
				},
				{
					ID:              "reference.telemetry",
					Protocol:        "udp",
					Guard:           "device",
					Ability:         "udp:telemetry",
					ReliableOrdered: true,
					BulkTransfer:    false,
					Concurrency:     ConcurrencyLimits{Max: 8, MaxQueued: 16},
				},
			},
		},
	})

	res1, err := coord.Build()
	if err != nil {
		t.Fatalf("first Build() failed: %v", err)
	}
	res2, err := coord.Build()
	if err != nil {
		t.Fatalf("second Build() failed: %v", err)
	}
	if res1.BuildID != res2.BuildID {
		t.Fatalf("expected deterministic BuildID across runs: %s != %s", res1.BuildID, res2.BuildID)
	}

	// Verify atomic rollback: if a subsequent build fails before commit, the existing verified .nexos remains intact!
	failingCoord := NewBuildCoordinator(BuildCoordinatorOptions{
		OutputDir: outputDir,
		Compiler: CompilerOptions{
			Root: tmpDir,
			Name: "test-app-broken",
		},
		BeforeCommit: func(stagingDir string, plan *CompilePlan) error {
			return errors.New("simulated staging failure")
		},
	})
	if _, err := failingCoord.Build(); ErrorCode(err, "") != "NEXOS_BUILD_ATOMIC_ABORT" {
		t.Fatalf("expected NEXOS_BUILD_ATOMIC_ABORT, got %v", err)
	}
	verifiedAfterAbort, err := VerifyBuild(outputDir, tmpDir)
	if err != nil || verifiedAfterAbort.BuildID() != res1.BuildID {
		t.Fatalf("atomic rollback failed to preserve prior build: err=%v, id=%v", err, verifiedAfterAbort)
	}

	// Delete the entire app/ source directory and prove manifest-only production boot succeeds without source!
	if err := os.RemoveAll(filepath.Join(tmpDir, "app")); err != nil {
		t.Fatal(err)
	}
	prodManifest, err := LoadProductionManifest(ProductionBootOptions{
		OutputDir:       outputDir,
		SourceDiscovery: false,
		Watchers:        false,
	})
	if err != nil {
		t.Fatalf("LoadProductionManifest after deleting app/ source failed: %v", err)
	}
	if prodManifest.BuildID() != res1.BuildID {
		t.Fatalf("unexpected prodManifest BuildID: %s", prodManifest.BuildID())
	}

	// Verify production boot rejects sourceDiscovery=true
	if _, err := LoadProductionManifest(ProductionBootOptions{OutputDir: outputDir, SourceDiscovery: true}); ErrorCode(err, "") != "NEXOS_PRODUCTION_SOURCE_DISCOVERY_FORBIDDEN" {
		t.Fatalf("expected NEXOS_PRODUCTION_SOURCE_DISCOVERY_FORBIDDEN, got %v", err)
	}
}

func TestRealmBoundaryAndCanaryEnforcement(t *testing.T) {
	// Client module importing server module must fail closed
	compiler := NewApplicationCompiler(CompilerOptions{
		Name: "realm-violation-app",
		Routes: []RouteSpec{
			{ID: "home", Path: "/", RenderMode: RenderModeServer},
		},
		Modules: []ModuleSpec{
			{
				ID:         "mod:client-widget",
				SourceFile: "app/client/widget.client.js",
				SourceHash: SHA256Hex("import 'node:fs';"),
				Realm:      RealmClient,
				Imports:    []string{"node:fs"},
				Outputs:    map[string]string{"client": "client/widget.mjs"},
			},
		},
	})
	if _, err := compiler.Compile(); ErrorCode(err, "") != "NEXOS_REALM_BOUNDARY_VIOLATION" {
		t.Fatalf("expected NEXOS_REALM_BOUNDARY_VIOLATION, got %v", err)
	}

	// Public config containing a secret canary must fail closed
	canaryCompiler := NewApplicationCompiler(CompilerOptions{
		Name:             "canary-leak-app",
		Routes:           []RouteSpec{{ID: "home", Path: "/", RenderMode: RenderModeServer}},
		PublicConfig:     map[string]any{"apiKey": "SECRET_DB_PASSWORD_2026"},
		SensitiveStrings: []string{"SECRET_DB_PASSWORD_2026"},
	})
	if _, err := canaryCompiler.Compile(); ErrorCode(err, "") != "NEXOS_SECRET_CANARY_LEAK" {
		t.Fatalf("expected NEXOS_SECRET_CANARY_LEAK, got %v", err)
	}
}

func TestAllFourRenderModesLoaderChainIslandsActionsAndRecoveryRewind(t *testing.T) {
	var serverCount int64 = 9

	compiler := NewApplicationCompiler(CompilerOptions{
		Name:             "showcase-app",
		SensitiveStrings: []string{"CANARY_PRIVATE_KEY_XYZ"},
		Routes: []RouteSpec{
			{
				ID:         "counter",
				Path:       "/counter",
				RenderMode: RenderModeServer,
				Islands: []IslandSpec{
					{
						ID:         "counter-island",
						Module:     "/__nexos/build/islands/counter.mjs",
						ExportName: "mount",
						Policy:     HydrationImmediate,
						Props:      map[string]any{"step": 1},
					},
				},
				LayoutLoaders: []LoaderPolicy{
					{
						Guard:          "session",
						Ability:        "counter:read",
						Schema:         map[string]any{"type": "object"},
						ResponseSchema: map[string]any{"type": "object"},
						CacheMode:      "private",
					},
				},
				Loader: &LoaderPolicy{
					Guard:          "session",
					Ability:        "counter:read",
					Schema:         map[string]any{"type": "object"},
					ResponseSchema: map[string]any{"type": "object"},
					CacheMode:      "private",
					CacheTags:      []string{"counter"},
				},
				Actions: map[string]ActionPolicy{
					"increment": {
						Guard:          "session",
						Ability:        "counter:write",
						Schema:         map[string]any{"required": []string{"delta"}},
						ResponseSchema: map[string]any{"required": []string{"count"}},
						Invalidates:    []string{"counter"},
						Audit:          true,
					},
				},
			},
			{
				ID:         "docs",
				Path:       "/docs/:slug",
				RenderMode: RenderModeStatic,
			},
			{
				ID:         "feed",
				Path:       "/feed",
				RenderMode: RenderModeStream,
			},
			{
				ID:         "spa",
				Path:       "/spa",
				RenderMode: RenderModeClient,
				ClientRoot: &ClientRootSpec{
					Module:     "/__nexos/build/client/spa.mjs",
					ExportName: "mountClient",
				},
			},
		},
	})

	plan, err := compiler.Compile()
	if err != nil {
		t.Fatalf("Compile() failed: %v", err)
	}

	var invalidatedTags []string
	var txCommits int32
	srv, err := NewServer(ServerOptions{
		Manifest:         &plan.Manifest,
		SensitiveStrings: []string{"CANARY_PRIVATE_KEY_XYZ"},
		AllowedOrigins:   []string{"http://localhost:8080"},
		ManagementToken:  "mgmt-secret-token",
		PrincipalResolver: func(r *http.Request) *Principal {
			if r.Header.Get("X-Test-Anon") == "true" {
				return nil
			}
			return &Principal{
				ID:        "user-1",
				TenantID:  "tenant-1",
				Guards:    map[string]bool{"session": true, "public": true},
				Abilities: map[string]bool{"counter:read": true, "counter:write": true, "public": true},
			}
		},
		CacheInvalidator: func(tags ...string) error {
			invalidatedTags = append(invalidatedTags, tags...)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer() failed: %v", err)
	}
	srv.actions.txFactory = func(ctx context.Context) (TransactionHandle, error) {
		return &testTx{onCommit: func() { atomic.AddInt32(&txCommits, 1) }}, nil
	}

	// Bind counter route (SSR + parent-to-leaf loader chain + named action)
	srv.BindRoute("counter", RouteRuntimeBinding{
		Layouts: []LayoutRuntimeBinding{
			{
				ID: "root-layout",
				Load: func(ctx *LoaderContext) (map[string]any, error) {
					return map[string]any{"org": "RawGo-Lab"}, nil
				},
				Render: func(ctx *RenderContext, childHTML string) (string, error) {
					org, _ := ctx.LoaderData["org"].(string)
					return fmt.Sprintf(`<div class="layout" data-org="%s">%s</div>`, EscapeAttribute(org), childHTML), nil
				},
			},
		},
		Load: func(ctx *LoaderContext) (map[string]any, error) {
			if ctx.ParentData["org"] != "RawGo-Lab" {
				return nil, errors.New("parent layout data missing in page loader")
			}
			return map[string]any{"count": atomic.LoadInt64(&serverCount)}, nil
		},
		Head: func(ctx *RenderContext) (HeadContribution, error) {
			return HeadContribution{Title: fmt.Sprintf("Counter (%v)", ctx.LoaderData["count"])}, nil
		},
		RenderPage: func(ctx *RenderContext) (string, error) {
			return fmt.Sprintf(`<div data-nexos-island="counter-island">Count: %v</div>`, ctx.LoaderData["count"]), nil
		},
		LoadingBoundary: func(ctx *RenderContext) (string, error) {
			return `<div class="skeleton">Loading counter...</div>`, nil
		},
		Actions: map[string]ActionHandlerFunc{
			"increment": func(ctx *ActionInvocationContext) (map[string]any, error) {
				var delta int64 = 1
				switch v := ctx.Body["delta"].(type) {
				case float64:
					delta = int64(v)
				case json.Number:
					d, _ := v.Int64()
					delta = d
				}
				next := atomic.AddInt64(&serverCount, delta)
				return map[string]any{"count": next}, nil
			},
		},
	})

	// Bind static route with StaticPaths enumeration
	srv.BindRoute("docs", RouteRuntimeBinding{
		StaticPaths: func() ([]string, error) {
			return []string{"/docs/intro", "/docs/architecture"}, nil
		},
		RenderPage: func(ctx *RenderContext) (string, error) {
			return fmt.Sprintf(`<article>Doc: %s</article>`, EscapeHTML(ctx.Params["slug"])), nil
		},
	})

	// Bind stream route
	srv.BindRoute("feed", RouteRuntimeBinding{
		RenderPage: func(ctx *RenderContext) (string, error) {
			return `<div id="feed-shell">Streaming feed...</div>`, nil
		},
		StreamProducer: func(ctx *RenderContext, emit func(chunk StreamChunk) error) error {
			if err := emit(StreamChunk{ID: "c1", HTML: `<p>Item 1</p>`}); err != nil {
				return err
			}
			return emit(StreamChunk{ID: "c2", HTML: `<p>Item 2</p>`})
		},
	})

	// Bind client route
	srv.BindRoute("spa", RouteRuntimeBinding{})

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Test initial full-document SSR GET /counter (bootstrap exemption when no recovery headers sent)
	resp, err := http.Get(ts.URL + "/counter")
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", resp.StatusCode, string(bodyBytes))
	}
	htmlDoc := string(bodyBytes)
	if !strings.Contains(htmlDoc, `data-org="RawGo-Lab"`) || !strings.Contains(htmlDoc, `Count: 9`) {
		t.Fatalf("unexpected SSR HTML: %s", htmlDoc)
	}
	gen1 := RecoveryGeneration{
		BuildID:   resp.Header.Get(HeaderNexosBuild),
		RuntimeID: resp.Header.Get(HeaderNexosRuntime),
		Epoch:     resp.Header.Get(HeaderNexosEpoch),
	}
	if gen1.BuildID != plan.Manifest.BuildID() || gen1.Epoch != "r1-49" {
		t.Fatalf("unexpected recovery headers on SSR response: %+v", gen1)
	}

	// 2. Test Static route (/docs/intro passes 2-pass determinism; /docs/unknown rejected)
	staticResp, err := http.Get(ts.URL + "/docs/intro")
	if err != nil {
		t.Fatal(err)
	}
	staticBody := string(readBody(t, staticResp))
	if staticResp.StatusCode != http.StatusOK || !strings.Contains(staticBody, "Doc: intro") {
		t.Fatalf("unexpected static response (%d): %s", staticResp.StatusCode, staticBody)
	}
	unlistedResp, err := http.Get(ts.URL + "/docs/unlisted")
	if err != nil {
		t.Fatal(err)
	}
	_ = readBody(t, unlistedResp)
	if unlistedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for un-enumerated static path, got %d", unlistedResp.StatusCode)
	}

	// 3. Test Stream route (/feed emits shell + ordered chunks + nexos-stream-complete)
	streamResp, err := http.Get(ts.URL + "/feed")
	if err != nil {
		t.Fatal(err)
	}
	streamBody := string(readBody(t, streamResp))
	if !strings.Contains(streamBody, `data-nexos-stream-chunk="c1"`) ||
		!strings.Contains(streamBody, `data-nexos-stream-chunk="c2"`) ||
		!strings.Contains(streamBody, `id="nexos-stream-complete"`) {
		t.Fatalf("unexpected stream HTML: %s", streamBody)
	}

	// 4. Test Client route (/spa emits [data-nexos-client-root] + #nexos-state)
	clientResp, err := http.Get(ts.URL + "/spa")
	if err != nil {
		t.Fatal(err)
	}
	clientBody := string(readBody(t, clientResp))
	if !strings.Contains(clientBody, `data-nexos-client-root="true"`) {
		t.Fatalf("expected client root marker in /spa: %s", clientBody)
	}

	// 5. Test Named Action CSRF bootstrap & idempotent mutation execution
	actionPath := "/__nexos/mutations/actions/counter/increment"
	csrfReq, _ := http.NewRequest(http.MethodGet, ts.URL+actionPath+"/csrf", nil)
	setRecoveryHeaders(csrfReq, gen1)
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	if err != nil {
		t.Fatal(err)
	}
	var csrfPayload struct {
		OK        bool   `json:"ok"`
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(readBody(t, csrfResp), &csrfPayload); err != nil || !csrfPayload.OK || csrfPayload.CSRFToken == "" {
		t.Fatalf("CSRF bootstrap failed: %v, payload=%+v", err, csrfPayload)
	}

	// Execute POST action with Idempotency-Key "idem-00001"
	postAction := func(idemKey string, delta int, gen RecoveryGeneration) (*http.Response, map[string]any) {
		b, _ := json.Marshal(map[string]any{"delta": delta})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+actionPath, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("X-Csrf-Token", csrfPayload.CSRFToken)
		req.Header.Set("Idempotency-Key", idemKey)
		setRecoveryHeaders(req, gen)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal(readBody(t, r), &out)
		return r, out
	}

	actResp1, actOut1 := postAction("idem-key-0001", 1, gen1)
	if actResp1.StatusCode != http.StatusOK || actOut1["replayed"] != false {
		t.Fatalf("expected first action 200 OK (replayed=false), got %d: %+v", actResp1.StatusCode, actOut1)
	}
	if atomic.LoadInt64(&serverCount) != 10 || atomic.LoadInt32(&txCommits) != 1 {
		t.Fatalf("expected serverCount=10 and txCommits=1, got count=%d, tx=%d", serverCount, txCommits)
	}
	if len(invalidatedTags) == 0 || invalidatedTags[0] != "counter" {
		t.Fatalf("expected cache invalidation for tag 'counter', got %v", invalidatedTags)
	}

	// Replay with identical Idempotency-Key and payload -> returns cached result without re-running handler
	actResp2, actOut2 := postAction("idem-key-0001", 1, gen1)
	if actResp2.StatusCode != http.StatusOK || actOut2["replayed"] != true || atomic.LoadInt64(&serverCount) != 10 {
		t.Fatalf("expected idempotent replay without re-running handler, got %d: %+v (count=%d)", actResp2.StatusCode, actOut2, serverCount)
	}

	// Replay with same Idempotency-Key but DIFFERENT payload -> 409 NEXOS_IDEMPOTENCY_PAYLOAD_CONFLICT
	conflictResp, conflictOut := postAction("idem-key-0001", 5, gen1)
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on idempotency payload mismatch, got %d: %+v", conflictResp.StatusCode, conflictOut)
	}

	// 6. Test R1.49 Operational Recovery Rewind (from count 10/9 back to restored snapshot count 4)
	var cleanedUp int32
	if err := srv.Recovery().Own(func(reason string) {
		atomic.AddInt32(&cleanedUp, 1)
	}); err != nil {
		t.Fatal(err)
	}
	atomic.StoreInt64(&serverCount, 4)
	gen2, retiredCount, err := srv.Recovery().AdvanceEpoch("r1-49-restored", "", "snapshot-restore-to-4")
	if err != nil {
		t.Fatalf("AdvanceEpoch failed: %v", err)
	}
	if retiredCount != 1 || atomic.LoadInt32(&cleanedUp) != 1 {
		t.Fatalf("expected 1 retired resource cleanup, got retired=%d, cleanedUp=%d", retiredCount, cleanedUp)
	}

	// Stale client still on gen1 attempting navigation or action MUST fail closed with 409 NEXOS_RECOVERY_EPOCH_MISMATCH
	staleNavReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/counter", nil)
	staleNavReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	setRecoveryHeaders(staleNavReq, gen1)
	staleNavResp, err := http.DefaultClient.Do(staleNavReq)
	if err != nil {
		t.Fatal(err)
	}
	staleNavBody := string(readBody(t, staleNavResp))
	if staleNavResp.StatusCode != http.StatusConflict || !strings.Contains(staleNavBody, "NEXOS_RECOVERY_EPOCH_MISMATCH") {
		t.Fatalf("expected 409 NEXOS_RECOVERY_EPOCH_MISMATCH for stale client navigation, got %d: %s", staleNavResp.StatusCode, staleNavBody)
	}

	// Client on new epoch gen2 receives restored state (count: 4) cleanly
	freshNavReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/counter", nil)
	freshNavReq.Header.Set("Accept", "application/vnd.nexos.page+json")
	setRecoveryHeaders(freshNavReq, gen2)
	freshNavResp, err := http.DefaultClient.Do(freshNavReq)
	if err != nil {
		t.Fatal(err)
	}
	freshNavBody := string(readBody(t, freshNavResp))
	if freshNavResp.StatusCode != http.StatusOK || !strings.Contains(freshNavBody, `"count":4`) {
		t.Fatalf("expected 200 OK with restored count 4 on fresh epoch gen2, got %d: %s", freshNavResp.StatusCode, freshNavBody)
	}

	// 7. Test ManagementPlane & Embedded Browser Assets
	unauthMgmtResp, err := http.Get(ts.URL + "/internal/nexos/overview")
	if err != nil {
		t.Fatal(err)
	}
	_ = readBody(t, unauthMgmtResp)
	if unauthMgmtResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated management request, got %d", unauthMgmtResp.StatusCode)
	}

	mgmtReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/internal/nexos/overview", nil)
	mgmtReq.Header.Set("Authorization", "Bearer mgmt-secret-token")
	mgmtResp, err := http.DefaultClient.Do(mgmtReq)
	if err != nil {
		t.Fatal(err)
	}
	mgmtBody := string(readBody(t, mgmtResp))
	if mgmtResp.StatusCode != http.StatusOK || !strings.Contains(mgmtBody, `"kind":"nexos.aggregate-studio"`) {
		t.Fatalf("unexpected management overview response (%d): %s", mgmtResp.StatusCode, mgmtBody)
	}

	assetResp, err := http.Get(ts.URL + "/__nexos/build/" + plan.Manifest.BuildID() + "/browser/BrowserRuntime.js")
	if err != nil {
		t.Fatal(err)
	}
	assetBody := string(readBody(t, assetResp))
	if assetResp.StatusCode != http.StatusOK || !strings.Contains(assetBody, "export class NexosBrowserRuntime") || !strings.HasPrefix(assetResp.Header.Get("X-Nexos-SRI"), "sha256-") {
		t.Fatalf("unexpected browser runtime asset response (%d): sri=%s", assetResp.StatusCode, assetResp.Header.Get("X-Nexos-SRI"))
	}
}

func TestActionFailClosedOrderingAndBoundedGateConcurrency(t *testing.T) {
	recovery, err := NewClientRecoveryBoundary(RecoveryGeneration{
		BuildID: strings.Repeat("a", 64),
		Epoch:   "r1-49",
	})
	if err != nil {
		t.Fatal(err)
	}
	exec := NewActionExecutor(ActionExecutorOptions{
		Recovery: recovery,
		Limits:   DefaultRenderLimits(),
	})
	contract := CompiledActionContract{
		ID:         "action.order.test",
		RouteID:    "order",
		ActionName: "submit",
		Path:       "/__nexos/mutations/actions/order/submit",
		Method:     http.MethodPost,
		Mutates:    true,
		Protocol:   "httpMutation",
		Policy: ActionPolicy{
			Name:             "submit",
			Guard:            "session",
			Ability:          "order:submit",
			Schema:           map[string]any{"required": []string{"amount"}},
			ResponseSchema:   map[string]any{"required": []string{"orderId"}},
			TimeoutMs:        500,
			MaxResponseBytes: 16384,
			Concurrency:      ConcurrencyLimits{Max: 4, MaxQueued: 8},
			Invalidates:      []string{"orders"},
			Audit:            true,
		},
	}
	principal := &Principal{
		ID:        "u-100",
		TenantID:  "t-100",
		Guards:    map[string]bool{"session": true},
		Abilities: map[string]bool{"order:submit": true},
	}
	gen := recovery.Current()
	csrf := exec.BootstrapCSRF(principal.ID, contract.ID, gen)

	res, err := exec.Execute(context.Background(), contract, func(ctx *ActionInvocationContext) (map[string]any, error) {
		return map[string]any{"orderId": "ord-1"}, nil
	}, ActionExecuteRequest{
		Body:           map[string]any{"amount": 42},
		Principal:      principal,
		CSRFToken:      csrf,
		IdempotencyKey: "order-idem-0001",
		ExpectedGen:    &gen,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	expectedTrace := []string{
		"request-scope",
		"identity-and-tenant",
		"validation",
		"authorization",
		"csrf",
		"atomic-idempotency",
		"transaction",
		"handler",
		"commit",
		"cache-invalidation",
		"idempotency-completion",
		"scope-close",
	}
	if strings.Join(res.Trace, ",") != strings.Join(expectedTrace, ",") {
		t.Fatalf("unexpected action execution trace:\ngot:  %v\nwant: %v", res.Trace, expectedTrace)
	}

	// Concurrent stress test on BoundedOperationGate and metrics
	gate := NewBoundedOperationGate(2, 1)
	r1, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r2, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(25 * time.Millisecond)
		r1()
		r2()
	}()
	r3, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("expected queued acquire to succeed when slot released: %v", err)
	}
	r3()
	wg.Wait()
}

type testTx struct {
	onCommit func()
}

func (t *testTx) Commit() error {
	if t.onCommit != nil {
		t.onCommit()
	}
	return nil
}

func (t *testTx) Rollback() error { return nil }

func setRecoveryHeaders(req *http.Request, gen RecoveryGeneration) {
	req.Header.Set(HeaderNexosBuild, gen.BuildID)
	req.Header.Set(HeaderNexosRuntime, gen.RuntimeID)
	req.Header.Set(HeaderNexosEpoch, gen.Epoch)
}

func readBody(t *testing.T, r *http.Response) []byte {
	t.Helper()
	defer r.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r.Body); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
