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

func TestWave63ApostolicoWBTreeDC3SkewAndFilonQuad(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave63-admin@firstprinciplelab.test",
		"Apostolico, WBTree, DC3/Skew & Filon 475 Architect",
		"FirstPrinciple#2026!",
		"First Principle 475-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "apostolico-wbtree-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave63-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave63-cli")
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
	repoDir := filepath.Join(baseDir, "wave63-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave63-apostolico-wbtree-api", "fpl/wave63-apostolico-wbtree-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 63 Apostolico, WBTree, DC3Skew & FilonQuad", "475-Primitive Milestone: Apostolico 3N/2, Weight-Balanced Tree, DC3/Skew & Filon Quadrature")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "apostolico-wbtree-edge-service",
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
		Name:             "Apostolico WBTree Prod",
		Kind:             "production",
		Domain:           "wave63.apostolicowbtree.local",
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
	// PILLAR 1 (472nd): Apostolico-Crochemore 3N/2 Certifier (/servers + HostAgent)
	// =========================================================================
	apBrkOut := runCLI("apostolico-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-apc-v67")
	var apBrk domain.ApostolicoProofRecord
	if err := json.Unmarshal([]byte(apBrkOut), &apBrk); err != nil {
		t.Fatalf("unmarshal apostolico-tamper-drill: %v\n%s", err, apBrkOut)
	}
	if apBrk.Verdict != "BREACH_APOSTOLICO_CRITICAL_TAMPER" || apBrk.GateApostolicoSafe || !apBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_APOSTOLICO_CRITICAL_TAMPER on HostAgent, got %+v", apBrk)
	}

	apWrnOut := runCLI("apostolico-border-drill", "--org-id", org.OrgID, "--name", "border-warn-apc-v67")
	var apWrn domain.ApostolicoProofRecord
	if err := json.Unmarshal([]byte(apWrnOut), &apWrn); err != nil {
		t.Fatalf("unmarshal apostolico-border-drill: %v\n%s", err, apWrnOut)
	}
	if apWrn.Verdict != "WARN_APOSTOLICO_BORDER_NEAR_CAP" || !apWrn.GateApostolicoSafe || !apWrn.HostAgentVerified {
		t.Fatalf("expected WARN_APOSTOLICO_BORDER_NEAR_CAP on HostAgent, got %+v", apWrn)
	}

	apOKOut := runCLI("apostolico-certify", "--org-id", org.OrgID, "--name", "prod-apostolico-v67")
	var apOK domain.ApostolicoProofRecord
	if err := json.Unmarshal([]byte(apOKOut), &apOK); err != nil {
		t.Fatalf("unmarshal apostolico-certify: %v\n%s", err, apOKOut)
	}
	if apOK.Verdict != "CERTIFIED_APOSTOLICO_3N2_BOUND_CLEAN" || !apOK.GateApostolicoSafe || !apOK.HostAgentVerified || !apOK.ThreeHalvesNBoundOK || !apOK.TaggedKMPTableValidOK || !apOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_APOSTOLICO_3N2_BOUND_CLEAN on HostAgent, got %+v", apOK)
	}
	apListOut := runCLI("apostolico-list", "--org-id", org.OrgID)
	if !strings.Contains(apListOut, apOK.ProofID) || !strings.Contains(apListOut, apBrk.ProofID) {
		t.Fatalf("expected apostolico-list to include proofs:\n%s", apListOut)
	}

	// =========================================================================
	// PILLAR 2 (473rd): Weight-Balanced (Delta=3, Gamma=2) Tree (/networking + HostAgent)
	// =========================================================================
	wbBrkOut := runCLI("wbtree-breach-drill", "--org-id", org.OrgID, "--name", "churn-cap-wbt-v67")
	var wbBrk domain.WBTreeProofRecord
	if err := json.Unmarshal([]byte(wbBrkOut), &wbBrk); err != nil {
		t.Fatalf("unmarshal wbtree-breach-drill: %v\n%s", err, wbBrkOut)
	}
	if wbBrk.Verdict != "BREACH_WBTREE_ROTATION_CAP_EXCEEDED" || wbBrk.GateWBTreeSafe || !wbBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_WBTREE_ROTATION_CAP_EXCEEDED on HostAgent, got %+v", wbBrk)
	}

	wbWrnOut := runCLI("wbtree-rotation-drill", "--org-id", org.OrgID, "--name", "burst-rot-wbt-v67")
	var wbWrn domain.WBTreeProofRecord
	if err := json.Unmarshal([]byte(wbWrnOut), &wbWrn); err != nil {
		t.Fatalf("unmarshal wbtree-rotation-drill: %v\n%s", err, wbWrnOut)
	}
	if wbWrn.Verdict != "WARN_WBTREE_ROTATION_NEAR_CAP" || !wbWrn.GateWBTreeSafe || !wbWrn.HostAgentVerified {
		t.Fatalf("expected WARN_WBTREE_ROTATION_NEAR_CAP on HostAgent, got %+v", wbWrn)
	}

	wbOKOut := runCLI("wbtree-certify", "--org-id", org.OrgID, "--name", "prod-anycast-wbt-v67")
	var wbOK domain.WBTreeProofRecord
	if err := json.Unmarshal([]byte(wbOKOut), &wbOK); err != nil {
		t.Fatalf("unmarshal wbtree-certify: %v\n%s", err, wbOKOut)
	}
	if wbOK.Verdict != "CERTIFIED_WBTREE_DELTA3_GAMMA2_OPTIMAL" || !wbOK.GateWBTreeSafe || !wbOK.HostAgentVerified || !wbOK.DeltaThreeWeightBoundOK || !wbOK.SubtreeSizeExactOK || !wbOK.RankSelectBijectionOK {
		t.Fatalf("expected CERTIFIED_WBTREE_DELTA3_GAMMA2_OPTIMAL on HostAgent, got %+v", wbOK)
	}
	wbListOut := runCLI("wbtree-list", "--org-id", org.OrgID)
	if !strings.Contains(wbListOut, wbOK.ProofID) || !strings.Contains(wbListOut, wbBrk.ProofID) {
		t.Fatalf("expected wbtree-list to include proofs:\n%s", wbListOut)
	}

	// =========================================================================
	// PILLAR 3 (474th): Karkkainen-Sanders DC3 / Skew Modulo-3 Scanner (/observability)
	// =========================================================================
	dcBrkOut := runCLI("dc3skew-cascade-drill", "--org-id", org.OrgID, "--name", "split-cover-dc3-v67")
	var dcBrk domain.DC3SkewScanRecord
	if err := json.Unmarshal([]byte(dcBrkOut), &dcBrk); err != nil {
		t.Fatalf("unmarshal dc3skew-cascade-drill: %v\n%s", err, dcBrkOut)
	}
	if dcBrk.Verdict != "BREACH_DC3_SKEW_CASCADE_CAP" || dcBrk.GateDC3SkewSafe {
		t.Fatalf("expected BREACH_DC3_SKEW_CASCADE_CAP, got %+v", dcBrk)
	}

	dcWrnOut := runCLI("dc3skew-mod3-drill", "--org-id", org.OrgID, "--name", "mod3-retry-dc3-v67")
	var dcWrn domain.DC3SkewScanRecord
	if err := json.Unmarshal([]byte(dcWrnOut), &dcWrn); err != nil {
		t.Fatalf("unmarshal dc3skew-mod3-drill: %v\n%s", err, dcWrnOut)
	}
	if dcWrn.Verdict != "WARN_DC3_SKEW_MOD3_NEAR_CAP" || !dcWrn.GateDC3SkewSafe {
		t.Fatalf("expected WARN_DC3_SKEW_MOD3_NEAR_CAP, got %+v", dcWrn)
	}

	dcOKOut := runCLI("dc3skew-scan", "--org-id", org.OrgID, "--name", "prod-dc3skew-v67")
	var dcOK domain.DC3SkewScanRecord
	if err := json.Unmarshal([]byte(dcOKOut), &dcOK); err != nil {
		t.Fatalf("unmarshal dc3skew-scan: %v\n%s", err, dcOKOut)
	}
	if dcOK.Verdict != "CERTIFIED_DC3_SKEW_MOD3_LINEAR_CLEAN" || !dcOK.GateDC3SkewSafe || !dcOK.CoverMod3PartitionOK || !dcOK.SuffixPermutationValidOK || !dcOK.DirectSortOracleExactOK {
		t.Fatalf("expected CERTIFIED_DC3_SKEW_MOD3_LINEAR_CLEAN, got %+v", dcOK)
	}
	dcListOut := runCLI("dc3skew-list", "--org-id", org.OrgID)
	if !strings.Contains(dcListOut, dcOK.ScanID) || !strings.Contains(dcListOut, dcBrk.ScanID) {
		t.Fatalf("expected dc3skew-list to include scans:\n%s", dcListOut)
	}

	// =========================================================================
	// PILLAR 4 (475th MILESTONE!): Filon Oscillatory Quadrature (/billing)
	// =========================================================================
	fqBrkOut := runCLI("filonquad-breach-drill", "--org-id", org.OrgID, "--name", "overcap-flq-475")
	var fqBrk domain.FilonQuadPlanRecord
	if err := json.Unmarshal([]byte(fqBrkOut), &fqBrk); err != nil {
		t.Fatalf("unmarshal filonquad-breach-drill: %v\n%s", err, fqBrkOut)
	}
	if fqBrk.Verdict != "BREACH_FILON_BUDGET_EXCEEDED" || fqBrk.GateFilonQuadSafe {
		t.Fatalf("expected BREACH_FILON_BUDGET_EXCEEDED, got %+v", fqBrk)
	}

	fqWrnOut := runCLI("filonquad-harmonic-drill", "--org-id", org.OrgID, "--name", "harmonic-warn-flq-475")
	var fqWrn domain.FilonQuadPlanRecord
	if err := json.Unmarshal([]byte(fqWrnOut), &fqWrn); err != nil {
		t.Fatalf("unmarshal filonquad-harmonic-drill: %v\n%s", err, fqWrnOut)
	}
	if fqWrn.Verdict != "WARN_FILON_SPEND_NEAR_CAP" || !fqWrn.GateFilonQuadSafe {
		t.Fatalf("expected WARN_FILON_SPEND_NEAR_CAP, got %+v", fqWrn)
	}

	fqOKOut := runCLI("filonquad-solve", "--org-id", org.OrgID, "--name", "prod-475th-filon-v67")
	var fqOK domain.FilonQuadPlanRecord
	if err := json.Unmarshal([]byte(fqOKOut), &fqOK); err != nil {
		t.Fatalf("unmarshal filonquad-solve: %v\n%s", err, fqOKOut)
	}
	if fqOK.Verdict != "CERTIFIED_FILON_OSCILLATORY_OPTIMAL" || !fqOK.GateFilonQuadSafe || !fqOK.HighFreqQuadraticExactOK || !fqOK.ZeroThetaSimpsonLimitOK || !fqOK.BeatsNaiveSimpsonGridOK {
		t.Fatalf("expected CERTIFIED_FILON_OSCILLATORY_OPTIMAL, got %+v", fqOK)
	}
	fqListOut := runCLI("filonquad-list", "--org-id", org.OrgID)
	if !strings.Contains(fqListOut, fqOK.PlanID) || !strings.Contains(fqListOut, fqBrk.PlanID) {
		t.Fatalf("expected filonquad-list to include plans:\n%s", fqListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V67 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave63#ApostolicoWBTreeDC3Filon475!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave63-dr-restored"), snapBytes, "Wave63#ApostolicoWBTreeDC3Filon475!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableApostolicoProofs,
		domain.TableWBTreeProofs,
		domain.TableDC3SkewScans,
		domain.TableFilonQuadPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 63 Migration v67 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave63-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Apostolico-Crochemore + modern-web-guidance `precise-text-alignment` & `carousel-snap-highlights`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("apostolico-3n2-section")

	apUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('apostolico-3n2-section');
		const heading = document.getElementById('apc-heading');
		const btnTxt = sec?.querySelector('.rf-w63-btn-text');
		const carousel = sec?.querySelector('.rf-w63-carousel');
		const item = carousel?.querySelector('.rf-w63-carousel-item');
		const card = item?.querySelector('.rf-w63-carousel-card');
		const carouselCS = carousel ? getComputedStyle(carousel) : null;
		const itemCS = item ? getComputedStyle(item) : null;
		const nonInteractiveOK = Boolean(carousel && carousel.querySelectorAll('a, button, input, select, textarea').length === 0);
		let textBoxCSSAuthoredOK = false;
		for (const sheet of document.styleSheets) {
			try {
				for (const r of sheet.cssRules || []) {
					if (r.cssText && r.cssText.includes('.rf-w63-trim-both') && (r.cssText.includes('text-box') || CSS.supports('text-box-trim', 'trim-both') === false)) {
						textBoxCSSAuthoredOK = true;
					}
				}
			} catch {}
		}
		const trimSupported = typeof CSS !== 'undefined' && CSS.supports('text-box-trim', 'trim-both');
		const trimComputedOK = !trimSupported || (btnTxt && getComputedStyle(btnTxt).textBoxTrim === 'trim-both' && heading && getComputedStyle(heading).textBoxTrim === 'trim-start');
		const scrollStateSupported = typeof CSS !== 'undefined' && CSS.supports('container-type', 'scroll-state');
		const scrollStateOK = scrollStateSupported
			? Boolean(itemCS && itemCS.containerType.includes('scroll-state'))
			: Boolean(item && card);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_APOSTOLICO_3N2_BOUND_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_APOSTOLICO_BORDER_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_APOSTOLICO_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			preciseTextOK: Boolean(textBoxCSSAuthoredOK && trimComputedOK),
			carouselSnapOK: Boolean(
				carousel &&
				carousel.getAttribute('role') === 'region' &&
				carousel.getAttribute('tabindex') === '0' &&
				carouselCS && carouselCS.scrollSnapType.includes('mandatory') &&
				nonInteractiveOK &&
				scrollStateOK
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"preciseTextOK":true`,
		`"carouselSnapOK":true`,
	} {
		if !strings.Contains(apUI, want) {
			t.Fatalf("missing %s in Apostolico UI check on /servers: %s", want, apUI)
		}
	}
	saveShot("after-wave63-servers-apostolico-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers apostolico")

	// 2. /networking: Weight-Balanced (Delta=3, Gamma=2) Tree + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("wbtree-adams-section")
	wbUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('wbtree-adams-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_WBTREE_DELTA3_GAMMA2_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_WBTREE_ROTATION_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_WBTREE_ROTATION_CAP_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(wbUI, want) {
			t.Fatalf("missing %s in WBTree UI check on /networking: %s", want, wbUI)
		}
	}
	saveShot("after-wave63-networking-wbtree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking wbtree")

	// 3. /observability: Karkkainen-Sanders DC3 / Skew Modulo-3 Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("dc3skew-mod3-section")
	dcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dc3skew-mod3-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DC3_SKEW_MOD3_LINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_DC3_SKEW_MOD3_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_DC3_SKEW_CASCADE_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(dcUI, want) {
			t.Fatalf("missing %s in DC3Skew UI check on /observability: %s", want, dcUI)
		}
	}
	saveShot("after-wave63-observability-dc3skew-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability dc3skew")

	// 4. /billing: 475th RawGo Primitive Milestone — Filon Oscillatory Trigonometric Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("filonquad-oscillatory-section")
	fqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('filonquad-oscillatory-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_FILON_OSCILLATORY_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_FILON_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_FILON_BUDGET_EXCEEDED'),
			has475Badge: sec?.innerText.includes('475th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has475Badge":true`,
	} {
		if !strings.Contains(fqUI, want) {
			t.Fatalf("missing %s in FilonQuad UI check on /billing: %s", want, fqUI)
		}
	}
	saveShot("after-wave63-billing-filonquad-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing filonquad")

	// Mobile 390x844 captures + touch target & carousel verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("apostolico-3n2-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('apc-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target on 390x844 /servers apostolico")
	}
	saveShot("after-wave63-servers-apostolico-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers apostolico")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("wbtree-adams-section")
	saveShot("after-wave63-networking-wbtree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking wbtree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("dc3skew-mod3-section")
	saveShot("after-wave63-observability-dc3skew-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability dc3skew")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("filonquad-oscillatory-section")
	saveShot("after-wave63-billing-filonquad-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing filonquad")

	cdp.assertZeroBrowserErrors(t)
}
