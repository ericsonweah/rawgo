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

func TestWave27RamadgeSOSProgEProcessAndCoreCoalition(t *testing.T) {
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
		"wave27-admin@firstprinciplelab.test",
		"Ramadge, SOS, Ville & Core Architect",
		"FirstPrinciple#2026!",
		"First Principle Supervisory Control & Cooperative Game Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "ramadge-sos-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave27-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave27-cli")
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
	repoDir := filepath.Join(baseDir, "wave27-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave27-supervisor-api", "fpl/wave27-supervisor-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 27 Ramadge, SOS, Ville & Core", "Supervisory Control, SOS Positivstellensatz, Ville Martingale & Nucleolus")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "ramadge-supervisor-service",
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
		Name:             "Ramadge Production",
		Kind:             "production",
		Domain:           "wave27.ramadge.local",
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
	// PILLAR 1: Ramadge-Wonham Supervisory Control Synthesizer (/deployments + HostAgent)
	// =========================================================================
	rwUnctrlOut := runCLI("ramadge-unctrl-drill", "--org-id", org.OrgID, "--name", "brownout-unpreventable-v31")
	var rwUnctrl domain.RamadgeSupervisorProofRecord
	if err := json.Unmarshal([]byte(rwUnctrlOut), &rwUnctrl); err != nil {
		t.Fatalf("unmarshal ramadge-unctrl-drill: %v\n%s", err, rwUnctrlOut)
	}
	if rwUnctrl.Verdict != "BLOCKED_UNCONTROLLABLE_BAD_REACH" || rwUnctrl.GateAllowed || !rwUnctrl.HostAgentVerified {
		t.Fatalf("expected BLOCKED_UNCONTROLLABLE_BAD_REACH verified on HostAgent, got %+v", rwUnctrl)
	}

	rwTrimOut := runCLI("ramadge-trim-drill", "--org-id", org.OrgID, "--name", "quarantine-livelock-trim-v31")
	var rwTrim domain.RamadgeSupervisorProofRecord
	if err := json.Unmarshal([]byte(rwTrimOut), &rwTrim); err != nil {
		t.Fatalf("unmarshal ramadge-trim-drill: %v\n%s", err, rwTrimOut)
	}
	if rwTrim.Verdict != "WARN_RESTRICTED_NONBLOCKING_TRIM" || !rwTrim.GateAllowed || !rwTrim.HostAgentVerified {
		t.Fatalf("expected WARN_RESTRICTED_NONBLOCKING_TRIM verified on HostAgent, got %+v", rwTrim)
	}

	rwOKOut := runCLI("ramadge-synthesize", "--org-id", org.OrgID, "--name", "prod-supremal-canary-supervisor-v31")
	var rwOK domain.RamadgeSupervisorProofRecord
	if err := json.Unmarshal([]byte(rwOKOut), &rwOK); err != nil {
		t.Fatalf("unmarshal ramadge-synthesize: %v\n%s", err, rwOKOut)
	}
	if rwOK.Verdict != "CERTIFIED_SUPREMAL_CONTROLLABLE_SUPERVISOR" || !rwOK.GateAllowed || !rwOK.HostAgentVerified || rwOK.DisabledControllableCnt < 1 {
		t.Fatalf("expected CERTIFIED_SUPREMAL_CONTROLLABLE_SUPERVISOR on HostAgent, got %+v", rwOK)
	}
	rwListOut := runCLI("ramadge-list", "--org-id", org.OrgID)
	if !strings.Contains(rwListOut, rwOK.ProofID) || !strings.Contains(rwListOut, rwUnctrl.ProofID) {
		t.Fatalf("expected ramadge-list to include proofs:\n%s", rwListOut)
	}

	// =========================================================================
	// PILLAR 2: Sum-of-Squares & Positivstellensatz Barrier Certifier (/servers)
	// =========================================================================
	sosCxOut := runCLI("sos-counterexample-drill", "--org-id", org.OrgID, "--name", "thermal-runaway-saddle-v31")
	var sosCx domain.SOSBarrierProofRecord
	if err := json.Unmarshal([]byte(sosCxOut), &sosCx); err != nil {
		t.Fatalf("unmarshal sos-counterexample-drill: %v\n%s", err, sosCxOut)
	}
	if sosCx.Verdict != "BLOCKED_POLYNOMIAL_COUNTEREXAMPLE_FOUND" || sosCx.GateCertified || sosCx.CounterexampleValue >= 0 {
		t.Fatalf("expected BLOCKED_POLYNOMIAL_COUNTEREXAMPLE_FOUND, got %+v", sosCx)
	}

	sosSingOut := runCLI("sos-singular-drill", "--org-id", org.OrgID, "--name", "boundary-singular-gram-v31")
	var sosSing domain.SOSBarrierProofRecord
	if err := json.Unmarshal([]byte(sosSingOut), &sosSing); err != nil {
		t.Fatalf("unmarshal sos-singular-drill: %v\n%s", err, sosSingOut)
	}
	if sosSing.Verdict != "DEGRADED_BOUNDARY_NEAR_SINGULAR_GRAM" || !sosSing.GateCertified {
		t.Fatalf("expected DEGRADED_BOUNDARY_NEAR_SINGULAR_GRAM, got %+v", sosSing)
	}

	sosOKOut := runCLI("sos-certify", "--org-id", org.OrgID, "--name", "prod-thermal-cpu-sos-barrier-v31")
	var sosOK domain.SOSBarrierProofRecord
	if err := json.Unmarshal([]byte(sosOKOut), &sosOK); err != nil {
		t.Fatalf("unmarshal sos-certify: %v\n%s", err, sosOKOut)
	}
	if sosOK.Verdict != "CERTIFIED_SOS_GRAM_PSD_WITNESS" || !sosOK.GateCertified || !sosOK.CholeskySucceeded {
		t.Fatalf("expected CERTIFIED_SOS_GRAM_PSD_WITNESS, got %+v", sosOK)
	}
	sosListOut := runCLI("sos-list", "--org-id", org.OrgID)
	if !strings.Contains(sosListOut, sosOK.ProofID) || !strings.Contains(sosListOut, sosCx.ProofID) {
		t.Fatalf("expected sos-list to include proofs:\n%s", sosListOut)
	}

	// =========================================================================
	// PILLAR 3: Ville's Inequality Martingale e-Process Canary Gate (/observability)
	// =========================================================================
	epRejOut := runCLI("eprocess-reject-drill", "--org-id", org.OrgID, "--label", "canary-regression-ville-halt-v31")
	var epRej domain.EProcessMartingaleRecord
	if err := json.Unmarshal([]byte(epRejOut), &epRej); err != nil {
		t.Fatalf("unmarshal eprocess-reject-drill: %v\n%s", err, epRejOut)
	}
	if epRej.Verdict != "REJECTED_VILLE_SUPERMARTINGALE_THRESHOLD" || epRej.GateHealthy || epRej.MaxWealthReached < 20.0 {
		t.Fatalf("expected REJECTED_VILLE_SUPERMARTINGALE_THRESHOLD, got %+v", epRej)
	}

	epDriftOut := runCLI("eprocess-drift-drill", "--org-id", org.OrgID, "--label", "canary-subthreshold-drift-v31")
	var epDrift domain.EProcessMartingaleRecord
	if err := json.Unmarshal([]byte(epDriftOut), &epDrift); err != nil {
		t.Fatalf("unmarshal eprocess-drift-drill: %v\n%s", err, epDriftOut)
	}
	if epDrift.Verdict != "WARN_WEALTH_ACCUMULATING_DRIFT" || !epDrift.GateHealthy {
		t.Fatalf("expected WARN_WEALTH_ACCUMULATING_DRIFT, got %+v", epDrift)
	}

	epOKOut := runCLI("eprocess-gate", "--org-id", org.OrgID, "--label", "prod-anytime-safe-canary-v31")
	var epOK domain.EProcessMartingaleRecord
	if err := json.Unmarshal([]byte(epOKOut), &epOK); err != nil {
		t.Fatalf("unmarshal eprocess-gate: %v\n%s", err, epOKOut)
	}
	if epOK.Verdict != "CERTIFIED_ANYTIME_SAFE_MARTINGALE" || !epOK.GateHealthy {
		t.Fatalf("expected CERTIFIED_ANYTIME_SAFE_MARTINGALE, got %+v", epOK)
	}
	epListOut := runCLI("eprocess-list", "--org-id", org.OrgID)
	if !strings.Contains(epListOut, epOK.GateID) || !strings.Contains(epListOut, epRej.GateID) {
		t.Fatalf("expected eprocess-list to include gates:\n%s", epListOut)
	}

	// =========================================================================
	// PILLAR 4: Bondareva-Shapley Core & Nucleolus Cost-Sharing (/billing)
	// =========================================================================
	ccDefOut := runCLI("coalition-defect-drill", "--org-id", org.OrgID, "--name", "flat-split-subsidy-defect-v31")
	var ccDef domain.CoreCoalitionAllocationRecord
	if err := json.Unmarshal([]byte(ccDefOut), &ccDef); err != nil {
		t.Fatalf("unmarshal coalition-defect-drill: %v\n%s", err, ccDefOut)
	}
	if ccDef.Verdict != "BLOCKED_SUBCOALITION_DEFECTION_SUBSIDY" || ccDef.GateStable || ccDef.BlockingCoalitionsCount < 1 {
		t.Fatalf("expected BLOCKED_SUBCOALITION_DEFECTION_SUBSIDY, got %+v", ccDef)
	}

	ccLCOut := runCLI("coalition-leastcore-drill", "--org-id", org.OrgID, "--name", "chassis-step-empty-core-v31")
	var ccLC domain.CoreCoalitionAllocationRecord
	if err := json.Unmarshal([]byte(ccLCOut), &ccLC); err != nil {
		t.Fatalf("unmarshal coalition-leastcore-drill: %v\n%s", err, ccLCOut)
	}
	if ccLC.Verdict != "WARN_EMPTY_CORE_LEAST_CORE_EPSILON" || !ccLC.GateStable || ccLC.LeastCoreEpsilonCents <= 0 {
		t.Fatalf("expected WARN_EMPTY_CORE_LEAST_CORE_EPSILON, got %+v", ccLC)
	}

	ccOKOut := runCLI("coalition-solve", "--org-id", org.OrgID, "--name", "prod-submodular-core-nucleolus-v31")
	var ccOK domain.CoreCoalitionAllocationRecord
	if err := json.Unmarshal([]byte(ccOKOut), &ccOK); err != nil {
		t.Fatalf("unmarshal coalition-solve: %v\n%s", err, ccOKOut)
	}
	if ccOK.Verdict != "CERTIFIED_CORE_STABLE_NUCLEOLUS" || !ccOK.GateStable || !ccOK.AllocationInCore {
		t.Fatalf("expected CERTIFIED_CORE_STABLE_NUCLEOLUS, got %+v", ccOK)
	}
	ccListOut := runCLI("coalition-list", "--org-id", org.OrgID)
	if !strings.Contains(ccListOut, ccOK.AllocationID) || !strings.Contains(ccListOut, ccDef.AllocationID) {
		t.Fatalf("expected coalition-list to include allocations:\n%s", ccListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V31 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave27#RamadgeSOSVilleCore!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave27-dr-restored"), snapBytes, "Wave27#RamadgeSOSVilleCore!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableRamadgeSupervisorProofs,
		domain.TableSOSBarrierProofs,
		domain.TableEProcessMartingales,
		domain.TableCoreCoalitionAllocations,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 27 Migration v31 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave27-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: Ramadge-Wonham + accessible tabs (focusgroup="tablist nomemory", hidden="until-found", zero panel padding)
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("ramadge-supervisor-section")
	rwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('ramadge-supervisor-section');
		const widget = sec?.querySelector('[data-rf-tabs]');
		const tablist = widget?.querySelector('[focusgroup="tablist nomemory"]');
		const tabs = tablist ? [...tablist.querySelectorAll('button')] : [];
		const panels = widget ? [...widget.querySelectorAll('[role="tabpanel"]')] : [];
		const noAriaControls = tabs.length === 3 && tabs.every(t => !t.hasAttribute('aria-controls'));
		const panelZeroPadding = panels.length === 3 && panels.every(p => getComputedStyle(p).paddingTop === '0px' && getComputedStyle(p).borderTopWidth === '0px');
		// Click tab 2 (Controllable Gate) and verify selection + focusgroupstart + hidden="until-found" sync
		tabs[1]?.click();
		const switchedOK = tabs[1]?.getAttribute('aria-selected') === 'true' && tabs[1]?.hasAttribute('focusgroupstart') && !panels[1]?.hidden && panels[0]?.getAttribute('hidden') === 'until-found';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SUPREMAL_CONTROLLABLE_SUPERVISOR'),
			hasTrimWarn: sec?.innerText.includes('WARN_RESTRICTED_NONBLOCKING_TRIM'),
			hasUnctrlBlk: sec?.innerText.includes('BLOCKED_UNCONTROLLABLE_BAD_REACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			noAriaControls,
			panelZeroPadding,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTrimWarn":true`,
		`"hasUnctrlBlk":true`,
		`"hasHostRPC":true`,
		`"noAriaControls":true`,
		`"panelZeroPadding":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(rwUI, want) {
			t.Fatalf("missing %s in Ramadge-Wonham UI check on /deployments: %s", want, rwUI)
		}
	}
	saveShot("after-wave27-deployments-ramadge-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments ramadge")

	// 2. /servers: SOS Positivstellensatz + searchable hidden="until-found" panel + beforematch sync
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("sosprog-barrier-section")
	sosUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sosprog-barrier-section');
		const panel = sec?.querySelector('.rf-searchable-panel');
		const btn = panel ? sec?.querySelector('button[command="--toggle-found-panel"][commandfor="' + panel.id + '"]') : null;
		const initiallyUntilFound = panel?.getAttribute('hidden') === 'until-found' && getComputedStyle(panel).display !== 'none';
		// Dispatch synthetic beforematch (simulating find-in-page match) and verify aria-expanded syncs to "true"
		panel?.dispatchEvent(new Event('beforematch', { bubbles: true }));
		const beforematchSynced = btn?.getAttribute('aria-expanded') === 'true';
		// Also toggle open via button so screenshot displays SOS decomposition
		if (panel?.hasAttribute('hidden')) btn?.click();
		const openedOK = !panel?.hasAttribute('hidden') && btn?.getAttribute('aria-expanded') === 'true';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SOS_GRAM_PSD_WITNESS'),
			hasNearSing: sec?.innerText.includes('DEGRADED_BOUNDARY_NEAR_SINGULAR_GRAM'),
			hasCxBlocked: sec?.innerText.includes('BLOCKED_POLYNOMIAL_COUNTEREXAMPLE_FOUND'),
			initiallyUntilFound,
			beforematchSynced,
			openedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasNearSing":true`,
		`"hasCxBlocked":true`,
		`"initiallyUntilFound":true`,
		`"beforematchSynced":true`,
		`"openedOK":true`,
	} {
		if !strings.Contains(sosUI, want) {
			t.Fatalf("missing %s in SOS Barrier UI check on /servers: %s", want, sosUI)
		}
	}
	saveShot("after-wave27-servers-sosprog-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers sosprog")

	// 3. /observability: Ville Martingale e-Process + styled <progress> bar
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("eprocess-ville-section")
	epUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('eprocess-ville-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w27-ville-bar')] : [];
		const allLabeledAndEmpty = bars.length === 3 && bars.every(b =>
			b.textContent.trim() === '' &&
			!b.hasAttribute('tabindex') &&
			Boolean(document.querySelector('label[for="' + b.id + '"]')) &&
			getComputedStyle(b).appearance === 'none'
		);
		return JSON.stringify({
			hasSafe: sec?.innerText.includes('CERTIFIED_ANYTIME_SAFE_MARTINGALE'),
			hasDrift: sec?.innerText.includes('WARN_WEALTH_ACCUMULATING_DRIFT'),
			hasRejected: sec?.innerText.includes('REJECTED_VILLE_SUPERMARTINGALE_THRESHOLD'),
			allLabeledAndEmpty,
		});
	})()`)
	for _, want := range []string{
		`"hasSafe":true`,
		`"hasDrift":true`,
		`"hasRejected":true`,
		`"allLabeledAndEmpty":true`,
	} {
		if !strings.Contains(epUI, want) {
			t.Fatalf("missing %s in Ville e-Process UI check on /observability: %s", want, epUI)
		}
	}
	saveShot("after-wave27-observability-eprocess-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability eprocess")

	// 4. /billing: Bondareva-Shapley Core & Nucleolus + declarative custom button commands (--coalition-*)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("corecoalition-nucleolus-section")
	ccUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('corecoalition-nucleolus-section');
		const box = sec?.querySelector('.rf-w27-coalition-box');
		const tightBtn = box?.querySelector('button[command="--coalition-filter-tight"]');
		const allBtn = box?.querySelector('button[command="--coalition-filter-all"]');
		tightBtn?.click();
		const filteredOK = box?.dataset.filterMode === 'tight' && tightBtn?.getAttribute('aria-pressed') === 'true' && allBtn?.getAttribute('aria-pressed') === 'false';
		const statusTxt = box?.querySelector('[data-coalition-filter-status]')?.textContent || '';
		// Test form preset custom command too
		const presetBtn = sec?.querySelector('button[command="--coalition-preset-leastcore"]');
		presetBtn?.click();
		const selVal = document.getElementById('cc-preset')?.value || '';
		return JSON.stringify({
			hasCoreOK: sec?.innerText.includes('CERTIFIED_CORE_STABLE_NUCLEOLUS'),
			hasLeastCore: sec?.innerText.includes('WARN_EMPTY_CORE_LEAST_CORE_EPSILON'),
			hasDefection: sec?.innerText.includes('BLOCKED_SUBCOALITION_DEFECTION_SUBSIDY'),
			filteredOK,
			statusUpdated: statusTxt.includes('Filtered to'),
			presetSynced: selVal === 'empty_core_positive_least_core_epsilon' && presetBtn?.getAttribute('aria-pressed') === 'true',
		});
	})()`)
	for _, want := range []string{
		`"hasCoreOK":true`,
		`"hasLeastCore":true`,
		`"hasDefection":true`,
		`"filteredOK":true`,
		`"statusUpdated":true`,
		`"presetSynced":true`,
	} {
		if !strings.Contains(ccUI, want) {
			t.Fatalf("missing %s in CoreCoalition UI check on /billing: %s", want, ccUI)
		}
	}
	saveShot("after-wave27-billing-corecoalition-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing corecoalition")

	// Mobile 390x844 captures + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("ramadge-supervisor-section")
	saveShot("after-wave27-deployments-ramadge-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments ramadge")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("sosprog-barrier-section")
	saveShot("after-wave27-servers-sosprog-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers sosprog")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("eprocess-ville-section")
	saveShot("after-wave27-observability-eprocess-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability eprocess")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("corecoalition-nucleolus-section")
	saveShot("after-wave27-billing-corecoalition-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing corecoalition")

	cdp.assertZeroBrowserErrors(t)
}
