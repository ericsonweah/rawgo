package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestWave18SMTFirewallORAMVaultWassersteinCanaryAndPetriRunbooks(t *testing.T) {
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
		"wave18-admin@firstprinciplelab.test",
		"SMT, Path-ORAM, Sinkhorn OT & Petri Architect",
		"FirstPrinciple#2026!",
		"First Principle Formal Verification Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "formal-verifier-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave18-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave18-cli")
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

	// Materialize and deploy a live RawNode MVC service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave18-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave18-formal-api", "fpl/wave18-formal-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 18 SMT, ORAM, Sinkhorn & Petri", "Formal Reachability, Oblivious RAM, Optimal Transport & Petri-Net Liveness")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "formal-control-gateway",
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
		Name:             "Formal Production",
		Kind:             "production",
		Domain:           "wave18.formal.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	doneOp, wErr := svc.WaitForOperation(wctx, org.OrgID, opInit.OperationID)
	cancel()
	if wErr != nil || doneOp.State != domain.OpSucceeded {
		t.Fatalf("deployment failed: err=%v op=%+v", wErr, doneOp)
	}

	// =========================================================================
	// PILLAR 1: SMT / CDCL Formal Firewall & IAM Reachability Prover (/networking)
	// =========================================================================
	smtLeakOut := runCLI("smt-prove",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "shadowed-db-ingress-drill",
		"--preset", "shadowed_public_db_ingress",
	)
	var smtLeak domain.SMTReachabilityProofRecord
	if err := json.Unmarshal([]byte(smtLeakOut), &smtLeak); err != nil {
		t.Fatalf("unmarshal smt-prove leak: %v\n%s", err, smtLeakOut)
	}
	if smtLeak.Verdict != "COUNTEREXAMPLE_FOUND" || smtLeak.GatePassed || smtLeak.ViolatedCount < 1 || len(smtLeak.ShadowedDenyRules) < 1 {
		t.Fatalf("expected COUNTEREXAMPLE_FOUND + shadowed deny rule on shadowed_public_db_ingress, got %+v", smtLeak)
	}

	smtIAMOut := runCLI("smt-prove",
		"--org-id", org.OrgID,
		"--name", "wildcard-viewer-iam-drill",
		"--preset", "wildcard_iam_escalation",
	)
	var smtIAM domain.SMTReachabilityProofRecord
	if err := json.Unmarshal([]byte(smtIAMOut), &smtIAM); err != nil {
		t.Fatalf("unmarshal smt-prove IAM: %v\n%s", err, smtIAMOut)
	}
	if smtIAM.Verdict != "COUNTEREXAMPLE_FOUND" || smtIAM.GatePassed || smtIAM.ViolatedCount < 1 {
		t.Fatalf("expected COUNTEREXAMPLE_FOUND on wildcard_iam_escalation, got %+v", smtIAM)
	}

	smtOKOut := runCLI("smt-prove",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "zero-trust-perimeter-v22",
		"--preset", "zero_trust_hardened",
	)
	var smtOK domain.SMTReachabilityProofRecord
	if err := json.Unmarshal([]byte(smtOKOut), &smtOK); err != nil {
		t.Fatalf("unmarshal smt-prove OK: %v\n%s", err, smtOKOut)
	}
	if smtOK.Verdict != "PROVEN_ZERO_LEAKAGE" || !smtOK.GatePassed || smtOK.ProvenCount != 4 || len(smtOK.ProofDigestSHA256) != 64 {
		t.Fatalf("expected PROVEN_ZERO_LEAKAGE with 4/4 UNSAT theorems, got %+v", smtOK)
	}
	smtListOut := runCLI("smt-list", "--org-id", org.OrgID)
	if !strings.Contains(smtListOut, smtOK.ProofID) || !strings.Contains(smtListOut, smtLeak.ProofID) {
		t.Fatalf("expected smt-list to include both proofs:\n%s", smtListOut)
	}

	// =========================================================================
	// PILLAR 2: Oblivious RAM (Path-ORAM) Secret Store (/profiles)
	// =========================================================================
	secMeta, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "ORAM_VAULT_ROOT_SEED", "top_secret_oram_payload_never_leak_998877")
	if err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}
	oramPutVaultOut := runCLI("oram-put",
		"--org-id", org.OrgID,
		"--secret-id", secMeta.SecretID,
		"--label", "ORAM_VAULT_ROOT_SEED",
	)
	var oramPutVault domain.ORAMSecretReceiptRecord
	if err := json.Unmarshal([]byte(oramPutVaultOut), &oramPutVault); err != nil {
		t.Fatalf("unmarshal oram-put vault: %v\n%s", err, oramPutVaultOut)
	}
	if oramPutVault.Operation != "OBLIVIOUS_WRITE" || oramPutVault.BucketsReencryptedOnOp < 4 || strings.Contains(oramPutVaultOut, "never_leak_998877") {
		t.Fatalf("expected OBLIVIOUS_WRITE with re-encrypted buckets and zero secret leak, got %+v", oramPutVault)
	}

	oramReadOut := runCLI("oram-read",
		"--org-id", org.OrgID,
		"--label", "ORAM_VAULT_ROOT_SEED",
	)
	var oramRead domain.ORAMSecretReceiptRecord
	if err := json.Unmarshal([]byte(oramReadOut), &oramRead); err != nil {
		t.Fatalf("unmarshal oram-read: %v\n%s", err, oramReadOut)
	}
	if oramRead.Operation != "OBLIVIOUS_READ" || !oramRead.AccessPatternUniform || strings.Contains(oramReadOut, "never_leak_998877") {
		t.Fatalf("expected OBLIVIOUS_READ receipt with zero secret leak, got %+v", oramRead)
	}

	oramBenchOut := runCLI("oram-benchmark",
		"--org-id", org.OrgID,
		"--slots", "32",
		"--trials", "640",
	)
	var oramBench domain.ORAMSecretReceiptRecord
	if err := json.Unmarshal([]byte(oramBenchOut), &oramBench); err != nil {
		t.Fatalf("unmarshal oram-benchmark: %v\n%s", err, oramBenchOut)
	}
	if oramBench.Verdict != "INDISTINGUISHABLE_UNIFORM" || !oramBench.AccessPatternUniform || oramBench.TotalVariationDistance >= 0.14 || oramBench.PlaintextLeakMatches != 0 || oramBench.GCMNonceCollisions != 0 {
		t.Fatalf("expected INDISTINGUISHABLE_UNIFORM with low TVD and 0 leaks/nonce collisions, got %+v", oramBench)
	}
	oramListOut := runCLI("oram-list", "--org-id", org.OrgID)
	if !strings.Contains(oramListOut, oramBench.ReceiptID) || !strings.Contains(oramListOut, oramRead.ReceiptID) {
		t.Fatalf("expected oram-list to include receipts:\n%s", oramListOut)
	}

	// =========================================================================
	// PILLAR 3: Optimal Transport (Sinkhorn Wasserstein) Canary Gate (/deployments)
	// =========================================================================
	otBimodalOut := runCLI("wasserstein-gate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--release", "canary-v22-bimodal-convoy",
		"--preset", "bimodal_lock_convoy_regression",
		"--budget-ms", "18.0",
		"--tail-pct", "3.5",
	)
	var otBimodal domain.WassersteinCanaryGateRecord
	if err := json.Unmarshal([]byte(otBimodalOut), &otBimodal); err != nil {
		t.Fatalf("unmarshal wasserstein-gate bimodal: %v\n%s", err, otBimodalOut)
	}
	if otBimodal.Verdict != "ROLLBACK_BIMODAL_DRIFT" || otBimodal.GatePassed || !otBimodal.BimodalAnomalyDetected || otBimodal.Wasserstein1MS <= 18.0 {
		t.Fatalf("expected ROLLBACK_BIMODAL_DRIFT catching bimodal tail regression, got %+v", otBimodal)
	}

	otHealthyOut := runCLI("wasserstein-gate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--release", "canary-v22-clean-promote",
		"--preset", "healthy_canary_shift",
		"--budget-ms", "18.0",
		"--tail-pct", "3.5",
	)
	var otHealthy domain.WassersteinCanaryGateRecord
	if err := json.Unmarshal([]byte(otHealthyOut), &otHealthy); err != nil {
		t.Fatalf("unmarshal wasserstein-gate healthy: %v\n%s", err, otHealthyOut)
	}
	if otHealthy.Verdict != "PROMOTE_CANARY" || !otHealthy.GatePassed || !otHealthy.StrongDualityVerified || !otHealthy.MarginalsVerified || len(otHealthy.Bins) != 8 {
		t.Fatalf("expected PROMOTE_CANARY with strong Kantorovich duality and 8 bins, got %+v", otHealthy)
	}
	otListOut := runCLI("wasserstein-list", "--org-id", org.OrgID)
	if !strings.Contains(otListOut, otHealthy.GateID) || !strings.Contains(otListOut, otBimodal.GateID) {
		t.Fatalf("expected wasserstein-list to include both gates:\n%s", otListOut)
	}

	// =========================================================================
	// PILLAR 4: Petri-Net Runbook Deadlock & Liveness Verifier (/projects)
	// =========================================================================
	petriDeadOut := runCLI("petri-deadlock-drill",
		"--org-id", org.OrgID,
		"--project-id", proj.ProjectID,
		"--server-id", srvRec.ServerID,
		"--name", "circular-db-auth-wait-drill",
	)
	var petriDead domain.PetriRunbookCertRecord
	if err := json.Unmarshal([]byte(petriDeadOut), &petriDead); err != nil {
		t.Fatalf("unmarshal petri-deadlock-drill: %v\n%s", err, petriDeadOut)
	}
	if petriDead.Verdict != "BLOCKED_CIRCULAR_DEADLOCK" || petriDead.DeadlockFree || petriDead.GateAllowed || len(petriDead.DeadlockTrace) == 0 {
		t.Fatalf("expected BLOCKED_CIRCULAR_DEADLOCK with concrete firing trace, got %+v", petriDead)
	}

	petriLeakOut := runCLI("petri-leak-drill",
		"--org-id", org.OrgID,
		"--project-id", proj.ProjectID,
		"--server-id", srvRec.ServerID,
		"--name", "unbounded-retry-queue-drill",
	)
	var petriLeak domain.PetriRunbookCertRecord
	if err := json.Unmarshal([]byte(petriLeakOut), &petriLeak); err != nil {
		t.Fatalf("unmarshal petri-leak-drill: %v\n%s", err, petriLeakOut)
	}
	if petriLeak.Verdict != "BLOCKED_UNBOUNDED_LEAK" || petriLeak.IsBounded || petriLeak.GateAllowed || len(petriLeak.UnboundedOmegaPlaces) == 0 {
		t.Fatalf("expected BLOCKED_UNBOUNDED_LEAK with Karp-Miller omega places, got %+v", petriLeak)
	}

	petriOKOut := runCLI("petri-verify",
		"--org-id", org.OrgID,
		"--project-id", proj.ProjectID,
		"--server-id", srvRec.ServerID,
		"--name", "ordered-db-cache-app-cutover-v22",
	)
	var petriOK domain.PetriRunbookCertRecord
	if err := json.Unmarshal([]byte(petriOKOut), &petriOK); err != nil {
		t.Fatalf("unmarshal petri-verify: %v\n%s", err, petriOKOut)
	}
	if petriOK.Verdict != "CERTIFIED_DEADLOCK_FREE" || !petriOK.DeadlockFree || !petriOK.IsBounded || !petriOK.CommonerSiphonTrapHolds || !petriOK.HostAgentVerified || !petriOK.GateAllowed {
		t.Fatalf("expected HostAgent co-signed CERTIFIED_DEADLOCK_FREE, got %+v", petriOK)
	}
	petriListOut := runCLI("petri-list", "--org-id", org.OrgID)
	if !strings.Contains(petriListOut, petriOK.CertID) || !strings.Contains(petriListOut, petriDead.CertID) || !strings.Contains(petriListOut, petriLeak.CertID) {
		t.Fatalf("expected petri-list to include all 3 runbook certs:\n%s", petriListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V22 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave18#SMTORAMSinkhornPetri!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave18-dr-restored"), snapBytes, "Wave18#SMTORAMSinkhornPetri!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSMTReachabilityProofs,
		domain.TableORAMSecretReceipts,
		domain.TableWassersteinCanaryGates,
		domain.TablePetriRunbookCerts,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 18 Migration v22 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	scrollSection := func(id string) {
		t.Helper()
		cdp.evalString(t, `(() => {
			window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' });
			void document.body.offsetHeight;
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave18-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: SMT Reachability Prover + accordion (--toggle-all, zero headings in <summary>) + <progress>
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("smt-reachability-section")
	smtUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('smt-reachability-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		const acc = toggleBtn ? document.getElementById(toggleBtn.getAttribute('commandfor')) : null;
		const items = acc ? [...acc.querySelectorAll(':scope > details')] : [];
		const headingsInSummary = sec ? sec.querySelectorAll('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6').length : -1;
		const prog = sec?.querySelector('progress.rf-progress-bar');

		const initialExpanded = toggleBtn?.getAttribute('aria-expanded');
		if (toggleBtn) toggleBtn.click();
		const allOpenAfterExpand = items.length > 0 && items.every((d) => d.open);
		const expandedAttrAfterExpand = toggleBtn?.getAttribute('aria-expanded');

		// Close a single item -> mixed state must mark toggle-all aria-expanded="false"
		if (items[0]) items[0].open = false;
		// Dispatch toggle or wait microtask; also re-open the first 2 theorems for screenshot clarity
		return JSON.stringify({
			hasProvenZeroLeak: sec?.innerText.includes('PROVEN_ZERO_LEAKAGE'),
			hasCounterexample: sec?.innerText.includes('COUNTEREXAMPLE_FOUND'),
			headingsInSummary,
			initialExpanded,
			allOpenAfterExpand,
			expandedAttrAfterExpand,
			progEmptyInner: Boolean(prog && prog.textContent === '' && !prog.hasAttribute('tabindex')),
		});
	})()`)
	time.Sleep(320 * time.Millisecond)
	mixedStateCheck := cdp.evalString(t, `(() => {
		const sec = document.getElementById('smt-reachability-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		return toggleBtn?.getAttribute('aria-expanded') || '';
	})()`)
	if !strings.Contains(smtUI, `"hasProvenZeroLeak":true`) ||
		!strings.Contains(smtUI, `"hasCounterexample":true`) ||
		!strings.Contains(smtUI, `"headingsInSummary":0`) ||
		!strings.Contains(smtUI, `"initialExpanded":"false"`) ||
		!strings.Contains(smtUI, `"allOpenAfterExpand":true`) ||
		!strings.Contains(smtUI, `"expandedAttrAfterExpand":"true"`) ||
		!strings.Contains(smtUI, `"progEmptyInner":true`) ||
		mixedStateCheck != "false" {
		t.Fatalf("unexpected SMT UI / accordion / progress state on /networking: %s (mixed=%s)", smtUI, mixedStateCheck)
	}
	saveShot("after-wave18-networking-smt-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking smt")

	// 2. /profiles: Path-ORAM Secret Store + sortable-table (--sort, aria-sort, moveBefore row identity, role="status") + <progress>
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("oram-vault-section")
	oramUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('oram-vault-section');
		const tbl = document.getElementById('oram-receipts-table');
		const statusEl = document.getElementById('oram-sort-status');
		const tbody = tbl?.tBodies?.[0];
		const firstRowBefore = tbody?.rows?.[0];
		if (firstRowBefore) firstRowBefore._wave18Identity = 'preserved';

		const sortBtns = tbl ? [...tbl.querySelectorAll('th[scope="col"] > button.rf-sort-btn')] : [];
		const thPadZero = sortBtns[1] ? getComputedStyle(sortBtns[1].parentElement).paddingTop === '0px' : false;
		const plainVerdictTh = tbl?.tHead?.rows?.[0]?.cells?.[4];
		const plainVerdictHasNoBtn = Boolean(plainVerdictTh && !plainVerdictTh.querySelector('button'));

		// Click "Re-encrypted" numeric column twice (ascending -> descending)
		if (sortBtns[1]) sortBtns[1].click();
		const dir1 = sortBtns[1]?.parentElement?.getAttribute('aria-sort');
		if (sortBtns[1]) sortBtns[1].click();
		const dir2 = sortBtns[1]?.parentElement?.getAttribute('aria-sort');

		const activeSortHeaders = tbl ? tbl.querySelectorAll('th[aria-sort]').length : 0;
		const noneSortHeaders = tbl ? tbl.querySelectorAll('th[aria-sort="none"]').length : 0;
		const tableHasAriaLive = Boolean(tbl?.hasAttribute('aria-live'));
		const identityPreserved = Boolean(firstRowBefore && [...tbody.rows].some((r) => r._wave18Identity === 'preserved'));
		const progsValid = [...(sec?.querySelectorAll('progress.rf-progress-bar') || [])].every((p) => p.textContent === '' && !p.hasAttribute('tabindex'));

		return JSON.stringify({
			hasUniformVerified: sec?.innerText.includes('INDISTINGUISHABLE_UNIFORM'),
			noSecretLeak: !sec?.innerText.includes('never_leak_998877'),
			thPadZero,
			plainVerdictHasNoBtn,
			dir1,
			dir2,
			activeSortHeaders,
			noneSortHeaders,
			tableHasAriaLive,
			identityPreserved,
			statusText: statusEl?.textContent || '',
			progsValid,
		});
	})()`)
	if !strings.Contains(oramUI, `"hasUniformVerified":true`) ||
		!strings.Contains(oramUI, `"noSecretLeak":true`) ||
		!strings.Contains(oramUI, `"thPadZero":true`) ||
		!strings.Contains(oramUI, `"plainVerdictHasNoBtn":true`) ||
		!strings.Contains(oramUI, `"dir1":"ascending"`) ||
		!strings.Contains(oramUI, `"dir2":"descending"`) ||
		!strings.Contains(oramUI, `"activeSortHeaders":1`) ||
		!strings.Contains(oramUI, `"noneSortHeaders":0`) ||
		!strings.Contains(oramUI, `"tableHasAriaLive":false`) ||
		!strings.Contains(oramUI, `"identityPreserved":true`) ||
		!strings.Contains(oramUI, `"progsValid":true`) ||
		!strings.Contains(oramUI, `Sorted by Re-encrypted, descending`) {
		t.Fatalf("unexpected Path-ORAM UI / sortable-table / progress state on /profiles: %s", oramUI)
	}
	time.Sleep(320 * time.Millisecond)
	saveShot("after-wave18-profiles-oram-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /profiles oram")

	// 3. /deployments: Optimal Transport (Sinkhorn Wasserstein) Canary Gate + dual <progress> histograms + sortable bins
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("wasserstein-canary-section")
	otUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('wasserstein-canary-section');
		const tbl = sec?.querySelector('table.rf-sortable-table');
		const canarySortBtn = tbl?.querySelectorAll('th[scope="col"] > button.rf-sort-btn')?.[2];
		if (canarySortBtn) canarySortBtn.click();
		const progs = [...(sec?.querySelectorAll('progress.rf-progress-bar') || [])];
		return JSON.stringify({
			hasPromote: sec?.innerText.includes('PROMOTE_CANARY'),
			hasHaltBimodal: sec?.innerText.includes('ROLLBACK_BIMODAL_DRIFT'),
			progressCount: progs.length,
			allProgsEmpty: progs.length >= 16 && progs.every((p) => p.textContent === ''),
			sortedAsc: canarySortBtn?.parentElement?.getAttribute('aria-sort') === 'ascending',
		});
	})()`)
	if !strings.Contains(otUI, `"hasPromote":true`) ||
		!strings.Contains(otUI, `"hasHaltBimodal":true`) ||
		!strings.Contains(otUI, `"allProgsEmpty":true`) ||
		!strings.Contains(otUI, `"sortedAsc":true`) {
		t.Fatalf("unexpected Wasserstein Canary UI state on /deployments: %s", otUI)
	}
	time.Sleep(320 * time.Millisecond)
	saveShot("after-wave18-deployments-wasserstein-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments wasserstein")

	// 4. /projects: Petri-Net Runbook Deadlock & Liveness Verifier + HostAgent Co-Signed + accordion (--toggle-all)
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("petri-runbook-section")
	petriUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('petri-runbook-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		if (toggleBtn) toggleBtn.click();
		const acc = toggleBtn ? document.getElementById(toggleBtn.getAttribute('commandfor')) : null;
		const items = acc ? [...acc.querySelectorAll(':scope > details')] : [];
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DEADLOCK_FREE'),
			hasDeadlock: sec?.innerText.includes('BLOCKED_CIRCULAR_DEADLOCK'),
			hasLeak: sec?.innerText.includes('BLOCKED_UNBOUNDED_LEAK'),
			hasHostCoSigned: sec?.innerText.includes('HostAgent Co-Signed'),
			allExpanded: items.length === 3 && items.every((d) => d.open),
			btnExpanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	if !strings.Contains(petriUI, `"hasCertified":true`) ||
		!strings.Contains(petriUI, `"hasDeadlock":true`) ||
		!strings.Contains(petriUI, `"hasLeak":true`) ||
		!strings.Contains(petriUI, `"hasHostCoSigned":true`) ||
		!strings.Contains(petriUI, `"allExpanded":true`) ||
		!strings.Contains(petriUI, `"btnExpanded":true`) {
		t.Fatalf("unexpected Petri-Net Runbook UI state on /projects: %s", petriUI)
	}
	time.Sleep(320 * time.Millisecond)
	saveShot("after-wave18-projects-petri-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /projects petri")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 18 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("smt-reachability-section")
	saveShot("after-wave18-networking-smt-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking smt")

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("oram-vault-section")
	saveShot("after-wave18-profiles-oram-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /profiles oram")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("wasserstein-canary-section")
	saveShot("after-wave18-deployments-wasserstein-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments wasserstein")

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("petri-runbook-section")
	saveShot("after-wave18-projects-petri-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /projects petri")

	cdp.assertZeroBrowserErrors(t)
}
