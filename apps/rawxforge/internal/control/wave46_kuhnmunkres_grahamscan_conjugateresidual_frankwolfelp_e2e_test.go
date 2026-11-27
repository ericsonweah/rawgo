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

func TestWave46KuhnMunkresGrahamScanConjugateResidualAndFrankWolfeLP(t *testing.T) {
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
		"wave46-admin@firstprinciplelab.test",
		"Kuhn-Munkres, Graham Scan, CR & Frank-Wolfe Architect",
		"FirstPrinciple#2026!",
		"First Principle Schema v50 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "kmk-graham-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave46-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave46-cli")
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
	repoDir := filepath.Join(baseDir, "wave46-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave46-kmk-graham-api", "fpl/wave46-kmk-graham-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 46 Kuhn-Munkres, Graham Scan, CR & Frank-Wolfe", "Primal-Dual Bijection, CCW Pareto Hull, Conjugate Residual & Frank-Wolfe LMO")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "kmk-graham-edge-service",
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
		Name:             "Kuhn-Munkres Graham Production",
		Kind:             "production",
		Domain:           "wave46.kmk.local",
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
	// PILLAR 1: Kuhn-Munkres O(n^3) Primal-Dual Assignment (/servers + HostAgent)
	// =========================================================================
	kmBrkOut := runCLI("kuhnmunkres-forbidden-drill", "--org-id", org.OrgID, "--name", "forb-gpu-slot0-kmk-v50")
	var kmBrk domain.KuhnMunkresProofRecord
	if err := json.Unmarshal([]byte(kmBrkOut), &kmBrk); err != nil {
		t.Fatalf("unmarshal kuhnmunkres-forbidden-drill: %v\n%s", err, kmBrkOut)
	}
	if kmBrk.Verdict != "VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH" || kmBrk.GateKuhnMunkresSafe || !kmBrk.HostAgentVerified || kmBrk.ForbiddenPairsAssigned < 1 {
		t.Fatalf("expected VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH on HostAgent, got %+v", kmBrk)
	}

	kmWrnOut := runCLI("kuhnmunkres-degenerate-drill", "--org-id", org.OrgID, "--name", "degen-tie-56ms-kmk-v50")
	var kmWrn domain.KuhnMunkresProofRecord
	if err := json.Unmarshal([]byte(kmWrnOut), &kmWrn); err != nil {
		t.Fatalf("unmarshal kuhnmunkres-degenerate-drill: %v\n%s", err, kmWrnOut)
	}
	if kmWrn.Verdict != "WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT" || !kmWrn.GateKuhnMunkresSafe || !kmWrn.HostAgentVerified {
		t.Fatalf("expected WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT on HostAgent, got %+v", kmWrn)
	}

	kmOKOut := runCLI("kuhnmunkres-certify", "--org-id", org.OrgID, "--name", "prod-6x6-numa-kmk-v50")
	var kmOK domain.KuhnMunkresProofRecord
	if err := json.Unmarshal([]byte(kmOKOut), &kmOK); err != nil {
		t.Fatalf("unmarshal kuhnmunkres-certify: %v\n%s", err, kmOKOut)
	}
	if kmOK.Verdict != "CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL" || !kmOK.GateKuhnMunkresSafe || !kmOK.HostAgentVerified || !kmOK.StrongDualityVerified {
		t.Fatalf("expected CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL on HostAgent, got %+v", kmOK)
	}
	kmListOut := runCLI("kuhnmunkres-list", "--org-id", org.OrgID)
	if !strings.Contains(kmListOut, kmOK.ProofID) || !strings.Contains(kmListOut, kmBrk.ProofID) {
		t.Fatalf("expected kuhnmunkres-list to include proofs:\n%s", kmListOut)
	}

	// =========================================================================
	// PILLAR 2: Graham Scan Polar-Angle Convex Hull & Pareto (/networking + HostAgent)
	// =========================================================================
	gsBrkOut := runCLI("grahamscan-degenerate-drill", "--org-id", org.OrgID, "--name", "deg-collinear-ray-grs-v50")
	var gsBrk domain.GrahamScanProofRecord
	if err := json.Unmarshal([]byte(gsBrkOut), &gsBrk); err != nil {
		t.Fatalf("unmarshal grahamscan-degenerate-drill: %v\n%s", err, gsBrkOut)
	}
	if gsBrk.Verdict != "VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH" || gsBrk.GateGrahamHullSafe || !gsBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH on HostAgent, got %+v", gsBrk)
	}

	gsWrnOut := runCLI("grahamscan-collinear-drill", "--org-id", org.OrgID, "--name", "collinear-32ms-tight-grs-v50")
	var gsWrn domain.GrahamScanProofRecord
	if err := json.Unmarshal([]byte(gsWrnOut), &gsWrn); err != nil {
		t.Fatalf("unmarshal grahamscan-collinear-drill: %v\n%s", err, gsWrnOut)
	}
	if gsWrn.Verdict != "WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT" || !gsWrn.GateGrahamHullSafe || !gsWrn.HostAgentVerified {
		t.Fatalf("expected WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT on HostAgent, got %+v", gsWrn)
	}

	gsOKOut := runCLI("grahamscan-certify", "--org-id", org.OrgID, "--name", "prod-9pop-pareto-grs-v50")
	var gsOK domain.GrahamScanProofRecord
	if err := json.Unmarshal([]byte(gsOKOut), &gsOK); err != nil {
		t.Fatalf("unmarshal grahamscan-certify: %v\n%s", err, gsOKOut)
	}
	if gsOK.Verdict != "CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE" || !gsOK.GateGrahamHullSafe || !gsOK.HostAgentVerified || !gsOK.StrictCCWHullVerified {
		t.Fatalf("expected CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE on HostAgent, got %+v", gsOK)
	}
	gsListOut := runCLI("grahamscan-list", "--org-id", org.OrgID)
	if !strings.Contains(gsListOut, gsOK.ProofID) || !strings.Contains(gsListOut, gsBrk.ProofID) {
		t.Fatalf("expected grahamscan-list to include proofs:\n%s", gsListOut)
	}

	// =========================================================================
	// PILLAR 3: Stiefel-Hestenes Conjugate Residual (CR) (/observability)
	// =========================================================================
	crBrkOut := runCLI("conjugateresidual-singular-drill", "--org-id", org.OrgID, "--name", "singular-null-cr-v50")
	var crBrk domain.ConjugateResidualScanRecord
	if err := json.Unmarshal([]byte(crBrkOut), &crBrk); err != nil {
		t.Fatalf("unmarshal conjugateresidual-singular-drill: %v\n%s", err, crBrkOut)
	}
	if crBrk.Verdict != "VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN" || crBrk.GateCRSafe {
		t.Fatalf("expected VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN, got %+v", crBrk)
	}

	crWrnOut := runCLI("conjugateresidual-kappa-drill", "--org-id", org.OrgID, "--name", "weak-mode-kappa136-cr-v50")
	var crWrn domain.ConjugateResidualScanRecord
	if err := json.Unmarshal([]byte(crWrnOut), &crWrn); err != nil {
		t.Fatalf("unmarshal conjugateresidual-kappa-drill: %v\n%s", err, crWrnOut)
	}
	if crWrn.Verdict != "WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC" || !crWrn.GateCRSafe {
		t.Fatalf("expected WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC, got %+v", crWrn)
	}

	crOKOut := runCLI("conjugateresidual-scan", "--org-id", org.OrgID, "--name", "prod-6state-indef-cr-v50")
	var crOK domain.ConjugateResidualScanRecord
	if err := json.Unmarshal([]byte(crOKOut), &crOK); err != nil {
		t.Fatalf("unmarshal conjugateresidual-scan: %v\n%s", err, crOKOut)
	}
	if crOK.Verdict != "CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED" || !crOK.GateCRSafe || !crOK.IndefiniteOperatorVerified || !crOK.MonotonicResidualVerified {
		t.Fatalf("expected CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED, got %+v", crOK)
	}
	crListOut := runCLI("conjugateresidual-list", "--org-id", org.OrgID)
	if !strings.Contains(crListOut, crOK.ScanID) || !strings.Contains(crListOut, crBrk.ScanID) {
		t.Fatalf("expected conjugateresidual-list to include scans:\n%s", crListOut)
	}

	// =========================================================================
	// PILLAR 4: Frank-Wolfe Conditional Gradient Portfolio (/billing)
	// =========================================================================
	fwBrkOut := runCLI("frankwolfelp-surge-drill", "--org-id", org.OrgID, "--name", "surge-500-breach-fwl-v50")
	var fwBrk domain.FrankWolfeLPPlanRecord
	if err := json.Unmarshal([]byte(fwBrkOut), &fwBrk); err != nil {
		t.Fatalf("unmarshal frankwolfelp-surge-drill: %v\n%s", err, fwBrkOut)
	}
	if fwBrk.Verdict != "VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH" || fwBrk.GateFrankWolfeSafe {
		t.Fatalf("expected VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH, got %+v", fwBrk)
	}

	fwWrnOut := runCLI("frankwolfelp-facet-drill", "--org-id", org.OrgID, "--name", "facet-580-away-fwl-v50")
	var fwWrn domain.FrankWolfeLPPlanRecord
	if err := json.Unmarshal([]byte(fwWrnOut), &fwWrn); err != nil {
		t.Fatalf("unmarshal frankwolfelp-facet-drill: %v\n%s", err, fwWrnOut)
	}
	if fwWrn.Verdict != "WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT" || !fwWrn.GateFrankWolfeSafe {
		t.Fatalf("expected WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT, got %+v", fwWrn)
	}

	fwOKOut := runCLI("frankwolfelp-solve", "--org-id", org.OrgID, "--name", "prod-4chan-lmo-fwl-v50")
	var fwOK domain.FrankWolfeLPPlanRecord
	if err := json.Unmarshal([]byte(fwOKOut), &fwOK); err != nil {
		t.Fatalf("unmarshal frankwolfelp-solve: %v\n%s", err, fwOKOut)
	}
	if fwOK.Verdict != "CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL" || !fwOK.GateFrankWolfeSafe || !fwOK.ProjectionFreeInDomainOK {
		t.Fatalf("expected CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL, got %+v", fwOK)
	}
	fwListOut := runCLI("frankwolfelp-list", "--org-id", org.OrgID)
	if !strings.Contains(fwListOut, fwOK.PlanID) || !strings.Contains(fwListOut, fwBrk.PlanID) {
		t.Fatalf("expected frankwolfelp-list to include plans:\n%s", fwListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V50 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave46#KuhnMunkresGrahamScanCRFrankWolfe!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave46-dr-restored"), snapBytes, "Wave46#KuhnMunkresGrahamScanCRFrankWolfe!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableKuhnMunkresProofs,
		domain.TableGrahamScanProofs,
		domain.TableConjugateResidualScans,
		domain.TableFrankWolfeLPPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 46 Migration v50 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave46-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: KuhnMunkres + field-sizing: content + fieldset/legend + balanced heading + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kuhnmunkres-bijection-section")
	kmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kuhnmunkres-bijection-section');
		const inp = document.getElementById('kmk-name');
		const heading = document.getElementById('kmk-card-heading');
		const descP = sec?.querySelector('.card-body > p');
		const fs = sec?.querySelector('fieldset.rf-w46-fieldset');
		const leg = fs?.querySelector(':scope > legend.rf-w46-legend');
		const formEl = inp?.form;
		let fieldSizingGrows = false;
		if (inp) {
			const orig = inp.value;
			inp.value = 'kmk1';
			const shortW = inp.getBoundingClientRect().width;
			inp.value = 'kuhn-munkres-numa-bijection-super-long-v50';
			const longW = inp.getBoundingClientRect().width;
			fieldSizingGrows = !CSS.supports('field-sizing', 'content') || longW > shortW + 8;
			inp.value = orig;
		}
		const identifierHintsOK = inp?.getAttribute('autocorrect') === 'off' &&
			inp?.getAttribute('autocapitalize') === 'none' &&
			inp?.getAttribute('spellcheck') === 'false';
		const formLabelledOK = formEl?.getAttribute('aria-labelledby') === 'kmk-card-heading' && Boolean(leg && fs.firstElementChild === leg);
		const balancedOK = heading ? (!CSS.supports('text-wrap', 'balance') || getComputedStyle(heading).textWrap === 'balance' || getComputedStyle(heading).textWrapStyle === 'balance') : false;
		const prettyOK = descP ? (!CSS.supports('text-wrap', 'pretty') || getComputedStyle(descP).textWrap === 'pretty' || getComputedStyle(descP).textWrapStyle === 'pretty') : false;
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			fieldSizingGrows,
			identifierHintsOK,
			formLabelledOK,
			balancedOK,
			prettyOK,
			ringsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"fieldSizingGrows":true`,
		`"identifierHintsOK":true`,
		`"formLabelledOK":true`,
		`"balancedOK":true`,
		`"prettyOK":true`,
		`"ringsOK":true`,
	} {
		if !strings.Contains(kmUI, want) {
			t.Fatalf("missing %s in KuhnMunkres UI check on /servers: %s", want, kmUI)
		}
	}
	saveShot("after-wave46-servers-kuhnmunkres-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers kuhnmunkres")

	// 2. /networking: GrahamScan + dynamic-sibling-styling (.rf-w46-hull-spectrum > .rf-w46-hull-chip) + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("grahamscan-pareto-section")
	gsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('grahamscan-pareto-section');
		const specStrip = sec?.querySelector('.rf-w46-hull-spectrum');
		const chips = specStrip ? [...specStrip.querySelectorAll(':scope > .rf-w46-hull-chip')] : [];
		const distinctHuesOK = chips.length >= 2 && getComputedStyle(chips[0]).backgroundColor !== getComputedStyle(chips[chips.length - 1]).backgroundColor;
		const tab0 = document.getElementById('grs-tab-hull-0');
		const tab1 = document.getElementById('grs-tab-geom-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			distinctHuesOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"distinctHuesOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(gsUI, want) {
			t.Fatalf("missing %s in GrahamScan UI check on /networking: %s", want, gsUI)
		}
	}
	saveShot("after-wave46-networking-grahamscan-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking grahamscan")

	// 3. /observability: ConjugateResidual + toolbar + toggletip + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conjugateresidual-krylov-section")
	crUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('conjugateresidual-krylov-section');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="ill_conditioned_indefinite_high_kappa_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('cjr-preset')?.value === 'ill_conditioned_indefinite_high_kappa_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="cjr-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('cjr-table-0');
		const eigBtn = tbl?.querySelector('thead th[data-sort-label="Eigen Spectrum"] button[command="--sort"]');
		eigBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN'),
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(crUI, want) {
			t.Fatalf("missing %s in ConjugateResidual UI check on /observability: %s", want, crUI)
		}
	}
	saveShot("after-wave46-observability-conjugateresidual-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability conjugateresidual")

	// 4. /billing: FrankWolfeLP + fieldset/legend + field-sizing + progress-ring + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("frankwolfelp-polytope-section")
	fwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('frankwolfelp-polytope-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH'),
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
		if !strings.Contains(fwUI, want) {
			t.Fatalf("missing %s in FrankWolfeLP UI check on /billing: %s", want, fwUI)
		}
	}
	saveShot("after-wave46-billing-frankwolfelp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing frankwolfelp")

	// Mobile 390x844 captures + @container stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("kuhnmunkres-bijection-section")
	saveShot("after-wave46-servers-kuhnmunkres-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers kuhnmunkres")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("grahamscan-pareto-section")
	saveShot("after-wave46-networking-grahamscan-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking grahamscan")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conjugateresidual-krylov-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#conjugateresidual-krylov-section table.rf-w46-table-cjr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected ConjugateResidual table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave46-observability-conjugateresidual-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability conjugateresidual")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("frankwolfelp-polytope-section")
	saveShot("after-wave46-billing-frankwolfelp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing frankwolfelp")

	cdp.assertZeroBrowserErrors(t)
}
