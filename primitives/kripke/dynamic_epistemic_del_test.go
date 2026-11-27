package kripke

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestDELSuiteMooreParadoxMuddyChildrenAndBMS(t *testing.T) {
	rep, err := VerifyDELAndActionModelSuite()
	if err != nil {
		t.Fatalf("VerifyDELAndActionModelSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.4.0 DEL & BMS checks to pass, got %+v", rep)
	}

	// 1. Moore's Paradox checks
	if !rep.MooreParadox.InitialMooreHoldsAtW0 ||
		!rep.MooreParadox.PostUpdateAliceKnowsP ||
		rep.MooreParadox.PostUpdateMooreHoldsAtW0 ||
		!rep.MooreParadox.NegAfterAnnounceMooreHolds ||
		!rep.MooreParadox.UnsuccessfulUpdateVerified {
		t.Fatalf("unexpected Moore's Paradox results: %+v", rep.MooreParadox)
	}

	// 2. Muddy Children exact Pascal-triangle surviving world counts:
	//    (n=3, k=2): [7, 4]
	//    (n=4, k=3): [15, 11, 5]
	//    (n=4, k=4): [15, 11, 5, 1]
	if !reflect.DeepEqual(rep.Muddy3_2.SurvivingWorldsPerRound, []int{7, 4}) ||
		!reflect.DeepEqual(rep.Muddy3_2.MuddyKnowCountPerRound, []int{0, 2}) ||
		!rep.Muddy3_2.CommonKnowledgeAchieved {
		t.Fatalf("unexpected MuddyChildren(3,2) report: %+v", rep.Muddy3_2)
	}
	if !reflect.DeepEqual(rep.Muddy4_3.SurvivingWorldsPerRound, []int{15, 11, 5}) ||
		!reflect.DeepEqual(rep.Muddy4_3.MuddyKnowCountPerRound, []int{0, 0, 3}) ||
		!rep.Muddy4_3.CommonKnowledgeAchieved {
		t.Fatalf("unexpected MuddyChildren(4,3) report: %+v", rep.Muddy4_3)
	}
	if !reflect.DeepEqual(rep.Muddy4_4.SurvivingWorldsPerRound, []int{15, 11, 5, 1}) ||
		!reflect.DeepEqual(rep.Muddy4_4.MuddyKnowCountPerRound, []int{0, 0, 0, 4}) ||
		!rep.Muddy4_4.CommonKnowledgeAchieved {
		t.Fatalf("unexpected MuddyChildren(4,4) report: %+v", rep.Muddy4_4)
	}

	// Additional cases: (n=3, k=1) immediate resolution at round 0, and (n=5, k=3): [31, 26, 16]
	mc31, err := SolveMuddyChildrenPAL(3, 1)
	if err != nil || !mc31.Solved || !reflect.DeepEqual(mc31.SurvivingWorldsPerRound, []int{7}) {
		t.Fatalf("unexpected MuddyChildren(3,1): err=%v rep=%+v", err, mc31)
	}
	mc53, err := SolveMuddyChildrenPAL(5, 3)
	if err != nil || !mc53.Solved || !reflect.DeepEqual(mc53.SurvivingWorldsPerRound, []int{31, 26, 16}) {
		t.Fatalf("unexpected MuddyChildren(5,3): err=%v rep=%+v", err, mc53)
	}

	// 3. PAL Diamond/Box Duality: <psi!>phi <-> ~[psi!]~phi across all worlds
	m := NewMultiAgentKripkeModel([]string{"alice", "bob"})
	m.AddWorld("w0", "p", "q")
	m.AddWorld("w1", "p")
	m.AddWorld("w2", "q")
	m.AddRelation("alice", "w0", "w1")
	m.AddRelation("bob", "w0", "w2")
	m.CloseS5()

	psi := Atom("p")
	phi := Implies(Knows("bob", Atom("q")), Possible("alice", Not(Atom("q"))))
	lhs := CanAnnounce(psi, phi)
	rhs := Not(AfterPublicAnnouncement(psi, Not(phi)))
	satL, err := EvalDELAll(m, lhs)
	if err != nil {
		t.Fatalf("EvalDELAll(CanAnnounce) failed: %v", err)
	}
	satR, err := EvalDELAll(m, rhs)
	if err != nil {
		t.Fatalf("EvalDELAll(dual AfterPublicAnnouncement) failed: %v", err)
	}
	if !reflect.DeepEqual(satL, satR) {
		t.Fatalf("PAL diamond/box duality mismatch: got %v vs %v", satL, satR)
	}
}

func TestBisimulationDepthSeparationAndBMSQuotientCompression(t *testing.T) {
	// 1. Two pointed models identical at depth 1 (same atoms at root & 1-step neighbors)
	//    but differing at depth 2 MUST be distinguished by multi-round partition refinement!
	m1 := NewMultiAgentKripkeModel([]string{"a"})
	m1.AddWorld("r1")
	m1.AddWorld("mid1")
	m1.AddWorld("leaf1", "win")
	m1.AddRelation("a", "r1", "mid1")
	m1.AddRelation("a", "mid1", "leaf1")

	m2 := NewMultiAgentKripkeModel([]string{"a"})
	m2.AddWorld("r2")
	m2.AddWorld("mid2")
	m2.AddWorld("leaf2") // missing "win" at depth 2!
	m2.AddRelation("a", "r2", "mid2")
	m2.AddRelation("a", "mid2", "leaf2")

	bisim, err := CheckPointedBisimulation(m1, "r1", m2, "r2")
	if err != nil {
		t.Fatalf("CheckPointedBisimulation failed: %v", err)
	}
	if bisim.Bisimilar || bisim.RefinementRounds < 3 {
		t.Fatalf("expected depth-2 difference to refute bisimulation over >=3 rounds, got %+v", bisim)
	}

	// 2. Repeated BMS private announcement of the SAME truth s to alice blows up raw product states
	//    (2 -> 3 -> 5 -> 9 worlds), while BisimulationQuotient compresses back to 3 canonical states!
	base := NewMultiAgentKripkeModel([]string{"alice", "bob"})
	base.AddWorld("w1", "s")
	base.AddWorld("w0")
	base.DesignatedWorld = "w1"
	base.AddRelation("alice", "w1", "w0")
	base.AddRelation("bob", "w1", "w0")
	base.CloseS5()

	priv := BuildPrivateAnnouncementAction(Atom("s"), []string{"alice"}, []string{"alice", "bob"})
	step1, err := ProductUpdateBMS(base, priv)
	if err != nil {
		t.Fatalf("step1 BMS failed: %v", err)
	}
	step2, err := ProductUpdateBMS(step1, priv)
	if err != nil {
		t.Fatalf("step2 BMS failed: %v", err)
	}
	step3, err := ProductUpdateBMS(step2, priv)
	if err != nil {
		t.Fatalf("step3 BMS failed: %v", err)
	}
	if len(step3.Worlds) != 9 {
		t.Fatalf("expected 9 raw product worlds after 3 private announcements, got %d", len(step3.Worlds))
	}

	quot, classOf, err := BisimulationQuotient(step3)
	if err != nil {
		t.Fatalf("BisimulationQuotient failed: %v", err)
	}
	if len(quot.Worlds) != 3 {
		t.Fatalf("expected bisimulation quotient to compress 9 redundant BMS worlds to 3, got %d", len(quot.Worlds))
	}
	pb, err := CheckPointedBisimulation(step3, step3.DesignatedWorld, quot, classOf[step3.DesignatedWorld])
	if err != nil || !pb.Bisimilar {
		t.Fatalf("expected (step3, w*) <-> (quotient, [w*]), got err=%v rep=%+v", err, pb)
	}
}

func TestDynamicJustificationFailClosedAndRaceSafety(t *testing.T) {
	// Fail-closed validation checks
	if _, err := SolveMuddyChildrenPAL(3, 0); !errors.Is(err, ErrDELInvalidModel) {
		t.Fatalf("expected ErrDELInvalidModel for kMuddy=0, got %v", err)
	}
	if _, err := SolveMuddyChildrenPAL(3, 4); !errors.Is(err, ErrDELInvalidModel) {
		t.Fatalf("expected ErrDELInvalidModel for kMuddy>nAgents, got %v", err)
	}
	emptyM := NewMultiAgentKripkeModel([]string{"alice"})
	emptyM.AddWorld("w0", "p")
	if _, err := EvalDELAt(emptyM, "missing_world", Atom("p")); !errors.Is(err, ErrDELUnknownWorld) {
		t.Fatalf("expected ErrDELUnknownWorld, got %v", err)
	}
	if _, err := EvalDELAt(emptyM, "w0", Knows("unknown_agent", Atom("p"))); !errors.Is(err, ErrDELInvalidFormula) {
		t.Fatalf("expected ErrDELInvalidFormula for unknown agent, got %v", err)
	}

	// Concurrent -race execution check
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifyDELAndActionModelSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("concurrent VerifyDELAndActionModelSuite failed check")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent DEL race test failed: %v", err)
	}
}

func BenchmarkDELMuddyChildrenAndBMSUpdate(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyDELAndActionModelSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("BenchmarkDELMuddyChildrenAndBMSUpdate failed: err=%v rep=%+v", err, rep)
		}
	}
}
