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

func TestVerifyEGraphDatalogAndHomotopyPushout(t *testing.T) {
	ctx := context.Background()

	pack := aipack.New()
	if got := len(pack.Primitives()); got != 19 {
		t.Fatalf("len(ai.Primitives()) = %d, want 19", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-pack-wave7-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ai.wave7.egraph_datalog_pushout", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.wave7.egraph_datalog_pushout): %v", err)
	}
	opRep, ok := opRes.(*aipack.EGraphDatalogPushoutReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/egraph-datalog-pushout", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/egraph-datalog-pushout status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep aipack.EGraphDatalogPushoutReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		!rep.EGraphZeroGuardSound ||
		rep.EGraphTotalDAGCost >= rep.EGraphEquivalentTreeCost ||
		rep.DatalogStrataCount < 2 ||
		len(rep.DatalogWhyProvenance.MinimalWitnessSets) != 2 ||
		rep.DatalogMagicMatchedTuples != 3 ||
		!rep.SuspensionBoolS1Certified ||
		len(rep.TorusMayerVietorisBetti) != 3 ||
		rep.TorusMayerVietorisBetti[0] != 1 ||
		rep.TorusMayerVietorisBetti[1] != 2 ||
		rep.TorusMayerVietorisBetti[2] != 1 ||
		rep.HomotopyPushoutSuite == nil ||
		!rep.HomotopyPushoutSuite.AllChecksPassed {
		t.Fatalf("unexpected Wave 7 AI report: %+v", rep)
	}
}
