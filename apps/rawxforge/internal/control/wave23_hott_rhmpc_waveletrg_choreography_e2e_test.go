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

func TestWave23HoTTRHMPCWaveletRGAndChoreography(t *testing.T) {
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
		"wave23-admin@firstprinciplelab.test",
		"HoTT, RHMPC, WaveletRG & MPST Architect",
		"FirstPrinciple#2026!",
		"First Principle Homotopy & Multiscale Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "rhmpc-mpst-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave23-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave23-cli")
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
	repoDir := filepath.Join(baseDir, "wave23-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave23-homotopy-api", "fpl/wave23-homotopy-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 23 HoTT, RHMPC, WaveletRG & Choreography", "Cubical Pushouts, Receding-Horizon MPC, Wavelet-RG Cascades & Multiparty Choreographies")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "homotopy-edge-service",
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
		Name:             "Homotopy Production",
		Kind:             "production",
		Domain:           "wave23.homotopy.local",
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
	// PILLAR 1: Homotopy Type Theory / Higher-Inductive Pushout Verifier (/projects)
	// =========================================================================
	hottHolOut := runCLI("hott-holonomy-drill",
		"--org-id", org.OrgID,
		"--name", "three-region-monodromy-drill",
	)
	var hottHol domain.HoTTPushoutProofRecord
	if err := json.Unmarshal([]byte(hottHolOut), &hottHol); err != nil {
		t.Fatalf("unmarshal hott-holonomy-drill: %v\n%s", err, hottHolOut)
	}
	if hottHol.Verdict != "BLOCKED_NON_TRIVIAL_PI1_HOLONOMY" || hottHol.TrivialPi1Holonomy || hottHol.GatePassed {
		t.Fatalf("expected BLOCKED_NON_TRIVIAL_PI1_HOLONOMY, got %+v", hottHol)
	}

	hottObsOut := runCLI("hott-obstruction-drill",
		"--org-id", org.OrgID,
		"--name", "port-protocol-2boundary-drill",
	)
	var hottObs domain.HoTTPushoutProofRecord
	if err := json.Unmarshal([]byte(hottObsOut), &hottObs); err != nil {
		t.Fatalf("unmarshal hott-obstruction-drill: %v\n%s", err, hottObsOut)
	}
	if hottObs.Verdict != "BLOCKED_HOMOTOPY_OBSTRUCTION_LOOP" || hottObs.KanSquareFillable || hottObs.GatePassed {
		t.Fatalf("expected BLOCKED_HOMOTOPY_OBSTRUCTION_LOOP, got %+v", hottObs)
	}

	hottOKOut := runCLI("hott-verify",
		"--org-id", org.OrgID,
		"--name", "prod-iad1-fra1-pushout-v27",
	)
	var hottOK domain.HoTTPushoutProofRecord
	if err := json.Unmarshal([]byte(hottOKOut), &hottOK); err != nil {
		t.Fatalf("unmarshal hott-verify OK: %v\n%s", err, hottOKOut)
	}
	if hottOK.Verdict != "CERTIFIED_CONTRACTIBLE_PUSHOUT_MERGE" || !hottOK.GatePassed || !hottOK.KanSquareFillable || !hottOK.DeMorganLawsVerified {
		t.Fatalf("expected CERTIFIED_CONTRACTIBLE_PUSHOUT_MERGE, got %+v", hottOK)
	}
	hottListOut := runCLI("hott-list", "--org-id", org.OrgID)
	if !strings.Contains(hottListOut, hottOK.ProofID) || !strings.Contains(hottListOut, hottObs.ProofID) {
		t.Fatalf("expected hott-list to include proofs:\n%s", hottListOut)
	}

	// =========================================================================
	// PILLAR 2: Model Predictive Control Receding-Horizon Optimizer (/servers)
	// =========================================================================
	mpcBreachOut := runCLI("mpc-breach-drill",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "locked-replica-shock-drill",
	)
	var mpcBreach domain.RHMPCPlanRecord
	if err := json.Unmarshal([]byte(mpcBreachOut), &mpcBreach); err != nil {
		t.Fatalf("unmarshal mpc-breach-drill: %v\n%s", err, mpcBreachOut)
	}
	if mpcBreach.Verdict != "INFEASIBLE_STATE_CORRIDOR_BREACH" || mpcBreach.GateAllowed || !mpcBreach.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified INFEASIBLE_STATE_CORRIDOR_BREACH, got %+v", mpcBreach)
	}

	mpcOKOut := runCLI("mpc-optimize",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "prod-dvfs-nvme-prewarm-v27",
		"--steps", "8",
	)
	var mpcOK domain.RHMPCPlanRecord
	if err := json.Unmarshal([]byte(mpcOKOut), &mpcOK); err != nil {
		t.Fatalf("unmarshal mpc-optimize OK: %v\n%s", err, mpcOKOut)
	}
	if mpcOK.Verdict != "OPTIMAL_RECEDING_HORIZON_CERTIFIED" || !mpcOK.GateAllowed || !mpcOK.ADMMConverged || !mpcOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified OPTIMAL_RECEDING_HORIZON_CERTIFIED, got %+v", mpcOK)
	}
	mpcListOut := runCLI("mpc-list", "--org-id", org.OrgID)
	if !strings.Contains(mpcListOut, mpcOK.PlanID) || !strings.Contains(mpcListOut, mpcBreach.PlanID) {
		t.Fatalf("expected mpc-list to include plans:\n%s", mpcListOut)
	}

	// =========================================================================
	// PILLAR 3: Renormalization Group & Wavelet Cascade Analyzer (/observability)
	// =========================================================================
	wrgErgOut := runCLI("waveletrg-scan",
		"--org-id", org.OrgID,
		"--label", "ergodic-poisson-flow-v27",
	)
	var wrgErg domain.WaveletRGScanRecord
	if err := json.Unmarshal([]byte(wrgErgOut), &wrgErg); err != nil {
		t.Fatalf("unmarshal waveletrg-scan: %v\n%s", err, wrgErgOut)
	}
	if wrgErg.Verdict != "ERGODIC_SHORT_RANGE_STABLE" || wrgErg.CascadeAnomalyDetected || !wrgErg.ParsevalExactVerified {
		t.Fatalf("expected ERGODIC_SHORT_RANGE_STABLE, got %+v", wrgErg)
	}

	wrgCascOut := runCLI("waveletrg-cascade-drill",
		"--org-id", org.OrgID,
		"--label", "binomial-microburst-cascade-v27",
	)
	var wrgCasc domain.WaveletRGScanRecord
	if err := json.Unmarshal([]byte(wrgCascOut), &wrgCasc); err != nil {
		t.Fatalf("unmarshal waveletrg-cascade-drill: %v\n%s", err, wrgCascOut)
	}
	if wrgCasc.Verdict != "MULTIFRACTAL_CASCADE_INTERMITTENCY_DETECTED" || !wrgCasc.CascadeAnomalyDetected || !wrgCasc.ParsevalExactVerified {
		t.Fatalf("expected MULTIFRACTAL_CASCADE_INTERMITTENCY_DETECTED, got %+v", wrgCasc)
	}
	wrgListOut := runCLI("waveletrg-list", "--org-id", org.OrgID)
	if !strings.Contains(wrgListOut, wrgCasc.AnalysisID) || !strings.Contains(wrgListOut, wrgErg.AnalysisID) {
		t.Fatalf("expected waveletrg-list to include scans:\n%s", wrgListOut)
	}

	// =========================================================================
	// PILLAR 4: Multiparty Choreographic Projection Compiler (/deployments)
	// =========================================================================
	mpstOrphanOut := runCLI("mpst-orphan-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "async-fifo-orphan-race-v27",
	)
	var mpstOrphan domain.ChoreographyProofRecord
	if err := json.Unmarshal([]byte(mpstOrphanOut), &mpstOrphan); err != nil {
		t.Fatalf("unmarshal mpst-orphan-drill: %v\n%s", err, mpstOrphanOut)
	}
	if mpstOrphan.Verdict != "BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE" || mpstOrphan.OrphanMessageFree || mpstOrphan.GatePassed || !mpstOrphan.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified BLOCKED_ASYNCHRONOUS_ORPHAN_MESSAGE, got %+v", mpstOrphan)
	}

	mpstBlindOut := runCLI("mpst-blind-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "uninformed-edge-blind-choice-v27",
	)
	var mpstBlind domain.ChoreographyProofRecord
	if err := json.Unmarshal([]byte(mpstBlindOut), &mpstBlind); err != nil {
		t.Fatalf("unmarshal mpst-blind-drill: %v\n%s", err, mpstBlindOut)
	}
	if mpstBlind.Verdict != "REJECTED_UNMERGEABLE_BLIND_CHOICE" || mpstBlind.KnowledgeOfChoiceValid || mpstBlind.GatePassed || !mpstBlind.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified REJECTED_UNMERGEABLE_BLIND_CHOICE, got %+v", mpstBlind)
	}

	mpstOKOut := runCLI("mpst-compile",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "prod-3party-canary-cutover-v27",
	)
	var mpstOK domain.ChoreographyProofRecord
	if err := json.Unmarshal([]byte(mpstOKOut), &mpstOK); err != nil {
		t.Fatalf("unmarshal mpst-compile OK: %v\n%s", err, mpstOKOut)
	}
	if mpstOK.Verdict != "CERTIFIED_REALIZABLE_CHOREOGRAPHY" || !mpstOK.GatePassed || !mpstOK.KnowledgeOfChoiceValid || !mpstOK.OrphanMessageFree || !mpstOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_REALIZABLE_CHOREOGRAPHY, got %+v", mpstOK)
	}
	mpstListOut := runCLI("mpst-list", "--org-id", org.OrgID)
	if !strings.Contains(mpstListOut, mpstOK.ProofID) || !strings.Contains(mpstListOut, mpstBlind.ProofID) {
		t.Fatalf("expected mpst-list to include proofs:\n%s", mpstListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V27 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave23#HoTTRHMPCWaveletMPST!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave23-dr-restored"), snapBytes, "Wave23#HoTTRHMPCWaveletMPST!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableHoTTPushoutProofs,
		domain.TableRHMPCPlans,
		domain.TableWaveletRGScans,
		domain.TableChoreographyProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 23 Migration v27 table %s, got %v", tbl, drRep.TableRowCounts)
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
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 12;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave23-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /projects: HoTT Pushout Verifier + declarative show-modal / closedby="any" / close
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("hott-merge-section")
	hottOpen := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hott-merge-section');
		const openBtn = sec?.querySelector('button[command="show-modal"]');
		openBtn?.click();
		const dlgId = openBtn?.getAttribute('commandfor');
		const dlg = dlgId ? document.getElementById(dlgId) : null;
		const closeBtn = dlg?.querySelector('button[command="close"]');
		const noDialogFormConflict = !closeBtn?.closest('form[method="dialog"]');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CONTRACTIBLE_PUSHOUT_MERGE'),
			hasObstruction: sec?.innerText.includes('BLOCKED_HOMOTOPY_OBSTRUCTION_LOOP'),
			modalOpened: Boolean(dlg?.open),
			closedByAny: dlg?.getAttribute('closedby') === 'any',
			noDialogFormConflict,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasObstruction":true`,
		`"modalOpened":true`,
		`"closedByAny":true`,
		`"noDialogFormConflict":true`,
	} {
		if !strings.Contains(hottOpen, want) {
			t.Fatalf("missing %s in HoTT modal open check on /projects: %s", want, hottOpen)
		}
	}
	// Close declarative dialog cleanly so the full pushout table & card are captured clearly
	hottClosed := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hott-merge-section');
		const openBtn = sec?.querySelector('button[command="show-modal"]');
		const dlg = document.getElementById(openBtn?.getAttribute('commandfor') || '');
		const closeBtn = dlg?.querySelector('button[command="close"]');
		closeBtn?.click();
		return String(dlg ? !dlg.open : false);
	})()`)
	if hottClosed != "true" {
		t.Fatalf("expected declarative command='close' button to dismiss HoTT dialog, got %s", hottClosed)
	}
	saveShot("after-wave23-projects-hott-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /projects hott")

	// 2. /servers: Receding-Horizon MPC + sortable-table (--sort + aria-sort + role="status")
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("rhmpc-horizon-section")
	mpcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('rhmpc-horizon-section');
		const tbl = sec?.querySelector('table.rf-sortable-table');
		const qTh = tbl?.querySelectorAll('thead th')[3];
		const qBtn = qTh?.querySelector('button[command="--sort"]');
		qBtn?.click(); // ascending
		qBtn?.click(); // descending (highest predicted queue first)
		const statusId = tbl?.getAttribute('data-sort-status');
		const statusEl = statusId ? document.getElementById(statusId) : null;
		const noAriaLiveOnTable = !tbl?.hasAttribute('aria-live');
		const onlyOneAriaSort = (tbl?.querySelectorAll('thead th[aria-sort]').length || 0) === 1;
		return JSON.stringify({
			hasOptimal: sec?.innerText.includes('OPTIMAL_RECEDING_HORIZON_CERTIFIED'),
			hasBreach: sec?.innerText.includes('INFEASIBLE_STATE_CORRIDOR_BREACH'),
			hasHostCoOpt: sec?.innerText.includes('HostAgent Co-Optimized'),
			sortedDesc: qTh?.getAttribute('aria-sort') === 'descending',
			statusAnnounced: Boolean(statusEl?.textContent.includes('descending')),
			noAriaLiveOnTable,
			onlyOneAriaSort,
		});
	})()`)
	for _, want := range []string{
		`"hasOptimal":true`,
		`"hasBreach":true`,
		`"hasHostCoOpt":true`,
		`"sortedDesc":true`,
		`"statusAnnounced":true`,
		`"noAriaLiveOnTable":true`,
		`"onlyOneAriaSort":true`,
	} {
		if !strings.Contains(mpcUI, want) {
			t.Fatalf("missing %s in RHMPC sortable-table check on /servers: %s", want, mpcUI)
		}
	}
	saveShot("after-wave23-servers-rhmpc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers rhmpc")

	// 3. /observability: Wavelet-RG Cascade Analyzer + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("waveletrg-section")
	wrgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('waveletrg-section');
		const tbl = sec?.querySelector('table.rf-sortable-table');
		const leaderTh = tbl?.querySelectorAll('thead th')[3];
		leaderTh?.querySelector('button[command="--sort"]')?.click();
		return JSON.stringify({
			hasCascade: sec?.innerText.includes('MULTIFRACTAL_CASCADE_INTERMITTENCY_DETECTED'),
			hasErgodic: sec?.innerText.includes('ERGODIC_SHORT_RANGE_STABLE'),
			sortedAsc: leaderTh?.getAttribute('aria-sort') === 'ascending',
		});
	})()`)
	for _, want := range []string{
		`"hasCascade":true`,
		`"hasErgodic":true`,
		`"sortedAsc":true`,
	} {
		if !strings.Contains(wrgUI, want) {
			t.Fatalf("missing %s in Wavelet-RG UI check on /observability: %s", want, wrgUI)
		}
	}
	saveShot("after-wave23-observability-waveletrg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability waveletrg")

	// 4. /deployments: Multiparty Choreographic Projection Compiler + focusgroup="tablist nomemory" tabs
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("choreography-section")
	mpstUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('choreography-section');
		const tabWidget = sec?.querySelector('[data-rf-tabs]');
		const tablist = tabWidget?.querySelector('[focusgroup~="tablist"]');
		const tabs = [...(tablist?.querySelectorAll('button') || [])];
		const noAriaControlsOnTabs = tabs.every((t) => !t.hasAttribute('aria-controls'));
		const edgeTab = tabs.find((t) => t.textContent.trim() === 'edge_proxy');
		edgeTab?.click();
		const activePanel = edgeTab?.id ? tabWidget.querySelector('[role="tabpanel"][aria-labelledby="' + edgeTab.id + '"]') : null;
		const panelCS = activePanel ? getComputedStyle(activePanel) : null;
		const zeroPaddingOnTabPanel = panelCS ? panelCS.paddingTop === '0px' && panelCS.borderTopWidth === '0px' : false;
		return JSON.stringify({
			hasRealizable: sec?.innerText.includes('CERTIFIED_REALIZABLE_CHOREOGRAPHY'),
			hasBlindChoice: sec?.innerText.includes('REJECTED_UNMERGEABLE_BLIND_CHOICE'),
			hasHostCoComp: sec?.innerText.includes('HostAgent Co-Compiled'),
			noAriaControlsOnTabs,
			edgeSelected: edgeTab?.getAttribute('aria-selected') === 'true' && edgeTab?.hasAttribute('focusgroupstart'),
			activePanelVisible: Boolean(activePanel && !activePanel.hidden && activePanel.innerText.includes('SwitchV2')),
			zeroPaddingOnTabPanel,
		});
	})()`)
	for _, want := range []string{
		`"hasRealizable":true`,
		`"hasBlindChoice":true`,
		`"hasHostCoComp":true`,
		`"noAriaControlsOnTabs":true`,
		`"edgeSelected":true`,
		`"activePanelVisible":true`,
		`"zeroPaddingOnTabPanel":true`,
	} {
		if !strings.Contains(mpstUI, want) {
			t.Fatalf("missing %s in MPST Choreography tabs check on /deployments: %s", want, mpstUI)
		}
	}
	saveShot("after-wave23-deployments-choreography-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments choreography")

	// Mobile 390x844 captures + zero horizontal overflow across all 4 Wave 23 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("hott-merge-section")
	saveShot("after-wave23-projects-hott-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /projects hott")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("rhmpc-horizon-section")
	saveShot("after-wave23-servers-rhmpc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers rhmpc")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("waveletrg-section")
	saveShot("after-wave23-observability-waveletrg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability waveletrg")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("choreography-section")
	saveShot("after-wave23-deployments-choreography-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments choreography")

	cdp.assertZeroBrowserErrors(t)
}
