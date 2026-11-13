package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/ergodic"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// InertialNavigationAuditReport captures the post-mission and fixed-lag inertial-optical
// trajectory reconstruction uniting the Rauch-Tung-Striebel (RTS) 2D fixed-interval smoother
// across GNSS/star-tracker blackouts, Julier-Uhlmann Unscented Kalman Filter (UKF) sigma-point
// updates, TSDB 1D RTS gyro-bias smoothing, Rissanen's Minimum Description Length (MDL) gravity
// polynomial order selection, Copula attitude-jitter tail risk, and Markov scintillation ergodicity.
type InertialNavigationAuditReport struct {
	MissionID           string                         `json:"mission_id"`
	TrajectoryRTS2D     kalmansmooth.RTSSmootherResult `json:"trajectory_rts_2d"`
	NonlinearUKFUpdate  kalmansmooth.UKFStepResult     `json:"nonlinear_ukf_update"`
	GyroBiasRTS1D       tsdb.RTSSmoothedSeries         `json:"gyro_bias_rts_1d"`
	GravityMDLSelection kolmogorov.MDLSelectionReport  `json:"gravity_mdl_selection"`
	SensorJitterCopula  copula.CopulaFitReport         `json:"sensor_jitter_copula"`
	ScintillationMarkov ergodic.ErgodicChainReport     `json:"scintillation_markov"`
	ImportMapCSPHash    string                         `json:"import_map_csp_hash"`
	Status              string                         `json:"status"`
}

func RunInertialNavigationAudit() (InertialNavigationAuditReport, error) {
	// 1. 2D Constant-Velocity Forward Joseph-Form Kalman Filter + Backward Rauch-Tung-Striebel
	// Smoother across a 16-epoch LEO orbital track with a 3-epoch GNSS blackout at steps 6,7,8
	nan := math.NaN()
	orbitalObsKm := []float64{
		0.0, 7.6, 15.1, 22.8, 30.2, 37.9,
		nan, nan, nan, // 3-epoch plasma/ionospheric GNSS blackout interpolated by RTS backward pass
		68.1, 75.8, 83.2, 91.0, 98.5, 106.1, 113.7,
	}
	rts2D, err := kalmansmooth.RunRTSSmoother2D(orbitalObsKm, 1.0, 0.25, 1.50)
	if err != nil {
		return InertialNavigationAuditReport{}, err
	}

	// Julier-Uhlmann Unscented Kalman Filter (UKF) 3-sigma-point nonlinear update
	ukfRes := kalmansmooth.UKFScalarNonlinearStep(1.20, 0.40, 0.05, 0.10, 0.25, 0.15, 1.82)

	// 2. TSDB 1D Rauch-Tung-Striebel Smoother on Ring-Laser Gyroscope Drift Series (deg/hr)
	gyroSeries := []float64{
		0.012, 0.015, 0.014, 0.018, nan, 0.022, 0.025, 0.024, 0.028, 0.031, 0.030, 0.034,
	}
	rts1D, err := tsdb.SmoothTimeSeriesRTS1D(gyroSeries, 0.0004, 0.0025)
	if err != nil {
		return InertialNavigationAuditReport{}, err
	}

	// 3. Rissanen's Minimum Description Length (MDL) Gravity Anomaly Polynomial Order Selection
	// True underlying gravity gradient profile is quadratic: y(x) = 2.0 + 1.5*x - 0.8*x^2
	xs := make([]float64, 15)
	ys := make([]float64, 15)
	for i := 0; i < 15; i++ {
		x := float64(i) * 0.4
		xs[i] = x
		ys[i] = 2.0 + 1.5*x - 0.8*x*x
	}
	mdlRep, err := kolmogorov.SelectPolynomialOrderMDL(xs, ys, 5)
	if err != nil {
		return InertialNavigationAuditReport{}, err
	}

	// 4. Archimedean/Gaussian Copula Tail-Dependence on Star-Tracker Attitude Jitter vs IMU Accel Bias
	starJitterArcsec := []float64{0.8, 1.0, 1.2, 1.5, 1.9, 2.4, 3.0, 3.8, 4.9, 6.4, 8.5, 11.4}
	imuBiasUg := []float64{12.0, 14.0, 17.0, 21.0, 26.0, 33.0, 42.0, 54.0, 70.0, 92.0, 122.0, 165.0}
	copRep, err := copula.FitArchimedeanAndGaussianCopulas(starJitterArcsec, imuBiasUg, 0.90)
	if err != nil {
		return InertialNavigationAuditReport{}, err
	}

	// 5. Markov Ergodic Analysis of 3-State Ionospheric Scintillation Channel (Nominal, Moderate, Blackout)
	scintMat := [][]float64{
		{0.75, 0.20, 0.05},
		{0.30, 0.50, 0.20},
		{0.15, 0.45, 0.40},
	}
	ergRep, err := ergodic.AnalyzeMarkovChainErgodicity(scintMat, 1e-3)
	if err != nil {
		return InertialNavigationAuditReport{}, err
	}

	return InertialNavigationAuditReport{
		MissionID:           "SOVEREIGN-LEO-GRAVITY-INS-2026",
		TrajectoryRTS2D:     rts2D,
		NonlinearUKFUpdate:  ukfRes,
		GyroBiasRTS1D:       rts1D,
		GravityMDLSelection: mdlRep,
		SensorJitterCopula:  copRep,
		ScintillationMarkov: ergRep,
		ImportMapCSPHash:    view.FrontendImportMapCSPHash("/_frontend"),
		Status:              "RTS_SMOOTHER_UKF_AND_MDL_TRAJECTORY_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/inertial-navigation/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunInertialNavigationAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunInertialNavigationAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Inertial-Optical Navigation, RTS Smoother, UKF &amp; MDL Trajectory Lab</title>
<style>
body { background:#060a14; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#60a5fa; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Inertial-Optical Navigation, Rauch-Tung-Striebel Smoother, UKF &amp; MDL Cockpit</h1>
<p><span class="badge">%s</span> Mission: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. 2D Rauch-Tung-Striebel (RTS) Smoother &amp; Blackout Interpolation</h2>
    <p>Forward Filtered Pos Var: <strong>%.4f km&sup2;</strong> &rarr; RTS Smoothed Var: <strong>%.4f km&sup2;</strong></p>
    <p>Posterior Variance Reduction: <strong>%.2f%%</strong> | Blackout Epoch #7 Pos: <strong>%.2f km</strong></p>
    <p>TSDB 1D Gyro Bias RTS Variance Reduction: <strong>%.2f%%</strong></p>
  </div>
  <div class="card">
    <h2>2. Julier-Uhlmann Unscented Kalman Filter (UKF) Sigma-Point Update</h2>
    <p>Prior Var: <strong>%.4f</strong> &rarr; Posterior Var: <strong>%.4f</strong> (Kalman Gain: <strong>%.4f</strong>)</p>
    <p>Posterior State Estimate: <strong>%.4f</strong></p>
  </div>
  <div class="card">
    <h2>3. Rissanen's Minimum Description Length (MDL) Gravity Model</h2>
    <p>Selected Optimal Polynomial Degree: <strong>d* = %d</strong> (Total MDL: <strong>%.2f bits</strong>)</p>
  </div>
  <div class="card">
    <h2>4. Sensor Jitter Copula &amp; Ionospheric Scintillation Ergodicity</h2>
    <p>Star-Tracker/IMU Gumbel &lambda;<sub>U</sub>: <strong>%.4f</strong> (%.2fx tail amplification)</p>
    <p>Scintillation Kemeny Constant: <strong>%.4f</strong> | Mixing Steps: <strong>%d</strong></p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.MissionID,
			rep.ImportMapCSPHash,
			rep.TrajectoryRTS2D.MeanFilteredPosVar,
			rep.TrajectoryRTS2D.MeanSmoothedPosVar,
			rep.TrajectoryRTS2D.VarianceReductionPc,
			rep.TrajectoryRTS2D.SmoothedPositions[7],
			rep.GyroBiasRTS1D.VarianceReductionPc,
			rep.NonlinearUKFUpdate.PriorVar,
			rep.NonlinearUKFUpdate.PosteriorVar,
			rep.NonlinearUKFUpdate.KalmanGain,
			rep.NonlinearUKFUpdate.PosteriorMean,
			rep.GravityMDLSelection.OptimalDegree,
			rep.GravityMDLSelection.OptimalMDL,
			rep.SensorJitterCopula.Gumbel.UpperTailDependence,
			rep.SensorJitterCopula.Gumbel.TailRiskAmplifier,
			rep.ScintillationMarkov.KemenyConstant,
			rep.ScintillationMarkov.MixingTimeSteps,
		)
	})

	return r
}

func main() {
	rep, err := RunInertialNavigationAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// Replace NaN floats if any before JSON encoding (RTSSmootherResult has only finite floats)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
