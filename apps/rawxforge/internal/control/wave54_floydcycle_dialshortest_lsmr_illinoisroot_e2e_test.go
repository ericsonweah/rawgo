package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestWave54FloydCycleDialShortestLSMRAndIllinoisRoot(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave54-admin@firstprinciplelab.test",
		"Brent-Floyd, Dial Radix, Fong-Saunders LSMR & Illinois Architect",
		"FirstPrinciple#2026!",
		"First Principle 439-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "floyd-dial-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave54-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave54-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", adminTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// Materialize and deploy a live RawNode MVC service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave54-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave54-floyd-dial-api", "fpl/wave54-floyd-dial-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 54 FloydCycle, DialShortest, LSMR & IllinoisRoot", "439 Primitives: O(1) Cycle, Radix Buckets, Monotone LSMR & Illinois 1/2-Retention")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "floyd-dial-edge-service",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srvRec.ServerID,
		Name:             "BrentFloyd Dial Prod",
		Kind:             "production",
		Domain:           "wave54.floydcycle.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opInit, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	doneOp, wErr := svc.WaitForOperation(wctx, org.OrgID, opInit.OperationID)
	cancel()
	if wErr != nil || doneOp.State != domain.OpSucceeded {
		t.Fatalf("deployment failed: err=%v op=%+v", wErr, doneOp)
	}

	// =========================================================================
	// PILLAR 1: Brent-Floyd O(1)-Space Cycle Certifier (/servers + HostAgent)
	// =========================================================================
	fcBrkOut := runCLI("floydcycle-livelock-drill", "--org-id", org.OrgID, "--name", "livelock-9loop-fsm-v58")
	var fcBrk domain.FloydCycleProofRecord
	if err := json.Unmarshal([]byte(fcBrkOut), &fcBrk); err != nil {
		t.Fatalf("unmarshal floydcycle-livelock-drill: %v\n%s", err, fcBrkOut)
	}
	if fcBrk.Verdict != "VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH" || fcBrk.GateFloydCycleSafe || !fcBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH on HostAgent, got %+v", fcBrk)
	}

	fcWrnOut := runCLI("floydcycle-warmup-drill", "--org-id", org.OrgID, "--name", "warmup-mu7-fsm-v58")
	var fcWrn domain.FloydCycleProofRecord
	if err := json.Unmarshal([]byte(fcWrnOut), &fcWrn); err != nil {
		t.Fatalf("unmarshal floydcycle-warmup-drill: %v\n%s", err, fcWrnOut)
	}
	if fcWrn.Verdict != "WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP" || !fcWrn.GateFloydCycleSafe || !fcWrn.HostAgentVerified {
		t.Fatalf("expected WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP on HostAgent, got %+v", fcWrn)
	}

	fcOKOut := runCLI("floydcycle-certify", "--org-id", org.OrgID, "--name", "prod-16state-hb-v58")
	var fcOK domain.FloydCycleProofRecord
	if err := json.Unmarshal([]byte(fcOKOut), &fcOK); err != nil {
		t.Fatalf("unmarshal floydcycle-certify: %v\n%s", err, fcOKOut)
	}
	if fcOK.Verdict != "CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT" || !fcOK.GateFloydCycleSafe || !fcOK.HostAgentVerified || !fcOK.BrentFloydAgreementOK {
		t.Fatalf("expected CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT on HostAgent, got %+v", fcOK)
	}
	fcListOut := runCLI("floydcycle-list", "--org-id", org.OrgID)
	if !strings.Contains(fcListOut, fcOK.ProofID) || !strings.Contains(fcListOut, fcBrk.ProofID) {
		t.Fatalf("expected floydcycle-list to include proofs:\n%s", fcListOut)
	}

	// =========================================================================
	// PILLAR 2: Dial O(V + E + C) Modulo-Bucket Router (/networking + HostAgent)
	// =========================================================================
	dlBrkOut := runCLI("dialshortest-breach-drill", "--org-id", org.OrgID, "--name", "fibercut-27ms-dial-v58")
	var dlBrk domain.DialShortestProofRecord
	if err := json.Unmarshal([]byte(dlBrkOut), &dlBrk); err != nil {
		t.Fatalf("unmarshal dialshortest-breach-drill: %v\n%s", err, dlBrkOut)
	}
	if dlBrk.Verdict != "VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH" || dlBrk.GateDialSafe || !dlBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH on HostAgent, got %+v", dlBrk)
	}

	dlWrnOut := runCLI("dialshortest-horizon-drill", "--org-id", org.OrgID, "--name", "sweep-19ms-dial-v58")
	var dlWrn domain.DialShortestProofRecord
	if err := json.Unmarshal([]byte(dlWrnOut), &dlWrn); err != nil {
		t.Fatalf("unmarshal dialshortest-horizon-drill: %v\n%s", err, dlWrnOut)
	}
	if dlWrn.Verdict != "WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP" || !dlWrn.GateDialSafe || !dlWrn.HostAgentVerified {
		t.Fatalf("expected WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP on HostAgent, got %+v", dlWrn)
	}

	dlOKOut := runCLI("dialshortest-certify", "--org-id", org.OrgID, "--name", "prod-85bucket-dial-v58")
	var dlOK domain.DialShortestProofRecord
	if err := json.Unmarshal([]byte(dlOKOut), &dlOK); err != nil {
		t.Fatalf("unmarshal dialshortest-certify: %v\n%s", err, dlOKOut)
	}
	if dlOK.Verdict != "CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL" || !dlOK.GateDialSafe || !dlOK.HostAgentVerified || !dlOK.DijkstraAgreementOK {
		t.Fatalf("expected CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL on HostAgent, got %+v", dlOK)
	}
	dlListOut := runCLI("dialshortest-list", "--org-id", org.OrgID)
	if !strings.Contains(dlListOut, dlOK.ProofID) || !strings.Contains(dlListOut, dlBrk.ProofID) {
		t.Fatalf("expected dialshortest-list to include proofs:\n%s", dlListOut)
	}

	// =========================================================================
	// PILLAR 3: Fong-Saunders Golub-Kahan LSMR (/observability)
	// =========================================================================
	lmBrkOut := runCLI("lsmr-rankdef-drill", "--org-id", org.OrgID, "--name", "dupcol-rankdef-lsmr-v58")
	var lmBrk domain.LSMRScanRecord
	if err := json.Unmarshal([]byte(lmBrkOut), &lmBrk); err != nil {
		t.Fatalf("unmarshal lsmr-rankdef-drill: %v\n%s", err, lmBrkOut)
	}
	if lmBrk.Verdict != "VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION" || lmBrk.GateLSMRSafe {
		t.Fatalf("expected VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION, got %+v", lmBrk)
	}

	lmWrnOut := runCLI("lsmr-collinear-drill", "--org-id", org.OrgID, "--name", "collinear76-lsmr-v58")
	var lmWrn domain.LSMRScanRecord
	if err := json.Unmarshal([]byte(lmWrnOut), &lmWrn); err != nil {
		t.Fatalf("unmarshal lsmr-collinear-drill: %v\n%s", err, lmWrnOut)
	}
	if lmWrn.Verdict != "WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED" || !lmWrn.GateLSMRSafe {
		t.Fatalf("expected WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED, got %+v", lmWrn)
	}

	lmOKOut := runCLI("lsmr-scan", "--org-id", org.OrgID, "--name", "prod-10x6-lsmr-v58")
	var lmOK domain.LSMRScanRecord
	if err := json.Unmarshal([]byte(lmOKOut), &lmOK); err != nil {
		t.Fatalf("unmarshal lsmr-scan: %v\n%s", err, lmOKOut)
	}
	if lmOK.Verdict != "CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED" || !lmOK.GateLSMRSafe || !lmOK.MonotoneArNormVerified {
		t.Fatalf("expected CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED, got %+v", lmOK)
	}
	lmListOut := runCLI("lsmr-list", "--org-id", org.OrgID)
	if !strings.Contains(lmListOut, lmOK.ScanID) || !strings.Contains(lmListOut, lmBrk.ScanID) {
		t.Fatalf("expected lsmr-list to include scans:\n%s", lmListOut)
	}

	// =========================================================================
	// PILLAR 4: Dowell-Jarratt Illinois 1/2-Retention (/billing)
	// =========================================================================
	ilBrkOut := runCLI("illinoisroot-surge-drill", "--org-id", org.OrgID, "--name", "surge-718-illinois-v58")
	var ilBrk domain.IllinoisRootPlanRecord
	if err := json.Unmarshal([]byte(ilBrkOut), &ilBrk); err != nil {
		t.Fatalf("unmarshal illinoisroot-surge-drill: %v\n%s", err, ilBrkOut)
	}
	if ilBrk.Verdict != "VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH" || ilBrk.GateIllinoisSafe {
		t.Fatalf("expected VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH, got %+v", ilBrk)
	}

	ilWrnOut := runCLI("illinoisroot-convex-drill", "--org-id", org.OrgID, "--name", "convex-halving-ilr-v58")
	var ilWrn domain.IllinoisRootPlanRecord
	if err := json.Unmarshal([]byte(ilWrnOut), &ilWrn); err != nil {
		t.Fatalf("unmarshal illinoisroot-convex-drill: %v\n%s", err, ilWrnOut)
	}
	if ilWrn.Verdict != "WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP" || !ilWrn.GateIllinoisSafe {
		t.Fatalf("expected WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP, got %+v", ilWrn)
	}

	ilOKOut := runCLI("illinoisroot-solve", "--org-id", org.OrgID, "--name", "prod-4pool-illinois-v58")
	var ilOK domain.IllinoisRootPlanRecord
	if err := json.Unmarshal([]byte(ilOKOut), &ilOK); err != nil {
		t.Fatalf("unmarshal illinoisroot-solve: %v\n%s", err, ilOKOut)
	}
	if ilOK.Verdict != "CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL" || !ilOK.GateIllinoisSafe || !ilOK.AntiStagnationGainOK {
		t.Fatalf("expected CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL, got %+v", ilOK)
	}
	ilListOut := runCLI("illinoisroot-list", "--org-id", org.OrgID)
	if !strings.Contains(ilListOut, ilOK.PlanID) || !strings.Contains(ilListOut, ilBrk.PlanID) {
		t.Fatalf("expected illinoisroot-list to include plans:\n%s", ilListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V58 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave54#FloydCycleDialLSMRIllinois439!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave54-dr-restored"), snapBytes, "Wave54#FloydCycleDialLSMRIllinois439!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableFloydCycleProofs,
		domain.TableDialShortestProofs,
		domain.TableLSMRScans,
		domain.TableIllinoisRootPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 54 Migration v58 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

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
		document.getElementById('login-email').value = 'wave54-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: FloydCycle + custom-button-actions (command="--load-warmup" + aria-pressed sync) + form-factor-adaptation (>=24px targets)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("floydcycle-brent-section")
	fcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('floydcycle-brent-section');
		const warmBtn = sec?.querySelector('button[command="--load-warmup"]');
		const steadyBtn = sec?.querySelector('button[command="--load-steady"]');
		warmBtn?.click();
		const customCmdOK = document.getElementById('flc-preset')?.value === 'long_transient_warmup_orbit_near_cap_warn' &&
			warmBtn?.getAttribute('aria-pressed') === 'true' &&
			steadyBtn?.getAttribute('aria-pressed') === 'false';
		steadyBtn?.click();
		const targetSizeOK = Boolean(steadyBtn && steadyBtn.getBoundingClientRect().height >= 24 && steadyBtn.getBoundingClientRect().width >= 24);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT'),
			hasWarn: sec?.innerText.includes('WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			customCmdOK,
			targetSizeOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"customCmdOK":true`,
		`"targetSizeOK":true`,
	} {
		if !strings.Contains(fcUI, want) {
			t.Fatalf("missing %s in FloydCycle UI check on /servers: %s", want, fcUI)
		}
	}
	saveShot("after-wave54-servers-floydcycle-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers floydcycle")

	// 2. /networking: DialShortest + light-dismiss-a-dialog (closedby="any" + showModal() + close) + slider + tablist
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dialshortest-bucket-section")
	dlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dialshortest-bucket-section');
		const openBtn = sec?.querySelector('button[commandfor="dial-radix-dlg"][command="show-modal"]');
		const dlg = document.getElementById('dial-radix-dlg');
		const closeBtn = dlg?.querySelector('button[commandfor="dial-radix-dlg"][command="close"]');
		const closedByAttrOK = dlg?.getAttribute('closedby') === 'any' && openBtn?.getAttribute('aria-haspopup') === 'dialog';
		openBtn?.click();
		const modalOpenOK = Boolean(dlg?.open);
		closeBtn?.click();
		const modalClosedOK = Boolean(dlg && !dlg.open);
		const slider = document.getElementById('dlb-lat-slider');
		if (slider) {
			slider.value = '26';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="dlb-lat-slider"]')?.textContent === '26ms';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			closedByAttrOK,
			modalOpenOK,
			modalClosedOK,
			sliderOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"closedByAttrOK":true`,
		`"modalOpenOK":true`,
		`"modalClosedOK":true`,
		`"sliderOK":true`,
	} {
		if !strings.Contains(dlUI, want) {
			t.Fatalf("missing %s in DialShortest UI check on /networking: %s", want, dlUI)
		}
	}
	time.Sleep(300 * time.Millisecond)
	saveShot("after-wave54-networking-dialshortest-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking dialshortest")

	// 3. /observability: LSMR + custom-button-actions (command="--highlight-damped") + sortable table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("lsmr-fong-section")
	lmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('lsmr-fong-section');
		const hlBtn = document.getElementById('lsmr-hl-btn');
		const wrap = document.getElementById('lsmr-table-wrap-0');
		hlBtn?.click();
		const hlOnOK = Boolean(wrap?.classList.contains('is-damped-highlighted') && hlBtn?.getAttribute('aria-pressed') === 'true');
		hlBtn?.click();
		const hlOffOK = Boolean(wrap && !wrap.classList.contains('is-damped-highlighted') && hlBtn?.getAttribute('aria-pressed') === 'false');
		const tbl = document.getElementById('lsmr-table-0');
		const colBtn = tbl?.querySelector('thead th[data-sort-label="Column Norm"] button[command="--sort"]');
		colBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED'),
			hasBreach: sec?.innerText.includes('VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION'),
			hlOnOK,
			hlOffOK,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hlOnOK":true`,
		`"hlOffOK":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(lmUI, want) {
			t.Fatalf("missing %s in LSMR UI check on /observability: %s", want, lmUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave54-observability-lsmr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability lsmr")

	// 4. /billing: IllinoisRoot + search-hidden-content (hidden="until-found" with zero padding/border on host + beforematch aria-expanded sync)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("illinoisroot-jarratt-section")
	ilUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('illinoisroot-jarratt-section');
		const host = document.getElementById('ilr-proof-panel-0');
		const btn = document.getElementById('ilr-proof-btn-0');
		let searchHiddenOK = false;
		if (host && btn) {
			const cs = getComputedStyle(host);
			// Verify no border or padding on the [hidden="until-found"] host itself
			const hostCleanOK = cs.paddingTop === '0px' && cs.borderTopWidth === '0px' && host.getAttribute('hidden') === 'until-found';
			// Simulate find-in-page beforematch event and verify aria-expanded sync
			host.dispatchEvent(new Event('beforematch', { bubbles: true }));
			const beforeMatchSynced = btn.getAttribute('aria-expanded') === 'true';
			// Restore hidden="until-found" for clean screenshot
			host.setAttribute('hidden', 'until-found');
			btn.setAttribute('aria-expanded', 'false');
			searchHiddenOK = hostCleanOK && beforeMatchSynced;
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH'),
			searchHiddenOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"searchHiddenOK":true`,
	} {
		if !strings.Contains(ilUI, want) {
			t.Fatalf("missing %s in IllinoisRoot UI check on /billing: %s", want, ilUI)
		}
	}
	saveShot("after-wave54-billing-illinoisroot-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing illinoisroot")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + @container stacked LSMR table + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("floydcycle-brent-section")
	coarseTargetOK := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#floydcycle-brent-section button[command="--load-steady"]');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if coarseTargetOK != "true" {
		t.Fatalf("expected >=44px touch target under mobile coarse pointer on /servers floydcycle")
	}
	saveShot("after-wave54-servers-floydcycle-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers floydcycle")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dialshortest-bucket-section")
	saveShot("after-wave54-networking-dialshortest-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking dialshortest")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("lsmr-fong-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#lsmr-fong-section table.rf-w54-table-lsmr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Fong-Saunders LSMR table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave54-observability-lsmr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability lsmr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("illinoisroot-jarratt-section")
	saveShot("after-wave54-billing-illinoisroot-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing illinoisroot")

	cdp.assertZeroBrowserErrors(t)
}
