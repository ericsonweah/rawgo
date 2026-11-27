package control

import "testing"

func TestCertifyContinuousLyapunovStability(t *testing.T) {
	cert, err := CertifyContinuousLyapunovStability([][]float64{
		{0, 1},
		{-2, -3},
	})
	if err != nil {
		t.Fatalf("CertifyContinuousLyapunovStability failed: %v", err)
	}
	if !cert.HurwitzStable || !cert.PositiveDefinite || cert.ResidualFrobeniusNorm > 1e-11 {
		t.Fatalf("expected Hurwitz stable certificate, got %+v", cert)
	}
}
