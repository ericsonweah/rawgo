package mvc

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

type pqHybridDevPair struct {
	pub  *auth.X25519MLKEM768PublicKey
	priv *auth.X25519MLKEM768PrivateKey
}

var (
	cachedDevPQHybridKeyPair = sync.OnceValues(func() (pqHybridDevPair, error) {
		pub, priv, err := auth.GenerateX25519MLKEM768KeyPair()
		return pqHybridDevPair{pub: pub, priv: priv}, err
	})
	cachedDevFallbackP256Key = sync.OnceValues(func() (*ecdsa.PrivateKey, error) {
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	})
)

func (app *App) configureIncrement10AndWave5Integration(_ []byte) error {
	// 1. RFC 9635 Grant Negotiation and Authorization Protocol (GNAP) server (zero background goroutines).
	gnapSrv, err := auth.NewGNAPServer(auth.GNAPServerConfig{
		AllowAutonomousGrants: true,
	})
	if err != nil {
		return err
	}
	app.GNAP = gnapSrv

	// 2. X25519MLKEM768 Post-Quantum Hybrid Key Pair + ES256 Confidential Token Signer.
	var pqPub *auth.X25519MLKEM768PublicKey
	var pqPriv *auth.X25519MLKEM768PrivateKey
	if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
		pqPub, pqPriv, err = auth.GenerateX25519MLKEM768KeyPair()
	} else {
		var kp pqHybridDevPair
		kp, err = cachedDevPQHybridKeyPair()
		pqPub, pqPriv = kp.pub, kp.priv
	}
	if err != nil {
		return err
	}
	app.PQHybridPubKey = pqPub
	app.PQHybridPrivKey = pqPriv

	sigKey := app.oauthCredSigKey
	if sigKey == nil {
		if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
			sigKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		} else {
			sigKey, err = cachedDevFallbackP256Key()
		}
		if err != nil {
			return err
		}
	}

	// Shared SciComp domain-pack instance (zero background goroutines; uses bounded CPUExecutionBudget).
	sciPack := scicomppack.New()

	// Mount RFC 9635 GNAP endpoints on app.Router.
	app.Router.Post("/gnap/tx", app.GNAP.ServeHTTP).Name("auth.gnap.tx")
	app.Router.Post("/gnap/continue/:id", app.GNAP.ServeHTTP).Name("auth.gnap.continue")
	app.Router.Post("/gnap/token/rotate", app.GNAP.ServeHTTP).Name("auth.gnap.rotate")
	app.Router.Post("/gnap/token/revoke", app.GNAP.ServeHTTP).Name("auth.gnap.revoke")
	app.Router.Post("/gnap/introspect", app.GNAP.ServeHTTP).Name("auth.gnap.introspect")

	// Interactive GNAP user approval endpoint (supports tx_id or user_code).
	app.Router.Post("/api/auth/gnap/approve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TxID           string             `json:"tx_id,omitempty"`
			UserCode       string             `json:"user_code,omitempty"`
			Subject        string             `json:"subject"`
			ApprovedAccess []auth.AccessRight `json:"approved_access,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var (
			approval *auth.GNAPInteractionApproval
			appErr   error
		)
		if strings.TrimSpace(req.UserCode) != "" {
			approval, appErr = app.GNAP.ApproveByUserCode(req.UserCode, req.Subject, req.ApprovedAccess)
		} else {
			approval, appErr = app.GNAP.ApproveInteraction(req.TxID, req.Subject, req.ApprovedAccess)
		}
		if appErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": appErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"approval": approval,
		})
	}).Name("auth.gnap.approve")

	// Post-Quantum Hybrid X25519MLKEM768 Public Key discovery endpoint.
	app.Router.Get("/api/auth/pqhybrid/public-key", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"suite":      auth.PQHybridSuiteX25519MLKEM768,
			"public_key": app.PQHybridPubKey.Clone(),
		})
	}).Name("auth.pqhybrid.public_key")

	// POST /api/auth/pqhybrid/seal-open: X25519MLKEM768 + HKDF-SHA256 + AES-256-GCM envelope seal/open.
	app.Router.Post("/api/auth/pqhybrid/seal-open", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Plaintext       string `json:"plaintext,omitempty"`
			AAD             string `json:"aad,omitempty"`
			CompactEnvelope string `json:"compact_envelope,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		aadBytes := []byte(req.AAD)

		if strings.TrimSpace(req.CompactEnvelope) != "" {
			env, err := auth.DecodeHybridPQEnvelopeCompact(req.CompactEnvelope)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			opened, err := auth.OpenHybridPQEnvelope(app.PQHybridPrivKey, env, aadBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"suite":            env.Suite,
				"kid":              env.KID,
				"compact_envelope": req.CompactEnvelope,
				"opened_plaintext": string(opened),
				"verified":         true,
			})
			return
		}

		ptBytes := []byte(req.Plaintext)
		env, err := auth.SealHybridPQEnvelope(app.PQHybridPubKey, ptBytes, aadBytes)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		compact, err := env.EncodeCompact()
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		decoded, err := auth.DecodeHybridPQEnvelopeCompact(compact)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		opened, err := auth.OpenHybridPQEnvelope(app.PQHybridPrivKey, decoded, aadBytes)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"suite":            env.Suite,
			"kid":              env.KID,
			"compact_envelope": compact,
			"opened_plaintext": string(opened),
			"verified":         bytes.Equal(opened, ptBytes),
		})
	}).Name("auth.pqhybrid.seal_open")

	// POST /api/auth/pqhybrid/token: Issue & Verify X25519MLKEM768 confidential JWS/GNAP tokens.
	app.Router.Post("/api/auth/pqhybrid/token", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CompactToken string             `json:"compact_token,omitempty"`
			Issuer       string             `json:"issuer,omitempty"`
			Subject      string             `json:"subject,omitempty"`
			Audience     string             `json:"audience,omitempty"`
			TokenID      string             `json:"token_id,omitempty"`
			TTLSeconds   int64              `json:"ttl_seconds,omitempty"`
			ClientKeyJKT string             `json:"client_key_jkt,omitempty"`
			Access       []auth.AccessRight `json:"access,omitempty"`
			ExtraClaims  map[string]any     `json:"extra_claims,omitempty"`
			AAD          string             `json:"aad,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		iss := strings.TrimSpace(req.Issuer)
		if iss == "" {
			iss = "https://auth.rawgo.local"
		}
		aud := strings.TrimSpace(req.Audience)
		if aud == "" {
			aud = "https://api.rawgo.local"
		}
		aadBytes := []byte(req.AAD)

		if strings.TrimSpace(req.CompactToken) != "" {
			verified, err := auth.VerifyPQHybridConfidentialToken(req.CompactToken, auth.PQHybridTokenVerifyOptions{
				ExpectedIssuer:   iss,
				ExpectedAudience: aud,
				VerifyKey:        &sigKey.PublicKey,
				RecipientPriv:    app.PQHybridPrivKey,
				AdditionalAAD:    aadBytes,
			})
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":            true,
				"compact_token": req.CompactToken,
				"verified":      verified,
			})
			return
		}

		sub := strings.TrimSpace(req.Subject)
		if sub == "" {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "subject is required"})
			return
		}
		var ttl time.Duration
		if req.TTLSeconds > 0 {
			ttl = time.Duration(req.TTLSeconds) * time.Second
		}
		compactTok, err := auth.IssuePQHybridConfidentialToken(auth.PQHybridTokenIssueOptions{
			Issuer:        iss,
			Subject:       sub,
			Audience:      aud,
			TokenID:       req.TokenID,
			TTL:           ttl,
			Access:        req.Access,
			ClientKeyJKT:  req.ClientKeyJKT,
			ExtraClaims:   req.ExtraClaims,
			Signer:        sigKey,
			SigningKeyID:  "mvc-pqhybrid-es256",
			RecipientPub:  app.PQHybridPubKey,
			AdditionalAAD: aadBytes,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		verified, err := auth.VerifyPQHybridConfidentialToken(compactTok, auth.PQHybridTokenVerifyOptions{
			ExpectedIssuer:   iss,
			ExpectedAudience: aud,
			VerifyKey:        &sigKey.PublicKey,
			RecipientPriv:    app.PQHybridPrivKey,
			AdditionalAAD:    aadBytes,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"compact_token": compactTok,
			"verified":      verified,
		})
	}).Name("auth.pqhybrid.token")

	// POST /api/treasury/frtb-sbm: Basel III MAR21 FRTB-SBM capital over exact 30-digit math/big
	// (supports both live FXTreasuryDesk evaluation and standalone FRTBSBMPortfolio payloads).
	app.Router.Post("/api/treasury/frtb-sbm", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var env struct {
			Desk           string                            `json:"desk,omitempty"`
			DeskEvaluation *ledger.DeskFRTBEvaluationRequest `json:"desk_evaluation,omitempty"`
			Portfolio      *ledger.FRTBSBMPortfolio          `json:"portfolio,omitempty"`
		}
		if err := json.Unmarshal(rawBody, &env); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}

		if strings.TrimSpace(env.Desk) != "" {
			desk, ok := app.Ledger.FXTreasuryDesk(env.Desk)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
			var evalReq ledger.DeskFRTBEvaluationRequest
			if env.DeskEvaluation != nil {
				evalReq = *env.DeskEvaluation
			}
			deskRes, err := desk.EvaluateDeskFRTBCapital(evalReq)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"mode":        "desk",
				"desk_result": deskRes,
				"result":      deskRes.Capital,
			})
			return
		}

		var port ledger.FRTBSBMPortfolio
		if env.Portfolio != nil {
			port = *env.Portfolio
		} else if err := json.Unmarshal(rawBody, &port); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := ledger.ComputeFRTBSBMCapital(port)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"mode":   "portfolio",
			"result": res,
		})
	}).Name("treasury.frtb_sbm")

	// POST & GET /api/treasury/pacs004-return: ISO 20022 pacs.004.001.09 Correspondent Payment Return & Compensation.
	app.Router.Post("/api/treasury/pacs004-return", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var wrapper struct {
			Desk       string                                    `json:"desk"`
			Return     *ledger.CorrespondentPaymentReturnRequest `json:"return,omitempty"`
			Pacs004XML string                                    `json:"pacs004_xml_text,omitempty"`
		}
		if err := json.Unmarshal(rawBody, &wrapper); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := app.Ledger.FXTreasuryDesk(wrapper.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		var retReq ledger.CorrespondentPaymentReturnRequest
		if wrapper.Return != nil {
			retReq = *wrapper.Return
		} else if err := json.Unmarshal(rawBody, &retReq); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if len(retReq.Pacs004XML) == 0 && strings.TrimSpace(wrapper.Pacs004XML) != "" {
			retReq.Pacs004XML = []byte(wrapper.Pacs004XML)
		}

		res, err := desk.ExecutePaymentReturnPacs004(retReq)
		if err != nil {
			status := http.StatusUnprocessableEntity
			switch {
			case errors.Is(err, ledger.ErrPaymentReturnTargetNotFound):
				status = http.StatusNotFound
			case errors.Is(err, ledger.ErrPaymentReturnConflict),
				errors.Is(err, ledger.ErrPaymentReturnExceedsPrincipal),
				errors.Is(err, ledger.ErrRecallStateConflict):
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"result":      res,
			"pacs004_xml": string(res.Pacs004XML),
			"snapshot":    desk.Snapshot(),
		})
	}).Name("treasury.pacs004_return.execute")

	app.Router.Get("/api/treasury/pacs004-return", func(w http.ResponseWriter, r *http.Request) {
		deskName := strings.TrimSpace(r.URL.Query().Get("desk"))
		desk, ok := app.Ledger.FXTreasuryDesk(deskName)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		returnID := strings.TrimSpace(r.URL.Query().Get("return_id"))
		if returnID != "" {
			rec, found := desk.GetPaymentReturnPacs004(returnID)
			if !found {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "pacs.004 return not found"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"result":      rec,
				"pacs004_xml": string(rec.Pacs004XML),
			})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"returns": desk.ListPaymentReturnsPacs004(),
		})
	}).Name("treasury.pacs004_return.list")

	// Domain-Pack Backed Wave 5 MVC Endpoints:
	// 1. AI Pack: Real-Cohesive HoTT + Probabilistic DEL + Combined UF+LRA & McCarthy Array SMT Guard.
	app.Router.Post("/api/ai/real-cohesive-pdel", func(w http.ResponseWriter, r *http.Request) {
		var req aipack.RealCohesivePDELUFLRARequest
		if r.Body != nil && r.Body != http.NoBody {
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := aipack.VerifyRealCohesivePDELAndUFLRAGuard(req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ai.real_cohesive_pdel")

	// 2. Commerce Pack: FRTB-SBM + 3D DEC Arbitrage Cube + Lyons RDE/rBergomi + Exact int64 Hold + ZKP Solvency.
	app.Router.Post("/api/quant/frtb-solvency-3d-rde", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			commercepack.FRTBSolvency3DRDERequest
			SeedMinor int64 `json:"seed_minor,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if payload.SeedMinor > 0 && strings.TrimSpace(payload.SourceAccountID) != "" && app.Ledger.Engine.Balance(payload.SourceAccountID) == 0 {
			if _, err := app.Ledger.Engine.Mint("seed-"+payload.TxID, payload.SourceAccountID, payload.SeedMinor); err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
		}
		res, err := commercepack.EvaluateFRTBSolvencyAnd3DRDEMargin(app.Ledger.Engine, payload.FRTBSolvency3DRDERequest)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}).Name("quant.frtb_solvency_3d_rde")

	// 3. SciComp Pack: 3D Hollow-Cavity Tetrahedral DEC (beta_2 == 1) + Lyons RDE + fBM & Rough Bergomi.
	app.Router.Post("/api/scicomp/dec3d-rde", func(w http.ResponseWriter, r *http.Request) {
		var req scicomppack.DEC3DRoughSDERequest
		if r.Body != nil && r.Body != http.NoBody {
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, err := sciPack.RunDEC3DRoughSDEPipeline(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}).Name("scicomp.dec3d_rde")

	// 4. Ops Pack: WebAssembly 1.0 Validator/Snapshot + WASI Sandbox Quotas/StateDigest + Raft v0.3.0 Joint-Consensus & ReadIndex.
	app.Router.Post("/api/ops/wasm-raft-guard", func(w http.ResponseWriter, r *http.Request) {
		var req opspack.WasmWASIRaftGuardRequest
		if r.Body != nil && r.Body != http.NoBody {
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, err := opspack.VerifyDeterministicWasmPluginAndRaftReadIndex(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ops.wasm_raft_guard")

	return nil
}
