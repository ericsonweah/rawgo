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

	"github.com/ericsonweah/rawgo/primitives/aho"
	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/lbm"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	"github.com/ericsonweah/rawgo/primitives/particlefilter"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/tutte"
)

func TestMVCLBMTutteParticleFilterAndAhoCorasickEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-180-Primitives-E2E")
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

	if app.LBM == nil || app.Tutte == nil || app.ParticleFilter == nil || app.Aho == nil {
		t.Fatalf("expected LBM, Tutte, ParticleFilter, and Aho managers to be initialized on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: D2Q9 Lattice Boltzmann BGK Fluid Dynamics (/api/lbm/simulate & sim companion)
	obs := make([][]bool, 8)
	for y := 0; y < 8; y++ {
		obs[y] = make([]bool, 16)
		if y == 0 || y == 7 {
			for x := 0; x < 16; x++ {
				obs[y][x] = true
			}
		}
	}
	obs[3][5] = true
	lbmBody, _ := json.Marshal(lbm.Config{
		Width:      16,
		Height:     8,
		Tau:        0.8,
		ForceX:     1e-4,
		Steps:      40,
		Obstacles:  obs,
		InitialRho: 1.0,
	})
	resp1, err := http.Post(srv.URL+"/api/lbm/simulate", "application/json", bytes.NewReader(lbmBody))
	if err != nil {
		t.Fatalf("POST /api/lbm/simulate: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/lbm/simulate, got %d", resp1.StatusCode)
	}
	var lbmRes lbm.FieldSummary
	if err := json.NewDecoder(resp1.Body).Decode(&lbmRes); err != nil {
		t.Fatalf("decode lbm: %v", err)
	}
	if lbmRes.MeanUx <= 0 || lbmRes.MaxAbsVorticity <= 0 || lbmRes.MassDrift > 1e-9 {
		t.Fatalf("unexpected LBM response: %+v", lbmRes)
	}
	simRep, err := sim.SimulateDatacenterAirflowLBM2D(16, 8, 40, 0.8, 1e-4, obs)
	if err != nil || simRep.MeanAirflowUx <= 0 {
		t.Fatalf("SimulateDatacenterAirflowLBM2D failed: %+v, err=%v", simRep, err)
	}

	// 2. Track 2: Tutte Polynomial Deletion-Contraction & Network Reliability (/api/tutte/analyze & mesh companion)
	tutteBody, _ := json.Marshal(tutte.Config{
		NumVertices: 4,
		Edges: []tutte.Edge{
			{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
			{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
		},
		EdgeReliability: 0.9,
		ColorCountK:     4,
	})
	resp2, err := http.Post(srv.URL+"/api/tutte/analyze", "application/json", bytes.NewReader(tutteBody))
	if err != nil {
		t.Fatalf("POST /api/tutte/analyze: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/tutte/analyze, got %d", resp2.StatusCode)
	}
	var tutteRes tutte.Analysis
	if err := json.NewDecoder(resp2.Body).Decode(&tutteRes); err != nil {
		t.Fatalf("decode tutte: %v", err)
	}
	if tutteRes.SpanningTrees != 16 || tutteRes.AcyclicOrientations != 24 || tutteRes.ChromaticColoringsK != 24 {
		t.Fatalf("unexpected Tutte K4 analysis: %+v", tutteRes)
	}
	meshRep, err := mesh.EvaluateMeshAllTerminalTutteReliability(4, [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}}, 0.8)
	if err != nil || meshRep.SpanningTrees != 4 || math.Abs(meshRep.AllTerminalReliability-0.8192) > 1e-9 {
		t.Fatalf("EvaluateMeshAllTerminalTutteReliability failed: %+v, err=%v", meshRep, err)
	}

	// 3. Track 3: Sequential Monte Carlo Particle Filter (/api/particlefilter/run & anomaly companion)
	trueStates := make([]float64, 24)
	pfObs := make([]float64, 24)
	x := 0.5
	for i := 0; i < 24; i++ {
		if i > 0 {
			x = 0.9*x + 0.2*math.Sin(x)
		}
		trueStates[i] = x
		pfObs[i] = x + 0.05*x*x*x + 0.4*math.Sin(float64(i)*1.7)
	}
	pfBody, _ := json.Marshal(particlefilter.Config{
		Observations:      pfObs,
		TrueStates:        trueStates,
		NumParticles:      256,
		Phi:               0.9,
		NonlinearAmp:      0.2,
		CubicObsCoeff:     0.05,
		ProcessVar:        0.02,
		ObsVar:            0.18,
		InitialMean:       0.5,
		InitialVar:        0.1,
		ResampleThreshold: 0.5,
		Seed:              99,
	})
	resp3, err := http.Post(srv.URL+"/api/particlefilter/run", "application/json", bytes.NewReader(pfBody))
	if err != nil {
		t.Fatalf("POST /api/particlefilter/run: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/particlefilter/run, got %d", resp3.StatusCode)
	}
	var pfRes particlefilter.Summary
	if err := json.NewDecoder(resp3.Body).Decode(&pfRes); err != nil {
		t.Fatalf("decode particlefilter: %v", err)
	}
	if pfRes.PosteriorRMSE >= pfRes.ObservationRMSE || pfRes.MeanEffectiveN <= 0 {
		t.Fatalf("unexpected ParticleFilter summary: %+v", pfRes)
	}
	anomRep, err := anomaly.TrackNonlinearMetricParticleFilter([]float64{0.2, 0.22, 0.19, 4.5, 0.21}, 256, 0.02, 0.05, 2.5)
	if err != nil || len(anomRep.AnomalyIndices) == 0 {
		t.Fatalf("TrackNonlinearMetricParticleFilter failed: %+v, err=%v", anomRep, err)
	}

	// 4. Track 4: Aho-Corasick Multi-Pattern Automaton (/api/aho/scan & security companion)
	ahoBody, _ := json.Marshal(aho.ScanRequest{
		Patterns:          []string{"he", "she", "his", "hers"},
		Text:              "ushers",
		RedactReplacement: "***",
	})
	resp4, err := http.Post(srv.URL+"/api/aho/scan", "application/json", bytes.NewReader(ahoBody))
	if err != nil {
		t.Fatalf("POST /api/aho/scan: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/aho/scan, got %d", resp4.StatusCode)
	}
	var ahoRes aho.ScanSummary
	if err := json.NewDecoder(resp4.Body).Decode(&ahoRes); err != nil {
		t.Fatalf("decode aho: %v", err)
	}
	if ahoRes.TotalMatches != 3 || ahoRes.RedactedText != "u***rs" {
		t.Fatalf("unexpected Aho-Corasick response: %+v", ahoRes)
	}
	secRep, err := security.ScanPayloadAhoCorasickSignatures([]string{"UNION SELECT", "SELECT"}, "id=1 UNION SELECT *")
	if err != nil || !secRep.Blocked || secRep.TotalHits != 2 {
		t.Fatalf("ScanPayloadAhoCorasickSignatures failed: %+v, err=%v", secRep, err)
	}
}
