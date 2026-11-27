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

func TestWave71BerryRavindranGusfieldKolpakovAndFloaterHormann(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave71-508@firstprinciplelab.test",
		"Wave 71 508-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 71 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave71-host-508", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 71 508 Primitives", "Berry-Ravindran (505th) + Gusfield (506th) + Kolpakov-Kucherov (507th) + Floater-Hormann (508th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave71-508-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 71 Prod", Kind: "production", Domain: "era508.wave71.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave71-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w71-cli")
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

	// 1. 505th Primitive CLI: Berry-Ravindran (1999) 2-Char Lookahead (/servers + HostAgent RPC)
	outBrClean := runCLI("berryravindran-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-505th-berryravindran-v75")
	if !strings.Contains(outBrClean, `"CERTIFIED_BERRYRAVINDRAN_2CHAR_CLEAN"`) || !strings.Contains(outBrClean, `"host_agent_verified": true`) || !strings.Contains(outBrClean, `"primitive_ordinal": 505`) {
		t.Fatalf("unexpected berryravindran-certify output: %s", outBrClean)
	}
	outBrWarn := runCLI("berryravindran-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-505th-berryravindran")
	if !strings.Contains(outBrWarn, `"WARN_BERRYRAVINDRAN_DRIFT"`) {
		t.Fatalf("unexpected berryravindran-warn-drill output: %s", outBrWarn)
	}
	outBrBreach := runCLI("berryravindran-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-505th-berryravindran")
	if !strings.Contains(outBrBreach, `"CRITICAL_BERRYRAVINDRAN_BREACH"`) {
		t.Fatalf("unexpected berryravindran-breach-drill output: %s", outBrBreach)
	}
	outBrList := runCLI("berryravindran-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBrList, `"prod-505th-berryravindran-v75"`) {
		t.Fatalf("unexpected berryravindran-list output: %s", outBrList)
	}

	// 2. 506th Primitive CLI: Gusfield (1990) n-1 Max-Flow All-Pairs Cut Tree (/networking + HostAgent RPC)
	outGfOpt := runCLI("gusfield-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-506th-gusfield-v75")
	if !strings.Contains(outGfOpt, `"CERTIFIED_GUSFIELD_CUTTREE_ALLPAIRS"`) || !strings.Contains(outGfOpt, `"host_agent_verified": true`) || !strings.Contains(outGfOpt, `"primitive_ordinal": 506`) || !strings.Contains(outGfOpt, `"all_tree_edges_cut_equivalent_ok": true`) {
		t.Fatalf("unexpected gusfield-certify output: %s", outGfOpt)
	}
	outGfWarn := runCLI("gusfield-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-506th-gusfield")
	if !strings.Contains(outGfWarn, `"WARN_GUSFIELD_PAIR_MARGIN"`) {
		t.Fatalf("unexpected gusfield-margin-drill output: %s", outGfWarn)
	}
	outGfChoke := runCLI("gusfield-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-506th-gusfield")
	if !strings.Contains(outGfChoke, `"CRITICAL_GUSFIELD_PAIR_BOTTLENECK"`) {
		t.Fatalf("unexpected gusfield-choke-drill output: %s", outGfChoke)
	}
	outGfList := runCLI("gusfield-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outGfList, `"prod-506th-gusfield-v75"`) {
		t.Fatalf("unexpected gusfield-list output: %s", outGfList)
	}

	// 3. 507th Primitive CLI: Kolpakov-Kucherov (1999) Maximal Runs (/observability)
	outKkClean := runCLI("kolpakov-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-507th-kolpakov-v75")
	if !strings.Contains(outKkClean, `"CERTIFIED_KOLPAKOV_RUNS_CLEAN"`) || !strings.Contains(outKkClean, `"primitive_ordinal": 507`) || !strings.Contains(outKkClean, `"run_theorem_rho_less_than_n_ok": true`) {
		t.Fatalf("unexpected kolpakov-scan output: %s", outKkClean)
	}
	outKkWarn := runCLI("kolpakov-fractional-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-507th-kolpakov")
	if !strings.Contains(outKkWarn, `"WARN_KOLPAKOV_FRACTIONAL_RUN"`) {
		t.Fatalf("unexpected kolpakov-fractional-drill output: %s", outKkWarn)
	}
	outKkStorm := runCLI("kolpakov-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-507th-kolpakov")
	if !strings.Contains(outKkStorm, `"CRITICAL_KOLPAKOV_RUN_STORM"`) {
		t.Fatalf("unexpected kolpakov-storm-drill output: %s", outKkStorm)
	}
	outKkList := runCLI("kolpakov-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outKkList, `"prod-507th-kolpakov-v75"`) {
		t.Fatalf("unexpected kolpakov-list output: %s", outKkList)
	}

	// 4. 508th Primitive CLI: Floater-Hormann (2007) Pole-Free Rational Tariffs (/billing)
	outFhOpt := runCLI("floaterhormann-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-508th-floaterhormann-v75")
	if !strings.Contains(outFhOpt, `"CERTIFIED_FLOATERHORMANN_POLEFREE_OPTIMAL"`) || !strings.Contains(outFhOpt, `"primitive_ordinal": 508`) || !strings.Contains(outFhOpt, `"guaranteed_pole_free_real_line_ok": true`) {
		t.Fatalf("unexpected floaterhormann-solve output: %s", outFhOpt)
	}
	outFhWarn := runCLI("floaterhormann-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-508th-floaterhormann")
	if !strings.Contains(outFhWarn, `"WARN_FLOATERHORMANN_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected floaterhormann-margin-drill output: %s", outFhWarn)
	}
	outFhOvercap := runCLI("floaterhormann-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-508th-floaterhormann")
	if !strings.Contains(outFhOvercap, `"CRITICAL_FLOATERHORMANN_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected floaterhormann-overcap-drill output: %s", outFhOvercap)
	}
	outFhList := runCLI("floaterhormann-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outFhList, `"prod-508th-floaterhormann-v75"`) {
		t.Fatalf("unexpected floaterhormann-list output: %s", outFhList)
	}

	// Verify Schema v75 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave71#508PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v75-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave71#508PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBerryRavindranProofs,
		domain.TableGusfieldProofs,
		domain.TableKolpakovKucherovScans,
		domain.TableFloaterHormannPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave71-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/floaterhormann-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"certified_floaterhormann_polefree_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `branded-select-styling` + `improve-text-layout-and-legibility`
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

	verifyWave71Section := func(secID, wantVerdict string, expectDesktopBaseSelect bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const sel = sec.querySelector('select.rf-w71-select');
			if (!sel) return JSON.stringify({ err: 'missing_select' });
			const lbl = sec.querySelector('label[for="' + sel.id + '"]');
			const heading = sec.querySelector('.rf-w71-heading');
			const copy = sec.querySelector('.rf-w71-pretty-copy');
			const selStyle = getComputedStyle(sel);
			const headStyle = heading ? getComputedStyle(heading) : null;
			const copyStyle = copy ? getComputedStyle(copy) : null;
			const bodyStyle = getComputedStyle(document.body);
			const selRect = sel.getBoundingClientRect();
			const parentRect = sel.parentElement.getBoundingClientRect();
			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				hasLabelAndName: Boolean(lbl) && Boolean(sel.getAttribute('name')),
				featureDetected: sel.dataset.baseSelectSupported === 'true' || sel.dataset.baseSelectSupported === 'false',
				appearance: selStyle.appearance,
				fitsParentWidth: selRect.width >= parentRect.width - 4 && selRect.width <= parentRect.width + 2,
				headingBalanceOK: headStyle?.textWrap === 'balance' || headStyle?.textWrapStyle === 'balance',
				copyPrettyOK: copyStyle?.textWrap === 'pretty' || copyStyle?.textWrapStyle === 'pretty',
				notGlobalBalance: bodyStyle.textWrap !== 'balance' && bodyStyle.textWrapStyle !== 'balance',
			});
		})()`)
		for _, want := range []string{
			`"hasVerdict":true`,
			`"hasLabelAndName":true`,
			`"featureDetected":true`,
			`"fitsParentWidth":true`,
			`"headingBalanceOK":true`,
			`"copyPrettyOK":true`,
			`"notGlobalBalance":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s failed Wave 71 check (%s): %s", secID, want, res)
			}
		}
		if expectDesktopBaseSelect {
			if !strings.Contains(res, `"appearance":"base-select"`) {
				t.Fatalf("expected desktop fine-pointer appearance:base-select on %s, got %s", secID, res)
			}
		} else {
			if strings.Contains(res, `"appearance":"base-select"`) {
				t.Fatalf("expected mobile coarse-pointer to preserve native OS picker (not base-select) on %s, got %s", secID, res)
			}
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave71-508@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("berryravindran-lookahead-section")
	verifyWave71Section("berryravindran-lookahead-section", "CRITICAL_BERRYRAVINDRAN_BREACH", true)
	saveShot("after-wave71-servers-berryravindran-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers berryravindran")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gusfield-cuttree-section")
	verifyWave71Section("gusfield-cuttree-section", "CRITICAL_GUSFIELD_PAIR_BOTTLENECK", true)
	saveShot("after-wave71-networking-gusfield-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking gusfield")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kolpakov-runs-section")
	verifyWave71Section("kolpakov-runs-section", "CRITICAL_KOLPAKOV_RUN_STORM", true)
	saveShot("after-wave71-observability-kolpakov-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability kolpakov")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("floaterhormann-rational-section")
	verifyWave71Section("floaterhormann-rational-section", "CRITICAL_FLOATERHORMANN_BUDGET_EXCEEDED", true)
	saveShot("after-wave71-billing-floaterhormann-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing floaterhormann")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("berryravindran-lookahead-section")
	verifyWave71Section("berryravindran-lookahead-section", "WARN_BERRYRAVINDRAN_DRIFT", false)
	saveShot("after-wave71-servers-berryravindran-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers berryravindran")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("gusfield-cuttree-section")
	verifyWave71Section("gusfield-cuttree-section", "WARN_GUSFIELD_PAIR_MARGIN", false)
	saveShot("after-wave71-networking-gusfield-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking gusfield")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kolpakov-runs-section")
	verifyWave71Section("kolpakov-runs-section", "WARN_KOLPAKOV_FRACTIONAL_RUN", false)
	saveShot("after-wave71-observability-kolpakov-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability kolpakov")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("floaterhormann-rational-section")
	verifyWave71Section("floaterhormann-rational-section", "WARN_FLOATERHORMANN_BUDGET_MARGIN", false)
	saveShot("after-wave71-billing-floaterhormann-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing floaterhormann")
}
