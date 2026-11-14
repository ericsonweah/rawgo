package sim

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnitsAndDimensionalValidation(t *testing.T) {
	requiredSymbols := []string{
		"m", "km", "cm", "mm",
		"s", "ms", "min", "h",
		"kg", "g", "A", "K", "degC", "mol", "cd",
		"Hz", "N", "Pa", "kPa", "MPa",
		"J", "kJ", "W", "kW",
		"C", "V", "Ohm", "rad", "1",
	}
	for _, sym := range requiredSymbols {
		u, err := ParseUnit(sym)
		if err != nil {
			t.Fatalf("ParseUnit(%q) failed: %v", sym, err)
		}
		if u.ScaleToSI <= 0 {
			t.Fatalf("ParseUnit(%q) invalid ScaleToSI=%v", sym, u.ScaleToSI)
		}
	}

	// Verify compound derived SI identities
	compoundChecks := []struct {
		expr    string
		refUnit string
		scale   float64
	}{
		{"kg*m/s^2", "N", 1.0},
		{"N/m^2", "Pa", 1.0},
		{"N*m", "J", 1.0},
		{"J/s", "W", 1.0},
		{"A*s", "C", 1.0},
		{"W/A", "V", 1.0},
		{"V/A", "Ohm", 1.0},
		{"km/h", "m/s", 1000.0 / 3600.0},
		{"kJ/(kg*K)", "m^2/(s^2*K)", 1000.0},
	}
	for _, tc := range compoundChecks {
		u1, err := ParseUnit(tc.expr)
		if err != nil {
			t.Fatalf("ParseUnit(%q): %v", tc.expr, err)
		}
		u2, err := ParseUnit(tc.refUnit)
		if err != nil {
			t.Fatalf("ParseUnit(%q): %v", tc.refUnit, err)
		}
		if u1.Dim != u2.Dim {
			t.Fatalf("%q dim=%v != %q dim=%v", tc.expr, u1.Dim, tc.refUnit, u2.Dim)
		}
		if math.Abs(u1.ScaleToSI-tc.scale) > 1e-12 {
			t.Fatalf("%q scale=%v, want %v", tc.expr, u1.ScaleToSI, tc.scale)
		}
	}

	// ConvertQuantity including affine degC <-> K
	k0, err := ConvertQuantity(0.0, "degC", "K")
	if err != nil || math.Abs(k0-273.15) > 1e-12 {
		t.Fatalf("0 degC -> K got (%v, %v), want 273.15", k0, err)
	}
	c100, err := ConvertQuantity(373.15, "K", "degC")
	if err != nil || math.Abs(c100-100.0) > 1e-12 {
		t.Fatalf("373.15 K -> degC got (%v, %v), want 100.0", c100, err)
	}
	kpaVal, err := ConvertQuantity(2.5, "MPa", "kPa")
	if err != nil || math.Abs(kpaVal-2500.0) > 1e-12 {
		t.Fatalf("2.5 MPa -> kPa got (%v, %v), want 2500", kpaVal, err)
	}

	// Reject affine degC in compound expression
	if _, err := ParseUnit("J/(kg*degC)"); !errors.Is(err, ErrNonAffineCompoundUnit) {
		t.Fatalf("expected ErrNonAffineCompoundUnit, got %v", err)
	}

	// Reject dimension mismatch in ConvertQuantity and ValidateParameterUnits
	if _, err := ConvertQuantity(10.0, "Pa", "N"); !errors.Is(err, ErrDimensionMismatch) {
		t.Fatalf("expected ErrDimensionMismatch converting Pa to N, got %v", err)
	}

	expected := map[string]Dimension{
		"pressure":    {M: 1, L: -1, T: -2},
		"temperature": {Theta: 1},
		"diffusivity": {L: 2, T: -1},
	}
	validParams := map[string]ParameterQuantity{
		"pressure":    {Value: 101.325, Unit: "kPa"},
		"temperature": {Value: 25.0, Unit: "degC"},
		"diffusivity": {Value: 1.2, Unit: "cm^2/s"},
	}
	if err := ValidateParameterUnits(validParams, expected); err != nil {
		t.Fatalf("ValidateParameterUnits valid failed: %v", err)
	}

	badParams := map[string]ParameterQuantity{
		"pressure":    {Value: 101.325, Unit: "kJ"}, // wrong dimension (Energy instead of Pressure)
		"temperature": {Value: 25.0, Unit: "degC"},
		"diffusivity": {Value: 1.2, Unit: "cm^2/s"},
	}
	if err := ValidateParameterUnits(badParams, expected); !errors.Is(err, ErrDimensionMismatch) {
		t.Fatalf("expected ErrDimensionMismatch on bad parameter unit, got %v", err)
	}
}

func TestAdvectionDiffusion1DBoundaryStabilityAndConservation(t *testing.T) {
	n := 101
	L := 1.0
	dx := L / float64(n-1)

	// 1. Periodic advection-diffusion: analytical mode u(x,0) = 1 + 0.5*sin(2*pi*x)
	uPeriodic := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) * dx
		uPeriodic[i] = 1.0 + 0.5*math.Sin(2.0*math.Pi*x)
	}
	var progressCalls atomic.Int64
	resPer, err := SimulateAdvectionDiffusion1D(context.Background(), AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         0.4,
		Diffusivity:      0.01,
		DT:               0.002, // CFL = 0.08, Fo = 0.20 => CFL + 2*Fo = 0.48 <= 1
		Steps:            100,
		InitialCondition: uPeriodic,
		LeftBoundary:     BoundarySpec{Type: BoundaryPeriodic},
		RightBoundary:    BoundarySpec{Type: BoundaryPeriodic},
	}, func(completed, total int) {
		progressCalls.Add(1)
	})
	if err != nil {
		t.Fatalf("SimulateAdvectionDiffusion1D periodic failed: %v", err)
	}
	if progressCalls.Load() != 100 {
		t.Fatalf("expected 100 progress callbacks, got %d", progressCalls.Load())
	}
	if resPer.AbsMassDefect > 1e-13 {
		t.Fatalf("periodic mass conservation defect=%e > 1e-13", resPer.AbsMassDefect)
	}
	if !resPer.EnergyNonIncreasing {
		t.Fatalf("expected discrete L2 energy non-increasing: init=%v final=%v", resPer.InitialEnergyL2, resPer.FinalEnergyL2)
	}
	if resPer.Manifest.SolverVersion != SolverVersion {
		t.Fatalf("expected SolverVersion %q, got %q", SolverVersion, resPer.Manifest.SolverVersion)
	}

	// 2. Zero-flux Neumann pure diffusion: u(x,0) = cos(pi*x), du/dx = 0 at x=0 and x=1
	uNeumann := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) * dx
		uNeumann[i] = 2.0 + math.Cos(math.Pi*x)
	}
	resNeu, err := SimulateAdvectionDiffusion1D(context.Background(), AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         0.0,
		Diffusivity:      0.02,
		DT:               0.001, // Fo = 0.2
		Steps:            200,
		InitialCondition: uNeumann,
		LeftBoundary:     BoundarySpec{Type: BoundaryNeumann, Value: 0.0},
		RightBoundary:    BoundarySpec{Type: BoundaryNeumann, Value: 0.0},
	}, nil)
	if err != nil {
		t.Fatalf("SimulateAdvectionDiffusion1D Neumann failed: %v", err)
	}
	if resNeu.AbsMassDefect > 1e-12 {
		t.Fatalf("zero-flux Neumann mass defect=%e > 1e-12", resNeu.AbsMassDefect)
	}
	// Analytical check: 2 + exp(-nu*pi^2*t)*cos(pi*x) at t = 0.2
	tEnd := 0.2
	decay := math.Exp(-0.02 * math.Pi * math.Pi * tEnd)
	maxAnalyticErr := 0.0
	for i := 0; i < n; i++ {
		x := float64(i) * dx
		exact := 2.0 + decay*math.Cos(math.Pi*x)
		if d := math.Abs(resNeu.FinalField[i] - exact); d > maxAnalyticErr {
			maxAnalyticErr = d
		}
	}
	if maxAnalyticErr > 2e-4 {
		t.Fatalf("Neumann diffusion max analytical error=%e > 2e-4", maxAnalyticErr)
	}

	// 3. Dirichlet & Robin BCs valid run
	uRobin := make([]float64, n)
	for i := 0; i < n; i++ {
		x := float64(i) * dx
		uRobin[i] = 1.0 + x // u(0)=1, du/dx=1 => at x=1: u(1)=2, 1*u(1) + 1*du/dx(1) = 3
	}
	if _, err := SimulateAdvectionDiffusion1D(context.Background(), AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         0.1,
		Diffusivity:      0.01,
		DT:               0.001,
		Steps:            50,
		InitialCondition: uRobin,
		LeftBoundary:     BoundarySpec{Type: BoundaryDirichlet, Value: 1.0},
		RightBoundary:    BoundarySpec{Type: BoundaryRobin, Alpha: 1.0, Beta: 1.0, Value: 3.0},
	}, nil); err != nil {
		t.Fatalf("Dirichlet/Robin valid run failed: %v", err)
	}

	// 4. Reject IC/BC corner inconsistency
	_, err = ValidateAdvectionDiffusion1D(AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         0.1,
		Diffusivity:      0.01,
		DT:               0.001,
		Steps:            10,
		InitialCondition: uRobin, // u(0) == 1.0
		LeftBoundary:     BoundarySpec{Type: BoundaryDirichlet, Value: 5.0},
		RightBoundary:    BoundarySpec{Type: BoundaryDirichlet, Value: 2.0},
	})
	if !errors.Is(err, ErrInvalidBoundaryCondition) {
		t.Fatalf("expected ErrInvalidBoundaryCondition for Dirichlet corner mismatch, got %v", err)
	}

	// 5. Reject CFL / Fourier stability violation
	_, err = ValidateAdvectionDiffusion1D(AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         5.0,
		Diffusivity:      0.2,
		DT:               0.02, // CFL = 10, Fo = 40 >> 1
		Steps:            10,
		InitialCondition: uPeriodic,
		LeftBoundary:     BoundarySpec{Type: BoundaryPeriodic},
		RightBoundary:    BoundarySpec{Type: BoundaryPeriodic},
	})
	if !errors.Is(err, ErrUnstableDiscretization) {
		t.Fatalf("expected ErrUnstableDiscretization, got %v", err)
	}

	// 6. Cooperative context cancellation
	cancelCtx, cancel := context.WithCancel(context.Background())
	_, err = SimulateAdvectionDiffusion1D(cancelCtx, AdvectionDiffusion1DConfig{
		DomainLength:     L,
		NumPoints:        n,
		Velocity:         0.4,
		Diffusivity:      0.01,
		DT:               0.002,
		Steps:            1000,
		InitialCondition: uPeriodic,
		LeftBoundary:     BoundarySpec{Type: BoundaryPeriodic},
		RightBoundary:    BoundarySpec{Type: BoundaryPeriodic},
	}, func(completed, total int) {
		if completed == 5 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestModelRunManifestParameterSweepsAndParetoComparison(t *testing.T) {
	// 1. Deterministic LHS sweep with MaxWorkers semaphore enforcement
	const maxWorkers = 3
	const lhsSamples = 24
	var active atomic.Int32
	var peakActive atomic.Int32
	var progressCount atomic.Int32

	sweepCfg := SweepConfig{
		Mode: SweepLHS,
		Axes: []SweepAxis{
			{Name: "alpha", Min: 0.0, Max: 10.0},
			{Name: "beta", Min: -5.0, Max: 5.0},
		},
		LHSSamples: lhsSamples,
		Seed:       424242,
		MaxWorkers: maxWorkers,
		Progress: func(completed, total int) {
			progressCount.Add(1)
		},
	}

	modelFn := func(ctx context.Context, params []float64) ([]float64, error) {
		cur := active.Add(1)
		for {
			prev := peakActive.Load()
			if cur <= prev || peakActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(500 * time.Microsecond)
		active.Add(-1)

		a, b := params[0], params[1]
		// Objective 0 (minimize cost): (a - 2)^2 + b^2
		// Objective 1 (minimize risk): (a - 8)^2 + b^2
		return []float64{(a-2)*(a-2) + b*b, (a-8)*(a-8) + b*b}, nil
	}

	rep1, err := RunParameterSweep(context.Background(), sweepCfg, modelFn)
	if err != nil {
		t.Fatalf("RunParameterSweep LHS failed: %v", err)
	}
	if peakActive.Load() > maxWorkers {
		t.Fatalf("concurrency exceeded MaxWorkers=%d: peak=%d", maxWorkers, peakActive.Load())
	}
	if int(progressCount.Load()) != lhsSamples {
		t.Fatalf("expected %d progress callbacks, got %d", lhsSamples, progressCount.Load())
	}

	// Verify LHS stratification property: each of the 24 equal strata on each axis has exactly 1 sample!
	for d, ax := range sweepCfg.Axes {
		strata := make([]int, lhsSamples)
		for _, r := range rep1.Results {
			u := (r.Params[d] - ax.Min) / (ax.Max - ax.Min)
			bin := int(math.Floor(u * float64(lhsSamples)))
			if bin < 0 || bin >= lhsSamples {
				t.Fatalf("axis %d value %v out of [Min, Max]", d, r.Params[d])
			}
			strata[bin]++
		}
		for bin, cnt := range strata {
			if cnt != 1 {
				t.Fatalf("LHS stratification violated on axis %d bin %d: count=%d", d, bin, cnt)
			}
		}
	}

	// Re-run with different MaxWorkers and verify exact cryptographic reproducibility!
	sweepCfg2 := sweepCfg
	sweepCfg2.MaxWorkers = 1
	sweepCfg2.Progress = nil
	rep2, err := RunParameterSweep(context.Background(), sweepCfg2, func(ctx context.Context, params []float64) ([]float64, error) {
		a, b := params[0], params[1]
		return []float64{(a-2)*(a-2) + b*b, (a-8)*(a-8) + b*b}, nil
	})
	if err != nil {
		t.Fatalf("RunParameterSweep second run failed: %v", err)
	}
	if err := VerifyReproducibility(rep1.Manifest, rep2.Manifest); err != nil {
		t.Fatalf("VerifyReproducibility failed across different worker counts: %v", err)
	}

	// Tampered seed must fail VerifyReproducibility
	sweepCfgDiff := sweepCfg2
	sweepCfgDiff.Seed = 999999
	repDiff, err := RunParameterSweep(context.Background(), sweepCfgDiff, func(ctx context.Context, params []float64) ([]float64, error) {
		a, b := params[0], params[1]
		return []float64{(a-2)*(a-2) + b*b, (a-8)*(a-8) + b*b}, nil
	})
	if err != nil {
		t.Fatalf("RunParameterSweep diff seed failed: %v", err)
	}
	if err := VerifyReproducibility(rep1.Manifest, repDiff.Manifest); !errors.Is(err, ErrReproducibilityMismatch) {
		t.Fatalf("expected ErrReproducibilityMismatch on different seed, got %v", err)
	}

	// 2. Cartesian sweep + CompareScenarios Pareto frontier verification
	cartRep, err := RunParameterSweep(context.Background(), SweepConfig{
		Mode: SweepCartesian,
		Axes: []SweepAxis{
			{Name: "x", Min: 0.0, Max: 4.0, Levels: 5}, // 0, 1, 2, 3, 4
			{Name: "y", Min: 0.0, Max: 2.0, Levels: 3}, // 0, 1, 2
		},
		MaxWorkers: 4,
	}, func(ctx context.Context, p []float64) ([]float64, error) {
		x, y := p[0], p[1]
		// Minimize f1 = x + y^2 and minimize f2 = (4 - x) + y^2.
		// Pareto-optimal points strictly have y == 0 (indices where y == 0: 0, 3, 6, 9, 12)!
		return []float64{x + y*y, (4.0 - x) + y*y}, nil
	})
	if err != nil {
		t.Fatalf("Cartesian sweep failed: %v", err)
	}
	if len(cartRep.Results) != 15 {
		t.Fatalf("expected 15 Cartesian scenarios, got %d", len(cartRep.Results))
	}

	comp, err := CompareScenarios(cartRep.Results, 0, []bool{true, true})
	if err != nil {
		t.Fatalf("CompareScenarios failed: %v", err)
	}
	wantPareto := []int{0, 3, 6, 9, 12}
	if len(comp.ParetoFrontierIndices) != len(wantPareto) {
		t.Fatalf("Pareto frontier=%v, want %v", comp.ParetoFrontierIndices, wantPareto)
	}
	for i, idx := range wantPareto {
		if comp.ParetoFrontierIndices[i] != idx {
			t.Fatalf("Pareto[%d]=%d, want %d", i, comp.ParetoFrontierIndices[i], idx)
		}
	}
}

func TestSensitivityAndLevenbergMarquardtCalibration(t *testing.T) {
	// 1. Local sensitivity & dimensionless elasticity against analytical power-product y = [theta0^2 * theta1^3, exp(0.5*theta0) + theta1]
	theta0 := []float64{2.0, 3.0}
	sens, err := ComputeLocalSensitivity(theta0, 1e-6, func(th []float64) ([]float64, error) {
		return []float64{
			th[0] * th[0] * th[1] * th[1] * th[1],
			math.Exp(0.5*th[0]) + th[1],
		}, nil
	})
	if err != nil {
		t.Fatalf("ComputeLocalSensitivity failed: %v", err)
	}
	// For y0 = theta0^2 * theta1^3: elasticity wrt theta0 is exactly 2.0, wrt theta1 is exactly 3.0!
	if math.Abs(sens.Elasticity[0][0]-2.0) > 1e-8 || math.Abs(sens.Elasticity[0][1]-3.0) > 1e-8 {
		t.Fatalf("elasticity row 0 = %v, want [2.0, 3.0]", sens.Elasticity[0])
	}
	// dy1/dtheta0 = 0.5 * exp(1.0), dy1/dtheta1 = 1.0
	if math.Abs(sens.Jacobian[1][0]-0.5*math.E) > 1e-8 || math.Abs(sens.Jacobian[1][1]-1.0) > 1e-9 {
		t.Fatalf("jacobian row 1 = %v, want [%v, 1.0]", sens.Jacobian[1], 0.5*math.E)
	}

	// 2. Levenberg-Marquardt nonlinear parameter calibration with deterministic low-noise observations
	// Model: y(t) = A * (1 - exp(-k * t)) + B, true theta = [10.0, 0.45, 1.5]
	trueTheta := []float64{10.0, 0.45, 1.5}
	nObs := 25
	times := make([]float64, nObs)
	obs := make([]float64, nObs)
	rng := newSplitMix64(20261113)
	for i := 0; i < nObs; i++ {
		ti := 0.25 * float64(i)
		times[i] = ti
		// Deterministic zero-mean small noise in [-0.015, +0.015]
		noise := (rng.nextFloat01() - 0.5) * 0.03
		obs[i] = trueTheta[0]*(1.0-math.Exp(-trueTheta[1]*ti)) + trueTheta[2] + noise
	}

	calRes, err := CalibrateLevenbergMarquardt(context.Background(), CalibrateConfig{
		InitialTheta: []float64{5.0, 0.15, 0.2},
		LowerBounds:  []float64{0.0, 0.001, -10.0},
		UpperBounds:  []float64{50.0, 10.0, 20.0},
		Observed:     obs,
		Model: func(ctx context.Context, th []float64) ([]float64, error) {
			out := make([]float64, nObs)
			for i, ti := range times {
				out[i] = th[0]*(1.0-math.Exp(-th[1]*ti)) + th[2]
			}
			return out, nil
		},
	})
	if err != nil {
		t.Fatalf("CalibrateLevenbergMarquardt failed: %v", err)
	}
	if !calRes.Validity.NumericallyConverged {
		t.Fatalf("expected NumericallyConverged=true, got stopping=%s", calRes.StoppingReason)
	}
	// Honest epistemic boundary: numerical convergence must NEVER claim RealWorldValidityProven!
	if calRes.Validity.RealWorldValidityProven {
		t.Fatalf("Validity.RealWorldValidityProven must be false")
	}
	if len(calRes.Validity.EpistemicCaveats) < 2 {
		t.Fatalf("expected explicit epistemic caveats, got %v", calRes.Validity.EpistemicCaveats)
	}
	if calRes.RMSE > 0.02 {
		t.Fatalf("expected RMSE <= 0.02, got %v", calRes.RMSE)
	}
	for j, want := range trueTheta {
		if calRes.StdErrors[j] <= 0 {
			t.Fatalf("expected positive StdError[%d], got %v", j, calRes.StdErrors[j])
		}
		if want < calRes.CI95Lower[j] || want > calRes.CI95Upper[j] {
			t.Fatalf("true parameter[%d]=%v outside 95%% CI [%v, %v] (est=%v)",
				j, want, calRes.CI95Lower[j], calRes.CI95Upper[j], calRes.Theta[j])
		}
	}

	// 3. Active box-constraint detection when upper bound restricts theta[0] <= 8.0
	calBound, err := CalibrateLevenbergMarquardt(context.Background(), CalibrateConfig{
		InitialTheta: []float64{5.0, 0.3, 1.0},
		LowerBounds:  []float64{0.0, 0.001, -10.0},
		UpperBounds:  []float64{8.0, 10.0, 20.0},
		Observed:     obs,
		Model: func(ctx context.Context, th []float64) ([]float64, error) {
			out := make([]float64, nObs)
			for i, ti := range times {
				out[i] = th[0]*(1.0-math.Exp(-th[1]*ti)) + th[2]
			}
			return out, nil
		},
	})
	if err != nil {
		t.Fatalf("CalibrateLevenbergMarquardt bounded failed: %v", err)
	}
	if math.Abs(calBound.Theta[0]-8.0) > 1e-6 || len(calBound.Validity.ActiveBoxBoundParameters) == 0 {
		t.Fatalf("expected active upper bound at theta[0]=8.0, got theta=%v active=%v",
			calBound.Theta, calBound.Validity.ActiveBoxBoundParameters)
	}
}

func BenchmarkAdvectionDiffusion1D(b *testing.B) {
	n := 201
	u0 := make([]float64, n)
	for i := 0; i < n; i++ {
		u0[i] = 1.0 + 0.5*math.Sin(2.0*math.Pi*float64(i)/float64(n-1))
	}
	cfg := AdvectionDiffusion1DConfig{
		DomainLength:     1.0,
		NumPoints:        n,
		Velocity:         0.5,
		Diffusivity:      0.005,
		DT:               0.001,
		Steps:            200,
		InitialCondition: u0,
		LeftBoundary:     BoundarySpec{Type: BoundaryPeriodic},
		RightBoundary:    BoundarySpec{Type: BoundaryPeriodic},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SimulateAdvectionDiffusion1D(context.Background(), cfg, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCalibrateLevenbergMarquardt(b *testing.B) {
	nObs := 25
	times := make([]float64, nObs)
	obs := make([]float64, nObs)
	for i := 0; i < nObs; i++ {
		ti := 0.25 * float64(i)
		times[i] = ti
		obs[i] = 10.0*(1.0-math.Exp(-0.45*ti)) + 1.5
	}
	cfg := CalibrateConfig{
		InitialTheta: []float64{6.0, 0.2, 0.5},
		LowerBounds:  []float64{0.0, 0.001, -10.0},
		UpperBounds:  []float64{50.0, 10.0, 20.0},
		Observed:     obs,
		Model: func(ctx context.Context, th []float64) ([]float64, error) {
			out := make([]float64, nObs)
			for i, ti := range times {
				out[i] = th[0]*(1.0-math.Exp(-th[1]*ti)) + th[2]
			}
			return out, nil
		},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CalibrateLevenbergMarquardt(context.Background(), cfg); err != nil {
			b.Fatal(err)
		}
	}
}
