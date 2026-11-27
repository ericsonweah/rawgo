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

func TestWave80TwoAlphabetKingRaoDeolindaLyndonAndSidiW(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave80@firstprinciplelab.test",
		"Wave 80 Systems Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 80 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave80-host-544", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 80 Horizons", "TwoAlphabet (541st) + KingRao (542nd) + DeolindaLyndon (543rd) + SidiW (544th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave80-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 80 Prod", Kind: "production", Domain: "era544.wave80.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave80-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w80-cli")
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

	// 1. 541st Primitive CLI: Two-Alphabet Ordered-Alphabet O(1)-Space Matcher (/servers + HostAgent RPC)
	outTwaClean := runCLI("twoalphabet-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-541st-twoalphabet-v84")
	if !strings.Contains(outTwaClean, `"verdict": "PASS"`) || !strings.Contains(outTwaClean, `"host_agent_verified": true`) || !strings.Contains(outTwaClean, `"primitive_ordinal": 541`) || !strings.Contains(outTwaClean, `"linear_two_n_bound_proven_ok": true`) {
		t.Fatalf("unexpected twoalphabet-certify output: %s", outTwaClean)
	}
	outTwaWarn := runCLI("twoalphabet-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-541st-twoalphabet")
	if !strings.Contains(outTwaWarn, `"WARN_TWOALPHABET_PTRACE_DRIFT"`) {
		t.Fatalf("unexpected twoalphabet-warn-drill output: %s", outTwaWarn)
	}
	outTwaBreach := runCLI("twoalphabet-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-541st-twoalphabet")
	if !strings.Contains(outTwaBreach, `"BLOCK_TWOALPHABET_BPF_ESCAPE"`) {
		t.Fatalf("unexpected twoalphabet-breach-drill output: %s", outTwaBreach)
	}
	outTwaList := runCLI("twoalphabet-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outTwaList, `"prod-541st-twoalphabet-v84"`) {
		t.Fatalf("unexpected twoalphabet-list output: %s", outTwaList)
	}

	// 2. 542nd Primitive CLI: King-Rao-Tarjan Designated-Edge Max-Flow/Min-Cut (/networking + HostAgent RPC)
	outKrgOpt := runCLI("kingrao-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-542nd-kingrao-v84")
	if !strings.Contains(outKrgOpt, `"verdict": "PASS"`) || !strings.Contains(outKrgOpt, `"host_agent_verified": true`) || !strings.Contains(outKrgOpt, `"primitive_ordinal": 542`) || !strings.Contains(outKrgOpt, `"edmonds_karp_exact_match_ok": true`) {
		t.Fatalf("unexpected kingrao-certify output: %s", outKrgOpt)
	}
	outKrgWarn := runCLI("kingrao-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-542nd-kingrao")
	if !strings.Contains(outKrgWarn, `"WARN_KINGRAO_CUT_MARGIN"`) {
		t.Fatalf("unexpected kingrao-margin-drill output: %s", outKrgWarn)
	}
	outKrgChoke := runCLI("kingrao-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-542nd-kingrao")
	if !strings.Contains(outKrgChoke, `"BLOCK_KINGRAO_CHOKE_CUT"`) {
		t.Fatalf("unexpected kingrao-choke-drill output: %s", outKrgChoke)
	}
	outKrgList := runCLI("kingrao-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKrgList, `"prod-542nd-kingrao-v84"`) {
		t.Fatalf("unexpected kingrao-list output: %s", outKrgList)
	}

	// 3. 543rd Primitive CLI: Deolinda-Lyndon CFL & Lyndon-Tree Runs (/observability)
	outDlnClean := runCLI("deolindalyndon-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-543rd-deolindalyndon-v84")
	if !strings.Contains(outDlnClean, `"verdict": "PASS"`) || !strings.Contains(outDlnClean, `"primitive_ordinal": 543`) || !strings.Contains(outDlnClean, `"cfl_theorem_proven_ok": true`) {
		t.Fatalf("unexpected deolindalyndon-scan output: %s", outDlnClean)
	}
	outDlnWarn := runCLI("deolindalyndon-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-543rd-deolindalyndon")
	if !strings.Contains(outDlnWarn, `"WARN_DEOLINDALYNDON_SPLIT_ECHO"`) {
		t.Fatalf("unexpected deolindalyndon-drift-drill output: %s", outDlnWarn)
	}
	outDlnStorm := runCLI("deolindalyndon-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-543rd-deolindalyndon")
	if !strings.Contains(outDlnStorm, `"BLOCK_DEOLINDALYNDON_RUN_STORM"`) {
		t.Fatalf("unexpected deolindalyndon-storm-drill output: %s", outDlnStorm)
	}
	outDlnList := runCLI("deolindalyndon-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outDlnList, `"prod-543rd-deolindalyndon-v84"`) {
		t.Fatalf("unexpected deolindalyndon-list output: %s", outDlnList)
	}

	// 4. 544th Primitive CLI: Sidi W-Algorithm Asymptotic Accelerator (/billing)
	outSdwOpt := runCLI("sidiw-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-544th-sidiw-v84")
	if !strings.Contains(outSdwOpt, `"verdict": "PASS"`) || !strings.Contains(outSdwOpt, `"primitive_ordinal": 544`) || !strings.Contains(outSdwOpt, `"sidi_w_outperforms_aitken_ok": true`) {
		t.Fatalf("unexpected sidiw-solve output: %s", outSdwOpt)
	}
	outSdwWarn := runCLI("sidiw-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-544th-sidiw")
	if !strings.Contains(outSdwWarn, `"WARN_SIDIW_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected sidiw-margin-drill output: %s", outSdwWarn)
	}
	outSdwOver := runCLI("sidiw-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-544th-sidiw")
	if !strings.Contains(outSdwOver, `"BLOCK_SIDIW_CAP_BREACH"`) {
		t.Fatalf("unexpected sidiw-overcap-drill output: %s", outSdwOver)
	}
	outSdwList := runCLI("sidiw-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outSdwList, `"prod-544th-sidiw-v84"`) {
		t.Fatalf("unexpected sidiw-list output: %s", outSdwList)
	}

	// Verify Schema v84 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave80#544PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v84-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave80#544PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTwoAlphabetProofs,
		domain.TableKingRaoProofs,
		domain.TableDeolindaLyndonScans,
		domain.TableSidiWPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave80-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/sidiw-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"sidi_w_asymptotic_equilibrium"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `search-hidden-content` + `animate-to-intrinsic-sizes` +
	// `state-aware-sticky-headers` + `content-based-styling`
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

	verifyWave80Section := func(secID, wantVerdict string, expectHostChip, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const scope = sec.querySelector('.rf-w80-sticky-scope');
			const stickyWrap = sec.querySelector('.rf-w80-sticky-container');
			const stickyHead = sec.querySelector('.rf-w80-sticky-header');
			const cards = [...sec.querySelectorAll('article.rf-w80-card')];
			if (!scope || !stickyWrap || !stickyHead || cards.length < 3) {
				return JSON.stringify({ err: 'missing_w80_nodes', cards: cards.length });
			}

			const c0 = cards[0];
			const revealBtn = c0.querySelector('button.rf-w80-reveal-btn[aria-controls]');
			const untilFound = c0.querySelector('.rf-w80-until-found');
			const innerDetail = c0.querySelector('.rf-w80-detail-inner');
			const hostChip = c0.querySelector('.rf-w80-host-chip');
			if (!revealBtn || !untilFound || !innerDetail) {
				return JSON.stringify({ err: 'missing_disclosure_nodes' });
			}

			const noCardInternalClip = c0.getBoundingClientRect().right <= sec.getBoundingClientRect().right + 1;
			// Verify state-aware-sticky-headers rules: overflow-anchor: none on direct parent, NOT on body/:root!
			const scopeAnchorNoneOK = getComputedStyle(scope).overflowAnchor === 'none';
			const bodyAnchorAutoOK = getComputedStyle(document.body).overflowAnchor !== 'none';
			const namedStickyContainerOK = getComputedStyle(stickyWrap).containerName.includes('w80-section-header');

			// Verify animate-to-intrinsic-sizes: interpolate-size: allow-keywords on :root
			const interpolateKeywordsOK = getComputedStyle(document.documentElement).getPropertyValue('interpolate-size').trim() === 'allow-keywords';

			// Verify search-hidden-content: initial hidden="until-found", beforematch syncs aria-expanded="true", and click toggles cleanly
			const initialUntilFoundOK = untilFound.getAttribute('hidden') === 'until-found' && revealBtn.getAttribute('aria-expanded') === 'false';
			untilFound.dispatchEvent(new Event('beforematch', { bubbles: true }));
			const beforematchSyncOK = revealBtn.getAttribute('aria-expanded') === 'true';
			// Reset via click -> collapses back to hidden="until-found", then click again -> expands for visual inspection in screenshot!
			revealBtn.click();
			const collapsedBackOK = untilFound.getAttribute('hidden') === 'until-found' && revealBtn.getAttribute('aria-expanded') === 'false';
			revealBtn.click();
			const expandedVisibleOK = !untilFound.hasAttribute('hidden') && revealBtn.getAttribute('aria-expanded') === 'true' && innerDetail.getBoundingClientRect().height > 10;

			// Verify content-based-styling (:has(.rf-w80-host-chip) vs :not(:has(.rf-w80-host-chip)))
			const borderLeftW = parseFloat(getComputedStyle(c0).borderLeftWidth);
			const hasChipMatchedOK = (`+func() string {
			if expectHostChip {
				return "true"
			}
			return "false"
		}()+`) ? (Boolean(hostChip) && borderLeftW >= 2.5) : (!hostChip && borderLeftW < 2.0);

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				scopeAnchorNoneOK,
				bodyAnchorAutoOK,
				namedStickyContainerOK,
				interpolateKeywordsOK,
				initialUntilFoundOK,
				beforematchSyncOK,
				collapsedBackOK,
				expandedVisibleOK,
				hasChipMatchedOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"scopeAnchorNoneOK":true`,
			`"bodyAnchorAutoOK":true`,
			`"namedStickyContainerOK":true`,
			`"interpolateKeywordsOK":true`,
			`"initialUntilFoundOK":true`,
			`"beforematchSyncOK":true`,
			`"collapsedBackOK":true`,
			`"expandedVisibleOK":true`,
			`"hasChipMatchedOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 80 modern-web-guidance check (%s): %s", secID, want, res)
			}
		}

		if !isDesktop {
			cdp.evalString(t, `(() => {
				const deckEl = document.querySelector('#`+secID+` .rf-w80-deck');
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
		document.getElementById('login-email').value = 'wave80@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("twoalphabet-seccomp-section")
	verifyWave80Section("twoalphabet-seccomp-section", "BLOCK_TWOALPHABET_BPF_ESCAPE", true, true)
	saveShot("after-wave80-servers-twoalphabet-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers twoalphabet")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kingrao-fabric-section")
	verifyWave80Section("kingrao-fabric-section", "BLOCK_KINGRAO_CHOKE_CUT", true, true)
	saveShot("after-wave80-networking-kingrao-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking kingrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("deolindalyndon-runs-section")
	verifyWave80Section("deolindalyndon-runs-section", "BLOCK_DEOLINDALYNDON_RUN_STORM", false, true)
	saveShot("after-wave80-observability-deolindalyndon-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability deolindalyndon")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("sidiw-horizon-section")
	verifyWave80Section("sidiw-horizon-section", "BLOCK_SIDIW_CAP_BREACH", false, true)
	saveShot("after-wave80-billing-sidiw-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing sidiw")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("twoalphabet-seccomp-section")
	verifyWave80Section("twoalphabet-seccomp-section", "WARN_TWOALPHABET_PTRACE_DRIFT", true, false)
	saveShot("after-wave80-servers-twoalphabet-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers twoalphabet")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kingrao-fabric-section")
	verifyWave80Section("kingrao-fabric-section", "WARN_KINGRAO_CUT_MARGIN", true, false)
	saveShot("after-wave80-networking-kingrao-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking kingrao")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("deolindalyndon-runs-section")
	verifyWave80Section("deolindalyndon-runs-section", "WARN_DEOLINDALYNDON_SPLIT_ECHO", false, false)
	saveShot("after-wave80-observability-deolindalyndon-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability deolindalyndon")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("sidiw-horizon-section")
	verifyWave80Section("sidiw-horizon-section", "WARN_SIDIW_BUDGET_MARGIN", false, false)
	saveShot("after-wave80-billing-sidiw-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing sidiw")
}
