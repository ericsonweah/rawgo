package ai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestVerifyHopfSpectralCDCLGrobnerAndLSP(t *testing.T) {
	ctx := context.Background()

	pack := aipack.New()
	if got := len(pack.Primitives()); got != 35 {
		t.Fatalf("len(ai.Primitives()) = %d, want 35", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-pack-wave8-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ai.wave8.hopf_spectral_cdcl_grobner", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.wave8.hopf_spectral_cdcl_grobner): %v", err)
	}
	opRep, ok := opRes.(*aipack.HopfSpectralCDCLGrobnerReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/hopf-spectral-cdcl-grobner", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/hopf-spectral-cdcl-grobner status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep aipack.HopfSpectralCDCLGrobnerReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.GentzenVersion != "v0.11.0" ||
		rep.CDCLVersion != "v0.2.0" ||
		rep.GrobnerVersion != "v0.2.0" ||
		rep.LSPVersion != "v0.2.0" ||
		rep.HopfEtaInvariant != 1 ||
		rep.TrivialBundleHopfInvariant != 0 ||
		!slices.Equal(rep.HopfSerreTotalBetti, []int{1, 0, 0, 1}) ||
		!slices.Equal(rep.TrivialSerreTotalBetti, []int{1, 1, 1, 1}) ||
		!rep.S3SeparatedFromS2xS1 ||
		!rep.CDCLDRATCertificateVerified ||
		rep.GrobnerQuotientDimension != 4 ||
		!rep.GrobnerRadicalMemberVerified ||
		rep.LSPCrossLayerRenameFilesEdited < 2 ||
		rep.LSPQuickFixActionsGenerated < 1 {
		t.Fatalf("unexpected Wave 8 AI report: %+v", rep)
	}
}
