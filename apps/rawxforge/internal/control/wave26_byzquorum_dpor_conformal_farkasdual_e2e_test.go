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

func TestWave26ByzQuorumDPORConformalAndFarkasDual(t *testing.T) {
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
		"wave26-admin@firstprinciplelab.test",
		"ByzQuorum, DPOR, Conformal & Farkas Architect",
		"FirstPrinciple#2026!",
		"First Principle Asymmetric Quorum & Conformal Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "byzquorum-b3-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave26-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave26-cli")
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
	repoDir := filepath.Join(baseDir, "wave26-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave26-b3quorum-api", "fpl/wave26-b3quorum-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 26 ByzQuorum, DPOR, Conformal & Farkas", "Asymmetric B3 Quorums, Mazurkiewicz DPOR, ACI Conformal & Farkas LP-Duality")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "b3quorum-edge-service",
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
		Name:             "ByzQuorum Production",
		Kind:             "production",
		Domain:           "wave26.byzquorum.local",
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
	// PILLAR 1: Asymmetric Byzantine Quorum B^3 Verifier (/servers + HostAgent)
	// =========================================================================
	bqSplitOut := runCLI("byzquorum-split-drill", "--org-id", org.OrgID, "--name", "insular-east-eu-split-v30")
	var bqSplit domain.ByzQuorumProofRecord
	if err := json.Unmarshal([]byte(bqSplitOut), &bqSplit); err != nil {
		t.Fatalf("unmarshal byzquorum-split-drill: %v\n%s", err, bqSplitOut)
	}
	if bqSplit.Verdict != "BLOCKED_SPLIT_BRAIN_DISJOINT_QUORUMS" || bqSplit.GateAllowed || !bqSplit.HostAgentVerified {
		t.Fatalf("expected BLOCKED_SPLIT_BRAIN_DISJOINT_QUORUMS verified on HostAgent, got %+v", bqSplit)
	}

	bqFragOut := runCLI("byzquorum-fragile-drill", "--org-id", org.OrgID, "--name", "single-bridge-fragile-v30")
	var bqFrag domain.ByzQuorumProofRecord
	if err := json.Unmarshal([]byte(bqFragOut), &bqFrag); err != nil {
		t.Fatalf("unmarshal byzquorum-fragile-drill: %v\n%s", err, bqFragOut)
	}
	if bqFrag.Verdict != "WARN_FRAGILE_SINGLE_HONEST_OVERLAP" || !bqFrag.GateAllowed || !bqFrag.HostAgentVerified {
		t.Fatalf("expected WARN_FRAGILE_SINGLE_HONEST_OVERLAP verified on HostAgent, got %+v", bqFrag)
	}

	bqOKOut := runCLI("byzquorum-verify", "--org-id", org.OrgID, "--name", "prod-global-b3-quorum-v30")
	var bqOK domain.ByzQuorumProofRecord
	if err := json.Unmarshal([]byte(bqOKOut), &bqOK); err != nil {
		t.Fatalf("unmarshal byzquorum-verify: %v\n%s", err, bqOKOut)
	}
	if bqOK.Verdict != "CERTIFIED_ASYMMETRIC_QUORUM_INTERSECTION" || !bqOK.GateAllowed || !bqOK.HostAgentVerified || bqOK.MinHonestOverlap < 2 {
		t.Fatalf("expected CERTIFIED_ASYMMETRIC_QUORUM_INTERSECTION on HostAgent, got %+v", bqOK)
	}
	bqListOut := runCLI("byzquorum-list", "--org-id", org.OrgID)
	if !strings.Contains(bqListOut, bqOK.ProofID) || !strings.Contains(bqListOut, bqSplit.ProofID) {
		t.Fatalf("expected byzquorum-list to include proofs:\n%s", bqListOut)
	}

	// =========================================================================
	// PILLAR 2: DPOR & Mazurkiewicz Trace Concurrency Verifier (/networking)
	// =========================================================================
	dpStaleOut := runCLI("dpor-stale-drill", "--org-id", org.OrgID, "--name", "cache-aside-stale-fill-v30")
	var dpStale domain.DPORConcurrencyProofRecord
	if err := json.Unmarshal([]byte(dpStaleOut), &dpStale); err != nil {
		t.Fatalf("unmarshal dpor-stale-drill: %v\n%s", err, dpStaleOut)
	}
	if dpStale.Verdict != "VIOLATED_STALE_CACHE_LINEARIZABILITY" || dpStale.GatePassed {
		t.Fatalf("expected VIOLATED_STALE_CACHE_LINEARIZABILITY, got %+v", dpStale)
	}

	dpRaceOut := runCLI("dpor-race-drill", "--org-id", org.OrgID, "--name", "unfenced-webhook-race-v30")
	var dpRace domain.DPORConcurrencyProofRecord
	if err := json.Unmarshal([]byte(dpRaceOut), &dpRace); err != nil {
		t.Fatalf("unmarshal dpor-race-drill: %v\n%s", err, dpRaceOut)
	}
	if dpRace.Verdict != "VIOLATED_CONCURRENT_ORDER_RACE" || dpRace.GatePassed {
		t.Fatalf("expected VIOLATED_CONCURRENT_ORDER_RACE, got %+v", dpRace)
	}

	dpOKOut := runCLI("dpor-verify", "--org-id", org.OrgID, "--name", "prod-fenced-linearizable-cache-v30")
	var dpOK domain.DPORConcurrencyProofRecord
	if err := json.Unmarshal([]byte(dpOKOut), &dpOK); err != nil {
		t.Fatalf("unmarshal dpor-verify: %v\n%s", err, dpOKOut)
	}
	if dpOK.Verdict != "CERTIFIED_DPOR_RACE_FREE_TRACES" || !dpOK.GatePassed || dpOK.PruningReductionPct < 50 {
		t.Fatalf("expected CERTIFIED_DPOR_RACE_FREE_TRACES with >=50%% sleep pruning, got %+v", dpOK)
	}
	dpListOut := runCLI("dpor-list", "--org-id", org.OrgID)
	if !strings.Contains(dpListOut, dpOK.ProofID) || !strings.Contains(dpListOut, dpRace.ProofID) {
		t.Fatalf("expected dpor-list to include proofs:\n%s", dpListOut)
	}

	// =========================================================================
	// PILLAR 3: Adaptive Online Conformal Prediction SLA Verifier (/observability)
	// =========================================================================
	cfColOut := runCLI("conformal-collapse-drill", "--org-id", org.OrgID, "--label", "outage-coverage-collapse-v30")
	var cfCol domain.ConformalSLAScanRecord
	if err := json.Unmarshal([]byte(cfColOut), &cfCol); err != nil {
		t.Fatalf("unmarshal conformal-collapse-drill: %v\n%s", err, cfColOut)
	}
	if cfCol.Verdict != "ALERT_EXCHANGEABILITY_COVERAGE_COLLAPSE" || cfCol.GateHealthy {
		t.Fatalf("expected ALERT_EXCHANGEABILITY_COVERAGE_COLLAPSE, got %+v", cfCol)
	}

	cfDriftOut := runCLI("conformal-drift-drill", "--org-id", org.OrgID, "--label", "diurnal-aci-drift-v30")
	var cfDrift domain.ConformalSLAScanRecord
	if err := json.Unmarshal([]byte(cfDriftOut), &cfDrift); err != nil {
		t.Fatalf("unmarshal conformal-drift-drill: %v\n%s", err, cfDriftOut)
	}
	if cfDrift.Verdict != "WARN_ACI_ALPHA_DRIFT_ADAPTING" || cfDrift.GateHealthy {
		t.Fatalf("expected WARN_ACI_ALPHA_DRIFT_ADAPTING, got %+v", cfDrift)
	}

	cfOKOut := runCLI("conformal-scan", "--org-id", org.OrgID, "--label", "prod-exchangeable-p99-sla-v30")
	var cfOK domain.ConformalSLAScanRecord
	if err := json.Unmarshal([]byte(cfOKOut), &cfOK); err != nil {
		t.Fatalf("unmarshal conformal-scan: %v\n%s", err, cfOKOut)
	}
	if cfOK.Verdict != "CERTIFIED_CONFORMAL_COVERAGE_CALIBRATED" || !cfOK.GateHealthy {
		t.Fatalf("expected CERTIFIED_CONFORMAL_COVERAGE_CALIBRATED, got %+v", cfOK)
	}
	cfListOut := runCLI("conformal-list", "--org-id", org.OrgID)
	if !strings.Contains(cfListOut, cfOK.ScanID) || !strings.Contains(cfListOut, cfCol.ScanID) {
		t.Fatalf("expected conformal-list to include scans:\n%s", cfListOut)
	}

	// =========================================================================
	// PILLAR 4: Farkas Lemma / LP-Duality Quota Certifier (/organizations)
	// =========================================================================
	fkUnbOut := runCLI("farkas-unbounded-drill", "--org-id", org.OrgID, "--name", "uncapped-gamma-quota-v30")
	var fkUnb domain.FarkasDualProofRecord
	if err := json.Unmarshal([]byte(fkUnbOut), &fkUnb); err != nil {
		t.Fatalf("unmarshal farkas-unbounded-drill: %v\n%s", err, fkUnbOut)
	}
	if fkUnb.Verdict != "BLOCKED_UNBOUNDED_ALLOCATION_DRIFT" || fkUnb.GatePassed {
		t.Fatalf("expected BLOCKED_UNBOUNDED_ALLOCATION_DRIFT, got %+v", fkUnb)
	}

	fkInfOut := runCLI("farkas-infeasible-drill", "--org-id", org.OrgID, "--name", "contradictory-sla-floors-v30")
	var fkInf domain.FarkasDualProofRecord
	if err := json.Unmarshal([]byte(fkInfOut), &fkInf); err != nil {
		t.Fatalf("unmarshal farkas-infeasible-drill: %v\n%s", err, fkInfOut)
	}
	if fkInf.Verdict != "BLOCKED_FARKAS_INFEASIBILITY_WITNESS" || fkInf.GatePassed || !fkInf.FarkasWitnessVerified || fkInf.FarkasDotB >= 0 {
		t.Fatalf("expected BLOCKED_FARKAS_INFEASIBILITY_WITNESS with negative b^T y, got %+v", fkInf)
	}

	fkOKOut := runCLI("farkas-certify", "--org-id", org.OrgID, "--name", "prod-balanced-quota-envelope-v30")
	var fkOK domain.FarkasDualProofRecord
	if err := json.Unmarshal([]byte(fkOKOut), &fkOK); err != nil {
		t.Fatalf("unmarshal farkas-certify: %v\n%s", err, fkOKOut)
	}
	if fkOK.Verdict != "CERTIFIED_PRIMAL_DUAL_FEASIBLE_QUOTA" || !fkOK.GatePassed || !fkOK.StrongDualityVerified {
		t.Fatalf("expected CERTIFIED_PRIMAL_DUAL_FEASIBLE_QUOTA, got %+v", fkOK)
	}
	fkListOut := runCLI("farkas-list", "--org-id", org.OrgID)
	if !strings.Contains(fkListOut, fkOK.ProofID) || !strings.Contains(fkListOut, fkInf.ProofID) {
		t.Fatalf("expected farkas-list to include proofs:\n%s", fkListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V30 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave26#ByzDPORConfFarkas!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave26-dr-restored"), snapBytes, "Wave26#ByzDPORConfFarkas!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableByzQuorumProofs,
		domain.TableDPORConcurrencyProofs,
		domain.TableConformalSLAScans,
		domain.TableFarkasDualProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 26 Migration v30 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave26-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: ByzQuorum B^3 + light-dismiss dialog + single-line overflow + deferred section keyboard focus
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("byzquorum-b3-section")
	bqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('byzquorum-b3-section');
		const cs = sec ? getComputedStyle(sec) : null;
		const deferredOK = cs ? cs.contentVisibility === 'auto' : false;
		const sl = sec?.querySelector('.rf-w26-single-line');
		const slOverflowHidden = sl ? getComputedStyle(sl).overflowX === 'hidden' && sl.textContent.includes('honest') : false;
		// Verify keyboard focusability inside content-visibility: auto section
		const inp = document.getElementById('bq-name');
		inp?.focus();
		const focusReached = document.activeElement === inp;
		// Open and close light-dismiss modal dialog
		const openBtn = sec?.querySelector('button[command="show-modal"][commandfor^="bq-dlg-"]');
		const dlg = openBtn ? document.getElementById(openBtn.getAttribute('commandfor')) : null;
		openBtn?.click();
		const modalOpened = Boolean(dlg?.open && dlg.getAttribute('closedby') === 'any');
		dlg?.close();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ASYMMETRIC_QUORUM_INTERSECTION'),
			hasSplitBrain: sec?.innerText.includes('BLOCKED_SPLIT_BRAIN_DISJOINT_QUORUMS'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			deferredOK,
			slOverflowHidden,
			focusReached,
			modalOpened,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasSplitBrain":true`,
		`"hasHostRPC":true`,
		`"deferredOK":true`,
		`"slOverflowHidden":true`,
		`"focusReached":true`,
		`"modalOpened":true`,
	} {
		if !strings.Contains(bqUI, want) {
			t.Fatalf("missing %s in ByzQuorum UI check on /servers: %s", want, bqUI)
		}
	}
	saveShot("after-wave26-servers-byzquorum-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers byzquorum")

	// 2. /networking: DPOR Mazurkiewicz Concurrency + light-dismiss dialog + single-line witness
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dpor-concurrency-section")
	dpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dpor-concurrency-section');
		const openBtn = sec?.querySelector('button[command="show-modal"][commandfor^="dp-dlg-"]');
		const dlg = openBtn ? document.getElementById(openBtn.getAttribute('commandfor')) : null;
		openBtn?.click();
		const modalOpened = Boolean(dlg?.open && dlg.getAttribute('closedby') === 'any');
		dlg?.close();
		return JSON.stringify({
			hasRaceFree: sec?.innerText.includes('CERTIFIED_DPOR_RACE_FREE_TRACES'),
			hasOrderRace: sec?.innerText.includes('VIOLATED_CONCURRENT_ORDER_RACE'),
			hasStaleCache: sec?.innerText.includes('VIOLATED_STALE_CACHE_LINEARIZABILITY'),
			modalOpened,
		});
	})()`)
	for _, want := range []string{
		`"hasRaceFree":true`,
		`"hasOrderRace":true`,
		`"hasStaleCache":true`,
		`"modalOpened":true`,
	} {
		if !strings.Contains(dpUI, want) {
			t.Fatalf("missing %s in DPOR UI check on /networking: %s", want, dpUI)
		}
	}
	saveShot("after-wave26-networking-dpor-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking dpor")

	// 3. /observability: Conformal Prediction + sortable-table (--sort, aria-sort, role="status")
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conformal-sla-section")
	cfUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('conformal-sla-section');
		const tbl = sec?.querySelector('table.rf-w26-sortable-table');
		const sortBtn = tbl?.querySelector('th[data-type="number"] > button[command="--sort"]');
		sortBtn?.click();
		const sortedHeaders = tbl?.querySelectorAll('th[aria-sort]') || [];
		const singleAriaSort = sortedHeaders.length === 1 && sortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const statusId = tbl?.dataset.sortStatus || '';
		const statusTxt = statusId ? (document.getElementById(statusId)?.textContent || '') : '';
		const noAriaLiveOnTable = !tbl?.hasAttribute('aria-live');
		return JSON.stringify({
			hasCalibrated: sec?.innerText.includes('CERTIFIED_CONFORMAL_COVERAGE_CALIBRATED'),
			hasACIDrift: sec?.innerText.includes('WARN_ACI_ALPHA_DRIFT_ADAPTING'),
			hasCollapse: sec?.innerText.includes('ALERT_EXCHANGEABILITY_COVERAGE_COLLAPSE'),
			singleAriaSort,
			announcedSort: statusTxt.includes('Sorted by') && statusTxt.includes('ascending'),
			noAriaLiveOnTable,
		});
	})()`)
	for _, want := range []string{
		`"hasCalibrated":true`,
		`"hasACIDrift":true`,
		`"hasCollapse":true`,
		`"singleAriaSort":true`,
		`"announcedSort":true`,
		`"noAriaLiveOnTable":true`,
	} {
		if !strings.Contains(cfUI, want) {
			t.Fatalf("missing %s in Conformal UI check on /observability: %s", want, cfUI)
		}
	}
	time.Sleep(350 * time.Millisecond)
	saveShot("after-wave26-observability-conformal-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability conformal")

	// 4. /organizations: Farkas LP-Duality + sortable-table + single-line witness equation
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("farkasdual-quota-section")
	fkUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('farkasdual-quota-section');
		const tbl = sec?.querySelector('table.rf-w26-sortable-table');
		const sortBtn = tbl?.querySelector('th[data-sort-label="Dual Multiplier"] > button[command="--sort"]');
		sortBtn?.click();
		sortBtn?.click(); // second click -> descending!
		const th = sortBtn?.closest('th');
		const descOK = th?.getAttribute('aria-sort') === 'descending';
		return JSON.stringify({
			hasPrimalDual: sec?.innerText.includes('CERTIFIED_PRIMAL_DUAL_FEASIBLE_QUOTA'),
			hasFarkasInfeas: sec?.innerText.includes('BLOCKED_FARKAS_INFEASIBILITY_WITNESS'),
			descOK,
		});
	})()`)
	for _, want := range []string{
		`"hasPrimalDual":true`,
		`"hasFarkasInfeas":true`,
		`"descOK":true`,
	} {
		if !strings.Contains(fkUI, want) {
			t.Fatalf("missing %s in Farkas UI check on /organizations: %s", want, fkUI)
		}
	}
	time.Sleep(350 * time.Millisecond)
	saveShot("after-wave26-organizations-farkasdual-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations farkasdual")

	// Mobile 390x844 captures + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("byzquorum-b3-section")
	saveShot("after-wave26-servers-byzquorum-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers byzquorum")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("dpor-concurrency-section")
	saveShot("after-wave26-networking-dpor-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking dpor")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("conformal-sla-section")
	saveShot("after-wave26-observability-conformal-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability conformal")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("farkasdual-quota-section")
	saveShot("after-wave26-organizations-farkasdual-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations farkasdual")

	cdp.assertZeroBrowserErrors(t)
}
