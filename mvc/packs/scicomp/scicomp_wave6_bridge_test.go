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

func TestSciCompPackWave6NodalDGAndMGRITPipeline(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave6-secret-key-0123456789")
	pack := scicomppack.New()
	if got := len(pack.Primitives()); got != 107 {
		t.Fatalf("len(pack.Primitives()) = %d, want 107", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/scicomp/nodal-dg-mgrit", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/nodal-dg-mgrit = %d, body=%s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.NodalDGMGRITPipelineReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if !rep.AllVerified || !rep.SpectralConvergence.OrderVerified ||
		!rep.LiquidityShockWave.PositivityVerified || !rep.LiquidityShockWave.MassConservationVerified ||
		!rep.LiquidityShockWave.NonOscillatoryVerified || !rep.LiquidityShockWave.StokerAgreementVerified ||
		!rep.PinTContraction.FCFFewerIterationsThanParareal || !rep.PinTContraction.AllTrajectoriesMatchSerialFine {
		t.Fatalf("unexpected Nodal DG + MGRIT report: %+v", rep)
	}
}
