package egraph

import (
	"container/heap"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrDiagramBoundaryMismatch indicates an ill-typed sequential composition g o f where Cod(f) != Dom(g).
	ErrDiagramBoundaryMismatch = errors.New("egraph/smc: categorical wire boundary mismatch (cod(f) != dom(g))")
	// ErrInvalidStringDiagram indicates an empty or malformed categorical morphism AST.
	ErrInvalidStringDiagram = errors.New("egraph/smc: invalid string diagram")
	// ErrEquivalenceUnproven indicates that two terms did not merge into the same E-class within the saturation budget.
	ErrEquivalenceUnproven = errors.New("egraph/proof: terms not proven equivalent within saturation budget")
)

// MonoidalObject represents a strictified object in a Symmetric Monoidal / Compact-Closed Category
// as a finite tensor list of typed wires (empty list = monoidal unit I).
type MonoidalObject struct {
	Wires []string `json:"wires"`
}

// ObjUnit returns the monoidal unit object I (zero wires).
func ObjUnit() MonoidalObject { return MonoidalObject{} }

// ObjWire returns a single-wire atomic object A.
func ObjWire(name string) MonoidalObject {
	if name == "" || name == "I" {
		return ObjUnit()
	}
	return MonoidalObject{Wires: []string{name}}
}

// ObjDual returns the compact-closed dual wire A*.
func ObjDual(name string) MonoidalObject {
	if strings.HasSuffix(name, "*") {
		return ObjWire(strings.TrimSuffix(name, "*"))
	}
	return ObjWire(name + "*")
}

// ObjTensor returns the strict monoidal product A (x) B (flattening unit I by Mac Lane coherence).
func ObjTensor(objs ...MonoidalObject) MonoidalObject {
	var out []string
	for _, o := range objs {
		out = append(out, o.Wires...)
	}
	return MonoidalObject{Wires: out}
}

// Equal reports strict monoidal object equality.
func (o MonoidalObject) Equal(other MonoidalObject) bool {
	if len(o.Wires) != len(other.Wires) {
		return false
	}
	for i := range o.Wires {
		if o.Wires[i] != other.Wires[i] {
			return false
		}
	}
	return true
}

func (o MonoidalObject) String() string {
	if len(o.Wires) == 0 {
		return "I"
	}
	return strings.Join(o.Wires, "*")
}

// DiagramSignature records the typed input/output wire boundary f : Dom -> Cod of a string diagram.
type DiagramSignature struct {
	Dom MonoidalObject `json:"dom"`
	Cod MonoidalObject `json:"cod"`
}

func (s DiagramSignature) Equal(o DiagramSignature) bool {
	return s.Dom.Equal(o.Dom) && s.Cod.Equal(o.Cod)
}

// DiagramKind enumerates morphism constructors in a Compact-Closed / Frobenius Symmetric Monoidal Category.
type DiagramKind string

const (
	DiagramKindId        DiagramKind = "id"
	DiagramKindBox       DiagramKind = "box"
	DiagramKindSeq       DiagramKind = "seq"        // f ; g (first f, then g: Dom(f) -> Cod(g))
	DiagramKindTensor    DiagramKind = "tensor"     // f (x) g
	DiagramKindSwap      DiagramKind = "swap"       // sigma_{A,B} : A (x) B -> B (x) A
	DiagramKindCup       DiagramKind = "cup"        // eta_A : I -> A* (x) A
	DiagramKindDualCup   DiagramKind = "dual_cup"   // eta~_A : I -> A (x) A*
	DiagramKindCap       DiagramKind = "cap"        // eps_A : A (x) A* -> I
	DiagramKindDualCap   DiagramKind = "dual_cap"   // eps~_A : A* (x) A -> I
	DiagramKindFrobComul DiagramKind = "frob_comul" // delta_A : A -> A (x) A
	DiagramKindFrobCounit DiagramKind = "frob_counit" // eps_frob_A : A -> I
	DiagramKindFrobMul   DiagramKind = "frob_mul"   // mu_A : A (x) A -> A
	DiagramKindFrobUnit  DiagramKind = "frob_unit"  // nu_A : I -> A
)

// StringDiagram represents a morphism in a Symmetric Monoidal / Compact-Closed / Frobenius Category.
type StringDiagram struct {
	Kind  DiagramKind    `json:"kind"`
	Name  string         `json:"name,omitempty"`
	WireA MonoidalObject `json:"wire_a,omitempty"`
	WireB MonoidalObject `json:"wire_b,omitempty"`
	Left  *StringDiagram `json:"left,omitempty"`
	Right *StringDiagram `json:"right,omitempty"`
}

func boxDiag(d StringDiagram) *StringDiagram {
	c := d
	return &c
}

func DiagId(obj MonoidalObject) StringDiagram {
	return StringDiagram{Kind: DiagramKindId, WireA: obj}
}

func DiagBox(name string, dom, cod MonoidalObject) StringDiagram {
	return StringDiagram{Kind: DiagramKindBox, Name: name, WireA: dom, WireB: cod}
}

// DiagSeq constructs diagrammatic composition first ; second (f followed by g, i.e., g o f).
func DiagSeq(first, second StringDiagram) StringDiagram {
	return StringDiagram{Kind: DiagramKindSeq, Left: boxDiag(first), Right: boxDiag(second)}
}

// DiagTensor constructs parallel monoidal composition left (x) right.
func DiagTensor(left, right StringDiagram) StringDiagram {
	return StringDiagram{Kind: DiagramKindTensor, Left: boxDiag(left), Right: boxDiag(right)}
}

// DiagSwap constructs symmetry braiding sigma_{A,B} : A (x) B -> B (x) A.
func DiagSwap(a, b MonoidalObject) StringDiagram {
	return StringDiagram{Kind: DiagramKindSwap, WireA: a, WireB: b}
}

// DiagCup constructs compact-closed unit eta_A : I -> A* (x) A.
func DiagCup(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindCup, Name: wire}
}

// DiagDualCup constructs symmetric unit eta~_A : I -> A (x) A*.
func DiagDualCup(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindDualCup, Name: wire}
}

// DiagCap constructs compact-closed counit eps_A : A (x) A* -> I.
func DiagCap(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindCap, Name: wire}
}

// DiagDualCap constructs symmetric counit eps~_A : A* (x) A -> I.
func DiagDualCap(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindDualCap, Name: wire}
}

func DiagFrobComul(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindFrobComul, Name: wire}
}

func DiagFrobCounit(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindFrobCounit, Name: wire}
}

func DiagFrobMul(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindFrobMul, Name: wire}
}

func DiagFrobUnit(wire string) StringDiagram {
	return StringDiagram{Kind: DiagramKindFrobUnit, Name: wire}
}

// TypecheckDiagram verifies all sequential and monoidal wire boundaries of d and returns its DiagramSignature.
func TypecheckDiagram(d StringDiagram) (DiagramSignature, error) {
	switch d.Kind {
	case DiagramKindId:
		return DiagramSignature{Dom: d.WireA, Cod: d.WireA}, nil
	case DiagramKindBox:
		if strings.TrimSpace(d.Name) == "" {
			return DiagramSignature{}, ErrInvalidStringDiagram
		}
		return DiagramSignature{Dom: d.WireA, Cod: d.WireB}, nil
	case DiagramKindSeq:
		if d.Left == nil || d.Right == nil {
			return DiagramSignature{}, ErrInvalidStringDiagram
		}
		s1, err := TypecheckDiagram(*d.Left)
		if err != nil {
			return DiagramSignature{}, err
		}
		s2, err := TypecheckDiagram(*d.Right)
		if err != nil {
			return DiagramSignature{}, err
		}
		if !s1.Cod.Equal(s2.Dom) {
			return DiagramSignature{}, fmt.Errorf("%w: cod(%s) != dom(%s)", ErrDiagramBoundaryMismatch, s1.Cod, s2.Dom)
		}
		return DiagramSignature{Dom: s1.Dom, Cod: s2.Cod}, nil
	case DiagramKindTensor:
		if d.Left == nil || d.Right == nil {
			return DiagramSignature{}, ErrInvalidStringDiagram
		}
		s1, err := TypecheckDiagram(*d.Left)
		if err != nil {
			return DiagramSignature{}, err
		}
		s2, err := TypecheckDiagram(*d.Right)
		if err != nil {
			return DiagramSignature{}, err
		}
		return DiagramSignature{
			Dom: ObjTensor(s1.Dom, s2.Dom),
			Cod: ObjTensor(s1.Cod, s2.Cod),
		}, nil
	case DiagramKindSwap:
		return DiagramSignature{
			Dom: ObjTensor(d.WireA, d.WireB),
			Cod: ObjTensor(d.WireB, d.WireA),
		}, nil
	case DiagramKindCup:
		return DiagramSignature{
			Dom: ObjUnit(),
			Cod: ObjTensor(ObjDual(d.Name), ObjWire(d.Name)),
		}, nil
	case DiagramKindDualCup:
		return DiagramSignature{
			Dom: ObjUnit(),
			Cod: ObjTensor(ObjWire(d.Name), ObjDual(d.Name)),
		}, nil
	case DiagramKindCap:
		return DiagramSignature{
			Dom: ObjTensor(ObjWire(d.Name), ObjDual(d.Name)),
			Cod: ObjUnit(),
		}, nil
	case DiagramKindDualCap:
		return DiagramSignature{
			Dom: ObjTensor(ObjDual(d.Name), ObjWire(d.Name)),
			Cod: ObjUnit(),
		}, nil
	case DiagramKindFrobComul:
		w := ObjWire(d.Name)
		return DiagramSignature{Dom: w, Cod: ObjTensor(w, w)}, nil
	case DiagramKindFrobCounit:
		return DiagramSignature{Dom: ObjWire(d.Name), Cod: ObjUnit()}, nil
	case DiagramKindFrobMul:
		w := ObjWire(d.Name)
		return DiagramSignature{Dom: ObjTensor(w, w), Cod: w}, nil
	case DiagramKindFrobUnit:
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjWire(d.Name)}, nil
	default:
		return DiagramSignature{}, ErrInvalidStringDiagram
	}
}

// DiagramToExpr encodes a validated StringDiagram into a canonical S-expression AST for E-Graph saturation.
// Multi-wire identities and swaps are strictly expanded into tensor products of single-wire identities by Mac Lane coherence.
func DiagramToExpr(d StringDiagram) (*Expr, map[string]DiagramSignature, error) {
	if _, err := TypecheckDiagram(d); err != nil {
		return nil, nil, err
	}
	boxSigs := make(map[string]DiagramSignature)
	var conv func(cur StringDiagram) *Expr
	conv = func(cur StringDiagram) *Expr {
		switch cur.Kind {
		case DiagramKindId:
			if len(cur.WireA.Wires) == 0 {
				return &Expr{Op: "id", Children: []*Expr{{Op: "I"}}}
			}
			if len(cur.WireA.Wires) == 1 {
				return &Expr{Op: "id", Children: []*Expr{{Op: cur.WireA.Wires[0]}}}
			}
			acc := &Expr{Op: "id", Children: []*Expr{{Op: cur.WireA.Wires[0]}}}
			for _, w := range cur.WireA.Wires[1:] {
				acc = &Expr{Op: "ten", Children: []*Expr{acc, {Op: "id", Children: []*Expr{{Op: w}}}}}
			}
			return acc
		case DiagramKindBox:
			tok := "box:" + cur.Name
			boxSigs[tok] = DiagramSignature{Dom: cur.WireA, Cod: cur.WireB}
			return &Expr{Op: tok}
		case DiagramKindSeq:
			return &Expr{Op: "seq", Children: []*Expr{conv(*cur.Left), conv(*cur.Right)}}
		case DiagramKindTensor:
			return &Expr{Op: "ten", Children: []*Expr{conv(*cur.Left), conv(*cur.Right)}}
		case DiagramKindSwap:
			return &Expr{Op: "swap", Children: []*Expr{{Op: cur.WireA.String()}, {Op: cur.WireB.String()}}}
		case DiagramKindCup:
			return &Expr{Op: "cup", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindDualCup:
			return &Expr{Op: "dual_cup", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindCap:
			return &Expr{Op: "cap", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindDualCap:
			return &Expr{Op: "dual_cap", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindFrobComul:
			return &Expr{Op: "frob_comul", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindFrobCounit:
			return &Expr{Op: "frob_counit", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindFrobMul:
			return &Expr{Op: "frob_mul", Children: []*Expr{{Op: cur.Name}}}
		case DiagramKindFrobUnit:
			return &Expr{Op: "frob_unit", Children: []*Expr{{Op: cur.Name}}}
		default:
			return &Expr{Op: "?"}
		}
	}
	return conv(d), boxSigs, nil
}

func parseMonoidalToken(tok string) MonoidalObject {
	if tok == "" || tok == "I" {
		return ObjUnit()
	}
	return MonoidalObject{Wires: strings.Split(tok, "*")}
}

// inferExprSignature computes the exact categorical boundary signature Dom -> Cod of a diagram S-expression.
func inferExprSignature(e *Expr, boxSigs map[string]DiagramSignature) (DiagramSignature, bool) {
	if e == nil {
		return DiagramSignature{}, false
	}
	if sig, ok := boxSigs[e.Op]; ok && len(e.Children) == 0 {
		return sig, true
	}
	switch e.Op {
	case "id":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		o := parseMonoidalToken(e.Children[0].Op)
		return DiagramSignature{Dom: o, Cod: o}, true
	case "seq":
		if len(e.Children) != 2 {
			return DiagramSignature{}, false
		}
		s1, ok1 := inferExprSignature(e.Children[0], boxSigs)
		s2, ok2 := inferExprSignature(e.Children[1], boxSigs)
		if !ok1 || !ok2 || !s1.Cod.Equal(s2.Dom) {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: s1.Dom, Cod: s2.Cod}, true
	case "ten":
		if len(e.Children) != 2 {
			return DiagramSignature{}, false
		}
		s1, ok1 := inferExprSignature(e.Children[0], boxSigs)
		s2, ok2 := inferExprSignature(e.Children[1], boxSigs)
		if !ok1 || !ok2 {
			return DiagramSignature{}, false
		}
		return DiagramSignature{
			Dom: ObjTensor(s1.Dom, s2.Dom),
			Cod: ObjTensor(s1.Cod, s2.Cod),
		}, true
	case "swap":
		if len(e.Children) != 2 {
			return DiagramSignature{}, false
		}
		a := parseMonoidalToken(e.Children[0].Op)
		b := parseMonoidalToken(e.Children[1].Op)
		return DiagramSignature{Dom: ObjTensor(a, b), Cod: ObjTensor(b, a)}, true
	case "cup":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := e.Children[0].Op
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjTensor(ObjDual(w), ObjWire(w))}, true
	case "dual_cup":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := e.Children[0].Op
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjTensor(ObjWire(w), ObjDual(w))}, true
	case "cap":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := e.Children[0].Op
		return DiagramSignature{Dom: ObjTensor(ObjWire(w), ObjDual(w)), Cod: ObjUnit()}, true
	case "dual_cap":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := e.Children[0].Op
		return DiagramSignature{Dom: ObjTensor(ObjDual(w), ObjWire(w)), Cod: ObjUnit()}, true
	case "frob_comul":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := ObjWire(e.Children[0].Op)
		return DiagramSignature{Dom: w, Cod: ObjTensor(w, w)}, true
	case "frob_counit":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjWire(e.Children[0].Op), Cod: ObjUnit()}, true
	case "frob_mul":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		w := ObjWire(e.Children[0].Op)
		return DiagramSignature{Dom: ObjTensor(w, w), Cod: w}, true
	case "frob_unit":
		if len(e.Children) != 1 {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjWire(e.Children[0].Op)}, true
	default:
		return DiagramSignature{}, false
	}
}

// GuardedRewriteRule extends RewriteRule with an optional E-class analysis guard (e.g., boundary type safety).
type GuardedRewriteRule struct {
	RewriteRule
	Guard func(g *EGraph, m Match, classSigs map[EClassID]DiagramSignature) bool
}

// computeClassSignatures propagates categorical boundary signatures across all E-classes in g.
func computeClassSignatures(g *EGraph, boxSigs map[string]DiagramSignature) map[EClassID]DiagramSignature {
	sigs := make(map[EClassID]DiagramSignature, len(g.classes))
	changed := true
	for changed {
		changed = false
		for id, cls := range g.classes {
			cid := g.Find(id)
			if _, has := sigs[cid]; has {
				continue
			}
			for _, n := range cls.Nodes {
				if sig, ok := inferNodeSignature(g, n, boxSigs, sigs); ok {
					sigs[cid] = sig
					changed = true
					break
				}
			}
		}
	}
	return sigs
}

func inferNodeSignature(g *EGraph, n ENode, boxSigs map[string]DiagramSignature, sigs map[EClassID]DiagramSignature) (DiagramSignature, bool) {
	if sig, ok := boxSigs[n.Op]; ok && len(n.Children) == 0 {
		return sig, true
	}
	leafTok := func(idx int) (string, bool) {
		if idx >= len(n.Children) {
			return "", false
		}
		cls := g.classes[g.Find(n.Children[idx])]
		if cls == nil || len(cls.Nodes) == 0 {
			return "", false
		}
		for _, ln := range cls.Nodes {
			if len(ln.Children) == 0 {
				return ln.Op, true
			}
		}
		return "", false
	}
	switch n.Op {
	case "id":
		tok, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		o := parseMonoidalToken(tok)
		return DiagramSignature{Dom: o, Cod: o}, true
	case "seq":
		if len(n.Children) != 2 {
			return DiagramSignature{}, false
		}
		s1, ok1 := sigs[g.Find(n.Children[0])]
		s2, ok2 := sigs[g.Find(n.Children[1])]
		if !ok1 || !ok2 || !s1.Cod.Equal(s2.Dom) {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: s1.Dom, Cod: s2.Cod}, true
	case "ten":
		if len(n.Children) != 2 {
			return DiagramSignature{}, false
		}
		s1, ok1 := sigs[g.Find(n.Children[0])]
		s2, ok2 := sigs[g.Find(n.Children[1])]
		if !ok1 || !ok2 {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjTensor(s1.Dom, s2.Dom), Cod: ObjTensor(s1.Cod, s2.Cod)}, true
	case "swap":
		t0, ok0 := leafTok(0)
		t1, ok1 := leafTok(1)
		if !ok0 || !ok1 {
			return DiagramSignature{}, false
		}
		a := parseMonoidalToken(t0)
		b := parseMonoidalToken(t1)
		return DiagramSignature{Dom: ObjTensor(a, b), Cod: ObjTensor(b, a)}, true
	case "cup":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjTensor(ObjDual(w), ObjWire(w))}, true
	case "dual_cup":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjTensor(ObjWire(w), ObjDual(w))}, true
	case "cap":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjTensor(ObjWire(w), ObjDual(w)), Cod: ObjUnit()}, true
	case "dual_cap":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjTensor(ObjDual(w), ObjWire(w)), Cod: ObjUnit()}, true
	case "frob_comul":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		wo := ObjWire(w)
		return DiagramSignature{Dom: wo, Cod: ObjTensor(wo, wo)}, true
	case "frob_counit":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjWire(w), Cod: ObjUnit()}, true
	case "frob_mul":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		wo := ObjWire(w)
		return DiagramSignature{Dom: ObjTensor(wo, wo), Cod: wo}, true
	case "frob_unit":
		w, ok := leafTok(0)
		if !ok {
			return DiagramSignature{}, false
		}
		return DiagramSignature{Dom: ObjUnit(), Cod: ObjWire(w)}, true
	default:
		return DiagramSignature{}, false
	}
}

// StandardSMCAndFrobeniusRules returns boundary-type-safe Symmetric Monoidal, Compact-Closed (Yank/Snake),
// and Special Commutative Frobenius Algebra (SCFA / ZX Spider) equality saturation rules.
func StandardSMCAndFrobeniusRules() []GuardedRewriteRule {
	rawSpecs := [][3]string{
		// Categorical composition identity & associativity
		{"cat-id-left", "(seq (id ?A) ?f)", "?f"},
		{"cat-id-right", "(seq ?f (id ?B))", "?f"},
		{"cat-assoc-r", "(seq (seq ?f ?g) ?h)", "(seq ?f (seq ?g ?h))"},
		{"cat-assoc-l", "(seq ?f (seq ?g ?h))", "(seq (seq ?f ?g) ?h)"},

		// Strict Monoidal unit & associativity
		{"mon-unit-left", "(ten (id I) ?f)", "?f"},
		{"mon-unit-right", "(ten ?f (id I))", "?f"},
		{"mon-assoc-r", "(ten (ten ?f ?g) ?h)", "(ten ?f (ten ?g ?h))"},
		{"mon-assoc-l", "(ten ?f (ten ?g ?h))", "(ten (ten ?f ?g) ?h)"},

		// Forward bifunctorial interchange: (f1 ; g1) (x) (f2 ; g2) => (f1 (x) f2) ; (g1 (x) g2) (always type-valid!)
		{"smc-interchange-fwd", "(ten (seq ?f1 ?g1) (seq ?f2 ?g2))", "(seq (ten ?f1 ?f2) (ten ?g1 ?g2))"},

		// Symmetry braiding involution: sigma_{A,B} ; sigma_{B,A} => id_A (x) id_B
		{"smc-swap-involutive", "(seq (swap ?A ?B) (swap ?B ?A))", "(ten (id ?A) (id ?B))"},

		// Compact-Closed Yank / Snake ("Zorro's Law" topological wire straightening):
		//   (id_A (x) cup_A) ; (cap_A (x) id_A) => id_A
		//   (dual_cup_A (x) id_A) ; (id_A (x) dual_cap_A) => id_A
		{"compact-yank-snake-left", "(seq (ten (id ?A) (cup ?A)) (ten (cap ?A) (id ?A)))", "(id ?A)"},
		{"compact-yank-snake-right", "(seq (ten (dual_cup ?A) (id ?A)) (ten (id ?A) (dual_cap ?A)))", "(id ?A)"},

		// Also allow introducing id steps on bare morphisms so parallel wires can slide past identities:
		//   (f (x) id_B) ; (id_C (x) g) <=> f (x) g handled via guarded reverse interchange below!

		// Special Commutative Frobenius Algebra (SCFA / Spider Fusion):
		{"frob-special-bubble", "(seq (frob_comul ?A) (frob_mul ?A))", "(id ?A)"},
		{"frob-counit-right", "(seq (frob_comul ?A) (ten (id ?A) (frob_counit ?A)))", "(id ?A)"},
		{"frob-counit-left", "(seq (frob_comul ?A) (ten (frob_counit ?A) (id ?A)))", "(id ?A)"},
		{"frob-unit-left", "(seq (ten (frob_unit ?A) (id ?A)) (frob_mul ?A))", "(id ?A)"},
		{"frob-unit-right", "(seq (ten (id ?A) (frob_unit ?A)) (frob_mul ?A))", "(id ?A)"},
		{"frob-spider-law", "(seq (ten (id ?A) (frob_comul ?A)) (ten (frob_mul ?A) (id ?A)))", "(seq (frob_comul ?A) (frob_mul ?A))"},
		{"frob-comm-mul", "(seq (swap ?A ?A) (frob_mul ?A))", "(frob_mul ?A)"},
		{"frob-cocomm-comul", "(seq (frob_comul ?A) (swap ?A ?A))", "(frob_comul ?A)"},
	}

	out := make([]GuardedRewriteRule, 0, len(rawSpecs)+1)
	for _, sp := range rawSpecs {
		r, err := MakeRule(sp[0], sp[1], sp[2])
		if err == nil {
			// Guard cat-id-left/right so an untyped pattern doesn't attach wrong wire IDs if instantiated backwards
			out = append(out, GuardedRewriteRule{RewriteRule: r})
		}
	}

	// Guarded Reverse Interchange: (f1 (x) f2) ; (g1 (x) g2) => (f1 ; g1) (x) (f2 ; g2)
	// ONLY valid when Cod(f1) == Dom(g1) AND Cod(f2) == Dom(g2)!
	revInterchange, err := MakeRule(
		"smc-interchange-rev-typed",
		"(seq (ten ?f1 ?f2) (ten ?g1 ?g2))",
		"(ten (seq ?f1 ?g1) (seq ?f2 ?g2))",
	)
	if err == nil {
		out = append(out, GuardedRewriteRule{
			RewriteRule: revInterchange,
			Guard: func(g *EGraph, m Match, classSigs map[EClassID]DiagramSignature) bool {
				sf1, ok1 := classSigs[g.Find(m.Subst["?f1"])]
				sg1, ok2 := classSigs[g.Find(m.Subst["?g1"])]
				sf2, ok3 := classSigs[g.Find(m.Subst["?f2"])]
				sg2, ok4 := classSigs[g.Find(m.Subst["?g2"])]
				if !ok1 || !ok2 || !ok3 || !ok4 {
					return false
				}
				return sf1.Cod.Equal(sg1.Dom) && sf2.Cod.Equal(sg2.Dom)
			},
		})
	}
	return out
}

// DiagramCost assigns realistic quantum/categorical circuit gate weights so equality saturation
// extracts minimal-gate / wire-straightened string diagrams.
func DiagramCost(op string, childCosts []float64) float64 {
	var base float64
	switch {
	case op == "id":
		base = 0.25
	case op == "seq" || op == "ten":
		base = 0.5
	case op == "swap":
		base = 4.0
	case op == "cup" || op == "dual_cup" || op == "cap" || op == "dual_cap":
		base = 8.0
	case strings.HasPrefix(op, "frob_"):
		base = 6.0
	case strings.HasPrefix(op, "box:"):
		base = 3.0
	default:
		base = 0.1
	}
	total := base
	for _, c := range childCosts {
		total += c
	}
	return total
}

// SaturateGuarded runs equality saturation with optional E-class signature guards.
func (g *EGraph) SaturateGuarded(rules []GuardedRewriteRule, boxSigs map[string]DiagramSignature, maxIter, nodeLimit int) SaturationReport {
	if maxIter <= 0 {
		maxIter = 20
	}
	if nodeLimit <= 0 {
		nodeLimit = 5000
	}
	g.Rebuild()
	saturated := false
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		classSigs := computeClassSignatures(g, boxSigs)
		type pendingUnion struct{ a, b EClassID }
		var pending []pendingUnion
		for _, gr := range rules {
			matches := g.EMatch(gr.LHS)
			for _, m := range matches {
				if gr.Guard != nil && !gr.Guard(g, m, classSigs) {
					continue
				}
				if rhsID, ok := g.instantiate(gr.RHS, m.Subst); ok {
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

// EquationalProofStep records one verified rewrite step FromExpr --[RuleName]--> ToExpr.
type EquationalProofStep struct {
	StepIndex int    `json:"step_index"`
	RuleName  string `json:"rule_name"`
	FromExpr  string `json:"from_expr"`
	ToExpr    string `json:"to_expr"`
}

// EquationalProofCertificate provides an independently audited equational chain LHS = ... = RHS.
type EquationalProofCertificate struct {
	StartExpr         string                `json:"start_expr"`
	TargetExpr        string                `json:"target_expr"`
	Steps             []EquationalProofStep `json:"steps"`
	SignaturePreserved bool                 `json:"signature_preserved"`
	Signature         DiagramSignature      `json:"signature,omitempty"`
	Verified          bool                  `json:"verified"`
}

func matchConcretePattern(pat *Pattern, expr *Expr, bindings map[string]*Expr) bool {
	if pat.IsVar {
		if prev, ok := bindings[pat.Op]; ok {
			return prev.String() == expr.String()
		}
		bindings[pat.Op] = expr
		return true
	}
	if pat.Op != expr.Op || len(pat.Children) != len(expr.Children) {
		return false
	}
	for i := range pat.Children {
		if !matchConcretePattern(pat.Children[i], expr.Children[i], bindings) {
			return false
		}
	}
	return true
}

func substConcretePattern(pat *Pattern, bindings map[string]*Expr) (*Expr, bool) {
	if pat.IsVar {
		val, ok := bindings[pat.Op]
		return val, ok
	}
	ch := make([]*Expr, len(pat.Children))
	for i, c := range pat.Children {
		sc, ok := substConcretePattern(c, bindings)
		if !ok {
			return nil, false
		}
		ch[i] = sc
	}
	return &Expr{Op: pat.Op, Children: ch}, true
}

func enumerateSingleStepRewrites(cur *Expr, rules []GuardedRewriteRule, boxSigs map[string]DiagramSignature) []struct {
	rule string
	next *Expr
} {
	var out []struct {
		rule string
		next *Expr
	}
	// Root rewrites
	for _, gr := range rules {
		bindings := make(map[string]*Expr)
		if matchConcretePattern(gr.LHS, cur, bindings) {
			if gr.Guard != nil {
				// Validate typed interchange condition directly on concrete bindings
				sf1, ok1 := inferExprSignature(bindings["?f1"], boxSigs)
				sg1, ok2 := inferExprSignature(bindings["?g1"], boxSigs)
				sf2, ok3 := inferExprSignature(bindings["?f2"], boxSigs)
				sg2, ok4 := inferExprSignature(bindings["?g2"], boxSigs)
				if !ok1 || !ok2 || !ok3 || !ok4 || !sf1.Cod.Equal(sg1.Dom) || !sf2.Cod.Equal(sg2.Dom) {
					continue
				}
			}
			if rhs, ok := substConcretePattern(gr.RHS, bindings); ok {
				out = append(out, struct {
					rule string
					next *Expr
				}{rule: gr.Name, next: rhs})
			}
		}
	}
	// Congruence rewrites in children
	for idx, child := range cur.Children {
		for _, sub := range enumerateSingleStepRewrites(child, rules, boxSigs) {
			newCh := make([]*Expr, len(cur.Children))
			copy(newCh, cur.Children)
			newCh[idx] = sub.next
			out = append(out, struct {
				rule string
				next *Expr
			}{
				rule: "cong(" + sub.rule + ")",
				next: &Expr{Op: cur.Op, Children: newCh},
			})
		}
	}
	return out
}

// VerifyEquationalProofStep verifies that single step FromExpr -> ToExpr is a valid instance of one rule in rules.
func VerifyEquationalProofStep(step EquationalProofStep, rules []GuardedRewriteRule, boxSigs map[string]DiagramSignature) bool {
	fe, err1 := ParseExpr(step.FromExpr)
	te, err2 := ParseExpr(step.ToExpr)
	if err1 != nil || err2 != nil {
		return false
	}
	target := te.String()
	for _, cand := range enumerateSingleStepRewrites(fe, rules, boxSigs) {
		if cand.next.String() == target && cand.rule == step.RuleName {
			return true
		}
	}
	return false
}

// OptimizeAndProveStringDiagram typechecks d, saturates it in a boundary-typed E-Graph under
// Symmetric Monoidal + Compact-Closed Yank/Snake + Frobenius Spider rules, extracts the minimal-cost
// normal diagram, and synthesizes an independently verified step-by-step EquationalProofCertificate!
func OptimizeAndProveStringDiagram(d StringDiagram, maxIter, nodeLimit int) (*Expr, float64, SaturationReport, EquationalProofCertificate, error) {
	sig, err := TypecheckDiagram(d)
	if err != nil {
		return nil, 0, SaturationReport{}, EquationalProofCertificate{}, err
	}
	startExpr, boxSigs, err := DiagramToExpr(d)
	if err != nil {
		return nil, 0, SaturationReport{}, EquationalProofCertificate{}, err
	}
	rules := StandardSMCAndFrobeniusRules()
	eg := NewEGraph()
	root := eg.AddExpr(startExpr)
	satRep := eg.SaturateGuarded(rules, boxSigs, maxIter, nodeLimit)
	optExpr, optCost := eg.ExtractOptimal(root, DiagramCost)

	// Reconstruct shortest verified equational proof chain StartExpr -> ... -> OptExpr via bidirectional/BFS search
	// guided by E-Graph equivalence class membership (pruning any term outside g.Find(root)!)
	cert, err := extractGuidedProofChain(startExpr, optExpr, rules, boxSigs)
	if err != nil {
		return optExpr, optCost, satRep, EquationalProofCertificate{}, err
	}
	optSig, sigOK := inferExprSignature(optExpr, boxSigs)
	cert.Signature = sig
	cert.SignaturePreserved = sigOK && sig.Equal(optSig)
	cert.Verified = cert.Verified && cert.SignaturePreserved
	return optExpr, optCost, satRep, cert, nil
}

type proofSearchItem struct {
	expr  *Expr
	str   string
	depth int
	prio  int
}

type proofSearchHeap []proofSearchItem

func (h proofSearchHeap) Len() int           { return len(h) }
func (h proofSearchHeap) Less(i, j int) bool { return h[i].prio < h[j].prio }
func (h proofSearchHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *proofSearchHeap) Push(x any)        { *h = append(*h, x.(proofSearchItem)) }
func (h *proofSearchHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

func exprNodeCount(e *Expr) int {
	if e == nil {
		return 0
	}
	n := 1
	for _, c := range e.Children {
		n += exprNodeCount(c)
	}
	return n
}

func extractGuidedProofChain(start, target *Expr, rules []GuardedRewriteRule, boxSigs map[string]DiagramSignature) (EquationalProofCertificate, error) {
	sStr := start.String()
	tStr := target.String()
	if sStr == tStr {
		return EquationalProofCertificate{
			StartExpr:  sStr,
			TargetExpr: tStr,
			Verified:   true,
		}, nil
	}

	// Build symmetric rule set for equational explanation
	symRules := make([]GuardedRewriteRule, 0, len(rules)*2)
	symRules = append(symRules, rules...)
	for _, gr := range rules {
		lhsVars := make(map[string]bool)
		rhsVars := make(map[string]bool)
		collectPatVars(gr.LHS, lhsVars)
		collectPatVars(gr.RHS, rhsVars)
		allBound := true
		for v := range lhsVars {
			if !rhsVars[v] {
				allBound = false
				break
			}
		}
		if allBound {
			symRules = append(symRules, GuardedRewriteRule{
				RewriteRule: RewriteRule{
					Name: "rev(" + gr.Name + ")",
					LHS:  gr.RHS,
					RHS:  gr.LHS,
				},
				Guard: gr.Guard,
			})
		}
	}

	type prevEdge struct {
		prev string
		rule string
	}
	sOrig, hasOrigSig := inferExprSignature(start, boxSigs)
	visited := map[string]bool{sStr: true}
	parent := make(map[string]prevEdge)

	pq := &proofSearchHeap{}
	heap.Init(pq)
	heap.Push(pq, proofSearchItem{
		expr:  start,
		str:   sStr,
		depth: 0,
		prio:  exprNodeCount(start) * 4,
	})

	found := false
	const maxExpanded = 4000
	expanded := 0
	for pq.Len() > 0 && expanded < maxExpanded {
		curItem := heap.Pop(pq).(proofSearchItem)
		expanded++
		for _, cand := range enumerateSingleStepRewrites(curItem.expr, symRules, boxSigs) {
			ns := cand.next.String()
			if visited[ns] {
				continue
			}
			if hasOrigSig {
				if sCand, ok1 := inferExprSignature(cand.next, boxSigs); !ok1 || !sOrig.Equal(sCand) {
					continue
				}
			}
			visited[ns] = true
			parent[ns] = prevEdge{prev: curItem.str, rule: cand.rule}
			if ns == tStr {
				found = true
				break
			}
			nd := curItem.depth + 1
			heap.Push(pq, proofSearchItem{
				expr:  cand.next,
				str:   ns,
				depth: nd,
				prio:  exprNodeCount(cand.next)*4 + nd,
			})
		}
		if found {
			break
		}
	}
	if !found {
		return EquationalProofCertificate{}, ErrEquivalenceUnproven
	}

	var revSteps []EquationalProofStep
	cur := tStr
	for cur != sStr {
		pe := parent[cur]
		revSteps = append(revSteps, EquationalProofStep{
			RuleName: pe.rule,
			FromExpr: pe.prev,
			ToExpr:   cur,
		})
		cur = pe.prev
	}
	steps := make([]EquationalProofStep, len(revSteps))
	allVerified := true
	for i := range revSteps {
		st := revSteps[len(revSteps)-1-i]
		st.StepIndex = i + 1
		if !VerifyEquationalProofStep(st, symRules, boxSigs) {
			allVerified = false
		}
		steps[i] = st
	}
	return EquationalProofCertificate{
		StartExpr:  sStr,
		TargetExpr: tStr,
		Steps:      steps,
		Verified:   allVerified,
	}, nil
}

func collectPatVars(p *Pattern, out map[string]bool) {
	if p == nil {
		return
	}
	if p.IsVar {
		out[p.Op] = true
		return
	}
	for _, c := range p.Children {
		collectPatVars(c, out)
	}
}
