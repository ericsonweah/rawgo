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

func TestWave57RabinKarpSkipListZAlgorithmAndSimpsonQuad(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave57-admin@firstprinciplelab.test",
		"Rabin-Karp, Pugh SkipList, Gusfield Z-Box & Adaptive Simpson Architect",
		"FirstPrinciple#2026!",
		"First Principle 451-Primitive Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "rabinkarp-skiplist-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave57-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave57-cli")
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

	// Materialize and deploy a live NexosJs enterprise service onto HostAgent
	repoDir := filepath.Join(baseDir, "wave57-nexosjs-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave57-rabinkarp-skiplist-api", "fpl/wave57-rabinkarp-skiplist-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 57 RabinKarp, SkipList, ZAlgorithm & SimpsonQuad", "451 Primitives: Karp-Rabin, Pugh SkipList, Gusfield Z-Box (450th) & Adaptive Simpson")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "rabinkarp-skiplist-edge-service",
		Framework:       domain.FrameworkNexosJS,
		CompositionMode: "enterprise",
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
		Name:             "RabinKarp SkipList Prod",
		Kind:             "production",
		Domain:           "wave57.rkskip.local",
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
	// PILLAR 1: Karp-Rabin Modular Rolling-Hash (/servers + HostAgent)
	// =========================================================================
	rkBrkOut := runCLI("rabinkarp-tamper-drill", "--org-id", org.OrgID, "--name", "tamper-elf-rkp-v61")
	var rkBrk domain.RabinKarpProofRecord
	if err := json.Unmarshal([]byte(rkBrkOut), &rkBrk); err != nil {
		t.Fatalf("unmarshal rabinkarp-tamper-drill: %v\n%s", err, rkBrkOut)
	}
	if rkBrk.Verdict != "VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH" || rkBrk.GateRabinKarpSafe || !rkBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH on HostAgent, got %+v", rkBrk)
	}

	rkWrnOut := runCLI("rabinkarp-collision-drill", "--org-id", org.OrgID, "--name", "collision-drift-rkp-v61")
	var rkWrn domain.RabinKarpProofRecord
	if err := json.Unmarshal([]byte(rkWrnOut), &rkWrn); err != nil {
		t.Fatalf("unmarshal rabinkarp-collision-drill: %v\n%s", err, rkWrnOut)
	}
	if rkWrn.Verdict != "WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP" || !rkWrn.GateRabinKarpSafe || !rkWrn.HostAgentVerified {
		t.Fatalf("expected WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP on HostAgent, got %+v", rkWrn)
	}

	rkOKOut := runCLI("rabinkarp-certify", "--org-id", org.OrgID, "--name", "prod-mersenne61-rkp-v61")
	var rkOK domain.RabinKarpProofRecord
	if err := json.Unmarshal([]byte(rkOKOut), &rkOK); err != nil {
		t.Fatalf("unmarshal rabinkarp-certify: %v\n%s", err, rkOKOut)
	}
	if rkOK.Verdict != "CERTIFIED_RABIN_KARP_ROLLING_CLEAN" || !rkOK.GateRabinKarpSafe || !rkOK.HostAgentVerified || !rkOK.RollingHornerExactOK || !rkOK.LasVegasOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_RABIN_KARP_ROLLING_CLEAN on HostAgent, got %+v", rkOK)
	}
	rkListOut := runCLI("rabinkarp-list", "--org-id", org.OrgID)
	if !strings.Contains(rkListOut, rkOK.ProofID) || !strings.Contains(rkListOut, rkBrk.ProofID) {
		t.Fatalf("expected rabinkarp-list to include proofs:\n%s", rkListOut)
	}

	// =========================================================================
	// PILLAR 2: Pugh Probabilistic Multi-Level SkipList (/networking + HostAgent)
	// =========================================================================
	skBrkOut := runCLI("skiplist-chain-drill", "--org-id", org.OrgID, "--name", "collapsed-l1-skp-v61")
	var skBrk domain.SkipListProofRecord
	if err := json.Unmarshal([]byte(skBrkOut), &skBrk); err != nil {
		t.Fatalf("unmarshal skiplist-chain-drill: %v\n%s", err, skBrkOut)
	}
	if skBrk.Verdict != "VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH" || skBrk.GateSkipListSafe || !skBrk.HostAgentVerified {
		t.Fatalf("expected VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH on HostAgent, got %+v", skBrk)
	}

	skWrnOut := runCLI("skiplist-skew-drill", "--org-id", org.OrgID, "--name", "sparse-l2-skp-v61")
	var skWrn domain.SkipListProofRecord
	if err := json.Unmarshal([]byte(skWrnOut), &skWrn); err != nil {
		t.Fatalf("unmarshal skiplist-skew-drill: %v\n%s", err, skWrnOut)
	}
	if skWrn.Verdict != "WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP" || !skWrn.GateSkipListSafe || !skWrn.HostAgentVerified {
		t.Fatalf("expected WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP on HostAgent, got %+v", skWrn)
	}

	skOKOut := runCLI("skiplist-certify", "--org-id", org.OrgID, "--name", "prod-dyadic31-skp-v61")
	var skOK domain.SkipListProofRecord
	if err := json.Unmarshal([]byte(skOKOut), &skOK); err != nil {
		t.Fatalf("unmarshal skiplist-certify: %v\n%s", err, skOKOut)
	}
	if skOK.Verdict != "CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL" || !skOK.GateSkipListSafe || !skOK.HostAgentVerified || !skOK.TowerSubsetSortedOK || !skOK.ExpressSpeedupVerified {
		t.Fatalf("expected CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL on HostAgent, got %+v", skOK)
	}
	skListOut := runCLI("skiplist-list", "--org-id", org.OrgID)
	if !strings.Contains(skListOut, skOK.ProofID) || !strings.Contains(skListOut, skBrk.ProofID) {
		t.Fatalf("expected skiplist-list to include proofs:\n%s", skListOut)
	}

	// =========================================================================
	// PILLAR 3: Gusfield Z-Box [L,R] Motif Scanner [450th] (/observability)
	// =========================================================================
	zaBrkOut := runCLI("zalgorithm-cascade-drill", "--org-id", org.OrgID, "--name", "splitbrain-zal-v61")
	var zaBrk domain.ZAlgorithmScanRecord
	if err := json.Unmarshal([]byte(zaBrkOut), &zaBrk); err != nil {
		t.Fatalf("unmarshal zalgorithm-cascade-drill: %v\n%s", err, zaBrkOut)
	}
	if zaBrk.Verdict != "VIOLATED_ZBOX_ANOMALY_BURST_BREACH" || zaBrk.GateZAlgorithmSafe {
		t.Fatalf("expected VIOLATED_ZBOX_ANOMALY_BURST_BREACH, got %+v", zaBrk)
	}

	zaWrnOut := runCLI("zalgorithm-tandem-drill", "--org-id", org.OrgID, "--name", "tandem-jitter-zal-v61")
	var zaWrn domain.ZAlgorithmScanRecord
	if err := json.Unmarshal([]byte(zaWrnOut), &zaWrn); err != nil {
		t.Fatalf("unmarshal zalgorithm-tandem-drill: %v\n%s", err, zaWrnOut)
	}
	if zaWrn.Verdict != "WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP" || !zaWrn.GateZAlgorithmSafe {
		t.Fatalf("expected WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP, got %+v", zaWrn)
	}

	zaOKOut := runCLI("zalgorithm-scan", "--org-id", org.OrgID, "--name", "prod-gusfield-zbox-v61")
	var zaOK domain.ZAlgorithmScanRecord
	if err := json.Unmarshal([]byte(zaOKOut), &zaOK); err != nil {
		t.Fatalf("unmarshal zalgorithm-scan: %v\n%s", err, zaOKOut)
	}
	if zaOK.Verdict != "CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN" || !zaOK.GateZAlgorithmSafe || !zaOK.ZArrayExactVerified || !zaOK.LinearTwoNCompsVerified {
		t.Fatalf("expected CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN, got %+v", zaOK)
	}
	zaListOut := runCLI("zalgorithm-list", "--org-id", org.OrgID)
	if !strings.Contains(zaListOut, zaOK.ScanID) || !strings.Contains(zaListOut, zaBrk.ScanID) {
		t.Fatalf("expected zalgorithm-list to include scans:\n%s", zaListOut)
	}

	// =========================================================================
	// PILLAR 4: Lyness Adaptive Simpson SLA Integrator (/billing)
	// =========================================================================
	sqBrkOut := runCLI("simpsonquad-surge-drill", "--org-id", org.OrgID, "--name", "surge-740-smp-v61")
	var sqBrk domain.SimpsonQuadPlanRecord
	if err := json.Unmarshal([]byte(sqBrkOut), &sqBrk); err != nil {
		t.Fatalf("unmarshal simpsonquad-surge-drill: %v\n%s", err, sqBrkOut)
	}
	if sqBrk.Verdict != "VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH" || sqBrk.GateSimpsonSafe {
		t.Fatalf("expected VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH, got %+v", sqBrk)
	}

	sqWrnOut := runCLI("simpsonquad-spike-drill", "--org-id", org.OrgID, "--name", "spike-w025-smp-v61")
	var sqWrn domain.SimpsonQuadPlanRecord
	if err := json.Unmarshal([]byte(sqWrnOut), &sqWrn); err != nil {
		t.Fatalf("unmarshal simpsonquad-spike-drill: %v\n%s", err, sqWrnOut)
	}
	if sqWrn.Verdict != "WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP" || !sqWrn.GateSimpsonSafe {
		t.Fatalf("expected WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP, got %+v", sqWrn)
	}

	sqOKOut := runCLI("simpsonquad-solve", "--org-id", org.OrgID, "--name", "prod-4pool-smp-v61")
	var sqOK domain.SimpsonQuadPlanRecord
	if err := json.Unmarshal([]byte(sqOKOut), &sqOK); err != nil {
		t.Fatalf("unmarshal simpsonquad-solve: %v\n%s", err, sqOKOut)
	}
	if sqOK.Verdict != "CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL" || !sqOK.GateSimpsonSafe || !sqOK.AnalyticLorentzExactOK || !sqOK.AdaptiveMeshGainVerified {
		t.Fatalf("expected CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL, got %+v", sqOK)
	}
	sqListOut := runCLI("simpsonquad-list", "--org-id", org.OrgID)
	if !strings.Contains(sqListOut, sqOK.PlanID) || !strings.Contains(sqListOut, sqBrk.PlanID) {
		t.Fatalf("expected simpsonquad-list to include plans:\n%s", sqListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V61 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave57#RabinKarpSkipListZBoxSimpson451!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave57-dr-restored"), snapBytes, "Wave57#RabinKarpSkipListZBoxSimpson451!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableRabinKarpProofs,
		domain.TableSkipListProofs,
		domain.TableZAlgorithmScans,
		domain.TableSimpsonQuadPlans,
	} {
		if drRep.TableRowCounts[tbl] < 3 {
			t.Fatalf("expected >=3 rows restored in Wave 57 Migration v61 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave57-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /servers: Karp-Rabin + slider (--control-value + aria-valuetext) + single-line-overflow + physics-based-easing
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("rabinkarp-rolling-section")
	rkUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('rabinkarp-rolling-section');
		const slider = document.getElementById('rk-cap-slider');
		const out = document.getElementById('rk-cap-output');
		if (slider) {
			slider.value = '55';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const sliderSyncedOK = Boolean(
			slider &&
			slider.style.getPropertyValue('--control-value').trim() === '55' &&
			slider.getAttribute('aria-valuetext') === '55 pts' &&
			out?.textContent === '55 pts'
		);
		const fadeLbl = sec?.querySelector('.rf-w57-fade-label');
		const fadeCS = fadeLbl ? getComputedStyle(fadeLbl) : null;
		const fadeMaskOK = Boolean(fadeCS && fadeCS.overflowX === 'hidden' && fadeLbl.style.getPropertyValue('--w57-scroll-width') !== '');
		const springBtn = document.getElementById('rk-submit-btn');
		const springCS = springBtn ? getComputedStyle(springBtn) : null;
		const springOK = Boolean(
			springCS &&
			springCS.transitionProperty.includes('scale') &&
			!springCS.transitionProperty.includes('opacity') &&
			springCS.transitionTimingFunction.includes('linear')
		);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_RABIN_KARP_ROLLING_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			sliderSyncedOK,
			fadeMaskOK,
			springOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"sliderSyncedOK":true`,
		`"fadeMaskOK":true`,
		`"springOK":true`,
	} {
		if !strings.Contains(rkUI, want) {
			t.Fatalf("missing %s in RabinKarp UI check on /servers: %s", want, rkUI)
		}
	}
	saveShot("after-wave57-servers-rabinkarp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers rabinkarp")

	// 2. /networking: Pugh SkipList + express tower snap strip + HostAgent RPC
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("skiplist-pugh-section")
	skUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('skiplist-pugh-section');
		const strip = sec?.querySelector('.rf-w56-snap-strip');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH'),
			hasHostRPC: sec?.innerText.includes('HOST AGENT RPC'),
			snapOK: Boolean(strip && strip.getAttribute('tabindex') === '0'),
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"hasHostRPC":true`,
		`"snapOK":true`,
	} {
		if !strings.Contains(skUI, want) {
			t.Fatalf("missing %s in SkipList UI check on /networking: %s", want, skUI)
		}
	}
	saveShot("after-wave57-networking-skiplist-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking skiplist")

	// 3. /observability: 450th Primitive Gusfield Z-Box + responsive-table + accordion (--w57-toggle-all)
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("zalgorithm-gusfield-section")
	zaUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('zalgorithm-gusfield-section');
		const tbl = document.getElementById('zal-table-0');
		const sortBtn = tbl?.querySelector('thead th[data-sort-label="Comps / Byte"] button[command="--sort"]');
		sortBtn?.click();
		const acc = document.getElementById('zbox-motif-accordion-0');
		const toggleAllBtn = document.getElementById('zbox-toggle-all-0');
		const noHeadingInSummary = Array.from(acc?.querySelectorAll('summary') || []).every(
			(s) => !s.querySelector('h1,h2,h3,h4,h5,h6')
		);
		toggleAllBtn?.click();
		const allOpened = Array.from(acc?.querySelectorAll(':scope > details') || []).every((d) => d.open) &&
			toggleAllBtn?.getAttribute('aria-expanded') === 'true';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN'),
			hasWarn: sec?.innerText.includes('WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_ZBOX_ANOMALY_BURST_BREACH'),
			rowsCount: tbl ? tbl.querySelectorAll('tbody tr').length : 0,
			noHeadingInSummary,
			allOpened,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"rowsCount":6`,
		`"noHeadingInSummary":true`,
		`"allOpened":true`,
	} {
		if !strings.Contains(zaUI, want) {
			t.Fatalf("missing %s in ZAlgorithm UI check on /observability: %s", want, zaUI)
		}
	}
	time.Sleep(450 * time.Millisecond)
	saveShot("after-wave57-observability-zalgorithm-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability zalgorithm")

	// 4. /billing: Lyness Adaptive Simpson + slider + progress bars
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("simpsonquad-lyness-section")
	sqUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('simpsonquad-lyness-section');
		const slider = document.getElementById('smp-depth-slider');
		const out = document.getElementById('smp-depth-output');
		if (slider) {
			slider.value = '16';
			slider.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const depthSyncedOK = Boolean(
			slider &&
			slider.getAttribute('aria-valuetext') === '16 levels' &&
			out?.textContent === '16 levels'
		);
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_LYNESS_ADAPTIVE_SIMPSON_OPTIMAL'),
			hasWarn: sec?.innerText.includes('WARN_SIMPSON_SHARP_SPIKE_NEAR_CAP'),
			hasBreach: sec?.innerText.includes('VIOLATED_SIMPSON_SPIKE_BUDGET_BREACH'),
			depthSyncedOK,
		});
	})()`)
	for _, want := range []string{
		`"hasCertified":true`,
		`"hasWarn":true`,
		`"hasBreach":true`,
		`"depthSyncedOK":true`,
	} {
		if !strings.Contains(sqUI, want) {
			t.Fatalf("missing %s in SimpsonQuad UI check on /billing: %s", want, sqUI)
		}
	}
	time.Sleep(300 * time.Millisecond)
	saveShot("after-wave57-billing-simpsonquad-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing simpsonquad")

	// Mobile 390x844 captures + coarse pointer 44px touch targets + @container stacked Z-Box table
	cdp.setViewport(t, 390, 844, true)
	cdp.call(t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true})

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("rabinkarp-rolling-section")
	coarseTargetOK := cdp.evalString(t, `(() => {
		const btn = document.getElementById('rk-submit-btn');
		return String(Boolean(btn && btn.getBoundingClientRect().height >= 43.5));
	})()`)
	if coarseTargetOK != "true" {
		t.Fatalf("expected >=44px touch target under mobile coarse pointer on /servers rabinkarp")
	}
	saveShot("after-wave57-servers-rabinkarp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers rabinkarp")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("skiplist-pugh-section")
	saveShot("after-wave57-networking-skiplist-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking skiplist")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("zalgorithm-gusfield-section")
	stackedMobile := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#zalgorithm-gusfield-section table.rf-w57-table-zal');
		const thead = tbl?.querySelector('thead');
		return String(Boolean(thead && getComputedStyle(thead).display === 'none'));
	})()`)
	if stackedMobile != "true" {
		t.Fatalf("expected Z-Algorithm table to enter @container stacked card layout on 390x844")
	}
	saveShot("after-wave57-observability-zalgorithm-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability zalgorithm")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("simpsonquad-lyness-section")
	saveShot("after-wave57-billing-simpsonquad-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing simpsonquad")

	cdp.assertZeroBrowserErrors(t)
}
