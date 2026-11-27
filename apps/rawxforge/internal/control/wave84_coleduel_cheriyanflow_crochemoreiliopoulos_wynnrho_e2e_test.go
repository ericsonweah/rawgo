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

func TestWave84ColeDuelCheriyanFlowCrochemoreIliopoulosAndWynnRho560th(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave84@firstprinciplelab.test",
		"Wave 84 560th Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 84 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave84-host-560", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 84 560th Milestone", "ColeDuel (557th) + CheriyanFlow (558th) + CrochemoreIliopoulos (559th) + WynnRho (560th Milestone!)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave84-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 84 Prod", Kind: "production", Domain: "era560.wave84.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave84-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w84-cli")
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

	// 1. 557th Primitive CLI: Cole (1994) <=3N BM & <=2N Witness-Duel Scanner (/servers + HostAgent RPC)
	outCldClean := runCLI("coleduel-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-557th-coleduel-v88")
	if !strings.Contains(outCldClean, `"verdict": "PASS"`) || !strings.Contains(outCldClean, `"host_agent_verified": true`) || !strings.Contains(outCldClean, `"primitive_ordinal": 557`) || !strings.Contains(outCldClean, `"cole_three_n_bound_all_ok": true`) {
		t.Fatalf("unexpected coleduel-certify output: %s", outCldClean)
	}
	outCldWarn := runCLI("coleduel-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-557th-coleduel")
	if !strings.Contains(outCldWarn, `"WARN_COLEDUEL_IOURING_DRIFT"`) {
		t.Fatalf("unexpected coleduel-warn-drill output: %s", outCldWarn)
	}
	outCldBreach := runCLI("coleduel-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-557th-coleduel")
	if !strings.Contains(outCldBreach, `"BLOCK_COLEDUEL_CRED_ESCAPE"`) {
		t.Fatalf("unexpected coleduel-breach-drill output: %s", outCldBreach)
	}
	outCldList := runCLI("coleduel-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCldList, `"prod-557th-coleduel-v88"`) {
		t.Fatalf("unexpected coleduel-list output: %s", outCldList)
	}

	// 2. 558th Primitive CLI: Cheriyan-Maheshwari (1989) O(V^2*sqrt(E)) Highest-Label Flow (/networking + HostAgent RPC)
	outChfOpt := runCLI("cheriyanflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-558th-cheriyanflow-v88")
	if !strings.Contains(outChfOpt, `"verdict": "PASS"`) || !strings.Contains(outChfOpt, `"host_agent_verified": true`) || !strings.Contains(outChfOpt, `"primitive_ordinal": 558`) || !strings.Contains(outChfOpt, `"cheriyan_subcubic_bound_ok": true`) {
		t.Fatalf("unexpected cheriyanflow-certify output: %s", outChfOpt)
	}
	outChfWarn := runCLI("cheriyanflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-558th-cheriyanflow")
	if !strings.Contains(outChfWarn, `"WARN_CHERIYANFLOW_GAP_MARGIN"`) {
		t.Fatalf("unexpected cheriyanflow-margin-drill output: %s", outChfWarn)
	}
	outChfChoke := runCLI("cheriyanflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-558th-cheriyanflow")
	if !strings.Contains(outChfChoke, `"BLOCK_CHERIYANFLOW_CHOKE_CUT"`) {
		t.Fatalf("unexpected cheriyanflow-choke-drill output: %s", outChfChoke)
	}
	outChfList := runCLI("cheriyanflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outChfList, `"prod-558th-cheriyanflow-v88"`) {
		t.Fatalf("unexpected cheriyanflow-list output: %s", outChfList)
	}

	// 3. 559th Primitive CLI: Crochemore-Iliopoulos (2014) Lyndon Cubic-Runs (< N/2) (/observability)
	outCilClean := runCLI("crochemoreiliopoulos-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-559th-crochemoreiliopoulos-v88")
	if !strings.Contains(outCilClean, `"verdict": "PASS"`) || !strings.Contains(outCilClean, `"primitive_ordinal": 559`) || !strings.Contains(outCilClean, `"cubic_half_n_theorem_all_ok": true`) {
		t.Fatalf("unexpected crochemoreiliopoulos-scan output: %s", outCilClean)
	}
	outCilWarn := runCLI("crochemoreiliopoulos-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-559th-crochemoreiliopoulos")
	if !strings.Contains(outCilWarn, `"WARN_CROCHEMOREILIOPOULOS_CUBIC_DRIFT"`) {
		t.Fatalf("unexpected crochemoreiliopoulos-drift-drill output: %s", outCilWarn)
	}
	outCilStorm := runCLI("crochemoreiliopoulos-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-559th-crochemoreiliopoulos")
	if !strings.Contains(outCilStorm, `"BLOCK_CROCHEMOREILIOPOULOS_CUBIC_STORM"`) {
		t.Fatalf("unexpected crochemoreiliopoulos-storm-drill output: %s", outCilStorm)
	}
	outCilList := runCLI("crochemoreiliopoulos-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCilList, `"prod-559th-crochemoreiliopoulos-v88"`) {
		t.Fatalf("unexpected crochemoreiliopoulos-list output: %s", outCilList)
	}

	// 4. 560th MILESTONE Primitive CLI: Wynn (1956) Nonlinear Rational Rho-Algorithm (/billing)
	outWrhOpt := runCLI("wynnrho-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-560th-wynnrho-v88")
	if !strings.Contains(outWrhOpt, `"verdict": "PASS"`) || !strings.Contains(outWrhOpt, `"primitive_ordinal": 560`) || !strings.Contains(outWrhOpt, `"is_milestone_560": true`) || !strings.Contains(outWrhOpt, `"rho_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected wynnrho-solve output: %s", outWrhOpt)
	}
	outWrhWarn := runCLI("wynnrho-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-560th-wynnrho")
	if !strings.Contains(outWrhWarn, `"WARN_WYNNRHO_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected wynnrho-margin-drill output: %s", outWrhWarn)
	}
	outWrhOver := runCLI("wynnrho-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-560th-wynnrho")
	if !strings.Contains(outWrhOver, `"BLOCK_WYNNRHO_CAP_BREACH"`) {
		t.Fatalf("unexpected wynnrho-overcap-drill output: %s", outWrhOver)
	}
	outWrhList := runCLI("wynnrho-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outWrhList, `"prod-560th-wynnrho-v88"`) {
		t.Fatalf("unexpected wynnrho-list output: %s", outWrhList)
	}

	// Verify Schema v88 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave84#560thMilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v88-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave84#560thMilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableColeDuelProofs,
		domain.TableCheriyanFlowProofs,
		domain.TableCrochemoreIliopoulosScans,
		domain.TableWynnRhoPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave84-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/wynnrho-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"wynn_rho_milestone_560_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `contrast-color` + `overflow-clipping-control` +
	// `usage-aware-component-variations` + `accessible-generated-content`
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

	verifyWave84Section := func(secID, wantVerdict string, isMilestoneSection, isDesktop bool) {
		t.Helper()
		wantMilestoneStr := "false"
		if isMilestoneSection {
			wantMilestoneStr = "true"
		}
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const cards = [...sec.querySelectorAll('article.rf-w83-card')];
			const shadowFrame = sec.querySelector('.rf-w84-shadow-frame');
			const decoGlyph = sec.querySelector('.rf-w84-deco-glyph');
			const ribbon = sec.querySelector('.rf-w84-milestone-ribbon');
			const blockPill = sec.querySelector('.rf-w84-contrast-pill[data-w84-tone="block"]');
			const warnPill = sec.querySelector('.rf-w84-contrast-pill[data-w84-tone="warn"]');
			if (cards.length < 3 || !shadowFrame || !decoGlyph || !ribbon || !blockPill || !warnPill) {
				return JSON.stringify({ err: 'missing_w84_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1 &&
				[...cards[0].querySelectorAll('code')].every(c => c.getBoundingClientRect().right <= cardRect.right + 1);

			// Helper: sample any CSS color string (including color(xyz-d65 ...) or contrast-color(...)) to sRGB [r,g,b] via 1x1 canvas
			const toRGB = (cssColor) => {
				const cv = document.createElement('canvas');
				cv.width = 1; cv.height = 1;
				const cx = cv.getContext('2d');
				cx.fillStyle = cssColor;
				cx.fillRect(0, 0, 1, 1);
				return [...cx.getImageData(0, 0, 1, 1).data].slice(0, 3);
			};

			// 1. contrast-color: dark crimson block pill resolves to white text, bright amber warn pill resolves to black/near-black text!
			const blockFG = toRGB(getComputedStyle(blockPill).color);
			const warnFG = toRGB(getComputedStyle(warnPill).color);
			const contrastColorDynamicOK = blockFG[0] > 235 && blockFG[1] > 235 && blockFG[2] > 235 &&
				warnFG[0] < 35 && warnFG[1] < 45 && warnFG[2] < 60;

			// 2. overflow-clipping-control: non-scrolling .rf-w84-shadow-frame uses overflow: visible fallback or overflow: clip + 12px margin (never hidden)
			const sfCS = getComputedStyle(shadowFrame);
			const overflowClipControlOK = sfCS.overflowX === 'visible' || sfCS.overflowX === 'clip';

			// 3. usage-aware-component-variations: section sets --w84-surface WITHOUT container-type, and .rf-w84-milestone-ribbon adapts via @container style(--w84-surface: milestone)
			const secCS = getComputedStyle(sec);
			const ribbonCS = getComputedStyle(ribbon);
			const wantMilestone = `+wantMilestoneStr+`;
			const styleQueryOK = secCS.containerType === 'normal' &&
				(wantMilestone
					? (secCS.getPropertyValue('--w84-surface').trim() === 'milestone' && ribbonCS.display !== 'none' && ribbon.getBoundingClientRect().width > 40)
					: (secCS.getPropertyValue('--w84-surface').trim() === 'standard' && ribbonCS.display === 'none'));

			// 4. accessible-generated-content: ::before decorative glyph uses content "..." / "" with fallback
			const beforeContent = getComputedStyle(decoGlyph, '::before').content || '';
			const generatedContentOK = beforeContent !== 'none' && beforeContent !== '';

			let hasContrastColorSupports = false;
			let hasXYZFallbackRule = false;
			let hasOverflowClipMarginRule = false;
			let hasContainerStyleRule = false;
			let hasAltContentRule = false;
			for (const sheet of document.styleSheets) {
				try {
					for (const rule of sheet.cssRules) {
						const txt = rule.cssText || '';
						if (txt.includes('contrast-color(') && txt.includes('.rf-w84-contrast-pill')) hasContrastColorSupports = true;
						if (txt.includes('xyz-d65') && txt.includes('.rf-w84-contrast-pill')) hasXYZFallbackRule = true;
						if (txt.includes('overflow-clip-margin: 12px') && txt.includes('.rf-w84-shadow-frame')) hasOverflowClipMarginRule = true;
						if (txt.includes('style(--w84-surface: milestone)') && txt.includes('.rf-w84-milestone-ribbon')) hasContainerStyleRule = true;
						if (txt.includes('.rf-w84-deco-glyph::before') && txt.includes('/ ""')) hasAltContentRule = true;
					}
				} catch {}
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				contrastColorDynamicOK,
				overflowClipControlOK,
				styleQueryOK,
				generatedContentOK,
				hasContrastColorSupports,
				hasXYZFallbackRule,
				hasOverflowClipMarginRule,
				hasContainerStyleRule,
				hasAltContentRule,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"contrastColorDynamicOK":true`,
			`"overflowClipControlOK":true`,
			`"styleQueryOK":true`,
			`"generatedContentOK":true`,
			`"hasContrastColorSupports":true`,
			`"hasXYZFallbackRule":true`,
			`"hasOverflowClipMarginRule":true`,
			`"hasContainerStyleRule":true`,
			`"hasAltContentRule":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 84 modern-web-guidance check (%s): %s", secID, want, res)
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
		document.getElementById('login-email').value = 'wave84@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("coleduel-lsm-section")
	verifyWave84Section("coleduel-lsm-section", "BLOCK_COLEDUEL_CRED_ESCAPE", false, true)
	saveShot("after-wave84-servers-coleduel-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers coleduel")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cheriyanflow-hlpp-section")
	verifyWave84Section("cheriyanflow-hlpp-section", "BLOCK_CHERIYANFLOW_CHOKE_CUT", false, true)
	saveShot("after-wave84-networking-cheriyanflow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking cheriyanflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("crochemoreiliopoulos-cubic-section")
	verifyWave84Section("crochemoreiliopoulos-cubic-section", "BLOCK_CROCHEMOREILIOPOULOS_CUBIC_STORM", false, true)
	saveShot("after-wave84-observability-crochemoreiliopoulos-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability crochemoreiliopoulos")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wynnrho-milestone-section")
	verifyWave84Section("wynnrho-milestone-section", "BLOCK_WYNNRHO_CAP_BREACH", true, true)
	saveShot("after-wave84-billing-wynnrho-560th-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing wynnrho 560th")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("coleduel-lsm-section")
	verifyWave84Section("coleduel-lsm-section", "BLOCK_COLEDUEL_CRED_ESCAPE", false, false)
	saveShot("after-wave84-servers-coleduel-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers coleduel")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cheriyanflow-hlpp-section")
	verifyWave84Section("cheriyanflow-hlpp-section", "BLOCK_CHERIYANFLOW_CHOKE_CUT", false, false)
	saveShot("after-wave84-networking-cheriyanflow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking cheriyanflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("crochemoreiliopoulos-cubic-section")
	verifyWave84Section("crochemoreiliopoulos-cubic-section", "BLOCK_CROCHEMOREILIOPOULOS_CUBIC_STORM", false, false)
	saveShot("after-wave84-observability-crochemoreiliopoulos-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability crochemoreiliopoulos")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("wynnrho-milestone-section")
	verifyWave84Section("wynnrho-milestone-section", "BLOCK_WYNNRHO_CAP_BREACH", true, false)
	saveShot("after-wave84-billing-wynnrho-560th-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing wynnrho 560th")
}
