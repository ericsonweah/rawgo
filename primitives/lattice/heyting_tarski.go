package lattice

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrInvalidPoset indicates a carrier relation that violates reflexivity, antisymmetry, or transitivity.
	ErrInvalidPoset = errors.New("lattice: relation violates poset axioms (reflexivity, antisymmetry, or transitivity)")
	// ErrIncompleteLattice indicates a finite poset lacking unique greatest lower bounds (meet) or least upper bounds (join).
	ErrIncompleteLattice = errors.New("lattice: poset is not a complete lattice (missing unique meet or join)")
	// ErrNonDistributiveHeyting indicates a complete lattice violating infinite/finite meet-join distributivity required by a Heyting algebra.
	ErrNonDistributiveHeyting = errors.New("lattice: lattice is non-distributive and cannot form a Complete Heyting Algebra")
	// ErrNonMonotoneOperator indicates an operator F : L -> L that violates order preservation a <= b => F(a) <= F(b).
	ErrNonMonotoneOperator = errors.New("lattice: operator is not monotone with respect to lattice partial order")
)

// FiniteLattice represents a verified finite complete lattice (L, <=, Meet, Join, Bottom, Top).
type FiniteLattice struct {
	Size          int      `json:"size"`
	Labels        []string `json:"labels"`
	Leq           [][]bool `json:"leq"`
	MeetTable     [][]int  `json:"meet_table"`
	JoinTable     [][]int  `json:"join_table"`
	Bottom        int      `json:"bottom"`
	Top           int      `json:"top"`
	Distributive  bool     `json:"distributive"`
	BooleanAlg    bool     `json:"boolean_algebra"`
}

// NewFiniteLattice validates poset axioms on leq (n x n) and constructs exact Meet/Join tables,
// Bottom/Top elements, and Distributivity / Boolean-complementarity classifications.
func NewFiniteLattice(labels []string, leq [][]bool) (*FiniteLattice, error) {
	n := len(leq)
	if n == 0 {
		return nil, ErrInvalidPoset
	}
	for i := 0; i < n; i++ {
		if len(leq[i]) != n {
			return nil, ErrInvalidPoset
		}
	}
	normLabels := make([]string, n)
	for i := 0; i < n; i++ {
		if i < len(labels) && labels[i] != "" {
			normLabels[i] = labels[i]
		} else {
			normLabels[i] = fmt.Sprintf("e%d", i)
		}
	}

	// 1. Verify Reflexivity, Antisymmetry, and Transitivity
	for i := 0; i < n; i++ {
		if !leq[i][i] {
			return nil, fmt.Errorf("%w: element %s is not reflexive", ErrInvalidPoset, normLabels[i])
		}
		for j := 0; j < n; j++ {
			if i != j && leq[i][j] && leq[j][i] {
				return nil, fmt.Errorf("%w: antisymmetry violated between %s and %s", ErrInvalidPoset, normLabels[i], normLabels[j])
			}
			if leq[i][j] {
				for k := 0; k < n; k++ {
					if leq[j][k] && !leq[i][k] {
						return nil, fmt.Errorf("%w: transitivity violated on %s <= %s <= %s", ErrInvalidPoset, normLabels[i], normLabels[j], normLabels[k])
					}
				}
			}
		}
	}

	leqCopy := make([][]bool, n)
	for i := 0; i < n; i++ {
		leqCopy[i] = append([]bool(nil), leq[i]...)
	}

	lat := &FiniteLattice{
		Size:      n,
		Labels:    normLabels,
		Leq:       leqCopy,
		MeetTable: make([][]int, n),
		JoinTable: make([][]int, n),
		Bottom:    -1,
		Top:       -1,
	}

	// 2. Find unique Bottom and Top
	for x := 0; x < n; x++ {
		isBot, isTop := true, true
		for y := 0; y < n; y++ {
			if !leq[x][y] {
				isBot = false
			}
			if !leq[y][x] {
				isTop = false
			}
		}
		if isBot {
			lat.Bottom = x
		}
		if isTop {
			lat.Top = x
		}
	}
	if lat.Bottom < 0 || lat.Top < 0 {
		return nil, fmt.Errorf("%w: missing global Bottom or Top", ErrIncompleteLattice)
	}

	// 3. Compute binary Meet (GLB) and Join (LUB) for every pair (a, b)
	for a := 0; a < n; a++ {
		lat.MeetTable[a] = make([]int, n)
		lat.JoinTable[a] = make([]int, n)
		for b := 0; b < n; b++ {
			glb, okM := uniqueGLB(leq, []int{a, b})
			lub, okJ := uniqueLUB(leq, []int{a, b})
			if !okM || !okJ {
				return nil, fmt.Errorf("%w: pair (%s, %s) lacks unique GLB or LUB", ErrIncompleteLattice, normLabels[a], normLabels[b])
			}
			lat.MeetTable[a][b] = glb
			lat.JoinTable[a][b] = lub
		}
	}

	// 4. Classify Distributivity: a ^ (b v c) == (a ^ b) v (a ^ c)
	dist := true
	for a := 0; a < n && dist; a++ {
		for b := 0; b < n && dist; b++ {
			for c := 0; c < n; c++ {
				lhs := lat.MeetTable[a][lat.JoinTable[b][c]]
				rhs := lat.JoinTable[lat.MeetTable[a][b]][lat.MeetTable[a][c]]
				if lhs != rhs {
					dist = false
					break
				}
			}
		}
	}
	lat.Distributive = dist

	// 5. Classify Boolean Algebra: distributive + every element has a complement
	boolAlg := dist
	if boolAlg {
		for a := 0; a < n; a++ {
			hasComp := false
			for b := 0; b < n; b++ {
				if lat.MeetTable[a][b] == lat.Bottom && lat.JoinTable[a][b] == lat.Top {
					hasComp = true
					break
				}
			}
			if !hasComp {
				boolAlg = false
				break
			}
		}
	}
	lat.BooleanAlg = boolAlg
	return lat, nil
}

func uniqueGLB(leq [][]bool, elems []int) (int, bool) {
	n := len(leq)
	var lbs []int
	for c := 0; c < n; c++ {
		ok := true
		for _, e := range elems {
			if !leq[c][e] {
				ok = false
				break
			}
		}
		if ok {
			lbs = append(lbs, c)
		}
	}
	for _, g := range lbs {
		greatest := true
		for _, other := range lbs {
			if !leq[other][g] {
				greatest = false
				break
			}
		}
		if greatest {
			return g, true
		}
	}
	return -1, false
}

func uniqueLUB(leq [][]bool, elems []int) (int, bool) {
	n := len(leq)
	var ubs []int
	for c := 0; c < n; c++ {
		ok := true
		for _, e := range elems {
			if !leq[e][c] {
				ok = false
				break
			}
		}
		if ok {
			ubs = append(ubs, c)
		}
	}
	for _, l := range ubs {
		least := true
		for _, other := range ubs {
			if !leq[l][other] {
				least = false
				break
			}
		}
		if least {
			return l, true
		}
	}
	return -1, false
}

// MeetAll computes the exact greatest lower bound /\ S (returning Top on empty S).
func (l *FiniteLattice) MeetAll(elems []int) int {
	acc := l.Top
	for _, e := range elems {
		acc = l.MeetTable[acc][e]
	}
	return acc
}

// JoinAll computes the exact least upper bound \/ S (returning Bottom on empty S).
func (l *FiniteLattice) JoinAll(elems []int) int {
	acc := l.Bottom
	for _, e := range elems {
		acc = l.JoinTable[acc][e]
	}
	return acc
}

// --- Complete Heyting Algebras (Intuitionistic Algebraic Semantics) ---

// CompleteHeytingAlgebra equips a distributive complete lattice with Heyting implication (a => b)
// and intuitionistic pseudo-complement (~a := a => Bottom).
type CompleteHeytingAlgebra struct {
	Lattice                        *FiniteLattice `json:"lattice"`
	ImpliesTable                   [][]int        `json:"implies_table"`
	PseudoComplement               []int          `json:"pseudo_complement"`
	DoubleNegation                 []int          `json:"double_negation"`
	AdjunctionVerified             bool           `json:"adjunction_verified"`
	ExcludedMiddleHoldsEverywhere  bool           `json:"excluded_middle_holds_everywhere"`
	NonLEMWitnesses                []string       `json:"non_lem_witnesses,omitempty"`
	DoubleNegNonElimWitnesses      []string       `json:"double_neg_non_elim_witnesses,omitempty"`
	GlivenkoDoubleNegLEMVerified   bool           `json:"glivenko_double_neg_lem_verified"`
	BrouwerTripleNegationVerified  bool           `json:"brouwer_triple_negation_verified"`
}

// NewCompleteHeytingAlgebra constructs and certifies a Complete Heyting Algebra over lat.
// Every finite distributive lattice is a Complete Heyting Algebra with unique residuation:
//   (a => b) = \/ { c in L | c ^ a <= b }
// satisfying c ^ a <= b  <=>  c <= (a => b).
func NewCompleteHeytingAlgebra(lat *FiniteLattice) (*CompleteHeytingAlgebra, error) {
	if lat == nil {
		return nil, ErrInvalidPoset
	}
	if !lat.Distributive {
		return nil, ErrNonDistributiveHeyting
	}
	n := lat.Size
	imp := make([][]int, n)
	neg := make([]int, n)
	dneg := make([]int, n)

	for a := 0; a < n; a++ {
		imp[a] = make([]int, n)
		for b := 0; b < n; b++ {
			var cands []int
			for c := 0; c < n; c++ {
				if lat.Leq[lat.MeetTable[c][a]][b] {
					cands = append(cands, c)
				}
			}
			imp[a][b] = lat.JoinAll(cands)
		}
		neg[a] = imp[a][lat.Bottom]
	}
	for a := 0; a < n; a++ {
		dneg[a] = neg[neg[a]]
	}

	// Certify Heyting Adjunction across all triples (c, a, b): c ^ a <= b <=> c <= (a => b)
	adjOK := true
	for c := 0; c < n && adjOK; c++ {
		for a := 0; a < n && adjOK; a++ {
			for b := 0; b < n; b++ {
				lhs := lat.Leq[lat.MeetTable[c][a]][b]
				rhs := lat.Leq[c][imp[a][b]]
				if lhs != rhs {
					adjOK = false
					break
				}
			}
		}
	}

	// Inspect Law of Excluded Middle (a v ~a == Top), Double-Negation Elimination (~~a == a),
	// Glivenko's Theorem (~~(a v ~a) == Top), and Brouwer's Triple Negation Law (~~~a == ~a).
	lemAll := true
	glivenkoOK := true
	brouwerOK := true
	var nonLEM []string
	var nonDNE []string

	for a := 0; a < n; a++ {
		lemElem := lat.JoinTable[a][neg[a]]
		if lemElem != lat.Top {
			lemAll = false
			nonLEM = append(nonLEM, fmt.Sprintf("%s (a v ~a = %s != %s)", lat.Labels[a], lat.Labels[lemElem], lat.Labels[lat.Top]))
		}
		if dneg[a] != a {
			nonDNE = append(nonDNE, fmt.Sprintf("%s (~~a = %s != %s)", lat.Labels[a], lat.Labels[dneg[a]], lat.Labels[a]))
		}
		if neg[neg[lemElem]] != lat.Top {
			glivenkoOK = false
		}
		if neg[dneg[a]] != neg[a] {
			brouwerOK = false
		}
	}

	return &CompleteHeytingAlgebra{
		Lattice:                       lat,
		ImpliesTable:                  imp,
		PseudoComplement:              neg,
		DoubleNegation:                dneg,
		AdjunctionVerified:            adjOK,
		ExcludedMiddleHoldsEverywhere: lemAll,
		NonLEMWitnesses:               nonLEM,
		DoubleNegNonElimWitnesses:     nonDNE,
		GlivenkoDoubleNegLEMVerified:  glivenkoOK,
		BrouwerTripleNegationVerified: brouwerOK,
	}, nil
}

// NewKripkeOpenSetHeytingAlgebra constructs the canonical topological Complete Heyting Algebra O(W, <=)
// of upward-closed subsets (Alexandrov opens) over a finite preorder (0..numWorlds-1) generated by edges.
// Non-discrete Kripke frames produce genuine non-Boolean intuitionistic Heyting algebras where
// U v ~U != Top (Excluded Middle fails) while ~~(U v ~U) == Top (Glivenko holds).
func NewKripkeOpenSetHeytingAlgebra(numWorlds int, edges [][2]int) (*CompleteHeytingAlgebra, error) {
	if numWorlds <= 0 || numWorlds > 12 {
		return nil, fmt.Errorf("%w: numWorlds must be in [1, 12]", ErrInvalidPoset)
	}
	reach := make([][]bool, numWorlds)
	for i := 0; i < numWorlds; i++ {
		reach[i] = make([]bool, numWorlds)
		reach[i][i] = true
	}
	for _, e := range edges {
		if e[0] < 0 || e[0] >= numWorlds || e[1] < 0 || e[1] >= numWorlds {
			return nil, ErrInvalidPoset
		}
		reach[e[0]][e[1]] = true
	}
	// Floyd-Warshall reflexive-transitive closure
	for k := 0; k < numWorlds; k++ {
		for i := 0; i < numWorlds; i++ {
			for j := 0; j < numWorlds; j++ {
				if reach[i][k] && reach[k][j] {
					reach[i][j] = true
				}
			}
		}
	}

	// Enumerate all upward-closed subsets mask in [0, 2^numWorlds):
	// mask is open iff (w in mask and w <= u) => u in mask.
	var opens []int
	var labels []string
	totalMasks := 1 << numWorlds
	for mask := 0; mask < totalMasks; mask++ {
		upwardClosed := true
		for w := 0; w < numWorlds && upwardClosed; w++ {
			if (mask & (1 << w)) != 0 {
				for u := 0; u < numWorlds; u++ {
					if reach[w][u] && (mask&(1<<u)) == 0 {
						upwardClosed = false
						break
					}
				}
			}
		}
		if upwardClosed {
			opens = append(opens, mask)
			labels = append(labels, formatWorldSet(mask, numWorlds))
		}
	}

	m := len(opens)
	leq := make([][]bool, m)
	for i := 0; i < m; i++ {
		leq[i] = make([]bool, m)
		for j := 0; j < m; j++ {
			leq[i][j] = (opens[i] & opens[j]) == opens[i]
		}
	}
	lat, err := NewFiniteLattice(labels, leq)
	if err != nil {
		return nil, err
	}
	return NewCompleteHeytingAlgebra(lat)
}

func formatWorldSet(mask, numWorlds int) string {
	if mask == 0 {
		return "{}"
	}
	var parts []string
	for w := 0; w < numWorlds; w++ {
		if (mask & (1 << w)) != 0 {
			parts = append(parts, fmt.Sprintf("w%d", w))
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// --- Knaster-Tarski Fixed-Point Theorem Solver ---

// KnasterTarskiReport summarizes monotone fixed-point computation and Tarski duality verification.
type KnasterTarskiReport struct {
	MonotoneVerified               bool     `json:"monotone_verified"`
	LeastFixedPoint                int      `json:"least_fixed_point"`
	LeastFixedPointLabel           string   `json:"least_fixed_point_label"`
	GreatestFixedPoint             int      `json:"greatest_fixed_point"`
	GreatestFixedPointLabel        string   `json:"greatest_fixed_point_label"`
	KleeneAscendingSteps           int      `json:"kleene_ascending_steps"`
	KleeneDescendingSteps          int      `json:"kleene_descending_steps"`
	AllFixedPoints                 []int    `json:"all_fixed_points"`
	AllFixedPointLabels            []string `json:"all_fixed_point_labels"`
	TarskiPreFixedMeetVerified     bool     `json:"tarski_pre_fixed_meet_verified"`
	TarskiPostFixedJoinVerified    bool     `json:"tarski_post_fixed_join_verified"`
	FixedPointsFormCompleteLattice bool     `json:"fixed_points_form_complete_lattice"`
}

// SolveKnasterTarskiFixedPoints verifies monotonicity of fn : L -> L, computes mu(fn) (LFP) and
// nu(fn) (GFP) via Kleene ascending/descending iteration, cross-verifies against Tarski's exact
// pre-fixed-point meet /\ {x | fn(x) <= x} and post-fixed-point join \/ {x | x <= fn(x)}, and
// certifies that Fix(fn) itself forms a complete lattice under the induced order.
func SolveKnasterTarskiFixedPoints(lat *FiniteLattice, fn func(int) int) (KnasterTarskiReport, error) {
	if lat == nil || fn == nil {
		return KnasterTarskiReport{}, ErrInvalidPoset
	}
	n := lat.Size
	fVals := make([]int, n)
	for x := 0; x < n; x++ {
		fx := fn(x)
		if fx < 0 || fx >= n {
			return KnasterTarskiReport{}, fmt.Errorf("lattice: operator output %d out of range [0, %d)", fx, n)
		}
		fVals[x] = fx
	}

	// 1. Verify monotonicity: x <= y => fn(x) <= fn(y)
	for x := 0; x < n; x++ {
		for y := 0; y < n; y++ {
			if lat.Leq[x][y] && !lat.Leq[fVals[x]][fVals[y]] {
				return KnasterTarskiReport{}, fmt.Errorf("%w: %s <= %s but F(%s)=%s !<= F(%s)=%s",
					ErrNonMonotoneOperator, lat.Labels[x], lat.Labels[y],
					lat.Labels[x], lat.Labels[fVals[x]], lat.Labels[y], lat.Labels[fVals[y]])
			}
		}
	}

	// 2. Kleene ascending chain from Bottom -> LFP
	lfp := lat.Bottom
	ascSteps := 0
	for lfp != fVals[lfp] {
		lfp = fVals[lfp]
		ascSteps++
	}

	// 3. Kleene descending chain from Top -> GFP
	gfp := lat.Top
	descSteps := 0
	for gfp != fVals[gfp] {
		gfp = fVals[gfp]
		descSteps++
	}

	// 4. Tarski pre-fixed points {x | F(x) <= x} & post-fixed points {x | x <= F(x)} & Fix(F)
	var preFixed, postFixed, fixed []int
	var fixedLabels []string
	for x := 0; x < n; x++ {
		if lat.Leq[fVals[x]][x] {
			preFixed = append(preFixed, x)
		}
		if lat.Leq[x][fVals[x]] {
			postFixed = append(postFixed, x)
		}
		if fVals[x] == x {
			fixed = append(fixed, x)
			fixedLabels = append(fixedLabels, lat.Labels[x])
		}
	}
	tarskiLFP := lat.MeetAll(preFixed)
	tarskiGFP := lat.JoinAll(postFixed)

	// 5. Certify Knaster-Tarski theorem's full conclusion: (Fix(F), <=) is itself a complete lattice!
	subLeq := make([][]bool, len(fixed))
	for i := range fixed {
		subLeq[i] = make([]bool, len(fixed))
		for j := range fixed {
			subLeq[i][j] = lat.Leq[fixed[i]][fixed[j]]
		}
	}
	_, subErr := NewFiniteLattice(fixedLabels, subLeq)

	return KnasterTarskiReport{
		MonotoneVerified:               true,
		LeastFixedPoint:                lfp,
		LeastFixedPointLabel:           lat.Labels[lfp],
		GreatestFixedPoint:             gfp,
		GreatestFixedPointLabel:        lat.Labels[gfp],
		KleeneAscendingSteps:           ascSteps,
		KleeneDescendingSteps:          descSteps,
		AllFixedPoints:                 fixed,
		AllFixedPointLabels:            fixedLabels,
		TarskiPreFixedMeetVerified:     lfp == tarskiLFP && fVals[lfp] == lfp,
		TarskiPostFixedJoinVerified:    gfp == tarskiGFP && fVals[gfp] == gfp,
		FixedPointsFormCompleteLattice: subErr == nil,
	}, nil
}

// --- Cousot-Cousot Abstract Interpretation Galois Connection Verifier ---

// GaloisConnectionReport certifies an abstract-interpretation Galois connection (C, <=) <==>(alpha, gamma) (A, <=).
type GaloisConnectionReport struct {
	AlphaMonotoneVerified           bool   `json:"alpha_monotone_verified"`
	GammaMonotoneVerified           bool   `json:"gamma_monotone_verified"`
	AdjunctionEquivalenceVerified   bool   `json:"adjunction_equivalence_verified"`
	ClosureExtensiveVerified        bool   `json:"closure_extensive_verified"`
	KernelReductiveVerified         bool   `json:"kernel_reductive_verified"`
	TransferSoundnessVerified       bool   `json:"transfer_soundness_verified"`
	FixedPointOverApproxVerified    bool   `json:"fixed_point_over_approx_verified"`
	ConcreteLFPLabel                string `json:"concrete_lfp_label,omitempty"`
	AbstractLFPLabel                string `json:"abstract_lfp_label,omitempty"`
	ConcretizedAbstractLFPLabel     string `json:"concretized_abstract_lfp_label,omitempty"`
}

// VerifyGaloisConnection verifies that (alpha, gamma) forms a valid Galois connection between
// concrete and abstract complete lattices:
//   forall c in C, a in A:  alpha(c) <=_A a  <=>  c <=_C gamma(a)
// When concreteStep and abstractStep are also non-nil, it additionally verifies local transfer
// soundness alpha(F_C(c)) <=_A F_A(alpha(c)) and global fixed-point soundness alpha(lfp(F_C)) <=_A lfp(F_A).
func VerifyGaloisConnection(
	concrete, abstract *FiniteLattice,
	alpha, gamma func(int) int,
	concreteStep, abstractStep func(int) int,
) (GaloisConnectionReport, error) {
	if concrete == nil || abstract == nil || alpha == nil || gamma == nil {
		return GaloisConnectionReport{}, ErrInvalidPoset
	}
	var rep GaloisConnectionReport

	aVals := make([]int, concrete.Size)
	for c := 0; c < concrete.Size; c++ {
		v := alpha(c)
		if v < 0 || v >= abstract.Size {
			return rep, fmt.Errorf("lattice: alpha(%d)=%d out of range", c, v)
		}
		aVals[c] = v
	}
	gVals := make([]int, abstract.Size)
	for a := 0; a < abstract.Size; a++ {
		v := gamma(a)
		if v < 0 || v >= concrete.Size {
			return rep, fmt.Errorf("lattice: gamma(%d)=%d out of range", a, v)
		}
		gVals[a] = v
	}

	rep.AlphaMonotoneVerified = true
	for c1 := 0; c1 < concrete.Size; c1++ {
		for c2 := 0; c2 < concrete.Size; c2++ {
			if concrete.Leq[c1][c2] && !abstract.Leq[aVals[c1]][aVals[c2]] {
				rep.AlphaMonotoneVerified = false
			}
		}
	}

	rep.GammaMonotoneVerified = true
	for a1 := 0; a1 < abstract.Size; a1++ {
		for a2 := 0; a2 < abstract.Size; a2++ {
			if abstract.Leq[a1][a2] && !concrete.Leq[gVals[a1]][gVals[a2]] {
				rep.GammaMonotoneVerified = false
			}
		}
	}

	rep.AdjunctionEquivalenceVerified = true
	for c := 0; c < concrete.Size; c++ {
		for a := 0; a < abstract.Size; a++ {
			if abstract.Leq[aVals[c]][a] != concrete.Leq[c][gVals[a]] {
				rep.AdjunctionEquivalenceVerified = false
			}
		}
	}

	rep.ClosureExtensiveVerified = true
	for c := 0; c < concrete.Size; c++ {
		if !concrete.Leq[c][gVals[aVals[c]]] {
			rep.ClosureExtensiveVerified = false
		}
	}

	rep.KernelReductiveVerified = true
	for a := 0; a < abstract.Size; a++ {
		if !abstract.Leq[aVals[gVals[a]]][a] {
			rep.KernelReductiveVerified = false
		}
	}

	if concreteStep != nil && abstractStep != nil {
		cKT, err := SolveKnasterTarskiFixedPoints(concrete, concreteStep)
		if err != nil {
			return rep, err
		}
		aKT, err := SolveKnasterTarskiFixedPoints(abstract, abstractStep)
		if err != nil {
			return rep, err
		}
		rep.TransferSoundnessVerified = true
		for c := 0; c < concrete.Size; c++ {
			if !abstract.Leq[aVals[concreteStep(c)]][abstractStep(aVals[c])] {
				rep.TransferSoundnessVerified = false
			}
		}
		rep.FixedPointOverApproxVerified = abstract.Leq[aVals[cKT.LeastFixedPoint]][aKT.LeastFixedPoint] &&
			concrete.Leq[cKT.LeastFixedPoint][gVals[aKT.LeastFixedPoint]]
		rep.ConcreteLFPLabel = cKT.LeastFixedPointLabel
		rep.AbstractLFPLabel = aKT.LeastFixedPointLabel
		rep.ConcretizedAbstractLFPLabel = concrete.Labels[gVals[aKT.LeastFixedPoint]]
	} else {
		rep.TransferSoundnessVerified = true
		rep.FixedPointOverApproxVerified = true
	}

	return rep, nil
}

// BuildSignGaloisAbstractInterpretationBenchmark builds the powerset concrete domain P({-1, 0, +1})
// (8 elements) and the 5-element Sign abstract lattice {Bot, Zero, NonPos, NonNeg, Top} for a guarded
// accumulator loop starting at {0} and stepping x -> x + 1 capped at +1 (`S := {0} U {min(x+1, +1) | x in S}`),
// proving concrete LFP = {0, +1}, abstract LFP = NonNeg, and sound Galois over-approximation!
func BuildSignGaloisAbstractInterpretationBenchmark() (GaloisConnectionReport, error) {
	// Concrete lattice: subsets of {-1 (bit 0), 0 (bit 1), +1 (bit 2)} -> masks 0..7
	cLabels := make([]string, 8)
	cLeq := make([][]bool, 8)
	elems := []string{"-1", "0", "+1"}
	for m := 0; m < 8; m++ {
		var parts []string
		for b := 0; b < 3; b++ {
			if (m & (1 << b)) != 0 {
				parts = append(parts, elems[b])
			}
		}
		cLabels[m] = "{" + strings.Join(parts, ",") + "}"
		cLeq[m] = make([]bool, 8)
		for m2 := 0; m2 < 8; m2++ {
			cLeq[m][m2] = (m & m2) == m
		}
	}
	cLat, err := NewFiniteLattice(cLabels, cLeq)
	if err != nil {
		return GaloisConnectionReport{}, err
	}

	// Abstract lattice: 0=Bot({}), 1=Zero({0}), 2=NonPos({-1,0}), 3=NonNeg({0,+1}), 4=Top({-1,0,+1})
	aLabels := []string{"Bot", "Zero", "NonPos", "NonNeg", "Top"}
	aMasks := []int{0, 0b010, 0b011, 0b110, 0b111}
	aLeq := make([][]bool, 5)
	for i := 0; i < 5; i++ {
		aLeq[i] = make([]bool, 5)
		for j := 0; j < 5; j++ {
			aLeq[i][j] = (aMasks[i] & aMasks[j]) == aMasks[i]
		}
	}
	aLat, err := NewFiniteLattice(aLabels, aLeq)
	if err != nil {
		return GaloisConnectionReport{}, err
	}

	alpha := func(cMask int) int {
		// Least abstract element whose concretization mask superset-contains cMask
		best := 4 // Top
		for a := 0; a < 5; a++ {
			if (cMask&aMasks[a]) == cMask && aLeq[a][best] {
				best = a
			}
		}
		return best
	}
	gamma := func(a int) int {
		return aMasks[a]
	}

	// Concrete loop transfer F_C(S) = {0} U { clamp(x + 1, -1, +1) | x in S }
	concreteStep := func(mask int) int {
		out := 0b010 // initial state 0
		if (mask & 0b001) != 0 { // -1 + 1 = 0
			out |= 0b010
		}
		if (mask & 0b010) != 0 { // 0 + 1 = +1
			out |= 0b100
		}
		if (mask & 0b100) != 0 { // +1 clamped = +1
			out |= 0b100
		}
		return out
	}
	// Best sound abstract transformer F_A := alpha o F_C o gamma
	abstractStep := func(a int) int {
		return alpha(concreteStep(gamma(a)))
	}

	return VerifyGaloisConnection(cLat, aLat, alpha, gamma, concreteStep, abstractStep)
}
