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
	"os"
	"os/signal"
	"path/filepath"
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

// FXTreasuryMVCApp composes mvc.App (v1.5.0) over auth v0.11.0 (RFC 9635 GNAP + NIST FIPS 203 X25519MLKEM768 post-quantum hybrid confidential envelopes/tokens + OpenID4VCI/VP + RFC 9421 + FAPI 2.0 JAR/RAR/DPoP/SD-JWT + mso_mdoc + RFC 9470 Step-Up),
// ledger v0.9.0 (Basel III MAR21 FRTB-SBM 30-digit capital + ISO 20022 pacs.004.001.09 payment return + CRE52 SA-CCR / MAR50 BA-CVA + camt.052 sweeps + UMR SIMM + camt.056/029 + Multilateral Netting + CSA VM + CLS PvP),
// sqlite v0.12.0 (STRICT tables + Expression Indexes + Ordered-Set Percentiles PERCENTILE_CONT/MEDIAN/MODE + RGW1 WAL streaming + R*-Tree k-NN + GROUP BY ROLLUP + MERGE/Bloom joins + JSONB + page checksums),
// zkp v0.2.0 (Pedersen + Sumcheck/GKR Confidential Proof-of-Solvency),
// unified v0.11.0 (HedgedRoundTripper + AdaptiveCircuitBreaker via NewResilientOutboundTransport + SCM_RIGHTS handoff + Vegas AdaptiveConcurrencyLimiter), and deploy.
type FXTreasuryMVCApp struct {
	App             *mvc.App
	Book            *standalone.TreasuryBook
	ViewsDir        string
	SQLitePath      string
	GNAPServer      *auth.GNAPServer
	PQHybridPub     *auth.X25519MLKEM768PublicKey
	PQHybridPriv    *auth.X25519MLKEM768PrivateKey
	PQSigner        ed25519.PrivateKey
	PQVerifyPub     ed25519.PublicKey
	HedgedTransport *unified.HedgedRoundTripper
	OutboundBreaker *unified.AdaptiveCircuitBreaker
	ResilientClient *http.Client
	dealerKeysMu    sync.RWMutex
	dealerSignKeys  map[string]any
}

// NewFXTreasuryMVCApp constructs a ready-to-serve FXTreasuryMVCApp.
func NewFXTreasuryMVCApp(ctx context.Context, dataDir string, issuerURL string) (*FXTreasuryMVCApp, error) {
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
	if strings.TrimSpace(issuerURL) != "" {
		cfg.Set("OAUTH_ISSUER", strings.TrimSpace(issuerURL))
	}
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

	tApp := &FXTreasuryMVCApp{
		App:             app,
		Book:            book,
		ViewsDir:        viewsDir,
		SQLitePath:      sqlitePath,
		GNAPServer:      app.GNAP,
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
		dealerSignKeys: make(map[string]any),
	}
	tApp.registerRoutes()
	return tApp, nil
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
			"ok":                       true,
			"desk_id":                  standalone.DeskID,
			"subject":                  gnapInfo.Subject,
			"key_jkt":                  gnapInfo.KeyJKT,
			"access":                   gnapInfo.Access,
			"frtb_total_capital_minor": t.Book.FRTBEvaluation.Capital.TotalCapitalMinor,
			"frtb_binding_scenario":    t.Book.FRTBEvaluation.Capital.BindingScenario,
			"frtb_audit_hash_hex":      t.Book.FRTBEvaluation.Capital.AuditHashHex,
			"solvency_proof_verified":  t.Book.SolvencyProofVerified,
			"solvency_min_buffer_minor": t.Book.SolvencyMinBufferMinor,
			"pq_confidential_token":    pqToken,
			"pq_sealed_audit_envelope": compactEnv,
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
			"ok":                  true,
			"result":              res,
			"outbound_pacs009":    string(res.OutboundPacs009XML),
			"matched_rar_detail":  detail,
			"all_trial_balances":  desk.Snapshot().AllTrialBalancesOK,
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

	wsCli, err := unified.DialWS(ctx, "ws://"+standSrv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		return fmt.Errorf("DialWS: %w", err)
	}
	_, err = wsCli.Call(ctx, "treasury.summary", map[string]any{"probe": "demo"})
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.netting", map[string]any{"probe": "demo"})
	}
	if err == nil {
		_, err = wsCli.Call(ctx, "treasury.frtb_returns", map[string]any{"probe": "demo"})
	}
	_ = wsCli.Close(unified.CloseNormalClosure, "demo-ok")
	if err != nil {
		return fmt.Errorf("WS treasury.summary/netting/frtb_returns: %w", err)
	}

	tcpConn, err := net.DialTimeout("tcp", standSrv.Addr(), 3*time.Second)
	if err != nil {
		return fmt.Errorf("Dial TCP: %w", err)
	}
	tcpReader := bufio.NewReader(tcpConn)
	_, _ = tcpConn.Write([]byte("FXTK QUOTES\nFXTK NETTING\nFXTK UMR\nFXTK CAPITAL\nFXTK FRTB\n"))
	line, err := tcpReader.ReadString('\n')
	nettingLine, err2 := tcpReader.ReadString('\n')
	umrLine, err3 := tcpReader.ReadString('\n')
	capLine, err4 := tcpReader.ReadString('\n')
	frtbLine, err5 := tcpReader.ReadString('\n')
	_ = tcpConn.Close()
	if err != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil ||
		!strings.Contains(line, `"wire_magic":"FXTK"`) ||
		!strings.Contains(nettingLine, `"zero_sum_conserved":true`) ||
		!strings.Contains(umrLine, `"vm_offset_applied_minor":0`) ||
		!strings.Contains(capLine, `"sweep_trial_balance_ok":true`) ||
		!strings.Contains(frtbLine, `"solvency_proof_verified":true`) {
		return fmt.Errorf("FXTK TCP probe failed: err=%v/%v/%v/%v/%v line=%q netting=%q umr=%q cap=%q frtb=%q", err, err2, err3, err4, err5, line, nettingLine, umrLine, capLine, frtbLine)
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
	fmt.Fprintf(out, "ZKP Confidential Solvency    : Sumcheck+GKR Verified=%t | Inclusion=%t | Buffer>=USD %.2f (%d-bit)\n",
		standSrv.Book.SolvencyProofVerified,
		standSrv.Book.SolvencyCustomerInclusionOK,
		float64(standSrv.Book.SolvencyMinBufferMinor)/100.0,
		standSrv.Book.SolvencyRangeBits,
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
	fmt.Fprintf(out, "Auth v0.11.0 & Unified Hedge : GNAP RFC 9635 Ready | PQ Suite=%s | Breaker=%s | Execs=%d\n",
		auth.PQHybridSuiteX25519MLKEM768,
		mvcTreasury.OutboundBreaker.State(),
		mvcTreasury.HedgedTransport.Stats().TotalExecutions,
	)
	fmt.Fprintf(out, "Standalone <-> MVC Parity    : BIT-EXACT VERIFIED\n")
	return nil
}

func main() {
	var (
		demoMode           = flag.Bool("demo", false, "Run self-contained standalone + MVC FX Treasury parity demonstration and exit 0")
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

	if *demoMode {
		if err := runDemo(ctx, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "global-fx-treasury --demo failed: %v\n", err)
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

	mvcApp, err := NewFXTreasuryMVCApp(ctx, *dataDir, "http://"+*addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewFXTreasuryMVCApp: %v\n", err)
		os.Exit(1)
	}
	if err := mvcApp.App.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "App.Start: %v\n", err)
		os.Exit(1)
	}
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           mvcApp.App.Router,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = mvcApp.App.Shutdown(shutCtx)
	}()
	fmt.Printf("RawGo Global FX Treasury (mvc.App) listening on http://%s\n", *addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "ListenAndServe: %v\n", err)
		os.Exit(1)
	}
}
