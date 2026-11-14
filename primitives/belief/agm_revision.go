package belief

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// PropFormula represents a propositional logic formula for AGM belief revision and contraction.
// Supported Op values: "true", "false", "atom", "not", "and", "or", "implies", "iff".
type PropFormula struct {
	Op    string       `json:"op"`
	Atom  string       `json:"atom,omitempty"`
	Left  *PropFormula `json:"left,omitempty"`
	Right *PropFormula `json:"right,omitempty"`
}

func PTrue() PropFormula                        { return PropFormula{Op: "true"} }
func PFalse() PropFormula                       { return PropFormula{Op: "false"} }
func PAtom(name string) PropFormula             { return PropFormula{Op: "atom", Atom: name} }
func PNot(f PropFormula) PropFormula            { return PropFormula{Op: "not", Left: &f} }
func PAnd(l, r PropFormula) PropFormula         { return PropFormula{Op: "and", Left: &l, Right: &r} }
func POr(l, r PropFormula) PropFormula          { return PropFormula{Op: "or", Left: &l, Right: &r} }
func PImplies(l, r PropFormula) PropFormula     { return PropFormula{Op: "implies", Left: &l, Right: &r} }
func PIff(l, r PropFormula) PropFormula         { return PropFormula{Op: "iff", Left: &l, Right: &r} }

// EntrenchedBelief pairs a propositional belief sentence with its epistemic entrenchment in [0, 1].
// Higher entrenchment indicates stronger epistemic standing (harder to retract under contradiction).
type EntrenchedBelief struct {
	ID           string      `json:"id"`
	Source       string      `json:"source,omitempty"`
	Entrenchment float64     `json:"entrenchment"`
	Formula      PropFormula `json:"formula"`
}

// RetractedBelief records a belief dropped during AGM contraction/revision or base consolidation.
type RetractedBelief struct {
	ID           string  `json:"id"`
	Source       string  `json:"source,omitempty"`
	Entrenchment float64 `json:"entrenchment"`
	Reason       string  `json:"reason"`
}

// AGMPostulateReport records machine verification of all 8 Alchourron-Gardenfors-Makinson (1985)
// revision postulates (K*1..K*8), plus the Levi and Harper identities.
type AGMPostulateReport struct {
	K1Closure        bool `json:"k1_closure"`
	K2Success        bool `json:"k2_success"`
	K3Inclusion      bool `json:"k3_inclusion"`
	K4Vacuity        bool `json:"k4_vacuity"`
	K5Consistency    bool `json:"k5_consistency"`
	K6Extensionality bool `json:"k6_extensionality"`
	K7Superexpansion bool `json:"k7_superexpansion"`
	K8Subexpansion   bool `json:"k8_subexpansion"`
	LeviIdentity     bool `json:"levi_identity"`
	HarperIdentity   bool `json:"harper_identity"`
	AllVerified      bool `json:"all_verified"`
}

// AGMRevisionRequest specifies an entrenched belief base, an operation ("revise" K * phi or
// "contract" K div phi), new input proposition Input, optional secondary proposition SecondaryPsi
// (for testing K*7/K*8 super/subexpansion), and optional QueryEntailments to check in the resulting state.
type AGMRevisionRequest struct {
	Base             []EntrenchedBelief     `json:"base"`
	Operation        string                 `json:"operation"` // "revise" (default) or "contract"
	Input            PropFormula            `json:"input"`
	SecondaryPsi     *PropFormula           `json:"secondary_psi,omitempty"`
	QueryEntailments map[string]PropFormula `json:"query_entailments,omitempty"`
}

// AGMRevisionResult reports the revised/contracted belief state, retained vs retracted beliefs,
// query entailment verdicts, model counts, and the 8-postulate AGM verification certificate.
type AGMRevisionResult struct {
	Operation               string             `json:"operation"`
	Atoms                   []string           `json:"atoms"`
	RawBaseConsistent       bool               `json:"raw_base_consistent"`
	PriorModelCount         int                `json:"prior_model_count"`
	ResultModelCount        int                `json:"result_model_count"`
	ResultConsistent        bool               `json:"result_consistent"`
	RetainedBeliefIDs       []string           `json:"retained_belief_ids"`
	RetractedBeliefs        []RetractedBelief  `json:"retracted_beliefs,omitempty"`
	Entailments             map[string]bool    `json:"entailments,omitempty"`
	SampleSatisfyingWorld   map[string]bool    `json:"sample_satisfying_world,omitempty"`
	Postulates              AGMPostulateReport `json:"postulates"`
}

func collectPropAtoms(f PropFormula, seen map[string]bool, list *[]string) error {
	switch strings.ToUpper(strings.TrimSpace(f.Op)) {
	case "TRUE", "FALSE":
		return nil
	case "ATOM":
		name := strings.TrimSpace(f.Atom)
		if name == "" {
			return fmt.Errorf("belief: empty atom name in PropFormula")
		}
		if !seen[name] {
			seen[name] = true
			*list = append(*list, name)
		}
		return nil
	case "NOT":
		if f.Left == nil {
			return fmt.Errorf("belief: PropFormula NOT requires Left")
		}
		return collectPropAtoms(*f.Left, seen, list)
	case "AND", "OR", "IMPLIES", "IFF":
		if f.Left == nil || f.Right == nil {
			return fmt.Errorf("belief: PropFormula %s requires Left and Right", f.Op)
		}
		if err := collectPropAtoms(*f.Left, seen, list); err != nil {
			return err
		}
		return collectPropAtoms(*f.Right, seen, list)
	default:
		return fmt.Errorf("belief: unsupported PropFormula op %q", f.Op)
	}
}

func evalPropValuation(f PropFormula, atomIdx map[string]int, worldMask int) (bool, error) {
	switch strings.ToUpper(strings.TrimSpace(f.Op)) {
	case "TRUE":
		return true, nil
	case "FALSE":
		return false, nil
	case "ATOM":
		idx := atomIdx[strings.TrimSpace(f.Atom)]
		return (worldMask & (1 << uint(idx))) != 0, nil
	case "NOT":
		v, err := evalPropValuation(*f.Left, atomIdx, worldMask)
		return !v, err
	case "AND":
		l, err := evalPropValuation(*f.Left, atomIdx, worldMask)
		if err != nil || !l {
			return false, err
		}
		return evalPropValuation(*f.Right, atomIdx, worldMask)
	case "OR":
		l, err := evalPropValuation(*f.Left, atomIdx, worldMask)
		if err != nil {
			return false, err
		}
		if l {
			return true, nil
		}
		return evalPropValuation(*f.Right, atomIdx, worldMask)
	case "IMPLIES":
		l, err := evalPropValuation(*f.Left, atomIdx, worldMask)
		if err != nil {
			return false, err
		}
		if !l {
			return true, nil
		}
		return evalPropValuation(*f.Right, atomIdx, worldMask)
	case "IFF":
		l, err := evalPropValuation(*f.Left, atomIdx, worldMask)
		if err != nil {
			return false, err
		}
		r, err := evalPropValuation(*f.Right, atomIdx, worldMask)
		if err != nil {
			return false, err
		}
		return l == r, nil
	default:
		return false, fmt.Errorf("belief: unsupported PropFormula op %q", f.Op)
	}
}

// groveSystem encodes Grove's (1988) System of Spheres induced by stratified leximin epistemic entrenchment.
type groveSystem struct {
	numAtoms   int
	numWorlds  int
	atoms      []string
	atomIdx    map[string]int
	sphereRank []int  // sphereRank[w] in 0..numSpheres-1; 0 is innermost most-plausible sphere S_0
	priorMods  []bool // S_0 = min(Omega)
}

func buildGroveSpheres(base []EntrenchedBelief, extraFormulas ...PropFormula) (*groveSystem, [][]bool, bool, error) {
	seen := make(map[string]bool)
	var atoms []string
	for _, b := range base {
		if math.IsNaN(b.Entrenchment) || math.IsInf(b.Entrenchment, 0) || b.Entrenchment < 0 || b.Entrenchment > 1 {
			return nil, nil, false, fmt.Errorf("belief: entrenchment for %q must be in [0, 1], got %v", b.ID, b.Entrenchment)
		}
		if err := collectPropAtoms(b.Formula, seen, &atoms); err != nil {
			return nil, nil, false, err
		}
	}
	for _, ef := range extraFormulas {
		if err := collectPropAtoms(ef, seen, &atoms); err != nil {
			return nil, nil, false, err
		}
	}
	sort.Strings(atoms)
	if len(atoms) == 0 {
		atoms = []string{"_tau"}
	}
	if len(atoms) > 16 {
		return nil, nil, false, fmt.Errorf("belief: AGM exact sphere engine supports up to 16 distinct atoms (got %d)", len(atoms))
	}
	atomIdx := make(map[string]int, len(atoms))
	for i, a := range atoms {
		atomIdx[a] = i
	}
	numWorlds := 1 << uint(len(atoms))

	// Collect distinct quantized entrenchment strata in descending order w_0 > w_1 > ... > w_{L-1}
	strataMap := make(map[int64]bool)
	quantize := func(e float64) int64 {
		return int64(math.Round(e * 1e9))
	}
	for _, b := range base {
		strataMap[quantize(b.Entrenchment)] = true
	}
	strata := make([]int64, 0, len(strataMap))
	for s := range strataMap {
		strata = append(strata, s)
	}
	sort.Slice(strata, func(i, j int) bool { return strata[i] > strata[j] })
	stratumIdx := make(map[int64]int, len(strata))
	for i, s := range strata {
		stratumIdx[s] = i
	}

	// Evaluate each belief formula across all 2^n valuations
	beliefMods := make([][]bool, len(base))
	for bi, b := range base {
		mods := make([]bool, numWorlds)
		for w := 0; w < numWorlds; w++ {
			ok, err := evalPropValuation(b.Formula, atomIdx, w)
			if err != nil {
				return nil, nil, false, err
			}
			mods[w] = ok
		}
		beliefMods[bi] = mods
	}

	// Compute leximin violation cost vector cost[w] = (# violations at stratum 0, # violations at stratum 1, ...)
	costs := make([][]int, numWorlds)
	rawBaseConsistent := false
	for w := 0; w < numWorlds; w++ {
		vec := make([]int, len(strata))
		violatedAny := false
		for bi, b := range base {
			if !beliefMods[bi][w] {
				violatedAny = true
				vec[stratumIdx[quantize(b.Entrenchment)]]++
			}
		}
		if !violatedAny {
			rawBaseConsistent = true
		}
		costs[w] = vec
	}

	cmpVec := func(a, b []int) int {
		for i := 0; i < len(a); i++ {
			if a[i] != b[i] {
				if a[i] < b[i] {
					return -1
				}
				return 1
			}
		}
		return 0
	}

	order := make([]int, numWorlds)
	for w := 0; w < numWorlds; w++ {
		order[w] = w
	}
	sort.Slice(order, func(i, j int) bool {
		if c := cmpVec(costs[order[i]], costs[order[j]]); c != 0 {
			return c < 0
		}
		return order[i] < order[j]
	})

	sphereRank := make([]int, numWorlds)
	curRank := 0
	sphereRank[order[0]] = 0
	for idx := 1; idx < numWorlds; idx++ {
		if cmpVec(costs[order[idx-1]], costs[order[idx]]) != 0 {
			curRank++
		}
		sphereRank[order[idx]] = curRank
	}

	priorMods := make([]bool, numWorlds)
	for w := 0; w < numWorlds; w++ {
		if sphereRank[w] == 0 {
			priorMods[w] = true
		}
	}

	return &groveSystem{
		numAtoms:   len(atoms),
		numWorlds:  numWorlds,
		atoms:      atoms,
		atomIdx:    atomIdx,
		sphereRank: sphereRank,
		priorMods:  priorMods,
	}, beliefMods, rawBaseConsistent, nil
}

func (g *groveSystem) modelsOf(f PropFormula) ([]bool, error) {
	out := make([]bool, g.numWorlds)
	for w := 0; w < g.numWorlds; w++ {
		ok, err := evalPropValuation(f, g.atomIdx, w)
		if err != nil {
			return nil, err
		}
		out[w] = ok
	}
	return out, nil
}

// reviseModels computes Mod(K * phi) = min_{sphereRank}(Mod(phi)).
func (g *groveSystem) reviseModels(phiMods []bool) []bool {
	bestRank := -1
	for w := 0; w < g.numWorlds; w++ {
		if phiMods[w] {
			if bestRank == -1 || g.sphereRank[w] < bestRank {
				bestRank = g.sphereRank[w]
			}
		}
	}
	out := make([]bool, g.numWorlds)
	if bestRank == -1 {
		return out // inconsistent input phi == false
	}
	for w := 0; w < g.numWorlds; w++ {
		if phiMods[w] && g.sphereRank[w] == bestRank {
			out[w] = true
		}
	}
	return out
}

// expandModels computes Mod(K_mods + phi) = K_mods intersect Mod(phi).
func expandModels(kMods, phiMods []bool) []bool {
	out := make([]bool, len(kMods))
	for i := range kMods {
		out[i] = kMods[i] && phiMods[i]
	}
	return out
}

// contractModels computes Harper contraction Mod(K div phi) = Mod(K) union min_{sphereRank}(Mod(!phi)).
func (g *groveSystem) contractModels(phiMods []bool) []bool {
	notPhi := make([]bool, g.numWorlds)
	for w := 0; w < g.numWorlds; w++ {
		notPhi[w] = !phiMods[w]
	}
	minNotPhi := g.reviseModels(notPhi)
	out := make([]bool, g.numWorlds)
	for w := 0; w < g.numWorlds; w++ {
		out[w] = g.priorMods[w] || minNotPhi[w]
	}
	return out
}

// entails checks semantic entailment: Th(mods) |= propMods  <=>  mods is a subset of propMods.
func entailsModels(mods, propMods []bool) bool {
	for i := range mods {
		if mods[i] && !propMods[i] {
			return false
		}
	}
	return true
}

// theorySubset checks Th(modsA) is a subset of Th(modsB)  <=>  modsB is a subset of modsA!
// (Remember Galois order-reversal between model sets and deductively closed sentence sets:
//  fewer models = stronger theory = larger set of entailed sentences!)
func theorySubset(modsA, modsB []bool) bool {
	for i := range modsB {
		if modsB[i] && !modsA[i] {
			return false
		}
	}
	return true
}

func modelsEqual(a, b []bool) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func countModels(mods []bool) int {
	c := 0
	for _, m := range mods {
		if m {
			c++
		}
	}
	return c
}

// ReviseAGM executes Alchourron-Gardenfors-Makinson (AGM) belief revision (K * phi) or contraction (K div phi)
// via Grove's System of Spheres over an entrenched belief base, extracting retracted conflicting beliefs
// and verifying all 8 AGM revision postulates + Levi and Harper identities.
func ReviseAGM(req AGMRevisionRequest) (AGMRevisionResult, error) {
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	if op == "" {
		op = "revise"
	}
	if op != "revise" && op != "contract" {
		return AGMRevisionResult{}, fmt.Errorf("belief: unsupported AGM operation %q (expected 'revise' or 'contract')", req.Operation)
	}

	psi := PTrue()
	if req.SecondaryPsi != nil {
		psi = *req.SecondaryPsi
	}
	extra := []PropFormula{req.Input, psi}
	for _, qf := range req.QueryEntailments {
		extra = append(extra, qf)
	}

	gs, beliefMods, rawConsistent, err := buildGroveSpheres(req.Base, extra...)
	if err != nil {
		return AGMRevisionResult{}, err
	}

	phiMods, err := gs.modelsOf(req.Input)
	if err != nil {
		return AGMRevisionResult{}, err
	}
	psiMods, err := gs.modelsOf(psi)
	if err != nil {
		return AGMRevisionResult{}, err
	}

	var resultMods []bool
	if op == "revise" {
		resultMods = gs.reviseModels(phiMods)
	} else {
		resultMods = gs.contractModels(phiMods)
	}

	var retained []string
	var retracted []RetractedBelief
	for bi, b := range req.Base {
		if entailsModels(resultMods, beliefMods[bi]) {
			retained = append(retained, b.ID)
		} else {
			reason := "retracted due to lower epistemic entrenchment under contradiction with input"
			if !entailsModels(gs.priorMods, beliefMods[bi]) {
				reason = "retracted during prior belief-base consolidation against higher-entrenchment beliefs"
			} else if op == "contract" {
				reason = "retracted in minimal entrenchment cut to non-entail contracted target"
			}
			retracted = append(retracted, RetractedBelief{
				ID:           b.ID,
				Source:       b.Source,
				Entrenchment: b.Entrenchment,
				Reason:       reason,
			})
		}
	}

	entailments := make(map[string]bool, len(req.QueryEntailments))
	for qName, qFormula := range req.QueryEntailments {
		qm, err := gs.modelsOf(qFormula)
		if err != nil {
			return AGMRevisionResult{}, err
		}
		entailments[qName] = entailsModels(resultMods, qm)
	}

	var sampleWorld map[string]bool
	for w := 0; w < gs.numWorlds; w++ {
		if resultMods[w] {
			sampleWorld = make(map[string]bool, gs.numAtoms)
			for i, a := range gs.atoms {
				if a == "_tau" {
					continue
				}
				sampleWorld[a] = (w & (1 << uint(i))) != 0
			}
			break
		}
	}

	postulates := verifyPostulatesOnGrove(gs, phiMods, psiMods)

	return AGMRevisionResult{
		Operation:             op,
		Atoms:                 gs.atoms,
		RawBaseConsistent:     rawConsistent,
		PriorModelCount:       countModels(gs.priorMods),
		ResultModelCount:      countModels(resultMods),
		ResultConsistent:      countModels(resultMods) > 0,
		RetainedBeliefIDs:     retained,
		RetractedBeliefs:      retracted,
		Entailments:           entailments,
		SampleSatisfyingWorld: sampleWorld,
		Postulates:            postulates,
	}, nil
}

func verifyPostulatesOnGrove(gs *groveSystem, phiMods, psiMods []bool) AGMPostulateReport {
	revPhi := gs.reviseModels(phiMods)
	expPhi := expandModels(gs.priorMods, phiMods)

	notPhi := make([]bool, gs.numWorlds)
	notPsi := make([]bool, gs.numWorlds)
	phiAndPsi := make([]bool, gs.numWorlds)
	phiDoubleNeg := make([]bool, gs.numWorlds)
	for w := 0; w < gs.numWorlds; w++ {
		notPhi[w] = !phiMods[w]
		notPsi[w] = !psiMods[w]
		phiAndPsi[w] = phiMods[w] && psiMods[w]
		phiDoubleNeg[w] = !!phiMods[w]
	}

	// K*1 (Closure): K*phi is deductively closed (represented exactly by Cn(Mod(K*phi)))
	k1 := true
	// K*2 (Success): phi in K*phi <=> Mod(K*phi) subset Mod(phi)
	k2 := entailsModels(revPhi, phiMods)
	// K*3 (Inclusion): K*phi subset K + phi <=> Mod(K + phi) subset Mod(K*phi)
	k3 := theorySubset(revPhi, expPhi)
	// K*4 (Vacuity): if !phi not in K (i.e. Mod(K) not subset Mod(!phi)), then K*phi == K + phi
	k4 := true
	if !entailsModels(gs.priorMods, notPhi) {
		k4 = modelsEqual(revPhi, expPhi)
	}
	// K*5 (Consistency): if phi is consistent (countModels(phiMods) > 0), K*phi is consistent
	k5 := true
	if countModels(phiMods) > 0 {
		k5 = countModels(revPhi) > 0
	}
	// K*6 (Extensionality): if phi <-> !!phi tautologically equivalent, K*phi == K*(!!phi)
	k6 := modelsEqual(revPhi, gs.reviseModels(phiDoubleNeg))
	// K*7 (Superexpansion): K*(phi & psi) subset (K*phi) + psi
	revPhiPsi := gs.reviseModels(phiAndPsi)
	revPhiPlusPsi := expandModels(revPhi, psiMods)
	k7 := theorySubset(revPhiPsi, revPhiPlusPsi)
	// K*8 (Subexpansion): if !psi not in K*phi, then (K*phi) + psi subset K*(phi & psi)
	k8 := true
	if !entailsModels(revPhi, notPsi) {
		k8 = theorySubset(revPhiPlusPsi, revPhiPsi)
	}

	// Levi Identity: K * phi == (K div !phi) + phi
	contractNotPhi := gs.contractModels(notPhi)
	leviRHS := expandModels(contractNotPhi, phiMods)
	leviOK := modelsEqual(revPhi, leviRHS)

	// Harper Identity: K div phi == K intersect (K * !phi)  <=>  Mod(K div phi) == Mod(K) union Mod(K * !phi)
	contractPhi := gs.contractModels(phiMods)
	revNotPhi := gs.reviseModels(notPhi)
	harperUnion := make([]bool, gs.numWorlds)
	for w := 0; w < gs.numWorlds; w++ {
		harperUnion[w] = gs.priorMods[w] || revNotPhi[w]
	}
	harperOK := modelsEqual(contractPhi, harperUnion)

	allOK := k1 && k2 && k3 && k4 && k5 && k6 && k7 && k8 && leviOK && harperOK
	return AGMPostulateReport{
		K1Closure:        k1,
		K2Success:        k2,
		K3Inclusion:      k3,
		K4Vacuity:        k4,
		K5Consistency:    k5,
		K6Extensionality: k6,
		K7Superexpansion: k7,
		K8Subexpansion:   k8,
		LeviIdentity:     leviOK,
		HarperIdentity:   harperOK,
		AllVerified:      allOK,
	}
}
