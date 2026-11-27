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

func TestWave93ReverseFactorOrlinLinMinCostApostolicoPreparataAndFordSidi(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v97")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave93@firstprinciplelab.test",
		"Wave 93 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 93 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave93-host-596", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 93 Project", "593..596 (4 Away from 600!)")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w93-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 93 Prod", Kind: "production", Domain: "w93.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave93-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w93-cli")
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

	// 1. 593rd ReverseFactor CLI drills
	if rfWarn := runCLI("reversefactor-warn-drill", "--name", "warn-593rd-reversefactor"); rfWarn["verdict"] != "REVERSE_FACTOR_DRIFT_WARN" {
		t.Fatalf("unexpected reversefactor-warn-drill: %+v", rfWarn)
	}
	if rfBreach := runCLI("reversefactor-breach-drill", "--name", "breach-593rd-reversefactor"); rfBreach["verdict"] != "REVERSE_FACTOR_BREACH" {
		t.Fatalf("unexpected reversefactor-breach-drill: %+v", rfBreach)
	}
	rfPass := runCLI("reversefactor-certify", "--name", "alpha-593rd-reversefactor")
	if rfPass["verdict"] != "REVERSE_FACTOR_VERIFIED" || rfPass["host_agent_verified"] != true || int(rfPass["primitive_ordinal"].(float64)) != 593 {
		t.Fatalf("unexpected reversefactor-certify: %+v", rfPass)
	}
	if rfList := runCLI("reversefactor-list"); len(rfList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 reversefactor proofs, got %+v", rfList)
	}

	// 2. 594th OrlinLinMinCost CLI drills
	if olWarn := runCLI("orlinlinmincost-margin-drill", "--name", "warn-594th-orlin"); olWarn["verdict"] != "ORLIN_TARIFF_WARN" {
		t.Fatalf("unexpected orlinlinmincost-margin-drill: %+v", olWarn)
	}
	if olChoke := runCLI("orlinlinmincost-choke-drill", "--name", "breach-594th-orlin"); olChoke["verdict"] != "ORLIN_COST_BREACH" {
		t.Fatalf("unexpected orlinlinmincost-choke-drill: %+v", olChoke)
	}
	olPass := runCLI("orlinlinmincost-certify", "--name", "spine-594th-orlin")
	if olPass["verdict"] != "ORLIN_STRONGLY_POLY_OPTIMAL" || olPass["host_agent_verified"] != true || int(olPass["primitive_ordinal"].(float64)) != 594 {
		t.Fatalf("unexpected orlinlinmincost-certify: %+v", olPass)
	}
	if olList := runCLI("orlinlinmincost-list"); len(olList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 orlinlinmincost proofs, got %+v", olList)
	}

	// 3. 595th ApostolicoPreparata CLI drills
	if apWarn := runCLI("apostolicopreparata-drift-drill", "--name", "warn-595th-apostolico"); apWarn["verdict"] != "APOSTOLICO_PREPARATA_TANDEM_WARN" {
		t.Fatalf("unexpected apostolicopreparata-drift-drill: %+v", apWarn)
	}
	if apStorm := runCLI("apostolicopreparata-storm-drill", "--name", "storm-595th-apostolico"); apStorm["verdict"] != "APOSTOLICO_PREPARATA_STORM_BREACH" {
		t.Fatalf("unexpected apostolicopreparata-storm-drill: %+v", apStorm)
	}
	apPass := runCLI("apostolicopreparata-scan", "--name", "prod-595th-apostolico")
	if apPass["verdict"] != "APOSTOLICO_PREPARATA_SQUARE_FREE" || int(apPass["primitive_ordinal"].(float64)) != 595 {
		t.Fatalf("unexpected apostolicopreparata-scan: %+v", apPass)
	}
	if apList := runCLI("apostolicopreparata-list"); len(apList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 apostolicopreparata scans, got %+v", apList)
	}

	// 4. 596th FordSidi CLI drills (requires Admin/Owner/Billing token for /billing FinOps)
	_, adminAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave93-billing-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken(admin): %v", err)
	}
	rawAPIToken = adminAPIToken

	if fsWarn := runCLI("fordsidi-margin-drill", "--name", "warn-596th-fordsidi"); fsWarn["verdict"] != "FORD_SIDI_PSI_DRIFT_WARN" {
		t.Fatalf("unexpected fordsidi-margin-drill: %+v", fsWarn)
	}
	if fsCap := runCLI("fordsidi-overcap-drill", "--name", "breach-596th-fordsidi"); fsCap["verdict"] != "FORD_SIDI_PSI_BUDGET_BREACH" {
		t.Fatalf("unexpected fordsidi-overcap-drill: %+v", fsCap)
	}
	fsPass := runCLI("fordsidi-solve", "--name", "prod-596th-fordsidi")
	if fsPass["verdict"] != "FORD_SIDI_PSI_EQUILIBRIUM" || int(fsPass["primitive_ordinal"].(float64)) != 596 {
		t.Fatalf("unexpected fordsidi-solve: %+v", fsPass)
	}
	if fsList := runCLI("fordsidi-list"); len(fsList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 fordsidi plans, got %+v", fsList)
	}

	// 5. Schema v97 .rfdr Disaster-Recovery Snapshot Export & Clean Restore
	passphrase := "Wave93SchemaV97#Towards600Pass!"
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytes, passphrase)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableReverseFactorProofs,
		domain.TableOrlinLinMinCostProofs,
		domain.TableApostolicoPreparataScans,
		domain.TableFordSidiPlans,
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
				const tbl = el.querySelector('.rf-w93-table-wrapper') || el;
				tbl.scrollIntoView({ block: 'center', behavior: 'instant' });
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

	verifyWave93Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. accordion: adjacent <details>, no headings inside <summary>, command="--toggle-all" syncs aria-expanded
			const acc = sec.querySelector('.rf-w93-accordion');
			const toggleAll = acc ? acc.querySelector('button[command="--toggle-all"][commandfor]') : null;
			const detailsList = acc ? [...acc.querySelectorAll(':scope > details')] : [];
			const noSummaryHeadings = detailsList.length === 2 && detailsList.every(d => !d.querySelector('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6'));
			let accordionOK = false;
			if (acc && toggleAll && noSummaryHeadings) {
				toggleAll.click();
				const expandedAfterFirst = toggleAll.getAttribute('aria-expanded') === 'true' && detailsList.every(d => d.open);
				toggleAll.click();
				const collapsedAfterSecond = toggleAll.getAttribute('aria-expanded') === 'false' && detailsList.every(d => !d.open);
				accordionOK = expandedAfterFirst && collapsedAfterSecond;
			}

			// 2. interest-triggered-tooltips: toggletip [interestfor][popovertarget][popovertargetaction="show"] + role="tooltip" + aria-expanded
			const tipBtn = sec.querySelector('button.rf-w93-toggletip[interestfor][popovertarget][popovertargetaction="show"]');
			const tipId = tipBtn ? tipBtn.getAttribute('interestfor') : '';
			const tipEl = tipId ? document.getElementById(tipId) : null;
			const tooltipOK = Boolean(tipBtn && tipEl) &&
				tipEl.hasAttribute('popover') &&
				tipEl.getAttribute('role') === 'tooltip' &&
				tipBtn.hasAttribute('aria-expanded') &&
				Boolean(tipBtn.getAttribute('aria-label'));

			// 3. responsive-table: role="region" tabindex="0" aria-labelledby -> caption, container-type: inline-size, sticky headers (desktop) or stacked cards (mobile <460px)
			const wrap = sec.querySelector('.rf-w93-table-wrapper[role="region"][tabindex="0"]');
			const capId = wrap ? wrap.getAttribute('aria-labelledby') : '';
			const cap = capId ? document.getElementById(capId) : null;
			const thead = wrap ? wrap.querySelector('thead') : null;
			const rowTh = wrap ? wrap.querySelector('tbody th[scope="row"]') : null;
			const wrapCS = wrap ? getComputedStyle(wrap) : null;
			const tableOK = Boolean(wrap && cap && thead && rowTh && wrapCS) &&
				wrapCS.containerType.includes('inline-size') &&
				getComputedStyle(rowTh).position === 'sticky';

			// 4. switch: <input type="checkbox" switch> with associated label + checked toggle via .checked
			const sw = sec.querySelector('input.rf-w93-switch[type="checkbox"][switch]');
			const swLabel = sw ? sw.closest('label') : null;
			let switchOK = false;
			if (sw && swLabel) {
				const initChecked = sw.checked === true;
				sw.click();
				const toggledOff = sw.checked === false;
				sw.click();
				const restoredOn = sw.checked === true;
				switchOK = initChecked && toggledOff && restoredOn;
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				accordionOK,
				tooltipOK,
				tableOK,
				switchOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"accordionOK":true`,
			`"tooltipOK":true`,
			`"tableOK":true`,
			`"switchOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 93 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave93@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("reversefactor-lsm-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave93Section("reversefactor-lsm-section", "REVERSE_FACTOR_VERIFIED", true)
	saveShot("after-wave93-servers-reversefactor-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinlinmincost-flow-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave93Section("orlinlinmincost-flow-section", "ORLIN_STRONGLY_POLY_OPTIMAL", true)
	saveShot("after-wave93-networking-orlinlinmincost-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("apostolicopreparata-scan-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave93Section("apostolicopreparata-scan-section", "APOSTOLICO_PREPARATA_SQUARE_FREE", true)
	saveShot("after-wave93-observability-apostolicopreparata-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("fordsidi-series-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave93Section("fordsidi-series-section", "FORD_SIDI_PSI_EQUILIBRIUM", true)
	saveShot("after-wave93-billing-fordsidi-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("reversefactor-lsm-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave93Section("reversefactor-lsm-section", "REVERSE_FACTOR_VERIFIED", false)
	saveShot("after-wave93-servers-reversefactor-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinlinmincost-flow-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave93Section("orlinlinmincost-flow-section", "ORLIN_STRONGLY_POLY_OPTIMAL", false)
	saveShot("after-wave93-networking-orlinlinmincost-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("apostolicopreparata-scan-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave93Section("apostolicopreparata-scan-section", "APOSTOLICO_PREPARATA_SQUARE_FREE", false)
	saveShot("after-wave93-observability-apostolicopreparata-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("fordsidi-series-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave93Section("fordsidi-series-section", "FORD_SIDI_PSI_EQUILIBRIUM", false)
	saveShot("after-wave93-billing-fordsidi-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
