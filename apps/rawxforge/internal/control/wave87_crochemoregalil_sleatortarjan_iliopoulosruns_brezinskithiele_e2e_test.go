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

func TestWave87CrochemoreGalilSleatorTarjanIliopoulosRunsAndBrezinskiThiele(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave87@firstprinciplelab.test",
		"Wave 87 Milestone 570 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 87 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave87-host-572", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 87 Horizons (570th Milestone)", "CrochemoreGalil (569th) + SleatorTarjanFlow (570th) + IliopoulosRuns (571st) + BrezinskiThiele (572nd)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave87-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 87 Prod", Kind: "production", Domain: "era572.wave87.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave87-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w87-cli")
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

	// 1. 569th Primitive CLI: Crochemore-Galil (1994/1997) Six-Russian Scanner (/servers + HostAgent RPC)
	outCglClean := runCLI("crochemoregalil-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-569th-crochemoregalil-v91")
	if !strings.Contains(outCglClean, `"verdict": "PASS"`) || !strings.Contains(outCglClean, `"host_agent_verified": true`) || !strings.Contains(outCglClean, `"primitive_ordinal": 569`) || !strings.Contains(outCglClean, `"constant_workspace_all_ok": true`) {
		t.Fatalf("unexpected crochemoregalil-certify output: %s", outCglClean)
	}
	outCglWarn := runCLI("crochemoregalil-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-569th-crochemoregalil")
	if !strings.Contains(outCglWarn, `"WARN_CROCHEMOREGALIL_KPROBE_DRIFT"`) {
		t.Fatalf("unexpected crochemoregalil-warn-drill output: %s", outCglWarn)
	}
	outCglBreach := runCLI("crochemoregalil-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-569th-crochemoregalil")
	if !strings.Contains(outCglBreach, `"BLOCK_CROCHEMOREGALIL_IO_URING_ESCAPE"`) {
		t.Fatalf("unexpected crochemoregalil-breach-drill output: %s", outCglBreach)
	}
	outCglList := runCLI("crochemoregalil-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCglList, `"prod-569th-crochemoregalil-v91"`) {
		t.Fatalf("unexpected crochemoregalil-list output: %s", outCglList)
	}

	// 2. 570th Milestone Primitive CLI: Sleator & Tarjan (1983) Dynamic-Tree Flow (/networking + HostAgent RPC)
	outStfOpt := runCLI("sleatortarjanflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-570th-sleatortarjan-v91")
	if !strings.Contains(outStfOpt, `"verdict": "PASS"`) || !strings.Contains(outStfOpt, `"host_agent_verified": true`) || !strings.Contains(outStfOpt, `"primitive_ordinal": 570`) || !strings.Contains(outStfOpt, `"dynamic_tree_invariants_all_ok": true`) {
		t.Fatalf("unexpected sleatortarjanflow-certify output: %s", outStfOpt)
	}
	outStfWarn := runCLI("sleatortarjanflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-570th-sleatortarjan")
	if !strings.Contains(outStfWarn, `"WARN_SLEATORTARJAN_TREE_MARGIN"`) {
		t.Fatalf("unexpected sleatortarjanflow-margin-drill output: %s", outStfWarn)
	}
	outStfChoke := runCLI("sleatortarjanflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-570th-sleatortarjan")
	if !strings.Contains(outStfChoke, `"BLOCK_SLEATORTARJAN_CHOKE_CUT"`) {
		t.Fatalf("unexpected sleatortarjanflow-choke-drill output: %s", outStfChoke)
	}
	outStfList := runCLI("sleatortarjanflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outStfList, `"prod-570th-sleatortarjan-v91"`) {
		t.Fatalf("unexpected sleatortarjanflow-list output: %s", outStfList)
	}

	// 3. 571st Primitive CLI: Iliopoulos et al. (2011/2014) Three-Squares & Prefix-Normal Runs (/observability)
	outIlrClean := runCLI("iliopoulosruns-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-571st-iliopoulosruns-v91")
	if !strings.Contains(outIlrClean, `"verdict": "PASS"`) || !strings.Contains(outIlrClean, `"primitive_ordinal": 571`) || !strings.Contains(outIlrClean, `"three_squares_lemma_all_ok": true`) {
		t.Fatalf("unexpected iliopoulosruns-scan output: %s", outIlrClean)
	}
	outIlrWarn := runCLI("iliopoulosruns-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-571st-iliopoulosruns")
	if !strings.Contains(outIlrWarn, `"WARN_ILIOPOULOSRUNS_PREFIX_DRIFT"`) {
		t.Fatalf("unexpected iliopoulosruns-drift-drill output: %s", outIlrWarn)
	}
	outIlrStorm := runCLI("iliopoulosruns-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-571st-iliopoulosruns")
	if !strings.Contains(outIlrStorm, `"BLOCK_ILIOPOULOSRUNS_SQUARE_STORM"`) {
		t.Fatalf("unexpected iliopoulosruns-storm-drill output: %s", outIlrStorm)
	}
	outIlrList := runCLI("iliopoulosruns-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outIlrList, `"prod-571st-iliopoulosruns-v91"`) {
		t.Fatalf("unexpected iliopoulosruns-list output: %s", outIlrList)
	}

	// 4. 572nd Primitive CLI: Brezinski (1980) Thiele Continued-Fraction Extrapolator (/billing)
	outBztOpt := runCLI("brezinskithiele-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-572nd-brezinskithiele-v91")
	if !strings.Contains(outBztOpt, `"verdict": "PASS"`) || !strings.Contains(outBztOpt, `"primitive_ordinal": 572`) || !strings.Contains(outBztOpt, `"thiele_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected brezinskithiele-solve output: %s", outBztOpt)
	}
	outBztWarn := runCLI("brezinskithiele-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-572nd-brezinskithiele")
	if !strings.Contains(outBztWarn, `"WARN_BREZINSKITHIELE_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected brezinskithiele-margin-drill output: %s", outBztWarn)
	}
	outBztOver := runCLI("brezinskithiele-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-572nd-brezinskithiele")
	if !strings.Contains(outBztOver, `"BLOCK_BREZINSKITHIELE_CAP_BREACH"`) {
		t.Fatalf("unexpected brezinskithiele-overcap-drill output: %s", outBztOver)
	}
	outBztList := runCLI("brezinskithiele-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBztList, `"prod-572nd-brezinskithiele-v91"`) {
		t.Fatalf("unexpected brezinskithiele-list output: %s", outBztList)
	}

	// Verify Schema v91 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave87#570thMilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v91-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave87#570thMilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCrochemoreGalilProofs,
		domain.TableSleatorTarjanFlowProofs,
		domain.TableIliopoulosRunsScans,
		domain.TableBrezinskiThielePlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave87-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/brezinskithiele-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"brezinski_thiele_rational_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `animate-to-from-top-layer` + `animate-element-entry-exit` +
	// `content-first-noise-reduction` + `physics-based-easing`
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

	verifyWave87Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const cards = [...sec.querySelectorAll('article.rf-w85-card')];
			const detailsEl = sec.querySelector('details.rf-w87-details');
			const popBtn = sec.querySelector('[popovertarget]');
			const popEl = sec.querySelector('[popover].rf-w87-popover');
			const openDlgBtn = sec.querySelector('[data-w87-open-dialog]');
			const dlg = sec.querySelector('dialog.rf-w87-dialog');
			const noteEl = sec.querySelector('.rf-w87-note');
			const springPill = sec.querySelector('.rf-w87-spring-pill');
			if (cards.length < 3 || !detailsEl || !popBtn || !popEl || !openDlgBtn || !dlg || !noteEl || !springPill) {
				return JSON.stringify({ err: 'missing_w87_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1;

			// 1. animate-to-from-top-layer: overlay + display discrete transitions + :where(:not([data-closing]))
			openDlgBtn.click();
			const modalOpen = dlg.matches(':modal');
			const dlgStyle = getComputedStyle(dlg);
			const topLayerAnimOK = modalOpen &&
				dlgStyle.transitionProperty.includes('overlay') &&
				dlgStyle.transitionProperty.includes('display') &&
				dlgStyle.transitionBehavior.includes('allow-discrete');
			dlg.close();

			// 2. animate-element-entry-exit: .rf-w87-note transitions display, opacity, translate with allow-discrete
			const noteStyle = getComputedStyle(noteEl);
			const entryExitOK = !noteEl.hidden &&
				noteStyle.transitionProperty.includes('display') &&
				noteStyle.transitionProperty.includes('opacity') &&
				noteStyle.transitionProperty.includes('translate') &&
				noteStyle.transitionBehavior.includes('allow-discrete');

			// 3. content-first-noise-reduction: <details> starts collapsed (!detailsEl.open), no auto-opened dialog/popover on load, popover toggles cleanly
			const detailsCollapsedByDefault = !detailsEl.open && !popEl.matches(':popover-open');
			popEl.showPopover();
			const popOpened = popEl.matches(':popover-open');
			popEl.hidePopover();
			const noiseReductionOK = detailsCollapsedByDefault && popOpened;

			// 4. physics-based-easing: linear(...) spring easing applied ONLY to transform (not opacity!) with non-zero duration
			const spStyle = getComputedStyle(springPill);
			const physicsSpringOK = spStyle.transitionProperty === 'transform' &&
				!spStyle.transitionProperty.includes('opacity') &&
				spStyle.transitionTimingFunction.startsWith('linear(') &&
				parseFloat(spStyle.transitionDuration) > 0;

			let hasStartingStyleRule = false;
			let hasPopoverFallbackRule = false;
			let hasSupportsNotLinearRule = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('@starting-style')) hasStartingStyleRule = true;
						if (txt.includes('not selector(:popover-open)')) hasPopoverFallbackRule = true;
						if (txt.includes('not (animation-timing-function: linear(0, 1))')) hasSupportsNotLinearRule = true;
					}
				} catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				topLayerAnimOK,
				entryExitOK,
				noiseReductionOK,
				physicsSpringOK,
				hasStartingStyleRule,
				hasPopoverFallbackRule,
				hasSupportsNotLinearRule,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"topLayerAnimOK":true`,
			`"entryExitOK":true`,
			`"noiseReductionOK":true`,
			`"physicsSpringOK":true`,
			`"hasStartingStyleRule":true`,
			`"hasPopoverFallbackRule":true`,
			`"hasSupportsNotLinearRule":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 87 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const sc = document.querySelector('#`+secID+` .rf-w82-scroller');
				if (!sc) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 44;
				const top = sc.getBoundingClientRect().top + window.scrollY - navH;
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
		document.getElementById('login-email').value = 'wave87@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoregalil-lsm-section")
	verifyWave87Section("crochemoregalil-lsm-section", "BLOCK_CROCHEMOREGALIL_IO_URING_ESCAPE", true)
	saveShot("after-wave87-servers-crochemoregalil-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers crochemoregalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sleatortarjanflow-tree-section")
	verifyWave87Section("sleatortarjanflow-tree-section", "BLOCK_SLEATORTARJAN_CHOKE_CUT", true)
	saveShot("after-wave87-networking-sleatortarjanflow-570th-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking sleatortarjanflow 570th")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("iliopoulosruns-threesquares-section")
	verifyWave87Section("iliopoulosruns-threesquares-section", "BLOCK_ILIOPOULOSRUNS_SQUARE_STORM", true)
	saveShot("after-wave87-observability-iliopoulosruns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability iliopoulosruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskithiele-horizon-section")
	verifyWave87Section("brezinskithiele-horizon-section", "BLOCK_BREZINSKITHIELE_CAP_BREACH", true)
	saveShot("after-wave87-billing-brezinskithiele-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing brezinskithiele")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoregalil-lsm-section")
	verifyWave87Section("crochemoregalil-lsm-section", "BLOCK_CROCHEMOREGALIL_IO_URING_ESCAPE", false)
	saveShot("after-wave87-servers-crochemoregalil-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers crochemoregalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sleatortarjanflow-tree-section")
	verifyWave87Section("sleatortarjanflow-tree-section", "BLOCK_SLEATORTARJAN_CHOKE_CUT", false)
	saveShot("after-wave87-networking-sleatortarjanflow-570th-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking sleatortarjanflow 570th")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("iliopoulosruns-threesquares-section")
	verifyWave87Section("iliopoulosruns-threesquares-section", "BLOCK_ILIOPOULOSRUNS_SQUARE_STORM", false)
	saveShot("after-wave87-observability-iliopoulosruns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability iliopoulosruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskithiele-horizon-section")
	verifyWave87Section("brezinskithiele-horizon-section", "BLOCK_BREZINSKITHIELE_CAP_BREACH", false)
	saveShot("after-wave87-billing-brezinskithiele-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing brezinskithiele")

	cdp.assertZeroBrowserErrors(t)
}
