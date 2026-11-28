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

func TestIncrement16AndWave10MVCEndToEnd(t *testing.T) {
	// 1. Verify IntegratedPrimitives() reports all 24 Grand Unification VI upgraded primitives
	//    and exact 169 primitives past v0.1.0 out of 301 total integrated primitives.
	wantVersions := map[string]string{
		"sqlite":         "v0.17.1",
		"ukkonen":        "v0.2.0",
		"aho":            "v0.2.0",
		"bitap":          "v0.2.0",
		"repair":         "v0.2.0",
		"arithcode":      "v0.2.0",
		"networksimplex": "v0.2.0",
		"ledger":         "v0.14.0",
		"jwt":            "v0.3.1",
		"crypto":         "v0.3.1",
		"schemareg":      "v0.2.0",
		"eventsource":    "v0.2.0",
		"auth":           "v0.16.1",
		"ldpc":           "v0.2.0",
		"polar":          "v0.2.0",
		"graphql":        "v0.3.0",
		"cache":          "v0.3.0",
		"reconcile":      "v0.3.2",
		"gentzen":        "v0.11.0",
		"angluin":        "v0.2.0",
		"vass":           "v0.2.0",
		"admm":           "v0.2.0",
		"sqp":            "v0.2.0",
		"lbm":            "v0.2.0",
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

	// 2. Warm cached sync.OnceValues dev keys and prove configureIncrement16AndWave10Integration
	//    spawns ZERO background goroutines and completes in < 5ms.
	_, _ = cachedDevSSFEd25519Key()
	_, _ = cachedDevPQHybridKeyPair()
	_, _ = cachedDevFallbackP256Key()
	_, _ = cachedDevWave7PQKeys()
	_, _ = cachedDevWave8PQKeys()
	_, _ = cachedDevWave9AuthKeys()
	_, _ = cachedDevWave10Keys()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)

	beforeWave10G := runtime.NumGoroutine()
	probeStart := time.Now()
	probeApp := &App{Router: router.New()}
	if err := probeApp.configureIncrement16AndWave10Integration([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("configureIncrement16AndWave10Integration probe failed: %v", err)
	}
	probeElapsed := time.Since(probeStart)
	afterWave10G := runtime.NumGoroutine()
	if afterWave10G > beforeWave10G {
		t.Fatalf("expected zero background goroutines spawned by Wave 10 initialization (before=%d after=%d)", beforeWave10G, afterWave10G)
	}
	if probeElapsed > 5*time.Millisecond {
		t.Fatalf("expected configureIncrement16AndWave10Integration < 5ms after key warm-up, took %v", probeElapsed)
	}

	beforeG := runtime.NumGoroutine()

	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Wave10-E2E")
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

	ctx := context.Background()
	handler := requesttest.BearerHandler(t, app.TokenSigner, app)

	// 3. Auth v0.16.0 (CWT-PoP + JARM + Passkey Policy) + JWT v0.2.0 (COSE_Sign1/CWT) + Cache v0.3.0 (W-TinyLFU + Singleflight).
	authOpOut, err := app.ExecuteOperation(ctx, "mvc.wave10.auth.cwt_pop_jarm_passkey", map[string]any{"subject": "usr_wave10_op"})
	if err != nil {
		t.Fatalf("ExecuteOperation(mvc.wave10.auth.cwt_pop_jarm_passkey): %v", err)
	}
	if m, ok := authOpOut.(map[string]any); !ok || m["all_certified"] != true {
		t.Fatalf("unexpected Wave 10 auth operation output: %#v", authOpOut)
	}

	authReq := httptest.NewRequest(http.MethodPost, "/api/auth/cwt-pop-jarm-passkey", strings.NewReader(`{"subject":"usr_wave10_treasury"}`))
	authReq.Header.Set("Content-Type", "application/json")
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/cwt-pop-jarm-passkey = %d: %s", authRec.Code, authRec.Body.String())
	}
	var authOut map[string]any
	if err := json.Unmarshal(authRec.Body.Bytes(), &authOut); err != nil {
		t.Fatalf("decode cwt-pop-jarm-passkey: %v", err)
	}
	if authOut["all_certified"] != true ||
		authOut["auth_version"] != "v0.16.0" ||
		authOut["jwt_version"] != "v0.2.0" ||
		authOut["cache_version"] != "v0.3.0" ||
		authOut["cwt_pop_replay_blocked"] != true ||
		authOut["jarm_replay_blocked"] != true ||
		authOut["passkey_synced_hw_tier_blocked"] != true ||
		authOut["passkey_clone_blocked"] != true {
		t.Fatalf("unexpected cwt-pop-jarm-passkey payload: %+v", authOut)
	}

	// 4. Data Pack Wave 10 (`POST /api/data/wave10-suite`)
	dataRec := httptest.NewRecorder()
	handler.ServeHTTP(dataRec, httptest.NewRequest(http.MethodPost, "/api/data/wave10-suite", nil))
	if dataRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/wave10-suite = %d: %s", dataRec.Code, dataRec.Body.String())
	}
	var dataRep datapack.SQLiteV017TextCompressionCQRSReport
	if err := json.Unmarshal(dataRec.Body.Bytes(), &dataRep); err != nil || !dataRep.AllCertified || dataRep.SQLiteVersion != "v0.17.0" {
		t.Fatalf("data Wave 10 endpoint failed: %+v err=%v", dataRep, err)
	}

	// 5. Commerce & Treasury Wave 10 (`POST /api/treasury/securitization-floor-simplex-custody` & `/api/quant/securitization-floor-simplex-custody`)
	for _, route := range []string{"/api/treasury/securitization-floor-simplex-custody", "/api/quant/securitization-floor-simplex-custody"} {
		tsyRec := httptest.NewRecorder()
		handler.ServeHTTP(tsyRec, httptest.NewRequest(http.MethodPost, route, nil))
		if tsyRec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d: %s", route, tsyRec.Code, tsyRec.Body.String())
		}
		var tsyRep commercepack.SecuritizationFloorSimplexCustodyReport
		if err := json.Unmarshal(tsyRec.Body.Bytes(), &tsyRep); err != nil || !tsyRep.AllCertified || tsyRep.LedgerVersion != "v0.14.0" {
			t.Fatalf("%s failed: %+v err=%v", route, tsyRep, err)
		}
	}

	// 6. Ops Pack Wave 10 (`POST /api/ops/mls-reconcile-vass`)
	opsRec := httptest.NewRecorder()
	handler.ServeHTTP(opsRec, httptest.NewRequest(http.MethodPost, "/api/ops/mls-reconcile-vass", nil))
	if opsRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/mls-reconcile-vass = %d: %s", opsRec.Code, opsRec.Body.String())
	}
	var opsRep opspack.MLSTreeKEMReconcileVASSReport
	if err := json.Unmarshal(opsRec.Body.Bytes(), &opsRep); err != nil || !opsRep.AllCertified {
		t.Fatalf("ops Wave 10 endpoint failed: %+v err=%v", opsRep, err)
	}

	// 7. Protocol Pack Wave 10 (`POST /api/protocol/ldpc-polar-graphql`)
	protoRec := httptest.NewRecorder()
	handler.ServeHTTP(protoRec, httptest.NewRequest(http.MethodPost, "/api/protocol/ldpc-polar-graphql", nil))
	if protoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/ldpc-polar-graphql = %d: %s", protoRec.Code, protoRec.Body.String())
	}
	var protoRep protocolpack.QCLDPCCASCLPolarGraphQLWave10Report
	if err := json.Unmarshal(protoRec.Body.Bytes(), &protoRep); err != nil || !protoRep.AllCertified {
		t.Fatalf("protocol Wave 10 endpoint failed: %+v err=%v", protoRep, err)
	}

	// 8. AI Pack Wave 10 (`POST /api/ai/poincare-postnikov-angluin`)
	aiRec := httptest.NewRecorder()
	handler.ServeHTTP(aiRec, httptest.NewRequest(http.MethodPost, "/api/ai/poincare-postnikov-angluin", nil))
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/poincare-postnikov-angluin = %d: %s", aiRec.Code, aiRec.Body.String())
	}
	var aiRep aipack.PoincarePostnikovAngluinReport
	if err := json.Unmarshal(aiRec.Body.Bytes(), &aiRep); err != nil || !aiRep.AllCertified || aiRep.GentzenVersion != "v0.11.0" {
		t.Fatalf("ai Wave 10 endpoint failed: %+v err=%v", aiRep, err)
	}

	// 9. SciComp Pack Wave 10 (`POST /api/scicomp/admm-sqp-lbm`)
	sciRec := httptest.NewRecorder()
	handler.ServeHTTP(sciRec, httptest.NewRequest(http.MethodPost, "/api/scicomp/admm-sqp-lbm", nil))
	if sciRec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/admm-sqp-lbm = %d: %s", sciRec.Code, sciRec.Body.String())
	}
	var sciRep scicomppack.ADMMSQPLBMReport
	if err := json.Unmarshal(sciRec.Body.Bytes(), &sciRep); err != nil || !sciRep.AllCertified {
		t.Fatalf("scicomp Wave 10 endpoint failed: %+v err=%v", sciRep, err)
	}

	// 10. Clean shutdown and zero goroutine leak verification.
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("app.Shutdown failed: %v", err)
	}
	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	if afterShutdownG := runtime.NumGoroutine(); afterShutdownG > beforeG+1 {
		t.Fatalf("expected zero leaked goroutines after app.Shutdown (before=%d afterShutdown=%d)", beforeG, afterShutdownG)
	}
}
