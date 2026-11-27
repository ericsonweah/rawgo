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

func TestWave19AbsInterpGuardrailsGarbledSLASketchDDoSAndDatalogAuthz(t *testing.T) {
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
		"wave19-admin@firstprinciplelab.test",
		"AbsInterp, Garbled Circuits, Sketch & Datalog Architect",
		"FirstPrinciple#2026!",
		"First Principle Deductive Assurance Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "garbled-sketch-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave19-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave19-cli")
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
	repoDir := filepath.Join(baseDir, "wave19-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave19-deductive-api", "fpl/wave19-deductive-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 19 AbsInterp, Garbled, Sketch & Datalog", "Abstract Interpretation, Garbled SLA Auctions, DDoS Sketches & Deductive Authz")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "deductive-edge-gateway",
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
		Name:             "Deductive Production",
		Kind:             "production",
		Domain:           "wave19.deductive.local",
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
	// PILLAR 1: Abstract Interpretation & Numerical Interval Guardrail Verifier (/deployments)
	// =========================================================================
	absDivOut := runCLI("absinterp-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "unclamped-zero-divisor-drill",
		"--preset", "unclamped_zero_divisor_autoscaler",
	)
	var absDiv domain.AbsInterpGuardrailProofRecord
	if err := json.Unmarshal([]byte(absDivOut), &absDiv); err != nil {
		t.Fatalf("unmarshal absinterp-verify div: %v\n%s", err, absDivOut)
	}
	if absDiv.Verdict != "BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED" || absDiv.GatePassed || absDiv.DivisionByZeroSafe {
		t.Fatalf("expected BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED, got %+v", absDiv)
	}

	absOscOut := runCLI("absinterp-verify",
		"--org-id", org.OrgID,
		"--name", "bang-bang-gain-drill",
		"--preset", "oscillating_gain_instability",
	)
	var absOsc domain.AbsInterpGuardrailProofRecord
	if err := json.Unmarshal([]byte(absOscOut), &absOsc); err != nil {
		t.Fatalf("unmarshal absinterp-verify osc: %v\n%s", err, absOscOut)
	}
	if absOsc.Verdict != "BLOCKED_OSCILLATION_RISK" || absOsc.GatePassed || absOsc.OscillationFree {
		t.Fatalf("expected BLOCKED_OSCILLATION_RISK, got %+v", absOsc)
	}

	absOKOut := runCLI("absinterp-verify",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "prod-hysteresis-autoscaler-v23",
		"--preset", "clamped_hysteresis_autoscaler",
	)
	var absOK domain.AbsInterpGuardrailProofRecord
	if err := json.Unmarshal([]byte(absOKOut), &absOK); err != nil {
		t.Fatalf("unmarshal absinterp-verify OK: %v\n%s", err, absOKOut)
	}
	if absOK.Verdict != "PROVEN_BOUNDED_STABLE" || !absOK.GatePassed || absOK.SafetyScorePct != 100 || !absOK.ConservationProven {
		t.Fatalf("expected PROVEN_BOUNDED_STABLE 100%%, got %+v", absOK)
	}
	absListOut := runCLI("absinterp-list", "--org-id", org.OrgID)
	if !strings.Contains(absListOut, absOK.ProofID) || !strings.Contains(absListOut, absDiv.ProofID) {
		t.Fatalf("expected absinterp-list to include proofs:\n%s", absListOut)
	}

	// =========================================================================
	// PILLAR 2: Garbled Circuits / Yao Millionaires Multi-Cloud SLA Reserve Auction (/servers)
	// =========================================================================
	gcTamperOut := runCLI("garbled-tamper-drill",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--label", "forged-wire-label-drill",
	)
	var gcTamper domain.GarbledSLAAuctionRecord
	if err := json.Unmarshal([]byte(gcTamperOut), &gcTamper); err != nil {
		t.Fatalf("unmarshal garbled-tamper-drill: %v\n%s", err, gcTamperOut)
	}
	if gcTamper.Verdict != "TAMPERED_WIRE_REJECTED" || gcTamper.AuthenticDecodeOK || !gcTamper.HostAgentVerified {
		t.Fatalf("expected HostAgent-verified TAMPERED_WIRE_REJECTED, got %+v", gcTamper)
	}

	gcRejOut := runCLI("garbled-auction",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--label", "sub-reserve-collusion-drill",
		"--preset", "sub_reserve_collusion_reject",
	)
	var gcRej domain.GarbledSLAAuctionRecord
	if err := json.Unmarshal([]byte(gcRejOut), &gcRej); err != nil {
		t.Fatalf("unmarshal garbled-auction reject: %v\n%s", err, gcRejOut)
	}
	if gcRej.Verdict != "REJECTED_EXCEEDS_PRIVATE_RESERVE" || gcRej.ReserveCleared || gcRej.ClearedEffectiveCents != 0 {
		t.Fatalf("expected REJECTED_EXCEEDS_PRIVATE_RESERVE with zeroed price, got %+v", gcRej)
	}

	gcClearOut := runCLI("garbled-auction",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--label", "baremetal-sla-reserve-clear-v23",
		"--preset", "competitive_baremetal_reserve_clear",
	)
	var gcClear domain.GarbledSLAAuctionRecord
	if err := json.Unmarshal([]byte(gcClearOut), &gcClear); err != nil {
		t.Fatalf("unmarshal garbled-auction clear: %v\n%s", err, gcClearOut)
	}
	if gcClear.Verdict != "CLEARED_PRIVATE_RESERVE" || !gcClear.ReserveCleared || !gcClear.HostAgentVerified ||
		gcClear.WinningProviderID != "equinix-metal-m3-large" || gcClear.ClearedEffectiveCents != 154 || gcClear.LosingBidsRedacted != 2 {
		t.Fatalf("expected HostAgent-verified CLEARED_PRIVATE_RESERVE, got %+v", gcClear)
	}
	// Verify losing provider raw bids (e.g. 173 or 162) never appear in cleartext JSON!
	if strings.Contains(gcClearOut, `"173"`) || strings.Contains(gcClearOut, `: 173`) {
		t.Fatalf("garbled auction leaked losing provider bid in JSON:\n%s", gcClearOut)
	}
	gcListOut := runCLI("garbled-list", "--org-id", org.OrgID)
	if !strings.Contains(gcListOut, gcClear.AuctionID) || !strings.Contains(gcListOut, gcTamper.AuctionID) {
		t.Fatalf("expected garbled-list to include rounds:\n%s", gcListOut)
	}

	// =========================================================================
	// PILLAR 3: Streaming Count-Min / HyperLogLog DDoS Sketch Telemetry (/networking)
	// =========================================================================
	skCleanOut := runCLI("sketch-ddos-scan",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--label", "organic-zipf-baseline",
	)
	var skClean domain.SketchDDoSTelemetryRecord
	if err := json.Unmarshal([]byte(skCleanOut), &skClean); err != nil {
		t.Fatalf("unmarshal sketch-ddos-scan: %v\n%s", err, skCleanOut)
	}
	if skClean.Verdict != "NOMINAL_SUBLINEAR_CLEAN" || skClean.MitigationTriggered || !strings.Contains(skClean.HostAgentObserved, ha.HostID) {
		t.Fatalf("expected HostAgent-observed NOMINAL_SUBLINEAR_CLEAN, got %+v", skClean)
	}

	skCarpetOut := runCLI("sketch-carpet-drill",
		"--org-id", org.OrgID,
		"--label", "botnet-3400-ip-carpet-scan",
	)
	var skCarpet domain.SketchDDoSTelemetryRecord
	if err := json.Unmarshal([]byte(skCarpetOut), &skCarpet); err != nil {
		t.Fatalf("unmarshal sketch-carpet-drill: %v\n%s", err, skCarpetOut)
	}
	if skCarpet.Verdict != "MITIGATED_CARDINALITY_SURGE" || !skCarpet.MitigationTriggered || skCarpet.HLLDistinctSourceIPs < 2500 {
		t.Fatalf("expected MITIGATED_CARDINALITY_SURGE, got %+v", skCarpet)
	}

	skFloodOut := runCLI("sketch-flood-drill",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--label", "asn49981-syn-amplification-flood",
	)
	var skFlood domain.SketchDDoSTelemetryRecord
	if err := json.Unmarshal([]byte(skFloodOut), &skFlood); err != nil {
		t.Fatalf("unmarshal sketch-flood-drill: %v\n%s", err, skFloodOut)
	}
	if skFlood.Verdict != "MITIGATED_VOLUMETRIC_HEAVY_HITTER" || !skFlood.MitigationTriggered || skFlood.BlockedCuckooCount < 1 {
		t.Fatalf("expected MITIGATED_VOLUMETRIC_HEAVY_HITTER with Cuckoo fingerprint, got %+v", skFlood)
	}
	skListOut := runCLI("sketch-list", "--org-id", org.OrgID)
	if !strings.Contains(skListOut, skFlood.TelemetryID) || !strings.Contains(skListOut, skClean.TelemetryID) {
		t.Fatalf("expected sketch-list to include scans:\n%s", skListOut)
	}

	// =========================================================================
	// PILLAR 4: Datalog / Semi-Naive Deductive Authorization & Provenance (/organizations)
	// =========================================================================
	dlDenyOut := runCLI("datalog-deny-drill",
		"--org-id", org.OrgID,
		"--preset", "sod_toxic_combination_block",
	)
	var dlDeny domain.DatalogAuthzProofRecord
	if err := json.Unmarshal([]byte(dlDenyOut), &dlDeny); err != nil {
		t.Fatalf("unmarshal datalog-deny-drill: %v\n%s", err, dlDenyOut)
	}
	if dlDeny.Verdict != "DENY_SOD_CONFLICT" || dlDeny.Authorized || len(dlDeny.BlockingNegationReasons) == 0 {
		t.Fatalf("expected DENY_SOD_CONFLICT, got %+v", dlDeny)
	}

	dlSuspOut := runCLI("datalog-deny-drill",
		"--org-id", org.OrgID,
		"--preset", "suspended_principal_stratified_deny",
	)
	var dlSusp domain.DatalogAuthzProofRecord
	if err := json.Unmarshal([]byte(dlSuspOut), &dlSusp); err != nil {
		t.Fatalf("unmarshal datalog-deny-drill suspended: %v\n%s", err, dlSuspOut)
	}
	if dlSusp.Verdict != "DENY_STRATIFIED_NEGATION" || dlSusp.Authorized {
		t.Fatalf("expected DENY_STRATIFIED_NEGATION, got %+v", dlSusp)
	}

	dlAllowOut := runCLI("datalog-prove",
		"--org-id", org.OrgID,
		"--label", "prod-payments-jit-provenance-v23",
		"--preset", "transitive_jit_delegation_allow",
	)
	var dlAllow domain.DatalogAuthzProofRecord
	if err := json.Unmarshal([]byte(dlAllowOut), &dlAllow); err != nil {
		t.Fatalf("unmarshal datalog-prove: %v\n%s", err, dlAllowOut)
	}
	if dlAllow.Verdict != "ALLOW_PROVENANCE_CERTIFIED" || !dlAllow.Authorized ||
		len(dlAllow.MinimalWitnessSets) != 2 || len(dlAllow.MinimalRevocationCuts) == 0 {
		t.Fatalf("expected ALLOW_PROVENANCE_CERTIFIED with 2 minimal witnesses and Berge cuts, got %+v", dlAllow)
	}
	dlListOut := runCLI("datalog-list", "--org-id", org.OrgID)
	if !strings.Contains(dlListOut, dlAllow.EvaluationID) || !strings.Contains(dlListOut, dlDeny.EvaluationID) {
		t.Fatalf("expected datalog-list to include proofs:\n%s", dlListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V23 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave19#AbsInterpGarbledSketchDatalog!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave19-dr-restored"), snapBytes, "Wave19#AbsInterpGarbledSketchDatalog!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableAbsInterpGuardrailProofs,
		domain.TableGarbledSLAAuctions,
		domain.TableSketchDDoSTelemetry,
		domain.TableDatalogAuthzProofs,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 19 Migration v23 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave19-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /deployments: Abstract Interpretation + progress-ring + tabs (focusgroup="tablist nomemory" + hidden="until-found")
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("absinterp-guardrails-section")
	absUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('absinterp-guardrails-section');
		const ring = sec?.querySelector('progress.rf-progress-ring');
		const ringCenter = sec?.querySelector('.rf-progress-ring-content');
		const tabWidget = sec?.querySelector('[data-rf-tabs]');
		const tablist = tabWidget?.querySelector('[focusgroup~="tablist"]');
		const tabs = tablist ? [...tablist.querySelectorAll('[role="tab"]')] : [];
		const panels = tabWidget ? [...tabWidget.querySelectorAll(':scope > [role="tabpanel"]')] : [];

		const panelPadZero = panels.every((p) => getComputedStyle(p).paddingTop === '0px' && getComputedStyle(p).borderTopWidth === '0px');
		const noAriaControls = tabs.every((t) => !t.hasAttribute('aria-controls'));
		const secondInitiallyUntilFound = panels[1]?.getAttribute('hidden') === 'until-found';

		// Switch to second tab ("Widened & Narrowed Intervals") and verify focusgroupstart + hidden="until-found"
		if (tabs[1]) tabs[1].click();
		const switchedSelected = tabs[1]?.getAttribute('aria-selected') === 'true' && tabs[1]?.hasAttribute('focusgroupstart');
		const firstNowUntilFound = panels[0]?.getAttribute('hidden') === 'until-found';

		return JSON.stringify({
			hasProvenStable: sec?.innerText.includes('PROVEN_BOUNDED_STABLE'),
			hasDivZeroBlocked: sec?.innerText.includes('BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED'),
			ringValid: Boolean(ring && ring.textContent === '' && ring.hasAttribute('aria-valuetext')),
			centerAriaHidden: ringCenter?.getAttribute('aria-hidden') === 'true',
			panelPadZero,
			noAriaControls,
			secondInitiallyUntilFound,
			switchedSelected,
			firstNowUntilFound,
		});
	})()`)
	if !strings.Contains(absUI, `"hasProvenStable":true`) ||
		!strings.Contains(absUI, `"hasDivZeroBlocked":true`) ||
		!strings.Contains(absUI, `"ringValid":true`) ||
		!strings.Contains(absUI, `"centerAriaHidden":true`) ||
		!strings.Contains(absUI, `"panelPadZero":true`) ||
		!strings.Contains(absUI, `"noAriaControls":true`) ||
		!strings.Contains(absUI, `"secondInitiallyUntilFound":true`) ||
		!strings.Contains(absUI, `"switchedSelected":true`) ||
		!strings.Contains(absUI, `"firstNowUntilFound":true`) {
		t.Fatalf("unexpected AbsInterp UI / tabs / progress-ring state on /deployments: %s", absUI)
	}
	saveShot("after-wave19-deployments-absinterp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments absinterp")

	// 2. /servers: Garbled Circuits SLA Reserve Auction + progress-ring + responsive-table (sticky row headers)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("garbled-sla-section")
	gcUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('garbled-sla-section');
		const wrapper = sec?.querySelector('.table-wrapper');
		const rowTh = wrapper?.querySelector('tbody th[scope="row"]');
		const ring = sec?.querySelector('progress.rf-progress-ring');
		return JSON.stringify({
			hasCleared: sec?.innerText.includes('CLEARED_PRIVATE_RESERVE'),
			hasRejected: sec?.innerText.includes('REJECTED_EXCEEDS_PRIVATE_RESERVE'),
			hasTamperRejected: sec?.innerText.includes('TAMPERED_WIRE_REJECTED'),
			hasSealedZeroLeak: sec?.innerText.includes('SEALED_ZERO_LEAK'),
			wrapperRegionFocusable: wrapper?.getAttribute('role') === 'region' && wrapper?.getAttribute('tabindex') === '0',
			rowThSticky: Boolean(rowTh && getComputedStyle(rowTh).position === 'sticky'),
			ringEmpty: Boolean(ring && ring.textContent === ''),
		});
	})()`)
	if !strings.Contains(gcUI, `"hasCleared":true`) ||
		!strings.Contains(gcUI, `"hasRejected":true`) ||
		!strings.Contains(gcUI, `"hasTamperRejected":true`) ||
		!strings.Contains(gcUI, `"hasSealedZeroLeak":true`) ||
		!strings.Contains(gcUI, `"wrapperRegionFocusable":true`) ||
		!strings.Contains(gcUI, `"rowThSticky":true`) ||
		!strings.Contains(gcUI, `"ringEmpty":true`) {
		t.Fatalf("unexpected Garbled SLA UI / progress-ring / responsive-table state on /servers: %s", gcUI)
	}
	saveShot("after-wave19-servers-garbled-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers garbled")

	// 3. /networking: Streaming Count-Min / HyperLogLog DDoS Sketch Telemetry + progress-ring + responsive-table
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sketch-ddos-section")
	skUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('sketch-ddos-section');
		const ring = sec?.querySelector('progress.rf-progress-ring');
		const rowTh = sec?.querySelector('.rf-table-sticky-rows tbody th[scope="row"]');
		return JSON.stringify({
			hasVolumetric: sec?.innerText.includes('MITIGATED_VOLUMETRIC_HEAVY_HITTER'),
			hasCarpet: sec?.innerText.includes('MITIGATED_CARDINALITY_SURGE'),
			hasNominal: sec?.innerText.includes('NOMINAL_SUBLINEAR_CLEAN'),
			ringValid: Boolean(ring && ring.textContent === '' && Number(ring.getAttribute('value')) >= 80),
			rowThSticky: Boolean(rowTh && getComputedStyle(rowTh).position === 'sticky'),
		});
	})()`)
	if !strings.Contains(skUI, `"hasVolumetric":true`) ||
		!strings.Contains(skUI, `"hasCarpet":true`) ||
		!strings.Contains(skUI, `"hasNominal":true`) ||
		!strings.Contains(skUI, `"ringValid":true`) ||
		!strings.Contains(skUI, `"rowThSticky":true`) {
		t.Fatalf("unexpected Sketch DDoS UI state on /networking: %s", skUI)
	}
	saveShot("after-wave19-networking-sketch-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking sketch")

	// 4. /organizations: Datalog Deductive Authorization & Provenance + tabs + Berge minimal revocation cuts
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("datalog-authz-section")
	dlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('datalog-authz-section');
		const tabWidget = sec?.querySelector('[data-rf-tabs]');
		const tabs = tabWidget ? [...tabWidget.querySelectorAll('[role="tab"]')] : [];
		return JSON.stringify({
			hasAllowProvenance: sec?.innerText.includes('ALLOW_PROVENANCE_CERTIFIED'),
			hasDenyNegation: sec?.innerText.includes('DENY_STRATIFIED_NEGATION'),
			hasDenySoD: sec?.innerText.includes('DENY_SOD_CONFLICT'),
			hasRevokeCuts: sec?.innerText.includes('revoke('),
			tabCount: tabs.length,
		});
	})()`)
	if !strings.Contains(dlUI, `"hasAllowProvenance":true`) ||
		!strings.Contains(dlUI, `"hasDenyNegation":true`) ||
		!strings.Contains(dlUI, `"hasDenySoD":true`) ||
		!strings.Contains(dlUI, `"hasRevokeCuts":true`) ||
		!strings.Contains(dlUI, `"tabCount":2`) {
		t.Fatalf("unexpected Datalog Provenance UI state on /organizations: %s", dlUI)
	}
	saveShot("after-wave19-organizations-datalog-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations datalog")

	// Mobile 390x844 captures + @container stacked responsive-table verification across all 4 Wave 19 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("absinterp-guardrails-section")
	saveShot("after-wave19-deployments-absinterp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments absinterp")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("garbled-sla-section")
	mobileTableStacked := cdp.evalString(t, `(() => {
		const thead = document.querySelector('#garbled-sla-section .rf-table-sticky-rows thead');
		return thead ? getComputedStyle(thead).display : '';
	})()`)
	if mobileTableStacked != "none" {
		t.Fatalf("expected @container responsive-table thead display:none at 390x844, got %q", mobileTableStacked)
	}
	saveShot("after-wave19-servers-garbled-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers garbled")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("sketch-ddos-section")
	saveShot("after-wave19-networking-sketch-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking sketch")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("datalog-authz-section")
	saveShot("after-wave19-organizations-datalog-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations datalog")

	cdp.assertZeroBrowserErrors(t)
}
