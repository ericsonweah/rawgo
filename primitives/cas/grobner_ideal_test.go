package cas

import "testing"

func TestVerifyPolynomialIdealMembershipBuchberger(t *testing.T) {
	f1 := []GrobnerTerm{{1, []int{2, 0}}, {1, []int{0, 1}}, {-1, []int{0, 0}}}
	f2 := []GrobnerTerm{{1, []int{1, 0}}, {-1, []int{0, 2}}}
	cand := []GrobnerTerm{{1, []int{2, 0}}, {-1, []int{0, 4}}}
	rep, err := VerifyPolynomialIdealMembershipBuchberger(2, [][]GrobnerTerm{f1, f2}, cand)
	if err != nil {
		t.Fatalf("VerifyPolynomialIdealMembershipBuchberger failed: %v", err)
	}
	if !rep.InIdeal || len(rep.RemainderTerms) != 0 {
		t.Fatalf("expected candidate in ideal, got %+v", rep)
	}
}
