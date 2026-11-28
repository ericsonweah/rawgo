package mvc

import (
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func TestIncrement12AndWave7MVCEndToEnd(t *testing.T) {
	// 1. Verify IntegratedPrimitives() reports exact upgraded versions for all 19 Grand Unification III primitives.
	wantVersions := map[string]string{
		"sqlite":    "v0.17.1",
		"parquet":   "v0.2.0",
		"roaring":   "v0.2.0",
		"orderbook": "v0.2.0",
		"auction":   "v0.2.1",
		"ledger":    "v0.14.0",
		"pqc":       "v0.2.1",
		"auth":      "v0.16.1",
		"oram":      "v0.2.1",
		"privacy":   "v0.2.1",
		"egraph":    "v0.3.1",
		"datalog":   "v0.2.1",
		"nexosjs":   "v0.2.1",
		"erasure":   "v0.2.1",
		"gentzen":   "v0.11.0",
		"timedauto": "v0.2.1",
		"fmm":       "v0.2.0",
		"etdrk4":    "v0.2.0",
		"tucker":    "v0.2.0",
	}
	gotVersions := make(map[string]string)
	for _, p := range IntegratedPrimitives() {
		gotVersions[p.Name] = p.Version
	}
	for name, want := range wantVersions {
		if got := gotVersions[name]; got != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got, want)
		}
	}

	// 2. Warm cached sync.OnceValues dev keys and prove configureIncrement12AndWave7Integration spawns ZERO goroutines.
	_, _ = cachedDevSSFEd25519Key()
	_, _ = cachedDevPQHybridKeyPair()
	_, _ = cachedDevFallbackP256Key()
	_, _ = cachedDevWave7PQKeys()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	beforeWave7G := runtime.NumGoroutine()
	probeApp := &App{Router: router.New()}
	if err := probeApp.configureIncrement12AndWave7Integration([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("configureIncrement12AndWave7Integration probe failed: %v", err)
	}
	afterWave7G := runtime.NumGoroutine()
	if afterWave7G > beforeWave7G {
		t.Fatalf("expected zero background goroutines spawned by Wave 7 initialization (before=%d after=%d)", beforeWave7G, afterWave7G)
	}

	beforeG := runtime.NumGoroutine()

	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Wave7-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 3. Auth v0.13.0: GET /.well-known/pq-jwks.json + POST /api/auth/pq-composite-token + POST /api/auth/pq-hpke-envelope
	jwksRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, jwksRec, httptest.NewRequest(http.MethodGet, "/.well-known/pq-jwks.json", nil))
	if jwksRec.Code != http.StatusOK {
		t.Fatalf("GET /.well-known/pq-jwks.json = %d: %s", jwksRec.Code, jwksRec.Body.String())
	}
	var jwksBody map[string]any
	if err := json.Unmarshal(jwksRec.Body.Bytes(), &jwksBody); err != nil {
		t.Fatalf("decode pq-jwks: %v", err)
	}
	if jwksBody["auth_version"] != "v0.15.0" || jwksBody["alg"] != auth.AlgMLDSA65Ed25519 {
		t.Fatalf("unexpected pq-jwks payload: %+v", jwksBody)
	}

	tokReq := httptest.NewRequest(http.MethodPost, "/api/auth/pq-composite-token", strings.NewReader(`{"subject":"usr_wave7_quant"}`))
	tokReq.Header.Set("Content-Type", "application/json")
	tokRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/pq-composite-token = %d: %s", tokRec.Code, tokRec.Body.String())
	}
	var tokOut map[string]any
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokOut); err != nil {
		t.Fatalf("decode pq-composite-token: %v", err)
	}
	if tokOut["all_certified"] != true || tokOut["dpop_verified"] != true || tokOut["verified_subject"] != "usr_wave7_quant" {
		t.Fatalf("unexpected pq-composite-token output: %+v", tokOut)
	}

	hpkeReq := httptest.NewRequest(http.MethodPost, "/api/auth/pq-hpke-envelope", strings.NewReader(`{}`))
	hpkeReq.Header.Set("Content-Type", "application/json")
	hpkeRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, hpkeRec, hpkeReq)
	if hpkeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/pq-hpke-envelope = %d: %s", hpkeRec.Code, hpkeRec.Body.String())
	}
	var hpkeOut map[string]any
	if err := json.Unmarshal(hpkeRec.Body.Bytes(), &hpkeOut); err != nil {
		t.Fatalf("decode pq-hpke-envelope: %v", err)
	}
	if hpkeOut["all_certified"] != true || hpkeOut["round_trip_verified"] != true ||
		!strings.HasPrefix(hpkeOut["compact_envelope"].(string), "hpke1.") {
		t.Fatalf("unexpected pq-hpke-envelope output: %+v", hpkeOut)
	}

	// 4. NexosJS v0.2.0: POST /api/nexos/resumable-plan
	nexosReq := httptest.NewRequest(http.MethodPost, "/api/nexos/resumable-plan", strings.NewReader(`{}`))
	nexosReq.Header.Set("Content-Type", "application/json")
	nexosRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, nexosRec, nexosReq)
	if nexosRec.Code != http.StatusOK {
		t.Fatalf("POST /api/nexos/resumable-plan = %d: %s", nexosRec.Code, nexosRec.Body.String())
	}
	var nexosOut map[string]any
	if err := json.Unmarshal(nexosRec.Body.Bytes(), &nexosOut); err != nil {
		t.Fatalf("decode nexos resumable-plan: %v", err)
	}
	if nexosOut["all_certified"] != true || nexosOut["nexosjs_version"] != "v0.2.0" ||
		nexosOut["snapshot_verified"] != true ||
		!strings.HasPrefix(nexosOut["sealed_snapshot"].(string), "nxrs1.") {
		t.Fatalf("unexpected nexos resumable-plan output: %+v", nexosOut)
	}

	// 5. Ledger v0.11.0: POST /api/treasury/irrbb-lcr-nsfr
	tsyRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, tsyRec, httptest.NewRequest(http.MethodPost, "/api/treasury/irrbb-lcr-nsfr", nil))
	if tsyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/treasury/irrbb-lcr-nsfr = %d: %s", tsyRec.Code, tsyRec.Body.String())
	}
	var tsyOut map[string]any
	if err := json.Unmarshal(tsyRec.Body.Bytes(), &tsyOut); err != nil {
		t.Fatalf("decode treasury irrbb-lcr-nsfr: %v", err)
	}
	if tsyOut["all_certified"] != true || tsyOut["version"] != "v0.13.0" ||
		!strings.Contains(tsyOut["pacs009_xml"].(string), "pacs.009.001.10") {
		t.Fatalf("unexpected treasury irrbb-lcr-nsfr output: %+v", tsyOut)
	}

	// 6. All 5 Wave 7 Domain-Pack Root Endpoints on `mvc.App`:
	// 6a. AI Pack
	aiRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, aiRec, httptest.NewRequest(http.MethodPost, "/api/ai/egraph-datalog-pushout", nil))
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/egraph-datalog-pushout = %d: %s", aiRec.Code, aiRec.Body.String())
	}
	var aiRep aipack.EGraphDatalogPushoutReport
	if err := json.Unmarshal(aiRec.Body.Bytes(), &aiRep); err != nil || !aiRep.AllCertified {
		t.Fatalf("ai Wave 7 endpoint failed: %+v err=%v", aiRep, err)
	}

	// 6b. Commerce Pack
	quantRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, quantRec, httptest.NewRequest(http.MethodPost, "/api/quant/orderbook-fba-irrbb-lcr", nil))
	if quantRec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/orderbook-fba-irrbb-lcr = %d: %s", quantRec.Code, quantRec.Body.String())
	}
	var quantRep commercepack.OrderBookFBAIRRBBLCRReport
	if err := json.Unmarshal(quantRec.Body.Bytes(), &quantRep); err != nil || !quantRep.AllCertified {
		t.Fatalf("commerce Wave 7 endpoint failed: %+v err=%v", quantRep, err)
	}

	// 6c. Data Pack
	dataRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, dataRec, httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v014-parquet-roaring-lrc", nil))
	if dataRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v014-parquet-roaring-lrc = %d: %s", dataRec.Code, dataRec.Body.String())
	}
	var dataRep datapack.SQLiteV014ParquetRoaringLRCReport
	if err := json.Unmarshal(dataRec.Body.Bytes(), &dataRep); err != nil || !dataRep.AllCertified {
		t.Fatalf("data Wave 7 endpoint failed: %+v err=%v", dataRep, err)
	}

	// 6d. Ops Pack
	opsRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, opsRec, httptest.NewRequest(http.MethodPost, "/api/ops/pqc-oram-timedauto", nil))
	if opsRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/pqc-oram-timedauto = %d: %s", opsRec.Code, opsRec.Body.String())
	}
	var opsRep opspack.PQCORAMTimedAutoReport
	if err := json.Unmarshal(opsRec.Body.Bytes(), &opsRep); err != nil || !opsRep.AllCertified {
		t.Fatalf("ops Wave 7 endpoint failed: %+v err=%v", opsRep, err)
	}

	// 6e. SciComp Pack
	sciRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sciRec, httptest.NewRequest(http.MethodPost, "/api/scicomp/fmm3d-etdrk4-tt-als", nil))
	if sciRec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/fmm3d-etdrk4-tt-als = %d: %s", sciRec.Code, sciRec.Body.String())
	}
	var sciRep scicomppack.FMM3DETDRK4TTALSReport
	if err := json.Unmarshal(sciRec.Body.Bytes(), &sciRep); err != nil || !sciRep.AllCertified {
		t.Fatalf("scicomp Wave 7 endpoint failed: %+v err=%v", sciRep, err)
	}

	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("app.Shutdown failed: %v", err)
	}
	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	if afterShutdownG := runtime.NumGoroutine(); afterShutdownG > beforeG+1 {
		t.Fatalf("expected zero leaked goroutines after app.Shutdown (before=%d afterShutdown=%d)", beforeG, afterShutdownG)
	}
}
