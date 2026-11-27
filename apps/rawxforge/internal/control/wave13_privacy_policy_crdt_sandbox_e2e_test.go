package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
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

func TestWave13PrivacyRedactionDatalogGatekeeperCRDTMeshAndBehavioralSandbox(t *testing.T) {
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
		"wave13-admin@firstprinciplelab.test",
		"Zero-Knowledge Privacy & Policy Architect",
		"FirstPrinciple#2026!",
		"First Principle Sovereign Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "sandbox-edge-node-01", "iad1", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, adminTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave13-admin-cli", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-wave13-cli")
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
	repoDir := filepath.Join(baseDir, "wave13-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/wave13-sovereign-api", "fpl/wave13-sovereign-api", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Wave 13 Privacy, Policy, CRDT & Sandbox", "Zero-Knowledge PII DP, Datalog Gatekeeper, CRDT Mesh & Behavioral Sandbox")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "sovereign-edge-api",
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
		Domain:           "wave13.sovereign.local",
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
	// PILLAR 1: Zero-Knowledge Privacy & PII Differential Redaction Pipeline
	// =========================================================================
	privCfgOut := runCLI("privacy-policy",
		"--org-id", org.OrgID,
		"--enabled=true",
		"--mode", "tokenize_hmac",
		"--k", "5",
		"--max-eps", "4.0",
		"--per-eps", "0.25",
	)
	if !strings.Contains(privCfgOut, `"mode": "tokenize_hmac"`) && !strings.Contains(privCfgOut, `"mode":"tokenize_hmac"`) {
		t.Fatalf("unexpected privacy-policy output:\n%s", privCfgOut)
	}

	rawPII := `checkout user=alice@acme.io ip=203.0.113.42 ssn=123-45-6789 card=4532-0151-1283-0366 auth=Bearer sk_live_9876543210abcdef api_key="topsecret999"`

	// 1a. Small cohort (< k=5) -> scrubs PII on HostAgent AND suppresses metric release!
	scrubSuppressed := runCLI("privacy-scrub",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--payload", rawPII,
		"--raw-metric", "88",
		"--cohort", "3",
	)
	for _, secret := range []string{"alice@acme.io", "203.0.113.42", "123-45-6789", "4532-0151-1283-0366", "sk_live_9876543210abcdef", "topsecret999"} {
		if strings.Contains(scrubSuppressed, secret) {
			t.Fatalf("PII leaked in scrubbed output (%s):\n%s", secret, scrubSuppressed)
		}
	}
	if (!strings.Contains(scrubSuppressed, `"suppressed_metric": true`) && !strings.Contains(scrubSuppressed, `"suppressed_metric":true`)) ||
		(!strings.Contains(scrubSuppressed, `"receipt_verified": true`) && !strings.Contains(scrubSuppressed, `"receipt_verified":true`)) ||
		!strings.Contains(scrubSuppressed, ha.HostID) {
		t.Fatalf("expected HostAgent-verified k-anonymity suppression receipt:\n%s", scrubSuppressed)
	}

	// 1b. Satisfied cohort (>= k=5) -> releases Laplace DP noisy metric and charges epsilon=0.25!
	scrubReleased := runCLI("privacy-scrub",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--payload", rawPII,
		"--raw-metric", "250",
		"--cohort", "16",
	)
	if (!strings.Contains(scrubReleased, `"k_anonymity_satisfied": true`) && !strings.Contains(scrubReleased, `"k_anonymity_satisfied":true`)) ||
		(!strings.Contains(scrubReleased, `"suppressed_metric": false`) && !strings.Contains(scrubReleased, `"suppressed_metric":false`)) ||
		(!strings.Contains(scrubReleased, `"remaining_epsilon": 3.75`) && !strings.Contains(scrubReleased, `"remaining_epsilon":3.75`)) {
		t.Fatalf("expected Laplace DP telemetry release with remaining_epsilon=3.75:\n%s", scrubReleased)
	}

	// =========================================================================
	// PILLAR 2: Datalog / Rego-Style Declarative Policy-as-Code Gatekeeper
	// =========================================================================
	polCfg := runCLI("policy-bundle",
		"--org-id", org.OrgID,
		"--bundle-id", "bndl_sovereign_prod",
		"--version", "v1.4.0",
		"--enabled=true",
	)
	if !strings.Contains(polCfg, `"bundle_id": "bndl_sovereign_prod"`) && !strings.Contains(polCfg, `"bundle_id":"bndl_sovereign_prod"`) {
		t.Fatalf("unexpected policy-bundle output:\n%s", polCfg)
	}

	// 2a. Production deploy missing PQC signature & Enclave PCR -> REJECTED with explicit Datalog reasons!
	evalDeny := runCLI("policy-eval",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--role", "developer",
		"--action", "deploy",
		"--env-kind", "production",
		"--public-cidr=true",
	)
	if !strings.Contains(evalDeny, `"verdict": "rejected"`) ||
		!strings.Contains(evalDeny, `production_requires_pqc_signature`) ||
		!strings.Contains(evalDeny, `production_requires_enclave_pcr`) ||
		!strings.Contains(evalDeny, `public_cidr_requires_egress_guard`) {
		t.Fatalf("expected Datalog gatekeeper rejection with all 3 violated predicates:\n%s", evalDeny)
	}

	// 2b. Production deploy WITH PQC signature, Enclave PCR verified, and Egress guard -> ADMITTED with proof steps!
	evalAllow := runCLI("policy-eval",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--role", "admin",
		"--action", "deploy",
		"--env-kind", "production",
		"--pqc=true",
		"--enclave=true",
		"--egress=true",
		"--public-cidr=true",
	)
	if !strings.Contains(evalAllow, `"verdict": "admitted"`) || !strings.Contains(evalAllow, `"allowed": true`) {
		t.Fatalf("expected Datalog gatekeeper admission with proof trace:\n%s", evalAllow)
	}

	// =========================================================================
	// PILLAR 3: CRDT Multi-Master Edge Config & Session State Convergence
	// =========================================================================
	// Partition edge-ap-south while concurrent writes hit HostAgent, edge-eu-west, and edge-ap-south!
	runCLI("crdt-mutate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--replica", "edge-ap-south",
		"--kind", "toggle_partition",
		"--partitioned=true",
	)
	runCLI("crdt-mutate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--replica", ha.HostID,
		"--kind", "set_register",
		"--key", "waf.edge_mode",
		"--value", "strict-paranoia-l2",
	)
	runCLI("crdt-mutate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--replica", "edge-eu-west",
		"--kind", "add_set",
		"--key", "banned_cidrs",
		"--value", "198.51.100.0/24",
	)
	runCLI("crdt-mutate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--replica", "edge-ap-south",
		"--kind", "add_set",
		"--key", "banned_cidrs",
		"--value", "203.0.113.0/24",
	)

	divergedSync := runCLI("crdt-sync",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
	)
	if !strings.Contains(divergedSync, `"converged": false`) && !strings.Contains(divergedSync, `"converged":false`) {
		t.Fatalf("expected CRDT mesh diverged while edge-ap-south is partitioned:\n%s", divergedSync)
	}

	// Heal partition and run bidirectional DeltaBatch gossip sync -> 100% Merkle convergence!
	runCLI("crdt-mutate",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--replica", "edge-ap-south",
		"--kind", "toggle_partition",
		"--partitioned=false",
	)
	healedSync := runCLI("crdt-sync",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
	)
	if (!strings.Contains(healedSync, `"converged": true`) && !strings.Contains(healedSync, `"converged":true`)) ||
		(!strings.Contains(healedSync, `"unique_digests": 1`) && !strings.Contains(healedSync, `"unique_digests":1`)) {
		t.Fatalf("expected 100%% CRDT Merkle convergence after partition heal:\n%s", healedSync)
	}

	// Verify HostAgent live HTTP edge CRDT state endpoint (`GET /_rawxforge/crdt/state?env_id=...`)
	crdtEdgeResp, err := http.Get("http://" + ha.HTTPAddr + "/_rawxforge/crdt/state?env_id=" + prodEnv.EnvID)
	if err != nil {
		t.Fatalf("GET /_rawxforge/crdt/state failed: %v", err)
	}
	crdtEdgeRaw, _ := io.ReadAll(crdtEdgeResp.Body)
	_ = crdtEdgeResp.Body.Close()
	if crdtEdgeResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(crdtEdgeRaw), "strict-paranoia-l2") ||
		!strings.Contains(string(crdtEdgeRaw), "203.0.113.0/24") {
		t.Fatalf("expected HostAgent edge replica converged with peer mutations, got %d:\n%s", crdtEdgeResp.StatusCode, string(crdtEdgeRaw))
	}

	// =========================================================================
	// PILLAR 4: eBPF-Style Syscall & Process Behavioral Sandboxing Profiles
	// =========================================================================
	sbCfg := runCLI("sandbox-profile",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--enabled=true",
		"--mode", "enforce",
		"--auto-quarantine=true",
	)
	if !strings.Contains(sbCfg, `"mode": "enforce"`) {
		t.Fatalf("unexpected sandbox-profile output:\n%s", sbCfg)
	}

	// 4a. Allowed /tmp write
	sbAllow := runCLI("sandbox-audit",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--workload", "api-worker",
		"--category", "file_write",
		"--path", "/tmp/worker-spool.json",
	)
	if !strings.Contains(sbAllow, `"action": "allowed"`) {
		t.Fatalf("expected /tmp/worker-spool.json write allowed:\n%s", sbAllow)
	}

	// 4b. Critical ptrace syscall -> BLOCKED + AUTO-QUARANTINED on HostAgent!
	sbQuarantine := runCLI("sandbox-audit",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--workload", "api-worker",
		"--category", "syscall",
		"--syscall", "ptrace",
	)
	if !strings.Contains(sbQuarantine, `"action": "quarantined"`) || !strings.Contains(sbQuarantine, `"quarantined": true`) {
		t.Fatalf("expected critical ptrace syscall to auto-quarantine workload on HostAgent:\n%s", sbQuarantine)
	}

	// 4c. Release quarantine via CLI, then record one clean port check so UI displays rich multi-row event ledger!
	sbReleased := runCLI("sandbox-profile",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--release-quarantine=true",
	)
	if !strings.Contains(sbReleased, `"quarantined": false`) {
		t.Fatalf("expected quarantine released:\n%s", sbReleased)
	}
	runCLI("sandbox-audit",
		"--org-id", org.OrgID,
		"--server-id", srvRec.ServerID,
		"--workload", "edge-proxy",
		"--category", "net_connect",
		"--port", "6667",
	)

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION V17 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave13#SovereignPrivacyPolicyDR!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, filepath.Join(baseDir, "wave13-dr-restored"), snapBytes, "Wave13#SovereignPrivacyPolicyDR!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TablePrivacyPipelines,
		domain.TableAdmissionPolicies,
		domain.TableCRDTMeshes,
		domain.TableSandboxProfiles,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 13 Migration v17 table %s, got %v", tbl, drRep.TableRowCounts)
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
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			el.scrollIntoView({ behavior: 'instant', block: '`+block+`' });
			void document.body.offsetHeight;
			el.scrollIntoView({ behavior: 'instant', block: '`+block+`' });
			return '';
		})()`)
		time.Sleep(80 * time.Millisecond)
		cdp.evalString(t, `document.getElementById('`+id+`')?.scrollIntoView({ behavior: 'instant', block: '`+block+`' }) || ''`)
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave13-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /observability: Privacy Redaction & DP Pipeline + copy-button verification
	_ = cdp.call(t, "Browser.grantPermissions", map[string]any{
		"origin":      baseURL,
		"permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"},
	})
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("privacy-redaction-section", "start")
	privCopyCheck := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#privacy-redaction-section button.rf-copy-btn');
		const tip = btn?.nextElementSibling;
		if (!btn || !tip) return 'missing';
		btn.click();
		return JSON.stringify({
			disabled: btn.disabled,
			roleStatus: tip.getAttribute('role'),
			hasVerifiedBadge: document.getElementById('privacy-redaction-section')?.innerText.includes('HMAC Verified'),
		});
	})()`)
	time.Sleep(220 * time.Millisecond)
	privCopyAfter := cdp.evalString(t, `(() => {
		const btn = document.querySelector('#privacy-redaction-section button.rf-copy-btn');
		const tip = btn?.nextElementSibling;
		const cs = tip ? getComputedStyle(tip) : null;
		return JSON.stringify({
			hasState: btn?.hasAttribute('data-copied') || btn?.hasAttribute('data-failed'),
			tipOpacity: cs?.opacity || '',
			tipDisplay: cs?.display || '',
			tipText: (tip?.textContent || '').trim(),
		});
	})()`)
	if !strings.Contains(privCopyCheck, `"disabled":false`) ||
		!strings.Contains(privCopyCheck, `"roleStatus":"status"`) ||
		!strings.Contains(privCopyCheck, `"hasVerifiedBadge":true`) ||
		!strings.Contains(privCopyAfter, `"hasState":true`) ||
		!strings.Contains(privCopyAfter, `"tipOpacity":"1"`) {
		t.Fatalf("unexpected copy-button behavior on /observability: before=%s after=%s", privCopyCheck, privCopyAfter)
	}
	saveShot("after-wave13-observability-privacy-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability privacy")

	// 2. /organizations: Datalog Gatekeeper + component-specific-light-dark-theme verification
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("datalog-gatekeeper-section", "start")
	darkSurfaceState := cdp.evalString(t, `(() => {
		const surf = document.querySelector('#datalog-gatekeeper-section .rf-dark-code-surface');
		if (!surf) return 'missing';
		const cs = getComputedStyle(surf);
		return JSON.stringify({
			colorScheme: cs.colorScheme,
			bg: cs.backgroundColor,
			fg: cs.color,
			hasAdmitted: document.getElementById('datalog-gatekeeper-section')?.innerText.includes('ADMITTED'),
			hasRejected: document.getElementById('datalog-gatekeeper-section')?.innerText.includes('REJECTED'),
		});
	})()`)
	if !strings.Contains(darkSurfaceState, `"bg":"rgb(15, 23, 42)"`) ||
		!strings.Contains(darkSurfaceState, `"fg":"rgb(226, 232, 240)"`) ||
		!strings.Contains(darkSurfaceState, `"hasAdmitted":true`) ||
		!strings.Contains(darkSurfaceState, `"hasRejected":true`) {
		t.Fatalf("unexpected dark code surface or gatekeeper state on /organizations: %s", darkSurfaceState)
	}
	saveShot("after-wave13-organizations-gatekeeper-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations gatekeeper")

	// 3. /networking: CRDT Multi-Master Mesh + sortable-table verification
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("crdt-mesh-section", "start")
	crdtSortState := cdp.evalString(t, `(() => {
		const tbl = document.querySelector('#crdt-mesh-section table.rf-sortable-table');
		if (!tbl) return 'missing';
		const headers = [...tbl.querySelectorAll('thead th[scope="col"]')];
		const regionBtn = headers[1]?.querySelector('button[command="--sort"]');
		if (!regionBtn) return 'missing-btn';
		regionBtn.click();
		return JSON.stringify({
			activeSort: headers[1].getAttribute('aria-sort'),
			otherHasAriaSort: headers.filter((_, idx) => idx !== 1).some((h) => h.hasAttribute('aria-sort')),
			btnHasAriaSort: regionBtn.hasAttribute('aria-sort'),
			firstRowRegion: tbl.tBodies[0]?.rows[0]?.cells[1]?.textContent?.trim() || '',
			rowCount: tbl.tBodies[0]?.rows?.length || 0,
			statusText: document.getElementById(tbl.dataset.sortStatus)?.textContent || '',
			convergedVisible: document.getElementById('crdt-mesh-section')?.innerText.includes('Converged (1 Merkle Digest)'),
		});
	})()`)
	if !strings.Contains(crdtSortState, `"activeSort":"ascending"`) ||
		!strings.Contains(crdtSortState, `"otherHasAriaSort":false`) ||
		!strings.Contains(crdtSortState, `"btnHasAriaSort":false`) ||
		!strings.Contains(crdtSortState, `"firstRowRegion":"ap-south"`) ||
		!strings.Contains(crdtSortState, `Sorted by Region, ascending`) ||
		!strings.Contains(crdtSortState, `"convergedVisible":true`) {
		t.Fatalf("unexpected sortable-table or CRDT convergence state on /networking: %s", crdtSortState)
	}
	time.Sleep(120 * time.Millisecond)
	saveShot("after-wave13-networking-crdt-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking crdt")

	// 4. /servers: Behavioral Sandboxing Profiles + preset toolbar + dark surface + sortable events
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("behavioral-sandbox-section", "start")
	sbUIState := cdp.evalString(t, `(() => {
		const sec = document.getElementById('behavioral-sandbox-section');
		const shadowBtn = sec?.querySelector('button[command="--sandbox-preset-etc-shadow"]');
		shadowBtn?.click();
		return JSON.stringify({
			hasEnforcing: sec?.innerText.includes('Enforcing'),
			shadowPressed: shadowBtn?.getAttribute('aria-pressed'),
			pathVal: document.getElementById('sbx-aud-path')?.value,
		});
	})()`)
	if !strings.Contains(sbUIState, `"hasEnforcing":true`) ||
		!strings.Contains(sbUIState, `"shadowPressed":"true"`) ||
		!strings.Contains(sbUIState, `"pathVal":"/etc/shadow"`) {
		t.Fatalf("unexpected Behavioral Sandbox UI state on /servers: %s", sbUIState)
	}
	saveShot("after-wave13-servers-sandbox-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers sandbox")

	// Mobile 390x844 captures & overflow verification across all 4 Wave 13 surfaces
	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("privacy-redaction-section", "start")
	saveShot("after-wave13-observability-privacy-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability privacy")

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	scrollSection("datalog-gatekeeper-section", "start")
	saveShot("after-wave13-organizations-gatekeeper-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations gatekeeper")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("crdt-mesh-section", "start")
	saveShot("after-wave13-networking-crdt-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking crdt")

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("behavioral-sandbox-section", "start")
	saveShot("after-wave13-servers-sandbox-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers sandbox")
}
