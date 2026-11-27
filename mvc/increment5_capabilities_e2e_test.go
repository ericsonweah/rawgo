package mvc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func signES256CompactJWSForTest(t *testing.T, priv *ecdsa.PrivateKey, header, payload map[string]any) string {
	t.Helper()
	hdrJSON, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal JWS header: %v", err)
	}
	payJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal JWS payload: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))
	rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	sig := make([]byte, 64)
	rBytes := rInt.Bytes()
	sBytes := sInt.Bytes()
	copy(sig[32-len(rBytes):32], rBytes)
	copy(sig[64-len(sBytes):64], sBytes)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func ecPublicJWKMap(pub *ecdsa.PublicKey, kid string) map[string]any {
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	xb := pub.X.Bytes()
	yb := pub.Y.Bytes()
	copy(xBytes[32-len(xb):], xb)
	copy(yBytes[32-len(yb):], yb)
	jwk := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xBytes),
		"y":   base64.RawURLEncoding.EncodeToString(yBytes),
		"use": "sig",
		"alg": "ES256",
	}
	if kid != "" {
		jwk["kid"] = kid
	}
	return jwk
}

func createDPoPProofForTest(t *testing.T, priv *ecdsa.PrivateKey, htm, htu, accessToken string) string {
	t.Helper()
	pubJWK := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   ecPublicJWKMap(&priv.PublicKey, "")["x"],
		"y":   ecPublicJWKMap(&priv.PublicKey, "")["y"],
	}
	var jtiBuf [16]byte
	_, _ = rand.Read(jtiBuf[:])
	claims := map[string]any{
		"htm": htm,
		"htu": htu,
		"iat": time.Now().UTC().Unix(),
		"jti": base64.RawURLEncoding.EncodeToString(jtiBuf[:]),
	}
	if accessToken != "" {
		sum := sha256.Sum256([]byte(accessToken))
		claims["ath"] = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	return signES256CompactJWSForTest(t, priv, map[string]any{
		"typ": "dpop+jwt",
		"alg": "ES256",
		"jwk": pubJWK,
	}, claims)
}

func TestIncrement5WorkflowA_JARAndRARWithDPoPAndFrontendESM(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var app *App
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-increment5-jar-rar-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment5-jar-rar-secret-32bytes!")
	cfg.Set("OAUTH_ISSUER", srv.URL)
	cfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")
	cfg.Set("OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT", "true")
	cfg.Set("OAUTH_ALLOWED_RAR_TYPES", "fx_pvp_settlement,payment_initiation")

	var err error
	app, err = New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "jar-rar-data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Seed FX dealer account.
	hash, err := app.Auth.Hasher().HashContext(ctx, "CorrectHorseBatteryStaple!99")
	if err != nil {
		t.Fatalf("HashContext: %v", err)
	}
	dealerAcct := &auth.Account{
		ID:            "dealer-fx-01",
		Email:         "dealer@treasury.rawgo.local",
		EmailVerified: true,
		DisplayName:   "Elena Vance",
		PasswordHash:  hash,
		Status:        auth.StatusActive,
		Roles:         []string{"fx_dealer"},
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	if err := app.Auth.Store().CreateAccount(ctx, dealerAcct); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	// Protected FX PvP execution endpoint requiring BOTH RFC 9449 DPoP AND RFC 9396 RAR domain predicate.
	app.Router.Post("/api/treasury/pvp-execute", func(w http.ResponseWriter, r *http.Request) {
		detail, ok := auth.AuthorizationDetailFromContext(r.Context())
		if !ok {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": "missing_rar_context"})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"detail_type": detail.Type,
			"fields":      detail.Fields,
		})
	}, app.RequireDPoP(auth.DPoPResourceOptions{}), app.RequireRARMatch(
		"fx_pvp_settlement",
		"settle",
		func(r *http.Request, detail auth.AuthorizationDetail) error {
			sellAmtRaw := strings.TrimSpace(r.Header.Get("X-FX-Sell-Minor"))
			var sellAmt int64
			if sellAmtRaw != "" {
				_, _ = fmt.Sscanf(sellAmtRaw, "%d", &sellAmt)
			}
			maxFloat, ok := detail.Fields["maxSellAmountMinor"].(float64)
			if !ok {
				if maxInt, okI := detail.Fields["maxSellAmountMinor"].(int64); okI {
					maxFloat = float64(maxInt)
					ok = true
				}
			}
			if !ok || sellAmt > int64(maxFloat) {
				return errors.New("deal sell amount exceeds RAR maxSellAmountMinor cap")
			}
			return nil
		},
	))

	jarKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(JAR): %v", err)
	}
	dpopKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(DPoP): %v", err)
	}

	redirectURI := "http://127.0.0.1:18080/fx/callback"
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                   "fx-dealer-terminal",
		Public:                     true,
		RedirectURIs:               []string{redirectURI},
		AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode, auth.GrantTypeRefreshToken},
		AllowedScopes:              []string{"openid", "fx:trade"},
		JWKS:                       []map[string]any{ecPublicJWKMap(&jarKey.PublicKey, "fx-jar-k1")},
		RequireSignedRequestObject: true,
		AuthorizationDetailsTypes:  []string{"fx_pvp_settlement"},
	}); err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}

	// 1. Unsigned PAR request MUST fail closed when OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT=true.
	unsignedForm := url.Values{
		"client_id":             {"fx-dealer-terminal"},
		"response_type":         {"code"},
		"redirect_uri":          {redirectURI},
		"code_challenge":        {auth.ComputePKCES256Challenge(strings.Repeat("v", 48))},
		"code_challenge_method": {"S256"},
	}
	unsignedResp, err := http.PostForm(srv.URL+"/oauth/par", unsignedForm)
	if err != nil {
		t.Fatalf("POST unsigned /oauth/par: %v", err)
	}
	_ = unsignedResp.Body.Close()
	if unsignedResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on unsigned /oauth/par under strict JAR, got %d", unsignedResp.StatusCode)
	}

	// 2. Valid signed ES256 JAR + RAR over /oauth/par -> IssueAuthorizationCode -> /oauth/token (DPoP) -> RequireRARMatch.
	verifier := "fx-pvp-pkce-verifier-0123456789abcdef0123456789abcdef"
	challenge := auth.ComputePKCES256Challenge(verifier)
	now := time.Now().UTC()
	rarDetails := []map[string]any{
		{
			"type":               "fx_pvp_settlement",
			"actions":            []string{"quote", "settle"},
			"locations":          []string{srv.URL + "/api/treasury", srv.URL + "/api/quotes"},
			"sellCurrency":       "EUR",
			"buyCurrency":        "USD",
			"maxSellAmountMinor": 250_000_00,
			"counterpartyBIC":    "DEUTDEFFXXX",
		},
	}
	jarJWT := signES256CompactJWSForTest(t, jarKey, map[string]any{
		"typ": "oauth-authz-req+jwt",
		"alg": "ES256",
		"kid": "fx-jar-k1",
	}, map[string]any{
		"iss":                   "fx-dealer-terminal",
		"aud":                   srv.URL,
		"client_id":             "fx-dealer-terminal",
		"response_type":         "code",
		"redirect_uri":          redirectURI,
		"scope":                 "openid fx:trade",
		"state":                 "st-fx-01",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"authorization_details": rarDetails,
		"iat":                   now.Unix(),
		"nbf":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"jti":                   "jar-jti-fx-001",
	})

	parReq, err := http.NewRequest(http.MethodPost, srv.URL+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"fx-dealer-terminal"},
		"request":   {jarJWT},
	}.Encode()))
	if err != nil {
		t.Fatalf("NewRequest PAR: %v", err)
	}
	parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopKey, "POST", srv.URL+"/oauth/par", ""))
	parResp, err := http.DefaultClient.Do(parReq)
	if err != nil {
		t.Fatalf("Do PAR: %v", err)
	}
	parBody, _ := io.ReadAll(parResp.Body)
	_ = parResp.Body.Close()
	if parResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from signed JAR PAR, got %d (%s)", parResp.StatusCode, string(parBody))
	}
	var parJSON struct {
		RequestURI string `json:"request_uri"`
	}
	if err := json.Unmarshal(parBody, &parJSON); err != nil || parJSON.RequestURI == "" {
		t.Fatalf("invalid PAR response JSON: %v (%s)", err, string(parBody))
	}

	// Authorize via GET /oauth/authorize?client_id=...&request_uri=... with authenticated Principal.
	authzURL := fmt.Sprintf("%s/oauth/authorize?client_id=fx-dealer-terminal&request_uri=%s",
		srv.URL, url.QueryEscape(parJSON.RequestURI))
	authzReq := httptest.NewRequest(http.MethodGet, authzURL, nil)
	authzReq = authzReq.WithContext(auth.WithPrincipal(authzReq.Context(), &auth.Principal{
		AccountID:       dealerAcct.ID,
		Email:           dealerAcct.Email,
		Roles:           dealerAcct.Roles,
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: time.Now().UTC(),
	}))
	authzRec := httptest.NewRecorder()
	app.OAuth2Server.AuthorizeHandler().ServeHTTP(authzRec, authzReq)
	if authzRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect from /oauth/authorize, got %d (%s)", authzRec.Code, authzRec.Body.String())
	}
	locURL, err := url.Parse(authzRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect Location: %v", err)
	}
	code := locURL.Query().Get("code")
	if code == "" {
		t.Fatalf("missing authorization code in redirect %q", authzRec.Header().Get("Location"))
	}

	// Exchange code at /oauth/token with narrowed RAR maxSellAmountMinor = 250_000_00.
	narrowedRARJSON := `[{"type":"fx_pvp_settlement","actions":["settle"],"locations":["` + srv.URL + `/api/treasury"],"sellCurrency":"EUR","buyCurrency":"USD","maxSellAmountMinor":25000000,"counterpartyBIC":"DEUTDEFFXXX"}]`
	tokReq, err := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":            {auth.GrantTypeAuthorizationCode},
		"client_id":             {"fx-dealer-terminal"},
		"code":                  {code},
		"redirect_uri":          {redirectURI},
		"code_verifier":         {verifier},
		"authorization_details": {narrowedRARJSON},
	}.Encode()))
	if err != nil {
		t.Fatalf("NewRequest token: %v", err)
	}
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopKey, "POST", srv.URL+"/oauth/token", ""))
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil {
		t.Fatalf("Do token: %v", err)
	}
	tokBody, _ := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /oauth/token, got %d (%s)", tokResp.StatusCode, string(tokBody))
	}
	var tokOut struct {
		AccessToken          string                     `json:"access_token"`
		TokenType            string                     `json:"token_type"`
		AuthorizationDetails []auth.AuthorizationDetail `json:"authorization_details"`
	}
	if err := json.Unmarshal(tokBody, &tokOut); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if !strings.EqualFold(tokOut.TokenType, "DPoP") || len(tokOut.AuthorizationDetails) != 1 {
		t.Fatalf("expected DPoP token with 1 narrowed RAR detail, got %+v", tokOut)
	}

	// Execute PvP within narrowed RAR cap (200,000.00 EUR <= 250,000.00 EUR) -> 200 OK.
	execURL := srv.URL + "/api/treasury/pvp-execute"
	okReq, _ := http.NewRequest(http.MethodPost, execURL, strings.NewReader(`{}`))
	okReq.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	okReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopKey, "POST", execURL, tokOut.AccessToken))
	okReq.Header.Set("X-FX-Sell-Minor", "20000000")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("Do pvp-execute (within cap): %v", err)
	}
	okBody, _ := io.ReadAll(okResp.Body)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK within RAR cap, got %d (%s)", okResp.StatusCode, string(okBody))
	}

	// Execute PvP exceeding narrowed RAR cap (300,000.00 EUR > 250,000.00 EUR) -> 403 Forbidden.
	overReq, _ := http.NewRequest(http.MethodPost, execURL, strings.NewReader(`{}`))
	overReq.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	overReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopKey, "POST", execURL, tokOut.AccessToken))
	overReq.Header.Set("X-FX-Sell-Minor", "30000000")
	overResp, err := http.DefaultClient.Do(overReq)
	if err != nil {
		t.Fatalf("Do pvp-execute (over cap): %v", err)
	}
	_ = overResp.Body.Close()
	if overResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when exceeding RAR maxSellAmountMinor cap, got %d", overResp.StatusCode)
	}

	// 3. Supplemental Node ESM conformance (@rawgo/frontend@1.5.0 JARClient + RARBuilder + DPoPClient).
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
			frontendAuthIdx, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "index.js"))
			app.Router.Post("/api/test/register-esm-jar-client", func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					ClientID string           `json:"client_id"`
					JWKS     []map[string]any `json:"jwks"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				regErr := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
					ClientID:                   body.ClientID,
					Public:                     true,
					RedirectURIs:               []string{redirectURI},
					AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode},
					AllowedScopes:              []string{"openid", "fx:trade"},
					JWKS:                       body.JWKS,
					RequireSignedRequestObject: true,
					AuthorizationDetailsTypes:  []string{"fx_pvp_settlement"},
				})
				if regErr != nil {
					_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": regErr.Error()})
					return
				}
				_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
			})

			scriptPath := filepath.Join(tmpDir, "esm_jar_rar_conformance.mjs")
			scriptSrc := requesttest.NodeCSRFSetup + fmt.Sprintf(`
import { JARClient, RARBuilder, DPoPClient, bytesToBase64URL } from %q;

const baseURL = %q;
await installCSRFTransport(baseURL);
const redirectURI = %q;
const clientId = 'fx-esm-browser-client';

const jar = new JARClient({ clientId, audience: baseURL });
const dpop = new DPoPClient();
const jwks = await jar.getPublicJWKS();

const regRes = await fetch(baseURL + '/api/test/register-esm-jar-client', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
  body: JSON.stringify({ client_id: clientId, jwks: jwks.keys }),
});
if (!regRes.ok) throw new Error('register failed: ' + regRes.status);

const verifier = 'esm-pkce-verifier-0123456789abcdef0123456789abcdef';
const challenge = bytesToBase64URL(new Uint8Array(await globalThis.crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier))));
const rar = new RARBuilder().add({
  type: 'fx_pvp_settlement',
  actions: ['quote', 'settle'],
  locations: [baseURL + '/api/treasury'],
  sellCurrency: 'GBP',
  buyCurrency: 'USD',
  maxSellAmountMinor: 10000000,
  counterpartyBIC: 'BARCGB22XXX',
});

const parOut = await jar.pushAuthorizationRequest(
  baseURL + '/oauth/par',
  {
    response_type: 'code',
    redirect_uri: redirectURI,
    scope: 'openid fx:trade',
    code_challenge: challenge,
    code_challenge_method: 'S256',
    authorization_details: rar,
  },
  { dpopClient: dpop },
);
if (!parOut.requestUri.startsWith('urn:ietf:params:oauth:request_uri:')) {
  throw new Error('unexpected requestUri: ' + parOut.requestUri);
}
console.log('ESM_JAR_RAR_PAR_OK:' + parOut.requestUri);
`, frontendAuthIdx, srv.URL, redirectURI)
			if err := os.WriteFile(scriptPath, []byte(scriptSrc), 0o600); err != nil {
				t.Fatalf("write ESM script: %v", err)
			}
			out, runErr := exec.CommandContext(ctx, nodeBin, scriptPath).CombinedOutput()
			if runErr != nil || !strings.Contains(string(out), "ESM_JAR_RAR_PAR_OK:") {
				t.Fatalf("Node ESM JAR+RAR+DPoP conformance failed: err=%v out=%s", runErr, string(out))
			}
		}
	}
}

func TestIncrement5WorkflowB_MultiCurrencyFXTreasuryPvPAndPacs009(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-increment5-fx-pvp-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment5-fx-pvp-secret-32bytes!!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	postJSON := func(path string, payload any, wantStatus int) []byte {
		t.Helper()
		raw, _ := json.Marshal(payload)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("POST %s status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, string(body))
		}
		return body
	}

	now := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)

	// 1. Register 4-currency G10 FX Treasury Desk (USD, EUR, GBP, JPY 0-decimal).
	postJSON("/api/ledger/fx-treasury", map[string]any{
		"name": "g10",
		"config": ledger.FXTreasuryConfig{
			DeskID:              "FX-G10-MVC",
			ReportingCurrency:   "USD",
			SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY"},
			InstitutionBIC:      "RAWGUS33XXX",
			InstitutionName:     "RawGo Global Treasury NA",
		},
	}, http.StatusCreated)

	// 2. Fund Nostro reserves across USD, EUR, GBP, and JPY.
	for _, f := range []struct {
		ccy string
		amt int64
	}{
		{"USD", 10_000_000_00},
		{"EUR", 8_000_000_00},
		{"GBP", 5_000_000_00},
		{"JPY", 1_500_000_000},
	} {
		postJSON("/api/ledger/fx-treasury/nostro/fund", map[string]any{
			"desk":         "g10",
			"currency":     f.ccy,
			"amount_minor": f.amt,
			"ref":          "FUND-" + f.ccy,
			"at":           now,
		}, http.StatusOK)
	}

	// 3. Issue EUR/USD and USD/JPY single-use institutional quotes.
	postJSON("/api/ledger/fx-treasury/quotes", map[string]any{
		"desk": "g10",
		"quote": ledger.FXQuote{
			QuoteID:       "QT-EURUSD-001",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_500_000, // 1.0850
			MidScaled:     108_520_000,
			AskScaled:     108_540_000,
			SpreadBps:     4,
			IssuedAt:      now,
			ExpiresAt:     now.Add(5 * time.Minute),
		},
	}, http.StatusCreated)

	postJSON("/api/ledger/fx-treasury/quotes", map[string]any{
		"desk": "g10",
		"quote": ledger.FXQuote{
			QuoteID:       "QT-USDJPY-001",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     154_250_000_00, // 154.25000000 JPY per USD
			MidScaled:     154_260_000_00,
			AskScaled:     154_270_000_00,
			SpreadBps:     2,
			IssuedAt:      now,
			ExpiresAt:     now.Add(5 * time.Minute),
		},
	}, http.StatusCreated)

	// 4. Execute atomic CLS-style PvP on EUR/USD (Sell 1,000,000.00 EUR -> Buy 1,085,000.00 USD) and verify pacs.009 XML.
	settleBody := postJSON("/api/ledger/fx-treasury/pvp/settle", map[string]any{
		"desk": "g10",
		"settlement": ledger.PvPSettlementRequest{
			SettlementID:        "PVP-EURUSD-001",
			UETR:                "97ed4827-7b6f-4491-a06f-b548d5a7512d",
			QuoteID:             "QT-EURUSD-001",
			SellCurrency:        "EUR",
			SellAmountMinor:     1_000_000_00,
			BuyCurrency:         "USD",
			ExpectedBuyMinMinor: 1_084_000_00,
			CounterpartyBIC:     "DEUTDEFFXXX",
			CounterpartyName:    "Deutsche Bank AG Frankfurt",
			SettledAt:           now.Add(10 * time.Second),
		},
	}, http.StatusOK)

	var settleResp struct {
		Result          ledger.PvPSettlementResult `json:"result"`
		OutboundPacs009 string                     `json:"outbound_pacs009_xml"`
		InboundPacs009  string                     `json:"inbound_pacs009_xml"`
		Snapshot        ledger.FXTreasurySnapshot  `json:"snapshot"`
	}
	if err := json.Unmarshal(settleBody, &settleResp); err != nil {
		t.Fatalf("unmarshal PvP settle response: %v", err)
	}
	if settleResp.Result.Status != ledger.PvPStatusSettled || settleResp.Result.BuyAmountMinor != 1_085_000_00 || settleResp.Result.HerstattExposureMinor != 0 {
		t.Fatalf("unexpected PvP settlement result: %+v", settleResp.Result)
	}
	if !settleResp.Snapshot.AllTrialBalancesOK {
		t.Fatalf("expected AllTrialBalancesOK=true, got %+v", settleResp.Snapshot)
	}

	// Verify ISO 20022 pacs.009.001.08 parse endpoint round-trips outbound XML cleanly.
	parseBody := postJSON("/api/ledger/settlement/iso20022/pacs009?mode=parse", map[string]any{
		"xml": settleResp.OutboundPacs009,
	}, http.StatusOK)
	if !strings.Contains(string(parseBody), "97ed4827-7b6f-4491-a06f-b548d5a7512d") {
		t.Fatalf("pacs.009 parse failed: body=%s", string(parseBody))
	}

	// 5. Simulate counterparty liquidity failure on USD/JPY and verify ZERO Herstatt exposure & unchanged Nostro balances.
	abortBody := postJSON("/api/ledger/fx-treasury/pvp/settle", map[string]any{
		"desk": "g10",
		"settlement": ledger.PvPSettlementRequest{
			SettlementID:           "PVP-USDJPY-ABORT-01",
			UETR:                   "4b1e7802-6c19-4f42-9c3c-2f8d489c3b11",
			QuoteID:                "QT-USDJPY-001",
			SellCurrency:           "USD",
			SellAmountMinor:        2_000_000_00,
			BuyCurrency:            "JPY",
			ExpectedBuyMinMinor:    300_000_000,
			CounterpartyBIC:        "BOTKJPJTXXX",
			CounterpartyName:       "MUFG Bank Tokyo",
			CounterpartyFailReason: "CLS_PAY_IN_SHORTFALL_BOJ",
			SettledAt:              now.Add(20 * time.Second),
		},
	}, http.StatusOK)

	var abortResp struct {
		Result   ledger.PvPSettlementResult `json:"result"`
		Snapshot ledger.FXTreasurySnapshot  `json:"snapshot"`
	}
	if err := json.Unmarshal(abortBody, &abortResp); err != nil {
		t.Fatalf("unmarshal PvP abort response: %v", err)
	}
	if abortResp.Result.Status != ledger.PvPStatusAborted || abortResp.Result.HerstattExposureMinor != 0 {
		t.Fatalf("expected ABORTED PvP with 0 Herstatt exposure, got %+v", abortResp.Result)
	}
	if abortResp.Snapshot.Balances["USD"].NostroPvPHoldMinor != 0 || abortResp.Snapshot.Balances["USD"].NostroReserveMinor != 11_085_000_00 {
		t.Fatalf("expected zero leaked PvP hold and intact USD Nostro after abort, got %+v", abortResp.Snapshot.Balances["USD"])
	}

	// 6. Mark-to-market revaluation in USD reporting currency.
	revalBody := postJSON("/api/ledger/fx-treasury/revalue", map[string]any{
		"desk": "g10",
		"rates_to_reporting": map[string]int64{
			"USD": ledger.FXRateScale,
			"EUR": 109_200_000, // EUR appreciated from 1.0850 -> 1.0920
			"GBP": 127_500_000,
			"JPY": 650_000, // 0.00650000 USD per JPY
		},
		"at": now.Add(1 * time.Minute),
	}, http.StatusOK)
	if !strings.Contains(string(revalBody), `"reporting_currency":"USD"`) {
		t.Fatalf("unexpected revaluation response: %s", string(revalBody))
	}
}

func TestIncrement5WorkflowC_SQLiteV070JoinPlannerHintsGroupsAndScheduledHotBackup(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-increment5-sqlite-v070")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment5-sqlite-secret-32bytes!!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "app-data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify /_rawgo/sqlite/status reports v0.7.0 and all three v0.7.0 feature flags.
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/sqlite/status: %d (%s)", rec.Code, rec.Body.String())
	}
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st["primitive_version"] != sqlite.Version || st["cost_based_join_reordering_supported"] != true || st["index_hints_supported"] != true || st["window_groups_supported"] != true {
		t.Fatalf("unexpected sqlite status payload: %+v", st)
	}

	// 2. Exercise ANALYZE cost-based join reordering, INDEXED BY, and GROUPS window frames via app.SQLite.
	dbPath := filepath.Join(tmpDir, "treasury_analytics.sqlite")
	eng, err := app.SQLite.OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("app.SQLite.Engine: %v", err)
	}
	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE audit_events (
			id INTEGER PRIMARY KEY,
			deal_id INTEGER NOT NULL,
			note TEXT NOT NULL
		);
		CREATE INDEX idx_audit_deal ON audit_events(deal_id);
		CREATE TABLE deals (
			id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			tier_group INTEGER NOT NULL,
			pnl_bps INTEGER NOT NULL
		);
		CREATE INDEX idx_deals_corridor ON deals(corridor);
	`); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	for i := 1; i <= 120; i++ {
		corridor := "USDJPY"
		if i == 77 {
			corridor = "CHFUSD"
		} else if i <= 4 {
			corridor = "EURUSD"
		}
		if _, err := eng.Exec(ctx, `INSERT INTO deals (id, corridor, tier_group, pnl_bps) VALUES (?, ?, ?, ?)`, i, corridor, (i%3)*10, i*5); err != nil {
			t.Fatalf("insert deal %d: %v", i, err)
		}
		if _, err := eng.Exec(ctx, `INSERT INTO audit_events (id, deal_id, note) VALUES (?, ?, ?)`, i, i, fmt.Sprintf("evt-%d", i)); err != nil {
			t.Fatalf("insert audit %d: %v", i, err)
		}
	}
	if _, err := eng.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	// Even though audit_events is listed FIRST in FROM, deals has the selective corridor = 'CHFUSD' filter;
	// cost-based join reordering probes deals via idx_deals_corridor first, then probes idx_audit_deal!
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT a.note, d.pnl_bps
		FROM audit_events a
		INNER JOIN deals d ON d.id = a.deal_id
		WHERE d.corridor = 'CHFUSD'
	`)
	if err != nil || len(eqp.Rows) < 2 {
		t.Fatalf("EXPLAIN QUERY PLAN join: err=%v rows=%v", err, eqp)
	}
	firstDetail := eqp.Rows[0][3].AsString()
	if !strings.Contains(firstDetail, "deals") || !strings.Contains(firstDetail, "idx_deals_corridor") {
		t.Fatalf("expected cost-based join optimizer to drive from selective deals(idx_deals_corridor) first, got EQP=%v", eqp.Rows)
	}

	// Explicit CROSS JOIN pins lexical order (audit_events first).
	pinnedEQP, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT a.note, d.pnl_bps
		FROM audit_events a
		CROSS JOIN deals d ON d.id = a.deal_id
		WHERE d.corridor = 'CHFUSD'
	`)
	if err != nil || len(pinnedEQP.Rows) < 2 {
		t.Fatalf("EXPLAIN QUERY PLAN CROSS JOIN: err=%v", err)
	}
	if !strings.Contains(pinnedEQP.Rows[0][3].AsString(), "audit_events") {
		t.Fatalf("expected CROSS JOIN to pin lexical table order (audit_events first), got %v", pinnedEQP.Rows)
	}

	// GROUPS window frame over peer groups.
	grpQR, err := eng.Query(ctx, `
		SELECT corridor, SUM(pnl_bps) OVER (
			ORDER BY tier_group
			GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING
			EXCLUDE TIES
		)
		FROM deals
		WHERE id <= 4
		ORDER BY id
	`)
	if err != nil || len(grpQR.Rows) != 4 {
		t.Fatalf("GROUPS window query failed: err=%v rows=%v", err, grpQR)
	}

	// 3. Scheduled online hot backup + deterministic snapshot retention pruning.
	backupDir := filepath.Join(tmpDir, "hot-backups")
	stopBackup, err := app.SQLite.StartScheduledHotBackup(ctx, dbPath, backupDir, 25*time.Millisecond, 2)
	if err != nil {
		t.Fatalf("StartScheduledHotBackup: %v", err)
	}
	time.Sleep(90 * time.Millisecond)
	stopBackup()

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("ReadDir(backupDir): %v", err)
	}
	var snaps []string
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".sqlite") {
			snaps = append(snaps, filepath.Join(backupDir, ent.Name()))
		}
	}
	if len(snaps) == 0 || len(snaps) > 2 {
		t.Fatalf("expected 1..2 retained hot-backup snapshots (keepLast=2), got %d (%v)", len(snaps), snaps)
	}
	rep, err := sqlite.InspectFile(snaps[0])
	if err != nil || !rep.IntegrityOK || rep.Pages.FreelistPages != 0 {
		t.Fatalf("hot-backup snapshot failed InspectFile: rep=%+v err=%v", rep, err)
	}
}

func TestIncrement5WorkflowD_UnifiedAdaptiveConcurrencyCgroupFallbackAndOpsBundle(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// Generate initial + rotated server TLS certificates to prove DynamicCertRotator integration.
	writeCertPair := func(cn string) (string, string) {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		now := time.Now().UTC()
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(now.UnixNano()),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    now.Add(-5 * time.Minute),
			NotAfter:     now.Add(2 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatalf("CreateCertificate: %v", err)
		}
		pkDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			t.Fatalf("MarshalECPrivateKey: %v", err)
		}
		certFile := filepath.Join(tmpDir, cn+".crt")
		keyFile := filepath.Join(tmpDir, cn+".key")
		_ = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
		_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: pkDER}), 0o600)
		return certFile, keyFile
	}

	cert1, key1 := writeCertPair("mvc-tls-gen1")
	cert2, key2 := writeCertPair("mvc-tls-gen2")

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-increment5-unified-deploy-e2e")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-increment5-unified-deploy-32bytes!")
	cfg.Set("TLS_CERT_FILE", cert1)
	cfg.Set("TLS_KEY_FILE", key1)

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify DynamicCertRotator loaded gen1 and hot-rotates to gen2 without dropping listeners.
	snap1 := app.Deploy.CertRotator.Snapshot()
	if snap1.RotationCount != 1 || snap1.SubjectCN != "mvc-tls-gen1" {
		t.Fatalf("expected initial DynamicCertRotator SubjectCN=mvc-tls-gen1, got %+v", snap1)
	}
	snap2, err := app.Deploy.CertRotator.ReloadFromFiles(cert2, key2, "")
	if err != nil || snap2.RotationCount != 2 || snap2.SubjectCN != "mvc-tls-gen2" || snap2.LeafThumbprintSHA256 == snap1.LeafThumbprintSHA256 {
		t.Fatalf("expected hot-rotated gen2 certificate, got snap=%+v err=%v", snap2, err)
	}

	// 2. Verify AdaptiveConcurrencyMiddleware (AlgorithmVegas) evolves RTT limits and registers telemetry on app.
	limiter := rawunified.NewAdaptiveConcurrencyLimiter(rawunified.AdaptiveConcurrencyConfig{
		Algorithm:    rawunified.AlgorithmVegas,
		InitialLimit: 6,
		MinLimit:     2,
		MaxLimit:     32,
		Smoothing:    0.5,
	})
	app.Router.Get("/api/adaptive-ping", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1 * time.Millisecond)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"pong": true})
	}, app.AdaptiveConcurrencyMiddleware("fx_quote_gate", limiter))

	for i := 0; i < 8; i++ {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, "/api/adaptive-ping", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("adaptive-ping[%d]: status=%d", i, rec.Code)
		}
	}
	limSnaps := app.AdaptiveLimitersSnapshot()
	if limSnaps["fx_quote_gate"].Admitted != 8 || limSnaps["fx_quote_gate"].CurrentLimit < 2 {
		t.Fatalf("expected Vegas adaptive limiter to admit 8 fast requests, got %+v", limSnaps["fx_quote_gate"])
	}

	// 3. Verify POST /api/deploy/ops-bundle synthesizes an Ed25519-signed bundle and detects tampering.
	bundleOut := filepath.Join(tmpDir, "signed-ops-bundle")
	reqPayload, _ := json.Marshal(map[string]any{
		"output_dir":     bundleOut,
		"sign_ephemeral": true,
		"spec": deploy.ProductionBundleSpec{
			ServiceName:        "rawgo-fx-gateway",
			Description:        "RawGo FX Gateway Production Service",
			BinaryPath:         "/opt/rawgo/fx/bin/fx-gateway",
			WorkingDir:         "/opt/rawgo/fx",
			DataDir:            "/var/lib/rawgo-fx",
			BackupDir:          "/var/backups/rawgo-fx",
			ListenAddr:         "127.0.0.1:8443",
			ServiceUser:        "rawgo",
			ServiceGroup:       "rawgo",
			MemoryMaxMB:        1024,
			CPUQuotaPercent:    200,
			MaxOpenFiles:       65536,
			EnableMTLS:         true,
			OTLPEndpoint:       "https://127.0.0.1:4318",
			BackupCronSchedule: "*-*-* *:00/15:00",
			BackupKeepLast:     24,
		},
	})
	rec := httptest.NewRecorder()
	opsReq := httptest.NewRequest(http.MethodPost, "/api/deploy/ops-bundle", bytes.NewReader(reqPayload))
	opsReq.Header.Set("Content-Type", "application/json")
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, opsReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/deploy/ops-bundle: %d (%s)", rec.Code, rec.Body.String())
	}
	var bundleResp struct {
		PublicKeyHex string                        `json:"public_key_hex"`
		Bundle       deploy.ProductionBundleResult `json:"bundle"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bundleResp); err != nil {
		t.Fatalf("unmarshal ops-bundle response: %v", err)
	}
	pubBytes, err := hex.DecodeString(bundleResp.PublicKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("invalid public_key_hex: %q (%v)", bundleResp.PublicKeyHex, err)
	}
	if err := deploy.VerifyProductionBundle(bundleOut, ed25519.PublicKey(pubBytes)); err != nil {
		t.Fatalf("VerifyProductionBundle failed: %v", err)
	}

	// Tamper with systemd unit and verify signature check fails closed.
	if err := os.WriteFile(bundleResp.Bundle.SystemdUnitPath, []byte("[Unit]\nDescription=Tampered\n"), 0o644); err != nil {
		t.Fatalf("tamper unit: %v", err)
	}
	if err := deploy.VerifyProductionBundle(bundleOut, ed25519.PublicKey(pubBytes)); err == nil {
		t.Fatalf("expected VerifyProductionBundle to fail closed after file tampering")
	}
}
