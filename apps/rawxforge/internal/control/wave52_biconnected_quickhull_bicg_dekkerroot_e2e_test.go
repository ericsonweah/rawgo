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

func TestWave52BiconnectedQuickhullBiCGAndDekkerRoot(t *testing.T) {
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
		"wave52-admin@firstprinciplelab.test",
		"Hopcroft-Tarjan, Quickhull, Fletcher BiCG & Dekker Architect",
		"FirstPrinciple#2026!",
		"First Principle 431-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "bcc-quickhull-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave52-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave52-cli")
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
	repoDir := filepath.Join(baseDir, "wave52-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave52-bcc-quickhull-api", "fpl/wave52-bcc-quickhull-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 52 Biconnected, Quickhull, BiCG & Dekker", "430+ Milestone: Block-Cut Tree, Farthest-Apex Hull, Fletcher Dual BiCG & Contrapoint Root")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "bcc-quickhull-edge-service",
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
		Name:             "Hopcroft Quickhull Prod",
		Kind:             "production",
		Domain:           "wave52.biconnected.local",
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
	// PILLAR 1: Hopcroft-Tarjan Biconnected Components (/servers + HostAgent)
	// =========================================================================
	bcBrkOut := runCLI("biconnected-spof-drill", "--org-id", org.OrgID, "--name", "hourglass-spof-bcc-v56")
	var bcBrk domain.BiconnectedProofRecord
	if err := json.Unmarshal([]byte(bcBrkOut), &bcBrk); err != nil {
		t.Fatalf("unmarshal biconnected-spof-drill: %v\n%s", err, bcBrkOut)
	}
	if bcBrk.Verdict != "VIOLATED_CRITICAL_ARTICULATION_SPOF_BREACH" || bcBrk.GateBiconnectedSafe || !bcBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_CRITICAL_ARTICULATION_SPOF_BREACH on HostAgent, got %+v", bcBrk)
	}

	bcWrnOut := runCLI("biconnected-leaf-drill", "--org-id", org.OrgID, "--name", "leaf-bridge-bcc-v56")
	var bcWrn domain.BiconnectedProofRecord
	if err := json.Unmarshal([]byte(bcWrnOut), &bcWrn); err != nil {
		t.Fatalf("unmarshal biconnected-leaf-drill: %v\n%s", err, bcWrnOut)
	}
	if bcWrn.Verdict != "WARN_PERIPHERAL_CUT_VERTEX_LEAF_BLOCK" || !bcWrn.GateBiconnectedSafe || !bcWrn.HostAgentVerified {
		t.Fatalf("expected WARN_PERIPHERAL_CUT_VERTEX_LEAF_BLOCK on HostAgent, got %+v", bcWrn)
	}

	bcOKOut := runCLI("biconnected-certify", "--org-id", org.OrgID, "--name", "prod-8node-prism-bcc-v56")
	var bcOK domain.BiconnectedProofRecord
	if err := json.Unmarshal([]byte(bcOKOut), &bcOK); err != nil {
		t.Fatalf("unmarshal biconnected-certify: %v\n%s", err, bcOKOut)
	}
	if bcOK.Verdict != "CERTIFIED_HOPCROFT_TARJAN_2VERTEX_BICONNECTED" || !bcOK.GateBiconnectedSafe || !bcOK.HostAgentVerified || bcOK.ArticulationCutCount != 0 {
		t.Fatalf("expected CERTIFIED_HOPCROFT_TARJAN_2VERTEX_BICONNECTED on HostAgent, got %+v", bcOK)
	}
	bcListOut := runCLI("biconnected-list", "--org-id", org.OrgID)
	if !strings.Contains(bcListOut, bcOK.ProofID) || !strings.Contains(bcListOut, bcBrk.ProofID) {
		t.Fatalf("expected biconnected-list to include proofs:\n%s", bcListOut)
	}

	// =========================================================================
	// PILLAR 2: Barber-Dobkin-Huhdanpaa Quickhull (/networking + HostAgent)
	// =========================================================================
	qhBrkOut := runCLI("quickhull-burst-drill", "--org-id", org.OrgID, "--name", "burst-54ms-qh-v56")
	var qhBrk domain.QuickhullProofRecord
	if err := json.Unmarshal([]byte(qhBrkOut), &qhBrk); err != nil {
		t.Fatalf("unmarshal quickhull-burst-drill: %v\n%s", err, qhBrkOut)
	}
	if qhBrk.Verdict != "VIOLATED_QUICKHULL_ENVELOPE_SLA_BREACH" || qhBrk.GateQuickhullSafe || !qhBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_QUICKHULL_ENVELOPE_SLA_BREACH on HostAgent, got %+v", qhBrk)
	}

	qhWrnOut := runCLI("quickhull-flare-drill", "--org-id", org.OrgID, "--name", "flare-38ms-qh-v56")
	var qhWrn domain.QuickhullProofRecord
	if err := json.Unmarshal([]byte(qhWrnOut), &qhWrn); err != nil {
		t.Fatalf("unmarshal quickhull-flare-drill: %v\n%s", err, qhWrnOut)
	}
	if qhWrn.Verdict != "WARN_QUICKHULL_APEX_FLARE_NEAR_SLA_CAP" || !qhWrn.GateQuickhullSafe || !qhWrn.HostAgentVerified {
		t.Fatalf("expected WARN_QUICKHULL_APEX_FLARE_NEAR_SLA_CAP on HostAgent, got %+v", qhWrn)
	}

	qhOKOut := runCLI("quickhull-certify", "--org-id", org.OrgID, "--name", "prod-20sample-qh-v56")
	var qhOK domain.QuickhullProofRecord
	if err := json.Unmarshal([]byte(qhOKOut), &qhOK); err != nil {
		t.Fatalf("unmarshal quickhull-certify: %v\n%s", err, qhOKOut)
	}
	if qhOK.Verdict != "CERTIFIED_QUICKHULL_FARTHEST_APEX_OPTIMAL" || !qhOK.GateQuickhullSafe || !qhOK.HostAgentVerified || qhOK.HullVerticesH != 6 {
		t.Fatalf("expected CERTIFIED_QUICKHULL_FARTHEST_APEX_OPTIMAL with h=6 on HostAgent, got %+v", qhOK)
	}
	qhListOut := runCLI("quickhull-list", "--org-id", org.OrgID)
	if !strings.Contains(qhListOut, qhOK.ProofID) || !strings.Contains(qhListOut, qhBrk.ProofID) {
		t.Fatalf("expected quickhull-list to include proofs:\n%s", qhListOut)
	}

	// =========================================================================
	// PILLAR 3: Fletcher Dual-Tridiagonal BiCG (/observability)
	// =========================================================================
	bgBrkOut := runCLI("bicg-breakdown-drill", "--org-id", org.OrgID, "--name", "ortho-rho0-bicg-v56")
	var bgBrk domain.BiCGScanRecord
	if err := json.Unmarshal([]byte(bgBrkOut), &bgBrk); err != nil {
		t.Fatalf("unmarshal bicg-breakdown-drill: %v\n%s", err, bgBrkOut)
	}
	if bgBrk.Verdict != "VIOLATED_BICG_LANCZOS_BREAKDOWN_OR_STAGNATION" || bgBrk.GateBiCGSafe {
		t.Fatalf("expected VIOLATED_BICG_LANCZOS_BREAKDOWN_OR_STAGNATION, got %+v", bgBrk)
	}

	bgWrnOut := runCLI("bicg-skew-drill", "--org-id", org.OrgID, "--name", "skew73-dual-bicg-v56")
	var bgWrn domain.BiCGScanRecord
	if err := json.Unmarshal([]byte(bgWrnOut), &bgWrn); err != nil {
		t.Fatalf("unmarshal bicg-skew-drill: %v\n%s", err, bgWrnOut)
	}
	if bgWrn.Verdict != "WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW" || !bgWrn.GateBiCGSafe {
		t.Fatalf("expected WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW, got %+v", bgWrn)
	}

	bgOKOut := runCLI("bicg-scan", "--org-id", org.OrgID, "--name", "prod-6node-bicg-v56")
	var bgOK domain.BiCGScanRecord
	if err := json.Unmarshal([]byte(bgOKOut), &bgOK); err != nil {
		t.Fatalf("unmarshal bicg-scan: %v\n%s", err, bgOKOut)
	}
	if bgOK.Verdict != "CERTIFIED_BICG_FLETCHER_DUAL_CONVERGED" || !bgOK.GateBiCGSafe || !bgOK.DualSystemConvergedOK {
		t.Fatalf("expected CERTIFIED_BICG_FLETCHER_DUAL_CONVERGED, got %+v", bgOK)
	}
	bgListOut := runCLI("bicg-list", "--org-id", org.OrgID)
	if !strings.Contains(bgListOut, bgOK.ScanID) || !strings.Contains(bgListOut, bgBrk.ScanID) {
		t.Fatalf("expected bicg-list to include scans:\n%s", bgListOut)
	}

	// =========================================================================
	// PILLAR 4: Dekker Contrapoint Secant-Bisection (/billing)
	// =========================================================================
	dkBrkOut := runCLI("dekkerroot-surge-drill", "--org-id", org.OrgID, "--name", "surge-698-dekker-v56")
	var dkBrk domain.DekkerRootPlanRecord
	if err := json.Unmarshal([]byte(dkBrkOut), &dkBrk); err != nil {
		t.Fatalf("unmarshal dekkerroot-surge-drill: %v\n%s", err, dkBrkOut)
	}
	if dkBrk.Verdict != "VIOLATED_DEKKER_BRACKET_OR_BUDGET_BREACH" || dkBrk.GateDekkerSafe {
		t.Fatalf("expected VIOLATED_DEKKER_BRACKET_OR_BUDGET_BREACH, got %+v", dkBrk)
	}

	dkWrnOut := runCLI("dekkerroot-stall-drill", "--org-id", org.OrgID, "--name", "steep-fallback-dekker-v56")
	var dkWrn domain.DekkerRootPlanRecord
	if err := json.Unmarshal([]byte(dkWrnOut), &dkWrn); err != nil {
		t.Fatalf("unmarshal dekkerroot-stall-drill: %v\n%s", err, dkWrnOut)
	}
	if dkWrn.Verdict != "WARN_CONTRAPOINT_STALL_FALLBACK_NEAR_CAP" || !dkWrn.GateDekkerSafe {
		t.Fatalf("expected WARN_CONTRAPOINT_STALL_FALLBACK_NEAR_CAP, got %+v", dkWrn)
	}

	dkOKOut := runCLI("dekkerroot-solve", "--org-id", org.OrgID, "--name", "prod-4pool-dekker-v56")
	var dkOK domain.DekkerRootPlanRecord
	if err := json.Unmarshal([]byte(dkOKOut), &dkOK); err != nil {
		t.Fatalf("unmarshal dekkerroot-solve: %v\n%s", err, dkOKOut)
	}
	if dkOK.Verdict != "CERTIFIED_DEKKER_CONTRAPOINT_SECANT_OPTIMAL" || !dkOK.GateDekkerSafe || !dkOK.SuperlinearGainVerified {
		t.Fatalf("expected CERTIFIED_DEKKER_CONTRAPOINT_SECANT_OPTIMAL, got %+v", dkOK)
	}
	dkListOut := runCLI("dekkerroot-list", "--org-id", org.OrgID)
	if !strings.Contains(dkListOut, dkOK.PlanID) || !strings.Contains(dkListOut, dkBrk.PlanID) {
		t.Fatalf("expected dekkerroot-list to include plans:\n%s", dkListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V56 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave52#BiconnectedQuickhullBiCGDekker431!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave52-dr-restored"), snapBytes, "Wave52#BiconnectedQuickhullBiCGDekker431!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBiconnectedProofs,
		domain.TableQuickhullProofs,
		domain.TableBiCGScans,
		domain.TableDekkerRootPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 52 Migration v56 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave52-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Biconnected + <article class="rf-w52-article-card"> + content-based-styling (:has([data-cut-alert])) + style-parent-with-has
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("biconnected-hopcroft-section")
	bcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('biconnected-hopcroft-section');
		const articles = sec ? [...sec.querySelectorAll('article.rf-w52-article-card')] : [];
		const articleSemanticsOK = articles.length === 3 && articles.every((a) =>
			getComputedStyle(a).containerType.includes('inline-size') &&
			a.firstElementChild?.tagName === 'HEADER' &&
			a.lastElementChild?.tagName === 'FOOTER'
		);
		// Verify content-based-styling: certified prism has 0 cut alerts (:not(:has([data-cut-alert]))), warn/breach have [data-cut-alert]
		const contentBasedOK = Boolean(
			!articles[0]?.querySelector('[data-cut-alert]') &&
			articles[1]?.querySelector('[data-cut-alert]') &&
			articles[2]?.querySelector('[data-cut-alert]') &&
			getComputedStyle(articles[1]).boxShadow !== 'none'
		);
		// Verify style-parent-with-has on .rf-w52-form-section when input becomes invalid and resets cleanly
		const inp = document.getElementById('bcc-name');
		const formSec = inp?.closest('.rf-w52-form-section');
		let parentHasOK = false;
		if (inp && formSec) {
			const prev = inp.value;
			inp.value = 'x';
			inp.dispatchEvent(new Event('input', { bubbles: true }));
			inp.dispatchEvent(new Event('invalid', { bubbles: false }));
			const redBorder = getComputedStyle(formSec).borderInlineStartColor === 'rgb(220, 38, 38)';
			inp.value = prev;
			inp.classList.remove('user-invalid-fallback');
			inp.dispatchEvent(new Event('input', { bubbles: true }));
			inp.dispatchEvent(new Event('change', { bubbles: true }));
			const restoredClean = getComputedStyle(formSec).borderInlineStartColor !== 'rgb(220, 38, 38)';
			parentHasOK = redBorder && restoredClean;
		}
		const badgesInsideOK = articles.length === 3 && articles.every((a) => {
			const b = a.querySelector(':scope > header > .rf-badge');
			return Boolean(b && b.getBoundingClientRect().right <= a.getBoundingClientRect().right + 0.5);
		});
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_HOPCROFT_TARJAN_2VERTEX_BICONNECTED'),
			hasWarn: sec?.innerText.includes('WARN_PERIPHERAL_CUT_VERTEX_LEAF_BLOCK'),
			hasBreach: sec?.innerText.includes('VIOLATED_CRITICAL_ARTICULATION_SPOF_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			articleSemanticsOK,
			contentBasedOK,
			parentHasOK,
			badgesInsideOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"articleSemanticsOK":true`,
		`"contentBasedOK":true`,
		`"parentHasOK":true`,
		`"badgesInsideOK":true`,
	} {
		if !strings.Contains(bcUI, want) {
			t.Fatalf("missing %s in Biconnected UI check on /servers: %s", want, bcUI)
		}
	}
	saveShot("after-wave52-servers-biconnected-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers biconnected")

	// 2. /networking: Quickhull + slider + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("quickhull-apex-section")
	qhUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('quickhull-apex-section');
		const slider = document.getElementById('qhl-lat-slider');
		if (slider) {
			slider.value = '54';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="qhl-lat-slider"]')?.textContent === '54ms';
		const tab0 = document.getElementById('qhl-tab-hull-0');
		const tab1 = document.getElementById('qhl-tab-facet-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_QUICKHULL_FARTHEST_APEX_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_QUICKHULL_APEX_FLARE_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_QUICKHULL_ENVELOPE_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderOK,
			switchedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderOK":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(qhUI, want) {
			t.Fatalf("missing %s in Quickhull UI check on /networking: %s", want, qhUI)
		}
	}
	saveShot("after-wave52-networking-quickhull-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking quickhull")

	// 3. /observability: BiCG + viewport-aware-dropdowns (popover="auto" button group without role="menu" or aria-haspopup) + sortable-table
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bicg-fletcher-section")
	bgUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bicg-fletcher-section');
		const flyBtn = sec?.querySelector('button[popovertarget="bicg-flyout"]');
		const flyPop = document.getElementById('bicg-flyout');
		const noMenuRoleOK = Boolean(
			flyBtn && !flyBtn.hasAttribute('aria-haspopup') &&
			flyPop && !flyPop.hasAttribute('role')
		);
		flyBtn?.click();
		const flyOpenedOK = Boolean(flyPop && flyPop.matches(':popover-open'));
		const warnPick = flyPop?.querySelector('button[data-flyout-value="high_skew_biconjugate_near_cap_warn"]');
		warnPick?.click();
		const flySelectedAndClosedOK = document.getElementById('bicg-preset')?.value === 'high_skew_biconjugate_near_cap_warn' && !flyPop?.matches(':popover-open');
		// Restore clean preset in form
		const sel = document.getElementById('bicg-preset');
		if (sel) sel.value = 'certified_bicg_fletcher_dual_converged';
		const tbl = document.getElementById('bicg-table-0');
		const adjBtn = tbl?.querySelector('thead th[data-sort-label="Adjoint State"] button[command="--sort"]');
		adjBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BICG_FLETCHER_DUAL_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW'),
			hasBreach: sec?.innerText.includes('VIOLATED_BICG_LANCZOS_BREAKDOWN_OR_STAGNATION'),
			noMenuRoleOK,
			flyOpenedOK,
			flySelectedAndClosedOK,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"noMenuRoleOK":true`,
		`"flyOpenedOK":true`,
		`"flySelectedAndClosedOK":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(bgUI, want) {
			t.Fatalf("missing %s in BiCG UI check on /observability: %s", want, bgUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave52-observability-bicg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability bicg")

	// 4. /billing: DekkerRoot + choice-card (:has(> input:checked) layout-stable) + progress rings & bars
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("dekkerroot-contrapoint-section")
	dkUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dekkerroot-contrapoint-section');
		const choiceLbl = sec?.querySelector('label.rf-w52-choice-card');
		const choiceInp = document.getElementById('dkr-bis-check');
		let choiceLayoutStableOK = false;
		if (choiceLbl && choiceInp) {
			const hChecked = choiceLbl.getBoundingClientRect().height;
			choiceInp.checked = false;
			const hUnchecked = choiceLbl.getBoundingClientRect().height;
			choiceInp.checked = true;
			choiceLayoutStableOK = Math.abs(hChecked - hUnchecked) < 0.5;
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DEKKER_CONTRAPOINT_SECANT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_CONTRAPOINT_STALL_FALLBACK_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_DEKKER_BRACKET_OR_BUDGET_BREACH'),
			choiceLayoutStableOK,
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"choiceLayoutStableOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(dkUI, want) {
			t.Fatalf("missing %s in DekkerRoot UI check on /billing: %s", want, dkUI)
		}
	}
	saveShot("after-wave52-billing-dekkerroot-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing dekkerroot")

	// Mobile 390x844 captures + @container stacked article header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("biconnected-hopcroft-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#biconnected-hopcroft-section article.rf-w52-article-card > header');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected article.rf-w52-article-card > header to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave52-servers-biconnected-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers biconnected")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("quickhull-apex-section")
	saveShot("after-wave52-networking-quickhull-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking quickhull")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("bicg-fletcher-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#bicg-fletcher-section table.rf-w52-table-bicg');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Fletcher BiCG table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave52-observability-bicg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability bicg")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("dekkerroot-contrapoint-section")
	saveShot("after-wave52-billing-dekkerroot-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing dekkerroot")

	cdp.assertZeroBrowserErrors(t)
}
