package csa

import "testing"

func TestBuildCSASAISLinearInducedSortingMatchesCSA(t *testing.T) {
	corpus := []byte("abaababaabaab|ACGTACGTACGT|abaababaabaab")
	fastCSA, rep := BuildCSASAIS(corpus, 4)
	if !rep.StrictLexicographicAndLCPVerified || rep.RecursionDepth < 1 {
		t.Fatalf("expected verified recursive SA-IS report, got %+v", rep)
	}
	refCSA := BuildCSA(corpus, 4)
	for i := range refCSA.LCP {
		if fastCSA.LookupSA(i) != refCSA.LookupSA(i) || fastCSA.LCP[i] != refCSA.LCP[i] {
			t.Fatalf("SA/LCP mismatch at rank %d: SAIS=(%d,%d) ref=(%d,%d)", i, fastCSA.LookupSA(i), fastCSA.LCP[i], refCSA.LookupSA(i), refCSA.LCP[i])
		}
	}
	hits := fastCSA.SearchPattern([]byte("abaababa"))
	if len(hits) < 2 {
		t.Fatalf("expected >=2 pattern hits via SA-IS CSA, got %v", hits)
	}
}
