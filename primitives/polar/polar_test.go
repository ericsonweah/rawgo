package polar

import "testing"

func TestArikanPolarizationAndTalVardyCASCLBeatsGreedySC(t *testing.T) {
	spec := Build5GControlChannelCASCLBenchmark()
	res, err := Run(spec)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.SCDecodedOK {
		t.Fatalf("expected benchmark frame to trigger an early-leaf error in L=1 SC so L=8 CA-SCL gain is proven")
	}
	if !res.CASCLDecodedOK || !res.CASCLCRCPassed {
		t.Fatalf("expected L=8 Tal-Vardy CA-SCL to recover exact payload with CRC pass, got %+v", res)
	}
	if !res.PolarizationConservationVerified || !res.GeneratorInvolutionVerified ||
		!res.PathMetricExactLikelihoodVerified || !res.MatchesMaximumLikelihoodVerified {
		t.Fatalf("expected all 4 Polar formal certificates to hold, got %+v", res)
	}
}

func TestChannelPolarizationBimodalConvergenceAtN1024(t *testing.T) {
	z, err := ComputeBhattacharyyaZ(1024, 0.40)
	if err != nil {
		t.Fatalf("ComputeBhattacharyyaZ(1024) failed: %v", err)
	}
	extreme := 0
	sumCap := 0.0
	for _, zi := range z {
		sumCap += (1.0 - zi)
		if zi < 0.01 || zi > 0.99 {
			extreme++
		}
	}
	// Arikan's Polarization Theorem: at N=1024, >75% of synthetic channels have polarized into <0.01 or >0.99,
	// while average symmetric capacity is conserved identically at 1 - 0.40 = 0.60!
	if extreme < 750 {
		t.Fatalf("expected >= 750/1024 channels polarized into <0.01 or >0.99, got %d", extreme)
	}
	if diff := sumCap/1024.0 - 0.60; diff < -1e-12 || diff > 1e-12 {
		t.Fatalf("capacity conservation violated: got %g, want 0.60", sumCap/1024.0)
	}
}
