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

func TestWave45EdmondsBlossomJohnsonsAPSPMINRESAndBrent(t *testing.T) {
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
		"wave45-admin@firstprinciplelab.test",
		"Blossom, Johnson APSP, MINRES & Brent Architect",
		"FirstPrinciple#2026!",
		"First Principle 400+ Milestone Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "blossom-johnson-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave45-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave45-cli")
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
	repoDir := filepath.Join(baseDir, "wave45-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave45-blossom-johnson-api", "fpl/wave45-blossom-johnson-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 45 Blossom, Johnson APSP, MINRES & Brent", "Edmonds Blossom Tutte-Berge, Johnson APSP, Paige-Saunders MINRES & Brent Zeroin")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "blossom-johnson-edge-service",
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
		Name:             "Blossom APSP Production",
		Kind:             "production",
		Domain:           "wave45.blossom.local",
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
	// PILLAR 1: Edmonds Shrinking-Blossom & Tutte-Berge Matching (/servers + HostAgent)
	// =========================================================================
	ebBrkOut := runCLI("edmondsblossom-deficiency-drill", "--org-id", org.OrgID, "--name", "spine-tutte-def4-ebl-v49")
	var ebBrk domain.EdmondsBlossomProofRecord
	if err := json.Unmarshal([]byte(ebBrkOut), &ebBrk); err != nil {
		t.Fatalf("unmarshal edmondsblossom-deficiency-drill: %v\n%s", err, ebBrkOut)
	}
	if ebBrk.Verdict != "VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH" || ebBrk.GateBlossomSafe || !ebBrk.HostAgentVerified || ebBrk.TutteBergeDeficiency != 4 {
		t.Fatalf("expected VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH on HostAgent, got %+v", ebBrk)
	}

	ebWrnOut := runCLI("edmondsblossom-exposed-drill", "--org-id", org.OrgID, "--name", "star-exposed-80pct-ebl-v49")
	var ebWrn domain.EdmondsBlossomProofRecord
	if err := json.Unmarshal([]byte(ebWrnOut), &ebWrn); err != nil {
		t.Fatalf("unmarshal edmondsblossom-exposed-drill: %v\n%s", err, ebWrnOut)
	}
	if ebWrn.Verdict != "WARN_ODD_COMPONENT_EXPOSED_STANDBY" || !ebWrn.GateBlossomSafe || !ebWrn.HostAgentVerified {
		t.Fatalf("expected WARN_ODD_COMPONENT_EXPOSED_STANDBY on HostAgent, got %+v", ebWrn)
	}

	ebOKOut := runCLI("edmondsblossom-certify", "--org-id", org.OrgID, "--name", "prod-8host-blossom-ebl-v49")
	var ebOK domain.EdmondsBlossomProofRecord
	if err := json.Unmarshal([]byte(ebOKOut), &ebOK); err != nil {
		t.Fatalf("unmarshal edmondsblossom-certify: %v\n%s", err, ebOKOut)
	}
	if ebOK.Verdict != "CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED" || !ebOK.GateBlossomSafe || !ebOK.HostAgentVerified || ebOK.BlossomsContracted < 1 || !ebOK.TutteBergeEqualityOK {
		t.Fatalf("expected CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED on HostAgent, got %+v", ebOK)
	}
	ebListOut := runCLI("edmondsblossom-list", "--org-id", org.OrgID)
	if !strings.Contains(ebListOut, ebOK.ProofID) || !strings.Contains(ebListOut, ebBrk.ProofID) {
		t.Fatalf("expected edmondsblossom-list to include proofs:\n%s", ebListOut)
	}

	// =========================================================================
	// PILLAR 2: Johnson Potential-Reweighted All-Pairs Shortest Paths (/networking + HostAgent)
	// =========================================================================
	jhBrkOut := runCLI("johnsonsapsp-cycle-drill", "--org-id", org.OrgID, "--name", "neg-rebate-loop-jhn-v49")
	var jhBrk domain.JohnsonsAPSPProofRecord
	if err := json.Unmarshal([]byte(jhBrkOut), &jhBrk); err != nil {
		t.Fatalf("unmarshal johnsonsapsp-cycle-drill: %v\n%s", err, jhBrkOut)
	}
	if jhBrk.Verdict != "VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH" || jhBrk.GateAPSPVerified || !jhBrk.HostAgentVerified || !jhBrk.NegativeCycleDetected {
		t.Fatalf("expected VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH on HostAgent, got %+v", jhBrk)
	}

	jhWrnOut := runCLI("johnsonsapsp-detour-drill", "--org-id", org.OrgID, "--name", "detour-41ms-ceiling-jhn-v49")
	var jhWrn domain.JohnsonsAPSPProofRecord
	if err := json.Unmarshal([]byte(jhWrnOut), &jhWrn); err != nil {
		t.Fatalf("unmarshal johnsonsapsp-detour-drill: %v\n%s", err, jhWrnOut)
	}
	if jhWrn.Verdict != "WARN_APSP_DIAMETER_NEAR_CEILING" || !jhWrn.GateAPSPVerified || !jhWrn.HostAgentVerified {
		t.Fatalf("expected WARN_APSP_DIAMETER_NEAR_CEILING on HostAgent, got %+v", jhWrn)
	}

	jhOKOut := runCLI("johnsonsapsp-certify", "--org-id", org.OrgID, "--name", "prod-6pop-signed-jhn-v49")
	var jhOK domain.JohnsonsAPSPProofRecord
	if err := json.Unmarshal([]byte(jhOKOut), &jhOK); err != nil {
		t.Fatalf("unmarshal johnsonsapsp-certify: %v\n%s", err, jhOKOut)
	}
	if jhOK.Verdict != "CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE" || !jhOK.GateAPSPVerified || !jhOK.HostAgentVerified || !jhOK.ReweightingNonNegativeOK {
		t.Fatalf("expected CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE on HostAgent, got %+v", jhOK)
	}
	jhListOut := runCLI("johnsonsapsp-list", "--org-id", org.OrgID)
	if !strings.Contains(jhListOut, jhOK.ProofID) || !strings.Contains(jhListOut, jhBrk.ProofID) {
		t.Fatalf("expected johnsonsapsp-list to include proofs:\n%s", jhListOut)
	}

	// =========================================================================
	// PILLAR 3: Paige-Saunders MINRES Symmetric Indefinite Lanczos (/observability)
	// =========================================================================
	mrBrkOut := runCLI("minres-singular-drill", "--org-id", org.OrgID, "--name", "singular-null-stagnate-mnr-v49")
	var mrBrk domain.MINRESScanRecord
	if err := json.Unmarshal([]byte(mrBrkOut), &mrBrk); err != nil {
		t.Fatalf("unmarshal minres-singular-drill: %v\n%s", err, mrBrkOut)
	}
	if mrBrk.Verdict != "VIOLATED_SINGULAR_SADDLE_OR_STAGNATION" || mrBrk.GateMINRESSafe {
		t.Fatalf("expected VIOLATED_SINGULAR_SADDLE_OR_STAGNATION, got %+v", mrBrk)
	}

	mrWrnOut := runCLI("minres-kappa-drill", "--org-id", org.OrgID, "--name", "weak-dual-kappa191-mnr-v49")
	var mrWrn domain.MINRESScanRecord
	if err := json.Unmarshal([]byte(mrWrnOut), &mrWrn); err != nil {
		t.Fatalf("unmarshal minres-kappa-drill: %v\n%s", err, mrWrnOut)
	}
	if mrWrn.Verdict != "WARN_INDEFINITE_HIGH_CONDITION_NUMBER" || !mrWrn.GateMINRESSafe {
		t.Fatalf("expected WARN_INDEFINITE_HIGH_CONDITION_NUMBER, got %+v", mrWrn)
	}

	mrOKOut := runCLI("minres-scan", "--org-id", org.OrgID, "--name", "prod-6kkt-saddle-mnr-v49")
	var mrOK domain.MINRESScanRecord
	if err := json.Unmarshal([]byte(mrOKOut), &mrOK); err != nil {
		t.Fatalf("unmarshal minres-scan: %v\n%s", err, mrOKOut)
	}
	if mrOK.Verdict != "CERTIFIED_MINRES_SADDLE_CONVERGED" || !mrOK.GateMINRESSafe || !mrOK.IndefiniteSaddleConfirmed || !mrOK.MonotoneResidualVerified {
		t.Fatalf("expected CERTIFIED_MINRES_SADDLE_CONVERGED, got %+v", mrOK)
	}
	mrListOut := runCLI("minres-list", "--org-id", org.OrgID)
	if !strings.Contains(mrListOut, mrOK.ScanID) || !strings.Contains(mrListOut, mrBrk.ScanID) {
		t.Fatalf("expected minres-list to include scans:\n%s", mrListOut)
	}

	// =========================================================================
	// PILLAR 4: Brent Safeguarded Parabolic-Golden & Dekker-Brent Solver (/billing)
	// =========================================================================
	btBrkOut := runCLI("brent-surge-drill", "--org-id", org.OrgID, "--name", "surge-450-breach-brt-v49")
	var btBrk domain.BrentPlanRecord
	if err := json.Unmarshal([]byte(btBrkOut), &btBrk); err != nil {
		t.Fatalf("unmarshal brent-surge-drill: %v\n%s", err, btBrkOut)
	}
	if btBrk.Verdict != "VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH" || btBrk.GateBrentSafe {
		t.Fatalf("expected VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH, got %+v", btBrk)
	}

	btWrnOut := runCLI("brent-cusp-drill", "--org-id", org.OrgID, "--name", "cusp-500-ceiling-brt-v49")
	var btWrn domain.BrentPlanRecord
	if err := json.Unmarshal([]byte(btWrnOut), &btWrn); err != nil {
		t.Fatalf("unmarshal brent-cusp-drill: %v\n%s", err, btWrnOut)
	}
	if btWrn.Verdict != "WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT" || !btWrn.GateBrentSafe {
		t.Fatalf("expected WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT, got %+v", btWrn)
	}

	btOKOut := runCLI("brent-solve", "--org-id", org.OrgID, "--name", "prod-4tier-superlinear-brt-v49")
	var btOK domain.BrentPlanRecord
	if err := json.Unmarshal([]byte(btOKOut), &btOK); err != nil {
		t.Fatalf("unmarshal brent-solve: %v\n%s", err, btOKOut)
	}
	if btOK.Verdict != "CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL" || !btOK.GateBrentSafe || !btOK.DekkerZeroinVerified {
		t.Fatalf("expected CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL, got %+v", btOK)
	}
	btListOut := runCLI("brent-list", "--org-id", org.OrgID)
	if !strings.Contains(btListOut, btOK.PlanID) || !strings.Contains(btListOut, btBrk.PlanID) {
		t.Fatalf("expected brent-list to include plans:\n%s", btListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V49 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave45#EdmondsBlossomJohnsonsAPSPMINRESBrent!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave45-dr-restored"), snapBytes, "Wave45#EdmondsBlossomJohnsonsAPSPMINRESBrent!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableEdmondsBlossomProofs,
		domain.TableJohnsonsAPSPProofs,
		domain.TableMINRESScans,
		domain.TableBrentPlans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 45 Migration v49 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave45-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: EdmondsBlossom + validate-input-after-interaction (:user-invalid + dynamic data-error aria-describedby) + switch + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	kbdReachOK := cdp.evalString(t, `(() => {
		const inp = document.getElementById('ebl-name');
		if (!inp) return 'false';
		inp.focus();
		return String(document.activeElement === inp && getComputedStyle(document.getElementById('edmondsblossom-matching-section')).contentVisibility === 'auto');
	})()`)
	if kbdReachOK != "true" {
		t.Fatalf("expected content-visibility:auto section #edmondsblossom-matching-section to remain keyboard-reachable, got %s", kbdReachOK)
	}
	scrollSection("edmondsblossom-matching-section")
	initClean := cdp.evalString(t, `(() => {
		const inp = document.getElementById('ebl-name');
		const errEl = document.getElementById('ebl-name-error');
		return String(inp?.getAttribute('aria-invalid') === 'false' &&
			!(inp?.getAttribute('aria-describedby') || '').includes('ebl-name-error') &&
			(errEl ? getComputedStyle(errEl).display === 'none' : false));
	})()`)
	if initClean != "true" {
		t.Fatalf("expected clean initial validate-input-after-interaction state on #ebl-name, got %s", initClean)
	}

	// Trigger form submission attempt with invalid pattern ("A submit attempt counts as interaction") to verify :user-invalid, :has(), and dynamic aria-describedby
	invalidCheck := cdp.evalString(t, `(() => {
		const inp = document.getElementById('ebl-name');
		const errEl = document.getElementById('ebl-name-error');
		const grp = inp?.closest('.rf-w45-field-group');
		if (!inp || !inp.form) return '{}';
		const orig = inp.value;
		inp.value = 'BAD!';
		inp.form.requestSubmit();
		const res = {
			invalidMatched: Boolean(inp.matches(':is(:user-invalid, .user-invalid-fallback)')),
			ariaInvalid: inp.getAttribute('aria-invalid') === 'true',
			descLinked: (inp.getAttribute('aria-describedby') || '').includes('ebl-name-error'),
			errVisible: errEl ? getComputedStyle(errEl).display === 'block' : false,
			parentBorderRed: grp ? getComputedStyle(grp).borderLeftColor === 'rgb(185, 28, 28)' : false,
		};
		inp.value = orig;
		inp.dispatchEvent(new Event('input', { bubbles: true }));
		return JSON.stringify(res);
	})()`)
	for _, want := range []string{`"invalidMatched":true`, `"ariaInvalid":true`, `"descLinked":true`, `"errVisible":true`, `"parentBorderRed":true`} {
		if !strings.Contains(invalidCheck, want) {
			t.Fatalf("missing %s in :user-invalid / :has() interaction validation check: %s", want, invalidCheck)
		}
	}

	ebUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('edmondsblossom-matching-section');
		const inp = document.getElementById('ebl-name');
		const errEl = document.getElementById('ebl-name-error');
		const restoredClean = inp?.getAttribute('aria-invalid') === 'false' &&
			!(inp?.getAttribute('aria-describedby') || '').includes('ebl-name-error') &&
			(errEl ? getComputedStyle(errEl).display === 'none' : false);
		const sw = document.getElementById('ebl-tutte-switch');
		const switchOK = Boolean(sw && sw.hasAttribute('switch') && sw.labels?.length === 1);
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length >= 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED'),
			hasWarn: sec?.innerText.includes('WARN_ODD_COMPONENT_EXPOSED_STANDBY'),
			hasBreach: sec?.innerText.includes('VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			restoredClean,
			switchOK,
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
		`"restoredClean":true`,
		`"switchOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
		`"noHeadingInSummary":true`,
	} {
		if !strings.Contains(ebUI, want) {
			t.Fatalf("missing %s in EdmondsBlossom UI check on /servers: %s", want, ebUI)
		}
	}
	saveShot("after-wave45-servers-edmondsblossom-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers edmondsblossom")

	// 2. /networking: JohnsonsAPSP + range slider + anchor-positioned tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("johnsonsapsp-router-section")
	jhUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('johnsonsapsp-router-section');
		const slider = document.getElementById('jhn-cap-slider');
		const outEl = sec?.querySelector('output[data-slider-for="jhn-cap-slider"]');
		let sliderSynced = false;
		if (slider && outEl) {
			slider.value = '55';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
			sliderSynced = slider.style.getPropertyValue('--control-value') === '55' &&
				slider.getAttribute('aria-valuetext') === '55ms' &&
				outEl.textContent === '55ms' &&
				slider.labels?.length === 1;
			slider.value = '45';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('jhn-tab-pot-0');
		const tab1 = document.getElementById('jhn-tab-diam-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE'),
			hasWarn: sec?.innerText.includes('WARN_APSP_DIAMETER_NEAR_CEILING'),
			hasBreach: sec?.innerText.includes('VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderSynced,
			ringsOK,
			hasAnchorTablist: Boolean(anchorTablist),
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderSynced":true`,
		`"ringsOK":true`,
		`"hasAnchorTablist":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(jhUI, want) {
			t.Fatalf("missing %s in JohnsonsAPSP UI check on /networking: %s", want, jhUI)
		}
	}
	saveShot("after-wave45-networking-johnsonsapsp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking johnsonsapsp")

	// 3. /observability: MINRES + role="toolbar" focusgroup="toolbar wrap" + toggletip + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("minres-saddle-section")
	mrUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('minres-saddle-section');
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const resetBtn = bar?.querySelector('button[data-reset-form="mnr-form"]');
		const noPressedOnAction = resetBtn ? !resetBtn.hasAttribute('aria-pressed') : false;
		const warnBtn = bar?.querySelector('button[data-preset-value="ill_conditioned_saddle_slow_lanczos_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('mnr-preset')?.value === 'ill_conditioned_saddle_slow_lanczos_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const barAnnounced = (document.getElementById('mnr-toolbar-status')?.textContent || '').includes('ill_conditioned_saddle_slow_lanczos_warn');
		resetBtn?.click();
		const resetOK = document.getElementById('mnr-preset')?.value === 'certified_minres_indefinite_saddle_converged';

		const tipBtn = sec?.querySelector('button[interestfor="mnr-tip"][popovertarget="mnr-tip"]');
		const tipPop = document.getElementById('mnr-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';

		const tbl = document.getElementById('mnr-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('mnr-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'descending';
		const eigBtn = tbl?.querySelector('thead th[data-sort-label="Eigen Spectrum"] button[command="--sort"]');
		eigBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MINRES_SADDLE_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_INDEFINITE_HIGH_CONDITION_NUMBER'),
			hasBreach: sec?.innerText.includes('VIOLATED_SINGULAR_SADDLE_OR_STAGNATION'),
			hasToolbar: Boolean(bar),
			noPressedOnAction,
			presetSynced,
			barAnnounced,
			resetOK,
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
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasToolbar":true`,
		`"noPressedOnAction":true`,
		`"presetSynced":true`,
		`"barAnnounced":true`,
		`"resetOK":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":6`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(mrUI, want) {
			t.Fatalf("missing %s in MINRES UI check on /observability: %s", want, mrUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('mnr-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('mnr-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Eigen Spectrum',
			announced: statusTxt.includes('Sorted by Eigen Spectrum'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement on /observability, got %s", afterSortCheck)
	}
	saveShot("after-wave45-observability-minres-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability minres")

	// 4. /billing: Brent + brand-consistent checkbox + progress-ring + progress bars + closed details
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brent-equilibrium-section")
	btUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('brent-equilibrium-section');
		const chk = document.getElementById('brt-zeroin-check');
		const chkGrp = chk?.closest('.rf-w45-field-group');
		const accentOK = Boolean(chk && chk.labels?.length === 1 && chkGrp && getComputedStyle(chkGrp).accentColor !== 'auto');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT'),
			hasBreach: sec?.innerText.includes('VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH'),
			accentOK,
			ringsOK,
			barsOK,
			closedByDefault,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"accentOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
	} {
		if !strings.Contains(btUI, want) {
			t.Fatalf("missing %s in Brent UI check on /billing: %s", want, btUI)
		}
	}
	saveShot("after-wave45-billing-brent-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing brent")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("edmondsblossom-matching-section")
	saveShot("after-wave45-servers-edmondsblossom-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers edmondsblossom")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("johnsonsapsp-router-section")
	saveShot("after-wave45-networking-johnsonsapsp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking johnsonsapsp")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("minres-saddle-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#minres-saddle-section table.rf-w45-table-mnr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected MINRES table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave45-observability-minres-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability minres")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("brent-equilibrium-section")
	saveShot("after-wave45-billing-brent-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing brent")

	cdp.assertZeroBrowserErrors(t)
}
