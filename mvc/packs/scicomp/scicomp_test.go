package scicomp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func TestSciCompPackNUTSAdjointLyapunovGPAndCPUBudget(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "SciCompPackApp")
	cfg.Set("APP_SECRET", "scicomp-pack-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())

	sp := scicomp.New()
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{sp},
	})
	if err != nil {
		t.Fatalf("core.New with scicomp pack: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	postJSON := func(path string, body []byte) (*http.Response, error) {
		req, rErr := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
		if rErr != nil {
			return nil, rErr
		}
		req.Header.Set("Content-Type", "application/json")
		requesttest.AddCSRF(t, app.CSRF, req)
		return http.DefaultClient.Do(req)
	}

	// 1. Bayesian linear regression posterior via pure-Go NUTS: y = 2.0*x0 - 1.5*x1
	X := [][]float64{
		{1.0, 0.0}, {0.0, 1.0}, {1.0, 1.0}, {2.0, -1.0},
		{-1.0, 2.0}, {1.5, 0.5}, {-0.5, -1.5}, {2.0, 1.0},
	}
	y := make([]float64, len(X))
	for i, r := range X {
		y[i] = 2.0*r[0] - 1.5*r[1]
	}
	nutsBody, _ := json.Marshal(scicomp.BayesianLinearNUTSRequest{
		DesignMatrix:    X,
		ObservedY:       y,
		NoiseSD:         0.25,
		PriorSD:         5.0,
		NumWarmup:       180,
		NumSamples:      220,
		NumChains:       3,
		AdaptMassMatrix: true,
		Seed:            2026,
	})
	resp, err := postJSON("/api/scicomp/nuts", nutsBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/nuts: %v", err)
	}
	var nutsOut struct {
		ConvergedSplitRHat bool      `json:"converged_split_rhat"`
		PosteriorMean      []float64 `json:"posterior_mean"`
		SplitRHat          []float64 `json:"split_rhat"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&nutsOut)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !nutsOut.ConvergedSplitRHat {
		t.Fatalf("unexpected NUTS HTTP response: status=%d rhat=%v", resp.StatusCode, nutsOut.SplitRHat)
	}
	if nutsOut.PosteriorMean[0] < 1.7 || nutsOut.PosteriorMean[0] > 2.3 || nutsOut.PosteriorMean[1] > -1.2 || nutsOut.PosteriorMean[1] < -1.8 {
		t.Fatalf("NUTS posterior mean mismatch: got %v, want ~[2.0, -1.5]", nutsOut.PosteriorMean)
	}

	// 2. Checkpointed Pontryagin ODE Adjoint on Lotka-Volterra
	adjBody, _ := json.Marshal(scicomp.LotkaVolterraAdjointRequest{
		InitialState: []float64{1.6, 1.1},
		Theta:        []float64{1.1, 0.4, 0.3, 0.8},
		Horizon:      3.0,
		Steps:        225,
		TargetFinal:  []float64{1.3, 0.9},
	})
	adjResp, err := postJSON("/api/scicomp/adjoint", adjBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/adjoint: %v", err)
	}
	var adjOut struct {
		CheckpointsStored int       `json:"checkpoints_stored"`
		GradTheta         []float64 `json:"grad_theta"`
	}
	_ = json.NewDecoder(adjResp.Body).Decode(&adjOut)
	adjResp.Body.Close()
	// sqrt(225) == 15 checkpoints!
	if adjResp.StatusCode != http.StatusOK || adjOut.CheckpointsStored != 15 || len(adjOut.GradTheta) != 4 {
		t.Fatalf("unexpected adjoint HTTP response: status=%d checkpoints=%d grad=%v", adjResp.StatusCode, adjOut.CheckpointsStored, adjOut.GradTheta)
	}

	// 3. Symplectic Benettin Lyapunov spectrum on chaotic Hénon-Heiles
	hq0, hp0 := symplectic.BuildChaoticHenonHeilesBenchmark()
	lyapBody, _ := json.Marshal(symplectic.LyapunovRequest{
		System:      "henon_heiles",
		Method:      "yoshida4",
		Q0:          hq0,
		P0:          hp0,
		StepSize:    0.025,
		Steps:       16000,
		WarmupSteps: 1500,
		ReorthEvery: 10,
	})
	lyapResp, err := postJSON("/api/scicomp/lyapunov", lyapBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/lyapunov: %v", err)
	}
	var lyapOut symplectic.LyapunovSpectrumResult
	_ = json.NewDecoder(lyapResp.Body).Decode(&lyapOut)
	lyapResp.Body.Close()
	if lyapResp.StatusCode != http.StatusOK || !lyapOut.IsChaotic || !lyapOut.LiouvilleZeroSumVerified {
		t.Fatalf("unexpected Lyapunov HTTP response: status=%d out=%+v", lyapResp.StatusCode, lyapOut)
	}

	// 4. Differentiable GP Marginal Likelihood + HyperDual curvature
	gpBody, _ := json.Marshal(scicomp.GPMarginalGradRequest{
		FactorShape: []int{3, 2},
		FactorData:  []float64{1.0, -0.3, 0.4, 0.8, -0.5, 0.6},
		ObservedY:   []float64{0.7, -0.9, 0.4},
		Jitter:      0.4,
	})
	gpResp, err := postJSON("/api/scicomp/gp-grad", gpBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/gp-grad: %v", err)
	}
	var gpOut scicomp.GPMarginalGradResult
	_ = json.NewDecoder(gpResp.Body).Decode(&gpOut)
	gpResp.Body.Close()
	if gpResp.StatusCode != http.StatusOK || len(gpOut.GradFactor) != 6 || len(gpOut.HyperDualCurvature2D) != 2 {
		t.Fatalf("unexpected GP grad response: status=%d out=%+v", gpResp.StatusCode, gpOut)
	}

	// 4b. Information Geometry SPD Riemannian Geodesic + Amari Generalized Pythagorean + Natural Gradient
	igBody, _ := json.Marshal(scicomp.InfoGeoDiagnosticsRequest{NaturalFitSteps: 30})
	igResp, err := postJSON("/api/scicomp/infogeo", igBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/infogeo: %v", err)
	}
	var igOut scicomp.InfoGeoDiagnosticsResult
	_ = json.NewDecoder(igResp.Body).Decode(&igOut)
	igResp.Body.Close()
	if igResp.StatusCode != http.StatusOK ||
		!igOut.SPDMidpointVerified ||
		!igOut.AmariPythagorean.PythagoreanTheoremHolds ||
		!igOut.NaturalVsEuclideanGaussian.CoordinateInvarianceVerified ||
		!igOut.NaturalVsEuclideanGaussian.NaturalStrictlyFasterVerified {
		t.Fatalf("unexpected InfoGeo response: status=%d out=%+v", igResp.StatusCode, igOut)
	}

	// 4c. Simplicial DEC Hodge-Helmholtz cohomology + 1D Lasry-Lions MFG + Lyons-Chen Signatures
	decBody, _ := json.Marshal(scicomp.DECHodgeAndMFGRequest{AnnulusRadial: 3, AnnulusAngular: 10, MFGGridNx: 24, MFGStepsNt: 20})
	decResp, err := postJSON("/api/scicomp/dec-hodge-mfg", decBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/dec-hodge-mfg: %v", err)
	}
	var decOut scicomp.DECHodgeAndMFGResult
	_ = json.NewDecoder(decResp.Body).Decode(&decOut)
	decResp.Body.Close()
	if decResp.StatusCode != http.StatusOK || !decOut.AllCertified || decOut.AnnulusBetti1 != 1 {
		t.Fatalf("unexpected DEC Hodge + MFG response: status=%d out=%+v", decResp.StatusCode, decOut)
	}

	// 4d. Cellular Sheaf Cohomology + JKO Wasserstein-2 Gradient Flow + Koopman EDMD
	sjkBody, _ := json.Marshal(scicomp.SheafJKOKoopmanRequest{SheafCycleNodes: 6, JKOSupportGrid: 15, JKOSteps: 12, KoopmanHorizonSteps: 25})
	sjkResp, err := postJSON("/api/scicomp/sheaf-jko-koopman", sjkBody)
	if err != nil {
		t.Fatalf("POST /api/scicomp/sheaf-jko-koopman: %v", err)
	}
	var sjkOut scicomp.SheafJKOKoopmanResult
	_ = json.NewDecoder(sjkResp.Body).Decode(&sjkOut)
	sjkResp.Body.Close()
	if sjkResp.StatusCode != http.StatusOK || !sjkOut.AllCertified ||
		sjkOut.TwistedCycleCohomology.DimH1 != 1 || sjkOut.KoopmanMaxPredictionErr > 1e-10 {
		t.Fatalf("unexpected Sheaf + JKO + Koopman response: status=%d out=%+v", sjkResp.StatusCode, sjkOut)
	}

	// 5. Verify CPUExecutionBudget fail-fast admission shedding (MaxConcurrent=1, MaxQueued=-1)
	tightPack := scicomp.New(scicomp.Options{
		CPUConfig: &unified.CPUExecutionConfig{
			MaxConcurrent: 1,
			MaxQueued:     -1,
			QueueTimeout:  -1,
		},
	})
	holdStarted := make(chan struct{})
	releaseHold := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = tightPack.CPUBudget.Execute(context.Background(), func(_ context.Context) error {
			close(holdStarted)
			<-releaseHold
			return nil
		})
	}()
	<-holdStarted
	_, overloadErr := tightPack.RunSymplecticLyapunov(context.Background(), symplectic.LyapunovRequest{
		System: "harmonic", Q0: []float64{1}, P0: []float64{0}, StepSize: 0.01, Steps: 10,
	})
	close(releaseHold)
	wg.Wait()
	if overloadErr == nil {
		t.Fatal("expected ErrCPUExecutionOverloaded when CPU slot saturated with queuing disabled")
	}

	// 6. Verify 3D DEC hollow cavity shell (beta_2 == 1) + Lyons RDE pure Levy area + fBM & Rough Bergomi over HTTP
	dec3DResp, err := postJSON("/api/scicomp/dec3d-rde", []byte(`{"shell_subdivisions":3,"hurst":0.14}`))
	if err != nil {
		t.Fatalf("POST /api/scicomp/dec3d-rde: %v", err)
	}
	var dec3DRes scicomp.DEC3DRoughSDEResult
	if err := json.NewDecoder(dec3DResp.Body).Decode(&dec3DRes); err != nil {
		dec3DResp.Body.Close()
		t.Fatalf("decode DEC3DRoughSDEResult: %v", err)
	}
	dec3DResp.Body.Close()
	if dec3DResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/scicomp/dec3d-rde status = %d", dec3DResp.StatusCode)
	}
	if !dec3DRes.AllCertified || dec3DRes.Betti2 != 1 || !dec3DRes.Hodge2FormCertified ||
		!dec3DRes.RDEPureLevyArea.Certified || dec3DRes.RoughBergomi.ATMSkew >= 0 {
		t.Fatalf("unexpected DEC3D + RDE + Rough Bergomi result: %+v", dec3DRes)
	}
}
