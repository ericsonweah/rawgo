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

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/fca"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/tucker"
)

func TestMVCFCALatticeEVTPeaksOverThresholdTuckerHOSVDAndTimedAutoDBMEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-164-Primitives-E2E")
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

	if app.FCA == nil || app.EVT == nil || app.Tucker == nil || app.TimedAuto == nil {
		t.Fatalf("expected FCA, EVT, Tucker, and TimedAuto managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Formal Concept Analysis (Ganter's Next-Closure & Attribute Implications)
	fcaBody, _ := json.Marshal(map[string]any{
		"context": fca.FormalContext{
			Objects:    []string{"svc-api", "svc-worker", "svc-db", "svc-admin"},
			Attributes: []string{"tls", "jwt", "audit", "root"},
			Incidence: [][]bool{
				{true, true, false, false},
				{true, false, false, false},
				{true, false, true, false},
				{true, true, true, true},
			},
		},
		"initial_attrs": []string{"root"},
	})
	resp1, err := http.Post(srv.URL+"/api/fca/lattice", "application/json", bytes.NewReader(fcaBody))
	if err != nil {
		t.Fatalf("POST /api/fca/lattice: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/fca/lattice, got %d", resp1.StatusCode)
	}
	var fcaRes struct {
		Lattice     fca.ConceptLattice `json:"lattice"`
		ClosedAttrs []string           `json:"closed_attrs"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&fcaRes); err != nil {
		t.Fatalf("decode fca response: %v", err)
	}
	if len(fcaRes.Lattice.Concepts) < 4 || len(fcaRes.ClosedAttrs) != 4 {
		t.Fatalf("unexpected FCA response: %+v", fcaRes)
	}

	// 2. Track 2: Extreme Value Theory (Peaks-Over-Threshold GPD & Hill Estimator)
	samples := make([]float64, 200)
	for i := 0; i < 160; i++ {
		samples[i] = float64(i) * 0.5
	}
	for i := 0; i < 40; i++ {
		p := (float64(i) + 0.5) / 40.0
		samples[160+i] = 80.0 + (10.0/0.25)*(math.Pow(1.0-p, -0.25)-1.0)
	}
	evtBody, _ := json.Marshal(map[string]any{
		"samples":          samples,
		"threshold":        80.0,
		"confidence_level": 0.99,
		"hill_k":           25,
	})
	resp2, err := http.Post(srv.URL+"/api/evt/pot", "application/json", bytes.NewReader(evtBody))
	if err != nil {
		t.Fatalf("POST /api/evt/pot: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/evt/pot, got %d", resp2.StatusCode)
	}
	var evtRes struct {
		GPD  evt.GPDModel   `json:"gpd"`
		Hill evt.HillResult `json:"hill"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&evtRes); err != nil {
		t.Fatalf("decode evt response: %v", err)
	}
	if evtRes.GPD.ExpectedShortfall <= evtRes.GPD.VaR || evtRes.Hill.ParetoAlpha <= 0 {
		t.Fatalf("unexpected EVT response: %+v", evtRes)
	}

	// 3. Track 3: Tucker HOSVD & CP-ALS Tensor Decomposition
	a := []float64{1.0, 2.0, 3.0}
	b := []float64{0.5, 1.5, 2.5}
	c := []float64{2.0, -1.0, 4.0}
	T := make([][][]float64, 3)
	for i := 0; i < 3; i++ {
		T[i] = make([][]float64, 3)
		for j := 0; j < 3; j++ {
			T[i][j] = make([]float64, 3)
			for k := 0; k < 3; k++ {
				T[i][j][k] = a[i] * b[j] * c[k]
			}
		}
	}
	tuckBody, _ := json.Marshal(map[string]any{
		"tensor":  T,
		"ranks":   [3]int{1, 1, 1},
		"cp_rank": 1,
	})
	resp3, err := http.Post(srv.URL+"/api/tucker/decompose", "application/json", bytes.NewReader(tuckBody))
	if err != nil {
		t.Fatalf("POST /api/tucker/decompose: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/tucker/decompose, got %d", resp3.StatusCode)
	}
	var tuckRes struct {
		HOSVD tucker.HOSVDResult `json:"hosvd"`
		CPALS tucker.CPALSResult `json:"cp_als"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&tuckRes); err != nil {
		t.Fatalf("decode tucker response: %v", err)
	}
	if tuckRes.HOSVD.RelativeError > 1e-9 || tuckRes.CPALS.RelativeError > 1e-7 {
		t.Fatalf("unexpected tucker response: %+v", tuckRes)
	}

	// 4. Track 4: Alur-Dill Timed Automata DBM Clock-Zone Reachability
	taBody, _ := json.Marshal(map[string]any{
		"automaton": timedauto.TimedAutomaton{
			Clocks: []string{"x", "y"},
			Locations: []timedauto.Location{
				{Name: "idle"},
				{Name: "waiting", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 5}}},
				{Name: "committed"},
			},
			InitialLocation: "idle",
			Edges: []timedauto.Edge{
				{Source: "idle", Target: "waiting", Action: "send_req", Resets: []string{"x", "y"}},
				{
					Source: "waiting",
					Target: "committed",
					Action: "recv_ack",
					Guards: []timedauto.ClockConstraint{
						{Clock: "x", Op: ">=", Bound: 2},
						{Clock: "y", Op: "<=", Bound: 5},
					},
				},
			},
		},
		"target_location": "committed",
	})
	resp4, err := http.Post(srv.URL+"/api/timedauto/verify", "application/json", bytes.NewReader(taBody))
	if err != nil {
		t.Fatalf("POST /api/timedauto/verify: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/timedauto/verify, got %d", resp4.StatusCode)
	}
	var taRes timedauto.ReachabilityResult
	if err := json.NewDecoder(resp4.Body).Decode(&taRes); err != nil {
		t.Fatalf("decode timedauto response: %v", err)
	}
	if !taRes.TargetReachable || len(taRes.WitnessActions) != 2 {
		t.Fatalf("unexpected timedauto response: %+v", taRes)
	}
}
