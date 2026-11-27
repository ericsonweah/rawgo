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

func TestWave55AhoCorasickSplayTreeGCRAndAitken(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave55-admin@firstprinciplelab.test",
		"Aho-Corasick, SplayTree, Eisenstat GCR & Aitken-Wynn Architect",
		"FirstPrinciple#2026!",
		"First Principle 443-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "ahocorasick-splay-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave55-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave55-cli")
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
	repoDir := filepath.Join(baseDir, "wave55-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave55-ahocorasick-splay-api", "fpl/wave55-ahocorasick-splay-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 55 AhoCorasick, SplayTree, GCR & Aitken", "443 Primitives: Failure Automaton, Sleator-Tarjan Splay, Eisenstat GCR & Wynn Epsilon")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "ahocorasick-splay-edge-service",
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
		Name:             "AhoCorasick Splay Prod",
		Kind:             "production",
		Domain:           "wave55.ahocorasick.local",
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
	// PILLAR 1: Aho-Corasick O(N+M+Z) Automaton (/servers + HostAgent)
	// =========================================================================
	acBrkOut := runCLI("ahocorasick-ioc-drill", "--org-id", org.OrgID, "--name", "ioc-execve-ahc-v59")
	var acBrk domain.AhoCorasickProofRecord
	if err := json.Unmarshal([]byte(acBrkOut), &acBrk); err != nil {
		t.Fatalf("unmarshal ahocorasick-ioc-drill: %v\n%s", err, acBrkOut)
	}
	if acBrk.Verdict != "VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH" || acBrk.GateAhoCorasickSafe || !acBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH on HostAgent, got %+v", acBrk)
	}

	acWrnOut := runCLI("ahocorasick-probe-drill", "--org-id", org.OrgID, "--name", "chmod-cve-ahc-v59")
	var acWrn domain.AhoCorasickProofRecord
	if err := json.Unmarshal([]byte(acWrnOut), &acWrn); err != nil {
		t.Fatalf("unmarshal ahocorasick-probe-drill: %v\n%s", err, acWrnOut)
	}
	if acWrn.Verdict != "WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP" || !acWrn.GateAhoCorasickSafe || !acWrn.HostAgentVerified {
		t.Fatalf("expected WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP on HostAgent, got %+v", acWrn)
	}

	acOKOut := runCLI("ahocorasick-certify", "--org-id", org.OrgID, "--name", "prod-canary-ahc-v59")
	var acOK domain.AhoCorasickProofRecord
	if err := json.Unmarshal([]byte(acOKOut), &acOK); err != nil {
		t.Fatalf("unmarshal ahocorasick-certify: %v\n%s", err, acOKOut)
	}
	if acOK.Verdict != "CERTIFIED_AHO_CORASICK_LINEAR_CLEAN" || !acOK.GateAhoCorasickSafe || !acOK.HostAgentVerified || !acOK.NaiveSubstringAgreementOK || acOK.DictSuffixHitsCount < 1 {
		t.Fatalf("expected CERTIFIED_AHO_CORASICK_LINEAR_CLEAN on HostAgent, got %+v", acOK)
	}
	acListOut := runCLI("ahocorasick-list", "--org-id", org.OrgID)
	if !strings.Contains(acListOut, acOK.ProofID) || !strings.Contains(acListOut, acBrk.ProofID) {
		t.Fatalf("expected ahocorasick-list to include proofs:\n%s", acListOut)
	}

	// =========================================================================
	// PILLAR 2: Sleator-Tarjan SplayTree (/networking + HostAgent)
	// =========================================================================
	spBrkOut := runCLI("splaytree-comb-drill", "--org-id", org.OrgID, "--name", "comb-pingpong-spl-v59")
	var spBrk domain.SplayTreeProofRecord
	if err := json.Unmarshal([]byte(spBrkOut), &spBrk); err != nil {
		t.Fatalf("unmarshal splaytree-comb-drill: %v\n%s", err, spBrkOut)
	}
	if spBrk.Verdict != "VIOLATED_SPLAY_ROTATION_BUDGET_BREACH" || spBrk.GateSplaySafe || !spBrk.HostAgentVerified || !spBrk.AccessLemmaBoundVerified {
		t.Fatalf("expected VIOLATED_SPLAY_ROTATION_BUDGET_BREACH on HostAgent, got %+v", spBrk)
	}

	spWrnOut := runCLI("splaytree-churn-drill", "--org-id", org.OrgID, "--name", "stride-churn-spl-v59")
	var spWrn domain.SplayTreeProofRecord
	if err := json.Unmarshal([]byte(spWrnOut), &spWrn); err != nil {
		t.Fatalf("unmarshal splaytree-churn-drill: %v\n%s", err, spWrnOut)
	}
	if spWrn.Verdict != "WARN_SPLAY_WORKING_SET_CHURN_NEAR_CAP" || !spWrn.GateSplaySafe || !spWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SPLAY_WORKING_SET_CHURN_NEAR_CAP on HostAgent, got %+v", spWrn)
	}

	spOKOut := runCLI("splaytree-certify", "--org-id", org.OrgID, "--name", "prod-zipf16-spl-v59")
	var spOK domain.SplayTreeProofRecord
	if err := json.Unmarshal([]byte(spOKOut), &spOK); err != nil {
		t.Fatalf("unmarshal splaytree-certify: %v\n%s", err, spOKOut)
	}
	if spOK.Verdict != "CERTIFIED_SLEATOR_TARJAN_WORKING_SET_OPTIMAL" || !spOK.GateSplaySafe || !spOK.HostAgentVerified || !spOK.AccessLemmaBoundVerified {
		t.Fatalf("expected CERTIFIED_SLEATOR_TARJAN_WORKING_SET_OPTIMAL on HostAgent, got %+v", spOK)
	}
	spListOut := runCLI("splaytree-list", "--org-id", org.OrgID)
	if !strings.Contains(spListOut, spOK.ProofID) || !strings.Contains(spListOut, spBrk.ProofID) {
		t.Fatalf("expected splaytree-list to include proofs:\n%s", spListOut)
	}

	// =========================================================================
	// PILLAR 3: Eisenstat-Elman-Schultz GCR(m) (/observability)
	// =========================================================================
	gcBrkOut := runCLI("gcr-stagnation-drill", "--org-id", org.OrgID, "--name", "skewzero-stagn-gcr-v59")
	var gcBrk domain.GCRScanRecord
	if err := json.Unmarshal([]byte(gcBrkOut), &gcBrk); err != nil {
		t.Fatalf("unmarshal gcr-stagnation-drill: %v\n%s", err, gcBrkOut)
	}
	if gcBrk.Verdict != "VIOLATED_GCR_SKEW_STAGNATION_BREACH" || gcBrk.GateGCRSafe {
		t.Fatalf("expected VIOLATED_GCR_SKEW_STAGNATION_BREACH, got %+v", gcBrk)
	}

	gcWrnOut := runCLI("gcr-skew-drill", "--org-id", org.OrgID, "--name", "advection73-gcr-v59")
	var gcWrn domain.GCRScanRecord
	if err := json.Unmarshal([]byte(gcWrnOut), &gcWrn); err != nil {
		t.Fatalf("unmarshal gcr-skew-drill: %v\n%s", err, gcWrnOut)
	}
	if gcWrn.Verdict != "WARN_GCR_NONNORMAL_SKEW_NEAR_CAP" || !gcWrn.GateGCRSafe {
		t.Fatalf("expected WARN_GCR_NONNORMAL_SKEW_NEAR_CAP, got %+v", gcWrn)
	}

	gcOKOut := runCLI("gcr-scan", "--org-id", org.OrgID, "--name", "prod-6x6-gcr-v59")
	var gcOK domain.GCRScanRecord
	if err := json.Unmarshal([]byte(gcOKOut), &gcOK); err != nil {
		t.Fatalf("unmarshal gcr-scan: %v\n%s", err, gcOKOut)
	}
	if gcOK.Verdict != "CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED" || !gcOK.GateGCRSafe || !gcOK.ATAOrthogonalityVerified {
		t.Fatalf("expected CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED, got %+v", gcOK)
	}
	gcListOut := runCLI("gcr-list", "--org-id", org.OrgID)
	if !strings.Contains(gcListOut, gcOK.ScanID) || !strings.Contains(gcListOut, gcBrk.ScanID) {
		t.Fatalf("expected gcr-list to include scans:\n%s", gcListOut)
	}

	// =========================================================================
	// PILLAR 4: Aitken Delta^2 & Wynn Epsilon-Table (/billing)
	// =========================================================================
	atBrkOut := runCLI("aitken-surge-drill", "--org-id", org.OrgID, "--name", "surge-726-aitken-v59")
	var atBrk domain.AitkenPlanRecord
	if err := json.Unmarshal([]byte(atBrkOut), &atBrk); err != nil {
		t.Fatalf("unmarshal aitken-surge-drill: %v\n%s", err, atBrkOut)
	}
	if atBrk.Verdict != "VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH" || atBrk.GateAitkenSafe {
		t.Fatalf("expected VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH, got %+v", atBrk)
	}

	atWrnOut := runCLI("aitken-slow-drill", "--org-id", org.OrgID, "--name", "rho90-wynn-aitken-v59")
	var atWrn domain.AitkenPlanRecord
	if err := json.Unmarshal([]byte(atWrnOut), &atWrn); err != nil {
		t.Fatalf("unmarshal aitken-slow-drill: %v\n%s", err, atWrnOut)
	}
	if atWrn.Verdict != "WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP" || !atWrn.GateAitkenSafe {
		t.Fatalf("expected WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP, got %+v", atWrn)
	}

	atOKOut := runCLI("aitken-solve", "--org-id", org.OrgID, "--name", "prod-4pool-aitken-v59")
	var atOK domain.AitkenPlanRecord
	if err := json.Unmarshal([]byte(atOKOut), &atOK); err != nil {
		t.Fatalf("unmarshal aitken-solve: %v\n%s", err, atOKOut)
	}
	if atOK.Verdict != "CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL" || !atOK.GateAitkenSafe || !atOK.WynnCol2MatchesAitkenOK || !atOK.ExtrapolationGainVerified {
		t.Fatalf("expected CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL, got %+v", atOK)
	}
	atListOut := runCLI("aitken-list", "--org-id", org.OrgID)
	if !strings.Contains(atListOut, atOK.PlanID) || !strings.Contains(atListOut, atBrk.PlanID) {
		t.Fatalf("expected aitken-list to include plans:\n%s", atListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V59 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave55#AhoCorasickSplayGCRAitken443!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave55-dr-restored"), snapBytes, "Wave55#AhoCorasickSplayGCRAitken443!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableAhoCorasickProofs,
		domain.TableSplayTreeProofs,
		domain.TableGCRScans,
		domain.TableAitkenPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 55 Migration v59 table %s, got %v", tbl, drRep.TableRowCounts)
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
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave55-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: AhoCorasick + defer-rendering-heavy-content (content-visibility: auto) + interest-triggered-action-previews + copy-button
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ahocorasick-automaton-section")
	acUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('ahocorasick-automaton-section');
		const stage = document.getElementById('ahc-preview-stage');
		const warnChip = sec?.querySelector('button[interestfor="ahc-preview-stage"][data-effect="suspicious-warn"]');
		const deferredAutoOK = Boolean(sec && getComputedStyle(sec).contentVisibility === 'auto');
		const noLiveRegionOnInterestOK = Boolean(stage && !stage.hasAttribute('role') && !stage.hasAttribute('aria-live'));
		let interestPreviewOK = false;
		if (stage && warnChip) {
			const ev = new Event('interest');
			ev.source = warnChip;
			stage.dispatchEvent(ev);
			const activeOK = stage.dataset.preview === 'suspicious-warn' && stage.textContent.includes('chmod 777');
			stage.dispatchEvent(new Event('loseinterest'));
			const clearedOK = !stage.dataset.preview;
			interestPreviewOK = activeOK && clearedOK;
		}
		const copyBtn = sec?.querySelector('button.rf-w55-copy-btn');
		const tip = copyBtn?.nextElementSibling;
		const copyStructureOK = Boolean(
			copyBtn &&
			copyBtn.getAttribute('type') === 'button' &&
			!copyBtn.disabled &&
			tip?.getAttribute('role') === 'status' &&
			!copyBtn.contains(tip) &&
			copyBtn.getBoundingClientRect().width >= 24 &&
			copyBtn.getBoundingClientRect().height >= 24
		);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_AHO_CORASICK_LINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_AHO_CORASICK_SUSPICIOUS_SUFFIX_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_AHO_CORASICK_CRITICAL_IOC_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			deferredAutoOK,
			noLiveRegionOnInterestOK,
			interestPreviewOK,
			copyStructureOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"deferredAutoOK":true`,
		`"noLiveRegionOnInterestOK":true`,
		`"interestPreviewOK":true`,
		`"copyStructureOK":true`,
	} {
		if !strings.Contains(acUI, want) {
			t.Fatalf("missing %s in AhoCorasick UI check on /servers: %s", want, acUI)
		}
	}
	saveShot("after-wave55-servers-ahocorasick-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers ahocorasick")

	// 2. /networking: SplayTree + prevent-page-scroll-under-modal-dialog (overscroll-behavior: contain on dialog:modal + overflow: hidden & overscroll-behavior: contain on ::backdrop, without mutating html/body overflow)
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("splaytree-sleator-section")
	spUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('splaytree-sleator-section');
		const openBtn = sec?.querySelector('button[commandfor="splay-lemma-dlg"][command="show-modal"]');
		const dlg = document.getElementById('splay-lemma-dlg');
		const closeBtn = dlg?.querySelector('button[commandfor="splay-lemma-dlg"][command="close"]');
		openBtn?.click();
		const dlgCS = dlg ? getComputedStyle(dlg) : null;
		const bdCS = dlg ? getComputedStyle(dlg, '::backdrop') : null;
		const rootCS = getComputedStyle(document.documentElement);
		const bodyCS = getComputedStyle(document.body);
		const scrollContainModalOK = Boolean(
			dlg?.open &&
			dlgCS?.overscrollBehaviorY === 'contain' &&
			bdCS?.overflowY === 'hidden' &&
			bdCS?.overscrollBehaviorY === 'contain' &&
			rootCS.overflowY !== 'hidden' &&
			bodyCS.position !== 'fixed'
		);
		closeBtn?.click();
		const modalClosedOK = Boolean(dlg && !dlg.open);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SLEATOR_TARJAN_WORKING_SET_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SPLAY_WORKING_SET_CHURN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SPLAY_ROTATION_BUDGET_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			scrollContainModalOK,
			modalClosedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"scrollContainModalOK":true`,
		`"modalClosedOK":true`,
	} {
		if !strings.Contains(spUI, want) {
			t.Fatalf("missing %s in SplayTree UI check on /networking: %s", want, spUI)
		}
	}
	time.Sleep(300 * time.Millisecond)
	saveShot("after-wave55-networking-splaytree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking splaytree")

	// 3. /observability: GCR(m) + defer-rendering-heavy-content (content-visibility: hidden cached toggle) + sortable table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gcr-eisenstat-section")
	gcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gcr-eisenstat-section');
		const cacheBtn = document.getElementById('gcr-ortho-btn');
		const cacheBox = document.getElementById('gcr-ortho-cache-0');
		const initialHiddenOK = Boolean(cacheBox && getComputedStyle(cacheBox).contentVisibility === 'hidden' && cacheBtn?.getAttribute('aria-expanded') === 'false');
		cacheBtn?.click();
		const revealedOK = Boolean(cacheBox && getComputedStyle(cacheBox).contentVisibility === 'visible' && cacheBtn?.getAttribute('aria-expanded') === 'true');
		cacheBtn?.click();
		const hiddenAgainOK = Boolean(cacheBox && getComputedStyle(cacheBox).contentVisibility === 'hidden');
		const tbl = document.getElementById('gcr-table-0');
		const skewBtn = tbl?.querySelector('thead th[data-sort-label="Row Skew"] button[command="--sort"]');
		skewBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GCR_ATA_ORTHOGONAL_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_GCR_NONNORMAL_SKEW_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_GCR_SKEW_STAGNATION_BREACH'),
			initialHiddenOK,
			revealedOK,
			hiddenAgainOK,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"initialHiddenOK":true`,
		`"revealedOK":true`,
		`"hiddenAgainOK":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(gcUI, want) {
			t.Fatalf("missing %s in GCR UI check on /observability: %s", want, gcUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave55-observability-gcr-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability gcr")

	// 4. /billing: Aitken-Wynn + copy-button click feedback (never disables button + opacity live bubble)
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("aitken-wynn-section")
	atUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('aitken-wynn-section');
		const copyBtn = sec?.querySelector('button.rf-w55-copy-btn');
		copyBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH'),
			notDisabledOnCopyOK: Boolean(copyBtn && !copyBtn.disabled),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"notDisabledOnCopyOK":true`,
	} {
		if !strings.Contains(atUI, want) {
			t.Fatalf("missing %s in Aitken UI check on /billing: %s", want, atUI)
		}
	}
	time.Sleep(120 * time.Millisecond)
	saveShot("after-wave55-billing-aitken-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing aitken")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + in-flow copy button on (hover: none) + @container stacked GCR table
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ahocorasick-automaton-section")
	coarseTargetOK := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#ahocorasick-automaton-section button[interestfor="ahc-preview-stage"]');
		const copyWrap = document.querySelector('#ahocorasick-automaton-section .rf-w55-copyable');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5 && copyWrap && getComputedStyle(copyWrap).display === 'flex'));
	})()`)
	if coarseTargetOK != "true" {
		t.Fatalf("expected >=44px touch target and in-flow flex copyable layout on mobile /servers ahocorasick")
	}
	saveShot("after-wave55-servers-ahocorasick-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers ahocorasick")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("splaytree-sleator-section")
	saveShot("after-wave55-networking-splaytree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking splaytree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("gcr-eisenstat-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#gcr-eisenstat-section table.rf-w55-table-gcr');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Eisenstat GCR table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave55-observability-gcr-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability gcr")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("aitken-wynn-section")
	saveShot("after-wave55-billing-aitken-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing aitken")

	cdp.assertZeroBrowserErrors(t)
}
