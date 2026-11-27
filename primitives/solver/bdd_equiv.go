package solver

import (
	"fmt"
	"strings"
	"unicode"
)

// BDDEquivalenceReport summarizes canonical ROBDD equivalence and #SAT verification inside primitives/solver.
type BDDEquivalenceReport struct {
	FormulaA       string         `json:"formula_a"`
	FormulaB       string         `json:"formula_b"`
	Equivalent     bool           `json:"equivalent"`
	SatCountA      uint64         `json:"sat_count_a"`
	SatCountB      uint64         `json:"sat_count_b"`
	NumVars        int            `json:"num_vars"`
	Counterexample map[string]bool `json:"counterexample,omitempty"`
}

type robddNode struct {
	v    int
	low  int
	high int
}

type robddMgr struct {
	nodes  []robddNode
	unique map[robddNode]int
	ite    map[[3]int]int
}

func newROBDDMgr() *robddMgr {
	return &robddMgr{
		nodes: []robddNode{
			{v: -1, low: 0, high: 0},
			{v: -1, low: 1, high: 1},
		},
		unique: make(map[robddNode]int, 128),
		ite:    make(map[[3]int]int, 256),
	}
}

func (m *robddMgr) mk(v, low, high int) int {
	if low == high {
		return low
	}
	k := robddNode{v: v, low: low, high: high}
	if id, ok := m.unique[k]; ok {
		return id
	}
	id := len(m.nodes)
	m.nodes = append(m.nodes, k)
	m.unique[k] = id
	return id
}

func (m *robddMgr) evalITE(f, g, h int) int {
	if f == 1 {
		return g
	}
	if f == 0 {
		return h
	}
	if g == h {
		return g
	}
	if g == 1 && h == 0 {
		return f
	}
	key := [3]int{f, g, h}
	if id, ok := m.ite[key]; ok {
		return id
	}
	top := int(^uint(0) >> 1)
	for _, u := range key {
		if u > 1 && m.nodes[u].v < top {
			top = m.nodes[u].v
		}
	}
	cof := func(u int) (int, int) {
		if u > 1 && m.nodes[u].v == top {
			return m.nodes[u].low, m.nodes[u].high
		}
		return u, u
	}
	fl, fh := cof(f)
	gl, gh := cof(g)
	hl, hh := cof(h)
	res := m.mk(top, m.evalITE(fl, gl, hl), m.evalITE(fh, gh, hh))
	m.ite[key] = res
	return res
}

func (m *robddMgr) satCount(u, numVars int) uint64 {
	if u == 0 {
		return 0
	}
	if u == 1 {
		return uint64(1) << uint(numVars)
	}
	memo := make(map[int]uint64)
	var dfs func(id int) uint64
	dfs = func(id int) uint64 {
		if id == 0 {
			return 0
		}
		if id == 1 {
			return 1
		}
		if c, ok := memo[id]; ok {
			return c
		}
		n := m.nodes[id]
		lv := numVars
		if n.low > 1 {
			lv = m.nodes[n.low].v
		}
		hv := numVars
		if n.high > 1 {
			hv = m.nodes[n.high].v
		}
		res := (uint64(1)<<uint(lv-n.v-1))*dfs(n.low) + (uint64(1)<<uint(hv-n.v-1))*dfs(n.high)
		memo[id] = res
		return res
	}
	return (uint64(1) << uint(m.nodes[u].v)) * dfs(u)
}

func (m *robddMgr) compile(expr string, varMap map[string]int) (int, error) {
	var toks []string
	for i := 0; i < len(expr); {
		if unicode.IsSpace(rune(expr[i])) {
			i++
			continue
		}
		if strings.HasPrefix(expr[i:], "<->") {
			toks = append(toks, "<->")
			i += 3
			continue
		}
		if strings.HasPrefix(expr[i:], "->") {
			toks = append(toks, "->")
			i += 2
			continue
		}
		switch expr[i] {
		case '(', ')', '!', '~', '&', '|', '^':
			toks = append(toks, string(expr[i]))
			i++
		default:
			start := i
			for i < len(expr) && (unicode.IsLetter(rune(expr[i])) || unicode.IsDigit(rune(expr[i])) || expr[i] == '_') {
				i++
			}
			if start == i {
				return 0, fmt.Errorf("solver: invalid token in boolean formula %q", expr[i:])
			}
			toks = append(toks, expr[start:i])
		}
	}
	toks = append(toks, "")
	pos := 0
	var parseEq func() (int, error)
	var parseImp func() (int, error)
	var parseOr func() (int, error)
	var parseXor func() (int, error)
	var parseAnd func() (int, error)
	var parseUnary func() (int, error)

	parseUnary = func() (int, error) {
		tk := toks[pos]
		if tk == "!" || tk == "~" {
			pos++
			sub, err := parseUnary()
			return m.evalITE(sub, 0, 1), err
		}
		if tk == "(" {
			pos++
			sub, err := parseEq()
			if err != nil {
				return 0, err
			}
			if toks[pos] != ")" {
				return 0, fmt.Errorf("solver: expected ')'")
			}
			pos++
			return sub, nil
		}
		pos++
		if tk == "true" || tk == "1" {
			return 1, nil
		}
		if tk == "false" || tk == "0" {
			return 0, nil
		}
		idx, ok := varMap[tk]
		if !ok {
			idx = len(varMap)
			varMap[tk] = idx
		}
		return m.mk(idx, 0, 1), nil
	}
	parseAnd = func() (int, error) {
		l, err := parseUnary()
		for err == nil && toks[pos] == "&" {
			pos++
			r, err2 := parseUnary()
			err = err2
			l = m.evalITE(l, r, 0)
		}
		return l, err
	}
	parseXor = func() (int, error) {
		l, err := parseAnd()
		for err == nil && toks[pos] == "^" {
			pos++
			r, err2 := parseAnd()
			err = err2
			l = m.evalITE(l, m.evalITE(r, 0, 1), r)
		}
		return l, err
	}
	parseOr = func() (int, error) {
		l, err := parseXor()
		for err == nil && toks[pos] == "|" {
			pos++
			r, err2 := parseXor()
			err = err2
			l = m.evalITE(l, 1, r)
		}
		return l, err
	}
	parseImp = func() (int, error) {
		l, err := parseOr()
		if err == nil && toks[pos] == "->" {
			pos++
			r, err2 := parseImp()
			return m.evalITE(l, r, 1), err2
		}
		return l, err
	}
	parseEq = func() (int, error) {
		l, err := parseImp()
		for err == nil && toks[pos] == "<->" {
			pos++
			r, err2 := parseImp()
			err = err2
			l = m.evalITE(l, r, m.evalITE(r, 0, 1))
		}
		return l, err
	}
	return parseEq()
}

// ProveBooleanEquivalenceROBDD compiles two Boolean formulas into canonical ROBDDs and checks equivalence and #SAT.
func ProveBooleanEquivalenceROBDD(formulaA, formulaB string) (BDDEquivalenceReport, error) {
	m := newROBDDMgr()
	varMap := make(map[string]int)
	u, err := m.compile(formulaA, varMap)
	if err != nil {
		return BDDEquivalenceReport{}, err
	}
	v, err := m.compile(formulaB, varMap)
	if err != nil {
		return BDDEquivalenceReport{}, err
	}
	numVars := len(varMap)
	rep := BDDEquivalenceReport{
		FormulaA:   formulaA,
		FormulaB:   formulaB,
		Equivalent: u == v,
		SatCountA:  m.satCount(u, numVars),
		SatCountB:  m.satCount(v, numVars),
		NumVars:    numVars,
	}
	if u != v {
		diff := m.evalITE(u, m.evalITE(v, 0, 1), v)
		inv := make(map[int]string, numVars)
		for k, idx := range varMap {
			inv[idx] = k
		}
		ce := make(map[string]bool, numVars)
		for idx, name := range inv {
			ce[name] = false
			_ = idx
		}
		curr := diff
		for curr > 1 {
			n := m.nodes[curr]
			if n.low != 0 {
				ce[inv[n.v]] = false
				curr = n.low
			} else {
				ce[inv[n.v]] = true
				curr = n.high
			}
		}
		rep.Counterexample = ce
	}
	return rep, nil
}
