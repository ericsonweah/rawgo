package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

func TestWave14ZKPSolvencyBFTCeremonyTemporalSagaAndOLAPLakehouse(t *testing.T) {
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
		"wave14-admin@firstprinciplelab.test",
		"Cryptographic Quorum & Lakehouse Architect",
		"FirstPrinciple#2026!",
		"First Principle Sovereign Quorum",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "quorum-lakehouse-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave14-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave14-cli")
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
	repoDir := filepath.Join(baseDir, "wave14-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave14-quorum-api", "fpl/wave14-quorum-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 14 ZKP, BFT Ceremony, Saga & OLAP", "Pedersen/Schnorr ZKP, BFT Threshold Ceremony, Temporal Saga & Columnar OLAP")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "quorum-settlement-api",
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
		Name:             "Quorum Production",
		Kind:             "production",
		Domain:           "wave14.quorum.local",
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
	// PILLAR 1: Zero-Knowledge Proof (ZKP) Schnorr / Pedersen Audit & Solvency
	// =========================================================================
	zkpOut := runCLI("zkp-audit",
		"--org-id", org.OrgID,
		"--min-buffer", "35000",
		"--range-bits", "22",
	)
	var zkpRec domain.ZKPSolvencyAuditRecord
	if err := json.Unmarshal([]byte(zkpOut), &zkpRec); err != nil {
		t.Fatalf("unmarshal zkp-audit output: %v\n%s", err, zkpOut)
	}
	if !zkpRec.Verified || !zkpRec.SchnorrAnchorVerified || !zkpRec.CustomerOpeningValid || len(zkpRec.QuotaCommitments) != 3 {
		t.Fatalf("expected verified Pedersen + Merkle + Schnorr ZKP solvency proof, got %+v", zkpRec)
	}
	// Ensure private reserve tranches (350000, 180000) are never leaked in ProofBundleJSON!
	if strings.Contains(zkpRec.ProofBundleJSON, "350000") || strings.Contains(zkpRec.ProofBundleJSON, "180000") {
		t.Fatalf("private reserve tranche leaked in public ZKP bundle:\n%s", zkpRec.ProofBundleJSON)
	}

	zkpVerOut := runCLI("zkp-verify",
		"--org-id", org.OrgID,
		"--audit-id", zkpRec.AuditID,
	)
	if !strings.Contains(zkpVerOut, `"verified": true`) || !strings.Contains(zkpVerOut, `"schnorr_anchor_verified": true`) {
		t.Fatalf("expected independent zkp-verify pass:\n%s", zkpVerOut)
	}
	zkpListOut := runCLI("zkp-list", "--org-id", org.OrgID)
	if !strings.Contains(zkpListOut, zkpRec.AuditID) {
		t.Fatalf("expected zkp-list to contain %s:\n%s", zkpRec.AuditID, zkpListOut)
	}

	// =========================================================================
	// PILLAR 2: BFT + MPC Multi-Party Threshold Key & Vault Ceremony
	// =========================================================================
	cerStartOut := runCLI("ceremony-start",
		"--org-id", org.OrgID,
		"--name", "Sovereign Vault Root 3-of-4 Ceremony",
		"--threshold", "3",
		"--total", "4",
	)
	var cerRec domain.BFTThresholdCeremonyRecord
	if err := json.Unmarshal([]byte(cerStartOut), &cerRec); err != nil {
		t.Fatalf("unmarshal ceremony-start: %v\n%s", err, cerStartOut)
	}
	if cerRec.Threshold != 3 || cerRec.TotalCustodians != 4 || cerRec.MasterPublicKeyXHex == "" {
		t.Fatalf("unexpected ceremony-start record: %+v", cerRec)
	}

	cerContribOut := runCLI("ceremony-contribute",
		"--org-id", org.OrgID,
		"--ceremony-id", cerRec.CeremonyID,
		"--custodian", "quorum_auto",
		"--simulate-equivocator", "custodian-sfo-4",
	)
	var cerDone domain.BFTThresholdCeremonyRecord
	if err := json.Unmarshal([]byte(cerContribOut), &cerDone); err != nil {
		t.Fatalf("unmarshal ceremony-contribute: %v\n%s", err, cerContribOut)
	}
	if !cerDone.QuorumReached || !cerDone.BFTFinalized || cerDone.ProgressPct != 100 || cerDone.DerivedKeyFingerprint == "" {
		t.Fatalf("expected finalized 3-of-4 BFT threshold ceremony, got %+v", cerDone)
	}
	if len(cerDone.BFTSlashedValidators) != 1 || cerDone.BFTSlashedValidators[0] != "custodian-sfo-4" {
		t.Fatalf("expected Byzantine equivocator custodian-sfo-4 slashed, got %+v", cerDone.BFTSlashedValidators)
	}
	foundHostCust := false
	for _, p := range cerDone.Partials {
		if p.HostID == ha.HostID && p.Verified {
			foundHostCust = true
		}
	}
	if !foundHostCust {
		t.Fatalf("expected custodian #1 DLEQ share evaluated directly on HostAgent %s, got %+v", ha.HostID, cerDone.Partials)
	}
	cerListOut := runCLI("ceremony-list", "--org-id", org.OrgID)
	if !strings.Contains(cerListOut, cerRec.CeremonyID) {
		t.Fatalf("expected ceremony-list to contain %s:\n%s", cerRec.CeremonyID, cerListOut)
	}

	// =========================================================================
	// PILLAR 3: Deterministic Temporal Workflow Saga & Durable LIFO Compensation
	// =========================================================================
	// 3a. Fault at step 4 -> automatic LIFO reverse compensation of steps 3 -> 2 -> 1 on HostAgent!
	sagaCompOut := runCLI("saga-execute",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Canary Fault & Automatic Rollback Saga",
		"--fail-step", "atomic_cutover",
	)
	var sagaComp domain.WorkflowSagaRunRecord
	if err := json.Unmarshal([]byte(sagaCompOut), &sagaComp); err != nil {
		t.Fatalf("unmarshal saga-execute compensated: %v\n%s", err, sagaCompOut)
	}
	if sagaComp.Outcome != "compensated" || sagaComp.CompletedSteps != 3 || sagaComp.CompensatedSteps != 3 || sagaComp.ExecutedOnHostID != ha.HostID {
		t.Fatalf("expected HostAgent-executed LIFO compensated saga (3 forward, 3 compensated), got %+v", sagaComp)
	}
	wantLIFO := "warm_canary,schema_fence,reserve_slot"
	if strings.Join(sagaComp.CompensationOrder, ",") != wantLIFO {
		t.Fatalf("expected strict LIFO compensation order %s, got %v", wantLIFO, sagaComp.CompensationOrder)
	}

	// 3b. Deterministic checkpointed replay -> ReplayCount=1, ReplayHits>=3, identical SHA-256 journal digest!
	sagaReplayOut := runCLI("saga-replay",
		"--org-id", org.OrgID,
		"--saga-id", sagaComp.SagaID,
	)
	var sagaReplayed domain.WorkflowSagaRunRecord
	if err := json.Unmarshal([]byte(sagaReplayOut), &sagaReplayed); err != nil {
		t.Fatalf("unmarshal saga-replay: %v\n%s", err, sagaReplayOut)
	}
	if sagaReplayed.ReplayCount != 1 || sagaReplayed.ReplayHits < 3 || sagaReplayed.JournalDigestSHA256 != sagaComp.JournalDigestSHA256 {
		t.Fatalf("expected deterministic journal replay matching digest %s, got %+v", sagaComp.JournalDigestSHA256, sagaReplayed)
	}

	// 3c. Clean 4-step forward saga for side-by-side UI comparison
	sagaOKOut := runCLI("saga-execute",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Zero-Downtime Release & Edge Cutover Saga",
	)
	if !strings.Contains(sagaOKOut, `"outcome": "completed"`) || !strings.Contains(sagaOKOut, `"progress_pct": 100`) {
		t.Fatalf("expected clean 100%% forward saga completion:\n%s", sagaOKOut)
	}
	sagaListOut := runCLI("saga-list", "--org-id", org.OrgID)
	if !strings.Contains(sagaListOut, sagaComp.SagaID) {
		t.Fatalf("expected saga-list to contain %s:\n%s", sagaComp.SagaID, sagaListOut)
	}

	// =========================================================================
	// PILLAR 4: Columnar OLAP Telemetry Lakehouse & Vectorized SQL Rollups
	// =========================================================================
	olapIngestOut := runCLI("olap-ingest",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--count", "540",
	)
	var olapIngested domain.OLAPLakehouseSummaryRecord
	if err := json.Unmarshal([]byte(olapIngestOut), &olapIngested); err != nil {
		t.Fatalf("unmarshal olap-ingest: %v\n%s", err, olapIngestOut)
	}
	if olapIngested.TotalRowsStored < 540 || olapIngested.CompressionRatio <= 1.1 || len(olapIngested.ServiceCells) == 0 {
		t.Fatalf("expected compressed columnar OLAP blocks & vectorized rollups, got %+v", olapIngested)
	}

	// Verify zone-map block pruning when min_latency_ms exceeds block max latency
	olapPrunedOut := runCLI("olap-query",
		"--org-id", org.OrgID,
		"--group-by", "service",
		"--min-latency-ms", "9500",
	)
	var olapPruned domain.OLAPLakehouseSummaryRecord
	if err := json.Unmarshal([]byte(olapPrunedOut), &olapPruned); err != nil {
		t.Fatalf("unmarshal olap-query pruned: %v\n%s", err, olapPrunedOut)
	}
	if olapPruned.PrunedBlocks < 1 {
		t.Fatalf("expected zone-map block pruning (pruned_blocks >= 1), got %+v", olapPruned)
	}

	// Reset query to full rollup view so UI tabs show complete service/region/route cells
	runCLI("olap-query",
		"--org-id", org.OrgID,
		"--group-by", "service",
		"--min-latency-ms", "0",
	)
	olapStatusOut := runCLI("olap-status", "--org-id", org.OrgID)
	if !strings.Contains(olapStatusOut, `"service_cells"`) {
		t.Fatalf("expected olap-status to return service_cells:\n%s", olapStatusOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V18 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave14#ZKPBFTCeremonySagaOLAP!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave14-dr-restored"), snapBytes, "Wave14#ZKPBFTCeremonySagaOLAP!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableZKPAudits,
		domain.TableThresholdCeremonies,
		domain.TableWorkflowSagas,
		domain.TableOLAPLakehouses,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 14 Migration v18 table %s, got %v", tbl, drRep.TableRowCounts)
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

	scrollSection := func(id, block string) {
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
		document.getElementById('login-email').value = 'wave14-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /billing: Zero-Knowledge Solvency & Quota Commitments + accordion verification
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("zkp-solvency-section", "start")
	zkpUIState := cdp.evalString(t, `(() => {
		const sec = document.getElementById('zkp-solvency-section');
		const toggleBtn = sec?.querySelector('button[command="--toggle-all"]');
		const summariesWithHeadings = sec?.querySelectorAll('summary h1, summary h2, summary h3, summary h4, summary h5, summary h6')?.length ?? -1;
		toggleBtn?.click();
		const items = [...(sec?.querySelectorAll('details.rf-accordion-item') || [])];
		return JSON.stringify({
			expandedAttr: toggleBtn?.getAttribute('aria-expanded'),
			allOpen: items.length >= 4 && items.every((d) => d.open),
			summariesWithHeadings,
			hasPedersenVerified: sec?.innerText.includes('Pedersen + Merkle Verified'),
			hasSchnorrOK: sec?.innerText.includes('Schnorr NIZK OK'),
		});
	})()`)
	if !strings.Contains(zkpUIState, `"expandedAttr":"true"`) ||
		!strings.Contains(zkpUIState, `"allOpen":true`) ||
		!strings.Contains(zkpUIState, `"summariesWithHeadings":0`) ||
		!strings.Contains(zkpUIState, `"hasPedersenVerified":true`) ||
		!strings.Contains(zkpUIState, `"hasSchnorrOK":true`) {
		t.Fatalf("unexpected ZKP Solvency accordion state on /billing: %s", zkpUIState)
	}
	time.Sleep(260 * time.Millisecond)
	saveShot("after-wave14-billing-zkp-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing zkp")

	// 2. /profiles: BFT + MPC Threshold Key Ceremony + custom <progress> verification
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("bft-ceremony-section", "start")
	cerUIState := cdp.evalString(t, `(() => {
		const sec = document.getElementById('bft-ceremony-section');
		const prog = sec?.querySelector('progress.rf-progress-bar');
		const cs = prog ? getComputedStyle(prog) : null;
		return JSON.stringify({
			value: prog?.value,
			max: prog?.max,
			fallbackText: prog?.textContent || '',
			hasTabIndex: prog?.hasAttribute('tabindex'),
			appearance: cs?.appearance || '',
			hasCommitQC: sec?.innerText.includes('BFT CommitQC Sealed'),
			hasSlashed: sec?.innerText.includes('Slashed: custodian-sfo-4'),
		});
	})()`)
	if !strings.Contains(cerUIState, `"value":100`) ||
		!strings.Contains(cerUIState, `"max":100`) ||
		!strings.Contains(cerUIState, `"fallbackText":""`) ||
		!strings.Contains(cerUIState, `"hasTabIndex":false`) ||
		!strings.Contains(cerUIState, `"appearance":"none"`) ||
		!strings.Contains(cerUIState, `"hasCommitQC":true`) ||
		!strings.Contains(cerUIState, `"hasSlashed":true`) {
		t.Fatalf("unexpected BFT Ceremony progress bar or finality state on /profiles: %s", cerUIState)
	}
	saveShot("after-wave14-profiles-ceremony-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /profiles ceremony")

	// 3. /deployments: Temporal Workflow Saga + progress + accordion verification
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("temporal-saga-section", "start")
	sagaUIState := cdp.evalString(t, `(() => {
		const sec = document.getElementById('temporal-saga-section');
		const btns = [...(sec?.querySelectorAll('button[command="--toggle-all"]') || [])];
		// Expand the compensated saga steps so reverse LIFO notes are visible in screenshot
		const compBtn = btns[btns.length - 1] || btns[0];
		compBtn?.click();
		return JSON.stringify({
			expanded: compBtn?.getAttribute('aria-expanded'),
			hasCompleted: sec?.innerText.includes('Completed (4/4)'),
			hasCompensated: sec?.innerText.includes('LIFO Compensated'),
			hasReplayed: sec?.innerText.includes('Replayed ×1'),
		});
	})()`)
	if !strings.Contains(sagaUIState, `"expanded":"true"`) ||
		!strings.Contains(sagaUIState, `"hasCompleted":true`) ||
		!strings.Contains(sagaUIState, `"hasCompensated":true`) ||
		!strings.Contains(sagaUIState, `"hasReplayed":true`) {
		t.Fatalf("unexpected Temporal Saga UI state on /deployments: %s", sagaUIState)
	}
	time.Sleep(260 * time.Millisecond)
	saveShot("after-wave14-deployments-saga-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments saga")

	// 4. /observability: Columnar OLAP Lakehouse + accessible tabs verification
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("olap-lakehouse-section", "start")
	olapTabState := cdp.evalString(t, `(() => {
		const sec = document.getElementById('olap-lakehouse-section');
		const tablist = sec?.querySelector('[role="tablist"]');
		const tabs = [...(tablist?.querySelectorAll('[role="tab"]') || [])];
		const panels = [...(sec?.querySelectorAll('[role="tabpanel"]') || [])];
		const anyAriaControls = tabs.some((t) => t.hasAttribute('aria-controls'));
		const panelZeroPadding = panels.every((p) => {
			const cs = getComputedStyle(p);
			return cs.paddingTop === '0px' && cs.borderTopWidth === '0px';
		});
		// Activate Columnar Blocks tab, verify selection & focusgroupstart sync, then return to By Service tab
		const blocksTab = document.getElementById('olap-tab-blocks');
		const serviceTab = document.getElementById('olap-tab-service');
		blocksTab?.click();
		const blocksSelected = blocksTab?.getAttribute('aria-selected') === 'true' && blocksTab?.hasAttribute('focusgroupstart');
		const blocksPanelVisible = panels[3] && !panels[3].hidden;
		const serviceHiddenWhileBlocks = panels[0]?.getAttribute('hidden') === 'until-found' || Boolean(panels[0]?.hidden);
		serviceTab?.click();
		return JSON.stringify({
			focusgroup: tablist?.getAttribute('focusgroup'),
			anyAriaControls,
			panelZeroPadding,
			blocksSelected,
			blocksPanelVisible,
			serviceHiddenWhileBlocks,
			serviceRestored: serviceTab?.getAttribute('aria-selected') === 'true' && !panels[0]?.hidden,
		});
	})()`)
	if !strings.Contains(olapTabState, `"focusgroup":"tablist nomemory"`) ||
		!strings.Contains(olapTabState, `"anyAriaControls":false`) ||
		!strings.Contains(olapTabState, `"panelZeroPadding":true`) ||
		!strings.Contains(olapTabState, `"blocksSelected":true`) ||
		!strings.Contains(olapTabState, `"blocksPanelVisible":true`) ||
		!strings.Contains(olapTabState, `"serviceHiddenWhileBlocks":true`) ||
		!strings.Contains(olapTabState, `"serviceRestored":true`) {
		t.Fatalf("unexpected OLAP tabs state on /observability: %s", olapTabState)
	}
	saveShot("after-wave14-observability-olap-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability olap")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 14 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("zkp-solvency-section", "start")
	saveShot("after-wave14-billing-zkp-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing zkp")

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("bft-ceremony-section", "start")
	saveShot("after-wave14-profiles-ceremony-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /profiles ceremony")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("temporal-saga-section", "start")
	saveShot("after-wave14-deployments-saga-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments saga")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("olap-lakehouse-section", "start")
	saveShot("after-wave14-observability-olap-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability olap")
}
