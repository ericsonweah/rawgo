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

func TestWave33MeanPayoffIntervalODEBlackwellAndConvexHull(t *testing.T) {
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
		"wave33-admin@firstprinciplelab.test",
		"MeanPayoff, LohnerODE, Blackwell & Quickhull Architect",
		"FirstPrinciple#2026!",
		"First Principle Quantitative & Polytope Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mpg-lohner-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave33-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave33-cli")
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
	repoDir := filepath.Join(baseDir, "wave33-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave33-meanpayoff-ode-api", "fpl/wave33-meanpayoff-ode-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 33 MeanPayoff, IntervalODE, Blackwell & ConvexHull", "Zwick-Paterson MPG, Lohner QR ODE, Blackwell & 3D Quickhull")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "mpg-lohner-edge-service",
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
		Name:             "Quantitative Production",
		Kind:             "production",
		Domain:           "wave33.quantitative.local",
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
	// PILLAR 1: Zwick-Paterson Mean-Payoff Game Synthesizer (/deployments + HostAgent)
	// =========================================================================
	mgStvOut := runCLI("meanpayoff-starve-drill", "--org-id", org.OrgID, "--name", "brownout-starve-mpg-v37")
	var mgStv domain.MeanPayoffProofRecord
	if err := json.Unmarshal([]byte(mgStvOut), &mgStv); err != nil {
		t.Fatalf("unmarshal meanpayoff-starve-drill: %v\n%s", err, mgStvOut)
	}
	if mgStv.Verdict != "VIOLATED_MEAN_PAYOFF_SLA_STARVATION" || mgStv.GateSafe || !mgStv.HostAgentVerified {
		t.Fatalf("expected VIOLATED_MEAN_PAYOFF_SLA_STARVATION on HostAgent, got %+v", mgStv)
	}

	mgTgtOut := runCLI("meanpayoff-tight-drill", "--org-id", org.OrgID, "--name", "jitter-127half-mpg-v37")
	var mgTgt domain.MeanPayoffProofRecord
	if err := json.Unmarshal([]byte(mgTgtOut), &mgTgt); err != nil {
		t.Fatalf("unmarshal meanpayoff-tight-drill: %v\n%s", err, mgTgtOut)
	}
	if mgTgt.Verdict != "WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT" || !mgTgt.GateSafe || !mgTgt.HostAgentVerified {
		t.Fatalf("expected WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT on HostAgent, got %+v", mgTgt)
	}

	mgOKOut := runCLI("meanpayoff-synthesize", "--org-id", org.OrgID, "--name", "prod-quorum-hedged-mpg-v37")
	var mgOK domain.MeanPayoffProofRecord
	if err := json.Unmarshal([]byte(mgOKOut), &mgOK); err != nil {
		t.Fatalf("unmarshal meanpayoff-synthesize: %v\n%s", err, mgOKOut)
	}
	if mgOK.Verdict != "CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED" || !mgOK.GateSafe || !mgOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED on HostAgent, got %+v", mgOK)
	}
	mgListOut := runCLI("meanpayoff-list", "--org-id", org.OrgID)
	if !strings.Contains(mgListOut, mgOK.ProofID) || !strings.Contains(mgListOut, mgStv.ProofID) {
		t.Fatalf("expected meanpayoff-list to include proofs:\n%s", mgListOut)
	}

	// =========================================================================
	// PILLAR 2: Lohner QR Interval ODE Flowpipe Encloser (/servers + HostAgent)
	// =========================================================================
	odBrkOut := runCLI("intervalode-breach-drill", "--org-id", org.OrgID, "--name", "leakage-runaway-ode-v37")
	var odBrk domain.IntervalODEProofRecord
	if err := json.Unmarshal([]byte(odBrkOut), &odBrk); err != nil {
		t.Fatalf("unmarshal intervalode-breach-drill: %v\n%s", err, odBrkOut)
	}
	if odBrk.Verdict != "VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH" || odBrk.GateSafe || !odBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH on HostAgent, got %+v", odBrk)
	}

	odGrzOut := runCLI("intervalode-graze-drill", "--org-id", org.OrgID, "--name", "turbo-thermal-graze-ode-v37")
	var odGrz domain.IntervalODEProofRecord
	if err := json.Unmarshal([]byte(odGrzOut), &odGrz); err != nil {
		t.Fatalf("unmarshal intervalode-graze-drill: %v\n%s", err, odGrzOut)
	}
	if odGrz.Verdict != "WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE" || !odGrz.GateSafe || !odGrz.HostAgentVerified {
		t.Fatalf("expected WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE on HostAgent, got %+v", odGrz)
	}

	odOKOut := runCLI("intervalode-verify", "--org-id", org.OrgID, "--name", "prod-lohner-qr-tube-v37")
	var odOK domain.IntervalODEProofRecord
	if err := json.Unmarshal([]byte(odOKOut), &odOK); err != nil {
		t.Fatalf("unmarshal intervalode-verify: %v\n%s", err, odOKOut)
	}
	if odOK.Verdict != "CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE" || !odOK.GateSafe || !odOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE on HostAgent, got %+v", odOK)
	}
	odListOut := runCLI("intervalode-list", "--org-id", org.OrgID)
	if !strings.Contains(odListOut, odOK.ProofID) || !strings.Contains(odListOut, odBrk.ProofID) {
		t.Fatalf("expected intervalode-list to include proofs:\n%s", odListOut)
	}

	// =========================================================================
	// PILLAR 3: Blackwell Vector-Payoff Approachability (/billing)
	// =========================================================================
	bwInfOut := runCLI("blackwell-infeasible-drill", "--org-id", org.OrgID, "--name", "conflict-halfspace-bkw-v37")
	var bwInf domain.BlackwellPlanRecord
	if err := json.Unmarshal([]byte(bwInfOut), &bwInf); err != nil {
		t.Fatalf("unmarshal blackwell-infeasible-drill: %v\n%s", err, bwInfOut)
	}
	if bwInf.Verdict != "INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE" || bwInf.GateStable {
		t.Fatalf("expected INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE, got %+v", bwInf)
	}

	bwGrzOut := runCLI("blackwell-graze-drill", "--org-id", org.OrgID, "--name", "tight-skin-polytope-bkw-v37")
	var bwGrz domain.BlackwellPlanRecord
	if err := json.Unmarshal([]byte(bwGrzOut), &bwGrz); err != nil {
		t.Fatalf("unmarshal blackwell-graze-drill: %v\n%s", err, bwGrzOut)
	}
	if bwGrz.Verdict != "WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE" || !bwGrz.GateStable {
		t.Fatalf("expected WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE, got %+v", bwGrz)
	}

	bwOKOut := runCLI("blackwell-steer", "--org-id", org.OrgID, "--name", "prod-4d-finops-blackwell-v37")
	var bwOK domain.BlackwellPlanRecord
	if err := json.Unmarshal([]byte(bwOKOut), &bwOK); err != nil {
		t.Fatalf("unmarshal blackwell-steer: %v\n%s", err, bwOKOut)
	}
	if bwOK.Verdict != "CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED" || !bwOK.GateStable || !bwOK.BlackwellRateBoundVerified {
		t.Fatalf("expected CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED, got %+v", bwOK)
	}
	bwListOut := runCLI("blackwell-list", "--org-id", org.OrgID)
	if !strings.Contains(bwListOut, bwOK.PlanID) || !strings.Contains(bwListOut, bwInf.PlanID) {
		t.Fatalf("expected blackwell-list to include plans:\n%s", bwListOut)
	}

	// =========================================================================
	// PILLAR 4: 3D Quickhull Performance-Envelope Scanner (/observability)
	// =========================================================================
	chExcOut := runCLI("convexhull-excursion-drill", "--org-id", org.OrgID, "--name", "mutex-convoy-excursion-v37")
	var chExc domain.ConvexHullScanRecord
	if err := json.Unmarshal([]byte(chExcOut), &chExc); err != nil {
		t.Fatalf("unmarshal convexhull-excursion-drill: %v\n%s", err, chExcOut)
	}
	if chExc.Verdict != "VIOLATED_OUT_OF_HULL_REGIME_EXCURSION" || chExc.GateHealthy || !chExc.CorrelatedExcursionCaught {
		t.Fatalf("expected VIOLATED_OUT_OF_HULL_REGIME_EXCURSION & CorrelatedExcursionCaught, got %+v", chExc)
	}

	chSknOut := runCLI("convexhull-skin-drill", "--org-id", org.OrgID, "--name", "facet-skin-graze-cvh-v37")
	var chSkn domain.ConvexHullScanRecord
	if err := json.Unmarshal([]byte(chSknOut), &chSkn); err != nil {
		t.Fatalf("unmarshal convexhull-skin-drill: %v\n%s", err, chSknOut)
	}
	if chSkn.Verdict != "WARN_FACET_BOUNDARY_SKIN_PROXIMITY" || !chSkn.GateHealthy {
		t.Fatalf("expected WARN_FACET_BOUNDARY_SKIN_PROXIMITY, got %+v", chSkn)
	}

	chOKOut := runCLI("convexhull-scan", "--org-id", org.OrgID, "--name", "prod-pareto-3d-hull-v37")
	var chOK domain.ConvexHullScanRecord
	if err := json.Unmarshal([]byte(chOKOut), &chOK); err != nil {
		t.Fatalf("unmarshal convexhull-scan: %v\n%s", err, chOKOut)
	}
	if chOK.Verdict != "CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL" || !chOK.GateHealthy || chOK.EulerCharacteristic != 2 {
		t.Fatalf("expected CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL & Euler=2, got %+v", chOK)
	}
	chListOut := runCLI("convexhull-list", "--org-id", org.OrgID)
	if !strings.Contains(chListOut, chOK.ScanID) || !strings.Contains(chListOut, chExc.ScanID) {
		t.Fatalf("expected convexhull-list to include scans:\n%s", chListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V37 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave33#MPGIntervalBlackwellCVH!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave33-dr-restored"), snapBytes, "Wave33#MPGIntervalBlackwellCVH!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableMeanPayoffProofs,
		domain.TableIntervalODEProofs,
		domain.TableBlackwellPlans,
		domain.TableConvexHullScans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 33 Migration v37 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave33-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: MeanPayoff + progress-ring (<progress class="rf-w33-ring"> + aria-valuetext + aria-hidden center) + tabs
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("meanpayoff-synthesizer-section")
	mgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('meanpayoff-synthesizer-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const tab0 = document.getElementById('mpg-tab-vals-0');
		const tab1 = document.getElementById('mpg-tab-saddle-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED'),
			hasTight: sec?.innerText.includes('WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT'),
			hasStarve: sec?.innerText.includes('VIOLATED_MEAN_PAYOFF_SLA_STARVATION'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTight":true`,
		`"hasStarve":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(mgUI, want) {
			t.Fatalf("missing %s in MeanPayoff UI check on /deployments: %s", want, mgUI)
		}
	}
	saveShot("after-wave33-deployments-meanpayoff-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments meanpayoff")

	// 2. /servers: IntervalODE + progress + accordion (<details class="rf-w32-details">)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("intervalode-flowpipe-section")
	odUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('intervalode-flowpipe-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const allLabeledAndClean = bars.length === 9 && bars.every((p) => p.labels?.length === 1 && p.textContent === '' && !p.hasAttribute('tabindex'));
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE'),
			hasGraze: sec?.innerText.includes('WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE'),
			hasBreach: sec?.innerText.includes('VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			allLabeledAndClean,
			noHeadingInSummary,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasGraze":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"allLabeledAndClean":true`,
		`"noHeadingInSummary":true`,
	} {
		if !strings.Contains(odUI, want) {
			t.Fatalf("missing %s in IntervalODE UI check on /servers: %s", want, odUI)
		}
	}
	saveShot("after-wave33-servers-intervalode-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers intervalode")

	// 3. /billing: Blackwell Approachability + progress-ring + progress bars
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("blackwell-polytope-section")
	bwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('blackwell-polytope-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED'),
			hasGraze: sec?.innerText.includes('WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE'),
			hasInfeasible: sec?.innerText.includes('INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE'),
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasGraze":true`,
		`"hasInfeasible":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(bwUI, want) {
			t.Fatalf("missing %s in Blackwell UI check on /billing: %s", want, bwUI)
		}
	}
	saveShot("after-wave33-billing-blackwell-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing blackwell")

	// 4. /observability: 3D Quickhull + responsive-table + interest-triggered-tooltips
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("convexhull-envelope-section")
	chUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('convexhull-envelope-section');
		const tipBtn = sec?.querySelector('button[interestfor="cvh-tip"][popovertarget="cvh-tip"]');
		const tipPop = document.getElementById('cvh-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const wrap = sec?.querySelector('.rf-w25-table-wrap[role="region"][tabindex="0"]');
		const tbl = wrap?.querySelector('table.rf-w33-table-cvh');
		const thead = tbl?.querySelector('thead');
		const rowTh = tbl?.querySelector('tbody th[scope="row"]');
		const stickyOK = thead && rowTh && getComputedStyle(thead).position === 'sticky' && getComputedStyle(rowTh).position === 'sticky';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL'),
			hasEuler: sec?.innerText.includes('Euler=2'),
			actionShow,
			roleTooltip,
			stickyOK: Boolean(stickyOK),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasEuler":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"stickyOK":true`,
		`"rowsCount":3`,
	} {
		if !strings.Contains(chUI, want) {
			t.Fatalf("missing %s in ConvexHull UI check on /observability: %s", want, chUI)
		}
	}
	saveShot("after-wave33-observability-convexhull-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability convexhull")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("meanpayoff-synthesizer-section")
	saveShot("after-wave33-deployments-meanpayoff-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments meanpayoff")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("intervalode-flowpipe-section")
	saveShot("after-wave33-servers-intervalode-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers intervalode")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("blackwell-polytope-section")
	saveShot("after-wave33-billing-blackwell-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing blackwell")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("convexhull-envelope-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#convexhull-envelope-section table.rf-w33-table-cvh');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Quickhull responsive table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave33-observability-convexhull-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability convexhull")

	cdp.assertZeroBrowserErrors(t)
}
