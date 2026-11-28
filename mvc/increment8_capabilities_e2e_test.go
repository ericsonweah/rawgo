package mvc

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestIncrement8WorkflowA_SQLiteChangesetEncryptionAndUpdateFrom(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment8-sqlite-v0100")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment8-sqlite-v0100-secret-32b!")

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

	// 1. Verify IntegratedPrimitives() & GET /_rawgo/sqlite/status report v0.10.0 capabilities.
	integrated := make(map[string]string)
	for _, p := range IntegratedPrimitives() {
		integrated[p.Name] = p.Version
	}
	if integrated["sqlite"] != "v0.17.1" || sqlite.Version == "" ||
		integrated["auth"] != "v0.16.1" ||
		integrated["ledger"] != "v0.14.0" ||
		integrated["unified"] != "v0.12.1" || rawunified.Version == "" ||
		integrated["deploy"] != "v0.7.1" || deploy.Version == "" {
		t.Fatalf("unexpected IntegratedPrimitives versions: %+v", integrated)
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
		statusBody["session_changeset_supported"] != true ||
		statusBody["aes256gcm_page_encryption_supported"] != true ||
		statusBody["update_from_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %+v", statusBody)
	}

	// 2. Verify PostgreSQL / SQLite 3.33+ UPDATE ... FROM ... RETURNING + Session Changeset / Patchset Replication.
	primaryPath := filepath.Join(tmpDir, "primary_v0100.sqlite")
	replicaPath := filepath.Join(tmpDir, "replica_v0100.sqlite")

	primaryEng, err := app.SQLite.OpenEngine(primaryPath)
	if err != nil {
		t.Fatalf("OpenEngine(primary): %v", err)
	}
	replicaEng, err := app.SQLite.OpenEngine(replicaPath)
	if err != nil {
		t.Fatalf("OpenEngine(replica): %v", err)
	}

	const schemaSQL = `
		PRAGMA journal_mode = WAL;
		CREATE TABLE margin_accounts (
			acct_id TEXT PRIMARY KEY,
			custodian_bic TEXT NOT NULL,
			posted_minor INTEGER NOT NULL,
			tier_code TEXT NOT NULL
		);
		CREATE TABLE simm_adjustments (
			tier_code TEXT PRIMARY KEY,
			delta_bps INTEGER NOT NULL
		);
		INSERT INTO margin_accounts VALUES
			('UMR-USD-01', 'IRVTUS3NXXX', 1000000, 'PHASE5'),
			('UMR-EUR-02', 'PARBFRPPXXX', 2000000, 'PHASE6'),
			('UMR-GBP-03', 'HSBCGB2LXXX', 1500000, 'LEGACY');
		INSERT INTO simm_adjustments VALUES ('PHASE5', 250), ('PHASE6', 400);
	`
	if _, err := primaryEng.Exec(ctx, schemaSQL); err != nil {
		t.Fatalf("primary schema setup: %v", err)
	}
	if _, err := replicaEng.Exec(ctx, schemaSQL); err != nil {
		t.Fatalf("replica schema setup: %v", err)
	}

	sess, err := app.SQLite.StartSession(primaryPath, "margin_accounts")
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Execute UPDATE ... FROM ... RETURNING + SAVEPOINT rollback test (rolled-back insert must NOT appear in changeset!)
	updQR, err := primaryEng.Query(ctx, `
		UPDATE margin_accounts AS m
		SET posted_minor = m.posted_minor + ((m.posted_minor * s.delta_bps) / 10000)
		FROM simm_adjustments AS s
		WHERE s.tier_code = m.tier_code
		RETURNING m.acct_id, m.posted_minor
	`)
	if err != nil {
		t.Fatalf("UPDATE ... FROM ... RETURNING: %v", err)
	}
	if len(updQR.Rows) != 2 {
		t.Fatalf("expected 2 updated rows from UPDATE ... FROM, got %d", len(updQR.Rows))
	}

	if _, err := primaryEng.Exec(ctx, `
		BEGIN;
		INSERT INTO margin_accounts VALUES ('UMR-JPY-04', 'BOTKJPJTXXX', 50000000, 'PHASE6');
		SAVEPOINT sp_transient;
		INSERT INTO margin_accounts VALUES ('UMR-ROLLEDBACK', 'IRVTUS3NXXX', 999999, 'PHASE5');
		DELETE FROM margin_accounts WHERE acct_id = 'UMR-GBP-03';
		ROLLBACK TO sp_transient;
		RELEASE sp_transient;
		DELETE FROM margin_accounts WHERE acct_id = 'UMR-GBP-03';
		COMMIT;
	`); err != nil {
		t.Fatalf("SAVEPOINT session DML: %v", err)
	}

	csBytes, err := sess.Changeset()
	if err != nil {
		t.Fatalf("sess.Changeset: %v", err)
	}
	psBytes, err := sess.Patchset()
	if err != nil {
		t.Fatalf("sess.Patchset: %v", err)
	}
	if len(psBytes) >= len(csBytes) {
		t.Fatalf("expected compact RGP1 patchset (%d B) < full RGC1 changeset (%d B)", len(psBytes), len(csBytes))
	}

	// Verify /api/sqlite/changeset/inspect & /api/sqlite/changeset/apply HTTP endpoints (with Authorization header)
	inspectPayload, _ := json.Marshal(map[string]any{
		"changeset_b64": base64.StdEncoding.EncodeToString(csBytes),
	})
	inspectReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/changeset/inspect", bytes.NewReader(inspectPayload))
	inspectReq.Header.Set("Content-Type", "application/json")
	inspectRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, inspectRec, inspectReq)
	if inspectRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/changeset/inspect code=%d body=%s", inspectRec.Code, inspectRec.Body.String())
	}
	if strings.Contains(inspectRec.Body.String(), "UMR-ROLLEDBACK") {
		t.Fatalf("rolled-back SAVEPOINT row leaked into changeset: %s", inspectRec.Body.String())
	}

	// Introduce a divergent local edit on replica ('UMR-USD-01' posted_minor = 1111111) to test ConflictAbort vs ConflictReplace!
	if _, err := replicaEng.Exec(ctx, `UPDATE margin_accounts SET posted_minor = 1111111 WHERE acct_id = 'UMR-USD-01'`); err != nil {
		t.Fatalf("seed replica conflict: %v", err)
	}

	abortPayload, _ := json.Marshal(map[string]any{
		"database":        replicaPath,
		"changeset_b64":   base64.StdEncoding.EncodeToString(csBytes),
		"conflict_policy": "abort",
	})
	abortReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/changeset/apply", bytes.NewReader(abortPayload))
	abortReq.Header.Set("Content-Type", "application/json")
	abortRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, abortRec, abortReq)
	if abortRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on ConflictAbort, got %d (%s)", abortRec.Code, abortRec.Body.String())
	}

	replacePayload, _ := json.Marshal(map[string]any{
		"database":        replicaPath,
		"changeset_b64":   base64.StdEncoding.EncodeToString(csBytes),
		"conflict_policy": "replace",
	})
	replaceReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/changeset/apply", bytes.NewReader(replacePayload))
	replaceReq.Header.Set("Content-Type", "application/json")
	replaceRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, replaceRec, replaceReq)
	if replaceRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/changeset/apply (replace) code=%d body=%s", replaceRec.Code, replaceRec.Body.String())
	}

	// Primary and replica must now match row-for-row!
	pRows, _ := primaryEng.Query(ctx, `SELECT acct_id, posted_minor FROM margin_accounts ORDER BY acct_id`)
	rRows, _ := replicaEng.Query(ctx, `SELECT acct_id, posted_minor FROM margin_accounts ORDER BY acct_id`)
	if fmt.Sprintf("%+v", pRows.Rows) != fmt.Sprintf("%+v", rRows.Rows) {
		t.Fatalf("replica state diverged after ConflictReplace: primary=%+v replica=%+v", pRows.Rows, rRows.Rows)
	}

	// 3. Verify AES-256-GCM + HKDF-SHA-256 Encrypted Pages, PRAGMA rekey, Bit-Flip Tamper Rejection & Plaintext Rekey Interop!
	encPath := filepath.Join(tmpDir, "vault_encrypted.sqlite")
	key1 := make([]byte, 32)
	key2 := make([]byte, 32)
	_, _ = rand.Read(key1)
	_, _ = rand.Read(key2)
	key2Hex := hex.EncodeToString(key2)

	encEng, err := app.SQLite.OpenEncryptedEngine(encPath, key1)
	if err != nil {
		t.Fatalf("OpenEncryptedEngine: %v", err)
	}
	secretMarker := "TOP_SECRET_UMR_CUSTODIAN_KEY_MATERIAL_2026"
	if _, err := encEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE vault_items (id INTEGER PRIMARY KEY, label TEXT NOT NULL);
		INSERT INTO vault_items (id, label) VALUES (1, ?), (2, ?);
	`, secretMarker, strings.Repeat("PAD-", 600)); err != nil {
		t.Fatalf("encrypted insert: %v", err)
	}

	cStatus, err := app.SQLite.CipherStatus(ctx, encPath)
	if err != nil || cStatus["encrypted"] != int64(1) || cStatus["cipher"] != "aes-256-gcm-hkdf-sha256" {
		t.Fatalf("unexpected CipherStatus: %+v err=%v", cStatus, err)
	}

	// Raw on-disk DB & WAL files must contain zero plaintext secretMarker or "SQLite format 3"!
	rawDiskBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatalf("ReadFile(encPath): %v", err)
	}
	if bytes.Contains(rawDiskBytes, []byte(secretMarker)) || bytes.HasPrefix(rawDiskBytes, []byte("SQLite format 3")) {
		t.Fatalf("encrypted database leaked plaintext header or payload on disk")
	}

	// Online key rotation K1 -> K2 via POST /api/sqlite/cipher/rekey
	rekeyBody, _ := json.Marshal(map[string]any{
		"database": encPath,
		"hex_key":  key2Hex,
	})
	rekeyReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/cipher/rekey", bytes.NewReader(rekeyBody))
	rekeyReq.Header.Set("Content-Type", "application/json")
	rekeyRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rekeyRec, rekeyReq)
	if rekeyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/cipher/rekey code=%d body=%s", rekeyRec.Code, rekeyRec.Body.String())
	}

	// Copy rotated DB and flip 1 bit on page 2 to prove AEAD authentication tag rejects tampering!
	tamperedPath := filepath.Join(tmpDir, "tampered_encrypted.sqlite")
	rotatedBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatalf("ReadFile rotated encPath: %v", err)
	}
	tamperedBytes := append([]byte(nil), rotatedBytes...)
	tamperedBytes[len(tamperedBytes)-64] ^= 0x01
	if err := os.WriteFile(tamperedPath, tamperedBytes, 0o600); err != nil {
		t.Fatalf("WriteFile tamperedPath: %v", err)
	}
	tamperedEng, tErr := sqlite.OpenEncrypted(tamperedPath, key2)
	if tErr == nil {
		_, qErr := tamperedEng.Query(ctx, `SELECT label FROM vault_items WHERE id = 1`)
		_ = tamperedEng.Close()
		if qErr == nil {
			t.Fatalf("expected AES-256-GCM authentication failure on bit-flipped ciphertext page")
		}
	}

	// Decrypt online back to standard SQLite3 format (`new_hex_key: ""`) and verify with /usr/bin/sqlite3!
	if err := app.SQLite.Rekey(ctx, encPath, ""); err != nil {
		t.Fatalf("Rekey back to plaintext: %v", err)
	}
	_, _ = encEng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	if bin, bErr := exec.LookPath("sqlite3"); bErr == nil {
		out, cErr := exec.Command(bin, encPath, "PRAGMA integrity_check; SELECT label FROM vault_items WHERE id = 1;").CombinedOutput()
		if cErr != nil || !strings.Contains(string(out), "ok") || !strings.Contains(string(out), secretMarker) {
			t.Fatalf("/usr/bin/sqlite3 check after decrypt rekey failed: err=%v out=%s", cErr, string(out))
		}
	}
}

func TestIncrement8WorkflowB_MDOCStatusListAndStepUpBrowserInterop(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var app *App
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment8-auth-v090")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment8-auth-v090-secret-key-32b!")
	cfg.Set("OAUTH_ISSUER", srv.URL)
	cfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")

	var err error
	app, err = New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Register step-up protected high-value wire endpoint
	app.Router.Post("/api/increment8/wire-stepup", func(w http.ResponseWriter, r *http.Request) {
		info, _ := StepUpTokenFromContext(r.Context())
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"subject":   info.Subject,
			"acr":       info.ACR,
			"auth_time": info.AuthTime.Unix(),
		})
	}, app.RequireStepUpAuth(auth.StepUpPolicy{
		Realm:             "treasury-wires",
		RequiredACRValues: []string{auth.ACRPhishingResistantHardware},
		MaxAge:            5 * time.Minute,
		Scope:             "openid payments:wire",
	}))

	// 1. Register 2-bit IETF statuslist+jwt (`GET /oauth/statuslist/mdl-1`) & issue ISO/IEC 18013-5 mso_mdoc at idx=19.
	_, statusURI, err := app.RegisterCredentialStatusList("mdl-1", 1024, 2)
	if err != nil {
		t.Fatalf("RegisterCredentialStatusList: %v", err)
	}

	holderPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(holderPriv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}

	_, mdocB64, err := app.IssueMDOC(auth.MDOCIssueOptions{
		DocType:         auth.MDOCDefaultDocTypeMDL,
		DevicePublicKey: &holderPriv.PublicKey,
		Status:          &auth.StatusListReference{URI: statusURI, Idx: 19},
		NameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"family_name":      "Vance",
				"given_name":       "Elena",
				"age_over_21":      true,
				"resident_address": "SECRET_RESIDENT_ADDRESS_DO_NOT_DISCLOSE",
				"portrait":         []byte{0xde, 0xad, 0xbe, 0xef},
			},
		},
	})
	if err != nil {
		t.Fatalf("app.IssueMDOC: %v", err)
	}

	// 2. Create OpenID4VP 1.0 DCQL request (`format: "mso_mdoc"`, `direct_post.jwt`) via POST /oauth/vp/request.
	dcqlPayload, _ := json.Marshal(map[string]any{
		"response_mode":       auth.VPResponseModeDirectPostJWT,
		"sign_request_object": true,
		"dcql_query": map[string]any{
			"credentials": []map[string]any{
				{
					"id":     "dealer_mdl",
					"format": auth.CredentialFormatMSOMDoc,
					"meta": map[string]any{
						"doctype_value": auth.MDOCDefaultDocTypeMDL,
					},
					"claims": []map[string]any{
						{"path": []any{auth.MDOCDefaultNamespaceMDL, "family_name"}},
						{"path": []any{auth.MDOCDefaultNamespaceMDL, "age_over_21"}},
					},
				},
			},
		},
	})
	vpReqHTTP, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/vp/request", bytes.NewReader(dcqlPayload))
	vpReqHTTP.Header.Set("Content-Type", "application/json")
	vpReqHTTP.Header.Set("Authorization", "Bearer internal-verifier")
	vpReqResp, err := http.DefaultClient.Do(vpReqHTTP)
	if err != nil {
		t.Fatalf("POST /oauth/vp/request: %v", err)
	}
	var vpCreated struct {
		RequestID     string         `json:"request_id"`
		Nonce         string         `json:"nonce"`
		ResponseURI   string         `json:"response_uri"`
		ClientID      string         `json:"client_id"`
		VerifierJWKS  map[string]any `json:"client_metadata"`
		Authorization map[string]any `json:"authorization_request"`
	}
	rawVPCreated, _ := io.ReadAll(vpReqResp.Body)
	_ = vpReqResp.Body.Close()
	if vpReqResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /oauth/vp/request status=%d body=%s", vpReqResp.StatusCode, string(rawVPCreated))
	}
	var vpFull map[string]any
	_ = json.Unmarshal(rawVPCreated, &vpFull)
	_ = json.Unmarshal(rawVPCreated, &vpCreated)
	reqID, _ := vpFull["request_id"].(string)
	clientID, _ := vpFull["client_id"].(string)
	responseURI, _ := vpFull["response_uri"].(string)
	nonce, _ := vpFull["nonce"].(string)
	stateVal, _ := vpFull["state"].(string)
	clientMeta, _ := vpFull["client_metadata"].(map[string]any)
	jwksObj, _ := clientMeta["jwks"].(map[string]any)
	jwksKeys, _ := jwksObj["keys"].([]any)
	var encPubJWK map[string]any
	for _, k := range jwksKeys {
		if km, ok := k.(map[string]any); ok && km["use"] == "enc" && km["kty"] == "EC" {
			encPubJWK = km
			break
		}
	}
	if encPubJWK == nil {
		t.Fatalf("expected verifier encryption JWK in OpenID4VP client_metadata: %s", string(rawVPCreated))
	}

	// 3. Seed an account + OAuth client to exercise RFC 9470 Step-Up Authentication (password ACR -> hardware passkey ACR).
	pwHash, _ := app.Auth.Hasher().HashContext(ctx, "DealerPass!2026")
	_ = app.Auth.Store().CreateAccount(ctx, &auth.Account{
		ID:            "dealer-stepup-1",
		Email:         "dealer@rawgo.example",
		EmailVerified: true,
		DisplayName:   "Elena Vance",
		PasswordHash:  pwHash,
		Status:        auth.StatusActive,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})
	redirectURI := "http://127.0.0.1:19876/cb"
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "stepup-spa",
		Public:            true,
		RedirectURIs:      []string{redirectURI},
		AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode},
		AllowedScopes:     []string{"openid", "payments:wire"},
	}); err != nil {
		t.Fatalf("RegisterClient(stepup-spa): %v", err)
	}

	mintStepUpToken := func(acr string) string {
		t.Helper()
		verifier := "stepup-pkce-verifier-0123456789abcdef0123456789abcdef"
		challenge := auth.ComputePKCES256Challenge(verifier)
		parForm := url.Values{
			"client_id":             {"stepup-spa"},
			"response_type":         {"code"},
			"redirect_uri":          {redirectURI},
			"scope":                 {"openid payments:wire"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
			"acr_values":            {acr},
			"max_age":               {"300"},
			"state":                 {"st-" + acr},
		}
		parReq := httptest.NewRequest(http.MethodPost, "/oauth/par", strings.NewReader(parForm.Encode()))
		parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		parRec := httptest.NewRecorder()
		app.Router.ServeHTTP(parRec, parReq)
		if parRec.Code != http.StatusCreated {
			t.Fatalf("POST /oauth/par (%s) code=%d body=%s", acr, parRec.Code, parRec.Body.String())
		}
		var parOut struct {
			RequestURI string `json:"request_uri"`
		}
		_ = json.Unmarshal(parRec.Body.Bytes(), &parOut)

		method := auth.MethodPassword
		assurance := auth.AssuranceAAL1
		if acr == auth.ACRPhishingResistantHardware {
			method = auth.MethodPasskey
			assurance = auth.AssuranceAAL2
		}
		authURL := "/oauth/authorize?client_id=stepup-spa&request_uri=" + url.QueryEscape(parOut.RequestURI)
		authReq := httptest.NewRequest(http.MethodGet, authURL, nil)
		authCtx := auth.WithPrincipal(authReq.Context(), &auth.Principal{
			AccountID:       "dealer-stepup-1",
			TenantID:        "default",
			Method:          method,
			Assurance:       assurance,
			AuthenticatedAt: time.Now().UTC(),
		})
		authRec := httptest.NewRecorder()
		app.OAuth2Server.AuthorizeHandler().ServeHTTP(authRec, authReq.WithContext(authCtx))
		if authRec.Code != http.StatusFound {
			t.Fatalf("AuthorizeHandler (%s) code=%d body=%s", acr, authRec.Code, authRec.Body.String())
		}
		loc, _ := url.Parse(authRec.Header().Get("Location"))
		code := loc.Query().Get("code")

		tokForm := url.Values{
			"grant_type":    {auth.GrantTypeAuthorizationCode},
			"client_id":     {"stepup-spa"},
			"code":          {code},
			"redirect_uri":  {redirectURI},
			"code_verifier": {verifier},
		}
		tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
		tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		tokRec := httptest.NewRecorder()
		app.Router.ServeHTTP(tokRec, tokReq)
		if tokRec.Code != http.StatusOK {
			t.Fatalf("POST /oauth/token (%s) code=%d body=%s", acr, tokRec.Code, tokRec.Body.String())
		}
		var tokOut struct {
			AccessToken string `json:"access_token"`
		}
		_ = json.Unmarshal(tokRec.Body.Bytes(), &tokOut)
		return tokOut.AccessToken
	}

	lowACRToken := mintStepUpToken(auth.ACRPassword)
	highACRToken := mintStepUpToken(auth.ACRPhishingResistantHardware)

	nodeBin, nodeErr := exec.LookPath("node")
	if os.Getenv("RAWGO_SKIP_NODE") != "1" && nodeErr == nil {
		feAuthIndex, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "index.js"))
		scriptPath := filepath.Join(tmpDir, "interop_v090.mjs")
		scriptSrc := fmt.Sprintf(`
import assert from 'node:assert/strict';
import {
  ACR_PHISHING_RESISTANT_HARDWARE,
  CREDENTIAL_FORMAT_MSO_MDOC,
  MDOC_DEFAULT_NAMESPACE_MDL,
  MDOC_DOCTYPE_MDL,
  OPENID4VP_MODE_DIRECT_POST_JWT,
  STATUS_VALID,
  buildVPAuthorizationResponse,
  decodeStatusListJWT,
  evaluateDCQLQuery,
  fetchWithStepUpAuth,
  getStatusAtIndex,
  parseMDOC,
} from %q;

const baseURL = process.env.BASE_URL;
const statusURI = process.env.STATUS_URI;
const mdocB64 = process.env.MDOC_B64;
const pkcs8Hex = process.env.HOLDER_PKCS8_HEX;
const encPubJWK = JSON.parse(process.env.ENC_PUB_JWK);
const dcqlQuery = JSON.parse(process.env.DCQL_QUERY);
const clientId = process.env.CLIENT_ID;
const responseUri = process.env.RESPONSE_URI;
const nonce = process.env.NONCE;
const stateVal = process.env.STATE_VAL;
let activeToken = process.env.LOW_ACR_TOKEN;
const highToken = process.env.HIGH_ACR_TOKEN;

// 1. Live GET /oauth/statuslist/mdl-1 & zlib statuslist+jwt decode
const slResp = await fetch(statusURI);
assert.equal(slResp.status, 200);
assert.ok(slResp.headers.get('content-type').includes('application/statuslist+jwt'));
const slJWT = await slResp.text();
const decodedSL = await decodeStatusListJWT(slJWT);
assert.equal(decodedSL.bits, 2);
assert.equal(getStatusAtIndex(decodedSL, 19), STATUS_VALID);

// 2. Evaluate DCQL for mso_mdoc & build direct_post.jwt JWE + COSE_Sign1 DeviceResponse bound to OpenID4VPHandover SessionTranscript
const parsedMDOC = parseMDOC(mdocB64);
const dcqlEval = evaluateDCQLQuery(dcqlQuery, [parsedMDOC]);
assert.equal(dcqlEval.satisfied, true, 'DCQL must match issued mso_mdoc');

const pkcs8Bytes = Uint8Array.from(Buffer.from(pkcs8Hex, 'hex'));
const devicePrivKey = await crypto.subtle.importKey(
  'pkcs8',
  pkcs8Bytes,
  { name: 'ECDSA', namedCurve: 'P-256' },
  false,
  ['sign'],
);

const builtVP = await buildVPAuthorizationResponse({
  request: {
    response_type: 'vp_token',
    response_mode: OPENID4VP_MODE_DIRECT_POST_JWT,
    client_id: clientId,
    response_uri: responseUri,
    nonce,
    state: stateVal,
    dcql_query: dcqlQuery,
    client_metadata: { jwks: { keys: [encPubJWK] } },
  },
  credentialsByQueryId: {
    dealer_mdl: {
      mdoc: mdocB64,
      devicePrivateKey: devicePrivKey,
      alg: 'ES256',
    },
  },
});
const vpPost = await fetch(responseUri, {
  method: 'POST',
  headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
  body: new URLSearchParams({ response: builtVP.response }).toString(),
});
assert.equal(vpPost.status, 200, 'OpenID4VP direct_post.jwt mso_mdoc submission failed: ' + (await vpPost.text()));

// 3. Live RFC 9470 fetchWithStepUpAuth auto-elevation (401 insufficient_user_authentication -> step-up -> 200 OK)
let stepUpTriggers = 0;
const wireResp = await fetchWithStepUpAuth(
  baseURL + '/api/increment8/wire-stepup',
  {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ wire_amount_minor: 5000000 }),
  },
  {
    getToken: () => activeToken,
    onStepUpChallenge: async (challenge) => {
      stepUpTriggers++;
      assert.equal(challenge.error, 'insufficient_user_authentication');
      assert.ok(challenge.acrValues.includes(ACR_PHISHING_RESISTANT_HARDWARE));
      assert.equal(challenge.maxAge, 300);
      activeToken = highToken;
      return activeToken;
    },
  },
);
assert.equal(wireResp.status, 200);
assert.equal(stepUpTriggers, 1);
const wireJSON = await wireResp.json();
assert.equal(wireJSON.ok, true);
assert.equal(wireJSON.acr, ACR_PHISHING_RESISTANT_HARDWARE);
console.log('NODE_MDOC_STATUSLIST_STEPUP_OK');
`, feAuthIndex)
		if err := os.WriteFile(scriptPath, []byte(scriptSrc), 0o600); err != nil {
			t.Fatalf("WriteFile script: %v", err)
		}
		encPubJSON, _ := json.Marshal(encPubJWK)
		dcqlJSON, _ := json.Marshal(vpFull["dcql_query"])

		cmd := exec.CommandContext(ctx, nodeBin, scriptPath)
		cmd.Env = append(os.Environ(),
			"BASE_URL="+srv.URL,
			"STATUS_URI="+statusURI,
			"MDOC_B64="+mdocB64,
			"HOLDER_PKCS8_HEX="+hex.EncodeToString(pkcs8Bytes),
			"ENC_PUB_JWK="+string(encPubJSON),
			"DCQL_QUERY="+string(dcqlJSON),
			"CLIENT_ID="+clientID,
			"RESPONSE_URI="+responseURI,
			"NONCE="+nonce,
			"STATE_VAL="+stateVal,
			"LOW_ACR_TOKEN="+lowACRToken,
			"HIGH_ACR_TOKEN="+highACRToken,
		)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "NODE_MDOC_STATUSLIST_STEPUP_OK") {
			t.Fatalf("Node ESM interop failed: err=%v\n%s", err, string(out))
		}
	} else {
		// Pure-Go fallback when RAWGO_SKIP_NODE=1
		jwkThumbB64, _ := auth.ComputeJWKThumbprintSHA256(encPubJWK)
		jwkThumbBytes, _ := base64.RawURLEncoding.DecodeString(jwkThumbB64)
		vpTokenB64, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
			MDOC:          mdocB64,
			DeviceSigner:  holderPriv,
			ClientID:      clientID,
			ResponseURI:   responseURI,
			Nonce:         nonce,
			JWKThumbprint: jwkThumbBytes,
			SelectiveClaims: map[string][]string{
				auth.MDOCDefaultNamespaceMDL: {"family_name", "age_over_21"},
			},
		})
		if err != nil {
			t.Fatalf("pure-Go CreateMDOCDevicePresentation: %v", err)
		}
		xb, _ := base64.RawURLEncoding.DecodeString(fmt.Sprint(encPubJWK["x"]))
		yb, _ := base64.RawURLEncoding.DecodeString(fmt.Sprint(encPubJWK["y"]))
		uncompressed := append(append([]byte{0x04}, xb...), yb...)
		ecdhPub, err := ecdh.P256().NewPublicKey(uncompressed)
		if err != nil {
			t.Fatalf("ecdh.P256().NewPublicKey: %v", err)
		}
		jweResp, err := auth.EncryptVPAuthorizationResponseJWE(
			auth.VPAuthorizationResponsePayload{
				VPToken: map[string]any{"dealer_mdl": vpTokenB64},
				State:   stateVal,
			},
			auth.JWEKeyMaterial{
				KID:           fmt.Sprint(encPubJWK["kid"]),
				Alg:           auth.JWEAlgECDHESA256KW,
				Use:           "enc",
				ECDHPublicKey: ecdhPub,
			},
			auth.JWEAlgECDHESA256KW,
			auth.JWEEncA256GCM,
		)
		if err != nil {
			t.Fatalf("EncryptVPResponseJWE: %v", err)
		}
		respPost, err := http.PostForm(responseURI, url.Values{"response": {jweResp}})
		if err != nil || respPost.StatusCode != http.StatusOK {
			t.Fatalf("POST /oauth/vp/response pure-Go fallback failed: resp=%+v err=%v", respPost, err)
		}
		_ = respPost.Body.Close()

		// Verify pure-Go RFC 9470 Step-Up 401 -> 200
		r1, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/increment8/wire-stepup", strings.NewReader(`{}`))
		r1.Header.Set("Authorization", "Bearer "+lowACRToken)
		resp1, err := http.DefaultClient.Do(r1)
		if err != nil {
			t.Fatalf("step-up r1: %v", err)
		}
		_ = resp1.Body.Close()
		ch, cOK := auth.ParseWWWAuthenticateStepUp(resp1.Header.Get("WWW-Authenticate"))
		if resp1.StatusCode != http.StatusUnauthorized || !cOK || ch.Error != auth.ErrCodeInsufficientUserAuthentication {
			t.Fatalf("expected RFC 9470 challenge, got code=%d ch=%+v ok=%v", resp1.StatusCode, ch, cOK)
		}
		r2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/increment8/wire-stepup", strings.NewReader(`{}`))
		r2.Header.Set("Authorization", "Bearer "+highACRToken)
		resp2, err := http.DefaultClient.Do(r2)
		if err != nil || resp2.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK with hardware ACR token, got resp=%+v err=%v", resp2, err)
		}
		_ = resp2.Body.Close()
	}

	// Verify OpenID4VP polling result confirms disclosed claims and zero leakage of undisclosed claims!
	vpPollReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/oauth/vp/result?id="+url.QueryEscape(reqID), nil)
	vpPollResp, err := http.DefaultClient.Do(vpPollReq)
	if err != nil {
		t.Fatalf("GET /oauth/vp/result: %v", err)
	}
	vpPollRaw, _ := io.ReadAll(vpPollResp.Body)
	_ = vpPollResp.Body.Close()
	if vpPollResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(vpPollRaw), `"Vance"`) ||
		strings.Contains(string(vpPollRaw), "SECRET_RESIDENT_ADDRESS_DO_NOT_DISCLOSE") {
		t.Fatalf("unexpected OpenID4VP mso_mdoc result: %d %s", vpPollResp.StatusCode, string(vpPollRaw))
	}

	// 4. Flip credential status at idx=19 to StatusSuspended (2) and StatusInvalid (1) and prove immediate rejection!
	freshPres, err := auth.CreateMDOCDevicePresentation(auth.MDOCPresentationOptions{
		MDOC:         mdocB64,
		DeviceSigner: holderPriv,
		ClientID:     "https://verifier.rawgo.local",
		ResponseURI:  "https://verifier.rawgo.local/cb",
		Nonce:        "revocation-check-nonce",
		SelectiveClaims: map[string][]string{
			auth.MDOCDefaultNamespaceMDL: {"family_name"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation(revocation): %v", err)
	}
	if err := app.UpdateCredentialStatus("mdl-1", 19, auth.StatusSuspended); err != nil {
		t.Fatalf("UpdateCredentialStatus(StatusSuspended): %v", err)
	}
	_, suspErr := app.VerifyMDOCPresentation(freshPres, auth.MDOCVerifyOptions{
		ExpectedDocType: auth.MDOCDefaultDocTypeMDL,
		ClientID:        "https://verifier.rawgo.local",
		ResponseURI:     "https://verifier.rawgo.local/cb",
		Nonce:           "revocation-check-nonce",
	})
	if !errors.Is(suspErr, auth.ErrCredentialSuspended) {
		t.Fatalf("expected ErrCredentialSuspended on suspended mdoc, got %v", suspErr)
	}

	if err := app.UpdateCredentialStatus("mdl-1", 19, auth.StatusInvalid); err != nil {
		t.Fatalf("UpdateCredentialStatus(StatusInvalid): %v", err)
	}
	_, revErr := app.VerifyMDOCPresentation(freshPres, auth.MDOCVerifyOptions{
		ExpectedDocType: auth.MDOCDefaultDocTypeMDL,
		ClientID:        "https://verifier.rawgo.local",
		ResponseURI:     "https://verifier.rawgo.local/cb",
		Nonce:           "revocation-check-nonce",
	})
	if !errors.Is(revErr, auth.ErrCredentialRevoked) {
		t.Fatalf("expected ErrCredentialRevoked on revoked mdoc, got %v", revErr)
	}
}

func TestIncrement8WorkflowC_UMRSIMMAndCamt056Recall(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment8-ledger-v070")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment8-ledger-v070-secret-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	postJSON := func(path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	desk, err := app.Ledger.RegisterFXTreasuryDesk("umr-desk", ledger.FXTreasuryConfig{
		DeskID:              "FX-UMR-G10",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Sovereign Treasury Bank NA",
	})
	if err != nil {
		t.Fatalf("RegisterFXTreasuryDesk: %v", err)
	}
	t0 := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	if err := desk.FundNostro("USD", 90_000_000_00, "SEED-USD-NOSTRO", t0); err != nil {
		t.Fatalf("FundNostro(USD): %v", err)
	}
	if err := desk.FundNostro("EUR", 40_000_000_00, "SEED-EUR-NOSTRO", t0); err != nil {
		t.Fatalf("FundNostro(EUR): %v", err)
	}

	// Post $25M of CSA Variation Margin first so we prove UMR SIMM applies ZERO VM offset!
	if err := desk.RegisterCSAAgreement(ledger.CSAAgreement{
		AgreementID:     "CSA-VM-DEUT",
		CounterpartyID:  "Deutsche Bank AG",
		CounterpartyBIC: "DEUTDEFFXXX",
		BaseCurrency:    "USD",
		RoundingMinor:   10_000_00,
		EligibleCollateral: []ledger.CollateralHaircutSpec{
			{AssetCode: "USD", Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("RegisterCSAAgreement: %v", err)
	}
	if _, err := desk.PostCSACollateral(ledger.CSACollateralTransferRequest{
		TransferID:    "CSA-VM-25M",
		AgreementID:   "CSA-VM-DEUT",
		Direction:     ledger.CollateralPosted,
		AssetCode:     "USD",
		Currency:      "USD",
		AmountMinor:   25_000_000_00,
		TransferredAt: t0,
	}); err != nil {
		t.Fatalf("PostCSACollateral: %v", err)
	}

	// 1. RehypothecationAllowed=true MUST be rejected under BCBS-IOSCO UMR!
	badUMRRec := postJSON("/api/ledger/fx-treasury/umr/agreements", map[string]any{
		"desk": "umr-desk",
		"agreement": map[string]any{
			"agreement_id":               "UMR-BAD-REHYP",
			"counterparty_id":            "Deutsche Bank AG",
			"counterparty_bic":           "DEUTDEFFXXX",
			"custodian_bic":              "IRVTUS3NXXX",
			"custodian_account_ref":      "BNYM-SEG-BAD",
			"base_currency":              "USD",
			"umr_threshold_minor":        10_000_000_00,
			"mta_minor":                  500_000_00,
			"rounding_minor":             100_000_00,
			"rehypothecation_prohibited": true,
			"rehypothecation_allowed":    true,
		},
	})
	if badUMRRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 rejecting UMR rehypothecation, got %d (%s)", badUMRRec.Code, badUMRRec.Body.String())
	}

	// Register valid bankruptcy-remote third-party custodian UMR agreement.
	okUMRRec := postJSON("/api/ledger/fx-treasury/umr/agreements", map[string]any{
		"desk": "umr-desk",
		"agreement": ledger.UMRCustodianAgreement{
			AgreementID:               "UMR-BNYM-DEUT",
			CounterpartyID:            "Deutsche Bank AG",
			CounterpartyBIC:           "DEUTDEFFXXX",
			CustodianBIC:              "IRVTUS3NXXX",
			CustodianName:             "BNY Mellon Segregated Custody",
			CustodianAccountRef:       "BNYM-UMR-SEG-001",
			BaseCurrency:              "USD",
			EligibleCurrencies:        []string{"USD", "EUR"},
			UMRThresholdMinor:         10_000_000_00,
			MTAMinor:                  500_000_00,
			RoundingMinor:             100_000_00,
			RehypothecationProhibited: true,
		},
	})
	if okUMRRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/ledger/fx-treasury/umr/agreements code=%d body=%s", okUMRRec.Code, okUMRRec.Body.String())
	}

	// Evaluate ISDA SIMM Initial Margin via HTTP endpoint and verify VMOffsetAppliedMinor == 0!
	evalRec := postJSON("/api/ledger/fx-treasury/umr/simm/evaluate", map[string]any{
		"desk": "umr-desk",
		"evaluation": ledger.UMRMarginEvaluationRequest{
			AgreementID: "UMR-BNYM-DEUT",
			PortfolioID: "PF-NDF-SWAPS",
			Direction:   ledger.CollateralPosted,
			Sensitivities: []ledger.SIMMSensitivity{
				{SensitivityID: "FX-D1", RiskClass: ledger.SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "EURUSD", Currency: "EUR", AmountBaseMinor: 180_000_000_00, Kind: ledger.SIMMSensitivityDelta},
				{SensitivityID: "IR-D1", RiskClass: ledger.SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_OIS", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 90_000_000_00, Kind: ledger.SIMMSensitivityDelta},
				{SensitivityID: "CR-C1", RiskClass: ledger.SIMMRiskClassCreditQualifying, Bucket: "IG_CORP", RiskFactor: "CDX_IG", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 40_000_000_00, Kind: ledger.SIMMSensitivityCurvature},
			},
		},
	})
	if evalRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/umr/simm/evaluate code=%d body=%s", evalRec.Code, evalRec.Body.String())
	}
	var evalResp struct {
		OK     bool                         `json:"ok"`
		Result ledger.SIMMCalculationResult `json:"result"`
	}
	_ = json.Unmarshal(evalRec.Body.Bytes(), &evalResp)
	if !evalResp.Result.UMRSegregatedFromVM ||
		evalResp.Result.VMOffsetAppliedMinor != 0 ||
		evalResp.Result.IgnoredCSAVariationMarginMinor != 25_000_000_00 ||
		evalResp.Result.RehypothecationAllowed ||
		evalResp.Result.RequiredTransferMinor <= 0 {
		t.Fatalf("unexpected UMR SIMM evaluation result: %+v", evalResp.Result)
	}

	// Post segregated Initial Margin and then release a partial excess!
	postIMRec := postJSON("/api/ledger/fx-treasury/umr/simm/post", map[string]any{
		"desk":                       "umr-desk",
		"fund_pledged_reserve_minor": evalResp.Result.RequiredTransferMinor,
		"transfer": ledger.SIMMCollateralTransferRequest{
			TransferID:    "SIMM-POST-01",
			AgreementID:   "UMR-BNYM-DEUT",
			Direction:     ledger.CollateralPosted,
			Currency:      "USD",
			AmountMinor:   evalResp.Result.RequiredTransferMinor,
			TransferredAt: t0.Add(1 * time.Minute),
		},
	})
	if postIMRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/umr/simm/post code=%d body=%s", postIMRec.Code, postIMRec.Body.String())
	}

	relIMRec := postJSON("/api/ledger/fx-treasury/umr/simm/release", map[string]any{
		"desk": "umr-desk",
		"transfer": ledger.SIMMCollateralTransferRequest{
			TransferID:    "SIMM-REL-01",
			AgreementID:   "UMR-BNYM-DEUT",
			Direction:     ledger.CollateralPosted,
			Currency:      "USD",
			AmountMinor:   500_000_00,
			TransferredAt: t0.Add(2 * time.Minute),
		},
	})
	if relIMRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/umr/simm/release code=%d body=%s", relIMRec.Code, relIMRec.Body.String())
	}

	// 2. Settle 3 Correspondent pacs.009 wires and resolve camt.056 / camt.029 recalls across CNCL, PDCR, and RJCR!
	cases := []struct {
		id         string
		uetr       string
		status     string
		reason     string
		returned   int64
		fee        int64
		wantRecord string
	}{
		{"WIRE-CNCL-01", "11111111-2222-4333-8444-555555555501", ledger.Camt029StatusCancelled, "", 200_000_00, 0, ledger.RecallStatusResolvedReturned},
		{"WIRE-PDCR-02", "11111111-2222-4333-8444-555555555502", ledger.Camt029StatusPartialReturn, "", 199_925_00, 75_00, ledger.RecallStatusResolvedReturned},
		{"WIRE-RJCR-03", "11111111-2222-4333-8444-555555555503", ledger.Camt029StatusRejected, ledger.Camt029ReasonCustomerRefusal, 0, 0, ledger.RecallStatusResolvedRejected},
	}
	for idx, tc := range cases {
		wRec := postJSON("/api/ledger/fx-treasury/correspondent/pacs009", map[string]any{
			"desk": "umr-desk",
			"wire": ledger.CorrespondentWireRequest{
				SettlementID:     tc.id,
				UETR:             tc.uetr,
				Direction:        "OUTBOUND",
				Currency:         "EUR",
				AmountMinor:      200_000_00,
				CounterpartyBIC:  "DEUTDEFFXXX",
				CounterpartyName: "Deutsche Bank AG",
				SettledAt:        t0.Add(time.Duration(3+idx) * time.Minute),
			},
		})
		if wRec.Code != http.StatusOK {
			t.Fatalf("correspondent pacs009 (%s) code=%d body=%s", tc.id, wRec.Code, wRec.Body.String())
		}

		c56Rec := postJSON("/api/ledger/fx-treasury/recalls/camt056", map[string]any{
			"desk": "umr-desk",
			"recall": ledger.PaymentRecallRequest{
				RecallID:             "RCL-" + tc.id,
				OriginalSettlementID: tc.id,
				OriginalUETR:         tc.uetr,
				ReasonCode:           ledger.RecallReasonDuplicate,
				RequestedAt:          t0.Add(time.Duration(10+idx) * time.Minute),
			},
		})
		if c56Rec.Code != http.StatusCreated || !strings.Contains(c56Rec.Body.String(), "camt.056.001.08") {
			t.Fatalf("camt056 (%s) code=%d body=%s", tc.id, c56Rec.Code, c56Rec.Body.String())
		}

		c29Rec := postJSON("/api/ledger/fx-treasury/recalls/camt029", map[string]any{
			"desk": "umr-desk",
			"resolution": ledger.PaymentRecallResolutionRequest{
				RecallID:            "RCL-" + tc.id,
				ResolutionID:        "RES-" + tc.id,
				ConfirmationStatus:  tc.status,
				StatusReasonCode:    tc.reason,
				ReturnedAmountMinor: tc.returned,
				ReturnFeeMinor:      tc.fee,
				ResolvedAt:          t0.Add(time.Duration(20+idx) * time.Minute),
			},
		})
		if c29Rec.Code != http.StatusOK || !strings.Contains(c29Rec.Body.String(), tc.wantRecord) || !strings.Contains(c29Rec.Body.String(), "camt.029.001.09") {
			t.Fatalf("camt029 (%s) code=%d body=%s", tc.id, c29Rec.Code, c29Rec.Body.String())
		}
	}

	if !desk.Snapshot().AllTrialBalancesOK {
		t.Fatalf("expected AllTrialBalancesOK == true across all currencies after UMR SIMM & camt.056/029 recalls")
	}
}

func TestIncrement8WorkflowD_DrainBackpressureAndQuorumRollout(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment8-ops-v050")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment8-ops-v050-secret-key-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify DrainController & DrainLoadShedMiddleware: in-flight completes 200 with Connection: close + X-RawGo-Drain-State,
	//    while excess requests arriving during DRAINING receive 503 Service Unavailable + Retry-After!
	dc := app.EnableDrainBackpressure("edge-gateway", nil, rawunified.DrainBackpressurePolicy{
		MaxInFlightDuringDrain: 0,
		RetryAfterSeconds:      3,
		GracePeriod:            5 * time.Second,
		EmitDrainHeaders:       true,
	})

	enteredInFlight := make(chan struct{})
	releaseInFlight := make(chan struct{})
	app.Router.Get("/api/increment8/drain-probe", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("hold") == "1" {
			close(enteredInFlight)
			<-releaseInFlight
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	}, app.DrainLoadShedMiddleware("edge-gateway", dc))

	// Steady-state request succeeds 200 without drain headers.
	steadyRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, steadyRec, httptest.NewRequest(http.MethodGet, "/api/increment8/drain-probe", nil))
	if steadyRec.Code != http.StatusOK || steadyRec.Header().Get(rawunified.DrainStateHeader) != "" {
		t.Fatalf("unexpected steady-state response: code=%d hdr=%v", steadyRec.Code, steadyRec.Header())
	}

	// Launch an in-flight request BEFORE drain begins, then trigger StartDrain!
	inFlightDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, "/api/increment8/drain-probe?hold=1", nil))
		inFlightDone <- rec
	}()
	<-enteredInFlight

	dc.BeginDrain()

	// New request arriving while draining is immediately shed with 503 + Retry-After: 3 + Connection: close!
	shedRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, shedRec, httptest.NewRequest(http.MethodGet, "/api/increment8/drain-probe", nil))
	if shedRec.Code != http.StatusServiceUnavailable ||
		shedRec.Header().Get("Retry-After") != "3" ||
		shedRec.Header().Get("Connection") != "close" ||
		shedRec.Header().Get(rawunified.DrainStateHeader) != "draining" {
		t.Fatalf("expected 503 Retry-After=3 Connection=close on draining arrival, got code=%d hdr=%v", shedRec.Code, shedRec.Header())
	}

	// Release the pre-existing in-flight request -> completes 200 OK AND carries Connection: close + X-RawGo-Drain-State: draining!
	close(releaseInFlight)
	completedRec := <-inFlightDone
	if completedRec.Code != http.StatusOK ||
		completedRec.Header().Get("Connection") != "close" ||
		completedRec.Header().Get(rawunified.DrainStateHeader) != "draining" {
		t.Fatalf("expected in-flight request to complete 200 with drain headers, got code=%d hdr=%v", completedRec.Code, completedRec.Header())
	}

	drainStatusRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, drainStatusRec, httptest.NewRequest(http.MethodGet, "/_rawgo/unified/drain-status", nil))
	if drainStatusRec.Code != http.StatusOK || !strings.Contains(drainStatusRec.Body.String(), `"edge-gateway"`) {
		t.Fatalf("unexpected /_rawgo/unified/drain-status: %d %s", drainStatusRec.Code, drainStatusRec.Body.String())
	}

	// 2. Verify 5-shard QuorumRolloutCoordinator via app.Deploy:
	//    (a) Healthy 3-wave promotion maintaining majority quorum >= 3/5 at every instant,
	//    (b) Wave-2 canary SLO breach triggering automatic rollback of already-promoted Wave-1 shards!
	_, signingPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	bundleV2, err := deploy.BuildSignedReleaseBundle(
		"fx-mesh-v2",
		"fx-mesh",
		2,
		map[string][]byte{"bin/fx-mesh": []byte("signed-fx-mesh-gen-2")},
		signingPriv,
	)
	if err != nil {
		t.Fatalf("BuildSignedReleaseBundle: %v", err)
	}

	buildFleet := func(failShardID string) ([]deploy.ShardTarget, map[string]*atomic.Uint64) {
		gens := make(map[string]*atomic.Uint64, 5)
		waves := []int{1, 2, 2, 3, 3}
		targets := make([]deploy.ShardTarget, 5)
		for i := 0; i < 5; i++ {
			sid := fmt.Sprintf("shard-%d", i)
			g := &atomic.Uint64{}
			g.Store(1)
			gens[sid] = g
			sup := deploy.NewRollingCanarySupervisor(1, deploy.CanaryDriver{
				StartCandidate: func(context.Context, uint64) error { return nil },
				ProbeReadiness: func(context.Context, uint64) error { return nil },
				CommitCutover: func(_ context.Context, candGen uint64) error {
					g.Store(candGen)
					return nil
				},
				DrainPrevious:  func(context.Context, uint64) error { return nil },
				AbortCandidate: func(context.Context, uint64, string) error { return nil },
			})
			targets[i] = deploy.ShardTarget{
				ShardID:    sid,
				Wave:       waves[i],
				Weight:     1,
				Supervisor: sup,
				Rollback: func(_ context.Context, _ string, restoredGen uint64) error {
					g.Store(restoredGen)
					return nil
				},
				SampleProvider: func(_ context.Context, shardID string, _ deploy.ProcessHandle) ([]deploy.CanaryRequestSample, error) {
					if shardID == failShardID {
						return []deploy.CanaryRequestSample{
							{StatusCode: 500, Latency: 45 * time.Millisecond},
							{StatusCode: 502, Latency: 55 * time.Millisecond},
							{StatusCode: 200, Latency: 2 * time.Millisecond},
						}, nil
					}
					return []deploy.CanaryRequestSample{
						{StatusCode: 200, Latency: 1 * time.Millisecond},
						{StatusCode: 200, Latency: 2 * time.Millisecond},
						{StatusCode: 200, Latency: 2 * time.Millisecond},
					}, nil
				},
			}
		}
		return targets, gens
	}

	policy := deploy.QuorumRolloutPolicy{
		MinAvailableQuorum: 3,
		MaxUnavailable:     2,
		SLOPolicy: deploy.CanarySLOPolicy{
			MinObservationSamples: 3,
			MaxErrorRateBps:       200,
			MaxP95Latency:         15 * time.Millisecond,
			MaxP99Latency:         25 * time.Millisecond,
		},
		RollbackPromotedWavesOnBreach: true,
	}

	healthyTargets, healthyGens := buildFleet("")
	coordOK, err := app.Deploy.NewQuorumRolloutCoordinator(healthyTargets, policy)
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator(healthy): %v", err)
	}
	repOK, err := app.Deploy.ExecuteQuorumRollout(ctx, "fx-mesh-healthy", coordOK, bundleV2)
	if err != nil || repOK.FleetState != deploy.FleetStatePromoted || repOK.PromotedShards != 5 || repOK.MinObservedAvailableShards < 3 {
		t.Fatalf("unexpected healthy quorum rollout report: rep=%+v err=%v", repOK, err)
	}
	for sid, g := range healthyGens {
		if g.Load() != 2 {
			t.Fatalf("expected shard %s on generation 2, got %d", sid, g.Load())
		}
	}

	// Wave-2 breach on shard-2 must halt Wave-3 AND roll back already-promoted Wave-1 shard-0 back to generation 1!
	breachTargets, breachGens := buildFleet("shard-2")
	coordBreach, err := app.Deploy.NewQuorumRolloutCoordinator(breachTargets, policy)
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator(breach): %v", err)
	}
	repBreach, bErr := app.Deploy.ExecuteQuorumRollout(ctx, "fx-mesh-breach", coordBreach, bundleV2)
	if !errors.Is(bErr, deploy.ErrQuorumRolloutAborted) || repBreach == nil || repBreach.FleetState != deploy.FleetStateRolledBack {
		t.Fatalf("expected ErrQuorumRolloutAborted & FleetStateRolledBack, got rep=%+v err=%v", repBreach, bErr)
	}
	for sid, g := range breachGens {
		if g.Load() != 1 {
			t.Fatalf("expected shard %s converged back to generation 1 after Wave-2 breach, got %d", sid, g.Load())
		}
	}

	qStatusRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, qStatusRec, httptest.NewRequest(http.MethodGet, "/api/deploy/quorum/status", nil))
	if qStatusRec.Code != http.StatusOK ||
		!strings.Contains(qStatusRec.Body.String(), `"fx-mesh-healthy"`) ||
		!strings.Contains(qStatusRec.Body.String(), `"fx-mesh-breach"`) {
		t.Fatalf("unexpected /api/deploy/quorum/status: %d %s", qStatusRec.Code, qStatusRec.Body.String())
	}
}
