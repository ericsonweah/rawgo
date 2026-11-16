package policy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Version is the semantic version of primitives/policy.
const Version = "v0.2.0"

var (
	// ErrParsePolicy indicates a syntax error in a Datalog/Rego policy program.
	ErrParsePolicy = errors.New("policy: parse error")
	// ErrUnstratifiableNegation indicates a negative cycle across negated predicates.
	ErrUnstratifiableNegation = errors.New("policy: unstratifiable negation cycle detected")
	// ErrInvalidBundleSignature indicates a policy bundle failed HMAC-SHA256 verification.
	ErrInvalidBundleSignature = errors.New("policy: invalid bundle cryptographic signature")
)

// Term represents either a logic variable (e.g. `Subj`, `?user`) or a constant string/number.
type Term struct {
	Value      string `json:"value"`
	IsVariable bool   `json:"is_variable"`
}

// Atom represents a predicate application `Predicate(Args...)` or built-in comparison `Left Op Right`.
type Atom struct {
	Predicate    string `json:"predicate"`
	Args         []Term `json:"args"`
	Negated      bool   `json:"negated,omitempty"`
	IsComparison bool   `json:"is_comparison,omitempty"`
	Op           string `json:"op,omitempty"` // "==", "!=", ">", ">=", "<", "<=", "contains", "startswith"
}

func (a Atom) Format() string {
	if a.IsComparison && len(a.Args) == 2 {
		return fmt.Sprintf("%s %s %s", formatTerm(a.Args[0]), a.Op, formatTerm(a.Args[1]))
	}
	parts := make([]string, len(a.Args))
	for i, t := range a.Args {
		parts[i] = formatTerm(t)
	}
	prefix := ""
	if a.Negated {
		prefix = "not "
	}
	return fmt.Sprintf("%s%s(%s)", prefix, a.Predicate, strings.Join(parts, ", "))
}

func formatTerm(t Term) string {
	if t.IsVariable {
		return t.Value
	}
	if _, err := strconv.ParseFloat(t.Value, 64); err == nil {
		return t.Value
	}
	return fmt.Sprintf("%q", t.Value)
}

// Rule represents a Horn clause `Head :- Body[0], Body[1], ...`.
type Rule struct {
	Head    Atom   `json:"head"`
	Body    []Atom `json:"body"`
	Stratum int    `json:"stratum"`
	RawText string `json:"raw_text"`
}

// Fact represents a ground predicate tuple `Predicate(Values...)`.
type Fact struct {
	Predicate string   `json:"predicate"`
	Values    []string `json:"values"`
}

func (f Fact) Key() string {
	return f.Predicate + "(" + strings.Join(f.Values, "\x1f") + ")"
}

func (f Fact) String() string {
	quoted := make([]string, len(f.Values))
	for i, v := range f.Values {
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			quoted[i] = v
		} else {
			quoted[i] = fmt.Sprintf("%q", v)
		}
	}
	return fmt.Sprintf("%s(%s)", f.Predicate, strings.Join(quoted, ", "))
}

// ProofNode represents a node in the derivation explanation tree for a derived fact.
type ProofNode struct {
	Fact          string            `json:"fact"`
	Rule          string            `json:"rule,omitempty"`
	Substitutions map[string]string `json:"substitutions,omitempty"`
	Children      []ProofNode       `json:"children,omitempty"`
}

// DecisionRequest supplies contextual input facts and a query for policy admission evaluation.
type DecisionRequest struct {
	Subject     string            `json:"subject"`
	Action      string            `json:"action"`
	Resource    string            `json:"resource"`
	TenantID    string            `json:"tenant_id,omitempty"`
	Attributes  map[string]any    `json:"attributes,omitempty"`
	ExtraFacts  []Fact            `json:"extra_facts,omitempty"`
}

// DecisionResult reports the outcome of a policy evaluation along with its derivation explanation tree.
type DecisionResult struct {
	Allowed       bool        `json:"allowed"`
	Denied        bool        `json:"denied"`
	DenyReasons   []string    `json:"deny_reasons,omitempty"`
	MatchedRules  []string    `json:"matched_rules,omitempty"`
	Explanations  []ProofNode `json:"explanations,omitempty"`
	DerivedCount  int         `json:"derived_count"`
	EvaluatedAt   time.Time   `json:"evaluated_at"`
}

// Bundle represents a versioned, cryptographically signed Policy-as-Code bundle.
type Bundle struct {
	ID          string            `json:"id"`
	Version     string            `json:"version"`
	Source      string            `json:"source"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	SignedAt    time.Time         `json:"signed_at"`
	Signature   string            `json:"signature"`
}

// SignBundle computes and attaches an HMAC-SHA256 signature over the bundle's ID, Version, and Source.
func SignBundle(b Bundle, secret []byte) Bundle {
	if b.SignedAt.IsZero() {
		b.SignedAt = time.Now().UTC()
	}
	b.Signature = computeBundleMAC(b, secret)
	return b
}

// VerifyBundle verifies a Bundle's HMAC-SHA256 signature in constant time.
func VerifyBundle(b Bundle, secret []byte) bool {
	expected := computeBundleMAC(b, secret)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(b.Signature)))
}

func computeBundleMAC(b Bundle, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(b.ID))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(b.Version))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(b.Source))
	return hex.EncodeToString(mac.Sum(nil))
}

// Program holds a parsed and stratified set of facts and rules.
type Program struct {
	Facts []Fact `json:"facts"`
	Rules []Rule `json:"rules"`
}

// ParseProgram parses a Datalog / Rego-style policy source string into a stratified Program.
func ParseProgram(src string) (*Program, error) {
	prog := &Program{}
	clauses := splitStatements(src)
	for _, rawClause := range clauses {
		clause := strings.TrimSpace(rawClause)
		if clause == "" {
			continue
		}
		clause = strings.TrimSuffix(clause, ".")
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}

		// Support both Datalog `head :- body` and Rego-style `head if { body }`
		var headStr, bodyStr string
		if idx := strings.Index(clause, ":-"); idx >= 0 {
			headStr = strings.TrimSpace(clause[:idx])
			bodyStr = strings.TrimSpace(clause[idx+2:])
		} else if idx := strings.Index(clause, " if {"); idx >= 0 && strings.HasSuffix(clause, "}") {
			headStr = strings.TrimSpace(clause[:idx])
			bodyStr = strings.TrimSpace(clause[idx+5 : len(clause)-1])
		} else {
			headStr = clause
		}

		headAtom, err := parseAtom(headStr)
		if err != nil {
			return nil, fmt.Errorf("%w in head %q: %v", ErrParsePolicy, headStr, err)
		}
		if headAtom.Negated || headAtom.IsComparison {
			return nil, fmt.Errorf("%w: rule head cannot be negated or a comparison: %q", ErrParsePolicy, headStr)
		}

		if bodyStr == "" {
			// Ground fact check
			vals := make([]string, len(headAtom.Args))
			isGround := true
			for i, a := range headAtom.Args {
				if a.IsVariable {
					isGround = false
					break
				}
				vals[i] = a.Value
			}
			if isGround {
				prog.Facts = append(prog.Facts, Fact{
					Predicate: headAtom.Predicate,
					Values:    vals,
				})
			} else {
				prog.Rules = append(prog.Rules, Rule{
					Head:    headAtom,
					RawText: rawClause,
				})
			}
			continue
		}

		bodyParts := splitTopLevelCommas(bodyStr)
		bodyAtoms := make([]Atom, 0, len(bodyParts))
		for _, bp := range bodyParts {
			bp = strings.TrimSpace(bp)
			if bp == "" {
				continue
			}
			ba, err := parseAtom(bp)
			if err != nil {
				return nil, fmt.Errorf("%w in body literal %q: %v", ErrParsePolicy, bp, err)
			}
			bodyAtoms = append(bodyAtoms, ba)
		}
		prog.Rules = append(prog.Rules, Rule{
			Head:    headAtom,
			Body:    bodyAtoms,
			RawText: strings.TrimSpace(rawClause),
		})
	}

	if err := stratifyRules(prog.Rules); err != nil {
		return nil, err
	}
	return prog, nil
}

func splitStatements(src string) []string {
	var cleanLines []string
	for _, line := range strings.Split(src, "\n") {
		inQuotes := false
		cutoff := len(line)
		for i := 0; i < len(line); i++ {
			if line[i] == '"' && (i == 0 || line[i-1] != '\\') {
				inQuotes = !inQuotes
			}
			if !inQuotes && (line[i] == '#' || (i+1 < len(line) && line[i] == '/' && line[i+1] == '/')) {
				cutoff = i
				break
			}
		}
		cleanLines = append(cleanLines, line[:cutoff])
	}
	joined := strings.Join(cleanLines, "\n")

	var out []string
	var cur strings.Builder
	inQuotes := false
	parenDepth := 0
	braceDepth := 0
	for i := 0; i < len(joined); i++ {
		ch := joined[i]
		if ch == '"' && (i == 0 || joined[i-1] != '\\') {
			inQuotes = !inQuotes
		}
		if !inQuotes {
			switch ch {
			case '(':
				parenDepth++
			case ')':
				if parenDepth > 0 {
					parenDepth--
				}
			case '{':
				braceDepth++
				cur.WriteByte(ch)
				continue
			case '}':
				if braceDepth > 0 {
					braceDepth--
				}
				cur.WriteByte(ch)
				if braceDepth == 0 && parenDepth == 0 {
					out = append(out, cur.String())
					cur.Reset()
				}
				continue
			case '.':
				// Dot outside parens/quotes/numbers terminates a Datalog statement
				prevIsDigit := i > 0 && unicode.IsDigit(rune(joined[i-1]))
				nextIsDigit := i+1 < len(joined) && unicode.IsDigit(rune(joined[i+1]))
				if parenDepth == 0 && braceDepth == 0 && !(prevIsDigit && nextIsDigit) {
					cur.WriteByte(ch)
					out = append(out, cur.String())
					cur.Reset()
					continue
				}
			}
		}
		cur.WriteByte(ch)
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}

func splitTopLevelCommas(s string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' && (i == 0 || s[i-1] != '\\') {
			inQuotes = !inQuotes
		}
		if !inQuotes {
			switch ch {
			case '(', '[':
				depth++
			case ')', ']':
				if depth > 0 {
					depth--
				}
			case ',', ';':
				if depth == 0 {
					out = append(out, cur.String())
					cur.Reset()
					continue
				}
			}
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseAtom(raw string) (Atom, error) {
	s := strings.TrimSpace(raw)
	negated := false
	if strings.HasPrefix(s, "not ") {
		negated = true
		s = strings.TrimSpace(strings.TrimPrefix(s, "not "))
	} else if strings.HasPrefix(s, "!") {
		negated = true
		s = strings.TrimSpace(strings.TrimPrefix(s, "!"))
	}

	// Support Rego-style `deny[Msg]` or `allow` bare atoms
	if brkIdx := strings.IndexByte(s, '['); brkIdx > 0 && strings.HasSuffix(s, "]") && !strings.Contains(s, "(") {
		pred := strings.TrimSpace(s[:brkIdx])
		argStr := strings.TrimSpace(s[brkIdx+1 : len(s)-1])
		return Atom{
			Predicate: pred,
			Args:      []Term{parseTerm(argStr)},
			Negated:   negated,
		}, nil
	}

	// Check infix comparisons (`==`, `!=`, `>=`, `<=`, `>`, `<`, `contains`, `startswith`)
	if !strings.Contains(s, "(") {
		for _, op := range []string{"==", "!=", ">=", "<=", ">", "<", " contains ", " startswith "} {
			if idx := strings.Index(s, op); idx > 0 {
				left := parseTerm(strings.TrimSpace(s[:idx]))
				right := parseTerm(strings.TrimSpace(s[idx+len(op):]))
				return Atom{
					Predicate:    strings.TrimSpace(op),
					Args:         []Term{left, right},
					Negated:      negated,
					IsComparison: true,
					Op:           strings.TrimSpace(op),
				}, nil
			}
		}
		// Zero-arity predicate like `allow`
		return Atom{
			Predicate: s,
			Negated:   negated,
		}, nil
	}

	openIdx := strings.IndexByte(s, '(')
	if openIdx <= 0 || !strings.HasSuffix(s, ")") {
		return Atom{}, fmt.Errorf("invalid atom %q", raw)
	}
	pred := strings.TrimSpace(s[:openIdx])
	argsRaw := splitTopLevelCommas(s[openIdx+1 : len(s)-1])
	args := make([]Term, 0, len(argsRaw))
	for _, ar := range argsRaw {
		ar = strings.TrimSpace(ar)
		if ar == "" {
			continue
		}
		args = append(args, parseTerm(ar))
	}
	return Atom{
		Predicate: pred,
		Args:      args,
		Negated:   negated,
	}, nil
}

func parseTerm(s string) Term {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return Term{Value: s[1 : len(s)-1], IsVariable: false}
	}
	if strings.HasPrefix(s, "?") {
		return Term{Value: s, IsVariable: true}
	}
	if s == "true" || s == "false" {
		return Term{Value: s, IsVariable: false}
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return Term{Value: s, IsVariable: false}
	}
	// Datalog convention: identifiers starting with an uppercase letter or `_` are variables
	if len(s) > 0 && (unicode.IsUpper(rune(s[0])) || s[0] == '_') {
		return Term{Value: s, IsVariable: true}
	}
	return Term{Value: s, IsVariable: false}
}

// stratifyRules assigns each rule a stratum >= 0 such that negated body predicates come strictly from lower strata.
func stratifyRules(rules []Rule) error {
	if len(rules) == 0 {
		return nil
	}
	strata := make(map[string]int)
	for _, r := range rules {
		strata[r.Head.Predicate] = 0
	}
	maxStratum := len(rules) + 1
	changed := true
	for changed {
		changed = false
		for _, r := range rules {
			headPred := r.Head.Predicate
			for _, b := range r.Body {
				if b.IsComparison {
					continue
				}
				bodyStratum := strata[b.Predicate]
				req := bodyStratum
				if b.Negated {
					req = bodyStratum + 1
				}
				if req > strata[headPred] {
					strata[headPred] = req
					changed = true
					if strata[headPred] > maxStratum {
						return ErrUnstratifiableNegation
					}
				}
			}
		}
	}
	for i := range rules {
		rules[i].Stratum = strata[rules[i].Head.Predicate]
	}
	return nil
}

// Engine evaluates Datalog/Rego policy programs, manages signed policy bundles, and generates explanation trees.
type Engine struct {
	mu      sync.RWMutex
	prog    *Program
	bundles map[string]Bundle
}

// NewEngine creates a new policy evaluation Engine.
func NewEngine() *Engine {
	return &Engine{
		prog:    &Program{},
		bundles: make(map[string]Bundle),
	}
}

// LoadPolicy parses and loads a Datalog/Rego policy program into the Engine.
func (e *Engine) LoadPolicy(src string) error {
	prog, err := ParseProgram(src)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prog = prog
	return nil
}

// VerifyAndLoadBundle verifies a signed policy Bundle with secret and loads its program into the Engine.
func (e *Engine) VerifyAndLoadBundle(b Bundle, secret []byte) error {
	if !VerifyBundle(b, secret) {
		return ErrInvalidBundleSignature
	}
	prog, err := ParseProgram(b.Source)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prog = prog
	if b.ID != "" {
		e.bundles[b.ID] = b
	}
	return nil
}

// AddFact adds a base fact to the policy Engine.
func (e *Engine) AddFact(predicate string, values ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prog.Facts = append(e.prog.Facts, Fact{
		Predicate: predicate,
		Values:    values,
	})
}

// Query evaluates the stratified Datalog program with extraFacts and returns all derived facts for predicate
// along with their proof trees.
func (e *Engine) Query(predicate string, extraFacts ...Fact) ([]Fact, map[string]ProofNode, error) {
	e.mu.RLock()
	baseFacts := append([]Fact(nil), e.prog.Facts...)
	rules := append([]Rule(nil), e.prog.Rules...)
	e.mu.RUnlock()

	allFacts, proofs := evaluateFixpoint(append(baseFacts, extraFacts...), rules)
	var matched []Fact
	for _, f := range allFacts {
		if predicate == "" || f.Predicate == predicate {
			matched = append(matched, f)
		}
	}
	return matched, proofs, nil
}

// Evaluate evaluates a DecisionRequest against the active policy program and returns a DecisionResult with explanations.
func (e *Engine) Evaluate(req DecisionRequest) (DecisionResult, error) {
	var extra []Fact
	if req.Subject != "" {
		extra = append(extra, Fact{Predicate: "input_subject", Values: []string{req.Subject}})
	}
	if req.Action != "" {
		extra = append(extra, Fact{Predicate: "input_action", Values: []string{req.Action}})
	}
	if req.Resource != "" {
		extra = append(extra, Fact{Predicate: "input_resource", Values: []string{req.Resource}})
	}
	if req.TenantID != "" {
		extra = append(extra, Fact{Predicate: "input_tenant", Values: []string{req.TenantID}})
	}
	if req.Subject != "" && req.Action != "" && req.Resource != "" {
		extra = append(extra, Fact{Predicate: "request", Values: []string{req.Subject, req.Action, req.Resource}})
	}
	for k, v := range req.Attributes {
		extra = append(extra, Fact{Predicate: "attr", Values: []string{k, fmt.Sprint(v)}})
		if req.Subject != "" {
			extra = append(extra, Fact{Predicate: "subject_attr", Values: []string{req.Subject, k, fmt.Sprint(v)}})
		}
		if req.Resource != "" {
			extra = append(extra, Fact{Predicate: "resource_attr", Values: []string{req.Resource, k, fmt.Sprint(v)}})
		}
	}
	extra = append(extra, req.ExtraFacts...)

	derived, proofs, err := e.Query("", extra...)
	if err != nil {
		return DecisionResult{}, err
	}

	res := DecisionResult{
		DerivedCount: len(derived),
		EvaluatedAt:  time.Now().UTC(),
	}
	seenRules := make(map[string]bool)

	for _, f := range derived {
		switch f.Predicate {
		case "allow":
			if len(f.Values) == 0 ||
				(len(f.Values) == 3 && f.Values[0] == req.Subject && f.Values[1] == req.Action && f.Values[2] == req.Resource) {
				res.Allowed = true
				if pr, ok := proofs[f.Key()]; ok {
					res.Explanations = append(res.Explanations, pr)
					if pr.Rule != "" && !seenRules[pr.Rule] {
						seenRules[pr.Rule] = true
						res.MatchedRules = append(res.MatchedRules, pr.Rule)
					}
				}
			}
		case "deny":
			if len(f.Values) == 0 {
				res.Denied = true
				res.DenyReasons = append(res.DenyReasons, "explicit deny")
			} else if len(f.Values) == 1 {
				res.Denied = true
				res.DenyReasons = append(res.DenyReasons, f.Values[0])
			} else if len(f.Values) >= 3 && f.Values[0] == req.Subject && f.Values[1] == req.Action && f.Values[2] == req.Resource {
				res.Denied = true
				reason := "policy deny"
				if len(f.Values) >= 4 {
					reason = f.Values[3]
				}
				res.DenyReasons = append(res.DenyReasons, reason)
			}
			if pr, ok := proofs[f.Key()]; ok {
				res.Explanations = append(res.Explanations, pr)
				if pr.Rule != "" && !seenRules[pr.Rule] {
					seenRules[pr.Rule] = true
					res.MatchedRules = append(res.MatchedRules, pr.Rule)
				}
			}
		}
	}
	// Explicit deny overrides allow
	if res.Denied {
		res.Allowed = false
	}
	return res, nil
}

func evaluateFixpoint(baseFacts []Fact, rules []Rule) ([]Fact, map[string]ProofNode) {
	factMap := make(map[string]Fact, len(baseFacts))
	proofs := make(map[string]ProofNode, len(baseFacts))

	for _, f := range baseFacts {
		k := f.Key()
		factMap[k] = f
		proofs[k] = ProofNode{
			Fact: f.String(),
			Rule: "base_fact",
		}
	}

	maxStratum := 0
	for _, r := range rules {
		if r.Stratum > maxStratum {
			maxStratum = r.Stratum
		}
	}

	for s := 0; s <= maxStratum; s++ {
		var stratumRules []Rule
		for _, r := range rules {
			if r.Stratum == s {
				stratumRules = append(stratumRules, r)
			}
		}
		if len(stratumRules) == 0 {
			continue
		}

		changed := true
		for changed {
			changed = false
			currentFacts := make([]Fact, 0, len(factMap))
			for _, f := range factMap {
				currentFacts = append(currentFacts, f)
			}
			for _, rule := range stratumRules {
				bindingsList := matchRuleBody(rule.Body, 0, map[string]string{}, currentFacts, factMap)
				for _, bnd := range bindingsList {
					headFact, ok := instantiateAtom(rule.Head, bnd)
					if !ok {
						continue
					}
					fk := headFact.Key()
					if _, exists := factMap[fk]; !exists {
						factMap[fk] = headFact
						var childProofs []ProofNode
						for _, bodyAtom := range rule.Body {
							if bodyAtom.IsComparison {
								continue
							}
							if bodyAtom.Negated {
								inst, ok := instantiateAtom(bodyAtom, bnd)
								if ok {
									childProofs = append(childProofs, ProofNode{
										Fact: "not " + inst.String(),
										Rule: "negation_as_failure",
									})
								}
								continue
							}
							if inst, ok := instantiateAtom(bodyAtom, bnd); ok {
								if cp, hasProof := proofs[inst.Key()]; hasProof {
									childProofs = append(childProofs, cp)
								}
							}
						}
						subCopy := make(map[string]string, len(bnd))
						for k, v := range bnd {
							subCopy[k] = v
						}
						proofs[fk] = ProofNode{
							Fact:          headFact.String(),
							Rule:          rule.RawText,
							Substitutions: subCopy,
							Children:      childProofs,
						}
						changed = true
					}
				}
			}
		}
	}

	out := make([]Fact, 0, len(factMap))
	for _, f := range factMap {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key() < out[j].Key()
	})
	return out, proofs
}

func matchRuleBody(body []Atom, idx int, env map[string]string, facts []Fact, factMap map[string]Fact) []map[string]string {
	if idx >= len(body) {
		cp := make(map[string]string, len(env))
		for k, v := range env {
			cp[k] = v
		}
		return []map[string]string{cp}
	}

	lit := body[idx]
	if lit.IsComparison {
		if evalComparison(lit, env) {
			return matchRuleBody(body, idx+1, env, facts, factMap)
		}
		return nil
	}

	if lit.Negated {
		// Stratified negation: check if any fact in factMap unifies with the positive atom
		for _, f := range facts {
			if f.Predicate != lit.Predicate || len(f.Values) != len(lit.Args) {
				continue
			}
			if _, ok := unifyAtomWithFact(lit, f, env); ok {
				return nil // Negated literal holds -> fail branch
			}
		}
		return matchRuleBody(body, idx+1, env, facts, factMap)
	}

	var results []map[string]string
	for _, f := range facts {
		if f.Predicate != lit.Predicate || len(f.Values) != len(lit.Args) {
			continue
		}
		if nextEnv, ok := unifyAtomWithFact(lit, f, env); ok {
			results = append(results, matchRuleBody(body, idx+1, nextEnv, facts, factMap)...)
		}
	}
	return results
}

func unifyAtomWithFact(a Atom, f Fact, env map[string]string) (map[string]string, bool) {
	if a.Predicate != f.Predicate || len(a.Args) != len(f.Values) {
		return nil, false
	}
	next := make(map[string]string, len(env)+len(a.Args))
	for k, v := range env {
		next[k] = v
	}
	for i, arg := range a.Args {
		val := f.Values[i]
		if arg.IsVariable {
			if arg.Value == "_" {
				continue
			}
			if bound, exists := next[arg.Value]; exists {
				if bound != val {
					return nil, false
				}
			} else {
				next[arg.Value] = val
			}
		} else if arg.Value != val {
			return nil, false
		}
	}
	return next, true
}

func instantiateAtom(a Atom, env map[string]string) (Fact, bool) {
	vals := make([]string, len(a.Args))
	for i, arg := range a.Args {
		if arg.IsVariable {
			v, ok := env[arg.Value]
			if !ok {
				return Fact{}, false
			}
			vals[i] = v
		} else {
			vals[i] = arg.Value
		}
	}
	return Fact{
		Predicate: a.Predicate,
		Values:    vals,
	}, true
}

func evalComparison(a Atom, env map[string]string) bool {
	if len(a.Args) != 2 {
		return false
	}
	resolve := func(t Term) (string, bool) {
		if !t.IsVariable {
			return t.Value, true
		}
		v, ok := env[t.Value]
		return v, ok
	}
	lv, ok1 := resolve(a.Args[0])
	rv, ok2 := resolve(a.Args[1])
	if !ok1 || !ok2 {
		return false
	}

	lf, err1 := strconv.ParseFloat(lv, 64)
	rf, err2 := strconv.ParseFloat(rv, 64)
	bothNum := err1 == nil && err2 == nil

	var res bool
	switch a.Op {
	case "==":
		if bothNum {
			res = lf == rf
		} else {
			res = lv == rv
		}
	case "!=":
		if bothNum {
			res = lf != rf
		} else {
			res = lv != rv
		}
	case ">":
		if bothNum {
			res = lf > rf
		} else {
			res = lv > rv
		}
	case ">=":
		if bothNum {
			res = lf >= rf
		} else {
			res = lv >= rv
		}
	case "<":
		if bothNum {
			res = lf < rf
		} else {
			res = lv < rv
		}
	case "<=":
		if bothNum {
			res = lf <= rf
		} else {
			res = lv <= rv
		}
	case "contains":
		res = strings.Contains(lv, rv)
	case "startswith":
		res = strings.HasPrefix(lv, rv)
	}
	if a.Negated {
		return !res
	}
	return res
}

// Bundles returns all verified bundles currently loaded into the Engine.
func (e *Engine) Bundles() []Bundle {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Bundle, 0, len(e.bundles))
	for _, b := range e.bundles {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// MarshalJSON exports the current Program state as JSON.
func (e *Engine) MarshalJSON() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return json.Marshal(map[string]any{
		"facts":   e.prog.Facts,
		"rules":   e.prog.Rules,
		"bundles": e.Bundles(),
	})
}
