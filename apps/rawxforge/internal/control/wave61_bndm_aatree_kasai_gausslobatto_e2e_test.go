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

func TestWave61BNDMAATreeKasaiAndGaussLobatto(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave61-admin@firstprinciplelab.test",
		"BNDM, AA Tree, Kasai LCP & Gauss-Lobatto Architect",
		"FirstPrinciple#2026!",
		"First Principle 467-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "bndm-aatree-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave61-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave61-cli")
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
	repoDir := filepath.Join(baseDir, "wave61-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave61-bndm-aatree-api", "fpl/wave61-bndm-aatree-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 61 BNDM, AATree, Kasai & GaussLobatto", "467 Primitives: Navarro-Raffinot BNDM, Arne Andersson AA Tree, Kasai LCP & Gander-Gautschi Gauss-Lobatto")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "bndm-aatree-edge-service",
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
		Name:             "BNDM AATree Prod",
		Kind:             "production",
		Domain:           "wave61.bndmaatree.local",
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
	// PILLAR 1: Navarro-Raffinot BNDM Sublinear DAWG Certifier (/servers + HostAgent)
	// =========================================================================
	bnBrkOut := runCLI("bndm-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-frame-bnd-v65")
	var bnBrk domain.BNDMProofRecord
	if err := json.Unmarshal([]byte(bnBrkOut), &bnBrk); err != nil {
		t.Fatalf("unmarshal bndm-tamper-drill: %v\n%s", err, bnBrkOut)
	}
	if bnBrk.Verdict != "BREACH_BNDM_CRITICAL_TAMPER_SIGNATURE" || bnBrk.GateBNDMSafe || !bnBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_BNDM_CRITICAL_TAMPER_SIGNATURE on HostAgent, got %+v", bnBrk)
	}

	bnWrnOut := runCLI("bndm-leap-drill", "--org-id", org.OrgID, "--name", "short-leap-bnd-v65")
	var bnWrn domain.BNDMProofRecord
	if err := json.Unmarshal([]byte(bnWrnOut), &bnWrn); err != nil {
		t.Fatalf("unmarshal bndm-leap-drill: %v\n%s", err, bnWrnOut)
	}
	if bnWrn.Verdict != "WARN_BNDM_SHORT_LEAP_NEAR_CAP" || !bnWrn.GateBNDMSafe || !bnWrn.HostAgentVerified {
		t.Fatalf("expected WARN_BNDM_SHORT_LEAP_NEAR_CAP on HostAgent, got %+v", bnWrn)
	}

	bnOKOut := runCLI("bndm-certify", "--org-id", org.OrgID, "--name", "prod-bndm-dawg-v65")
	var bnOK domain.BNDMProofRecord
	if err := json.Unmarshal([]byte(bnOKOut), &bnOK); err != nil {
		t.Fatalf("unmarshal bndm-certify: %v\n%s", err, bnOKOut)
	}
	if bnOK.Verdict != "CERTIFIED_BNDM_SUBLINEAR_DAWG_CLEAN" || !bnOK.GateBNDMSafe || !bnOK.HostAgentVerified || !bnOK.ReverseBitmaskValidOK || !bnOK.SublinearByteSkipVerified || !bnOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_BNDM_SUBLINEAR_DAWG_CLEAN on HostAgent, got %+v", bnOK)
	}
	bnListOut := runCLI("bndm-list", "--org-id", org.OrgID)
	if !strings.Contains(bnListOut, bnOK.ProofID) || !strings.Contains(bnListOut, bnBrk.ProofID) {
		t.Fatalf("expected bndm-list to include proofs:\n%s", bnListOut)
	}

	// =========================================================================
	// PILLAR 2: Arne Andersson Level-Balanced AA Routing Tree (/networking + HostAgent)
	// =========================================================================
	aaBrkOut := runCLI("aatree-breach-drill", "--org-id", org.OrgID, "--name", "churn-cap-aat-v65")
	var aaBrk domain.AATreeProofRecord
	if err := json.Unmarshal([]byte(aaBrkOut), &aaBrk); err != nil {
		t.Fatalf("unmarshal aatree-breach-drill: %v\n%s", err, aaBrkOut)
	}
	if aaBrk.Verdict != "BREACH_AATREE_REBALANCE_CAP_EXCEEDED" || aaBrk.GateAATreeSafe || !aaBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_AATREE_REBALANCE_CAP_EXCEEDED on HostAgent, got %+v", aaBrk)
	}

	aaWrnOut := runCLI("aatree-split-drill", "--org-id", org.OrgID, "--name", "desc-split-aat-v65")
	var aaWrn domain.AATreeProofRecord
	if err := json.Unmarshal([]byte(aaWrnOut), &aaWrn); err != nil {
		t.Fatalf("unmarshal aatree-split-drill: %v\n%s", err, aaWrnOut)
	}
	if aaWrn.Verdict != "WARN_AATREE_SKEW_SPLIT_NEAR_CAP" || !aaWrn.GateAATreeSafe || !aaWrn.HostAgentVerified {
		t.Fatalf("expected WARN_AATREE_SKEW_SPLIT_NEAR_CAP on HostAgent, got %+v", aaWrn)
	}

	aaOKOut := runCLI("aatree-certify", "--org-id", org.OrgID, "--name", "prod-anycast-aat-v65")
	var aaOK domain.AATreeProofRecord
	if err := json.Unmarshal([]byte(aaOKOut), &aaOK); err != nil {
		t.Fatalf("unmarshal aatree-certify: %v\n%s", err, aaOKOut)
	}
	if aaOK.Verdict != "CERTIFIED_AATREE_LEVEL_BALANCED_OPTIMAL" || !aaOK.GateAATreeSafe || !aaOK.HostAgentVerified || !aaOK.NoLeftHorizontalLinksOK || !aaOK.NoDoubleRightHorizontalOK || !aaOK.LevelStepInvariantsOK || !aaOK.SortedInorderExactOK {
		t.Fatalf("expected CERTIFIED_AATREE_LEVEL_BALANCED_OPTIMAL on HostAgent, got %+v", aaOK)
	}
	aaListOut := runCLI("aatree-list", "--org-id", org.OrgID)
	if !strings.Contains(aaListOut, aaOK.ProofID) || !strings.Contains(aaListOut, aaBrk.ProofID) {
		t.Fatalf("expected aatree-list to include proofs:\n%s", aaListOut)
	}

	// =========================================================================
	// PILLAR 3: Kasai O(N) Suffix-Array & LCP Scanner (/observability)
	// =========================================================================
	ksBrkOut := runCLI("kasai-cascade-drill", "--org-id", org.OrgID, "--name", "cascade-storm-kas-v65")
	var ksBrk domain.KasaiScanRecord
	if err := json.Unmarshal([]byte(ksBrkOut), &ksBrk); err != nil {
		t.Fatalf("unmarshal kasai-cascade-drill: %v\n%s", err, ksBrkOut)
	}
	if ksBrk.Verdict != "BREACH_KASAI_CASCADE_REPEAT_CAP" || ksBrk.GateKasaiSafe {
		t.Fatalf("expected BREACH_KASAI_CASCADE_REPEAT_CAP, got %+v", ksBrk)
	}

	ksWrnOut := runCLI("kasai-repeat-drill", "--org-id", org.OrgID, "--name", "retry-burst-kas-v65")
	var ksWrn domain.KasaiScanRecord
	if err := json.Unmarshal([]byte(ksWrnOut), &ksWrn); err != nil {
		t.Fatalf("unmarshal kasai-repeat-drill: %v\n%s", err, ksWrnOut)
	}
	if ksWrn.Verdict != "WARN_KASAI_REPEAT_LCP_NEAR_CAP" || !ksWrn.GateKasaiSafe {
		t.Fatalf("expected WARN_KASAI_REPEAT_LCP_NEAR_CAP, got %+v", ksWrn)
	}

	ksOKOut := runCLI("kasai-scan", "--org-id", org.OrgID, "--name", "prod-kasai-lcp-v65")
	var ksOK domain.KasaiScanRecord
	if err := json.Unmarshal([]byte(ksOKOut), &ksOK); err != nil {
		t.Fatalf("unmarshal kasai-scan: %v\n%s", err, ksOKOut)
	}
	if ksOK.Verdict != "CERTIFIED_KASAI_LCP_LINEAR_CLEAN" || !ksOK.GateKasaiSafe || !ksOK.LinearTwoNBoundOK || !ksOK.DistinctSubstringsOracleOK || !ksOK.LCPAndPatternOracleOK {
		t.Fatalf("expected CERTIFIED_KASAI_LCP_LINEAR_CLEAN, got %+v", ksOK)
	}
	ksListOut := runCLI("kasai-list", "--org-id", org.OrgID)
	if !strings.Contains(ksListOut, ksOK.ScanID) || !strings.Contains(ksListOut, ksBrk.ScanID) {
		t.Fatalf("expected kasai-list to include scans:\n%s", ksListOut)
	}

	// =========================================================================
	// PILLAR 4: Gander-Gautschi Gauss-Lobatto / Kronrod-Lobatto Quadrature (/billing)
	// =========================================================================
	glBrkOut := runCLI("gausslobatto-breach-drill", "--org-id", org.OrgID, "--name", "overcap-glo-v65")
	var glBrk domain.GaussLobattoPlanRecord
	if err := json.Unmarshal([]byte(glBrkOut), &glBrk); err != nil {
		t.Fatalf("unmarshal gausslobatto-breach-drill: %v\n%s", err, glBrkOut)
	}
	if glBrk.Verdict != "BREACH_GAUSS_LOBATTO_BUDGET_EXCEEDED" || glBrk.GateGaussLobattoSafe {
		t.Fatalf("expected BREACH_GAUSS_LOBATTO_BUDGET_EXCEEDED, got %+v", glBrk)
	}

	glWrnOut := runCLI("gausslobatto-ramp-drill", "--org-id", org.OrgID, "--name", "ramp-warn-glo-v65")
	var glWrn domain.GaussLobattoPlanRecord
	if err := json.Unmarshal([]byte(glWrnOut), &glWrn); err != nil {
		t.Fatalf("unmarshal gausslobatto-ramp-drill: %v\n%s", err, glWrnOut)
	}
	if glWrn.Verdict != "WARN_GAUSS_LOBATTO_SPEND_NEAR_CAP" || !glWrn.GateGaussLobattoSafe {
		t.Fatalf("expected WARN_GAUSS_LOBATTO_SPEND_NEAR_CAP, got %+v", glWrn)
	}

	glOKOut := runCLI("gausslobatto-solve", "--org-id", org.OrgID, "--name", "prod-3pool-glo-v65")
	var glOK domain.GaussLobattoPlanRecord
	if err := json.Unmarshal([]byte(glOKOut), &glOK); err != nil {
		t.Fatalf("unmarshal gausslobatto-solve: %v\n%s", err, glOKOut)
	}
	if glOK.Verdict != "CERTIFIED_GAUSS_LOBATTO_ENDPOINT_OPTIMAL" || !glOK.GateGaussLobattoSafe || !glOK.Degree5And9ExactOK || !glOK.SharedBoundaryReuseOK || !glOK.AnalyticExactAgreementOK {
		t.Fatalf("expected CERTIFIED_GAUSS_LOBATTO_ENDPOINT_OPTIMAL, got %+v", glOK)
	}
	glListOut := runCLI("gausslobatto-list", "--org-id", org.OrgID)
	if !strings.Contains(glListOut, glOK.PlanID) || !strings.Contains(glListOut, glBrk.PlanID) {
		t.Fatalf("expected gausslobatto-list to include plans:\n%s", glListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V65 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave61#BNDMAATreeKasaiGaussLobatto467!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave61-dr-restored"), snapBytes, "Wave61#BNDMAATreeKasaiGaussLobatto467!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBNDMProofs,
		domain.TableAATreeProofs,
		domain.TableKasaiScans,
		domain.TableGaussLobattoPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 61 Migration v65 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave61-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Navarro-Raffinot BNDM + modern-web-guidance `accordion` & `single-line-overflow` check
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("bndm-dawg-section")

	bnUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bndm-dawg-section');
		const acc = document.getElementById('bndm-acc-0');
		const btn = acc?.querySelector('[command="--toggle-w61-all"]');
		const sum = acc?.querySelector('details > summary');
		const sl = sum?.querySelector('.rf-w61-single-line');
		const sumCS = sum ? getComputedStyle(sum) : null;
		const slCS = sl ? getComputedStyle(sl) : null;
		const noHeadingInSummary = acc ? acc.querySelector('summary :is(h1,h2,h3,h4,h5,h6)') === null : false;
		const initialExpanded = btn?.getAttribute('aria-expanded');
		btn?.click();
		const afterExpandAll = btn?.getAttribute('aria-expanded');
		const collapseSpan = btn?.querySelector('.rf-w61-lbl-collapse');
		const collapseVisibleOK = Boolean(collapseSpan && getComputedStyle(collapseSpan).display !== 'none' && collapseSpan.offsetWidth > 0);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BNDM_SUBLINEAR_DAWG_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_BNDM_SHORT_LEAP_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_BNDM_CRITICAL_TAMPER_SIGNATURE'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			accordionOK: Boolean(
				noHeadingInSummary &&
				sumCS && sumCS.listStyleType === 'none' &&
				initialExpanded === 'false' &&
				afterExpandAll === 'true' &&
				collapseVisibleOK
			),
			singleLineOK: Boolean(
				slCS &&
				slCS.overflowX === 'hidden' &&
				slCS.whiteSpace === 'nowrap' &&
				slCS.textOverflow === 'ellipsis'
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"accordionOK":true`,
		`"singleLineOK":true`,
	} {
		if !strings.Contains(bnUI, want) {
			t.Fatalf("missing %s in BNDM UI check on /servers: %s", want, bnUI)
		}
	}
	time.Sleep(300 * time.Millisecond)
	saveShot("after-wave61-servers-bndm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers bndm")

	// 2. /networking: Arne Andersson AA Tree + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("aatree-andersson-section")
	aaUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('aatree-andersson-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_AATREE_LEVEL_BALANCED_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_AATREE_SKEW_SPLIT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_AATREE_REBALANCE_CAP_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(aaUI, want) {
			t.Fatalf("missing %s in AATree UI check on /networking: %s", want, aaUI)
		}
	}
	saveShot("after-wave61-networking-aatree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking aatree")

	// 3. /observability: Kasai O(N) Suffix-Array & LCP Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kasai-lcp-section")
	ksUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kasai-lcp-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KASAI_LCP_LINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_KASAI_REPEAT_LCP_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_KASAI_CASCADE_REPEAT_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(ksUI, want) {
			t.Fatalf("missing %s in Kasai UI check on /observability: %s", want, ksUI)
		}
	}
	saveShot("after-wave61-observability-kasai-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability kasai")

	// 4. /billing: Gander-Gautschi Gauss-Lobatto / Kronrod-Lobatto Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausslobatto-endpoint-section")
	glUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gausslobatto-endpoint-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_LOBATTO_ENDPOINT_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_LOBATTO_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_LOBATTO_BUDGET_EXCEEDED'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(glUI, want) {
			t.Fatalf("missing %s in GaussLobatto UI check on /billing: %s", want, glUI)
		}
	}
	saveShot("after-wave61-billing-gausslobatto-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gausslobatto")

	// Mobile 390x844 captures + single-line-overflow truncation & touch disclosure verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("bndm-dawg-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('bnd-submit-btn');
		const sl = document.querySelector('#bndm-dawg-section .rf-w61-single-line');
		return String(Boolean(
			btn && btn.getBoundingClientRect().height >= 43.5 &&
			sl && getComputedStyle(sl).overflowX === 'hidden'
		));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target and single-line overflow:hidden on 390x844 /servers bndm")
	}
	saveShot("after-wave61-servers-bndm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers bndm")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("aatree-andersson-section")
	saveShot("after-wave61-networking-aatree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking aatree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kasai-lcp-section")
	saveShot("after-wave61-observability-kasai-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability kasai")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausslobatto-endpoint-section")
	saveShot("after-wave61-billing-gausslobatto-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gausslobatto")

	cdp.assertZeroBrowserErrors(t)
}
