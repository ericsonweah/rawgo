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

func TestWave60ShiftOrPatriciaTrieBPlusTreeAndTanhSinh(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave60-admin@firstprinciplelab.test",
		"Shift-Or, PATRICIA, B+ Tree & Tanh-Sinh Architect",
		"FirstPrinciple#2026!",
		"First Principle 463-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "shiftor-patricia-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave60-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave60-cli")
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
	repoDir := filepath.Join(baseDir, "wave60-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave60-shiftor-patricia-api", "fpl/wave60-shiftor-patricia-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 60 ShiftOr, PatriciaTrie, BPlusTree & TanhSinh", "463 Primitives: Shift-Or 64-Bit, PATRICIA Crit-Bit Trie, Linked-Leaf B+ Tree & Takahasi-Mori Tanh-Sinh")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "shiftor-patricia-edge-service",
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
		Name:             "ShiftOr Patricia Prod",
		Kind:             "production",
		Domain:           "wave60.shiftorpatricia.local",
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
	// PILLAR 1 (460th Primitive): Shift-Or Bit-Parallel Certifier (/servers + HostAgent)
	// =========================================================================
	soBrkOut := runCLI("shiftor-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-frame-sho-v64")
	var soBrk domain.ShiftOrProofRecord
	if err := json.Unmarshal([]byte(soBrkOut), &soBrk); err != nil {
		t.Fatalf("unmarshal shiftor-tamper-drill: %v\n%s", err, soBrkOut)
	}
	if soBrk.Verdict != "BREACH_SHIFTOR_CRITICAL_TAMPER_SIGNATURE" || soBrk.GateShiftOrSafe || !soBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_SHIFTOR_CRITICAL_TAMPER_SIGNATURE on HostAgent, got %+v", soBrk)
	}

	soWrnOut := runCLI("shiftor-drift-drill", "--org-id", org.OrgID, "--name", "drift-mask-sho-v64")
	var soWrn domain.ShiftOrProofRecord
	if err := json.Unmarshal([]byte(soWrnOut), &soWrn); err != nil {
		t.Fatalf("unmarshal shiftor-drift-drill: %v\n%s", err, soWrnOut)
	}
	if soWrn.Verdict != "WARN_SHIFTOR_DRIFT_NEAR_CAP" || !soWrn.GateShiftOrSafe || !soWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SHIFTOR_DRIFT_NEAR_CAP on HostAgent, got %+v", soWrn)
	}

	soOKOut := runCLI("shiftor-certify", "--org-id", org.OrgID, "--name", "prod-shiftor-scanner-v64")
	var soOK domain.ShiftOrProofRecord
	if err := json.Unmarshal([]byte(soOKOut), &soOK); err != nil {
		t.Fatalf("unmarshal shiftor-certify: %v\n%s", err, soOKOut)
	}
	if soOK.Verdict != "CERTIFIED_SHIFTOR_BITPARALLEL_CLEAN" || !soOK.GateShiftOrSafe || !soOK.HostAgentVerified || !soOK.BitMaskWidthBoundOK || !soOK.ZeroBranchWordOpsOK || !soOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_SHIFTOR_BITPARALLEL_CLEAN on HostAgent, got %+v", soOK)
	}
	soListOut := runCLI("shiftor-list", "--org-id", org.OrgID)
	if !strings.Contains(soListOut, soOK.ProofID) || !strings.Contains(soListOut, soBrk.ProofID) {
		t.Fatalf("expected shiftor-list to include proofs:\n%s", soListOut)
	}

	// =========================================================================
	// PILLAR 2: Morrison PATRICIA Crit-Bit Radix Trie (/networking + HostAgent)
	// =========================================================================
	ptBrkOut := runCLI("patriciatrie-breach-drill", "--org-id", org.OrgID, "--name", "split-storm-pat-v64")
	var ptBrk domain.PatriciaTrieProofRecord
	if err := json.Unmarshal([]byte(ptBrkOut), &ptBrk); err != nil {
		t.Fatalf("unmarshal patriciatrie-breach-drill: %v\n%s", err, ptBrkOut)
	}
	if ptBrk.Verdict != "BREACH_PATRICIA_SPLIT_BUDGET_EXCEEDED" || ptBrk.GatePatriciaSafe || !ptBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_PATRICIA_SPLIT_BUDGET_EXCEEDED on HostAgent, got %+v", ptBrk)
	}

	ptWrnOut := runCLI("patriciatrie-depth-drill", "--org-id", org.OrgID, "--name", "nested-cidr-pat-v64")
	var ptWrn domain.PatriciaTrieProofRecord
	if err := json.Unmarshal([]byte(ptWrnOut), &ptWrn); err != nil {
		t.Fatalf("unmarshal patriciatrie-depth-drill: %v\n%s", err, ptWrnOut)
	}
	if ptWrn.Verdict != "WARN_PATRICIA_BITTEST_DEPTH_NEAR_CAP" || !ptWrn.GatePatriciaSafe || !ptWrn.HostAgentVerified {
		t.Fatalf("expected WARN_PATRICIA_BITTEST_DEPTH_NEAR_CAP on HostAgent, got %+v", ptWrn)
	}

	ptOKOut := runCLI("patriciatrie-certify", "--org-id", org.OrgID, "--name", "prod-interpop-pat-v64")
	var ptOK domain.PatriciaTrieProofRecord
	if err := json.Unmarshal([]byte(ptOKOut), &ptOK); err != nil {
		t.Fatalf("unmarshal patriciatrie-certify: %v\n%s", err, ptOKOut)
	}
	if ptOK.Verdict != "CERTIFIED_PATRICIA_CRITBIT_LPM_OPTIMAL" || !ptOK.GatePatriciaSafe || !ptOK.HostAgentVerified || !ptOK.StrictCritBitMonotoneOK || !ptOK.ZeroUnaryBranchNodesOK || !ptOK.LinearOracleLPMAgreementOK {
		t.Fatalf("expected CERTIFIED_PATRICIA_CRITBIT_LPM_OPTIMAL on HostAgent, got %+v", ptOK)
	}
	ptListOut := runCLI("patriciatrie-list", "--org-id", org.OrgID)
	if !strings.Contains(ptListOut, ptOK.ProofID) || !strings.Contains(ptListOut, ptBrk.ProofID) {
		t.Fatalf("expected patriciatrie-list to include proofs:\n%s", ptListOut)
	}

	// =========================================================================
	// PILLAR 3: Bayer-McCreight Linked-Leaf B+ Tree Range Index (/observability)
	// =========================================================================
	bpBrkOut := runCLI("bplustree-breach-drill", "--org-id", org.OrgID, "--name", "window-breach-bpt-v64")
	var bpBrk domain.BPlusTreeScanRecord
	if err := json.Unmarshal([]byte(bpBrkOut), &bpBrk); err != nil {
		t.Fatalf("unmarshal bplustree-breach-drill: %v\n%s", err, bpBrkOut)
	}
	if bpBrk.Verdict != "BREACH_BPLUSTREE_WINDOW_ANOMALY_CAP" || bpBrk.GateBPlusSafe {
		t.Fatalf("expected BREACH_BPLUSTREE_WINDOW_ANOMALY_CAP, got %+v", bpBrk)
	}

	bpWrnOut := runCLI("bplustree-split-drill", "--org-id", org.OrgID, "--name", "split-warn-bpt-v64")
	var bpWrn domain.BPlusTreeScanRecord
	if err := json.Unmarshal([]byte(bpWrnOut), &bpWrn); err != nil {
		t.Fatalf("unmarshal bplustree-split-drill: %v\n%s", err, bpWrnOut)
	}
	if bpWrn.Verdict != "WARN_BPLUSTREE_SPLIT_CHURN_NEAR_CAP" || !bpWrn.GateBPlusSafe {
		t.Fatalf("expected WARN_BPLUSTREE_SPLIT_CHURN_NEAR_CAP, got %+v", bpWrn)
	}

	bpOKOut := runCLI("bplustree-scan", "--org-id", org.OrgID, "--name", "prod-bplustree-index-v64")
	var bpOK domain.BPlusTreeScanRecord
	if err := json.Unmarshal([]byte(bpOKOut), &bpOK); err != nil {
		t.Fatalf("unmarshal bplustree-scan: %v\n%s", err, bpOKOut)
	}
	if bpOK.Verdict != "CERTIFIED_BPLUSTREE_RANGE_INDEX_CLEAN" || !bpOK.GateBPlusSafe || !bpOK.UniformLeafDepthOK || !bpOK.NodeOccupancyBoundsOK || !bpOK.LinkedLeafRangeExactOK {
		t.Fatalf("expected CERTIFIED_BPLUSTREE_RANGE_INDEX_CLEAN, got %+v", bpOK)
	}
	bpListOut := runCLI("bplustree-list", "--org-id", org.OrgID)
	if !strings.Contains(bpListOut, bpOK.ScanID) || !strings.Contains(bpListOut, bpBrk.ScanID) {
		t.Fatalf("expected bplustree-list to include scans:\n%s", bpListOut)
	}

	// =========================================================================
	// PILLAR 4: Takahasi-Mori Double-Exponential Tanh-Sinh Quadrature (/billing)
	// =========================================================================
	tsBrkOut := runCLI("tanhsinh-breach-drill", "--org-id", org.OrgID, "--name", "surge-cap-tsh-v64")
	var tsBrk domain.TanhSinhPlanRecord
	if err := json.Unmarshal([]byte(tsBrkOut), &tsBrk); err != nil {
		t.Fatalf("unmarshal tanhsinh-breach-drill: %v\n%s", err, tsBrkOut)
	}
	if tsBrk.Verdict != "BREACH_TANHSINH_BUDGET_EXCEEDED" || tsBrk.GateTanhSinhSafe {
		t.Fatalf("expected BREACH_TANHSINH_BUDGET_EXCEEDED, got %+v", tsBrk)
	}

	tsWrnOut := runCLI("tanhsinh-singularity-drill", "--org-id", org.OrgID, "--name", "coldstart-warn-tsh-v64")
	var tsWrn domain.TanhSinhPlanRecord
	if err := json.Unmarshal([]byte(tsWrnOut), &tsWrn); err != nil {
		t.Fatalf("unmarshal tanhsinh-singularity-drill: %v\n%s", err, tsWrnOut)
	}
	if tsWrn.Verdict != "WARN_TANHSINH_SPEND_NEAR_CAP" || !tsWrn.GateTanhSinhSafe {
		t.Fatalf("expected WARN_TANHSINH_SPEND_NEAR_CAP, got %+v", tsWrn)
	}

	tsOKOut := runCLI("tanhsinh-solve", "--org-id", org.OrgID, "--name", "prod-3pool-tsh-v64")
	var tsOK domain.TanhSinhPlanRecord
	if err := json.Unmarshal([]byte(tsOKOut), &tsOK); err != nil {
		t.Fatalf("unmarshal tanhsinh-solve: %v\n%s", err, tsOKOut)
	}
	if tsOK.Verdict != "CERTIFIED_TANHSINH_DOUBLE_EXP_OPTIMAL" || !tsOK.GateTanhSinhSafe || !tsOK.EndpointSingularityExactOK || !tsOK.AnalyticTariffExactOK || !tsOK.NestedLevelReuseOK {
		t.Fatalf("expected CERTIFIED_TANHSINH_DOUBLE_EXP_OPTIMAL, got %+v", tsOK)
	}
	tsListOut := runCLI("tanhsinh-list", "--org-id", org.OrgID)
	if !strings.Contains(tsListOut, tsOK.PlanID) || !strings.Contains(tsListOut, tsBrk.PlanID) {
		t.Fatalf("expected tanhsinh-list to include plans:\n%s", tsListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V64 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave60#ShiftOrPatriciaBPlusTanhSinh463!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave60-dr-restored"), snapBytes, "Wave60#ShiftOrPatriciaBPlusTanhSinh463!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableShiftOrProofs,
		domain.TablePatriciaTrieProofs,
		domain.TableBPlusTreeScans,
		domain.TableTanhSinhPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 60 Migration v64 table %s, got %v", tbl, drRep.TableRowCounts)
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
	cdp.call(t, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{
			{"name": "prefers-reduced-motion", "value": "no-preference"},
		},
	})
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave60-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Shift-Or (460th Primitive) + custom <progress> check
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("shiftor-bitmask-section")

	soUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('shiftor-bitmask-section');
		const bar = sec?.querySelector('progress.rf-w60-progress');
		const cs = bar ? getComputedStyle(bar) : null;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SHIFTOR_BITPARALLEL_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_SHIFTOR_DRIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_SHIFTOR_CRITICAL_TAMPER_SIGNATURE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			progressOK: Boolean(
				bar &&
				bar.textContent.trim() === '' &&
				cs.overflowX === 'clip' &&
				cs.containerType === 'inline-size'
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"progressOK":true`,
	} {
		if !strings.Contains(soUI, want) {
			t.Fatalf("missing %s in Shift-Or UI check on /servers: %s", want, soUI)
		}
	}
	saveShot("after-wave60-servers-shiftor-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers shiftor")

	// 2. /networking: Morrison PATRICIA Crit-Bit Radix Trie + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("patriciatrie-radix-section")
	ptUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('patriciatrie-radix-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PATRICIA_CRITBIT_LPM_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_PATRICIA_BITTEST_DEPTH_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_PATRICIA_SPLIT_BUDGET_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(ptUI, want) {
			t.Fatalf("missing %s in PatriciaTrie UI check on /networking: %s", want, ptUI)
		}
	}
	saveShot("after-wave60-networking-patriciatrie-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking patriciatrie")

	// 3. /observability: Bayer-McCreight Linked-Leaf B+ Tree + responsive-table check
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bplustree-range-section")
	bpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bplustree-range-section');
		const wrap = sec?.querySelector('.rf-w60-table-wrap');
		const thead = wrap?.querySelector('thead');
		const rowTh = wrap?.querySelector('tbody th');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BPLUSTREE_RANGE_INDEX_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_BPLUSTREE_SPLIT_CHURN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_BPLUSTREE_WINDOW_ANOMALY_CAP'),
			regionRoleOK: Boolean(
				wrap &&
				wrap.getAttribute('role') === 'region' &&
				wrap.getAttribute('tabindex') === '0' &&
				getComputedStyle(wrap).containerType === 'inline-size' &&
				thead && getComputedStyle(thead).position === 'sticky' &&
				rowTh && getComputedStyle(rowTh).position === 'sticky'
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"regionRoleOK":true`,
	} {
		if !strings.Contains(bpUI, want) {
			t.Fatalf("missing %s in BPlusTree UI check on /observability: %s", want, bpUI)
		}
	}
	saveShot("after-wave60-observability-bplustree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability bplustree")

	// 4. /billing: Takahasi-Mori Double-Exponential Tanh-Sinh Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("tanhsinh-doubleexp-section")
	tsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tanhsinh-doubleexp-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TANHSINH_DOUBLE_EXP_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_TANHSINH_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_TANHSINH_BUDGET_EXCEEDED'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(tsUI, want) {
			t.Fatalf("missing %s in TanhSinh UI check on /billing: %s", want, tsUI)
		}
	}
	saveShot("after-wave60-billing-tanhsinh-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing tanhsinh")

	// Mobile 390x844 captures + @container stacked responsive-table verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("shiftor-bitmask-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('sho-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target on 390x844 /servers shiftor")
	}
	saveShot("after-wave60-servers-shiftor-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers shiftor")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("patriciatrie-radix-section")
	saveShot("after-wave60-networking-patriciatrie-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking patriciatrie")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bplustree-range-section")
	stackedTableOK := cdp.evalString(t, `(() => {
		const thead = document.querySelector('#bplustree-range-section table.rf-w60-resp-table thead');
		const td2 = document.querySelector('#bplustree-range-section table.rf-w60-resp-table tbody td:nth-child(2)');
		return String(Boolean(
			thead && getComputedStyle(thead).display === 'none' &&
			td2 && getComputedStyle(td2, '::before').content.includes('Key Range')
		));
	})()`)
	if stackedTableOK != "true" {
		t.Fatalf("expected @container stacked responsive-table layout with ::before labels on 390x844 /observability")
	}
	saveShot("after-wave60-observability-bplustree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability bplustree")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("tanhsinh-doubleexp-section")
	saveShot("after-wave60-billing-tanhsinh-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing tanhsinh")

	cdp.assertZeroBrowserErrors(t)
}
