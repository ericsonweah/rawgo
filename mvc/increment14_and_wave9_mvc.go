package mvc

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

type devWave9AuthKeys struct {
	voprfIssuer   *auth.VOPRFIssuer
	pqKeyPair     *auth.CompositePQKeyPair
	deviceKey     ed25519.PrivateKey
	attackerEdKey ed25519.PrivateKey
}

var cachedDevWave9AuthKeys = sync.OnceValues(func() (*devWave9AuthKeys, error) {
	voprfSeed := make([]byte, 32)
	var pqSeed [auth.CompositePQSeedSize]byte
	devEdSeed := make([]byte, ed25519.SeedSize)
	attEdSeed := make([]byte, ed25519.SeedSize)
	for i := 0; i < 32; i++ {
		voprfSeed[i] = byte(0x5A ^ (i * 11))
		devEdSeed[i] = byte(0x3C ^ (i * 17))
		attEdSeed[i] = byte(0xA9 ^ (i * 23))
	}
	for i := 0; i < auth.CompositePQSeedSize; i++ {
		pqSeed[i] = byte(0x6D ^ (i * 19))
	}
	voprfIss, err := auth.DeriveVOPRFIssuer(voprfSeed, "rawgo-mvc-wave9-privacypass-voprf")
	if err != nil {
		return nil, err
	}
	pqKP, err := auth.DeriveCompositePQKeyPair(pqSeed[:])
	if err != nil {
		return nil, err
	}
	return &devWave9AuthKeys{
		voprfIssuer:   voprfIss,
		pqKeyPair:     pqKP,
		deviceKey:     ed25519.NewKeyFromSeed(devEdSeed),
		attackerEdKey: ed25519.NewKeyFromSeed(attEdSeed),
	}, nil
})

func evaluateWave9AuthPrivacyPassDBSCPQHTTPSig(
	voprfIssuer *auth.VOPRFIssuer,
	pqKP *auth.CompositePQKeyPair,
	deviceKey ed25519.PrivateKey,
	attackerKey ed25519.PrivateKey,
	cookieSecret []byte,
	subject string,
) (map[string]any, error) {
	sub := strings.TrimSpace(subject)
	if sub == "" {
		sub = "usr_wave9_zt_operator"
	}
	now := time.Now().UTC()

	// 1a. RFC 9380 P256_XMD:SHA-256_SSWU_RO_ constant-time hash-to-curve.
	h2cPt, err := auth.HashToCurveP256SSWU([]byte("rawgo-wave9-sswu:"+sub), "RAWGO-VOPRF-P256-SSWU-TEST")
	if err != nil || len(h2cPt) != 33 || (h2cPt[0] != 0x02 && h2cPt[0] != 0x03) {
		return nil, fmt.Errorf("mvc/wave9: HashToCurveP256SSWU failed: len=%d err=%v", len(h2cPt), err)
	}

	// 1b. RFC 9497 VOPRF + RFC 9577 / RFC 9578 Type 0x0001 Privacy Pass Issuance, Redemption & Double-Spend Strike.
	ppIssuer, err := auth.NewPrivacyPassIssuer(auth.PrivacyPassIssuerConfig{
		IssuerName:          "auth.rawgo.local",
		DefaultOriginInfo:   "api.rawgo.local",
		VOPRF:               voprfIssuer,
		MaxTrackedTokens:    256,
		DoubleSpendCacheTTL: 10 * time.Minute,
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: NewPrivacyPassIssuer: %w", err)
	}
	chalBytes, _, err := ppIssuer.IssueChallenge("api.rawgo.local", nil)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: IssueChallenge: %w", err)
	}
	ppState, tokReq, err := auth.PreparePrivacyPassTokenRequest(chalBytes, ppIssuer.PublicKeyBytes())
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: PreparePrivacyPassTokenRequest: %w", err)
	}
	tokResp, err := ppIssuer.EvaluateTokenRequest(tokReq)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: EvaluateTokenRequest: %w", err)
	}
	ppToken, err := auth.FinalizePrivacyPassToken(ppState, tokResp)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: FinalizePrivacyPassToken: %w", err)
	}
	verifiedPP, err := auth.VerifyPrivacyPassToken(ppIssuer, ppToken.AuthorizationHeader(), nil)
	if err != nil || verifiedPP.TokenType != 0x0001 {
		return nil, fmt.Errorf("mvc/wave9: VerifyPrivacyPassToken failed: %v", err)
	}
	_, replayPPErr := auth.VerifyPrivacyPassToken(ppIssuer, ppToken.AuthorizationHeader(), nil)
	ppDoubleSpendRejected := errors.Is(replayPPErr, auth.ErrPrivacyPassDoubleSpend) && ppIssuer.DoubleSpendStrikes(ppToken) >= 1

	// 1c. W3C Device-Bound Session Credentials (DBSC) Registration, Cross-Device Theft Rejection & Epoch Rotation.
	dbscSrv, err := auth.NewDBSCServer(auth.DBSCServerConfig{
		Origin:                    "https://console.rawgo.local",
		CookieSecret:              cookieSecret,
		RegistrationPath:          "/auth/dbsc/register",
		RefreshPath:               "/auth/dbsc/refresh",
		CookieTTL:                 3 * time.Minute,
		SessionTTL:                2 * time.Hour,
		ChallengeTTL:              2 * time.Minute,
		RequireRegistrationTicket: true,
		BindDeviceContextHeader:   "X-Device-Context",
		Now:                       func() time.Time { return now },
	})
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: NewDBSCServer: %w", err)
	}
	regChal, _, err := dbscSrv.IssueRegistrationTrigger(httptest.NewRecorder(), sub, "bind_wave9_01")
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: IssueRegistrationTrigger: %w", err)
	}
	regProof, err := auth.CreateDBSCProofJWT(
		deviceKey,
		regChal,
		"https://console.rawgo.local/auth/dbsc/register",
		"",
		"bind_wave9_01",
		true,
		now,
	)
	if err != nil {
		return nil, fmt.Errorf("mvc/wave9: CreateDBSCProofJWT reg: %w", err)
	}
	regReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/register", nil)
	regReq.Header.Set(auth.DBSCHeaderResponse, regProof)
	regReq.Header.Set("X-Device-Context", "enclave-mac-01")
	regRec := httptest.NewRecorder()
	sessReg, err := auth.StartDBSCSession(dbscSrv, regRec, regReq, "")
	if err != nil || len(regRec.Result().Cookies()) != 1 {
		return nil, fmt.Errorf("mvc/wave9: StartDBSCSession failed: err=%v cookies=%d", err, len(regRec.Result().Cookies()))
	}
	cookieEp1 := regRec.Result().Cookies()[0]

	// Stolen cookie replay from different device context must return 401.
	stolenReq := httptest.NewRequest(http.MethodGet, "https://console.rawgo.local/api/me", nil)
	stolenReq.AddCookie(cookieEp1)
	stolenReq.Header.Set("X-Device-Context", "rogue-vm-99")
	stolenReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	stolenRec := httptest.NewRecorder()
	dbscSrv.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(stolenRec, stolenReq)
	stolenCookieBlocked := stolenRec.Code == http.StatusUnauthorized

	// Refresh challenge + rogue hardware key rejection + legitimate Epoch-2 rotation.
	chalReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/refresh", nil)
	chalReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	chalRec := httptest.NewRecorder()
	_, _, _ = auth.RefreshDBSCSession(dbscSrv, chalRec, chalReq)
	chalHdr := chalRec.Header().Get(auth.DBSCHeaderChallenge)
	q1 := strings.IndexByte(chalHdr, '"')
	q2 := -1
	if q1 >= 0 {
		q2 = strings.IndexByte(chalHdr[q1+1:], '"')
	}
	if q1 < 0 || q2 < 0 {
		return nil, fmt.Errorf("mvc/wave9: missing Sec-Session-Challenge header: %q", chalHdr)
	}
	refreshNonce := chalHdr[q1+1 : q1+1+q2]

	attProof, err := auth.CreateDBSCProofJWT(
		attackerKey,
		refreshNonce,
		"https://console.rawgo.local/auth/dbsc/refresh",
		sessReg.SessionID,
		"",
		false,
		now,
	)
	if err != nil {
		return nil, err
	}
	attReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/refresh", nil)
	attReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	attReq.Header.Set(auth.DBSCHeaderResponse, attProof)
	attReq.Header.Set("X-Device-Context", "enclave-mac-01")
	_, _, attErr := auth.RefreshDBSCSession(dbscSrv, httptest.NewRecorder(), attReq)
	rogueRefreshBlocked := errors.Is(attErr, auth.ErrDBSCProofInvalid)

	validRefProof, err := auth.CreateDBSCProofJWT(
		deviceKey,
		refreshNonce,
		"https://console.rawgo.local/auth/dbsc/refresh",
		sessReg.SessionID,
		"",
		false,
		now,
	)
	if err != nil {
		return nil, err
	}
	refReq := httptest.NewRequest(http.MethodPost, "https://console.rawgo.local/auth/dbsc/refresh", nil)
	refReq.Header.Set(auth.DBSCHeaderSessionID, sessReg.SessionID)
	refReq.Header.Set(auth.DBSCHeaderResponse, validRefProof)
	refReq.Header.Set("X-Device-Context", "enclave-mac-01")
	refRec := httptest.NewRecorder()
	rotatedReg, cookieEp2, err := auth.RefreshDBSCSession(dbscSrv, refRec, refReq)
	if err != nil || rotatedReg == nil || cookieEp2 == nil || rotatedReg.RotationEpoch != 2 {
		return nil, fmt.Errorf("mvc/wave9: RefreshDBSCSession failed: reg=%+v err=%v", rotatedReg, err)
	}
	dbscOK := stolenCookieBlocked && rogueRefreshBlocked && rotatedReg.RotationEpoch == 2

	// 1d. Post-Quantum Composite RFC 9421 HTTP Message Signatures (`alg="mldsa65-ed25519"`) + RFC 9530 Content-Digest.
	payload := []byte(`{"action":"settle","amount_minor":5000000}`)
	signedReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.local/v1/settlements", bytes.NewReader(payload))
	signedReq.Host = "api.rawgo.local"
	signedReq.Header.Set("Content-Type", "application/json")
	if err := auth.SignPQCompositeHTTPMessage(signedReq, pqKP, &auth.PQHTTPMessageSignOptions{
		Label:                "pqsig1",
		KeyID:                "kid-mvc-wave9-pq-01",
		IncludeContentDigest: true,
		Created:              now,
		TTL:                  5 * time.Minute,
		Tag:                  "rawgo-pq-rpc-v1",
		Deterministic:        true,
		Now:                  func() time.Time { return now },
	}); err != nil {
		return nil, fmt.Errorf("mvc/wave9: SignPQCompositeHTTPMessage: %w", err)
	}

	nonceCache := auth.NewHTTPSignatureNonceCache(64, 10*time.Minute)
	verifiedSig, err := auth.VerifyPQCompositeHTTPMessage(signedReq, pqKP.PublicKey(), &auth.PQHTTPMessageVerifyOptions{
		Label:                "pqsig1",
		RequireContentDigest: true,
		RequireNonce:         true,
		RequireExpires:       true,
		NonceCache:           nonceCache,
		Now:                  func() time.Time { return now.Add(time.Second) },
	})
	if err != nil || !verifiedSig.ContentDigestVerified || verifiedSig.Alg != "mldsa65-ed25519" {
		return nil, fmt.Errorf("mvc/wave9: VerifyPQCompositeHTTPMessage failed: sig=%+v err=%v", verifiedSig, err)
	}
	// Replay with identical nonce must fail closed.
	replaySigReq := signedReq.Clone(context.Background())
	replaySigReq.Body = io.NopCloser(bytes.NewReader(payload))
	_, sigReplayErr := auth.VerifyPQCompositeHTTPMessage(replaySigReq, pqKP.PublicKey(), &auth.PQHTTPMessageVerifyOptions{
		Label:                "pqsig1",
		RequireContentDigest: true,
		RequireNonce:         true,
		NonceCache:           nonceCache,
		Now:                  func() time.Time { return now.Add(2 * time.Second) },
	})
	pqSigReplayBlocked := sigReplayErr != nil

	allOK := len(h2cPt) == 33 && ppDoubleSpendRejected && dbscOK && verifiedSig.ContentDigestVerified && pqSigReplayBlocked
	return map[string]any{
		"ok":                             true,
		"auth_version":                   auth.Version,
		"subject":                        sub,
		"sswu_compressed_point_bytes":    len(h2cPt),
		"privacypass_token_bytes":        len(ppToken.Bytes()),
		"privacypass_double_spend_block": ppDoubleSpendRejected,
		"dbsc_session_id":                rotatedReg.SessionID,
		"dbsc_rotated_epoch":             rotatedReg.RotationEpoch,
		"dbsc_stolen_cookie_blocked":     stolenCookieBlocked,
		"dbsc_rogue_refresh_blocked":     rogueRefreshBlocked,
		"pq_http_sig_alg":                verifiedSig.Alg,
		"pq_http_sig_digest_verified":    verifiedSig.ContentDigestVerified,
		"pq_http_sig_replay_blocked":     pqSigReplayBlocked,
		"all_certified":                  allOK,
	}, nil
}

func (app *App) configureIncrement14AndWave9Integration(secretBytes []byte) error {
	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}

	var (
		voprfIssuer *auth.VOPRFIssuer
		pqKP        *auth.CompositePQKeyPair
		deviceKey   ed25519.PrivateKey
		attackerKey ed25519.PrivateKey
	)
	if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
		var seed [32]byte
		if _, err := rand.Read(seed[:]); err != nil {
			return err
		}
		var err error
		voprfIssuer, err = auth.DeriveVOPRFIssuer(seed[:], "rawgo-mvc-wave9-prod-voprf")
		if err != nil {
			return err
		}
		pqKP, err = auth.GenerateCompositePQKeyPair()
		if err != nil {
			return err
		}
		_, deviceKey, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		_, attackerKey, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
	} else {
		devKeys, err := cachedDevWave9AuthKeys()
		if err != nil {
			return err
		}
		voprfIssuer = devKeys.voprfIssuer
		pqKP = devKeys.pqKeyPair
		deviceKey = devKeys.deviceKey
		attackerKey = devKeys.attackerEdKey
	}

	dbscCookieSecret := sha256.Sum256(append([]byte("rawgo-mvc-wave9-dbsc-cookie:"), secretBytes...))
	sciPack := scicomppack.New()

	// 1. Auth v0.15.0: RFC 9380 SSWU + RFC 9577/9578 Privacy Pass + W3C DBSC + PQ RFC 9421 HTTP Message Signatures.
	app.RegisterOperation("mvc.wave9.auth.privacypass_dbsc_pqhttpsig", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		sub, _ := input["subject"].(string)
		return evaluateWave9AuthPrivacyPassDBSCPQHTTPSig(voprfIssuer, pqKP, deviceKey, attackerKey, dbscCookieSecret[:], sub)
	})
	app.Router.Post("/api/auth/privacypass-dbsc-pqhttpsig", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Subject string `json:"subject,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		out, err := evaluateWave9AuthPrivacyPassDBSCPQHTTPSig(voprfIssuer, pqKP, deviceKey, attackerKey, dbscCookieSecret[:], req.Subject)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, out)
	}).Name("auth.privacypass_dbsc_pqhttpsig")

	// 2. Observability WAF v0.2.0: Lexical SQLi/XSS + Path Canonicalization + Anomaly Middleware.
	app.RegisterOperation("observability.wave9.waf_lexical_anomaly", func(_ context.Context, _ *App, _ map[string]any) (any, error) {
		return obspack.ProbeWAFLexicalAndAnomalyMiddleware()
	})
	wafWave9Handler := func(w http.ResponseWriter, _ *http.Request) {
		rep, err := obspack.ProbeWAFLexicalAndAnomalyMiddleware()
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}
	app.Router.Post("/api/ops/waf-lexical-anomaly", wafWave9Handler).Name("ops.wave9.waf_lexical_anomaly")
	app.Router.Post("/api/observability/waf-lexical-anomaly", wafWave9Handler).Name("observability.wave9.waf_lexical_anomaly")

	// 3. Treasury & Commerce Wave 9: Basel III IRB / LEV30 / LEX + ISO 20022 sese.023 DvP / pacs.010 + Stochastic Benders.
	app.RegisterOperation("commerce.wave9.irb_lev_lex_dvp_benders", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		var req commercepack.IRBLEVLEXDvPBendersRequest
		if len(input) > 0 {
			raw, _ := json.Marshal(input)
			_ = json.Unmarshal(raw, &req)
		}
		return commercepack.EvaluateIRBLEVLEXDvPAndBendersSuite(ctx, req)
	})
	treasuryWave9Handler := func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.IRBLEVLEXDvPBendersRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := commercepack.EvaluateIRBLEVLEXDvPAndBendersSuite(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}
	app.Router.Post("/api/treasury/irb-lev-lex-dvp-benders", treasuryWave9Handler).Name("treasury.irb_lev_lex_dvp_benders")
	app.Router.Post("/api/quant/irb-lev-lex-dvp-benders", treasuryWave9Handler).Name("commerce.wave9.irb_lev_lex_dvp_benders")

	// 4. Data Pack Wave 9: SQLite v0.16.0 (AQE/IVM/PIVOT) + FST + SA-IS + CSA + Sharding.
	app.RegisterOperation("data.wave9.sqlite_fst_sais_csa_sharding", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return datapack.ProbeSQLiteV016FSTSAISCSAAndSharding(ctx, nil)
	})
	app.Router.Post("/api/data/sqlite-v016-fst-sais-csa-sharding", func(w http.ResponseWriter, r *http.Request) {
		rep, err := datapack.ProbeSQLiteV016FSTSAISCSAAndSharding(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("data.wave9.sqlite_fst_sais_csa_sharding")

	// 5. AI Pack Wave 9: Gentzen v0.10.0 Freudenthal & Cup Ring + Knuth-Bendix + LALR(1)/Incremental LR(1).
	app.RegisterOperation("ai.wave9.freudenthal_knuthbendix_lr1", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return aipack.VerifyFreudenthalCupRingKnuthBendixAndLR1(ctx)
	})
	app.Router.Post("/api/ai/freudenthal-knuthbendix-lr1", func(w http.ResponseWriter, r *http.Request) {
		rep, err := aipack.VerifyFreudenthalCupRingKnuthBendixAndLR1(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.wave9.freudenthal_knuthbendix_lr1")

	// 6. Protocol Pack Wave 9: Min-Plus Network Calculus PBOO + WebRTC STUN/ICE-Lite/DCEP/SCTP DataChannel.
	app.RegisterOperation("protocol.wave9.netcalc_webrtc", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return protocolpack.ProbeNetCalcPBOOAndWebRTCDataChannelSuite(ctx)
	})
	app.Router.Post("/api/protocol/netcalc-webrtc", func(w http.ResponseWriter, r *http.Request) {
		rep, err := protocolpack.ProbeNetCalcPBOOAndWebRTCDataChannelSuite(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("protocol.wave9.netcalc_webrtc")

	// 7. Ops Pack Wave 9: ACME v0.2.0 + SLSA Provenance + OSCAL Compliance + Durable 2PC/3PC/Wound-Wait + ProcessMine.
	app.RegisterOperation("ops.wave9.acme_provenance_compliance_twopc_processmine", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return opspack.VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx)
	})
	app.Router.Post("/api/ops/acme-provenance-compliance-twopc-processmine", func(w http.ResponseWriter, r *http.Request) {
		rep, err := opspack.VerifyACMEProvenanceComplianceTwoPCAndProcessMine(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ops.wave9.acme_provenance_compliance_twopc_processmine")

	// 8. SciComp Pack Wave 9: SDP Primal-Dual/SOS + Restarted PDHG LP/BoxQP/TV2D + 2D FVM Euler/SWE.
	app.RegisterOperation("scicomp.wave9.sdp_pdhg_fvm2d", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		return sciPack.RunSDPPDHGAndFVM2DPipeline(ctx)
	})
	app.Router.Post("/api/scicomp/sdp-pdhg-fvm2d", func(w http.ResponseWriter, r *http.Request) {
		rep, err := sciPack.RunSDPPDHGAndFVM2DPipeline(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("scicomp.wave9.sdp_pdhg_fvm2d")

	return nil
}
