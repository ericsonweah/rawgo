package fmindex

import "testing"

func TestBuildSAISBWTAndCompressCompanion(t *testing.T) {
	corpus := []byte("mississippi_bananabanana_abracadabra_mississippi_bananabanana_abracadabra_mississippi_bananabanana_abracadabra_mississippi_bananabanana_abracadabra")
	rep, err := BuildSAISBWTAndCompress(corpus)
	if err != nil {
		t.Fatalf("BuildSAISBWTAndCompress failed: %v", err)
	}
	if !rep.SAISOrderVerified || !rep.LFBijectionVerified || !rep.ExactLosslessInversionVerified || rep.CompressionRatio >= 0.65 {
		t.Fatalf("unexpected SA-IS BWT report: %+v", rep)
	}
}
