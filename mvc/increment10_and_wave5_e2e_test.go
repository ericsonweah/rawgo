package mvc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestIncrement10AndWave5_FullEndToEndMVC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-v150-wave5-e2e")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "rawgo-v150-wave5-secret-32bytes!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Verify IntegratedPrimitives() manifest for all 13 Wave 5 / Increment 10 upgraded primitives.
	integrated := make(map[string]string)
	for _, p := range IntegratedPrimitives() {
		integrated[p.Name] = p.Version
	}
	expectedVersions := map[string]string{
		"sqlite":  "v0.17.1",
		"raft":    "v0.3.1",
		"auth":    "v0.16.1",
		"ledger":  "v0.14.0",
		"unified": "v0.12.1",
		"zkp":     "v0.2.1",
		"wasm":    "v0.2.1",
		"wasi":    "v0.2.0",
		"smt":     "v0.3.1",
		"gentzen": "v0.11.0",
		"kripke":  "v0.5.0",
		"fem":     "v0.3.0",
		"sde":     "v0.4.1",
		"deploy":  "v0.7.1",
	}
	for name, wantVer := range expectedVersions {
		if got := integrated[name]; got != wantVer {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got, wantVer)
		}
	}

	httpClient := srv.Client()
	doJSON := func(method, path string, payload any) (int, []byte) {
		t.Helper()
		var bodyReader io.Reader
		if payload != nil {
			raw, mErr := json.Marshal(payload)
			if mErr != nil {
				t.Fatalf("marshal %s %s: %v", method, path, mErr)
			}
			bodyReader = bytes.NewReader(raw)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, srv.URL+path, bodyReader)
		if rErr != nil {
			t.Fatalf("NewRequest %s %s: %v", method, path, rErr)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		requesttest.AddBearer(t, app.TokenSigner, req)
		resp, dErr := httpClient.Do(req)
		if dErr != nil {
			t.Fatalf("HTTP %s %s failed: %v", method, path, dErr)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 2. SQLite v0.12.0 Status + STRICT & WITHOUT ROWID STRICT + Covering Expression Index (0 table lookups) +
	//    PERCENTILE_CONT / PERCENTILE_DISC / MEDIAN / MODE + /usr/bin/sqlite3 PRAGMA integrity_check == "ok".
	t.Run("SQLiteV0120_Strict_ExpressionIndex_Percentiles", func(t *testing.T) {
		code, statusBytes := doJSON(http.MethodGet, "/_rawgo/sqlite/status", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /_rawgo/sqlite/status status=%d body=%s", code, string(statusBytes))
		}
		var statusMap map[string]any
		if err := json.Unmarshal(statusBytes, &statusMap); err != nil {
			t.Fatalf("unmarshal /_rawgo/sqlite/status: %v", err)
		}
		if statusMap["primitive_version"] != "v0.17.0" ||
			statusMap["expression_indexes_supported"] != true ||
			statusMap["strict_tables_supported"] != true ||
			statusMap["ordered_set_percentiles_supported"] != true {
			t.Fatalf("unexpected /_rawgo/sqlite/status flags: %+v", statusMap)
		}

		dbPath := filepath.Join(tmpDir, "wave5_v0120.sqlite")
		eng, err := sqlite.OpenEngine(dbPath)
		if err != nil {
			t.Fatalf("OpenEngine: %v", err)
		}
		defer func() { _ = eng.Close() }()

		if _, err := eng.Exec(ctx, `
			PRAGMA journal_mode = WAL;
			CREATE TABLE strict_orders (
				id INTEGER PRIMARY KEY,
				customer_email TEXT NOT NULL,
				latency_ms REAL NOT NULL,
				region TEXT NOT NULL
			) STRICT;
			CREATE TABLE strict_kv (
				k TEXT PRIMARY KEY,
				v INT NOT NULL
			) WITHOUT ROWID, STRICT;
			CREATE UNIQUE INDEX idx_orders_lower_email ON strict_orders((LOWER(customer_email)));
			INSERT INTO strict_orders (id, customer_email, latency_ms, region) VALUES
				(1, 'Ada@RawGo.IO',   12.0, 'us-east'),
				(2, 'Grace@RawGo.IO', 24.0, 'us-east'),
				(3, 'Linus@RawGo.IO', 36.0, 'eu-west'),
				(4, 'Ken@RawGo.IO',   48.0, 'us-east');
			INSERT INTO strict_kv (k, v) VALUES ('schema_epoch', 12);
		`); err != nil {
			t.Fatalf("SQLite v0.12.0 DDL/seed failed: %v", err)
		}

		// STRICT type enforcement must reject invalid text in INT/REAL columns.
		if _, sErr := eng.Exec(ctx, `INSERT INTO strict_kv (k, v) VALUES ('bad', 'not-an-int')`); !errors.Is(sErr, sqlite.ErrConstraint) {
			t.Fatalf("expected sqlite.ErrConstraint on WITHOUT ROWID, STRICT violation, got %v", sErr)
		}
		if _, sErr := eng.Exec(ctx, `INSERT INTO strict_orders (id, customer_email, latency_ms, region) VALUES (5, 'x@y.io', 'bad-real', 'us-east')`); !errors.Is(sErr, sqlite.ErrConstraint) {
			t.Fatalf("expected sqlite.ErrConstraint on STRICT REAL violation, got %v", sErr)
		}

		// Covering Expression Index lookup must perform 0 base-table B-tree lookups.
		qCov, err := eng.Query(ctx, `SELECT id, LOWER(customer_email) FROM strict_orders WHERE LOWER(customer_email) = ?`, "grace@rawgo.io")
		if err != nil {
			t.Fatalf("covering expression index query: %v", err)
		}
		if len(qCov.Rows) != 1 || qCov.Rows[0][0].Int64() != 2 || qCov.Rows[0][1].Text() != "grace@rawgo.io" {
			t.Fatalf("unexpected covering expression index result: %+v", qCov.Rows)
		}
		if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
			t.Fatalf("expected 0 table lookups on covering expression index, got %d", lookups)
		}

		// Ordered-set aggregates: PERCENTILE_CONT, PERCENTILE_DISC, MEDIAN, MODE.
		qAgg, err := eng.Query(ctx, `
			SELECT
				PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY latency_ms ASC),
				PERCENTILE_DISC(0.5) WITHIN GROUP (ORDER BY latency_ms ASC),
				MEDIAN(latency_ms),
				MODE() WITHIN GROUP (ORDER BY region ASC)
			FROM strict_orders
		`)
		if err != nil {
			t.Fatalf("ordered-set aggregate query: %v", err)
		}
		if len(qAgg.Rows) != 1 {
			t.Fatalf("expected 1 aggregate row, got %d", len(qAgg.Rows))
		}
		pCont := qAgg.Rows[0][0].Float64()
		pDisc := qAgg.Rows[0][1].Float64()
		med := qAgg.Rows[0][2].Float64()
		modeReg := qAgg.Rows[0][3].Text()
		if math.Abs(pCont-30.0) > 1e-9 || math.Abs(pDisc-24.0) > 1e-9 || math.Abs(med-30.0) > 1e-9 || modeReg != "us-east" {
			t.Fatalf("unexpected ordered-set values: pCont=%v pDisc=%v median=%v mode=%q", pCont, pDisc, med, modeReg)
		}

		if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Fatalf("wal_checkpoint: %v", err)
		}
		_ = eng.Close()

		if sqliteBin, bErr := exec.LookPath("sqlite3"); bErr == nil {
			out, cErr := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
			if cErr != nil || strings.TrimSpace(string(out)) != "ok" {
				t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%q", cErr, string(out))
			}
		}
	})

	// 3. Auth v0.11.0: RFC 9635 GNAP Grant Lifecycle + X25519MLKEM768 Hybrid PQ Seal/Open & Confidential Tokens.
	t.Run("AuthV0110_GNAP_And_X25519MLKEM768_MVC", func(t *testing.T) {
		clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("ecdsa.GenerateKey: %v", err)
		}
		pubJWK, clientJKT, err := auth.PublicJWKFromPublicKey(&clientKey.PublicKey, "gnap-e2e-es256")
		if err != nil {
			t.Fatalf("PublicJWKFromPublicKey: %v", err)
		}

		gnapPostJWS := func(fullURL string, bodyObj any, boundToken string, jwsTyp string) (int, []byte) {
			t.Helper()
			var rawBody []byte
			if bodyObj != nil {
				var mErr error
				rawBody, mErr = json.Marshal(bodyObj)
				if mErr != nil {
					t.Fatalf("marshal GNAP body: %v", mErr)
				}
			}
			detJWS, jErr := auth.CreateGNAPDetachedJWS(auth.GNAPDetachedJWSOptions{
				PrivateKey:  clientKey,
				KID:         "gnap-e2e-es256",
				JWK:         pubJWK,
				Typ:         jwsTyp,
				Method:      http.MethodPost,
				URI:         fullURL,
				Body:        rawBody,
				AccessToken: boundToken,
			})
			if jErr != nil {
				t.Fatalf("CreateGNAPDetachedJWS: %v", jErr)
			}
			var rdr io.Reader
			if len(rawBody) > 0 {
				rdr = bytes.NewReader(rawBody)
			}
			req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, rdr)
			if rErr != nil {
				t.Fatalf("NewRequest: %v", rErr)
			}
			if len(rawBody) > 0 {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Detached-JWS", detJWS)
			if boundToken != "" {
				req.Header.Set("Authorization", "GNAP "+boundToken)
			}
			resp, dErr := httpClient.Do(req)
			if dErr != nil {
				t.Fatalf("GNAP POST %s: %v", fullURL, dErr)
			}
			defer resp.Body.Close()
			respBytes, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, respBytes
		}

		clientNonce := "cli_nonce_wave5_12345678"
		txURL := srv.URL + "/gnap/tx"
		txCode, txRespBytes := gnapPostJWS(txURL, map[string]any{
			"access_token": map[string]any{
				"access": []auth.AccessRight{
					{Type: "treasury-settlement", Actions: []string{"read", "execute"}, Locations: []string{srv.URL + "/api/treasury"}},
				},
			},
			"client": map[string]any{
				"key": map[string]any{
					"proof": auth.GNAPProofDetachedJWS,
					"jwk":   pubJWK,
				},
			},
			"interact": map[string]any{
				"start": []string{"redirect", "user_code"},
				"finish": map[string]any{
					"method": "redirect",
					"uri":    "https://app.rawgo.example/gnap/cb",
					"nonce":  clientNonce,
				},
			},
		}, "", "")
		if txCode != http.StatusOK {
			t.Fatalf("POST /gnap/tx status=%d body=%s", txCode, string(txRespBytes))
		}
		var txResp auth.GNAPTxResponse
		if err := json.Unmarshal(txRespBytes, &txResp); err != nil {
			t.Fatalf("unmarshal GNAPTxResponse: %v", err)
		}
		if txResp.Continue == nil || txResp.Interact == nil || txResp.Interact.UserCode == "" {
			t.Fatalf("expected interactive GNAP response, got %+v", txResp)
		}
		initialContinueTok := txResp.Continue.AccessToken.Value

		// Approve interactive grant via POST /api/auth/gnap/approve and verify RFC 9635 §4.2.3 hash.
		appCode, appBytes := doJSON(http.MethodPost, "/api/auth/gnap/approve", map[string]any{
			"user_code": txResp.Interact.UserCode,
			"subject":   "treasurer-alice",
		})
		if appCode != http.StatusOK {
			t.Fatalf("POST /api/auth/gnap/approve status=%d body=%s", appCode, string(appBytes))
		}
		var appOut struct {
			OK       bool                         `json:"ok"`
			Approval auth.GNAPInteractionApproval `json:"approval"`
		}
		if err := json.Unmarshal(appBytes, &appOut); err != nil {
			t.Fatalf("unmarshal GNAP approval: %v", err)
		}
		expectedHash, err := auth.ComputeGNAPInteractHash(clientNonce, txResp.Interact.Finish, appOut.Approval.InteractRef, txURL)
		if err != nil || expectedHash != appOut.Approval.Hash {
			t.Fatalf("GNAP interaction hash mismatch: got=%q want=%q err=%v", appOut.Approval.Hash, expectedHash, err)
		}

		// Finalize continuation on /gnap/continue/:id.
		contCode, contBytes := gnapPostJWS(txResp.Continue.URI, auth.GNAPContinueRequest{
			InteractRef: appOut.Approval.InteractRef,
			Hash:        appOut.Approval.Hash,
		}, initialContinueTok, "")
		if contCode != http.StatusOK {
			t.Fatalf("POST %s status=%d body=%s", txResp.Continue.URI, contCode, string(contBytes))
		}
		var finalGrant auth.GNAPTxResponse
		if err := json.Unmarshal(contBytes, &finalGrant); err != nil {
			t.Fatalf("unmarshal final GNAP grant: %v", err)
		}
		if finalGrant.AccessToken == nil || finalGrant.AccessToken.Value == "" {
			t.Fatalf("expected bound GNAP access_token, got %+v", finalGrant)
		}
		tok1 := finalGrant.AccessToken.Value

		// Rotate token on /gnap/token/rotate, introspect on /gnap/introspect, then revoke on /gnap/token/revoke.
		rotCode, rotBytes := gnapPostJWS(srv.URL+"/gnap/token/rotate", nil, tok1, auth.GNAPBindingRotationJWSType)
		if rotCode != http.StatusOK {
			t.Fatalf("POST /gnap/token/rotate status=%d body=%s", rotCode, string(rotBytes))
		}
		var rotResp struct {
			AccessToken auth.GNAPIssuedAccessToken `json:"access_token"`
		}
		if err := json.Unmarshal(rotBytes, &rotResp); err != nil || rotResp.AccessToken.Value == "" {
			t.Fatalf("unexpected rotate response: %s (%v)", string(rotBytes), err)
		}
		tok2 := rotResp.AccessToken.Value

		introCode, introBytes := gnapPostJWS(srv.URL+"/gnap/introspect", auth.GNAPIntrospectRequest{
			AccessToken: tok2,
		}, "", "")
		if introCode != http.StatusOK {
			t.Fatalf("POST /gnap/introspect status=%d body=%s", introCode, string(introBytes))
		}
		var introResp auth.GNAPIntrospectResponse
		_ = json.Unmarshal(introBytes, &introResp)
		if !introResp.Active || introResp.Subject != "treasurer-alice" || introResp.KeyJKT != clientJKT {
			t.Fatalf("unexpected GNAP introspect response: %+v", introResp)
		}

		revCode, _ := gnapPostJWS(srv.URL+"/gnap/token/revoke", nil, tok2, "")
		if revCode != http.StatusNoContent && revCode != http.StatusOK {
			t.Fatalf("POST /gnap/token/revoke status=%d", revCode)
		}

		// X25519MLKEM768 Hybrid PQ Seal/Open + tamper detection.
		sealCode, sealBytes := doJSON(http.MethodPost, "/api/auth/pqhybrid/seal-open", map[string]any{
			"plaintext": "top-secret-swift-uetr-payload",
			"aad":       "ctx=treasury-v1",
		})
		if sealCode != http.StatusOK {
			t.Fatalf("POST /api/auth/pqhybrid/seal-open status=%d body=%s", sealCode, string(sealBytes))
		}
		var sealOut struct {
			OK              bool   `json:"ok"`
			Suite           string `json:"suite"`
			CompactEnvelope string `json:"compact_envelope"`
			OpenedPlaintext string `json:"opened_plaintext"`
			Verified        bool   `json:"verified"`
		}
		if err := json.Unmarshal(sealBytes, &sealOut); err != nil {
			t.Fatalf("unmarshal pqhybrid seal-open: %v", err)
		}
		if !sealOut.OK || !sealOut.Verified || sealOut.Suite != auth.PQHybridSuiteX25519MLKEM768 || sealOut.OpenedPlaintext != "top-secret-swift-uetr-payload" {
			t.Fatalf("unexpected pqhybrid seal-open output: %+v", sealOut)
		}
		// Wrong AAD must fail with 401.
		badAADCode, _ := doJSON(http.MethodPost, "/api/auth/pqhybrid/seal-open", map[string]any{
			"compact_envelope": sealOut.CompactEnvelope,
			"aad":              "ctx=wrong-aad",
		})
		if badAADCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on tampered AAD for pqhybrid envelope, got %d", badAADCode)
		}

		// X25519MLKEM768 Confidential Token Issue & Verify.
		tokCode, tokBytes := doJSON(http.MethodPost, "/api/auth/pqhybrid/token", map[string]any{
			"issuer":         srv.URL,
			"subject":        "treasurer-alice",
			"audience":       srv.URL + "/api/treasury",
			"client_key_jkt": clientJKT,
			"aad":            "tenant=prime-brokerage",
			"access": []auth.AccessRight{
				{Type: "frtb-capital", Actions: []string{"evaluate"}},
			},
		})
		if tokCode != http.StatusOK {
			t.Fatalf("POST /api/auth/pqhybrid/token status=%d body=%s", tokCode, string(tokBytes))
		}
		var pqTokOut struct {
			OK           bool                        `json:"ok"`
			CompactToken string                      `json:"compact_token"`
			Verified     *auth.VerifiedPQHybridToken `json:"verified"`
		}
		if err := json.Unmarshal(tokBytes, &pqTokOut); err != nil {
			t.Fatalf("unmarshal pqhybrid token: %v", err)
		}
		if !pqTokOut.OK || !strings.HasPrefix(pqTokOut.CompactToken, "pqh1.") || pqTokOut.Verified == nil || pqTokOut.Verified.Subject != "treasurer-alice" {
			t.Fatalf("unexpected pqhybrid confidential token output: %+v", pqTokOut)
		}
		wrongAudCode, _ := doJSON(http.MethodPost, "/api/auth/pqhybrid/token", map[string]any{
			"compact_token": pqTokOut.CompactToken,
			"issuer":        srv.URL,
			"audience":      "https://evil.example",
			"aad":           "tenant=prime-brokerage",
		})
		if wrongAudCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on wrong audience for pqhybrid token, got %d", wrongAudCode)
		}
	})

	// 4. Ledger v0.9.0: POST /api/treasury/frtb-sbm (Portfolio & Live FXTreasuryDesk) +
	//    POST & GET /api/treasury/pacs004-return (ISO 20022 pacs.004.001.09 return & compensation).
	t.Run("LedgerV090_FRTBSBM_And_Pacs004Return_MVC", func(t *testing.T) {
		t0 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
		desk, err := app.Ledger.RegisterFXTreasuryDesk("wave5-desk", ledger.FXTreasuryConfig{
			DeskID:              "WAVE5-NY-DESK",
			ReportingCurrency:   "USD",
			SupportedCurrencies: []string{"USD", "EUR", "GBP"},
			InstitutionBIC:      "RAWGUS33XXX",
			InstitutionName:     "RawGo Global Markets NY",
		})
		if err != nil {
			t.Fatalf("RegisterFXTreasuryDesk: %v", err)
		}
		if err := desk.FundNostro("USD", 20_000_000_00, "SEED-USD", t0); err != nil {
			t.Fatalf("FundNostro(USD): %v", err)
		}
		if err := desk.FundNostro("EUR", 10_000_000_00, "SEED-EUR", t0); err != nil {
			t.Fatalf("FundNostro(EUR): %v", err)
		}

		// Execute a PvP FX settlement to create a live EUR position on the desk, then evaluate FRTB-SBM over HTTP.
		quote, err := desk.CreateQuote(ledger.FXQuote{
			QuoteID:       "Q-WAVE5-EURUSD",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			MidScaled:     1_08000000,
			SpreadBps:     0,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(10 * time.Minute),
		})
		if err != nil {
			t.Fatalf("IssueQuote: %v", err)
		}
		if _, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
			SettlementID:    "PVP-WAVE5-01",
			UETR:            ledger.DeterministicUETR("pvp-wave5-01"),
			QuoteID:         quote.QuoteID,
			SellCurrency:    "USD",
			BuyCurrency:     "EUR",
			SellAmountMinor: 5_400_000_00,
			CounterpartyBIC: "DEUTDEFFXXX",
			SettledAt:       t0.Add(time.Minute),
		}); err != nil {
			t.Fatalf("ExecutePvPSettlement: %v", err)
		}

		frtbCode, frtbBytes := doJSON(http.MethodPost, "/api/treasury/frtb-sbm", map[string]any{
			"desk": "wave5-desk",
			"desk_evaluation": ledger.DeskFRTBEvaluationRequest{
				PortfolioID:      "WAVE5-LIVE-DESK-BOOK",
				RatesToReporting: map[string]int64{"EUR": 1_10000000, "GBP": 1_25000000},
				AdditionalSensitivities: []ledger.FRTBSensitivity{
					{
						InstrumentID:          "EUR-OIS-5Y",
						RiskClass:             ledger.FRTBRiskClassGIRR,
						RiskMeasure:           ledger.FRTBMeasureDelta,
						Bucket:                "EUR",
						Curve:                 "OIS",
						Tenor:                 "5Y",
						PerBpSensitivityMinor: 3_000_00,
					},
					{
						InstrumentID:          "CSR-IG-FIN-5Y",
						RiskClass:             ledger.FRTBRiskClassCSR,
						RiskMeasure:           ledger.FRTBMeasureDelta,
						Bucket:                "IG_FIN",
						RiskFactor:            "DEUTDEFF",
						Curve:                 "CDS",
						Tenor:                 "5Y",
						PerBpSensitivityMinor: 1_000_00,
					},
				},
			},
		})
		if frtbCode != http.StatusOK {
			t.Fatalf("POST /api/treasury/frtb-sbm status=%d body=%s", frtbCode, string(frtbBytes))
		}
		var frtbOut struct {
			OK         bool                            `json:"ok"`
			Mode       string                          `json:"mode"`
			DeskResult ledger.DeskFRTBEvaluationResult `json:"desk_result"`
			Result     ledger.FRTBSBMCapitalResult     `json:"result"`
		}
		if err := json.Unmarshal(frtbBytes, &frtbOut); err != nil {
			t.Fatalf("unmarshal /api/treasury/frtb-sbm: %v", err)
		}
		if !frtbOut.OK || frtbOut.Mode != "desk" || frtbOut.Result.TotalCapitalMinor <= 0 || frtbOut.Result.PrecisionDigits != 30 {
			t.Fatalf("unexpected /api/treasury/frtb-sbm result: %+v", frtbOut)
		}

		// Settle an outbound pacs.009 correspondent EUR wire, then execute pacs.004 return over HTTP.
		wire, err := desk.SettleCorrespondentPacs009(ledger.CorrespondentWireRequest{
			SettlementID:     "WIRE-WAVE5-EUR-01",
			UETR:             ledger.DeterministicUETR("wire-wave5-eur-01"),
			Direction:        "OUTBOUND",
			Currency:         "EUR",
			AmountMinor:      1_000_000_00,
			CounterpartyBIC:  "DEUTDEFFXXX",
			ClearingSystem:   "TGT",
			SettlementMethod: "CLRG",
			SettledAt:        t0.Add(2 * time.Minute),
		})
		if err != nil {
			t.Fatalf("SettleCorrespondentPacs009: %v", err)
		}

		retPayload := map[string]any{
			"desk": "wave5-desk",
			"return": ledger.CorrespondentPaymentReturnRequest{
				ReturnID:             "RTR-WAVE5-EUR-01",
				OriginalSettlementID: wire.SettlementID,
				ReturnedAmountMinor:  999_975_00,
				ReturnChargeMinor:    25_00,
				ChargeBearer:         "SLEV",
				ReturnReasonCode:     ledger.ReasonClosedAccount,
				SettlementMethod:     "CLRG",
				ClearingSystem:       "TGT",
				ReturnedAt:           t0.Add(10 * time.Minute),
			},
		}
		retCode, retBytes := doJSON(http.MethodPost, "/api/treasury/pacs004-return", retPayload)
		if retCode != http.StatusOK {
			t.Fatalf("POST /api/treasury/pacs004-return status=%d body=%s", retCode, string(retBytes))
		}
		var retOut struct {
			OK         bool                                    `json:"ok"`
			Result     ledger.CorrespondentPaymentReturnResult `json:"result"`
			Pacs004XML string                                  `json:"pacs004_xml"`
		}
		if err := json.Unmarshal(retBytes, &retOut); err != nil {
			t.Fatalf("unmarshal pacs004-return: %v", err)
		}
		if !retOut.OK || !retOut.Result.TrialBalanceOK || retOut.Result.RemainingReturnableMinor != 0 || retOut.Result.IdempotentReplay {
			t.Fatalf("unexpected pacs004-return output: %+v", retOut.Result)
		}
		if _, err := ledger.ParseISO20022Pacs004([]byte(retOut.Pacs004XML)); err != nil {
			t.Fatalf("ParseISO20022Pacs004 failed on emitted XML: %v", err)
		}

		// Idempotent replay must return IdempotentReplay == true without double-crediting.
		repCode, repBytes := doJSON(http.MethodPost, "/api/treasury/pacs004-return", retPayload)
		if repCode != http.StatusOK {
			t.Fatalf("replay POST /api/treasury/pacs004-return status=%d body=%s", repCode, string(repBytes))
		}
		var repOut struct {
			Result ledger.CorrespondentPaymentReturnResult `json:"result"`
		}
		_ = json.Unmarshal(repBytes, &repOut)
		if !repOut.Result.IdempotentReplay {
			t.Fatalf("expected IdempotentReplay=true on retry, got %+v", repOut.Result)
		}

		getCode, getBytes := doJSON(http.MethodGet, "/api/treasury/pacs004-return?desk=wave5-desk&return_id=RTR-WAVE5-EUR-01", nil)
		if getCode != http.StatusOK || !strings.Contains(string(getBytes), "RTR-WAVE5-EUR-01") {
			t.Fatalf("GET /api/treasury/pacs004-return status=%d body=%s", getCode, string(getBytes))
		}
	})

	// 5. Domain-Pack Backed Wave 5 MVC Endpoints (AI, Commerce/Quant, SciComp, Ops).
	t.Run("Wave5_DomainPack_Endpoints_MVC", func(t *testing.T) {
		// 5a. POST /api/ai/real-cohesive-pdel
		aiCode, aiBytes := doJSON(http.MethodPost, "/api/ai/real-cohesive-pdel", aipack.RealCohesivePDELUFLRARequest{
			ProposedSpendMinor: 3500,
			BudgetCapMinor:     10000,
			DepositMinor:       2500,
		})
		if aiCode != http.StatusOK {
			t.Fatalf("POST /api/ai/real-cohesive-pdel status=%d body=%s", aiCode, string(aiBytes))
		}
		var aiRep aipack.RealCohesivePDELUFLRAReport
		if err := json.Unmarshal(aiBytes, &aiRep); err != nil {
			t.Fatalf("unmarshal aiRep: %v", err)
		}
		if !aiRep.AllChecksPassed || !aiRep.UFLRAUnsatNelsonOppenVerified || !aiRep.ArrayUFLRASatVerified || !aiRep.ArrayUFLRAUnsatVerified {
			t.Fatalf("unexpected AI pack report: %+v", aiRep)
		}

		// 5b. POST /api/quant/frtb-solvency-3d-rde
		seedMinor := int64(25_000_000)
		qCode, qBytes := doJSON(http.MethodPost, "/api/quant/frtb-solvency-3d-rde", map[string]any{
			"tx_id":                     "wave5-quant-frtb-zkp-01",
			"idempotency_key":           "wave5-quant-frtb-zkp-01",
			"currency":                  "USD",
			"source_account_id":         "acct_wave5_quant_cash",
			"portfolio_notional_minor":  5_000_000,
			"seed_minor":                seedMinor,
			"customer_liabilities":      []int64{4_000_000, 6_000_000},
			"min_solvency_buffer_minor": 1_000_000,
		})
		if qCode != http.StatusOK {
			t.Fatalf("POST /api/quant/frtb-solvency-3d-rde status=%d body=%s", qCode, string(qBytes))
		}
		var qRes commercepack.FRTBSolvency3DRDEResult
		if err := json.Unmarshal(qBytes, &qRes); err != nil {
			t.Fatalf("unmarshal FRTBSolvency3DRDEResult: %v", err)
		}
		if !qRes.ZKPSolvencyVerified || qRes.ZKPLiabilityInclusionsVerified != 2 ||
			!qRes.RDEPureLevyAreaCertified || !qRes.Arbitrage3DHodgeCertified ||
			qRes.PostHoldSourceBalance+qRes.PostHoldMarginBalance != seedMinor {
			t.Fatalf("unexpected quant FRTB/3D/RDE/ZKP result: %+v", qRes)
		}

		// 5c. POST /api/scicomp/dec3d-rde
		scCode, scBytes := doJSON(http.MethodPost, "/api/scicomp/dec3d-rde", scicomppack.DEC3DRoughSDERequest{
			ShellSubdivisions: 3,
			Hurst:             0.14,
			FBMSteps:          32,
			FBMPaths:          512,
			BergomiSteps:      20,
			BergomiPairs:      256,
		})
		if scCode != http.StatusOK {
			t.Fatalf("POST /api/scicomp/dec3d-rde status=%d body=%s", scCode, string(scBytes))
		}
		var scRes scicomppack.DEC3DRoughSDEResult
		if err := json.Unmarshal(scBytes, &scRes); err != nil {
			t.Fatalf("unmarshal DEC3DRoughSDEResult: %v", err)
		}
		if !scRes.AllCertified || scRes.Betti2 != 1 || !scRes.Hodge2FormCertified || !scRes.RDEPureLevyArea.Certified {
			t.Fatalf("unexpected scicomp DEC3D/RDE result: %+v", scRes)
		}

		// 5d. POST /api/ops/wasm-raft-guard
		opsCode, opsBytes := doJSON(http.MethodPost, "/api/ops/wasm-raft-guard", opspack.WasmWASIRaftGuardRequest{
			PluginInput: 21,
			EpochValue:  "mvc-e2e-raft-v030",
		})
		if opsCode != http.StatusOK {
			t.Fatalf("POST /api/ops/wasm-raft-guard status=%d body=%s", opsCode, string(opsBytes))
		}
		var opsRep opspack.WasmWASIRaftGuardReport
		if err := json.Unmarshal(opsBytes, &opsRep); err != nil {
			t.Fatalf("unmarshal WasmWASIRaftGuardReport: %v", err)
		}
		if !opsRep.AllVerified || len(opsRep.RaftVotingMembers) != 4 || !opsRep.RaftZeroWALWritesOnRead || opsRep.RaftReadIndexRounds < 1 {
			t.Fatalf("unexpected ops Wasm/WASI/Raft report: %+v", opsRep)
		}
	})

	// 6. Unified v0.11.0: NewResilientOutboundTransport tail-latency hedging + AdaptiveCircuitBreaker Open -> Half-Open -> Closed recovery.
	t.Run("UnifiedV0110_ResilientOutboundTransport_HedgingAndCircuitBreaker", func(t *testing.T) {
		var mode atomic.Int32 // 0 = slow primary + fast hedge, 1 = 503 outage, 2 = healthy fast
		var callSeq atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load() {
			case 0:
				if callSeq.Add(1) == 1 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(180 * time.Millisecond):
					}
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("hedged-ok"))
			case 1:
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("upstream-503"))
			default:
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("recovered-ok"))
			}
		}))
		defer upstream.Close()

		hrt, cb := rawunified.NewResilientOutboundTransport(
			upstream.Client().Transport,
			rawunified.HedgeConfig{
				HedgeDelay:         15 * time.Millisecond,
				MaxHedgeRatio:      1.0,
				MaxBurstHedges:     4,
				InitialHedgeTokens: 2,
			},
			rawunified.CircuitBreakerConfig{
				WindowSize:               4,
				MinSamples:               4,
				FailureRatioThreshold:    0.50,
				OpenCooldown:             35 * time.Millisecond,
				HalfOpenMaxProbes:        1,
				HalfOpenSuccessThreshold: 1,
			},
			nil,
		)
		resClient := &http.Client{Transport: hrt}

		// Step A: Tail-latency hedge beats slow primary without tripping circuit breaker.
		req1, _ := http.NewRequestWithContext(ctx, http.MethodGet, upstream.URL+"/quote", nil)
		resp1, err := resClient.Do(req1)
		if err != nil {
			t.Fatalf("hedged GET failed: %v", err)
		}
		body1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		if resp1.StatusCode != http.StatusOK || string(body1) != "hedged-ok" {
			t.Fatalf("unexpected hedged response: %d %q", resp1.StatusCode, string(body1))
		}
		if st := hrt.Stats(); st.HedgesLaunched < 1 || st.HedgeWins < 1 {
			t.Fatalf("expected HedgeWins >= 1, got %+v", st)
		}
		if snap := cb.Snapshot(); snap.State != rawunified.CircuitClosed {
			t.Fatalf("expected breaker CLOSED after hedged loser cancel, got %+v", snap)
		}

		// Step B: Force upstream 503 outage -> breaker trips OPEN and fast-fails with ErrCircuitOpen.
		mode.Store(1)
		for i := 0; i < 4; i++ {
			r, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL+"/mutate", strings.NewReader(`{}`))
			resp, rErr := resClient.Do(r)
			if rErr == nil && resp != nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}
		if snap := cb.Snapshot(); snap.State != rawunified.CircuitOpen {
			t.Fatalf("expected breaker OPEN after 503 burst, got %+v", snap)
		}
		fastFailReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL+"/mutate", strings.NewReader(`{}`))
		if _, ffErr := resClient.Do(fastFailReq); !errors.Is(ffErr, rawunified.ErrCircuitOpen) {
			t.Fatalf("expected ErrCircuitOpen while OPEN, got %v", ffErr)
		}

		// Step C: Wait for OpenCooldown -> healthy probe transitions HALF_OPEN -> CLOSED!
		mode.Store(2)
		time.Sleep(45 * time.Millisecond)
		probeReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, upstream.URL+"/health", nil)
		probeResp, pErr := resClient.Do(probeReq)
		if pErr != nil {
			t.Fatalf("half-open recovery probe failed: %v", pErr)
		}
		probeBody, _ := io.ReadAll(probeResp.Body)
		_ = probeResp.Body.Close()
		if probeResp.StatusCode != http.StatusOK || string(probeBody) != "recovered-ok" {
			t.Fatalf("unexpected recovery probe response: %d %q", probeResp.StatusCode, string(probeBody))
		}
		finalSnap := cb.Snapshot()
		if finalSnap.State != rawunified.CircuitClosed || finalSnap.TransitionsToHalf < 1 || finalSnap.TransitionsToClosed < 1 {
			t.Fatalf("expected HALF_OPEN -> CLOSED recovery, got %+v", finalSnap)
		}
	})

	// 7. Frontend @rawgo/frontend@1.10.0: execute ../frontend/tools/test-gnap-pqhybrid.mjs & verify RAWGO_FRONTEND_VERSION === '1.10.0'.
	t.Run("FrontendV1100_GNAP_And_PQHybrid_NodeSuite", func(t *testing.T) {
		nodeBin, nErr := exec.LookPath("node")
		if os.Getenv("RAWGO_SKIP_NODE") == "1" || nErr != nil {
			t.Skip("node binary unavailable or RAWGO_SKIP_NODE=1")
		}
		toolScript, err := filepath.Abs(filepath.Join("..", "frontend", "tools", "test-gnap-pqhybrid.mjs"))
		if err != nil {
			t.Fatalf("resolve test-gnap-pqhybrid.mjs: %v", err)
		}
		out, err := exec.CommandContext(ctx, nodeBin, toolScript).CombinedOutput()
		if err != nil {
			t.Fatalf("node %s failed: %v\n%s", toolScript, err, string(out))
		}

		feIndex, err := filepath.Abs(filepath.Join("..", "frontend", "index.js"))
		if err != nil {
			t.Fatalf("resolve frontend/index.js: %v", err)
		}
		verCheck := fmt.Sprintf("import assert from 'node:assert/strict'; import { RAWGO_FRONTEND_VERSION } from %q; assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0');", feIndex)
		verOut, err := exec.CommandContext(ctx, nodeBin, "--input-type=module", "-e", verCheck).CombinedOutput()
		if err != nil {
			t.Fatalf("RAWGO_FRONTEND_VERSION check failed: %v\n%s", err, string(verOut))
		}
	})
}
