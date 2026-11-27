package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestWave5EnterpriseSSOSBOMMaintenanceStatusAndRetention(t *testing.T) {
	ctx := context.Background()
	svc, haAlpha, credAlpha, baseDir := newTestControlAndAgent(t)

	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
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
		"wave5-admin@firstprinciplelab.test",
		"Enterprise Platform Owner",
		"FirstPrinciple#2026!",
		"First Principle Enterprise Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "enterprise-host-alpha", "iad1", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave5-cli-token", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-wave5-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI failed: %v\n%s", berr, string(out))
	}

	runCLI := func(args ...string) string {
		t.Helper()
		full := append([]string{args[0], "--server", baseURL, "--token", cliTokRaw}, args[1:]...)
		cmd := exec.CommandContext(ctx, cliBin, full...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// =========================================================================
	// PILLAR 1: Enterprise OIDC / OAuth 2.0 SSO & JIT Role Mapping (PKCE S256)
	// =========================================================================
	idp, err := auth.StartTestOIDCProvider("rawxforge-okta-client", "okta-vault-secret-2026", auth.TestOIDCUserIdentity{
		Subject:       "okta-uid-ada",
		Email:         "ada.sso@firstprinciplelab.test",
		EmailVerified: true,
		Name:          "Ada Lovelace (SSO)",
		HostedDomain:  "firstprinciplelab.test",
		Groups:        []string{"engineering", "sre-admins"},
		SigningAlg:    "ES256",
	})
	if err != nil {
		t.Fatalf("StartTestOIDCProvider: %v", err)
	}
	defer idp.Close()

	ssoOut := runCLI(
		"sso-config",
		"--org-id", org.OrgID,
		"--slug", "okta",
		"--name", "Okta Enterprise Workforce",
		"--issuer", idp.IssuerURL(),
		"--client-id", "rawxforge-okta-client",
		"--client-secret", "okta-vault-secret-2026",
		"--domains", "firstprinciplelab.test",
		"--groups", "sre-admins=admin,developers=operator",
		"--default-role", "viewer",
	)
	if !strings.Contains(ssoOut, "Okta Enterprise Workforce") || strings.Contains(ssoOut, "okta-vault-secret-2026") {
		t.Fatalf("expected saved OIDC SSO config without raw client_secret leak, got:\n%s", ssoOut)
	}

	// Full browser cookie-jar PKCE S256 OIDC redirect -> IdP -> callback -> JIT Admin session!
	jar, _ := cookiejar.New(nil)
	ssoBrowser := &http.Client{Jar: jar}
	ssoResp, err := ssoBrowser.Get(baseURL + "/auth/sso/start?org=" + org.Slug + "&provider=okta&return_to=/organizations")
	if err != nil {
		t.Fatalf("SSO browser flow failed: %v", err)
	}
	ssoHTMLBytes, _ := io.ReadAll(ssoResp.Body)
	ssoResp.Body.Close()
	ssoHTML := string(ssoHTMLBytes)
	if ssoResp.StatusCode != http.StatusOK || !strings.Contains(ssoHTML, "Ada Lovelace (SSO)") || !strings.Contains(ssoHTML, "Signed in via Enterprise OIDC SSO (admin)") {
		t.Fatalf("expected JIT-provisioned admin session via OIDC SSO, status=%d url=%s", ssoResp.StatusCode, ssoResp.Request.URL.String())
	}

	// Verify disallowed email domain is rejected at callback
	idp.SetNextUser(auth.TestOIDCUserIdentity{
		Subject:       "okta-intruder",
		Email:         "intruder@untrusted-domain.example",
		EmailVerified: true,
		Name:          "External User",
		SigningAlg:    "EdDSA",
	})
	jarBad, _ := cookiejar.New(nil)
	badBrowser := &http.Client{Jar: jarBad}
	badResp, err := badBrowser.Get(baseURL + "/auth/sso/start?org=" + org.Slug + "&provider=okta")
	if err != nil {
		t.Fatalf("rejected SSO flow HTTP error: %v", err)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	badResp.Body.Close()
	if !strings.Contains(badResp.Request.URL.Path, "/login") || !strings.Contains(string(badBody), "not in organization allowlist") {
		t.Fatalf("expected domain rejection redirect back to /login, got path=%s", badResp.Request.URL.Path)
	}

	// =========================================================================
	// PILLAR 2: Release SBOM & Signed SLSA v1.0 Provenance Policy Gate
	// =========================================================================
	repoDir := filepath.Join(baseDir, "wave5-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/supply-chain-app", "fpl/supply-chain-app", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Supply-Chain Verified Mesh", "Wave 5 E2E")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "verified-api",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:                     org.OrgID,
		ProjectID:                 proj.ProjectID,
		ServiceID:                 svcRec.ServiceID,
		ServerID:                  srvAlpha.ServerID,
		Name:                      "Production",
		Kind:                      "production",
		Domain:                    "wave5.mesh.local",
		RequireSignedSBOM:         true,
		RequireZeroThirdPartySBOM: true,
		AllowRootFixture:          true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	opDeploy, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	doneDeploy, err := svc.WaitForOperation(wctx, org.OrgID, opDeploy.OperationID)
	if err != nil || doneDeploy.State != domain.OpSucceeded {
		t.Fatalf("deployment with supply-chain gate failed: err=%v op=%+v", err, doneDeploy)
	}

	attestations := svc.ListOrgReleaseAttestations(ctx, org.OrgID)
	if len(attestations) != 1 || !attestations[0].VerifiedOnHost || !attestations[0].ZeroThirdPartyOK {
		t.Fatalf("expected 1 host-verified zero-3P release attestation, got %+v", attestations)
	}
	relID := attestations[0].ReleaseID

	cdxExport := runCLI("sbom-export", "--org-id", org.OrgID, "--release-id", relID, "--format", "cyclonedx")
	spdxExport := runCLI("sbom-export", "--org-id", org.OrgID, "--release-id", relID, "--format", "spdx")
	dsseExport := runCLI("sbom-export", "--org-id", org.OrgID, "--release-id", relID, "--format", "dsse")
	if !strings.Contains(cdxExport, `"bomFormat": "CycloneDX"`) || !strings.Contains(spdxExport, `"SPDX-2.3"`) || !strings.Contains(dsseExport, `"application/vnd.in-toto+json"`) {
		t.Fatalf("unexpected SBOM/DSSE exports:\ncdx=%s\nspdx=%s\ndsse=%s", cdxExport, spdxExport, dsseExport)
	}

	// Verify HostAgent rejects StageAndVerify when RequireSignedSBOM=true and SLSA envelope is tampered
	// EVEN when the OCI manifest Ed25519 attestation is 100% valid!
	realArt, err := svc.GetArtifact(ctx, org.OrgID, attestations[0].ArtifactID)
	if err != nil {
		t.Fatalf("GetArtifact: %v", err)
	}
	rpcCli, err := agent.DialAgentRPC(haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.HostID, haAlpha.ServerCertPEM, haAlpha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC HostAgent: %v", err)
	}
	var tamperedEnv sbom.DSSEEnvelope
	_ = json.Unmarshal([]byte(attestations[0].DSSEEnvelopeJSON), &tamperedEnv)
	tamperedEnv.Payload = base64.StdEncoding.EncodeToString([]byte(`{"_type":"tampered"}`))
	_, tamperErr := rpcCli.Invoke(ctx, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:             prodEnv.EnvID,
		ReleaseID:         "rel-tampered-999",
		Epoch:             100,
		ManifestDigest:    realArt.ManifestDigest,
		Profile:           deploy.DeploymentProfile{Entrypoint: "node", Args: []string{"server.js"}},
		Attestation:       realArt.Attestation,
		SLSAEnvelope:      &tamperedEnv,
		SBOMInventory:     &sbom.Inventory{},
		RequireSignedSBOM: true,
		AllowRoot:         true,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if tamperErr == nil || !strings.Contains(tamperErr.Error(), "SBOM/SLSA") {
		t.Fatalf("expected HostAgent SBOM/SLSA admission rejection, got: %v", tamperErr)
	}

	// =========================================================================
	// PILLAR 3: Edge Maintenance Curtain (CIDR Bypass) & Public Status Page
	// =========================================================================
	runCLI("probe-add", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--name", "Production HTTP Ingress", "--kind", "http", "--target", "http://"+haAlpha.HTTPAddr+"/healthz")
	runCLI("probe-run", "--org-id", org.OrgID)

	// Private by default before publishing -> 404
	privStatusResp, err := http.Get(baseURL + "/status/" + org.Slug)
	if err != nil {
		t.Fatalf("GET unpublished status page: %v", err)
	}
	privStatusResp.Body.Close()
	if privStatusResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when status page is unpublished, got %d", privStatusResp.StatusCode)
	}

	runCLI(
		"status-page",
		"--org-id", org.OrgID,
		"--enabled=true",
		"--title", "First Principle Cloud Status",
		"--subtitle", "Verified zero-dependency edge & service availability",
		"--announcement", "All edge POPs healthy.",
	)

	pubStatusResp, err := http.Get(baseURL + "/status/" + org.Slug + "/summary.json")
	if err != nil {
		t.Fatalf("GET status summary.json: %v", err)
	}
	pubStatusBytes, _ := io.ReadAll(pubStatusResp.Body)
	pubStatusResp.Body.Close()
	var sumOperational control.PublicStatusSummary
	if err := json.Unmarshal(pubStatusBytes, &sumOperational); err != nil || sumOperational.OverallState != "operational" {
		t.Fatalf("expected operational public status summary, got err=%v body=%s", err, string(pubStatusBytes))
	}

	edgeGet := func(path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+haAlpha.HTTPAddr+path, nil)
		req.Host = "wave5.mesh.local"
		req.Header.Set("Accept", "text/html")
		resp, gErr := http.DefaultClient.Do(req)
		if gErr != nil {
			t.Fatalf("edge GET %s: %v", path, gErr)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// Enable Maintenance Curtain WITH 127.0.0.1/32 operator bypass -> local test client bypasses to 200 OK!
	runCLI(
		"maintenance",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--title", "Planned Zero-Downtime Upgrade",
		"--message", "Database migration window active.",
		"--retry-after", "90",
		"--bypass-cidrs", "127.0.0.1/32,::1/128",
	)
	bypassResp, _ := edgeGet("/healthz")
	if bypassResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK via operator CIDR bypass 127.0.0.1/32, got %d", bypassResp.StatusCode)
	}

	// Switch bypass CIDR to 10.250.0.0/16 -> 127.0.0.1 is now treated as public visitor and gets 503 + Retry-After: 90!
	runCLI(
		"maintenance",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--enabled=true",
		"--title", "Planned Zero-Downtime Upgrade",
		"--message", "Database migration window active.",
		"--retry-after", "90",
		"--bypass-cidrs", "10.250.0.0/16",
	)
	curtainResp, curtainHTML := edgeGet("/healthz")
	if curtainResp.StatusCode != http.StatusServiceUnavailable || curtainResp.Header.Get("Retry-After") != "90" || !strings.Contains(curtainHTML, "Planned Zero-Downtime Upgrade") {
		t.Fatalf("expected 503 Maintenance Curtain with Retry-After=90, got code=%d hdr=%q body=%s", curtainResp.StatusCode, curtainResp.Header.Get("Retry-After"), curtainHTML)
	}
	// ACME HTTP-01 challenge path bypasses Maintenance Curtain even for non-allowlisted public IPs!
	acmeBypassResp, _ := edgeGet("/.well-known/acme-challenge/probe-token")
	if acmeBypassResp.StatusCode == http.StatusServiceUnavailable {
		t.Fatalf("expected /.well-known/acme-challenge/ to bypass 503 maintenance curtain")
	}

	// Public status page auto-derives "maintenance" while curtain is active!
	maintSumResp, _ := http.Get(baseURL + "/status/" + org.Slug + "/summary.json")
	maintSumRaw, _ := io.ReadAll(maintSumResp.Body)
	maintSumResp.Body.Close()
	if !strings.Contains(string(maintSumRaw), `"overall_state":"maintenance"`) && !strings.Contains(string(maintSumRaw), `"overall_state": "maintenance"`) {
		t.Fatalf("expected public status page to reflect active maintenance window: %s", string(maintSumRaw))
	}

	// =========================================================================
	// PILLAR 4: Automated Backup Retention, S3 Lifecycle Pruning & Sweeps
	// =========================================================================
	s3Srv := storage.NewTestS3Server("AKIA_WAVE5_RETENTION", "SECRET_WAVE5_SIGV4_RETENTION_2026", "us-east-1")
	defer s3Srv.Close()

	runCLI(
		"s3-config",
		"--org-id", org.OrgID,
		"--provider", "s3",
		"--endpoint", s3Srv.Server.URL,
		"--region", "us-east-1",
		"--bucket", "wave5-backups",
		"--prefix", "orgs/"+org.OrgID,
		"--access-key", "AKIA_WAVE5_RETENTION",
		"--secret-key", "SECRET_WAVE5_SIGV4_RETENTION_2026",
		"--auto-replicate",
	)

	// Capture 3 verified backups (all 3 auto-replicated to S3!)
	var bks []domain.BackupRecord
	for i := 0; i < 3; i++ {
		bk, bErr := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, prodEnv.EnvID)
		if bErr != nil {
			t.Fatalf("CreateVerifiedBackup #%d: %v", i+1, bErr)
		}
		if bk.S3ObjectKey == "" {
			t.Fatalf("expected backup #%d to auto-replicate to S3", i+1)
		}
		bks = append(bks, bk)
		time.Sleep(15 * time.Millisecond)
	}

	runCLI(
		"retention-config",
		"--org-id", org.OrgID,
		"--enabled=true",
		"--keep-last", "1",
		"--max-age-days", "30",
		"--min-healthy", "1",
		"--prune-s3=true",
		"--auto-backup-hours", "0",
	)
	sweepJSON := runCLI("retention-run", "--org-id", org.OrgID)
	var sweepRep control.RetentionSweepReport
	if err := json.Unmarshal([]byte(sweepJSON), &sweepRep); err != nil {
		t.Fatalf("unmarshal retention-run output: %v\n%s", err, sweepJSON)
	}
	if sweepRep.KeptCount != 1 || sweepRep.LocalPrunedCount != 2 || sweepRep.S3PrunedCount != 2 {
		t.Fatalf("expected kept=1, local_pruned=2, s3_pruned=2; got %+v", sweepRep)
	}
	// Newest backup archive still exists locally; older two archives were pruned from disk!
	if _, err := os.Stat(bks[2].ArchivePath); err != nil {
		t.Fatalf("expected newest backup archive %s to be retained: %v", bks[2].ArchivePath, err)
	}
	if _, err := os.Stat(bks[0].ArchivePath); !os.IsNotExist(err) {
		t.Fatalf("expected oldest backup archive %s to be pruned from disk", bks[0].ArchivePath)
	}

	// =========================================================================
	// DISASTER RECOVERY (.rfdr) ROUND-TRIP FOR ALL 4 MIGRATION v9 TABLES
	// =========================================================================
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave5#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoreDir := filepath.Join(baseDir, "wave5-dr-restored")
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, restoreDir, snapBytes, "Wave5#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableSSOConfigs,
		domain.TableReleaseAttestations,
		domain.TableStatusPages,
		domain.TableRetentionPolicies,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 5 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	// 1. Public /login with Enterprise OIDC SSO button + slug form
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	saveShot("after-wave5-login-sso-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /login")
	if hasSSO := cdp.evalString(t, `String(document.body.innerText.includes('Okta Enterprise Workforce') && document.getElementById('sso-org-slug')?.getAttribute('spellcheck') === 'false')`); hasSSO != "true" {
		t.Fatalf("expected Enterprise SSO provider button & spellcheck='false' on /login: %s", hasSSO)
	}

	// 2. Public /status/:org_slug (zero-JS-capable status & incident timeline)
	cdp.navigateAndWait(t, baseURL+"/status/"+org.Slug)
	saveShot("after-wave5-public-status-page-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /status/" + org.Slug)
	if hasStatus := cdp.evalString(t, `String(document.body.innerText.includes('First Principle Cloud Status') && document.body.innerText.includes('Scheduled Maintenance in Progress'))`); hasStatus != "true" {
		t.Fatalf("expected live status & maintenance banner on /status/:org_slug: %s", hasStatus)
	}

	// Sign in to console
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave5-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 3. /organizations: Enterprise OIDC SSO & JIT Role Mapping
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-wave5-organizations-sso-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /organizations")

	// 4. /deployments: Supply-Chain SBOM & Signed SLSA v1.0 Provenance Ledger
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave5-deployments-sbom-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /deployments")
	if hasSBOM := cdp.evalString(t, `String(Boolean(document.getElementById('sbom-ledger-heading')) && document.body.innerText.includes('Host Verified SLSA v1.0'))`); hasSBOM != "true" {
		t.Fatalf("expected Host Verified SLSA v1.0 ledger on /deployments: %s", hasSBOM)
	}

	// 5. /networking: Edge Maintenance Curtain & Automated Backup Retention Sweeps
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave5-networking-maintenance-retention-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking")

	// 6. /observability: Public Status Page Configuration
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-wave5-observability-status-cfg-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability")

	// Mobile 390x844 captures & overflow verification across all surfaces
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/status/"+org.Slug)
	saveShot("after-wave5-public-status-page-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /status/" + org.Slug)

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-wave5-organizations-sso-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /organizations")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave5-deployments-sbom-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /deployments")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave5-networking-maintenance-retention-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-wave5-observability-status-cfg-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability")
}
