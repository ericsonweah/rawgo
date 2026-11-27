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
	"github.com/ericsonweah/rawgo/primitives/imex"
	"github.com/ericsonweah/rawgo/primitives/lyndon"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/trustregion"
)

func TestMVCNetworkSimplexTrustRegionLyndonAndIMEXARKEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-252-Primitives-E2E")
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

	if app.NetworkSimplex == nil || app.TrustRegion == nil || app.Lyndon == nil || app.IMEX == nil {
		t.Fatalf("expected NetworkSimplex, TrustRegion, Lyndon, and IMEX managers initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 252 {
		t.Fatalf("expected at least 252 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Cunningham Strongly-Feasible Spanning-Tree Network Simplex (/api/networksimplex/solve & mincostflow companion)
	nsReq := networksimplex.BuildGlobalSupplyChainCirculationBenchmark()
	nsBody, _ := json.Marshal(nsReq)
	resp1, err := http.Post(srv.URL+"/api/networksimplex/solve", "application/json", bytes.NewReader(nsBody))
	if err != nil {
		t.Fatalf("POST /api/networksimplex/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/networksimplex/solve, got %d", resp1.StatusCode)
	}
	var nsRes networksimplex.CirculationResult
	if err := json.NewDecoder(resp1.Body).Decode(&nsRes); err != nil {
		t.Fatalf("decode networksimplex result failed: %v", err)
	}
	if !nsRes.Feasible || nsRes.PrimalMinCost != nsRes.DualMaxObjective ||
		!nsRes.FlowConservationVerified || !nsRes.SpanningTreeBasisVerified ||
		!nsRes.ComplementarySlacknessVerified || !nsRes.StrongDualityZeroGapVerified {
		t.Fatalf("unexpected networksimplex certificates: %+v", nsRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/networksimplex/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/networksimplex/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	cArcs := make([]mincostflow.CirculationArc, len(nsReq.Arcs))
	for i, a := range nsReq.Arcs {
		cArcs[i] = mincostflow.CirculationArc{
			From:  a.From,
			To:    a.To,
			Lower: a.Lower,
			Upper: a.Upper,
			Cost:  a.Cost,
		}
	}
	compNS, err := mincostflow.SolveNetworkSimplexCirculation(nsReq.NumVertices, nsReq.Supplies, cArcs)
	if err != nil {
		t.Fatalf("mincostflow.SolveNetworkSimplexCirculation failed: %v", err)
	}
	if compNS.PrimalMinCost != nsRes.PrimalMinCost || !compNS.StrongDualityZeroGapVerified || !compNS.ComplementarySlacknessVerified {
		t.Fatalf("mincostflow NetworkSimplex companion mismatch: comp=%+v mvc=%+v", compNS, nsRes)
	}

	// 2. Track 2: Steihaug-Toint Krylov CG Trust-Region Newton-CG & Saddle Escape (/api/trustregion/minimize & opt companion)
	trReq := trustregion.BuildSaddleRiddenQuarticBenchmark()
	trBody, _ := json.Marshal(trReq)
	resp2, err := http.Post(srv.URL+"/api/trustregion/minimize", "application/json", bytes.NewReader(trBody))
	if err != nil {
		t.Fatalf("POST /api/trustregion/minimize failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/trustregion/minimize, got %d", resp2.StatusCode)
	}
	var trRes trustregion.MinimizeResult
	if err := json.NewDecoder(resp2.Body).Decode(&trRes); err != nil {
		t.Fatalf("decode trustregion result failed: %v", err)
	}
	if trRes.NegativeCurvatureEscapes == 0 || !trRes.TrustRegionBoundVerified ||
		!trRes.MonotoneAcceptedObjectiveVerif || !trRes.FirstOrderStationaryVerified || !trRes.SecondOrderCurvatureVerified {
		t.Fatalf("unexpected trustregion certificates: %+v", trRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/trustregion/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/trustregion/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compTR, err := opt.MinimizeSteihaugTrustRegion(
		func(x []float64) float64 {
			return 0.25*(x[0]*x[0]*x[0]*x[0]+x[1]*x[1]*x[1]*x[1]) - 0.5*(x[0]*x[0]+x[1]*x[1]) + 0.1*x[0]
		},
		func(x []float64) []float64 {
			return []float64{x[0]*x[0]*x[0] - x[0] + 0.1, x[1]*x[1]*x[1] - x[1]}
		},
		[]float64{0.0, 0.0},
		0.5,
		1e-10,
		200,
	)
	if err != nil {
		t.Fatalf("opt.MinimizeSteihaugTrustRegion failed: %v", err)
	}
	if compTR.NegativeCurvatureEscapes == 0 || !compTR.FirstOrderStationaryVerified || !compTR.SecondOrderCurvatureVerified {
		t.Fatalf("opt Steihaug TrustRegion companion mismatch: %+v", compTR)
	}

	// 3. Track 3: Duval O(N) Chen-Fox-Lyndon Factorization, Booth Rotation & Z-Array (/api/lyndon/analyze & automata companion)
	lynReq := lyndon.BuildDeBruijnAndPlasmidLyndonBenchmark()
	lynBody, _ := json.Marshal(lynReq)
	resp3, err := http.Post(srv.URL+"/api/lyndon/analyze", "application/json", bytes.NewReader(lynBody))
	if err != nil {
		t.Fatalf("POST /api/lyndon/analyze failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lyndon/analyze, got %d", resp3.StatusCode)
	}
	var lynRes lyndon.AnalyzeResult
	if err := json.NewDecoder(resp3.Body).Decode(&lynRes); err != nil {
		t.Fatalf("decode lyndon result failed: %v", err)
	}
	if !lynRes.ChenFoxLyndonUniqueVerified || !lynRes.BoothDuvalRotationVerified ||
		!lynRes.ZArrayExactLCPVerified || !lynRes.PatternMatchesExactVerified {
		t.Fatalf("unexpected lyndon certificates: %+v", lynRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/lyndon/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lyndon/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compLyn := automata.FactorizeLyndonAndNecklace(lynReq.Text)
	if compLyn.CanonicalNecklace != lynRes.CanonicalNecklace || len(compLyn.Factors) != len(lynRes.Factors) ||
		!compLyn.ChenFoxLyndonUniqueVerified || !compLyn.BoothDuvalRotationVerified {
		t.Fatalf("automata Duval Lyndon companion mismatch: comp=%+v mvc=%+v", compLyn, lynRes)
	}

	// 4. Track 4: Ascher-Ruuth-Spiteri ARS(4,4,3) & ARS(2,3,2) IMEX-ARK (/api/imex/integrate & ode companion)
	imexReq := imex.BuildAdvectionDiffusionBurgersIMEXBenchmark()
	imexBody, _ := json.Marshal(imexReq)
	resp4, err := http.Post(srv.URL+"/api/imex/integrate", "application/json", bytes.NewReader(imexBody))
	if err != nil {
		t.Fatalf("POST /api/imex/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/imex/integrate, got %d", resp4.StatusCode)
	}
	var imexRes imex.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&imexRes); err != nil {
		t.Fatalf("decode imex result failed: %v", err)
	}
	if !imexRes.CoupledTableauOrderVerified || !imexRes.ImplicitLStabilityVerified ||
		!imexRes.SharedStageLUVerified || !imexRes.NonlinearStageResidualVerified || !imexRes.TargetAccuracyVerified {
		t.Fatalf("unexpected imex certificates: %+v", imexRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/imex/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/imex/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compIMEX, err := ode.IntegrateIMEXARS443(
		func(_ float64, y []float64) []float64 {
			r2 := y[0]*y[0] + y[1]*y[1]
			return []float64{-y[1] + (1.0-r2)*y[0], y[0] + (1.0-r2)*y[1]}
		},
		func(tm float64, y []float64) []float64 {
			d0, d1 := y[0]-math.Cos(tm), y[1]-math.Sin(tm)
			return []float64{-2000.0 * d0, -2000.0 * (d1 + 0.25*d0*d0)}
		},
		0.0, 1.5, []float64{1.0, 0.0},
		ode.IMEXOptions{InitialStep: 0.005, RelTol: 1e-7, AbsTol: 1e-9},
	)
	if err != nil {
		t.Fatalf("ode.IntegrateIMEXARS443 failed: %v", err)
	}
	lastPt := compIMEX.Points[len(compIMEX.Points)-1]
	if !compIMEX.SharedStageLUVerified || !compIMEX.NonlinearStageResidualVerified ||
		math.Abs(lastPt.Y[0]-math.Cos(1.5)) > 2e-5 {
		t.Fatalf("ode IMEX ARS443 companion mismatch: %+v", compIMEX)
	}
}
