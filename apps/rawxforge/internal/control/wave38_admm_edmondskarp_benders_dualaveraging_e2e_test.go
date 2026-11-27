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

func TestWave38ADMMEdmondsKarpBendersAndDualAveraging(t *testing.T) {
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
		"wave38-admin@firstprinciplelab.test",
		"ADMM, Edmonds-Karp, Benders & Dual Averaging Architect",
		"FirstPrinciple#2026!",
		"First Principle Consensus & MinCut Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "admm-edmondskarp-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave38-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave38-cli")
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
	repoDir := filepath.Join(baseDir, "wave38-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave38-admm-mincut-api", "fpl/wave38-admm-mincut-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 38 ADMM, Edmonds-Karp, Benders & Dual Averaging", "Consensus Splitting, Max-Flow/Min-Cut, Stochastic Recourse & RDA")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "admm-mincut-edge-service",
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
		Name:             "Consensus MinCut Production",
		Kind:             "production",
		Domain:           "wave38.consensus.local",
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
	// PILLAR 1: ADMM Multi-Tenant Power & IOPS Consensus (/servers + HostAgent)
	// =========================================================================
	adBrkOut := runCLI("admm-breach-drill", "--org-id", org.OrgID, "--name", "sla-floor-980w-adm-v42")
	var adBrk domain.ADMMConvexPlanRecord
	if err := json.Unmarshal([]byte(adBrkOut), &adBrk); err != nil {
		t.Fatalf("unmarshal admm-breach-drill: %v\n%s", err, adBrkOut)
	}
	if adBrk.Verdict != "VIOLATED_ADMM_CONSENSUS_INFEASIBLE" || adBrk.GateSafe || !adBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_ADMM_CONSENSUS_INFEASIBLE on HostAgent, got %+v", adBrk)
	}

	adWrnOut := runCLI("admm-thermal-drill", "--org-id", org.OrgID, "--name", "thermal-828w-adm-v42")
	var adWrn domain.ADMMConvexPlanRecord
	if err := json.Unmarshal([]byte(adWrnOut), &adWrn); err != nil {
		t.Fatalf("unmarshal admm-thermal-drill: %v\n%s", err, adWrnOut)
	}
	if adWrn.Verdict != "WARN_ADMM_PENALTY_NEAR_THERMAL_CAP" || !adWrn.GateSafe || !adWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ADMM_PENALTY_NEAR_THERMAL_CAP on HostAgent, got %+v", adWrn)
	}

	adOKOut := runCLI("admm-solve", "--org-id", org.OrgID, "--name", "prod-5tenant-gpu-adm-v42")
	var adOK domain.ADMMConvexPlanRecord
	if err := json.Unmarshal([]byte(adOKOut), &adOK); err != nil {
		t.Fatalf("unmarshal admm-solve: %v\n%s", err, adOKOut)
	}
	if adOK.Verdict != "CERTIFIED_ADMM_CONSENSUS_OPTIMAL" || !adOK.GateSafe || !adOK.HostAgentVerified || !adOK.KKTVariationalVerified {
		t.Fatalf("expected CERTIFIED_ADMM_CONSENSUS_OPTIMAL on HostAgent, got %+v", adOK)
	}
	adListOut := runCLI("admm-list", "--org-id", org.OrgID)
	if !strings.Contains(adListOut, adOK.PlanID) || !strings.Contains(adListOut, adBrk.PlanID) {
		t.Fatalf("expected admm-list to include plans:\n%s", adListOut)
	}

	// =========================================================================
	// PILLAR 2: Edmonds-Karp & Dinic Max-Flow / Min-Cut (/networking + HostAgent)
	// =========================================================================
	ekBrkOut := runCLI("edmondskarp-deficit-drill", "--org-id", org.OrgID, "--name", "severed-31g-ekf-v42")
	var ekBrk domain.EdmondsKarpProofRecord
	if err := json.Unmarshal([]byte(ekBrkOut), &ekBrk); err != nil {
		t.Fatalf("unmarshal edmondskarp-deficit-drill: %v\n%s", err, ekBrkOut)
	}
	if ekBrk.Verdict != "VIOLATED_MINCUT_CAPACITY_DEFICIT" || ekBrk.GatePassable || !ekBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_MINCUT_CAPACITY_DEFICIT on HostAgent, got %+v", ekBrk)
	}

	ekWrnOut := runCLI("edmondskarp-bottleneck-drill", "--org-id", org.OrgID, "--name", "n1-drop-46g-ekf-v42")
	var ekWrn domain.EdmondsKarpProofRecord
	if err := json.Unmarshal([]byte(ekWrnOut), &ekWrn); err != nil {
		t.Fatalf("unmarshal edmondskarp-bottleneck-drill: %v\n%s", err, ekWrnOut)
	}
	if ekWrn.Verdict != "WARN_MINCUT_BOTTLENECK_NEAR_DEMAND" || !ekWrn.GatePassable || !ekWrn.HostAgentVerified {
		t.Fatalf("expected WARN_MINCUT_BOTTLENECK_NEAR_DEMAND on HostAgent, got %+v", ekWrn)
	}

	ekOKOut := runCLI("edmondskarp-certify", "--org-id", org.OrgID, "--name", "prod-72g-mesh-ekf-v42")
	var ekOK domain.EdmondsKarpProofRecord
	if err := json.Unmarshal([]byte(ekOKOut), &ekOK); err != nil {
		t.Fatalf("unmarshal edmondskarp-certify: %v\n%s", err, ekOKOut)
	}
	if ekOK.Verdict != "CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL" || !ekOK.GatePassable || !ekOK.HostAgentVerified || !ekOK.MaxFlowMinCutZeroGapVerified {
		t.Fatalf("expected CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL on HostAgent, got %+v", ekOK)
	}
	ekListOut := runCLI("edmondskarp-list", "--org-id", org.OrgID)
	if !strings.Contains(ekListOut, ekOK.ProofID) || !strings.Contains(ekListOut, ekBrk.ProofID) {
		t.Fatalf("expected edmondskarp-list to include proofs:\n%s", ekListOut)
	}

	// =========================================================================
	// PILLAR 3: Stochastic Benders Decomposition (/deployments)
	// =========================================================================
	bnBrkOut := runCLI("benders-farkas-drill", "--org-id", org.OrgID, "--name", "double-az-farkas-bnd-v42")
	var bnBrk domain.BendersDecompPlanRecord
	if err := json.Unmarshal([]byte(bnBrkOut), &bnBrk); err != nil {
		t.Fatalf("unmarshal benders-farkas-drill: %v\n%s", err, bnBrkOut)
	}
	if bnBrk.Verdict != "VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT" || bnBrk.GateResilient {
		t.Fatalf("expected VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT, got %+v", bnBrk)
	}

	bnWrnOut := runCLI("benders-surge-drill", "--org-id", org.OrgID, "--name", "surge-132pct-bnd-v42")
	var bnWrn domain.BendersDecompPlanRecord
	if err := json.Unmarshal([]byte(bnWrnOut), &bnWrn); err != nil {
		t.Fatalf("unmarshal benders-surge-drill: %v\n%s", err, bnWrnOut)
	}
	if bnWrn.Verdict != "WARN_BENDERS_RECOURSE_NEAR_BUDGET" || !bnWrn.GateResilient {
		t.Fatalf("expected WARN_BENDERS_RECOURSE_NEAR_BUDGET, got %+v", bnWrn)
	}

	bnOKOut := runCLI("benders-plan", "--org-id", org.OrgID, "--name", "prod-4region-standby-bnd-v42")
	var bnOK domain.BendersDecompPlanRecord
	if err := json.Unmarshal([]byte(bnOKOut), &bnOK); err != nil {
		t.Fatalf("unmarshal benders-plan: %v\n%s", err, bnOKOut)
	}
	if bnOK.Verdict != "CERTIFIED_BENDERS_RECOURSE_CONVERGED" || !bnOK.GateResilient || !bnOK.MasterSubproblemConvergedOK {
		t.Fatalf("expected CERTIFIED_BENDERS_RECOURSE_CONVERGED, got %+v", bnOK)
	}
	bnListOut := runCLI("benders-list", "--org-id", org.OrgID)
	if !strings.Contains(bnListOut, bnOK.PlanID) || !strings.Contains(bnListOut, bnBrk.PlanID) {
		t.Fatalf("expected benders-list to include plans:\n%s", bnListOut)
	}

	// =========================================================================
	// PILLAR 4: Xiao-Nesterov Regularized Dual Averaging (/billing)
	// =========================================================================
	daBrkOut := runCLI("dualavg-breach-drill", "--org-id", org.OrgID, "--name", "tariff-shock-dav-v42")
	var daBrk domain.DualAveragingPlanRecord
	if err := json.Unmarshal([]byte(daBrkOut), &daBrk); err != nil {
		t.Fatalf("unmarshal dualavg-breach-drill: %v\n%s", err, daBrkOut)
	}
	if daBrk.Verdict != "VIOLATED_DUAL_AVERAGING_BUDGET_BREACH" || daBrk.GateSolvent {
		t.Fatalf("expected VIOLATED_DUAL_AVERAGING_BUDGET_BREACH, got %+v", daBrk)
	}

	daWrnOut := runCLI("dualavg-hinge-drill", "--org-id", org.OrgID, "--name", "hinge-kink-918-dav-v42")
	var daWrn domain.DualAveragingPlanRecord
	if err := json.Unmarshal([]byte(daWrnOut), &daWrn); err != nil {
		t.Fatalf("unmarshal dualavg-hinge-drill: %v\n%s", err, daWrnOut)
	}
	if daWrn.Verdict != "WARN_DUAL_AVERAGING_HINGE_NEAR_CAP" || !daWrn.GateSolvent {
		t.Fatalf("expected WARN_DUAL_AVERAGING_HINGE_NEAR_CAP, got %+v", daWrn)
	}

	daOKOut := runCLI("dualavg-optimize", "--org-id", org.OrgID, "--name", "prod-5tier-ergodic-dav-v42")
	var daOK domain.DualAveragingPlanRecord
	if err := json.Unmarshal([]byte(daOKOut), &daOK); err != nil {
		t.Fatalf("unmarshal dualavg-optimize: %v\n%s", err, daOKOut)
	}
	if daOK.Verdict != "CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL" || !daOK.GateSolvent || !daOK.PrimalDualBracketVerified {
		t.Fatalf("expected CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL, got %+v", daOK)
	}
	daListOut := runCLI("dualavg-list", "--org-id", org.OrgID)
	if !strings.Contains(daListOut, daOK.PlanID) || !strings.Contains(daListOut, daBrk.PlanID) {
		t.Fatalf("expected dualavg-list to include plans:\n%s", daListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V42 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave38#ADMMEdmondsKarpBenders!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave38-dr-restored"), snapBytes, "Wave38#ADMMEdmondsKarpBenders!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableADMMConvexPlans,
		domain.TableEdmondsKarpProofs,
		domain.TableBendersDecompPlans,
		domain.TableDualAveragingPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 38 Migration v42 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave38-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: ADMMConvex + progress-ring + progress bars + closed details + text-wrap + copy-button
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("admmconvex-consensus-section")
	adUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('admmconvex-consensus-section');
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
			hasCertified: sec?.innerText.includes('CERTIFIED_ADMM_CONSENSUS_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ADMM_PENALTY_NEAR_THERMAL_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_ADMM_CONSENSUS_INFEASIBLE'),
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
		if !strings.Contains(adUI, want) {
			t.Fatalf("missing %s in ADMMConvex UI check on /servers: %s", want, adUI)
		}
	}
	saveShot("after-wave38-servers-admmconvex-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers admmconvex")

	// 2. /networking: EdmondsKarp + progress-ring + tabs + scrollability-affordance-hints + hidden="until-found"
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("edmondskarp-mincut-section")
	ekUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('edmondskarp-mincut-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const fadeScroller = sec?.querySelector('.rf-w38-fade-scroller');
		const shadowScroller = sec?.querySelector('.rf-w38-shadow-scroller');
		const scrollersOK = Boolean(fadeScroller && shadowScroller && getComputedStyle(shadowScroller).overflowY === 'auto');
		const tab0 = document.getElementById('ekf-tab-links-0');
		const tab1 = document.getElementById('ekf-tab-n1-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_MINCUT_BOTTLENECK_NEAR_DEMAND'),
			hasBreach: sec?.innerText.includes('VIOLATED_MINCUT_CAPACITY_DEFICIT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			scrollersOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"scrollersOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(ekUI, want) {
			t.Fatalf("missing %s in EdmondsKarp UI check on /networking: %s", want, ekUI)
		}
	}
	saveShot("after-wave38-networking-edmondskarp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking edmondskarp")

	// 3. /deployments: BendersDecomp + toggletip + sortable-table (--sort + aria-sort + role="status" + moveBefore)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("bendersdecomp-failover-section")
	bnUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bendersdecomp-failover-section');
		const tipBtn = sec?.querySelector('button[interestfor="bnd-tip"][popovertarget="bnd-tip"]');
		const tipPop = document.getElementById('bnd-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('bnd-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('bnd-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const costBtn = tbl?.querySelector('thead th[data-sort-label="Recourse Cost"] button[command="--sort"]');
		costBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BENDERS_RECOURSE_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_BENDERS_RECOURSE_NEAR_BUDGET'),
			hasBreach: sec?.innerText.includes('VIOLATED_BENDERS_FARKAS_OUTAGE_DEFICIT'),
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
		`"rowsCount":4`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(bnUI, want) {
			t.Fatalf("missing %s in BendersDecomp UI check on /deployments: %s", want, bnUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('bnd-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('bnd-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Recourse Cost',
			announced: statusTxt.includes('Sorted by Recourse Cost'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement, got %s", afterSortCheck)
	}
	saveShot("after-wave38-deployments-bendersdecomp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments bendersdecomp")

	// 4. /billing: DualAveraging + progress-ring + progress + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("dualaveraging-controller-section")
	daUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dualaveraging-controller-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 15 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_DUAL_AVERAGING_HINGE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_DUAL_AVERAGING_BUDGET_BREACH'),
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
		if !strings.Contains(daUI, want) {
			t.Fatalf("missing %s in DualAveraging UI check on /billing: %s", want, daUI)
		}
	}
	saveShot("after-wave38-billing-dualaveraging-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing dualaveraging")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("admmconvex-consensus-section")
	saveShot("after-wave38-servers-admmconvex-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers admmconvex")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("edmondskarp-mincut-section")
	saveShot("after-wave38-networking-edmondskarp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking edmondskarp")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("bendersdecomp-failover-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#bendersdecomp-failover-section table.rf-w38-table-bnd');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Benders recourse table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave38-deployments-bendersdecomp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments bendersdecomp")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("dualaveraging-controller-section")
	saveShot("after-wave38-billing-dualaveraging-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing dualaveraging")

	cdp.assertZeroBrowserErrors(t)
}
