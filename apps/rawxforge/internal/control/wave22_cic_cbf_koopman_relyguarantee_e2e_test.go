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

func TestWave22CICDependentKernelCBFFilterKoopmanAndRelyGuarantee(t *testing.T) {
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
		"wave22-admin@firstprinciplelab.test",
		"CIC, CBF-QP, Koopman & Rely-Guarantee Architect",
		"FirstPrinciple#2026!",
		"First Principle Dependent & Cyber-Physical Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "cbf-rg-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave22-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave22-cli")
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
	repoDir := filepath.Join(baseDir, "wave22-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave22-dependent-api", "fpl/wave22-dependent-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 22 CIC, CBF-QP, Koopman & Rely-Guarantee", "Dependent Type Theory, Barrier QP Safety, Koopman Spectral EDMD & Rely-Guarantee Proofs")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "dependent-edge-service",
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
		Name:             "Dependent Production",
		Kind:             "production",
		Domain:           "wave22.dependent.local",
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
	// PILLAR 1: Coq/Lean-Style Calculus of Constructions Proof Kernel (/organizations)
	// =========================================================================
	cicParadoxOut := runCLI("cic-paradox-drill",
		"--org-id", org.OrgID,
		"--label", "girard-negative-inductive-drill",
	)
	var cicParadox domain.CICDependentProofRecord
	if err := json.Unmarshal([]byte(cicParadoxOut), &cicParadox); err != nil {
		t.Fatalf("unmarshal cic-paradox-drill: %v\n%s", err, cicParadoxOut)
	}
	if cicParadox.Verdict != "REJECTED_NON_POSITIVE_PARADOX" || cicParadox.StrictPositivityValid || cicParadox.GatePassed {
		t.Fatalf("expected REJECTED_NON_POSITIVE_PARADOX, got %+v", cicParadox)
	}

	cicForgeryOut := runCLI("cic-forgery-drill",
		"--org-id", org.OrgID,
		"--label", "forged-self-cosign-refl-drill",
	)
	var cicForgery domain.CICDependentProofRecord
	if err := json.Unmarshal([]byte(cicForgeryOut), &cicForgery); err != nil {
		t.Fatalf("unmarshal cic-forgery-drill: %v\n%s", err, cicForgeryOut)
	}
	if cicForgery.Verdict != "REJECTED_DEPENDENT_TYPE_MISMATCH" || cicForgery.BidirectionalTypeValid || cicForgery.GatePassed {
		t.Fatalf("expected REJECTED_DEPENDENT_TYPE_MISMATCH, got %+v", cicForgery)
	}

	cicOKOut := runCLI("cic-verify",
		"--org-id", org.OrgID,
		"--label", "prod-quorum-dependent-witness-v26",
	)
	var cicOK domain.CICDependentProofRecord
	if err := json.Unmarshal([]byte(cicOKOut), &cicOK); err != nil {
		t.Fatalf("unmarshal cic-verify OK: %v\n%s", err, cicOKOut)
	}
	if cicOK.Verdict != "CERTIFIED_DEPENDENT_PROOF_TERM" || !cicOK.GatePassed || !cicOK.BidirectionalTypeValid || !cicOK.StrictPositivityValid {
		t.Fatalf("expected CERTIFIED_DEPENDENT_PROOF_TERM, got %+v", cicOK)
	}
	cicListOut := runCLI("cic-list", "--org-id", org.OrgID)
	if !strings.Contains(cicListOut, cicOK.ProofID) || !strings.Contains(cicListOut, cicForgery.ProofID) {
		t.Fatalf("expected cic-list to include proofs:\n%s", cicListOut)
	}

	// =========================================================================
	// PILLAR 2: Control Barrier Functions (CBF-CLF-QP) Safety Filter (/servers)
	// =========================================================================
	cbfInfOut := runCLI("cbf-infeasible-drill",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "conflicting-actuation-bounds-drill",
	)
	var cbfInf domain.CBFSafetyFilterRecord
	if err := json.Unmarshal([]byte(cbfInfOut), &cbfInf); err != nil {
		t.Fatalf("unmarshal cbf-infeasible-drill: %v\n%s", err, cbfInfOut)
	}
	if cbfInf.Verdict != "INFEASIBLE_EMERGENCY_SHED" || cbfInf.GateAllowed || !cbfInf.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified INFEASIBLE_EMERGENCY_SHED, got %+v", cbfInf)
	}

	cbfClampOut := runCLI("cbf-filter",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "prod-oom-cbf-qp-clamp-v26",
		"--alpha", "0.45",
	)
	var cbfClamp domain.CBFSafetyFilterRecord
	if err := json.Unmarshal([]byte(cbfClampOut), &cbfClamp); err != nil {
		t.Fatalf("unmarshal cbf-filter clamp: %v\n%s", err, cbfClampOut)
	}
	if cbfClamp.Verdict != "SAFE_CBF_CLAMPED_INVARIANT" || !cbfClamp.GateAllowed || !cbfClamp.KKTOptimalVerified || !cbfClamp.HostAgentVerified || cbfClamp.InterventionL2Norm <= 0 {
		t.Fatalf("expected HostAgent-verified SAFE_CBF_CLAMPED_INVARIANT with KKT optimality, got %+v", cbfClamp)
	}
	cbfListOut := runCLI("cbf-list", "--org-id", org.OrgID)
	if !strings.Contains(cbfListOut, cbfClamp.EvaluationID) || !strings.Contains(cbfListOut, cbfInf.EvaluationID) {
		t.Fatalf("expected cbf-list to include evaluations:\n%s", cbfListOut)
	}

	// =========================================================================
	// PILLAR 3: Extended Dynamic Mode Decomposition & Koopman Predictor (/observability)
	// =========================================================================
	kpFlutterOut := runCLI("koopman-flutter-drill",
		"--org-id", org.OrgID,
		"--label", "autoscaler-flutter-limit-cycle-v26",
		"--steps", "12",
	)
	var kpFlutter domain.KoopmanForecastRecord
	if err := json.Unmarshal([]byte(kpFlutterOut), &kpFlutter); err != nil {
		t.Fatalf("unmarshal koopman-flutter-drill: %v\n%s", err, kpFlutterOut)
	}
	if kpFlutter.Verdict != "OSCILLATORY_FLUTTER_DETECTED" || !kpFlutter.InstabilityDetected || !kpFlutter.TraceConservationVerified || kpFlutter.DominantFrequencyHz <= 0.05 {
		t.Fatalf("expected OSCILLATORY_FLUTTER_DETECTED with complex frequency, got %+v", kpFlutter)
	}

	kpStableOut := runCLI("koopman-forecast",
		"--org-id", org.OrgID,
		"--label", "damped-attractor-steady-v26",
		"--preset", "damped_attractor_stable_spectrum",
		"--steps", "12",
	)
	var kpStable domain.KoopmanForecastRecord
	if err := json.Unmarshal([]byte(kpStableOut), &kpStable); err != nil {
		t.Fatalf("unmarshal koopman-forecast stable: %v\n%s", err, kpStableOut)
	}
	if kpStable.Verdict != "SPECTRAL_ATTRACTOR_STABLE" || kpStable.InstabilityDetected || !kpStable.TraceConservationVerified {
		t.Fatalf("expected SPECTRAL_ATTRACTOR_STABLE, got %+v", kpStable)
	}
	kpListOut := runCLI("koopman-list", "--org-id", org.OrgID)
	if !strings.Contains(kpListOut, kpStable.ForecastID) || !strings.Contains(kpListOut, kpFlutter.ForecastID) {
		t.Fatalf("expected koopman-list to include forecasts:\n%s", kpListOut)
	}

	// =========================================================================
	// PILLAR 4: Rely-Guarantee & CKA Concurrent Interference Verifier (/deployments)
	// =========================================================================
	rgDropOut := runCLI("rg-interference-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "uncoordinated-drop-column-drill-v26",
	)
	var rgDrop domain.RelyGuaranteeProofRecord
	if err := json.Unmarshal([]byte(rgDropOut), &rgDrop); err != nil {
		t.Fatalf("unmarshal rg-interference-drill: %v\n%s", err, rgDropOut)
	}
	if rgDrop.Verdict != "BLOCKED_RELY_GUARANTEE_INTERFERENCE" || rgDrop.AllPairsNonInterfering || rgDrop.GatePassed || !rgDrop.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified BLOCKED_RELY_GUARANTEE_INTERFERENCE, got %+v", rgDrop)
	}

	rgOKOut := runCLI("rg-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "expand-contract-fenced-rollout-v26",
	)
	var rgOK domain.RelyGuaranteeProofRecord
	if err := json.Unmarshal([]byte(rgOKOut), &rgOK); err != nil {
		t.Fatalf("unmarshal rg-verify OK: %v\n%s", err, rgOKOut)
	}
	if rgOK.Verdict != "CERTIFIED_NON_INTERFERING_COMPOSITION" || !rgOK.GatePassed || !rgOK.AllPairsNonInterfering || !rgOK.CKAExchangeLawVerified || !rgOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_NON_INTERFERING_COMPOSITION, got %+v", rgOK)
	}
	rgListOut := runCLI("rg-list", "--org-id", org.OrgID)
	if !strings.Contains(rgListOut, rgOK.ProofID) || !strings.Contains(rgListOut, rgDrop.ProofID) {
		t.Fatalf("expected rg-list to include proofs:\n%s", rgListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V26 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave22#CICCBFKoopmanRG!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave22-dr-restored"), snapBytes, "Wave22#CICCBFKoopmanRG!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCICDependentProofs,
		domain.TableCBFSafetyFilters,
		domain.TableKoopmanForecasts,
		domain.TableRelyGuaranteeProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 22 Migration v26 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave22-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /organizations: CIC Dependent Proof Kernel + custom-button-actions + progress + hidden="until-found" beforematch
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cic-kernel-section")
	cicUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cic-kernel-section');
		const forgeryBtn = sec?.querySelector('button[command="--cic-preset-forgery"]');
		const quorumBtn = sec?.querySelector('button[command="--cic-preset-quorum"]');
		forgeryBtn?.click();
		const prog = sec?.querySelector('progress.rf-progress-bar');
		const progCS = prog ? getComputedStyle(prog) : null;
		const panel = sec?.querySelector('.rf-searchable-panel[hidden="until-found"]');
		const panelCS = panel ? getComputedStyle(panel) : null;
		const toggleBtn = panel?.id ? sec.querySelector('button[command="--toggle-found-panel"][commandfor="' + panel.id + '"]') : null;
		const zeroPaddingBorderOnHidden = panelCS ? (panelCS.paddingTop === '0px' && panelCS.borderTopWidth === '0px') : false;
		// Simulate Find-in-Page beforematch reveal + ARIA synchronization
		if (panel) {
			panel.removeAttribute('hidden');
			panel.dispatchEvent(new Event('beforematch', { bubbles: true }));
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DEPENDENT_PROOF_TERM'),
			hasForgeryRejected: sec?.innerText.includes('REJECTED_DEPENDENT_TYPE_MISMATCH'),
			forgeryPressed: forgeryBtn?.getAttribute('aria-pressed') === 'true',
			quorumUnpressed: quorumBtn?.getAttribute('aria-pressed') === 'false',
			presetUpdated: document.getElementById('cic-preset')?.value === 'ill_typed_self_approval_forgery',
			progEmptyText: prog ? prog.textContent === '' && !prog.hasAttribute('tabindex') : false,
			progAppearanceNone: progCS?.appearance === 'none' && progCS?.overflowX === 'clip',
			zeroPaddingBorderOnHidden,
			beforematchSyncedExpanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasForgeryRejected":true`,
		`"forgeryPressed":true`,
		`"quorumUnpressed":true`,
		`"presetUpdated":true`,
		`"progEmptyText":true`,
		`"progAppearanceNone":true`,
		`"zeroPaddingBorderOnHidden":true`,
		`"beforematchSyncedExpanded":true`,
	} {
		if !strings.Contains(cicUI, want) {
			t.Fatalf("missing %s in CIC UI state on /organizations: %s", want, cicUI)
		}
	}
	saveShot("after-wave22-organizations-cic-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations cic")

	// 2. /servers: CBF-CLF-QP Real-Time Safety Filter + --toggle-found-panel command
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("cbf-filter-section")
	cbfUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('cbf-filter-section');
		const nomBtn = sec?.querySelector('button[command="--cbf-preset-nominal"]');
		nomBtn?.click();
		const toggleBtn = sec?.querySelector('button[command="--toggle-found-panel"]');
		toggleBtn?.click();
		const panelId = toggleBtn?.getAttribute('commandfor');
		const panel = panelId ? document.getElementById(panelId) : null;
		return JSON.stringify({
			hasClamped: sec?.innerText.includes('SAFE_CBF_CLAMPED_INVARIANT'),
			hasInfeasible: sec?.innerText.includes('INFEASIBLE_EMERGENCY_SHED'),
			hasHostCoEval: sec?.innerText.includes('HostAgent Co-Evaluated'),
			nomPressed: nomBtn?.getAttribute('aria-pressed') === 'true',
			panelRevealed: panel ? !panel.hasAttribute('hidden') : false,
			toggleExpanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	for _, want := range []string{
		`"hasClamped":true`,
		`"hasInfeasible":true`,
		`"hasHostCoEval":true`,
		`"nomPressed":true`,
		`"panelRevealed":true`,
		`"toggleExpanded":true`,
	} {
		if !strings.Contains(cbfUI, want) {
			t.Fatalf("missing %s in CBF UI state on /servers: %s", want, cbfUI)
		}
	}
	saveShot("after-wave22-servers-cbf-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers cbf")

	// 3. /observability: Koopman EDMD Spectral Predictor
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("koopman-edmd-section")
	kpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('koopman-edmd-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-found-panel"]');
		toggleBtn?.click();
		return JSON.stringify({
			hasStable: sec?.innerText.includes('SPECTRAL_ATTRACTOR_STABLE'),
			hasFlutter: sec?.innerText.includes('OSCILLATORY_FLUTTER_DETECTED'),
			toggleExpanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	for _, want := range []string{
		`"hasStable":true`,
		`"hasFlutter":true`,
		`"toggleExpanded":true`,
	} {
		if !strings.Contains(kpUI, want) {
			t.Fatalf("missing %s in Koopman UI state on /observability: %s", want, kpUI)
		}
	}
	saveShot("after-wave22-observability-koopman-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability koopman")

	// 4. /deployments: Rely-Guarantee & CKA Interference Verifier
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("relyguarantee-section")
	rgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('relyguarantee-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-found-panel"]');
		toggleBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_NON_INTERFERING_COMPOSITION'),
			hasInterference: sec?.innerText.includes('BLOCKED_RELY_GUARANTEE_INTERFERENCE'),
			hasHostCoVer: sec?.innerText.includes('HostAgent Co-Verified'),
			toggleExpanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasInterference":true`,
		`"hasHostCoVer":true`,
		`"toggleExpanded":true`,
	} {
		if !strings.Contains(rgUI, want) {
			t.Fatalf("missing %s in Rely-Guarantee UI state on /deployments: %s", want, rgUI)
		}
	}
	saveShot("after-wave22-deployments-relyguarantee-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments relyguarantee")

	// Mobile 390x844 captures + zero horizontal overflow across all 4 Wave 22 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("cic-kernel-section")
	saveShot("after-wave22-organizations-cic-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations cic")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("cbf-filter-section")
	saveShot("after-wave22-servers-cbf-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers cbf")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("koopman-edmd-section")
	saveShot("after-wave22-observability-koopman-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability koopman")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("relyguarantee-section")
	saveShot("after-wave22-deployments-relyguarantee-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments relyguarantee")

	cdp.assertZeroBrowserErrors(t)
}
