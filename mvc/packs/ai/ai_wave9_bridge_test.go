package ai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestAIPackWave9FreudenthalKnuthBendixAndLR1EndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := aipack.New()
	if got := len(pack.Primitives()); got != 19 {
		t.Fatalf("len(ai.Primitives()) = %d, want 19", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-wave9-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ai.wave9.freudenthal_knuthbendix_lr1", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.wave9.freudenthal_knuthbendix_lr1): %v", err)
	}
	opRep, ok := opRes.(*aipack.FreudenthalKnuthBendixLR1Report)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/freudenthal-knuthbendix-lr1", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/freudenthal-knuthbendix-lr1 status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep aipack.FreudenthalKnuthBendixLR1Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.GentzenVersion != "v0.11.0" ||
		rep.KnuthBendixVersion != "v0.2.0" ||
		rep.LR1Version != "v0.2.0" ||
		!rep.FreudenthalStableIsoVerified ||
		!rep.Pi4S3ZMod2Verified ||
		!rep.CP2VsWedgeS2S4SeparatedByCupRing ||
		!rep.TorusExteriorAlgebraVerified ||
		!rep.LPOAndKBOOrderingsVerified ||
		!rep.KBConfluenceVerified ||
		!rep.KBWordProblemDecidedEqual ||
		!rep.ConflictCounterexampleUnifying ||
		!rep.IncrementalParityVerified ||
		rep.IncrementalReusedSubtrees < 2 {
		t.Fatalf("unexpected Wave 9 AI report: %+v", rep)
	}
}
