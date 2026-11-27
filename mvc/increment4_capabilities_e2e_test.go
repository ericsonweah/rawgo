package mvc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// TestMVCIsolatedSubprocessWorkerHelper runs ONLY inside child worker OS processes spawned by
// TestIncrement4WorkflowD_UnifiedSubprocessResourceIsolation when RAWGO_MVC_ISOLATED_WORKER=1.
func TestMVCIsolatedSubprocessWorkerHelper(t *testing.T) {
	if os.Getenv("RAWGO_MVC_ISOLATED_WORKER") != "1" {
		return
	}
	err := rawunified.RunSubprocessWorkerLoop(os.Stdin, os.Stdout, 1<<20, func(_ context.Context, op string, payload []byte) ([]byte, error) {
		switch op {
		case "inspect_isolation":
			tmpDir := os.TempDir()
			st, stErr := os.Stat(tmpDir)
			perm := ""
			if stErr == nil {
				perm = fmt.Sprintf("%04o", st.Mode().Perm())
			}
			out, _ := json.Marshal(map[string]any{
				"secret_leaked": os.Getenv("RAWGO_HOST_SUPER_SECRET") != "",
				"tmp_dir":       tmpDir,
				"tmp_perm":      perm,
			})
			return out, nil
		case "write_oversized_file":
			target := filepath.Join(os.TempDir(), "oversized.bin")
			f, fErr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if fErr != nil {
				return []byte("open_err:" + fErr.Error()), nil
			}
			_, wErr := f.Write(bytes.Repeat([]byte("X"), 32*1024))
			_ = f.Close()
			if wErr != nil {
				return []byte("fsize_blocked:" + wErr.Error()), nil
			}
			return []byte("unexpected_write_ok"), nil
		case "spawn_grandchild_and_hang":
			pidFile := strings.TrimSpace(string(payload))
			gc := exec.Command(os.Args[0], "-test.run=^TestMVCGrandchildSleeperHelper$")
			gc.Env = append(os.Environ(), "RAWGO_MVC_GRANDCHILD_SLEEPER=1")
			if err := gc.Start(); err != nil {
				return nil, err
			}
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(gc.Process.Pid)), 0o600)
			for {
				time.Sleep(50 * time.Millisecond)
			}
		default:
			return nil, fmt.Errorf("unknown op %q", op)
		}
	})
	if err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestMVCGrandchildSleeperHelper(t *testing.T) {
	if os.Getenv("RAWGO_MVC_GRANDCHILD_SLEEPER") != "1" {
		return
	}
	for {
		time.Sleep(100 * time.Millisecond)
	}
}

func generateTestClientTLSCert(t *testing.T, cn string) (tls.Certificate, *x509.Certificate, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"RawGo Institutional"}},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(2 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{cn + ".rawgo.local"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	thumb, err := auth.ComputeCertThumbprintSHA256(leaf)
	if err != nil {
		t.Fatalf("ComputeCertThumbprintSHA256: %v", err)
	}
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        leaf,
	}
	return tlsCert, leaf, thumb
}

func TestIncrement4WorkflowA_MTLSAndOpenIDCIBA(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-mtls-ciba-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment4-mtls-ciba-secret-32bytes!")
	cfg.Set("OAUTH_TLS_BOUND_ACCESS_TOKENS", "true")

	var app *App
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Router.ServeHTTP(w, r)
	}))
	tlsSrv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13,
		ClientAuth: tls.RequestClientCert,
	}
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	// Also start an HTTP server solely for the browser/Node ESM CIBAClient + DPoPClient test leg.
	var cibaApp *App
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cibaApp.Router.ServeHTTP(w, r)
	}))
	defer httpSrv.Close()

	cfg.Set("OAUTH_ISSUER", tlsSrv.URL)
	var err error
	app, err = New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "mtls-data"),
	})
	if err != nil {
		t.Fatalf("mvc.New (mTLS): %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Mount an RFC 8705 mTLS-protected resource endpoint on mvc.App!
	app.Router.Get("/api/mtls/vault", func(w http.ResponseWriter, r *http.Request) {
		ap, _ := auth.PrincipalFromContext(r.Context())
		cert, _ := auth.ClientCertificateFromContext(r.Context())
		thumb := ""
		if cert != nil {
			thumb, _ = auth.ComputeCertThumbprintSHA256(cert)
		}
		method := ""
		if ap != nil {
			method = string(ap.Method)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"method":  method,
			"x5tS256": thumb,
		})
	}, app.RequireMTLS(auth.MTLSResourceOptions{
		RequiredScopes: []string{"vault:read"},
	}), app.TokenCan("vault:read"))

	tlsCert1, _, thumb1 := generateTestClientTLSCert(t, "treasury-gateway-1")
	tlsCert2, _, _ := generateTestClientTLSCert(t, "attacker-gateway-2")

	serverPool := x509.NewCertPool()
	serverPool.AddCert(tlsSrv.Certificate())

	makeMTLSClient := func(certs ...tls.Certificate) *http.Client {
		return &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion:   tls.VersionTLS13,
					RootCAs:      serverPool,
					Certificates: certs,
				},
			},
		}
	}
	clientWithCert1 := makeMTLSClient(tlsCert1)
	clientWithCert2 := makeMTLSClient(tlsCert2)
	clientNoCert := makeMTLSClient()

	// 1. Verify OIDC Discovery metadata advertises RFC 8705 mTLS + OpenID CIBA Core 1.0!
	discResp, err := clientNoCert.Get(tlsSrv.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET discovery: %v", err)
	}
	var disc auth.OIDCDiscoveryDocument
	_ = json.NewDecoder(discResp.Body).Decode(&disc)
	_ = discResp.Body.Close()
	if discResp.StatusCode != http.StatusOK ||
		!disc.TLSClientCertificateBoundAccessTokens ||
		disc.BackchannelAuthenticationEndpoint != tlsSrv.URL+"/oauth/bc-authorize" ||
		len(disc.BackchannelTokenDeliveryModesSupported) < 3 {
		t.Fatalf("unexpected RFC 8705 + CIBA discovery document: %+v", disc)
	}

	// 2. Register an RFC 8705 self_signed_tls_client_auth confidential client and an unbound secret client.
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                              "mtls-bank-client",
		Public:                                false,
		TokenEndpointAuthMethod:               auth.ClientAuthSelfSignedTLS,
		ClientCertThumbprintSHA256:            thumb1,
		TLSClientCertificateBoundAccessTokens: true,
		AllowedGrantTypes:                     []string{auth.GrantTypeClientCredentials, auth.GrantTypeRefreshToken},
		AllowedScopes:                         []string{"vault:read"},
	}); err != nil {
		t.Fatalf("RegisterClient mtls-bank-client: %v", err)
	}
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                "plain-secret-client",
		ClientSecretHash:        auth.HashClientSecretSHA256("plain-secret-2026"),
		Public:                  false,
		TokenEndpointAuthMethod: "client_secret_post",
		AllowedGrantTypes:       []string{auth.GrantTypeClientCredentials},
		AllowedScopes:           []string{"vault:read"},
	}); err != nil {
		t.Fatalf("RegisterClient plain-secret-client: %v", err)
	}

	// Token exchange with wrong client cert (cert2) MUST fail 401 invalid_client!
	badTokResp, err := clientWithCert2.PostForm(tlsSrv.URL+"/oauth/token", url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {"mtls-bank-client"},
		"scope":      {"vault:read"},
	})
	if err != nil {
		t.Fatalf("bad cert token request: %v", err)
	}
	_, _ = io.Copy(io.Discard, badTokResp.Body)
	_ = badTokResp.Body.Close()
	if badTokResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 invalid_client with wrong mTLS cert, got %d", badTokResp.StatusCode)
	}

	// Token exchange with legitimate cert1 succeeds and binds cnf["x5t#S256"] == thumb1!
	okTokResp, err := clientWithCert1.PostForm(tlsSrv.URL+"/oauth/token", url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {"mtls-bank-client"},
		"scope":      {"vault:read"},
	})
	if err != nil {
		t.Fatalf("mTLS token exchange: %v", err)
	}
	var mtlsTok auth.TokenResponse
	_ = json.NewDecoder(okTokResp.Body).Decode(&mtlsTok)
	_ = okTokResp.Body.Close()
	if okTokResp.StatusCode != http.StatusOK || mtlsTok.AccessToken == "" {
		t.Fatalf("expected 200 OK mTLS token response, got status=%d body=%+v", okTokResp.StatusCode, mtlsTok)
	}

	// Verify /api/mtls/vault succeeds with cert1, and rejects missing cert (clientNoCert) & mismatched cert (clientWithCert2)!
	callVault := func(cli *http.Client, token string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(http.MethodGet, tlsSrv.URL+"/api/mtls/vault", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, dErr := cli.Do(req)
		if dErr != nil {
			t.Fatalf("GET /api/mtls/vault: %v", dErr)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		return resp, out
	}

	vOKResp, vOKBody := callVault(clientWithCert1, mtlsTok.AccessToken)
	if vOKResp.StatusCode != http.StatusOK || vOKBody["method"] != "mtls" || vOKBody["x5tS256"] != thumb1 {
		t.Fatalf("expected 200 OK from /api/mtls/vault with matching cert1, got %d %v", vOKResp.StatusCode, vOKBody)
	}
	if vNoCertResp, _ := callVault(clientNoCert, mtlsTok.AccessToken); vNoCertResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting cert-bound token without client cert, got %d", vNoCertResp.StatusCode)
	}
	if vWrongCertResp, _ := callVault(clientWithCert2, mtlsTok.AccessToken); vWrongCertResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting cert-bound token with mismatched cert2, got %d", vWrongCertResp.StatusCode)
	}

	// Verify unbound Bearer token downgrade is ALSO rejected on RequireMTLS even if client presents cert1!
	unboundTokResp, err := clientNoCert.PostForm(tlsSrv.URL+"/oauth/token", url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"plain-secret-client"},
		"client_secret": {"plain-secret-2026"},
		"scope":         {"vault:read"},
	})
	if err != nil {
		t.Fatalf("unbound token exchange: %v", err)
	}
	var unboundTok auth.TokenResponse
	_ = json.NewDecoder(unboundTokResp.Body).Decode(&unboundTok)
	_ = unboundTokResp.Body.Close()
	if vDowngradeResp, _ := callVault(clientWithCert1, unboundTok.AccessToken); vDowngradeResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unbound Bearer token downgrade against RequireMTLS, got %d", vDowngradeResp.StatusCode)
	}

	// Verify default-strict HTTPS enforcement rejects cleartext http:// CIBA callback when OAUTH_ALLOW_LOOPBACK_REDIRECT is false!
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                              "ciba-insecure-http-rejected",
		ClientSecretHash:                      auth.HashClientSecretSHA256("sec"),
		TokenEndpointAuthMethod:               "client_secret_post",
		BackchannelTokenDeliveryMode:          auth.CIBADeliveryPing,
		BackchannelClientNotificationEndpoint: "http://127.0.0.1:9999/cb",
		AllowedGrantTypes:                     []string{auth.GrantTypeCIBA},
		AllowedScopes:                         []string{"openid"},
	}); err == nil {
		t.Fatal("expected cleartext http:// CIBA callback to be rejected when OAUTH_ALLOW_LOOPBACK_REDIRECT is false")
	}

	// 3. OpenID CIBA Core 1.0 (`poll`, `ping`, `push`) + live Node ESM `frontend/auth/ciba.js` interop!
	cibaCfg := config.New()
	cibaCfg.Set("APP_NAME", "rawgo-ciba-e2e")
	cibaCfg.Set("APP_ENV", "development")
	cibaCfg.Set("APP_SECRET", "rawgo-increment4-ciba-master-secret-32bytes!")
	cibaCfg.Set("OAUTH_ISSUER", httpSrv.URL)
	cibaCfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")
	cibaCfg.Set("OAUTH_CIBA_POLL_INTERVAL", "100ms")

	cibaApp, err = New(Options{
		Config:  cibaCfg,
		DataDir: filepath.Join(tmpDir, "ciba-data"),
	})
	if err != nil {
		t.Fatalf("mvc.New (CIBA): %v", err)
	}
	defer func() { _ = cibaApp.Shutdown(ctx) }()

	// Register end-user Bob and log in on consumption device to get session cookies for /oauth/ciba/verify.
	if _, err := cibaApp.Auth.Register(ctx, auth.RegisterInput{
		ID:          "usr_ciba_bob",
		TenantID:    "default",
		Email:       "bob@ciba.rawgo.local",
		Username:    "bob",
		DisplayName: "Bob CIBA",
		Password:    "CibaStrongPass!2026",
		AutoVerify:  true,
	}); err != nil {
		t.Fatalf("Auth.Register bob: %v", err)
	}

	loginPayload, _ := json.Marshal(map[string]string{
		"identifier": "bob@ciba.rawgo.local",
		"password":   "CibaStrongPass!2026",
	})
	loginReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/auth/login", bytes.NewReader(loginPayload))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, cibaApp.CSRF, loginReq)
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatalf("POST /auth/login: %v", err)
	}
	_, _ = io.Copy(io.Discard, loginResp.Body)
	_ = loginResp.Body.Close()
	bobCookies := loginResp.Cookies()

	// Callback receiver for CIBA `ping` and `push` modes.
	var cbMu sync.Mutex
	var pingAuthHeaders []string
	var pushPayloads []map[string]any
	cbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cbMu.Lock()
		if strings.HasSuffix(r.URL.Path, "/ping") {
			pingAuthHeaders = append(pingAuthHeaders, r.Header.Get("Authorization"))
		} else if strings.HasSuffix(r.URL.Path, "/push") {
			pushPayloads = append(pushPayloads, body)
		}
		cbMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer cbSrv.Close()

	// Register CIBA Poll, Ping, and Push clients on cibaApp.OAuth2Server.
	for _, cl := range []auth.OAuthClientConfig{
		{
			ClientID:                     "ciba-poll-pos",
			ClientSecretHash:             auth.HashClientSecretSHA256("poll-secret-2026"),
			Public:                       false,
			TokenEndpointAuthMethod:      "client_secret_basic",
			BackchannelTokenDeliveryMode: auth.CIBADeliveryPoll,
			AllowedGrantTypes:            []string{auth.GrantTypeCIBA, auth.GrantTypeRefreshToken},
			AllowedScopes:                []string{"openid", "profile", "payments:authorize", "offline_access"},
		},
		{
			ClientID:                              "ciba-ping-kiosk",
			ClientSecretHash:                      auth.HashClientSecretSHA256("ping-secret-2026"),
			Public:                                false,
			TokenEndpointAuthMethod:               "client_secret_post",
			BackchannelTokenDeliveryMode:          auth.CIBADeliveryPing,
			BackchannelClientNotificationEndpoint: cbSrv.URL + "/cb/ping",
			AllowedGrantTypes:                     []string{auth.GrantTypeCIBA},
			AllowedScopes:                         []string{"openid", "payments:authorize"},
		},
		{
			ClientID:                              "ciba-push-atm",
			ClientSecretHash:                      auth.HashClientSecretSHA256("push-secret-2026"),
			Public:                                false,
			TokenEndpointAuthMethod:               "client_secret_post",
			BackchannelTokenDeliveryMode:          auth.CIBADeliveryPush,
			BackchannelClientNotificationEndpoint: cbSrv.URL + "/cb/push",
			AllowedGrantTypes:                     []string{auth.GrantTypeCIBA},
			AllowedScopes:                         []string{"openid", "payments:authorize"},
		},
	} {
		if err := cibaApp.OAuth2Server.RegisterClient(cl); err != nil {
			t.Fatalf("RegisterClient %s: %v", cl.ClientID, err)
		}
	}

	approveOnConsumptionDevice := func(authReqID string) {
		vBody, _ := json.Marshal(map[string]string{
			"auth_req_id": authReqID,
			"action":      "approve",
		})
		vReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/oauth/ciba/verify", bytes.NewReader(vBody))
		vReq.Header.Set("Content-Type", "application/json")
		vReq.Header.Set("X-Requested-With", "XMLHttpRequest")
		requesttest.AddCSRF(t, cibaApp.CSRF, vReq)
		for _, ck := range bobCookies {
			vReq.AddCookie(ck)
		}
		vResp, vErr := http.DefaultClient.Do(vReq)
		if vErr != nil {
			t.Fatalf("POST /oauth/ciba/verify: %v", vErr)
		}
		_, _ = io.Copy(io.Discard, vResp.Body)
		_ = vResp.Body.Close()
		if vResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK from /oauth/ciba/verify, got %d", vResp.StatusCode)
		}
	}

	// Verify CIBA Core §7.1 rejects <20-char low-entropy client_notification_token with 400!
	shortTokResp, _ := http.PostForm(httpSrv.URL+"/oauth/bc-authorize", url.Values{
		"client_id":                 {"ciba-ping-kiosk"},
		"client_secret":             {"ping-secret-2026"},
		"scope":                     {"openid payments:authorize"},
		"login_hint":                {"bob@ciba.rawgo.local"},
		"client_notification_token": {"short-19char-tok-99"},
	})
	_ = shortTokResp.Body.Close()
	if shortTokResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for <20-char client_notification_token, got %d", shortTokResp.StatusCode)
	}

	// Test CIBA `ping` mode -> callback receives Bearer notification token -> client redeems at /oauth/token!
	pingInitResp, err := http.PostForm(httpSrv.URL+"/oauth/bc-authorize", url.Values{
		"client_id":                 {"ciba-ping-kiosk"},
		"client_secret":             {"ping-secret-2026"},
		"scope":                     {"openid payments:authorize"},
		"login_hint":                {"bob@ciba.rawgo.local"},
		"binding_message":           {"Approve Wire #7788"},
		"client_notification_token": {"ping-notify-token-2026-xyz999"},
	})
	if err != nil {
		t.Fatalf("POST /oauth/bc-authorize (ping): %v", err)
	}
	var pingInit auth.BackchannelAuthResponse
	_ = json.NewDecoder(pingInitResp.Body).Decode(&pingInit)
	_ = pingInitResp.Body.Close()
	if pingInitResp.StatusCode != http.StatusOK || pingInit.AuthReqID == "" {
		t.Fatalf("unexpected CIBA ping init: %d %+v", pingInitResp.StatusCode, pingInit)
	}

	approveOnConsumptionDevice(pingInit.AuthReqID)
	cbMu.Lock()
	gotPingHeaders := append([]string(nil), pingAuthHeaders...)
	cbMu.Unlock()
	if len(gotPingHeaders) != 1 || gotPingHeaders[0] != "Bearer ping-notify-token-2026-xyz999" {
		t.Fatalf("expected CIBA ping callback with Bearer ping-notify-token-2026-xyz999, got %v", gotPingHeaders)
	}

	pingTokResp, _ := http.PostForm(httpSrv.URL+"/oauth/token", url.Values{
		"grant_type":    {auth.GrantTypeCIBA},
		"client_id":     {"ciba-ping-kiosk"},
		"client_secret": {"ping-secret-2026"},
		"auth_req_id":   {pingInit.AuthReqID},
	})
	var pingTok auth.TokenResponse
	_ = json.NewDecoder(pingTokResp.Body).Decode(&pingTok)
	_ = pingTokResp.Body.Close()
	if pingTokResp.StatusCode != http.StatusOK || pingTok.AccessToken == "" || pingTok.IDToken == "" {
		t.Fatalf("expected CIBA ping token exchange 200 OK, got %d %+v", pingTokResp.StatusCode, pingTok)
	}

	// Test CIBA `push` mode -> tokens pushed directly to callback AND polling /oauth/token is forbidden!
	pushInitResp, _ := http.PostForm(httpSrv.URL+"/oauth/bc-authorize", url.Values{
		"client_id":                 {"ciba-push-atm"},
		"client_secret":             {"push-secret-2026"},
		"scope":                     {"openid payments:authorize"},
		"login_hint":                {"bob@ciba.rawgo.local"},
		"binding_message":           {"ATM Withdrawal $400"},
		"client_notification_token": {"push-notify-token-2026-xyz888"},
	})
	var pushInit auth.BackchannelAuthResponse
	_ = json.NewDecoder(pushInitResp.Body).Decode(&pushInit)
	_ = pushInitResp.Body.Close()

	forbidPollResp, _ := http.PostForm(httpSrv.URL+"/oauth/token", url.Values{
		"grant_type":    {auth.GrantTypeCIBA},
		"client_id":     {"ciba-push-atm"},
		"client_secret": {"push-secret-2026"},
		"auth_req_id":   {pushInit.AuthReqID},
	})
	var forbidPollBody map[string]any
	_ = json.NewDecoder(forbidPollResp.Body).Decode(&forbidPollBody)
	_ = forbidPollResp.Body.Close()
	if forbidPollBody["error"] != "unauthorized_client" {
		t.Fatalf("expected unauthorized_client when push client polls /oauth/token, got %v", forbidPollBody)
	}

	approveOnConsumptionDevice(pushInit.AuthReqID)
	cbMu.Lock()
	gotPush := append([]map[string]any(nil), pushPayloads...)
	cbMu.Unlock()
	if len(gotPush) != 1 || gotPush[0]["auth_req_id"] != pushInit.AuthReqID || gotPush[0]["access_token"] == "" {
		t.Fatalf("expected CIBA push callback with minted tokens, got %v", gotPush)
	}

	// Live Node ESM `frontend/auth/ciba.js` (`CIBAClient`) + `frontend/auth/dpop.js` (`DPoPClient`) <-> Go MVC Server!
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
			var cookiePairs []string
			for _, ck := range bobCookies {
				cookiePairs = append(cookiePairs, ck.Name+"="+ck.Value)
			}
			cookieHdr := strings.Join(cookiePairs, "; ")
			absCiba, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "ciba.js"))
			absDPoP, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "dpop.js"))
			cibaURL := "file://" + filepath.ToSlash(absCiba)
			dpopURL := "file://" + filepath.ToSlash(absDPoP)

			nodeScript := requesttest.NodeCSRFSetup + fmt.Sprintf(`
import { CIBAClient } from %q;
import { DPoPClient } from %q;

const baseURL = %q;
await installCSRFTransport(baseURL);
const cookieHdr = %q;

const dpop = new DPoPClient();
const ciba = new CIBAClient({
  backchannelEndpoint: baseURL + '/oauth/bc-authorize',
  tokenEndpoint: baseURL + '/oauth/token',
  clientId: 'ciba-poll-pos',
  clientSecret: 'poll-secret-2026',
  dpopClient: dpop,
});

const init = await ciba.initiate({
  loginHint: 'bob@ciba.rawgo.local',
  scope: 'openid profile payments:authorize offline_access',
  bindingMessage: 'POS Terminal #42',
});
if (!init.authReqId) throw new Error('missing authReqId');

let sawPending = false;
const tokens = await ciba.pollForTokens({
  authReqId: init.authReqId,
  intervalSeconds: 0.12,
  expiresInSeconds: 10,
  onPending: async ({ attempt, code }) => {
    if (attempt === 1 && code === 'authorization_pending') {
      sawPending = true;
      await fetch(baseURL + '/oauth/ciba/verify', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-Requested-With': 'XMLHttpRequest',
          'Cookie': cookieHdr,
        },
        body: JSON.stringify({ auth_req_id: init.authReqId, action: 'approve' }),
      });
    }
  },
});
if (!sawPending || !tokens.access_token || tokens.token_type !== 'DPoP' || !tokens.id_token) {
  throw new Error('unexpected CIBA poll tokens: ' + JSON.stringify(tokens));
}
console.log('MVC_CIBA_DPOP_OK token_type=' + tokens.token_type);
`, cibaURL, dpopURL, httpSrv.URL, cookieHdr)

			cmd := exec.CommandContext(ctx, nodeBin, "--input-type=module", "-e", nodeScript)
			out, nErr := cmd.CombinedOutput()
			if nErr != nil {
				t.Fatalf("live Node CIBAClient+DPoPClient <-> MVC conformance failed: %v\n%s", nErr, string(out))
			}
			if !strings.Contains(string(out), "MVC_CIBA_DPOP_OK") {
				t.Fatalf("unexpected Node CIBA output: %s", string(out))
			}
		}
	}
}

func TestIncrement4WorkflowB_ISO20022InstantPaymentRails(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-instant-rails-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment4-instant-rails-secret-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	postJSON := func(path string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		requesttest.AddCSRF(t, app.CSRF, req)
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	// 1. Register CoA and capitalize operating cash & customer DDAs.
	for _, sp := range []ledger.AccountSpec{
		{ID: "asset:op_cash", Name: "Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "liab:dda_sender", Name: "Corporate Sender DDA", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "liab:dda_receiver", Name: "Corporate Receiver DDA", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:cap", Name: "Treasury Equity", Type: ledger.AccountEquity, Currency: "USD"},
	} {
		if rec := postJSON("/api/ledger/accounts", sp); rec.Code != http.StatusCreated {
			t.Fatalf("register %s failed: %d %s", sp.ID, rec.Code, rec.Body.String())
		}
	}

	baseTime := time.Date(2026, time.November, 14, 14, 0, 0, 0, time.UTC)
	if rec := postJSON("/api/ledger/commit", ledger.Transaction{
		TxID:           "tx_inst_mvc_seed",
		IdempotencyKey: "idem_inst_mvc_seed",
		Description:    "Seed cash and DDAs",
		Timestamp:      baseTime,
		Postings: []ledger.Posting{
			{AccountID: "asset:op_cash", Type: ledger.EntryDebit, AmountCents: 100_000_000, Currency: "USD"},
			{AccountID: "equity:cap", Type: ledger.EntryCredit, AmountCents: 70_000_000, Currency: "USD"},
			{AccountID: "liab:dda_sender", Type: ledger.EntryCredit, AmountCents: 30_000_000, Currency: "USD"},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("seed commit failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Register FedNow rail and prefund $500,000.00 (50,000,000 cents).
	if rec := postJSON("/api/ledger/instant-rails", map[string]any{
		"name": "fednow",
		"config": ledger.InstantRailConfig{
			Network:                 ledger.ClearingFedNow,
			Currency:                "USD",
			InstitutionABA:          "021000021",
			InstitutionBIC:          "CHASUS33XXX",
			PrefundedReserveAccount: "asset:fednow_res",
			InFlightClearingAccount: "liab:fednow_hold",
			ReturnSuspenseAccount:   "liab:fednow_ret",
		},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ledger/instant-rails failed: %d %s", rec.Code, rec.Body.String())
	}

	if rec := postJSON("/api/ledger/instant-rails/prefund", map[string]any{
		"rail":                   "fednow",
		"tx_id":                  "tx_prefund_mvc_1",
		"operating_cash_account": "asset:op_cash",
		"amount_minor":           int64(50_000_000),
		"timestamp":              baseTime.Unix(),
	}); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/instant-rails/prefund failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Submit Outbound #1 ($90,000.00) -> settle via pacs.002 XML (`ACSC`), and Outbound #2 ($40,000.00) -> reject (`RJCT` `AC04`)!
	uetr1 := ledger.DeterministicUETR("mvc-e2e-fednow-1")
	out1Rec := postJSON("/api/ledger/instant-rails/outbound", map[string]any{
		"rail":             "fednow",
		"customer_account": "liab:dda_sender",
		"message_id":       "MSG-MVC-OUT-1",
		"submitted_at":     baseTime.Add(100 * time.Millisecond),
		"transaction": ledger.Pacs008TxInfo{
			InstructionID:        "INSTR-MVC-1",
			EndToEndID:           "E2E-MVC-1",
			UETR:                 uetr1,
			Currency:             "USD",
			AmountMinor:          9_000_000,
			InstructingAgent:     ledger.PacsAgent{ABARouting: "021000021"},
			InstructedAgent:      ledger.PacsAgent{ABARouting: "026009593"},
			DebtorName:           "Sender Alpha",
			DebtorAccountOther:   "DDA-SENDER-1",
			CreditorName:         "Beneficiary One",
			CreditorAccountOther: "BEN-001",
		},
	})
	if out1Rec.Code != http.StatusOK || !strings.Contains(out1Rec.Body.String(), "pacs.008.001.08") {
		t.Fatalf("outbound #1 failed: %d %s", out1Rec.Code, out1Rec.Body.String())
	}

	// Encode pacs.002 ACSC XML via MVC codec endpoint and feed into /api/ledger/instant-rails/status!
	pacs002Rec := postJSON("/api/ledger/settlement/iso20022/pacs002", ledger.Pacs002StatusReport{
		MessageID:         "MSG-MVC-STS-1",
		CreationDateTime:  baseTime.Add(350 * time.Millisecond),
		InstructingAgent:  ledger.PacsAgent{ABARouting: "026009593"},
		InstructedAgent:   ledger.PacsAgent{ABARouting: "021000021"},
		OriginalMessageID: "MSG-MVC-OUT-1",
		GroupStatus:       ledger.InstantStatusSettled,
		Transactions: []ledger.Pacs002TxStatus{
			{
				StatusID:           "STS-MVC-1",
				OriginalEndToEndID: "E2E-MVC-1",
				OriginalUETR:       uetr1,
				TransactionStatus:  ledger.InstantStatusSettled,
			},
		},
	})
	if pacs002Rec.Code != http.StatusOK || !strings.Contains(pacs002Rec.Body.String(), "pacs.002.001.10") {
		t.Fatalf("encode pacs.002 failed: %d %s", pacs002Rec.Code, pacs002Rec.Body.String())
	}
	if stRec := postJSON("/api/ledger/instant-rails/status", map[string]any{
		"rail":        "fednow",
		"pacs002_xml": pacs002Rec.Body.String(),
	}); stRec.Code != http.StatusOK {
		t.Fatalf("settle ACSC failed: %d %s", stRec.Code, stRec.Body.String())
	}

	// Outbound #2 -> RJCT -> verify zero-leak hold release!
	uetr2 := ledger.DeterministicUETR("mvc-e2e-fednow-2")
	if out2Rec := postJSON("/api/ledger/instant-rails/outbound", map[string]any{
		"rail":             "fednow",
		"customer_account": "liab:dda_sender",
		"message_id":       "MSG-MVC-OUT-2",
		"submitted_at":     baseTime.Add(500 * time.Millisecond),
		"transaction": ledger.Pacs008TxInfo{
			InstructionID:        "INSTR-MVC-2",
			EndToEndID:           "E2E-MVC-2",
			UETR:                 uetr2,
			Currency:             "USD",
			AmountMinor:          4_000_000,
			InstructingAgent:     ledger.PacsAgent{ABARouting: "021000021"},
			InstructedAgent:      ledger.PacsAgent{ABARouting: "026009593"},
			DebtorName:           "Sender Alpha",
			DebtorAccountOther:   "DDA-SENDER-1",
			CreditorName:         "Closed Beneficiary",
			CreditorAccountOther: "CLOSED-999",
		},
	}); out2Rec.Code != http.StatusOK {
		t.Fatalf("outbound #2 failed: %d %s", out2Rec.Code, out2Rec.Body.String())
	}
	if rjctRec := postJSON("/api/ledger/instant-rails/status", map[string]any{
		"rail": "fednow",
		"report": ledger.Pacs002StatusReport{
			MessageID:         "MSG-MVC-RJCT-2",
			CreationDateTime:  baseTime.Add(700 * time.Millisecond),
			InstructingAgent:  ledger.PacsAgent{ABARouting: "026009593"},
			InstructedAgent:   ledger.PacsAgent{ABARouting: "021000021"},
			OriginalMessageID: "MSG-MVC-OUT-2",
			GroupStatus:       ledger.InstantStatusRejected,
			Transactions: []ledger.Pacs002TxStatus{
				{
					StatusID:           "STS-MVC-2",
					OriginalEndToEndID: "E2E-MVC-2",
					OriginalUETR:       uetr2,
					TransactionStatus:  ledger.InstantStatusRejected,
					ReasonCode:         ledger.ReasonClosedAccount,
				},
			},
		},
	}); rjctRec.Code != http.StatusOK {
		t.Fatalf("settle RJCT failed: %d %s", rjctRec.Code, rjctRec.Body.String())
	}

	// 4. Inbound pacs.008 ($35,000.00) + post-settlement pacs.004 partial return ($15,000.00) on Outbound #1!
	uetrIn := ledger.DeterministicUETR("mvc-e2e-fednow-in-3")
	if inRec := postJSON("/api/ledger/instant-rails/inbound", map[string]any{
		"rail":        "fednow",
		"received_at": baseTime.Add(time.Second),
		"beneficiary_account_map": map[string]string{
			"DDA-RECV-1": "liab:dda_receiver",
		},
		"transfer": ledger.Pacs008CreditTransfer{
			MessageID:               "MSG-MVC-IN-3",
			CreationDateTime:        baseTime.Add(time.Second),
			Currency:                "USD",
			InterbankSettlementDate: "2026-11-14",
			ClearingSystem:          ledger.ClearingFedNow,
			Transactions: []ledger.Pacs008TxInfo{
				{
					InstructionID:        "INSTR-MVC-IN-3",
					EndToEndID:           "E2E-MVC-IN-3",
					UETR:                 uetrIn,
					Currency:             "USD",
					AmountMinor:          3_500_000,
					InstructingAgent:     ledger.PacsAgent{ABARouting: "121000248"},
					InstructedAgent:      ledger.PacsAgent{ABARouting: "021000021"},
					DebtorName:           "External Sender",
					DebtorAccountOther:   "EXT-100",
					CreditorName:         "Corporate Receiver",
					CreditorAccountOther: "DDA-RECV-1",
				},
			},
		},
	}); inRec.Code != http.StatusOK {
		t.Fatalf("inbound pacs.008 failed: %d %s", inRec.Code, inRec.Body.String())
	}

	pacs004Rec := postJSON("/api/ledger/settlement/iso20022/pacs004", ledger.Pacs004PaymentReturn{
		MessageID:               "MSG-MVC-RET-1",
		CreationDateTime:        baseTime.Add(5 * time.Second),
		Currency:                "USD",
		InterbankSettlementDate: "2026-11-14",
		ClearingSystem:          ledger.ClearingFedNow,
		Transactions: []ledger.Pacs004ReturnTx{
			{
				ReturnID:                  "RTR-MVC-1",
				OriginalMessageID:         "MSG-MVC-OUT-1",
				OriginalEndToEndID:        "E2E-MVC-1",
				OriginalUETR:              uetr1,
				Currency:                  "USD",
				OriginalInterbankAmtMinor: 9_000_000,
				ReturnedInterbankAmtMinor: 1_500_000,
				ReturnReasonCode:          ledger.ReasonCustomerReturnRequest,
				InstructingAgent:          ledger.PacsAgent{ABARouting: "026009593"},
				InstructedAgent:           ledger.PacsAgent{ABARouting: "021000021"},
			},
		},
	})
	if pacs004Rec.Code != http.StatusOK || !strings.Contains(pacs004Rec.Body.String(), "pacs.004.001.09") {
		t.Fatalf("encode pacs.004 failed: %d %s", pacs004Rec.Code, pacs004Rec.Body.String())
	}
	if retRec := postJSON("/api/ledger/instant-rails/return", map[string]any{
		"rail":        "fednow",
		"pacs004_xml": pacs004Rec.Body.String(),
	}); retRec.Code != http.StatusOK {
		t.Fatalf("process pacs.004 return failed: %d %s", retRec.Code, retRec.Body.String())
	}

	// Verify snapshot: zero stuck in-flight holds, exact sender DDA ($300k - $90k + $15k = $225k = 22,500,000), TrialBalanceOK!
	snapReq := httptest.NewRequest(http.MethodGet, "/api/ledger/instant-rails/snapshot?rail=fednow", nil)
	snapRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, snapRec, snapReq)
	var snap ledger.InstantRailSnapshot
	_ = json.Unmarshal(snapRec.Body.Bytes(), &snap)
	if snapRec.Code != http.StatusOK || !snap.TrialBalanceOK || snap.InFlightHoldMinor != 0 ||
		snap.RejectedCount != 1 || snap.PartiallyReturnedCount != 1 || snap.ReturnedVolumeMinor != 1_500_000 {
		t.Fatalf("unexpected instant rail snapshot: %d %+v", snapRec.Code, snap)
	}
	if gotSender := app.Ledger.Engine.Balance("liab:dda_sender"); gotSender != 22_500_000 {
		t.Fatalf("expected sender DDA balance 22500000 ($225,000.00), got %d", gotSender)
	}
}

func TestIncrement4WorkflowC_SQLiteV060PartialCoveringAndWindowing(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-sqlite-v060-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment4-sqlite-v060-secret-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Check /_rawgo/sqlite/status advertises v0.6.0+ capabilities!
	stReq := httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil)
	stRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, stRec, stReq)
	if stRec.Code != http.StatusOK ||
		!strings.Contains(stRec.Body.String(), `"primitive_version":"`+sqlite.Version+`"`) ||
		!strings.Contains(stRec.Body.String(), `"covering_index_scans_supported":true`) {
		t.Fatalf("unexpected /_rawgo/sqlite/status: %d %s", stRec.Code, stRec.Body.String())
	}

	// 2. Create table with Partial UNIQUE Index, Expression Index, and Composite Covering Index!
	sqlDB, err := app.SQLite.Open("analytics_v060")
	if err != nil {
		t.Fatalf("SQLite.Open: %v", err)
	}
	var jMode string
	_ = sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&jMode)

	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE trade_tickets (
			id INTEGER PRIMARY KEY,
			desk_code TEXT NOT NULL,
			counterparty TEXT NOT NULL,
			status TEXT NOT NULL,
			notional_cents INTEGER NOT NULL
		);
		CREATE UNIQUE INDEX idx_tickets_open_desk ON trade_tickets(desk_code) WHERE status = 'OPEN';
		CREATE INDEX idx_tickets_lower_cpty ON trade_tickets(LOWER(counterparty));
		CREATE INDEX idx_tickets_covering ON trade_tickets(desk_code, notional_cents);
	`); err != nil {
		t.Fatalf("v0.6.0 DDL failed: %v", err)
	}

	// Multiple 'CLOSED' tickets for same desk_code succeed, while a second 'OPEN' ticket fails partial UNIQUE!
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO trade_tickets VALUES
			(1, 'RATES-NY', 'Meridian Alpha', 'CLOSED', 10000),
			(2, 'RATES-NY', 'meridian alpha', 'CLOSED', 20000),
			(3, 'RATES-NY', 'Sovereign Beta', 'OPEN',   30000),
			(4, 'FX-LDN',   'Meridian Alpha', 'OPEN',   50000);
	`); err != nil {
		t.Fatalf("seed trade_tickets failed: %v", err)
	}
	if _, dupErr := sqlDB.ExecContext(ctx, `INSERT INTO trade_tickets VALUES (5, 'RATES-NY', 'Apex LP', 'OPEN', 40000)`); dupErr == nil {
		t.Fatalf("expected partial UNIQUE index idx_tickets_open_desk to reject second OPEN ticket for RATES-NY")
	}

	// 3. Verify Covering Index-Only Scan (`USING COVERING INDEX idx_tickets_covering`) and Expression Index lookup!
	var eqpID, eqpParent, eqpNotUsed int
	var eqpDetail string
	if err := sqlDB.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT notional_cents FROM trade_tickets WHERE desk_code = 'RATES-NY'`).Scan(&eqpID, &eqpParent, &eqpNotUsed, &eqpDetail); err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN covering index: %v", err)
	}
	if !strings.Contains(eqpDetail, "COVERING INDEX idx_tickets_covering") {
		t.Fatalf("expected USING COVERING INDEX idx_tickets_covering, got %q", eqpDetail)
	}

	var exprPlanDetail string
	if err := sqlDB.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT id FROM trade_tickets WHERE LOWER(counterparty) = 'meridian alpha'`).Scan(&eqpID, &eqpParent, &eqpNotUsed, &exprPlanDetail); err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN expression index: %v", err)
	}
	if !strings.Contains(exprPlanDetail, "idx_tickets_lower_cpty") {
		t.Fatalf("expected expression index idx_tickets_lower_cpty in plan, got %q", exprPlanDetail)
	}
	var cptyCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM trade_tickets WHERE LOWER(counterparty) = 'meridian alpha'`).Scan(&cptyCount); err != nil || cptyCount != 3 {
		t.Fatalf("expected 3 case-insensitive Meridian Alpha rows via expression index, got %d (err=%v)", cptyCount, err)
	}

	// 4. Verify PERCENT_RANK(), CUME_DIST(), and EXCLUDE CURRENT ROW window framing!
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT id,
		       PERCENT_RANK() OVER (ORDER BY notional_cents),
		       CUME_DIST() OVER (ORDER BY notional_cents),
		       SUM(notional_cents) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING EXCLUDE CURRENT ROW)
		FROM trade_tickets
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("window analytic query failed: %v", err)
	}
	type winRow struct {
		id      int
		pctRank float64
		cume    float64
		exclSum int64
	}
	var gotRows []winRow
	for rows.Next() {
		var r winRow
		if err := rows.Scan(&r.id, &r.pctRank, &r.cume, &r.exclSum); err != nil {
			t.Fatalf("Scan window row: %v", err)
		}
		gotRows = append(gotRows, r)
	}
	_ = rows.Close()
	if len(gotRows) != 4 ||
		math.Abs(gotRows[0].pctRank-0.0) > 1e-9 ||
		math.Abs(gotRows[3].pctRank-1.0) > 1e-9 ||
		math.Abs(gotRows[1].cume-0.5) > 1e-9 ||
		gotRows[1].exclSum != 40000 { // neighbors of row 2 (10000, 20000, 30000) excluding row 2 == 10000 + 30000 = 40000!
		t.Fatalf("unexpected PERCENT_RANK / CUME_DIST / EXCLUDE CURRENT ROW results: %+v", gotRows)
	}

	// 5. Snapshot via /api/sqlite/backup and verify B-Tree + /usr/bin/sqlite3 PRAGMA integrity_check == "ok"!
	bkBody, _ := json.Marshal(map[string]string{
		"database":    "analytics_v060",
		"destination": "analytics_v060_backup.sqlite",
	})
	bkReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/backup", bytes.NewReader(bkBody))
	bkReq.Header.Set("Content-Type", "application/json")
	bkRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, bkRec, bkReq)
	if bkRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/backup failed: %d %s", bkRec.Code, bkRec.Body.String())
	}
	var bkOut struct {
		Destination string            `json:"destination"`
		Report      sqlite.FileReport `json:"report"`
	}
	_ = json.Unmarshal(bkRec.Body.Bytes(), &bkOut)
	if !bkOut.Report.IntegrityOK {
		t.Fatalf("expected IntegrityOK=true on v0.6.0 backup, got %+v", bkOut.Report)
	}
	if bin, berr := exec.LookPath("sqlite3"); berr == nil {
		icOut, cerr := exec.Command(bin, bkOut.Destination, "PRAGMA integrity_check;").CombinedOutput()
		if cerr != nil || strings.TrimSpace(string(icOut)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on v0.6.0 DB: %v (%s)", cerr, string(icOut))
		}
	}
}

func TestIncrement4WorkflowD_UnifiedSubprocessResourceIsolation(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	t.Setenv("RAWGO_HOST_SUPER_SECRET", "do-not-leak-into-worker")

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-subproc-isolation-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment4-subproc-isolation-32b!!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	scratchBase := filepath.Join(tmpDir, "worker-scratch")
	if err := os.MkdirAll(scratchBase, 0o700); err != nil {
		t.Fatalf("MkdirAll scratchBase: %v", err)
	}

	poolCfg := rawunified.DefaultSubprocessPoolConfig(os.Args[0], "-test.run=^TestMVCIsolatedSubprocessWorkerHelper$")
	poolCfg.Env = []string{"RAWGO_MVC_ISOLATED_WORKER=1"}
	poolCfg.MaxWorkers = 1
	poolCfg.PrewarmWorkers = 1
	poolCfg.MaxTasksPerWorker = 2
	poolCfg.TaskTimeout = 450 * time.Millisecond
	poolCfg.GracePeriod = 40 * time.Millisecond
	poolCfg.ResourceProfile = rawunified.SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		TempBaseDir:         scratchBase,
		CleanEnv:            true,
		AllowedEnvKeys:      []string{"PATH", "HOME", "SYSTEMROOT", "TMPDIR"},
		MaxFileSizeBytes:    4096,
	}

	pool, err := app.NewSubprocessPool(poolCfg)
	if err != nil {
		t.Fatalf("app.NewSubprocessPool: %v", err)
	}
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}

	// 1. Verify CleanEnv stripped RAWGO_HOST_SUPER_SECRET and IsolateTempDir created a confined 0700 directory!
	isoRaw, err := pool.Execute(ctx, "inspect_isolation", nil)
	if err != nil {
		t.Fatalf("Execute inspect_isolation: %v", err)
	}
	var isoOut struct {
		SecretLeaked bool   `json:"secret_leaked"`
		TmpDir       string `json:"tmp_dir"`
		TmpPerm      string `json:"tmp_perm"`
	}
	_ = json.Unmarshal(isoRaw, &isoOut)
	if isoOut.SecretLeaked {
		t.Fatalf("expected CleanEnv=true to strip RAWGO_HOST_SUPER_SECRET from child worker")
	}
	if !strings.HasPrefix(isoOut.TmpDir, scratchBase) || isoOut.TmpPerm != "0700" {
		t.Fatalf("expected confined 0700 scratch dir under %s, got dir=%q perm=%q", scratchBase, isoOut.TmpDir, isoOut.TmpPerm)
	}

	// 2. Verify RLIMIT_FSIZE (4096B) blocks 32KiB file write inside child worker cleanly!
	fsizeOut, err := pool.Execute(ctx, "write_oversized_file", nil)
	if err != nil {
		t.Fatalf("Execute write_oversized_file: %v", err)
	}
	if !strings.HasPrefix(string(fsizeOut), "fsize_blocked:") {
		t.Fatalf("expected RLIMIT_FSIZE to block 32KiB write, got %q", string(fsizeOut))
	}
	// MaxTasksPerWorker=2 recycled worker #1 -> its scratch TmpDir must be removed!
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, stErr := os.Stat(isoOut.TmpDir); os.IsNotExist(stErr) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, stErr := os.Stat(isoOut.TmpDir); !os.IsNotExist(stErr) {
		t.Fatalf("expected recycled worker temp dir %s to be cleaned up", isoOut.TmpDir)
	}

	// 3. Spawn a grandchild sleeper and hang -> timeout must kill BOTH the worker and the grandchild via -pgid!
	pidFile := filepath.Join(tmpDir, "grandchild.pid")
	_, hangErr := pool.Execute(ctx, "spawn_grandchild_and_hang", []byte(pidFile))
	if hangErr == nil {
		t.Fatalf("expected timeout error from spawn_grandchild_and_hang")
	}
	pidBytes, rErr := os.ReadFile(pidFile)
	if rErr != nil {
		t.Fatalf("expected grandchild pid file to be written before timeout: %v", rErr)
	}
	gcPID, _ := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if gcPID <= 0 {
		t.Fatalf("invalid grandchild pid %q", string(pidBytes))
	}

	// Verify grandchild PID is dead (ESRCH on signal 0)!
	dead := false
	for i := 0; i < 40; i++ {
		if sigErr := syscall.Kill(gcPID, 0); sigErr != nil {
			dead = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(gcPID, syscall.SIGKILL)
		t.Fatalf("expected IsolateProcessGroup (-pgid) kill to terminate grandchild PID %d", gcPID)
	}

	// 4. Verify /_rawgo/unified/subprocess-pools exposes rawunified.Version, resource_profile, and rusage/cleanup telemetry!
	stReq := httptest.NewRequest(http.MethodGet, "/_rawgo/unified/subprocess-pools", nil)
	stRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/unified/subprocess-pools status=%d body=%s", stRec.Code, stRec.Body.String())
	}
	var poolStatus struct {
		Version string                              `json:"version"`
		Pools   []rawunified.SubprocessPoolSnapshot `json:"pools"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &poolStatus)
	if poolStatus.Version != rawunified.Version || len(poolStatus.Pools) != 1 {
		t.Fatalf("unexpected /_rawgo/unified/subprocess-pools payload: %s", stRec.Body.String())
	}
	tele := poolStatus.Pools[0].ResourceTelemetry
	if tele.ProcessGroupKillsTotal == 0 || tele.CleanedTempDirsTotal == 0 || tele.PeakWorkerMaxRSSBytes == 0 {
		t.Fatalf("expected positive ProcessGroupKillsTotal, CleanedTempDirsTotal, and PeakWorkerMaxRSSBytes, got %+v", tele)
	}
}
