package kalmansmooth

import (
	"errors"
	"math"
)

var (
	// ErrInvalidSeries indicates an empty observation sequence or non-positive noise parameters.
	ErrInvalidSeries = errors.New("kalmansmooth: observations must be non-empty with positive dt and noise variances")
)

// State2D holds a 2D state vector [Position, Velocity] and its 2x2 covariance matrix P.
type State2D struct {
	Position float64       `json:"position"`
	Velocity float64       `json:"velocity"`
	Cov      [2][2]float64 `json:"cov"`
}

// RTSSmootherResult holds the forward causal Kalman filter trajectory, backward RTS smoothed trajectory,
// and variance reduction metrics.
type RTSSmootherResult struct {
	Steps               int       `json:"steps"`
	FilteredStates      []State2D `json:"filtered_states"`
	SmoothedStates      []State2D `json:"smoothed_states"`
	FilteredPositions   []float64 `json:"filtered_positions"`
	SmoothedPositions   []float64 `json:"smoothed_positions"`
	MeanFilteredPosVar  float64   `json:"mean_filtered_pos_var"`
	MeanSmoothedPosVar  float64   `json:"mean_smoothed_pos_var"`
	VarianceReductionPc float64   `json:"variance_reduction_pc"`
}

// UKFStepResult holds the posterior mean and variance after one Unscented Kalman Filter sigma-point update.
type UKFStepResult struct {
	PriorMean     float64   `json:"prior_mean"`
	PriorVar      float64   `json:"prior_var"`
	SigmaPoints   []float64 `json:"sigma_points"`
	PredictedMeas float64   `json:"predicted_meas"`
	PosteriorMean float64   `json:"posterior_mean"`
	PosteriorVar  float64   `json:"posterior_var"`
	KalmanGain    float64   `json:"kalman_gain"`
}

func matMul2(a, b [2][2]float64) [2][2]float64 {
	return [2][2]float64{
		{a[0][0]*b[0][0] + a[0][1]*b[1][0], a[0][0]*b[0][1] + a[0][1]*b[1][1]},
		{a[1][0]*b[0][0] + a[1][1]*b[1][0], a[1][0]*b[0][1] + a[1][1]*b[1][1]},
	}
}

func matTrans2(a [2][2]float64) [2][2]float64 {
	return [2][2]float64{
		{a[0][0], a[1][0]},
		{a[0][1], a[1][1]},
	}
}

func matAdd2(a, b [2][2]float64) [2][2]float64 {
	return [2][2]float64{
		{a[0][0] + b[0][0], a[0][1] + b[0][1]},
		{a[1][0] + b[1][0], a[1][1] + b[1][1]},
	}
}

func matSub2(a, b [2][2]float64) [2][2]float64 {
	return [2][2]float64{
		{a[0][0] - b[0][0], a[0][1] - b[0][1]},
		{a[1][0] - b[1][0], a[1][1] - b[1][1]},
	}
}

func matInv2(a [2][2]float64) [2][2]float64 {
	det := a[0][0]*a[1][1] - a[0][1]*a[1][0]
	if math.Abs(det) < 1e-15 {
		det = 1e-15
	}
	invDet := 1.0 / det
	return [2][2]float64{
		{a[1][1] * invDet, -a[0][1] * invDet},
		{-a[1][0] * invDet, a[0][0] * invDet},
	}
}

// RunRTSSmoother2D runs a forward constant-velocity Kalman filter and a backward Rauch-Tung-Striebel
// fixed-interval smoother over observations (entries with math.IsNaN(z) are treated as missing measurements
// and interpolated smoothly).
func RunRTSSmoother2D(observations []float64, dt, processAccelVar, measNoiseVar float64) (RTSSmootherResult, error) {
	n := len(observations)
	if n == 0 || dt <= 0 || processAccelVar <= 0 || measNoiseVar <= 0 {
		return RTSSmootherResult{}, ErrInvalidSeries
	}

	fMat := [2][2]float64{
		{1.0, dt},
		{0.0, 1.0},
	}
	fT := matTrans2(fMat)
	dt2 := dt * dt
	dt3 := dt2 * dt
	dt4 := dt2 * dt2
	qMat := [2][2]float64{
		{0.25 * dt4 * processAccelVar, 0.5 * dt3 * processAccelVar},
		{0.5 * dt3 * processAccelVar, dt2 * processAccelVar},
	}

	predStates := make([]State2D, n)
	filtStates := make([]State2D, n)

	initPos := 0.0
	if !math.IsNaN(observations[0]) {
		initPos = observations[0]
	}
	currX := [2]float64{initPos, 0.0}
	currP := [2][2]float64{
		{measNoiseVar * 2.0, 0.0},
		{0.0, processAccelVar * 10.0},
	}

	for k := 0; k < n; k++ {
		var xp [2]float64
		var pp [2][2]float64
		if k == 0 {
			xp = currX
			pp = currP
		} else {
			xp = [2]float64{
				fMat[0][0]*currX[0] + fMat[0][1]*currX[1],
				fMat[1][0]*currX[0] + fMat[1][1]*currX[1],
			}
			pp = matAdd2(matMul2(matMul2(fMat, currP), fT), qMat)
		}
		predStates[k] = State2D{Position: xp[0], Velocity: xp[1], Cov: pp}

		z := observations[k]
		if math.IsNaN(z) {
			// Missing measurement: posterior equals prior prediction
			currX = xp
			currP = pp
		} else {
			// H = [1, 0]
			innov := z - xp[0]
			s := pp[0][0] + measNoiseVar
			k0 := pp[0][0] / s
			k1 := pp[1][0] / s
			currX = [2]float64{
				xp[0] + k0*innov,
				xp[1] + k1*innov,
			}
			// Joseph-form covariance update: P = (I - K H) P_pred (I - K H)^T + K R K^T
			ikh := [2][2]float64{
				{1.0 - k0, 0.0},
				{-k1, 1.0},
			}
			currP = matMul2(matMul2(ikh, pp), matTrans2(ikh))
			currP[0][0] += k0 * k0 * measNoiseVar
			currP[0][1] += k0 * k1 * measNoiseVar
			currP[1][0] += k1 * k0 * measNoiseVar
			currP[1][1] += k1 * k1 * measNoiseVar
		}
		filtStates[k] = State2D{Position: currX[0], Velocity: currX[1], Cov: currP}
	}

	// Backward Rauch-Tung-Striebel (RTS) pass
	smoothStates := make([]State2D, n)
	smoothStates[n-1] = filtStates[n-1]

	for k := n - 2; k >= 0; k-- {
		pkk := filtStates[k].Cov
		pk1k := predStates[k+1].Cov
		// Smoother gain G_k = P_{k|k} * F^T * P_{k+1|k}^{-1}
		gMat := matMul2(matMul2(pkk, fT), matInv2(pk1k))
		gT := matTrans2(gMat)

		dx0 := smoothStates[k+1].Position - predStates[k+1].Position
		dx1 := smoothStates[k+1].Velocity - predStates[k+1].Velocity

		sx0 := filtStates[k].Position + gMat[0][0]*dx0 + gMat[0][1]*dx1
		sx1 := filtStates[k].Velocity + gMat[1][0]*dx0 + gMat[1][1]*dx1

		// P_{k|N} = P_{k|k} + G_k * (P_{k+1|N} - P_{k+1|k}) * G_k^T
		dp := matSub2(smoothStates[k+1].Cov, pk1k)
		sp := matAdd2(pkk, matMul2(matMul2(gMat, dp), gT))

		smoothStates[k] = State2D{Position: sx0, Velocity: sx1, Cov: sp}
	}

	filtPos := make([]float64, n)
	smoothPos := make([]float64, n)
	var sumFiltVar, sumSmoothVar float64
	for k := 0; k < n; k++ {
		filtPos[k] = filtStates[k].Position
		smoothPos[k] = smoothStates[k].Position
		sumFiltVar += filtStates[k].Cov[0][0]
		sumSmoothVar += smoothStates[k].Cov[0][0]
	}
	meanFiltVar := sumFiltVar / float64(n)
	meanSmoothVar := sumSmoothVar / float64(n)
	var redPct float64
	if meanFiltVar > 0 {
		redPct = 100.0 * (meanFiltVar - meanSmoothVar) / meanFiltVar
	}

	return RTSSmootherResult{
		Steps:               n,
		FilteredStates:      filtStates,
		SmoothedStates:      smoothStates,
		FilteredPositions:   filtPos,
		SmoothedPositions:   smoothPos,
		MeanFilteredPosVar:  meanFiltVar,
		MeanSmoothedPosVar:  meanSmoothVar,
		VarianceReductionPc: redPct,
	}, nil
}

// UKFScalarNonlinearStep performs one Julier-Uhlmann Unscented Kalman Filter (UKF) update for a
// nonlinear 1D state transition x_{k} = x_{k-1} + alpha * sin(x_{k-1}) and cubic/quadratic measurement
// z_k = x_k + beta * x_k^2 using 3 symmetric sigma points {mu, mu + sqrt(3*P), mu - sqrt(3*P)}.
func UKFScalarNonlinearStep(priorMean, priorVar, processVar, measVar, alpha, beta, zObs float64) UKFStepResult {
	spread := math.Sqrt(3.0 * math.Max(1e-12, priorVar))
	sigmas := []float64{priorMean, priorMean + spread, priorMean - spread}
	weights := []float64{2.0 / 3.0, 1.0 / 6.0, 1.0 / 6.0}

	// Propagate through nonlinear dynamics f(x) = x + alpha * sin(x)
	var fSigmas [3]float64
	var predMean float64
	for i, s := range sigmas {
		fSigmas[i] = s + alpha*math.Sin(s)
		predMean += weights[i] * fSigmas[i]
	}
	predVar := processVar
	for i := range fSigmas {
		d := fSigmas[i] - predMean
		predVar += weights[i] * d * d
	}

	// Re-draw sigma points around predicted state and propagate through h(x) = x + beta * x^2
	spreadPred := math.Sqrt(3.0 * math.Max(1e-12, predVar))
	pSigmas := []float64{predMean, predMean + spreadPred, predMean - spreadPred}
	var hSigmas [3]float64
	var zPred float64
	for i, s := range pSigmas {
		hSigmas[i] = s + beta*s*s
		zPred += weights[i] * hSigmas[i]
	}
	szz := measVar
	var pxz float64
	for i := range pSigmas {
		dx := pSigmas[i] - predMean
		dz := hSigmas[i] - zPred
		szz += weights[i] * dz * dz
		pxz += weights[i] * dx * dz
	}
	kGain := pxz / szz
	postMean := predMean + kGain*(zObs-zPred)
	postVar := math.Max(1e-12, predVar-kGain*szz*kGain)

	return UKFStepResult{
		PriorMean:     predMean,
		PriorVar:      predVar,
		SigmaPoints:   pSigmas,
		PredictedMeas: zPred,
		PosteriorMean: postMean,
		PosteriorVar:  postVar,
		KalmanGain:    kGain,
	}
}
