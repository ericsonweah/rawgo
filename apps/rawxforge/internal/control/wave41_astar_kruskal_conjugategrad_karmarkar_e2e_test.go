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

func TestWave41AStarKruskalConjugateGradAndKarmarkar(t *testing.T) {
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
		"wave41-admin@firstprinciplelab.test",
		"AStar, Kruskal, Krylov PCG & Karmarkar Architect",
		"FirstPrinciple#2026!",
		"First Principle Matroids & Krylov Barrier Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "astar-kruskal-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave41-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave41-cli")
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
	repoDir := filepath.Join(baseDir, "wave41-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave41-matroid-krylov-api", "fpl/wave41-matroid-krylov-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 41 A*, Kruskal, Krylov PCG & Karmarkar", "Admissible Failover, Graphic Matroids, Krylov Subspaces & Central Paths")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "matroid-krylov-edge-service",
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
		Name:             "Matroid Krylov Production",
		Kind:             "production",
		Domain:           "wave41.matroid.local",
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
	// PILLAR 1: A* Consistent-Heuristic Failover Planner (/networking + HostAgent)
	// =========================================================================
	asBrkOut := runCLI("astar-inconsistent-drill", "--org-id", org.OrgID, "--name", "stale-overest-ast-v45")
	var asBrk domain.AStarProofRecord
	if err := json.Unmarshal([]byte(asBrkOut), &asBrk); err != nil {
		t.Fatalf("unmarshal astar-inconsistent-drill: %v\n%s", err, asBrkOut)
	}
	if asBrk.Verdict != "VIOLATED_INCONSISTENT_HEURISTIC_OR_SLA" || asBrk.GateOptimal || !asBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_INCONSISTENT_HEURISTIC_OR_SLA on HostAgent, got %+v", asBrk)
	}

	asWrnOut := runCLI("astar-graze-drill", "--org-id", org.OrgID, "--name", "sea-nrt-495ms-ast-v45")
	var asWrn domain.AStarProofRecord
	if err := json.Unmarshal([]byte(asWrnOut), &asWrn); err != nil {
		t.Fatalf("unmarshal astar-graze-drill: %v\n%s", err, asWrnOut)
	}
	if asWrn.Verdict != "WARN_ASTAR_FRONTIER_NEAR_BUDGET" || !asWrn.GateOptimal || !asWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ASTAR_FRONTIER_NEAR_BUDGET on HostAgent, got %+v", asWrn)
	}

	asOKOut := runCLI("astar-plan", "--org-id", org.OrgID, "--name", "prod-8pop-geodesic-ast-v45")
	var asOK domain.AStarProofRecord
	if err := json.Unmarshal([]byte(asOKOut), &asOK); err != nil {
		t.Fatalf("unmarshal astar-plan: %v\n%s", err, asOKOut)
	}
	if asOK.Verdict != "CERTIFIED_ASTAR_ADMISSIBLE_OPTIMAL" || !asOK.GateOptimal || !asOK.HostAgentVerified || !asOK.ConsistencyVerified {
		t.Fatalf("expected CERTIFIED_ASTAR_ADMISSIBLE_OPTIMAL on HostAgent, got %+v", asOK)
	}
	asListOut := runCLI("astar-list", "--org-id", org.OrgID)
	if !strings.Contains(asListOut, asOK.ProofID) || !strings.Contains(asListOut, asBrk.ProofID) {
		t.Fatalf("expected astar-list to include proofs:\n%s", asListOut)
	}

	// =========================================================================
	// PILLAR 2: Kruskal Graphic-Matroid Basis Certifier (/servers + HostAgent)
	// =========================================================================
	krBrkOut := runCLI("kruskal-split-drill", "--org-id", org.OrgID, "--name", "split-quorum-rank5-krk-v45")
	var krBrk domain.KruskalProofRecord
	if err := json.Unmarshal([]byte(krBrkOut), &krBrk); err != nil {
		t.Fatalf("unmarshal kruskal-split-drill: %v\n%s", err, krBrkOut)
	}
	if krBrk.Verdict != "VIOLATED_MATROID_RANK_DEFICIENT" || krBrk.GateMatroidSafe || !krBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_MATROID_RANK_DEFICIENT on HostAgent, got %+v", krBrk)
	}

	krWrnOut := runCLI("kruskal-sparse-drill", "--org-id", org.OrgID, "--name", "sparse-beta2-krk-v45")
	var krWrn domain.KruskalProofRecord
	if err := json.Unmarshal([]byte(krWrnOut), &krWrn); err != nil {
		t.Fatalf("unmarshal kruskal-sparse-drill: %v\n%s", err, krWrnOut)
	}
	if krWrn.Verdict != "WARN_CYCLE_RANK_REDUNDANCY_LOW" || !krWrn.GateMatroidSafe || !krWrn.HostAgentVerified {
		t.Fatalf("expected WARN_CYCLE_RANK_REDUNDANCY_LOW on HostAgent, got %+v", krWrn)
	}

	krOKOut := runCLI("kruskal-certify", "--org-id", org.OrgID, "--name", "prod-7nvme-matroid-krk-v45")
	var krOK domain.KruskalProofRecord
	if err := json.Unmarshal([]byte(krOKOut), &krOK); err != nil {
		t.Fatalf("unmarshal kruskal-certify: %v\n%s", err, krOKOut)
	}
	if krOK.Verdict != "CERTIFIED_KRUSKAL_MATROID_BASIS_OPTIMAL" || !krOK.GateMatroidSafe || !krOK.HostAgentVerified || !krOK.MatroidExchangeVerified {
		t.Fatalf("expected CERTIFIED_KRUSKAL_MATROID_BASIS_OPTIMAL on HostAgent, got %+v", krOK)
	}
	krListOut := runCLI("kruskal-list", "--org-id", org.OrgID)
	if !strings.Contains(krListOut, krOK.ProofID) || !strings.Contains(krListOut, krBrk.ProofID) {
		t.Fatalf("expected kruskal-list to include proofs:\n%s", krListOut)
	}

	// =========================================================================
	// PILLAR 3: Hestenes-Stiefel PCG Krylov Solver (/observability)
	// =========================================================================
	cgBrkOut := runCLI("pcg-indefinite-drill", "--org-id", org.OrgID, "--name", "retry-indefinite-pcg-v45")
	var cgBrk domain.ConjugateGradScanRecord
	if err := json.Unmarshal([]byte(cgBrkOut), &cgBrk); err != nil {
		t.Fatalf("unmarshal pcg-indefinite-drill: %v\n%s", err, cgBrkOut)
	}
	if cgBrk.Verdict != "VIOLATED_NON_SPD_CURVATURE_BREACH" || cgBrk.GateConverged {
		t.Fatalf("expected VIOLATED_NON_SPD_CURVATURE_BREACH, got %+v", cgBrk)
	}

	cgWrnOut := runCLI("pcg-stiff-drill", "--org-id", org.OrgID, "--name", "stiff-chain-kappa34-pcg-v45")
	var cgWrn domain.ConjugateGradScanRecord
	if err := json.Unmarshal([]byte(cgWrnOut), &cgWrn); err != nil {
		t.Fatalf("unmarshal pcg-stiff-drill: %v\n%s", err, cgWrnOut)
	}
	if cgWrn.Verdict != "WARN_CONDITION_NUMBER_ELEVATED" || !cgWrn.GateConverged {
		t.Fatalf("expected WARN_CONDITION_NUMBER_ELEVATED, got %+v", cgWrn)
	}

	cgOKOut := runCLI("pcg-solve", "--org-id", org.OrgID, "--name", "prod-6svc-krylov-pcg-v45")
	var cgOK domain.ConjugateGradScanRecord
	if err := json.Unmarshal([]byte(cgOKOut), &cgOK); err != nil {
		t.Fatalf("unmarshal pcg-solve: %v\n%s", err, cgOKOut)
	}
	if cgOK.Verdict != "CERTIFIED_PCG_KRYLOV_CONVERGED" || !cgOK.GateConverged || !cgOK.KrylovAConjugacyVerified {
		t.Fatalf("expected CERTIFIED_PCG_KRYLOV_CONVERGED, got %+v", cgOK)
	}
	cgListOut := runCLI("pcg-list", "--org-id", org.OrgID)
	if !strings.Contains(cgListOut, cgOK.ScanID) || !strings.Contains(cgListOut, cgBrk.ScanID) {
		t.Fatalf("expected pcg-list to include scans:\n%s", cgListOut)
	}

	// =========================================================================
	// PILLAR 4: Karmarkar-Nesterov Central-Path Barrier Allocator (/billing)
	// =========================================================================
	kmBrkOut := runCLI("karmarkar-infeasible-drill", "--org-id", org.OrgID, "--name", "surge-void-alpha-kmk-v45")
	var kmBrk domain.KarmarkarPlanRecord
	if err := json.Unmarshal([]byte(kmBrkOut), &kmBrk); err != nil {
		t.Fatalf("unmarshal karmarkar-infeasible-drill: %v\n%s", err, kmBrkOut)
	}
	if kmBrk.Verdict != "VIOLATED_PRIMAL_DUAL_INFEASIBLE" || kmBrk.GateCentralSafe || !kmBrk.PrimalInfeasibleCertified {
		t.Fatalf("expected VIOLATED_PRIMAL_DUAL_INFEASIBLE, got %+v", kmBrk)
	}

	kmWrnOut := runCLI("karmarkar-graze-drill", "--org-id", org.OrgID, "--name", "boundary-1047usd-kmk-v45")
	var kmWrn domain.KarmarkarPlanRecord
	if err := json.Unmarshal([]byte(kmWrnOut), &kmWrn); err != nil {
		t.Fatalf("unmarshal karmarkar-graze-drill: %v\n%s", err, kmWrnOut)
	}
	if kmWrn.Verdict != "WARN_BARRIER_SLACK_NEAR_BOUNDARY" || !kmWrn.GateCentralSafe {
		t.Fatalf("expected WARN_BARRIER_SLACK_NEAR_BOUNDARY, got %+v", kmWrn)
	}

	kmOKOut := runCLI("karmarkar-allocate", "--org-id", org.OrgID, "--name", "prod-4pool-barrier-kmk-v45")
	var kmOK domain.KarmarkarPlanRecord
	if err := json.Unmarshal([]byte(kmOKOut), &kmOK); err != nil {
		t.Fatalf("unmarshal karmarkar-allocate: %v\n%s", err, kmOKOut)
	}
	if kmOK.Verdict != "CERTIFIED_CENTRAL_PATH_ZERO_GAP" || !kmOK.GateCentralSafe || !kmOK.ZeroDualityGapVerified {
		t.Fatalf("expected CERTIFIED_CENTRAL_PATH_ZERO_GAP, got %+v", kmOK)
	}
	kmListOut := runCLI("karmarkar-list", "--org-id", org.OrgID)
	if !strings.Contains(kmListOut, kmOK.PlanID) || !strings.Contains(kmListOut, kmBrk.PlanID) {
		t.Fatalf("expected karmarkar-list to include plans:\n%s", kmListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V45 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave41#AStarKruskalPCGKarmarkar!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave41-dr-restored"), snapBytes, "Wave41#AStarKruskalPCGKarmarkar!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableAStarProofs,
		domain.TableKruskalProofs,
		domain.TableConjugateGradScans,
		domain.TableKarmarkarPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 41 Migration v45 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave41-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Kruskal + content-visibility:auto keyboard reachability + HostAgent RPC + details
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	// Verify keyboard focus reachability across content-visibility:auto before manual scroll
	kbdReachOK := cdp.evalString(t, `(() => {
		const inp = document.getElementById('krk-name');
		if (!inp) return 'false';
		inp.focus();
		return String(document.activeElement === inp && getComputedStyle(document.getElementById('kruskal-matroid-section')).contentVisibility === 'auto');
	})()`)
	if kbdReachOK != "true" {
		t.Fatalf("expected content-visibility:auto section #kruskal-matroid-section to remain keyboard-reachable, got %s", kbdReachOK)
	}
	scrollSection("kruskal-matroid-section")
	krUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kruskal-matroid-section');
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
			hasCertified: sec?.innerText.includes('CERTIFIED_KRUSKAL_MATROID_BASIS_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_CYCLE_RANK_REDUNDANCY_LOW'),
			hasBreach: sec?.innerText.includes('VIOLATED_MATROID_RANK_DEFICIENT'),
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
		if !strings.Contains(krUI, want) {
			t.Fatalf("missing %s in Kruskal UI check on /servers: %s", want, krUI)
		}
	}
	saveShot("after-wave41-servers-kruskal-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers kruskal")

	// 2. /networking: AStar + anchor-positioned tablist + HostAgent RPC + hidden="until-found"
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("astar-failover-section")
	asUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('astar-failover-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('ast-tab-nodes-0');
		const tab1 = document.getElementById('ast-tab-audit-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ASTAR_ADMISSIBLE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ASTAR_FRONTIER_NEAR_BUDGET'),
			hasBreach: sec?.innerText.includes('VIOLATED_INCONSISTENT_HEURISTIC_OR_SLA'),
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
		if !strings.Contains(asUI, want) {
			t.Fatalf("missing %s in AStar UI check on /networking: %s", want, asUI)
		}
	}
	saveShot("after-wave41-networking-astar-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking astar")

	// 3. /observability: ConjugateGrad + toggletip + sortable-table (--sort + aria-sort + role="status")
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conjugategrad-krylov-section")
	cgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('conjugategrad-krylov-section');
		const tipBtn = sec?.querySelector('button[interestfor="pcg-tip"][popovertarget="pcg-tip"]');
		const tipPop = document.getElementById('pcg-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('pcg-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('pcg-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const prBtn = tbl?.querySelector('thead th[data-sort-label="Solved Pressure"] button[command="--sort"]');
		prBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PCG_KRYLOV_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_CONDITION_NUMBER_ELEVATED'),
			hasBreach: sec?.innerText.includes('VIOLATED_NON_SPD_CURVATURE_BREACH'),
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
		if !strings.Contains(cgUI, want) {
			t.Fatalf("missing %s in ConjugateGrad UI check on /observability: %s", want, cgUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('pcg-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('pcg-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Solved Pressure',
			announced: statusTxt.includes('Sorted by Solved Pressure'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /observability, got %s", afterSortCheck)
	}
	saveShot("after-wave41-observability-conjugategrad-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability conjugategrad")

	// 4. /billing: Karmarkar + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("karmarkar-barrier-section")
	kmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('karmarkar-barrier-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CENTRAL_PATH_ZERO_GAP'),
			hasWarn: sec?.innerText.includes('WARN_BARRIER_SLACK_NEAR_BOUNDARY'),
			hasBreach: sec?.innerText.includes('VIOLATED_PRIMAL_DUAL_INFEASIBLE'),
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
		if !strings.Contains(kmUI, want) {
			t.Fatalf("missing %s in Karmarkar UI check on /billing: %s", want, kmUI)
		}
	}
	saveShot("after-wave41-billing-karmarkar-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing karmarkar")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kruskal-matroid-section")
	saveShot("after-wave41-servers-kruskal-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers kruskal")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("astar-failover-section")
	saveShot("after-wave41-networking-astar-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking astar")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conjugategrad-krylov-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#conjugategrad-krylov-section table.rf-w41-table-pcg');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected ConjugateGrad table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave41-observability-conjugategrad-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability conjugategrad")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("karmarkar-barrier-section")
	saveShot("after-wave41-billing-karmarkar-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing karmarkar")

	cdp.assertZeroBrowserErrors(t)
}
