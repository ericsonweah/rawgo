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

func TestWave53EulerianSPFALSQRAndSteffensen(t *testing.T) {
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
		"wave53-admin@firstprinciplelab.test",
		"Hierholzer, Duan SPFA, Paige-Saunders LSQR & Steffensen Architect",
		"FirstPrinciple#2026!",
		"First Principle 435-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "eulerian-spfa-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave53-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave53-cli")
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
	repoDir := filepath.Join(baseDir, "wave53-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave53-eulerian-spfa-api", "fpl/wave53-eulerian-spfa-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 53 Eulerian, SPFA, LSQR & Steffensen", "435 Primitives: Hierholzer O(E) Sweep, SPFA SLF/LLL, Golub-Kahan LSQR & Steffensen Aitken")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "eulerian-spfa-edge-service",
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
		Name:             "Hierholzer SPFA Prod",
		Kind:             "production",
		Domain:           "wave53.eulerian.local",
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
	// PILLAR 1: Hierholzer O(E) Eulerian Ring-Sweep (/servers + HostAgent)
	// =========================================================================
	euBrkOut := runCLI("eulerian-imbalance-drill", "--org-id", org.OrgID, "--name", "imbalanced-4node-eul-v57")
	var euBrk domain.EulerianProofRecord
	if err := json.Unmarshal([]byte(euBrkOut), &euBrk); err != nil {
		t.Fatalf("unmarshal eulerian-imbalance-drill: %v\n%s", err, euBrkOut)
	}
	if euBrk.Verdict != "VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH" || euBrk.GateEulerianSafe || !euBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH on HostAgent, got %+v", euBrk)
	}

	euWrnOut := runCLI("eulerian-trail-drill", "--org-id", org.OrgID, "--name", "open-11link-trail-v57")
	var euWrn domain.EulerianProofRecord
	if err := json.Unmarshal([]byte(euWrnOut), &euWrn); err != nil {
		t.Fatalf("unmarshal eulerian-trail-drill: %v\n%s", err, euWrnOut)
	}
	if euWrn.Verdict != "WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW" || !euWrn.GateEulerianSafe || !euWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW on HostAgent, got %+v", euWrn)
	}

	euOKOut := runCLI("eulerian-certify", "--org-id", org.OrgID, "--name", "prod-12link-circuit-v57")
	var euOK domain.EulerianProofRecord
	if err := json.Unmarshal([]byte(euOKOut), &euOK); err != nil {
		t.Fatalf("unmarshal eulerian-certify: %v\n%s", err, euOKOut)
	}
	if euOK.Verdict != "CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT" || !euOK.GateEulerianSafe || !euOK.HostAgentVerified || !euOK.ClosedRingVerified {
		t.Fatalf("expected CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT on HostAgent, got %+v", euOK)
	}
	euListOut := runCLI("eulerian-list", "--org-id", org.OrgID)
	if !strings.Contains(euListOut, euOK.ProofID) || !strings.Contains(euListOut, euBrk.ProofID) {
		t.Fatalf("expected eulerian-list to include proofs:\n%s", euListOut)
	}

	// =========================================================================
	// PILLAR 2: SPFA SLF/LLL Queue & Negative-Cycle (/networking + HostAgent)
	// =========================================================================
	spBrkOut := runCLI("spfa-negcycle-drill", "--org-id", org.OrgID, "--name", "rebate-loop-spfa-v57")
	var spBrk domain.SPFAProofRecord
	if err := json.Unmarshal([]byte(spBrkOut), &spBrk); err != nil {
		t.Fatalf("unmarshal spfa-negcycle-drill: %v\n%s", err, spBrkOut)
	}
	if spBrk.Verdict != "VIOLATED_SPFA_NEGATIVE_CYCLE_OR_SLA_BREACH" || spBrk.GateSPFASafe || !spBrk.HostAgentVerified || !spBrk.NegativeCycleDetected {
		t.Fatalf("expected VIOLATED_SPFA_NEGATIVE_CYCLE_OR_SLA_BREACH on HostAgent, got %+v", spBrk)
	}

	spWrnOut := runCLI("spfa-churn-drill", "--org-id", org.OrgID, "--name", "churn-25ms-spfa-v57")
	var spWrn domain.SPFAProofRecord
	if err := json.Unmarshal([]byte(spWrnOut), &spWrn); err != nil {
		t.Fatalf("unmarshal spfa-churn-drill: %v\n%s", err, spWrnOut)
	}
	if spWrn.Verdict != "WARN_SPFA_REQUEUE_CHURN_NEAR_SLA_CAP" || !spWrn.GateSPFASafe || !spWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SPFA_REQUEUE_CHURN_NEAR_SLA_CAP on HostAgent, got %+v", spWrn)
	}

	spOKOut := runCLI("spfa-certify", "--org-id", org.OrgID, "--name", "prod-8pop-spfa-v57")
	var spOK domain.SPFAProofRecord
	if err := json.Unmarshal([]byte(spOKOut), &spOK); err != nil {
		t.Fatalf("unmarshal spfa-certify: %v\n%s", err, spOKOut)
	}
	if spOK.Verdict != "CERTIFIED_SPFA_SLF_LLL_SHORTEST_TREE_OPTIMAL" || !spOK.GateSPFASafe || !spOK.HostAgentVerified || !spOK.BellmanFordAgreementOK {
		t.Fatalf("expected CERTIFIED_SPFA_SLF_LLL_SHORTEST_TREE_OPTIMAL on HostAgent, got %+v", spOK)
	}
	spListOut := runCLI("spfa-list", "--org-id", org.OrgID)
	if !strings.Contains(spListOut, spOK.ProofID) || !strings.Contains(spListOut, spBrk.ProofID) {
		t.Fatalf("expected spfa-list to include proofs:\n%s", spListOut)
	}

	// =========================================================================
	// PILLAR 3: Paige-Saunders Golub-Kahan LSQR (/observability)
	// =========================================================================
	lqBrkOut := runCLI("lsqr-rankdef-drill", "--org-id", org.OrgID, "--name", "dupcol-rankdef-lsqr-v57")
	var lqBrk domain.LSQRScanRecord
	if err := json.Unmarshal([]byte(lqBrkOut), &lqBrk); err != nil {
		t.Fatalf("unmarshal lsqr-rankdef-drill: %v\n%s", err, lqBrkOut)
	}
	if lqBrk.Verdict != "VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION" || lqBrk.GateLSQRSafe {
		t.Fatalf("expected VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION, got %+v", lqBrk)
	}

	lqWrnOut := runCLI("lsqr-collinear-drill", "--org-id", org.OrgID, "--name", "collinear72-lsqr-v57")
	var lqWrn domain.LSQRScanRecord
	if err := json.Unmarshal([]byte(lqWrnOut), &lqWrn); err != nil {
		t.Fatalf("unmarshal lsqr-collinear-drill: %v\n%s", err, lqWrnOut)
	}
	if lqWrn.Verdict != "WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP" || !lqWrn.GateLSQRSafe {
		t.Fatalf("expected WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP, got %+v", lqWrn)
	}

	lqOKOut := runCLI("lsqr-scan", "--org-id", org.OrgID, "--name", "prod-10x6-lsqr-v57")
	var lqOK domain.LSQRScanRecord
	if err := json.Unmarshal([]byte(lqOKOut), &lqOK); err != nil {
		t.Fatalf("unmarshal lsqr-scan: %v\n%s", err, lqOKOut)
	}
	if lqOK.Verdict != "CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED" || !lqOK.GateLSQRSafe || !lqOK.NormalEqStationaryOK || !lqOK.BidiagonalOrthoVerified {
		t.Fatalf("expected CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED, got %+v", lqOK)
	}
	lqListOut := runCLI("lsqr-list", "--org-id", org.OrgID)
	if !strings.Contains(lqListOut, lqOK.ScanID) || !strings.Contains(lqListOut, lqBrk.ScanID) {
		t.Fatalf("expected lsqr-list to include scans:\n%s", lqListOut)
	}

	// =========================================================================
	// PILLAR 4: Steffensen Derivative-Free Aitken-Delta^2 (/billing)
	// =========================================================================
	stBrkOut := runCLI("steffensen-surge-drill", "--org-id", org.OrgID, "--name", "surge-706-steff-v57")
	var stBrk domain.SteffensenPlanRecord
	if err := json.Unmarshal([]byte(stBrkOut), &stBrk); err != nil {
		t.Fatalf("unmarshal steffensen-surge-drill: %v\n%s", err, stBrkOut)
	}
	if stBrk.Verdict != "VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH" || stBrk.GateSteffensenSafe {
		t.Fatalf("expected VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH, got %+v", stBrk)
	}

	stWrnOut := runCLI("steffensen-safeguard-drill", "--org-id", org.OrgID, "--name", "atan-safeguard-steff-v57")
	var stWrn domain.SteffensenPlanRecord
	if err := json.Unmarshal([]byte(stWrnOut), &stWrn); err != nil {
		t.Fatalf("unmarshal steffensen-safeguard-drill: %v\n%s", err, stWrnOut)
	}
	if stWrn.Verdict != "WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP" || !stWrn.GateSteffensenSafe || stWrn.TotalSafeguardFallbacks < 1 {
		t.Fatalf("expected WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP, got %+v", stWrn)
	}

	stOKOut := runCLI("steffensen-solve", "--org-id", org.OrgID, "--name", "prod-4pool-steff-v57")
	var stOK domain.SteffensenPlanRecord
	if err := json.Unmarshal([]byte(stOKOut), &stOK); err != nil {
		t.Fatalf("unmarshal steffensen-solve: %v\n%s", err, stOKOut)
	}
	if stOK.Verdict != "CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL" || !stOK.GateSteffensenSafe || !stOK.QuadraticGainVerified {
		t.Fatalf("expected CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL, got %+v", stOK)
	}
	stListOut := runCLI("steffensen-list", "--org-id", org.OrgID)
	if !strings.Contains(stListOut, stOK.PlanID) || !strings.Contains(stListOut, stBrk.PlanID) {
		t.Fatalf("expected steffensen-list to include plans:\n%s", stListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V57 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave53#EulerianSPFALSQRSteffensen435!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave53-dr-restored"), snapBytes, "Wave53#EulerianSPFALSQRSteffensen435!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableEulerianProofs,
		domain.TableSPFAProofs,
		domain.TableLSQRScans,
		domain.TableSteffensenPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 53 Migration v57 table %s, got %v", tbl, drRep.TableRowCounts)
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
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave53-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Eulerian + declarative-dialog-popover-control + animate-to-from-top-layer + accessible-error-announcement
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("eulerian-hierholzer-section")
	euUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('eulerian-hierholzer-section');
		const showBtn = sec?.querySelector('button[commandfor="eulerian-degree-dlg"][command="show-modal"]');
		const dlg = document.getElementById('eulerian-degree-dlg');
		const closeBtn = dlg?.querySelector('button[commandfor="eulerian-degree-dlg"][command="close"]');
		const allowDiscreteOK = Boolean(dlg && getComputedStyle(dlg).transitionBehavior.includes('allow-discrete'));
		showBtn?.click();
		const openedModalOK = Boolean(dlg?.open);
		closeBtn?.click();
		const closedModalOK = Boolean(dlg && !dlg.open);

		// Verify required-field-feedback + accessible-error-announcement dynamic aria-describedby & aria-invalid sync
		const inp = document.getElementById('eul-name');
		let a11yErrSyncOK = false;
		if (inp) {
			const cleanDescBefore = !(inp.getAttribute('aria-describedby') || '').includes('eul-name-error') && inp.getAttribute('aria-invalid') === 'false';
			const prev = inp.value;
			inp.value = 'x';
			inp.dispatchEvent(new Event('input', { bubbles: true }));
			inp.dispatchEvent(new Event('invalid', { bubbles: false }));
			// Trigger sync via forceInvalid/invalid capture listener
			const invalidSynced = inp.getAttribute('aria-invalid') === 'true' && (inp.getAttribute('aria-describedby') || '').includes('eul-name-error');
			inp.value = prev;
			inp.classList.remove('user-invalid-fallback');
			inp.dispatchEvent(new Event('input', { bubbles: true }));
			inp.dispatchEvent(new Event('change', { bubbles: true }));
			const restoredSynced = inp.getAttribute('aria-invalid') === 'false' && !(inp.getAttribute('aria-describedby') || '').includes('eul-name-error');
			a11yErrSyncOK = cleanDescBefore && invalidSynced && restoredSynced;
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT'),
			hasWarn: sec?.innerText.includes('WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW'),
			hasBreach: sec?.innerText.includes('VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			allowDiscreteOK,
			openedModalOK,
			closedModalOK,
			a11yErrSyncOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"allowDiscreteOK":true`,
		`"openedModalOK":true`,
		`"closedModalOK":true`,
		`"a11yErrSyncOK":true`,
	} {
		if !strings.Contains(euUI, want) {
			t.Fatalf("missing %s in Eulerian UI check on /servers: %s", want, euUI)
		}
	}
	time.Sleep(300 * time.Millisecond)
	saveShot("after-wave53-servers-eulerian-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers eulerian")

	// 2. /networking: SPFA SLF/LLL + slider + tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("spfa-slf-section")
	spUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('spfa-slf-section');
		const slider = document.getElementById('spfa-lat-slider');
		if (slider) {
			slider.value = '34';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="spfa-lat-slider"]')?.textContent === '34ms';
		const tab0 = document.getElementById('spfa-tab-routes-0');
		const tab1 = document.getElementById('spfa-tab-audit-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SPFA_SLF_LLL_SHORTEST_TREE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SPFA_REQUEUE_CHURN_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SPFA_NEGATIVE_CYCLE_OR_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(spUI, want) {
			t.Fatalf("missing %s in SPFA UI check on /networking: %s", want, spUI)
		}
	}
	saveShot("after-wave53-networking-spfa-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking spfa")

	// 3. /observability: LSQR + declarative-dialog-popover-control (command="toggle-popover" without popovertarget + hide-popover focus return) + sortable table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("lsqr-paige-section")
	lqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('lsqr-paige-section');
		const popBtn = document.getElementById('lsqr-kappa-btn');
		const pop = document.getElementById('lsqr-kappa-popover');
		const hideBtn = pop?.querySelector('button[command="hide-popover"][commandfor="lsqr-kappa-popover"]');
		const noDoubleToggleAttrOK = Boolean(popBtn && !popBtn.hasAttribute('popovertarget') && popBtn.getAttribute('command') === 'toggle-popover');
		popBtn?.click();
		const popOpenedOK = Boolean(pop?.matches(':popover-open') && popBtn?.getAttribute('aria-expanded') === 'true');
		hideBtn?.click();
		const popClosedOK = Boolean(pop && !pop.matches(':popover-open') && popBtn?.getAttribute('aria-expanded') === 'false');
		const tbl = document.getElementById('lsqr-table-0');
		const colBtn = tbl?.querySelector('thead th[data-sort-label="Column Norm"] button[command="--sort"]');
		colBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION'),
			noDoubleToggleAttrOK,
			popOpenedOK,
			popClosedOK,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"noDoubleToggleAttrOK":true`,
		`"popOpenedOK":true`,
		`"popClosedOK":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(lqUI, want) {
			t.Fatalf("missing %s in LSQR UI check on /observability: %s", want, lqUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave53-observability-lsqr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability lsqr")

	// 4. /billing: Steffensen + content-first-noise-reduction (compact bar < 12% viewport + closed-by-default <details>)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("steffensen-aitken-section")
	stUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('steffensen-aitken-section');
		const stickyBar = sec?.querySelector('.rf-w53-compact-bar');
		const compactBarOK = Boolean(stickyBar && stickyBar.getBoundingClientRect().height <= window.innerHeight * 0.12);
		const disclosures = sec ? [...sec.querySelectorAll('details.rf-w53-disclosure')] : [];
		const collapsedNoiseOK = disclosures.length === 3 && disclosures.every((d) => !d.open);
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH'),
			compactBarOK,
			collapsedNoiseOK,
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"compactBarOK":true`,
		`"collapsedNoiseOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(stUI, want) {
			t.Fatalf("missing %s in Steffensen UI check on /billing: %s", want, stUI)
		}
	}
	saveShot("after-wave53-billing-steffensen-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing steffensen")

	// Mobile 390x844 captures + @container stacked article header & LSQR table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("eulerian-hierholzer-section")
	saveShot("after-wave53-servers-eulerian-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers eulerian")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("spfa-slf-section")
	saveShot("after-wave53-networking-spfa-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking spfa")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("lsqr-paige-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#lsqr-paige-section table.rf-w53-table-lsqr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Paige-Saunders LSQR table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave53-observability-lsqr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability lsqr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("steffensen-aitken-section")
	saveShot("after-wave53-billing-steffensen-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing steffensen")

	cdp.assertZeroBrowserErrors(t)
}
