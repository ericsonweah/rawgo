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

func TestVerifyDirectedHoTTOctagonBuchiAndRAG(t *testing.T) {
	ctx := context.Background()

	pack := aipack.New()
	if got := len(pack.Primitives()); got != 35 {
		t.Fatalf("len(ai.Primitives()) = %d, want 35", got)
	}

	rep, err := aipack.VerifyDirectedHoTTOctagonBuchiAndRAG(ctx)
	if err != nil {
		t.Fatalf("VerifyDirectedHoTTOctagonBuchiAndRAG: %v", err)
	}
	if !rep.AllCertified ||
		!rep.DirectedHoTT.AllChecksPassed ||
		!rep.OctagonConservation.OctagonConservationCertified ||
		!rep.SettlementLiveness.AllChecksPassed ||
		!rep.MCPCapabilityAttenuated ||
		!rep.MCPEscalationRejected ||
		!rep.MCPForbiddenToolDenied ||
		!rep.MCPElicitationAccepted ||
		!rep.MCPStructuredOutputVerified ||
		rep.HybridRRFTopDocumentID != "doc-directed-hott" ||
		rep.IVFPQCompressionRatio < 4.0 {
		t.Fatalf("unexpected Wave 6 AI report: %+v", rep)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ai-pack-wave6-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/directed-octagon-buchi", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/directed-octagon-buchi status=%d body=%s", rec.Code, rec.Body.String())
	}
	var httpRep aipack.DirectedHoTTOctagonBuchiRAGReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !httpRep.AllCertified {
		t.Fatalf("expected AllCertified=true over HTTP, got %+v", httpRep)
	}
}
