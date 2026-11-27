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

func TestWave72ZhuTakaokaGoldbergTarjanBannaiAndAAA(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave72-512@firstprinciplelab.test",
		"Wave 72 512-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 72 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave72-host-512", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 72 512 Primitives", "Zhu-Takaoka (509th) + Goldberg-Tarjan (510th) + Bannai (511th) + AAA (512th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave72-512-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 72 Prod", Kind: "production", Domain: "era512.wave72.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave72-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w72-cli")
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

	// 1. 509th Primitive CLI: Zhu-Takaoka (1987) 2-Byte Boyer-Moore (/servers + HostAgent RPC)
	outZtClean := runCLI("zhutakaoka-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-509th-zhutakaoka-v76")
	if !strings.Contains(outZtClean, `"CERTIFIED_ZHUTAKAOKA_2BYTEBM_CLEAN"`) || !strings.Contains(outZtClean, `"host_agent_verified": true`) || !strings.Contains(outZtClean, `"primitive_ordinal": 509`) || !strings.Contains(outZtClean, `"two_byte_bc_bounds_sound_ok": true`) {
		t.Fatalf("unexpected zhutakaoka-certify output: %s", outZtClean)
	}
	outZtWarn := runCLI("zhutakaoka-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-509th-zhutakaoka")
	if !strings.Contains(outZtWarn, `"WARN_ZHUTAKAOKA_DRIFT"`) {
		t.Fatalf("unexpected zhutakaoka-warn-drill output: %s", outZtWarn)
	}
	outZtBreach := runCLI("zhutakaoka-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-509th-zhutakaoka")
	if !strings.Contains(outZtBreach, `"CRITICAL_ZHUTAKAOKA_BREACH"`) {
		t.Fatalf("unexpected zhutakaoka-breach-drill output: %s", outZtBreach)
	}
	outZtList := runCLI("zhutakaoka-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outZtList, `"prod-509th-zhutakaoka-v76"`) {
		t.Fatalf("unexpected zhutakaoka-list output: %s", outZtList)
	}

	// 2. 510th Primitive CLI: Goldberg-Tarjan (1988) HLPP Max-Flow (/networking + HostAgent RPC)
	outGtOpt := runCLI("goldbergtarjan-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-510th-goldbergtarjan-v76")
	if !strings.Contains(outGtOpt, `"CERTIFIED_GOLDBERGTARJAN_HLPP_MAXFLOW"`) || !strings.Contains(outGtOpt, `"host_agent_verified": true`) || !strings.Contains(outGtOpt, `"primitive_ordinal": 510`) || !strings.Contains(outGtOpt, `"max_flow_min_cut_strong_duality_ok": true`) {
		t.Fatalf("unexpected goldbergtarjan-certify output: %s", outGtOpt)
	}
	outGtWarn := runCLI("goldbergtarjan-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-510th-goldbergtarjan")
	if !strings.Contains(outGtWarn, `"WARN_GOLDBERGTARJAN_FLOW_MARGIN"`) {
		t.Fatalf("unexpected goldbergtarjan-margin-drill output: %s", outGtWarn)
	}
	outGtChoke := runCLI("goldbergtarjan-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-510th-goldbergtarjan")
	if !strings.Contains(outGtChoke, `"CRITICAL_GOLDBERGTARJAN_CUT_CHOKE"`) {
		t.Fatalf("unexpected goldbergtarjan-choke-drill output: %s", outGtChoke)
	}
	outGtList := runCLI("goldbergtarjan-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGtList, `"prod-510th-goldbergtarjan-v76"`) {
		t.Fatalf("unexpected goldbergtarjan-list output: %s", outGtList)
	}

	// 3. 511th Primitive CLI: Bannai et al. (2017) Lyndon-Runs Theorem (/observability)
	outBnClean := runCLI("bannai-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-511th-bannai-v76")
	if !strings.Contains(outBnClean, `"CERTIFIED_BANNAI_LYNDON_RUNS_CLEAN"`) || !strings.Contains(outBnClean, `"primitive_ordinal": 511`) || !strings.Contains(outBnClean, `"complementary_unit_lyndon_ok": true`) || !strings.Contains(outBnClean, `"bannai_rho_strict_less_n_ok": true`) {
		t.Fatalf("unexpected bannai-scan output: %s", outBnClean)
	}
	outBnWarn := runCLI("bannai-burst-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-511th-bannai")
	if !strings.Contains(outBnWarn, `"WARN_BANNAI_LYNDON_BURST"`) {
		t.Fatalf("unexpected bannai-burst-drill output: %s", outBnWarn)
	}
	outBnStorm := runCLI("bannai-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-511th-bannai")
	if !strings.Contains(outBnStorm, `"CRITICAL_BANNAI_LYNDON_STORM"`) {
		t.Fatalf("unexpected bannai-storm-drill output: %s", outBnStorm)
	}
	outBnList := runCLI("bannai-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBnList, `"prod-511th-bannai-v76"`) {
		t.Fatalf("unexpected bannai-list output: %s", outBnList)
	}

	// 4. 512th Primitive CLI: AAA (2018) Greedy Loewner-SVD Rational Tariffs (/billing)
	outAaaOpt := runCLI("aaa-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-512th-aaa-v76")
	if !strings.Contains(outAaaOpt, `"CERTIFIED_AAA_LOEWNERSVD_OPTIMAL"`) || !strings.Contains(outAaaOpt, `"primitive_ordinal": 512`) || !strings.Contains(outAaaOpt, `"loewner_svd_unit_weights_ok": true`) || !strings.Contains(outAaaOpt, `"support_interpolation_exact_ok": true`) {
		t.Fatalf("unexpected aaa-solve output: %s", outAaaOpt)
	}
	outAaaWarn := runCLI("aaa-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-512th-aaa")
	if !strings.Contains(outAaaWarn, `"WARN_AAA_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected aaa-margin-drill output: %s", outAaaWarn)
	}
	outAaaOvercap := runCLI("aaa-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-512th-aaa")
	if !strings.Contains(outAaaOvercap, `"CRITICAL_AAA_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected aaa-overcap-drill output: %s", outAaaOvercap)
	}
	outAaaList := runCLI("aaa-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outAaaList, `"prod-512th-aaa-v76"`) {
		t.Fatalf("unexpected aaa-list output: %s", outAaaList)
	}

	// Verify Schema v76 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave72#512PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v76-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave72#512PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableZhuTakaokaProofs,
		domain.TableGoldbergTarjanProofs,
		domain.TableBannaiScans,
		domain.TableAAAPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave72-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/aaa-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"certified_aaa_rational_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// Verify source stylesheet uses a separate `transition-behavior: allow-discrete;` declaration
	rawForgeCSS, err := os.ReadFile(filepath.Join(svc.AppRoot, "web", "forge", "forge.css"))
	if err != nil || !strings.Contains(string(rawForgeCSS), "transition-behavior: allow-discrete;") {
		t.Fatalf("expected separate transition-behavior: allow-discrete; declaration in forge.css, err=%v", err)
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `animated-select-picker`, `validate-input-after-interaction`,
	// and `accessible-error-announcement`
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

	verifyWave72Section := func(secID, wantVerdict string, expectDesktopBaseSelect bool) {
		t.Helper()
		baseCheck := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const sel = sec.querySelector('select.rf-w72-select');
			const inp = sec.querySelector('input.rf-w72-input');
			const hint = sec.querySelector('.rf-w72-hint');
			const errEl = sec.querySelector('.rf-w72-error-msg');
			if (!sel || !inp || !hint || !errEl) return JSON.stringify({ err: 'missing_controls' });
			const rootStyle = getComputedStyle(document.documentElement);
			const selStyle = getComputedStyle(sel);
			const errStyle = getComputedStyle(errEl);
			const hintRect = hint.getBoundingClientRect();
			const inpRect = inp.getBoundingClientRect();
			const errId = inp.dataset.error || '';
			const initDesc = (inp.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
			const announcers = document.querySelectorAll('#rf-w72-error-announcer[aria-live="polite"]');

			// Verify stylesheet rules for ::picker(select) allow-discrete & no overflow:hidden
			let hasAllowDiscrete = false;
			let pickerHasOverflowHidden = false;
			let hasStartingStyle = false;
			const walkRules = (rules) => {
				for (const r of rules || []) {
					const txt = String(r.cssText || '');
					if (txt.includes('::picker(select)') && txt.includes('rf-w72-select')) {
						if ((r.style && String(r.style.transitionBehavior || '').includes('allow-discrete')) || txt.includes('allow-discrete')) hasAllowDiscrete = true;
						if (/overflow\s*:\s*hidden/i.test(txt)) pickerHasOverflowHidden = true;
					}
					if (txt.includes('@starting-style') && txt.includes('rf-w72-select')) {
						hasStartingStyle = true;
					}
					if (r.cssRules) walkRules(r.cssRules);
				}
			};
			for (const ss of document.styleSheets) {
				try { walkRules(ss.cssRules); } catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				interpolateSizeOK: rootStyle.interpolateSize === 'allow-keywords',
				appearance: selStyle.appearance,
				hasAllowDiscrete,
				pickerNoOverflowHidden: !pickerHasOverflowHidden,
				hasStartingStyle,
				hintAboveInput: hintRect.bottom <= inpRect.top + 4,
				initialAriaInvalidFalse: inp.getAttribute('aria-invalid') === 'false',
				initialDescHasHintOnly: initDesc.includes(hint.id) && !initDesc.includes(errId),
				initialErrHidden: errStyle.display === 'none',
				errNotLiveRegion: !errEl.hasAttribute('aria-live'),
				singlePoliteAnnouncer: announcers.length === 1,
				origVal: inp.value,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"interpolateSizeOK":true`,
			`"hasAllowDiscrete":true`,
			`"pickerNoOverflowHidden":true`,
			`"hasStartingStyle":true`,
			`"hintAboveInput":true`,
			`"initialAriaInvalidFalse":true`,
			`"initialDescHasHintOnly":true`,
			`"initialErrHidden":true`,
			`"errNotLiveRegion":true`,
			`"singlePoliteAnnouncer":true`,
		} {
			if !strings.Contains(baseCheck, want) {
				t.Fatalf("section %s failed Wave 72 baseline check (%s): %s", secID, want, baseCheck)
			}
		}

		if expectDesktopBaseSelect {
			if !strings.Contains(baseCheck, `"appearance":"base-select"`) {
				t.Fatalf("expected desktop fine-pointer appearance:base-select on %s, got %s", secID, baseCheck)
			}

			// Exercise genuine user interaction -> :user-invalid -> aria-invalid="true" + dynamic aria-describedby + polite live announcement -> valid recovery!
			origVal := cdp.evalString(t, `(() => {
				const inp = document.querySelector('#`+secID+` input.rf-w72-input');
				const v = inp.value;
				inp.focus();
				inp.setSelectionRange(0, v.length);
				return v;
			})()`)
			cdp.call(t, "Input.insertText", map[string]any{"text": "!"})
			cdp.evalString(t, `(() => {
				const inp = document.querySelector('#`+secID+` input.rf-w72-input');
				inp.blur();
				return '';
			})()`)
			time.Sleep(580 * time.Millisecond)

			invalidState := cdp.evalString(t, `(() => {
				const sec = document.getElementById('`+secID+`');
				const inp = sec.querySelector('input.rf-w72-input');
				const errEl = sec.querySelector('.rf-w72-error-msg');
				const announcer = document.getElementById('rf-w72-error-announcer');
				const desc = (inp.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
				return JSON.stringify({
					matchesUserInvalid: inp.matches(':user-invalid'),
					ariaInvalidTrue: inp.getAttribute('aria-invalid') === 'true',
					descLinksError: desc.includes(inp.dataset.error),
					errVisible: getComputedStyle(errEl).display === 'block',
					announcedText: announcer ? announcer.textContent : '',
				});
			})()`)
			for _, want := range []string{
				`"matchesUserInvalid":true`,
				`"ariaInvalidTrue":true`,
				`"descLinksError":true`,
				`"errVisible":true`,
				`Error: Enter 3 to 64 letters`,
			} {
				if !strings.Contains(invalidState, want) {
					t.Fatalf("section %s failed post-interaction :user-invalid / live announcement check (%s): %s", secID, want, invalidState)
				}
			}

			// Recover to valid value before screenshot capture
			cdp.evalString(t, `(() => {
				const inp = document.querySelector('#`+secID+` input.rf-w72-input');
				inp.focus();
				inp.setSelectionRange(0, inp.value.length);
				return '';
			})()`)
			cdp.call(t, "Input.insertText", map[string]any{"text": origVal})
			cdp.evalString(t, `(() => {
				const inp = document.querySelector('#`+secID+` input.rf-w72-input');
				inp.blur();
				return '';
			})()`)
			recoveredState := cdp.evalString(t, `(() => {
				const sec = document.getElementById('`+secID+`');
				const inp = sec.querySelector('input.rf-w72-input');
				const errEl = sec.querySelector('.rf-w72-error-msg');
				const announcer = document.getElementById('rf-w72-error-announcer');
				const desc = (inp.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
				return JSON.stringify({
					ariaInvalidFalse: inp.getAttribute('aria-invalid') === 'false',
					descUnlinkedError: !desc.includes(inp.dataset.error),
					errHiddenAgain: getComputedStyle(errEl).display === 'none',
					announcerCleared: (announcer ? announcer.textContent : '') === '',
				});
			})()`)
			for _, want := range []string{
				`"ariaInvalidFalse":true`,
				`"descUnlinkedError":true`,
				`"errHiddenAgain":true`,
				`"announcerCleared":true`,
			} {
				if !strings.Contains(recoveredState, want) {
					t.Fatalf("section %s failed valid recovery check (%s): %s", secID, want, recoveredState)
				}
			}
		} else {
			if strings.Contains(baseCheck, `"appearance":"base-select"`) {
				t.Fatalf("expected mobile coarse-pointer to preserve native OS picker (not base-select) on %s, got %s", secID, baseCheck)
			}
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave72-512@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("zhutakaoka-2bytebm-section")
	verifyWave72Section("zhutakaoka-2bytebm-section", "CRITICAL_ZHUTAKAOKA_BREACH", true)
	saveShot("after-wave72-servers-zhutakaoka-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers zhutakaoka")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergtarjan-hlpp-section")
	verifyWave72Section("goldbergtarjan-hlpp-section", "CRITICAL_GOLDBERGTARJAN_CUT_CHOKE", true)
	saveShot("after-wave72-networking-goldbergtarjan-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking goldbergtarjan")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannai-lyndon-section")
	verifyWave72Section("bannai-lyndon-section", "CRITICAL_BANNAI_LYNDON_STORM", true)
	saveShot("after-wave72-observability-bannai-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability bannai")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("aaa-loewnersvd-section")
	verifyWave72Section("aaa-loewnersvd-section", "CRITICAL_AAA_BUDGET_EXCEEDED", true)
	saveShot("after-wave72-billing-aaa-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing aaa")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("zhutakaoka-2bytebm-section")
	verifyWave72Section("zhutakaoka-2bytebm-section", "WARN_ZHUTAKAOKA_DRIFT", false)
	saveShot("after-wave72-servers-zhutakaoka-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers zhutakaoka")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergtarjan-hlpp-section")
	verifyWave72Section("goldbergtarjan-hlpp-section", "WARN_GOLDBERGTARJAN_FLOW_MARGIN", false)
	saveShot("after-wave72-networking-goldbergtarjan-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking goldbergtarjan")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bannai-lyndon-section")
	verifyWave72Section("bannai-lyndon-section", "WARN_BANNAI_LYNDON_BURST", false)
	saveShot("after-wave72-observability-bannai-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability bannai")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("aaa-loewnersvd-section")
	verifyWave72Section("aaa-loewnersvd-section", "WARN_AAA_BUDGET_MARGIN", false)
	saveShot("after-wave72-billing-aaa-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing aaa")
}
