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

func TestWave89KarpPrattCherkasskyBlockingKubicaRunsAndGraggBulirsch580thMilestone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v93")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave89@firstprinciplelab.test",
		"Wave 89 580th Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 89 580th Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave89-host-580", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 89 580th Milestone Project", "577..580")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w89-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 89 Prod", Kind: "production", Domain: "w89.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave89-cli", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w89-cli")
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

	// 1. 577th KarpPratt CLI drills
	kpPass := runCLI("karppratt-certify", "--name", "alpha-577th-karppratt")
	if kpPass["verdict"] != "OPTIMAL" || kpPass["host_agent_verified"] != true || int(kpPass["primitive_ordinal"].(float64)) != 577 {
		t.Fatalf("unexpected karppratt-certify: %+v", kpPass)
	}
	if kpWarn := runCLI("karppratt-warn-drill", "--name", "warn-577th-karppratt"); kpWarn["verdict"] != "DEGRADED_DRIFT" {
		t.Fatalf("unexpected karppratt-warn-drill: %+v", kpWarn)
	}
	if kpBreach := runCLI("karppratt-breach-drill", "--name", "zeta-577th-karppratt"); kpBreach["verdict"] != "BREACH_DETECTED" {
		t.Fatalf("unexpected karppratt-breach-drill: %+v", kpBreach)
	}
	if kpList := runCLI("karppratt-list"); len(kpList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 karppratt proofs, got %+v", kpList)
	}

	// 2. 578th CherkasskyBlocking CLI drills
	ckPass := runCLI("cherkasskyblocking-certify", "--name", "alpha-578th-cherkassky")
	if ckPass["verdict"] != "OPTIMAL" || ckPass["host_agent_verified"] != true || int(ckPass["primitive_ordinal"].(float64)) != 578 {
		t.Fatalf("unexpected cherkasskyblocking-certify: %+v", ckPass)
	}
	if ckWarn := runCLI("cherkasskyblocking-margin-drill", "--name", "margin-578th-cherkassky"); ckWarn["verdict"] != "MARGINAL_CUT_HEADROOM" {
		t.Fatalf("unexpected cherkasskyblocking-margin-drill: %+v", ckWarn)
	}
	if ckChoke := runCLI("cherkasskyblocking-choke-drill", "--name", "zeta-578th-cherkassky"); ckChoke["verdict"] != "CUT_SATURATED_BREACH" {
		t.Fatalf("unexpected cherkasskyblocking-choke-drill: %+v", ckChoke)
	}
	if ckList := runCLI("cherkasskyblocking-list"); len(ckList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 cherkasskyblocking proofs, got %+v", ckList)
	}

	// 3. 579th KubicaRuns CLI drills
	kbPass := runCLI("kubicaruns-scan", "--name", "prod-579th-kubicaruns")
	if kbPass["verdict"] != "CLEAN" || int(kbPass["primitive_ordinal"].(float64)) != 579 {
		t.Fatalf("unexpected kubicaruns-scan: %+v", kbPass)
	}
	if kbWarn := runCLI("kubicaruns-drift-drill", "--name", "warn-579th-kubicaruns"); kbWarn["verdict"] != "MILD_LYNDON_SQUARES" {
		t.Fatalf("unexpected kubicaruns-drift-drill: %+v", kbWarn)
	}
	if kbStorm := runCLI("kubicaruns-storm-drill", "--name", "storm-579th-kubicaruns"); kbStorm["verdict"] != "SQUARE_STORM_BREACH" {
		t.Fatalf("unexpected kubicaruns-storm-drill: %+v", kbStorm)
	}
	if kbList := runCLI("kubicaruns-list"); len(kbList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 kubicaruns scans, got %+v", kbList)
	}

	// 4. 580th Milestone! GraggBulirsch CLI drills
	gbPass := runCLI("graggbulirsch-solve", "--name", "prod-580th-graggbulirsch")
	if gbPass["verdict"] != "EQUILIBRIUM_CERTIFIED" || gbPass["milestone_580_reached"] != true || int(gbPass["primitive_ordinal"].(float64)) != 580 {
		t.Fatalf("unexpected graggbulirsch-solve: %+v", gbPass)
	}
	if gbWarn := runCLI("graggbulirsch-margin-drill", "--name", "warn-580th-graggbulirsch"); gbWarn["verdict"] != "ELEVATED_HORIZON_WARN" {
		t.Fatalf("unexpected graggbulirsch-margin-drill: %+v", gbWarn)
	}
	if gbBreach := runCLI("graggbulirsch-overcap-drill", "--name", "overcap-580th-graggbulirsch"); gbBreach["verdict"] != "BUDGET_CAP_BREACH" {
		t.Fatalf("unexpected graggbulirsch-overcap-drill: %+v", gbBreach)
	}
	if gbList := runCLI("graggbulirsch-list"); len(gbList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 graggbulirsch plans, got %+v", gbList)
	}

	// 5. Schema v93 AES-256-GCM .rfdr Snapshot Export & Clean Restore Verification
	rfdrBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave89SchemaV93#580thMilestone!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, rfdrBytes, "Wave89SchemaV93#580thMilestone!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableKarpPrattProofs,
		domain.TableCherkasskyBlockingProofs,
		domain.TableKubicaRunsScans,
		domain.TableGraggBulirschPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in Schema v93 table %s, got %d", tbl, repDR.TableRowCounts[tbl])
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

	scrollSection := func(id string, isDesktop bool) {
		t.Helper()
		cdp.evalString(t, `(() => {
			window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' });
			void document.body.offsetHeight;
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const target = (!`+boolStr(isDesktop)+` && el.querySelector('.col-xl-8')) ? el.querySelector('.col-xl-8') : el;
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = target.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(140 * time.Millisecond)
	}

	verifySortableSection := func(secID, tableID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const tbl = document.getElementById('`+tableID+`');
			if (!sec || !tbl) return JSON.stringify({ err: 'missing_section_or_table' });

			// 4. form-factor-adaptation checks
			const h6 = sec.querySelector('h6');
			const p = sec.querySelector('p');
			const codeEl = sec.querySelector('code');
			const btn = sec.querySelector('button[type="submit"]');
			const adaptOK = getComputedStyle(sec).overflowWrap === 'break-word' &&
				getComputedStyle(h6).textWrap === 'balance' &&
				(!codeEl || getComputedStyle(codeEl).overflowWrap === 'anywhere') &&
				btn.getBoundingClientRect().height >= 24;

			// 2. brand-consistent-forms checks
			const form = sec.querySelector('form.rf-w89-brand-form');
			const chk = sec.querySelector('input.rf-w89-brand-check');
			const rng = sec.querySelector('input.rf-w89-brand-range');
			const prg = sec.querySelector('progress.rf-w89-brand-progress');
			const fStyle = getComputedStyle(form);
			const brandOK = Boolean(form && chk && rng && prg) &&
				fStyle.colorScheme.includes('light') &&
				fStyle.colorScheme.includes('dark') &&
				chk.checked === true;

			// 1. sortable-table checks: click numeric sort button inside <th>, verify aria-sort & DOM row preservation & role="status"
			const tbody = tbl.tBodies[0];
			const firstRowBefore = tbody.rows[0];
			const numBtn = tbl.tHead.querySelectorAll('button[command="--sort"]')[1];
			numBtn.click();
			const numTh = numBtn.closest('th');
			const firstSortAttr = numTh.getAttribute('aria-sort');
			const otherHasAriaSort = [...tbl.tHead.rows[0].cells].some((c) => c !== numTh && c.hasAttribute('aria-sort'));
			const btnHasAriaSort = numBtn.hasAttribute('aria-sort');
			const sameRowRefPreserved = [...tbody.rows].includes(firstRowBefore);
			const statusText = document.getElementById('rf-w89-sort-status')?.textContent || '';
			const sortOK = (firstSortAttr === 'ascending' || firstSortAttr === 'descending') &&
				!otherHasAriaSort &&
				!btnHasAriaSort &&
				sameRowRefPreserved &&
				statusText.includes('Sorted by');

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				adaptOK,
				brandOK,
				sortOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"adaptOK":true`,
			`"brandOK":true`,
			`"sortOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (%v) failed Wave 89 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	verifyResponsiveTableSection := func(secID, wrapID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const wrap = document.getElementById('`+wrapID+`');
			const tbl = wrap?.querySelector('table.rf-w89-resp-table');
			if (!sec || !wrap || !tbl) return JSON.stringify({ err: 'missing_resp_nodes' });

			const h6 = sec.querySelector('h6');
			const codeEl = sec.querySelector('code');
			const btn = sec.querySelector('button[type="submit"]');
			const adaptOK = getComputedStyle(sec).overflowWrap === 'break-word' &&
				getComputedStyle(h6).textWrap === 'balance' &&
				(!codeEl || getComputedStyle(codeEl).overflowWrap === 'anywhere') &&
				btn.getBoundingClientRect().height >= 24;

			const form = sec.querySelector('form.rf-w89-brand-form');
			const chk = sec.querySelector('input.rf-w89-brand-check');
			const rng = sec.querySelector('input.rf-w89-brand-range');
			const prg = sec.querySelector('progress.rf-w89-brand-progress');
			const fStyle = getComputedStyle(form);
			const brandOK = Boolean(form && chk && rng && prg) &&
				fStyle.colorScheme.includes('light') &&
				fStyle.colorScheme.includes('dark') &&
				chk.checked === true;

			// 3. responsive-table checks: region + tabindex=0 + sticky thead on desktop + stacked cards (thead hidden, --label-2 injected) on mobile!
			const theadStyle = getComputedStyle(tbl.tHead);
			const rowThStyle = getComputedStyle(tbl.tBodies[0].rows[0].querySelector('th'));
			const label2 = tbl.style.getPropertyValue('--label-2');
			const isWide = wrap.clientWidth >= 520;
			const respOK = wrap.getAttribute('role') === 'region' &&
				wrap.getAttribute('tabindex') === '0' &&
				label2.length > 2 &&
				(isWide ? theadStyle.position === 'sticky' : (theadStyle.display === 'none' && rowThStyle.position === 'sticky'));

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				adaptOK,
				brandOK,
				respOK,
				wrapWidth: wrap.clientWidth,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"adaptOK":true`,
			`"brandOK":true`,
			`"respOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 89 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave89@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("karppratt-lsm-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifySortableSection("karppratt-lsm-section", "w89-sort-table-kpr", "OPTIMAL", true)
	saveShot("after-wave89-servers-karppratt-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cherkasskyblocking-flow-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifySortableSection("cherkasskyblocking-flow-section", "w89-sort-table-chk", "OPTIMAL", true)
	saveShot("after-wave89-networking-cherkasskyblocking-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kubicaruns-lyndon-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyResponsiveTableSection("kubicaruns-lyndon-section", "w89-resp-wrap-kbr", "CLEAN", true)
	saveShot("after-wave89-observability-kubicaruns-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("graggbulirsch-horizon-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyResponsiveTableSection("graggbulirsch-horizon-section", "w89-resp-wrap-gbs", "EQUILIBRIUM_CERTIFIED", true)
	saveShot("after-wave89-billing-graggbulirsch-580th-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("karppratt-lsm-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifySortableSection("karppratt-lsm-section", "w89-sort-table-kpr", "OPTIMAL", false)
	saveShot("after-wave89-servers-karppratt-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("cherkasskyblocking-flow-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifySortableSection("cherkasskyblocking-flow-section", "w89-sort-table-chk", "OPTIMAL", false)
	saveShot("after-wave89-networking-cherkasskyblocking-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kubicaruns-lyndon-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyResponsiveTableSection("kubicaruns-lyndon-section", "w89-resp-wrap-kbr", "CLEAN", false)
	saveShot("after-wave89-observability-kubicaruns-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("graggbulirsch-horizon-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyResponsiveTableSection("graggbulirsch-horizon-section", "w89-resp-wrap-gbs", "EQUILIBRIUM_CERTIFIED", false)
	saveShot("after-wave89-billing-graggbulirsch-580th-390x844.png")
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
