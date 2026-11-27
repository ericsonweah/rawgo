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

func commitRepoFiles(t *testing.T, ctx context.Context, repoDir, message string, files map[string]string) string {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	runGit := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		cmd.Env = []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + repoDir,
			"GIT_AUTHOR_NAME=Wave6 Builder",
			"GIT_AUTHOR_EMAIL=wave6@firstprinciplelab.test",
			"GIT_COMMITTER_NAME=Wave6 Builder",
			"GIT_COMMITTER_EMAIL=wave6@firstprinciplelab.test",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("add", "-A")
	runGit("commit", "-m", message)
	return runGit("rev-parse", "HEAD")
}

func sha256ShortFP(val string) string {
	if val == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("rawgo-vault-fp-v1:" + val))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func TestWave6ProgressiveCanarySecretRotationEdgeCacheAndCompliancePacks(t *testing.T) {
	ctx := context.Background()
	svc, haAlpha, credAlpha, baseDir := newTestControlAndAgent(t)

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
		"wave6-admin@firstprinciplelab.test",
		"Autonomous Platform Owner",
		"FirstPrinciple#2026!",
		"First Principle Autonomous Ops",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "autonomous-host-alpha", "iad1", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave6-cli-token", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-wave6-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", cliTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// Set up signed incident webhook sink for canary.auto_rollback verification
	const webhookSecret = "whsec_wave6_canary_incident_secret_2026"
	var (
		alertMu       sync.Mutex
		alertBodies   [][]byte
		alertSigValid bool
	)
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		mac.Write(raw)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		alertMu.Lock()
		alertBodies = append(alertBodies, raw)
		if hmac.Equal([]byte(r.Header.Get("X-RawXForge-Signature-256")), []byte(wantSig)) {
			alertSigValid = true
		}
		alertMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Canary Incident Sink", alertSrv.URL, webhookSecret, []string{"canary.auto_rollback"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize a RawNode MVC repository and instrument endpoints for Secret Rotation, Edge Cache & Canary Gates
	repoDir := filepath.Join(baseDir, "wave6-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}

	serverMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	extraRoutes := `
let cacheRenderSeq = 0;
let simulateOrigin503 = false;

app.get('/secret-status', (_req, res) => {
  const fp = (v) => v ? ('sha256:' + crypto.createHash('sha256').update('rawgo-vault-fp-v1:' + v).digest('hex').slice(0, 16)) : '';
  return res.status(200).json({
    release: meta.release,
    current_fp: fp(process.env.APP_SIGNING_SECRET || ''),
    previous_fp: fp(process.env.APP_SIGNING_SECRET_PREVIOUS || ''),
    dual_present: Boolean(process.env.APP_SIGNING_SECRET && process.env.APP_SIGNING_SECRET_PREVIOUS),
  });
});

app.post('/toggle-origin-503', (_req, res) => {
  simulateOrigin503 = !simulateOrigin503;
  return res.status(200).json({ simulate_origin_503: simulateOrigin503 });
});

app.get('/cacheable', (_req, res) => {
  if (simulateOrigin503) {
    return res.status(503).json({ ok: false, error: 'origin_overloaded' });
  }
  cacheRenderSeq += 1;
  return res.status(200).json({
    ok: true,
    release: meta.release,
    origin_seq: cacheRenderSeq,
  });
});

app.get('/canary-probe', (_req, res) => {
  if (meta.release === 'v3.0.0-bad') {
    return res.status(500).json({ ok: false, release: meta.release, error: 'canary_regression' });
  }
  return res.status(200).json({ ok: true, release: meta.release });
});
`
	patchedServerMJS := strings.Replace(
		string(serverMJSBytes),
		"const nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		extraRoutes+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);",
		1,
	)
	commitV1 := commitRepoFiles(t, ctx, repoDir, "feat: instrument wave6 endpoints v1.0.0", map[string]string{
		"server.mjs": patchedServerMJS,
	})

	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave6-edge-api", "fpl/wave6-edge-api", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 6 Autonomous Platform", "Canary, Vault Grace, EdgeCache & Compliance")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "edge-commerce-api",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:                     org.OrgID,
		ProjectID:                 proj.ProjectID,
		ServiceID:                 svcRec.ServiceID,
		ServerID:                  srvAlpha.ServerID,
		Name:                      "Production",
		Kind:                      "production",
		Domain:                    "wave6.mesh.local",
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: true,
		AllowRootFixture:          true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Initial secret v1 before first deployment
	const initialSecretV1 = "rk_live_initial_v1_secret_value_0001"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "APP_SIGNING_SECRET", initialSecretV1); err != nil {
		t.Fatalf("PutEnvSecret v1: %v", err)
	}

	deployAndWait := func(commitSHA string, canaryWeight int) domain.Operation {
		t.Helper()
		op, dErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
			OrgID:           org.OrgID,
			EnvID:           prodEnv.EnvID,
			Branch:          "main",
			CommitSHA:       commitSHA,
			CanaryWeightPct: canaryWeight,
		})
		if dErr != nil {
			t.Fatalf("TriggerDeployment(%s, canary=%d): %v", commitSHA, canaryWeight, dErr)
		}
		wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		done, wErr := svc.WaitForOperation(wctx, org.OrgID, op.OperationID)
		if wErr != nil || done.State != domain.OpSucceeded {
			t.Fatalf("WaitForOperation failed: err=%v op=%+v", wErr, done)
		}
		return done
	}

	deployAndWait(commitV1, 0)
	if _, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, prodEnv.EnvID); err != nil {
		t.Fatalf("CreateVerifiedBackup: %v", err)
	}

	edgeDo := func(method, path string, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, method, "http://"+haAlpha.HTTPAddr+path, nil)
		req.Host = "wave6.mesh.local"
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, gErr := http.DefaultClient.Do(req)
		if gErr != nil {
			t.Fatalf("edge %s %s: %v", method, path, gErr)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// =========================================================================
	// PILLAR 2: Scheduled Vault Secret Rotation & Dual-Version Grace Reload
	// =========================================================================
	if _, err := svc.ConfigureSecretRotationPolicy(ctx, admin, control.ConfigureSecretRotationInput{
		OrgID:          org.OrgID,
		EnvID:          prodEnv.EnvID,
		Key:            "APP_SIGNING_SECRET",
		Enabled:        true,
		IntervalDays:   14,
		GraceMinutes:   45,
		Prefix:         "rk_live_",
		LengthBytes:    24,
		AutoRestartEnv: true,
	}); err != nil {
		t.Fatalf("ConfigureSecretRotationPolicy: %v", err)
	}

	rotOut := runCLI(
		"secret-rotate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--key", "APP_SIGNING_SECRET",
		"--grace-minutes", "45",
		"--prefix", "rk_live_",
		"--restart=true",
	)
	var rotRes control.RotateSecretResult
	if err := json.Unmarshal([]byte(rotOut), &rotRes); err != nil {
		t.Fatalf("decode secret-rotate output: %v\n%s", err, rotOut)
	}
	if !rotRes.Restarted || rotRes.Rotation.Version != 2 || !rotRes.Rotation.DualActive {
		t.Fatalf("expected v2 dual-active zero-downtime secret rotation, got %+v", rotRes)
	}

	// Verify the live reloaded workload receives BOTH APP_SIGNING_SECRET (v2) AND APP_SIGNING_SECRET_PREVIOUS (v1)!
	_, secBody := edgeDo(http.MethodGet, "/secret-status", nil)
	var liveSec struct {
		CurrentFP   string `json:"current_fp"`
		PreviousFP  string `json:"previous_fp"`
		DualPresent bool   `json:"dual_present"`
	}
	if err := json.Unmarshal([]byte(secBody), &liveSec); err != nil {
		t.Fatalf("decode /secret-status: %v (%s)", err, secBody)
	}
	wantV1FP := sha256ShortFP(initialSecretV1)
	if !liveSec.DualPresent || liveSec.CurrentFP != rotRes.Rotation.CurrentFingerprint || liveSec.PreviousFP != wantV1FP {
		t.Fatalf("expected dual-key injection in live workload (cur=%s, prev=%s), got %+v", rotRes.Rotation.CurrentFingerprint, wantV1FP, liveSec)
	}

	// =========================================================================
	// PILLAR 3: Edge HTTP Microcache, Origin Shield & Instant Purge
	// =========================================================================
	runCLI(
		"edge-cache",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--ttl", "2",
		"--swr", "0",
		"--stale-if-error", "30",
		"--paths", "/cacheable",
		"--purge-on-cutover=true",
	)

	rMiss, bodyMiss := edgeDo(http.MethodGet, "/cacheable", nil)
	if got := rMiss.Header.Get("X-RawGo-Cache"); got != "MISS" {
		t.Fatalf("expected X-RawGo-Cache=MISS on first request, got %q (%s)", got, bodyMiss)
	}
	etag := rMiss.Header.Get("ETag")
	if etag == "" || !strings.Contains(bodyMiss, `"origin_seq":1`) {
		t.Fatalf("expected ETag and origin_seq=1 on MISS, etag=%q body=%s", etag, bodyMiss)
	}

	rHit, bodyHit := edgeDo(http.MethodGet, "/cacheable", nil)
	if got := rHit.Header.Get("X-RawGo-Cache"); got != "HIT" || !strings.Contains(bodyHit, `"origin_seq":1`) {
		t.Fatalf("expected X-RawGo-Cache=HIT serving cached origin_seq=1, got header=%q body=%s", got, bodyHit)
	}

	r304, _ := edgeDo(http.MethodGet, "/cacheable", map[string]string{"If-None-Match": etag})
	if r304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", r304.StatusCode)
	}

	// Wait for 2s fresh TTL to expire, flip origin into 503 overload, and prove STALE-IF-ERROR origin shielding!
	time.Sleep(2200 * time.Millisecond)
	edgeDo(http.MethodPost, "/toggle-origin-503", nil)
	rShield, bodyShield := edgeDo(http.MethodGet, "/cacheable", nil)
	if rShield.StatusCode != http.StatusOK || rShield.Header.Get("X-RawGo-Cache") != "STALE-IF-ERROR" || !strings.Contains(bodyShield, `"origin_seq":1`) {
		t.Fatalf("expected 200 OK X-RawGo-Cache=STALE-IF-ERROR during origin 503, got status=%d hdr=%q body=%s",
			rShield.StatusCode, rShield.Header.Get("X-RawGo-Cache"), bodyShield)
	}
	// Restore healthy origin & reconfigure longer 60s TTL so we can prove instant CLI purge + automatic cutover purge!
	edgeDo(http.MethodPost, "/toggle-origin-503", nil)
	runCLI("edge-cache", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--enabled=true", "--ttl", "60", "--swr", "30", "--stale-if-error", "120", "--paths", "/cacheable", "--purge-on-cutover=true")
	edgeDo(http.MethodGet, "/cacheable", nil) // warm cache (MISS -> origin_seq=2)
	rWarmHit, _ := edgeDo(http.MethodGet, "/cacheable", nil)
	if rWarmHit.Header.Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("expected warm HIT before CLI purge, got %q", rWarmHit.Header.Get("X-RawGo-Cache"))
	}

	purgeOut := runCLI("cache-purge", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--prefix", "/cacheable")
	if !strings.Contains(purgeOut, `"evicted_count": 1`) {
		t.Fatalf("expected evicted_count=1 from cache-purge, got:\n%s", purgeOut)
	}
	rAfterPurge, _ := edgeDo(http.MethodGet, "/cacheable", nil)
	if rAfterPurge.Header.Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("expected MISS right after cache-purge, got %q", rAfterPurge.Header.Get("X-RawGo-Cache"))
	}
	// Re-verify HIT on v1.0.0 right before V2 canary promotion tests automatic PurgeOnCutover!
	rPreCutoverHit, bodyPreCutover := edgeDo(http.MethodGet, "/cacheable", nil)
	if rPreCutoverHit.Header.Get("X-RawGo-Cache") != "HIT" || !strings.Contains(bodyPreCutover, `"release":"v1.0.0"`) {
		t.Fatalf("expected cached v1.0.0 HIT prior to V2 promotion, got hdr=%q body=%s", rPreCutoverHit.Header.Get("X-RawGo-Cache"), bodyPreCutover)
	}

	// =========================================================================
	// PILLAR 1: Progressive Canary Analysis (10% -> 50% -> 100%) & Auto-Rollback
	// =========================================================================
	runCLI(
		"canary-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--steps", "10,50,100",
		"--min-samples", "4",
		"--max-error-rate", "0.05",
		"--max-p95-ms", "2500",
		"--auto-rollback=true",
	)

	metaV2 := `{"framework":"rawnode","composition_mode":"mvc","release":"v2.0.0","unhealthy":false,"schema_version":1,"min_schema_version":1}` + "\n"
	commitV2 := commitRepoFiles(t, ctx, repoDir, "feat: release v2.0.0 healthy canary", map[string]string{
		"release_meta.json": metaV2,
	})
	deployAndWait(commitV2, 10)

	// Step 1 evaluation: 10% -> 50% advance
	eval1Out := runCLI("canary-evaluate", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--samples", "6", "--probe-path", "/canary-probe")
	var eval1 control.CanaryEvaluationResult
	if err := json.Unmarshal([]byte(eval1Out), &eval1); err != nil {
		t.Fatalf("decode canary-evaluate #1: %v\n%s", err, eval1Out)
	}
	if eval1.ExecutedAction != "advance" || eval1.Environment.CanaryWeightPct != 50 {
		t.Fatalf("expected canary advance 10%% -> 50%%, got action=%s weight=%d (%s)", eval1.ExecutedAction, eval1.Environment.CanaryWeightPct, eval1.Decision.Reason)
	}

	// Step 2 evaluation: 50% -> 100% promote_complete (which ALSO triggers PurgeOnCutover!)
	eval2Out := runCLI("canary-evaluate", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--samples", "6", "--probe-path", "/canary-probe")
	var eval2 control.CanaryEvaluationResult
	if err := json.Unmarshal([]byte(eval2Out), &eval2); err != nil {
		t.Fatalf("decode canary-evaluate #2: %v\n%s", err, eval2Out)
	}
	if eval2.ExecutedAction != "promote_complete" || eval2.Environment.CanaryReleaseID != "" {
		t.Fatalf("expected canary promote_complete to 100%%, got %+v", eval2)
	}

	// Verify PurgeOnCutover evicted v1.0.0 from EdgeMicrocache immediately upon PromoteCanary!
	rPostPromote, bodyPostPromote := edgeDo(http.MethodGet, "/cacheable", nil)
	if rPostPromote.Header.Get("X-RawGo-Cache") != "MISS" || !strings.Contains(bodyPostPromote, `"release":"v2.0.0"`) {
		t.Fatalf("expected automatic cache purge on V2 promotion (MISS + v2.0.0), got hdr=%q body=%s",
			rPostPromote.Header.Get("X-RawGo-Cache"), bodyPostPromote)
	}
	// Populate HIT counter on v2.0.0 so /networking UI shows live hits & purges!
	edgeDo(http.MethodGet, "/cacheable", nil)

	// Now deploy faulty V3 canary (returns 500 on /canary-probe) at 85% weight -> auto-rollback + signed incident alert!
	metaV3Bad := `{"framework":"rawnode","composition_mode":"mvc","release":"v3.0.0-bad","unhealthy":false,"schema_version":1,"min_schema_version":1}` + "\n"
	commitV3Bad := commitRepoFiles(t, ctx, repoDir, "feat: release v3.0.0-bad faulty canary", map[string]string{
		"release_meta.json": metaV3Bad,
	})
	deployAndWait(commitV3Bad, 85)

	evalBadOut := runCLI("canary-evaluate", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--samples", "14", "--probe-path", "/canary-probe")
	var evalBad control.CanaryEvaluationResult
	if err := json.Unmarshal([]byte(evalBadOut), &evalBad); err != nil {
		t.Fatalf("decode faulty canary-evaluate: %v\n%s", err, evalBadOut)
	}
	if evalBad.ExecutedAction != "rollback" || evalBad.Environment.CanaryReleaseID != "" || !evalBad.Decision.SLOBreached {
		t.Fatalf("expected automatic fenced canary rollback on 5xx breach, got %+v", evalBad)
	}

	alertMu.Lock()
	gotAlerts := len(alertBodies)
	sigOK := alertSigValid
	var firstAlert string
	if gotAlerts > 0 {
		firstAlert = string(alertBodies[0])
	}
	alertMu.Unlock()
	if gotAlerts == 0 || !sigOK || !strings.Contains(firstAlert, `"canary.auto_rollback"`) {
		t.Fatalf("expected HMAC-verified canary.auto_rollback alert webhook, count=%d sigOK=%v body=%s", gotAlerts, sigOK, firstAlert)
	}

	// Stage a clean V4 25% canary so /deployments UI displays an active <progress value="25" max="100"> meter!
	metaV4Canary := `{"framework":"rawnode","composition_mode":"mvc","release":"v2.1.0-rc1","unhealthy":false,"schema_version":1,"min_schema_version":1}` + "\n"
	commitV4 := commitRepoFiles(t, ctx, repoDir, "feat: release v2.1.0-rc1 progressive canary", map[string]string{
		"release_meta.json": metaV4Canary,
	})
	deployAndWait(commitV4, 25)

	// =========================================================================
	// PILLAR 4: Tamper-Evident Audit Hash Chain & Signed Compliance Packs
	// =========================================================================
	chainSum := svc.VerifyOrgAuditChain(ctx, org.OrgID)
	if !chainSum.Verified || chainSum.VerifiedCount < 10 {
		t.Fatalf("expected verified SHA-256 audit hash chain with >=10 entries, got %+v", chainSum)
	}

	cpRec, err := svc.SignOrgAuditCheckpoint(ctx, admin, org.OrgID)
	if err != nil {
		t.Fatalf("SignOrgAuditCheckpoint: %v", err)
	}
	if cpRec.ThroughSeq == 0 || cpRec.MerkleRootHex == "" || cpRec.SignatureHex == "" {
		t.Fatalf("unexpected audit checkpoint record: %+v", cpRec)
	}

	packPath := filepath.Join(baseDir, "wave6-compliance-pack.json")
	exportSummary := runCLI("compliance-export", "--org-id", org.OrgID, "--out", packPath)
	if !strings.Contains(exportSummary, `"ed25519_verified": true`) {
		t.Fatalf("expected verified compliance-export CLI output, got:\n%s", exportSummary)
	}

	rawPack, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatalf("read exported compliance pack: %v", err)
	}
	if strings.Contains(string(rawPack), initialSecretV1) || strings.Contains(string(rawPack), webhookSecret) {
		t.Fatalf("compliance evidence pack leaked a plaintext secret!")
	}
	var pack control.ComplianceEvidencePack
	if err := json.Unmarshal(rawPack, &pack); err != nil {
		t.Fatalf("unmarshal compliance pack: %v", err)
	}
	if err := control.VerifySignedComplianceEvidencePack(pack); err != nil {
		t.Fatalf("VerifySignedComplianceEvidencePack failed: %v", err)
	}
	if len(pack.SupplyChainAttestations) < 1 || len(pack.BackupReceipts) < 1 || len(pack.SecretRotationPosture) < 1 {
		t.Fatalf("expected SBOM attestations, backup receipts, and secret posture in compliance pack, got attestations=%d backups=%d secrets=%d",
			len(pack.SupplyChainAttestations), len(pack.BackupReceipts), len(pack.SecretRotationPosture))
	}

	// Mutating any field inside the exported compliance pack MUST fail Ed25519 verification!
	tamperedPack := pack
	tamperedPack.AccessControl.MFAEnabledUsers = 999
	if err := control.VerifySignedComplianceEvidencePack(tamperedPack); err == nil {
		t.Fatalf("expected VerifySignedComplianceEvidencePack to reject tampered pack!")
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 5 MIGRATION V10 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave6#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoreDir := filepath.Join(baseDir, "wave6-dr-restored")
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, restoreDir, snapBytes, "Wave6#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCanaryPolicies,
		domain.TableSecretRotationPolicies,
		domain.TableEdgeCachePolicies,
		domain.TableAuditChain,
		domain.TableAuditCheckpoints,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 6 Migration v10 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave6-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: Progressive Canary SLO Gate & Native <progress> Rollout Meter
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('canary-slo-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave6-deployments-canary-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments")
	if progCheck := cdp.evalString(t, `(() => {
		const p = document.querySelector('progress.rf-rollout-progress');
		if (!p) return 'missing-progress';
		const cs = getComputedStyle(p);
		const stepsIn = document.getElementById('cpol-steps');
		const desc = stepsIn?.getAttribute('aria-describedby') || '';
		return JSON.stringify({
			val: p.value,
			max: p.max,
			textInside: p.textContent,
			appearance: cs.appearance,
			overflow: cs.overflow,
			belowFoldCV: getComputedStyle(p.closest('.rf-below-fold-section')).contentVisibility,
			descOnlyHint: desc === 'cpol-steps-hint',
			ariaInvalid: stepsIn?.getAttribute('aria-invalid'),
		});
	})()`); !strings.Contains(progCheck, `"val":25`) || !strings.Contains(progCheck, `"textInside":""`) || !strings.Contains(progCheck, `"belowFoldCV":"auto"`) || !strings.Contains(progCheck, `"descOnlyHint":true`) {
		t.Fatalf("unexpected <progress> / deferred rendering / ARIA validation state on /deployments: %s", progCheck)
	}

	// Verify deferred post-interaction validation dynamically links data-error on blur and clears on fix
	if ariaCheck := cdp.evalString(t, `(() => {
		const el = document.getElementById('cpol-steps');
		el.focus();
		el.value = 'invalid-steps!';
		el.dispatchEvent(new Event('input', { bubbles: true }));
		el.dispatchEvent(new Event('blur', { bubbles: true }));
		const invalidState = {
			ariaInvalid: el.getAttribute('aria-invalid'),
			desc: el.getAttribute('aria-describedby'),
			errHidden: document.getElementById('cpol-steps-err').hidden,
		};
		el.value = '10, 50, 100';
		el.dispatchEvent(new Event('input', { bubbles: true }));
		const recoveredState = {
			ariaInvalid: el.getAttribute('aria-invalid'),
			desc: el.getAttribute('aria-describedby'),
			errHidden: document.getElementById('cpol-steps-err').hidden,
		};
		return JSON.stringify({ invalidState, recoveredState });
	})()`); !strings.Contains(ariaCheck, `"ariaInvalid":"true"`) || !strings.Contains(ariaCheck, `cpol-steps-hint cpol-steps-err`) || !strings.Contains(ariaCheck, `"recoveredState":{"ariaInvalid":"false","desc":"cpol-steps-hint","errHidden":true}`) {
		t.Fatalf("unexpected post-interaction ARIA validation transition: %s", ariaCheck)
	}

	// 2. /profiles: Scheduled Vault Secret Rotation & Dual-Version Grace
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('secret-rot-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave6-profiles-secret-rotation-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /profiles")
	if !strings.Contains(cdp.evalString(t, `document.body.innerText`), "Dual-Key Grace until") {
		t.Fatalf("expected Dual-Key Grace badge on /profiles")
	}

	// 3. /networking: Edge HTTP Microcache, Origin Shield & Instant Purge
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('edge-cache-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	saveShot("after-wave6-networking-edge-cache-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking")
	if netText := cdp.evalString(t, `document.body.innerText`); !strings.Contains(netText, "Auto-Purge") || strings.Contains(netText, "Hits: 0 · Miss: 0") {
		t.Fatalf("expected live non-zero EdgeMicrocache counters and Auto-Purge badge on /networking, got text snippet")
	}

	// 4. /observability: Tamper-Evident Audit Hash Chain & Collapsible <details> Proof
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('audit-chain-compliance-heading')?.scrollIntoView({ behavior: 'instant', block: 'center' }) || ''`)
	// Verify <details class="rf-crypto-disclosure"> starts closed by default, then open it for visual inspection!
	if closedByDefault := cdp.evalString(t, `String(document.querySelector('details.rf-crypto-disclosure')?.open === false)`); closedByDefault != "true" {
		t.Fatalf("expected <details class='rf-crypto-disclosure'> to start closed by default, got %s", closedByDefault)
	}
	cdp.evalString(t, `(() => { const d = document.querySelector('details.rf-crypto-disclosure'); if (d) d.open = true; return ''; })()`)
	saveShot("after-wave6-observability-compliance-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 6 surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('canary-slo-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave6-deployments-canary-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments")

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('secret-rot-policy-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave6-profiles-secret-rotation-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /profiles")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('edge-cache-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave6-networking-edge-cache-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('audit-chain-compliance-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave6-observability-compliance-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability")
}
