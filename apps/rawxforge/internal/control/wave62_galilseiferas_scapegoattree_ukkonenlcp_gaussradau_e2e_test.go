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

func TestWave62GalilSeiferasScapegoatTreeUkkonenLCPAndGaussRadau(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave62-admin@firstprinciplelab.test",
		"Galil-Seiferas, Scapegoat, Phi-PLCP & Gauss-Radau Architect",
		"FirstPrinciple#2026!",
		"First Principle 471-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "galil-scapegoat-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave62-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave62-cli")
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
	repoDir := filepath.Join(baseDir, "wave62-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave62-galil-scapegoat-api", "fpl/wave62-galil-scapegoat-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 62 GalilSeiferas, ScapegoatTree, UkkonenLCP & GaussRadau", "471 Primitives (Crossing 470 Milestone): Galil-Seiferas O(1), Scapegoat Tree, Phi-PLCP & Gauss-Radau")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "galil-scapegoat-edge-service",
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
		Name:             "Galil Scapegoat Prod",
		Kind:             "production",
		Domain:           "wave62.galilscapegoat.local",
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
	// PILLAR 1: Galil-Seiferas O(1)-Space Certifier (/servers + HostAgent)
	// =========================================================================
	gsBrkOut := runCLI("galilseiferas-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-frame-gls-v66")
	var gsBrk domain.GalilSeiferasProofRecord
	if err := json.Unmarshal([]byte(gsBrkOut), &gsBrk); err != nil {
		t.Fatalf("unmarshal galilseiferas-tamper-drill: %v\n%s", err, gsBrkOut)
	}
	if gsBrk.Verdict != "BREACH_GALIL_SEIFERAS_CRITICAL_TAMPER" || gsBrk.GateGalilSeiferasSafe || !gsBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_GALIL_SEIFERAS_CRITICAL_TAMPER on HostAgent, got %+v", gsBrk)
	}

	gsWrnOut := runCLI("galilseiferas-periodic-drill", "--org-id", org.OrgID, "--name", "periodic-drift-gls-v66")
	var gsWrn domain.GalilSeiferasProofRecord
	if err := json.Unmarshal([]byte(gsWrnOut), &gsWrn); err != nil {
		t.Fatalf("unmarshal galilseiferas-periodic-drill: %v\n%s", err, gsWrnOut)
	}
	if gsWrn.Verdict != "WARN_GALIL_SEIFERAS_PERIODIC_NEAR_CAP" || !gsWrn.GateGalilSeiferasSafe || !gsWrn.HostAgentVerified {
		t.Fatalf("expected WARN_GALIL_SEIFERAS_PERIODIC_NEAR_CAP on HostAgent, got %+v", gsWrn)
	}

	gsOKOut := runCLI("galilseiferas-certify", "--org-id", org.OrgID, "--name", "prod-galilseiferas-v66")
	var gsOK domain.GalilSeiferasProofRecord
	if err := json.Unmarshal([]byte(gsOKOut), &gsOK); err != nil {
		t.Fatalf("unmarshal galilseiferas-certify: %v\n%s", err, gsOKOut)
	}
	if gsOK.Verdict != "CERTIFIED_GALIL_SEIFERAS_CONSTANT_SPACE_CLEAN" || !gsOK.GateGalilSeiferasSafe || !gsOK.HostAgentVerified || !gsOK.ConstantSpaceZeroAllocOK || !gsOK.FourPowerFreeSuffixOK || !gsOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_GALIL_SEIFERAS_CONSTANT_SPACE_CLEAN on HostAgent, got %+v", gsOK)
	}
	gsListOut := runCLI("galilseiferas-list", "--org-id", org.OrgID)
	if !strings.Contains(gsListOut, gsOK.ProofID) || !strings.Contains(gsListOut, gsBrk.ProofID) {
		t.Fatalf("expected galilseiferas-list to include proofs:\n%s", gsListOut)
	}

	// =========================================================================
	// PILLAR 2: Galperin-Rivest Scapegoat Routing Tree (/networking + HostAgent)
	// =========================================================================
	sgBrkOut := runCLI("scapegoattree-breach-drill", "--org-id", org.OrgID, "--name", "skew-cap-sgt-v66")
	var sgBrk domain.ScapegoatTreeProofRecord
	if err := json.Unmarshal([]byte(sgBrkOut), &sgBrk); err != nil {
		t.Fatalf("unmarshal scapegoattree-breach-drill: %v\n%s", err, sgBrkOut)
	}
	if sgBrk.Verdict != "BREACH_SCAPEGOAT_REBUILD_CAP_EXCEEDED" || sgBrk.GateScapegoatSafe || !sgBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_SCAPEGOAT_REBUILD_CAP_EXCEEDED on HostAgent, got %+v", sgBrk)
	}

	sgWrnOut := runCLI("scapegoattree-rebuild-drill", "--org-id", org.OrgID, "--name", "asc-rebuild-sgt-v66")
	var sgWrn domain.ScapegoatTreeProofRecord
	if err := json.Unmarshal([]byte(sgWrnOut), &sgWrn); err != nil {
		t.Fatalf("unmarshal scapegoattree-rebuild-drill: %v\n%s", err, sgWrnOut)
	}
	if sgWrn.Verdict != "WARN_SCAPEGOAT_REBUILD_NEAR_CAP" || !sgWrn.GateScapegoatSafe || !sgWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SCAPEGOAT_REBUILD_NEAR_CAP on HostAgent, got %+v", sgWrn)
	}

	sgOKOut := runCLI("scapegoattree-certify", "--org-id", org.OrgID, "--name", "prod-anycast-sgt-v66")
	var sgOK domain.ScapegoatTreeProofRecord
	if err := json.Unmarshal([]byte(sgOKOut), &sgOK); err != nil {
		t.Fatalf("unmarshal scapegoattree-certify: %v\n%s", err, sgOKOut)
	}
	if sgOK.Verdict != "CERTIFIED_SCAPEGOAT_ALPHA_BALANCED_OPTIMAL" || !sgOK.GateScapegoatSafe || !sgOK.HostAgentVerified || !sgOK.ZeroPerNodeMetadataOK || !sgOK.AlphaHeightBoundOK || !sgOK.SortedInorderExactOK {
		t.Fatalf("expected CERTIFIED_SCAPEGOAT_ALPHA_BALANCED_OPTIMAL on HostAgent, got %+v", sgOK)
	}
	sgListOut := runCLI("scapegoattree-list", "--org-id", org.OrgID)
	if !strings.Contains(sgListOut, sgOK.ProofID) || !strings.Contains(sgListOut, sgBrk.ProofID) {
		t.Fatalf("expected scapegoattree-list to include proofs:\n%s", sgListOut)
	}

	// =========================================================================
	// PILLAR 3 (470th Primitive!): Phi-PLCP + Ukkonen Suffix-Link Scanner (/observability)
	// =========================================================================
	ukBrkOut := runCLI("ukkonenlcp-cascade-drill", "--org-id", org.OrgID, "--name", "cascade-storm-ukl-v66")
	var ukBrk domain.UkkonenLCPScanRecord
	if err := json.Unmarshal([]byte(ukBrkOut), &ukBrk); err != nil {
		t.Fatalf("unmarshal ukkonenlcp-cascade-drill: %v\n%s", err, ukBrkOut)
	}
	if ukBrk.Verdict != "BREACH_UKKONEN_PLCP_CASCADE_CAP" || ukBrk.GateUkkonenLCPSafe {
		t.Fatalf("expected BREACH_UKKONEN_PLCP_CASCADE_CAP, got %+v", ukBrk)
	}

	ukWrnOut := runCLI("ukkonenlcp-repeat-drill", "--org-id", org.OrgID, "--name", "branch-repeat-ukl-v66")
	var ukWrn domain.UkkonenLCPScanRecord
	if err := json.Unmarshal([]byte(ukWrnOut), &ukWrn); err != nil {
		t.Fatalf("unmarshal ukkonenlcp-repeat-drill: %v\n%s", err, ukWrnOut)
	}
	if ukWrn.Verdict != "WARN_UKKONEN_PLCP_REPEAT_NEAR_CAP" || !ukWrn.GateUkkonenLCPSafe {
		t.Fatalf("expected WARN_UKKONEN_PLCP_REPEAT_NEAR_CAP, got %+v", ukWrn)
	}

	ukOKOut := runCLI("ukkonenlcp-scan", "--org-id", org.OrgID, "--name", "prod-470th-ukkonenlcp-v66")
	var ukOK domain.UkkonenLCPScanRecord
	if err := json.Unmarshal([]byte(ukOKOut), &ukOK); err != nil {
		t.Fatalf("unmarshal ukkonenlcp-scan: %v\n%s", err, ukOKOut)
	}
	if ukOK.Verdict != "CERTIFIED_UKKONEN_PLCP_CONSERVATION_CLEAN" || !ukOK.GateUkkonenLCPSafe || !ukOK.PhiPLCPLinearBoundOK || !ukOK.SuffixLinkConservationOK || !ukOK.DualAutomatonSAOracleOK {
		t.Fatalf("expected CERTIFIED_UKKONEN_PLCP_CONSERVATION_CLEAN, got %+v", ukOK)
	}
	ukListOut := runCLI("ukkonenlcp-list", "--org-id", org.OrgID)
	if !strings.Contains(ukListOut, ukOK.ScanID) || !strings.Contains(ukListOut, ukBrk.ScanID) {
		t.Fatalf("expected ukkonenlcp-list to include scans:\n%s", ukListOut)
	}

	// =========================================================================
	// PILLAR 4: Left-Endpoint-Pinned Gauss-Radau R5/R3 Quadrature (/billing)
	// =========================================================================
	grBrkOut := runCLI("gaussradau-breach-drill", "--org-id", org.OrgID, "--name", "overcap-grd-v66")
	var grBrk domain.GaussRadauPlanRecord
	if err := json.Unmarshal([]byte(grBrkOut), &grBrk); err != nil {
		t.Fatalf("unmarshal gaussradau-breach-drill: %v\n%s", err, grBrkOut)
	}
	if grBrk.Verdict != "BREACH_GAUSS_RADAU_BUDGET_EXCEEDED" || grBrk.GateGaussRadauSafe {
		t.Fatalf("expected BREACH_GAUSS_RADAU_BUDGET_EXCEEDED, got %+v", grBrk)
	}

	grWrnOut := runCLI("gaussradau-surge-drill", "--org-id", org.OrgID, "--name", "surge-warn-grd-v66")
	var grWrn domain.GaussRadauPlanRecord
	if err := json.Unmarshal([]byte(grWrnOut), &grWrn); err != nil {
		t.Fatalf("unmarshal gaussradau-surge-drill: %v\n%s", err, grWrnOut)
	}
	if grWrn.Verdict != "WARN_GAUSS_RADAU_SPEND_NEAR_CAP" || !grWrn.GateGaussRadauSafe {
		t.Fatalf("expected WARN_GAUSS_RADAU_SPEND_NEAR_CAP, got %+v", grWrn)
	}

	grOKOut := runCLI("gaussradau-solve", "--org-id", org.OrgID, "--name", "prod-3pool-grd-v66")
	var grOK domain.GaussRadauPlanRecord
	if err := json.Unmarshal([]byte(grOKOut), &grOK); err != nil {
		t.Fatalf("unmarshal gaussradau-solve: %v\n%s", err, grOKOut)
	}
	if grOK.Verdict != "CERTIFIED_GAUSS_RADAU_LEFT_PINNED_OPTIMAL" || !grOK.GateGaussRadauSafe || !grOK.Degree4And8ExactOK || !grOK.LeftEndpointPinnedReuseOK || !grOK.AnalyticExactAgreementOK {
		t.Fatalf("expected CERTIFIED_GAUSS_RADAU_LEFT_PINNED_OPTIMAL, got %+v", grOK)
	}
	grListOut := runCLI("gaussradau-list", "--org-id", org.OrgID)
	if !strings.Contains(grListOut, grOK.PlanID) || !strings.Contains(grListOut, grBrk.PlanID) {
		t.Fatalf("expected gaussradau-list to include plans:\n%s", grListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V66 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave62#GalilScapegoatUkkonenGaussRadau471!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave62-dr-restored"), snapBytes, "Wave62#GalilScapegoatUkkonenGaussRadau471!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGalilSeiferasProofs,
		domain.TableScapegoatTreeProofs,
		domain.TableUkkonenLCPScans,
		domain.TableGaussRadauPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 62 Migration v66 table %s, got %v", tbl, drRep.TableRowCounts)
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
	cdp.call(t, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{
			{"name": "prefers-reduced-motion", "value": "no-preference"},
		},
	})
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave62-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Galil-Seiferas + modern-web-guidance `icons` & `natural-interactions` check
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilseiferas-o1-section")

	gsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('galilseiferas-o1-section');
		const btn = document.getElementById('gls-submit-btn');
		const pill = sec?.querySelector('.rf-w62-verdict-pill');
		const strip = sec?.querySelector('.rf-w62-snap-strip');
		const beforeCS = pill ? getComputedStyle(pill, '::before') : null;
		const stripCS = strip ? getComputedStyle(strip) : null;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GALIL_SEIFERAS_CONSTANT_SPACE_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_GALIL_SEIFERAS_PERIODIC_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GALIL_SEIFERAS_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			cssIconOK: Boolean(
				btn &&
				beforeCS &&
				beforeCS.display === 'inline-block' &&
				beforeCS.pointerEvents === 'none' &&
				beforeCS.forcedColorAdjust === 'none'
			),
			naturalSnapOK: Boolean(
				strip &&
				strip.getAttribute('role') === 'region' &&
				strip.getAttribute('tabindex') === '0' &&
				stripCS && stripCS.scrollSnapType.includes('mandatory')
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"cssIconOK":true`,
		`"naturalSnapOK":true`,
	} {
		if !strings.Contains(gsUI, want) {
			t.Fatalf("missing %s in GalilSeiferas UI check on /servers: %s", want, gsUI)
		}
	}
	saveShot("after-wave62-servers-galilseiferas-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers galilseiferas")

	// 2. /networking: Galperin-Rivest Scapegoat Tree + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("scapegoattree-alpha-section")
	sgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('scapegoattree-alpha-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SCAPEGOAT_ALPHA_BALANCED_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SCAPEGOAT_REBUILD_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_SCAPEGOAT_REBUILD_CAP_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(sgUI, want) {
			t.Fatalf("missing %s in ScapegoatTree UI check on /networking: %s", want, sgUI)
		}
	}
	saveShot("after-wave62-networking-scapegoattree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking scapegoattree")

	// 3. /observability: 470th Primitive — Phi-PLCP + Ukkonen Suffix-Link Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("ukkonenlcp-phi-section")
	ukUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('ukkonenlcp-phi-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_UKKONEN_PLCP_CONSERVATION_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_UKKONEN_PLCP_REPEAT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_UKKONEN_PLCP_CASCADE_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(ukUI, want) {
			t.Fatalf("missing %s in UkkonenLCP UI check on /observability: %s", want, ukUI)
		}
	}
	saveShot("after-wave62-observability-ukkonenlcp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability ukkonenlcp")

	// 4. /billing: Left-Endpoint-Pinned Gauss-Radau R5/R3 Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gaussradau-leftpin-section")
	grUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gaussradau-leftpin-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_RADAU_LEFT_PINNED_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_RADAU_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_RADAU_BUDGET_EXCEEDED'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(grUI, want) {
			t.Fatalf("missing %s in GaussRadau UI check on /billing: %s", want, grUI)
		}
	}
	saveShot("after-wave62-billing-gaussradau-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gaussradau")

	// Mobile 390x844 captures + swipeable CSS scroll-snap & touch target verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilseiferas-o1-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('gls-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target on 390x844 /servers galilseiferas")
	}
	saveShot("after-wave62-servers-galilseiferas-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers galilseiferas")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("scapegoattree-alpha-section")
	saveShot("after-wave62-networking-scapegoattree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking scapegoattree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("ukkonenlcp-phi-section")
	saveShot("after-wave62-observability-ukkonenlcp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability ukkonenlcp")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gaussradau-leftpin-section")
	saveShot("after-wave62-billing-gaussradau-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gaussradau")

	cdp.assertZeroBrowserErrors(t)
}
