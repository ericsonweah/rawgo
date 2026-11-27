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

func TestWave35BranchBoundPontryaginSVGDAndViterbiHMM(t *testing.T) {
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
		"wave35-admin@firstprinciplelab.test",
		"BranchBound, Pontryagin, SVGD & Viterbi Architect",
		"FirstPrinciple#2026!",
		"First Principle MILP & Hamiltonian Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "bnb-pmp-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave35-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave35-cli")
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
	repoDir := filepath.Join(baseDir, "wave35-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave35-bnb-pontryagin-api", "fpl/wave35-bnb-pontryagin-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 35 BranchBound, Pontryagin, SVGD & Viterbi", "Land-Doig MILP, Hamiltonian TPBVP, RKHS SVGD & Viterbi HMM")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "bnb-pmp-edge-service",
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
		Name:             "Hamiltonian Production",
		Kind:             "production",
		Domain:           "wave35.hamiltonian.local",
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
	// PILLAR 1: Land-Doig Branch-and-Bound MILP Solver (/servers + HostAgent)
	// =========================================================================
	bbInfOut := runCLI("branchbound-infeasible-drill", "--org-id", org.OrgID, "--name", "pigeonhole-4on3-bnb-v39")
	var bbInf domain.BranchBoundPlanRecord
	if err := json.Unmarshal([]byte(bbInfOut), &bbInf); err != nil {
		t.Fatalf("unmarshal branchbound-infeasible-drill: %v\n%s", err, bbInfOut)
	}
	if bbInf.Verdict != "INFEASIBLE_MILP_PLACEMENT_CONFLICT" || bbInf.GateSafe || !bbInf.HostAgentVerified || bbInf.FeasibleIntegerFound {
		t.Fatalf("expected INFEASIBLE_MILP_PLACEMENT_CONFLICT on HostAgent, got %+v", bbInf)
	}

	bbSymOut := runCLI("branchbound-symmetry-drill", "--org-id", org.OrgID, "--name", "symmetric-128of140-bnb-v39")
	var bbSym domain.BranchBoundPlanRecord
	if err := json.Unmarshal([]byte(bbSymOut), &bbSym); err != nil {
		t.Fatalf("unmarshal branchbound-symmetry-drill: %v\n%s", err, bbSymOut)
	}
	if bbSym.Verdict != "WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET" || !bbSym.GateSafe || !bbSym.HostAgentVerified {
		t.Fatalf("expected WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET on HostAgent, got %+v", bbSym)
	}

	bbOKOut := runCLI("branchbound-solve", "--org-id", org.OrgID, "--name", "prod-zerogap-numa-bnb-v39")
	var bbOK domain.BranchBoundPlanRecord
	if err := json.Unmarshal([]byte(bbOKOut), &bbOK); err != nil {
		t.Fatalf("unmarshal branchbound-solve: %v\n%s", err, bbOKOut)
	}
	if bbOK.Verdict != "CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL" || !bbOK.GateSafe || !bbOK.HostAgentVerified || !bbOK.ZeroOptimalityGapVerified {
		t.Fatalf("expected CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL on HostAgent, got %+v", bbOK)
	}
	bbListOut := runCLI("branchbound-list", "--org-id", org.OrgID)
	if !strings.Contains(bbListOut, bbOK.PlanID) || !strings.Contains(bbListOut, bbInf.PlanID) {
		t.Fatalf("expected branchbound-list to include plans:\n%s", bbListOut)
	}

	// =========================================================================
	// PILLAR 2: Pontryagin Maximum Principle TPBVP (/deployments + HostAgent)
	// =========================================================================
	pmBrkOut := runCLI("pontryagin-breach-drill", "--org-id", org.OrgID, "--name", "flashcrowd-195rps-pmp-v39")
	var pmBrk domain.PontryaginProofRecord
	if err := json.Unmarshal([]byte(pmBrkOut), &pmBrk); err != nil {
		t.Fatalf("unmarshal pontryagin-breach-drill: %v\n%s", err, pmBrkOut)
	}
	if pmBrk.Verdict != "VIOLATED_PONTRYAGIN_QUEUE_SLA_CEILING" || pmBrk.GateSafe || !pmBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_PONTRYAGIN_QUEUE_SLA_CEILING on HostAgent, got %+v", pmBrk)
	}

	pmClpOut := runCLI("pontryagin-clamp-drill", "--org-id", org.OrgID, "--name", "slew-clamp-arc-pmp-v39")
	var pmClp domain.PontryaginProofRecord
	if err := json.Unmarshal([]byte(pmClpOut), &pmClp); err != nil {
		t.Fatalf("unmarshal pontryagin-clamp-drill: %v\n%s", err, pmClpOut)
	}
	if pmClp.Verdict != "WARN_PONTRYAGIN_ACTUATOR_SATURATION_ARC" || !pmClp.GateSafe || !pmClp.HostAgentVerified {
		t.Fatalf("expected WARN_PONTRYAGIN_ACTUATOR_SATURATION_ARC on HostAgent, got %+v", pmClp)
	}

	pmOKOut := runCLI("pontryagin-synthesize", "--org-id", org.OrgID, "--name", "prod-prewarm-tpbvp-pmp-v39")
	var pmOK domain.PontryaginProofRecord
	if err := json.Unmarshal([]byte(pmOKOut), &pmOK); err != nil {
		t.Fatalf("unmarshal pontryagin-synthesize: %v\n%s", err, pmOKOut)
	}
	if pmOK.Verdict != "CERTIFIED_PONTRYAGIN_HAMILTONIAN_OPTIMAL" || !pmOK.GateSafe || !pmOK.HostAgentVerified || !pmOK.PontryaginMinimumVerified {
		t.Fatalf("expected CERTIFIED_PONTRYAGIN_HAMILTONIAN_OPTIMAL on HostAgent, got %+v", pmOK)
	}
	pmListOut := runCLI("pontryagin-list", "--org-id", org.OrgID)
	if !strings.Contains(pmListOut, pmOK.ProofID) || !strings.Contains(pmListOut, pmBrk.ProofID) {
		t.Fatalf("expected pontryagin-list to include proofs:\n%s", pmListOut)
	}

	// =========================================================================
	// PILLAR 3: Stein Variational Gradient Descent Posterior (/billing)
	// =========================================================================
	svBrkOut := runCLI("svgd-breach-drill", "--org-id", org.OrgID, "--name", "contagion-scarcity-svg-v39")
	var svBrk domain.SteinVariationalPlanRecord
	if err := json.Unmarshal([]byte(svBrkOut), &svBrk); err != nil {
		t.Fatalf("unmarshal svgd-breach-drill: %v\n%s", err, svBrkOut)
	}
	if svBrk.Verdict != "VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH" || svBrk.GateStable {
		t.Fatalf("expected VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH, got %+v", svBrk)
	}

	svBimOut := runCLI("svgd-bimodal-drill", "--org-id", org.OrgID, "--name", "bimodal-squeeze-svg-v39")
	var svBim domain.SteinVariationalPlanRecord
	if err := json.Unmarshal([]byte(svBimOut), &svBim); err != nil {
		t.Fatalf("unmarshal svgd-bimodal-drill: %v\n%s", err, svBimOut)
	}
	if svBim.Verdict != "WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP" || !svBim.GateStable {
		t.Fatalf("expected WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP, got %+v", svBim)
	}

	svOKOut := runCLI("svgd-infer", "--org-id", org.OrgID, "--name", "prod-rkhs-32pt-svg-v39")
	var svOK domain.SteinVariationalPlanRecord
	if err := json.Unmarshal([]byte(svOKOut), &svOK); err != nil {
		t.Fatalf("unmarshal svgd-infer: %v\n%s", err, svOKOut)
	}
	if svOK.Verdict != "CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE" || !svOK.GateStable || !svOK.SteinDiscrepancyConverged {
		t.Fatalf("expected CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE, got %+v", svOK)
	}
	svListOut := runCLI("svgd-list", "--org-id", org.OrgID)
	if !strings.Contains(svListOut, svOK.PlanID) || !strings.Contains(svListOut, svBrk.PlanID) {
		t.Fatalf("expected svgd-list to include plans:\n%s", svListOut)
	}

	// =========================================================================
	// PILLAR 4: Viterbi Max-Sum HMM & Forward-Backward Decoder (/observability)
	// =========================================================================
	vhBrkOut := runCLI("viterbi-brownout-drill", "--org-id", org.OrgID, "--name", "cascade-brownout-vhm-v39")
	var vhBrk domain.ViterbiHMMScanRecord
	if err := json.Unmarshal([]byte(vhBrkOut), &vhBrk); err != nil {
		t.Fatalf("unmarshal viterbi-brownout-drill: %v\n%s", err, vhBrkOut)
	}
	if vhBrk.Verdict != "VIOLATED_VITERBI_CASCADING_BROWNOUT" || vhBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_VITERBI_CASCADING_BROWNOUT, got %+v", vhBrk)
	}

	vhDrfOut := runCLI("viterbi-drift-drill", "--org-id", org.OrgID, "--name", "gc-io-precursor-vhm-v39")
	var vhDrf domain.ViterbiHMMScanRecord
	if err := json.Unmarshal([]byte(vhDrfOut), &vhDrf); err != nil {
		t.Fatalf("unmarshal viterbi-drift-drill: %v\n%s", err, vhDrfOut)
	}
	if vhDrf.Verdict != "WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT" || !vhDrf.GateHealthy {
		t.Fatalf("expected WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT, got %+v", vhDrf)
	}

	vhOKOut := runCLI("viterbi-decode", "--org-id", org.OrgID, "--name", "prod-jitter-filtered-vhm-v39")
	var vhOK domain.ViterbiHMMScanRecord
	if err := json.Unmarshal([]byte(vhOKOut), &vhOK); err != nil {
		t.Fatalf("unmarshal viterbi-decode: %v\n%s", err, vhOKOut)
	}
	if vhOK.Verdict != "CERTIFIED_VITERBI_REGIME_NOMINAL" || !vhOK.GateHealthy || !vhOK.NormalizationExactVerified {
		t.Fatalf("expected CERTIFIED_VITERBI_REGIME_NOMINAL, got %+v", vhOK)
	}
	vhListOut := runCLI("viterbi-list", "--org-id", org.OrgID)
	if !strings.Contains(vhListOut, vhOK.ScanID) || !strings.Contains(vhListOut, vhBrk.ScanID) {
		t.Fatalf("expected viterbi-list to include scans:\n%s", vhListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V39 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave35#BranchPontrySVGDViterbi!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave35-dr-restored"), snapBytes, "Wave35#BranchPontrySVGDViterbi!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBranchBoundPlans,
		domain.TablePontryaginProofs,
		domain.TableSteinVariationalPlans,
		domain.TableViterbiHMMScans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 35 Migration v39 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave35-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: BranchBound + progress-ring + progress bars + details accordion + copy-button
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("branchbound-milp-section")
	bbUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('branchbound-milp-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 9 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const copyBtns = sec ? [...sec.querySelectorAll('button.rf-w29-copy-btn[command="--copy"]')] : [];
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET'),
			hasInfeasible: sec?.innerText.includes('INFEASIBLE_MILP_PLACEMENT_CONFLICT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			barsOK,
			noHeadingInSummary,
			copyCount: copyBtns.length,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasInfeasible":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"noHeadingInSummary":true`,
		`"copyCount":3`,
	} {
		if !strings.Contains(bbUI, want) {
			t.Fatalf("missing %s in BranchBound UI check on /servers: %s", want, bbUI)
		}
	}
	saveShot("after-wave35-servers-branchbound-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers branchbound")

	// 2. /deployments: Pontryagin TPBVP + progress + tabs + copy-button
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pontryagin-autoscaler-section")
	pmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('pontryagin-autoscaler-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 3 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const tab0 = document.getElementById('pmp-tab-traj-0');
		const tab1 = document.getElementById('pmp-tab-adj-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PONTRYAGIN_HAMILTONIAN_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_PONTRYAGIN_ACTUATOR_SATURATION_ARC'),
			hasBreach: sec?.innerText.includes('VIOLATED_PONTRYAGIN_QUEUE_SLA_CEILING'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			barsOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"barsOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(pmUI, want) {
			t.Fatalf("missing %s in Pontryagin UI check on /deployments: %s", want, pmUI)
		}
	}
	saveShot("after-wave35-deployments-pontryagin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments pontryagin")

	// 3. /billing: Stein Variational SVGD + progress-ring + progress + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("steinvariational-posterior-section")
	svUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('steinvariational-posterior-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 6 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH'),
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(svUI, want) {
			t.Fatalf("missing %s in SteinVariational UI check on /billing: %s", want, svUI)
		}
	}
	saveShot("after-wave35-billing-steinvariational-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing steinvariational")

	// 4. /observability: Viterbi HMM + sortable-table (--sort + aria-sort + role="status" + moveBefore) + responsive-table + toggletip
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("viterbihmm-decoder-section")
	vhUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('viterbihmm-decoder-section');
		const tipBtn = sec?.querySelector('button[interestfor="vhm-tip"][popovertarget="vhm-tip"]');
		const tipPop = document.getElementById('vhm-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('vhm-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('vhm-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const riskBtn = tbl?.querySelector('thead th[data-sort-label="Degradation Risk"] button[command="--sort"]');
		riskBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_VITERBI_REGIME_NOMINAL'),
			hasDrift: sec?.innerText.includes('WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT'),
			hasBrownout: sec?.innerText.includes('VIOLATED_VITERBI_CASCADING_BROWNOUT'),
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
		`"hasDrift":true`,
		`"hasBrownout":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":8`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(vhUI, want) {
			t.Fatalf("missing %s in ViterbiHMM UI check on /observability: %s", want, vhUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('vhm-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('vhm-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Degradation Risk',
			announced: statusTxt.includes('Sorted by Degradation Risk'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement, got %s", afterSortCheck)
	}
	saveShot("after-wave35-observability-viterbihmm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability viterbihmm")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("branchbound-milp-section")
	saveShot("after-wave35-servers-branchbound-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers branchbound")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("pontryagin-autoscaler-section")
	saveShot("after-wave35-deployments-pontryagin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments pontryagin")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("steinvariational-posterior-section")
	saveShot("after-wave35-billing-steinvariational-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing steinvariational")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("viterbihmm-decoder-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#viterbihmm-decoder-section table.rf-w35-table-vhm');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Viterbi HMM table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave35-observability-viterbihmm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability viterbihmm")

	cdp.assertZeroBrowserErrors(t)
}
