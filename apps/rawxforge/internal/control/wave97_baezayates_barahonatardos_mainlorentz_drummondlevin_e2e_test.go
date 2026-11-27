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

func TestWave97BaezaYatesBarahonaTardosMainLorentzAndDrummondLevinSchemaV101(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v101-612th")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave97@firstprinciplelab.test",
		"Wave 97 Schema v101 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 97 Schema v101 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave97-host-612", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 97 Project", "609..612 & SQLite Schema v101")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w97-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 97 Schema v101 Prod", Kind: "production", Domain: "w97.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave97-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w97-cli")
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

	// 1. 609th BaezaYatesGonnet CLI drills
	if byWarn := runCLI("baezayatesgonnet-warn-drill", "--name", "warn-609th-byg"); byWarn["verdict"] != "BAEZA_YATES_GONNET_ADVISORY_WARN" {
		t.Fatalf("unexpected baezayatesgonnet-warn-drill: %+v", byWarn)
	}
	if byBreach := runCLI("baezayatesgonnet-breach-drill", "--name", "breach-609th-byg"); byBreach["verdict"] != "BAEZA_YATES_GONNET_CRITICAL_BREACH" {
		t.Fatalf("unexpected baezayatesgonnet-breach-drill: %+v", byBreach)
	}
	byPass := runCLI("baezayatesgonnet-certify", "--name", "alpha-609th-byg")
	if byPass["verdict"] != "BAEZA_YATES_GONNET_VERIFIED" || byPass["host_agent_verified"] != true || int(byPass["primitive_ordinal"].(float64)) != 609 {
		t.Fatalf("unexpected baezayatesgonnet-certify: %+v", byPass)
	}
	if byList := runCLI("baezayatesgonnet-list"); len(byList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 baezayatesgonnet proofs, got %+v", byList)
	}

	// 2. 610th BarahonaTardos CLI drills
	if btWarn := runCLI("barahonatardos-margin-drill", "--name", "warn-610th-bt"); btWarn["verdict"] != "BARAHONA_TARDOS_TARIFF_WARN" {
		t.Fatalf("unexpected barahonatardos-margin-drill: %+v", btWarn)
	}
	if btChoke := runCLI("barahonatardos-choke-drill", "--name", "breach-610th-bt"); btChoke["verdict"] != "BARAHONA_TARDOS_COST_BREACH" {
		t.Fatalf("unexpected barahonatardos-choke-drill: %+v", btChoke)
	}
	btPass := runCLI("barahonatardos-certify", "--name", "spine-610th-bt")
	if btPass["verdict"] != "BARAHONA_TARDOS_OPTIMAL" || btPass["host_agent_verified"] != true || int(btPass["primitive_ordinal"].(float64)) != 610 {
		t.Fatalf("unexpected barahonatardos-certify: %+v", btPass)
	}
	if btList := runCLI("barahonatardos-list"); len(btList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 barahonatardos proofs, got %+v", btList)
	}

	// 3. 611th MainLorentzMax CLI drills
	if mlWarn := runCLI("mainlorentzmax-drift-drill", "--name", "warn-611th-mlm"); mlWarn["verdict"] != "MAIN_LORENTZ_1984_RUN_WARN" {
		t.Fatalf("unexpected mainlorentzmax-drift-drill: %+v", mlWarn)
	}
	if mlStorm := runCLI("mainlorentzmax-storm-drill", "--name", "storm-611th-mlm"); mlStorm["verdict"] != "MAIN_LORENTZ_1984_STORM_BREACH" {
		t.Fatalf("unexpected mainlorentzmax-storm-drill: %+v", mlStorm)
	}
	mlPass := runCLI("mainlorentzmax-scan", "--name", "prod-611th-mlm")
	if mlPass["verdict"] != "MAIN_LORENTZ_1984_RUN_FREE" || int(mlPass["primitive_ordinal"].(float64)) != 611 {
		t.Fatalf("unexpected mainlorentzmax-scan: %+v", mlPass)
	}
	if mlList := runCLI("mainlorentzmax-list"); len(mlList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 mainlorentzmax scans, got %+v", mlList)
	}

	// 4. 612th DrummondLevin CLI drills (SQLite Schema v101!)
	if dlWarn := runCLI("drummondlevin-margin-drill", "--name", "warn-612th-drl"); dlWarn["verdict"] != "DRUMMOND_LEVIN_DRIFT_WARN" {
		t.Fatalf("unexpected drummondlevin-margin-drill: %+v", dlWarn)
	}
	if dlCap := runCLI("drummondlevin-overcap-drill", "--name", "breach-612th-drl"); dlCap["verdict"] != "DRUMMOND_LEVIN_BUDGET_BREACH" {
		t.Fatalf("unexpected drummondlevin-overcap-drill: %+v", dlCap)
	}
	dlPass := runCLI("drummondlevin-solve", "--name", "prod-612th-drl")
	if dlPass["verdict"] != "DRUMMOND_LEVIN_EQUILIBRIUM" || dlPass["schema_v101_ready"] != true || int(dlPass["primitive_ordinal"].(float64)) != 612 {
		t.Fatalf("unexpected drummondlevin-solve: %+v", dlPass)
	}
	if dlList := runCLI("drummondlevin-list"); len(dlList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 drummondlevin plans, got %+v", dlList)
	}

	// 5. SQLite Schema v101 .rfdr Disaster-Recovery Export -> Rewrap -> Clean Restore!
	passV1 := "Wave97SchemaV101#612thKeyGen1!"
	passV2 := "Wave97SchemaV101#612thKeyGen2!"
	snapBytesV1, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passV1)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	snapBytesV2, rewrapRep, err := control.RewrapControlPlaneSnapshotPassphrase(snapBytesV1, passV1, passV2)
	if err != nil || !rewrapRep.InnerSHA256Preserved || rewrapRep.SchemaVersion != 101 {
		t.Fatalf("RewrapControlPlaneSnapshotPassphrase(SchemaVersion=101): %+v err=%v", rewrapRep, err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytesV2, passV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(v101): %v", err)
	}
	for _, tbl := range []string{
		domain.TableBaezaYatesGonnetProofs,
		domain.TableBarahonaTardosProofs,
		domain.TableMainLorentzMaxScans,
		domain.TableDrummondLevinPlans,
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
			if (`+func() string {
			if isDesktop {
				return "true"
			}
			return "false"
		}()+`) {
				el.scrollIntoView({ block: 'center', behavior: 'instant' });
			} else {
				const card = el.querySelector('.rf-w97-card') || el;
				card.scrollIntoView({ block: 'center', behavior: 'instant' });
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

	verifyWave97Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. defer-rendering-heavy-content: content-visibility: auto + contain-intrinsic-size + keyboard focusability
			const secCS = getComputedStyle(sec);
			const cvAuto = secCS.contentVisibility === 'auto';
			const firstInput = sec.querySelector('input:not([type="hidden"]), select, button');
			let kbReachable = false;
			if (firstInput instanceof HTMLElement) {
				firstInput.focus({ preventScroll: true });
				kbReachable = document.activeElement === firstInput;
			}
			const deferOK = cvAuto && kbReachable;

			// 2. switch: <input type="checkbox" switch> reading .checked on change
			const card = sec.querySelector('.rf-w97-card');
			const sw = sec.querySelector('input.rf-w97-switch[type="checkbox"][switch]');
			let switchOK = false;
			if (card && sw) {
				sw.click();
				const on = sw.checked === true && card.classList.contains('is-w97-spotlight');
				sw.click();
				const off = sw.checked === false && !card.classList.contains('is-w97-spotlight');
				switchOK = on && off;
			}

			// 3. menu: trigger without popovertarget/aria-details, immediate popover="auto", nested focusgroup="menu nomemory", <hr>, menuitemcheckbox
			const trig = sec.querySelector('button.rf-w97-menu-trigger[command="toggle-popover"][aria-haspopup="menu"]');
			const pop = trig ? trig.nextElementSibling : null;
			const grp = pop ? pop.querySelector(':scope > .rf-w97-menu-group[focusgroup="menu nomemory"]') : null;
			const hr = grp ? grp.querySelector(':scope > hr') : null;
			const chk = grp ? grp.querySelector(':scope > button[role="menuitemcheckbox"]') : null;
			let menuOK = false;
			if (card && trig && pop && grp && hr && chk && !trig.hasAttribute('popovertarget') && !trig.hasAttribute('aria-details')) {
				trig.click();
				const opened = pop.matches(':popover-open') && trig.getAttribute('aria-expanded') === 'true';
				chk.click();
				const toggledCompact = chk.getAttribute('aria-checked') === 'true' && card.classList.contains('is-w97-compact') && !pop.matches(':popover-open') && trig.getAttribute('aria-expanded') === 'false';
				trig.click();
				chk.click();
				const restoredCompact = chk.getAttribute('aria-checked') === 'false' && !card.classList.contains('is-w97-compact');
				menuOK = opened && toggledCompact && restoredCompact;
			}

			// 4. accordion: non-exclusive <details>, no heading inside <summary>, --w97-toggle-all syncs aria-expanded
			const acc = sec.querySelector('.rf-w97-accordion');
			const toggleAll = acc ? acc.querySelector(':scope > button[command="--w97-toggle-all"]') : null;
			const details = acc ? [...acc.querySelectorAll(':scope > details.rf-w97-details')] : [];
			const noSummaryHeadings = details.every(d => !d.querySelector('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6'));
			let accordionStep1OK = false;
			if (acc && toggleAll && details.length === 2 && noSummaryHeadings && toggleAll.getAttribute('aria-expanded') === 'false') {
				toggleAll.click();
				accordionStep1OK = details.every(d => d.open) && toggleAll.getAttribute('aria-expanded') === 'true';
				details[1].querySelector('summary').click();
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				deferOK,
				switchOK,
				menuOK,
				accordionStep1OK,
			});
		})()`)

		time.Sleep(40 * time.Millisecond)
		accStep2 := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const acc = sec ? sec.querySelector('.rf-w97-accordion') : null;
			const toggleAll = acc ? acc.querySelector(':scope > button[command="--w97-toggle-all"]') : null;
			const details = acc ? [...acc.querySelectorAll(':scope > details.rf-w97-details')] : [];
			const ok = Boolean(toggleAll && details.length === 2 && details[0].open && !details[1].open && toggleAll.getAttribute('aria-expanded') === 'false');
			return JSON.stringify({ accordionStep2OK: ok });
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"deferOK":true`,
			`"switchOK":true`,
			`"menuOK":true`,
			`"accordionStep1OK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 97 check (%s): %s", secID, isDesktop, want, res)
			}
		}
		if !strings.Contains(accStep2, `"accordionStep2OK":true`) {
			t.Fatalf("section %s (desktop=%v) failed Wave 97 async toggle sync check: %s", secID, isDesktop, accStep2)
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave97@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-baezayatesgonnet-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave97Section("servers-baezayatesgonnet-section", "BAEZA_YATES_GONNET_VERIFIED", true)
	saveShot("after-wave97-servers-baezayatesgonnet-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-barahonatardos-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave97Section("networking-barahonatardos-section", "BARAHONA_TARDOS_OPTIMAL", true)
	saveShot("after-wave97-networking-barahonatardos-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-mainlorentzmax-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave97Section("observability-mainlorentzmax-section", "MAIN_LORENTZ_1984_RUN_FREE", true)
	saveShot("after-wave97-observability-mainlorentzmax-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-drummondlevin-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave97Section("billing-drummondlevin-section", "DRUMMOND_LEVIN_EQUILIBRIUM", true)
	saveShot("after-wave97-billing-drummondlevin-v101-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-baezayatesgonnet-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave97Section("servers-baezayatesgonnet-section", "BAEZA_YATES_GONNET_VERIFIED", false)
	saveShot("after-wave97-servers-baezayatesgonnet-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-barahonatardos-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave97Section("networking-barahonatardos-section", "BARAHONA_TARDOS_OPTIMAL", false)
	saveShot("after-wave97-networking-barahonatardos-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-mainlorentzmax-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave97Section("observability-mainlorentzmax-section", "MAIN_LORENTZ_1984_RUN_FREE", false)
	saveShot("after-wave97-observability-mainlorentzmax-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-drummondlevin-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave97Section("billing-drummondlevin-section", "DRUMMOND_LEVIN_EQUILIBRIUM", false)
	saveShot("after-wave97-billing-drummondlevin-v101-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
