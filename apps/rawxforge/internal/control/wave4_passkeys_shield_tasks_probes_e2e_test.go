package control_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/auth"
)

func TestWave4PasskeysEdgeShieldL4ReleaseTasksProbesAndOpenMetrics(t *testing.T) {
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
		"wave4-admin@firstprinciplelab.test",
		"Platform Security Lead",
		"FirstPrinciple#2026!",
		"First Principle Zero-Trust Cloud",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srvAlpha, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "shield-host-alpha", "nyc3", haAlpha.RPCAddr, credAlpha.RawToken, haAlpha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	_, cliTokRaw, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave4-cli-token", domain.RoleOwner, 30)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}
	cliBin := filepath.Join(baseDir, "rawxforge-wave4-cli")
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
	// PILLAR 1: WebAuthn / Passkey Hardware & Platform Authentication + Signals
	// =========================================================================
	apiJSON := func(method, path string, body any, bearer string) (*http.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			switch b := body.(type) {
			case []byte:
				rdr = bytes.NewReader(b)
			default:
				enc, _ := json.Marshal(body)
				rdr = bytes.NewReader(enc)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest %s %s: %v", method, path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}

	// Register ES256 synced passkey
	respRegOpt1, rawRegOpt1 := apiJSON(http.MethodPost, "/api/v1/auth/passkeys/register/options", map[string]any{
		"label":     "MacBook Pro Touch ID",
		"promotion": false,
	}, cliTokRaw)
	if respRegOpt1.StatusCode != http.StatusOK {
		t.Fatalf("register/options 1 status=%d body=%s", respRegOpt1.StatusCode, string(rawRegOpt1))
	}
	virtICloud := auth.NewVirtualPasskeyAuthenticator(auth.VirtualPasskeyAuthenticatorOptions{
		AAGUID:             "fbfc3007-154e-4ecc-8c0b-6e020557d7bd",
		PreferredAlg:       auth.COSEAlgES256,
		UserVerified:       true,
		BackupEligible:     true,
		BackupState:        true,
		IncrementSignCount: true,
	})
	att1JSON, err := virtICloud.CreateCredential(rawRegOpt1, baseURL)
	if err != nil {
		t.Fatalf("virtICloud.CreateCredential: %v", err)
	}
	respRegVer1, rawRegVer1 := apiJSON(http.MethodPost, "/api/v1/auth/passkeys/register/verify?org_id="+org.OrgID+"&label=MacBook+Pro+Touch+ID", att1JSON, cliTokRaw)
	if respRegVer1.StatusCode != http.StatusCreated {
		t.Fatalf("register/verify 1 status=%d body=%s", respRegVer1.StatusCode, string(rawRegVer1))
	}

	// Register EdDSA YubiKey 5 hardware passkey, then delete it to verify 404 + signalUnknownCredential trigger
	respRegOpt2, rawRegOpt2 := apiJSON(http.MethodPost, "/api/v1/auth/passkeys/register/options", map[string]any{
		"label": "Temp YubiKey 5C",
	}, cliTokRaw)
	if respRegOpt2.StatusCode != http.StatusOK {
		t.Fatalf("register/options 2 status=%d", respRegOpt2.StatusCode)
	}
	virtYubi := auth.NewVirtualPasskeyAuthenticator(auth.VirtualPasskeyAuthenticatorOptions{
		AAGUID:             "2fc0579f-8113-47ea-b116-bb5a8db9202a",
		PreferredAlg:       auth.COSEAlgEdDSA,
		UserVerified:       true,
		IncrementSignCount: true,
		Attachment:         "cross-platform",
		Transports:         []string{"usb", "nfc"},
	})
	att2JSON, err := virtYubi.CreateCredential(rawRegOpt2, baseURL)
	if err != nil {
		t.Fatalf("virtYubi.CreateCredential: %v", err)
	}
	respRegVer2, rawRegVer2 := apiJSON(http.MethodPost, "/api/v1/auth/passkeys/register/verify?org_id="+org.OrgID+"&label=Temp+YubiKey+5C", att2JSON, cliTokRaw)
	if respRegVer2.StatusCode != http.StatusCreated {
		t.Fatalf("register/verify 2 status=%d body=%s", respRegVer2.StatusCode, string(rawRegVer2))
	}

	// Verify management list Signal API fields
	respList, rawList := apiJSON(http.MethodGet, "/api/v1/auth/passkeys", nil, cliTokRaw)
	if respList.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/passkeys status=%d", respList.StatusCode)
	}
	var mgmt auth.PasskeyManagementPayloadJSON
	if err := json.Unmarshal(rawList, &mgmt); err != nil || len(mgmt.Credentials) != 2 {
		t.Fatalf("unexpected passkey management list: err=%v mgmt=%+v", err, mgmt)
	}
	if mgmt.RPID != "127.0.0.1" || !auth.IsValidUnpaddedBase64URL(mgmt.UserID) {
		t.Fatalf("expected server rpId=127.0.0.1 and unpadded base64url userId, got %+v", mgmt)
	}
	var yubiID, icloudID string
	for _, c := range mgmt.Credentials {
		if !auth.IsValidUnpaddedBase64URL(c.ID) {
			t.Fatalf("credential ID %q is not valid unpadded base64url", c.ID)
		}
		if strings.Contains(c.Name, "YubiKey") {
			yubiID = c.ID
		} else {
			icloudID = c.ID
		}
	}

	// Rename active passkey & update account displayName
	respRen, _ := apiJSON(http.MethodPut, "/api/v1/auth/passkeys/"+icloudID, map[string]any{
		"name":   "Primary MacBook Touch ID",
		"org_id": org.OrgID,
	}, cliTokRaw)
	if respRen.StatusCode != http.StatusOK {
		t.Fatalf("rename passkey status=%d", respRen.StatusCode)
	}
	respProf, rawProf := apiJSON(http.MethodPut, "/api/v1/auth/profile", map[string]any{
		"displayName": "Chief Zero-Trust Architect",
		"org_id":      org.OrgID,
	}, cliTokRaw)
	if respProf.StatusCode != http.StatusOK || !strings.Contains(string(rawProf), mgmt.UserID) {
		t.Fatalf("update profile status=%d body=%s", respProf.StatusCode, string(rawProf))
	}

	// Delete second passkey, then assert login with deleted passkey returns clean HTTP 404!
	respDel, _ := apiJSON(http.MethodDelete, "/api/v1/auth/passkeys/"+yubiID+"?org_id="+org.OrgID, nil, cliTokRaw)
	if respDel.StatusCode != http.StatusOK {
		t.Fatalf("delete passkey status=%d", respDel.StatusCode)
	}

	_, rawLoginOpt1 := apiJSON(http.MethodGet, "/api/v1/auth/passkeys/login/options?conditional=1", nil, "")
	orphanedAssertion, err := virtYubi.GetAssertion(rawLoginOpt1, baseURL)
	if err != nil {
		t.Fatalf("virtYubi.GetAssertion: %v", err)
	}
	respOrphan, _ := apiJSON(http.MethodPost, "/api/v1/auth/passkeys/login/verify", orphanedAssertion, "")
	if respOrphan.StatusCode != http.StatusNotFound {
		t.Fatalf("expected HTTP 404 for unknown/deleted passkey so client calls signalUnknownCredential, got %d", respOrphan.StatusCode)
	}

	// Now sign in passwordlessly with the active ES256 passkey using a cookie jar and verify session works!
	jar, _ := cookiejar.New(nil)
	browserCli := &http.Client{Jar: jar}
	optResp, err := browserCli.Get(baseURL + "/api/v1/auth/passkeys/login/options")
	if err != nil {
		t.Fatalf("GET passkey login options: %v", err)
	}
	rawLoginOpt2, _ := io.ReadAll(optResp.Body)
	optResp.Body.Close()
	validAssertion, err := virtICloud.GetAssertion(rawLoginOpt2, baseURL)
	if err != nil {
		t.Fatalf("virtICloud.GetAssertion: %v", err)
	}
	verResp, err := browserCli.Post(baseURL+"/api/v1/auth/passkeys/login/verify", "application/json", bytes.NewReader(validAssertion))
	if err != nil {
		t.Fatalf("POST passkey login verify: %v", err)
	}
	verBody, _ := io.ReadAll(verResp.Body)
	verResp.Body.Close()
	if verResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid passkey login, got %d: %s", verResp.StatusCode, string(verBody))
	}
	orgPageResp, err := browserCli.Get(baseURL + "/organizations?org_id=" + org.OrgID)
	if err != nil {
		t.Fatalf("GET /organizations with passkey session: %v", err)
	}
	orgPageHTML, _ := io.ReadAll(orgPageResp.Body)
	orgPageResp.Body.Close()
	if orgPageResp.StatusCode != http.StatusOK || !strings.Contains(string(orgPageHTML), "Primary MacBook Touch ID") {
		t.Fatalf("expected authenticated /organizations HTML containing renamed passkey, status=%d", orgPageResp.StatusCode)
	}

	// =========================================================================
	// Prepare Representative Repo + Production Environment & Deploy Release v1
	// =========================================================================
	repoDir := filepath.Join(baseDir, "wave4-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rcRepo, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local", "fpl/edge-service", "fpl/edge-service", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Zero-Trust Edge Mesh", "Wave 4 E2E")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rcRepo.RepoID,
		Name:            "edge-api",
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
		Domain:           "shield.mesh.local",
		EnvVars:          map[string]string{"FEATURE_BANNER": "wave4-live"},
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment: %v", err)
	}
	if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, prodEnv.EnvID, "DB_MASTER_SECRET", "SuperSecretVaultToken2026!"); err != nil {
		t.Fatalf("PutEnvSecret: %v", err)
	}

	opProd, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  prodEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment: %v", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	doneProd, err := svc.WaitForOperation(wctx, org.OrgID, opProd.OperationID)
	if err != nil || doneProd.State != domain.OpSucceeded {
		t.Fatalf("prod deployment failed: err=%v op=%+v", err, doneProd)
	}

	// =========================================================================
	// PILLAR 2: Customer-Host HTTP Edge Shield + L4 TCP Stream Forwarding
	// =========================================================================
	runCLI("edge-shield", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--rps", "1", "--burst", "2", "--max-body-mb", "4", "--waf")

	edgeReq := func(path string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+haAlpha.HTTPAddr+path, nil)
		req.Host = "shield.mesh.local"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("edge request %s failed: %v", path, err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}

	if code := edgeReq("/version?q=%3Cscript%3Ealert(1)%3C/script%3E"); code != http.StatusForbidden {
		t.Fatalf("expected 403 from lexical WAF on XSS payload, got %d", code)
	}
	if code := edgeReq("/version"); code != http.StatusOK {
		t.Fatalf("expected 200 on burst 1, got %d", code)
	}
	if code := edgeReq("/version"); code != http.StatusOK {
		t.Fatalf("expected 200 on burst 2, got %d", code)
	}
	if code := edgeReq("/version"); code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after burst=2 exhausted, got %d", code)
	}

	// Raise burst for normal traffic & refresh persisted EdgeShield counters in control plane
	shieldOut := runCLI("edge-shield", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--rps", "250", "--burst", "500", "--max-body-mb", "16", "--waf")
	if !strings.Contains(shieldOut, `"enabled": true`) {
		t.Fatalf("unexpected edge-shield output: %s", shieldOut)
	}

	// Bind live L4 TCP stream listener forwarding directly to Production upstream
	l4JSON := runCLI("l4-route-add", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--proto", "tcp", "--name", "Direct TCP Ingress")
	var l4Rec domain.L4StreamRouteRecord
	if err := json.Unmarshal([]byte(l4JSON), &l4Rec); err != nil || l4Rec.BoundAddr == "" {
		t.Fatalf("unexpected l4-route-add output: err=%v\n%s", err, l4JSON)
	}
	tcpConn, err := net.DialTimeout("tcp", l4Rec.BoundAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial L4 TCP bound listener %s: %v", l4Rec.BoundAddr, err)
	}
	_, _ = fmt.Fprintf(tcpConn, "GET /version HTTP/1.1\r\nHost: shield.mesh.local\r\nConnection: close\r\n\r\n")
	rawTCPResp, _ := io.ReadAll(tcpConn)
	_ = tcpConn.Close()
	if !strings.Contains(string(rawTCPResp), "200 OK") {
		t.Fatalf("expected 200 OK over L4 TCP forwarded stream, got:\n%s", string(rawTCPResp))
	}

	// =========================================================================
	// PILLAR 3: Audited One-Off Release Tasks (Vault Injection + Secret Redaction)
	// =========================================================================
	taskJSON := runCLI("run-task", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--cmd", "env", "--timeout", "15")
	var taskRec domain.ReleaseTaskRecord
	if err := json.Unmarshal([]byte(taskJSON), &taskRec); err != nil {
		t.Fatalf("unmarshal run-task output: %v\n%s", err, taskJSON)
	}
	if taskRec.Status != "succeeded" || taskRec.ExitCode != 0 {
		t.Fatalf("expected succeeded release task, got %+v", taskRec)
	}
	if !strings.Contains(taskRec.Output, "FEATURE_BANNER=wave4-live") {
		t.Fatalf("expected runtime env var in task output, got:\n%s", taskRec.Output)
	}
	if strings.Contains(taskRec.Output, "SuperSecretVaultToken2026!") || !strings.Contains(taskRec.Output, "DB_MASTER_SECRET=[REDACTED]") {
		t.Fatalf("expected Vault secret redacted in task output, got:\n%s", taskRec.Output)
	}

	// =========================================================================
	// PILLAR 4: Synthetic Uptime & TLS-Expiry Probes + Scoped OpenMetrics Scrape
	// =========================================================================
	// Issue ACME HTTP-01 TLS cert on shield.mesh.local so HTTPS synthetic probe inspects X.509 expiry!
	runCLI("acme-issue", "--org-id", org.OrgID, "--env-id", prodEnv.EnvID, "--domain", "shield.mesh.local", "--challenge", "http-01")

	var webhookAlertCount atomic.Int32
	alertHookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-RawXForge-Signature-256") != "" {
			webhookAlertCount.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer alertHookSrv.Close()

	if _, err := svc.CreateAlertWebhook(ctx, admin, org.OrgID, "Ops Pager", alertHookSrv.URL, "whsec_wave4_probe_alerts_2026", []string{"environment.unhealthy", "tls.expiring_soon"}); err != nil {
		t.Fatalf("CreateAlertWebhook: %v", err)
	}
	if _, err := svc.ConfigureOutboundSMTP(ctx, admin, control.ConfigureOutboundSMTPInput{
		OrgID:       org.OrgID,
		Enabled:     true,
		Mode:        "capture",
		FromAddress: "alerts@firstprinciplelab.test",
		FromName:    "RawXForge SRE",
	}); err != nil {
		t.Fatalf("ConfigureOutboundSMTP: %v", err)
	}

	prbHTTPSJSON := runCLI("probe-add",
		"--org-id", org.OrgID,
		"--env-id", prodEnv.EnvID,
		"--name", "Edge HTTPS SNI Health",
		"--kind", "https",
		"--target", "https://"+haAlpha.HTTPSAddr+"/version",
		"--sni", "shield.mesh.local",
		"--warn-days", "14",
	)
	var httpsProbe domain.UptimeProbeRecord
	if err := json.Unmarshal([]byte(prbHTTPSJSON), &httpsProbe); err != nil {
		t.Fatalf("unmarshal https probe: %v\n%s", err, prbHTTPSJSON)
	}
	if !httpsProbe.LastHealthy || !httpsProbe.TLSObserved || httpsProbe.TLSExpiresInDays < 80 {
		t.Fatalf("expected healthy HTTPS probe with ~90d TLS cert, got %+v", httpsProbe)
	}

	// Add an unhealthy TCP probe to trigger HMAC webhook + transactional email alerts
	runCLI("probe-add", "--org-id", org.OrgID, "--name", "Dead Port Canary", "--kind", "tcp", "--target", "127.0.0.1:1")
	runCLI("probe-run", "--org-id", org.OrgID)

	if webhookAlertCount.Load() < 1 {
		t.Fatalf("expected >=1 signed alert webhook delivery for unhealthy probe, got %d", webhookAlertCount.Load())
	}
	if emails := svc.ListOutboundEmails(ctx, org.OrgID); len(emails) == 0 {
		t.Fatalf("expected captured ops.alert email notification for unhealthy probe")
	}

	// Mint scoped OpenMetrics token & verify /metrics/openmetrics auth + exposition
	mtkJSON := runCLI("metrics-token-mint", "--org-id", org.OrgID, "--name", "Grafana Alloy Scraper")
	var mintedOut struct {
		RawToken string `json:"raw_token"`
	}
	if err := json.Unmarshal([]byte(mtkJSON), &mintedOut); err != nil || !strings.HasPrefix(mintedOut.RawToken, "rfm_") {
		t.Fatalf("unexpected metrics-token-mint output: %v\n%s", err, mtkJSON)
	}

	unauthMetricsResp, err := http.Get(baseURL + "/metrics/openmetrics")
	if err != nil {
		t.Fatalf("GET unauthenticated /metrics/openmetrics: %v", err)
	}
	unauthMetricsResp.Body.Close()
	if unauthMetricsResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /metrics/openmetrics, got %d", unauthMetricsResp.StatusCode)
	}

	mReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/metrics/openmetrics", nil)
	mReq.Header.Set("Authorization", "Bearer "+mintedOut.RawToken)
	mReq.Header.Set("Accept", "application/openmetrics-text")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatalf("GET authenticated /metrics/openmetrics: %v", err)
	}
	mBodyBytes, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	mBody := string(mBodyBytes)
	if mResp.StatusCode != http.StatusOK || !strings.Contains(mBody, "synthetic_probes_runs_total") || !strings.HasSuffix(mBody, "# EOF\n") {
		t.Fatalf("unexpected OpenMetrics payload status=%d:\n%s", mResp.StatusCode, mBody)
	}

	// Verify encrypted .rfdr Control-Plane Disaster Recovery includes all 6 Wave 4 tables
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave4#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoreDir := filepath.Join(baseDir, "wave4-dr-restored")
	drRep, err := control.RestoreControlPlaneSnapshot(ctx, restoreDir, snapBytes, "Wave4#DisasterRecoveryPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TablePasskeys,
		domain.TableEdgePolicies,
		domain.TableL4Routes,
		domain.TableReleaseTasks,
		domain.TableUptimeProbes,
		domain.TableMetricsTokens,
	} {
		if drRep.TableRowCounts[tbl] < 1 {
			t.Fatalf("expected >=1 row restored in Wave 4 table %s, got %v", tbl, drRep.TableRowCounts)
		}
	}

	// =========================================================================
	// REAL-CHROME VISUAL & ACCESSIBILITY VERIFICATION (1440x900 & 390x844)
	// =========================================================================
	assertNoOverflow := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`)
		if ok != "true" {
			t.Fatalf("horizontal overflow detected on %s", label)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	saveShot("after-wave4-login-passkey-1440x900.png")
	assertNoOverflow("desktop /login")
	if hasPasskeyLogin := cdp.evalString(t, `String(Boolean(document.getElementById('rf-passkey-login-btn')) && document.getElementById('login-email')?.getAttribute('autocomplete') === 'username webauthn')`); hasPasskeyLogin != "true" {
		t.Fatalf("expected Passkey sign-in button and autocomplete='username webauthn' on /login: %s", hasPasskeyLogin)
	}

	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave4-admin@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. /organizations: Passkey Management & Profile Sync
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-wave4-organizations-passkeys-1440x900.png")
	assertNoOverflow("desktop /organizations")
	if hasPK := cdp.evalString(t, `String(Boolean(document.getElementById('rf-passkey-mgmt-panel')) && document.body.innerText.includes('Primary MacBook Touch ID') && !document.body.innerText.includes('` + "`" + `'))`); hasPK != "true" {
		t.Fatalf("expected Passkey panel & zero raw backticks on /organizations: %s", hasPK)
	}

	// 2. /deployments: Audited One-Off Release Tasks + Copy Output Button
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave4-deployments-tasks-1440x900.png")
	assertNoOverflow("desktop /deployments")
	if hasTasks := cdp.evalString(t, `String(Boolean(document.getElementById('release-tasks-heading')) && document.body.innerText.includes('FEATURE_BANNER=wave4-live') && document.body.innerText.includes('[REDACTED]'))`); hasTasks != "true" {
		t.Fatalf("expected Audited One-Off Release Tasks output on /deployments: %s", hasTasks)
	}

	// 3. /networking: HTTP Edge Shield + L4 TCP/UDP Stream Forwarding
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave4-networking-shield-l4-1440x900.png")
	assertNoOverflow("desktop /networking")
	if hasShield := cdp.evalString(t, `String(Boolean(document.getElementById('edge-shield-heading')) && Boolean(document.getElementById('l4-routes-heading')) && document.body.innerText.includes('Direct TCP Ingress'))`); hasShield != "true" {
		t.Fatalf("expected Edge Shield & L4 Stream cards on /networking: %s", hasShield)
	}

	// 4. /observability: Synthetic Uptime & TLS-Expiry Probes + Scoped OpenMetrics Exporter
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-wave4-observability-probes-metrics-1440x900.png")
	assertNoOverflow("desktop /observability")
	if hasProbes := cdp.evalString(t, `String(Boolean(document.getElementById('uptime-probes-heading')) && Boolean(document.getElementById('openmetrics-heading')) && document.body.innerText.includes('Edge HTTPS SNI Health') && document.body.innerText.includes('Grafana Alloy Scraper'))`); hasProbes != "true" {
		t.Fatalf("expected Synthetic Probes & OpenMetrics cards on /observability: %s", hasProbes)
	}

	// Mobile 390x844 checks & captures
	cdp.setViewport(t, 390, 844, true)
	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-wave4-organizations-passkeys-390x844.png")
	assertNoOverflow("mobile /organizations")

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org.OrgID)
	saveShot("after-wave4-deployments-tasks-390x844.png")
	assertNoOverflow("mobile /deployments")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-wave4-networking-shield-l4-390x844.png")
	assertNoOverflow("mobile /networking")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-wave4-observability-probes-metrics-390x844.png")
	assertNoOverflow("mobile /observability")
}
