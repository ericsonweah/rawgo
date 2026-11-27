package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func issueForgeTestCSRF(t *testing.T, forge *ForgeApp) (*http.Cookie, string) {
	t.Helper()
	var tok string
	forge.MVC.Router.Get("/__test/forge-csrf", func(w http.ResponseWriter, r *http.Request) {
		tok = security.CSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	seedW := httptest.NewRecorder()
	forge.MVC.Router.ServeHTTP(seedW, httptest.NewRequest(http.MethodGet, "/__test/forge-csrf", nil))
	var csrfCookie *http.Cookie
	for _, c := range seedW.Result().Cookies() {
		if strings.Contains(strings.ToLower(c.Name), "csrf") {
			csrfCookie = c
		}
	}
	if csrfCookie == nil || tok == "" {
		t.Fatalf("failed to issue test CSRF cookie/token: cookies=%+v tok=%q", seedW.Result().Cookies(), tok)
	}
	return csrfCookie, tok
}

func doForgeJSON(t *testing.T, forge *ForgeApp, method, path, actor, tenant, role string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" && tenant != "" {
		if role == "" {
			role = "deployer"
		}
		tok, err := forge.IssueActorToken(mvc.OperationActor{
			SubjectID: actor,
			TenantID:  tenant,
			Roles:     []string{role},
		}, time.Hour)
		if err != nil {
			t.Fatalf("IssueActorToken failed: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	forge.MVC.Router.ServeHTTP(rec, req)
	return rec
}

func TestForgeEndToEndProvisionDeployConflictRBACAndSSEReplay(t *testing.T) {
	ctx := context.Background()
	forge, err := NewForgeApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	defer func() {
		_ = forge.MVC.Shutdown(ctx)
	}()

	site := forge.RegisterSite(ForgeSite{
		ID:       "site-acme-prod",
		TenantID: "org-acme",
		ServerID: "srv-east-1",
		Domain:   "www.acme.example",
	})

	// 1. Provision server in org-acme -> 202 Accepted
	provRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/servers/provision", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id": "org-acme",
		"server_id": "srv-east-1",
		"name":      "acme-prod-app-01",
		"region":    "us-east-1",
	})
	if provRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for server provision, got %d (%s)", provRec.Code, provRec.Body.String())
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext server provision failed: %v", err)
	}
	srv, ok := forge.GetServer("srv-east-1")
	if !ok || srv.Status != "ready" || srv.ProviderRef != "i-us-east-1-srv-east-1" {
		t.Fatalf("expected provisioned server ready with provider ref, got %+v", srv)
	}

	// 2. Viewer role in org-acme cannot deploy -> 403 Forbidden
	viewerDeployRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "bob-viewer", "org-acme", "viewer", map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    site.ID,
		"release_id": "rel-001",
		"commit_sha": "1111111",
	})
	if viewerDeployRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when viewer attempts deploy, got %d (%s)", viewerDeployRec.Code, viewerDeployRec.Body.String())
	}

	// 3. Deployer in org-acme submits release rel-001 -> 202 Accepted
	deployRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    site.ID,
		"release_id": "rel-001",
		"commit_sha": "abcdef1",
	})
	if deployRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for site deploy, got %d (%s)", deployRec.Code, deployRec.Body.String())
	}
	var deployJob queue.Job
	if err := json.Unmarshal(deployRec.Body.Bytes(), &deployJob); err != nil {
		t.Fatalf("decode deploy job failed: %v", err)
	}

	// 4. Concurrent conflicting deploy to the same site while rel-001 is pending -> 409 Conflict
	conflictRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    site.ID,
		"release_id": "rel-002-conflict",
		"commit_sha": "abcdef2",
	})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on overlapping site deploy, got %d (%s)", conflictRec.Code, conflictRec.Body.String())
	}

	// 5. Cross-tenant actor (org-globex) cannot inspect, cancel, or stream org-acme's job -> 403 Forbidden
	globexInspect := doForgeJSON(t, forge, http.MethodGet, "/api/operations/detail?id="+deployJob.ID, "mallory", "org-globex", "deployer", nil)
	if globexInspect.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-tenant inspect, got %d", globexInspect.Code)
	}
	globexCancel := doForgeJSON(t, forge, http.MethodPost, "/api/operations/cancel", "mallory", "org-globex", "deployer", map[string]string{
		"id":     deployJob.ID,
		"reason": "cross-tenant sabotage",
	})
	if globexCancel.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-tenant cancel, got %d", globexCancel.Code)
	}

	// 6. Execute release rel-001 deployment worker and verify atomic symlink activation
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext site deploy failed: %v", err)
	}

	detailRec := doForgeJSON(t, forge, http.MethodGet, "/api/operations/detail?id="+deployJob.ID, "bob-viewer", "org-acme", "viewer", nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("expected viewer in org-acme to inspect completed deploy (200 OK), got %d (%s)", detailRec.Code, detailRec.Body.String())
	}
	var finishedJob queue.Job
	_ = json.Unmarshal(detailRec.Body.Bytes(), &finishedJob)
	if finishedJob.Status != queue.StatusCompleted {
		t.Fatalf("expected deploy job completed, got %s (error=%s)", finishedJob.Status, finishedJob.LastError)
	}

	linkTarget, err := os.Readlink(filepath.Join(site.RootDir, "current"))
	if err != nil {
		t.Fatalf("expected current symlink to exist on disk: %v", err)
	}
	wantDir := filepath.Join(site.RootDir, "releases", "rel-001")
	if linkTarget != wantDir {
		t.Fatalf("expected current symlink %q, got %q", wantDir, linkTarget)
	}

	// 7. Reconnectable SSE replay with after_seq cursor
	sseRec := doForgeJSON(t, forge, http.MethodGet, "/api/operations/stream?id="+deployJob.ID+"&after_seq=2", "bob-viewer", "org-acme", "viewer", nil)
	if sseRec.Code != http.StatusOK || !strings.Contains(sseRec.Body.String(), "event: job.completed") {
		t.Fatalf("expected SSE stream replay to include job.completed, got code=%d body=%s", sseRec.Code, sseRec.Body.String())
	}
}

func TestForgeMidFlightCancellationAndUncertainEffectReconciliation(t *testing.T) {
	ctx := context.Background()
	forge, err := NewForgeApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	defer func() {
		_ = forge.MVC.Shutdown(ctx)
	}()

	site := forge.RegisterSite(ForgeSite{
		ID:       "site-acme-staging",
		TenantID: "org-acme",
		ServerID: "srv-east-1",
		Domain:   "staging.acme.example",
	})

	// Part A: Mid-flight cancellation during supervised build command
	deploySlowRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":     "org-acme",
		"site_id":       site.ID,
		"release_id":    "rel-slow-cancel",
		"commit_sha":    "deadbeef",
		"build_command": "echo 'starting long webpack build'; sleep 30",
	})
	if deploySlowRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d", deploySlowRec.Code)
	}
	var slowJob queue.Job
	_ = json.Unmarshal(deploySlowRec.Body.Bytes(), &slowJob)

	workerDone := make(chan error, 1)
	go func() {
		_, err := forge.MVC.Queue.ProcessNext(ctx)
		workerDone <- err
	}()

	// Wait until job enters StatusRunning
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if j, ok := forge.MVC.Queue.Get(slowJob.ID); ok && j.Status == queue.StatusRunning {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)

	cancelRec := doForgeJSON(t, forge, http.MethodPost, "/api/operations/cancel", "alice", "org-acme", "deployer", map[string]string{
		"id":     slowJob.ID,
		"reason": "aborting broken staging build",
	})
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from cancel endpoint, got %d (%s)", cancelRec.Code, cancelRec.Body.String())
	}

	if err := <-workerDone; err != nil {
		t.Fatalf("ProcessNext returned error: %v", err)
	}

	cancelledJob, _ := forge.MVC.Queue.Get(slowJob.ID)
	if cancelledJob.Status != queue.StatusCancelled || !cancelledJob.CancelAcknowledged {
		t.Fatalf("expected cancelledJob StatusCancelled with CancelAcknowledged=true, got %+v", cancelledJob)
	}
	// Verify current symlink was NOT created for the cancelled build
	if _, err := os.Readlink(filepath.Join(site.RootDir, "current")); err == nil {
		t.Fatalf("expected current symlink not to exist after cancelled build")
	}

	// Part B: Crash / Uncertain-Outcome Reconciliation after symlink switch
	deployCrashRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                    "org-acme",
		"site_id":                      site.ID,
		"release_id":                   "rel-crash-reconcile",
		"commit_sha":                   "cafebabe",
		"simulate_crash_after_symlink": true,
	})
	if deployCrashRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for crash-simulation deploy, got %d", deployCrashRec.Code)
	}
	var crashJob queue.Job
	_ = json.Unmarshal(deployCrashRec.Body.Bytes(), &crashJob)

	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext crash-simulation deploy failed: %v", err)
	}

	uncertainSnap, _ := forge.MVC.Queue.Get(crashJob.ID)
	if uncertainSnap.Status != queue.StatusUncertain {
		t.Fatalf("expected job status %q after crash during external effect, got %q", queue.StatusUncertain, uncertainSnap.Status)
	}

	// Run ReconcileUncertainJobs: inspects symlink on disk, sees rel-crash-reconcile is active,
	// marks effect EffectReconciledCompleted, and re-queues job (CompleteJob: false) so Step 4 ("reload-runtime") runs!
	resolved, err := forge.MVC.Queue.ReconcileUncertainJobs(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("expected 1 uncertain job reconciled, got %d (err=%v)", resolved, err)
	}

	requeuedSnap, _ := forge.MVC.Queue.Get(crashJob.ID)
	if requeuedSnap.Status != queue.StatusPending {
		t.Fatalf("expected reconciled job to be re-queued as %q to run reload-runtime, got %q", queue.StatusPending, requeuedSnap.Status)
	}

	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext post-reconciliation continuation failed: %v", err)
	}

	reconciledSnap, _ := forge.MVC.Queue.Get(crashJob.ID)
	if reconciledSnap.Status != queue.StatusCompleted {
		t.Fatalf("expected reconciled job status %q after running reload-runtime, got %q (err=%s)", queue.StatusCompleted, reconciledSnap.Status, reconciledSnap.LastError)
	}
	hasReloadStep := false
	for _, st := range reconciledSnap.Steps {
		if st.Name == "reload-runtime" && st.Status == "completed" {
			hasReloadStep = true
		}
	}
	if !hasReloadStep {
		t.Fatalf("expected reload-runtime step to be completed after reconciliation continuation, got steps=%+v", reconciledSnap.Steps)
	}
	updatedSite, _ := forge.GetSite(site.ID)
	if updatedSite.ActiveReleaseID != "rel-crash-reconcile" {
		t.Fatalf("expected site ActiveReleaseID %q after reconciliation, got %q", "rel-crash-reconcile", updatedSite.ActiveReleaseID)
	}
}

func TestForgeCryptographicBearerAuthRejectsSpoofedHeadersAndPathTraversal(t *testing.T) {
	ctx := context.Background()
	forge, err := NewForgeApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	defer func() {
		_ = forge.MVC.Shutdown(ctx)
	}()

	acmeSite := forge.RegisterSite(ForgeSite{
		ID:       "site-acme-sec",
		TenantID: "org-acme",
		ServerID: "srv-sec-1",
		Domain:   "sec.acme.example",
	})
	globexSite := forge.RegisterSite(ForgeSite{
		ID:       "site-globex-sec",
		TenantID: "org-globex",
		ServerID: "srv-globex-1",
		Domain:   "sec.globex.example",
	})

	// 1. Unauthenticated request attempting to spoof identity via X-Forge-* headers with an unverified Bearer token:
	//    - Without CSRF token -> rejected 403 Forbidden at outer MVC CSRF boundary (unverified Bearer cannot bypass CSRF)
	//    - With valid CSRF token -> rejected 401 Unauthorized by Forge bearer-token authenticator
	spoofBody, _ := json.Marshal(map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    acmeSite.ID,
		"release_id": "rel-spoof",
		"commit_sha": "1234567",
	})
	reqSpoofNoCSRF := httptest.NewRequest(http.MethodPost, "/api/forge/sites/deploy", bytes.NewReader(spoofBody))
	reqSpoofNoCSRF.Header.Set("Content-Type", "application/json")
	reqSpoofNoCSRF.Header.Set("Authorization", "Bearer unsigned-fake-token")
	reqSpoofNoCSRF.Header.Set("X-Forge-Actor", "alice")
	reqSpoofNoCSRF.Header.Set("X-Forge-Tenant", "org-acme")
	reqSpoofNoCSRF.Header.Set("X-Forge-Role", "deployer")
	recSpoofNoCSRF := httptest.NewRecorder()
	forge.MVC.Router.ServeHTTP(recSpoofNoCSRF, reqSpoofNoCSRF)
	if recSpoofNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when spoofing invalid Bearer without CSRF, got %d (%s)", recSpoofNoCSRF.Code, recSpoofNoCSRF.Body.String())
	}

	csrfCookie, csrfTok := issueForgeTestCSRF(t, forge)
	reqSpoof := httptest.NewRequest(http.MethodPost, "/api/forge/sites/deploy", bytes.NewReader(spoofBody))
	reqSpoof.AddCookie(csrfCookie)
	reqSpoof.Header.Set("X-CSRF-Token", csrfTok)
	reqSpoof.Header.Set("Content-Type", "application/json")
	reqSpoof.Header.Set("Authorization", "Bearer unsigned-fake-token")
	reqSpoof.Header.Set("X-Forge-Actor", "alice")
	reqSpoof.Header.Set("X-Forge-Tenant", "org-acme")
	reqSpoof.Header.Set("X-Forge-Role", "deployer")
	recSpoof := httptest.NewRecorder()
	forge.MVC.Router.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized when spoofing X-Forge-* headers with invalid Bearer token, got %d (%s)", recSpoof.Code, recSpoof.Body.String())
	}

	// 2. Valid signed token for org-acme paired with mismatched X-Forge-Tenant header -> 403 Forbidden
	acmeToken, err := forge.IssueActorToken(mvc.OperationActor{
		SubjectID: "alice",
		TenantID:  "org-acme",
		Roles:     []string{"deployer"},
	}, time.Hour)
	if err != nil {
		t.Fatalf("IssueActorToken failed: %v", err)
	}
	reqHeaderMismatch := httptest.NewRequest(http.MethodPost, "/api/forge/sites/deploy", bytes.NewReader(spoofBody))
	reqHeaderMismatch.Header.Set("Content-Type", "application/json")
	reqHeaderMismatch.Header.Set("Authorization", "Bearer "+acmeToken)
	reqHeaderMismatch.Header.Set("X-Forge-Tenant", "org-globex")
	recHeaderMismatch := httptest.NewRecorder()
	forge.MVC.Router.ServeHTTP(recHeaderMismatch, reqHeaderMismatch)
	if recHeaderMismatch.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on X-Forge-Tenant mismatch with signed token tenant, got %d", recHeaderMismatch.Code)
	}

	// 3. Valid signed token for org-acme attempting to deploy to org-globex's site -> 403 Forbidden
	crossSiteRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    globexSite.ID,
		"release_id": "rel-cross",
		"commit_sha": "1234567",
	})
	if crossSiteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when org-acme targets org-globex site, got %d (%s)", crossSiteRec.Code, crossSiteRec.Body.String())
	}

	// 4. Path traversal in release_id or site_id -> 400 Bad Request
	for _, badRelease := range []string{"../escaped", "../../etc/passwd", "rel/sub", "rel\\sub"} {
		badRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
			"tenant_id":  "org-acme",
			"site_id":    acmeSite.ID,
			"release_id": badRelease,
			"commit_sha": "1234567",
		})
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for unsafe release_id %q, got %d (%s)", badRelease, badRec.Code, badRec.Body.String())
		}
	}
}

func TestForgeLiveSiteHTTPServingAcrossZeroDowntimeCutoverAndFailedDeployIsolation(t *testing.T) {
	ctx := context.Background()
	forge, err := NewForgeApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	defer func() {
		_ = forge.MVC.Shutdown(ctx)
	}()

	site := forge.RegisterSite(ForgeSite{
		ID:       "site-acme-live",
		TenantID: "org-acme",
		ServerID: "srv-live-1",
		Domain:   "live.acme.example",
	})

	// 1. Deploy initial release rel-001
	rec1 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":  "org-acme",
		"site_id":    site.ID,
		"release_id": "rel-001",
		"commit_sha": "1111111",
	})
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-001, got %d", rec1.Code)
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-001 failed: %v", err)
	}

	srv := httptest.NewServer(forge.MVC.Router)
	defer srv.Close()

	// Verify live HTTP serving returns rel-001
	resp1, err := http.Get(srv.URL + "/sites/" + site.ID + "/index.html")
	if err != nil {
		t.Fatalf("GET live site failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || resp1.Header.Get("X-Forge-Release") != "rel-001" || !strings.Contains(string(body1), `data-release="rel-001"`) {
		t.Fatalf("expected live HTTP response for rel-001, got status=%d header=%q body=%s", resp1.StatusCode, resp1.Header.Get("X-Forge-Release"), string(body1))
	}

	// 2. Start continuous concurrent HTTP polling while deploying rel-002 (zero-downtime cutover)
	// and then attempting a broken deployment rel-003-broken that fails during build-assets!
	stopPolling := make(chan struct{})
	var pollWG sync.WaitGroup
	var httpErrors atomic.Int32
	var sawRel1, sawRel2, sawBroken atomic.Int32

	for i := 0; i < 4; i++ {
		pollWG.Add(1)
		go func() {
			defer pollWG.Done()
			client := &http.Client{Timeout: 2 * time.Second}
			for {
				select {
				case <-stopPolling:
					return
				default:
				}
				r, err := client.Get(srv.URL + "/sites/" + site.ID + "/index.html")
				if err != nil {
					httpErrors.Add(1)
					continue
				}
				b, _ := io.ReadAll(r.Body)
				_ = r.Body.Close()
				if r.StatusCode != http.StatusOK {
					httpErrors.Add(1)
					continue
				}
				rel := r.Header.Get("X-Forge-Release")
				switch rel {
				case "rel-001":
					sawRel1.Add(1)
				case "rel-002":
					sawRel2.Add(1)
				default:
					sawBroken.Add(1)
				}
				if !strings.Contains(string(b), `data-release="`+rel+`"`) {
					httpErrors.Add(1)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}

	// Ensure pollers observe rel-001 before cutover
	time.Sleep(30 * time.Millisecond)

	// Submit and execute rel-002 cutover
	rec2 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":     "org-acme",
		"site_id":       site.ID,
		"release_id":    "rel-002",
		"commit_sha":    "2222222",
		"build_command": "sleep 0.05; echo 'built rel-002'",
	})
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-002, got %d", rec2.Code)
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-002 failed: %v", err)
	}

	// Ensure pollers observe rel-002 after cutover
	time.Sleep(30 * time.Millisecond)

	// Submit and execute broken deployment rel-003-broken (fails in build-assets before symlink switch)
	rec3 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":     "org-acme",
		"site_id":       site.ID,
		"release_id":    "rel-003-broken",
		"commit_sha":    "badc0de",
		"build_command": "echo 'syntax error in theme' >&2; exit 1",
	})
	if rec3.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-003-broken, got %d", rec3.Code)
	}
	// Run all retry attempts for rel-003-broken
	for {
		ran, err := forge.MVC.Queue.ProcessNext(ctx)
		if err != nil || !ran {
			break
		}
	}

	close(stopPolling)
	pollWG.Wait()

	if httpErrors.Load() != 0 {
		t.Fatalf("expected 0 HTTP errors during live release cutover and failed deploy, got %d", httpErrors.Load())
	}
	if sawRel1.Load() == 0 || sawRel2.Load() == 0 {
		t.Fatalf("expected live pollers to observe both rel-001 (%d) and rel-002 (%d)", sawRel1.Load(), sawRel2.Load())
	}
	if sawBroken.Load() != 0 {
		t.Fatalf("expected failed deploy rel-003-broken NEVER to be served, got %d responses", sawBroken.Load())
	}
}

// TestHelperForgeCrashChild runs inside a real child OS process and gets killed with SIGKILL
// right after switching the site's `current` symlink and before CompleteExternalEffect or reload-runtime.
func TestHelperForgeCrashChild(t *testing.T) {
	if os.Getenv("RAWGO_FORGE_CRASH_HELPER") != "1" {
		return
	}
	dataDir := os.Getenv("RAWGO_FORGE_DATADIR")
	ctx := context.Background()
	forge, err := NewForgeApp(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "child NewForgeApp failed: %v\n", err)
		os.Exit(2)
	}
	site := forge.RegisterSite(ForgeSite{
		ID:       "site-crash-prod",
		TenantID: "org-acme",
		ServerID: "srv-crash-1",
		Domain:   "crash.acme.example",
	})
	actorCtx := mvc.WithOperationActor(ctx, mvc.OperationActor{
		SubjectID:  "alice",
		TenantID:   "org-acme",
		Roles:      []string{"deployer"},
		Attributes: map[string]string{"require_access_grant": "true"},
	})
	_, err = forge.MVC.SubmitManagedOperation(actorCtx, mvc.ManagedOperationRequest{
		JobType:        "forge.site.deploy",
		Queue:          "deployments",
		TenantID:       "org-acme",
		ResourceType:   "site",
		ResourceID:     site.ID,
		Action:         "deploy",
		ConflictPolicy: queue.ConflictReject,
		Payload: DeployReleasePayload{
			SiteID:    site.ID,
			ReleaseID: "rel-sigkill-01",
			CommitSHA: "7777777",
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "child SubmitManagedOperation failed: %v\n", err)
		os.Exit(2)
	}
	_, _ = forge.MVC.Queue.ProcessNext(ctx)
}

func TestForgeRealSubprocessSIGKILLAfterSymlinkReconcilesAndRunsReloadRuntime(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperForgeCrashChild$")
	cmd.Env = append(os.Environ(),
		"RAWGO_FORGE_CRASH_HELPER=1",
		"RAWGO_FORGE_CRASH_AFTER_SYMLINK=1",
		"RAWGO_FORGE_DATADIR="+dataDir,
	)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start failed: %v", err)
	}
	var reaped atomic.Bool
	t.Cleanup(func() {
		if reaped.CompareAndSwap(false, true) && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	readyCh := make(chan struct{})
	go func() {
		buf := make([]byte, 256)
		var acc string
		for {
			n, rerr := stdoutPipe.Read(buf)
			if n > 0 {
				acc += string(buf[:n])
				if strings.Contains(acc, "FORGE_READY_FOR_SIGKILL_AFTER_SYMLINK") {
					close(readyCh)
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	select {
	case <-readyCh:
	case <-time.After(30 * time.Second):
		if reaped.CompareAndSwap(false, true) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		t.Fatalf("timed out waiting for FORGE_READY_FOR_SIGKILL_AFTER_SYMLINK; stderr=%s", stderrBuf.String())
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("cmd.Process.Kill failed: %v", err)
	}
	if reaped.CompareAndSwap(false, true) {
		_ = cmd.Wait()
	}

	// Start a fresh ForgeApp instance against the same dataDir after real SIGKILL
	forgeRecovered, err := NewForgeApp(dataDir)
	if err != nil {
		t.Fatalf("NewForgeApp after SIGKILL failed: %v", err)
	}
	defer func() {
		_ = forgeRecovered.MVC.Shutdown(ctx)
	}()
	site := forgeRecovered.RegisterSite(ForgeSite{
		ID:       "site-crash-prod",
		TenantID: "org-acme",
		ServerID: "srv-crash-1",
		Domain:   "crash.acme.example",
	})

	// 1. Verify the interrupted deployment job was recovered into StatusUncertain
	uncertainJobs := forgeRecovered.MVC.Queue.List(queue.StatusUncertain)
	if len(uncertainJobs) != 1 {
		t.Fatalf("expected 1 StatusUncertain job after SIGKILL during symlink switch, got %+v", uncertainJobs)
	}
	jobID := uncertainJobs[0].ID

	// 2. ReconcileUncertainJobs inspects the symlink on disk, confirms rel-sigkill-01 is active,
	// and re-queues the job as StatusPending so Step 4 ("reload-runtime") runs!
	resolved, err := forgeRecovered.MVC.Queue.ReconcileUncertainJobs(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("expected 1 uncertain job resolved, got %d (%v)", resolved, err)
	}

	// 3. ProcessNext runs the resumed job to execute Step 4 ("reload-runtime")
	if ran, err := forgeRecovered.MVC.Queue.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("expected resumed job to run reload-runtime: ran=%v err=%v", ran, err)
	}

	finalJob, ok := forgeRecovered.MVC.Queue.Get(jobID)
	if !ok || finalJob.Status != queue.StatusCompleted {
		t.Fatalf("expected finalJob StatusCompleted after reconciliation + continuation, got %+v", finalJob)
	}
	if len(finalJob.Steps) != 3 {
		t.Fatalf("expected all 3 steps (prepare-release-dir, build-assets, reload-runtime) recorded, got %+v", finalJob.Steps)
	}

	// 4. Verify live HTTP serving from the recovered site serves rel-sigkill-01
	reqLive := httptest.NewRequest(http.MethodGet, "/sites/"+site.ID+"/index.html", nil)
	recLive := httptest.NewRecorder()
	forgeRecovered.MVC.Router.ServeHTTP(recLive, reqLive)
	if recLive.Code != http.StatusOK || recLive.Header().Get("X-Forge-Release") != "rel-sigkill-01" {
		t.Fatalf("expected live HTTP serving for recovered site to serve rel-sigkill-01, got code=%d header=%q", recLive.Code, recLive.Header().Get("X-Forge-Release"))
	}
}
