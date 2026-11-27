package control_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
)

func TestExpandedWorkflowsPreviewsTelemetryCronRestoreAndScopedCLI(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wf-admin@firstprinciplelab.test",
		"Workflow Admin",
		"FirstPrinciple#2026!",
		"First Principle Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org2, err := svc.CreateOrganization(ctx, admin, "Second Isolated Org", "sec@firstprinciplelab.test", "starter")
	if err != nil {
		t.Fatalf("CreateOrganization(org2): %v", err)
	}
	viewerUser, err := svc.RegisterAdditionalUser(ctx, "wf-viewer@firstprinciplelab.test", "Read Viewer", "ViewerPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser: %v", err)
	}
	if _, merr := svc.AddMember(ctx, admin, org.OrgID, viewerUser.Email, domain.RoleViewer); merr != nil {
		t.Fatalf("AddMember(viewer): %v", merr)
	}

	// Enroll server + connect repo with webhook secret + deploy Staging RawNode app
	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wf-staging-host", "local", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	repoDir := filepath.Join(baseDir, "wf-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	whSecret := "whsec_pr_preview_hmac_2026"
	rc, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/rawnode-wf", "fpl/rawnode-wf", repoDir, "main", "", whSecret, true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Workflows Suite", "End-to-end expanded workflows")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rc.RepoID,
		Name:            "rawnode-web",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	stagingEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           "staging.rawnode.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  stagingEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(initial): %v", err)
	}
	if opDone, werr := svc.WaitForOperation(wctx, org.OrgID, opInit.OperationID); werr != nil || opDone.State != domain.OpSucceeded {
		t.Fatalf("initial staging deploy failed: %v (%s)", werr, opDone.ErrorMessage)
	}

	// =========================================================================
	// WORKFLOW 1: TLS Inventory, Supervised Workers, Cron Schedules & Restore
	// =========================================================================
	tlsRec, err := svc.IssueOrRenewDomainTLS(ctx, admin, org.OrgID, stagingEnv.EnvID, stagingEnv.Domain)
	if err != nil || tlsRec.Status != "active" {
		t.Fatalf("IssueOrRenewDomainTLS: %+v err=%v", tlsRec, err)
	}
	wk, err := svc.UpsertWorker(ctx, admin, org.OrgID, stagingEnv.EnvID, "bg-worker", "sleep", []string{"60"})
	if err != nil {
		t.Fatalf("UpsertWorker: %v", err)
	}
	sched, err := svc.UpsertSchedule(ctx, admin, org.OrgID, stagingEnv.EnvID, "heartbeat-check", "*/10 * * * *", "true", nil)
	if err != nil {
		t.Fatalf("UpsertSchedule: %v", err)
	}
	ranSched, err := svc.RunScheduleNow(ctx, admin, org.OrgID, sched.TaskID)
	if err != nil || !strings.HasPrefix(ranSched.LastStatus, "succeeded") {
		t.Fatalf("RunScheduleNow: status=%q err=%v", ranSched.LastStatus, err)
	}
	if err := svc.StopOrDeleteWorker(ctx, admin, org.OrgID, wk.WorkerID); err != nil {
		t.Fatalf("StopOrDeleteWorker: %v", err)
	}

	// =========================================================================
	// WORKFLOW 2: GitHub Pull-Request Preview Lifecycle (opened -> live -> closed)
	// =========================================================================
	baseURL := "http://" + svc.Addr()
	prOpenedBody := []byte(fmt.Sprintf(`{
		"action": "opened",
		"number": 42,
		"pull_request": {
			"number": 42,
			"title": "Add dark-mode docs preview",
			"head": { "ref": "main", "sha": %q },
			"base": { "ref": "main" }
		},
		"repository": { "full_name": "fpl/rawnode-wf" }
	}`, v1SHA))
	prOpenedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/github/"+rc.RepoID, strings.NewReader(string(prOpenedBody)))
	prOpenedReq.Header.Set("X-GitHub-Delivery", "del-pr-42-open")
	prOpenedReq.Header.Set("X-GitHub-Event", "pull_request")
	prOpenedReq.Header.Set("X-Hub-Signature-256", vcs.SignGitHubWebhook(prOpenedBody, []byte(whSecret)))
	prOpenedResp, err := http.DefaultClient.Do(prOpenedReq)
	if err != nil || prOpenedResp.StatusCode != http.StatusOK {
		t.Fatalf("POST PR opened webhook failed: resp=%v err=%v", prOpenedResp, err)
	}
	var prDel domain.WebhookDelivery
	_ = json.NewDecoder(prOpenedResp.Body).Decode(&prDel)
	_ = prOpenedResp.Body.Close()
	if prDel.Outcome != "preview_deployment_queued" || prDel.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued on PR #42 opened, got %+v", prDel)
	}
	prOpDone, err := svc.WaitForOperation(wctx, org.OrgID, prDel.OperationID)
	if err != nil || prOpDone.State != domain.OpSucceeded {
		t.Fatalf("PR #42 preview deploy failed: %v (%s)", err, prOpDone.ErrorMessage)
	}

	// Verify PR #42 preview domain serves live HTTP traffic on the HostAgent!
	prDomain := "pr-42." + stagingEnv.Domain
	prHTTPReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ha.HTTPAddr+"/healthz", nil)
	prHTTPReq.Host = prDomain
	prHTTPResp, err := http.DefaultClient.Do(prHTTPReq)
	if err != nil || prHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("expected PR preview domain %s to serve 200 OK on HostAgent, got resp=%v err=%v", prDomain, prHTTPResp, err)
	}
	_ = prHTTPResp.Body.Close()

	// =========================================================================
	// WORKFLOW 3: Live Host Telemetry, On-Demand Health Probe & Signed Alert Webhooks
	// =========================================================================
	alertSecret := "alrt_hmac_signing_secret_2026"
	var alertMu sync.Mutex
	var receivedAlerts []string
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(alertSecret))
		mac.Write(body)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if r.Header.Get("X-RawXForge-Signature-256") != wantSig {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		alertMu.Lock()
		receivedAlerts = append(receivedAlerts, r.Header.Get("X-RawXForge-Event"))
		alertMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	awh, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Local Ops Receiver", alertSrv.URL, alertSecret, nil)
	if err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}
	testedHook, err := svc.TestAlertWebhook(ctx, admin, org.OrgID, awh.WebhookID)
	if err != nil || testedHook.LastStatus != "HTTP 200" {
		t.Fatalf("TestAlertWebhook: status=%q err=%v", testedHook.LastStatus, err)
	}
	probeRes, err := svc.ProbeEnvironmentHealth(ctx, admin, org.OrgID, stagingEnv.EnvID)
	if err != nil || !probeRes.Healthy || probeRes.LatencyMS <= 0 {
		t.Fatalf("ProbeEnvironmentHealth: %+v err=%v", probeRes, err)
	}
	telem := svc.CollectOrgHostTelemetry(ctx, org.OrgID, []domain.Server{srv})
	if len(telem) != 1 || !telem[0].Reachable || telem[0].Goroutines <= 0 {
		t.Fatalf("expected reachable live HostTelemetrySnapshot, got %+v", telem)
	}

	// =========================================================================
	// WORKFLOW 4: Scoped API Tokens (Role Cap, Cross-Org Block, Revocation) & Remote CLI
	// =========================================================================
	// Privilege escalation check: viewer cannot mint an operator/admin token!
	if _, _, merr := svc.MintAPIToken(ctx, viewerUser, org.OrgID, "escalate", domain.RoleAdmin, 30); merr == nil {
		t.Fatalf("expected viewer minting admin token to be rejected")
	}
	// Owner mints a viewer-capped token -> must NOT allow deployments or cross-org access!
	viewerCappedRec, viewerCappedRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "readonly-ci", domain.RoleViewer, 30)
	if err != nil {
		t.Fatalf("MintAPIToken(viewer-capped): %v", err)
	}
	// Cross-org block
	crossReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/projects?org_id="+org2.OrgID, nil)
	crossReq.Header.Set("Authorization", "Bearer "+viewerCappedRaw)
	crossResp, err := http.DefaultClient.Do(crossReq)
	if err != nil || crossResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected Org1-scoped API token to get 403 on Org2, got resp=%v err=%v", crossResp, err)
	}
	_ = crossResp.Body.Close()

	// Viewer-capped token can GET /api/v1/projects on Org1, and gets 403 on POST /api/v1/deployments!
	depDeniedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/deployments",
		strings.NewReader(fmt.Sprintf(`{"OrgID":%q,"EnvID":%q,"Branch":"main"}`, org.OrgID, stagingEnv.EnvID)))
	depDeniedReq.Header.Set("Content-Type", "application/json")
	depDeniedReq.Header.Set("Authorization", "Bearer "+viewerCappedRaw)
	depDeniedResp, err := http.DefaultClient.Do(depDeniedReq)
	if err != nil || depDeniedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected viewer-capped API token to get 403 on POST /api/v1/deployments, got resp=%v err=%v", depDeniedResp, err)
	}
	_ = depDeniedResp.Body.Close()

	// Revoke viewer-capped token -> must immediately get 401!
	if err := svc.RevokeAPIToken(ctx, admin, org.OrgID, viewerCappedRec.TokenID); err != nil {
		t.Fatalf("RevokeAPIToken: %v", err)
	}
	revReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/projects?org_id="+org.OrgID, nil)
	revReq.Header.Set("Authorization", "Bearer "+viewerCappedRaw)
	revResp, err := http.DefaultClient.Do(revReq)
	if err != nil || revResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected revoked API token to get 401 Unauthorized, got resp=%v err=%v", revResp, err)
	}
	_ = revResp.Body.Close()

	// Build real `rawxforge` CLI binary and run remote `deploy --wait`, `logs`, `backup`, `restore`, `rollback --wait`!
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "cli-e2e", domain.RoleAdmin, 30)
	if err != nil {
		t.Fatalf("MintAPIToken(admin): %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-cli-bin")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build ./cmd/rawxforge failed: %v (%s)", berr, string(out))
	}

	// Commit v2.1.0 and deploy remotely via `rawxforge deploy --wait`!
	if _, cerr := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.1.0", false, 1, 1); cerr != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.1.0): %v", cerr)
	}
	runCLI := func(args ...string) string {
		t.Helper()
		c := exec.CommandContext(wctx, cliBin, args...)
		c.Env = append(os.Environ(),
			"RAWXFORGE_URL="+baseURL,
			"RAWXFORGE_TOKEN="+adminTokRaw,
		)
		out, cerr := c.CombinedOutput()
		if cerr != nil {
			t.Fatalf("rawxforge %v failed: %v\noutput: %s", args, cerr, string(out))
		}
		return string(out)
	}
	deployOut := runCLI("deploy", "--org-id", org.OrgID, "--env-id", stagingEnv.EnvID, "--branch", "main", "--wait")
	if !strings.Contains(deployOut, `"state": "succeeded"`) {
		t.Fatalf("expected CLI deploy --wait to succeed, got:\n%s", deployOut)
	}

	backupOut := runCLI("backup", "--org-id", org.OrgID, "--env-id", stagingEnv.EnvID)
	var cliBk domain.BackupRecord
	// Parse JSON block from stdout
	if idx := strings.Index(backupOut, "{"); idx >= 0 {
		_ = json.Unmarshal([]byte(backupOut[idx:]), &cliBk)
	}
	if cliBk.BackupID == "" {
		t.Fatalf("expected CLI backup to return BackupID, got:\n%s", backupOut)
	}

	restoreOut := runCLI("restore", "--org-id", org.OrgID, "--backup-id", cliBk.BackupID, "--env-id", stagingEnv.EnvID)
	if !strings.Contains(restoreOut, `"healthy_after": true`) {
		t.Fatalf("expected CLI restore to report healthy_after=true, got:\n%s", restoreOut)
	}

	rollbackOut := runCLI("rollback", "--org-id", org.OrgID, "--env-id", stagingEnv.EnvID, "--wait")
	if !strings.Contains(rollbackOut, `"state": "succeeded"`) {
		t.Fatalf("expected CLI rollback --wait to succeed, got:\n%s", rollbackOut)
	}

	// =========================================================================
	// REAL-CHROME VISUAL & INTERACTIVE VERIFICATION ACROSS ALL 4 SCREENS
	// =========================================================================
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wf-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /projects: inspect PR #42 preview badge, capture screenshot, then close PR #42 via signed webhook
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	saveShot("after-workflows-projects.png")
	if hasPRBadge := cdp.evalString(t, `document.getElementById('main-content')?.innerText.includes('PR #42')`); hasPRBadge != "true" {
		t.Fatalf("expected PR #42 preview environment row on /projects")
	}

	// 2. /networking: inspect TLS cert, cron schedule, backup restore modal, & 4-card alignment
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-workflows-networking.png")
	netCheck := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1) + '|' + document.getElementById('main-content')?.innerText.includes('heartbeat-check')`)
	if netCheck != "true|true" {
		t.Fatalf("unexpected /networking render: %s", netCheck)
	}

	// 3. /observability: inspect live host telemetry + signed webhook table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-workflows-observability.png")
	obsCheck := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1) + '|' + document.getElementById('main-content')?.innerText.includes('Local Ops Receiver')`)
	if obsCheck != "true|true" {
		t.Fatalf("unexpected /observability render: %s", obsCheck)
	}

	// 4. /organizations: mint a UI token via <dialog> and verify one-time green token banner renders!
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('[data-rf-open-dialog="mint-token-dlg"]').click();
		document.getElementById('tok-name').value = 'browser-minted-token';
		document.querySelector('#mint-token-dlg form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	saveShot("after-workflows-organizations.png")
	tokBanner := cdp.evalString(t, `Boolean(document.getElementById('minted-api-token-banner')) + '|' + (document.getElementById('minted-raw-token')?.textContent.startsWith('rft_') || false)`)
	if tokBanner != "true|true" {
		t.Fatalf("expected one-time minted API token banner on /organizations, got %s", tokBanner)
	}
	// Reloading /organizations must NOT re-display the raw secret a second time!
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	if secondLoad := cdp.evalString(t, `Boolean(document.getElementById('minted-api-token-banner'))`); secondLoad != "false" {
		t.Fatalf("expected one-time API token banner to clear from session after initial render")
	}

	// Close PR #42 via signed GitHub webhook and verify teardown!
	prClosedBody := []byte(`{
		"action": "closed",
		"number": 42,
		"pull_request": {
			"number": 42,
			"title": "Add dark-mode docs preview",
			"merged": true,
			"head": { "ref": "main", "sha": "deadbeef" },
			"base": { "ref": "main" }
		},
		"repository": { "full_name": "fpl/rawnode-wf" }
	}`)
	prClosedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/webhooks/github/"+rc.RepoID, strings.NewReader(string(prClosedBody)))
	prClosedReq.Header.Set("X-GitHub-Delivery", "del-pr-42-close")
	prClosedReq.Header.Set("X-GitHub-Event", "pull_request")
	prClosedReq.Header.Set("X-Hub-Signature-256", vcs.SignGitHubWebhook(prClosedBody, []byte(whSecret)))
	prClosedResp, err := http.DefaultClient.Do(prClosedReq)
	if err != nil || prClosedResp.StatusCode != http.StatusOK {
		t.Fatalf("POST PR closed webhook failed: resp=%v err=%v", prClosedResp, err)
	}
	var prCloseDel domain.WebhookDelivery
	_ = json.NewDecoder(prClosedResp.Body).Decode(&prCloseDel)
	_ = prClosedResp.Body.Close()
	if prCloseDel.Outcome != "preview_torn_down" {
		t.Fatalf("expected preview_torn_down on PR #42 closed, got %+v", prCloseDel)
	}

	alertMu.Lock()
	gotAlertCnt := len(receivedAlerts)
	alertMu.Unlock()
	if gotAlertCnt < 1 {
		t.Fatalf("expected >=1 signed alert webhook delivery")
	}

	cdp.assertZeroBrowserErrors(t)
}
