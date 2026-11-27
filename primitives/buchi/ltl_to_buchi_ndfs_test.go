package buchi

import (
	"errors"
	"sync"
	"testing"
)

func TestLTLFormulaParserIffAndNNF(t *testing.T) {
	formulaStr := "G ((submitted && !cancelled) -> (pending U (settled <-> !refunded_only)))"
	ast, err := ParseLTL(formulaStr)
	if err != nil {
		t.Fatalf("ParseLTL failed: %v", err)
	}
	if ast.OpKind() != LTLOpRelease {
		t.Fatalf("expected outer G (...) to desugar to Release (false R ...), got %s", ast.OpKind())
	}
	if ast.IsNNF() {
		t.Fatalf("expected raw AST containing -> and <-> not to be in NNF yet")
	}
	nnf := ast.NNF()
	negNNF := ast.NegateNNF()
	if !nnf.IsNNF() || !negNNF.IsNNF() {
		t.Fatalf("expected NNF() and NegateNNF() to be strictly in NNF")
	}

	// Programmatic AST construction check: F p == (true U p) and G q == (false R q)
	prog := LTLImplies(
		LTLIff(LTLAtom("p"), LTLNext(LTLAtom("q"))),
		LTLAnd(LTLEventually(LTLAtom("r")), LTLGlobally(LTLNot(LTLAtom("err")))),
	)
	if !prog.NNF().IsNNF() {
		t.Fatalf("expected programmatic LTLFormula.NNF() to be in NNF")
	}

	// Semantic equivalence between EvaluateLTLOnLasso and AcceptsLasso(LTLToBuchi(f)) on <-> and R/U:
	fIff, err := ParseLTL("G (a <-> X b)")
	if err != nil {
		t.Fatal(err)
	}
	nbaIff := LTLToBuchi(fIff)
	labels := map[string]map[string]bool{
		"s0": {"a": true},
		"s1": {"b": true},
		"s2": {"a": true, "b": true},
		"s3": {},
	}
	// Trace s0 -> s1 -> s0 -> s1... :
	// t=0(s0): a=T, X b = b(s1)=T => T<->T = T
	// t=1(s1): a=F, X b = b(s0)=F => F<->F = T
	if !EvaluateLTLOnLasso(fIff, labels, nil, []string{"s0", "s1"}) ||
		!AcceptsLasso(nbaIff, labels, nil, []string{"s0", "s1"}) {
		t.Fatalf("expected G(a <-> X b) to hold and be accepted on (s0, s1)^omega")
	}
	// Trace s0 -> s3 -> s0 -> s3... : t=0 has a=T, X b = b(s3)=F => violates a <-> X b!
	if EvaluateLTLOnLasso(fIff, labels, nil, []string{"s0", "s3"}) ||
		AcceptsLasso(nbaIff, labels, nil, []string{"s0", "s3"}) {
		t.Fatalf("expected G(a <-> X b) to be rejected on (s0, s3)^omega")
	}
}

func TestGPVWTableauAndCountingTrackDegeneralization(t *testing.T) {
	// Multi-Until fairness formula: G F grant1 && G F grant2 (2 distinct Until subformulas!)
	ast, err := ParseLTL("G F grant1 && G F grant2")
	if err != nil {
		t.Fatal(err)
	}
	gba := BuildGPVWTableau(ast)
	if gba.NumAcceptanceSets != 2 || len(gba.UntilObligations) != 2 {
		t.Fatalf("expected 2 GBA acceptance sets for G F grant1 && G F grant2, got %d (%v)",
			gba.NumAcceptanceSets, gba.UntilObligations)
	}
	nba := DegeneralizeGBA(gba)
	if nba.Stats.AcceptingStates == 0 {
		t.Fatalf("expected >= 1 accepting NBA state after track degeneralization, got %+v", nba.Stats)
	}

	labels := map[string]map[string]bool{
		"only1": {"grant1": true},
		"only2": {"grant2": true},
		"idle":  {},
	}
	// Postponing grant2 forever MUST be rejected:
	if AcceptsLasso(nba, labels, []string{"idle"}, []string{"only1"}) {
		t.Fatalf("expected (only1)^omega to be rejected when grant2 never holds")
	}
	// Postponing grant1 forever MUST be rejected:
	if AcceptsLasso(nba, labels, []string{"idle"}, []string{"only2"}) {
		t.Fatalf("expected (only2)^omega to be rejected when grant1 never holds")
	}
	// Alternating only1 -> idle -> only2 -> idle MUST be accepted across counting tracks 0 -> 1 -> 0:
	if !AcceptsLasso(nba, labels, []string{"idle"}, []string{"only1", "idle", "only2", "idle"}) {
		t.Fatalf("expected alternating grant1/grant2 cycle to be accepted by degeneralized NBA")
	}
}

func TestSettlementLivenessSuiteAndLassoTamperRejection(t *testing.T) {
	rep, err := VerifySettlementLivenessSuite()
	if err != nil {
		t.Fatalf("VerifySettlementLivenessSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all settlement protocol checks to pass, got %+v", rep)
	}
	lasso := rep.UnfairStarvationLasso
	if lasso == nil || len(lasso.Cycle) == 0 {
		t.Fatalf("expected non-empty starvation lasso counterexample on unfair settlement protocol")
	}
	if !lasso.ValidPathOnModel || !lasso.AcceptedByNegBuchi || !lasso.ViolatesSpecification {
		t.Fatalf("expected fully verified starvation lasso, got %+v", lasso)
	}

	// Verify tamper detection on VerifyLassoCounterexample:
	unfairModel := BuildUnfairSettlementProtocolModel()
	ast, _ := ParseLTL("G(submitted -> F(settled || refunded))")
	negNBA := LTLToBuchi(ast.NegateNNF())

	// 1. Broken closing transition in cycle must fail with ErrLassoVerificationFailed:
	badEdgeLasso := *lasso
	badEdgeLasso.Cycle = []string{"retry_1", "settled"} // settled does NOT transition back to retry_1!
	if err := VerifyLassoCounterexample(unfairModel, ast, negNBA, &badEdgeLasso); !errors.Is(err, ErrLassoVerificationFailed) {
		t.Fatalf("expected ErrLassoVerificationFailed on non-closing cycle, got %v", err)
	}

	// 2. Valid Kripke path that satisfies the specification (idle -> submitted -> settled^omega) MUST fail violation check!
	satPathLasso := LassoCounterexample{
		Prefix:              []string{"idle", "submitted"},
		Cycle:               []string{"settled"},
		AcceptingCycleIndex: 0,
	}
	if err := VerifyLassoCounterexample(unfairModel, ast, negNBA, &satPathLasso); !errors.Is(err, ErrLassoVerificationFailed) {
		t.Fatalf("expected ErrLassoVerificationFailed on specification-satisfying lasso, got %v", err)
	}
}

func TestBuchiNDFSConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifySettlementLivenessSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("VerifySettlementLivenessSuite failed under concurrency")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent buchi NDFS failure: %v", err)
	}
}

func BenchmarkLTLToBuchiTableau(b *testing.B) {
	ast, err := ParseLTL("(G F retry_attempt -> G F settled) -> G(submitted -> F(settled || refunded))")
	if err != nil {
		b.Fatal(err)
	}
	neg := ast.NegateNNF()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		nba := LTLToBuchi(neg)
		if nba.Stats.NBAStates == 0 {
			b.Fatal("unexpected empty NBA")
		}
	}
}

func BenchmarkModelCheckLTLSettlementSuite(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifySettlementLivenessSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("VerifySettlementLivenessSuite failed: err=%v rep=%+v", err, rep)
		}
	}
}
