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
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

func TestIncrement7WorkflowA_SQLiteV090MergeBloomJSONBAndIncrementalVacuum(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment7-sqlite-v090")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment7-sqlite-v090-secret-key-32b!")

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

	// 1. Verify IntegratedPrimitives() and /_rawgo/sqlite/status report v0.9.0 capability flags.
	integrated := make(map[string]string)
	for _, p := range IntegratedPrimitives() {
		integrated[p.Name] = p.Version
	}
	if integrated["sqlite"] != "v0.17.1" || sqlite.Version == "" ||
		integrated["auth"] != "v0.16.1" ||
		integrated["ledger"] != "v0.14.0" ||
		integrated["unified"] != "v0.12.1" || rawunified.Version == "" ||
		integrated["deploy"] != "v0.7.1" || deploy.Version == "" {
		t.Fatalf("unexpected IntegratedPrimitives versions: sqlite=%s auth=%s ledger=%s unified=%s deploy=%s",
			integrated["sqlite"], integrated["auth"], integrated["ledger"], integrated["unified"], integrated["deploy"])
	}

	statusRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, statusRec, httptest.NewRequest(http.MethodGet, "/_rawgo/sqlite/status", nil))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/sqlite/status code=%d body=%s", statusRec.Code, statusRec.Body.String())
	}
	var statusBody map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("unmarshal /_rawgo/sqlite/status: %v", err)
	}
	if statusBody["primitive_version"] != sqlite.Version ||
		statusBody["merge_join_supported"] != true ||
		statusBody["bloom_semi_anti_join_supported"] != true ||
		statusBody["incremental_vacuum_supported"] != true ||
		statusBody["page_checksums_supported"] != true ||
		statusBody["jsonb_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %+v", statusBody)
	}

	// 2. Open database with PRAGMA auto_vacuum = INCREMENTAL BEFORE creating tables so pointer-map page 2 is active.
	dbPath := filepath.Join(tmpDir, "v090_mvc_check.sqlite")
	db, err := app.SQLite.Open(dbPath)
	if err != nil {
		t.Fatalf("app.SQLite.Open: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		PRAGMA auto_vacuum = INCREMENTAL;
		CREATE TABLE fx_accounts (
			acct_code TEXT NOT NULL,
			bic TEXT NOT NULL,
			meta_jsonb BLOB
		);
		CREATE INDEX idx_fx_accounts_code ON fx_accounts(acct_code);

		CREATE TABLE fx_transfers (
			tx_id INTEGER PRIMARY KEY,
			acct_code TEXT NOT NULL,
			amount_minor INTEGER NOT NULL,
			padding TEXT NOT NULL
		);
		CREATE INDEX idx_fx_transfers_code ON fx_transfers(acct_code);

		CREATE TABLE sanction_watchlist (
			bic TEXT
		);
	`); err != nil {
		t.Fatalf("DDL setup: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 1; i <= 40; i++ {
		code := fmt.Sprintf("ACCT-%03d", i)
		bic := fmt.Sprintf("BANK%02dUS33", i)
		rawMeta := fmt.Sprintf(`{"desk":"G10","tier":%d,"active":true}`, (i%3)+1)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO fx_accounts (acct_code, bic, meta_jsonb) VALUES (?, ?, jsonb(?))`,
			code, bic, rawMeta,
		); err != nil {
			t.Fatalf("insert fx_accounts %d: %v", i, err)
		}
	}
	pad := strings.Repeat("X", 900)
	for i := 1; i <= 160; i++ {
		code := fmt.Sprintf("ACCT-%03d", ((i-1)%40)+1)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO fx_transfers (tx_id, acct_code, amount_minor, padding) VALUES (?, ?, ?, ?)`,
			i, code, i*1000, pad,
		); err != nil {
			t.Fatalf("insert fx_transfers %d: %v", i, err)
		}
	}
	// Watchlist has 2 real BICs + 1 NULL to verify 3-valued SQL NULL semantics between NOT IN and NOT EXISTS!
	for _, w := range []any{"BANK01US33", "BANK02US33", nil} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sanction_watchlist (bic) VALUES (?)`, w); err != nil {
			t.Fatalf("insert sanction_watchlist: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 3. Verify MERGE JOIN in EXPLAIN QUERY PLAN and bit-exact parity when prefer_merge_join = OFF.
	if _, err := db.ExecContext(ctx, `PRAGMA prefer_merge_join = ON`); err != nil {
		t.Fatalf("PRAGMA prefer_merge_join = ON: %v", err)
	}
	joinSQL := `SELECT a.acct_code, SUM(t.amount_minor) FROM fx_accounts a JOIN fx_transfers t ON a.acct_code = t.acct_code GROUP BY a.acct_code ORDER BY a.acct_code`
	var mergeDetail string
	expRows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+joinSQL)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN merge join: %v", err)
	}
	for expRows.Next() {
		var id, parent, notused int
		var detail string
		if err := expRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan EXPLAIN row: %v", err)
		}
		if strings.Contains(detail, "MERGE JOIN") {
			mergeDetail = detail
		}
	}
	_ = expRows.Close()
	if mergeDetail == "" {
		t.Fatalf("expected MERGE JOIN in EXPLAIN QUERY PLAN")
	}

	var sumMerge, sumFallback int64
	if err := db.QueryRowContext(ctx, `SELECT SUM(t.amount_minor) FROM fx_accounts a JOIN fx_transfers t ON a.acct_code = t.acct_code`).Scan(&sumMerge); err != nil {
		t.Fatalf("query merge sum: %v", err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA prefer_merge_join = OFF`); err != nil {
		t.Fatalf("PRAGMA prefer_merge_join = OFF: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT SUM(t.amount_minor) FROM fx_accounts a JOIN fx_transfers t ON a.acct_code = t.acct_code`).Scan(&sumFallback); err != nil {
		t.Fatalf("query fallback sum: %v", err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA prefer_merge_join = ON`); err != nil {
		t.Fatalf("PRAGMA prefer_merge_join = ON: %v", err)
	}
	if sumMerge == 0 || sumMerge != sumFallback {
		t.Fatalf("MERGE JOIN sum mismatch: merge=%d fallback=%d", sumMerge, sumFallback)
	}

	// 4. Verify Bloom semi-join (IN) and null-aware anti-join (NOT IN with NULL == 0 rows vs NOT EXISTS == 38 rows).
	var semiPlan string
	semiExp, err := db.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT acct_code FROM fx_accounts WHERE bic IN (SELECT bic FROM sanction_watchlist WHERE bic IS NOT NULL)`)
	if err != nil {
		t.Fatalf("EXPLAIN semi-join: %v", err)
	}
	for semiExp.Next() {
		var id, parent, notused int
		var detail string
		_ = semiExp.Scan(&id, &parent, &notused, &detail)
		if strings.Contains(detail, "BLOOM") || strings.Contains(detail, "SEMI-JOIN") {
			semiPlan = detail
		}
	}
	_ = semiExp.Close()
	if semiPlan == "" {
		t.Fatalf("expected BLOOM SEMI-JOIN in EXPLAIN QUERY PLAN")
	}

	var inCount, notInWithNullCount, notExistsWithNullCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_accounts WHERE bic IN (SELECT bic FROM sanction_watchlist)`).Scan(&inCount); err != nil {
		t.Fatalf("SELECT IN count: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_accounts WHERE bic NOT IN (SELECT bic FROM sanction_watchlist)`).Scan(&notInWithNullCount); err != nil {
		t.Fatalf("SELECT NOT IN count: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_accounts a WHERE NOT EXISTS (SELECT 1 FROM sanction_watchlist w WHERE w.bic = a.bic)`).Scan(&notExistsWithNullCount); err != nil {
		t.Fatalf("SELECT NOT EXISTS count: %v", err)
	}
	if inCount != 2 || notInWithNullCount != 0 || notExistsWithNullCount != 38 {
		t.Fatalf("3-valued semi/anti-join mismatch: IN=%d (want 2), NOT IN with NULL=%d (want 0), NOT EXISTS=%d (want 38)",
			inCount, notInWithNullCount, notExistsWithNullCount)
	}

	// 5. Verify SQLite 3.45+ binary JSONB functions & mutations + bidirectional /usr/bin/sqlite3 interop.
	if _, err := db.ExecContext(ctx,
		`UPDATE fx_accounts SET meta_jsonb = jsonb_patch(jsonb_set(meta_jsonb, '$.desk', 'CLS-G10'), '{"settled":true}') WHERE acct_code = 'ACCT-001'`,
	); err != nil {
		t.Fatalf("UPDATE jsonb_patch/jsonb_set: %v", err)
	}
	var deskVal string
	var validJSONB int
	if err := db.QueryRowContext(ctx,
		`SELECT meta_jsonb ->> '$.desk', json_valid(meta_jsonb, 8) FROM fx_accounts WHERE acct_code = 'ACCT-001'`,
	).Scan(&deskVal, &validJSONB); err != nil {
		t.Fatalf("query JSONB column: %v", err)
	}
	if deskVal != "CLS-G10" || validJSONB != 1 {
		t.Fatalf("unexpected JSONB values: desk=%q json_valid(8)=%d", deskVal, validJSONB)
	}

	// 6. Delete large transfer rows, run POST /api/sqlite/incremental-vacuum, and verify on-disk file shrinks!
	if _, err := db.ExecContext(ctx, `DELETE FROM fx_transfers WHERE tx_id > 10`); err != nil {
		t.Fatalf("DELETE fx_transfers: %v", err)
	}
	infoBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat before incremental-vacuum: %v", err)
	}

	vacPayload, _ := json.Marshal(map[string]any{
		"database":  dbPath,
		"max_pages": 0,
	})
	vacReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/incremental-vacuum", bytes.NewReader(vacPayload))
	vacReq.Header.Set("Content-Type", "application/json")
	vacRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, vacRec, vacReq)
	if vacRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/incremental-vacuum code=%d body=%s", vacRec.Code, vacRec.Body.String())
	}

	infoAfter, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat after incremental-vacuum: %v", err)
	}
	if infoAfter.Size() >= infoBefore.Size() {
		t.Fatalf("expected incremental-vacuum to shrink file size: before=%d after=%d", infoBefore.Size(), infoAfter.Size())
	}

	// 7. Verify sqlite_dbpage virtual table and POST /api/sqlite/verify-checksums (CRC32C + SHA-256 Merkle root).
	var pageOneLen int
	if err := db.QueryRowContext(ctx, `SELECT length(data) FROM sqlite_dbpage WHERE pgno = 1`).Scan(&pageOneLen); err != nil {
		t.Fatalf("SELECT sqlite_dbpage: %v", err)
	}
	if pageOneLen < 512 {
		t.Fatalf("unexpected sqlite_dbpage page 1 length: %d", pageOneLen)
	}

	chkPayload, _ := json.Marshal(map[string]any{"database": dbPath})
	chkReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/verify-checksums", bytes.NewReader(chkPayload))
	chkReq.Header.Set("Content-Type", "application/json")
	chkRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, chkRec, chkReq)
	if chkRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/verify-checksums code=%d body=%s", chkRec.Code, chkRec.Body.String())
	}
	var chkResp struct {
		OK     bool                      `json:"ok"`
		Report sqlite.PageChecksumReport `json:"report"`
	}
	if err := json.Unmarshal(chkRec.Body.Bytes(), &chkResp); err != nil {
		t.Fatalf("unmarshal verify-checksums: %v", err)
	}
	if !chkResp.OK || !chkResp.Report.IntegrityOK || len(chkResp.Report.MerkleRootSHA256) != 64 || chkResp.Report.PageCount == 0 {
		t.Fatalf("unexpected verify-checksums report: %+v", chkResp)
	}

	// Supplemental check with sqlite3 CLI (>= 3.45 for JSONB / 2-arg json_valid) when present on host.
	sqlite3Bin := ""
	for _, cand := range []string{"/usr/local/opt/sqlite/bin/sqlite3", "/opt/homebrew/opt/sqlite/bin/sqlite3"} {
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			sqlite3Bin = cand
			break
		}
	}
	if sqlite3Bin == "" {
		if p, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
			sqlite3Bin = p
		}
	}
	if sqlite3Bin != "" {
		out, cmdErr := exec.CommandContext(ctx, sqlite3Bin, dbPath,
			"PRAGMA integrity_check; SELECT json_extract(meta_jsonb, '$.desk'), json_valid(meta_jsonb, 8) FROM fx_accounts WHERE acct_code = 'ACCT-001';",
		).CombinedOutput()
		if cmdErr != nil {
			t.Fatalf("system sqlite3 check failed: %v (%s)", cmdErr, string(out))
		}
		outStr := strings.TrimSpace(string(out))
		if !strings.Contains(outStr, "ok") || !strings.Contains(outStr, "CLS-G10|1") {
			t.Fatalf("unexpected system sqlite3 JSONB/integrity output: %q", outStr)
		}
	}
}

func TestIncrement7WorkflowB_AuthV080OpenID4VPRFC9421AndFIDO2Attestation(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	now := time.Now().UTC()

	// Build enterprise FIDO2 attestation PKI (Root CA -> Intermediate CA -> Authenticator Leaf with OID 1.3.6.1.4.1.45724.1.1.4).
	enterpriseAAGUID := "2fc0579f-8113-47ea-b116-bb5a8db9202a"
	rootPEMPath, interDER, leafDER, leafPriv := writeTestFIDOAttestationCAPEM(t, tmpDir, enterpriseAAGUID, now)

	cfg := config.New()
	cfg.Set("APP_NAME", "increment7-auth-v080")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_URL", "https://app.rawgo.example")
	cfg.Set("APP_SECRET", "increment7-auth-v080-secret-key-32b!")
	cfg.Set("OAUTH_ISSUER", "https://app.rawgo.example")
	cfg.Set("WEBAUTHN_RP_ID", "app.rawgo.example")
	cfg.Set("WEBAUTHN_ALLOWED_ORIGINS", "https://app.rawgo.example")
	cfg.Set("WEBAUTHN_ATTESTATION_CONVEYANCE", "direct")
	cfg.Set("WEBAUTHN_REQUIRE_ATTESTATION", "true")
	cfg.Set("WEBAUTHN_ALLOWED_ATTESTATION_FORMATS", "packed")
	cfg.Set("WEBAUTHN_TRUSTED_ATTESTATION_CA_FILE", rootPEMPath)
	cfg.Set("WEBAUTHN_ALLOWED_AAGUIDS", enterpriseAAGUID)

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Mount RFC 9421 HTTP Message Signature protected route on app.Router.
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	p256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}

	app.Router.Post("/api/v080/signed-instruction", func(w http.ResponseWriter, r *http.Request) {
		sigInfo, ok := HTTPSignatureFromContext(r.Context())
		if !ok || sigInfo == nil {
			_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": "missing verified signature"})
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                      true,
			"keyid":                   sigInfo.KeyID,
			"alg":                     sigInfo.Alg,
			"nonce":                   sigInfo.Nonce,
			"content_digest_verified": sigInfo.ContentDigestVerified,
			"body":                    string(bodyBytes),
		})
	}, app.RequireHTTPSignature(auth.HTTPSignatureVerifyOptions{
		VerificationKeys: map[string]any{
			"desk-ed25519": edPub,
			"desk-p256":    &p256Priv.PublicKey,
		},
		AllowedAlgorithms:    []string{auth.HTTPSigAlgEd25519, auth.HTTPSigAlgECDSAP256SHA256},
		RequiredComponents:   []string{"@method", "@path", "content-digest"},
		RequireContentDigest: true,
		RequireNonce:         true,
		MaxAge:               5 * time.Minute,
		ClockSkew:            30 * time.Second,
	})).Name("v080.signed_instruction")

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// -------------------------------------------------------------------------
	// Part 1: OpenID4VP 1.0 + DCQL (direct_post & JWE direct_post.jwt)
	// -------------------------------------------------------------------------
	holderPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey holder: %v", err)
	}
	holderX := make([]byte, 32)
	holderY := make([]byte, 32)
	holderPriv.PublicKey.X.FillBytes(holderX)
	holderPriv.PublicKey.Y.FillBytes(holderY)
	holderJWK := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(holderX),
		"y":   base64.RawURLEncoding.EncodeToString(holderY),
	}

	_, credSigKey, err := deriveDefaultOAuthJWEAndCredentialKeys([]byte("increment7-auth-v080-secret-key-32b!"))
	if err != nil {
		t.Fatalf("deriveDefaultOAuthJWEAndCredentialKeys: %v", err)
	}
	issuedCred, err := auth.IssueSDJWT(credSigKey, auth.SDJWTIssueOptions{
		Issuer:                   "https://app.rawgo.example",
		Subject:                  "dealer-elena",
		VerifiableCredentialType: "urn:rawgo:credential:fx-dealer:1",
		KID:                      "mvc-vci-sig-es256",
		Alg:                      "ES256",
		Typ:                      auth.SDJWTTypDC,
		IssuedAt:                 now.Add(-time.Minute),
		ExpiresAt:                now.Add(24 * time.Hour),
		HolderPublicJWK:          holderJWK,
		AlwaysDisclosedClaims:    map[string]any{"institution": "RAWGUS33"},
		SelectiveClaims: map[string]any{
			"dealer_tier":     "SENIOR_DESK",
			"desk_limit_usd":  50000000,
			"private_home_ip": "10.0.0.42",
		},
	})
	if err != nil {
		t.Fatalf("auth.IssueSDJWT: %v", err)
	}

	dcql := auth.DCQLQuery{
		Credentials: []auth.DCQLCredentialQuery{
			{
				ID:     "dealer_cred",
				Format: auth.SDJWTTypDC,
				Meta:   auth.DCQLCredentialMeta{VCTValues: []string{"urn:rawgo:credential:fx-dealer:1"}},
				Claims: []auth.DCQLClaimQuery{
					{Path: []any{"dealer_tier"}, Values: []any{"SENIOR_DESK"}},
				},
			},
		},
	}

	for _, mode := range []string{auth.VPResponseModeDirectPost, auth.VPResponseModeDirectPostJWT} {
		createBody, _ := json.Marshal(map[string]any{
			"response_mode":       mode,
			"dcql_query":          dcql,
			"sign_request_object": true,
		})
		createResp, err := http.Post(srv.URL+"/oauth/vp/request", "application/json", bytes.NewReader(createBody))
		if err != nil {
			t.Fatalf("POST /oauth/vp/request (%s): %v", mode, err)
		}
		var created map[string]any
		_ = json.NewDecoder(createResp.Body).Decode(&created)
		_ = createResp.Body.Close()
		if createResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /oauth/vp/request (%s) status=%d payload=%+v", mode, createResp.StatusCode, created)
		}
		sessionID, _ := created["request_id"].(string)

		// Fetch signed JWT Request Object from GET /oauth/vp/request?id=...
		reqObjResp, err := http.Get(srv.URL + "/oauth/vp/request?id=" + url.QueryEscape(sessionID))
		if err != nil {
			t.Fatalf("GET /oauth/vp/request (%s): %v", mode, err)
		}
		reqObjJWTBytes, _ := io.ReadAll(reqObjResp.Body)
		_ = reqObjResp.Body.Close()
		if reqObjResp.StatusCode != http.StatusOK || !strings.Contains(reqObjResp.Header.Get("Content-Type"), "oauth-authz-req+jwt") {
			t.Fatalf("unexpected GET /oauth/vp/request (%s) status=%d ct=%q", mode, reqObjResp.StatusCode, reqObjResp.Header.Get("Content-Type"))
		}

		// Decode JWT payload claims for nonce/state/client_id/client_metadata.
		jwtParts := strings.Split(strings.TrimSpace(string(reqObjJWTBytes)), ".")
		if len(jwtParts) != 3 {
			t.Fatalf("expected 3-segment VP request object JWT")
		}
		claimsRaw, _ := base64.RawURLEncoding.DecodeString(jwtParts[1])
		var reqClaims struct {
			ClientID       string                `json:"client_id"`
			Nonce          string                `json:"nonce"`
			State          string                `json:"state"`
			ClientMetadata auth.VPClientMetadata `json:"client_metadata"`
		}
		if err := json.Unmarshal(claimsRaw, &reqClaims); err != nil {
			t.Fatalf("unmarshal VP request object claims: %v", err)
		}

		selectedSDJWT, err := auth.SelectSDJWTDisclosures(issuedCred, []string{"dealer_tier"})
		if err != nil {
			t.Fatalf("SelectSDJWTDisclosures: %v", err)
		}
		vpPres, err := auth.CreateSDJWTPresentation(selectedSDJWT, holderPriv, "ES256", reqClaims.ClientID, reqClaims.Nonce, time.Now().UTC())
		if err != nil {
			t.Fatalf("CreateSDJWTPresentation: %v", err)
		}

		form := url.Values{}
		if mode == auth.VPResponseModeDirectPost {
			vpTokenJSON, _ := json.Marshal(map[string]any{"dealer_cred": vpPres})
			form.Set("vp_token", string(vpTokenJSON))
			form.Set("state", reqClaims.State)
		} else {
			if reqClaims.ClientMetadata.JWKS == nil || len(reqClaims.ClientMetadata.JWKS.Keys) == 0 {
				t.Fatalf("expected verifier encryption JWKS in direct_post.jwt client_metadata")
			}
			pubEncKey, err := auth.ParseJWEPublicKeyFromJWK(reqClaims.ClientMetadata.JWKS.Keys[0])
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK: %v", err)
			}
			jweCompact, err := auth.EncryptVPAuthorizationResponseJWE(
				auth.VPAuthorizationResponsePayload{
					VPToken: map[string]any{"dealer_cred": vpPres},
					State:   reqClaims.State,
				},
				pubEncKey,
				auth.JWEAlgECDHESA256KW,
				auth.JWEEncA256GCM,
			)
			if err != nil {
				t.Fatalf("EncryptVPAuthorizationResponseJWE: %v", err)
			}
			form.Set("response", jweCompact)
		}

		postResp, err := http.PostForm(srv.URL+"/oauth/vp/response", form)
		if err != nil {
			t.Fatalf("POST /oauth/vp/response (%s): %v", mode, err)
		}
		_ = postResp.Body.Close()
		if postResp.StatusCode != http.StatusOK {
			t.Fatalf("POST /oauth/vp/response (%s) status=%d", mode, postResp.StatusCode)
		}

		// Replay of the same VP response MUST fail (single-use session consumption)!
		replayVPResp, err := http.PostForm(srv.URL+"/oauth/vp/response", form)
		if err != nil {
			t.Fatalf("replay POST /oauth/vp/response: %v", err)
		}
		_ = replayVPResp.Body.Close()
		if replayVPResp.StatusCode == http.StatusOK {
			t.Fatalf("expected single-use VP session replay to be rejected, got 200")
		}

		// Poll GET /oauth/vp/result?id=...
		resResp, err := http.Get(srv.URL + "/oauth/vp/result?id=" + url.QueryEscape(sessionID))
		if err != nil {
			t.Fatalf("GET /oauth/vp/result (%s): %v", mode, err)
		}
		resRaw, _ := io.ReadAll(resResp.Body)
		_ = resResp.Body.Close()
		if resResp.StatusCode != http.StatusOK ||
			!strings.Contains(string(resRaw), `"status":"verified"`) ||
			!strings.Contains(string(resRaw), `"SENIOR_DESK"`) ||
			strings.Contains(string(resRaw), `"10.0.0.42"`) {
			t.Fatalf("unexpected VP result (%s): status=%d body=%s", mode, resResp.StatusCode, string(resRaw))
		}
	}

	// -------------------------------------------------------------------------
	// Part 2: RFC 9421 HTTP Message Signatures + RFC 9530 Content-Digest
	// -------------------------------------------------------------------------
	payload := []byte(`{"instruction_id":"INST-9421-1","amount_minor":2500000,"ccy":"USD"}`)
	for _, tc := range []struct {
		alg   string
		keyID string
		priv  any
		nonce string
	}{
		{alg: auth.HTTPSigAlgEd25519, keyID: "desk-ed25519", priv: edPriv, nonce: "go-ed25519-nonce-1"},
		{alg: auth.HTTPSigAlgECDSAP256SHA256, keyID: "desk-p256", priv: p256Priv, nonce: "go-p256-nonce-1"},
	} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v080/signed-instruction", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		requesttest.AddCSRF(t, app.CSRF, req)
		if err := auth.SignHTTPRequest(req, auth.HTTPSignatureSignOptions{
			KeyID:                tc.keyID,
			Alg:                  tc.alg,
			PrivateKey:           tc.priv,
			Components:           []string{"@method", "@path", "content-type", "content-digest"},
			IncludeContentDigest: true,
			Nonce:                tc.nonce,
			TTL:                  2 * time.Minute,
		}); err != nil {
			t.Fatalf("SignHTTPRequest(%s): %v", tc.alg, err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do signed-instruction (%s): %v", tc.alg, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"content_digest_verified":true`) {
			t.Fatalf("expected 200 OK for %s, got %d (%s)", tc.alg, resp.StatusCode, string(raw))
		}

		// Replay of identical nonce MUST return 401!
		replayReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v080/signed-instruction", bytes.NewReader(payload))
		replayReq.Header = req.Header.Clone()
		replayResp, _ := http.DefaultClient.Do(replayReq)
		_ = replayResp.Body.Close()
		if replayResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on replayed nonce for %s, got %d", tc.alg, replayResp.StatusCode)
		}
	}

	// Body tamper & expired timestamp MUST both return 401!
	legitReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v080/signed-instruction", bytes.NewReader(payload))
	requesttest.AddCSRF(t, app.CSRF, legitReq)
	_ = auth.SignHTTPRequest(legitReq, auth.HTTPSignatureSignOptions{
		KeyID:                "desk-ed25519",
		Alg:                  auth.HTTPSigAlgEd25519,
		PrivateKey:           edPriv,
		Components:           []string{"@method", "@path", "content-digest"},
		IncludeContentDigest: true,
		Nonce:                "go-tamper-nonce",
		TTL:                  2 * time.Minute,
	})
	tamperedWireReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v080/signed-instruction", bytes.NewReader([]byte(`{"instruction_id":"INST-9421-1","amount_minor":999999999,"ccy":"USD"}`)))
	tamperedWireReq.Header = legitReq.Header.Clone()
	tamperedResp, _ := http.DefaultClient.Do(tamperedWireReq)
	_ = tamperedResp.Body.Close()
	if tamperedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on tampered Content-Digest body, got %d", tamperedResp.StatusCode)
	}

	expiredReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v080/signed-instruction", bytes.NewReader(payload))
	requesttest.AddCSRF(t, app.CSRF, expiredReq)
	_ = auth.SignHTTPRequest(expiredReq, auth.HTTPSignatureSignOptions{
		KeyID:                "desk-ed25519",
		Alg:                  auth.HTTPSigAlgEd25519,
		PrivateKey:           edPriv,
		Components:           []string{"@method", "@path", "content-digest"},
		IncludeContentDigest: true,
		Nonce:                "go-expired-nonce",
		Created:              now.Add(-15 * time.Minute),
		Expires:              now.Add(-10 * time.Minute),
	})
	expiredResp, _ := http.DefaultClient.Do(expiredReq)
	_ = expiredResp.Body.Close()
	if expiredResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired RFC 9421 signature, got %d", expiredResp.StatusCode)
	}

	// -------------------------------------------------------------------------
	// Part 3: FIDO2 / WebAuthn Enterprise Attestation Policy via mvc.App
	// -------------------------------------------------------------------------
	regOut, err := app.Auth.Register(ctx, auth.RegisterInput{
		Email:       "secops@rawgo.example",
		Username:    "secops",
		DisplayName: "SecOps Admin",
		Password:    "StrongEnterprisePassphrase!2026",
	})
	if err != nil {
		t.Fatalf("app.Auth.Register: %v", err)
	}
	creationOpts, err := app.Auth.BeginPasskeyRegistration(ctx, regOut.Account.ID, auth.PasskeyRegistrationOptions{})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	if creationOpts.Attestation != auth.AttestationConveyanceDirect {
		t.Fatalf("expected Attestation=direct from WEBAUTHN_ATTESTATION_CONVEYANCE, got %q", creationOpts.Attestation)
	}

	credPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cosePub := encodeTestP256COSEKey(t, &credPriv.PublicKey)
	clientDataRaw, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": creationOpts.Challenge,
		"origin":    "https://app.rawgo.example",
	})

	// 3a. fmt="none" MUST be rejected when WEBAUTHN_REQUIRE_ATTESTATION=true!
	authDataGood := buildTestWebAuthnAuthData("app.rawgo.example", enterpriseAAGUID, []byte("cred-hw-001"), cosePub)
	noneAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "none",
		"authData": authDataGood,
		"attStmt":  map[string]any{},
	})
	noneCredJSON, _ := json.Marshal(map[string]any{
		"id":    base64.RawURLEncoding.EncodeToString([]byte("cred-hw-001")),
		"rawId": base64.RawURLEncoding.EncodeToString([]byte("cred-hw-001")),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataRaw),
			"attestationObject": base64.RawURLEncoding.EncodeToString(noneAttObj),
		},
	})
	if _, err := app.Auth.FinishPasskeyRegistration(ctx, regOut.Account.ID, noneCredJSON, "Rejected None Key"); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid on fmt=none, got %v", err)
	}

	// 3b. Valid fmt="packed" X.509 chain + matching OID 1.3.6.1.4.1.45724.1.1.4 AAGUID succeeds!
	creationOpts2, err := app.Auth.BeginPasskeyRegistration(ctx, regOut.Account.ID, auth.PasskeyRegistrationOptions{})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration #2: %v", err)
	}
	clientDataRaw2, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": creationOpts2.Challenge,
		"origin":    "https://app.rawgo.example",
	})
	cdHash2 := sha256.Sum256(clientDataRaw2)
	signed2 := append(bytes.Clone(authDataGood), cdHash2[:]...)
	digest2 := sha256.Sum256(signed2)
	attSig, err := ecdsa.SignASN1(rand.Reader, leafPriv, digest2[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1: %v", err)
	}
	packedAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authDataGood,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": attSig,
			"x5c": []any{leafDER, interDER},
		},
	})
	packedCredJSON, _ := json.Marshal(map[string]any{
		"id":    base64.RawURLEncoding.EncodeToString([]byte("cred-hw-001")),
		"rawId": base64.RawURLEncoding.EncodeToString([]byte("cred-hw-001")),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientDataRaw2),
			"attestationObject": base64.RawURLEncoding.EncodeToString(packedAttObj),
			"transports":        []string{"usb"},
		},
	})
	savedPasskey, err := app.Auth.FinishPasskeyRegistration(ctx, regOut.Account.ID, packedCredJSON, "Enterprise YubiKey")
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration(packed x5c): %v", err)
	}
	if savedPasskey.AAGUID != enterpriseAAGUID || savedPasskey.AttestationFormat != auth.AttestationFormatPacked || savedPasskey.AttestationType != auth.AttestationTypeBasic {
		t.Fatalf("unexpected savedPasskey attestation metadata: %+v", savedPasskey)
	}

	// -------------------------------------------------------------------------
	// Part 4: Live Browser ESM (@rawgo/frontend@1.7.0) <-> Go mvc.App E2E Interop
	// -------------------------------------------------------------------------
	if os.Getenv("RAWGO_SKIP_NODE") == "1" {
		t.Log("RAWGO_SKIP_NODE=1 set; skipping supplemental Node ESM <-> Go MVC interop check")
		return
	}
	nodeBin, lookErr := exec.LookPath("node")
	if lookErr != nil {
		t.Log("node not found in PATH; skipping supplemental Node ESM <-> Go MVC interop check")
		return
	}

	// Export holder P-256 private key and desk P-256 private key as PKCS#8 PEM/base64 for Node WebCrypto importKey('pkcs8').
	holderPKCS8, err := x509.MarshalPKCS8PrivateKey(holderPriv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey holder: %v", err)
	}
	deskP256PKCS8, err := x509.MarshalPKCS8PrivateKey(p256Priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey deskP256: %v", err)
	}

	// Create a fresh OpenID4VP direct_post.jwt session on Go mvc.App for the JS wallet to fulfill!
	vpCreateBody, _ := json.Marshal(map[string]any{
		"response_mode":       auth.VPResponseModeDirectPostJWT,
		"dcql_query":          dcql,
		"sign_request_object": true,
	})
	vpCreateResp, err := http.Post(srv.URL+"/oauth/vp/request", "application/json", bytes.NewReader(vpCreateBody))
	if err != nil {
		t.Fatalf("POST /oauth/vp/request for Node wallet: %v", err)
	}
	var vpNodeCreated map[string]any
	_ = json.NewDecoder(vpCreateResp.Body).Decode(&vpNodeCreated)
	_ = vpCreateResp.Body.Close()
	nodeVPSessionID, _ := vpNodeCreated["request_id"].(string)

	frontendIndexPath, err := filepath.Abs(filepath.Join("..", "frontend", "auth", "index.js"))
	if err != nil {
		t.Fatalf("filepath.Abs frontend/auth/index.js: %v", err)
	}
	scriptPath := filepath.Join(tmpDir, "node_v090_interop.mjs")
	nodeScript := fmt.Sprintf(requesttest.NodeCSRFSetup+`
import assert from 'node:assert/strict';
import {
  HTTP_SIG_ALG_ECDSA_P256_SHA256,
  buildVPAuthorizationResponse,
  evaluateDCQLQuery,
  signHTTPMessageRFC9421,
} from %q;

const baseURL = process.env.RAWGO_BASE_URL;
await installCSRFTransport(baseURL);
const sessionID = process.env.RAWGO_VP_SESSION_ID;
const issuedSDJWT = process.env.RAWGO_ISSUED_SDJWT;
const holderPKCS8 = Buffer.from(process.env.RAWGO_HOLDER_PKCS8_B64, 'base64');
const deskP256PKCS8 = Buffer.from(process.env.RAWGO_DESK_P256_PKCS8_B64, 'base64');

const holderPriv = await crypto.subtle.importKey(
  'pkcs8',
  holderPKCS8,
  { name: 'ECDSA', namedCurve: 'P-256' },
  false,
  ['sign'],
);
const deskPriv = await crypto.subtle.importKey(
  'pkcs8',
  deskP256PKCS8,
  { name: 'ECDSA', namedCurve: 'P-256' },
  false,
  ['sign'],
);

// 1. Fetch VP Request Object JWT from Go MVC server and fulfill via direct_post.jwt JWE!
const reqObjRes = await fetch(baseURL + '/oauth/vp/request?id=' + encodeURIComponent(sessionID));
assert.equal(reqObjRes.status, 200);
const jwtText = (await reqObjRes.text()).trim();
const payloadJson = JSON.parse(Buffer.from(jwtText.split('.')[1], 'base64url').toString('utf8'));

const evalRes = evaluateDCQLQuery(payloadJson.dcql_query, [
  {
    format: 'dc+sd-jwt',
    vct: 'urn:rawgo:credential:fx-dealer:1',
    claims: { institution: 'RAWGUS33', dealer_tier: 'SENIOR_DESK', desk_limit_usd: 50000000 },
    raw: issuedSDJWT,
  },
]);
assert.equal(evalRes.satisfied, true);

const builtVP = await buildVPAuthorizationResponse({
  request: payloadJson,
  credentialsByQueryId: { dealer_cred: issuedSDJWT },
  holderPrivateKey: holderPriv,
  holderAlg: 'ES256',
});
assert.equal(builtVP.responseMode, 'direct_post.jwt');
assert.ok(builtVP.response && builtVP.response.split('.').length === 5);

const vpPost = await fetch(baseURL + '/oauth/vp/response', {
  method: 'POST',
  headers: { 'content-type': 'application/x-www-form-urlencoded' },
  body: new URLSearchParams({ response: builtVP.response }).toString(),
});
assert.equal(vpPost.status, 200);

// 2. Sign an HTTP POST request in JS using RFC 9421 ecdsa-p256-sha256 + RFC 9530 Content-Digest and send to Go MVC!
const targetURL = baseURL + '/api/v080/signed-instruction';
const bodyStr = JSON.stringify({ instruction_id: 'NODE-ESM-9421', amount_minor: 777000, ccy: 'EUR' });
const signed = await signHTTPMessageRFC9421(
  {
    method: 'POST',
    url: targetURL,
    headers: { 'content-type': 'application/json' },
    body: bodyStr,
  },
  {
    privateKey: deskPriv,
    alg: HTTP_SIG_ALG_ECDSA_P256_SHA256,
    keyid: 'desk-p256',
    components: ['@method', '@path', 'content-type', 'content-digest'],
    nonce: 'node-esm-p256-nonce-1',
  },
);
const sigRes = await fetch(targetURL, {
  method: 'POST',
  headers: signed.headers,
  body: bodyStr,
});
assert.equal(sigRes.status, 200);
const sigJson = await sigRes.json();
assert.equal(sigJson.ok, true);
assert.equal(sigJson.content_digest_verified, true);
console.log('NODE_ESM_V090_INTEROP_OK');
`, frontendIndexPath)
	if err := os.WriteFile(scriptPath, []byte(nodeScript), 0o600); err != nil {
		t.Fatalf("WriteFile node script: %v", err)
	}

	cmd := exec.CommandContext(ctx, nodeBin, scriptPath)
	cmd.Env = append(os.Environ(),
		"RAWGO_BASE_URL="+srv.URL,
		"RAWGO_VP_SESSION_ID="+nodeVPSessionID,
		"RAWGO_ISSUED_SDJWT="+issuedCred,
		"RAWGO_HOLDER_PKCS8_B64="+base64.StdEncoding.EncodeToString(holderPKCS8),
		"RAWGO_DESK_P256_PKCS8_B64="+base64.StdEncoding.EncodeToString(deskP256PKCS8),
	)
	nodeOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node ESM <-> Go MVC interop failed: %v\nOutput:\n%s", err, string(nodeOut))
	}
	if !strings.Contains(string(nodeOut), "NODE_ESM_V090_INTEROP_OK") {
		t.Fatalf("unexpected Node interop output: %s", string(nodeOut))
	}

	// Verify Go MVC recorded the JS wallet's encrypted OpenID4VP presentation as verified!
	nodeVPCheck, err := http.Get(srv.URL + "/oauth/vp/result?id=" + url.QueryEscape(nodeVPSessionID))
	if err != nil {
		t.Fatalf("GET /oauth/vp/result after Node wallet: %v", err)
	}
	nodeVPBody, _ := io.ReadAll(nodeVPCheck.Body)
	_ = nodeVPCheck.Body.Close()
	if nodeVPCheck.StatusCode != http.StatusOK || !strings.Contains(string(nodeVPBody), `"status":"verified"`) {
		t.Fatalf("expected verified VP session from Node wallet, got %d (%s)", nodeVPCheck.StatusCode, string(nodeVPBody))
	}
}

func TestIncrement7WorkflowC_LedgerV060MultilateralNettingCSAMarginAndColr(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	cfg := config.New()
	cfg.Set("APP_NAME", "increment7-ledger-v060")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment7-ledger-v060-secret-key-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	desk, err := app.Ledger.RegisterFXTreasuryDesk("g10", ledger.FXTreasuryConfig{
		DeskID:              "FX-MVC-V060",
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Global Markets",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
	})
	if err != nil {
		t.Fatalf("RegisterFXTreasuryDesk: %v", err)
	}
	if err := desk.FundNostro("USD", 50_000_000, "FUND-USD", now); err != nil {
		t.Fatalf("FundNostro USD: %v", err)
	}
	if err := desk.FundNostro("EUR", 50_000_000, "FUND-EUR", now); err != nil {
		t.Fatalf("FundNostro EUR: %v", err)
	}

	// 1. Multilateral FX Netting + Atomic Nostro Batch Settlement + Idempotent Replay + Conflict Detection
	nettingPayload, _ := json.Marshal(map[string]any{
		"desk":             "g10",
		"settle":           true,
		"desk_participant": "RAWGUS33XXX",
		"settled_at":       now,
		"netting_run_id":   "NET-MVC-001",
		"value_date":       "2026-11-16",
		"obligations": []map[string]any{
			{"obligation_id": "OB-1", "payer_participant": "RAWGUS33XXX", "payee_participant": "DEUTDEFFXXX", "currency": "USD", "amount_minor": 10_000_000},
			{"obligation_id": "OB-2", "payer_participant": "DEUTDEFFXXX", "payee_participant": "UBSWCHZH80A", "currency": "USD", "amount_minor": 10_000_000},
			{"obligation_id": "OB-3", "payer_participant": "UBSWCHZH80A", "payee_participant": "RAWGUS33XXX", "currency": "USD", "amount_minor": 8_500_000},
			{"obligation_id": "OB-4", "payer_participant": "DEUTDEFFXXX", "payee_participant": "RAWGUS33XXX", "currency": "EUR", "amount_minor": 4_200_000},
		},
	})
	netRec := postJSONToRouter(app, "/api/ledger/fx-treasury/netting", nettingPayload)
	if netRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/netting status=%d body=%s", netRec.Code, netRec.Body.String())
	}
	var netResp struct {
		OK         bool                                       `json:"ok"`
		Report     ledger.MultilateralNettingReport           `json:"report"`
		Settlement ledger.MultilateralNettingSettlementResult `json:"settlement"`
	}
	if err := json.Unmarshal(netRec.Body.Bytes(), &netResp); err != nil {
		t.Fatalf("unmarshal netting response: %v", err)
	}
	if !netResp.OK || !netResp.Report.ZeroSumConserved || netResp.Report.CompressionEfficiencyBps <= 0 {
		t.Fatalf("unexpected netting report: %+v", netResp.Report)
	}
	// RAWGUS33XXX paid 10M USD and received 8.5M USD -> net -1.5M USD; received +4.2M EUR -> USD Nostro = 48.5M, EUR Nostro = 54.2M!
	snap := desk.Snapshot()
	if snap.Balances["USD"].NostroReserveMinor != 48_500_000 || snap.Balances["EUR"].NostroReserveMinor != 54_200_000 || !snap.AllTrialBalancesOK {
		t.Fatalf("unexpected post-netting Nostro balances: %+v", snap)
	}

	// Idempotent replay of exact same netting_run_id must return 200 without double-debiting!
	replayNetRec := postJSONToRouter(app, "/api/ledger/fx-treasury/netting", nettingPayload)
	if replayNetRec.Code != http.StatusOK || desk.Snapshot().Balances["USD"].NostroReserveMinor != 48_500_000 {
		t.Fatalf("expected idempotent netting replay to preserve USD balance, status=%d", replayNetRec.Code)
	}

	// Mutated payload with same netting_run_id must return 409 Conflict!
	conflictPayload, _ := json.Marshal(map[string]any{
		"desk":             "g10",
		"settle":           true,
		"desk_participant": "RAWGUS33XXX",
		"settled_at":       now,
		"netting_run_id":   "NET-MVC-001",
		"value_date":       "2026-11-16",
		"obligations": []map[string]any{
			{"obligation_id": "OB-1", "payer_participant": "RAWGUS33XXX", "payee_participant": "DEUTDEFFXXX", "currency": "USD", "amount_minor": 9_000_000},
		},
	})
	conflictNetRec := postJSONToRouter(app, "/api/ledger/fx-treasury/netting", conflictPayload)
	if conflictNetRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on mutated netting_run_id, got %d (%s)", conflictNetRec.Code, conflictNetRec.Body.String())
	}

	// 2. ISDA/CSA Variation Margin Agreement, Haircut Valuation, Collateral Post/Release & ISO 20022 colr.003/004
	csaRegPayload, _ := json.Marshal(map[string]any{
		"desk": "g10",
		"agreement": ledger.CSAAgreement{
			AgreementID:                "CSA-DEUT-MVC-01",
			CounterpartyID:             "Deutsche Bank AG",
			CounterpartyBIC:            "DEUTDEFFXXX",
			BaseCurrency:               "USD",
			ThresholdMinor:             1_000_000,
			MinimumTransferAmountMinor: 250_000,
			IndependentAmountMinor:     500_000,
			RoundingMinor:              10_000,
			EligibleCollateral: []ledger.CollateralHaircutSpec{
				{AssetCode: "USD", Currency: "USD", ValuationHaircutBps: 0, FXHaircutBps: 0},
				{AssetCode: "UST_10Y", Currency: "USD", ValuationHaircutBps: 400, FXHaircutBps: 0},
			},
		},
	})
	csaRegRec := postJSONToRouter(app, "/api/ledger/fx-treasury/csa/agreements", csaRegPayload)
	if csaRegRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ledger/fx-treasury/csa/agreements status=%d body=%s", csaRegRec.Code, csaRegRec.Body.String())
	}

	evalPayload, _ := json.Marshal(map[string]any{
		"desk":                   "g10",
		"agreement_id":           "CSA-DEUT-MVC-01",
		"margin_call_request_id": "MC-MVC-001",
		"valuation": ledger.CSAVariationMarginRequest{
			ValuationTime:       now,
			NetMTMExposureMinor: 3_500_000, // 3.5M MTM + 0.5M IA - 1.0M TH = 3.0M CSA; minus 1.92M post-haircut UST_10Y = 1.08M call!
			CollateralLots: []ledger.PostedCollateralLot{
				{
					LotID:            "POS-UST-1",
					AssetCode:        "UST_10Y",
					Currency:         "USD",
					Direction:        ledger.CollateralHeld,
					MarketValueMinor: 2_000_000,
					FXRateScaled:     100_000_000,
				},
			},
		},
	})
	evalRec := postJSONToRouter(app, "/api/ledger/fx-treasury/csa/evaluate", evalPayload)
	if evalRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/csa/evaluate status=%d body=%s", evalRec.Code, evalRec.Body.String())
	}
	var evalResp struct {
		OK         bool                            `json:"ok"`
		Result     ledger.CSAVariationMarginResult `json:"result"`
		Colr003XML string                          `json:"colr003_xml"`
	}
	if err := json.Unmarshal(evalRec.Body.Bytes(), &evalResp); err != nil {
		t.Fatalf("unmarshal csa/evaluate: %v", err)
	}
	if !evalResp.OK || evalResp.Result.Action != ledger.CSAActionCallDelivery || evalResp.Result.RequiredTransferMinor != 1_080_000 ||
		!strings.Contains(evalResp.Colr003XML, "colr.003.001.04") {
		t.Fatalf("unexpected CSA evaluation result: %+v xml=%s", evalResp.Result, evalResp.Colr003XML)
	}

	// Verify colr.003 XML round-trips through POST /api/ledger/settlement/iso20022/colr003?mode=parse
	parseColr3Req := httptest.NewRequest(http.MethodPost, "/api/ledger/settlement/iso20022/colr003?mode=parse", strings.NewReader(evalResp.Colr003XML))
	parseColr3Req.Header.Set("Content-Type", "application/xml")
	parseColr3Rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, parseColr3Rec, parseColr3Req)
	if parseColr3Rec.Code != http.StatusOK || !strings.Contains(parseColr3Rec.Body.String(), `"MC-MVC-001"`) {
		t.Fatalf("colr003 parse failed: code=%d body=%s", parseColr3Rec.Code, parseColr3Rec.Body.String())
	}

	// Encode & parse ISO 20022 colr.004 MarginCallResponse
	colr4Payload, _ := json.Marshal(ledger.Colr004MarginCallResponse{
		MarginCallResponseID: "MCRESP-MVC-001",
		MarginCallRequestID:  "MC-MVC-001",
		UETR:                 "118f4b62-3d19-4c9a-9f11-7102c81a4099",
		CreationDateTime:     now,
		AgreementID:          "CSA-DEUT-MVC-01",
		PartyABIC:            "RAWGUS33XXX",
		PartyBBIC:            "DEUTDEFFXXX",
		ResponseStatus:       ledger.Colr004StatusAccepted,
		Currency:             "USD",
		CalledAmountMinor:    1_080_000,
		AgreedAmountMinor:    1_080_000,
		DisputedAmountMinor:  0,
	})
	colr4EncRec := postJSONToRouter(app, "/api/ledger/settlement/iso20022/colr004", colr4Payload)
	if colr4EncRec.Code != http.StatusOK || !strings.Contains(colr4EncRec.Body.String(), "colr.004.001.04") {
		t.Fatalf("colr004 encode failed: code=%d body=%s", colr4EncRec.Code, colr4EncRec.Body.String())
	}

	// Post & Release segregated CSA collateral on desk and verify Trial Balance conservation!
	postCollPayload, _ := json.Marshal(map[string]any{
		"desk":               "g10",
		"fund_custody_minor": 2_000_000,
		"transfer": ledger.CSACollateralTransferRequest{
			TransferID:    "COLL-POST-01",
			UETR:          "228f4b62-3d19-4c9a-9f11-7102c81a4099",
			AgreementID:   "CSA-DEUT-MVC-01",
			Direction:     ledger.CollateralHeld,
			AssetCode:     "USD",
			Currency:      "USD",
			AmountMinor:   1_080_000,
			TransferredAt: now,
		},
	})
	postCollRec := postJSONToRouter(app, "/api/ledger/fx-treasury/csa/post", postCollPayload)
	if postCollRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/csa/post status=%d body=%s", postCollRec.Code, postCollRec.Body.String())
	}

	relCollPayload, _ := json.Marshal(map[string]any{
		"desk": "g10",
		"transfer": ledger.CSACollateralTransferRequest{
			TransferID:    "COLL-REL-01",
			UETR:          "338f4b62-3d19-4c9a-9f11-7102c81a4099",
			AgreementID:   "CSA-DEUT-MVC-01",
			Direction:     ledger.CollateralHeld,
			AssetCode:     "USD",
			Currency:      "USD",
			AmountMinor:   400_000,
			TransferredAt: now.Add(time.Hour),
		},
	})
	relCollRec := postJSONToRouter(app, "/api/ledger/fx-treasury/csa/release", relCollPayload)
	if relCollRec.Code != http.StatusOK || !desk.Snapshot().AllTrialBalancesOK {
		t.Fatalf("POST /api/ledger/fx-treasury/csa/release status=%d body=%s", relCollRec.Code, relCollRec.Body.String())
	}
}

func TestIncrement7WorkflowD_UnifiedV080HitlessSCMRightsAndDeployV040RollingCanary(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment7-unified-deploy")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment7-unified-deploy-secret-32b")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// -------------------------------------------------------------------------
	// Part 1: Authenticated Unix SCM_RIGHTS Hitless Socket Handoff via mvc.App
	// -------------------------------------------------------------------------
	gen1Srv, err := app.NewUnifiedServer(rawunified.WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("NewUnifiedServer gen1: %v", err)
	}
	gen1Srv.HTTP().Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Generation", "1")
		_, _ = io.WriteString(w, "GEN-1")
	})
	gen1Srv.HTTP().Get("/live", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Generation", "1")
		_, _ = io.WriteString(w, "GEN-1")
	})
	if err := gen1Srv.Start(ctx); err != nil {
		t.Fatalf("gen1Srv.Start: %v", err)
	}
	defer func() { _ = gen1Srv.Shutdown(ctx) }()
	sharedAddr := gen1Srv.Addr()

	// Use short path in os.TempDir() so macOS 104-byte sockaddr_un limit is respected.
	sockFile, err := os.CreateTemp("", "rg-mvc-h7-*.sock")
	if err != nil {
		t.Fatalf("CreateTemp sock: %v", err)
	}
	sockPath := sockFile.Name()
	_ = sockFile.Close()
	_ = os.Remove(sockPath)
	defer func() { _ = os.Remove(sockPath) }()

	secret := []byte("mvc-v090-hitless-hmac-secret-32b!!")
	handoffCfg := rawunified.DefaultHitlessHandoffConfig(sockPath, secret)
	handoffCfg.Generation = 1
	coord, err := app.StartHitlessHandoffCoordinator(ctx, "primary", gen1Srv, handoffCfg)
	if err != nil {
		t.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer func() { _ = coord.Close() }()

	// 1a. Unauthenticated / wrong-HMAC peer MUST be rejected with zero FD leakage!
	if _, err := app.InheritHitlessListeners(ctx, sockPath, []byte("wrong-secret-0000000000000000000"), 2, 2*time.Second); err == nil {
		t.Fatalf("expected wrong HMAC secret to be rejected by coordinator")
	}

	// 1b. Candidate abort ("ABORT:canary-failed") MUST keep predecessor Gen-1 live!
	abortSess, err := app.InheritHitlessListeners(ctx, sockPath, secret, 2, 3*time.Second)
	if err != nil {
		t.Fatalf("InheritHitlessListeners for abort check: %v", err)
	}
	if err := abortSess.Abort("canary-smoke-check-failed"); err != nil {
		t.Fatalf("abortSess.Abort: %v", err)
	}
	probeResp, err := http.Get("http://" + sharedAddr + "/ping")
	if err != nil {
		t.Fatalf("GET sharedAddr after abort: %v", err)
	}
	probeBody, _ := io.ReadAll(probeResp.Body)
	_ = probeResp.Body.Close()
	if string(probeBody) != "GEN-1" {
		t.Fatalf("expected Gen-1 to remain active after candidate abort, got %q", string(probeBody))
	}

	// 1c. Live zero-drop cutover to Gen-2 while concurrent HTTP clients hammer sharedAddr!
	var stopTraffic atomic.Bool
	var reqErrors atomic.Int64
	var seenGen1, seenGen2 atomic.Int64
	var wg sync.WaitGroup
	httpCli := &http.Client{Timeout: 2 * time.Second}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stopTraffic.Load() {
				r, reqErr := httpCli.Get("http://" + sharedAddr + "/live")
				if reqErr != nil {
					reqErrors.Add(1)
					continue
				}
				b, rErr := io.ReadAll(r.Body)
				_ = r.Body.Close()
				if rErr != nil || r.StatusCode != http.StatusOK {
					reqErrors.Add(1)
					continue
				}
				switch string(b) {
				case "GEN-1":
					seenGen1.Add(1)
				case "GEN-2":
					seenGen2.Add(1)
				default:
					reqErrors.Add(1)
				}
			}
		}()
	}

	for seenGen1.Load() < 10 {
		time.Sleep(5 * time.Millisecond)
	}

	gen2Srv, err := app.NewUnifiedServer(rawunified.WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("NewUnifiedServer gen2: %v", err)
	}
	gen2Srv.HTTP().Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Generation", "2")
		_, _ = io.WriteString(w, "GEN-2")
	})
	gen2Srv.HTTP().Get("/live", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Generation", "2")
		_, _ = io.WriteString(w, "GEN-2")
	})
	defer func() { _ = gen2Srv.Shutdown(ctx) }()

	liveSess, err := app.InheritHitlessListeners(ctx, sockPath, secret, 2, 3*time.Second)
	if err != nil {
		t.Fatalf("InheritHitlessListeners gen2: %v", err)
	}
	if err := liveSess.StartServer(ctx, gen2Srv); err != nil {
		t.Fatalf("liveSess.StartServer(gen2): %v", err)
	}
	if err := liveSess.SignalReady(); err != nil {
		t.Fatalf("liveSess.SignalReady: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for seenGen2.Load() < 15 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	stopTraffic.Store(true)
	wg.Wait()

	if reqErrors.Load() != 0 {
		t.Fatalf("expected 0 dropped HTTP requests across SCM_RIGHTS cutover, got %d errors", reqErrors.Load())
	}
	if seenGen1.Load() == 0 || seenGen2.Load() == 0 {
		t.Fatalf("expected traffic served by both Gen-1 (%d) and Gen-2 (%d)", seenGen1.Load(), seenGen2.Load())
	}

	// Verify /_rawgo/unified/hitless-handoff diagnostic endpoint reflects RejectedAuthAttempts=1, AbortedHandoffs=1, CompletedHandoffs=1!
	hhRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, hhRec, httptest.NewRequest(http.MethodGet, "/_rawgo/unified/hitless-handoff", nil))
	if hhRec.Code != http.StatusOK ||
		!strings.Contains(hhRec.Body.String(), `"completed_handoffs":1`) ||
		!strings.Contains(hhRec.Body.String(), `"aborted_handoffs":1`) ||
		!strings.Contains(hhRec.Body.String(), `"rejected_auth_attempts":1`) {
		t.Fatalf("unexpected /_rawgo/unified/hitless-handoff output: code=%d body=%s", hhRec.Code, hhRec.Body.String())
	}

	// -------------------------------------------------------------------------
	// Part 2: Deploy v0.4.0 RollingCanarySupervisor + Ed25519 Bundle + SLO Gate
	// -------------------------------------------------------------------------
	bundlePub, bundlePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey bundle: %v", err)
	}
	bundleDir := filepath.Join(tmpDir, "signed-bundle")
	if _, err := app.Deploy.SynthesizeOpsBundle(bundleDir, deploy.ProductionBundleSpec{
		ServiceName:       "rawgo-fx-gateway",
		BinaryPath:        "/usr/local/bin/rawgo-fx-gateway",
		SigningPrivateKey: bundlePriv,
	}); err != nil {
		t.Fatalf("SynthesizeOpsBundle: %v", err)
	}

	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer healthSrv.Close()

	var cutoverCommitted, abortedGen uint64
	sup := app.Deploy.NewRollingCanarySupervisor("fx-gateway", 1, deploy.CanaryDriver{
		StartCandidate: func(_ context.Context, _ uint64) error { return nil },
		CommitCutover: func(_ context.Context, gen uint64) error {
			cutoverCommitted = gen
			return nil
		},
		DrainPrevious: func(_ context.Context, _ uint64) error { return nil },
		AbortCandidate: func(_ context.Context, gen uint64, _ string) error {
			abortedGen = gen
			return nil
		},
	})

	goodSamples := make([]deploy.CanaryRequestSample, 20)
	for i := range goodSamples {
		goodSamples[i] = deploy.CanaryRequestSample{Latency: time.Duration(5+i) * time.Millisecond, StatusCode: 200}
	}
	snap2, err := sup.ExecuteRollout(ctx, deploy.CanaryRolloutSpec{
		CandidateGeneration: 2,
		BundleDir:           bundleDir,
		TrustedPublicKey:    bundlePub,
		HTTPReadinessURL:    healthSrv.URL,
		SLOPolicy: deploy.CanarySLOPolicy{
			RequiredHealthyProbes: 2,
			ProbeTimeout:          time.Second,
			MinObservationSamples: 20,
			MaxErrorRateBps:       100,
			MaxP95Latency:         50 * time.Millisecond,
			MaxP99Latency:         100 * time.Millisecond,
		},
		Samples: goodSamples,
	})
	if err != nil || snap2.State != deploy.CanaryStatePromoted || snap2.ActiveGeneration != 2 || cutoverCommitted != 2 {
		t.Fatalf("expected generation 2 promotion, err=%v snap=%+v", err, snap2)
	}

	// Candidate Generation 3 breaches p99 latency SLO -> automatic rollback keeps ActiveGeneration == 2!
	badSamples := make([]deploy.CanaryRequestSample, 20)
	for i := range badSamples {
		lat := 10 * time.Millisecond
		if i == 19 {
			lat = 450 * time.Millisecond // p99 breach!
		}
		badSamples[i] = deploy.CanaryRequestSample{Latency: lat, StatusCode: 200}
	}
	snap3, err := sup.ExecuteRollout(ctx, deploy.CanaryRolloutSpec{
		CandidateGeneration: 3,
		BundleDir:           bundleDir,
		TrustedPublicKey:    bundlePub,
		HTTPReadinessURL:    healthSrv.URL,
		SLOPolicy: deploy.CanarySLOPolicy{
			RequiredHealthyProbes: 1,
			ProbeTimeout:          time.Second,
			MinObservationSamples: 20,
			MaxErrorRateBps:       100,
			MaxP95Latency:         150 * time.Millisecond,
			MaxP99Latency:         200 * time.Millisecond,
		},
		Samples: badSamples,
	})
	if !errors.Is(err, deploy.ErrCanarySLOBreach) || snap3.State != deploy.CanaryStateRolledBack || snap3.ActiveGeneration != 2 || abortedGen != 3 {
		t.Fatalf("expected ErrCanarySLOBreach rollback preserving generation 2, got err=%v snap=%+v aborted=%d", err, snap3, abortedGen)
	}

	// Verify /api/deploy/canary/evaluate and /_rawgo/deploy/canary/supervisor endpoints!
	evalPayload, _ := json.Marshal(map[string]any{
		"samples": goodSamples,
	})
	evalRec := postJSONToRouter(app, "/api/deploy/canary/evaluate", evalPayload)
	if evalRec.Code != http.StatusOK || !strings.Contains(evalRec.Body.String(), `"passed":true`) {
		t.Fatalf("POST /api/deploy/canary/evaluate failed: code=%d body=%s", evalRec.Code, evalRec.Body.String())
	}

	supRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, supRec, httptest.NewRequest(http.MethodGet, "/_rawgo/deploy/canary/supervisor?service_name=fx-gateway", nil))
	if supRec.Code != http.StatusOK ||
		!strings.Contains(supRec.Body.String(), `"active_generation":2`) ||
		!strings.Contains(supRec.Body.String(), `"promoted_count":1`) ||
		!strings.Contains(supRec.Body.String(), `"rollback_count":1`) {
		t.Fatalf("GET /_rawgo/deploy/canary/supervisor failed: code=%d body=%s", supRec.Code, supRec.Body.String())
	}
}

func postJSONToRouter(app *App, path string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if app != nil && app.TokenSigner != nil {
		if tok, err := app.TokenSigner.Sign("mvc-test-operator", time.Hour, nil); err == nil {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	return rec
}

func writeTestFIDOAttestationCAPEM(t *testing.T, dir, aaguidUUID string, now time.Time) (string, []byte, []byte, *ecdsa.PrivateKey) {
	t.Helper()
	rootPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey root: %v", err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(101),
		Subject:               pkix.Name{CommonName: "RawGo MVC FIDO Root CA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            2,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootPriv.PublicKey, rootPriv)
	if err != nil {
		t.Fatalf("CreateCertificate root: %v", err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)

	pemPath := filepath.Join(dir, "fido_root_ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	if err := os.WriteFile(pemPath, pemBytes, 0o600); err != nil {
		t.Fatalf("WriteFile fido_root_ca.pem: %v", err)
	}

	interPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	interTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(102),
		Subject:               pkix.Name{CommonName: "RawGo MVC FIDO SubCA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-12 * time.Hour),
		NotAfter:              now.Add(12 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interPriv.PublicKey, rootPriv)
	if err != nil {
		t.Fatalf("CreateCertificate inter: %v", err)
	}
	interCert, _ := x509.ParseCertificate(interDER)

	leafPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	aaguidRaw, err := hex.DecodeString(strings.ReplaceAll(aaguidUUID, "-", ""))
	if err != nil || len(aaguidRaw) != 16 {
		t.Fatalf("invalid test AAGUID %q", aaguidUUID)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(103),
		Subject:               pkix.Name{CommonName: "RawGo Hardware Token", OrganizationalUnit: []string{"Authenticator Attestation"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  false,
		ExtraExtensions: []pkix.Extension{
			{
				Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4},
				Critical: false,
				Value:    append([]byte{0x04, 0x10}, aaguidRaw...),
			},
		},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, &leafPriv.PublicKey, interPriv)
	if err != nil {
		t.Fatalf("CreateCertificate leaf: %v", err)
	}
	return pemPath, interDER, leafDER, leafPriv
}

func encodeTestP256COSEKey(t *testing.T, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	raw, err := auth.EncodeCBOR(map[int64]any{
		1:  int64(2),          // kty: EC2
		3:  auth.COSEAlgES256, // alg: ES256 (-7)
		-1: int64(1),          // crv: P-256
		-2: xBytes,
		-3: yBytes,
	})
	if err != nil {
		t.Fatalf("EncodeCBOR COSE key: %v", err)
	}
	return raw
}

func buildTestWebAuthnAuthData(rpID, aaguidUUID string, credID, cosePub []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	aaguidBytes, _ := hex.DecodeString(strings.ReplaceAll(aaguidUUID, "-", ""))
	var buf bytes.Buffer
	buf.Write(rpHash[:])
	buf.WriteByte(auth.AuthDataFlagUP | auth.AuthDataFlagUV | auth.AuthDataFlagAT)
	var signCount [4]byte
	binary.BigEndian.PutUint32(signCount[:], 1)
	buf.Write(signCount[:])
	buf.Write(aaguidBytes)
	var credLen [2]byte
	binary.BigEndian.PutUint16(credLen[:], uint16(len(credID)))
	buf.Write(credLen[:])
	buf.Write(credID)
	buf.Write(cosePub)
	return buf.Bytes()
}
