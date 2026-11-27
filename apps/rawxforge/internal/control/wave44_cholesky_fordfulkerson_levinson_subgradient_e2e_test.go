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

func TestWave44CholeskyFordFulkersonLevinsonAndSubgradient(t *testing.T) {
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
		"wave44-admin@firstprinciplelab.test",
		"Cholesky, Gabow Scaling, Levinson & Polyak Architect",
		"FirstPrinciple#2026!",
		"First Principle Inertia & Crease Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "cholesky-gabow-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave44-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave44-cli")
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
	repoDir := filepath.Join(baseDir, "wave44-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave44-cholesky-gabow-api", "fpl/wave44-cholesky-gabow-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 44 Cholesky, Gabow Scaling, Levinson & Polyak", "Banachiewicz-Cholesky Inertia, Gabow Scaling Max-Flow, Levinson-Durbin AR(p) & Polyak Subgradient")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "cholesky-gabow-edge-service",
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
		Name:             "Cholesky Scaling Production",
		Kind:             "production",
		Domain:           "wave44.cholesky.local",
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
	// PILLAR 1: Banachiewicz-Cholesky SPD L L^T & Sylvester Inertia (/servers + HostAgent)
	// =========================================================================
	chBrkOut := runCLI("cholesky-indefinite-drill", "--org-id", org.OrgID, "--name", "indefinite-saddle-chl-v48")
	var chBrk domain.CholeskyProofRecord
	if err := json.Unmarshal([]byte(chBrkOut), &chBrk); err != nil {
		t.Fatalf("unmarshal cholesky-indefinite-drill: %v\n%s", err, chBrkOut)
	}
	if chBrk.Verdict != "VIOLATED_INDEFINITE_SYLVESTER_INERTIA" || chBrk.GateSPDInertiaSafe || !chBrk.HostAgentVerified || chBrk.InertiaNegativeMinus < 1 {
		t.Fatalf("expected VIOLATED_INDEFINITE_SYLVESTER_INERTIA with negative Sylvester inertia on HostAgent, got %+v", chBrk)
	}

	chWrnOut := runCLI("cholesky-kappa-drill", "--org-id", org.OrgID, "--name", "weak-chain-kappa-chl-v48")
	var chWrn domain.CholeskyProofRecord
	if err := json.Unmarshal([]byte(chWrnOut), &chWrn); err != nil {
		t.Fatalf("unmarshal cholesky-kappa-drill: %v\n%s", err, chWrnOut)
	}
	if chWrn.Verdict != "WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA" || !chWrn.GateSPDInertiaSafe || !chWrn.HostAgentVerified {
		t.Fatalf("expected WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA on HostAgent, got %+v", chWrn)
	}

	chOKOut := runCLI("cholesky-certify", "--org-id", org.OrgID, "--name", "prod-5numa-spd-chl-v48")
	var chOK domain.CholeskyProofRecord
	if err := json.Unmarshal([]byte(chOKOut), &chOK); err != nil {
		t.Fatalf("unmarshal cholesky-certify: %v\n%s", err, chOKOut)
	}
	if chOK.Verdict != "CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE" || !chOK.GateSPDInertiaSafe || !chOK.HostAgentVerified || !chOK.LLTReconstructionVerified {
		t.Fatalf("expected CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE on HostAgent, got %+v", chOK)
	}
	chListOut := runCLI("cholesky-list", "--org-id", org.OrgID)
	if !strings.Contains(chListOut, chOK.ProofID) || !strings.Contains(chListOut, chBrk.ProofID) {
		t.Fatalf("expected cholesky-list to include proofs:\n%s", chListOut)
	}

	// =========================================================================
	// PILLAR 2: Gabow Capacity-Scaling Ford-Fulkerson Max-Flow (/networking + HostAgent)
	// =========================================================================
	ffBrkOut := runCLI("fordfulkerson-deficit-drill", "--org-id", org.OrgID, "--name", "severed-cutset-ffk-v48")
	var ffBrk domain.FordFulkersonProofRecord
	if err := json.Unmarshal([]byte(ffBrkOut), &ffBrk); err != nil {
		t.Fatalf("unmarshal fordfulkerson-deficit-drill: %v\n%s", err, ffBrkOut)
	}
	if ffBrk.Verdict != "VIOLATED_MINCUT_BOTTLENECK_DEFICIT" || ffBrk.GateMaxFlowSafe || !ffBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_MINCUT_BOTTLENECK_DEFICIT on HostAgent, got %+v", ffBrk)
	}

	ffWrnOut := runCLI("fordfulkerson-headroom-drill", "--org-id", org.OrgID, "--name", "tight-165g-headroom-ffk-v48")
	var ffWrn domain.FordFulkersonProofRecord
	if err := json.Unmarshal([]byte(ffWrnOut), &ffWrn); err != nil {
		t.Fatalf("unmarshal fordfulkerson-headroom-drill: %v\n%s", err, ffWrnOut)
	}
	if ffWrn.Verdict != "WARN_MINCUT_HEADROOM_TIGHT" || !ffWrn.GateMaxFlowSafe || !ffWrn.HostAgentVerified {
		t.Fatalf("expected WARN_MINCUT_HEADROOM_TIGHT on HostAgent, got %+v", ffWrn)
	}

	ffOKOut := runCLI("fordfulkerson-certify", "--org-id", org.OrgID, "--name", "prod-200g-wan-ffk-v48")
	var ffOK domain.FordFulkersonProofRecord
	if err := json.Unmarshal([]byte(ffOKOut), &ffOK); err != nil {
		t.Fatalf("unmarshal fordfulkerson-certify: %v\n%s", err, ffOKOut)
	}
	if ffOK.Verdict != "CERTIFIED_SCALING_MAXFLOW_SURPLUS" || !ffOK.GateMaxFlowSafe || !ffOK.HostAgentVerified || !ffOK.StrongMaxFlowMinCutVerified {
		t.Fatalf("expected CERTIFIED_SCALING_MAXFLOW_SURPLUS on HostAgent, got %+v", ffOK)
	}
	ffListOut := runCLI("fordfulkerson-list", "--org-id", org.OrgID)
	if !strings.Contains(ffListOut, ffOK.ProofID) || !strings.Contains(ffListOut, ffBrk.ProofID) {
		t.Fatalf("expected fordfulkerson-list to include proofs:\n%s", ffListOut)
	}

	// =========================================================================
	// PILLAR 3: Levinson-Durbin Toeplitz Yule-Walker & Schur Scanner (/observability)
	// =========================================================================
	lvBrkOut := runCLI("levinson-unstable-drill", "--org-id", org.OrgID, "--name", "non-pd-bochner-lev-v48")
	var lvBrk domain.LevinsonScanRecord
	if err := json.Unmarshal([]byte(lvBrkOut), &lvBrk); err != nil {
		t.Fatalf("unmarshal levinson-unstable-drill: %v\n%s", err, lvBrkOut)
	}
	if lvBrk.Verdict != "VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE" || lvBrk.GateSchurStable {
		t.Fatalf("expected VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE, got %+v", lvBrk)
	}

	lvWrnOut := runCLI("levinson-ring-drill", "--org-id", org.OrgID, "--name", "persistent-k88-ring-lev-v48")
	var lvWrn domain.LevinsonScanRecord
	if err := json.Unmarshal([]byte(lvWrnOut), &lvWrn); err != nil {
		t.Fatalf("unmarshal levinson-ring-drill: %v\n%s", err, lvWrnOut)
	}
	if lvWrn.Verdict != "WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE" || !lvWrn.GateSchurStable {
		t.Fatalf("expected WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE, got %+v", lvWrn)
	}

	lvOKOut := runCLI("levinson-scan", "--org-id", org.OrgID, "--name", "prod-ar6-schur-lev-v48")
	var lvOK domain.LevinsonScanRecord
	if err := json.Unmarshal([]byte(lvOKOut), &lvOK); err != nil {
		t.Fatalf("unmarshal levinson-scan: %v\n%s", err, lvOKOut)
	}
	if lvOK.Verdict != "CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE" || !lvOK.GateSchurStable || !lvOK.SchurMinimumPhaseVerified {
		t.Fatalf("expected CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE, got %+v", lvOK)
	}
	lvListOut := runCLI("levinson-list", "--org-id", org.OrgID)
	if !strings.Contains(lvListOut, lvOK.ScanID) || !strings.Contains(lvListOut, lvBrk.ScanID) {
		t.Fatalf("expected levinson-list to include scans:\n%s", lvListOut)
	}

	// =========================================================================
	// PILLAR 4: Polyak Step-Size Subgradient Nonsmooth Spend Optimizer (/billing)
	// =========================================================================
	sgBrkOut := runCLI("subgradient-breach-drill", "--org-id", org.OrgID, "--name", "surge-420-breach-sbg-v48")
	var sgBrk domain.SubgradientPlanRecord
	if err := json.Unmarshal([]byte(sgBrkOut), &sgBrk); err != nil {
		t.Fatalf("unmarshal subgradient-breach-drill: %v\n%s", err, sgBrkOut)
	}
	if sgBrk.Verdict != "VIOLATED_SUBGRADIENT_CAP_BREACH" || sgBrk.GateSubgradSafe {
		t.Fatalf("expected VIOLATED_SUBGRADIENT_CAP_BREACH, got %+v", sgBrk)
	}

	sgWrnOut := runCLI("subgradient-kink-drill", "--org-id", org.OrgID, "--name", "tight-495-crease-sbg-v48")
	var sgWrn domain.SubgradientPlanRecord
	if err := json.Unmarshal([]byte(sgWrnOut), &sgWrn); err != nil {
		t.Fatalf("unmarshal subgradient-kink-drill: %v\n%s", err, sgWrnOut)
	}
	if sgWrn.Verdict != "WARN_KINK_OSCILLATION_OR_CAP_TIGHT" || !sgWrn.GateSubgradSafe {
		t.Fatalf("expected WARN_KINK_OSCILLATION_OR_CAP_TIGHT, got %+v", sgWrn)
	}

	sgOKOut := runCLI("subgradient-optimize", "--org-id", org.OrgID, "--name", "prod-3plane-polyak-sbg-v48")
	var sgOK domain.SubgradientPlanRecord
	if err := json.Unmarshal([]byte(sgOKOut), &sgOK); err != nil {
		t.Fatalf("unmarshal subgradient-optimize: %v\n%s", err, sgOKOut)
	}
	if sgOK.Verdict != "CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL" || !sgOK.GateSubgradSafe || !sgOK.DualLowerBoundVerified || !sgOK.PolyakGapConverged {
		t.Fatalf("expected CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL, got %+v", sgOK)
	}
	sgListOut := runCLI("subgradient-list", "--org-id", org.OrgID)
	if !strings.Contains(sgListOut, sgOK.PlanID) || !strings.Contains(sgListOut, sgBrk.PlanID) {
		t.Fatalf("expected subgradient-list to include plans:\n%s", sgListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V48 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave44#CholeskyFordFulkersonLevinsonSubgradient!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave44-dr-restored"), snapBytes, "Wave44#CholeskyFordFulkersonLevinsonSubgradient!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCholeskyProofs,
		domain.TableFordFulkersonProofs,
		domain.TableLevinsonScans,
		domain.TableSubgradientPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 44 Migration v48 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave44-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Cholesky + switch control (native or feature-detected role="switch" + aria-checked fallback) + content-visibility:auto + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	kbdReachOK := cdp.evalString(t, `(() => {
		const inp = document.getElementById('chl-name');
		if (!inp) return 'false';
		inp.focus();
		return String(document.activeElement === inp && getComputedStyle(document.getElementById('cholesky-inertia-section')).contentVisibility === 'auto');
	})()`)
	if kbdReachOK != "true" {
		t.Fatalf("expected content-visibility:auto section #cholesky-inertia-section to remain keyboard-reachable, got %s", kbdReachOK)
	}
	scrollSection("cholesky-inertia-section")
	chUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cholesky-inertia-section');
		const sw = document.getElementById('chl-ldl-switch');
		let switchOK = false;
		if (sw && sw.hasAttribute('switch') && sw.labels?.length === 1) {
			const nativeSupported = 'switch' in HTMLInputElement.prototype;
			sw.checked = false;
			sw.dispatchEvent(new Event('change', { bubbles: true }));
			const uncheckedOK = nativeSupported || (sw.getAttribute('role') === 'switch' && sw.getAttribute('aria-checked') === 'false' && sw.classList.contains('rf-switch-fallback'));
			sw.checked = true;
			sw.dispatchEvent(new Event('change', { bubbles: true }));
			const checkedOK = nativeSupported || (sw.getAttribute('role') === 'switch' && sw.getAttribute('aria-checked') === 'true');
			switchOK = uncheckedOK && checkedOK;
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 15 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const h2 = sec?.querySelector('.card-header h2');
		const p = sec?.querySelector('.card-body > p');
		const textWrapOK = Boolean(h2 && p && getComputedStyle(h2).textWrap === 'balance' && getComputedStyle(p).textWrap === 'pretty');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CHOLESKY_SPD_INERTIA_POSITIVE'),
			hasWarn: sec?.innerText.includes('WARN_NEAR_SEMIDEFINITE_HIGH_KAPPA'),
			hasBreach: sec?.innerText.includes('VIOLATED_INDEFINITE_SYLVESTER_INERTIA'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			switchOK,
			ringsOK,
			barsOK,
			closedByDefault,
			noHeadingInSummary,
			textWrapOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"switchOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
		`"noHeadingInSummary":true`,
		`"textWrapOK":true`,
	} {
		if !strings.Contains(chUI, want) {
			t.Fatalf("missing %s in Cholesky UI check on /servers: %s", want, chUI)
		}
	}
	saveShot("after-wave44-servers-cholesky-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers cholesky")

	// 2. /networking: FordFulkerson + native range slider + anchor-positioned tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("fordfulkerson-scaling-section")
	ffUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('fordfulkerson-scaling-section');
		const slider = document.getElementById('ffk-surplus-slider');
		const outEl = sec?.querySelector('output[data-slider-for="ffk-surplus-slider"]');
		let sliderSynced = false;
		if (slider && outEl) {
			slider.value = '125';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
			sliderSynced = slider.style.getPropertyValue('--control-value') === '125' &&
				slider.getAttribute('aria-valuetext') === '125%' &&
				outEl.textContent === '125%' &&
				slider.labels?.length === 1;
			slider.value = '115';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('ffk-tab-pipes-0');
		const tab1 = document.getElementById('ffk-tab-cut-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SCALING_MAXFLOW_SURPLUS'),
			hasWarn: sec?.innerText.includes('WARN_MINCUT_HEADROOM_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_MINCUT_BOTTLENECK_DEFICIT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderSynced,
			ringsOK,
			hasAnchorTablist: Boolean(anchorTablist),
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderSynced":true`,
		`"ringsOK":true`,
		`"hasAnchorTablist":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(ffUI, want) {
			t.Fatalf("missing %s in FordFulkerson UI check on /networking: %s", want, ffUI)
		}
	}
	saveShot("after-wave44-networking-fordfulkerson-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking fordfulkerson")

	// 3. /observability: Levinson + role="toolbar" focusgroup="toolbar wrap" + toggletip + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("levinson-toeplitz-section")
	lvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('levinson-toeplitz-section');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const resetBtn = bar?.querySelector('button[data-reset-form="lev-form"]');
		const noPressedOnAction = resetBtn ? !resetBtn.hasAttribute('aria-pressed') : false;
		const warnBtn = bar?.querySelector('button[data-preset-value="near_unit_circle_persistent_ring_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('lev-preset')?.value === 'near_unit_circle_persistent_ring_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const barAnnounced = (document.getElementById('lev-toolbar-status')?.textContent || '').includes('near_unit_circle_persistent_ring_warn');
		resetBtn?.click();
		const resetOK = document.getElementById('lev-preset')?.value === 'certified_levinson_schur_minimum_phase';

		const tipBtn = sec?.querySelector('button[interestfor="lev-tip"][popovertarget="lev-tip"]');
		const tipPop = document.getElementById('lev-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';

		const tbl = document.getElementById('lev-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('lev-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'descending';
		const varBtn = tbl?.querySelector('thead th[data-sort-label="Prediction Variance"] button[command="--sort"]');
		varBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LEVINSON_SCHUR_MINIMUM_PHASE'),
			hasWarn: sec?.innerText.includes('WARN_REFLECTION_POLE_NEAR_UNIT_CIRCLE'),
			hasBreach: sec?.innerText.includes('VIOLATED_NON_POSITIVE_TOEPLITZ_OR_UNSTABLE'),
			hasToolbar: Boolean(bar),
			noPressedOnAction,
			presetSynced,
			barAnnounced,
			resetOK,
			actionShow,
			roleTooltip,
			noTableLive,
			initOneSorted,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
			statusRole: statusEl?.getAttribute('role') || '',
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasToolbar":true`,
		`"noPressedOnAction":true`,
		`"presetSynced":true`,
		`"barAnnounced":true`,
		`"resetOK":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":6`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(lvUI, want) {
			t.Fatalf("missing %s in Levinson UI check on /observability: %s", want, lvUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('lev-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('lev-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Prediction Variance',
			announced: statusTxt.includes('Sorted by Prediction Variance'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /observability, got %s", afterSortCheck)
	}
	saveShot("after-wave44-observability-levinson-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability levinson")

	// 4. /billing: Subgradient + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("subgradient-polyak-section")
	sgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('subgradient-polyak-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_POLYAK_SUBGRADIENT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_KINK_OSCILLATION_OR_CAP_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_SUBGRADIENT_CAP_BREACH'),
			ringsOK,
			barsOK,
			closedByDefault,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
	} {
		if !strings.Contains(sgUI, want) {
			t.Fatalf("missing %s in Subgradient UI check on /billing: %s", want, sgUI)
		}
	}
	saveShot("after-wave44-billing-subgradient-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing subgradient")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("cholesky-inertia-section")
	saveShot("after-wave44-servers-cholesky-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers cholesky")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("fordfulkerson-scaling-section")
	saveShot("after-wave44-networking-fordfulkerson-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking fordfulkerson")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("levinson-toeplitz-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#levinson-toeplitz-section table.rf-w44-table-lev');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Levinson table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave44-observability-levinson-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability levinson")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("subgradient-polyak-section")
	saveShot("after-wave44-billing-subgradient-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing subgradient")

	cdp.assertZeroBrowserErrors(t)
}
