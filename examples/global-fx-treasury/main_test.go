package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/global-fx-treasury/standalone"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func signES256CompactJWS(t testing.TB, priv *ecdsa.PrivateKey, header, payload map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(header)
	payJSON, _ := json.Marshal(payload)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))
	rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	sig := make([]byte, 64)
	rb := rInt.Bytes()
	sb := sInt.Bytes()
	copy(sig[32-len(rb):32], rb)
	copy(sig[64-len(sb):64], sb)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func ecJWK(pub *ecdsa.PublicKey, kid string) map[string]any {
	xb := make([]byte, 32)
	yb := make([]byte, 32)
	rx := pub.X.Bytes()
	ry := pub.Y.Bytes()
	copy(xb[32-len(rx):], rx)
	copy(yb[32-len(ry):], ry)
	out := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xb),
		"y":   base64.RawURLEncoding.EncodeToString(yb),
		"use": "sig",
		"alg": "ES256",
	}
	if kid != "" {
		out["kid"] = kid
	}
	return out
}

func makeDPoPProof(t testing.TB, priv *ecdsa.PrivateKey, htm, htu, accessToken string) string {
	t.Helper()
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
	jwk := ecJWK(&priv.PublicKey, "")
	delete(jwk, "use")
	delete(jwk, "alg")
	return signES256CompactJWS(t, priv, map[string]any{
		"typ": "dpop+jwt",
		"alg": "ES256",
		"jwk": jwk,
	}, claims)
}

func TestGlobalFXTreasuryDemoStandaloneMVCParityAndMultiprotocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	var buf bytes.Buffer
	if err := runDemo(ctx, &buf); err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"=== RawGo Global FX Treasury & CLS Atomic PvP Showcase ===",
		"HTTP + WS + FXTK TCP + FXUDP",
		"CLS Atomic PvP Clearing      : Settled=3 | Guardrailed Abort=1 | Herstatt Exposure=0 | TrialBalances=true",
		"Multilateral Netting & CSA   :",
		"BCBS-IOSCO UMR & Recalls     :",
		"Basel III SA-CCR/CVA & Sweep :",
		"Basel III MAR21 FRTB & Return:",
		"Unified Pillar-1 & camt.054  :",
		"ZKP Confidential Solvency    : Sumcheck+GKR Verified=true | Inclusion=true",
		"FROST Custody & MPC Clearing : FROST(3,5) Quorum=true (Refresh=true) | SPDZ MAC=true",
		"SQLite v0.11.0 Blotter Engine:",
		"SQLite v0.12.0 STRICT+Quant  :",
		"SQLite v0.13.0 Vec+RowValue  :",
		"Auth v0.11.0 & Unified Hedge : GNAP RFC 9635 Ready",
		"Auth v0.12.0 SCIM+SSF/RISC   :",
		"Basel III IRRBB/LCR/NSFR/COVE:",
		"L3 CLOB & FBA/UST/VCG Auction:",
		"Lakehouse SQLite+Parquet+LRC :",
		"PQ Composite+HPKE+ORAM+RDP   : MLDSA65-Ed25519+PQ-DPoP=true",
		"SQLite v0.16 AQE+IVM+PIVOT   : Broadcast=true",
		"FST+SA-IS ESA+CSA Self-Index :",
		"Benders+Basel IRB/LEV/LEX+DvP: MagnantiWong=USD",
		"ZeroTrust PQ+WAF+SLSA+OSCAL  : VOPRF+DBSC+PQ9421=true",
		"v1.12.0 Audit Digest SHA-256 :",
		"Basel CRE40-44 & 72.5% Floor : SeniorSTC=1000bps",
		"Simplex+colr.016/semt.002+SLP:",
		"SQLite v0.17 QUALIFY+ZoneMap : QUALIFY=8 rows (true)",
		"CWT-PoP+JARM+Passkey+MLS(4)  : CWT-PoP=true | JARM=true | HWPasskey(BE=0,BS=0)=true",
		"v1.15.0 Audit Digest SHA-256 :",
		"Standalone <-> MVC Parity    : BIT-EXACT VERIFIED",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in runDemo output, got:\n%s", want, out)
		}
	}
}

func TestGlobalFXTreasuryFAPI2JARPARRARDPoPTradeExecutionAndIsomorphicBlade(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var mvcTreasury *FXTreasuryMVCApp
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.App.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	var err error
	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "data"), srv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	// 1. Verify Blade SSR blotter renders <x-fx-ticket>, null-safe fallback, @markdown sanitization, and lossless JPY/USD PortableMoney.
	resp, err := http.Get(srv.URL + "/treasury/blotter")
	if err != nil {
		t.Fatalf("GET /treasury/blotter: %v", err)
	}
	blotterHTMLBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	blotterHTML := string(blotterHTMLBytes)
	if resp.StatusCode != http.StatusOK ||
		!strings.Contains(blotterHTML, "Chief Dealer: Elena Vance") ||
		!strings.Contains(blotterHTML, `data-fx-pair="USD/JPY"`) ||
		!strings.Contains(blotterHTML, "Zero Herstatt Settlement Risk Verified") ||
		strings.Contains(blotterHTML, "javascript:alert(1)") {
		t.Fatalf("unexpected /treasury/blotter HTML:\n%s", blotterHTML)
	}

	anonResp, err := http.Get(srv.URL + "/treasury/blotter?anonymous=1")
	if err != nil {
		t.Fatalf("GET /treasury/blotter?anonymous=1: %v", err)
	}
	anonBytes, _ := io.ReadAll(anonResp.Body)
	_ = anonResp.Body.Close()
	if !strings.Contains(string(anonBytes), "Chief Dealer: Unassigned FX Dealer") {
		t.Fatalf("expected null-safe fallback on anonymous blotter, got:\n%s", string(anonBytes))
	}

	// 2. Verify SQLite v0.8.0 database integrity, sqlite_stat4, AUTOMATIC COVERING INDEX, cost-based join reordering & GROUPS window analytics.
	rep, err := sqlite.InspectFile(mvcTreasury.SQLitePath)
	if err != nil || !rep.IntegrityOK || len(rep.Stat1Entries) == 0 || len(rep.Stat4Entries) == 0 {
		t.Fatalf("SQLite InspectFile failed: rep=%+v err=%v", rep, err)
	}
	if !strings.Contains(mvcTreasury.Book.JoinExplainFirstStep, "fx_deals") {
		t.Fatalf("expected SQLite v0.8.0 cost-based join optimizer to pick selective fx_deals first, got %q", mvcTreasury.Book.JoinExplainFirstStep)
	}
	if !strings.Contains(mvcTreasury.Book.AutoIndexExplainStep, "AUTOMATIC COVERING INDEX") {
		t.Fatalf("expected SQLite v0.8.0 AUTOMATIC COVERING INDEX on unindexed correspondent_directory, got %q", mvcTreasury.Book.AutoIndexExplainStep)
	}
	if len(mvcTreasury.Book.AnalyticsRows) != 3 {
		t.Fatalf("expected 3 settled deals in SQLite GROUPS analytics, got %+v", mvcTreasury.Book.AnalyticsRows)
	}

	// Verify /treasury/reconcile, /treasury/liquidity-stress, and /treasury/search (FTS5 NEAR + UNINDEXED + AUTOMATIC COVERING INDEX).
	reconResp, err := http.Get(srv.URL + "/treasury/reconcile")
	if err != nil {
		t.Fatalf("GET /treasury/reconcile: %v", err)
	}
	reconBytes, _ := io.ReadAll(reconResp.Body)
	_ = reconResp.Body.Close()
	if reconResp.StatusCode != http.StatusOK || !strings.Contains(string(reconBytes), "camt.053.001.08") || !strings.Contains(string(reconBytes), "camt.054.001.08") {
		t.Fatalf("unexpected /treasury/reconcile response: %d %s", reconResp.StatusCode, string(reconBytes))
	}

	stressResp, err := http.Get(srv.URL + "/treasury/liquidity-stress")
	if err != nil {
		t.Fatalf("GET /treasury/liquidity-stress: %v", err)
	}
	stressBytes, _ := io.ReadAll(stressResp.Body)
	_ = stressResp.Body.Close()
	if stressResp.StatusCode != http.StatusOK || !strings.Contains(string(stressBytes), `"zero_herstatt":true`) {
		t.Fatalf("unexpected /treasury/liquidity-stress response: %d %s", stressResp.StatusCode, string(stressBytes))
	}

	searchResp, err := http.Get(srv.URL + "/treasury/search?q=" + url.QueryEscape("NEAR(atomic settlement, 3)"))
	if err != nil {
		t.Fatalf("GET /treasury/search: %v", err)
	}
	searchBytes, _ := io.ReadAll(searchResp.Body)
	_ = searchResp.Body.Close()
	if searchResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(searchBytes), "DEUTDEFFXXX") ||
		!strings.Contains(string(searchBytes), "AUTOMATIC COVERING INDEX") {
		t.Fatalf("unexpected /treasury/search response: %d %s", searchResp.StatusCode, string(searchBytes))
	}
	unindexedResp, err := http.Get(srv.URL + "/treasury/search?q=" + url.QueryEscape("INTERNAL_AUDIT_ONLY_DEUT_01"))
	if err != nil {
		t.Fatalf("GET /treasury/search unindexed: %v", err)
	}
	unindexedBytes, _ := io.ReadAll(unindexedResp.Body)
	_ = unindexedResp.Body.Close()
	if strings.Contains(string(unindexedBytes), "DEUTDEFFXXX") {
		t.Fatalf("UNINDEXED audit tag must not be matched by FTS5, got: %s", string(unindexedBytes))
	}

	// 3. Execute full FAPI 2.0 RFC 9101 JAR + RFC 9126 PAR + RFC 9396 RAR + RFC 9449 DPoP institutional FX PvP trade!
	hash, _ := mvcTreasury.App.Auth.Hasher().HashContext(ctx, "TreasuryPassphrase!2026")
	_ = mvcTreasury.App.Auth.Store().CreateAccount(ctx, &auth.Account{
		ID:            "fx-dealer-77",
		Email:         "elena.vance@treasury.rawgo.local",
		EmailVerified: true,
		DisplayName:   "Elena Vance",
		PasswordHash:  hash,
		Status:        auth.StatusActive,
		Roles:         []string{"fx_chief_dealer"},
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	jarKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	dpopKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	redirectURI := "http://127.0.0.1:18999/cb"

	if err := mvcTreasury.App.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                   "cls-fx-workstation",
		Public:                     true,
		RedirectURIs:               []string{redirectURI},
		AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode},
		AllowedScopes:              []string{"openid", "fx:settle"},
		JWKS:                       []map[string]any{ecJWK(&jarKey.PublicKey, "cls-jar-1")},
		RequireSignedRequestObject: true,
		AuthorizationDetailsTypes:  []string{"fx_pvp_settlement"},
	}); err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}

	verifier := "cls-fx-workstation-pkce-verifier-0123456789abcdef012345"
	challenge := auth.ComputePKCES256Challenge(verifier)
	now := time.Now().UTC()
	rarGrant := []map[string]any{
		{
			"type":               "fx_pvp_settlement",
			"actions":            []string{"quote", "settle"},
			"locations":          []string{srv.URL + "/api/treasury/pvp/execute"},
			"sellCurrency":       "EUR",
			"buyCurrency":        "USD",
			"maxSellAmountMinor": 500_000_00, // 500,000.00 EUR cap
			"counterpartyBIC":    "DEUTDEFFXXX",
		},
	}

	jarToken := signES256CompactJWS(t, jarKey, map[string]any{
		"typ": "oauth-authz-req+jwt",
		"alg": "ES256",
		"kid": "cls-jar-1",
	}, map[string]any{
		"iss":                   "cls-fx-workstation",
		"aud":                   srv.URL,
		"client_id":             "cls-fx-workstation",
		"response_type":         "code",
		"redirect_uri":          redirectURI,
		"scope":                 "openid fx:settle",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"authorization_details": rarGrant,
		"iat":                   now.Unix(),
		"nbf":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"jti":                   "jar-cls-trade-001",
	})

	parReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"cls-fx-workstation"},
		"request":   {jarToken},
	}.Encode()))
	parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", srv.URL+"/oauth/par", ""))
	parResp, err := http.DefaultClient.Do(parReq)
	if err != nil {
		t.Fatalf("POST /oauth/par: %v", err)
	}
	parRaw, _ := io.ReadAll(parResp.Body)
	_ = parResp.Body.Close()
	if parResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 from /oauth/par, got %d (%s)", parResp.StatusCode, string(parRaw))
	}
	var parData struct {
		RequestURI string `json:"request_uri"`
	}
	_ = json.Unmarshal(parRaw, &parData)

	authzRec := httptest.NewRecorder()
	authzReq := httptest.NewRequest(http.MethodGet, srv.URL+"/oauth/authorize?client_id=cls-fx-workstation&request_uri="+url.QueryEscape(parData.RequestURI), nil)
	authzReq = authzReq.WithContext(auth.WithPrincipal(authzReq.Context(), &auth.Principal{
		AccountID:       "fx-dealer-77",
		Email:           "elena.vance@treasury.rawgo.local",
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: now,
	}))
	mvcTreasury.App.OAuth2Server.AuthorizeHandler().ServeHTTP(authzRec, authzReq)
	if authzRec.Code != http.StatusFound {
		t.Fatalf("AuthorizeHandler status=%d body=%s", authzRec.Code, authzRec.Body.String())
	}
	loc, _ := url.Parse(authzRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	tokReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":    {auth.GrantTypeAuthorizationCode},
		"client_id":     {"cls-fx-workstation"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", srv.URL+"/oauth/token", ""))
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	tokRaw, _ := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /oauth/token, got %d (%s)", tokResp.StatusCode, string(tokRaw))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRaw, &tok)

	// Authorized EUR/USD PvP trade within 500,000.00 EUR RAR cap -> 200 OK + pacs.009 XML!
	execURL := srv.URL + "/api/treasury/pvp/execute"
	validTrade, _ := json.Marshal(pvpTradeExecutePayload{
		SettlementID:        "LIVE-PVP-001",
		UETR:                "e52b8f06-7b53-4a8e-9d55-1546ac5e8005",
		SellCurrency:        "EUR",
		SellAmountMinor:     400_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 430_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG Frankfurt",
		BidScaled:           108_600_000,
		AskScaled:           108_640_000,
	})
	tradeReq, _ := http.NewRequest(http.MethodPost, execURL, bytes.NewReader(validTrade))
	tradeReq.Header.Set("Content-Type", "application/json")
	tradeReq.Header.Set("Authorization", "DPoP "+tok.AccessToken)
	tradeReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", execURL, tok.AccessToken))
	tradeResp, err := http.DefaultClient.Do(tradeReq)
	if err != nil {
		t.Fatalf("POST /api/treasury/pvp/execute: %v", err)
	}
	tradeBody, _ := io.ReadAll(tradeResp.Body)
	_ = tradeResp.Body.Close()
	if tradeResp.StatusCode != http.StatusOK || !strings.Contains(string(tradeBody), "pacs.009.001.08") {
		t.Fatalf("expected 200 OK with pacs.009 XML, got %d (%s)", tradeResp.StatusCode, string(tradeBody))
	}

	// Over-cap EUR/USD trade (900,000.00 EUR > 500,000.00 EUR RAR cap) -> 403 insufficient_scope!
	overCapTrade, _ := json.Marshal(pvpTradeExecutePayload{
		SettlementID:        "LIVE-PVP-OVERCAP",
		UETR:                "f63c9a17-8c64-4b9f-ae66-2657bd6f9006",
		SellCurrency:        "EUR",
		SellAmountMinor:     900_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 970_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG Frankfurt",
		BidScaled:           108_600_000,
		AskScaled:           108_640_000,
	})
	overReq, _ := http.NewRequest(http.MethodPost, execURL, bytes.NewReader(overCapTrade))
	overReq.Header.Set("Content-Type", "application/json")
	overReq.Header.Set("Authorization", "DPoP "+tok.AccessToken)
	overReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", execURL, tok.AccessToken))
	overResp, err := http.DefaultClient.Do(overReq)
	if err != nil {
		t.Fatalf("POST over-cap PvP: %v", err)
	}
	_ = overResp.Body.Close()
	if overResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on over-cap RAR trade, got %d", overResp.StatusCode)
	}

	// 4. Supplemental Isomorphic Go <-> JS Blade rendering conformance when node is available.
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
			bladeMod, _ := filepath.Abs(filepath.Join("..", "..", "frontend", "reactive", "isomorphic", "IsomorphicBladeEngine.js"))
			blotterTplRaw, _ := os.ReadFile(filepath.Join(mvcTreasury.ViewsDir, "treasury", "blotter.blade.html"))
			ticketTplRaw, _ := os.ReadFile(filepath.Join(mvcTreasury.ViewsDir, "components", "fx-ticket.blade.html"))
			tplData, _, _ := standalone.BuildBlotterTemplateData(mvcTreasury.Book, "Elena Vance")
			dataJSON, _ := json.Marshal(tplData)

			jsPath := filepath.Join(tmpDir, "iso_blotter_check.mjs")
			jsSrc := fmt.Sprintf(`
import { IsomorphicBladeEngine, revivePortableState } from %q;
const eng = new IsomorphicBladeEngine();
eng.registerComponent('fx-ticket', %q);
eng.registerPage('treasury.blotter', %q);
const html = eng.render('treasury.blotter', revivePortableState(%s));
if (!html.includes('Chief Dealer: Elena Vance') || !html.includes('data-fx-pair="USD/JPY"') || html.includes('javascript:alert(1)')) {
  throw new Error('IsomorphicBladeEngine output mismatch:\n' + html);
}
console.log('ISOMORPHIC_BLOTTER_OK');
`, bladeMod, string(ticketTplRaw), string(blotterTplRaw), string(dataJSON))
			_ = os.WriteFile(jsPath, []byte(jsSrc), 0o600)
			out, runErr := exec.CommandContext(ctx, nodeBin, jsPath).CombinedOutput()
			if runErr != nil || !strings.Contains(string(out), "ISOMORPHIC_BLOTTER_OK") {
				t.Fatalf("IsomorphicBladeEngine conformance failed: err=%v out=%s", runErr, string(out))
			}
		}
	}
}

func TestGlobalFXTreasuryEncryptedJARAndOpenID4VCISDJWTStanding(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var mvcTreasury *FXTreasuryMVCApp
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.App.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	var err error
	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "data"), srv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	hash, _ := mvcTreasury.App.Auth.Hasher().HashContext(ctx, "TreasuryPassphrase!2026")
	_ = mvcTreasury.App.Auth.Store().CreateAccount(ctx, &auth.Account{
		ID:            "fx-dealer-88",
		Email:         "marcus.chen@treasury.rawgo.local",
		EmailVerified: true,
		DisplayName:   "Marcus Chen (Hidden PII)",
		PasswordHash:  hash,
		Status:        auth.StatusActive,
		Roles:         []string{"fx_senior_dealer"},
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	// 1. Discover AS encryption JWK (`use: "enc"`, `kid: "mvc-jar-enc-p256"`) from /.well-known/jwks.json.
	jwksResp, err := http.Get(srv.URL + "/.well-known/jwks.json")
	if err != nil {
		t.Fatalf("GET /.well-known/jwks.json: %v", err)
	}
	jwksRaw, _ := io.ReadAll(jwksResp.Body)
	_ = jwksResp.Body.Close()
	var jwks auth.JWKSet
	if err := json.Unmarshal(jwksRaw, &jwks); err != nil {
		t.Fatalf("unmarshal JWKS: %v", err)
	}
	var encPub auth.JWEKeyMaterial
	foundEnc := false
	for _, k := range jwks.Keys {
		if k["kid"] == "mvc-jar-enc-p256" {
			encPub, err = auth.ParseJWEPublicKeyFromJWK(k)
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK: %v", err)
			}
			foundEnc = true
			break
		}
	}
	if !foundEnc {
		t.Fatalf("expected mvc-jar-enc-p256 in /.well-known/jwks.json, got %s", string(jwksRaw))
	}

	jarKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	dpopKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	redirectURI := "http://127.0.0.1:18998/cb"

	if err := mvcTreasury.App.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                   "cls-fx-encrypted-wallet",
		Public:                     true,
		RedirectURIs:               []string{redirectURI},
		AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode},
		AllowedScopes:              []string{"openid", "credential"},
		JWKS:                       []map[string]any{ecJWK(&jarKey.PublicKey, "wallet-jar-1")},
		RequireSignedRequestObject: true,
	}); err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}

	verifier := "cls-fx-encrypted-wallet-pkce-verifier-0123456789abcdef"
	challenge := auth.ComputePKCES256Challenge(verifier)
	now := time.Now().UTC()

	innerJAR := signES256CompactJWS(t, jarKey, map[string]any{
		"typ": "oauth-authz-req+jwt",
		"alg": "ES256",
		"kid": "wallet-jar-1",
	}, map[string]any{
		"iss":                   "cls-fx-encrypted-wallet",
		"aud":                   srv.URL,
		"client_id":             "cls-fx-encrypted-wallet",
		"response_type":         "code",
		"redirect_uri":          redirectURI,
		"scope":                 "openid credential",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"iat":                   now.Unix(),
		"nbf":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"jti":                   "jar-enc-vci-001",
	})

	encryptedJAR, err := auth.EncryptJARRequestObject(innerJAR, encPub, auth.JWEAlgECDHESA256KW, auth.JWEEncA256GCM)
	if err != nil {
		t.Fatalf("EncryptJARRequestObject: %v", err)
	}

	parReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"cls-fx-encrypted-wallet"},
		"request":   {encryptedJAR},
	}.Encode()))
	parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", srv.URL+"/oauth/par", ""))
	parResp, err := http.DefaultClient.Do(parReq)
	if err != nil {
		t.Fatalf("POST /oauth/par (JWS-in-JWE): %v", err)
	}
	parRaw, _ := io.ReadAll(parResp.Body)
	_ = parResp.Body.Close()
	if parResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for JWS-in-JWE /oauth/par, got %d (%s)", parResp.StatusCode, string(parRaw))
	}
	var parOut struct {
		RequestURI string `json:"request_uri"`
	}
	_ = json.Unmarshal(parRaw, &parOut)

	authzRec := httptest.NewRecorder()
	authzReq := httptest.NewRequest(http.MethodGet, srv.URL+"/oauth/authorize?client_id=cls-fx-encrypted-wallet&request_uri="+url.QueryEscape(parOut.RequestURI), nil)
	authzReq = authzReq.WithContext(auth.WithPrincipal(authzReq.Context(), &auth.Principal{
		AccountID:       "fx-dealer-88",
		Email:           "marcus.chen@treasury.rawgo.local",
		Roles:           []string{"fx_senior_dealer"},
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: now,
	}))
	mvcTreasury.App.OAuth2Server.AuthorizeHandler().ServeHTTP(authzRec, authzReq)
	if authzRec.Code != http.StatusFound {
		t.Fatalf("AuthorizeHandler status=%d body=%s", authzRec.Code, authzRec.Body.String())
	}
	loc, _ := url.Parse(authzRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	tokReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":    {auth.GrantTypeAuthorizationCode},
		"client_id":     {"cls-fx-encrypted-wallet"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", srv.URL+"/oauth/token", ""))
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	tokRaw, _ := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRaw, &tok)

	// 2. Obtain OpenID4VCI c_nonce -> issue dc+sd-jwt credential bound to holderKey.
	nonceResp, err := http.Post(srv.URL+"/oauth/nonce", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /oauth/nonce: %v", err)
	}
	nonceRaw, _ := io.ReadAll(nonceResp.Body)
	_ = nonceResp.Body.Close()
	var nonceData struct {
		CNonce string `json:"c_nonce"`
	}
	_ = json.Unmarshal(nonceRaw, &nonceData)

	holderJWK := ecJWK(&holderKey.PublicKey, "")
	delete(holderJWK, "use")
	delete(holderJWK, "alg")
	vciProof := signES256CompactJWS(t, holderKey, map[string]any{
		"typ": auth.OpenID4VCIProofTyp,
		"alg": "ES256",
		"jwk": holderJWK,
	}, map[string]any{
		"iss":   "cls-fx-encrypted-wallet",
		"aud":   srv.URL,
		"iat":   now.Unix(),
		"nonce": nonceData.CNonce,
	})

	credBody, _ := json.Marshal(auth.CredentialRequest{
		Format: auth.SDJWTTypDC,
		Proof: &auth.CredentialProof{
			ProofType: "jwt",
			JWT:       vciProof,
		},
	})
	credURL := srv.URL + "/oauth/credential"
	credReq, _ := http.NewRequest(http.MethodPost, credURL, bytes.NewReader(credBody))
	credReq.Header.Set("Content-Type", "application/json")
	credReq.Header.Set("Authorization", "DPoP "+tok.AccessToken)
	credReq.Header.Set("DPoP", makeDPoPProof(t, dpopKey, "POST", credURL, tok.AccessToken))
	credResp, err := http.DefaultClient.Do(credReq)
	if err != nil {
		t.Fatalf("POST /oauth/credential: %v", err)
	}
	credRaw, _ := io.ReadAll(credResp.Body)
	_ = credResp.Body.Close()
	if credResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /oauth/credential, got %d (%s)", credResp.StatusCode, string(credRaw))
	}
	var issued auth.CredentialResponse
	_ = json.Unmarshal(credRaw, &issued)

	// 3. Present selective disclosure of ["email", "roles"] (withholding "display_name") -> 200 OK;
	//    presenting only ["email"] (omitting required "roles") -> 403 Forbidden!
	filteredOK, err := auth.SelectSDJWTDisclosures(issued.Credential, []string{"email", "roles"})
	if err != nil {
		t.Fatalf("SelectSDJWTDisclosures(email, roles): %v", err)
	}
	presOK, err := auth.CreateSDJWTPresentation(filteredOK, holderKey, "ES256", srv.URL, "standing-nonce-1", now)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation: %v", err)
	}
	standReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/treasury/dealer-standing", nil)
	standReq.Header.Set("Authorization", "SD-JWT "+presOK)
	standResp, err := http.DefaultClient.Do(standReq)
	if err != nil {
		t.Fatalf("GET /api/treasury/dealer-standing: %v", err)
	}
	standRaw, _ := io.ReadAll(standResp.Body)
	_ = standResp.Body.Close()
	if standResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(standRaw), "marcus.chen@treasury.rawgo.local") ||
		strings.Contains(string(standRaw), "Hidden PII") {
		t.Fatalf("expected 200 OK with selective disclosure hiding display_name, got %d (%s)", standResp.StatusCode, string(standRaw))
	}

	filteredMissingRole, _ := auth.SelectSDJWTDisclosures(issued.Credential, []string{"email"})
	presMissingRole, _ := auth.CreateSDJWTPresentation(filteredMissingRole, holderKey, "ES256", srv.URL, "standing-nonce-2", now)
	denyReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/treasury/dealer-standing", nil)
	denyReq.Header.Set("Authorization", "SD-JWT "+presMissingRole)
	denyResp, err := http.DefaultClient.Do(denyReq)
	if err != nil {
		t.Fatalf("GET /api/treasury/dealer-standing (missing roles): %v", err)
	}
	_ = denyResp.Body.Close()
	if denyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when required SD-JWT claim 'roles' is withheld, got %d", denyResp.StatusCode)
	}
}

func TestGlobalFXTreasuryExportOpsBundleAndVerify(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "fx-treasury-ops-bundle")
	res, pub, err := ExportOpsBundle(bundleDir)
	if err != nil {
		t.Fatalf("ExportOpsBundle: %v", err)
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		t.Fatalf("VerifyProductionBundle: %v", err)
	}
	envRaw, err := os.ReadFile(res.EnvTemplatePath)
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	for _, want := range []string{
		"OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT=true",
		"OAUTH_ALLOWED_RAR_TYPES=fx_pvp_settlement",
		"OTLP_ENDPOINT=https://127.0.0.1:4318",
		"OAUTH_TLS_BOUND_ACCESS_TOKENS=true",
	} {
		if !strings.Contains(string(envRaw), want) {
			t.Fatalf("expected %q in .env.example, got:\n%s", want, string(envRaw))
		}
	}
}

func BenchmarkGlobalFXTreasuryPvPAndBlotterRender(b *testing.B) {
	ctx := context.Background()
	tmpDir := b.TempDir()
	mvcTreasury, err := NewFXTreasuryMVCApp(ctx, tmpDir, "https://treasury.rawgo.local")
	if err != nil {
		b.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		htmlOut, _, err := standalone.RenderBlotter(mvcTreasury.App.Views, "treasury.blotter", mvcTreasury.Book, "Elena Vance")
		if err != nil || len(htmlOut) == 0 {
			b.Fatalf("RenderBlotter: %v", err)
		}
	}
	b.StopTimer()
}

func TestGlobalFXTreasuryV090NettingCSAMarginOpenID4VPAndRFC9421(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var mvcTreasury *FXTreasuryMVCApp
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.App.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	var err error
	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "data"), srv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	// 1. Verify /treasury/netting and /treasury/csa-margin endpoints + SQLite v0.9.0 MERGE JOIN / Bloom / JSONB / checksums.
	netResp, err := http.Get(srv.URL + "/treasury/netting")
	if err != nil {
		t.Fatalf("GET /treasury/netting: %v", err)
	}
	netRaw, _ := io.ReadAll(netResp.Body)
	_ = netResp.Body.Close()
	if netResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(netRaw), `"zero_sum_ok":true`) ||
		!strings.Contains(string(netRaw), `"CLS-MNET-20261114-CYCLE1"`) {
		t.Fatalf("unexpected /treasury/netting response: %d %s", netResp.StatusCode, string(netRaw))
	}

	csaResp, err := http.Get(srv.URL + "/treasury/csa-margin")
	if err != nil {
		t.Fatalf("GET /treasury/csa-margin: %v", err)
	}
	csaRaw, _ := io.ReadAll(csaResp.Body)
	_ = csaResp.Body.Close()
	if csaResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(csaRaw), "colr.003.001.04") ||
		!strings.Contains(string(csaRaw), "colr.004.001.04") ||
		!strings.Contains(string(csaRaw), `"CALL_DELIVERY"`) {
		t.Fatalf("unexpected /treasury/csa-margin response: %d %s", csaResp.StatusCode, string(csaRaw))
	}

	if !strings.Contains(mvcTreasury.Book.MergeJoinExplainStep, "MERGE JOIN") ||
		!strings.Contains(mvcTreasury.Book.BloomJoinExplainStep, "BLOOM") ||
		mvcTreasury.Book.JSONBAuditCount != 3 ||
		mvcTreasury.Book.PageChecksumRoot == "" {
		t.Fatalf("unexpected SQLite v0.9.0 blotter telemetry: merge=%q bloom=%q jsonb=%d root=%q",
			mvcTreasury.Book.MergeJoinExplainStep, mvcTreasury.Book.BloomJoinExplainStep,
			mvcTreasury.Book.JSONBAuditCount, mvcTreasury.Book.PageChecksumRoot)
	}

	// 2. Verify RFC 9421 HTTP Message Signatures + RFC 9530 Content-Digest institutional dealer order + replay/tamper rejection!
	dealerSigKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mvcTreasury.RegisterDealerHTTPSignatureKey("deut-fx-desk-p256", &dealerSigKey.PublicKey)

	orderBody := []byte(`{"order_id":"ORD-RFC9421-01","pair":"EUR/USD","notional_minor":75000000}`)
	signedReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/treasury/signed-order", bytes.NewReader(orderBody))
	signedReq.Header.Set("Content-Type", "application/json")
	if err := auth.SignHTTPRequest(signedReq, auth.HTTPSignatureSignOptions{
		Label:                "sig1",
		KeyID:                "deut-fx-desk-p256",
		Alg:                  auth.HTTPSigAlgECDSAP256SHA256,
		PrivateKey:           dealerSigKey,
		Components:           []string{"@method", "@target-uri", "content-digest"},
		IncludeContentDigest: true,
		Nonce:                "deut-order-nonce-001",
		TTL:                  2 * time.Minute,
	}); err != nil {
		t.Fatalf("SignHTTPRequest: %v", err)
	}
	sigResp, err := http.DefaultClient.Do(signedReq)
	if err != nil {
		t.Fatalf("POST /api/treasury/signed-order: %v", err)
	}
	sigRaw, _ := io.ReadAll(sigResp.Body)
	_ = sigResp.Body.Close()
	if sigResp.StatusCode != http.StatusOK || !strings.Contains(string(sigRaw), `"content_digest_verified":true`) {
		t.Fatalf("expected 200 OK on RFC 9421 signed order, got %d (%s)", sigResp.StatusCode, string(sigRaw))
	}

	// Replay of identical RFC 9421 signature nonce MUST be rejected with 401!
	replayReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/treasury/signed-order", bytes.NewReader(orderBody))
	replayReq.Header = signedReq.Header.Clone()
	replayResp, err := http.DefaultClient.Do(replayReq)
	if err != nil {
		t.Fatalf("POST replayed signed-order: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on replayed RFC 9421 nonce, got %d", replayResp.StatusCode)
	}

	// Tampered body with valid Signature header MUST be rejected by RFC 9530 Content-Digest!
	legitReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/treasury/signed-order", bytes.NewReader([]byte(`{"order_id":"ORD-RFC9421-02","pair":"EUR/USD","notional_minor":1000000}`)))
	legitReq.Header.Set("Content-Type", "application/json")
	if err := auth.SignHTTPRequest(legitReq, auth.HTTPSignatureSignOptions{
		Label:                "sig1",
		KeyID:                "deut-fx-desk-p256",
		Alg:                  auth.HTTPSigAlgECDSAP256SHA256,
		PrivateKey:           dealerSigKey,
		Components:           []string{"@method", "@target-uri", "content-digest"},
		IncludeContentDigest: true,
		Nonce:                "deut-order-nonce-002",
		TTL:                  2 * time.Minute,
	}); err != nil {
		t.Fatalf("SignHTTPRequest(legitReq): %v", err)
	}
	tamperedBody := []byte(`{"order_id":"ORD-RFC9421-02","pair":"EUR/USD","notional_minor":9999999}`)
	tamperedReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/treasury/signed-order", bytes.NewReader(tamperedBody))
	tamperedReq.Header = legitReq.Header.Clone()
	tamperedResp, err := http.DefaultClient.Do(tamperedReq)
	if err != nil {
		t.Fatalf("POST tampered signed-order: %v", err)
	}
	_ = tamperedResp.Body.Close()
	if tamperedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on tampered Content-Digest body, got %d", tamperedResp.StatusCode)
	}

	// 3. Verify Increment 8 (/treasury/umr-simm, /treasury/recalls, ISO 18013-5 mso_mdoc & RFC 9470 Step-Up Challenge)!
	umrResp, err := http.Get(srv.URL + "/treasury/umr-simm")
	if err != nil {
		t.Fatalf("GET /treasury/umr-simm: %v", err)
	}
	umrRaw, _ := io.ReadAll(umrResp.Body)
	_ = umrResp.Body.Close()
	if umrResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(umrRaw), `"umr_segregated_from_vm":true`) ||
		!strings.Contains(string(umrRaw), `"vm_offset_applied_minor":0`) ||
		!strings.Contains(string(umrRaw), `"rehypothecation_allowed":false`) {
		t.Fatalf("unexpected /treasury/umr-simm response: %d %s", umrResp.StatusCode, string(umrRaw))
	}

	recResp, err := http.Get(srv.URL + "/treasury/recalls")
	if err != nil {
		t.Fatalf("GET /treasury/recalls: %v", err)
	}
	recRaw, _ := io.ReadAll(recResp.Body)
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(recRaw), "camt.056.001.08") ||
		!strings.Contains(string(recRaw), "camt.029.001.09") ||
		!strings.Contains(string(recRaw), `"RESOLVED_RETURNED"`) {
		t.Fatalf("unexpected /treasury/recalls response: %d %s", recResp.StatusCode, string(recRaw))
	}

	// Valid low-ACR access token to POST /api/treasury/umr/authorize-release returns RFC 9470 insufficient_user_authentication + acr_values challenge!
	if err := mvcTreasury.App.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "umr-ops-client",
		ClientSecretHash:  auth.HashClientSecretSHA256("umr-ops-client-secret-32bytes-ok"),
		AllowedGrantTypes: []string{auth.GrantTypeClientCredentials},
		AllowedScopes:     []string{"openid", "fx:settle"},
	}); err != nil {
		t.Fatalf("RegisterClient(umr-ops-client): %v", err)
	}
	ccForm := url.Values{
		"grant_type":    {auth.GrantTypeClientCredentials},
		"client_id":     {"umr-ops-client"},
		"client_secret": {"umr-ops-client-secret-32bytes-ok"},
		"scope":         {"openid fx:settle"},
	}
	ccResp, err := http.PostForm(srv.URL+"/oauth/token", ccForm)
	if err != nil {
		t.Fatalf("POST /oauth/token (client_credentials): %v", err)
	}
	var ccTok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(ccResp.Body).Decode(&ccTok)
	_ = ccResp.Body.Close()
	if ccTok.AccessToken == "" {
		t.Fatalf("expected non-empty client_credentials access_token")
	}

	lowACRReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/treasury/umr/authorize-release", strings.NewReader(`{}`))
	lowACRReq.Header.Set("Authorization", "Bearer "+ccTok.AccessToken)
	lowACRReq.Header.Set("Content-Type", "application/json")
	lowACRResp, err := http.DefaultClient.Do(lowACRReq)
	if err != nil {
		t.Fatalf("POST /api/treasury/umr/authorize-release: %v", err)
	}
	_ = lowACRResp.Body.Close()
	wwwAuth := lowACRResp.Header.Get("WWW-Authenticate")
	if lowACRResp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(wwwAuth, "insufficient_user_authentication") ||
		!strings.Contains(wwwAuth, "urn:mace:incommon:iap:silver") {
		t.Fatalf("expected 401 RFC 9470 WWW-Authenticate challenge, got %d (%q)", lowACRResp.StatusCode, wwwAuth)
	}

	// Issue ISO/IEC 18013-5 mso_mdoc dealer credential and selectively disclose only family_name + driving_privileges (withholding portrait_hash)!
	devKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mdocDoc, _, err := mvcTreasury.App.IssueMDOC(auth.MDOCIssueOptions{
		DocType:         auth.MDOCDefaultDocTypeMDL,
		DevicePublicKey: &devKey.PublicKey,
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"family_name":        "Vance",
				"given_name":         "Elena",
				"driving_privileges": "G10_CHIEF_DEALER",
				"portrait_hash":      "SENSITIVE_PORTRAIT_SHA256",
			},
		},
	})
	if err != nil {
		t.Fatalf("IssueMDOC: %v", err)
	}
	vpTokenB64, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		Document:     mdocDoc,
		DeviceSigner: devKey,
		ClientID:     "cls-fx-workstation",
		ResponseURI:  "https://treasury.rawgo.local/api/treasury/dealer-mdoc",
		Nonce:        "fx-mdoc-nonce-001",
		SelectiveClaims: map[string][]string{
			auth.MDOCDefaultNamespaceMDL: {"family_name", "driving_privileges"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation: %v", err)
	}
	mdocReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/treasury/dealer-mdoc", nil)
	mdocReq.Header.Set("X-MDOC-Presentation", vpTokenB64)
	mdocResp, err := http.DefaultClient.Do(mdocReq)
	if err != nil {
		t.Fatalf("GET /api/treasury/dealer-mdoc: %v", err)
	}
	mdocBody, _ := io.ReadAll(mdocResp.Body)
	_ = mdocResp.Body.Close()
	if mdocResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(mdocBody), `"Vance"`) ||
		strings.Contains(string(mdocBody), "SENSITIVE_PORTRAIT_SHA256") {
		t.Fatalf("unexpected /api/treasury/dealer-mdoc response: %d %s", mdocResp.StatusCode, string(mdocBody))
	}

	// 4. Verify Increment 9 (/treasury/capital-and-sweep Basel III SA-CCR + BA-CVA + camt.052.001.08 & SQLite v0.11.0 ROLLUP + R*-Tree k-NN + RGW1 WAL Stream)!
	capResp, err := http.Get(srv.URL + "/treasury/capital-and-sweep")
	if err != nil {
		t.Fatalf("GET /treasury/capital-and-sweep: %v", err)
	}
	capRaw, _ := io.ReadAll(capResp.Body)
	_ = capResp.Body.Close()
	if capResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(capRaw), `"BASEL3-SACCR-BACVA-20261114-01"`) ||
		!strings.Contains(string(capRaw), `"SWEEP_EXCESS_TO_FACILITY"`) ||
		!strings.Contains(string(capRaw), "camt.052.001.08") {
		t.Fatalf("unexpected /treasury/capital-and-sweep response: %d %s", capResp.StatusCode, string(capRaw))
	}
	if mvcTreasury.Book.RollupGroupingRows < 4 || mvcTreasury.Book.RTreeKNNNearestHub != "LONDON-CHAPS-CLS" || mvcTreasury.Book.WALStreamBatchBytes == 0 {
		t.Fatalf("unexpected SQLite v0.11.0 blotter telemetry: rollup=%d knn=%q walBytes=%d",
			mvcTreasury.Book.RollupGroupingRows, mvcTreasury.Book.RTreeKNNNearestHub, mvcTreasury.Book.WALStreamBatchBytes)
	}
}

func TestGlobalFXTreasuryV150FRTBPacs004SQLiteStrictZKPSolvencyGNAPAndHedging(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tmpDir := t.TempDir()

	viewsDir, err := materializeTreasuryViewsDir(filepath.Join(tmpDir, "views"))
	if err != nil {
		t.Fatalf("materializeTreasuryViewsDir: %v", err)
	}

	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone-data"), viewsDir)
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(context.Background()) }()

	var mvcTreasury *FXTreasuryMVCApp
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.App.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc-data"), srv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(context.Background()) }()

	// 1. Verify bit-exact standalone <-> MVC JSON parity on GET /treasury/frtb-and-returns and GET /treasury/summary.
	standFRTBResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/frtb-and-returns")
	if err != nil {
		t.Fatalf("standalone GET /treasury/frtb-and-returns: %v", err)
	}
	standFRTBRaw, _ := io.ReadAll(standFRTBResp.Body)
	_ = standFRTBResp.Body.Close()

	mvcFRTBResp, err := http.Get(srv.URL + "/treasury/frtb-and-returns")
	if err != nil {
		t.Fatalf("mvc GET /treasury/frtb-and-returns: %v", err)
	}
	mvcFRTBRaw, _ := io.ReadAll(mvcFRTBResp.Body)
	_ = mvcFRTBResp.Body.Close()

	if standFRTBResp.StatusCode != http.StatusOK || mvcFRTBResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on /treasury/frtb-and-returns, got standalone=%d mvc=%d", standFRTBResp.StatusCode, mvcFRTBResp.StatusCode)
	}
	if string(standFRTBRaw) != string(mvcFRTBRaw) {
		t.Fatalf("standalone <-> MVC /treasury/frtb-and-returns JSON diverged:\nstandalone=%s\nmvc=%s", string(standFRTBRaw), string(mvcFRTBRaw))
	}

	standSumResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/summary")
	if err != nil {
		t.Fatalf("standalone GET /treasury/summary: %v", err)
	}
	standSumRaw, _ := io.ReadAll(standSumResp.Body)
	_ = standSumResp.Body.Close()

	mvcSumResp, err := http.Get(srv.URL + "/treasury/summary")
	if err != nil {
		t.Fatalf("mvc GET /treasury/summary: %v", err)
	}
	mvcSumRaw, _ := io.ReadAll(mvcSumResp.Body)
	_ = mvcSumResp.Body.Close()
	if string(standSumRaw) != string(mvcSumRaw) {
		t.Fatalf("standalone <-> MVC /treasury/summary JSON diverged:\nstandalone=%s\nmvc=%s", string(standSumRaw), string(mvcSumRaw))
	}

	// 2. Verify Basel III MAR21 FRTB-SBM 30-digit capital & ISO 20022 pacs.004.001.09 return invariants + FXTK FRTB TCP & WS.
	if mvcTreasury.Book.FRTBEvaluation.Capital.PrecisionDigits != 30 ||
		len(mvcTreasury.Book.FRTBEvaluation.Capital.Scenarios) != 3 ||
		mvcTreasury.Book.FRTBEvaluation.Capital.TotalCapitalMinor <= 0 {
		t.Fatalf("unexpected FRTB-SBM capital evaluation: %+v", mvcTreasury.Book.FRTBEvaluation.Capital)
	}
	if !mvcTreasury.Book.Snapshot.AllTrialBalancesOK ||
		!mvcTreasury.Book.PaymentReturnPacs004.TrialBalanceOK ||
		mvcTreasury.Book.PaymentReturnPacs004.ReturnedInterbankAmtMinor != 119_960_00 ||
		mvcTreasury.Book.PaymentReturnPacs004.ReturnChargeMinor != 40_00 {
		t.Fatalf("unexpected pacs.004.001.09 return state: %+v", mvcTreasury.Book.PaymentReturnPacs004)
	}
	parsedPacs004, err := ledger.ParseISO20022Pacs004([]byte(mvcTreasury.Book.Pacs004XML))
	if err != nil || len(parsedPacs004.Transactions) != 1 || parsedPacs004.Transactions[0].ReturnID != "RET-PACS004-GBP-2026-01" || parsedPacs004.Transactions[0].ReturnReasonCode != "AC04" {
		t.Fatalf("ParseISO20022Pacs004 failed: parsed=%+v err=%v", parsedPacs004, err)
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = tcpConn.Write([]byte("FXTK FRTB\n"))
	frtbWireLine, err := bufio.NewReader(tcpConn).ReadString('\n')
	_ = tcpConn.Close()
	if err != nil ||
		!strings.Contains(frtbWireLine, `"wire_magic":"FXTK"`) ||
		!strings.Contains(frtbWireLine, `"frtb_binding_scenario"`) ||
		!strings.Contains(frtbWireLine, `"pacs004_trial_balance_ok":true`) ||
		!strings.Contains(frtbWireLine, `"solvency_proof_verified":true`) {
		t.Fatalf("unexpected FXTK FRTB wire response: err=%v line=%q", err, frtbWireLine)
	}

	wsCli, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsReply, err := wsCli.Call(ctx, "treasury.frtb_returns", map[string]any{"probe": "v150"})
	_ = wsCli.Close(unified.CloseNormalClosure, "ok")
	wsReplyJSON, _ := json.Marshal(wsReply)
	if err != nil || !strings.Contains(string(wsReplyJSON), "pacs.004.001.09") {
		t.Fatalf("WS treasury.frtb_returns failed: err=%v reply=%s", err, string(wsReplyJSON))
	}

	// 3. Verify SQLite v0.12.0 STRICT table + Expression Index + Ordered-Set Percentiles + /usr/bin/sqlite3 PRAGMA integrity_check == "ok".
	if !strings.Contains(mvcTreasury.Book.StrictExprIndexStep, "idx_strict_spread_corridor_expr") ||
		math.Abs(mvcTreasury.Book.SpreadP95Bps-3.94) > 1e-9 ||
		math.Abs(mvcTreasury.Book.SpreadMedianBps-2.0) > 1e-9 ||
		mvcTreasury.Book.SpreadModeCorridor != "EUR/USD" {
		t.Fatalf("unexpected SQLite v0.12.0 blotter metrics: step=%q p95=%v median=%v mode=%q",
			mvcTreasury.Book.StrictExprIndexStep, mvcTreasury.Book.SpreadP95Bps, mvcTreasury.Book.SpreadMedianBps, mvcTreasury.Book.SpreadModeCorridor)
	}
	if _, statErr := os.Stat("/usr/bin/sqlite3"); statErr == nil {
		outBytes, cmdErr := exec.Command("/usr/bin/sqlite3", mvcTreasury.SQLitePath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(outBytes)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on %s: err=%v out=%q", mvcTreasury.SQLitePath, cmdErr, string(outBytes))
		}
	}

	// 4. Verify ZKP v0.2.0 Confidential Proof-of-Solvency + Customer Liability Inclusion + Tamper Rejection.
	if err := zkp.VerifyConfidentialSolvency(mvcTreasury.Book.SolvencyProof); err != nil {
		t.Fatalf("VerifyConfidentialSolvency failed: %v", err)
	}
	if len(mvcTreasury.Book.SolvencyOpenings) != 3 {
		t.Fatalf("expected 3 SolvencyOpenings, got %d", len(mvcTreasury.Book.SolvencyOpenings))
	}
	for i, op := range mvcTreasury.Book.SolvencyOpenings {
		if err := zkp.VerifyCustomerLiabilityInclusion(mvcTreasury.Book.SolvencyProof.LiabilityMerkleRoot, op); err != nil {
			t.Fatalf("VerifyCustomerLiabilityInclusion[%d] failed: %v", i, err)
		}
	}
	tamperedProof := *mvcTreasury.Book.SolvencyProof
	tamperedProof.MinBufferMinor = mvcTreasury.Book.SolvencyProof.MinBufferMinor + 500_000_000_00
	if err := zkp.VerifyConfidentialSolvency(&tamperedProof); err == nil {
		t.Fatalf("expected VerifyConfidentialSolvency to reject inflated MinBufferMinor")
	}

	// 5. Verify Auth v0.11.0 Interactive Key-Bound GNAP (RFC 9635) + NIST FIPS 203 X25519MLKEM768 Confidential Token & Envelope.
	gnapPub, gnapPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	clientJWK, clientJKT, err := auth.PublicJWKFromPublicKey(gnapPub, "fx-gnap-ed25519-1")
	if err != nil {
		t.Fatalf("PublicJWKFromPublicKey: %v", err)
	}

	txURL := srv.URL + "/gnap/tx"
	attestURL := srv.URL + "/api/treasury/gnap/frtb-attestation"
	txReqPayload := auth.GNAPTxRequest{
		AccessToken: &auth.GNAPAccessTokenRequest{
			Access: []auth.AccessRight{{
				Type:      "fx_frtb_capital",
				Actions:   []string{"read"},
				Locations: []string{attestURL},
			}},
		},
		Client: auth.GNAPClientInstance{
			Key: &auth.GNAPClientKey{
				Proof: auth.GNAPProofSpec{Method: auth.GNAPProofDetachedJWS},
				JWK:   clientJWK,
			},
			Display: &auth.GNAPClientDisplay{Name: "CLS FX Risk Workstation"},
		},
		Interact: &auth.GNAPInteractRequest{
			Start: []string{auth.GNAPInteractStartRedirect, auth.GNAPInteractStartUserCode},
			Finish: &auth.GNAPInteractFinishRequest{
				Method:     auth.GNAPInteractFinishRedirect,
				URI:        "https://risk.treasury.rawgo.local/gnap/cb",
				Nonce:      "fx-gnap-client-nonce-001",
				HashMethod: auth.GNAPHashMethodSHA256,
			},
		},
	}
	txBody, _ := json.Marshal(txReqPayload)
	txJWS, err := auth.CreateGNAPDetachedJWS(auth.GNAPDetachedJWSOptions{
		PrivateKey: gnapPriv,
		JWK:        clientJWK,
		Method:     http.MethodPost,
		URI:        txURL,
		Body:       txBody,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS(tx): %v", err)
	}
	txHTTPReq, _ := http.NewRequest(http.MethodPost, txURL, bytes.NewReader(txBody))
	txHTTPReq.Header.Set("Content-Type", "application/json")
	txHTTPReq.Header.Set("Detached-JWS", txJWS)
	txHTTPResp, err := http.DefaultClient.Do(txHTTPReq)
	if err != nil {
		t.Fatalf("POST /gnap/tx: %v", err)
	}
	txRespRaw, _ := io.ReadAll(txHTTPResp.Body)
	_ = txHTTPResp.Body.Close()
	if txHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /gnap/tx, got %d (%s)", txHTTPResp.StatusCode, string(txRespRaw))
	}
	var txOut auth.GNAPTxResponse
	if err := json.Unmarshal(txRespRaw, &txOut); err != nil {
		t.Fatalf("decode GNAPTxResponse: %v", err)
	}
	if txOut.TxID == "" || txOut.Continue == nil || txOut.Interact == nil {
		t.Fatalf("incomplete interactive GNAPTxResponse: %+v", txOut)
	}

	approval, err := mvcTreasury.GNAPServer.ApproveInteraction(txOut.TxID, "elena.vance@treasury.rawgo.local", nil)
	if err != nil {
		t.Fatalf("ApproveInteraction: %v", err)
	}
	if err := auth.VerifyGNAPInteractHash(
		approval.Hash,
		"fx-gnap-client-nonce-001",
		txOut.Interact.Finish,
		approval.InteractRef,
		txURL,
		auth.GNAPHashMethodSHA256,
	); err != nil {
		t.Fatalf("VerifyGNAPInteractHash: %v", err)
	}

	contBody, _ := json.Marshal(auth.GNAPContinueRequest{
		InteractRef: approval.InteractRef,
		Hash:        approval.Hash,
	})
	contJWS, err := auth.CreateGNAPDetachedJWS(auth.GNAPDetachedJWSOptions{
		PrivateKey:  gnapPriv,
		JWK:         clientJWK,
		Method:      http.MethodPost,
		URI:         txOut.Continue.URI,
		Body:        contBody,
		AccessToken: txOut.Continue.AccessToken.Value,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS(continue): %v", err)
	}
	contHTTPReq, _ := http.NewRequest(http.MethodPost, txOut.Continue.URI, bytes.NewReader(contBody))
	contHTTPReq.Header.Set("Content-Type", "application/json")
	contHTTPReq.Header.Set("Authorization", "GNAP "+txOut.Continue.AccessToken.Value)
	contHTTPReq.Header.Set("Detached-JWS", contJWS)
	contHTTPResp, err := http.DefaultClient.Do(contHTTPReq)
	if err != nil {
		t.Fatalf("POST /gnap/continue: %v", err)
	}
	contRespRaw, _ := io.ReadAll(contHTTPResp.Body)
	_ = contHTTPResp.Body.Close()
	if contHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /gnap/continue, got %d (%s)", contHTTPResp.StatusCode, string(contRespRaw))
	}
	var finalGrant auth.GNAPTxResponse
	if err := json.Unmarshal(contRespRaw, &finalGrant); err != nil || finalGrant.AccessToken == nil || finalGrant.AccessToken.Value == "" {
		t.Fatalf("expected key-bound GNAP access_token, got %+v (err=%v)", finalGrant, err)
	}

	// Unbound token presentation (missing Detached-JWS proof) MUST fail with 401 Unauthorized.
	unboundReq, _ := http.NewRequest(http.MethodGet, attestURL, nil)
	unboundReq.Header.Set("Authorization", "GNAP "+finalGrant.AccessToken.Value)
	unboundResp, err := http.DefaultClient.Do(unboundReq)
	if err != nil {
		t.Fatalf("GET unbound frtb-attestation: %v", err)
	}
	_ = unboundResp.Body.Close()
	if unboundResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without Detached-JWS proof, got %d", unboundResp.StatusCode)
	}

	resJWS, err := auth.CreateGNAPDetachedJWS(auth.GNAPDetachedJWSOptions{
		PrivateKey:  gnapPriv,
		JWK:         clientJWK,
		Method:      http.MethodGet,
		URI:         attestURL,
		AccessToken: finalGrant.AccessToken.Value,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS(resource): %v", err)
	}
	boundReq, _ := http.NewRequest(http.MethodGet, attestURL, nil)
	boundReq.Header.Set("Authorization", "GNAP "+finalGrant.AccessToken.Value)
	boundReq.Header.Set("Detached-JWS", resJWS)
	boundResp, err := http.DefaultClient.Do(boundReq)
	if err != nil {
		t.Fatalf("GET bound frtb-attestation: %v", err)
	}
	boundRaw, _ := io.ReadAll(boundResp.Body)
	_ = boundResp.Body.Close()
	if boundResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from bound GNAP resource endpoint, got %d (%s)", boundResp.StatusCode, string(boundRaw))
	}
	var attestData struct {
		OK                    bool   `json:"ok"`
		KeyJKT                string `json:"key_jkt"`
		FRTBAuditHashHex      string `json:"frtb_audit_hash_hex"`
		PQConfidentialToken   string `json:"pq_confidential_token"`
		PQSealedAuditEnvelope string `json:"pq_sealed_audit_envelope"`
	}
	if err := json.Unmarshal(boundRaw, &attestData); err != nil || !attestData.OK || attestData.KeyJKT != clientJKT {
		t.Fatalf("unexpected GNAP attestation payload: %+v (err=%v)", attestData, err)
	}

	verifiedPQTok, err := auth.VerifyPQHybridConfidentialToken(attestData.PQConfidentialToken, auth.PQHybridTokenVerifyOptions{
		ExpectedIssuer:   srv.URL,
		ExpectedAudience: "cls-fx-risk-committee",
		VerifyKey:        mvcTreasury.PQVerifyPub,
		RecipientPriv:    mvcTreasury.PQHybridPriv,
	})
	if err != nil || verifiedPQTok.ClientKeyJKT != clientJKT || verifiedPQTok.Subject != "elena.vance@treasury.rawgo.local" {
		t.Fatalf("VerifyPQHybridConfidentialToken failed: tok=%+v err=%v", verifiedPQTok, err)
	}

	decodedEnv, err := auth.DecodeHybridPQEnvelopeCompact(attestData.PQSealedAuditEnvelope)
	if err != nil {
		t.Fatalf("DecodeHybridPQEnvelopeCompact: %v", err)
	}
	openedHash, err := auth.OpenHybridPQEnvelope(mvcTreasury.PQHybridPriv, decodedEnv, []byte(standalone.DeskID))
	if err != nil || string(openedHash) != mvcTreasury.Book.FRTBEvaluation.Capital.AuditHashHex {
		t.Fatalf("OpenHybridPQEnvelope mismatch: got=%q want=%q err=%v", string(openedHash), mvcTreasury.Book.FRTBEvaluation.Capital.AuditHashHex, err)
	}
	tamperedEnv := decodedEnv.Clone()
	tamperedEnv.MLKEMCiphertext[0] ^= 0xff
	if _, err := auth.OpenHybridPQEnvelope(mvcTreasury.PQHybridPriv, tamperedEnv, []byte(standalone.DeskID)); err == nil {
		t.Fatalf("expected OpenHybridPQEnvelope to reject bit-flipped ML-KEM-768 ciphertext")
	}

	// 6. Verify Unified v0.11.0 NewResilientOutboundTransport (HedgedRoundTripper + AdaptiveCircuitBreaker).
	var failMode atomic.Bool
	venueSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"venue_overloaded"}`))
			return
		}
		attempt := r.Header.Get(unified.HeaderHedgeAttempt)
		if r.Method == http.MethodGet && attempt == "1" {
			select {
			case <-time.After(140 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Winning-Attempt", attempt)
		_ = json.NewEncoder(w).Encode(map[string]any{"venue": "CLS-LDN", "attempt": attempt})
	}))
	defer venueSrv.Close()

	hedgedRT, breaker := unified.NewResilientOutboundTransport(
		treasuryBufferedTransport{base: http.DefaultTransport},
		unified.HedgeConfig{
			HedgeDelay:         15 * time.Millisecond,
			MaxHedgeRatio:      0.50,
			MaxBurstHedges:     4,
			InitialHedgeTokens: 3,
		},
		unified.CircuitBreakerConfig{
			WindowSize:               8,
			MinSamples:               4,
			FailureRatioThreshold:    0.50,
			OpenCooldown:             2 * time.Second,
			HalfOpenMaxProbes:        1,
			HalfOpenSuccessThreshold: 1,
		},
		nil,
	)
	venueCli := &http.Client{Transport: hedgedRT, Timeout: 3 * time.Second}

	hResp, err := venueCli.Get(venueSrv.URL + "/venue/quote")
	if err != nil {
		t.Fatalf("hedged GET /venue/quote: %v", err)
	}
	_, _ = io.Copy(io.Discard, hResp.Body)
	_ = hResp.Body.Close()
	hStats := hedgedRT.Stats()
	if hResp.StatusCode != http.StatusOK ||
		hResp.Header.Get("X-Winning-Attempt") != "2" ||
		hStats.HedgeWins < 1 ||
		breaker.State() != unified.CircuitClosed ||
		breaker.Snapshot().WindowFailures != 0 {
		t.Fatalf("expected hedged attempt 2 win with CircuitClosed and 0 failures, got status=%d win=%q stats=%+v cb=%+v",
			hResp.StatusCode, hResp.Header.Get("X-Winning-Attempt"), hStats, breaker.Snapshot())
	}

	// Non-idempotent POST without Idempotency-Key MUST bypass hedging.
	postResp, err := venueCli.Post(venueSrv.URL+"/venue/order", "application/json", strings.NewReader(`{"pair":"EUR/USD"}`))
	if err != nil {
		t.Fatalf("non-idempotent POST: %v", err)
	}
	_, _ = io.Copy(io.Discard, postResp.Body)
	_ = postResp.Body.Close()
	if hedgedRT.Stats().NonIdempotentBypassed < 1 {
		t.Fatalf("expected NonIdempotentBypassed >= 1, got %+v", hedgedRT.Stats())
	}

	// Sustained 503 upstream failures trip AdaptiveCircuitBreaker to OPEN.
	failMode.Store(true)
	for i := 0; i < 6; i++ {
		r503, rErr := venueCli.Post(venueSrv.URL+"/venue/order", "application/json", strings.NewReader(`{"pair":"EUR/USD"}`))
		if rErr == nil && r503 != nil {
			_, _ = io.Copy(io.Discard, r503.Body)
			_ = r503.Body.Close()
		}
	}
	if breaker.State() != unified.CircuitOpen {
		t.Fatalf("expected circuit breaker to trip OPEN after sustained 503s, got %s (%+v)", breaker.State(), breaker.Snapshot())
	}
}

func TestGlobalFXTreasuryV160Pillar1IntradaySQLiteVecFROSTMPCAndSCIMSSFRevocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	viewsDir, err := materializeTreasuryViewsDir(filepath.Join(tmpDir, "standalone-views"))
	if err != nil {
		t.Fatalf("materializeTreasuryViewsDir: %v", err)
	}

	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone-data"), viewsDir)
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(context.Background()) }()

	var mvcTreasury *FXTreasuryMVCApp
	mvcHTTPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.Handler().ServeHTTP(w, r)
	}))
	defer mvcHTTPSrv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc-data"), mvcHTTPSrv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(context.Background()) }()

	// 1. Assert bit-exact standalone <-> MVC JSON parity for Pillar1AndIntradayPayload and SummaryPayload.
	standPil1Map := standalone.Pillar1AndIntradayPayload(standSrv.Book)
	mvcPil1Map := standalone.Pillar1AndIntradayPayload(mvcTreasury.Book)
	standPil1JSON, err := json.Marshal(standPil1Map)
	if err != nil {
		t.Fatalf("json.Marshal(standPil1Map): %v", err)
	}
	mvcPil1JSON, err := json.Marshal(mvcPil1Map)
	if err != nil {
		t.Fatalf("json.Marshal(mvcPil1Map): %v", err)
	}
	if string(standPil1JSON) != string(mvcPil1JSON) {
		t.Fatalf("Pillar1AndIntradayPayload diverged between standalone and MVC:\nstand=%s\nmvc=%s", string(standPil1JSON), string(mvcPil1JSON))
	}

	standSumJSON, _ := json.Marshal(standalone.SummaryPayload(standSrv.Book))
	mvcSumJSON, _ := json.Marshal(standalone.SummaryPayload(mvcTreasury.Book))
	if string(standSumJSON) != string(mvcSumJSON) {
		t.Fatalf("SummaryPayload diverged between standalone and MVC:\nstand=%s\nmvc=%s", string(standSumJSON), string(mvcSumJSON))
	}

	b := standSrv.Book
	if b.Pillar1Capital == nil ||
		b.TotalPillar1CapitalMinor != b.Pillar1Capital.SBMCapitalMinor+b.DRCCapitalChargeMinor+b.RRAOCapitalChargeMinor ||
		b.DRCCapitalChargeMinor <= 0 ||
		b.RRAOCapitalChargeMinor != 115_000_00 ||
		b.TotalPillar1CapitalMinor != mvcTreasury.Book.TotalPillar1CapitalMinor {
		t.Fatalf("unexpected Unified Pillar-1 capital metrics: total=%d sbm=%d drc=%d rrao=%d",
			b.TotalPillar1CapitalMinor, b.Pillar1Capital.SBMCapitalMinor, b.DRCCapitalChargeMinor, b.RRAOCapitalChargeMinor)
	}
	parsedCredit, err := ledger.ParseCamt054V08XML([]byte(b.Camt054CreditXML))
	if err != nil || len(parsedCredit.Notifications) != 1 || len(parsedCredit.Notifications[0].Entries) != 2 {
		t.Fatalf("ParseCamt054V08XML(credit) failed: doc=%+v err=%v", parsedCredit, err)
	}
	parsedDebit, err := ledger.ParseCamt054V08XML([]byte(b.Camt054DebitXML))
	if err != nil || len(parsedDebit.Notifications) != 1 || len(parsedDebit.Notifications[0].Entries) != 3 {
		t.Fatalf("ParseCamt054V08XML(debit) failed: doc=%+v err=%v", parsedDebit, err)
	}
	if b.IntradayLiquidityLadder == nil ||
		b.ClosingAvailableMinor != 21_800_000_00 ||
		b.PeakIntradayUsageMinor != 10_700_000_00 ||
		b.MaxNetNegativeCumulativeMinor != -10_700_000_00 {
		t.Fatalf("unexpected BCBS 248 intraday liquidity ladder: closing=%d peak=%d maxNeg=%d",
			b.ClosingAvailableMinor, b.PeakIntradayUsageMinor, b.MaxNetNegativeCumulativeMinor)
	}
	if !b.VectorizedSQLParityOK ||
		b.VectorizedGroupByRowCount != 3 ||
		b.VectorizedHashJoinRowCount != 63 ||
		b.WindowExcludePeerSumBps != 86 ||
		!strings.Contains(b.RowValueSeekExplainStep, "idx_fx_deals_status_corridor") ||
		b.RowValueSeekDealCount != 3 {
		t.Fatalf("unexpected SQLite v0.13.0 metrics: parity=%t grp=%d join=%d win=%d seek=%q (%d)",
			b.VectorizedSQLParityOK, b.VectorizedGroupByRowCount, b.VectorizedHashJoinRowCount,
			b.WindowExcludePeerSumBps, b.RowValueSeekExplainStep, b.RowValueSeekDealCount)
	}
	if !b.FROSTCustodianQuorumOK || !b.FROSTShareRefreshOK ||
		!b.SPDZMACVerifiedOK || b.SPDZGrossExposureMinor != 2_500_000_00 || b.SPDZHHIBps != 3728 ||
		b.PSIMatchedUETRCount != 3 || len(b.PSIMatchedUETRs) != 3 {
		t.Fatalf("unexpected FROST / SPDZ / ECDH-PSI metrics: frost=(%t,%t) spdz=(%t,%d,%d) psi=%v",
			b.FROSTCustodianQuorumOK, b.FROSTShareRefreshOK,
			b.SPDZMACVerifiedOK, b.SPDZGrossExposureMinor, b.SPDZHHIBps, b.PSIMatchedUETRs)
	}

	// 2. Probe HTTP GET /treasury/pillar1-and-intraday on both standalone & MVC, WS treasury.pillar1_intraday, and TCP FXTK PIL1.
	standHTTPResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/pillar1-and-intraday")
	if err != nil {
		t.Fatalf("standalone GET /treasury/pillar1-and-intraday: %v", err)
	}
	standHTTPBytes, _ := io.ReadAll(standHTTPResp.Body)
	_ = standHTTPResp.Body.Close()

	mvcHTTPResp, err := http.Get(mvcHTTPSrv.URL + "/treasury/pillar1-and-intraday")
	if err != nil {
		t.Fatalf("mvc GET /treasury/pillar1-and-intraday: %v", err)
	}
	mvcHTTPBytes, _ := io.ReadAll(mvcHTTPResp.Body)
	_ = mvcHTTPResp.Body.Close()

	if standHTTPResp.StatusCode != http.StatusOK || mvcHTTPResp.StatusCode != http.StatusOK ||
		string(bytes.TrimSpace(standHTTPBytes)) != string(bytes.TrimSpace(mvcHTTPBytes)) {
		t.Fatalf("HTTP /treasury/pillar1-and-intraday mismatch: stand=%d mvc=%d", standHTTPResp.StatusCode, mvcHTTPResp.StatusCode)
	}

	wsCli, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsReply, err := wsCli.Call(ctx, "treasury.pillar1_intraday", map[string]any{"probe": "v160"})
	_ = wsCli.Close(unified.CloseNormalClosure, "ok")
	wsReplyJSON, _ := json.Marshal(wsReply)
	if err != nil ||
		!strings.Contains(string(wsReplyJSON), `"frost_custodian_quorum_ok":true`) ||
		!strings.Contains(string(wsReplyJSON), `"spdz_mac_verified_ok":true`) ||
		!strings.Contains(string(wsReplyJSON), `"psi_matched_uetr_count":3`) {
		t.Fatalf("WS treasury.pillar1_intraday mismatch: err=%v raw=%s", err, string(wsReplyJSON))
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = tcpConn.Write([]byte("FXTK PIL1\n"))
	tcpLine, err := bufio.NewReader(tcpConn).ReadString('\n')
	_ = tcpConn.Close()
	if err != nil ||
		!strings.Contains(tcpLine, `"wire_magic":"FXTK"`) ||
		!strings.Contains(tcpLine, `"total_pillar1_capital_minor":169215955`) ||
		!strings.Contains(tcpLine, `"frost_custodian_quorum_ok":true`) ||
		!strings.Contains(tcpLine, `"spdz_mac_verified_ok":true`) ||
		!strings.Contains(tcpLine, `"psi_matched_uetr_count":3`) {
		t.Fatalf("TCP FXTK PIL1 failed: err=%v line=%q", err, tcpLine)
	}

	// 3. End-to-End Auth v0.12.0 SCIM 2.0 Provisioning + RFC 7644 Filter + PatchOp(active:false) -> SSF/RISC session-revoked SET -> immediate 401 denial!
	spcResp, err := http.Get(mvcHTTPSrv.URL + "/scim/v2/ServiceProviderConfig")
	if err != nil {
		t.Fatalf("GET /scim/v2/ServiceProviderConfig: %v", err)
	}
	spcRaw, _ := io.ReadAll(spcResp.Body)
	_ = spcResp.Body.Close()
	if spcResp.StatusCode != http.StatusOK || !strings.Contains(string(spcRaw), `"patch":{"supported":true}`) {
		t.Fatalf("unexpected ServiceProviderConfig: %d %s", spcResp.StatusCode, string(spcRaw))
	}

	// Provision a second spot FX dealer (marcus.chen) via POST /scim/v2/Users and add to a Spot Desk SCIM Group via POST /scim/v2/Groups.
	marcusBody := `{
		"schemas": ["urn:ietf:params:scim:schemas:core:2.0:User", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],
		"userName": "marcus.chen",
		"displayName": "Marcus Chen",
		"active": true,
		"emails": [{"value": "marcus.chen@treasury.rawgo.local", "type": "work", "primary": true}],
		"roles": [{"value": "spot_fx_dealer", "primary": true}],
		"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User": {
			"employeeNumber": "FX-0104",
			"department": "G10-FX-Treasury",
			"organization": "RawGo Global Bank N.A."
		}
	}`
	createUserReq, _ := http.NewRequest(http.MethodPost, mvcHTTPSrv.URL+"/scim/v2/Users", strings.NewReader(marcusBody))
	createUserReq.Header.Set("Content-Type", auth.SCIMMediaType)
	createUserResp, err := http.DefaultClient.Do(createUserReq)
	if err != nil {
		t.Fatalf("POST /scim/v2/Users (marcus.chen): %v", err)
	}
	createUserRaw, _ := io.ReadAll(createUserResp.Body)
	_ = createUserResp.Body.Close()
	if createUserResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from POST /scim/v2/Users, got %d (%s)", createUserResp.StatusCode, string(createUserRaw))
	}
	var marcusUser auth.SCIMUser
	if err := json.Unmarshal(createUserRaw, &marcusUser); err != nil || marcusUser.ID == "" {
		t.Fatalf("decode marcus SCIMUser: %v (%s)", err, string(createUserRaw))
	}
	marcusETag := createUserResp.Header.Get("ETag")

	spotGrpBody := fmt.Sprintf(`{"schemas":[%q],"displayName":"G10-FX-Spot-Dealers","members":[{"value":%q,"display":"Marcus Chen"}]}`,
		auth.SCIMSchemaGroup, marcusUser.ID)
	createGrpReq, _ := http.NewRequest(http.MethodPost, mvcHTTPSrv.URL+"/scim/v2/Groups", strings.NewReader(spotGrpBody))
	createGrpReq.Header.Set("Content-Type", auth.SCIMMediaType)
	createGrpResp, err := http.DefaultClient.Do(createGrpReq)
	if err != nil {
		t.Fatalf("POST /scim/v2/Groups: %v", err)
	}
	_, _ = io.Copy(io.Discard, createGrpResp.Body)
	_ = createGrpResp.Body.Close()
	if createGrpResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from POST /scim/v2/Groups, got %d", createGrpResp.StatusCode)
	}

	// RFC 7644 §3.4.2.2 Filter AST query for active treasury dealers with complex valuePath + EnterpriseUser extension!
	scimFilter := `active eq true and emails[type eq "work" and value ew "@treasury.rawgo.local"] and urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department eq "G10-FX-Treasury"`
	filterResp, err := http.Get(mvcHTTPSrv.URL + "/scim/v2/Users?filter=" + url.QueryEscape(scimFilter) + "&sortBy=userName&sortOrder=ascending")
	if err != nil {
		t.Fatalf("GET /scim/v2/Users?filter=...: %v", err)
	}
	filterRaw, _ := io.ReadAll(filterResp.Body)
	_ = filterResp.Body.Close()
	var listOut auth.SCIMListResponse
	if filterResp.StatusCode != http.StatusOK || json.Unmarshal(filterRaw, &listOut) != nil || listOut.TotalResults != 2 {
		t.Fatalf("expected 2 active G10-FX-Treasury dealers from SCIM filter, got status=%d total=%d body=%s",
			filterResp.StatusCode, listOut.TotalResults, string(filterRaw))
	}

	// Mint active OAuth Bearer tokens for both SCIM-provisioned dealers (elena.vance and marcus.chen) and verify 200 OK continuous access!
	elenaToken, err := mvcTreasury.IssueDealerSessionToken(ctx, "elena.vance@treasury.rawgo.local")
	if err != nil {
		t.Fatalf("IssueDealerSessionToken(elena): %v", err)
	}
	marcusToken, err := mvcTreasury.IssueDealerSessionToken(ctx, "marcus.chen@treasury.rawgo.local")
	if err != nil {
		t.Fatalf("IssueDealerSessionToken(marcus): %v", err)
	}

	checkDealerSession := func(bearer string) (int, string, string) {
		req, _ := http.NewRequest(http.MethodGet, mvcHTTPSrv.URL+"/api/treasury/dealer/session", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("GET /api/treasury/dealer/session: %v", dErr)
		}
		raw, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		return res.StatusCode, res.Header.Get("WWW-Authenticate"), string(raw)
	}

	if code, _, body := checkDealerSession(elenaToken); code != http.StatusOK || !strings.Contains(body, `"subject":"elena.vance"`) {
		t.Fatalf("expected 200 OK for active elena.vance session, got %d (%s)", code, body)
	}
	if code, _, body := checkDealerSession(marcusToken); code != http.StatusOK || !strings.Contains(body, `"subject":"marcus.chen"`) {
		t.Fatalf("expected 200 OK for active marcus.chen session, got %d (%s)", code, body)
	}

	// Stale ETag on SCIM PatchOp MUST be rejected with 412 Precondition Failed.
	patchDeactivate := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}`
	staleReq, _ := http.NewRequest(http.MethodPatch, mvcHTTPSrv.URL+"/scim/v2/Users/"+mvcTreasury.ElenaSCIMUserID, strings.NewReader(patchDeactivate))
	staleReq.Header.Set("Content-Type", auth.SCIMMediaType)
	staleReq.Header.Set("If-Match", `W/"stale-etag"`)
	staleResp, err := http.DefaultClient.Do(staleReq)
	if err != nil {
		t.Fatalf("stale PATCH /scim/v2/Users: %v", err)
	}
	_, _ = io.Copy(io.Discard, staleResp.Body)
	_ = staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 Precondition Failed on stale ETag, got %d", staleResp.StatusCode)
	}

	// Valid RFC 7644 SCIM PatchOp deactivating elena.vance -> automatically emits signed RFC 8417 session-revoked SET!
	deactReq, _ := http.NewRequest(http.MethodPatch, mvcHTTPSrv.URL+"/scim/v2/Users/"+mvcTreasury.ElenaSCIMUserID, strings.NewReader(patchDeactivate))
	deactReq.Header.Set("Content-Type", auth.SCIMMediaType)
	deactReq.Header.Set("If-Match", mvcTreasury.ElenaSCIMETag)
	deactResp, err := http.DefaultClient.Do(deactReq)
	if err != nil {
		t.Fatalf("PATCH /scim/v2/Users (elena active=false): %v", err)
	}
	deactRaw, _ := io.ReadAll(deactResp.Body)
	_ = deactResp.Body.Close()
	var patchedElena auth.SCIMUser
	if deactResp.StatusCode != http.StatusOK || json.Unmarshal(deactRaw, &patchedElena) != nil || patchedElena.Active {
		t.Fatalf("expected 200 OK with active=false from SCIM PatchOp, got %d (%s)", deactResp.StatusCode, string(deactRaw))
	}

	// Fetch SSF transmitter public JWK from /ssf/jwks.json and poll RFC 8936 /ssf/poll to cryptographically verify the emitted secevent+jwt!
	jwksResp, err := http.Get(mvcHTTPSrv.URL + "/ssf/jwks.json")
	if err != nil {
		t.Fatalf("GET /ssf/jwks.json: %v", err)
	}
	jwksRaw, _ := io.ReadAll(jwksResp.Body)
	_ = jwksResp.Body.Close()
	var jwksDoc struct {
		Keys []map[string]any `json:"keys"`
	}
	if jwksResp.StatusCode != http.StatusOK || json.Unmarshal(jwksRaw, &jwksDoc) != nil || len(jwksDoc.Keys) == 0 {
		t.Fatalf("unexpected /ssf/jwks.json: %d %s", jwksResp.StatusCode, string(jwksRaw))
	}

	pollResp, err := http.Post(mvcHTTPSrv.URL+"/ssf/poll", "application/json", strings.NewReader(`{"returnImmediately":true}`))
	if err != nil {
		t.Fatalf("POST /ssf/poll: %v", err)
	}
	pollRaw, _ := io.ReadAll(pollResp.Body)
	_ = pollResp.Body.Close()
	var pollOut auth.SSFPollResponse
	if pollResp.StatusCode != http.StatusOK || json.Unmarshal(pollRaw, &pollOut) != nil || len(pollOut.Sets) == 0 {
		t.Fatalf("expected emitted SETs in /ssf/poll, got %d (%s)", pollResp.StatusCode, string(pollRaw))
	}

	var ackJTIs []string
	foundElenaSessionRevoked := false
	for jti, rawSET := range pollOut.Sets {
		ackJTIs = append(ackJTIs, jti)
		verifiedSET, vErr := auth.VerifySecurityEventToken(rawSET, auth.SETVerifyOptions{
			VerificationKey:  jwksDoc.Keys[0],
			ExpectedIssuer:   mvcHTTPSrv.URL,
			ExpectedAudience: mvcHTTPSrv.URL,
			AllowExpClaim:    false,
		})
		if vErr != nil {
			t.Fatalf("VerifySecurityEventToken(%s) failed: %v", jti, vErr)
		}
		if revPayload, ok := verifiedSET.Events[auth.CAEPEventSessionRevoked]; ok {
			if uName, _ := revPayload["userName"].(string); uName == "elena.vance" {
				foundElenaSessionRevoked = true
			}
		}
		if _, hasDisabled := verifiedSET.Events[auth.RISCEventAccountDisabled]; !hasDisabled {
			t.Fatalf("expected RISC account-disabled alongside session-revoked in SET %+v", verifiedSET.Events)
		}
	}
	if !foundElenaSessionRevoked {
		t.Fatalf("expected session-revoked SET for elena.vance, got %+v", pollOut.Sets)
	}

	// Acknowledge polled SETs and verify queue drains cleanly.
	ackBody, _ := json.Marshal(map[string]any{"ack": ackJTIs, "returnImmediately": true})
	ackResp, err := http.Post(mvcHTTPSrv.URL+"/ssf/poll", "application/json", bytes.NewReader(ackBody))
	if err != nil {
		t.Fatalf("POST /ssf/poll (ack): %v", err)
	}
	ackRaw, _ := io.ReadAll(ackResp.Body)
	_ = ackResp.Body.Close()
	var ackOut auth.SSFPollResponse
	if ackResp.StatusCode != http.StatusOK || json.Unmarshal(ackRaw, &ackOut) != nil || len(ackOut.Sets) != 0 {
		t.Fatalf("expected 0 remaining SETs after ack, got %d (%s)", ackResp.StatusCode, string(ackRaw))
	}

	// Immediately after SCIM PatchOp(active:false), elena.vance's unexpired Bearer token MUST be denied with 401 Unauthorized,
	// while marcus.chen's active Bearer token continues to succeed with 200 OK!
	elenaCode, elenaWWWAuth, elenaBody := checkDealerSession(elenaToken)
	if elenaCode != http.StatusUnauthorized || !strings.Contains(elenaWWWAuth, "caep_session_revoked") {
		t.Fatalf("expected 401 Unauthorized (caep_session_revoked) for deactivated elena.vance, got code=%d www=%q body=%s",
			elenaCode, elenaWWWAuth, elenaBody)
	}
	if mCode, _, mBody := checkDealerSession(marcusToken); mCode != http.StatusOK {
		t.Fatalf("expected unaffected dealer marcus.chen to remain 200 OK, got %d (%s)", mCode, mBody)
	}

	// Deactivating marcus.chen via SCIM PatchOp immediately revokes his session as well!
	deactMarcusReq, _ := http.NewRequest(http.MethodPatch, mvcHTTPSrv.URL+"/scim/v2/Users/"+marcusUser.ID, strings.NewReader(patchDeactivate))
	deactMarcusReq.Header.Set("Content-Type", auth.SCIMMediaType)
	deactMarcusReq.Header.Set("If-Match", marcusETag)
	deactMarcusResp, err := http.DefaultClient.Do(deactMarcusReq)
	if err != nil {
		t.Fatalf("PATCH /scim/v2/Users (marcus active=false): %v", err)
	}
	_, _ = io.Copy(io.Discard, deactMarcusResp.Body)
	_ = deactMarcusResp.Body.Close()
	if deactMarcusResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from marcus SCIM PatchOp, got %d", deactMarcusResp.StatusCode)
	}
	if mCodeAfter, mWWWAfter, mBodyAfter := checkDealerSession(marcusToken); mCodeAfter != http.StatusUnauthorized || !strings.Contains(mWWWAfter, "caep_session_revoked") {
		t.Fatalf("expected 401 Unauthorized (caep_session_revoked) for deactivated marcus.chen, got code=%d www=%q body=%s",
			mCodeAfter, mWWWAfter, mBodyAfter)
	}
}

func TestGlobalFXTreasuryV170UnificationStandaloneMVCParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone"), filepath.Join("resources", "views"))
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(ctx) }()

	var mvcTreasury *FXTreasuryMVCApp
	mvcHTTPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.Handler().ServeHTTP(w, r)
	}))
	defer mvcHTTPSrv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc"), mvcHTTPSrv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	assertPOSTParity := func(label string, body string) standalone.V170TreasuryUnificationReport {
		t.Helper()
		standResp, err := http.Post("http://"+standSrv.Addr()+"/api/treasury/v170-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST standalone /api/treasury/v170-unification: %v", label, err)
		}
		standRaw, _ := io.ReadAll(standResp.Body)
		_ = standResp.Body.Close()
		if standResp.StatusCode != http.StatusOK {
			t.Fatalf("%s standalone status=%d body=%s", label, standResp.StatusCode, string(standRaw))
		}

		mvcResp, err := http.Post(mvcHTTPSrv.URL+"/api/treasury/v170-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST mvc /api/treasury/v170-unification: %v", label, err)
		}
		mvcRaw, _ := io.ReadAll(mvcResp.Body)
		_ = mvcResp.Body.Close()
		if mvcResp.StatusCode != http.StatusOK {
			t.Fatalf("%s mvc status=%d body=%s", label, mvcResp.StatusCode, string(mvcRaw))
		}

		var standRep, mvcRep standalone.V170TreasuryUnificationReport
		if err := json.Unmarshal(standRaw, &standRep); err != nil {
			t.Fatalf("%s decode standalone typed report: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcRep); err != nil {
			t.Fatalf("%s decode mvc typed report: %v", label, err)
		}
		if standRep.Mode != "standalone" || mvcRep.Mode != "mvc" {
			t.Fatalf("%s expected modes standalone vs mvc, got %q vs %q", label, standRep.Mode, mvcRep.Mode)
		}
		if !standRep.AllInvariantsVerified || standRep.AuditDigestSHA256 == "" || standRep.AuditDigestSHA256 != mvcRep.AuditDigestSHA256 {
			t.Fatalf("%s invariants or audit digest failed: stand=%t/%s mvc=%t/%s",
				label, standRep.AllInvariantsVerified, standRep.AuditDigestSHA256, mvcRep.AllInvariantsVerified, mvcRep.AuditDigestSHA256)
		}
		normMVC := mvcRep
		normMVC.Mode = standRep.Mode
		if !reflect.DeepEqual(standRep, normMVC) {
			t.Fatalf("%s typed V170TreasuryUnificationReport diverged between standalone and MVC", label)
		}

		var standAST, mvcAST map[string]any
		if err := json.Unmarshal(standRaw, &standAST); err != nil {
			t.Fatalf("%s decode standalone JSON AST: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcAST); err != nil {
			t.Fatalf("%s decode mvc JSON AST: %v", label, err)
		}
		mvcAST["mode"] = standAST["mode"]
		if !reflect.DeepEqual(standAST, mvcAST) {
			t.Fatalf("%s raw JSON AST diverged between standalone and MVC", label)
		}
		return standRep
	}

	// 1. Default POST {} parity + key v1.7.0 subsystem checks across all 4 pillars.
	defRep := assertPOSTParity("default-post", `{}`)
	if len(defRep.BaselAndSettlement.IRRBB.Scenarios) != 6 ||
		defRep.BaselAndSettlement.IRRBB.OutlierBreached ||
		!defRep.BaselAndSettlement.LCR.Compliant ||
		defRep.BaselAndSettlement.LCR.LCRBps < ledger.LCRMinimumComplianceBps ||
		!defRep.BaselAndSettlement.NSFR.Compliant ||
		defRep.BaselAndSettlement.NSFR.NSFRBps < ledger.NSFRMinimumComplianceBps ||
		defRep.BaselAndSettlement.Pacs009V10.Namespace != ledger.ISO20022Pacs009V10Namespace ||
		!defRep.BaselAndSettlement.Pacs009V10.TrialBalanceOK ||
		!defRep.MicrostructureAndAuctions.IcebergReplenished ||
		defRep.MicrostructureAndAuctions.STPTriggeredCount != 1 ||
		defRep.MicrostructureAndAuctions.DealerCapTrimmedUnits <= 0 ||
		!defRep.MicrostructureAndAuctions.VCGVerification.IncentiveCompatible ||
		len(defRep.LakehouseAndAnalytics.AsofAlignedRows) != 4 ||
		!defRep.LakehouseAndAnalytics.AsofVectorizedParityOK ||
		defRep.LakehouseAndAnalytics.ParquetRowGroupsScanned != 1 ||
		defRep.LakehouseAndAnalytics.Roaring64IntersectionCount != 1502 ||
		!defRep.LakehouseAndAnalytics.WALPostRepairExactMatch ||
		defRep.ZeroTrustPQAndPrivacy.CompositeAlgorithm != string(auth.AlgMLDSA65Ed25519) ||
		!defRep.ZeroTrustPQAndPrivacy.CompositeJWTAndDPoPOK ||
		defRep.ZeroTrustPQAndPrivacy.HPKEEncapsulatedKeyBytes != 1120 ||
		!defRep.ZeroTrustPQAndPrivacy.ORAMObliviousReadsOK ||
		!defRep.ZeroTrustPQAndPrivacy.RDPBudgetCompliant {
		t.Fatalf("unexpected default v1.7.0 report metrics: %+v", defRep)
	}

	// 2. Parameterized POST body parity (exercising dynamic live execution on both standalone and MVC!).
	customRep := assertPOSTParity("custom-post", `{"portfolio_id":"PARITY-V170-ALM","pacs009_cover_minor":3250000000,"target_sweep_qty":2200000,"parquet_target_tick_id":2051,"privacy_delta":0.000001}`)
	if customRep.Request.PortfolioID != "PARITY-V170-ALM" ||
		customRep.BaselAndSettlement.Pacs009V10.TotalSettledMinor != 32_500_000_00 ||
		customRep.MicrostructureAndAuctions.VWAPSweep.FilledQty != 2_200_000 {
		t.Fatalf("unexpected parameterized v1.7.0 report metrics: %+v", customRep)
	}

	// 3. GET /treasury/summary byte-for-byte JSON parity including all v1.7.0 summary fields.
	standSumResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET standalone /treasury/summary: %v", err)
	}
	standSumRaw, _ := io.ReadAll(standSumResp.Body)
	_ = standSumResp.Body.Close()

	mvcSumResp, err := http.Get(mvcHTTPSrv.URL + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET mvc /treasury/summary: %v", err)
	}
	mvcSumRaw, _ := io.ReadAll(mvcSumResp.Body)
	_ = mvcSumResp.Body.Close()

	if string(bytes.TrimSpace(standSumRaw)) != string(bytes.TrimSpace(mvcSumRaw)) ||
		!strings.Contains(string(standSumRaw), `"v170_all_invariants_verified":true`) ||
		!strings.Contains(string(standSumRaw), `"pq_composite_jwt_dpop_ok":true`) {
		t.Fatalf("GET /treasury/summary parity failed:\nstand=%s\nmvc=%s", string(standSumRaw), string(mvcSumRaw))
	}

	// 4. WebSocket treasury.v170_unification & TCP FXTK V170 multiprotocol parity against MVC.
	wsCli, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsEnv, err := wsCli.Call(ctx, "treasury.v170_unification", map[string]any{})
	_ = wsCli.Close(unified.CloseNormalClosure, "ok")
	if err != nil {
		t.Fatalf("WS treasury.v170_unification: %v", err)
	}
	var wsRep standalone.V170TreasuryUnificationReport
	if err := json.Unmarshal(wsEnv.Payload, &wsRep); err != nil || !reflect.DeepEqual(wsRep, defRep) {
		t.Fatalf("WS treasury.v170_unification diverged from HTTP report: err=%v", err)
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = tcpConn.Write([]byte("FXTK V170\n"))
	tcpLine, err := bufio.NewReader(tcpConn).ReadBytes('\n')
	_ = tcpConn.Close()
	if err != nil {
		t.Fatalf("Read FXTK V170 TCP line: %v", err)
	}
	wantTCP, _ := json.Marshal(standalone.V170TCPPayload(mvcTreasury.Book))
	if string(bytes.TrimSpace(tcpLine)) != string(wantTCP) {
		t.Fatalf("FXTK V170 TCP payload diverged:\ngot =%s\nwant=%s", string(bytes.TrimSpace(tcpLine)), string(wantTCP))
	}

	// 5. External /usr/bin/sqlite3 PRAGMA integrity_check compatibility on MVC blotter after v0.14.0 ASOF tables.
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, mvcTreasury.SQLitePath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on MVC blotter: err=%v out=%q", cmdErr, string(out))
		}
	}
}

func TestGlobalFXTreasuryV180UnificationStandaloneMVCParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone"), filepath.Join("resources", "views"))
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(ctx) }()

	var mvcTreasury *FXTreasuryMVCApp
	mvcHTTPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.Handler().ServeHTTP(w, r)
	}))
	defer mvcHTTPSrv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc"), mvcHTTPSrv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	assertPOSTParity := func(label string, body string) standalone.V180TreasuryUnificationReport {
		t.Helper()
		standResp, err := http.Post("http://"+standSrv.Addr()+"/api/treasury/v180-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST standalone /api/treasury/v180-unification: %v", label, err)
		}
		standRaw, _ := io.ReadAll(standResp.Body)
		_ = standResp.Body.Close()
		if standResp.StatusCode != http.StatusOK {
			t.Fatalf("%s standalone status=%d body=%s", label, standResp.StatusCode, string(standRaw))
		}

		mvcResp, err := http.Post(mvcHTTPSrv.URL+"/api/treasury/v180-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST mvc /api/treasury/v180-unification: %v", label, err)
		}
		mvcRaw, _ := io.ReadAll(mvcResp.Body)
		_ = mvcResp.Body.Close()
		if mvcResp.StatusCode != http.StatusOK {
			t.Fatalf("%s mvc status=%d body=%s", label, mvcResp.StatusCode, string(mvcRaw))
		}

		var standRep, mvcRep standalone.V180TreasuryUnificationReport
		if err := json.Unmarshal(standRaw, &standRep); err != nil {
			t.Fatalf("%s decode standalone typed report: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcRep); err != nil {
			t.Fatalf("%s decode mvc typed report: %v", label, err)
		}
		if standRep.Mode != "standalone" || mvcRep.Mode != "mvc" {
			t.Fatalf("%s expected modes standalone vs mvc, got %q vs %q", label, standRep.Mode, mvcRep.Mode)
		}
		if !standRep.AllInvariantsVerified || standRep.AuditDigestSHA256 == "" || standRep.AuditDigestSHA256 != mvcRep.AuditDigestSHA256 {
			t.Fatalf("%s invariants or audit digest failed: stand=%t/%s mvc=%t/%s",
				label, standRep.AllInvariantsVerified, standRep.AuditDigestSHA256, mvcRep.AllInvariantsVerified, mvcRep.AuditDigestSHA256)
		}
		normMVC := mvcRep
		normMVC.Mode = standRep.Mode
		if !reflect.DeepEqual(standRep, normMVC) {
			t.Fatalf("%s typed V180TreasuryUnificationReport diverged between standalone and MVC", label)
		}

		var standAST, mvcAST map[string]any
		if err := json.Unmarshal(standRaw, &standAST); err != nil {
			t.Fatalf("%s decode standalone JSON AST: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcAST); err != nil {
			t.Fatalf("%s decode mvc JSON AST: %v", label, err)
		}
		mvcAST["mode"] = standAST["mode"]
		if !reflect.DeepEqual(standAST, mvcAST) {
			t.Fatalf("%s raw JSON AST diverged between standalone and MVC", label)
		}
		return standRep
	}

	// 1. Default POST {} parity + key v1.8.0 subsystem checks across all 4 Wave-8 pillars.
	defRep := assertPOSTParity("default-post-v180", `{}`)
	if defRep.BaselNettingAndCamt053.SACVA == nil ||
		defRep.BaselNettingAndCamt053.SACVA.TotalSACVACapitalMinor <= 0 ||
		defRep.BaselNettingAndCamt053.SACVAHedgeSavedMinor <= 0 ||
		defRep.BaselNettingAndCamt053.SMAOpRisk == nil ||
		defRep.BaselNettingAndCamt053.SMAOpRisk.ORCMinor <= 0 ||
		!defRep.BaselNettingAndCamt053.MultilateralNettingPlan.CirculationReport.ComplementarySlacknessVerified ||
		defRep.BaselNettingAndCamt053.MultilateralNettingPlan.CompressionBps <= 5000 ||
		!defRep.BaselNettingAndCamt053.Camt053V10.ThreeWayReconciled ||
		defRep.BaselNettingAndCamt053.Camt053V10.UnmatchedCount != 0 ||
		defRep.LakehouseGraphAndSuccinct.MergeAffectedRows != 4 ||
		!defRep.LakehouseGraphAndSuccinct.MorselParityVerified ||
		defRep.LakehouseGraphAndSuccinct.PGQMinFeePath == nil ||
		defRep.LakehouseGraphAndSuccinct.PGQMinFeePath.TotalFeeBps != 6 ||
		defRep.LakehouseGraphAndSuccinct.CubeFullCuboids != 8 ||
		!defRep.LakehouseGraphAndSuccinct.WaveletFMExtractVerified ||
		!defRep.LakehouseGraphAndSuccinct.LOUDSTopologyVerified ||
		!defRep.ZeroTrustAndSupplyChain.TransitDualPQVerifiedOK ||
		!defRep.ZeroTrustAndSupplyChain.CedarRefactorEquivalent ||
		!defRep.ZeroTrustAndSupplyChain.TLogInclusionVerified ||
		!defRep.ZeroTrustAndSupplyChain.TLogConsistencyVerified ||
		!defRep.ZeroTrustAndSupplyChain.PRFWrapRotateUnwrapExactOK ||
		!defRep.ZeroTrustAndSupplyChain.RARTransactionVerifiedOK ||
		!defRep.ZeroTrustAndSupplyChain.CAEPRevocationEnforcedOK ||
		!defRep.ZeroTrustAndSupplyChain.SelectiveMerkleVerifiedOK ||
		defRep.MechanicalSympathyAndRaptor.DiamondBarrierOrderViolations != 0 ||
		!defRep.MechanicalSympathyAndRaptor.STMAlwaysInvariantEnforced ||
		!defRep.MechanicalSympathyAndRaptor.RaptorExactBlockRecovered {
		t.Fatalf("unexpected default v1.8.0 report metrics: %+v", defRep)
	}

	// 2. GET /api/treasury/v180-unification + headerless CSRF-exempt POST on MVC.
	standGetResp, err := http.Get("http://" + standSrv.Addr() + "/api/treasury/v180-unification")
	if err != nil {
		t.Fatalf("GET standalone /api/treasury/v180-unification: %v", err)
	}
	standGetRaw, _ := io.ReadAll(standGetResp.Body)
	_ = standGetResp.Body.Close()

	mvcGetResp, err := http.Get(mvcHTTPSrv.URL + "/api/treasury/v180-unification")
	if err != nil {
		t.Fatalf("GET mvc /api/treasury/v180-unification: %v", err)
	}
	mvcGetRaw, _ := io.ReadAll(mvcGetResp.Body)
	_ = mvcGetResp.Body.Close()

	barePostReq, _ := http.NewRequest(http.MethodPost, mvcHTTPSrv.URL+"/api/treasury/v180-unification", nil)
	barePostResp, err := http.DefaultClient.Do(barePostReq)
	if err != nil {
		t.Fatalf("bare POST mvc /api/treasury/v180-unification: %v", err)
	}
	barePostRaw, _ := io.ReadAll(barePostResp.Body)
	_ = barePostResp.Body.Close()
	if barePostResp.StatusCode != http.StatusOK || string(bytes.TrimSpace(barePostRaw)) != string(bytes.TrimSpace(mvcGetRaw)) {
		t.Fatalf("CSRF-exempt bare POST vs GET mismatch on MVC: status=%d\nPOST=%s\nGET=%s",
			barePostResp.StatusCode, string(barePostRaw), string(mvcGetRaw))
	}
	if !strings.Contains(string(standGetRaw), `"version":"v1.8.0"`) {
		t.Fatalf("unexpected standalone GET /api/treasury/v180-unification body: %s", string(standGetRaw))
	}

	// 3. Parameterized POST body parity (exercising dynamic live execution on both standalone and MVC!).
	customRep := assertPOSTParity("custom-post-v180", `{"portfolio_id":"PARITY-V180-DESK","nostro_funding_cost_bps":24,"trader_wire_limit_usd_minor":4000000000,"raptor_erasure_loss_percent":50}`)
	if customRep.Request.PortfolioID != "PARITY-V180-DESK" ||
		customRep.Request.NostroFundingCostBps != 24 ||
		customRep.Request.TraderWireLimitUSDMinor != 40_000_000_00 {
		t.Fatalf("unexpected parameterized v1.8.0 report metrics: %+v", customRep)
	}

	// 4. GET /treasury/summary byte-for-byte JSON parity including all v1.8.0 summary fields.
	standSumResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET standalone /treasury/summary: %v", err)
	}
	standSumRaw, _ := io.ReadAll(standSumResp.Body)
	_ = standSumResp.Body.Close()

	mvcSumResp, err := http.Get(mvcHTTPSrv.URL + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET mvc /treasury/summary: %v", err)
	}
	mvcSumRaw, _ := io.ReadAll(mvcSumResp.Body)
	_ = mvcSumResp.Body.Close()

	if string(bytes.TrimSpace(standSumRaw)) != string(bytes.TrimSpace(mvcSumRaw)) ||
		!strings.Contains(string(standSumRaw), `"v180_all_invariants_verified":true`) ||
		!strings.Contains(string(standSumRaw), `"raptor_50pct_erasure_recovered_ok":true`) {
		t.Fatalf("GET /treasury/summary v1.8.0 parity failed:\nstand=%s\nmvc=%s", string(standSumRaw), string(mvcSumRaw))
	}

	// 5. WebSocket treasury.v180_unification on /ws/treasury (both standalone and MVC!) & TCP FXTK V180 parity.
	standWS, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS standalone /ws/treasury: %v", err)
	}
	standWSEnv, err := standWS.Call(ctx, "treasury.v180_unification", map[string]any{})
	_ = standWS.Close(unified.CloseNormalClosure, "ok")
	if err != nil {
		t.Fatalf("standalone WS treasury.v180_unification: %v", err)
	}

	mvcWSURL := "ws://" + strings.TrimPrefix(mvcHTTPSrv.URL, "http://") + "/ws/treasury"
	mvcWS, err := unified.DialWS(ctx, mvcWSURL, unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS mvc /ws/treasury: %v", err)
	}
	mvcWSEnv, err := mvcWS.Call(ctx, "treasury.v180_unification", map[string]any{})
	_ = mvcWS.Close(unified.CloseNormalClosure, "ok")
	if err != nil {
		t.Fatalf("mvc WS treasury.v180_unification: %v", err)
	}

	var standWSRep, mvcWSRep standalone.V180TreasuryUnificationReport
	if err := json.Unmarshal(standWSEnv.Payload, &standWSRep); err != nil || !reflect.DeepEqual(standWSRep, defRep) {
		t.Fatalf("standalone WS treasury.v180_unification diverged from HTTP report: err=%v", err)
	}
	if err := json.Unmarshal(mvcWSEnv.Payload, &mvcWSRep); err != nil || mvcWSRep.Mode != "mvc" {
		t.Fatalf("mvc WS treasury.v180_unification decode failed: err=%v mode=%q", err, mvcWSRep.Mode)
	}
	mvcWSRep.Mode = standWSRep.Mode
	if !reflect.DeepEqual(standWSRep, mvcWSRep) {
		t.Fatalf("standalone <-> MVC WebSocket /ws/treasury treasury.v180_unification diverged")
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = tcpConn.Write([]byte("FXTK V180\n"))
	tcpLine, err := bufio.NewReader(tcpConn).ReadBytes('\n')
	_ = tcpConn.Close()
	if err != nil {
		t.Fatalf("Read FXTK V180 TCP line: %v", err)
	}
	wantTCP, _ := json.Marshal(standalone.V180TCPPayload(mvcTreasury.Book))
	if string(bytes.TrimSpace(tcpLine)) != string(wantTCP) {
		t.Fatalf("FXTK V180 TCP payload diverged:\ngot =%s\nwant=%s", string(bytes.TrimSpace(tcpLine)), string(wantTCP))
	}

	// 6. External /usr/bin/sqlite3 PRAGMA integrity_check compatibility on MVC blotter after v0.15.0 MERGE/Morsel/PGQ tables.
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, mvcTreasury.SQLitePath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on MVC blotter after v0.15.0: err=%v out=%q", cmdErr, string(out))
		}
	}
}

func TestGlobalFXTreasuryV1120UnificationStandaloneMVCParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone"), filepath.Join("resources", "views"))
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(ctx) }()

	var mvcTreasury *FXTreasuryMVCApp
	mvcHTTPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.Handler().ServeHTTP(w, r)
	}))
	defer mvcHTTPSrv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc"), mvcHTTPSrv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	if err := mvcTreasury.StartUnified(ctx); err != nil {
		t.Fatalf("mvcTreasury.StartUnified: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	assertPOSTParity := func(label string, body string) standalone.V1120TreasuryUnificationReport {
		t.Helper()
		standResp, err := http.Post("http://"+standSrv.Addr()+"/api/treasury/v1120-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST standalone /api/treasury/v1120-unification: %v", label, err)
		}
		standRaw, _ := io.ReadAll(standResp.Body)
		_ = standResp.Body.Close()
		if standResp.StatusCode != http.StatusOK {
			t.Fatalf("%s standalone status=%d body=%s", label, standResp.StatusCode, string(standRaw))
		}

		mvcResp, err := http.Post(mvcHTTPSrv.URL+"/api/treasury/v1120-unification", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST mvc /api/treasury/v1120-unification: %v", label, err)
		}
		mvcRaw, _ := io.ReadAll(mvcResp.Body)
		_ = mvcResp.Body.Close()
		if mvcResp.StatusCode != http.StatusOK {
			t.Fatalf("%s mvc status=%d body=%s", label, mvcResp.StatusCode, string(mvcRaw))
		}

		var standRep, mvcRep standalone.V1120TreasuryUnificationReport
		if err := json.Unmarshal(standRaw, &standRep); err != nil {
			t.Fatalf("%s decode standalone typed report: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcRep); err != nil {
			t.Fatalf("%s decode mvc typed report: %v", label, err)
		}
		if standRep.Mode != "standalone" || mvcRep.Mode != "mvc" || standRep.Version != "v1.12.0" {
			t.Fatalf("%s expected modes standalone vs mvc (v1.12.0), got %q/%q (%q)", label, standRep.Mode, mvcRep.Mode, standRep.Version)
		}
		if !standRep.AllInvariantsVerified || standRep.AuditDigestSHA256 == "" || standRep.AuditDigestSHA256 != mvcRep.AuditDigestSHA256 {
			t.Fatalf("%s invariants or audit digest failed: stand=%t/%s mvc=%t/%s",
				label, standRep.AllInvariantsVerified, standRep.AuditDigestSHA256, mvcRep.AllInvariantsVerified, mvcRep.AuditDigestSHA256)
		}
		normMVC := mvcRep
		normMVC.Mode = standRep.Mode
		if !reflect.DeepEqual(standRep, normMVC) {
			t.Fatalf("%s typed V1120TreasuryUnificationReport diverged between standalone and MVC", label)
		}

		var standAST, mvcAST map[string]any
		if err := json.Unmarshal(standRaw, &standAST); err != nil {
			t.Fatalf("%s decode standalone JSON AST: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcAST); err != nil {
			t.Fatalf("%s decode mvc JSON AST: %v", label, err)
		}
		mvcAST["mode"] = standAST["mode"]
		if !reflect.DeepEqual(standAST, mvcAST) {
			t.Fatalf("%s raw JSON AST diverged between standalone and MVC", label)
		}
		return standRep
	}

	// 1. Default POST {} parity + key v1.12.0 subsystem checks across all 4 Wave-9 pillars.
	defRep := assertPOSTParity("default-post-v1120", `{}`)
	if !defRep.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.ConvertedToBroadcast ||
		!defRep.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SkewDetected ||
		!defRep.SQLiteAQEIVMAndPivot.IVMSQLParityVerified ||
		!defRep.SQLiteAQEIVMAndPivot.PivotUnpivotRoundTripExact ||
		!defRep.SQLiteAQEIVMAndPivot.IntegrityCheckOK ||
		!defRep.LexiconESAAndSelfIndexCSA.FSTExactLookupOK ||
		len(defRep.LexiconESAAndSelfIndexCSA.FSTFuzzyLevenshteinHits) < 1 ||
		!defRep.LexiconESAAndSelfIndexCSA.ESALCEExactVerified ||
		!defRep.LexiconESAAndSelfIndexCSA.CSAExtractExactVerified ||
		!defRep.BendersBaselIRBDvP.CollateralPlan.BendersResult.ExtensiveFormVerified ||
		!defRep.BendersBaselIRBDvP.IRBBothShortfallAndExcessOK ||
		!defRep.BendersBaselIRBDvP.LeverageAndLargeExposures.AllLargeExposuresCompliant ||
		!defRep.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.CashTrialBalanceOK ||
		!defRep.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified ||
		!defRep.ZeroTrustGovernanceAnd2PC.PrivacyPassRedeemOK ||
		!defRep.ZeroTrustGovernanceAnd2PC.DBSCRefreshedCookieVerifiedOK ||
		!defRep.ZeroTrustGovernanceAnd2PC.PQHTTPSigVerifiedOK ||
		!defRep.ZeroTrustGovernanceAnd2PC.ACMETLSALPN01VerifiedOK ||
		defRep.ZeroTrustGovernanceAnd2PC.WAFBlockedSQLiStatus != http.StatusForbidden ||
		!defRep.ZeroTrustGovernanceAnd2PC.SLSAHermeticChainAllowed ||
		!defRep.ZeroTrustGovernanceAnd2PC.OSCALBundleVerifiedOK ||
		!defRep.ZeroTrustGovernanceAnd2PC.ShardSplitCutover.ParityVerified ||
		!defRep.ZeroTrustGovernanceAnd2PC.NetCalcStrictlyTighter ||
		!defRep.ZeroTrustGovernanceAnd2PC.NetCalcWithinWireSLABound {
		t.Fatalf("unexpected default v1.12.0 report metrics: %+v", defRep)
	}

	// 2. GET /api/treasury/v1120-unification + headerless CSRF-exempt POST on MVC (both HTTP server and UnifiedServer!).
	standGetResp, err := http.Get("http://" + standSrv.Addr() + "/api/treasury/v1120-unification")
	if err != nil {
		t.Fatalf("GET standalone /api/treasury/v1120-unification: %v", err)
	}
	standGetRaw, _ := io.ReadAll(standGetResp.Body)
	_ = standGetResp.Body.Close()

	mvcGetResp, err := http.Get(mvcHTTPSrv.URL + "/api/treasury/v1120-unification")
	if err != nil {
		t.Fatalf("GET mvc /api/treasury/v1120-unification: %v", err)
	}
	mvcGetRaw, _ := io.ReadAll(mvcGetResp.Body)
	_ = mvcGetResp.Body.Close()

	barePostReq, _ := http.NewRequest(http.MethodPost, "http://"+mvcTreasury.UnifiedAddr()+"/api/treasury/v1120-unification", nil)
	barePostResp, err := http.DefaultClient.Do(barePostReq)
	if err != nil {
		t.Fatalf("bare POST mvc UnifiedServer /api/treasury/v1120-unification: %v", err)
	}
	barePostRaw, _ := io.ReadAll(barePostResp.Body)
	_ = barePostResp.Body.Close()
	if barePostResp.StatusCode != http.StatusOK || string(bytes.TrimSpace(barePostRaw)) != string(bytes.TrimSpace(mvcGetRaw)) {
		t.Fatalf("CSRF-exempt bare POST vs GET mismatch on MVC UnifiedServer: status=%d\nPOST=%s\nGET=%s",
			barePostResp.StatusCode, string(barePostRaw), string(mvcGetRaw))
	}
	if !strings.Contains(string(standGetRaw), `"version":"v1.12.0"`) {
		t.Fatalf("unexpected standalone GET /api/treasury/v1120-unification body: %s", string(standGetRaw))
	}

	// 3. Parameterized POST body parity (exercising dynamic live execution on both standalone and MVC!).
	customRep := assertPOSTParity("custom-post-v1120", `{"portfolio_id":"PARITY-V1120-DESK","entity_id":"PARITY-SOV-BANK","total_collateral_budget_minor":14000000000,"tier1_capital_usd_minor":700000000000,"dvp_bond_quantity":28000000}`)
	if customRep.Request.PortfolioID != "PARITY-V1120-DESK" ||
		customRep.Request.EntityID != "PARITY-SOV-BANK" ||
		customRep.Request.TotalCollateralBudgetMinor != 140_000_000_00 ||
		customRep.Request.DvPBondQuantity != 28_000_000 {
		t.Fatalf("unexpected parameterized v1.12.0 report metrics: %+v", customRep)
	}

	// 4. GET /treasury/summary byte-for-byte JSON parity including all v1.12.0 summary fields.
	standSumResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET standalone /treasury/summary: %v", err)
	}
	standSumRaw, _ := io.ReadAll(standSumResp.Body)
	_ = standSumResp.Body.Close()

	mvcSumResp, err := http.Get(mvcHTTPSrv.URL + "/treasury/summary")
	if err != nil {
		t.Fatalf("GET mvc /treasury/summary: %v", err)
	}
	mvcSumRaw, _ := io.ReadAll(mvcSumResp.Body)
	_ = mvcSumResp.Body.Close()

	if string(bytes.TrimSpace(standSumRaw)) != string(bytes.TrimSpace(mvcSumRaw)) ||
		!strings.Contains(string(standSumRaw), `"v1120_all_invariants_verified":true`) ||
		!strings.Contains(string(standSumRaw), `"maglev_2pc_pboo_sla_ok":true`) {
		t.Fatalf("GET /treasury/summary v1.12.0 parity failed:\nstand=%s\nmvc=%s", string(standSumRaw), string(mvcSumRaw))
	}

	// 5. WebSocket treasury.v1120_unification on standalone (/ws/treasury) and MVC (/ws/treasury & UnifiedServer /ws)
	//    PLUS TCP "FXTK V1120" on BOTH standalone AND MVC UnifiedServer!
	standWS, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS standalone /ws/treasury: %v", err)
	}
	standWSEnv, err := standWS.Call(ctx, "treasury.v1120_unification", map[string]any{})
	_ = standWS.Close(unified.CloseNormalClosure, "ok")
	if err != nil {
		t.Fatalf("standalone WS treasury.v1120_unification: %v", err)
	}

	for _, mvcWSURL := range []string{
		"ws://" + strings.TrimPrefix(mvcHTTPSrv.URL, "http://") + "/ws/treasury",
		"ws://" + mvcTreasury.UnifiedAddr() + "/ws",
	} {
		mvcWS, err := unified.DialWS(ctx, mvcWSURL, unified.DefaultWSClientConfig())
		if err != nil {
			t.Fatalf("DialWS mvc (%s): %v", mvcWSURL, err)
		}
		mvcWSEnv, err := mvcWS.Call(ctx, "treasury.v1120_unification", map[string]any{})
		_ = mvcWS.Close(unified.CloseNormalClosure, "ok")
		if err != nil {
			t.Fatalf("mvc WS (%s) treasury.v1120_unification: %v", mvcWSURL, err)
		}
		var standWSRep, mvcWSRep standalone.V1120TreasuryUnificationReport
		if err := json.Unmarshal(standWSEnv.Payload, &standWSRep); err != nil || !reflect.DeepEqual(standWSRep, defRep) {
			t.Fatalf("standalone WS treasury.v1120_unification diverged from HTTP report: err=%v", err)
		}
		if err := json.Unmarshal(mvcWSEnv.Payload, &mvcWSRep); err != nil || mvcWSRep.Mode != "mvc" {
			t.Fatalf("mvc WS (%s) treasury.v1120_unification decode failed: err=%v mode=%q", mvcWSURL, err, mvcWSRep.Mode)
		}
		mvcWSRep.Mode = standWSRep.Mode
		if !reflect.DeepEqual(standWSRep, mvcWSRep) {
			t.Fatalf("standalone <-> MVC WebSocket (%s) treasury.v1120_unification diverged", mvcWSURL)
		}
	}

	wantTCP, _ := json.Marshal(standalone.V1120TCPPayload(mvcTreasury.Book))
	for _, tcpTarget := range []struct {
		label string
		addr  string
	}{
		{label: "standalone", addr: standSrv.Addr()},
		{label: "mvc-unified", addr: mvcTreasury.UnifiedAddr()},
	} {
		tcpConn, err := net.DialTimeout("tcp", tcpTarget.addr, 5*time.Second)
		if err != nil {
			t.Fatalf("Dial TCP (%s): %v", tcpTarget.label, err)
		}
		_, _ = tcpConn.Write([]byte("FXTK V1120\n"))
		tcpLine, err := bufio.NewReader(tcpConn).ReadBytes('\n')
		_ = tcpConn.Close()
		if err != nil {
			t.Fatalf("Read FXTK V1120 TCP line (%s): %v", tcpTarget.label, err)
		}
		if string(bytes.TrimSpace(tcpLine)) != string(wantTCP) {
			t.Fatalf("FXTK V1120 TCP payload (%s) diverged:\ngot =%s\nwant=%s", tcpTarget.label, string(bytes.TrimSpace(tcpLine)), string(wantTCP))
		}
	}

	// 6. External /usr/bin/sqlite3 PRAGMA integrity_check compatibility on MVC blotter after SQLite v0.16.0 AQE/IVM/PIVOT.
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, mvcTreasury.SQLitePath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on MVC blotter after v0.16.0: err=%v out=%q", cmdErr, string(out))
		}
	}
}

func TestGlobalFXTreasuryV1150SecuritizationFloorCWTMLSStandaloneMVCParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone"), filepath.Join("resources", "views"))
	if err != nil {
		t.Fatalf("standalone.NewTreasuryServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(ctx) }()

	var mvcTreasury *FXTreasuryMVCApp
	mvcHTTPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mvcTreasury.Handler().ServeHTTP(w, r)
	}))
	defer mvcHTTPSrv.Close()

	mvcTreasury, err = NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc"), mvcHTTPSrv.URL)
	if err != nil {
		t.Fatalf("NewFXTreasuryMVCApp: %v", err)
	}
	if err := mvcTreasury.StartUnified(ctx); err != nil {
		t.Fatalf("mvcTreasury.StartUnified: %v", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(ctx) }()

	assertPOSTParity := func(label string, endpoint string, body string) standalone.Wave10SecuritizationFloorCWTMLSReport {
		t.Helper()
		standResp, err := http.Post("http://"+standSrv.Addr()+endpoint, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST standalone %s: %v", label, endpoint, err)
		}
		standRaw, _ := io.ReadAll(standResp.Body)
		_ = standResp.Body.Close()
		if standResp.StatusCode != http.StatusOK {
			t.Fatalf("%s standalone status=%d body=%s", label, standResp.StatusCode, string(standRaw))
		}

		mvcResp, err := http.Post(mvcHTTPSrv.URL+endpoint, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s POST mvc %s: %v", label, endpoint, err)
		}
		mvcRaw, _ := io.ReadAll(mvcResp.Body)
		_ = mvcResp.Body.Close()
		if mvcResp.StatusCode != http.StatusOK {
			t.Fatalf("%s mvc status=%d body=%s", label, mvcResp.StatusCode, string(mvcRaw))
		}

		var standRep, mvcRep standalone.Wave10SecuritizationFloorCWTMLSReport
		if err := json.Unmarshal(standRaw, &standRep); err != nil {
			t.Fatalf("%s decode standalone typed report: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcRep); err != nil {
			t.Fatalf("%s decode mvc typed report: %v", label, err)
		}
		if standRep.Mode != "standalone" || mvcRep.Mode != "mvc" || standRep.Version != "v1.15.0" {
			t.Fatalf("%s expected modes standalone vs mvc (v1.15.0), got %q/%q (%q)", label, standRep.Mode, mvcRep.Mode, standRep.Version)
		}
		if !standRep.AllInvariantsVerified || standRep.AuditDigestSHA256 == "" || standRep.AuditDigestSHA256 != mvcRep.AuditDigestSHA256 {
			t.Fatalf("%s invariants or audit digest failed: stand=%t/%s mvc=%t/%s",
				label, standRep.AllInvariantsVerified, standRep.AuditDigestSHA256, mvcRep.AllInvariantsVerified, mvcRep.AuditDigestSHA256)
		}
		normMVC := mvcRep
		normMVC.Mode = standRep.Mode
		if !reflect.DeepEqual(standRep, normMVC) {
			t.Fatalf("%s typed Wave10SecuritizationFloorCWTMLSReport diverged between standalone and MVC", label)
		}

		var standAST, mvcAST map[string]any
		if err := json.Unmarshal(standRaw, &standAST); err != nil {
			t.Fatalf("%s decode standalone JSON AST: %v", label, err)
		}
		if err := json.Unmarshal(mvcRaw, &mvcAST); err != nil {
			t.Fatalf("%s decode mvc JSON AST: %v", label, err)
		}
		mvcAST["mode"] = standAST["mode"]
		if !reflect.DeepEqual(standAST, mvcAST) {
			t.Fatalf("%s raw JSON AST diverged between standalone and MVC", label)
		}
		return standRep
	}

	// 1. Default POST {} parity on /api/treasury/securitization-floor-cwt-mls across all 4 Wave-10 pillars.
	defRep := assertPOSTParity("default-post-wave10", "/api/treasury/securitization-floor-cwt-mls", `{}`)
	if !defRep.BaselSecuritizationAndOutputFloor.SeniorSTCFloor10PctVerified ||
		!defRep.BaselSecuritizationAndOutputFloor.MonotoneSubordinationIRBAOK ||
		!defRep.BaselSecuritizationAndOutputFloor.MonotoneSubordinationSAOK ||
		!defRep.BaselSecuritizationAndOutputFloor.OutputFloor725BindingOK ||
		!defRep.BaselSecuritizationAndOutputFloor.MDAHeadroomPositiveOK ||
		!defRep.SimplexTripartyCustodyAndCompression.SimplexComplementarySlacknessOK ||
		defRep.SimplexTripartyCustodyAndCompression.SimplexDualityGap != 0 ||
		!defRep.SimplexTripartyCustodyAndCompression.Colr016RoundTripVerifiedOK ||
		!defRep.SimplexTripartyCustodyAndCompression.CustodyReconciliation.IsFullyReconciled ||
		!defRep.SimplexTripartyCustodyAndCompression.InterleavedRANSRoundTripExactOK ||
		!defRep.SimplexTripartyCustodyAndCompression.RePairRandomAccessISINExactOK ||
		defRep.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsBlotterHit != 0 ||
		!defRep.SQLiteQualifyLateralAndZoneMap.QualifyReferenceParityOK ||
		!defRep.SQLiteQualifyLateralAndZoneMap.LateralScheduleParityOK ||
		!defRep.SQLiteQualifyLateralAndZoneMap.ZoneMapOver90PctSkippedOK ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.CWTPoPVerifiedOK ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.JARMVerifiedOK ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.SyncedPasskeyRejectedForHighValueOK ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.HardwarePasskeyAcceptedOK ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSAllDealersDecryptedExact ||
		!defRep.ZeroTrustCWTPoPJARMPasskeyAndMLS.CQRSIdempotentDedupOK {
		t.Fatalf("unexpected default v1.15.0 Wave-10 report metrics: %+v", defRep)
	}

	// 2. GET /api/treasury/securitization-floor-cwt-mls + headerless CSRF-exempt POST on MVC UnifiedServer.
	standGetResp, err := http.Get("http://" + standSrv.Addr() + "/api/treasury/securitization-floor-cwt-mls")
	if err != nil {
		t.Fatalf("GET standalone /api/treasury/securitization-floor-cwt-mls: %v", err)
	}
	standGetRaw, _ := io.ReadAll(standGetResp.Body)
	_ = standGetResp.Body.Close()

	mvcGetResp, err := http.Get(mvcHTTPSrv.URL + "/api/treasury/securitization-floor-cwt-mls")
	if err != nil {
		t.Fatalf("GET mvc /api/treasury/securitization-floor-cwt-mls: %v", err)
	}
	mvcGetRaw, _ := io.ReadAll(mvcGetResp.Body)
	_ = mvcGetResp.Body.Close()

	barePostReq, _ := http.NewRequest(http.MethodPost, "http://"+mvcTreasury.UnifiedAddr()+"/api/treasury/securitization-floor-cwt-mls", nil)
	barePostResp, err := http.DefaultClient.Do(barePostReq)
	if err != nil {
		t.Fatalf("bare POST mvc UnifiedServer /api/treasury/securitization-floor-cwt-mls: %v", err)
	}
	barePostRaw, _ := io.ReadAll(barePostResp.Body)
	_ = barePostResp.Body.Close()
	if barePostResp.StatusCode != http.StatusOK || string(bytes.TrimSpace(barePostRaw)) != string(bytes.TrimSpace(mvcGetRaw)) {
		t.Fatalf("CSRF-exempt bare POST vs GET mismatch on MVC UnifiedServer: status=%d\nPOST=%s\nGET=%s",
			barePostResp.StatusCode, string(barePostRaw), string(mvcGetRaw))
	}
	if !strings.Contains(string(standGetRaw), `"version":"v1.15.0"`) {
		t.Fatalf("unexpected standalone GET /api/treasury/securitization-floor-cwt-mls body: %s", string(standGetRaw))
	}

	// 3. Parameterized custom POST parity on both /api/treasury/securitization-floor-cwt-mls and /api/treasury/v1150-unification.
	customRep := assertPOSTParity(
		"custom-post-wave10",
		"/api/treasury/securitization-floor-cwt-mls",
		`{"portfolio_id":"PARITY-CLO-V1150","entity_id":"PARITY-GSIB-V1150","securitization_pool_ead_minor":65000000000,"cet1_capital_usd_minor":820000000000,"nostro_transfer_supply_minor":9600000000,"high_value_wire_usd_minor":3200000000}`,
	)
	if customRep.Request.PortfolioID != "PARITY-CLO-V1150" ||
		customRep.Request.SecuritizationPoolEADMinor != 650_000_000_00 ||
		customRep.AuditDigestSHA256 == defRep.AuditDigestSHA256 {
		t.Fatalf("unexpected custom Wave-10 report: %+v", customRep)
	}

	// 4. SSR /treasury/blotter bit-exact parity including Wave-10 summary section.
	standBlotterResp, err := http.Get("http://" + standSrv.Addr() + "/treasury/blotter")
	if err != nil {
		t.Fatalf("GET standalone /treasury/blotter: %v", err)
	}
	standBlotterRaw, _ := io.ReadAll(standBlotterResp.Body)
	_ = standBlotterResp.Body.Close()

	mvcBlotterResp, err := http.Get(mvcHTTPSrv.URL + "/treasury/blotter")
	if err != nil {
		t.Fatalf("GET mvc /treasury/blotter: %v", err)
	}
	mvcBlotterRaw, _ := io.ReadAll(mvcBlotterResp.Body)
	_ = mvcBlotterResp.Body.Close()
	if string(standBlotterRaw) != string(mvcBlotterRaw) ||
		!strings.Contains(string(standBlotterRaw), `data-testid="wave10-summary"`) ||
		!strings.Contains(string(standBlotterRaw), defRep.AuditDigestSHA256) {
		t.Fatalf("GET /treasury/blotter Wave-10 SSR parity failed")
	}

	// 5. WebSocket treasury.securitization_floor_cwt_mls & TCP "FXTK V1150" parity across standalone & MVC.
	standWS, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS standalone /ws/treasury: %v", err)
	}
	standWSEnv, err := standWS.Call(ctx, "treasury.securitization_floor_cwt_mls", map[string]any{})
	_ = standWS.Close(unified.CloseNormalClosure, "ok")
	if err != nil {
		t.Fatalf("standalone WS treasury.securitization_floor_cwt_mls: %v", err)
	}

	for _, mvcWSURL := range []string{
		"ws://" + strings.TrimPrefix(mvcHTTPSrv.URL, "http://") + "/ws/treasury",
		"ws://" + mvcTreasury.UnifiedAddr() + "/ws",
	} {
		mvcWS, err := unified.DialWS(ctx, mvcWSURL, unified.DefaultWSClientConfig())
		if err != nil {
			t.Fatalf("DialWS mvc (%s): %v", mvcWSURL, err)
		}
		mvcWSEnv, err := mvcWS.Call(ctx, "treasury.securitization_floor_cwt_mls", map[string]any{})
		_ = mvcWS.Close(unified.CloseNormalClosure, "ok")
		if err != nil {
			t.Fatalf("mvc WS (%s) treasury.securitization_floor_cwt_mls: %v", mvcWSURL, err)
		}
		var standWSRep, mvcWSRep standalone.Wave10SecuritizationFloorCWTMLSReport
		if err := json.Unmarshal(standWSEnv.Payload, &standWSRep); err != nil || !reflect.DeepEqual(standWSRep, defRep) {
			t.Fatalf("standalone WS treasury.securitization_floor_cwt_mls diverged from HTTP report: err=%v", err)
		}
		if err := json.Unmarshal(mvcWSEnv.Payload, &mvcWSRep); err != nil || mvcWSRep.Mode != "mvc" {
			t.Fatalf("mvc WS (%s) decode failed: err=%v mode=%q", mvcWSURL, err, mvcWSRep.Mode)
		}
		mvcWSRep.Mode = standWSRep.Mode
		if !reflect.DeepEqual(standWSRep, mvcWSRep) {
			t.Fatalf("standalone <-> MVC WebSocket (%s) treasury.securitization_floor_cwt_mls diverged", mvcWSURL)
		}
	}

	wantTCP, _ := json.Marshal(standalone.V1150TCPPayload(mvcTreasury.Book))
	for _, tcpTarget := range []struct {
		label string
		addr  string
	}{
		{label: "standalone", addr: standSrv.Addr()},
		{label: "mvc-unified", addr: mvcTreasury.UnifiedAddr()},
	} {
		tcpConn, err := net.DialTimeout("tcp", tcpTarget.addr, 5*time.Second)
		if err != nil {
			t.Fatalf("Dial TCP (%s): %v", tcpTarget.label, err)
		}
		_, _ = tcpConn.Write([]byte("FXTK V1150\n"))
		tcpLine, err := bufio.NewReader(tcpConn).ReadBytes('\n')
		_ = tcpConn.Close()
		if err != nil {
			t.Fatalf("Read FXTK V1150 TCP line (%s): %v", tcpTarget.label, err)
		}
		if string(bytes.TrimSpace(tcpLine)) != string(wantTCP) {
			t.Fatalf("FXTK V1150 TCP payload (%s) diverged:\ngot =%s\nwant=%s", tcpTarget.label, string(bytes.TrimSpace(tcpLine)), string(wantTCP))
		}
	}

	// 6. External /usr/bin/sqlite3 PRAGMA integrity_check compatibility on MVC blotter after SQLite v0.17.0 ZoneMap/QUALIFY/LATERAL.
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, mvcTreasury.SQLitePath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed on MVC blotter after v0.17.0: err=%v out=%q", cmdErr, string(out))
		}
	}
}
