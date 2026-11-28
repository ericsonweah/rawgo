package mvc

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

func TestIncrement9WorkflowA_SQLiteV0110WALStreamRTreeKNNAndGroupingSetsMVC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment9-sqlite-v0110")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment9-sqlite-v0110-secret32!")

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

	// 1. Verify IntegratedPrimitives() & GET /_rawgo/sqlite/status report v0.11.0 capabilities.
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
	if statusBody["primitive_version"] != "v0.17.0" ||
		statusBody["wal_stream_replication_supported"] != true ||
		statusBody["rtree_aux_knn_geometry_supported"] != true ||
		statusBody["grouping_sets_rollup_cube_supported"] != true {
		t.Fatalf("unexpected /_rawgo/sqlite/status payload: %+v", statusBody)
	}

	postJSON := func(route string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", route, err)
		}
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	// 2. Physical WAL-Frame Streaming Replication (`RGW1`):
	//    Bootstrap replica via POST /api/sqlite/wal-stream/snapshot, commit multi-statement DML + R*-Tree updates,
	//    export delta via POST /api/sqlite/wal-stream/export, verify tampered CRC32C rejection, apply via
	//    POST /api/sqlite/wal-stream/apply, verify idempotent replay, and verify /usr/bin/sqlite3 integrity_check == "ok".
	primaryPath := filepath.Join(tmpDir, "primary_v0110.sqlite")
	replicaPath := filepath.Join(tmpDir, "replica_v0110.sqlite")

	primaryEng, err := app.SQLite.OpenEngine(primaryPath)
	if err != nil {
		t.Fatalf("OpenEngine(primary): %v", err)
	}

	if _, err := primaryEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE fx_trades (
			id INTEGER PRIMARY KEY,
			region TEXT NOT NULL,
			desk TEXT NOT NULL,
			ccy TEXT NOT NULL,
			notional_minor INTEGER NOT NULL
		);
		INSERT INTO fx_trades VALUES
			(1, 'AMER', 'SPOT', 'USD', 5000000),
			(2, 'AMER', 'NDF',  'USD', 3000000),
			(3, 'EMEA', 'SPOT', 'EUR', 4000000),
			(4, 'EMEA', 'SWAPS','EUR', 6000000),
			(5, 'APAC', 'SPOT', 'JPY', 2500000);
		CREATE VIRTUAL TABLE hub_spatial USING rtree(id, minX, maxX, minY, maxY, +hub_code, +tier);
		INSERT INTO hub_spatial VALUES
			(101, -74.02, -73.99, 40.70, 40.73, 'NYC-FEDWIRE', 1),
			(102,  -0.11,  -0.07, 51.50, 51.53, 'LON-CHAPS',   1),
			(103,   8.66,   8.70, 50.10, 50.13, 'FRA-T2',      1),
			(104, 103.84, 103.87,  1.27,  1.30, 'SGP-MEPS',    2),
			(105, 139.75, 139.79, 35.67, 35.70, 'TYO-BOJNET',  1);
	`); err != nil {
		t.Fatalf("seed primary: %v", err)
	}

	snapRec := postJSON("/api/sqlite/wal-stream/snapshot", map[string]any{
		"database":    primaryPath,
		"destination": replicaPath,
	})
	if snapRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/wal-stream/snapshot code=%d body=%s", snapRec.Code, snapRec.Body.String())
	}
	var snapOut struct {
		OK          bool                          `json:"ok"`
		Destination string                        `json:"destination"`
		Position    sqlite.WALReplicationPosition `json:"position"`
	}
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snapOut); err != nil {
		t.Fatalf("unmarshal snapshot response: %v", err)
	}

	// Commit incremental updates (including SAVEPOINT rollback inside a transaction to ensure rolled-back pages never leak).
	if _, err := primaryEng.Exec(ctx, `
		BEGIN;
		INSERT INTO fx_trades VALUES (6, 'APAC', 'NDF', 'SGD', 3500000);
		SAVEPOINT sp_drop;
		INSERT INTO fx_trades VALUES (999, 'LEAK', 'LEAK', 'USD', 9999999);
		ROLLBACK TO sp_drop;
		RELEASE sp_drop;
		UPDATE fx_trades SET notional_minor = 5500000 WHERE id = 1;
		INSERT INTO hub_spatial VALUES (106, 8.52, 8.56, 47.36, 47.39, 'ZRH-SIC', 1);
		COMMIT;
	`); err != nil {
		t.Fatalf("incremental primary DML: %v", err)
	}

	exportRec := postJSON("/api/sqlite/wal-stream/export", map[string]any{
		"database":         primaryPath,
		"after_commit_seq": snapOut.Position.CommitSeq,
	})
	if exportRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/wal-stream/export code=%d body=%s", exportRec.Code, exportRec.Body.String())
	}
	var exportOut struct {
		OK         bool                          `json:"ok"`
		BatchB64   string                        `json:"batch_b64"`
		ByteLength int                           `json:"byte_length"`
		Position   sqlite.WALReplicationPosition `json:"position"`
	}
	if err := json.Unmarshal(exportRec.Body.Bytes(), &exportOut); err != nil {
		t.Fatalf("unmarshal export response: %v", err)
	}
	rawBatch, err := base64.StdEncoding.DecodeString(exportOut.BatchB64)
	if err != nil || len(rawBatch) < 8 || string(rawBatch[:4]) != "RGW1" {
		t.Fatalf("expected RGW1 physical WAL stream batch, len=%d err=%v", len(rawBatch), err)
	}

	// Tamper 1 byte in the RGW1 frame payload -> replica MUST reject with 422 and preserve snapshot state!
	tampered := append([]byte(nil), rawBatch...)
	tampered[len(tampered)-2] ^= 0x5a
	badApplyRec := postJSON("/api/sqlite/wal-stream/apply", map[string]any{
		"database":  replicaPath,
		"batch_b64": base64.StdEncoding.EncodeToString(tampered),
	})
	if badApplyRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 rejecting tampered RGW1 CRC32C batch, got %d (%s)", badApplyRec.Code, badApplyRec.Body.String())
	}

	// Apply intact RGW1 batch, then replay the exact same batch idempotently!
	for attempt := 1; attempt <= 2; attempt++ {
		applyRec := postJSON("/api/sqlite/wal-stream/apply", map[string]any{
			"database":  replicaPath,
			"batch_b64": exportOut.BatchB64,
		})
		if applyRec.Code != http.StatusOK {
			t.Fatalf("POST /api/sqlite/wal-stream/apply (attempt %d) code=%d body=%s", attempt, applyRec.Code, applyRec.Body.String())
		}
	}

	// 3. Verify SQL:1999 `GROUP BY CUBE(region, desk)` + MSB-to-LSB `GROUPING(region, desk)` on the WAL-replicated replica!
	replicaEng, err := app.SQLite.OpenEngine(replicaPath)
	if err != nil {
		t.Fatalf("OpenEngine(replica): %v", err)
	}
	cubeQR, err := replicaEng.Query(ctx, `
		SELECT COALESCE(region, 'ALL_REGIONS') AS r,
		       COALESCE(desk, 'ALL_DESKS') AS d,
		       GROUPING(region, desk) AS gmask,
		       COUNT(*) AS cnt,
		       SUM(notional_minor) AS total_minor
		FROM fx_trades
		GROUP BY CUBE(region, desk)
		ORDER BY gmask DESC, r ASC, d ASC
	`)
	if err != nil {
		t.Fatalf("GROUP BY CUBE on replica: %v", err)
	}
	if len(cubeQR.Rows) == 0 {
		t.Fatalf("expected CUBE rows on replica")
	}
	grandRow := cubeQR.Rows[0]
	if grandRow[0].Text() != "ALL_REGIONS" || grandRow[1].Text() != "ALL_DESKS" ||
		grandRow[2].Int64() != 3 || grandRow[3].Int64() != 6 || grandRow[4].Int64() != 24500000 {
		t.Fatalf("unexpected CUBE grand total row on replica: r=%q d=%q gmask=%d cnt=%d sum=%d",
			grandRow[0].Text(), grandRow[1].Text(), grandRow[2].Int64(), grandRow[3].Int64(), grandRow[4].Int64())
	}

	// 4. Verify R*-Tree +aux payload columns, POST /api/sqlite/rtree/knn, built-in `rtree_circle` / `rtree_polygon`,
	//    and custom `app.SQLite.RegisterRTreeGeometry` on the replicated R*-Tree!
	knnRec := postJSON("/api/sqlite/rtree/knn", map[string]any{
		"database": replicaPath,
		"table":    "hub_spatial",
		"point":    []float64{8.60, 49.00}, // between Zurich & Frankfurt (Frankfurt 8.68,50.115 vs Zurich 8.54,47.375)
		"k":        2,
	})
	if knnRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sqlite/rtree/knn code=%d body=%s", knnRec.Code, knnRec.Body.String())
	}
	var knnResp struct {
		OK        bool                  `json:"ok"`
		Hits      []sqlite.RTreeKNNHit  `json:"hits"`
		ScanStats sqlite.RTreeScanStats `json:"scan_stats"`
	}
	if err := json.Unmarshal(knnRec.Body.Bytes(), &knnResp); err != nil {
		t.Fatalf("unmarshal rtree/knn: %v", err)
	}
	if len(knnResp.Hits) != 2 || knnResp.Hits[0].RowID != 103 || knnResp.Hits[1].RowID != 106 {
		t.Fatalf("expected k-NN top-2 [103 FRA-T2, 106 ZRH-SIC], got %+v", knnResp.Hits)
	}
	directHits, _, err := app.SQLite.QueryRTreeKNN(ctx, replicaPath, "hub_spatial", []float64{8.60, 49.00}, 2)
	if err != nil || len(directHits) != 2 || len(directHits[1].AuxValues) < 2 || directHits[1].AuxValues[0].Text() != "ZRH-SIC" {
		t.Fatalf("expected +aux column ZRH-SIC reconstructed without base-table join, got hits=%+v err=%v", directHits, err)
	}

	// Built-in `rtree_circle` & custom `RegisterRTreeGeometry` (`lon_band`) queries
	circleQR, err := replicaEng.Query(ctx, `
		SELECT id, hub_code FROM hub_spatial
		WHERE id MATCH rtree_circle(8.60, 48.80, 3.0)
		ORDER BY id ASC
	`)
	if err != nil {
		t.Fatalf("rtree_circle query: %v", err)
	}
	if len(circleQR.Rows) != 2 || circleQR.Rows[0][1].Text() != "FRA-T2" || circleQR.Rows[1][1].Text() != "ZRH-SIC" {
		t.Fatalf("unexpected rtree_circle hits: %+v", circleQR.Rows)
	}

	if err := app.SQLite.RegisterRTreeGeometry(replicaPath, "lon_band", func(params []float64, mins, maxs []float64) (sqlite.RTreeGeomRelation, error) {
		if len(params) != 2 || len(mins) < 1 || len(maxs) < 1 {
			return sqlite.RTreeDisjoint, nil
		}
		lo, hi := params[0], params[1]
		if maxs[0] < lo || mins[0] > hi {
			return sqlite.RTreeDisjoint, nil
		}
		if mins[0] >= lo && maxs[0] <= hi {
			return sqlite.RTreeFullyWithin, nil
		}
		return sqlite.RTreePartlyWithin, nil
	}); err != nil {
		t.Fatalf("RegisterRTreeGeometry: %v", err)
	}
	bandQR, err := replicaEng.Query(ctx, `SELECT hub_code FROM hub_spatial WHERE id MATCH lon_band(100.0, 145.0) ORDER BY id ASC`)
	if err != nil || len(bandQR.Rows) != 2 || bandQR.Rows[0][0].Text() != "SGP-MEPS" || bandQR.Rows[1][0].Text() != "TYO-BOJNET" {
		t.Fatalf("unexpected custom lon_band R-Tree geometry result: rows=%+v err=%v", bandQR, err)
	}

	// Verify /usr/bin/sqlite3 PRAGMA integrity_check == "ok" on checkpointed replica file!
	if _, err := replicaEng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("replica wal_checkpoint(TRUNCATE): %v", err)
	}
	if sqlite3Bin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.Command(sqlite3Bin, replicaPath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 integrity_check failed on WAL-streamed replica: err=%v out=%s", cmdErr, string(out))
		}
	}

	// 5. Also verify physical WAL-frame streaming across AES-256-GCM OpenEncrypted primary -> replica!
	encKey := make([]byte, sqlite.CipherKeySize)
	for i := range encKey {
		encKey[i] = byte(0x31 + i)
	}
	encPrimaryPath := filepath.Join(tmpDir, "enc_primary.sqlite")
	encReplicaPath := filepath.Join(tmpDir, "enc_replica.sqlite")
	encPrimary, err := app.SQLite.OpenEncryptedEngine(encPrimaryPath, encKey)
	if err != nil {
		t.Fatalf("OpenEncryptedEngine(primary): %v", err)
	}
	if _, err := encPrimary.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE vault_secrets (k TEXT PRIMARY KEY, v TEXT NOT NULL);
		INSERT INTO vault_secrets VALUES ('k1', 'alpha');
	`); err != nil {
		t.Fatalf("seed encrypted primary: %v", err)
	}
	encPos0, err := encPrimary.SnapshotWithPosition(ctx, encReplicaPath)
	if err != nil {
		t.Fatalf("encrypted SnapshotWithPosition: %v", err)
	}
	if _, err := encPrimary.Exec(ctx, `INSERT INTO vault_secrets VALUES ('k2', 'bravo-streamed')`); err != nil {
		t.Fatalf("encrypted delta insert: %v", err)
	}
	encBatch, _, err := encPrimary.ExportWALFramesSince(encPos0.CommitSeq)
	if err != nil {
		t.Fatalf("encrypted ExportWALFramesSince: %v", err)
	}
	encReplica, err := app.SQLite.OpenEncryptedEngine(encReplicaPath, encKey)
	if err != nil {
		t.Fatalf("OpenEncryptedEngine(replica): %v", err)
	}
	if _, err := encReplica.ApplyWALStreamBatch(ctx, encBatch); err != nil {
		t.Fatalf("encrypted ApplyWALStreamBatch: %v", err)
	}
	encQR, err := encReplica.Query(ctx, `SELECT v FROM vault_secrets WHERE k = 'k2'`)
	if err != nil || len(encQR.Rows) != 1 || encQR.Rows[0][0].Text() != "bravo-streamed" {
		t.Fatalf("encrypted WAL replica missing k2: qr=%+v err=%v", encQR, err)
	}
}

func TestIncrement9WorkflowB_OpenID4VCITokenExchangeAndCAEPBrowserLiveNodeESM(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// Allocate a local listener URL first so OAUTH_ISSUER matches srv.URL!
	probeLn := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	probeLn.Start()
	issuerURL := probeLn.URL

	cfg := config.New()
	cfg.Set("APP_NAME", "increment9-auth-v0100")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment9-auth-v0100-secret-32b!")
	cfg.Set("OAUTH_ISSUER", issuerURL)
	cfg.Set("OAUTH_ALLOW_LOOPBACK_REDIRECT", "true")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		probeLn.Close()
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	probeLn.Config.Handler = app.Router
	srv := probeLn
	defer srv.Close()

	// 1. Seed account + OpenID4VCI Credential Offers (one immediate batch offer with PIN `739184`, one deferred offer).
	pwHash, _ := app.Auth.Hasher().HashContext(ctx, "HolderPass!2026")
	_ = app.Auth.Store().CreateAccount(ctx, &auth.Account{
		ID:            "holder-vci-01",
		Email:         "elena.vance@rawgo.example",
		Username:      "evance",
		DisplayName:   "Elena Vance",
		EmailVerified: true,
		PasswordHash:  pwHash,
		Status:        auth.StatusActive,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	_, statusURI, err := app.RegisterCredentialStatusList("vci-batch-1", 512, 1)
	if err != nil {
		t.Fatalf("RegisterCredentialStatusList: %v", err)
	}

	_, offerURI, err := app.CreateCredentialOffer(auth.CredentialOfferOptions{
		CredentialConfigurationIDs: []string{"IdentityCredential", "MobileDrivingLicense"},
		IncludePreAuthorizedCode:   true,
		TxCode: &auth.TxCodeSpec{
			InputMode:   "numeric",
			Length:      6,
			Description: "6-digit hardware wallet PIN",
		},
		TxCodeValue: "739184",
		Subject:     "holder-vci-01",
		AccountID:   "holder-vci-01",
		TenantID:    "default",
		Status:      &auth.StatusListReference{URI: statusURI, Idx: 7},
		Claims: map[string]any{
			"given_name":  "Elena",
			"family_name": "Vance",
			"desk_role":   "Senior FX Dealer",
		},
		MDOCNameSpaces: map[string]map[string]any{
			auth.MDOCDefaultNamespaceMDL: {
				"family_name": "Vance",
				"given_name":  "Elena",
				"age_over_21": true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateCredentialOffer(batch): %v", err)
	}

	_, deferredOfferURI, err := app.CreateCredentialOffer(auth.CredentialOfferOptions{
		CredentialConfigurationIDs: []string{"IdentityCredential"},
		IncludePreAuthorizedCode:   true,
		Subject:                    "holder-vci-01",
		AccountID:                  "holder-vci-01",
		TenantID:                   "default",
		Deferred:                   true,
		Claims: map[string]any{
			"given_name": "Elena",
			"clearance":  "TIER1_TREASURY",
		},
	})
	if err != nil {
		t.Fatalf("CreateCredentialOffer(deferred): %v", err)
	}

	// Route allowing the Node test harness to trigger background institutional approval of a deferred `transaction_id`.
	app.Router.Post("/api/test/vci/complete-deferred", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TransactionID string `json:"transaction_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := app.CompleteDeferredCredential(body.TransactionID, nil); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// 2. Configure RFC 8693 Token Exchange actor clients & subject token with `may_act` constraint!
	edgeSecretHash, _ := app.Auth.Hasher().HashContext(ctx, "edge-secret-2026")
	riskSecretHash, _ := app.Auth.Hasher().HashContext(ctx, "risk-secret-2026")
	rogueSecretHash, _ := app.Auth.Hasher().HashContext(ctx, "rogue-secret-2026")
	for _, cl := range []auth.OAuthClientConfig{
		{
			ClientID:          "edge-gateway",
			ClientSecretHash:  edgeSecretHash,
			AllowedGrantTypes: []string{auth.GrantTypeTokenExchange, auth.GrantTypeClientCredentials},
			AllowedScopes:     []string{"openid", "fx:quote", "fx:settle", "fx:admin"},
			Audiences:         []string{"https://risk.rawgo.example", "https://ledger.rawgo.example"},
		},
		{
			ClientID:          "risk-service",
			ClientSecretHash:  riskSecretHash,
			AllowedGrantTypes: []string{auth.GrantTypeTokenExchange, auth.GrantTypeClientCredentials},
			AllowedScopes:     []string{"openid", "fx:quote", "fx:settle"},
			Audiences:         []string{"https://ledger.rawgo.example"},
		},
		{
			ClientID:          "rogue-service",
			ClientSecretHash:  rogueSecretHash,
			AllowedGrantTypes: []string{auth.GrantTypeTokenExchange},
			AllowedScopes:     []string{"openid", "fx:quote"},
			Audiences:         []string{"https://ledger.rawgo.example"},
		},
		{
			ClientID:          "caep-spa",
			Public:            true,
			RedirectURIs:      []string{"http://127.0.0.1:19888/cb"},
			AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode},
			AllowedScopes:     []string{"openid", "payments:wire"},
		},
	} {
		if err := app.OAuth2Server.RegisterClient(cl); err != nil {
			t.Fatalf("RegisterClient(%s): %v", cl.ClientID, err)
		}
	}

	userSubjectToken, err := app.MintSubjectTokenWithMayAct(
		"holder-vci-01",
		"caep-spa",
		"openid fx:quote fx:settle",
		map[string]any{"client_id": "edge-gateway"},
		15*time.Minute,
	)
	if err != nil {
		t.Fatalf("MintSubjectTokenWithMayAct: %v", err)
	}
	edgeActorTokResp, err := app.OAuth2Server.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeClientCredentials,
		ClientID:     "edge-gateway",
		ClientSecret: "edge-secret-2026",
		Scopes:       []string{"fx:quote", "fx:settle"},
	})
	if err != nil {
		t.Fatalf("mint edge actor token: %v", err)
	}
	riskActorTokResp, err := app.OAuth2Server.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:    auth.GrantTypeClientCredentials,
		ClientID:     "risk-service",
		ClientSecret: "risk-secret-2026",
		Scopes:       []string{"fx:quote"},
	})
	if err != nil {
		t.Fatalf("mint risk actor token: %v", err)
	}

	// 3. Mint an unexpired AAL3 Passkey access token for `holder-vci-01` and mount a protected route
	//    guarded by `app.RequireCAEPAuth` (`RequiredACRs: [ACRPhishingResistantHardware]`)!
	pkceVerifier := "caep-v0100-pkce-verifier-0123456789abcdef0123456789abcdef"
	parForm := url.Values{
		"client_id":             {"caep-spa"},
		"response_type":         {"code"},
		"redirect_uri":          {"http://127.0.0.1:19888/cb"},
		"scope":                 {"openid payments:wire"},
		"code_challenge":        {auth.ComputePKCES256Challenge(pkceVerifier)},
		"code_challenge_method": {"S256"},
		"acr_values":            {auth.ACRPhishingResistantHardware},
		"state":                 {"st-caep"},
	}
	parReq := httptest.NewRequest(http.MethodPost, "/oauth/par", strings.NewReader(parForm.Encode()))
	parReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	parRec := httptest.NewRecorder()
	app.Router.ServeHTTP(parRec, parReq)
	if parRec.Code != http.StatusCreated {
		t.Fatalf("POST /oauth/par code=%d body=%s", parRec.Code, parRec.Body.String())
	}
	var parOut struct {
		RequestURI string `json:"request_uri"`
	}
	_ = json.Unmarshal(parRec.Body.Bytes(), &parOut)

	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=caep-spa&request_uri="+url.QueryEscape(parOut.RequestURI), nil)
	authCtx := auth.WithPrincipal(authReq.Context(), &auth.Principal{
		AccountID:       "holder-vci-01",
		TenantID:        "default",
		Method:          auth.MethodPasskey,
		Assurance:       auth.AssuranceAAL2,
		AuthenticatedAt: time.Now().UTC(),
	})
	authRec := httptest.NewRecorder()
	app.OAuth2Server.AuthorizeHandler().ServeHTTP(authRec, authReq.WithContext(authCtx))
	if authRec.Code != http.StatusFound {
		t.Fatalf("AuthorizeHandler code=%d body=%s", authRec.Code, authRec.Body.String())
	}
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	tokForm := url.Values{
		"grant_type":    {auth.GrantTypeAuthorizationCode},
		"client_id":     {"caep-spa"},
		"code":          {loc.Query().Get("code")},
		"redirect_uri":  {"http://127.0.0.1:19888/cb"},
		"code_verifier": {pkceVerifier},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	app.Router.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token (caep-spa) code=%d body=%s", tokRec.Code, tokRec.Body.String())
	}
	var caepTokOut struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &caepTokOut)

	app.Router.Post("/api/increment9/caep-wire", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "wire_status": "EXECUTED"})
	}, app.RequireCAEPAuth(auth.StepUpPolicy{
		RequiredACRs: []string{auth.ACRPhishingResistantHardware},
		Scope:        "payments:wire",
	}))

	// Register an RFC 8936 Poll SSF stream via POST /oauth/ssf/streams and expose a helper route to publish CAEP events!
	streamBody, _ := json.Marshal(auth.CAEPStreamConfig{
		Audience:       []string{"https://rp.rawgo.example"},
		DeliveryMethod: auth.SSFDeliveryMethodPoll,
	})
	streamReq := httptest.NewRequest(http.MethodPost, "/oauth/ssf/streams", bytes.NewReader(streamBody))
	streamReq.Header.Set("Content-Type", "application/json")
	streamRec := httptest.NewRecorder()
	app.Router.ServeHTTP(streamRec, streamReq)
	if streamRec.Code != http.StatusCreated {
		t.Fatalf("POST /oauth/ssf/streams code=%d body=%s", streamRec.Code, streamRec.Body.String())
	}
	var pollStream auth.CAEPStreamConfig
	_ = json.Unmarshal(streamRec.Body.Bytes(), &pollStream)

	app.Router.Post("/api/test/ssf/publish", func(w http.ResponseWriter, r *http.Request) {
		var req auth.PublishCAEPEventRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		ev, err := app.PublishCAEPEvent(r.Context(), req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, ev)
	})

	nodeBin, nodeErr := exec.LookPath("node")
	if os.Getenv("RAWGO_SKIP_NODE") != "1" && nodeErr == nil {
		feIndex, _ := filepath.Abs(filepath.Join("..", "frontend", "index.js"))
		feVCI, _ := filepath.Abs(filepath.Join("..", "frontend", "auth", "openid4vci_tokenexchange_caep.js"))
		scriptPath := filepath.Join(tmpDir, "interop_v0100.mjs")
		scriptSrc := requesttest.NodeCSRFSetup + fmt.Sprintf(`
import assert from 'node:assert/strict';
import { RAWGO_FRONTEND_VERSION } from %q;
import {
  CREDENTIAL_FORMAT_SD_JWT_VC,
  CREDENTIAL_FORMAT_MSO_MDOC,
  TOKEN_TYPE_ACCESS_TOKEN,
  parseCredentialOffer,
  createOpenID4VCIKeyProof,
  exchangePreAuthorizedCode,
  requestVerifiableCredential,
  requestBatchVerifiableCredentials,
  pollDeferredCredential,
  exchangeTokenRFC8693,
  extractDelegationChain,
  pollCAEPStream,
  CAEPClientSessionGuard,
} from %q;

assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0');

const baseURL = %q;
await installCSRFTransport(baseURL);
const batchOfferURI = %q;
const deferredOfferURI = %q;
const userSubjectToken = %q;
const edgeActorToken = %q;
const riskActorToken = %q;
const caepAccessToken = %q;
const ssfStreamId = %q;

// 1. OpenID4VCI 1.0 Discovery, Pre-Authorized PIN Check, Batch SD-JWT + mdoc Issuance & Deferred Issuance
const meta = await (await fetch(baseURL + '/.well-known/openid-credential-issuer')).json();
assert.equal(meta.credential_issuer, baseURL);
assert.ok(meta.credential_configurations_supported.IdentityCredential);
assert.ok(meta.credential_configurations_supported.MobileDrivingLicense);

const offer = parseCredentialOffer(batchOfferURI);
assert.equal(offer.preAuthorized.txCode.length, 6);

// Wrong tx_code PIN must fail
await assert.rejects(
  () => exchangePreAuthorizedCode({
    tokenEndpoint: meta.token_endpoint || (baseURL + '/oauth/token'),
    preAuthorizedCode: offer.preAuthorized.preAuthorizedCode,
    txCode: '000000',
  }),
);

// Correct tx_code PIN succeeds and returns c_nonce
const vciTok = await exchangePreAuthorizedCode({
  tokenEndpoint: meta.token_endpoint || (baseURL + '/oauth/token'),
  preAuthorizedCode: offer.preAuthorized.preAuthorizedCode,
  txCode: '739184',
});
assert.ok(vciTok.accessToken);
assert.ok(vciTok.cNonce);

const holderES256 = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']);
const holderPubJWK = await crypto.subtle.exportKey('jwk', holderES256.publicKey);
const proof1 = await createOpenID4VCIKeyProof({
  privateKey: holderES256.privateKey,
  publicJwk: holderPubJWK,
  alg: 'ES256',
  audience: baseURL,
  nonce: vciTok.cNonce,
});

// Obtain a second fresh c_nonce for the second credential in the batch
const nonce2Doc = await (await fetch(meta.nonce_endpoint, { method: 'POST' })).json();
const proof2 = await createOpenID4VCIKeyProof({
  privateKey: holderES256.privateKey,
  publicJwk: holderPubJWK,
  alg: 'ES256',
  audience: baseURL,
  nonce: nonce2Doc.c_nonce,
});

const batchOut = await requestBatchVerifiableCredentials({
  batchCredentialEndpoint: meta.batch_credential_endpoint,
  accessToken: vciTok.accessToken,
  credentialRequests: [
    { credentialConfigurationId: 'IdentityCredential', proofJwt: proof1 },
    { credentialConfigurationId: 'MobileDrivingLicense', proofJwt: proof2 },
  ],
});
assert.equal(batchOut.credentialResponses.length, 2);
assert.equal(batchOut.credentialResponses[0].format, CREDENTIAL_FORMAT_SD_JWT_VC);
assert.ok(batchOut.credentialResponses[0].credential.includes('~'));
assert.equal(batchOut.credentialResponses[1].format, CREDENTIAL_FORMAT_MSO_MDOC);
assert.ok(batchOut.credentialResponses[1].credential.length > 64);

// Deferred OpenID4VCI issuance (202 Accepted -> issuance_pending -> CompleteDeferredCredential -> 200 OK)
const defOffer = parseCredentialOffer(deferredOfferURI);
const defTok = await exchangePreAuthorizedCode({
  tokenEndpoint: meta.token_endpoint || (baseURL + '/oauth/token'),
  preAuthorizedCode: defOffer.preAuthorized.preAuthorizedCode,
});
const defProof = await createOpenID4VCIKeyProof({
  privateKey: holderES256.privateKey,
  publicJwk: holderPubJWK,
  alg: 'ES256',
  audience: baseURL,
  nonce: defTok.cNonce,
});
const defInit = await requestVerifiableCredential({
  credentialEndpoint: meta.credential_endpoint,
  accessToken: defTok.accessToken,
  credentialConfigurationId: 'IdentityCredential',
  proofJwt: defProof,
});
assert.equal(defInit.deferred, true);
assert.ok(defInit.transactionId);

// Schedule completion right after first pending poll
setTimeout(async () => {
  await fetch(baseURL + '/api/test/vci/complete-deferred', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Authorization': 'Bearer test-helper' },
    body: JSON.stringify({ transaction_id: defInit.transactionId }),
  });
}, 25);

const defFinal = await pollDeferredCredential({
  deferredCredentialEndpoint: meta.deferred_credential_endpoint,
  accessToken: defTok.accessToken,
  transactionId: defInit.transactionId,
  maxAttempts: 10,
  intervalMs: 20,
});
assert.equal(defFinal.pending, false);
assert.equal(defFinal.format, CREDENTIAL_FORMAT_SD_JWT_VC);
assert.ok(defFinal.credential.includes('~'));

// 2. RFC 8693 Token Exchange: Rogue may_act rejection, Hop-1 + Hop-2 nested act delegation & scope escalation rejection
await assert.rejects(
  () => exchangeTokenRFC8693({
    tokenEndpoint: baseURL + '/oauth/token',
    subjectToken: userSubjectToken,
    subjectTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    actorToken: edgeActorToken,
    actorTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    clientId: 'rogue-service',
    clientSecret: 'rogue-secret-2026',
    audience: 'https://ledger.rawgo.example',
    scope: ['fx:quote'],
  }),
);

// Scope privilege escalation (requesting fx:admin not present on subjectToken) must fail
await assert.rejects(
  () => exchangeTokenRFC8693({
    tokenEndpoint: baseURL + '/oauth/token',
    subjectToken: userSubjectToken,
    subjectTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    actorToken: edgeActorToken,
    actorTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    clientId: 'edge-gateway',
    clientSecret: 'edge-secret-2026',
    audience: 'https://risk.rawgo.example',
    scope: ['fx:admin'],
  }),
);

// Hop 1: userSubjectToken -> edge-gateway downscoped to fx:quote for https://risk.rawgo.example
const hop1 = await exchangeTokenRFC8693({
  tokenEndpoint: baseURL + '/oauth/token',
  subjectToken: userSubjectToken,
  subjectTokenType: TOKEN_TYPE_ACCESS_TOKEN,
  actorToken: edgeActorToken,
  actorTokenType: TOKEN_TYPE_ACCESS_TOKEN,
  clientId: 'edge-gateway',
  clientSecret: 'edge-secret-2026',
  audience: 'https://risk.rawgo.example',
  scope: ['fx:quote'],
});
assert.equal(hop1.scope, 'fx:quote');

// Hop 2: hop1.accessToken -> risk-service for https://ledger.rawgo.example preserving nested act chain!
const hop2 = await exchangeTokenRFC8693({
  tokenEndpoint: baseURL + '/oauth/token',
  subjectToken: hop1.accessToken,
  subjectTokenType: TOKEN_TYPE_ACCESS_TOKEN,
  actorToken: riskActorToken,
  actorTokenType: TOKEN_TYPE_ACCESS_TOKEN,
  clientId: 'risk-service',
  clientSecret: 'risk-secret-2026',
  audience: 'https://ledger.rawgo.example',
  scope: ['fx:quote'],
});
const chain = extractDelegationChain(hop2.accessToken);
assert.equal(chain.length, 2);
assert.equal(chain[0].client_id, 'risk-service');
assert.equal(chain[1].client_id, 'edge-gateway');

// 3. OpenID SSF / CAEP 1.0 Real-Time Enforcement (both Server RequireCAEPAuth & Browser CAEPClientSessionGuard!)
const wireOK = await fetch(baseURL + '/api/increment9/caep-wire', {
  method: 'POST',
  headers: { Authorization: 'Bearer ' + caepAccessToken },
});
assert.equal(wireOK.status, 200);

// Publish CAEP assurance-level-change downgrade (AAL3 -> password) while token still has ~15m remaining!
const pub1 = await fetch(baseURL + '/api/test/ssf/publish', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'Authorization': 'Bearer test-helper' },
  body: JSON.stringify({
    event_type: 'https://schemas.openid.net/secevent/caep/event-type/assurance-level-change',
    subject_id: { format: 'iss_sub', iss: baseURL, sub: 'holder-vci-01' },
    event_payload: {
      previous_level: 'urn:rawgo:acr:phishing-resistant-hardware',
      current_level: 'urn:rawgo:acr:password',
      change_direction: 'decrease',
    },
  }),
});
assert.equal(pub1.status, 200);

const wireStepUp = await fetch(baseURL + '/api/increment9/caep-wire', {
  method: 'POST',
  headers: { Authorization: 'Bearer ' + caepAccessToken },
});
assert.equal(wireStepUp.status, 401);
assert.match(wireStepUp.headers.get('www-authenticate') || '', /insufficient_user_authentication/);

// Publish CAEP session-revoked -> immediate 401 caep_session_revoked!
const pub2 = await fetch(baseURL + '/api/test/ssf/publish', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'Authorization': 'Bearer test-helper' },
  body: JSON.stringify({
    event_type: 'https://schemas.openid.net/secevent/caep/event-type/session-revoked',
    subject_id: { format: 'iss_sub', iss: baseURL, sub: 'holder-vci-01' },
    event_payload: { initiating_entity: 'admin', reason_admin: 'hardware_key_lost' },
  }),
});
assert.equal(pub2.status, 200);

const wireRevoked = await fetch(baseURL + '/api/increment9/caep-wire', {
  method: 'POST',
  headers: { Authorization: 'Bearer ' + caepAccessToken },
});
assert.equal(wireRevoked.status, 401);
assert.match(wireRevoked.headers.get('www-authenticate') || '', /caep_session_revoked/);

// Poll both signed secevent+jwt tokens over RFC 8936 /oauth/ssf/poll, verify against /.well-known/jwks.json, and drive CAEPClientSessionGuard!
const jwks = await (await fetch(baseURL + '/.well-known/jwks.json')).json();
const polled = await pollCAEPStream({
  pollEndpoint: baseURL + '/oauth/ssf/poll',
  streamId: ssfStreamId,
  maxEvents: 10,
  returnImmediately: true,
  jwks,
  expectedIssuer: baseURL,
  expectedAudience: 'https://rp.rawgo.example',
});
assert.equal(polled.verifiedSets.length, 2);

const nowSec = Math.floor(Date.now() / 1000);
const guard = new CAEPClientSessionGuard({
  requiredAcrs: ['urn:rawgo:acr:phishing-resistant-hardware'],
  activeToken: {
    iss: baseURL,
    sub: 'holder-vci-01',
    iat: nowSec - 60,
    exp: nowSec + 900,
    acr: 'urn:rawgo:acr:phishing-resistant-hardware',
  },
});
for (const setClaims of polled.verifiedSets) {
  guard.ingestVerifiedSET(setClaims);
}
assert.equal(guard.evaluateSession().revoked, true);

// Acknowledge all polled SETs and confirm queue is now empty
const acked = await pollCAEPStream({
  pollEndpoint: baseURL + '/oauth/ssf/poll',
  streamId: ssfStreamId,
  ack: polled.verifiedSets.map((s) => s.jti),
  maxEvents: 10,
  returnImmediately: true,
  jwks,
  expectedIssuer: baseURL,
  expectedAudience: 'https://rp.rawgo.example',
});
assert.equal(acked.verifiedSets.length, 0);
process.stdout.write('INCREMENT9_NODE_INTEROP_OK\n');
`, feIndex, feVCI, srv.URL, offerURI, deferredOfferURI, userSubjectToken, edgeActorTokResp.AccessToken, riskActorTokResp.AccessToken, caepTokOut.AccessToken, pollStream.StreamID)

		if err := os.WriteFile(scriptPath, []byte(scriptSrc), 0o600); err != nil {
			t.Fatalf("write interop_v0100.mjs: %v", err)
		}
		cmd := exec.CommandContext(ctx, nodeBin, scriptPath)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil || !strings.Contains(string(out), "INCREMENT9_NODE_INTEROP_OK") {
			t.Fatalf("Node ESM Increment 9 interop failed: err=%v\nout=%s", runErr, string(out))
		}
		return
	}

	// Pure-Go fallback when RAWGO_SKIP_NODE=1 (hermetic environments without Node):
	// Verify RFC 8693 multi-hop `act` chain + CAEP real-time step-up & revocation enforcement directly over HTTP!
	hop1Res, err := app.OAuth2Server.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:        auth.GrantTypeTokenExchange,
		ClientID:         "edge-gateway",
		ClientSecret:     "edge-secret-2026",
		SubjectToken:     userSubjectToken,
		SubjectTokenType: auth.TokenTypeAccessToken,
		ActorToken:       edgeActorTokResp.AccessToken,
		ActorTokenType:   auth.TokenTypeAccessToken,
		Audience:         "https://risk.rawgo.example",
		Scopes:           []string{"fx:quote"},
	})
	if err != nil {
		t.Fatalf("fallback Hop-1 ExchangeToken: %v", err)
	}
	hop2Res, err := app.OAuth2Server.ExchangeToken(ctx, auth.TokenExchangeRequest{
		GrantType:        auth.GrantTypeTokenExchange,
		ClientID:         "risk-service",
		ClientSecret:     "risk-secret-2026",
		SubjectToken:     hop1Res.AccessToken,
		SubjectTokenType: auth.TokenTypeAccessToken,
		ActorToken:       riskActorTokResp.AccessToken,
		ActorTokenType:   auth.TokenTypeAccessToken,
		Audience:         "https://ledger.rawgo.example",
		Scopes:           []string{"fx:quote"},
	})
	if err != nil {
		t.Fatalf("fallback Hop-2 ExchangeToken: %v", err)
	}
	hop2Segs := strings.Split(hop2Res.AccessToken, ".")
	if len(hop2Segs) != 3 {
		t.Fatalf("expected 3-segment JWT from Hop-2 ExchangeToken, got %q", hop2Res.AccessToken)
	}
	hop2PayBytes, _ := base64.RawURLEncoding.DecodeString(hop2Segs[1])
	var hop2Claims map[string]any
	_ = json.Unmarshal(hop2PayBytes, &hop2Claims)
	chain := auth.ExtractDelegationChain(hop2Claims)
	if len(chain) != 2 || chain[0].ClientID != "risk-service" || chain[1].ClientID != "edge-gateway" {
		t.Fatalf("fallback ExtractDelegationChain mismatch: chain=%+v", chain)
	}

	callWire := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/increment9/caep-wire", nil)
		r.Header.Set("Authorization", "Bearer "+caepTokOut.AccessToken)
		rec := httptest.NewRecorder()
		app.Router.ServeHTTP(rec, r)
		return rec
	}
	if rec := callWire(); rec.Code != http.StatusOK {
		t.Fatalf("fallback initial CAEP wire status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := app.PublishCAEPEvent(ctx, auth.PublishCAEPEventRequest{
		EventType: auth.CAEPEventAssuranceLevelChange,
		SubjectID: auth.SETSubjectID{Format: "iss_sub", Iss: srv.URL, Sub: "holder-vci-01"},
		EventPayload: map[string]any{
			"previous_level":   auth.ACRPhishingResistantHardware,
			"current_level":    auth.ACRPassword,
			"change_direction": "decrease",
		},
	}); err != nil {
		t.Fatalf("fallback PublishCAEPEvent(downgrade): %v", err)
	}
	if rec := callWire(); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "insufficient_user_authentication") {
		t.Fatalf("fallback expected 401 insufficient_user_authentication, got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	if _, err := app.PublishCAEPEvent(ctx, auth.PublishCAEPEventRequest{
		EventType:    auth.CAEPEventSessionRevoked,
		SubjectID:    auth.SETSubjectID{Format: "iss_sub", Iss: srv.URL, Sub: "holder-vci-01"},
		EventPayload: map[string]any{"initiating_entity": "admin"},
	}); err != nil {
		t.Fatalf("fallback PublishCAEPEvent(revoke): %v", err)
	}
	if rec := callWire(); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "caep_session_revoked") {
		t.Fatalf("fallback expected 401 caep_session_revoked, got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
}

func TestIncrement9WorkflowC_SACCRBACVAAndCamt052IntradaySweepMVC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment9-ledger-v080")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment9-ledger-v080-secret32!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	postJSON := func(route string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", route, err)
		}
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	t0 := time.Date(2026, 11, 15, 14, 0, 0, 0, time.UTC)

	// 1. Register FX Treasury desk, fund USD & EUR Nostros, register ISDA CSA + UMR SIMM segregated custody,
	//    post VM & segregated IM, and evaluate live SA-CCR + BA-CVA capital via HTTP!
	desk, err := app.Ledger.RegisterFXTreasuryDesk("cap-desk", ledger.FXTreasuryConfig{
		DeskID:              "CAP-DESK-NY",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Capital & Liquidity Desk",
	})
	if err != nil {
		t.Fatalf("RegisterFXTreasuryDesk: %v", err)
	}
	if err := desk.FundNostro("USD", 22_000_000_00, "SEED-USD", t0); err != nil {
		t.Fatalf("FundNostro(USD): %v", err)
	}
	if err := desk.FundNostro("EUR", 6_000_000_00, "SEED-EUR", t0); err != nil {
		t.Fatalf("FundNostro(EUR): %v", err)
	}
	if err := desk.RegisterCSAAgreement(ledger.CSAAgreement{
		AgreementID:     "CSA-BARC",
		CounterpartyID:  "Barclays Bank PLC",
		CounterpartyBIC: "BARCGB22XXX",
		BaseCurrency:    "USD",
		ThresholdMinor:  1_000_000_00,
		RoundingMinor:   50_000_00,
		EligibleCollateral: []ledger.CollateralHaircutSpec{
			{AssetCode: "USD", Currency: "USD"},
		},
	}); err != nil {
		t.Fatalf("RegisterCSAAgreement: %v", err)
	}
	if _, err := desk.PostCSACollateral(ledger.CSACollateralTransferRequest{
		TransferID:    "VM-HELD-BARC-01",
		AgreementID:   "CSA-BARC",
		Direction:     ledger.CollateralHeld,
		AssetCode:     "USD",
		Currency:      "USD",
		AmountMinor:   2_000_000_00,
		TransferredAt: t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("PostCSACollateral: %v", err)
	}
	if err := desk.RegisterUMRCustodianAgreement(ledger.UMRCustodianAgreement{
		AgreementID:               "UMR-BARC",
		CounterpartyID:            "Barclays Bank PLC",
		CounterpartyBIC:           "BARCGB22XXX",
		CustodianBIC:              "IRVTUS3NXXX",
		CustodianName:             "BNY Mellon Segregated Custody",
		CustodianAccountRef:       "BNYM-BARC-001",
		BaseCurrency:              "USD",
		EligibleCurrencies:        []string{"USD"},
		UMRThresholdMinor:         10_000_000_00,
		MTAMinor:                  250_000_00,
		RoundingMinor:             50_000_00,
		RehypothecationProhibited: true,
	}); err != nil {
		t.Fatalf("RegisterUMRCustodianAgreement: %v", err)
	}
	if _, err := desk.PostInitialMarginSIMM(ledger.SIMMCollateralTransferRequest{
		TransferID:    "IM-HELD-BARC-01",
		AgreementID:   "UMR-BARC",
		Direction:     ledger.CollateralHeld,
		Currency:      "USD",
		AmountMinor:   1_500_000_00,
		TransferredAt: t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("PostInitialMarginSIMM: %v", err)
	}

	// Standalone SA-CCR HTTP check verifying negative-MtM PFE multiplier < 10,000 bps!
	saccrRec := postJSON("/api/ledger/fx-treasury/capital/saccr", ledger.SACCRNettingSetRequest{
		NettingSetID:                      "NS-OVERCOLLAT-01",
		CounterpartyID:                    "Barclays Bank PLC",
		BaseCurrency:                      "USD",
		Margined:                          true,
		MPORDays:                          10,
		NetHaircutAdjustedCollateralMinor: 5_000_000_00,
		Trades: []ledger.SACCRTrade{
			{TradeID: "T-IR-1", AssetClass: ledger.SACCRClassIR, HedgingSet: "USD", AdjustedNotionalMinor: 50_000_000_00, MtMMinor: -2_000_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
			{TradeID: "T-FX-1", AssetClass: ledger.SACCRClassFX, HedgingSet: "EURUSD", AdjustedNotionalMinor: 25_000_000_00, MtMMinor: 500_000_00, DeltaSignBps: 10_000, EndYearsScaled: 10_000},
		},
	})
	if saccrRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/capital/saccr code=%d body=%s", saccrRec.Code, saccrRec.Body.String())
	}
	var saccrOut struct {
		OK     bool                         `json:"ok"`
		Result ledger.SACCRNettingSetResult `json:"result"`
	}
	_ = json.Unmarshal(saccrRec.Body.Bytes(), &saccrOut)
	if saccrOut.Result.ReplacementCostMinor != 0 || saccrOut.Result.MultiplierBps >= 10_000 || saccrOut.Result.EADMinor <= 0 {
		t.Fatalf("expected zero RC and discounted PFE multiplier (<10000 bps) on over-collateralized netting set, got %+v", saccrOut.Result)
	}

	// Live Desk SA-CCR + BA-CVA evaluation with Single-Name + Index CDS CVA hedges reducing K_full < K_reduced!
	deskCapRec := postJSON("/api/ledger/fx-treasury/capital/ba-cva", map[string]any{
		"desk": "cap-desk",
		"desk_evaluation": ledger.DeskCapitalEvaluationRequest{
			EvaluationID: "EVAL-CAP-01",
			BaseCurrency: "USD",
			Counterparties: []ledger.DeskCounterpartyCapitalInput{
				{
					NettingSetID:              "NS-BARC-LIVE",
					CounterpartyID:            "Barclays Bank PLC",
					AgreementID:               "CSA-BARC",
					UMRAgreementID:            "UMR-BARC",
					CounterpartyRiskWeightBps: 5_000,
					CVASector:                 "FINANCIAL",
					CVARating:                 "IG",
					Trades: []ledger.SACCRTrade{
						{TradeID: "BARC-IR-5Y", AssetClass: ledger.SACCRClassIR, HedgingSet: "USD", AdjustedNotionalMinor: 80_000_000_00, MtMMinor: 4_500_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
						{TradeID: "BARC-CR-IG", AssetClass: ledger.SACCRClassCredit, HedgingSet: "CDX_IG", CreditEntity: "CDX.NA.IG", RatingBucket: ledger.SACCRRatingIndexIG, AdjustedNotionalMinor: 30_000_000_00, MtMMinor: 500_000_00, DeltaSignBps: 10_000, EndYearsScaled: 50_000},
					},
				},
			},
			Hedges: []ledger.CVAHedge{
				{HedgeID: "CDS-BARC-SN", HedgeType: ledger.CVAHedgeSingleName, CounterpartyID: "Barclays Bank PLC", NotionalMinor: 3_000_000_00, MaturityYearsScaled: 50_000, SupervisoryRiskWeightBps: 500, CorrelationBps: 10_000},
				{HedgeID: "CDS-CDX-IDX", HedgeType: ledger.CVAHedgeIndex, NotionalMinor: 2_000_000_00, MaturityYearsScaled: 50_000, SupervisoryRiskWeightBps: 380},
			},
		},
	})
	if deskCapRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/fx-treasury/capital/ba-cva code=%d body=%s", deskCapRec.Code, deskCapRec.Body.String())
	}
	var deskCapOut struct {
		OK     bool                               `json:"ok"`
		Report ledger.DeskCapitalEvaluationReport `json:"report"`
	}
	_ = json.Unmarshal(deskCapRec.Body.Bytes(), &deskCapOut)
	if len(deskCapOut.Report.CounterpartyResults) != 1 ||
		deskCapOut.Report.CounterpartyResults[0].NICAMinor != 1_500_000_00 ||
		deskCapOut.Report.BACVA == nil ||
		!deskCapOut.Report.BACVA.Hedged ||
		deskCapOut.Report.BACVA.KFullMinor >= deskCapOut.Report.BACVA.KReducedMinor {
		t.Fatalf("unexpected live Desk SA-CCR + BA-CVA report: %+v", deskCapOut.Report)
	}

	// 2. Automated Intraday Nostro Target-Band Liquidity Sweeps & ISO 20022 camt.052.001.08 XML:
	//    (a) USD Nostro ($22M funded + $2M received cash CSA VM = $24M > $18M upper band -> SWEEP_EXCESS_TO_FACILITY of $9M down to $15M target),
	//    (b) EUR Nostro (6M < 10M lower floor -> DRAW_DEFICIT_FROM_FACILITY of 6M up to 12M target using 4M facility + 2M intraday repo)!
	usdPolRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/policy", map[string]any{
		"desk": "cap-desk",
		"policy": ledger.LiquiditySweepPolicy{
			Currency:               "USD",
			LowerFloorMinor:        12_000_000_00,
			TargetBalanceMinor:     15_000_000_00,
			UpperBandMinor:         18_000_000_00,
			MinSweepIncrementMinor: 100_000_00,
			DeskBIC:                "RAWGUS33XXX",
			CentralBankBIC:         "FRNYUS33XXX",
			NostroAccountID:        "US00RAWG0000000001",
			FacilityAccountID:      "US00FRNYFACILITY01",
			ClearingSystem:         "FDW",
		},
		"fund_facility_minor": 10_000_000_00,
	})
	if usdPolRec.Code != http.StatusOK {
		t.Fatalf("configure USD sweep policy: %d %s", usdPolRec.Code, usdPolRec.Body.String())
	}

	usdExecRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/execute", map[string]any{
		"desk": "cap-desk",
		"sweep": ledger.LiquiditySweepExecutionRequest{
			SweepID:    "SWP-USD-EXCESS-01",
			UETR:       "550e8400-e29b-41d4-a716-446655440901",
			Currency:   "USD",
			ExecutedAt: t0.Add(10 * time.Minute),
		},
	})
	if usdExecRec.Code != http.StatusOK {
		t.Fatalf("execute USD sweep: %d %s", usdExecRec.Code, usdExecRec.Body.String())
	}
	var usdSweepOut struct {
		OK         bool                                 `json:"ok"`
		Result     ledger.LiquiditySweepExecutionResult `json:"result"`
		Pacs009XML string                               `json:"pacs009_xml"`
		Camt052XML string                               `json:"camt052_xml"`
	}
	_ = json.Unmarshal(usdExecRec.Body.Bytes(), &usdSweepOut)
	if usdSweepOut.Result.Action != ledger.LiquiditySweepActionExcessToFacility ||
		usdSweepOut.Result.SweepAmountMinor != 9_000_000_00 ||
		usdSweepOut.Result.ClosingNostroMinor != 15_000_000_00 ||
		!strings.Contains(usdSweepOut.Pacs009XML, "pacs.009.001.08") {
		t.Fatalf("unexpected USD excess sweep result: %+v", usdSweepOut.Result)
	}
	parsedCamt, err := ledger.ParseISO20022Camt052([]byte(usdSweepOut.Camt052XML))
	if err != nil || len(parsedCamt.Entries) != 1 || parsedCamt.Entries[0].CreditDebitInd != "DBIT" {
		t.Fatalf("ParseISO20022Camt052(USD) failed: parsed=%+v err=%v", parsedCamt, err)
	}

	// Idempotent replay with identical SweepID returns IdempotentReplay == true; mutated currency returns 409 Conflict!
	replayRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/execute", map[string]any{
		"desk": "cap-desk",
		"sweep": ledger.LiquiditySweepExecutionRequest{
			SweepID:    "SWP-USD-EXCESS-01",
			UETR:       "550e8400-e29b-41d4-a716-446655440901",
			Currency:   "USD",
			ExecutedAt: t0.Add(10 * time.Minute),
		},
	})
	if replayRec.Code != http.StatusOK || !strings.Contains(replayRec.Body.String(), `"idempotent_replay":true`) {
		t.Fatalf("expected 200 idempotent_replay=true, got %d %s", replayRec.Code, replayRec.Body.String())
	}
	conflictRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/execute", map[string]any{
		"desk": "cap-desk",
		"sweep": ledger.LiquiditySweepExecutionRequest{
			SweepID:  "SWP-USD-EXCESS-01",
			Currency: "EUR",
		},
	})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on SweepID parameter mutation, got %d %s", conflictRec.Code, conflictRec.Body.String())
	}

	// EUR deficit topping: Nostro 6M < LowerFloor 10M, Target 12M -> needs 6M draw (4M from funded facility + 2M intraday repo)!
	eurPolRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/policy", map[string]any{
		"desk": "cap-desk",
		"policy": ledger.LiquiditySweepPolicy{
			Currency:               "EUR",
			LowerFloorMinor:        10_000_000_00,
			TargetBalanceMinor:     12_000_000_00,
			UpperBandMinor:         15_000_000_00,
			MinSweepIncrementMinor: 100_000_00,
			DeskBIC:                "RAWGUS33XXX",
			CentralBankBIC:         "MARKDEFFXXX",
			NostroAccountID:        "DE89370400440532013000",
			FacilityAccountID:      "DE00BUNDESBANKFAC01",
			AllowIntradayRepoDraw:  true,
			MaxIntradayRepoMinor:   5_000_000_00,
			ClearingSystem:         "TGT",
		},
		"fund_facility_minor": 4_000_000_00,
	})
	if eurPolRec.Code != http.StatusOK {
		t.Fatalf("configure EUR sweep policy: %d %s", eurPolRec.Code, eurPolRec.Body.String())
	}
	eurExecRec := postJSON("/api/ledger/fx-treasury/liquidity-sweep/execute", map[string]any{
		"desk": "cap-desk",
		"sweep": ledger.LiquiditySweepExecutionRequest{
			SweepID:    "SWP-EUR-DRAW-01",
			UETR:       "550e8400-e29b-41d4-a716-446655440902",
			Currency:   "EUR",
			ExecutedAt: t0.Add(15 * time.Minute),
		},
	})
	if eurExecRec.Code != http.StatusOK {
		t.Fatalf("execute EUR deficit draw: %d %s", eurExecRec.Code, eurExecRec.Body.String())
	}
	var eurSweepOut struct {
		Result ledger.LiquiditySweepExecutionResult `json:"result"`
	}
	_ = json.Unmarshal(eurExecRec.Body.Bytes(), &eurSweepOut)
	if eurSweepOut.Result.Action != ledger.LiquiditySweepActionDrawDeficitFromFacility ||
		eurSweepOut.Result.FacilityTransferMinor != 4_000_000_00 ||
		eurSweepOut.Result.IntradayRepoDrawMinor != 2_000_000_00 ||
		eurSweepOut.Result.ClosingNostroMinor != 12_000_000_00 ||
		!desk.Snapshot().AllTrialBalancesOK {
		t.Fatalf("unexpected EUR deficit topping result: %+v", eurSweepOut.Result)
	}
}

func TestIncrement9WorkflowD_TenantFairQueueDeadlineBudgetAndRegionFencingRolloutMVC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "increment9-ops-v060")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "increment9-ops-v060-secret-key32!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Multi-Tenant Weighted Fair-Queue (`TenantFairQueueMiddleware`) + Cross-Transport `DeadlineBudgetMiddleware`:
	//    - Noisy tenant flooding beyond `MaxQueuedPerTenant` receives 429 `X-RawGo-FairQueue-Rejected: tenant_cap` while
	//      quiet tenant succeeds 200 OK without starvation!
	//    - Request with 1ms `X-RawGo-Timeout-Ms` (< 5ms `MinRemainingBudget`) is shed pre-execution with
	//      504 `X-RawGo-Deadline-Shed: insufficient_budget` without ever invoking the downstream handler!
	wfq := rawunified.NewTenantFairQueueScheduler(rawunified.TenantFairQueueConfig{
		MaxGlobalInFlight:    1,
		MaxTotalQueued:       8,
		MaxQueuedPerTenant:   1,
		MaxInFlightPerTenant: 1,
		DefaultTenantWeight:  1,
		QueueTimeout:         500 * time.Millisecond,
		TenantWeights:        map[string]int{"tenant-vip": 4, "tenant-noisy": 1},
	})
	dbc := rawunified.NewDeadlineBudgetController(rawunified.DeadlineBudgetPolicy{
		DefaultTimeout:         2 * time.Second,
		MaxTimeout:             5 * time.Second,
		MinRemainingBudget:     10 * time.Millisecond,
		NetworkOverheadReserve: 1 * time.Millisecond,
	})

	var handlerInvocations atomic.Int64
	holdBlocker := make(chan struct{})
	enteredBlocker := make(chan struct{})
	var enteredOnce sync.Once

	app.Router.Get("/api/increment9/fair-probe", func(w http.ResponseWriter, r *http.Request) {
		handlerInvocations.Add(1)
		if r.URL.Query().Get("block") == "1" {
			enteredOnce.Do(func() { close(enteredBlocker) })
			<-holdBlocker
		}
		dl, hasDL := r.Context().Deadline()
		remMs := int64(0)
		if hasDL {
			remMs = time.Until(dl).Milliseconds()
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "has_deadline": hasDL, "remaining_ms": remMs})
	}, app.DeadlineBudgetMiddleware("edge-deadline", dbc), app.TenantFairQueueMiddleware("edge-wfq", wfq, nil))

	// Pre-execution deadline budget shedding: 2ms - 1ms reserve = 1ms < 10ms MinRemainingBudget -> 504 before handler runs!
	tightReq := httptest.NewRequest(http.MethodGet, "/api/increment9/fair-probe", nil)
	tightReq.Header.Set(rawunified.HeaderTimeoutMs, "2")
	tightRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, tightRec, tightReq)
	if tightRec.Code != http.StatusGatewayTimeout ||
		tightRec.Header().Get(rawunified.HeaderDeadlineShed) != rawunified.DeadlineShedInsufficientBudget ||
		handlerInvocations.Load() != 0 {
		t.Fatalf("expected 504 pre-execution deadline shed with 0 handler invocations, got code=%d hdr=%q calls=%d",
			tightRec.Code, tightRec.Header().Get(rawunified.HeaderDeadlineShed), handlerInvocations.Load())
	}

	// Saturate the single global in-flight slot with `tenant-noisy` #1, queue `tenant-noisy` #2 (fills MaxQueuedPerTenant=1),
	// verify `tenant-noisy` #3 is immediately shed 429 `tenant_cap`, while `tenant-vip` queues cleanly and finishes 200 OK!
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r := httptest.NewRequest(http.MethodGet, "/api/increment9/fair-probe?block=1", nil)
		r.Header.Set(rawunified.DefaultTenantHeader, "tenant-noisy")
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, httptest.NewRecorder(), r)
	}()
	<-enteredBlocker

	// Queue `tenant-noisy` #2 so tenant-noisy reaches MaxQueuedPerTenant == 1
	noisyQueuedDone := make(chan int, 1)
	go func() {
		defer wg.Done()
		r := httptest.NewRequest(http.MethodGet, "/api/increment9/fair-probe", nil)
		r.Header.Set(rawunified.DefaultTenantHeader, "tenant-noisy")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, r)
		noisyQueuedDone <- rec.Code
	}()
	deadlineWait := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadlineWait) {
		if wfq.Snapshot().TotalQueued >= 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// `tenant-noisy` #3 exceeds MaxQueuedPerTenant=1 -> immediate 429 `tenant_cap`!
	noisyCapReq := httptest.NewRequest(http.MethodGet, "/api/increment9/fair-probe", nil)
	noisyCapReq.Header.Set(rawunified.DefaultTenantHeader, "tenant-noisy")
	noisyCapRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, noisyCapRec, noisyCapReq)
	if noisyCapRec.Code != http.StatusTooManyRequests ||
		noisyCapRec.Header().Get(rawunified.FairQueueRejectedHeader) != rawunified.FairQueueRejectTenantCap {
		t.Fatalf("expected 429 tenant_cap for excess noisy tenant, got code=%d hdr=%q",
			noisyCapRec.Code, noisyCapRec.Header().Get(rawunified.FairQueueRejectedHeader))
	}

	// Meanwhile `tenant-vip` queues cleanly alongside `tenant-noisy` and completes 200 OK once blocker releases!
	vipDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/api/increment9/fair-probe", nil)
		r.Header.Set(rawunified.DefaultTenantHeader, "tenant-vip")
		r.Header.Set(rawunified.HeaderGrpcTimeout, "1500m")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, r)
		vipDone <- rec
	}()
	time.Sleep(5 * time.Millisecond)
	close(holdBlocker)

	vipRec := <-vipDone
	if vipRec.Code != http.StatusOK || !strings.Contains(vipRec.Body.String(), `"has_deadline":true`) {
		t.Fatalf("expected 200 OK for isolated tenant-vip with propagated deadline, got %d %s", vipRec.Code, vipRec.Body.String())
	}
	if code := <-noisyQueuedDone; code != http.StatusOK {
		t.Fatalf("expected queued noisy #2 to complete 200 OK, got %d", code)
	}
	wg.Wait()

	// Verify diagnostic observability endpoints `/_rawgo/unified/fair-queue-status` & `/_rawgo/unified/deadline-budget-status`!
	for _, diagPath := range []string{"/_rawgo/unified/fair-queue-status", "/_rawgo/unified/deadline-budget-status"} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, httptest.NewRequest(http.MethodGet, diagPath, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s code=%d body=%s", diagPath, rec.Code, rec.Body.String())
		}
	}

	// 2. Multi-Region Failure-Domain Anti-Affinity Placement, Minimal-Move Rebalancing & Monotonic Ed25519 Fencing Rollout!
	postDeploy := func(route string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	nodes := []deploy.FailureDomainNode{
		{NodeID: "use1-a-1", Region: "us-east-1", Zone: "use1-a", Rack: "r1", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
		{NodeID: "use1-b-1", Region: "us-east-1", Zone: "use1-b", Rack: "r2", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
		{NodeID: "euw1-a-1", Region: "eu-west-1", Zone: "euw1-a", Rack: "r3", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
		{NodeID: "euw1-b-1", Region: "eu-west-1", Zone: "euw1-b", Rack: "r4", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
		{NodeID: "apne1-a-1", Region: "ap-northeast-1", Zone: "apne1-a", Rack: "r5", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
		{NodeID: "apne1-b-1", Region: "ap-northeast-1", Zone: "apne1-b", Rack: "r6", CapacityCPU: 16, CapacityMemoryMB: 32768, Healthy: true},
	}
	placePolicy := deploy.PlacementPolicy{
		ReplicaCount:               5,
		MinDistinctRegions:         3,
		MinDistinctZones:           5,
		MaxReplicasPerZone:         1,
		MaxReplicasPerNode:         1,
		RequireRackSpread:          true,
		RequiredCPUPerReplica:      4,
		RequiredMemoryMBPerReplica: 8192,
		SurviveSingleRegionLoss:    true,
		SurviveSingleZoneLoss:      true,
	}

	planRec := postDeploy("/api/deploy/placement/plan", map[string]any{
		"nodes":  nodes,
		"policy": placePolicy,
	})
	if planRec.Code != http.StatusOK {
		t.Fatalf("POST /api/deploy/placement/plan code=%d body=%s", planRec.Code, planRec.Body.String())
	}
	var planOut struct {
		OK   bool                 `json:"ok"`
		Plan deploy.PlacementPlan `json:"plan"`
	}
	_ = json.Unmarshal(planRec.Body.Bytes(), &planOut)
	if !planOut.Plan.QuorumSafeUnderRegionLoss || !planOut.Plan.QuorumSafeUnderZoneLoss || planOut.Plan.MaxRegionFailureBlastRadius > 2 {
		t.Fatalf("expected 5-replica 3-region quorum-safe placement, got %+v", planOut.Plan)
	}

	// Cordon `planOut.Plan.Assignments[0].NodeID` and rebalance via POST /api/deploy/placement/rebalance -> exactly 1 move, 4 preserved!
	cordonedID := planOut.Plan.Assignments[0].NodeID
	for i := range nodes {
		if nodes[i].NodeID == cordonedID {
			nodes[i].Cordoned = true
		}
	}
	rebalRec := postDeploy("/api/deploy/placement/rebalance", map[string]any{
		"current": planOut.Plan.Assignments,
		"nodes":   nodes,
		"policy":  placePolicy,
	})
	if rebalRec.Code != http.StatusOK {
		t.Fatalf("POST /api/deploy/placement/rebalance code=%d body=%s", rebalRec.Code, rebalRec.Body.String())
	}
	var rebalOut struct {
		OK        bool                          `json:"ok"`
		Rebalance deploy.PlacementRebalancePlan `json:"rebalance"`
	}
	_ = json.Unmarshal(rebalRec.Body.Bytes(), &rebalOut)
	if len(rebalOut.Rebalance.Moves) != 1 || rebalOut.Rebalance.PreservedCount != 4 || !rebalOut.Rebalance.Plan.QuorumSafeUnderRegionLoss {
		t.Fatalf("expected minimal 1-move rebalance preserving 4 replicas, got %+v", rebalOut.Rebalance)
	}

	// Register Ed25519 FencingLeaseCoordinator & FencedResourceGuard on app.Deploy and prove zombie coordinator fencing!
	fencePub, fencePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	fenceCoord, err := app.Deploy.NewFencingLeaseCoordinator("rollout-fence", fencePriv, 30*time.Second)
	if err != nil {
		t.Fatalf("NewFencingLeaseCoordinator: %v", err)
	}
	fenceGuard := app.Deploy.NewFencedResourceGuard("rollout-fence", fencePub)

	// Coordinator A acquires epoch 1 via HTTP; Coordinator B force-preempts epoch 2; Coordinator A's stale epoch 1 is fenced!
	acq1Rec := postDeploy("/api/deploy/fencing/acquire", map[string]any{
		"coordinator": "rollout-fence",
		"resource_id": "service:fx-global-mesh",
		"holder_id":   "coord-leader-A",
		"ttl_seconds": 30,
	})
	if acq1Rec.Code != http.StatusOK {
		t.Fatalf("fencing/acquire A code=%d body=%s", acq1Rec.Code, acq1Rec.Body.String())
	}
	var acq1Out struct {
		Lease deploy.SignedFencingLease `json:"lease"`
	}
	_ = json.Unmarshal(acq1Rec.Body.Bytes(), &acq1Out)

	// Competing leader B cannot steal an active lease via ordinary AcquireLease (409 Conflict), then preempts via ForcePreemptLease!
	conflictLeaseRec := postDeploy("/api/deploy/fencing/acquire", map[string]any{
		"coordinator": "rollout-fence",
		"resource_id": "service:fx-global-mesh",
		"holder_id":   "coord-leader-B",
	})
	if conflictLeaseRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when lease held by active leader A, got %d %s", conflictLeaseRec.Code, conflictLeaseRec.Body.String())
	}

	if _, err := fenceCoord.ForcePreemptExpiredOrRevoke("service:fx-global-mesh", true); err != nil {
		t.Fatalf("ForcePreemptExpiredOrRevoke: %v", err)
	}
	leaseEpoch2Ptr, err := fenceCoord.AcquireLease("service:fx-global-mesh", "coord-leader-B", 30*time.Second)
	if err != nil || leaseEpoch2Ptr == nil || leaseEpoch2Ptr.FencingToken <= acq1Out.Lease.FencingToken {
		t.Fatalf("AcquireLease(epoch 2) failed: lease=%+v err=%v", leaseEpoch2Ptr, err)
	}
	leaseEpoch2 := *leaseEpoch2Ptr

	ver2Rec := postDeploy("/api/deploy/fencing/verify", map[string]any{
		"guard": "rollout-fence",
		"lease": leaseEpoch2,
	})
	if ver2Rec.Code != http.StatusOK {
		t.Fatalf("fencing/verify epoch 2 code=%d body=%s", ver2Rec.Code, ver2Rec.Body.String())
	}

	// Zombie leader A attempting `/api/deploy/fencing/verify` OR `ExecuteQuorumRollout` with stale `acq1Out.Lease` MUST fail!
	verStaleRec := postDeploy("/api/deploy/fencing/verify", map[string]any{
		"guard": "rollout-fence",
		"lease": acq1Out.Lease,
	})
	if verStaleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict rejecting stale epoch-1 lease, got %d %s", verStaleRec.Code, verStaleRec.Body.String())
	}

	bundleGen2, err := deploy.BuildSignedReleaseBundle(
		"fx-global-mesh-v2",
		"fx-global-mesh",
		2,
		map[string][]byte{"bin/fx-global-mesh": []byte("bin-" + hex.EncodeToString(fencePub[:8]))},
		fencePriv,
	)
	if err != nil {
		t.Fatalf("BuildSignedReleaseBundle: %v", err)
	}

	makeShards := func() []deploy.ShardTarget {
		out := make([]deploy.ShardTarget, 3)
		for i := 0; i < 3; i++ {
			sup := deploy.NewRollingCanarySupervisor(1, deploy.CanaryDriver{
				StartCandidate: func(context.Context, uint64) error { return nil },
				ProbeReadiness: func(context.Context, uint64) error { return nil },
				CommitCutover:  func(context.Context, uint64) error { return nil },
				DrainPrevious:  func(context.Context, uint64) error { return nil },
				AbortCandidate: func(context.Context, uint64, string) error { return nil },
			})
			out[i] = deploy.ShardTarget{
				ShardID:    fmt.Sprintf("shard-%d", i),
				Wave:       i + 1,
				Weight:     1,
				Supervisor: sup,
				SampleProvider: func(context.Context, string, deploy.ProcessHandle) ([]deploy.CanaryRequestSample, error) {
					return []deploy.CanaryRequestSample{
						{StatusCode: 200, Latency: time.Millisecond},
						{StatusCode: 200, Latency: time.Millisecond},
						{StatusCode: 200, Latency: time.Millisecond},
					}, nil
				},
			}
		}
		return out
	}

	qPolicy := deploy.QuorumRolloutPolicy{
		MinAvailableQuorum: 2,
		MaxUnavailable:     1,
		SLOPolicy: deploy.CanarySLOPolicy{
			MinObservationSamples: 3,
			MaxErrorRateBps:       200,
			MaxP95Latency:         15 * time.Millisecond,
			MaxP99Latency:         25 * time.Millisecond,
		},
		RollbackPromotedWavesOnBreach: true,
	}

	zombieCoord, err := app.Deploy.NewQuorumRolloutCoordinator(makeShards(), qPolicy)
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator(zombie): %v", err)
	}
	zombieCoord.WithFencingLease(fenceGuard, acq1Out.Lease)
	if _, zErr := app.Deploy.ExecuteQuorumRollout(ctx, "fx-global-mesh-zombie", zombieCoord, bundleGen2); !errors.Is(zErr, deploy.ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken aborting zombie rollout coordinator, got %v", zErr)
	}

	activeCoord, err := app.Deploy.NewQuorumRolloutCoordinator(makeShards(), qPolicy)
	if err != nil {
		t.Fatalf("NewQuorumRolloutCoordinator(active): %v", err)
	}
	activeCoord.WithFencingLease(fenceGuard, leaseEpoch2)
	repOK, err := app.Deploy.ExecuteQuorumRollout(ctx, "fx-global-mesh", activeCoord, bundleGen2)
	if err != nil || repOK.FleetState != deploy.FleetStatePromoted || repOK.PromotedShards != 3 {
		t.Fatalf("expected active epoch-2 coordinator to promote all 3 shards, got rep=%+v err=%v", repOK, err)
	}
}
