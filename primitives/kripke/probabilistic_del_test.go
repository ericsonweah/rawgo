package kripke

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func TestProbabilisticDELSuite(t *testing.T) {
	rep, err := VerifyProbabilisticDELSuite()
	if err != nil {
		t.Fatalf("VerifyProbabilisticDELSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected AllChecksPassed=true, got report: %+v", rep)
	}

	mh := rep.MontyHall
	if !mh.Verified {
		t.Fatalf("MontyHall PDEL verification failed: %+v", mh)
	}
	if math.Abs(mh.PlayerPosteriorCar3AtW3Open2-2.0/3.0) > 1e-12 ||
		math.Abs(mh.PlayerPosteriorCar1AtW3Open2-1.0/3.0) > 1e-12 {
		t.Fatalf("unexpected Player posteriors at w3@open_2: car3=%.15f car1=%.15f",
			mh.PlayerPosteriorCar3AtW3Open2, mh.PlayerPosteriorCar1AtW3Open2)
	}
	if math.Abs(mh.PlayerPosteriorCar3AtW1Open2-2.0/3.0) > 1e-12 ||
		math.Abs(mh.PlayerPosteriorCar1AtW1Open2-1.0/3.0) > 1e-12 {
		t.Fatalf("unexpected Player posteriors at w1@open_2: car3=%.15f car1=%.15f",
			mh.PlayerPosteriorCar3AtW1Open2, mh.PlayerPosteriorCar1AtW1Open2)
	}
	if math.Abs(mh.LatecomerProductPosteriorCar3-0.5) > 1e-12 ||
		math.Abs(mh.LatecomerPublicAnnounceCar3-0.5) > 1e-12 {
		t.Fatalf("expected Latecomer posterior 0.5, got product=%.15f pub=%.15f",
			mh.LatecomerProductPosteriorCar3, mh.LatecomerPublicAnnounceCar3)
	}
	if !mh.PlayerKnowsSwitchWinsTwoThirds || !mh.CommonKnowledgePlayerSwitchProbOK || !mh.PreUpdateDynamicActionFormulaOK {
		t.Fatalf("expected epistemic-probabilistic knowledge checks to hold: %+v", mh)
	}

	gm := rep.GlostenMilgrom
	if !gm.Verified || len(gm.QuoteCurve) != 5 {
		t.Fatalf("Glosten-Milgrom PDEL verification failed: %+v", gm)
	}
	for i, pt := range gm.QuoteCurve {
		if pt.MartingaleError > 1e-12 {
			t.Fatalf("martingale conservation violated at alpha=%.2f: error=%.15e", pt.AlphaInsider, pt.MartingaleError)
		}
		if i > 0 && !(pt.BidAskSpread > gm.QuoteCurve[i-1].BidAskSpread) {
			t.Fatalf("non-monotone bid-ask spread between alpha=%.2f (%.6f) and alpha=%.2f (%.6f)",
				gm.QuoteCurve[i-1].AlphaInsider, gm.QuoteCurve[i-1].BidAskSpread, pt.AlphaInsider, pt.BidAskSpread)
		}
	}
}

func TestMontyHallExplicitWorldPreProbsAndNoisyObservationLikelihoods(t *testing.T) {
	m := NewProbEpistemicModel([]string{"player", "noisy_viewer"})
	m.AddWorld("w1", "car_1")
	m.AddWorld("w2", "car_2")
	m.AddWorld("w3", "car_3")
	m.DesignatedWorld = "w3"
	for _, w := range m.Worlds {
		for _, u := range m.Worlds {
			m.AddRelation("player", w, u)
			m.AddRelation("noisy_viewer", w, u)
		}
	}
	m.SetUniformOverAccessible("player")
	m.SetUniformOverAccessible("noisy_viewer")
	m.CloseS5()

	if err := m.Validate(); err != nil {
		t.Fatalf("model Validate failed: %v", err)
	}

	// Explicit WorldPreProbs + noisy observation likelihoods \Phi_{noisy_viewer, open_2} = {open_2: 0.8, open_3: 0.2}
	act := ProbActionModel{
		Events: []ProbActionEvent{
			{
				ID:            "open_2",
				WorldPreProbs: map[string]float64{"w1": 0.5, "w2": 0.0, "w3": 1.0},
			},
			{
				ID:            "open_3",
				WorldPreProbs: map[string]float64{"w1": 0.5, "w2": 1.0, "w3": 0.0},
			},
		},
		DesignatedEvent: "open_2",
		Agents:          []string{"player", "noisy_viewer"},
		ObservationProbs: map[string]map[string]map[string]float64{
			"player": {
				"open_2": {"open_2": 1.0},
				"open_3": {"open_3": 1.0},
			},
			"noisy_viewer": {
				"open_2": {"open_2": 0.8, "open_3": 0.2},
				"open_3": {"open_2": 0.2, "open_3": 0.8},
			},
		},
	}

	upd, err := ProbabilisticProductUpdate(m, act)
	if err != nil {
		t.Fatalf("ProbabilisticProductUpdate failed: %v", err)
	}

	// Player exact 2/3, 0, 1/3
	pPlayer3, err := EvalPDELProbAt(upd, "player", "w3@open_2", PDELAtom("car_3"))
	if err != nil || math.Abs(pPlayer3-2.0/3.0) > 1e-12 {
		t.Fatalf("expected player P(car_3)=2/3, got %.15f (err=%v)", pPlayer3, err)
	}

	// Noisy viewer exact three-factor Bayes posterior: P(car_3)=8/15, P(car_2)=2/15, P(car_1)=5/15=1/3
	pNoisy3, err := EvalPDELProbAt(upd, "noisy_viewer", "w3@open_2", PDELAtom("car_3"))
	if err != nil || math.Abs(pNoisy3-8.0/15.0) > 1e-12 {
		t.Fatalf("expected noisy_viewer P(car_3)=8/15, got %.15f (err=%v)", pNoisy3, err)
	}
	pNoisy2, err := EvalPDELProbAt(upd, "noisy_viewer", "w3@open_2", PDELAtom("car_2"))
	if err != nil || math.Abs(pNoisy2-2.0/15.0) > 1e-12 {
		t.Fatalf("expected noisy_viewer P(car_2)=2/15, got %.15f (err=%v)", pNoisy2, err)
	}
	pNoisy1, err := EvalPDELProbAt(upd, "noisy_viewer", "w3@open_2", PDELAtom("car_1"))
	if err != nil || math.Abs(pNoisy1-1.0/3.0) > 1e-12 {
		t.Fatalf("expected noisy_viewer P(car_1)=1/3, got %.15f (err=%v)", pNoisy1, err)
	}

	// Numerical conditional probability P_{noisy_viewer}(car_3 | ~car_2) == (8/15) / (13/15) = 8/13
	condNoisy, err := EvalPDELCondProbAt(upd, "noisy_viewer", "w3@open_2", PDELAtom("car_3"), PDELNot(PDELAtom("car_2")))
	if err != nil || math.Abs(condNoisy-8.0/13.0) > 1e-12 {
		t.Fatalf("expected noisy_viewer P(car_3 | ~car_2)=8/13, got %.15f (err=%v)", condNoisy, err)
	}
}

func TestPDELFormulaOperatorsAndFailClosedValidation(t *testing.T) {
	prior := BuildMontyHallPriorModel()
	car1 := PDELAtom("car_1")
	car2 := PDELAtom("car_2")
	car3 := PDELAtom("car_3")

	// Test Or, Implies, Iff, Possible, EveryoneKnows, ProbGreater, CanExecuteAction, and EvalPDELAll
	complexPhi := PDELAnd(
		PDELAnd(
			PDELImplies(car3, PDELOr(car1, car3)),
			PDELIff(car3, PDELNot(PDELOr(car1, car2))),
		),
		PDELAnd(
			PDELAnd(
				PDELPossible("player", car1),
				PDELEveryoneKnows([]string{"player", "latecomer", "monty"}, PDELOr(car1, PDELOr(car2, car3))),
			),
			PDELAnd(
				PDELProbGreater("player", PDELOr(car1, car3), 0.60),
				PDELCanExecuteAction(BuildMontyHallActionModel(), "open_2", PDELProbEquals("player", car3, 2.0/3.0)),
			),
		),
	)
	satMap, err := EvalPDELAll(prior, complexPhi)
	if err != nil {
		t.Fatalf("EvalPDELAll failed: %v", err)
	}
	if !satMap["w3"] || satMap["w2"] {
		t.Fatalf("expected complexPhi true at w3 and false at w2, got %+v", satMap)
	}

	// Fail-closed: negative probability
	badNeg := NewProbEpistemicModel([]string{"a"})
	badNeg.AddWorld("w1")
	badNeg.AddWorld("w2")
	badNeg.SetDistribution("a", "w1", map[string]float64{"w1": -0.2, "w2": 1.2})
	badNeg.SetDistribution("a", "w2", map[string]float64{"w1": 0.5, "w2": 0.5})
	if err := badNeg.Validate(); !errors.Is(err, ErrPDELInvalidModel) {
		t.Fatalf("expected ErrPDELInvalidModel for negative probability, got %v", err)
	}

	// Fail-closed: unnormalized distribution (sums to 0.8 != 1.0)
	badSum := NewProbEpistemicModel([]string{"a"})
	badSum.AddWorld("w1")
	badSum.AddWorld("w2")
	badSum.SetDistribution("a", "w1", map[string]float64{"w1": 0.4, "w2": 0.4})
	badSum.SetDistribution("a", "w2", map[string]float64{"w1": 0.5, "w2": 0.5})
	if err := badSum.Validate(); !errors.Is(err, ErrPDELInvalidModel) {
		t.Fatalf("expected ErrPDELInvalidModel for unnormalized distribution, got %v", err)
	}

	// Fail-closed: unknown world, unknown agent, NaN threshold
	if _, err := EvalPDELAt(prior, "no_such_world", car1); !errors.Is(err, ErrPDELUnknownWorld) {
		t.Fatalf("expected ErrPDELUnknownWorld, got %v", err)
	}
	if _, err := EvalPDELAt(prior, "w3", PDELKnows("unknown_agent", car3)); !errors.Is(err, ErrPDELInvalidFormula) {
		t.Fatalf("expected ErrPDELInvalidFormula for unknown agent, got %v", err)
	}
	if _, err := EvalPDELAt(prior, "w3", PDELProbAtLeast("player", car3, math.NaN())); !errors.Is(err, ErrPDELInvalidFormula) {
		t.Fatalf("expected ErrPDELInvalidFormula for NaN threshold, got %v", err)
	}

	// Fail-closed: overlapping conflicting FormulaPreProbs
	conflictAct := ProbActionModel{
		Events: []ProbActionEvent{
			{
				ID: "bad_ev",
				FormulaPreProbs: []WeightedPrecondition{
					{Condition: PDELTop(), Prob: 0.2},
					{Condition: car3, Prob: 0.9},
				},
			},
		},
		DesignatedEvent: "bad_ev",
	}
	if _, err := ProbabilisticProductUpdate(prior, conflictAct); !errors.Is(err, ErrPDELInvalidModel) {
		t.Fatalf("expected ErrPDELInvalidModel on conflicting FormulaPreProbs, got %v", err)
	}
}

func TestProbabilisticDELConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifyProbabilisticDELSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("concurrent VerifyProbabilisticDELSuite failed")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent PDEL race failure: %v", err)
	}
}

func BenchmarkProbabilisticDELMontyHallAndMarket(b *testing.B) {
	priorMH := BuildMontyHallPriorModel()
	actMH := BuildMontyHallActionModel()
	switchWins := PDELAtom("switch_wins")
	knowsTwoThirds := PDELKnows("player", PDELProbEquals("player", switchWins, 2.0/3.0))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		updMH, err := ProbabilisticProductUpdate(priorMH, actMH)
		if err != nil {
			b.Fatalf("MontyHall product update failed: %v", err)
		}
		ok, err := EvalPDELAt(updMH, "w3@open_2", knowsTwoThirds)
		if err != nil || !ok {
			b.Fatalf("MontyHall epistemic-probabilistic check failed: ok=%v err=%v", ok, err)
		}
		pt, err := RunGlostenMilgromOrderFlowUpdate(0.50, 0.40, 100.0, 200.0)
		if err != nil || pt.MartingaleError > 1e-12 {
			b.Fatalf("Glosten-Milgrom update failed: pt=%+v err=%v", pt, err)
		}
	}
}
