package dmd

import (
	"math"
	"testing"
)

func TestComputeDMDSpatiotemporalKoopmanModes(t *testing.T) {
	// Construct a 2-mode spatiotemporal signal:
	// f(x, t) = u1(x) * exp(gamma1 * t) * cos(omega1 * t) + u2(x) * exp(gamma2 * t) * sin(omega2 * t)
	// Or pure oscillatory rank-2 system:
	// z(t) = [cos(omega * t), sin(omega * t), 0.5*cos(omega * t), -0.5*sin(omega * t)]^T
	omega := 2.0 * math.Pi * 1.5 // 1.5 Hz
	dt := 0.05
	nStates := 6
	mSteps := 25

	snapshots := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		snapshots[i] = make([]float64, mSteps)
	}
	for step := 0; step < mSteps; step++ {
		tm := float64(step) * dt
		decay := math.Exp(-0.1 * tm)
		c := decay * math.Cos(omega*tm)
		s := decay * math.Sin(omega*tm)
		for i := 0; i < nStates; i++ {
			kx := float64(i+1) * 0.4
			snapshots[i][step] = math.Cos(kx)*c + math.Sin(kx)*s
		}
	}

	res, err := ComputeDMD(DMDRequest{
		Snapshots:  snapshots,
		Dt:         dt,
		TargetRank: 2,
	})
	if err != nil {
		t.Fatalf("ComputeDMD failed: %v", err)
	}
	if res.TruncationRank != 2 || len(res.Modes) != 2 {
		t.Fatalf("expected rank 2 and 2 DMD modes, got rank=%d modes=%d", res.TruncationRank, len(res.Modes))
	}
	if !res.SpectralInvariantsValid {
		t.Fatalf("expected SpectralInvariantsValid=true, got orthoErr=%e maxResidual=%e",
			res.OrthonormalityError, res.MaxEigenResidualL2)
	}
	if res.RelativeReconstructionL2 > 1e-10 {
		t.Fatalf("expected near-exact rank-2 reconstruction error < 1e-10, got %e", res.RelativeReconstructionL2)
	}

	// Verify continuous-time growth rate (-0.1) and frequency (|f| = 1.5 Hz)
	for _, m := range res.Modes {
		if math.Abs(m.GrowthRate-(-0.1)) > 1e-6 {
			t.Fatalf("expected growth rate -0.1, got %f", m.GrowthRate)
		}
		if math.Abs(math.Abs(m.FrequencyHz)-1.5) > 1e-6 {
			t.Fatalf("expected |FrequencyHz| = 1.5 Hz, got %f", m.FrequencyHz)
		}
	}
}
