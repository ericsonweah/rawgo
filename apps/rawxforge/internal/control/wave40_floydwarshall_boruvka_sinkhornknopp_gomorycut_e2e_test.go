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

func TestWave40FloydWarshallBoruvkaSinkhornKnoppAndGomoryCut(t *testing.T) {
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
		"wave40-admin@firstprinciplelab.test",
		"Floyd-Warshall, Boruvka, Sinkhorn & Gomory Architect",
		"FirstPrinciple#2026!",
		"First Principle Tropical & Integral Hull Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "floydwarshall-boruvka-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave40-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave40-cli")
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
	repoDir := filepath.Join(baseDir, "wave40-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave40-tropical-integral-api", "fpl/wave40-tropical-integral-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 40 Floyd-Warshall, Boruvka, Sinkhorn & Gomory", "Tropical Closure, Parallel MST, Bregman Scaling & Cutting Planes")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "tropical-integral-edge-service",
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
		Name:             "Tropical Integral Production",
		Kind:             "production",
		Domain:           "wave40.tropical.local",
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
	// PILLAR 1: Floyd-Warshall All-Pairs Tropical Closure (/networking + HostAgent)
	// =========================================================================
	fwBrkOut := runCLI("floydwarshall-trace-drill", "--org-id", org.OrgID, "--name", "neg-diag-loop-fwk-v44")
	var fwBrk domain.FloydWarshallProofRecord
	if err := json.Unmarshal([]byte(fwBrkOut), &fwBrk); err != nil {
		t.Fatalf("unmarshal floydwarshall-trace-drill: %v\n%s", err, fwBrkOut)
	}
	if fwBrk.Verdict != "VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE" || fwBrk.GateMetric || !fwBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE on HostAgent, got %+v", fwBrk)
	}

	fwWrnOut := runCLI("floydwarshall-graze-drill", "--org-id", org.OrgID, "--name", "tpac-825ms-graze-fwk-v44")
	var fwWrn domain.FloydWarshallProofRecord
	if err := json.Unmarshal([]byte(fwWrnOut), &fwWrn); err != nil {
		t.Fatalf("unmarshal floydwarshall-graze-drill: %v\n%s", err, fwWrnOut)
	}
	if fwWrn.Verdict != "WARN_ALL_PAIRS_DIAMETER_NEAR_BUDGET" || !fwWrn.GateMetric || !fwWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ALL_PAIRS_DIAMETER_NEAR_BUDGET on HostAgent, got %+v", fwWrn)
	}

	fwOKOut := runCLI("floydwarshall-compute", "--org-id", org.OrgID, "--name", "prod-6pop-closure-fwk-v44")
	var fwOK domain.FloydWarshallProofRecord
	if err := json.Unmarshal([]byte(fwOKOut), &fwOK); err != nil {
		t.Fatalf("unmarshal floydwarshall-compute: %v\n%s", err, fwOKOut)
	}
	if fwOK.Verdict != "CERTIFIED_FLOYD_WARSHALL_ALL_PAIRS_METRIC" || !fwOK.GateMetric || !fwOK.HostAgentVerified || !fwOK.TriangleInequalityVerified {
		t.Fatalf("expected CERTIFIED_FLOYD_WARSHALL_ALL_PAIRS_METRIC on HostAgent, got %+v", fwOK)
	}
	fwListOut := runCLI("floydwarshall-list", "--org-id", org.OrgID)
	if !strings.Contains(fwListOut, fwOK.ProofID) || !strings.Contains(fwListOut, fwBrk.ProofID) {
		t.Fatalf("expected floydwarshall-list to include proofs:\n%s", fwListOut)
	}

	// =========================================================================
	// PILLAR 2: Boruvka-Sollin Parallel MST Broadcast Forest (/servers + HostAgent)
	// =========================================================================
	bvBrkOut := runCLI("boruvka-partition-drill", "--org-id", org.OrgID, "--name", "split-fiber-brv-v44")
	var bvBrk domain.BoruvkaProofRecord
	if err := json.Unmarshal([]byte(bvBrkOut), &bvBrk); err != nil {
		t.Fatalf("unmarshal boruvka-partition-drill: %v\n%s", err, bvBrkOut)
	}
	if bvBrk.Verdict != "VIOLATED_DISCONNECTED_SPANNING_FOREST" || bvBrk.GateBroadcastSafe || !bvBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_DISCONNECTED_SPANNING_FOREST on HostAgent, got %+v", bvBrk)
	}

	bvWrnOut := runCLI("boruvka-bridge-drill", "--org-id", org.OrgID, "--name", "leaf-spof-bridge-brv-v44")
	var bvWrn domain.BoruvkaProofRecord
	if err := json.Unmarshal([]byte(bvWrnOut), &bvWrn); err != nil {
		t.Fatalf("unmarshal boruvka-bridge-drill: %v\n%s", err, bvWrnOut)
	}
	if bvWrn.Verdict != "WARN_MST_RECONNECT_SLACK_TIGHT" || !bvWrn.GateBroadcastSafe || !bvWrn.HostAgentVerified {
		t.Fatalf("expected WARN_MST_RECONNECT_SLACK_TIGHT on HostAgent, got %+v", bvWrn)
	}

	bvOKOut := runCLI("boruvka-synthesize", "--org-id", org.OrgID, "--name", "prod-8rack-biconn-brv-v44")
	var bvOK domain.BoruvkaProofRecord
	if err := json.Unmarshal([]byte(bvOKOut), &bvOK); err != nil {
		t.Fatalf("unmarshal boruvka-synthesize: %v\n%s", err, bvOKOut)
	}
	if bvOK.Verdict != "CERTIFIED_BORUVKA_MST_CUT_OPTIMAL" || !bvOK.GateBroadcastSafe || !bvOK.HostAgentVerified || !bvOK.CutOptimalityVerified {
		t.Fatalf("expected CERTIFIED_BORUVKA_MST_CUT_OPTIMAL on HostAgent, got %+v", bvOK)
	}
	bvListOut := runCLI("boruvka-list", "--org-id", org.OrgID)
	if !strings.Contains(bvListOut, bvOK.ProofID) || !strings.Contains(bvListOut, bvBrk.ProofID) {
		t.Fatalf("expected boruvka-list to include proofs:\n%s", bvListOut)
	}

	// =========================================================================
	// PILLAR 3: Sinkhorn-Knopp Entropic Optimal Transport (/deployments)
	// =========================================================================
	skBrkOut := runCLI("sinkhornknopp-hall-drill", "--org-id", org.OrgID, "--name", "sovereign-hall-void-skn-v44")
	var skBrk domain.SinkhornKnoppPlanRecord
	if err := json.Unmarshal([]byte(skBrkOut), &skBrk); err != nil {
		t.Fatalf("unmarshal sinkhornknopp-hall-drill: %v\n%s", err, skBrkOut)
	}
	if skBrk.Verdict != "VIOLATED_SINKHORN_SUPPORT_INFEASIBLE" || skBrk.GateBalanced {
		t.Fatalf("expected VIOLATED_SINKHORN_SUPPORT_INFEASIBLE, got %+v", skBrk)
	}

	skWrnOut := runCLI("sinkhornknopp-spill-drill", "--org-id", org.OrgID, "--name", "drained-iad-spill-skn-v44")
	var skWrn domain.SinkhornKnoppPlanRecord
	if err := json.Unmarshal([]byte(skWrnOut), &skWrn); err != nil {
		t.Fatalf("unmarshal sinkhornknopp-spill-drill: %v\n%s", err, skWrnOut)
	}
	if skWrn.Verdict != "WARN_TRANSPORT_COST_NEAR_CAP" || !skWrn.GateBalanced {
		t.Fatalf("expected WARN_TRANSPORT_COST_NEAR_CAP, got %+v", skWrn)
	}

	skOKOut := runCLI("sinkhornknopp-balance", "--org-id", org.OrgID, "--name", "prod-4x4-bregman-skn-v44")
	var skOK domain.SinkhornKnoppPlanRecord
	if err := json.Unmarshal([]byte(skOKOut), &skOK); err != nil {
		t.Fatalf("unmarshal sinkhornknopp-balance: %v\n%s", err, skOKOut)
	}
	if skOK.Verdict != "CERTIFIED_SINKHORN_MARGINALS_BALANCED" || !skOK.GateBalanced || !skOK.EntropicDualityVerified {
		t.Fatalf("expected CERTIFIED_SINKHORN_MARGINALS_BALANCED, got %+v", skOK)
	}
	skListOut := runCLI("sinkhornknopp-list", "--org-id", org.OrgID)
	if !strings.Contains(skListOut, skOK.PlanID) || !strings.Contains(skListOut, skBrk.PlanID) {
		t.Fatalf("expected sinkhornknopp-list to include plans:\n%s", skListOut)
	}

	// =========================================================================
	// PILLAR 4: Gomory-Chvatal Cutting-Plane Integer Quota Solver (/billing)
	// =========================================================================
	gmBrkOut := runCLI("gomorycut-empty-drill", "--org-id", org.OrgID, "--name", "parity-lattice-void-gmc-v44")
	var gmBrk domain.GomoryCutPlanRecord
	if err := json.Unmarshal([]byte(gmBrkOut), &gmBrk); err != nil {
		t.Fatalf("unmarshal gomorycut-empty-drill: %v\n%s", err, gmBrkOut)
	}
	if gmBrk.Verdict != "VIOLATED_INTEGER_HULL_EMPTY" || gmBrk.GateIntegralSolvent || !gmBrk.IntegerHullEmptyCertified {
		t.Fatalf("expected VIOLATED_INTEGER_HULL_EMPTY, got %+v", gmBrk)
	}

	gmWrnOut := runCLI("gomorycut-gap-drill", "--org-id", org.OrgID, "--name", "chunky-pack-jump-gmc-v44")
	var gmWrn domain.GomoryCutPlanRecord
	if err := json.Unmarshal([]byte(gmWrnOut), &gmWrn); err != nil {
		t.Fatalf("unmarshal gomorycut-gap-drill: %v\n%s", err, gmWrnOut)
	}
	if gmWrn.Verdict != "WARN_INTEGRALITY_GAP_ELEVATED" || !gmWrn.GateIntegralSolvent {
		t.Fatalf("expected WARN_INTEGRALITY_GAP_ELEVATED, got %+v", gmWrn)
	}

	gmOKOut := runCLI("gomorycut-solve", "--org-id", org.OrgID, "--name", "prod-4sku-integral-gmc-v44")
	var gmOK domain.GomoryCutPlanRecord
	if err := json.Unmarshal([]byte(gmOKOut), &gmOK); err != nil {
		t.Fatalf("unmarshal gomorycut-solve: %v\n%s", err, gmOKOut)
	}
	if gmOK.Verdict != "CERTIFIED_GOMORY_INTEGRAL_OPTIMUM" || !gmOK.GateIntegralSolvent || !gmOK.IntegralityCertified {
		t.Fatalf("expected CERTIFIED_GOMORY_INTEGRAL_OPTIMUM, got %+v", gmOK)
	}
	gmListOut := runCLI("gomorycut-list", "--org-id", org.OrgID)
	if !strings.Contains(gmListOut, gmOK.PlanID) || !strings.Contains(gmListOut, gmBrk.PlanID) {
		t.Fatalf("expected gomorycut-list to include plans:\n%s", gmListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V44 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave40#FloydBoruvkaSinkhornGomory!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave40-dr-restored"), snapBytes, "Wave40#FloydBoruvkaSinkhornGomory!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableFloydWarshallProofs,
		domain.TableBoruvkaProofs,
		domain.TableSinkhornKnoppPlans,
		domain.TableGomoryCutPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 40 Migration v44 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave40-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Boruvka + HostAgent RPC + progress-ring + progress bars + closed details + text-box trim
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("boruvka-forest-section")
	bvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('boruvka-forest-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length > 0 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const h2 = sec?.querySelector('.card-header h2');
		const p = sec?.querySelector('.card-body > p');
		const textWrapOK = Boolean(h2 && p && getComputedStyle(h2).textWrap === 'balance' && getComputedStyle(p).textWrap === 'pretty');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BORUVKA_MST_CUT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_MST_RECONNECT_SLACK_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_DISCONNECTED_SPANNING_FOREST'),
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
		if !strings.Contains(bvUI, want) {
			t.Fatalf("missing %s in Boruvka UI check on /servers: %s", want, bvUI)
		}
	}
	saveShot("after-wave40-servers-boruvka-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers boruvka")

	// 2. /networking: FloydWarshall + anchor-positioned tablist + HostAgent RPC + hidden="until-found"
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("floydwarshall-closure-section")
	fwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('floydwarshall-closure-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('fwk-tab-ecc-0');
		const tab1 = document.getElementById('fwk-tab-trace-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_FLOYD_WARSHALL_ALL_PAIRS_METRIC'),
			hasWarn: sec?.innerText.includes('WARN_ALL_PAIRS_DIAMETER_NEAR_BUDGET'),
			hasBreach: sec?.innerText.includes('VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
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
		`"ringsOK":true`,
		`"hasAnchorTablist":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(fwUI, want) {
			t.Fatalf("missing %s in FloydWarshall UI check on /networking: %s", want, fwUI)
		}
	}
	saveShot("after-wave40-networking-floydwarshall-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking floydwarshall")

	// 3. /deployments: SinkhornKnopp + toggletip + sortable-table (--sort + aria-sort + role="status")
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("sinkhornknopp-balancer-section")
	skUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sinkhornknopp-balancer-section');
		const tipBtn = sec?.querySelector('button[interestfor="skn-tip"][popovertarget="skn-tip"]');
		const tipPop = document.getElementById('skn-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('skn-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('skn-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'descending';
		const latBtn = tbl?.querySelector('thead th[data-sort-label="Route Latency"] button[command="--sort"]');
		latBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SINKHORN_MARGINALS_BALANCED'),
			hasWarn: sec?.innerText.includes('WARN_TRANSPORT_COST_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINKHORN_SUPPORT_INFEASIBLE'),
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
		`"rowsCount":6`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(skUI, want) {
			t.Fatalf("missing %s in SinkhornKnopp UI check on /deployments: %s", want, skUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('skn-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('skn-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Route Latency',
			announced: statusTxt.includes('Sorted by Route Latency'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /deployments, got %s", afterSortCheck)
	}
	saveShot("after-wave40-deployments-sinkhornknopp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments sinkhornknopp")

	// 4. /billing: GomoryCut + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gomorycut-solver-section")
	gmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gomorycut-solver-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GOMORY_INTEGRAL_OPTIMUM'),
			hasWarn: sec?.innerText.includes('WARN_INTEGRALITY_GAP_ELEVATED'),
			hasBreach: sec?.innerText.includes('VIOLATED_INTEGER_HULL_EMPTY'),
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
		if !strings.Contains(gmUI, want) {
			t.Fatalf("missing %s in GomoryCut UI check on /billing: %s", want, gmUI)
		}
	}
	saveShot("after-wave40-billing-gomorycut-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gomorycut")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("boruvka-forest-section")
	saveShot("after-wave40-servers-boruvka-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers boruvka")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("floydwarshall-closure-section")
	saveShot("after-wave40-networking-floydwarshall-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking floydwarshall")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("sinkhornknopp-balancer-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#sinkhornknopp-balancer-section table.rf-w40-table-skn');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected SinkhornKnopp table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave40-deployments-sinkhornknopp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments sinkhornknopp")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gomorycut-solver-section")
	saveShot("after-wave40-billing-gomorycut-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gomorycut")

	cdp.assertZeroBrowserErrors(t)
}
