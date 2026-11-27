package fca

import (
	"errors"
	"sort"
)

var (
	// ErrInvalidContext indicates mismatched dimensions in a FormalContext.
	ErrInvalidContext = errors.New("fca: invalid formal context dimensions")
)

// FormalContext represents a triple (G, M, I) of Objects G, Attributes M, and binary Incidence I.
type FormalContext struct {
	Objects    []string `json:"objects"`
	Attributes []string `json:"attributes"`
	Incidence  [][]bool `json:"incidence"`
}

// FormalConcept represents a closed pair (Extent, Intent) where Extent = Intent' and Intent = Extent'.
type FormalConcept struct {
	ID         int      `json:"id"`
	ExtentIdx  []int    `json:"extent_idx"`
	IntentIdx  []int    `json:"intent_idx"`
	Extent     []string `json:"extent"`
	Intent     []string `json:"intent"`
	SubConcepts   []int `json:"sub_concepts"`   // direct lower neighbors in Hasse diagram
	SuperConcepts []int `json:"super_concepts"` // direct upper neighbors in Hasse diagram
}

// Implication represents an attribute implication Premise -> Conclusion holding in the context.
type Implication struct {
	Premise       []string `json:"premise"`
	Conclusion    []string `json:"conclusion"`
	SupportCount  int      `json:"support_count"`
	SupportRatio  float64  `json:"support_ratio"`
}

// ConceptLattice holds the complete Ganter Next-Closure concept lattice and Hasse covering edges.
type ConceptLattice struct {
	Concepts     []FormalConcept `json:"concepts"`
	TopConceptID int             `json:"top_concept_id"`
	BotConceptID int             `json:"bot_concept_id"`
	HasseEdges   [][2]int        `json:"hasse_edges"` // [subID, superID]
	Implications []Implication   `json:"implications"`
}

// Validate checks that Incidence has len(Objects) rows and len(Attributes) columns.
func (ctx *FormalContext) Validate() error {
	if ctx == nil || len(ctx.Objects) == 0 || len(ctx.Attributes) == 0 || len(ctx.Incidence) != len(ctx.Objects) {
		return ErrInvalidContext
	}
	m := len(ctx.Attributes)
	for _, row := range ctx.Incidence {
		if len(row) != m {
			return ErrInvalidContext
		}
	}
	return nil
}

// PrimeObjects computes A' = { m in M | for all g in objIdx, (g, m) in I }.
func (ctx *FormalContext) PrimeObjects(objIdx []int) []int {
	m := len(ctx.Attributes)
	res := make([]int, 0, m)
	for j := 0; j < m; j++ {
		allHave := true
		for _, i := range objIdx {
			if !ctx.Incidence[i][j] {
				allHave = false
				break
			}
		}
		if allHave {
			res = append(res, j)
		}
	}
	return res
}

// PrimeAttributes computes B' = { g in G | for all m in attrIdx, (g, m) in I }.
func (ctx *FormalContext) PrimeAttributes(attrIdx []int) []int {
	n := len(ctx.Objects)
	res := make([]int, 0, n)
	for i := 0; i < n; i++ {
		allHave := true
		for _, j := range attrIdx {
			if !ctx.Incidence[i][j] {
				allHave = false
				break
			}
		}
		if allHave {
			res = append(res, i)
		}
	}
	return res
}

// ClosureAttributes computes the Galois closure B'' = (B')' of attribute index set attrIdx.
func (ctx *FormalContext) ClosureAttributes(attrIdx []int) []int {
	return ctx.PrimeObjects(ctx.PrimeAttributes(attrIdx))
}

func boolSetFromIndices(m int, idx []int) []bool {
	b := make([]bool, m)
	for _, i := range idx {
		b[i] = true
	}
	return b
}

func indicesFromBoolSet(b []bool) []int {
	var out []int
	for i, v := range b {
		if v {
			out = append(out, i)
		}
	}
	return out
}

// nextClosureIntent computes the lectically next closed attribute set after A, or nil if A == M.
func (ctx *FormalContext) nextClosureIntent(A []bool) []bool {
	m := len(ctx.Attributes)
	for i := m - 1; i >= 0; i-- {
		if A[i] {
			continue
		}
		// Compute (A intersect {0..i-1}) union {i}
		cand := make([]int, 0, i+1)
		for j := 0; j < i; j++ {
			if A[j] {
				cand = append(cand, j)
			}
		}
		cand = append(cand, i)
		closedIdx := ctx.ClosureAttributes(cand)
		B := boolSetFromIndices(m, closedIdx)

		// Lectic test: B \ A has smallest element == i (i.e., for all j < i, B[j] == A[j])
		ok := true
		for j := 0; j < i; j++ {
			if B[j] != A[j] {
				ok = false
				break
			}
		}
		if ok {
			return B
		}
	}
	return nil
}

func isStrictSubsetInt(sub, sup []int) bool {
	if len(sub) >= len(sup) {
		return false
	}
	return isSubsetInt(sub, sup)
}

func isSubsetInt(sub, sup []int) bool {
	if len(sub) > len(sup) {
		return false
	}
	i, j := 0, 0
	for i < len(sub) && j < len(sup) {
		if sub[i] == sup[j] {
			i++
			j++
		} else if sub[i] > sup[j] {
			j++
		} else {
			return false
		}
	}
	return i == len(sub)
}

// ComputeConceptLattice executes Ganter's Next-Closure algorithm to compute all formal concepts,
// the Hasse covering diagram, and canonical attribute implications.
func ComputeConceptLattice(ctx *FormalContext) (*ConceptLattice, error) {
	if err := ctx.Validate(); err != nil {
		return nil, err
	}
	m := len(ctx.Attributes)

	// Start with closure of empty attribute set: \emptyset''
	firstIntent := ctx.ClosureAttributes(nil)
	curr := boolSetFromIndices(m, firstIntent)

	var concepts []FormalConcept
	for curr != nil {
		intentIdx := indicesFromBoolSet(curr)
		extentIdx := ctx.PrimeAttributes(intentIdx)
		extNames := make([]string, len(extentIdx))
		for k, idx := range extentIdx {
			extNames[k] = ctx.Objects[idx]
		}
		intNames := make([]string, len(intentIdx))
		for k, idx := range intentIdx {
			intNames[k] = ctx.Attributes[idx]
		}
		concepts = append(concepts, FormalConcept{
			ID:        len(concepts),
			ExtentIdx: extentIdx,
			IntentIdx: intentIdx,
			Extent:    extNames,
			Intent:    intNames,
		})
		curr = ctx.nextClosureIntent(curr)
	}

	// Build Hasse diagram covering relation: c1 <= c2 iff c1.Extent subset c2.Extent (equivalently c2.Intent subset c1.Intent)
	k := len(concepts)
	var hasseEdges [][2]int
	topID, botID := 0, 0

	for i := 0; i < k; i++ {
		if len(concepts[i].ExtentIdx) > len(concepts[topID].ExtentIdx) {
			topID = i
		}
		if len(concepts[i].IntentIdx) > len(concepts[botID].IntentIdx) {
			botID = i
		}
		for j := 0; j < k; j++ {
			if i == j {
				continue
			}
			// Check if concepts[i] < concepts[j] with no intermediate concept concepts[mid]
			if !isStrictSubsetInt(concepts[i].ExtentIdx, concepts[j].ExtentIdx) {
				continue
			}
			covered := true
			for mid := 0; mid < k; mid++ {
				if mid == i || mid == j {
					continue
				}
				if isStrictSubsetInt(concepts[i].ExtentIdx, concepts[mid].ExtentIdx) &&
					isStrictSubsetInt(concepts[mid].ExtentIdx, concepts[j].ExtentIdx) {
					covered = false
					break
				}
			}
			if covered {
				concepts[i].SuperConcepts = append(concepts[i].SuperConcepts, j)
				concepts[j].SubConcepts = append(concepts[j].SubConcepts, i)
				hasseEdges = append(hasseEdges, [2]int{i, j})
			}
		}
	}

	impls := ExtractImplications(ctx)

	return &ConceptLattice{
		Concepts:     concepts,
		TopConceptID: topID,
		BotConceptID: botID,
		HasseEdges:   hasseEdges,
		Implications: impls,
	}, nil
}

// ExtractImplications extracts non-trivial canonical single- and pair-premise attribute implications
// P -> (P'' \ P) holding in ctx, sorted deterministically.
func ExtractImplications(ctx *FormalContext) []Implication {
	m := len(ctx.Attributes)
	n := len(ctx.Objects)
	var out []Implication
	seen := make(map[string]bool)

	checkPremise := func(prem []int) {
		closed := ctx.ClosureAttributes(prem)
		if len(closed) <= len(prem) {
			return
		}
		premSet := boolSetFromIndices(m, prem)
		var conclNames []string
		for _, idx := range closed {
			if !premSet[idx] {
				conclNames = append(conclNames, ctx.Attributes[idx])
			}
		}
		if len(conclNames) == 0 {
			return
		}
		// Check minimality: if any strict subset of prem already has the same closure, skip
		if len(prem) == 2 {
			c0 := ctx.ClosureAttributes([]int{prem[0]})
			c1 := ctx.ClosureAttributes([]int{prem[1]})
			if len(c0) == len(closed) || len(c1) == len(closed) {
				return
			}
		}
		premNames := make([]string, len(prem))
		for i, idx := range prem {
			premNames[i] = ctx.Attributes[idx]
		}
		sig := ""
		for _, p := range premNames {
			sig += p + ","
		}
		sig += "->"
		for _, c := range conclNames {
			sig += c + ","
		}
		if seen[sig] {
			return
		}
		seen[sig] = true
		supObjs := ctx.PrimeAttributes(closed)
		out = append(out, Implication{
			Premise:      premNames,
			Conclusion:   conclNames,
			SupportCount: len(supObjs),
			SupportRatio: float64(len(supObjs)) / float64(n),
		})
	}

	for i := 0; i < m; i++ {
		checkPremise([]int{i})
	}
	for i := 0; i < m; i++ {
		for j := i + 1; j < m; j++ {
			checkPremise([]int{i, j})
		}
	}
	return out
}

// CloseUnderImplications computes the forward-chaining Armstrong closure of initialAttrs under implications.
func CloseUnderImplications(initialAttrs []string, implications []Implication) []string {
	known := make(map[string]bool, len(initialAttrs))
	for _, a := range initialAttrs {
		known[a] = true
	}
	changed := true
	for changed {
		changed = false
		for _, imp := range implications {
			allPrem := true
			for _, p := range imp.Premise {
				if !known[p] {
					allPrem = false
					break
				}
			}
			if allPrem {
				for _, c := range imp.Conclusion {
					if !known[c] {
						known[c] = true
						changed = true
					}
				}
			}
		}
	}
	res := make([]string, 0, len(known))
	for a := range known {
		res = append(res, a)
	}
	sort.Strings(res)
	return res
}
