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

func TestWave37HungarianLagrangianIsotonicAndThompson(t *testing.T) {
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
		"wave37-admin@firstprinciplelab.test",
		"Hungarian, Lagrangian, Isotonic & Thompson Architect",
		"FirstPrinciple#2026!",
		"First Principle Duality & Isotonic Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "hungarian-lagrangian-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave37-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave37-cli")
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
	repoDir := filepath.Join(baseDir, "wave37-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave37-hungarian-lagrangian-api", "fpl/wave37-hungarian-lagrangian-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 37 Hungarian, Lagrangian, Isotonic & Thompson", "Primal-Dual Matching, Shadow Prices, PAVA Cone & Spot Bandits")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "hungarian-lagrangian-edge-service",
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
		Name:             "Primal-Dual Production",
		Kind:             "production",
		Domain:           "wave37.duality.local",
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
	// PILLAR 1: Kuhn-Munkres Hungarian Assignment (/servers + HostAgent)
	// =========================================================================
	hgBrkOut := runCLI("hungarian-breach-drill", "--org-id", org.OrgID, "--name", "pcie-downgrade-hng-v41")
	var hgBrk domain.HungarianPlanRecord
	if err := json.Unmarshal([]byte(hgBrkOut), &hgBrk); err != nil {
		t.Fatalf("unmarshal hungarian-breach-drill: %v\n%s", err, hgBrkOut)
	}
	if hgBrk.Verdict != "VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE" || hgBrk.GateSafe || !hgBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE on HostAgent, got %+v", hgBrk)
	}

	hgWrnOut := runCLI("hungarian-tight-drill", "--org-id", org.OrgID, "--name", "optical-112of120-hng-v41")
	var hgWrn domain.HungarianPlanRecord
	if err := json.Unmarshal([]byte(hgWrnOut), &hgWrn); err != nil {
		t.Fatalf("unmarshal hungarian-tight-drill: %v\n%s", err, hgWrnOut)
	}
	if hgWrn.Verdict != "WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET" || !hgWrn.GateSafe || !hgWrn.HostAgentVerified {
		t.Fatalf("expected WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET on HostAgent, got %+v", hgWrn)
	}

	hgOKOut := runCLI("hungarian-solve", "--org-id", org.OrgID, "--name", "prod-nvlink-5x5-hng-v41")
	var hgOK domain.HungarianPlanRecord
	if err := json.Unmarshal([]byte(hgOKOut), &hgOK); err != nil {
		t.Fatalf("unmarshal hungarian-solve: %v\n%s", err, hgOKOut)
	}
	if hgOK.Verdict != "CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL" || !hgOK.GateSafe || !hgOK.HostAgentVerified || !hgOK.StrongDualityZeroGapVerified {
		t.Fatalf("expected CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL on HostAgent, got %+v", hgOK)
	}
	hgListOut := runCLI("hungarian-list", "--org-id", org.OrgID)
	if !strings.Contains(hgListOut, hgOK.PlanID) || !strings.Contains(hgListOut, hgBrk.PlanID) {
		t.Fatalf("expected hungarian-list to include plans:\n%s", hgListOut)
	}

	// =========================================================================
	// PILLAR 2: Lagrangian Dual Multi-Region Coupling (/networking + HostAgent)
	// =========================================================================
	lgBrkOut := runCLI("lagrangian-breach-drill", "--org-id", org.OrgID, "--name", "slater-infeasible-lgd-v41")
	var lgBrk domain.LagrangianDualProofRecord
	if err := json.Unmarshal([]byte(lgBrkOut), &lgBrk); err != nil {
		t.Fatalf("unmarshal lagrangian-breach-drill: %v\n%s", err, lgBrkOut)
	}
	if lgBrk.Verdict != "VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH" || lgBrk.GateFeasible || !lgBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH on HostAgent, got %+v", lgBrk)
	}

	lgWrnOut := runCLI("lagrangian-shadow-drill", "--org-id", org.OrgID, "--name", "tight-trunk-shadow-lgd-v41")
	var lgWrn domain.LagrangianDualProofRecord
	if err := json.Unmarshal([]byte(lgWrnOut), &lgWrn); err != nil {
		t.Fatalf("unmarshal lagrangian-shadow-drill: %v\n%s", err, lgWrnOut)
	}
	if lgWrn.Verdict != "WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH" || !lgWrn.GateFeasible || !lgWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH on HostAgent, got %+v", lgWrn)
	}

	lgOKOut := runCLI("lagrangian-optimize", "--org-id", org.OrgID, "--name", "prod-4region-duality-lgd-v41")
	var lgOK domain.LagrangianDualProofRecord
	if err := json.Unmarshal([]byte(lgOKOut), &lgOK); err != nil {
		t.Fatalf("unmarshal lagrangian-optimize: %v\n%s", err, lgOKOut)
	}
	if lgOK.Verdict != "CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL" || !lgOK.GateFeasible || !lgOK.HostAgentVerified || !lgOK.ZeroDualityGapVerified {
		t.Fatalf("expected CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL on HostAgent, got %+v", lgOK)
	}
	lgListOut := runCLI("lagrangian-list", "--org-id", org.OrgID)
	if !strings.Contains(lgListOut, lgOK.ProofID) || !strings.Contains(lgListOut, lgBrk.ProofID) {
		t.Fatalf("expected lagrangian-list to include proofs:\n%s", lgListOut)
	}

	// =========================================================================
	// PILLAR 3: Pool-Adjacent-Violators Isotonic Calibrator (/observability)
	// =========================================================================
	isBrkOut := runCLI("isotonic-breach-drill", "--org-id", org.OrgID, "--name", "tail-46pct-surge-iso-v41")
	var isBrk domain.IsotonicRegScanRecord
	if err := json.Unmarshal([]byte(isBrkOut), &isBrk); err != nil {
		t.Fatalf("unmarshal isotonic-breach-drill: %v\n%s", err, isBrkOut)
	}
	if isBrk.Verdict != "VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING" || isBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING, got %+v", isBrk)
	}

	isWrnOut := runCLI("isotonic-tail-drill", "--org-id", org.OrgID, "--name", "steep-22pct-tail-iso-v41")
	var isWrn domain.IsotonicRegScanRecord
	if err := json.Unmarshal([]byte(isWrnOut), &isWrn); err != nil {
		t.Fatalf("unmarshal isotonic-tail-drill: %v\n%s", err, isWrnOut)
	}
	if isWrn.Verdict != "WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD" || !isWrn.GateHealthy {
		t.Fatalf("expected WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD, got %+v", isWrn)
	}

	isOKOut := runCLI("isotonic-calibrate", "--org-id", org.OrgID, "--name", "prod-8bin-pava-iso-v41")
	var isOK domain.IsotonicRegScanRecord
	if err := json.Unmarshal([]byte(isOKOut), &isOK); err != nil {
		t.Fatalf("unmarshal isotonic-calibrate: %v\n%s", err, isOKOut)
	}
	if isOK.Verdict != "CERTIFIED_ISOTONIC_PAVA_CALIBRATED" || !isOK.GateHealthy || !isOK.IsotonicKKTVerified {
		t.Fatalf("expected CERTIFIED_ISOTONIC_PAVA_CALIBRATED, got %+v", isOK)
	}
	isListOut := runCLI("isotonic-list", "--org-id", org.OrgID)
	if !strings.Contains(isListOut, isOK.ScanID) || !strings.Contains(isListOut, isBrk.ScanID) {
		t.Fatalf("expected isotonic-list to include scans:\n%s", isListOut)
	}

	// =========================================================================
	// PILLAR 4: Thompson Sampling Spot Fleet Bandit Allocator (/billing)
	// =========================================================================
	thBrkOut := runCLI("thompson-breach-drill", "--org-id", org.OrgID, "--name", "revocation-wave-ths-v41")
	var thBrk domain.ThompsonSampPlanRecord
	if err := json.Unmarshal([]byte(thBrkOut), &thBrk); err != nil {
		t.Fatalf("unmarshal thompson-breach-drill: %v\n%s", err, thBrkOut)
	}
	if thBrk.Verdict != "VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION" || thBrk.GateSolvent {
		t.Fatalf("expected VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION, got %+v", thBrk)
	}

	thWrnOut := runCLI("thompson-volatile-drill", "--org-id", org.OrgID, "--name", "volatile-explore-ths-v41")
	var thWrn domain.ThompsonSampPlanRecord
	if err := json.Unmarshal([]byte(thWrnOut), &thWrn); err != nil {
		t.Fatalf("unmarshal thompson-volatile-drill: %v\n%s", err, thWrnOut)
	}
	if thWrn.Verdict != "WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP" || !thWrn.GateSolvent {
		t.Fatalf("expected WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP, got %+v", thWrn)
	}

	thOKOut := runCLI("thompson-allocate", "--org-id", org.OrgID, "--name", "prod-4pool-spot-ths-v41")
	var thOK domain.ThompsonSampPlanRecord
	if err := json.Unmarshal([]byte(thOKOut), &thOK); err != nil {
		t.Fatalf("unmarshal thompson-allocate: %v\n%s", err, thOKOut)
	}
	if thOK.Verdict != "CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL" || !thOK.GateSolvent || !thOK.SimplexNormalizedVerified {
		t.Fatalf("expected CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL, got %+v", thOK)
	}
	thListOut := runCLI("thompson-list", "--org-id", org.OrgID)
	if !strings.Contains(thListOut, thOK.PlanID) || !strings.Contains(thListOut, thBrk.PlanID) {
		t.Fatalf("expected thompson-list to include plans:\n%s", thListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V41 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave37#HungarianLagrangianPAVA!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave37-dr-restored"), snapBytes, "Wave37#HungarianLagrangianPAVA!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableHungarianPlans,
		domain.TableLagrangianDualProofs,
		domain.TableIsotonicRegScans,
		domain.TableThompsonSampPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 37 Migration v41 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave37-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Hungarian + progress-ring + progress bars + closed details + text-wrap: balance/pretty + copy-button
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("hungarian-assignment-section")
	hgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hungarian-assignment-section');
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
			hasCertified: sec?.innerText.includes('CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET'),
			hasBreach: sec?.innerText.includes('VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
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
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
		`"noHeadingInSummary":true`,
		`"textWrapOK":true`,
	} {
		if !strings.Contains(hgUI, want) {
			t.Fatalf("missing %s in Hungarian UI check on /servers: %s", want, hgUI)
		}
	}
	saveShot("after-wave37-servers-hungarian-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers hungarian")

	// 2. /networking: LagrangianDual + progress-ring + tabs + progress bars + hidden="until-found" + copy-button
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("lagrangiandual-coupling-section")
	lgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('lagrangiandual-coupling-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 9 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const tab0 = document.getElementById('lgd-tab-trunks-0');
		const tab1 = document.getElementById('lgd-tab-regs-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH'),
			hasBreach: sec?.innerText.includes('VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			barsOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(lgUI, want) {
			t.Fatalf("missing %s in LagrangianDual UI check on /networking: %s", want, lgUI)
		}
	}
	saveShot("after-wave37-networking-lagrangiandual-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking lagrangiandual")

	// 3. /observability: IsotonicReg + toggletip + sortable-table (--sort + aria-sort + role="status" + moveBefore)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("isotonicreg-calibrator-section")
	isUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('isotonicreg-calibrator-section');
		const tipBtn = sec?.querySelector('button[interestfor="iso-tip"][popovertarget="iso-tip"]');
		const tipPop = document.getElementById('iso-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('iso-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('iso-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const rawBtn = tbl?.querySelector('thead th[data-sort-label="Raw Empirical"] button[command="--sort"]');
		rawBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ISOTONIC_PAVA_CALIBRATED'),
			hasWarn: sec?.innerText.includes('WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD'),
			hasBreach: sec?.innerText.includes('VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING'),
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
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":8`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(isUI, want) {
			t.Fatalf("missing %s in IsotonicReg UI check on /observability: %s", want, isUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('iso-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('iso-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Raw Empirical',
			announced: statusTxt.includes('Sorted by Raw Empirical'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement, got %s", afterSortCheck)
	}
	saveShot("after-wave37-observability-isotonicreg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability isotonicreg")

	// 4. /billing: ThompsonSamp + progress-ring + progress + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("thompsonsamp-bandit-section")
	thUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('thompsonsamp-bandit-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_THOMPSON_POSTERIOR_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_THOMPSON_EXPLORATION_BURN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_THOMPSON_FLEET_BUDGET_OR_PREEMPTION'),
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
		if !strings.Contains(thUI, want) {
			t.Fatalf("missing %s in ThompsonSamp UI check on /billing: %s", want, thUI)
		}
	}
	saveShot("after-wave37-billing-thompsonsamp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing thompsonsamp")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("hungarian-assignment-section")
	saveShot("after-wave37-servers-hungarian-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers hungarian")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("lagrangiandual-coupling-section")
	saveShot("after-wave37-networking-lagrangiandual-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking lagrangiandual")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("isotonicreg-calibrator-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#isotonicreg-calibrator-section table.rf-w37-table-iso');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Isotonic PAVA table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave37-observability-isotonicreg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability isotonicreg")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("thompsonsamp-bandit-section")
	saveShot("after-wave37-billing-thompsonsamp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing thompsonsamp")

	cdp.assertZeroBrowserErrors(t)
}
