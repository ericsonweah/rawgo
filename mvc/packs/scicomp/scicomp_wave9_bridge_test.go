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

func TestSciCompPackWave9SDPPDHGAndFVM2D(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "scicomp-wave9-pack-secret-0123456789")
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

	opRes, err := app.ExecuteOperation(ctx, "scicomp.wave9.sdp_pdhg_fvm2d", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(scicomp.wave9.sdp_pdhg_fvm2d): %v", err)
	}
	opRep, ok := opRes.(*scicomppack.SDPPDHGFVM2DReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scicomp/sdp-pdhg-fvm2d", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/sdp-pdhg-fvm2d = %d: %s", rec.Code, rec.Body.String())
	}

	var rep scicomppack.SDPPDHGFVM2DReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SDPVersion != "v0.2.0" ||
		rep.PDHGVersion != "v0.2.0" ||
		rep.FVMVersion != "v0.2.0" ||
		!rep.SDPKKTVerified ||
		!rep.CorrValidCorrelation ||
		!rep.SOSCertified ||
		!rep.PDHGLPConverged ||
		!rep.PDHGBoxQPConverged ||
		rep.PDHGTV2DPSNRGain <= 0 ||
		!rep.Euler2DPositivityVerified ||
		!rep.Euler2DConservationVerified ||
		!rep.SWE2DLakeAtRestCPropertyOK {
		t.Fatalf("unexpected Wave 9 scicomp report: %+v", rep)
	}
}
