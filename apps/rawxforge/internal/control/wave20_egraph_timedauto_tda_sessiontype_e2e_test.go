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

func TestWave20EGraphOptimizerTimedAutoLeaseTDAHomologyAndSessionFidelity(t *testing.T) {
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
		"wave20-admin@firstprinciplelab.test",
		"E-Graph, Timed Automata, TDA & Session-Type Architect",
		"FirstPrinciple#2026!",
		"First Principle Formal Topology Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "timedauto-session-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave20-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave20-cli")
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
	repoDir := filepath.Join(baseDir, "wave20-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave20-formal-api", "fpl/wave20-formal-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 20 E-Graph, TimedAuto, TDA & SessionTypes", "Equality Saturation, Timed Automata Leases, Persistent Homology & Session Fidelity")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "formal-topology-gateway",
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
		Name:             "Formal Production",
		Kind:             "production",
		Domain:           "wave20.formal.local",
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
	// PILLAR 1: Equality Saturation / E-Graph Query & Routing Rule Optimizer (/networking)
	// =========================================================================
	egCanaryOut := runCLI("egraph-optimize",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "multi-region-canary-dispatch-v24",
		"--preset", "multi_region_header_canary_router",
	)
	var egCanary domain.EGraphRoutingPlanRecord
	if err := json.Unmarshal([]byte(egCanaryOut), &egCanary); err != nil {
		t.Fatalf("unmarshal egraph-optimize canary: %v\n%s", err, egCanaryOut)
	}
	if egCanary.Verdict != "OPTIMIZED_CONGRUENCE_VERIFIED" || !egCanary.EquivalenceVerified || egCanary.LatencyReductionPct < 35.0 {
		t.Fatalf("expected OPTIMIZED_CONGRUENCE_VERIFIED with >=35%% reduction, got %+v", egCanary)
	}

	egWAFOut := runCLI("egraph-optimize",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "edge-waf-ast-fusion-v24",
		"--preset", "redundant_waf_regex_and_route_chain",
	)
	var egWAF domain.EGraphRoutingPlanRecord
	if err := json.Unmarshal([]byte(egWAFOut), &egWAF); err != nil {
		t.Fatalf("unmarshal egraph-optimize waf: %v\n%s", err, egWAFOut)
	}
	if egWAF.Verdict != "OPTIMIZED_CONGRUENCE_VERIFIED" || !egWAF.EquivalenceVerified || egWAF.LatencyReductionPct < 55.0 ||
		egWAF.ProofHeadHex+egWAF.ProofTailHex != egWAF.ProofDigestSHA256 {
		t.Fatalf("expected OPTIMIZED_CONGRUENCE_VERIFIED with >=55%% reduction and intact head+tail digest, got %+v", egWAF)
	}
	egListOut := runCLI("egraph-list", "--org-id", org.OrgID)
	if !strings.Contains(egListOut, egWAF.PlanID) || !strings.Contains(egListOut, egCanary.PlanID) {
		t.Fatalf("expected egraph-list to include plans:\n%s", egListOut)
	}

	// =========================================================================
	// PILLAR 2: Timed Automata (DBM Clock Zones) SLA & Lease Protocol Verifier (/projects)
	// =========================================================================
	taSkewOut := runCLI("timedauto-skew-drill",
		"--org-id", org.OrgID,
		"--project-id", proj.ProjectID,
		"--name", "clock-skew-premature-promote-drill",
	)
	var taSkew domain.TimedAutoLeaseCertRecord
	if err := json.Unmarshal([]byte(taSkewOut), &taSkew); err != nil {
		t.Fatalf("unmarshal timedauto-skew-drill: %v\n%s", err, taSkewOut)
	}
	if taSkew.Verdict != "UNSAFE_SPLIT_BRAIN_WITNESS" || taSkew.SplitBrainFree || !taSkew.TraceReplayVerified ||
		!taSkew.HostAgentVerified || len(taSkew.WitnessSteps) == 0 {
		t.Fatalf("expected HostAgent-verified UNSAFE_SPLIT_BRAIN_WITNESS with replay trace, got %+v", taSkew)
	}

	taOKOut := runCLI("timedauto-verify",
		"--org-id", org.OrgID,
		"--project-id", proj.ProjectID,
		"--name", "prod-fenced-grace-lease-v24",
		"--preset", "fenced_grace_disjoint_lease",
	)
	var taOK domain.TimedAutoLeaseCertRecord
	if err := json.Unmarshal([]byte(taOKOut), &taOK); err != nil {
		t.Fatalf("unmarshal timedauto-verify OK: %v\n%s", err, taOKOut)
	}
	if taOK.Verdict != "CERTIFIED_SPLIT_BRAIN_FREE" || !taOK.SplitBrainFree || !taOK.GateAllowed || !taOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_SPLIT_BRAIN_FREE, got %+v", taOK)
	}
	taListOut := runCLI("timedauto-list", "--org-id", org.OrgID)
	if !strings.Contains(taListOut, taOK.CertID) || !strings.Contains(taListOut, taSkew.CertID) {
		t.Fatalf("expected timedauto-list to include certs:\n%s", taListOut)
	}

	// =========================================================================
	// PILLAR 3: Topological Data Analysis / Persistent Homology Anomaly Detector (/observability)
	// =========================================================================
	tdaSteadyOut := runCLI("tda-detect",
		"--org-id", org.OrgID,
		"--label", "healthy-contractible-ball-v24",
	)
	var tdaSteady domain.TDAPhaseAnomalyRecord
	if err := json.Unmarshal([]byte(tdaSteadyOut), &tdaSteady); err != nil {
		t.Fatalf("unmarshal tda-detect steady: %v\n%s", err, tdaSteadyOut)
	}
	if tdaSteady.Verdict != "TOPOLOGY_CONTRACTIBLE_HEALTHY" || tdaSteady.AnomalyDetected {
		t.Fatalf("expected TOPOLOGY_CONTRACTIBLE_HEALTHY, got %+v", tdaSteady)
	}

	tdaLoopOut := runCLI("tda-loop-drill",
		"--org-id", org.OrgID,
		"--label", "mean-invariant-retry-queue-limit-cycle",
		"--preset", "phase_coupled_limit_cycle_oscillation",
	)
	var tdaLoop domain.TDAPhaseAnomalyRecord
	if err := json.Unmarshal([]byte(tdaLoopOut), &tdaLoop); err != nil {
		t.Fatalf("unmarshal tda-loop-drill: %v\n%s", err, tdaLoopOut)
	}
	if tdaLoop.Verdict != "ANOMALY_H1_LIMIT_CYCLE_DETECTED" || !tdaLoop.AnomalyDetected || !tdaLoop.MarginalThresholdMissed ||
		tdaLoop.MaxH1LoopLifetime < 0.14 || tdaLoop.BottleneckDistanceH1 < 0.08 {
		t.Fatalf("expected ANOMALY_H1_LIMIT_CYCLE_DETECTED with MarginalThresholdMissed=true, got %+v", tdaLoop)
	}
	tdaListOut := runCLI("tda-list", "--org-id", org.OrgID)
	if !strings.Contains(tdaListOut, tdaLoop.DetectionID) || !strings.Contains(tdaListOut, tdaSteady.DetectionID) {
		t.Fatalf("expected tda-list to include scans:\n%s", tdaListOut)
	}

	// =========================================================================
	// PILLAR 4: Session Types / Multiparty Protocol Fidelity Checker (/deployments)
	// =========================================================================
	stProjOut := runCLI("sessiontype-projection-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "unmergeable-witness-projection-drill",
	)
	var stProj domain.SessionProtocolCheckRecord
	if err := json.Unmarshal([]byte(stProjOut), &stProj); err != nil {
		t.Fatalf("unmarshal sessiontype-projection-drill: %v\n%s", err, stProjOut)
	}
	if stProj.Verdict != "BLOCKED_PROJECTION_AND_LINEARITY_VIOLATION" || stProj.Projectable || stProj.GatePassed || !stProj.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified BLOCKED_PROJECTION_AND_LINEARITY_VIOLATION, got %+v", stProj)
	}

	stOKOut := runCLI("sessiontype-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "prod-3party-cutover-session-v24",
	)
	var stOK domain.SessionProtocolCheckRecord
	if err := json.Unmarshal([]byte(stOKOut), &stOK); err != nil {
		t.Fatalf("unmarshal sessiontype-verify OK: %v\n%s", err, stOKOut)
	}
	if stOK.Verdict != "CERTIFIED_PROTOCOL_FIDELITY" || !stOK.GatePassed || !stOK.Projectable || !stOK.DeadlockFree ||
		!stOK.BinaryDualVerified || !stOK.LinearSingleUseVerified || !stOK.LinearCloneRejected || !stOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_PROTOCOL_FIDELITY, got %+v", stOK)
	}
	stListOut := runCLI("sessiontype-list", "--org-id", org.OrgID)
	if !strings.Contains(stListOut, stOK.CheckID) || !strings.Contains(stListOut, stProj.CheckID) {
		t.Fatalf("expected sessiontype-list to include checks:\n%s", stListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V24 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave20#EGraphTimedAutoTDASession!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave20-dr-restored"), snapBytes, "Wave20#EGraphTimedAutoTDASession!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableEGraphRoutingPlans,
		domain.TableTimedAutoLeaseCerts,
		domain.TableTDAPhaseAnomalies,
		domain.TableSessionProtocolChecks,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 20 Migration v24 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave20-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: E-Graph Equality Saturation + copy-button + single-line-overflow (.rf-single-line-expr & .rf-mid-ellipsis)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("egraph-optimizer-section")
	btnCoords := cdp.evalString(t, `(() => {
		const copyBtn = document.querySelector('#egraph-optimizer-section button.rf-copy-btn[command="--copy"]');
		if (!copyBtn) return '';
		const r = copyBtn.getBoundingClientRect();
		return JSON.stringify({ x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) });
	})()`)
	var xy struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	if json.Unmarshal([]byte(btnCoords), &xy) == nil && xy.X > 0 {
		cdp.call(t, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": xy.X, "y": xy.Y, "button": "left", "clickCount": 1})
		cdp.call(t, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": xy.X, "y": xy.Y, "button": "left", "clickCount": 1})
	}
	time.Sleep(100 * time.Millisecond)
	egUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('egraph-optimizer-section');
		const midEl = sec?.querySelector('.rf-mid-ellipsis');
		const exprEl = sec?.querySelector('.rf-single-line-expr');
		const copyBtn = sec?.querySelector('button.rf-copy-btn[command="--copy"]');
		const tip = copyBtn?.nextElementSibling;
		return JSON.stringify({
			hasCongruenceVerified: sec?.innerText.includes('OPTIMIZED_CONGRUENCE_VERIFIED'),
			hasCombinedAST: sec?.innerText.includes('waf_combined_ast'),
			full64HexInDOM: Boolean(midEl && midEl.textContent.trim().length === 64),
			exprOverflowHidden: Boolean(exprEl && getComputedStyle(exprEl).overflowX === 'hidden' && getComputedStyle(exprEl).textOverflow === 'ellipsis'),
			tipOutsideBtnRoleStatus: Boolean(tip && tip.getAttribute('role') === 'status' && !copyBtn.contains(tip)),
			btnNotDisabled: Boolean(copyBtn && !copyBtn.disabled),
			copiedSuccess: Boolean(copyBtn && copyBtn.hasAttribute('data-copied')),
		});
	})()`)
	if !strings.Contains(egUI, `"hasCongruenceVerified":true`) ||
		!strings.Contains(egUI, `"hasCombinedAST":true`) ||
		!strings.Contains(egUI, `"full64HexInDOM":true`) ||
		!strings.Contains(egUI, `"exprOverflowHidden":true`) ||
		!strings.Contains(egUI, `"tipOutsideBtnRoleStatus":true`) ||
		!strings.Contains(egUI, `"btnNotDisabled":true`) ||
		!strings.Contains(egUI, `"copiedSuccess":true`) {
		t.Fatalf("unexpected E-Graph UI / copy-button / single-line-overflow state on /networking: ui=%s", egUI)
	}
	saveShot("after-wave20-networking-egraph-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking egraph")

	// 2. /projects: Timed Automata DBM Lease Verifier + native/polyfilled <input type="checkbox" switch> toggle
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("timedauto-lease-section")
	taSwitchCheck := cdp.evalString(t, `(() => {
		const sec = document.getElementById('timedauto-lease-section');
		const sw = document.getElementById('rf-timedauto-skew-switch');
		if (sw && !sw.checked) sw.click();
		const cond = sec?.querySelector('.rf-fault-conditional');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SPLIT_BRAIN_FREE'),
			hasSplitBrainWitness: sec?.innerText.includes('UNSAFE_SPLIT_BRAIN_WITNESS'),
			switchAttrPresent: Boolean(sw && sw.hasAttribute('switch')),
			switchCheckedNow: Boolean(sw && sw.checked),
			conditionalVisible: Boolean(cond && getComputedStyle(cond).display !== 'none'),
		});
	})()`)
	if !strings.Contains(taSwitchCheck, `"hasCertified":true`) ||
		!strings.Contains(taSwitchCheck, `"hasSplitBrainWitness":true`) ||
		!strings.Contains(taSwitchCheck, `"switchAttrPresent":true`) ||
		!strings.Contains(taSwitchCheck, `"switchCheckedNow":true`) ||
		!strings.Contains(taSwitchCheck, `"conditionalVisible":true`) {
		t.Fatalf("unexpected Timed Automata UI / switch state on /projects: %s", taSwitchCheck)
	}
	saveShot("after-wave20-projects-timedauto-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /projects timedauto")

	// 3. /observability: Topological Data Analysis (Vietoris-Rips Persistent Homology)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("tda-homology-section")
	tdaUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tda-homology-section');
		const midEl = sec?.querySelector('.rf-mid-ellipsis');
		return JSON.stringify({
			hasLimitCycle: sec?.innerText.includes('ANOMALY_H1_LIMIT_CYCLE_DETECTED'),
			hasContractible: sec?.innerText.includes('TOPOLOGY_CONTRACTIBLE_HEALTHY'),
			hasMeanMissedBadge: sec?.innerText.includes('Univariate Mean Missed Shift'),
			hasH1FeatureRow: Boolean(sec?.querySelector('tbody th[scope="row"] code')?.textContent.trim() === 'H1'),
			full64HexInDOM: Boolean(midEl && midEl.textContent.trim().length === 64),
		});
	})()`)
	if !strings.Contains(tdaUI, `"hasLimitCycle":true`) ||
		!strings.Contains(tdaUI, `"hasContractible":true`) ||
		!strings.Contains(tdaUI, `"hasMeanMissedBadge":true`) ||
		!strings.Contains(tdaUI, `"hasH1FeatureRow":true`) ||
		!strings.Contains(tdaUI, `"full64HexInDOM":true`) {
		t.Fatalf("unexpected TDA Persistent Homology UI state on /observability: %s", tdaUI)
	}
	saveShot("after-wave20-observability-tda-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability tda")

	// 4. /deployments: Multiparty Session Types + <input type="checkbox" switch> live POST submission!
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("sessiontype-cutover-section")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const sw = document.getElementById('rf-sessiontype-desync-switch');
		const nameIn = document.getElementById('st-protocol-name');
		if (nameIn) nameIn.value = 'ui-switch-desync-drill-v24';
		if (sw && !sw.checked) sw.click();
		const form = sw?.closest('form');
		if (form) form.requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	scrollSection("sessiontype-cutover-section")
	stUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sessiontype-cutover-section');
		const roleExprs = sec ? [...sec.querySelectorAll('.rf-single-line-expr')] : [];
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PROTOCOL_FIDELITY'),
			hasBranchMismatchFromSwitch: sec?.innerText.includes('BLOCKED_BRANCH_MISMATCH_DEADLOCK'),
			hasProjectionBlocked: sec?.innerText.includes('BLOCKED_PROJECTION_AND_LINEARITY_VIOLATION'),
			roleExprCount: roleExprs.length,
		});
	})()`)
	if !strings.Contains(stUI, `"hasCertified":true`) ||
		!strings.Contains(stUI, `"hasBranchMismatchFromSwitch":true`) ||
		!strings.Contains(stUI, `"hasProjectionBlocked":true`) ||
		!strings.Contains(stUI, `"roleExprCount":`) {
		t.Fatalf("unexpected Session Types UI / switch POST state on /deployments: %s", stUI)
	}
	saveShot("after-wave20-deployments-sessiontype-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments sessiontype")

	// Mobile 390x844 captures + zero horizontal overflow across all 4 Wave 20 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("egraph-optimizer-section")
	saveShot("after-wave20-networking-egraph-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking egraph")

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	scrollSection("timedauto-lease-section")
	saveShot("after-wave20-projects-timedauto-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /projects timedauto")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("tda-homology-section")
	saveShot("after-wave20-observability-tda-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability tda")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("sessiontype-cutover-section")
	saveShot("after-wave20-deployments-sessiontype-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments sessiontype")

	cdp.assertZeroBrowserErrors(t)
}
