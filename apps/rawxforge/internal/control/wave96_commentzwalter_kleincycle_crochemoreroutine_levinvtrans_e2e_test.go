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

func TestWave96CommentzWalterKleinCycleCrochemoreRoutineAndLevinVSchemaV100Milestone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v100-608th")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave96@firstprinciplelab.test",
		"Wave 96 Schema v100 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 96 Schema v100 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave96-host-608", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 96 Project", "605..608 & Historic SQLite Schema v100 Milestone!")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w96-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 96 Schema v100 Prod", Kind: "production", Domain: "w96.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave96-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w96-cli")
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

	// 1. 605th CommentzWalter CLI drills
	if cwWarn := runCLI("commentzwalter-warn-drill", "--name", "warn-605th-cw"); cwWarn["verdict"] != "COMMENTZ_WALTER_ADVISORY_WARN" {
		t.Fatalf("unexpected commentzwalter-warn-drill: %+v", cwWarn)
	}
	if cwBreach := runCLI("commentzwalter-breach-drill", "--name", "breach-605th-cw"); cwBreach["verdict"] != "COMMENTZ_WALTER_CRITICAL_BREACH" {
		t.Fatalf("unexpected commentzwalter-breach-drill: %+v", cwBreach)
	}
	cwPass := runCLI("commentzwalter-certify", "--name", "alpha-605th-cw")
	if cwPass["verdict"] != "COMMENTZ_WALTER_VERIFIED" || cwPass["host_agent_verified"] != true || int(cwPass["primitive_ordinal"].(float64)) != 605 {
		t.Fatalf("unexpected commentzwalter-certify: %+v", cwPass)
	}
	if cwList := runCLI("commentzwalter-list"); len(cwList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 commentzwalter proofs, got %+v", cwList)
	}

	// 2. 606th KleinCycleCanceling CLI drills
	if kcWarn := runCLI("kleincyclecanceling-margin-drill", "--name", "warn-606th-kcc"); kcWarn["verdict"] != "KLEIN_CYCLE_TARIFF_WARN" {
		t.Fatalf("unexpected kleincyclecanceling-margin-drill: %+v", kcWarn)
	}
	if kcChoke := runCLI("kleincyclecanceling-choke-drill", "--name", "breach-606th-kcc"); kcChoke["verdict"] != "KLEIN_CYCLE_COST_BREACH" {
		t.Fatalf("unexpected kleincyclecanceling-choke-drill: %+v", kcChoke)
	}
	kcPass := runCLI("kleincyclecanceling-certify", "--name", "spine-606th-kcc")
	if kcPass["verdict"] != "KLEIN_CYCLE_OPTIMAL" || kcPass["host_agent_verified"] != true || int(kcPass["primitive_ordinal"].(float64)) != 606 {
		t.Fatalf("unexpected kleincyclecanceling-certify: %+v", kcPass)
	}
	if kcList := runCLI("kleincyclecanceling-list"); len(kcList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 kleincyclecanceling proofs, got %+v", kcList)
	}

	// 3. 607th CrochemoreRoutine CLI drills
	if crWarn := runCLI("crochemoreroutine-drift-drill", "--name", "warn-607th-cmr"); crWarn["verdict"] != "CROCHEMORE_1981_TANDEM_WARN" {
		t.Fatalf("unexpected crochemoreroutine-drift-drill: %+v", crWarn)
	}
	if crStorm := runCLI("crochemoreroutine-storm-drill", "--name", "storm-607th-cmr"); crStorm["verdict"] != "CROCHEMORE_1981_STORM_BREACH" {
		t.Fatalf("unexpected crochemoreroutine-storm-drill: %+v", crStorm)
	}
	crPass := runCLI("crochemoreroutine-scan", "--name", "prod-607th-cmr")
	if crPass["verdict"] != "CROCHEMORE_1981_SQUARE_FREE" || int(crPass["primitive_ordinal"].(float64)) != 607 {
		t.Fatalf("unexpected crochemoreroutine-scan: %+v", crPass)
	}
	if crList := runCLI("crochemoreroutine-list"); len(crList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 crochemoreroutine scans, got %+v", crList)
	}

	// 4. 608th LevinVTrans CLI drills (SQLite Schema v100 Milestone!)
	if lvWarn := runCLI("levinvtrans-margin-drill", "--name", "warn-608th-lvv"); lvWarn["verdict"] != "LEVIN_V_DRIFT_WARN" {
		t.Fatalf("unexpected levinvtrans-margin-drill: %+v", lvWarn)
	}
	if lvCap := runCLI("levinvtrans-overcap-drill", "--name", "breach-608th-lvv"); lvCap["verdict"] != "LEVIN_V_BUDGET_BREACH" {
		t.Fatalf("unexpected levinvtrans-overcap-drill: %+v", lvCap)
	}
	lvPass := runCLI("levinvtrans-solve", "--name", "prod-608th-lvv")
	if lvPass["verdict"] != "LEVIN_V_EQUILIBRIUM" || lvPass["schema_v100_milestone"] != true || int(lvPass["primitive_ordinal"].(float64)) != 608 {
		t.Fatalf("unexpected levinvtrans-solve: %+v", lvPass)
	}
	if lvList := runCLI("levinvtrans-list"); len(lvList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 levinvtrans plans, got %+v", lvList)
	}

	// 5. Historic SQLite Schema v100 .rfdr Disaster-Recovery Export -> Rewrap -> Clean Restore!
	passV1 := "Wave96SchemaV100#608thKeyGen1!"
	passV2 := "Wave96SchemaV100#608thKeyGen2!"
	snapBytesV1, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passV1)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	snapBytesV2, rewrapRep, err := control.RewrapControlPlaneSnapshotPassphrase(snapBytesV1, passV1, passV2)
	if err != nil || !rewrapRep.InnerSHA256Preserved || rewrapRep.SchemaVersion != 100 {
		t.Fatalf("RewrapControlPlaneSnapshotPassphrase(SchemaVersion=100): %+v err=%v", rewrapRep, err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytesV2, passV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(v100): %v", err)
	}
	for _, tbl := range []string{
		domain.TableCommentzWalterProofs,
		domain.TableKleinCycleCancelingProofs,
		domain.TableCrochemoreRoutineScans,
		domain.TableLevinVTransPlans,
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
				const card = el.querySelector('.rf-w96-card') || el;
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

	verifyWave96Section := func(secID, wantVerdict string, isDesktop bool) {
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
			const card = sec.querySelector('.rf-w96-card');
			const sw = sec.querySelector('input.rf-w96-switch[type="checkbox"][switch]');
			let switchOK = false;
			if (card && sw) {
				sw.click();
				const on = sw.checked === true && card.classList.contains('is-w96-spotlight');
				sw.click();
				const off = sw.checked === false && !card.classList.contains('is-w96-spotlight');
				switchOK = on && off;
			}

			// 3. menu: trigger without popovertarget/aria-details, immediate popover="auto", nested focusgroup="menu nomemory", <hr>, menuitemcheckbox
			const trig = sec.querySelector('button.rf-w96-menu-trigger[command="toggle-popover"][aria-haspopup="menu"]');
			const pop = trig ? trig.nextElementSibling : null;
			const grp = pop ? pop.querySelector(':scope > .rf-w96-menu-group[focusgroup="menu nomemory"]') : null;
			const hr = grp ? grp.querySelector(':scope > hr') : null;
			const chk = grp ? grp.querySelector(':scope > button[role="menuitemcheckbox"]') : null;
			let menuOK = false;
			if (card && trig && pop && grp && hr && chk && !trig.hasAttribute('popovertarget') && !trig.hasAttribute('aria-details')) {
				trig.click();
				const opened = pop.matches(':popover-open') && trig.getAttribute('aria-expanded') === 'true';
				chk.click(); // toggles compact density and closes menu
				const toggledCompact = chk.getAttribute('aria-checked') === 'true' && card.classList.contains('is-w96-compact') && !pop.matches(':popover-open') && trig.getAttribute('aria-expanded') === 'false';
				trig.click();
				chk.click(); // restore normal density
				const restoredCompact = chk.getAttribute('aria-checked') === 'false' && !card.classList.contains('is-w96-compact');
				menuOK = opened && toggledCompact && restoredCompact;
			}

			// 4. accordion: non-exclusive <details>, no heading inside <summary>, --w96-toggle-all syncs aria-expanded
			const acc = sec.querySelector('.rf-w96-accordion');
			const toggleAll = acc ? acc.querySelector(':scope > button[command="--w96-toggle-all"]') : null;
			const details = acc ? [...acc.querySelectorAll(':scope > details.rf-w96-details')] : [];
			const noSummaryHeadings = details.every(d => !d.querySelector('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6'));
			let accordionStep1OK = false;
			if (acc && toggleAll && details.length === 2 && noSummaryHeadings && toggleAll.getAttribute('aria-expanded') === 'false') {
				toggleAll.click(); // mixed -> opens all!
				accordionStep1OK = details.every(d => d.open) && toggleAll.getAttribute('aria-expanded') === 'true';
				details[1].querySelector('summary').click(); // close second item; HTML queues toggle task asynchronously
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
			const acc = sec ? sec.querySelector('.rf-w96-accordion') : null;
			const toggleAll = acc ? acc.querySelector(':scope > button[command="--w96-toggle-all"]') : null;
			const details = acc ? [...acc.querySelectorAll(':scope > details.rf-w96-details')] : [];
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
				t.Fatalf("section %s (desktop=%v) failed Wave 96 check (%s): %s", secID, isDesktop, want, res)
			}
		}
		if !strings.Contains(accStep2, `"accordionStep2OK":true`) {
			t.Fatalf("section %s (desktop=%v) failed Wave 96 async toggle sync check: %s", secID, isDesktop, accStep2)
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave96@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-commentzwalter-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave96Section("servers-commentzwalter-section", "COMMENTZ_WALTER_VERIFIED", true)
	saveShot("after-wave96-servers-commentzwalter-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-kleincyclecanceling-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave96Section("networking-kleincyclecanceling-section", "KLEIN_CYCLE_OPTIMAL", true)
	saveShot("after-wave96-networking-kleincyclecanceling-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-crochemoreroutine-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave96Section("observability-crochemoreroutine-section", "CROCHEMORE_1981_SQUARE_FREE", true)
	saveShot("after-wave96-observability-crochemoreroutine-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-levinvtrans-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave96Section("billing-levinvtrans-section", "LEVIN_V_EQUILIBRIUM", true)
	saveShot("after-wave96-billing-levinvtrans-v100-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-commentzwalter-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave96Section("servers-commentzwalter-section", "COMMENTZ_WALTER_VERIFIED", false)
	saveShot("after-wave96-servers-commentzwalter-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-kleincyclecanceling-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave96Section("networking-kleincyclecanceling-section", "KLEIN_CYCLE_OPTIMAL", false)
	saveShot("after-wave96-networking-kleincyclecanceling-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-crochemoreroutine-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave96Section("observability-crochemoreroutine-section", "CROCHEMORE_1981_SQUARE_FREE", false)
	saveShot("after-wave96-observability-crochemoreroutine-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-levinvtrans-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave96Section("billing-levinvtrans-section", "LEVIN_V_EQUILIBRIUM", false)
	saveShot("after-wave96-billing-levinvtrans-v100-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
