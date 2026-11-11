package solver

import "testing"

func TestSolveExactCoverDLXCompanion(t *testing.T) {
	cols := func(cs ...int) []DLXItemEntry {
		out := make([]DLXItemEntry, len(cs))
		for i, c := range cs {
			out[i] = DLXItemEntry{Column: c}
		}
		return out
	}
	res, err := SolveExactCoverDLX(DLXExactCoverRequest{
		NumPrimary: 7,
		Options: []DLXOptionRow{
			{ID: "R1_CEF", Items: cols(2, 4, 5)},
			{ID: "R2_ADG", Items: cols(0, 3, 6)},
			{ID: "R3_BCF", Items: cols(1, 2, 5)},
			{ID: "R4_AD", Items: cols(0, 3)},
			{ID: "R5_BG", Items: cols(1, 6)},
			{ID: "R6_DEG", Items: cols(3, 4, 6)},
		},
	})
	if err != nil {
		t.Fatalf("SolveExactCoverDLX: %v", err)
	}
	if !res.Satisfiable || !res.UniqueSolution || res.SolutionCount != 1 || !res.CertificateVerified {
		t.Fatalf("unexpected companion DLX result: %+v", res)
	}
}
