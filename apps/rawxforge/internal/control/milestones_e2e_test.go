package control_test

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/auth"
)

func TestQRMatrixV6LAndSVGDataURI(t *testing.T) {
	if _, err := control.EncodeQRMatrixV6L(nil); err == nil {
		t.Fatal("expected empty QR payload to fail")
	}
	if _, err := control.EncodeQRMatrixV6L(make([]byte, 135)); err == nil {
		t.Fatal("expected >134-byte QR payload to fail")
	}

	uri := "otpauth://totp/RawXForge:admin@firstprinciplelab.test?issuer=RawXForge&secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	grid, err := control.EncodeQRMatrixV6L([]byte(uri))
	if err != nil {
		t.Fatalf("EncodeQRMatrixV6L: %v", err)
	}

	// Verify 7x7 finder corners, (34, 34) Version-6 alignment center, timing modules, and dark module (33, 8)
	for _, corner := range [][2]int{{0, 0}, {0, 34}, {34, 0}} {
		r0, c0 := corner[0], corner[1]
		if !grid[r0][c0] || !grid[r0+6][c0+6] || !grid[r0+3][c0+3] || grid[r0+1][c0+1] {
			t.Fatalf("finder pattern invariant failed at (%d, %d)", r0, c0)
		}
	}
	if !grid[34][34] || grid[33][34] || !grid[32][32] {
		t.Fatal("Version 6 alignment pattern at (34, 34) invariant failed")
	}
	if !grid[6][8] || grid[6][9] || !grid[8][6] || grid[9][6] {
		t.Fatal("timing pattern invariant failed")
	}
	if !grid[33][8] {
		t.Fatal("always-dark module (33, 8) must be true")
	}

	dataURI, err := control.EncodeQRSVGDataURI(uri)
	if err != nil {
		t.Fatalf("EncodeQRSVGDataURI: %v", err)
	}
	if !strings.HasPrefix(dataURI, "data:image/svg+xml;base64,") {
		t.Fatalf("unexpected data URI prefix: %s", dataURI[:min(32, len(dataURI))])
	}
	rawSVG, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURI, "data:image/svg+xml;base64,"))
	if err != nil || !strings.Contains(string(rawSVG), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 49 49"`) {
		t.Fatalf("decoded SVG invalid: err=%v svg=%s", err, string(rawSVG))
	}
}

func TestAllFourMilestonesEnvVarsCanaryTOTPMembersAndDisasterRecovery(t *testing.T) {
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
		"ms-admin@firstprinciplelab.test",
		"Milestone Admin",
		"FirstPrinciple#2026!",
		"First Principle Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "ms-prod-host", "local", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	repoDir := filepath.Join(baseDir, "ms-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rc, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/ms-rawnode", "fpl/ms-rawnode", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Milestones Core", "4-milestone verification")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rc.RepoID,
		Name:            "edge-api",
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
		ServerID:         srv.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "prod.rawnode.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Seal a Vault secret so we verify Vault redaction across logs and DR snapshot restore
	secretVal := "s3cr3t_vault_canary_key_998877"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "API_MASTER_KEY", secretVal); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	// Deploy initial v1 release (100% cutover)
	opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	if doneV1, werr := svc.WaitForOperation(wctx, org.OrgID, opV1.OperationID); werr != nil || doneV1.State != domain.OpSucceeded {
		t.Fatalf("v1 deploy failed: %v (%s)", werr, doneV1.ErrorMessage)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "ms-cli-token", domain.RoleAdmin, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-ms-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build ./cmd/rawxforge: %v (%s)", berr, string(out))
	}
	runCLI := func(args ...string) string {
		t.Helper()
		c := exec.CommandContext(wctx, cliBin, args...)
		c.Env = append(os.Environ(),
			"RAWXFORGE_URL="+baseURL,
			"RAWXFORGE_TOKEN="+cliTokRaw,
		)
		out, cerr := c.CombinedOutput()
		if cerr != nil {
			t.Fatalf("rawxforge %v failed: %v\noutput: %s", args, cerr, string(out))
		}
		return string(out)
	}

	// =========================================================================
	// MILESTONE 1: Runtime EnvVars, Zero-Rebuild Graceful Restart & Live App Logs
	// =========================================================================
	if _, _, badErr := svc.UpsertEnvironmentVar(ctx, admin, org.OrgID, prodEnv.EnvID, "LD_PRELOAD", "/tmp/bad.so", false); badErr == nil {
		t.Fatal("expected LD_PRELOAD env key override to be rejected")
	}
	if _, _, badErr := svc.UpsertEnvironmentVar(ctx, admin, org.OrgID, prodEnv.EnvID, "API_MASTER_KEY", "plain", false); badErr == nil {
		t.Fatal("expected overwriting Vault secret key via non-secret EnvVars to be rejected")
	}

	envSetOut := runCLI("env-set", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--key", "FEATURE_TIER", "--value", "enterprise", "--restart")
	if !strings.Contains(envSetOut, `"FEATURE_TIER": "enterprise"`) || !strings.Contains(envSetOut, `"health_summary": "http=ok`) {
		t.Fatalf("unexpected CLI env-set --restart output:\n%s", envSetOut)
	}

	restartOut := runCLI("restart", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID)
	if !strings.Contains(restartOut, `"health_summary": "http=ok`) {
		t.Fatalf("unexpected CLI restart output:\n%s", restartOut)
	}

	liveInsp, err := svc.InspectLiveEnvironment(ctx, admin, org.OrgID, prodEnv.EnvID, 50)
	if err != nil || !liveInsp.LiveHealthy {
		t.Fatalf("InspectLiveEnvironment failed: %+v err=%v", liveInsp, err)
	}
	for _, line := range liveInsp.RecentLogs {
		if strings.Contains(line, secretVal) {
			t.Fatalf("Vault secret leaked in live workload logs: %q", line)
		}
	}

	// =========================================================================
	// MILESTONE 2: Weighted Canary Rollouts (25% -> 50% -> Promote 100% & Abort)
	// =========================================================================
	if _, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1); err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	canaryDeployOut := runCLI("deploy", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--branch", "main", "--canary", "25", "--wait")
	if !strings.Contains(canaryDeployOut, `"canary_weight_pct": 25`) {
		t.Fatalf("expected 25%% canary deployment result summary, got:\n%s", canaryDeployOut)
	}

	sampleEdgeVersions := func(total int) map[string]int {
		t.Helper()
		counts := make(map[string]int)
		httpCli := &http.Client{Timeout: 2 * time.Second}
		for i := 0; i < total; i++ {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ha.HTTPAddr+"/version", nil)
			req.Host = prodEnv.Domain
			resp, err := httpCli.Do(req)
			if err != nil {
				t.Fatalf("edge /version request #%d failed: %v", i, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var doc struct {
				Release string `json:"release"`
			}
			_ = json.Unmarshal(body, &doc)
			counts[doc.Release]++
		}
		return counts
	}

	// Smooth Weighted Round-Robin (75 : 25) over 40 requests -> exact 30 v1.0.0, 10 v2.0.0!
	split25 := sampleEdgeVersions(40)
	if split25["v1.0.0"] != 30 || split25["v2.0.0"] != 10 {
		t.Fatalf("expected exact 75/25 SWRR traffic split (30 v1.0.0, 10 v2.0.0), got %v", split25)
	}

	// Adjust live canary weight to 50% via CLI -> over 20 requests expect 10 v1.0.0, 10 v2.0.0!
	runCLI("canary", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--weight", "50")
	split50 := sampleEdgeVersions(20)
	if split50["v1.0.0"] != 10 || split50["v2.0.0"] != 10 {
		t.Fatalf("expected exact 50/50 SWRR traffic split (10 v1.0.0, 10 v2.0.0), got %v", split50)
	}

	// Capture Real-Chrome screenshots of /deployments with active 50% Canary Split + Live App Logs!
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'ms-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID+"&logs_env_id="+prodEnv.EnvID)
	saveShot("after-m12-deployments-canary-1440x900.png")
	depCheck := cdp.evalString(t, `(() => {
		const noOverflow = document.documentElement.scrollWidth <= window.innerWidth + 1;
		const hasCanary = Boolean(document.querySelector('[data-rf-canary-strip]'));
		const hasProg = document.querySelector('progress.rf-canary-progress')?.getAttribute('value') === '50';
		const hasLogs = Boolean(document.getElementById('live-app-logs'));
		return [noOverflow, hasCanary, hasProg, hasLogs].join('|');
	})()`)
	if depCheck != "true|true|true|true" {
		t.Fatalf("unexpected /deployments canary+logs render: %s", depCheck)
	}
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-m12-deployments-canary-390x844.png")
	if mobOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`); mobOverflow != "true" {
		t.Fatalf("horizontal overflow on mobile /deployments: %s", mobOverflow)
	}

	// Promote canary to 100% -> all 20 requests serve v2.0.0!
	runCLI("canary", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--promote")
	split100 := sampleEdgeVersions(20)
	if split100["v2.0.0"] != 20 {
		t.Fatalf("expected 100%% v2.0.0 after canary promote, got %v", split100)
	}

	// Stage v3.0.0 at 10% canary, then abort -> 100% traffic returns to v2.0.0!
	if _, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v3.0.0", false, 1, 1); err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3.0.0): %v", err)
	}
	runCLI("deploy", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--branch", "main", "--canary", "10", "--wait")
	runCLI("canary", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--abort")
	afterAbort := sampleEdgeVersions(20)
	if afterAbort["v2.0.0"] != 20 {
		t.Fatalf("expected 100%% v2.0.0 after canary abort, got %v", afterAbort)
	}

	// =========================================================================
	// MILESTONE 3: TOTP 2FA (Pure-Go QR SVG), Recovery Codes, Member Lifecycle & Epoch Revocation
	// =========================================================================
	collab, err := svc.RegisterAdditionalUser(ctx, "ms-collab@firstprinciplelab.test", "Collab Operator", "CollabPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser: %v", err)
	}
	collabMem, err := svc.AddMember(ctx, admin, org.OrgID, collab.Email, domain.RoleOperator)
	if err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	updatedMem, err := svc.UpdateMemberRole(ctx, admin, org.OrgID, collabMem.MembershipID, domain.RoleAdmin)
	if err != nil || updatedMem.Role != domain.RoleAdmin {
		t.Fatalf("UpdateMemberRole: %+v err=%v", updatedMem, err)
	}

	// Sole-owner protection: admin is the sole owner of org, so demoting or removing admin's membership must fail!
	adminOrgsMems, _ := svc.UpdateMemberRole(ctx, admin, org.OrgID, "nonexistent", domain.RoleViewer)
	_ = adminOrgsMems
	// Find admin's membership ID via RemoveMember/UpdateMemberRole guard check
	_, ownerMem, _ := svc.AuthorizeOrg(ctx, admin, org.OrgID, domain.RoleOwner, "test.check")
	if _, demoteErr := svc.UpdateMemberRole(ctx, admin, org.OrgID, ownerMem.MembershipID, domain.RoleAdmin); demoteErr == nil {
		t.Fatal("expected sole-owner demotion to be rejected")
	}
	if remOwnerErr := svc.RemoveMember(ctx, admin, org.OrgID, ownerMem.MembershipID); remOwnerErr == nil {
		t.Fatal("expected sole-owner removal to be rejected")
	}
	if err := svc.RemoveMember(ctx, admin, org.OrgID, collabMem.MembershipID); err != nil {
		t.Fatalf("RemoveMember(collab): %v", err)
	}

	// Issue a pre-revocation JWT, then verify RevokeOtherSessions invalidates it while keeping current browser session alive!
	_, staleJWT, err := svc.AuthenticatePassword(ctx, admin.Email, "FirstPrinciple#2026!")
	if err != nil || staleJWT == "" {
		t.Fatalf("AuthenticatePassword before MFA: %v", err)
	}

	// Begin TOTP setup in Real Chrome on /organizations and verify SVG QR renders cleanly (zero #ZgotmplZ!)
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('form[action^="/account/mfa/begin"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	saveShot("after-m3-organizations-qr-setup-1440x900.png")

	qrInfo := cdp.evalString(t, `(() => {
		const img = document.querySelector('img.rf-qr-img');
		const secret = document.getElementById('totp-manual-secret')?.textContent.trim() || '';
		if (!img) return 'missing';
		return [img.src.startsWith('data:image/svg+xml;base64,'), img.complete && img.naturalWidth > 0, secret].join('|');
	})()`)
	parts := strings.SplitN(qrInfo, "|", 3)
	if len(parts) != 3 || parts[0] != "true" || parts[1] != "true" || len(parts[2]) < 16 {
		t.Fatalf("expected valid rendered QR SVG data URI and Base32 secret, got %q", qrInfo)
	}
	totpSecret := parts[2]

	// Compute live 6-digit RFC 6238 code and confirm 2FA in Real Chrome!
	liveCode, _, err := auth.GenerateTOTPCode(totpSecret, time.Now().UTC(), 30, 6)
	if err != nil {
		t.Fatalf("GenerateTOTPCode: %v", err)
	}
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('totp-confirm-code').value = `+jsonQuote(liveCode)+`;
		document.querySelector('form[action^="/account/mfa/confirm"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	saveShot("after-m3-organizations-recovery-codes-1440x900.png")

	recoveryRaw := cdp.evalString(t, `(() => {
		const spans = [...document.querySelectorAll('#mfa-recovery-codes-list span')].map(el => el.textContent.trim()).filter(Boolean);
		return spans.join(',');
	})()`)
	recoveryCodes := strings.Split(recoveryRaw, ",")
	if len(recoveryCodes) != 8 {
		t.Fatalf("expected 8 single-use recovery codes displayed once, got %d (%q)", len(recoveryCodes), recoveryRaw)
	}

	// Anti-replay: reusing the exact same TOTP step immediately must be rejected!
	if _, _, replayErr := svc.VerifyUserMFA(ctx, admin.UserID, liveCode); replayErr == nil {
		t.Fatal("expected replayed TOTP code in same 30s step to be rejected")
	}

	// Trigger RevokeOtherSessions via UI form and confirm staleJWT gets 401 while browser stays signed in!
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('[data-rf-open-dialog="revoke-sess-dlg"]').click();
		document.querySelector('#revoke-sess-dlg form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	if stillLoggedIn := cdp.evalString(t, `window.location.pathname`); stillLoggedIn != "/organizations" {
		t.Fatalf("expected active browser session to stay signed in on /organizations, got %s", stillLoggedIn)
	}
	staleReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/organizations", nil)
	staleReq.Header.Set("Authorization", "Bearer "+staleJWT)
	staleResp, err := http.DefaultClient.Do(staleReq)
	if err != nil || staleResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected pre-revocation JWT to be rejected with 401 after RevokeOtherSessions, got %v (err=%v)", staleResp, err)
	}
	_ = staleResp.Body.Close()

	// Sign out -> sign in with password -> redirected to /login/mfa -> inspect single-input OTP markup -> sign in via single-use recovery code!
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('form[action="/logout"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'ms-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	saveShot("after-m3-login-mfa-1440x900.png")

	mfaDOMCheck := cdp.evalString(t, `(() => {
		const path = window.location.pathname;
		const inputs = document.querySelectorAll('form[action="/login/mfa"] input:not([type="hidden"])');
		const inp = document.getElementById('mfa-code');
		const hint = document.getElementById('mfa-format-hint');
		const hintAbove = Boolean(inp && hint && hint.getBoundingClientRect().bottom <= inp.getBoundingClientRect().top + 2);
		return [
			path,
			inputs.length,
			inp?.getAttribute('type'),
			inp?.getAttribute('inputmode'),
			inp?.getAttribute('autocomplete'),
			hintAbove,
		].join('|');
	})()`)
	if mfaDOMCheck != "/login/mfa|1|text|numeric|one-time-code|true" {
		t.Fatalf("unexpected /login/mfa DOM semantics: %s", mfaDOMCheck)
	}

	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/login/mfa")
	saveShot("after-m3-login-mfa-390x844.png")

	// Switch to recovery code mode and consume recoveryCodes[0]
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login/mfa?mode=recovery")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('mfa-recovery-code').value = `+jsonQuote(recoveryCodes[0])+`;
		document.querySelector('form[action="/login/mfa"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	if landed := cdp.evalString(t, `window.location.pathname`); landed != "/" {
		t.Fatalf("expected recovery-code MFA login to land on /, got %s", landed)
	}
	// Re-using consumed recoveryCodes[0] must fail!
	if _, _, reuseErr := svc.VerifyUserMFA(ctx, admin.UserID, recoveryCodes[0]); reuseErr == nil {
		t.Fatal("expected consumed single-use recovery code to be rejected on second use")
	}

	// =========================================================================
	// MILESTONE 4: Self-Hosting Kit & Encrypted Control-Plane Disaster Recovery
	// =========================================================================
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	saveShot("after-m4-billing-dr-1440x900.png")
	billingCheck := cdp.evalString(t, `(() => {
		const noOverflow = document.documentElement.scrollWidth <= window.innerWidth + 1;
		const drCard = document.getElementById('self-host-dr-card');
		const offCard = drCard?.closest('.row')?.querySelector('.card');
		const aligned = Boolean(drCard && offCard && Math.abs(drCard.getBoundingClientRect().height - offCard.getBoundingClientRect().height) <= 2);
		return [noOverflow, Boolean(drCard), aligned].join('|');
	})()`)
	if billingCheck != "true|true|true" {
		t.Fatalf("unexpected /billing self-host+DR card alignment: %s", billingCheck)
	}
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	saveShot("after-m4-billing-dr-390x844.png")

	// Verify `rawxforge self-host-kit` CLI archive contents
	kitPath := filepath.Join(baseDir, "self-host-kit.tar.gz")
	kitOut := runCLI("self-host-kit", "--domain", "forge.firstprinciplelab.dev", "--out", kitPath)
	var kitMeta struct {
		SHA256 string `json:"sha256"`
	}
	_ = json.Unmarshal([]byte(kitOut), &kitMeta)
	kitBytes, err := os.ReadFile(kitPath)
	if err != nil {
		t.Fatalf("read self-host-kit.tar.gz: %v", err)
	}
	kitExtractDir := filepath.Join(baseDir, "kit-extracted")
	if _, err := profiles.ExtractVerifiedTarGz(kitBytes, kitMeta.SHA256, kitExtractDir); err != nil {
		t.Fatalf("ExtractVerifiedTarGz(self-host-kit): %v", err)
	}
	for _, rel := range []string{
		"systemd/rawxforge.service",
		"caddy/Caddyfile",
		"config/rawxforge.env.example",
		"scripts/install-control-plane.sh",
		"scripts/daily-dr-snapshot.sh",
		"README.md",
	} {
		if _, serr := os.Stat(filepath.Join(kitExtractDir, rel)); serr != nil {
			t.Fatalf("self-host-kit missing %s: %v", rel, serr)
		}
	}

	// Export encrypted control-plane snapshot, verify wrong passphrase & tamper rejection, then restore into fresh DataDir!
	pass := "DR-SuperSecret-Passphrase-2026!"
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, pass)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	if bytesContainsPlain(snapBytes, secretVal) || bytesContainsPlain(snapBytes, totpSecret) {
		t.Fatal("encrypted DR snapshot leaked plaintext Vault or TOTP secret")
	}

	freshDirBad := filepath.Join(baseDir, "restored-bad")
	if _, badPassErr := control.RestoreControlPlaneSnapshot(ctx, freshDirBad, snapBytes, "Wrong-Passphrase-1234!"); badPassErr == nil {
		t.Fatal("expected wrong passphrase to fail AES-256-GCM snapshot decryption")
	}
	tampered := append([]byte(nil), snapBytes...)
	tampered[len(tampered)-8] ^= 0xff
	if _, tamperErr := control.RestoreControlPlaneSnapshot(ctx, freshDirBad, tampered, pass); tamperErr == nil {
		t.Fatal("expected tampered ciphertext to fail AES-256-GCM authentication")
	}

	snapFile := filepath.Join(baseDir, "cp-backup.rfdr")
	if err := os.WriteFile(snapFile, snapBytes, 0o600); err != nil {
		t.Fatalf("write snapFile: %v", err)
	}
	restoredDataDir := filepath.Join(baseDir, "restored-control-plane")
	restoreCLIOut := runCLI("snapshot-restore", "--in", snapFile, "--target-data-dir", restoredDataDir, "--passphrase", pass)
	if !strings.Contains(restoreCLIOut, `"ok": true`) {
		t.Fatalf("unexpected CLI snapshot-restore output:\n%s", restoreCLIOut)
	}

	// Boot a brand-new control.Service on restoredDataDir and verify full state + Vault secrets + Ed25519 builder key!
	restoredSvc, err := control.New(control.Options{
		AppRoot:            svc.AppRoot,
		RawGoRoot:          svc.RawGoRoot,
		DataDir:            restoredDataDir,
		HTTPAddr:           "127.0.0.1:0",
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New on restoredDataDir failed: %v", err)
	}
	defer func() { _ = restoredSvc.Shutdown(context.Background()) }()

	if hex.EncodeToString(restoredSvc.BuilderPublicKey()) != hex.EncodeToString(svc.BuilderPublicKey()) {
		t.Fatalf("restored builder Ed25519 public key mismatch: got %x want %x", restoredSvc.BuilderPublicKey(), svc.BuilderPublicKey())
	}
	restoredOrgs := restoredSvc.ListUserOrganizations(ctx, admin.UserID)
	if len(restoredOrgs) != 1 || restoredOrgs[0].OrgID != org.OrgID {
		t.Fatalf("expected restored organization %s, got %+v", org.OrgID, restoredOrgs)
	}
	// Verify second recovery code (recoveryCodes[1]) works on the restored control plane (proving Vault + User state survived!)
	if _, restoredJWT, merr := restoredSvc.AuthenticateWithMFA(ctx, admin.Email, "FirstPrinciple#2026!", recoveryCodes[1]); merr != nil || restoredJWT == "" {
		t.Fatalf("expected AuthenticateWithMFA with remaining recovery code to succeed on restored control plane: err=%v", merr)
	}

	cdp.assertZeroBrowserErrors(t)
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func bytesContainsPlain(haystack []byte, needle string) bool {
	return needle != "" && strings.Contains(string(haystack), needle)
}
