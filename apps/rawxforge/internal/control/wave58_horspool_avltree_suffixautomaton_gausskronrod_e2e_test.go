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

func TestWave58HorspoolAVLTreeSuffixAutomatonAndGaussKronrod(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave58-admin@firstprinciplelab.test",
		"Horspool, AVL Tree, Suffix Automaton & Gauss-Kronrod Architect",
		"FirstPrinciple#2026!",
		"First Principle 455-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "horspool-avltree-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave58-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave58-cli")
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
	repoDir := filepath.Join(baseDir, "wave58-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave58-horspool-avltree-api", "fpl/wave58-horspool-avltree-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 58 Horspool, AVLTree, SuffixAutomaton & GaussKronrod", "455 Primitives: Horspool Shift, Strict AVL Tree, Blumer-Crochemore DAWG & G7-K15 Gauss-Kronrod")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "horspool-avltree-edge-service",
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
		Name:             "Horspool AVLTree Prod",
		Kind:             "production",
		Domain:           "wave58.horspoolavl.local",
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
	// PILLAR 1: Boyer-Moore-Horspool Sublinear Stream Certifier (/servers + HostAgent)
	// =========================================================================
	hpBrkOut := runCLI("horspool-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-frame-hsp-v62")
	var hpBrk domain.HorspoolProofRecord
	if err := json.Unmarshal([]byte(hpBrkOut), &hpBrk); err != nil {
		t.Fatalf("unmarshal horspool-tamper-drill: %v\n%s", err, hpBrkOut)
	}
	if hpBrk.Verdict != "VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH" || hpBrk.GateHorspoolSafe || !hpBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH on HostAgent, got %+v", hpBrk)
	}

	hpWrnOut := runCLI("horspool-shift-drill", "--org-id", org.OrgID, "--name", "short-shift-hsp-v62")
	var hpWrn domain.HorspoolProofRecord
	if err := json.Unmarshal([]byte(hpWrnOut), &hpWrn); err != nil {
		t.Fatalf("unmarshal horspool-shift-drill: %v\n%s", err, hpWrnOut)
	}
	if hpWrn.Verdict != "WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP" || !hpWrn.GateHorspoolSafe || !hpWrn.HostAgentVerified {
		t.Fatalf("expected WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP on HostAgent, got %+v", hpWrn)
	}

	hpOKOut := runCLI("horspool-certify", "--org-id", org.OrgID, "--name", "prod-horspool-scanner-v62")
	var hpOK domain.HorspoolProofRecord
	if err := json.Unmarshal([]byte(hpOKOut), &hpOK); err != nil {
		t.Fatalf("unmarshal horspool-certify: %v\n%s", err, hpOKOut)
	}
	if hpOK.Verdict != "CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN" || !hpOK.GateHorspoolSafe || !hpOK.HostAgentVerified || !hpOK.ShiftTableStrictlyPositiveOK || !hpOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN on HostAgent, got %+v", hpOK)
	}
	hpListOut := runCLI("horspool-list", "--org-id", org.OrgID)
	if !strings.Contains(hpListOut, hpOK.ProofID) || !strings.Contains(hpListOut, hpBrk.ProofID) {
		t.Fatalf("expected horspool-list to include proofs:\n%s", hpListOut)
	}

	// =========================================================================
	// PILLAR 2: Adelson-Velsky & Landis Strict AVL Tree (/networking + HostAgent)
	// =========================================================================
	avBrkOut := runCLI("avltree-breach-drill", "--org-id", org.OrgID, "--name", "monotone-40-avl-v62")
	var avBrk domain.AVLTreeProofRecord
	if err := json.Unmarshal([]byte(avBrkOut), &avBrk); err != nil {
		t.Fatalf("unmarshal avltree-breach-drill: %v\n%s", err, avBrkOut)
	}
	if avBrk.Verdict != "VIOLATED_AVL_REBALANCE_BUDGET_BREACH" || avBrk.GateAVLSafe || !avBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_AVL_REBALANCE_BUDGET_BREACH on HostAgent, got %+v", avBrk)
	}

	avWrnOut := runCLI("avltree-churn-drill", "--org-id", org.OrgID, "--name", "zigzag-churn-avl-v62")
	var avWrn domain.AVLTreeProofRecord
	if err := json.Unmarshal([]byte(avWrnOut), &avWrn); err != nil {
		t.Fatalf("unmarshal avltree-churn-drill: %v\n%s", err, avWrnOut)
	}
	if avWrn.Verdict != "WARN_AVL_ROTATION_CHURN_NEAR_CAP" || !avWrn.GateAVLSafe || !avWrn.HostAgentVerified {
		t.Fatalf("expected WARN_AVL_ROTATION_CHURN_NEAR_CAP on HostAgent, got %+v", avWrn)
	}

	avOKOut := runCLI("avltree-certify", "--org-id", org.OrgID, "--name", "prod-interpop-avl-v62")
	var avOK domain.AVLTreeProofRecord
	if err := json.Unmarshal([]byte(avOKOut), &avOK); err != nil {
		t.Fatalf("unmarshal avltree-certify: %v\n%s", err, avOKOut)
	}
	if avOK.Verdict != "CERTIFIED_AVL_STRICT_HEIGHT_OPTIMAL" || !avOK.GateAVLSafe || !avOK.HostAgentVerified || !avOK.StrictAVLBalanceVerified || !avOK.WorstCaseFibonacciBoundOK {
		t.Fatalf("expected CERTIFIED_AVL_STRICT_HEIGHT_OPTIMAL on HostAgent, got %+v", avOK)
	}
	avListOut := runCLI("avltree-list", "--org-id", org.OrgID)
	if !strings.Contains(avListOut, avOK.ProofID) || !strings.Contains(avListOut, avBrk.ProofID) {
		t.Fatalf("expected avltree-list to include proofs:\n%s", avListOut)
	}

	// =========================================================================
	// PILLAR 3: Blumer-Crochemore Online Suffix Automaton (DAWG) (/observability)
	// =========================================================================
	saBrkOut := runCLI("suffixautomaton-cascade-drill", "--org-id", org.OrgID, "--name", "cascade-burst-sam-v62")
	var saBrk domain.SuffixAutomatonScanRecord
	if err := json.Unmarshal([]byte(saBrkOut), &saBrk); err != nil {
		t.Fatalf("unmarshal suffixautomaton-cascade-drill: %v\n%s", err, saBrkOut)
	}
	if saBrk.Verdict != "VIOLATED_SAM_CASCADE_FACTOR_BREACH" || saBrk.GateSAMSafe {
		t.Fatalf("expected VIOLATED_SAM_CASCADE_FACTOR_BREACH, got %+v", saBrk)
	}

	saWrnOut := runCLI("suffixautomaton-repeat-drill", "--org-id", org.OrgID, "--name", "repeat-retry-sam-v62")
	var saWrn domain.SuffixAutomatonScanRecord
	if err := json.Unmarshal([]byte(saWrnOut), &saWrn); err != nil {
		t.Fatalf("unmarshal suffixautomaton-repeat-drill: %v\n%s", err, saWrnOut)
	}
	if saWrn.Verdict != "WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP" || !saWrn.GateSAMSafe {
		t.Fatalf("expected WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP, got %+v", saWrn)
	}

	saOKOut := runCLI("suffixautomaton-scan", "--org-id", org.OrgID, "--name", "prod-blumer-dawg-v62")
	var saOK domain.SuffixAutomatonScanRecord
	if err := json.Unmarshal([]byte(saOKOut), &saOK); err != nil {
		t.Fatalf("unmarshal suffixautomaton-scan: %v\n%s", err, saOKOut)
	}
	if saOK.Verdict != "CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN" || !saOK.GateSAMSafe || !saOK.StateAndEdgeLinearBoundOK || !saOK.DistinctSubstringsExactOK || !saOK.FactorEndposOracleOK {
		t.Fatalf("expected CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN, got %+v", saOK)
	}
	saListOut := runCLI("suffixautomaton-list", "--org-id", org.OrgID)
	if !strings.Contains(saListOut, saOK.ScanID) || !strings.Contains(saListOut, saBrk.ScanID) {
		t.Fatalf("expected suffixautomaton-list to include scans:\n%s", saListOut)
	}

	// =========================================================================
	// PILLAR 4: Nested G7-K15 Gauss-Kronrod Quadrature (/billing)
	// =========================================================================
	gkBrkOut := runCLI("gausskronrod-breach-drill", "--org-id", org.OrgID, "--name", "surge-cap-gk15-v62")
	var gkBrk domain.GaussKronrodPlanRecord
	if err := json.Unmarshal([]byte(gkBrkOut), &gkBrk); err != nil {
		t.Fatalf("unmarshal gausskronrod-breach-drill: %v\n%s", err, gkBrkOut)
	}
	if gkBrk.Verdict != "VIOLATED_GAUSS_KRONROD_BUDGET_BREACH" || gkBrk.GateGaussKronrodSafe {
		t.Fatalf("expected VIOLATED_GAUSS_KRONROD_BUDGET_BREACH, got %+v", gkBrk)
	}

	gkWrnOut := runCLI("gausskronrod-gradient-drill", "--org-id", org.OrgID, "--name", "gradient-warn-gk15-v62")
	var gkWrn domain.GaussKronrodPlanRecord
	if err := json.Unmarshal([]byte(gkWrnOut), &gkWrn); err != nil {
		t.Fatalf("unmarshal gausskronrod-gradient-drill: %v\n%s", err, gkWrnOut)
	}
	if gkWrn.Verdict != "WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP" || !gkWrn.GateGaussKronrodSafe {
		t.Fatalf("expected WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP, got %+v", gkWrn)
	}

	gkOKOut := runCLI("gausskronrod-solve", "--org-id", org.OrgID, "--name", "prod-4pool-g7k15-v62")
	var gkOK domain.GaussKronrodPlanRecord
	if err := json.Unmarshal([]byte(gkOKOut), &gkOK); err != nil {
		t.Fatalf("unmarshal gausskronrod-solve: %v\n%s", err, gkOKOut)
	}
	if gkOK.Verdict != "CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL" || !gkOK.GateGaussKronrodSafe || !gkOK.PolynomialDegreeExactOK || !gkOK.AnalyticExactAgreementOK || !gkOK.NestedAbscissaReuseOK {
		t.Fatalf("expected CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL, got %+v", gkOK)
	}
	gkListOut := runCLI("gausskronrod-list", "--org-id", org.OrgID)
	if !strings.Contains(gkListOut, gkOK.PlanID) || !strings.Contains(gkListOut, gkBrk.PlanID) {
		t.Fatalf("expected gausskronrod-list to include plans:\n%s", gkListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V62 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave58#HorspoolAVLTreeSAMGaussKronrod455!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave58-dr-restored"), snapBytes, "Wave58#HorspoolAVLTreeSAMGaussKronrod455!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableHorspoolProofs,
		domain.TableAVLTreeProofs,
		domain.TableSuffixAutomatonScans,
		domain.TableGaussKronrodPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 58 Migration v62 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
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
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.call(t, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{
			{"name": "prefers-reduced-motion", "value": "no-preference"},
		},
	})
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave58-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Horspool + progress-ring + copy-button + style-parent-with-has
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("horspool-shift-section")

	// Trigger style-parent-with-has invalid state via checkValidity() ('invalid' event) + verify :has() parent border & ARIA sync
	invalidDiag := cdp.evalString(t, `(() => {
		const inp = document.getElementById('hsp-scanner-name');
		const card = document.getElementById('horspool-form-card');
		if (!inp || !card) return '{}';
		inp.value = '!';
		inp.dispatchEvent(new Event('input', { bubbles: true }));
		const validCheck = inp.checkValidity();
		return JSON.stringify({
			validCheck,
			borderColor: getComputedStyle(card).getPropertyValue('border-inline-start-color'),
			ariaInvalid: inp.getAttribute('aria-invalid'),
			hasErrorId: (inp.getAttribute('aria-describedby') || '').includes('hsp-scanner-name-err'),
		});
	})()`)
	for _, want := range []string{
		`"validCheck":false`,
		`"borderColor":"rgb(220, 38, 38)"`,
		`"ariaInvalid":"true"`,
		`"hasErrorId":true`,
	} {
		if !strings.Contains(invalidDiag, want) {
			t.Fatalf("missing %s in style-parent-with-has check on /servers: %s", want, invalidDiag)
		}
	}

	// Restore valid input so form returns to clean state before screenshot
	cdp.evalString(t, `(() => {
		const inp = document.getElementById('hsp-scanner-name');
		if (inp) {
			inp.value = 'horspool-lastbyte-v62';
			inp.dispatchEvent(new Event('input', { bubbles: true }));
		}
		return '';
	})()`)

	hpUI := cdp.evalString(t, `(async () => {
		const sec = document.getElementById('horspool-shift-section');
		const ring = sec?.querySelector('progress.rf-w58-ring');
		const ringCenter = sec?.querySelector('.rf-w58-ring-content');
		const ringOK = Boolean(
			ring &&
			ring.textContent.trim() === '' &&
			(ring.getAttribute('aria-valuetext') || '').endsWith('%') &&
			ringCenter?.getAttribute('aria-hidden') === 'true'
		);

		const inp = document.getElementById('hsp-scanner-name');
		const clearedValidOK = Boolean(
			inp &&
			inp.getAttribute('aria-invalid') === 'false' &&
			!(inp.getAttribute('aria-describedby') || '').includes('hsp-scanner-name-err')
		);

		// Test copy-button Invoker Command + non-disabled feedback + VoiceOver \u00A0 dedup
		const copyBtn = sec?.querySelector('button.rf-w58-copy-btn[command="--copy-w58"]');
		const copyTip = copyBtn?.nextElementSibling;
		copyBtn?.click();
		await new Promise((r) => setTimeout(r, 60));
		const firstTip = copyTip?.textContent || '';
		copyBtn?.click();
		await new Promise((r) => setTimeout(r, 60));
		const secondTip = copyTip?.textContent || '';
		const copyOK = Boolean(
			copyBtn &&
			!copyBtn.disabled &&
			(copyBtn.hasAttribute('data-copied') || copyBtn.hasAttribute('data-failed')) &&
			copyTip?.getAttribute('role') === 'status' &&
			firstTip.length > 0 &&
			secondTip !== firstTip &&
			secondTip.includes('\u00A0')
		);

		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringOK,
			clearedValidOK,
			copyOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringOK":true`,
		`"clearedValidOK":true`,
		`"copyOK":true`,
	} {
		if !strings.Contains(hpUI, want) {
			t.Fatalf("missing %s in Horspool UI check on /servers: %s", want, hpUI)
		}
	}
	saveShot("after-wave58-servers-horspool-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers horspool")

	// 2. /networking: Adelson-Velsky & Landis Strict AVL Tree + HostAgent RPC + progress-ring
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("avltree-landis-section")
	avUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('avltree-landis-section');
		const ring = sec?.querySelector('progress.rf-w58-ring');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_AVL_STRICT_HEIGHT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_AVL_ROTATION_CHURN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_AVL_REBALANCE_BUDGET_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringOK: Boolean(ring && ring.textContent.trim() === ''),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringOK":true`,
	} {
		if !strings.Contains(avUI, want) {
			t.Fatalf("missing %s in AVLTree UI check on /networking: %s", want, avUI)
		}
	}
	saveShot("after-wave58-networking-avltree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking avltree")

	// 3. /observability: Blumer-Crochemore Suffix Automaton (DAWG) + tabs + search-hidden-content
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("suffixautomaton-dawg-section")
	saUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('suffixautomaton-dawg-section');
		const tabsRoot = document.getElementById('sam-dawg-tabs');
		const tabFactors = document.getElementById('sam-tab-factors');
		const tabBounds = document.getElementById('sam-tab-bounds');
		const panelFactors = document.getElementById('sam-panel-factors');
		const panelBounds = document.getElementById('sam-panel-bounds');

		const noAriaControls = Array.from(tabsRoot?.querySelectorAll('[role="tab"]') || [])
			.every((t) => !t.hasAttribute('aria-controls') && t.getAttribute('type') === 'button');
		const hiddenPanelBoxClean = Boolean(
			panelBounds &&
			panelBounds.getAttribute('hidden') === 'until-found' &&
			getComputedStyle(panelBounds).paddingTop === '0px' &&
			getComputedStyle(panelBounds).borderTopWidth === '0px'
		);

		// Simulate Find-in-Page beforematch on hidden="until-found" panel
		panelBounds?.dispatchEvent(new Event('beforematch', { bubbles: true }));
		const beforeMatchSynced = Boolean(
			tabBounds?.getAttribute('aria-selected') === 'true' &&
			tabBounds?.hasAttribute('focusgroupstart') &&
			!panelBounds?.hasAttribute('hidden') &&
			panelFactors?.getAttribute('hidden') === 'until-found'
		);

		// Switch back to Factors tab for clean primary table screenshot
		tabFactors?.click();
		const restoredFactors = Boolean(
			tabFactors?.getAttribute('aria-selected') === 'true' &&
			!panelFactors?.hasAttribute('hidden') &&
			panelBounds?.getAttribute('hidden') === 'until-found'
		);

		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SUFFIX_AUTOMATON_DAWG_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_SAM_REPETITIVE_FACTOR_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SAM_CASCADE_FACTOR_BREACH'),
			noAriaControls,
			hiddenPanelBoxClean,
			beforeMatchSynced,
			restoredFactors,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"noAriaControls":true`,
		`"hiddenPanelBoxClean":true`,
		`"beforeMatchSynced":true`,
		`"restoredFactors":true`,
	} {
		if !strings.Contains(saUI, want) {
			t.Fatalf("missing %s in SuffixAutomaton UI check on /observability: %s", want, saUI)
		}
	}
	saveShot("after-wave58-observability-suffixautomaton-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability suffixautomaton")

	// 4. /billing: Nested G7-K15 Gauss-Kronrod Quadrature + progress-ring + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausskronrod-nested-section")
	gkUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gausskronrod-nested-section');
		const ring = sec?.querySelector('progress.rf-w58-ring');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_GAUSS_KRONROD_BUDGET_BREACH'),
			ringOK: Boolean(ring && (ring.getAttribute('aria-valuetext') || '').endsWith('%')),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringOK":true`,
	} {
		if !strings.Contains(gkUI, want) {
			t.Fatalf("missing %s in GaussKronrod UI check on /billing: %s", want, gkUI)
		}
	}
	saveShot("after-wave58-billing-gausskronrod-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gausskronrod")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + single-row scroll tablist
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("horspool-shift-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('hsp-submit-btn');
		const copyBtn = document.querySelector('#horspool-shift-section .rf-w58-copy-btn');
		return String(Boolean(
			btn && btn.getBoundingClientRect().height >= 43.5 &&
			copyBtn && getComputedStyle(copyBtn).opacity === '1'
		));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target & visible in-flow copy button on 390x844 /servers horspool")
	}
	saveShot("after-wave58-servers-horspool-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers horspool")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("avltree-landis-section")
	saveShot("after-wave58-networking-avltree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking avltree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("suffixautomaton-dawg-section")
	singleRowTabsOK := cdp.evalString(t, `(() => {
		const tabs = Array.from(document.querySelectorAll('#sam-dawg-tabs .rf-w58-tablist > [role="tab"]'));
		if (tabs.length < 3) return 'false';
		const top0 = tabs[0].offsetTop;
		return String(tabs.every((t) => Math.abs(t.offsetTop - top0) <= 1));
	})()`)
	if singleRowTabsOK != "true" {
		t.Fatalf("expected SuffixAutomaton tablist to remain on a single horizontal scroll row on 390x844")
	}
	saveShot("after-wave58-observability-suffixautomaton-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability suffixautomaton")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausskronrod-nested-section")
	saveShot("after-wave58-billing-gausskronrod-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gausskronrod")

	cdp.assertZeroBrowserErrors(t)
}
