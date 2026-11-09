// Package datalog provides a zero-dependency declarative Datalog deductive database
// with a Horn-clause parser, range-restriction safety checking, stratified negation,
// semi-naive bottom-up fixpoint evaluation, and derivation provenance tracking.
package datalog

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

var (
	// ErrSyntax is returned when a Datalog fact, rule, or query cannot be parsed.
	ErrSyntax = errors.New("datalog: syntax error")
	// ErrUnsafeRule is returned when a rule head or negated literal contains variables not bound by a positive body literal.
	ErrUnsafeRule = errors.New("datalog: unsafe rule (unbound variable in head or negated literal)")
	// ErrUnstratifiableNegation is returned when predicates have a recursion cycle through negation (`not`).
	ErrUnstratifiableNegation = errors.New("datalog: unstratifiable negation cycle detected")
)

// Term represents a logic variable (e.g. `X`, `?user`) or a ground constant (e.g. `"alice"`, `admin`).
type Term struct {
	Value      string `json:"value"`
	IsVariable bool   `json:"is_variable"`
}

// Atom represents a predicate application `pred(t1, t2, ...)` optionally preceded by `not`.
type Atom struct {
	Predicate string `json:"predicate"`
	Terms     []Term `json:"terms"`
	Negated   bool   `json:"negated,omitempty"`
}

// Key returns a canonical string representation of a ground Atom.
func (a Atom) Key() string {
	var b strings.Builder
	if a.Negated {
		b.WriteString("not ")
	}
	b.WriteString(a.Predicate)
	b.WriteByte('(')
	for i, t := range a.Terms {
		if i > 0 {
			b.WriteString(", ")
		}
		if t.IsVariable {
			b.WriteString(t.Value)
		} else {
			fmt.Fprintf(&b, "%q", t.Value)
		}
	}
	b.WriteByte(')')
	return b.String()
}

// Rule represents a Horn clause `Head :- Body[0], Body[1], ...`.
type Rule struct {
	Head Atom   `json:"head"`
	Body []Atom `json:"body"`
}

// ValidateSafety ensures every variable in the rule Head or in a Negated body atom
// is bound by at least one positive body atom.
func (r Rule) ValidateSafety() error {
	posVars := make(map[string]bool)
	for _, b := range r.Body {
		if !b.Negated {
			for _, t := range b.Terms {
				if t.IsVariable {
					posVars[t.Value] = true
				}
			}
		}
	}
	for _, t := range r.Head.Terms {
		if t.IsVariable && !posVars[t.Value] {
			return fmt.Errorf("%w: head variable %s in %s", ErrUnsafeRule, t.Value, r.Head.Predicate)
		}
	}
	for _, b := range r.Body {
		if b.Negated {
			for _, t := range b.Terms {
				if t.IsVariable && !posVars[t.Value] {
					return fmt.Errorf("%w: negated variable %s in not %s", ErrUnsafeRule, t.Value, b.Predicate)
				}
			}
		}
	}
	return nil
}

// Derivation records how a ground fact was derived (either "EDB" or the rule string + ground premises).
type Derivation struct {
	Fact     string   `json:"fact"`
	Source   string   `json:"source"`
	Premises []string `json:"premises,omitempty"`
}

// Engine stores Extensional Database (EDB) facts, Intensional Database (IDB) rules,
// and materializes derived facts via stratified semi-naive fixpoint evaluation.
type Engine struct {
	edb         map[string][]Atom            // predicate -> ground facts
	factSet     map[string]Atom              // canonical key -> ground Atom
	provenance  map[string]Derivation        // canonical key -> derivation
	rules       []Rule
}

// NewEngine creates a new Datalog deductive database engine.
func NewEngine() *Engine {
	return &Engine{
		edb:        make(map[string][]Atom),
		factSet:    make(map[string]Atom),
		provenance: make(map[string]Derivation),
	}
}

func isVarToken(tok string) bool {
	if strings.HasPrefix(tok, "?") && len(tok) > 1 {
		return true
	}
	for _, r := range tok {
		return unicode.IsUpper(r)
	}
	return false
}

func parseTerm(raw string) Term {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return Term{Value: s[1 : len(s)-1], IsVariable: false}
	}
	if isVarToken(s) {
		return Term{Value: s, IsVariable: true}
	}
	return Term{Value: s, IsVariable: false}
}

// ParseAtom parses a single Datalog literal such as `not revoked(X)` or `parent("alice", "bob")`.
func ParseAtom(raw string) (Atom, error) {
	s := strings.TrimSpace(raw)
	neg := false
	if strings.HasPrefix(s, "not ") || strings.HasPrefix(s, "not\t") {
		neg = true
		s = strings.TrimSpace(s[4:])
	}
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx <= 0 || closeIdx <= openIdx || closeIdx != len(s)-1 {
		return Atom{}, fmt.Errorf("%w: invalid atom %q", ErrSyntax, raw)
	}
	pred := strings.TrimSpace(s[:openIdx])
	argsStr := strings.TrimSpace(s[openIdx+1 : closeIdx])
	if argsStr == "" {
		return Atom{Predicate: pred, Negated: neg}, nil
	}

	args := splitTopLevelComma(argsStr)
	terms := make([]Term, 0, len(args))
	for _, a := range args {
		terms = append(terms, parseTerm(a))
	}
	return Atom{
		Predicate: pred,
		Terms:     terms,
		Negated:   neg,
	}, nil
}

func splitTopLevelComma(s string) []string {
	var out []string
	depth := 0
	inQuote := byte(0)
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuote != 0 {
			if ch == inQuote && (i == 0 || s[i-1] != '\\') {
				inQuote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			inQuote = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if start <= len(s) {
		tail := strings.TrimSpace(s[start:])
		if tail != "" {
			out = append(out, tail)
		}
	}
	return out
}

// AddFact inserts a ground Extensional Database (EDB) fact into the engine.
func (e *Engine) AddFact(predicate string, constants ...string) error {
	terms := make([]Term, len(constants))
	for i, c := range constants {
		terms[i] = Term{Value: c, IsVariable: false}
	}
	atom := Atom{Predicate: predicate, Terms: terms}
	return e.addGroundAtom(atom, Derivation{
		Fact:   atom.Key(),
		Source: "EDB",
	})
}

func (e *Engine) addGroundAtom(a Atom, deriv Derivation) error {
	for _, t := range a.Terms {
		if t.IsVariable {
			return fmt.Errorf("%w: EDB fact cannot contain variable %s", ErrSyntax, t.Value)
		}
	}
	key := a.Key()
	if _, exists := e.factSet[key]; exists {
		return nil
	}
	e.factSet[key] = a
	e.edb[a.Predicate] = append(e.edb[a.Predicate], a)
	e.provenance[key] = deriv
	return nil
}

// AddRule validates range-restriction safety and adds a Horn rule to the engine.
func (e *Engine) AddRule(r Rule) error {
	if err := r.ValidateSafety(); err != nil {
		return err
	}
	e.rules = append(e.rules, r)
	return nil
}

// LoadProgram parses a multi-statement Datalog program (terminated by `.`) and adds
// all EDB facts and IDB rules to the engine.
func (e *Engine) LoadProgram(src string) error {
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
			head, err := ParseAtom(headStr)
			if err != nil {
				return err
			}
			bodyParts := splitTopLevelComma(bodyStr)
			body := make([]Atom, 0, len(bodyParts))
			for _, bp := range bodyParts {
				ba, err := ParseAtom(bp)
				if err != nil {
					return err
				}
				body = append(body, ba)
			}
			if err := e.AddRule(Rule{Head: head, Body: body}); err != nil {
				return err
			}
		} else {
			fact, err := ParseAtom(stmt)
			if err != nil {
				return err
			}
			if err := e.addGroundAtom(fact, Derivation{Fact: fact.Key(), Source: "EDB"}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ComputeStrata partitions rules into stratified layers such that negated body predicates
// are strictly evaluated in lower strata. Returns ErrUnstratifiableNegation if a negative cycle exists.
func (e *Engine) ComputeStrata() ([][]Rule, error) {
	if len(e.rules) == 0 {
		return nil, nil
	}
	preds := make(map[string]int)
	for _, r := range e.rules {
		preds[r.Head.Predicate] = 0
		for _, b := range r.Body {
			preds[b.Predicate] = 0
		}
	}
	maxStratum := len(preds) + 1
	changed := true
	for changed {
		changed = false
		for _, r := range e.rules {
			h := r.Head.Predicate
			for _, b := range r.Body {
				req := preds[b.Predicate]
				if b.Negated {
					req++
				}
				if req > preds[h] {
					preds[h] = req
					changed = true
					if preds[h] > maxStratum {
						return nil, ErrUnstratifiableNegation
					}
				}
			}
		}
	}

	highest := 0
	for _, s := range preds {
		if s > highest {
			highest = s
		}
	}
	strata := make([][]Rule, highest+1)
	for _, r := range e.rules {
		s := preds[r.Head.Predicate]
		strata[s] = append(strata[s], r)
	}
	return strata, nil
}

// Evaluate runs stratified semi-naive bottom-up fixpoint evaluation across all strata
// and returns the total number of ground facts (EDB + derived IDB).
func (e *Engine) Evaluate() (int, error) {
	strata, err := e.ComputeStrata()
	if err != nil {
		return 0, err
	}

	for _, rulesInStratum := range strata {
		if len(rulesInStratum) == 0 {
			continue
		}
		// Semi-naive loop: track deltaFacts from the previous iteration so recursive rules
		// only need to consider bindings that touch at least one newly derived fact.
		deltaByPred := make(map[string][]Atom)
		for pred, facts := range e.edb {
			cp := make([]Atom, len(facts))
			copy(cp, facts)
			deltaByPred[pred] = cp
		}

		for {
			nextDelta := make(map[string][]Atom)
			addedInRound := 0

			for _, rule := range rulesInStratum {
				derived := e.evalRuleSemiNaive(rule, deltaByPred)
				for _, d := range derived {
					key := d.fact.Key()
					if _, exists := e.factSet[key]; !exists {
						e.factSet[key] = d.fact
						e.edb[d.fact.Predicate] = append(e.edb[d.fact.Predicate], d.fact)
						e.provenance[key] = d.deriv
						nextDelta[d.fact.Predicate] = append(nextDelta[d.fact.Predicate], d.fact)
						addedInRound++
					}
				}
			}
			if addedInRound == 0 {
				break
			}
			deltaByPred = nextDelta
		}
	}
	return len(e.factSet), nil
}

type derivedFact struct {
	fact  Atom
	deriv Derivation
}

func unifyAtomWithGround(pattern Atom, ground Atom, env map[string]string) (map[string]string, bool) {
	if pattern.Predicate != ground.Predicate || len(pattern.Terms) != len(ground.Terms) {
		return nil, false
	}
	next := make(map[string]string, len(env)+len(pattern.Terms))
	for k, v := range env {
		next[k] = v
	}
	for i, pt := range pattern.Terms {
		gt := ground.Terms[i].Value
		if pt.IsVariable {
			if bound, ok := next[pt.Value]; ok {
				if bound != gt {
					return nil, false
				}
			} else {
				next[pt.Value] = gt
			}
		} else if pt.Value != gt {
			return nil, false
		}
	}
	return next, true
}

func substituteAtom(a Atom, env map[string]string) Atom {
	terms := make([]Term, len(a.Terms))
	for i, t := range a.Terms {
		if t.IsVariable {
			terms[i] = Term{Value: env[t.Value], IsVariable: false}
		} else {
			terms[i] = t
		}
	}
	return Atom{Predicate: a.Predicate, Terms: terms, Negated: false}
}

func (e *Engine) evalRuleSemiNaive(rule Rule, deltaByPred map[string][]Atom) []derivedFact {
	var posIndices []int
	var negAtoms []Atom
	for i, b := range rule.Body {
		if b.Negated {
			negAtoms = append(negAtoms, b)
		} else {
			posIndices = append(posIndices, i)
		}
	}

	var results []derivedFact
	// For each positive literal position pPos, require that literal to match deltaByPred
	// while all other positive literals match the full e.edb relation.
	for _, deltaPosIdx := range posIndices {
		deltaPred := rule.Body[deltaPosIdx].Predicate
		if len(deltaByPred[deltaPred]) == 0 {
			continue
		}

		type stepState struct {
			env      map[string]string
			premises []string
		}
		states := []stepState{{env: make(map[string]string), premises: nil}}

		for _, bodyIdx := range posIndices {
			pat := rule.Body[bodyIdx]
			var candidates []Atom
			if bodyIdx == deltaPosIdx {
				candidates = deltaByPred[pat.Predicate]
			} else {
				candidates = e.edb[pat.Predicate]
			}
			var nextStates []stepState
			for _, st := range states {
				for _, cand := range candidates {
					if nextEnv, ok := unifyAtomWithGround(pat, cand, st.env); ok {
						nextPrem := make([]string, len(st.premises)+1)
						copy(nextPrem, st.premises)
						nextPrem[len(st.premises)] = cand.Key()
						nextStates = append(nextStates, stepState{
							env:      nextEnv,
							premises: nextPrem,
						})
					}
				}
			}
			states = nextStates
			if len(states) == 0 {
				break
			}
		}

		// Filter by negated body literals (all variables in negAtoms are already bound)
		for _, st := range states {
			negatedHolds := true
			for _, negPat := range negAtoms {
				groundNeg := substituteAtom(negPat, st.env)
				if _, exists := e.factSet[groundNeg.Key()]; exists {
					negatedHolds = false
					break
				}
			}
			if !negatedHolds {
				continue
			}
			headGround := substituteAtom(rule.Head, st.env)
			results = append(results, derivedFact{
				fact: headGround,
				deriv: Derivation{
					Fact:     headGround.Key(),
					Source:   rule.Head.Predicate,
					Premises: st.premises,
				},
			})
		}
	}
	return results
}

// Query evaluates all strata to fixpoint and returns all variable bindings (or a single empty
// map for ground boolean queries) matching queryStr (e.g. `ancestor("alice", Who)`).
func (e *Engine) Query(queryStr string) ([]map[string]string, error) {
	q := strings.TrimSpace(queryStr)
	q = strings.TrimPrefix(q, "?-")
	q = strings.TrimSuffix(strings.TrimSpace(q), ".")
	pat, err := ParseAtom(q)
	if err != nil {
		return nil, err
	}
	if _, err := e.Evaluate(); err != nil {
		return nil, err
	}

	candidates := e.edb[pat.Predicate]
	var bindings []map[string]string
	for _, cand := range candidates {
		if env, ok := unifyAtomWithGround(pat, cand, nil); ok {
			bindings = append(bindings, env)
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		return fmt.Sprintf("%v", bindings[i]) < fmt.Sprintf("%v", bindings[j])
	})
	return bindings, nil
}

// Explain returns the derivation provenance record for a ground fact string.
func (e *Engine) Explain(groundFactStr string) (Derivation, bool) {
	a, err := ParseAtom(strings.TrimSuffix(strings.TrimSpace(groundFactStr), "."))
	if err != nil {
		return Derivation{}, false
	}
	d, ok := e.provenance[a.Key()]
	return d, ok
}
