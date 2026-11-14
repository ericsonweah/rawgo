package sim

import (
	"context"
	"fmt"
	"math"
)

// ============================================================================
// 4. Local Sensitivity & Levenberg-Marquardt Parameter Calibration
// ============================================================================

// SensitivityReport holds the central finite-difference Jacobian J_{i,j} = dy_i / dtheta_j
// and dimensionless elasticity E_{i,j} = (dy_i / dtheta_j) * (theta_j / y_i).
type SensitivityReport struct {
	Theta                []float64   `json:"theta"`
	BaselineOutputs      []float64   `json:"baseline_outputs"`
	Jacobian             [][]float64 `json:"jacobian"`
	Elasticity           [][]float64 `json:"elasticity"`
	ColumnElasticityNorm []float64   `json:"column_elasticity_norm"`
}

// ComputeLocalSensitivity computes central finite-difference local derivatives and dimensionless elasticities.
func ComputeLocalSensitivity(theta []float64, stepRel float64, modelFn func([]float64) ([]float64, error)) (*SensitivityReport, error) {
	p := len(theta)
	if p == 0 || modelFn == nil {
		return nil, ErrInvalidCalibrationConfig
	}
	for _, th := range theta {
		if !checkFiniteFloat(th) {
			return nil, ErrNonFiniteValue
		}
	}
	if stepRel <= 0 {
		stepRel = 1e-6
	}

	y0, err := modelFn(append([]float64(nil), theta...))
	if err != nil {
		return nil, err
	}
	m := len(y0)
	if m == 0 {
		return nil, ErrInvalidCalibrationConfig
	}
	for _, v := range y0 {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}

	jac := make([][]float64, m)
	elas := make([][]float64, m)
	for i := 0; i < m; i++ {
		jac[i] = make([]float64, p)
		elas[i] = make([]float64, p)
	}
	colNorm := make([]float64, p)

	probe := append([]float64(nil), theta...)
	for j := 0; j < p; j++ {
		orig := theta[j]
		h := stepRel * math.Max(1.0, math.Abs(orig))
		probe[j] = orig + h
		yPlus, err := modelFn(probe)
		if err != nil {
			return nil, err
		}
		probe[j] = orig - h
		yMinus, err := modelFn(probe)
		if err != nil {
			return nil, err
		}
		probe[j] = orig
		if len(yPlus) != m || len(yMinus) != m {
			return nil, ErrInvalidCalibrationConfig
		}

		var eNormSq float64
		for i := 0; i < m; i++ {
			if !checkFiniteFloat(yPlus[i]) || !checkFiniteFloat(yMinus[i]) {
				return nil, ErrNonFiniteValue
			}
			dydth := (yPlus[i] - yMinus[i]) / (2.0 * h)
			jac[i][j] = dydth
			if math.Abs(y0[i]) > 1e-15 {
				eij := dydth * (orig / y0[i])
				elas[i][j] = eij
				eNormSq += eij * eij
			}
		}
		colNorm[j] = math.Sqrt(eNormSq)
	}

	return &SensitivityReport{
		Theta:                append([]float64(nil), theta...),
		BaselineOutputs:      y0,
		Jacobian:             jac,
		Elasticity:           elas,
		ColumnElasticityNorm: colNorm,
	}, nil
}

// CalibrateConfig configures box-constrained weighted Levenberg-Marquardt parameter calibration.
type CalibrateConfig struct {
	InitialTheta  []float64                             `json:"initial_theta"`
	LowerBounds   []float64                             `json:"lower_bounds,omitempty"`
	UpperBounds   []float64                             `json:"upper_bounds,omitempty"`
	Observed      []float64                             `json:"observed"`
	Weights       []float64                             `json:"weights,omitempty"`
	MaxIterations int                                   `json:"max_iterations,omitempty"`
	GradTol       float64                               `json:"grad_tol,omitempty"`
	StepTol       float64                               `json:"step_tol,omitempty"`
	InitialLambda float64                               `json:"initial_lambda,omitempty"`
	DiffStepRel   float64                               `json:"diff_step_rel,omitempty"`
	Model         func(ctx context.Context, theta []float64) ([]float64, error) `json:"-"`
	Progress      ProgressCallback                      `json:"-"`
}

// CalibrationValidityStatement explicitly separates numerical optimization convergence from real-world model validity.
type CalibrationValidityStatement struct {
	NumericallyConverged       bool     `json:"numerically_converged"`
	RealWorldValidityProven    bool     `json:"real_world_validity_proven"`
	ActiveBoxBoundParameters   []int    `json:"active_box_bound_parameters,omitempty"`
	FisherConditionNumber1Norm float64  `json:"fisher_condition_number_1norm"`
	EpistemicCaveats           []string `json:"epistemic_caveats"`
}

// CalibrationResult reports fitted parameters, covariance, standard errors, 95% confidence intervals,
// RMSE, reproducible manifest, and honest epistemic separation of numerical fit vs structural validity.
type CalibrationResult struct {
	Theta          []float64                    `json:"theta"`
	FittedValues   []float64                    `json:"fitted_values"`
	Residuals      []float64                    `json:"residuals"`
	WeightedSSR    float64                      `json:"weighted_ssr"`
	RMSE           float64                      `json:"rmse"`
	Covariance     [][]float64                  `json:"covariance"`
	StdErrors      []float64                    `json:"std_errors"`
	CI95Lower      []float64                    `json:"ci95_lower"`
	CI95Upper      []float64                    `json:"ci95_upper"`
	Iterations     int                          `json:"iterations"`
	StoppingReason string                       `json:"stopping_reason"`
	Validity       CalibrationValidityStatement `json:"validity"`
	Manifest       ModelRunManifest             `json:"manifest"`
}

// studentTQuantile975 returns the two-sided 95% Student-t critical value t_{0.975, df}
// using exact closed forms for df=1,2 and 4-term Cornish-Fisher expansion (A&S 26.7.5) for df >= 3.
func studentTQuantile975(df int) float64 {
	if df <= 1 {
		return 12.7062047361747
	}
	if df == 2 {
		return 4.302652729911275
	}
	const z = 1.9599639845400542
	z2 := z * z
	z3 := z2 * z
	z5 := z3 * z2
	z7 := z5 * z2
	z9 := z7 * z2
	g1 := (z3 + z) / 4.0
	g2 := (5.0*z5 + 16.0*z3 + 3.0*z) / 96.0
	g3 := (3.0*z7 + 19.0*z5 + 17.0*z3 - 15.0*z) / 384.0
	g4 := (79.0*z9 + 776.0*z7 + 1482.0*z5 - 1920.0*z3 - 945.0*z) / 92160.0
	inv := 1.0 / float64(df)
	return z + inv*(g1+inv*(g2+inv*(g3+inv*g4)))
}

func solveLinearSystemGaussian(A [][]float64, b []float64) ([]float64, bool) {
	n := len(b)
	M := make([][]float64, n)
	for i := 0; i < n; i++ {
		row := make([]float64, n+1)
		copy(row[:n], A[i])
		row[n] = b[i]
		M[i] = row
	}
	for k := 0; k < n; k++ {
		piv := k
		maxAbs := math.Abs(M[k][k])
		for i := k + 1; i < n; i++ {
			if a := math.Abs(M[i][k]); a > maxAbs {
				maxAbs = a
				piv = i
			}
		}
		if maxAbs <= 1e-15 {
			return nil, false
		}
		if piv != k {
			M[k], M[piv] = M[piv], M[k]
		}
		invP := 1.0 / M[k][k]
		for i := k + 1; i < n; i++ {
			f := M[i][k] * invP
			for j := k; j <= n; j++ {
				M[i][j] -= f * M[k][j]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := M[i][n]
		for j := i + 1; j < n; j++ {
			s -= M[i][j] * x[j]
		}
		x[i] = s / M[i][i]
	}
	return x, true
}

func invertMatrixGaussian(A [][]float64) ([][]float64, float64, bool) {
	n := len(A)
	norm1A := 0.0
	for j := 0; j < n; j++ {
		col := 0.0
		for i := 0; i < n; i++ {
			col += math.Abs(A[i][j])
		}
		if col > norm1A {
			norm1A = col
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
	}
	for col := 0; col < n; col++ {
		e := make([]float64, n)
		e[col] = 1.0
		sol, ok := solveLinearSystemGaussian(A, e)
		if !ok {
			return nil, math.Inf(1), false
		}
		for i := 0; i < n; i++ {
			inv[i][col] = sol[i]
		}
	}
	norm1Inv := 0.0
	for j := 0; j < n; j++ {
		col := 0.0
		for i := 0; i < n; i++ {
			col += math.Abs(inv[i][j])
		}
		if col > norm1Inv {
			norm1Inv = col
		}
	}
	return inv, norm1A * norm1Inv, true
}

// CalibrateLevenbergMarquardt fits model parameters theta within box bounds to Observed data
// using scale-invariant Marquardt damping, cooperative context cancellation, covariance/CI estimation,
// and explicit separation between numerical optimization convergence and structural model validity.
func CalibrateLevenbergMarquardt(ctx context.Context, cfg CalibrateConfig) (*CalibrationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	p := len(cfg.InitialTheta)
	m := len(cfg.Observed)
	if p == 0 || m < p || cfg.Model == nil {
		return nil, ErrInvalidCalibrationConfig
	}
	for _, v := range cfg.InitialTheta {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}
	for _, v := range cfg.Observed {
		if !checkFiniteFloat(v) {
			return nil, ErrNonFiniteValue
		}
	}

	lo := make([]float64, p)
	hi := make([]float64, p)
	for j := 0; j < p; j++ {
		lo[j] = math.Inf(-1)
		hi[j] = math.Inf(1)
	}
	if len(cfg.LowerBounds) > 0 {
		if len(cfg.LowerBounds) != p {
			return nil, ErrInvalidCalibrationConfig
		}
		copy(lo, cfg.LowerBounds)
	}
	if len(cfg.UpperBounds) > 0 {
		if len(cfg.UpperBounds) != p {
			return nil, ErrInvalidCalibrationConfig
		}
		copy(hi, cfg.UpperBounds)
	}
	for j := 0; j < p; j++ {
		if lo[j] > hi[j] {
			return nil, ErrInvalidCalibrationConfig
		}
	}

	weights := make([]float64, m)
	if len(cfg.Weights) == 0 {
		for i := range weights {
			weights[i] = 1.0
		}
	} else {
		if len(cfg.Weights) != m {
			return nil, ErrInvalidCalibrationConfig
		}
		for i, w := range cfg.Weights {
			if !checkFiniteFloat(w) || w <= 0 {
				return nil, fmt.Errorf("%w: non-positive weight at [%d]", ErrInvalidCalibrationConfig, i)
			}
			weights[i] = w
		}
	}

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 150
	}
	gradTol := cfg.GradTol
	if gradTol <= 0 {
		gradTol = 1e-8
	}
	stepTol := cfg.StepTol
	if stepTol <= 0 {
		stepTol = 1e-9
	}
	lam := cfg.InitialLambda
	if lam <= 0 {
		lam = 1e-3
	}
	diffRel := cfg.DiffStepRel
	if diffRel <= 0 {
		diffRel = 1e-6
	}

	clampTheta := func(th []float64) []float64 {
		out := make([]float64, p)
		for j := 0; j < p; j++ {
			v := th[j]
			if v < lo[j] {
				v = lo[j]
			}
			if v > hi[j] {
				v = hi[j]
			}
			out[j] = v
		}
		return out
	}

	evalModel := func(th []float64) (y []float64, res []float64, ssr float64, err error) {
		y, err = cfg.Model(ctx, th)
		if err != nil {
			return nil, nil, 0, err
		}
		if len(y) != m {
			return nil, nil, 0, ErrInvalidCalibrationConfig
		}
		res = make([]float64, m)
		for i := 0; i < m; i++ {
			if !checkFiniteFloat(y[i]) {
				return nil, nil, 0, ErrNonFiniteValue
			}
			r := cfg.Observed[i] - y[i]
			res[i] = r
			ssr += weights[i] * r * r
		}
		return y, res, ssr, nil
	}

	computeJacobian := func(th, yBase []float64) ([][]float64, error) {
		J := make([][]float64, m)
		for i := 0; i < m; i++ {
			J[i] = make([]float64, p)
		}
		probe := append([]float64(nil), th...)
		for j := 0; j < p; j++ {
			h := diffRel * math.Max(1.0, math.Abs(th[j]))
			tPlus := math.Min(th[j]+h, hi[j])
			tMinus := math.Max(th[j]-h, lo[j])
			span := tPlus - tMinus
			if span <= 0 {
				continue
			}
			var yPlus, yMinus []float64
			var err error
			if tPlus > th[j] {
				probe[j] = tPlus
				yPlus, err = cfg.Model(ctx, probe)
				if err != nil {
					return nil, err
				}
			} else {
				yPlus = yBase
			}
			if tMinus < th[j] {
				probe[j] = tMinus
				yMinus, err = cfg.Model(ctx, probe)
				if err != nil {
					return nil, err
				}
			} else {
				yMinus = yBase
			}
			probe[j] = th[j]
			for i := 0; i < m; i++ {
				J[i][j] = (yPlus[i] - yMinus[i]) / span
			}
		}
		return J, nil
	}

	theta := clampTheta(cfg.InitialTheta)
	yCur, resCur, ssrCur, err := evalModel(theta)
	if err != nil {
		return nil, err
	}

	stopReason := "max_iterations_reached"
	numericallyConverged := false
	itersUsed := 0
	var jtwj [][]float64

	for iter := 1; iter <= maxIter; iter++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		itersUsed = iter

		J, err := computeJacobian(theta, yCur)
		if err != nil {
			return nil, err
		}

		// Assemble J^T W J and gradient g = J^T W r
		jtwj = make([][]float64, p)
		for j := 0; j < p; j++ {
			jtwj[j] = make([]float64, p)
		}
		grad := make([]float64, p)
		maxProjectedGrad := 0.0
		for j1 := 0; j1 < p; j1++ {
			var gSum float64
			for i := 0; i < m; i++ {
				wj := weights[i] * J[i][j1]
				gSum += wj * resCur[i]
				for j2 := j1; j2 < p; j2++ {
					jtwj[j1][j2] += wj * J[i][j2]
				}
			}
			grad[j1] = gSum
			// Projected gradient respects active box bounds
			pg := gSum
			if (theta[j1] <= lo[j1]+1e-14 && gSum < 0) || (theta[j1] >= hi[j1]-1e-14 && gSum > 0) {
				pg = 0
			}
			if math.Abs(pg) > maxProjectedGrad {
				maxProjectedGrad = math.Abs(pg)
			}
		}
		for j1 := 0; j1 < p; j1++ {
			for j2 := 0; j2 < j1; j2++ {
				jtwj[j1][j2] = jtwj[j2][j1]
			}
		}

		if maxProjectedGrad <= gradTol {
			stopReason = "projected_gradient_tolerance"
			numericallyConverged = true
			break
		}

		// Inner Marquardt damping loop
		accepted := false
		var stepNorm float64
		for sub := 0; sub < 12; sub++ {
			A := make([][]float64, p)
			for j1 := 0; j1 < p; j1++ {
				row := make([]float64, p)
				copy(row, jtwj[j1])
				diagScale := math.Max(jtwj[j1][j1], 1e-6)
				row[j1] += lam * diagScale
				A[j1] = row
			}
			delta, ok := solveLinearSystemGaussian(A, grad)
			if !ok {
				lam = math.Min(lam*10.0, 1e12)
				continue
			}
			trial := make([]float64, p)
			for j := 0; j < p; j++ {
				trial[j] = theta[j] + delta[j]
			}
			trial = clampTheta(trial)

			stepSq := 0.0
			for j := 0; j < p; j++ {
				d := trial[j] - theta[j]
				stepSq += d * d
			}
			stepNorm = math.Sqrt(stepSq)

			yTrial, resTrial, ssrTrial, err := evalModel(trial)
			if err != nil {
				return nil, err
			}
			if ssrTrial < ssrCur {
				theta = trial
				yCur = yTrial
				resCur = resTrial
				ssrCur = ssrTrial
				lam = math.Max(lam/3.0, 1e-12)
				accepted = true
				break
			}
			lam = math.Min(lam*5.0, 1e12)
		}

		if cfg.Progress != nil {
			cfg.Progress(iter, maxIter)
		}

		var thNormSq float64
		for _, v := range theta {
			thNormSq += v * v
		}
		if accepted && stepNorm <= stepTol*(1.0+math.Sqrt(thNormSq)) {
			stopReason = "step_size_tolerance"
			numericallyConverged = true
			break
		}
		if !accepted && lam >= 1e11 {
			stopReason = "damping_saturated_local_stationary"
			numericallyConverged = maxProjectedGrad <= 1e-4
			break
		}
	}

	// Recompute final Jacobian & Fisher information J^T W J at converged theta
	JFinal, err := computeJacobian(theta, yCur)
	if err != nil {
		return nil, err
	}
	jtwj = make([][]float64, p)
	for j := 0; j < p; j++ {
		jtwj[j] = make([]float64, p)
	}
	for j1 := 0; j1 < p; j1++ {
		for i := 0; i < m; i++ {
			wj := weights[i] * JFinal[i][j1]
			for j2 := 0; j2 < p; j2++ {
				jtwj[j1][j2] += wj * JFinal[i][j2]
			}
		}
	}

	var unwtSq float64
	for _, r := range resCur {
		unwtSq += r * r
	}
	rmse := math.Sqrt(unwtSq / float64(m))

	df := m - p
	s2 := 0.0
	if df > 0 {
		s2 = ssrCur / float64(df)
	} else {
		s2 = ssrCur / float64(m)
	}

	cov := make([][]float64, p)
	for j := 0; j < p; j++ {
		cov[j] = make([]float64, p)
	}
	stdErrs := make([]float64, p)
	ciLo := make([]float64, p)
	ciHi := make([]float64, p)

	invJTJ, condFisher, invOK := invertMatrixGaussian(jtwj)
	tCrit := studentTQuantile975(df)
	if invOK {
		for j1 := 0; j1 < p; j1++ {
			for j2 := 0; j2 < p; j2++ {
				cov[j1][j2] = s2 * invJTJ[j1][j2]
			}
			se := math.Sqrt(math.Max(0, cov[j1][j1]))
			stdErrs[j1] = se
			ciLo[j1] = theta[j1] - tCrit*se
			ciHi[j1] = theta[j1] + tCrit*se
		}
	}

	var activeBounds []int
	for j := 0; j < p; j++ {
		if theta[j] <= lo[j]+1e-9 || theta[j] >= hi[j]-1e-9 {
			activeBounds = append(activeBounds, j)
		}
	}

	caveats := []string{
		"Numerical convergence establishes only a local stationary point of the weighted least-squares objective on the calibration dataset; it does NOT prove structural correctness, out-of-distribution generalization, or causal/physical truth.",
		"Asymptotic covariance s^2*(J^T W J)^{-1} and 95% Student-t intervals rely on local linearization and independent homoscedastic (or accurately weighted) residuals.",
	}
	if len(activeBounds) > 0 {
		caveats = append(caveats, fmt.Sprintf("Parameters %v terminated on active box constraints; unconstrained Wald confidence intervals may overstate certainty.", activeBounds))
	}
	if !invOK || condFisher > 1e10 {
		caveats = append(caveats, "Fisher information matrix J^T W J is poorly conditioned or singular, indicating practical non-identifiability / parameter collinearity.")
	}

	obsBytes := make([]byte, 8*m)
	for i, v := range cfg.Observed {
		u := math.Float64bits(v)
		obsBytes[8*i] = byte(u >> 56)
		obsBytes[8*i+1] = byte(u >> 48)
		obsBytes[8*i+2] = byte(u >> 40)
		obsBytes[8*i+3] = byte(u >> 32)
		obsBytes[8*i+4] = byte(u >> 24)
		obsBytes[8*i+5] = byte(u >> 16)
		obsBytes[8*i+6] = byte(u >> 8)
		obsBytes[8*i+7] = byte(u)
	}
	manifestMeta := struct {
		InitialTheta  []float64 `json:"initial_theta"`
		LowerBounds   []float64 `json:"lower_bounds"`
		UpperBounds   []float64 `json:"upper_bounds"`
		Weights       []float64 `json:"weights"`
		MaxIterations int       `json:"max_iterations"`
		GradTol       float64   `json:"grad_tol"`
		StepTol       float64   `json:"step_tol"`
	}{
		InitialTheta:  cfg.InitialTheta,
		LowerBounds:   cfg.LowerBounds,
		UpperBounds:   cfg.UpperBounds,
		Weights:       weights,
		MaxIterations: maxIter,
		GradTol:       gradTol,
		StepTol:       stepTol,
	}
	manifest, err := BuildModelRunManifest(manifestMeta, obsBytes, 0, "LevenbergMarquardt", stopReason, rmse, theta)
	if err != nil {
		return nil, err
	}

	return &CalibrationResult{
		Theta:          theta,
		FittedValues:   yCur,
		Residuals:      resCur,
		WeightedSSR:    ssrCur,
		RMSE:           rmse,
		Covariance:     cov,
		StdErrors:      stdErrs,
		CI95Lower:      ciLo,
		CI95Upper:      ciHi,
		Iterations:     itersUsed,
		StoppingReason: stopReason,
		Validity: CalibrationValidityStatement{
			NumericallyConverged:       numericallyConverged,
			RealWorldValidityProven:    false,
			ActiveBoxBoundParameters:   activeBounds,
			FisherConditionNumber1Norm: condFisher,
			EpistemicCaveats:           caveats,
		},
		Manifest: manifest,
	}, nil
}
