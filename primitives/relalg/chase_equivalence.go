// Package relalg implements a zero-dependency Relational Algebra Chase &
// Chandra-Merlin Conjunctive-Query Containment and Equivalence Certifier.
//
// Given two conjunctive queries Q1 and Q2 over a relational schema constrained
// by Tuple-Generating Dependencies (TGDs, e.g., foreign keys / materialized
// view definitions) and Equality-Generating Dependencies (EGDs, e.g., primary
// keys / functional dependencies), VerifyConjunctiveEquivalence freezes each
// query into its canonical database, runs the bounded Chase to fixed-point,
// and decides bidirectional query containment (Q1 <= Q2 and Q2 <= Q1) via
// exact backtracking homomorphism search.
package relalg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Verdict constants for relational query equivalence certification.
const (
	VerdictCertifiedEquivalence   = "CERTIFIED_CONJUNCTIVE_EQUIVALENCE"
	VerdictBlockedProjectionLoss  = "BLOCKED_PROJECTION_LOSS_UNSOUND_REWRITE"
	VerdictBlockedCartesianDrift  = "BLOCKED_JOIN_CARTESIAN_DRIFT"
)

// Atom represents a relational predicate R(t1, ..., tk) where each term is
// either a variable (lowercase identifier) or a string constant prefixed with "'".
type Atom struct {
	Relation string   `json:"relation"`
	Terms    []string `json:"terms"`
}

// ConjunctiveQuery represents Head(x1,...,xn) :- Body_1 ∧ ... ∧ Body_m.
type ConjunctiveQuery struct {
	Name string   `json:"name"`
	Head []string `json:"head"`
	Body []Atom   `json:"body"`
}

// TGD represents a Tuple-Generating Dependency: Premise -> Exists fresh, Conclusion.
type TGD struct {
	Name       string `json:"name"`
	Premise    []Atom `json:"premise"`
	Conclusion []Atom `json:"conclusion"`
}

// EGD represents an Equality-Generating Dependency: Premise -> LeftVar = RightVar.
type EGD struct {
	Name     string `json:"name"`
	Premise  []Atom `json:"premise"`
	LeftVar  string `json:"left_var"`
	RightVar string `json:"right_var"`
}

// RewriteSpec configures a relational algebra conjunctive equivalence verification.
type RewriteSpec struct {
	PolicyName     string           `json:"policy_name"`
	Preset         string           `json:"preset"`
	LegacyQuery    ConjunctiveQuery `json:"legacy_query"`
	RewrittenQuery ConjunctiveQuery `json:"rewritten_query"`
	TGDs           []TGD            `json:"tgds"`
	EGDs           []EGD            `json:"egds"`
	MaxChaseSteps  int              `json:"max_chase_steps"`
}

// HomomorphismMapping records one variable-to-term binding in a Chandra-Merlin witness.
type HomomorphismMapping struct {
	Direction   string `json:"direction"` // "Q1_to_Q2" or "Q2_to_Q1"
	SourceVar   string `json:"source_var"`
	TargetTerm  string `json:"target_term"`
	TargetAtom  string `json:"target_atom"`
}

// RewriteReport is the certified output of Chase + Chandra-Merlin equivalence analysis.
type RewriteReport struct {
	ProofID                 string                `json:"proof_id"`
	PolicyName              string                `json:"policy_name"`
	Preset                  string                `json:"preset"`
	LegacyQueryFormula      string                `json:"legacy_query_formula"`
	RewrittenQueryFormula   string                `json:"rewritten_query_formula"`
	LegacyContainedInNew    bool                  `json:"legacy_contained_in_new"`
	NewContainedInLegacy    bool                  `json:"new_contained_in_legacy"`
	ChaseStepsApplied       int                   `json:"chase_steps_applied"`
	CanonicalAtomsLegacy    int                   `json:"canonical_atoms_legacy"`
	CanonicalAtomsRewritten int                   `json:"canonical_atoms_rewritten"`
	LegacyJoinComponents    int                   `json:"legacy_join_components"`
	RewrittenJoinComponents int                   `json:"rewritten_join_components"`
	EquivalenceScorePct     int                   `json:"equivalence_score_pct"`
	Diagnostic              string                `json:"diagnostic,omitempty"`
	WitnessMappings         []HomomorphismMapping `json:"witness_mappings"`
	Verdict                 string                `json:"verdict"`
	GatePassed              bool                  `json:"gate_passed"`
	ProofDigestSHA256       string                `json:"proof_digest_sha256"`
	ProofHeadHex            string                `json:"proof_head_hex"`
	ProofTailHex            string                `json:"proof_tail_hex"`
}

// PresetRewriteSpec returns one of three production migration verification scenarios.
func PresetRewriteSpec(preset, policyName string) RewriteSpec {
	name := strings.TrimSpace(policyName)
	if name == "" {
		name = "orders-ledger-mv-cutover-v29"
	}
	baseTGDs := []TGD{
		{
			Name: "tgd_mv_from_join",
			Premise: []Atom{
				{Relation: "orders", Terms: []string{"o", "u", "a"}},
				{Relation: "users", Terms: []string{"u", "t"}},
				{Relation: "tenants", Terms: []string{"t", "tier"}},
			},
			Conclusion: []Atom{
				{Relation: "order_ledger_mv", Terms: []string{"o", "u", "t", "a"}},
			},
		},
		{
			Name: "tgd_join_from_mv",
			Premise: []Atom{
				{Relation: "order_ledger_mv", Terms: []string{"o", "u", "t", "a"}},
			},
			Conclusion: []Atom{
				{Relation: "orders", Terms: []string{"o", "u", "a"}},
				{Relation: "users", Terms: []string{"u", "t"}},
				{Relation: "tenants", Terms: []string{"t", "fresh_tier"}},
			},
		},
	}
	baseEGDs := []EGD{
		{
			Name: "egd_users_pk",
			Premise: []Atom{
				{Relation: "users", Terms: []string{"u", "t1"}},
				{Relation: "users", Terms: []string{"u", "t2"}},
			},
			LeftVar:  "t1",
			RightVar: "t2",
		},
	}
	legacy := ConjunctiveQuery{
		Name: "Q_legacy_orders",
		Head: []string{"o", "t", "a"},
		Body: []Atom{
			{Relation: "orders", Terms: []string{"o", "u", "a"}},
			{Relation: "users", Terms: []string{"u", "t"}},
			{Relation: "tenants", Terms: []string{"t", "tier"}},
		},
	}

	switch strings.TrimSpace(preset) {
	case "projection_loss_unsound_rewrite":
		return RewriteSpec{
			PolicyName:  name,
			Preset:      "projection_loss_unsound_rewrite",
			LegacyQuery: legacy,
			RewrittenQuery: ConjunctiveQuery{
				Name: "Q_unsound_filtered_mv",
				Head: []string{"o", "t", "a"},
				Body: []Atom{
					{Relation: "order_ledger_mv", Terms: []string{"o", "u", "t", "a"}},
					// Extra unimplied filter breaks Q_legacy <= Q_rewritten (drops non-enterprise rows!)
					{Relation: "tenants", Terms: []string{"t", "'enterprise'"}},
				},
			},
			TGDs:          baseTGDs,
			EGDs:          baseEGDs,
			MaxChaseSteps: 24,
		}
	case "join_cartesian_drift_rewrite":
		return RewriteSpec{
			PolicyName:  name,
			Preset:      "join_cartesian_drift_rewrite",
			LegacyQuery: legacy,
			RewrittenQuery: ConjunctiveQuery{
				Name: "Q_cartesian_detached_join",
				Head: []string{"o", "t", "a"},
				Body: []Atom{
					// Join key 'u' accidentally renamed to 'u_detached' across orders & users -> Cartesian explosion!
					{Relation: "orders", Terms: []string{"o", "u_detached", "a"}},
					{Relation: "users", Terms: []string{"u", "t"}},
					{Relation: "tenants", Terms: []string{"t", "tier"}},
				},
			},
			TGDs:          baseTGDs,
			EGDs:          baseEGDs,
			MaxChaseSteps: 24,
		}
	default:
		return RewriteSpec{
			PolicyName:  name,
			Preset:      "certified_zero_downtime_view_rewrite",
			LegacyQuery: legacy,
			RewrittenQuery: ConjunctiveQuery{
				Name: "Q_covering_mv",
				Head: []string{"o", "t", "a"},
				Body: []Atom{
					{Relation: "order_ledger_mv", Terms: []string{"o", "u", "t", "a"}},
				},
			},
			TGDs:          baseTGDs,
			EGDs:          baseEGDs,
			MaxChaseSteps: 24,
		}
	}
}

func isConstant(term string) bool {
	return strings.HasPrefix(term, "'") && strings.HasSuffix(term, "'") && len(term) >= 2
}

func formatAtom(a Atom) string {
	return fmt.Sprintf("%s(%s)", a.Relation, strings.Join(a.Terms, ", "))
}

func formatQuery(q ConjunctiveQuery) string {
	parts := make([]string, len(q.Body))
	for i, a := range q.Body {
		parts[i] = formatAtom(a)
	}
	return fmt.Sprintf("%s(%s) :- %s", q.Name, strings.Join(q.Head, ", "), strings.Join(parts, " ∧ "))
}

func atomKey(a Atom) string {
	return a.Relation + "|" + strings.Join(a.Terms, "\x1f")
}

// countJoinComponents measures connected components in the atom-variable hypergraph.
func countJoinComponents(body []Atom) int {
	n := len(body)
	if n == 0 {
		return 0
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[ra] = rb
		}
	}
	varOwner := make(map[string]int)
	for i, a := range body {
		for _, t := range a.Terms {
			if isConstant(t) {
				continue
			}
			if prev, ok := varOwner[t]; ok {
				union(prev, i)
			} else {
				varOwner[t] = i
			}
		}
	}
	roots := make(map[int]struct{})
	for i := 0; i < n; i++ {
		roots[find(i)] = struct{}{}
	}
	return len(roots)
}

// matchPremises finds all homomorphisms mapping premise atoms into instance facts.
func matchPremises(premises []Atom, facts []Atom) []map[string]string {
	var results []map[string]string
	var backtrack func(idx int, env map[string]string)
	backtrack = func(idx int, env map[string]string) {
		if len(results) >= 64 {
			return
		}
		if idx == len(premises) {
			cp := make(map[string]string, len(env))
			for k, v := range env {
				cp[k] = v
			}
			results = append(results, cp)
			return
		}
		p := premises[idx]
		for _, f := range facts {
			if f.Relation != p.Relation || len(f.Terms) != len(p.Terms) {
				continue
			}
			added := make([]string, 0, len(p.Terms))
			ok := true
			for i, pt := range p.Terms {
				ft := f.Terms[i]
				if isConstant(pt) {
					if ft != pt {
						ok = false
						break
					}
					continue
				}
				if bound, exists := env[pt]; exists {
					if bound != ft {
						ok = false
						break
					}
				} else {
					env[pt] = ft
					added = append(added, pt)
				}
			}
			if ok {
				backtrack(idx+1, env)
			}
			for _, k := range added {
				delete(env, k)
			}
		}
	}
	backtrack(0, make(map[string]string))
	return results
}

func substituteAtom(a Atom, env map[string]string, freshPrefix string, freshCounter *int, freshMap map[string]string) Atom {
	terms := make([]string, len(a.Terms))
	for i, t := range a.Terms {
		if isConstant(t) {
			terms[i] = t
		} else if v, ok := env[t]; ok {
			terms[i] = v
		} else {
			if fn, ok := freshMap[t]; ok {
				terms[i] = fn
			} else {
				*freshCounter++
				fn = fmt.Sprintf("%s_%d", freshPrefix, *freshCounter)
				freshMap[t] = fn
				terms[i] = fn
			}
		}
	}
	return Atom{Relation: a.Relation, Terms: terms}
}

// runChase freezes query q into its canonical database and applies TGDs & EGDs
// until fixed-point or maxSteps.
func runChase(q ConjunctiveQuery, tgds []TGD, egds []EGD, maxSteps int) ([]Atom, []string, int) {
	if maxSteps <= 0 {
		maxSteps = 24
	}
	facts := make([]Atom, 0, len(q.Body)+16)
	seen := make(map[string]bool)
	freeze := func(t string) string {
		if isConstant(t) {
			return t
		}
		return "c_" + t
	}
	headFrozen := make([]string, len(q.Head))
	for i, h := range q.Head {
		headFrozen[i] = freeze(h)
	}
	for _, a := range q.Body {
		fa := Atom{Relation: a.Relation, Terms: make([]string, len(a.Terms))}
		for i, t := range a.Terms {
			fa.Terms[i] = freeze(t)
		}
		k := atomKey(fa)
		if !seen[k] {
			seen[k] = true
			facts = append(facts, fa)
		}
	}

	steps := 0
	freshCounter := 0
	for steps < maxSteps {
		changed := false

		// 1. Apply EGDs (unify equal non-constant frozen nulls deterministically)
		for _, egd := range egds {
			matches := matchPremises(egd.Premise, facts)
			for _, m := range matches {
				lv, okL := m[egd.LeftVar]
				rv, okR := m[egd.RightVar]
				if !okL || !okR || lv == rv {
					continue
				}
				keep, replace := lv, rv
				if isConstant(rv) && !isConstant(lv) {
					keep, replace = rv, lv
				} else if !isConstant(lv) && !isConstant(rv) && rv < lv {
					keep, replace = rv, lv
				}
				if isConstant(keep) && isConstant(replace) && keep != replace {
					continue
				}
				// Rewrite all occurrences of replace -> keep
				newFacts := make([]Atom, 0, len(facts))
				seen = make(map[string]bool)
				for _, f := range facts {
					nf := Atom{Relation: f.Relation, Terms: make([]string, len(f.Terms))}
					for i, t := range f.Terms {
						if t == replace {
							nf.Terms[i] = keep
						} else {
							nf.Terms[i] = t
						}
					}
					k := atomKey(nf)
					if !seen[k] {
						seen[k] = true
						newFacts = append(newFacts, nf)
					}
				}
				for i, h := range headFrozen {
					if h == replace {
						headFrozen[i] = keep
					}
				}
				facts = newFacts
				steps++
				changed = true
				break
			}
			if changed || steps >= maxSteps {
				break
			}
		}
		if steps >= maxSteps {
			break
		}

		// 2. Apply Restricted TGDs (fire only if no homomorphism already satisfies conclusion)
		for _, tgd := range tgds {
			matches := matchPremises(tgd.Premise, facts)
			for _, m := range matches {
				if tgdSatisfied(tgd.Conclusion, m, facts) {
					continue
				}
				freshMap := make(map[string]string)
				addedAny := false
				for _, ca := range tgd.Conclusion {
					nf := substituteAtom(ca, m, "null", &freshCounter, freshMap)
					k := atomKey(nf)
					if !seen[k] {
						seen[k] = true
						facts = append(facts, nf)
						addedAny = true
					}
				}
				if addedAny {
					steps++
					changed = true
				}
				if steps >= maxSteps {
					break
				}
			}
			if steps >= maxSteps {
				break
			}
		}

		if !changed {
			break
		}
	}

	sort.Slice(facts, func(i, j int) bool { return atomKey(facts[i]) < atomKey(facts[j]) })
	return facts, headFrozen, steps
}

func tgdSatisfied(conclusion []Atom, baseEnv map[string]string, facts []Atom) bool {
	var okFound bool
	var bt func(idx int, env map[string]string)
	bt = func(idx int, env map[string]string) {
		if okFound {
			return
		}
		if idx == len(conclusion) {
			okFound = true
			return
		}
		c := conclusion[idx]
		for _, f := range facts {
			if f.Relation != c.Relation || len(f.Terms) != len(c.Terms) {
				continue
			}
			added := make([]string, 0, len(c.Terms))
			ok := true
			for i, ct := range c.Terms {
				ft := f.Terms[i]
				if isConstant(ct) {
					if ft != ct {
						ok = false
						break
					}
					continue
				}
				if bound, exists := env[ct]; exists {
					if bound != ft {
						ok = false
						break
					}
				} else {
					env[ct] = ft
					added = append(added, ct)
				}
			}
			if ok {
				bt(idx+1, env)
			}
			for _, k := range added {
				delete(env, k)
			}
			if okFound {
				return
			}
		}
	}
	cp := make(map[string]string, len(baseEnv))
	for k, v := range baseEnv {
		cp[k] = v
	}
	bt(0, cp)
	return okFound
}

// findContainmentHomomorphism decides Q_sub <=_Sigma Q_sup by searching for a
// homomorphism from Q_sup into chase(Q_sub) aligning their distinguished heads.
func findContainmentHomomorphism(subHead []string, subChase []Atom, sup ConjunctiveQuery) (map[string]string, []string, bool) {
	if len(subHead) != len(sup.Head) {
		return nil, nil, false
	}
	initEnv := make(map[string]string)
	for i, sh := range sup.Head {
		target := subHead[i]
		if isConstant(sh) {
			if sh != target {
				return nil, nil, false
			}
			continue
		}
		if prev, exists := initEnv[sh]; exists && prev != target {
			return nil, nil, false
		}
		initEnv[sh] = target
	}

	var witness map[string]string
	var matchedAtoms []string
	var bt func(idx int, env map[string]string, atoms []string)
	bt = func(idx int, env map[string]string, atoms []string) {
		if witness != nil {
			return
		}
		if idx == len(sup.Body) {
			witness = make(map[string]string, len(env))
			for k, v := range env {
				witness[k] = v
			}
			matchedAtoms = append([]string(nil), atoms...)
			return
		}
		a := sup.Body[idx]
		for _, f := range subChase {
			if f.Relation != a.Relation || len(f.Terms) != len(a.Terms) {
				continue
			}
			added := make([]string, 0, len(a.Terms))
			ok := true
			for i, at := range a.Terms {
				ft := f.Terms[i]
				if isConstant(at) {
					if ft != at {
						ok = false
						break
					}
					continue
				}
				if bound, exists := env[at]; exists {
					if bound != ft {
						ok = false
						break
					}
				} else {
					env[at] = ft
					added = append(added, at)
				}
			}
			if ok {
				bt(idx+1, env, append(atoms, formatAtom(f)))
			}
			for _, k := range added {
				delete(env, k)
			}
			if witness != nil {
				return
			}
		}
	}
	bt(0, initEnv, make([]string, 0, len(sup.Body)))
	return witness, matchedAtoms, witness != nil
}

// VerifyConjunctiveEquivalence executes the Chase & Chandra-Merlin equivalence check.
func VerifyConjunctiveEquivalence(spec RewriteSpec) (*RewriteReport, error) {
	if len(spec.LegacyQuery.Body) == 0 || len(spec.RewrittenQuery.Body) == 0 {
		return nil, errors.New("relalg: both legacy and rewritten conjunctive queries must have non-empty bodies")
	}
	if len(spec.LegacyQuery.Head) == 0 || len(spec.RewrittenQuery.Head) == 0 {
		return nil, errors.New("relalg: both conjunctive queries must specify distinguished head variables")
	}
	if strings.TrimSpace(spec.PolicyName) == "" {
		spec.PolicyName = "unnamed-relalg-rewrite"
	}

	legacyChase, legacyHead, stepsL := runChase(spec.LegacyQuery, spec.TGDs, spec.EGDs, spec.MaxChaseSteps)
	newChase, newHead, stepsN := runChase(spec.RewrittenQuery, spec.TGDs, spec.EGDs, spec.MaxChaseSteps)

	// Q_legacy <= Q_rewritten iff homomorphism h: Q_rewritten -> chase(Q_legacy)
	hL2N, atomsL2N, legacyInNew := findContainmentHomomorphism(legacyHead, legacyChase, spec.RewrittenQuery)
	// Q_rewritten <= Q_legacy iff homomorphism h: Q_legacy -> chase(Q_rewritten)
	hN2L, atomsN2L, newInLegacy := findContainmentHomomorphism(newHead, newChase, spec.LegacyQuery)

	compLegacy := countJoinComponents(spec.LegacyQuery.Body)
	compNew := countJoinComponents(spec.RewrittenQuery.Body)

	var witnesses []HomomorphismMapping
	appendMappings := func(dir string, env map[string]string, matched []string) {
		if len(env) == 0 {
			return
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		atomHint := strings.Join(matched, " ∧ ")
		for _, k := range keys {
			witnesses = append(witnesses, HomomorphismMapping{
				Direction:  dir,
				SourceVar:  k,
				TargetTerm: env[k],
				TargetAtom: atomHint,
			})
		}
	}
	appendMappings("Q_rewritten -> chase(Q_legacy)", hL2N, atomsL2N)
	appendMappings("Q_legacy -> chase(Q_rewritten)", hN2L, atomsN2L)

	verdict := VerdictCertifiedEquivalence
	gatePassed := true
	score := 100
	diag := ""

	switch {
	case legacyInNew && newInLegacy && compNew <= compLegacy:
		verdict = VerdictCertifiedEquivalence
		gatePassed = true
		score = 100
	case compNew > compLegacy || (!newInLegacy && legacyInNew):
		verdict = VerdictBlockedCartesianDrift
		gatePassed = false
		score = 32
		diag = fmt.Sprintf("Rewritten query disconnected into %d join components (legacy=%d); Q_rewritten ⋢ Q_legacy permits spurious Cartesian cross-product rows.", compNew, compLegacy)
	default:
		verdict = VerdictBlockedProjectionLoss
		gatePassed = false
		score = 45
		diag = fmt.Sprintf("Chandra-Merlin containment failed (Q_legacy ⊑ Q_rewritten=%v, Q_rewritten ⊑ Q_legacy=%v); migration rewrite drops or distorts projected tuples.", legacyInNew, newInLegacy)
	}

	rep := &RewriteReport{
		PolicyName:              spec.PolicyName,
		Preset:                  spec.Preset,
		LegacyQueryFormula:      formatQuery(spec.LegacyQuery),
		RewrittenQueryFormula:   formatQuery(spec.RewrittenQuery),
		LegacyContainedInNew:    legacyInNew,
		NewContainedInLegacy:    newInLegacy,
		ChaseStepsApplied:       stepsL + stepsN,
		CanonicalAtomsLegacy:    len(legacyChase),
		CanonicalAtomsRewritten: len(newChase),
		LegacyJoinComponents:    compLegacy,
		RewrittenJoinComponents: compNew,
		EquivalenceScorePct:     score,
		Diagnostic:              diag,
		WitnessMappings:         witnesses,
		Verdict:                 verdict,
		GatePassed:              gatePassed,
	}

	canon, _ := json.Marshal(struct {
		Policy   string                `json:"policy"`
		L        string                `json:"l"`
		R        string                `json:"r"`
		LInR     bool                  `json:"l_in_r"`
		RInL     bool                  `json:"r_in_l"`
		Steps    int                   `json:"steps"`
		Verdict  string                `json:"verdict"`
		Witness  []HomomorphismMapping `json:"witness"`
	}{
		Policy:  rep.PolicyName,
		L:       rep.LegacyQueryFormula,
		R:       rep.RewrittenQueryFormula,
		LInR:    rep.LegacyContainedInNew,
		RInL:    rep.NewContainedInLegacy,
		Steps:   rep.ChaseStepsApplied,
		Verdict: rep.Verdict,
		Witness: rep.WitnessMappings,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ProofID = "relalg_" + hexStr[:14]
	return rep, nil
}
