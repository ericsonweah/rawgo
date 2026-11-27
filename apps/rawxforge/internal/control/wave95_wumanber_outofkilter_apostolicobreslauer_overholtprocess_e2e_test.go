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

func TestWave95WuManberOutOfKilterApostolicoBreslauerAndOverholtProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v99-604th")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave95@firstprinciplelab.test",
		"Wave 95 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 95 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave95-host-604", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 95 Project", "601..604 Starting the Seventh Hundred!")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w95-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 95 Prod", Kind: "production", Domain: "w95.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave95-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w95-cli")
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

	// 1. 601st WuManber CLI drills
	if wmWarn := runCLI("wumanber-warn-drill", "--name", "warn-601st-wm"); wmWarn["verdict"] != "WU_MANBER_ADVISORY_WARN" {
		t.Fatalf("unexpected wumanber-warn-drill: %+v", wmWarn)
	}
	if wmBreach := runCLI("wumanber-breach-drill", "--name", "breach-601st-wm"); wmBreach["verdict"] != "WU_MANBER_CRITICAL_BREACH" {
		t.Fatalf("unexpected wumanber-breach-drill: %+v", wmBreach)
	}
	wmPass := runCLI("wumanber-certify", "--name", "alpha-601st-wm")
	if wmPass["verdict"] != "WU_MANBER_MULTI_VERIFIED" || wmPass["host_agent_verified"] != true || int(wmPass["primitive_ordinal"].(float64)) != 601 {
		t.Fatalf("unexpected wumanber-certify: %+v", wmPass)
	}
	if wmList := runCLI("wumanber-list"); len(wmList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 wumanber proofs, got %+v", wmList)
	}

	// 2. 602nd OutOfKilter CLI drills
	if ookWarn := runCLI("outofkilter-margin-drill", "--name", "warn-602nd-ook"); ookWarn["verdict"] != "OUT_OF_KILTER_TARIFF_WARN" {
		t.Fatalf("unexpected outofkilter-margin-drill: %+v", ookWarn)
	}
	if ookChoke := runCLI("outofkilter-choke-drill", "--name", "breach-602nd-ook"); ookChoke["verdict"] != "OUT_OF_KILTER_COST_BREACH" {
		t.Fatalf("unexpected outofkilter-choke-drill: %+v", ookChoke)
	}
	ookPass := runCLI("outofkilter-certify", "--name", "spine-602nd-ook")
	if ookPass["verdict"] != "OUT_OF_KILTER_OPTIMAL" || ookPass["host_agent_verified"] != true || int(ookPass["primitive_ordinal"].(float64)) != 602 {
		t.Fatalf("unexpected outofkilter-certify: %+v", ookPass)
	}
	if ookList := runCLI("outofkilter-list"); len(ookList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 outofkilter proofs, got %+v", ookList)
	}

	// 3. 603rd ApostolicoBreslauer CLI drills
	if abrWarn := runCLI("apostolicobreslauer-drift-drill", "--name", "warn-603rd-abr"); abrWarn["verdict"] != "APOSTOLICO_BRESLAUER_TANDEM_WARN" {
		t.Fatalf("unexpected apostolicobreslauer-drift-drill: %+v", abrWarn)
	}
	if abrStorm := runCLI("apostolicobreslauer-storm-drill", "--name", "storm-603rd-abr"); abrStorm["verdict"] != "APOSTOLICO_BRESLAUER_STORM_BREACH" {
		t.Fatalf("unexpected apostolicobreslauer-storm-drill: %+v", abrStorm)
	}
	abrPass := runCLI("apostolicobreslauer-scan", "--name", "prod-603rd-abr")
	if abrPass["verdict"] != "APOSTOLICO_BRESLAUER_SQUARE_FREE" || int(abrPass["primitive_ordinal"].(float64)) != 603 {
		t.Fatalf("unexpected apostolicobreslauer-scan: %+v", abrPass)
	}
	if abrList := runCLI("apostolicobreslauer-list"); len(abrList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 apostolicobreslauer scans, got %+v", abrList)
	}

	// 4. 604th OverholtProcess CLI drills
	if ovpWarn := runCLI("overholtprocess-margin-drill", "--name", "warn-604th-ovp"); ovpWarn["verdict"] != "OVERHOLT_V_DRIFT_WARN" {
		t.Fatalf("unexpected overholtprocess-margin-drill: %+v", ovpWarn)
	}
	if ovpCap := runCLI("overholtprocess-overcap-drill", "--name", "breach-604th-ovp"); ovpCap["verdict"] != "OVERHOLT_V_BUDGET_BREACH" {
		t.Fatalf("unexpected overholtprocess-overcap-drill: %+v", ovpCap)
	}
	ovpPass := runCLI("overholtprocess-solve", "--name", "prod-604th-ovp")
	if ovpPass["verdict"] != "OVERHOLT_V_EQUILIBRIUM" || int(ovpPass["primitive_ordinal"].(float64)) != 604 {
		t.Fatalf("unexpected overholtprocess-solve: %+v", ovpPass)
	}
	if ovpList := runCLI("overholtprocess-list"); len(ovpList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 overholtprocess plans, got %+v", ovpList)
	}

	// 5. Schema v99 .rfdr Disaster-Recovery Export -> Rewrap -> Clean Restore
	passV1 := "Wave95SchemaV99#604thKeyGen1!"
	passV2 := "Wave95SchemaV99#604thKeyGen2!"
	snapBytesV1, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passV1)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	snapBytesV2, rewrapRep, err := control.RewrapControlPlaneSnapshotPassphrase(snapBytesV1, passV1, passV2)
	if err != nil || !rewrapRep.InnerSHA256Preserved || rewrapRep.SchemaVersion != 99 {
		t.Fatalf("RewrapControlPlaneSnapshotPassphrase(v99): %+v err=%v", rewrapRep, err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytesV2, passV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(v99): %v", err)
	}
	for _, tbl := range []string{
		domain.TableWuManberProofs,
		domain.TableOutOfKilterProofs,
		domain.TableApostolicoBreslauerScans,
		domain.TableOverholtProcessPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %+v", tbl, repDR.TableRowCounts)
		}
	}

	// 6. Real Chrome Desktop (1440x900) & Mobile (390x844) UI + MWG Verification
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, derr := base64.StdEncoding.DecodeString(parsed.Data); derr == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	scrollSection := func(secID string, isDesktop bool) {
		t.Helper()
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+secID+`');
			if (!el) return 'missing';
			el.style.contentVisibility = 'visible';
			if (`+func() string {
			if isDesktop {
				return "true"
			}
			return "false"
		}()+`) {
				el.scrollIntoView({ block: 'center', behavior: 'instant' });
			} else {
				const card = el.querySelector('.rf-w95-card') || el;
				card.scrollIntoView({ block: 'center', behavior: 'instant' });
			}
			return 'ok';
		})()`)
		time.Sleep(120 * time.Millisecond)
	}

	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sw = document.documentElement.scrollWidth;
			const cw = document.documentElement.clientWidth;
			const bt = document.body.innerText.includes('\x60');
			return JSON.stringify({ overflow: sw > cw + 1, sw, cw, backticks: bt });
		})()`)
		if !strings.Contains(res, `"overflow":false`) || !strings.Contains(res, `"backticks":false`) {
			t.Fatalf("%s failed layout/backtick invariant: %s", label, res)
		}
	}

	verifyWave95Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. toolbar: role="toolbar" focusgroup="toolbar wrap" + role="group" + role="separator" + spotlight toggle & reset action
			const card = sec.querySelector('.rf-w95-card[id]');
			const bar = sec.querySelector('.rf-w95-toolbar[role="toolbar"][focusgroup="toolbar wrap"]');
			const groups = bar ? bar.querySelectorAll('[role="group"][aria-label]') : [];
			const sep = bar ? bar.querySelector('[role="separator"][aria-orientation="vertical"]') : null;
			const spotBtn = bar ? bar.querySelector('button[data-w95-action="spotlight"]') : null;
			const resetBtn = bar ? bar.querySelector('button[data-w95-action="reset-sort"]') : null;
			let toolbarOK = false;
			if (card && bar && groups.length === 2 && sep && spotBtn && resetBtn && !resetBtn.hasAttribute('aria-pressed')) {
				spotBtn.click();
				const on = card.classList.contains('is-w95-spotlight') && spotBtn.getAttribute('aria-pressed') === 'true';
				spotBtn.click();
				const off = !card.classList.contains('is-w95-spotlight') && spotBtn.getAttribute('aria-pressed') === 'false';
				toolbarOK = on && off;
			}

			// 2. tabs: focusgroup="tablist nomemory", no aria-controls on tabs, zero outer box on [role="tabpanel"], hidden="until-found"
			const tablist = sec.querySelector('.rf-w95-tablist[focusgroup="tablist nomemory"]');
			const tabs = tablist ? [...tablist.querySelectorAll(':scope > button')] : [];
			const panels = [...sec.querySelectorAll('.rf-w95-panel-stack > [role="tabpanel"]')];
			let tabsOK = false;
			if (tabs.length === 2 && panels.length === 2 && tabs.every(t => !t.hasAttribute('aria-controls'))) {
				const p1CS = getComputedStyle(panels[1]);
				const zeroOuterBox = p1CS.paddingTop === '0px' && p1CS.borderTopWidth === '0px';
				tabs[1].click();
				const switchedTo2 = tabs[1].getAttribute('aria-selected') === 'true' && !panels[1].hasAttribute('hidden') && panels[0].hasAttribute('hidden');
				tabs[0].click();
				const restoredTo1 = tabs[0].getAttribute('aria-selected') === 'true' && !panels[0].hasAttribute('hidden') && panels[1].hasAttribute('hidden');
				tabsOK = zeroOuterBox && switchedTo2 && restoredTo1;
			}

			// 3. sortable-table: role="region" tabindex="0" aria-labelledby -> caption, <th scope="col"><button command="--sort">, status announcement, row identity preserved
			const region = sec.querySelector('.rf-w95-table-region[role="region"][tabindex="0"]');
			const tbl = region ? region.querySelector('table.rf-w95-sortable-table') : null;
			const statusEl = tbl ? document.getElementById(tbl.dataset.statusId || '') : null;
			let sortableOK = false;
			if (region && tbl && statusEl && !tbl.hasAttribute('aria-live') && tbl.tBodies[0].rows.length >= 3) {
				const firstRowBefore = tbl.tBodies[0].rows[0];
				const sortBtns = tbl.tHead.querySelectorAll('button[command="--sort"]');
				if (sortBtns.length === 2) {
					sortBtns[1].click(); // sort numeric ascending
					const thNum = sortBtns[1].closest('th');
					const thTxt = sortBtns[0].closest('th');
					const onlyOneAriaSort = thNum.getAttribute('aria-sort') === 'ascending' && !thTxt.hasAttribute('aria-sort');
					const sameRowNodes = [...tbl.tBodies[0].rows].includes(firstRowBefore);
					const announced = statusEl.textContent.includes('Sorted by');
					resetBtn.click(); // restore original order via toolbar action
					sortableOK = onlyOneAriaSort && sameRowNodes && announced && thTxt.getAttribute('aria-sort') === 'ascending';
				}
			}

			// 4. copy-button: command="--copy" commandfor -> code, min 24x24px, never disabled, role="status" sibling tip
			const copyBtn = sec.querySelector('button.rf-w95-copy-btn[command="--copy"][commandfor]');
			const copyTip = copyBtn ? copyBtn.nextElementSibling : null;
			const copyTarget = copyBtn ? document.getElementById(copyBtn.getAttribute('commandfor') || '') : null;
			let copyOK = false;
			if (copyBtn && copyTip && copyTarget) {
				const rect = copyBtn.getBoundingClientRect();
				copyOK = rect.width >= 24 && rect.height >= 24 &&
					copyTip.getAttribute('role') === 'status' &&
					Boolean(copyBtn.getAttribute('aria-label')) &&
					!copyBtn.disabled;
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				toolbarOK,
				tabsOK,
				sortableOK,
				copyOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"toolbarOK":true`,
			`"tabsOK":true`,
			`"sortableOK":true`,
			`"copyOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 95 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave95@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-wumanber-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave95Section("servers-wumanber-section", "WU_MANBER_MULTI_VERIFIED", true)
	saveShot("after-wave95-servers-wumanber-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-outofkilter-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave95Section("networking-outofkilter-section", "OUT_OF_KILTER_OPTIMAL", true)
	saveShot("after-wave95-networking-outofkilter-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-apostolicobreslauer-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave95Section("observability-apostolicobreslauer-section", "APOSTOLICO_BRESLAUER_SQUARE_FREE", true)
	saveShot("after-wave95-observability-apostolicobreslauer-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-overholtprocess-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave95Section("billing-overholtprocess-section", "OVERHOLT_V_EQUILIBRIUM", true)
	saveShot("after-wave95-billing-overholtprocess-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-wumanber-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave95Section("servers-wumanber-section", "WU_MANBER_MULTI_VERIFIED", false)
	saveShot("after-wave95-servers-wumanber-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-outofkilter-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave95Section("networking-outofkilter-section", "OUT_OF_KILTER_OPTIMAL", false)
	saveShot("after-wave95-networking-outofkilter-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-apostolicobreslauer-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave95Section("observability-apostolicobreslauer-section", "APOSTOLICO_BRESLAUER_SQUARE_FREE", false)
	saveShot("after-wave95-observability-apostolicobreslauer-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-overholtprocess-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave95Section("billing-overholtprocess-section", "OVERHOLT_V_EQUILIBRIUM", false)
	saveShot("after-wave95-billing-overholtprocess-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
