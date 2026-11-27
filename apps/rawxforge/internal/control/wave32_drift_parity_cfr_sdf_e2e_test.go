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

func TestWave32DriftPenaltyParityGameCFRAndSDF(t *testing.T) {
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
		"wave32-admin@firstprinciplelab.test",
		"Lyapunov, ParityGame, CFR+ & SDF Architect",
		"FirstPrinciple#2026!",
		"First Principle Stochastic & Reactive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "drift-parity-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave32-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave32-cli")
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
	repoDir := filepath.Join(baseDir, "wave32-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave32-stochastic-parity-api", "fpl/wave32-stochastic-parity-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 32 DriftPenalty, ParityGame, CFR+ & SDF", "Lyapunov Virtual Queues, Zielonka Parity, CFR+ & SDF PASS")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "drift-parity-edge-service",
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
		Name:             "Reactive Production",
		Kind:             "production",
		Domain:           "wave32.reactive.local",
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
	// PILLAR 1: Neely Lyapunov Drift-Plus-Penalty Controller (/servers + HostAgent)
	// =========================================================================
	dpUnsOut := runCLI("drift-unstable-drill", "--org-id", org.OrgID, "--name", "flood-capacity-breach-v36")
	var dpUns domain.DriftPenaltyPlanRecord
	if err := json.Unmarshal([]byte(dpUnsOut), &dpUns); err != nil {
		t.Fatalf("unmarshal drift-unstable-drill: %v\n%s", err, dpUnsOut)
	}
	if dpUns.Verdict != "VIOLATED_CAPACITY_REGION_UNSTABLE" || dpUns.GateSafe || !dpUns.HostAgentVerified {
		t.Fatalf("expected VIOLATED_CAPACITY_REGION_UNSTABLE on HostAgent, got %+v", dpUns)
	}

	dpHiOut := runCLI("drift-highv-drill", "--org-id", org.OrgID, "--name", "high-v68-backlog-graze-v36")
	var dpHi domain.DriftPenaltyPlanRecord
	if err := json.Unmarshal([]byte(dpHiOut), &dpHi); err != nil {
		t.Fatalf("unmarshal drift-highv-drill: %v\n%s", err, dpHiOut)
	}
	if dpHi.Verdict != "WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF" || !dpHi.GateSafe || !dpHi.HostAgentVerified {
		t.Fatalf("expected WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF on HostAgent, got %+v", dpHi)
	}

	dpOKOut := runCLI("drift-evaluate", "--org-id", org.OrgID, "--name", "prod-balanced-v22-dpp-v36")
	var dpOK domain.DriftPenaltyPlanRecord
	if err := json.Unmarshal([]byte(dpOKOut), &dpOK); err != nil {
		t.Fatalf("unmarshal drift-evaluate: %v\n%s", err, dpOKOut)
	}
	if dpOK.Verdict != "CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE" || !dpOK.GateSafe || !dpOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE on HostAgent, got %+v", dpOK)
	}
	dpListOut := runCLI("drift-list", "--org-id", org.OrgID)
	if !strings.Contains(dpListOut, dpOK.PlanID) || !strings.Contains(dpListOut, dpUns.PlanID) {
		t.Fatalf("expected drift-list to include plans:\n%s", dpListOut)
	}

	// =========================================================================
	// PILLAR 2: Zielonka Recursive Parity Game Synthesizer (/deployments + HostAgent)
	// =========================================================================
	pgTrpOut := runCLI("parity-trap-drill", "--org-id", org.OrgID, "--name", "unfair-env-odd-trap-v36")
	var pgTrp domain.ParityGameProofRecord
	if err := json.Unmarshal([]byte(pgTrpOut), &pgTrp); err != nil {
		t.Fatalf("unmarshal parity-trap-drill: %v\n%s", err, pgTrpOut)
	}
	if pgTrp.Verdict != "VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP" || pgTrp.GateSafe || !pgTrp.HostAgentVerified {
		t.Fatalf("expected VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP on HostAgent, got %+v", pgTrp)
	}

	pgDepOut := runCLI("parity-deep-drill", "--org-id", org.OrgID, "--name", "d6-alternation-canary-v36")
	var pgDep domain.ParityGameProofRecord
	if err := json.Unmarshal([]byte(pgDepOut), &pgDep); err != nil {
		t.Fatalf("unmarshal parity-deep-drill: %v\n%s", err, pgDepOut)
	}
	if pgDep.Verdict != "WARN_HIGH_ALTERNATION_RECOVERY_LATENCY" || !pgDep.GateSafe || !pgDep.HostAgentVerified {
		t.Fatalf("expected WARN_HIGH_ALTERNATION_RECOVERY_LATENCY on HostAgent, got %+v", pgDep)
	}

	pgOKOut := runCLI("parity-synthesize", "--org-id", org.OrgID, "--name", "prod-omega-rollout-v36")
	var pgOK domain.ParityGameProofRecord
	if err := json.Unmarshal([]byte(pgOKOut), &pgOK); err != nil {
		t.Fatalf("unmarshal parity-synthesize: %v\n%s", err, pgOKOut)
	}
	if pgOK.Verdict != "CERTIFIED_PARITY_WINNING_STRATEGY" || !pgOK.GateSafe || !pgOK.HostAgentVerified {
		t.Fatalf("expected CERTIFIED_PARITY_WINNING_STRATEGY on HostAgent, got %+v", pgOK)
	}
	pgListOut := runCLI("parity-list", "--org-id", org.OrgID)
	if !strings.Contains(pgListOut, pgOK.ProofID) || !strings.Contains(pgListOut, pgTrp.ProofID) {
		t.Fatalf("expected parity-list to include proofs:\n%s", pgListOut)
	}

	// =========================================================================
	// PILLAR 3: Zinkevich CFR+ Imperfect-Info Game Solver (/organizations)
	// =========================================================================
	cfBrkOut := runCLI("cfr-breach-drill", "--org-id", org.OrgID, "--name", "blind-sa-exfil-efg-v36")
	var cfBrk domain.CFRRegretProofRecord
	if err := json.Unmarshal([]byte(cfBrkOut), &cfBrk); err != nil {
		t.Fatalf("unmarshal cfr-breach-drill: %v\n%s", err, cfBrkOut)
	}
	if cfBrk.Verdict != "VIOLATED_NASH_EXFILTRATION_RISK_BREACH" || cfBrk.GateSafe {
		t.Fatalf("expected VIOLATED_NASH_EXFILTRATION_RISK_BREACH, got %+v", cfBrk)
	}

	cfAliOut := runCLI("cfr-alias-drill", "--org-id", org.OrgID, "--name", "aliased-signal-bluff-v36")
	var cfAli domain.CFRRegretProofRecord
	if err := json.Unmarshal([]byte(cfAliOut), &cfAli); err != nil {
		t.Fatalf("unmarshal cfr-alias-drill: %v\n%s", err, cfAliOut)
	}
	if cfAli.Verdict != "WARN_INFORMATION_SET_ALIASING_EXPOSURE" || !cfAli.GateSafe {
		t.Fatalf("expected WARN_INFORMATION_SET_ALIASING_EXPOSURE, got %+v", cfAli)
	}

	cfOKOut := runCLI("cfr-solve", "--org-id", org.OrgID, "--name", "prod-honeytoken-cfr-v36")
	var cfOK domain.CFRRegretProofRecord
	if err := json.Unmarshal([]byte(cfOKOut), &cfOK); err != nil {
		t.Fatalf("unmarshal cfr-solve: %v\n%s", err, cfOKOut)
	}
	if cfOK.Verdict != "CERTIFIED_CFR_NASH_EQUILIBRIUM_SAFE" || !cfOK.GateSafe || !cfOK.ExploitabilityConverged {
		t.Fatalf("expected CERTIFIED_CFR_NASH_EQUILIBRIUM_SAFE, got %+v", cfOK)
	}
	cfListOut := runCLI("cfr-list", "--org-id", org.OrgID)
	if !strings.Contains(cfListOut, cfOK.ProofID) || !strings.Contains(cfListOut, cfBrk.ProofID) {
		t.Fatalf("expected cfr-list to include proofs:\n%s", cfListOut)
	}

	// =========================================================================
	// PILLAR 4: Lee-Messerschmitt Synchronous Dataflow Sizer (/observability)
	// =========================================================================
	sdDlkOut := runCLI("sdf-deadlock-drill", "--org-id", org.OrgID, "--name", "starved-credit-cycle-v36")
	var sdDlk domain.SDFDataflowPlanRecord
	if err := json.Unmarshal([]byte(sdDlkOut), &sdDlk); err != nil {
		t.Fatalf("unmarshal sdf-deadlock-drill: %v\n%s", err, sdDlkOut)
	}
	if sdDlk.Verdict != "VIOLATED_SDF_DEADLOCK_OR_RATE_MISMATCH" || sdDlk.GateHealthy {
		t.Fatalf("expected VIOLATED_SDF_DEADLOCK_OR_RATE_MISMATCH, got %+v", sdDlk)
	}

	sdSwlOut := runCLI("sdf-swell-drill", "--org-id", org.OrgID, "--name", "decim12-buffer-swell-v36")
	var sdSwl domain.SDFDataflowPlanRecord
	if err := json.Unmarshal([]byte(sdSwlOut), &sdSwl); err != nil {
		t.Fatalf("unmarshal sdf-swell-drill: %v\n%s", err, sdSwlOut)
	}
	if sdSwl.Verdict != "WARN_HIGH_REPETITION_BUFFER_SWELL" || !sdSwl.GateHealthy {
		t.Fatalf("expected WARN_HIGH_REPETITION_BUFFER_SWELL, got %+v", sdSwl)
	}

	sdOKOut := runCLI("sdf-analyze", "--org-id", org.OrgID, "--name", "prod-otel-ebpf-pass-v36")
	var sdOK domain.SDFDataflowPlanRecord
	if err := json.Unmarshal([]byte(sdOKOut), &sdOK); err != nil {
		t.Fatalf("unmarshal sdf-analyze: %v\n%s", err, sdOKOut)
	}
	if sdOK.Verdict != "CERTIFIED_SDF_BALANCE_DEADLOCK_FREE" || !sdOK.GateHealthy || !sdOK.TokenConservationVerified {
		t.Fatalf("expected CERTIFIED_SDF_BALANCE_DEADLOCK_FREE, got %+v", sdOK)
	}
	sdListOut := runCLI("sdf-list", "--org-id", org.OrgID)
	if !strings.Contains(sdListOut, sdOK.PlanID) || !strings.Contains(sdListOut, sdDlk.PlanID) {
		t.Fatalf("expected sdf-list to include plans:\n%s", sdListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V36 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave32#DriftParityCFRSDF!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave32-dr-restored"), snapBytes, "Wave32#DriftParityCFRSDF!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableDriftPenaltyPlans,
		domain.TableParityGameProofs,
		domain.TableCFRRegretProofs,
		domain.TableSDFDataflowPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 32 Migration v36 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave32-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: DriftPenalty + progress + accordion (<details class="rf-w32-details"> with no heading inside summary)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("driftpenalty-controller-section")
	dpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('driftpenalty-controller-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const allLabeledAndClean = bars.length === 15 && bars.every((p) => p.labels?.length === 1 && p.textContent === '' && !p.hasAttribute('tabindex'));
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const nonExclusive = det ? !det.hasAttribute('name') : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE'),
			hasHighV: sec?.innerText.includes('WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF'),
			hasUnstable: sec?.innerText.includes('VIOLATED_CAPACITY_REGION_UNSTABLE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			allLabeledAndClean,
			noHeadingInSummary,
			nonExclusive,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasHighV":true`,
		`"hasUnstable":true`,
		`"hasHostRPC":true`,
		`"allLabeledAndClean":true`,
		`"noHeadingInSummary":true`,
		`"nonExclusive":true`,
	} {
		if !strings.Contains(dpUI, want) {
			t.Fatalf("missing %s in DriftPenalty UI check on /servers: %s", want, dpUI)
		}
	}
	saveShot("after-wave32-servers-driftpenalty-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers driftpenalty")

	// 2. /deployments: ParityGame + tabs + search-hidden-content (focusgroup="tablist nomemory", hidden="until-found")
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("paritygame-synthesizer-section")
	pgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('paritygame-synthesizer-section');
		const tablist = sec?.querySelector('[focusgroup~="tablist"][focusgroup~="nomemory"]');
		const tab0 = document.getElementById('pg-tab-strat-0');
		const tab1 = document.getElementById('pg-tab-cycles-0');
		const panels = tablist?.parentElement ? [...tablist.parentElement.querySelectorAll(':scope > [role="tabpanel"]')] : [];
		const noAriaControls = !tab0?.hasAttribute('aria-controls') && !tab1?.hasAttribute('aria-controls');
		const initialUntilFound = panels[1]?.getAttribute('hidden') === 'until-found';
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true' && !panels[1]?.hidden && panels[0]?.getAttribute('hidden') === 'until-found';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PARITY_WINNING_STRATEGY'),
			hasDeep: sec?.innerText.includes('WARN_HIGH_ALTERNATION_RECOVERY_LATENCY'),
			hasTrap: sec?.innerText.includes('VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			noAriaControls,
			initialUntilFound,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasDeep":true`,
		`"hasTrap":true`,
		`"hasHostRPC":true`,
		`"noAriaControls":true`,
		`"initialUntilFound":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(pgUI, want) {
			t.Fatalf("missing %s in ParityGame UI check on /deployments: %s", want, pgUI)
		}
	}
	saveShot("after-wave32-deployments-paritygame-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments paritygame")

	// 3. /organizations: CFR+ Imperfect-Info Game + interest-triggered-tooltips (popover="hint", popovertargetaction="show")
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cfrregret-solver-section")
	cfUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cfrregret-solver-section');
		const tipBtn = sec?.querySelector('button[interestfor="cfr-tip"][popovertarget="cfr-tip"]');
		const tipPop = document.getElementById('cfr-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const chips = sec ? [...sec.querySelectorAll('.rf-w31-interp-chips button[interestfor]')] : [];
		tipBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CFR_NASH_EQUILIBRIUM_SAFE'),
			hasAlias: sec?.innerText.includes('WARN_INFORMATION_SET_ALIASING_EXPOSURE'),
			hasBreach: sec?.innerText.includes('VIOLATED_NASH_EXFILTRATION_RISK_BREACH'),
			actionShow,
			roleTooltip,
			chipsOK: chips.length >= 6,
		});
	})()`)
	time.Sleep(80 * time.Millisecond)
	expandedOK := cdp.evalString(t, `(() => {
		const tipBtn = document.querySelector('#cfrregret-solver-section button[interestfor="cfr-tip"]');
		const tipPop = document.getElementById('cfr-tip');
		const ok = tipBtn?.getAttribute('aria-expanded') === 'true';
		try { tipPop?.hidePopover?.(); } catch {}
		return String(ok);
	})()`)
	if expandedOK != "true" {
		t.Fatalf("expected cfr-tip toggletip aria-expanded=true on open")
	}
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasAlias":true`,
		`"hasBreach":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"chipsOK":true`,
	} {
		if !strings.Contains(cfUI, want) {
			t.Fatalf("missing %s in CFR+ UI check on /organizations: %s", want, cfUI)
		}
	}
	time.Sleep(80 * time.Millisecond)
	saveShot("after-wave32-organizations-cfrregret-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations cfrregret")

	// 4. /observability: SDF Dataflow + responsive-table + accordion (<details class="rf-w32-details">)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("sdfdataflow-sizer-section")
	cdp.evalString(t, `(() => {
		const sum = document.querySelector('#sdfdataflow-sizer-section details.rf-w32-details > summary');
		sum?.click();
		return '';
	})()`)
	time.Sleep(320 * time.Millisecond)
	sdUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sdfdataflow-sizer-section');
		const wrap = sec?.querySelector('.rf-w25-table-wrap[role="region"][tabindex="0"]');
		const tbl = wrap?.querySelector('table.rf-w32-table-sdf');
		const thead = tbl?.querySelector('thead');
		const rowTh = tbl?.querySelector('tbody th[scope="row"]');
		const stickyOK = thead && rowTh && getComputedStyle(thead).position === 'sticky' && getComputedStyle(rowTh).position === 'sticky';
		const det = sec?.querySelector('details.rf-w32-details');
		const openedOK = Boolean(det?.open && det.textContent.includes('ebpf_ring_reader'));
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SDF_BALANCE_DEADLOCK_FREE'),
			hasRegionWrap: Boolean(wrap && wrap.getAttribute('aria-labelledby') === 'sdf-cap-lead'),
			stickyOK: Boolean(stickyOK),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
			openedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasRegionWrap":true`,
		`"stickyOK":true`,
		`"rowsCount":4`,
		`"openedOK":true`,
	} {
		if !strings.Contains(sdUI, want) {
			t.Fatalf("missing %s in SDF Dataflow UI check on /observability: %s", want, sdUI)
		}
	}
	saveShot("after-wave32-observability-sdfdataflow-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability sdfdataflow")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("driftpenalty-controller-section")
	saveShot("after-wave32-servers-driftpenalty-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers driftpenalty")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("paritygame-synthesizer-section")
	saveShot("after-wave32-deployments-paritygame-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments paritygame")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cfrregret-solver-section")
	saveShot("after-wave32-organizations-cfrregret-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations cfrregret")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("sdfdataflow-sizer-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#sdfdataflow-sizer-section table.rf-w32-table-sdf');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected SDF responsive table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave32-observability-sdfdataflow-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability sdfdataflow")

	cdp.assertZeroBrowserErrors(t)
}
