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

func TestWave68TurboBMNagamochiDuvalAndFejer(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave68-admin@firstprinciplelab.test",
		"Wave 68 495-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle 495-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave68-host-01", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 68 495-Primitives", "Turbo-BM + Nagamochi-Ibaraki + Duval CFL + Fejer")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave68-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Fejer 495 Prod", Kind: "production", Domain: "fejer495.wave68.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave68-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w68-cli")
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

	// 1. 492nd Primitive CLI: Turbo-Boyer-Moore <= 2N (/servers + HostAgent RPC)
	outTBMClean := runCLI("turbobm-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-492nd-tbm-v72")
	if !strings.Contains(outTBMClean, `"CERTIFIED_TURBO_BM_2N_CLEAN"`) || !strings.Contains(outTBMClean, `"host_agent_verified": true`) {
		t.Fatalf("unexpected turbobm-certify output: %s", outTBMClean)
	}
	outTBMWarn := runCLI("turbobm-shift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "shift-warn-tbm-492")
	if !strings.Contains(outTBMWarn, `"WARN_TURBO_BM_SHIFT_NEAR_CAP"`) {
		t.Fatalf("unexpected turbobm-shift-drill output: %s", outTBMWarn)
	}
	outTBMBreach := runCLI("turbobm-tamper-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "tamper-tbm-492")
	if !strings.Contains(outTBMBreach, `"BREACH_TURBO_BM_CRITICAL_TAMPER"`) {
		t.Fatalf("unexpected turbobm-tamper-drill output: %s", outTBMBreach)
	}
	outTBMList := runCLI("turbobm-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outTBMList, `"prod-492nd-tbm-v72"`) {
		t.Fatalf("unexpected turbobm-list output: %s", outTBMList)
	}

	// 2. 493rd Primitive CLI: Nagamochi-Ibaraki Sparse k-Forest (/networking + HostAgent RPC)
	outNagOpt := runCLI("nagamochi-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-493rd-nag-v72")
	if !strings.Contains(outNagOpt, `"CERTIFIED_NAGAMOCHI_K_FOREST_OPTIMAL"`) || !strings.Contains(outNagOpt, `"host_agent_verified": true`) {
		t.Fatalf("unexpected nagamochi-certify output: %s", outNagOpt)
	}
	outNagWarn := runCLI("nagamochi-diameter-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "diam-warn-nag-493")
	if !strings.Contains(outNagWarn, `"WARN_NAGAMOCHI_DIAMETER_NEAR_CAP"`) {
		t.Fatalf("unexpected nagamochi-diameter-drill output: %s", outNagWarn)
	}
	outNagBreach := runCLI("nagamochi-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "cut-deficit-nag-493")
	if !strings.Contains(outNagBreach, `"BREACH_NAGAMOCHI_MINCUT_DEFICIT"`) {
		t.Fatalf("unexpected nagamochi-breach-drill output: %s", outNagBreach)
	}
	outNagList := runCLI("nagamochi-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outNagList, `"prod-493rd-nag-v72"`) {
		t.Fatalf("unexpected nagamochi-list output: %s", outNagList)
	}

	// 3. 494th Primitive CLI: Duval Chen-Fox-Lyndon (/observability)
	outDuvClean := runCLI("duval-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-494th-duval-v72")
	if !strings.Contains(outDuvClean, `"CERTIFIED_DUVAL_CFL_LYNDON_CLEAN"`) {
		t.Fatalf("unexpected duval-scan output: %s", outDuvClean)
	}
	outDuvWarn := runCLI("duval-tie-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "tie-warn-duval-494")
	if !strings.Contains(outDuvWarn, `"WARN_DUVAL_LYNDON_TIE_NEAR_CAP"`) {
		t.Fatalf("unexpected duval-tie-drill output: %s", outDuvWarn)
	}
	outDuvBreach := runCLI("duval-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-duval-494")
	if !strings.Contains(outDuvBreach, `"BREACH_DUVAL_CFL_ANOMALY_CAP"`) {
		t.Fatalf("unexpected duval-storm-drill output: %s", outDuvBreach)
	}
	outDuvList := runCLI("duval-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outDuvList, `"prod-494th-duval-v72"`) {
		t.Fatalf("unexpected duval-list output: %s", outDuvList)
	}

	// 4. 495th Primitive CLI: Fejér Positive Open Quadrature (/billing)
	outFejOpt := runCLI("fejer-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-495th-fejer-v72")
	if !strings.Contains(outFejOpt, `"CERTIFIED_FEJER_POSITIVE_OPEN_OPTIMAL"`) {
		t.Fatalf("unexpected fejer-solve output: %s", outFejOpt)
	}
	outFejWarn := runCLI("fejer-surge-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "surge-warn-fejer-495")
	if !strings.Contains(outFejWarn, `"WARN_FEJER_SURGE_NEAR_CAP"`) {
		t.Fatalf("unexpected fejer-surge-drill output: %s", outFejWarn)
	}
	outFejBreach := runCLI("fejer-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-fejer-495")
	if !strings.Contains(outFejBreach, `"BREACH_FEJER_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected fejer-breach-drill output: %s", outFejBreach)
	}
	outFejList := runCLI("fejer-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outFejList, `"prod-495th-fejer-v72"`) {
		t.Fatalf("unexpected fejer-list output: %s", outFejList)
	}

	// Verify Schema v72 .rfdr Disaster Recovery Snapshot & Restore round-trip
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave68#495PrimitiveDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v72-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave68#495PrimitiveDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTurboBMProofs,
		domain.TableNagamochiProofs,
		domain.TableDuvalScans,
		domain.TableFejerPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave68-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/turbobm-proofs/certify", strings.NewReader(`{"org_id":"`+org.OrgID+`","scanner_name":"deny","preset":"certified_turbo_bm_2n_clean"}`))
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
		document.getElementById('login-email').value = 'wave68-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: 492nd Turbo-BM + `search-hidden-content` & `size-aware-styling`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("turbobm-2n-section")

	tbmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('turbobm-2n-section');
		const trace = document.getElementById('tbm-trace-0');
		const btn = sec?.querySelector('[aria-controls="tbm-trace-0"]');
		const headerBand = sec?.querySelector('article.rf-w68-size-scope .rf-w68-header-band');
		const wideDetail = sec?.querySelector('article.rf-w68-size-scope .rf-w68-wide-detail');
		const initialAttr = trace ? trace.getAttribute('hidden') : '';
		let beforeMatchSyncOK = false;
		if (trace && btn) {
			trace.dispatchEvent(new Event('beforematch', { bubbles: true }));
			beforeMatchSyncOK = btn.getAttribute('aria-expanded') === 'true';
			// Restore collapsed until-found state for clean screenshot
			trace.setAttribute('hidden', 'until-found');
			btn.setAttribute('aria-expanded', 'false');
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TURBO_BM_2N_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_TURBO_BM_SHIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_TURBO_BM_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			untilFoundAttr: initialAttr === 'until-found',
			beforeMatchSyncOK,
			desktopRowOK: headerBand ? getComputedStyle(headerBand).flexDirection === 'row' : false,
			wideDetailShown: wideDetail ? getComputedStyle(wideDetail).display !== 'none' : false,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"untilFoundAttr":true`,
		`"beforeMatchSyncOK":true`,
		`"desktopRowOK":true`,
		`"wideDetailShown":true`,
	} {
		if !strings.Contains(tbmUI, want) {
			t.Fatalf("missing %s in TurboBM UI check on /servers: %s", want, tbmUI)
		}
	}
	saveShot("after-wave68-servers-turbobm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers turbobm")

	// 2. /networking: 493rd Nagamochi-Ibaraki k-Forest + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("nagamochi-kforest-section")
	nagUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('nagamochi-kforest-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_NAGAMOCHI_K_FOREST_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_NAGAMOCHI_DIAMETER_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_NAGAMOCHI_MINCUT_DEFICIT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(nagUI, want) {
			t.Fatalf("missing %s in Nagamochi UI check on /networking: %s", want, nagUI)
		}
	}
	saveShot("after-wave68-networking-nagamochi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking nagamochi")

	// 3. /observability: 494th Duval CFL Lyndon & Cyclic Ring
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("duval-cfl-section")
	duvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('duval-cfl-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DUVAL_CFL_LYNDON_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_DUVAL_LYNDON_TIE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_DUVAL_CFL_ANOMALY_CAP'),
			has494Badge: sec?.innerText.includes('494th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has494Badge":true`,
	} {
		if !strings.Contains(duvUI, want) {
			t.Fatalf("missing %s in Duval UI check on /observability: %s", want, duvUI)
		}
	}
	saveShot("after-wave68-observability-duval-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability duval")

	// 4. /billing: 495th Fejér Positive Open Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("fejer-open-section")
	fejUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('fejer-open-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_FEJER_POSITIVE_OPEN_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_FEJER_SURGE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_FEJER_BUDGET_EXCEEDED'),
			has495Badge: sec?.innerText.includes('495th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has495Badge":true`,
	} {
		if !strings.Contains(fejUI, want) {
			t.Fatalf("missing %s in Fejer UI check on /billing: %s", want, fejUI)
		}
	}
	saveShot("after-wave68-billing-fejer-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing fejer")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + size-aware stacked layout (<420px)
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("turbobm-2n-section")
	mobileServersDiag := cdp.evalString(t, `(() => {
		const sec = document.getElementById('turbobm-2n-section');
		const btn = document.getElementById('tbm-submit-btn');
		const sel = document.getElementById('tbm-preset');
		const headerBand = sec?.querySelector('article.rf-w68-size-scope .rf-w68-header-band');
		const wideDetail = sec?.querySelector('article.rf-w68-size-scope .rf-w68-wide-detail');
		const btnR = btn ? btn.getBoundingClientRect() : null;
		const selR = sel ? sel.getBoundingClientRect() : null;
		return JSON.stringify({
			ok: Boolean(
				btnR && btnR.height >= 43.5 &&
				selR && selR.height >= 43.5 &&
				selR.right <= window.innerWidth + 1 &&
				headerBand && getComputedStyle(headerBand).flexDirection === 'column' &&
				wideDetail && getComputedStyle(wideDetail).display === 'none'
			),
			btnH: btnR ? btnR.height : 0,
			selH: selR ? selR.height : 0,
			flexDir: headerBand ? getComputedStyle(headerBand).flexDirection : '',
			wideDisplay: wideDetail ? getComputedStyle(wideDetail).display : '',
		});
	})()`)
	if !strings.Contains(mobileServersDiag, `"ok":true`) {
		t.Fatalf("expected >=44px coarse-pointer touch targets and size-aware stacked narrow layout on 390x844 /servers turbobm: %s", mobileServersDiag)
	}
	saveShot("after-wave68-servers-turbobm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers turbobm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("nagamochi-kforest-section")
	saveShot("after-wave68-networking-nagamochi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking nagamochi")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("duval-cfl-section")
	saveShot("after-wave68-observability-duval-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability duval")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("fejer-open-section")
	saveShot("after-wave68-billing-fejer-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing fejer")

	cdp.assertZeroBrowserErrors(t)
}
