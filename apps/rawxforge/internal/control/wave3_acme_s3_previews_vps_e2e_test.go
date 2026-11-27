package control_test

import (
	"bytes"
	"context"
	"crypto/tls"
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
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/providers"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestWave3ACMEHTTP01ALPN01S3ReplicationMultiVCSPreviewsAndHetznerVultr(t *testing.T) {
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
		"wave3-admin@firstprinciplelab.test",
		"Edge Infrastructure Lead",
		"FirstPrinciple#2026!",
		"First Principle Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "mesh-host-alpha", "nyc3", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave3-cli-token", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-wave3-cli")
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
	// PILLAR 4: Hetzner Cloud & Vultr VPS Provisioning Adapters + Quota Guard
	// =========================================================================
	htzFixture := providers.NewTestHetznerServer("htz_live_tok_2026")
	defer htzFixture.Close()
	vltrFixture := providers.NewTestVultrServer("vltr_live_tok_2026")
	defer vltrFixture.Close()

	htzConnJSON := runCLI("provider-connect", "--org-id", org.OrgID, "--type", "hetzner", "--name", "EU Hetzner Cloud", "--api-url", htzFixture.Server.URL, "--api-token", "htz_live_tok_2026")
	var htzConn domain.ProviderConnection
	if err := json.Unmarshal([]byte(htzConnJSON), &htzConn); err != nil || htzConn.ProviderConnID == "" {
		t.Fatalf("unexpected Hetzner provider-connect: %v\n%s", err, htzConnJSON)
	}

	vltrConnJSON := runCLI("provider-connect", "--org-id", org.OrgID, "--type", "vultr", "--name", "US Vultr Cloud", "--api-url", vltrFixture.Server.URL, "--api-token", "vltr_live_tok_2026")
	var vltrConn domain.ProviderConnection
	if err := json.Unmarshal([]byte(vltrConnJSON), &vltrConn); err != nil || vltrConn.ProviderConnID == "" {
		t.Fatalf("unexpected Vultr provider-connect: %v\n%s", err, vltrConnJSON)
	}

	htzProvJSON := runCLI("server-provision", "--org-id", org.OrgID, "--provider-conn-id", htzConn.ProviderConnID, "--name", "hetzner-arm-01", "--region", "nbg1", "--size", "cax11")
	var htzProv struct {
		Server    domain.Server `json:"server"`
		CloudInit string        `json:"cloud_init"`
	}
	if err := json.Unmarshal([]byte(htzProvJSON), &htzProv); err != nil || htzProv.Server.Arch != "arm64" || htzProv.Server.ProviderType != "hetzner" {
		t.Fatalf("expected arm64 Hetzner server, got err=%v resp=%s", err, htzProvJSON)
	}

	vltrProvJSON := runCLI("server-provision", "--org-id", org.OrgID, "--provider-conn-id", vltrConn.ProviderConnID, "--name", "vultr-edge-01", "--region", "ewr", "--size", "vc2-2c-4gb")
	var vltrProv struct {
		Server domain.Server `json:"server"`
	}
	if err := json.Unmarshal([]byte(vltrProvJSON), &vltrProv); err != nil || vltrProv.Server.ProviderType != "vultr" {
		t.Fatalf("expected Vultr server, got err=%v resp=%s", err, vltrProvJSON)
	}

	// Starter tier allows 3 servers (mesh-host-alpha + hetzner-arm-01 + vultr-edge-01 = 3).
	// A 4th server must hit quota enforcement!
	if _, _, qErr := svc.ProvisionCloudServer(ctx, admin, org.OrgID, htzConn.ProviderConnID, "over-quota-04", "ash", "cx22", "ubuntu-24-04-x64"); qErr == nil {
		t.Fatalf("expected quota enforcement error on 4th server under Starter plan")
	}

	// =========================================================================
	// Prepare Git Repository + Service + Production Environment
	// =========================================================================
	repoDir := filepath.Join(baseDir, "wave3-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	glSecret := "gitlab-mr-secret-2026"
	rcGitLab, err := svc.ConnectRepository(ctx, admin, org.OrgID, "gitlab", "gitlab-mesh/core-api", "gitlab-mesh/core-api", repoDir, "main", "", glSecret, true)
	if err != nil {
		t.Fatalf("ConnectRepository(gitlab): %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Cloud Edge Platform", "Wave 3 E2E")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcGitLab.RepoID,
		Name:            "edge-gateway",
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
		ServerID:         srvAlpha.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "edge.mesh.local",
		EnvVars:          map[string]string{"FEATURE_BANNER": "wave3-inherited"},
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}

	// Deploy v1 to Production so HTTP/HTTPS edge serves live traffic!
	opProd, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(prod): %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	doneProd, err := svc.WaitForOperation(wctx, org.OrgID, opProd.OperationID)
	if err != nil || doneProd.State != domain.OpSucceeded {
		t.Fatalf("Production deploy failed: err=%v op=%+v", err, doneProd)
	}

	// =========================================================================
	// PILLAR 1: Automated RFC 8555 ACME TLS (HTTP-01 & TLS-ALPN-01) + Auto-Renew
	// =========================================================================
	extCA, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{
		HTTP01TargetAddr:    haAlpha.HTTPAddr,
		TLSALPN01TargetAddr: haAlpha.HTTPSAddr,
		CertificateTTL:      20 * 24 * time.Hour, // Within 30-day renewal window!
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA(ext): %v", err)
	}
	defer extCA.Close()

	// 1A. Issue via HTTP-01 against Customer-Host Agent's live HTTP edge
	http01JSON := runCLI(
		"acme-issue",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--domain", "http01.mesh.local",
		"--issuer", "acme_directory",
		"--directory-url", extCA.DirectoryURL(),
		"--challenge", "http-01",
		"--email", "tls-ops@firstprinciplelab.test",
	)
	var recHTTP01 domain.DomainTLSRecord
	if err := json.Unmarshal([]byte(http01JSON), &recHTTP01); err != nil || recHTTP01.CertSerial == "" {
		t.Fatalf("unexpected acme-issue(http-01): %v\n%s", err, http01JSON)
	}

	verifyHTTPSDomain := func(sniHost string) string {
		t.Helper()
		tlsCli := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS12,
					RootCAs:    extCA.RootPool(),
					ServerName: sniHost,
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+haAlpha.HTTPSAddr+"/healthz", nil)
		req.Host = sniHost
		resp, derr := tlsCli.Do(req)
		if derr != nil {
			t.Fatalf("HTTPS GET %s failed: %v", sniHost, derr)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			t.Fatalf("unexpected HTTPS response for %s: status=%d", sniHost, resp.StatusCode)
		}
		return resp.TLS.PeerCertificates[0].SerialNumber.Text(16)
	}
	serial1 := verifyHTTPSDomain("http01.mesh.local")
	if serial1 != recHTTP01.CertSerial {
		t.Fatalf("expected HostAgent SNI leaf serial %s, got %s", recHTTP01.CertSerial, serial1)
	}

	// 1B. Issue via TLS-ALPN-01 ("acme-tls/1") against Customer-Host Agent's live HTTPS edge
	alpnJSON := runCLI(
		"acme-issue",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--domain", "alpn01.mesh.local",
		"--issuer", "acme_directory",
		"--directory-url", extCA.DirectoryURL(),
		"--challenge", "tls-alpn-01",
	)
	var recALPN domain.DomainTLSRecord
	if err := json.Unmarshal([]byte(alpnJSON), &recALPN); err != nil || recALPN.CertSerial == "" {
		t.Fatalf("unexpected acme-issue(tls-alpn-01): %v\n%s", err, alpnJSON)
	}
	if got := verifyHTTPSDomain("alpn01.mesh.local"); got != recALPN.CertSerial {
		t.Fatalf("expected TLS-ALPN-01 leaf serial %s, got %s", recALPN.CertSerial, got)
	}

	// 1C. Trigger ACME auto-renewal sweep -> both 20-day certificates renew and rotate serials on HostAgent!
	renewJSON := runCLI("acme-renew-due", "--org-id", org.OrgID, "--within-hours", "720")
	var renewRes struct {
		RenewedCount int `json:"renewed_count"`
	}
	if err := json.Unmarshal([]byte(renewJSON), &renewRes); err != nil || renewRes.RenewedCount < 2 {
		t.Fatalf("expected >= 2 due ACME certificates renewed, got err=%v resp=%s", err, renewJSON)
	}
	if rotatedSerial := verifyHTTPSDomain("alpn01.mesh.local"); rotatedSerial == recALPN.CertSerial {
		t.Fatalf("expected renewed SNI certificate serial to rotate on HostAgent, stayed %s", rotatedSerial)
	}

	// =========================================================================
	// PILLAR 2: Ephemeral PR/MR Previews (GitLab + Gitea Webhooks + Auto-TLS + Teardown)
	// =========================================================================
	runCLI(
		"preview-policy",
		"--org-id", org.OrgID,
		"--service-id", svcRec.ServiceID,
		"--enabled=true",
		"--domain-template", "pr-{number}.preview.mesh.local",
		"--auto-tls",
		"--copy-vars",
	)

	postGitWebhook := func(path string, headers map[string]string, body []byte) (int, domain.WebhookDelivery) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, herr := http.DefaultClient.Do(req)
		if herr != nil {
			t.Fatalf("POST %s: %v", path, herr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var del domain.WebhookDelivery
		_ = json.Unmarshal(raw, &del)
		return resp.StatusCode, del
	}

	glOpenPayload := []byte(`{
		"project": {"path_with_namespace": "gitlab-mesh/core-api"},
		"object_attributes": {
			"iid": 77,
			"title": "Preview ACME + S3 Replication",
			"action": "open",
			"source_branch": "main",
			"target_branch": "main",
			"last_commit": {"id": ""}
		}
	}`)
	code, delOpen := postGitWebhook("/webhooks/git/"+rcGitLab.RepoID, map[string]string{
		"X-Gitlab-Event":      "Merge Request Hook",
		"X-Gitlab-Event-UUID": "gl-mr-open-77",
		"X-Gitlab-Token":      glSecret,
	}, glOpenPayload)
	if code != http.StatusOK || delOpen.Outcome != "preview_deployment_queued" || delOpen.OperationID == "" {
		t.Fatalf("expected preview_deployment_queued from GitLab MR webhook, got code=%d del=%+v", code, delOpen)
	}
	donePR, err := svc.WaitForOperation(wctx, org.OrgID, delOpen.OperationID)
	if err != nil || donePR.State != domain.OpSucceeded {
		t.Fatalf("PR #77 preview deployment failed: err=%v op=%+v", err, donePR)
	}

	// Verify live HTTP traffic on pr-77.preview.mesh.local!
	prReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+haAlpha.HTTPAddr+"/healthz", nil)
	prReq.Host = "pr-77.preview.mesh.local"
	prResp, err := http.DefaultClient.Do(prReq)
	if err != nil || prResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on pr-77.preview.mesh.local, got err=%v resp=%+v", err, prResp)
	}
	_ = prResp.Body.Close()

	// Also connect a Gitea repository and verify X-Gitea-Signature webhook validation!
	gtSecret := "gitea-hmac-secret-2026"
	rcGitea, err := svc.ConnectRepository(ctx, admin, org.OrgID, "gitea", "gitea-mesh/worker", "gitea-mesh/worker", repoDir, "main", "", gtSecret, false)
	if err != nil {
		t.Fatalf("ConnectRepository(gitea): %v", err)
	}
	gtBody := []byte(`{"ref":"refs/heads/main","after":"1111111111111111111111111111111111111111","repository":{"full_name":"gitea-mesh/worker"}}`)
	if c, d := postGitWebhook("/webhooks/gitea/"+rcGitea.RepoID, map[string]string{
		"X-Gitea-Event":     "push",
		"X-Gitea-Delivery":  "gt-push-01",
		"X-Gitea-Signature": vcs.SignGiteaWebhook(gtBody, []byte(gtSecret)),
	}, gtBody); c != http.StatusOK || !d.SignatureVerified {
		t.Fatalf("expected verified Gitea push webhook, got code=%d del=%+v", c, d)
	}

	// Launch a second preview (PR #88) so one live preview remains visible for UI screenshots,
	// then merge/close PR #77 via GitLab webhook to prove automatic teardown!
	_, opPR88, err := svc.LaunchPRPreviewEnvironment(ctx, admin, org.OrgID, svcRec.ServiceID, 88, "main", "", "Keep active preview for UI verification")
	if err != nil {
		t.Fatalf("LaunchPRPreviewEnvironment(88): %v", err)
	}
	_, _ = svc.WaitForOperation(wctx, org.OrgID, opPR88.OperationID)

	glMergePayload := []byte(`{
		"project": {"path_with_namespace": "gitlab-mesh/core-api"},
		"object_attributes": {
			"iid": 77,
			"title": "Preview ACME + S3 Replication",
			"action": "merge",
			"source_branch": "main",
			"target_branch": "main"
		}
	}`)
	codeMerge, delMerge := postGitWebhook("/webhooks/git/"+rcGitLab.RepoID, map[string]string{
		"X-Gitlab-Event":      "Merge Request Hook",
		"X-Gitlab-Event-UUID": "gl-mr-merge-77",
		"X-Gitlab-Token":      glSecret,
	}, glMergePayload)
	if codeMerge != http.StatusOK || delMerge.Outcome != "preview_torn_down" {
		t.Fatalf("expected preview_torn_down on GitLab MR merge, got code=%d del=%+v", codeMerge, delMerge)
	}

	// =========================================================================
	// PILLAR 3: Off-Host S3-Compatible Backup Replication (SigV4 + Local Disk Loss Recovery)
	// =========================================================================
	s3Srv := storage.NewTestS3Server("AKIA_FORGE_WAVE3", "SECRET_FORGE_SIGV4_WAVE3_2026", "us-east-1")
	defer s3Srv.Close()

	s3CfgJSON := runCLI(
		"s3-config",
		"--org-id", org.OrgID,
		"--provider", "r2",
		"--endpoint", s3Srv.Server.URL,
		"--region", "us-east-1",
		"--bucket", "forge-dr-vault",
		"--prefix", "orgs/"+org.OrgID,
		"--access-key", "AKIA_FORGE_WAVE3",
		"--secret-key", "SECRET_FORGE_SIGV4_WAVE3_2026",
		"--vhost",
		"--auto-replicate",
	)
	var s3Cfg domain.S3BackupTargetConfig
	if err := json.Unmarshal([]byte(s3CfgJSON), &s3Cfg); err != nil || s3Cfg.LastStatus != "verified_rw_ok" {
		t.Fatalf("expected verified_rw_ok S3 target, got err=%v resp=%s", err, s3CfgJSON)
	}

	// Write customer persistent marker file inside Production's shared/ dir, capture backup (auto-replicates to S3!),
	// then DELETE BOTH the local control-plane backup archive AND the customer shared marker file, and restore from S3!
	sharedDir := filepath.Join(haAlpha.HostDir, "envs", prodEnv.EnvID, "shared")
	_ = os.MkdirAll(sharedDir, 0o700)
	markerFile := filepath.Join(sharedDir, "s3-disaster-recovery.txt")
	if err := os.WriteFile(markerFile, []byte("recovered-from-s3-sigv4"), 0o600); err != nil {
		t.Fatalf("write shared marker: %v", err)
	}

	bkRec, err := svc.CreateVerifiedBackup(ctx, admin, org.OrgID, prodEnv.EnvID)
	if err != nil {
		t.Fatalf("CreateVerifiedBackup: %v", err)
	}
	if bkRec.S3ObjectKey == "" || bkRec.S3Bucket != "forge-dr-vault" {
		t.Fatalf("expected automatic S3 replication on CreateVerifiedBackup, got %+v", bkRec)
	}

	// Simulate local control-plane backup disk loss + customer host file loss!
	if err := os.Remove(bkRec.ArchivePath); err != nil {
		t.Fatalf("remove local backup archive: %v", err)
	}
	_ = os.Remove(markerFile)

	restResp, err := svc.RestoreBackupToEnvironment(ctx, admin, org.OrgID, bkRec.BackupID, prodEnv.EnvID)
	if err != nil || restResp.RestoredFiles < 1 {
		t.Fatalf("expected off-host S3 fallback RestoreBackupToEnvironment to succeed, got err=%v resp=%+v", err, restResp)
	}
	restoredMarker, err := os.ReadFile(markerFile)
	if err != nil || string(restoredMarker) != "recovered-from-s3-sigv4" {
		t.Fatalf("expected marker file restored from S3, got err=%v data=%q", err, string(restoredMarker))
	}

	// Also verify encrypted .rfdr control-plane snapshot replication directly to S3!
	drKey, drSHA, err := svc.ReplicateControlPlaneDRToS3(ctx, admin, org.OrgID, "Wave3#ControlPlaneDR2026!")
	if err != nil || !strings.HasPrefix(drKey, "dr/rawxforge-") || len(drSHA) != 64 {
		t.Fatalf("ReplicateControlPlaneDRToS3 failed: key=%q sha=%q err=%v", drKey, drSHA, err)
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave3-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	assertNoOverflow := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`)
		if ok != "true" {
			t.Fatalf("horizontal overflow detected on %s", label)
		}
	}

	// 1. /servers: Hetzner + Vultr cloud adapters + multi-VCS repos
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	saveShot("after-wave3-servers-vps-1440x900.png")
	assertNoOverflow("desktop /servers")
	if hasCloud := cdp.evalString(t, `String(Boolean(document.getElementById('cloud-vps-adapters-card')) && document.body.innerText.includes('hetzner-arm-01') && document.body.innerText.includes('vultr-edge-01'))`); hasCloud != "true" {
		t.Fatalf("expected Hetzner & Vultr provisioned servers rendered on /servers: %s", hasCloud)
	}

	// 2. /projects: Ephemeral PR #88 preview environment + PR Preview Policy modal trigger
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	saveShot("after-wave3-projects-previews-1440x900.png")
	assertNoOverflow("desktop /projects")
	if hasPreview := cdp.evalString(t, `String(Boolean(document.getElementById('pr-policy-dlg')) && document.body.innerText.includes('PR #88'))`); hasPreview != "true" {
		t.Fatalf("expected PR #88 preview & PR Preview Policy dialog rendered on /projects: %s", hasPreview)
	}

	// 3. /networking: Automated RFC 8555 ACME TLS (http-01 & tls-alpn-01) + Off-Host S3 Replication
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave3-networking-acme-s3-1440x900.png")
	assertNoOverflow("desktop /networking")
	if hasACMES3 := cdp.evalString(t, `String(Boolean(document.getElementById('s3-backup-target-card')) && document.body.innerText.includes('tls-alpn-01') && document.body.innerText.includes('forge-dr-vault'))`); hasACMES3 != "true" {
		t.Fatalf("expected ACME tls-alpn-01 + S3 replication rendered on /networking: %s", hasACMES3)
	}

	// Mobile 390x844 checks & captures
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	saveShot("after-wave3-servers-vps-390x844.png")
	assertNoOverflow("mobile /servers")

	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org.OrgID)
	saveShot("after-wave3-projects-previews-390x844.png")
	assertNoOverflow("mobile /projects")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave3-networking-acme-s3-390x844.png")
	assertNoOverflow("mobile /networking")
}
