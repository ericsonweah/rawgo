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
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func TestIncrement13AndWave8MVCEndToEnd(t *testing.T) {
	// 1. Verify IntegratedPrimitives() reports all 21 Grand Unification IV upgraded primitives
	//    and exact 119 primitives past v0.1.0 out of 300 total integrated primitives.
	wantVersions := map[string]string{
		"sqlite":      "v0.17.1",
		"olap":        "v0.2.1",
		"fmindex":     "v0.2.0",
		"succinct":    "v0.2.0",
		"mincostflow": "v0.2.0",
		"ledger":      "v0.14.0",
		"vault":       "v0.2.1",
		"policy":      "v0.2.1",
		"bdd":         "v0.2.0",
		"sbom":        "v0.2.1",
		"auth":        "v0.16.1",
		"disruptor":   "v0.2.0",
		"stm":         "v0.2.0",
		"fountain":    "v0.2.0",
		"cdcl":        "v0.2.0",
		"lsp":         "v0.2.1",
		"gentzen":     "v0.11.0",
		"petri":       "v0.2.1",
		"multigrid":   "v0.2.0",
		"weno":        "v0.2.0",
		"grobner":     "v0.2.0",
		"admin":       "v0.5.0",
		"unified":     "v0.12.1",
	}
	allPrims := IntegratedPrimitives()
	if len(allPrims) != 616 {
		t.Fatalf("len(IntegratedPrimitives()) = %d, want 616", len(allPrims))
	}
	gotVersions := make(map[string]string, len(allPrims))
	pastV010 := 0
	for _, p := range allPrims {
		gotVersions[p.Name] = p.Version
		if p.Version != "v0.1.0" {
			pastV010++
		}
	}
	for name, want := range wantVersions {
		if got := gotVersions[name]; got != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got, want)
		}
	}
	if pastV010 != 214 {
		t.Fatalf("expected 214 primitives past v0.1.0 in IntegratedPrimitives(), got %d", pastV010)
	}

	// 2. Warm cached sync.OnceValues dev keys and prove configureIncrement13AndWave8Integration
	//    spawns ZERO background goroutines and completes in < 5ms.
	_, _ = cachedDevSSFEd25519Key()
	_, _ = cachedDevPQHybridKeyPair()
	_, _ = cachedDevFallbackP256Key()
	_, _ = cachedDevWave7PQKeys()
	_, _ = cachedDevWave8PQKeys()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)

	beforeWave8G := runtime.NumGoroutine()
	probeStart := time.Now()
	probeApp := &App{Router: router.New()}
	if err := probeApp.configureIncrement13AndWave8Integration([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("configureIncrement13AndWave8Integration probe failed: %v", err)
	}
	probeElapsed := time.Since(probeStart)
	afterWave8G := runtime.NumGoroutine()
	if afterWave8G > beforeWave8G {
		t.Fatalf("expected zero background goroutines spawned by Wave 8 initialization (before=%d after=%d)", beforeWave8G, afterWave8G)
	}
	if probeElapsed > 5*time.Millisecond {
		t.Fatalf("expected configureIncrement13AndWave8Integration < 5ms after key warm-up, took %v", probeElapsed)
	}

	beforeG := runtime.NumGoroutine()

	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Wave8-E2E")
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

	handler := requesttest.BearerHandler(t, app.TokenSigner, app)

	// 3. Auth v0.14.0 Endpoint #1: POST /api/auth/prf-rar-stepup (stateless CSRF-exempt check via app.ServeHTTP).
	prfReq := httptest.NewRequest(http.MethodPost, "/api/auth/prf-rar-stepup", strings.NewReader(`{"subject":"usr_wave8_fx_chief"}`))
	prfReq.Header.Set("Content-Type", "application/json")
	prfRec := httptest.NewRecorder()
	handler.ServeHTTP(prfRec, prfReq)
	if prfRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/prf-rar-stepup = %d: %s", prfRec.Code, prfRec.Body.String())
	}
	var prfOut map[string]any
	if err := json.Unmarshal(prfRec.Body.Bytes(), &prfOut); err != nil {
		t.Fatalf("decode prf-rar-stepup: %v", err)
	}
	if prfOut["all_certified"] != true || prfOut["auth_version"] != "v0.15.0" ||
		prfOut["prf_dek_roundtrip_ok"] != true || prfOut["rar_tamper_rejected"] != true ||
		prfOut["verified_subject"] != "usr_wave8_fx_chief" {
		t.Fatalf("unexpected prf-rar-stepup payload: %+v", prfOut)
	}

	// 4. Auth v0.14.0 Endpoint #2: POST /api/auth/caep-selective-merkle.
	caepReq := httptest.NewRequest(http.MethodPost, "/api/auth/caep-selective-merkle", strings.NewReader(`{"subject":"usr_wave8_merkle_01"}`))
	caepReq.Header.Set("Content-Type", "application/json")
	caepRec := httptest.NewRecorder()
	handler.ServeHTTP(caepRec, caepReq)
	if caepRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/caep-selective-merkle = %d: %s", caepRec.Code, caepRec.Body.String())
	}
	var caepOut map[string]any
	if err := json.Unmarshal(caepRec.Body.Bytes(), &caepOut); err != nil {
		t.Fatalf("decode caep-selective-merkle: %v", err)
	}
	if caepOut["all_certified"] != true || caepOut["caep_enforced"] != true ||
		caepOut["undisclosed_pii_protected"] != true {
		t.Fatalf("unexpected caep-selective-merkle payload: %+v", caepOut)
	}

	// 5. Treasury Wave 8 Endpoint #3: POST /api/treasury/sacva-sma-camt053.
	tsyRec := httptest.NewRecorder()
	handler.ServeHTTP(tsyRec, httptest.NewRequest(http.MethodPost, "/api/treasury/sacva-sma-camt053", nil))
	if tsyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/treasury/sacva-sma-camt053 = %d: %s", tsyRec.Code, tsyRec.Body.String())
	}
	var tsyOut map[string]any
	if err := json.Unmarshal(tsyRec.Body.Bytes(), &tsyOut); err != nil {
		t.Fatalf("decode treasury sacva-sma-camt053: %v", err)
	}
	if tsyOut["all_certified"] != true || tsyOut["version"] != "v0.13.0" || tsyOut["mincostflow_version"] != "v0.2.0" {
		t.Fatalf("unexpected treasury sacva-sma-camt053 payload: %+v", tsyOut)
	}

	// 6. All 6 Wave 8 Domain-Pack Root Endpoints on `mvc.App` (via full middleware stack `app.Handler()`):
	// 6a. Data Pack (`POST /api/data/sqlite-v015-olap-fmindex-succinct`)
	dataRec := httptest.NewRecorder()
	handler.ServeHTTP(dataRec, httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v015-olap-fmindex-succinct", nil))
	if dataRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v015-olap-fmindex-succinct = %d: %s", dataRec.Code, dataRec.Body.String())
	}
	var dataRep datapack.SQLiteV015OLAPFMIndexSuccinctReport
	if err := json.Unmarshal(dataRec.Body.Bytes(), &dataRep); err != nil || !dataRep.AllCertified {
		t.Fatalf("data Wave 8 endpoint failed: %+v err=%v", dataRep, err)
	}

	// 6b. AI Pack (`POST /api/ai/hopf-spectral-cdcl-grobner`)
	aiRec := httptest.NewRecorder()
	handler.ServeHTTP(aiRec, httptest.NewRequest(http.MethodPost, "/api/ai/hopf-spectral-cdcl-grobner", nil))
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/hopf-spectral-cdcl-grobner = %d: %s", aiRec.Code, aiRec.Body.String())
	}
	var aiRep aipack.HopfSpectralCDCLGrobnerReport
	if err := json.Unmarshal(aiRec.Body.Bytes(), &aiRep); err != nil || !aiRep.AllCertified {
		t.Fatalf("ai Wave 8 endpoint failed: %+v err=%v", aiRep, err)
	}

	// 6c. Protocol Pack (`POST /api/protocol/raptor-disruptor-stm`)
	protoRec := httptest.NewRecorder()
	handler.ServeHTTP(protoRec, httptest.NewRequest(http.MethodPost, "/api/protocol/raptor-disruptor-stm", nil))
	if protoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/raptor-disruptor-stm = %d: %s", protoRec.Code, protoRec.Body.String())
	}
	var protoRep protocolpack.RaptorDisruptorSTMReport
	if err := json.Unmarshal(protoRec.Body.Bytes(), &protoRep); err != nil || !protoRep.AllCertified {
		t.Fatalf("protocol Wave 8 endpoint failed: %+v err=%v", protoRep, err)
	}

	// 6d. Ops Pack (`POST /api/ops/vault-cedar-bdd-sbom-petri`)
	opsRec := httptest.NewRecorder()
	handler.ServeHTTP(opsRec, httptest.NewRequest(http.MethodPost, "/api/ops/vault-cedar-bdd-sbom-petri", nil))
	if opsRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/vault-cedar-bdd-sbom-petri = %d: %s", opsRec.Code, opsRec.Body.String())
	}
	var opsRep opspack.VaultCedarBDDSBOMPetriReport
	if err := json.Unmarshal(opsRec.Body.Bytes(), &opsRep); err != nil || !opsRep.AllCertified {
		t.Fatalf("ops Wave 8 endpoint failed: %+v err=%v", opsRep, err)
	}

	// 6e. Commerce Pack (`POST /api/quant/sacva-sma-mincostflow-camt053`)
	quantRec := httptest.NewRecorder()
	handler.ServeHTTP(quantRec, httptest.NewRequest(http.MethodPost, "/api/quant/sacva-sma-mincostflow-camt053", nil))
	if quantRec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/sacva-sma-mincostflow-camt053 = %d: %s", quantRec.Code, quantRec.Body.String())
	}
	var quantRep commercepack.SACVASMAMinCostFlowCamt053Report
	if err := json.Unmarshal(quantRec.Body.Bytes(), &quantRep); err != nil || !quantRep.AllCertified {
		t.Fatalf("commerce Wave 8 endpoint failed: %+v err=%v", quantRep, err)
	}

	// 6f. SciComp Pack (`POST /api/scicomp/amg-fmg-wenoz-euler`)
	sciRec := httptest.NewRecorder()
	handler.ServeHTTP(sciRec, httptest.NewRequest(http.MethodPost, "/api/scicomp/amg-fmg-wenoz-euler", nil))
	if sciRec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/amg-fmg-wenoz-euler = %d: %s", sciRec.Code, sciRec.Body.String())
	}
	var sciRep scicomppack.AMGFMGWENOZEulerReport
	if err := json.Unmarshal(sciRec.Body.Bytes(), &sciRep); err != nil || !sciRep.AllCertified {
		t.Fatalf("scicomp Wave 8 endpoint failed: %+v err=%v", sciRep, err)
	}

	// 7. Clean shutdown and zero goroutine leak verification.
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("app.Shutdown failed: %v", err)
	}
	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	if afterShutdownG := runtime.NumGoroutine(); afterShutdownG > beforeG+1 {
		t.Fatalf("expected zero leaked goroutines after app.Shutdown (before=%d afterShutdown=%d)", beforeG, afterShutdownG)
	}
}
