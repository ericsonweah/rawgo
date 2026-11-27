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

	"github.com/ericsonweah/rawgo/primitives/bem"
	"github.com/ericsonweah/rawgo/primitives/christofides"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/geo"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/nystrom"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func TestMVCChristofidesTSPNystromKernelKripkeCTLMilestone200AndBEMEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-200-Primitives-Milestone-E2E")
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

	if app.Christofides == nil || app.Nystrom == nil || app.Kripke == nil || app.BEM == nil {
		t.Fatalf("expected Christofides, Nystrom, Kripke, and BEM managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 200 {
		t.Fatalf("expected >= 200 IntegratedPrimitives() for the 200 Standalone Primitives Milestone, got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Nicos Christofides 3/2-Approximation Metric TSP & Held-Karp Lower Bound (/api/christofides/solve & geo companion)
	tspBody, _ := json.Marshal(christofides.TSPRequest{
		Points: []christofides.Point2D{
			{X: 0, Y: 0},
			{X: 2, Y: 0},
			{X: 4, Y: 0},
			{X: 4, Y: 2},
			{X: 4, Y: 4},
			{X: 2, Y: 4},
			{X: 0, Y: 4},
			{X: 0, Y: 2},
		},
		HeldKarpSteps: 80,
	})
	resp1, err := http.Post(srv.URL+"/api/christofides/solve", "application/json", bytes.NewReader(tspBody))
	if err != nil {
		t.Fatalf("POST /api/christofides/solve: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/christofides/solve, got %d", resp1.StatusCode)
	}
	var tspRes christofides.TSPResult
	if err := json.NewDecoder(resp1.Body).Decode(&tspRes); err != nil {
		t.Fatalf("decode christofides: %v", err)
	}
	if !tspRes.MetricTriangleInequality || !tspRes.ThreeHalvesBoundVerified || !tspRes.ValidHamiltonianPermutation || math.Abs(tspRes.TwoOptCost-16.0) > 1e-6 {
		t.Fatalf("unexpected Christofides TSP result: %+v", tspRes)
	}
	geoRep, err := geo.OptimizeWaypointTourChristofides([]geo.GeoWaypoint2D{
		{ID: "wp-0", X: 0, Y: 0},
		{ID: "wp-1", X: 3, Y: 0},
		{ID: "wp-2", X: 6, Y: 0},
		{ID: "wp-3", X: 6, Y: 3},
		{ID: "wp-4", X: 6, Y: 6},
		{ID: "wp-5", X: 3, Y: 6},
		{ID: "wp-6", X: 0, Y: 6},
		{ID: "wp-7", X: 0, Y: 3},
	})
	if err != nil || !geoRep.ThreeHalvesBoundVerified || math.Abs(geoRep.TwoOptCostKm-24.0) > 1e-6 {
		t.Fatalf("OptimizeWaypointTourChristofides failed: %+v, err=%v", geoRep, err)
	}

	// 2. Track 2: Nyström Kernel Low-Rank Spectral Approximation & KRR LOOCV (/api/nystrom/fit & search companion)
	n := 12
	X := make([][]float64, n)
	Y := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n-1)
		X[i] = []float64{x}
		Y[i] = math.Sin(2.0 * math.Pi * x)
	}
	nysBody, _ := json.Marshal(nystrom.KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        [][]float64{{0.25}, {0.75}},
		Kernel:       "rbf",
		LengthScale:  0.25,
		Lambda:       1e-3,
		NumLandmarks: 8,
	})
	resp2, err := http.Post(srv.URL+"/api/nystrom/fit", "application/json", bytes.NewReader(nysBody))
	if err != nil {
		t.Fatalf("POST /api/nystrom/fit: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/nystrom/fit, got %d", resp2.StatusCode)
	}
	var nysRes nystrom.KernelResult
	if err := json.NewDecoder(resp2.Body).Decode(&nysRes); err != nil {
		t.Fatalf("decode nystrom: %v", err)
	}
	if !nysRes.LeverageSumMatchesEffDim || !nysRes.LOOCVShortcutIdentityVerified || nysRes.RelativeFrobeniusError > 0.01 {
		t.Fatalf("unexpected Nyström KRR result: %+v", nysRes)
	}
	sRep, err := search.RerankDocumentsNystromKRR(X, Y, 0.25, 1e-3, 8)
	if err != nil || !sRep.LeverageSumMatchesEffDim || sRep.RelativeFrobeniusError > 0.01 {
		t.Fatalf("RerankDocumentsNystromKRR failed: %+v, err=%v", sRep, err)
	}

	// 3. Track 3: Explicit-State Kripke Structure CTL Model Checker (/api/kripke/check & workflow companion)
	kripkeBody, _ := json.Marshal(kripke.ModelCheckRequest{
		States: []kripke.State{
			{ID: "n1_n2", Initial: true, Labels: []string{"idle1", "idle2", "fair_sched"}},
			{ID: "t1_n2", Labels: []string{"try1", "idle2", "fair_sched"}},
			{ID: "n1_t2", Labels: []string{"idle1", "try2", "fair_sched"}},
			{ID: "c1_n2", Labels: []string{"crit1", "idle2", "fair_sched"}},
			{ID: "n1_c2", Labels: []string{"idle1", "crit2", "fair_sched"}},
			{ID: "c1_t2", Labels: []string{"crit1", "try2", "fair_sched"}},
			{ID: "t1_c2", Labels: []string{"try1", "crit2", "fair_sched"}},
		},
		Transitions: []kripke.Transition{
			{From: "n1_n2", To: "t1_n2"},
			{From: "n1_n2", To: "n1_t2"},
			{From: "t1_n2", To: "c1_n2"},
			{From: "t1_n2", To: "c1_t2"},
			{From: "n1_t2", To: "n1_c2"},
			{From: "n1_t2", To: "t1_c2"},
			{From: "c1_n2", To: "n1_n2"},
			{From: "n1_c2", To: "n1_n2"},
			{From: "c1_t2", To: "n1_t2"},
			{From: "t1_c2", To: "t1_n2"},
		},
		FairnessAtoms: []string{"fair_sched"},
		Properties: []kripke.NamedProperty{
			{
				Name: "mutual_exclusion_AG_not_both_crit",
				Formula: kripke.CTLFormula{
					Op: "AG",
					Left: &kripke.CTLFormula{
						Op: "NOT",
						Left: &kripke.CTLFormula{
							Op:    "AND",
							Left:  &kripke.CTLFormula{Op: "atom", Atom: "crit1"},
							Right: &kripke.CTLFormula{Op: "atom", Atom: "crit2"},
						},
					},
				},
			},
			{
				Name: "starvation_freedom_AG_try1_implies_AF_crit1",
				Formula: kripke.CTLFormula{
					Op: "AG",
					Left: &kripke.CTLFormula{
						Op:    "IMPLIES",
						Left:  &kripke.CTLFormula{Op: "atom", Atom: "try1"},
						Right: &kripke.CTLFormula{Op: "AF", Left: &kripke.CTLFormula{Op: "atom", Atom: "crit1"}},
					},
				},
			},
		},
	})
	resp3, err := http.Post(srv.URL+"/api/kripke/check", "application/json", bytes.NewReader(kripkeBody))
	if err != nil {
		t.Fatalf("POST /api/kripke/check: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/kripke/check, got %d", resp3.StatusCode)
	}
	var krRes kripke.ModelCheckResult
	if err := json.NewDecoder(resp3.Body).Decode(&krRes); err != nil {
		t.Fatalf("decode kripke: %v", err)
	}
	if !krRes.AllPropertiesHold || !krRes.AllDualitiesVerified || !krRes.TotalTransitionRelation {
		t.Fatalf("unexpected Kripke CTL result: %+v", krRes)
	}
	wfRep, err := workflow.VerifyWorkflowKripkeCTL(
		[]workflow.WorkflowKripkeState{
			{ID: "init", Initial: true, Labels: []string{"pending"}},
			{ID: "validating", Labels: []string{"pending"}},
			{ID: "committed", Labels: []string{"committed", "done"}},
			{ID: "aborted", Labels: []string{"hazard", "done"}},
		},
		[][2]string{
			{"init", "validating"},
			{"validating", "committed"},
			{"validating", "aborted"},
			{"committed", "committed"},
			{"aborted", "aborted"},
		},
		"hazard", "committed", "pending", "done",
	)
	if err != nil || !wfRep.SafetyAGNotHazardAndCommit || !wfRep.LivenessAGPendingImpliesAFDone || !wfRep.DeMorganDualitiesVerified {
		t.Fatalf("VerifyWorkflowKripkeCTL failed: %+v, err=%v", wfRep, err)
	}

	// 4. Track 4: 2D Boundary Element Method (BEM) Green's Function Laplace Solver (/api/bem/solve & spatial companion)
	bemBody, _ := json.Marshal(bem.BEMRequest{
		CirclePanels:       40,
		Radius:             1.0,
		VerifyManufactured: true,
	})
	resp4, err := http.Post(srv.URL+"/api/bem/solve", "application/json", bytes.NewReader(bemBody))
	if err != nil {
		t.Fatalf("POST /api/bem/solve: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/bem/solve, got %d", resp4.StatusCode)
	}
	var bemRes bem.BEMResult
	if err := json.NewDecoder(resp4.Body).Decode(&bemRes); err != nil {
		t.Fatalf("decode bem: %v", err)
	}
	if !bemRes.GaussFluxConserved || bemRes.InteriorL2Error > 0.01 || bemRes.RowSumDoubleLayerMaxErr > 1e-12 {
		t.Fatalf("unexpected BEM result: %+v", bemRes)
	}
	spRep, err := spatial.SolveSpatialLaplaceBEM2D(36, 1.0)
	if err != nil || !spRep.GaussFluxConserved || spRep.InteriorL2Error > 0.01 {
		t.Fatalf("SolveSpatialLaplaceBEM2D failed: %+v, err=%v", spRep, err)
	}

	// Verify status endpoints
	for _, ep := range []string{
		"/_rawgo/christofides/status",
		"/_rawgo/nystrom/status",
		"/_rawgo/kripke/status",
		"/_rawgo/bem/status",
	} {
		stResp, err := http.Get(srv.URL + ep)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		_ = stResp.Body.Close()
		if stResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from %s, got %d", ep, stResp.StatusCode)
		}
	}
}
