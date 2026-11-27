package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/changepoint"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/hypergraph"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/spatial"
)

func TestMVCFEMEllipticAuctionVCGChangepointPELTAndHypergraphBergeEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-184-Primitives-E2E")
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

	if app.FEM == nil || app.Auction == nil || app.Changepoint == nil || app.Hypergraph == nil {
		t.Fatalf("expected FEM, Auction, Changepoint, and Hypergraph managers to be initialized on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: 2D P1 Galerkin Finite Element Method (/api/fem/solve & spatial companion)
	femBody, _ := json.Marshal(fem.Config{
		GridNx:                10,
		GridNy:                10,
		Alpha:                 1.0,
		Kappa:                 1.0,
		ManufacturedEigenmode: true,
	})
	resp1, err := http.Post(srv.URL+"/api/fem/solve", "application/json", bytes.NewReader(femBody))
	if err != nil {
		t.Fatalf("POST /api/fem/solve: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/fem/solve, got %d", resp1.StatusCode)
	}
	var femRes fem.Solution
	if err := json.NewDecoder(resp1.Body).Decode(&femRes); err != nil {
		t.Fatalf("decode fem: %v", err)
	}
	if femRes.L2Error > 0.025 || femRes.CenterValue < 0.97 || femRes.EnergyNorm <= 0 {
		t.Fatalf("unexpected FEM solution: %+v", femRes)
	}
	spRep, err := spatial.SolveSpatialThermalPoissonFEM2D(8, 1.0, 10.0)
	if err != nil || spRep.PeakValue <= 0 || spRep.EnergyNorm <= 0 {
		t.Fatalf("SolveSpatialThermalPoissonFEM2D failed: %+v, err=%v", spRep, err)
	}

	// 2. Track 2: Combinatorial VCG Clarke-Pivot Mechanism (/api/auction/vcg & orderbook companion)
	vcgBody, _ := json.Marshal(auction.Config{
		NumItems: 2,
		Bids: []auction.PackageBid{
			{BidderID: "Bidder-A", Items: []int{0}, Value: 60},
			{BidderID: "Bidder-B", Items: []int{1}, Value: 70},
			{BidderID: "Bidder-C", Items: []int{0, 1}, Value: 110},
		},
		UniformMaxBound: 120,
	})
	resp2, err := http.Post(srv.URL+"/api/auction/vcg", "application/json", bytes.NewReader(vcgBody))
	if err != nil {
		t.Fatalf("POST /api/auction/vcg: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/auction/vcg, got %d", resp2.StatusCode)
	}
	var vcgRes auction.Outcome
	if err := json.NewDecoder(resp2.Body).Decode(&vcgRes); err != nil {
		t.Fatalf("decode auction: %v", err)
	}
	if vcgRes.OptimalSocialWelfare != 130 || vcgRes.TotalVCGRevenue != 90 || !vcgRes.IndividuallyRational {
		t.Fatalf("unexpected VCG outcome: %+v", vcgRes)
	}
	obRep, err := orderbook.ClearCombinatorialBlockVCG(2, []string{"A", "B", "C"}, []uint64{0b01, 0b10, 0b11}, []float64{60, 70, 110})
	if err != nil || obRep.OptimalWelfare != 130 || obRep.TotalVCGRevenue != 90 {
		t.Fatalf("ClearCombinatorialBlockVCG failed: %+v, err=%v", obRep, err)
	}

	// 3. Track 3: PELT / BOCPD / CUSUM Changepoint Engine (/api/changepoint/detect & monitor companion)
	sig := make([]float64, 24)
	for i := 0; i < 8; i++ {
		sig[i] = 1.0
	}
	for i := 8; i < 16; i++ {
		sig[i] = 5.5
	}
	for i := 16; i < 24; i++ {
		sig[i] = 2.0
	}
	cpBody, _ := json.Marshal(changepoint.Config{
		Signal:      sig,
		PenaltyBeta: 3.5,
		MinSegLen:   2,
	})
	resp3, err := http.Post(srv.URL+"/api/changepoint/detect", "application/json", bytes.NewReader(cpBody))
	if err != nil {
		t.Fatalf("POST /api/changepoint/detect: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/changepoint/detect, got %d", resp3.StatusCode)
	}
	var cpRes changepoint.Analysis
	if err := json.NewDecoder(resp3.Body).Decode(&cpRes); err != nil {
		t.Fatalf("decode changepoint: %v", err)
	}
	if len(cpRes.Changepoints) != 2 || cpRes.Changepoints[0] != 8 || cpRes.Changepoints[1] != 16 {
		t.Fatalf("unexpected PELT changepoints: %+v", cpRes)
	}
	monRep, err := monitor.DetectSLOLatencyChangepointsPELT([]float64{10, 11, 10, 10, 45, 46, 44, 45}, 4.0, 2)
	if err != nil || len(monRep.Changepoints) != 1 || monRep.Changepoints[0] != 4 {
		t.Fatalf("DetectSLOLatencyChangepointsPELT failed: %+v, err=%v", monRep, err)
	}

	// 4. Track 4: Berge Hypergraph Transversal & Property B (/api/hypergraph/analyze & datalog companion)
	hgBody, _ := json.Marshal(hypergraph.Config{
		NumVertices: 7,
		Hyperedges: [][]int{
			{0, 1, 3}, {1, 2, 4}, {2, 3, 5}, {3, 4, 6},
			{4, 5, 0}, {5, 6, 1}, {6, 0, 2},
		},
	})
	resp4, err := http.Post(srv.URL+"/api/hypergraph/analyze", "application/json", bytes.NewReader(hgBody))
	if err != nil {
		t.Fatalf("POST /api/hypergraph/analyze: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/hypergraph/analyze, got %d", resp4.StatusCode)
	}
	var hgRes hypergraph.Analysis
	if err := json.NewDecoder(resp4.Body).Decode(&hgRes); err != nil {
		t.Fatalf("decode hypergraph: %v", err)
	}
	if len(hgRes.MinimalTransversals) != 7 || hgRes.MinHittingSetSize != 3 || hgRes.HasPropertyB2Color {
		t.Fatalf("unexpected Fano hypergraph response: %+v", hgRes)
	}
	dlRep, err := datalog.ComputeMinimalDiagnosisHittingSets(5, [][]int{{0, 1}, {1, 2}, {0, 2, 3}})
	if err != nil || dlRep.MinDiagnosisSize != 2 || len(dlRep.MinimalDiagnoses) != 4 {
		t.Fatalf("ComputeMinimalDiagnosisHittingSets failed: %+v, err=%v", dlRep, err)
	}
}
