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

func TestWave34DantzigWolfeAumannCEPKellyAndSinkhornBary(t *testing.T) {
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
		"wave34-admin@firstprinciplelab.test",
		"Dantzig-Wolfe, Aumann CEP, Kelly & Sinkhorn Architect",
		"FirstPrinciple#2026!",
		"First Principle Column-Gen & Equilibrium Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "dw-aumann-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave34-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave34-cli")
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
	repoDir := filepath.Join(baseDir, "wave34-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave34-dantzig-aumann-api", "fpl/wave34-dantzig-aumann-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 34 Dantzig-Wolfe, Aumann CEP, Kelly & Sinkhorn", "Delayed Column Generation, Correlated Equilibrium, Fractional Kelly & Wasserstein Barycenters")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "dw-aumann-edge-service",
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
		Name:             "ColumnGen Production",
		Kind:             "production",
		Domain:           "wave34.columngen.local",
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
	// PILLAR 1: Dantzig-Wolfe Column Generation Packing (/servers + HostAgent)
	// =========================================================================
	dwOvfOut := runCLI("dantzig-overflow-drill", "--org-id", org.OrgID, "--name", "overflow-farley-dw-v38")
	var dwOvf domain.DantzigWolfePlanRecord
	if err := json.Unmarshal([]byte(dwOvfOut), &dwOvf); err != nil {
		t.Fatalf("unmarshal dantzig-overflow-drill: %v\n%s", err, dwOvfOut)
	}
	if dwOvf.Verdict != "VIOLATED_FARLEY_DUAL_BOUND_FLEET_OVERFLOW" || dwOvf.GateSafe || !dwOvf.HostAgentVerified {
		t.Fatalf("expected VIOLATED_FARLEY_DUAL_BOUND_FLEET_OVERFLOW on HostAgent, got %+v", dwOvf)
	}

	dwTgtOut := runCLI("dantzig-tight-drill", "--org-id", org.OrgID, "--name", "skew-11of12-dw-v38")
	var dwTgt domain.DantzigWolfePlanRecord
	if err := json.Unmarshal([]byte(dwTgtOut), &dwTgt); err != nil {
		t.Fatalf("unmarshal dantzig-tight-drill: %v\n%s", err, dwTgtOut)
	}
	if dwTgt.Verdict != "WARN_FRAGMENTATION_INTEGRALITY_GAP_TIGHT" || !dwTgt.GateSafe || !dwTgt.HostAgentVerified {
		t.Fatalf("expected WARN_FRAGMENTATION_INTEGRALITY_GAP_TIGHT on HostAgent, got %+v", dwTgt)
	}

	dwOKOut := runCLI("dantzig-pack", "--org-id", org.OrgID, "--name", "prod-irup-kvm-dw-v38")
	var dwOK domain.DantzigWolfePlanRecord
	if err := json.Unmarshal([]byte(dwOKOut), &dwOK); err != nil {
		t.Fatalf("unmarshal dantzig-pack: %v\n%s", err, dwOKOut)
	}
	if dwOK.Verdict != "CERTIFIED_DANTZIG_WOLFE_OPTIMAL_PACKING" || !dwOK.GateSafe || !dwOK.HostAgentVerified || dwOK.HostsSavedVsFFD < 1 {
		t.Fatalf("expected CERTIFIED_DANTZIG_WOLFE_OPTIMAL_PACKING & saved>=1 on HostAgent, got %+v", dwOK)
	}
	dwListOut := runCLI("dantzig-list", "--org-id", org.OrgID)
	if !strings.Contains(dwListOut, dwOK.PlanID) || !strings.Contains(dwListOut, dwOvf.PlanID) {
		t.Fatalf("expected dantzig-list to include plans:\n%s", dwListOut)
	}

	// =========================================================================
	// PILLAR 2: Aumann Correlated Equilibrium Coordinator (/networking + HostAgent)
	// =========================================================================
	ceBrkOut := runCLI("aumann-breach-drill", "--org-id", org.OrgID, "--name", "braess-overload-cep-v38")
	var ceBrk domain.AumannCEPProofRecord
	if err := json.Unmarshal([]byte(ceBrkOut), &ceBrk); err != nil {
		t.Fatalf("unmarshal aumann-breach-drill: %v\n%s", err, ceBrkOut)
	}
	if ceBrk.Verdict != "VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH" || ceBrk.GateHealthy || !ceBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH on HostAgent, got %+v", ceBrk)
	}

	ceTgtOut := runCLI("aumann-tight-drill", "--org-id", org.OrgID, "--name", "temptation-edge-cep-v38")
	var ceTgt domain.AumannCEPProofRecord
	if err := json.Unmarshal([]byte(ceTgtOut), &ceTgt); err != nil {
		t.Fatalf("unmarshal aumann-tight-drill: %v\n%s", err, ceTgtOut)
	}
	if ceTgt.Verdict != "WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP" || !ceTgt.GateHealthy || !ceTgt.HostAgentVerified {
		t.Fatalf("expected WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP on HostAgent, got %+v", ceTgt)
	}

	ceOKOut := runCLI("aumann-coordinate", "--org-id", org.OrgID, "--name", "prod-mediated-orbit-cep-v38")
	var ceOK domain.AumannCEPProofRecord
	if err := json.Unmarshal([]byte(ceOKOut), &ceOK); err != nil {
		t.Fatalf("unmarshal aumann-coordinate: %v\n%s", err, ceOKOut)
	}
	if ceOK.Verdict != "CERTIFIED_AUMANN_CORRELATED_OBEDIENT" || !ceOK.GateHealthy || !ceOK.HostAgentVerified || ceOK.MediationGainMS <= 0 {
		t.Fatalf("expected CERTIFIED_AUMANN_CORRELATED_OBEDIENT on HostAgent, got %+v", ceOK)
	}
	ceListOut := runCLI("aumann-list", "--org-id", org.OrgID)
	if !strings.Contains(ceListOut, ceOK.ProofID) || !strings.Contains(ceListOut, ceBrk.ProofID) {
		t.Fatalf("expected aumann-list to include proofs:\n%s", ceListOut)
	}

	// =========================================================================
	// PILLAR 3: Fractional Kelly + Doob Supermartingale (/billing)
	// =========================================================================
	klRunOut := runCLI("kelly-ruin-drill", "--org-id", org.OrgID, "--name", "eviction-storm-kly-v38")
	var klRun domain.KellyCriterionPlanRecord
	if err := json.Unmarshal([]byte(klRunOut), &klRun); err != nil {
		t.Fatalf("unmarshal kelly-ruin-drill: %v\n%s", err, klRunOut)
	}
	if klRun.Verdict != "VIOLATED_KELLY_GROWTH_OR_RUIN_BREACH" || klRun.GateStable {
		t.Fatalf("expected VIOLATED_KELLY_GROWTH_OR_RUIN_BREACH, got %+v", klRun)
	}

	klDmpOut := runCLI("kelly-dampen-drill", "--org-id", org.OrgID, "--name", "doob-dampened-kly-v38")
	var klDmp domain.KellyCriterionPlanRecord
	if err := json.Unmarshal([]byte(klDmpOut), &klDmp); err != nil {
		t.Fatalf("unmarshal kelly-dampen-drill: %v\n%s", err, klDmpOut)
	}
	if klDmp.Verdict != "WARN_DRAWDOWN_CONSTRAINT_DAMPENED_YIELD" || !klDmp.GateStable {
		t.Fatalf("expected WARN_DRAWDOWN_CONSTRAINT_DAMPENED_YIELD, got %+v", klDmp)
	}

	klOKOut := runCLI("kelly-allocate", "--org-id", org.OrgID, "--name", "prod-multicloud-spot-kly-v38")
	var klOK domain.KellyCriterionPlanRecord
	if err := json.Unmarshal([]byte(klOKOut), &klOK); err != nil {
		t.Fatalf("unmarshal kelly-allocate: %v\n%s", err, klOKOut)
	}
	if klOK.Verdict != "CERTIFIED_KELLY_DOOB_DRAWDOWN_SAFE" || !klOK.GateStable || !klOK.DoobSupermartingaleVerified {
		t.Fatalf("expected CERTIFIED_KELLY_DOOB_DRAWDOWN_SAFE, got %+v", klOK)
	}
	klListOut := runCLI("kelly-list", "--org-id", org.OrgID)
	if !strings.Contains(klListOut, klOK.PlanID) || !strings.Contains(klListOut, klRun.PlanID) {
		t.Fatalf("expected kelly-list to include plans:\n%s", klListOut)
	}

	// =========================================================================
	// PILLAR 4: Cuturi Entropic Sinkhorn Wasserstein Barycenter (/observability)
	// =========================================================================
	sbBrkOut := runCLI("barycenter-breach-drill", "--org-id", org.OrgID, "--name", "tail-shift-p95-skb-v38")
	var sbBrk domain.SinkhornBaryScanRecord
	if err := json.Unmarshal([]byte(sbBrkOut), &sbBrk); err != nil {
		t.Fatalf("unmarshal barycenter-breach-drill: %v\n%s", err, sbBrkOut)
	}
	if sbBrk.Verdict != "VIOLATED_BARYCENTER_P95_SLA_BREACH" || sbBrk.GateHealthy {
		t.Fatalf("expected VIOLATED_BARYCENTER_P95_SLA_BREACH, got %+v", sbBrk)
	}

	sbSkwOut := runCLI("barycenter-skew-drill", "--org-id", org.OrgID, "--name", "bimodal-16vs48-skb-v38")
	var sbSkw domain.SinkhornBaryScanRecord
	if err := json.Unmarshal([]byte(sbSkwOut), &sbSkw); err != nil {
		t.Fatalf("unmarshal barycenter-skew-drill: %v\n%s", err, sbSkwOut)
	}
	if sbSkw.Verdict != "WARN_HIGH_FRECHET_REGIONAL_DISPERSION" || !sbSkw.GateHealthy || !sbSkw.GhostBimodalityEliminated {
		t.Fatalf("expected WARN_HIGH_FRECHET_REGIONAL_DISPERSION & GhostBimodalityEliminated, got %+v", sbSkw)
	}

	sbOKOut := runCLI("barycenter-aggregate", "--org-id", org.OrgID, "--name", "prod-3region-coherent-skb-v38")
	var sbOK domain.SinkhornBaryScanRecord
	if err := json.Unmarshal([]byte(sbOKOut), &sbOK); err != nil {
		t.Fatalf("unmarshal barycenter-aggregate: %v\n%s", err, sbOKOut)
	}
	if sbOK.Verdict != "CERTIFIED_WASSERSTEIN_BARYCENTER_COHERENT" || !sbOK.GateHealthy || !sbOK.BregmanConverged {
		t.Fatalf("expected CERTIFIED_WASSERSTEIN_BARYCENTER_COHERENT, got %+v", sbOK)
	}
	sbListOut := runCLI("barycenter-list", "--org-id", org.OrgID)
	if !strings.Contains(sbListOut, sbOK.ScanID) || !strings.Contains(sbListOut, sbBrk.ScanID) {
		t.Fatalf("expected barycenter-list to include scans:\n%s", sbListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V38 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave34#DantzigAumannKellySink!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave34-dr-restored"), snapBytes, "Wave34#DantzigAumannKellySink!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableDantzigWolfePlans,
		domain.TableAumannCEPProofs,
		domain.TableKellyCriterionPlans,
		domain.TableSinkhornBaryScans,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 34 Migration v38 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave34-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Dantzig-Wolfe + progress-ring + details accordion + Invoker copy-button (--copy + external role="status")
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("dantzigwolfe-packing-section")
	dwUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('dantzigwolfe-packing-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const copyBtns = sec ? [...sec.querySelectorAll('button.rf-w29-copy-btn[command="--copy"][commandfor]')] : [];
		const copyA11yOK = copyBtns.length === 3 && copyBtns.every((b) => {
			const r = b.getBoundingClientRect();
			const tip = b.nextElementSibling;
			const cs = tip ? getComputedStyle(tip) : null;
			return r.width >= 24 && r.height >= 24 && b.hasAttribute('aria-label') && !b.disabled &&
				tip?.getAttribute('role') === 'status' && cs?.display !== 'none' && cs?.visibility !== 'hidden';
		});
		const det = sec?.querySelector('details.rf-w32-details');
		const sum = det?.querySelector(':scope > summary');
		const noHeadingInSummary = sum ? sum.querySelectorAll('h1,h2,h3,h4,h5,h6').length === 0 : false;
		copyBtns[0]?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DANTZIG_WOLFE_OPTIMAL_PACKING'),
			hasTight: sec?.innerText.includes('WARN_FRAGMENTATION_INTEGRALITY_GAP_TIGHT'),
			hasOverflow: sec?.innerText.includes('VIOLATED_FARLEY_DUAL_BOUND_FLEET_OVERFLOW'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			ringsOK,
			copyA11yOK,
			noHeadingInSummary,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTight":true`,
		`"hasOverflow":true`,
		`"hasHostRPC":true`,
		`"ringsOK":true`,
		`"copyA11yOK":true`,
		`"noHeadingInSummary":true`,
	} {
		if !strings.Contains(dwUI, want) {
			t.Fatalf("missing %s in DantzigWolfe UI check on /servers: %s", want, dwUI)
		}
	}
	time.Sleep(150 * time.Millisecond)
	saveShot("after-wave34-servers-dantzigwolfe-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers dantzigwolfe")

	// 2. /networking: Aumann CEP + tabs (focusgroup="tablist nomemory" + hidden="until-found") + progress + copy-button
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("aumanncep-coordinator-section")
	ceUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('aumanncep-coordinator-section');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 3 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		const tab0 = document.getElementById('cep-tab-supp-0');
		const tab1 = document.getElementById('cep-tab-obed-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		const copyBtns = sec ? [...sec.querySelectorAll('button.rf-w29-copy-btn[command="--copy"]')] : [];
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_AUMANN_CORRELATED_OBEDIENT'),
			hasTight: sec?.innerText.includes('WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			barsOK,
			switchedOK,
			copyCount: copyBtns.length,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasTight":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"barsOK":true`,
		`"switchedOK":true`,
		`"copyCount":3`,
	} {
		if !strings.Contains(ceUI, want) {
			t.Fatalf("missing %s in AumannCEP UI check on /networking: %s", want, ceUI)
		}
	}
	saveShot("after-wave34-networking-aumanncep-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking aumanncep")

	// 3. /billing: Kelly Criterion + progress-ring + progress bars + copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("kellycriterion-portfolio-section")
	klUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kellycriterion-portfolio-section');
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext') && r.nextElementSibling?.getAttribute('aria-hidden') === 'true');
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 9 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KELLY_DOOB_DRAWDOWN_SAFE'),
			hasDampen: sec?.innerText.includes('WARN_DRAWDOWN_CONSTRAINT_DAMPENED_YIELD'),
			hasRuin: sec?.innerText.includes('VIOLATED_KELLY_GROWTH_OR_RUIN_BREACH'),
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasDampen":true`,
		`"hasRuin":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(klUI, want) {
			t.Fatalf("missing %s in KellyCriterion UI check on /billing: %s", want, klUI)
		}
	}
	saveShot("after-wave34-billing-kellycriterion-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing kellycriterion")

	// 4. /observability: Sinkhorn Barycenter + responsive-table + interest-triggered-tooltips
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("sinkhornbary-aggregator-section")
	sbUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sinkhornbary-aggregator-section');
		const tipBtn = sec?.querySelector('button[interestfor="skb-tip"][popovertarget="skb-tip"]');
		const tipPop = document.getElementById('skb-tip');
		const actionShow = tipBtn?.getAttribute('popovertargetaction') === 'show';
		const roleTooltip = tipPop?.getAttribute('role') === 'tooltip';
		const wrap = sec?.querySelector('.rf-w25-table-wrap[role="region"][tabindex="0"]');
		const tbl = wrap?.querySelector('table.rf-w34-table-skb');
		const thead = tbl?.querySelector('thead');
		const rowTh = tbl?.querySelector('tbody th[scope="row"]');
		const stickyOK = thead && rowTh && getComputedStyle(thead).position === 'sticky' && getComputedStyle(rowTh).position === 'sticky';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_WASSERSTEIN_BARYCENTER_COHERENT'),
			hasSkew: sec?.innerText.includes('WARN_HIGH_FRECHET_REGIONAL_DISPERSION'),
			hasBreach: sec?.innerText.includes('VIOLATED_BARYCENTER_P95_SLA_BREACH'),
			actionShow,
			roleTooltip,
			stickyOK: Boolean(stickyOK),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasSkew":true`,
		`"hasBreach":true`,
		`"actionShow":true`,
		`"roleTooltip":true`,
		`"stickyOK":true`,
		`"rowsCount":9`,
	} {
		if !strings.Contains(sbUI, want) {
			t.Fatalf("missing %s in SinkhornBary UI check on /observability: %s", want, sbUI)
		}
	}
	saveShot("after-wave34-observability-sinkhornbary-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability sinkhornbary")

	// Mobile 390x844 captures + container-stacked table check + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("dantzigwolfe-packing-section")
	saveShot("after-wave34-servers-dantzigwolfe-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers dantzigwolfe")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("aumanncep-coordinator-section")
	saveShot("after-wave34-networking-aumanncep-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking aumanncep")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("kellycriterion-portfolio-section")
	saveShot("after-wave34-billing-kellycriterion-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing kellycriterion")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("sinkhornbary-aggregator-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#sinkhornbary-aggregator-section table.rf-w34-table-skb');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Sinkhorn Barycenter responsive table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave34-observability-sinkhornbary-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability sinkhornbary")

	cdp.assertZeroBrowserErrors(t)
}
