package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/cas"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/grobner"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/waveeq"
)

func TestMVCGrobnerBuchbergerBeliefDempsterMinCostFlowAndWaveEqFDTDEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-188-Primitives-E2E")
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

	if app.Grobner == nil || app.Belief == nil || app.MinCostFlow == nil || app.WaveEq == nil {
		t.Fatalf("expected Grobner, Belief, MinCostFlow, and WaveEq managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 188 {
		t.Fatalf("expected at least 188 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Buchberger Reduced Gröbner Basis & Multivariate Ideal Membership (/api/grobner/solve & cas companion)
	gbBody, _ := json.Marshal(grobner.Config{
		NumVars: 2,
		Order:   "lex",
		Generators: []grobner.Polynomial{
			{Terms: []grobner.Term{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: 1, Exps: []int{0, 2}}, {Coeff: -1, Exps: []int{0, 0}}}},
			{Terms: []grobner.Term{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: -1, Exps: []int{0, 1}}}},
		},
		TestPolynomial: &grobner.Polynomial{
			Terms: []grobner.Term{{Coeff: 1, Exps: []int{0, 2}}, {Coeff: 1, Exps: []int{0, 1}}, {Coeff: -1, Exps: []int{0, 0}}},
		},
	})
	resp1, err := http.Post(srv.URL+"/api/grobner/solve", "application/json", bytes.NewReader(gbBody))
	if err != nil {
		t.Fatalf("POST /api/grobner/solve: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/grobner/solve, got %d", resp1.StatusCode)
	}
	var gbRes grobner.Analysis
	if err := json.NewDecoder(resp1.Body).Decode(&gbRes); err != nil {
		t.Fatalf("decode grobner: %v", err)
	}
	if !gbRes.InIdeal || len(gbRes.ReducedBasis) < 2 {
		t.Fatalf("unexpected Grobner result: %+v", gbRes)
	}
	casRep, err := cas.VerifyPolynomialIdealMembershipBuchberger(
		2,
		[][]cas.GrobnerTerm{
			{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: 1, Exps: []int{0, 2}}, {Coeff: -1, Exps: []int{0, 0}}},
			{{Coeff: 1, Exps: []int{2, 0}}, {Coeff: -1, Exps: []int{0, 1}}},
		},
		[]cas.GrobnerTerm{{Coeff: 1, Exps: []int{0, 2}}, {Coeff: 1, Exps: []int{0, 1}}, {Coeff: -1, Exps: []int{0, 0}}},
	)
	if err != nil || !casRep.InIdeal || casRep.BasisSize < 2 {
		t.Fatalf("VerifyPolynomialIdealMembershipBuchberger failed: %+v, err=%v", casRep, err)
	}

	// 2. Track 2: Dempster-Shafer Theory of Evidence & Smets Pignistic Transform (/api/belief/fuse & ai companion)
	bfBody, _ := json.Marshal(belief.FusionRequest{
		Frame: []string{"alpha", "beta", "gamma"},
		Rule:  "dempster",
		Sources: [][]belief.FocalSet{
			{
				{Elements: []string{"alpha", "beta"}, Mass: 0.6},
				{Elements: []string{"alpha"}, Mass: 0.3},
				{Elements: []string{"alpha", "beta", "gamma"}, Mass: 0.1},
			},
			{
				{Elements: []string{"alpha"}, Mass: 0.5},
				{Elements: []string{"beta", "gamma"}, Mass: 0.3},
				{Elements: []string{"alpha", "beta", "gamma"}, Mass: 0.2},
			},
		},
	})
	resp2, err := http.Post(srv.URL+"/api/belief/fuse", "application/json", bytes.NewReader(bfBody))
	if err != nil {
		t.Fatalf("POST /api/belief/fuse: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/belief/fuse, got %d", resp2.StatusCode)
	}
	var bfRes belief.FusionResult
	if err := json.NewDecoder(resp2.Body).Decode(&bfRes); err != nil {
		t.Fatalf("decode belief: %v", err)
	}
	if !bfRes.ValidMassSum || !bfRes.SubadditiveVerified || bfRes.MostBetPHypothesis != "alpha" {
		t.Fatalf("unexpected Belief fusion result: %+v", bfRes)
	}
	aiRep, err := ai.FuseMultiAgentEvidenceDempster(
		3,
		[]ai.AgentEvidenceFocalSet{{Mask: 0b011, Mass: 0.6}, {Mask: 0b001, Mass: 0.3}, {Mask: 0b111, Mass: 0.1}},
		[]ai.AgentEvidenceFocalSet{{Mask: 0b001, Mass: 0.5}, {Mask: 0b110, Mass: 0.3}, {Mask: 0b111, Mass: 0.2}},
	)
	if err != nil || !aiRep.SubadditiveVerified || aiRep.BestHypothesisIndex != 0 {
		t.Fatalf("FuseMultiAgentEvidenceDempster failed: %+v, err=%v", aiRep, err)
	}

	// 3. Track 3: Minimum-Cost Maximum Flow (/api/mincostflow/solve & sharding companion)
	mcfBody, _ := json.Marshal(mincostflow.FlowRequest{
		NumNodes: 4,
		Source:   0,
		Sink:     3,
		Arcs: []mincostflow.Arc{
			{From: 0, To: 1, Capacity: 4, Cost: 1},
			{From: 0, To: 2, Capacity: 2, Cost: 2},
			{From: 1, To: 2, Capacity: 2, Cost: 1},
			{From: 1, To: 3, Capacity: 2, Cost: 3},
			{From: 2, To: 3, Capacity: 4, Cost: 1},
		},
	})
	resp3, err := http.Post(srv.URL+"/api/mincostflow/solve", "application/json", bytes.NewReader(mcfBody))
	if err != nil {
		t.Fatalf("POST /api/mincostflow/solve: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/mincostflow/solve, got %d", resp3.StatusCode)
	}
	var mcfRes mincostflow.FlowResult
	if err := json.NewDecoder(resp3.Body).Decode(&mcfRes); err != nil {
		t.Fatalf("decode mincostflow: %v", err)
	}
	if mcfRes.MaxFlow != 6 || mcfRes.MinCost != 20 || !mcfRes.FlowConservationVerified || !mcfRes.ComplementarySlacknessVerified {
		t.Fatalf("unexpected MinCostFlow result: %+v", mcfRes)
	}
	shRep, err := sharding.ComputeMinCostShardRebalanceSchedule(
		[]int64{5, 3, 0, 0},
		[]int64{0, 0, 4, 4},
		[][]int64{{0, 0, 3, 3}, {0, 0, 3, 3}, {0, 0, 0, 0}, {0, 0, 0, 0}},
		[][]int64{{0, 0, 2, 5}, {0, 0, 4, 1}, {0, 0, 0, 0}, {0, 0, 0, 0}},
	)
	if err != nil || shRep.TotalShardsMoved != 8 || shRep.MinimumMigrationCost != 22 || !shRep.ComplementarySlacknessVerified {
		t.Fatalf("ComputeMinCostShardRebalanceSchedule failed: %+v, err=%v", shRep, err)
	}

	// 4. Track 4: 1D/2D Hyperbolic Wave Equation FDTD (/api/waveeq/simulate & dsp companion)
	wvBody, _ := json.Marshal(waveeq.WaveSimulationRequest{
		Nx:        41,
		Ny:        41,
		WaveSpeed: 1.0,
		Steps:     50,
		Boundary:  "dirichlet",
		StandingMode: &waveeq.StandingMode{
			ModeX:     1,
			ModeY:     1,
			Amplitude: 1.0,
		},
	})
	resp4, err := http.Post(srv.URL+"/api/waveeq/simulate", "application/json", bytes.NewReader(wvBody))
	if err != nil {
		t.Fatalf("POST /api/waveeq/simulate: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/waveeq/simulate, got %d", resp4.StatusCode)
	}
	var wvRes waveeq.WaveSimulationResult
	if err := json.NewDecoder(resp4.Body).Decode(&wvRes); err != nil {
		t.Fatalf("decode waveeq: %v", err)
	}
	if !wvRes.CFLStable || wvRes.RelativeEnergyDrift > 1e-10 || wvRes.StandingWaveL2Err > 0.01 {
		t.Fatalf("unexpected WaveEq simulation result: %+v", wvRes)
	}
	dspRep, err := dsp.SimulateAcousticWaveguideFDTD(65, 80, 0.5)
	if err != nil || !dspRep.CFLStable || dspRep.RelativeEnergyDrift > 1e-11 {
		t.Fatalf("SimulateAcousticWaveguideFDTD failed: %+v, err=%v", dspRep, err)
	}

	// Verify all 4 status endpoints return HTTP 200
	for _, ep := range []string{
		"/_rawgo/grobner/status",
		"/_rawgo/belief/status",
		"/_rawgo/mincostflow/status",
		"/_rawgo/waveeq/status",
	} {
		stResp, err := http.Get(srv.URL + ep)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		stResp.Body.Close()
		if stResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from %s, got %d", ep, stResp.StatusCode)
		}
	}
}
