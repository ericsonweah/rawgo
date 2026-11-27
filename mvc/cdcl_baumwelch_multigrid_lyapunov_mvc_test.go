package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/baumwelch"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/lyapunov"
	"github.com/ericsonweah/rawgo/primitives/multigrid"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

func TestMVCCDCLSATBaumWelchHMMMultigridVCycleAndLyapunovH2EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-192-Primitives-E2E")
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

	if app.CDCL == nil || app.BaumWelch == nil || app.Multigrid == nil || app.Lyapunov == nil {
		t.Fatalf("expected CDCL, BaumWelch, Multigrid, and Lyapunov managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 192 {
		t.Fatalf("expected >= 192 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Conflict-Driven Clause Learning SAT (/api/cdcl/solve & policy companion)
	cdclBody, _ := json.Marshal(cdcl.SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-1, -3, 4},
			{-2, 3},
			{-3, -4},
			{2, 4},
		},
	})
	resp1, err := http.Post(srv.URL+"/api/cdcl/solve", "application/json", bytes.NewReader(cdclBody))
	if err != nil {
		t.Fatalf("POST /api/cdcl/solve: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/cdcl/solve, got %d", resp1.StatusCode)
	}
	var cdclRes cdcl.SATResult
	if err := json.NewDecoder(resp1.Body).Decode(&cdclRes); err != nil {
		t.Fatalf("decode cdcl: %v", err)
	}
	if !cdclRes.Satisfiable || !cdclRes.CertificateVerified {
		t.Fatalf("unexpected CDCL result: %+v", cdclRes)
	}
	polRep, err := policy.VerifyPolicyGuardConsistencyCDCL(4, [][]int{
		{1, 2}, {-1, 3}, {-1, -3, 4}, {-2, 3}, {-3, -4}, {2, 4},
	})
	if err != nil || !polRep.Consistent || !polRep.CertificateVerified {
		t.Fatalf("VerifyPolicyGuardConsistencyCDCL failed: %+v, err=%v", polRep, err)
	}

	// 2. Track 2: Baum-Welch Forward-Backward EM HMM & Viterbi (/api/baumwelch/train & telemetry companion)
	bwBody, _ := json.Marshal(baumwelch.HMMRequest{
		NumStates:  2,
		NumSymbols: 2,
		Observations: []int{
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		},
		MaxIterations: 30,
	})
	resp2, err := http.Post(srv.URL+"/api/baumwelch/train", "application/json", bytes.NewReader(bwBody))
	if err != nil {
		t.Fatalf("POST /api/baumwelch/train: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/baumwelch/train, got %d", resp2.StatusCode)
	}
	var bwRes baumwelch.HMMResult
	if err := json.NewDecoder(resp2.Body).Decode(&bwRes); err != nil {
		t.Fatalf("decode baumwelch: %v", err)
	}
	if !bwRes.MonotonicAscentVerified || !bwRes.StochasticMatricesVerified || bwRes.LogLikelihoodImprovement <= 0 {
		t.Fatalf("unexpected Baum-Welch result: %+v", bwRes)
	}
	telRep, err := telemetry.LearnTelemetryRegimeHMMBaumWelch(2, 2, []int{
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
	}, 25)
	if err != nil || !telRep.MonotonicAscentVerified || telRep.LogLikelihoodImprovement <= 0 {
		t.Fatalf("LearnTelemetryRegimeHMMBaumWelch failed: %+v, err=%v", telRep, err)
	}

	// 3. Track 3: 2D Geometric Multigrid V-Cycle (/api/multigrid/solve & tensor companion)
	mgBody, _ := json.Marshal(multigrid.MultigridRequest{
		Levels:     5,
		CycleType:  "V",
		MaxCycles:  10,
		PreSmooth:  2,
		PostSmooth: 2,
		ModeX:      1,
		ModeY:      1,
	})
	resp3, err := http.Post(srv.URL+"/api/multigrid/solve", "application/json", bytes.NewReader(mgBody))
	if err != nil {
		t.Fatalf("POST /api/multigrid/solve: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/multigrid/solve, got %d", resp3.StatusCode)
	}
	var mgRes multigrid.MultigridResult
	if err := json.NewDecoder(resp3.Body).Decode(&mgRes); err != nil {
		t.Fatalf("decode multigrid: %v", err)
	}
	if mgRes.AverageConvergenceFactor >= 0.18 || mgRes.ManufacturedL2Error > 0.002 || mgRes.CenterValue < 0.99 {
		t.Fatalf("unexpected Multigrid result: %+v", mgRes)
	}
	tenRep, err := tensor.SolveTensorPoissonMultigridVCycle(5, 8)
	if err != nil || tenRep.AverageConvergenceFactor >= 0.18 || tenRep.ManufacturedL2Error > 0.002 {
		t.Fatalf("SolveTensorPoissonMultigridVCycle failed: %+v, err=%v", tenRep, err)
	}

	// 4. Track 4: Continuous/Discrete Lyapunov & H2 Gramians (/api/lyapunov/solve & control companion)
	lyapBody, _ := json.Marshal(lyapunov.LyapunovRequest{
		Mode: "continuous",
		A: [][]float64{
			{0, 1},
			{-2, -3},
		},
		B: [][]float64{
			{0},
			{1},
		},
		C: [][]float64{
			{1, 0},
		},
	})
	resp4, err := http.Post(srv.URL+"/api/lyapunov/solve", "application/json", bytes.NewReader(lyapBody))
	if err != nil {
		t.Fatalf("POST /api/lyapunov/solve: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/lyapunov/solve, got %d", resp4.StatusCode)
	}
	var lyapRes lyapunov.LyapunovResult
	if err := json.NewDecoder(resp4.Body).Decode(&lyapRes); err != nil {
		t.Fatalf("decode lyapunov: %v", err)
	}
	if !lyapRes.AsymptoticallyStable || !lyapRes.PositiveDefinite || !lyapRes.H2DualGramianIdentityValid || lyapRes.H2NormFromControllability <= 0 {
		t.Fatalf("unexpected Lyapunov result: %+v", lyapRes)
	}
	ctrlRep, err := control.CertifyContinuousLyapunovStability([][]float64{
		{0, 1},
		{-2, -3},
	})
	if err != nil || !ctrlRep.HurwitzStable || !ctrlRep.PositiveDefinite {
		t.Fatalf("CertifyContinuousLyapunovStability failed: %+v, err=%v", ctrlRep, err)
	}

	// Verify all 4 status endpoints return HTTP 200
	for _, ep := range []string{
		"/_rawgo/cdcl/status",
		"/_rawgo/baumwelch/status",
		"/_rawgo/multigrid/status",
		"/_rawgo/lyapunov/status",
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
