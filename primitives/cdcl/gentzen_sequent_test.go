package cdcl

import "testing"

func TestProveSequentAndCraigInterpolantCompanion(t *testing.T) {
	p, q, r, s, u := SeqAtom("P"), SeqAtom("Q"), SeqAtom("R"), SeqAtom("S"), SeqAtom("U")
	a := SeqAnd(SeqAnd(p, SeqImp(p, SeqAnd(q, r))), SeqOr(s, SeqNot(s)))
	b := SeqAnd(SeqOr(q, u), SeqImp(r, q))

	rep, err := ProveSequentAndCraigInterpolant(a, b, "LK")
	if err != nil {
		t.Fatalf("ProveSequentAndCraigInterpolant LK failed: %v", err)
	}
	if !rep.Provable || !rep.CraigInterpolantVocabularyVerified || !rep.CDCLRefutationCrossVerified {
		t.Fatalf("unexpected LK Craig interpolation report: %+v", rep)
	}

	// Peirce's Law ((P -> Q) -> P) -> P is LK-provable and LJ-unprovable
	peirce := SeqImp(SeqImp(SeqImp(p, q), p), p)
	lkPeirce, err := ProveSequentAndCraigInterpolant(SeqTop(), peirce, "LK")
	if err != nil || !lkPeirce.Provable || !lkPeirce.CDCLRefutationCrossVerified {
		t.Fatalf("expected Peirce LK provable, got %+v err=%v", lkPeirce, err)
	}
	ljPeirce, err := ProveSequentAndCraigInterpolant(SeqTop(), peirce, "LJ")
	if err != nil || ljPeirce.Provable {
		t.Fatalf("expected Peirce LJ unprovable, got %+v err=%v", ljPeirce, err)
	}
}
