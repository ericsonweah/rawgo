package commerce_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestEvaluateIRBLEVLEXDvPAndBendersSuite(t *testing.T) {
	ctx := context.Background()

	pack := commercepack.New()
	if got := len(pack.Primitives()); got != 24 {
		t.Fatalf("len(commerce.Primitives()) = %d, want 24", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "commerce-pack-wave9-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "commerce.wave9.irb_lev_lex_dvp_benders", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(commerce.wave9.irb_lev_lex_dvp_benders): %v", err)
	}
	opRep, ok := opRes.(*commercepack.IRBLEVLEXDvPBendersReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/quant/irb-lev-lex-dvp-benders", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/irb-lev-lex-dvp-benders status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep commercepack.IRBLEVLEXDvPBendersReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.LedgerVersion != "v0.14.0" ||
		rep.BendersVersion != "v0.2.0" ||
		rep.IRBTotalCreditRWAMinor <= 0 ||
		!rep.LeverageBufferCompliant ||
		!rep.AllLargeExposuresCompliant ||
		rep.LEXConnectedGroupCount != 1 ||
		!rep.DvPHerstattRollbackVerified ||
		rep.DvPConfirmationXMLBytes <= 0 ||
		rep.Pacs010XMLBytes <= 0 ||
		!rep.BendersMagnantiWongStrengthened ||
		!rep.BendersExtensiveFormVerified ||
		rep.CollateralTotalExpectedCost <= 0 {
		t.Fatalf("unexpected Wave 9 Commerce report: %+v", rep)
	}
}
