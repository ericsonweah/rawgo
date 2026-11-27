package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func TestWave92ColussiHancartGoldbergTarjanRadix590thMilestoneMainLorentzSquaresAndBrezinskiLevin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v96")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave92@firstprinciplelab.test",
		"Wave 92 590th Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 92 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave92-host-592", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 92 Project", "589..592 (590th Milestone!)")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w92-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 92 Prod", Kind: "production", Domain: "w92.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave92-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w92-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("build CLI: %v\n%s", berr, string(out))
	}

	runCLI := func(sub string, extra ...string) map[string]any {
		t.Helper()
		args := append([]string{sub, "--server", baseURL, "--token", rawAPIToken, "--org-id", org.OrgID}, extra...)
		out, cerr := exec.CommandContext(ctx, cliBin, args...).CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %s failed: %v\n%s", sub, cerr, string(out))
		}
		var doc map[string]any
		if uerr := json.Unmarshal(out, &doc); uerr != nil {
			t.Fatalf("CLI %s invalid JSON: %v\n%s", sub, uerr, string(out))
		}
		return doc
	}

	// 1. 589th ColussiHancart CLI drills (end on clean so latest badge is 99%)
	if chWarn := runCLI("colussihancart-warn-drill", "--name", "warn-589th-colussihancart"); chWarn["verdict"] != "COLUSSI_HANCART_DRIFT_WARN" {
		t.Fatalf("unexpected colussihancart-warn-drill: %+v", chWarn)
	}
	if chBreach := runCLI("colussihancart-breach-drill", "--name", "breach-589th-colussihancart"); chBreach["verdict"] != "COLUSSI_HANCART_BREACH" {
		t.Fatalf("unexpected colussihancart-breach-drill: %+v", chBreach)
	}
	chPass := runCLI("colussihancart-certify", "--name", "alpha-589th-colussihancart")
	if chPass["verdict"] != "COLUSSI_HANCART_VERIFIED" || chPass["host_agent_verified"] != true || int(chPass["primitive_ordinal"].(float64)) != 589 {
		t.Fatalf("unexpected colussihancart-certify: %+v", chPass)
	}
	if chList := runCLI("colussihancart-list"); len(chList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 colussihancart proofs, got %+v", chList)
	}

	// 2. 590th GoldbergTarjanRadix (590th Milestone!) CLI drills
	if gtWarn := runCLI("goldbergtarjanradix-margin-drill", "--name", "warn-590th-goldbergtarjan"); gtWarn["verdict"] != "GOLDBERG_TARJAN_BUDGET_WARN" {
		t.Fatalf("unexpected goldbergtarjanradix-margin-drill: %+v", gtWarn)
	}
	if gtChoke := runCLI("goldbergtarjanradix-choke-drill", "--name", "breach-590th-goldbergtarjan"); gtChoke["verdict"] != "GOLDBERG_TARJAN_COST_BREACH" {
		t.Fatalf("unexpected goldbergtarjanradix-choke-drill: %+v", gtChoke)
	}
	gtPass := runCLI("goldbergtarjanradix-certify", "--name", "milestone-590th-goldbergtarjan")
	if gtPass["verdict"] != "GOLDBERG_TARJAN_590TH_OPTIMAL" ||
		gtPass["host_agent_verified"] != true ||
		gtPass["milestone_590_reached"] != true ||
		int(gtPass["primitive_ordinal"].(float64)) != 590 {
		t.Fatalf("unexpected goldbergtarjanradix-certify (590th Milestone!): %+v", gtPass)
	}
	if gtList := runCLI("goldbergtarjanradix-list"); len(gtList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 goldbergtarjanradix proofs, got %+v", gtList)
	}

	// 3. 591st MainLorentzSquares CLI drills
	if mlWarn := runCLI("mainlorentzsquares-drift-drill", "--name", "warn-591st-mainlorentz"); mlWarn["verdict"] != "MAIN_LORENTZ_TANDEM_WARN" {
		t.Fatalf("unexpected mainlorentzsquares-drift-drill: %+v", mlWarn)
	}
	if mlStorm := runCLI("mainlorentzsquares-storm-drill", "--name", "storm-591st-mainlorentz"); mlStorm["verdict"] != "MAIN_LORENTZ_TANDEM_STORM" {
		t.Fatalf("unexpected mainlorentzsquares-storm-drill: %+v", mlStorm)
	}
	mlPass := runCLI("mainlorentzsquares-scan", "--name", "prod-591st-mainlorentz")
	if mlPass["verdict"] != "MAIN_LORENTZ_SQUARE_FREE_HEALTHY" || int(mlPass["primitive_ordinal"].(float64)) != 591 {
		t.Fatalf("unexpected mainlorentzsquares-scan: %+v", mlPass)
	}
	if mlList := runCLI("mainlorentzsquares-list"); len(mlList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 mainlorentzsquares scans, got %+v", mlList)
	}

	// 4. 592nd BrezinskiLevin CLI drills
	if blWarn := runCLI("brezinskilevin-margin-drill", "--name", "warn-592nd-brezinskilevin"); blWarn["verdict"] != "BREZINSKI_E_DRIFT_WARN" {
		t.Fatalf("unexpected brezinskilevin-margin-drill: %+v", blWarn)
	}
	if blCap := runCLI("brezinskilevin-overcap-drill", "--name", "breach-592nd-brezinskilevin"); blCap["verdict"] != "BREZINSKI_E_BUDGET_BREACH" {
		t.Fatalf("unexpected brezinskilevin-overcap-drill: %+v", blCap)
	}
	blPass := runCLI("brezinskilevin-solve", "--name", "prod-592nd-brezinskilevin")
	if blPass["verdict"] != "BREZINSKI_E_EQUILIBRIUM" || int(blPass["primitive_ordinal"].(float64)) != 592 {
		t.Fatalf("unexpected brezinskilevin-solve: %+v", blPass)
	}
	if blList := runCLI("brezinskilevin-list"); len(blList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 brezinskilevin plans, got %+v", blList)
	}

	// 5. Schema v96 .rfdr Disaster-Recovery Snapshot Export & Clean Restore
	passphrase := "Wave92SchemaV96#590thMilestonePass!"
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytes, passphrase)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableColussiHancartProofs,
		domain.TableGoldbergTarjanRadixProofs,
		domain.TableMainLorentzSquaresScans,
		domain.TableBrezinskiLevinPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %+v", tbl, repDR.TableRowCounts)
		}
	}

	// 6. Real Chrome Desktop (1440x900) & Mobile (390x844) UI + MWG Verification
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, derr := base64.StdEncoding.DecodeString(parsed.Data); derr == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	scrollSection := func(secID string, isDesktop bool) {
		t.Helper()
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+secID+`');
			if (!el) return 'missing';
			el.style.contentVisibility = 'visible';
			if (`+func() string {
			if isDesktop {
				return "true"
			}
			return "false"
		}()+`) {
				el.scrollIntoView({ block: 'center', behavior: 'instant' });
			} else {
				const tabs = el.querySelector('ul.rf-w92-anchor-tabs') || el;
				tabs.scrollIntoView({ block: 'center', behavior: 'instant' });
			}
			return 'ok';
		})()`)
		time.Sleep(120 * time.Millisecond)
	}

	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sw = document.documentElement.scrollWidth;
			const cw = document.documentElement.clientWidth;
			const bt = document.body.innerText.includes('\x60');
			return JSON.stringify({ overflow: sw > cw + 1, sw, cw, backticks: bt });
		})()`)
		if !strings.Contains(res, `"overflow":false`) || !strings.Contains(res, `"backticks":false`) {
			t.Fatalf("%s failed layout/backtick invariant: %s", label, res)
		}
	}

	verifyWave92Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. spinner: indeterminate <progress> without value attribute, conic-gradient + animation
			const spin = sec.querySelector('progress.rf-w92-spinner');
			const spinCS = spin ? getComputedStyle(spin) : null;
			const spinnerOK = Boolean(spin && spinCS) &&
				!spin.hasAttribute('value') &&
				spin.matches(':indeterminate') &&
				spinCS.borderRadius === '50%' &&
				spinCS.backgroundImage.includes('gradient');

			// 2. dynamic-sibling-animations: 3 staggered items with non-empty animationName (or reduced-motion)
			const staggerItems = [...sec.querySelectorAll('.rf-w92-stagger-list > .rf-w92-stagger-item')];
			const staggerOK = staggerItems.length === 3 &&
				(window.matchMedia('(prefers-reduced-motion: reduce)').matches ||
				 (getComputedStyle(staggerItems[0]).animationDelay !== getComputedStyle(staggerItems[1]).animationDelay));

			// 3. anchor-positioning-tab-underline: ul::before border-block-end + interactive tab switching + restore
			const tablist = sec.querySelector('ul.rf-w92-anchor-tabs[role="tablist"]');
			const tabs = tablist ? [...tablist.querySelectorAll('button[role="tab"]')] : [];
			let tabsOK = false;
			if (tablist && tabs.length === 2) {
				const beforeCS = getComputedStyle(tablist, '::before');
				const hasUnderline = beforeCS.borderBottomStyle === 'solid' || parseFloat(getComputedStyle(tabs[0].closest('li')).borderBottomWidth) > 0;
				tabs[1].click();
				const switched = tabs[1].getAttribute('aria-selected') === 'true' && tabs[1].closest('li').classList.contains('active');
				tabs[0].click(); // restore Ledger view for screenshot
				const restored = tabs[0].getAttribute('aria-selected') === 'true' && tabs[0].closest('li').classList.contains('active');
				tabsOK = hasUnderline && switched && restored;
			}

			// 4. copy-button: command="--copy", commandfor, external sibling role="status" hidden via opacity (not display:none/visibility:hidden), never disabled
			const copyBtn = sec.querySelector('button.rf-w92-copy-btn[command="--copy"]');
			const tip = copyBtn ? copyBtn.nextElementSibling : null;
			const targetId = copyBtn ? copyBtn.getAttribute('commandfor') : '';
			const targetEl = targetId ? document.getElementById(targetId) : null;
			const tipCS = tip ? getComputedStyle(tip) : null;
			const copyOK = Boolean(copyBtn && tip && targetEl && tipCS) &&
				copyBtn.type === 'button' &&
				!copyBtn.disabled &&
				Boolean(copyBtn.getAttribute('aria-label')) &&
				tip.getAttribute('role') === 'status' &&
				!copyBtn.contains(tip) &&
				tipCS.display !== 'none' &&
				tipCS.visibility !== 'hidden';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				spinnerOK,
				staggerOK,
				tabsOK,
				copyOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"spinnerOK":true`,
			`"staggerOK":true`,
			`"tabsOK":true`,
			`"copyOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 92 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave92@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussihancart-lsm-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave92Section("colussihancart-lsm-section", "COLUSSI_HANCART_VERIFIED", true)
	saveShot("after-wave92-servers-colussihancart-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergtarjanradix-flow-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave92Section("goldbergtarjanradix-flow-section", "GOLDBERG_TARJAN_590TH_OPTIMAL", true)
	saveShot("after-wave92-networking-goldbergtarjanradix-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentzsquares-scan-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave92Section("mainlorentzsquares-scan-section", "MAIN_LORENTZ_SQUARE_FREE_HEALTHY", true)
	saveShot("after-wave92-observability-mainlorentzsquares-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskilevin-series-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave92Section("brezinskilevin-series-section", "BREZINSKI_E_EQUILIBRIUM", true)
	saveShot("after-wave92-billing-brezinskilevin-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussihancart-lsm-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave92Section("colussihancart-lsm-section", "COLUSSI_HANCART_VERIFIED", false)
	saveShot("after-wave92-servers-colussihancart-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergtarjanradix-flow-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave92Section("goldbergtarjanradix-flow-section", "GOLDBERG_TARJAN_590TH_OPTIMAL", false)
	saveShot("after-wave92-networking-goldbergtarjanradix-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentzsquares-scan-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave92Section("mainlorentzsquares-scan-section", "MAIN_LORENTZ_SQUARE_FREE_HEALTHY", false)
	saveShot("after-wave92-observability-mainlorentzsquares-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskilevin-series-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave92Section("brezinskilevin-series-section", "BREZINSKI_E_EQUILIBRIUM", false)
	saveShot("after-wave92-billing-brezinskilevin-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
