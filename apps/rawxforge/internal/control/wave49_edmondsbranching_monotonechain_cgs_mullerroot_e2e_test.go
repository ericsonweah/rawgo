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

func TestWave49EdmondsBranchingMonotoneChainCGSAndMullerRoot(t *testing.T) {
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
		"wave49-admin@firstprinciplelab.test",
		"Chu-Liu Edmonds, Monotone Chain, Sonneveld CGS & Muller Architect",
		"FirstPrinciple#2026!",
		"First Principle 419-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "edmonds-monotone-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave49-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave49-cli")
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
	repoDir := filepath.Join(baseDir, "wave49-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave49-edmonds-monotone-api", "fpl/wave49-edmonds-monotone-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 49 Edmonds Branching, Monotone Chain, CGS & Muller", "Directed Arborescence, Bi-Chain Hull, Polynomial Squaring & Parabolic Clearing")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "edmonds-monotone-edge-service",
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
		Name:             "Edmonds Monotone Production",
		Kind:             "production",
		Domain:           "wave49.edmonds.local",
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
	// PILLAR 1: Chu-Liu / Edmonds Directed Arborescence (/servers + HostAgent)
	// =========================================================================
	ebBrkOut := runCLI("edmondsbranching-breach-drill", "--org-id", org.OrgID, "--name", "wan-34ms-breach-edb-v53")
	var ebBrk domain.EdmondsBranchingProofRecord
	if err := json.Unmarshal([]byte(ebBrkOut), &ebBrk); err != nil {
		t.Fatalf("unmarshal edmondsbranching-breach-drill: %v\n%s", err, ebBrkOut)
	}
	if ebBrk.Verdict != "VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH" || ebBrk.GateEdmondsBranchingSafe || !ebBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH on HostAgent, got %+v", ebBrk)
	}

	ebWrnOut := runCLI("edmondsbranching-cycle-drill", "--org-id", org.OrgID, "--name", "dual-cycle-22ms-edb-v53")
	var ebWrn domain.EdmondsBranchingProofRecord
	if err := json.Unmarshal([]byte(ebWrnOut), &ebWrn); err != nil {
		t.Fatalf("unmarshal edmondsbranching-cycle-drill: %v\n%s", err, ebWrnOut)
	}
	if ebWrn.Verdict != "WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP" || !ebWrn.GateEdmondsBranchingSafe || !ebWrn.HostAgentVerified {
		t.Fatalf("expected WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP on HostAgent, got %+v", ebWrn)
	}

	ebOKOut := runCLI("edmondsbranching-certify", "--org-id", org.OrgID, "--name", "prod-6host-msa-edb-v53")
	var ebOK domain.EdmondsBranchingProofRecord
	if err := json.Unmarshal([]byte(ebOKOut), &ebOK); err != nil {
		t.Fatalf("unmarshal edmondsbranching-certify: %v\n%s", err, ebOKOut)
	}
	if ebOK.Verdict != "CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL" || !ebOK.GateEdmondsBranchingSafe || !ebOK.HostAgentVerified || !ebOK.ExactOptimalityVerified {
		t.Fatalf("expected CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL on HostAgent, got %+v", ebOK)
	}
	ebListOut := runCLI("edmondsbranching-list", "--org-id", org.OrgID)
	if !strings.Contains(ebListOut, ebOK.ProofID) || !strings.Contains(ebListOut, ebBrk.ProofID) {
		t.Fatalf("expected edmondsbranching-list to include proofs:\n%s", ebListOut)
	}

	// =========================================================================
	// PILLAR 2: Andrew Monotone Chain Bi-Hull (/networking + HostAgent)
	// =========================================================================
	mcBrkOut := runCLI("monotonechain-breach-drill", "--org-id", org.OrgID, "--name", "east-spike-51ms-mch-v53")
	var mcBrk domain.MonotoneChainProofRecord
	if err := json.Unmarshal([]byte(mcBrkOut), &mcBrk); err != nil {
		t.Fatalf("unmarshal monotonechain-breach-drill: %v\n%s", err, mcBrkOut)
	}
	if mcBrk.Verdict != "VIOLATED_MONOTONE_CHAIN_SLA_BREACH" || mcBrk.GateMonotoneChainSafe || !mcBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_MONOTONE_CHAIN_SLA_BREACH on HostAgent, got %+v", mcBrk)
	}

	mcWrnOut := runCLI("monotonechain-ridge-drill", "--org-id", org.OrgID, "--name", "upper-ridge-38ms-mch-v53")
	var mcWrn domain.MonotoneChainProofRecord
	if err := json.Unmarshal([]byte(mcWrnOut), &mcWrn); err != nil {
		t.Fatalf("unmarshal monotonechain-ridge-drill: %v\n%s", err, mcWrnOut)
	}
	if mcWrn.Verdict != "WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP" || !mcWrn.GateMonotoneChainSafe || !mcWrn.HostAgentVerified {
		t.Fatalf("expected WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP on HostAgent, got %+v", mcWrn)
	}

	mcOKOut := runCLI("monotonechain-certify", "--org-id", org.OrgID, "--name", "prod-14sample-h6-mch-v53")
	var mcOK domain.MonotoneChainProofRecord
	if err := json.Unmarshal([]byte(mcOKOut), &mcOK); err != nil {
		t.Fatalf("unmarshal monotonechain-certify: %v\n%s", err, mcOKOut)
	}
	if mcOK.Verdict != "CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE" || !mcOK.GateMonotoneChainSafe || !mcOK.HostAgentVerified || !mcOK.MinkowskiSupportVerified {
		t.Fatalf("expected CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE on HostAgent, got %+v", mcOK)
	}
	mcListOut := runCLI("monotonechain-list", "--org-id", org.OrgID)
	if !strings.Contains(mcListOut, mcOK.ProofID) || !strings.Contains(mcListOut, mcBrk.ProofID) {
		t.Fatalf("expected monotonechain-list to include proofs:\n%s", mcListOut)
	}

	// =========================================================================
	// PILLAR 3: Sonneveld CGS Polynomial-Squaring Solver (/observability)
	// =========================================================================
	cgBrkOut := runCLI("cgs-singular-drill", "--org-id", org.OrgID, "--name", "shadow-breakdown-cgs-v53")
	var cgBrk domain.CGSScanRecord
	if err := json.Unmarshal([]byte(cgBrkOut), &cgBrk); err != nil {
		t.Fatalf("unmarshal cgs-singular-drill: %v\n%s", err, cgBrkOut)
	}
	if cgBrk.Verdict != "VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE" || cgBrk.GateCGSSafe {
		t.Fatalf("expected VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE, got %+v", cgBrk)
	}

	cgWrnOut := runCLI("cgs-spike-drill", "--org-id", org.OrgID, "--name", "skew73-spike-cgs-v53")
	var cgWrn domain.CGSScanRecord
	if err := json.Unmarshal([]byte(cgWrnOut), &cgWrn); err != nil {
		t.Fatalf("unmarshal cgs-spike-drill: %v\n%s", err, cgWrnOut)
	}
	if cgWrn.Verdict != "WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW" || !cgWrn.GateCGSSafe {
		t.Fatalf("expected WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW, got %+v", cgWrn)
	}

	cgOKOut := runCLI("cgs-scan", "--org-id", org.OrgID, "--name", "prod-6stage-phi2-cgs-v53")
	var cgOK domain.CGSScanRecord
	if err := json.Unmarshal([]byte(cgOKOut), &cgOK); err != nil {
		t.Fatalf("unmarshal cgs-scan: %v\n%s", err, cgOKOut)
	}
	if cgOK.Verdict != "CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED" || !cgOK.GateCGSSafe || !cgOK.ZeroTransposeVerified || cgOK.TransposeCallsCount != 0 {
		t.Fatalf("expected CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED, got %+v", cgOK)
	}
	cgListOut := runCLI("cgs-list", "--org-id", org.OrgID)
	if !strings.Contains(cgListOut, cgOK.ScanID) || !strings.Contains(cgListOut, cgBrk.ScanID) {
		t.Fatalf("expected cgs-list to include scans:\n%s", cgListOut)
	}

	// =========================================================================
	// PILLAR 4: Muller Three-Point Parabolic Tariff Solver (/billing)
	// =========================================================================
	mrBrkOut := runCLI("mullerroot-surge-drill", "--org-id", org.OrgID, "--name", "surge-690-breach-mlr-v53")
	var mrBrk domain.MullerRootPlanRecord
	if err := json.Unmarshal([]byte(mrBrkOut), &mrBrk); err != nil {
		t.Fatalf("unmarshal mullerroot-surge-drill: %v\n%s", err, mrBrkOut)
	}
	if mrBrk.Verdict != "VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH" || mrBrk.GateMullerSafe {
		t.Fatalf("expected VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH, got %+v", mrBrk)
	}

	mrWrnOut := runCLI("mullerroot-steep-drill", "--org-id", org.OrgID, "--name", "sinh-520-ceiling-mlr-v53")
	var mrWrn domain.MullerRootPlanRecord
	if err := json.Unmarshal([]byte(mrWrnOut), &mrWrn); err != nil {
		t.Fatalf("unmarshal mullerroot-steep-drill: %v\n%s", err, mrWrnOut)
	}
	if mrWrn.Verdict != "WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP" || !mrWrn.GateMullerSafe {
		t.Fatalf("expected WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP, got %+v", mrWrn)
	}

	mrOKOut := runCLI("mullerroot-solve", "--org-id", org.OrgID, "--name", "prod-4pool-p184-mlr-v53")
	var mrOK domain.MullerRootPlanRecord
	if err := json.Unmarshal([]byte(mrOKOut), &mrOK); err != nil {
		t.Fatalf("unmarshal mullerroot-solve: %v\n%s", err, mrOKOut)
	}
	if mrOK.Verdict != "CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL" || !mrOK.GateMullerSafe || !mrOK.SuperlinearGainVerified {
		t.Fatalf("expected CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL, got %+v", mrOK)
	}
	mrListOut := runCLI("mullerroot-list", "--org-id", org.OrgID)
	if !strings.Contains(mrListOut, mrOK.PlanID) || !strings.Contains(mrListOut, mrBrk.PlanID) {
		t.Fatalf("expected mullerroot-list to include plans:\n%s", mrListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V53 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave49#EdmondsMonotoneCGSMuller!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave49-dr-restored"), snapBytes, "Wave49#EdmondsMonotoneCGSMuller!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableEdmondsBranchingProofs,
		domain.TableMonotoneChainProofs,
		domain.TableCGSScans,
		domain.TableMullerRootPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 49 Migration v53 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave49-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: EdmondsBranching + single-line-overflow + accessible-generated-content + selector-atrule-combinations
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("edmondsbranching-arborescence-section")
	ebUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('edmondsbranching-arborescence-section');
		const single = sec?.querySelector('.rf-w49-single-line');
		const singleOverflowHiddenOK = Boolean(single && getComputedStyle(single).overflowX === 'hidden' && getComputedStyle(single).whiteSpace === 'nowrap');
		const btn = sec?.querySelector('button.rf-w49-action-btn');
		const beforeContent = btn ? getComputedStyle(btn, '::before').content : '';
		const genContentOK = Boolean(btn && beforeContent && beforeContent !== 'none');
		const shells = sec ? [...sec.querySelectorAll('.rf-w49-assurance-shell')] : [];
		const warnShell = shells.find((s) => s.dataset.verdictTier === 'warn');
		const breachShell = shells.find((s) => s.dataset.verdictTier === 'breach');
		const styleComboOK = Boolean(
			warnShell && getComputedStyle(warnShell).borderLeftColor === 'rgb(217, 119, 6)' &&
			breachShell && getComputedStyle(breachShell).borderLeftColor === 'rgb(220, 38, 38)'
		);
		const badgesInsideShellOK = shells.length === 3 && shells.every((s) => {
			const b = s.querySelector(':scope > .rf-w47-proof-head > .rf-badge');
			return Boolean(b && b.getBoundingClientRect().right <= s.getBoundingClientRect().right + 0.5);
		});
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			singleOverflowHiddenOK,
			genContentOK,
			styleComboOK,
			badgesInsideShellOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"singleOverflowHiddenOK":true`,
		`"genContentOK":true`,
		`"styleComboOK":true`,
		`"badgesInsideShellOK":true`,
	} {
		if !strings.Contains(ebUI, want) {
			t.Fatalf("missing %s in EdmondsBranching UI check on /servers: %s", want, ebUI)
		}
	}
	saveShot("after-wave49-servers-edmondsbranching-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers edmondsbranching")

	// 2. /networking: MonotoneChain + slider + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("monotonechain-envelope-section")
	mcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('monotonechain-envelope-section');
		const slider = document.getElementById('mch-lat-slider');
		if (slider) {
			slider.value = '56';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="mch-lat-slider"]')?.textContent === '56ms';
		const tab0 = document.getElementById('mch-tab-hull-0');
		const tab1 = document.getElementById('mch-tab-sup-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_MONOTONE_CHAIN_SLA_BREACH'),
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
		if !strings.Contains(mcUI, want) {
			t.Fatalf("missing %s in MonotoneChain UI check on /networking: %s", want, mcUI)
		}
	}
	saveShot("after-wave49-networking-monotonechain-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking monotonechain")

	// 3. /observability: Sonneveld CGS + natural-interactions spring popover + toolbar + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("cgs-polysquare-section")
	cgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cgs-polysquare-section');
		const pop = document.getElementById('cgs-tip');
		const tipBtn = sec?.querySelector('button[popovertarget="cgs-tip"]');
		tipBtn?.click();
		const popOpenedOK = Boolean(pop && pop.matches(':popover-open'));
		if (popOpenedOK) pop.hidePopover();
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="nonnormal_transient_spike_overshoot_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('cgs-preset')?.value === 'nonnormal_transient_spike_overshoot_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="cgs-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('cgs-table-0');
		const skewBtn = tbl?.querySelector('thead th[data-sort-label="Row Skew Norm"] button[command="--sort"]');
		skewBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW'),
			hasBreach: sec?.innerText.includes('VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE'),
			popOpenedOK,
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"popOpenedOK":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(cgUI, want) {
			t.Fatalf("missing %s in CGS UI check on /observability: %s", want, cgUI)
		}
	}
	saveShot("after-wave49-observability-cgs-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability cgs")

	// 4. /billing: MullerRoot + progress-ring + progress bars + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("mullerroot-parabolic-section")
	mrUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('mullerroot-parabolic-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH'),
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
		if !strings.Contains(mrUI, want) {
			t.Fatalf("missing %s in MullerRoot UI check on /billing: %s", want, mrUI)
		}
	}
	saveShot("after-wave49-billing-mullerroot-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing mullerroot")

	// Mobile 390x844 captures + @container stacked proof header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("edmondsbranching-arborescence-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#edmondsbranching-arborescence-section .rf-w47-proof-head');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected .rf-w47-proof-head to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave49-servers-edmondsbranching-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers edmondsbranching")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("monotonechain-envelope-section")
	saveShot("after-wave49-networking-monotonechain-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking monotonechain")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("cgs-polysquare-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#cgs-polysquare-section table.rf-w49-table-cgs');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Sonneveld CGS table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave49-observability-cgs-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability cgs")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("mullerroot-parabolic-section")
	saveShot("after-wave49-billing-mullerroot-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing mullerroot")

	cdp.assertZeroBrowserErrors(t)
}
