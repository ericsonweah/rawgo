// Origin: Native RawGo companion implementation aligned with primitives/smt (DPLL(T) over SolveCNF + QF_IDL Bellman-Ford difference logic).
// Maintained independently inside primitives/cdcl with zero sibling-module imports per AGENTS.md.
package cdcl

import (
	"fmt"
	"sort"
)

// DifferenceAtom binds a CDCL Boolean variable Var (1..NumVars) to X - Y <= Bound.
type DifferenceAtom struct {
	Var   int    `json:"var"`
	X     string `json:"x"`
	Y     string `json:"y"`
	Bound int64  `json:"bound"`
}

// DPLLTRequest specifies a Boolean CNF formula coupled with QF_IDL integer difference atoms.
type DPLLTRequest struct {
	NumVars int              `json:"num_vars"`
	Clauses [][]int          `json:"clauses"`
	Atoms   []DifferenceAtom `json:"atoms"`
}

// DPLLTResult reports the CDCL-driven DPLL(T) satisfiability verdict, integer potentials, and learned T-lemmas.
type DPLLTResult struct {
	Satisfiable         bool             `json:"satisfiable"`
	BoolAssignment      map[int]bool     `json:"bool_assignment,omitempty"`
	IntPotentials       map[string]int64 `json:"int_potentials,omitempty"`
	TheoryLemmasLearned int              `json:"theory_lemmas_learned"`
	CDCLCalls           int              `json:"cdcl_calls"`
	CertificateVerified bool             `json:"certificate_verified"`
}

// SolveDPLLTSMT couples primitives/cdcl.SolveCNF with Bellman-Ford negative-cycle lemma learning
// to decide Quantifier-Free Integer Difference Logic (QF_IDL) formulas modulo CDCL.
func SolveDPLLTSMT(req DPLLTRequest) (DPLLTResult, error) {
	workClauses := make([][]int, len(req.Clauses))
	for i, c := range req.Clauses {
		workClauses[i] = append([]int(nil), c...)
	}

	var lemmas [][]int
	calls := 0
	for iter := 0; iter < 1000; iter++ {
		calls++
		satRes, err := SolveCNF(SATRequest{
			NumVars: req.NumVars,
			Clauses: workClauses,
		})
		if err != nil {
			return DPLLTResult{}, err
		}
		if !satRes.Satisfiable {
			return DPLLTResult{
				Satisfiable:         false,
				TheoryLemmasLearned: len(lemmas),
				CDCLCalls:           calls,
				CertificateVerified: satRes.CertificateVerified,
			}, nil
		}

		// Build active difference graph
		vIdx := make(map[string]int)
		var vNames []string
		intern := func(s string) int {
			if id, ok := vIdx[s]; ok {
				return id
			}
			id := len(vNames)
			vIdx[s] = id
			vNames = append(vNames, s)
			return id
		}
		type dEdge struct {
			from, to int
			w        int64
			lit      int
		}
		var edges []dEdge
		for _, a := range req.Atoms {
			ix, iy := intern(a.X), intern(a.Y)
			if satRes.Assignment[a.Var] {
				edges = append(edges, dEdge{from: iy, to: ix, w: a.Bound, lit: a.Var})
			} else {
				edges = append(edges, dEdge{from: ix, to: iy, w: -a.Bound - 1, lit: -a.Var})
			}
		}

		nv := len(vNames)
		dist := make([]int64, nv)
		pNode := make([]int, nv)
		pEdge := make([]int, nv)
		for i := range pNode {
			pNode[i], pEdge[i] = -1, -1
		}
		last := -1
		for step := 0; step < nv; step++ {
			last = -1
			for ei, e := range edges {
				if dist[e.from]+e.w < dist[e.to] {
					dist[e.to] = dist[e.from] + e.w
					pNode[e.to] = e.from
					pEdge[e.to] = ei
					last = e.to
				}
			}
			if last == -1 {
				break
			}
		}
		if last != -1 {
			cur := last
			for i := 0; i < nv; i++ {
				cur = pNode[cur]
			}
			seen := make(map[int]bool)
			v := cur
			for {
				if ei := pEdge[v]; ei >= 0 {
					seen[edges[ei].lit] = true
				}
				v = pNode[v]
				if v == cur || v == -1 {
					break
				}
			}
			lem := make([]int, 0, len(seen))
			for l := range seen {
				lem = append(lem, -l)
			}
			sort.Ints(lem)
			lemmas = append(lemmas, lem)
			workClauses = append(workClauses, lem)
			continue
		}

		shift := int64(0)
		if z, ok := vIdx["ZERO"]; ok {
			shift = dist[z]
		}
		pots := make(map[string]int64, nv)
		for i, nm := range vNames {
			pots[nm] = dist[i] - shift
		}
		certOK := satRes.CertificateVerified
		for _, a := range req.Atoms {
			lhs := pots[a.X] - pots[a.Y]
			if satRes.Assignment[a.Var] && lhs > a.Bound {
				certOK = false
			}
			if !satRes.Assignment[a.Var] && lhs <= a.Bound {
				certOK = false
			}
		}
		return DPLLTResult{
			Satisfiable:         true,
			BoolAssignment:      satRes.Assignment,
			IntPotentials:       pots,
			TheoryLemmasLearned: len(lemmas),
			CDCLCalls:           calls,
			CertificateVerified: certOK,
		}, nil
	}
	return DPLLTResult{}, fmt.Errorf("cdcl/dpllt: exceeded theory iteration cap")
}
