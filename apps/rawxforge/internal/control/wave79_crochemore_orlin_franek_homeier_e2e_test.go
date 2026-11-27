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

func TestWave79CrochemoreRipostaOrlinMaxFlowFranekSmythAndHomeier540th(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave79-540@firstprinciplelab.test",
		"Wave 79 540th-Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 79 540th Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave79-host-540", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 79 540th Milestone", "CrochemoreRiposta (537th) + OrlinMaxFlow (538th) + FranekSmyth (539th) + Homeier (540th!)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave79-540-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 79 Prod", Kind: "production", Domain: "era540.wave79.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave79-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w79-cli")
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

	// 1. 537th Primitive CLI: Crochemore-Riposta / Apostolico-Crochemore (/servers + HostAgent RPC)
	outCrpClean := runCLI("crochemoreriposta-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-537th-crochemore-v83")
	if !strings.Contains(outCrpClean, `"verdict": "PASS"`) || !strings.Contains(outCrpClean, `"host_agent_verified": true`) || !strings.Contains(outCrpClean, `"primitive_ordinal": 537`) || !strings.Contains(outCrpClean, `"three_halves_bound_proven_ok": true`) {
		t.Fatalf("unexpected crochemoreriposta-certify output: %s", outCrpClean)
	}
	outCrpWarn := runCLI("crochemoreriposta-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-537th-crochemore")
	if !strings.Contains(outCrpWarn, `"WARN_CROCHEMORERIPOSTA_CAP_DRIFT"`) {
		t.Fatalf("unexpected crochemoreriposta-warn-drill output: %s", outCrpWarn)
	}
	outCrpBreach := runCLI("crochemoreriposta-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-537th-crochemore")
	if !strings.Contains(outCrpBreach, `"BLOCK_CROCHEMORERIPOSTA_UNSIGNED_KO"`) {
		t.Fatalf("unexpected crochemoreriposta-breach-drill output: %s", outCrpBreach)
	}
	outCrpList := runCLI("crochemoreriposta-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCrpList, `"prod-537th-crochemore-v83"`) {
		t.Fatalf("unexpected crochemoreriposta-list output: %s", outCrpList)
	}

	// 2. 538th Primitive CLI: Orlin (STOC 2013) Compact-Network Max-Flow/Min-Cut (/networking + HostAgent RPC)
	outOrlOpt := runCLI("orlinmaxflow-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-538th-orlin-v83")
	if !strings.Contains(outOrlOpt, `"verdict": "PASS"`) || !strings.Contains(outOrlOpt, `"host_agent_verified": true`) || !strings.Contains(outOrlOpt, `"primitive_ordinal": 538`) || !strings.Contains(outOrlOpt, `"edmonds_karp_exact_match_ok": true`) {
		t.Fatalf("unexpected orlinmaxflow-certify output: %s", outOrlOpt)
	}
	outOrlWarn := runCLI("orlinmaxflow-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-538th-orlin")
	if !strings.Contains(outOrlWarn, `"WARN_ORLINMAXFLOW_FABRIC_MARGIN"`) {
		t.Fatalf("unexpected orlinmaxflow-margin-drill output: %s", outOrlWarn)
	}
	outOrlChoke := runCLI("orlinmaxflow-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-538th-orlin")
	if !strings.Contains(outOrlChoke, `"BLOCK_ORLINMAXFLOW_FABRIC_CHOKE"`) {
		t.Fatalf("unexpected orlinmaxflow-choke-drill output: %s", outOrlChoke)
	}
	outOrlList := runCLI("orlinmaxflow-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outOrlList, `"prod-538th-orlin-v83"`) {
		t.Fatalf("unexpected orlinmaxflow-list output: %s", outOrlList)
	}

	// 3. 539th Primitive CLI: Franek-Smyth Cubic Runs & Fraenkel-Simpson Squares (/observability)
	outFsmClean := runCLI("franeksmyth-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-539th-franeksmyth-v83")
	if !strings.Contains(outFsmClean, `"verdict": "PASS"`) || !strings.Contains(outFsmClean, `"primitive_ordinal": 539`) || !strings.Contains(outFsmClean, `"fraenkel_simpson_theorem_ok": true`) {
		t.Fatalf("unexpected franeksmyth-scan output: %s", outFsmClean)
	}
	outFsmWarn := runCLI("franeksmyth-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-539th-franeksmyth")
	if !strings.Contains(outFsmWarn, `"WARN_FRANEKSMYTH_CUBIC_ECHO"`) {
		t.Fatalf("unexpected franeksmyth-drift-drill output: %s", outFsmWarn)
	}
	outFsmStorm := runCLI("franeksmyth-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-539th-franeksmyth")
	if !strings.Contains(outFsmStorm, `"BLOCK_FRANEKSMYTH_CUBIC_STORM"`) {
		t.Fatalf("unexpected franeksmyth-storm-drill output: %s", outFsmStorm)
	}
	outFsmList := runCLI("franeksmyth-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outFsmList, `"prod-539th-franeksmyth-v83"`) {
		t.Fatalf("unexpected franeksmyth-list output: %s", outFsmList)
	}

	// 4. 540th Milestone Primitive CLI: Homeier (2000) Iterative J-Transformation (/billing)
	outHmrOpt := runCLI("homeier-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-540th-homeier-v83")
	if !strings.Contains(outHmrOpt, `"verdict": "PASS"`) || !strings.Contains(outHmrOpt, `"primitive_ordinal": 540`) || !strings.Contains(outHmrOpt, `"homeier_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected homeier-solve output: %s", outHmrOpt)
	}
	outHmrWarn := runCLI("homeier-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-540th-homeier")
	if !strings.Contains(outHmrWarn, `"WARN_HOMEIER_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected homeier-margin-drill output: %s", outHmrWarn)
	}
	outHmrOver := runCLI("homeier-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-540th-homeier")
	if !strings.Contains(outHmrOver, `"BLOCK_HOMEIER_CAP_BREACH"`) {
		t.Fatalf("unexpected homeier-overcap-drill output: %s", outHmrOver)
	}
	outHmrList := runCLI("homeier-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outHmrList, `"prod-540th-homeier-v83"`) {
		t.Fatalf("unexpected homeier-list output: %s", outHmrList)
	}

	// Verify Schema v83 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave79#540MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v83-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave79#540MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCrochemoreRipostaProofs,
		domain.TableOrlinMaxFlowProofs,
		domain.TableFranekSmythScans,
		domain.TableHomeierPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave79-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/homeier-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"homeier_j_horizon_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `design-token-reactivity` + `overflow-clipping-control` +
	// `accessible-generated-content` + `reduce-style-repetition`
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

	verifyWave79Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const deck = sec.querySelector('.rf-w79-deck[id]');
			const cards = [...sec.querySelectorAll('article.rf-w79-card')];
			const densityBtn = sec.querySelector('button.rf-w79-density-btn[data-w79-target]');
			const marker = sec.querySelector('.rf-w79-marker');

			if (!deck || cards.length < 3 || !densityBtn || !marker) {
				return JSON.stringify({ err: 'missing_w79_nodes', cards: cards.length });
			}

			const c0 = cards[0];
			const noCardInternalClip = c0.getBoundingClientRect().right <= sec.getBoundingClientRect().right + 1;
			const deckNoContainerType = getComputedStyle(deck).containerType === 'normal';
			const styleProbeOK = getComputedStyle(document.body).getPropertyValue('--w79-style-queries-supported').trim() === 'yes';

			// Verify design-token-reactivity: toggling --w79-density / data-density shrinks padding
			const spaciousPadTop = parseFloat(getComputedStyle(c0).paddingTop);
			densityBtn.click();
			const compactPadTop = parseFloat(getComputedStyle(c0).paddingTop);
			const densityShrankOK = compactPadTop < spaciousPadTop && densityBtn.getAttribute('aria-pressed') === 'true';
			densityBtn.click();
			const restoredSpaciousOK = parseFloat(getComputedStyle(c0).paddingTop) === spaciousPadTop && densityBtn.getAttribute('aria-pressed') === 'false';

			// Verify reduce-style-repetition (@function --w79-card-tint resolved to linear-gradient in Chrome, or static fallback)
			const bgImg = getComputedStyle(c0).backgroundImage || '';
			const bgColor = getComputedStyle(c0).backgroundColor || '';
			const surfaceStyledOK = bgImg.includes('linear-gradient') || bgColor !== 'rgba(0, 0, 0, 0)';

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				deckNoContainerType,
				styleProbeOK,
				densityShrankOK,
				restoredSpaciousOK,
				surfaceStyledOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"deckNoContainerType":true`,
			`"styleProbeOK":true`,
			`"densityShrankOK":true`,
			`"restoredSpaciousOK":true`,
			`"surfaceStyledOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 79 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const deckEl = document.querySelector('#`+secID+` .rf-w79-deck');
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
		document.getElementById('login-email').value = 'wave79-540@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoreriposta-lsm-section")
	verifyWave79Section("crochemoreriposta-lsm-section", "BLOCK_CROCHEMORERIPOSTA_UNSIGNED_KO", true)
	saveShot("after-wave79-servers-crochemoreriposta-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers crochemoreriposta")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinmaxflow-compact-section")
	verifyWave79Section("orlinmaxflow-compact-section", "BLOCK_ORLINMAXFLOW_FABRIC_CHOKE", true)
	saveShot("after-wave79-networking-orlinmaxflow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking orlinmaxflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("franeksmyth-cubic-section")
	verifyWave79Section("franeksmyth-cubic-section", "BLOCK_FRANEKSMYTH_CUBIC_STORM", true)
	saveShot("after-wave79-observability-franeksmyth-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability franeksmyth")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("homeier-milestone540-section")
	verifyWave79Section("homeier-milestone540-section", "BLOCK_HOMEIER_CAP_BREACH", true)
	saveShot("after-wave79-billing-homeier-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing homeier")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoreriposta-lsm-section")
	verifyWave79Section("crochemoreriposta-lsm-section", "WARN_CROCHEMORERIPOSTA_CAP_DRIFT", false)
	saveShot("after-wave79-servers-crochemoreriposta-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers crochemoreriposta")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("orlinmaxflow-compact-section")
	verifyWave79Section("orlinmaxflow-compact-section", "WARN_ORLINMAXFLOW_FABRIC_MARGIN", false)
	saveShot("after-wave79-networking-orlinmaxflow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking orlinmaxflow")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("franeksmyth-cubic-section")
	verifyWave79Section("franeksmyth-cubic-section", "WARN_FRANEKSMYTH_CUBIC_ECHO", false)
	saveShot("after-wave79-observability-franeksmyth-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability franeksmyth")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("homeier-milestone540-section")
	verifyWave79Section("homeier-milestone540-section", "WARN_HOMEIER_BUDGET_MARGIN", false)
	saveShot("after-wave79-billing-homeier-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing homeier")
}
