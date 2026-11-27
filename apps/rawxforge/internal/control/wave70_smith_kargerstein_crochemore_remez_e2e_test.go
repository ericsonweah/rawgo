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

func TestWave70SmithSearchKargerSteinCrochemoreAndRemez(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave70-500plus@firstprinciplelab.test",
		"Wave 70 500+ Era Architect",
		"FirstPrinciple#2026!",
		"First Principle 500+ Era Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave70-host-504", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 70 500+ Era", "Smith (501st) + Karger-Stein (502nd) + Crochemore (503rd) + Remez (504th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave70-500plus-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 70 Prod", Kind: "production", Domain: "era500plus.wave70.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave70-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w70-cli")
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

	// 1. 501st Primitive CLI: Smith (1991) Dual-Stride max(BMH, QS) (/servers + HostAgent RPC)
	outSmClean := runCLI("smithsearch-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-501st-smith-v74")
	if !strings.Contains(outSmClean, `"CERTIFIED_SMITH_DUALSTRIDE_CLEAN"`) || !strings.Contains(outSmClean, `"host_agent_verified": true`) || !strings.Contains(outSmClean, `"primitive_ordinal": 501`) {
		t.Fatalf("unexpected smithsearch-certify output: %s", outSmClean)
	}
	outSmWarn := runCLI("smithsearch-stride-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-501st-smith")
	if !strings.Contains(outSmWarn, `"WARN_SMITH_SIGNATURE_DRIFT"`) {
		t.Fatalf("unexpected smithsearch-stride-drill output: %s", outSmWarn)
	}
	outSmBreach := runCLI("smithsearch-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-501st-smith")
	if !strings.Contains(outSmBreach, `"CRITICAL_SMITH_SIGNATURE_BREACH"`) {
		t.Fatalf("unexpected smithsearch-breach-drill output: %s", outSmBreach)
	}
	outSmList := runCLI("smithsearch-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outSmList, `"prod-501st-smith-v74"`) {
		t.Fatalf("unexpected smithsearch-list output: %s", outSmList)
	}

	// 2. 502nd Primitive CLI: Karger-Stein (1996) FastCut Min-Cut (/networking + HostAgent RPC)
	outKsOpt := runCLI("kargerstein-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-502nd-kargerstein-v74")
	if !strings.Contains(outKsOpt, `"CERTIFIED_KARGERSTEIN_FASTCUT_MINCUT"`) || !strings.Contains(outKsOpt, `"host_agent_verified": true`) || !strings.Contains(outKsOpt, `"primitive_ordinal": 502`) {
		t.Fatalf("unexpected kargerstein-certify output: %s", outKsOpt)
	}
	outKsWarn := runCLI("kargerstein-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-502nd-kargerstein")
	if !strings.Contains(outKsWarn, `"WARN_KARGERSTEIN_CUT_MARGIN"`) {
		t.Fatalf("unexpected kargerstein-margin-drill output: %s", outKsWarn)
	}
	outKsChoke := runCLI("kargerstein-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-502nd-kargerstein")
	if !strings.Contains(outKsChoke, `"CRITICAL_KARGERSTEIN_CUT_BOTTLENECK"`) {
		t.Fatalf("unexpected kargerstein-choke-drill output: %s", outKsChoke)
	}
	outKsList := runCLI("kargerstein-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKsList, `"prod-502nd-kargerstein-v74"`) {
		t.Fatalf("unexpected kargerstein-list output: %s", outKsList)
	}

	// 3. 503rd Primitive CLI: Crochemore (1981) O(N log N) Repetition Partition (/observability)
	outCrClean := runCLI("crochemore-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-503rd-crochemore-v74")
	if !strings.Contains(outCrClean, `"CERTIFIED_CROCHEMORE_PARTITION_CLEAN"`) || !strings.Contains(outCrClean, `"primitive_ordinal": 503`) {
		t.Fatalf("unexpected crochemore-scan output: %s", outCrClean)
	}
	outCrWarn := runCLI("crochemore-repeat-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-503rd-crochemore")
	if !strings.Contains(outCrWarn, `"WARN_CROCHEMORE_TANDEM_REPEAT"`) {
		t.Fatalf("unexpected crochemore-repeat-drill output: %s", outCrWarn)
	}
	outCrStorm := runCLI("crochemore-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-503rd-crochemore")
	if !strings.Contains(outCrStorm, `"CRITICAL_CROCHEMORE_REPETITION_STORM"`) {
		t.Fatalf("unexpected crochemore-storm-drill output: %s", outCrStorm)
	}
	outCrList := runCLI("crochemore-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outCrList, `"prod-503rd-crochemore-v74"`) {
		t.Fatalf("unexpected crochemore-list output: %s", outCrList)
	}

	// 4. 504th Primitive CLI: Remez (1934) Chebyshev Equioscillation Minimax (/billing)
	outRmOpt := runCLI("remez-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-504th-remez-v74")
	if !strings.Contains(outRmOpt, `"CERTIFIED_REMEZ_MINIMAX_OPTIMAL"`) || !strings.Contains(outRmOpt, `"primitive_ordinal": 504`) {
		t.Fatalf("unexpected remez-solve output: %s", outRmOpt)
	}
	outRmWarn := runCLI("remez-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-504th-remez")
	if !strings.Contains(outRmWarn, `"WARN_REMEZ_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected remez-margin-drill output: %s", outRmWarn)
	}
	outRmOvercap := runCLI("remez-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-504th-remez")
	if !strings.Contains(outRmOvercap, `"CRITICAL_REMEZ_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected remez-overcap-drill output: %s", outRmOvercap)
	}
	outRmList := runCLI("remez-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outRmList, `"prod-504th-remez-v74"`) {
		t.Fatalf("unexpected remez-list output: %s", outRmList)
	}

	// Verify Schema v74 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave70#504PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v74-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave70#504PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSmithSearchProofs,
		domain.TableKargerSteinProofs,
		domain.TableCrochemoreRepScans,
		domain.TableRemezPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave70-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/remez-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"certified_remez_minimax_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `sortable-table` + `respect-os-text-scale`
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

	verifySortableTableInSection := func(secID, wantVerdict string) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const metaScale = document.querySelector('meta[name="text-scale"]')?.getAttribute('content');
			const tbl = sec.querySelector('table.rf-w70-table');
			if (!tbl) return JSON.stringify({ err: 'missing_table' });
			const region = tbl.closest('.rf-w70-table-region');
			const buttons = [...tbl.tHead.querySelectorAll('button[command="--sort"]')];
			const plainHeaders = [...tbl.tHead.querySelectorAll('th:not(:has(> button))')];
			const btn = buttons[buttons.length - 1];
			const th = btn?.closest('th');
			const beforeFirstRow = tbl.tBodies[0].rows[0];
			btn.click();
			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				metaScaleOK: metaScale === 'scale',
				regionOK: region?.getAttribute('role') === 'region' && region?.getAttribute('tabindex') === '0',
				plainHeaderCountOK: plainHeaders.length >= 1,
				ascAttr: th.getAttribute('aria-sort'),
				sortedHeadersCountAsc: tbl.tHead.querySelectorAll('th[aria-sort]').length,
				btnHasAriaSort: btn.hasAttribute('aria-sort'),
				rowIdentityPreserved: [...tbl.tBodies[0].rows].includes(beforeFirstRow),
			});
		})()`)
		// Allow element-scoped startViewTransition (~250ms) to finish cleanly before inspecting/capturing screenshots
		time.Sleep(350 * time.Millisecond)
		res2 := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const tbl = sec.querySelector('table.rf-w70-table');
			const buttons = [...tbl.tHead.querySelectorAll('button[command="--sort"]')];
			const btn = buttons[buttons.length - 1];
			const th = btn.closest('th');
			const valsAsc = [...tbl.tBodies[0].rows].map((r) => Number(r.cells[th.cellIndex].dataset.value));
			const ascOrderedOK = valsAsc.length === 3 && valsAsc[0] <= valsAsc[1] && valsAsc[1] <= valsAsc[2];
			btn.click();
			return JSON.stringify({ ascOrderedOK, descAttr: th.getAttribute('aria-sort') });
		})()`)
		time.Sleep(350 * time.Millisecond)
		res3 := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const tbl = sec.querySelector('table.rf-w70-table');
			const buttons = [...tbl.tHead.querySelectorAll('button[command="--sort"]')];
			const btn = buttons[buttons.length - 1];
			const th = btn.closest('th');
			const valsDesc = [...tbl.tBodies[0].rows].map((r) => Number(r.cells[th.cellIndex].dataset.value));
			const descOrderedOK = valsDesc.length === 3 && valsDesc[0] >= valsDesc[1] && valsDesc[1] >= valsDesc[2];
			const statusEl = document.getElementById(tbl.dataset.rfStatusId);
			return JSON.stringify({
				descOrderedOK,
				statusAnnouncedOK: Boolean(statusEl?.textContent?.includes('descending, 3 rows')),
			});
		})()`)
		combined := res + res2 + res3
		for _, want := range []string{
			`"hasVerdict":true`,
			`"metaScaleOK":true`,
			`"regionOK":true`,
			`"plainHeaderCountOK":true`,
			`"ascAttr":"ascending"`,
			`"sortedHeadersCountAsc":1`,
			`"btnHasAriaSort":false`,
			`"rowIdentityPreserved":true`,
			`"ascOrderedOK":true`,
			`"descAttr":"descending"`,
			`"descOrderedOK":true`,
			`"statusAnnouncedOK":true`,
		} {
			if !strings.Contains(combined, want) {
				t.Fatalf("section %s failed sortable-table / respect-os-text-scale check (%s): %s", secID, want, combined)
			}
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	if loginScale := cdp.evalString(t, `String(document.querySelector('meta[name="text-scale"]')?.getAttribute('content'))`); loginScale != "scale" {
		t.Fatalf("expected <meta name=text-scale content=scale> on /login auth.html, got %q", loginScale)
	}
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave70-500plus@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("smithsearch-dualstride-section")
	verifySortableTableInSection("smithsearch-dualstride-section", "CRITICAL_SMITH_SIGNATURE_BREACH")
	saveShot("after-wave70-servers-smithsearch-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers smithsearch")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kargerstein-fastcut-section")
	verifySortableTableInSection("kargerstein-fastcut-section", "CRITICAL_KARGERSTEIN_CUT_BOTTLENECK")
	saveShot("after-wave70-networking-kargerstein-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking kargerstein")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("crochemore-partition-section")
	verifySortableTableInSection("crochemore-partition-section", "CRITICAL_CROCHEMORE_REPETITION_STORM")
	saveShot("after-wave70-observability-crochemore-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability crochemore")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("remez-minimax-section")
	verifySortableTableInSection("remez-minimax-section", "CRITICAL_REMEZ_BUDGET_EXCEEDED")
	saveShot("after-wave70-billing-remez-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing remez")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("smithsearch-dualstride-section")
	verifySortableTableInSection("smithsearch-dualstride-section", "WARN_SMITH_SIGNATURE_DRIFT")
	saveShot("after-wave70-servers-smithsearch-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers smithsearch")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kargerstein-fastcut-section")
	verifySortableTableInSection("kargerstein-fastcut-section", "WARN_KARGERSTEIN_CUT_MARGIN")
	saveShot("after-wave70-networking-kargerstein-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking kargerstein")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("crochemore-partition-section")
	verifySortableTableInSection("crochemore-partition-section", "WARN_CROCHEMORE_TANDEM_REPEAT")
	saveShot("after-wave70-observability-crochemore-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability crochemore")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("remez-minimax-section")
	verifySortableTableInSection("remez-minimax-section", "WARN_REMEZ_BUDGET_MARGIN")
	saveShot("after-wave70-billing-remez-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing remez")
}
