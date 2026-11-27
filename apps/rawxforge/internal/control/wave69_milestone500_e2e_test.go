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

func TestWave69Milestone500RaitaHaoOrlinMainLorentzNewtonCotesAndBarycentric(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave69-500th@firstprinciplelab.test",
		"Wave 69 500-Primitive Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle 500-Primitive Milestone Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave69-host-500", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 69 500-Primitive Milestone", "Raita + Hao-Orlin + Main-Lorentz + Newton-Cotes + Barycentric (500th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave69-milestone500-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Milestone 500 Prod", Kind: "production", Domain: "milestone500.wave69.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave69-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w69-cli")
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

	// 1. 496th Primitive CLI: Raita Three-Guard L-F-M (/servers + HostAgent RPC)
	outRtaClean := runCLI("raita-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-496th-raita-v73")
	if !strings.Contains(outRtaClean, `"CERTIFIED_RAITA_LFM_CLEAN"`) || !strings.Contains(outRtaClean, `"host_agent_verified": true`) {
		t.Fatalf("unexpected raita-certify output: %s", outRtaClean)
	}
	outRtaWarn := runCLI("raita-guard-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-496th-raita")
	if !strings.Contains(outRtaWarn, `"WARN_RAITA_SIGNATURE_DRIFT"`) {
		t.Fatalf("unexpected raita-guard-drill output: %s", outRtaWarn)
	}
	outRtaBreach := runCLI("raita-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-496th-raita")
	if !strings.Contains(outRtaBreach, `"CRITICAL_RAITA_SIGNATURE_BREACH"`) {
		t.Fatalf("unexpected raita-breach-drill output: %s", outRtaBreach)
	}
	outRtaList := runCLI("raita-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outRtaList, `"prod-496th-raita-v73"`) {
		t.Fatalf("unexpected raita-list output: %s", outRtaList)
	}

	// 2. 497th Primitive CLI: Hao-Orlin Directed Global Min-Cut (/networking + HostAgent RPC)
	outHaoOpt := runCLI("haoorlin-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-497th-haoorlin-v73")
	if !strings.Contains(outHaoOpt, `"CERTIFIED_HAOORLIN_DIRECTED_MINCUT"`) || !strings.Contains(outHaoOpt, `"host_agent_verified": true`) {
		t.Fatalf("unexpected haoorlin-certify output: %s", outHaoOpt)
	}
	outHaoWarn := runCLI("haoorlin-asymmetric-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-497th-haoorlin")
	if !strings.Contains(outHaoWarn, `"WARN_HAOORLIN_ASYMMETRIC_MARGIN"`) {
		t.Fatalf("unexpected haoorlin-asymmetric-drill output: %s", outHaoWarn)
	}
	outHaoBreach := runCLI("haoorlin-bottleneck-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-497th-haoorlin")
	if !strings.Contains(outHaoBreach, `"CRITICAL_HAOORLIN_DIRECTED_BOTTLENECK"`) {
		t.Fatalf("unexpected haoorlin-bottleneck-drill output: %s", outHaoBreach)
	}
	outHaoList := runCLI("haoorlin-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outHaoList, `"prod-497th-haoorlin-v73"`) {
		t.Fatalf("unexpected haoorlin-list output: %s", outHaoList)
	}

	// 3. 498th Primitive CLI: Main-Lorentz O(N log N) Tandem-Square Detector (/observability)
	outMlzClean := runCLI("mainlorentz-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-498th-mainlorentz-v73")
	if !strings.Contains(outMlzClean, `"CERTIFIED_MAINLORENTZ_TANDEM_CLEAN"`) {
		t.Fatalf("unexpected mainlorentz-scan output: %s", outMlzClean)
	}
	outMlzWarn := runCLI("mainlorentz-tandem-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-498th-mainlorentz")
	if !strings.Contains(outMlzWarn, `"WARN_MAINLORENTZ_RETRY_TANDEM"`) {
		t.Fatalf("unexpected mainlorentz-tandem-drill output: %s", outMlzWarn)
	}
	outMlzBreach := runCLI("mainlorentz-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-498th-mainlorentz")
	if !strings.Contains(outMlzBreach, `"CRITICAL_MAINLORENTZ_SQUARE_STORM"`) {
		t.Fatalf("unexpected mainlorentz-storm-drill output: %s", outMlzBreach)
	}
	outMlzList := runCLI("mainlorentz-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outMlzList, `"prod-498th-mainlorentz-v73"`) {
		t.Fatalf("unexpected mainlorentz-list output: %s", outMlzList)
	}

	// 4. 499th Primitive CLI: Newton-Cotes Exact Rational Boole/Weddle Quadrature (/billing)
	outNctOpt := runCLI("newtoncotes-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-499th-newtoncotes-v73")
	if !strings.Contains(outNctOpt, `"OPTIMAL_NEWTONCOTES_BOOLE_SLA"`) {
		t.Fatalf("unexpected newtoncotes-solve output: %s", outNctOpt)
	}
	outNctWarn := runCLI("newtoncotes-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-499th-newtoncotes")
	if !strings.Contains(outNctWarn, `"WARN_NEWTONCOTES_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected newtoncotes-margin-drill output: %s", outNctWarn)
	}
	outNctBreach := runCLI("newtoncotes-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-499th-newtoncotes")
	if !strings.Contains(outNctBreach, `"CRITICAL_NEWTONCOTES_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected newtoncotes-overcap-drill output: %s", outNctBreach)
	}
	outNctList := runCLI("newtoncotes-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outNctList, `"prod-499th-newtoncotes-v73"`) {
		t.Fatalf("unexpected newtoncotes-list output: %s", outNctList)
	}

	// 5. 500th MILESTONE Primitive CLI: Second-Kind Barycentric Chebyshev (/billing)
	outBrcOpt := runCLI("barycentric-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-500th-barycentric-milestone-v73")
	if !strings.Contains(outBrcOpt, `"MILESTONE_500_BARYCENTRIC_OPTIMAL"`) || !strings.Contains(outBrcOpt, `"milestone_ordinal": 500`) {
		t.Fatalf("unexpected barycentric-solve output: %s", outBrcOpt)
	}
	outBrcWarn := runCLI("barycentric-elasticity-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-500th-barycentric")
	if !strings.Contains(outBrcWarn, `"WARN_BARYCENTRIC_ELASTICITY_DRIFT"`) {
		t.Fatalf("unexpected barycentric-elasticity-drill output: %s", outBrcWarn)
	}
	outBrcBreach := runCLI("barycentric-runge-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "runge-500th-barycentric")
	if !strings.Contains(outBrcBreach, `"CRITICAL_BARYCENTRIC_CAP_EXCEEDED"`) {
		t.Fatalf("unexpected barycentric-runge-drill output: %s", outBrcBreach)
	}
	outBrcList := runCLI("barycentric-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBrcList, `"prod-500th-barycentric-milestone-v73"`) {
		t.Fatalf("unexpected barycentric-list output: %s", outBrcList)
	}

	// Verify Schema v73 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 5 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave69#500MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v73-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave69#500MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableRaitaProofs,
		domain.TableHaoOrlinProofs,
		domain.TableMainLorentzScans,
		domain.TableNewtonCotesPlans,
		domain.TableBarycentricPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave69-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/barycentric-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"milestone500_barycentric_spectral_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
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

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave69-500th@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: 496th Raita L-F-M + responsive-table & single-line-overflow
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("raita-lfm-section")
	rtaUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('raita-lfm-section');
		const wrap = sec?.querySelector('.rf-w69-table-wrapper');
		const tbl = sec?.querySelector('table.rf-w69-table');
		const thead = tbl?.querySelector('thead');
		const rowTh = tbl?.querySelector('tbody th[scope="row"]');
		const oneLine = sec?.querySelector('.rf-w69-oneline');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_RAITA_LFM_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_RAITA_SIGNATURE_DRIFT'),
			hasBreach: sec?.innerText.includes('CRITICAL_RAITA_SIGNATURE_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			regionRoleOK: wrap?.getAttribute('role') === 'region' && wrap?.getAttribute('tabindex') === '0',
			desktopTableOK: thead ? getComputedStyle(thead).display === 'table-header-group' && getComputedStyle(thead).position === 'sticky' : false,
			stickyRowThOK: rowTh ? getComputedStyle(rowTh).position === 'sticky' : false,
			oneLineHiddenOK: oneLine ? getComputedStyle(oneLine).overflowX === 'hidden' && getComputedStyle(oneLine).textOverflow === 'ellipsis' : false,
			w69ObservedOK: oneLine?.dataset.w69Observed === '1',
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"regionRoleOK":true`,
		`"desktopTableOK":true`,
		`"stickyRowThOK":true`,
		`"oneLineHiddenOK":true`,
		`"w69ObservedOK":true`,
	} {
		if !strings.Contains(rtaUI, want) {
			t.Fatalf("missing %s in Raita UI check on /servers: %s", want, rtaUI)
		}
	}
	saveShot("after-wave69-servers-raita-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers raita")

	// 2. /networking: 497th Hao-Orlin Directed Min-Cut
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("haoorlin-dircut-section")
	haoUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('haoorlin-dircut-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HAOORLIN_DIRECTED_MINCUT'),
			hasWarn: sec?.innerText.includes('WARN_HAOORLIN_ASYMMETRIC_MARGIN'),
			hasBreach: sec?.innerText.includes('CRITICAL_HAOORLIN_DIRECTED_BOTTLENECK'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(haoUI, want) {
			t.Fatalf("missing %s in Hao-Orlin UI check on /networking: %s", want, haoUI)
		}
	}
	saveShot("after-wave69-networking-haoorlin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking haoorlin")

	// 3. /observability: 498th Main-Lorentz Tandem-Square Detector
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentz-tandem-section")
	mlzUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('mainlorentz-tandem-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MAINLORENTZ_TANDEM_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_MAINLORENTZ_RETRY_TANDEM'),
			hasBreach: sec?.innerText.includes('CRITICAL_MAINLORENTZ_SQUARE_STORM'),
			has498Badge: sec?.innerText.includes('498th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has498Badge":true`,
	} {
		if !strings.Contains(mlzUI, want) {
			t.Fatalf("missing %s in Main-Lorentz UI check on /observability: %s", want, mlzUI)
		}
	}
	saveShot("after-wave69-observability-mainlorentz-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability mainlorentz")

	// 4. /billing: 499th Newton-Cotes + 500th MILESTONE Barycentric Chebyshev
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("milestone500-barycentric-section")
	bilUI := cdp.evalString(t, `(() => {
		const nct = document.getElementById('newtoncotes-boole-section');
		const brc = document.getElementById('milestone500-barycentric-section');
		return JSON.stringify({
			hasNewtonOpt: nct?.innerText.includes('OPTIMAL_NEWTONCOTES_BOOLE_SLA'),
			hasNewtonWarn: nct?.innerText.includes('WARN_NEWTONCOTES_BUDGET_MARGIN'),
			hasNewtonBreach: nct?.innerText.includes('CRITICAL_NEWTONCOTES_BUDGET_EXCEEDED'),
			hasBrc500Opt: brc?.innerText.includes('MILESTONE_500_BARYCENTRIC_OPTIMAL'),
			hasBrcWarn: brc?.innerText.includes('WARN_BARYCENTRIC_ELASTICITY_DRIFT'),
			hasBrcBreach: brc?.innerText.includes('CRITICAL_BARYCENTRIC_CAP_EXCEEDED'),
			has500Badge: brc?.innerText.includes('#500 MILESTONE'),
		});
	})()`)
	for _, want := range []string{
		`"hasNewtonOpt":true`,
		`"hasNewtonWarn":true`,
		`"hasNewtonBreach":true`,
		`"hasBrc500Opt":true`,
		`"hasBrcWarn":true`,
		`"hasBrcBreach":true`,
		`"has500Badge":true`,
	} {
		if !strings.Contains(bilUI, want) {
			t.Fatalf("missing %s in 499th/500th UI check on /billing: %s", want, bilUI)
		}
	}
	saveShot("after-wave69-billing-milestone500-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing milestone500")

	// Mobile 390x844 captures + responsive-table stacked container transformation (< 520px) + 44px coarse touch targets!
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("raita-lfm-section")
	mobileRtaDiag := cdp.evalString(t, `(() => {
		const sec = document.getElementById('raita-lfm-section');
		const btn = document.getElementById('rta-submit-btn');
		const sel = document.getElementById('rta-preset');
		const thead = sec?.querySelector('table.rf-w69-table thead');
		const firstTd = sec?.querySelector('table.rf-w69-table tbody td');
		const beforeContent = firstTd ? getComputedStyle(firstTd, '::before').content : '';
		const btnR = btn ? btn.getBoundingClientRect() : null;
		const selR = sel ? sel.getBoundingClientRect() : null;
		return JSON.stringify({
			ok: Boolean(
				btnR && btnR.height >= 43.5 &&
				selR && selR.height >= 43.5 &&
				thead && getComputedStyle(thead).display === 'none' &&
				firstTd && getComputedStyle(firstTd).display === 'block' &&
				beforeContent.includes('Pattern')
			),
			theadDisplay: thead ? getComputedStyle(thead).display : '',
			tdDisplay: firstTd ? getComputedStyle(firstTd).display : '',
			beforeContent,
		});
	})()`)
	if !strings.Contains(mobileRtaDiag, `"ok":true`) {
		t.Fatalf("expected responsive-table stacked mobile transformation & >=44px touch targets on 390x844 /servers: %s", mobileRtaDiag)
	}
	saveShot("after-wave69-servers-raita-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers raita")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("haoorlin-dircut-section")
	saveShot("after-wave69-networking-haoorlin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking haoorlin")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("mainlorentz-tandem-section")
	saveShot("after-wave69-observability-mainlorentz-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability mainlorentz")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("milestone500-barycentric-section")
	saveShot("after-wave69-billing-milestone500-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing milestone500")

	cdp.assertZeroBrowserErrors(t)
}
