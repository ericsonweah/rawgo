package datalog

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Version identifies the semantic version of github.com/ericsonweah/rawgo/primitives/datalog.
const Version = "v0.2.0"

var (
	// ErrUnstratifiableNegationCycle is returned when Tarjan SCC stratification detects a negative
	// (or non-monotonic aggregate) dependency edge inside a strongly connected component cycle.
	ErrUnstratifiableNegationCycle = errors.New("datalog: unstratifiable negation cycle in SCC")
	// ErrInvalidAggregation is returned when an aggregate rule is malformed or violates safety.
	ErrInvalidAggregation = errors.New("datalog: invalid or unsafe aggregation rule")
)

// AggOp enumerates supported stratified Datalog aggregation operators.
type AggOp string

const (
	AggMin   AggOp = "MIN"
	AggMax   AggOp = "MAX"
	AggCount AggOp = "COUNT"
	AggSum   AggOp = "SUM"
)

// AggregateSpec defines an aggregation function Op(TargetVar) bound to OutputVar in the rule head.
type AggregateSpec struct {
	Op        AggOp  `json:"op"`
	TargetVar string `json:"target_var"`
	OutputVar string `json:"output_var"`
}

// AggregateRule represents a stratified GROUP BY aggregation Horn rule:
// Head(GroupBy..., OutputVar) :- Body...
type AggregateRule struct {
	Head    Atom          `json:"head"`
	GroupBy []string      `json:"group_by"`
	Agg     AggregateSpec `json:"agg"`
	Body    []Atom        `json:"body"`
}

// ValidateSafety verifies that all GroupBy variables, TargetVar, Head variables (other than OutputVar),
// and negated body variables are bound by positive body literals.
func (ar AggregateRule) ValidateSafety() error {
	switch ar.Agg.Op {
	case AggMin, AggMax, AggCount, AggSum:
	default:
		return fmt.Errorf("%w: unsupported aggregate operator %q", ErrInvalidAggregation, ar.Agg.Op)
	}
	if ar.Agg.TargetVar == "" || ar.Agg.OutputVar == "" {
		return fmt.Errorf("%w: aggregate requires non-empty TargetVar and OutputVar", ErrInvalidAggregation)
	}

	posVars := make(map[string]bool)
	for _, b := range ar.Body {
		if !b.Negated {
			for _, t := range b.Terms {
				if t.IsVariable {
					posVars[t.Value] = true
				}
			}
		}
	}
	if !posVars[ar.Agg.TargetVar] {
		return fmt.Errorf("%w: aggregate target variable %s unbound in positive body", ErrUnsafeRule, ar.Agg.TargetVar)
	}
	for _, gv := range ar.GroupBy {
		if !posVars[gv] {
			return fmt.Errorf("%w: group-by variable %s unbound in positive body", ErrUnsafeRule, gv)
		}
	}
	hasOut := false
	for _, t := range ar.Head.Terms {
		if t.IsVariable {
			if t.Value == ar.Agg.OutputVar {
				hasOut = true
				continue
			}
			if !posVars[t.Value] {
				return fmt.Errorf("%w: head variable %s unbound in positive body", ErrUnsafeRule, t.Value)
			}
		}
	}
	if !hasOut {
		return fmt.Errorf("%w: head %s missing aggregate output variable %s", ErrInvalidAggregation, ar.Head.Predicate, ar.Agg.OutputVar)
	}
	for _, b := range ar.Body {
		if b.Negated {
			for _, t := range b.Terms {
				if t.IsVariable && !posVars[t.Value] {
					return fmt.Errorf("%w: negated variable %s unbound in positive body", ErrUnsafeRule, t.Value)
				}
			}
		}
	}
	return nil
}

// Stratum represents one topologically ordered evaluation layer produced by Tarjan SCC stratification.
type Stratum struct {
	Index          int             `json:"index"`
	Predicates     []string        `json:"predicates"`
	Rules          []Rule          `json:"rules"`
	AggregateRules []AggregateRule `json:"aggregate_rules,omitempty"`
}

// ProvenanceMonomial represents c * prod_{v} v^{Exponents[v]} in the Green-Karvounarakis-Tannen
// commutative provenance semiring N[X].
type ProvenanceMonomial struct {
	Coeff     uint64         `json:"coeff"`
	Exponents map[string]int `json:"exponents"`
	spine     map[string]bool
}

func (m ProvenanceMonomial) signature() string {
	if len(m.Exponents) == 0 {
		return "1"
	}
	vars := make([]string, 0, len(m.Exponents))
	for v, exp := range m.Exponents {
		if exp > 0 {
			vars = append(vars, v)
		}
	}
	if len(vars) == 0 {
		return "1"
	}
	sort.Strings(vars)
	var sb strings.Builder
	for i, v := range vars {
		if i > 0 {
			sb.WriteByte('*')
		}
		sb.WriteString(v)
		if exp := m.Exponents[v]; exp > 1 {
			sb.WriteByte('^')
			sb.WriteString(strconv.Itoa(exp))
		}
	}
	return sb.String()
}

// Variables returns the sorted set of base provenance variables with positive exponent in m.
func (m ProvenanceMonomial) Variables() []string {
	if len(m.Exponents) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.Exponents))
	for v, exp := range m.Exponents {
		if exp > 0 {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func (m ProvenanceMonomial) String() string {
	sig := m.signature()
	if sig == "1" {
		return strconv.FormatUint(m.Coeff, 10)
	}
	if m.Coeff == 1 {
		return sig
	}
	return strconv.FormatUint(m.Coeff, 10) + "*" + sig
}

// ProvenancePoly represents a canonical polynomial in N[X] (sum of ProvenanceMonomials).
type ProvenancePoly struct {
	Terms []ProvenanceMonomial `json:"terms"`
}

// PolyZero returns the additive identity 0 in N[X].
func PolyZero() ProvenancePoly { return ProvenancePoly{} }

// PolyOne returns the multiplicative identity 1 in N[X].
func PolyOne() ProvenancePoly {
	return ProvenancePoly{
		Terms: []ProvenanceMonomial{{Coeff: 1}},
	}
}

// PolyVar returns the generator polynomial 1*varName in N[X] for a tagged base EDB fact.
func PolyVar(varName string) ProvenancePoly {
	return ProvenancePoly{
		Terms: []ProvenanceMonomial{{
			Coeff:     1,
			Exponents: map[string]int{varName: 1},
		}},
	}
}

// IsZero reports whether p == 0 in N[X].
func (p ProvenancePoly) IsZero() bool {
	return len(p.Terms) == 0
}

func canonicalizePoly(terms []ProvenanceMonomial, maxTerms int) ProvenancePoly {
	if len(terms) == 0 {
		return ProvenancePoly{}
	}
	bySig := make(map[string]*ProvenanceMonomial, len(terms))
	sigs := make([]string, 0, len(terms))
	for _, t := range terms {
		if t.Coeff == 0 {
			continue
		}
		cleanExp := make(map[string]int, len(t.Exponents))
		for k, v := range t.Exponents {
			if v > 0 {
				cleanExp[k] = v
			}
		}
		cand := ProvenanceMonomial{
			Coeff:     t.Coeff,
			Exponents: cleanExp,
			spine:     t.spine,
		}
		sig := cand.signature()
		if ex, ok := bySig[sig]; ok {
			ex.Coeff += cand.Coeff
			if len(cand.spine) < len(ex.spine) {
				ex.spine = cand.spine
			}
		} else {
			cp := cand
			bySig[sig] = &cp
			sigs = append(sigs, sig)
		}
	}
	sort.Strings(sigs)
	if maxTerms > 0 && len(sigs) > maxTerms {
		sigs = sigs[:maxTerms]
	}
	out := make([]ProvenanceMonomial, len(sigs))
	for i, s := range sigs {
		out[i] = *bySig[s]
	}
	return ProvenancePoly{Terms: out}
}

// Add computes p + other in N[X] (alternative derivations).
func (p ProvenancePoly) Add(other ProvenancePoly) ProvenancePoly {
	if len(p.Terms) == 0 {
		return other
	}
	if len(other.Terms) == 0 {
		return p
	}
	combined := make([]ProvenanceMonomial, 0, len(p.Terms)+len(other.Terms))
	combined = append(combined, p.Terms...)
	combined = append(combined, other.Terms...)
	return canonicalizePoly(combined, 512)
}

// Mul computes p * other in N[X] (conjunctive join of premises).
func (p ProvenancePoly) Mul(other ProvenancePoly) ProvenancePoly {
	if len(p.Terms) == 0 || len(other.Terms) == 0 {
		return ProvenancePoly{}
	}
	prod := make([]ProvenanceMonomial, 0, len(p.Terms)*len(other.Terms))
	for _, a := range p.Terms {
		for _, b := range other.Terms {
			exps := make(map[string]int, len(a.Exponents)+len(b.Exponents))
			for k, v := range a.Exponents {
				exps[k] += v
			}
			for k, v := range b.Exponents {
				exps[k] += v
			}
			var sp map[string]bool
			if len(a.spine) > 0 || len(b.spine) > 0 {
				sp = make(map[string]bool, len(a.spine)+len(b.spine))
				for k := range a.spine {
					sp[k] = true
				}
				for k := range b.spine {
					sp[k] = true
				}
			}
			prod = append(prod, ProvenanceMonomial{
				Coeff:     a.Coeff * b.Coeff,
				Exponents: exps,
				spine:     sp,
			})
		}
	}
	return canonicalizePoly(prod, 512)
}

func (p ProvenancePoly) String() string {
	if len(p.Terms) == 0 {
		return "0"
	}
	parts := make([]string, len(p.Terms))
	for i, t := range p.Terms {
		parts[i] = t.String()
	}
	return strings.Join(parts, " + ")
}

// AllWitnessSets returns all distinct sorted base-fact variable sets across monomials of p.
func (p ProvenancePoly) AllWitnessSets() [][]string {
	if len(p.Terms) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(p.Terms))
	var sets [][]string
	for _, t := range p.Terms {
		vs := t.Variables()
		k := strings.Join(vs, ",")
		if !seen[k] {
			seen[k] = true
			sets = append(sets, vs)
		}
	}
	sortWitnessSets(sets)
	return sets
}

// MinimalWitnessSets projects p from N[X] onto PosBool/Why-provenance minimal witness sets
// (the subset-minimal antichain of base EDB provenance variable sets).
func (p ProvenancePoly) MinimalWitnessSets() [][]string {
	all := p.AllWitnessSets()
	if len(all) <= 1 {
		return all
	}
	isSubset := func(sub, sup []string) bool {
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

	var minimal [][]string
	for i, cand := range all {
		dominated := false
		for j, other := range all {
			if i != j && len(other) < len(cand) && isSubset(other, cand) {
				dominated = true
				break
			}
		}
		if !dominated {
			minimal = append(minimal, cand)
		}
	}
	sortWitnessSets(minimal)
	return minimal
}

func sortWitnessSets(sets [][]string) {
	sort.Slice(sets, func(i, j int) bool {
		if len(sets[i]) != len(sets[j]) {
			return len(sets[i]) < len(sets[j])
		}
		for k := range sets[i] {
			if sets[i][k] != sets[j][k] {
				return sets[i][k] < sets[j][k]
			}
		}
		return false
	})
}

// WhyProvenanceExplanation reports both the N[X] provenance polynomial and the exact minimal
// witness derivation sets of base EDB variables for a queried ground tuple.
type WhyProvenanceExplanation struct {
	Fact               string         `json:"fact"`
	Found              bool           `json:"found"`
	Polynomial         ProvenancePoly `json:"polynomial"`
	PolynomialString   string         `json:"polynomial_string"`
	AllWitnessSets     [][]string     `json:"all_witness_sets"`
	MinimalWitnessSets [][]string     `json:"minimal_witness_sets"`
}

// SemiNaiveStats records differential evaluation metrics across strata.
type SemiNaiveStats struct {
	StrataCount            int `json:"strata_count"`
	TotalIterations        int `json:"total_iterations"`
	TotalGroundFacts       int `json:"total_ground_facts"`
	BaseEDBFacts           int `json:"base_edb_facts"`
	DerivedIDBFacts        int `json:"derived_idb_facts"`
	DifferentialJoinSteps  int `json:"differential_join_steps"`
	RuleDerivationsEmitted int `json:"rule_derivations_emitted"`
}

// MagicRewriteInfo records sideways information passing (SIPS) adornments and magic demand rules
// synthesized by RewriteMagicSets.
type MagicRewriteInfo struct {
	OriginalGoal      Atom     `json:"original_goal"`
	AdornedGoal       Atom     `json:"adorned_goal"`
	GoalAdornment     string   `json:"goal_adornment"`
	SeedFact          Atom     `json:"seed_fact"`
	AdornedPredicates []string `json:"adorned_predicates"`
	MagicPredicates   []string `json:"magic_predicates"`
}

// StratifiedProgram implements Tarjan-SCC stratified negation, exact differential semi-naive
// evaluation (old vs delta partitioning), GROUP BY aggregations, Green-Karvounarakis-Tannen N[X]
// provenance semiring tracking, and Magic Sets rewriting.
type StratifiedProgram struct {
	edbByPred    map[string][]Atom
	edbFactSet   map[string]Atom
	edbTags      map[string]string // ground fact key -> provenance variable ("e1", "e2", ...)
	tagToFact    map[string]Atom
	nextTagSeq   int
	rules        []Rule
	aggRules     []AggregateRule
	relByPred    map[string][]Atom
	factSet      map[string]Atom
	polyByFact   map[string]ProvenancePoly
	evaluated    bool
	lastStats    SemiNaiveStats
	MagicInfo    *MagicRewriteInfo
}

// NewStratifiedProgram creates an empty StratifiedProgram.
func NewStratifiedProgram() *StratifiedProgram {
	return &StratifiedProgram{
		edbByPred:  make(map[string][]Atom),
		edbFactSet: make(map[string]Atom),
		edbTags:    make(map[string]string),
		tagToFact:  make(map[string]Atom),
		relByPred:  make(map[string][]Atom),
		factSet:    make(map[string]Atom),
		polyByFact: make(map[string]ProvenancePoly),
	}
}

// AddTaggedFact inserts a ground EDB fact tagged with explicit provenance variable tag (e.g. "e1").
func (p *StratifiedProgram) AddTaggedFact(tag string, predicate string, constants ...string) error {
	terms := make([]Term, len(constants))
	for i, c := range constants {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	a := Atom{Predicate: predicate, Terms: terms}
	return p.addEDBAtom(tag, a)
}

// AddFact inserts a ground EDB fact and automatically assigns the next provenance tag ("e1", "e2", ...).
func (p *StratifiedProgram) AddFact(predicate string, constants ...string) (string, error) {
	p.nextTagSeq++
	tag := fmt.Sprintf("e%d", p.nextTagSeq)
	if err := p.AddTaggedFact(tag, predicate, constants...); err != nil {
		return "", err
	}
	terms := make([]Term, len(constants))
	for i, c := range constants {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	a := Atom{Predicate: predicate, Terms: terms}
	return p.edbTags[a.Key()], nil
}

func (p *StratifiedProgram) addEDBAtom(tag string, a Atom) error {
	for _, t := range a.Terms {
		if t.IsVariable {
			return fmt.Errorf("%w: EDB fact cannot contain variable %s", ErrSyntax, t.Value)
		}
	}
	key := a.Key()
	if existingTag, exists := p.edbTags[key]; exists {
		if tag != "" && !strings.HasPrefix(tag, "$auto_") {
			delete(p.tagToFact, existingTag)
			p.edbTags[key] = tag
			p.tagToFact[tag] = a
		}
		return nil
	}
	if tag == "" {
		p.nextTagSeq++
		tag = fmt.Sprintf("e%d", p.nextTagSeq)
	}
	p.edbFactSet[key] = a
	p.edbByPred[a.Predicate] = append(p.edbByPred[a.Predicate], a)
	p.edbTags[key] = tag
	p.tagToFact[tag] = a
	p.evaluated = false
	return nil
}

// FactTag returns the provenance variable assigned to a ground EDB fact.
func (p *StratifiedProgram) FactTag(predicate string, constants ...string) (string, bool) {
	terms := make([]Term, len(constants))
	for i, c := range constants {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	a := Atom{Predicate: predicate, Terms: terms}
	tag, ok := p.edbTags[a.Key()]
	return tag, ok
}

// AddRule validates safety and appends a Horn rule.
func (p *StratifiedProgram) AddRule(r Rule) error {
	if err := r.ValidateSafety(); err != nil {
		return err
	}
	p.rules = append(p.rules, r)
	p.evaluated = false
	return nil
}

// AddAggregateRule validates safety and appends a stratified GROUP BY aggregation rule.
func (p *StratifiedProgram) AddAggregateRule(ar AggregateRule) error {
	if err := ar.ValidateSafety(); err != nil {
		return err
	}
	p.aggRules = append(p.aggRules, ar)
	p.evaluated = false
	return nil
}

func tryParseAggregateHead(headStr string) (Atom, *AggregateSpec, []string, bool, error) {
	s := strings.TrimSpace(headStr)
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx <= 0 || closeIdx <= openIdx || closeIdx != len(s)-1 {
		return Atom{}, nil, nil, false, nil
	}
	pred := strings.TrimSpace(s[:openIdx])
	args := splitTopLevelComma(strings.TrimSpace(s[openIdx+1 : closeIdx]))
	var spec *AggregateSpec
	var groupBy []string
	terms := make([]Term, 0, len(args))

	for i, rawArg := range args {
		arg := strings.TrimSpace(rawArg)
		pOpen := strings.IndexByte(arg, '(')
		pClose := strings.LastIndexByte(arg, ')')
		if pOpen > 0 && pClose == len(arg)-1 {
			opUpper := strings.ToUpper(strings.TrimSpace(arg[:pOpen]))
			innerVar := strings.TrimSpace(arg[pOpen+1 : pClose])
			switch AggOp(opUpper) {
			case AggMin, AggMax, AggCount, AggSum:
				if spec != nil {
					return Atom{}, nil, nil, false, fmt.Errorf("%w: multiple aggregates in head %q", ErrInvalidAggregation, headStr)
				}
				if !isVarToken(innerVar) {
					return Atom{}, nil, nil, false, fmt.Errorf("%w: aggregate argument %q must be variable", ErrInvalidAggregation, innerVar)
				}
				outVar := fmt.Sprintf("$agg_%d", i)
				spec = &AggregateSpec{
					Op:        AggOp(opUpper),
					TargetVar: innerVar,
					OutputVar: outVar,
				}
				terms = append(terms, Term{Value: outVar, IsVariable: true})
				continue
			}
		}
		tm := parseTerm(arg)
		terms = append(terms, tm)
		if tm.IsVariable {
			groupBy = append(groupBy, tm.Value)
		}
	}
	if spec == nil {
		return Atom{}, nil, nil, false, nil
	}
	return Atom{Predicate: pred, Terms: terms}, spec, groupBy, true, nil
}

// LoadProgram parses EDB facts (with optional `[e1]` provenance annotations), recursive Horn rules,
// stratified `not` literals, and `GROUP BY` aggregate rules (`MIN`, `MAX`, `COUNT`, `SUM`).
func (p *StratifiedProgram) LoadProgram(src string) error {
	var cleanLines []string
	for _, line := range strings.Split(src, "\n") {
		if idx := strings.Index(line, "%"); idx >= 0 {
			line = line[:idx]
		}
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		cleanLines = append(cleanLines, line)
	}
	joined := strings.Join(cleanLines, " ")
	stmts := strings.Split(joined, ".")
	for _, rawStmt := range stmts {
		stmt := strings.TrimSpace(rawStmt)
		if stmt == "" || strings.HasPrefix(stmt, "?-") {
			continue
		}
		if idx := strings.Index(stmt, ":-"); idx >= 0 {
			headStr := strings.TrimSpace(stmt[:idx])
			bodyStr := strings.TrimSpace(stmt[idx+2:])
			bodyParts := splitTopLevelComma(bodyStr)
			body := make([]Atom, 0, len(bodyParts))
			for _, bp := range bodyParts {
				ba, err := ParseAtom(bp)
				if err != nil {
					return err
				}
				body = append(body, ba)
			}

			aggHead, aggSpec, groupBy, isAgg, err := tryParseAggregateHead(headStr)
			if err != nil {
				return err
			}
			if isAgg {
				if err := p.AddAggregateRule(AggregateRule{
					Head:    aggHead,
					GroupBy: groupBy,
					Agg:     *aggSpec,
					Body:    body,
				}); err != nil {
					return err
				}
				continue
			}

			head, err := ParseAtom(headStr)
			if err != nil {
				return err
			}
			if err := p.AddRule(Rule{Head: head, Body: body}); err != nil {
				return err
			}
		} else {
			tag := ""
			if strings.HasPrefix(stmt, "[") {
				if closeBr := strings.IndexByte(stmt, ']'); closeBr > 1 {
					tag = strings.TrimSpace(stmt[1:closeBr])
					stmt = strings.TrimSpace(stmt[closeBr+1:])
				}
			}
			fact, err := ParseAtom(stmt)
			if err != nil {
				return err
			}
			if err := p.addEDBAtom(tag, fact); err != nil {
				return err
			}
		}
	}
	return nil
}

// ComputeStrata builds the predicate dependency graph, decomposes strongly connected components
// via Tarjan's O(|V|+|E|) algorithm, returns ErrUnstratifiableNegationCycle if any negative (or
// non-monotonic aggregate) edge lies inside an SCC cycle, and orders SCCs into topological strata.
func (p *StratifiedProgram) ComputeStrata() ([]Stratum, error) {
	if len(p.rules) == 0 && len(p.aggRules) == 0 {
		return nil, nil
	}

	type depEdge struct {
		from     string
		to       string
		negative bool
	}

	predSet := make(map[string]bool)
	for pred := range p.edbByPred {
		predSet[pred] = true
	}
	var edges []depEdge
	for _, r := range p.rules {
		predSet[r.Head.Predicate] = true
		for _, b := range r.Body {
			predSet[b.Predicate] = true
			edges = append(edges, depEdge{
				from:     b.Predicate,
				to:       r.Head.Predicate,
				negative: b.Negated,
			})
		}
	}
	for _, ar := range p.aggRules {
		predSet[ar.Head.Predicate] = true
		for _, b := range ar.Body {
			predSet[b.Predicate] = true
			// Stratified aggregations require lower-stratum completion; COUNT/SUM in an SCC cycle are non-monotonic.
			nonMonoCycleRisk := b.Negated || ar.Agg.Op == AggCount || ar.Agg.Op == AggSum
			edges = append(edges, depEdge{
				from:     b.Predicate,
				to:       ar.Head.Predicate,
				negative: nonMonoCycleRisk && (b.Negated || b.Predicate == ar.Head.Predicate),
			})
			if b.Negated {
				edges[len(edges)-1].negative = true
			}
		}
	}

	preds := make([]string, 0, len(predSet))
	for pr := range predSet {
		preds = append(preds, pr)
	}
	sort.Strings(preds)

	adj := make(map[string][]string, len(preds))
	for _, e := range edges {
		adj[e.from] = append(adj[e.from], e.to)
	}
	for pr := range adj {
		sort.Strings(adj[pr])
	}

	// Tarjan's Strongly Connected Components algorithm.
	index := 0
	indices := make(map[string]int, len(preds))
	lowlink := make(map[string]int, len(preds))
	onStack := make(map[string]bool, len(preds))
	visited := make(map[string]bool, len(preds))
	var stack []string
	var sccs [][]string
	sccOf := make(map[string]int, len(preds))

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = index
		lowlink[v] = index
		index++
		visited[v] = true
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if !visited[w] {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			sccIdx := len(sccs)
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				sccOf[w] = sccIdx
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			sort.Strings(comp)
			sccs = append(sccs, comp)
		}
	}

	for _, pr := range preds {
		if !visited[pr] {
			strongConnect(pr)
		}
	}

	// Check for negative edges (or non-monotonic COUNT/SUM cycles) inside any single SCC.
	for _, e := range edges {
		if sccOf[e.from] == sccOf[e.to] && e.negative {
			return nil, fmt.Errorf("%w: %w (%s -> %s in SCC %v)",
				ErrUnstratifiableNegationCycle, ErrUnstratifiableNegation, e.from, e.to, sccs[sccOf[e.from]])
		}
	}
	for _, ar := range p.aggRules {
		for _, b := range ar.Body {
			if sccOf[b.Predicate] == sccOf[ar.Head.Predicate] && (ar.Agg.Op == AggCount || ar.Agg.Op == AggSum) {
				return nil, fmt.Errorf("%w: non-stratifiable %s cycle (%s -> %s)",
					ErrUnstratifiableNegationCycle, ar.Agg.Op, b.Predicate, ar.Head.Predicate)
			}
		}
	}

	// Tarjan pops sink SCCs first; reverse so source SCCs come first in topological order!
	numSCC := len(sccs)
	topoSCCs := make([][]string, numSCC)
	newSCCOf := make(map[string]int, len(preds))
	for i := 0; i < numSCC; i++ {
		topoIdx := numSCC - 1 - i
		topoSCCs[topoIdx] = sccs[i]
		for _, pr := range sccs[i] {
			newSCCOf[pr] = topoIdx
		}
	}

	// Compute condensation-DAG stratum level for each SCC so every inter-SCC dependency (including
	// negation and GROUP BY aggregation) has strictly lower stratum than its consumer.
	sccLevel := make([]int, numSCC)
	maxLevel := 0
	for _, e := range edges {
		uSCC := newSCCOf[e.from]
		vSCC := newSCCOf[e.to]
		if uSCC != vSCC {
			// uSCC < vSCC is guaranteed by topological ordering of Tarjan SCCs.
			if sccLevel[uSCC]+1 > sccLevel[vSCC] {
				sccLevel[vSCC] = sccLevel[uSCC] + 1
			}
		}
	}
	// Re-relax in topological order to propagate longest path lengths across condensation DAG.
	condAdj := make([][]int, numSCC)
	for _, e := range edges {
		u, v := newSCCOf[e.from], newSCCOf[e.to]
		if u != v {
			condAdj[u] = append(condAdj[u], v)
		}
	}
	for u := 0; u < numSCC; u++ {
		if sccLevel[u] > maxLevel {
			maxLevel = sccLevel[u]
		}
		for _, v := range condAdj[u] {
			if sccLevel[u]+1 > sccLevel[v] {
				sccLevel[v] = sccLevel[u] + 1
				if sccLevel[v] > maxLevel {
					maxLevel = sccLevel[v]
				}
			}
		}
	}

	strata := make([]Stratum, maxLevel+1)
	for lv := 0; lv <= maxLevel; lv++ {
		strata[lv].Index = lv
	}
	for sIdx, comp := range topoSCCs {
		lv := sccLevel[sIdx]
		strata[lv].Predicates = append(strata[lv].Predicates, comp...)
	}
	for lv := range strata {
		sort.Strings(strata[lv].Predicates)
	}
	for _, r := range p.rules {
		lv := sccLevel[newSCCOf[r.Head.Predicate]]
		strata[lv].Rules = append(strata[lv].Rules, r)
	}
	for _, ar := range p.aggRules {
		lv := sccLevel[newSCCOf[ar.Head.Predicate]]
		strata[lv].AggregateRules = append(strata[lv].AggregateRules, ar)
	}
	return strata, nil
}

type semiTuple struct {
	atom Atom
	key  string
}

func pruneCyclicMonomials(poly ProvenancePoly, headKey string) ProvenancePoly {
	if len(poly.Terms) == 0 {
		return poly
	}
	kept := make([]ProvenanceMonomial, 0, len(poly.Terms))
	for _, t := range poly.Terms {
		if t.spine != nil && t.spine[headKey] {
			continue
		}
		nextSpine := make(map[string]bool, len(t.spine)+1)
		for k := range t.spine {
			nextSpine[k] = true
		}
		nextSpine[headKey] = true
		t.spine = nextSpine
		kept = append(kept, t)
	}
	return canonicalizePoly(kept, 256)
}

func polySubtractExisting(sum, prev ProvenancePoly) ProvenancePoly {
	if len(prev.Terms) == 0 {
		return sum
	}
	prevCoeff := make(map[string]uint64, len(prev.Terms))
	for _, t := range prev.Terms {
		prevCoeff[t.signature()] = t.Coeff
	}
	var diff []ProvenanceMonomial
	for _, t := range sum.Terms {
		pc := prevCoeff[t.signature()]
		if t.Coeff > pc {
			nt := t
			nt.Coeff = t.Coeff - pc
			diff = append(diff, nt)
		}
	}
	return canonicalizePoly(diff, 256)
}

// EvaluateSemiNaive executes stratified differential semi-naive evaluation (cur_{<i} x delta_i x old_{>i})
// with GROUP BY aggregations and N[X] provenance semiring polynomial propagation.
func (p *StratifiedProgram) EvaluateSemiNaive() (SemiNaiveStats, error) {
	strata, err := p.ComputeStrata()
	if err != nil {
		p.relByPred = make(map[string][]Atom)
		p.factSet = make(map[string]Atom)
		p.polyByFact = make(map[string]ProvenancePoly)
		if len(p.edbFactSet) > 0 && len(p.rules) == 0 && len(p.aggRules) == 0 {
			for k, a := range p.edbFactSet {
				p.factSet[k] = a
				p.relByPred[a.Predicate] = append(p.relByPred[a.Predicate], a)
				p.polyByFact[k] = PolyVar(p.edbTags[k])
			}
			p.evaluated = true
			p.lastStats = SemiNaiveStats{
				TotalGroundFacts: len(p.factSet),
				BaseEDBFacts:     len(p.edbFactSet),
			}
			return p.lastStats, nil
		}
		return SemiNaiveStats{}, err
	}

	p.relByPred = make(map[string][]Atom)
	p.factSet = make(map[string]Atom, len(p.edbFactSet)*2)
	p.polyByFact = make(map[string]ProvenancePoly, len(p.edbFactSet)*2)

	for pred, atoms := range p.edbByPred {
		cp := make([]Atom, len(atoms))
		copy(cp, atoms)
		p.relByPred[pred] = cp
		for _, a := range atoms {
			k := a.Key()
			p.factSet[k] = a
			p.polyByFact[k] = PolyVar(p.edbTags[k])
		}
	}

	stats := SemiNaiveStats{
		StrataCount:  len(strata),
		BaseEDBFacts: len(p.edbFactSet),
	}

	for _, st := range strata {
		if len(st.Rules) == 0 && len(st.AggregateRules) == 0 {
			continue
		}

		inStratum := make(map[string]bool, len(st.Predicates))
		for _, pr := range st.Predicates {
			inStratum[pr] = true
		}

		var baseRules, recRules []Rule
		for _, r := range st.Rules {
			hasSameStratumBody := false
			for _, b := range r.Body {
				if !b.Negated && inStratum[b.Predicate] {
					hasSameStratumBody = true
					break
				}
			}
			if hasSameStratumBody {
				recRules = append(recRules, r)
			} else {
				baseRules = append(baseRules, r)
			}
		}

		// Track oldPoly and deltaPoly per ground fact in this stratum for exact semiring semi-naive!
		oldPoly := make(map[string]ProvenancePoly)
		deltaPoly := make(map[string]ProvenancePoly)
		curTuples := make(map[string][]semiTuple)
		oldTuples := make(map[string][]semiTuple)
		deltaTuples := make(map[string][]semiTuple)

		for pr := range p.relByPred {
			list := make([]semiTuple, 0, len(p.relByPred[pr]))
			for _, a := range p.relByPred[pr] {
				k := a.Key()
				list = append(list, semiTuple{atom: a, key: k})
				if inStratum[pr] {
					deltaPoly[k] = p.polyByFact[k]
				} else {
					oldPoly[k] = p.polyByFact[k]
				}
			}
			curTuples[pr] = list
			if inStratum[pr] {
				deltaTuples[pr] = append([]semiTuple(nil), list...)
			} else {
				oldTuples[pr] = list
			}
		}

		recordDerived := func(pending map[string]struct {
			atom Atom
			poly ProvenancePoly
		}, headAtom Atom, contrib ProvenancePoly) {
			hk := headAtom.Key()
			clean := pruneCyclicMonomials(contrib, hk)
			if clean.IsZero() {
				return
			}
			stats.RuleDerivationsEmitted++
			if ex, ok := pending[hk]; ok {
				ex.poly = ex.poly.Add(clean)
				pending[hk] = ex
			} else {
				pending[hk] = struct {
					atom Atom
					poly ProvenancePoly
				}{atom: headAtom, poly: clean}
			}
		}

		commitPending := func(pending map[string]struct {
			atom Atom
			poly ProvenancePoly
		}) bool {
			// Advance current stratum tuples from delta -> old before installing new deltas.
			for pr := range inStratum {
				for _, dt := range deltaTuples[pr] {
					if _, hadOld := oldPoly[dt.key]; !hadOld {
						oldTuples[pr] = append(oldTuples[pr], dt)
					}
					oldPoly[dt.key] = p.polyByFact[dt.key]
					delete(deltaPoly, dt.key)
				}
				deltaTuples[pr] = deltaTuples[pr][:0]
			}

			anyNew := false
			keys := make([]string, 0, len(pending))
			for k := range pending {
				keys = append(keys, k)
			}
			sort.Strings(keys)

			for _, k := range keys {
				item := pending[k]
				prev := p.polyByFact[k]
				merged := prev.Add(item.poly)
				inc := polySubtractExisting(merged, prev)
				if inc.IsZero() {
					continue
				}
				anyNew = true
				if _, existed := p.factSet[k]; !existed {
					p.factSet[k] = item.atom
					p.relByPred[item.atom.Predicate] = append(p.relByPred[item.atom.Predicate], item.atom)
					curTuples[item.atom.Predicate] = append(curTuples[item.atom.Predicate], semiTuple{atom: item.atom, key: k})
				}
				p.polyByFact[k] = merged
				deltaPoly[k] = inc
				deltaTuples[item.atom.Predicate] = append(deltaTuples[item.atom.Predicate], semiTuple{atom: item.atom, key: k})
			}
			return anyNew
		}

		// Step 1: Evaluate non-recursive baseRules in this stratum ONCE.
		if len(baseRules) > 0 {
			stats.TotalIterations++
			basePending := make(map[string]struct {
				atom Atom
				poly ProvenancePoly
			})
			// Preserve existing EDB facts of inStratum predicates alongside newly derived base facts.
			for pr := range inStratum {
				for _, dt := range deltaTuples[pr] {
					basePending[dt.key] = struct {
						atom Atom
						poly ProvenancePoly
					}{atom: dt.atom, poly: p.polyByFact[dt.key]}
				}
				// Reset so commitPending installs union of pre-existing EDB + baseRules into deltaTuples cleanly.
				oldTuples[pr] = nil
				deltaTuples[pr] = nil
				curTuples[pr] = nil
				for _, a := range p.relByPred[pr] {
					delete(p.factSet, a.Key())
					delete(p.polyByFact, a.Key())
					delete(oldPoly, a.Key())
					delete(deltaPoly, a.Key())
				}
				p.relByPred[pr] = nil
			}

			for _, r := range baseRules {
				p.evalRuleFullOnce(r, curTuples, &stats, func(ha Atom, poly ProvenancePoly) {
					recordDerived(basePending, ha, poly)
				})
			}
			commitPending(basePending)
		}

		// Step 2: Exact differential Semi-Naive loop over recRules:
		// For positive literals P_0 .. P_{m-1}, slice i joins:
		//   curTuples[P_0..P_{i-1}] x deltaTuples[P_i] x oldTuples[P_{i+1}..P_{m-1}]
		if len(recRules) > 0 {
			for {
				hasDelta := false
				for pr := range inStratum {
					if len(deltaTuples[pr]) > 0 {
						hasDelta = true
						break
					}
				}
				if !hasDelta {
					break
				}
				stats.TotalIterations++
				roundPending := make(map[string]struct {
					atom Atom
					poly ProvenancePoly
				})

				for _, r := range recRules {
					var posIdx []int
					var negAtoms []Atom
					for idx, b := range r.Body {
						if b.Negated {
							negAtoms = append(negAtoms, b)
						} else {
							posIdx = append(posIdx, idx)
						}
					}

					for slicePos, deltaBodyIdx := range posIdx {
						dPred := r.Body[deltaBodyIdx].Predicate
						if !inStratum[dPred] || len(deltaTuples[dPred]) == 0 {
							continue
						}

						type joinState struct {
							env  map[string]string
							poly ProvenancePoly
						}
						states := []joinState{{env: make(map[string]string), poly: PolyOne()}}

						for kPos, bodyIdx := range posIdx {
							pat := r.Body[bodyIdx]
							var cands []semiTuple
							var mode int // 0=cur, 1=delta, 2=old
							if !inStratum[pat.Predicate] {
								cands = curTuples[pat.Predicate]
								mode = 0
							} else if kPos < slicePos {
								cands = curTuples[pat.Predicate]
								mode = 0
							} else if kPos == slicePos {
								cands = deltaTuples[pat.Predicate]
								mode = 1
							} else {
								cands = oldTuples[pat.Predicate]
								mode = 2
							}
							if len(cands) == 0 {
								states = nil
								break
							}

							var nextStates []joinState
							for _, stState := range states {
								for _, cand := range cands {
									stats.DifferentialJoinSteps++
									if nextEnv, ok := unifyAtomWithGround(pat, cand.atom, stState.env); ok {
										var cPoly ProvenancePoly
										switch mode {
										case 0:
											cPoly = p.polyByFact[cand.key]
										case 1:
											cPoly = deltaPoly[cand.key]
										case 2:
											cPoly = oldPoly[cand.key]
										}
										if cPoly.IsZero() {
											continue
										}
										nextStates = append(nextStates, joinState{
											env:  nextEnv,
											poly: stState.poly.Mul(cPoly),
										})
									}
								}
							}
							states = nextStates
							if len(states) == 0 {
								break
							}
						}

						for _, stState := range states {
							negOK := true
							for _, negPat := range negAtoms {
								gn := substituteAtom(negPat, stState.env)
								if _, exists := p.factSet[gn.Key()]; exists {
									negOK = false
									break
								}
							}
							if !negOK {
								continue
							}
							ha := substituteAtom(r.Head, stState.env)
							recordDerived(roundPending, ha, stState.poly)
						}
					}
				}

				if !commitPending(roundPending) {
					break
				}
			}
		}

		// Step 3: Evaluate stratified GROUP BY AggregateRules in this stratum.
		if len(st.AggregateRules) > 0 {
			stats.TotalIterations++
			for _, ar := range st.AggregateRules {
				p.evalAggregateRule(ar, curTuples, &stats)
			}
		}
	}

	p.evaluated = true
	stats.TotalGroundFacts = len(p.factSet)
	stats.DerivedIDBFacts = len(p.factSet) - len(p.edbFactSet)
	p.lastStats = stats
	return stats, nil
}

func (p *StratifiedProgram) evalRuleFullOnce(
	r Rule,
	curTuples map[string][]semiTuple,
	stats *SemiNaiveStats,
	emit func(Atom, ProvenancePoly),
) {
	type joinState struct {
		env  map[string]string
		poly ProvenancePoly
	}
	states := []joinState{{env: make(map[string]string), poly: PolyOne()}}
	var negAtoms []Atom
	for _, b := range r.Body {
		if b.Negated {
			negAtoms = append(negAtoms, b)
			continue
		}
		cands := curTuples[b.Predicate]
		if len(cands) == 0 {
			return
		}
		var next []joinState
		for _, st := range states {
			for _, cand := range cands {
				stats.DifferentialJoinSteps++
				if nextEnv, ok := unifyAtomWithGround(b, cand.atom, st.env); ok {
					next = append(next, joinState{
						env:  nextEnv,
						poly: st.poly.Mul(p.polyByFact[cand.key]),
					})
				}
			}
		}
		states = next
		if len(states) == 0 {
			return
		}
	}
	for _, st := range states {
		negOK := true
		for _, negPat := range negAtoms {
			gn := substituteAtom(negPat, st.env)
			if _, exists := p.factSet[gn.Key()]; exists {
				negOK = false
				break
			}
		}
		if negOK {
			emit(substituteAtom(r.Head, st.env), st.poly)
		}
	}
}

func compareScalarValues(a, b string) int {
	ia, errA := strconv.ParseInt(a, 10, 64)
	ib, errB := strconv.ParseInt(b, 10, 64)
	if errA == nil && errB == nil {
		switch {
		case ia < ib:
			return -1
		case ia > ib:
			return 1
		default:
			return 0
		}
	}
	fa, errFA := strconv.ParseFloat(a, 64)
	fb, errFB := strconv.ParseFloat(b, 64)
	if errFA == nil && errFB == nil {
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(a, b)
}

func (p *StratifiedProgram) evalAggregateRule(
	ar AggregateRule,
	curTuples map[string][]semiTuple,
	stats *SemiNaiveStats,
) {
	// Collect all distinct body variable names for set-semantics projection.
	varSet := make(map[string]bool)
	for _, b := range ar.Body {
		for _, t := range b.Terms {
			if t.IsVariable {
				varSet[t.Value] = true
			}
		}
	}
	bodyVars := make([]string, 0, len(varSet))
	for v := range varSet {
		bodyVars = append(bodyVars, v)
	}
	sort.Strings(bodyVars)

	type aggRow struct {
		env  map[string]string
		poly ProvenancePoly
	}
	rowByEnvKey := make(map[string]aggRow)
	var rowKeys []string

	tempRule := Rule{Head: ar.Head, Body: ar.Body}
	p.evalRuleFullOnce(tempRule, curTuples, stats, func(_ Atom, poly ProvenancePoly) {})

	// Re-run body valuation capture cleanly to preserve full env bindings.
	type joinState struct {
		env  map[string]string
		poly ProvenancePoly
	}
	states := []joinState{{env: make(map[string]string), poly: PolyOne()}}
	var negAtoms []Atom
	for _, b := range ar.Body {
		if b.Negated {
			negAtoms = append(negAtoms, b)
			continue
		}
		cands := curTuples[b.Predicate]
		if len(cands) == 0 {
			return
		}
		var next []joinState
		for _, st := range states {
			for _, cand := range cands {
				if nextEnv, ok := unifyAtomWithGround(b, cand.atom, st.env); ok {
					next = append(next, joinState{
						env:  nextEnv,
						poly: st.poly.Mul(p.polyByFact[cand.key]),
					})
				}
			}
		}
		states = next
		if len(states) == 0 {
			return
		}
	}
	for _, st := range states {
		negOK := true
		for _, negPat := range negAtoms {
			gn := substituteAtom(negPat, st.env)
			if _, exists := p.factSet[gn.Key()]; exists {
				negOK = false
				break
			}
		}
		if !negOK {
			continue
		}
		var kb strings.Builder
		for i, v := range bodyVars {
			if i > 0 {
				kb.WriteByte('\x00')
			}
			kb.WriteString(st.env[v])
		}
		ek := kb.String()
		if ex, exists := rowByEnvKey[ek]; exists {
			ex.poly = ex.poly.Add(st.poly)
			rowByEnvKey[ek] = ex
		} else {
			rowByEnvKey[ek] = aggRow(st)
			rowKeys = append(rowKeys, ek)
		}
	}
	sort.Strings(rowKeys)

	type groupBucket struct {
		groupEnv map[string]string
		rows     []aggRow
	}
	buckets := make(map[string]*groupBucket)
	var groupOrder []string

	for _, rk := range rowKeys {
		row := rowByEnvKey[rk]
		var gkBuilder strings.Builder
		gEnv := make(map[string]string, len(ar.GroupBy)+1)
		for i, gv := range ar.GroupBy {
			if i > 0 {
				gkBuilder.WriteByte('\x00')
			}
			val := row.env[gv]
			gkBuilder.WriteString(val)
			gEnv[gv] = val
		}
		gk := gkBuilder.String()
		bkt, exists := buckets[gk]
		if !exists {
			bkt = &groupBucket{groupEnv: gEnv}
			buckets[gk] = bkt
			groupOrder = append(groupOrder, gk)
		}
		bkt.rows = append(bkt.rows, row)
	}

	for _, gk := range groupOrder {
		bkt := buckets[gk]
		if len(bkt.rows) == 0 {
			continue
		}
		var outVal string
		var outPoly ProvenancePoly

		switch ar.Agg.Op {
		case AggCount:
			outVal = strconv.Itoa(len(bkt.rows))
			outPoly = PolyOne()
			for _, r := range bkt.rows {
				outPoly = outPoly.Mul(r.poly)
			}
		case AggSum:
			allInt := true
			var intSum int64
			var floatSum float64
			outPoly = PolyOne()
			for _, r := range bkt.rows {
				raw := r.env[ar.Agg.TargetVar]
				if iv, err := strconv.ParseInt(raw, 10, 64); err == nil {
					intSum += iv
					floatSum += float64(iv)
				} else if fv, errF := strconv.ParseFloat(raw, 64); errF == nil {
					allInt = false
					floatSum += fv
				}
				outPoly = outPoly.Mul(r.poly)
			}
			if allInt {
				outVal = strconv.FormatInt(intSum, 10)
			} else {
				outVal = strconv.FormatFloat(floatSum, 'f', -1, 64)
			}
		case AggMin, AggMax:
			bestVal := bkt.rows[0].env[ar.Agg.TargetVar]
			for _, r := range bkt.rows[1:] {
				cand := r.env[ar.Agg.TargetVar]
				cmp := compareScalarValues(cand, bestVal)
				if (ar.Agg.Op == AggMin && cmp < 0) || (ar.Agg.Op == AggMax && cmp > 0) {
					bestVal = cand
				}
			}
			outVal = bestVal
			for _, r := range bkt.rows {
				if r.env[ar.Agg.TargetVar] == bestVal {
					outPoly = outPoly.Add(r.poly)
				}
			}
		}

		headEnv := make(map[string]string, len(bkt.groupEnv)+1)
		for k, v := range bkt.groupEnv {
			headEnv[k] = v
		}
		headEnv[ar.Agg.OutputVar] = outVal
		ha := substituteAtom(ar.Head, headEnv)
		hk := ha.Key()
		if _, exists := p.factSet[hk]; !exists {
			p.factSet[hk] = ha
			p.relByPred[ha.Predicate] = append(p.relByPred[ha.Predicate], ha)
		}
		p.polyByFact[hk] = p.polyByFact[hk].Add(pruneCyclicMonomials(outPoly, hk))
		stats.RuleDerivationsEmitted++
	}
}

// QueryAtom evaluates the StratifiedProgram if needed and returns all variable bindings matching goal.
func (p *StratifiedProgram) QueryAtom(goal Atom) ([]map[string]string, error) {
	if !p.evaluated {
		if _, err := p.EvaluateSemiNaive(); err != nil {
			return nil, err
		}
	}
	cands := p.relByPred[goal.Predicate]
	var bindings []map[string]string
	for _, cand := range cands {
		if env, ok := unifyAtomWithGround(goal, cand, nil); ok {
			bindings = append(bindings, env)
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		return fmt.Sprintf("%v", bindings[i]) < fmt.Sprintf("%v", bindings[j])
	})
	return bindings, nil
}

// Query parses queryStr (e.g. `reach("alice", Who)`) and delegates to QueryAtom.
func (p *StratifiedProgram) Query(queryStr string) ([]map[string]string, error) {
	q := strings.TrimSpace(queryStr)
	q = strings.TrimPrefix(q, "?-")
	q = strings.TrimSuffix(strings.TrimSpace(q), ".")
	goal, err := ParseAtom(q)
	if err != nil {
		return nil, err
	}
	return p.QueryAtom(goal)
}

// Stats returns the SemiNaiveStats from the most recent EvaluateSemiNaive run.
func (p *StratifiedProgram) Stats() SemiNaiveStats {
	return p.lastStats
}

// Facts returns a copy of all ground facts currently materialized for predicate.
func (p *StratifiedProgram) Facts(predicate string) []Atom {
	src := p.relByPred[predicate]
	out := make([]Atom, len(src))
	copy(out, src)
	return out
}

// ProvenancePolynomial returns the Green-Karvounarakis-Tannen N[X] polynomial for predicate(tuple...).
func (p *StratifiedProgram) ProvenancePolynomial(predicate string, tuple ...string) (ProvenancePoly, bool) {
	if !p.evaluated {
		if _, err := p.EvaluateSemiNaive(); err != nil {
			return PolyZero(), false
		}
	}
	terms := make([]Term, len(tuple))
	for i, c := range tuple {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	a := Atom{Predicate: predicate, Terms: terms}
	poly, ok := p.polyByFact[a.Key()]
	return poly, ok && !poly.IsZero()
}

// ExplainWhyProvenance returns the N[X] provenance polynomial and exact subset-minimal witness
// derivation sets of base EDB variables for predicate(tuple...).
func (p *StratifiedProgram) ExplainWhyProvenance(predicate string, tuple []string) WhyProvenanceExplanation {
	if !p.evaluated {
		_, _ = p.EvaluateSemiNaive()
	}
	terms := make([]Term, len(tuple))
	for i, c := range tuple {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	a := Atom{Predicate: predicate, Terms: terms}
	key := a.Key()
	poly, ok := p.polyByFact[key]
	if !ok || poly.IsZero() {
		return WhyProvenanceExplanation{
			Fact:             key,
			Found:            false,
			Polynomial:       PolyZero(),
			PolynomialString: "0",
		}
	}
	return WhyProvenanceExplanation{
		Fact:               key,
		Found:              true,
		Polynomial:         poly,
		PolynomialString:   poly.String(),
		AllWitnessSets:     poly.AllWitnessSets(),
		MinimalWitnessSets: poly.MinimalWitnessSets(),
	}
}

func computeAdornment(a Atom, boundVars map[string]bool) string {
	var sb strings.Builder
	sb.Grow(len(a.Terms))
	for _, t := range a.Terms {
		if !t.IsVariable || boundVars[t.Value] {
			sb.WriteByte('b')
		} else {
			sb.WriteByte('f')
		}
	}
	return sb.String()
}

func adornedPredName(pred, adorn string) string {
	if adorn == "" {
		return pred + "_0"
	}
	return pred + "_" + adorn
}

func magicPredName(pred, adorn string) string {
	return "magic_" + adornedPredName(pred, adorn)
}

func extractBoundTerms(terms []Term, adorn string) []Term {
	var out []Term
	for i, t := range terms {
		if i < len(adorn) && adorn[i] == 'b' {
			out = append(out, t)
		}
	}
	return out
}

// RewriteMagicSets transforms prog for queryGoal using Beeri-Ramakrishnan Sideways Information
// Passing (SIPS `bf`/`fb` adornment + `magic_p` demand predicates), pruning unreachable bottom-up
// intermediate derivations while preserving exact query answers on queryGoal.
func RewriteMagicSets(prog *StratifiedProgram, queryGoal Atom) (*StratifiedProgram, error) {
	if prog == nil {
		return nil, errors.New("datalog: nil StratifiedProgram")
	}
	if _, err := prog.ComputeStrata(); err != nil {
		return nil, err
	}

	out := NewStratifiedProgram()
	// Copy all tagged EDB facts preserving exact provenance variable tags.
	edbKeys := make([]string, 0, len(prog.edbFactSet))
	for k := range prog.edbFactSet {
		edbKeys = append(edbKeys, k)
	}
	sort.Strings(edbKeys)
	for _, k := range edbKeys {
		a := prog.edbFactSet[k]
		if err := out.addEDBAtom(prog.edbTags[k], a); err != nil {
			return nil, err
		}
	}
	out.nextTagSeq = prog.nextTagSeq

	idbPreds := make(map[string]bool)
	aggHeadPreds := make(map[string]bool)
	rulesByHead := make(map[string][]Rule)
	for _, r := range prog.rules {
		idbPreds[r.Head.Predicate] = true
		rulesByHead[r.Head.Predicate] = append(rulesByHead[r.Head.Predicate], r)
	}
	for _, ar := range prog.aggRules {
		aggHeadPreds[ar.Head.Predicate] = true
	}

	// Copy any aggregate rules and any IDB rules only needed behind negation/aggregates safely.
	goalAdorn := computeAdornment(queryGoal, nil)
	if !idbPreds[queryGoal.Predicate] || aggHeadPreds[queryGoal.Predicate] {
		// Pure EDB or aggregate top-level query: copy rules directly.
		for _, r := range prog.rules {
			_ = out.AddRule(r)
		}
		for _, ar := range prog.aggRules {
			_ = out.AddAggregateRule(ar)
		}
		out.MagicInfo = &MagicRewriteInfo{
			OriginalGoal:  queryGoal,
			AdornedGoal:   queryGoal,
			GoalAdornment: goalAdorn,
		}
		return out, nil
	}

	// Seed magic fact from bound constants of queryGoal!
	seedTerms := extractBoundTerms(queryGoal.Terms, goalAdorn)
	seedFact := Atom{
		Predicate: magicPredName(queryGoal.Predicate, goalAdorn),
		Terms:     seedTerms,
	}
	if err := out.addEDBAtom("$magic_seed", seedFact); err != nil {
		return nil, err
	}

	type predAdorn struct {
		pred  string
		adorn string
	}
	seenAdorn := map[predAdorn]bool{{pred: queryGoal.Predicate, adorn: goalAdorn}: true}
	queue := []predAdorn{{pred: queryGoal.Predicate, adorn: goalAdorn}}

	adornedPredSet := make(map[string]bool)
	magicPredSet := map[string]bool{seedFact.Predicate: true}
	unadornedFallbackPreds := make(map[string]bool)
	addedRuleKeys := make(map[string]bool)

	emitUniqueRule := func(r Rule) error {
		var sb strings.Builder
		sb.WriteString(r.Head.Key())
		sb.WriteString(" :- ")
		for i, b := range r.Body {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(b.Key())
		}
		rk := sb.String()
		if addedRuleKeys[rk] {
			return nil
		}
		addedRuleKeys[rk] = true
		return out.AddRule(r)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		pAdornedName := adornedPredName(cur.pred, cur.adorn)
		pMagicName := magicPredName(cur.pred, cur.adorn)
		adornedPredSet[pAdornedName] = true
		magicPredSet[pMagicName] = true

		for _, origRule := range rulesByHead[cur.pred] {
			if len(origRule.Head.Terms) != len(cur.adorn) {
				continue
			}

			// If head has a constant at a bound position or repeated bound variables, handle cleanly:
			// `magic_p_adorn(boundHeadTerms)` placed first binds all bound head variables and filters constants!
			boundVars := make(map[string]bool)
			for i, ht := range origRule.Head.Terms {
				if cur.adorn[i] == 'b' && ht.IsVariable {
					boundVars[ht.Value] = true
				}
			}

			var posLits, negLits []Atom
			for _, b := range origRule.Body {
				if b.Negated {
					negLits = append(negLits, b)
				} else {
					posLits = append(posLits, b)
				}
			}

			// Bound-aware 4-tier SIPS literal ordering so BOTH `bf` AND `fb` adornments pass bindings sideways!
			remaining := make([]Atom, len(posLits))
			copy(remaining, posLits)
			orderedAdornedPos := make([]Atom, 0, len(posLits))

			magicHeadAtom := Atom{
				Predicate: pMagicName,
				Terms:     extractBoundTerms(origRule.Head.Terms, cur.adorn),
			}

			for len(remaining) > 0 {
				bestIdx := 0
				bestTier := 5
				for idx, cand := range remaining {
					isIDB := idbPreds[cand.Predicate] && !aggHeadPreds[cand.Predicate]
					hasBound := false
					for _, t := range cand.Terms {
						if !t.IsVariable || boundVars[t.Value] {
							hasBound = true
							break
						}
					}
					var tier int
					switch {
					case !isIDB && hasBound:
						tier = 1 // Bound EDB lookup/filter
					case isIDB && hasBound:
						tier = 2 // Bound IDB sideways propagation (bf / fb)
					case !isIDB && !hasBound:
						tier = 3 // Unbound EDB scan
					default:
						tier = 4 // Unbound IDB
					}
					if tier < bestTier {
						bestTier = tier
						bestIdx = idx
					}
				}

				chosen := remaining[bestIdx]
				remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)

				if idbPreds[chosen.Predicate] && !aggHeadPreds[chosen.Predicate] {
					subAdorn := computeAdornment(chosen, boundVars)
					subPA := predAdorn{pred: chosen.Predicate, adorn: subAdorn}
					if !seenAdorn[subPA] {
						seenAdorn[subPA] = true
						queue = append(queue, subPA)
					}
					subMagicName := magicPredName(chosen.Predicate, subAdorn)
					magicPredSet[subMagicName] = true

					demandHead := Atom{
						Predicate: subMagicName,
						Terms:     extractBoundTerms(chosen.Terms, subAdorn),
					}
					demandBody := make([]Atom, 0, 1+len(orderedAdornedPos))
					demandBody = append(demandBody, magicHeadAtom)
					demandBody = append(demandBody, orderedAdornedPos...)

					// Skip trivial self-demand tautology `magic_p(X) :- magic_p(X)`.
					if !(len(demandBody) == 1 && demandHead.Key() == demandBody[0].Key()) {
						if err := emitUniqueRule(Rule{Head: demandHead, Body: demandBody}); err != nil {
							return nil, err
						}
					}

					adornedLit := Atom{
						Predicate: adornedPredName(chosen.Predicate, subAdorn),
						Terms:     chosen.Terms,
					}
					adornedPredSet[adornedLit.Predicate] = true
					orderedAdornedPos = append(orderedAdornedPos, adornedLit)
				} else {
					if aggHeadPreds[chosen.Predicate] {
						unadornedFallbackPreds[chosen.Predicate] = true
					}
					orderedAdornedPos = append(orderedAdornedPos, chosen)
				}

				for _, t := range chosen.Terms {
					if t.IsVariable {
						boundVars[t.Value] = true
					}
				}
			}

			// Preserve lower-stratum negated IDB predicates without introducing Ross negative magic cycles.
			for _, nl := range negLits {
				if idbPreds[nl.Predicate] || aggHeadPreds[nl.Predicate] {
					unadornedFallbackPreds[nl.Predicate] = true
				}
			}

			modHead := Atom{
				Predicate: pAdornedName,
				Terms:     origRule.Head.Terms,
			}
			modBody := make([]Atom, 0, 1+len(orderedAdornedPos)+len(negLits))
			modBody = append(modBody, magicHeadAtom)
			modBody = append(modBody, orderedAdornedPos...)
			modBody = append(modBody, negLits...)
			if err := emitUniqueRule(Rule{Head: modHead, Body: modBody}); err != nil {
				return nil, err
			}
		}
	}

	// Transitively include any lower-stratum rules required by negated IDB or aggregate predicates.
	if len(unadornedFallbackPreds) > 0 {
		work := make([]string, 0, len(unadornedFallbackPreds))
		for pr := range unadornedFallbackPreds {
			work = append(work, pr)
		}
		for len(work) > 0 {
			pr := work[len(work)-1]
			work = work[:len(work)-1]
			for _, r := range rulesByHead[pr] {
				if err := emitUniqueRule(r); err != nil {
					return nil, err
				}
				for _, b := range r.Body {
					if (idbPreds[b.Predicate] || aggHeadPreds[b.Predicate]) && !unadornedFallbackPreds[b.Predicate] {
						unadornedFallbackPreds[b.Predicate] = true
						work = append(work, b.Predicate)
					}
				}
			}
			for _, ar := range prog.aggRules {
				if ar.Head.Predicate == pr {
					_ = out.AddAggregateRule(ar)
					for _, b := range ar.Body {
						if (idbPreds[b.Predicate] || aggHeadPreds[b.Predicate]) && !unadornedFallbackPreds[b.Predicate] {
							unadornedFallbackPreds[b.Predicate] = true
							work = append(work, b.Predicate)
						}
					}
				}
			}
		}
	}

	// Emit goal projection rule matching queryGoal so callers can query EITHER `queryGoal` OR `AdornedGoal`!
	projTerms := make([]Term, len(queryGoal.Terms))
	for i, t := range queryGoal.Terms {
		if t.IsVariable {
			projTerms[i] = t
		} else {
			projTerms[i] = Term{Value: t.Value, IsVariable: false}
		}
	}
	adornedGoal := Atom{
		Predicate: adornedPredName(queryGoal.Predicate, goalAdorn),
		Terms:     projTerms,
	}
	if !unadornedFallbackPreds[queryGoal.Predicate] {
		origGoalCopy := Atom{
			Predicate: queryGoal.Predicate,
			Terms:     projTerms,
		}
		if err := emitUniqueRule(Rule{Head: origGoalCopy, Body: []Atom{adornedGoal}}); err != nil {
			return nil, err
		}
	}

	adornedList := make([]string, 0, len(adornedPredSet))
	for k := range adornedPredSet {
		adornedList = append(adornedList, k)
	}
	sort.Strings(adornedList)

	magicList := make([]string, 0, len(magicPredSet))
	for k := range magicPredSet {
		magicList = append(magicList, k)
	}
	sort.Strings(magicList)

	out.MagicInfo = &MagicRewriteInfo{
		OriginalGoal:      queryGoal,
		AdornedGoal:       adornedGoal,
		GoalAdornment:     goalAdorn,
		SeedFact:          seedFact,
		AdornedPredicates: adornedList,
		MagicPredicates:   magicList,
	}
	return out, nil
}
