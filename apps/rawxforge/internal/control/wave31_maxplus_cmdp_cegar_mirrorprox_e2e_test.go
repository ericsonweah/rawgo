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

func TestWave31MaxPlusCMDPCEGARAndMirrorProx(t *testing.T) {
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
		"wave31-admin@firstprinciplelab.test",
		"MaxPlus, CMDP, CEGAR & MirrorProx Architect",
		"FirstPrinciple#2026!",
		"First Principle Tropical & Saddle Assurance Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "maxplus-cmdp-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave31-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave31-cli")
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
	repoDir := filepath.Join(baseDir, "wave31-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave31-tropical-cmdp-api", "fpl/wave31-tropical-cmdp-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 31 MaxPlus, CMDP, CEGAR & MirrorProx", "Tropical TEGs, Altman CMDPs, Craig Interpolants & KL Saddle")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "tropical-cmdp-edge-service",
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
		Name:             "Tropical Production",
		Kind:             "production",
		Domain:           "wave31.tropical.local",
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
	// PILLAR 1: Max-Plus Tropical Semiring TEG Analyzer (/deployments + HostAgent)
	// =========================================================================
	mpBrkOut := runCLI("maxplus-breach-drill", "--org-id", org.OrgID, "--name", "unbuffered-lock-teg-v35")
	var mpBrk domain.MaxPlusProofRecord
	if err := json.Unmarshal([]byte(mpBrkOut), &mpBrk); err != nil {
		t.Fatalf("unmarshal maxplus-breach-drill: %v\n%s", err, mpBrkOut)
	}
	if mpBrk.Verdict != "VIOLATED_TROPICAL_CYCLE_SLA_BREACH" || mpBrk.GateSafe || !mpBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_TROPICAL_CYCLE_SLA_BREACH on HostAgent, got %+v", mpBrk)
	}

	mpGrzOut := runCLI("maxplus-graze-drill", "--org-id", org.OrgID, "--name", "tight-canary-circuit-v35")
	var mpGrz domain.MaxPlusProofRecord
	if err := json.Unmarshal([]byte(mpGrzOut), &mpGrz); err != nil {
		t.Fatalf("unmarshal maxplus-graze-drill: %v\n%s", err, mpGrzOut)
	}
	if mpGrz.Verdict != "WARN_CRITICAL_CIRCUIT_ZERO_SLACK_GRAZE" || !mpGrz.GateSafe || !mpGrz.HostAgentVerified {
		t.Fatalf("expected WARN_CRITICAL_CIRCUIT_ZERO_SLACK_GRAZE on HostAgent, got %+v", mpGrz)
	}

	mpOKOut := runCLI("maxplus-analyze", "--org-id", org.OrgID, "--name", "prod-pipelined-teg-v35")
	var mpOK domain.MaxPlusProofRecord
	if err := json.Unmarshal([]byte(mpOKOut), &mpOK); err != nil {
		t.Fatalf("unmarshal maxplus-analyze: %v\n%s", err, mpOKOut)
	}
	if mpOK.Verdict != "CERTIFIED_TROPICAL_CYCLE_MEAN_BOUNDED" || !mpOK.GateSafe || !mpOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_TROPICAL_CYCLE_MEAN_BOUNDED on HostAgent, got %+v", mpOK)
	}
	mpListOut := runCLI("maxplus-list", "--org-id", org.OrgID)
	if !strings.Contains(mpListOut, mpOK.ProofID) || !strings.Contains(mpListOut, mpBrk.ProofID) {
		t.Fatalf("expected maxplus-list to include proofs:\n%s", mpListOut)
	}

	// =========================================================================
	// PILLAR 2: Altman Occupation-Measure CMDP Controller (/servers + HostAgent)
	// =========================================================================
	cmInfOut := runCLI("cmdp-infeasible-drill", "--org-id", org.OrgID, "--name", "slater-conflict-cmdp-v35")
	var cmInf domain.CMDPPlanRecord
	if err := json.Unmarshal([]byte(cmInfOut), &cmInf); err != nil {
		t.Fatalf("unmarshal cmdp-infeasible-drill: %v\n%s", err, cmInfOut)
	}
	if cmInf.Verdict != "INFEASIBLE_CMDP_SLATER_BUDGET_CONFLICT" || cmInf.GateSafe || !cmInf.HostAgentVerified {
		t.Fatalf("expected INFEASIBLE_CMDP_SLATER_BUDGET_CONFLICT on HostAgent, got %+v", cmInf)
	}

	cmMixOut := runCLI("cmdp-mixing-drill", "--org-id", org.OrgID, "--name", "shadow-price-mix-cmdp-v35")
	var cmMix domain.CMDPPlanRecord
	if err := json.Unmarshal([]byte(cmMixOut), &cmMix); err != nil {
		t.Fatalf("unmarshal cmdp-mixing-drill: %v\n%s", err, cmMixOut)
	}
	if cmMix.Verdict != "WARN_TIGHT_SLATER_SHADOW_PRICE_MIXING" || !cmMix.GateSafe || !cmMix.HostAgentVerified {
		t.Fatalf("expected WARN_TIGHT_SLATER_SHADOW_PRICE_MIXING on HostAgent, got %+v", cmMix)
	}

	cmOKOut := runCLI("cmdp-solve", "--org-id", org.OrgID, "--name", "prod-slater-interior-cmdp-v35")
	var cmOK domain.CMDPPlanRecord
	if err := json.Unmarshal([]byte(cmOKOut), &cmOK); err != nil {
		t.Fatalf("unmarshal cmdp-solve: %v\n%s", err, cmOKOut)
	}
	if cmOK.Verdict != "CERTIFIED_CMDP_OCCUPATION_SADDLE_SAFE" || !cmOK.GateSafe || !cmOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_CMDP_OCCUPATION_SADDLE_SAFE on HostAgent, got %+v", cmOK)
	}
	cmListOut := runCLI("cmdp-list", "--org-id", org.OrgID)
	if !strings.Contains(cmListOut, cmOK.PlanID) || !strings.Contains(cmListOut, cmInf.PlanID) {
		t.Fatalf("expected cmdp-list to include plans:\n%s", cmListOut)
	}

	// =========================================================================
	// PILLAR 3: CEGAR & Craig Interpolation Verifier (/organizations)
	// =========================================================================
	cgAtkOut := runCLI("cegar-attack-drill", "--org-id", org.OrgID, "--name", "stale-epoch-escalate-v35")
	var cgAtk domain.CEGARProofRecord
	if err := json.Unmarshal([]byte(cgAtkOut), &cgAtk); err != nil {
		t.Fatalf("unmarshal cegar-attack-drill: %v\n%s", err, cgAtkOut)
	}
	if cgAtk.Verdict != "VIOLATED_CONCRETE_COUNTEREXAMPLE_TRACE" || cgAtk.GateSafe {
		t.Fatalf("expected VIOLATED_CONCRETE_COUNTEREXAMPLE_TRACE, got %+v", cgAtk)
	}

	cgDepOut := runCLI("cegar-deep-drill", "--org-id", org.OrgID, "--name", "deep-4pred-refinement-v35")
	var cgDep domain.CEGARProofRecord
	if err := json.Unmarshal([]byte(cgDepOut), &cgDep); err != nil {
		t.Fatalf("unmarshal cegar-deep-drill: %v\n%s", err, cgDepOut)
	}
	if cgDep.Verdict != "WARN_HIGH_PREDICATE_REFINEMENT_DEPTH" || !cgDep.GateSafe {
		t.Fatalf("expected WARN_HIGH_PREDICATE_REFINEMENT_DEPTH, got %+v", cgDep)
	}

	cgOKOut := runCLI("cegar-verify", "--org-id", org.OrgID, "--name", "prod-fenced-rbac-cegar-v35")
	var cgOK domain.CEGARProofRecord
	if err := json.Unmarshal([]byte(cgOKOut), &cgOK); err != nil {
		t.Fatalf("unmarshal cegar-verify: %v\n%s", err, cgOKOut)
	}
	if cgOK.Verdict != "CERTIFIED_CEGAR_INTERPOLANT_INDUCTIVE" || !cgOK.GateSafe || !cgOK.InductiveSafetyProved {
		t.Fatalf("expected CERTIFIED_CEGAR_INTERPOLANT_INDUCTIVE, got %+v", cgOK)
	}
	cgListOut := runCLI("cegar-list", "--org-id", org.OrgID)
	if !strings.Contains(cgListOut, cgOK.ProofID) || !strings.Contains(cgListOut, cgAtk.ProofID) {
		t.Fatalf("expected cegar-list to include proofs:\n%s", cgListOut)
	}

	// =========================================================================
	// PILLAR 4: Nemirovski Mirror-Prox KL-Simplex Optimizer (/networking)
	// =========================================================================
	mxBrkOut := runCLI("mirrorprox-breach-drill", "--org-id", org.OrgID, "--name", "jammed-cutset-mesh-v35")
	var mxBrk domain.MirrorProxPlanRecord
	if err := json.Unmarshal([]byte(mxBrkOut), &mxBrk); err != nil {
		t.Fatalf("unmarshal mirrorprox-breach-drill: %v\n%s", err, mxBrkOut)
	}
	if mxBrk.Verdict != "VIOLATED_MINIMAX_CONGESTION_SLA_BREACH" || mxBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_MINIMAX_CONGESTION_SLA_BREACH, got %+v", mxBrk)
	}

	mxGrzOut := runCLI("mirrorprox-graze-drill", "--org-id", org.OrgID, "--name", "skew-bottleneck-mesh-v35")
	var mxGrz domain.MirrorProxPlanRecord
	if err := json.Unmarshal([]byte(mxGrzOut), &mxGrz); err != nil {
		t.Fatalf("unmarshal mirrorprox-graze-drill: %v\n%s", err, mxGrzOut)
	}
	if mxGrz.Verdict != "WARN_ASYMMETRIC_BOTTLENECK_SADDLE_GRAZE" || !mxGrz.GateHealthy {
		t.Fatalf("expected WARN_ASYMMETRIC_BOTTLENECK_SADDLE_GRAZE, got %+v", mxGrz)
	}

	mxOKOut := runCLI("mirrorprox-optimize", "--org-id", org.OrgID, "--name", "prod-kl-multipath-mesh-v35")
	var mxOK domain.MirrorProxPlanRecord
	if err := json.Unmarshal([]byte(mxOKOut), &mxOK); err != nil {
		t.Fatalf("unmarshal mirrorprox-optimize: %v\n%s", err, mxOKOut)
	}
	if mxOK.Verdict != "CERTIFIED_MIRRORPROX_SADDLE_CONVERGED" || !mxOK.GateHealthy || !mxOK.NemirovskiBoundSatisfied {
		t.Fatalf("expected CERTIFIED_MIRRORPROX_SADDLE_CONVERGED, got %+v", mxOK)
	}
	mxListOut := runCLI("mirrorprox-list", "--org-id", org.OrgID)
	if !strings.Contains(mxListOut, mxOK.PlanID) || !strings.Contains(mxListOut, mxBrk.PlanID) {
		t.Fatalf("expected mirrorprox-list to include plans:\n%s", mxListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V35 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave31#MaxPlusCMDPCEGARMPX!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave31-dr-restored"), snapBytes, "Wave31#MaxPlusCMDPCEGARMPX!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableMaxPlusProofs,
		domain.TableCMDPPlans,
		domain.TableCEGARProofs,
		domain.TableMirrorProxPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 31 Migration v35 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave31-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: MaxPlus TEG + tabs (focusgroup="tablist nomemory", no aria-controls, hidden="until-found")
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("maxplus-teg-section")
	mpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('maxplus-teg-section');
		const tablist = sec?.querySelector('[focusgroup~="tablist"][focusgroup~="nomemory"]');
		const tab0 = document.getElementById('mp-tab-circuits-0');
		const tab1 = document.getElementById('mp-tab-slacks-0');
		const panels = tablist?.parentElement ? [...tablist.parentElement.querySelectorAll(':scope > [role="tabpanel"]')] : [];
		const noAriaControls = !tab0?.hasAttribute('aria-controls') && !tab1?.hasAttribute('aria-controls');
		const initialUntilFound = panels[1]?.getAttribute('hidden') === 'until-found';
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true' && !panels[1]?.hidden && panels[0]?.getAttribute('hidden') === 'until-found';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TROPICAL_CYCLE_MEAN_BOUNDED'),
			hasGraze: sec?.innerText.includes('WARN_CRITICAL_CIRCUIT_ZERO_SLACK_GRAZE'),
			hasBreach: sec?.innerText.includes('VIOLATED_TROPICAL_CYCLE_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			noAriaControls,
			initialUntilFound,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasGraze":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"noAriaControls":true`,
		`"initialUntilFound":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(mpUI, want) {
			t.Fatalf("missing %s in MaxPlus UI check on /deployments: %s", want, mpUI)
		}
	}
	saveShot("after-wave31-deployments-maxplus-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments maxplus")

	// 2. /servers: Altman CMDP + progress (<progress class="rf-w31-progress"> paired with <label>, empty text, no tabindex)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("cmdp-controller-section")
	cmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cmdp-controller-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const allLabeledAndClean = bars.length === 6 && bars.every((p) => p.labels?.length === 1 && p.textContent === '' && !p.hasAttribute('tabindex'));
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CMDP_OCCUPATION_SADDLE_SAFE'),
			hasMixing: sec?.innerText.includes('WARN_TIGHT_SLATER_SHADOW_PRICE_MIXING'),
			hasInfeasible: sec?.innerText.includes('INFEASIBLE_CMDP_SLATER_BUDGET_CONFLICT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			allLabeledAndClean,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasMixing":true`,
		`"hasInfeasible":true`,
		`"hasHostRPC":true`,
		`"allLabeledAndClean":true`,
	} {
		if !strings.Contains(cmUI, want) {
			t.Fatalf("missing %s in CMDP UI check on /servers: %s", want, cmUI)
		}
	}
	saveShot("after-wave31-servers-cmdp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers cmdp")

	// 3. /organizations: CEGAR & Craig Interpolation + interest-triggered-tooltips (popover="hint", popovertargetaction="show")
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cegar-interpolant-section")
	cgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cegar-interpolant-section');
		const tipBtn = sec?.querySelector('button[interestfor="cegar-tip"][popovertarget="cegar-tip"]');
		const tipPop = document.getElementById('cegar-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const chips = sec ? [...sec.querySelectorAll('.rf-w31-interp-chips button[interestfor]')] : [];
		tipBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CEGAR_INTERPOLANT_INDUCTIVE'),
			hasDeep: sec?.innerText.includes('WARN_HIGH_PREDICATE_REFINEMENT_DEPTH'),
			hasAttack: sec?.innerText.includes('VIOLATED_CONCRETE_COUNTEREXAMPLE_TRACE'),
			actionShow,
			roleTooltip,
			chipsOK: chips.length >= 4,
		});
	})()`)
	time.Sleep(80 * time.Millisecond)
	expandedOK := cdp.evalString(t, `(() => {
		const tipBtn = document.querySelector('#cegar-interpolant-section button[interestfor="cegar-tip"]');
		const tipPop = document.getElementById('cegar-tip');
		const ok = tipBtn?.getAttribute('aria-expanded') === 'true';
		try { tipPop?.hidePopover?.(); } catch {}
		return String(ok);
	})()`)
	if expandedOK != "true" {
		t.Fatalf("expected cegar-tip toggletip aria-expanded=true on open")
	}
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasDeep":true`,
		`"hasAttack":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"chipsOK":true`,
	} {
		if !strings.Contains(cgUI, want) {
			t.Fatalf("missing %s in CEGAR UI check on /organizations: %s", want, cgUI)
		}
	}
	time.Sleep(80 * time.Millisecond)
	saveShot("after-wave31-organizations-cegar-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations cegar")

	// 4. /networking: Mirror-Prox KL Saddle + responsive-table (role=region + tabindex=0 + caption + sticky headers)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("mirrorprox-saddle-section")
	mxUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('mirrorprox-saddle-section');
		const wrap = sec?.querySelector('.rf-w25-table-wrap[role="region"][tabindex="0"]');
		const tbl = wrap?.querySelector('table.rf-w31-table-mpx');
		const thead = tbl?.querySelector('thead');
		const rowTh = tbl?.querySelector('tbody th[scope="row"]');
		const stickyOK = thead && rowTh && getComputedStyle(thead).position === 'sticky' && getComputedStyle(rowTh).position === 'sticky';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MIRRORPROX_SADDLE_CONVERGED'),
			hasRegionWrap: Boolean(wrap && wrap.getAttribute('aria-labelledby') === 'mpx-cap-lead'),
			stickyOK: Boolean(stickyOK),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasRegionWrap":true`,
		`"stickyOK":true`,
		`"rowsCount":5`,
	} {
		if !strings.Contains(mxUI, want) {
			t.Fatalf("missing %s in Mirror-Prox UI check on /networking: %s", want, mxUI)
		}
	}
	saveShot("after-wave31-networking-mirrorprox-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking mirrorprox")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("maxplus-teg-section")
	saveShot("after-wave31-deployments-maxplus-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments maxplus")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("cmdp-controller-section")
	saveShot("after-wave31-servers-cmdp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers cmdp")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cegar-interpolant-section")
	saveShot("after-wave31-organizations-cegar-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations cegar")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("mirrorprox-saddle-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#mirrorprox-saddle-section table.rf-w31-table-mpx');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Mirror-Prox responsive table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave31-networking-mirrorprox-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking mirrorprox")

	cdp.assertZeroBrowserErrors(t)
}
