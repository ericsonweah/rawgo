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

func TestWave29MeanFieldSNCBoundsBeliefPropAndCVaRES(t *testing.T) {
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
		"wave29-admin@firstprinciplelab.test",
		"MeanField, SNC, BeliefProp & CVaR Architect",
		"FirstPrinciple#2026!",
		"First Principle Stochastic Games & Risk Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mfg-snc-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave29-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave29-cli")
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
	repoDir := filepath.Join(baseDir, "wave29-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave29-mfg-snc-api", "fpl/wave29-mfg-snc-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 29 MeanField, SNC, BeliefProp & CVaR", "Coupled HJB-FP, SNC MGF Envelopes, Bethe BP & Coherent CVaR")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "mfg-snc-edge-service",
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
		Name:             "MeanField Production",
		Kind:             "production",
		Domain:           "wave29.meanfield.local",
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
	// PILLAR 1: Mean-Field Game Fokker-Planck-HJB Solver (/deployments + HostAgent)
	// =========================================================================
	mfgHerdOut := runCLI("meanfield-herd-drill", "--org-id", org.OrgID, "--name", "unjittered-herd-spike-v33")
	var mfgHerd domain.MeanFieldProofRecord
	if err := json.Unmarshal([]byte(mfgHerdOut), &mfgHerd); err != nil {
		t.Fatalf("unmarshal meanfield-herd-drill: %v\n%s", err, mfgHerdOut)
	}
	if mfgHerd.Verdict != "DIVERGED_SYNCHRONIZED_HERD_INSTABILITY" || mfgHerd.GateAllowed || !mfgHerd.HostAgentVerified {
		t.Fatalf("expected DIVERGED_SYNCHRONIZED_HERD_INSTABILITY verified on HostAgent, got %+v", mfgHerd)
	}

	mfgCongOut := runCLI("meanfield-congest-drill", "--org-id", org.OrgID, "--name", "congestion-margin-fleet-v33")
	var mfgCong domain.MeanFieldProofRecord
	if err := json.Unmarshal([]byte(mfgCongOut), &mfgCong); err != nil {
		t.Fatalf("unmarshal meanfield-congest-drill: %v\n%s", err, mfgCongOut)
	}
	if mfgCong.Verdict != "WARN_CONGESTION_SLOW_FIXED_POINT" || !mfgCong.GateAllowed || !mfgCong.HostAgentVerified {
		t.Fatalf("expected WARN_CONGESTION_SLOW_FIXED_POINT verified on HostAgent, got %+v", mfgCong)
	}

	mfgOKOut := runCLI("meanfield-solve", "--org-id", org.OrgID, "--name", "prod-lasry-lions-damped-v33")
	var mfgOK domain.MeanFieldProofRecord
	if err := json.Unmarshal([]byte(mfgOKOut), &mfgOK); err != nil {
		t.Fatalf("unmarshal meanfield-solve: %v\n%s", err, mfgOKOut)
	}
	if mfgOK.Verdict != "CERTIFIED_MFG_NASH_CONVERGED_DAMPED" || !mfgOK.GateAllowed || !mfgOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_MFG_NASH_CONVERGED_DAMPED on HostAgent, got %+v", mfgOK)
	}
	mfgListOut := runCLI("meanfield-list", "--org-id", org.OrgID)
	if !strings.Contains(mfgListOut, mfgOK.ProofID) || !strings.Contains(mfgListOut, mfgHerd.ProofID) {
		t.Fatalf("expected meanfield-list to include proofs:\n%s", mfgListOut)
	}

	// =========================================================================
	// PILLAR 2: Stochastic Network Calculus MGF Certifier (/networking + HostAgent)
	// =========================================================================
	sncOverOut := runCLI("snc-overflow-drill", "--org-id", org.OrgID, "--name", "super-service-overflow-v33")
	var sncOver domain.SNCBoundsProofRecord
	if err := json.Unmarshal([]byte(sncOverOut), &sncOver); err != nil {
		t.Fatalf("unmarshal snc-overflow-drill: %v\n%s", err, sncOverOut)
	}
	if sncOver.Verdict != "VIOLATED_SUPER_SERVICE_BURST_OVERFLOW" || sncOver.GateHealthy || !sncOver.HostAgentVerified {
		t.Fatalf("expected VIOLATED_SUPER_SERVICE_BURST_OVERFLOW verified on HostAgent, got %+v", sncOver)
	}

	sncTightOut := runCLI("snc-tight-drill", "--org-id", org.OrgID, "--name", "tight-theta-cone-v33")
	var sncTight domain.SNCBoundsProofRecord
	if err := json.Unmarshal([]byte(sncTightOut), &sncTight); err != nil {
		t.Fatalf("unmarshal snc-tight-drill: %v\n%s", err, sncTightOut)
	}
	if sncTight.Verdict != "WARN_TIGHT_THETA_STABILITY_CONE" || !sncTight.GateHealthy || !sncTight.HostAgentVerified {
		t.Fatalf("expected WARN_TIGHT_THETA_STABILITY_CONE verified on HostAgent, got %+v", sncTight)
	}

	sncOKOut := runCLI("snc-certify", "--org-id", org.OrgID, "--name", "prod-subgaussian-sla-v33", "--delay-ms", "5.0")
	var sncOK domain.SNCBoundsProofRecord
	if err := json.Unmarshal([]byte(sncOKOut), &sncOK); err != nil {
		t.Fatalf("unmarshal snc-certify: %v\n%s", err, sncOKOut)
	}
	if sncOK.Verdict != "CERTIFIED_SNC_MGF_DELAY_ENVELOPE" || !sncOK.GateHealthy || !sncOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_SNC_MGF_DELAY_ENVELOPE on HostAgent, got %+v", sncOK)
	}
	sncListOut := runCLI("snc-list", "--org-id", org.OrgID)
	if !strings.Contains(sncListOut, sncOK.ProofID) || !strings.Contains(sncListOut, sncOver.ProofID) {
		t.Fatalf("expected snc-list to include proofs:\n%s", sncListOut)
	}

	// =========================================================================
	// PILLAR 3: Factor-Graph Loopy BP & Bethe Fault Localizer (/observability)
	// =========================================================================
	bpCascOut := runCLI("beliefprop-cascade-drill", "--org-id", org.OrgID, "--name", "multi-fault-cascade-v33")
	var bpCasc domain.BeliefPropScanRecord
	if err := json.Unmarshal([]byte(bpCascOut), &bpCasc); err != nil {
		t.Fatalf("unmarshal beliefprop-cascade-drill: %v\n%s", err, bpCascOut)
	}
	if bpCasc.Verdict != "CRITICAL_MULTI_FAULT_CASCADE_POSTERIOR" || bpCasc.GateHealthy || bpCasc.HighProbFaultCount < 3 {
		t.Fatalf("expected CRITICAL_MULTI_FAULT_CASCADE_POSTERIOR, got %+v", bpCasc)
	}

	bpCycOut := runCLI("beliefprop-cycle-drill", "--org-id", org.OrgID, "--name", "frustrated-3cycle-v33")
	var bpCyc domain.BeliefPropScanRecord
	if err := json.Unmarshal([]byte(bpCycOut), &bpCyc); err != nil {
		t.Fatalf("unmarshal beliefprop-cycle-drill: %v\n%s", err, bpCycOut)
	}
	if bpCyc.Verdict != "WARN_LOOPY_CYCLE_FRUSTRATION_DAMPED" || !bpCyc.GateHealthy {
		t.Fatalf("expected WARN_LOOPY_CYCLE_FRUSTRATION_DAMPED, got %+v", bpCyc)
	}

	// Run single-root-cause last so it renders as lead accordion scan on /observability
	bpOKOut := runCLI("beliefprop-localize", "--org-id", org.OrgID, "--name", "prod-token-cache-bethe-v33")
	var bpOK domain.BeliefPropScanRecord
	if err := json.Unmarshal([]byte(bpOKOut), &bpOK); err != nil {
		t.Fatalf("unmarshal beliefprop-localize: %v\n%s", err, bpOKOut)
	}
	if bpOK.Verdict != "CERTIFIED_BETHE_CONVERGED_FAULT_ISOLATED" || !bpOK.GateHealthy || bpOK.TopSuspectService != "token-cache" {
		t.Fatalf("expected CERTIFIED_BETHE_CONVERGED_FAULT_ISOLATED, got %+v", bpOK)
	}
	bpListOut := runCLI("beliefprop-list", "--org-id", org.OrgID)
	if !strings.Contains(bpListOut, bpOK.ScanID) || !strings.Contains(bpListOut, bpCasc.ScanID) {
		t.Fatalf("expected beliefprop-list to include scans:\n%s", bpListOut)
	}

	// =========================================================================
	// PILLAR 4: Rockafellar-Uryasev Coherent CVaR Planner (/billing)
	// =========================================================================
	cvBrkOut := runCLI("cvar-breach-drill", "--org-id", org.OrgID, "--name", "quota-capped-breach-v33")
	var cvBrk domain.CVaRCapacityPlanRecord
	if err := json.Unmarshal([]byte(cvBrkOut), &cvBrk); err != nil {
		t.Fatalf("unmarshal cvar-breach-drill: %v\n%s", err, cvBrkOut)
	}
	if cvBrk.Verdict != "BLOCKED_UNHEDGED_EXPECTED_SHORTFALL_BREACH" || cvBrk.GateStable {
		t.Fatalf("expected BLOCKED_UNHEDGED_EXPECTED_SHORTFALL_BREACH, got %+v", cvBrk)
	}

	cvNearOut := runCLI("cvar-nearcap-drill", "--org-id", org.OrgID, "--name", "flash-crowd-nearcap-v33")
	var cvNear domain.CVaRCapacityPlanRecord
	if err := json.Unmarshal([]byte(cvNearOut), &cvNear); err != nil {
		t.Fatalf("unmarshal cvar-nearcap-drill: %v\n%s", err, cvNearOut)
	}
	if cvNear.Verdict != "WARN_TAIL_SPILLOVER_NEAR_BUDGET_CAP" || !cvNear.GateStable {
		t.Fatalf("expected WARN_TAIL_SPILLOVER_NEAR_BUDGET_CAP, got %+v", cvNear)
	}

	cvOKOut := runCLI("cvar-optimize", "--org-id", org.OrgID, "--name", "prod-hedged-cvar95-v33")
	var cvOK domain.CVaRCapacityPlanRecord
	if err := json.Unmarshal([]byte(cvOKOut), &cvOK); err != nil {
		t.Fatalf("unmarshal cvar-optimize: %v\n%s", err, cvOKOut)
	}
	if cvOK.Verdict != "CERTIFIED_COHERENT_CVAR_HEDGED_BUDGET" || !cvOK.GateStable || !cvOK.CoherentSubadditivityProved {
		t.Fatalf("expected CERTIFIED_COHERENT_CVAR_HEDGED_BUDGET, got %+v", cvOK)
	}
	cvListOut := runCLI("cvar-list", "--org-id", org.OrgID)
	if !strings.Contains(cvListOut, cvOK.PlanID) || !strings.Contains(cvListOut, cvBrk.PlanID) {
		t.Fatalf("expected cvar-list to include plans:\n%s", cvListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V33 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave29#MeanFieldSNCBetheCVaR!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave29-dr-restored"), snapBytes, "Wave29#MeanFieldSNCBetheCVaR!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableMeanFieldProofs,
		domain.TableSNCBoundsProofs,
		domain.TableBeliefPropScans,
		domain.TableCVaRCapacityPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 29 Migration v33 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave29-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: Mean-Field Game + single-tab-stop toolbar (focusgroup="toolbar wrap", role="group", role="separator", action button without aria-pressed)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("meanfield-mfg-section")
	mfgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('meanfield-mfg-section');
		const bar = sec?.querySelector('[role="toolbar"]');
		const hasFocusgroup = bar?.getAttribute('focusgroup') === 'toolbar wrap';
		const groupsOK = bar?.querySelectorAll('[role="group"]').length === 2 && bar?.querySelector('[role="separator"][aria-orientation="vertical"]') !== null;
		const resetBtn = bar?.querySelector('button[data-reset-form]');
		const actionNoPressed = resetBtn !== null && !resetBtn.hasAttribute('aria-pressed');
		const congBtn = bar?.querySelector('button[data-preset-value="high_congestion_slow_fixed_point_margin"]');
		congBtn?.click();
		const selAfter = document.getElementById('mfg-preset')?.value === 'high_congestion_slow_fixed_point_margin' && congBtn?.getAttribute('aria-pressed') === 'true';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MFG_NASH_CONVERGED_DAMPED'),
			hasCongest: sec?.innerText.includes('WARN_CONGESTION_SLOW_FIXED_POINT'),
			hasDiverged: sec?.innerText.includes('DIVERGED_SYNCHRONIZED_HERD_INSTABILITY'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			hasFocusgroup,
			groupsOK,
			actionNoPressed,
			selAfter,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasCongest":true`,
		`"hasDiverged":true`,
		`"hasHostRPC":true`,
		`"hasFocusgroup":true`,
		`"groupsOK":true`,
		`"actionNoPressed":true`,
		`"selAfter":true`,
	} {
		if !strings.Contains(mfgUI, want) {
			t.Fatalf("missing %s in Mean-Field Game UI check on /deployments: %s", want, mfgUI)
		}
	}
	time.Sleep(220 * time.Millisecond)
	saveShot("after-wave29-deployments-meanfield-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments meanfield")

	// 2. /networking: SNC MGF Bounds + brand-consistent range slider (--control-value, aria-valuetext, output sync)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sncbounds-mgf-section")
	sncUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sncbounds-mgf-section');
		const slider = document.getElementById('snc-delay-slider');
		const hasLabel = Boolean(document.querySelector('label[for="snc-delay-slider"]'));
		if (slider) {
			slider.value = '8.5';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const out = document.querySelector('output[data-slider-for="snc-delay-slider"]')?.textContent?.trim() || '';
		const syncedOK = slider?.style.getPropertyValue('--control-value') === '8.5' &&
			slider?.getAttribute('aria-valuetext') === '8.5 ms' &&
			out === '8.5 ms';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SNC_MGF_DELAY_ENVELOPE'),
			hasTight: sec?.innerText.includes('WARN_TIGHT_THETA_STABILITY_CONE'),
			hasOverflow: sec?.innerText.includes('VIOLATED_SUPER_SERVICE_BURST_OVERFLOW'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			hasLabel,
			syncedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTight":true`,
		`"hasOverflow":true`,
		`"hasHostRPC":true`,
		`"hasLabel":true`,
		`"syncedOK":true`,
	} {
		if !strings.Contains(sncUI, want) {
			t.Fatalf("missing %s in SNC MGF UI check on /networking: %s", want, sncUI)
		}
	}
	time.Sleep(200 * time.Millisecond)
	saveShot("after-wave29-networking-sncbounds-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking sncbounds")

	// 3. /observability: Loopy BP Bethe Fault Localizer + <details> accordion with --toggle-all & zero headings inside <summary>
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("beliefprop-bethe-section")
	bpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('beliefprop-bethe-section');
		const acc = document.getElementById('bp-bethe-accordion');
		const noHeadingInSummary = acc ? [...acc.querySelectorAll('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6')].length === 0 : false;
		const toggleBtn = acc?.querySelector('button[command="--toggle-all"]');
		toggleBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BETHE_CONVERGED_FAULT_ISOLATED'),
			hasSuspect: sec?.innerText.includes('token-cache'),
			noHeadingInSummary,
		});
	})()`)
	time.Sleep(300 * time.Millisecond)
	bpExpanded := cdp.evalString(t, `(() => {
		const acc = document.getElementById('bp-bethe-accordion');
		const toggleBtn = acc?.querySelector('button[command="--toggle-all"]');
		const items = acc ? [...acc.querySelectorAll(':scope > details')] : [];
		return String(items.length === 5 && items.every(d => d.open) && toggleBtn?.getAttribute('aria-expanded') === 'true');
	})()`)
	if bpExpanded != "true" {
		t.Fatalf("expected all 5 Bethe posterior accordion items open with aria-expanded=true, got %s", bpExpanded)
	}
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasSuspect":true`,
		`"noHeadingInSummary":true`,
	} {
		if !strings.Contains(bpUI, want) {
			t.Fatalf("missing %s in Loopy BP UI check on /observability: %s", want, bpUI)
		}
	}
	saveShot("after-wave29-observability-beliefprop-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability beliefprop")

	// 4. /billing: Coherent CVaR Planner + Invoker --copy button with external role="status" live bubble
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("cvares-shortfall-section")
	cvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cvares-shortfall-section');
		const btn = sec?.querySelector('button.rf-w29-copy-btn[command="--copy"]');
		const tip = btn?.nextElementSibling;
		const liveOutsideButton = Boolean(btn && tip && tip.getAttribute('role') === 'status' && !btn.contains(tip));
		const minSizeOK = btn ? (btn.getBoundingClientRect().width >= 24 && btn.getBoundingClientRect().height >= 24) : false;
		btn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_COHERENT_CVAR_HEDGED_BUDGET'),
			hasNearCap: sec?.innerText.includes('WARN_TAIL_SPILLOVER_NEAR_BUDGET_CAP'),
			hasBreach: sec?.innerText.includes('BLOCKED_UNHEDGED_EXPECTED_SHORTFALL_BREACH'),
			liveOutsideButton,
			minSizeOK,
		});
	})()`)
	time.Sleep(220 * time.Millisecond)
	copyFeedback := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#cvares-shortfall-section button.rf-w29-copy-btn[command="--copy"]');
		const tip = btn?.nextElementSibling;
		const hasState = Boolean(btn && (btn.hasAttribute('data-copied') || btn.hasAttribute('data-failed')) && !btn.disabled);
		const tipInA11yTree = tip ? (getComputedStyle(tip).display !== 'none' && getComputedStyle(tip).visibility !== 'hidden') : false;
		return JSON.stringify({ hasState, tipInA11yTree });
	})()`)
	if !strings.Contains(copyFeedback, `"hasState":true`) || !strings.Contains(copyFeedback, `"tipInA11yTree":true`) {
		t.Fatalf("expected --copy feedback state without disabling button or hiding role=status from a11y tree: %s", copyFeedback)
	}
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasNearCap":true`,
		`"hasBreach":true`,
		`"liveOutsideButton":true`,
		`"minSizeOK":true`,
	} {
		if !strings.Contains(cvUI, want) {
			t.Fatalf("missing %s in Coherent CVaR UI check on /billing: %s", want, cvUI)
		}
	}
	saveShot("after-wave29-billing-cvares-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing cvares")

	// Mobile 390x844 captures + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("meanfield-mfg-section")
	saveShot("after-wave29-deployments-meanfield-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments meanfield")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sncbounds-mgf-section")
	saveShot("after-wave29-networking-sncbounds-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking sncbounds")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("beliefprop-bethe-section")
	saveShot("after-wave29-observability-beliefprop-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability beliefprop")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("cvares-shortfall-section")
	saveShot("after-wave29-billing-cvares-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing cvares")

	cdp.assertZeroBrowserErrors(t)
}
