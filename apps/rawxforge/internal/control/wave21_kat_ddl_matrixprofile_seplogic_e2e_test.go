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

func TestWave21NetKATPacketDDLHybridMatrixProfileAndSepLogic(t *testing.T) {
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
		"wave21-admin@firstprinciplelab.test",
		"NetKAT, dL Hybrid, MatrixProfile & SepLogic Architect",
		"FirstPrinciple#2026!",
		"First Principle Algebraic Systems Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "ddl-seplogic-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave21-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave21-cli")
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
	repoDir := filepath.Join(baseDir, "wave21-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave21-algebraic-api", "fpl/wave21-algebraic-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 21 NetKAT, dL, MatrixProfile & SepLogic", "Kleene Algebra with Tests, Hybrid ODE Safety, STOMP Discords & Separation Logic")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "algebraic-edge-service",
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
		Name:             "Algebraic Production",
		Kind:             "production",
		Domain:           "wave21.algebraic.local",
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
	// PILLAR 1: Kleene Algebra with Tests / NetKAT Packet Equivalence Prover (/networking)
	// =========================================================================
	katLoopOut := runCLI("kat-loop-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "vlan-hairpin-routing-cycle-drill",
	)
	var katLoop domain.KATPacketProofRecord
	if err := json.Unmarshal([]byte(katLoopOut), &katLoop); err != nil {
		t.Fatalf("unmarshal kat-loop-drill: %v\n%s", err, katLoopOut)
	}
	if katLoop.Verdict != "BLOCKED_FORWARDING_LOOP_DETECTED" || katLoop.LoopFree || katLoop.GatePassed || len(katLoop.WitnessTrace) == 0 {
		t.Fatalf("expected BLOCKED_FORWARDING_LOOP_DETECTED with witness, got %+v", katLoop)
	}

	katBypassOut := runCLI("kat-bypass-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "grpc-guest-egress-bypass-drill",
	)
	var katBypass domain.KATPacketProofRecord
	if err := json.Unmarshal([]byte(katBypassOut), &katBypass); err != nil {
		t.Fatalf("unmarshal kat-bypass-drill: %v\n%s", err, katBypassOut)
	}
	if katBypass.Verdict != "INEQUIVALENT_PACKET_WITNESS_FOUND" || katBypass.BisimilarEquivalent || katBypass.WaypointIsolated {
		t.Fatalf("expected INEQUIVALENT_PACKET_WITNESS_FOUND, got %+v", katBypass)
	}

	katOKOut := runCLI("kat-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "prod-zero-trust-vlan-refactor-v25",
	)
	var katOK domain.KATPacketProofRecord
	if err := json.Unmarshal([]byte(katOKOut), &katOK); err != nil {
		t.Fatalf("unmarshal kat-verify OK: %v\n%s", err, katOKOut)
	}
	if katOK.Verdict != "EQUIVALENT_LOOP_FREE_CERTIFIED" || !katOK.GatePassed || !katOK.BisimilarEquivalent || !katOK.LoopFree {
		t.Fatalf("expected EQUIVALENT_LOOP_FREE_CERTIFIED, got %+v", katOK)
	}
	katListOut := runCLI("kat-list", "--org-id", org.OrgID)
	if !strings.Contains(katListOut, katOK.ProofID) || !strings.Contains(katListOut, katLoop.ProofID) {
		t.Fatalf("expected kat-list to include proofs:\n%s", katListOut)
	}

	// =========================================================================
	// PILLAR 2: Differential Dynamic Logic (dL) Hybrid Safety Prover (/servers)
	// =========================================================================
	ddlOverOut := runCLI("ddl-overshoot-drill",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "sluggish-polling-overshoot-drill",
	)
	var ddlOver domain.DDLHybridProofRecord
	if err := json.Unmarshal([]byte(ddlOverOut), &ddlOver); err != nil {
		t.Fatalf("unmarshal ddl-overshoot-drill: %v\n%s", err, ddlOverOut)
	}
	if ddlOver.Verdict != "UNSAFE_CONTINUOUS_THERMAL_BREACH" || ddlOver.GateAllowed || !ddlOver.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified UNSAFE_CONTINUOUS_THERMAL_BREACH, got %+v", ddlOver)
	}

	ddlOKOut := runCLI("ddl-verify",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--name", "prod-dvfs-thermal-envelope-v25",
		"--setpoint-c", "75",
	)
	var ddlOK domain.DDLHybridProofRecord
	if err := json.Unmarshal([]byte(ddlOKOut), &ddlOK); err != nil {
		t.Fatalf("unmarshal ddl-verify OK: %v\n%s", err, ddlOKOut)
	}
	if ddlOK.Verdict != "CERTIFIED_HYBRID_INVARIANT_SAFE" || !ddlOK.GateAllowed || !ddlOK.HostAgentVerified || !ddlOK.DifferentialBarrierValid {
		t.Fatalf("expected HostAgent-verified CERTIFIED_HYBRID_INVARIANT_SAFE, got %+v", ddlOK)
	}
	ddlListOut := runCLI("ddl-list", "--org-id", org.OrgID)
	if !strings.Contains(ddlListOut, ddlOK.ProofID) || !strings.Contains(ddlListOut, ddlOver.ProofID) {
		t.Fatalf("expected ddl-list to include proofs:\n%s", ddlListOut)
	}

	// =========================================================================
	// PILLAR 3: Matrix Profile / STOMP Subsequence Motif & Discord Detector (/observability)
	// =========================================================================
	mpNomOut := runCLI("matrixprofile-detect",
		"--org-id", org.OrgID,
		"--label", "nominal-diurnal-carrier-v25",
		"--window-m", "20",
	)
	var mpNom domain.MatrixProfileDiscordRecord
	if err := json.Unmarshal([]byte(mpNomOut), &mpNom); err != nil {
		t.Fatalf("unmarshal matrixprofile-detect nominal: %v\n%s", err, mpNomOut)
	}
	if mpNom.Verdict != "WAVEFORM_MOTIF_REGULAR_NOMINAL" || mpNom.DiscordDetected || !mpNom.ProfileExactVerified {
		t.Fatalf("expected verified WAVEFORM_MOTIF_REGULAR_NOMINAL, got %+v", mpNom)
	}

	mpGCOut := runCLI("matrixprofile-discord-drill",
		"--org-id", org.OrgID,
		"--label", "amplitude-masked-gc-sawtooth-v25",
		"--preset", "amplitude_masked_gc_stall_discord",
	)
	var mpGC domain.MatrixProfileDiscordRecord
	if err := json.Unmarshal([]byte(mpGCOut), &mpGC); err != nil {
		t.Fatalf("unmarshal matrixprofile-discord-drill: %v\n%s", err, mpGCOut)
	}
	if mpGC.Verdict != "ANOMALY_SUBSEQUENCE_DISCORD_DETECTED" || !mpGC.DiscordDetected || !mpGC.StaticThresholdEvaded || !mpGC.ProfileExactVerified {
		t.Fatalf("expected ANOMALY_SUBSEQUENCE_DISCORD_DETECTED with StaticThresholdEvaded, got %+v", mpGC)
	}
	mpListOut := runCLI("matrixprofile-list", "--org-id", org.OrgID)
	if !strings.Contains(mpListOut, mpGC.AnalysisID) || !strings.Contains(mpListOut, mpNom.AnalysisID) {
		t.Fatalf("expected matrixprofile-list to include scans:\n%s", mpListOut)
	}

	// =========================================================================
	// PILLAR 4: Separation Logic / Heap-Frame Resource Ownership Verifier (/deployments)
	// =========================================================================
	sepAliasOut := runCLI("seplogic-alias-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "aliased-shm-socket-drill",
	)
	var sepAlias domain.SepLogicFrameProofRecord
	if err := json.Unmarshal([]byte(sepAliasOut), &sepAlias); err != nil {
		t.Fatalf("unmarshal seplogic-alias-drill: %v\n%s", err, sepAliasOut)
	}
	if sepAlias.Verdict != "BLOCKED_SPATIAL_ALIASING_COLLISION" || sepAlias.DisjointConjunctionValid || !sepAlias.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified BLOCKED_SPATIAL_ALIASING_COLLISION, got %+v", sepAlias)
	}

	sepOKOut := runCLI("seplogic-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "prod-colocated-disjoint-frame-v25",
	)
	var sepOK domain.SepLogicFrameProofRecord
	if err := json.Unmarshal([]byte(sepOKOut), &sepOK); err != nil {
		t.Fatalf("unmarshal seplogic-verify OK: %v\n%s", err, sepOKOut)
	}
	if sepOK.Verdict != "CERTIFIED_DISJOINT_HEAP_FRAME" || !sepOK.GatePassed || !sepOK.FrameRulePreserved || !sepOK.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified CERTIFIED_DISJOINT_HEAP_FRAME, got %+v", sepOK)
	}
	sepListOut := runCLI("seplogic-list", "--org-id", org.OrgID)
	if !strings.Contains(sepListOut, sepOK.ProofID) || !strings.Contains(sepListOut, sepAlias.ProofID) {
		t.Fatalf("expected seplogic-list to include proofs:\n%s", sepListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V25 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave21#NetKATDDLMatrixSepLogic!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave21-dr-restored"), snapBytes, "Wave21#NetKATDDLMatrixSepLogic!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableKATPacketProofs,
		domain.TableDDLHybridProofs,
		domain.TableMatrixProfileDiscords,
		domain.TableSepLogicFrameProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 21 Migration v25 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave21-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: NetKAT Packet Equivalence + .rf-deferred-section + .rf-accordion [command="--toggle-all"]
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	// Verify content-visibility: auto + keyboard focusability BEFORE scrolling!
	katPreScroll := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kat-packet-section');
		const cs = sec ? getComputedStyle(sec) : null;
		const input = document.getElementById('kat-pipeline-name');
		input?.focus();
		return JSON.stringify({
			contentVisAuto: cs?.contentVisibility === 'auto',
			intrinsicSet: Boolean(cs && cs.containIntrinsicBlockSize && cs.containIntrinsicBlockSize !== 'none'),
			keyboardFocusable: document.activeElement === input,
		});
	})()`)
	if !strings.Contains(katPreScroll, `"contentVisAuto":true`) ||
		!strings.Contains(katPreScroll, `"intrinsicSet":true`) ||
		!strings.Contains(katPreScroll, `"keyboardFocusable":true`) {
		t.Fatalf("unexpected deferred-rendering / keyboard state on /networking: %s", katPreScroll)
	}
	scrollSection("kat-packet-section")
	cdp.evalString(t, `(() => {
		const toggleBtn = document.querySelector('#kat-packet-section button[command="--toggle-all"]');
		if (toggleBtn) toggleBtn.click();
		return '';
	})()`)
	time.Sleep(320 * time.Millisecond)
	katUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('kat-packet-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		const accId = toggleBtn?.getAttribute('commandfor');
		const acc = accId ? document.getElementById(accId) : null;
		const summariesHaveNoHeadings = [...(sec?.querySelectorAll('summary') || [])].every((s) => !s.querySelector('h1,h2,h3,h4,h5,h6'));
		const allExpanded = acc ? [...acc.querySelectorAll(':scope > details')].every((d) => d.open) : false;
		const btnExpandedAttr = toggleBtn?.getAttribute('aria-expanded') === 'true';
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('EQUIVALENT_LOOP_FREE_CERTIFIED'),
			hasWitness: sec?.innerText.includes('INEQUIVALENT_PACKET_WITNESS_FOUND'),
			summariesHaveNoHeadings,
			allExpanded,
			btnExpandedAttr,
		});
	})()`)
	if !strings.Contains(katUI, `"hasCertified":true`) ||
		!strings.Contains(katUI, `"hasWitness":true`) ||
		!strings.Contains(katUI, `"summariesHaveNoHeadings":true`) ||
		!strings.Contains(katUI, `"allExpanded":true`) ||
		!strings.Contains(katUI, `"btnExpandedAttr":true`) {
		t.Fatalf("unexpected NetKAT UI / accordion state on /networking: %s", katUI)
	}
	saveShot("after-wave21-networking-kat-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking kat")

	// 2. /servers: dL Hybrid Safety + .rf-range-slider live input sync & POST submission!
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ddl-hybrid-section")
	sliderSync := cdp.evalString(t, `(() => {
		const sl = document.getElementById('ddl-setpoint-slider');
		const out = document.querySelector('output[data-slider-for="ddl-setpoint-slider"]');
		if (!sl || !out) return '';
		sl.value = '72';
		sl.dispatchEvent(new Event('input', { bubbles: true }));
		return JSON.stringify({
			ctrlVal: sl.style.getPropertyValue('--control-value'),
			ariaValText: sl.getAttribute('aria-valuetext'),
			outText: out.textContent,
		});
	})()`)
	if !strings.Contains(sliderSync, `"ctrlVal":"72"`) ||
		!strings.Contains(sliderSync, `"ariaValText":"72°C"`) ||
		!strings.Contains(sliderSync, `"outText":"72°C"`) {
		t.Fatalf("unexpected range slider sync state on /servers: %s", sliderSync)
	}
	saveShot("after-wave21-servers-ddl-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers ddl")

	// 3. /observability: Matrix Profile STOMP + .rf-range-slider + StaticCeilingEvaded badge
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("matrixprofile-stomp-section")
	mpUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('matrixprofile-stomp-section');
		const sl = document.getElementById('mp-window-slider');
		if (sl) {
			sl.value = '24';
			sl.dispatchEvent(new Event('input', { bubbles: true }));
		}
		const out = document.querySelector('output[data-slider-for="mp-window-slider"]');
		return JSON.stringify({
			hasDiscord: sec?.innerText.includes('ANOMALY_SUBSEQUENCE_DISCORD_DETECTED'),
			hasNominal: sec?.innerText.includes('WAVEFORM_MOTIF_REGULAR_NOMINAL'),
			hasCeilingEvaded: sec?.innerText.includes('Static 55ms Ceiling Evaded'),
			sliderOut: out?.textContent,
		});
	})()`)
	if !strings.Contains(mpUI, `"hasDiscord":true`) ||
		!strings.Contains(mpUI, `"hasNominal":true`) ||
		!strings.Contains(mpUI, `"hasCeilingEvaded":true`) ||
		!strings.Contains(mpUI, `"sliderOut":"24 samples"`) {
		t.Fatalf("unexpected Matrix Profile UI / slider state on /observability: %s", mpUI)
	}
	saveShot("after-wave21-observability-matrixprofile-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability matrixprofile")

	// 4. /deployments: Separation Logic Heap-Frame Verifier + Accordion toggle-all
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("seplogic-frame-section")
	cdp.evalString(t, `(() => {
		const toggleBtn = document.querySelector('#seplogic-frame-section button[command="--toggle-all"]');
		if (toggleBtn) toggleBtn.click();
		return '';
	})()`)
	time.Sleep(320 * time.Millisecond)
	sepUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('seplogic-frame-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		return JSON.stringify({
			hasCertified: sec?.innerText.includes('CERTIFIED_DISJOINT_HEAP_FRAME'),
			hasAliasingBlocked: sec?.innerText.includes('BLOCKED_SPATIAL_ALIASING_COLLISION'),
			hasMagicWand: sec?.innerText.includes('LiveEdgeFrame'),
			expanded: toggleBtn?.getAttribute('aria-expanded') === 'true',
		});
	})()`)
	if !strings.Contains(sepUI, `"hasCertified":true`) ||
		!strings.Contains(sepUI, `"hasAliasingBlocked":true`) ||
		!strings.Contains(sepUI, `"hasMagicWand":true`) ||
		!strings.Contains(sepUI, `"expanded":true`) {
		t.Fatalf("unexpected Separation Logic UI state on /deployments: %s", sepUI)
	}
	saveShot("after-wave21-deployments-seplogic-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments seplogic")

	// Mobile 390x844 captures + zero horizontal overflow across all 4 Wave 21 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("kat-packet-section")
	saveShot("after-wave21-networking-kat-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking kat")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("ddl-hybrid-section")
	saveShot("after-wave21-servers-ddl-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers ddl")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("matrixprofile-stomp-section")
	saveShot("after-wave21-observability-matrixprofile-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability matrixprofile")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("seplogic-frame-section")
	saveShot("after-wave21-deployments-seplogic-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments seplogic")

	cdp.assertZeroBrowserErrors(t)
}
