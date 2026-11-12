package control

import "testing"

func TestSolveSylvesterBartelsStewartCompanion(t *testing.T) {
	a := [][]float64{
		{-0.8, 2.2, 0.3},
		{-2.2, -0.8, 0.1},
		{0.2, -0.4, -1.5},
	}
	b := [][]float64{
		{1.4, 1.9},
		{-1.9, 1.4},
	}
	c := [][]float64{
		{1.0, -2.0},
		{0.5, 1.5},
		{-1.2, 0.8},
	}
	contRep, err := SolveSylvesterBartelsStewart("continuous", a, b, c)
	if err != nil {
		t.Fatalf("SolveSylvesterBartelsStewart continuous failed: %v", err)
	}
	if !contRep.SchurOrthogonalityVerified || !contRep.SylvesterResidualVerified || !contRep.PositiveSeparationVerified {
		t.Fatalf("unexpected continuous companion report: %+v", contRep)
	}

	aDisc := [][]float64{
		{0.5, 0.4},
		{-0.4, 0.5},
	}
	bDisc := [][]float64{
		{0.3, -0.5},
		{0.5, 0.3},
	}
	cDisc := [][]float64{
		{1.2, -0.7},
		{0.4, 1.8},
	}
	discRep, err := SolveSylvesterBartelsStewart("discrete", aDisc, bDisc, cDisc)
	if err != nil {
		t.Fatalf("SolveSylvesterBartelsStewart discrete failed: %v", err)
	}
	if !discRep.SchurOrthogonalityVerified || !discRep.SylvesterResidualVerified || !discRep.PositiveSeparationVerified {
		t.Fatalf("unexpected discrete companion report: %+v", discRep)
	}
}
