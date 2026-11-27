package scicomp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestSciCompPackWave7FMM3DETDRK4AndTTALS(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave7-pack-secret-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(scicomp.Primitives()) = %d, want 107", got)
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

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave7.fmm3d_etdrk4_tt_als", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave7.fmm3d_etdrk4_tt_als): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.FMM3DETDRK4TTALSReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/fmm3d-etdrk4-tt-als", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/fmm3d-etdrk4-tt-als = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.FMM3DETDRK4TTALSReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.FMMVersion != "v0.2.0" ||
		rep.ETDRK4Version != "v0.2.0" ||
		rep.TuckerVersion != "v0.2.0" ||
		rep.LaplacePotentialRelL2Error >= 1e-6 ||
		rep.YukawaPotentialRelL2Error >= 1e-6 ||
		!rep.MertonCrossValidated ||
		rep.TTGridPoints != 16777216 ||
		rep.TTCompressionRatio <= 500.0 ||
		rep.TTRelativeFrobeniusError >= 1e-8 {
		t.Fatalf("unexpected Wave 7 scicomp report: %+v", rep)
	}
}
