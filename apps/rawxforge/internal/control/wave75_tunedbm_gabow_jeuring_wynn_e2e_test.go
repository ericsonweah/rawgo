package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func TestWave75TunedBMGabowMinCutJeuringAndWynnEpsilon(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave75-524@firstprinciplelab.test",
		"Wave 75 524-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 75 524 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave75-host-524", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 75 524 Primitives", "TunedBM (521st) + GabowMinCut (522nd) + Jeuring (523rd) + WynnEpsilon (524th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave75-524-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 75 Prod", Kind: "production", Domain: "era524.wave75.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave75-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w75-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	baseURL := "http://" + svc.Addr()
	runCLI := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, cliBin, args...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// 1. 521st Primitive CLI: Hume-Sunday (1991) Tuned Boyer-Moore (/servers + HostAgent RPC)
	outTbmClean := runCLI("tunedbm-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-521st-tunedbm-v79")
	if !strings.Contains(outTbmClean, `"verdict": "PASS"`) || !strings.Contains(outTbmClean, `"host_agent_verified": true`) || !strings.Contains(outTbmClean, `"primitive_ordinal": 521`) || !strings.Contains(outTbmClean, `"sentinel_zero_invariant_ok": true`) {
		t.Fatalf("unexpected tunedbm-certify output: %s", outTbmClean)
	}
	outTbmWarn := runCLI("tunedbm-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-521st-tunedbm")
	if !strings.Contains(outTbmWarn, `"WARN_TUNEDBM_SIGNATURE_DRIFT"`) {
		t.Fatalf("unexpected tunedbm-warn-drill output: %s", outTbmWarn)
	}
	outTbmBreach := runCLI("tunedbm-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-521st-tunedbm")
	if !strings.Contains(outTbmBreach, `"BLOCK_TUNEDBM_COMPROMISED_BINARY"`) {
		t.Fatalf("unexpected tunedbm-breach-drill output: %s", outTbmBreach)
	}
	outTbmList := runCLI("tunedbm-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outTbmList, `"prod-521st-tunedbm-v79"`) {
		t.Fatalf("unexpected tunedbm-list output: %s", outTbmList)
	}

	// 2. 522nd Primitive CLI: Gabow (1991) Matroid-Intersection Global Min-Cut (/networking + HostAgent RPC)
	outGbwOpt := runCLI("gabowmincut-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-522nd-gabow-v79")
	if !strings.Contains(outGbwOpt, `"verdict": "PASS"`) || !strings.Contains(outGbwOpt, `"host_agent_verified": true`) || !strings.Contains(outGbwOpt, `"primitive_ordinal": 522`) || !strings.Contains(outGbwOpt, `"edmonds_karp_cross_check_exact_ok": true`) {
		t.Fatalf("unexpected gabowmincut-certify output: %s", outGbwOpt)
	}
	outGbwWarn := runCLI("gabowmincut-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-522nd-gabow")
	if !strings.Contains(outGbwWarn, `"WARN_GABOW_ARBOR_MARGIN"`) {
		t.Fatalf("unexpected gabowmincut-margin-drill output: %s", outGbwWarn)
	}
	outGbwChoke := runCLI("gabowmincut-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-522nd-gabow")
	if !strings.Contains(outGbwChoke, `"BLOCK_GABOW_CUT_CHOKE"`) {
		t.Fatalf("unexpected gabowmincut-choke-drill output: %s", outGbwChoke)
	}
	outGbwList := runCLI("gabowmincut-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGbwList, `"prod-522nd-gabow-v79"`) {
		t.Fatalf("unexpected gabowmincut-list output: %s", outGbwList)
	}

	// 3. 523rd Primitive CLI: Jeuring (1994) Online Palindromic Trace Symmetry (/observability)
	outJrgClean := runCLI("jeuring-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-523rd-jeuring-v79")
	if !strings.Contains(outJrgClean, `"verdict": "PASS"`) || !strings.Contains(outJrgClean, `"primitive_ordinal": 523`) || !strings.Contains(outJrgClean, `"all_streams_linear_3n_ok": true`) {
		t.Fatalf("unexpected jeuring-scan output: %s", outJrgClean)
	}
	outJrgWarn := runCLI("jeuring-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-523rd-jeuring")
	if !strings.Contains(outJrgWarn, `"WARN_JEURING_SYMMETRY_DRIFT"`) {
		t.Fatalf("unexpected jeuring-drift-drill output: %s", outJrgWarn)
	}
	outJrgStorm := runCLI("jeuring-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-523rd-jeuring")
	if !strings.Contains(outJrgStorm, `"BLOCK_JEURING_ROLLBACK_STORM"`) {
		t.Fatalf("unexpected jeuring-storm-drill output: %s", outJrgStorm)
	}
	outJrgList := runCLI("jeuring-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outJrgList, `"prod-523rd-jeuring-v79"`) {
		t.Fatalf("unexpected jeuring-list output: %s", outJrgList)
	}

	// 4. 524th Primitive CLI: Wynn (1956) Lozenge Epsilon Accelerator (/billing)
	outWynOpt := runCLI("wynnepsilon-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-524th-wynn-v79")
	if !strings.Contains(outWynOpt, `"verdict": "PASS"`) || !strings.Contains(outWynOpt, `"primitive_ordinal": 524`) || !strings.Contains(outWynOpt, `"lozenge_identity_verified_ok": true`) || !strings.Contains(outWynOpt, `"shanks_col2_aitken_exact_ok": true`) {
		t.Fatalf("unexpected wynnepsilon-solve output: %s", outWynOpt)
	}
	outWynWarn := runCLI("wynnepsilon-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-524th-wynn")
	if !strings.Contains(outWynWarn, `"WARN_WYNNEPSILON_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected wynnepsilon-margin-drill output: %s", outWynWarn)
	}
	outWynOver := runCLI("wynnepsilon-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-524th-wynn")
	if !strings.Contains(outWynOver, `"BLOCK_WYNNEPSILON_CAP_BREACH"`) {
		t.Fatalf("unexpected wynnepsilon-overcap-drill output: %s", outWynOver)
	}
	outWynList := runCLI("wynnepsilon-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outWynList, `"prod-524th-wynn-v79"`) {
		t.Fatalf("unexpected wynnepsilon-list output: %s", outWynList)
	}

	// Verify Schema v79 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave75#524PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v79-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave75#524PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTunedBMProofs,
		domain.TableGabowMinCutProofs,
		domain.TableJeuringScans,
		domain.TableWynnEpsilonPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave75-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/wynnepsilon-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"convergent_sla_tail_forecast"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `tabs` + `declarative-dialog-popover-control` +
	// `light-dismiss-a-dialog` + `prevent-page-scroll-under-modal-dialog`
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

	verifyWave75Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const tabWidget = sec.querySelector('.rf-w75-tabs[data-rf-tabs]');
			const tablist = tabWidget ? tabWidget.querySelector('.rf-w75-tablist') : null;
			const tabs = tablist ? [...tablist.querySelectorAll('[role="tab"]')] : [];
			const panels = tabWidget ? [...tabWidget.querySelectorAll(':scope > [role="tabpanel"]')] : [];
			const dlgTrigger = sec.querySelector('button[command="show-modal"][commandfor]');
			const dlg = sec.querySelector('dialog.rf-w75-dialog[closedby="any"]');
			const dlgClose = dlg ? dlg.querySelector('button[command="close"][commandfor]') : null;

			if (!tabWidget || !tablist || tabs.length !== 2 || panels.length !== 2 || !dlgTrigger || !dlg || !dlgClose) {
				return JSON.stringify({ err: 'missing_w75_nodes' });
			}

			const p0Style = getComputedStyle(panels[0]);
			const p1AttrInitial = panels[1].getAttribute('hidden');
			const noAriaControls = tabs.every((t) => !t.hasAttribute('aria-controls'));
			const focusgroupAttr = tablist.getAttribute('focusgroup') || '';
			const panelZeroBox =
				parseFloat(p0Style.paddingTop) === 0 &&
				parseFloat(p0Style.paddingBottom) === 0 &&
				parseFloat(p0Style.borderTopWidth) === 0 &&
				parseFloat(p0Style.marginTop) === 0;
			const underlineAfterBorder = parseFloat(getComputedStyle(tabs[0], '::after').borderBottomWidth) >= 2.5;

			// Switch to second tab and back
			tabs[1].click();
			const switchedOk =
				tabs[1].getAttribute('aria-selected') === 'true' &&
				tabs[1].hasAttribute('focusgroupstart') &&
				!tabs[0].hasAttribute('focusgroupstart') &&
				panels[1].hidden === false &&
				panels[0].getAttribute('hidden') === 'until-found';
			tabs[0].click();

			// Exercise declarative modal dialog open/close + CSS overscroll containment
			dlgTrigger.click();
			const modalOpened = dlg.open && dlg.matches(':modal');
			const dlgStyle = getComputedStyle(dlg);
			const backdropStyle = getComputedStyle(dlg, '::backdrop');
			const overscrollContained =
				dlgStyle.overscrollBehaviorY === 'contain' &&
				backdropStyle.overflowY === 'hidden' &&
				backdropStyle.overscrollBehaviorY === 'contain';
			const rootNotLocked =
				getComputedStyle(document.documentElement).overflowY !== 'hidden' &&
				getComputedStyle(document.body).overflowY !== 'hidden';
			const closeNotInDialogForm = !dlgClose.closest('form[method="dialog"]') && dlgClose.getAttribute('type') === 'button';
			dlgClose.click();
			const modalClosed = !dlg.open;

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				focusgroupNomemory: focusgroupAttr.includes('tablist') && focusgroupAttr.includes('nomemory'),
				noAriaControls,
				p1UntilFoundInitial: p1AttrInitial === 'until-found',
				panelZeroBox,
				underlineAfterBorder,
				switchedOk,
				modalOpened,
				overscrollContained,
				rootNotLocked,
				closeNotInDialogForm,
				modalClosed,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"focusgroupNomemory":true`,
			`"noAriaControls":true`,
			`"p1UntilFoundInitial":true`,
			`"panelZeroBox":true`,
			`"underlineAfterBorder":true`,
			`"switchedOk":true`,
			`"modalOpened":true`,
			`"overscrollContained":true`,
			`"rootNotLocked":true`,
			`"closeNotInDialogForm":true`,
			`"modalClosed":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 75 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const tabsEl = document.querySelector('#`+secID+` .rf-w75-tabs');
				if (!tabsEl) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 56;
				const top = tabsEl.getBoundingClientRect().top + window.scrollY - navH;
				window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
				return '';
			})()`)
			time.Sleep(80 * time.Millisecond)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave75-524@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tunedbm-section")
	verifyWave75Section("tunedbm-section", "BLOCK_TUNEDBM_COMPROMISED_BINARY", true)
	saveShot("after-wave75-servers-tunedbm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers tunedbm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gabowmincut-connectivity-section")
	verifyWave75Section("gabowmincut-connectivity-section", "BLOCK_GABOW_CUT_CHOKE", true)
	saveShot("after-wave75-networking-gabowmincut-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking gabowmincut")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("jeuring-symmetry-section")
	verifyWave75Section("jeuring-symmetry-section", "BLOCK_JEURING_ROLLBACK_STORM", true)
	saveShot("after-wave75-observability-jeuring-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability jeuring")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wynnepsilon-tariff-section")
	verifyWave75Section("wynnepsilon-tariff-section", "BLOCK_WYNNEPSILON_CAP_BREACH", true)
	saveShot("after-wave75-billing-wynnepsilon-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing wynnepsilon")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tunedbm-section")
	verifyWave75Section("tunedbm-section", "WARN_TUNEDBM_SIGNATURE_DRIFT", false)
	saveShot("after-wave75-servers-tunedbm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers tunedbm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gabowmincut-connectivity-section")
	verifyWave75Section("gabowmincut-connectivity-section", "WARN_GABOW_ARBOR_MARGIN", false)
	saveShot("after-wave75-networking-gabowmincut-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking gabowmincut")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("jeuring-symmetry-section")
	verifyWave75Section("jeuring-symmetry-section", "WARN_JEURING_SYMMETRY_DRIFT", false)
	saveShot("after-wave75-observability-jeuring-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability jeuring")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wynnepsilon-tariff-section")
	verifyWave75Section("wynnepsilon-tariff-section", "WARN_WYNNEPSILON_BUDGET_MARGIN", false)
	saveShot("after-wave75-billing-wynnepsilon-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing wynnepsilon")
}
