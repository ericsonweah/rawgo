package mvc

import (
	"bytes"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

type devWave7PQKeys struct {
	issuerKP  *auth.CompositePQKeyPair
	holderKP  *auth.CompositePQKeyPair
	hpkePub   hpke.PublicKey
	hpkePriv  hpke.PrivateKey
	issuerJWK map[string]any
	issuerJKT string
}

var cachedDevWave7PQKeys = sync.OnceValues(func() (*devWave7PQKeys, error) {
	var issuerSeed [auth.CompositePQSeedSize]byte
	var holderSeed [auth.CompositePQSeedSize]byte
	for i := 0; i < auth.CompositePQSeedSize; i++ {
		issuerSeed[i] = byte(0x31 ^ (i * 5))
		holderSeed[i] = byte(0x79 ^ (i * 11))
	}
	issuerKP, err := auth.DeriveCompositePQKeyPair(issuerSeed[:])
	if err != nil {
		return nil, err
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(holderSeed[:])
	if err != nil {
		return nil, err
	}
	jwk, err := auth.ExportCompositePQJWK(issuerKP)
	if err != nil {
		return nil, err
	}
	jkt, err := auth.ComputeCompositePQJWKThumbprint(jwk)
	if err != nil {
		return nil, err
	}
	jwk["kid"] = "mvc-pq-composite-1"
	jwk["use"] = "sig"

	ikm := bytes.Repeat([]byte{0x5A}, 64)
	hpkePub, hpkePriv, err := auth.DeriveHPKERecipientKeyPair(hpke.MLKEM768X25519(), ikm)
	if err != nil {
		return nil, err
	}
	return &devWave7PQKeys{
		issuerKP:  issuerKP,
		holderKP:  holderKP,
		hpkePub:   hpkePub,
		hpkePriv:  hpkePriv,
		issuerJWK: jwk,
		issuerJKT: jkt,
	}, nil
})

func (app *App) configureIncrement12AndWave7Integration(secretBytes []byte) error {
	var (
		issuerKP  *auth.CompositePQKeyPair
		holderKP  *auth.CompositePQKeyPair
		hpkePub   hpke.PublicKey
		hpkePriv  hpke.PrivateKey
		issuerJWK map[string]any
		issuerJKT string
	)
	if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
		var err error
		issuerKP, err = auth.GenerateCompositePQKeyPair()
		if err != nil {
			return err
		}
		holderKP, err = auth.GenerateCompositePQKeyPair()
		if err != nil {
			return err
		}
		issuerJWK, err = auth.ExportCompositePQJWK(issuerKP)
		if err != nil {
			return err
		}
		issuerJKT, err = auth.ComputeCompositePQJWKThumbprint(issuerJWK)
		if err != nil {
			return err
		}
		issuerJWK["kid"] = "mvc-pq-composite-1"
		issuerJWK["use"] = "sig"
		hpkePub, hpkePriv, err = auth.GenerateHPKERecipientKeyPair(hpke.MLKEM768X25519())
		if err != nil {
			return err
		}
	} else {
		devKeys, err := cachedDevWave7PQKeys()
		if err != nil {
			return err
		}
		issuerKP = devKeys.issuerKP
		holderKP = devKeys.holderKP
		hpkePub = devKeys.hpkePub
		hpkePriv = devKeys.hpkePriv
		issuerJWK = devKeys.issuerJWK
		issuerJKT = devKeys.issuerJKT
	}

	nexosKeySum := sha256.Sum256(append([]byte("rawgo-mvc-wave7-nexos-nxrs1:"), secretBytes...))
	nexosCodec, err := nexosjs.NewResumableSnapshotCodec(nexosjs.ResumableSnapshotCodecOptions{
		ActiveKID:  "mvc-nxrs1-k1",
		Keys:       map[string][]byte{"mvc-nxrs1-k1": nexosKeySum[:]},
		DefaultTTL: 15 * time.Minute,
	})
	if err != nil {
		return err
	}

	nonceSum := sha256.Sum256(append([]byte("rawgo-mvc-wave7-pq-dpop-nonce:"), secretBytes...))
	dpopNonceSecret := nonceSum[:]
	sciPack := scicomppack.New()

	// 1. Auth v0.13.0: Post-Quantum Composite JWKS Discovery (`/.well-known/pq-jwks.json`).
	app.Router.Get("/.well-known/pq-jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"keys":         []any{issuerJWK},
			"auth_version": auth.Version,
			"alg":          auth.AlgMLDSA65Ed25519,
			"jkt":          issuerJKT,
			"hpke_suite":   "MLKEM768X25519-HKDFSHA256-AES256GCM",
			"hpke_kid":     "mvc-pq-hpke-mlkem768x25519-1",
		})
	}).Name("auth.pq_jwks")

	// 2. Auth v0.13.0: MLDSA65-Ed25519 Composite JWT + Sender-Constrained PQ-DPoP Ceremony.
	app.Router.Post("/api/auth/pq-composite-token", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Subject  string         `json:"subject,omitempty"`
			Issuer   string         `json:"issuer,omitempty"`
			Audience string         `json:"audience,omitempty"`
			Claims   map[string]any `json:"claims,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		sub := strings.TrimSpace(req.Subject)
		if sub == "" {
			sub = "usr_pq_mvc_01"
		}
		iss := strings.TrimSpace(req.Issuer)
		if iss == "" {
			iss = "https://auth.rawgo.local"
		}
		aud := strings.TrimSpace(req.Audience)
		if aud == "" {
			aud = "https://api.rawgo.local"
		}

		now := time.Now().UTC()
		claims := map[string]any{
			"iss": iss,
			"sub": sub,
			"aud": aud,
			"iat": now.Unix(),
			"exp": now.Add(15 * time.Minute).Unix(),
		}
		for k, v := range req.Claims {
			if _, reserved := claims[k]; !reserved {
				claims[k] = v
			}
		}

		holderJKT, err := auth.BindCompositePQConfirmationJKT(claims, holderKP)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		token, err := auth.SignCompositePQJWT(issuerKP, claims, &auth.CompositePQSignOptions{
			Typ:           "at+jwt",
			Deterministic: true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		verifiedJWT, err := auth.VerifyCompositePQJWT(token, issuerKP.PublicKey(), auth.CompositePQVerifyOptions{
			ExpectedIssuer:   iss,
			ExpectedAudience: aud,
			Now:              func() time.Time { return now.Add(time.Second) },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		srvNonce, err := auth.IssueDPoPNonce(dpopNonceSecret, now)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		targetURI := "https://api.rawgo.local/api/treasury/irrbb-lcr-nsfr"
		dpopProof, err := auth.CreatePQDPoPProof(holderKP, auth.PQDPoPProofOptions{
			Method:      http.MethodPost,
			TargetURI:   targetURI,
			AccessToken: token,
			Nonce:       srvNonce,
			IssuedAt:    now,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		probeReq := httptest.NewRequest(http.MethodPost, targetURI, nil)
		probeReq.Header.Set("Authorization", "DPoP "+token)
		probeReq.Header.Set("DPoP", dpopProof)
		replayCache := auth.NewDPoPReplayCache(64)
		dpopClaims, err := auth.VerifyPQDPoPProof(probeReq, auth.PQDPoPVerifyOptions{
			ExpectedAccessToken: token,
			ExpectedJKT:         holderJKT,
			ExpectedTokenClaims: claims,
			RequireNonce:        true,
			NonceSecret:         dpopNonceSecret,
			ReplayCache:         replayCache,
			Now:                 func() time.Time { return now.Add(2 * time.Second) },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"auth_version":     auth.Version,
			"alg":              verifiedJWT.Alg,
			"kid":              "mvc-pq-composite-1",
			"issuer_jkt":       issuerJKT,
			"holder_jkt":       holderJKT,
			"token":            token,
			"verified_subject": verifiedJWT.Subject,
			"dpop_proof":       dpopProof,
			"dpop_jkt":         dpopClaims.JKT,
			"dpop_verified":    true,
			"signature_bytes":  auth.CompositePQSignatureSize,
			"all_certified":    true,
		})
	}).Name("auth.pq_composite_token")

	// 3. Auth v0.13.0: RFC 9180 Hybrid PQ HPKE (`MLKEM768-X25519`) Encrypted Identity Assertion Envelope.
	app.Router.Post("/api/auth/pq-hpke-envelope", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Issuer    string         `json:"issuer,omitempty"`
			Audience  string         `json:"audience,omitempty"`
			Purpose   string         `json:"purpose,omitempty"`
			Assertion map[string]any `json:"assertion,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		hpkeCtx := auth.HPKETokenContext{
			Issuer:   strings.TrimSpace(req.Issuer),
			Audience: strings.TrimSpace(req.Audience),
			Purpose:  strings.TrimSpace(req.Purpose),
		}
		if hpkeCtx.Issuer == "" {
			hpkeCtx.Issuer = "https://idp.rawgo.local"
		}
		if hpkeCtx.Audience == "" {
			hpkeCtx.Audience = "https://vault.rawgo.local"
		}
		if hpkeCtx.Purpose == "" {
			hpkeCtx.Purpose = "pq-confidential-identity-assertion"
		}
		assertion := req.Assertion
		if len(assertion) == 0 {
			assertion = map[string]any{
				"sub":       "usr_pq_mvc_01",
				"clearance": "QUANTUM-TREASURY",
				"tenant":    "rawgo-sovereign",
			}
		}
		plaintext, err := json.Marshal(assertion)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}

		env, err := auth.SealHPKETokenEnvelope(hpkePub, plaintext, hpkeCtx, &auth.HPKESealOptions{
			KID:  "mvc-pq-hpke-mlkem768x25519-1",
			KDF:  hpke.HKDFSHA256(),
			AEAD: hpke.AES256GCM(),
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		compact, err := env.EncodeCompact()
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		decodedEnv, err := auth.DecodeHPKETokenEnvelopeCompact(compact)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		opened, err := auth.OpenHPKETokenEnvelope(hpkePriv, decodedEnv, hpkeCtx)
		if err != nil || !bytes.Equal(opened, plaintext) {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": fmt.Sprintf("hpke round-trip failed: %v", err)})
			return
		}
		var openedMap map[string]any
		_ = json.Unmarshal(opened, &openedMap)

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                      true,
			"auth_version":            auth.Version,
			"kid":                     "mvc-pq-hpke-mlkem768x25519-1",
			"kem":                     "MLKEM768-X25519",
			"kdf":                     "HKDF-SHA256",
			"aead":                    "AES-256-GCM",
			"compact_envelope":        compact,
			"encapsulated_key_bytes":  len(decodedEnv.EncapsulatedKey),
			"ciphertext_bytes":        len(decodedEnv.Ciphertext),
			"round_trip_verified":     true,
			"aad_bound":               true,
			"opened_assertion":        openedMap,
			"all_certified":           true,
		})
	}).Name("auth.pq_hpke_envelope")

	// 4. NexosJS v0.2.0: HMAC-Sealed `nxrs1` Resumable Snapshot + Selective Hydration Plan + View-Transition Manifest.
	app.Router.Post("/api/nexos/resumable-plan", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			RoutePath        string                             `json:"route_path,omitempty"`
			FromRoute        string                             `json:"from_route,omitempty"`
			ToRoute          string                             `json:"to_route,omitempty"`
			EagerBudgetBytes int                                `json:"eager_budget_bytes,omitempty"`
			Scope            map[string]any                     `json:"scope,omitempty"`
			Islands          []nexosjs.HydrationIslandInput     `json:"islands,omitempty"`
			SharedElements   []nexosjs.SharedTransitionElement  `json:"shared_elements,omitempty"`
			Patches          []nexosjs.DOMPatchOp               `json:"patches,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		routePath := strings.TrimSpace(req.RoutePath)
		if routePath == "" {
			routePath = "/desk/orderbook"
		}
		fromRoute := strings.TrimSpace(req.FromRoute)
		if fromRoute == "" {
			fromRoute = "/desk"
		}
		toRoute := strings.TrimSpace(req.ToRoute)
		if toRoute == "" {
			toRoute = routePath
		}
		budget := req.EagerBudgetBytes
		if budget <= 0 {
			budget = 10_000
		}
		scope := req.Scope
		if len(scope) == 0 {
			scope = map[string]any{
				"symbol":     "BTC-USD",
				"depth":      10,
				"api_secret": "should-be-redacted-automatically",
			}
		}

		snapIn := nexosjs.ResumableSnapshotInput{
			IslandID:   "l3-depth-ladder",
			ModuleURL:  "/assets/islands/l3_depth_ladder.js",
			ExportName: "resumeDepthLadder",
			RoutePath:  routePath,
			Strategy:   nexosjs.HydrationStrategyInteraction,
			Events:     []string{"click", "keydown"},
			Scope:      scope,
		}
		sealedSnap, snapPayload, err := nexosCodec.MarshalResumableSnapshot(snapIn)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		scriptTag, err := nexosjs.RenderResumableScriptTag(nexosCodec, snapIn, "mvc-wave7-nonce")
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		verifiedSnap, err := nexosCodec.VerifyAndUnmarshalResumableSnapshot(sealedSnap, routePath)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		islands := req.Islands
		if len(islands) == 0 {
			islands = []nexosjs.HydrationIslandInput{
				{ID: "pq-session-nav", ModuleURL: "/assets/islands/pq_nav.js", Strategy: nexosjs.HydrationStrategyEager, JSBytes: 7500, Priority: 10, Critical: true},
				{ID: "promo-ribbon", ModuleURL: "/assets/islands/promo.js", Strategy: nexosjs.HydrationStrategyEager, JSBytes: 6500, Priority: 2, Events: []string{"click"}},
				{ID: "l3-depth-ladder", ModuleURL: "/assets/islands/l3_depth_ladder.js", Strategy: nexosjs.HydrationStrategyVisible, JSBytes: 14000, Priority: 8},
				{ID: "irrbb-footnote", ModuleURL: "/assets/islands/footnote.js", Strategy: nexosjs.HydrationStrategyIdle, JSBytes: 4200, Priority: 1},
			}
		}
		hydrationPlan := nexosjs.PlanSelectiveHydration(islands, budget)

		shared := req.SharedElements
		if len(shared) == 0 {
			shared = []nexosjs.SharedTransitionElement{
				{Name: "Desk Card:BTC-USD", FromSelector: `[data-instrument="BTC-USD"]`, ToSelector: "#active-book-header", DurationMs: 220, Easing: "ease-out"},
			}
		}
		patches := req.Patches
		if len(patches) == 0 {
			patches = []nexosjs.DOMPatchOp{
				{Op: "replace", TargetSelector: "#desk-outlet", HTML: "<section id=\"active-book-header\">BTC-USD L3 Book</section>"},
				{Op: "update-text", TargetSelector: "#page-title", Text: "BTC-USD Order Book"},
			}
		}
		vtManifest, err := nexosjs.BuildViewTransitionManifest(fromRoute, toRoute, shared, patches)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                       true,
			"nexosjs_version":          nexosjs.Version,
			"sealed_snapshot":          sealedSnap,
			"script_tag":               scriptTag,
			"snapshot_verified":        verifiedSnap.IslandID == "l3-depth-ladder",
			"redacted_fields":          snapPayload.RedactedFields,
			"hydration_plan":           hydrationPlan,
			"view_transition_manifest": vtManifest,
			"all_certified":            true,
		})
	}).Name("nexos.resumable_plan")

	// 5. Ledger v0.11.0: Basel III IRRBB (19 Buckets, 6 Shocks) + LCR + NSFR + ISO 20022 `pacs.009.001.10` FI Cover Settlement.
	app.Router.Post("/api/treasury/irrbb-lcr-nsfr", func(w http.ResponseWriter, r *http.Request) {
		irrbbRep, err := ledger.ComputeIRRBBStandardized(commercepack.DefaultWave7IRRBB19BucketPortfolio())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		lcrRep, err := ledger.ComputeBaselLCR(ledger.BaselLCRInput{
			InstitutionID: "MVC-WAVE7-TREASURY",
			Currency:      "USD",
			HQLAAssets: []ledger.LCRHQLAAsset{
				{AssetID: "CB-RESERVES", Level: ledger.LCRHQLALevel1, MarketValueMinor: 95_000_000_00},
				{AssetID: "AGENCY-2A", Level: ledger.LCRHQLALevel2A, MarketValueMinor: 30_000_000_00},
				{AssetID: "CORP-2B", Level: ledger.LCRHQLALevel2B, MarketValueMinor: 10_000_000_00},
			},
			CashOutflows: []ledger.LCRCashOutflow{
				{CategoryID: "RETAIL-STABLE", AmountMinor: 500_000_000_00, RunOffRateBps: 300},
				{CategoryID: "CORP-OPERATIONAL", AmountMinor: 240_000_000_00, RunOffRateBps: 2500},
				{CategoryID: "FI-UNSECURED", AmountMinor: 20_000_000_00, RunOffRateBps: 10_000},
			},
			CashInflows: []ledger.LCRCashInflow{
				{CategoryID: "PERFORMING-30D", AmountMinor: 40_000_000_00, InflowRateBps: 5000},
			},
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		nsfrRep, err := ledger.ComputeBaselNSFR(ledger.BaselNSFRInput{
			InstitutionID: "MVC-WAVE7-TREASURY",
			Currency:      "USD",
			FundingItems: []ledger.NSFRFundingItem{
				{ItemID: "CET1", Tier: ledger.NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 180_000_000_00},
				{ItemID: "RETAIL", Tier: ledger.NSFRASFStableRetail95, CarryingAmountMinor: 500_000_000_00},
				{ItemID: "WHOLESALE-OP", Tier: ledger.NSFRASFWholesaleOperational50, CarryingAmountMinor: 200_000_000_00},
			},
			AssetItems: []ledger.NSFRAssetItem{
				{ItemID: "CASH-CB", Tier: ledger.NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 120_000_000_00},
				{ItemID: "UST-L1", Tier: ledger.NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 160_000_000_00},
				{ItemID: "MORTGAGES", Tier: ledger.NSFRRSFResidentialMortgage65, CarryingAmountMinor: 400_000_000_00},
				{ItemID: "LOANS", Tier: ledger.NSFRRSFPerformingLoans85, CarryingAmountMinor: 200_000_000_00},
			},
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
		pacsDoc, err := ledger.BuildPacs009V10FITransfer(ledger.Pacs009V10TransferSpec{
			MessageID:            "MVC-PACS009V10-001",
			CreationDateTime:     now,
			SettlementDate:       "2026-11-16",
			SettlementMethod:     "COVE",
			InstructingAgentBIC:  "CHASUS33XXX",
			InstructedAgentBIC:   "CITIUS33XXX",
			IntermediaryAgent1BIC: "IRVTUS3NXXX",
			InstructionID:        "MVC-INSTR-001",
			EndToEndID:           "MVC-E2E-001",
			TxID:                 "MVC-TX-001",
			SettlementPriority:   "HIGH",
			AmountMinor:          12_500_000_00,
			Currency:             "USD",
			DebtorFIBIC:          "DEUTDEFFXXX",
			DebtorFIName:         "Deutsche Bank AG",
			DebtorAccountIBAN:    "DE89370400440532013000",
			CreditorFIBIC:        "BARCGB22XXX",
			CreditorFIName:       "Barclays Bank PLC",
			CreditorAccountIBAN:  "GB29NWBK60161331926819",
			PurposeCode:          "INTC",
			RemittanceInfo:       "MVC Wave 7 Pacs.009.001.10 Cover Settlement",
			UnderlyingCustomerTransfer: &ledger.Pacs009V10UnderlyingCustomerCreditTransfer{
				DebtorName:            "EuroGrid GmbH",
				DebtorIBAN:            "DE89370400440532013000",
				DebtorAgentBIC:        "DEUTDEFFXXX",
				CreditorAgentBIC:      "BARCGB22XXX",
				CreditorName:          "Thames Turbines PLC",
				CreditorIBAN:          "GB29NWBK60161331926819",
				InstructedAmountMinor: 12_500_000_00,
				InstructedCurrency:    "USD",
				RemittanceInfo:        "Substation HVDC Invoice",
			},
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		xmlBytes, err := ledger.MarshalPacs009V10XML(pacsDoc)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		parsedDoc, err := ledger.ParsePacs009V10XML(xmlBytes)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		eng := ledger.NewEngine()
		_ = eng.RegisterAccount(ledger.AccountSpec{ID: "nostro:usd:citi", Name: "USD Nostro", Type: ledger.AccountAsset, Currency: "USD", EnforceNonNegative: true})
		_ = eng.RegisterAccount(ledger.AccountSpec{ID: "vostro:usd:deut", Name: "USD Vostro", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true})
		_ = eng.RegisterAccount(ledger.AccountSpec{ID: "equity:usd:cet1", Name: "USD CET1", Type: ledger.AccountEquity, Currency: "USD"})
		if _, err := eng.CommitTransaction(ledger.Transaction{
			TxID:        "mvc-wave7-prefund",
			Description: "Prefund Nostro/Vostro",
			Timestamp:   now,
			Postings: []ledger.Posting{
				{AccountID: "nostro:usd:citi", Type: ledger.EntryDebit, AmountCents: 20_000_000_00, Currency: "USD"},
				{AccountID: "vostro:usd:deut", Type: ledger.EntryCredit, AmountCents: 12_500_000_00, Currency: "USD"},
				{AccountID: "equity:usd:cet1", Type: ledger.EntryCredit, AmountCents: 7_500_000_00, Currency: "USD"},
			},
		}); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		settleRes, err := ledger.SettlePacs009V10FITransfer(eng, ledger.Pacs009V10SettlementRequest{
			SettlementID:    "MVC-SETTLE-COV-01",
			Direction:       ledger.Pacs009V10OutboundNostro,
			NostroAccountID: "nostro:usd:citi",
			VostroAccountID: "vostro:usd:deut",
			Document:        parsedDoc,
			SettledAt:       now,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"version":            ledger.Version,
			"irrbb":              irrbbRep,
			"lcr":                lcrRep,
			"nsfr":               nsfrRep,
			"pacs009_xml":        string(xmlBytes),
			"pacs009_settlement": settleRes,
			"all_certified":      len(irrbbRep.Scenarios) == 6 && lcrRep.Compliant && nsfrRep.Compliant && settleRes.TrialBalanceOK,
		})
	}).Name("treasury.irrbb_lcr_nsfr")

	// 6. Wave 7 Domain-Pack Root Mirrors on `mvc.App`:
	app.Router.Post("/api/ai/egraph-datalog-pushout", func(w http.ResponseWriter, r *http.Request) {
		rep, err := aipack.VerifyEGraphDatalogAndHomotopyPushout(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.wave7.egraph_datalog_pushout")

	app.Router.Post("/api/quant/orderbook-fba-irrbb-lcr", func(w http.ResponseWriter, r *http.Request) {
		rep, err := commercepack.EvaluateOrderBookFBAIRRBBAndLCRSuite(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("commerce.wave7.orderbook_fba_irrbb_lcr")

	app.Router.Post("/api/data/sqlite-v014-parquet-roaring-lrc", func(w http.ResponseWriter, r *http.Request) {
		rep, err := datapack.ProbeSQLiteV014ParquetRoaringAndLRC(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("data.wave7.lakehouse_suite")

	app.Router.Post("/api/ops/pqc-oram-timedauto", func(w http.ResponseWriter, r *http.Request) {
		var req opspack.PQCORAMTimedAutoRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := opspack.VerifyPQCORAMAndTimedAutoSLA(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ops.wave7.pqc_oram_timedauto")

	app.Router.Post("/api/scicomp/fmm3d-etdrk4-tt-als", func(w http.ResponseWriter, r *http.Request) {
		rep, err := sciPack.RunFMM3DETDRK4AndTTALSPipeline(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("scicomp.wave7.fmm3d_etdrk4_tt_als")

	return nil
}
