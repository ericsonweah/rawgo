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

func TestWave43SimplexPageRankQRHouseholderAndNelderMead(t *testing.T) {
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
		"wave43-admin@firstprinciplelab.test",
		"Simplex, PageRank, RRQR & Nelder-Mead Architect",
		"FirstPrinciple#2026!",
		"First Principle Polytopes & Spectral Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "simplex-pagerank-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave43-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave43-cli")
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
	repoDir := filepath.Join(baseDir, "wave43-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave43-simplex-pagerank-api", "fpl/wave43-simplex-pagerank-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 43 Simplex, PageRank, RRQR & Nelder-Mead", "Bland Anti-Cycling Simplex, Perron-Frobenius PageRank, Householder RRQR & Nelder-Mead Polytopes")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "simplex-pagerank-edge-service",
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
		Name:             "Simplex Spectral Production",
		Kind:             "production",
		Domain:           "wave43.simplex.local",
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
	// PILLAR 1: Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling (/servers + HostAgent)
	// =========================================================================
	sxBrkOut := runCLI("simplex-farkas-drill", "--org-id", org.OrgID, "--name", "contradictory-rack-spx-v47")
	var sxBrk domain.SimplexProofRecord
	if err := json.Unmarshal([]byte(sxBrkOut), &sxBrk); err != nil {
		t.Fatalf("unmarshal simplex-farkas-drill: %v\n%s", err, sxBrkOut)
	}
	if sxBrk.Verdict != "VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED" || sxBrk.GateVertexSafe || !sxBrk.HostAgentVerified || !sxBrk.FarkasRayVerified {
		t.Fatalf("expected VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED with Farkas ray on HostAgent, got %+v", sxBrk)
	}

	sxWrnOut := runCLI("simplex-degenerate-drill", "--org-id", org.OrgID, "--name", "bland-deg-ties-spx-v47")
	var sxWrn domain.SimplexProofRecord
	if err := json.Unmarshal([]byte(sxWrnOut), &sxWrn); err != nil {
		t.Fatalf("unmarshal simplex-degenerate-drill: %v\n%s", err, sxWrnOut)
	}
	if sxWrn.Verdict != "WARN_BLAND_DEGENERACY_STALLS_ELEVATED" || !sxWrn.GateVertexSafe || !sxWrn.HostAgentVerified {
		t.Fatalf("expected WARN_BLAND_DEGENERACY_STALLS_ELEVATED on HostAgent, got %+v", sxWrn)
	}

	sxOKOut := runCLI("simplex-certify", "--org-id", org.OrgID, "--name", "prod-4blade-simplex-v47")
	var sxOK domain.SimplexProofRecord
	if err := json.Unmarshal([]byte(sxOKOut), &sxOK); err != nil {
		t.Fatalf("unmarshal simplex-certify: %v\n%s", err, sxOKOut)
	}
	if sxOK.Verdict != "CERTIFIED_SIMPLEX_VERTEX_OPTIMAL" || !sxOK.GateVertexSafe || !sxOK.HostAgentVerified || !sxOK.ZeroDualityGapVerified {
		t.Fatalf("expected CERTIFIED_SIMPLEX_VERTEX_OPTIMAL on HostAgent, got %+v", sxOK)
	}
	sxListOut := runCLI("simplex-list", "--org-id", org.OrgID)
	if !strings.Contains(sxListOut, sxOK.ProofID) || !strings.Contains(sxListOut, sxBrk.ProofID) {
		t.Fatalf("expected simplex-list to include proofs:\n%s", sxListOut)
	}

	// =========================================================================
	// PILLAR 2: Brin-Page Power-Iteration & Perron-Frobenius Centrality (/networking + HostAgent)
	// =========================================================================
	prBrkOut := runCLI("pagerank-chokepoint-drill", "--org-id", org.OrgID, "--name", "spof-ledger-hub-prk-v47")
	var prBrk domain.PageRankProofRecord
	if err := json.Unmarshal([]byte(prBrkOut), &prBrk); err != nil {
		t.Fatalf("unmarshal pagerank-chokepoint-drill: %v\n%s", err, prBrkOut)
	}
	if prBrk.Verdict != "VIOLATED_SINGLE_POINT_CENTRALITY_BREACH" || prBrk.GateCentralitySafe || !prBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_SINGLE_POINT_CENTRALITY_BREACH on HostAgent, got %+v", prBrk)
	}

	prWrnOut := runCLI("pagerank-hub-drill", "--org-id", org.OrgID, "--name", "authn-alpha90-prk-v47")
	var prWrn domain.PageRankProofRecord
	if err := json.Unmarshal([]byte(prWrnOut), &prWrn); err != nil {
		t.Fatalf("unmarshal pagerank-hub-drill: %v\n%s", err, prWrnOut)
	}
	if prWrn.Verdict != "WARN_HUB_CENTRALITY_CONCENTRATED" || !prWrn.GateCentralitySafe || !prWrn.HostAgentVerified {
		t.Fatalf("expected WARN_HUB_CENTRALITY_CONCENTRATED on HostAgent, got %+v", prWrn)
	}

	prOKOut := runCLI("pagerank-audit", "--org-id", org.OrgID, "--name", "prod-7svc-pagerank-v47")
	var prOK domain.PageRankProofRecord
	if err := json.Unmarshal([]byte(prOKOut), &prOK); err != nil {
		t.Fatalf("unmarshal pagerank-audit: %v\n%s", err, prOKOut)
	}
	if prOK.Verdict != "CERTIFIED_PAGERANK_SPECTRAL_BALANCED" || !prOK.GateCentralitySafe || !prOK.HostAgentVerified || !prOK.StationaryFixedPointVerified {
		t.Fatalf("expected CERTIFIED_PAGERANK_SPECTRAL_BALANCED on HostAgent, got %+v", prOK)
	}
	prListOut := runCLI("pagerank-list", "--org-id", org.OrgID)
	if !strings.Contains(prListOut, prOK.ProofID) || !strings.Contains(prListOut, prBrk.ProofID) {
		t.Fatalf("expected pagerank-list to include proofs:\n%s", prListOut)
	}

	// =========================================================================
	// PILLAR 3: Householder Rank-Revealing QR Sensor Pruner (/observability)
	// =========================================================================
	qrBrkOut := runCLI("qrhouseholder-corrupt-drill", "--org-id", org.OrgID, "--name", "orth-spike-corrupt-qrh-v47")
	var qrBrk domain.QRHouseholderScanRecord
	if err := json.Unmarshal([]byte(qrBrkOut), &qrBrk); err != nil {
		t.Fatalf("unmarshal qrhouseholder-corrupt-drill: %v\n%s", err, qrBrkOut)
	}
	if qrBrk.Verdict != "VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH" || qrBrk.GateOrthogonalSafe {
		t.Fatalf("expected VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH, got %+v", qrBrk)
	}

	qrWrnOut := runCLI("qrhouseholder-collinear-drill", "--org-id", org.OrgID, "--name", "collinear-dup-2pruned-qrh-v47")
	var qrWrn domain.QRHouseholderScanRecord
	if err := json.Unmarshal([]byte(qrWrnOut), &qrWrn); err != nil {
		t.Fatalf("unmarshal qrhouseholder-collinear-drill: %v\n%s", err, qrWrnOut)
	}
	if qrWrn.Verdict != "WARN_COLLINEAR_SENSORS_PRUNED" || !qrWrn.GateOrthogonalSafe || qrWrn.PrunedCollinearSensors != 2 {
		t.Fatalf("expected WARN_COLLINEAR_SENSORS_PRUNED with 2 pruned sensors, got %+v", qrWrn)
	}

	qrOKOut := runCLI("qrhouseholder-factorize", "--org-id", org.OrgID, "--name", "prod-5sensor-rrqr-v47")
	var qrOK domain.QRHouseholderScanRecord
	if err := json.Unmarshal([]byte(qrOKOut), &qrOK); err != nil {
		t.Fatalf("unmarshal qrhouseholder-factorize: %v\n%s", err, qrOKOut)
	}
	if qrOK.Verdict != "CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL" || !qrOK.GateOrthogonalSafe || !qrOK.OrthogonalityVerified {
		t.Fatalf("expected CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL, got %+v", qrOK)
	}
	qrListOut := runCLI("qrhouseholder-list", "--org-id", org.OrgID)
	if !strings.Contains(qrListOut, qrOK.ScanID) || !strings.Contains(qrListOut, qrBrk.ScanID) {
		t.Fatalf("expected qrhouseholder-list to include scans:\n%s", qrListOut)
	}

	// =========================================================================
	// PILLAR 4: Nelder-Mead Derivative-Free Polytope Spend Tuner (/billing)
	// =========================================================================
	nmBrkOut := runCLI("neldermead-cliff-drill", "--org-id", org.OrgID, "--name", "surge-cliff-breach-nmd-v47")
	var nmBrk domain.NelderMeadPlanRecord
	if err := json.Unmarshal([]byte(nmBrkOut), &nmBrk); err != nil {
		t.Fatalf("unmarshal neldermead-cliff-drill: %v\n%s", err, nmBrkOut)
	}
	if nmBrk.Verdict != "VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF" || nmBrk.GateTunerSafe {
		t.Fatalf("expected VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF, got %+v", nmBrk)
	}

	nmWrnOut := runCLI("neldermead-valley-drill", "--org-id", org.OrgID, "--name", "coupled-valley-92pct-nmd-v47")
	var nmWrn domain.NelderMeadPlanRecord
	if err := json.Unmarshal([]byte(nmWrnOut), &nmWrn); err != nil {
		t.Fatalf("unmarshal neldermead-valley-drill: %v\n%s", err, nmWrnOut)
	}
	if nmWrn.Verdict != "WARN_SHRINK_STEPS_OR_BUDGET_TIGHT" || !nmWrn.GateTunerSafe {
		t.Fatalf("expected WARN_SHRINK_STEPS_OR_BUDGET_TIGHT, got %+v", nmWrn)
	}

	nmOKOut := runCLI("neldermead-tune", "--org-id", org.OrgID, "--name", "prod-4knob-nm-v47")
	var nmOK domain.NelderMeadPlanRecord
	if err := json.Unmarshal([]byte(nmOKOut), &nmOK); err != nil {
		t.Fatalf("unmarshal neldermead-tune: %v\n%s", err, nmOKOut)
	}
	if nmOK.Verdict != "CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL" || !nmOK.GateTunerSafe || !nmOK.CompassStationaryVerified {
		t.Fatalf("expected CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL, got %+v", nmOK)
	}
	nmListOut := runCLI("neldermead-list", "--org-id", org.OrgID)
	if !strings.Contains(nmListOut, nmOK.PlanID) || !strings.Contains(nmListOut, nmBrk.PlanID) {
		t.Fatalf("expected neldermead-list to include plans:\n%s", nmListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V47 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave43#SimplexPageRankRRQRNelderMead!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave43-dr-restored"), snapBytes, "Wave43#SimplexPageRankRRQRNelderMead!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSimplexProofs,
		domain.TablePageRankProofs,
		domain.TableQRHouseholderScans,
		domain.TableNelderMeadPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 43 Migration v47 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave43-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Simplex + content-visibility:auto keyboard reachability + HostAgent RPC + details
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	kbdReachOK := cdp.evalString(t, `(() => {
		const inp = document.getElementById('spx-name');
		if (!inp) return 'false';
		inp.focus();
		return String(document.activeElement === inp && getComputedStyle(document.getElementById('simplex-vertex-section')).contentVisibility === 'auto');
	})()`)
	if kbdReachOK != "true" {
		t.Fatalf("expected content-visibility:auto section #simplex-vertex-section to remain keyboard-reachable, got %s", kbdReachOK)
	}
	scrollSection("simplex-vertex-section")
	sxUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('simplex-vertex-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const h2 = sec?.querySelector('.card-header h2');
		const p = sec?.querySelector('.card-body > p');
		const textWrapOK = Boolean(h2 && p && getComputedStyle(h2).textWrap === 'balance' && getComputedStyle(p).textWrap === 'pretty');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SIMPLEX_VERTEX_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_BLAND_DEGENERACY_STALLS_ELEVATED'),
			hasBreach: sec?.innerText.includes('VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED'),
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
		if !strings.Contains(sxUI, want) {
			t.Fatalf("missing %s in Simplex UI check on /servers: %s", want, sxUI)
		}
	}
	saveShot("after-wave43-servers-simplex-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers simplex")

	// 2. /networking: PageRank + native range slider (--control-value + aria-valuetext + output) + anchor-positioned tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("pagerank-centrality-section")
	prUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('pagerank-centrality-section');
		const slider = document.getElementById('prk-alpha-slider');
		const outEl = sec?.querySelector('output[data-slider-for="prk-alpha-slider"]');
		let sliderSynced = false;
		if (slider && outEl) {
			slider.value = '89';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
			sliderSynced = slider.style.getPropertyValue('--control-value') === '89' &&
				slider.getAttribute('aria-valuetext') === '89%' &&
				outEl.textContent === '89%' &&
				slider.labels?.length === 1;
			slider.value = '85';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('prk-tab-mass-0');
		const tab1 = document.getElementById('prk-tab-spec-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PAGERANK_SPECTRAL_BALANCED'),
			hasWarn: sec?.innerText.includes('WARN_HUB_CENTRALITY_CONCENTRATED'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINGLE_POINT_CENTRALITY_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderSynced,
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
		`"sliderSynced":true`,
		`"ringsOK":true`,
		`"hasAnchorTablist":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(prUI, want) {
			t.Fatalf("missing %s in PageRank UI check on /networking: %s", want, prUI)
		}
	}
	saveShot("after-wave43-networking-pagerank-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking pagerank")

	// 3. /observability: QRHouseholder + role="toolbar" focusgroup="toolbar wrap" + toggletip + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("qrhouseholder-rrqr-section")
	qrUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('qrhouseholder-rrqr-section');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const resetBtn = bar?.querySelector('button[data-reset-form="qrh-form"]');
		const noPressedOnAction = resetBtn ? !resetBtn.hasAttribute('aria-pressed') : false;
		const warnBtn = bar?.querySelector('button[data-preset-value="collinear_duplicate_sensors_pruned_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('qrh-preset')?.value === 'collinear_duplicate_sensors_pruned_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const barAnnounced = (document.getElementById('qrh-toolbar-status')?.textContent || '').includes('collinear_duplicate_sensors_pruned_warn');
		resetBtn?.click();
		const resetOK = document.getElementById('qrh-preset')?.value === 'certified_rrqr_full_rank_orthogonal';

		const tipBtn = sec?.querySelector('button[interestfor="qrh-tip"][popovertarget="qrh-tip"]');
		const tipPop = document.getElementById('qrh-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';

		const tbl = document.getElementById('qrh-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('qrh-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'descending';
		const wgtBtn = tbl?.querySelector('thead th[data-sort-label="Fitted Weight"] button[command="--sort"]');
		wgtBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL'),
			hasWarn: sec?.innerText.includes('WARN_COLLINEAR_SENSORS_PRUNED'),
			hasBreach: sec?.innerText.includes('VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH'),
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
		`"rowsCount":5`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(qrUI, want) {
			t.Fatalf("missing %s in QRHouseholder UI check on /observability: %s", want, qrUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('qrh-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('qrh-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Fitted Weight',
			announced: statusTxt.includes('Sorted by Fitted Weight'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /observability, got %s", afterSortCheck)
	}
	saveShot("after-wave43-observability-qrhouseholder-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability qrhouseholder")

	// 4. /billing: NelderMead + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("neldermead-simplex-section")
	nmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('neldermead-simplex-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_NELDER_MEAD_SIMPLEX_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SHRINK_STEPS_OR_BUDGET_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_SIMPLEX_STAGNATION_OR_SLA_CLIFF'),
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
		if !strings.Contains(nmUI, want) {
			t.Fatalf("missing %s in NelderMead UI check on /billing: %s", want, nmUI)
		}
	}
	saveShot("after-wave43-billing-neldermead-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing neldermead")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("simplex-vertex-section")
	saveShot("after-wave43-servers-simplex-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers simplex")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("pagerank-centrality-section")
	saveShot("after-wave43-networking-pagerank-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking pagerank")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("qrhouseholder-rrqr-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#qrhouseholder-rrqr-section table.rf-w43-table-qrh');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected QRHouseholder table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave43-observability-qrhouseholder-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability qrhouseholder")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("neldermead-simplex-section")
	saveShot("after-wave43-billing-neldermead-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing neldermead")

	cdp.assertZeroBrowserErrors(t)
}
