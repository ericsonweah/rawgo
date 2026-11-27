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

func TestWave78ColussiGalilCherkasskyGoldbergSmythRunAndBorwein(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave78-536@firstprinciplelab.test",
		"Wave 78 536-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 78 536 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave78-host-536", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 78 536 Primitives", "ColussiGalil (533rd) + CherkasskyGoldberg (534th) + SmythRun (535th) + Borwein (536th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave78-536-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 78 Prod", Kind: "production", Domain: "era536.wave78.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave78-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w78-cli")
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

	// 1. 533rd Primitive CLI: Colussi (1991) + Galil-Giancarlo (1992) <= 4/3*N Scanner (/servers + HostAgent RPC)
	outCglClean := runCLI("colussigalil-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-533rd-colussigalil-v82")
	if !strings.Contains(outCglClean, `"verdict": "PASS"`) || !strings.Contains(outCglClean, `"host_agent_verified": true`) || !strings.Contains(outCglClean, `"primitive_ordinal": 533`) || !strings.Contains(outCglClean, `"galil_four_thirds_proven_ok": true`) {
		t.Fatalf("unexpected colussigalil-certify output: %s", outCglClean)
	}
	outCglWarn := runCLI("colussigalil-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-533rd-colussigalil")
	if !strings.Contains(outCglWarn, `"WARN_COLUSSIGALIL_PTRACE_DRIFT"`) {
		t.Fatalf("unexpected colussigalil-warn-drill output: %s", outCglWarn)
	}
	outCglBreach := runCLI("colussigalil-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-533rd-colussigalil")
	if !strings.Contains(outCglBreach, `"BLOCK_COLUSSIGALIL_COMPROMISED_SYSCALL"`) {
		t.Fatalf("unexpected colussigalil-breach-drill output: %s", outCglBreach)
	}
	outCglList := runCLI("colussigalil-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCglList, `"prod-533rd-colussigalil-v82"`) {
		t.Fatalf("unexpected colussigalil-list output: %s", outCglList)
	}

	// 2. 534th Primitive CLI: Cherkassky-Goldberg (1997) Global+Gap Push-Relabel (/networking + HostAgent RPC)
	outChgOpt := runCLI("cherkasskygoldberg-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-534th-cherkassky-v82")
	if !strings.Contains(outChgOpt, `"verdict": "PASS"`) || !strings.Contains(outChgOpt, `"host_agent_verified": true`) || !strings.Contains(outChgOpt, `"primitive_ordinal": 534`) || !strings.Contains(outChgOpt, `"edmonds_karp_exact_match_ok": true`) {
		t.Fatalf("unexpected cherkasskygoldberg-certify output: %s", outChgOpt)
	}
	outChgWarn := runCLI("cherkasskygoldberg-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-534th-cherkassky")
	if !strings.Contains(outChgWarn, `"WARN_CHERKASSKYGOLDBERG_TRUNK_MARGIN"`) {
		t.Fatalf("unexpected cherkasskygoldberg-margin-drill output: %s", outChgWarn)
	}
	outChgChoke := runCLI("cherkasskygoldberg-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-534th-cherkassky")
	if !strings.Contains(outChgChoke, `"BLOCK_CHERKASSKYGOLDBERG_TRUNK_CHOKE"`) {
		t.Fatalf("unexpected cherkasskygoldberg-choke-drill output: %s", outChgChoke)
	}
	outChgList := runCLI("cherkasskygoldberg-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outChgList, `"prod-534th-cherkassky-v82"`) {
		t.Fatalf("unexpected cherkasskygoldberg-list output: %s", outChgList)
	}

	// 3. 535th Primitive CLI: Smyth / Bannai Lyndon-Root Maximal Runs (/observability)
	outSmrClean := runCLI("smythrun-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-535th-smythrun-v82")
	if !strings.Contains(outSmrClean, `"verdict": "PASS"`) || !strings.Contains(outSmrClean, `"primitive_ordinal": 535`) || !strings.Contains(outSmrClean, `"runs_theorem_rho_lt_n_proven_ok": true`) {
		t.Fatalf("unexpected smythrun-scan output: %s", outSmrClean)
	}
	outSmrWarn := runCLI("smythrun-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-535th-smythrun")
	if !strings.Contains(outSmrWarn, `"WARN_SMYTHRUN_RETRY_ECHO"`) {
		t.Fatalf("unexpected smythrun-drift-drill output: %s", outSmrWarn)
	}
	outSmrStorm := runCLI("smythrun-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-535th-smythrun")
	if !strings.Contains(outSmrStorm, `"BLOCK_SMYTHRUN_PERIODIC_STORM"`) {
		t.Fatalf("unexpected smythrun-storm-drill output: %s", outSmrStorm)
	}
	outSmrList := runCLI("smythrun-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outSmrList, `"prod-535th-smythrun-v82"`) {
		t.Fatalf("unexpected smythrun-list output: %s", outSmrList)
	}

	// 4. 536th Primitive CLI: Borwein (1995) Chebyshev Alternating Series Accelerator (/billing)
	outBrwOpt := runCLI("borwein-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-536th-borwein-v82")
	if !strings.Contains(outBrwOpt, `"verdict": "PASS"`) || !strings.Contains(outBrwOpt, `"primitive_ordinal": 536`) || !strings.Contains(outBrwOpt, `"borwein_outperforms_euler_ok": true`) || !strings.Contains(outBrwOpt, `"convex_barycentric_proven_ok": true`) {
		t.Fatalf("unexpected borwein-solve output: %s", outBrwOpt)
	}
	outBrwWarn := runCLI("borwein-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-536th-borwein")
	if !strings.Contains(outBrwWarn, `"WARN_BORWEIN_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected borwein-margin-drill output: %s", outBrwWarn)
	}
	outBrwOver := runCLI("borwein-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-536th-borwein")
	if !strings.Contains(outBrwOver, `"BLOCK_BORWEIN_CAP_BREACH"`) {
		t.Fatalf("unexpected borwein-overcap-drill output: %s", outBrwOver)
	}
	outBrwList := runCLI("borwein-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBrwList, `"prod-536th-borwein-v82"`) {
		t.Fatalf("unexpected borwein-list output: %s", outBrwList)
	}

	// Verify Schema v82 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave78#536PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v82-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave78#536PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableColussiGalilProofs,
		domain.TableCherkasskyGoldbergProofs,
		domain.TableSmythRunScans,
		domain.TableBorweinPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave78-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/borwein-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"chebyshev_rebate_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `custom-button-actions` + `viewport-aware-dropdowns` +
	// `precise-text-alignment` + `visual-effects`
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

	verifyWave78Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const deck = sec.querySelector('.rf-w78-deck[id]');
			const cards = [...sec.querySelectorAll('article.rf-w78-card')];
			const compactBtn = sec.querySelector('button.rf-w78-cmd-btn[command="--compact-proof"]');
			const resetBtn = sec.querySelector('button.rf-w78-cmd-btn[command="--reset-proof"]');
			const popBtn = sec.querySelector('button.rf-w78-popover-btn[popovertarget]');
			const popEl = popBtn ? document.getElementById(popBtn.getAttribute('popovertarget')) : null;
			const pill = sec.querySelector('.rf-w78-pill');
			const pie = sec.querySelector('.rf-w78-pie');

			if (!deck || cards.length < 3 || !compactBtn || !resetBtn || !popBtn || !popEl || !pill || !pie) {
				return JSON.stringify({ err: 'missing_w78_nodes', cards: cards.length });
			}

			const c0 = cards[0];
			const noCardInternalClip = c0.getBoundingClientRect().right <= sec.getBoundingClientRect().right + 1;

			// 1. custom-button-actions: --compact-proof & --reset-proof sync aria-pressed & .is-compact
			compactBtn.click();
			const toggledCompactOK = deck.classList.contains('is-compact') && compactBtn.getAttribute('aria-pressed') === 'true';
			resetBtn.click();
			const resetCompactOK = !deck.classList.contains('is-compact') && compactBtn.getAttribute('aria-pressed') === 'false';

			// 2. viewport-aware-dropdowns: popover="auto", NO role="menu", NO aria-haspopup
			const popoverSemanticsOK =
				popEl.getAttribute('popover') === 'auto' &&
				!popEl.hasAttribute('role') &&
				!popBtn.hasAttribute('aria-haspopup');
			popBtn.click();
			const popOpenedOK = popEl.matches(':popover-open') || popEl.classList.contains(':popover-open');
			try { popEl.hidePopover(); } catch { popEl.classList.remove(':popover-open'); }

			// 3. visual-effects: conic-gradient pie paired with visible text
			const pieBg = getComputedStyle(pie).backgroundImage || '';
			const pieHasConicOK = pieBg.includes('conic-gradient');

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				toggledCompactOK,
				resetCompactOK,
				popoverSemanticsOK,
				popOpenedOK,
				pieHasConicOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"toggledCompactOK":true`,
			`"resetCompactOK":true`,
			`"popoverSemanticsOK":true`,
			`"popOpenedOK":true`,
			`"pieHasConicOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 78 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const deckEl = document.querySelector('#`+secID+` .rf-w78-deck');
				if (!deckEl) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 56;
				const top = deckEl.getBoundingClientRect().top + window.scrollY - navH;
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
		document.getElementById('login-email').value = 'wave78-536@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussigalil-scanner-section")
	verifyWave78Section("colussigalil-scanner-section", "BLOCK_COLUSSIGALIL_COMPROMISED_SYSCALL", true)
	saveShot("after-wave78-servers-colussigalil-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers colussigalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cherkasskygoldberg-flow-section")
	verifyWave78Section("cherkasskygoldberg-flow-section", "BLOCK_CHERKASSKYGOLDBERG_TRUNK_CHOKE", true)
	saveShot("after-wave78-networking-cherkasskygoldberg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking cherkasskygoldberg")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("smythrun-maximal-section")
	verifyWave78Section("smythrun-maximal-section", "BLOCK_SMYTHRUN_PERIODIC_STORM", true)
	saveShot("after-wave78-observability-smythrun-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability smythrun")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("borwein-chebyshev-section")
	verifyWave78Section("borwein-chebyshev-section", "BLOCK_BORWEIN_CAP_BREACH", true)
	saveShot("after-wave78-billing-borwein-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing borwein")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussigalil-scanner-section")
	verifyWave78Section("colussigalil-scanner-section", "WARN_COLUSSIGALIL_PTRACE_DRIFT", false)
	saveShot("after-wave78-servers-colussigalil-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers colussigalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cherkasskygoldberg-flow-section")
	verifyWave78Section("cherkasskygoldberg-flow-section", "WARN_CHERKASSKYGOLDBERG_TRUNK_MARGIN", false)
	saveShot("after-wave78-networking-cherkasskygoldberg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking cherkasskygoldberg")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("smythrun-maximal-section")
	verifyWave78Section("smythrun-maximal-section", "WARN_SMYTHRUN_RETRY_ECHO", false)
	saveShot("after-wave78-observability-smythrun-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability smythrun")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("borwein-chebyshev-section")
	verifyWave78Section("borwein-chebyshev-section", "WARN_BORWEIN_BUDGET_MARGIN", false)
	saveShot("after-wave78-billing-borwein-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing borwein")
}
