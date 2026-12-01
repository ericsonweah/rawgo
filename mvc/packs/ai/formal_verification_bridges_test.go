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

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := aipack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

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
		t.Fatalf("unexpected Directed-HoTT AI report: %+v", rep)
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

func TestVerifyEGraphDatalogAndHomotopyPushout(t *testing.T) {
	ctx := context.Background()

	pack := aipack.New()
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
		t.Fatalf("unexpected EGraph-Datalog-Pushout report: %+v", rep)
	}
}

func TestVerifyHopfSpectralCDCLGrobnerAndLSP(t *testing.T) {
	ctx := context.Background()

	pack := aipack.New()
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
		t.Fatalf("unexpected Hopf-Spectral-CDCL-Grobner report: %+v", rep)
	}
}

func TestAIPackWave9FreudenthalKnuthBendixAndLR1EndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := aipack.New()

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
		t.Fatalf("unexpected Freudenthal-KnuthBendix-LR1 report: %+v", rep)
	}
}

func TestAIPackWave10PoincarePostnikovWhiteheadAndAngluinEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := aipack.New()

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
		t.Fatalf("unexpected Poincare-Postnikov-Angluin report: %+v", rep)
	}
}
