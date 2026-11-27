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

func TestWave59SundaySearchRedBlackTwoWayAndClenshawCurtis(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave59-admin@firstprinciplelab.test",
		"Sunday, Red-Black, Two-Way & Clenshaw-Curtis Architect",
		"FirstPrinciple#2026!",
		"First Principle 459-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sunday-redblack-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave59-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave59-cli")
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
	repoDir := filepath.Join(baseDir, "wave59-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave59-sunday-redblack-api", "fpl/wave59-sunday-redblack-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 59 SundaySearch, RedBlack, TwoWay & ClenshawCurtis", "459 Primitives: Sunday Quick-Search m+1, Red-Black Tree, Crochemore-Perrin Two-Way & Clenshaw-Curtis Spectral")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "sunday-redblack-edge-service",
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
		Name:             "Sunday RedBlack Prod",
		Kind:             "production",
		Domain:           "wave59.sundayrb.local",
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
	// PILLAR 1: Sunday Quick-Search m+1 Next-Byte Stream Certifier (/servers + HostAgent)
	// =========================================================================
	sunBrkOut := runCLI("sundaysearch-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-frame-sun-v63")
	var sunBrk domain.SundaySearchProofRecord
	if err := json.Unmarshal([]byte(sunBrkOut), &sunBrk); err != nil {
		t.Fatalf("unmarshal sundaysearch-tamper-drill: %v\n%s", err, sunBrkOut)
	}
	if sunBrk.Verdict != "BREACH_SUNDAY_CRITICAL_TAMPER_SIGNATURE" || sunBrk.GateSundaySafe || !sunBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_SUNDAY_CRITICAL_TAMPER_SIGNATURE on HostAgent, got %+v", sunBrk)
	}

	sunWrnOut := runCLI("sundaysearch-shift-drill", "--org-id", org.OrgID, "--name", "short-shift-sun-v63")
	var sunWrn domain.SundaySearchProofRecord
	if err := json.Unmarshal([]byte(sunWrnOut), &sunWrn); err != nil {
		t.Fatalf("unmarshal sundaysearch-shift-drill: %v\n%s", err, sunWrnOut)
	}
	if sunWrn.Verdict != "WARN_SUNDAY_SHORT_SHIFT_NEAR_CAP" || !sunWrn.GateSundaySafe || !sunWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SUNDAY_SHORT_SHIFT_NEAR_CAP on HostAgent, got %+v", sunWrn)
	}

	sunOKOut := runCLI("sundaysearch-certify", "--org-id", org.OrgID, "--name", "prod-sunday-scanner-v63")
	var sunOK domain.SundaySearchProofRecord
	if err := json.Unmarshal([]byte(sunOKOut), &sunOK); err != nil {
		t.Fatalf("unmarshal sundaysearch-certify: %v\n%s", err, sunOKOut)
	}
	if sunOK.Verdict != "CERTIFIED_SUNDAY_QUICKSEARCH_CLEAN" || !sunOK.GateSundaySafe || !sunOK.HostAgentVerified || !sunOK.MaxShiftMPlus1Verified || !sunOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_SUNDAY_QUICKSEARCH_CLEAN on HostAgent, got %+v", sunOK)
	}
	sunListOut := runCLI("sundaysearch-list", "--org-id", org.OrgID)
	if !strings.Contains(sunListOut, sunOK.ProofID) || !strings.Contains(sunListOut, sunBrk.ProofID) {
		t.Fatalf("expected sundaysearch-list to include proofs:\n%s", sunListOut)
	}

	// =========================================================================
	// PILLAR 2: Guibas-Sedgewick / CLRS Red-Black Tree (/networking + HostAgent)
	// =========================================================================
	rbBrkOut := runCLI("redblack-breach-drill", "--org-id", org.OrgID, "--name", "fixup-storm-rb-v63")
	var rbBrk domain.RedBlackProofRecord
	if err := json.Unmarshal([]byte(rbBrkOut), &rbBrk); err != nil {
		t.Fatalf("unmarshal redblack-breach-drill: %v\n%s", err, rbBrkOut)
	}
	if rbBrk.Verdict != "BREACH_REDBLACK_FIXUP_CAP_EXCEEDED" || rbBrk.GateRedBlackSafe || !rbBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_REDBLACK_FIXUP_CAP_EXCEEDED on HostAgent, got %+v", rbBrk)
	}

	rbWrnOut := runCLI("redblack-churn-drill", "--org-id", org.OrgID, "--name", "recolor-churn-rb-v63")
	var rbWrn domain.RedBlackProofRecord
	if err := json.Unmarshal([]byte(rbWrnOut), &rbWrn); err != nil {
		t.Fatalf("unmarshal redblack-churn-drill: %v\n%s", err, rbWrnOut)
	}
	if rbWrn.Verdict != "WARN_REDBLACK_FIXUP_CHURN_NEAR_CAP" || !rbWrn.GateRedBlackSafe || !rbWrn.HostAgentVerified {
		t.Fatalf("expected WARN_REDBLACK_FIXUP_CHURN_NEAR_CAP on HostAgent, got %+v", rbWrn)
	}

	rbOKOut := runCLI("redblack-certify", "--org-id", org.OrgID, "--name", "prod-interpop-rb-v63")
	var rbOK domain.RedBlackProofRecord
	if err := json.Unmarshal([]byte(rbOKOut), &rbOK); err != nil {
		t.Fatalf("unmarshal redblack-certify: %v\n%s", err, rbOKOut)
	}
	if rbOK.Verdict != "CERTIFIED_REDBLACK_BLACKHEIGHT_OPTIMAL" || !rbOK.GateRedBlackSafe || !rbOK.HostAgentVerified || !rbOK.UniformBlackHeightOK || !rbOK.LogarithmicHeightBoundOK {
		t.Fatalf("expected CERTIFIED_REDBLACK_BLACKHEIGHT_OPTIMAL on HostAgent, got %+v", rbOK)
	}
	rbListOut := runCLI("redblack-list", "--org-id", org.OrgID)
	if !strings.Contains(rbListOut, rbOK.ProofID) || !strings.Contains(rbListOut, rbBrk.ProofID) {
		t.Fatalf("expected redblack-list to include proofs:\n%s", rbListOut)
	}

	// =========================================================================
	// PILLAR 3: Crochemore-Perrin Critical-Factorization Two-Way Scanner (/observability)
	// =========================================================================
	twBrkOut := runCLI("twoway-cascade-drill", "--org-id", org.OrgID, "--name", "cascade-burst-tw-v63")
	var twBrk domain.TwoWayScanRecord
	if err := json.Unmarshal([]byte(twBrkOut), &twBrk); err != nil {
		t.Fatalf("unmarshal twoway-cascade-drill: %v\n%s", err, twBrkOut)
	}
	if twBrk.Verdict != "BREACH_TWOWAY_CRITICAL_CASCADE" || twBrk.GateTwoWaySafe {
		t.Fatalf("expected BREACH_TWOWAY_CRITICAL_CASCADE, got %+v", twBrk)
	}

	twWrnOut := runCLI("twoway-periodic-drill", "--org-id", org.OrgID, "--name", "periodic-retry-tw-v63")
	var twWrn domain.TwoWayScanRecord
	if err := json.Unmarshal([]byte(twWrnOut), &twWrn); err != nil {
		t.Fatalf("unmarshal twoway-periodic-drill: %v\n%s", err, twWrnOut)
	}
	if twWrn.Verdict != "WARN_TWOWAY_PERIODIC_BURST_NEAR_CAP" || !twWrn.GateTwoWaySafe {
		t.Fatalf("expected WARN_TWOWAY_PERIODIC_BURST_NEAR_CAP, got %+v", twWrn)
	}

	twOKOut := runCLI("twoway-scan", "--org-id", org.OrgID, "--name", "prod-twoway-scanner-v63")
	var twOK domain.TwoWayScanRecord
	if err := json.Unmarshal([]byte(twOKOut), &twOK); err != nil {
		t.Fatalf("unmarshal twoway-scan: %v\n%s", err, twOKOut)
	}
	if twOK.Verdict != "CERTIFIED_TWOWAY_CRITICAL_FACTOR_CLEAN" || !twOK.GateTwoWaySafe || !twOK.CriticalSplitBoundOK || !twOK.TwoNComparisonBoundOK || !twOK.NaiveOracleExactOK {
		t.Fatalf("expected CERTIFIED_TWOWAY_CRITICAL_FACTOR_CLEAN, got %+v", twOK)
	}
	twListOut := runCLI("twoway-list", "--org-id", org.OrgID)
	if !strings.Contains(twListOut, twOK.ScanID) || !strings.Contains(twListOut, twBrk.ScanID) {
		t.Fatalf("expected twoway-list to include scans:\n%s", twListOut)
	}

	// =========================================================================
	// PILLAR 4: Clenshaw-Curtis Spectral Chebyshev-Extrema Quadrature (/billing)
	// =========================================================================
	ccBrkOut := runCLI("clenshawcurtis-breach-drill", "--org-id", org.OrgID, "--name", "surge-cap-cc16-v63")
	var ccBrk domain.ClenshawCurtisPlanRecord
	if err := json.Unmarshal([]byte(ccBrkOut), &ccBrk); err != nil {
		t.Fatalf("unmarshal clenshawcurtis-breach-drill: %v\n%s", err, ccBrkOut)
	}
	if ccBrk.Verdict != "BREACH_CLENSHAW_CURTIS_BUDGET_EXCEEDED" || ccBrk.GateClenshawCurtisSafe {
		t.Fatalf("expected BREACH_CLENSHAW_CURTIS_BUDGET_EXCEEDED, got %+v", ccBrk)
	}

	ccWrnOut := runCLI("clenshawcurtis-harmonic-drill", "--org-id", org.OrgID, "--name", "harmonic-warn-cc16-v63")
	var ccWrn domain.ClenshawCurtisPlanRecord
	if err := json.Unmarshal([]byte(ccWrnOut), &ccWrn); err != nil {
		t.Fatalf("unmarshal clenshawcurtis-harmonic-drill: %v\n%s", err, ccWrnOut)
	}
	if ccWrn.Verdict != "WARN_CLENSHAW_CURTIS_SPEND_NEAR_CAP" || !ccWrn.GateClenshawCurtisSafe {
		t.Fatalf("expected WARN_CLENSHAW_CURTIS_SPEND_NEAR_CAP, got %+v", ccWrn)
	}

	ccOKOut := runCLI("clenshawcurtis-solve", "--org-id", org.OrgID, "--name", "prod-4pool-cc16-v63")
	var ccOK domain.ClenshawCurtisPlanRecord
	if err := json.Unmarshal([]byte(ccOKOut), &ccOK); err != nil {
		t.Fatalf("unmarshal clenshawcurtis-solve: %v\n%s", err, ccOKOut)
	}
	if ccOK.Verdict != "CERTIFIED_CLENSHAW_CURTIS_SPECTRAL_OPTIMAL" || !ccOK.GateClenshawCurtisSafe || !ccOK.ChebyshevDegreeExactOK || !ccOK.AnalyticExactAgreementOK || !ccOK.NestedNodeReuseOK {
		t.Fatalf("expected CERTIFIED_CLENSHAW_CURTIS_SPECTRAL_OPTIMAL, got %+v", ccOK)
	}
	ccListOut := runCLI("clenshawcurtis-list", "--org-id", org.OrgID)
	if !strings.Contains(ccListOut, ccOK.PlanID) || !strings.Contains(ccListOut, ccBrk.PlanID) {
		t.Fatalf("expected clenshawcurtis-list to include plans:\n%s", ccListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V63 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave59#SundayRedBlackTwoWayClenshawCurtis459!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave59-dr-restored"), snapBytes, "Wave59#SundayRedBlackTwoWayClenshawCurtis459!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSundaySearchProofs,
		domain.TableRedBlackProofs,
		domain.TableTwoWayScans,
		domain.TableClenshawCurtisPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 59 Migration v63 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave59-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Sunday Quick-Search + validate-input-after-interaction + accessible-error-announcement + style-parent-with-has + card
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("sundaysearch-shift-section")

	initialDiag := cdp.evalString(t, `(() => {
		const inp = document.getElementById('sun-scanner-name');
		const hint = document.getElementById('sun-scanner-hint');
		const article = document.querySelector('#sundaysearch-shift-section article.rf-w59-card');
		if (!inp || !hint || !article) return '{}';
		const directTags = Array.from(article.children).map((c) => c.tagName.toLowerCase()).join(',');
		return JSON.stringify({
			ariaInvalidInitial: inp.getAttribute('aria-invalid'),
			describedByInitial: inp.getAttribute('aria-describedby'),
			hintAboveInput: hint.getBoundingClientRect().bottom <= inp.getBoundingClientRect().top + 2,
			containerType: getComputedStyle(article).containerType,
			directTags,
		});
	})()`)
	for _, want := range []string{
		`"ariaInvalidInitial":"false"`,
		`"describedByInitial":"sun-scanner-hint"`,
		`"hintAboveInput":true`,
		`"containerType":"inline-size"`,
		`"directTags":"header,div,footer"`,
	} {
		if !strings.Contains(initialDiag, want) {
			t.Fatalf("missing %s in initial Wave 59 card/form check on /servers: %s", want, initialDiag)
		}
	}

	// Trigger invalid state via checkValidity() ('invalid' event) + verify :has() parent border & conditional aria-describedby
	invalidDiag := cdp.evalString(t, `(() => {
		const inp = document.getElementById('sun-scanner-name');
		const card = document.getElementById('sundaysearch-form-card');
		const errIcon = document.querySelector('#sun-scanner-name-err [role="img"][aria-label="Error"]');
		if (!inp || !card) return '{}';
		inp.value = '!';
		inp.dispatchEvent(new Event('input', { bubbles: true }));
		const validCheck = inp.checkValidity();
		return JSON.stringify({
			validCheck,
			borderColor: getComputedStyle(card).getPropertyValue('border-inline-start-color'),
			ariaInvalid: inp.getAttribute('aria-invalid'),
			hasHintAndError: inp.getAttribute('aria-describedby') === 'sun-scanner-hint sun-scanner-name-err',
			hasAccessibleIcon: Boolean(errIcon),
		});
	})()`)
	for _, want := range []string{
		`"validCheck":false`,
		`"borderColor":"rgb(220, 38, 38)"`,
		`"ariaInvalid":"true"`,
		`"hasHintAndError":true`,
		`"hasAccessibleIcon":true`,
	} {
		if !strings.Contains(invalidDiag, want) {
			t.Fatalf("missing %s in invalid Wave 59 form check on /servers: %s", want, invalidDiag)
		}
	}

	// Restore valid input so form returns to clean state before screenshot
	cdp.evalString(t, `(() => {
		const inp = document.getElementById('sun-scanner-name');
		if (inp) {
			inp.value = 'sunday-nextbyte-v63';
			inp.dispatchEvent(new Event('input', { bubbles: true }));
		}
		return '';
	})()`)

	sunUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sundaysearch-shift-section');
		const inp = document.getElementById('sun-scanner-name');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_SUNDAY_QUICKSEARCH_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_SUNDAY_SHORT_SHIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_SUNDAY_CRITICAL_TAMPER_SIGNATURE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			restoredValid: Boolean(inp && inp.getAttribute('aria-invalid') === 'false' && inp.getAttribute('aria-describedby') === 'sun-scanner-hint'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"restoredValid":true`,
	} {
		if !strings.Contains(sunUI, want) {
			t.Fatalf("missing %s in SundaySearch UI check on /servers: %s", want, sunUI)
		}
	}
	saveShot("after-wave59-servers-sundaysearch-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers sundaysearch")

	// 2. /networking: Red-Black Tree + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("redblack-tree-section")
	rbUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('redblack-tree-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_REDBLACK_BLACKHEIGHT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_REDBLACK_FIXUP_CHURN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_REDBLACK_FIXUP_CAP_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(rbUI, want) {
			t.Fatalf("missing %s in RedBlack UI check on /networking: %s", want, rbUI)
		}
	}
	saveShot("after-wave59-networking-redblack-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking redblack")

	// 3. /observability: Crochemore-Perrin Critical-Factorization Two-Way Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("twoway-scanner-section")
	twUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('twoway-scanner-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TWOWAY_CRITICAL_FACTOR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_TWOWAY_PERIODIC_BURST_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_TWOWAY_CRITICAL_CASCADE'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(twUI, want) {
			t.Fatalf("missing %s in TwoWay UI check on /observability: %s", want, twUI)
		}
	}
	saveShot("after-wave59-observability-twoway-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability twoway")

	// 4. /billing: Clenshaw-Curtis Spectral Chebyshev-Extrema Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("clenshawcurtis-spectral-section")
	ccUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('clenshawcurtis-spectral-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CLENSHAW_CURTIS_SPECTRAL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_CLENSHAW_CURTIS_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_CLENSHAW_CURTIS_BUDGET_EXCEEDED'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(ccUI, want) {
			t.Fatalf("missing %s in ClenshawCurtis UI check on /billing: %s", want, ccUI)
		}
	}
	saveShot("after-wave59-billing-clenshawcurtis-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing clenshawcurtis")

	// Mobile 390x844 captures + coarse pointer 44px touch targets
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("sundaysearch-shift-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('sun-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target on 390x844 /servers sundaysearch")
	}
	saveShot("after-wave59-servers-sundaysearch-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers sundaysearch")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("redblack-tree-section")
	saveShot("after-wave59-networking-redblack-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking redblack")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("twoway-scanner-section")
	saveShot("after-wave59-observability-twoway-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability twoway")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("clenshawcurtis-spectral-section")
	saveShot("after-wave59-billing-clenshawcurtis-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing clenshawcurtis")

	cdp.assertZeroBrowserErrors(t)
}
