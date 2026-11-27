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

func TestWave47TarjanBridgeKargerMinCutSYMMLQAndGoldenSection(t *testing.T) {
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
		"wave47-admin@firstprinciplelab.test",
		"Tarjan Bridge, Stoer-Karger, SYMMLQ & Golden-Section Architect",
		"FirstPrinciple#2026!",
		"First Principle 411-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "tarjan-karger-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave47-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave47-cli")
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
	repoDir := filepath.Join(baseDir, "wave47-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave47-tarjan-karger-api", "fpl/wave47-tarjan-karger-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 47 Tarjan Bridge, Stoer-Karger, SYMMLQ & Golden-Section", "Lowlink SPOF, Global Min-Cut, Paige-Saunders SYMMLQ & Kiefer-Fibonacci")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "tarjan-karger-edge-service",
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
		Name:             "Tarjan Karger Production",
		Kind:             "production",
		Domain:           "wave47.tarjan.local",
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
	// PILLAR 1: Tarjan O(V + E) DFS Lowlink Articulation & Bridge (/servers + HostAgent)
	// =========================================================================
	tbBrkOut := runCLI("tarjanbridge-isthmus-drill", "--org-id", org.OrgID, "--name", "spine-isthmus-50pct-tjb-v51")
	var tbBrk domain.TarjanBridgeProofRecord
	if err := json.Unmarshal([]byte(tbBrkOut), &tbBrk); err != nil {
		t.Fatalf("unmarshal tarjanbridge-isthmus-drill: %v\n%s", err, tbBrkOut)
	}
	if tbBrk.Verdict != "VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH" || tbBrk.GateTarjanBridgeSafe || !tbBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH on HostAgent, got %+v", tbBrk)
	}

	tbWrnOut := runCLI("tarjanbridge-leaf-drill", "--org-id", org.OrgID, "--name", "leaf-tether-88pct-tjb-v51")
	var tbWrn domain.TarjanBridgeProofRecord
	if err := json.Unmarshal([]byte(tbWrnOut), &tbWrn); err != nil {
		t.Fatalf("unmarshal tarjanbridge-leaf-drill: %v\n%s", err, tbWrnOut)
	}
	if tbWrn.Verdict != "WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED" || !tbWrn.GateTarjanBridgeSafe || !tbWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED on HostAgent, got %+v", tbWrn)
	}

	tbOKOut := runCLI("tarjanbridge-certify", "--org-id", org.OrgID, "--name", "prod-8host-2ecc-tjb-v51")
	var tbOK domain.TarjanBridgeProofRecord
	if err := json.Unmarshal([]byte(tbOKOut), &tbOK); err != nil {
		t.Fatalf("unmarshal tarjanbridge-certify: %v\n%s", err, tbOKOut)
	}
	if tbOK.Verdict != "CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF" || !tbOK.GateTarjanBridgeSafe || !tbOK.HostAgentVerified || !tbOK.LowlinkDeletionVerified {
		t.Fatalf("expected CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF on HostAgent, got %+v", tbOK)
	}
	tbListOut := runCLI("tarjanbridge-list", "--org-id", org.OrgID)
	if !strings.Contains(tbListOut, tbOK.ProofID) || !strings.Contains(tbListOut, tbBrk.ProofID) {
		t.Fatalf("expected tarjanbridge-list to include proofs:\n%s", tbListOut)
	}

	// =========================================================================
	// PILLAR 2: Stoer-Wagner + Karger-Stein Global Min-Cut (/networking + HostAgent)
	// =========================================================================
	kcBrkOut := runCLI("kargermincut-breach-drill", "--org-id", org.OrgID, "--name", "thin-tat-42g-kmc-v51")
	var kcBrk domain.KargerMinCutProofRecord
	if err := json.Unmarshal([]byte(kcBrkOut), &kcBrk); err != nil {
		t.Fatalf("unmarshal kargermincut-breach-drill: %v\n%s", err, kcBrkOut)
	}
	if kcBrk.Verdict != "VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR" || kcBrk.GateMinCutSafe || !kcBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR on HostAgent, got %+v", kcBrk)
	}

	kcWrnOut := runCLI("kargermincut-bottleneck-drill", "--org-id", org.OrgID, "--name", "bisect-108g-tight-kmc-v51")
	var kcWrn domain.KargerMinCutProofRecord
	if err := json.Unmarshal([]byte(kcWrnOut), &kcWrn); err != nil {
		t.Fatalf("unmarshal kargermincut-bottleneck-drill: %v\n%s", err, kcWrnOut)
	}
	if kcWrn.Verdict != "WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR" || !kcWrn.GateMinCutSafe || !kcWrn.HostAgentVerified {
		t.Fatalf("expected WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR on HostAgent, got %+v", kcWrn)
	}

	kcOKOut := runCLI("kargermincut-certify", "--org-id", org.OrgID, "--name", "prod-6pop-140g-kmc-v51")
	var kcOK domain.KargerMinCutProofRecord
	if err := json.Unmarshal([]byte(kcOKOut), &kcOK); err != nil {
		t.Fatalf("unmarshal kargermincut-certify: %v\n%s", err, kcOKOut)
	}
	if kcOK.Verdict != "CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT" || !kcOK.GateMinCutSafe || !kcOK.HostAgentVerified || !kcOK.StoerKargerAgreementOK {
		t.Fatalf("expected CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT on HostAgent, got %+v", kcOK)
	}
	kcListOut := runCLI("kargermincut-list", "--org-id", org.OrgID)
	if !strings.Contains(kcListOut, kcOK.ProofID) || !strings.Contains(kcListOut, kcBrk.ProofID) {
		t.Fatalf("expected kargermincut-list to include proofs:\n%s", kcListOut)
	}

	// =========================================================================
	// PILLAR 3: Paige-Saunders SYMMLQ Lanczos-LQ Error Minimizer (/observability)
	// =========================================================================
	sqBrkOut := runCLI("symmlq-singular-drill", "--org-id", org.OrgID, "--name", "singular-null-slq-v51")
	var sqBrk domain.SYMMLQScanRecord
	if err := json.Unmarshal([]byte(sqBrkOut), &sqBrk); err != nil {
		t.Fatalf("unmarshal symmlq-singular-drill: %v\n%s", err, sqBrkOut)
	}
	if sqBrk.Verdict != "VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION" || sqBrk.GateSYMMLQSafe {
		t.Fatalf("expected VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION, got %+v", sqBrk)
	}

	sqWrnOut := runCLI("symmlq-pivot-drill", "--org-id", org.OrgID, "--name", "zero-pivot-kappa144-slq-v51")
	var sqWrn domain.SYMMLQScanRecord
	if err := json.Unmarshal([]byte(sqWrnOut), &sqWrn); err != nil {
		t.Fatalf("unmarshal symmlq-pivot-drill: %v\n%s", err, sqWrnOut)
	}
	if sqWrn.Verdict != "WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA" || !sqWrn.GateSYMMLQSafe || sqWrn.NearZeroPivotsBypassed < 1 {
		t.Fatalf("expected WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA, got %+v", sqWrn)
	}

	sqOKOut := runCLI("symmlq-scan", "--org-id", org.OrgID, "--name", "prod-6state-lq-slq-v51")
	var sqOK domain.SYMMLQScanRecord
	if err := json.Unmarshal([]byte(sqOKOut), &sqOK); err != nil {
		t.Fatalf("unmarshal symmlq-scan: %v\n%s", err, sqOKOut)
	}
	if sqOK.Verdict != "CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED" || !sqOK.GateSYMMLQSafe || !sqOK.MonotoneErrorNormVerified {
		t.Fatalf("expected CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED, got %+v", sqOK)
	}
	sqListOut := runCLI("symmlq-list", "--org-id", org.OrgID)
	if !strings.Contains(sqListOut, sqOK.ScanID) || !strings.Contains(sqListOut, sqBrk.ScanID) {
		t.Fatalf("expected symmlq-list to include scans:\n%s", sqListOut)
	}

	// =========================================================================
	// PILLAR 4: phi-Golden-Section & Kiefer-Fibonacci Tariff Solver (/billing)
	// =========================================================================
	gdBrkOut := runCLI("goldensection-surge-drill", "--org-id", org.OrgID, "--name", "surge-748-breach-gds-v51")
	var gdBrk domain.GoldenSectionPlanRecord
	if err := json.Unmarshal([]byte(gdBrkOut), &gdBrk); err != nil {
		t.Fatalf("unmarshal goldensection-surge-drill: %v\n%s", err, gdBrkOut)
	}
	if gdBrk.Verdict != "VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH" || gdBrk.GateGoldenSectionSafe {
		t.Fatalf("expected VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH, got %+v", gdBrk)
	}

	gdWrnOut := runCLI("goldensection-kink-drill", "--org-id", org.OrgID, "--name", "vkink-504-ceiling-gds-v51")
	var gdWrn domain.GoldenSectionPlanRecord
	if err := json.Unmarshal([]byte(gdWrnOut), &gdWrn); err != nil {
		t.Fatalf("unmarshal goldensection-kink-drill: %v\n%s", err, gdWrnOut)
	}
	if gdWrn.Verdict != "WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING" || !gdWrn.GateGoldenSectionSafe {
		t.Fatalf("expected WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING, got %+v", gdWrn)
	}

	gdOKOut := runCLI("goldensection-solve", "--org-id", org.OrgID, "--name", "prod-4tier-tau-gds-v51")
	var gdOK domain.GoldenSectionPlanRecord
	if err := json.Unmarshal([]byte(gdOKOut), &gdOK); err != nil {
		t.Fatalf("unmarshal goldensection-solve: %v\n%s", err, gdOKOut)
	}
	if gdOK.Verdict != "CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL" || !gdOK.GateGoldenSectionSafe || !gdOK.FibonacciCrossCheckOK {
		t.Fatalf("expected CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL, got %+v", gdOK)
	}
	gdListOut := runCLI("goldensection-list", "--org-id", org.OrgID)
	if !strings.Contains(gdListOut, gdOK.PlanID) || !strings.Contains(gdListOut, gdBrk.PlanID) {
		t.Fatalf("expected goldensection-list to include plans:\n%s", gdListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V51 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave47#TarjanBridgeKargerSYMMLQGolden!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave47-dr-restored"), snapBytes, "Wave47#TarjanBridgeKargerSYMMLQGolden!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTarjanBridgeProofs,
		domain.TableKargerMinCutProofs,
		domain.TableSYMMLQScans,
		domain.TableGoldenSectionPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 47 Migration v51 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave47-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: TarjanBridge + size-aware-styling + visually-stable-mixed-fonts + content-based-styling (:has([data-host-rpc-badge]))
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tarjanbridge-lowlink-section")
	tbUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tarjanbridge-lowlink-section');
		const mixedP = sec?.querySelector('p.rf-w47-mixed-copy');
		const fontAdjustVal = mixedP ? getComputedStyle(mixedP).fontSizeAdjust : 'none';
		const fontAdjustOK = mixedP ? (!CSS.supports('font-size-adjust', 'from-font') || (fontAdjustVal !== 'none' && parseFloat(fontAdjustVal) > 0)) : false;
		const cont = sec?.querySelector('.rf-w47-proof-container');
		const head = cont?.querySelector('.rf-w47-proof-head');
		const sizeAwareDesktopOK = Boolean(cont && getComputedStyle(cont).containerType === 'inline-size' && head && getComputedStyle(head).flexDirection === 'row');
		const shell = cont?.querySelector('.rf-w47-proof-shell');
		const contentHasRPCOK = Boolean(shell && shell.querySelector('[data-host-rpc-badge]') && getComputedStyle(shell).borderLeftColor === 'rgb(2, 132, 199)');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF'),
			hasWarn: sec?.innerText.includes('WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED'),
			hasBreach: sec?.innerText.includes('VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			fontAdjustOK,
			sizeAwareDesktopOK,
			contentHasRPCOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"fontAdjustOK":true`,
		`"sizeAwareDesktopOK":true`,
		`"contentHasRPCOK":true`,
	} {
		if !strings.Contains(tbUI, want) {
			t.Fatalf("missing %s in TarjanBridge UI check on /servers: %s", want, tbUI)
		}
	}
	saveShot("after-wave47-servers-tarjanbridge-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers tarjanbridge")

	// 2. /networking: KargerMinCut + range slider + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kargermincut-global-section")
	kcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kargermincut-global-section');
		const tab0 = document.getElementById('kmc-tab-pop-0');
		const tab1 = document.getElementById('kmc-tab-cut-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT'),
			hasWarn: sec?.innerText.includes('WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR'),
			hasBreach: sec?.innerText.includes('VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(kcUI, want) {
			t.Fatalf("missing %s in KargerMinCut UI check on /networking: %s", want, kcUI)
		}
	}
	saveShot("after-wave47-networking-kargermincut-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking kargermincut")

	// 3. /observability: SYMMLQ + toolbar + toggletip + sortable-table + :not(:has([data-host-rpc-badge])) neutral shell
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("symmlq-lanczos-section")
	sqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('symmlq-lanczos-section');
		const shell = sec?.querySelector('.rf-w47-proof-shell');
		const neutralNoRPC = Boolean(shell && !shell.querySelector('[data-host-rpc-badge]') && getComputedStyle(shell).borderLeftColor === 'rgb(100, 116, 139)');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="near_zero_lanczos_pivot_high_kappa_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('slq-preset')?.value === 'near_zero_lanczos_pivot_high_kappa_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="slq-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('slq-table-0');
		const eigBtn = tbl?.querySelector('thead th[data-sort-label="Eigen Spectrum"] button[command="--sort"]');
		eigBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION'),
			neutralNoRPC,
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"neutralNoRPC":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(sqUI, want) {
			t.Fatalf("missing %s in SYMMLQ UI check on /observability: %s", want, sqUI)
		}
	}
	saveShot("after-wave47-observability-symmlq-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability symmlq")

	// 4. /billing: GoldenSection + progress-ring + progress bars + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("goldensection-lattice-section")
	gdUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('goldensection-lattice-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING'),
			hasBreach: sec?.innerText.includes('VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH'),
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
		if !strings.Contains(gdUI, want) {
			t.Fatalf("missing %s in GoldenSection UI check on /billing: %s", want, gdUI)
		}
	}
	saveShot("after-wave47-billing-goldensection-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing goldensection")

	// Mobile 390x844 captures + @container stacked proof header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tarjanbridge-lowlink-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#tarjanbridge-lowlink-section .rf-w47-proof-head');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected .rf-w47-proof-head to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave47-servers-tarjanbridge-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers tarjanbridge")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kargermincut-global-section")
	saveShot("after-wave47-networking-kargermincut-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking kargermincut")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("symmlq-lanczos-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#symmlq-lanczos-section table.rf-w47-table-slq');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected SYMMLQ table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave47-observability-symmlq-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability symmlq")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("goldensection-lattice-section")
	saveShot("after-wave47-billing-goldensection-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing goldensection")

	cdp.assertZeroBrowserErrors(t)
}
