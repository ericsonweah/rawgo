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

func TestSciCompPackWave8AMGFMGAndWENOZEuler(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave8-pack-secret-0123456789")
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

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave8.amg_fmg_wenoz_euler", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave8.amg_fmg_wenoz_euler): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.AMGFMGWENOZEulerReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/amg-fmg-wenoz-euler", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/amg-fmg-wenoz-euler = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.AMGFMGWENOZEulerReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.MultigridVersion != "v0.2.0" ||
		rep.WENOVersion != "v0.2.0" ||
		!rep.AMGCGConverged ||
		rep.AMGCGRelativeResidual >= 1e-10 ||
		rep.FMGFinestGridSize != 33 ||
		rep.FMGDiscretizationL2Error >= 1e-3 ||
		!rep.WENOZLinearInterfaceExact ||
		!rep.EulerPositivityPreserved ||
		rep.EulerMaxConservationDefect >= 1e-11 ||
		rep.EulerSodDensityL1Error >= 0.025 {
		t.Fatalf("unexpected Wave 8 scicomp report: %+v", rep)
	}
}
