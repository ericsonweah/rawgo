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

func TestWave91CrochemoreLecroqAhujaOrlinRadixBannaiTandemAndLevinWeniger(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v95")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave91@firstprinciplelab.test",
		"Wave 91 588th Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 91 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave91-host-588", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 91 Project", "585..588")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w91-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 91 Prod", Kind: "production", Domain: "w91.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave91-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w91-cli")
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

	// 1. 585th CrochemoreLecroq CLI drills (end on OPTIMAL so latest assurance ring is 100%)
	if clWarn := runCLI("crochemorelecroq-warn-drill", "--name", "warn-585th-crochemorelecroq"); clWarn["verdict"] != "DEGRADED_DRIFT" {
		t.Fatalf("unexpected crochemorelecroq-warn-drill: %+v", clWarn)
	}
	if clBreach := runCLI("crochemorelecroq-breach-drill", "--name", "zeta-585th-crochemorelecroq"); clBreach["verdict"] != "BREACH_DETECTED" {
		t.Fatalf("unexpected crochemorelecroq-breach-drill: %+v", clBreach)
	}
	clPass := runCLI("crochemorelecroq-certify", "--name", "alpha-585th-crochemorelecroq")
	if clPass["verdict"] != "OPTIMAL" || clPass["host_agent_verified"] != true || int(clPass["primitive_ordinal"].(float64)) != 585 {
		t.Fatalf("unexpected crochemorelecroq-certify: %+v", clPass)
	}
	if clList := runCLI("crochemorelecroq-list"); len(clList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 crochemorelecroq proofs, got %+v", clList)
	}

	// 2. 586th AhujaOrlinRadix CLI drills (end on OPTIMAL so latest assurance ring is 100%)
	if aoWarn := runCLI("ahujaorlinradix-margin-drill", "--name", "margin-586th-ahujaorlinradix"); aoWarn["verdict"] != "MARGINAL_CUT_HEADROOM" {
		t.Fatalf("unexpected ahujaorlinradix-margin-drill: %+v", aoWarn)
	}
	if aoChoke := runCLI("ahujaorlinradix-choke-drill", "--name", "zeta-586th-ahujaorlinradix"); aoChoke["verdict"] != "CUT_SATURATED_BREACH" {
		t.Fatalf("unexpected ahujaorlinradix-choke-drill: %+v", aoChoke)
	}
	aoPass := runCLI("ahujaorlinradix-certify", "--name", "alpha-586th-ahujaorlinradix")
	if aoPass["verdict"] != "OPTIMAL" || aoPass["host_agent_verified"] != true || int(aoPass["primitive_ordinal"].(float64)) != 586 {
		t.Fatalf("unexpected ahujaorlinradix-certify: %+v", aoPass)
	}
	if aoList := runCLI("ahujaorlinradix-list"); len(aoList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 ahujaorlinradix proofs, got %+v", aoList)
	}

	// 3. 587th BannaiTandem CLI drills (end on CLEAN so latest assurance ring is 100%)
	if btWarn := runCLI("bannaitandem-drift-drill", "--name", "warn-587th-bannaitandem"); btWarn["verdict"] != "MILD_RUN_DRIFT" {
		t.Fatalf("unexpected bannaitandem-drift-drill: %+v", btWarn)
	}
	if btStorm := runCLI("bannaitandem-storm-drill", "--name", "storm-587th-bannaitandem"); btStorm["verdict"] != "RUN_STORM_BREACH" {
		t.Fatalf("unexpected bannaitandem-storm-drill: %+v", btStorm)
	}
	btPass := runCLI("bannaitandem-scan", "--name", "prod-587th-bannaitandem")
	if btPass["verdict"] != "CLEAN" || int(btPass["primitive_ordinal"].(float64)) != 587 {
		t.Fatalf("unexpected bannaitandem-scan: %+v", btPass)
	}
	if btList := runCLI("bannaitandem-list"); len(btList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 bannaitandem scans, got %+v", btList)
	}

	// 4. 588th LevinWeniger CLI drills + end on OPTIMAL/CLEAN/EQUILIBRIUM so progress ring is 100% green!
	if lwWarn := runCLI("levinweniger-margin-drill", "--name", "warn-588th-levinweniger"); lwWarn["verdict"] != "ELEVATED_SERIES_WARN" {
		t.Fatalf("unexpected levinweniger-margin-drill: %+v", lwWarn)
	}
	if lwCap := runCLI("levinweniger-overcap-drill", "--name", "overcap-588th-levinweniger"); lwCap["verdict"] != "BUDGET_CAP_BREACH" {
		t.Fatalf("unexpected levinweniger-overcap-drill: %+v", lwCap)
	}
	lwPass := runCLI("levinweniger-solve", "--name", "prod-588th-levinweniger")
	if lwPass["verdict"] != "EQUILIBRIUM_CERTIFIED" || int(lwPass["primitive_ordinal"].(float64)) != 588 {
		t.Fatalf("unexpected levinweniger-solve: %+v", lwPass)
	}
	if lwList := runCLI("levinweniger-list"); len(lwList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 levinweniger plans, got %+v", lwList)
	}

	// 5. Schema v95 .rfdr Disaster-Recovery Snapshot Export & Clean Restore
	passphrase := "Wave91SchemaV95#SnapshotPassphrase!"
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passphrase)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytes, passphrase)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCrochemoreLecroqProofs,
		domain.TableAhujaOrlinRadixProofs,
		domain.TableBannaiTandemScans,
		domain.TableLevinWenigerPlans,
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
				const tbl = el.querySelector('.rf-w91-toolbar') || el;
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

	verifyWave91Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. progress-ring: semantic <progress>, empty innerHTML, aria-valuetext, [aria-hidden="true"] center
			const prog = sec.querySelector('progress.rf-w91-progress-ring');
			const center = sec.querySelector('.rf-w91-ring-content');
			const ringOK = Boolean(prog && center) &&
				prog.innerHTML.trim() === '' &&
				(prog.getAttribute('aria-valuetext') || '').endsWith('%') &&
				center.getAttribute('aria-hidden') === 'true';

			// 2. toolbar: role="toolbar", focusgroup="toolbar wrap", group + separator + aria-pressed filter + no aria-pressed on copy action + external status
			const bar = sec.querySelector('[role="toolbar"].rf-w91-toolbar');
			const grp = bar ? bar.querySelector('[role="group"]') : null;
			const sep = bar ? bar.querySelector('[role="separator"][aria-orientation="vertical"]') : null;
			const safeBtn = bar ? bar.querySelector('button[data-w91-filter="safe"]') : null;
			const allBtn = bar ? bar.querySelector('button[data-w91-filter="all"]') : null;
			const copyBtn = bar ? bar.querySelector('button.rf-w91-copy-proof') : null;
			const statusEl = document.getElementById('rf-w91-toolbar-status');
			let filterWorked = false;
			if (safeBtn && allBtn) {
				safeBtn.click();
				filterWorked = safeBtn.getAttribute('aria-pressed') === 'true' && allBtn.getAttribute('aria-pressed') === 'false';
				allBtn.click();
			}
			const toolbarOK = Boolean(bar && grp && sep && copyBtn && statusEl) &&
				bar.getAttribute('focusgroup') === 'toolbar wrap' &&
				!copyBtn.hasAttribute('aria-pressed') &&
				statusEl.getAttribute('role') === 'status' &&
				!bar.contains(statusEl) &&
				filterWorked;

			// 3. search-hidden-content: hidden="until-found", beforematch syncs aria-expanded="true", then restore
			const panel = sec.querySelector('.rf-w91-until-found');
			const discBtn = sec.querySelector('button.rf-w91-disclose-btn');
			let searchHiddenOK = false;
			if (panel && discBtn) {
				const initAttr = panel.getAttribute('hidden');
				panel.dispatchEvent(new Event('beforematch', { bubbles: true }));
				const synced = discBtn.getAttribute('aria-expanded') === 'true';
				discBtn.click(); // collapse back to hidden="until-found" for clean screenshot!
				searchHiddenOK = initAttr === 'until-found' && synced && discBtn.getAttribute('aria-expanded') === 'false';
			}

			// 4. accessible-generated-content: decorative ::before on .rf-w91-glyph-pill and ::after on .rf-w91-disclose-btn
			const pill = sec.querySelector('.rf-w91-glyph-pill');
			const beforeContent = pill ? getComputedStyle(pill, '::before').content : '';
			const afterContent = discBtn ? getComputedStyle(discBtn, '::after').content : '';
			const genContentOK = Boolean(pill && discBtn) &&
				beforeContent !== 'none' && beforeContent !== '' &&
				afterContent !== 'none' && afterContent !== '';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				ringOK,
				toolbarOK,
				searchHiddenOK,
				genContentOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"ringOK":true`,
			`"toolbarOK":true`,
			`"searchHiddenOK":true`,
			`"genContentOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 91 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave91@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemorelecroq-lsm-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave91Section("crochemorelecroq-lsm-section", "OPTIMAL", true)
	saveShot("after-wave91-servers-crochemorelecroq-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("ahujaorlinradix-flow-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave91Section("ahujaorlinradix-flow-section", "OPTIMAL", true)
	saveShot("after-wave91-networking-ahujaorlinradix-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaitandem-runs-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave91Section("bannaitandem-runs-section", "CLEAN", true)
	saveShot("after-wave91-observability-bannaitandem-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinweniger-series-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave91Section("levinweniger-series-section", "EQUILIBRIUM_CERTIFIED", true)
	saveShot("after-wave91-billing-levinweniger-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemorelecroq-lsm-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave91Section("crochemorelecroq-lsm-section", "OPTIMAL", false)
	saveShot("after-wave91-servers-crochemorelecroq-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("ahujaorlinradix-flow-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave91Section("ahujaorlinradix-flow-section", "OPTIMAL", false)
	saveShot("after-wave91-networking-ahujaorlinradix-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannaitandem-runs-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave91Section("bannaitandem-runs-section", "CLEAN", false)
	saveShot("after-wave91-observability-bannaitandem-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinweniger-series-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave91Section("levinweniger-series-section", "EQUILIBRIUM_CERTIFIED", false)
	saveShot("after-wave91-billing-levinweniger-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
