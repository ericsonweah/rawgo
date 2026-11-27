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

func TestWave76ApostolicoGiancarloPadbergRaoKMRAndLevinU(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave76-528@firstprinciplelab.test",
		"Wave 76 528-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 76 528 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave76-host-528", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 76 528 Primitives", "ApostolicoGiancarlo (525th) + PadbergRao (526th) + KMR (527th) + LevinU (528th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave76-528-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 76 Prod", Kind: "production", Domain: "era528.wave76.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave76-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w76-cli")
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

	// 1. 525th Primitive CLI: Apostolico-Giancarlo (1986) Skip-Memorizing Scanner (/servers + HostAgent RPC)
	outAgClean := runCLI("apostolicogiancarlo-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-525th-ag-v80")
	if !strings.Contains(outAgClean, `"verdict": "PASS"`) || !strings.Contains(outAgClean, `"host_agent_verified": true`) || !strings.Contains(outAgClean, `"primitive_ordinal": 525`) || !strings.Contains(outAgClean, `"linear_worst_case_2n_ok": true`) {
		t.Fatalf("unexpected apostolicogiancarlo-certify output: %s", outAgClean)
	}
	outAgWarn := runCLI("apostolicogiancarlo-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-525th-ag")
	if !strings.Contains(outAgWarn, `"WARN_AG_UNSIGNED_DRIFT"`) {
		t.Fatalf("unexpected apostolicogiancarlo-warn-drill output: %s", outAgWarn)
	}
	outAgBreach := runCLI("apostolicogiancarlo-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-525th-ag")
	if !strings.Contains(outAgBreach, `"BLOCK_AG_COMPROMISED_KMOD"`) {
		t.Fatalf("unexpected apostolicogiancarlo-breach-drill output: %s", outAgBreach)
	}
	outAgList := runCLI("apostolicogiancarlo-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outAgList, `"prod-525th-ag-v80"`) {
		t.Fatalf("unexpected apostolicogiancarlo-list output: %s", outAgList)
	}

	// 2. 526th Primitive CLI: Padberg-Rao (1982) Minimum T-Odd Cutset (/networking + HostAgent RPC)
	outPbrOpt := runCLI("padbergrao-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-526th-padbergrao-v80")
	if !strings.Contains(outPbrOpt, `"verdict": "PASS"`) || !strings.Contains(outPbrOpt, `"host_agent_verified": true`) || !strings.Contains(outPbrOpt, `"primitive_ordinal": 526`) || !strings.Contains(outPbrOpt, `"exhaustive_oracle_exact_ok": true`) {
		t.Fatalf("unexpected padbergrao-certify output: %s", outPbrOpt)
	}
	outPbrWarn := runCLI("padbergrao-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-526th-padbergrao")
	if !strings.Contains(outPbrWarn, `"WARN_PADBERGRAO_ODD_MARGIN"`) {
		t.Fatalf("unexpected padbergrao-margin-drill output: %s", outPbrWarn)
	}
	outPbrChoke := runCLI("padbergrao-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-526th-padbergrao")
	if !strings.Contains(outPbrChoke, `"BLOCK_PADBERGRAO_ODD_CUT_BREACH"`) {
		t.Fatalf("unexpected padbergrao-choke-drill output: %s", outPbrChoke)
	}
	outPbrList := runCLI("padbergrao-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outPbrList, `"prod-526th-padbergrao-v80"`) {
		t.Fatalf("unexpected padbergrao-list output: %s", outPbrList)
	}

	// 3. 527th Primitive CLI: Karp-Miller-Rosenberg (1972) Doubling Motif Detector (/observability)
	outKmrClean := runCLI("karpmillerrosenberg-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-527th-kmr-v80")
	if !strings.Contains(outKmrClean, `"verdict": "PASS"`) || !strings.Contains(outKmrClean, `"primitive_ordinal": 527`) || !strings.Contains(outKmrClean, `"doubling_equivalence_proven_ok": true`) {
		t.Fatalf("unexpected karpmillerrosenberg-scan output: %s", outKmrClean)
	}
	outKmrWarn := runCLI("karpmillerrosenberg-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-527th-kmr")
	if !strings.Contains(outKmrWarn, `"WARN_KMR_REPEATED_MOTIF"`) {
		t.Fatalf("unexpected karpmillerrosenberg-drift-drill output: %s", outKmrWarn)
	}
	outKmrStorm := runCLI("karpmillerrosenberg-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-527th-kmr")
	if !strings.Contains(outKmrStorm, `"BLOCK_KMR_LIVELOCK_CYCLE"`) {
		t.Fatalf("unexpected karpmillerrosenberg-storm-drill output: %s", outKmrStorm)
	}
	outKmrList := runCLI("karpmillerrosenberg-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKmrList, `"prod-527th-kmr-v80"`) {
		t.Fatalf("unexpected karpmillerrosenberg-list output: %s", outKmrList)
	}

	// 4. 528th Primitive CLI: Levin (1973) Remainder-Weighted u-Transform (/billing)
	outLvuOpt := runCLI("levinu-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-528th-levinu-v80")
	if !strings.Contains(outLvuOpt, `"verdict": "PASS"`) || !strings.Contains(outLvuOpt, `"primitive_ordinal": 528`) || !strings.Contains(outLvuOpt, `"levin_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected levinu-solve output: %s", outLvuOpt)
	}
	outLvuWarn := runCLI("levinu-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-528th-levinu")
	if !strings.Contains(outLvuWarn, `"WARN_LEVINU_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected levinu-margin-drill output: %s", outLvuWarn)
	}
	outLvuOver := runCLI("levinu-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-528th-levinu")
	if !strings.Contains(outLvuOver, `"BLOCK_LEVINU_CAP_BREACH"`) {
		t.Fatalf("unexpected levinu-overcap-drill output: %s", outLvuOver)
	}
	outLvuList := runCLI("levinu-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outLvuList, `"prod-528th-levinu-v80"`) {
		t.Fatalf("unexpected levinu-list output: %s", outLvuList)
	}

	// Verify Schema v80 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave76#528PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v80-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave76#528PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableApostolicoGiancarloProofs,
		domain.TablePadbergRaoProofs,
		domain.TableKMRScans,
		domain.TableLevinUPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave76-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/levinu-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"convergent_logarithmic_sla_tail"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `progress-ring` + `progress` + `toolbar` + `dynamic-sibling-styling`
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

	verifyWave76Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const ring = sec.querySelector('progress.rf-w76-ring');
			const ringCenter = sec.querySelector('.rf-w76-ring-center');
			const bar = sec.querySelector('progress.rf-w76-bar');
			const toolbar = sec.querySelector('.rf-w76-toolbar[role="toolbar"]');
			const grp = toolbar ? toolbar.querySelector('[role="group"]') : null;
			const sep = toolbar ? toolbar.querySelector('[role="separator"][aria-orientation="vertical"]') : null;
			const copyBtn = toolbar ? toolbar.querySelector('button[data-w76-copy]') : null;
			const chips = [...sec.querySelectorAll('.rf-w76-spectrum > .rf-w76-chip')];

			if (!ring || !ringCenter || !bar || !toolbar || !grp || !sep || !copyBtn || chips.length < 2) {
				return JSON.stringify({ err: 'missing_w76_nodes' });
			}

			const ringEmptyText = (ring.textContent || '') === '';
			const centerAriaHidden = ringCenter.getAttribute('aria-hidden') === 'true';
			const barStyle = getComputedStyle(bar);
			const barClipAndContainer = barStyle.overflowX === 'clip' && barStyle.containerType.includes('inline-size');
			const focusgroupToolbar = (toolbar.getAttribute('focusgroup') || '').includes('toolbar') && (toolbar.getAttribute('focusgroup') || '').includes('wrap');
			const copyHasNoAriaPressed = !copyBtn.hasAttribute('aria-pressed');
			const allToolbarBtns24 = [...toolbar.querySelectorAll('button')].every((b) => parseFloat(getComputedStyle(b).minInlineSize) >= 24 && parseFloat(getComputedStyle(b).minBlockSize) >= 24);
			const distinctChipColors = getComputedStyle(chips[0]).backgroundColor !== getComputedStyle(chips[1]).backgroundColor;

			// Test toolbar Pass filter toggle and restore to All
			const toggleBtns = [...grp.querySelectorAll('button[aria-pressed]')];
			const passBtn = toggleBtns.find((b) => b.dataset.w76Verdict === 'pass');
			const allBtn = toggleBtns.find((b) => b.dataset.w76Verdict === 'all');
			passBtn.click();
			const listEl = document.getElementById(toolbar.dataset.w76ListId);
			const rows = [...listEl.querySelectorAll(':scope > [data-w76-tone]')];
			const passFilterWorked =
				passBtn.getAttribute('aria-pressed') === 'true' &&
				allBtn.getAttribute('aria-pressed') === 'false' &&
				rows.some((r) => r.hidden === true) &&
				rows.some((r) => r.hidden === false);
			allBtn.click();
			const allRestored = rows.every((r) => r.hidden === false);

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				ringEmptyText,
				centerAriaHidden,
				barClipAndContainer,
				focusgroupToolbar,
				copyHasNoAriaPressed,
				allToolbarBtns24,
				distinctChipColors,
				passFilterWorked,
				allRestored,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"ringEmptyText":true`,
			`"centerAriaHidden":true`,
			`"barClipAndContainer":true`,
			`"focusgroupToolbar":true`,
			`"copyHasNoAriaPressed":true`,
			`"allToolbarBtns24":true`,
			`"distinctChipColors":true`,
			`"passFilterWorked":true`,
			`"allRestored":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 76 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const ringWrap = document.querySelector('#`+secID+` .rf-w76-ring-wrap');
				if (!ringWrap) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 56;
				const top = ringWrap.getBoundingClientRect().top + window.scrollY - navH;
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
		document.getElementById('login-email').value = 'wave76-528@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("apostolicogiancarlo-section")
	verifyWave76Section("apostolicogiancarlo-section", "BLOCK_AG_COMPROMISED_KMOD", true)
	saveShot("after-wave76-servers-apostolicogiancarlo-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers apostolicogiancarlo")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("padbergrao-connectivity-section")
	verifyWave76Section("padbergrao-connectivity-section", "BLOCK_PADBERGRAO_ODD_CUT_BREACH", true)
	saveShot("after-wave76-networking-padbergrao-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking padbergrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kmr-motif-section")
	verifyWave76Section("kmr-motif-section", "BLOCK_KMR_LIVELOCK_CYCLE", true)
	saveShot("after-wave76-observability-kmr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability kmr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinu-tariff-section")
	verifyWave76Section("levinu-tariff-section", "BLOCK_LEVINU_CAP_BREACH", true)
	saveShot("after-wave76-billing-levinu-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing levinu")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("apostolicogiancarlo-section")
	verifyWave76Section("apostolicogiancarlo-section", "WARN_AG_UNSIGNED_DRIFT", false)
	saveShot("after-wave76-servers-apostolicogiancarlo-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers apostolicogiancarlo")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("padbergrao-connectivity-section")
	verifyWave76Section("padbergrao-connectivity-section", "WARN_PADBERGRAO_ODD_MARGIN", false)
	saveShot("after-wave76-networking-padbergrao-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking padbergrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kmr-motif-section")
	verifyWave76Section("kmr-motif-section", "WARN_KMR_REPEATED_MOTIF", false)
	saveShot("after-wave76-observability-kmr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability kmr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("levinu-tariff-section")
	verifyWave76Section("levinu-tariff-section", "WARN_LEVINU_BUDGET_MARGIN", false)
	saveShot("after-wave76-billing-levinu-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing levinu")
}
