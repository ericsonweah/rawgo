package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func TestWave88GasieniecGalilGoldbergBlockingRadoszewskiRunsAndBrezinskiEpsilon(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v92")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave88@firstprinciplelab.test",
		"Wave 88 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 88 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave88-host-576", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 88 Project", "573..576")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w88-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 88 Prod", Kind: "production", Domain: "w88.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave88-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	// Build CLI binary & exercise all 16 Wave 88 CLI subcommands!
	cliBin := filepath.Join(baseDir, "rawxforge-w88-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("build CLI: %v\n%s", berr, string(out))
	}

	runCLI := func(sub string, extra ...string) map[string]any {
		t.Helper()
		args := append([]string{sub, "--server", baseURL, "--token", rawAPIToken, "--org-id", org.OrgID}, extra...)
		out, cerr := exec.CommandContext(ctx, cliBin, args...).CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %s failed: %v\n%s", sub, cerr, string(out))
		}
		var doc map[string]any
		if uerr := json.Unmarshal(out, &doc); uerr != nil {
			t.Fatalf("CLI %s invalid JSON: %v\n%s", sub, uerr, string(out))
		}
		return doc
	}

	// 1. 573rd GasieniecGalil CLI drills
	ggPass := runCLI("gasieniecgalil-certify", "--name", "prod-573rd-gasieniecgalil-v92")
	if ggPass["verdict"] != "PASS" || ggPass["host_agent_verified"] != true || int(ggPass["primitive_ordinal"].(float64)) != 573 {
		t.Fatalf("unexpected gasieniecgalil-certify: %+v", ggPass)
	}
	if ggWarn := runCLI("gasieniecgalil-warn-drill", "--name", "warn-573rd-gasieniecgalil"); ggWarn["verdict"] != "WARN_GASIENIECGALIL_PTRACE_DRIFT" {
		t.Fatalf("unexpected gasieniecgalil-warn-drill: %+v", ggWarn)
	}
	if ggBreach := runCLI("gasieniecgalil-breach-drill", "--name", "breach-573rd-gasieniecgalil"); ggBreach["verdict"] != "BLOCK_GASIENIECGALIL_USERNS_ESCAPE" {
		t.Fatalf("unexpected gasieniecgalil-breach-drill: %+v", ggBreach)
	}
	if ggList := runCLI("gasieniecgalil-list"); len(ggList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 gasieniecgalil proofs, got %+v", ggList)
	}

	// 2. 574th GoldbergBlocking CLI drills
	gbPass := runCLI("goldbergblocking-certify", "--name", "prod-574th-goldbergblocking-v92")
	if gbPass["verdict"] != "PASS" || gbPass["host_agent_verified"] != true || int(gbPass["primitive_ordinal"].(float64)) != 574 {
		t.Fatalf("unexpected goldbergblocking-certify: %+v", gbPass)
	}
	if gbWarn := runCLI("goldbergblocking-margin-drill", "--name", "warn-574th-goldbergblocking"); gbWarn["verdict"] != "WARN_GOLDBERGBLOCKING_BINARY_MARGIN" {
		t.Fatalf("unexpected goldbergblocking-margin-drill: %+v", gbWarn)
	}
	if gbChoke := runCLI("goldbergblocking-choke-drill", "--name", "choke-574th-goldbergblocking"); gbChoke["verdict"] != "BLOCK_GOLDBERGBLOCKING_CHOKE_CUT" {
		t.Fatalf("unexpected goldbergblocking-choke-drill: %+v", gbChoke)
	}
	if gbList := runCLI("goldbergblocking-list"); len(gbList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 goldbergblocking proofs, got %+v", gbList)
	}

	// 3. 575th RadoszewskiRuns CLI drills
	rdPass := runCLI("radoszewskiruns-scan", "--name", "prod-575th-radoszewskiruns-v92")
	if rdPass["verdict"] != "PASS" || int(rdPass["primitive_ordinal"].(float64)) != 575 {
		t.Fatalf("unexpected radoszewskiruns-scan: %+v", rdPass)
	}
	if rdWarn := runCLI("radoszewskiruns-drift-drill", "--name", "warn-575th-radoszewskiruns"); rdWarn["verdict"] != "WARN_RADOSZEWSKIRUNS_PERIOD_DRIFT" {
		t.Fatalf("unexpected radoszewskiruns-drift-drill: %+v", rdWarn)
	}
	if rdStorm := runCLI("radoszewskiruns-storm-drill", "--name", "storm-575th-radoszewskiruns"); rdStorm["verdict"] != "BLOCK_RADOSZEWSKIRUNS_CUBIC_STORM" {
		t.Fatalf("unexpected radoszewskiruns-storm-drill: %+v", rdStorm)
	}
	if rdList := runCLI("radoszewskiruns-list"); len(rdList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 radoszewskiruns scans, got %+v", rdList)
	}

	// 4. 576th BrezinskiEpsilon CLI drills
	bePass := runCLI("brezinskiepsilon-solve", "--name", "prod-576th-brezinskiepsilon-v92")
	if bePass["verdict"] != "PASS" || int(bePass["primitive_ordinal"].(float64)) != 576 {
		t.Fatalf("unexpected brezinskiepsilon-solve: %+v", bePass)
	}
	if beWarn := runCLI("brezinskiepsilon-margin-drill", "--name", "warn-576th-brezinskiepsilon"); beWarn["verdict"] != "WARN_BREZINSKIEPSILON_BUDGET_MARGIN" {
		t.Fatalf("unexpected brezinskiepsilon-margin-drill: %+v", beWarn)
	}
	if beBreach := runCLI("brezinskiepsilon-overcap-drill", "--name", "overcap-576th-brezinskiepsilon"); beBreach["verdict"] != "BLOCK_BREZINSKIEPSILON_CAP_BREACH" {
		t.Fatalf("unexpected brezinskiepsilon-overcap-drill: %+v", beBreach)
	}
	if beList := runCLI("brezinskiepsilon-list"); len(beList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 brezinskiepsilon plans, got %+v", beList)
	}

	// 5. Schema v92 AES-256-GCM .rfdr Snapshot Export & Clean Restore Verification
	rfdrBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave88SchemaV92#Passphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, rfdrBytes, "Wave88SchemaV92#Passphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGasieniecGalilProofs,
		domain.TableGoldbergBlockingProofs,
		domain.TableRadoszewskiRunsScans,
		domain.TableBrezinskiEpsilonPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in Schema v92 table %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// =========================================================================
	// 6. Real Headless Chrome (1440x900 Desktop + 390x844 Mobile) Verification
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

	verifyWave88Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const cards = [...sec.querySelectorAll('article.rf-w85-card')];
			const sw = sec.querySelector('input[type="checkbox"][switch].rf-w88-switch');
			const reqInp = sec.querySelector('input.rf-w88-req-input');
			const errMsg = sec.querySelector('.rf-w88-error-msg');
			const reqLegend = sec.querySelector('.rf-w88-req-legend');
			const teaserWrap = sec.querySelector('.rf-w88-teaser-blur');
			const teaser = sec.querySelector('.rf-w88-teaser');
			const auditBtn = sec.querySelector('[data-w87-open-dialog]');
			if (cards.length < 3 || !sw || !reqInp || !errMsg || !reqLegend || !teaserWrap || !teaser || !auditBtn) {
				return JSON.stringify({ err: 'missing_w88_nodes', cards: cards.length });
			}

			const secRect = sec.getBoundingClientRect();
			const cardRect = cards[0].getBoundingClientRect();
			const noCardInternalClip = cardRect.right <= secRect.right + 1;

			// 1. switch: boolean switch attribute + either native switch or role="switch" fallback + .checked sync
			const nativeSw = ('switch' in HTMLInputElement.prototype);
			const switchOK = sw.hasAttribute('switch') &&
				sw.checked === true &&
				(nativeSw || (sw.getAttribute('role') === 'switch' && sw.getAttribute('aria-checked') === 'true'));

			// 2. required-field-feedback: starts at aria-invalid="false", hidden error NOT linked in aria-describedby on load, non-color icon present
			const errId = reqInp.dataset.error || '';
			const descOnLoad = reqInp.getAttribute('aria-describedby') || '';
			const errHasIcon = Boolean(errMsg.querySelector('[role="img"][aria-label="Error"]'));
			const reqFeedbackOK = reqInp.hasAttribute('required') &&
				reqInp.getAttribute('aria-invalid') === 'false' &&
				!descOnLoad.split(/\s+/).includes(errId) &&
				errHasIcon &&
				getComputedStyle(errMsg).display === 'none';

			// 3. browser-ui-theming: scrollbar-width === 'auto' (not 'thin'), scrollbar-color set, content text selectable
			const secStyle = getComputedStyle(sec);
			const copyEl = sec.querySelector('.rf-w82-mixed-copy');
			const browserThemeOK = secStyle.scrollbarWidth === 'auto' &&
				secStyle.scrollbarColor !== 'auto' &&
				getComputedStyle(copyEl).userSelect !== 'none';

			// 4. teaser: mask-image gradient on .rf-w88-teaser + overflow: clip + backdrop-filter blur on parent ::after + zero links/controls inside teaser + CTA button placed AFTER teaserWrap
			const tStyle = getComputedStyle(teaser);
			const afterStyle = getComputedStyle(teaserWrap, '::after');
			const noInteractiveInsideTeaser = teaser.querySelectorAll('a, button, input, select, textarea, [tabindex]').length === 0;
			const ctaAfterTeaser = Boolean(teaserWrap.compareDocumentPosition(auditBtn) & Node.DOCUMENT_POSITION_FOLLOWING);
			const teaserOK = tStyle.overflowY === 'clip' &&
				tStyle.maskImage.includes('linear-gradient') &&
				afterStyle.backdropFilter.includes('blur') &&
				noInteractiveInsideTeaser &&
				ctaAfterTeaser;

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				noCardInternalClip,
				switchOK,
				reqFeedbackOK,
				browserThemeOK,
				teaserOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"noCardInternalClip":true`,
			`"switchOK":true`,
			`"reqFeedbackOK":true`,
			`"browserThemeOK":true`,
			`"teaserOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 88 modern-web-guidance check (%s): %s", secID, want, res)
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
		document.getElementById('login-email').value = 'wave88@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("gasieniecgalil-lsm-section")
	verifyWave88Section("gasieniecgalil-lsm-section", "BLOCK_GASIENIECGALIL_USERNS_ESCAPE", true)
	saveShot("after-wave88-servers-gasieniecgalil-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers gasieniecgalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergblocking-flow-section")
	verifyWave88Section("goldbergblocking-flow-section", "BLOCK_GOLDBERGBLOCKING_CHOKE_CUT", true)
	saveShot("after-wave88-networking-goldbergblocking-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking goldbergblocking")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("radoszewskiruns-cubic-section")
	verifyWave88Section("radoszewskiruns-cubic-section", "BLOCK_RADOSZEWSKIRUNS_CUBIC_STORM", true)
	saveShot("after-wave88-observability-radoszewskiruns-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability radoszewskiruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskiepsilon-vector-section")
	verifyWave88Section("brezinskiepsilon-vector-section", "BLOCK_BREZINSKIEPSILON_CAP_BREACH", true)
	saveShot("after-wave88-billing-brezinskiepsilon-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing brezinskiepsilon")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("gasieniecgalil-lsm-section")
	verifyWave88Section("gasieniecgalil-lsm-section", "BLOCK_GASIENIECGALIL_USERNS_ESCAPE", false)
	saveShot("after-wave88-servers-gasieniecgalil-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers gasieniecgalil")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("goldbergblocking-flow-section")
	verifyWave88Section("goldbergblocking-flow-section", "BLOCK_GOLDBERGBLOCKING_CHOKE_CUT", false)
	saveShot("after-wave88-networking-goldbergblocking-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking goldbergblocking")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("radoszewskiruns-cubic-section")
	verifyWave88Section("radoszewskiruns-cubic-section", "BLOCK_RADOSZEWSKIRUNS_CUBIC_STORM", false)
	saveShot("after-wave88-observability-radoszewskiruns-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability radoszewskiruns")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brezinskiepsilon-vector-section")
	verifyWave88Section("brezinskiepsilon-vector-section", "BLOCK_BREZINSKIEPSILON_CAP_BREACH", false)
	saveShot("after-wave88-billing-brezinskiepsilon-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing brezinskiepsilon")

	cdp.assertZeroBrowserErrors(t)
}
