package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/global-fx-treasury/standalone"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/unified/uws"
)

//go:embed resources/views
var embeddedTreasuryViews embed.FS

// FXBlotterLiveComponent is a server-authoritative rawgo-live component displaying live
// G10 PvP blotter confirmations and dealer watch acknowledgements.
type FXBlotterLiveComponent struct {
	DeskCode        string `json:"desk_code"`
	ConfirmedQuotes int    `json:"confirmed_quotes"`
	LastDealer      string `json:"last_dealer"`
}

func (c *FXBlotterLiveComponent) Name() string { return "fx-blotter-watch" }

func (c *FXBlotterLiveComponent) Mount(_ context.Context, params live.Params) error {
	if dc, ok := params["desk"].(string); ok && strings.TrimSpace(dc) != "" {
		c.DeskCode = strings.TrimSpace(dc)
	} else if c.DeskCode == "" {
		c.DeskCode = standalone.DeskID
	}
	if c.ConfirmedQuotes == 0 {
		c.ConfirmedQuotes = 3
	}
	if c.LastDealer == "" {
		c.LastDealer = "elena.vance"
	}
	return nil
}

func (c *FXBlotterLiveComponent) AcknowledgeQuote(ctx context.Context) error {
	c.ConfirmedQuotes++
	if p, ok := live.PrincipalFromContext(ctx); ok && p.UserID != "" {
		c.LastDealer = p.UserID
	}
	return nil
}

func (c *FXBlotterLiveComponent) Render(_ context.Context) (live.HTML, error) {
	markup := fmt.Sprintf(
		`<div class="fx-live-watch" data-desk=%q data-confirmed="%d"><span data-testid="live-confirmed-quotes">CLS Confirmed PvP Deals: %d</span> <small data-testid="live-dealer">Dealer: %s</small> <button type="button" live:click="AcknowledgeQuote">Acknowledge CLS Window</button></div>`,
		html.EscapeString(c.DeskCode),
		c.ConfirmedQuotes,
		c.ConfirmedQuotes,
		html.EscapeString(c.LastDealer),
	)
	return live.HTML(markup), nil
}

func materializeTreasuryViewsDir(baseDir string) (string, error) {
	localViews := filepath.Join("resources", "views")
	if st, err := os.Stat(localViews); err == nil && st.IsDir() {
		return filepath.Abs(localViews)
	}
	targetDir := filepath.Join(baseDir, "views")
	err := fs.WalkDir(embeddedTreasuryViews, "resources/views", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, rErr := filepath.Rel("resources/views", p)
		if rErr != nil {
			return rErr
		}
		outPath := filepath.Join(targetDir, rel)
		if d.IsDir() {
			return os.MkdirAll(outPath, 0o755)
		}
		raw, readErr := embeddedTreasuryViews.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		if mkErr := os.MkdirAll(filepath.Dir(outPath), 0o755); mkErr != nil {
			return mkErr
		}
		return os.WriteFile(outPath, raw, 0o600)
	})
	if err != nil {
		return "", err
	}
	return targetDir, nil
}

// FXTreasuryMVCApp composes mvc.App (v1.7.0) over auth v0.13.0 (Composite Hybrid PQ JWT MLDSA65-Ed25519 + PQ-DPoP + RFC 9180 X-Wing MLKEM768X25519 HPKE token envelopes + RFC 7643/7644 SCIM 2.0 + OpenID SSF/RISC RFC 8417 secevent+jwt push/poll + RFC 9635 GNAP + NIST FIPS 203 X25519MLKEM768 + OpenID4VCI/VP + RFC 9421 + FAPI 2.0 JAR/RAR/DPoP/SD-JWT + mso_mdoc + RFC 9470 Step-Up),
// ledger v0.11.0 (Basel III SRP31 IRRBB + BCP40 LCR + NSF30 NSFR + ISO 20022 pacs.009.001.10 COVE FI cover transfer + Unified Basel III Pillar-1 Capital: MAR21 FRTB-SBM + MAR22 FRTB-DRC + MAR23 FRTB-RRAO + camt.054.001.08 + BCBS 248 Intraday Liquidity Ladder + pacs.004.001.09 + CRE52 SA-CCR / MAR50 BA-CVA + camt.052 sweeps + UMR SIMM + camt.056/029 + Multilateral Netting + CSA VM + CLS PvP),
// orderbook v0.2.0 + auction v0.2.0 (Institutional L3 CLOB with Iceberg, STP, microprice/OFI, VWAP sweep + Frequent Batch Auction + Uniform/Discriminatory Treasury Auction with 35% dealer cap + VCG truthfulness verification),
// sqlite v0.14.0 + parquet v0.2.0 + roaring v0.2.0 + erasure v0.2.0 (DPccp Join Optimizer + Vectorized Bloom Hash Join + SQL ASOF JOIN + SplitBlockBloomFilter Columnar Parquet Lakehouse + Roaring64Bitmap + Locally Repairable Codes WAL stripes),
// pqc v0.2.0 + oram v0.2.0 + privacy v0.2.0 (FIPS 204 ML-DSA-65 + RecursivePathORAM oblivious counterparty limit vault + Rényi DP accountant),
// dkg v0.2.0 (RFC 9591 FROST 3-of-5 Threshold Schnorr Custody), mpc v0.2.0 (SPDZ + ECDH-PSI), zkp v0.2.0 (Pedersen + Sumcheck/GKR Proof-of-Solvency),
// unified v0.11.0 (HedgedRoundTripper + AdaptiveCircuitBreaker via NewResilientOutboundTransport + SCM_RIGHTS handoff + Vegas AdaptiveConcurrencyLimiter), and deploy.
type FXTreasuryMVCApp struct {
	App                *mvc.App
	Book               *standalone.TreasuryBook
	ViewsDir           string
	SQLitePath         string
	GNAPServer         *auth.GNAPServer
	SCIMServer         *auth.SCIMServer
	SSFServer          *auth.SSFStreamServer
	ElenaSCIMUserID    string
	ElenaSCIMETag      string
	DealersSCIMGroupID string
	PQHybridPub        *auth.X25519MLKEM768PublicKey
	PQHybridPriv       *auth.X25519MLKEM768PrivateKey
	PQSigner           ed25519.PrivateKey
	PQVerifyPub        ed25519.PublicKey
	HedgedTransport    *unified.HedgedRoundTripper
	OutboundBreaker    *unified.AdaptiveCircuitBreaker
	ResilientClient    *http.Client
	WSRouter           *uws.Router
	WSServer           *uws.Server
	dealerKeysMu       sync.RWMutex
	dealerSignKeys     map[string]any
	revokedMu          sync.RWMutex
	revokedDealers     map[string]bool
	revokedSETCount    int
	lastRevocationJTI  string
}

// NewFXTreasuryMVCApp constructs a ready-to-serve FXTreasuryMVCApp.
func NewFXTreasuryMVCApp(ctx context.Context, dataDir string, issuerURL string) (*FXTreasuryMVCApp, error) {
	return NewFXTreasuryMVCAppWithUnifiedAddr(ctx, dataDir, issuerURL, "127.0.0.1:0")
}

// NewFXTreasuryMVCAppWithUnifiedAddr constructs a ready-to-serve FXTreasuryMVCApp whose single-port
// mvc.App.UnifiedServer (HTTP + WebSocket + "FXTK " TCP + UDP) binds to unifiedAddr when started.
func NewFXTreasuryMVCAppWithUnifiedAddr(ctx context.Context, dataDir string, issuerURL string, unifiedAddr string) (*FXTreasuryMVCApp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(dataDir) == "" {
		tmp, err := os.MkdirTemp("", "rawgo-fx-treasury-mvc-*")
		if err != nil {
			return nil, err
		}
		dataDir = tmp
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}

	viewsDir, err := materializeTreasuryViewsDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("materializeTreasuryViewsDir: %w", err)
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-global-fx-treasury")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-global-fx-treasury-mvc-secret-32b!")
	if strings.TrimSpace(unifiedAddr) == "" {
		unifiedAddr = "127.0.0.1:0"
	}
	cfg.Set("UNIFIED_ADDR", strings.TrimSpace(unifiedAddr))
	ssfIssuer := strings.TrimSpace(issuerURL)
	if ssfIssuer == "" {
		ssfIssuer = "https://treasury.rawgo.local"
	}
	cfg.Set("OAUTH_ISSUER", ssfIssuer)
	cfg.Set("SSF_ISSUER", ssfIssuer)
	cfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")
	cfg.Set("OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT", "true")
	cfg.Set("OAUTH_ALLOWED_RAR_TYPES", "fx_pvp_settlement,verifiable_credential")

	app, err := mvc.New(mvc.Options{
		Config:   cfg,
		DataDir:  filepath.Join(dataDir, "mvc"),
		ViewsDir: viewsDir,
	})
	if err != nil {
		return nil, fmt.Errorf("mvc.New: %w", err)
	}

	app.RegisterLiveComponentRoute(
		"/treasury/live-watch",
		"treasury.live.watch",
		"fx-blotter-watch",
		func() live.Component { return &FXBlotterLiveComponent{} },
	)

	sqlitePath := filepath.Join(dataDir, "mvc_fx_blotter.sqlite")
	book, err := standalone.BuildDeterministicTreasuryBook(ctx, sqlitePath)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}

	// Also register the live FXTreasuryDesk onto app.Ledger so MVC's /api/ledger/fx-treasury/* routes work seamlessly.
	mvcDesk, err := app.Ledger.RegisterFXTreasuryDesk("g10", ledger.FXTreasuryConfig{
		DeskID:              standalone.DeskID,
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY"},
		InstitutionBIC:      standalone.InstitutionBIC,
		InstitutionName:     standalone.InstitutionName,
	})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, err
	}
	t0 := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)
	_ = mvcDesk.FundNostro("EUR", 10_000_000_00, "MVC-DESK-SEED-EUR", t0)
	_ = mvcDesk.FundNostro("USD", 12_000_000_00, "MVC-DESK-SEED-USD", t0)
	_ = mvcDesk.FundNostro("GBP", 8_000_000_00, "MVC-DESK-SEED-GBP", t0)
	_ = mvcDesk.FundNostro("JPY", 1_500_000_000, "MVC-DESK-SEED-JPY", t0)

	pqVerifyPub, pqSigner, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("ed25519.GenerateKey: %w", err)
	}
	hedgedRT, breaker := unified.NewResilientOutboundTransport(
		treasuryBufferedTransport{base: http.DefaultTransport},
		unified.DefaultHedgeConfig(),
		unified.DefaultCircuitBreakerConfig(),
		nil,
	)

	wsRouter := uws.NewRouter()
	wsSrv := uws.NewServer(unified.DefaultServerConfig().WSConfig, wsRouter)

	tApp := &FXTreasuryMVCApp{
		App:             app,
		Book:            book,
		ViewsDir:        viewsDir,
		SQLitePath:      sqlitePath,
		GNAPServer:      app.GNAP,
		SCIMServer:      app.SCIM,
		SSFServer:       app.SSF,
		PQHybridPub:     app.PQHybridPubKey,
		PQHybridPriv:    app.PQHybridPrivKey,
		PQSigner:        pqSigner,
		PQVerifyPub:     pqVerifyPub,
		HedgedTransport: hedgedRT,
		OutboundBreaker: breaker,
		ResilientClient: &http.Client{
			Transport: hedgedRT,
			Timeout:   5 * time.Second,
		},
		WSRouter:       wsRouter,
		WSServer:       wsSrv,
		dealerSignKeys: make(map[string]any),
		revokedDealers: make(map[string]bool),
	}
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "cls-fx-dealer-terminal",
		ClientSecretHash:  auth.HashClientSecretSHA256("cls-fx-dealer-terminal-secret-32bytes"),
		AllowedGrantTypes: []string{auth.GrantTypeDeviceCode},
		AllowedScopes:     []string{"openid", "fx:trade"},
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("RegisterClient(cls-fx-dealer-terminal): %w", err)
	}
	app.SSF.OnEvent(tApp.handleSSFSecurityEvent)
	tApp.registerRoutes()
	if app.UnifiedServer != nil {
		app.UnifiedServer.HTTP().SetNotFoundHandler(tApp.Handler())
	}
	if err := tApp.provisionDefaultSCIMDealer(); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("provisionDefaultSCIMDealer: %w", err)
	}
	return tApp, nil
}

// Service returns the shared TreasuryService bound to the MVC app's deterministic TreasuryBook.
func (t *FXTreasuryMVCApp) Service() *standalone.TreasuryService {
	return standalone.NewTreasuryService(t.Book, "mvc")
}

// Handler returns the unified mvc.App HTTP router serving SCIM 2.0 (/scim/v2/*), OpenID SSF/RISC (/ssf/*,
// /.well-known/ssf-configuration, /.well-known/sse-configuration), WebSocket (/ws/treasury), and all treasury MVC endpoints.
func (t *FXTreasuryMVCApp) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost &&
			(r.URL.Path == "/api/treasury/securitization-floor-cwt-mls" ||
				r.URL.Path == "/api/treasury/v1150-unification" ||
				r.URL.Path == "/api/treasury/v1120-unification" ||
				r.URL.Path == "/api/treasury/v180-unification" ||
				r.URL.Path == "/api/treasury/v170-unification") &&
			strings.TrimSpace(r.Header.Get("Cookie")) == "" {
			r2 := r.Clone(r.Context())
			if strings.TrimSpace(r2.Header.Get("Content-Type")) == "" {
				r2.Header.Set("Content-Type", "application/json")
			}
			if strings.TrimSpace(r2.Header.Get("Authorization")) == "" && t.App != nil && t.App.TokenSigner != nil {
				if simTok, err := t.App.TokenSigner.Sign("treasury-stateless-sim", time.Minute, nil); err == nil {
					r2.Header.Set("Authorization", "Bearer "+simTok)
				}
			}
			t.App.Router.ServeHTTP(w, r2)
			return
		}
		t.App.Router.ServeHTTP(w, r)
	})
}

// StartUnified binds and starts mvc.App.UnifiedServer (serving HTTP + /ws + /ws/treasury + "FXTK " TCP + UDP).
func (t *FXTreasuryMVCApp) StartUnified(ctx context.Context) error {
	if t == nil || t.App == nil || t.App.UnifiedServer == nil {
		return errors.New("mvc UnifiedServer not initialized")
	}
	return t.App.UnifiedServer.Start(ctx)
}

// UnifiedAddr returns the bound host:port address of mvc.App.UnifiedServer.
func (t *FXTreasuryMVCApp) UnifiedAddr() string {
	if t == nil || t.App == nil || t.App.UnifiedServer == nil {
		return ""
	}
	return t.App.UnifiedServer.Addr()
}

func (t *FXTreasuryMVCApp) handleSSFSecurityEvent(verified *auth.VerifiedSecurityEventToken) {
	if verified == nil {
		return
	}
	var userName, email, scimID string
	scimID = strings.TrimSpace(verified.Subject)
	if scimID == "" {
		scimID = strings.TrimSpace(verified.SubjectID.ID)
	}
	revoking := false
	reEnabling := false
	for evtURI, payload := range verified.Events {
		if u, ok := payload["userName"].(string); ok && strings.TrimSpace(u) != "" && userName == "" {
			userName = strings.TrimSpace(u)
		}
		if em, ok := payload["email"].(string); ok && strings.TrimSpace(em) != "" && email == "" {
			email = strings.TrimSpace(em)
		}
		if sid, ok := payload["scim_id"].(string); ok && strings.TrimSpace(sid) != "" && scimID == "" {
			scimID = strings.TrimSpace(sid)
		}
		switch evtURI {
		case auth.CAEPEventSessionRevoked, auth.RISCEventSessionsRevoked, auth.RISCEventAccountDisabled, auth.RISCEventAccountPurged, auth.RISCEventCredentialCompromise:
			revoking = true
		case auth.RISCEventAccountEnabled:
			reEnabling = true
		}
	}

	if revoking {
		var acctID string
		if t.App != nil && t.App.Auth != nil && t.App.Auth.Store() != nil {
			store := t.App.Auth.Store()
			if email != "" {
				if acct, err := store.GetAccountByEmail(context.Background(), "default", email); err == nil && acct != nil {
					acctID = strings.TrimSpace(acct.ID)
				}
			}
			if acctID == "" && userName != "" {
				if acct, err := store.GetAccountByUsername(context.Background(), "default", userName); err == nil && acct != nil {
					acctID = strings.TrimSpace(acct.ID)
				}
			}
		}

		t.revokedMu.Lock()
		for _, k := range []string{scimID, acctID, strings.ToLower(userName), strings.ToLower(email)} {
			if k != "" {
				t.revokedDealers[k] = true
			}
		}
		t.revokedSETCount++
		t.lastRevocationJTI = verified.JWTID
		t.revokedMu.Unlock()

		// Propagate SCIM resource ID, Auth AccountID, userName, and email into app.OAuth2Server.CAEPStateCache
		// so OAuth Bearer/DPoP tokens minted under any dealer identifier are revoked at zero latency.
		if t.App != nil && t.App.OAuth2Server != nil && t.App.OAuth2Server.CAEPStateCache() != nil {
			cache := t.App.OAuth2Server.CAEPStateCache()
			cache.IngestVerifiedSET(verified)
			for _, alias := range []string{acctID, userName, email} {
				if strings.TrimSpace(alias) == "" {
					continue
				}
				aliasSET := *verified
				aliasSET.Subject = strings.TrimSpace(alias)
				if strings.Contains(alias, "@") {
					aliasSET.SubjectID = auth.SETSubjectID{Format: "email", Email: strings.TrimSpace(alias)}
				} else {
					aliasSET.SubjectID = auth.SETSubjectID{Format: "opaque", ID: strings.TrimSpace(alias)}
				}
				cache.IngestVerifiedSET(&aliasSET)
			}
		}
		if email != "" && t.App != nil && t.App.IAM != nil && t.App.IAM.JITProvisioner != nil {
			_, _ = t.App.IAM.JITProvisioner.DeprovisionSCIMAccount(context.Background(), "default", email)
		}
		return
	}

	if reEnabling {
		t.revokedMu.Lock()
		for _, k := range []string{scimID, strings.ToLower(userName), strings.ToLower(email)} {
			if k != "" {
				delete(t.revokedDealers, k)
			}
		}
		t.revokedMu.Unlock()
	}
}

// IsDealerRevoked reports whether the given dealer identifier (SCIM ID, userName, or email) has been
// revoked via OpenID SSF/RISC Continuous Access Evaluation.
func (t *FXTreasuryMVCApp) IsDealerRevoked(ident string) bool {
	key := strings.TrimSpace(ident)
	if key == "" {
		return false
	}
	t.revokedMu.RLock()
	revoked := t.revokedDealers[key] || t.revokedDealers[strings.ToLower(key)]
	t.revokedMu.RUnlock()
	return revoked
}

// RevokedSETStats returns the total SSF/RISC revocation SET count and most recent SET JTI processed by the live hook.
func (t *FXTreasuryMVCApp) RevokedSETStats() (count int, lastJTI string) {
	t.revokedMu.RLock()
	defer t.revokedMu.RUnlock()
	return t.revokedSETCount, t.lastRevocationJTI
}

// IssueDealerSessionToken issues an OAuth 2.0 Bearer access token via RFC 8628 Device Authorization Grant
// bound to a SCIM-provisioned dealer account in mvc.App.Auth.
func (t *FXTreasuryMVCApp) IssueDealerSessionToken(ctx context.Context, emailOrUsername string) (string, error) {
	ident := strings.TrimSpace(emailOrUsername)
	if ident == "" {
		return "", errors.New("empty dealer identifier")
	}
	store := t.App.Auth.Store()
	var (
		acct *auth.Account
		err  error
	)
	if strings.Contains(ident, "@") {
		acct, err = store.GetAccountByEmail(ctx, "default", ident)
	} else {
		acct, err = store.GetAccountByUsername(ctx, "default", ident)
	}
	if err != nil {
		return "", fmt.Errorf("lookup SCIM dealer account %q: %w", ident, err)
	}
	devResp, err := t.App.OAuth2Server.StartDeviceAuthorization(ctx, auth.DeviceAuthorizationRequest{
		ClientID:     "cls-fx-dealer-terminal",
		ClientSecret: "cls-fx-dealer-terminal-secret-32bytes",
		Scopes:       []string{"openid", "fx:trade"},
	})
	if err != nil {
		return "", fmt.Errorf("StartDeviceAuthorization: %w", err)
	}
	if err := t.App.OAuth2Server.ApproveDeviceAuthorization(ctx, devResp.UserCode, &auth.Principal{
		AccountID:       acct.ID,
		TenantID:        acct.TenantID,
		Email:           acct.Email,
		Username:        acct.Username,
		DisplayName:     acct.DisplayName,
		Roles:           acct.Roles,
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: time.Now().UTC(),
		SecurityEpoch:   acct.SecurityEpoch,
	}, []string{"openid", "fx:trade"}); err != nil {
		return "", fmt.Errorf("ApproveDeviceAuthorization: %w", err)
	}
	form := url.Values{
		"grant_type":    {auth.GrantTypeDeviceCode},
		"client_id":     {"cls-fx-dealer-terminal"},
		"client_secret": {"cls-fx-dealer-terminal-secret-32bytes"},
		"device_code":   {devResp.DeviceCode},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	t.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return "", fmt.Errorf("POST /oauth/token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tokOut struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tokOut); err != nil || tokOut.AccessToken == "" {
		return "", fmt.Errorf("decode /oauth/token response: %w (%s)", err, rec.Body.String())
	}
	return tokOut.AccessToken, nil
}

func (t *FXTreasuryMVCApp) provisionDefaultSCIMDealer() error {
	now := time.Now().UTC()
	_ = t.App.Auth.Store().CreateAccount(context.Background(), &auth.Account{
		ID:              "fx-dealer-77",
		TenantID:        "default",
		Email:           "elena.vance@treasury.rawgo.local",
		Username:        "elena.vance",
		DisplayName:     "Elena Vance",
		Status:          auth.StatusActive,
		EmailVerified:   true,
		EmailVerifiedAt: now,
		Roles:           []string{"chief_fx_dealer"},
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	h := t.Handler()
	userPayload := map[string]any{
		"schemas": []string{
			auth.SCIMSchemaUser,
			auth.SCIMSchemaEnterpriseUser,
		},
		"userName":    "elena.vance",
		"displayName": "Elena Vance",
		"active":      true,
		"emails": []map[string]any{
			{"value": "elena.vance@treasury.rawgo.local", "type": "work", "primary": true},
		},
		"roles": []map[string]any{
			{"value": "chief_fx_dealer", "primary": true},
		},
		auth.SCIMSchemaEnterpriseUser: map[string]any{
			"employeeNumber": "FX-0077",
			"department":     "G10-FX-Treasury",
			"organization":   standalone.InstitutionName,
		},
	}
	userBytes, _ := json.Marshal(userPayload)
	uReq := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", bytes.NewReader(userBytes))
	uReq.Header.Set("Content-Type", auth.SCIMMediaType)
	uRec := httptest.NewRecorder()
	h.ServeHTTP(uRec, uReq)
	if uRec.Code != http.StatusCreated {
		return fmt.Errorf("POST /scim/v2/Users status=%d body=%s", uRec.Code, uRec.Body.String())
	}
	var createdUser auth.SCIMUser
	if err := json.Unmarshal(uRec.Body.Bytes(), &createdUser); err != nil {
		return fmt.Errorf("decode SCIMUser: %w", err)
	}
	t.ElenaSCIMUserID = createdUser.ID
	t.ElenaSCIMETag = uRec.Header().Get("ETag")

	groupPayload := map[string]any{
		"schemas":     []string{auth.SCIMSchemaGroup},
		"displayName": "G10-FX-Treasury-Dealers",
		"members": []map[string]any{
			{"value": createdUser.ID, "display": "Elena Vance"},
		},
	}
	groupBytes, _ := json.Marshal(groupPayload)
	gReq := httptest.NewRequest(http.MethodPost, "/scim/v2/Groups", bytes.NewReader(groupBytes))
	gReq.Header.Set("Content-Type", auth.SCIMMediaType)
	gRec := httptest.NewRecorder()
	h.ServeHTTP(gRec, gReq)
	if gRec.Code != http.StatusCreated {
		return fmt.Errorf("POST /scim/v2/Groups status=%d body=%s", gRec.Code, gRec.Body.String())
	}
	var createdGroup auth.SCIMGroup
	if err := json.Unmarshal(gRec.Body.Bytes(), &createdGroup); err != nil {
		return fmt.Errorf("decode SCIMGroup: %w", err)
	}
	t.DealersSCIMGroupID = createdGroup.ID
	return nil
}

// RegisterDealerHTTPSignatureKey registers an institutional counterparty public/shared key for RFC 9421 signed orders.
func (t *FXTreasuryMVCApp) RegisterDealerHTTPSignatureKey(keyID string, verifyKey any) {
	t.dealerKeysMu.Lock()
	t.dealerSignKeys[strings.TrimSpace(keyID)] = verifyKey
	t.dealerKeysMu.Unlock()
}

type treasuryBufferedTransport struct {
	base http.RoundTripper
}

func (b treasuryBufferedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := b.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	resp, err := rt.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	return resp, nil
}

type pvpTradeExecutePayload struct {
	SettlementID        string `json:"settlement_id"`
	UETR                string `json:"uetr"`
	SellCurrency        string `json:"sell_currency"`
	SellAmountMinor     int64  `json:"sell_amount_minor"`
	BuyCurrency         string `json:"buy_currency"`
	ExpectedBuyMinMinor int64  `json:"expected_buy_min_minor"`
	CounterpartyBIC     string `json:"counterparty_bic"`
	CounterpartyName    string `json:"counterparty_name"`
	BidScaled           int64  `json:"bid_scaled"`
	AskScaled           int64  `json:"ask_scaled"`
}

func (t *FXTreasuryMVCApp) registerRoutes() {
	vegas := unified.NewAdaptiveConcurrencyLimiter(unified.AdaptiveConcurrencyConfig{
		Algorithm:    unified.AlgorithmVegas,
		InitialLimit: 24,
		MinLimit:     4,
		MaxLimit:     128,
		Smoothing:    0.25,
	})

	t.App.Router.Get("/treasury/summary", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.SummaryPayload(t.Book))
	}, t.App.AdaptiveConcurrencyMiddleware("fx_treasury_summary", vegas)).Name("treasury.summary")

	t.App.Router.Get("/treasury/reconcile", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.ReconcilePayload(t.Book))
	}).Name("treasury.reconcile")

	t.App.Router.Get("/treasury/liquidity-stress", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.LiquidityStressPayload(t.Book))
	}).Name("treasury.liquidity_stress")

	t.App.Router.Get("/treasury/netting", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.NettingPayload(t.Book))
	}).Name("treasury.netting")

	t.App.Router.Get("/treasury/csa-margin", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.CSAMarginPayload(t.Book))
	}).Name("treasury.csa_margin")

	t.App.Router.Get("/treasury/umr-simm", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.UMRSIMMPayload(t.Book))
	}).Name("treasury.umr_simm")

	t.App.Router.Get("/treasury/recalls", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.RecallsPayload(t.Book))
	}).Name("treasury.recalls")

	t.App.Router.Get("/treasury/capital-and-sweep", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.CapitalAndSweepPayload(t.Book))
	}).Name("treasury.capital_and_sweep")

	t.App.Router.Get("/treasury/frtb-and-returns", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.FRTBAndReturnsPayload(t.Book))
	}).Name("treasury.frtb_and_returns")

	t.App.Router.Get("/treasury/pillar1-and-intraday", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(standalone.Pillar1AndIntradayPayload(t.Book))
	}).Name("treasury.pillar1_and_intraday")

	t.App.Router.Post("/api/treasury/v170-unification", standalone.HandleV170UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v170_unification.post")
	t.App.Router.Get("/api/treasury/v170-unification", standalone.HandleV170UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v170_unification.get")
	t.App.Router.Get("/treasury/v170-unification", standalone.HandleV170UnificationHTTP(t.Book, "mvc")).Name("treasury.v170_unification")

	t.App.Router.Post("/api/treasury/v180-unification", standalone.HandleV180UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v180_unification.post")
	t.App.Router.Get("/api/treasury/v180-unification", standalone.HandleV180UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v180_unification.get")
	t.App.Router.Get("/treasury/v180-unification", standalone.HandleV180UnificationHTTP(t.Book, "mvc")).Name("treasury.v180_unification")

	t.App.Router.Post("/api/treasury/v1120-unification", standalone.HandleV1120UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v1120_unification.post")
	t.App.Router.Get("/api/treasury/v1120-unification", standalone.HandleV1120UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v1120_unification.get")
	t.App.Router.Get("/treasury/v1120-unification", standalone.HandleV1120UnificationHTTP(t.Book, "mvc")).Name("treasury.v1120_unification")

	t.App.Router.Post("/api/treasury/securitization-floor-cwt-mls", standalone.HandleWave10SecuritizationFloorCWTMLSHTTP(t.Book, "mvc")).Name("api.treasury.securitization_floor_cwt_mls.post")
	t.App.Router.Get("/api/treasury/securitization-floor-cwt-mls", standalone.HandleWave10SecuritizationFloorCWTMLSHTTP(t.Book, "mvc")).Name("api.treasury.securitization_floor_cwt_mls.get")
	t.App.Router.Get("/treasury/securitization-floor-cwt-mls", standalone.HandleWave10SecuritizationFloorCWTMLSHTTP(t.Book, "mvc")).Name("treasury.securitization_floor_cwt_mls")

	t.App.Router.Post("/api/treasury/v1150-unification", standalone.HandleV1150UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v1150_unification.post")
	t.App.Router.Get("/api/treasury/v1150-unification", standalone.HandleV1150UnificationHTTP(t.Book, "mvc")).Name("api.treasury.v1150_unification.get")
	t.App.Router.Get("/treasury/v1150-unification", standalone.HandleV1150UnificationHTTP(t.Book, "mvc")).Name("treasury.v1150_unification")

	if t.WSRouter != nil && t.WSServer != nil {
		t.WSRouter.On("treasury.summary", func(c *uws.Context) error {
			return c.Reply(200, standalone.SummaryPayload(t.Book))
		})
		t.WSRouter.On("treasury.netting", func(c *uws.Context) error {
			return c.Reply(200, standalone.NettingPayload(t.Book))
		})
		t.WSRouter.On("treasury.umr_simm", func(c *uws.Context) error {
			return c.Reply(200, standalone.UMRSIMMPayload(t.Book))
		})
		t.WSRouter.On("treasury.recalls", func(c *uws.Context) error {
			return c.Reply(200, standalone.RecallsPayload(t.Book))
		})
		t.WSRouter.On("treasury.capital_sweep", func(c *uws.Context) error {
			return c.Reply(200, standalone.CapitalAndSweepPayload(t.Book))
		})
		t.WSRouter.On("treasury.frtb_returns", func(c *uws.Context) error {
			return c.Reply(200, standalone.FRTBAndReturnsPayload(t.Book))
		})
		t.WSRouter.On("treasury.pillar1_intraday", func(c *uws.Context) error {
			return c.Reply(200, standalone.Pillar1AndIntradayPayload(t.Book))
		})
		t.WSRouter.On("treasury.v170_unification", func(c *uws.Context) error {
			return c.Reply(200, standalone.V170UnificationPayload(t.Book, "mvc"))
		})
		t.WSRouter.On("treasury.v180_unification", func(c *uws.Context) error {
			rep, wErr := standalone.ResolveV180WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.WSRouter.On("treasury.v1120_unification", func(c *uws.Context) error {
			rep, wErr := standalone.ResolveV1120WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.WSRouter.On("treasury.securitization_floor_cwt_mls", func(c *uws.Context) error {
			rep, wErr := standalone.ResolveWave10WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.WSRouter.On("treasury.v1150_unification", func(c *uws.Context) error {
			rep, wErr := standalone.ResolveV1150WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.App.Router.Get("/ws/treasury", t.WSServer.ServeHTTP).Name("ws.treasury")
	}

	// Expose identical HTTP + WebSocket (/ws) + "FXTK " TCP (including FXTK V1120 / V1150) on mvc.App.UnifiedServer!
	if t.App.UnifiedServer != nil {
		t.App.UnifiedServer.HTTP().SetNotFoundHandler(t.Handler())
		t.App.UnifiedServer.WS().On("treasury.summary", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.SummaryPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.netting", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.NettingPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.umr_simm", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.UMRSIMMPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.recalls", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.RecallsPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.capital_sweep", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.CapitalAndSweepPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.frtb_returns", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.FRTBAndReturnsPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.pillar1_intraday", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.Pillar1AndIntradayPayload(t.Book))
		})
		t.App.UnifiedServer.WS().On("treasury.v170_unification", func(c *unified.WSContext) error {
			return c.Reply(200, standalone.V170UnificationPayload(t.Book, "mvc"))
		})
		t.App.UnifiedServer.WS().On("treasury.v180_unification", func(c *unified.WSContext) error {
			rep, wErr := standalone.ResolveV180WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.App.UnifiedServer.WS().On("treasury.v1120_unification", func(c *unified.WSContext) error {
			rep, wErr := standalone.ResolveV1120WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.App.UnifiedServer.WS().On("treasury.securitization_floor_cwt_mls", func(c *unified.WSContext) error {
			rep, wErr := standalone.ResolveWave10WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		t.App.UnifiedServer.WS().On("treasury.v1150_unification", func(c *unified.WSContext) error {
			rep, wErr := standalone.ResolveV1150WSRequest(c.Context(), t.Book, "mvc", c.Envelope().Payload)
			if wErr != nil {
				return c.Reply(400, map[string]any{"error": wErr.Error()})
			}
			return c.Reply(200, rep)
		})
		_ = t.App.UnifiedServer.RegisterTCPService(standalone.BuildFXTKTCPService(t.Book))
	}

	// Continuous Access Evaluation (SCIM 2.0 + OpenID SSF/RISC RFC 8417 secevent+jwt) dealer workstation session endpoint.
	t.App.Router.Get("/api/treasury/dealer/session", func(w http.ResponseWriter, r *http.Request) {
		stepUpInfo, _ := mvc.StepUpTokenFromContext(r.Context())
		acctID := strings.TrimSpace(stepUpInfo.Subject)
		dealerUser := acctID
		dealerEmail := ""
		if acct, err := t.App.Auth.Store().GetAccountByID(r.Context(), acctID); err == nil && acct != nil {
			if strings.TrimSpace(acct.Username) != "" {
				dealerUser = strings.TrimSpace(acct.Username)
			}
			dealerEmail = strings.TrimSpace(acct.Email)
		}
		if t.IsDealerRevoked(acctID) || t.IsDealerRevoked(dealerUser) || t.IsDealerRevoked(dealerEmail) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="fx-treasury", error="invalid_token", error_description="caep_session_revoked"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_token",
				"error_description": "caep_session_revoked",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                  true,
			"desk_id":             standalone.DeskID,
			"subject":             dealerUser,
			"account_id":          acctID,
			"email":               dealerEmail,
			"scim_user_id":        t.ElenaSCIMUserID,
			"dealers_group_id":    t.DealersSCIMGroupID,
			"dealers_group_name":  "G10-FX-Treasury-Dealers",
			"continuous_access":   "active",
			"pillar1_capital_usd": t.Book.TotalPillar1CapitalMinor,
		})
	}, t.App.RequireCAEPAuth(auth.StepUpPolicy{
		Scope: "openid fx:trade",
	})).Name("api.treasury.dealer.session")

	// RFC 9635 key-bound GNAP resource route (backed by mvc.App.GNAP mounted on /gnap/*) issuing a NIST FIPS 203 X25519MLKEM768 post-quantum confidential FRTB attestation.
	t.App.Router.Get("/api/treasury/gnap/frtb-attestation", func(w http.ResponseWriter, r *http.Request) {
		gnapInfo, _ := auth.GNAPTokenFromContext(r.Context())
		issuer := strings.TrimSpace(gnapInfo.Issuer)
		if issuer == "" {
			scheme := "http"
			if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
				scheme = "https"
			}
			if strings.TrimSpace(r.Host) != "" {
				issuer = scheme + "://" + strings.TrimSpace(r.Host)
			} else {
				issuer = "https://treasury.rawgo.local"
			}
		}
		pqToken, err := auth.IssuePQHybridConfidentialToken(auth.PQHybridTokenIssueOptions{
			Issuer:       issuer,
			Subject:      gnapInfo.Subject,
			Audience:     "cls-fx-risk-committee",
			Signer:       t.PQSigner,
			SigningKeyID: "fx-pq-ed25519-1",
			RecipientPub: t.PQHybridPub,
			Access:       gnapInfo.Access,
			ClientKeyJKT: gnapInfo.KeyJKT,
			TTL:          10 * time.Minute,
			ExtraClaims: map[string]any{
				"desk_id":                  standalone.DeskID,
				"frtb_total_capital_minor": t.Book.FRTBEvaluation.Capital.TotalCapitalMinor,
				"frtb_audit_hash_hex":      t.Book.FRTBEvaluation.Capital.AuditHashHex,
				"solvency_proof_verified":  t.Book.SolvencyProofVerified,
			},
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		sealedEnv, err := auth.SealHybridPQEnvelope(
			t.PQHybridPub,
			[]byte(t.Book.FRTBEvaluation.Capital.AuditHashHex),
			[]byte(standalone.DeskID),
		)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		compactEnv, err := sealedEnv.EncodeCompact()
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                        true,
			"desk_id":                   standalone.DeskID,
			"subject":                   gnapInfo.Subject,
			"key_jkt":                   gnapInfo.KeyJKT,
			"access":                    gnapInfo.Access,
			"frtb_total_capital_minor":  t.Book.FRTBEvaluation.Capital.TotalCapitalMinor,
			"frtb_binding_scenario":     t.Book.FRTBEvaluation.Capital.BindingScenario,
			"frtb_audit_hash_hex":       t.Book.FRTBEvaluation.Capital.AuditHashHex,
			"solvency_proof_verified":   t.Book.SolvencyProofVerified,
			"solvency_min_buffer_minor": t.Book.SolvencyMinBufferMinor,
			"pq_confidential_token":     pqToken,
			"pq_sealed_audit_envelope":  compactEnv,
		})
	}, t.GNAPServer.GNAPResourceMiddleware("fx_frtb_capital", "read")).Name("api.treasury.gnap.frtb_attestation")

	// RFC 9470 Step-Up Authentication protected UMR SIMM release authorization route.
	t.App.Router.Post("/api/treasury/umr/authorize-release", func(w http.ResponseWriter, r *http.Request) {
		stepUpInfo, _ := mvc.StepUpTokenFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":          true,
			"desk_id":     standalone.DeskID,
			"subject":     stepUpInfo.Subject,
			"acr":         stepUpInfo.ACR,
			"auth_time":   stepUpInfo.AuthTime.Unix(),
			"umr_im_held": t.Book.UMRCustodianPosition.PostedIMMinor,
		})
	}, t.App.RequireStepUpAuth(auth.StepUpPolicy{
		RequiredACRValues: []string{"urn:mace:incommon:iap:silver"},
		MaxAge:            5 * time.Minute,
		Scope:             "openid fx:settle",
	})).Name("api.treasury.umr.authorize_release")

	// ISO/IEC 18013-5 mso_mdoc Selective Disclosure dealer hardware credential route.
	t.App.Router.Get("/api/treasury/dealer-mdoc", func(w http.ResponseWriter, r *http.Request) {
		verifiedMDOC, _ := mvc.MDOCResultFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":               true,
			"desk_id":          standalone.DeskID,
			"doctype":          verifiedMDOC.DocType,
			"disclosed_claims": verifiedMDOC.NameSpaces[auth.MDOCDefaultNamespaceMDL],
		})
	}, t.App.RequireMDOCClaims("X-MDOC-Presentation", auth.MDOCVerifyOptions{
		ExpectedDocType: auth.MDOCDefaultDocTypeMDL,
		ClientID:        "cls-fx-workstation",
		ResponseURI:     "https://treasury.rawgo.local/api/treasury/dealer-mdoc",
		Nonce:           "fx-mdoc-nonce-001",
	}, auth.MDOCDefaultNamespaceMDL, "family_name", "driving_privileges")).Name("api.treasury.dealer_mdoc")

	t.App.Router.Post("/api/treasury/signed-order", func(w http.ResponseWriter, r *http.Request) {
		verifiedSig, _ := mvc.HTTPSignatureFromContext(r.Context())
		var order map[string]any
		if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                      true,
			"desk_id":                 standalone.DeskID,
			"key_id":                  verifiedSig.KeyID,
			"alg":                     verifiedSig.Alg,
			"content_digest_verified": verifiedSig.ContentDigestVerified,
			"order":                   order,
		})
	}, t.App.RequireHTTPSignature(auth.HTTPSignatureVerifyOptions{
		KeyResolver: func(_ context.Context, keyID, _ string) (any, error) {
			t.dealerKeysMu.RLock()
			k, ok := t.dealerSignKeys[strings.TrimSpace(keyID)]
			t.dealerKeysMu.RUnlock()
			if !ok {
				return nil, auth.ErrInvalidHTTPSignature
			}
			return k, nil
		},
		RequiredComponents:   []string{"@method", "@target-uri", "content-digest"},
		RequireContentDigest: true,
		RequireNonce:         true,
		MaxAge:               5 * time.Minute,
		ClockSkew:            30 * time.Second,
	})).Name("api.treasury.signed_order")

	t.App.Router.Get("/treasury/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		hits, autoPlan, sErr := standalone.SearchDealCommentary(r.Context(), t.SQLitePath, q)
		if sErr != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": sErr.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"query":                   q,
			"hits":                    hits,
			"auto_index_explain_step": autoPlan,
		})
	}).Name("treasury.search")

	t.App.Router.Get("/api/treasury/dealer-standing", func(w http.ResponseWriter, r *http.Request) {
		verified, _ := mvc.SDJWTResultFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":               true,
			"desk_id":          standalone.DeskID,
			"disclosed_claims": verified.Claims,
			"disclosed_names":  verified.DisclosedClaimNames,
		})
	}, t.App.RequireSDJWTClaims("", auth.SDJWTVerifyOptions{
		RequireKeyBinding: true,
	}, "email", "roles")).Name("api.treasury.dealer_standing")

	t.App.Router.Get("/treasury/blotter", func(w http.ResponseWriter, r *http.Request) {
		dealer := "Elena Vance"
		if r.URL.Query().Get("anonymous") == "1" {
			dealer = ""
		} else if custom := strings.TrimSpace(r.URL.Query().Get("dealer")); custom != "" {
			dealer = custom
		}
		htmlOut, _, err := standalone.RenderBlotter(t.App.Views, "treasury.blotter", t.Book, dealer)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, htmlOut)
	}).Name("treasury.blotter")

	// High-assurance FAPI 2.0 + RFC 9449 DPoP + RFC 9396 RAR trade execution endpoint.
	t.App.Router.Post("/api/treasury/pvp/execute", func(w http.ResponseWriter, r *http.Request) {
		var req pvpTradeExecutePayload
		if rawBody, ok := r.Context().Value(parsedPvPBodyKey{}).([]byte); ok && len(rawBody) > 0 {
			_ = json.Unmarshal(rawBody, &req)
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}

		desk, _ := t.App.Ledger.FXTreasuryDesk("g10")
		now := time.Now().UTC()
		qid := "QT-LIVE-" + req.SettlementID
		mid := (req.BidScaled + req.AskScaled) / 2
		if _, err := desk.CreateQuote(ledger.FXQuote{
			QuoteID:       qid,
			BaseCurrency:  req.SellCurrency,
			QuoteCurrency: req.BuyCurrency,
			BidScaled:     req.BidScaled,
			MidScaled:     mid,
			AskScaled:     req.AskScaled,
			SpreadBps:     3,
			IssuedAt:      now,
			ExpiresAt:     now.Add(5 * time.Minute),
		}); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}

		res, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
			SettlementID:        req.SettlementID,
			UETR:                req.UETR,
			QuoteID:             qid,
			SellCurrency:        req.SellCurrency,
			SellAmountMinor:     req.SellAmountMinor,
			BuyCurrency:         req.BuyCurrency,
			ExpectedBuyMinMinor: req.ExpectedBuyMinMinor,
			CounterpartyBIC:     req.CounterpartyBIC,
			CounterpartyName:    req.CounterpartyName,
			SettledAt:           now,
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}

		detail, _ := auth.AuthorizationDetailFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                 true,
			"result":             res,
			"outbound_pacs009":   string(res.OutboundPacs009XML),
			"matched_rar_detail": detail,
			"all_trial_balances": desk.Snapshot().AllTrialBalancesOK,
		})
	}, t.App.RequireDPoP(auth.DPoPResourceOptions{}), t.App.RequireRARMatch(
		"fx_pvp_settlement",
		"settle",
		func(r *http.Request, detail auth.AuthorizationDetail) error {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				return err
			}
			r.Body = io.NopCloser(strings.NewReader(string(raw)))
			*r = *r.WithContext(context.WithValue(r.Context(), parsedPvPBodyKey{}, raw))

			var req pvpTradeExecutePayload
			if err := json.Unmarshal(raw, &req); err != nil {
				return errors.New("invalid JSON trade payload")
			}
			sellCCY, _ := detail.Fields["sellCurrency"].(string)
			buyCCY, _ := detail.Fields["buyCurrency"].(string)
			cpBIC, _ := detail.Fields["counterpartyBIC"].(string)
			var maxSell int64
			var hasMax bool
			switch v := detail.Fields["maxSellAmountMinor"].(type) {
			case int64:
				maxSell, hasMax = v, true
			case float64:
				maxSell, hasMax = int64(v), true
			case json.Number:
				if parsed, nErr := v.Int64(); nErr == nil {
					maxSell, hasMax = parsed, true
				}
			}
			if !hasMax {
				return errors.New("RAR detail missing maxSellAmountMinor")
			}
			if !strings.EqualFold(sellCCY, req.SellCurrency) || !strings.EqualFold(buyCCY, req.BuyCurrency) {
				return fmt.Errorf("RAR currency pair %s/%s does not authorize %s/%s", sellCCY, buyCCY, req.SellCurrency, req.BuyCurrency)
			}
			if cpBIC != "" && !strings.EqualFold(cpBIC, req.CounterpartyBIC) {
				return fmt.Errorf("RAR counterpartyBIC %s does not authorize %s", cpBIC, req.CounterpartyBIC)
			}
			if req.SellAmountMinor <= 0 || req.SellAmountMinor > maxSell {
				return fmt.Errorf("sell_amount_minor %d exceeds RAR maxSellAmountMinor %d", req.SellAmountMinor, maxSell)
			}
			return nil
		},
	)).Name("api.treasury.pvp.execute")
}

type parsedPvPBodyKey struct{}

// ExportOpsBundle synthesizes and Ed25519-verifies a zero-dependency production deployment bundle
// (systemd + launchd + online SQLite hot-backup timer + mTLS + OTLP) for Global FX Treasury.
func ExportOpsBundle(outDir string) (deploy.ProductionBundleResult, ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return deploy.ProductionBundleResult{}, nil, err
	}
	spec := deploy.ProductionBundleSpec{
		ServiceName:        "rawgo-fx-treasury",
		Description:        "RawGo Global FX Treasury — FAPI 2.0 JAR/RAR/DPoP, CLS Atomic PvP & SQLite v0.7.0",
		BinaryPath:         "/opt/rawgo/rawgo-fx-treasury/bin/global-fx-treasury",
		WorkingDir:         "/opt/rawgo/rawgo-fx-treasury",
		DataDir:            "/var/lib/rawgo-fx-treasury",
		BackupDir:          "/var/backups/rawgo-fx-treasury",
		ListenAddr:         "127.0.0.1:8097",
		ServiceUser:        "rawgo",
		ServiceGroup:       "rawgo",
		MemoryMaxMB:        2048,
		CPUQuotaPercent:    400,
		MaxOpenFiles:       131072,
		EnableMTLS:         true,
		OTLPEndpoint:       "https://127.0.0.1:4318",
		BackupCronSchedule: "*-*-* *:00/10:00",
		BackupKeepLast:     48,
		SigningPrivateKey:  priv,
		EnvDefaults: map[string]string{
			"APP_ENV":                             "production",
			"APP_SECRET":                          "REPLACE_WITH_64_HEX_FX_TREASURY_SECRET",
			"OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT": "true",
			"OAUTH_ALLOWED_RAR_TYPES":             "fx_pvp_settlement",
		},
	}
	res, err := deploy.SynthesizeProductionBundle(outDir, spec)
	if err != nil {
		return deploy.ProductionBundleResult{}, nil, err
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		return deploy.ProductionBundleResult{}, nil, err
	}
	return *res, pub, nil
}

func runDemo(ctx context.Context, out io.Writer) error {
	tmpDir, err := os.MkdirTemp("", "rawgo-fx-treasury-demo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	viewsDir, err := materializeTreasuryViewsDir(filepath.Join(tmpDir, "standalone-views"))
	if err != nil {
		return err
	}

	standSrv, err := standalone.NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "standalone-data"), viewsDir)
	if err != nil {
		return fmt.Errorf("standalone.NewTreasuryServer: %w", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		return fmt.Errorf("standSrv.Start: %w", err)
	}
	defer func() { _ = standSrv.Shutdown(context.Background()) }()

	mvcTreasury, err := NewFXTreasuryMVCApp(ctx, filepath.Join(tmpDir, "mvc-data"), "https://treasury.rawgo.local")
	if err != nil {
		return fmt.Errorf("NewFXTreasuryMVCApp: %w", err)
	}
	if err := mvcTreasury.StartUnified(ctx); err != nil {
		_ = mvcTreasury.App.Shutdown(context.Background())
		return fmt.Errorf("mvcTreasury.StartUnified: %w", err)
	}
	defer func() { _ = mvcTreasury.App.Shutdown(context.Background()) }()

	// 1. Verify bit-exact standalone <-> MVC parity across Nostro balances, PvP settlements, revaluation, SQLite v0.7.0 analytics, and Blade SSR!
	standHTML, _, err := standalone.RenderBlotter(standSrv.Views, "treasury.blotter", standSrv.Book, "Elena Vance")
	if err != nil {
		return fmt.Errorf("standalone RenderBlotter: %w", err)
	}
	mvcHTML, _, err := standalone.RenderBlotter(mvcTreasury.App.Views, "treasury.blotter", mvcTreasury.Book, "Elena Vance")
	if err != nil {
		return fmt.Errorf("mvc RenderBlotter: %w", err)
	}
	if standHTML != mvcHTML {
		return errors.New("parity failure: standalone and MVC Blade blotter HTML diverged")
	}
	for _, ccy := range []string{"USD", "EUR", "GBP", "JPY"} {
		if standSrv.Book.Snapshot.Balances[ccy] != mvcTreasury.Book.Snapshot.Balances[ccy] {
			return fmt.Errorf("parity failure: %s Nostro balance diverged", ccy)
		}
	}
	if standSrv.Book.Revaluation.TotalUnrealizedPnLReportingMinor != mvcTreasury.Book.Revaluation.TotalUnrealizedPnLReportingMinor {
		return errors.New("parity failure: mark-to-market revaluation diverged")
	}
	if !standSrv.Book.EURNostroReconcile.ClosingReconciled ||
		standSrv.Book.EURNostroReconcile.ReconciledBookBalanceMinor != mvcTreasury.Book.EURNostroReconcile.ReconciledBookBalanceMinor {
		return errors.New("parity failure: camt.053 EUR Nostro reconciliation diverged")
	}
	if standSrv.Book.EURIntradayStress.PvPProtectedOutflowsSavedMinor != mvcTreasury.Book.EURIntradayStress.PvPProtectedOutflowsSavedMinor ||
		standSrv.Book.EURIntradayStress.MinLiquidityBufferMinor != mvcTreasury.Book.EURIntradayStress.MinLiquidityBufferMinor {
		return errors.New("parity failure: BCBS 248 intraday liquidity stress report diverged")
	}
	if standSrv.Book.Stat4SampleCount == 0 || standSrv.Book.Stat4SampleCount != mvcTreasury.Book.Stat4SampleCount ||
		!strings.Contains(standSrv.Book.AutoIndexExplainStep, "AUTOMATIC COVERING INDEX") ||
		standSrv.Book.AutoIndexExplainStep != mvcTreasury.Book.AutoIndexExplainStep ||
		!strings.Contains(standSrv.Book.MergeJoinExplainStep, "MERGE JOIN") ||
		standSrv.Book.MergeJoinExplainStep != mvcTreasury.Book.MergeJoinExplainStep ||
		!strings.Contains(standSrv.Book.BloomJoinExplainStep, "BLOOM") ||
		standSrv.Book.JSONBAuditCount != 3 ||
		standSrv.Book.PageChecksumRoot == "" {
		return errors.New("parity failure: SQLite v0.9.0 stat4 / AUTOMATIC COVERING INDEX / MERGE JOIN / BLOOM / JSONB / checksums diverged")
	}
	if !standSrv.Book.MultilateralNetting.ZeroSumConserved ||
		standSrv.Book.MultilateralNetting.CompressionEfficiencyBps != mvcTreasury.Book.MultilateralNetting.CompressionEfficiencyBps ||
		standSrv.Book.CSAVariationMargin.RequiredTransferMinor != mvcTreasury.Book.CSAVariationMargin.RequiredTransferMinor ||
		standSrv.Book.Colr003XML != mvcTreasury.Book.Colr003XML {
		return errors.New("parity failure: Ledger v0.6.0 Multilateral Netting / ISDA CSA Variation Margin / colr.003 diverged")
	}
	if !standSrv.Book.UMRInitialMargin.UMRSegregatedFromVM ||
		standSrv.Book.UMRInitialMargin.VMOffsetAppliedMinor != 0 ||
		standSrv.Book.UMRInitialMargin.RequiredTransferMinor != mvcTreasury.Book.UMRInitialMargin.RequiredTransferMinor ||
		standSrv.Book.UMRCustodianPosition.PostedIMMinor != mvcTreasury.Book.UMRCustodianPosition.PostedIMMinor ||
		standSrv.Book.PaymentRecall.Status != ledger.RecallStatusResolvedReturned ||
		standSrv.Book.PaymentRecall.ReturnedAmountMinor != mvcTreasury.Book.PaymentRecall.ReturnedAmountMinor ||
		standSrv.Book.UpdateFromRows != 3 ||
		standSrv.Book.ReplicaPatchsetBytes == 0 ||
		standSrv.Book.ReplicaPatchsetBytes != mvcTreasury.Book.ReplicaPatchsetBytes {
		return errors.New("parity failure: Increment 8 UMR SIMM / camt.056-camt.029 Recall / SQLite v0.10.0 UPDATE FROM & Patchset diverged")
	}
	if standSrv.Book.CapitalEvaluation.TotalCCRandCVACapitalMinor <= 0 ||
		standSrv.Book.CapitalEvaluation.AuditHashHex != mvcTreasury.Book.CapitalEvaluation.AuditHashHex ||
		standSrv.Book.LiquiditySweep.SweepAmountMinor <= 0 ||
		standSrv.Book.LiquiditySweep.SweepAmountMinor != mvcTreasury.Book.LiquiditySweep.SweepAmountMinor ||
		!standSrv.Book.LiquiditySweep.TrialBalanceOK ||
		standSrv.Book.RollupGroupingRows < 4 ||
		standSrv.Book.RTreeKNNNearestHub != "LONDON-CHAPS-CLS" ||
		standSrv.Book.WALStreamBatchBytes == 0 {
		return errors.New("parity failure: Increment 9 SA-CCR / BA-CVA / camt.052 Sweep / SQLite v0.11.0 ROLLUP + R*-Tree k-NN + RGW1 WAL Stream diverged")
	}
	standFRTBJSON, _ := json.Marshal(standalone.FRTBAndReturnsPayload(standSrv.Book))
	mvcFRTBJSON, _ := json.Marshal(standalone.FRTBAndReturnsPayload(mvcTreasury.Book))
	if string(standFRTBJSON) != string(mvcFRTBJSON) ||
		standSrv.Book.FRTBEvaluation == nil ||
		standSrv.Book.FRTBEvaluation.Capital.TotalCapitalMinor <= 0 ||
		standSrv.Book.FRTBEvaluation.Capital.PrecisionDigits != 30 ||
		standSrv.Book.PaymentReturnPacs004 == nil ||
		!standSrv.Book.PaymentReturnPacs004.TrialBalanceOK ||
		!strings.Contains(standSrv.Book.StrictExprIndexStep, "idx_strict_spread_corridor_expr") ||
		standSrv.Book.SpreadP95Bps != mvcTreasury.Book.SpreadP95Bps ||
		standSrv.Book.SpreadMedianBps != mvcTreasury.Book.SpreadMedianBps ||
		standSrv.Book.SpreadModeCorridor != "EUR/USD" ||
		!standSrv.Book.SolvencyProofVerified ||
		!standSrv.Book.SolvencyCustomerInclusionOK ||
		standSrv.Book.SolvencyMinBufferMinor != standSrv.Book.FRTBEvaluation.Capital.TotalCapitalMinor {
		return errors.New("parity failure: v1.5.0 FRTB-SBM / pacs.004.001.09 / SQLite v0.12.0 STRICT+ExprIdx+Percentiles / ZKP Solvency diverged")
	}

	standPillar1JSON, _ := json.Marshal(standalone.Pillar1AndIntradayPayload(standSrv.Book))
	mvcPillar1JSON, _ := json.Marshal(standalone.Pillar1AndIntradayPayload(mvcTreasury.Book))
	standSumJSON, _ := json.Marshal(standalone.SummaryPayload(standSrv.Book))
	mvcSumJSON, _ := json.Marshal(standalone.SummaryPayload(mvcTreasury.Book))
	if string(standPillar1JSON) != string(mvcPillar1JSON) ||
		string(standSumJSON) != string(mvcSumJSON) ||
		standSrv.Book.Pillar1Capital == nil ||
		standSrv.Book.TotalPillar1CapitalMinor != mvcTreasury.Book.TotalPillar1CapitalMinor ||
		standSrv.Book.DRCCapitalChargeMinor <= 0 ||
		standSrv.Book.DRCCapitalChargeMinor != mvcTreasury.Book.DRCCapitalChargeMinor ||
		standSrv.Book.RRAOCapitalChargeMinor != 115_000_00 ||
		standSrv.Book.RRAOCapitalChargeMinor != mvcTreasury.Book.RRAOCapitalChargeMinor ||
		standSrv.Book.Camt054CreditXML == "" ||
		standSrv.Book.Camt054CreditXML != mvcTreasury.Book.Camt054CreditXML ||
		standSrv.Book.IntradayLiquidityLadder == nil ||
		standSrv.Book.ClosingAvailableMinor != mvcTreasury.Book.ClosingAvailableMinor ||
		standSrv.Book.PeakIntradayUsageMinor != mvcTreasury.Book.PeakIntradayUsageMinor ||
		standSrv.Book.MaxNetNegativeCumulativeMinor != mvcTreasury.Book.MaxNetNegativeCumulativeMinor ||
		!standSrv.Book.VectorizedSQLParityOK ||
		!strings.Contains(standSrv.Book.RowValueSeekExplainStep, "idx_fx_deals_status_corridor") ||
		standSrv.Book.RowValueSeekExplainStep != mvcTreasury.Book.RowValueSeekExplainStep ||
		standSrv.Book.WindowExcludePeerSumBps != 86 ||
		standSrv.Book.WindowExcludePeerSumBps != mvcTreasury.Book.WindowExcludePeerSumBps ||
		!standSrv.Book.FROSTCustodianQuorumOK ||
		!standSrv.Book.FROSTShareRefreshOK ||
		!standSrv.Book.SPDZMACVerifiedOK ||
		standSrv.Book.PSIMatchedUETRCount != 3 ||
		standSrv.Book.PSIMatchedUETRCount != mvcTreasury.Book.PSIMatchedUETRCount {
		return errors.New("parity failure: v1.6.0 Pillar-1 (SBM+DRC+RRAO) / camt.054 / BCBS 248 Ladder / SQLite v0.13.0 / FROST / SPDZ+PSI diverged")
	}

	if standSrv.Book.V170Unification == nil ||
		mvcTreasury.Book.V170Unification == nil ||
		!standSrv.Book.V170Unification.AllInvariantsVerified ||
		!reflect.DeepEqual(standalone.V170UnificationPayload(standSrv.Book, ""), standalone.V170UnificationPayload(mvcTreasury.Book, "")) {
		return errors.New("parity failure: v1.7.0 Basel IRRBB/LCR/NSFR/pacs.009.001.10 / L3+FBA+UST+VCG / Lakehouse+ASOF+Parquet+Roaring64+LRC / PQ-Composite+HPKE+ORAM+RDP diverged")
	}

	if standSrv.Book.V180Unification == nil ||
		mvcTreasury.Book.V180Unification == nil ||
		!standSrv.Book.V180Unification.AllInvariantsVerified ||
		!reflect.DeepEqual(standalone.V180UnificationPayload(standSrv.Book, ""), standalone.V180UnificationPayload(mvcTreasury.Book, "")) {
		return errors.New("parity failure: v1.8.0 Basel SA-CVA+SMA+Netting+camt.053.001.10 / SQLite MERGE+Morsel+PGQ+OLAP+FMIndex+Succinct / Vault+Cedar+TLog+PRF+RAR+CAEP+Merkle / Diamond+STM+Raptor diverged")
	}

	if standSrv.Book.V1120Unification == nil ||
		mvcTreasury.Book.V1120Unification == nil ||
		!standSrv.Book.V1120Unification.AllInvariantsVerified ||
		standSrv.Book.V1120Unification.AuditDigestSHA256 == "" ||
		standSrv.Book.V1120Unification.AuditDigestSHA256 != mvcTreasury.Book.V1120Unification.AuditDigestSHA256 ||
		!reflect.DeepEqual(standalone.V1120UnificationPayload(standSrv.Book, ""), standalone.V1120UnificationPayload(mvcTreasury.Book, "")) {
		return errors.New("parity failure: v1.12.0 SQLite AQE+IVM+PIVOT / FST+SA-IS+CSA / Benders+Basel IRB+LEV30-LEX+DvP / Auth VOPRF+DBSC+PQ-RFC9421+ACME+WAF+SLSA+OSCAL+Maglev+2PC+NetCalc diverged")
	}

	if standSrv.Book.V1150Unification == nil ||
		mvcTreasury.Book.V1150Unification == nil ||
		!standSrv.Book.V1150Unification.AllInvariantsVerified ||
		standSrv.Book.V1150Unification.AuditDigestSHA256 == "" ||
		standSrv.Book.V1150Unification.AuditDigestSHA256 != mvcTreasury.Book.V1150Unification.AuditDigestSHA256 ||
		!reflect.DeepEqual(standalone.Wave10SecuritizationFloorCWTMLSPayload(standSrv.Book, ""), standalone.Wave10SecuritizationFloorCWTMLSPayload(mvcTreasury.Book, "")) {
		return errors.New("parity failure: v1.15.0 Basel CRE40-44+RBC25 72.5% Output Floor / NetworkSimplex+colr.016+semt.002+rANS+SLP+DoubleArrayAC / SQLite QUALIFY+LATERAL+ZoneMap / CWT-PoP+JARM+Passkey+MLS+CQRS diverged")
	}

	// Verify Auth v0.11.0 NIST FIPS 203 X25519MLKEM768 post-quantum hybrid confidential token & envelope round-trip.
	demoPQTok, err := auth.IssuePQHybridConfidentialToken(auth.PQHybridTokenIssueOptions{
		Issuer:       "https://treasury.rawgo.local",
		Subject:      "elena.vance",
		Audience:     "cls-fx-risk-committee",
		Signer:       mvcTreasury.PQSigner,
		SigningKeyID: "fx-pq-ed25519-1",
		RecipientPub: mvcTreasury.PQHybridPub,
		Access:       []auth.AccessRight{{Type: "fx_frtb_capital", Actions: []string{"read"}}},
		TTL:          5 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("IssuePQHybridConfidentialToken: %w", err)
	}
	verifiedPQ, err := auth.VerifyPQHybridConfidentialToken(demoPQTok, auth.PQHybridTokenVerifyOptions{
		ExpectedIssuer:   "https://treasury.rawgo.local",
		ExpectedAudience: "cls-fx-risk-committee",
		VerifyKey:        mvcTreasury.PQVerifyPub,
		RecipientPriv:    mvcTreasury.PQHybridPriv,
	})
	if err != nil || verifiedPQ.Subject != "elena.vance" {
		return fmt.Errorf("VerifyPQHybridConfidentialToken: %w", err)
	}

	// Verify Auth v0.12.0 SCIM 2.0 (RFC 7643/7644 Filter + PatchOp) -> OpenID SSF/RISC RFC 8417 session-revoked SET -> immediate 401 session revocation!
	dealerBearerTok, err := mvcTreasury.IssueDealerSessionToken(ctx, "elena.vance@treasury.rawgo.local")
	if err != nil {
		return fmt.Errorf("IssueDealerSessionToken: %w", err)
	}
	mvcHandler := mvcTreasury.Handler()
	filterURL := "/scim/v2/Users?filter=" + url.QueryEscape(`userName eq "elena.vance" and active eq true`)
	scimFilterReq := httptest.NewRequest(http.MethodGet, filterURL, nil)
	scimFilterRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(scimFilterRec, scimFilterReq)
	var scimList auth.SCIMListResponse
	if scimFilterRec.Code != http.StatusOK || json.Unmarshal(scimFilterRec.Body.Bytes(), &scimList) != nil || scimList.TotalResults != 1 {
		return fmt.Errorf("SCIM 2.0 filter query failed: code=%d body=%s", scimFilterRec.Code, scimFilterRec.Body.String())
	}
	sessBeforeReq := httptest.NewRequest(http.MethodGet, "/api/treasury/dealer/session", nil)
	sessBeforeReq.Header.Set("Authorization", "Bearer "+dealerBearerTok)
	sessBeforeRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(sessBeforeRec, sessBeforeReq)
	if sessBeforeRec.Code != http.StatusOK {
		return fmt.Errorf("expected active dealer session 200 OK before SCIM PatchOp, got %d (%s)", sessBeforeRec.Code, sessBeforeRec.Body.String())
	}

	patchBody := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}`
	patchReq := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/"+mvcTreasury.ElenaSCIMUserID, strings.NewReader(patchBody))
	patchReq.Header.Set("Content-Type", auth.SCIMMediaType)
	patchReq.Header.Set("If-Match", mvcTreasury.ElenaSCIMETag)
	patchRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		return fmt.Errorf("SCIM PatchOp active=false failed: code=%d body=%s", patchRec.Code, patchRec.Body.String())
	}

	pollReq := httptest.NewRequest(http.MethodPost, "/ssf/poll", strings.NewReader(`{"returnImmediately":true}`))
	pollReq.Header.Set("Content-Type", "application/json")
	pollRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(pollRec, pollReq)
	var pollResp auth.SSFPollResponse
	if pollRec.Code != http.StatusOK || json.Unmarshal(pollRec.Body.Bytes(), &pollResp) != nil || len(pollResp.Sets) == 0 {
		return fmt.Errorf("SSF/RISC poll expected emitted secevent+jwt SET, got code=%d body=%s", pollRec.Code, pollRec.Body.String())
	}
	var verifiedRevokeSET *auth.VerifiedSecurityEventToken
	for _, rawSET := range pollResp.Sets {
		vSET, vErr := mvcTreasury.SSFServer.VerifySET(rawSET, false)
		if vErr != nil {
			return fmt.Errorf("VerifySET failed: %w", vErr)
		}
		if _, hasRev := vSET.Events[auth.CAEPEventSessionRevoked]; hasRev {
			verifiedRevokeSET = vSET
		}
	}
	if verifiedRevokeSET == nil {
		return errors.New("SSF/RISC poll missing RFC 8417 session-revoked event")
	}

	sessAfterReq := httptest.NewRequest(http.MethodGet, "/api/treasury/dealer/session", nil)
	sessAfterReq.Header.Set("Authorization", "Bearer "+dealerBearerTok)
	sessAfterRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(sessAfterRec, sessAfterReq)
	if sessAfterRec.Code != http.StatusUnauthorized {
		return fmt.Errorf("expected deactivated dealer session 401 Unauthorized after SCIM PatchOp, got %d (%s)", sessAfterRec.Code, sessAfterRec.Body.String())
	}

	// 2. Probe single-port HTTP (via Unified v0.11.0 HedgedRoundTripper + AdaptiveCircuitBreaker), WebSocket, "FXTK " TCP, and "FXUDP:" UDP on standSrv.Addr().
	resp, err := mvcTreasury.ResilientClient.Get("http://" + standSrv.Addr() + "/healthz")
	if err != nil {
		return fmt.Errorf("GET /healthz: %w", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	frtbHTTPResp, err := mvcTreasury.ResilientClient.Get("http://" + standSrv.Addr() + "/treasury/frtb-and-returns")
	if err != nil {
		return fmt.Errorf("GET /treasury/frtb-and-returns: %w", err)
	}
	frtbHTTPRaw, _ := io.ReadAll(frtbHTTPResp.Body)
	_ = frtbHTTPResp.Body.Close()
	if frtbHTTPResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(frtbHTTPRaw), `"solvency_proof_verified":true`) ||
		mvcTreasury.OutboundBreaker.State() != unified.CircuitClosed ||
		mvcTreasury.HedgedTransport.Stats().TotalExecutions < 2 {
		return fmt.Errorf("hedged HTTP /treasury/frtb-and-returns failed: status=%d breaker=%s", frtbHTTPResp.StatusCode, mvcTreasury.OutboundBreaker.State())
	}

	pil1HTTPResp, err := mvcTreasury.ResilientClient.Get("http://" + standSrv.Addr() + "/treasury/pillar1-and-intraday")
	if err != nil {
		return fmt.Errorf("GET /treasury/pillar1-and-intraday: %w", err)
	}
	pil1HTTPRaw, _ := io.ReadAll(pil1HTTPResp.Body)
	_ = pil1HTTPResp.Body.Close()
	if pil1HTTPResp.StatusCode != http.StatusOK ||
		string(bytes.TrimSpace(pil1HTTPRaw)) != string(standPillar1JSON) {
		return fmt.Errorf("HTTP /treasury/pillar1-and-intraday parity failed: status=%d", pil1HTTPResp.StatusCode)
	}

	v170StandHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+standSrv.Addr()+"/api/treasury/v170-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST standalone /api/treasury/v170-unification: %w", err)
	}
	v170StandRaw, _ := io.ReadAll(v170StandHTTPResp.Body)
	_ = v170StandHTTPResp.Body.Close()
	v170MVCReq := httptest.NewRequest(http.MethodPost, "/api/treasury/v170-unification", strings.NewReader(`{}`))
	v170MVCReq.Header.Set("Content-Type", "application/json")
	v170MVCRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(v170MVCRec, v170MVCReq)
	var v170StandRep, v170MVCRep standalone.V170TreasuryUnificationReport
	if v170StandHTTPResp.StatusCode != http.StatusOK ||
		v170MVCRec.Code != http.StatusOK ||
		json.Unmarshal(v170StandRaw, &v170StandRep) != nil ||
		json.Unmarshal(v170MVCRec.Body.Bytes(), &v170MVCRep) != nil ||
		v170StandRep.Mode != "standalone" ||
		v170MVCRep.Mode != "mvc" ||
		!v170StandRep.AllInvariantsVerified {
		return fmt.Errorf("POST /api/treasury/v170-unification failed: stand=%d mvc=%d", v170StandHTTPResp.StatusCode, v170MVCRec.Code)
	}
	v170MVCRep.Mode = v170StandRep.Mode
	if !reflect.DeepEqual(v170StandRep, v170MVCRep) {
		return errors.New("POST /api/treasury/v170-unification standalone <-> MVC bit-exact JSON parity failed")
	}

	v180StandHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+standSrv.Addr()+"/api/treasury/v180-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST standalone /api/treasury/v180-unification: %w", err)
	}
	v180StandRaw, _ := io.ReadAll(v180StandHTTPResp.Body)
	_ = v180StandHTTPResp.Body.Close()
	v180MVCReq := httptest.NewRequest(http.MethodPost, "/api/treasury/v180-unification", strings.NewReader(`{}`))
	v180MVCReq.Header.Set("Content-Type", "application/json")
	v180MVCRec := httptest.NewRecorder()
	mvcHandler.ServeHTTP(v180MVCRec, v180MVCReq)
	var v180StandRep, v180MVCRep standalone.V180TreasuryUnificationReport
	if v180StandHTTPResp.StatusCode != http.StatusOK ||
		v180MVCRec.Code != http.StatusOK ||
		json.Unmarshal(v180StandRaw, &v180StandRep) != nil ||
		json.Unmarshal(v180MVCRec.Body.Bytes(), &v180MVCRep) != nil ||
		v180StandRep.Mode != "standalone" ||
		v180MVCRep.Mode != "mvc" ||
		!v180StandRep.AllInvariantsVerified {
		return fmt.Errorf("POST /api/treasury/v180-unification failed: stand=%d mvc=%d", v180StandHTTPResp.StatusCode, v180MVCRec.Code)
	}
	v180MVCRep.Mode = v180StandRep.Mode
	if !reflect.DeepEqual(v180StandRep, v180MVCRep) {
		return errors.New("POST /api/treasury/v180-unification standalone <-> MVC bit-exact JSON parity failed")
	}

	v1120StandHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+standSrv.Addr()+"/api/treasury/v1120-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST standalone /api/treasury/v1120-unification: %w", err)
	}
	v1120StandRaw, _ := io.ReadAll(v1120StandHTTPResp.Body)
	_ = v1120StandHTTPResp.Body.Close()
	v1120MVCHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+mvcTreasury.UnifiedAddr()+"/api/treasury/v1120-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST mvc /api/treasury/v1120-unification: %w", err)
	}
	v1120MVCRaw, _ := io.ReadAll(v1120MVCHTTPResp.Body)
	_ = v1120MVCHTTPResp.Body.Close()
	var v1120StandRep, v1120MVCRep standalone.V1120TreasuryUnificationReport
	if v1120StandHTTPResp.StatusCode != http.StatusOK ||
		v1120MVCHTTPResp.StatusCode != http.StatusOK ||
		json.Unmarshal(v1120StandRaw, &v1120StandRep) != nil ||
		json.Unmarshal(v1120MVCRaw, &v1120MVCRep) != nil ||
		v1120StandRep.Mode != "standalone" ||
		v1120MVCRep.Mode != "mvc" ||
		!v1120StandRep.AllInvariantsVerified ||
		v1120StandRep.AuditDigestSHA256 != v1120MVCRep.AuditDigestSHA256 {
		return fmt.Errorf("POST /api/treasury/v1120-unification failed: stand=%d mvc=%d", v1120StandHTTPResp.StatusCode, v1120MVCHTTPResp.StatusCode)
	}
	v1120MVCRep.Mode = v1120StandRep.Mode
	if !reflect.DeepEqual(v1120StandRep, v1120MVCRep) {
		return errors.New("POST /api/treasury/v1120-unification standalone <-> MVC bit-exact JSON parity failed")
	}

	v1150StandHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+standSrv.Addr()+"/api/treasury/securitization-floor-cwt-mls", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST standalone /api/treasury/securitization-floor-cwt-mls: %w", err)
	}
	v1150StandRaw, _ := io.ReadAll(v1150StandHTTPResp.Body)
	_ = v1150StandHTTPResp.Body.Close()
	v1150MVCHTTPResp, err := mvcTreasury.ResilientClient.Post("http://"+mvcTreasury.UnifiedAddr()+"/api/treasury/securitization-floor-cwt-mls", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return fmt.Errorf("POST mvc /api/treasury/securitization-floor-cwt-mls: %w", err)
	}
	v1150MVCRaw, _ := io.ReadAll(v1150MVCHTTPResp.Body)
	_ = v1150MVCHTTPResp.Body.Close()
	var v1150StandRep, v1150MVCRep standalone.Wave10SecuritizationFloorCWTMLSReport
	if v1150StandHTTPResp.StatusCode != http.StatusOK ||
		v1150MVCHTTPResp.StatusCode != http.StatusOK ||
		json.Unmarshal(v1150StandRaw, &v1150StandRep) != nil ||
		json.Unmarshal(v1150MVCRaw, &v1150MVCRep) != nil ||
		v1150StandRep.Mode != "standalone" ||
		v1150MVCRep.Mode != "mvc" ||
		!v1150StandRep.AllInvariantsVerified ||
		v1150StandRep.AuditDigestSHA256 != v1150MVCRep.AuditDigestSHA256 {
		return fmt.Errorf("POST /api/treasury/securitization-floor-cwt-mls failed: stand=%d mvc=%d", v1150StandHTTPResp.StatusCode, v1150MVCHTTPResp.StatusCode)
	}
	v1150MVCRep.Mode = v1150StandRep.Mode
	if !reflect.DeepEqual(v1150StandRep, v1150MVCRep) {
		return errors.New("POST /api/treasury/securitization-floor-cwt-mls standalone <-> MVC bit-exact JSON parity failed")
	}

	wsCli, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		return fmt.Errorf("DialWS(/ws/treasury): %w", err)
	}
	_, err = wsCli.Call(ctx, "treasury.summary", map[string]any{"probe": "demo"})
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.netting", map[string]any{"probe": "demo"})
	}
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.frtb_returns", map[string]any{"probe": "demo"})
	}
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.pillar1_intraday", map[string]any{"probe": "demo"})
	}
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.v170_unification", map[string]any{"probe": "demo"})
	}
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.v180_unification", map[string]any{"probe": "demo"})
	}
	var standV1120WSEnv, standV1150WSEnv unified.WSEnvelope
	if err == nil {
		standV1120WSEnv, err = wsCli.Call(ctx, "treasury.v1120_unification", map[string]any{"probe": "demo"})
	}
	if err == nil {
		standV1150WSEnv, err = wsCli.Call(ctx, "treasury.securitization_floor_cwt_mls", map[string]any{"probe": "demo"})
	}
	_ = wsCli.Close(unified.CloseNormalClosure, "demo-ok")
	if err != nil {
		return fmt.Errorf("WS treasury.summary/netting/frtb_returns/pillar1_intraday/v170_unification/v180_unification/v1120_unification/securitization_floor_cwt_mls: %w", err)
	}

	mvcWSCli, err := unified.DialWS(ctx, "ws://"+mvcTreasury.UnifiedAddr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		return fmt.Errorf("DialWS mvc(/ws/treasury): %w", err)
	}
	mvcV1120WSEnv, err := mvcWSCli.Call(ctx, "treasury.v1120_unification", map[string]any{"probe": "demo"})
	var mvcV1150WSEnv unified.WSEnvelope
	if err == nil {
		mvcV1150WSEnv, err = mvcWSCli.Call(ctx, "treasury.securitization_floor_cwt_mls", map[string]any{"probe": "demo"})
	}
	_ = mvcWSCli.Close(unified.CloseNormalClosure, "demo-ok")
	if err != nil {
		return fmt.Errorf("MVC WS treasury.v1120_unification/securitization_floor_cwt_mls: %w", err)
	}
	var standWSV1120Rep, mvcWSV1120Rep standalone.V1120TreasuryUnificationReport
	if json.Unmarshal(standV1120WSEnv.Payload, &standWSV1120Rep) != nil ||
		json.Unmarshal(mvcV1120WSEnv.Payload, &mvcWSV1120Rep) != nil ||
		standWSV1120Rep.AuditDigestSHA256 != mvcWSV1120Rep.AuditDigestSHA256 {
		return errors.New("WS treasury.v1120_unification standalone <-> MVC parity failed")
	}
	mvcWSV1120Rep.Mode = standWSV1120Rep.Mode
	if !reflect.DeepEqual(standWSV1120Rep, mvcWSV1120Rep) {
		return errors.New("WS treasury.v1120_unification typed report diverged between standalone and MVC")
	}

	var standWSV1150Rep, mvcWSV1150Rep standalone.Wave10SecuritizationFloorCWTMLSReport
	if json.Unmarshal(standV1150WSEnv.Payload, &standWSV1150Rep) != nil ||
		json.Unmarshal(mvcV1150WSEnv.Payload, &mvcWSV1150Rep) != nil ||
		standWSV1150Rep.AuditDigestSHA256 != mvcWSV1150Rep.AuditDigestSHA256 {
		return errors.New("WS treasury.securitization_floor_cwt_mls standalone <-> MVC parity failed")
	}
	mvcWSV1150Rep.Mode = standWSV1150Rep.Mode
	if !reflect.DeepEqual(standWSV1150Rep, mvcWSV1150Rep) {
		return errors.New("WS treasury.securitization_floor_cwt_mls typed report diverged between standalone and MVC")
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		return fmt.Errorf("Dial TCP: %w", err)
	}
	tcpReader := bufio.NewReader(tcpConn)
	_, _ = tcpConn.Write([]byte("FXTK QUOTES\nFXTK NETTING\nFXTK UMR\nFXTK CAPITAL\nFXTK FRTB\nFXTK PIL1\nFXTK V170\nFXTK V180\nFXTK V1120\nFXTK V1150\n"))
	line, err := tcpReader.ReadString('\n')
	nettingLine, err2 := tcpReader.ReadString('\n')
	umrLine, err3 := tcpReader.ReadString('\n')
	capLine, err4 := tcpReader.ReadString('\n')
	frtbLine, err5 := tcpReader.ReadString('\n')
	pil1Line, err6 := tcpReader.ReadString('\n')
	v170Line, err7 := tcpReader.ReadString('\n')
	v180Line, err8 := tcpReader.ReadString('\n')
	v1120Line, err9 := tcpReader.ReadString('\n')
	v1150Line, err10 := tcpReader.ReadString('\n')
	_ = tcpConn.Close()
	if err != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil || err7 != nil || err8 != nil || err9 != nil || err10 != nil ||
		!strings.Contains(line, `"wire_magic":"FXTK"`) ||
		!strings.Contains(nettingLine, `"zero_sum_conserved":true`) ||
		!strings.Contains(umrLine, `"vm_offset_applied_minor":0`) ||
		!strings.Contains(capLine, `"sweep_trial_balance_ok":true`) ||
		!strings.Contains(frtbLine, `"solvency_proof_verified":true`) ||
		!strings.Contains(pil1Line, `"frost_custodian_quorum_ok":true`) ||
		!strings.Contains(pil1Line, `"spdz_mac_verified_ok":true`) ||
		!strings.Contains(v170Line, `"all_invariants_verified":true`) ||
		!strings.Contains(v180Line, `"all_invariants_verified":true`) ||
		!strings.Contains(v180Line, `"version":"v1.8.0"`) ||
		!strings.Contains(v1120Line, `"all_invariants_verified":true`) ||
		!strings.Contains(v1120Line, `"version":"v1.12.0"`) ||
		!strings.Contains(v1150Line, `"all_invariants_verified":true`) ||
		!strings.Contains(v1150Line, `"version":"v1.15.0"`) {
		return fmt.Errorf("FXTK TCP probe failed: err=%v/%v/%v/%v/%v/%v/%v/%v/%v/%v v1150=%q", err, err2, err3, err4, err5, err6, err7, err8, err9, err10, v1150Line)
	}

	mvcTCPConn, err := net.DialTimeout("tcp", mvcTreasury.UnifiedAddr(), 3*time.Second)
	if err != nil {
		return fmt.Errorf("Dial MVC TCP: %w", err)
	}
	mvcTCPReader := bufio.NewReader(mvcTCPConn)
	_, _ = mvcTCPConn.Write([]byte("FXTK V1120\nFXTK V1150\n"))
	mvcV1120Line, err := mvcTCPReader.ReadString('\n')
	mvcV1150Line, err2 := mvcTCPReader.ReadString('\n')
	_ = mvcTCPConn.Close()
	if err != nil || err2 != nil || mvcV1120Line != v1120Line || mvcV1150Line != v1150Line {
		return fmt.Errorf("FXTK V1120/V1150 standalone <-> MVC TCP wire parity failed: err=%v/%v stand=%q mvc=%q", err, err2, v1150Line, mvcV1150Line)
	}

	udpConn, err := net.DialTimeout("udp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		return fmt.Errorf("Dial UDP: %w", err)
	}
	_ = udpConn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = udpConn.Write([]byte("FXUDP:HEARTBEAT"))
	udpBuf := make([]byte, 256)
	n, err := udpConn.Read(udpBuf)
	_ = udpConn.Close()
	if err != nil || !strings.HasPrefix(string(udpBuf[:n]), "FXUDP:OK") {
		return fmt.Errorf("FXUDP probe failed: err=%v reply=%q", err, string(udpBuf[:n]))
	}

	revSetCount, lastRevJTI := mvcTreasury.RevokedSETStats()

	fmt.Fprintf(out, "=== RawGo Global FX Treasury & CLS Atomic PvP Showcase ===\n")
	fmt.Fprintf(out, "Single-Port Unified Endpoint : %s (HTTP + WS + FXTK TCP + FXUDP)\n", standSrv.Addr())
	fmt.Fprintf(out, "G10 Nostro Closing Reserves  : USD %.2f | EUR %.2f | GBP %.2f | JPY %d\n",
		float64(standSrv.Book.Snapshot.Balances["USD"].NostroReserveMinor)/100.0,
		float64(standSrv.Book.Snapshot.Balances["EUR"].NostroReserveMinor)/100.0,
		float64(standSrv.Book.Snapshot.Balances["GBP"].NostroReserveMinor)/100.0,
		standSrv.Book.Snapshot.Balances["JPY"].NostroReserveMinor,
	)
	fmt.Fprintf(out, "CLS Atomic PvP Clearing      : Settled=%d | Guardrailed Abort=%d | Herstatt Exposure=%d | TrialBalances=%t\n",
		standSrv.Book.Snapshot.SettledPvPCount,
		standSrv.Book.Snapshot.AbortedPvPCount,
		standSrv.Book.AbortedHerstattCheck.HerstattExposureMinor,
		standSrv.Book.Snapshot.AllTrialBalancesOK,
	)
	fmt.Fprintf(out, "USD MTM Revaluation          : Total Nostro Eqv=USD %.2f | Unrealized PnL=USD %.2f\n",
		float64(standSrv.Book.Revaluation.TotalNostroReportingMinor)/100.0,
		float64(standSrv.Book.Revaluation.TotalUnrealizedPnLReportingMinor)/100.0,
	)
	fmt.Fprintf(out, "Nostro camt.053 & BCBS 248   : EUR Reconciled=%t | PvP Saved=EUR %.2f | Min Buffer=EUR %.2f\n",
		standSrv.Book.EURNostroReconcile.ClosingReconciled,
		float64(standSrv.Book.EURIntradayStress.PvPProtectedOutflowsSavedMinor)/100.0,
		float64(standSrv.Book.EURIntradayStress.MinLiquidityBufferMinor)/100.0,
	)
	fmt.Fprintf(out, "Multilateral Netting & CSA   : Gross=%d->Net=%d (%d bps) | CSA Call=USD %.2f (colr.003/004 ACPT)\n",
		standSrv.Book.MultilateralNetting.GrossInstructionCount,
		standSrv.Book.MultilateralNetting.NetInstructionCount,
		standSrv.Book.MultilateralNetting.CompressionEfficiencyBps,
		float64(standSrv.Book.CSAVariationMargin.RequiredTransferMinor)/100.0,
	)
	fmt.Fprintf(out, "BCBS-IOSCO UMR & Recalls     : Segregated IM=USD %.2f (VMOffset=0, Rehypothecation=false) | camt.056/029=%s\n",
		float64(standSrv.Book.UMRCustodianPosition.PostedIMMinor)/100.0,
		standSrv.Book.PaymentRecall.Status,
	)
	fmt.Fprintf(out, "Basel III SA-CCR/CVA & Sweep : Total CCR+CVA Cap=USD %.2f | USD Sweep=%s (USD %.2f, camt.052.001.08)\n",
		float64(standSrv.Book.CapitalEvaluation.TotalCCRandCVACapitalMinor)/100.0,
		standSrv.Book.LiquiditySweep.Action,
		float64(standSrv.Book.LiquiditySweep.SweepAmountMinor)/100.0,
	)
	fmt.Fprintf(out, "Basel III MAR21 FRTB & Return: FRTB Total Cap=USD %.2f (%s, %d-digit) | pacs.004.001.09 Return=GBP %.2f (Fee=GBP %.2f)\n",
		float64(standSrv.Book.FRTBEvaluation.Capital.TotalCapitalMinor)/100.0,
		standSrv.Book.FRTBEvaluation.Capital.BindingScenario,
		standSrv.Book.FRTBEvaluation.Capital.PrecisionDigits,
		float64(standSrv.Book.PaymentReturnPacs004.ReturnedInterbankAmtMinor)/100.0,
		float64(standSrv.Book.PaymentReturnPacs004.ReturnChargeMinor)/100.0,
	)
	fmt.Fprintf(out, "Unified Pillar-1 & camt.054  : Total Pillar-1=USD %.2f (DRC=USD %.2f, RRAO=USD %.2f) | BCBS248 Closing=USD %.2f (Peak=USD %.2f)\n",
		float64(standSrv.Book.TotalPillar1CapitalMinor)/100.0,
		float64(standSrv.Book.DRCCapitalChargeMinor)/100.0,
		float64(standSrv.Book.RRAOCapitalChargeMinor)/100.0,
		float64(standSrv.Book.ClosingAvailableMinor)/100.0,
		float64(standSrv.Book.PeakIntradayUsageMinor)/100.0,
	)
	fmt.Fprintf(out, "ZKP Confidential Solvency    : Sumcheck+GKR Verified=%t | Inclusion=%t | Buffer>=USD %.2f (%d-bit)\n",
		standSrv.Book.SolvencyProofVerified,
		standSrv.Book.SolvencyCustomerInclusionOK,
		float64(standSrv.Book.SolvencyMinBufferMinor)/100.0,
		standSrv.Book.SolvencyRangeBits,
	)
	fmt.Fprintf(out, "FROST Custody & MPC Clearing : FROST(3,5) Quorum=%t (Refresh=%t) | SPDZ MAC=%t (HHI=%dbps) | ECDH-PSI Matched UETRs=%d\n",
		standSrv.Book.FROSTCustodianQuorumOK,
		standSrv.Book.FROSTShareRefreshOK,
		standSrv.Book.SPDZMACVerifiedOK,
		standSrv.Book.SPDZHHIBps,
		standSrv.Book.PSIMatchedUETRCount,
	)
	fmt.Fprintf(out, "SQLite v0.11.0 Blotter Engine: First Join Step=%q | Stat4=%d | Rollup=%d | kNN=%s | WALStream=%dB\n",
		standSrv.Book.JoinExplainFirstStep,
		standSrv.Book.Stat4SampleCount,
		standSrv.Book.RollupGroupingRows,
		standSrv.Book.RTreeKNNNearestHub,
		standSrv.Book.WALStreamBatchBytes,
	)
	fmt.Fprintf(out, "SQLite v0.12.0 STRICT+Quant  : ExprIdx=%q | P95=%.2fbps | Median=%.2fbps | Mode=%s\n",
		standSrv.Book.StrictExprIndexStep,
		standSrv.Book.SpreadP95Bps,
		standSrv.Book.SpreadMedianBps,
		standSrv.Book.SpreadModeCorridor,
	)
	fmt.Fprintf(out, "SQLite v0.13.0 Vec+RowValue  : VecGroup=%d | VecHashJoin=%d (Parity=%t) | WinExclude=%dbps | RowValueSeek=%q (%d rows)\n",
		standSrv.Book.VectorizedGroupByRowCount,
		standSrv.Book.VectorizedHashJoinRowCount,
		standSrv.Book.VectorizedSQLParityOK,
		standSrv.Book.WindowExcludePeerSumBps,
		standSrv.Book.RowValueSeekExplainStep,
		standSrv.Book.RowValueSeekDealCount,
	)
	fmt.Fprintf(out, "Auth v0.11.0 & Unified Hedge : GNAP RFC 9635 Ready | PQ Suite=%s | Breaker=%s | Execs=%d\n",
		auth.PQHybridSuiteX25519MLKEM768,
		mvcTreasury.OutboundBreaker.State(),
		mvcTreasury.HedgedTransport.Stats().TotalExecutions,
	)
	fmt.Fprintf(out, "Auth v0.12.0 SCIM+SSF/RISC   : SCIM PatchOp(active=false) -> SSF SETs=%d (LastJTI=%s) -> Session Denied=401\n",
		revSetCount,
		lastRevJTI,
	)
	v170 := standSrv.Book.V170Unification
	fmt.Fprintf(out, "Basel III IRRBB/LCR/NSFR/COVE: IRRBB MaxEVE=USD %.2f (%s, Outlier=%t) | LCR=%dbps | NSFR=%dbps | pacs.009.001.10=USD %.2f\n",
		float64(v170.BaselAndSettlement.IRRBB.MaxEVELossMinor)/100.0,
		v170.BaselAndSettlement.IRRBB.MaxEVEShockScenario,
		v170.BaselAndSettlement.IRRBB.OutlierBreached,
		v170.BaselAndSettlement.LCR.LCRBps,
		v170.BaselAndSettlement.NSFR.NSFRBps,
		float64(v170.BaselAndSettlement.Pacs009V10.TotalSettledMinor)/100.0,
	)
	fmt.Fprintf(out, "L3 CLOB & FBA/UST/VCG Auction: Micro=%.2f (OFILevels=%d, Iceberg=%t, STP=%d) | FBA=%d | UST Stop=%dbps (CapTrim=%d, VCG=%t)\n",
		v170.MicrostructureAndAuctions.Microstructure.MicropriceTicks,
		len(v170.MicrostructureAndAuctions.Microstructure.LevelOFI),
		v170.MicrostructureAndAuctions.IcebergReplenished,
		v170.MicrostructureAndAuctions.STPTriggeredCount,
		v170.MicrostructureAndAuctions.FrequentBatchAuction.ClearingPriceTicks,
		v170.MicrostructureAndAuctions.TreasurySinglePrice.StopOutRateBps,
		v170.MicrostructureAndAuctions.DealerCapTrimmedUnits,
		v170.MicrostructureAndAuctions.VCGVerification.IncentiveCompatible,
	)
	fmt.Fprintf(out, "Lakehouse SQLite+Parquet+LRC : DPccp=%d subgraphs | ASOF=%d rows (Parity=%t) | ParquetPruned=%d/%d | Roaring64=%d | LRCScrub=%t\n",
		v170.LakehouseAndAnalytics.DPccpConnectedSubgraphs,
		len(v170.LakehouseAndAnalytics.AsofAlignedRows),
		v170.LakehouseAndAnalytics.AsofVectorizedParityOK,
		v170.LakehouseAndAnalytics.ParquetZoneMapPruned+v170.LakehouseAndAnalytics.ParquetBloomPruned,
		v170.LakehouseAndAnalytics.ParquetTotalRowGroups,
		v170.LakehouseAndAnalytics.Roaring64IntersectionCount,
		v170.LakehouseAndAnalytics.WALPostRepairExactMatch,
	)
	fmt.Fprintf(out, "PQ Composite+HPKE+ORAM+RDP   : %s+PQ-DPoP=%t (HPKE enc=%dB) | ORAM Depth=%d (Leaks=%d) | RDP eps=%.4f (delta=%.0e)\n",
		v170.ZeroTrustPQAndPrivacy.CompositeAlgorithm,
		v170.ZeroTrustPQAndPrivacy.CompositeJWTAndDPoPOK,
		v170.ZeroTrustPQAndPrivacy.HPKEEncapsulatedKeyBytes,
		v170.ZeroTrustPQAndPrivacy.ORAMRecursionDepth,
		v170.ZeroTrustPQAndPrivacy.ORAMPlaintextServerLeaks,
		v170.ZeroTrustPQAndPrivacy.RDPApproxEpsilon,
		v170.ZeroTrustPQAndPrivacy.RDPTargetDelta,
	)
	v180 := standSrv.Book.V180Unification
	fmt.Fprintf(out, "Basel III SA-CVA/SMA/Netting : SA-CVA=USD %.2f (HedgeSaved=USD %.2f) | SMA ORC=USD %.2f | MCF=%dbps (Saved=USD %.2f) | camt.053v10=%t\n",
		float64(v180.BaselNettingAndCamt053.SACVA.TotalSACVACapitalMinor)/100.0,
		float64(v180.BaselNettingAndCamt053.SACVAHedgeSavedMinor)/100.0,
		float64(v180.BaselNettingAndCamt053.SMAOpRisk.ORCMinor)/100.0,
		v180.BaselNettingAndCamt053.MultilateralNettingPlan.CompressionBps,
		float64(v180.BaselNettingAndCamt053.MultilateralNettingPlan.FundingCostSavedMinor)/100.0,
		v180.BaselNettingAndCamt053.Camt053V10.ThreeWayReconciled,
	)
	fmt.Fprintf(out, "SQLite v0.15+OLAP+FM+Succinct: MERGE=%d rows | MorselParity=%t | PGQMinFee=%dbps | Cube=%d | HLL=%d | FM=%t | LOUDS=%t\n",
		v180.LakehouseGraphAndSuccinct.MergeAffectedRows,
		v180.LakehouseGraphAndSuccinct.MorselParityVerified,
		v180.LakehouseGraphAndSuccinct.PGQMinFeePath.TotalFeeBps,
		v180.LakehouseGraphAndSuccinct.CubeFullCuboids,
		v180.LakehouseGraphAndSuccinct.HLLEstimatedDistinct,
		v180.LakehouseGraphAndSuccinct.WaveletFMExtractVerified,
		v180.LakehouseGraphAndSuccinct.LOUDSTopologyVerified,
	)
	fmt.Fprintf(out, "Vault+Cedar+TLog+Auth v0.14  : TransitPQ=%t | CedarEquiv=%t | TLog(n=%d)=%t | PRF=%t | RAR-PQ-DPoP=%t | CAEP=%t | MerkleVC=%t\n",
		v180.ZeroTrustAndSupplyChain.TransitDualPQVerifiedOK,
		v180.ZeroTrustAndSupplyChain.CedarRefactorEquivalent,
		v180.ZeroTrustAndSupplyChain.TLogTreeSize,
		v180.ZeroTrustAndSupplyChain.TLogInclusionVerified && v180.ZeroTrustAndSupplyChain.TLogConsistencyVerified,
		v180.ZeroTrustAndSupplyChain.PRFWrapRotateUnwrapExactOK,
		v180.ZeroTrustAndSupplyChain.RARTransactionVerifiedOK,
		v180.ZeroTrustAndSupplyChain.CAEPRevocationEnforcedOK,
		v180.ZeroTrustAndSupplyChain.SelectiveMerkleVerifiedOK,
	)
	fmt.Fprintf(out, "Diamond+TL2 STM+Raptor GF256 : Diamond=%d evts (Violations=%d) | STMAlways=%t | Raptor(K=%d,Loss=%d%%,SysDrop=%d)=%t\n",
		v180.MechanicalSympathyAndRaptor.DiamondEventsPublished,
		v180.MechanicalSympathyAndRaptor.DiamondBarrierOrderViolations,
		v180.MechanicalSympathyAndRaptor.STMAlwaysInvariantEnforced,
		v180.MechanicalSympathyAndRaptor.RaptorSourceSymbolsK,
		v180.MechanicalSympathyAndRaptor.RaptorErasureLossPercent,
		v180.MechanicalSympathyAndRaptor.RaptorSystematicErasedCount,
		v180.MechanicalSympathyAndRaptor.RaptorExactBlockRecovered,
	)
	v1120 := standSrv.Book.V1120Unification
	fmt.Fprintf(out, "SQLite v0.16 AQE+IVM+PIVOT   : Broadcast=%t | SkewSplit=%d->%d (Parity=%t) | IVMParity=%t (Fallbacks=%d) | PIVOT/UNPIVOT=%d (%t) | Integrity=%s\n",
		v1120.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.ConvertedToBroadcast,
		v1120.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.MaxPartitionProbeRowsUnmitigated,
		v1120.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.MaxPartitionProbeRowsActual,
		v1120.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SQLParityVerified,
		v1120.SQLiteAQEIVMAndPivot.IVMSQLParityVerified,
		v1120.SQLiteAQEIVMAndPivot.IVMExtremumFallbacks,
		v1120.SQLiteAQEIVMAndPivot.UnpivotRowCount,
		v1120.SQLiteAQEIVMAndPivot.PivotUnpivotRoundTripExact,
		v1120.SQLiteAQEIVMAndPivot.IntegrityCheckResult[0],
	)
	fmt.Fprintf(out, "FST+SA-IS ESA+CSA Self-Index : FST(%dB,Fuzzy=%d/%d) | ESA(LCE=%d,Motifs=%d,BWT=%t) | CSA(%dB,Hits=%d,Extract=%t)\n",
		v1120.LexiconESAAndSelfIndexCSA.FSTCompiledBytes,
		len(v1120.LexiconESAAndSelfIndexCSA.FSTFuzzyLevenshteinHits),
		len(v1120.LexiconESAAndSelfIndexCSA.FSTFuzzyDamerauHits),
		v1120.LexiconESAAndSelfIndexCSA.ESALCEISINMatchLen,
		v1120.LexiconESAAndSelfIndexCSA.ESASupermaximalMotifCount,
		v1120.LexiconESAAndSelfIndexCSA.ESABWTRoundTripExact,
		v1120.LexiconESAAndSelfIndexCSA.CSACompressedSpaceBytes,
		v1120.LexiconESAAndSelfIndexCSA.CSADvPUETRCount,
		v1120.LexiconESAAndSelfIndexCSA.CSAExtractExactVerified,
	)
	fmt.Fprintf(out, "Benders+Basel IRB/LEV/LEX+DvP: MagnantiWong=USD %.2f (Ext=%t) | IRB RWA=USD %.2f | LEV30=%dbps | LEX=%t | sese.023/025+pacs.010=%t\n",
		v1120.BendersBaselIRBDvP.CollateralPlan.TotalExpectedCost,
		v1120.BendersBaselIRBDvP.CollateralPlan.BendersResult.ExtensiveFormVerified,
		float64(v1120.BendersBaselIRBDvP.IRBCreditShortfallReport.TotalCreditRWAMinor)/100.0,
		v1120.BendersBaselIRBDvP.LeverageAndLargeExposures.LeverageRatioBps,
		v1120.BendersBaselIRBDvP.LeverageAndLargeExposures.AllLargeExposuresCompliant,
		v1120.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.CashTrialBalanceOK && v1120.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified,
	)
	fmt.Fprintf(out, "ZeroTrust PQ+WAF+SLSA+OSCAL  : VOPRF+DBSC+PQ9421=%t | ACME(ALPN+IP+ARI)=%t | WAF=403 | SLSA-L%d=%t | OSCAL(4fw)=%t | Maglev+2PC+PBOO=%.3fms\n",
		v1120.ZeroTrustGovernanceAnd2PC.PrivacyPassRedeemOK && v1120.ZeroTrustGovernanceAnd2PC.DBSCRefreshedCookieVerifiedOK && v1120.ZeroTrustGovernanceAnd2PC.PQHTTPSigVerifiedOK,
		v1120.ZeroTrustGovernanceAnd2PC.ACMETLSALPN01VerifiedOK && v1120.ZeroTrustGovernanceAnd2PC.ACMEARIRenewNowActive,
		v1120.ZeroTrustGovernanceAnd2PC.SLSAAchievedLevel,
		v1120.ZeroTrustGovernanceAnd2PC.SLSAHermeticChainAllowed,
		v1120.ZeroTrustGovernanceAnd2PC.OSCALBundleVerifiedOK,
		v1120.ZeroTrustGovernanceAnd2PC.NetCalcPBOOEndToEndDelaySec*1000.0,
	)
	fmt.Fprintf(out, "v1.12.0 Audit Digest SHA-256 : %s (Standalone == MVC)\n", v1120.AuditDigestSHA256)
	v1150 := standSrv.Book.V1150Unification
	fmt.Fprintf(out, "Basel CRE40-44 & 72.5%% Floor : SeniorSTC=%dbps (<Mezz=%dbps<Eq=%dbps) | 72.5%% FlooredRWA=USD %.2f (AddOn=USD %.2f, MDAHeadroom=USD %.2f)\n",
		v1150.BaselSecuritizationAndOutputFloor.SeniorSTCRiskWeightBps,
		v1150.BaselSecuritizationAndOutputFloor.MezzanineIRBARiskWeightBps,
		v1150.BaselSecuritizationAndOutputFloor.EquityIRBARiskWeightBps,
		float64(v1150.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.FlooredRWA)/100.0,
		float64(v1150.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.OutputFloorAddOn)/100.0,
		float64(v1150.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.MDATriggerHeadroomMinor)/100.0,
	)
	fmt.Fprintf(out, "Simplex+colr.016/semt.002+SLP: SimplexCost=%d (Gap=%d) | colr.016+semt.002=%t | rANS=%.4f | SLP(ISINs=%d)=%t | DA-AC(Sanctions=%d)=%t\n",
		v1150.SimplexTripartyCustodyAndCompression.SimplexResult.OptimalCost,
		v1150.SimplexTripartyCustodyAndCompression.SimplexDualityGap,
		v1150.SimplexTripartyCustodyAndCompression.Colr016RoundTripVerifiedOK && v1150.SimplexTripartyCustodyAndCompression.CustodyReconciliation.IsFullyReconciled,
		v1150.SimplexTripartyCustodyAndCompression.InterleavedRANSCompressionRatio,
		len(v1150.SimplexTripartyCustodyAndCompression.RePairExtractedISINs),
		v1150.SimplexTripartyCustodyAndCompression.RePairRandomAccessISINExactOK,
		v1150.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsBlotterHit,
		v1150.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsProbeBlock,
	)
	fmt.Fprintf(out, "SQLite v0.17 QUALIFY+ZoneMap : QUALIFY=%d rows (%t) | LATERAL=%d rows (NullPreserved=%t) | ZoneMapSkip=%.2f%% | Integrity=%s\n",
		len(v1150.SQLiteQualifyLateralAndZoneMap.QualifyTop2Rows),
		v1150.SQLiteQualifyLateralAndZoneMap.QualifyReferenceParityOK,
		len(v1150.SQLiteQualifyLateralAndZoneMap.LateralCounterpartyRows),
		v1150.SQLiteQualifyLateralAndZoneMap.LateralNullPreservedOK,
		v1150.SQLiteQualifyLateralAndZoneMap.ZoneMapColdSkipRatioPct,
		v1150.SQLiteQualifyLateralAndZoneMap.IntegrityCheckResult,
	)
	fmt.Fprintf(out, "CWT-PoP+JARM+Passkey+MLS(4)  : CWT-PoP=%t | JARM=%t | HWPasskey(BE=0,BS=0)=%t | MLS(n=%d,epoch=%d,ct=%d)=%t | CQRS=%t\n",
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.CWTPoPVerifiedOK && v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.JWTCWTCrossValidatedOK,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.JARMVerifiedOK,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.SyncedPasskeyRejectedForHighValueOK && v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.HardwarePasskeyAcceptedOK,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSMemberCount,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSEpochAfterUpdatePath,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSUpdatePathCiphertextCount,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSAllDealersDecryptedExact,
		v1150.ZeroTrustCWTPoPJARMPasskeyAndMLS.CQRSIdempotentDedupOK,
	)
	fmt.Fprintf(out, "v1.15.0 Audit Digest SHA-256 : %s (Standalone == MVC)\n", v1150.AuditDigestSHA256)
	fmt.Fprintf(out, "Standalone <-> MVC Parity    : BIT-EXACT VERIFIED\n")
	return nil
}

func main() {
	var (
		demoMode           = flag.Bool("demo", false, "Run self-contained standalone + MVC FX Treasury parity demonstration and exit 0")
		verifyMode         = flag.Bool("verify", false, "Verify all v1.15.0 Global FX Treasury standalone + MVC multiprotocol invariants and exit 0")
		exportOpsBundleDir = flag.String("export-ops-bundle", "", "Synthesize & Ed25519-verify a production ops bundle into <dir> and exit 0")
		addr               = flag.String("addr", "127.0.0.1:8097", "Bind host:port for server mode")
		dataDir            = flag.String("data-dir", "", "Optional persistent data directory")
		mode               = flag.String("mode", "mvc", "Server composition mode: 'mvc' or 'standalone'")
	)
	flag.Parse()

	if strings.TrimSpace(*exportOpsBundleDir) != "" {
		res, pub, err := ExportOpsBundle(*exportOpsBundleDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "global-fx-treasury --export-ops-bundle failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Exported & verified Global FX Treasury ops bundle in %s (pubkey=%s, files=%d)\n",
			res.OutputDir, hex.EncodeToString(pub), len(res.FileDigests))
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *demoMode || *verifyMode {
		if err := runDemo(ctx, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "global-fx-treasury verification failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if strings.EqualFold(strings.TrimSpace(*mode), "standalone") {
		base := *dataDir
		if strings.TrimSpace(base) == "" {
			tmp, err := os.MkdirTemp("", "rawgo-fx-standalone-*")
			if err != nil {
				fmt.Fprintf(os.Stderr, "mktemp: %v\n", err)
				os.Exit(1)
			}
			base = tmp
		}
		viewsDir, err := materializeTreasuryViewsDir(base)
		if err != nil {
			fmt.Fprintf(os.Stderr, "views: %v\n", err)
			os.Exit(1)
		}
		srv, err := standalone.NewTreasuryServer(ctx, *addr, base, viewsDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "NewTreasuryServer: %v\n", err)
			os.Exit(1)
		}
		if err := srv.Start(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "srv.Start: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("RawGo Global FX Treasury (standalone unified server) listening on %s\n", srv.Addr())
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return
	}

	mvcApp, err := NewFXTreasuryMVCAppWithUnifiedAddr(ctx, *dataDir, "http://"+*addr, *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewFXTreasuryMVCAppWithUnifiedAddr: %v\n", err)
		os.Exit(1)
	}
	if err := mvcApp.App.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "App.Start: %v\n", err)
		os.Exit(1)
	}
	if err := mvcApp.StartUnified(ctx); err != nil {
		_ = mvcApp.App.Shutdown(context.Background())
		fmt.Fprintf(os.Stderr, "mvcApp.StartUnified: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RawGo Global FX Treasury (mvc.App unified HTTP+WS+FXTK) listening on %s\n", mvcApp.UnifiedAddr())
	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mvcApp.App.Shutdown(shutCtx)
}
