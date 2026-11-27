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

func TestWave30ZonotopePOMDPWassersteinDROAndSubmodular(t *testing.T) {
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
		"wave30-admin@firstprinciplelab.test",
		"Zonotope, POMDP, WassersteinDRO & Submodular Architect",
		"FirstPrinciple#2026!",
		"First Principle Set-Valued & Epistemic Control Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "zono-pomdp-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave30-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave30-cli")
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
	repoDir := filepath.Join(baseDir, "wave30-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave30-zono-pomdp-api", "fpl/wave30-zono-pomdp-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 30 Zonotope, POMDP, DRO & Submodular", "Girard Zonotopes, PBVI POMDP, Kantorovich DRO & Lazy-Greedy")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "zono-pomdp-edge-service",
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
		Name:             "Zonotope Production",
		Kind:             "production",
		Domain:           "wave30.zonotope.local",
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
	// PILLAR 1: Zonotope Minkowski Reachability Verifier (/servers + HostAgent)
	// =========================================================================
	znBrkOut := runCLI("zonotope-breach-drill", "--org-id", org.OrgID, "--name", "unclamped-thermal-breach-v34")
	var znBrk domain.ZonotopeProofRecord
	if err := json.Unmarshal([]byte(znBrkOut), &znBrk); err != nil {
		t.Fatalf("unmarshal zonotope-breach-drill: %v\n%s", err, znBrkOut)
	}
	if znBrk.Verdict != "VIOLATED_ZONOTOPE_HYPERPLANE_BREACH" || znBrk.GateSafe || !znBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_ZONOTOPE_HYPERPLANE_BREACH verified on HostAgent, got %+v", znBrk)
	}

	znGrzOut := runCLI("zonotope-graze-drill", "--org-id", org.OrgID, "--name", "girard-order2-graze-v34")
	var znGrz domain.ZonotopeProofRecord
	if err := json.Unmarshal([]byte(znGrzOut), &znGrz); err != nil {
		t.Fatalf("unmarshal zonotope-graze-drill: %v\n%s", err, znGrzOut)
	}
	if znGrz.Verdict != "WARN_GIRARD_ORDER_REDUCTION_GRAZE" || !znGrz.GateSafe || !znGrz.HostAgentVerified {
		t.Fatalf("expected WARN_GIRARD_ORDER_REDUCTION_GRAZE verified on HostAgent, got %+v", znGrz)
	}

	znOKOut := runCLI("zonotope-verify", "--org-id", org.OrgID, "--name", "prod-damped-zonotope-v34")
	var znOK domain.ZonotopeProofRecord
	if err := json.Unmarshal([]byte(znOKOut), &znOK); err != nil {
		t.Fatalf("unmarshal zonotope-verify: %v\n%s", err, znOKOut)
	}
	if znOK.Verdict != "CERTIFIED_ZONOTOPE_TUBE_DISJOINT_SAFE" || !znOK.GateSafe || !znOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_ZONOTOPE_TUBE_DISJOINT_SAFE on HostAgent, got %+v", znOK)
	}
	znListOut := runCLI("zonotope-list", "--org-id", org.OrgID)
	if !strings.Contains(znListOut, znOK.ProofID) || !strings.Contains(znListOut, znBrk.ProofID) {
		t.Fatalf("expected zonotope-list to include proofs:\n%s", znListOut)
	}

	// =========================================================================
	// PILLAR 2: POMDP Point-Based Belief-Simplex Canary Planner (/deployments + HostAgent)
	// =========================================================================
	pmRbkOut := runCLI("pomdp-rollback-drill", "--org-id", org.OrgID, "--name", "error5xx-rollback-canary-v34")
	var pmRbk domain.POMDPCanaryPlanRecord
	if err := json.Unmarshal([]byte(pmRbkOut), &pmRbk); err != nil {
		t.Fatalf("unmarshal pomdp-rollback-drill: %v\n%s", err, pmRbkOut)
	}
	if pmRbk.Verdict != "BLOCKED_POSTERIOR_RISK_ROLLBACK_REQUIRED" || pmRbk.GateAllowed || !pmRbk.HostAgentVerified {
		t.Fatalf("expected BLOCKED_POSTERIOR_RISK_ROLLBACK_REQUIRED on HostAgent, got %+v", pmRbk)
	}

	pmPrbOut := runCLI("pomdp-probe-drill", "--org-id", org.OrgID, "--name", "epistemic-jitter-hold-v34")
	var pmPrb domain.POMDPCanaryPlanRecord
	if err := json.Unmarshal([]byte(pmPrbOut), &pmPrb); err != nil {
		t.Fatalf("unmarshal pomdp-probe-drill: %v\n%s", err, pmPrbOut)
	}
	if pmPrb.Verdict != "WARN_EPISTEMIC_UNCERTAINTY_HOLD_PROBE" || !pmPrb.GateAllowed || !pmPrb.HostAgentVerified {
		t.Fatalf("expected WARN_EPISTEMIC_UNCERTAINTY_HOLD_PROBE on HostAgent, got %+v", pmPrb)
	}

	pmOKOut := runCLI("pomdp-plan", "--org-id", org.OrgID, "--name", "prod-green-promote-v34")
	var pmOK domain.POMDPCanaryPlanRecord
	if err := json.Unmarshal([]byte(pmOKOut), &pmOK); err != nil {
		t.Fatalf("unmarshal pomdp-plan: %v\n%s", err, pmOKOut)
	}
	if pmOK.Verdict != "CERTIFIED_POMDP_BELIEF_PROMOTE_SAFE" || !pmOK.GateAllowed || !pmOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_POMDP_BELIEF_PROMOTE_SAFE on HostAgent, got %+v", pmOK)
	}
	pmListOut := runCLI("pomdp-list", "--org-id", org.OrgID)
	if !strings.Contains(pmListOut, pmOK.PlanID) || !strings.Contains(pmListOut, pmRbk.PlanID) {
		t.Fatalf("expected pomdp-list to include plans:\n%s", pmListOut)
	}

	// =========================================================================
	// PILLAR 3: Wasserstein DRO Ambiguity-Ball Gate (/billing)
	// =========================================================================
	droBrkOut := runCLI("dro-breach-drill", "--org-id", org.OrgID, "--name", "adversarial-w1-breach-v34")
	var droBrk domain.WassersteinDROPlanRecord
	if err := json.Unmarshal([]byte(droBrkOut), &droBrk); err != nil {
		t.Fatalf("unmarshal dro-breach-drill: %v\n%s", err, droBrkOut)
	}
	if droBrk.Verdict != "BLOCKED_DRO_WORST_CASE_BUDGET_BREACH" || droBrk.GateStable {
		t.Fatalf("expected BLOCKED_DRO_WORST_CASE_BUDGET_BREACH, got %+v", droBrk)
	}

	droRadOut := runCLI("dro-radius-drill", "--org-id", org.OrgID, "--name", "wide-radius-premium-v34")
	var droRad domain.WassersteinDROPlanRecord
	if err := json.Unmarshal([]byte(droRadOut), &droRad); err != nil {
		t.Fatalf("unmarshal dro-radius-drill: %v\n%s", err, droRadOut)
	}
	if droRad.Verdict != "WARN_LARGE_WASSERSTEIN_RADIUS_PREMIUM" || !droRad.GateStable {
		t.Fatalf("expected WARN_LARGE_WASSERSTEIN_RADIUS_PREMIUM, got %+v", droRad)
	}

	droOKOut := runCLI("dro-optimize", "--org-id", org.OrgID, "--name", "prod-kantorovich-hedged-v34")
	var droOK domain.WassersteinDROPlanRecord
	if err := json.Unmarshal([]byte(droOKOut), &droOK); err != nil {
		t.Fatalf("unmarshal dro-optimize: %v\n%s", err, droOKOut)
	}
	if droOK.Verdict != "CERTIFIED_WASSERSTEIN_DRO_AMBIGUITY_SAFE" || !droOK.GateStable || !droOK.StrongDualityVerified {
		t.Fatalf("expected CERTIFIED_WASSERSTEIN_DRO_AMBIGUITY_SAFE, got %+v", droOK)
	}
	droListOut := runCLI("dro-list", "--org-id", org.OrgID)
	if !strings.Contains(droListOut, droOK.PlanID) || !strings.Contains(droListOut, droBrk.PlanID) {
		t.Fatalf("expected dro-list to include plans:\n%s", droListOut)
	}

	// =========================================================================
	// PILLAR 4: Monotone Submodular Sensor Placement (/observability)
	// =========================================================================
	smBldOut := runCLI("submodular-blind-drill", "--org-id", org.OrgID, "--name", "starved-k1-blind-v34")
	var smBld domain.SubmodularPlacementRecord
	if err := json.Unmarshal([]byte(smBldOut), &smBld); err != nil {
		t.Fatalf("unmarshal submodular-blind-drill: %v\n%s", err, smBldOut)
	}
	if smBld.Verdict != "INSUFFICIENT_OBSERVABILITY_BLIND_SPOTS" || smBld.GateHealthy {
		t.Fatalf("expected INSUFFICIENT_OBSERVABILITY_BLIND_SPOTS, got %+v", smBld)
	}

	smTgtOut := runCLI("submodular-tight-drill", "--org-id", org.OrgID, "--name", "tight-k2-diminishing-v34")
	var smTgt domain.SubmodularPlacementRecord
	if err := json.Unmarshal([]byte(smTgtOut), &smTgt); err != nil {
		t.Fatalf("unmarshal submodular-tight-drill: %v\n%s", err, smTgtOut)
	}
	if smTgt.Verdict != "WARN_BUDGET_TIGHT_DIMINISHING_RETURNS" || !smTgt.GateHealthy {
		t.Fatalf("expected WARN_BUDGET_TIGHT_DIMINISHING_RETURNS, got %+v", smTgt)
	}

	smOKOut := runCLI("submodular-place", "--org-id", org.OrgID, "--name", "prod-k4-lazy-greedy-v34")
	var smOK domain.SubmodularPlacementRecord
	if err := json.Unmarshal([]byte(smOKOut), &smOK); err != nil {
		t.Fatalf("unmarshal submodular-place: %v\n%s", err, smOKOut)
	}
	if smOK.Verdict != "CERTIFIED_SUBMODULAR_LAZY_GREEDY_COVERED" || !smOK.GateHealthy || !smOK.NemhauserBoundSatisfied {
		t.Fatalf("expected CERTIFIED_SUBMODULAR_LAZY_GREEDY_COVERED, got %+v", smOK)
	}
	smListOut := runCLI("submodular-list", "--org-id", org.OrgID)
	if !strings.Contains(smListOut, smOK.PlacementID) || !strings.Contains(smListOut, smBld.PlacementID) {
		t.Fatalf("expected submodular-list to include placements:\n%s", smListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V34 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave30#ZonoPOMDPDROSubmod!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave30-dr-restored"), snapBytes, "Wave30#ZonoPOMDPDROSubmod!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableZonotopeProofs,
		domain.TablePOMDPCanaryPlans,
		domain.TableWassersteinDROPlans,
		domain.TableSubmodularPlacements,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 30 Migration v34 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave30-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Zonotope Reachability + visual-effects (conic-gradient paired with <dl>, repeating-linear-gradient stripes)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("zonotope-tube-section")
	znUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('zonotope-tube-section');
		const pies = sec ? [...sec.querySelectorAll('.rf-conic-pie[aria-hidden="true"]')] : [];
		const dls = sec ? [...sec.querySelectorAll('dl.rf-w30-zono-dl')] : [];
		const breachedCard = sec?.querySelector('.rf-w30-zono-card.is-breached');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ZONOTOPE_TUBE_DISJOINT_SAFE'),
			hasGraze: sec?.innerText.includes('WARN_GIRARD_ORDER_REDUCTION_GRAZE'),
			hasBreach: sec?.innerText.includes('VIOLATED_ZONOTOPE_HYPERPLANE_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			pairedDLOK: pies.length === 3 && dls.length === 3 && breachedCard !== null,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasGraze":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"pairedDLOK":true`,
	} {
		if !strings.Contains(znUI, want) {
			t.Fatalf("missing %s in Zonotope UI check on /servers: %s", want, znUI)
		}
	}
	saveShot("after-wave30-servers-zonotope-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers zonotope")

	// 2. /deployments: POMDP Canary Planner + light-dismiss-a-dialog (<dialog closedby="any"> + showModal + close button)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pomdp-canary-section")
	pmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('pomdp-canary-section');
		const btn = sec?.querySelector('button[command="show-modal"][commandfor="pomdp-dlg-0"]');
		const dlg = document.getElementById('pomdp-dlg-0');
		const hasClosedByAny = dlg?.getAttribute('closedby') === 'any' && Boolean(dlg?.getAttribute('aria-labelledby'));
		btn?.click();
		const openedModal = Boolean(dlg?.open);
		dlg?.close();
		return JSON.stringify({
			hasPromote: sec?.innerText.includes('CERTIFIED_POMDP_BELIEF_PROMOTE_SAFE'),
			hasHold: sec?.innerText.includes('WARN_EPISTEMIC_UNCERTAINTY_HOLD_PROBE'),
			hasRollback: sec?.innerText.includes('BLOCKED_POSTERIOR_RISK_ROLLBACK_REQUIRED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			hasClosedByAny,
			openedModal,
		});
	})()`)
	for _, want := range []string{
		`"hasPromote":true`,
		`"hasHold":true`,
		`"hasRollback":true`,
		`"hasHostRPC":true`,
		`"hasClosedByAny":true`,
		`"openedModal":true`,
	} {
		if !strings.Contains(pmUI, want) {
			t.Fatalf("missing %s in POMDP UI check on /deployments: %s", want, pmUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	saveShot("after-wave30-deployments-pomdp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments pomdp")

	// 3. /observability: Submodular Sensor Placement + sortable-table (--sort invoker, aria-sort on th, moveBefore, role=status)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("submodular-sensor-section")
	smUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('submodular-sensor-section');
		const tbl = document.getElementById('submod-probes-tbl');
		const noAriaLiveOnTable = !tbl?.hasAttribute('aria-live');
		const hasCaption = Boolean(tbl?.querySelector('caption'));
		const cpuSortBtn = tbl?.querySelectorAll('button[command="--sort"]')?.[3];
		cpuSortBtn?.click();
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('th[aria-sort]')] : [];
		const singleAriaSort = sortedHeaders.length === 1 && sortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SUBMODULAR_LAZY_GREEDY_COVERED'),
			noAriaLiveOnTable,
			hasCaption,
			singleAriaSort,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"noAriaLiveOnTable":true`,
		`"hasCaption":true`,
		`"singleAriaSort":true`,
	} {
		if !strings.Contains(smUI, want) {
			t.Fatalf("missing %s in Submodular UI check on /observability: %s", want, smUI)
		}
	}
	time.Sleep(380 * time.Millisecond) // Allow scoped startViewTransition on table to settle
	saveShot("after-wave30-observability-submodular-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability submodular")

	// 4. /billing: Wasserstein DRO + single-line-overflow (full untruncated 64-hex digest preserved in DOM)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wassersteindro-ball-section")
	droUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('wassersteindro-ball-section');
		const mid = sec?.querySelector('.rf-w30-mid-ellipsis');
		const innerSpan = mid?.querySelector(':scope > span');
		const fullLenOK = (mid?.textContent?.trim().length || 0) === (7 + 64);
		const overflowHiddenOK = innerSpan ? getComputedStyle(innerSpan).overflowX === 'hidden' : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_WASSERSTEIN_DRO_AMBIGUITY_SAFE'),
			hasPremium: sec?.innerText.includes('WARN_LARGE_WASSERSTEIN_RADIUS_PREMIUM'),
			hasBreach: sec?.innerText.includes('BLOCKED_DRO_WORST_CASE_BUDGET_BREACH'),
			fullLenOK,
			overflowHiddenOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasPremium":true`,
		`"hasBreach":true`,
		`"fullLenOK":true`,
		`"overflowHiddenOK":true`,
	} {
		if !strings.Contains(droUI, want) {
			t.Fatalf("missing %s in Wasserstein DRO UI check on /billing: %s", want, droUI)
		}
	}
	saveShot("after-wave30-billing-wassersteindro-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing wassersteindro")

	// Mobile 390x844 captures + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("zonotope-tube-section")
	saveShot("after-wave30-servers-zonotope-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers zonotope")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pomdp-canary-section")
	saveShot("after-wave30-deployments-pomdp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments pomdp")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("submodular-sensor-section")
	saveShot("after-wave30-observability-submodular-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability submodular")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wassersteindro-ball-section")
	saveShot("after-wave30-billing-wassersteindro-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing wassersteindro")

	cdp.assertZeroBrowserErrors(t)
}
