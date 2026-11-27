package control_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
)

func TestWave8ShadowMirroringLeasedCronSPIFFEMeshAndFinOpsShowback(t *testing.T) {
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
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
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
		"wave8-admin@firstprinciplelab.test",
		"Autonomous Runtime Architect",
		"FirstPrinciple#2026!",
		"First Principle Mesh Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mesh-edge-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave8-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave8-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", adminTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// Signed incident webhook sink for cron.job_failed and finops.budget_burn
	const webhookSecret = "whsec_wave8_runtime_alert_2026"
	var (
		alertMu     sync.Mutex
		alertEvents []string
		alertSigOK  = true
	)
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		mac.Write(raw)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		alertMu.Lock()
		if !hmac.Equal([]byte(r.Header.Get("X-RawXForge-Signature-256")), []byte(wantSig)) {
			alertSigOK = false
		}
		alertEvents = append(alertEvents, r.Header.Get("X-RawXForge-Event"))
		alertMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Runtime & FinOps Sink", alertSrv.URL, webhookSecret,
		[]string{"cron.job_failed", "finops.budget_burn"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize RawNode MVC repository with v1 (stable) and v2 (dark candidate with /shadow-diff 503)
	repoDir := filepath.Join(baseDir, "wave8-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	origMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	v1Routes := `
app.get('/shadow-parity', (_req, res) => res.status(200).json({ ok: true, parity: 'identical' }));
app.get('/shadow-diff', (_req, res) => res.status(200).json({ ok: true, channel: 'stable' }));
`
	v2Routes := `
app.get('/shadow-parity', (_req, res) => res.status(200).json({ ok: true, parity: 'identical' }));
app.get('/shadow-diff', (_req, res) => res.status(503).json({ ok: false, channel: 'dark-regression' }));
`
	v1MJS := strings.Replace(string(origMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", v1Routes+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	commitV1 := commitRepoFiles(t, ctx, repoDir, "feat: stable v1 shadow routes", map[string]string{"server.mjs": v1MJS})

	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave8-mesh-gateway", "fpl/wave8-mesh-gateway", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 8 Autonomous Runtime", "Shadow Diff, Leased Cron, SPIFFE mTLS & FinOps")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "mesh-gateway-api",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srvRec.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "wave8.mesh.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	waitOp := func(opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		done, wErr := svc.WaitForOperation(wctx, org.OrgID, opID)
		if wErr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("operation %s failed: err=%v op=%+v", opID, wErr, done)
		}
		return done
	}

	// Deploy v1, then deploy v2 so v2 is staged on HostAgent, then roll back serving traffic to v1!
	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV1,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment v1: %v", err)
	}
	opV1Done := waitOp(opV1.OperationID)

	v2MJS := strings.Replace(string(origMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", v2Routes+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	commitV2 := commitRepoFiles(t, ctx, repoDir, "feat: dark candidate v2", map[string]string{"server.mjs": v2MJS})
	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV2,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment v2: %v", err)
	}
	opV2Done := waitOp(opV2.OperationID)

	rbOp, err := svc.TriggerRollback(ctx, admin, org.OrgID, prodEnv.EnvID, opV1Done.ReleaseID)
	if err != nil {
		t.Fatalf("TriggerRollback to v1: %v", err)
	}
	waitOp(rbOp.OperationID)

	// =========================================================================
	// PILLAR 1: Shadow / Dark-Traffic Mirroring & Diff Verification
	// =========================================================================
	smOut := runCLI("shadow-mirror",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--shadow-release", opV2Done.ReleaseID,
		"--sample-pct", "100",
	)
	if !strings.Contains(smOut, opV2Done.ReleaseID) {
		t.Fatalf("expected shadow-mirror configured with %s, got:\n%s", opV2Done.ReleaseID, smOut)
	}

	sendEdge := func(path string) int {
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+path, nil)
		req.Host = "wave8.mesh.local"
		req.Header.Set("Authorization", "Bearer prod-user-jwt")
		resp, rErr := http.DefaultClient.Do(req)
		if rErr != nil {
			t.Fatalf("GET %s: %v", path, rErr)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < 4; i++ {
		if st := sendEdge("/shadow-parity"); st != http.StatusOK {
			t.Fatalf("expected 200 on /shadow-parity, got %d", st)
		}
	}
	if st := sendEdge("/shadow-diff"); st != http.StatusOK {
		t.Fatalf("primary must return 200 even when dark candidate returns 503, got %d", st)
	}

	_ = ha.ShadowRegistry.WaitPending(ctx)
	mirrors := svc.ListOrgShadowMirrors(ctx, org.OrgID)
	if len(mirrors) != 1 || mirrors[0].MirroredTotal != 5 || mirrors[0].StatusMatchTotal != 4 || mirrors[0].StatusMismatchTotal != 1 || len(mirrors[0].RecentDivergences) == 0 {
		t.Fatalf("unexpected shadow mirror metrics: %+v", mirrors)
	}

	// =========================================================================
	// PILLAR 2: Scoped Workload Cron & Distributed Lease Jobs
	// =========================================================================
	const cronSecretVal = "cron_super_secret_vault_token_2026"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "CRON_VAULT_SECRET", cronSecretVal); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	cronAddOut := runCLI("cron-add",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Hourly Ledger Compaction",
		"--expr", "*/15 * * * *",
		"--tz", "UTC",
		"--cmd", "/usr/bin/env",
	)
	var cronGood domain.WorkloadCronJobRecord
	if err := json.Unmarshal([]byte(cronAddOut), &cronGood); err != nil {
		t.Fatalf("decode cron-add: %v\n%s", err, cronAddOut)
	}
	cronRunOut := runCLI("cron-run", "--org-id", org.OrgID, "--cron-id", cronGood.CronJobID)
	if err := json.Unmarshal([]byte(cronRunOut), &cronGood); err != nil {
		t.Fatalf("decode cron-run: %v\n%s", err, cronRunOut)
	}
	if cronGood.LastStatus != "succeeded" || cronGood.LastFencingToken == 0 {
		t.Fatalf("expected succeeded fenced cron run, got %+v", cronGood)
	}
	if strings.Contains(cronGood.LastOutput, cronSecretVal) {
		t.Fatalf("SECURITY VIOLATION: raw Vault secret leaked in cron LastOutput!")
	}

	// Verify failing cron job dispatches signed cron.job_failed incident alert, then delete it so UI shows clean production schedule + create a second clean schedule
	failCron, err := svc.UpsertWorkloadCronJob(ctx, admin, control.UpsertWorkloadCronJobInput{
		OrgID:      org.OrgID,
		EnvID:      prodEnv.EnvID,
		Name:       "Synthetic Failure Probe Job",
		Expression: "@daily",
		TimeZone:   "UTC",
		Command:    "/usr/bin/false",
		TimeoutSec: 15,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("UpsertWorkloadCronJob fail: %v", err)
	}
	failedRun, err := svc.TriggerWorkloadCronJob(ctx, admin, org.OrgID, failCron.CronJobID, time.Now().UTC().Add(time.Minute))
	if err != nil || failedRun.LastStatus != "failed" {
		t.Fatalf("expected failed cron run, got %+v err=%v", failedRun, err)
	}

	// =========================================================================
	// PILLAR 3: Zero-Trust SPIFFE mTLS Service-to-Service Mesh Identities
	// =========================================================================
	meshOut1 := runCLI("mesh-cert-issue", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--ttl-hours", "24")
	var meshRec1 domain.MeshIdentityRecord
	if err := json.Unmarshal([]byte(meshOut1), &meshRec1); err != nil {
		t.Fatalf("decode mesh-cert-issue #1: %v\n%s", err, meshOut1)
	}
	if !meshRec1.HostVerifiedmTLS || meshRec1.RotationCount != 1 || !strings.HasSuffix(meshRec1.SPIFFEID, "/svc/mesh-gateway-api") {
		t.Fatalf("unexpected initial SPIFFE SVID record: %+v", meshRec1)
	}
	keyStat, err := os.Stat(filepath.Join(ha.HostDir, "mesh", prodEnv.EnvID, "svid_key.pem"))
	if err != nil || keyStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 svid_key.pem on host, stat=%v err=%v", keyStat, err)
	}

	// Rotate SVID and verify rotation_count == 2 + fresh serial
	meshOut2 := runCLI("mesh-cert-issue", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--ttl-hours", "12")
	var meshRec2 domain.MeshIdentityRecord
	if err := json.Unmarshal([]byte(meshOut2), &meshRec2); err != nil {
		t.Fatalf("decode mesh-cert-issue #2: %v\n%s", err, meshOut2)
	}
	if !meshRec2.HostVerifiedmTLS || meshRec2.RotationCount != 2 || meshRec2.SerialHex == meshRec1.SerialHex {
		t.Fatalf("expected rotated SPIFFE SVID #2 with new serial, got %+v (prev %s)", meshRec2, meshRec1.SerialHex)
	}

	// =========================================================================
	// PILLAR 4: FinOps Resource Metering, Showback Ledgers & Quota Burn Alerts
	// =========================================================================
	runCLI("backup", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID)
	finOut := runCLI("finops-budget",
		"--org-id", org.OrgID,
		"--budget-minor", "3000",
		"--alert-pct", "80",
		"--bonus-compute-hours", "560",
		"--bonus-egress-gib", "12",
	)
	if !strings.Contains(finOut, `"alert_triggered": true`) {
		t.Fatalf("expected finops-budget alert_triggered=true, got:\n%s", finOut)
	}
	finRepOut := runCLI("finops-report", "--org-id", org.OrgID)
	if !strings.Contains(finRepOut, "Production") || !strings.Contains(finRepOut, "Wave 8 Autonomous Runtime") {
		t.Fatalf("expected per-environment showback lines in finops-report, got:\n%s", finRepOut)
	}

	alertMu.Lock()
	gotCronAlert := false
	gotFinOpsAlert := false
	for _, ev := range alertEvents {
		if ev == "cron.job_failed" {
			gotCronAlert = true
		}
		if ev == "finops.budget_burn" {
			gotFinOpsAlert = true
		}
	}
	sigOK := alertSigOK
	alertMu.Unlock()
	if !sigOK || !gotCronAlert || !gotFinOpsAlert {
		t.Fatalf("expected HMAC-verified cron.job_failed and finops.budget_burn webhooks, sig=%v events=%v", sigOK, alertEvents)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V12 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave8#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave8-dr-restored"), snapBytes, "Wave8#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableShadowMirrors,
		domain.TableWorkloadCronJobs,
		domain.TableMeshIdentities,
		domain.TableFinOpsBudgets,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 8 Migration v12 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave8-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: Shadow Mirroring + Range Slider + Progress Ring + Leased Cron Jobs
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('shadow-mirror-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave8-deployments-shadow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments shadow")

	sliderAndRingCheck := cdp.evalString(t, `(() => {
		const slider = document.getElementById('sm-pct');
		const out = document.getElementById('sm-pct-out');
		const ring = document.querySelector('#shadow-parity-heading')?.closest('.card')?.querySelector('progress.rf-progress-ring');
		if (!slider || !out || !ring) return 'missing';
		slider.value = '40';
		slider.dispatchEvent(new Event('input', { bubbles: true }));
		return JSON.stringify({
			ctrlVal: slider.style.getPropertyValue('--control-value'),
			ariaVal: slider.getAttribute('aria-valuetext'),
			outTxt: out.textContent,
			ringEmpty: ring.innerHTML === '',
			ringVal: ring.getAttribute('value'),
		});
	})()`)
	if !strings.Contains(sliderAndRingCheck, `"ctrlVal":"40"`) || !strings.Contains(sliderAndRingCheck, `"ariaVal":"40%"`) || !strings.Contains(sliderAndRingCheck, `"outTxt":"40%"`) || !strings.Contains(sliderAndRingCheck, `"ringEmpty":true`) {
		t.Fatalf("unexpected range slider or progress ring behavior: %s", sliderAndRingCheck)
	}

	cdp.evalString(t, `document.getElementById('workload-cron-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave8-deployments-cron-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments cron")

	// 2. /networking: Zero-Trust SPIFFE mTLS Identities & End-Preserving Single-Line URI
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.querySelector('.rf-spiffe-uri')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave8-networking-mesh-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking mesh")
	spiffeCheck := cdp.evalString(t, `(() => {
		const el = document.querySelector('.rf-spiffe-uri');
		const wrap = el?.closest('.rf-cqi-table-wrap');
		return JSON.stringify({
			txt: el ? el.textContent : '',
			noTableScroll: wrap ? wrap.scrollWidth <= wrap.clientWidth + 1 : false,
		});
	})()`)
	if !strings.Contains(spiffeCheck, "spiffe://") || !strings.Contains(spiffeCheck, "/svc/mesh-gateway-api") || !strings.Contains(spiffeCheck, `"noTableScroll":true`) {
		t.Fatalf("expected full unbroken SPIFFE URI in DOM textContent with zero table overflow, got %s", spiffeCheck)
	}

	// 3. /billing: FinOps Resource Metering, Burn-Rate Progress Ring & Showback Ledger
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('finops-showback-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave8-billing-finops-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing finops")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 8 surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('shadow-parity-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave8-deployments-shadow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments shadow")

	cdp.evalString(t, `document.getElementById('workload-cron-ledger-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave8-deployments-cron-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments cron")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('mesh-identities-ledger-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave8-networking-mesh-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking mesh")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('finops-showback-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave8-billing-finops-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing finops")
}
