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

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/cca"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/cyk"
	"github.com/ericsonweah/rawgo/primitives/gomoryhu"
	rawhtml "github.com/ericsonweah/rawgo/primitives/html"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/sph"
)

func TestMVCGomoryHuTreeCCAMultiViewCYKPCFGAndSPHDamBreakEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-204-Primitives-E2E")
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

	if app.GomoryHu == nil || app.CCA == nil || app.CYK == nil || app.SPH == nil {
		t.Fatalf("expected GomoryHu, CCA, CYK, and SPH managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 204 {
		t.Fatalf("expected at least 204 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Gomory-Hu All-Pairs Minimum s-t Cut Tree (/api/gomoryhu/build & mesh companion)
	ghBody, _ := json.Marshal(gomoryhu.CutTreeRequest{
		NumVertices: 6,
		Edges: []gomoryhu.Edge{
			{U: 0, V: 1, Capacity: 10},
			{U: 0, V: 2, Capacity: 8},
			{U: 1, V: 2, Capacity: 5},
			{U: 1, V: 3, Capacity: 4},
			{U: 2, V: 4, Capacity: 7},
			{U: 3, V: 4, Capacity: 6},
			{U: 3, V: 5, Capacity: 9},
			{U: 4, V: 5, Capacity: 11},
		},
	})
	resp, err := http.Post(srv.URL+"/api/gomoryhu/build", "application/json", bytes.NewReader(ghBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/gomoryhu/build failed: err=%v status=%d", err, resp.StatusCode)
	}
	var ghRes gomoryhu.CutTreeResult
	if err := json.NewDecoder(resp.Body).Decode(&ghRes); err != nil {
		t.Fatalf("decode gomoryhu response: %v", err)
	}
	_ = resp.Body.Close()
	if ghRes.MaxFlowCallsUsed != 5 || !ghRes.TreeEdgeCutEqualityVerified || !ghRes.AllPairsCutExactMatchVerified || !ghRes.UltrametricInequalityVerified {
		t.Fatalf("expected valid Gomory-Hu tree invariants, got %+v", ghRes)
	}
	statusResp, err := http.Get(srv.URL + "/_rawgo/gomoryhu/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/gomoryhu/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	meshRep, err := mesh.ComputeMeshAllPairsGomoryHuCuts([][]int64{
		{0, 10, 8, 0, 0, 0},
		{10, 0, 5, 4, 0, 0},
		{8, 5, 0, 0, 7, 0},
		{0, 4, 0, 0, 6, 9},
		{0, 0, 7, 6, 0, 11},
		{0, 0, 0, 9, 11, 0},
	})
	if err != nil || !meshRep.AllPairsCutExactMatchVerified || !meshRep.UltrametricInequalityVerified {
		t.Fatalf("mesh.ComputeMeshAllPairsGomoryHuCuts failed: err=%v rep=%+v", err, meshRep)
	}

	// 2. Track 2: Canonical Correlation Analysis (/api/cca/analyze & analytics companion)
	n := 60
	X := make([][]float64, n)
	Y := make([][]float64, n)
	X2 := make([][2]float64, n)
	Y2 := make([][2]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		n1 := 0.15 * math.Sin(2.0*math.Pi*13.0*tm)
		n2 := 0.45 * math.Cos(2.0*math.Pi*17.0*tm)
		X[i] = []float64{1.2*z1 + 0.3*z2, -0.4*z1 + 1.1*z2}
		Y[i] = []float64{0.9*z1 - 0.2*z2 + n1, 0.5*z1 + 0.8*z2 + n2}
		X2[i] = [2]float64{X[i][0], X[i][1]}
		Y2[i] = [2]float64{Y[i][0], Y[i][1]}
	}
	ccaBody, _ := json.Marshal(cca.CCARequest{X: X, Y: Y})
	resp, err = http.Post(srv.URL+"/api/cca/analyze", "application/json", bytes.NewReader(ccaBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/cca/analyze failed: err=%v status=%d", err, resp.StatusCode)
	}
	var ccaRes cca.CCAResult
	if err := json.NewDecoder(resp.Body).Decode(&ccaRes); err != nil {
		t.Fatalf("decode cca response: %v", err)
	}
	_ = resp.Body.Close()
	if !ccaRes.WithinViewOrthogonalVerified || !ccaRes.CrossViewCorrelationVerified || ccaRes.CanonicalCorrelations[0] < 0.90 {
		t.Fatalf("expected valid CCA correlations and bi-orthogonality, got %+v", ccaRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/cca/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/cca/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	anaRep, err := analytics.AnalyzeMultiViewCanonicalCorrelation(X2, Y2)
	if err != nil || !anaRep.WithinViewOrthogonalVerified || !anaRep.CrossViewCorrelationVerified {
		t.Fatalf("analytics.AnalyzeMultiViewCanonicalCorrelation failed: err=%v rep=%+v", err, anaRep)
	}

	// 3. Track 3: Cocke-Younger-Kasami (CYK) PCFG Parser (/api/cyk/parse & html companion)
	cykBody, _ := json.Marshal(cyk.ParseRequest{
		StartSymbol: "S",
		Rules: []cyk.Rule{
			{LHS: "S", RHS: []string{"NP", "VP"}, Probability: 1.0},
			{LHS: "VP", RHS: []string{"V", "NP"}, Probability: 0.70},
			{LHS: "VP", RHS: []string{"VP", "PP"}, Probability: 0.30},
			{LHS: "NP", RHS: []string{"NP", "PP"}, Probability: 0.40},
			{LHS: "NP", RHS: []string{"astronauts"}, Probability: 0.25},
			{LHS: "NP", RHS: []string{"satellites"}, Probability: 0.20},
			{LHS: "NP", RHS: []string{"telescopes"}, Probability: 0.15},
			{LHS: "PP", RHS: []string{"P", "NP"}, Probability: 1.0},
			{LHS: "V", RHS: []string{"track"}, Probability: 1.0},
			{LHS: "P", RHS: []string{"with"}, Probability: 1.0},
		},
		Tokens: []string{"astronauts", "track", "satellites", "with", "telescopes"},
	})
	resp, err = http.Post(srv.URL+"/api/cyk/parse", "application/json", bytes.NewReader(cykBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/cyk/parse failed: err=%v status=%d", err, resp.StatusCode)
	}
	var cykRes cyk.ParseResult
	if err := json.NewDecoder(resp.Body).Decode(&cykRes); err != nil {
		t.Fatalf("decode cyk response: %v", err)
	}
	_ = resp.Body.Close()
	if !cykRes.Recognized || cykRes.ParseTreeCount != 2 || !cykRes.ViterbiLeqInsideVerified || !cykRes.InsideMatchesTreeSumVerified || !cykRes.OutsideSpanInvariantVerified {
		t.Fatalf("expected valid CYK PCFG parse and probability invariants, got %+v", cykRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/cyk/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/cyk/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	htmlRep, err := rawhtml.ParseWeightedTemplateGrammarCYK(
		"Node",
		[]rawhtml.CYKTemplateRule{
			{LHS: "Node", RHS: []string{"Open", "Body", "Close"}, Probability: 0.8},
			{LHS: "Node", RHS: []string{"Node", "Attr"}, Probability: 0.2},
			{LHS: "Body", RHS: []string{"Node"}, Probability: 0.5},
			{LHS: "Body", RHS: []string{"text"}, Probability: 0.5},
			{LHS: "Open", RHS: []string{"<div>"}, Probability: 1.0},
			{LHS: "Close", RHS: []string{"</div>"}, Probability: 1.0},
			{LHS: "Attr", RHS: []string{"class=card"}, Probability: 1.0},
		},
		[]string{"<div>", "text", "</div>", "class=card"},
	)
	if err != nil || !htmlRep.Recognized || !htmlRep.ViterbiLeqInsideVerified || !htmlRep.InsideMatchesTreeSumVerified || !htmlRep.OutsideSpanInvariantVerified {
		t.Fatalf("html.ParseWeightedTemplateGrammarCYK failed: err=%v rep=%+v", err, htmlRep)
	}

	// 4. Track 4: Smoothed Particle Hydrodynamics (/api/sph/simulate & sim companion)
	var particles []sph.Particle
	dx := 0.05
	for ix := 0; ix < 4; ix++ {
		for iy := 0; iy < 4; iy++ {
			particles = append(particles, sph.Particle{
				X:    0.05 + float64(ix)*dx,
				Y:    0.05 + float64(iy)*dx,
				Mass: 1000.0 * dx * dx,
			})
		}
	}
	sphBody, _ := json.Marshal(sph.SimulationRequest{
		DomainWidth:         1.0,
		DomainHeight:        1.0,
		SmoothingLength:     0.065,
		RestDensity:         1000.0,
		SoundSpeed:          15.0,
		TaitGamma:           7.0,
		ArtificialViscosity: 0.15,
		GravityX:            0.0,
		GravityY:            -9.81,
		Restitution:         0.5,
		TimeStep:            0.0005,
		Steps:               25,
		Particles:           particles,
	})
	resp, err = http.Post(srv.URL+"/api/sph/simulate", "application/json", bytes.NewReader(sphBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/sph/simulate failed: err=%v status=%d", err, resp.StatusCode)
	}
	var sphRes sph.SimulationResult
	if err := json.NewDecoder(resp.Body).Decode(&sphRes); err != nil {
		t.Fatalf("decode sph response: %v", err)
	}
	_ = resp.Body.Close()
	if !sphRes.TotalMassConserved || !sphRes.KernelNormalizedVerified || !sphRes.PairwiseForceAntisymmetryVerified || !sphRes.ParticlesWithinDomainVerified {
		t.Fatalf("expected valid SPH conservation and kernel invariants, got %+v", sphRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/sph/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/sph/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	simRep, err := sim.SimulateDamBreakSPH2D(4, 4, 0.05, 1.0, 1.0, 0.0005, 25)
	if err != nil || !simRep.TotalMassConserved || !simRep.KernelNormalizedVerified || !simRep.PairwiseForceAntisymmetryVerified || !simRep.ParticlesWithinDomainVerified {
		t.Fatalf("sim.SimulateDamBreakSPH2D failed: err=%v rep=%+v", err, simRep)
	}
}
