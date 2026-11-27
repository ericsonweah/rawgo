package provenance

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrUnstratifiableNegation indicates a cycle through negation in the Datalog rule set.
	ErrUnstratifiableNegation = errors.New("provenance: unstratifiable cycle through negation")
	// ErrUnsafeRule indicates a head variable or negated literal variable not bound by a positive body literal.
	ErrUnsafeRule = errors.New("provenance: unsafe rule (unbound variable in head or negated literal)")
)

// Atom represents a predicate application p(t1, ..., tk).
type Atom struct {
	Predicate string   `json:"predicate"`
	Args      []string `json:"args"`
}

// Key returns a canonical string key for a ground atom.
func (a Atom) Key() string {
	return a.Predicate + "(" + strings.Join(a.Args, ",") + ")"
}

// Literal represents a positive or negated atom in a rule body.
type Literal struct {
	Predicate string   `json:"predicate"`
	Args      []string `json:"args"`
	Negated   bool     `json:"negated"`
}

// Rule represents a Datalog rule Head :- Body[0], ..., Body[m-1].
type Rule struct {
	ID   string    `json:"id"`
	Head Atom      `json:"head"`
	Body []Literal `json:"body"`
}

// BaseFact represents an Extensional Database (EDB) ground fact tagged with provenance token Token.
type BaseFact struct {
	Predicate string   `json:"predicate"`
	Args      []string `json:"args"`
	Token     string   `json:"token"`
}

// Monomial represents c * prod_{v in Vars} v in the commutative provenance semiring N[X].
type Monomial struct {
	Coeff int      `json:"coeff"`
	Vars  []string `json:"vars"` // sorted indeterminate tokens (with multiplicity for How-provenance)
}

// CanonicalKey returns the sorted variable product key (excluding coefficient).
func (m Monomial) CanonicalKey() string {
	sorted := append([]string(nil), m.Vars...)
	sort.Strings(sorted)
	return strings.Join(sorted, "*")
}

// WitnessSet returns the deduplicated sorted set of tokens appearing in the monomial.
func (m Monomial) WitnessSet() []string {
	seen := make(map[string]struct{}, len(m.Vars))
	out := make([]string, 0, len(m.Vars))
	for _, v := range m.Vars {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// DerivedFact holds a derived ground atom along with its Why-provenance and How-provenance polynomial.
type DerivedFact struct {
	Atom          Atom       `json:"atom"`
	Key           string     `json:"key"`
	Stratum       int        `json:"stratum"`
	IsEDB         bool       `json:"is_edb"`
	HowPolynomial string     `json:"how_polynomial"`
	Monomials     []Monomial `json:"monomials"`
	WhyWitnesses  [][]string `json:"why_witnesses"`
}

// EvaluationResult holds the stratified fixpoint evaluation output and provenance polynomials.
type EvaluationResult struct {
	StrataCount int                    `json:"strata_count"`
	Strata      map[string]int         `json:"strata"`
	Iterations  int                    `json:"iterations"`
	Facts       map[string]DerivedFact `json:"facts"`
	OrderedKeys []string               `json:"ordered_keys"`
}

// CounterfactualReport summarizes the effect of deleting/revoking a subset of EDB tokens.
type CounterfactualReport struct {
	DeletedTokens    []string               `json:"deleted_tokens"`
	SurvivingFacts   map[string]DerivedFact `json:"surviving_facts"`
	InvalidatedKeys  []string               `json:"invalidated_keys"`
	SurvivingKeys    []string               `json:"surviving_keys"`
}

func isVariable(term string) bool {
	if len(term) == 0 {
		return false
	}
	if term[0] == '?' {
		return true
	}
	return term[0] >= 'A' && term[0] <= 'Z'
}

func validateRuleSafety(r Rule) error {
	posVars := make(map[string]bool)
	for _, lit := range r.Body {
		if !lit.Negated {
			for _, arg := range lit.Args {
				if isVariable(arg) {
					posVars[arg] = true
				}
			}
		}
	}
	for _, arg := range r.Head.Args {
		if isVariable(arg) && !posVars[arg] {
			return ErrUnsafeRule
		}
	}
	for _, lit := range r.Body {
		if lit.Negated {
			for _, arg := range lit.Args {
				if isVariable(arg) && !posVars[arg] {
					return ErrUnsafeRule
				}
			}
		}
	}
	return nil
}

// StratifyRules computes the minimal stratum assignment for each predicate in rules.
func StratifyRules(rules []Rule) (map[string]int, int, error) {
	preds := make(map[string]bool)
	for _, r := range rules {
		if err := validateRuleSafety(r); err != nil {
			return nil, 0, err
		}
		preds[r.Head.Predicate] = true
		for _, b := range r.Body {
			preds[b.Predicate] = true
		}
	}

	strata := make(map[string]int, len(preds))
	for p := range preds {
		strata[p] = 0
	}

	maxStratum := len(preds) + 1
	changed := true
	for changed {
		changed = false
		for _, r := range rules {
			h := r.Head.Predicate
			for _, b := range r.Body {
				req := strata[b.Predicate]
				if b.Negated {
					req++
				}
				if req > strata[h] {
					strata[h] = req
					changed = true
					if strata[h] > maxStratum {
						return nil, 0, ErrUnstratifiableNegation
					}
				}
			}
		}
	}

	highest := 0
	for _, s := range strata {
		if s > highest {
			highest = s
		}
	}
	return strata, highest + 1, nil
}

func multiplyPolynomials(p1, p2 []Monomial) []Monomial {
	if len(p1) == 0 || len(p2) == 0 {
		return nil
	}
	out := make([]Monomial, 0, len(p1)*len(p2))
	for _, m1 := range p1 {
		for _, m2 := range p2 {
			vars := make([]string, 0, len(m1.Vars)+len(m2.Vars))
			vars = append(vars, m1.Vars...)
			vars = append(vars, m2.Vars...)
			sort.Strings(vars)
			out = append(out, Monomial{
				Coeff: m1.Coeff * m2.Coeff,
				Vars:  vars,
			})
		}
	}
	return normalizePolynomial(out)
}

func normalizePolynomial(mons []Monomial) []Monomial {
	byKey := make(map[string]*Monomial)
	keys := make([]string, 0, len(mons))
	for _, m := range mons {
		if m.Coeff <= 0 {
			continue
		}
		vars := append([]string(nil), m.Vars...)
		sort.Strings(vars)
		k := strings.Join(vars, "*")
		if existing, ok := byKey[k]; ok {
			existing.Coeff += m.Coeff
		} else {
			cp := Monomial{Coeff: m.Coeff, Vars: vars}
			byKey[k] = &cp
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	res := make([]Monomial, 0, len(keys))
	for _, k := range keys {
		res = append(res, *byKey[k])
	}
	return res
}

func formatPolynomial(mons []Monomial) string {
	norm := normalizePolynomial(mons)
	if len(norm) == 0 {
		return "0"
	}
	parts := make([]string, 0, len(norm))
	for _, m := range norm {
		k := m.CanonicalKey()
		if k == "" {
			parts = append(parts, fmt.Sprintf("%d", m.Coeff))
		} else if m.Coeff == 1 {
			parts = append(parts, k)
		} else {
			parts = append(parts, fmt.Sprintf("%d*%s", m.Coeff, k))
		}
	}
	return strings.Join(parts, " + ")
}

func computeMinimalWitnesses(mons []Monomial) [][]string {
	candidates := make([][]string, 0, len(mons))
	seen := make(map[string]bool)
	for _, m := range mons {
		w := m.WitnessSet()
		k := strings.Join(w, ",")
		if !seen[k] {
			seen[k] = true
			candidates = append(candidates, w)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if len(candidates[i]) != len(candidates[j]) {
			return len(candidates[i]) < len(candidates[j])
		}
		return strings.Join(candidates[i], ",") < strings.Join(candidates[j], ",")
	})

	minimal := make([][]string, 0, len(candidates))
	for _, cand := range candidates {
		superset := false
		for _, minW := range minimal {
			if isSubset(minW, cand) {
				superset = true
				break
			}
		}
		if !superset {
			minimal = append(minimal, cand)
		}
	}
	return minimal
}

func isSubset(sub, sup []string) bool {
	if len(sub) > len(sup) {
		return false
	}
	set := make(map[string]struct{}, len(sup))
	for _, v := range sup {
		set[v] = struct{}{}
	}
	for _, v := range sub {
		if _, ok := set[v]; !ok {
			return false
		}
	}
	return true
}

// EvaluateStratifiedWithProvenance evaluates a stratified Datalog program over EDB baseFacts
// using Semi-Naive bottom-up evaluation and computes How-provenance polynomials in N[X] and
// minimal Why-provenance witness sets.
func EvaluateStratifiedWithProvenance(baseFacts []BaseFact, rules []Rule) (*EvaluationResult, error) {
	strata, strataCount, err := StratifyRules(rules)
	if err != nil {
		return nil, err
	}

	facts := make(map[string]DerivedFact)
	for i, bf := range baseFacts {
		tok := bf.Token
		if tok == "" {
			tok = fmt.Sprintf("x%d", i+1)
		}
		atom := Atom{Predicate: bf.Predicate, Args: append([]string(nil), bf.Args...)}
		key := atom.Key()
		mon := Monomial{Coeff: 1, Vars: []string{tok}}
		if existing, ok := facts[key]; ok {
			merged := normalizePolynomial(append(existing.Monomials, mon))
			existing.Monomials = merged
			existing.HowPolynomial = formatPolynomial(merged)
			existing.WhyWitnesses = computeMinimalWitnesses(merged)
			facts[key] = existing
		} else {
			mons := []Monomial{mon}
			facts[key] = DerivedFact{
				Atom:          atom,
				Key:           key,
				Stratum:       0,
				IsEDB:         true,
				HowPolynomial: formatPolynomial(mons),
				Monomials:     mons,
				WhyWitnesses:  computeMinimalWitnesses(mons),
			}
		}
	}

	totalIterations := 0
	seenDerivations := make(map[string]bool)

	for s := 0; s < strataCount; s++ {
		var stratumRules []Rule
		for idx, r := range rules {
			if strata[r.Head.Predicate] == s {
				if r.ID == "" {
					r.ID = fmt.Sprintf("r%d", idx+1)
				}
				stratumRules = append(stratumRules, r)
			}
		}
		if len(stratumRules) == 0 {
			continue
		}

		// Semi-naive delta tracking: track keys updated in the previous round
		deltaKeys := make(map[string]bool, len(facts))
		for k := range facts {
			deltaKeys[k] = true
		}

		for len(deltaKeys) > 0 {
			totalIterations++
			nextDelta := make(map[string]bool)
			pendingAdditions := make(map[string][]Monomial)
			pendingAtoms := make(map[string]Atom)

			for _, r := range stratumRules {
				var posLits []Literal
				var negLits []Literal
				for _, lit := range r.Body {
					if lit.Negated {
						negLits = append(negLits, lit)
					} else {
						posLits = append(posLits, lit)
					}
				}

				var bindPos func(idx int, env map[string]string, usedDelta bool, poly []Monomial, groundBodyKeys []string)
				bindPos = func(idx int, env map[string]string, usedDelta bool, poly []Monomial, groundBodyKeys []string) {
					if idx == len(posLits) {
						if len(posLits) > 0 && !usedDelta {
							return
						}
						// Check all negated literals against completed lower-stratum facts
						for _, nlit := range negLits {
							nArgs := make([]string, len(nlit.Args))
							for i, a := range nlit.Args {
								if isVariable(a) {
									nArgs[i] = env[a]
								} else {
									nArgs[i] = a
								}
							}
							nKey := (Atom{Predicate: nlit.Predicate, Args: nArgs}).Key()
							if _, exists := facts[nKey]; exists {
								return
							}
						}

						hArgs := make([]string, len(r.Head.Args))
						for i, a := range r.Head.Args {
							if isVariable(a) {
								hArgs[i] = env[a]
							} else {
								hArgs[i] = a
							}
						}
						hAtom := Atom{Predicate: r.Head.Predicate, Args: hArgs}
						hKey := hAtom.Key()

						// Deduplicate identical rule firing on identical ground body facts + polynomials
						derivSig := r.ID + "->" + hKey + "::" + strings.Join(groundBodyKeys, "|") + "::" + formatPolynomial(poly)
						if seenDerivations[derivSig] {
							return
						}
						seenDerivations[derivSig] = true

						pendingAtoms[hKey] = hAtom
						pendingAdditions[hKey] = append(pendingAdditions[hKey], poly...)
						return
					}

					lit := posLits[idx]
					for fKey, f := range facts {
						if f.Atom.Predicate != lit.Predicate || len(f.Atom.Args) != len(lit.Args) {
							continue
						}
						nextEnv := make(map[string]string, len(env)+len(lit.Args))
						for k, v := range env {
							nextEnv[k] = v
						}
						matched := true
						for i, lArg := range lit.Args {
							fVal := f.Atom.Args[i]
							if isVariable(lArg) {
								if bound, ok := nextEnv[lArg]; ok && bound != fVal {
									matched = false
									break
								}
								nextEnv[lArg] = fVal
							} else if lArg != fVal {
								matched = false
								break
							}
						}
						if !matched {
							continue
						}
						nextPoly := multiplyPolynomials(poly, f.Monomials)
						nextBody := append(append([]string(nil), groundBodyKeys...), fKey)
						bindPos(idx+1, nextEnv, usedDelta || deltaKeys[fKey], nextPoly, nextBody)
					}
				}

				unitPoly := []Monomial{{Coeff: 1, Vars: nil}}
				bindPos(0, map[string]string{}, false, unitPoly, nil)
			}

			for hKey, addMons := range pendingAdditions {
				hAtom := pendingAtoms[hKey]
				if existing, ok := facts[hKey]; ok {
					oldPoly := existing.HowPolynomial
					merged := normalizePolynomial(append(existing.Monomials, addMons...))
					newPoly := formatPolynomial(merged)
					if newPoly != oldPoly {
						existing.Monomials = merged
						existing.HowPolynomial = newPoly
						existing.WhyWitnesses = computeMinimalWitnesses(merged)
						facts[hKey] = existing
						nextDelta[hKey] = true
					}
				} else {
					norm := normalizePolynomial(addMons)
					facts[hKey] = DerivedFact{
						Atom:          hAtom,
						Key:           hKey,
						Stratum:       s,
						IsEDB:         false,
						HowPolynomial: formatPolynomial(norm),
						Monomials:     norm,
						WhyWitnesses:  computeMinimalWitnesses(norm),
					}
					nextDelta[hKey] = true
				}
			}

			deltaKeys = nextDelta
		}
	}

	orderedKeys := make([]string, 0, len(facts))
	for k := range facts {
		orderedKeys = append(orderedKeys, k)
	}
	sort.Strings(orderedKeys)

	return &EvaluationResult{
		StrataCount: strataCount,
		Strata:      strata,
		Iterations:  totalIterations,
		Facts:       facts,
		OrderedKeys: orderedKeys,
	}, nil
}

// EvaluateCounterfactualDeletion evaluates the provenance polynomials in res when all tokens
// in deletedTokens are set to 0 (revoked/deleted).
func EvaluateCounterfactualDeletion(res *EvaluationResult, deletedTokens []string) *CounterfactualReport {
	revoked := make(map[string]bool, len(deletedTokens))
	for _, t := range deletedTokens {
		revoked[t] = true
	}

	surviving := make(map[string]DerivedFact)
	var survivingKeys []string
	var invalidatedKeys []string

	for _, key := range res.OrderedKeys {
		df := res.Facts[key]
		var keptMons []Monomial
		for _, m := range df.Monomials {
			killed := false
			for _, v := range m.Vars {
				if revoked[v] {
					killed = true
					break
				}
			}
			if !killed {
				keptMons = append(keptMons, m)
			}
		}
		norm := normalizePolynomial(keptMons)
		if len(norm) == 0 {
			invalidatedKeys = append(invalidatedKeys, key)
		} else {
			cp := df
			cp.Monomials = norm
			cp.HowPolynomial = formatPolynomial(norm)
			cp.WhyWitnesses = computeMinimalWitnesses(norm)
			surviving[key] = cp
			survivingKeys = append(survivingKeys, key)
		}
	}

	return &CounterfactualReport{
		DeletedTokens:   append([]string(nil), deletedTokens...),
		SurvivingFacts:  surviving,
		InvalidatedKeys: invalidatedKeys,
		SurvivingKeys:   survivingKeys,
	}
}
