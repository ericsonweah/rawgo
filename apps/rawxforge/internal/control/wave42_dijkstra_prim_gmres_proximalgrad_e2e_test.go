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

func TestWave42DijkstraPrimGMRESAndProximalGrad(t *testing.T) {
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
		"wave42-admin@firstprinciplelab.test",
		"Dijkstra, Prim, GMRES & MFISTA Architect",
		"FirstPrinciple#2026!",
		"First Principle Arborescences & Arnoldi Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "dijkstra-prim-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave42-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave42-cli")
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
	repoDir := filepath.Join(baseDir, "wave42-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave42-arnoldi-fista-api", "fpl/wave42-arnoldi-fista-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 42 Dijkstra, Prim, GMRES & MFISTA", "Pairing-Heap Arborescences, Priority-Cut MST, Arnoldi Subspaces & Sparse FISTA")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "arnoldi-fista-edge-service",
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
		Name:             "Arnoldi FISTA Production",
		Kind:             "production",
		Domain:           "wave42.arnoldi.local",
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
	// PILLAR 1: Pairing-Heap Dijkstra Arborescence Certifier (/networking + HostAgent)
	// =========================================================================
	djBrkOut := runCLI("dijkstra-negative-drill", "--org-id", org.OrgID, "--name", "neg-rebate-part-djk-v46")
	var djBrk domain.DijkstraProofRecord
	if err := json.Unmarshal([]byte(djBrkOut), &djBrk); err != nil {
		t.Fatalf("unmarshal dijkstra-negative-drill: %v\n%s", err, djBrkOut)
	}
	if djBrk.Verdict != "VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE" || djBrk.GateArborescenceSafe || !djBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE on HostAgent, got %+v", djBrk)
	}

	djWrnOut := runCLI("dijkstra-graze-drill", "--org-id", org.OrgID, "--name", "transpac-86ms-djk-v46")
	var djWrn domain.DijkstraProofRecord
	if err := json.Unmarshal([]byte(djWrnOut), &djWrn); err != nil {
		t.Fatalf("unmarshal dijkstra-graze-drill: %v\n%s", err, djWrnOut)
	}
	if djWrn.Verdict != "WARN_ECCENTRICITY_NEAR_SLA_BUDGET" || !djWrn.GateArborescenceSafe || !djWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ECCENTRICITY_NEAR_SLA_BUDGET on HostAgent, got %+v", djWrn)
	}

	djOKOut := runCLI("dijkstra-certify", "--org-id", org.OrgID, "--name", "prod-8pop-pairing-djk-v46")
	var djOK domain.DijkstraProofRecord
	if err := json.Unmarshal([]byte(djOKOut), &djOK); err != nil {
		t.Fatalf("unmarshal dijkstra-certify: %v\n%s", err, djOKOut)
	}
	if djOK.Verdict != "CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL" || !djOK.GateArborescenceSafe || !djOK.HostAgentVerified || !djOK.DualFeasibilityVerified {
		t.Fatalf("expected CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL on HostAgent, got %+v", djOK)
	}
	djListOut := runCLI("dijkstra-list", "--org-id", org.OrgID)
	if !strings.Contains(djListOut, djOK.ProofID) || !strings.Contains(djListOut, djBrk.ProofID) {
		t.Fatalf("expected dijkstra-list to include proofs:\n%s", djListOut)
	}

	// =========================================================================
	// PILLAR 2: Prim-Jarnik Priority-Cut Broadcast MST (/servers + HostAgent)
	// =========================================================================
	pmBrkOut := runCLI("prim-partition-drill", "--org-id", org.OrgID, "--name", "severed-west-cut-prm-v46")
	var pmBrk domain.PrimProofRecord
	if err := json.Unmarshal([]byte(pmBrkOut), &pmBrk); err != nil {
		t.Fatalf("unmarshal prim-partition-drill: %v\n%s", err, pmBrkOut)
	}
	if pmBrk.Verdict != "VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH" || pmBrk.GateBroadcastSafe || !pmBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH on HostAgent, got %+v", pmBrk)
	}

	pmWrnOut := runCLI("prim-ceiling-drill", "--org-id", org.OrgID, "--name", "wan-76us-bneck-prm-v46")
	var pmWrn domain.PrimProofRecord
	if err := json.Unmarshal([]byte(pmWrnOut), &pmWrn); err != nil {
		t.Fatalf("unmarshal prim-ceiling-drill: %v\n%s", err, pmWrnOut)
	}
	if pmWrn.Verdict != "WARN_BOTTLENECK_NEAR_SLA_CEILING" || !pmWrn.GateBroadcastSafe || !pmWrn.HostAgentVerified {
		t.Fatalf("expected WARN_BOTTLENECK_NEAR_SLA_CEILING on HostAgent, got %+v", pmWrn)
	}

	pmOKOut := runCLI("prim-synthesize", "--org-id", org.OrgID, "--name", "prod-7nvme-prim-v46")
	var pmOK domain.PrimProofRecord
	if err := json.Unmarshal([]byte(pmOKOut), &pmOK); err != nil {
		t.Fatalf("unmarshal prim-synthesize: %v\n%s", err, pmOKOut)
	}
	if pmOK.Verdict != "CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL" || !pmOK.GateBroadcastSafe || !pmOK.HostAgentVerified || !pmOK.MinimaxBottleneckVerified {
		t.Fatalf("expected CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL on HostAgent, got %+v", pmOK)
	}
	pmListOut := runCLI("prim-list", "--org-id", org.OrgID)
	if !strings.Contains(pmListOut, pmOK.ProofID) || !strings.Contains(pmListOut, pmBrk.ProofID) {
		t.Fatalf("expected prim-list to include proofs:\n%s", pmListOut)
	}

	// =========================================================================
	// PILLAR 3: Restarted GMRES(m) Arnoldi-Givens Drift Solver (/observability)
	// =========================================================================
	gmBrkOut := runCLI("gmres-stagnate-drill", "--org-id", org.OrgID, "--name", "indefinite-storm-gmr-v46")
	var gmBrk domain.GMRESScanRecord
	if err := json.Unmarshal([]byte(gmBrkOut), &gmBrk); err != nil {
		t.Fatalf("unmarshal gmres-stagnate-drill: %v\n%s", err, gmBrkOut)
	}
	if gmBrk.Verdict != "VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR" || gmBrk.GateConverged {
		t.Fatalf("expected VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR, got %+v", gmBrk)
	}

	gmWrnOut := runCLI("gmres-restart-drill", "--org-id", org.OrgID, "--name", "convective-ring-m2-gmr-v46")
	var gmWrn domain.GMRESScanRecord
	if err := json.Unmarshal([]byte(gmWrnOut), &gmWrn); err != nil {
		t.Fatalf("unmarshal gmres-restart-drill: %v\n%s", err, gmWrnOut)
	}
	if gmWrn.Verdict != "WARN_RESTART_CYCLES_ELEVATED" || !gmWrn.GateConverged {
		t.Fatalf("expected WARN_RESTART_CYCLES_ELEVATED, got %+v", gmWrn)
	}

	gmOKOut := runCLI("gmres-solve", "--org-id", org.OrgID, "--name", "prod-6svc-arnoldi-gmr-v46")
	var gmOK domain.GMRESScanRecord
	if err := json.Unmarshal([]byte(gmOKOut), &gmOK); err != nil {
		t.Fatalf("unmarshal gmres-solve: %v\n%s", err, gmOKOut)
	}
	if gmOK.Verdict != "CERTIFIED_GMRES_ARNOLDI_CONVERGED" || !gmOK.GateConverged || !gmOK.ArnoldiOrthonormalityVerified {
		t.Fatalf("expected CERTIFIED_GMRES_ARNOLDI_CONVERGED, got %+v", gmOK)
	}
	gmListOut := runCLI("gmres-list", "--org-id", org.OrgID)
	if !strings.Contains(gmListOut, gmOK.ScanID) || !strings.Contains(gmListOut, gmBrk.ScanID) {
		t.Fatalf("expected gmres-list to include scans:\n%s", gmListOut)
	}

	// =========================================================================
	// PILLAR 4: Beck-Teboulle MFISTA l1-Sparse SKU Pruner (/billing)
	// =========================================================================
	pxBrkOut := runCLI("fista-breach-drill", "--org-id", org.OrgID, "--name", "surge-cap-breach-pxg-v46")
	var pxBrk domain.ProximalGradPlanRecord
	if err := json.Unmarshal([]byte(pxBrkOut), &pxBrk); err != nil {
		t.Fatalf("unmarshal fista-breach-drill: %v\n%s", err, pxBrkOut)
	}
	if pxBrk.Verdict != "VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE" || pxBrk.GateSparseSafe {
		t.Fatalf("expected VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE, got %+v", pxBrk)
	}

	pxWrnOut := runCLI("fista-dense-drill", "--org-id", org.OrgID, "--name", "weak-lambda-dense-pxg-v46")
	var pxWrn domain.ProximalGradPlanRecord
	if err := json.Unmarshal([]byte(pxWrnOut), &pxWrn); err != nil {
		t.Fatalf("unmarshal fista-dense-drill: %v\n%s", err, pxWrnOut)
	}
	if pxWrn.Verdict != "WARN_SPARSITY_PRUNING_MARGINAL" || !pxWrn.GateSparseSafe {
		t.Fatalf("expected WARN_SPARSITY_PRUNING_MARGINAL, got %+v", pxWrn)
	}

	pxOKOut := runCLI("fista-prune", "--org-id", org.OrgID, "--name", "prod-6sku-sparse-pxg-v46")
	var pxOK domain.ProximalGradPlanRecord
	if err := json.Unmarshal([]byte(pxOKOut), &pxOK); err != nil {
		t.Fatalf("unmarshal fista-prune: %v\n%s", err, pxOKOut)
	}
	if pxOK.Verdict != "CERTIFIED_FISTA_SPARSE_OPTIMAL" || !pxOK.GateSparseSafe || !pxOK.KKTSubgradientVerified || pxOK.PrunedZeroSKUs < 3 {
		t.Fatalf("expected CERTIFIED_FISTA_SPARSE_OPTIMAL, got %+v", pxOK)
	}
	pxListOut := runCLI("fista-list", "--org-id", org.OrgID)
	if !strings.Contains(pxListOut, pxOK.PlanID) || !strings.Contains(pxListOut, pxBrk.PlanID) {
		t.Fatalf("expected fista-list to include plans:\n%s", pxListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V46 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave42#DijkstraPrimGMRESFISTA!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave42-dr-restored"), snapBytes, "Wave42#DijkstraPrimGMRESFISTA!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableDijkstraProofs,
		domain.TablePrimProofs,
		domain.TableGMRESScans,
		domain.TableProximalGradPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 42 Migration v46 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave42-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Prim + content-visibility:auto keyboard reachability + HostAgent RPC + details
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	kbdReachOK := cdp.evalString(t, `(() => {
		const inp = document.getElementById('prm-name');
		if (!inp) return 'false';
		inp.focus();
		return String(document.activeElement === inp && getComputedStyle(document.getElementById('prim-broadcast-section')).contentVisibility === 'auto');
	})()`)
	if kbdReachOK != "true" {
		t.Fatalf("expected content-visibility:auto section #prim-broadcast-section to remain keyboard-reachable, got %s", kbdReachOK)
	}
	scrollSection("prim-broadcast-section")
	pmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('prim-broadcast-section');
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
			hasCertified: sec?.innerText.includes('CERTIFIED_PRIM_CUT_BOTTLENECK_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_BOTTLENECK_NEAR_SLA_CEILING'),
			hasBreach: sec?.innerText.includes('VIOLATED_DISCONNECTED_OR_BOTTLENECK_BREACH'),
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
		if !strings.Contains(pmUI, want) {
			t.Fatalf("missing %s in Prim UI check on /servers: %s", want, pmUI)
		}
	}
	saveShot("after-wave42-servers-prim-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers prim")

	// 2. /networking: Dijkstra + anchor-positioned tablist + HostAgent RPC + hidden="until-found"
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dijkstra-arborescence-section")
	djUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dijkstra-arborescence-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('djk-tab-pots-0');
		const tab1 = document.getElementById('djk-tab-dual-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ECCENTRICITY_NEAR_SLA_BUDGET'),
			hasBreach: sec?.innerText.includes('VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE'),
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
		if !strings.Contains(djUI, want) {
			t.Fatalf("missing %s in Dijkstra UI check on /networking: %s", want, djUI)
		}
	}
	saveShot("after-wave42-networking-dijkstra-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking dijkstra")

	// 3. /observability: GMRES + role="toolbar" focusgroup="toolbar wrap" + toggletip + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gmres-arnoldi-section")
	gmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gmres-arnoldi-section');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const resetBtn = bar?.querySelector('button[data-reset-form="gmr-form"]');
		const noPressedOnAction = resetBtn ? !resetBtn.hasAttribute('aria-pressed') : false;
		const warnBtn = bar?.querySelector('button[data-preset-value="convective_skew_multi_restart_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('gmr-preset')?.value === 'convective_skew_multi_restart_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const barAnnounced = (document.getElementById('gmr-toolbar-status')?.textContent || '').includes('convective_skew_multi_restart_warn');
		resetBtn?.click();
		const resetOK = document.getElementById('gmr-preset')?.value === 'certified_gmres_arnoldi_non_symmetric';

		const tipBtn = sec?.querySelector('button[interestfor="gmr-tip"][popovertarget="gmr-tip"]');
		const tipPop = document.getElementById('gmr-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';

		const tbl = document.getElementById('gmr-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('gmr-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const flwBtn = tbl?.querySelector('thead th[data-sort-label="Solved Flow"] button[command="--sort"]');
		flwBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GMRES_ARNOLDI_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_RESTART_CYCLES_ELEVATED'),
			hasBreach: sec?.innerText.includes('VIOLATED_ARNOLDI_STAGNATION_OR_SINGULAR'),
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
		if !strings.Contains(gmUI, want) {
			t.Fatalf("missing %s in GMRES UI check on /observability: %s", want, gmUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('gmr-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('gmr-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Solved Flow',
			announced: statusTxt.includes('Sorted by Solved Flow'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /observability, got %s", afterSortCheck)
	}
	saveShot("after-wave42-observability-gmres-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability gmres")

	// 4. /billing: ProximalGrad + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("proximalgrad-fista-section")
	pxUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('proximalgrad-fista-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 18 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_FISTA_SPARSE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SPARSITY_PRUNING_MARGINAL'),
			hasBreach: sec?.innerText.includes('VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE'),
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
		if !strings.Contains(pxUI, want) {
			t.Fatalf("missing %s in ProximalGrad UI check on /billing: %s", want, pxUI)
		}
	}
	saveShot("after-wave42-billing-proximalgrad-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing proximalgrad")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("prim-broadcast-section")
	saveShot("after-wave42-servers-prim-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers prim")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dijkstra-arborescence-section")
	saveShot("after-wave42-networking-dijkstra-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking dijkstra")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gmres-arnoldi-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#gmres-arnoldi-section table.rf-w42-table-gmr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected GMRES table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave42-observability-gmres-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability gmres")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("proximalgrad-fista-section")
	saveShot("after-wave42-billing-proximalgrad-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing proximalgrad")

	cdp.assertZeroBrowserErrors(t)
}
