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

func TestWave17TransparencyGossipPSICohortDigitalTwinAndReproBuild(t *testing.T) {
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
		"wave17-admin@firstprinciplelab.test",
		"Merkle Gossip, PSI SQL, Twin & Repro Architect",
		"FirstPrinciple#2026!",
		"First Principle Sovereign Assurance Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "witness-repro-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://127.0.0.1:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave17-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave17-cli")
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
	repoDir := filepath.Join(baseDir, "wave17-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave17-assurance-api", "fpl/wave17-assurance-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 17 Transparency, PSI, Twin & Repro", "BFT Transparency Log, Confidential PSI SQL, Cutover Twin & Reproducible Builds")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "assurance-gateway",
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
		Name:             "Assurance Production",
		Kind:             "production",
		Domain:           "wave17.assurance.local",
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
	// PILLAR 1: BFT Transparency Log & Gossip Split-View Detector (/observability)
	// =========================================================================
	appendOut := runCLI("tlog-append",
		"--org-id", org.OrgID,
		"--domain", "release.attestation",
		"--subject", "rel-v21-canary",
		"--payload", "sha256:manifest-v21-prod",
	)
	var appendRes control.AppendTransparencyEntryResult
	if err := json.Unmarshal([]byte(appendOut), &appendRes); err != nil {
		t.Fatalf("unmarshal tlog-append: %v\n%s", err, appendOut)
	}
	if appendRes.Checkpoint.TreeSize < 4 || len(appendRes.Cosignatures) < 3 {
		t.Fatalf("expected >=4 leaves and >=3 cosigs after tlog-append, got %+v", appendRes)
	}

	proveOut := runCLI("tlog-prove", "--org-id", org.OrgID, "--first-size", "2")
	var proveBundle control.TransparencyConsistencyBundle
	if err := json.Unmarshal([]byte(proveOut), &proveBundle); err != nil {
		t.Fatalf("unmarshal tlog-prove: %v\n%s", err, proveOut)
	}
	if !proveBundle.ConsistencyValid || !proveBundle.InclusionValid {
		t.Fatalf("expected RFC 9162 consistency + inclusion proofs valid, got %+v", proveBundle)
	}

	// Healthy multi-witness gossip audit including live HostAgent witness cosignature!
	gossipOKOut := runCLI("tlog-gossip-audit", "--org-id", org.OrgID, "--quorum", "2")
	var gossipOK domain.TransparencyGossipAuditRecord
	if err := json.Unmarshal([]byte(gossipOKOut), &gossipOK); err != nil {
		t.Fatalf("unmarshal tlog-gossip-audit OK: %v\n%s", err, gossipOKOut)
	}
	if gossipOK.Verdict != "CONSISTENT_QUORUM" || !gossipOK.QuorumSatisfied || !gossipOK.HostWitnessCosigned || !strings.Contains(gossipOK.HostWitnessID, ha.HostID) {
		t.Fatalf("expected CONSISTENT_QUORUM with live HostAgent witness cosignature, got %+v", gossipOK)
	}

	// Byzantine split-view equivocation drill!
	gossipSplitOut := runCLI("tlog-gossip-audit", "--org-id", org.OrgID, "--quorum", "2", "--inject-split-view=true")
	var gossipSplit domain.TransparencyGossipAuditRecord
	if err := json.Unmarshal([]byte(gossipSplitOut), &gossipSplit); err != nil {
		t.Fatalf("unmarshal tlog-gossip-audit split: %v\n%s", err, gossipSplitOut)
	}
	if gossipSplit.Verdict != "SPLIT_VIEW_EQUIVOCATION" || !gossipSplit.EquivocationDetected || len(gossipSplit.EquivocationProofSHA256) != 64 {
		t.Fatalf("expected SPLIT_VIEW_EQUIVOCATION with 64-hex SHA-256 proof, got %+v", gossipSplit)
	}
	tlogListOut := runCLI("tlog-list", "--org-id", org.OrgID)
	if !strings.Contains(tlogListOut, gossipOK.AuditID) || !strings.Contains(tlogListOut, gossipSplit.AuditID) {
		t.Fatalf("expected tlog-list to contain both audits:\n%s", tlogListOut)
	}

	// =========================================================================
	// PILLAR 2: Confidential Multi-Party SQL / PSI Cohort Analytics (/billing)
	// =========================================================================
	psiSupOut := runCLI("psi-analyze",
		"--org-id", org.OrgID,
		"--preset", "k_anonymity_singleton_guard",
		"--min-k", "3",
	)
	var psiSup domain.PSICohortAnalyticsRecord
	if err := json.Unmarshal([]byte(psiSupOut), &psiSup); err != nil {
		t.Fatalf("unmarshal psi-analyze suppressed: %v\n%s", err, psiSupOut)
	}
	if psiSup.Verdict != "K_ANONYMITY_SUPPRESSED" || psiSup.KAnonymitySatisfied || psiSup.CombinedAttributedMinor != 0 {
		t.Fatalf("expected K_ANONYMITY_SUPPRESSED with zeroed sums, got %+v", psiSup)
	}

	psiJoinOut := runCLI("psi-analyze",
		"--org-id", org.OrgID,
		"--preset", "marketplace_attribution_join",
		"--min-k", "3",
	)
	var psiJoin domain.PSICohortAnalyticsRecord
	if err := json.Unmarshal([]byte(psiJoinOut), &psiJoin); err != nil {
		t.Fatalf("unmarshal psi-analyze join: %v\n%s", err, psiJoinOut)
	}
	if psiJoin.Verdict != "VERIFIED_CONFIDENTIAL_JOIN" || psiJoin.IntersectionCardinality != 4 || !psiJoin.SPDZMACVerified || len(psiJoin.SPDZCommitmentRootHex) != 64 {
		t.Fatalf("expected VERIFIED_CONFIDENTIAL_JOIN with cardinality=4 and SPDZ MAC root, got %+v", psiJoin)
	}
	if strings.Contains(strings.ToLower(psiJoinOut), "acct-alpha@") || strings.Contains(strings.ToLower(psiJoinOut), "lead-golf@") {
		t.Fatalf("PSI SQL output leaked raw cohort member email identifier:\n%s", psiJoinOut)
	}
	psiListOut := runCLI("psi-list", "--org-id", org.OrgID)
	if !strings.Contains(psiListOut, psiJoin.QueryID) || !strings.Contains(psiListOut, psiSup.QueryID) {
		t.Fatalf("expected psi-list to include both queries:\n%s", psiListOut)
	}

	// =========================================================================
	// PILLAR 3: Deterministic Discrete-Event Cutover Digital Twin (/deployments)
	// =========================================================================
	twinStormOut := runCLI("twin-simulate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--label", "partition-retry-collapse-drill",
		"--rps", "260",
		"--replicas", "2",
		"--concurrency", "2",
		"--queue-depth", "16",
		"--timeout-ms", "90",
		"--retries", "4",
		"--partition=true",
		"--partition-ms", "3200",
		"--partition-drop-pct", "80",
		"--seed", "424242",
	)
	var twinStorm domain.DigitalTwinRunRecord
	if err := json.Unmarshal([]byte(twinStormOut), &twinStorm); err != nil {
		t.Fatalf("unmarshal twin-simulate storm: %v\n%s", err, twinStormOut)
	}
	if twinStorm.Verdict != "METASTABLE_COLLAPSE_RISK" || twinStorm.GatePassed || twinStorm.RetryAmplificationFactor <= 1.35 {
		t.Fatalf("expected METASTABLE_COLLAPSE_RISK with retry amplification > 1.35x, got %+v", twinStorm)
	}

	twinSafeOut := runCLI("twin-simulate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--label", "fenced-canary-steady-rollout",
		"--rps", "200",
		"--replicas", "4",
		"--concurrency", "4",
		"--queue-depth", "96",
		"--timeout-ms", "220",
		"--retries", "2",
		"--seed", "424242",
	)
	var twinSafe domain.DigitalTwinRunRecord
	if err := json.Unmarshal([]byte(twinSafeOut), &twinSafe); err != nil {
		t.Fatalf("unmarshal twin-simulate safe: %v\n%s", err, twinSafeOut)
	}
	if twinSafe.Verdict != "SAFE_TO_ROLLOUT" || !twinSafe.GatePassed {
		t.Fatalf("expected SAFE_TO_ROLLOUT, got %+v", twinSafe)
	}

	cmpOut := runCLI("twin-compare", "--org-id", org.OrgID, "--rps", "230", "--seed", "424242")
	if !strings.Contains(cmpOut, "METASTABLE_COLLAPSE_RISK") {
		t.Fatalf("expected twin-compare candidate to flag METASTABLE_COLLAPSE_RISK:\n%s", cmpOut)
	}
	twinListOut := runCLI("twin-list", "--org-id", org.OrgID)
	if !strings.Contains(twinListOut, twinSafe.RunID) || !strings.Contains(twinListOut, twinStorm.RunID) {
		t.Fatalf("expected twin-list to include both runs:\n%s", twinListOut)
	}

	// =========================================================================
	// PILLAR 4: Supply-Chain Binary Reproducibility & Tar/ELF Verifier (/servers)
	// =========================================================================
	reproDriftOut := runCLI("repro-drift-test",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--label", "non-canonical-mtime-drift-drill",
	)
	var reproDrift domain.ReproducibilityReceiptRecord
	if err := json.Unmarshal([]byte(reproDriftOut), &reproDrift); err != nil {
		t.Fatalf("unmarshal repro-drift-test: %v\n%s", err, reproDriftOut)
	}
	if reproDrift.Verdict != "DRIFT_NON_DETERMINISTIC" || reproDrift.BitForBitIdentical || reproDrift.GateAllowed || !reproDrift.HostAgentAttested {
		t.Fatalf("expected HostAgent-attested DRIFT_NON_DETERMINISTIC receipt, got %+v", reproDrift)
	}

	reproOKOut := runCLI("repro-verify",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--env-id", prodEnv.EnvID,
		"--label", "prod-release-canonical-tar-v21",
	)
	var reproOK domain.ReproducibilityReceiptRecord
	if err := json.Unmarshal([]byte(reproOKOut), &reproOK); err != nil {
		t.Fatalf("unmarshal repro-verify: %v\n%s", err, reproOKOut)
	}
	if reproOK.Verdict != "BIT_FOR_BIT_REPRODUCIBLE" || !reproOK.BitForBitIdentical || !reproOK.GateAllowed || !reproOK.HostAgentAttested {
		t.Fatalf("expected HostAgent-attested BIT_FOR_BIT_REPRODUCIBLE receipt, got %+v", reproOK)
	}
	reproListOut := runCLI("repro-list", "--org-id", org.OrgID)
	if !strings.Contains(reproListOut, reproOK.ReceiptID) || !strings.Contains(reproListOut, reproDrift.ReceiptID) {
		t.Fatalf("expected repro-list to include both receipts:\n%s", reproListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V21 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave17#MerklePSITwinRepro!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave17-dr-restored"), snapBytes, "Wave17#MerklePSITwinRepro!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableTransparencyGossipAudits,
		domain.TablePSICohortAnalytics,
		domain.TableDigitalTwinRuns,
		domain.TableReproducibilityReceipts,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 17 Migration v21 table %s, got %v", tbl, drRep.TableRowCounts)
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
	cdp.call(t, "Browser.grantPermissions", map[string]any{
		"origin":      baseURL,
		"permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"},
	})
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave17-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /observability: BFT Transparency Log & Gossip Split-View Detector + switch + :has() + copy-button
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("merkle-gossip-section")
	merkleUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('merkle-gossip-section');
		const sw = document.getElementById('rf-tlog-split-switch');
		const card = sw?.closest('.rf-fault-drill-card');
		const cond = card?.querySelector('.rf-fault-conditional');
		const copyBtn = sec?.querySelector('button[command="--copy"]');
		const tip = copyBtn?.nextElementSibling;
		const rootCode = sec?.querySelector('.rf-copyable-digest code');

		const hiddenBefore = cond ? getComputedStyle(cond).display === 'none' : false;
		if (sw) sw.click();
		const revealedAfter = cond ? getComputedStyle(cond).display === 'block' : false;
		if (copyBtn) copyBtn.click();

		return JSON.stringify({
			hasConsistent: sec?.innerText.includes('CONSISTENT_QUORUM'),
			hasSplitView: sec?.innerText.includes('SPLIT_VIEW_EQUIVOCATION'),
			hiddenBefore,
			revealedAfter,
			tipIsLiveStatusSibling: Boolean(tip && tip.getAttribute('role') === 'status'),
			btnNeverDisabled: Boolean(copyBtn && !copyBtn.disabled),
			fullRootLen: rootCode ? rootCode.textContent.trim().length : 0,
		});
	})()`)
	time.Sleep(150 * time.Millisecond)
	if !strings.Contains(merkleUI, `"hasConsistent":true`) ||
		!strings.Contains(merkleUI, `"hasSplitView":true`) ||
		!strings.Contains(merkleUI, `"hiddenBefore":true`) ||
		!strings.Contains(merkleUI, `"revealedAfter":true`) ||
		!strings.Contains(merkleUI, `"tipIsLiveStatusSibling":true`) ||
		!strings.Contains(merkleUI, `"btnNeverDisabled":true`) ||
		!strings.Contains(merkleUI, `"fullRootLen":64`) {
		t.Fatalf("unexpected Merkle Gossip UI / :has() / copy-button state on /observability: %s", merkleUI)
	}
	saveShot("after-wave17-observability-merkle-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability merkle")

	// 2. /billing: Confidential Multi-Party SQL / PSI Cohort Analytics + SPDZ MAC copy-button
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("psi-cohort-section")
	psiUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('psi-cohort-section');
		const macCode = sec?.querySelector('.rf-copyable-digest code');
		return JSON.stringify({
			hasVerifiedJoin: sec?.innerText.includes('VERIFIED_CONFIDENTIAL_JOIN'),
			hasSuppressed: sec?.innerText.includes('K_ANONYMITY_SUPPRESSED'),
			noRawEmailLeak: !sec?.innerText.toLowerCase().includes('acct-alpha@'),
			macLen: macCode ? macCode.textContent.trim().length : 0,
		});
	})()`)
	if !strings.Contains(psiUI, `"hasVerifiedJoin":true`) ||
		!strings.Contains(psiUI, `"hasSuppressed":true`) ||
		!strings.Contains(psiUI, `"noRawEmailLeak":true`) ||
		!strings.Contains(psiUI, `"macLen":64`) {
		t.Fatalf("unexpected PSI Cohort SQL UI state on /billing: %s", psiUI)
	}
	saveShot("after-wave17-billing-psi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing psi")

	// 3. /deployments: Deterministic Discrete-Event Cutover Digital Twin + partition switch :has()
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("digital-twin-section")
	twinUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('digital-twin-section');
		const sw = document.getElementById('rf-twin-partition-switch');
		const cond = sw?.closest('.rf-fault-drill-card')?.querySelector('.rf-fault-conditional');
		if (sw && !sw.checked) sw.click();
		return JSON.stringify({
			hasSafeRollout: sec?.innerText.includes('SAFE_TO_ROLLOUT'),
			hasMetastableRisk: sec?.innerText.includes('METASTABLE_COLLAPSE_RISK'),
			partitionFieldsShown: Boolean(cond && getComputedStyle(cond).display === 'block'),
			bucketCards: sec?.querySelectorAll('.rf-twin-bucket-card')?.length || 0,
		});
	})()`)
	if !strings.Contains(twinUI, `"hasSafeRollout":true`) ||
		!strings.Contains(twinUI, `"hasMetastableRisk":true`) ||
		!strings.Contains(twinUI, `"partitionFieldsShown":true`) {
		t.Fatalf("unexpected Digital Twin UI state on /deployments: %s", twinUI)
	}
	saveShot("after-wave17-deployments-twin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments twin")

	// 4. /servers: Hardware-Bound Supply-Chain Binary Reproducibility & Canonical Tar/ELF Verifier
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("repro-build-section")
	reproUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('repro-build-section');
		const sw = document.getElementById('rf-repro-drift-switch');
		const cond = sw?.closest('.rf-fault-drill-card')?.querySelector('.rf-fault-conditional');
		if (sw && !sw.checked) sw.click();
		return JSON.stringify({
			hasReproducible: sec?.innerText.includes('BIT_FOR_BIT_REPRODUCIBLE'),
			hasDriftBlocked: sec?.innerText.includes('DRIFT_NON_DETERMINISTIC'),
			hasHostEd25519: sec?.innerText.includes('HostAgent Ed25519'),
			driftWarnShown: Boolean(cond && getComputedStyle(cond).display === 'block'),
		});
	})()`)
	if !strings.Contains(reproUI, `"hasReproducible":true`) ||
		!strings.Contains(reproUI, `"hasDriftBlocked":true`) ||
		!strings.Contains(reproUI, `"hasHostEd25519":true`) ||
		!strings.Contains(reproUI, `"driftWarnShown":true`) {
		t.Fatalf("unexpected Repro Build UI state on /servers: %s", reproUI)
	}
	saveShot("after-wave17-servers-repro-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers repro")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 17 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("merkle-gossip-section")
	saveShot("after-wave17-observability-merkle-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability merkle")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("psi-cohort-section")
	saveShot("after-wave17-billing-psi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing psi")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("digital-twin-section")
	saveShot("after-wave17-deployments-twin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments twin")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("repro-build-section")
	saveShot("after-wave17-servers-repro-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers repro")
	cdp.assertZeroBrowserErrors(t)
}
