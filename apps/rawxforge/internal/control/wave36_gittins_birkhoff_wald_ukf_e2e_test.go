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

func TestWave36GittinsBirkhoffWaldAndKalmanUKF(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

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

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave36-admin@firstprinciplelab.test",
		"Gittins, Birkhoff, Wald & UKF Architect",
		"FirstPrinciple#2026!",
		"First Principle Bandit & Crossbar Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "gittins-birkhoff-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave36-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave36-cli")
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
	repoDir := filepath.Join(baseDir, "wave36-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave36-gittins-birkhoff-api", "fpl/wave36-gittins-birkhoff-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 36 Gittins, Birkhoff, Wald & UKF", "Restless Bandits, Crossbar Decomposition, Sequential SPRT & Sigma-Point UKF")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "gittins-birkhoff-edge-service",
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
		Name:             "Bandit Crossbar Production",
		Kind:             "production",
		Domain:           "wave36.bandit.local",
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
	// PILLAR 1: Gittins Index & Whittle Restless Bandit (/deployments + HostAgent)
	// =========================================================================
	gtBrkOut := runCLI("gittins-starvation-drill", "--org-id", org.OrgID, "--name", "starved-1runner-git-v40")
	var gtBrk domain.GittinsIndexScheduleRecord
	if err := json.Unmarshal([]byte(gtBrkOut), &gtBrk); err != nil {
		t.Fatalf("unmarshal gittins-starvation-drill: %v\n%s", err, gtBrkOut)
	}
	if gtBrk.Verdict != "VIOLATED_RESTLESS_BANDIT_STARVATION_BREACH" || gtBrk.GateOptimal || !gtBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_RESTLESS_BANDIT_STARVATION_BREACH on HostAgent, got %+v", gtBrk)
	}

	gtWrnOut := runCLI("gittins-contention-drill", "--org-id", org.OrgID, "--name", "contention-drift-git-v40")
	var gtWrn domain.GittinsIndexScheduleRecord
	if err := json.Unmarshal([]byte(gtWrnOut), &gtWrn); err != nil {
		t.Fatalf("unmarshal gittins-contention-drill: %v\n%s", err, gtWrnOut)
	}
	if gtWrn.Verdict != "WARN_WHITTLE_SUBSIDY_CONGESTION_NEAR_FLOOR" || !gtWrn.GateOptimal || !gtWrn.HostAgentVerified {
		t.Fatalf("expected WARN_WHITTLE_SUBSIDY_CONGESTION_NEAR_FLOOR on HostAgent, got %+v", gtWrn)
	}

	gtOKOut := runCLI("gittins-schedule", "--org-id", org.OrgID, "--name", "prod-bayes-canary-git-v40")
	var gtOK domain.GittinsIndexScheduleRecord
	if err := json.Unmarshal([]byte(gtOKOut), &gtOK); err != nil {
		t.Fatalf("unmarshal gittins-schedule: %v\n%s", err, gtOKOut)
	}
	if gtOK.Verdict != "CERTIFIED_GITTINS_BAYES_OPTIMAL_INDEX" || !gtOK.GateOptimal || !gtOK.HostAgentVerified || !gtOK.WhittleIndexableVerified {
		t.Fatalf("expected CERTIFIED_GITTINS_BAYES_OPTIMAL_INDEX on HostAgent, got %+v", gtOK)
	}
	gtListOut := runCLI("gittins-list", "--org-id", org.OrgID)
	if !strings.Contains(gtListOut, gtOK.ScheduleID) || !strings.Contains(gtListOut, gtBrk.ScheduleID) {
		t.Fatalf("expected gittins-list to include schedules:\n%s", gtListOut)
	}

	// =========================================================================
	// PILLAR 2: Birkhoff-von Neumann Switch Scheduler (/networking + HostAgent)
	// =========================================================================
	bvBrkOut := runCLI("birkhoff-incast-drill", "--org-id", org.OrgID, "--name", "incast-134gbps-bvn-v40")
	var bvBrk domain.BirkhoffSwitchProofRecord
	if err := json.Unmarshal([]byte(bvBrkOut), &bvBrk); err != nil {
		t.Fatalf("unmarshal birkhoff-incast-drill: %v\n%s", err, bvBrkOut)
	}
	if bvBrk.Verdict != "VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH" || bvBrk.GateConflictFree || !bvBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH on HostAgent, got %+v", bvBrk)
	}

	bvWrnOut := runCLI("birkhoff-guard-drill", "--org-id", org.OrgID, "--name", "dense-guard-bvn-v40")
	var bvWrn domain.BirkhoffSwitchProofRecord
	if err := json.Unmarshal([]byte(bvWrnOut), &bvWrn); err != nil {
		t.Fatalf("unmarshal birkhoff-guard-drill: %v\n%s", err, bvWrnOut)
	}
	if bvWrn.Verdict != "WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP" || !bvWrn.GateConflictFree || !bvWrn.HostAgentVerified {
		t.Fatalf("expected WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP on HostAgent, got %+v", bvWrn)
	}

	bvOKOut := runCLI("birkhoff-decompose", "--org-id", org.OrgID, "--name", "prod-clos-4x4-bvn-v40")
	var bvOK domain.BirkhoffSwitchProofRecord
	if err := json.Unmarshal([]byte(bvOKOut), &bvOK); err != nil {
		t.Fatalf("unmarshal birkhoff-decompose: %v\n%s", err, bvOKOut)
	}
	if bvOK.Verdict != "CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT" || !bvOK.GateConflictFree || !bvOK.HostAgentVerified || !bvOK.ConflictFreeExactVerified {
		t.Fatalf("expected CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT on HostAgent, got %+v", bvOK)
	}
	bvListOut := runCLI("birkhoff-list", "--org-id", org.OrgID)
	if !strings.Contains(bvListOut, bvOK.ProofID) || !strings.Contains(bvListOut, bvBrk.ProofID) {
		t.Fatalf("expected birkhoff-list to include proofs:\n%s", bvListOut)
	}

	// =========================================================================
	// PILLAR 3: Wald Sequential Probability Ratio Test (/observability)
	// =========================================================================
	wlBrkOut := runCLI("wald-halt-drill", "--org-id", org.OrgID, "--name", "surge-7pct-halt-wld-v40")
	var wlBrk domain.WaldSequentialGateRecord
	if err := json.Unmarshal([]byte(wlBrkOut), &wlBrk); err != nil {
		t.Fatalf("unmarshal wald-halt-drill: %v\n%s", err, wlBrkOut)
	}
	if wlBrk.Verdict != "VIOLATED_WALD_SPRT_DEGRADATION_HALT" || wlBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_WALD_SPRT_DEGRADATION_HALT, got %+v", wlBrk)
	}

	wlDrfOut := runCLI("wald-drift-drill", "--org-id", org.OrgID, "--name", "borderline-band-wld-v40")
	var wlDrf domain.WaldSequentialGateRecord
	if err := json.Unmarshal([]byte(wlDrfOut), &wlDrf); err != nil {
		t.Fatalf("unmarshal wald-drift-drill: %v\n%s", err, wlDrfOut)
	}
	if wlDrf.Verdict != "WARN_INCONCLUSIVE_CONTINUATION_REGION_DRIFT" || !wlDrf.GateHealthy {
		t.Fatalf("expected WARN_INCONCLUSIVE_CONTINUATION_REGION_DRIFT, got %+v", wlDrf)
	}

	wlOKOut := runCLI("wald-evaluate", "--org-id", org.OrgID, "--name", "prod-early-accept-wld-v40")
	var wlOK domain.WaldSequentialGateRecord
	if err := json.Unmarshal([]byte(wlOKOut), &wlOK); err != nil {
		t.Fatalf("unmarshal wald-evaluate: %v\n%s", err, wlOKOut)
	}
	if wlOK.Verdict != "CERTIFIED_WALD_SPRT_CANARY_PROMOTED" || !wlOK.GateHealthy || !wlOK.WaldThresholdsVerified {
		t.Fatalf("expected CERTIFIED_WALD_SPRT_CANARY_PROMOTED, got %+v", wlOK)
	}
	wlListOut := runCLI("wald-list", "--org-id", org.OrgID)
	if !strings.Contains(wlListOut, wlOK.GateID) || !strings.Contains(wlListOut, wlBrk.GateID) {
		t.Fatalf("expected wald-list to include gates:\n%s", wlListOut)
	}

	// =========================================================================
	// PILLAR 4: Unscented Kalman Filter Sigma-Point Spend Estimator (/billing)
	// =========================================================================
	ukBrkOut := runCLI("ukf-breach-drill", "--org-id", org.OrgID, "--name", "runaway-egress-ukf-v40")
	var ukBrk domain.KalmanUKFPlanRecord
	if err := json.Unmarshal([]byte(ukBrkOut), &ukBrk); err != nil {
		t.Fatalf("unmarshal ukf-breach-drill: %v\n%s", err, ukBrkOut)
	}
	if ukBrk.Verdict != "VIOLATED_UKF_POSTERIOR_CEILING_OR_DIVERGENCE" || ukBrk.GateSolvent {
		t.Fatalf("expected VIOLATED_UKF_POSTERIOR_CEILING_OR_DIVERGENCE, got %+v", ukBrk)
	}

	ukWrnOut := runCLI("ukf-knee-drill", "--org-id", org.OrgID, "--name", "convex-knee-ukf-v40")
	var ukWrn domain.KalmanUKFPlanRecord
	if err := json.Unmarshal([]byte(ukWrnOut), &ukWrn); err != nil {
		t.Fatalf("unmarshal ukf-knee-drill: %v\n%s", err, ukWrnOut)
	}
	if ukWrn.Verdict != "WARN_NONLINEAR_CURVATURE_SPEND_NEAR_CAP" || !ukWrn.GateSolvent {
		t.Fatalf("expected WARN_NONLINEAR_CURVATURE_SPEND_NEAR_CAP, got %+v", ukWrn)
	}

	ukOKOut := runCLI("ukf-estimate", "--org-id", org.OrgID, "--name", "prod-7sigma-ukf-v40")
	var ukOK domain.KalmanUKFPlanRecord
	if err := json.Unmarshal([]byte(ukOKOut), &ukOK); err != nil {
		t.Fatalf("unmarshal ukf-estimate: %v\n%s", err, ukOKOut)
	}
	if ukOK.Verdict != "CERTIFIED_UKF_SIGMA_POSTERIOR_SOLVENT" || !ukOK.GateSolvent || !ukOK.CovarianceSPDVerified {
		t.Fatalf("expected CERTIFIED_UKF_SIGMA_POSTERIOR_SOLVENT, got %+v", ukOK)
	}
	ukListOut := runCLI("ukf-list", "--org-id", org.OrgID)
	if !strings.Contains(ukListOut, ukOK.PlanID) || !strings.Contains(ukListOut, ukBrk.PlanID) {
		t.Fatalf("expected ukf-list to include plans:\n%s", ukListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V40 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave36#GittinsBirkhoffWaldUKF!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave36-dr-restored"), snapBytes, "Wave36#GittinsBirkhoffWaldUKF!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableGittinsIndexSchedules,
		domain.TableBirkhoffVonProofs,
		domain.TableWaldSequentialGates,
		domain.TableKalmanUKFPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 36 Migration v40 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// =========================================================================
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
		document.getElementById('login-email').value = 'wave36-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: GittinsIndex + progress-ring + progress bars + closed details + copy-button
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("gittinsindex-bandit-section")
	gtUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gittinsindex-bandit-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GITTINS_BAYES_OPTIMAL_INDEX'),
			hasWarn: sec?.innerText.includes('WARN_WHITTLE_SUBSIDY_CONGESTION_NEAR_FLOOR'),
			hasBreach: sec?.innerText.includes('VIOLATED_RESTLESS_BANDIT_STARVATION_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			barsOK,
			closedByDefault,
			noHeadingInSummary,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
		`"noHeadingInSummary":true`,
	} {
		if !strings.Contains(gtUI, want) {
			t.Fatalf("missing %s in GittinsIndex UI check on /deployments: %s", want, gtUI)
		}
	}
	saveShot("after-wave36-deployments-gittinsindex-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments gittinsindex")

	// 2. /networking: BirkhoffVon + progress-ring + tabs + hidden="until-found" + copy-button
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("birkhoffvon-switch-section")
	bvUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('birkhoffvon-switch-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const tab0 = document.getElementById('bvn-tab-perm-0');
		const tab1 = document.getElementById('bvn-tab-ds-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BIRKHOFF_CONFLICT_FREE_EXACT'),
			hasWarn: sec?.innerText.includes('WARN_RECONFIG_GUARD_OVERHEAD_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_PORT_OVERSUBSCRIPTION_CAPACITY_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(bvUI, want) {
			t.Fatalf("missing %s in BirkhoffVon UI check on /networking: %s", want, bvUI)
		}
	}
	saveShot("after-wave36-networking-birkhoffvon-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking birkhoffvon")

	// 3. /observability: WaldSequential + toggletip + sortable-table (--sort + aria-sort + role="status" + moveBefore)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("waldsequential-sprt-section")
	wlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('waldsequential-sprt-section');
		const tipBtn = sec?.querySelector('button[interestfor="wld-tip"][popovertarget="wld-tip"]');
		const tipPop = document.getElementById('wld-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('wld-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('wld-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const llrBtn = tbl?.querySelector('thead th[data-sort-label="Wald LLR"] button[command="--sort"]');
		llrBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_WALD_SPRT_CANARY_PROMOTED'),
			hasDrift: sec?.innerText.includes('WARN_INCONCLUSIVE_CONTINUATION_REGION_DRIFT'),
			hasHalt: sec?.innerText.includes('VIOLATED_WALD_SPRT_DEGRADATION_HALT'),
			actionShow,
			roleTooltip,
			noTableLive,
			initOneSorted,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
			statusRole: statusEl?.getAttribute('role') || '',
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasDrift":true`,
		`"hasHalt":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":8`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(wlUI, want) {
			t.Fatalf("missing %s in WaldSequential UI check on /observability: %s", want, wlUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('wld-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('wld-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Wald LLR',
			announced: statusTxt.includes('Sorted by Wald LLR'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement, got %s", afterSortCheck)
	}
	saveShot("after-wave36-observability-waldsequential-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability waldsequential")

	// 4. /billing: KalmanUKF + progress-ring + progress + details + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("kalmanukf-estimator-section")
	ukUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kalmanukf-estimator-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 9 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_UKF_SIGMA_POSTERIOR_SOLVENT'),
			hasWarn: sec?.innerText.includes('WARN_NONLINEAR_CURVATURE_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_UKF_POSTERIOR_CEILING_OR_DIVERGENCE'),
			ringsOK,
			barsOK,
			closedByDefault,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
	} {
		if !strings.Contains(ukUI, want) {
			t.Fatalf("missing %s in KalmanUKF UI check on /billing: %s", want, ukUI)
		}
	}
	saveShot("after-wave36-billing-kalmanukf-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing kalmanukf")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("gittinsindex-bandit-section")
	saveShot("after-wave36-deployments-gittinsindex-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments gittinsindex")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("birkhoffvon-switch-section")
	saveShot("after-wave36-networking-birkhoffvon-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking birkhoffvon")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("waldsequential-sprt-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#waldsequential-sprt-section table.rf-w36-table-wld');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Wald SPRT table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave36-observability-waldsequential-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability waldsequential")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("kalmanukf-estimator-section")
	saveShot("after-wave36-billing-kalmanukf-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing kalmanukf")

	cdp.assertZeroBrowserErrors(t)
}
