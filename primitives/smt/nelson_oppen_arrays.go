package smt

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// UFLRAExprKind identifies the kind of node in a mixed QF_UFLRA / QF_AUFLRA expression tree.
type UFLRAExprKind string

const (
	ExprVar    UFLRAExprKind = "var"
	ExprConst  UFLRAExprKind = "const"
	ExprAdd    UFLRAExprKind = "add"
	ExprSub    UFLRAExprKind = "sub"
	ExprScale  UFLRAExprKind = "scale"
	ExprApp    UFLRAExprKind = "app"
	ExprSelect UFLRAExprKind = "select"
	ExprStore  UFLRAExprKind = "store"
)

const (
	internalSelectSym = "__rawgo_array_select"
	internalStoreSym  = "__rawgo_array_store"
)

// UFLRAExpr represents an arbitrary mixed expression combining rational linear arithmetic,
// uninterpreted function applications, and McCarthy extensional array select/store terms.
type UFLRAExpr struct {
	Kind UFLRAExprKind `json:"kind"`
	Name string        `json:"name,omitempty"`
	Rat  string        `json:"rat,omitempty"`
	Args []UFLRAExpr   `json:"args,omitempty"`
}

// UVar constructs a variable expression (rational/element or array variable).
func UVar(name string) UFLRAExpr {
	return UFLRAExpr{Kind: ExprVar, Name: strings.TrimSpace(name)}
}

// UConst constructs an exact rational constant expression (e.g. "3/4", "-5", "0.25").
func UConst(rat string) UFLRAExpr {
	return UFLRAExpr{Kind: ExprConst, Rat: strings.TrimSpace(rat)}
}

// UInt constructs an integer constant expression.
func UInt(v int64) UFLRAExpr {
	return UFLRAExpr{Kind: ExprConst, Rat: fmt.Sprintf("%d", v)}
}

// UAdd constructs the sum of one or more mixed expressions.
func UAdd(exprs ...UFLRAExpr) UFLRAExpr {
	if len(exprs) == 0 {
		return UInt(0)
	}
	if len(exprs) == 1 {
		return exprs[0]
	}
	return UFLRAExpr{Kind: ExprAdd, Args: append([]UFLRAExpr(nil), exprs...)}
}

// USub constructs lhs - rhs.
func USub(lhs, rhs UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprSub, Args: []UFLRAExpr{lhs, rhs}}
}

// UNeg constructs -expr.
func UNeg(expr UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprScale, Rat: "-1", Args: []UFLRAExpr{expr}}
}

// UScale constructs coeff * expr where coeff is an exact rational string.
func UScale(coeff string, expr UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprScale, Rat: strings.TrimSpace(coeff), Args: []UFLRAExpr{expr}}
}

// UApp constructs an uninterpreted function application symbol(args...).
func UApp(symbol string, args ...UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprApp, Name: strings.TrimSpace(symbol), Args: append([]UFLRAExpr(nil), args...)}
}

// Select constructs McCarthy array read select(arr, index).
func Select(arr, index UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprSelect, Args: []UFLRAExpr{arr, index}}
}

// Store constructs McCarthy array write store(arr, index, value).
func Store(arr, index, value UFLRAExpr) UFLRAExpr {
	return UFLRAExpr{Kind: ExprStore, Args: []UFLRAExpr{arr, index, value}}
}

// String formats a UFLRAExpr canonically for diagnostics and certificates.
func (e UFLRAExpr) String() string {
	switch e.Kind {
	case ExprVar:
		return e.Name
	case ExprConst:
		return e.Rat
	case ExprAdd:
		parts := make([]string, len(e.Args))
		for i, a := range e.Args {
			parts[i] = a.String()
		}
		return "(" + strings.Join(parts, " + ") + ")"
	case ExprSub:
		if len(e.Args) == 2 {
			return "(" + e.Args[0].String() + " - " + e.Args[1].String() + ")"
		}
		return "(sub)"
	case ExprScale:
		if len(e.Args) == 1 {
			return "(" + e.Rat + " * " + e.Args[0].String() + ")"
		}
		return "(scale)"
	case ExprApp:
		parts := make([]string, len(e.Args))
		for i, a := range e.Args {
			parts[i] = a.String()
		}
		return e.Name + "(" + strings.Join(parts, ", ") + ")"
	case ExprSelect:
		if len(e.Args) == 2 {
			return "select(" + e.Args[0].String() + ", " + e.Args[1].String() + ")"
		}
		return "select()"
	case ExprStore:
		if len(e.Args) == 3 {
			return "store(" + e.Args[0].String() + ", " + e.Args[1].String() + ", " + e.Args[2].String() + ")"
		}
		return "store()"
	default:
		return "<invalid>"
	}
}

// UFLRAConstraint represents an atomic relation LHS Op RHS in QF_UFLRA or QF_AUFLRA.
// Supported Op values: "==", "=", "!=", "<=", "<", ">=", ">".
type UFLRAConstraint struct {
	ID  string    `json:"id,omitempty"`
	LHS UFLRAExpr `json:"lhs"`
	Op  string    `json:"op"`
	RHS UFLRAExpr `json:"rhs"`
}

// UEq constructs LHS == RHS.
func UEq(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: "==", RHS: rhs} }

// UNeq constructs LHS != RHS.
func UNeq(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: "!=", RHS: rhs} }

// ULe constructs LHS <= RHS.
func ULe(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: "<=", RHS: rhs} }

// ULt constructs LHS < RHS.
func ULt(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: "<", RHS: rhs} }

// UGe constructs LHS >= RHS.
func UGe(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: ">=", RHS: rhs} }

// UGt constructs LHS > RHS.
func UGt(lhs, rhs UFLRAExpr) UFLRAConstraint { return UFLRAConstraint{LHS: lhs, Op: ">", RHS: rhs} }

// FuncEntry represents one concrete tuple mapping f(Args...) = Value in a QF_UFLRA model.
type FuncEntry struct {
	Args  []string `json:"args"`
	Value string   `json:"value"`
}

// FuncInterpretation maps each uninterpreted function symbol to its finite graph table.
type FuncInterpretation map[string][]FuncEntry

// PurificationDef records an Oppen variable purification definition introducing ProxyVar:
//   - Kind == "linear": ProxyVar == Const + sum_j Terms[j].Coeff * Terms[j].Var
//   - Kind == "app":    ProxyVar == Symbol(ArgVars...)
type PurificationDef struct {
	ProxyVar   string       `json:"proxy_var"`
	Kind       string       `json:"kind"`
	Terms      []LinearTerm `json:"terms,omitempty"`
	Const      string       `json:"const,omitempty"`
	Symbol     string       `json:"symbol,omitempty"`
	ArgVars    []string     `json:"arg_vars,omitempty"`
	SourceExpr string       `json:"source_expr,omitempty"`
}

// LRAImpliedEqStep certifies that LRA entails LHS == RHS via dual Farkas refutations of
// LHS - RHS > 0 and RHS - LHS > 0.
type LRAImpliedEqStep struct {
	LHS           string            `json:"lhs"`
	RHS           string            `json:"rhs"`
	PosDiffFarkas FarkasCertificate `json:"pos_diff_farkas"`
	NegDiffFarkas FarkasCertificate `json:"neg_diff_farkas"`
}

// EUFCongruenceStep certifies that EUF congruence closure entails LHS == RHS from base EUF
// equalities and previously derived LRA implied interface equalities.
type EUFCongruenceStep struct {
	LHS         string `json:"lhs"`
	RHS         string `json:"rhs"`
	AppLHS      Term   `json:"app_lhs,omitempty"`
	AppRHS      Term   `json:"app_rhs,omitempty"`
	Explanation string `json:"explanation"`
}

// UFLRAProofStep records one ordered bidirectional theory propagation step in Nelson-Oppen.
type UFLRAProofStep struct {
	Kind  string             `json:"kind"` // "lra_implied_eq" or "euf_congruence"
	LRAEq *LRAImpliedEqStep  `json:"lra_eq,omitempty"`
	EUFEq *EUFCongruenceStep `json:"euf_eq,omitempty"`
}

// UFLRAUnsatCertificate is a machine-verifiable combined refutation proof for QF_UFLRA.
type UFLRAUnsatCertificate struct {
	Purifications        []PurificationDef   `json:"purifications,omitempty"`
	Steps                []UFLRAProofStep    `json:"steps,omitempty"`
	LRAImpliedEqualities []LRAImpliedEqStep  `json:"lra_implied_equalities,omitempty"`
	EUFCongruenceSteps   []EUFCongruenceStep `json:"euf_congruence_steps,omitempty"`
	ConflictKind         string              `json:"conflict_kind"` // "lra" or "euf"
	FinalLRAFarkas       *FarkasCertificate  `json:"final_lra_farkas,omitempty"`
	ConflictDiseq        [2]string           `json:"conflict_diseq,omitempty"`
	Verified             bool                `json:"verified"`
}

// UFLRAResult reports the result of bidirectional Nelson-Oppen QF_UFLRA solving.
type UFLRAResult struct {
	Satisfiable               bool                   `json:"satisfiable"`
	RatModel                  map[string]string      `json:"rat_model,omitempty"`
	FuncModel                 FuncInterpretation     `json:"func_model,omitempty"`
	Purifications             []PurificationDef      `json:"purifications,omitempty"`
	InterfaceEqualitiesShared int                    `json:"interface_equalities_shared"`
	Rounds                    int                    `json:"rounds"`
	UnsatCertificate          *UFLRAUnsatCertificate `json:"unsat_certificate,omitempty"`
	CertificateVerified       bool                   `json:"certificate_verified"`
}

// --- Oppen Variable Purification ---

type affineForm struct {
	terms    map[string]*big.Rat
	constant *big.Rat
}

func newAffineZero() affineForm {
	return affineForm{terms: make(map[string]*big.Rat), constant: new(big.Rat)}
}

func newAffineVar(name string) affineForm {
	m := map[string]*big.Rat{name: big.NewRat(1, 1)}
	return affineForm{terms: m, constant: new(big.Rat)}
}

func newAffineConst(c *big.Rat) affineForm {
	return affineForm{terms: make(map[string]*big.Rat), constant: cloneRat(c)}
}

func affineAdd(a, b affineForm) affineForm {
	out := affineForm{
		terms:    make(map[string]*big.Rat, len(a.terms)+len(b.terms)),
		constant: new(big.Rat).Add(a.constant, b.constant),
	}
	for k, v := range a.terms {
		if v.Sign() != 0 {
			out.terms[k] = cloneRat(v)
		}
	}
	for k, v := range b.terms {
		if v.Sign() == 0 {
			continue
		}
		if cur, ok := out.terms[k]; ok {
			cur.Add(cur, v)
			if cur.Sign() == 0 {
				delete(out.terms, k)
			}
		} else {
			out.terms[k] = cloneRat(v)
		}
	}
	return out
}

func affineScale(s *big.Rat, a affineForm) affineForm {
	if s.Sign() == 0 {
		return newAffineZero()
	}
	out := affineForm{
		terms:    make(map[string]*big.Rat, len(a.terms)),
		constant: new(big.Rat).Mul(s, a.constant),
	}
	for k, v := range a.terms {
		prod := new(big.Rat).Mul(s, v)
		if prod.Sign() != 0 {
			out.terms[k] = prod
		}
	}
	return out
}

func affineSub(a, b affineForm) affineForm {
	return affineAdd(a, affineScale(big.NewRat(-1, 1), b))
}

func (a affineForm) asSingleUnitVar() (string, bool) {
	if a.constant.Sign() != 0 || len(a.terms) != 1 {
		return "", false
	}
	for k, v := range a.terms {
		if v.Cmp(big.NewRat(1, 1)) == 0 {
			return k, true
		}
	}
	return "", false
}

func (a affineForm) sortedLinearTerms() []LinearTerm {
	names := make([]string, 0, len(a.terms))
	for k, v := range a.terms {
		if v.Sign() != 0 {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	out := make([]LinearTerm, len(names))
	for i, name := range names {
		out[i] = LinearTerm{Var: name, Coeff: a.terms[name].RatString()}
	}
	return out
}

func canonicalLinearDefKey(terms []LinearTerm, c *big.Rat) string {
	var sb strings.Builder
	sb.WriteString("lin:")
	sb.WriteString(c.RatString())
	for _, t := range terms {
		r, err := parseExactRat(t.Coeff)
		coeffStr := t.Coeff
		if err == nil {
			coeffStr = r.RatString()
		}
		sb.WriteByte('|')
		sb.WriteString(t.Var)
		sb.WriteByte(':')
		sb.WriteString(coeffStr)
	}
	return sb.String()
}

func canonicalAppDefKey(sym string, argVars []string) string {
	return "app:" + sym + "(" + strings.Join(argVars, ",") + ")"
}

func collectExprVarsAndValidate(e UFLRAExpr, allowArrays bool, allowInternalSyms bool, vars map[string]bool) error {
	switch e.Kind {
	case ExprVar:
		name := strings.TrimSpace(e.Name)
		if name == "" {
			return errors.New("smt: empty variable name in UFLRAExpr")
		}
		vars[name] = true
		return nil
	case ExprConst:
		if _, err := parseExactRat(e.Rat); err != nil {
			return err
		}
		return nil
	case ExprAdd:
		if len(e.Args) == 0 {
			return errors.New("smt: ExprAdd requires at least one argument")
		}
		for _, a := range e.Args {
			if err := collectExprVarsAndValidate(a, allowArrays, allowInternalSyms, vars); err != nil {
				return err
			}
		}
		return nil
	case ExprSub:
		if len(e.Args) != 2 {
			return errors.New("smt: ExprSub requires exactly 2 arguments")
		}
		for _, a := range e.Args {
			if err := collectExprVarsAndValidate(a, allowArrays, allowInternalSyms, vars); err != nil {
				return err
			}
		}
		return nil
	case ExprScale:
		if len(e.Args) != 1 {
			return errors.New("smt: ExprScale requires exactly 1 argument")
		}
		if _, err := parseExactRat(e.Rat); err != nil {
			return err
		}
		return collectExprVarsAndValidate(e.Args[0], allowArrays, allowInternalSyms, vars)
	case ExprApp:
		sym := strings.TrimSpace(e.Name)
		if sym == "" {
			return errors.New("smt: empty function symbol in ExprApp")
		}
		if !allowInternalSyms && (sym == internalSelectSym || sym == internalStoreSym) {
			return fmt.Errorf("smt: reserved internal symbol %q", sym)
		}
		for _, a := range e.Args {
			if err := collectExprVarsAndValidate(a, allowArrays, allowInternalSyms, vars); err != nil {
				return err
			}
		}
		return nil
	case ExprSelect:
		if !allowArrays {
			return errors.New("smt: ExprSelect requires SolveArrayUFLRA")
		}
		if len(e.Args) != 2 {
			return errors.New("smt: ExprSelect requires exactly 2 arguments (array, index)")
		}
		for _, a := range e.Args {
			if err := collectExprVarsAndValidate(a, allowArrays, allowInternalSyms, vars); err != nil {
				return err
			}
		}
		return nil
	case ExprStore:
		if !allowArrays {
			return errors.New("smt: ExprStore requires SolveArrayUFLRA")
		}
		if len(e.Args) != 3 {
			return errors.New("smt: ExprStore requires exactly 3 arguments (array, index, value)")
		}
		for _, a := range e.Args {
			if err := collectExprVarsAndValidate(a, allowArrays, allowInternalSyms, vars); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("smt: unknown UFLRAExpr kind %q", e.Kind)
	}
}

type purifiedUFLRASystem struct {
	userVars     map[string]bool
	defs         []PurificationDef
	lraBase      []LinearConstraint
	eufBaseEqs   [][2]Term
	eufBaseDiseq [][2]string
	allEUFVars   map[string]bool
	appDefsByVar map[string]PurificationDef
}

// purifyUFLRASystem performs Oppen variable purification (or validates & compiles provided defs when presetDefs != nil).
func purifyUFLRASystem(constraints []UFLRAConstraint, presetDefs []PurificationDef, allowInternalSyms bool) (*purifiedUFLRASystem, error) {
	userVars := make(map[string]bool)
	for _, c := range constraints {
		if err := collectExprVarsAndValidate(c.LHS, false, allowInternalSyms, userVars); err != nil {
			return nil, err
		}
		if err := collectExprVarsAndValidate(c.RHS, false, allowInternalSyms, userVars); err != nil {
			return nil, err
		}
	}

	proxyPrefix := "__pur_"
	for {
		collision := false
		for uv := range userVars {
			if strings.HasPrefix(uv, proxyPrefix) {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		proxyPrefix += "p_"
	}

	defMap := make(map[string]string)
	var defs []PurificationDef
	appDefsByVar := make(map[string]PurificationDef)
	strictPreset := presetDefs != nil

	if strictPreset {
		knownVars := make(map[string]bool, len(userVars))
		for uv := range userVars {
			knownVars[uv] = true
		}
		for _, d := range presetDefs {
			pv := strings.TrimSpace(d.ProxyVar)
			if pv == "" || knownVars[pv] {
				return nil, fmt.Errorf("smt: non-fresh purification proxy variable %q", pv)
			}
			switch d.Kind {
			case "linear":
				cRat, err := parseExactRat(d.Const)
				if err != nil {
					return nil, err
				}
				aff := newAffineConst(cRat)
				for _, t := range d.Terms {
					vName := strings.TrimSpace(t.Var)
					if !knownVars[vName] {
						return nil, fmt.Errorf("smt: purification %q references unknown var %q", pv, vName)
					}
					r, err := parseExactRat(t.Coeff)
					if err != nil {
						return nil, err
					}
					aff = affineAdd(aff, affineScale(r, newAffineVar(vName)))
				}
				sortedTerms := aff.sortedLinearTerms()
				key := canonicalLinearDefKey(sortedTerms, aff.constant)
				defMap[key] = pv
				defs = append(defs, PurificationDef{
					ProxyVar:   pv,
					Kind:       "linear",
					Terms:      sortedTerms,
					Const:      aff.constant.RatString(),
					SourceExpr: d.SourceExpr,
				})
			case "app":
				sym := strings.TrimSpace(d.Symbol)
				if sym == "" {
					return nil, errors.New("smt: empty symbol in app purification")
				}
				argVars := make([]string, len(d.ArgVars))
				for i, av := range d.ArgVars {
					avTrim := strings.TrimSpace(av)
					if !knownVars[avTrim] {
						return nil, fmt.Errorf("smt: app purification %q references unknown arg %q", pv, avTrim)
					}
					argVars[i] = avTrim
				}
				key := canonicalAppDefKey(sym, argVars)
				defMap[key] = pv
				cleanDef := PurificationDef{
					ProxyVar:   pv,
					Kind:       "app",
					Symbol:     sym,
					ArgVars:    argVars,
					SourceExpr: d.SourceExpr,
				}
				defs = append(defs, cleanDef)
				appDefsByVar[pv] = cleanDef
			default:
				return nil, fmt.Errorf("smt: unknown purification kind %q", d.Kind)
			}
			knownVars[pv] = true
		}
	}

	nextProxyIdx := 0
	allocLinearProxy := func(aff affineForm, src string) (string, error) {
		if v, ok := aff.asSingleUnitVar(); ok {
			return v, nil
		}
		sortedTerms := aff.sortedLinearTerms()
		key := canonicalLinearDefKey(sortedTerms, aff.constant)
		if existing, ok := defMap[key]; ok {
			return existing, nil
		}
		if strictPreset {
			return "", fmt.Errorf("smt: missing linear purification definition for %s", key)
		}
		pv := fmt.Sprintf("%s%d", proxyPrefix, nextProxyIdx)
		nextProxyIdx++
		defMap[key] = pv
		defs = append(defs, PurificationDef{
			ProxyVar:   pv,
			Kind:       "linear",
			Terms:      sortedTerms,
			Const:      aff.constant.RatString(),
			SourceExpr: src,
		})
		return pv, nil
	}

	allocAppProxy := func(sym string, argVars []string, src string) (string, error) {
		key := canonicalAppDefKey(sym, argVars)
		if existing, ok := defMap[key]; ok {
			return existing, nil
		}
		if strictPreset {
			return "", fmt.Errorf("smt: missing app purification definition for %s", key)
		}
		pv := fmt.Sprintf("%s%d", proxyPrefix, nextProxyIdx)
		nextProxyIdx++
		defMap[key] = pv
		d := PurificationDef{
			ProxyVar:   pv,
			Kind:       "app",
			Symbol:     sym,
			ArgVars:    argVars,
			SourceExpr: src,
		}
		defs = append(defs, d)
		appDefsByVar[pv] = d
		return pv, nil
	}

	var lowerExpr func(e UFLRAExpr) (affineForm, error)
	lowerExpr = func(e UFLRAExpr) (affineForm, error) {
		switch e.Kind {
		case ExprVar:
			return newAffineVar(strings.TrimSpace(e.Name)), nil
		case ExprConst:
			r, err := parseExactRat(e.Rat)
			if err != nil {
				return affineForm{}, err
			}
			return newAffineConst(r), nil
		case ExprAdd:
			acc := newAffineZero()
			for _, a := range e.Args {
				sub, err := lowerExpr(a)
				if err != nil {
					return affineForm{}, err
				}
				acc = affineAdd(acc, sub)
			}
			return acc, nil
		case ExprSub:
			l, err := lowerExpr(e.Args[0])
			if err != nil {
				return affineForm{}, err
			}
			r, err := lowerExpr(e.Args[1])
			if err != nil {
				return affineForm{}, err
			}
			return affineSub(l, r), nil
		case ExprScale:
			s, err := parseExactRat(e.Rat)
			if err != nil {
				return affineForm{}, err
			}
			sub, err := lowerExpr(e.Args[0])
			if err != nil {
				return affineForm{}, err
			}
			return affineScale(s, sub), nil
		case ExprApp:
			argVars := make([]string, len(e.Args))
			for i, a := range e.Args {
				sub, err := lowerExpr(a)
				if err != nil {
					return affineForm{}, err
				}
				av, err := allocLinearProxy(sub, a.String())
				if err != nil {
					return affineForm{}, err
				}
				argVars[i] = av
			}
			pv, err := allocAppProxy(strings.TrimSpace(e.Name), argVars, e.String())
			if err != nil {
				return affineForm{}, err
			}
			return newAffineVar(pv), nil
		default:
			return affineForm{}, fmt.Errorf("smt: unsupported expression kind %q in purifyUFLRA", e.Kind)
		}
	}

	// First pass over constraints to populate all purifications deterministically
	type loweredRel struct {
		id     string
		op     string
		lhsAff affineForm
		rhsAff affineForm
		lhsRaw string
		rhsRaw string
	}
	lowered := make([]loweredRel, 0, len(constraints))
	for ci, c := range constraints {
		op := strings.TrimSpace(c.Op)
		if op == "" {
			op = "=="
		}
		lhsAff, err := lowerExpr(c.LHS)
		if err != nil {
			return nil, err
		}
		rhsAff, err := lowerExpr(c.RHS)
		if err != nil {
			return nil, err
		}
		cid := c.ID
		if cid == "" {
			cid = fmt.Sprintf("in[%d]", ci)
		}
		if op == "!=" {
			// Ensure both sides of != have variable representatives now so defs order is fixed
			if _, err := allocLinearProxy(lhsAff, c.LHS.String()); err != nil {
				return nil, err
			}
			if _, err := allocLinearProxy(rhsAff, c.RHS.String()); err != nil {
				return nil, err
			}
		}
		lowered = append(lowered, loweredRel{
			id:     cid,
			op:     op,
			lhsAff: lhsAff,
			rhsAff: rhsAff,
			lhsRaw: c.LHS.String(),
			rhsRaw: c.RHS.String(),
		})
	}

	sys := &purifiedUFLRASystem{
		userVars:     userVars,
		defs:         defs,
		allEUFVars:   make(map[string]bool),
		appDefsByVar: appDefsByVar,
	}

	// Compile PurificationDefs into base LRA and base EUF equalities
	for _, d := range defs {
		switch d.Kind {
		case "linear":
			// 1 * ProxyVar - sum Coeff_j * Var_j == Const
			terms := make([]LinearTerm, 0, len(d.Terms)+1)
			terms = append(terms, LinearTerm{Var: d.ProxyVar, Coeff: "1"})
			for _, t := range d.Terms {
				r, _ := parseExactRat(t.Coeff)
				neg := new(big.Rat).Neg(r)
				terms = append(terms, LinearTerm{Var: t.Var, Coeff: neg.RatString()})
			}
			sys.lraBase = append(sys.lraBase, LinearConstraint{
				ID:    "purdef:" + d.ProxyVar,
				Terms: terms,
				Op:    "==",
				RHS:   d.Const,
			})
		case "app":
			sys.allEUFVars[d.ProxyVar] = true
			tArgs := make([]Term, len(d.ArgVars))
			for i, av := range d.ArgVars {
				sys.allEUFVars[av] = true
				tArgs[i] = Const(av)
			}
			sys.eufBaseEqs = append(sys.eufBaseEqs, [2]Term{
				Const(d.ProxyVar),
				App(d.Symbol, tArgs...),
			})
		}
	}

	// Compile lowered constraints into base LRA constraints, EUF equalities, and EUF disequalities
	for _, lr := range lowered {
		switch lr.op {
		case "==", "=":
			diff := affineSub(lr.lhsAff, lr.rhsAff)
			negConst := new(big.Rat).Neg(diff.constant)
			sys.lraBase = append(sys.lraBase, LinearConstraint{
				ID:    lr.id,
				Terms: diff.sortedLinearTerms(),
				Op:    "==",
				RHS:   negConst.RatString(),
			})
			if u, okU := lr.lhsAff.asSingleUnitVar(); okU {
				if v, okV := lr.rhsAff.asSingleUnitVar(); okV {
					sys.allEUFVars[u] = true
					sys.allEUFVars[v] = true
					sys.eufBaseEqs = append(sys.eufBaseEqs, [2]Term{Const(u), Const(v)})
				}
			}
		case "!=":
			u, err := allocLinearProxy(lr.lhsAff, lr.lhsRaw)
			if err != nil {
				return nil, err
			}
			v, err := allocLinearProxy(lr.rhsAff, lr.rhsRaw)
			if err != nil {
				return nil, err
			}
			sys.allEUFVars[u] = true
			sys.allEUFVars[v] = true
			sys.eufBaseDiseq = append(sys.eufBaseDiseq, [2]string{u, v})
		case "<=", "<", ">=", ">":
			diff := affineSub(lr.lhsAff, lr.rhsAff)
			negConst := new(big.Rat).Neg(diff.constant)
			sys.lraBase = append(sys.lraBase, LinearConstraint{
				ID:    lr.id,
				Terms: diff.sortedLinearTerms(),
				Op:    lr.op,
				RHS:   negConst.RatString(),
			})
		default:
			return nil, fmt.Errorf("smt: unsupported UFLRAConstraint operator %q", lr.op)
		}
	}

	return sys, nil
}

// --- EUF Congruence Closure Helper for Nelson-Oppen ---

type eufClosureState struct {
	dag       *termDAG
	parent    []int
	congrFrom [][2]Term
}

func computeEUFClosure(eqs [][2]Term, extraVars []string) *eufClosureState {
	dag := newTermDAG()
	for _, eq := range eqs {
		dag.intern(eq[0])
		dag.intern(eq[1])
	}
	for _, v := range extraVars {
		dag.intern(Const(v))
	}
	n := len(dag.nodes)
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			x = parent[x]
		}
		return x
	}
	type mergeItem struct {
		u, v int
		cong *[2]Term
	}
	var queue []mergeItem
	for _, eq := range eqs {
		u := dag.intern(eq[0])
		v := dag.intern(eq[1])
		queue = append(queue, mergeItem{u: u, v: v})
	}
	var congrPairs [][2]Term
	nodeToTerm := make([]Term, n)
	for i := 0; i < n; i++ {
		nd := dag.nodes[i]
		if len(nd.args) == 0 {
			nodeToTerm[i] = Const(nd.sym)
		} else {
			args := make([]Term, len(nd.args))
			for k, aid := range nd.args {
				args[k] = nodeToTerm[aid]
			}
			nodeToTerm[i] = App(nd.sym, args...)
		}
	}

	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		ru, rv := find(m.u), find(m.v)
		if ru == rv {
			continue
		}
		parent[ru] = rv
		if m.cong != nil {
			congrPairs = append(congrPairs, *m.cong)
		}
		for i := 0; i < n; i++ {
			if len(dag.nodes[i].args) == 0 {
				continue
			}
			for j := i + 1; j < n; j++ {
				if dag.nodes[i].sym != dag.nodes[j].sym || len(dag.nodes[i].args) != len(dag.nodes[j].args) {
					continue
				}
				if find(i) == find(j) {
					continue
				}
				allEq := true
				for k := range dag.nodes[i].args {
					if find(dag.nodes[i].args[k]) != find(dag.nodes[j].args[k]) {
						allEq = false
						break
					}
				}
				if allEq {
					cp := [2]Term{nodeToTerm[i], nodeToTerm[j]}
					queue = append(queue, mergeItem{u: i, v: j, cong: &cp})
				}
			}
		}
	}
	return &eufClosureState{dag: dag, parent: parent, congrFrom: congrPairs}
}

func (st *eufClosureState) findNode(id int) int {
	for st.parent[id] != id {
		id = st.parent[id]
	}
	return id
}

func (st *eufClosureState) areVarsEqual(u, v string) bool {
	iu := st.dag.intern(Const(u))
	iv := st.dag.intern(Const(v))
	if iu >= len(st.parent) || iv >= len(st.parent) {
		return u == v
	}
	return st.findNode(iu) == st.findNode(iv)
}

func parseRatModelMap(strModel map[string]string) map[string]*big.Rat {
	out := make(map[string]*big.Rat, len(strModel))
	for k, v := range strModel {
		r, err := parseExactRat(v)
		if err == nil {
			out[k] = r
		} else {
			out[k] = new(big.Rat)
		}
	}
	return out
}

func modelVal(m map[string]*big.Rat, v string) *big.Rat {
	if r, ok := m[v]; ok && r != nil {
		return r
	}
	return new(big.Rat)
}

func collectLRAVars(constraints []LinearConstraint) map[string]bool {
	out := make(map[string]bool)
	for _, c := range constraints {
		for _, t := range c.Terms {
			out[strings.TrimSpace(t.Var)] = true
		}
	}
	return out
}

// buildZeroSumSpreadModel constructs an O(N)-verified feasible perturbation of baseModel that shifts
// each independent zero-sum difference component (e.g. x - y == 0) by a distinct rational offset,
// eliminating O(K^2) Simplex probes across disconnected interface components.
func buildZeroSumSpreadModel(constraints []LinearConstraint, baseModel map[string]*big.Rat) map[string]*big.Rat {
	parent := make(map[string]string)
	var find func(string) string
	find = func(x string) string {
		for parent[x] != "" && parent[x] != x {
			x = parent[x]
		}
		if parent[x] == "" {
			parent[x] = x
		}
		return x
	}
	nonZeroSumRow := make(map[string]bool)
	for _, c := range constraints {
		if len(c.Terms) == 0 {
			continue
		}
		first := strings.TrimSpace(c.Terms[0].Var)
		r0 := find(first)
		rowSum := new(big.Rat)
		for _, t := range c.Terms {
			vn := strings.TrimSpace(t.Var)
			rv := find(vn)
			if rv != r0 {
				parent[rv] = r0
			}
			if coeff, err := parseExactRat(t.Coeff); err == nil {
				rowSum.Add(rowSum, coeff)
			} else {
				rowSum.SetInt64(1)
			}
		}
		if rowSum.Sign() != 0 {
			nonZeroSumRow[first] = true
		}
	}
	if len(parent) == 0 {
		return nil
	}
	badComp := make(map[string]bool)
	for v := range nonZeroSumRow {
		badComp[find(v)] = true
	}

	compShift := make(map[string]*big.Rat)
	nextOffset := int64(13)
	var names []string
	for v := range parent {
		names = append(names, v)
	}
	sort.Strings(names)
	for _, v := range names {
		root := find(v)
		if badComp[root] {
			continue
		}
		if _, ok := compShift[root]; !ok {
			compShift[root] = big.NewRat(nextOffset, 7)
			nextOffset += 11
		}
	}
	if len(compShift) == 0 {
		return nil
	}
	out := make(map[string]*big.Rat, len(baseModel)+len(parent))
	for k, v := range baseModel {
		out[k] = cloneRat(v)
	}
	for _, v := range names {
		root := find(v)
		if sh, ok := compShift[root]; ok {
			out[v] = new(big.Rat).Add(modelVal(baseModel, v), sh)
		}
	}
	if !verifyLRAModel(constraints, out) {
		return nil
	}
	return out
}

// SolveUFLRA decides quantifier-free equality with uninterpreted functions and exact linear
// rational arithmetic (QF_UFLRA) via Oppen Variable Purification and Bidirectional Nelson-Oppen
// Convex Theory Combination (EUF <-> LRA).
func SolveUFLRA(constraints []UFLRAConstraint) (UFLRAResult, error) {
	return solveUFLRAInternal(constraints, false)
}

func solveUFLRAInternal(constraints []UFLRAConstraint, allowInternalSyms bool) (UFLRAResult, error) {
	if len(constraints) == 0 {
		return UFLRAResult{
			Satisfiable:         true,
			RatModel:            map[string]string{},
			FuncModel:           FuncInterpretation{},
			CertificateVerified: true,
		}, nil
	}
	sys, err := purifyUFLRASystem(constraints, nil, allowInternalSyms)
	if err != nil {
		return UFLRAResult{}, err
	}

	currentLRA := append([]LinearConstraint(nil), sys.lraBase...)
	currentEUF := append([][2]Term(nil), sys.eufBaseEqs...)

	sortedEUFVars := make([]string, 0, len(sys.allEUFVars))
	for v := range sys.allEUFVars {
		sortedEUFVars = append(sortedEUFVars, v)
	}
	sort.Strings(sortedEUFVars)

	pairKey := func(a, b string) string {
		if a < b {
			return a + "\x00" + b
		}
		return b + "\x00" + a
	}
	sharedToLRA := make(map[string]bool)
	sharedToEUF := make(map[string]bool)

	var steps []UFLRAProofStep
	var lraEqSteps []LRAImpliedEqStep
	var eufCongSteps []EUFCongruenceStep

	rounds := 0
	for {
		rounds++
		// 1. Compute EUF congruence closure & check disequalities first (catches EUF conflicts in microseconds!)
		eufSt := computeEUFClosure(currentEUF, sortedEUFVars)
		for _, dq := range sys.eufBaseDiseq {
			if eufSt.areVarsEqual(dq[0], dq[1]) {
				cert := &UFLRAUnsatCertificate{
					Purifications:        sys.defs,
					Steps:                steps,
					LRAImpliedEqualities: lraEqSteps,
					EUFCongruenceSteps:   eufCongSteps,
					ConflictKind:         "euf",
					ConflictDiseq:        dq,
				}
				cert.Verified = verifyUFLRAUnsatCertificateInternal(constraints, *cert, allowInternalSyms)
				return UFLRAResult{
					Satisfiable:               false,
					Purifications:             sys.defs,
					InterfaceEqualitiesShared: len(steps),
					Rounds:                    rounds,
					UnsatCertificate:          cert,
					CertificateVerified:       cert.Verified,
				}, nil
			}
		}

		// 2. Propagate EUF -> LRA: share newly congruent EUF variable pairs into LRA before running Simplex
		for i := 0; i < len(sortedEUFVars); i++ {
			u := sortedEUFVars[i]
			for j := i + 1; j < len(sortedEUFVars); j++ {
				v := sortedEUFVars[j]
				pk := pairKey(u, v)
				if sharedToLRA[pk] {
					continue
				}
				if eufSt.areVarsEqual(u, v) {
					sharedToLRA[pk] = true
					sharedToEUF[pk] = true
					var appU, appV Term
					if du, ok := sys.appDefsByVar[u]; ok {
						args := make([]Term, len(du.ArgVars))
						for k, av := range du.ArgVars {
							args[k] = Const(av)
						}
						appU = App(du.Symbol, args...)
					} else {
						appU = Const(u)
					}
					if dv, ok := sys.appDefsByVar[v]; ok {
						args := make([]Term, len(dv.ArgVars))
						for k, av := range dv.ArgVars {
							args[k] = Const(av)
						}
						appV = App(dv.Symbol, args...)
					} else {
						appV = Const(v)
					}
					cStep := EUFCongruenceStep{
						LHS:         u,
						RHS:         v,
						AppLHS:      appU,
						AppRHS:      appV,
						Explanation: fmt.Sprintf("EUF congruence closure entails %s == %s (%s == %s)", u, v, appU.String(), appV.String()),
					}
					eufCongSteps = append(eufCongSteps, cStep)
					cStepCopy := cStep
					steps = append(steps, UFLRAProofStep{Kind: "euf_congruence", EUFEq: &cStepCopy})
					currentLRA = append(currentLRA, LinearConstraint{
						ID: fmt.Sprintf("euf_eq[%d]:%s==%s", len(eufCongSteps)-1, u, v),
						Terms: []LinearTerm{
							{Var: u, Coeff: "1"},
							{Var: v, Coeff: "-1"},
						},
						Op:  "==",
						RHS: "0",
					})
				}
			}
		}

		// 3. Check LRA consistency
		lraRes, err := SolveLRA(currentLRA)
		if err != nil {
			return UFLRAResult{}, err
		}
		if !lraRes.Satisfiable {
			cert := &UFLRAUnsatCertificate{
				Purifications:        sys.defs,
				Steps:                steps,
				LRAImpliedEqualities: lraEqSteps,
				EUFCongruenceSteps:   eufCongSteps,
				ConflictKind:         "lra",
				FinalLRAFarkas:       lraRes.Farkas,
			}
			cert.Verified = verifyUFLRAUnsatCertificateInternal(constraints, *cert, allowInternalSyms)
			return UFLRAResult{
				Satisfiable:               false,
				Purifications:             sys.defs,
				InterfaceEqualitiesShared: len(steps),
				Rounds:                    rounds,
				UnsatCertificate:          cert,
				CertificateVerified:       cert.Verified,
			}, nil
		}

		progressed := false

		// 4. Propagate LRA -> EUF: Implied Interface Equality Detection with Model-Pool Filtering
		lraVars := collectLRAVars(currentLRA)
		var sharedVars []string
		for _, v := range sortedEUFVars {
			if lraVars[v] {
				sharedVars = append(sharedVars, v)
			}
		}

		baseRatModel := parseRatModelMap(lraRes.RatModel)
		modelPool := []map[string]*big.Rat{baseRatModel}
		if spread := buildZeroSumSpreadModel(currentLRA, baseRatModel); spread != nil {
			modelPool = append(modelPool, spread)
		}

		// Store witness models separating non-implied pairs (u, v) for instant Convex Separation on SAT
		type sepWitness struct {
			u, v  string
			model map[string]*big.Rat
		}
		var witnesses []sepWitness

		for i := 0; i < len(sharedVars); i++ {
			u := sharedVars[i]
			for j := i + 1; j < len(sharedVars); j++ {
				v := sharedVars[j]
				pk := pairKey(u, v)
				if sharedToEUF[pk] || eufSt.areVarsEqual(u, v) {
					continue
				}
				// Fast filter: if any feasible model in modelPool already assigns M(u) != M(v), u == v is NOT entailed!
				separatedInPool := false
				for _, m := range modelPool {
					if modelVal(m, u).Cmp(modelVal(m, v)) != 0 {
						separatedInPool = true
						witnesses = append(witnesses, sepWitness{u: u, v: v, model: m})
						break
					}
				}
				if separatedInPool {
					continue
				}

				// Test 1: currentLRA /\ (u - v > 0)
				posQuery := append(append([]LinearConstraint(nil), currentLRA...), LinearConstraint{
					ID:    fmt.Sprintf("query_pos:%s-%s>0", u, v),
					Terms: []LinearTerm{{Var: u, Coeff: "1"}, {Var: v, Coeff: "-1"}},
					Op:    ">",
					RHS:   "0",
				})
				posRes, err := SolveLRA(posQuery)
				if err != nil {
					return UFLRAResult{}, err
				}
				if posRes.Satisfiable {
					wm := parseRatModelMap(posRes.RatModel)
					modelPool = append(modelPool, wm)
					witnesses = append(witnesses, sepWitness{u: u, v: v, model: wm})
					continue
				}

				// Test 2: currentLRA /\ (v - u > 0)
				negQuery := append(append([]LinearConstraint(nil), currentLRA...), LinearConstraint{
					ID:    fmt.Sprintf("query_neg:%s-%s>0", v, u),
					Terms: []LinearTerm{{Var: v, Coeff: "1"}, {Var: u, Coeff: "-1"}},
					Op:    ">",
					RHS:   "0",
				})
				negRes, err := SolveLRA(negQuery)
				if err != nil {
					return UFLRAResult{}, err
				}
				if negRes.Satisfiable {
					wm := parseRatModelMap(negRes.RatModel)
					modelPool = append(modelPool, wm)
					witnesses = append(witnesses, sepWitness{u: u, v: v, model: wm})
					continue
				}

				// Both u - v > 0 and v - u > 0 are UNSAT! LRA entails u == v!
				sharedToEUF[pk] = true
				sharedToLRA[pk] = true
				eqStep := LRAImpliedEqStep{
					LHS:           u,
					RHS:           v,
					PosDiffFarkas: *posRes.Farkas,
					NegDiffFarkas: *negRes.Farkas,
				}
				lraEqSteps = append(lraEqSteps, eqStep)
				eqStepCopy := eqStep
				steps = append(steps, UFLRAProofStep{Kind: "lra_implied_eq", LRAEq: &eqStepCopy})
				currentEUF = append(currentEUF, [2]Term{Const(u), Const(v)})
				progressed = true
			}
		}

		if progressed {
			continue
		}

		// 5. Fixed point reached! Construct collision-free combined (RatModel, FuncInterpretation) via Convex Separation!
		combinedRat := make(map[string]*big.Rat, len(lraVars)+len(sortedEUFVars)+len(sys.userVars))
		for k := range lraVars {
			combinedRat[k] = cloneRat(modelVal(baseRatModel, k))
		}
		for uv := range sys.userVars {
			if _, ok := combinedRat[uv]; !ok && lraVars[uv] {
				combinedRat[uv] = cloneRat(modelVal(baseRatModel, uv))
			}
		}

		// Convexly separate every pair of LRA-participating interface variables (u, v) with u !~_EUF v
		var separatedPairs [][2]string
		witnessMap := make(map[string]map[string]*big.Rat, len(witnesses))
		for _, w := range witnesses {
			witnessMap[pairKey(w.u, w.v)] = w.model
		}
		for i := 0; i < len(sharedVars); i++ {
			u := sharedVars[i]
			for j := i + 1; j < len(sharedVars); j++ {
				v := sharedVars[j]
				if eufSt.areVarsEqual(u, v) {
					continue
				}
				if modelVal(combinedRat, u).Cmp(modelVal(combinedRat, v)) != 0 {
					separatedPairs = append(separatedPairs, [2]string{u, v})
					continue
				}
				wm := witnessMap[pairKey(u, v)]
				if wm == nil {
					continue
				}
				// Find smallest integer d >= 2 such that lambda = 1/d preserves all previously separated pairs
				for d := int64(2); ; d++ {
					lam := big.NewRat(1, d)
					oneMinus := big.NewRat(d-1, d)
					collision := false
					for _, sp := range separatedPairs {
						a, b := sp[0], sp[1]
						va := new(big.Rat).Add(
							new(big.Rat).Mul(oneMinus, modelVal(combinedRat, a)),
							new(big.Rat).Mul(lam, modelVal(wm, a)),
						)
						vb := new(big.Rat).Add(
							new(big.Rat).Mul(oneMinus, modelVal(combinedRat, b)),
							new(big.Rat).Mul(lam, modelVal(wm, b)),
						)
						if va.Cmp(vb) == 0 {
							collision = true
							break
						}
					}
					if !collision {
						for k := range lraVars {
							blended := new(big.Rat).Add(
								new(big.Rat).Mul(oneMinus, modelVal(combinedRat, k)),
								new(big.Rat).Mul(lam, modelVal(wm, k)),
							)
							combinedRat[k] = blended
						}
						separatedPairs = append(separatedPairs, [2]string{u, v})
						break
					}
				}
			}
		}

		// Assign values to EUF equivalence classes (inheriting LRA value if class touches LRA, else fresh distinct integer)
		usedRats := make(map[string]bool)
		maxIntFloor := int64(0)
		for _, r := range combinedRat {
			usedRats[r.RatString()] = true
			fl := floorRat(r)
			if fl.IsInt64() && fl.Int64() > maxIntFloor {
				maxIntFloor = fl.Int64()
			}
		}
		classVal := make(map[int]*big.Rat)
		for _, v := range sortedEUFVars {
			if lraVars[v] {
				root := eufSt.findNode(eufSt.dag.intern(Const(v)))
				classVal[root] = cloneRat(modelVal(combinedRat, v))
			}
		}
		nextFresh := maxIntFloor + 1
		for _, v := range sortedEUFVars {
			root := eufSt.findNode(eufSt.dag.intern(Const(v)))
			if _, ok := classVal[root]; !ok {
				for {
					cand := big.NewRat(nextFresh, 1)
					nextFresh++
					if !usedRats[cand.RatString()] {
						usedRats[cand.RatString()] = true
						classVal[root] = cand
						break
					}
				}
			}
			combinedRat[v] = cloneRat(classVal[root])
		}
		for uv := range sys.userVars {
			if _, ok := combinedRat[uv]; !ok {
				combinedRat[uv] = new(big.Rat)
			}
		}

		// Build canonical FuncInterpretation from app purification definitions
		funcMap := make(FuncInterpretation)
		seenFuncTuple := make(map[string]bool)
		for _, d := range sys.defs {
			if d.Kind != "app" {
				continue
			}
			argsStr := make([]string, len(d.ArgVars))
			for i, av := range d.ArgVars {
				argsStr[i] = modelVal(combinedRat, av).RatString()
			}
			valStr := modelVal(combinedRat, d.ProxyVar).RatString()
			tKey := d.Symbol + "(" + strings.Join(argsStr, ",") + ")"
			if !seenFuncTuple[tKey] {
				seenFuncTuple[tKey] = true
				funcMap[d.Symbol] = append(funcMap[d.Symbol], FuncEntry{
					Args:  argsStr,
					Value: valStr,
				})
			}
		}
		for sym := range funcMap {
			entries := funcMap[sym]
			sort.Slice(entries, func(i, j int) bool {
				return strings.Join(entries[i].Args, ",") < strings.Join(entries[j].Args, ",")
			})
			funcMap[sym] = entries
		}

		outRatModel := make(map[string]string, len(combinedRat))
		for k, r := range combinedRat {
			outRatModel[k] = r.RatString()
		}

		res := UFLRAResult{
			Satisfiable:               true,
			RatModel:                  outRatModel,
			FuncModel:                 funcMap,
			Purifications:             sys.defs,
			InterfaceEqualitiesShared: len(steps),
			Rounds:                    rounds,
		}
		res.CertificateVerified = VerifyUFLRAModel(constraints, res)
		return res, nil
	}
}

// evalUFLRAExpr evaluates a mixed UFLRAExpr under a rational variable assignment and FuncInterpretation.
func evalUFLRAExpr(e UFLRAExpr, ratModel map[string]string, funcModel FuncInterpretation) (*big.Rat, bool) {
	switch e.Kind {
	case ExprVar:
		s, ok := ratModel[strings.TrimSpace(e.Name)]
		if !ok {
			return new(big.Rat), true
		}
		r, err := parseExactRat(s)
		return r, err == nil
	case ExprConst:
		r, err := parseExactRat(e.Rat)
		return r, err == nil
	case ExprAdd:
		sum := new(big.Rat)
		for _, a := range e.Args {
			v, ok := evalUFLRAExpr(a, ratModel, funcModel)
			if !ok {
				return nil, false
			}
			sum.Add(sum, v)
		}
		return sum, true
	case ExprSub:
		if len(e.Args) != 2 {
			return nil, false
		}
		l, okL := evalUFLRAExpr(e.Args[0], ratModel, funcModel)
		r, okR := evalUFLRAExpr(e.Args[1], ratModel, funcModel)
		if !okL || !okR {
			return nil, false
		}
		return new(big.Rat).Sub(l, r), true
	case ExprScale:
		if len(e.Args) != 1 {
			return nil, false
		}
		s, err := parseExactRat(e.Rat)
		if err != nil {
			return nil, false
		}
		sub, ok := evalUFLRAExpr(e.Args[0], ratModel, funcModel)
		if !ok {
			return nil, false
		}
		return new(big.Rat).Mul(s, sub), true
	case ExprApp:
		entries := funcModel[strings.TrimSpace(e.Name)]
		argStrs := make([]string, len(e.Args))
		for i, a := range e.Args {
			v, ok := evalUFLRAExpr(a, ratModel, funcModel)
			if !ok {
				return nil, false
			}
			argStrs[i] = v.RatString()
		}
		for _, ent := range entries {
			if len(ent.Args) != len(argStrs) {
				continue
			}
			match := true
			for i := range argStrs {
				r1, err1 := parseExactRat(ent.Args[i])
				r2, err2 := parseExactRat(argStrs[i])
				if err1 != nil || err2 != nil || r1.Cmp(r2) != 0 {
					match = false
					break
				}
			}
			if match {
				out, err := parseExactRat(ent.Value)
				return out, err == nil
			}
		}
		return nil, false
	default:
		return nil, false
	}
}

func checkFuncModelWellDefined(funcModel FuncInterpretation) bool {
	for _, entries := range funcModel {
		seen := make(map[string]string, len(entries))
		for _, ent := range entries {
			normArgs := make([]string, len(ent.Args))
			for i, a := range ent.Args {
				r, err := parseExactRat(a)
				if err != nil {
					return false
				}
				normArgs[i] = r.RatString()
			}
			valRat, err := parseExactRat(ent.Value)
			if err != nil {
				return false
			}
			key := strings.Join(normArgs, ",")
			if prev, exists := seen[key]; exists && prev != valRat.RatString() {
				return false
			}
			seen[key] = valRat.RatString()
		}
	}
	return true
}

func compareRatsByOp(lhs, rhs *big.Rat, op string) bool {
	cmp := lhs.Cmp(rhs)
	switch strings.TrimSpace(op) {
	case "", "==", "=":
		return cmp == 0
	case "!=":
		return cmp != 0
	case "<=":
		return cmp <= 0
	case "<":
		return cmp < 0
	case ">=":
		return cmp >= 0
	case ">":
		return cmp > 0
	default:
		return false
	}
}

// VerifyUFLRAModel independently checks that res.FuncModel is single-valued and that every
// input UFLRAConstraint evaluates to true under (res.RatModel, res.FuncModel).
func VerifyUFLRAModel(constraints []UFLRAConstraint, res UFLRAResult) bool {
	if !res.Satisfiable || !checkFuncModelWellDefined(res.FuncModel) {
		return false
	}
	for _, c := range constraints {
		lv, okL := evalUFLRAExpr(c.LHS, res.RatModel, res.FuncModel)
		rv, okR := evalUFLRAExpr(c.RHS, res.RatModel, res.FuncModel)
		if !okL || !okR || !compareRatsByOp(lv, rv, c.Op) {
			return false
		}
	}
	return true
}

// VerifyUFLRAUnsatCertificate independently machine-verifies a combined QF_UFLRA refutation
// certificate (purification conservative extensions, dual Farkas implied equalities, EUF
// congruence steps, and final LRA Farkas or EUF disequality conflict).
func VerifyUFLRAUnsatCertificate(constraints []UFLRAConstraint, cert UFLRAUnsatCertificate) bool {
	return verifyUFLRAUnsatCertificateInternal(constraints, cert, false)
}

func verifyUFLRAUnsatCertificateInternal(constraints []UFLRAConstraint, cert UFLRAUnsatCertificate, allowInternalSyms bool) bool {
	if len(constraints) == 0 {
		return false
	}
	sys, err := purifyUFLRASystem(constraints, cert.Purifications, allowInternalSyms)
	if err != nil {
		return false
	}

	currentLRA := append([]LinearConstraint(nil), sys.lraBase...)
	currentEUF := append([][2]Term(nil), sys.eufBaseEqs...)

	var extraVars []string
	for v := range sys.allEUFVars {
		extraVars = append(extraVars, v)
	}
	sort.Strings(extraVars)

	for si, step := range cert.Steps {
		switch step.Kind {
		case "lra_implied_eq":
			if step.LRAEq == nil {
				return false
			}
			u, v := strings.TrimSpace(step.LRAEq.LHS), strings.TrimSpace(step.LRAEq.RHS)
			if u == "" || v == "" {
				return false
			}
			posQuery := append(append([]LinearConstraint(nil), currentLRA...), LinearConstraint{
				Terms: []LinearTerm{{Var: u, Coeff: "1"}, {Var: v, Coeff: "-1"}},
				Op:    ">",
				RHS:   "0",
			})
			if !VerifyFarkasCertificate(posQuery, step.LRAEq.PosDiffFarkas) {
				return false
			}
			negQuery := append(append([]LinearConstraint(nil), currentLRA...), LinearConstraint{
				Terms: []LinearTerm{{Var: v, Coeff: "1"}, {Var: u, Coeff: "-1"}},
				Op:    ">",
				RHS:   "0",
			})
			if !VerifyFarkasCertificate(negQuery, step.LRAEq.NegDiffFarkas) {
				return false
			}
			currentEUF = append(currentEUF, [2]Term{Const(u), Const(v)})

		case "euf_congruence":
			if step.EUFEq == nil {
				return false
			}
			u, v := strings.TrimSpace(step.EUFEq.LHS), strings.TrimSpace(step.EUFEq.RHS)
			if u == "" || v == "" {
				return false
			}
			eufSt := computeEUFClosure(currentEUF, extraVars)
			if !eufSt.areVarsEqual(u, v) {
				return false
			}
			currentLRA = append(currentLRA, LinearConstraint{
				ID:    fmt.Sprintf("verified_euf[%d]", si),
				Terms: []LinearTerm{{Var: u, Coeff: "1"}, {Var: v, Coeff: "-1"}},
				Op:    "==",
				RHS:   "0",
			})

		default:
			return false
		}
	}

	switch cert.ConflictKind {
	case "lra":
		if cert.FinalLRAFarkas == nil {
			return false
		}
		return VerifyFarkasCertificate(currentLRA, *cert.FinalLRAFarkas)
	case "euf":
		u, v := cert.ConflictDiseq[0], cert.ConflictDiseq[1]
		hasDiseq := false
		for _, dq := range sys.eufBaseDiseq {
			if (dq[0] == u && dq[1] == v) || (dq[0] == v && dq[1] == u) {
				hasDiseq = true
				break
			}
		}
		if !hasDiseq {
			return false
		}
		eufSt := computeEUFClosure(currentEUF, extraVars)
		return eufSt.areVarsEqual(u, v)
	default:
		return false
	}
}

// --- McCarthy Extensional Theory of Arrays (QF_AX / QF_AUFLRA) ---

// ArrayValue represents a concrete extensional array model mapping exact rational indices
// in Entries to element values, with Default for all other indices.
type ArrayValue struct {
	Default string            `json:"default"`
	Entries map[string]string `json:"entries,omitempty"`
}

// Lookup evaluates ArrayValue at an exact rational index string.
func (av ArrayValue) Lookup(idx string) string {
	r, err := parseExactRat(idx)
	if err == nil {
		idx = r.RatString()
	}
	if v, ok := av.Entries[idx]; ok {
		return v
	}
	if av.Default == "" {
		return "0"
	}
	return av.Default
}

func normalizeArrayValue(av ArrayValue) ArrayValue {
	defRat, err := parseExactRat(av.Default)
	defStr := "0"
	if err == nil {
		defStr = defRat.RatString()
	}
	clean := make(map[string]string)
	for k, v := range av.Entries {
		kr, errK := parseExactRat(k)
		vr, errV := parseExactRat(v)
		if errK != nil || errV != nil {
			continue
		}
		vs := vr.RatString()
		if vs != defStr {
			clean[kr.RatString()] = vs
		}
	}
	return ArrayValue{Default: defStr, Entries: clean}
}

func arrayValuesEqual(a, b ArrayValue) bool {
	na := normalizeArrayValue(a)
	nb := normalizeArrayValue(b)
	if na.Default != nb.Default || len(na.Entries) != len(nb.Entries) {
		return false
	}
	for k, va := range na.Entries {
		if nb.Entries[k] != va {
			return false
		}
	}
	return true
}

func arrayStoreValue(base ArrayValue, idx *big.Rat, val *big.Rat) ArrayValue {
	nb := normalizeArrayValue(base)
	cp := make(map[string]string, len(nb.Entries)+1)
	for k, v := range nb.Entries {
		cp[k] = v
	}
	cp[idx.RatString()] = val.RatString()
	return normalizeArrayValue(ArrayValue{Default: nb.Default, Entries: cp})
}

// ArrayUFLRAProofNode represents a node in a machine-verifiable QF_AUFLRA refutation proof tree.
type ArrayUFLRAProofNode struct {
	AxiomKind   string                 `json:"axiom_kind"` // "uflra_leaf", "mccarthy_row", or "extensionality"
	StoreExpr   *UFLRAExpr             `json:"store_expr,omitempty"`
	ReadIndex   *UFLRAExpr             `json:"read_index,omitempty"`
	LeftArray   *UFLRAExpr             `json:"left_array,omitempty"`
	RightArray  *UFLRAExpr             `json:"right_array,omitempty"`
	WitnessVar  string                 `json:"witness_var,omitempty"`
	LeafCert    *UFLRAUnsatCertificate `json:"leaf_cert,omitempty"`
	LeftBranch  *ArrayUFLRAProofNode   `json:"left_branch,omitempty"`
	RightBranch *ArrayUFLRAProofNode   `json:"right_branch,omitempty"`
}

// ArrayUFLRAUnsatCertificate is a complete branching refutation proof tree for QF_AUFLRA.
type ArrayUFLRAUnsatCertificate struct {
	Root                         *ArrayUFLRAProofNode `json:"root"`
	ROWInstantiations            int                  `json:"row_instantiations"`
	ExtensionalityInstantiations int                  `json:"extensionality_instantiations"`
	Verified                     bool                 `json:"verified"`
}

// ArrayUFLRAResult reports the result of solving QF_AX / QF_AUFLRA.
type ArrayUFLRAResult struct {
	Satisfiable                  bool                        `json:"satisfiable"`
	RatModel                     map[string]string           `json:"rat_model,omitempty"`
	FuncModel                    FuncInterpretation          `json:"func_model,omitempty"`
	ArrayModel                   map[string]ArrayValue       `json:"array_model,omitempty"`
	ROWInstantiations            int                         `json:"row_instantiations"`
	ExtensionalityInstantiations int                         `json:"extensionality_instantiations"`
	BranchesExplored             int                         `json:"branches_explored"`
	UnsatCertificate             *ArrayUFLRAUnsatCertificate `json:"unsat_certificate,omitempty"`
	CertificateVerified          bool                        `json:"certificate_verified"`
}

func lowerArrayExprToUFLRA(e UFLRAExpr) UFLRAExpr {
	switch e.Kind {
	case ExprVar, ExprConst:
		return e
	case ExprAdd, ExprSub, ExprScale, ExprApp:
		args := make([]UFLRAExpr, len(e.Args))
		for i, a := range e.Args {
			args[i] = lowerArrayExprToUFLRA(a)
		}
		cp := e
		cp.Args = args
		return cp
	case ExprSelect:
		return UApp(internalSelectSym, lowerArrayExprToUFLRA(e.Args[0]), lowerArrayExprToUFLRA(e.Args[1]))
	case ExprStore:
		return UApp(internalStoreSym, lowerArrayExprToUFLRA(e.Args[0]), lowerArrayExprToUFLRA(e.Args[1]), lowerArrayExprToUFLRA(e.Args[2]))
	default:
		return e
	}
}

func lowerArrayConstraintsToUFLRA(constraints []UFLRAConstraint) []UFLRAConstraint {
	out := make([]UFLRAConstraint, len(constraints))
	for i, c := range constraints {
		out[i] = UFLRAConstraint{
			ID:  c.ID,
			LHS: lowerArrayExprToUFLRA(c.LHS),
			Op:  c.Op,
			RHS: lowerArrayExprToUFLRA(c.RHS),
		}
	}
	return out
}

type arrayTermCatalog struct {
	storeTerms  []UFLRAExpr // all Store(a, i, v) subterms
	selectTerms []UFLRAExpr // all Select(a, j) subterms
	arrayTerms  []UFLRAExpr // all array-sorted expressions (variables + Store subterms + array UApps)
	arrayVars   []string    // user/input array variable names
	indexTerms  []UFLRAExpr // all index expressions appearing in Select(_, idx) or Store(_, idx, _)
}

func buildArrayTermCatalog(constraints []UFLRAConstraint) *arrayTermCatalog {
	storeMap := make(map[string]UFLRAExpr)
	selectMap := make(map[string]UFLRAExpr)
	arrayMap := make(map[string]UFLRAExpr)
	indexMap := make(map[string]UFLRAExpr)
	arrayVarSet := make(map[string]bool)

	var markArrayExpr func(e UFLRAExpr)
	markArrayExpr = func(e UFLRAExpr) {
		k := e.String()
		arrayMap[k] = e
		if e.Kind == ExprVar {
			arrayVarSet[strings.TrimSpace(e.Name)] = true
		}
	}

	var scanExpr func(e UFLRAExpr)
	scanExpr = func(e UFLRAExpr) {
		switch e.Kind {
		case ExprSelect:
			if len(e.Args) == 2 {
				selectMap[e.String()] = e
				markArrayExpr(e.Args[0])
				indexMap[e.Args[1].String()] = e.Args[1]
				scanExpr(e.Args[0])
				scanExpr(e.Args[1])
			}
		case ExprStore:
			if len(e.Args) == 3 {
				storeMap[e.String()] = e
				markArrayExpr(e)
				markArrayExpr(e.Args[0])
				indexMap[e.Args[1].String()] = e.Args[1]
				scanExpr(e.Args[0])
				scanExpr(e.Args[1])
				scanExpr(e.Args[2])
			}
		default:
			for _, a := range e.Args {
				scanExpr(a)
			}
		}
	}

	for _, c := range constraints {
		scanExpr(c.LHS)
		scanExpr(c.RHS)
	}

	// Propagate array sort across == / != constraints (e.g. b1 == Store(b0, i, v) or a != b)
	for changed := true; changed; {
		changed = false
		for _, c := range constraints {
			op := strings.TrimSpace(c.Op)
			if op != "" && op != "==" && op != "=" && op != "!=" {
				continue
			}
			_, lIsArr := arrayMap[c.LHS.String()]
			_, rIsArr := arrayMap[c.RHS.String()]
			if lIsArr && !rIsArr {
				markArrayExpr(c.RHS)
				changed = true
			} else if rIsArr && !lIsArr {
				markArrayExpr(c.LHS)
				changed = true
			}
		}
	}

	sortedExprs := func(m map[string]UFLRAExpr) []UFLRAExpr {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]UFLRAExpr, len(keys))
		for i, k := range keys {
			out[i] = m[k]
		}
		return out
	}

	arrVars := make([]string, 0, len(arrayVarSet))
	for v := range arrayVarSet {
		arrVars = append(arrVars, v)
	}
	sort.Strings(arrVars)

	return &arrayTermCatalog{
		storeTerms:  sortedExprs(storeMap),
		selectTerms: sortedExprs(selectMap),
		arrayTerms:  sortedExprs(arrayMap),
		arrayVars:   arrVars,
		indexTerms:  sortedExprs(indexMap),
	}
}

// SolveArrayUFLRA decides the combined McCarthy Extensional Theory of Arrays with Uninterpreted
// Functions and Exact Linear Rational Arithmetic (QF_AX / QF_AUFLRA) by lazily instantiating
// read-over-write and array extensionality axioms on demand integrated with SolveUFLRA.
func SolveArrayUFLRA(constraints []UFLRAConstraint) (ArrayUFLRAResult, error) {
	if len(constraints) == 0 {
		return ArrayUFLRAResult{
			Satisfiable:         true,
			RatModel:            map[string]string{},
			FuncModel:           FuncInterpretation{},
			ArrayModel:          map[string]ArrayValue{},
			CertificateVerified: true,
		}, nil
	}
	allVars := make(map[string]bool)
	for _, c := range constraints {
		if err := collectExprVarsAndValidate(c.LHS, true, false, allVars); err != nil {
			return ArrayUFLRAResult{}, err
		}
		if err := collectExprVarsAndValidate(c.RHS, true, false, allVars); err != nil {
			return ArrayUFLRAResult{}, err
		}
	}

	diffPrefix := "__diff_"
	for {
		collision := false
		for uv := range allVars {
			if strings.HasPrefix(uv, diffPrefix) {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		diffPrefix += "d_"
	}

	rowInstantiations := 0
	extInstantiations := 0
	branchesExplored := 0
	nextDiffID := 0

	var search func(active []UFLRAConstraint, instantiatedROW map[string]bool, instantiatedExt map[string]bool) (*ArrayUFLRAResult, *ArrayUFLRAProofNode, error)
	search = func(active []UFLRAConstraint, instantiatedROW map[string]bool, instantiatedExt map[string]bool) (*ArrayUFLRAResult, *ArrayUFLRAProofNode, error) {
		branchesExplored++
		lowered := lowerArrayConstraintsToUFLRA(active)
		uflraRes, err := solveUFLRAInternal(lowered, true)
		if err != nil {
			return nil, nil, err
		}
		if !uflraRes.Satisfiable {
			return nil, &ArrayUFLRAProofNode{
				AxiomKind: "uflra_leaf",
				LeafCert:  uflraRes.UnsatCertificate,
			}, nil
		}

		cat := buildArrayTermCatalog(active)
		evalTerm := func(e UFLRAExpr) (*big.Rat, bool) {
			return evalUFLRAExpr(lowerArrayExprToUFLRA(e), uflraRes.RatModel, uflraRes.FuncModel)
		}

		// Map each select expression in active constraints to (arrayProxyVal, indexVal) -> resultVal
		type selectEval struct {
			arrExpr UFLRAExpr
			idxExpr UFLRAExpr
			arrVal  string
			idxVal  string
			resVal  *big.Rat
		}
		var evaluatedSelects []selectEval
		for _, sel := range cat.selectTerms {
			av, okA := evalTerm(sel.Args[0])
			iv, okI := evalTerm(sel.Args[1])
			rv, okR := evalTerm(sel)
			if okA && okI && okR {
				evaluatedSelects = append(evaluatedSelects, selectEval{
					arrExpr: sel.Args[0],
					idxExpr: sel.Args[1],
					arrVal:  av.RatString(),
					idxVal:  iv.RatString(),
					resVal:  rv,
				})
			}
		}

		hasSelectForClassAtIndex := func(arrClassVal, idxVal string) (*big.Rat, bool) {
			for _, se := range evaluatedSelects {
				if se.arrVal == arrClassVal && se.idxVal == idxVal {
					return se.resVal, true
				}
			}
			return nil, false
		}

		// 1. Check McCarthy Read-Over-Write (ROW) obligations lazily in two passes:
		//    Pass 0 (demand-driven): writeIdx itself, or indices where [st] is actually read!
		//    Pass 1 (upward grounding for SAT ArrayModel): indices where [baseArr] is read while [st] is not yet evaluated.
		instantiateROW := func(st, baseArr, writeIdx, writeVal, jExpr UFLRAExpr, rowKey string) (*ArrayUFLRAResult, *ArrayUFLRAProofNode, error) {
			rowInstantiations++
			nextROW := cloneBoolMap(instantiatedROW)
			nextROW[rowKey] = true

			stCopy := st
			jCopy := jExpr
			selStoreJ := Select(st, jExpr)
			selBaseJ := Select(baseArr, jExpr)

			// Branch 1: writeIdx == jExpr /\ select(store(a, i, v), j) == v
			leftActive := append(append([]UFLRAConstraint(nil), active...),
				UEq(writeIdx, jExpr),
				UEq(selStoreJ, writeVal),
			)
			satResL, proofL, err := search(leftActive, nextROW, cloneBoolMap(instantiatedExt))
			if err != nil {
				return nil, nil, err
			}
			if satResL != nil {
				return satResL, nil, nil
			}

			// Branch 2: writeIdx != jExpr /\ select(store(a, i, v), j) == select(a, j)
			rightActive := append(append([]UFLRAConstraint(nil), active...),
				UNeq(writeIdx, jExpr),
				UEq(selStoreJ, selBaseJ),
			)
			satResR, proofR, err := search(rightActive, nextROW, cloneBoolMap(instantiatedExt))
			if err != nil {
				return nil, nil, err
			}
			if satResR != nil {
				return satResR, nil, nil
			}

			return nil, &ArrayUFLRAProofNode{
				AxiomKind:   "mccarthy_row",
				StoreExpr:   &stCopy,
				ReadIndex:   &jCopy,
				LeftBranch:  proofL,
				RightBranch: proofR,
			}, nil
		}

		for pass := 0; pass < 2; pass++ {
			for _, st := range cat.storeTerms {
				baseArr, writeIdx, writeVal := st.Args[0], st.Args[1], st.Args[2]
				stValRat, okS := evalTerm(st)
				baseValRat, okB := evalTerm(baseArr)
				wIdxRat, okI := evalTerm(writeIdx)
				wValRat, okV := evalTerm(writeVal)
				if !okS || !okB || !okI || !okV {
					continue
				}
				stClass := stValRat.RatString()
				baseClass := baseValRat.RatString()

				candidateIndices := append([]UFLRAExpr{writeIdx}, cat.indexTerms...)
				for _, jExpr := range candidateIndices {
					rowKey := st.String() + " @ " + jExpr.String()
					if instantiatedROW[rowKey] {
						continue
					}
					jRat, okJ := evalTerm(jExpr)
					if !okJ {
						continue
					}
					jStr := jRat.RatString()

					violated := false
					if wIdxRat.Cmp(jRat) == 0 {
						if pass == 0 {
							got, has := hasSelectForClassAtIndex(stClass, jStr)
							if !has || got.Cmp(wValRat) != 0 {
								violated = true
							}
						}
					} else {
						gotSt, hasSt := hasSelectForClassAtIndex(stClass, jStr)
						gotBase, hasBase := hasSelectForClassAtIndex(baseClass, jStr)
						if pass == 0 {
							// Demand-driven downward propagation whenever [st] is read at jStr
							if hasSt && (!hasBase || gotSt.Cmp(gotBase) != 0) {
								violated = true
							}
						} else {
							// Upward propagation when [baseArr] has an entry at jStr so concrete ArrayModel[st] inherits it
							if hasBase && (!hasSt || gotSt.Cmp(gotBase) != 0) {
								violated = true
							}
						}
					}

					if violated {
						return instantiateROW(st, baseArr, writeIdx, writeVal, jExpr, rowKey)
					}
				}
			}
		}

		// 2. Check Array Extensionality on pairs of array terms with distinct values in model,
		//    prioritizing pairs explicitly asserted unequal (LHS != RHS) first!
		type arrPair struct {
			l, r UFLRAExpr
		}
		var candidateArrPairs []arrPair
		arrTermSet := make(map[string]bool, len(cat.arrayTerms))
		for _, at := range cat.arrayTerms {
			arrTermSet[at.String()] = true
		}
		for _, c := range active {
			if strings.TrimSpace(c.Op) == "!=" && arrTermSet[c.LHS.String()] && arrTermSet[c.RHS.String()] {
				candidateArrPairs = append(candidateArrPairs, arrPair{l: c.LHS, r: c.RHS})
			}
		}
		for a1 := 0; a1 < len(cat.arrayTerms); a1++ {
			for a2 := a1 + 1; a2 < len(cat.arrayTerms); a2++ {
				candidateArrPairs = append(candidateArrPairs, arrPair{l: cat.arrayTerms[a1], r: cat.arrayTerms[a2]})
			}
		}

		for _, ap := range candidateArrPairs {
			arrL, arrR := ap.l, ap.r
			valL, okL := evalTerm(arrL)
			valR, okR := evalTerm(arrR)
			if !okL || !okR || valL.Cmp(valR) == 0 {
				continue
			}
			classL := valL.RatString()
			classR := valR.RatString()

			k1, k2 := arrL.String(), arrR.String()
			if k1 > k2 {
				k1, k2 = k2, k1
			}
			extKey := k1 + " ?== " + k2
			if instantiatedExt[extKey] {
				continue
			}

			// Check if an existing index already witnesses Select(arrL, idx) != Select(arrR, idx)
			witnessed := false
			for _, idxExpr := range cat.indexTerms {
				idxRat, okIdx := evalTerm(idxExpr)
				if !okIdx {
					continue
				}
				idxStr := idxRat.RatString()
				vL, hasL := hasSelectForClassAtIndex(classL, idxStr)
				vR, hasR := hasSelectForClassAtIndex(classR, idxStr)
				if hasL && hasR && vL.Cmp(vR) != 0 {
					witnessed = true
					break
				}
			}
			if witnessed {
				continue
			}

			extInstantiations++
			nextExt := cloneBoolMap(instantiatedExt)
			nextExt[extKey] = true

			witnessName := fmt.Sprintf("%s%d", diffPrefix, nextDiffID)
			nextDiffID++
			wVar := UVar(witnessName)
			arrLCopy := arrL
			arrRCopy := arrR

			// Branch 1: arrL == arrR
			leftActive := append(append([]UFLRAConstraint(nil), active...), UEq(arrL, arrR))
			satResL, proofL, err := search(leftActive, cloneBoolMap(instantiatedROW), nextExt)
			if err != nil {
				return nil, nil, err
			}
			if satResL != nil {
				return satResL, nil, nil
			}

			// Branch 2: arrL != arrR /\ select(arrL, w) != select(arrR, w)
			rightActive := append(append([]UFLRAConstraint(nil), active...),
				UNeq(arrL, arrR),
				UNeq(Select(arrL, wVar), Select(arrR, wVar)),
			)
			satResR, proofR, err := search(rightActive, cloneBoolMap(instantiatedROW), nextExt)
			if err != nil {
				return nil, nil, err
			}
			if satResR != nil {
				return satResR, nil, nil
			}

			return nil, &ArrayUFLRAProofNode{
				AxiomKind:   "extensionality",
				LeftArray:   &arrLCopy,
				RightArray:  &arrRCopy,
				WitnessVar:  witnessName,
				LeftBranch:  proofL,
				RightBranch: proofR,
			}, nil
		}

		// 3. All McCarthy ROW and Extensionality axioms satisfied! Materialize concrete ArrayModel!
		classEntries := make(map[string]map[string]string)
		for _, se := range evaluatedSelects {
			m, ok := classEntries[se.arrVal]
			if !ok {
				m = make(map[string]string)
				classEntries[se.arrVal] = m
			}
			m[se.idxVal] = se.resVal.RatString()
		}

		arrayModel := make(map[string]ArrayValue)
		for _, avName := range cat.arrayVars {
			vRat, ok := evalTerm(UVar(avName))
			if !ok {
				arrayModel[avName] = ArrayValue{Default: "0"}
				continue
			}
			cKey := vRat.RatString()
			entriesCopy := make(map[string]string)
			for k, val := range classEntries[cKey] {
				entriesCopy[k] = val
			}
			arrayModel[avName] = normalizeArrayValue(ArrayValue{
				Default: "0",
				Entries: entriesCopy,
			})
		}

		cleanFunc := make(FuncInterpretation)
		for sym, ents := range uflraRes.FuncModel {
			if sym == internalSelectSym || sym == internalStoreSym {
				continue
			}
			cleanFunc[sym] = ents
		}

		satOut := &ArrayUFLRAResult{
			Satisfiable:                  true,
			RatModel:                     uflraRes.RatModel,
			FuncModel:                    cleanFunc,
			ArrayModel:                   arrayModel,
			ROWInstantiations:            rowInstantiations,
			ExtensionalityInstantiations: extInstantiations,
			BranchesExplored:             branchesExplored,
		}
		return satOut, nil, nil
	}

	satRes, proofRoot, err := search(constraints, make(map[string]bool), make(map[string]bool))
	if err != nil {
		return ArrayUFLRAResult{}, err
	}
	if satRes != nil {
		satRes.ROWInstantiations = rowInstantiations
		satRes.ExtensionalityInstantiations = extInstantiations
		satRes.BranchesExplored = branchesExplored
		satRes.CertificateVerified = VerifyArrayUFLRAModel(constraints, *satRes)
		return *satRes, nil
	}

	cert := &ArrayUFLRAUnsatCertificate{
		Root:                         proofRoot,
		ROWInstantiations:            rowInstantiations,
		ExtensionalityInstantiations: extInstantiations,
	}
	cert.Verified = VerifyArrayUFLRAUnsatCertificate(constraints, *cert)
	return ArrayUFLRAResult{
		Satisfiable:                  false,
		ROWInstantiations:            rowInstantiations,
		ExtensionalityInstantiations: extInstantiations,
		BranchesExplored:             branchesExplored,
		UnsatCertificate:             cert,
		CertificateVerified:          cert.Verified,
	}, nil
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type evalVal struct {
	isArray bool
	rat     *big.Rat
	arr     ArrayValue
}

func evalArrayUFLRAExpr(e UFLRAExpr, ratModel map[string]string, funcModel FuncInterpretation, arrayModel map[string]ArrayValue, knownArrVars map[string]bool) (evalVal, bool) {
	switch e.Kind {
	case ExprVar:
		name := strings.TrimSpace(e.Name)
		if knownArrVars[name] {
			av, ok := arrayModel[name]
			if !ok {
				return evalVal{isArray: true, arr: ArrayValue{Default: "0"}}, true
			}
			return evalVal{isArray: true, arr: normalizeArrayValue(av)}, true
		}
		s, ok := ratModel[name]
		if !ok {
			return evalVal{rat: new(big.Rat)}, true
		}
		r, err := parseExactRat(s)
		return evalVal{rat: r}, err == nil

	case ExprConst:
		r, err := parseExactRat(e.Rat)
		return evalVal{rat: r}, err == nil

	case ExprAdd:
		sum := new(big.Rat)
		for _, a := range e.Args {
			sub, ok := evalArrayUFLRAExpr(a, ratModel, funcModel, arrayModel, knownArrVars)
			if !ok || sub.isArray {
				return evalVal{}, false
			}
			sum.Add(sum, sub.rat)
		}
		return evalVal{rat: sum}, true

	case ExprSub:
		if len(e.Args) != 2 {
			return evalVal{}, false
		}
		l, okL := evalArrayUFLRAExpr(e.Args[0], ratModel, funcModel, arrayModel, knownArrVars)
		r, okR := evalArrayUFLRAExpr(e.Args[1], ratModel, funcModel, arrayModel, knownArrVars)
		if !okL || !okR || l.isArray || r.isArray {
			return evalVal{}, false
		}
		return evalVal{rat: new(big.Rat).Sub(l.rat, r.rat)}, true

	case ExprScale:
		if len(e.Args) != 1 {
			return evalVal{}, false
		}
		s, err := parseExactRat(e.Rat)
		if err != nil {
			return evalVal{}, false
		}
		sub, ok := evalArrayUFLRAExpr(e.Args[0], ratModel, funcModel, arrayModel, knownArrVars)
		if !ok || sub.isArray {
			return evalVal{}, false
		}
		return evalVal{rat: new(big.Rat).Mul(s, sub.rat)}, true

	case ExprApp:
		entries := funcModel[strings.TrimSpace(e.Name)]
		argStrs := make([]string, len(e.Args))
		for i, a := range e.Args {
			sub, ok := evalArrayUFLRAExpr(a, ratModel, funcModel, arrayModel, knownArrVars)
			if !ok || sub.isArray {
				return evalVal{}, false
			}
			argStrs[i] = sub.rat.RatString()
		}
		for _, ent := range entries {
			if len(ent.Args) != len(argStrs) {
				continue
			}
			match := true
			for i := range argStrs {
				r1, err1 := parseExactRat(ent.Args[i])
				r2, err2 := parseExactRat(argStrs[i])
				if err1 != nil || err2 != nil || r1.Cmp(r2) != 0 {
					match = false
					break
				}
			}
			if match {
				out, err := parseExactRat(ent.Value)
				return evalVal{rat: out}, err == nil
			}
		}
		return evalVal{}, false

	case ExprSelect:
		if len(e.Args) != 2 {
			return evalVal{}, false
		}
		arrV, okA := evalArrayUFLRAExpr(e.Args[0], ratModel, funcModel, arrayModel, knownArrVars)
		idxV, okI := evalArrayUFLRAExpr(e.Args[1], ratModel, funcModel, arrayModel, knownArrVars)
		if !okA || !okI || !arrV.isArray || idxV.isArray {
			return evalVal{}, false
		}
		valStr := arrV.arr.Lookup(idxV.rat.RatString())
		r, err := parseExactRat(valStr)
		return evalVal{rat: r}, err == nil

	case ExprStore:
		if len(e.Args) != 3 {
			return evalVal{}, false
		}
		arrV, okA := evalArrayUFLRAExpr(e.Args[0], ratModel, funcModel, arrayModel, knownArrVars)
		idxV, okI := evalArrayUFLRAExpr(e.Args[1], ratModel, funcModel, arrayModel, knownArrVars)
		valV, okV := evalArrayUFLRAExpr(e.Args[2], ratModel, funcModel, arrayModel, knownArrVars)
		if !okA || !okI || !okV || !arrV.isArray || idxV.isArray || valV.isArray {
			return evalVal{}, false
		}
		return evalVal{isArray: true, arr: arrayStoreValue(arrV.arr, idxV.rat, valV.rat)}, true

	default:
		return evalVal{}, false
	}
}

// VerifyArrayUFLRAModel independently checks a QF_AX / QF_AUFLRA model by evaluating all
// arithmetic, uninterpreted functions, McCarthy select/store operations, and extensional array
// equalities/disequalities directly over (RatModel, FuncModel, ArrayModel).
func VerifyArrayUFLRAModel(constraints []UFLRAConstraint, res ArrayUFLRAResult) bool {
	if !res.Satisfiable || !checkFuncModelWellDefined(res.FuncModel) {
		return false
	}
	cat := buildArrayTermCatalog(constraints)
	knownArrVars := make(map[string]bool, len(cat.arrayVars))
	for _, av := range cat.arrayVars {
		knownArrVars[av] = true
	}
	for av := range res.ArrayModel {
		knownArrVars[av] = true
	}

	for _, c := range constraints {
		lv, okL := evalArrayUFLRAExpr(c.LHS, res.RatModel, res.FuncModel, res.ArrayModel, knownArrVars)
		rv, okR := evalArrayUFLRAExpr(c.RHS, res.RatModel, res.FuncModel, res.ArrayModel, knownArrVars)
		if !okL || !okR || lv.isArray != rv.isArray {
			return false
		}
		if lv.isArray {
			eq := arrayValuesEqual(lv.arr, rv.arr)
			switch strings.TrimSpace(c.Op) {
			case "", "==", "=":
				if !eq {
					return false
				}
			case "!=":
				if eq {
					return false
				}
			default:
				return false
			}
		} else {
			if !compareRatsByOp(lv.rat, rv.rat, c.Op) {
				return false
			}
		}
	}
	return true
}

// VerifyArrayUFLRAUnsatCertificate independently machine-verifies a QF_AUFLRA refutation proof tree,
// checking every McCarthy read-over-write split, fresh extensionality Skolem split, and leaf
// UFLRAUnsatCertificate.
func VerifyArrayUFLRAUnsatCertificate(constraints []UFLRAConstraint, cert ArrayUFLRAUnsatCertificate) bool {
	if len(constraints) == 0 || cert.Root == nil {
		return false
	}
	var verifyNode func(active []UFLRAConstraint, node *ArrayUFLRAProofNode) bool
	verifyNode = func(active []UFLRAConstraint, node *ArrayUFLRAProofNode) bool {
		if node == nil {
			return false
		}
		switch node.AxiomKind {
		case "uflra_leaf":
			if node.LeafCert == nil {
				return false
			}
			lowered := lowerArrayConstraintsToUFLRA(active)
			return verifyUFLRAUnsatCertificateInternal(lowered, *node.LeafCert, true)

		case "mccarthy_row":
			if node.StoreExpr == nil || node.ReadIndex == nil || node.LeftBranch == nil || node.RightBranch == nil {
				return false
			}
			st := *node.StoreExpr
			if st.Kind != ExprStore || len(st.Args) != 3 {
				return false
			}
			a, i, v := st.Args[0], st.Args[1], st.Args[2]
			j := *node.ReadIndex
			leftActive := append(append([]UFLRAConstraint(nil), active...),
				UEq(i, j),
				UEq(Select(st, j), v),
			)
			rightActive := append(append([]UFLRAConstraint(nil), active...),
				UNeq(i, j),
				UEq(Select(st, j), Select(a, j)),
			)
			return verifyNode(leftActive, node.LeftBranch) && verifyNode(rightActive, node.RightBranch)

		case "extensionality":
			if node.LeftArray == nil || node.RightArray == nil || node.LeftBranch == nil || node.RightBranch == nil {
				return false
			}
			wName := strings.TrimSpace(node.WitnessVar)
			if wName == "" {
				return false
			}
			// Verify WitnessVar is strictly fresh with respect to all active constraints in this branch!
			activeVars := make(map[string]bool)
			for _, c := range active {
				if err := collectExprVarsAndValidate(c.LHS, true, false, activeVars); err != nil {
					return false
				}
				if err := collectExprVarsAndValidate(c.RHS, true, false, activeVars); err != nil {
					return false
				}
			}
			if activeVars[wName] {
				return false
			}
			wVar := UVar(wName)
			arrL, arrR := *node.LeftArray, *node.RightArray
			leftActive := append(append([]UFLRAConstraint(nil), active...), UEq(arrL, arrR))
			rightActive := append(append([]UFLRAConstraint(nil), active...),
				UNeq(arrL, arrR),
				UNeq(Select(arrL, wVar), Select(arrR, wVar)),
			)
			return verifyNode(leftActive, node.LeftBranch) && verifyNode(rightActive, node.RightBranch)

		default:
			return false
		}
	}

	return verifyNode(constraints, cert.Root)
}
