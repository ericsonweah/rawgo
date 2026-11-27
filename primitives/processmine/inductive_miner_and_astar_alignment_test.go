package processmine

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func makeSettlementTrace(caseID string, acts []string, stepDurationsMs []int64) Trace {
	evs := make([]TraceEvent, len(acts))
	var ts int64 = 1000
	for i, a := range acts {
		if i > 0 && i-1 < len(stepDurationsMs) {
			ts += stepDurationsMs[i-1]
		} else if i > 0 {
			ts += 50
		}
		evs[i] = TraceEvent{Activity: a, TimestampMs: ts}
	}
	return Trace{CaseID: caseID, Events: evs}
}

func buildNormativeSettlementLog() []Trace {
	// Normative workflow exercising all 4 Inductive Miner operators:
	//   ->(Submit, and(VerifyKYC, SanctionsScreen), xor(AutoApprove, loop(ManualReview, RequestDocs)), LiquidityLock, Settle)
	return []Trace{
		makeSettlementTrace("norm-1",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 45, 30, 120, 60}),
		makeSettlementTrace("norm-2",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{35, 50, 25, 140, 55}),
		makeSettlementTrace("norm-3",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{45, 40, 80, 130, 50}),
		makeSettlementTrace("norm-4",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "ManualReview", "RequestDocs", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{40, 40, 90, 70, 85, 150, 65}),
		makeSettlementTrace("norm-5",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ManualReview", "RequestDocs", "ManualReview", "RequestDocs", "ManualReview", "LiquidityLock", "Settle"},
			[]int64{42, 38, 75, 65, 80, 70, 85, 135, 55}),
	}
}

func countTreeOps(pt *ProcessTree, counts map[ProcessTreeOp]int) {
	if pt == nil {
		return
	}
	counts[pt.Op]++
	for _, ch := range pt.Children {
		countTreeOps(ch, counts)
	}
}

func TestInductiveMinerCutsAndSoundWorkflowNetVerification(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected processmine Version v0.2.0, got %q", Version)
	}

	normLog := buildNormativeSettlementLog()
	tree, err := DiscoverProcessTreeInductive(normLog)
	if err != nil {
		t.Fatalf("DiscoverProcessTreeInductive failed: %v", err)
	}

	// Verify all 4 operator cuts (->, and, xor, loop) were discovered!
	opCounts := make(map[ProcessTreeOp]int)
	countTreeOps(tree, opCounts)
	for _, wantOp := range []ProcessTreeOp{OpSequence, OpParallel, OpExclusiveChoice, OpRedoLoop, OpLeaf} {
		if opCounts[wantOp] == 0 {
			t.Fatalf("expected Inductive Miner tree %q to contain operator %q, got counts %+v",
				tree.String(), wantOp, opCounts)
		}
	}

	// Translate to PetriWorkflowNet and exhaustively verify soundness & deadlock-freedom!
	net, err := ProcessTreeToWorkflowNet(tree)
	if err != nil {
		t.Fatalf("ProcessTreeToWorkflowNet failed: %v", err)
	}
	sound, err := VerifyWorkflowNetSoundness(net)
	if err != nil {
		t.Fatalf("VerifyWorkflowNetSoundness failed: %v", err)
	}
	if !sound.IsSound || !sound.DeadlockFree || !sound.OneSafeBounded ||
		!sound.OptionToCompleteVerified || !sound.ProperCompletionVerified || !sound.AllVisibleTransitionsLive {
		t.Fatalf("expected sound, 1-safe, deadlock-free workflow net, got %+v", sound)
	}

	// Verify optional skip (xor(..., tau)) & noise-filtered IMf!
	noisyLog := append([]Trace{}, normLog...)
	// Inject 1 rare noisy edge (frequency 1 vs >= 5 normative)
	noisyLog = append(noisyLog, makeSettlementTrace("rare-glitch",
		[]string{"Submit", "Settle"}, []int64{50}))
	filteredTree, err := DiscoverProcessTreeInductive(noisyLog, InductiveMinerOptions{NoiseThreshold: 0.35})
	if err != nil {
		t.Fatalf("DiscoverProcessTreeInductive(IMf) failed: %v", err)
	}
	filteredNet, err := ProcessTreeToWorkflowNet(filteredTree)
	if err != nil {
		t.Fatalf("ProcessTreeToWorkflowNet(IMf) failed: %v", err)
	}
	filteredSound, err := VerifyWorkflowNetSoundness(filteredNet)
	if err != nil || !filteredSound.IsSound {
		t.Fatalf("expected IMf workflow net to be sound, got %+v (err=%v)", filteredSound, err)
	}

	// Negative test: a deliberately broken Petri net (XOR split into AND join -> classic deadlock!)
	// must fail VerifyWorkflowNetSoundness!
	deadlockingNet := &PetriWorkflowNet{
		Places: []PetriPlace{
			{ID: "i"}, {ID: "p1"}, {ID: "p2"}, {ID: "o"},
		},
		SourcePlace: "i",
		SinkPlace:   "o",
		Activities:  []string{"Left", "Right", "Join"},
		Transitions: []PetriTransition{
			{ID: "t_left", Label: "Left", Inputs: []string{"i"}, Outputs: []string{"p1"}},
			{ID: "t_right", Label: "Right", Inputs: []string{"i"}, Outputs: []string{"p2"}},
			{ID: "t_join", Label: "Join", Inputs: []string{"p1", "p2"}, Outputs: []string{"o"}},
		},
	}
	badSound, err := VerifyWorkflowNetSoundness(deadlockingNet)
	if err != nil {
		t.Fatalf("VerifyWorkflowNetSoundness on deadlocking net errored: %v", err)
	}
	if badSound.IsSound || badSound.DeadlockFree || badSound.OptionToCompleteVerified {
		t.Fatalf("expected XOR-into-AND deadlock to be detected, got %+v", badSound)
	}
}

func TestAStarOptimalAlignmentAndAdmissibleHeuristic(t *testing.T) {
	normLog := buildNormativeSettlementLog()
	tree, err := DiscoverProcessTreeInductive(normLog)
	if err != nil {
		t.Fatalf("DiscoverProcessTreeInductive failed: %v", err)
	}
	net, err := ProcessTreeToWorkflowNet(tree)
	if err != nil {
		t.Fatalf("ProcessTreeToWorkflowNet failed: %v", err)
	}

	// 1. Every normative trace aligns with OptimalCost == 0 and Fitness == 1.0!
	for _, tr := range normLog {
		al, err := AlignTraceAStar(net, tr)
		if err != nil {
			t.Fatalf("AlignTraceAStar(%s) failed: %v", tr.CaseID, err)
		}
		if al.OptimalCost != 0 || al.Fitness != 1.0 || al.LogMoves != 0 || al.VisibleModelMoves != 0 || al.SyncMoves != len(tr.Events) {
			t.Fatalf("expected 0-cost alignment on normative trace %s, got %+v", tr.CaseID, al)
		}
	}

	// 2. Deviant settlement traces: verify exact optimal cost AND cross-check heuristic admissibility
	//    against UseZeroHeuristic=true (exact uniform-cost Dijkstra)!
	deviantTraces := []struct {
		trace        Trace
		wantCost     int
		wantLogMoves int
		wantModMoves int
	}{
		{
			// Skipped mandatory SanctionsScreen -> 1 visible MODEL_MOVE ("SanctionsScreen"), cost 1
			trace: makeSettlementTrace("skip-sanctions",
				[]string{"Submit", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"}, nil),
			wantCost:     1,
			wantLogMoves: 0,
			wantModMoves: 1,
		},
		{
			// Unmodeled rogue activity "ForceOverride" inserted -> 1 LOG_MOVE ("ForceOverride"), cost 1
			trace: makeSettlementTrace("rogue-override",
				[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ForceOverride", "AutoApprove", "LiquidityLock", "Settle"}, nil),
			wantCost:     1,
			wantLogMoves: 1,
			wantModMoves: 0,
		},
		{
			// Out-of-order: LiquidityLock executed BEFORE VerifyKYC/SanctionsScreen AND Settle missing ->
			// LiquidityLock before KYC (LOG_MOVE + MODEL_MOVE = 2) + missing Settle (MODEL_MOVE = 1) = cost 3
			trace: makeSettlementTrace("out-of-order-incomplete",
				[]string{"Submit", "LiquidityLock", "VerifyKYC", "SanctionsScreen", "AutoApprove"}, nil),
			wantCost:     3,
			wantLogMoves: 1,
			wantModMoves: 2,
		},
	}

	for _, tc := range deviantTraces {
		alHeur, err := AlignTraceAStar(net, tc.trace)
		if err != nil {
			t.Fatalf("AlignTraceAStar(%s) failed: %v", tc.trace.CaseID, err)
		}
		alDijk, err := AlignTraceAStar(net, tc.trace, AlignmentCostConfig{UseZeroHeuristic: true})
		if err != nil {
			t.Fatalf("AlignTraceAStar(%s, zeroHeuristic) failed: %v", tc.trace.CaseID, err)
		}

		// Admissibility guarantee: A* MUST find the exact same optimal cost as blind Dijkstra
		// while expanding <= states!
		if alHeur.OptimalCost != alDijk.OptimalCost || alHeur.OptimalCost != tc.wantCost {
			t.Fatalf("case %s cost mismatch: A*=%d, Dijkstra=%d, want=%d",
				tc.trace.CaseID, alHeur.OptimalCost, alDijk.OptimalCost, tc.wantCost)
		}
		if alHeur.LogMoves != tc.wantLogMoves || alHeur.VisibleModelMoves != tc.wantModMoves {
			t.Fatalf("case %s move counts mismatch: got log=%d model=%d, want log=%d model=%d",
				tc.trace.CaseID, alHeur.LogMoves, alHeur.VisibleModelMoves, tc.wantLogMoves, tc.wantModMoves)
		}
		if alHeur.ExpandedStates > alDijk.ExpandedStates {
			t.Fatalf("expected admissible heuristic to expand <= states than Dijkstra: A*=%d > Dijkstra=%d",
				alHeur.ExpandedStates, alDijk.ExpandedStates)
		}
	}
}

func TestEvaluateConformanceSuitePrecisionAndSLADiagnostics(t *testing.T) {
	normLog := buildNormativeSettlementLog()

	// Audit log combining conforming cases, SLA latency breaches on LiquidityLock, skipped SanctionsScreen,
	// and unmodeled ForceOverride!
	auditLog := append([]Trace{}, normLog...)
	auditLog = append(auditLog,
		// SLA breach on LiquidityLock (950ms > 300ms SLA budget)
		makeSettlementTrace("sla-breach-1",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 45, 30, 950, 60}),
		makeSettlementTrace("sla-breach-2",
			[]string{"Submit", "SanctionsScreen", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{35, 45, 30, 1200, 55}),
		// Protocol compliance violation: skipped SanctionsScreen
		makeSettlementTrace("compliance-skip-sanctions",
			[]string{"Submit", "VerifyKYC", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 30, 130, 55}),
		// Protocol compliance violation: unmodeled ForceOverride
		makeSettlementTrace("compliance-rogue-override",
			[]string{"Submit", "VerifyKYC", "SanctionsScreen", "ForceOverride", "AutoApprove", "LiquidityLock", "Settle"},
			[]int64{40, 40, 20, 25, 125, 50}),
	)

	slaBudgets := map[string]int64{
		"Submit":          100,
		"VerifyKYC":       150,
		"SanctionsScreen": 150,
		"AutoApprove":     150,
		"ManualReview":    200,
		"RequestDocs":     200,
		"LiquidityLock":   300,
		"Settle":          150,
	}

	rep, err := EvaluateConformanceSuite(ConformanceSuiteSpec{
		ReferenceTraces: normLog,
		Traces:          auditLog,
		SLABudgetsMs:    slaBudgets,
	})
	if err != nil {
		t.Fatalf("EvaluateConformanceSuite failed: %v", err)
	}

	if !rep.Soundness.IsSound {
		t.Fatalf("expected discovered settlement model to be sound")
	}
	if rep.Fitness <= 0.90 || rep.Fitness >= 1.0 {
		t.Fatalf("expected partial alignment fitness in (0.90, 1.0), got %.4f", rep.Fitness)
	}
	if rep.Precision < 0.85 {
		t.Fatalf("expected high escaping-edges precision (>= 0.85) on structured settlement net, got %.4f", rep.Precision)
	}
	if rep.PrimarySLABottleneck != "LiquidityLock" {
		t.Fatalf("expected PrimarySLABottleneck == LiquidityLock, got %q", rep.PrimarySLABottleneck)
	}
	if rep.ConformantCaseCount != 5 || rep.DeviantCaseCount != 4 {
		t.Fatalf("expected 5 conformant and 4 deviant cases, got conformant=%d deviant=%d",
			rep.ConformantCaseCount, rep.DeviantCaseCount)
	}

	// Verify per-transition diagnostic attribution
	diagByAct := make(map[string]TransitionDiagnostic)
	for _, d := range rep.TransitionDiagnostics {
		diagByAct[d.Activity] = d
	}
	if diagByAct["SanctionsScreen"].SkippedModelMoveCount != 1 {
		t.Fatalf("expected SanctionsScreen SkippedModelMoveCount == 1, got %+v", diagByAct["SanctionsScreen"])
	}
	if diagByAct["ForceOverride"].UnmodeledLogMoveCount != 1 {
		t.Fatalf("expected ForceOverride UnmodeledLogMoveCount == 1, got %+v", diagByAct["ForceOverride"])
	}
	if diagByAct["LiquidityLock"].SLAViolationCount != 2 || !diagByAct["LiquidityLock"].IsSLABottleneck {
		t.Fatalf("expected LiquidityLock 2 SLA violations and bottleneck flag, got %+v", diagByAct["LiquidityLock"])
	}

	// Sharp Precision Separation: compare Inductive Miner model vs Flower model on strict sequential log!
	seqLog := []Trace{
		makeSettlementTrace("s1", []string{"A", "B", "C", "D"}, nil),
		makeSettlementTrace("s2", []string{"A", "B", "C", "D"}, nil),
	}
	imSeqRep, err := EvaluateConformanceSuite(ConformanceSuiteSpec{Traces: seqLog})
	if err != nil {
		t.Fatalf("imSeqRep failed: %v", err)
	}
	flowerNet, err := ProcessTreeToWorkflowNet(buildFlowerTree([]string{"A", "B", "C", "D"}, false))
	if err != nil {
		t.Fatalf("flowerNet failed: %v", err)
	}
	flowerRep, err := EvaluateConformanceSuite(ConformanceSuiteSpec{Net: flowerNet, Traces: seqLog})
	if err != nil {
		t.Fatalf("flowerRep failed: %v", err)
	}

	// Both have 1.0 Fitness, while Precision sharply separates exact model (1.0) from Flower model (0.25)!
	if imSeqRep.Fitness != 1.0 || flowerRep.Fitness != 1.0 {
		t.Fatalf("expected Fitness == 1.0 on both models, got IM=%.4f Flower=%.4f", imSeqRep.Fitness, flowerRep.Fitness)
	}
	if math.Abs(imSeqRep.Precision-1.0) > 1e-9 || math.Abs(flowerRep.Precision-0.25) > 1e-9 {
		t.Fatalf("expected Precision IM=1.0 vs Flower=0.25, got IM=%.4f Flower=%.4f",
			imSeqRep.Precision, flowerRep.Precision)
	}
}

func TestInductiveMinerAndAStarConcurrentSafety(t *testing.T) {
	normLog := buildNormativeSettlementLog()
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := EvaluateConformanceSuite(ConformanceSuiteSpec{
				ReferenceTraces: normLog,
				Traces:          normLog,
			})
			if err != nil {
				errCh <- err
				return
			}
			if !rep.Soundness.IsSound || rep.Fitness != 1.0 {
				errCh <- errors.New("concurrent EvaluateConformanceSuite mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent race failure: %v", e)
	}
}

func BenchmarkDiscoverProcessTreeInductive(b *testing.B) {
	log := buildNormativeSettlementLog()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tree, err := DiscoverProcessTreeInductive(log)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ProcessTreeToWorkflowNet(tree); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAlignTraceAStar(b *testing.B) {
	log := buildNormativeSettlementLog()
	tree, _ := DiscoverProcessTreeInductive(log)
	net, _ := ProcessTreeToWorkflowNet(tree)
	deviant := makeSettlementTrace("bench-dev",
		[]string{"Submit", "VerifyKYC", "ForceOverride", "ManualReview", "RequestDocs", "ManualReview", "LiquidityLock", "Settle"},
		nil)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		al, err := AlignTraceAStar(net, deviant)
		if err != nil || al.OptimalCost != 2 {
			b.Fatalf("unexpected alignment: %+v (%v)", al, err)
		}
	}
}

func BenchmarkEvaluateConformanceSuite(b *testing.B) {
	log := buildNormativeSettlementLog()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := EvaluateConformanceSuite(ConformanceSuiteSpec{Traces: log}); err != nil {
			b.Fatal(err)
		}
	}
}
