package mvc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestIncrement6WorkflowA_SQLiteV080Stat4AutoIndexAndFTS5(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment6-sqlite-v080")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment6-sqlite-v080-secret-key-32b!")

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

	// 1. Verify /_rawgo/sqlite/status reports v0.8.0 capability flags.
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
		statusBody["analyze_stat4_supported"] != true ||
		statusBody["automatic_covering_index_supported"] != true ||
		statusBody["fts5_near_unindexed_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %+v", statusBody)
	}

	// 2. Populate skewed multi-tenant table + unindexed 80-row reference table + FTS5 UNINDEXED virtual table.
	dbPath := filepath.Join(tmpDir, "v080_mvc_check.sqlite")
	db, err := app.SQLite.Open(dbPath)
	if err != nil {
		t.Fatalf("app.SQLite.Open: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE tenant_events (
			id INTEGER PRIMARY KEY,
			tenant_slug TEXT NOT NULL,
			severity INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		CREATE INDEX idx_events_tenant ON tenant_events(tenant_slug);
		CREATE INDEX idx_events_severity ON tenant_events(severity);

		CREATE TABLE correspondent_tags (
			tag_code TEXT NOT NULL,
			settlement_hub TEXT NOT NULL
		);

		CREATE VIRTUAL TABLE desk_notes_fts USING fts5(
			corridor,
			note,
			secret_audit_code UNINDEXED
		);
	`); err != nil {
		t.Fatalf("DDL setup: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	// Heavy-hitter 'whale' gets 220 rows (only 1 row has severity = 99), while 'boutique' gets 2 rows!
	for i := 1; i <= 220; i++ {
		sev := i % 50
		if i == 220 {
			sev = 99
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tenant_events (id, tenant_slug, severity, payload) VALUES (?, 'whale', ?, 'heavy')`,
			i, sev,
		); err != nil {
			t.Fatalf("insert whale row %d: %v", i, err)
		}
	}
	for i := 1; i <= 18; i++ {
		slug := fmt.Sprintf("mid_%02d", i)
		if i == 1 {
			slug = "boutique"
		}
		for j := 0; j < 2; j++ {
			id := 1000 + i*10 + j
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO tenant_events (id, tenant_slug, severity, payload) VALUES (?, ?, 99, 'selective')`,
				id, slug,
			); err != nil {
				t.Fatalf("insert selective row: %v", err)
			}
		}
	}
	for i := 1; i <= 80; i++ {
		code := fmt.Sprintf("TAG_%03d", i)
		if i == 1 {
			code = "boutique"
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO correspondent_tags (tag_code, settlement_hub) VALUES (?, ?)`,
			code, fmt.Sprintf("HUB-%02d", i),
		); err != nil {
			t.Fatalf("insert correspondent_tags: %v", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO desk_notes_fts (rowid, corridor, note, secret_audit_code) VALUES
			(1, 'CLS EURUSD', 'CLS atomic clearing window confirmed on TARGET2', 'CLASSIFIED_AUDIT_7788'),
			(2, 'CLS USDJPY', 'Tokyo BOJ-NET settlement completed cleanly', 'CLASSIFIED_AUDIT_7789');
		INSERT INTO desk_notes_fts(desk_notes_fts) VALUES ('integrity-check');
		INSERT INTO desk_notes_fts(desk_notes_fts) VALUES ('optimize');
	`); err != nil {
		t.Fatalf("insert FTS5 rows: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 3. Run POST /api/sqlite/analyze and verify stat4_count > 0.
	analyzeBody, _ := json.Marshal(map[string]any{"database": dbPath})
	analyzeReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/analyze", bytes.NewReader(analyzeBody))
	analyzeReq.Header.Set("Content-Type", "application/json")
	analyzeRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, analyzeRec, analyzeReq)
	if analyzeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/analyze code=%d body=%s", analyzeRec.Code, analyzeRec.Body.String())
	}
	var analyzeResp struct {
		OK         bool `json:"ok"`
		Stat1Count int  `json:"stat1_count"`
		Stat4Count int  `json:"stat4_count"`
	}
	if err := json.Unmarshal(analyzeRec.Body.Bytes(), &analyzeResp); err != nil {
		t.Fatalf("unmarshal analyze response: %v", err)
	}
	if !analyzeResp.OK || analyzeResp.Stat1Count == 0 || analyzeResp.Stat4Count == 0 {
		t.Fatalf("expected non-zero stat1_count and stat4_count, got %+v", analyzeResp)
	}

	// 4. Verify skew-aware sqlite_stat4 index selection:
	//    - For heavy-hitter 'whale' AND severity = 99 -> planner avoids idx_events_tenant (220 rows) and picks idx_events_severity!
	//    - For rare 'boutique' AND severity = 99 -> planner picks idx_events_tenant (2 rows < ~36 severity=99 rows)!
	var id, parent, unused int
	var whalePlan, boutiquePlan string
	if err := db.QueryRowContext(ctx,
		`EXPLAIN QUERY PLAN SELECT payload FROM tenant_events WHERE tenant_slug = 'whale' AND severity = 99`,
	).Scan(&id, &parent, &unused, &whalePlan); err != nil {
		t.Fatalf("EXPLAIN whale query: %v", err)
	}
	if !strings.Contains(whalePlan, "idx_events_severity") {
		t.Fatalf("expected sqlite_stat4 skew planner to choose idx_events_severity for heavy-hitter 'whale', got %q", whalePlan)
	}
	if err := db.QueryRowContext(ctx,
		`EXPLAIN QUERY PLAN SELECT payload FROM tenant_events WHERE tenant_slug = 'boutique' AND severity = 99`,
	).Scan(&id, &parent, &unused, &boutiquePlan); err != nil {
		t.Fatalf("EXPLAIN boutique query: %v", err)
	}
	if !strings.Contains(boutiquePlan, "idx_events_tenant") {
		t.Fatalf("expected sqlite_stat4 skew planner to choose idx_events_tenant for rare 'boutique', got %q", boutiquePlan)
	}

	// 5. Verify AUTOMATIC COVERING INDEX on unindexed 80-row correspondent_tags table.
	eqpRows, err := db.QueryContext(ctx, `
		EXPLAIN QUERY PLAN
		SELECT e.id, c.settlement_hub
		FROM tenant_events e
		CROSS JOIN correspondent_tags c
		WHERE e.tenant_slug = 'boutique' AND c.tag_code = e.tenant_slug
	`)
	if err != nil {
		t.Fatalf("EXPLAIN AUTOMATIC COVERING INDEX: %v", err)
	}
	foundAuto := false
	for eqpRows.Next() {
		var d string
		if err := eqpRows.Scan(&id, &parent, &unused, &d); err == nil && strings.Contains(d, "AUTOMATIC COVERING INDEX") {
			foundAuto = true
		}
	}
	_ = eqpRows.Close()
	if !foundAuto {
		t.Fatalf("expected AUTOMATIC COVERING INDEX in EXPLAIN QUERY PLAN")
	}

	// 6. Verify FTS5 NEAR(...), ^ initial-token anchor, and UNINDEXED secret column non-indexing.
	var nearCount, anchorCount, secretLeakCount int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM desk_notes_fts WHERE desk_notes_fts MATCH 'NEAR(atomic window, 3)'`,
	).Scan(&nearCount); err != nil || nearCount != 1 {
		t.Fatalf("FTS5 NEAR failed: count=%d err=%v", nearCount, err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM desk_notes_fts WHERE desk_notes_fts MATCH '^CLS'`,
	).Scan(&anchorCount); err != nil || anchorCount != 2 {
		t.Fatalf("FTS5 ^ anchor failed: count=%d err=%v", anchorCount, err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM desk_notes_fts WHERE desk_notes_fts MATCH 'CLASSIFIED_AUDIT_7788'`,
	).Scan(&secretLeakCount); err != nil || secretLeakCount != 0 {
		t.Fatalf("FTS5 UNINDEXED column leaked into index: count=%d err=%v", secretLeakCount, err)
	}

	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}
	rep, err := app.SQLite.Inspect(dbPath)
	if err != nil || !rep.IntegrityOK || len(rep.Stat4Entries) == 0 {
		t.Fatalf("app.SQLite.Inspect failed: rep=%+v err=%v", rep, err)
	}

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cErr := exec.CommandContext(ctx, sqliteBin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
		if cErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check failed: err=%v out=%s", cErr, string(out))
		}
	}
}

func TestIncrement6WorkflowB_AuthV070EncryptedJARSdJwtOpenID4VCIAndPasskeyPRF(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	var app *App
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.Router.ServeHTTP(w, r)
	}))
	defer srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment6-auth-v070")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment6-auth-v070-secret-key-32b!")
	cfg.Set("OAUTH_ISSUER", srv.URL)
	cfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")
	cfg.Set("OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT", "true")
	cfg.Set("OAUTH_REQUIRE_ENCRYPTED_REQUEST_OBJECT", "true")
	cfg.Set("OAUTH_ALLOWED_RAR_TYPES", "verifiable_credential")

	var err error
	app, err = New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()
	app.MountPasskeyAndOAuthRoutes("/auth")

	// Protected Selective-Disclosure Verifiable Credential endpoint requiring "email" and "roles" (while "display_name" stays hidden).
	app.Router.Get("/api/vci/profile", func(w http.ResponseWriter, r *http.Request) {
		sdRes, ok := SDJWTResultFromContext(r.Context())
		if !ok || sdRes == nil {
			_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": "missing_sd_jwt"})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"claims":           sdRes.Claims,
			"disclosed_claims": sdRes.DisclosedClaimNames,
			"kb_verified":      sdRes.KeyBindingVerified,
			"sd_hash":          sdRes.SDHash,
		})
	}, app.RequireSDJWTClaims("", auth.SDJWTVerifyOptions{
		ExpectedAudience:  srv.URL + "/api/vci/profile",
		RequireKeyBinding: true,
	}, "email", "roles"))

	// Helper test route to register an ESM client's dynamic ES256 JAR public JWK.
	app.Router.Post("/api/test/register-v070-client", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ClientID    string           `json:"client_id"`
			RedirectURI string           `json:"redirect_uri"`
			JWKS        []map[string]any `json:"jwks"`
		}
		if decErr := json.NewDecoder(r.Body).Decode(&body); decErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": decErr.Error()})
			return
		}
		regErr := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
			ClientID:                   body.ClientID,
			Public:                     true,
			RedirectURIs:               []string{body.RedirectURI},
			AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode},
			AllowedScopes:              []string{"openid", "credential"},
			JWKS:                       body.JWKS,
			RequireSignedRequestObject: true,
			AuthorizationDetailsTypes:  []string{"verifiable_credential"},
		})
		if regErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": regErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Seed active dealer account.
	hash, _ := app.Auth.Hasher().HashContext(ctx, "PasskeyPRF!2026")
	_ = app.Auth.Store().CreateAccount(ctx, &auth.Account{
		ID:            "acct-v070-01",
		Email:         "nadia.kouri@rawgo.local",
		EmailVerified: true,
		DisplayName:   "Nadia Kouri (Confidential Legal Name)",
		PasswordHash:  hash,
		Status:        auth.StatusActive,
		Roles:         []string{"treasury_approver", "vci_holder"},
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	// 1. Verify /.well-known/jwks.json & /.well-known/openid-credential-issuer metadata.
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
	var x25519EncPub, p256EncPub auth.JWEKeyMaterial
	var hasP256Enc, hasX25519Enc, hasVCISig bool
	for _, k := range jwks.Keys {
		switch k["kid"] {
		case "mvc-jar-enc-p256":
			p256EncPub, err = auth.ParseJWEPublicKeyFromJWK(k)
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK(p256): %v", err)
			}
			hasP256Enc = true
		case "mvc-jar-enc-x25519":
			x25519EncPub, err = auth.ParseJWEPublicKeyFromJWK(k)
			if err != nil {
				t.Fatalf("ParseJWEPublicKeyFromJWK(x25519): %v", err)
			}
			hasX25519Enc = true
		case "mvc-vci-sig-es256":
			hasVCISig = true
		}
	}
	if !hasP256Enc || !hasX25519Enc || !hasVCISig {
		t.Fatalf("expected p256 enc, x25519 enc, and vci sig keys in JWKS, got: %s", string(jwksRaw))
	}

	vciMetaResp, err := http.Get(srv.URL + "/.well-known/openid-credential-issuer")
	if err != nil {
		t.Fatalf("GET /.well-known/openid-credential-issuer: %v", err)
	}
	vciMetaRaw, _ := io.ReadAll(vciMetaResp.Body)
	_ = vciMetaResp.Body.Close()
	if vciMetaResp.StatusCode != http.StatusOK || !strings.Contains(string(vciMetaRaw), `"dc+sd-jwt"`) {
		t.Fatalf("unexpected OpenID4VCI metadata: %d %s", vciMetaResp.StatusCode, string(vciMetaRaw))
	}

	// 2. Verify WebAuthn Level 3 Conditional UI (/auth/passkeys/login/conditional) + PRF salt/HKDF derivation.
	prfSalt := auth.ComputeWebAuthnPRFSalt([]byte("rawgo.vault.encryption.v1"))
	condBody, _ := json.Marshal(map[string]any{
		"enable_prf":     true,
		"prf_eval_first": base64.RawURLEncoding.EncodeToString(prfSalt[:]),
	})
	condReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/passkeys/login/conditional", bytes.NewReader(condBody))
	condReq.Header.Set("Content-Type", "application/json")
	condReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, condReq)
	condResp, err := http.DefaultClient.Do(condReq)
	if err != nil {
		t.Fatalf("POST /auth/passkeys/login/conditional: %v", err)
	}
	condRaw, _ := io.ReadAll(condResp.Body)
	_ = condResp.Body.Close()
	if condResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /auth/passkeys/login/conditional, got %d (%s)", condResp.StatusCode, string(condRaw))
	}
	var condOpts auth.ConditionalPasskeyLoginOptionsJSON
	if err := json.Unmarshal(condRaw, &condOpts); err != nil {
		t.Fatalf("unmarshal ConditionalPasskeyLoginOptionsJSON: %v", err)
	}
	if condOpts.Mediation != "conditional" ||
		condOpts.PublicKey == nil ||
		len(condOpts.PublicKey.AllowCredentials) != 0 ||
		condOpts.PublicKey.Extensions == nil ||
		condOpts.PublicKey.Extensions.PRF == nil ||
		condOpts.PublicKey.Extensions.PRF.Eval == nil ||
		condOpts.PublicKey.Extensions.PRF.Eval.First != base64.RawURLEncoding.EncodeToString(prfSalt[:]) {
		t.Fatalf("unexpected Conditional UI + PRF options: %+v", condOpts)
	}

	var fakeAuthenticatorPRF [32]byte
	for i := range fakeAuthenticatorPRF {
		fakeAuthenticatorPRF[i] = byte(0xA0 + i)
	}
	goDerivedVaultKey, err := auth.DeriveWebAuthnPRFKey(fakeAuthenticatorPRF[:], "rawgo-vault-aes-256-gcm", 32)
	if err != nil || len(goDerivedVaultKey) != 32 {
		t.Fatalf("DeriveWebAuthnPRFKey: %v", err)
	}

	// 3. Pure-Go enforcement check: when OAUTH_REQUIRE_ENCRYPTED_REQUEST_OBJECT=true,
	//    unencrypted signed 3-part JWS is rejected (400), whereas X25519 ECDH-ES+A256KW 5-part JWS-in-JWE succeeds (201)!
	jarPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	dpopPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	redirectURI := "http://127.0.0.1:19070/cb"

	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:                   "go-v070-client",
		Public:                     true,
		RedirectURIs:               []string{redirectURI},
		AllowedGrantTypes:          []string{auth.GrantTypeAuthorizationCode},
		AllowedScopes:              []string{"openid", "credential"},
		JWKS:                       []map[string]any{ecPublicJWKMap(&jarPriv.PublicKey, "go-jar-1")},
		RequireSignedRequestObject: true,
	}); err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}

	now := time.Now().UTC()
	verifier := "go-v070-pkce-verifier-0123456789abcdef0123456789"
	challenge := auth.ComputePKCES256Challenge(verifier)
	signedInner := signES256CompactJWSForTest(t, jarPriv, map[string]any{
		"typ": "oauth-authz-req+jwt",
		"alg": "ES256",
		"kid": "go-jar-1",
	}, map[string]any{
		"iss":                   "go-v070-client",
		"aud":                   srv.URL,
		"client_id":             "go-v070-client",
		"response_type":         "code",
		"redirect_uri":          redirectURI,
		"scope":                 "openid credential",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"iat":                   now.Unix(),
		"nbf":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"jti":                   "jti-plain-must-fail",
	})

	plainPARReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"go-v070-client"},
		"request":   {signedInner},
	}.Encode()))
	plainPARReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	plainPARReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopPriv, "POST", srv.URL+"/oauth/par", ""))
	plainPARResp, err := http.DefaultClient.Do(plainPARReq)
	if err != nil {
		t.Fatalf("POST unencrypted /oauth/par: %v", err)
	}
	_ = plainPARResp.Body.Close()
	if plainPARResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when unencrypted JWS sent under OAUTH_REQUIRE_ENCRYPTED_REQUEST_OBJECT=true, got %d", plainPARResp.StatusCode)
	}

	signedInnerEnc := signES256CompactJWSForTest(t, jarPriv, map[string]any{
		"typ": "oauth-authz-req+jwt",
		"alg": "ES256",
		"kid": "go-jar-1",
	}, map[string]any{
		"iss":                   "go-v070-client",
		"aud":                   srv.URL,
		"client_id":             "go-v070-client",
		"response_type":         "code",
		"redirect_uri":          redirectURI,
		"scope":                 "openid credential",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"iat":                   now.Unix(),
		"nbf":                   now.Unix(),
		"exp":                   now.Add(5 * time.Minute).Unix(),
		"jti":                   "jti-x25519-jwe-ok",
	})
	x25519JWE, err := auth.EncryptJARRequestObject(signedInnerEnc, x25519EncPub, auth.JWEAlgECDHESA256KW, auth.JWEEncA256GCM)
	if err != nil {
		t.Fatalf("EncryptJARRequestObject(X25519): %v", err)
	}
	encPARReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/par", strings.NewReader(url.Values{
		"client_id": {"go-v070-client"},
		"request":   {x25519JWE},
	}.Encode()))
	encPARReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	encPARReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopPriv, "POST", srv.URL+"/oauth/par", ""))
	encPARResp, err := http.DefaultClient.Do(encPARReq)
	if err != nil {
		t.Fatalf("POST X25519 JWE /oauth/par: %v", err)
	}
	encPARRaw, _ := io.ReadAll(encPARResp.Body)
	_ = encPARResp.Body.Close()
	if encPARResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for X25519 JWS-in-JWE /oauth/par, got %d (%s)", encPARResp.StatusCode, string(encPARRaw))
	}

	// Complete pure-Go OpenID4VCI + SD-JWT presentation check (always runs, including when RAWGO_SKIP_NODE=1).
	var parData struct {
		RequestURI string `json:"request_uri"`
	}
	_ = json.Unmarshal(encPARRaw, &parData)

	authzRec := httptest.NewRecorder()
	authzReq := httptest.NewRequest(http.MethodGet, srv.URL+"/oauth/authorize?client_id=go-v070-client&request_uri="+url.QueryEscape(parData.RequestURI), nil)
	authzReq = authzReq.WithContext(auth.WithPrincipal(authzReq.Context(), &auth.Principal{
		AccountID:       "acct-v070-01",
		Email:           "nadia.kouri@rawgo.local",
		Roles:           []string{"treasury_approver", "vci_holder"},
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: now,
	}))
	app.OAuth2Server.AuthorizeHandler().ServeHTTP(authzRec, authzReq)
	if authzRec.Code != http.StatusFound {
		t.Fatalf("AuthorizeHandler code=%d body=%s", authzRec.Code, authzRec.Body.String())
	}
	loc, _ := url.Parse(authzRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	tokReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader(url.Values{
		"grant_type":    {auth.GrantTypeAuthorizationCode},
		"client_id":     {"go-v070-client"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopPriv, "POST", srv.URL+"/oauth/token", ""))
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	tokRaw, _ := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	var tokOut struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRaw, &tokOut)

	nonceResp, err := http.Post(srv.URL+"/oauth/nonce", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /oauth/nonce: %v", err)
	}
	nonceRaw, _ := io.ReadAll(nonceResp.Body)
	_ = nonceResp.Body.Close()
	var nonceOut struct {
		CNonce string `json:"c_nonce"`
	}
	_ = json.Unmarshal(nonceRaw, &nonceOut)

	holderJWK := ecPublicJWKMap(&holderPriv.PublicKey, "")
	delete(holderJWK, "use")
	delete(holderJWK, "alg")
	vciProof := signES256CompactJWSForTest(t, holderPriv, map[string]any{
		"typ": auth.OpenID4VCIProofTyp,
		"alg": "ES256",
		"jwk": holderJWK,
	}, map[string]any{
		"iss":   "go-v070-client",
		"aud":   srv.URL,
		"iat":   now.Unix(),
		"nonce": nonceOut.CNonce,
	})
	credBody, _ := json.Marshal(auth.CredentialRequest{
		Format: auth.SDJWTTypDC,
		Proof:  &auth.CredentialProof{ProofType: "jwt", JWT: vciProof},
	})
	credReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/credential", bytes.NewReader(credBody))
	credReq.Header.Set("Content-Type", "application/json")
	credReq.Header.Set("Authorization", "DPoP "+tokOut.AccessToken)
	credReq.Header.Set("DPoP", createDPoPProofForTest(t, dpopPriv, "POST", srv.URL+"/oauth/credential", tokOut.AccessToken))
	credResp, err := http.DefaultClient.Do(credReq)
	if err != nil {
		t.Fatalf("POST /oauth/credential: %v", err)
	}
	credRaw, _ := io.ReadAll(credResp.Body)
	_ = credResp.Body.Close()
	if credResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /oauth/credential, got %d (%s)", credResp.StatusCode, string(credRaw))
	}
	var credOut auth.CredentialResponse
	_ = json.Unmarshal(credRaw, &credOut)

	selectedSD, err := auth.SelectSDJWTDisclosures(credOut.Credential, []string{"email", "roles"})
	if err != nil {
		t.Fatalf("SelectSDJWTDisclosures: %v", err)
	}
	pres, err := auth.CreateSDJWTPresentation(selectedSD, holderPriv, "ES256", srv.URL+"/api/vci/profile", "go-pres-nonce-1", now)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation: %v", err)
	}
	profReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/vci/profile", nil)
	profReq.Header.Set("X-SD-JWT-Presentation", pres)
	profResp, err := http.DefaultClient.Do(profReq)
	if err != nil {
		t.Fatalf("GET /api/vci/profile: %v", err)
	}
	profRaw, _ := io.ReadAll(profResp.Body)
	_ = profResp.Body.Close()
	if profResp.StatusCode != http.StatusOK ||
		!strings.Contains(string(profRaw), "nadia.kouri@rawgo.local") ||
		strings.Contains(string(profRaw), "Confidential Legal Name") {
		t.Fatalf("unexpected /api/vci/profile response: %d %s", profResp.StatusCode, string(profRaw))
	}
	_ = p256EncPub

	// 4. Supplemental Browser WebCrypto ESM <-> Go mvc.App E2E Interop (`@rawgo/frontend@1.6.0`).
	if os.Getenv("RAWGO_SKIP_NODE") != "1" {
		if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
			authModPath, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "index.js"))

			// Expose a test-only authorize helper so the Node ESM script can complete the user-authenticated step cleanly.
			app.Router.Get("/api/test/authorize-v070-esm", func(w http.ResponseWriter, r *http.Request) {
				reqClone := r.Clone(auth.WithPrincipal(r.Context(), &auth.Principal{
					AccountID:       "acct-v070-01",
					Email:           "nadia.kouri@rawgo.local",
					Roles:           []string{"treasury_approver", "vci_holder"},
					Method:          auth.MethodPasskey,
					Assurance:       auth.AssuranceAAL2,
					AuthenticatedAt: time.Now().UTC(),
				}))
				reqClone.URL.Path = "/oauth/authorize"
				rec := httptest.NewRecorder()
				app.OAuth2Server.AuthorizeHandler().ServeHTTP(rec, reqClone)
				if rec.Code != http.StatusFound {
					_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"status": rec.Code, "body": rec.Body.String()})
					return
				}
				u, _ := url.Parse(rec.Header().Get("Location"))
				_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"code": u.Query().Get("code")})
			})

			scriptPath := filepath.Join(tmpDir, "esm_v070_jwe_sdjwt_prf_e2e.mjs")
			scriptSrc := requesttest.NodeCSRFSetup + fmt.Sprintf(`
import {
  JARClient,
  DPoPClient,
  bytesToBase64URL,
  encryptJARRequestObject,
  buildOpenID4VCIProofJWT,
  parseSDJWT,
  createSDJWTPresentation,
  computeWebAuthnPRFSalt,
  deriveWebAuthnPRFKey,
  prepareConditionalPasskeyRequestOptions,
} from %q;

const baseURL = %q;
await installCSRFTransport(baseURL);
const redirectURI = 'http://127.0.0.1:19071/cb';
const clientId = 'esm-v070-browser-wallet';

// A. Verify WebAuthn PRF Salt + HKDF-SHA-256 byte-for-byte parity with Go!
const jsSalt = await computeWebAuthnPRFSalt('rawgo.vault.encryption.v1');
if (Buffer.from(jsSalt).toString('hex') !== %q) {
  throw new Error('PRF salt mismatch vs Go');
}
const prfRaw = Buffer.from(%q, 'hex');
const jsVaultKey = await deriveWebAuthnPRFKey(new Uint8Array(prfRaw), 'rawgo-vault-aes-256-gcm', 32);
if (Buffer.from(jsVaultKey).toString('hex') !== %q) {
  throw new Error('PRF HKDF key mismatch vs Go');
}

// Verify Conditional UI options parser against live /auth/passkeys/login/conditional
const condRes = await fetch(baseURL + '/auth/passkeys/login/conditional', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
  body: JSON.stringify({ enable_prf: true, prf_eval_first: bytesToBase64URL(jsSalt) }),
});
const condJSON = await condRes.json();
const preparedCond = prepareConditionalPasskeyRequestOptions(condJSON);
if (preparedCond.mediation !== 'conditional' || 'allowCredentials' in preparedCond.publicKey) {
  throw new Error('Invalid prepared Conditional UI options');
}

// B. Fetch server JWKS & encrypt ES256 JAR into P-256 ECDH-ES+A256KW JWS-in-JWE -> /oauth/par
const jwksDoc = await (await fetch(baseURL + '/.well-known/jwks.json')).json();
const serverEncJWK = jwksDoc.keys.find((k) => k.kid === 'mvc-jar-enc-p256');
if (!serverEncJWK) throw new Error('missing mvc-jar-enc-p256');

const jar = new JARClient({ clientId, audience: baseURL });
const dpop = new DPoPClient();
const clientJWKS = await jar.getPublicJWKS();

const regRes = await fetch(baseURL + '/api/test/register-v070-client', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
  body: JSON.stringify({ client_id: clientId, redirect_uri: redirectURI, jwks: clientJWKS.keys }),
});
if (!regRes.ok) throw new Error('register failed: ' + regRes.status);

const verifier = 'esm-v070-pkce-verifier-0123456789abcdef0123456789';
const challenge = bytesToBase64URL(new Uint8Array(await globalThis.crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier))));
const signedJAR = await jar.createRequestObject({
  response_type: 'code',
  redirect_uri: redirectURI,
  scope: 'openid credential',
  code_challenge: challenge,
  code_challenge_method: 'S256',
});
const compactJWE = await encryptJARRequestObject(signedJAR, serverEncJWK, { alg: 'ECDH-ES+A256KW' });

const parProof = await dpop.createProof({ method: 'POST', url: baseURL + '/oauth/par' });
const parRes = await fetch(baseURL + '/oauth/par', {
  method: 'POST',
  headers: { 'Content-Type': 'application/x-www-form-urlencoded', DPoP: parProof },
  body: new URLSearchParams({ client_id: clientId, request: compactJWE }).toString(),
});
if (parRes.status !== 201) {
  throw new Error('ESM JWS-in-JWE PAR failed: ' + parRes.status + ' ' + (await parRes.text()));
}
const { request_uri } = await parRes.json();

const authzRes = await fetch(baseURL + '/api/test/authorize-v070-esm?client_id=' + encodeURIComponent(clientId) + '&request_uri=' + encodeURIComponent(request_uri));
const { code } = await authzRes.json();

const tokProof = await dpop.createProof({ method: 'POST', url: baseURL + '/oauth/token' });
const tokRes = await fetch(baseURL + '/oauth/token', {
  method: 'POST',
  headers: { 'Content-Type': 'application/x-www-form-urlencoded', DPoP: tokProof },
  body: new URLSearchParams({
    grant_type: 'authorization_code',
    client_id: clientId,
    code,
    redirect_uri: redirectURI,
    code_verifier: verifier,
  }).toString(),
});
if (tokRes.status !== 200) throw new Error('token exchange failed: ' + tokRes.status);
const { access_token } = await tokRes.json();

// C. OpenID4VCI /oauth/nonce -> buildOpenID4VCIProofJWT -> /oauth/credential -> createSDJWTPresentation -> /api/vci/profile
const { c_nonce } = await (await fetch(baseURL + '/oauth/nonce', { method: 'POST' })).json();
const holderKP = await globalThis.crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']);
const holderPubJWK = await globalThis.crypto.subtle.exportKey('jwk', holderKP.publicKey);

const vciProofJWT = await buildOpenID4VCIProofJWT({
  holderPrivateKey: holderKP.privateKey,
  holderPublicJWK: { kty: 'EC', crv: 'P-256', x: holderPubJWK.x, y: holderPubJWK.y },
  holderAlg: 'ES256',
  aud: baseURL,
  nonce: c_nonce,
  clientId,
});

const credURL = baseURL + '/oauth/credential';
const credDPoP = await dpop.createProof({ method: 'POST', url: credURL, accessToken: access_token });
const credRes = await fetch(credURL, {
  method: 'POST',
  headers: {
    'Content-Type': 'application/json',
    Authorization: 'DPoP ' + access_token,
    DPoP: credDPoP,
  },
  body: JSON.stringify({
    format: 'dc+sd-jwt',
    proof: { proof_type: 'jwt', jwt: vciProofJWT },
  }),
});
if (credRes.status !== 200) {
  throw new Error('OpenID4VCI /oauth/credential failed: ' + credRes.status + ' ' + (await credRes.text()));
}
const { credential } = await credRes.json();
const parsedSD = await parseSDJWT(credential);
if (parsedSD.disclosures.length < 3) {
  throw new Error('Expected >= 3 selective disclosures in issued dc+sd-jwt');
}

const presentation = await createSDJWTPresentation(credential, {
  claimNames: ['email', 'roles'],
  holderPrivateKey: holderKP.privateKey,
  holderAlg: 'ES256',
  aud: baseURL + '/api/vci/profile',
  nonce: 'esm-kb-nonce-99',
});

const profRes = await fetch(baseURL + '/api/vci/profile', {
  headers: { Authorization: 'SD-JWT ' + presentation },
});
if (profRes.status !== 200) {
  throw new Error('/api/vci/profile failed: ' + profRes.status + ' ' + (await profRes.text()));
}
const profBody = await profRes.json();
if (profBody.claims.email !== 'nadia.kouri@rawgo.local' || 'display_name' in profBody.claims) {
  throw new Error('Selective disclosure boundary violated: ' + JSON.stringify(profBody));
}
console.log('INCREMENT6_ESM_V070_INTEROP_OK');
`,
				authModPath,
				srv.URL,
				hex.EncodeToString(prfSalt[:]),
				hex.EncodeToString(fakeAuthenticatorPRF[:]),
				hex.EncodeToString(goDerivedVaultKey),
			)
			if err := os.WriteFile(scriptPath, []byte(scriptSrc), 0o600); err != nil {
				t.Fatalf("write ESM script: %v", err)
			}
			out, runErr := exec.CommandContext(ctx, nodeBin, scriptPath).CombinedOutput()
			if runErr != nil || !strings.Contains(string(out), "INCREMENT6_ESM_V070_INTEROP_OK") {
				t.Fatalf("Node ESM v0.7.0 interop failed: err=%v\nout=%s", runErr, string(out))
			}
		}
	}
}

func TestIncrement6WorkflowC_LedgerV050Camt053ReconcileCamt054AndBCBS248Stress(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment6-ledger-v050")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment6-ledger-v050-secret-key-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	t0 := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	desk, err := app.Ledger.RegisterFXTreasuryDesk("sovereign", ledger.FXTreasuryConfig{
		DeskID:              "SOV-FX-01",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury Bank NA",
	})
	if err != nil {
		t.Fatalf("RegisterFXTreasuryDesk: %v", err)
	}
	if err := desk.FundNostro("EUR", 10_000_000_00, "OPEN-EUR-T2", t0); err != nil {
		t.Fatalf("FundNostro EUR: %v", err)
	}
	if err := desk.FundNostro("USD", 15_000_000_00, "OPEN-USD-FED", t0); err != nil {
		t.Fatalf("FundNostro USD: %v", err)
	}
	if _, err := desk.CreateQuote(ledger.FXQuote{
		QuoteID:       "QT-SOV-EURUSD-1",
		BaseCurrency:  "EUR",
		QuoteCurrency: "USD",
		BidScaled:     108_500_000,
		MidScaled:     108_520_000,
		AskScaled:     108_540_000,
		SpreadBps:     4,
		IssuedAt:      t0,
		ExpiresAt:     t0.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateQuote: %v", err)
	}
	pvpRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "SOV-PVP-001",
		UETR:                "118f4b62-3d19-4c9a-9f11-7102c81a4099",
		QuoteID:             "QT-SOV-EURUSD-1",
		SellCurrency:        "EUR",
		SellAmountMinor:     2_000_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 2_160_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG",
		SettledAt:           t0.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ExecutePvPSettlement: %v", err)
	}

	// 1. Encode ISO 20022 camt.053.001.08 via POST /api/ledger/fx-treasury/camt053/encode.
	camtMsg := ledger.Camt053Message{
		MessageID:        "MSG-SOV-CAMT053-01",
		CreationDateTime: t0.Add(10 * time.Minute),
		Statements: []ledger.Camt053Statement{
			{
				StatementID:         "STMT-SOV-EUR-01",
				CreationDateTime:    t0.Add(10 * time.Minute),
				AccountOtherID:      "T2-RAWG-EUR-01",
				ServicerBIC:         "MARKDEFFXXX",
				Currency:            "EUR",
				OpeningBalanceMinor: 10_000_000_00,
				OpeningBalanceDate:  t0,
				ClosingBalanceMinor: 7_999_965_00, // 10,000,000.00 - 2,000,000.00 PvP - 35.00 fee
				ClosingBalanceDate:  t0.Add(10 * time.Minute),
				Entries: []ledger.Camt053Entry{
					{
						EntryRef:         "NTRY-PVP-001",
						Currency:         "EUR",
						AmountMinor:      2_000_000_00,
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(2 * time.Minute),
						ValueDate:        t0.Add(2 * time.Minute),
						UETR:             pvpRes.UETR,
						UnstructuredInfo: "CLS EUR/USD PvP Leg",
					},
					{
						EntryRef:         "NTRY-FEE-002",
						Currency:         "EUR",
						AmountMinor:      3_500, // 35.00 EUR fee
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(9 * time.Minute),
						ValueDate:        t0.Add(9 * time.Minute),
						UnstructuredInfo: "TARGET2 CORRESPONDENT SERVICE FEE",
					},
				},
			},
		},
	}
	encBody, _ := json.Marshal(camtMsg)
	encReq := httptest.NewRequest(http.MethodPost, "/api/ledger/fx-treasury/camt053/encode", bytes.NewReader(encBody))
	encReq.Header.Set("Content-Type", "application/json")
	encRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, encRec, encReq)
	if encRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/camt053/encode code=%d body=%s", encRec.Code, encRec.Body.String())
	}
	var encOut struct {
		OK         bool   `json:"ok"`
		Camt053XML string `json:"camt053_xml"`
	}
	_ = json.Unmarshal(encRec.Body.Bytes(), &encOut)
	if !encOut.OK || !strings.Contains(encOut.Camt053XML, "camt.053.001.08") {
		t.Fatalf("unexpected camt.053 encode output: %+v", encOut)
	}

	// 2. Reconcile Nostro via POST /api/ledger/fx-treasury/nostro/reconcile (+ verify idempotent replay & 409 Conflict on mutation).
	reconPayload, _ := json.Marshal(map[string]any{
		"desk":        "sovereign",
		"camt053_xml": encOut.Camt053XML,
		"options": ledger.NostroReconcileOptions{
			PostSuspenseAdjustments: true,
			ReconciledAt:            t0.Add(10 * time.Minute),
		},
	})
	reconReq := httptest.NewRequest(http.MethodPost, "/api/ledger/fx-treasury/nostro/reconcile", bytes.NewReader(reconPayload))
	reconReq.Header.Set("Content-Type", "application/json")
	reconRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, reconRec, reconReq)
	if reconRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/nostro/reconcile code=%d body=%s", reconRec.Code, reconRec.Body.String())
	}
	var reconOut struct {
		OK     bool                         `json:"ok"`
		Report ledger.NostroReconcileReport `json:"report"`
	}
	_ = json.Unmarshal(reconRec.Body.Bytes(), &reconOut)
	if !reconOut.OK || !reconOut.Report.ClosingReconciled || !reconOut.Report.TrialBalanceOK ||
		reconOut.Report.ReconciledBookBalanceMinor != 7_999_965_00 || len(reconOut.Report.Matched) != 1 {
		t.Fatalf("unexpected reconciliation report: %+v", reconOut.Report)
	}

	// Mutated statement reusing same StatementID must return 409 Conflict!
	mutStmt := camtMsg.Statements[0]
	mutStmt.ClosingBalanceMinor = 7_999_900_00
	mutStmt.Entries[1].AmountMinor = 10_000
	conflictPayload, _ := json.Marshal(map[string]any{
		"desk":      "sovereign",
		"statement": mutStmt,
		"options":   ledger.NostroReconcileOptions{PostSuspenseAdjustments: true},
	})
	conflictReq := httptest.NewRequest(http.MethodPost, "/api/ledger/fx-treasury/nostro/reconcile", bytes.NewReader(conflictPayload))
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on mutated statement ID, got %d (%s)", conflictRec.Code, conflictRec.Body.String())
	}

	// 3. Ingest real-time camt.054.001.08 notification via POST /api/ledger/fx-treasury/camt054/ingest.
	camt054Payload, _ := json.Marshal(map[string]any{
		"desk": "sovereign",
		"notification": ledger.Camt054Notification{
			MessageID:        "MSG-CAMT054-EUR-01",
			NotificationID:   "NTF-EUR-01",
			CreationDateTime: t0.Add(12 * time.Minute),
			AccountOtherID:   "T2-RAWG-EUR-01",
			ServicerBIC:      "MARKDEFFXXX",
			Currency:         "EUR",
			Entries: []ledger.Camt054Entry{
				{
					EntryRef:       "CAMT054-PDNG-IN-01",
					Currency:       "EUR",
					AmountMinor:    500_000_00,
					CreditDebitInd: "CRDT",
					Status:         "PDNG",
					ValueDate:      t0.Add(30 * time.Minute),
					UETR:           "229e5c73-4e20-4d8b-8a22-8213d92b5099",
				},
			},
		},
	})
	ntfReq := httptest.NewRequest(http.MethodPost, "/api/ledger/fx-treasury/camt054/ingest", bytes.NewReader(camt054Payload))
	ntfReq.Header.Set("Content-Type", "application/json")
	ntfRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, ntfRec, ntfReq)
	if ntfRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/camt054/ingest code=%d body=%s", ntfRec.Code, ntfRec.Body.String())
	}

	// 4. Run BCBS 248 intraday liquidity stress simulation via POST /api/ledger/fx-treasury/liquidity/simulate.
	simPayload, _ := json.Marshal(map[string]any{
		"desk": "sovereign",
		"simulation": ledger.IntradayLiquidityRequest{
			Currency:                 "EUR",
			WindowStart:              t0,
			WindowEnd:                t0.Add(4 * time.Hour),
			BucketMinutes:            15,
			CommittedCreditLineMinor: 2_000_000_00,
			ReserveFloorMinor:        5_000_000_00,
			Scenario: ledger.IntradayStressScenario{
				ScenarioID:             "BCBS248-MVC-E2E",
				CreditLineHaircutBps:   2000, // 20% haircut
				InboundDelayMinutes:    15,
				CounterpartyDefaultIDs: []string{"BNPAFRPPXXX"},
			},
			Events: []ledger.IntradayCashflowEvent{
				{
					EventID:        "DEFAULTED-PVP-OUT",
					Timestamp:      t0.Add(45 * time.Minute),
					Currency:       "EUR",
					AmountMinor:    3_000_000_00,
					Direction:      "DBIT",
					CounterpartyID: "BNPAFRPPXXX",
					PvPProtected:   true,
				},
				{
					EventID:                    "CLS-TIMED-PAYIN",
					Timestamp:                  t0.Add(60 * time.Minute),
					Currency:                   "EUR",
					AmountMinor:                1_500_000_00,
					Direction:                  "DBIT",
					CounterpartyID:             "DEUTDEFFXXX",
					TimeSpecificObligationFlag: true,
				},
			},
		},
	})
	simReq := httptest.NewRequest(http.MethodPost, "/api/ledger/fx-treasury/liquidity/simulate", bytes.NewReader(simPayload))
	simReq.Header.Set("Content-Type", "application/json")
	simRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, simRec, simReq)
	if simRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/liquidity/simulate code=%d body=%s", simRec.Code, simRec.Body.String())
	}
	var simOut struct {
		OK     bool                           `json:"ok"`
		Report ledger.IntradayLiquidityReport `json:"report"`
	}
	_ = json.Unmarshal(simRec.Body.Bytes(), &simOut)
	if !simOut.OK ||
		simOut.Report.OpeningNostroReserveMinor != 7_999_965_00 ||
		simOut.Report.AvailableCreditLineMinor != 1_600_000_00 ||
		simOut.Report.PvPProtectedOutflowsSavedMinor != 3_000_000_00 ||
		simOut.Report.HerstattExposureMinor != 0 ||
		simOut.Report.TotalGrossInflowsMinor != 500_000_00 { // picked up PDNG camt.054 inflow automatically!
		t.Fatalf("unexpected BCBS 248 report: %+v", simOut.Report)
	}
}

func TestIncrement6WorkflowD_UnifiedV070CgroupV2HierarchyProbeAndTelemetry(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment6-unified-v070")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment6-unified-v070-secret-key-32b!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify synthetic multi-level cgroup v2 hierarchy probe + MemoryHighBytes + pressure/throttle telemetry + cgroup.kill.
	fakeCgroupRoot := filepath.Join(tmpDir, "sysfs-cgroup")
	leafParent := filepath.Join(fakeCgroupRoot, "rawgo.slice", "workers.slice")
	if err := os.MkdirAll(leafParent, 0o755); err != nil {
		t.Fatalf("mkdir fake cgroup root: %v", err)
	}
	_ = os.WriteFile(filepath.Join(fakeCgroupRoot, "cgroup.controllers"), []byte("cpu memory pids io\n"), 0o644)
	_ = os.WriteFile(filepath.Join(fakeCgroupRoot, "cgroup.subtree_control"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(fakeCgroupRoot, "rawgo.slice", "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644)
	_ = os.WriteFile(filepath.Join(fakeCgroupRoot, "rawgo.slice", "cgroup.subtree_control"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(leafParent, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644)
	_ = os.WriteFile(filepath.Join(leafParent, "cgroup.subtree_control"), []byte(""), 0o644)

	probe := app.ProbeCgroupV2Hierarchy(leafParent)
	if !probe.Available || !probe.DelegatedWritable || len(probe.Controllers) < 3 {
		t.Fatalf("expected synthetic cgroup v2 hierarchy probe to report available+delegated_writable, got %+v", probe)
	}

	// 2. Register an isolated SubprocessPool enrolled in the synthetic cgroup v2 hierarchy and verify
	// top-down subtree_control delegation, memory.high, pressure/throttle telemetry, and /_rawgo/unified/subprocess-pools.
	poolCfg := rawunified.DefaultSubprocessPoolConfig(os.Args[0], "-test.run=^TestMVCIsolatedSubprocessWorkerHelper$")
	poolCfg.Env = []string{"RAWGO_MVC_ISOLATED_WORKER=1"}
	poolCfg.MaxWorkers = 1
	poolCfg.PrewarmWorkers = 1
	poolCfg.ResourceProfile = rawunified.SubprocessResourceProfile{
		IsolateProcessGroup: true,
		IsolateTempDir:      true,
		CleanEnv:            true,
		AllowedEnvKeys:      []string{"PATH", "HOME", "SYSTEMROOT", "TMPDIR"},
		CgroupV2: &rawunified.SubprocessCgroupV2Config{
			MountRoot:       fakeCgroupRoot,
			SlicePath:       "rawgo.slice/workers.slice",
			MemoryHighBytes: 96 << 20,
			MemoryMaxBytes:  128 << 20,
			CPUQuotaMicros:  150_000,
			CPUPeriodMicros: 100_000,
			PidsMax:         64,
			StrictEnforce:   true,
		},
	}

	pool, err := app.NewSubprocessPool(poolCfg)
	if err != nil {
		t.Fatalf("app.NewSubprocessPool: %v", err)
	}
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}

	// Verify top-down controller delegation wrote "+memory +cpu +pids" into parent subtree_control files.
	for _, scFile := range []string{
		filepath.Join(fakeCgroupRoot, "cgroup.subtree_control"),
		filepath.Join(fakeCgroupRoot, "rawgo.slice", "cgroup.subtree_control"),
		filepath.Join(leafParent, "cgroup.subtree_control"),
	} {
		scBytes, rErr := os.ReadFile(scFile)
		if rErr != nil || !strings.Contains(string(scBytes), "+memory") || !strings.Contains(string(scBytes), "+cpu") || !strings.Contains(string(scBytes), "+pids") {
			t.Fatalf("expected top-down subtree_control delegation in %s, got %q (err=%v)", scFile, string(scBytes), rErr)
		}
	}

	wStats := pool.WorkerResourceStats()
	if len(wStats) != 1 || !wStats[0].CgroupApplied || wStats[0].CgroupLeafDir == "" {
		t.Fatalf("expected 1 cgroup-enrolled worker, got %+v", wStats)
	}
	cgPath := wStats[0].CgroupLeafDir

	memHighRaw, err := os.ReadFile(filepath.Join(cgPath, "memory.high"))
	if err != nil || strings.TrimSpace(string(memHighRaw)) != fmt.Sprintf("%d", 96<<20) {
		t.Fatalf("expected memory.high=%d in %s, got %q (err=%v)", 96<<20, cgPath, string(memHighRaw), err)
	}

	// Seed synthetic kernel telemetry counters inside leaf cgroup before sampling.
	_ = os.WriteFile(filepath.Join(cgPath, "memory.peak"), []byte("67108864\n"), 0o644)
	_ = os.WriteFile(filepath.Join(cgPath, "memory.events"), []byte("low 0\nhigh 7\nmax 2\noom 0\noom_kill 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(cgPath, "cpu.stat"), []byte("usage_usec 850000\nnr_periods 40\nnr_throttled 5\nthrottled_usec 120000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(cgPath, "pids.events"), []byte("max 3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(cgPath, "cgroup.kill"), []byte(""), 0o644)

	isoOut, err := pool.Execute(ctx, "inspect_isolation", nil)
	if err != nil || len(isoOut) == 0 {
		t.Fatalf("pool.Execute inspect_isolation: out=%q err=%v", string(isoOut), err)
	}

	sampled := pool.WorkerResourceStats()
	if len(sampled) != 1 ||
		sampled[0].CgroupMemoryPeakBytes != 67108864 ||
		sampled[0].CgroupMemoryHighEvents != 7 ||
		sampled[0].CgroupMemoryMaxEvents != 2 ||
		sampled[0].CgroupOOMKillEvents != 1 ||
		sampled[0].CgroupCPUThrottledPeriods != 5 ||
		sampled[0].CgroupCPUThrottledMicros != 120000 ||
		sampled[0].CgroupPidsMaxEvents != 3 {
		t.Fatalf("unexpected sampled cgroup v2 worker stats: %+v", sampled)
	}

	diagRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, diagRec, httptest.NewRequest(http.MethodGet, "/_rawgo/unified/subprocess-pools", nil))
	if diagRec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/unified/subprocess-pools code=%d body=%s", diagRec.Code, diagRec.Body.String())
	}
	var diagBody map[string]any
	if err := json.Unmarshal(diagRec.Body.Bytes(), &diagBody); err != nil {
		t.Fatalf("unmarshal subprocess-pools diagnostics: %v", err)
	}
	if diagBody["version"] != rawunified.Version || diagBody["cgroup_v2_probe"] == nil {
		t.Fatalf("expected unified version %s and cgroup_v2_probe, got %+v", rawunified.Version, diagBody)
	}

	if err := pool.Shutdown(ctx); err != nil {
		t.Fatalf("pool.Shutdown: %v", err)
	}
	if _, statErr := os.Stat(cgPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected leaf cgroup directory %s to be removed on shutdown", cgPath)
	}
	reaped, ok := pool.LastReapedWorkerStats()
	if !ok || reaped.CgroupMemoryHighEvents != 7 || reaped.CgroupCPUThrottledPeriods != 5 {
		t.Fatalf("expected LastReapedWorkerStats to preserve cgroup telemetry, got ok=%v stats=%+v", ok, reaped)
	}
}
