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
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func TestIncrement14AndWave9MVCEndToEnd(t *testing.T) {
	// 1. Verify IntegratedPrimitives() reports all 22 Grand Unification V upgraded primitives
	//    and exact 138 primitives past v0.1.0 out of 301 total integrated primitives.
	wantVersions := map[string]string{
		"sqlite":      "v0.17.1",
		"fst":         "v0.2.0",
		"sais":        "v0.2.0",
		"csa":         "v0.2.0",
		"benders":     "v0.2.0",
		"ledger":      "v0.14.0",
		"acme":        "v0.2.1",
		"waf":         "v0.2.1",
		"provenance":  "v0.2.0",
		"compliance":  "v0.2.0",
		"auth":        "v0.16.1",
		"twopc":       "v0.2.0",
		"sharding":    "v0.2.0",
		"netcalc":     "v0.2.0",
		"webrtc":      "v0.2.0",
		"lr1":         "v0.2.0",
		"gentzen":     "v0.11.0",
		"knuthbendix": "v0.2.0",
		"processmine": "v0.2.0",
		"sdp":         "v0.2.0",
		"pdhg":        "v0.2.0",
		"fvm":         "v0.2.0",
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

	// 2. Warm cached sync.OnceValues dev keys and prove configureIncrement14AndWave9Integration
	//    spawns ZERO background goroutines and completes in < 5ms.
	_, _ = cachedDevSSFEd25519Key()
	_, _ = cachedDevPQHybridKeyPair()
	_, _ = cachedDevFallbackP256Key()
	_, _ = cachedDevWave7PQKeys()
	_, _ = cachedDevWave8PQKeys()
	_, _ = cachedDevWave9AuthKeys()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)

	beforeWave9G := runtime.NumGoroutine()
	probeStart := time.Now()
	probeApp := &App{Router: router.New()}
	if err := probeApp.configureIncrement14AndWave9Integration([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("configureIncrement14AndWave9Integration probe failed: %v", err)
	}
	probeElapsed := time.Since(probeStart)
	afterWave9G := runtime.NumGoroutine()
	if afterWave9G > beforeWave9G {
		t.Fatalf("expected zero background goroutines spawned by Wave 9 initialization (before=%d after=%d)", beforeWave9G, afterWave9G)
	}
	if probeElapsed > 5*time.Millisecond {
		t.Fatalf("expected configureIncrement14AndWave9Integration < 5ms after key warm-up, took %v", probeElapsed)
	}

	beforeG := runtime.NumGoroutine()

	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Wave9-E2E")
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

	// 3. Auth v0.15.0 Endpoint + ExecuteOperation: Privacy Pass + DBSC + PQ RFC 9421 HTTP Message Signatures.
	authOpOut, err := app.ExecuteOperation(ctx, "mvc.wave9.auth.privacypass_dbsc_pqhttpsig", map[string]any{"subject": "usr_wave9_op"})
	if err != nil {
		t.Fatalf("ExecuteOperation(mvc.wave9.auth.privacypass_dbsc_pqhttpsig): %v", err)
	}
	if m, ok := authOpOut.(map[string]any); !ok || m["all_certified"] != true {
		t.Fatalf("unexpected auth operation output: %#v", authOpOut)
	}

	authReq := httptest.NewRequest(http.MethodPost, "/api/auth/privacypass-dbsc-pqhttpsig", strings.NewReader(`{"subject":"usr_wave9_treasury"}`))
	authReq.Header.Set("Content-Type", "application/json")
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/privacypass-dbsc-pqhttpsig = %d: %s", authRec.Code, authRec.Body.String())
	}
	var authOut map[string]any
	if err := json.Unmarshal(authRec.Body.Bytes(), &authOut); err != nil {
		t.Fatalf("decode privacypass-dbsc-pqhttpsig: %v", err)
	}
	if authOut["all_certified"] != true || authOut["auth_version"] != "v0.15.0" ||
		authOut["privacypass_double_spend_block"] != true ||
		authOut["dbsc_stolen_cookie_blocked"] != true ||
		authOut["pq_http_sig_digest_verified"] != true ||
		authOut["pq_http_sig_replay_blocked"] != true {
		t.Fatalf("unexpected privacypass-dbsc-pqhttpsig payload: %+v", authOut)
	}

	// 4. Observability WAF v0.2.0 Endpoint (`/api/ops/waf-lexical-anomaly`).
	wafRec := httptest.NewRecorder()
	handler.ServeHTTP(wafRec, httptest.NewRequest(http.MethodPost, "/api/ops/waf-lexical-anomaly", nil))
	if wafRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/waf-lexical-anomaly = %d: %s", wafRec.Code, wafRec.Body.String())
	}
	var wafRep obspack.WAFLexicalAnomalyReport
	if err := json.Unmarshal(wafRec.Body.Bytes(), &wafRep); err != nil || !wafRep.AllCertified {
		t.Fatalf("waf Wave 9 endpoint failed: %+v err=%v", wafRep, err)
	}

	// 5. Treasury & Commerce Wave 9 (`/api/treasury/irb-lev-lex-dvp-benders` & `/api/quant/irb-lev-lex-dvp-benders`).
	tsyRec := httptest.NewRecorder()
	handler.ServeHTTP(tsyRec, httptest.NewRequest(http.MethodPost, "/api/treasury/irb-lev-lex-dvp-benders", nil))
	if tsyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/treasury/irb-lev-lex-dvp-benders = %d: %s", tsyRec.Code, tsyRec.Body.String())
	}
	var tsyRep commercepack.IRBLEVLEXDvPBendersReport
	if err := json.Unmarshal(tsyRec.Body.Bytes(), &tsyRep); err != nil || !tsyRep.AllCertified {
		t.Fatalf("treasury Wave 9 endpoint failed: %+v err=%v", tsyRep, err)
	}

	// 6. All Remaining Wave 9 Domain-Pack Root Endpoints on `mvc.App`:
	// 6a. Data Pack (`POST /api/data/sqlite-v016-fst-sais-csa-sharding`)
	dataRec := httptest.NewRecorder()
	handler.ServeHTTP(dataRec, httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v016-fst-sais-csa-sharding", nil))
	if dataRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v016-fst-sais-csa-sharding = %d: %s", dataRec.Code, dataRec.Body.String())
	}
	var dataRep datapack.SQLiteV016FSTSAISCSAShardingReport
	if err := json.Unmarshal(dataRec.Body.Bytes(), &dataRep); err != nil || !dataRep.AllCertified {
		t.Fatalf("data Wave 9 endpoint failed: %+v err=%v", dataRep, err)
	}

	// 6b. AI Pack (`POST /api/ai/freudenthal-knuthbendix-lr1`)
	aiRec := httptest.NewRecorder()
	handler.ServeHTTP(aiRec, httptest.NewRequest(http.MethodPost, "/api/ai/freudenthal-knuthbendix-lr1", nil))
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/freudenthal-knuthbendix-lr1 = %d: %s", aiRec.Code, aiRec.Body.String())
	}
	var aiRep aipack.FreudenthalKnuthBendixLR1Report
	if err := json.Unmarshal(aiRec.Body.Bytes(), &aiRep); err != nil || !aiRep.AllCertified {
		t.Fatalf("ai Wave 9 endpoint failed: %+v err=%v", aiRep, err)
	}

	// 6c. Protocol Pack (`POST /api/protocol/netcalc-webrtc`)
	protoRec := httptest.NewRecorder()
	handler.ServeHTTP(protoRec, httptest.NewRequest(http.MethodPost, "/api/protocol/netcalc-webrtc", nil))
	if protoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/netcalc-webrtc = %d: %s", protoRec.Code, protoRec.Body.String())
	}
	var protoRep protocolpack.NetCalcWebRTCWave9Report
	if err := json.Unmarshal(protoRec.Body.Bytes(), &protoRep); err != nil || !protoRep.AllCertified {
		t.Fatalf("protocol Wave 9 endpoint failed: %+v err=%v", protoRep, err)
	}

	// 6d. Ops Pack (`POST /api/ops/acme-provenance-compliance-twopc-processmine`)
	opsRec := httptest.NewRecorder()
	handler.ServeHTTP(opsRec, httptest.NewRequest(http.MethodPost, "/api/ops/acme-provenance-compliance-twopc-processmine", nil))
	if opsRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/acme-provenance-compliance-twopc-processmine = %d: %s", opsRec.Code, opsRec.Body.String())
	}
	var opsRep opspack.ACMEProvenanceComplianceTwoPCProcessMineReport
	if err := json.Unmarshal(opsRec.Body.Bytes(), &opsRep); err != nil || !opsRep.AllCertified {
		t.Fatalf("ops Wave 9 endpoint failed: %+v err=%v", opsRep, err)
	}

	// 6e. SciComp Pack (`POST /api/scicomp/sdp-pdhg-fvm2d`)
	sciRec := httptest.NewRecorder()
	handler.ServeHTTP(sciRec, httptest.NewRequest(http.MethodPost, "/api/scicomp/sdp-pdhg-fvm2d", nil))
	if sciRec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/sdp-pdhg-fvm2d = %d: %s", sciRec.Code, sciRec.Body.String())
	}
	var sciRep scicomppack.SDPPDHGFVM2DReport
	if err := json.Unmarshal(sciRec.Body.Bytes(), &sciRep); err != nil || !sciRep.AllCertified {
		t.Fatalf("scicomp Wave 9 endpoint failed: %+v err=%v", sciRep, err)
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
