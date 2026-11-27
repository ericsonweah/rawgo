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

func TestWave66SimonStringsHeavyEdgePathKarkkainenSandersAndGaussJacobi(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave66-admin@firstprinciplelab.test",
		"Simon 484th, Heavy-Light, DC7 & Gauss-Jacobi Architect",
		"FirstPrinciple#2026!",
		"First Principle 487-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "simon-hld-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave66-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave66-cli")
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

	repoDir := filepath.Join(baseDir, "wave66-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave66-simon-hld-api", "fpl/wave66-simon-hld-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 66 Simon, Heavy-Light, DC7 & Gauss-Jacobi", "487 Primitives")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "simon-hld-edge-service",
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
		Name:             "Simon HLD Prod",
		Kind:             "production",
		Domain:           "wave66.simonhld.local",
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
	// PILLAR 1 (484th): Imre Simon Sparse Automaton (/servers + HostAgent)
	// =========================================================================
	siBrkOut := runCLI("simonstrings-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-sim-484")
	var siBrk domain.SimonProofRecord
	if err := json.Unmarshal([]byte(siBrkOut), &siBrk); err != nil {
		t.Fatalf("unmarshal simonstrings-tamper-drill: %v\n%s", err, siBrkOut)
	}
	if siBrk.Verdict != "BREACH_SIMON_CRITICAL_TAMPER" || siBrk.GateSimonSafe || !siBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_SIMON_CRITICAL_TAMPER on HostAgent, got %+v", siBrk)
	}

	siWrnOut := runCLI("simonstrings-backedge-drill", "--org-id", org.OrgID, "--name", "backedge-warn-sim-484")
	var siWrn domain.SimonProofRecord
	if err := json.Unmarshal([]byte(siWrnOut), &siWrn); err != nil {
		t.Fatalf("unmarshal simonstrings-backedge-drill: %v\n%s", err, siWrnOut)
	}
	if siWrn.Verdict != "WARN_SIMON_BACK_EDGE_NEAR_CAP" || !siWrn.GateSimonSafe || !siWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SIMON_BACK_EDGE_NEAR_CAP on HostAgent, got %+v", siWrn)
	}

	siOKOut := runCLI("simonstrings-certify", "--org-id", org.OrgID, "--name", "prod-484th-simon-v70")
	var siOK domain.SimonProofRecord
	if err := json.Unmarshal([]byte(siOKOut), &siOK); err != nil {
		t.Fatalf("unmarshal simonstrings-certify: %v\n%s", err, siOKOut)
	}
	if siOK.Verdict != "CERTIFIED_SIMON_SPARSE_AUTOMATON_CLEAN" || !siOK.GateSimonSafe || !siOK.HostAgentVerified || !siOK.SparseBackEdgeBoundMOK || !siOK.HancartDelayTwoNMinus1OK || !siOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_SIMON_SPARSE_AUTOMATON_CLEAN on HostAgent, got %+v", siOK)
	}
	siListOut := runCLI("simonstrings-list", "--org-id", org.OrgID)
	if !strings.Contains(siListOut, siOK.ProofID) || !strings.Contains(siListOut, siBrk.ProofID) {
		t.Fatalf("expected simonstrings-list to include proofs:\n%s", siListOut)
	}

	// =========================================================================
	// PILLAR 2 (485th): Heavy-Light Path Decomposition (/networking + HostAgent)
	// =========================================================================
	heBrkOut := runCLI("heavyedgepath-breach-drill", "--org-id", org.OrgID, "--name", "hop-cap-hld-485")
	var heBrk domain.HeavyEdgeProofRecord
	if err := json.Unmarshal([]byte(heBrkOut), &heBrk); err != nil {
		t.Fatalf("unmarshal heavyedgepath-breach-drill: %v\n%s", err, heBrkOut)
	}
	if heBrk.Verdict != "BREACH_HEAVY_LIGHT_SEGMENT_CAP" || heBrk.GateHeavyEdgeSafe || !heBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_HEAVY_LIGHT_SEGMENT_CAP on HostAgent, got %+v", heBrk)
	}

	heWrnOut := runCLI("heavyedgepath-chain-drill", "--org-id", org.OrgID, "--name", "chain-warn-hld-485")
	var heWrn domain.HeavyEdgeProofRecord
	if err := json.Unmarshal([]byte(heWrnOut), &heWrn); err != nil {
		t.Fatalf("unmarshal heavyedgepath-chain-drill: %v\n%s", err, heWrnOut)
	}
	if heWrn.Verdict != "WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP" || !heWrn.GateHeavyEdgeSafe || !heWrn.HostAgentVerified {
		t.Fatalf("expected WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP on HostAgent, got %+v", heWrn)
	}

	heOKOut := runCLI("heavyedgepath-certify", "--org-id", org.OrgID, "--name", "prod-backbone-hld-v70")
	var heOK domain.HeavyEdgeProofRecord
	if err := json.Unmarshal([]byte(heOKOut), &heOK); err != nil {
		t.Fatalf("unmarshal heavyedgepath-certify: %v\n%s", err, heOKOut)
	}
	if heOK.Verdict != "CERTIFIED_HEAVY_LIGHT_PATH_OPTIMAL" || !heOK.GateHeavyEdgeSafe || !heOK.HostAgentVerified || !heOK.LightEdgeLogBoundOK || !heOK.ContiguousDFSIntervalOK || !heOK.BFSPathSubtreeOracleOK {
		t.Fatalf("expected CERTIFIED_HEAVY_LIGHT_PATH_OPTIMAL on HostAgent, got %+v", heOK)
	}
	heListOut := runCLI("heavyedgepath-list", "--org-id", org.OrgID)
	if !strings.Contains(heListOut, heOK.ProofID) || !strings.Contains(heListOut, heBrk.ProofID) {
		t.Fatalf("expected heavyedgepath-list to include proofs:\n%s", heListOut)
	}

	// =========================================================================
	// PILLAR 3 (486th): Difference-Cover DC7 Scanner (/observability)
	// =========================================================================
	ksBrkOut := runCLI("karkkainensanders-storm-drill", "--org-id", org.OrgID, "--name", "storm-dc7-486")
	var ksBrk domain.KarkkainenSandersScanRecord
	if err := json.Unmarshal([]byte(ksBrkOut), &ksBrk); err != nil {
		t.Fatalf("unmarshal karkkainensanders-storm-drill: %v\n%s", err, ksBrkOut)
	}
	if ksBrk.Verdict != "BREACH_DC7_DIFFERENCE_COVER_CAP" || ksBrk.GateKarkkainenSandersSafe {
		t.Fatalf("expected BREACH_DC7_DIFFERENCE_COVER_CAP, got %+v", ksBrk)
	}

	ksWrnOut := runCLI("karkkainensanders-tie-drill", "--org-id", org.OrgID, "--name", "tie-warn-dc7-486")
	var ksWrn domain.KarkkainenSandersScanRecord
	if err := json.Unmarshal([]byte(ksWrnOut), &ksWrn); err != nil {
		t.Fatalf("unmarshal karkkainensanders-tie-drill: %v\n%s", err, ksWrnOut)
	}
	if ksWrn.Verdict != "WARN_DC7_RECURSIVE_TIE_NEAR_CAP" || !ksWrn.GateKarkkainenSandersSafe {
		t.Fatalf("expected WARN_DC7_RECURSIVE_TIE_NEAR_CAP, got %+v", ksWrn)
	}

	ksOKOut := runCLI("karkkainensanders-scan", "--org-id", org.OrgID, "--name", "prod-dc7-v70")
	var ksOK domain.KarkkainenSandersScanRecord
	if err := json.Unmarshal([]byte(ksOKOut), &ksOK); err != nil {
		t.Fatalf("unmarshal karkkainensanders-scan: %v\n%s", err, ksOKOut)
	}
	if ksOK.Verdict != "CERTIFIED_DC7_DIFFERENCE_COVER_CLEAN" || !ksOK.GateKarkkainenSandersSafe || !ksOK.DifferenceCoverMod7ValidOK || !ksOK.ConstantDeltaCompareOK || !ksOK.DirectSuffixOracleExactOK {
		t.Fatalf("expected CERTIFIED_DC7_DIFFERENCE_COVER_CLEAN, got %+v", ksOK)
	}
	ksListOut := runCLI("karkkainensanders-list", "--org-id", org.OrgID)
	if !strings.Contains(ksListOut, ksOK.ScanID) || !strings.Contains(ksListOut, ksBrk.ScanID) {
		t.Fatalf("expected karkkainensanders-list to include scans:\n%s", ksListOut)
	}

	// =========================================================================
	// PILLAR 4 (487th): Golub-Welsch Gauss-Jacobi Beta Quadrature (/billing)
	// =========================================================================
	gjBrkOut := runCLI("gaussjacobi-breach-drill", "--org-id", org.OrgID, "--name", "overcap-gjc-487")
	var gjBrk domain.GaussJacobiPlanRecord
	if err := json.Unmarshal([]byte(gjBrkOut), &gjBrk); err != nil {
		t.Fatalf("unmarshal gaussjacobi-breach-drill: %v\n%s", err, gjBrkOut)
	}
	if gjBrk.Verdict != "BREACH_GAUSS_JACOBI_BUDGET_EXCEEDED" || gjBrk.GateGaussJacobiSafe {
		t.Fatalf("expected BREACH_GAUSS_JACOBI_BUDGET_EXCEEDED, got %+v", gjBrk)
	}

	gjWrnOut := runCLI("gaussjacobi-singularity-drill", "--org-id", org.OrgID, "--name", "singularity-warn-gjc-487")
	var gjWrn domain.GaussJacobiPlanRecord
	if err := json.Unmarshal([]byte(gjWrnOut), &gjWrn); err != nil {
		t.Fatalf("unmarshal gaussjacobi-singularity-drill: %v\n%s", err, gjWrnOut)
	}
	if gjWrn.Verdict != "WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP" || !gjWrn.GateGaussJacobiSafe {
		t.Fatalf("expected WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP, got %+v", gjWrn)
	}

	gjOKOut := runCLI("gaussjacobi-solve", "--org-id", org.OrgID, "--name", "prod-487th-jacobi-v70")
	var gjOK domain.GaussJacobiPlanRecord
	if err := json.Unmarshal([]byte(gjOKOut), &gjOK); err != nil {
		t.Fatalf("unmarshal gaussjacobi-solve: %v\n%s", err, gjOKOut)
	}
	if gjOK.Verdict != "CERTIFIED_GAUSS_JACOBI_BETA_OPTIMAL" || !gjOK.GateGaussJacobiSafe || !gjOK.MomentExact2NMinus1OK || !gjOK.InteriorNodesBetaMu0SumOK || !gjOK.BeatsUniformMidpointRuleOK {
		t.Fatalf("expected CERTIFIED_GAUSS_JACOBI_BETA_OPTIMAL, got %+v", gjOK)
	}
	gjListOut := runCLI("gaussjacobi-list", "--org-id", org.OrgID)
	if !strings.Contains(gjListOut, gjOK.PlanID) || !strings.Contains(gjListOut, gjBrk.PlanID) {
		t.Fatalf("expected gaussjacobi-list to include plans:\n%s", gjListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V70 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave66#SimonHeavyLightDC7Jacobi487!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave66-dr-restored"), snapBytes, "Wave66#SimonHeavyLightDC7Jacobi487!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSimonProofs,
		domain.TableHeavyEdgeProofs,
		domain.TableKarkkainenSandersScans,
		domain.TableGaussJacobiPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 66 Migration v70 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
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
		document.getElementById('login-email').value = 'wave66-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: 484th Simon Sparse Automaton + `design-token-reactivity` & `form-factor-adaptation`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("simonstrings-sparse-section")

	siUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('simonstrings-sparse-section');
		const scope = document.getElementById('sim-density-root');
		const card = scope?.querySelector('article.rf-w66-card');
		const toggleBtn = sec?.querySelector('.rf-w66-density-toggle');
		const h2 = document.getElementById('sim-heading');
		const padBefore = card ? parseFloat(getComputedStyle(card).paddingTop) : 0;
		toggleBtn?.click();
		const padCompact = card ? parseFloat(getComputedStyle(card).paddingTop) : 0;
		toggleBtn?.click();
		const padAfter = card ? parseFloat(getComputedStyle(card).paddingTop) : 0;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SIMON_SPARSE_AUTOMATON_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_SIMON_BACK_EDGE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_SIMON_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			styleQueryDetected: document.body?.dataset.rfStyleQueries === 'yes',
			densityReactiveOK: Boolean(padCompact > 0 && padBefore > padCompact && Math.abs(padAfter - padBefore) < 0.5),
			balanceWrapOK: Boolean(h2 && getComputedStyle(h2).textWrap === 'balance'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"styleQueryDetected":true`,
		`"densityReactiveOK":true`,
		`"balanceWrapOK":true`,
	} {
		if !strings.Contains(siUI, want) {
			t.Fatalf("missing %s in SimonStrings UI check on /servers: %s", want, siUI)
		}
	}
	saveShot("after-wave66-servers-simonstrings-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers simonstrings")

	// 2. /networking: 485th Heavy-Light Path Decomposition + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("heavyedgepath-hld-section")
	heUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('heavyedgepath-hld-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HEAVY_LIGHT_PATH_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_HEAVY_LIGHT_SEGMENT_CAP'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(heUI, want) {
			t.Fatalf("missing %s in HeavyEdgePath UI check on /networking: %s", want, heUI)
		}
	}
	saveShot("after-wave66-networking-heavyedgepath-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking heavyedgepath")

	// 3. /observability: 486th Difference-Cover DC7 Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("karkkainensanders-dc7-section")
	ksUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('karkkainensanders-dc7-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DC7_DIFFERENCE_COVER_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_DC7_RECURSIVE_TIE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_DC7_DIFFERENCE_COVER_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(ksUI, want) {
			t.Fatalf("missing %s in KarkkainenSanders UI check on /observability: %s", want, ksUI)
		}
	}
	saveShot("after-wave66-observability-karkkainensanders-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability karkkainensanders")

	// 4. /billing: 487th Golub-Welsch Gauss-Jacobi Beta-Singularity Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gaussjacobi-beta-section")
	gjUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gaussjacobi-beta-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_JACOBI_BETA_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_JACOBI_SINGULARITY_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_JACOBI_BUDGET_EXCEEDED'),
			has487Badge: sec?.innerText.includes('487th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has487Badge":true`,
	} {
		if !strings.Contains(gjUI, want) {
			t.Fatalf("missing %s in GaussJacobi UI check on /billing: %s", want, gjUI)
		}
	}
	saveShot("after-wave66-billing-gaussjacobi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gaussjacobi")

	// Mobile 390x844 captures + coarse pointer 44px touch target verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("simonstrings-sparse-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('sim-submit-btn');
		const toggle = document.querySelector('#simonstrings-sparse-section .rf-w66-density-toggle');
		return String(Boolean(
			btn && btn.getBoundingClientRect().height >= 43.5 &&
			toggle && toggle.getBoundingClientRect().height >= 43.5
		));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px coarse-pointer touch targets on 390x844 /servers simonstrings")
	}
	saveShot("after-wave66-servers-simonstrings-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers simonstrings")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("heavyedgepath-hld-section")
	saveShot("after-wave66-networking-heavyedgepath-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking heavyedgepath")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("karkkainensanders-dc7-section")
	saveShot("after-wave66-observability-karkkainensanders-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability karkkainensanders")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gaussjacobi-beta-section")
	saveShot("after-wave66-billing-gaussjacobi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gaussjacobi")

	cdp.assertZeroBrowserErrors(t)
}
