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

func TestWave86GalilParkGabowScalingBadkobehRunsAndSidiDTrans(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave86@firstprinciplelab.test",
		"Wave 86 Horizon Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 86 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave86-host-568", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 86 Horizons", "GalilPark (565th) + GabowScaling (566th) + BadkobehRuns (567th) + SidiDTrans (568th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave86-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 86 Prod", Kind: "production", Domain: "era568.wave86.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave86-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w86-cli")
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

	// 1. 565th Primitive CLI: Galil & Park (1990/1992) Witness-Free Scanner (/servers + HostAgent RPC)
	outGlpClean := runCLI("galilpark-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-565th-galilpark-v90")
	if !strings.Contains(outGlpClean, `"verdict": "PASS"`) || !strings.Contains(outGlpClean, `"host_agent_verified": true`) || !strings.Contains(outGlpClean, `"primitive_ordinal": 565`) || !strings.Contains(outGlpClean, `"witness_free_space_all_ok": true`) {
		t.Fatalf("unexpected galilpark-certify output: %s", outGlpClean)
	}
	outGlpWarn := runCLI("galilpark-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-565th-galilpark")
	if !strings.Contains(outGlpWarn, `"WARN_GALILPARK_PTRACE_DRIFT"`) {
		t.Fatalf("unexpected galilpark-warn-drill output: %s", outGlpWarn)
	}
	outGlpBreach := runCLI("galilpark-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-565th-galilpark")
	if !strings.Contains(outGlpBreach, `"BLOCK_GALILPARK_USERFAULTFD_ESCAPE"`) {
		t.Fatalf("unexpected galilpark-breach-drill output: %s", outGlpBreach)
	}
	outGlpList := runCLI("galilpark-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGlpList, `"prod-565th-galilpark-v90"`) {
		t.Fatalf("unexpected galilpark-list output: %s", outGlpList)
	}

	// 2. 566th Primitive CLI: Gabow (1985) O(VE log U) Bit-Scaling Flow (/networking + HostAgent RPC)
	outGbwOpt := runCLI("gabowscaling-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-566th-gabowscaling-v90")
	if !strings.Contains(outGbwOpt, `"verdict": "PASS"`) || !strings.Contains(outGbwOpt, `"host_agent_verified": true`) || !strings.Contains(outGbwOpt, `"primitive_ordinal": 566`) || !strings.Contains(outGbwOpt, `"phase_augment_at_most_edges_all_ok": true`) {
		t.Fatalf("unexpected gabowscaling-certify output: %s", outGbwOpt)
	}
	outGbwWarn := runCLI("gabowscaling-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-566th-gabowscaling")
	if !strings.Contains(outGbwWarn, `"WARN_GABOWSCALING_BIT_MARGIN"`) {
		t.Fatalf("unexpected gabowscaling-margin-drill output: %s", outGbwWarn)
	}
	outGbwChoke := runCLI("gabowscaling-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-566th-gabowscaling")
	if !strings.Contains(outGbwChoke, `"BLOCK_GABOWSCALING_CHOKE_CUT"`) {
		t.Fatalf("unexpected gabowscaling-choke-drill output: %s", outGbwChoke)
	}
	outGbwList := runCLI("gabowscaling-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGbwList, `"prod-566th-gabowscaling-v90"`) {
		t.Fatalf("unexpected gabowscaling-list output: %s", outGbwList)
	}

	// 3. 567th Primitive CLI: Badkobeh et al. (2012/2014) Minimal-Square & Sparse L-Root Runs (/observability)
	outBdkClean := runCLI("badkobehruns-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-567th-badkobehruns-v90")
	if !strings.Contains(outBdkClean, `"verdict": "PASS"`) || !strings.Contains(outBdkClean, `"primitive_ordinal": 567`) || !strings.Contains(outBdkClean, `"distinct_squares_bound_all_ok": true`) {
		t.Fatalf("unexpected badkobehruns-scan output: %s", outBdkClean)
	}
	outBdkWarn := runCLI("badkobehruns-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-567th-badkobehruns")
	if !strings.Contains(outBdkWarn, `"WARN_BADKOBEHRUNS_SQUARE_DRIFT"`) {
		t.Fatalf("unexpected badkobehruns-drift-drill output: %s", outBdkWarn)
	}
	outBdkStorm := runCLI("badkobehruns-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-567th-badkobehruns")
	if !strings.Contains(outBdkStorm, `"BLOCK_BADKOBEHRUNS_SQUARE_STORM"`) {
		t.Fatalf("unexpected badkobehruns-storm-drill output: %s", outBdkStorm)
	}
	outBdkList := runCLI("badkobehruns-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBdkList, `"prod-567th-badkobehruns-v90"`) {
		t.Fatalf("unexpected badkobehruns-list output: %s", outBdkList)
	}

	// 4. 568th Primitive CLI: Sidi (1979/2003) Generalized d^(m)-Transformation (/billing)
	outSddOpt := runCLI("sididtrans-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-568th-sididtrans-v90")
	if !strings.Contains(outSddOpt, `"verdict": "PASS"`) || !strings.Contains(outSddOpt, `"primitive_ordinal": 568`) || !strings.Contains(outSddOpt, `"sidi_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected sididtrans-solve output: %s", outSddOpt)
	}
	outSddWarn := runCLI("sididtrans-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-568th-sididtrans")
	if !strings.Contains(outSddWarn, `"WARN_SIDIDTRANS_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected sididtrans-margin-drill output: %s", outSddWarn)
	}
	outSddOver := runCLI("sididtrans-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-568th-sididtrans")
	if !strings.Contains(outSddOver, `"BLOCK_SIDIDTRANS_CAP_BREACH"`) {
		t.Fatalf("unexpected sididtrans-overcap-drill output: %s", outSddOver)
	}
	outSddList := runCLI("sididtrans-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outSddList, `"prod-568th-sididtrans-v90"`) {
		t.Fatalf("unexpected sididtrans-list output: %s", outSddList)
	}

	// Verify Schema v90 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave86#568thHorizonDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v90-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave86#568thHorizonDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGalilParkProofs,
		domain.TableGabowScalingProofs,
		domain.TableBadkobehRunsScans,
		domain.TableSidiDTransPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave86-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/sididtrans-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"sidi_dm_oscillatory_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `prevent-page-scroll-under-modal-dialog` + `brand-consistent-forms` +
	// `child-state-based-styling` + `single-line-overflow`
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

	verifyWave86Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const cards = [...sec.querySelectorAll('article.rf-w85-card')];
			const brandForm = sec.querySelector('.rf-w86-brand-form');
			const stateBox = sec.querySelector('.rf-w86-state-box');
			const checkbox = sec.querySelector('input.rf-w86-brand-checkbox');
			const oneline = sec.querySelector('.rf-w86-oneline');
			const openBtn = sec.querySelector('[data-w86-open-dialog]');
			const dlg = sec.querySelector('dialog.rf-w86-dialog');
			if (cards.length < 3 || !brandForm || !stateBox || !checkbox || !oneline || !openBtn || !dlg) {
				return JSON.stringify({ err: 'missing_w86_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1;

			// 1. prevent-page-scroll-under-modal-dialog: open via showModal(), verify :modal overscroll-behavior: contain + ::backdrop overflow: hidden & overscroll-behavior: contain, then close!
			openBtn.click();
			const modalOpen = dlg.matches(':modal');
			const dlgStyle = getComputedStyle(dlg);
			const bdStyle = getComputedStyle(dlg, '::backdrop');
			const modalContainOK = modalOpen &&
				dlgStyle.overscrollBehaviorX === 'contain' &&
				dlgStyle.overscrollBehaviorY === 'contain' &&
				bdStyle.overflowX === 'hidden' &&
				bdStyle.overflowY === 'hidden' &&
				bdStyle.overscrollBehaviorX === 'contain' &&
				bdStyle.overscrollBehaviorY === 'contain';
			dlg.close();

			// 2. brand-consistent-forms: high-contrast indigo accent-color rgb(67, 56, 202) + color-scheme: light dark
			const formStyle = getComputedStyle(brandForm);
			const brandFormOK = formStyle.accentColor === 'rgb(67, 56, 202)' &&
				formStyle.colorScheme.includes('light') && formStyle.colorScheme.includes('dark');

			// 3. child-state-based-styling: .rf-w86-state-box:has(.rf-w86-brand-checkbox:checked) switches --w86-box-bg & backgroundColor rgb(238, 242, 255) <-> rgb(248, 250, 252)
			const prevTrans = stateBox.style.transition;
			stateBox.style.transition = 'none';
			void stateBox.offsetHeight;
			const checkedVar = getComputedStyle(stateBox).getPropertyValue('--w86-box-bg').trim();
			const checkedBg = getComputedStyle(stateBox).backgroundColor;
			checkbox.checked = false;
			checkbox.dispatchEvent(new Event('change', { bubbles: true }));
			void stateBox.offsetHeight;
			const uncheckedVar = getComputedStyle(stateBox).getPropertyValue('--w86-box-bg').trim();
			const uncheckedBg = getComputedStyle(stateBox).backgroundColor;
			checkbox.checked = true;
			checkbox.dispatchEvent(new Event('change', { bubbles: true }));
			void stateBox.offsetHeight;
			stateBox.style.transition = prevTrans;
			const childStateOK = checkedVar === '#eef2ff' && uncheckedVar === '#f8fafc' &&
				checkedBg === 'rgb(238, 242, 255)' && uncheckedBg === 'rgb(248, 250, 252)';

			// 4. single-line-overflow: overflow: hidden (not clip), white-space: nowrap, text-overflow: ellipsis, and truncated class / timeline active when overflowing
			const olStyle = getComputedStyle(oneline);
			const singleLineOK = olStyle.overflowX === 'hidden' &&
				olStyle.whiteSpace === 'nowrap' &&
				olStyle.textOverflow === 'ellipsis' &&
				oneline.scrollWidth > oneline.clientWidth &&
				oneline.classList.contains('truncated');

			let hasSupportsNotAccentRule = false;
			let hasSupportsNotHasActiveRule = false;
			let hasStyleTruncatedQuery = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('not (accent-color:') && txt.includes('rf-w86-brand-checkbox')) hasSupportsNotAccentRule = true;
						if (txt.includes('not selector(:has(*))') && txt.includes('.rf-w86-state-box.is-active')) hasSupportsNotHasActiveRule = true;
						if (txt.includes('@container style(--w86-truncated: 1)')) hasStyleTruncatedQuery = true;
					}
				} catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				modalContainOK,
				brandFormOK,
				childStateOK,
				singleLineOK,
				hasSupportsNotAccentRule,
				hasSupportsNotHasActiveRule,
				hasStyleTruncatedQuery,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"modalContainOK":true`,
			`"brandFormOK":true`,
			`"childStateOK":true`,
			`"singleLineOK":true`,
			`"hasSupportsNotAccentRule":true`,
			`"hasSupportsNotHasActiveRule":true`,
			`"hasStyleTruncatedQuery":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 86 modern-web-guidance check (%s): %s", secID, want, res)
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
		document.getElementById('login-email').value = 'wave86@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilpark-bpf-section")
	verifyWave86Section("galilpark-bpf-section", "BLOCK_GALILPARK_USERFAULTFD_ESCAPE", true)
	saveShot("after-wave86-servers-galilpark-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers galilpark")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gabowscaling-bit-section")
	verifyWave86Section("gabowscaling-bit-section", "BLOCK_GABOWSCALING_CHOKE_CUT", true)
	saveShot("after-wave86-networking-gabowscaling-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking gabowscaling")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("badkobehruns-minsquare-section")
	verifyWave86Section("badkobehruns-minsquare-section", "BLOCK_BADKOBEHRUNS_SQUARE_STORM", true)
	saveShot("after-wave86-observability-badkobehruns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability badkobehruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("sididtrans-horizon-section")
	verifyWave86Section("sididtrans-horizon-section", "BLOCK_SIDIDTRANS_CAP_BREACH", true)
	saveShot("after-wave86-billing-sididtrans-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing sididtrans")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilpark-bpf-section")
	verifyWave86Section("galilpark-bpf-section", "BLOCK_GALILPARK_USERFAULTFD_ESCAPE", false)
	saveShot("after-wave86-servers-galilpark-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers galilpark")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gabowscaling-bit-section")
	verifyWave86Section("gabowscaling-bit-section", "BLOCK_GABOWSCALING_CHOKE_CUT", false)
	saveShot("after-wave86-networking-gabowscaling-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking gabowscaling")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("badkobehruns-minsquare-section")
	verifyWave86Section("badkobehruns-minsquare-section", "BLOCK_BADKOBEHRUNS_SQUARE_STORM", false)
	saveShot("after-wave86-observability-badkobehruns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability badkobehruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("sididtrans-horizon-section")
	verifyWave86Section("sididtrans-horizon-section", "BLOCK_SIDIDTRANS_CAP_BREACH", false)
	saveShot("after-wave86-billing-sididtrans-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing sididtrans")
}
