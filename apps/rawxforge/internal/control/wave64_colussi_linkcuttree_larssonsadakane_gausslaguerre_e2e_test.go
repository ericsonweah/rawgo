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

func TestWave64ColussiLinkCutTreeLarssonSadakaneAndGaussLaguerre(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave64-admin@firstprinciplelab.test",
		"Colussi, Link-Cut, Larsson-Sadakane & Gauss-Laguerre Architect",
		"FirstPrinciple#2026!",
		"First Principle 479-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "colussi-linkcut-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave64-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave64-cli")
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

	repoDir := filepath.Join(baseDir, "wave64-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave64-colussi-linkcut-api", "fpl/wave64-colussi-linkcut-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 64 Colussi, LinkCutTree, LarssonSadakane & GaussLaguerre", "479 Primitives: Colussi Partitioned, Sleator-Tarjan Link-Cut, Larsson-Sadakane & Gauss-Laguerre")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "colussi-linkcut-edge-service",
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
		Name:             "Colussi LinkCut Prod",
		Kind:             "production",
		Domain:           "wave64.colussilinkcut.local",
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
	// PILLAR 1 (476th): Colussi Partitioned Certifier (/servers + HostAgent)
	// =========================================================================
	coBrkOut := runCLI("colussi-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-col-v68")
	var coBrk domain.ColussiProofRecord
	if err := json.Unmarshal([]byte(coBrkOut), &coBrk); err != nil {
		t.Fatalf("unmarshal colussi-tamper-drill: %v\n%s", err, coBrkOut)
	}
	if coBrk.Verdict != "BREACH_COLUSSI_CRITICAL_TAMPER" || coBrk.GateColussiSafe || !coBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_COLUSSI_CRITICAL_TAMPER on HostAgent, got %+v", coBrk)
	}

	coWrnOut := runCLI("colussi-hole-drill", "--org-id", org.OrgID, "--name", "hole-warn-col-v68")
	var coWrn domain.ColussiProofRecord
	if err := json.Unmarshal([]byte(coWrnOut), &coWrn); err != nil {
		t.Fatalf("unmarshal colussi-hole-drill: %v\n%s", err, coWrnOut)
	}
	if coWrn.Verdict != "WARN_COLUSSI_HOLE_SHIFT_NEAR_CAP" || !coWrn.GateColussiSafe || !coWrn.HostAgentVerified {
		t.Fatalf("expected WARN_COLUSSI_HOLE_SHIFT_NEAR_CAP on HostAgent, got %+v", coWrn)
	}

	coOKOut := runCLI("colussi-certify", "--org-id", org.OrgID, "--name", "prod-colussi-v68")
	var coOK domain.ColussiProofRecord
	if err := json.Unmarshal([]byte(coOKOut), &coOK); err != nil {
		t.Fatalf("unmarshal colussi-certify: %v\n%s", err, coOKOut)
	}
	if coOK.Verdict != "CERTIFIED_COLUSSI_PARTITION_BOUND_CLEAN" || !coOK.GateColussiSafe || !coOK.HostAgentVerified || !coOK.PartitionBijectionOK || !coOK.ThreeHalvesFloorBoundOK || !coOK.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_COLUSSI_PARTITION_BOUND_CLEAN on HostAgent, got %+v", coOK)
	}
	coListOut := runCLI("colussi-list", "--org-id", org.OrgID)
	if !strings.Contains(coListOut, coOK.ProofID) || !strings.Contains(coListOut, coBrk.ProofID) {
		t.Fatalf("expected colussi-list to include proofs:\n%s", coListOut)
	}

	// =========================================================================
	// PILLAR 2 (477th): Sleator-Tarjan Dynamic Link-Cut Forest (/networking + HostAgent)
	// =========================================================================
	lcBrkOut := runCLI("linkcuttree-breach-drill", "--org-id", org.OrgID, "--name", "flip-cap-lct-v68")
	var lcBrk domain.LinkCutProofRecord
	if err := json.Unmarshal([]byte(lcBrkOut), &lcBrk); err != nil {
		t.Fatalf("unmarshal linkcuttree-breach-drill: %v\n%s", err, lcBrkOut)
	}
	if lcBrk.Verdict != "BREACH_LINKCUT_SPLAY_CAP_EXCEEDED" || lcBrk.GateLinkCutSafe || !lcBrk.HostAgentVerified {
		t.Fatalf("expected BREACH_LINKCUT_SPLAY_CAP_EXCEEDED on HostAgent, got %+v", lcBrk)
	}

	lcWrnOut := runCLI("linkcuttree-rotation-drill", "--org-id", org.OrgID, "--name", "reroute-lct-v68")
	var lcWrn domain.LinkCutProofRecord
	if err := json.Unmarshal([]byte(lcWrnOut), &lcWrn); err != nil {
		t.Fatalf("unmarshal linkcuttree-rotation-drill: %v\n%s", err, lcWrnOut)
	}
	if lcWrn.Verdict != "WARN_LINKCUT_ACCESS_ROTATION_NEAR_CAP" || !lcWrn.GateLinkCutSafe || !lcWrn.HostAgentVerified {
		t.Fatalf("expected WARN_LINKCUT_ACCESS_ROTATION_NEAR_CAP on HostAgent, got %+v", lcWrn)
	}

	lcOKOut := runCLI("linkcuttree-certify", "--org-id", org.OrgID, "--name", "prod-backbone-lct-v68")
	var lcOK domain.LinkCutProofRecord
	if err := json.Unmarshal([]byte(lcOKOut), &lcOK); err != nil {
		t.Fatalf("unmarshal linkcuttree-certify: %v\n%s", err, lcOKOut)
	}
	if lcOK.Verdict != "CERTIFIED_LINKCUT_SLEATOR_TARJAN_OPTIMAL" || !lcOK.GateLinkCutSafe || !lcOK.HostAgentVerified || !lcOK.AcyclicForestInvariantOK || !lcOK.SplayPathAggExactOK || !lcOK.ConnectedComponentsSyncOK {
		t.Fatalf("expected CERTIFIED_LINKCUT_SLEATOR_TARJAN_OPTIMAL on HostAgent, got %+v", lcOK)
	}
	lcListOut := runCLI("linkcuttree-list", "--org-id", org.OrgID)
	if !strings.Contains(lcListOut, lcOK.ProofID) || !strings.Contains(lcListOut, lcBrk.ProofID) {
		t.Fatalf("expected linkcuttree-list to include proofs:\n%s", lcListOut)
	}

	// =========================================================================
	// PILLAR 3 (478th): Larsson-Sadakane Suffix-Doubling Scanner (/observability)
	// =========================================================================
	lsBrkOut := runCLI("larssonsadakane-cascade-drill", "--org-id", org.OrgID, "--name", "rank-storm-lss-v68")
	var lsBrk domain.LarssonSadakaneScanRecord
	if err := json.Unmarshal([]byte(lsBrkOut), &lsBrk); err != nil {
		t.Fatalf("unmarshal larssonsadakane-cascade-drill: %v\n%s", err, lsBrkOut)
	}
	if lsBrk.Verdict != "BREACH_LARSSON_SADAKANE_CASCADE_CAP" || lsBrk.GateLarssonSadakaneSafe {
		t.Fatalf("expected BREACH_LARSSON_SADAKANE_CASCADE_CAP, got %+v", lsBrk)
	}

	lsWrnOut := runCLI("larssonsadakane-ties-drill", "--org-id", org.OrgID, "--name", "ties-warn-lss-v68")
	var lsWrn domain.LarssonSadakaneScanRecord
	if err := json.Unmarshal([]byte(lsWrnOut), &lsWrn); err != nil {
		t.Fatalf("unmarshal larssonsadakane-ties-drill: %v\n%s", err, lsWrnOut)
	}
	if lsWrn.Verdict != "WARN_LARSSON_SADAKANE_TIES_NEAR_CAP" || !lsWrn.GateLarssonSadakaneSafe {
		t.Fatalf("expected WARN_LARSSON_SADAKANE_TIES_NEAR_CAP, got %+v", lsWrn)
	}

	lsOKOut := runCLI("larssonsadakane-scan", "--org-id", org.OrgID, "--name", "prod-larsson-v68")
	var lsOK domain.LarssonSadakaneScanRecord
	if err := json.Unmarshal([]byte(lsOKOut), &lsOK); err != nil {
		t.Fatalf("unmarshal larssonsadakane-scan: %v\n%s", err, lsOKOut)
	}
	if lsOK.Verdict != "CERTIFIED_LARSSON_SADAKANE_DOUBLING_CLEAN" || !lsOK.GateLarssonSadakaneSafe || !lsOK.SingletonRunSkipValidOK || !lsOK.InverseRankBijectionOK || !lsOK.DirectSortOracleExactOK {
		t.Fatalf("expected CERTIFIED_LARSSON_SADAKANE_DOUBLING_CLEAN, got %+v", lsOK)
	}
	lsListOut := runCLI("larssonsadakane-list", "--org-id", org.OrgID)
	if !strings.Contains(lsListOut, lsOK.ScanID) || !strings.Contains(lsListOut, lsBrk.ScanID) {
		t.Fatalf("expected larssonsadakane-list to include scans:\n%s", lsListOut)
	}

	// =========================================================================
	// PILLAR 4 (479th): Golub-Welsch Gauss-Laguerre Tail Quadrature (/billing)
	// =========================================================================
	glBrkOut := runCLI("gausslaguerre-breach-drill", "--org-id", org.OrgID, "--name", "overcap-glg-479")
	var glBrk domain.GaussLaguerrePlanRecord
	if err := json.Unmarshal([]byte(glBrkOut), &glBrk); err != nil {
		t.Fatalf("unmarshal gausslaguerre-breach-drill: %v\n%s", err, glBrkOut)
	}
	if glBrk.Verdict != "BREACH_GAUSS_LAGUERRE_BUDGET_EXCEEDED" || glBrk.GateGaussLaguerreSafe {
		t.Fatalf("expected BREACH_GAUSS_LAGUERRE_BUDGET_EXCEEDED, got %+v", glBrk)
	}

	glWrnOut := runCLI("gausslaguerre-tail-drill", "--org-id", org.OrgID, "--name", "drain-warn-glg-479")
	var glWrn domain.GaussLaguerrePlanRecord
	if err := json.Unmarshal([]byte(glWrnOut), &glWrn); err != nil {
		t.Fatalf("unmarshal gausslaguerre-tail-drill: %v\n%s", err, glWrnOut)
	}
	if glWrn.Verdict != "WARN_GAUSS_LAGUERRE_SPEND_NEAR_CAP" || !glWrn.GateGaussLaguerreSafe {
		t.Fatalf("expected WARN_GAUSS_LAGUERRE_SPEND_NEAR_CAP, got %+v", glWrn)
	}

	glOKOut := runCLI("gausslaguerre-solve", "--org-id", org.OrgID, "--name", "prod-479th-laguerre-v68")
	var glOK domain.GaussLaguerrePlanRecord
	if err := json.Unmarshal([]byte(glOKOut), &glOK); err != nil {
		t.Fatalf("unmarshal gausslaguerre-solve: %v\n%s", err, glOKOut)
	}
	if glOK.Verdict != "CERTIFIED_GAUSS_LAGUERRE_TAIL_OPTIMAL" || !glOK.GateGaussLaguerreSafe || !glOK.MomentExact2NMinus1OK || !glOK.PositiveNodesWeightsSumOK || !glOK.BeatsTruncatedTrapezoidOK {
		t.Fatalf("expected CERTIFIED_GAUSS_LAGUERRE_TAIL_OPTIMAL, got %+v", glOK)
	}
	glListOut := runCLI("gausslaguerre-list", "--org-id", org.OrgID)
	if !strings.Contains(glListOut, glOK.PlanID) || !strings.Contains(glListOut, glBrk.PlanID) {
		t.Fatalf("expected gausslaguerre-list to include plans:\n%s", glListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V68 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave64#ColussiLinkCutLarssonLaguerre479!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave64-dr-restored"), snapBytes, "Wave64#ColussiLinkCutLarssonLaguerre479!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableColussiProofs,
		domain.TableLinkCutProofs,
		domain.TableLarssonSadakaneScans,
		domain.TableGaussLaguerrePlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 64 Migration v68 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave64-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Colussi + modern-web-guidance `scrollability-affordance-hints` & `motion`
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussi-partition-section")

	coUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('colussi-partition-section');
		const frame = sec?.querySelector('.rf-w64-fade-frame');
		const strip = frame?.querySelector('.rf-w64-fade-strip');
		const stripCS = strip ? getComputedStyle(strip) : null;
		let registeredFadeProperty = false;
		for (const sheet of document.styleSheets) {
			try {
				for (const r of sheet.cssRules || []) {
					if (r.cssText && r.cssText.includes('--rf-w64-fade-start')) {
						registeredFadeProperty = true;
					}
				}
			} catch {}
		}
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_COLUSSI_PARTITION_BOUND_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_COLUSSI_HOLE_SHIFT_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_COLUSSI_CRITICAL_TAMPER'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			fadeAffordanceOK: Boolean(
				frame &&
				strip &&
				registeredFadeProperty &&
				strip.getAttribute('role') === 'region' &&
				strip.getAttribute('tabindex') === '0' &&
				stripCS && parseFloat(stripCS.scrollPaddingInlineStart) >= 20
			),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"fadeAffordanceOK":true`,
	} {
		if !strings.Contains(coUI, want) {
			t.Fatalf("missing %s in Colussi UI check on /servers: %s", want, coUI)
		}
	}
	saveShot("after-wave64-servers-colussi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers colussi")

	// 2. /networking: Sleator-Tarjan Dynamic Link-Cut Forest + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("linkcuttree-sleator-section")
	lcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('linkcuttree-sleator-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LINKCUT_SLEATOR_TARJAN_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_LINKCUT_ACCESS_ROTATION_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_LINKCUT_SPLAY_CAP_EXCEEDED'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
	} {
		if !strings.Contains(lcUI, want) {
			t.Fatalf("missing %s in LinkCutTree UI check on /networking: %s", want, lcUI)
		}
	}
	saveShot("after-wave64-networking-linkcuttree-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking linkcuttree")

	// 3. /observability: Larsson-Sadakane Suffix-Doubling Scanner
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("larssonsadakane-doubling-section")
	lsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('larssonsadakane-doubling-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LARSSON_SADAKANE_DOUBLING_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_LARSSON_SADAKANE_TIES_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_LARSSON_SADAKANE_CASCADE_CAP'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
	} {
		if !strings.Contains(lsUI, want) {
			t.Fatalf("missing %s in LarssonSadakane UI check on /observability: %s", want, lsUI)
		}
	}
	saveShot("after-wave64-observability-larssonsadakane-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability larssonsadakane")

	// 4. /billing: 479th RawGo Primitive — Golub-Welsch Gauss-Laguerre Exponential-Tail Quadrature
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausslaguerre-tail-section")
	glUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('gausslaguerre-tail-section');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GAUSS_LAGUERRE_TAIL_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_GAUSS_LAGUERRE_SPEND_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('BREACH_GAUSS_LAGUERRE_BUDGET_EXCEEDED'),
			has479Badge: sec?.innerText.includes('479th'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"has479Badge":true`,
	} {
		if !strings.Contains(glUI, want) {
			t.Fatalf("missing %s in GaussLaguerre UI check on /billing: %s", want, glUI)
		}
	}
	saveShot("after-wave64-billing-gausslaguerre-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing gausslaguerre")

	// Mobile 390x844 captures + touch target & unclipped focus frame verification
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("colussi-partition-section")
	mobileServersOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('col-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if mobileServersOK != "true" {
		t.Fatalf("expected >=44px touch target on 390x844 /servers colussi")
	}
	saveShot("after-wave64-servers-colussi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers colussi")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("linkcuttree-sleator-section")
	saveShot("after-wave64-networking-linkcuttree-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking linkcuttree")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("larssonsadakane-doubling-section")
	saveShot("after-wave64-observability-larssonsadakane-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability larssonsadakane")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("gausslaguerre-tail-section")
	saveShot("after-wave64-billing-gausslaguerre-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing gausslaguerre")

	cdp.assertZeroBrowserErrors(t)
}
