package kalmanukf

import (
	"encoding/json"
	"testing"
)

func TestKalmanUKFAllRegimes(t *testing.T) {
	repCert, err := RunKalmanUKFEstimator(PresetKalmanUKFSpec("certified_ukf_nonlinear_sigma_solvent", "test-ukf-cert"))
	if err != nil {
		t.Fatalf("certified RunKalmanUKFEstimator failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_UKF_SIGMA_POSTERIOR_SOLVENT" || !repCert.GateSolvent {
		t.Fatalf("expected CERTIFIED_UKF_SIGMA_POSTERIOR_SOLVENT, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.CovarianceSPDVerified || !repCert.NISConsistencyVerified {
		t.Fatalf("expected Cholesky SPD covariance and NIS consistency: %+v", repCert)
	}

	repWarn, err := RunKalmanUKFEstimator(PresetKalmanUKFSpec("convex_surge_knee_near_ceiling_warn", "test-ukf-warn"))
	if err != nil {
		t.Fatalf("warn RunKalmanUKFEstimator failed: %v", err)
	}
	if repWarn.Verdict != "WARN_NONLINEAR_CURVATURE_SPEND_NEAR_CAP" || !repWarn.GateSolvent {
		t.Fatalf("expected WARN_NONLINEAR_CURVATURE_SPEND_NEAR_CAP, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := RunKalmanUKFEstimator(PresetKalmanUKFSpec("runaway_exponential_egress_ceiling_breach", "test-ukf-bad"))
	if err != nil {
		t.Fatalf("breach RunKalmanUKFEstimator failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_UKF_POSTERIOR_CEILING_OR_DIVERGENCE" || repBad.GateSolvent {
		t.Fatalf("expected VIOLATED_UKF_POSTERIOR_CEILING_OR_DIVERGENCE & !GateSolvent, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*KalmanUKFReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
