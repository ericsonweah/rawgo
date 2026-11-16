package bdd

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
)

// Version is the semantic version of primitives/bdd.
const Version = "v0.2.0"

var (
	ErrInvalidVar     = errors.New("bdd: variable index must be >= 0")
	ErrSyntaxError    = errors.New("bdd: boolean formula syntax error")
	ErrUnsatisfiable  = errors.New("bdd: formula is unsatisfiable")
)

// NodeID uniquely identifies a canonical ROBDD node within a Manager.
type NodeID int

const (
	// FalseNode is the canonical terminal 0 node.
	FalseNode NodeID = 0
	// TrueNode is the canonical terminal 1 node.
	TrueNode NodeID = 1
)

// Node represents an internal or terminal node in a Reduced Ordered Binary Decision Diagram.
type Node struct {
	ID   NodeID `json:"id"`
	Var  int    `json:"var"`  // -1 for terminal nodes (FalseNode, TrueNode)
	Low  NodeID `json:"low"`  // false branch (x_var = 0)
	High NodeID `json:"high"` // true branch (x_var = 1)
}

type nodeKey struct {
	v    int
	low  NodeID
	high NodeID
}

type iteKey struct {
	f NodeID
	g NodeID
	h NodeID
}

// Manager maintains the canonical unique table and ITE computed cache for ROBDDs.
type Manager struct {
	mu      sync.RWMutex
	nodes   []Node
	unique  map[nodeKey]NodeID
	iteMemo map[iteKey]NodeID
}

// NewManager creates an ROBDD Manager initialized with terminal nodes FalseNode (0) and TrueNode (1).
func NewManager() *Manager {
	m := &Manager{
		nodes: []Node{
			{ID: FalseNode, Var: -1, Low: FalseNode, High: FalseNode},
			{ID: TrueNode, Var: -1, Low: TrueNode, High: TrueNode},
		},
		unique:  make(map[nodeKey]NodeID, 256),
		iteMemo: make(map[iteKey]NodeID, 512),
	}
	return m
}

// NodeCount returns the total number of canonical nodes currently in the Manager.
func (m *Manager) NodeCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.nodes)
}

// GetNode returns the Node metadata for a valid NodeID.
func (m *Manager) GetNode(id NodeID) (Node, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id < 0 || int(id) >= len(m.nodes) {
		return Node{}, false
	}
	return m.nodes[id], true
}

// Mk constructs or retrieves the canonical ROBDD node for (varIdx, low, high).
// Applies Bryant's two reduction rules:
//  1. Redundancy elimination: if low == high, return low.
//  2. Uniqueness (hash-consing): if (varIdx, low, high) exists, return its NodeID.
func (m *Manager) Mk(varIdx int, low, high NodeID) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mkLocked(varIdx, low, high)
}

func (m *Manager) mkLocked(varIdx int, low, high NodeID) NodeID {
	if low == high {
		return low
	}
	key := nodeKey{v: varIdx, low: low, high: high}
	if id, ok := m.unique[key]; ok {
		return id
	}
	id := NodeID(len(m.nodes))
	m.nodes = append(m.nodes, Node{
		ID:   id,
		Var:  varIdx,
		Low:  low,
		High: high,
	})
	m.unique[key] = id
	return id
}

// Var returns the canonical ROBDD representing boolean variable x_{varIdx}.
func (m *Manager) Var(varIdx int) NodeID {
	if varIdx < 0 {
		return FalseNode
	}
	return m.Mk(varIdx, FalseNode, TrueNode)
}

// ITE computes If-Then-Else: (f AND g) OR (NOT f AND h) using Shannon expansion and memoization.
func (m *Manager) ITE(f, g, h NodeID) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.iteLocked(f, g, h)
}

func (m *Manager) iteLocked(f, g, h NodeID) NodeID {
	// Terminal base cases
	if f == TrueNode {
		return g
	}
	if f == FalseNode {
		return h
	}
	if g == h {
		return g
	}
	if g == TrueNode && h == FalseNode {
		return f
	}

	key := iteKey{f: f, g: g, h: h}
	if res, ok := m.iteMemo[key]; ok {
		return res
	}

	// Determine top (minimum index) variable among non-terminal f, g, h
	topVar := m.topVarLocked(f, g, h)

	fLow, fHigh := m.cofactorPairLocked(f, topVar)
	gLow, gHigh := m.cofactorPairLocked(g, topVar)
	hLow, hHigh := m.cofactorPairLocked(h, topVar)

	low := m.iteLocked(fLow, gLow, hLow)
	high := m.iteLocked(fHigh, gHigh, hHigh)

	res := m.mkLocked(topVar, low, high)
	m.iteMemo[key] = res
	return res
}

func (m *Manager) topVarLocked(f, g, h NodeID) int {
	best := int(^uint(0) >> 1)
	for _, id := range [3]NodeID{f, g, h} {
		if id > TrueNode {
			v := m.nodes[id].Var
			if v < best {
				best = v
			}
		}
	}
	return best
}

func (m *Manager) cofactorPairLocked(u NodeID, varIdx int) (NodeID, NodeID) {
	if u <= TrueNode {
		return u, u
	}
	n := m.nodes[u]
	if n.Var == varIdx {
		return n.Low, n.High
	}
	return u, u
}

// Not returns the negation of u.
func (m *Manager) Not(u NodeID) NodeID {
	return m.ITE(u, FalseNode, TrueNode)
}

// And returns the conjunction (u AND v).
func (m *Manager) And(u, v NodeID) NodeID {
	return m.ITE(u, v, FalseNode)
}

// Or returns the disjunction (u OR v).
func (m *Manager) Or(u, v NodeID) NodeID {
	return m.ITE(u, TrueNode, v)
}

// Xor returns the exclusive-OR (u XOR v).
func (m *Manager) Xor(u, v NodeID) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	notV := m.iteLocked(v, FalseNode, TrueNode)
	return m.iteLocked(u, notV, v)
}

// Implies returns the material implication (u -> v).
func (m *Manager) Implies(u, v NodeID) NodeID {
	return m.ITE(u, v, TrueNode)
}

// Equiv returns the biconditional (u <-> v).
func (m *Manager) Equiv(u, v NodeID) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	notV := m.iteLocked(v, FalseNode, TrueNode)
	return m.iteLocked(u, v, notV)
}

// AreEquivalent checks whether two ROBDD nodes represent the exact same Boolean function in O(1) time.
func (m *Manager) AreEquivalent(u, v NodeID) bool {
	return u == v
}

// IsTautology returns true iff u is identically true for all variable assignments.
func (m *Manager) IsTautology(u NodeID) bool {
	return u == TrueNode
}

// IsSatisfiable returns true iff u has at least one satisfying assignment.
func (m *Manager) IsSatisfiable(u NodeID) bool {
	return u != FalseNode
}

// Restrict computes the Shannon cofactor u|_{x_{varIdx} = value}.
func (m *Manager) Restrict(u NodeID, varIdx int, value bool) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	memo := make(map[NodeID]NodeID)
	return m.restrictLocked(u, varIdx, value, memo)
}

func (m *Manager) restrictLocked(u NodeID, varIdx int, value bool, memo map[NodeID]NodeID) NodeID {
	if u <= TrueNode {
		return u
	}
	if res, ok := memo[u]; ok {
		return res
	}
	n := m.nodes[u]
	if n.Var > varIdx {
		return u
	}
	if n.Var == varIdx {
		if value {
			return n.High
		}
		return n.Low
	}
	low := m.restrictLocked(n.Low, varIdx, value, memo)
	high := m.restrictLocked(n.High, varIdx, value, memo)
	res := m.mkLocked(n.Var, low, high)
	memo[u] = res
	return res
}

// Exists eliminates variable varIdx via existential quantification: (u|_{x=0}) OR (u|_{x=1}).
func (m *Manager) Exists(u NodeID, varIdx int) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	memo0 := make(map[NodeID]NodeID)
	memo1 := make(map[NodeID]NodeID)
	u0 := m.restrictLocked(u, varIdx, false, memo0)
	u1 := m.restrictLocked(u, varIdx, true, memo1)
	return m.iteLocked(u0, TrueNode, u1)
}

// Forall eliminates variable varIdx via universal quantification: (u|_{x=0}) AND (u|_{x=1}).
func (m *Manager) Forall(u NodeID, varIdx int) NodeID {
	m.mu.Lock()
	defer m.mu.Unlock()
	memo0 := make(map[NodeID]NodeID)
	memo1 := make(map[NodeID]NodeID)
	u0 := m.restrictLocked(u, varIdx, false, memo0)
	u1 := m.restrictLocked(u, varIdx, true, memo1)
	return m.iteLocked(u0, u1, FalseNode)
}

// SatCount computes the exact number of satisfying truth assignments (#SAT) over variables 0..numVars-1 in O(|G|) time.
func (m *Manager) SatCount(u NodeID, numVars int) uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if u == FalseNode {
		return 0
	}
	if u == TrueNode {
		if numVars <= 0 {
			return 1
		}
		return uint64(1) << uint(numVars)
	}
	memo := make(map[NodeID]uint64)
	var countNode func(id NodeID) uint64
	countNode = func(id NodeID) uint64 {
		if id == FalseNode {
			return 0
		}
		if id == TrueNode {
			return 1
		}
		if c, ok := memo[id]; ok {
			return c
		}
		n := m.nodes[id]
		lowVar := numVars
		if n.Low > TrueNode {
			lowVar = m.nodes[n.Low].Var
		}
		highVar := numVars
		if n.High > TrueNode {
			highVar = m.nodes[n.High].Var
		}
		scaleLow := uint64(1) << uint(lowVar-n.Var-1)
		scaleHigh := uint64(1) << uint(highVar-n.Var-1)
		total := scaleLow*countNode(n.Low) + scaleHigh*countNode(n.High)
		memo[id] = total
		return total
	}
	rootVar := m.nodes[u].Var
	prefixScale := uint64(1) << uint(rootVar)
	return prefixScale * countNode(u)
}

// AnySat returns a satisfying assignment for u over variables 0..numVars-1 if u != FalseNode.
func (m *Manager) AnySat(u NodeID, numVars int) (map[int]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if u == FalseNode {
		return nil, ErrUnsatisfiable
	}
	assign := make(map[int]bool, numVars)
	for i := 0; i < numVars; i++ {
		assign[i] = false
	}
	curr := u
	for curr > TrueNode {
		n := m.nodes[curr]
		if n.Low != FalseNode {
			assign[n.Var] = false
			curr = n.Low
		} else {
			assign[n.Var] = true
			curr = n.High
		}
	}
	return assign, nil
}

// SubgraphSize returns the number of reachable nodes in the ROBDD rooted at u (including terminals).
func (m *Manager) SubgraphSize(u NodeID) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	visited := make(map[NodeID]struct{})
	var dfs func(id NodeID)
	dfs = func(id NodeID) {
		if _, ok := visited[id]; ok {
			return
		}
		visited[id] = struct{}{}
		if id <= TrueNode {
			return
		}
		n := m.nodes[id]
		dfs(n.Low)
		dfs(n.High)
	}
	dfs(u)
	return len(visited)
}

// ============================================================================
// 2. Recursive-Descent Boolean Formula Compiler -> ROBDD
// ============================================================================

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokLParen
	tokRParen
	tokNot
	tokAnd
	tokOr
	tokXor
	tokImplies
	tokEquiv
)

type token struct {
	kind tokenKind
	lit  string
}

func tokenizeFormula(src string) ([]token, error) {
	var tokens []token
	i := 0
	for i < len(src) {
		ch := rune(src[i])
		if unicode.IsSpace(ch) {
			i++
			continue
		}
		if strings.HasPrefix(src[i:], "<->") {
			tokens = append(tokens, token{kind: tokEquiv, lit: "<->"})
			i += 3
			continue
		}
		if strings.HasPrefix(src[i:], "->") {
			tokens = append(tokens, token{kind: tokImplies, lit: "->"})
			i += 2
			continue
		}
		if strings.HasPrefix(src[i:], "&&") {
			tokens = append(tokens, token{kind: tokAnd, lit: "&&"})
			i += 2
			continue
		}
		if strings.HasPrefix(src[i:], "||") {
			tokens = append(tokens, token{kind: tokOr, lit: "||"})
			i += 2
			continue
		}
		switch src[i] {
		case '(':
			tokens = append(tokens, token{kind: tokLParen, lit: "("})
			i++
		case ')':
			tokens = append(tokens, token{kind: tokRParen, lit: ")"})
			i++
		case '!', '~':
			tokens = append(tokens, token{kind: tokNot, lit: string(src[i])})
			i++
		case '&':
			tokens = append(tokens, token{kind: tokAnd, lit: "&"})
			i++
		case '|':
			tokens = append(tokens, token{kind: tokOr, lit: "|"})
			i++
		case '^':
			tokens = append(tokens, token{kind: tokXor, lit: "^"})
			i++
		default:
			if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' {
				start := i
				for i < len(src) {
					r := rune(src[i])
					if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
						i++
					} else {
						break
					}
				}
				lit := src[start:i]
				switch strings.ToUpper(lit) {
				case "NOT":
					tokens = append(tokens, token{kind: tokNot, lit: lit})
				case "AND":
					tokens = append(tokens, token{kind: tokAnd, lit: lit})
				case "OR":
					tokens = append(tokens, token{kind: tokOr, lit: lit})
				case "XOR":
					tokens = append(tokens, token{kind: tokXor, lit: lit})
				default:
					tokens = append(tokens, token{kind: tokIdent, lit: lit})
				}
			} else {
				return nil, fmt.Errorf("%w: unexpected character %q", ErrSyntaxError, src[i])
			}
		}
	}
	tokens = append(tokens, token{kind: tokEOF})
	return tokens, nil
}

// CompileFormula parses a boolean expression and builds its canonical ROBDD in m.
// Supported operators (from lowest to highest precedence):
//   - `<->` (Equiv)
//   - `->` (Implies, right-associative)
//   - `|`, `||`, `OR` (Disjunction)
//   - `^`, `XOR` (Exclusive-OR)
//   - `&`, `&&`, `AND` (Conjunction)
//   - `!`, `~`, `NOT` (Negation)
func (m *Manager) CompileFormula(expr string, varMap map[string]int) (NodeID, map[string]int, error) {
	tokens, err := tokenizeFormula(expr)
	if err != nil {
		return FalseNode, nil, err
	}
	if varMap == nil {
		varMap = make(map[string]int)
	}
	pos := 0
	peek := func() token { return tokens[pos] }
	next := func() token {
		t := tokens[pos]
		if pos < len(tokens)-1 {
			pos++
		}
		return t
	}

	var parseEquiv func() (NodeID, error)
	var parseImplies func() (NodeID, error)
	var parseOr func() (NodeID, error)
	var parseXor func() (NodeID, error)
	var parseAnd func() (NodeID, error)
	var parseUnary func() (NodeID, error)

	parseUnary = func() (NodeID, error) {
		t := peek()
		if t.kind == tokNot {
			next()
			sub, err := parseUnary()
			if err != nil {
				return FalseNode, err
			}
			return m.Not(sub), nil
		}
		if t.kind == tokLParen {
			next()
			sub, err := parseEquiv()
			if err != nil {
				return FalseNode, err
			}
			if peek().kind != tokRParen {
				return FalseNode, fmt.Errorf("%w: expected ')'", ErrSyntaxError)
			}
			next()
			return sub, nil
		}
		if t.kind == tokIdent {
			next()
			lower := strings.ToLower(t.lit)
			if lower == "true" || lower == "1" {
				return TrueNode, nil
			}
			if lower == "false" || lower == "0" {
				return FalseNode, nil
			}
			idx, ok := varMap[t.lit]
			if !ok {
				idx = len(varMap)
				varMap[t.lit] = idx
			}
			return m.Var(idx), nil
		}
		return FalseNode, fmt.Errorf("%w: unexpected token %q", ErrSyntaxError, t.lit)
	}

	parseAnd = func() (NodeID, error) {
		left, err := parseUnary()
		if err != nil {
			return FalseNode, err
		}
		for peek().kind == tokAnd {
			next()
			right, err := parseUnary()
			if err != nil {
				return FalseNode, err
			}
			left = m.And(left, right)
		}
		return left, nil
	}

	parseXor = func() (NodeID, error) {
		left, err := parseAnd()
		if err != nil {
			return FalseNode, err
		}
		for peek().kind == tokXor {
			next()
			right, err := parseAnd()
			if err != nil {
				return FalseNode, err
			}
			left = m.Xor(left, right)
		}
		return left, nil
	}

	parseOr = func() (NodeID, error) {
		left, err := parseXor()
		if err != nil {
			return FalseNode, err
		}
		for peek().kind == tokOr {
			next()
			right, err := parseXor()
			if err != nil {
				return FalseNode, err
			}
			left = m.Or(left, right)
		}
		return left, nil
	}

	parseImplies = func() (NodeID, error) {
		left, err := parseOr()
		if err != nil {
			return FalseNode, err
		}
		if peek().kind == tokImplies {
			next()
			right, err := parseImplies()
			if err != nil {
				return FalseNode, err
			}
			return m.Implies(left, right), nil
		}
		return left, nil
	}

	parseEquiv = func() (NodeID, error) {
		left, err := parseImplies()
		if err != nil {
			return FalseNode, err
		}
		for peek().kind == tokEquiv {
			next()
			right, err := parseImplies()
			if err != nil {
				return FalseNode, err
			}
			left = m.Equiv(left, right)
		}
		return left, nil
	}

	root, err := parseEquiv()
	if err != nil {
		return FalseNode, nil, err
	}
	if peek().kind != tokEOF {
		return FalseNode, nil, fmt.Errorf("%w: trailing token %q", ErrSyntaxError, peek().lit)
	}
	return root, varMap, nil
}
