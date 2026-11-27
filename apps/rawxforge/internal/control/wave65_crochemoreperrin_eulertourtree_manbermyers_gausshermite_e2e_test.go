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

func TestWave65CrochemorePerrinEulerTourManberMyersAndGaussHermite(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave65-admin@firstprinciplelab.test",
		"Crochemore-Perrin 480th & Euler-Tour Architect",
		"FirstPrinciple#2026!",
		"First Principle 483-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "crochemore-euler-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave65-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave65-cli")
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

	repoDir := filepath.Join(baseDir, "wave65-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave65-twoway-eulertour-api", "fpl/wave65-twoway-eulertour-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 65 Crochemore-Perrin 480th, Euler-Tour, Manber-Myers & Gauss-Hermite", "483 Primitives Milestone")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "twoway-eulertour-edge-service",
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
		Name:             "TwoWay EulerTour Prod",
		Kind:             "production",
		Domain:           "wave65.twowayeulertour.local",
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
	// PILLAR 1 (480th Milestone): Crochemore-Perrin Two-Way (/servers + HostAgent)
	// =========================================================================
	cpBrkOut := runCLI("crochemoreperrin-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-cp-480")
	var cpBrk domain.CrochemorePerrinProofRecord
	if err := json.Unmarshal([]byte(cpBrkOut), &cpBrk); err != nil {
		t.Fatalf("unmarshal crochemoreperrin-tamper-drill: %v\n%s", err, cpBrkOut)
	}
	if cpBrk.Verdict != "BREACH_CROCHEMORE_PERRIN_TAMPER" || cpBrk.GateCrochemorePerrinSafe || !cpBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_CROCHEMORE_PERRIN_TAMPER on HostAgent, got %+v", cpBrk)
	}

	cpWrnOut := runCLI("crochemoreperrin-shift-drill", "--org-id", org.OrgID, "--name", "shift-warn-cp-480")
	var cpWrn domain.CrochemorePerrinProofRecord
	if err := json.Unmarshal([]byte(cpWrnOut), &cpWrn); err != nil {
		t.Fatalf("unmarshal crochemoreperrin-shift-drill: %v\n%s", err, cpWrnOut)
	}
	if cpWrn.Verdict != "WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP" || !cpWrn.GateCrochemorePerrinSafe || !cpWrn.HostAgentVerified {
		t.Fatalf("expected WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP on HostAgent, got %+v", cpWrn)
	}

	cpOKOut := runCLI("crochemoreperrin-certify", "--org-id", org.OrgID, "--name", "prod-480th-twoway-v69")
	var cpOK domain.CrochemorePerrinProofRecord
	if err := json.Unmarshal([]byte(cpOKOut), &cpOK); err != nil {
		t.Fatalf("unmarshal crochemoreperrin-certify: %v\n%s", err, cpOKOut)
	}
	if cpOK.Verdict != "CERTIFIED_CROCHEMORE_PERRIN_TWOWAY_CLEAN" || !cpOK.GateCrochemorePerrinSafe || !cpOK.HostAgentVerified || !cpOK.CriticalFactTheoremOK || !cpOK.LinearTwoNBoundOK || !cpOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_CROCHEMORE_PERRIN_TWOWAY_CLEAN on HostAgent, got %+v", cpOK)
	}
	cpListOut := runCLI("crochemoreperrin-list", "--org-id", org.OrgID)
	if !strings.Contains(cpListOut, cpOK.ProofID) || !strings.Contains(cpListOut, cpBrk.ProofID) {
		t.Fatalf("expected crochemoreperrin-list to include proofs:\n%s", cpListOut)
	}

	// =========================================================================
	// PILLAR 2 (481st): Henzinger-King Dynamic Euler-Tour Forest (/networking + HostAgent)
	// =========================================================================
	etBrkOut := runCLI("eulertourtree-breach-drill", "--org-id", org.OrgID, "--name", "churn-cap-ett-481")
	var etBrk domain.EulerTourProofRecord
	if err := json.Unmarshal([]byte(etBrkOut), &etBrk); err != nil {
		t.Fatalf("unmarshal eulertourtree-breach-drill: %v\n%s", err, etBrkOut)
	}
	if etBrk.Verdict != "BREACH_EULER_TOUR_CHURN_EXCEEDED" || etBrk.GateEulerTourSafe || !etBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_EULER_TOUR_CHURN_EXCEEDED on HostAgent, got %+v", etBrk)
	}

	etWrnOut := runCLI("eulertourtree-rejoin-drill", "--org-id", org.OrgID, "--name", "rejoin-warn-ett-481")
	var etWrn domain.EulerTourProofRecord
	if err := json.Unmarshal([]byte(etWrnOut), &etWrn); err != nil {
		t.Fatalf("unmarshal eulertourtree-rejoin-drill: %v\n%s", err, etWrnOut)
	}
	if etWrn.Verdict != "WARN_EULER_TOUR_REJOIN_NEAR_CAP" || !etWrn.GateEulerTourSafe || !etWrn.HostAgentVerified {
		t.Fatalf("expected WARN_EULER_TOUR_REJOIN_NEAR_CAP on HostAgent, got %+v", etWrn)
	}

	etOKOut := runCLI("eulertourtree-certify", "--org-id", org.OrgID, "--name", "prod-backbone-ett-v69")
	var etOK domain.EulerTourProofRecord
	if err := json.Unmarshal([]byte(etOKOut), &etOK); err != nil {
		t.Fatalf("unmarshal eulertourtree-certify: %v\n%s", err, etOKOut)
	}
	if etOK.Verdict != "CERTIFIED_EULER_TOUR_SUBTREE_OPTIMAL" || !etOK.GateEulerTourSafe || !etOK.HostAgentVerified || !etOK.TourLength3KMinus2OK || !etOK.SubtreeAggregateOracleOK || !etOK.AcyclicForestComponentsOK {
		t.Fatalf("expected CERTIFIED_EULER_TOUR_SUBTREE_OPTIMAL on HostAgent, got %+v", etOK)
	}
	etListOut := runCLI("eulertourtree-list", "--org-id", org.OrgID)
	if !strings.Contains(etListOut, etOK.ProofID) || !strings.Contains(etListOut, etBrk.ProofID) {
		t.Fatalf("expected eulertourtree-list to include proofs:\n%s", etListOut)
	}

	// =========================================================================
	// PILLAR 3 (482nd): Manber-Myers Bucket-Promotion & LCP Scanner (/observability)
	// =========================================================================
	mmBrkOut := runCLI("manbermyers-storm-drill", "--org-id", org.OrgID, "--name", "storm-mm-482")
	var mmBrk domain.ManberMyersScanRecord
	if err := json.Unmarshal([]byte(mmBrkOut), &mmBrk); err != nil {
		t.Fatalf("unmarshal manbermyers-storm-drill: %v\n%s", err, mmBrkOut)
	}
	if mmBrk.Verdict != "BREACH_MANBER_MYERS_ANOMALY_CAP" || mmBrk.GateManberMyersSafe {
		t.Fatalf("expected BREACH_MANBER_MYERS_ANOMALY_CAP, got %+v", mmBrk)
	}

	mmWrnOut := runCLI("manbermyers-promotion-drill", "--org-id", org.OrgID, "--name", "promo-warn-mm-482")
	var mmWrn domain.ManberMyersScanRecord
	if err := json.Unmarshal([]byte(mmWrnOut), &mmWrn); err != nil {
		t.Fatalf("unmarshal manbermyers-promotion-drill: %v\n%s", err, mmWrnOut)
	}
	if mmWrn.Verdict != "WARN_MANBER_MYERS_PROMOTION_NEAR_CAP" || !mmWrn.GateManberMyersSafe {
		t.Fatalf("expected WARN_MANBER_MYERS_PROMOTION_NEAR_CAP, got %+v", mmWrn)
	}

	mmOKOut := runCLI("manbermyers-scan", "--org-id", org.OrgID, "--name", "prod-manber-myers-v69")
	var mmOK domain.ManberMyersScanRecord
	if err := json.Unmarshal([]byte(mmOKOut), &mmOK); err != nil {
		t.Fatalf("unmarshal manbermyers-scan: %v\n%s", err, mmOKOut)
	}
	if mmOK.Verdict != "CERTIFIED_MANBER_MYERS_BUCKET_CLEAN" || !mmOK.GateManberMyersSafe || !mmOK.AllBucketsSingletonOK || !mmOK.DirectSuffixOracleExactOK || !mmOK.LCPAccelIntervalExactOK {
		t.Fatalf("expected CERTIFIED_MANBER_MYERS_BUCKET_CLEAN, got %+v", mmOK)
	}
	mmListOut := runCLI("manbermyers-list", "--org-id", org.OrgID)
	if !strings.Contains(mmListOut, mmOK.ScanID) || !strings.Contains(mmListOut, mmBrk.ScanID) {
		t.Fatalf("expected manbermyers-list to include scans:\n%s", mmListOut)
	}

	// =========================================================================
	// PILLAR 4 (483rd): Golub-Welsch Gauss-Hermite Shock Quadrature (/billing)
	// =========================================================================
	ghBrkOut := runCLI("gausshermite-breach-drill", "--org-id", org.OrgID, "--name", "overcap-ghm-483")
	var ghBrk domain.GaussHermitePlanRecord
	if err := json.Unmarshal([]byte(ghBrkOut), &ghBrk); err != nil {
		t.Fatalf("unmarshal gausshermite-breach-drill: %v\n%s", err, ghBrkOut)
	}
	if ghBrk.Verdict != "BREACH_GAUSS_HERMITE_BUDGET_EXCEEDED" || ghBrk.GateGaussHermiteSafe {
		t.Fatalf("expected BREACH_GAUSS_HERMITE_BUDGET_EXCEEDED, got %+v", ghBrk)
	}

	ghWrnOut := runCLI("gausshermite-volatility-drill", "--org-id", org.OrgID, "--name", "volatility-warn-ghm-483")
	var ghWrn domain.GaussHermitePlanRecord
	if err := json.Unmarshal([]byte(ghWrnOut), &ghWrn); err != nil {
		t.Fatalf("unmarshal gausshermite-volatility-drill: %v\n%s", err, ghWrnOut)
	}
	if ghWrn.Verdict != "WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP" || !ghWrn.GateGaussHermiteSafe {
		t.Fatalf("expected WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP, got %+v", ghWrn)
	}

	ghOKOut := runCLI("gausshermite-solve", "--org-id", org.OrgID, "--name", "prod-483rd-hermite-v69")
	var ghOK domain.GaussHermitePlanRecord
	if err := json.Unmarshal([]byte(ghOKOut), &ghOK); err != nil {
		t.Fatalf("unmarshal gausshermite-solve: %v\n%s", err, ghOKOut)
	}
	if ghOK.Verdict != "CERTIFIED_GAUSS_HERMITE_SHOCK_OPTIMAL" || !ghOK.GateGaussHermiteSafe || !ghOK.MomentExact2NMinus1OK || !ghOK.SymmetricNodesWeightsSqrtPiOK || !ghOK.BeatsTruncatedGaussianTrapOK {
		t.Fatalf("expected CERTIFIED_GAUSS_HERMITE_SHOCK_OPTIMAL, got %+v", ghOK)
	}
	ghListOut := runCLI("gausshermite-list", "--org-id", org.OrgID)
	if !strings.Contains(ghListOut, ghOK.PlanID) || !strings.Contains(ghListOut, ghBrk.PlanID) {
		t.Fatalf("expected gausshermite-list to include plans:\n%s", ghListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V69 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave65#CrochemoreEulerManberHermite483!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave65-dr-restored"), snapBytes, "Wave65#CrochemoreEulerManberHermite483!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableCrochemorePerrinProofs,
		domain.TableEulerTourProofs,
		domain.TableManberMyersScans,
		domain.TableGaussHermitePlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 65 Migration v69 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave65-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: 480th Milestone Crochemore-Perrin + `interactions-in-complex-layouts` & `card`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoreperrin-twoway-section")

	cpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('crochemoreperrin-twoway-section');
		const col = sec?.querySelector('.rf-w65-isolated-column');
		const card = col?.querySelector('article.rf-w65-adaptive-card');
		const colCS = col ? getComputedStyle(col) : null;
		const cardCS = card ? getComputedStyle(card) : null;
		const directTags = card ? Array.from(card.children).map(el => el.tagName) : [];
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_CROCHEMORE_PERRIN_TWOWAY_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_CROCHEMORE_PERRIN_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			has480Badge: sec?.innerText.includes('480th'),
			containmentOK: Boolean(col && colCS && colCS.contentVisibility === 'auto' && col.dataset.rfContainedReady === '1'),
			adaptiveCardOK: Boolean(
				card &&
				cardCS &&
				cardCS.containerType === 'inline-size' &&
				directTags.join(',') === 'HEADER,DIV,FOOTER'
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"has480Badge":true`,
		`"containmentOK":true`,
		`"adaptiveCardOK":true`,
	} {
		if !strings.Contains(cpUI, want) {
			t.Fatalf("missing %s in CrochemorePerrin UI check on /servers: %s", want, cpUI)
		}
	}
	saveShot("after-wave65-servers-crochemoreperrin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers crochemoreperrin")

	// 2. /networking: 481st Henzinger-King Dynamic Euler-Tour Forest + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("eulertourtree-henzinger-section")
	etUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('eulertourtree-henzinger-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_EULER_TOUR_SUBTREE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_EULER_TOUR_REJOIN_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_EULER_TOUR_CHURN_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(etUI, want) {
			t.Fatalf("missing %s in EulerTourTree UI check on /networking: %s", want, etUI)
		}
	}
	saveShot("after-wave65-networking-eulertourtree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking eulertourtree")

	// 3. /observability: 482nd Manber-Myers Bucket-Promotion & LCP Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("manbermyers-bucket-section")
	mmUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('manbermyers-bucket-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_MANBER_MYERS_BUCKET_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_MANBER_MYERS_PROMOTION_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_MANBER_MYERS_ANOMALY_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(mmUI, want) {
			t.Fatalf("missing %s in ManberMyers UI check on /observability: %s", want, mmUI)
		}
	}
	saveShot("after-wave65-observability-manbermyers-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability manbermyers")

	// 4. /billing: 483rd Golub-Welsch Gauss-Hermite Two-Sided Shock Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausshermite-shock-section")
	ghUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gausshermite-shock-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_HERMITE_SHOCK_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_HERMITE_VOLATILITY_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_HERMITE_BUDGET_EXCEEDED'),
			has483Badge: sec?.innerText.includes('483rd'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has483Badge":true`,
	} {
		if !strings.Contains(ghUI, want) {
			t.Fatalf("missing %s in GaussHermite UI check on /billing: %s", want, ghUI)
		}
	}
	saveShot("after-wave65-billing-gausshermite-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gausshermite")

	// Mobile 390x844 captures + touch target & single-column @container adaptation check
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("crochemoreperrin-twoway-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('cp480-submit-btn');
		const grid = document.querySelector('#crochemoreperrin-twoway-section .rf-w65-metric-grid');
		const cols = grid ? getComputedStyle(grid).gridTemplateColumns.trim().split(/\s+/).length : 0;
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5 && cols === 1));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target and single-column @container card layout on 390x844 /servers crochemoreperrin")
	}
	saveShot("after-wave65-servers-crochemoreperrin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers crochemoreperrin")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("eulertourtree-henzinger-section")
	saveShot("after-wave65-networking-eulertourtree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking eulertourtree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("manbermyers-bucket-section")
	saveShot("after-wave65-observability-manbermyers-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability manbermyers")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausshermite-shock-section")
	saveShot("after-wave65-billing-gausshermite-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gausshermite")

	cdp.assertZeroBrowserErrors(t)
}
