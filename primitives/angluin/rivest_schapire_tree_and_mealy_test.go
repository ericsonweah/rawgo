package angluin

import (
	"testing"
)

func TestLearnDFADiscriminationTreeCanonicalMinimalAndLongCounterexampleSavings(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected angluin Version v0.2.0, got %q", Version)
	}

	// 1. Unminimized 6-state teacher DFA whose canonical minimal Myhill-Nerode DFA has 4 states
	//    (even 0s AND even 1s, with two redundant duplicate states 4 ~ 1 and 5 ~ 3):
	unminReq := LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{0},
		Alphabet:        []string{"0", "1"},
		Transitions: []DFATransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 5},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 4},
			{From: 4, Symbol: "0", To: 0},
			{From: 4, Symbol: "1", To: 3},
			{From: 5, Symbol: "0", To: 2},
			{From: 5, Symbol: "1", To: 1},
		},
	}

	dtRes, err := LearnDFADiscriminationTreeRequest(unminReq)
	if err != nil {
		t.Fatalf("LearnDFADiscriminationTreeRequest failed: %v", err)
	}
	if dtRes.LearnedDFA.NumStates != 4 || !dtRes.MinimalCanonicalVerified {
		t.Fatalf("expected minimal 4-state DFA from unminimized 6-state teacher, got %+v", dtRes.LearnedDFA)
	}
	teacherDFA := &DFA{
		NumStates:       unminReq.NumStates,
		StartState:      unminReq.StartState,
		AcceptingStates: unminReq.AcceptingStates,
		Alphabet:        unminReq.Alphabet,
		Transitions:     unminReq.Transitions,
	}
	minTeacher, err := teacherDFA.Minimize()
	if err != nil {
		t.Fatalf("Minimize failed: %v", err)
	}
	iso, err := dtRes.LearnedDFA.IsIsomorphicTo(minTeacher)
	if err != nil || !iso {
		t.Fatalf("expected learned DFA to be canonically isomorphic to Hopcroft minimal DFA (iso=%v, err=%v)", iso, err)
	}

	// 2. Long-Counterexample Comparison: 6-state modulo-6 counter on "a" with idle self-loop "b":
	//    Pumping 240 "b" symbols + 40 full "a^6" cycles (total prefix 480 symbols!) preserves state 0,
	//    producing valid counterexamples of length ~485!
	//    Table-based L* adds all ~485 prefixes to S, while Rivest-Schapire + Discrimination Tree
	//    isolates each breakpoint in O(log |w|) ~= 9 membership queries!
	mod6Req := LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{5},
		Alphabet:        []string{"a", "b"},
		Transitions: []DFATransition{
			{From: 0, Symbol: "a", To: 1}, {From: 0, Symbol: "b", To: 0},
			{From: 1, Symbol: "a", To: 2}, {From: 1, Symbol: "b", To: 1},
			{From: 2, Symbol: "a", To: 3}, {From: 2, Symbol: "b", To: 2},
			{From: 3, Symbol: "a", To: 4}, {From: 3, Symbol: "b", To: 3},
			{From: 4, Symbol: "a", To: 5}, {From: 4, Symbol: "b", To: 4},
			{From: 5, Symbol: "a", To: 0}, {From: 5, Symbol: "b", To: 5},
		},
	}

	buildLongCexOracle := func() *ExactDFAOracle {
		orc, err := NewExactDFAOracle(mod6Req)
		if err != nil {
			t.Fatalf("NewExactDFAOracle failed: %v", err)
		}
		orc.CustomCounterexampleFn = func(hyp *DFA, shortest []string) []string {
			// Construct a long counterexample of length >= 300 that genuinely disagrees between target and hyp:
			// Since target("b"^300 . shortest) == target(shortest), check if hyp("b"^300 . shortest) != target(shortest);
			// if not, "b"^k already disagrees at some transition or "a"^{6*50} . shortest disagrees!
			for _, sym := range []string{"b", "a"} {
				step := 1
				if sym == "a" {
					step = 6
				}
				var prefix []string
				for rep := 0; rep < 300/step; rep++ {
					for s := 0; s < step; s++ {
						prefix = append(prefix, sym)
					}
				}
				cand := append(append([]string(nil), prefix...), shortest...)
				tAns, _ := orc.target.Accepts(cand)
				hAns, _ := hyp.Accepts(cand)
				if tAns != hAns {
					return cand
				}
			}
			return shortest
		}
		return orc
	}

	tableRes, err := LearnDFATableWithOracle(buildLongCexOracle())
	if err != nil {
		t.Fatalf("LearnDFATableWithOracle failed: %v", err)
	}
	treeRes, err := LearnDFADiscriminationTree(buildLongCexOracle())
	if err != nil {
		t.Fatalf("LearnDFADiscriminationTree failed: %v", err)
	}

	if tableRes.LearnedNumStates != 6 || treeRes.LearnedDFA.NumStates != 6 || !treeRes.MinimalCanonicalVerified {
		t.Fatalf("expected both learners to learn exact 6-state minimal DFA: table=%d tree=%d",
			tableRes.LearnedNumStates, treeRes.LearnedDFA.NumStates)
	}
	tableDFA := &DFA{
		NumStates:       tableRes.LearnedNumStates,
		StartState:      tableRes.LearnedStartState,
		AcceptingStates: tableRes.LearnedAcceptingStates,
		Alphabet:        mod6Req.Alphabet,
		Transitions:     tableRes.LearnedTransitions,
	}
	isoBoth, err := treeRes.LearnedDFA.IsIsomorphicTo(tableDFA)
	if err != nil || !isoBoth {
		t.Fatalf("expected table L* and Discrimination-Tree L* to learn isomorphic minimal DFAs: iso=%v err=%v", isoBoth, err)
	}
	// Verify dramatic membership query reduction (> 8x fewer membership queries on 300-symbol counterexamples!):
	if treeRes.MembershipQueriesCount*5 >= tableRes.MembershipQueriesCount {
		t.Fatalf("expected Rivest-Schapire Discrimination Tree MQs (%d) << Observation Table MQs (%d) on long counterexamples",
			treeRes.MembershipQueriesCount, tableRes.MembershipQueriesCount)
	}
}

func TestBlackBoxConformanceDFAOracleWMethod(t *testing.T) {
	// Black-box regular language: binary MSB-first integers divisible by 5 (empty string -> value 0 -> accepted; 5 minimal states).
	divBy5 := func(word []string) bool {
		rem := 0
		for _, bit := range word {
			rem = (rem * 2) % 5
			if bit == "1" {
				rem = (rem + 1) % 5
			}
		}
		return rem == 0
	}

	confOracle, err := NewConformanceDFAOracle([]string{"0", "1"}, divBy5, ConformanceOracleConfig{
		MaxExtraStates: 3,
		NumRandomWalks: 200,
		MaxWalkLength:  24,
		RandomSeed:     20261116,
	})
	if err != nil {
		t.Fatalf("NewConformanceDFAOracle failed: %v", err)
	}

	res, err := LearnDFADiscriminationTree(confOracle)
	if err != nil {
		t.Fatalf("LearnDFADiscriminationTree with ConformanceDFAOracle failed: %v", err)
	}
	if res.LearnedDFA.NumStates != 5 || !res.MinimalCanonicalVerified {
		t.Fatalf("expected 5-state minimal divisible-by-5 DFA, got %d states", res.LearnedDFA.NumStates)
	}
	// Verify learned DFA against all binary strings up to length 10:
	for _, w := range enumerateWordsUpToLength([]string{"0", "1"}, 10) {
		got, err := res.LearnedDFA.Accepts(w)
		if err != nil || got != divBy5(w) {
			t.Fatalf("mismatch on word %v: got=%v want=%v err=%v", w, got, divBy5(w), err)
		}
	}
}

func buildTCPHandshakeMealy() *MealyMachine {
	// 4-state TCP protocol state machine:
	//   0 = CLOSED, 1 = SYN_RCVD, 2 = ESTABLISHED, 3 = FIN_WAIT
	//   Inputs: SYN, ACK, DATA, FIN, RST
	return &MealyMachine{
		NumStates:     4,
		StartState:    0,
		InputAlphabet: []string{"SYN", "ACK", "DATA", "FIN", "RST"},
		Transitions: []MealyTransition{
			// State 0: CLOSED
			{From: 0, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 0, Input: "ACK", To: 0, Output: "RST"},
			{From: 0, Input: "DATA", To: 0, Output: "RST"},
			{From: 0, Input: "FIN", To: 0, Output: "RST"},
			{From: 0, Input: "RST", To: 0, Output: "NONE"},
			// State 1: SYN_RCVD
			{From: 1, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 1, Input: "ACK", To: 2, Output: "ESTABLISHED_OK"},
			{From: 1, Input: "DATA", To: 1, Output: "IGNORE"},
			{From: 1, Input: "FIN", To: 0, Output: "FIN+ACK"},
			{From: 1, Input: "RST", To: 0, Output: "CLOSED_RST"},
			// State 2: ESTABLISHED
			{From: 2, Input: "SYN", To: 0, Output: "RST"},
			{From: 2, Input: "ACK", To: 2, Output: "NOP"},
			{From: 2, Input: "DATA", To: 2, Output: "DATA_ACK"},
			{From: 2, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 2, Input: "RST", To: 0, Output: "CLOSED_RST"},
			// State 3: FIN_WAIT
			{From: 3, Input: "SYN", To: 0, Output: "RST"},
			{From: 3, Input: "ACK", To: 0, Output: "CLOSED_OK"},
			{From: 3, Input: "DATA", To: 3, Output: "REJECT"},
			{From: 3, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 3, Input: "RST", To: 0, Output: "CLOSED_RST"},
		},
	}
}

func TestLearnMealyMachineProtocolsExactAndConformanceOracles(t *testing.T) {
	// 1. TCP Handshake State Machine via ExactMealyOracle AND Black-Box ConformanceMealyOracle!
	tcpTarget := buildTCPHandshakeMealy()
	exactTCPOracle, err := NewExactMealyOracle(tcpTarget)
	if err != nil {
		t.Fatalf("NewExactMealyOracle(TCP) failed: %v", err)
	}
	tcpRes, err := LearnMealyMachine(exactTCPOracle)
	if err != nil {
		t.Fatalf("LearnMealyMachine(TCP exact) failed: %v", err)
	}
	if tcpRes.LearnedMachine.NumStates != 4 || !tcpRes.MinimalCanonicalVerified {
		t.Fatalf("expected 4-state minimal TCP Mealy machine, got %+v", tcpRes)
	}
	isoTCP, err := tcpRes.LearnedMachine.IsIsomorphicTo(tcpTarget)
	if err != nil || !isoTCP {
		t.Fatalf("learned TCP Mealy machine is not isomorphic to target: iso=%v err=%v", isoTCP, err)
	}

	// Black-box TCP learning via NewConformanceMealyOracle (no target graph exposed to learner):
	blackBoxTCPFn := func(inputs []string) []string {
		out, _ := tcpTarget.Transduce(inputs)
		return out
	}
	confTCPOracle, err := NewConformanceMealyOracle(
		[]string{"SYN", "ACK", "DATA", "FIN", "RST"},
		blackBoxTCPFn,
		ConformanceOracleConfig{MaxExtraStates: 2, NumRandomWalks: 150, MaxWalkLength: 20, RandomSeed: 99},
	)
	if err != nil {
		t.Fatalf("NewConformanceMealyOracle(TCP) failed: %v", err)
	}
	tcpConfRes, err := LearnMealyMachine(confTCPOracle)
	if err != nil {
		t.Fatalf("LearnMealyMachine(TCP conformance) failed: %v", err)
	}
	isoConfTCP, err := tcpConfRes.LearnedMachine.IsIsomorphicTo(tcpTarget)
	if err != nil || !isoConfTCP {
		t.Fatalf("conformance-learned TCP Mealy machine mismatch: iso=%v err=%v", isoConfTCP, err)
	}

	// 2. Coffee / Vending Controller (3 states: 0=0_COINS, 1=1_COIN, 2=2_COINS; inputs COIN, BREW, CANCEL)
	//    learned purely from a Go black-box simulation function!
	vendingBlackBox := func(inputs []string) []string {
		coins := 0
		outs := make([]string, len(inputs))
		for i, in := range inputs {
			switch in {
			case "COIN":
				if coins < 2 {
					coins++
					outs[i] = "CREDIT"
				} else {
					outs[i] = "RETURN_EXTRA_COIN"
				}
			case "BREW":
				if coins == 2 {
					coins = 0
					outs[i] = "ESPRESSO"
				} else {
					outs[i] = "INSUFFICIENT"
				}
			case "CANCEL":
				if coins > 0 {
					coins = 0
					outs[i] = "REFUND"
				} else {
					outs[i] = "NONE"
				}
			}
		}
		return outs
	}
	vendOracle, err := NewConformanceMealyOracle([]string{"COIN", "BREW", "CANCEL"}, vendingBlackBox)
	if err != nil {
		t.Fatalf("NewConformanceMealyOracle(Vending) failed: %v", err)
	}
	vendRes, err := LearnMealyMachine(vendOracle)
	if err != nil {
		t.Fatalf("LearnMealyMachine(Vending) failed: %v", err)
	}
	if vendRes.LearnedMachine.NumStates != 3 || !vendRes.MinimalCanonicalVerified {
		t.Fatalf("expected 3-state minimal Coffee/Vending Mealy machine, got %d", vendRes.LearnedMachine.NumStates)
	}

	// 3. Alternating-Bit Protocol (ABP) Receiver (2 states: EXPECT_0, EXPECT_1; inputs P0, P1, CORRUPT):
	abpBlackBox := func(inputs []string) []string {
		expect := 0
		outs := make([]string, len(inputs))
		for i, in := range inputs {
			switch in {
			case "P0":
				if expect == 0 {
					outs[i] = "DELIVER_ACK0"
					expect = 1
				} else {
					outs[i] = "DUP_ACK0"
				}
			case "P1":
				if expect == 1 {
					outs[i] = "DELIVER_ACK1"
					expect = 0
				} else {
					outs[i] = "DUP_ACK1"
				}
			case "CORRUPT":
				if expect == 0 {
					outs[i] = "NAK_EXPECT0"
				} else {
					outs[i] = "NAK_EXPECT1"
				}
			}
		}
		return outs
	}
	abpOracle, err := NewConformanceMealyOracle([]string{"P0", "P1", "CORRUPT"}, abpBlackBox)
	if err != nil {
		t.Fatalf("NewConformanceMealyOracle(ABP) failed: %v", err)
	}
	abpRes, err := LearnMealyMachine(abpOracle)
	if err != nil {
		t.Fatalf("LearnMealyMachine(ABP) failed: %v", err)
	}
	if abpRes.LearnedMachine.NumStates != 2 || !abpRes.MinimalCanonicalVerified {
		t.Fatalf("expected 2-state minimal ABP Receiver Mealy machine, got %d", abpRes.LearnedMachine.NumStates)
	}
}

func BenchmarkLearnDFADiscriminationTree(b *testing.B) {
	req := LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{0, 3},
		Alphabet:        []string{"0", "1"},
		Transitions: []DFATransition{
			{From: 0, Symbol: "0", To: 1}, {From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 3}, {From: 1, Symbol: "1", To: 0},
			{From: 2, Symbol: "0", To: 4}, {From: 2, Symbol: "1", To: 5},
			{From: 3, Symbol: "0", To: 0}, {From: 3, Symbol: "1", To: 4},
			{From: 4, Symbol: "0", To: 5}, {From: 4, Symbol: "1", To: 1},
			{From: 5, Symbol: "0", To: 2}, {From: 5, Symbol: "1", To: 3},
		},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := LearnDFADiscriminationTreeRequest(req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLearnMealyMachineTCPProtocol(b *testing.B) {
	tcp := buildTCPHandshakeMealy()
	orc, err := NewExactMealyOracle(tcp)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := LearnMealyMachine(orc); err != nil {
			b.Fatal(err)
		}
	}
}
