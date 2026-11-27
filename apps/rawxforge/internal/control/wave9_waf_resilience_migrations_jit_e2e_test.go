package control_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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

func TestWave9EdgeWAFAdaptiveResiliencePreCutoverMigrationsAndJITAuditLeases(t *testing.T) {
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
		"wave9-admin@firstprinciplelab.test",
		"Defense & Governance Lead",
		"FirstPrinciple#2026!",
		"First Principle Shield Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "shield-edge-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave9-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave9-cli")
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

	// Signed incident webhook sink for waf.threat_spike, iam.jit_granted, and iam.jit_revoked
	const webhookSecret = "whsec_wave9_defense_alert_2026"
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

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "WAF & JIT Audit Sink", alertSrv.URL, webhookSecret,
		[]string{"waf.threat_spike", "iam.jit_granted", "iam.jit_revoked"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}

	// Materialize RawNode MVC repository with /slow-hold and /fail-502 endpoints to exercise bulkhead + circuit breaker
	repoDir := filepath.Join(baseDir, "wave9-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	origMJSBytes, err := os.ReadFile(filepath.Join(repoDir, "server.mjs"))
	if err != nil {
		t.Fatalf("read server.mjs: %v", err)
	}
	wave9Routes := `
app.get('/slow-hold', (_req, res) => {
  setTimeout(() => res.status(200).json({ ok: true, slow: true }), 260);
});
app.get('/fail-502', (_req, res) => res.status(502).json({ error: 'simulated upstream failure' }));
`
	v1MJS := strings.Replace(string(origMJSBytes), "const nodeHandler = rawnodeHttpMod.createNodeHandler(app);", wave9Routes+"\nconst nodeHandler = rawnodeHttpMod.createNodeHandler(app);", 1)
	commitV1 := commitRepoFiles(t, ctx, repoDir, "feat: wave9 defense & resilience routes", map[string]string{"server.mjs": v1MJS})

	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave9-shield-api", "fpl/wave9-shield-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 9 Zero-Trust Edge", "OWASP WAF, Adaptive Resilience, SQL Gate & JIT IAM")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "shield-gateway-api",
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
		Domain:           "wave9.shield.local",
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

	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV1,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment v1: %v", err)
	}
	waitOp(opInit.OperationID)

	sendEdge := func(path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+path, nil)
		req.Host = "wave9.shield.local"
		resp, rErr := http.DefaultClient.Do(req)
		if rErr != nil {
			t.Fatalf("GET %s: %v", path, rErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(raw)
	}

	// =========================================================================
	// PILLAR 1: Edge OWASP-Core WAF (Monitor -> Enforce + Forensics + Webhook)
	// =========================================================================
	runCLI("waf-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--mode", "monitor",
		"--threshold", "40",
	)
	monResp, _ := sendEdge("/?q=1'+OR+1=1--")
	if monResp.StatusCode != http.StatusOK || monResp.Header.Get("X-RawGo-WAF-Action") != "monitored" {
		t.Fatalf("expected WAF monitor mode 200 with X-RawGo-WAF-Action=monitored, got status=%d hdr=%s", monResp.StatusCode, monResp.Header.Get("X-RawGo-WAF-Action"))
	}

	runCLI("waf-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--mode", "enforce",
		"--threshold", "40",
		"--allow-ips", "10.77.0.0/16",
	)
	for _, atkPath := range []string{
		"/?id=1+UNION+SELECT+password+FROM+users",
		"/?bio=<script>alert(1)</script>",
		"/?url=http://169.254.169.254/latest/meta-data/",
		"/assets/%2e%2e/%2e%2e/etc/passwd",
	} {
		atkResp, _ := sendEdge(atkPath)
		if atkResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected WAF enforce 403 for %s, got %d", atkPath, atkResp.StatusCode)
		}
	}
	wafOut := runCLI("waf-events", "--org-id", org.OrgID)
	if !strings.Contains(wafOut, `"blocked_requests":4`) && !strings.Contains(wafOut, `"blocked_requests": 4`) {
		t.Fatalf("expected 4 blocked WAF requests in waf-events output:\n%s", wafOut)
	}

	// =========================================================================
	// PILLAR 2: Adaptive Circuit Breakers & Bulkhead Concurrency Shedding
	// =========================================================================
	runCLI("resilience-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--max-in-flight", "1",
		"--consecutive-failures", "2",
		"--cooldown-ms", "150",
		"--retry-after", "9",
	)

	var slowWG sync.WaitGroup
	slowWG.Add(1)
	go func() {
		defer slowWG.Done()
		sendEdge("/slow-hold")
	}()
	time.Sleep(55 * time.Millisecond)

	shedResp, _ := sendEdge("/health")
	if shedResp.StatusCode != http.StatusServiceUnavailable || shedResp.Header.Get("X-RawGo-Resilience-Shed") != "bulkhead_full" || shedResp.Header.Get("Retry-After") != "9" {
		t.Fatalf("expected 503 bulkhead_full with Retry-After=9, got status=%d shed=%s retry=%s", shedResp.StatusCode, shedResp.Header.Get("X-RawGo-Resilience-Shed"), shedResp.Header.Get("Retry-After"))
	}
	slowWG.Wait()

	// Trip circuit breaker with 2 consecutive 502 responses, verify 3rd fast-fails with circuit_open, then recover!
	for i := 0; i < 2; i++ {
		r502, _ := sendEdge("/fail-502")
		if r502.StatusCode != http.StatusBadGateway {
			t.Fatalf("expected 502 from /fail-502, got %d", r502.StatusCode)
		}
	}
	cbFastFail, _ := sendEdge("/")
	if cbFastFail.StatusCode != http.StatusServiceUnavailable || cbFastFail.Header.Get("X-RawGo-Resilience-Shed") != "circuit_open" {
		t.Fatalf("expected 503 circuit_open fast-fail, got status=%d shed=%s", cbFastFail.StatusCode, cbFastFail.Header.Get("X-RawGo-Resilience-Shed"))
	}
	time.Sleep(180 * time.Millisecond)
	recovResp, _ := sendEdge("/")
	if recovResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 recovery probe after cooldown, got %d", recovResp.StatusCode)
	}
	// Restore generous bulkhead for subsequent checks
	runCLI("resilience-policy",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--max-in-flight", "32",
		"--consecutive-failures", "4",
		"--cooldown-ms", "5000",
		"--retry-after", "5",
	)

	// =========================================================================
	// PILLAR 3: Fenced Pre-Cutover Schema Migration Gate & Checksum Drift Guard
	// =========================================================================
	const migSecret = "mig_vault_db_super_secret_2026"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "DB_MIGRATION_SECRET", migSecret); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	// 1. Destructive DROP COLUMN is blocked when AllowDestructive is false
	if _, _, err := svc.RegisterOrRunSchemaMigration(ctx, admin, control.RegisterSchemaMigrationInput{
		OrgID:   org.OrgID,
		EnvID:   prodEnv.EnvID,
		Version: "202611190050",
		Name:    "unsafe_drop_col",
		UpSQL:   "ALTER TABLE accounts DROP COLUMN legacy_secret;",
	}); err == nil {
		t.Fatal("expected destructive DROP COLUMN migration to be blocked without AllowDestructive")
	}
	// Clean up blocked test row or leave a real safe pending migration next:
	// Wait — if 202611190050 is saved as blocked_hazard, let's approve/override 202611190050 with safe expand SQL so we test pending -> applied!
	migRec, _, err := svc.RegisterOrRunSchemaMigration(ctx, admin, control.RegisterSchemaMigrationInput{
		OrgID:      org.OrgID,
		EnvID:      prodEnv.EnvID,
		Version:    "202611190050",
		Name:       "expand_audit_ledger",
		UpSQL:      "CREATE TABLE IF NOT EXISTS shield_audit_ledger (id TEXT PRIMARY KEY, created_at TEXT NOT NULL);",
		Command:    "/usr/bin/env",
		ExecuteNow: false,
	})
	if err != nil || migRec.State != "verified_pending" {
		t.Fatalf("expected verified_pending migration, got rec=%+v err=%v", migRec, err)
	}

	// 2. While migration is verified_pending (not yet applied), TriggerDeployment is gated!
	commitV2 := commitRepoFiles(t, ctx, repoDir, "feat: v2 gated by pending schema migration", map[string]string{"README.md": "# Wave 9 Shield v2\n"})
	if _, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV2,
	}); err == nil || !strings.Contains(err.Error(), "pre-cutover schema migration gate") {
		t.Fatalf("expected TriggerDeployment blocked by unapplied schema migration, got %v", err)
	}

	// 3. Execute migration on fenced host; verify Vault secret scrubbed & deployment unblocked!
	appliedMig, err := svc.ExecuteSchemaMigration(ctx, admin, org.OrgID, migRec.MigrationID)
	if err != nil || appliedMig.State != "applied" || appliedMig.FencingToken < 1 {
		t.Fatalf("ExecuteSchemaMigration failed: rec=%+v err=%v", appliedMig, err)
	}
	if strings.Contains(appliedMig.LastOutput, migSecret) {
		t.Fatal("Vault secret leaked in schema migration output")
	}

	opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     prodEnv.EnvID,
		Branch:    "main",
		CommitSHA: commitV2,
	})
	if err != nil {
		t.Fatalf("expected TriggerDeployment unblocked after migration applied, got %v", err)
	}
	waitOp(opV2.OperationID)

	// 4. Attempting to mutate already-applied migration 202611190050 triggers SHA-256 checksum_drift!
	if _, gateDrift, err := svc.RegisterOrRunSchemaMigration(ctx, admin, control.RegisterSchemaMigrationInput{
		OrgID:   org.OrgID,
		EnvID:   prodEnv.EnvID,
		Version: "202611190050",
		Name:    "expand_audit_ledger",
		UpSQL:   "CREATE TABLE shield_audit_ledger (id TEXT PRIMARY KEY, tampered INT);",
	}); err == nil || len(gateDrift.ChecksumDrifts) != 1 {
		t.Fatalf("expected SHA-256 checksum drift error on mutated applied migration, got gate=%+v err=%v", gateDrift, err)
	}
	// Restore clean applied checksum on 202611190050 and register a second clean applied migration via CLI
	if _, _, err := svc.RegisterOrRunSchemaMigration(ctx, admin, control.RegisterSchemaMigrationInput{
		OrgID:   org.OrgID,
		EnvID:   prodEnv.EnvID,
		Version: "202611190050",
		Name:    "expand_audit_ledger",
		UpSQL:   "CREATE TABLE IF NOT EXISTS shield_audit_ledger (id TEXT PRIMARY KEY, created_at TEXT NOT NULL);",
	}); err != nil {
		t.Fatalf("restore clean checksum: %v", err)
	}
	runCLI("db-migrate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--version", "202611190200",
		"--name", "add_ledger_actor_idx",
		"--up-sql", "CREATE INDEX IF NOT EXISTS idx_shield_actor ON shield_audit_ledger (created_at);",
		"--cmd", "/usr/bin/env",
		"--execute-now",
	)

	// =========================================================================
	// PILLAR 4: Just-In-Time (JIT) Ephemeral Privilege Elevation & Revocation
	// =========================================================================
	viewerUser, err := svc.RegisterAdditionalUser(ctx, "wave9-viewer@firstprinciplelab.test", "On-Call Responder", "FirstPrinciple#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser: %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org.OrgID, viewerUser.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember viewer: %v", err)
	}

	// 1. Viewer cannot create a project prior to JIT elevation.
	if _, err := svc.CreateProject(ctx, viewerUser, org.OrgID, "Denied Viewer Project", "should fail"); !errors.Is(err, control.ErrInsufficientRole) {
		t.Fatalf("expected ErrInsufficientRole for viewer before JIT grant, got %v", err)
	}

	// 2. Viewer requests a 30m admin JIT grant; self-approval is rejected.
	jitReq, err := svc.RequestJITAccessGrant(ctx, viewerUser, control.RequestJITGrantInput{
		OrgID:         org.OrgID,
		ElevatedRole:  domain.RoleAdmin,
		TicketRef:     "INC-9042",
		Justification: "Emergency webhook rotation and edge resilience tuning",
		TTLMinutes:    30,
	})
	if err != nil || jitReq.Status != "pending_approval" {
		t.Fatalf("RequestJITAccessGrant failed: rec=%+v err=%v", jitReq, err)
	}
	if _, err := svc.ApproveJITAccessGrant(ctx, viewerUser, org.OrgID, jitReq.GrantID); err == nil {
		t.Fatal("expected viewer self-approval of JIT grant to be rejected")
	}

	// 3. Owner approves via CLI (`jit-approve`); viewer now succeeds at CreateProject via AuthorizeOrg JIT verification!
	runCLI("jit-approve", "--org-id", org.OrgID, "--grant-id", jitReq.GrantID)

	if _, err := svc.CreateProject(ctx, viewerUser, org.OrgID, "JIT Elevated Recovery Workspace", "created under verified HMAC JIT lease"); err != nil {
		t.Fatalf("expected viewer elevated via active JIT lease to succeed at CreateProject, got %v", err)
	}

	// 4.Also request a second active break-glass lease by admin so UI displays an active lease alongside a revoked one!
	runCLI("jit-request",
		"--org-id", org.OrgID,
		"--role", "admin",
		"--ticket", "SEV1-9100",
		"--reason", "Active break-glass incident bridge verification",
		"--ttl-min", "60",
		"--break-glass",
	)

	// 5. Revoke viewer's JIT grant via CLI (`jit-revoke`); viewer is immediately denied CreateProject again!
	runCLI("jit-revoke", "--org-id", org.OrgID, "--grant-id", jitReq.GrantID)
	if _, err := svc.CreateProject(ctx, viewerUser, org.OrgID, "Post-Revoke Project", "must fail"); !errors.Is(err, control.ErrInsufficientRole) {
		t.Fatalf("expected immediate ErrInsufficientRole after JIT revocation, got %v", err)
	}

	// Verify signed incident webhooks fired for waf.threat_spike, iam.jit_granted, and iam.jit_revoked!
	alertMu.Lock()
	var gotWAF, gotJITGrant, gotJITRevoke bool
	for _, ev := range alertEvents {
		switch ev {
		case "waf.threat_spike":
			gotWAF = true
		case "iam.jit_granted":
			gotJITGrant = true
		case "iam.jit_revoked":
			gotJITRevoke = true
		}
	}
	sigOK := alertSigOK
	alertMu.Unlock()
	if !sigOK || !gotWAF || !gotJITGrant || !gotJITRevoke {
		t.Fatalf("expected HMAC-verified waf.threat_spike, iam.jit_granted, and iam.jit_revoked webhooks; sig=%v events=%v", sigOK, alertEvents)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V13 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave9#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave9-dr-restored"), snapBytes, "Wave9#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableEdgeWAFPolicies,
		domain.TableResiliencePolicies,
		domain.TableSchemaMigrations,
		domain.TableJITGrants,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 9 Migration v13 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave9-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: Edge OWASP-Core WAF + Accordion Forensics & Adaptive Resilience Guards
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('edge-waf-heading')?.closest('.card')?.scrollIntoView({ behavior: 'instant', block: 'end' }) || ''`)
	saveShot("after-wave9-networking-waf-resilience-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking waf+resilience")

	// 2. /deployments: Pre-Cutover Schema Migration Gate + Auto-Fitting Textarea + Checksum Accordion
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('schema-migration-heading')?.closest('.card')?.scrollIntoView({ behavior: 'instant', block: 'end' }) || ''`)
	saveShot("after-wave9-deployments-migrations-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments schema migrations")

	// 3. /organizations: Just-In-Time (JIT) Ephemeral Privilege Leases + Synchronized :user-invalid / aria-invalid
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('jit-access-heading')?.closest('.card')?.scrollIntoView({ behavior: 'instant', block: 'end' }) || ''`)
	saveShot("after-wave9-organizations-jit-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations jit")

	initialState := cdp.evalString(t, `(() => {
		const ta = document.getElementById('jit-justification');
		if (!ta) return 'missing';
		ta.focus();
		return JSON.stringify({
			initialAria: ta.getAttribute('aria-invalid'),
			initialDesc: ta.getAttribute('aria-describedby') || '',
			fieldSizing: getComputedStyle(ta).fieldSizing || 'fallback',
		});
	})()`)
	cdp.call(t, "Input.insertText", map[string]any{"text": "short"})
	invalidState := cdp.evalString(t, `(() => {
		const ta = document.getElementById('jit-justification');
		const tk = document.getElementById('jit-ticket');
		tk?.focus();
		return JSON.stringify({
			userInvalid: ta.matches(':user-invalid'),
			invalidAria: ta.getAttribute('aria-invalid'),
			invalidDesc: ta.getAttribute('aria-describedby') || '',
		});
	})()`)
	cdp.evalString(t, `document.getElementById('jit-justification')?.focus() || ''`)
	cdp.call(t, "Input.insertText", map[string]any{"text": " — expanded valid audit justification."})
	clearedState := cdp.evalString(t, `(() => {
		const ta = document.getElementById('jit-justification');
		return JSON.stringify({
			clearedAria: ta.getAttribute('aria-invalid'),
			clearedDesc: ta.getAttribute('aria-describedby') || '',
		});
	})()`)
	if !strings.Contains(initialState, `"initialAria":"false"`) ||
		!strings.Contains(invalidState, `"invalidAria":"true"`) ||
		!strings.Contains(invalidState, `"invalidDesc":"jit-justification-err"`) ||
		!strings.Contains(clearedState, `"clearedAria":"false"`) {
		t.Fatalf("unexpected synchronized aria-invalid/:user-invalid behavior: init=%s inv=%s clr=%s", initialState, invalidState, clearedState)
	}
	saveShot("after-wave9-organizations-jit-valid-1440x900.png")

	// Mobile 390x844 captures & overflow verification across all Wave 9 surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('edge-waf-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave9-networking-waf-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking waf")

	cdp.evalString(t, `document.getElementById('edge-resilience-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave9-networking-resilience-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking resilience")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('schema-migration-ledger-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave9-deployments-migrations-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments migrations")
	if ok := cdp.evalString(t, `String([...document.querySelectorAll('.rf-accordion > details > summary')].every((s) => s.scrollWidth <= s.clientWidth + 1))`); ok != "true" {
		t.Fatalf("expected zero horizontal clipping inside .rf-accordion summary on 390x844")
	}

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	cdp.evalString(t, `document.getElementById('jit-ledger-heading')?.scrollIntoView({ behavior: 'instant', block: 'start' }) || ''`)
	saveShot("after-wave9-organizations-jit-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations jit")
}
