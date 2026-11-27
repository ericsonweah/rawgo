package automata

import "testing"

func TestFactorizeLyndonAndNecklace(t *testing.T) {
	rep := FactorizeLyndonAndNecklace("bbababaab")
	if !rep.ChenFoxLyndonUniqueVerified || !rep.BoothDuvalRotationVerified {
		t.Fatalf("verification failed: %+v", rep)
	}
	if rep.CanonicalNecklace != "aabbbabab" || rep.MinimalRotationOffset != 6 {
		t.Fatalf("unexpected canonical necklace: offset=%d canon=%q", rep.MinimalRotationOffset, rep.CanonicalNecklace)
	}
}
