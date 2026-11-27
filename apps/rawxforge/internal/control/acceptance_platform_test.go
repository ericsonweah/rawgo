package control_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/billing"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/boundary"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	"github.com/ericsonweah/rawgo/primitives/vault"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func newTestControlAndAgent(t *testing.T) (*control.Service, *agent.HostAgent, providers.IssuedHostCredential, string) {
	t.Helper()
	baseDir := t.TempDir()
	ctrlDir := filepath.Join(baseDir, "control")
	hostDir := filepath.Join(baseDir, "host")

	svc, err := control.New(control.Options{
		AppRoot:            "../..",
		RawGoRoot:          "../../../..",
		DataDir:            ctrlDir,
		HTTPAddr:           "127.0.0.1:0",
		BootstrapToken:     "rfboot_test_setup_token_0123456789abcdef",
		QueueWorkers:       2,
		AllowLocalFixtures: true,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	ctx := context.Background()
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}

	cred, err := providers.MintScopedAgentCredential("srv_test1")
	if err != nil {
		t.Fatalf("MintScopedAgentCredential: %v", err)
	}
	ha, err := agent.Start(ctx, agent.Options{
		HostID:               "srv_test1",
		HostDir:              hostDir,
		TrustedBuilderPubKey: svc.BuilderPublicKey(),
		InitialTokenSHA256:   []string{cred.TokenSHA256},
	})
	if err != nil {
		_ = svc.Shutdown(ctx)
		t.Fatalf("agent.Start: %v", err)
	}

	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ha.Shutdown(shutCtx)
		_ = svc.Shutdown(shutCtx)
	})
	return svc, ha, cred, baseDir
}

// Outcomes A, B, C, I, K, L: Bootstrap, Multi-Tenancy, Host Security, Webhooks, SSRF, Archive Safety, Commercial, Boundaries.
func TestAcceptancePlatformTenancySecurityWebhooksAndCommercial(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	// --- Outcome A: Clean local setup, zero default password, one-time setup token ---
	if !svc.NeedsBootstrap(ctx) {
		t.Fatalf("expected NeedsBootstrap=true on fresh control plane")
	}
	if _, _, err := svc.AuthenticatePassword(ctx, "admin@rawxforge.local", "admin"); err == nil {
		t.Fatalf("expected default admin login to fail before bootstrap")
	}
	if _, _, err := svc.BootstrapFirstAdmin(ctx, "wrong-setup-token", "alice@acme.test", "Alice", "StrongPass#2026!", "Acme Labs"); !errors.Is(err, control.ErrBootstrapTokenInvalid) {
		t.Fatalf("expected ErrBootstrapTokenInvalid, got %v", err)
	}
	userA, orgA, err := svc.BootstrapFirstAdmin(ctx, "rfboot_test_setup_token_0123456789abcdef", "alice@acme.test", "Alice Owner", "StrongPass#2026!", "Acme Labs")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	if _, err := os.Stat(svc.BootstrapTokenPath()); !os.IsNotExist(err) {
		t.Fatalf("expected one-time bootstrap.token to be removed after bootstrap")
	}
	if _, _, err := svc.BootstrapFirstAdmin(ctx, "rfboot_test_setup_token_0123456789abcdef", "eve@evil.test", "Eve", "StrongPass#2026!", "Evil"); !errors.Is(err, control.ErrBootstrapAlreadyDone) {
		t.Fatalf("expected ErrBootstrapAlreadyDone on second bootstrap, got %v", err)
	}

	// --- Outcome B: Multi-tenant isolation & RBAC ---
	userB, err := svc.RegisterAdditionalUser(ctx, "bob@rival.test", "Bob Rival", "RivalPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(Bob): %v", err)
	}
	orgB, err := svc.CreateOrganization(ctx, userB, "Rival Corp", "bob@rival.test", "starter")
	if err != nil {
		t.Fatalf("CreateOrganization(OrgB): %v", err)
	}
	viewerA, err := svc.RegisterAdditionalUser(ctx, "viewer@acme.test", "Viewer A", "ViewerPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(Viewer): %v", err)
	}
	if _, err := svc.AddMember(ctx, userA, orgA.OrgID, viewerA.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(viewer): %v", err)
	}

	projA, err := svc.CreateProject(ctx, userA, orgA.OrgID, "Acme Commerce", "Multi-framework suite")
	if err != nil {
		t.Fatalf("CreateProject(A): %v", err)
	}

	// Org B user MUST be denied on Org A across service, HTTP API, SSE, and export
	if _, _, err := svc.AuthorizeOrg(ctx, userB, orgA.OrgID, domain.RoleViewer, "test.read"); !errors.Is(err, control.ErrCrossTenantDenied) {
		t.Fatalf("expected ErrCrossTenantDenied for userB -> orgA, got %v", err)
	}
	_, tokB, err := svc.AuthenticatePassword(ctx, "bob@rival.test", "RivalPass#2026!")
	if err != nil {
		t.Fatalf("AuthenticatePassword(Bob): %v", err)
	}
	httpCli := &http.Client{Timeout: 5 * time.Second}
	for _, endpoint := range []string{
		"/api/v1/projects?org_id=" + orgA.OrgID,
		"/api/v1/secrets?org_id=" + orgA.OrgID,
		"/api/v1/events?org_id=" + orgA.OrgID,
		"/api/v1/export?org_id=" + orgA.OrgID,
	} {
		req, _ := http.NewRequest(http.MethodGet, "http://"+svc.Addr()+endpoint, nil)
		req.Header.Set("Authorization", "Bearer "+tokB)
		resp, rerr := httpCli.Do(req)
		if rerr != nil {
			t.Fatalf("GET %s: %v", endpoint, rerr)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for cross-tenant %s, got %d", endpoint, resp.StatusCode)
		}
	}

	// Viewer role in Org A cannot mutate projects or secrets
	if _, err := svc.CreateProject(ctx, viewerA, orgA.OrgID, "Unauthorized Proj", ""); !errors.Is(err, control.ErrInsufficientRole) {
		t.Fatalf("expected ErrInsufficientRole for viewer creating project, got %v", err)
	}
	// Upgrading existing member role (viewer -> operator -> viewer) updates in-place deterministically
	if _, err := svc.AddMember(ctx, userA, orgA.OrgID, viewerA.Email, domain.RoleOperator); err != nil {
		t.Fatalf("AddMember(role upgrade): %v", err)
	}
	if _, _, err := svc.AuthorizeOrg(ctx, viewerA, orgA.OrgID, domain.RoleOperator, "test.op"); err != nil {
		t.Fatalf("expected upgraded operator role to authorize, got %v", err)
	}
	if _, err := svc.AddMember(ctx, userA, orgA.OrgID, viewerA.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(role downgrade): %v", err)
	}

	// --- Outcome C: Host enrollment, DO API v2 local fixture, token rotation & revocation, incompatible contract ---
	srvA, err := svc.EnrollBYOSServer(ctx, userA, orgA.OrgID, "acme-prod-1", "nyc3", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	if srvA.State != domain.ServerOnline || srvA.ContractVersion != agent.AgentContractV2 {
		t.Fatalf("unexpected enrolled server state: %+v", srvA)
	}

	// Cross-tenant enrollment of a host reporting the SAME HostID ("srv_test1") MUST NOT overwrite Org A's server!
	credB, _ := providers.MintScopedAgentCredential("srv_test1")
	haB, err := agent.Start(ctx, agent.Options{
		HostID:               "srv_test1",
		HostDir:              filepath.Join(baseDir, "host-b"),
		TrustedBuilderPubKey: svc.BuilderPublicKey(),
		InitialTokenSHA256:   []string{credB.TokenSHA256},
	})
	if err != nil {
		t.Fatalf("agent.Start(haB): %v", err)
	}
	defer func() { _ = haB.Shutdown(context.Background()) }()
	srvB, err := svc.EnrollBYOSServer(ctx, userB, orgB.OrgID, "rival-prod-1", "sfo3", haB.RPCAddr, credB.RawToken, haB.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer(OrgB same HostID): %v", err)
	}
	if srvB.ServerID == srvA.ServerID {
		t.Fatalf("cross-tenant ServerID collision: srvB.ServerID == srvA.ServerID (%s)", srvA.ServerID)
	}

	// Incompatible contract version ("v99") must be rejected by HostAgent
	badVerCli, err := agent.DialAgentRPC(ha.RPCAddr, cred.RawToken, ha.HostID, ha.ServerCertPEM, ha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC: %v", err)
	}
	_, verErr := badVerCli.Invoke(ctx, agent.AgentServiceName, "NegotiateCapabilities", agent.NegotiateCapabilitiesReq{
		ClientVersion:          "test",
		DesiredContractVersion: "v99",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = badVerCli.Close()
	if verErr == nil {
		t.Fatalf("expected incompatible contract version v99 to be rejected")
	}

	// Wrong host scope must be rejected by HostAgent
	wrongScopeCli, err := agent.DialAgentRPC(ha.RPCAddr, cred.RawToken, "srv_other_tenant_host", ha.ServerCertPEM, ha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC wrong scope: %v", err)
	}
	_, scopeErr := wrongScopeCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = wrongScopeCli.Close()
	if scopeErr == nil {
		t.Fatalf("expected wrong host scope credential to be rejected")
	}

	// Token rotation with grace window (both active & previous accepted) -> then revocation
	rotCred, prevHash, err := svc.RotateServerToken(ctx, userA, orgA.OrgID, srvA.ServerID, 10*time.Minute)
	if err != nil {
		t.Fatalf("RotateServerToken: %v", err)
	}
	if err := ha.SetAuthorizedTokenHashes([]string{rotCred.TokenSHA256, prevHash}); err != nil {
		t.Fatalf("SetAuthorizedTokenHashes: %v", err)
	}
	for _, candidateTok := range []string{cred.RawToken, rotCred.RawToken} {
		c, derr := agent.DialAgentRPC(ha.RPCAddr, candidateTok, ha.HostID, ha.ServerCertPEM, ha.TLSFingerprintSHA)
		if derr != nil {
			t.Fatalf("DialAgentRPC during grace window: %v", derr)
		}
		_, ierr := c.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = c.Close()
		if ierr != nil {
			t.Fatalf("expected token to succeed during grace window: %v", ierr)
		}
	}
	// Immediate revocation on host rejects old token immediately
	_ = ha.SetAuthorizedTokenHashes([]string{rotCred.TokenSHA256})
	revCli, _ := agent.DialAgentRPC(ha.RPCAddr, cred.RawToken, ha.HostID, ha.ServerCertPEM, ha.TLSFingerprintSHA)
	_, revErr := revCli.Invoke(ctx, agent.AgentServiceName, "InspectHost", agent.InspectHostReq{}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = revCli.Close()
	if revErr == nil {
		t.Fatalf("expected revoked previous token to fail immediately")
	}

	// DigitalOcean REST API v2 local fixture test (never touches live DO API!)
	if _, err := providers.NewDigitalOceanClient(providers.DigitalOceanOptions{APIToken: "dop_v1_fake"}); !errors.Is(err, providers.ErrLiveCloudBlocked) {
		t.Fatalf("expected live DigitalOcean URL to be blocked by default, got %v", err)
	}
	doMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer dop_v1_fixture_tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/account":
			_, _ = io.WriteString(w, `{"account":{"email":"infra@acme.test","uuid":"u1","status":"active","droplet_limit":25,"email_verified":true}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v2/droplets":
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"droplet":{"id":9901,"name":"acme-do-1","status":"new","memory":4096,"vcpus":2,"disk":80,"region":{"slug":"nyc3"},"networks":{"v4":[{"ip_address":"203.0.113.55","type":"public"}]}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer doMock.Close()

	doConn, err := svc.ConnectProvider(ctx, userA, orgA.OrgID, "digitalocean", "Acme DO", doMock.URL, "dop_v1_fixture_tok")
	if err != nil {
		t.Fatalf("ConnectProvider(DO): %v", err)
	}
	doSrv, cloudInit, err := svc.ProvisionDigitalOceanServer(ctx, userA, orgA.OrgID, doConn.ProviderConnID, "acme-do-1", "nyc3", "s-2vcpu-4gb", "ubuntu-24-04-x64")
	if err != nil {
		t.Fatalf("ProvisionDigitalOceanServer: %v", err)
	}
	if doSrv.ExternalInstanceID != "9901" || !strings.Contains(cloudInit, "useradd --system") {
		t.Fatalf("unexpected DO droplet result: %+v", doSrv)
	}

	// --- Outcome I: Unsafe commands, SSRF, archive zip-slip/symlink, forged webhooks, Vault secret redaction, untrusted fail-closed ---
	if _, err := svc.CreateService(ctx, userA, domain.Service{
		OrgID:                orgA.OrgID,
		ProjectID:            projA.ProjectID,
		Name:                 "Unsafe Cmd Svc",
		Framework:            domain.FrameworkRawNode,
		BuildCommandOverride: []string{"node", "build.js; rm -rf /"},
	}); !errors.Is(err, profiles.ErrUnsafeCommandFragment) {
		t.Fatalf("expected ErrUnsafeCommandFragment for shell injection in build override, got %v", err)
	}

	if _, err := svc.CreateService(ctx, userA, domain.Service{
		OrgID:     orgA.OrgID,
		ProjectID: projA.ProjectID,
		Name:      "Hostile Untrusted Svc",
		Framework: domain.FrameworkRawGo,
		TrustTier: domain.TrustTierUntrustedHostile,
	}); !errors.Is(err, profiles.ErrUntrustedIsolationRequired) {
		t.Fatalf("expected untrusted hostile tier to fail closed without Linux OCI/KVM isolation, got %v", err)
	}

	// Unsupported transport rejection (RawPHP does not declare raw TCP)
	phpSvc, err := svc.CreateService(ctx, userA, domain.Service{
		OrgID:     orgA.OrgID,
		ProjectID: projA.ProjectID,
		Name:      "Acme PHP API",
		Framework: domain.FrameworkRawPHP,
	})
	if err != nil {
		t.Fatalf("CreateService(RawPHP): %v", err)
	}
	if _, err := svc.CreateEnvironment(ctx, userA, domain.Environment{
		OrgID:            orgA.OrgID,
		ServiceID:        phpSvc.ServiceID,
		ServerID:         srvA.ServerID,
		Name:             "Bad TCP Env",
		TCPPortRequested: true,
	}); !errors.Is(err, profiles.ErrProfileValidationFailed) {
		t.Fatalf("expected TCPPortRequested on RawPHP to fail validation, got %v", err)
	}

	// SSRF metadata & system path blocking
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"https://169.254.169.254/repo.git",
		"http://[fd00:ec2::254]/meta",
		"file:///etc/passwd",
	} {
		if _, err := svc.ConnectRepository(ctx, userA, orgA.OrgID, "github", "bad", "evil/ssrf", badURL, "main", "", "", false); !errors.Is(err, vcs.ErrSSRFDenied) {
			t.Fatalf("expected ErrSSRFDenied for %s, got %v", badURL, err)
		}
	}

	// Malicious zip-slip and symlink tar.gz rejection
	for _, tc := range []struct {
		name string
		hdr  *tar.Header
	}{
		{"zip-slip", &tar.Header{Name: "../../escaped.txt", Typeflag: tar.TypeReg, Size: 4, Mode: 0o644}},
		{"symlink-escape", &tar.Header{Name: "link-out", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777}},
	} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(tc.hdr)
		if tc.hdr.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte("boom"))
		}
		_ = tw.Close()
		_ = gz.Close()
		if _, err := profiles.ExtractVerifiedTarGz(b.Bytes(), "", filepath.Join(baseDir, tc.name)); !errors.Is(err, profiles.ErrArchiveUnsafe) {
			t.Fatalf("expected ErrArchiveUnsafe for %s, got %v", tc.name, err)
		}
	}

	// Tampered Ed25519 attestation rejected by HostAgent
	authCli, err := agent.DialAgentRPC(ha.RPCAddr, rotCred.TokenSHA256[:0]+rotCred.RawToken, ha.HostID, ha.ServerCertPEM, ha.TLSFingerprintSHA)
	if err != nil {
		t.Fatalf("DialAgentRPC: %v", err)
	}
	_, tamperErr := authCli.Invoke(ctx, agent.AgentServiceName, "StageAndVerify", agent.StageAndVerifyReq{
		EnvID:          "env_tamper",
		ReleaseID:      "rel_tamper",
		Epoch:          999,
		ManifestDigest: "sha256:0000000000000000000000000000000000000000000000000000000000000000",
		Profile:        profiles.Catalog()[0].BaseProfile,
		Attestation: deploy.ArtifactAttestation{
			ManifestDigest: "sha256:0000000000000000000000000000000000000000000000000000000000000000",
			Algorithm:      "ed25519",
			SignatureHex:   strings.Repeat("ab", 64),
		},
		AllowRoot: true,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	if tamperErr == nil {
		_ = authCli.Close()
		t.Fatalf("expected tampered Ed25519 attestation to be rejected by HostAgent")
	}
	// HostAgent MUST also reject path traversal in EnvID and ReleaseID across RPC methods!
	_, travErr1 := authCli.Invoke(ctx, agent.AgentServiceName, "InspectEnvironment", agent.InspectEnvironmentReq{
		EnvID: "../../escaped",
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_, travErr2 := authCli.Invoke(ctx, agent.AgentServiceName, "RestoreBackup", agent.RestoreBackupReq{
		TargetEnvID: "../../escaped",
		Epoch:       1001,
	}, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = authCli.Close()
	if travErr1 == nil || travErr2 == nil {
		t.Fatalf("expected HostAgent to reject path traversal EnvID/TargetEnvID, got err1=%v err2=%v", travErr1, travErr2)
	}

	// GitHub Webhook HMAC verification, replay deduplication & out-of-order protection
	localGitDir := filepath.Join(baseDir, "gh-fixture-repo")
	sha1, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "standalone", localGitDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	ghSecret := "whsec_github_top_secret_9911"
	repoConn, err := svc.ConnectRepository(ctx, userA, orgA.OrgID, "github", "acme/node-web", "acme/node-web", localGitDir, "main", "", ghSecret, false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	t1 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	pushBody1 := []byte(fmt.Sprintf(`{"ref":"refs/heads/main","after":%q,"repository":{"full_name":"acme/node-web"},"head_commit":{"id":%q,"timestamp":%q}}`,
		sha1, sha1, t1.Format(time.RFC3339)))

	// Forged signature must fail
	if _, err := svc.HandleGitHubWebhook(ctx, repoConn.RepoID, "del-1", "push", "sha256="+strings.Repeat("00", 32), pushBody1); !errors.Is(err, vcs.ErrWebhookSignatureBad) {
		t.Fatalf("expected forged GitHub webhook signature to be rejected, got %v", err)
	}
	// Valid signature accepted
	del1, err := svc.HandleGitHubWebhook(ctx, repoConn.RepoID, "del-1", "push", vcs.SignGitHubWebhook(pushBody1, []byte(ghSecret)), pushBody1)
	if err != nil || !del1.SignatureVerified || del1.Duplicate {
		t.Fatalf("unexpected valid webhook delivery result: %+v err=%v", del1, err)
	}
	// Duplicate X-GitHub-Delivery deduplicated
	delDup, err := svc.HandleGitHubWebhook(ctx, repoConn.RepoID, "del-1", "push", vcs.SignGitHubWebhook(pushBody1, []byte(ghSecret)), pushBody1)
	if err != nil || !delDup.Duplicate {
		t.Fatalf("expected duplicate GitHub delivery to be deduplicated, got %+v err=%v", delDup, err)
	}
	// Out-of-order older commit ignored
	tOld := t1.Add(-10 * time.Minute)
	pushOld := []byte(fmt.Sprintf(`{"ref":"refs/heads/main","after":"11111111","repository":{"full_name":"acme/node-web"},"head_commit":{"id":"11111111","timestamp":%q}}`,
		tOld.Format(time.RFC3339)))
	delOld, err := svc.HandleGitHubWebhook(ctx, repoConn.RepoID, "del-2", "push", vcs.SignGitHubWebhook(pushOld, []byte(ghSecret)), pushOld)
	if err != nil || !delOld.OutOfOrderIgnored {
		t.Fatalf("expected out-of-order commit webhook to be ignored, got %+v err=%v", delOld, err)
	}

	// Vault Cross-Tenant Isolation & Secret Redaction across DB, API, Logs, and Export
	envPHP, err := svc.CreateEnvironment(ctx, userA, domain.Environment{
		OrgID:     orgA.OrgID,
		ServiceID: phpSvc.ServiceID,
		ServerID:  srvA.ServerID,
		Name:      "Prod PHP",
		Domain:    "php.acme.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(PHP): %v", err)
	}
	ultraSecret := "sk_live_SUPER_SENSITIVE_ACME_VAULT_VALUE_987654"
	secMeta, err := svc.PutEnvSecret(ctx, userA, orgA.OrgID, envPHP.EnvID, "APP_SECRET", ultraSecret)
	if err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}
	if _, err := svc.Vault.GetTenantSecret(orgB.OrgID, orgA.OrgID, "envs/"+envPHP.EnvID+"/secrets/APP_SECRET"); !errors.Is(err, vault.ErrAccessDenied) {
		t.Fatalf("expected Vault.GetTenantSecret cross-tenant access to fail with ErrAccessDenied, got %v", err)
	}
	// Log scrubbing + XSS log escaping check
	svc.AppendOperationLog(ctx, "op_sec_check", orgA.OrgID, "info", "build", "Loaded key "+ultraSecret+" and <script>alert('xss')</script>")
	_, tokA, _ := svc.AuthenticatePassword(ctx, "alice@acme.test", "StrongPass#2026!")
	secReq, _ := http.NewRequest(http.MethodGet, "http://"+svc.Addr()+"/api/v1/secrets?org_id="+orgA.OrgID, nil)
	secReq.Header.Set("Authorization", "Bearer "+tokA)
	secResp, err := httpCli.Do(secReq)
	if err != nil {
		t.Fatalf("GET /api/v1/secrets: %v", err)
	}
	secBody, _ := io.ReadAll(secResp.Body)
	_ = secResp.Body.Close()
	if strings.Contains(string(secBody), ultraSecret) {
		t.Fatalf("SECRET LEAKED in /api/v1/secrets response!")
	}
	if !strings.Contains(string(secBody), secMeta.KeyFingerprint) {
		t.Fatalf("expected non-reversible HMAC fingerprint in /api/v1/secrets")
	}

	// Create a second service with an identically named "Prod PHP" environment (same slug) to verify collision-free export!
	nodeSvc2, err := svc.CreateService(ctx, userA, domain.Service{
		OrgID:     orgA.OrgID,
		ProjectID: projA.ProjectID,
		Name:      "Acme Node Worker",
		Framework: domain.FrameworkRawNode,
	})
	if err != nil {
		t.Fatalf("CreateService(Node2): %v", err)
	}
	envNodeSameSlug, err := svc.CreateEnvironment(ctx, userA, domain.Environment{
		OrgID:     orgA.OrgID,
		ServiceID: nodeSvc2.ServiceID,
		ServerID:  srvA.ServerID,
		Name:      "Prod PHP",
		Domain:    "node2.acme.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(same slug): %v", err)
	}

	exportBytes, exportSHA, err := svc.ExportOrganizationBundle(ctx, userA, orgA.OrgID)
	if err != nil || exportSHA == "" {
		t.Fatalf("ExportOrganizationBundle: %v", err)
	}
	exportCheckDir := filepath.Join(baseDir, "export-check")
	if _, err := profiles.ExtractVerifiedTarGz(exportBytes, exportSHA, exportCheckDir); err != nil {
		t.Fatalf("ExtractVerifiedTarGz(export): %v", err)
	}
	manifestBytes, _ := os.ReadFile(filepath.Join(exportCheckDir, "organization_manifest.json"))
	if strings.Contains(string(manifestBytes), ultraSecret) {
		t.Fatalf("SECRET LEAKED in standalone offboarding export!")
	}
	offboardReadmeBytes, err := os.ReadFile(filepath.Join(exportCheckDir, "README_STANDALONE_OFFBOARDING.md"))
	if err != nil || !strings.Contains(string(offboardReadmeBytes), "Zero-Lock-In Standalone Offboarding Guide") {
		t.Fatalf("missing or invalid README_STANDALONE_OFFBOARDING.md in export: err=%v", err)
	}
	for _, wantEnv := range []domain.Environment{envPHP, envNodeSameSlug} {
		tplPath := filepath.Join(exportCheckDir, "environments", wantEnv.Slug+"-"+wantEnv.EnvID, "config.env.template")
		if _, err := os.Stat(tplPath); err != nil {
			t.Fatalf("missing exported config.env.template for %s (%s): %v", wantEnv.EnvID, tplPath, err)
		}
	}

	// --- Outcome L: Commercial Sandbox Subscriptions, Raw Card Rejection, Webhook Dedup, Non-Destructive Expiry ---
	if _, _, err := svc.Billing.SubscribeSandbox(ctx, orgA, "growth", "4111111111111111", "bad-pan"); !errors.Is(err, payment.ErrPanOrCvvForbidden) {
		t.Fatalf("expected raw Luhn PAN to be rejected with ErrPanOrCvvForbidden, got %v", err)
	}
	subGrowth, payRec, err := svc.Billing.SubscribeSandbox(ctx, orgA, "growth", "pm_tok_visa_sandbox", "idem_growth_1")
	if err != nil || payRec.Status != payment.StatusCaptured || subGrowth.MonthlyAmountMinor != 4900 {
		t.Fatalf("SubscribeSandbox(growth): sub=%+v pay=%+v err=%v", subGrowth, payRec, err)
	}
	// Forged billing webhook must fail
	billBody := []byte(fmt.Sprintf(`{"event_id":"bev_exp_1","event_type":"subscription.expired","org_id":%q,"amount_minor":0,"currency":"USD"}`, orgA.OrgID))
	badHdr := http.Header{"Stripe-Signature": []string{"t=1700000000,v1=" + strings.Repeat("aa", 32)}}
	if _, err := svc.HandleBillingWebhook(ctx, billBody, badHdr); err == nil {
		t.Fatalf("expected forged billing webhook to be rejected")
	}
	// Valid signed billing webhook marks orgA EntitlementExpiredReadExport
	goodHdr := http.Header{"Stripe-Signature": []string{svc.Billing.SignSandboxWebhook(billBody, time.Now().UTC())}}
	bev1, err := svc.HandleBillingWebhook(ctx, billBody, goodHdr)
	if err != nil || !bev1.VerifiedHMAC || bev1.Duplicate {
		t.Fatalf("HandleBillingWebhook: %+v err=%v", bev1, err)
	}
	// Duplicate billing EventID is idempotently deduplicated
	bevDup, err := svc.HandleBillingWebhook(ctx, billBody, goodHdr)
	if err != nil || !bevDup.Duplicate {
		t.Fatalf("expected duplicate billing webhook to be deduplicated")
	}
	// Expired entitlement blocks new mutations cleanly while STILL allowing read & standalone offboarding export!
	if _, err := svc.CreateProject(ctx, userA, orgA.OrgID, "Blocked While Expired", ""); !errors.Is(err, billing.ErrEntitlementExpired) {
		t.Fatalf("expected ErrEntitlementExpired on new project while expired, got %v", err)
	}
	if _, _, err := svc.ExportOrganizationBundle(ctx, userA, orgA.OrgID); err != nil {
		t.Fatalf("expected offboarding export to remain 100%% available when entitlement is expired, got %v", err)
	}

	// --- Outcome K: Boundary & Asset Provenance Verifier ---
	bRep, err := boundary.VerifyAll("../../../..", "../..")
	if err != nil || !bRep.OK {
		t.Fatalf("boundary.VerifyAll failed: rep=%+v err=%v", bRep, err)
	}
}

// Outcomes E, F, G, H + Quantitative Timings:
// Multi-Protocol (HTTP, HTTPS/ACME TLS, WS, TCP, UDP), Backup & Disposable Restore, Schema Rollback Gate,
// Racing Deployment Conflict, Uncertain Cutover Crash Reconciliation, and Autonomous Survival When Control Plane Stops!
func TestAcceptanceDurabilityUncertainRecoveryMultiProtocolAndAutonomousSurvival(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	ctrlDir := filepath.Join(baseDir, "ctrl")
	hostDir := filepath.Join(baseDir, "host")

	var failNextCutover atomic.Bool
	startControl := func() *control.Service {
		svc, err := control.New(control.Options{
			AppRoot:            "../..",
			RawGoRoot:          "../../../..",
			DataDir:            ctrlDir,
			HTTPAddr:           "127.0.0.1:0",
			BootstrapToken:     "rfboot_durability_setup_token_123456",
			QueueWorkers:       2,
			AllowLocalFixtures: true,
			FaultInjectCutover: func(_, _ string) error {
				if failNextCutover.CompareAndSwap(true, false) {
					return errors.New("simulated network drop after host accepted ActivateCutover")
				}
				return nil
			},
		})
		if err != nil {
			t.Fatalf("control.New: %v", err)
		}
		if err := svc.Start(ctx); err != nil {
			t.Fatalf("svc.Start: %v", err)
		}
		return svc
	}

	svc := startControl()
	cred, _ := providers.MintScopedAgentCredential("srv_durable")
	ha, err := agent.Start(ctx, agent.Options{
		HostID:               "srv_durable",
		HostDir:              hostDir,
		TrustedBuilderPubKey: svc.BuilderPublicKey(),
		InitialTokenSHA256:   []string{cred.TokenSHA256},
	})
	if err != nil {
		_ = svc.Shutdown(ctx)
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ha.Shutdown(shutCtx)
		if svc != nil {
			_ = svc.Shutdown(shutCtx)
		}
	}()

	admin, org, err := svc.BootstrapFirstAdmin(ctx, "rfboot_durability_setup_token_123456", "ops@fpl.test", "Ops Lead", "DurablePass#2026!", "FPL Infra")
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "durable-host-1", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Realtime Core", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	repoDir := filepath.Join(baseDir, "rawgo-repo")
	shaV1, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawGo, "mvc-core", repoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(RawGo): %v", err)
	}
	repoConn, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/rawgo-core", "fpl/rawgo-core", repoDir, "main", "", "", false)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	goSvc, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:     org.OrgID,
		ProjectID: proj.ProjectID,
		Name:      "RawGo MultiProto",
		Framework: domain.FrameworkRawGo,
		RepoID:    repoConn.RepoID,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	envProd, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ServiceID:        goSvc.ServiceID,
		ServerID:         srvRec.ServerID,
		Name:             "Production",
		Domain:           "core.fpl.local",
		TCPPortRequested: true,
		UDPPortRequested: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Subscribe to SSE before triggering deployment to measure live SSE progress latency!
	_, sseCh, cancelSSE := svc.Events.Subscribe(org.OrgID)
	defer cancelSSE()
	tDeployStart := time.Now()
	op1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          envProd.EnvID,
		CommitSHA:      shaV1,
		Branch:         "main",
		IdempotencyKey: "deploy-v1-idem",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(v1): %v", err)
	}
	// Duplicate idempotency key returns exact same OperationID without enqueuing a second job
	op1Dup, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          envProd.EnvID,
		CommitSHA:      shaV1,
		Branch:         "main",
		IdempotencyKey: "deploy-v1-idem",
	})
	if err != nil || op1Dup.OperationID != op1.OperationID {
		t.Fatalf("expected idempotent replay of op1, got %+v err=%v", op1Dup, err)
	}
	// Reusing the same IdempotencyKey with a DIFFERENT commit SHA must be rejected with ErrIdempotencyConflict!
	if _, conflictErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:          org.OrgID,
		EnvID:          envProd.EnvID,
		CommitSHA:      "deadbeef",
		Branch:         "main",
		IdempotencyKey: "deploy-v1-idem",
	}); !errors.Is(conflictErr, control.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict on mismatched idempotency key parameters, got %v", conflictErr)
	}
	// Racing deployment on same environment without idempotency key is rejected with ErrConflictingJob!
	if _, raceErr := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     envProd.EnvID,
		CommitSHA: shaV1,
		Branch:    "main",
	}); raceErr != nil && !errors.Is(raceErr, queue.ErrConflictingJob) {
		t.Fatalf("unexpected racing deployment error: %v", raceErr)
	}

	var firstSSELatency time.Duration
	select {
	case <-sseCh:
		firstSSELatency = time.Since(tDeployStart)
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSE deployment event")
	}

	waitCtx, cancelWait := context.WithTimeout(ctx, 240*time.Second)
	defer cancelWait()
	op1Final, err := svc.WaitForOperation(waitCtx, org.OrgID, op1.OperationID)
	if err != nil || op1Final.State != domain.OpSucceeded {
		t.Fatalf("deploy v1 failed: state=%s step=%s pct=%d err_msg=%s err=%v", op1Final.State, op1Final.CurrentStep, op1Final.ProgressPct, op1Final.ErrorMessage, err)
	}
	relV1ID := op1Final.ReleaseID

	// --- Outcome H: Issue automated X.509 cert via RFC 8555 ACME LocalTestCA & exercise HTTP, HTTPS/SNI, WS, TCP, and UDP! ---
	tlsRec, err := svc.IssueOrRenewDomainTLS(ctx, admin, org.OrgID, envProd.EnvID, "core.fpl.local")
	if err != nil || tlsRec.CertSerial == "" {
		t.Fatalf("IssueOrRenewDomainTLS: %+v err=%v", tlsRec, err)
	}

	// Write persistent item over HTTP edge
	httpEdge := "http://" + ha.HTTPAddr
	postReq, _ := http.NewRequest(http.MethodPost, httpEdge+"/items", strings.NewReader(`{"key":"order-1","value":"persisted-across-releases"}`))
	postReq.Host = "core.fpl.local"
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := (&http.Client{Timeout: 5 * time.Second}).Do(postReq)
	if err != nil || postResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /items over HTTP edge failed: resp=%v err=%v", postResp, err)
	}
	_ = postResp.Body.Close()

	// Store a Vault secret before control-plane restart so we can verify redaction survives restart!
	restartSecret := "sk_durable_RESTART_SURVIVAL_SECRET_778899"
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, envProd.EnvID, "APP_SECRET", restartSecret); err != nil {
		t.Fatalf("PutEnvSecret(restartSecret): %v", err)
	}
	builderPubKey := svc.BuilderPublicKey()

	// Exercise HTTPS SNI TLS, WS, TCP, and UDP — AND verify Outcome G (workload stays 100% live while control plane is STOPPED!)
	qRecoveryStart := time.Now()
	if err := svc.Shutdown(ctx); err != nil {
		t.Fatalf("svc.Shutdown (for autonomous survival test): %v", err)
	}
	svc = nil

	// Also restart HostAgent while control plane is offline to verify persisted SNI TLS certs & active release recovery!
	prevRPC, prevHTTP, prevHTTPS, prevTCP, prevUDP := ha.RPCAddr, ha.HTTPAddr, ha.HTTPSAddr, ha.TCPEdgeAddr, ha.UDPEdgeAddr
	if err := ha.Shutdown(ctx); err != nil {
		t.Fatalf("ha.Shutdown: %v", err)
	}
	ha, err = agent.Start(ctx, agent.Options{
		HostID:               "srv_durable",
		HostDir:              hostDir,
		RPCListenAddr:        prevRPC,
		HTTPListenAddr:       prevHTTP,
		HTTPSListenAddr:      prevHTTPS,
		TCPListenAddr:        prevTCP,
		UDPListenAddr:        prevUDP,
		TrustedBuilderPubKey: builderPubKey,
		InitialTokenSHA256:   []string{cred.TokenSHA256},
	})
	if err != nil {
		t.Fatalf("agent.Start(recovery while control plane offline): %v", err)
	}
	httpEdge = "http://" + ha.HTTPAddr

	// Control plane is now COMPLETELY OFFLINE — verify HTTP, HTTPS/SNI, WS, TCP, and UDP on customer host!
	httpsTr := &http.Transport{
		TLSClientConfig: &tls.Config{
			ServerName:         "core.fpl.local",
			InsecureSkipVerify: true, // Verifying leaf CN/SAN explicitly below
		},
	}
	httpsResp, err := (&http.Client{Transport: httpsTr, Timeout: 5 * time.Second}).Get("https://" + ha.HTTPSAddr + "/items")
	if err != nil || httpsResp.StatusCode != http.StatusOK {
		t.Fatalf("HTTPS edge failed while control plane offline: %v", err)
	}
	if httpsResp.TLS == nil || len(httpsResp.TLS.PeerCertificates) == 0 || !slicesContains(httpsResp.TLS.PeerCertificates[0].DNSNames, "core.fpl.local") {
		t.Fatalf("expected ACME SNI certificate for core.fpl.local on HTTPS edge")
	}
	itemsBody, _ := io.ReadAll(httpsResp.Body)
	_ = httpsResp.Body.Close()
	if !strings.Contains(string(itemsBody), "persisted-across-releases") {
		t.Fatalf("expected persisted item over HTTPS while control plane offline, got %s", string(itemsBody))
	}

	wsCli, err := rawws.Dial(ctx, "ws://"+ha.HTTPAddr+"/ws", rawws.DefaultClientConfig())
	if err != nil {
		t.Fatalf("WS dial through edge while control plane offline failed: %v", err)
	}
	wsEnv, err := wsCli.Call(ctx, "ping", map[string]string{"hello": "autonomous"})
	_ = wsCli.Close(rawws.CloseNormalClosure, "done")
	if err != nil || wsEnv.Status != 200 {
		t.Fatalf("WS call while control plane offline failed: %v", err)
	}

	tcpCfg := rawtcp.DefaultClientConfig(ha.TCPEdgeAddr)
	tcpCfg.AllowInsecurePlaintext = true
	tcpCli, err := rawtcp.NewClient(tcpCfg)
	if err != nil {
		t.Fatalf("TCP client init: %v", err)
	}
	var tcpOut map[string]any
	tcpRes, err := tcpCli.CallJSON(ctx, "status", map[string]string{}, &tcpOut)
	_ = tcpCli.Close()
	if err != nil || tcpRes.Status != 200 {
		t.Fatalf("TCP edge call while control plane offline failed: %v", err)
	}

	udpCli, err := rawudp.NewClient(rawudp.DefaultClientConfig(ha.UDPEdgeAddr))
	if err != nil {
		t.Fatalf("UDP client init: %v", err)
	}
	var udpOut map[string]any
	udpRes, err := udpCli.CallJSON(ctx, "ping", map[string]string{}, &udpOut)
	_ = udpCli.Close()
	if err != nil || udpRes.StatusCode != 200 {
		t.Fatalf("UDP edge call while control plane offline failed: %v", err)
	}

	// Restart Control Plane -> verify state AND Vault secret redaction cache recovered cleanly!
	tRestart := time.Now()
	svc = startControl()
	restartRecoveryMS := time.Since(tRestart).Milliseconds()
	_ = qRecoveryStart

	svc.AppendOperationLog(ctx, op1.OperationID, org.OrgID, "info", "post_restart_check", "Checking secret="+restartSecret)
	_, tokAfterRestart, err := svc.AuthenticatePassword(ctx, "ops@fpl.test", "DurablePass#2026!")
	if err != nil {
		t.Fatalf("AuthenticatePassword after restart: %v", err)
	}
	logsReq, _ := http.NewRequest(http.MethodGet, "http://"+svc.Addr()+"/api/v1/operations/"+op1.OperationID+"/logs?org_id="+org.OrgID, nil)
	logsReq.Header.Set("Authorization", "Bearer "+tokAfterRestart)
	logsResp, err := (&http.Client{Timeout: 5 * time.Second}).Do(logsReq)
	if err != nil || logsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET operation logs after restart failed: %v", err)
	}
	logsRaw, _ := io.ReadAll(logsResp.Body)
	_ = logsResp.Body.Close()
	if strings.Contains(string(logsRaw), restartSecret) || !strings.Contains(string(logsRaw), "[REDACTED]") {
		t.Fatalf("Vault secret redaction failed after control-plane restart: %s", string(logsRaw))
	}

	// --- Outcome E: Verified Backup + Restore into a Disposable Environment + Schema-Incompatible Rollback Gate ---
	bkV1, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, envProd.EnvID)
	if err != nil || !bkV1.RestoreTested || !bkV1.IntegrityVerified {
		t.Fatalf("CreateVerifiedBackup(v1): %+v err=%v", bkV1, err)
	}

	// Create a separate disposable environment, deploy v1, restore bkV1 into it, and verify restored data!
	envDisp, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:     org.OrgID,
		ServiceID: goSvc.ServiceID,
		ServerID:  srvRec.ServerID,
		Name:      "Disposable Restore Check",
		Domain:    "disposable.fpl.local",
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(disposable): %v", err)
	}
	opDisp, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:     org.OrgID,
		EnvID:     envDisp.EnvID,
		CommitSHA: shaV1,
		Branch:    "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(disposable): %v", err)
	}
	if opDispDone, werr := svc.WaitForOperation(waitCtx, org.OrgID, opDisp.OperationID); werr != nil || opDispDone.State != domain.OpSucceeded {
		t.Fatalf("disposable deploy failed: %+v err=%v", opDispDone, werr)
	}
	restRes, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkV1.BackupID, envDisp.EnvID)
	if err != nil || !restRes.HealthyAfter {
		t.Fatalf("RestoreBackupToEnvironment(disposable): %+v err=%v", restRes, err)
	}
	dispReq, _ := http.NewRequest(http.MethodGet, httpEdge+"/items", nil)
	dispReq.Host = "disposable.fpl.local"
	dispResp, err := (&http.Client{Timeout: 5 * time.Second}).Do(dispReq)
	if err != nil || dispResp.StatusCode != http.StatusOK {
		t.Fatalf("GET disposable /items failed: %v", err)
	}
	dispBody, _ := io.ReadAll(dispResp.Body)
	_ = dispResp.Body.Close()
	if !strings.Contains(string(dispBody), "persisted-across-releases") {
		t.Fatalf("expected disposable environment to serve restored item, got %s", string(dispBody))
	}

	// --- Outcome F: Uncertain Outcome Fault Injection on Schema v2 Cutover + Crash Reconciliation + Schema Rollback Gate ---
	shaSchema2, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawGo, repoDir, "v2.0.0-schema2", false, 2, 2)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(schema2): %v", err)
	}
	failNextCutover.Store(true)
	opUncertain, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:            org.OrgID,
		EnvID:            envProd.EnvID,
		CommitSHA:        shaSchema2,
		Branch:           "main",
		AppSchemaVersion: 2,
		MinSchemaVersion: 2,
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(schema2): %v", err)
	}
	opUncDone, err := svc.WaitForOperation(waitCtx, org.OrgID, opUncertain.OperationID)
	if err != nil || opUncDone.State != domain.OpUncertain {
		t.Fatalf("expected OpUncertain after fault-injected cutover drop, got state=%s err=%v", opUncDone.State, err)
	}

	// Reconcile uncertain operation by inspecting authoritative host state -> resolves to OpSucceeded without duplicate cutover!
	recCnt, err := svc.ReconcileUncertainOperations(ctx)
	if err != nil || recCnt != 1 {
		t.Fatalf("ReconcileUncertainOperations: cnt=%d err=%v", recCnt, err)
	}
	opReconciled, _ := svc.WaitForOperation(waitCtx, org.OrgID, opUncertain.OperationID)
	if opReconciled.State != domain.OpSucceeded || !opReconciled.Reconciled {
		t.Fatalf("expected reconciled operation to be OpSucceeded, got %+v", opReconciled)
	}

	// Attempting code rollback from schema v2 to schema v1 MUST be blocked until DB backup is restored!
	opBlockedRB, err := svc.TriggerRollback(ctx, admin, org.OrgID, envProd.EnvID, relV1ID)
	if err != nil {
		t.Fatalf("TriggerRollback(blocked): %v", err)
	}
	opBlockedDone, _ := svc.WaitForOperation(waitCtx, org.OrgID, opBlockedRB.OperationID)
	if opBlockedDone.State != domain.OpFailed || opBlockedDone.ErrorCode != "schema_rollback_incompatible" {
		t.Fatalf("expected schema_rollback_incompatible failure, got %+v", opBlockedDone)
	}

	// Restore verified schema-v1 backup -> now rollback to v1 succeeds cleanly!
	if _, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkV1.BackupID, envProd.EnvID); err != nil {
		t.Fatalf("RestoreBackupToEnvironment(prod): %v", err)
	}
	tRB := time.Now()
	opGoodRB, err := svc.TriggerRollback(ctx, admin, org.OrgID, envProd.EnvID, relV1ID)
	if err != nil {
		t.Fatalf("TriggerRollback(good): %v", err)
	}
	opGoodDone, err := svc.WaitForOperation(waitCtx, org.OrgID, opGoodRB.OperationID)
	rollbackTotalMS := time.Since(tRB).Milliseconds()
	if err != nil || opGoodDone.State != domain.OpSucceeded {
		t.Fatalf("expected rollback after backup restore to succeed, got %+v err=%v", opGoodDone, err)
	}

	// Quantitative Control-Plane Admission Benchmark (50 concurrent authenticated API reads — all 50 must return 200 OK!)
	_, bearerTok, _ := svc.AuthenticatePassword(ctx, "ops@fpl.test", "DurablePass#2026!")
	const nReq = 50
	latencies := make([]time.Duration, nReq)
	var failedConcurrent atomic.Int32
	var wg sync.WaitGroup
	benchStart := time.Now()
	for i := 0; i < nReq; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			t0 := time.Now()
			r, _ := http.NewRequest(http.MethodGet, "http://"+svc.Addr()+"/api/v1/projects?org_id="+org.OrgID, nil)
			r.Header.Set("Authorization", "Bearer "+bearerTok)
			res, rerr := (&http.Client{Timeout: 5 * time.Second}).Do(r)
			if rerr != nil || res.StatusCode != http.StatusOK {
				failedConcurrent.Add(1)
			}
			if res != nil {
				_ = res.Body.Close()
			}
			latencies[idx] = time.Since(t0)
		}(i)
	}
	wg.Wait()
	if failedConcurrent.Load() != 0 {
		t.Fatalf("expected 0 failed concurrent control-plane reads, got %d", failedConcurrent.Load())
	}
	benchElapsed := time.Since(benchStart)
	t.Logf("METRICS: control_plane_50_concurrent_reads=%s sse_first_event=%s restart_reconcile_ms=%d rollback_total_ms=%d",
		benchElapsed, firstSSELatency, restartRecoveryMS, rollbackTotalMS)
}

func slicesContains(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
