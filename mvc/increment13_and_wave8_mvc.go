package mvc

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
)

type devWave8PQKeys struct {
	issuerKP *auth.CompositePQKeyPair
	holderKP *auth.CompositePQKeyPair
}

var cachedDevWave8PQKeys = sync.OnceValues(func() (*devWave8PQKeys, error) {
	var issuerSeed [auth.CompositePQSeedSize]byte
	var holderSeed [auth.CompositePQSeedSize]byte
	for i := 0; i < auth.CompositePQSeedSize; i++ {
		issuerSeed[i] = byte(0x47 ^ (i * 7))
		holderSeed[i] = byte(0x93 ^ (i * 13))
	}
	issuerKP, err := auth.DeriveCompositePQKeyPair(issuerSeed[:])
	if err != nil {
		return nil, err
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(holderSeed[:])
	if err != nil {
		return nil, err
	}
	return &devWave8PQKeys{
		issuerKP: issuerKP,
		holderKP: holderKP,
	}, nil
})

func (app *App) configureIncrement13AndWave8Integration(secretBytes []byte) error {
	var (
		issuerKP *auth.CompositePQKeyPair
		holderKP *auth.CompositePQKeyPair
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
	} else {
		devKeys, err := cachedDevWave8PQKeys()
		if err != nil {
			return err
		}
		issuerKP = devKeys.issuerKP
		holderKP = devKeys.holderKP
	}

	prfSeed1 := sha256.Sum256(append([]byte("rawgo-mvc-wave8-prf-first-v1:"), secretBytes...))
	prfSeed2 := sha256.Sum256(append([]byte("rawgo-mvc-wave8-prf-second-v1:"), secretBytes...))
	prfRot1 := sha256.Sum256(append([]byte("rawgo-mvc-wave8-prf-first-v2:"), secretBytes...))
	prfRot2 := sha256.Sum256(append([]byte("rawgo-mvc-wave8-prf-second-v2:"), secretBytes...))
	dekSeed := sha256.Sum256(append([]byte("rawgo-mvc-wave8-vault-dek:"), secretBytes...))

	sciPack := scicomppack.New()

	// 1. Auth v0.14.0: WebAuthn Level 3 PRF DEK Wrap/Unwrap/Rotate + RFC 9396 RAR PQ-DPoP + RFC 9470 Step-Up.
	app.Router.Post("/api/auth/prf-rar-stepup", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Subject               string `json:"subject,omitempty"`
			RPID                  string `json:"rp_id,omitempty"`
			VaultID               string `json:"vault_id,omitempty"`
			InstructedAmountMinor int64  `json:"instructed_amount_minor,omitempty"`
			Currency              string `json:"currency,omitempty"`
			CreditorBIC           string `json:"creditor_bic,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}

		sub := strings.TrimSpace(req.Subject)
		if sub == "" {
			sub = "usr_wave8_treasury_trader"
		}
		rpID := strings.TrimSpace(req.RPID)
		if rpID == "" {
			rpID = "treasury.rawgo.local"
		}
		vaultID := strings.TrimSpace(req.VaultID)
		if vaultID == "" {
			vaultID = "vault:sovereign-fx-desk"
		}
		amountMinor := req.InstructedAmountMinor
		if amountMinor <= 0 {
			amountMinor = 12_500_000_00
		}
		currency := strings.TrimSpace(req.Currency)
		if currency == "" {
			currency = "USD"
		}
		creditorBIC := strings.TrimSpace(req.CreditorBIC)
		if creditorBIC == "" {
			creditorBIC = "BARCGB22XXX"
		}

		// 1a. WebAuthn Level 3 PRF Vault DEK wrap, unwrap, and zero-leak epoch rotation.
		credID := "cred-fido2-prf-wave8-01"
		ks1, err := auth.DeriveWebAuthnPRFVaultKeySet(rpID, credID, prfSeed1[:], prfSeed2[:], 1)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		defer ks1.Zeroize()

		ks2, err := auth.DeriveWebAuthnPRFVaultKeySet(rpID, credID, prfRot1[:], prfRot2[:], 2)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		defer ks2.Zeroize()

		env1, err := auth.WrapDEKWithWebAuthnPRF(ks1, vaultID, dekSeed[:])
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		unwrapped1, err := auth.UnwrapDEKWithWebAuthnPRF(ks1, env1, vaultID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		env2, err := auth.RotateWebAuthnPRFEnvelope(ks1, ks2, env1, vaultID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		unwrapped2, err := auth.UnwrapDEKWithWebAuthnPRF(ks2, env2, vaultID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		prfOK := bytes.Equal(unwrapped1, dekSeed[:]) && bytes.Equal(unwrapped2, dekSeed[:]) &&
			env1.Epoch == 1 && env2.Epoch == 2 && env1.KeySetID != env2.KeySetID

		// 1b. RFC 9470 Step-Up policy challenge on low-ACR session + RFC 9396 RAR PQ-DPoP binding.
		now := time.Now().UTC()
		iss := "https://auth.rawgo.local"
		aud := "https://api.rawgo.local"
		targetURI := "https://api.rawgo.local/api/treasury/sacva-sma-camt053"
		highACR := "urn:rawgo:acr:phr-fido2-pq"

		stepPolicy := auth.StepUpPolicy{
			RequiredACRValues: []string{highACR},
			MaxAge:            5 * time.Minute,
			Realm:             "rawgo-sovereign-treasury",
			Scope:             "fx:settlement",
			Now:               func() time.Time { return now.Add(time.Second) },
		}
		lowDecision, lowStepErr := auth.EvaluateRFC9470StepUpPolicy(stepPolicy, "urn:rawgo:acr:aal1", now.Add(-15*time.Minute))
		stepUpChallengeOK := lowStepErr != nil && lowDecision != nil && !lowDecision.Satisfied &&
			strings.Contains(lowDecision.WWWAuthenticate, auth.ErrCodeInsufficientUserAuthentication)
		highDecision, highStepErr := auth.EvaluateRFC9470StepUpPolicy(stepPolicy, highACR, now)
		stepUpSatisfiedOK := highStepErr == nil && highDecision != nil && highDecision.Satisfied

		uetr := ledger.DeterministicUETR("mvc-wave8-rar-pq-dpop-" + sub)
		txDetail := auth.FinancialRARTxDetail{
			Type:                  auth.RARTypeFXSettlement,
			InstructedAmountMinor: amountMinor,
			Currency:              currency,
			CreditorBIC:           creditorBIC,
			UETR:                  uetr,
		}
		bundle, err := auth.IssueRARBoundPQToken(issuerKP, auth.RARBoundTokenIssueOptions{
			Issuer:        iss,
			Subject:       sub,
			Audience:      aud,
			ACR:           highACR,
			AuthTime:      now,
			IssuedAt:      now,
			TTL:           10 * time.Minute,
			HolderKey:     holderKP.PublicKey(),
			TxDetails:     []auth.FinancialRARTxDetail{txDetail},
			Deterministic: true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		dpopProof, err := auth.CreateRARBoundPQDPoPProof(holderKP, auth.RARBoundPQDPoPOptions{
			Method:        http.MethodPost,
			TargetURI:     targetURI,
			AccessToken:   bundle.AccessToken,
			TxDetails:     []auth.FinancialRARTxDetail{txDetail},
			IssuedAt:      now,
			Deterministic: true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		bundle.DPoPProof = dpopProof

		replayCache := auth.NewDPoPReplayCache(64)
		verifiedTx, err := auth.VerifyRARBoundPQTransaction(*bundle, auth.RARBoundTransactionVerifyOptions{
			IssuerPublicKey:      issuerKP.PublicKey(),
			ExpectedIssuer:       iss,
			ExpectedAudience:     aud,
			ExpectedMethod:       http.MethodPost,
			ExpectedHTU:          targetURI,
			ReplayCache:          replayCache,
			EnforceUETRSingleUse: true,
			StepUpPolicy:         &stepPolicy,
			Now:                  func() time.Time { return now.Add(time.Second) },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		// Verify 1-minor-unit payload substitution is rejected by constant-time RAR digest binding.
		tamperedBundle := bundle.Clone()
		tamperedBundle.TxDetails[0].InstructedAmountMinor = amountMinor + 1
		tamperedBundle.AuthorizationDetails = nil
		_, tamperErr := auth.VerifyRARBoundPQTransaction(tamperedBundle, auth.RARBoundTransactionVerifyOptions{
			IssuerPublicKey:  issuerKP.PublicKey(),
			ExpectedIssuer:   iss,
			ExpectedAudience: aud,
			ExpectedMethod:   http.MethodPost,
			ExpectedHTU:      targetURI,
			Now:              func() time.Time { return now.Add(time.Second) },
		})
		tamperRejected := tamperErr != nil

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                        true,
			"auth_version":              auth.Version,
			"prf_envelope_version":      env2.Version,
			"prf_rotated_epoch":         env2.Epoch,
			"prf_dek_roundtrip_ok":      prfOK,
			"rar_sha256":                verifiedTx.RARSHA256,
			"holder_jkt":                verifiedTx.HolderJKT,
			"verified_subject":          verifiedTx.Subject,
			"uetr":                      uetr,
			"rar_tamper_rejected":       tamperRejected,
			"step_up_challenge_header":  lowDecision.WWWAuthenticate,
			"step_up_challenge_ok":      stepUpChallengeOK,
			"step_up_satisfied_ok":      stepUpSatisfiedOK,
			"all_certified":             prfOK && stepUpChallengeOK && stepUpSatisfiedOK && tamperRejected,
		})
	}).Name("auth.prf_rar_stepup")

	// 2. Auth v0.14.0: OpenID CAEP 1.0 Continuous Access Evaluation + Salted Merkle PQ Selective Disclosure.
	app.Router.Post("/api/auth/caep-selective-merkle", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req struct {
			Subject         string   `json:"subject,omitempty"`
			SessionID       string   `json:"session_id,omitempty"`
			DisclosedClaims []string `json:"disclosed_claims,omitempty"`
		}
		if len(bytes.TrimSpace(rawBody)) > 0 {
			if err := json.Unmarshal(rawBody, &req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}

		sub := strings.TrimSpace(req.Subject)
		if sub == "" {
			sub = "usr_wave8_caep_merkle_01"
		}
		sessID := strings.TrimSpace(req.SessionID)
		if sessID == "" {
			sessID = "sess_wave8_zt_01"
		}
		disclosed := req.DisclosedClaims
		if len(disclosed) == 0 {
			disclosed = []string{"desk", "limit_usd"}
		}

		now := time.Now().UTC()
		iss := "https://idp.rawgo.local"
		aud := "https://api.rawgo.local"
		highACR := "urn:rawgo:acr:phr-fido2-pq"

		txEng, err := auth.NewCAEPStreamEngine(auth.CAEPStreamEngineConfig{
			Issuer:         iss,
			Audience:       []string{aud},
			SigningKeyPair: issuerKP,
			Now:            func() time.Time { return now },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		rxEng, err := auth.NewCAEPStreamEngine(auth.CAEPStreamEngineConfig{
			Issuer:   iss,
			Audience: []string{aud},
			Now:      func() time.Time { return now.Add(3 * time.Second) },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		devCompliantSET, err := auth.EmitCAEPEvent(txEng, auth.CAEPEventInput{
			EventType:      auth.CAEPEventTypeDeviceComplianceChange,
			Subject:        sub,
			SessionID:      sessID,
			CurrentStatus:  "compliant",
			PreviousStatus: "not-compliant",
			EventTimestamp: now.Add(time.Second),
			Deterministic:  true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if _, err := rxEng.IngestSignedCAEPEvent(devCompliantSET.SET, issuerKP.PublicKey()); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		ztCtx := auth.SessionZeroTrustContext{
			Issuer:                 iss,
			Subject:                sub,
			SessionID:              sessID,
			TokenIssuedAt:          now,
			TokenACR:               highACR,
			AuthTime:               now,
			RequiredACRValues:      []string{highACR},
			MaxAge:                 10 * time.Minute,
			RequireCompliantDevice: true,
			Now:                    now.Add(3 * time.Second),
		}
		prePosture, err := auth.EvaluateSessionZeroTrustPosture(rxEng, ztCtx)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}

		emittedSET, err := auth.EmitCAEPEvent(txEng, auth.CAEPEventInput{
			EventType:      auth.CAEPEventTypeAssuranceLevelChange,
			Subject:        sub,
			SessionID:      sessID,
			CurrentACR:     "urn:rawgo:acr:aal1",
			PreviousACR:    highACR,
			Reason:         "hardware_passkey_lock_timeout",
			EventTimestamp: now.Add(2 * time.Second),
			Deterministic:  true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if _, err := rxEng.IngestSignedCAEPEvent(emittedSET.SET, issuerKP.PublicKey()); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		postPosture, postErr := auth.EvaluateSessionZeroTrustPosture(rxEng, ztCtx)
		if postPosture == nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "nil postPosture"})
			return
		}
		caepEnforced := prePosture.Allowed && prePosture.DeviceCompliant &&
			postErr != nil && !postPosture.Allowed &&
			postPosture.DeniedByEvent == auth.CAEPEventTypeAssuranceLevelChange

		// Salted Merkle Post-Quantum Selective-Disclosure Credential (`vc+merkle-pq+jwt`).
		cred, err := auth.IssueSelectiveMerkleCredential(issuerKP, auth.SelectiveMerkleIssueOptions{
			CredentialID: "vc-pq-wave8-trader-01",
			Issuer:       iss,
			Subject:      sub,
			VCT:          "urn:rawgo:vc:sovereign-treasury-trader",
			Claims: map[string]any{
				"given_name":    "Ada Lovelace",
				"desk":          "FX-G10-SOVEREIGN",
				"limit_usd":     50_000_000,
				"tax_id_secret": "REDACTED-SENSITIVE-PII",
			},
			DecoyLeaves:   2,
			HolderKey:     holderKP.PublicKey(),
			IssuedAt:      now,
			TTL:           30 * time.Minute,
			Deterministic: true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		pres, err := auth.DeriveSelectiveMerklePresentation(cred, disclosed, auth.SelectivePresentationOptions{
			HolderKeyPair: holderKP,
			Audience:      aud,
			Nonce:         "mvc-wave8-merkle-nonce-01",
			IssuedAt:      now.Add(time.Second),
			Deterministic: true,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		verifiedPres, err := auth.VerifySelectiveMerklePresentation(pres, issuerKP.PublicKey(), auth.SelectiveVerifyOptions{
			ExpectedIssuer:       iss,
			ExpectedVCT:          "urn:rawgo:vc:sovereign-treasury-trader",
			ExpectedAudience:     aud,
			ExpectedNonce:        "mvc-wave8-merkle-nonce-01",
			RequireHolderBinding: true,
			RequiredClaims:       disclosed,
			Now:                  func() time.Time { return now.Add(2 * time.Second) },
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_, secretLeaked := verifiedPres.DisclosedClaims["tax_id_secret"]
		merkleOK := !secretLeaked && len(verifiedPres.DisclosedClaims) == len(disclosed) && verifiedPres.HolderJKT != ""

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                        true,
			"auth_version":              auth.Version,
			"caep_set_jti":              emittedSET.JWTID,
			"caep_event_type":           emittedSET.EventType,
			"caep_pre_allowed":          prePosture.Allowed,
			"caep_post_allowed":         postPosture.Allowed,
			"caep_denied_by_event":      postPosture.DeniedByEvent,
			"caep_www_authenticate":     postPosture.WWWAuthenticate,
			"caep_enforced":             caepEnforced,
			"merkle_root":               verifiedPres.MerkleRoot,
			"merkle_leaf_count":         verifiedPres.LeafCount,
			"merkle_holder_jkt":         verifiedPres.HolderJKT,
			"disclosed_claims":          verifiedPres.DisclosedClaims,
			"undisclosed_pii_protected": !secretLeaked,
			"all_certified":             caepEnforced && merkleOK,
		})
	}).Name("auth.caep_selective_merkle")

	// 3. Treasury Wave 8 Root Endpoint (`SA-CVA` + `SMA` + `mincostflow` multilateral netting + `camt.053.001.10`).
	app.Router.Post("/api/treasury/sacva-sma-camt053", func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.SACVASMAMinCostFlowCamt053Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := commercepack.EvaluateSACVASMAMinCostFlowAndCamt053Suite(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                            true,
			"version":                       ledger.Version,
			"mincostflow_version":           mincostflow.Version,
			"sacva_unhedged_capital_minor":  rep.SACVAUnhedgedCapitalMinor,
			"sacva_hedged_capital_minor":    rep.SACVAHedgedCapitalMinor,
			"sacva_hedged_rwa_minor":        rep.SACVAHedgedRWAMinor,
			"sacva_hedge_relief_verified":   rep.SACVAHedgeReliefVerified,
			"sma_business_indicator_bucket": rep.SMABusinessIndicatorBucket,
			"sma_orc_minor":                 rep.SMAORCMinor,
			"sma_op_risk_rwa_minor":         rep.SMAOpRiskRWAMinor,
			"netting_plan":                  rep.NettingPlan,
			"camt053_v10_xml_bytes":         rep.Camt053V10XMLBytes,
			"camt053_v10_reconciliation":    rep.Camt053V10Reconciliation,
			"all_certified":                 rep.AllCertified,
		})
	}).Name("treasury.sacva_sma_camt053")

	// 4. Wave 8 Domain-Pack Root Mirrors on `mvc.App`:
	app.Router.Post("/api/data/sqlite-v015-olap-fmindex-succinct", func(w http.ResponseWriter, r *http.Request) {
		rep, err := datapack.ProbeSQLiteV015OLAPFMIndexAndSuccinct(r.Context(), nil)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("data.wave8.sqlite_olap_fmindex_succinct")

	app.Router.Post("/api/ai/hopf-spectral-cdcl-grobner", func(w http.ResponseWriter, r *http.Request) {
		rep, err := aipack.VerifyHopfSpectralCDCLGrobnerAndLSP(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.wave8.hopf_spectral_cdcl_grobner")

	app.Router.Post("/api/protocol/raptor-disruptor-stm", func(w http.ResponseWriter, r *http.Request) {
		rep, err := protocolpack.ProbeRaptorDisruptorAndSTMSuite(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("protocol.wave8.raptor_disruptor_stm")

	app.Router.Post("/api/ops/vault-cedar-bdd-sbom-petri", func(w http.ResponseWriter, r *http.Request) {
		var req opspack.VaultCedarBDDSBOMPetriRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := opspack.VerifyVaultCedarBDDSBOMAndPetri(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ops.wave8.vault_cedar_bdd_sbom_petri")

	app.Router.Post("/api/quant/sacva-sma-mincostflow-camt053", func(w http.ResponseWriter, r *http.Request) {
		var req commercepack.SACVASMAMinCostFlowCamt053Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := commercepack.EvaluateSACVASMAMinCostFlowAndCamt053Suite(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("commerce.wave8.sacva_sma_mincostflow_camt053")

	app.Router.Post("/api/scicomp/amg-fmg-wenoz-euler", func(w http.ResponseWriter, r *http.Request) {
		rep, err := sciPack.RunAMGFMGAndWENOZEulerPipeline(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("scicomp.wave8.amg_fmg_wenoz_euler")

	return nil
}
