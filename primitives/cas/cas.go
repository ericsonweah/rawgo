// Package cas provides a zero-dependency Symbolic Computer Algebra System (CAS)
// implementing symbolic expression trees, exact symbolic differentiation, algebraic
// simplification, Taylor series expansion, and Buchberger's algorithm for canonical
// Reduced Groebner Bases of multivariate polynomial ideals using only the Go standard library.
package cas

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	ErrInvalidExpression = errors.New("cas: invalid symbolic expression")
	ErrDivisionByZero    = errors.New("cas: division by zero")
	ErrEmptyIdeal        = errors.New("cas: polynomial ideal generators must not be empty")
)

// ExprKind identifies the type of a symbolic AST node.
type ExprKind string

const (
	KindConst ExprKind = "const"
	KindVar   ExprKind = "var"
	KindAdd   ExprKind = "add"
	KindSub   ExprKind = "sub"
	KindMul   ExprKind = "mul"
	KindDiv   ExprKind = "div"
	KindPow   ExprKind = "pow"
	KindSin   ExprKind = "sin"
	KindCos   ExprKind = "cos"
	KindExp   ExprKind = "exp"
	KindLn    ExprKind = "ln"
)

// Expr is an immutable symbolic expression tree node.
type Expr struct {
	Kind  ExprKind `json:"kind"`
	Val   float64  `json:"val,omitempty"`
	Name  string   `json:"name,omitempty"`
	Left  *Expr    `json:"left,omitempty"`
	Right *Expr    `json:"right,omitempty"`
}

// Const creates a constant expression node.
func Const(v float64) *Expr { return &Expr{Kind: KindConst, Val: v} }

// Var creates a symbolic variable node.
func Var(name string) *Expr { return &Expr{Kind: KindVar, Name: name} }

// Add creates a symbolic sum node.
func Add(a, b *Expr) *Expr { return &Expr{Kind: KindAdd, Left: a, Right: b} }

// Sub creates a symbolic difference node.
func Sub(a, b *Expr) *Expr { return &Expr{Kind: KindSub, Left: a, Right: b} }

// Mul creates a symbolic product node.
func Mul(a, b *Expr) *Expr { return &Expr{Kind: KindMul, Left: a, Right: b} }

// Div creates a symbolic quotient node.
func Div(a, b *Expr) *Expr { return &Expr{Kind: KindDiv, Left: a, Right: b} }

// Pow creates a symbolic power node.
func Pow(a, b *Expr) *Expr { return &Expr{Kind: KindPow, Left: a, Right: b} }

// Sin creates a symbolic sin(u) node.
func Sin(u *Expr) *Expr { return &Expr{Kind: KindSin, Left: u} }

// Cos creates a symbolic cos(u) node.
func Cos(u *Expr) *Expr { return &Expr{Kind: KindCos, Left: u} }

// Exp creates a symbolic exp(u) node.
func Exp(u *Expr) *Expr { return &Expr{Kind: KindExp, Left: u} }

// Ln creates a symbolic ln(u) node.
func Ln(u *Expr) *Expr { return &Expr{Kind: KindLn, Left: u} }

// Eval numerically evaluates e at the given variable bindings.
func (e *Expr) Eval(env map[string]float64) (float64, error) {
	if e == nil {
		return 0, ErrInvalidExpression
	}
	switch e.Kind {
	case KindConst:
		return e.Val, nil
	case KindVar:
		v, ok := env[e.Name]
		if !ok {
			return 0, fmt.Errorf("cas: unbound variable %q", e.Name)
		}
		return v, nil
	case KindAdd:
		l, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		r, err := e.Right.Eval(env)
		return l + r, err
	case KindSub:
		l, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		r, err := e.Right.Eval(env)
		return l - r, err
	case KindMul:
		l, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		r, err := e.Right.Eval(env)
		return l * r, err
	case KindDiv:
		l, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		r, err := e.Right.Eval(env)
		if err != nil {
			return 0, err
		}
		if math.Abs(r) < 1e-15 {
			return 0, ErrDivisionByZero
		}
		return l / r, nil
	case KindPow:
		l, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		r, err := e.Right.Eval(env)
		return math.Pow(l, r), err
	case KindSin:
		u, err := e.Left.Eval(env)
		return math.Sin(u), err
	case KindCos:
		u, err := e.Left.Eval(env)
		return math.Cos(u), err
	case KindExp:
		u, err := e.Left.Eval(env)
		return math.Exp(u), err
	case KindLn:
		u, err := e.Left.Eval(env)
		if err != nil {
			return 0, err
		}
		if u <= 0 {
			return 0, ErrInvalidExpression
		}
		return math.Log(u), nil
	default:
		return 0, ErrInvalidExpression
	}
}

// Equal returns true if two symbolic expressions are structurally identical.
func Equal(a, b *Expr) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case KindConst:
		return math.Abs(a.Val-b.Val) < 1e-12
	case KindVar:
		return a.Name == b.Name
	case KindSin, KindCos, KindExp, KindLn:
		return Equal(a.Left, b.Left)
	default:
		return Equal(a.Left, b.Left) && Equal(a.Right, b.Right)
	}
}

// Simplify performs bottom-up algebraic simplification and constant folding on e.
func Simplify(e *Expr) *Expr {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case KindConst, KindVar:
		return e
	case KindSin:
		u := Simplify(e.Left)
		if u.Kind == KindConst {
			return Const(math.Sin(u.Val))
		}
		return Sin(u)
	case KindCos:
		u := Simplify(e.Left)
		if u.Kind == KindConst {
			return Const(math.Cos(u.Val))
		}
		return Cos(u)
	case KindExp:
		u := Simplify(e.Left)
		if u.Kind == KindConst {
			return Const(math.Exp(u.Val))
		}
		if u.Kind == KindLn {
			return u.Left
		}
		return Exp(u)
	case KindLn:
		u := Simplify(e.Left)
		if u.Kind == KindConst && u.Val > 0 {
			return Const(math.Log(u.Val))
		}
		if u.Kind == KindExp {
			return u.Left
		}
		return Ln(u)
	case KindAdd:
		l := Simplify(e.Left)
		r := Simplify(e.Right)
		if l.Kind == KindConst && r.Kind == KindConst {
			return Const(l.Val + r.Val)
		}
		if l.Kind == KindConst && math.Abs(l.Val) < 1e-12 {
			return r
		}
		if r.Kind == KindConst && math.Abs(r.Val) < 1e-12 {
			return l
		}
		if Equal(l, r) {
			return Simplify(Mul(Const(2), l))
		}
		return Add(l, r)
	case KindSub:
		l := Simplify(e.Left)
		r := Simplify(e.Right)
		if l.Kind == KindConst && r.Kind == KindConst {
			return Const(l.Val - r.Val)
		}
		if r.Kind == KindConst && math.Abs(r.Val) < 1e-12 {
			return l
		}
		if Equal(l, r) {
			return Const(0)
		}
		return Sub(l, r)
	case KindMul:
		l := Simplify(e.Left)
		r := Simplify(e.Right)
		if l.Kind == KindConst && r.Kind == KindConst {
			return Const(l.Val * r.Val)
		}
		if (l.Kind == KindConst && math.Abs(l.Val) < 1e-12) || (r.Kind == KindConst && math.Abs(r.Val) < 1e-12) {
			return Const(0)
		}
		if l.Kind == KindConst && math.Abs(l.Val-1.0) < 1e-12 {
			return r
		}
		if r.Kind == KindConst && math.Abs(r.Val-1.0) < 1e-12 {
			return l
		}
		return Mul(l, r)
	case KindDiv:
		l := Simplify(e.Left)
		r := Simplify(e.Right)
		if l.Kind == KindConst && math.Abs(l.Val) < 1e-12 {
			return Const(0)
		}
		if r.Kind == KindConst && math.Abs(r.Val-1.0) < 1e-12 {
			return l
		}
		if l.Kind == KindConst && r.Kind == KindConst && math.Abs(r.Val) > 1e-12 {
			return Const(l.Val / r.Val)
		}
		if Equal(l, r) {
			return Const(1)
		}
		return Div(l, r)
	case KindPow:
		l := Simplify(e.Left)
		r := Simplify(e.Right)
		if r.Kind == KindConst && math.Abs(r.Val) < 1e-12 {
			return Const(1)
		}
		if r.Kind == KindConst && math.Abs(r.Val-1.0) < 1e-12 {
			return l
		}
		if l.Kind == KindConst && r.Kind == KindConst {
			return Const(math.Pow(l.Val, r.Val))
		}
		return Pow(l, r)
	default:
		return e
	}
}

// Diff computes the exact symbolic derivative d(e)/d(varName) and simplifies the result.
func Diff(e *Expr, varName string) *Expr {
	if e == nil {
		return Const(0)
	}
	var raw *Expr
	switch e.Kind {
	case KindConst:
		raw = Const(0)
	case KindVar:
		if e.Name == varName {
			raw = Const(1)
		} else {
			raw = Const(0)
		}
	case KindAdd:
		raw = Add(Diff(e.Left, varName), Diff(e.Right, varName))
	case KindSub:
		raw = Sub(Diff(e.Left, varName), Diff(e.Right, varName))
	case KindMul:
		raw = Add(Mul(Diff(e.Left, varName), e.Right), Mul(e.Left, Diff(e.Right, varName)))
	case KindDiv:
		num := Sub(Mul(Diff(e.Left, varName), e.Right), Mul(e.Left, Diff(e.Right, varName)))
		den := Pow(e.Right, Const(2))
		raw = Div(num, den)
	case KindPow:
		if e.Right.Kind == KindConst {
			n := e.Right.Val
			raw = Mul(Mul(Const(n), Pow(e.Left, Const(n-1))), Diff(e.Left, varName))
		} else {
			// d/dx (u^v) = u^v * (v' * ln(u) + v * u' / u)
			term1 := Mul(Diff(e.Right, varName), Ln(e.Left))
			term2 := Div(Mul(e.Right, Diff(e.Left, varName)), e.Left)
			raw = Mul(e, Add(term1, term2))
		}
	case KindSin:
		raw = Mul(Cos(e.Left), Diff(e.Left, varName))
	case KindCos:
		raw = Sub(Const(0), Mul(Sin(e.Left), Diff(e.Left, varName)))
	case KindExp:
		raw = Mul(Exp(e.Left), Diff(e.Left, varName))
	case KindLn:
		raw = Div(Diff(e.Left, varName), e.Left)
	default:
		raw = Const(0)
	}
	return Simplify(raw)
}

// String formats e as an infix mathematical string.
func (e *Expr) String() string {
	if e == nil {
		return "0"
	}
	switch e.Kind {
	case KindConst:
		if math.Abs(e.Val-math.Round(e.Val)) < 1e-9 {
			return strconv.FormatInt(int64(math.Round(e.Val)), 10)
		}
		return strconv.FormatFloat(e.Val, 'g', 6, 64)
	case KindVar:
		return e.Name
	case KindAdd:
		return "(" + e.Left.String() + " + " + e.Right.String() + ")"
	case KindSub:
		return "(" + e.Left.String() + " - " + e.Right.String() + ")"
	case KindMul:
		return "(" + e.Left.String() + " * " + e.Right.String() + ")"
	case KindDiv:
		return "(" + e.Left.String() + " / " + e.Right.String() + ")"
	case KindPow:
		return "(" + e.Left.String() + "^" + e.Right.String() + ")"
	case KindSin, KindCos, KindExp, KindLn:
		return string(e.Kind) + "(" + e.Left.String() + ")"
	default:
		return "?"
	}
}

// TaylorCoefficients computes the Taylor polynomial coefficients [c_0, c_1, ..., c_order]
// of e around varName = center where c_k = f^{(k)}(center) / k!.
func TaylorCoefficients(e *Expr, varName string, center float64, order int) ([]float64, error) {
	if order < 0 {
		return nil, ErrInvalidExpression
	}
	coeffs := make([]float64, order+1)
	cur := Simplify(e)
	fact := 1.0
	env := map[string]float64{varName: center}
	for k := 0; k <= order; k++ {
		if k > 1 {
			fact *= float64(k)
		}
		val, err := cur.Eval(env)
		if err != nil {
			return nil, err
		}
		coeffs[k] = val / fact
		if k < order {
			cur = Diff(cur, varName)
		}
	}
	return coeffs, nil
}

// --- Multivariate Polynomials & Buchberger's Reduced Groebner Basis ---

// Term represents c * x_0^{e_0} * ... * x_{n-1}^{e_{n-1}}.
type Term struct {
	Coeff     float64 `json:"coeff"`
	Exponents []int   `json:"exponents"`
}

// MultiPoly represents a sparse multivariate polynomial in Lexicographic monomial order.
type MultiPoly struct {
	NumVars int    `json:"num_vars"`
	Terms   []Term `json:"terms"`
}

func compareMonomialLex(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func cloneExponents(e []int) []int {
	out := make([]int, len(e))
	copy(out, e)
	return out
}

// NewMultiPoly normalizes terms in descending Lexicographic order and combines like monomials.
func NewMultiPoly(numVars int, terms []Term) MultiPoly {
	cleaned := make([]Term, 0, len(terms))
	for _, t := range terms {
		if math.Abs(t.Coeff) <= 1e-10 {
			continue
		}
		exp := make([]int, numVars)
		copy(exp, t.Exponents)
		cleaned = append(cleaned, Term{Coeff: t.Coeff, Exponents: exp})
	}
	sort.Slice(cleaned, func(i, j int) bool {
		return compareMonomialLex(cleaned[i].Exponents, cleaned[j].Exponents) > 0
	})

	var merged []Term
	for _, t := range cleaned {
		if len(merged) > 0 && compareMonomialLex(merged[len(merged)-1].Exponents, t.Exponents) == 0 {
			merged[len(merged)-1].Coeff += t.Coeff
			if math.Abs(merged[len(merged)-1].Coeff) <= 1e-10 {
				merged = merged[:len(merged)-1]
			}
		} else {
			merged = append(merged, t)
		}
	}
	return MultiPoly{NumVars: numVars, Terms: merged}
}

// IsZero reports whether p has no non-zero terms.
func (p MultiPoly) IsZero() bool { return len(p.Terms) == 0 }

// Add returns p + q.
func (p MultiPoly) Add(q MultiPoly) MultiPoly {
	all := make([]Term, 0, len(p.Terms)+len(q.Terms))
	all = append(all, p.Terms...)
	all = append(all, q.Terms...)
	return NewMultiPoly(p.NumVars, all)
}

// Sub returns p - q.
func (p MultiPoly) Sub(q MultiPoly) MultiPoly {
	all := make([]Term, 0, len(p.Terms)+len(q.Terms))
	all = append(all, p.Terms...)
	for _, t := range q.Terms {
		all = append(all, Term{Coeff: -t.Coeff, Exponents: cloneExponents(t.Exponents)})
	}
	return NewMultiPoly(p.NumVars, all)
}

// MulTerm multiplies p by a single term.
func (p MultiPoly) MulTerm(m Term) MultiPoly {
	if math.Abs(m.Coeff) <= 1e-10 || p.IsZero() {
		return MultiPoly{NumVars: p.NumVars}
	}
	terms := make([]Term, len(p.Terms))
	for i, t := range p.Terms {
		exp := make([]int, p.NumVars)
		for k := 0; k < p.NumVars; k++ {
			exp[k] = t.Exponents[k] + m.Exponents[k]
		}
		terms[i] = Term{Coeff: t.Coeff * m.Coeff, Exponents: exp}
	}
	return NewMultiPoly(p.NumVars, terms)
}

// Monic scales p so its leading coefficient is 1.
func (p MultiPoly) Monic() MultiPoly {
	if p.IsZero() {
		return p
	}
	lc := p.Terms[0].Coeff
	terms := make([]Term, len(p.Terms))
	for i, t := range p.Terms {
		terms[i] = Term{Coeff: t.Coeff / lc, Exponents: cloneExponents(t.Exponents)}
	}
	return NewMultiPoly(p.NumVars, terms)
}

func monomialDivides(divisor, target []int) bool {
	for i := range divisor {
		if divisor[i] > target[i] {
			return false
		}
	}
	return true
}

func monomialQuotient(target, divisor []int) []int {
	out := make([]int, len(target))
	for i := range target {
		out[i] = target[i] - divisor[i]
	}
	return out
}

// SPolynomial computes S(f, g) = (lcm(LM(f), LM(g))/LT(f))*f - (lcm(LM(f), LM(g))/LT(g))*g.
func SPolynomial(f, g MultiPoly) MultiPoly {
	if f.IsZero() || g.IsZero() {
		return MultiPoly{NumVars: f.NumVars}
	}
	ltF := f.Terms[0]
	ltG := g.Terms[0]
	lcm := make([]int, f.NumVars)
	for i := 0; i < f.NumVars; i++ {
		if ltF.Exponents[i] > ltG.Exponents[i] {
			lcm[i] = ltF.Exponents[i]
		} else {
			lcm[i] = ltG.Exponents[i]
		}
	}
	termF := Term{
		Coeff:     1.0 / ltF.Coeff,
		Exponents: monomialQuotient(lcm, ltF.Exponents),
	}
	termG := Term{
		Coeff:     1.0 / ltG.Coeff,
		Exponents: monomialQuotient(lcm, ltG.Exponents),
	}
	return f.MulTerm(termF).Sub(g.MulTerm(termG))
}

// ReduceModulo computes the multivariate division remainder of f modulo the ordered polynomial list G.
func ReduceModulo(f MultiPoly, basis []MultiPoly) MultiPoly {
	p := f
	var remainderTerms []Term
	for !p.IsZero() {
		ltP := p.Terms[0]
		divided := false
		for _, g := range basis {
			if g.IsZero() {
				continue
			}
			ltG := g.Terms[0]
			if monomialDivides(ltG.Exponents, ltP.Exponents) {
				qTerm := Term{
					Coeff:     ltP.Coeff / ltG.Coeff,
					Exponents: monomialQuotient(ltP.Exponents, ltG.Exponents),
				}
				p = p.Sub(g.MulTerm(qTerm))
				divided = true
				break
			}
		}
		if !divided {
			remainderTerms = append(remainderTerms, ltP)
			p = NewMultiPoly(p.NumVars, p.Terms[1:])
		}
	}
	return NewMultiPoly(f.NumVars, remainderTerms)
}

// ComputeReducedGroebnerBasis computes the canonical monic Reduced Groebner Basis of the ideal
// generated by generators using Buchberger's algorithm and auto-reduction.
func ComputeReducedGroebnerBasis(generators []MultiPoly) ([]MultiPoly, error) {
	var basis []MultiPoly
	numVars := 0
	for _, g := range generators {
		if g.NumVars > numVars {
			numVars = g.NumVars
		}
		if !g.IsZero() {
			basis = append(basis, g.Monic())
		}
	}
	if len(basis) == 0 {
		return nil, ErrEmptyIdeal
	}

	type pair struct{ i, j int }
	var pairs []pair
	for i := 0; i < len(basis); i++ {
		for j := i + 1; j < len(basis); j++ {
			pairs = append(pairs, pair{i, j})
		}
	}

	for len(pairs) > 0 {
		pr := pairs[0]
		pairs = pairs[1:]
		sp := SPolynomial(basis[pr.i], basis[pr.j])
		rem := ReduceModulo(sp, basis)
		if !rem.IsZero() {
			monicRem := rem.Monic()
			newIdx := len(basis)
			basis = append(basis, monicRem)
			for i := 0; i < newIdx; i++ {
				pairs = append(pairs, pair{i, newIdx})
			}
		}
	}

	// Minimal Groebner basis: eliminate any generator whose leading monomial is divisible by another's
	keep := make([]bool, len(basis))
	for i := range keep {
		keep[i] = true
	}
	for i := 0; i < len(basis); i++ {
		if !keep[i] {
			continue
		}
		for j := 0; j < len(basis); j++ {
			if i == j || !keep[j] {
				continue
			}
			if monomialDivides(basis[j].Terms[0].Exponents, basis[i].Terms[0].Exponents) {
				keep[i] = false
				break
			}
		}
	}

	var minimal []MultiPoly
	for i, g := range basis {
		if keep[i] {
			minimal = append(minimal, g.Monic())
		}
	}

	// Auto-reduce each generator modulo all other generators
	reduced := make([]MultiPoly, len(minimal))
	for i := range minimal {
		var others []MultiPoly
		for j := range minimal {
			if i != j {
				others = append(others, minimal[j])
			}
		}
		reduced[i] = ReduceModulo(minimal[i], others).Monic()
	}

	// Sort canonically by leading monomial ascending
	sort.Slice(reduced, func(a, b int) bool {
		return compareMonomialLex(reduced[a].Terms[0].Exponents, reduced[b].Terms[0].Exponents) < 0
	})
	return reduced, nil
}

// IdealContains returns true iff poly belongs to the polynomial ideal represented by groebnerBasis.
func IdealContains(groebnerBasis []MultiPoly, poly MultiPoly) bool {
	rem := ReduceModulo(poly, groebnerBasis)
	return rem.IsZero()
}

// FormatMultiPoly renders p using the supplied variable names (e.g. ["x", "y"]).
func FormatMultiPoly(p MultiPoly, varNames []string) string {
	if p.IsZero() {
		return "0"
	}
	var parts []string
	for _, t := range p.Terms {
		var factors []string
		if math.Abs(math.Abs(t.Coeff)-1.0) > 1e-9 {
			factors = append(factors, strconv.FormatFloat(t.Coeff, 'g', 6, 64))
		} else if t.Coeff < 0 {
			factors = append(factors, "-1")
		}
		for i, exp := range t.Exponents {
			if exp == 1 {
				factors = append(factors, varNames[i])
			} else if exp > 1 {
				factors = append(factors, fmt.Sprintf("%s^%d", varNames[i], exp))
			}
		}
		if len(factors) == 0 {
			factors = append(factors, strconv.FormatFloat(t.Coeff, 'g', 6, 64))
		}
		parts = append(parts, strings.Join(factors, "*"))
	}
	return strings.Join(parts, " + ")
}
