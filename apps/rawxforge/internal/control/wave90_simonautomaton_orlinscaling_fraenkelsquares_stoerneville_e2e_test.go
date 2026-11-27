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

func TestWave90SimonAutomatonOrlinScalingFraenkelSquaresAndStoerNeville(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v94")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave90@firstprinciplelab.test",
		"Wave 90 584th Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 90 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave90-host-584", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 90 Project", "581..584")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w90-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 90 Prod", Kind: "production", Domain: "w90.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave90-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w90-cli")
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

	// 1. 581st SimonAutomaton CLI drills
	smPass := runCLI("simonautomaton-certify", "--name", "alpha-581st-simonautomaton")
	if smPass["verdict"] != "OPTIMAL" || smPass["host_agent_verified"] != true || int(smPass["primitive_ordinal"].(float64)) != 581 {
		t.Fatalf("unexpected simonautomaton-certify: %+v", smPass)
	}
	if smWarn := runCLI("simonautomaton-warn-drill", "--name", "warn-581st-simonautomaton"); smWarn["verdict"] != "DEGRADED_DRIFT" {
		t.Fatalf("unexpected simonautomaton-warn-drill: %+v", smWarn)
	}
	if smBreach := runCLI("simonautomaton-breach-drill", "--name", "zeta-581st-simonautomaton"); smBreach["verdict"] != "BREACH_DETECTED" {
		t.Fatalf("unexpected simonautomaton-breach-drill: %+v", smBreach)
	}
	if smList := runCLI("simonautomaton-list"); len(smList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 simonautomaton proofs, got %+v", smList)
	}

	// 2. 582nd OrlinScaling CLI drills
	osPass := runCLI("orlinscaling-certify", "--name", "alpha-582nd-orlinscaling")
	if osPass["verdict"] != "OPTIMAL" || osPass["host_agent_verified"] != true || int(osPass["primitive_ordinal"].(float64)) != 582 {
		t.Fatalf("unexpected orlinscaling-certify: %+v", osPass)
	}
	if osWarn := runCLI("orlinscaling-margin-drill", "--name", "margin-582nd-orlinscaling"); osWarn["verdict"] != "MARGINAL_CUT_HEADROOM" {
		t.Fatalf("unexpected orlinscaling-margin-drill: %+v", osWarn)
	}
	if osChoke := runCLI("orlinscaling-choke-drill", "--name", "zeta-582nd-orlinscaling"); osChoke["verdict"] != "CUT_SATURATED_BREACH" {
		t.Fatalf("unexpected orlinscaling-choke-drill: %+v", osChoke)
	}
	if osList := runCLI("orlinscaling-list"); len(osList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 orlinscaling proofs, got %+v", osList)
	}

	// 3. 583rd FraenkelSquares CLI drills
	fkPass := runCLI("fraenkelsquares-scan", "--name", "prod-583rd-fraenkelsquares")
	if fkPass["verdict"] != "CLEAN" || int(fkPass["primitive_ordinal"].(float64)) != 583 {
		t.Fatalf("unexpected fraenkelsquares-scan: %+v", fkPass)
	}
	if fkWarn := runCLI("fraenkelsquares-drift-drill", "--name", "warn-583rd-fraenkelsquares"); fkWarn["verdict"] != "MILD_TANDEM_DRIFT" {
		t.Fatalf("unexpected fraenkelsquares-drift-drill: %+v", fkWarn)
	}
	if fkStorm := runCLI("fraenkelsquares-storm-drill", "--name", "storm-583rd-fraenkelsquares"); fkStorm["verdict"] != "SQUARE_CASCADE_BREACH" {
		t.Fatalf("unexpected fraenkelsquares-storm-drill: %+v", fkStorm)
	}
	if fkList := runCLI("fraenkelsquares-list"); len(fkList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 fraenkelsquares scans, got %+v", fkList)
	}

	// 4. 584th StoerNeville CLI drills
	snPass := runCLI("stoerneville-solve", "--name", "prod-584th-stoerneville")
	if snPass["verdict"] != "EQUILIBRIUM_CERTIFIED" || int(snPass["primitive_ordinal"].(float64)) != 584 {
		t.Fatalf("unexpected stoerneville-solve: %+v", snPass)
	}
	if snWarn := runCLI("stoerneville-margin-drill", "--name", "warn-584th-stoerneville"); snWarn["verdict"] != "ELEVATED_QUADRATURE_WARN" {
		t.Fatalf("unexpected stoerneville-margin-drill: %+v", snWarn)
	}
	if snBreach := runCLI("stoerneville-overcap-drill", "--name", "overcap-584th-stoerneville"); snBreach["verdict"] != "BUDGET_CAP_BREACH" {
		t.Fatalf("unexpected stoerneville-overcap-drill: %+v", snBreach)
	}
	if snList := runCLI("stoerneville-list"); len(snList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 stoerneville plans, got %+v", snList)
	}

	// 5. Schema v94 AES-256-GCM .rfdr Snapshot Export & Clean Restore Verification
	rfdrBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave90SchemaV94#584Primitives!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, rfdrBytes, "Wave90SchemaV94#584Primitives!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSimonAutomatonProofs,
		domain.TableOrlinScalingProofs,
		domain.TableFraenkelSquaresScans,
		domain.TableStoerNevillePlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in Schema v94 table %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// =========================================================================
	// 6. Real Headless Chrome (1440x900 Desktop + 390x844 Mobile) Verification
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

	scrollSection := func(id string, isDesktop bool) {
		t.Helper()
		cdp.evalString(t, `(() => {
			window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' });
			void document.body.offsetHeight;
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const target = (!`+boolStr(isDesktop)+` && el.querySelector('.col-xl-8')) ? el.querySelector('.col-xl-8') : el;
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = target.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(140 * time.Millisecond)
	}

	verifyWave90Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. scrollability-affordance-hints: fade strip + shadow scroller (no DOM sentinel clutter!)
			const fadeStrip = sec.querySelector('.rf-w90-fade-strip');
			const shadowScroller = sec.querySelector('.rf-w90-shadow-scroller');
			const beforePos = shadowScroller ? getComputedStyle(shadowScroller, '::before').position : '';
			const afterPos = shadowScroller ? getComputedStyle(shadowScroller, '::after').position : '';
			const scrollHintsOK = Boolean(fadeStrip && shadowScroller) &&
				shadowScroller.getAttribute('role') === 'region' &&
				shadowScroller.getAttribute('tabindex') === '0' &&
				beforePos === 'sticky' &&
				afterPos === 'sticky' &&
				getComputedStyle(fadeStrip).overflowX === 'auto';

			// 2. overflow-clipping-control: clip-frame + cta-bleed (and scroller does NOT use overflow: clip)
			const clipFrame = sec.querySelector('.rf-w90-clip-frame');
			const ctaBleed = sec.querySelector('.rf-w90-cta-bleed');
			const clipOv = clipFrame ? getComputedStyle(clipFrame).overflow : '';
			const scrollerOvY = shadowScroller ? getComputedStyle(shadowScroller).overflowY : '';
			const clipOK = Boolean(clipFrame && ctaBleed) &&
				(clipOv === 'clip' || clipOv === 'hidden') &&
				scrollerOvY === 'auto';

			// 3. child-state-based-styling: toggle .rf-w90-strict-toggle and verify .rf-w90-state-card border changes via :has()
			const stateCard = sec.querySelector('.rf-w90-state-card');
			const toggle = sec.querySelector('input.rf-w90-strict-toggle');
			if (stateCard) stateCard.style.transition = 'none';
			const borderChecked = stateCard ? getComputedStyle(stateCard).borderTopColor : '';
			const varChecked = stateCard ? getComputedStyle(stateCard).getPropertyValue('--rf-w90-card-border').trim() : '';
			toggle.checked = false;
			toggle.dispatchEvent(new Event('change', { bubbles: true }));
			const borderUnchecked = stateCard ? getComputedStyle(stateCard).borderTopColor : '';
			const varUnchecked = stateCard ? getComputedStyle(stateCard).getPropertyValue('--rf-w90-card-border').trim() : '';
			toggle.checked = true;
			toggle.dispatchEvent(new Event('change', { bubbles: true }));
			if (stateCard) stateCard.style.transition = '';
			const childStateOK = Boolean(stateCard && toggle) && borderChecked !== borderUnchecked && varChecked !== varUnchecked;

			// 4. style-parent-with-has: aria-invalid="false" initially and no premature aria-describedby before error
			const reqInput = sec.querySelector('input.rf-w90-req-input');
			const fieldGroup = sec.querySelector('.rf-w90-field-group');
			const announcer = document.getElementById('rf-w90-live-announcer');
			const parentHasOK = Boolean(reqInput && fieldGroup && announcer) &&
				reqInput.getAttribute('aria-invalid') === 'false' &&
				!reqInput.hasAttribute('aria-describedby') &&
				announcer.getAttribute('aria-live') === 'polite';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				scrollHintsOK,
				clipOK,
				childStateOK,
				parentHasOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"scrollHintsOK":true`,
			`"clipOK":true`,
			`"childStateOK":true`,
			`"parentHasOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 90 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave90@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("simonautomaton-lsm-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave90Section("simonautomaton-lsm-section", "OPTIMAL", true)
	saveShot("after-wave90-servers-simonautomaton-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinscaling-flow-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave90Section("orlinscaling-flow-section", "OPTIMAL", true)
	saveShot("after-wave90-networking-orlinscaling-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("fraenkelsquares-tandem-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave90Section("fraenkelsquares-tandem-section", "CLEAN", true)
	saveShot("after-wave90-observability-fraenkelsquares-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("stoerneville-quadrature-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave90Section("stoerneville-quadrature-section", "EQUILIBRIUM_CERTIFIED", true)
	saveShot("after-wave90-billing-stoerneville-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("simonautomaton-lsm-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave90Section("simonautomaton-lsm-section", "OPTIMAL", false)
	saveShot("after-wave90-servers-simonautomaton-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinscaling-flow-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave90Section("orlinscaling-flow-section", "OPTIMAL", false)
	saveShot("after-wave90-networking-orlinscaling-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("fraenkelsquares-tandem-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave90Section("fraenkelsquares-tandem-section", "CLEAN", false)
	saveShot("after-wave90-observability-fraenkelsquares-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("stoerneville-quadrature-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave90Section("stoerneville-quadrature-section", "EQUILIBRIUM_CERTIFIED", false)
	saveShot("after-wave90-billing-stoerneville-390x844.png")
}
