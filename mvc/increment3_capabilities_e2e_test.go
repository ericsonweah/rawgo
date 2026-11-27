package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// TestMVCSubprocessWorkerHelper is invoked ONLY as an isolated child OS process by
// TestIncrement3WorkflowD_UnifiedSubprocessPreemptiveSupervision when RAWGO_MVC_SUBPROCESS_HELPER=1.
func TestMVCSubprocessWorkerHelper(t *testing.T) {
	if os.Getenv("RAWGO_MVC_SUBPROCESS_HELPER") != "1" {
		return
	}
	err := rawunified.RunSubprocessWorkerLoop(os.Stdin, os.Stdout, 1<<20, func(_ context.Context, op string, payload []byte) ([]byte, error) {
		switch op {
		case "echo":
			return append([]byte("mvc-worker:"), payload...), nil
		case "infinite_spin":
			// Deliberately non-cooperative CPU spin loop ignoring context cancellation.
			var sink uint64
			for {
				sink++
				if sink == 0 {
					runtime.KeepAlive(sink)
				}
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

func TestIncrement3WorkflowA_FAPI2DPoPPARDeviceAndWebCrypto(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-fapi2-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment3-fapi2-master-secret-32bytes!")
	cfg.Set("OAUTH_REQUIRE_DPOP_NONCE", "true")
	cfg.Set("OAUTH_ENABLE_DYNAMIC_REGISTRATION", "true")
	cfg.Set("OAUTH_INITIAL_REGISTRATION_TOKEN", "init-reg-token-2026")

	// Start an httptest.Server whose URL becomes OAUTH_ISSUER so RFC 9449 htu matches exact origin+path.
	var app *App
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Router.ServeHTTP(w, r)
	}))
	defer ts.Close()

	cfg.Set("OAUTH_ISSUER", ts.URL)
	var err error
	app, err = New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Mount an MVC business API endpoint protected by TokenCan("profile") AND an explicit RequireDPoP endpoint.
	app.Router.Get("/api/fapi/me", func(w http.ResponseWriter, r *http.Request) {
		ap, _ := auth.PrincipalFromContext(r.Context())
		sp, _ := security.PrincipalFromContext(r.Context())
		method := ""
		accountID := ""
		if ap != nil {
			method = string(ap.Method)
			accountID = ap.AccountID
		}
		spID := ""
		if sp != nil {
			spID = sp.ID
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"account_id": accountID,
			"sp_id":      spID,
			"method":     method,
		})
	}, app.TokenCan("profile"))

	app.Router.Get("/api/fapi/strict-dpop", func(w http.ResponseWriter, r *http.Request) {
		proof, _ := auth.DPoPProofFromContext(r.Context())
		jkt := ""
		if proof != nil {
			jkt = proof.JKT
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":  true,
			"jkt": jkt,
		})
	}, app.RequireDPoP(auth.DPoPResourceOptions{
		AllowBearer:    false,
		RequireNonce:   true,
		RequiredScopes: []string{"profile"},
	}))

	httpClient := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Verify OIDC / RFC 8414 Discovery metadata advertises PAR, Device, DCR, and DPoP algorithms.
	discResp, err := httpClient.Get(ts.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET /.well-known/openid-configuration: %v", err)
	}
	var disc auth.OIDCDiscoveryDocument
	_ = json.NewDecoder(discResp.Body).Decode(&disc)
	_ = discResp.Body.Close()
	if discResp.StatusCode != http.StatusOK ||
		disc.PushedAuthorizationRequestEndpoint != ts.URL+"/oauth/par" ||
		disc.DeviceAuthorizationEndpoint != ts.URL+"/oauth/device_authorization" ||
		disc.RegistrationEndpoint != ts.URL+"/oauth/register" ||
		len(disc.DPoPSigningAlgValuesSupported) < 2 {
		t.Fatalf("unexpected OIDC discovery metadata: %+v", disc)
	}

	// 2. Register an end-user account and obtain first-party session cookies for authorization consent.
	if _, err := app.Auth.Register(ctx, auth.RegisterInput{
		ID:          "usr_fapi2_alice",
		TenantID:    "default",
		Email:       "alice@fapi2.rawgo.local",
		Username:    "alice",
		DisplayName: "Alice FAPI",
		Password:    "Fapi2StrongPass!2026",
		AutoVerify:  true,
	}); err != nil {
		t.Fatalf("Auth.Register: %v", err)
	}

	loginBody, _ := json.Marshal(map[string]string{
		"identifier": "alice@fapi2.rawgo.local",
		"password":   "Fapi2StrongPass!2026",
	})
	loginReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/auth/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, loginReq)
	loginResp, err := httpClient.Do(loginReq)
	if err != nil {
		t.Fatalf("POST /auth/login: %v", err)
	}
	_, _ = io.Copy(io.Discard, loginResp.Body)
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /auth/login status=%d", loginResp.StatusCode)
	}
	userCookies := loginResp.Cookies()

	// 3. RFC 7591 Dynamic Client Registration (first reject missing InitialRegistrationToken, then 201 Created).
	dcrPayload, _ := json.Marshal(map[string]any{
		"client_name":                           "FAPI 2.0 Browser SPA",
		"redirect_uris":                         []string{"http://127.0.0.1:3000/cb"},
		"grant_types":                           []string{"authorization_code", "refresh_token"},
		"response_types":                        []string{"code"},
		"token_endpoint_auth_method":            "none",
		"scope":                                 "openid profile email offline_access",
		"dpop_bound_access_tokens":              true,
		"require_pushed_authorization_requests": true,
	})
	unauthRegResp, err := httpClient.Post(ts.URL+"/oauth/register", "application/json", bytes.NewReader(dcrPayload))
	if err != nil {
		t.Fatalf("POST /oauth/register unauth: %v", err)
	}
	_, _ = io.Copy(io.Discard, unauthRegResp.Body)
	_ = unauthRegResp.Body.Close()
	if unauthRegResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without InitialRegistrationToken, got %d", unauthRegResp.StatusCode)
	}

	regReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/register", bytes.NewReader(dcrPayload))
	regReq.Header.Set("Content-Type", "application/json")
	regReq.Header.Set("Authorization", "Bearer init-reg-token-2026")
	regResp, err := httpClient.Do(regReq)
	if err != nil {
		t.Fatalf("POST /oauth/register: %v", err)
	}
	var regClient auth.DynamicClientRegistrationResponse
	_ = json.NewDecoder(regResp.Body).Decode(&regClient)
	_ = regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated || regClient.ClientID == "" || !regClient.RequirePushedAuthReq {
		t.Fatalf("expected 201 Created from /oauth/register, got status=%d body=%+v", regResp.StatusCode, regClient)
	}

	// Verify direct /oauth/authorize without PAR request_uri is rejected when RequirePAR is true.
	directAuthReq, _ := http.NewRequest(http.MethodGet,
		ts.URL+"/oauth/authorize?response_type=code&client_id="+url.QueryEscape(regClient.ClientID)+
			"&redirect_uri="+url.QueryEscape("http://127.0.0.1:3000/cb")+
			"&code_challenge=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM&code_challenge_method=S256", nil)
	for _, ck := range userCookies {
		directAuthReq.AddCookie(ck)
	}
	directAuthResp, err := httpClient.Do(directAuthReq)
	if err != nil {
		t.Fatalf("direct /oauth/authorize: %v", err)
	}
	_, _ = io.Copy(io.Discard, directAuthResp.Body)
	_ = directAuthResp.Body.Close()
	if directAuthResp.StatusCode == http.StatusFound && strings.Contains(directAuthResp.Header.Get("Location"), "code=") {
		t.Fatalf("expected direct /oauth/authorize without PAR to be rejected")
	}

	// 4. Live Browser WebCrypto DPoPClient <-> MVC OAuth2 PAR + PKCE + DPoP-Nonce + Resource Guard Conformance!
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
			var cookiePairs []string
			for _, ck := range userCookies {
				cookiePairs = append(cookiePairs, ck.Name+"="+ck.Value)
			}
			cookieHeader := strings.Join(cookiePairs, "; ")
			dpopModURL := "file://" + filepath.ToSlash(filepath.Join("..", "frontend", "auth", "dpop.js"))
			absMod, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "dpop.js"))
			dpopModURL = "file://" + filepath.ToSlash(absMod)

			nodeScript := fmt.Sprintf(`
import crypto from 'node:crypto';
import { DPoPClient } from %q;

const baseURL = %q;
const clientID = %q;
const cookieHeader = %q;

const client = new DPoPClient();
const clientJkt = await client.getThumbprint();
const verifier = crypto.randomBytes(32).toString('base64url');
const challenge = crypto.createHash('sha256').update(verifier).digest('base64url');

// Step A: Push Authorization Request (PAR) with DPoP proof (auto-retrying on DPoP-Nonce challenge if required)
async function postFormWithDPoP(endpoint, formObj) {
  let nonce = client.getNonce(endpoint);
  for (let attempt = 0; attempt < 2; attempt++) {
    const proof = await client.createProof({ method: 'POST', url: endpoint, nonce });
    const res = await fetch(endpoint, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        'DPoP': proof,
      },
      body: new URLSearchParams(formObj).toString(),
    });
    const respNonce = res.headers.get('dpop-nonce');
    if (respNonce) {
      client.setNonce(endpoint, respNonce);
      nonce = respNonce;
    }
    const body = await res.json();
    if ((res.status === 400 || res.status === 401) && body.error === 'use_dpop_nonce' && attempt === 0 && nonce) {
      continue;
    }
    return { status: res.status, body };
  }
}

const parRes = await postFormWithDPoP(baseURL + '/oauth/par', {
  client_id: clientID,
  response_type: 'code',
  redirect_uri: 'http://127.0.0.1:3000/cb',
  scope: 'openid profile email offline_access',
  state: 'st_mvc_fapi2',
  code_challenge: challenge,
  code_challenge_method: 'S256',
});
if (parRes.status !== 201 || !parRes.body.request_uri) {
  throw new Error('PAR failed: ' + JSON.stringify(parRes));
}

// Step B: Authorize single-use request_uri using authenticated user's session cookie
const authzURL = baseURL + '/oauth/authorize?client_id=' + encodeURIComponent(clientID) + '&request_uri=' + encodeURIComponent(parRes.body.request_uri);
const authzRes = await fetch(authzURL, { headers: { Cookie: cookieHeader }, redirect: 'manual' });
if (authzRes.status !== 302) {
  throw new Error('Authorize failed: status=' + authzRes.status);
}
const loc = new URL(authzRes.headers.get('location'));
const code = loc.searchParams.get('code');
if (!code) throw new Error('Missing code in redirect: ' + loc.toString());

// Single-use PAR replay must fail
const replayAuthz = await fetch(authzURL, { headers: { Cookie: cookieHeader }, redirect: 'manual' });
if (replayAuthz.status === 302 && (replayAuthz.headers.get('location') || '').includes('code=')) {
  throw new Error('Replayed PAR request_uri must not issue a second code');
}

// Step C: Exchange code at /oauth/token with DPoP proof
const tokRes = await postFormWithDPoP(baseURL + '/oauth/token', {
  grant_type: 'authorization_code',
  client_id: clientID,
  code,
  redirect_uri: 'http://127.0.0.1:3000/cb',
  code_verifier: verifier,
});
if (tokRes.status !== 200 || tokRes.body.token_type !== 'DPoP') {
  throw new Error('Token exchange failed: ' + JSON.stringify(tokRes));
}
const accessToken = tokRes.body.access_token;

// Step D: Bearer downgrade MUST fail on BOTH /oauth/userinfo AND MVC /api/fapi/me AND /api/fapi/strict-dpop!
for (const path of ['/oauth/userinfo', '/api/fapi/me', '/api/fapi/strict-dpop']) {
  const downRes = await fetch(baseURL + path, {
    headers: { Authorization: 'Bearer ' + accessToken },
  });
  if (downRes.status !== 401) {
    throw new Error('Expected 401 on Bearer downgrade to ' + path + ', got ' + downRes.status);
  }
}

// Step E: DPoPClient.fetch succeeds on /oauth/userinfo, /api/fapi/strict-dpop (auto-negotiating DPoP-Nonce!), and /api/fapi/me!
const uiRes = await client.fetch(baseURL + '/oauth/userinfo', { accessToken });
const uiJSON = await uiRes.json();
if (uiRes.status !== 200 || uiJSON.sub !== 'usr_fapi2_alice') {
  throw new Error('/oauth/userinfo failed: ' + uiRes.status + ' ' + JSON.stringify(uiJSON));
}

const strictRes = await client.fetch(baseURL + '/api/fapi/strict-dpop', { accessToken });
const strictJSON = await strictRes.json();
if (strictRes.status !== 200 || strictJSON.jkt !== clientJkt) {
  throw new Error('/api/fapi/strict-dpop failed: ' + strictRes.status + ' ' + JSON.stringify(strictJSON));
}

const meRes = await client.fetch(baseURL + '/api/fapi/me', { accessToken });
const meJSON = await meRes.json();
if (meRes.status !== 200 || meJSON.method !== 'dpop' || meJSON.account_id !== 'usr_fapi2_alice') {
  throw new Error('/api/fapi/me failed: ' + meRes.status + ' ' + JSON.stringify(meJSON));
}

console.log('MVC_FAPI2_WEBCRYPTO_OK jkt=' + clientJkt);
`, dpopModURL, ts.URL, regClient.ClientID, cookieHeader)

			cmd := exec.CommandContext(ctx, nodeBin, "--input-type=module", "-e", nodeScript)
			out, nErr := cmd.CombinedOutput()
			if nErr != nil {
				t.Fatalf("live Node WebCrypto DPoPClient <-> MVC FAPI 2.0 conformance failed: %v\n%s", nErr, string(out))
			}
			if !strings.Contains(string(out), "MVC_FAPI2_WEBCRYPTO_OK") {
				t.Fatalf("unexpected Node output: %s", string(out))
			}
		}
	}

	// 5. RFC 8628 Device Authorization Grant through MVC routes (/oauth/device_authorization -> /oauth/device/verify -> /oauth/token).
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "cli-device-app",
		Public:            true,
		AllowedGrantTypes: []string{auth.GrantTypeDeviceCode, auth.GrantTypeRefreshToken},
		AllowedScopes:     []string{"openid", "profile", "offline_access"},
	}); err != nil {
		t.Fatalf("RegisterClient cli-device-app: %v", err)
	}

	devForm := url.Values{
		"client_id": {"cli-device-app"},
		"scope":     {"openid profile offline_access"},
	}
	devResp, err := httpClient.PostForm(ts.URL+"/oauth/device_authorization", devForm)
	if err != nil {
		t.Fatalf("POST /oauth/device_authorization: %v", err)
	}
	var devAuth auth.DeviceAuthorizationResponse
	_ = json.NewDecoder(devResp.Body).Decode(&devAuth)
	_ = devResp.Body.Close()
	if devResp.StatusCode != http.StatusOK || devAuth.DeviceCode == "" || devAuth.UserCode == "" {
		t.Fatalf("unexpected device_authorization response: status=%d body=%+v", devResp.StatusCode, devAuth)
	}

	// Poll 1 -> authorization_pending; immediate Poll 2 -> slow_down!
	pollForm := url.Values{
		"grant_type":  {auth.GrantTypeDeviceCode},
		"client_id":   {"cli-device-app"},
		"device_code": {devAuth.DeviceCode},
	}
	p1Resp, _ := httpClient.PostForm(ts.URL+"/oauth/token", pollForm)
	var p1Body map[string]any
	_ = json.NewDecoder(p1Resp.Body).Decode(&p1Body)
	_ = p1Resp.Body.Close()
	if p1Resp.StatusCode != http.StatusBadRequest || p1Body["error"] != "authorization_pending" {
		t.Fatalf("expected authorization_pending on first device poll, got status=%d body=%v", p1Resp.StatusCode, p1Body)
	}

	p2Resp, _ := httpClient.PostForm(ts.URL+"/oauth/token", pollForm)
	var p2Body map[string]any
	_ = json.NewDecoder(p2Resp.Body).Decode(&p2Body)
	_ = p2Resp.Body.Close()
	if p2Resp.StatusCode != http.StatusBadRequest || p2Body["error"] != "slow_down" {
		t.Fatalf("expected slow_down on rapid second device poll, got status=%d body=%v", p2Resp.StatusCode, p2Body)
	}

	// Authenticated user approves user_code at POST /oauth/device/verify.
	verifyBody, _ := json.Marshal(map[string]string{
		"user_code": devAuth.UserCode,
		"action":    "approve",
	})
	verifyReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/device/verify", bytes.NewReader(verifyBody))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, verifyReq)
	for _, ck := range userCookies {
		verifyReq.AddCookie(ck)
	}
	verifyResp, err := httpClient.Do(verifyReq)
	if err != nil {
		t.Fatalf("POST /oauth/device/verify: %v", err)
	}
	_, _ = io.Copy(io.Discard, verifyResp.Body)
	_ = verifyResp.Body.Close()
	if verifyResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /oauth/device/verify, got %d", verifyResp.StatusCode)
	}
}

func TestIncrement3WorkflowB_RegulatedFinancialRailsAndSCRA(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-ledger-rails-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment3-ledger-master-secret-32b!!")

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

	// 1. Register CoA and capitalize operating cash ($100,000.00 = 10,000,000 cents).
	for _, sp := range []ledger.AccountSpec{
		{ID: "asset:cash", Name: "Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:cit", Name: "Cash in Transit", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:loans", Name: "Loans Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:accrued_int", Name: "Accrued Interest", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:fees", Name: "Fees Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "contra:unamort", Name: "Unamortized Fees", Type: ledger.AccountContraAsset, Currency: "USD"},
		{ID: "liab:escrow", Name: "Escrow & Refund Payable", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "equity:cap", Name: "Capital", Type: ledger.AccountEquity, Currency: "USD"},
		{ID: "rev:int", Name: "Interest Income", Type: ledger.AccountRevenue, Currency: "USD"},
		{ID: "rev:fees", Name: "Fee Income", Type: ledger.AccountRevenue, Currency: "USD"},
	} {
		if rec := postJSON("/api/ledger/accounts", sp); rec.Code != http.StatusCreated {
			t.Fatalf("register %s failed: %d %s", sp.ID, rec.Code, rec.Body.String())
		}
	}

	baseDate := time.Date(2025, time.June, 1, 0, 0, 0, 0, time.UTC)
	if rec := postJSON("/api/ledger/commit", ledger.Transaction{
		TxID:           "tx_cap_mvc_1",
		IdempotencyKey: "idem_cap_mvc_1",
		Description:    "Seed cash",
		Timestamp:      baseDate,
		Postings: []ledger.Posting{
			{AccountID: "asset:cash", Type: ledger.EntryDebit, AmountCents: 10_000_000, Currency: "USD"},
			{AccountID: "equity:cap", Type: ledger.EntryCredit, AmountCents: 10_000_000, Currency: "USD"},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("seed cash failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Validate Regulatory Usury & Anti-Pyramiding Late-Fee Guardrails (422 on predatory loan).
	policy := ledger.RegulatoryCapPolicy{
		JurisdictionCode:        "US-CA",
		Currency:                "USD",
		MaxNominalRateBps:       1800,
		MaxEffectiveRegZAPRBps:  2400,
		MaxLateFeeFlatMinor:     2_500,
		MinGracePeriodDays:      10,
		ForbidPyramidalLateFees: true,
	}
	badCapRec := postJSON("/api/ledger/loans/validate-caps", map[string]any{
		"policy": policy,
		"request": ledger.LoanRegulatoryRequest{
			Spec: ledger.FixedLoanSpec{
				LoanID:          "USURY-BAD-1",
				Currency:        "USD",
				PrincipalMinor:  1_000_000,
				AnnualRateBps:   3200,
				TermPeriods:     24,
				PeriodsPerYear:  12,
				OriginationDate: baseDate,
			},
			GracePeriodDays:             3,
			LateFeeFlatMinor:            5_000,
			AllowLateFeeOnUnpaidLateFee: true,
		},
	})
	if badCapRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on usury/pyramiding violation, got %d: %s", badCapRec.Code, badCapRec.Body.String())
	}

	// 3. Originate pre-service loan, bill/collect 5 months, and apply SCRA 50 U.S.C. § 3937 6.00% cap via MVC routes!
	accts := ledger.LoanLedgerAccounts{
		CashAccountID:              "asset:cash",
		LoanPrincipalAccountID:     "asset:loans",
		AccruedInterestAccountID:   "asset:accrued_int",
		FeeReceivableAccountID:     "asset:fees",
		UnamortizedFeeAccountID:    "contra:unamort",
		EscrowOverpaymentAccountID: "liab:escrow",
		InterestIncomeAccountID:    "rev:int",
		FeeIncomeAccountID:         "rev:fees",
	}
	origRec := postJSON("/api/ledger/loans/originate", map[string]any{
		"spec": ledger.FixedLoanSpec{
			LoanID:          "SCRA-MVC-001",
			Currency:        "USD",
			PrincipalMinor:  1_800_000, // $18,000.00
			AnnualRateBps:   1450,      // 14.50% pre-service rate
			TermPeriods:     36,
			PeriodsPerYear:  12,
			OriginationDate: baseDate,
		},
		"accounts": accts,
		"options": ledger.LoanOriginationOptions{
			PeriodicServiceFeeMinor: 1_000,
			DisbursementTxID:        "tx_scra_mvc_disb",
			PostedAt:                baseDate,
			RegulatoryPolicy:        &policy,
			GracePeriodDays:         15,
			LateFeeFlatMinor:        1_500,
		},
	})
	if origRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ledger/loans/originate failed: %d %s", origRec.Code, origRec.Body.String())
	}

	if bcRec := postJSON("/api/ledger/loans/bill-collect", map[string]any{
		"loan_id":      "SCRA-MVC-001",
		"through_date": time.Date(2025, time.November, 5, 0, 0, 0, 0, time.UTC),
		"tx_prefix":    "tx_mvc_p",
	}); bcRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/loans/bill-collect failed: %d %s", bcRec.Code, bcRec.Body.String())
	}

	scraRec := postJSON("/api/ledger/loans/scra", ledger.SCRAProtectionRequest{
		LoanID:                         "SCRA-MVC-001",
		ActiveDutyStartDate:            time.Date(2025, time.September, 1, 0, 0, 0, 0, time.UTC),
		AsOfDate:                       time.Date(2025, time.December, 1, 0, 0, 0, 0, time.UTC),
		InterestForgivenessAccountID:   "rev:int",
		BorrowerRefundPayableAccountID: "liab:escrow",
		ForgivenessTxID:                "tx_mvc_scra_forgive",
	})
	if scraRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/loans/scra failed: %d %s", scraRec.Code, scraRec.Body.String())
	}
	var scraRes ledger.SCRAProtectionResult
	_ = json.Unmarshal(scraRec.Body.Bytes(), &scraRes)
	if scraRes.CappedRateBps != 600 || scraRes.DeferredInterestMinor != 0 ||
		scraRes.TotalForgivenMinor <= 0 || scraRes.NewPeriodicPaymentMinor >= scraRes.PriorPeriodicPaymentMinor {
		t.Fatalf("unexpected SCRA result: %+v", scraRes)
	}

	// 4. Encode & Parse NACHA ACH + Generate ISO 20022 pain.001 + Reconcile ISO 20022 camt.053 & ACH R01 Return!
	nachaEncRec := postJSON("/api/ledger/settlement/nacha/encode", ledger.ACHFile{
		Header: ledger.ACHFileHeader{
			ImmediateDestination:     "021000021",
			ImmediateOrigin:          "122105155",
			FileCreationDate:         "260115",
			FileIDModifier:           "A",
			ImmediateDestinationName: "CHASE FEDACH",
			ImmediateOriginName:      "RAWGO MVC DESK",
		},
		Batches: []ledger.ACHBatch{{
			Header: ledger.ACHBatchHeader{
				ServiceClassCode:        225,
				CompanyName:             "RAWGO SERVICING",
				CompanyID:               "1943829104",
				StandardEntryClassCode:  "PPD",
				CompanyEntryDescription: "INSTALLMNT",
				EffectiveEntryDate:      "260115",
				ODFIRouting:             "122105155",
			},
			Entries: []ledger.ACHEntryDetail{{
				TransactionCode:  ledger.ACHCheckingDebit,
				RDFIRouting:      "021000021",
				DFIAccountNumber: "123456789",
				AmountMinor:      50_000,
				IndividualName:   "JANE DOE",
				TraceNumber:      "122105150000010",
			}},
		}},
	})
	if nachaEncRec.Code != http.StatusOK {
		t.Fatalf("NACHA encode failed: %d %s", nachaEncRec.Code, nachaEncRec.Body.String())
	}
	var nachaOut struct {
		NACHA string `json:"nacha"`
	}
	_ = json.Unmarshal(nachaEncRec.Body.Bytes(), &nachaOut)
	if nachaParseRec := postJSON("/api/ledger/settlement/nacha/parse", map[string]string{"nacha": nachaOut.NACHA}); nachaParseRec.Code != http.StatusOK {
		t.Fatalf("NACHA parse failed: %d %s", nachaParseRec.Code, nachaParseRec.Body.String())
	}

	painRec := postJSON("/api/ledger/settlement/iso20022/pain001", ledger.Pain001CreditInitiation{
		MessageID:           "PAIN-MVC-01",
		InitiatingPartyName: "RawGo Treasury",
		PaymentInfoID:       "PMT-MVC-01",
		DebtorName:          "RawGo Operating",
		DebtorIBAN:          "DE89370400440532013000",
		DebtorBIC:           "COBADEFFXXX",
		Transactions: []ledger.Pain001CreditTransferTx{{
			EndToEndID:   "E2E-MVC-500",
			Currency:     "USD",
			AmountMinor:  50_000,
			CreditorBIC:  "CHASUS33XXX",
			CreditorName: "Jane Doe",
			CreditorIBAN: "GB29NWBK60161331926819",
		}},
	})
	if painRec.Code != http.StatusOK || !strings.Contains(painRec.Body.String(), "pain.001.001.09") {
		t.Fatalf("pain.001 failed: %d %s", painRec.Code, painRec.Body.String())
	}

	openCash := app.Ledger.Engine.Balance("asset:cash")
	// Post 1 settled inbound collection ($500.00) and 1 R01 returned inbound collection ($300.00) into asset:cit.
	for _, it := range []struct {
		txID string
		amt  int64
	}{
		{"tx_cit_mvc_ok", 50_000},
		{"tx_cit_mvc_r01", 30_000},
	} {
		_ = postJSON("/api/ledger/commit", ledger.Transaction{
			TxID:           it.txID,
			IdempotencyKey: "idem_" + it.txID,
			Description:    "In-transit collection",
			Timestamp:      time.Date(2026, time.January, 15, 0, 0, 0, 0, time.UTC),
			Postings: []ledger.Posting{
				{AccountID: "asset:cit", Type: ledger.EntryDebit, AmountCents: it.amt, Currency: "USD"},
				{AccountID: "asset:loans", Type: ledger.EntryCredit, AmountCents: it.amt, Currency: "USD"},
			},
		})
	}
	closeCash := openCash + 50_000
	camtXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08">
  <BkToCstmrStmt>
    <GrpHdr><MsgId>CAMT-MVC-01</MsgId><CreDtTm>2026-01-15T23:59:00Z</CreDtTm></GrpHdr>
    <Stmt>
      <Id>STMT-MVC-01</Id><CreDtTm>2026-01-15T23:59:00Z</CreDtTm>
      <Acct><Id><IBAN>DE89370400440532013000</IBAN></Id><Ccy>USD</Ccy></Acct>
      <Bal><Tp><CdOrPrtry><Cd>OPBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">%d.%02d</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-01-15</Dt></Dt></Bal>
      <Bal><Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp><Amt Ccy="USD">%d.%02d</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>2026-01-15</Dt></Dt></Bal>
      <Ntry>
        <Amt Ccy="USD">500.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
        <BookgDt><Dt>2026-01-15</Dt></BookgDt><ValDt><Dt>2026-01-15</Dt></ValDt>
        <NtryDtls><TxDtls><Refs><EndToEndId>122105150000010</EndToEndId></Refs></TxDtls></NtryDtls>
      </Ntry>
    </Stmt>
  </BkToCstmrStmt>
</Document>`, openCash/100, openCash%100, closeCash/100, closeCash%100)

	reconRec := postJSON("/api/ledger/settlement/reconcile-run", map[string]any{
		"run_id":                  "RUN-MVC-01",
		"operating_cash_account":  "asset:cash",
		"cash_in_transit_account": "asset:cit",
		"fee_receivable_account":  "asset:fees",
		"fee_income_account":      "rev:fees",
		"nsf_fee_minor":           2_500,
		"statement_xml":           camtXML,
		"pending_items": []ledger.PendingSettlementItem{
			{
				ItemID:          "IT-OK",
				OriginatingTxID: "tx_cit_mvc_ok",
				TraceNumber:     "122105150000010",
				EndToEndID:      "122105150000010",
				Direction:       ledger.SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     50_000,
			},
			{
				ItemID:          "IT-R01",
				OriginatingTxID: "tx_cit_mvc_r01",
				TraceNumber:     "122105150000011",
				Direction:       ledger.SettlementInboundCollection,
				Currency:        "USD",
				AmountMinor:     30_000,
			},
		},
		"ach_returns": []ledger.ACHReturnNotice{
			{OriginalTraceNumber: "122105150000011", ReturnReasonCode: "R01", AmountMinor: 30_000},
		},
	})
	if reconRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/settlement/reconcile-run failed: %d %s", reconRec.Code, reconRec.Body.String())
	}
	var reconRep ledger.SettlementReconciliationReport
	_ = json.Unmarshal(reconRec.Body.Bytes(), &reconRep)
	if !reconRep.LedgerBalanced || !reconRep.ClosingCashMatchesStatement ||
		reconRep.MatchedCount != 1 || reconRep.ReturnedCount != 1 || reconRep.CashInTransitBalanceMinor != 0 {
		t.Fatalf("unexpected reconciliation report: %+v", reconRep)
	}
}

func TestIncrement3WorkflowC_SQLiteV050AnalyzeGeneratedAndHotBackup(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-sqlite-v050-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment3-sqlite-master-secret-32b!!")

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

	// 1. Verify /_rawgo/sqlite/status reports v0.5.0 capabilities.
	statusRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, statusRec, httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil))
	if statusRec.Code != http.StatusOK || !strings.Contains(statusRec.Body.String(), sqlite.Version) ||
		!strings.Contains(statusRec.Body.String(), `"analyze_stat1_supported":true`) {
		t.Fatalf("unexpected /_rawgo/sqlite/status: %d %s", statusRec.Code, statusRec.Body.String())
	}

	// 2. Open WAL database via app.SQLite, create table with STORED + VIRTUAL generated columns and competing indexes.
	sqlDB, err := app.SQLite.Open("treasury")
	if err != nil {
		t.Fatalf("SQLite.Open: %v", err)
	}
	var jMode string
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&jMode); err != nil {
		t.Fatalf("PRAGMA journal_mode=WAL: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE settlements (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			customer_code TEXT NOT NULL,
			gross_cents INTEGER NOT NULL,
			fee_cents INTEGER GENERATED ALWAYS AS (gross_cents / 100) STORED,
			net_cents INTEGER GENERATED ALWAYS AS (gross_cents - fee_cents) VIRTUAL
		);
		CREATE INDEX idx_settlements_status_low ON settlements(status);
		CREATE INDEX idx_settlements_customer_high ON settlements(customer_code);
		CREATE INDEX idx_settlements_net ON settlements(net_cents);
	`); err != nil {
		t.Fatalf("DDL with generated columns failed: %v", err)
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 1; i <= 200; i++ {
		st := "SETTLED"
		if i%2 == 0 {
			st = "PENDING"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settlements (id, status, customer_code, gross_cents) VALUES (?, ?, ?, ?)`,
			i, st, fmt.Sprintf("CUST-%04d", i), i*1000); err != nil {
			_ = tx.Rollback()
			t.Fatalf("INSERT: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 3. Run POST /api/sqlite/analyze and verify EXPLAIN QUERY PLAN chooses idx_settlements_customer_high over idx_settlements_status_low!
	anBody, _ := json.Marshal(map[string]string{"database": "treasury"})
	anReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/analyze", bytes.NewReader(anBody))
	anReq.Header.Set("Content-Type", "application/json")
	anRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, anRec, anReq)
	if anRec.Code != http.StatusOK || !strings.Contains(anRec.Body.String(), "idx_settlements_customer_high") {
		t.Fatalf("POST /api/sqlite/analyze failed: %d %s", anRec.Code, anRec.Body.String())
	}

	rows, err := sqlDB.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT id, net_cents FROM settlements WHERE status = 'SETTLED' AND customer_code = 'CUST-0042'`)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	var planDetails []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("Scan EQP: %v", err)
		}
		planDetails = append(planDetails, detail)
	}
	_ = rows.Close()
	joinedPlan := strings.Join(planDetails, " | ")
	if !strings.Contains(joinedPlan, "idx_settlements_customer_high") {
		t.Fatalf("expected post-ANALYZE planner to choose idx_settlements_customer_high, got %q", joinedPlan)
	}

	// 4. Run POST /api/sqlite/backup while WAL DB is live, then verify snapshot via sqlite.InspectFile and /usr/bin/sqlite3!
	bkBody, _ := json.Marshal(map[string]string{
		"database":    "treasury",
		"destination": "treasury_hot_backup.sqlite",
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
	if !bkOut.Report.IntegrityOK || bkOut.Report.Pages.FreelistPages != 0 {
		t.Fatalf("unexpected backup FileReport: %+v", bkOut.Report)
	}

	if bin, berr := exec.LookPath("sqlite3"); berr == nil {
		icOut, cerr := exec.Command(bin, bkOut.Destination, "PRAGMA integrity_check;").CombinedOutput()
		if cerr != nil || strings.TrimSpace(string(icOut)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check on hot backup failed: %v (%s)", cerr, string(icOut))
		}
		selOut, serr := exec.Command(bin, bkOut.Destination, "SELECT id, fee_cents, net_cents FROM settlements WHERE net_cents = 41580;").CombinedOutput()
		if serr != nil || strings.TrimSpace(string(selOut)) != "42|420|41580" {
			t.Fatalf("/usr/bin/sqlite3 SELECT generated columns on hot backup failed: %v (%q)", serr, string(selOut))
		}
	}
}

func TestIncrement3WorkflowD_UnifiedSubprocessPreemptiveSupervision(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-subprocess-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment3-subproc-master-secret-32b!")
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Register a managed SubprocessExecutionPool on app and verify zero OS processes exist before Start(ctx).
	poolCfg := rawunified.DefaultSubprocessPoolConfig(os.Args[0], "-test.run=^TestMVCSubprocessWorkerHelper$")
	poolCfg.Env = []string{"RAWGO_MVC_SUBPROCESS_HELPER=1"}
	poolCfg.MaxWorkers = 1
	poolCfg.PrewarmWorkers = 1
	poolCfg.MaxQueued = 1
	poolCfg.QueueTimeout = 40 * time.Millisecond
	poolCfg.TaskTimeout = 90 * time.Millisecond
	poolCfg.GracePeriod = 30 * time.Millisecond
	poolCfg.MaxPayloadBytes = 4096

	pool, err := app.NewSubprocessPool(poolCfg)
	if err != nil {
		t.Fatalf("app.NewSubprocessPool: %v", err)
	}
	if pool.LiveWorkers() != 0 {
		t.Fatalf("expected 0 live child worker processes before Start(ctx), got %d", pool.LiveWorkers())
	}

	app.Router.Post("/api/subproc/echo", pool.Handler("echo"))
	app.Router.Post("/api/subproc/spin", pool.Handler("infinite_spin"))

	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	baseURL := "http://" + app.UnifiedServer.Addr()
	httpClient := &http.Client{Timeout: 3 * time.Second}

	postSubproc := func(path, contentType string, body io.Reader) (*http.Response, error) {
		req, rErr := http.NewRequest(http.MethodPost, baseURL+path, body)
		if rErr != nil {
			return nil, rErr
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		requesttest.AddCSRF(t, app.CSRF, req)
		return httpClient.Do(req)
	}

	// 2. Warm worker echo round-trip + oversized payload 413 rejection.
	echoResp, err := postSubproc("/api/subproc/echo", "text/plain", strings.NewReader("hello-mvc"))
	if err != nil {
		t.Fatalf("POST /api/subproc/echo: %v", err)
	}
	echoBytes, _ := io.ReadAll(echoResp.Body)
	_ = echoResp.Body.Close()
	if echoResp.StatusCode != http.StatusOK || string(echoBytes) != "mvc-worker:hello-mvc" {
		t.Fatalf("unexpected echo response: status=%d body=%q", echoResp.StatusCode, string(echoBytes))
	}

	bigResp, err := postSubproc("/api/subproc/echo", "application/octet-stream", bytes.NewReader(bytes.Repeat([]byte("A"), 8192)))
	if err != nil {
		t.Fatalf("POST oversized /api/subproc/echo: %v", err)
	}
	_, _ = io.Copy(io.Discard, bigResp.Body)
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Request Entity Too Large, got %d", bigResp.StatusCode)
	}

	// Warm a second pooled HTTP connection so /healthz latency reflects server scheduling rather than cold TCP dial.
	if warmResp, wErr := httpClient.Get(baseURL + "/healthz"); wErr == nil && warmResp != nil {
		_, _ = io.Copy(io.Discard, warmResp.Body)
		_ = warmResp.Body.Close()
	}

	// 3. Dispatch non-cooperative infinite_spin while probing /healthz on the shared unified port!
	spinDone := make(chan struct {
		status int
		dur    time.Duration
		err    error
	}, 1)
	go func() {
		t0 := time.Now()
		resp, sErr := postSubproc("/api/subproc/spin", "text/plain", strings.NewReader("spin"))
		dur := time.Since(t0)
		code := 0
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			code = resp.StatusCode
		}
		spinDone <- struct {
			status int
			dur    time.Duration
			err    error
		}{status: code, dur: dur, err: sErr}
	}()

	var healthLatencies []time.Duration
	for i := 0; i < 20; i++ {
		t0 := time.Now()
		hResp, hErr := httpClient.Get(baseURL + "/healthz")
		dur := time.Since(t0)
		if hErr != nil {
			t.Fatalf("GET /healthz during subprocess spin failed: %v", hErr)
		}
		_, _ = io.Copy(io.Discard, hResp.Body)
		_ = hResp.Body.Close()
		if hResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /healthz status=%d", hResp.StatusCode)
		}
		healthLatencies = append(healthLatencies, dur)
		time.Sleep(5 * time.Millisecond)
	}

	spinOut := <-spinDone
	if spinOut.err != nil || spinOut.status != http.StatusGatewayTimeout || spinOut.dur > 600*time.Millisecond {
		t.Fatalf("expected preemptive 504 Gateway Timeout < 600ms, got status=%d dur=%v err=%v", spinOut.status, spinOut.dur, spinOut.err)
	}

	sort.Slice(healthLatencies, func(i, j int) bool { return healthLatencies[i] < healthLatencies[j] })
	p95 := healthLatencies[((len(healthLatencies)-1)*95)/100]
	if p95 > 50*time.Millisecond {
		t.Fatalf("expected /healthz p95 < 50ms during subprocess spin preemption, got %v", p95)
	}

	// 4. Verify automatic worker respawn serves subsequent requests AND /_rawgo/unified/subprocess-pools reports counters.
	recovResp, err := postSubproc("/api/subproc/echo", "text/plain", strings.NewReader("after-kill"))
	if err != nil {
		t.Fatalf("POST recovery /api/subproc/echo: %v", err)
	}
	recovBytes, _ := io.ReadAll(recovResp.Body)
	_ = recovResp.Body.Close()
	if recovResp.StatusCode != http.StatusOK || string(recovBytes) != "mvc-worker:after-kill" {
		t.Fatalf("unexpected recovery echo: status=%d body=%q", recovResp.StatusCode, string(recovBytes))
	}

	statusResp, err := httpClient.Get(baseURL + "/_rawgo/unified/subprocess-pools")
	if err != nil {
		t.Fatalf("GET /_rawgo/unified/subprocess-pools: %v", err)
	}
	statusBody, _ := io.ReadAll(statusResp.Body)
	_ = statusResp.Body.Close()
	if statusResp.StatusCode != http.StatusOK || !strings.Contains(string(statusBody), `"killed_workers":1`) {
		t.Fatalf("unexpected subprocess-pools status: %d %s", statusResp.StatusCode, string(statusBody))
	}

	// 5. Verify app.Shutdown(ctx) deterministically reaps all child worker OS processes (LiveWorkers == 0).
	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := app.Shutdown(shutCtx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	if got := pool.LiveWorkers(); got != 0 {
		t.Fatalf("expected 0 live child worker processes after app.Shutdown, got %d", got)
	}
}
