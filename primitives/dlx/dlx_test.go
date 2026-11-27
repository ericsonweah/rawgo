package dlx

import "testing"

func TestKnuthExactCover6x7AndShidokuUniqueness(t *testing.T) {
	res, err := Solve(BuildKnuthExactCover6x7Benchmark())
	if err != nil {
		t.Fatalf("Solve Knuth 6x7: %v", err)
	}
	if !res.Satisfiable || !res.UniqueSolution || res.SolutionCount != 1 || !res.CertificateVerified {
		t.Fatalf("unexpected Knuth 6x7 result: %+v", res)
	}
	want := []string{"R1_CEF", "R4_AD", "R5_BG"}
	got := res.Solutions[0].OptionIDs
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("expected unique cover %v, got %v", want, got)
	}

	shidoku, err := Solve(BuildSudoku4x4ShidokuExactCoverBenchmark())
	if err != nil {
		t.Fatalf("Solve Shidoku 4x4: %v", err)
	}
	if !shidoku.Satisfiable || !shidoku.UniqueSolution || shidoku.SolutionCount != 1 || !shidoku.CertificateVerified {
		t.Fatalf("expected unique verified 4x4 Shidoku solution, got %+v", shidoku)
	}
	if len(shidoku.Solutions[0].OptionIndices) != 16 {
		t.Fatalf("expected 16 cell placements, got %d", len(shidoku.Solutions[0].OptionIndices))
	}
}

func TestNQueens8AlgorithmCAndColoredSecondaryItems(t *testing.T) {
	queens, err := Solve(BuildNQueens8AlgorithmCBenchmark())
	if err != nil {
		t.Fatalf("Solve 8-Queens: %v", err)
	}
	if !queens.Satisfiable || queens.SolutionCount != 92 || !queens.AllSolutionsEnumerated || !queens.CertificateVerified {
		t.Fatalf("expected 92 verified 8-Queens solutions, got count=%d all=%v cert=%v", queens.SolutionCount, queens.AllSolutionsEnumerated, queens.CertificateVerified)
	}

	// Test Algorithm C colored secondary constraint:
	// Two primary items (0, 1) and one secondary item (2) that requires matching color across options!
	coloredReq := Request{
		Name:         "algorithm-c-color-consistency",
		NumPrimary:   2,
		NumSecondary: 1,
		Options: []OptionRow{
			{ID: "A-red", Items: []ItemEntry{{Column: 0}, {Column: 2, Color: 1}}},
			{ID: "B-blue", Items: []ItemEntry{{Column: 1}, {Column: 2, Color: 2}}},
			{ID: "B-red", Items: []ItemEntry{{Column: 1}, {Column: 2, Color: 1}}},
		},
	}
	cRes, err := Solve(coloredReq)
	if err != nil {
		t.Fatalf("Solve colored secondary: %v", err)
	}
	if !cRes.UniqueSolution || cRes.SolutionCount != 1 || !cRes.CertificateVerified {
		t.Fatalf("expected unique color-compatible solution {A-red, B-red}, got %+v", cRes)
	}
	if cRes.Solutions[0].OptionIDs[0] != "A-red" || cRes.Solutions[0].OptionIDs[1] != "B-red" {
		t.Fatalf("unexpected colored solution %v", cRes.Solutions[0].OptionIDs)
	}
}
