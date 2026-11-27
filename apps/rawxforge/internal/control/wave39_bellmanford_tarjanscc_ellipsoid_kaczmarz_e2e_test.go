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

func TestWave39BellmanFordTarjanSCCEllipsoidAndKaczmarz(t *testing.T) {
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
		"wave39-admin@firstprinciplelab.test",
		"Bellman-Ford, Tarjan SCC, Ellipsoid & Kaczmarz Architect",
		"FirstPrinciple#2026!",
		"First Principle Potentials & Tomography Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "bellmanford-tarjan-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave39-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave39-cli")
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
	repoDir := filepath.Join(baseDir, "wave39-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave39-potentials-tomography-api", "fpl/wave39-potentials-tomography-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 39 Bellman-Ford, Tarjan SCC, Ellipsoid & Kaczmarz", "Gallai Potentials, Quotient DAG 2-SAT, Deep-Cut Ellipsoids & Row Tomography")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "potentials-tomography-edge-service",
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
		Name:             "Potentials Tomography Production",
		Kind:             "production",
		Domain:           "wave39.potentials.local",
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
	// PILLAR 1: Bellman-Ford Negative-Cycle Detector (/networking + HostAgent)
	// =========================================================================
	bfBrkOut := runCLI("bellmanford-cycle-drill", "--org-id", org.OrgID, "--name", "neg-bgp-loop-bmf-v43")
	var bfBrk domain.BellmanFordProofRecord
	if err := json.Unmarshal([]byte(bfBrkOut), &bfBrk); err != nil {
		t.Fatalf("unmarshal bellmanford-cycle-drill: %v\n%s", err, bfBrkOut)
	}
	if bfBrk.Verdict != "VIOLATED_NEGATIVE_CYCLE_WITNESS_FOUND" || bfBrk.GateConsistent || !bfBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_NEGATIVE_CYCLE_WITNESS_FOUND on HostAgent, got %+v", bfBrk)
	}

	bfWrnOut := runCLI("bellmanford-slack-drill", "--org-id", org.OrgID, "--name", "ntp-graze-045ms-bmf-v43")
	var bfWrn domain.BellmanFordProofRecord
	if err := json.Unmarshal([]byte(bfWrnOut), &bfWrn); err != nil {
		t.Fatalf("unmarshal bellmanford-slack-drill: %v\n%s", err, bfWrnOut)
	}
	if bfWrn.Verdict != "WARN_CYCLE_SLACK_NEAR_ARBITRAGE" || !bfWrn.GateConsistent || !bfWrn.HostAgentVerified {
		t.Fatalf("expected WARN_CYCLE_SLACK_NEAR_ARBITRAGE on HostAgent, got %+v", bfWrn)
	}

	bfOKOut := runCLI("bellmanford-detect", "--org-id", org.OrgID, "--name", "prod-6node-potentials-bmf-v43")
	var bfOK domain.BellmanFordProofRecord
	if err := json.Unmarshal([]byte(bfOKOut), &bfOK); err != nil {
		t.Fatalf("unmarshal bellmanford-detect: %v\n%s", err, bfOKOut)
	}
	if bfOK.Verdict != "CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT" || !bfOK.GateConsistent || !bfOK.HostAgentVerified || !bfOK.DualPotentialFeasibleVerified {
		t.Fatalf("expected CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT on HostAgent, got %+v", bfOK)
	}
	bfListOut := runCLI("bellmanford-list", "--org-id", org.OrgID)
	if !strings.Contains(bfListOut, bfOK.ProofID) || !strings.Contains(bfListOut, bfBrk.ProofID) {
		t.Fatalf("expected bellmanford-list to include proofs:\n%s", bfListOut)
	}

	// =========================================================================
	// PILLAR 2: Tarjan O(V+E) SCC & 2-SAT Condenser (/deployments + HostAgent)
	// =========================================================================
	tsBrkOut := runCLI("tarjanscc-unsat-drill", "--org-id", org.OrgID, "--name", "deadlock-2sat-unsat-tsc-v43")
	var tsBrk domain.TarjanSCCProofRecord
	if err := json.Unmarshal([]byte(tsBrkOut), &tsBrk); err != nil {
		t.Fatalf("unmarshal tarjanscc-unsat-drill: %v\n%s", err, tsBrkOut)
	}
	if tsBrk.Verdict != "VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT" || tsBrk.GateRealizable || !tsBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT on HostAgent, got %+v", tsBrk)
	}

	tsWrnOut := runCLI("tarjanscc-lockstep-drill", "--org-id", org.OrgID, "--name", "lockstep-pair-tsc-v43")
	var tsWrn domain.TarjanSCCProofRecord
	if err := json.Unmarshal([]byte(tsWrnOut), &tsWrn); err != nil {
		t.Fatalf("unmarshal tarjanscc-lockstep-drill: %v\n%s", err, tsWrnOut)
	}
	if tsWrn.Verdict != "WARN_TARJAN_COUPLED_SCC_LOCKSTEP" || !tsWrn.GateRealizable || !tsWrn.HostAgentVerified {
		t.Fatalf("expected WARN_TARJAN_COUPLED_SCC_LOCKSTEP on HostAgent, got %+v", tsWrn)
	}

	tsOKOut := runCLI("tarjanscc-condense", "--org-id", org.OrgID, "--name", "prod-6svc-dag-2sat-tsc-v43")
	var tsOK domain.TarjanSCCProofRecord
	if err := json.Unmarshal([]byte(tsOKOut), &tsOK); err != nil {
		t.Fatalf("unmarshal tarjanscc-condense: %v\n%s", err, tsOKOut)
	}
	if tsOK.Verdict != "CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE" || !tsOK.GateRealizable || !tsOK.HostAgentVerified || !tsOK.TwoSATSatisfiable {
		t.Fatalf("expected CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE on HostAgent, got %+v", tsOK)
	}
	tsListOut := runCLI("tarjanscc-list", "--org-id", org.OrgID)
	if !strings.Contains(tsListOut, tsOK.ProofID) || !strings.Contains(tsListOut, tsBrk.ProofID) {
		t.Fatalf("expected tarjanscc-list to include proofs:\n%s", tsListOut)
	}

	// =========================================================================
	// PILLAR 3: Khachiyan-Shor Ellipsoid Certifier (/servers)
	// =========================================================================
	elBrkOut := runCLI("ellipsoid-empty-drill", "--org-id", org.OrgID, "--name", "empty-polytope-elp-v43")
	var elBrk domain.EllipsoidProofRecord
	if err := json.Unmarshal([]byte(elBrkOut), &elBrk); err != nil {
		t.Fatalf("unmarshal ellipsoid-empty-drill: %v\n%s", err, elBrkOut)
	}
	if elBrk.Verdict != "VIOLATED_ELLIPSOID_EMPTY_POLYTOPE" || elBrk.GateSafe {
		t.Fatalf("expected VIOLATED_ELLIPSOID_EMPTY_POLYTOPE, got %+v", elBrk)
	}

	elWrnOut := runCLI("ellipsoid-thin-drill", "--org-id", org.OrgID, "--name", "thin-slab-pinch-elp-v43")
	var elWrn domain.EllipsoidProofRecord
	if err := json.Unmarshal([]byte(elWrnOut), &elWrn); err != nil {
		t.Fatalf("unmarshal ellipsoid-thin-drill: %v\n%s", err, elWrnOut)
	}
	if elWrn.Verdict != "WARN_ELLIPSOID_THIN_SLAB_MARGIN" || !elWrn.GateSafe {
		t.Fatalf("expected WARN_ELLIPSOID_THIN_SLAB_MARGIN, got %+v", elWrn)
	}

	elOKOut := runCLI("ellipsoid-certify", "--org-id", org.OrgID, "--name", "prod-4d-chebyshev-elp-v43")
	var elOK domain.EllipsoidProofRecord
	if err := json.Unmarshal([]byte(elOKOut), &elOK); err != nil {
		t.Fatalf("unmarshal ellipsoid-certify: %v\n%s", err, elOKOut)
	}
	if elOK.Verdict != "CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR" || !elOK.GateSafe || !elOK.KhachiyanVolumeDecayVerified {
		t.Fatalf("expected CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR, got %+v", elOK)
	}
	elListOut := runCLI("ellipsoid-list", "--org-id", org.OrgID)
	if !strings.Contains(elListOut, elOK.ProofID) || !strings.Contains(elListOut, elBrk.ProofID) {
		t.Fatalf("expected ellipsoid-list to include proofs:\n%s", elListOut)
	}

	// =========================================================================
	// PILLAR 4: Extended Motzkin-Kaczmarz Telemetry Tomographer (/observability)
	// =========================================================================
	kzBrkOut := runCLI("kaczmarz-gray-drill", "--org-id", org.OrgID, "--name", "gray-68ms-vector-kcz-v43")
	var kzBrk domain.KaczmarzScanRecord
	if err := json.Unmarshal([]byte(kzBrkOut), &kzBrk); err != nil {
		t.Fatalf("unmarshal kaczmarz-gray-drill: %v\n%s", err, kzBrkOut)
	}
	if kzBrk.Verdict != "VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH" || kzBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH, got %+v", kzBrk)
	}

	kzWrnOut := runCLI("kaczmarz-bottleneck-drill", "--org-id", org.OrgID, "--name", "pg-40ms-hidden-kcz-v43")
	var kzWrn domain.KaczmarzScanRecord
	if err := json.Unmarshal([]byte(kzWrnOut), &kzWrn); err != nil {
		t.Fatalf("unmarshal kaczmarz-bottleneck-drill: %v\n%s", err, kzWrnOut)
	}
	if kzWrn.Verdict != "WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP" || !kzWrn.GateHealthy {
		t.Fatalf("expected WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP, got %+v", kzWrn)
	}

	kzOKOut := runCLI("kaczmarz-reconstruct", "--org-id", org.OrgID, "--name", "prod-6hop-tomography-kcz-v43")
	var kzOK domain.KaczmarzScanRecord
	if err := json.Unmarshal([]byte(kzOKOut), &kzOK); err != nil {
		t.Fatalf("unmarshal kaczmarz-reconstruct: %v\n%s", err, kzOKOut)
	}
	if kzOK.Verdict != "CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED" || !kzOK.GateHealthy || !kzOK.LeastSquaresConvergedOK {
		t.Fatalf("expected CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED, got %+v", kzOK)
	}
	kzListOut := runCLI("kaczmarz-list", "--org-id", org.OrgID)
	if !strings.Contains(kzListOut, kzOK.ScanID) || !strings.Contains(kzListOut, kzBrk.ScanID) {
		t.Fatalf("expected kaczmarz-list to include scans:\n%s", kzListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V43 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave39#BellmanTarjanEllipsoid!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave39-dr-restored"), snapBytes, "Wave39#BellmanTarjanEllipsoid!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableBellmanFordProofs,
		domain.TableTarjanSCCProofs,
		domain.TableEllipsoidProofs,
		domain.TableKaczmarzScans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 39 Migration v43 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave39-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Ellipsoid + progress-ring + progress bars + closed details + text-wrap + copy-button
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ellipsoid-polytope-section")
	elUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('ellipsoid-polytope-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const closedByDefault = det ? !det.open : false;
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		const h2 = sec?.querySelector('.card-header h2');
		const p = sec?.querySelector('.card-body > p');
		const textWrapOK = Boolean(h2 && p && getComputedStyle(h2).textWrap === 'balance' && getComputedStyle(p).textWrap === 'pretty');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR'),
			hasWarn: sec?.innerText.includes('WARN_ELLIPSOID_THIN_SLAB_MARGIN'),
			hasBreach: sec?.innerText.includes('VIOLATED_ELLIPSOID_EMPTY_POLYTOPE'),
			ringsOK,
			barsOK,
			closedByDefault,
			noHeadingInSummary,
			textWrapOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
		`"noHeadingInSummary":true`,
		`"textWrapOK":true`,
	} {
		if !strings.Contains(elUI, want) {
			t.Fatalf("missing %s in Ellipsoid UI check on /servers: %s", want, elUI)
		}
	}
	saveShot("after-wave39-servers-ellipsoid-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers ellipsoid")

	// 2. /networking: BellmanFord + progress-ring + progress bars + closed details + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("bellmanford-arbitrage-section")
	bfUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bellmanford-arbitrage-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 18 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const det = sec?.querySelector('details.rf-w32-details');
		const closedByDefault = det ? !det.open : false;
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT'),
			hasWarn: sec?.innerText.includes('WARN_CYCLE_SLACK_NEAR_ARBITRAGE'),
			hasBreach: sec?.innerText.includes('VIOLATED_NEGATIVE_CYCLE_WITNESS_FOUND'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			barsOK,
			closedByDefault,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
		`"closedByDefault":true`,
	} {
		if !strings.Contains(bfUI, want) {
			t.Fatalf("missing %s in BellmanFord UI check on /networking: %s", want, bfUI)
		}
	}
	saveShot("after-wave39-networking-bellmanford-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking bellmanford")

	// 3. /deployments: TarjanSCC + anchor-positioned tablist + HostAgent RPC + hidden="until-found"
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("tarjanscc-condenser-section")
	tsUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tarjanscc-condenser-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const anchorTablist = sec?.querySelector('.rf-w39-anchor-tablist');
		const tab0 = document.getElementById('tsc-tab-waves-0');
		const tab1 = document.getElementById('tsc-tab-2sat-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE'),
			hasWarn: sec?.innerText.includes('WARN_TARJAN_COUPLED_SCC_LOCKSTEP'),
			hasBreach: sec?.innerText.includes('VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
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
		`"ringsOK":true`,
		`"hasAnchorTablist":true`,
		`"switchedOK":true`,
	} {
		if !strings.Contains(tsUI, want) {
			t.Fatalf("missing %s in TarjanSCC UI check on /deployments: %s", want, tsUI)
		}
	}
	saveShot("after-wave39-deployments-tarjanscc-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments tarjanscc")

	// 4. /observability: Kaczmarz + toggletip + sortable-table (--sort + aria-sort + role="status")
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kaczmarz-tomography-section")
	kzUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kaczmarz-tomography-section');
		const tipBtn = sec?.querySelector('button[interestfor="kcz-tip"][popovertarget="kcz-tip"]');
		const tipPop = document.getElementById('kcz-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const tbl = document.getElementById('kcz-table-0');
		const noTableLive = tbl ? !tbl.hasAttribute('aria-live') : false;
		const statusEl = document.getElementById('kcz-sort-status');
		const initSortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const initOneSorted = initSortedHeaders.length === 1 && initSortedHeaders[0].getAttribute('aria-sort') === 'ascending';
		const msBtn = tbl?.querySelector('thead th[data-sort-label="Reconstructed MS"] button[command="--sort"]');
		msBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KACZMARZ_TOMOGRAPHY_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_KACZMARZ_HIDDEN_HOP_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_KACZMARZ_GRAY_FAILURE_BREACH'),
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
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"noTableLive":true`,
		`"initOneSorted":true`,
		`"rowsCount":6`,
		`"statusRole":"status"`,
	} {
		if !strings.Contains(kzUI, want) {
			t.Fatalf("missing %s in Kaczmarz UI check on /observability: %s", want, kzUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	afterSortCheck := cdp.evalString(t, `(() => {
		const tbl = document.getElementById('kcz-table-0');
		const sortedHeaders = tbl ? [...tbl.querySelectorAll('thead th[aria-sort]')] : [];
		const statusTxt = document.getElementById('kcz-sort-status')?.textContent || '';
		return JSON.stringify({
			singleSorted: sortedHeaders.length === 1 && sortedHeaders[0].dataset.sortLabel === 'Reconstructed MS',
			announced: statusTxt.includes('Sorted by Reconstructed MS'),
		});
	})()`)
	if !strings.Contains(afterSortCheck, `"singleSorted":true`) || !strings.Contains(afterSortCheck, `"announced":true`) {
		t.Fatalf("expected sortable-table single aria-sort and status announcement, got %s", afterSortCheck)
	}
	saveShot("after-wave39-observability-kaczmarz-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability kaczmarz")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ellipsoid-polytope-section")
	saveShot("after-wave39-servers-ellipsoid-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers ellipsoid")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("bellmanford-arbitrage-section")
	saveShot("after-wave39-networking-bellmanford-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking bellmanford")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("tarjanscc-condenser-section")
	saveShot("after-wave39-deployments-tarjanscc-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments tarjanscc")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("kaczmarz-tomography-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#kaczmarz-tomography-section table.rf-w39-table-kcz');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Kaczmarz table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave39-observability-kaczmarz-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability kaczmarz")

	cdp.assertZeroBrowserErrors(t)
}
