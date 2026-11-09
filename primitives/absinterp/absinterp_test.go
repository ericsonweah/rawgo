package absinterp

import (
	"testing"
)

func TestIntervalDomainDBMClosureAndWideningNarrowingFixpoint(t *testing.T) {
	// 1. Interval arithmetic & division-by-zero detection
	a := NewInterval(2, 5)
	b := NewInterval(-3, 4)
	sum := a.Add(b)
	if sum.Low != -1 || sum.High != 9 {
		t.Fatalf("expected sum [-1, 9], got %s", sum)
	}
	prod := a.Mul(b)
	if prod.Low != -15 || prod.High != 20 {
		t.Fatalf("expected prod [-15, 20], got %s", prod)
	}
	if _, err := a.Div(b); err != ErrPotentialDivByZero {
		t.Fatalf("expected ErrPotentialDivByZero when dividing by [-3, 4], got %v", err)
	}
	q, err := NewInterval(10, 20).Div(NewInterval(2, 5))
	if err != nil || q.Low != 2 || q.High != 10 {
		t.Fatalf("expected quotient [2, 10], got %s (err=%v)", q, err)
	}

	// 2. Relational Difference-Bound Matrix (DBM) Floyd-Warshall closure
	dbm := NewDBM([]string{"i", "j", "k"})
	dbm.SetIntervalBounds("i", NewInterval(0, 10))
	// j - i <= 3 and i - j <= -1  =>  i + 1 <= j <= i + 3
	dbm.AddDiffConstraint("j", "i", 3)
	dbm.AddDiffConstraint("i", "j", -1)
	// k - j <= 2 and j - k <= -2  =>  k == j + 2
	dbm.AddDiffConstraint("k", "j", 2)
	dbm.AddDiffConstraint("j", "k", -2)
	if !dbm.CloseFloydWarshall() {
		t.Fatalf("expected consistent DBM")
	}
	kIv := dbm.ExtractInterval("k")
	if kIv.Low != 3 || kIv.High != 15 {
		t.Fatalf("expected transitive DBM interval for k to be [3, 15], got %s", kIv)
	}
	if dbm.MaxDiff("k", "i") != 5 {
		t.Fatalf("expected k - i <= 5, got %d", dbm.MaxDiff("k", "i"))
	}

	// Negative cycle detection: k - i <= 1 contradicts i - k <= -3
	inconsistent := dbm.Clone()
	inconsistent.AddDiffConstraint("k", "i", 1)
	if inconsistent.CloseFloydWarshall() {
		t.Fatalf("expected inconsistent DBM on negative cycle")
	}

	// 3. Widening & Narrowing loop fixpoint verification
	safeReport := AnalyzeLoopFixpoint(LoopAnalysisSpec{
		IndexVar:       "i",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 100,
		StepLow:        1,
		StepHigh:       1,
		AuxVars: map[string]AffineTransfer{
			"write_ptr": {InitLow: 4, InitHigh: 4, Scale: 1, Offset: 4},
		},
		ArrayLengths: map[string]int64{
			"buf": 104,
		},
		AccessOffsets: map[string]int64{
			"buf": 4,
		},
	})
	if !safeReport.ArrayBoundsSafe {
		t.Fatalf("expected safe array bounds for buf[104] at i+4 (i in [0,99]), got violations: %v", safeReport.Violations)
	}
	bodyI := safeReport.LoopBodyInvariant["i"]
	if bodyI.Low != 0 || bodyI.High != 99 {
		t.Fatalf("expected narrowed loop body invariant i in [0, 99], got %s", bodyI)
	}
	exitI := safeReport.LoopExitInvariant["i"]
	if exitI.Low != 100 || exitI.High != 100 {
		t.Fatalf("expected loop exit invariant i in [100, 100], got %s", exitI)
	}

	// Out-of-bounds detection when buffer is too small (length 102 < max index 103)
	unsafeReport := AnalyzeLoopFixpoint(LoopAnalysisSpec{
		IndexVar:       "i",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 100,
		StepLow:        1,
		StepHigh:       1,
		ArrayLengths:   map[string]int64{"buf": 102},
		AccessOffsets:  map[string]int64{"buf": 4},
	})
	if unsafeReport.ArrayBoundsSafe || len(unsafeReport.Violations) == 0 {
		t.Fatalf("expected out-of-bounds violation for buf[102] accessed at i+4")
	}
}
