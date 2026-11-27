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

func TestWave51TarjanLCAKirkpatrickSeidelIDRSAndRidderRoot(t *testing.T) {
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
		"wave51-admin@firstprinciplelab.test",
		"Tarjan LCA, Kirkpatrick-Seidel, Sonneveld IDR(s) & Ridders Architect",
		"FirstPrinciple#2026!",
		"First Principle 427-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "tarjan-ks-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave51-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave51-cli")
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
	repoDir := filepath.Join(baseDir, "wave51-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave51-tarjan-ks-api", "fpl/wave51-tarjan-ks-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 51 Tarjan LCA, Kirkpatrick-Seidel, IDR(s) & Ridders", "427-Primitive Suite: Offline Union-Find LCA, Bridge Hull, Sonneveld IDR(s) & Exponential Root")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "tarjan-ks-edge-service",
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
		Name:             "Tarjan KS Production",
		Kind:             "production",
		Domain:           "wave51.tarjanlca.local",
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
	// PILLAR 1: Tarjan Offline Union-Find LCA (/servers + HostAgent)
	// =========================================================================
	tlBrkOut := runCLI("tarjanlca-root-drill", "--org-id", org.OrgID, "--name", "root-escalation-lca-v55")
	var tlBrk domain.TarjanLCAProofRecord
	if err := json.Unmarshal([]byte(tlBrkOut), &tlBrk); err != nil {
		t.Fatalf("unmarshal tarjanlca-root-drill: %v\n%s", err, tlBrkOut)
	}
	if tlBrk.Verdict != "VIOLATED_TARJAN_ROOT_LCA_BLAST_BREACH" || tlBrk.GateTarjanLCASafe || !tlBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_TARJAN_ROOT_LCA_BLAST_BREACH on HostAgent, got %+v", tlBrk)
	}

	tlWrnOut := runCLI("tarjanlca-hub-drill", "--org-id", org.OrgID, "--name", "shallow-hub-lca-v55")
	var tlWrn domain.TarjanLCAProofRecord
	if err := json.Unmarshal([]byte(tlWrnOut), &tlWrn); err != nil {
		t.Fatalf("unmarshal tarjanlca-hub-drill: %v\n%s", err, tlWrnOut)
	}
	if tlWrn.Verdict != "WARN_SHALLOW_LCA_NEAR_ROOT_BLAST_CAP" || !tlWrn.GateTarjanLCASafe || !tlWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SHALLOW_LCA_NEAR_ROOT_BLAST_CAP on HostAgent, got %+v", tlWrn)
	}

	tlOKOut := runCLI("tarjanlca-certify", "--org-id", org.OrgID, "--name", "prod-9unit-lca-v55")
	var tlOK domain.TarjanLCAProofRecord
	if err := json.Unmarshal([]byte(tlOKOut), &tlOK); err != nil {
		t.Fatalf("unmarshal tarjanlca-certify: %v\n%s", err, tlOKOut)
	}
	if tlOK.Verdict != "CERTIFIED_TARJAN_OFFLINE_LCA_BLAST_CONTAINED" || !tlOK.GateTarjanLCASafe || !tlOK.HostAgentVerified || !tlOK.ParentClimbAgreementOK {
		t.Fatalf("expected CERTIFIED_TARJAN_OFFLINE_LCA_BLAST_CONTAINED on HostAgent, got %+v", tlOK)
	}
	tlListOut := runCLI("tarjanlca-list", "--org-id", org.OrgID)
	if !strings.Contains(tlListOut, tlOK.ProofID) || !strings.Contains(tlListOut, tlBrk.ProofID) {
		t.Fatalf("expected tarjanlca-list to include proofs:\n%s", tlListOut)
	}

	// =========================================================================
	// PILLAR 2: Kirkpatrick-Seidel O(n log h) Bridge Hull (/networking + HostAgent)
	// =========================================================================
	ksBrkOut := runCLI("kirkpatrickseidel-burst-drill", "--org-id", org.OrgID, "--name", "burst-54ms-ks-v55")
	var ksBrk domain.KirkpatrickSeidelProofRecord
	if err := json.Unmarshal([]byte(ksBrkOut), &ksBrk); err != nil {
		t.Fatalf("unmarshal kirkpatrickseidel-burst-drill: %v\n%s", err, ksBrkOut)
	}
	if ksBrk.Verdict != "VIOLATED_KIRKPATRICK_SEIDEL_SLA_BREACH" || ksBrk.GateKSBridgeSafe || !ksBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_KIRKPATRICK_SEIDEL_SLA_BREACH on HostAgent, got %+v", ksBrk)
	}

	ksWrnOut := runCLI("kirkpatrickseidel-flare-drill", "--org-id", org.OrgID, "--name", "flare-38ms-ks-v55")
	var ksWrn domain.KirkpatrickSeidelProofRecord
	if err := json.Unmarshal([]byte(ksWrnOut), &ksWrn); err != nil {
		t.Fatalf("unmarshal kirkpatrickseidel-flare-drill: %v\n%s", err, ksWrnOut)
	}
	if ksWrn.Verdict != "WARN_BRIDGE_SLOPE_FLARE_NEAR_SLA_CAP" || !ksWrn.GateKSBridgeSafe || !ksWrn.HostAgentVerified {
		t.Fatalf("expected WARN_BRIDGE_SLOPE_FLARE_NEAR_SLA_CAP on HostAgent, got %+v", ksWrn)
	}

	ksOKOut := runCLI("kirkpatrickseidel-certify", "--org-id", org.OrgID, "--name", "prod-20sample-ks-v55")
	var ksOK domain.KirkpatrickSeidelProofRecord
	if err := json.Unmarshal([]byte(ksOKOut), &ksOK); err != nil {
		t.Fatalf("unmarshal kirkpatrickseidel-certify: %v\n%s", err, ksOKOut)
	}
	if ksOK.Verdict != "CERTIFIED_KIRKPATRICK_SEIDEL_BRIDGE_OPTIMAL" || !ksOK.GateKSBridgeSafe || !ksOK.HostAgentVerified || ksOK.HullVerticesH != 6 {
		t.Fatalf("expected CERTIFIED_KIRKPATRICK_SEIDEL_BRIDGE_OPTIMAL with h=6 on HostAgent, got %+v", ksOK)
	}
	ksListOut := runCLI("kirkpatrickseidel-list", "--org-id", org.OrgID)
	if !strings.Contains(ksListOut, ksOK.ProofID) || !strings.Contains(ksListOut, ksBrk.ProofID) {
		t.Fatalf("expected kirkpatrickseidel-list to include proofs:\n%s", ksListOut)
	}

	// =========================================================================
	// PILLAR 3: Sonneveld-van Gijzen IDR(s) (/observability)
	// =========================================================================
	idBrkOut := runCLI("idrs-stagnation-drill", "--org-id", org.OrgID, "--name", "singular-shadow-idrs-v55")
	var idBrk domain.IDRSScanRecord
	if err := json.Unmarshal([]byte(idBrkOut), &idBrk); err != nil {
		t.Fatalf("unmarshal idrs-stagnation-drill: %v\n%s", err, idBrkOut)
	}
	if idBrk.Verdict != "VIOLATED_IDRS_SHADOW_DEFICIENCY_OR_STAGNATION" || idBrk.GateIDRSSafe {
		t.Fatalf("expected VIOLATED_IDRS_SHADOW_DEFICIENCY_OR_STAGNATION, got %+v", idBrk)
	}

	idWrnOut := runCLI("idrs-skew-drill", "--org-id", org.OrgID, "--name", "skew73-sonneveld-idrs-v55")
	var idWrn domain.IDRSScanRecord
	if err := json.Unmarshal([]byte(idWrnOut), &idWrn); err != nil {
		t.Fatalf("unmarshal idrs-skew-drill: %v\n%s", err, idWrnOut)
	}
	if idWrn.Verdict != "WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA" || !idWrn.GateIDRSSafe {
		t.Fatalf("expected WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA, got %+v", idWrn)
	}

	idOKOut := runCLI("idrs-scan", "--org-id", org.OrgID, "--name", "prod-6node-idrs-v55")
	var idOK domain.IDRSScanRecord
	if err := json.Unmarshal([]byte(idOKOut), &idOK); err != nil {
		t.Fatalf("unmarshal idrs-scan: %v\n%s", err, idOKOut)
	}
	if idOK.Verdict != "CERTIFIED_IDRS_SONNEVELD_SUBSPACE_CONVERGED" || !idOK.GateIDRSSafe || !idOK.ZeroTransposeVerified || idOK.AdjointMatVecsAT != 0 {
		t.Fatalf("expected CERTIFIED_IDRS_SONNEVELD_SUBSPACE_CONVERGED, got %+v", idOK)
	}
	idListOut := runCLI("idrs-list", "--org-id", org.OrgID)
	if !strings.Contains(idListOut, idOK.ScanID) || !strings.Contains(idListOut, idBrk.ScanID) {
		t.Fatalf("expected idrs-list to include scans:\n%s", idListOut)
	}

	// =========================================================================
	// PILLAR 4: Ridders Exponential-Factor (p = sqrt(2)) Optimizer (/billing)
	// =========================================================================
	rdBrkOut := runCLI("ridderroot-surge-drill", "--org-id", org.OrgID, "--name", "surge-698-ridders-v55")
	var rdBrk domain.RidderRootPlanRecord
	if err := json.Unmarshal([]byte(rdBrkOut), &rdBrk); err != nil {
		t.Fatalf("unmarshal ridderroot-surge-drill: %v\n%s", err, rdBrkOut)
	}
	if rdBrk.Verdict != "VIOLATED_RIDDERS_BRACKET_OR_BUDGET_BREACH" || rdBrk.GateRiddersSafe {
		t.Fatalf("expected VIOLATED_RIDDERS_BRACKET_OR_BUDGET_BREACH, got %+v", rdBrk)
	}

	rdWrnOut := runCLI("ridderroot-steep-drill", "--org-id", org.OrgID, "--name", "steep-asym-ridders-v55")
	var rdWrn domain.RidderRootPlanRecord
	if err := json.Unmarshal([]byte(rdWrnOut), &rdWrn); err != nil {
		t.Fatalf("unmarshal ridderroot-steep-drill: %v\n%s", err, rdWrnOut)
	}
	if rdWrn.Verdict != "WARN_ASYMMETRIC_CURVATURE_NEAR_BUDGET_CAP" || !rdWrn.GateRiddersSafe {
		t.Fatalf("expected WARN_ASYMMETRIC_CURVATURE_NEAR_BUDGET_CAP, got %+v", rdWrn)
	}

	rdOKOut := runCLI("ridderroot-solve", "--org-id", org.OrgID, "--name", "prod-4pool-ridders-v55")
	var rdOK domain.RidderRootPlanRecord
	if err := json.Unmarshal([]byte(rdOKOut), &rdOK); err != nil {
		t.Fatalf("unmarshal ridderroot-solve: %v\n%s", err, rdOKOut)
	}
	if rdOK.Verdict != "CERTIFIED_RIDDERS_EXPONENTIAL_BRACKET_OPTIMAL" || !rdOK.GateRiddersSafe || !rdOK.ExponentialGainVerified {
		t.Fatalf("expected CERTIFIED_RIDDERS_EXPONENTIAL_BRACKET_OPTIMAL, got %+v", rdOK)
	}
	rdListOut := runCLI("ridderroot-list", "--org-id", org.OrgID)
	if !strings.Contains(rdListOut, rdOK.PlanID) || !strings.Contains(rdListOut, rdBrk.PlanID) {
		t.Fatalf("expected ridderroot-list to include plans:\n%s", rdListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V55 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave51#TarjanKSIDRSRidders427!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave51-dr-restored"), snapBytes, "Wave51#TarjanKSIDRSRidders427!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTarjanLCAProofs,
		domain.TableKirkpatrickSeidelProofs,
		domain.TableIDRSScans,
		domain.TableRidderRootPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 51 Migration v55 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave51-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: TarjanLCA + precise-text-alignment + improve-text-layout-and-legibility + accordion + select-menu-interaction
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tarjanlca-offline-section")
	tlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('tarjanlca-offline-section');
		const h2 = document.getElementById('tlca-card-heading');
		const copyP = sec?.querySelector('.rf-w51-pretty-copy');
		const btnSpan = sec?.querySelector('button[type="submit"] .rf-w51-trim-both');
		const textWrapOK = Boolean(
			h2 && getComputedStyle(h2).textWrapStyle === 'balance' &&
			copyP && (!CSS.supports('text-wrap', 'pretty') || getComputedStyle(copyP).textWrapStyle === 'pretty')
		);
		const textBoxOK = Boolean(
			h2 && btnSpan && (!CSS.supports('text-box', 'trim-both cap alphabetic') || (
				getComputedStyle(btnSpan).textBoxTrim === 'trim-both' &&
				getComputedStyle(h2).textBoxTrim === 'trim-start'
			))
		);
		const acc = document.getElementById('tlca-acc-0');
		const toggleBtn = acc?.querySelector('button[command="--toggle-all"]');
		const items = acc ? [...acc.querySelectorAll('details.rf-w51-acc-item')] : [];
		toggleBtn?.click();
		const expandedAllOK = items.length === 2 && items.every((d) => d.open) && toggleBtn?.getAttribute('aria-expanded') === 'true';
		toggleBtn?.click();
		const collapsedAllOK = items.every((d) => !d.open) && toggleBtn?.getAttribute('aria-expanded') === 'false';
		const sel = document.getElementById('tlca-preset');
		const selErr = document.getElementById('tlca-preset-error');
		const selectInitialCleanOK = Boolean(
			sel && sel.getAttribute('aria-invalid') === 'false' &&
			!(sel.getAttribute('aria-describedby') || '').includes('tlca-preset-error') &&
			selErr && getComputedStyle(selErr).display === 'none'
		);
		const shells = sec ? [...sec.querySelectorAll('.rf-w49-assurance-shell')] : [];
		const badgesInsideOK = shells.length === 3 && shells.every((s) => {
			const b = s.querySelector(':scope > .rf-w47-proof-head > .rf-badge');
			return Boolean(b && b.getBoundingClientRect().right <= s.getBoundingClientRect().right + 0.5);
		});
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_TARJAN_OFFLINE_LCA_BLAST_CONTAINED'),
			hasWarn: sec?.innerText.includes('WARN_SHALLOW_LCA_NEAR_ROOT_BLAST_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_TARJAN_ROOT_LCA_BLAST_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			textWrapOK,
			textBoxOK,
			expandedAllOK,
			collapsedAllOK,
			selectInitialCleanOK,
			badgesInsideOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"textWrapOK":true`,
		`"textBoxOK":true`,
		`"expandedAllOK":true`,
		`"collapsedAllOK":true`,
		`"selectInitialCleanOK":true`,
		`"badgesInsideOK":true`,
	} {
		if !strings.Contains(tlUI, want) {
			t.Fatalf("missing %s in TarjanLCA UI check on /servers: %s", want, tlUI)
		}
	}
	saveShot("after-wave51-servers-tarjanlca-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers tarjanlca")

	// 2. /networking: KirkpatrickSeidel + slider + anchor tablist + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kirkpatrickseidel-bridge-section")
	ksUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kirkpatrickseidel-bridge-section');
		const slider = document.getElementById('ksb-lat-slider');
		if (slider) {
			slider.value = '56';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderOK = document.querySelector('output[data-slider-for="ksb-lat-slider"]')?.textContent === '56ms';
		const tab0 = document.getElementById('ksb-tab-hull-0');
		const tab1 = document.getElementById('ksb-tab-prune-0');
		tab1?.click();
		const switchedOK = tab1?.getAttribute('aria-selected') === 'true';
		tab0?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_KIRKPATRICK_SEIDEL_BRIDGE_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_BRIDGE_SLOPE_FLARE_NEAR_SLA_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_KIRKPATRICK_SEIDEL_SLA_BREACH'),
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
		if !strings.Contains(ksUI, want) {
			t.Fatalf("missing %s in KirkpatrickSeidel UI check on /networking: %s", want, ksUI)
		}
	}
	saveShot("after-wave51-networking-kirkpatrickseidel-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking kirkpatrickseidel")

	// 3. /observability: IDRS + anchored tooltip + toolbar + sortable-table (settled View Transition)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("idrs-sonneveld-section")
	idUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('idrs-sonneveld-section');
		const pop = document.getElementById('idrs-tip');
		const tipBtn = sec?.querySelector('button[popovertarget="idrs-tip"]');
		tipBtn?.click();
		const popOpenedOK = Boolean(pop && pop.matches(':popover-open'));
		if (pop && pop.matches(':popover-open')) pop.hidePopover();
		const bar = sec?.querySelector('[role="toolbar"][focusgroup="toolbar wrap"]');
		const warnBtn = bar?.querySelector('button[data-preset-value="high_advection_skew_sonneveld_warn"]');
		warnBtn?.click();
		const presetSynced = document.getElementById('idrs-preset')?.value === 'high_advection_skew_sonneveld_warn' && warnBtn?.getAttribute('aria-pressed') === 'true';
		const resetBtn = bar?.querySelector('button[data-reset-form="idrs-form"]');
		resetBtn?.click();
		const tbl = document.getElementById('idrs-table-0');
		const skewBtn = tbl?.querySelector('thead th[data-sort-label="Row Skew Norm"] button[command="--sort"]');
		skewBtn?.click();
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_IDRS_SONNEVELD_SUBSPACE_CONVERGED'),
			hasWarn: sec?.innerText.includes('WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA'),
			hasBreach: sec?.innerText.includes('VIOLATED_IDRS_SHADOW_DEFICIENCY_OR_STAGNATION'),
			popOpenedOK,
			presetSynced,
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"popOpenedOK":true`,
		`"presetSynced":true`,
		`"rowsCount":6`,
	} {
		if !strings.Contains(idUI, want) {
			t.Fatalf("missing %s in IDRS UI check on /observability: %s", want, idUI)
		}
	}
	time.Sleep(500 * time.Millisecond)
	saveShot("after-wave51-observability-idrs-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability idrs")

	// 4. /billing: RidderRoot + select-menu-interaction invalid/valid cycle + progress rings & bars
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("ridderroot-exponential-section")
	rdUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('ridderroot-exponential-section');
		const sel = document.getElementById('rdr-preset');
		const errEl = document.getElementById('rdr-preset-error');
		let selectCycleOK = false;
		if (sel && errEl) {
			const prev = sel.value;
			sel.options[0].disabled = false;
			sel.value = '';
			sel.dispatchEvent(new Event('invalid', { bubbles: false }));
			const shownWhenInvalid = sel.getAttribute('aria-invalid') === 'true' &&
				(sel.getAttribute('aria-describedby') || '').includes('rdr-preset-error') &&
				getComputedStyle(errEl).display === 'block';
			sel.value = prev;
			sel.options[0].disabled = true;
			sel.dispatchEvent(new Event('change', { bubbles: true }));
			const clearedWhenValid = sel.getAttribute('aria-invalid') === 'false' &&
				!(sel.getAttribute('aria-describedby') || '').includes('rdr-preset-error') &&
				getComputedStyle(errEl).display === 'none';
			selectCycleOK = shownWhenInvalid && clearedWhenValid;
		}
		const rings = sec ? [...sec.querySelectorAll('progress.rf-w33-ring')] : [];
		const ringsOK = rings.length === 3 && rings.every((r) => r.textContent === '' && r.hasAttribute('aria-valuetext'));
		const bars = sec ? [...sec.querySelectorAll('progress.rf-w31-progress')] : [];
		const barsOK = bars.length === 12 && bars.every((p) => p.labels?.length === 1 && p.textContent === '');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_RIDDERS_EXPONENTIAL_BRACKET_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_ASYMMETRIC_CURVATURE_NEAR_BUDGET_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_RIDDERS_BRACKET_OR_BUDGET_BREACH'),
			selectCycleOK,
			ringsOK,
			barsOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"selectCycleOK":true`,
		`"ringsOK":true`,
		`"barsOK":true`,
	} {
		if !strings.Contains(rdUI, want) {
			t.Fatalf("missing %s in RidderRoot UI check on /billing: %s", want, rdUI)
		}
	}
	saveShot("after-wave51-billing-ridderroot-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing ridderroot")

	// Mobile 390x844 captures + @container stacked proof header & table checks + zero horizontal overflow
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("tarjanlca-offline-section")
	stackedHeadMobile := cdp.evalString(t, `(() => {
		const head = document.querySelector('#tarjanlca-offline-section .rf-w47-proof-head');
		return String(Boolean(head && getComputedStyle(head).flexDirection === 'column'));
	})()`)
	if stackedHeadMobile != "true" {
		t.Fatalf("expected .rf-w47-proof-head to stack in column below @container (min-width: 440px) on 390x844")
	}
	saveShot("after-wave51-servers-tarjanlca-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers tarjanlca")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kirkpatrickseidel-bridge-section")
	saveShot("after-wave51-networking-kirkpatrickseidel-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking kirkpatrickseidel")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("idrs-sonneveld-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#idrs-sonneveld-section table.rf-w51-table-idrs');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Sonneveld IDR(s) table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave51-observability-idrs-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability idrs")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("ridderroot-exponential-section")
	saveShot("after-wave51-billing-ridderroot-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing ridderroot")

	cdp.assertZeroBrowserErrors(t)
}
