package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dg"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/fst"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/planarity"
	"github.com/ericsonweah/rawgo/primitives/sdp"
)

func TestMVCPlanarityLRSDPMaxCutFSTTransducerAndNodalDGEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Heliosphere-V12-Primitives-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")
	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Planarity == nil || app.SDP == nil || app.FST == nil || app.DG == nil {
		t.Fatalf("expected Planarity, SDP, FST, and DG managers initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 280 {
		t.Fatalf("expected at least 280 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Planarity + Graph Companion
	petReq := planarity.BuildPetersenNonPlanarK33Benchmark()
	petBody, _ := json.Marshal(petReq)
	resp1, err := http.Post(srv.URL+"/api/planarity/solve", "application/json", bytes.NewReader(petBody))
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/planarity/solve failed: err=%v status=%v", err, resp1)
	}
	defer resp1.Body.Close()
	var petRes planarity.Result
	if err := json.NewDecoder(resp1.Body).Decode(&petRes); err != nil {
		t.Fatalf("decode planarity: %v", err)
	}
	if petRes.IsPlanar || !petRes.KuratowskiCertificateVerified {
		t.Fatalf("unexpected planarity result: %+v", petRes)
	}
	gEdges := make([]graph.PlanarityEdge, len(petReq.Edges))
	for i, e := range petReq.Edges {
		gEdges[i] = graph.PlanarityEdge{U: e.U, V: e.V}
	}
	gRep, err := graph.TestGraphPlanarityLR(petReq.NumVertices, gEdges)
	if err != nil || gRep.IsPlanar || !gRep.KuratowskiCertificateVerified {
		t.Fatalf("graph.TestGraphPlanarityLR companion mismatch: %v / %+v", err, gRep)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/planarity/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/planarity/status failed: %v", err)
	}
	_ = st1.Body.Close()

	// 2. SDP + Opt Companion
	c5Req := sdp.BuildPentagonC5MaxCutBenchmark()
	c5Body, _ := json.Marshal(c5Req)
	resp2, err := http.Post(srv.URL+"/api/sdp/maxcut", "application/json", bytes.NewReader(c5Body))
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/sdp/maxcut failed: err=%v status=%v", err, resp2)
	}
	defer resp2.Body.Close()
	var c5Res sdp.MaxCutResult
	if err := json.NewDecoder(resp2.Body).Decode(&c5Res); err != nil {
		t.Fatalf("decode sdp: %v", err)
	}
	if !c5Res.GWBoundVerified || !c5Res.SDPResult.PSDConeVerified {
		t.Fatalf("unexpected sdp result: %+v", c5Res)
	}
	oEdges := make([]opt.SDPMaxCutEdge, len(c5Req.Edges))
	for i, e := range c5Req.Edges {
		oEdges[i] = opt.SDPMaxCutEdge{U: e.U, V: e.V, W: e.W}
	}
	oRep, err := opt.SolveMaxCutSDP(c5Req.NumVertices, oEdges, 64, 42)
	if err != nil || math.Abs(oRep.SDPRelaxationBound-c5Res.SDPRelaxationBound) > 1e-5 {
		t.Fatalf("opt.SolveMaxCutSDP companion mismatch: %v / %+v", err, oRep)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/sdp/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/sdp/status failed: %v", err)
	}
	_ = st2.Body.Close()

	// 3. FST + Automata Companion
	fstPayload, _ := json.Marshal(map[string]any{"fuzzy_word": "transduxer", "max_edits": 1})
	resp3, err := http.Post(srv.URL+"/api/fst/build", "application/json", bytes.NewReader(fstPayload))
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/fst/build failed: err=%v status=%v", err, resp3)
	}
	defer resp3.Body.Close()
	var fstOut struct {
		MinimalFST fst.MinimalFST   `json:"minimal_fst"`
		FuzzyHits  []fst.FuzzyMatch `json:"fuzzy_hits"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&fstOut); err != nil {
		t.Fatalf("decode fst: %v", err)
	}
	if !fstOut.MinimalFST.MyhillNerodeMinimalVerified || len(fstOut.FuzzyHits) == 0 {
		t.Fatalf("unexpected fst result: %+v", fstOut)
	}
	aRep, err := automata.ComposeAndDecodeWFSTMohri(
		2, 0, map[int]float64{1: 0}, []automata.MohriWFSTArc{{From: 0, To: 1, ILabel: "a", OLabel: "b", Weight: 0.5}},
		2, 0, map[int]float64{1: 0}, []automata.MohriWFSTArc{{From: 0, To: 1, ILabel: "b", OLabel: "c", Weight: 0.25}},
	)
	if err != nil || !aRep.CompositionExactVerified || math.Abs(aRep.TropicalBestWeight-0.75) > 1e-9 {
		t.Fatalf("automata.ComposeAndDecodeWFSTMohri companion mismatch: %v / %+v", err, aRep)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/fst/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/fst/status failed: %v", err)
	}
	_ = st3.Body.Close()

	// 4. DG + FEM Companion
	dgCfg := dg.Config{NumElements: 16, DegreeP: 3, DomainA: 0, DomainB: 1, FinalTime: 0.5, Flux: dg.LinearAdvectionFlux, AdvectionSpeed: 1.0}
	dgBody, _ := json.Marshal(dgCfg)
	resp4, err := http.Post(srv.URL+"/api/dg/simulate", "application/json", bytes.NewReader(dgBody))
	if err != nil || resp4.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dg/simulate failed: err=%v status=%v", err, resp4)
	}
	defer resp4.Body.Close()
	var dgRes dg.SimulationResult
	if err := json.NewDecoder(resp4.Body).Decode(&dgRes); err != nil {
		t.Fatalf("decode dg: %v", err)
	}
	if !dgRes.ConservationVerified || dgRes.L2Error > 1e-4 {
		t.Fatalf("unexpected dg result: %+v", dgRes)
	}
	fSol, err := fem.SolveNodalDiscontinuousGalerkin1D(16, 3, 1.0, 0.5)
	if err != nil || math.Abs(fSol.L2Error-dgRes.L2Error) > 1e-11 {
		t.Fatalf("fem.SolveNodalDiscontinuousGalerkin1D companion mismatch: %v / %+v", err, fSol)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/dg/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/dg/status failed: %v", err)
	}
	_ = st4.Body.Close()
}
