package ops_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestOpsPackWave7PQCORAMAndTimedAuto(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave7-pack-secret-0123456789")
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 28 {
		t.Fatalf("len(ops.Primitives()) = %d, want 28", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave7.pqc_oram_timedauto", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave7.pqc_oram_timedauto): %v", err)
	}
	opRep, ok := opRes.(*opspack.PQCORAMTimedAutoReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ops/pqc-oram-timedauto", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/pqc-oram-timedauto = %d: %s", rec.Code, rec.Body.String())
	}

	var rep opspack.PQCORAMTimedAutoReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.PQCVersion != "v0.2.0" ||
		rep.ORAMVersion != "v0.2.0" ||
		rep.TimedAutoVersion != "v0.2.0" ||
		rep.MLDSA65PublicKeyBytes != 1952 ||
		rep.MLDSA65SignatureBytes != 3309 ||
		rep.SLHDSA128fSignatureBytes != 17088 ||
		!rep.MLDSANTTDecomposeVerified ||
		!rep.ORAMReadWriteVerified ||
		!rep.ORAMIndistinguishable ||
		!rep.TimedAutoExtraLUPlusCoarser ||
		!rep.TimedAutoWitnessReplayVerified {
		t.Fatalf("unexpected Wave 7 ops report: %+v", rep)
	}
}
