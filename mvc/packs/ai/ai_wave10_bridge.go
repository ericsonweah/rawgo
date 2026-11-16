package ai

import (
	"context"
	"fmt"
	"slices"

	"github.com/ericsonweah/rawgo/primitives/angluin"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

// PoincarePostnikovAngluinReport summarizes the Wave 10 AI & Formal Verification suite across:
//   - gentzen v0.11.0: Alexander-Whitney Cap-Product & Integral/Mod-2 Poincaré Duality on 2-Torus T^2,
//     Kühnel 9-vertex CP^2_9, and Non-Orientable Klein Bottle K; Postnikov Tower k-invariants on P_4(S^2)
//     separating S^2 from K(Z,2) x K(Z,3); and Whitehead Homotopy Equivalence separating deg=1 vs deg=2 on S^2
//   - angluin v0.2.0: Kearns-Vazirani Discrimination-Tree + Rivest-Schapire O(log |w|) Counterexample
//     Binary-Search DFA Active Learning and Shahbaz-Groz Mealy Protocol State-Machine Learning
type PoincarePostnikovAngluinReport struct {
	GentzenVersion                      string `json:"gentzen_version"`
	AngluinVersion                      string `json:"angluin_version"`
	TorusOrientableZ                    bool   `json:"torus_orientable_z"`
	TorusIntegralPoincareDualityOK      bool   `json:"torus_integral_poincare_duality_ok"`
	TorusMiddleIntersectionDetAbs       int    `json:"torus_middle_intersection_det_abs"`
	CP2KuehnelIntegralPoincareDualityOK bool   `json:"cp2_kuehnel_integral_poincare_duality_ok"`
	KleinOrientableZ                    bool   `json:"klein_orientable_z"`
	KleinIntegralPoincareDualityOK      bool   `json:"klein_integral_poincare_duality_ok"`
	KleinMod2PoincareDualityOK          bool   `json:"klein_mod2_poincare_duality_ok"`
	PostnikovS2NonTrivialKInvariant     bool   `json:"postnikov_s2_non_trivial_k_invariant"`
	PostnikovS2SeparatedFromEMProduct   bool   `json:"postnikov_s2_separated_from_em_product"`
	WhiteheadDeg1IntegralEquivalence    bool   `json:"whitehead_deg1_integral_equivalence"`
	WhiteheadDeg2RationalOnlyVerified   bool   `json:"whitehead_deg2_rational_only_verified"`
	AngluinTreeMinimalStates            int    `json:"angluin_tree_minimal_states"`
	AngluinTreeMembershipQueries        int    `json:"angluin_tree_membership_queries"`
	AngluinTableMembershipQueries       int    `json:"angluin_table_membership_queries"`
	AngluinRivestSchapireSavingsOK      bool   `json:"angluin_rivest_schapire_savings_ok"`
	MealyTCPLearnedStates               int    `json:"mealy_tcp_learned_states"`
	MealyTCPCanonicalIsomorphicOK       bool   `json:"mealy_tcp_canonical_isomorphic_ok"`
	AllCertified                        bool   `json:"all_certified"`
}

// VerifyPoincareDualityPostnikovWhiteheadAndAngluin executes the Wave 10 AI & Formal Verification suite.
func VerifyPoincareDualityPostnikovWhiteheadAndAngluin(ctx context.Context) (*PoincarePostnikovAngluinReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. gentzen v0.11.0: Poincaré Duality on T^2, CP^2_9, and Klein bottle K
	t2Spec, err := gentzen.BuildTorusSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildTorusSimplicialDiagonalSpec: %w", err)
	}
	pdT2, err := gentzen.CertifyPoincareDuality(t2Spec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(T^2): %w", err)
	}

	cp2Spec, err := gentzen.BuildCP2KuehnelSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildCP2KuehnelSimplicialDiagonalSpec: %w", err)
	}
	pdCP2, err := gentzen.CertifyPoincareDuality(cp2Spec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(CP^2): %w", err)
	}

	kleinSpec, err := gentzen.BuildKleinBottleSimplicialDiagonalSpec()
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: BuildKleinBottleSimplicialDiagonalSpec: %w", err)
	}
	pdKlein, err := gentzen.CertifyPoincareDuality(kleinSpec)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: CertifyPoincareDuality(Klein): %w", err)
	}

	// 2. Postnikov Tower P_4(S^2) non-trivial k-invariant vs split K(Z,2) x K(Z,3)
	p4S2, err := gentzen.ConstructPostnikovTower(gentzen.NewSphere2PostnikovSpec(4))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: ConstructPostnikovTower(S^2): %w", err)
	}
	splitProd, err := gentzen.ConstructPostnikovTower(gentzen.NewSplitKZ2xKZ3PostnikovSpec())
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: ConstructPostnikovTower(split): %w", err)
	}
	postnikovSeparated := p4S2.HasNonTrivialKInvariant && p4S2.NonSplitFromEMProduct &&
		p4S2.AllFiberSequencesExact && !splitProd.HasNonTrivialKInvariant &&
		!slices.Equal(p4S2.Stages[2].RationalBettiThroughNPlus1, splitProd.Stages[2].RationalBettiThroughNPlus1)

	// 3. Whitehead Theorem: deg=1 on S^2 (integral homotopy equivalence) vs deg=2 on S^2 (rational-only, H_2(Cone)=Z/2Z)
	whDeg1, err := gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 1))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: VerifyWhiteheadEquivalence(deg=1): %w", err)
	}
	whDeg2, err := gentzen.VerifyWhiteheadEquivalence(gentzen.NewSphereCellularMapSpec(2, 2))
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: VerifyWhiteheadEquivalence(deg=2): %w", err)
	}
	whiteheadDeg2RationalOnly := !whDeg2.IsIntegralHomotopyEquivalence && whDeg2.IsRationalOnlyEquivalence && whDeg2.ConeLESConsistencyVerified

	// 4. angluin v0.2.0: Kearns-Vazirani Discrimination-Tree + Rivest-Schapire O(log |w|) vs Table L*
	mod6Req := angluin.LearnRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{5},
		Alphabet:        []string{"a", "b"},
		Transitions: []angluin.DFATransition{
			{From: 0, Symbol: "a", To: 1}, {From: 0, Symbol: "b", To: 0},
			{From: 1, Symbol: "a", To: 2}, {From: 1, Symbol: "b", To: 1},
			{From: 2, Symbol: "a", To: 3}, {From: 2, Symbol: "b", To: 2},
			{From: 3, Symbol: "a", To: 4}, {From: 3, Symbol: "b", To: 3},
			{From: 4, Symbol: "a", To: 5}, {From: 4, Symbol: "b", To: 4},
			{From: 5, Symbol: "a", To: 0}, {From: 5, Symbol: "b", To: 5},
		},
	}
	targetMod6 := &angluin.DFA{
		NumStates:       mod6Req.NumStates,
		StartState:      mod6Req.StartState,
		AcceptingStates: mod6Req.AcceptingStates,
		Alphabet:        mod6Req.Alphabet,
		Transitions:     mod6Req.Transitions,
	}
	makeLongOracle := func() (*angluin.ExactDFAOracle, error) {
		orc, oErr := angluin.NewExactDFAOracle(mod6Req)
		if oErr != nil {
			return nil, oErr
		}
		orc.CustomCounterexampleFn = func(hyp *angluin.DFA, shortest []string) []string {
			prefix := make([]string, 180)
			for i := range prefix {
				prefix[i] = "b"
			}
			cand := append(prefix, shortest...)
			tAns, _ := targetMod6.Accepts(cand)
			hAns, _ := hyp.Accepts(cand)
			if tAns != hAns {
				return cand
			}
			return shortest
		}
		return orc, nil
	}

	tableOracle, err := makeLongOracle()
	if err != nil {
		return nil, err
	}
	tableRes, err := angluin.LearnDFATableWithOracle(tableOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnDFATableWithOracle: %w", err)
	}

	treeOracle, err := makeLongOracle()
	if err != nil {
		return nil, err
	}
	treeRes, err := angluin.LearnDFADiscriminationTree(treeOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnDFADiscriminationTree: %w", err)
	}
	rsSavingsOK := treeRes.MinimalCanonicalVerified && treeRes.LearnedDFA.NumStates == 6 &&
		treeRes.MembershipQueriesCount*3 < tableRes.MembershipQueriesCount

	// Shahbaz-Groz Active Mealy Machine Learning on 4-state TCP protocol transducer
	tcpTarget := &angluin.MealyMachine{
		NumStates:     4,
		StartState:    0,
		InputAlphabet: []string{"SYN", "ACK", "DATA", "FIN", "RST"},
		Transitions: []angluin.MealyTransition{
			{From: 0, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 0, Input: "ACK", To: 0, Output: "RST"},
			{From: 0, Input: "DATA", To: 0, Output: "RST"},
			{From: 0, Input: "FIN", To: 0, Output: "RST"},
			{From: 0, Input: "RST", To: 0, Output: "NONE"},
			{From: 1, Input: "SYN", To: 1, Output: "SYN+ACK"},
			{From: 1, Input: "ACK", To: 2, Output: "ESTABLISHED_OK"},
			{From: 1, Input: "DATA", To: 1, Output: "IGNORE"},
			{From: 1, Input: "FIN", To: 0, Output: "FIN+ACK"},
			{From: 1, Input: "RST", To: 0, Output: "CLOSED_RST"},
			{From: 2, Input: "SYN", To: 0, Output: "RST"},
			{From: 2, Input: "ACK", To: 2, Output: "NOP"},
			{From: 2, Input: "DATA", To: 2, Output: "DATA_ACK"},
			{From: 2, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 2, Input: "RST", To: 0, Output: "CLOSED_RST"},
			{From: 3, Input: "SYN", To: 0, Output: "RST"},
			{From: 3, Input: "ACK", To: 0, Output: "CLOSED_OK"},
			{From: 3, Input: "DATA", To: 3, Output: "REJECT"},
			{From: 3, Input: "FIN", To: 3, Output: "ACK_FIN"},
			{From: 3, Input: "RST", To: 0, Output: "CLOSED_RST"},
		},
	}
	mealyOracle, err := angluin.NewExactMealyOracle(tcpTarget)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: NewExactMealyOracle: %w", err)
	}
	mealyRes, err := angluin.LearnMealyMachine(mealyOracle)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: LearnMealyMachine: %w", err)
	}
	isoTCP, err := mealyRes.LearnedMachine.IsIsomorphicTo(tcpTarget)
	if err != nil {
		return nil, fmt.Errorf("ai/wave10: IsIsomorphicTo: %w", err)
	}
	mealyOK := mealyRes.MinimalCanonicalVerified && mealyRes.LearnedMachine.NumStates == 4 && isoTCP

	cp2OK := pdCP2.OrientableZ && pdCP2.IntegralPoincareDualityHolds && pdCP2.MiddleIntersectionDetAbs == 1
	allOK := pdT2.OrientableZ &&
		pdT2.IntegralPoincareDualityHolds &&
		pdT2.MiddleIntersectionDetAbs == 1 &&
		cp2OK &&
		!pdKlein.OrientableZ &&
		!pdKlein.IntegralPoincareDualityHolds &&
		pdKlein.Mod2PoincareDualityHolds &&
		postnikovSeparated &&
		whDeg1.IsIntegralHomotopyEquivalence &&
		whiteheadDeg2RationalOnly &&
		rsSavingsOK &&
		mealyOK

	return &PoincarePostnikovAngluinReport{
		GentzenVersion:                      gentzen.Version,
		AngluinVersion:                      angluin.Version,
		TorusOrientableZ:                    pdT2.OrientableZ,
		TorusIntegralPoincareDualityOK:      pdT2.IntegralPoincareDualityHolds,
		TorusMiddleIntersectionDetAbs:       pdT2.MiddleIntersectionDetAbs,
		CP2KuehnelIntegralPoincareDualityOK: cp2OK,
		KleinOrientableZ:                    pdKlein.OrientableZ,
		KleinIntegralPoincareDualityOK:      pdKlein.IntegralPoincareDualityHolds,
		KleinMod2PoincareDualityOK:          pdKlein.Mod2PoincareDualityHolds,
		PostnikovS2NonTrivialKInvariant:     p4S2.HasNonTrivialKInvariant,
		PostnikovS2SeparatedFromEMProduct:   postnikovSeparated,
		WhiteheadDeg1IntegralEquivalence:    whDeg1.IsIntegralHomotopyEquivalence,
		WhiteheadDeg2RationalOnlyVerified:   whiteheadDeg2RationalOnly,
		AngluinTreeMinimalStates:            treeRes.LearnedDFA.NumStates,
		AngluinTreeMembershipQueries:        treeRes.MembershipQueriesCount,
		AngluinTableMembershipQueries:       tableRes.MembershipQueriesCount,
		AngluinRivestSchapireSavingsOK:      rsSavingsOK,
		MealyTCPLearnedStates:               mealyRes.LearnedMachine.NumStates,
		MealyTCPCanonicalIsomorphicOK:       mealyOK,
		AllCertified:                        allOK,
	}, nil
}
