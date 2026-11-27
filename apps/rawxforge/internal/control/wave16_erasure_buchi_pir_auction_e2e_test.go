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

func TestWave16ErasureVaultBuchiLTLPIRScreeningAndSpotVCGAuction(t *testing.T) {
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
		"wave16-admin@firstprinciplelab.test",
		"Erasure, Büchi LTL, PIR & VCG Architect",
		"FirstPrinciple#2026!",
		"First Principle Sovereign Continuity Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "erasure-vcg-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	_, port, _ := net.SplitHostPort(svc.Addr())
	baseURL := "http://localhost:" + port

	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave16-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken admin: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave16-cli")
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
	repoDir := filepath.Join(baseDir, "wave16-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave16-continuity-api", "fpl/wave16-continuity-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 16 Erasure, Büchi LTL, PIR & VCG", "Geo-Dispersed Erasure, Formal LTL Gate, Oblivious PIR & Truthful VCG Spot Placement")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "sovereign-settlement-core",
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
		Name:             "Sovereign Production",
		Kind:             "production",
		Domain:           "wave16.continuity.local",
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
	// PILLAR 1: Erasure-Coded Reed-Solomon Multi-Cloud Geo-Dispersed Backup Vault
	// =========================================================================
	ers1Out := runCLI("erasure-encode",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--label", "prod-ledger-rs4k2m-healed",
		"--k", "4",
		"--m", "2",
		"--payload", "RawXForge-Wave16-Sovereign-Continuity-Archive-Payload-Block-v20",
	)
	var ers1 domain.ErasureBackupVaultRecord
	if err := json.Unmarshal([]byte(ers1Out), &ers1); err != nil {
		t.Fatalf("unmarshal erasure-encode 1: %v\n%s", err, ers1Out)
	}
	if ers1.TotalShards != 6 || ers1.HealthyShards != 6 || !ers1.HostVerifiedCRC || !strings.HasPrefix(ers1.HostAnchoredShardID, ha.HostID) {
		t.Fatalf("expected 6/6 healthy shards with live HostAgent CRC anchor, got %+v", ers1)
	}

	// Inject 2-shard multi-region fault (shard 0 bitrot + shard 4 parity outage) -> DEGRADED_RECOVERABLE (4/6)
	ersFaultOut := runCLI("erasure-fault",
		"--org-id", org.OrgID,
		"--vault-id", ers1.VaultID,
		"--shards", "0,4",
		"--mode", "bitrot",
	)
	var ersDegraded domain.ErasureBackupVaultRecord
	if err := json.Unmarshal([]byte(ersFaultOut), &ersDegraded); err != nil {
		t.Fatalf("unmarshal erasure-fault: %v\n%s", err, ersFaultOut)
	}
	if ersDegraded.QuorumStatus != "DEGRADED_RECOVERABLE" || ersDegraded.HealthyShards != 4 {
		t.Fatalf("expected DEGRADED_RECOVERABLE (4/6), got %+v", ersDegraded)
	}

	// Self-heal via Gauss-Jordan GF(2^8) reconstruction -> OPTIMAL (6/6, heals=1)
	ersHealOut := runCLI("erasure-heal",
		"--org-id", org.OrgID,
		"--vault-id", ers1.VaultID,
	)
	var ersHealed domain.ErasureBackupVaultRecord
	if err := json.Unmarshal([]byte(ersHealOut), &ersHealed); err != nil {
		t.Fatalf("unmarshal erasure-heal: %v\n%s", err, ersHealOut)
	}
	if ersHealed.QuorumStatus != "OPTIMAL" || ersHealed.HealthyShards != 6 || ersHealed.TotalHealsPerformed != 1 || ersHealed.PlaintextSHA256 != ers1.PlaintextSHA256 {
		t.Fatalf("expected OPTIMAL 6/6 self-healed archive matching original SHA-256, got %+v", ersHealed)
	}

	// Create a second archive with 1 active regional bitrot shard so UI simultaneously displays degraded stripes + optimal healed stripe!
	ers2Out := runCLI("erasure-encode",
		"--org-id", org.OrgID,
		"--label", "canary-wal-rs4k2m-degraded-drill",
		"--k", "4",
		"--m", "2",
	)
	var ers2 domain.ErasureBackupVaultRecord
	_ = json.Unmarshal([]byte(ers2Out), &ers2)
	runCLI("erasure-fault",
		"--org-id", org.OrgID,
		"--vault-id", ers2.VaultID,
		"--shards", "1",
		"--mode", "bitrot",
	)
	ersListOut := runCLI("erasure-list", "--org-id", org.OrgID)
	if !strings.Contains(ersListOut, ers1.VaultID) || !strings.Contains(ersListOut, ers2.VaultID) {
		t.Fatalf("expected erasure-list to include both vaults:\n%s", ersListOut)
	}

	// =========================================================================
	// PILLAR 2: Formal Temporal Logic (LTL / Büchi) Deployment Safety Model Checker
	// =========================================================================
	ltlSafeOut := runCLI("ltl-check",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--release", "rel-v20.1-fenced-canary",
		"--preset", "safe_fenced_canary",
	)
	var ltlSafe domain.BuchiSafetyCheckRecord
	if err := json.Unmarshal([]byte(ltlSafeOut), &ltlSafe); err != nil {
		t.Fatalf("unmarshal ltl-check safe: %v\n%s", err, ltlSafeOut)
	}
	if !ltlSafe.AllInvariantsHold || ltlSafe.GateVerdict != "APPROVED" || len(ltlSafe.Invariants) != 4 {
		t.Fatalf("expected APPROVED 4/4 LTL safety proof, got %+v", ltlSafe)
	}

	ltlBugOut := runCLI("ltl-check",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--release", "rel-v20.2-starvation-candidate",
		"--preset", "unbounded_retry_starvation",
	)
	var ltlBug domain.BuchiSafetyCheckRecord
	if err := json.Unmarshal([]byte(ltlBugOut), &ltlBug); err != nil {
		t.Fatalf("unmarshal ltl-check bug: %v\n%s", err, ltlBugOut)
	}
	if ltlBug.AllInvariantsHold || ltlBug.GateVerdict != "BLOCKED_COUNTEREXAMPLE" || !strings.HasSuffix(ltlBug.FirstLassoFormatted, "^omega") {
		t.Fatalf("expected BLOCKED_COUNTEREXAMPLE with ^omega lasso trace, got %+v", ltlBug)
	}
	ltlListOut := runCLI("ltl-list", "--org-id", org.OrgID)
	if !strings.Contains(ltlListOut, ltlSafe.CheckID) || !strings.Contains(ltlListOut, ltlBug.CheckID) {
		t.Fatalf("expected ltl-list to include both checks:\n%s", ltlListOut)
	}

	// =========================================================================
	// PILLAR 3: Private Information Retrieval (PIR) & Oblivious Credential Breach Screening
	// =========================================================================
	runCLI("pir-add-breach",
		"--org-id", org.OrgID,
		"--sample", "compromised-vault-api-secret-2026",
	)

	// Store both a compromised secret and a clean high-entropy secret in Vault, then screen via SecretID!
	badVaultSec, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "LEGACY_WEBHOOK_KEY", "compromised-vault-api-secret-2026")
	if err != nil {
		t.Fatalf("PutEnvSecret bad: %v", err)
	}
	cleanVaultSec, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "SOVEREIGN_ED25519_SEED", "rxf_unbreached_entropy_948102a7f3c6e8b1_v20")
	if err != nil {
		t.Fatalf("PutEnvSecret clean: %v", err)
	}

	pirBadOut := runCLI("pir-screen",
		"--org-id", org.OrgID,
		"--secret-id", badVaultSec.SecretID,
		"--label", "vault:LEGACY_WEBHOOK_KEY",
		"--mode", "xor_2server_it_pir",
	)
	var pirBad domain.PIRScreeningReceiptRecord
	if err := json.Unmarshal([]byte(pirBadOut), &pirBad); err != nil {
		t.Fatalf("unmarshal pir-screen bad: %v\n%s", err, pirBadOut)
	}
	if !pirBad.Compromised || pirBad.ActionVerdict != "ROTATION_REQUIRED" || !pirBad.ZeroKnowledgeVerified || pirBad.ServerInformationLeakBits != 0 {
		t.Fatalf("expected ROTATION_REQUIRED via 2-server XOR-PIR, got %+v", pirBad)
	}
	if strings.Contains(pirBadOut, "compromised-vault-api-secret-2026") {
		t.Fatalf("PIR receipt leaked plaintext secret!")
	}

	pirCleanOut := runCLI("pir-screen",
		"--org-id", org.OrgID,
		"--secret-id", cleanVaultSec.SecretID,
		"--label", "vault:SOVEREIGN_ED25519_SEED",
		"--mode", "paillier_1server_he_pir",
	)
	var pirClean domain.PIRScreeningReceiptRecord
	if err := json.Unmarshal([]byte(pirCleanOut), &pirClean); err != nil {
		t.Fatalf("unmarshal pir-screen clean: %v\n%s", err, pirCleanOut)
	}
	if pirClean.Compromised || pirClean.ActionVerdict != "CLEAN_VERIFIED" || !pirClean.ZeroKnowledgeVerified {
		t.Fatalf("expected CLEAN_VERIFIED via Paillier 1-server PIR, got %+v", pirClean)
	}
	pirListOut := runCLI("pir-list", "--org-id", org.OrgID)
	if !strings.Contains(pirListOut, pirBad.ScreeningID) || !strings.Contains(pirListOut, pirClean.ScreeningID) {
		t.Fatalf("expected pir-list to include both receipts:\n%s", pirListOut)
	}

	// =========================================================================
	// PILLAR 4: Game-Theoretic Auction & Spot-Capacity Multi-Host Placement Solver
	// =========================================================================
	spotRunOut := runCLI("spot-auction-run",
		"--org-id", org.OrgID,
		"--label", "spot-vcg-multi-zone-01",
		"--workload", "realtime-rag-embedder",
		"--valuation", "3.90",
		"--slots", "2",
		"--min-cpu", "8",
		"--min-mem", "32",
		"--anti-affinity=true",
	)
	var spotRec domain.SpotAuctionRoundRecord
	if err := json.Unmarshal([]byte(spotRunOut), &spotRec); err != nil {
		t.Fatalf("unmarshal spot-auction-run: %v\n%s", err, spotRunOut)
	}
	if !spotRec.IndividuallyRational || !spotRec.IncentiveCompatible || !spotRec.NoPositiveTransfers || spotRec.TestedDeviations < 50 {
		t.Fatalf("expected DSIC+IR certified VCG spot round, got %+v", spotRec)
	}
	if !strings.Contains(spotRec.LiveHostMeasured, ha.HostID) {
		t.Fatalf("expected MeasureHostSpotCapacity to include live HostAgent %s, got %q", ha.HostID, spotRec.LiveHostMeasured)
	}
	runCLI("spot-auction-verify", "--org-id", org.OrgID, "--label", "spot-vcg-dsic-proof-02")
	spotListOut := runCLI("spot-auction-list", "--org-id", org.OrgID)
	if !strings.Contains(spotListOut, spotRec.AuctionID) {
		t.Fatalf("expected spot-auction-list to contain %s:\n%s", spotRec.AuctionID, spotListOut)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V20 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave16#ErasureBuchiPIRSpotVCG!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave16-dr-restored"), snapBytes, "Wave16#ErasureBuchiPIRSpotVCG!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableErasureVaults,
		domain.TableBuchiSafetyChecks,
		domain.TablePIRScreenings,
		domain.TableSpotAuctions,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 16 Migration v20 table %s, got %v", tbl, drRep.TableRowCounts)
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
		document.getElementById('login-email').value = 'wave16-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /networking: Erasure-Coded Geo-Dispersed Backup Vault + Popup Menu + Conic Pie + Middle Ellipsis
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("erasure-vault-section")
	erasureUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('erasure-vault-section');
		const trig = sec?.querySelector('button[aria-haspopup="menu"][command="toggle-popover"]');
		const pop = trig?.nextElementSibling;
		const fg = pop?.querySelector(':scope > [focusgroup~="menu"]');
		const midEl = sec?.querySelector('.rf-mid-ellipsis');
		const pieCount = sec?.querySelectorAll('.rf-conic-pie')?.length || 0;
		const corruptedTiles = sec?.querySelectorAll('.rf-shard-tile.is-corrupted')?.length || 0;

		let openedOK = false;
		let closedOK = false;
		if (trig && pop) {
			trig.click();
			openedOK = trig.getAttribute('aria-expanded') === 'true';
			trig.click();
			closedOK = trig.getAttribute('aria-expanded') === 'false';
		}

		return JSON.stringify({
			hasOptimal: sec?.innerText.includes('OPTIMAL (6/6)'),
			hasDegraded: sec?.innerText.includes('DEGRADED (5/6'),
			noPopoverTargetAttr: trig ? !trig.hasAttribute('popovertarget') && !trig.hasAttribute('aria-details') : false,
			popoverIsNextSibling: Boolean(pop && pop.hasAttribute('popover') && fg),
			fullDigestLength: midEl ? midEl.textContent.trim().length : 0,
			pieCount,
			corruptedTiles,
			openedOK,
			closedOK,
		});
	})()`)
	if !strings.Contains(erasureUI, `"hasOptimal":true`) ||
		!strings.Contains(erasureUI, `"hasDegraded":true`) ||
		!strings.Contains(erasureUI, `"noPopoverTargetAttr":true`) ||
		!strings.Contains(erasureUI, `"popoverIsNextSibling":true`) ||
		!strings.Contains(erasureUI, `"fullDigestLength":64`) ||
		!strings.Contains(erasureUI, `"openedOK":true`) ||
		!strings.Contains(erasureUI, `"closedOK":true`) {
		t.Fatalf("unexpected Erasure Vault UI / menu / overflow state on /networking: %s", erasureUI)
	}
	saveShot("after-wave16-networking-erasure-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking erasure")

	// 2. /deployments: Formal Temporal Logic (LTL / Büchi) Safety Model Checker + Presets Menu + Scroll-Reveal Lasso
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("buchi-ltl-section")
	ltlUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('buchi-ltl-section');
		const trig = document.getElementById('ltl-preset-menu-btn');
		const pop = document.getElementById('ltl-preset-menu');
		const lasso = sec?.querySelector('.rf-scroll-reveal-label');
		let presetApplied = false;
		if (trig && pop) {
			trig.click();
			const splitBtn = pop.querySelector('button[data-ltl-preset="unfenced_dual_leader"]');
			splitBtn?.click();
			presetApplied = document.getElementById('ltl-preset-select')?.value === 'unfenced_dual_leader' &&
				trig.getAttribute('aria-expanded') === 'false';
		}
		return JSON.stringify({
			hasApproved: sec?.innerText.includes('APPROVED (4/4 LTL Hold)'),
			hasBlocked: sec?.innerText.includes('BLOCKED (1 Violated)'),
			hasOmegaLasso: Boolean(lasso && lasso.textContent.includes('^omega')),
			presetApplied,
		});
	})()`)
	if !strings.Contains(ltlUI, `"hasApproved":true`) ||
		!strings.Contains(ltlUI, `"hasBlocked":true`) ||
		!strings.Contains(ltlUI, `"hasOmegaLasso":true`) ||
		!strings.Contains(ltlUI, `"presetApplied":true`) {
		t.Fatalf("unexpected Büchi LTL UI / preset menu state on /deployments: %s", ltlUI)
	}
	saveShot("after-wave16-deployments-buchi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments buchi")

	// 3. /profiles: Private Information Retrieval (PIR) & Oblivious Credential Breach Screening
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("pir-screening-section")
	pirUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('pir-screening-section');
		const mid = sec?.querySelector('.rf-mid-ellipsis');
		return JSON.stringify({
			hasRotationReq: sec?.innerText.includes('ROTATION_REQUIRED'),
			hasCleanVerified: sec?.innerText.includes('CLEAN_VERIFIED'),
			hasZeroLeakBadge: sec?.innerText.includes('0 Server Leak Bits'),
			receiptLen: mid ? mid.textContent.trim().length : 0,
		});
	})()`)
	if !strings.Contains(pirUI, `"hasRotationReq":true`) ||
		!strings.Contains(pirUI, `"hasCleanVerified":true`) ||
		!strings.Contains(pirUI, `"receiptLen":64`) {
		t.Fatalf("unexpected PIR Screening UI state on /profiles: %s", pirUI)
	}
	saveShot("after-wave16-profiles-pir-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /profiles pir")

	// 4. /servers: Combinatorial VCG Spot-Capacity Multi-Host Placement Solver
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("spot-auction-section")
	spotUI := cdp.evalString(t, `(() => {
		const sec = document.getElementById('spot-auction-section');
		return JSON.stringify({
			hasDSIC: sec?.innerText.includes('DSIC Truthful'),
			hasIR: sec?.innerText.includes('IR Verified'),
			hasAZDisjoint: sec?.innerText.includes('AZ-Disjoint'),
			pieCount: sec?.querySelectorAll('.rf-conic-pie')?.length || 0,
		});
	})()`)
	if !strings.Contains(spotUI, `"hasDSIC":true`) ||
		!strings.Contains(spotUI, `"hasIR":true`) ||
		!strings.Contains(spotUI, `"hasAZDisjoint":true`) {
		t.Fatalf("unexpected Spot VCG Auction UI state on /servers: %s", spotUI)
	}
	saveShot("after-wave16-servers-spot-vcg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers spot vcg")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 16 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("erasure-vault-section")
	saveShot("after-wave16-networking-erasure-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking erasure")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	scrollSection("buchi-ltl-section")
	saveShot("after-wave16-deployments-buchi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments buchi")

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org.OrgID)
	scrollSection("pir-screening-section")
	saveShot("after-wave16-profiles-pir-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /profiles pir")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("spot-auction-section")
	saveShot("after-wave16-servers-spot-vcg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers spot vcg")
}
