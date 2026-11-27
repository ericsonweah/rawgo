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

func TestWave24LinearLogicHInfinitySheafAndHyperProp(t *testing.T) {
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
		"wave24-admin@firstprinciplelab.test",
		"LinearLogic, H-Inf, Sheaf & HyperProp Architect",
		"FirstPrinciple#2026!",
		"First Principle Proof-Net & Cohomology Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "hinf-minimax-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave24-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave24-cli")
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
	repoDir := filepath.Join(baseDir, "wave24-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave24-proofnet-api", "fpl/wave24-proofnet-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 24 LinearLogic, HInf, Sheaf & HyperProp", "Proof-Nets, Minimax GARE, Sheaf Cohomology & HyperLTL 2-Safety")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "proofnet-edge-service",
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
		Name:             "ProofNet Production",
		Kind:             "production",
		Domain:           "wave24.proofnet.local",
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
	// PILLAR 1: Linear Logic / Girard Proof-Net Verifier (/profiles)
	// =========================================================================
	llLeakOut := runCLI("linearlogic-leak-drill",
		"--org-id", org.OrgID,
		"--name", "weakening-ephemeral-seal-leak-v28",
	)
	var llLeak domain.LinearLogicProofRecord
	if err := json.Unmarshal([]byte(llLeakOut), &llLeak); err != nil {
		t.Fatalf("unmarshal linearlogic-leak-drill: %v\n%s", err, llLeakOut)
	}
	if llLeak.Verdict != "BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK" || llLeak.GatePassed || llLeak.AllSwitchingsConnected {
		t.Fatalf("expected BLOCKED_UNCONSUMED_LINEAR_RESOURCE_LEAK, got %+v", llLeak)
	}

	llDblOut := runCLI("linearlogic-double-drill",
		"--org-id", org.OrgID,
		"--name", "contraction-double-spend-token-v28",
	)
	var llDbl domain.LinearLogicProofRecord
	if err := json.Unmarshal([]byte(llDblOut), &llDbl); err != nil {
		t.Fatalf("unmarshal linearlogic-double-drill: %v\n%s", err, llDblOut)
	}
	if llDbl.Verdict != "BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE" || llDbl.GatePassed || llDbl.AllSwitchingsAcyclic {
		t.Fatalf("expected BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE, got %+v", llDbl)
	}

	llOKOut := runCLI("linearlogic-verify",
		"--org-id", org.OrgID,
		"--name", "prod-one-time-rotation-proofnet-v28",
	)
	var llOK domain.LinearLogicProofRecord
	if err := json.Unmarshal([]byte(llOKOut), &llOK); err != nil {
		t.Fatalf("unmarshal linearlogic-verify OK: %v\n%s", err, llOKOut)
	}
	if llOK.Verdict != "CERTIFIED_DANOS_REGNIER_PROOF_NET" || !llOK.GatePassed || !llOK.AllSwitchingsAcyclic || !llOK.AllSwitchingsConnected {
		t.Fatalf("expected CERTIFIED_DANOS_REGNIER_PROOF_NET, got %+v", llOK)
	}
	llListOut := runCLI("linearlogic-list", "--org-id", org.OrgID)
	if !strings.Contains(llListOut, llOK.ProofID) || !strings.Contains(llListOut, llDbl.ProofID) {
		t.Fatalf("expected linearlogic-list to include proofs:\n%s", llListOut)
	}

	// =========================================================================
	// PILLAR 2: H-Infinity Minimax Disturbance Controller (/servers)
	// =========================================================================
	hiBreachOut := runCLI("hinf-breach-drill",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "resonance-saturation-breach-v28",
	)
	var hiBreach domain.HInfinitySynthesisRecord
	if err := json.Unmarshal([]byte(hiBreachOut), &hiBreach); err != nil {
		t.Fatalf("unmarshal hinf-breach-drill: %v\n%s", err, hiBreachOut)
	}
	if hiBreach.Verdict != "UNSTABLE_GARE_BREAKDOWN_EXCEEDED" || hiBreach.GateAllowed || !hiBreach.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified UNSTABLE_GARE_BREAKDOWN_EXCEEDED, got %+v", hiBreach)
	}

	hiOKOut := runCLI("hinf-synthesize",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "prod-l2-burst-hinfinity-shield-v28",
		"--gamma-budget", "1.35",
	)
	var hiOK domain.HInfinitySynthesisRecord
	if err := json.Unmarshal([]byte(hiOKOut), &hiOK); err != nil {
		t.Fatalf("unmarshal hinf-synthesize OK: %v\n%s", err, hiOKOut)
	}
	if hiOK.Verdict != "CERTIFIED_HINF_MINIMAX_ATTENUATED" || !hiOK.GateAllowed || !hiOK.GAREStabilizingVerified || !hiOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_HINF_MINIMAX_ATTENUATED, got %+v", hiOK)
	}
	hiListOut := runCLI("hinf-list", "--org-id", org.OrgID)
	if !strings.Contains(hiListOut, hiOK.SynthesisID) || !strings.Contains(hiListOut, hiBreach.SynthesisID) {
		t.Fatalf("expected hinf-list to include syntheses:\n%s", hiListOut)
	}

	// =========================================================================
	// PILLAR 3: Cellular Sheaf Cohomology & Cech H^1 Detector (/networking)
	// =========================================================================
	shH1Out := runCLI("sheaf-h1-drill",
		"--org-id", org.OrgID,
		"--name", "mobius-bgp-holonomy-cycle-v28",
	)
	var shH1 domain.SheafCohomologyProofRecord
	if err := json.Unmarshal([]byte(shH1Out), &shH1); err != nil {
		t.Fatalf("unmarshal sheaf-h1-drill: %v\n%s", err, shH1Out)
	}
	if shH1.Verdict != "BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY" || shH1.GatePassed || shH1.GlobalSectionExists {
		t.Fatalf("expected BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY, got %+v", shH1)
	}

	shMTUOut := runCLI("sheaf-mtu-drill",
		"--org-id", org.OrgID,
		"--name", "pmtu-blackhole-stalk-mismatch-v28",
	)
	var shMTU domain.SheafCohomologyProofRecord
	if err := json.Unmarshal([]byte(shMTUOut), &shMTU); err != nil {
		t.Fatalf("unmarshal sheaf-mtu-drill: %v\n%s", err, shMTUOut)
	}
	if shMTU.Verdict != "BLOCKED_COBOUNDARY_STALK_MISMATCH" || shMTU.GatePassed || shMTU.ZeroCoboundaryVerified {
		t.Fatalf("expected BLOCKED_COBOUNDARY_STALK_MISMATCH, got %+v", shMTU)
	}

	shOKOut := runCLI("sheaf-verify",
		"--org-id", org.OrgID,
		"--name", "prod-anycast-harmonic-sheaf-v28",
	)
	var shOK domain.SheafCohomologyProofRecord
	if err := json.Unmarshal([]byte(shOKOut), &shOK); err != nil {
		t.Fatalf("unmarshal sheaf-verify OK: %v\n%s", err, shOKOut)
	}
	if shOK.Verdict != "CERTIFIED_GLOBAL_SECTION_CONSISTENT" || !shOK.GatePassed || !shOK.ZeroCoboundaryVerified {
		t.Fatalf("expected CERTIFIED_GLOBAL_SECTION_CONSISTENT, got %+v", shOK)
	}
	shListOut := runCLI("sheaf-list", "--org-id", org.OrgID)
	if !strings.Contains(shListOut, shOK.ProofID) || !strings.Contains(shListOut, shH1.ProofID) {
		t.Fatalf("expected sheaf-list to include proofs:\n%s", shListOut)
	}

	// =========================================================================
	// PILLAR 4: HyperLTL 2-Safety Non-Interference Verifier (/organizations)
	// =========================================================================
	hyOracleOut := runCLI("hyperprop-oracle-drill",
		"--org-id", org.OrgID,
		"--name", "cross-tenant-403-404-oracle-v28",
	)
	var hyOracle domain.HyperPropProofRecord
	if err := json.Unmarshal([]byte(hyOracleOut), &hyOracle); err != nil {
		t.Fatalf("unmarshal hyperprop-oracle-drill: %v\n%s", err, hyOracleOut)
	}
	if hyOracle.Verdict != "VIOLATED_LOW_OBSERVATIONAL_LEAKAGE" || hyOracle.GatePassed || hyOracle.ObservationalDeterministic {
		t.Fatalf("expected VIOLATED_LOW_OBSERVATIONAL_LEAKAGE, got %+v", hyOracle)
	}

	hyTimOut := runCLI("hyperprop-timing-drill",
		"--org-id", org.OrgID,
		"--name", "early-exit-hmac-timing-drill-v28",
	)
	var hyTim domain.HyperPropProofRecord
	if err := json.Unmarshal([]byte(hyTimOut), &hyTim); err != nil {
		t.Fatalf("unmarshal hyperprop-timing-drill: %v\n%s", err, hyTimOut)
	}
	if hyTim.Verdict != "VIOLATED_TIMING_SIDE_CHANNEL_HYPERLTL" || hyTim.GatePassed || hyTim.MinEntropyLeakageBits != 3.0 {
		t.Fatalf("expected VIOLATED_TIMING_SIDE_CHANNEL_HYPERLTL leaking 3.0 bits, got %+v", hyTim)
	}

	hyOKOut := runCLI("hyperprop-verify",
		"--org-id", org.OrgID,
		"--name", "prod-constant-time-tenant-lookup-v28",
	)
	var hyOK domain.HyperPropProofRecord
	if err := json.Unmarshal([]byte(hyOKOut), &hyOK); err != nil {
		t.Fatalf("unmarshal hyperprop-verify OK: %v\n%s", err, hyOKOut)
	}
	if hyOK.Verdict != "CERTIFIED_2SAFETY_NON_INTERFERENCE" || !hyOK.GatePassed || hyOK.MinEntropyLeakageBits != 0 {
		t.Fatalf("expected CERTIFIED_2SAFETY_NON_INTERFERENCE, got %+v", hyOK)
	}
	hyListOut := runCLI("hyperprop-list", "--org-id", org.OrgID)
	if !strings.Contains(hyListOut, hyOK.ProofID) || !strings.Contains(hyListOut, hyTim.ProofID) {
		t.Fatalf("expected hyperprop-list to include proofs:\n%s", hyListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V28 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave24#LinearHInfSheafHyper!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave24-dr-restored"), snapBytes, "Wave24#LinearHInfSheafHyper!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableLinearLogicProofs,
		domain.TableHInfinitySyntheses,
		domain.TableSheafCohomologyProofs,
		domain.TableHyperPropProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 24 Migration v28 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave24-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /profiles: Linear Logic Proof-Net + interest-triggered toggletip + switch/:has() + progress-ring
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("linearlogic-proofnet-section")
	cdp.evalString(t, `(() => {
		const tipBtn = document.querySelector('#linearlogic-proofnet-section button[interestfor="ll-dr-tip"][popovertargetaction="show"]');
		tipBtn?.click();
		return '';
	})()`)
	time.Sleep(60 * time.Millisecond)
	llUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('linearlogic-proofnet-section');
		const tipBtn = sec?.querySelector('button[interestfor="ll-dr-tip"][popovertargetaction="show"]');
		const tip = document.getElementById('ll-dr-tip');
		const tipOpened = Boolean(tip && tip.matches(':popover-open'));
		const tipAriaExpanded = tipBtn?.getAttribute('aria-expanded') === 'true';
		try { tip?.hidePopover?.(); } catch {}
		const sw = document.getElementById('ll-strict-switch');
		const card = sw?.closest('.rf-fault-drill-card');
		const cond = card?.querySelector('.rf-fault-conditional');
		const condShownChecked = cond ? getComputedStyle(cond).display === 'block' : false;
		const ring = sec?.querySelector('progress.rf-progress-ring');
		const ringEmpty = ring ? ring.textContent === '' && ring.hasAttribute('aria-valuetext') : false;
		const ringCenterHidden = sec?.querySelector('.rf-progress-ring-content')?.getAttribute('aria-hidden') === 'true';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DANOS_REGNIER_PROOF_NET'),
			hasDoubleUse: sec?.innerText.includes('BLOCKED_LINEAR_CONTRACTION_DOUBLE_USE'),
			tipOpened,
			tipAriaExpanded,
			condShownChecked,
			ringEmpty,
			ringCenterHidden,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasDoubleUse":true`,
		`"tipOpened":true`,
		`"tipAriaExpanded":true`,
		`"condShownChecked":true`,
		`"ringEmpty":true`,
		`"ringCenterHidden":true`,
	} {
		if !strings.Contains(llUI, want) {
			t.Fatalf("missing %s in Linear Logic UI check on /profiles: %s", want, llUI)
		}
	}
	saveShot("after-wave24-profiles-linearlogic-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /profiles linearlogic")

	// 2. /servers: H-Infinity Minimax GARE Controller + progress-ring + HostAgent co-synthesis
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("hinfinity-gare-section")
	hiUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hinfinity-gare-section');
		const tipBtn = sec?.querySelector('button[interestfor="hinf-gare-tip"][popovertargetaction="show"]');
		return JSON.stringify({
			hasAttenuated: sec?.innerText.includes('CERTIFIED_HINF_MINIMAX_ATTENUATED'),
			hasBreach: sec?.innerText.includes('UNSTABLE_GARE_BREAKDOWN_EXCEEDED'),
			hasHostCoSynth: sec?.innerText.includes('HostAgent Co-Synthesized'),
			hasToggletip: Boolean(tipBtn && document.getElementById('hinf-gare-tip')),
		});
	})()`)
	for _, want := range []string{
		`"hasAttenuated":true`,
		`"hasBreach":true`,
		`"hasHostCoSynth":true`,
		`"hasToggletip":true`,
	} {
		if !strings.Contains(hiUI, want) {
			t.Fatalf("missing %s in H-Infinity UI check on /servers: %s", want, hiUI)
		}
	}
	saveShot("after-wave24-servers-hinfinity-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers hinfinity")

	// 3. /networking: Cellular Sheaf Cohomology & Cech H^1 Obstruction Detector
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sheaf-cohomology-section")
	shUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sheaf-cohomology-section');
		return JSON.stringify({
			hasGlobalSection: sec?.innerText.includes('CERTIFIED_GLOBAL_SECTION_CONSISTENT'),
			hasH1Blocked: sec?.innerText.includes('BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY'),
			hasMTUBlocked: sec?.innerText.includes('BLOCKED_COBOUNDARY_STALK_MISMATCH'),
		});
	})()`)
	for _, want := range []string{
		`"hasGlobalSection":true`,
		`"hasH1Blocked":true`,
		`"hasMTUBlocked":true`,
	} {
		if !strings.Contains(shUI, want) {
			t.Fatalf("missing %s in Sheaf Cohomology UI check on /networking: %s", want, shUI)
		}
	}
	saveShot("after-wave24-networking-sheaf-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking sheaf")

	// 4. /organizations: HyperLTL 2-Safety Non-Interference Verifier
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("hyperprop-section")
	hyUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('hyperprop-section');
		const sw = document.getElementById('hyper-ct-switch');
		const cond = sw?.closest('.rf-fault-drill-card')?.querySelector('.rf-fault-conditional');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_2SAFETY_NON_INTERFERENCE'),
			hasTimingViol: sec?.innerText.includes('VIOLATED_TIMING_SIDE_CHANNEL_HYPERLTL'),
			hasOracleViol: sec?.innerText.includes('VIOLATED_LOW_OBSERVATIONAL_LEAKAGE'),
			hasSwitchActive: Boolean(cond && getComputedStyle(cond).display === 'block'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTimingViol":true`,
		`"hasOracleViol":true`,
		`"hasSwitchActive":true`,
	} {
		if !strings.Contains(hyUI, want) {
			t.Fatalf("missing %s in HyperLTL UI check on /organizations: %s", want, hyUI)
		}
	}
	saveShot("after-wave24-organizations-hyperprop-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations hyperprop")

	// Mobile 390x844 captures + zero horizontal overflow across all 4 Wave 24 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("linearlogic-proofnet-section")
	saveShot("after-wave24-profiles-linearlogic-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /profiles linearlogic")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("hinfinity-gare-section")
	saveShot("after-wave24-servers-hinfinity-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers hinfinity")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sheaf-cohomology-section")
	saveShot("after-wave24-networking-sheaf-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking sheaf")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("hyperprop-section")
	saveShot("after-wave24-organizations-hyperprop-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations hyperprop")

	cdp.assertZeroBrowserErrors(t)
}
