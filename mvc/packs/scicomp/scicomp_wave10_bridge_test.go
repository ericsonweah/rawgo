package scicomp_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestSciCompPackWave10ADMMSQPAndLBMEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave10-pack-secret-0123456789")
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

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave10.admm_sqp_lbm", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave10.admm_sqp_lbm): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.ADMMSQPLBMReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/admm-sqp-lbm", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/admm-sqp-lbm = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.ADMMSQPLBMReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.ADMMVersion != "v0.2.0" ||
		rep.SQPVersion != "v0.2.0" ||
		rep.LBMVersion != "v0.2.0" ||
		!rep.ADMMLassoConverged ||
		!rep.ADMMLassoKKTVerified ||
		rep.ADMMAASpeedupRatio <= 1.8 ||
		!rep.ADMMWoodburyUsed ||
		!rep.SQPHS71KKTCertified ||
		math.Abs(rep.SQPHS71Objective-17.0140172892) >= 1e-6 ||
		!rep.SQPRosenbrockKKTCertified ||
		rep.SQPRosenbrockObjective >= 1e-12 ||
		!rep.LBMPoiseuilleParabolicOK ||
		rep.LBMPoiseuilleRelativeL2Error >= 1e-3 ||
		!rep.LBMCavityMassConserved ||
		rep.LBMCavityRelativeMassError >= 1e-12 {
		t.Fatalf("unexpected Wave 10 scicomp report: %+v", rep)
	}
}
