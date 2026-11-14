package formula

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

var (
	ErrCircularReference = errors.New("formula: circular reference detected in dependency DAG")
	ErrSyntax            = errors.New("formula: invalid expression syntax")
	ErrDivisionByZero    = errors.New("formula: division by zero")
)

// CellDelta describes a reactive cell update emitted after incremental topological evaluation.
type CellDelta struct {
	Cell      string  `json:"cell"`
	Formula   string  `json:"formula,omitempty"`
	Value     float64 `json:"value"`
	Formatted string  `json:"formatted"`
}

type cellNode struct {
	cell    string
	formula string
	rawVal  float64
	val     float64
	deps    []string // upstream cells this cell depends on
}

// Sheet is a concurrency-safe reactive dataflow spreadsheet with incremental DAG evaluation.
type Sheet struct {
	mu          sync.RWMutex
	cells       map[string]*cellNode
	dependents  map[string]map[string]struct{} // upstream -> set of downstream cells
	subscribers []func([]CellDelta)
}

// NewSheet creates an empty reactive spreadsheet engine.
func NewSheet() *Sheet {
	return &Sheet{
		cells:      make(map[string]*cellNode),
		dependents: make(map[string]map[string]struct{}),
	}
}

// Subscribe registers a callback invoked with topological CellDeltas whenever a mutation propagates.
func (s *Sheet) Subscribe(fn func([]CellDelta)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribers = append(s.subscribers, fn)
}

// SetValue assigns a constant numeric value to cell and incrementally updates all downstream dependents.
func (s *Sheet) SetValue(cell string, val float64) ([]CellDelta, error) {
	cell = normalizeCellID(cell)
	s.mu.Lock()
	s.clearDepsLocked(cell)
	n := s.ensureCellLocked(cell)
	n.formula = ""
	n.rawVal = val
	n.val = val
	n.deps = nil
	deltas, err := s.recomputeDownstreamLocked(cell)
	subs := make([]func([]CellDelta), len(s.subscribers))
	copy(subs, s.subscribers)
	s.mu.Unlock()

	if err == nil && len(deltas) > 0 {
		for _, fn := range subs {
			fn(deltas)
		}
	}
	return deltas, err
}

// SetFormula assigns an expression (e.g. "=SUM(A1:A3)*1.1") to cell, validates that no cycle is introduced,
// and incrementally recomputes all transitive downstream dependents.
func (s *Sheet) SetFormula(cell string, expr string) ([]CellDelta, error) {
	cell = normalizeCellID(cell)
	clean := strings.TrimSpace(expr)
	clean = strings.TrimPrefix(clean, "=")

	deps, err := extractDependencies(clean)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.wouldCreateCycleLocked(cell, deps) {
		s.mu.Unlock()
		return nil, ErrCircularReference
	}
	val, err := s.evalExprLocked(clean)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.clearDepsLocked(cell)
	n := s.ensureCellLocked(cell)
	n.formula = "=" + clean
	n.deps = deps
	for _, dep := range deps {
		if s.dependents[dep] == nil {
			s.dependents[dep] = make(map[string]struct{})
		}
		s.dependents[dep][cell] = struct{}{}
	}
	n.val = val
	deltas, err := s.recomputeDownstreamLocked(cell)
	subs := make([]func([]CellDelta), len(s.subscribers))
	copy(subs, s.subscribers)
	s.mu.Unlock()

	if err == nil && len(deltas) > 0 {
		for _, fn := range subs {
			fn(deltas)
		}
	}
	return deltas, err
}

// Get returns the current evaluated numeric value of cell.
func (s *Sheet) Get(cell string) float64 {
	cell = normalizeCellID(cell)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n, ok := s.cells[cell]; ok {
		return n.val
	}
	return 0
}

// Snapshot returns all cells and their evaluated values.
func (s *Sheet) Snapshot() map[string]CellDelta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]CellDelta, len(s.cells))
	for k, n := range s.cells {
		out[k] = CellDelta{
			Cell:      k,
			Formula:   n.formula,
			Value:     n.val,
			Formatted: fmt.Sprintf("%.4f", n.val),
		}
	}
	return out
}

func (s *Sheet) ensureCellLocked(cell string) *cellNode {
	n, ok := s.cells[cell]
	if !ok {
		n = &cellNode{cell: cell}
		s.cells[cell] = n
	}
	return n
}

func (s *Sheet) clearDepsLocked(cell string) {
	if n, ok := s.cells[cell]; ok {
		for _, dep := range n.deps {
			if m := s.dependents[dep]; m != nil {
				delete(m, cell)
			}
		}
		n.deps = nil
	}
}

func (s *Sheet) wouldCreateCycleLocked(target string, newDeps []string) bool {
	for _, d := range newDeps {
		if d == target {
			return true
		}
		// Check if target can already reach d through existing downstream edges
		visited := make(map[string]bool)
		queue := []string{target}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			if curr == d {
				return true
			}
			if visited[curr] {
				continue
			}
			visited[curr] = true
			for next := range s.dependents[curr] {
				queue = append(queue, next)
			}
		}
	}
	return false
}

func (s *Sheet) recomputeDownstreamLocked(root string) ([]CellDelta, error) {
	// Collect reachable downstream subgraph and topological order via Kahn's algorithm
	reachable := make(map[string]bool)
	queue := []string{root}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if reachable[curr] {
			continue
		}
		reachable[curr] = true
		for dep := range s.dependents[curr] {
			queue = append(queue, dep)
		}
	}

	inDegree := make(map[string]int, len(reachable))
	for node := range reachable {
		inDegree[node] = 0
	}
	for node := range reachable {
		for dep := range s.dependents[node] {
			if reachable[dep] {
				inDegree[dep]++
			}
		}
	}

	var ready []string
	for node, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, node)
		}
	}
	sort.Strings(ready)

	var deltas []CellDelta
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		n := s.ensureCellLocked(curr)
		if n.formula != "" {
			val, err := s.evalExprLocked(strings.TrimPrefix(n.formula, "="))
			if err != nil {
				return nil, err
			}
			n.val = val
		}
		deltas = append(deltas, CellDelta{
			Cell:      curr,
			Formula:   n.formula,
			Value:     n.val,
			Formatted: fmt.Sprintf("%.4f", n.val),
		})

		var nextNodes []string
		for dep := range s.dependents[curr] {
			if reachable[dep] {
				inDegree[dep]--
				if inDegree[dep] == 0 {
					nextNodes = append(nextNodes, dep)
				}
			}
		}
		sort.Strings(nextNodes)
		ready = append(ready, nextNodes...)
	}
	return deltas, nil
}

func normalizeCellID(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

func isCellRef(tok string) bool {
	tok = strings.ToUpper(strings.TrimSpace(tok))
	if len(tok) < 2 {
		return false
	}
	i := 0
	for i < len(tok) && tok[i] >= 'A' && tok[i] <= 'Z' {
		i++
	}
	if i == 0 || i == len(tok) {
		return false
	}
	for ; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return false
		}
	}
	return true
}

func parseCellCoord(ref string) (col int, row int, ok bool) {
	ref = normalizeCellID(ref)
	if !isCellRef(ref) {
		return 0, 0, false
	}
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
	}
	r, err := strconv.Atoi(ref[i:])
	if err != nil || r <= 0 {
		return 0, 0, false
	}
	return col, r, true
}

func colToLetters(col int) string {
	var out []byte
	for col > 0 {
		col--
		out = append([]byte{byte('A' + (col % 26))}, out...)
		col /= 26
	}
	return string(out)
}

// ExpandRange expands "A1:B3" into sorted cell coordinates ["A1", "A2", "A3", "B1", "B2", "B3"].
func ExpandRange(rng string) ([]string, error) {
	parts := strings.Split(strings.ToUpper(strings.TrimSpace(rng)), ":")
	if len(parts) != 2 {
		return nil, ErrSyntax
	}
	c1, r1, ok1 := parseCellCoord(parts[0])
	c2, r2, ok2 := parseCellCoord(parts[1])
	if !ok1 || !ok2 {
		return nil, ErrSyntax
	}
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	var out []string
	for c := c1; c <= c2; c++ {
		colStr := colToLetters(c)
		for r := r1; r <= r2; r++ {
			out = append(out, fmt.Sprintf("%s%d", colStr, r))
		}
	}
	return out, nil
}

func extractDependencies(expr string) ([]string, error) {
	seen := make(map[string]struct{})
	var deps []string
	upper := strings.ToUpper(expr)
	i := 0
	for i < len(upper) {
		if unicode.IsLetter(rune(upper[i])) {
			start := i
			for i < len(upper) && (unicode.IsLetter(rune(upper[i])) || unicode.IsDigit(rune(upper[i])) || upper[i] == ':') {
				i++
			}
			tok := upper[start:i]
			// Skip function names followed by '('
			j := i
			for j < len(upper) && unicode.IsSpace(rune(upper[j])) {
				j++
			}
			if j < len(upper) && upper[j] == '(' && !strings.Contains(tok, ":") {
				continue
			}
			if strings.Contains(tok, ":") {
				cells, err := ExpandRange(tok)
				if err != nil {
					return nil, err
				}
				for _, c := range cells {
					if _, ok := seen[c]; !ok {
						seen[c] = struct{}{}
						deps = append(deps, c)
					}
				}
			} else if isCellRef(tok) {
				if _, ok := seen[tok]; !ok {
					seen[tok] = struct{}{}
					deps = append(deps, tok)
				}
			}
		} else {
			i++
		}
	}
	return deps, nil
}

type exprParser struct {
	sheet *Sheet
	src   string
	pos   int
}

func (s *Sheet) evalExprLocked(expr string) (float64, error) {
	p := &exprParser{sheet: s, src: strings.TrimSpace(expr)}
	val, err := p.parseComparison()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	if p.pos < len(p.src) {
		return 0, ErrSyntax
	}
	return val, nil
}

func (p *exprParser) skipSpaces() {
	for p.pos < len(p.src) && unicode.IsSpace(rune(p.src[p.pos])) {
		p.pos++
	}
}

func (p *exprParser) parseComparison() (float64, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	for p.pos < len(p.src) {
		op := ""
		if strings.HasPrefix(p.src[p.pos:], ">=") || strings.HasPrefix(p.src[p.pos:], "<=") || strings.HasPrefix(p.src[p.pos:], "!=") {
			op = p.src[p.pos : p.pos+2]
			p.pos += 2
		} else if p.src[p.pos] == '>' || p.src[p.pos] == '<' || p.src[p.pos] == '=' {
			op = p.src[p.pos : p.pos+1]
			p.pos++
		} else {
			break
		}
		right, err := p.parseAdditive()
		if err != nil {
			return 0, err
		}
		cond := false
		switch op {
		case ">":
			cond = left > right
		case "<":
			cond = left < right
		case ">=":
			cond = left >= right
		case "<=":
			cond = left <= right
		case "=":
			cond = math.Abs(left-right) < 1e-9
		case "!=":
			cond = math.Abs(left-right) >= 1e-9
		}
		if cond {
			left = 1
		} else {
			left = 0
		}
		p.skipSpaces()
	}
	return left, nil
}

func (p *exprParser) parseAdditive() (float64, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	for p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
		op := p.src[p.pos]
		p.pos++
		right, err := p.parseMultiplicative()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
		p.skipSpaces()
	}
	return left, nil
}

func (p *exprParser) parseMultiplicative() (float64, error) {
	left, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	p.skipSpaces()
	for p.pos < len(p.src) && (p.src[p.pos] == '*' || p.src[p.pos] == '/') {
		op := p.src[p.pos]
		p.pos++
		right, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		if op == '*' {
			left *= right
		} else {
			if right == 0 {
				return 0, ErrDivisionByZero
			}
			left /= right
		}
		p.skipSpaces()
	}
	return left, nil
}

func (p *exprParser) parseUnary() (float64, error) {
	p.skipSpaces()
	if p.pos < len(p.src) && p.src[p.pos] == '-' {
		p.pos++
		v, err := p.parseUnary()
		return -v, err
	}
	if p.pos < len(p.src) && p.src[p.pos] == '+' {
		p.pos++
		return p.parseUnary()
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (float64, error) {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return 0, ErrSyntax
	}
	if p.src[p.pos] == '(' {
		p.pos++
		val, err := p.parseComparison()
		if err != nil {
			return 0, err
		}
		p.skipSpaces()
		if p.pos >= len(p.src) || p.src[p.pos] != ')' {
			return 0, ErrSyntax
		}
		p.pos++
		return val, nil
	}
	if unicode.IsDigit(rune(p.src[p.pos])) || p.src[p.pos] == '.' {
		start := p.pos
		for p.pos < len(p.src) && (unicode.IsDigit(rune(p.src[p.pos])) || p.src[p.pos] == '.') {
			p.pos++
		}
		return strconv.ParseFloat(p.src[start:p.pos], 64)
	}
	if unicode.IsLetter(rune(p.src[p.pos])) {
		start := p.pos
		for p.pos < len(p.src) && (unicode.IsLetter(rune(p.src[p.pos])) || unicode.IsDigit(rune(p.src[p.pos]))) {
			p.pos++
		}
		ident := strings.ToUpper(p.src[start:p.pos])
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == '(' {
			return p.evalFunction(ident)
		}
		if isCellRef(ident) {
			if n, ok := p.sheet.cells[ident]; ok {
				return n.val, nil
			}
			return 0, nil
		}
	}
	return 0, ErrSyntax
}

func (p *exprParser) evalFunction(fn string) (float64, error) {
	p.pos++ // consume '('
	var args []float64
	for {
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ')' {
			p.pos++
			break
		}
		// Check if argument is a range like A1:A5
		save := p.pos
		rangeToken := p.tryReadRange()
		if rangeToken != "" {
			cells, err := ExpandRange(rangeToken)
			if err != nil {
				return 0, err
			}
			for _, c := range cells {
				if n, ok := p.sheet.cells[c]; ok {
					args = append(args, n.val)
				} else {
					args = append(args, 0)
				}
			}
		} else {
			p.pos = save
			v, err := p.parseComparison()
			if err != nil {
				return 0, err
			}
			args = append(args, v)
		}
		p.skipSpaces()
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
			continue
		}
		if p.pos < len(p.src) && p.src[p.pos] == ')' {
			p.pos++
			break
		}
		return 0, ErrSyntax
	}

	switch fn {
	case "SUM":
		sum := 0.0
		for _, v := range args {
			sum += v
		}
		return sum, nil
	case "AVG", "AVERAGE":
		if len(args) == 0 {
			return 0, nil
		}
		sum := 0.0
		for _, v := range args {
			sum += v
		}
		return sum / float64(len(args)), nil
	case "MIN":
		if len(args) == 0 {
			return 0, nil
		}
		m := args[0]
		for _, v := range args[1:] {
			if v < m {
				m = v
			}
		}
		return m, nil
	case "MAX":
		if len(args) == 0 {
			return 0, nil
		}
		m := args[0]
		for _, v := range args[1:] {
			if v > m {
				m = v
			}
		}
		return m, nil
	case "IF":
		if len(args) < 3 {
			return 0, ErrSyntax
		}
		if args[0] != 0 {
			return args[1], nil
		}
		return args[2], nil
	case "NPV":
		if len(args) < 2 {
			return 0, ErrSyntax
		}
		rate := args[0]
		npv := 0.0
		for t, cf := range args[1:] {
			npv += cf / math.Pow(1.0+rate, float64(t+1))
		}
		return npv, nil
	case "IRR":
		if len(args) < 2 {
			return 0, ErrSyntax
		}
		return computeIRR(args), nil
	case "PMT":
		if len(args) < 3 {
			return 0, ErrSyntax
		}
		rate, nper, pv := args[0], args[1], args[2]
		if nper == 0 {
			return 0, ErrDivisionByZero
		}
		if rate == 0 {
			return -pv / nper, nil
		}
		factor := math.Pow(1.0+rate, nper)
		return -(pv * rate * factor) / (factor - 1.0), nil
	default:
		return 0, fmt.Errorf("formula: unknown function %s", fn)
	}
}

func (p *exprParser) tryReadRange() string {
	p.skipSpaces()
	start := p.pos
	for p.pos < len(p.src) && (unicode.IsLetter(rune(p.src[p.pos])) || unicode.IsDigit(rune(p.src[p.pos])) || p.src[p.pos] == ':') {
		p.pos++
	}
	tok := p.src[start:p.pos]
	p.skipSpaces()
	if strings.Contains(tok, ":") && (p.pos >= len(p.src) || p.src[p.pos] == ',' || p.src[p.pos] == ')') {
		return tok
	}
	return ""
}

func computeIRR(cashflows []float64) float64 {
	r := 0.1
	for iter := 0; iter < 100; iter++ {
		f := 0.0
		df := 0.0
		for t, cf := range cashflows {
			denom := math.Pow(1.0+r, float64(t))
			f += cf / denom
			if t > 0 {
				df -= float64(t) * cf / math.Pow(1.0+r, float64(t+1))
			}
		}
		if math.Abs(f) < 1e-7 || math.Abs(df) < 1e-12 {
			break
		}
		r -= f / df
	}
	return r
}
