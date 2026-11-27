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

func TestWave94AllauzenRaffinotTardosMinCostStoyeGusfieldAndBrezinskiTheta600thMilestone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	drRestoreDir := filepath.Join(baseDir, "dr-restore-v98-600th")
	baseURL := "http://" + svc.Addr()

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave94@firstprinciplelab.test",
		"Wave 94 600th Milestone Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 94 600th Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave94-host-600", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: %+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 94 600th Milestone Project", "597..600 Historic 600-Primitive Milestone!")
	svcRec, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "w94-600th-svc",
		Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: svcRec.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 94 600th Prod", Kind: "production", Domain: "w94-600th.pilot.internal",
	})

	_, rawAPIToken, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave94-cli", domain.RoleAdmin, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w94-cli")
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

	// 1. 597th AllauzenRaffinot (Backward Oracle Matching) CLI drills
	if arWarn := runCLI("allauzenraffinot-warn-drill", "--name", "warn-597th-bom"); arWarn["verdict"] != "BOM_ADVISORY_WARN" {
		t.Fatalf("unexpected allauzenraffinot-warn-drill: %+v", arWarn)
	}
	if arBreach := runCLI("allauzenraffinot-breach-drill", "--name", "breach-597th-bom"); arBreach["verdict"] != "BOM_CRITICAL_BREACH" {
		t.Fatalf("unexpected allauzenraffinot-breach-drill: %+v", arBreach)
	}
	arPass := runCLI("allauzenraffinot-certify", "--name", "alpha-597th-bom")
	if arPass["verdict"] != "BOM_ORACLE_VERIFIED" || arPass["host_agent_verified"] != true || int(arPass["primitive_ordinal"].(float64)) != 597 {
		t.Fatalf("unexpected allauzenraffinot-certify: %+v", arPass)
	}
	if arList := runCLI("allauzenraffinot-list"); len(arList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 allauzenraffinot proofs, got %+v", arList)
	}

	// 2. 598th TardosMinCost (Tardos 1985 Strongly Polynomial Circulation) CLI drills
	if tmWarn := runCLI("tardosmincost-margin-drill", "--name", "warn-598th-tardos"); tmWarn["verdict"] != "TARDOS_TARIFF_WARN" {
		t.Fatalf("unexpected tardosmincost-margin-drill: %+v", tmWarn)
	}
	if tmChoke := runCLI("tardosmincost-choke-drill", "--name", "breach-598th-tardos"); tmChoke["verdict"] != "TARDOS_COST_BREACH" {
		t.Fatalf("unexpected tardosmincost-choke-drill: %+v", tmChoke)
	}
	tmPass := runCLI("tardosmincost-certify", "--name", "spine-598th-tardos")
	if tmPass["verdict"] != "TARDOS_STRONGLY_POLY_OPTIMAL" || tmPass["host_agent_verified"] != true || int(tmPass["primitive_ordinal"].(float64)) != 598 {
		t.Fatalf("unexpected tardosmincost-certify: %+v", tmPass)
	}
	if tmList := runCLI("tardosmincost-list"); len(tmList["proofs"].([]any)) != 3 {
		t.Fatalf("expected 3 tardosmincost proofs, got %+v", tmList)
	}

	// 3. 599th StoyeGusfield (Suffix-Tree BTR Seed & Left-Rotation) CLI drills
	if sgWarn := runCLI("stoyegusfield-drift-drill", "--name", "warn-599th-stoye"); sgWarn["verdict"] != "STOYE_GUSFIELD_TANDEM_WARN" {
		t.Fatalf("unexpected stoyegusfield-drift-drill: %+v", sgWarn)
	}
	if sgStorm := runCLI("stoyegusfield-storm-drill", "--name", "storm-599th-stoye"); sgStorm["verdict"] != "STOYE_GUSFIELD_STORM_BREACH" {
		t.Fatalf("unexpected stoyegusfield-storm-drill: %+v", sgStorm)
	}
	sgPass := runCLI("stoyegusfield-scan", "--name", "prod-599th-stoye")
	if sgPass["verdict"] != "STOYE_GUSFIELD_SQUARE_FREE" || int(sgPass["primitive_ordinal"].(float64)) != 599 {
		t.Fatalf("unexpected stoyegusfield-scan: %+v", sgPass)
	}
	if sgList := runCLI("stoyegusfield-list"); len(sgList["scans"].([]any)) != 3 {
		t.Fatalf("expected 3 stoyegusfield scans, got %+v", sgList)
	}

	// 4. 600th BrezinskiTheta (HISTORIC 600-PRIMITIVE MILESTONE!!) CLI drills
	if btWarn := runCLI("brezinskitheta-margin-drill", "--name", "warn-600th-theta"); btWarn["verdict"] != "BREZINSKI_THETA_DRIFT_WARN" {
		t.Fatalf("unexpected brezinskitheta-margin-drill: %+v", btWarn)
	}
	if btCap := runCLI("brezinskitheta-overcap-drill", "--name", "breach-600th-theta"); btCap["verdict"] != "BREZINSKI_THETA_BUDGET_BREACH" {
		t.Fatalf("unexpected brezinskitheta-overcap-drill: %+v", btCap)
	}
	btPass := runCLI("brezinskitheta-solve", "--name", "prod-600th-theta-milestone")
	if btPass["verdict"] != "BREZINSKI_THETA_600TH_EQUILIBRIUM" ||
		int(btPass["primitive_ordinal"].(float64)) != 600 ||
		btPass["milestone_600_reached"] != true ||
		btPass["milestone_banner"] != "RAWGO_600_STANDALONE_PRIMITIVES_MILESTONE" {
		t.Fatalf("unexpected brezinskitheta-solve (600th milestone): %+v", btPass)
	}
	if btList := runCLI("brezinskitheta-list"); len(btList["plans"].([]any)) != 3 {
		t.Fatalf("expected 3 brezinskitheta plans, got %+v", btList)
	}

	// 5. Schema v98 .rfdr Disaster-Recovery Export -> CLI `snapshot-rewrap` -> Clean Restore
	passV1 := "Wave94SchemaV98#600thKeyGen1!"
	passV2 := "Wave94SchemaV98#600thKeyGen2!"
	snapBytesV1, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, passV1)
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	snapPathV1 := filepath.Join(baseDir, "w94-v1.rfdr")
	snapPathV2 := filepath.Join(baseDir, "w94-v2.rfdr")
	if err := os.WriteFile(snapPathV1, snapBytesV1, 0o600); err != nil {
		t.Fatalf("write snapPathV1: %v", err)
	}
	rewrapOut, err := exec.CommandContext(ctx, cliBin,
		"snapshot-rewrap",
		"--in", snapPathV1,
		"--out", snapPathV2,
		"--old-passphrase", passV1,
		"--new-passphrase", passV2,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("CLI snapshot-rewrap failed: %v\n%s", err, string(rewrapOut))
	}
	var rewrapRep control.SnapshotRewrapReport
	if err := json.Unmarshal(rewrapOut, &rewrapRep); err != nil {
		t.Fatalf("unmarshal snapshot-rewrap report: %v\n%s", err, string(rewrapOut))
	}
	if !rewrapRep.InnerSHA256Preserved || rewrapRep.PreviousGeneration != 1 || rewrapRep.NewGeneration != 2 || rewrapRep.SchemaVersion != 98 {
		t.Fatalf("unexpected snapshot-rewrap report: %+v", rewrapRep)
	}
	snapBytesV2, err := os.ReadFile(snapPathV2)
	if err != nil {
		t.Fatalf("read snapPathV2: %v", err)
	}
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, drRestoreDir, snapBytesV2, passV2)
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot(v2): %v", err)
	}
	for _, tbl := range []string{
		domain.TableAllauzenRaffinotProofs,
		domain.TableTardosMinCostProofs,
		domain.TableStoyeGusfieldScans,
		domain.TableBrezinskiThetaPlans,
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
				const card = el.querySelector('.rf-w94-card') || el;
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

	verifyWave94Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		res := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });

			// 1. progress-ring: <progress class="rf-w94-progress-ring"> with empty textContent + sibling .rf-w94-ring-center[aria-hidden="true"]
			const prog = sec.querySelector('progress.rf-w94-progress-ring');
			const ringCenter = sec.querySelector('.rf-w94-ring-center[aria-hidden="true"]');
			const ringOK = Boolean(prog && ringCenter) &&
				prog.textContent.trim() === '' &&
				Boolean(prog.getAttribute('aria-label')) &&
				Boolean(prog.getAttribute('aria-valuetext')) &&
				Number(prog.getAttribute('value')) === 100 &&
				getComputedStyle(prog).appearance === 'none';

			// 2. search-hidden-content: .rf-w94-searchable-note has 0px outer border/padding (box styles on .rf-w94-searchable-inner) + beforematch syncs aria-expanded
			const card = sec.querySelector('.rf-w94-card[id]');
			const note = sec.querySelector('.rf-w94-searchable-note');
			const inner = note ? note.querySelector('.rf-w94-searchable-inner') : null;
			const toggleNoteBtn = card ? card.querySelector('button[command="--toggle-proof-note"][commandfor]') : null;
			let searchHiddenOK = false;
			if (note && inner && toggleNoteBtn) {
				const noteCS = getComputedStyle(note);
				const zeroOuterBox = noteCS.paddingTop === '0px' && noteCS.borderTopWidth === '0px';
				const initHidden = note.getAttribute('hidden') === 'until-found' || note.hasAttribute('hidden');
				note.removeAttribute('hidden');
				note.dispatchEvent(new Event('beforematch'));
				const expandedOnBeforeMatch = toggleNoteBtn.getAttribute('aria-expanded') === 'true';
				// Restore hidden="until-found" via custom command toggle
				toggleNoteBtn.click();
				const rehidden = note.hasAttribute('hidden') && toggleNoteBtn.getAttribute('aria-expanded') === 'false';
				searchHiddenOK = zeroOuterBox && initHidden && expandedOnBeforeMatch && rehidden;
			}

			// 3. custom-button-actions: --highlight-verdict & --toggle-proof-note toggle state and ARIA
			const highlightBtn = card ? card.querySelector('button[command="--highlight-verdict"][commandfor]') : null;
			let customActionOK = false;
			if (card && highlightBtn && toggleNoteBtn && note) {
				highlightBtn.click();
				const spotOn = card.classList.contains('is-spotlight-safe') && highlightBtn.getAttribute('aria-pressed') === 'true';
				highlightBtn.click();
				const spotOff = !card.classList.contains('is-spotlight-safe') && highlightBtn.getAttribute('aria-pressed') === 'false';
				toggleNoteBtn.click();
				const noteShown = !note.hasAttribute('hidden') && toggleNoteBtn.getAttribute('aria-expanded') === 'true';
				toggleNoteBtn.click();
				const noteHiddenAgain = note.hasAttribute('hidden') && toggleNoteBtn.getAttribute('aria-expanded') === 'false';
				customActionOK = spotOn && spotOff && noteShown && noteHiddenAgain;
			}

			// 4. light-dismiss-a-dialog: button[command="show-modal"][aria-haspopup="dialog"] opens <dialog closedby="any">
			const openDlgBtn = sec.querySelector('button[command="show-modal"][aria-haspopup="dialog"]');
			const dlg = sec.querySelector('dialog.rf-w94-dialog[closedby="any"]');
			let dialogOK = false;
			if (openDlgBtn && dlg) {
				openDlgBtn.click();
				const opened = dlg.open === true;
				dlg.close();
				const closed = dlg.open === false;
				dialogOK = opened && closed;
			}

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				ringOK,
				searchHiddenOK,
				customActionOK,
				dialogOK,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"ringOK":true`,
			`"searchHiddenOK":true`,
			`"customActionOK":true`,
			`"dialogOK":true`,
		} {
			if !strings.Contains(res, want) {
				t.Fatalf("section %s (desktop=%v) failed Wave 94 check (%s): %s", secID, isDesktop, want, res)
			}
		}
	}

	// Desktop 1440x900
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave94@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-allauzenraffinot-section", true)
	assertNoOverflowAndNoBackticks("servers-1440x900")
	verifyWave94Section("servers-allauzenraffinot-section", "BOM_ORACLE_VERIFIED", true)
	saveShot("after-wave94-servers-allauzenraffinot-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-tardosmincost-section", true)
	assertNoOverflowAndNoBackticks("networking-1440x900")
	verifyWave94Section("networking-tardosmincost-section", "TARDOS_STRONGLY_POLY_OPTIMAL", true)
	saveShot("after-wave94-networking-tardosmincost-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-stoyegusfield-section", true)
	assertNoOverflowAndNoBackticks("observability-1440x900")
	verifyWave94Section("observability-stoyegusfield-section", "STOYE_GUSFIELD_SQUARE_FREE", true)
	saveShot("after-wave94-observability-stoyegusfield-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-brezinskitheta-section", true)
	assertNoOverflowAndNoBackticks("billing-1440x900")
	verifyWave94Section("billing-brezinskitheta-section", "BREZINSKI_THETA_600TH_EQUILIBRIUM", true)
	saveShot("after-wave94-billing-brezinskitheta-600th-1440x900.png")

	// Mobile 390x844
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("servers-allauzenraffinot-section", false)
	assertNoOverflowAndNoBackticks("servers-390x844")
	verifyWave94Section("servers-allauzenraffinot-section", "BOM_ORACLE_VERIFIED", false)
	saveShot("after-wave94-servers-allauzenraffinot-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("networking-tardosmincost-section", false)
	assertNoOverflowAndNoBackticks("networking-390x844")
	verifyWave94Section("networking-tardosmincost-section", "TARDOS_STRONGLY_POLY_OPTIMAL", false)
	saveShot("after-wave94-networking-tardosmincost-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("observability-stoyegusfield-section", false)
	assertNoOverflowAndNoBackticks("observability-390x844")
	verifyWave94Section("observability-stoyegusfield-section", "STOYE_GUSFIELD_SQUARE_FREE", false)
	saveShot("after-wave94-observability-stoyegusfield-390x844.png")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("billing-brezinskitheta-section", false)
	assertNoOverflowAndNoBackticks("billing-390x844")
	verifyWave94Section("billing-brezinskitheta-section", "BREZINSKI_THETA_600TH_EQUILIBRIUM", false)
	saveShot("after-wave94-billing-brezinskitheta-600th-390x844.png")

	cdp.assertZeroBrowserErrors(t)
}
