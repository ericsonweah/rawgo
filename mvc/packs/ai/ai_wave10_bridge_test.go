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

func TestAIPackWave10PoincarePostnikovWhiteheadAndAngluinEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := aipack.New()
	if got := len(pack.Primitives()); got != 35 {
		t.Fatalf("len(ai.Primitives()) = %d, want 35", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-wave10-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ai.wave10.poincare_postnikov_angluin", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.wave10.poincare_postnikov_angluin): %v", err)
	}
	opRep, ok := opRes.(*aipack.PoincarePostnikovAngluinReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/poincare-postnikov-angluin", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/poincare-postnikov-angluin status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep aipack.PoincarePostnikovAngluinReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.GentzenVersion != "v0.11.0" ||
		rep.AngluinVersion != "v0.2.0" ||
		!rep.TorusOrientableZ ||
		!rep.TorusIntegralPoincareDualityOK ||
		rep.TorusMiddleIntersectionDetAbs != 1 ||
		!rep.CP2KuehnelIntegralPoincareDualityOK ||
		rep.KleinOrientableZ ||
		rep.KleinIntegralPoincareDualityOK ||
		!rep.KleinMod2PoincareDualityOK ||
		!rep.PostnikovS2NonTrivialKInvariant ||
		!rep.PostnikovS2SeparatedFromEMProduct ||
		!rep.WhiteheadDeg1IntegralEquivalence ||
		!rep.WhiteheadDeg2RationalOnlyVerified ||
		!rep.AngluinRivestSchapireSavingsOK ||
		rep.MealyTCPLearnedStates != 4 ||
		!rep.MealyTCPCanonicalIsomorphicOK {
		t.Fatalf("unexpected Wave 10 AI report: %+v", rep)
	}
}
