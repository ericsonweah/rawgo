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

func TestWave67GalilGiancarloTarjanVishkinInducedSAAndGaussChebyshev(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave67-admin@firstprinciplelab.test",
		"Wave 67 490-Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle 491-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave67-host-01", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 67 490-Milestone", "Galil-Giancarlo + Tarjan-Vishkin + SA-IS + Gauss-Chebyshev")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave67-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "SA-IS 490 Prod", Kind: "production", Domain: "sais490.wave67.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave67-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w67-cli")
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

	// 1. 488th Primitive CLI: Galil-Giancarlo (4/3)N (/servers + HostAgent RPC)
	outGGClean := runCLI("galilgiancarlo-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-488th-gg-v71")
	if !strings.Contains(outGGClean, `"CERTIFIED_GALIL_GIANCARLO_4N3_CLEAN"`) || !strings.Contains(outGGClean, `"host_agent_verified": true`) {
		t.Fatalf("unexpected galilgiancarlo-certify output: %s", outGGClean)
	}
	outGGWarn := runCLI("galilgiancarlo-leadrun-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "leadrun-warn-gg-488")
	if !strings.Contains(outGGWarn, `"WARN_GALIL_GIANCARLO_LEAD_RUN_NEAR_CAP"`) {
		t.Fatalf("unexpected galilgiancarlo-leadrun-drill output: %s", outGGWarn)
	}
	outGGBreach := runCLI("galilgiancarlo-tamper-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "tamper-gg-488")
	if !strings.Contains(outGGBreach, `"BREACH_GALIL_GIANCARLO_CRITICAL_TAMPER"`) {
		t.Fatalf("unexpected galilgiancarlo-tamper-drill output: %s", outGGBreach)
	}
	outGGList := runCLI("galilgiancarlo-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGGList, `"prod-488th-gg-v71"`) {
		t.Fatalf("unexpected galilgiancarlo-list output: %s", outGGList)
	}

	// 2. 489th Primitive CLI: Tarjan-Vishkin Open Ear (/networking + HostAgent RPC)
	outTVOpt := runCLI("tarjanvishkin-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-489th-ear-v71")
	if !strings.Contains(outTVOpt, `"CERTIFIED_TARJAN_VISHKIN_EAR_OPTIMAL"`) || !strings.Contains(outTVOpt, `"host_agent_verified": true`) {
		t.Fatalf("unexpected tarjanvishkin-certify output: %s", outTVOpt)
	}
	outTVWarn := runCLI("tarjanvishkin-stretch-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "stretch-warn-tv-489")
	if !strings.Contains(outTVWarn, `"WARN_TARJAN_VISHKIN_EAR_STRETCH_NEAR_CAP"`) {
		t.Fatalf("unexpected tarjanvishkin-stretch-drill output: %s", outTVWarn)
	}
	outTVBreach := runCLI("tarjanvishkin-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "cut-spof-tv-489")
	if !strings.Contains(outTVBreach, `"BREACH_TARJAN_VISHKIN_ARTICULATION_CUT"`) {
		t.Fatalf("unexpected tarjanvishkin-breach-drill output: %s", outTVBreach)
	}
	outTVList := runCLI("tarjanvishkin-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outTVList, `"prod-489th-ear-v71"`) {
		t.Fatalf("unexpected tarjanvishkin-list output: %s", outTVList)
	}

	// 3. 490th MILESTONE Primitive CLI: Nong-Zhang-Chan SA-IS (/observability)
	outISClean := runCLI("inducedsa-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-490th-sais-v71")
	if !strings.Contains(outISClean, `"CERTIFIED_INDUCED_SA_LMS_CLEAN"`) {
		t.Fatalf("unexpected inducedsa-scan output: %s", outISClean)
	}
	outISWarn := runCLI("inducedsa-lmstie-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "lmstie-warn-sais-490")
	if !strings.Contains(outISWarn, `"WARN_INDUCED_SA_LMS_TIE_NEAR_CAP"`) {
		t.Fatalf("unexpected inducedsa-lmstie-drill output: %s", outISWarn)
	}
	outISBreach := runCLI("inducedsa-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-sais-490")
	if !strings.Contains(outISBreach, `"BREACH_INDUCED_SA_ANOMALY_CAP"`) {
		t.Fatalf("unexpected inducedsa-storm-drill output: %s", outISBreach)
	}
	outISList := runCLI("inducedsa-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outISList, `"prod-490th-sais-v71"`) {
		t.Fatalf("unexpected inducedsa-list output: %s", outISList)
	}

	// 4. 491st Primitive CLI: Gauss-Chebyshev Quadrature (/billing)
	outGCOpt := runCLI("gausschebyshev-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-491st-chebyshev-v71")
	if !strings.Contains(outGCOpt, `"CERTIFIED_GAUSS_CHEBYSHEV_ARCSINE_OPTIMAL"`) {
		t.Fatalf("unexpected gausschebyshev-solve output: %s", outGCOpt)
	}
	outGCWarn := runCLI("gausschebyshev-surge-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "surge-warn-gc-491")
	if !strings.Contains(outGCWarn, `"WARN_GAUSS_CHEBYSHEV_ENDPOINT_NEAR_CAP"`) {
		t.Fatalf("unexpected gausschebyshev-surge-drill output: %s", outGCWarn)
	}
	outGCBreach := runCLI("gausschebyshev-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-gc-491")
	if !strings.Contains(outGCBreach, `"BREACH_GAUSS_CHEBYSHEV_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected gausschebyshev-breach-drill output: %s", outGCBreach)
	}
	outGCList := runCLI("gausschebyshev-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGCList, `"prod-491st-chebyshev-v71"`) {
		t.Fatalf("unexpected gausschebyshev-list output: %s", outGCList)
	}

	// Verify Schema v71 .rfdr Disaster Recovery Snapshot & Restore round-trip
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave67#490MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v71-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave67#490MilestoneDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGalilGiancarloProofs,
		domain.TableTarjanVishkinProofs,
		domain.TableInducedSAScans,
		domain.TableGaussChebyshevPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave67-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/galilgiancarlo-proofs/certify", strings.NewReader(`{"org_id":"`+org.OrgID+`","scanner_name":"deny","preset":"certified_galil_giancarlo_4n3_clean"}`))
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
		document.getElementById('login-email').value = 'wave67-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: 488th Galil-Giancarlo + `form-fields-automatically-fit-contents` & `fluid-scaling`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilgiancarlo-4n3-section")

	ggUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('galilgiancarlo-4n3-section');
		const inp = document.getElementById('gg-scanner-name');
		const origVal = inp ? inp.value : '';
		let autofitOK = false;
		if (inp) {
			inp.value = 'gg71';
			const wShort = inp.getBoundingClientRect().width;
			inp.value = 'galil-giancarlo-long-host-scanner-name-488th-v71';
			const wLong = inp.getBoundingClientRect().width;
			inp.value = origVal;
			autofitOK = wLong > wShort + 20 && wLong <= inp.parentElement.getBoundingClientRect().width + 1;
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GALIL_GIANCARLO_4N3_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_GALIL_GIANCARLO_LEAD_RUN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GALIL_GIANCARLO_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			fieldSizingDetected: document.body?.dataset.rfFieldSizing === 'content',
			fluidCqiDetected: document.body?.dataset.rfFluidCqi === 'cqi',
			autofitOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"fieldSizingDetected":true`,
		`"fluidCqiDetected":true`,
		`"autofitOK":true`,
	} {
		if !strings.Contains(ggUI, want) {
			t.Fatalf("missing %s in GalilGiancarlo UI check on /servers: %s", want, ggUI)
		}
	}
	saveShot("after-wave67-servers-galilgiancarlo-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers galilgiancarlo")

	// 2. /networking: 489th Tarjan-Vishkin Open Ear + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("tarjanvishkin-ear-section")
	tvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tarjanvishkin-ear-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TARJAN_VISHKIN_EAR_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_TARJAN_VISHKIN_EAR_STRETCH_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_TARJAN_VISHKIN_ARTICULATION_CUT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(tvUI, want) {
			t.Fatalf("missing %s in TarjanVishkin UI check on /networking: %s", want, tvUI)
		}
	}
	saveShot("after-wave67-networking-tarjanvishkin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking tarjanvishkin")

	// 3. /observability: 490th MILESTONE SA-IS Induced Sorting
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("inducedsa-490-section")
	isUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('inducedsa-490-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_INDUCED_SA_LMS_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_INDUCED_SA_LMS_TIE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_INDUCED_SA_ANOMALY_CAP'),
			has490Milestone: sec?.innerText.includes('490th Milestone'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has490Milestone":true`,
	} {
		if !strings.Contains(isUI, want) {
			t.Fatalf("missing %s in InducedSA UI check on /observability: %s", want, isUI)
		}
	}
	saveShot("after-wave67-observability-inducedsa-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability inducedsa")

	// 4. /billing: 491st Gauss-Chebyshev Spectral Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausschebyshev-arcsine-section")
	gcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gausschebyshev-arcsine-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_CHEBYSHEV_ARCSINE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_CHEBYSHEV_ENDPOINT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_CHEBYSHEV_BUDGET_EXCEEDED'),
			has491Badge: sec?.innerText.includes('491st'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has491Badge":true`,
	} {
		if !strings.Contains(gcUI, want) {
			t.Fatalf("missing %s in GaussChebyshev UI check on /billing: %s", want, gcUI)
		}
	}
	saveShot("after-wave67-billing-gausschebyshev-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gausschebyshev")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + zero overflow on auto-fit controls
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("galilgiancarlo-4n3-section")
	mobileServersDiag := cdp.evalString(t, `(() => {
		const btn = document.getElementById('gg-submit-btn');
		const sel = document.getElementById('gg-preset');
		const btnR = btn ? btn.getBoundingClientRect() : null;
		const selR = sel ? sel.getBoundingClientRect() : null;
		return JSON.stringify({
			ok: Boolean(
				btnR && btnR.height >= 43.5 &&
				selR && selR.height >= 43.5 &&
				selR.right <= window.innerWidth + 1
			),
			btnH: btnR ? btnR.height : 0,
			selH: selR ? selR.height : 0,
			selRight: selR ? selR.right : 0,
			innerW: window.innerWidth,
		});
	})()`)
	if !strings.Contains(mobileServersDiag, `"ok":true`) {
		t.Fatalf("expected >=44px coarse-pointer touch targets and bounded auto-fit select on 390x844 /servers galilgiancarlo: %s", mobileServersDiag)
	}
	saveShot("after-wave67-servers-galilgiancarlo-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers galilgiancarlo")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("tarjanvishkin-ear-section")
	saveShot("after-wave67-networking-tarjanvishkin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking tarjanvishkin")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("inducedsa-490-section")
	saveShot("after-wave67-observability-inducedsa-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability inducedsa")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausschebyshev-arcsine-section")
	saveShot("after-wave67-billing-gausschebyshev-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gausschebyshev")

	cdp.assertZeroBrowserErrors(t)
}
