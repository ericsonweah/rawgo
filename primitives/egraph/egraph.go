package egraph

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// EClassID uniquely identifies an equivalence class in the E-Graph.
type EClassID int

// ENode is a function application or leaf symbol whose children are E-Class IDs.
type ENode struct {
	Op       string     `json:"op"`
	Children []EClassID `json:"children,omitempty"`
}

func (n ENode) key() string {
	if len(n.Children) == 0 {
		return n.Op
	}
	var sb strings.Builder
	sb.WriteString(n.Op)
	sb.WriteByte('(')
	for i, c := range n.Children {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(fmt.Sprintf("%d", c))
	}
	sb.WriteByte(')')
	return sb.String()
}

type parentRef struct {
	node   ENode
	eclass EClassID
}

// EClass stores all equivalent E-Nodes belonging to the equivalence class.
type EClass struct {
	ID      EClassID
	Nodes   []ENode
	parents []parentRef
}

// EGraph implements a congruence-closed Equivalence Graph with Tarjan Union-Find,
// hashcons deduplication, and deferred upward-merging Rebuild.
type EGraph struct {
	parent   []EClassID
	classes  map[EClassID]*EClass
	hashcons map[string]EClassID
	worklist []EClassID
}

// NewEGraph creates an empty E-Graph.
func NewEGraph() *EGraph {
	return &EGraph{
		classes:  make(map[EClassID]*EClass),
		hashcons: make(map[string]EClassID),
	}
}

// Find returns the canonical representative EClassID with path compression.
func (g *EGraph) Find(id EClassID) EClassID {
	if int(id) < 0 || int(id) >= len(g.parent) {
		return id
	}
	if g.parent[id] != id {
		g.parent[id] = g.Find(g.parent[id])
	}
	return g.parent[id]
}

// canonicalize replaces all child EClassIDs in n with their canonical representatives.
func (g *EGraph) canonicalize(n ENode) ENode {
	if len(n.Children) == 0 {
		return ENode{Op: n.Op}
	}
	ch := make([]EClassID, len(n.Children))
	for i, c := range n.Children {
		ch[i] = g.Find(c)
	}
	return ENode{Op: n.Op, Children: ch}
}

// Add inserts an ENode into the E-Graph (or returns its existing canonical EClassID).
func (g *EGraph) Add(n ENode) EClassID {
	canon := g.canonicalize(n)
	k := canon.key()
	if id, ok := g.hashcons[k]; ok {
		return g.Find(id)
	}
	id := EClassID(len(g.parent))
	g.parent = append(g.parent, id)
	cls := &EClass{
		ID:    id,
		Nodes: []ENode{canon},
	}
	g.classes[id] = cls
	g.hashcons[k] = id
	for _, c := range canon.Children {
		if childCls, ok := g.classes[g.Find(c)]; ok {
			childCls.parents = append(childCls.parents, parentRef{node: canon, eclass: id})
		}
	}
	return id
}

// Union merges two equivalence classes and schedules congruence closure on the worklist.
func (g *EGraph) Union(id1, id2 EClassID) (EClassID, bool) {
	r1 := g.Find(id1)
	r2 := g.Find(id2)
	if r1 == r2 {
		return r1, false
	}
	g.parent[r2] = r1
	c1 := g.classes[r1]
	c2 := g.classes[r2]
	if c1 != nil && c2 != nil {
		c1.Nodes = append(c1.Nodes, c2.Nodes...)
		c1.parents = append(c1.parents, c2.parents...)
		delete(g.classes, r2)
	}
	g.worklist = append(g.worklist, r1)
	return r1, true
}

// Rebuild restores the hashcons and upward congruence closure invariants across all merged E-classes.
func (g *EGraph) Rebuild() {
	for len(g.worklist) > 0 {
		todo := make([]EClassID, len(g.worklist))
		copy(todo, g.worklist)
		g.worklist = g.worklist[:0]

		seen := make(map[EClassID]bool, len(todo))
		for _, id := range todo {
			r := g.Find(id)
			if seen[r] {
				continue
			}
			seen[r] = true
			g.repair(r)
		}
	}

	// Canonicalize and deduplicate nodes within each remaining E-class
	for _, cls := range g.classes {
		dedup := make([]ENode, 0, len(cls.Nodes))
		seenKey := make(map[string]bool, len(cls.Nodes))
		for _, n := range cls.Nodes {
			cn := g.canonicalize(n)
			k := cn.key()
			if !seenKey[k] {
				seenKey[k] = true
				dedup = append(dedup, cn)
				g.hashcons[k] = cls.ID
			}
		}
		cls.Nodes = dedup
	}
}

func (g *EGraph) repair(id EClassID) {
	cls := g.classes[id]
	if cls == nil {
		return
	}
	for _, p := range cls.parents {
		delete(g.hashcons, p.node.key())
		canonParent := g.canonicalize(p.node)
		g.hashcons[canonParent.key()] = g.Find(p.eclass)
	}
	newParents := make(map[string]parentRef, len(cls.parents))
	for _, p := range cls.parents {
		canonParent := g.canonicalize(p.node)
		k := canonParent.key()
		if existing, ok := newParents[k]; ok {
			g.Union(existing.eclass, p.eclass)
		}
		newParents[k] = parentRef{node: canonParent, eclass: g.Find(p.eclass)}
	}
	cls.parents = cls.parents[:0]
	for _, p := range newParents {
		cls.parents = append(cls.parents, p)
	}
}

// NumClasses returns the number of distinct canonical equivalence classes.
func (g *EGraph) NumClasses() int {
	return len(g.classes)
}

// NumNodes returns the total number of canonical E-Nodes across all equivalence classes.
func (g *EGraph) NumNodes() int {
	total := 0
	for _, cls := range g.classes {
		total += len(cls.Nodes)
	}
	return total
}

// Expr represents a concrete S-expression AST.
type Expr struct {
	Op       string  `json:"op"`
	Children []*Expr `json:"children,omitempty"`
}

// String formats Expr as a canonical S-expression.
func (e *Expr) String() string {
	if e == nil {
		return ""
	}
	if len(e.Children) == 0 {
		return e.Op
	}
	parts := make([]string, len(e.Children)+1)
	parts[0] = e.Op
	for i, c := range e.Children {
		parts[i+1] = c.String()
	}
	return "(" + strings.Join(parts, " ") + ")"
}

// ParseExpr parses a prefix S-expression such as "(/ (<< a 1) 2)" or "(* (+ x 0) 1)".
func ParseExpr(src string) (*Expr, error) {
	tokens := tokenizeSExpr(src)
	if len(tokens) == 0 {
		return nil, errors.New("egraph: empty expression")
	}
	expr, next, err := parseTokens(tokens, 0)
	if err != nil {
		return nil, err
	}
	if next != len(tokens) {
		return nil, errors.New("egraph: unexpected trailing tokens")
	}
	return expr, nil
}

func tokenizeSExpr(src string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch ch {
		case '(', ')':
			flush()
			tokens = append(tokens, string(ch))
		case ' ', '\t', '\n', '\r':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return tokens
}

func parseTokens(tokens []string, pos int) (*Expr, int, error) {
	if pos >= len(tokens) {
		return nil, pos, errors.New("egraph: unexpected end of tokens")
	}
	tok := tokens[pos]
	if tok == ")" {
		return nil, pos, errors.New("egraph: unexpected ')'")
	}
	if tok != "(" {
		return &Expr{Op: tok}, pos + 1, nil
	}
	pos++
	if pos >= len(tokens) || tokens[pos] == ")" || tokens[pos] == "(" {
		return nil, pos, errors.New("egraph: expected operator symbol after '('")
	}
	op := tokens[pos]
	pos++
	var children []*Expr
	for pos < len(tokens) && tokens[pos] != ")" {
		child, next, err := parseTokens(tokens, pos)
		if err != nil {
			return nil, pos, err
		}
		children = append(children, child)
		pos = next
	}
	if pos >= len(tokens) || tokens[pos] != ")" {
		return nil, pos, errors.New("egraph: missing closing ')'")
	}
	return &Expr{Op: op, Children: children}, pos + 1, nil
}

// AddExpr recursively inserts an Expr tree into the E-Graph and returns its root EClassID.
func (g *EGraph) AddExpr(e *Expr) EClassID {
	children := make([]EClassID, len(e.Children))
	for i, c := range e.Children {
		children[i] = g.AddExpr(c)
	}
	return g.Add(ENode{Op: e.Op, Children: children})
}

// Pattern is a term pattern where leaf symbols starting with '?' (e.g. "?x") are pattern variables.
type Pattern struct {
	Op       string
	IsVar    bool
	Children []*Pattern
}

// ParsePattern parses an S-expression pattern where tokens starting with '?' are metavariables.
func ParsePattern(src string) (*Pattern, error) {
	e, err := ParseExpr(src)
	if err != nil {
		return nil, err
	}
	return exprToPattern(e), nil
}

func exprToPattern(e *Expr) *Pattern {
	if len(e.Children) == 0 && strings.HasPrefix(e.Op, "?") {
		return &Pattern{Op: e.Op, IsVar: true}
	}
	ch := make([]*Pattern, len(e.Children))
	for i, c := range e.Children {
		ch[i] = exprToPattern(c)
	}
	return &Pattern{Op: e.Op, Children: ch}
}

// Substitution maps pattern variable names (e.g. "?x") to canonical EClassIDs.
type Substitution map[string]EClassID

func (s Substitution) clone() Substitution {
	out := make(Substitution, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// Match records an EClassID where a pattern matched along with variable bindings.
type Match struct {
	EClass EClassID
	Subst  Substitution
}

// EMatch finds all E-classes and variable substitutions matching pat across the E-Graph.
func (g *EGraph) EMatch(pat *Pattern) []Match {
	var matches []Match
	for id := range g.classes {
		canonID := g.Find(id)
		for _, sub := range g.matchInClass(pat, canonID, make(Substitution)) {
			matches = append(matches, Match{EClass: canonID, Subst: sub})
		}
	}
	return matches
}

func (g *EGraph) matchInClass(pat *Pattern, id EClassID, sub Substitution) []Substitution {
	canonID := g.Find(id)
	if pat.IsVar {
		if bound, ok := sub[pat.Op]; ok {
			if g.Find(bound) == canonID {
				return []Substitution{sub}
			}
			return nil
		}
		next := sub.clone()
		next[pat.Op] = canonID
		return []Substitution{next}
	}
	cls := g.classes[canonID]
	if cls == nil {
		return nil
	}
	var results []Substitution
	for _, n := range cls.Nodes {
		if n.Op != pat.Op || len(n.Children) != len(pat.Children) {
			continue
		}
		subs := []Substitution{sub}
		for i, childPat := range pat.Children {
			var nextSubs []Substitution
			for _, curSub := range subs {
				nextSubs = append(nextSubs, g.matchInClass(childPat, n.Children[i], curSub)...)
			}
			subs = nextSubs
			if len(subs) == 0 {
				break
			}
		}
		results = append(results, subs...)
	}
	return results
}

func (g *EGraph) instantiate(pat *Pattern, sub Substitution) (EClassID, bool) {
	if pat.IsVar {
		id, ok := sub[pat.Op]
		return g.Find(id), ok
	}
	children := make([]EClassID, len(pat.Children))
	for i, c := range pat.Children {
		cid, ok := g.instantiate(c, sub)
		if !ok {
			return 0, false
		}
		children[i] = cid
	}
	return g.Add(ENode{Op: pat.Op, Children: children}), true
}

// RewriteRule represents a non-destructive equality rewrite LHS => RHS.
type RewriteRule struct {
	Name string
	LHS  *Pattern
	RHS  *Pattern
}

// MakeRule parses LHS and RHS S-expressions into a RewriteRule.
func MakeRule(name, lhs, rhs string) (RewriteRule, error) {
	lp, err := ParsePattern(lhs)
	if err != nil {
		return RewriteRule{}, err
	}
	rp, err := ParsePattern(rhs)
	if err != nil {
		return RewriteRule{}, err
	}
	return RewriteRule{Name: name, LHS: lp, RHS: rp}, nil
}

// SaturationReport summarizes an Equality Saturation run.
type SaturationReport struct {
	Iterations int  `json:"iterations"`
	Saturated  bool `json:"saturated"`
	Classes    int  `json:"classes"`
	Nodes      int  `json:"nodes"`
}

// Saturate runs Equality Saturation (EMatch all rules -> apply instantiations -> Rebuild)
// until fixpoint or until maxIter / nodeLimit is reached.
func (g *EGraph) Saturate(rules []RewriteRule, maxIter, nodeLimit int) SaturationReport {
	if maxIter <= 0 {
		maxIter = 20
	}
	if nodeLimit <= 0 {
		nodeLimit = 4000
	}
	g.Rebuild()

	saturated := false
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		type pendingUnion struct {
			a, b EClassID
		}
		var pending []pendingUnion
		for _, rule := range rules {
			matches := g.EMatch(rule.LHS)
			for _, m := range matches {
				if rhsID, ok := g.instantiate(rule.RHS, m.Subst); ok {
					if g.Find(m.EClass) != g.Find(rhsID) {
						pending = append(pending, pendingUnion{a: m.EClass, b: rhsID})
					}
				}
			}
		}
		changed := false
		for _, u := range pending {
			if _, merged := g.Union(u.a, u.b); merged {
				changed = true
			}
		}
		g.Rebuild()
		if !changed {
			saturated = true
			break
		}
		if g.NumNodes() >= nodeLimit {
			break
		}
	}
	return SaturationReport{
		Iterations: iters,
		Saturated:  saturated,
		Classes:    g.NumClasses(),
		Nodes:      g.NumNodes(),
	}
}

// CostFunc assigns a local operator cost given the operator symbol and the optimal costs of its children.
type CostFunc func(op string, childCosts []float64) float64

// DefaultAlgebraicCost assigns realistic instruction latency weights to arithmetic and bit-shift operators.
func DefaultAlgebraicCost(op string, childCosts []float64) float64 {
	var base float64
	switch op {
	case "*", "mul":
		base = 10.0
	case "/", "div":
		base = 15.0
	case "<<", "shl", ">>", "shr":
		base = 2.0
	case "+", "add", "-", "sub", "&", "|", "^":
		base = 3.0
	default:
		base = 1.0
	}
	total := base
	for _, c := range childCosts {
		total += c
	}
	return total
}

// ExtractOptimal performs bottom-up dynamic programming over the E-Graph to extract the
// lowest-cost concrete AST equivalent to root.
func (g *EGraph) ExtractOptimal(root EClassID, costFn CostFunc) (*Expr, float64) {
	if costFn == nil {
		costFn = DefaultAlgebraicCost
	}
	g.Rebuild()

	bestCost := make(map[EClassID]float64, len(g.classes))
	bestNode := make(map[EClassID]ENode, len(g.classes))
	for id := range g.classes {
		bestCost[id] = math.Inf(1)
	}

	changed := true
	for changed {
		changed = false
		for id, cls := range g.classes {
			for _, n := range cls.Nodes {
				childCosts := make([]float64, len(n.Children))
				ready := true
				for i, c := range n.Children {
					cc := bestCost[g.Find(c)]
					if math.IsInf(cc, 1) {
						ready = false
						break
					}
					childCosts[i] = cc
				}
				if !ready {
					continue
				}
				cost := costFn(n.Op, childCosts)
				if cost < bestCost[id] {
					bestCost[id] = cost
					bestNode[id] = n
					changed = true
				}
			}
		}
	}

	canonRoot := g.Find(root)
	visited := make(map[EClassID]bool)
	var build func(id EClassID) *Expr
	build = func(id EClassID) *Expr {
		cid := g.Find(id)
		n, ok := bestNode[cid]
		if !ok || visited[cid] {
			return &Expr{Op: "?"}
		}
		visited[cid] = true
		defer func() { visited[cid] = false }()
		ch := make([]*Expr, len(n.Children))
		for i, c := range n.Children {
			ch[i] = build(c)
		}
		return &Expr{Op: n.Op, Children: ch}
	}
	return build(canonRoot), bestCost[canonRoot]
}

// StandardAlgebraicRules returns a verified set of algebraic simplification and strength-reduction rules
// that demonstrate solving the compiler phase-ordering problem via Equality Saturation.
func StandardAlgebraicRules() []RewriteRule {
	specs := [][3]string{
		{"mul-comm", "(* ?x ?y)", "(* ?y ?x)"},
		{"add-comm", "(+ ?x ?y)", "(+ ?y ?x)"},
		{"mul-assoc", "(* (* ?x ?y) ?z)", "(* ?x (* ?y ?z))"},
		{"mul-two-shl", "(* ?x 2)", "(<< ?x 1)"},
		{"div-self-cancel", "(/ (* ?x ?y) ?y)", "?x"},
		{"div-one", "(/ ?x 1)", "?x"},
		{"mul-one", "(* ?x 1)", "?x"},
		{"mul-zero", "(* ?x 0)", "0"},
		{"add-zero", "(+ ?x 0)", "?x"},
		{"sub-self", "(- ?x ?x)", "0"},
	}
	rules := make([]RewriteRule, 0, len(specs))
	for _, s := range specs {
		r, err := MakeRule(s[0], s[1], s[2])
		if err == nil {
			rules = append(rules, r)
		}
	}
	return rules
}
