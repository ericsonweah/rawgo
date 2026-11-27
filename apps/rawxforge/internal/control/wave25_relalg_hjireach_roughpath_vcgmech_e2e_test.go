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

func TestWave25RelAlgHJIReachRoughPathAndVCGMech(t *testing.T) {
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
		"wave25-admin@firstprinciplelab.test",
		"RelAlg, HJI, RoughPath & VCG Architect",
		"FirstPrinciple#2026!",
		"First Principle Chase & Reachability Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "hjireach-game-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave25-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave25-cli")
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
	repoDir := filepath.Join(baseDir, "wave25-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave25-chase-api", "fpl/wave25-chase-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 25 Chase, HJI, RoughPath & VCG", "Relational Chase, Differential Games, Path Signatures & Clarke Pivot Taxes")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "chase-reach-service",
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
		Name:             "ReachTube Production",
		Kind:             "production",
		Domain:           "wave25.reachtube.local",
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
	// PILLAR 1: Relational Algebra Chase & Conjunctive-Query Equivalence (/projects)
	// =========================================================================
	raProjOut := runCLI("relalg-projection-drill", "--org-id", org.OrgID, "--name", "orders-filter-loss-drill-v29")
	var raProj domain.RelAlgProofRecord
	if err := json.Unmarshal([]byte(raProjOut), &raProj); err != nil {
		t.Fatalf("unmarshal relalg-projection-drill: %v\n%s", err, raProjOut)
	}
	if raProj.Verdict != "BLOCKED_PROJECTION_LOSS_UNSOUND_REWRITE" || raProj.GatePassed {
		t.Fatalf("expected BLOCKED_PROJECTION_LOSS_UNSOUND_REWRITE, got %+v", raProj)
	}

	raCartOut := runCLI("relalg-cartesian-drill", "--org-id", org.OrgID, "--name", "orders-detached-join-drill-v29")
	var raCart domain.RelAlgProofRecord
	if err := json.Unmarshal([]byte(raCartOut), &raCart); err != nil {
		t.Fatalf("unmarshal relalg-cartesian-drill: %v\n%s", err, raCartOut)
	}
	if raCart.Verdict != "BLOCKED_JOIN_CARTESIAN_DRIFT" || raCart.GatePassed {
		t.Fatalf("expected BLOCKED_JOIN_CARTESIAN_DRIFT, got %+v", raCart)
	}

	raOKOut := runCLI("relalg-verify", "--org-id", org.OrgID, "--name", "prod-orders-covering-mv-v29")
	var raOK domain.RelAlgProofRecord
	if err := json.Unmarshal([]byte(raOKOut), &raOK); err != nil {
		t.Fatalf("unmarshal relalg-verify: %v\n%s", err, raOKOut)
	}
	if raOK.Verdict != "CERTIFIED_CONJUNCTIVE_EQUIVALENCE" || !raOK.GatePassed || len(raOK.WitnessMappings) < 4 {
		t.Fatalf("expected CERTIFIED_CONJUNCTIVE_EQUIVALENCE with witnesses, got %+v", raOK)
	}
	raListOut := runCLI("relalg-list", "--org-id", org.OrgID)
	if !strings.Contains(raListOut, raOK.ProofID) || !strings.Contains(raListOut, raCart.ProofID) {
		t.Fatalf("expected relalg-list to include proofs:\n%s", raListOut)
	}

	// =========================================================================
	// PILLAR 2: HJI Differential-Game Reachability Tube (/deployments + HostAgent)
	// =========================================================================
	hjiBreachOut := runCLI("hjireach-breach-drill", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--name", "canary-brt-breach-drill-v29")
	var hjiBreach domain.HJIReachProofRecord
	if err := json.Unmarshal([]byte(hjiBreachOut), &hjiBreach); err != nil {
		t.Fatalf("unmarshal hjireach-breach-drill: %v\n%s", err, hjiBreachOut)
	}
	if hjiBreach.Verdict != "BLOCKED_UNAVOIDABLE_REACH_VIOLATION" || hjiBreach.GateAllowed || !hjiBreach.HostAgentVerified {
		t.Fatalf("expected BLOCKED_UNAVOIDABLE_REACH_VIOLATION verified on HostAgent, got %+v", hjiBreach)
	}

	hjiSaddleOut := runCLI("hjireach-saddle-drill", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--name", "canary-saddle-margin-drill-v29")
	var hjiSaddle domain.HJIReachProofRecord
	if err := json.Unmarshal([]byte(hjiSaddleOut), &hjiSaddle); err != nil {
		t.Fatalf("unmarshal hjireach-saddle-drill: %v\n%s", err, hjiSaddleOut)
	}
	if hjiSaddle.Verdict != "DEGRADED_BOUNDARY_SADDLE_MARGIN" || !hjiSaddle.GateAllowed || !hjiSaddle.HostAgentVerified {
		t.Fatalf("expected DEGRADED_BOUNDARY_SADDLE_MARGIN verified on HostAgent, got %+v", hjiSaddle)
	}

	hjiOKOut := runCLI("hjireach-verify", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--name", "prod-canary-hji-safe-tube-v29")
	var hjiOK domain.HJIReachProofRecord
	if err := json.Unmarshal([]byte(hjiOKOut), &hjiOK); err != nil {
		t.Fatalf("unmarshal hjireach-verify: %v\n%s", err, hjiOKOut)
	}
	if hjiOK.Verdict != "CERTIFIED_HJI_BACKWARD_SAFE_TUBE" || !hjiOK.GateAllowed || !hjiOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_HJI_BACKWARD_SAFE_TUBE verified on HostAgent, got %+v", hjiOK)
	}
	hjiListOut := runCLI("hjireach-list", "--org-id", org.OrgID)
	if !strings.Contains(hjiListOut, hjiOK.ProofID) || !strings.Contains(hjiListOut, hjiBreach.ProofID) {
		t.Fatalf("expected hjireach-list to include proofs:\n%s", hjiListOut)
	}

	// =========================================================================
	// PILLAR 3: Rough-Path Chen Signature & Lévy-Area Verifier (/observability)
	// =========================================================================
	rpBreakOut := runCLI("roughpath-break-drill", "--org-id", org.OrgID, "--label", "cascade-tensor-break-drill-v29")
	var rpBreak domain.RoughPathScanRecord
	if err := json.Unmarshal([]byte(rpBreakOut), &rpBreak); err != nil {
		t.Fatalf("unmarshal roughpath-break-drill: %v\n%s", err, rpBreakOut)
	}
	if rpBreak.Verdict != "ALERT_SIGNATURE_TENSOR_REGIME_BREAK" || rpBreak.GateHealthy {
		t.Fatalf("expected ALERT_SIGNATURE_TENSOR_REGIME_BREAK, got %+v", rpBreak)
	}

	rpLevyOut := runCLI("roughpath-levy-drill", "--org-id", org.OrgID, "--label", "lead-lag-levy-drift-drill-v29")
	var rpLevy domain.RoughPathScanRecord
	if err := json.Unmarshal([]byte(rpLevyOut), &rpLevy); err != nil {
		t.Fatalf("unmarshal roughpath-levy-drill: %v\n%s", err, rpLevyOut)
	}
	if rpLevy.Verdict != "WARN_LEVY_AREA_LEAD_LAG_DRIFT" || rpLevy.GateHealthy {
		t.Fatalf("expected WARN_LEVY_AREA_LEAD_LAG_DRIFT, got %+v", rpLevy)
	}

	rpOKOut := runCLI("roughpath-scan", "--org-id", org.OrgID, "--label", "prod-reparameterized-stream-v29")
	var rpOK domain.RoughPathScanRecord
	if err := json.Unmarshal([]byte(rpOKOut), &rpOK); err != nil {
		t.Fatalf("unmarshal roughpath-scan: %v\n%s", err, rpOKOut)
	}
	if rpOK.Verdict != "CERTIFIED_SIGNATURE_STATIONARY_STREAM" || !rpOK.GateHealthy || rpOK.TimeWarpInvarianceResid > 1e-6 {
		t.Fatalf("expected CERTIFIED_SIGNATURE_STATIONARY_STREAM with ~0 warp resid, got %+v", rpOK)
	}
	rpListOut := runCLI("roughpath-list", "--org-id", org.OrgID)
	if !strings.Contains(rpListOut, rpOK.ScanID) || !strings.Contains(rpListOut, rpBreak.ScanID) {
		t.Fatalf("expected roughpath-list to include scans:\n%s", rpListOut)
	}

	// =========================================================================
	// PILLAR 4: VCG / Groves-Clarke Cloud Capacity Mechanism Verifier (/billing)
	// =========================================================================
	vgDefOut := runCLI("vcgmech-deficit-drill", "--org-id", org.OrgID, "--name", "zero-reserve-deficit-drill-v29")
	var vgDef domain.VCGMechClearingRecord
	if err := json.Unmarshal([]byte(vgDefOut), &vgDef); err != nil {
		t.Fatalf("unmarshal vcgmech-deficit-drill: %v\n%s", err, vgDefOut)
	}
	if vgDef.Verdict != "BLOCKED_BUDGET_DEFICIT_UNFEASIBLE" || vgDef.GatePassed || !vgDef.DSICVerified {
		t.Fatalf("expected BLOCKED_BUDGET_DEFICIT_UNFEASIBLE (DSIC=true), got %+v", vgDef)
	}

	vgShadeOut := runCLI("vcgmech-shade-drill", "--org-id", org.OrgID, "--name", "first-price-shade-exploit-v29")
	var vgShade domain.VCGMechClearingRecord
	if err := json.Unmarshal([]byte(vgShadeOut), &vgShade); err != nil {
		t.Fatalf("unmarshal vcgmech-shade-drill: %v\n%s", err, vgShadeOut)
	}
	if vgShade.Verdict != "BLOCKED_STRATEGIC_SHADE_EXPLOIT" || vgShade.GatePassed || vgShade.DSICVerified {
		t.Fatalf("expected BLOCKED_STRATEGIC_SHADE_EXPLOIT, got %+v", vgShade)
	}

	vgOKOut := runCLI("vcgmech-clear", "--org-id", org.OrgID, "--name", "prod-clarke-pivot-burst-v29")
	var vgOK domain.VCGMechClearingRecord
	if err := json.Unmarshal([]byte(vgOKOut), &vgOK); err != nil {
		t.Fatalf("unmarshal vcgmech-clear: %v\n%s", err, vgOKOut)
	}
	if vgOK.Verdict != "CERTIFIED_VCG_DSIC_ALLOCATION" || !vgOK.GatePassed || !vgOK.DSICVerified || !vgOK.BudgetFeasible {
		t.Fatalf("expected CERTIFIED_VCG_DSIC_ALLOCATION, got %+v", vgOK)
	}
	vgListOut := runCLI("vcgmech-list", "--org-id", org.OrgID)
	if !strings.Contains(vgListOut, vgOK.ClearingID) || !strings.Contains(vgListOut, vgShade.ClearingID) {
		t.Fatalf("expected vcgmech-list to include clearings:\n%s", vgListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V29 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave25#RelAlgHJIPathVCG!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave25-dr-restored"), snapBytes, "Wave25#RelAlgHJIPathVCG!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableRelAlgProofs,
		domain.TableHJIReachProofs,
		domain.TableRoughPathScans,
		domain.TableVCGMechClearings,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 25 Migration v29 table %s, got %v", tbl, drRep.TableRowCounts)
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
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave25-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /projects: RelAlg Chase + accordion (--toggle-all) + responsive-table + copy-button
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("relalg-chase-section")
	raUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('relalg-chase-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"][commandfor="relalg-acc-list"]');
		toggleBtn?.click();
		const allOpenAfterExpand = Array.from(sec?.querySelectorAll('#relalg-acc-list details.rf-w25-acc-item') || []).every(d => d.open);
		const expandedAttr = toggleBtn?.getAttribute('aria-expanded') === 'true';
		// Collapse back so only first item is open for crisp screenshot
		toggleBtn?.click();
		const firstDet = sec?.querySelector('#relalg-acc-list details.rf-w25-acc-item');
		if (firstDet) firstDet.open = true;
		const noHeadingInSummary = !sec?.querySelector('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6');
		const tableRegion = sec?.querySelector('.rf-w25-table-wrap[tabindex="0"][role="region"][aria-labelledby]');
		const copyBtn = sec?.querySelector('.rf-w25-copyable button[command="--copy"][commandfor]');
		const copyTipOutside = Boolean(copyBtn && copyBtn.nextElementSibling?.getAttribute('role') === 'status');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CONJUNCTIVE_EQUIVALENCE'),
			hasCartesian: sec?.innerText.includes('BLOCKED_JOIN_CARTESIAN_DRIFT'),
			allOpenAfterExpand,
			expandedAttr,
			noHeadingInSummary,
			hasTableRegion: Boolean(tableRegion),
			copyTipOutside,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasCartesian":true`,
		`"allOpenAfterExpand":true`,
		`"expandedAttr":true`,
		`"noHeadingInSummary":true`,
		`"hasTableRegion":true`,
		`"copyTipOutside":true`,
	} {
		if !strings.Contains(raUI, want) {
			t.Fatalf("missing %s in RelAlg UI check on /projects: %s", want, raUI)
		}
	}
	saveShot("after-wave25-projects-relalg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /projects relalg")

	// 2. /deployments: HJI Reachability Tube + range slider + HostAgent RPC badge + accordion
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("hjireach-tube-section")
	hjiUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hjireach-tube-section');
		const sl = document.getElementById('hji-disturb-slider');
		if (sl) {
			sl.value = '0.35';
			sl.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const outTxt = document.getElementById('hji-disturb-out')?.textContent?.trim() || '';
		const valText = sl?.getAttribute('aria-valuetext') || '';
		const cssVal = sl?.style.getPropertyValue('--control-value') || '';
		return JSON.stringify({
			hasSafeTube: sec?.innerText.includes('CERTIFIED_HJI_BACKWARD_SAFE_TUBE'),
			hasBreach: sec?.innerText.includes('BLOCKED_UNAVOIDABLE_REACH_VIOLATION'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderSynced: outTxt.includes('0.35') && valText.includes('0.35') && cssVal === '0.35',
		});
	})()`)
	for _, want := range []string{
		`"hasSafeTube":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderSynced":true`,
	} {
		if !strings.Contains(hjiUI, want) {
			t.Fatalf("missing %s in HJI Reachability UI check on /deployments: %s", want, hjiUI)
		}
	}
	saveShot("after-wave25-deployments-hjireach-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments hjireach")

	// 3. /observability: Rough-Path Chen Signature & Lévy Area + range slider + accordion
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("roughpath-signature-section")
	rpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('roughpath-signature-section');
		const sl = document.getElementById('rp-cap-slider');
		if (sl) {
			sl.value = '0.75';
			sl.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const outTxt = document.getElementById('rp-cap-out')?.textContent?.trim() || '';
		return JSON.stringify({
			hasStationary: sec?.innerText.includes('CERTIFIED_SIGNATURE_STATIONARY_STREAM'),
			hasLevyWarn: sec?.innerText.includes('WARN_LEVY_AREA_LEAD_LAG_DRIFT'),
			hasRegimeBreak: sec?.innerText.includes('ALERT_SIGNATURE_TENSOR_REGIME_BREAK'),
			sliderSynced: outTxt.includes('0.75'),
		});
	})()`)
	for _, want := range []string{
		`"hasStationary":true`,
		`"hasLevyWarn":true`,
		`"hasRegimeBreak":true`,
		`"sliderSynced":true`,
	} {
		if !strings.Contains(rpUI, want) {
			t.Fatalf("missing %s in Rough-Path UI check on /observability: %s", want, rpUI)
		}
	}
	saveShot("after-wave25-observability-roughpath-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability roughpath")

	// 4. /billing: VCG Clarke Pivot Mechanism + responsive-table + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("vcgmech-auction-section")
	vgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('vcgmech-auction-section');
		const tableRegion = sec?.querySelector('.rf-w25-table-wrap[tabindex="0"][role="region"][aria-labelledby]');
		const hasCaption = Boolean(tableRegion?.querySelector('caption'));
		return JSON.stringify({
			hasDSIC: sec?.innerText.includes('CERTIFIED_VCG_DSIC_ALLOCATION'),
			hasShade: sec?.innerText.includes('BLOCKED_STRATEGIC_SHADE_EXPLOIT'),
			hasDeficit: sec?.innerText.includes('BLOCKED_BUDGET_DEFICIT_UNFEASIBLE'),
			hasTableRegion: Boolean(tableRegion && hasCaption),
		});
	})()`)
	for _, want := range []string{
		`"hasDSIC":true`,
		`"hasShade":true`,
		`"hasDeficit":true`,
		`"hasTableRegion":true`,
	} {
		if !strings.Contains(vgUI, want) {
			t.Fatalf("missing %s in VCG Mechanism UI check on /billing: %s", want, vgUI)
		}
	}
	saveShot("after-wave25-billing-vcgmech-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing vcgmech")

	// Mobile 390x844 captures + stacked responsive tables + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("relalg-chase-section")
	saveShot("after-wave25-projects-relalg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /projects relalg")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("hjireach-tube-section")
	saveShot("after-wave25-deployments-hjireach-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments hjireach")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("roughpath-signature-section")
	saveShot("after-wave25-observability-roughpath-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability roughpath")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("vcgmech-auction-section")
	saveShot("after-wave25-billing-vcgmech-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing vcgmech")

	cdp.assertZeroBrowserErrors(t)
}
