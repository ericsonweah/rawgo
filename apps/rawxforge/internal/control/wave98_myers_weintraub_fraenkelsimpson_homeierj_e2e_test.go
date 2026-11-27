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

func TestWave98MyersBitVectorWeintraubFraenkelSimpsonAndHomeierJSchemaV102(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v102-616th")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave98@firstprinciplelab.test",
		"Wave 98 Schema v102 Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 98 Schema v102 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave98-host-616", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 98 Project", "613..616 & SQLite Schema v102")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w98-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 98 Schema v102 Prod", Kind: "production", Domain: "w98.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave98-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w98-cli")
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

	// 1. 613th MyersBitVector CLI drills
	if mbWarn := runCLI("myersbitvector-warn-drill", "--name", "warn-613th-mbv"); mbWarn["verdict"] != "MYERS_BITVECTOR_ADVISORY_WARN" {
		t.Fatalf("unexpected myersbitvector-warn-drill: %+v", mbWarn)
	}
	if mbBreach := runCLI("myersbitvector-breach-drill", "--name", "breach-613th-mbv"); mbBreach["verdict"] != "MYERS_BITVECTOR_CRITICAL_BREACH" {
		t.Fatalf("unexpected myersbitvector-breach-drill: %+v", mbBreach)
	}
	mbPass := runCLI("myersbitvector-certify", "--name", "alpha-613th-mbv")
	if mbPass["verdict"] != "MYERS_BITVECTOR_VERIFIED" || mbPass["host_agent_verified"] != true || int(mbPass["primitive_ordinal"].(float64)) != 613 {
		t.Fatalf("unexpected myersbitvector-certify: %+v", mbPass)
	}
	if mbList := runCLI("myersbitvector-list"); len(mbList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 myersbitvector proofs, got %+v", mbList)
	}

	// 2. 614th WeintraubCycleCanceling CLI drills
	if wcWarn := runCLI("weintraubcyclecanceling-margin-drill", "--name", "warn-614th-wcc"); wcWarn["verdict"] != "WEINTRAUB_1974_TARIFF_WARN" {
		t.Fatalf("unexpected weintraubcyclecanceling-margin-drill: %+v", wcWarn)
	}
	if wcChoke := runCLI("weintraubcyclecanceling-choke-drill", "--name", "breach-614th-wcc"); wcChoke["verdict"] != "WEINTRAUB_1974_COST_BREACH" {
		t.Fatalf("unexpected weintraubcyclecanceling-choke-drill: %+v", wcChoke)
	}
	wcPass := runCLI("weintraubcyclecanceling-certify", "--name", "spine-614th-wcc")
	if wcPass["verdict"] != "WEINTRAUB_1974_OPTIMAL" || wcPass["host_agent_verified"] != true || int(wcPass["primitive_ordinal"].(float64)) != 614 {
		t.Fatalf("unexpected weintraubcyclecanceling-certify: %+v", wcPass)
	}
	if wcList := runCLI("weintraubcyclecanceling-list"); len(wcList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 weintraubcyclecanceling proofs, got %+v", wcList)
	}

	// 3. 615th FraenkelSimpson CLI drills
	if fsWarn := runCLI("fraenkelsimpson-drift-drill", "--name", "warn-615th-fsp"); fsWarn["verdict"] != "FRAENKEL_SIMPSON_1998_SQUARE_WARN" {
		t.Fatalf("unexpected fraenkelsimpson-drift-drill: %+v", fsWarn)
	}
	if fsStorm := runCLI("fraenkelsimpson-storm-drill", "--name", "storm-615th-fsp"); fsStorm["verdict"] != "FRAENKEL_SIMPSON_1998_STORM_BREACH" {
		t.Fatalf("unexpected fraenkelsimpson-storm-drill: %+v", fsStorm)
	}
	fsPass := runCLI("fraenkelsimpson-scan", "--name", "prod-615th-fsp")
	if fsPass["verdict"] != "FRAENKEL_SIMPSON_1998_SQUARE_FREE" || int(fsPass["primitive_ordinal"].(float64)) != 615 {
		t.Fatalf("unexpected fraenkelsimpson-scan: %+v", fsPass)
	}
	if fsList := runCLI("fraenkelsimpson-list"); len(fsList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 fraenkelsimpson scans, got %+v", fsList)
	}

	// 4. 616th HomeierJTrans CLI drills (SQLite Schema v102!)
	if hjWarn := runCLI("homeierjtrans-margin-drill", "--name", "warn-616th-hmj"); hjWarn["verdict"] != "HOMEIER_J_DRIFT_WARN" {
		t.Fatalf("unexpected homeierjtrans-margin-drill: %+v", hjWarn)
	}
	if hjCap := runCLI("homeierjtrans-overcap-drill", "--name", "breach-616th-hmj"); hjCap["verdict"] != "HOMEIER_J_BUDGET_BREACH" {
		t.Fatalf("unexpected homeierjtrans-overcap-drill: %+v", hjCap)
	}
	hjPass := runCLI("homeierjtrans-solve", "--name", "prod-616th-hmj")
	if hjPass["verdict"] != "HOMEIER_J_EQUILIBRIUM" || hjPass["schema_v102_ready"] != true || int(hjPass["primitive_ordinal"].(float64)) != 616 {
		t.Fatalf("unexpected homeierjtrans-solve: %+v", hjPass)
	}
	if hjList := runCLI("homeierjtrans-list"); len(hjList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 homeierjtrans plans, got %+v", hjList)
	}

	// 5. SQLite Schema v102 .rfdr Disaster-Recovery Export -> Rewrap -> Clean Restore!
	passV1 := "Wave98SchemaV102#616thKeyGen1!"
	passV2 := "Wave98SchemaV102#616thKeyGen2!"
	snapBytesV1, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passV1)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	snapBytesV2, rewrapRep, err := control.RewrapControlPlaneSnapshotPassphrase(snapBytesV1, passV1, passV2)
	if err != nil || !rewrapRep.InnerSHA256Preserved || rewrapRep.SchemaVersion != 102 {
		t.Fatalf("RewrapControlPlaneSnapshotPassphrase(SchemaVersion=102): %+v err=%v", rewrapRep, err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytesV2, passV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(v102): %v", err)
	}
	for _, tbl := range []string{
		domain.TableMyersBitVectorProofs,
		domain.TableWeintraubCycleProofs,
		domain.TableFraenkelSimpsonScans,
		domain.TableHomeierJTransPlans,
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
			if (`+func() string {
			if isDesktop {
				return "true"
			}
			return "false"
		}()+`) {
				el.scrollIntoView({ block: 'center', behavior: 'instant' });
			} else {
				const card = el.querySelector('.rf-w98-card') || el;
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

	verifyWave98Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. interest-triggered-tooltips: upfront role="tooltip" + aria-expanded="false", show on click, hidePopover()
			const tipBtn = sec.querySelector('button.rf-w98-toggletip-btn[interestfor][popovertarget]');
			const hint = tipBtn ? document.getElementById(tipBtn.getAttribute('interestfor')) : null;
			let tooltipStep1OK = false;
			if (tipBtn && hint && hint.getAttribute('role') === 'tooltip' && tipBtn.getAttribute('aria-expanded') === 'false' && tipBtn.getAttribute('popovertargetaction') === 'show') {
				tipBtn.click();
				tooltipStep1OK = hint.matches(':popover-open');
				hint.hidePopover();
			}

			// 2. light-dismiss-a-dialog: <dialog closedby="any"> opened via showModal() + Close button
			const dlgBtn = sec.querySelector('button.rf-w98-dialog-btn[data-w98-open-dialog]');
			const dlg = dlgBtn ? document.getElementById(dlgBtn.getAttribute('data-w98-open-dialog')) : null;
			let dialogOK = false;
			if (dlgBtn && dlg && dlg.getAttribute('closedby') === 'any') {
				dlgBtn.click();
				const openedModal = dlg.open === true && dlg.matches(':modal');
				const closeBtn = dlg.querySelector('button[type="submit"]');
				if (closeBtn) closeBtn.click();
				else dlg.close();
				const closedClean = dlg.open === false;
				dialogOK = openedModal && closedClean;
			}

			// 3. sortable-table: <button command="--w98-sort"> inside <th scope="col">, preserves existing <tr> nodes, updates single role="status"
			const table = sec.querySelector('table.rf-w98-sortable-table');
			const sortBtns = table ? [...table.querySelectorAll('thead th[scope="col"] > button[command="--w98-sort"]')] : [];
			const statusEl = table ? document.getElementById(table.getAttribute('data-status-id')) : null;
			let sortOK = false;
			if (table && sortBtns.length === 2 && statusEl) {
				const origRows = [...table.tBodies[0].rows];
				sortBtns[0].click();
				const th0 = sortBtns[0].closest('th');
				const ascOK = th0.getAttribute('aria-sort') === 'ascending' && statusEl.textContent.includes('ascending');
				const afterAsc = [...table.tBodies[0].rows];
				const sameIdentity = origRows.length === afterAsc.length && origRows.every((r) => afterAsc.includes(r));
				sortBtns[0].click();
				const descOK = th0.getAttribute('aria-sort') === 'descending' && statusEl.textContent.includes('descending');
				sortOK = ascOK && descOK && sameIdentity;
			}

			// 4. copy-button: command="--w98-copy", never disabled during feedback, external role="status" sibling
			const copyBtn = sec.querySelector('button.rf-w98-copy-btn[command="--w98-copy"]');
			const copyTip = copyBtn ? copyBtn.nextElementSibling : null;
			let copyStructuralOK = false;
			if (copyBtn && copyTip && copyTip.getAttribute('role') === 'status') {
				copyBtn.click();
				copyStructuralOK = copyBtn.disabled === false;
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				tooltipStep1OK,
				dialogOK,
				sortOK,
				copyStructuralOK,
			});
		})()`)

		time.Sleep(50 * time.Millisecond)
		postAsync := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			const tipBtn = sec ? sec.querySelector('button.rf-w98-toggletip-btn[interestfor]') : null;
			const copyBtn = sec ? sec.querySelector('button.rf-w98-copy-btn[command="--w98-copy"]') : null;
			const copyTip = copyBtn ? copyBtn.nextElementSibling : null;
			const tipClosedOK = Boolean(tipBtn && tipBtn.getAttribute('aria-expanded') === 'false');
			const copyFeedbackOK = Boolean(copyBtn && !copyBtn.disabled && (copyBtn.hasAttribute('data-copied') || copyBtn.hasAttribute('data-failed')) && copyTip && copyTip.textContent.trim().length > 0);
			return JSON.stringify({ tipClosedOK, copyFeedbackOK });
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"tooltipStep1OK":true`,
			`"dialogOK":true`,
			`"sortOK":true`,
			`"copyStructuralOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 98 check (%s): %s", secID, isDesktop, want, res)
			}
		}
		if !strings.Contains(postAsync, `"tipClosedOK":true`) || !strings.Contains(postAsync, `"copyFeedbackOK":true`) {
			t.Fatalf("section %s (desktop=%v) failed Wave 98 async check: %s", secID, isDesktop, postAsync)
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave98@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-myersbitvector-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave98Section("servers-myersbitvector-section", "MYERS_BITVECTOR_VERIFIED", true)
	saveShot("after-wave98-servers-myersbitvector-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-weintraubcyclecanceling-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave98Section("networking-weintraubcyclecanceling-section", "WEINTRAUB_1974_OPTIMAL", true)
	saveShot("after-wave98-networking-weintraubcyclecanceling-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-fraenkelsimpson-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave98Section("observability-fraenkelsimpson-section", "FRAENKEL_SIMPSON_1998_SQUARE_FREE", true)
	saveShot("after-wave98-observability-fraenkelsimpson-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-homeierjtrans-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave98Section("billing-homeierjtrans-section", "HOMEIER_J_EQUILIBRIUM", true)
	saveShot("after-wave98-billing-homeierjtrans-v102-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-myersbitvector-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave98Section("servers-myersbitvector-section", "MYERS_BITVECTOR_VERIFIED", false)
	saveShot("after-wave98-servers-myersbitvector-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-weintraubcyclecanceling-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave98Section("networking-weintraubcyclecanceling-section", "WEINTRAUB_1974_OPTIMAL", false)
	saveShot("after-wave98-networking-weintraubcyclecanceling-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-fraenkelsimpson-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave98Section("observability-fraenkelsimpson-section", "FRAENKEL_SIMPSON_1998_SQUARE_FREE", false)
	saveShot("after-wave98-observability-fraenkelsimpson-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-homeierjtrans-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave98Section("billing-homeierjtrans-section", "HOMEIER_J_EQUILIBRIUM", false)
	saveShot("after-wave98-billing-homeierjtrans-v102-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
