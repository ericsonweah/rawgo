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

func TestWave73FJSNagamochiIbarakiBoothAndThiele(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave73-516@firstprinciplelab.test",
		"Wave 73 516-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 73 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave73-host-516", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 73 516 Primitives", "FJS (513th) + Nagamochi-Ibaraki (514th) + Booth (515th) + Thiele (516th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave73-516-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 73 Prod", Kind: "production", Domain: "era516.wave73.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave73-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w73-cli")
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

	// 1. 513th Primitive CLI: Franek-Jennings-Smyth (2007) Hybrid Sunday+KMP (/servers + HostAgent RPC)
	outFjsClean := runCLI("fjs-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-513th-fjs-v77")
	if !strings.Contains(outFjsClean, `"CERTIFIED_FJS_HYBRID_CLEAN"`) || !strings.Contains(outFjsClean, `"host_agent_verified": true`) || !strings.Contains(outFjsClean, `"primitive_ordinal": 513`) || !strings.Contains(outFjsClean, `"sunday_delta_bounds_ok": true`) {
		t.Fatalf("unexpected fjs-certify output: %s", outFjsClean)
	}
	outFjsWarn := runCLI("fjs-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-513th-fjs")
	if !strings.Contains(outFjsWarn, `"WARN_FJS_DRIFT"`) {
		t.Fatalf("unexpected fjs-warn-drill output: %s", outFjsWarn)
	}
	outFjsBreach := runCLI("fjs-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-513th-fjs")
	if !strings.Contains(outFjsBreach, `"CRITICAL_FJS_BREACH"`) {
		t.Fatalf("unexpected fjs-breach-drill output: %s", outFjsBreach)
	}
	outFjsList := runCLI("fjs-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outFjsList, `"prod-513th-fjs-v77"`) {
		t.Fatalf("unexpected fjs-list output: %s", outFjsList)
	}

	// 2. 514th Primitive CLI: Nagamochi-Ibaraki (1992) MA Global Min-Cut (/networking + HostAgent RPC)
	outNiOpt := runCLI("nagamochiibaraki-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-514th-nagamochi-v77")
	if !strings.Contains(outNiOpt, `"CERTIFIED_NAGAMOCHIIBARAKI_GLOBAL_MINCUT"`) || !strings.Contains(outNiOpt, `"host_agent_verified": true`) || !strings.Contains(outNiOpt, `"primitive_ordinal": 514`) || !strings.Contains(outNiOpt, `"all_phases_ma_lemma_verified_ok": true`) {
		t.Fatalf("unexpected nagamochiibaraki-certify output: %s", outNiOpt)
	}
	outNiWarn := runCLI("nagamochiibaraki-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-514th-nagamochi")
	if !strings.Contains(outNiWarn, `"WARN_NAGAMOCHIIBARAKI_CUT_MARGIN"`) {
		t.Fatalf("unexpected nagamochiibaraki-margin-drill output: %s", outNiWarn)
	}
	outNiChoke := runCLI("nagamochiibaraki-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-514th-nagamochi")
	if !strings.Contains(outNiChoke, `"CRITICAL_NAGAMOCHIIBARAKI_PARTITION_RISK"`) {
		t.Fatalf("unexpected nagamochiibaraki-choke-drill output: %s", outNiChoke)
	}
	outNiList := runCLI("nagamochiibaraki-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outNiList, `"prod-514th-nagamochi-v77"`) {
		t.Fatalf("unexpected nagamochiibaraki-list output: %s", outNiList)
	}

	// 3. 515th Primitive CLI: Booth (1980) O(N) Circular Necklace Canonizer (/observability)
	outBthClean := runCLI("booth-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-515th-booth-v77")
	if !strings.Contains(outBthClean, `"CERTIFIED_BOOTH_CANONICAL_CLEAN"`) || !strings.Contains(outBthClean, `"primitive_ordinal": 515`) || !strings.Contains(outBthClean, `"necklace_invariance_proven_ok": true`) {
		t.Fatalf("unexpected booth-scan output: %s", outBthClean)
	}
	outBthWarn := runCLI("booth-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-515th-booth")
	if !strings.Contains(outBthWarn, `"WARN_BOOTH_CYCLIC_DRIFT"`) {
		t.Fatalf("unexpected booth-drift-drill output: %s", outBthWarn)
	}
	outBthStorm := runCLI("booth-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-515th-booth")
	if !strings.Contains(outBthStorm, `"CRITICAL_BOOTH_PHASE_STORM"`) {
		t.Fatalf("unexpected booth-storm-drill output: %s", outBthStorm)
	}
	outBthList := runCLI("booth-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBthList, `"prod-515th-booth-v77"`) {
		t.Fatalf("unexpected booth-list output: %s", outBthList)
	}

	// 4. 516th Primitive CLI: Thiele (1909) Continued-Fraction Rational Tariffs (/billing)
	outThlOpt := runCLI("thiele-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-516th-thiele-v77")
	if !strings.Contains(outThlOpt, `"CERTIFIED_THIELE_CONTFAC_OPTIMAL"`) || !strings.Contains(outThlOpt, `"primitive_ordinal": 516`) || !strings.Contains(outThlOpt, `"wallis_continuants_exact_ok": true`) || !strings.Contains(outThlOpt, `"denominator_pole_free_all_ok": true`) {
		t.Fatalf("unexpected thiele-solve output: %s", outThlOpt)
	}
	outThlWarn := runCLI("thiele-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-516th-thiele")
	if !strings.Contains(outThlWarn, `"WARN_THIELE_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected thiele-margin-drill output: %s", outThlWarn)
	}
	outThlOvercap := runCLI("thiele-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-516th-thiele")
	if !strings.Contains(outThlOvercap, `"CRITICAL_THIELE_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected thiele-overcap-drill output: %s", outThlOvercap)
	}
	outThlList := runCLI("thiele-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outThlList, `"prod-516th-thiele-v77"`) {
		t.Fatalf("unexpected thiele-list output: %s", outThlList)
	}

	// Verify Schema v77 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave73#516PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v77-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave73#516PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableFJSProofs,
		domain.TableNagamochiIbarakiProofs,
		domain.TableBoothScans,
		domain.TableThielePlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave73-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/thiele-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"certified_thiele_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `accordion` + `copy-button`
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

	verifyWave73Section := func(secID, wantVerdict string, interactiveDesktop bool) {
		t.Helper()
		baseCheck := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const acc = sec.querySelector('.rf-w73-accordion');
			const toggleBtn = acc ? acc.querySelector('[command="--toggle-all"]') : null;
			const detailsList = acc ? [...acc.querySelectorAll(':scope > details.rf-w73-details')] : [];
			const sum0 = detailsList[0] ? detailsList[0].querySelector('summary.rf-w73-summary') : null;
			const copyBtn = sec.querySelector('.rf-w73-copy-btn');
			const copyTip = copyBtn ? copyBtn.nextElementSibling : null;
			if (!acc || !toggleBtn || detailsList.length < 2 || !sum0 || !copyBtn || !copyTip) {
				return JSON.stringify({
					err: 'missing_w73_controls',
					hasAcc: Boolean(acc),
					hasToggle: Boolean(toggleBtn),
					detailsLen: detailsList.length,
					hasSum0: Boolean(sum0),
					hasCopyBtn: Boolean(copyBtn),
					hasCopyTip: Boolean(copyTip),
					tailHTML: sec.innerHTML.slice(-600),
				});
			}
			const sumStyle = getComputedStyle(sum0);
			const tipStyle = getComputedStyle(copyTip);
			const btnStyle = getComputedStyle(copyBtn);
			const hasHeadingInsideSummary = Boolean(acc.querySelector('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6'));
			const notLandmarkRegion = acc.tagName !== 'SECTION' && acc.getAttribute('role') !== 'region';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				accNamed: Boolean(acc.getAttribute('aria-label')),
				notLandmarkRegion,
				noHeadingInSummary: !hasHeadingInsideSummary,
				summaryListStyleNone: sumStyle.listStyleType === 'none',
				initialToggleFalse: toggleBtn.getAttribute('aria-expanded') === 'false',
				copyTypeButton: copyBtn.getAttribute('type') === 'button',
				copyMin24: parseFloat(btnStyle.minInlineSize) >= 24 && parseFloat(btnStyle.minBlockSize) >= 24,
				copyHasAriaLabel: Boolean(copyBtn.getAttribute('aria-label')),
				copyNotHiddenAttr: !copyBtn.hasAttribute('aria-hidden') && !copyBtn.hasAttribute('inert') && !copyBtn.hasAttribute('hidden'),
				tipOutsideAndRoleStatus: copyTip.getAttribute('role') === 'status' && !copyBtn.contains(copyTip),
				tipUsesOpacityNotDisplayNone: tipStyle.display !== 'none' && tipStyle.visibility !== 'hidden' && tipStyle.opacity === '0',
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"accNamed":true`,
			`"notLandmarkRegion":true`,
			`"noHeadingInSummary":true`,
			`"summaryListStyleNone":true`,
			`"initialToggleFalse":true`,
			`"copyTypeButton":true`,
			`"copyMin24":true`,
			`"copyHasAriaLabel":true`,
			`"copyNotHiddenAttr":true`,
			`"tipOutsideAndRoleStatus":true`,
			`"tipUsesOpacityNotDisplayNone":true`,
		} {
			if !strings.Contains(baseCheck, want) {
				t.Fatalf("section %s failed Wave 73 baseline check (%s): %s", secID, want, baseCheck)
			}
		}

		if interactiveDesktop {
			// 1) Mixed accordion state -> aria-expanded stays "false"; Expand all -> "true"; Collapse all -> "false"
			accRes := cdp.evalString(t, `(() => {
				const sec = document.getElementById('`+secID+`');
				const acc = sec.querySelector('.rf-w73-accordion');
				const btn = acc.querySelector('[command="--toggle-all"]');
				const items = [...acc.querySelectorAll(':scope > details')];
				items[0].querySelector('summary').click();
				const mixedExpanded = btn.getAttribute('aria-expanded');
				btn.click();
				const allOpen = items.every((d) => d.open) && btn.getAttribute('aria-expanded') === 'true';
				btn.click();
				const allClosed = items.every((d) => !d.open) && btn.getAttribute('aria-expanded') === 'false';
				// Leave item 0 open for crisp visual inspection in screenshot
				items[0].querySelector('summary').click();
				return JSON.stringify({ mixedExpanded, allOpen, allClosed });
			})()`)
			for _, want := range []string{`"mixedExpanded":"false"`, `"allOpen":true`, `"allClosed":true`} {
				if !strings.Contains(accRes, want) {
					t.Fatalf("section %s failed accordion Expand/Collapse All state machine (%s): %s", secID, want, accRes)
				}
			}

			// 2) Copy button: two consecutive clicks -> never disabled, VoiceOver \u00A0 deduplication on repeat!
			cdp.evalString(t, `(() => { document.querySelector('#`+secID+` .rf-w73-copy-btn').click(); return ''; })()`)
			time.Sleep(80 * time.Millisecond)
			copy1 := cdp.evalString(t, `(() => {
				const btn = document.querySelector('#`+secID+` .rf-w73-copy-btn');
				const tip = btn.nextElementSibling;
				return JSON.stringify({
					notDisabled: !btn.disabled,
					hasFeedbackAttr: btn.hasAttribute('data-copied') || btn.hasAttribute('data-failed'),
					msg1: tip.textContent,
				});
			})()`)
			cdp.evalString(t, `(() => { document.querySelector('#`+secID+` .rf-w73-copy-btn').click(); return ''; })()`)
			time.Sleep(80 * time.Millisecond)
			copy2 := cdp.evalString(t, `(() => {
				const btn = document.querySelector('#`+secID+` .rf-w73-copy-btn');
				const tip = btn.nextElementSibling;
				const m2 = tip.textContent;
				// Clear transient tooltip before screenshot capture
				btn.removeAttribute('data-copied');
				btn.removeAttribute('data-failed');
				tip.textContent = '';
				return JSON.stringify({ msg2: m2 });
			})()`)
			if !strings.Contains(copy1, `"notDisabled":true`) || !strings.Contains(copy1, `"hasFeedbackAttr":true`) {
				t.Fatalf("section %s copy-button click 1 failed: %s", secID, copy1)
			}
			if copy1 == copy2 || (!strings.Contains(copy2, `\u00a0`) && !strings.Contains(copy2, "\u00a0")) {
				t.Fatalf("section %s expected VoiceOver no-break-space dedupe on repeat copy: c1=%s c2=%s", secID, copy1, copy2)
			}
			scrollSection(secID)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave73-516@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("fjs-hybrid-section")
	verifyWave73Section("fjs-hybrid-section", "CRITICAL_FJS_BREACH", true)
	saveShot("after-wave73-servers-fjs-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers fjs")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("nagamochi-mincut-section")
	verifyWave73Section("nagamochi-mincut-section", "CRITICAL_NAGAMOCHIIBARAKI_PARTITION_RISK", true)
	saveShot("after-wave73-networking-nagamochi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking nagamochi")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("booth-necklace-section")
	verifyWave73Section("booth-necklace-section", "CRITICAL_BOOTH_PHASE_STORM", true)
	saveShot("after-wave73-observability-booth-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability booth")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("thiele-contfac-section")
	verifyWave73Section("thiele-contfac-section", "CRITICAL_THIELE_BUDGET_EXCEEDED", true)
	saveShot("after-wave73-billing-thiele-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing thiele")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("fjs-hybrid-section")
	verifyWave73Section("fjs-hybrid-section", "WARN_FJS_DRIFT", false)
	saveShot("after-wave73-servers-fjs-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers fjs")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("nagamochi-mincut-section")
	verifyWave73Section("nagamochi-mincut-section", "WARN_NAGAMOCHIIBARAKI_CUT_MARGIN", false)
	saveShot("after-wave73-networking-nagamochi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking nagamochi")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("booth-necklace-section")
	verifyWave73Section("booth-necklace-section", "WARN_BOOTH_CYCLIC_DRIFT", false)
	saveShot("after-wave73-observability-booth-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability booth")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("thiele-contfac-section")
	verifyWave73Section("thiele-contfac-section", "WARN_THIELE_BUDGET_MARGIN", false)
	saveShot("after-wave73-billing-thiele-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing thiele")
}
