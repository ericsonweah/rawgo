package access

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// 1. Parameterized Contextual Caveats (AST, Parser & 3-Valued Kleene Evaluator)
// -----------------------------------------------------------------------------

// CaveatParamType identifies the schema type of a CaveatDefinition parameter.
type CaveatParamType string

const (
	CaveatParamString      CaveatParamType = "string"
	CaveatParamInt64       CaveatParamType = "int64"
	CaveatParamFloat64     CaveatParamType = "float64"
	CaveatParamBool        CaveatParamType = "bool"
	CaveatParamTimestamp   CaveatParamType = "timestamp"
	CaveatParamIPCIDR      CaveatParamType = "ip_cidr"
	CaveatParamStringSlice CaveatParamType = "string_slice"
)

func (t CaveatParamType) isValid() bool {
	switch t {
	case CaveatParamString, CaveatParamInt64, CaveatParamFloat64, CaveatParamBool,
		CaveatParamTimestamp, CaveatParamIPCIDR, CaveatParamStringSlice:
		return true
	default:
		return false
	}
}

// CaveatStatus represents the 3-valued outcome of evaluating a caveat or caveated Zanzibar graph.
type CaveatStatus string

const (
	CaveatFalse       CaveatStatus = "false"
	CaveatTrue        CaveatStatus = "true"
	CaveatConditional CaveatStatus = "conditional"
)

// CaveatEvalResult holds the 3-valued evaluation status and any missing runtime parameter names.
type CaveatEvalResult struct {
	Status        CaveatStatus `json:"status"`
	MissingParams []string     `json:"missing_params,omitempty"`
}

// CaveatOp identifies an operator in the safe, deterministic CaveatExpr AST.
type CaveatOp string

const (
	CaveatOpIdent      CaveatOp = "ident"
	CaveatOpLiteral    CaveatOp = "literal"
	CaveatOpNot        CaveatOp = "!"
	CaveatOpAnd        CaveatOp = "&&"
	CaveatOpOr         CaveatOp = "||"
	CaveatOpEq         CaveatOp = "=="
	CaveatOpNeq        CaveatOp = "!="
	CaveatOpLt         CaveatOp = "<"
	CaveatOpLte        CaveatOp = "<="
	CaveatOpGt         CaveatOp = ">"
	CaveatOpGte        CaveatOp = ">="
	CaveatOpIn         CaveatOp = "in"
	CaveatOpStartsWith CaveatOp = "starts_with"
	CaveatOpIPInCIDR   CaveatOp = "ip_in_cidr"
)

const (
	maxCaveatExprBytes = 4096
	maxCaveatASTDepth  = 32
)

// CaveatExpr is a node in the deterministic, reflection-free Caveat predicate AST.
type CaveatExpr struct {
	Op        CaveatOp        `json:"op"`
	Ident     string          `json:"ident,omitempty"`
	ParamType CaveatParamType `json:"param_type,omitempty"`
	StrVal    string          `json:"str_val,omitempty"`
	IntVal    int64           `json:"int_val,omitempty"`
	FloatVal  float64         `json:"float_val,omitempty"`
	BoolVal   bool            `json:"bool_val,omitempty"`
	SliceVal  []string        `json:"slice_val,omitempty"`
	Left      *CaveatExpr     `json:"left,omitempty"`
	Right     *CaveatExpr     `json:"right,omitempty"`
}

// Clone returns a deep copy of CaveatExpr.
func (e *CaveatExpr) Clone() *CaveatExpr {
	if e == nil {
		return nil
	}
	cp := *e
	if e.SliceVal != nil {
		cp.SliceVal = slices.Clone(e.SliceVal)
	}
	cp.Left = e.Left.Clone()
	cp.Right = e.Right.Clone()
	return &cp
}

// CaveatDefinition defines a named parameterized contextual caveat schema and predicate.
type CaveatDefinition struct {
	Name       string                     `json:"name"`
	TenantID   string                     `json:"tenant_id,omitempty"`
	ParamTypes map[string]CaveatParamType `json:"param_types"`
	Expression string                     `json:"expression,omitempty"`
	Predicate  *CaveatExpr                `json:"predicate,omitempty"`
}

// Clone returns a deep copy of CaveatDefinition.
func (d CaveatDefinition) Clone() CaveatDefinition {
	cp := CaveatDefinition{
		Name:       strings.TrimSpace(d.Name),
		TenantID:   strings.TrimSpace(d.TenantID),
		Expression: d.Expression,
		Predicate:  d.Predicate.Clone(),
	}
	if d.ParamTypes != nil {
		cp.ParamTypes = make(map[string]CaveatParamType, len(d.ParamTypes))
		for k, v := range d.ParamTypes {
			cp.ParamTypes[k] = v
		}
	}
	return cp
}

// Compile validates the CaveatDefinition, parses Expression into Predicate (if Predicate is nil),
// and binds declared parameter types onto all identifier AST nodes.
func (d CaveatDefinition) Compile() (CaveatDefinition, error) {
	cp := d.Clone()
	cp.Name = strings.TrimSpace(cp.Name)
	if cp.Name == "" || len(cp.Name) > 128 {
		return CaveatDefinition{}, fmt.Errorf("%w: invalid caveat name %q", ErrPolicyMalformed, d.Name)
	}
	if len(cp.ParamTypes) == 0 {
		return CaveatDefinition{}, fmt.Errorf("%w: caveat %q must declare at least one parameter", ErrPolicyMalformed, cp.Name)
	}
	cleanParams := make(map[string]CaveatParamType, len(cp.ParamTypes))
	for rawName, pType := range cp.ParamTypes {
		pn := strings.TrimSpace(rawName)
		if pn == "" || !pType.isValid() {
			return CaveatDefinition{}, fmt.Errorf("%w: invalid parameter %q (%q) in caveat %q", ErrPolicyMalformed, rawName, pType, cp.Name)
		}
		cleanParams[pn] = pType
	}
	cp.ParamTypes = cleanParams

	if cp.Predicate == nil {
		exprStr := strings.TrimSpace(cp.Expression)
		if exprStr == "" {
			return CaveatDefinition{}, fmt.Errorf("%w: caveat %q requires expression or predicate AST", ErrPolicyMalformed, cp.Name)
		}
		ast, err := ParseCaveatExpression(exprStr)
		if err != nil {
			return CaveatDefinition{}, err
		}
		cp.Predicate = ast
	}
	if err := bindAndValidateCaveatAST(cp.Predicate, cp.ParamTypes, 0); err != nil {
		return CaveatDefinition{}, err
	}
	return cp, nil
}

// Validate checks that CaveatDefinition compiles cleanly.
func (d CaveatDefinition) Validate() error {
	_, err := d.Compile()
	return err
}

func bindAndValidateCaveatAST(node *CaveatExpr, params map[string]CaveatParamType, depth int) error {
	if node == nil {
		return ErrPolicyMalformed
	}
	if depth > maxCaveatASTDepth {
		return ErrDepthExceeded
	}
	switch node.Op {
	case CaveatOpIdent:
		pt, ok := params[node.Ident]
		if !ok {
			return fmt.Errorf("%w: undeclared parameter %q in caveat expression", ErrPolicyMalformed, node.Ident)
		}
		node.ParamType = pt
		return nil
	case CaveatOpLiteral:
		if !node.ParamType.isValid() {
			return fmt.Errorf("%w: literal has invalid type %q", ErrPolicyMalformed, node.ParamType)
		}
		return nil
	case CaveatOpNot:
		return bindAndValidateCaveatAST(node.Left, params, depth+1)
	case CaveatOpAnd, CaveatOpOr, CaveatOpEq, CaveatOpNeq,
		CaveatOpLt, CaveatOpLte, CaveatOpGt, CaveatOpGte,
		CaveatOpIn, CaveatOpStartsWith, CaveatOpIPInCIDR:
		if err := bindAndValidateCaveatAST(node.Left, params, depth+1); err != nil {
			return err
		}
		return bindAndValidateCaveatAST(node.Right, params, depth+1)
	default:
		return fmt.Errorf("%w: unsupported caveat AST op %q", ErrPolicyMalformed, node.Op)
	}
}

// RegisterCaveat compiles and registers a CaveatDefinition inside MutationTx.
func (tx *MutationTx) RegisterCaveat(def CaveatDefinition) error {
	compiled, err := def.Compile()
	if err != nil {
		return err
	}
	snap := tx.tenant(compiled.TenantID)
	if snap.Caveats == nil {
		snap.Caveats = make(map[string]CaveatDefinition)
	}
	snap.Caveats[compiled.Name] = compiled
	return nil
}

// RegisterCaveat compiles and registers a CaveatDefinition on Engine (and persists it into
// transactional stores when backed by MemoryStore or FileStore).
func (e *Engine) RegisterCaveat(def CaveatDefinition) error {
	compiled, err := def.Compile()
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.caveats[compiled.Name] = compiled
	e.hasCaveats.Store(true)
	e.mu.Unlock()

	if ts, ok := e.store.(transactionalStore); ok {
		_, _ = ts.Update(context.Background(), func(tx *MutationTx) error {
			return tx.RegisterCaveat(compiled)
		})
	}
	e.PurgeCache()
	return nil
}

func (e *Engine) hasRegisteredCaveats() bool {
	return e.hasCaveats.Load()
}

func (e *Engine) lookupCaveatDef(snap *TenantSnapshot, name string) (CaveatDefinition, bool) {
	if snap != nil && len(snap.Caveats) > 0 {
		if def, ok := snap.Caveats[name]; ok {
			return def, true
		}
	}
	if !e.hasCaveats.Load() {
		return CaveatDefinition{}, false
	}
	e.mu.RLock()
	def, ok := e.caveats[name]
	e.mu.RUnlock()
	return def, ok
}

// -----------------------------------------------------------------------------
// Caveat Expression Lexer & Recursive-Descent Parser
// -----------------------------------------------------------------------------

type caveatTokenKind int

const (
	cTokEOF caveatTokenKind = iota
	cTokIdent
	cTokString
	cTokInt
	cTokFloat
	cTokLParen
	cTokRParen
	cTokLBracket
	cTokRBracket
	cTokComma
	cTokNot
	cTokAnd
	cTokOr
	cTokEq
	cTokNeq
	cTokLt
	cTokLte
	cTokGt
	cTokGte
)

type caveatToken struct {
	kind caveatTokenKind
	text string
}

func tokenizeCaveatExpr(src string) ([]caveatToken, error) {
	if len(src) == 0 || len(src) > maxCaveatExprBytes {
		return nil, ErrPolicyMalformed
	}
	var toks []caveatToken
	i := 0
	for i < len(src) {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		switch ch {
		case '(':
			toks = append(toks, caveatToken{kind: cTokLParen, text: "("})
			i++
		case ')':
			toks = append(toks, caveatToken{kind: cTokRParen, text: ")"})
			i++
		case '[':
			toks = append(toks, caveatToken{kind: cTokLBracket, text: "["})
			i++
		case ']':
			toks = append(toks, caveatToken{kind: cTokRBracket, text: "]"})
			i++
		case ',':
			toks = append(toks, caveatToken{kind: cTokComma, text: ","})
			i++
		case '!':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, caveatToken{kind: cTokNeq, text: "!="})
				i += 2
			} else {
				toks = append(toks, caveatToken{kind: cTokNot, text: "!"})
				i++
			}
		case '=':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, caveatToken{kind: cTokEq, text: "=="})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: unexpected '=' (use '==')", ErrPolicyMalformed)
			}
		case '&':
			if i+1 < len(src) && src[i+1] == '&' {
				toks = append(toks, caveatToken{kind: cTokAnd, text: "&&"})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: unexpected '&' (use '&&')", ErrPolicyMalformed)
			}
		case '|':
			if i+1 < len(src) && src[i+1] == '|' {
				toks = append(toks, caveatToken{kind: cTokOr, text: "||"})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: unexpected '|' (use '||')", ErrPolicyMalformed)
			}
		case '<':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, caveatToken{kind: cTokLte, text: "<="})
				i += 2
			} else {
				toks = append(toks, caveatToken{kind: cTokLt, text: "<"})
				i++
			}
		case '>':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, caveatToken{kind: cTokGte, text: ">="})
				i += 2
			} else {
				toks = append(toks, caveatToken{kind: cTokGt, text: ">"})
				i++
			}
		case '"', '\'':
			quote := ch
			i++
			var sb strings.Builder
			closed := false
			for i < len(src) {
				c := src[i]
				if c == '\\' && i+1 < len(src) {
					i++
					sb.WriteByte(src[i])
					i++
					continue
				}
				if c == quote {
					i++
					closed = true
					break
				}
				sb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated string literal in caveat", ErrPolicyMalformed)
			}
			toks = append(toks, caveatToken{kind: cTokString, text: sb.String()})
		default:
			if (ch >= '0' && ch <= '9') || (ch == '-' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
				start := i
				if ch == '-' {
					i++
				}
				isFloat := false
				for i < len(src) {
					c := src[i]
					if c >= '0' && c <= '9' {
						i++
					} else if c == '.' && !isFloat {
						isFloat = true
						i++
					} else {
						break
					}
				}
				numStr := src[start:i]
				if isFloat {
					toks = append(toks, caveatToken{kind: cTokFloat, text: numStr})
				} else {
					toks = append(toks, caveatToken{kind: cTokInt, text: numStr})
				}
				continue
			}
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' {
				start := i
				for i < len(src) {
					c := src[i]
					if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' {
						i++
					} else {
						break
					}
				}
				toks = append(toks, caveatToken{kind: cTokIdent, text: src[start:i]})
				continue
			}
			return nil, fmt.Errorf("%w: unexpected character %q in caveat expression", ErrPolicyMalformed, ch)
		}
	}
	toks = append(toks, caveatToken{kind: cTokEOF})
	return toks, nil
}

type caveatParser struct {
	toks []caveatToken
	pos  int
}

func (p *caveatParser) peek() caveatToken {
	if p.pos >= len(p.toks) {
		return caveatToken{kind: cTokEOF}
	}
	return p.toks[p.pos]
}

func (p *caveatParser) next() caveatToken {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

// ParseCaveatExpression parses a safe, deterministic caveat predicate expression into a CaveatExpr AST.
func ParseCaveatExpression(expr string) (*CaveatExpr, error) {
	toks, err := tokenizeCaveatExpr(strings.TrimSpace(expr))
	if err != nil {
		return nil, err
	}
	p := &caveatParser{toks: toks}
	root, err := p.parseOr(0)
	if err != nil {
		return nil, err
	}
	if p.peek().kind != cTokEOF {
		return nil, fmt.Errorf("%w: unexpected token %q in caveat expression", ErrPolicyMalformed, p.peek().text)
	}
	return root, nil
}

func (p *caveatParser) parseOr(depth int) (*CaveatExpr, error) {
	if depth > maxCaveatASTDepth {
		return nil, ErrDepthExceeded
	}
	left, err := p.parseAnd(depth + 1)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == cTokOr {
		p.next()
		right, err := p.parseAnd(depth + 1)
		if err != nil {
			return nil, err
		}
		left = &CaveatExpr{Op: CaveatOpOr, Left: left, Right: right}
	}
	return left, nil
}

func (p *caveatParser) parseAnd(depth int) (*CaveatExpr, error) {
	if depth > maxCaveatASTDepth {
		return nil, ErrDepthExceeded
	}
	left, err := p.parseUnary(depth + 1)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == cTokAnd {
		p.next()
		right, err := p.parseUnary(depth + 1)
		if err != nil {
			return nil, err
		}
		left = &CaveatExpr{Op: CaveatOpAnd, Left: left, Right: right}
	}
	return left, nil
}

func (p *caveatParser) parseUnary(depth int) (*CaveatExpr, error) {
	if depth > maxCaveatASTDepth {
		return nil, ErrDepthExceeded
	}
	if p.peek().kind == cTokNot {
		p.next()
		sub, err := p.parseUnary(depth + 1)
		if err != nil {
			return nil, err
		}
		return &CaveatExpr{Op: CaveatOpNot, Left: sub}, nil
	}
	return p.parseComparison(depth + 1)
}

func (p *caveatParser) parseComparison(depth int) (*CaveatExpr, error) {
	left, err := p.parsePrimary(depth + 1)
	if err != nil {
		return nil, err
	}
	tok := p.peek()
	var op CaveatOp
	switch tok.kind {
	case cTokEq:
		op = CaveatOpEq
	case cTokNeq:
		op = CaveatOpNeq
	case cTokLt:
		op = CaveatOpLt
	case cTokLte:
		op = CaveatOpLte
	case cTokGt:
		op = CaveatOpGt
	case cTokGte:
		op = CaveatOpGte
	case cTokIdent:
		switch tok.text {
		case "in":
			op = CaveatOpIn
		case "starts_with":
			op = CaveatOpStartsWith
		case "ip_in_cidr":
			op = CaveatOpIPInCIDR
		}
	}
	if op == "" {
		return left, nil
	}
	p.next()
	right, err := p.parsePrimary(depth + 1)
	if err != nil {
		return nil, err
	}
	return &CaveatExpr{Op: op, Left: left, Right: right}, nil
}

func (p *caveatParser) parsePrimary(depth int) (*CaveatExpr, error) {
	if depth > maxCaveatASTDepth {
		return nil, ErrDepthExceeded
	}
	tok := p.peek()
	switch tok.kind {
	case cTokLParen:
		p.next()
		inner, err := p.parseOr(depth + 1)
		if err != nil {
			return nil, err
		}
		if p.next().kind != cTokRParen {
			return nil, fmt.Errorf("%w: missing ')' in caveat expression", ErrPolicyMalformed)
		}
		return inner, nil

	case cTokLBracket:
		p.next()
		var items []string
		if p.peek().kind != cTokRBracket {
			for {
				elemTok := p.next()
				if elemTok.kind != cTokString {
					return nil, fmt.Errorf("%w: array literal expects string elements", ErrPolicyMalformed)
				}
				items = append(items, elemTok.text)
				if p.peek().kind == cTokComma {
					p.next()
					continue
				}
				break
			}
		}
		if p.next().kind != cTokRBracket {
			return nil, fmt.Errorf("%w: missing ']' in caveat array literal", ErrPolicyMalformed)
		}
		return &CaveatExpr{Op: CaveatOpLiteral, ParamType: CaveatParamStringSlice, SliceVal: items}, nil

	case cTokString:
		p.next()
		return &CaveatExpr{Op: CaveatOpLiteral, ParamType: CaveatParamString, StrVal: tok.text}, nil

	case cTokInt:
		p.next()
		iv, err := strconv.ParseInt(tok.text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid int64 literal %q", ErrPolicyMalformed, tok.text)
		}
		return &CaveatExpr{Op: CaveatOpLiteral, ParamType: CaveatParamInt64, IntVal: iv}, nil

	case cTokFloat:
		p.next()
		fv, err := strconv.ParseFloat(tok.text, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid float64 literal %q", ErrPolicyMalformed, tok.text)
		}
		return &CaveatExpr{Op: CaveatOpLiteral, ParamType: CaveatParamFloat64, FloatVal: fv}, nil

	case cTokIdent:
		p.next()
		if tok.text == "true" || tok.text == "false" {
			return &CaveatExpr{Op: CaveatOpLiteral, ParamType: CaveatParamBool, BoolVal: tok.text == "true"}, nil
		}
		// Support function-call form: starts_with(a, b), ip_in_cidr(ip, cidr), in(x, list)
		if p.peek().kind == cTokLParen {
			var fnOp CaveatOp
			switch tok.text {
			case "starts_with":
				fnOp = CaveatOpStartsWith
			case "ip_in_cidr":
				fnOp = CaveatOpIPInCIDR
			case "in":
				fnOp = CaveatOpIn
			default:
				return nil, fmt.Errorf("%w: unsupported caveat function %q", ErrPolicyMalformed, tok.text)
			}
			p.next() // consume '('
			arg1, err := p.parseOr(depth + 1)
			if err != nil {
				return nil, err
			}
			if p.next().kind != cTokComma {
				return nil, fmt.Errorf("%w: expected ',' in %s(...)", ErrPolicyMalformed, tok.text)
			}
			arg2, err := p.parseOr(depth + 1)
			if err != nil {
				return nil, err
			}
			if p.next().kind != cTokRParen {
				return nil, fmt.Errorf("%w: expected ')' in %s(...)", ErrPolicyMalformed, tok.text)
			}
			return &CaveatExpr{Op: fnOp, Left: arg1, Right: arg2}, nil
		}
		return &CaveatExpr{Op: CaveatOpIdent, Ident: tok.text}, nil

	default:
		return nil, fmt.Errorf("%w: unexpected token %q in caveat primary", ErrPolicyMalformed, tok.text)
	}
}

// -----------------------------------------------------------------------------
// Typed Caveat Value Resolution & 3-Valued AST Evaluator (Zero Reflection)
// -----------------------------------------------------------------------------

type typedCaveatVal struct {
	kind     CaveatParamType
	strVal   string
	intVal   int64
	floatVal float64
	boolVal  bool
	timeVal  time.Time
	sliceVal []string
}

func resolveCaveatParamValue(name string, pType CaveatParamType, tupleCtx, runtimeCtx map[string]any) (typedCaveatVal, bool, error) {
	// Security invariant: tuple-bound CaveatContext takes precedence over untrusted caller runtimeCtx!
	var raw any
	var present bool
	if tupleCtx != nil {
		raw, present = tupleCtx[name]
	}
	if !present && runtimeCtx != nil {
		raw, present = runtimeCtx[name]
	}
	if !present || raw == nil {
		return typedCaveatVal{}, false, nil
	}
	v, err := coerceCaveatValue(raw, pType)
	if err != nil {
		return typedCaveatVal{}, true, err
	}
	return v, true, nil
}

func coerceCaveatValue(raw any, pType CaveatParamType) (typedCaveatVal, error) {
	switch pType {
	case CaveatParamString:
		s, ok := raw.(string)
		if !ok {
			return typedCaveatVal{}, fmt.Errorf("%w: expected string, got %T", ErrEvaluationFailed, raw)
		}
		return typedCaveatVal{kind: CaveatParamString, strVal: s}, nil

	case CaveatParamInt64:
		switch v := raw.(type) {
		case int64:
			return typedCaveatVal{kind: CaveatParamInt64, intVal: v}, nil
		case int:
			return typedCaveatVal{kind: CaveatParamInt64, intVal: int64(v)}, nil
		case int32:
			return typedCaveatVal{kind: CaveatParamInt64, intVal: int64(v)}, nil
		case uint64:
			return typedCaveatVal{kind: CaveatParamInt64, intVal: int64(v)}, nil
		case float64:
			iv := int64(v)
			if float64(iv) != v {
				return typedCaveatVal{}, fmt.Errorf("%w: non-integer float64 %v for int64 param", ErrEvaluationFailed, v)
			}
			return typedCaveatVal{kind: CaveatParamInt64, intVal: iv}, nil
		case json.Number:
			iv, err := v.Int64()
			if err != nil {
				return typedCaveatVal{}, fmt.Errorf("%w: %v", ErrEvaluationFailed, err)
			}
			return typedCaveatVal{kind: CaveatParamInt64, intVal: iv}, nil
		case string:
			iv, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return typedCaveatVal{}, fmt.Errorf("%w: invalid int64 %q", ErrEvaluationFailed, v)
			}
			return typedCaveatVal{kind: CaveatParamInt64, intVal: iv}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected int64, got %T", ErrEvaluationFailed, raw)
		}

	case CaveatParamFloat64:
		switch v := raw.(type) {
		case float64:
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: v}, nil
		case float32:
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: float64(v)}, nil
		case int64:
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: float64(v)}, nil
		case int:
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: float64(v)}, nil
		case json.Number:
			fv, err := v.Float64()
			if err != nil {
				return typedCaveatVal{}, fmt.Errorf("%w: %v", ErrEvaluationFailed, err)
			}
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: fv}, nil
		case string:
			fv, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return typedCaveatVal{}, fmt.Errorf("%w: invalid float64 %q", ErrEvaluationFailed, v)
			}
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: fv}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected float64, got %T", ErrEvaluationFailed, raw)
		}

	case CaveatParamBool:
		switch v := raw.(type) {
		case bool:
			return typedCaveatVal{kind: CaveatParamBool, boolVal: v}, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return typedCaveatVal{}, fmt.Errorf("%w: invalid bool %q", ErrEvaluationFailed, v)
			}
			return typedCaveatVal{kind: CaveatParamBool, boolVal: b}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected bool, got %T", ErrEvaluationFailed, raw)
		}

	case CaveatParamTimestamp:
		switch v := raw.(type) {
		case time.Time:
			return typedCaveatVal{kind: CaveatParamTimestamp, timeVal: v.UTC()}, nil
		case int64:
			return typedCaveatVal{kind: CaveatParamTimestamp, timeVal: time.Unix(v, 0).UTC()}, nil
		case int:
			return typedCaveatVal{kind: CaveatParamTimestamp, timeVal: time.Unix(int64(v), 0).UTC()}, nil
		case float64:
			return typedCaveatVal{kind: CaveatParamTimestamp, timeVal: time.Unix(int64(v), 0).UTC()}, nil
		case string:
			ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
			if err != nil {
				ts, err = time.Parse(time.RFC3339, strings.TrimSpace(v))
				if err != nil {
					return typedCaveatVal{}, fmt.Errorf("%w: invalid RFC3339 timestamp %q", ErrEvaluationFailed, v)
				}
			}
			return typedCaveatVal{kind: CaveatParamTimestamp, timeVal: ts.UTC()}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected timestamp, got %T", ErrEvaluationFailed, raw)
		}

	case CaveatParamIPCIDR:
		switch v := raw.(type) {
		case netip.Addr:
			return typedCaveatVal{kind: CaveatParamIPCIDR, strVal: v.Unmap().String()}, nil
		case netip.Prefix:
			return typedCaveatVal{kind: CaveatParamIPCIDR, strVal: v.String()}, nil
		case string:
			s := strings.TrimSpace(v)
			if strings.IndexByte(s, '/') >= 0 {
				if _, err := netip.ParsePrefix(s); err != nil {
					return typedCaveatVal{}, fmt.Errorf("%w: invalid CIDR %q", ErrEvaluationFailed, s)
				}
			} else {
				if _, err := netip.ParseAddr(s); err != nil {
					return typedCaveatVal{}, fmt.Errorf("%w: invalid IP %q", ErrEvaluationFailed, s)
				}
			}
			return typedCaveatVal{kind: CaveatParamIPCIDR, strVal: s}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected ip_cidr, got %T", ErrEvaluationFailed, raw)
		}

	case CaveatParamStringSlice:
		switch v := raw.(type) {
		case []string:
			return typedCaveatVal{kind: CaveatParamStringSlice, sliceVal: v}, nil
		case []any:
			out := make([]string, len(v))
			for i := range v {
				s, ok := v[i].(string)
				if !ok {
					return typedCaveatVal{}, fmt.Errorf("%w: string_slice element %d is %T", ErrEvaluationFailed, i, v[i])
				}
				out[i] = s
			}
			return typedCaveatVal{kind: CaveatParamStringSlice, sliceVal: out}, nil
		case string:
			trimmed := strings.TrimSpace(v)
			if strings.HasPrefix(trimmed, "[") {
				var arr []string
				if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
					return typedCaveatVal{}, fmt.Errorf("%w: invalid JSON string_slice %q", ErrEvaluationFailed, v)
				}
				return typedCaveatVal{kind: CaveatParamStringSlice, sliceVal: arr}, nil
			}
			if trimmed == "" {
				return typedCaveatVal{kind: CaveatParamStringSlice}, nil
			}
			parts := strings.Split(trimmed, ",")
			for i := range parts {
				parts[i] = strings.TrimSpace(parts[i])
			}
			return typedCaveatVal{kind: CaveatParamStringSlice, sliceVal: parts}, nil
		default:
			return typedCaveatVal{}, fmt.Errorf("%w: expected string_slice, got %T", ErrEvaluationFailed, raw)
		}
	}
	return typedCaveatVal{}, ErrEvaluationFailed
}

// EvaluateCaveat evaluates a compiled CaveatDefinition under Kleene 3-valued logic (`CaveatTrue`,
// `CaveatFalse`, `CaveatConditional` with sorted `MissingParams`), giving precedence to tupleCtx over runtimeCtx.
func EvaluateCaveat(def CaveatDefinition, tupleCtx, runtimeCtx map[string]any) (CaveatEvalResult, error) {
	if def.Predicate == nil {
		var err error
		def, err = def.Compile()
		if err != nil {
			return CaveatEvalResult{Status: CaveatFalse}, err
		}
	}
	res, err := evalCaveatBoolNode(def.Predicate, def.ParamTypes, tupleCtx, runtimeCtx)
	if err != nil {
		return CaveatEvalResult{Status: CaveatFalse}, err
	}
	if res.Status == CaveatConditional && len(res.MissingParams) > 1 {
		res.MissingParams = dedupSortStrings(res.MissingParams)
	}
	return res, nil
}

func evalCaveatBoolNode(node *CaveatExpr, params map[string]CaveatParamType, tupleCtx, runtimeCtx map[string]any) (CaveatEvalResult, error) {
	switch node.Op {
	case CaveatOpLiteral:
		if node.ParamType != CaveatParamBool {
			return CaveatEvalResult{}, fmt.Errorf("%w: non-boolean literal in boolean position", ErrEvaluationFailed)
		}
		if node.BoolVal {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		return CaveatEvalResult{Status: CaveatFalse}, nil

	case CaveatOpIdent:
		pt := node.ParamType
		if pt == "" {
			pt = params[node.Ident]
		}
		val, ok, err := resolveCaveatParamValue(node.Ident, pt, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if !ok {
			return CaveatEvalResult{Status: CaveatConditional, MissingParams: []string{node.Ident}}, nil
		}
		if val.kind != CaveatParamBool {
			return CaveatEvalResult{}, fmt.Errorf("%w: parameter %q is %s, expected bool", ErrEvaluationFailed, node.Ident, val.kind)
		}
		if val.boolVal {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		return CaveatEvalResult{Status: CaveatFalse}, nil

	case CaveatOpNot:
		sub, err := evalCaveatBoolNode(node.Left, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		switch sub.Status {
		case CaveatTrue:
			return CaveatEvalResult{Status: CaveatFalse}, nil
		case CaveatFalse:
			return CaveatEvalResult{Status: CaveatTrue}, nil
		default:
			return sub, nil
		}

	case CaveatOpAnd:
		left, err := evalCaveatBoolNode(node.Left, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if left.Status == CaveatFalse {
			return CaveatEvalResult{Status: CaveatFalse}, nil
		}
		right, err := evalCaveatBoolNode(node.Right, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if right.Status == CaveatFalse {
			return CaveatEvalResult{Status: CaveatFalse}, nil
		}
		if left.Status == CaveatTrue && right.Status == CaveatTrue {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		return CaveatEvalResult{
			Status:        CaveatConditional,
			MissingParams: mergeMissingSlices(left.MissingParams, right.MissingParams),
		}, nil

	case CaveatOpOr:
		left, err := evalCaveatBoolNode(node.Left, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if left.Status == CaveatTrue {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		right, err := evalCaveatBoolNode(node.Right, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if right.Status == CaveatTrue {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		if left.Status == CaveatFalse && right.Status == CaveatFalse {
			return CaveatEvalResult{Status: CaveatFalse}, nil
		}
		return CaveatEvalResult{
			Status:        CaveatConditional,
			MissingParams: mergeMissingSlices(left.MissingParams, right.MissingParams),
		}, nil

	default:
		// Binary value comparison / domain predicate
		lVal, lMissing, err := evalCaveatValueOperand(node.Left, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		rVal, rMissing, err := evalCaveatValueOperand(node.Right, params, tupleCtx, runtimeCtx)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if len(lMissing) > 0 || len(rMissing) > 0 {
			return CaveatEvalResult{
				Status:        CaveatConditional,
				MissingParams: mergeMissingSlices(lMissing, rMissing),
			}, nil
		}
		matched, err := compareCaveatValues(node.Op, lVal, rVal)
		if err != nil {
			return CaveatEvalResult{}, err
		}
		if matched {
			return CaveatEvalResult{Status: CaveatTrue}, nil
		}
		return CaveatEvalResult{Status: CaveatFalse}, nil
	}
}

func evalCaveatValueOperand(node *CaveatExpr, params map[string]CaveatParamType, tupleCtx, runtimeCtx map[string]any) (typedCaveatVal, []string, error) {
	if node.Op == CaveatOpLiteral {
		switch node.ParamType {
		case CaveatParamString:
			return typedCaveatVal{kind: CaveatParamString, strVal: node.StrVal}, nil, nil
		case CaveatParamInt64:
			return typedCaveatVal{kind: CaveatParamInt64, intVal: node.IntVal}, nil, nil
		case CaveatParamFloat64:
			return typedCaveatVal{kind: CaveatParamFloat64, floatVal: node.FloatVal}, nil, nil
		case CaveatParamBool:
			return typedCaveatVal{kind: CaveatParamBool, boolVal: node.BoolVal}, nil, nil
		case CaveatParamStringSlice:
			return typedCaveatVal{kind: CaveatParamStringSlice, sliceVal: node.SliceVal}, nil, nil
		default:
			return typedCaveatVal{}, nil, ErrEvaluationFailed
		}
	}
	if node.Op == CaveatOpIdent {
		pt := node.ParamType
		if pt == "" {
			pt = params[node.Ident]
		}
		v, ok, err := resolveCaveatParamValue(node.Ident, pt, tupleCtx, runtimeCtx)
		if err != nil {
			return typedCaveatVal{}, nil, err
		}
		if !ok {
			return typedCaveatVal{}, []string{node.Ident}, nil
		}
		return v, nil, nil
	}
	return typedCaveatVal{}, nil, fmt.Errorf("%w: unexpected expression %q as value operand", ErrEvaluationFailed, node.Op)
}

func compareCaveatValues(op CaveatOp, left, right typedCaveatVal) (bool, error) {
	switch op {
	case CaveatOpStartsWith:
		if left.kind != CaveatParamString || right.kind != CaveatParamString {
			return false, fmt.Errorf("%w: starts_with requires string operands", ErrEvaluationFailed)
		}
		return strings.HasPrefix(left.strVal, right.strVal), nil

	case CaveatOpIn:
		if right.kind != CaveatParamStringSlice {
			return false, fmt.Errorf("%w: 'in' requires string_slice right operand", ErrEvaluationFailed)
		}
		needle := left.strVal
		if left.kind != CaveatParamString && left.kind != CaveatParamIPCIDR {
			return false, fmt.Errorf("%w: 'in' requires string left operand", ErrEvaluationFailed)
		}
		return slices.Contains(right.sliceVal, needle), nil

	case CaveatOpIPInCIDR:
		ipStr := left.strVal
		if left.kind != CaveatParamIPCIDR && left.kind != CaveatParamString {
			return false, fmt.Errorf("%w: ip_in_cidr requires ip_cidr or string IP left operand", ErrEvaluationFailed)
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
		if err != nil {
			return false, fmt.Errorf("%w: invalid IP %q in ip_in_cidr", ErrEvaluationFailed, ipStr)
		}
		addr = addr.Unmap()
		if right.kind == CaveatParamStringSlice {
			for _, cidrStr := range right.sliceVal {
				pfx, err := parseAddrOrPrefix(cidrStr)
				if err != nil {
					return false, err
				}
				if pfx.Contains(addr) {
					return true, nil
				}
			}
			return false, nil
		}
		if right.kind != CaveatParamIPCIDR && right.kind != CaveatParamString {
			return false, fmt.Errorf("%w: ip_in_cidr requires ip_cidr, string, or string_slice right operand", ErrEvaluationFailed)
		}
		pfx, err := parseAddrOrPrefix(right.strVal)
		if err != nil {
			return false, err
		}
		return pfx.Contains(addr), nil
	}

	// Timestamp comparison (supports timestamp literal written as RFC3339 string too!)
	if left.kind == CaveatParamTimestamp || right.kind == CaveatParamTimestamp {
		lt, err := asTimestampVal(left)
		if err != nil {
			return false, err
		}
		rt, err := asTimestampVal(right)
		if err != nil {
			return false, err
		}
		switch op {
		case CaveatOpEq:
			return lt.Equal(rt), nil
		case CaveatOpNeq:
			return !lt.Equal(rt), nil
		case CaveatOpLt:
			return lt.Before(rt), nil
		case CaveatOpLte:
			return !lt.After(rt), nil
		case CaveatOpGt:
			return lt.After(rt), nil
		case CaveatOpGte:
			return !lt.Before(rt), nil
		}
	}

	// Numeric comparison (int64 / float64)
	if isNumericKind(left.kind) && isNumericKind(right.kind) {
		if left.kind == CaveatParamInt64 && right.kind == CaveatParamInt64 {
			switch op {
			case CaveatOpEq:
				return left.intVal == right.intVal, nil
			case CaveatOpNeq:
				return left.intVal != right.intVal, nil
			case CaveatOpLt:
				return left.intVal < right.intVal, nil
			case CaveatOpLte:
				return left.intVal <= right.intVal, nil
			case CaveatOpGt:
				return left.intVal > right.intVal, nil
			case CaveatOpGte:
				return left.intVal >= right.intVal, nil
			}
		}
		lf := asFloatVal(left)
		rf := asFloatVal(right)
		switch op {
		case CaveatOpEq:
			return lf == rf, nil
		case CaveatOpNeq:
			return lf != rf, nil
		case CaveatOpLt:
			return lf < rf, nil
		case CaveatOpLte:
			return lf <= rf, nil
		case CaveatOpGt:
			return lf > rf, nil
		case CaveatOpGte:
			return lf >= rf, nil
		}
	}

	// String / IP equality & ordering
	if (left.kind == CaveatParamString || left.kind == CaveatParamIPCIDR) &&
		(right.kind == CaveatParamString || right.kind == CaveatParamIPCIDR) {
		switch op {
		case CaveatOpEq:
			return left.strVal == right.strVal, nil
		case CaveatOpNeq:
			return left.strVal != right.strVal, nil
		case CaveatOpLt:
			return left.strVal < right.strVal, nil
		case CaveatOpLte:
			return left.strVal <= right.strVal, nil
		case CaveatOpGt:
			return left.strVal > right.strVal, nil
		case CaveatOpGte:
			return left.strVal >= right.strVal, nil
		}
	}

	// Bool equality
	if left.kind == CaveatParamBool && right.kind == CaveatParamBool {
		switch op {
		case CaveatOpEq:
			return left.boolVal == right.boolVal, nil
		case CaveatOpNeq:
			return left.boolVal != right.boolVal, nil
		}
	}

	// StringSlice equality
	if left.kind == CaveatParamStringSlice && right.kind == CaveatParamStringSlice {
		switch op {
		case CaveatOpEq:
			return slices.Equal(left.sliceVal, right.sliceVal), nil
		case CaveatOpNeq:
			return !slices.Equal(left.sliceVal, right.sliceVal), nil
		}
	}

	return false, fmt.Errorf("%w: incompatible types %s and %s for %s", ErrEvaluationFailed, left.kind, right.kind, op)
}

func parseAddrOrPrefix(s string) (netip.Prefix, error) {
	clean := strings.TrimSpace(s)
	if strings.IndexByte(clean, '/') >= 0 {
		p, err := netip.ParsePrefix(clean)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("%w: invalid CIDR %q", ErrEvaluationFailed, s)
		}
		return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()), nil
	}
	a, err := netip.ParseAddr(clean)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: invalid IP %q", ErrEvaluationFailed, s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func asTimestampVal(v typedCaveatVal) (time.Time, error) {
	if v.kind == CaveatParamTimestamp {
		return v.timeVal, nil
	}
	if v.kind == CaveatParamString {
		c, err := coerceCaveatValue(v.strVal, CaveatParamTimestamp)
		return c.timeVal, err
	}
	return time.Time{}, ErrEvaluationFailed
}

func isNumericKind(k CaveatParamType) bool {
	return k == CaveatParamInt64 || k == CaveatParamFloat64
}

func asFloatVal(v typedCaveatVal) float64 {
	if v.kind == CaveatParamInt64 {
		return float64(v.intVal)
	}
	return v.floatVal
}

func mergeMissingSlices(a, b []string) []string {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	combined := make([]string, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	return dedupSortStrings(combined)
}

func dedupSortStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	cp := slices.Clone(in)
	sort.Strings(cp)
	return slices.Compact(cp)
}

func kleeneAnd(a, b CaveatEvalResult) CaveatEvalResult {
	if a.Status == CaveatFalse || b.Status == CaveatFalse {
		return CaveatEvalResult{Status: CaveatFalse}
	}
	if a.Status == CaveatTrue && b.Status == CaveatTrue {
		return CaveatEvalResult{Status: CaveatTrue}
	}
	return CaveatEvalResult{
		Status:        CaveatConditional,
		MissingParams: mergeMissingSlices(a.MissingParams, b.MissingParams),
	}
}

func kleeneOr(a, b CaveatEvalResult) CaveatEvalResult {
	if a.Status == CaveatTrue || b.Status == CaveatTrue {
		return CaveatEvalResult{Status: CaveatTrue}
	}
	if a.Status == CaveatFalse && b.Status == CaveatFalse {
		return CaveatEvalResult{Status: CaveatFalse}
	}
	return CaveatEvalResult{
		Status:        CaveatConditional,
		MissingParams: mergeMissingSlices(a.MissingParams, b.MissingParams),
	}
}

func parseCaveatContextJSON(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func cloneCaveatMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch s := v.(type) {
		case []string:
			out[k] = slices.Clone(s)
		case []any:
			out[k] = slices.Clone(s)
		case map[string]any:
			out[k] = cloneCaveatMap(s)
		default:
			out[k] = v
		}
	}
	return out
}

func caveatMapsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || fmt.Sprintf("%T:%v", va, va) != fmt.Sprintf("%T:%v", vb, vb) {
			return false
		}
	}
	return true
}

// -----------------------------------------------------------------------------
// 2. Epoch-Coherent `LeopardGroupIndex` & Reverse Tuple Reachability Index
// -----------------------------------------------------------------------------

type objRelEdge struct {
	resType  string
	resID    string
	relation string
}

type snapshotGraphIndex struct {
	epoch   uint64
	leopard *LeopardGroupIndex
	reverse *reverseTupleIndex
}

type reverseTupleIndex struct {
	bySubject    map[string][]objRelEdge // "subjectType:subjectID" -> objects referencing it
	allIDsByType map[string][]string     // resourceType -> sorted unique resource IDs
}

// LeopardGroupIndex is an immutable, epoch-coherent transitive membership and role-DAG index
// attached lazily to a TenantSnapshot epoch. It accelerates arbitrarily deep (e.g. 12-hop) nested
// `group#member` checks to O(1) bitset lookups and invalidates automatically on any MutationTx epoch bump.
type LeopardGroupIndex struct {
	epoch               uint64
	groupToID           map[string]int      // groupID -> dense [0..numGroups)
	idToGroup           []string            // dense ID -> groupID
	memberToID          map[string]int      // "subjectType:subjectID" -> dense [0..numMembers)
	userToID            map[string]int      // fast-path for subjectType == "user": userID -> dense member ID
	idToMember          []string            // dense ID -> "subjectType:subjectID"
	groupMemberBits     [][]uint64          // groupDenseID -> bitset of unconditional transitive members
	memberGroupsSorted  [][]string          // memberDenseID -> sorted slice of transitive groupIDs
	groupMembersSorted  [][]string          // groupDenseID -> sorted slice of transitive "subjectType:subjectID"
	caveatedGroups      map[string]bool     // groups whose membership subgraph contains any caveated edge
	customGroupSchema   bool                // true if "group" schema defines custom rewrite expressions on "member"
	roleTransitiveAncs  map[string][]string // roleName -> deterministic transitive role closure
}

// Epoch returns the TenantSnapshot epoch for which this LeopardGroupIndex was built.
func (idx *LeopardGroupIndex) Epoch() uint64 {
	if idx == nil {
		return 0
	}
	return idx.epoch
}

// CheckGroupTransitive reports in O(1) bitset time whether `(subjectType, subjectID)` is an
// unconditional transitive member of `group:groupID` at this snapshot epoch.
func (idx *LeopardGroupIndex) CheckGroupTransitive(subjectType, subjectID, groupID string) bool {
	if idx == nil {
		return false
	}
	gid, ok := idx.groupToID[groupID]
	if !ok {
		return false
	}
	var mid int
	var mOK bool
	if subjectType == "" || subjectType == "user" {
		mid, mOK = idx.userToID[subjectID]
		if !mOK {
			mid, mOK = idx.userToID["*"]
		}
	} else {
		mid, mOK = idx.memberToID[subjectType+":"+subjectID]
		if !mOK {
			mid, mOK = idx.memberToID[subjectType+":*"]
		}
	}
	if !mOK {
		return false
	}
	word := mid >> 6
	bit := uint(mid & 63)
	bits := idx.groupMemberBits[gid]
	return word < len(bits) && (bits[word]&(uint64(1)<<bit)) != 0
}

// TransitiveGroupsForMember returns the precomputed sorted slice of group IDs to which
// `(subjectType, subjectID)` transitively belongs via unconditional `group#member` edges.
func (idx *LeopardGroupIndex) TransitiveGroupsForMember(subjectType, subjectID string) []string {
	if idx == nil {
		return nil
	}
	var mid int
	var ok bool
	if subjectType == "" || subjectType == "user" {
		mid, ok = idx.userToID[subjectID]
	} else {
		mid, ok = idx.memberToID[subjectType+":"+subjectID]
	}
	if !ok || mid >= len(idx.memberGroupsSorted) {
		return nil
	}
	return idx.memberGroupsSorted[mid]
}

// TransitiveMembersOfGroup returns the precomputed sorted slice of `"subjectType:subjectID"`
// members transitively belonging to `group:groupID`.
func (idx *LeopardGroupIndex) TransitiveMembersOfGroup(groupID string) []string {
	if idx == nil {
		return nil
	}
	gid, ok := idx.groupToID[groupID]
	if !ok || gid >= len(idx.groupMembersSorted) {
		return nil
	}
	return idx.groupMembersSorted[gid]
}

// GroupHasCaveats reports whether `group:groupID` (or any nested subgroup inside it) has caveated
// membership tuples or custom group rewrite rules requiring dynamic evaluation.
func (idx *LeopardGroupIndex) GroupHasCaveats(groupID string) bool {
	if idx == nil {
		return false
	}
	return idx.customGroupSchema || idx.caveatedGroups[groupID]
}

// LeopardIndex returns (building once per epoch via lock-free atomic caching) the LeopardGroupIndex for snap.
func (snap *TenantSnapshot) LeopardIndex() *LeopardGroupIndex {
	if snap == nil {
		return nil
	}
	return snap.ensureGraphIndex().leopard
}

// LeopardIndex returns the current epoch-coherent LeopardGroupIndex for tenantID.
func (e *Engine) LeopardIndex(ctx context.Context, tenantID string) (*LeopardGroupIndex, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap, _, err := e.store.Snapshot(ctx, NormalizeTenant(tenantID))
	if err != nil || snap == nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return snap.LeopardIndex(), nil
}

func (snap *TenantSnapshot) ensureGraphIndex() *snapshotGraphIndex {
	if cur := snap.graphIdx.Load(); cur != nil && cur.epoch == snap.Epoch {
		return cur
	}
	built := buildSnapshotGraphIndex(snap)
	if snap.graphIdx.CompareAndSwap(nil, built) {
		return built
	}
	if cur := snap.graphIdx.Load(); cur != nil && cur.epoch == snap.Epoch {
		return cur
	}
	snap.graphIdx.Store(built)
	return built
}

func buildSnapshotGraphIndex(snap *TenantSnapshot) *snapshotGraphIndex {
	revBySubj := make(map[string][]objRelEdge, len(snap.TuplesByObj))
	idsByTypeSet := make(map[string]map[string]struct{})

	groupToID := make(map[string]int)
	var idToGroup []string
	memberToID := make(map[string]int)
	userToID := make(map[string]int)
	var idToMember []string

	ensureGroup := func(gid string) int {
		if id, ok := groupToID[gid]; ok {
			return id
		}
		id := len(idToGroup)
		groupToID[gid] = id
		idToGroup = append(idToGroup, gid)
		return id
	}
	ensureMember := func(subjType, subjID string) int {
		key := subjType + ":" + subjID
		if id, ok := memberToID[key]; ok {
			return id
		}
		id := len(idToMember)
		memberToID[key] = id
		if subjType == "user" {
			userToID[subjID] = id
		}
		idToMember = append(idToMember, key)
		return id
	}

	type rawGroupSubEdge struct {
		parentGroup int
		childGroup  int
	}
	type rawGroupLeafEdge struct {
		parentGroup int
		memberID    int
	}
	var subEdges []rawGroupSubEdge
	var leafEdges []rawGroupLeafEdge
	directCaveatedGroup := make(map[int]bool)

	for objKey, tuples := range snap.TuplesByObj {
		resType, resID, ok := strings.Cut(objKey, ":")
		if !ok || resType == "" || resID == "" {
			continue
		}
		tSet := idsByTypeSet[resType]
		if tSet == nil {
			tSet = make(map[string]struct{})
			idsByTypeSet[resType] = tSet
		}
		tSet[resID] = struct{}{}

		for _, t := range tuples {
			subjBaseKey := t.SubjectType + ":" + t.SubjectID
			revBySubj[subjBaseKey] = append(revBySubj[subjBaseKey], objRelEdge{
				resType:  resType,
				resID:    resID,
				relation: t.Relation,
			})

			if resType == "group" && t.Relation == "member" {
				pg := ensureGroup(resID)
				if t.CaveatName != "" || t.Condition != "" {
					directCaveatedGroup[pg] = true
					continue
				}
				if t.SubjectRelation != "" && !(t.SubjectType == "group" && t.SubjectRelation == "member") {
					// Arbitrary non-group userset (e.g. team:core#lead) requires dynamic evaluation fallback
					directCaveatedGroup[pg] = true
					continue
				}
				// Record every member (including nested group:child) as a direct member leaf!
				mid := ensureMember(t.SubjectType, t.SubjectID)
				leafEdges = append(leafEdges, rawGroupLeafEdge{parentGroup: pg, memberID: mid})
				// Nested group edge: group:parent#member@group:child[#member]
				if t.SubjectType == "group" {
					cg := ensureGroup(t.SubjectID)
					subEdges = append(subEdges, rawGroupSubEdge{parentGroup: pg, childGroup: cg})
				}
			}
		}
	}

	numGroups := len(idToGroup)
	numMembers := len(idToMember)
	wordsPerGroup := (numMembers + 63) >> 6

	groupBits := make([][]uint64, numGroups)
	for g := 0; g < numGroups; g++ {
		if wordsPerGroup > 0 {
			groupBits[g] = make([]uint64, wordsPerGroup)
		}
	}
	for _, le := range leafEdges {
		groupBits[le.parentGroup][le.memberID>>6] |= uint64(1) << uint(le.memberID&63)
	}

	// Fixed-point bitset propagation across arbitrarily deep / cyclic group hierarchies:
	// parentGroup inherits all member bits (and caveated flag) of childGroup.
	caveatedGroupFlag := make([]bool, numGroups)
	for g := range directCaveatedGroup {
		caveatedGroupFlag[g] = true
	}

	changed := true
	for changed {
		changed = false
		for _, e := range subEdges {
			pBits := groupBits[e.parentGroup]
			cBits := groupBits[e.childGroup]
			for w := 0; w < wordsPerGroup; w++ {
				merged := pBits[w] | cBits[w]
				if merged != pBits[w] {
					pBits[w] = merged
					changed = true
				}
			}
			if caveatedGroupFlag[e.childGroup] && !caveatedGroupFlag[e.parentGroup] {
				caveatedGroupFlag[e.parentGroup] = true
				changed = true
			}
		}
	}

	caveatedGroupsMap := make(map[string]bool)
	groupMembersSorted := make([][]string, numGroups)
	memberGroupsSet := make([][]string, numMembers)

	for g := 0; g < numGroups; g++ {
		gName := idToGroup[g]
		if caveatedGroupFlag[g] {
			caveatedGroupsMap[gName] = true
		}
		var mList []string
		bits := groupBits[g]
		for m := 0; m < numMembers; m++ {
			if (bits[m>>6] & (uint64(1) << uint(m&63))) != 0 {
				mList = append(mList, idToMember[m])
				memberGroupsSet[m] = append(memberGroupsSet[m], gName)
			}
		}
		sort.Strings(mList)
		groupMembersSorted[g] = mList
	}
	for m := 0; m < numMembers; m++ {
		sort.Strings(memberGroupsSet[m])
	}

	customGroupSchema := false
	if gs, ok := snap.Schemas["group"]; ok {
		if r, has := gs.Relations["member"]; has && r.Op != "" && r.Op != RewriteThis {
			customGroupSchema = true
		}
		if _, has := gs.ComputedPermissions["member"]; has {
			customGroupSchema = true
		}
	}

	// Precompute Role-DAG transitive closures
	roleClosures := make(map[string][]string, len(snap.Roles))
	for roleName := range snap.Roles {
		visited := make(map[string]bool, 8)
		var closure []string
		var walk func(rn string, depth int)
		walk = func(rn string, depth int) {
			if depth > DefaultMaxHierarchyDepth || visited[rn] {
				return
			}
			visited[rn] = true
			closure = append(closure, rn)
			if def, exists := snap.Roles[rn]; exists {
				for _, p := range def.Parents {
					walk(p, depth+1)
				}
			}
		}
		walk(roleName, 0)
		roleClosures[roleName] = closure
	}

	allIDsByType := make(map[string][]string, len(idsByTypeSet))
	for rt, set := range idsByTypeSet {
		sorted := make([]string, 0, len(set))
		for id := range set {
			sorted = append(sorted, id)
		}
		sort.Strings(sorted)
		allIDsByType[rt] = sorted
	}

	return &snapshotGraphIndex{
		epoch: snap.Epoch,
		leopard: &LeopardGroupIndex{
			epoch:              snap.Epoch,
			groupToID:          groupToID,
			idToGroup:          idToGroup,
			memberToID:         memberToID,
			userToID:           userToID,
			idToMember:         idToMember,
			groupMemberBits:    groupBits,
			memberGroupsSorted: memberGroupsSet,
			groupMembersSorted: groupMembersSorted,
			caveatedGroups:     caveatedGroupsMap,
			customGroupSchema:  customGroupSchema,
			roleTransitiveAncs: roleClosures,
		},
		reverse: &reverseTupleIndex{
			bySubject:    revBySubj,
			allIDsByType: allIDsByType,
		},
	}
}

// -----------------------------------------------------------------------------
// 3. 3-Valued Caveat-Aware Zanzibar Evaluator (`EvaluateCaveatedZanzibar` + `Engine.Evaluate`)
// -----------------------------------------------------------------------------

// CaveatDecision describes the 3-valued result of `EvaluateCaveatedZanzibar`.
type CaveatDecision struct {
	Status         CaveatStatus `json:"status"`
	Allowed        bool         `json:"allowed"`
	Conditional    bool         `json:"conditional"`
	MissingParams  []string     `json:"missing_params,omitempty"`
	MatchedCaveat  string       `json:"matched_caveat,omitempty"`
	ResolutionPath []string     `json:"resolution_path,omitempty"`
	Zookie         string       `json:"zookie"`
	Epoch          uint64       `json:"epoch"`
}

// EvaluateCaveatedZanzibar delegates to eng.EvaluateCaveatedZanzibar for package-level callers.
func EvaluateCaveatedZanzibar(ctx context.Context, eng *Engine, req CheckRequest) (CaveatDecision, error) {
	if eng == nil {
		return CaveatDecision{}, ErrInvalidInput
	}
	return eng.EvaluateCaveatedZanzibar(ctx, req)
}

// EvaluateCaveatedZanzibar executes a full 3-valued Zanzibar graph reachability and caveat evaluation,
// reporting `CaveatTrue` (unconditionally granted), `CaveatFalse` (denied), or `CaveatConditional`
// (conditionally granted pending `MissingParams`).
func (e *Engine) EvaluateCaveatedZanzibar(ctx context.Context, req CheckRequest) (CaveatDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CaveatDecision{}, err
	}
	tenantID := NormalizeTenant(req.TenantID)
	resType := strings.TrimSpace(req.ResourceType)
	resID := strings.TrimSpace(req.ResourceID)
	rel := strings.TrimSpace(req.Relation)
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	subjID := strings.TrimSpace(req.SubjectID)
	subjRel := strings.TrimSpace(req.SubjectRelation)
	if resType == "" || resID == "" || rel == "" || subjID == "" {
		return CaveatDecision{}, ErrInvalidInput
	}

	if req.MinZookie != "" {
		zTenant, minEpoch, err := ParseZookie(req.MinZookie)
		if err != nil {
			return CaveatDecision{}, err
		}
		if zTenant != tenantID {
			return CaveatDecision{}, ErrTenantMismatch
		}
		curEpoch, err := e.store.Epoch(ctx)
		if err != nil {
			return CaveatDecision{}, err
		}
		if curEpoch < minEpoch {
			return CaveatDecision{}, fmt.Errorf("%w: store epoch %d < required zookie epoch %d", ErrStoreUnavailable, curEpoch, minEpoch)
		}
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return CaveatDecision{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	effectiveRoles := slices.Clone(req.EffectiveRoles)
	if subjType == "user" {
		roles, rErr := collectEffectiveRoles(snap, Subject{ID: subjID, TenantID: tenantID, Roles: effectiveRoles}, "", e.now(time.Time{}), e.cfg.MaxHierarchyDepth)
		if rErr == nil {
			effectiveRoles = roles
		}
	}

	ev := &caveatedEvaluator{
		eng:             e,
		snap:            snap,
		contextualByObj: indexContextualTuples(req.ContextualTuples),
		runtimeCtx:      req.Context,
		subjType:        subjType,
		subjID:          subjID,
		subjRel:         subjRel,
		effectiveRoles:  effectiveRoles,
		maxSteps:        e.cfg.MaxTraversalSteps,
		useLeopard:      !e.cfg.DisableLeopardIndex,
		needProof:       true,
		visited:         make(map[string]bool, 16),
	}
	if ev.useLeopard {
		ev.leopard = snap.LeopardIndex()
	}

	res, caveatName, path, evalErr := ev.checkObjectRelation3(resType, resID, rel)
	if evalErr != nil {
		return CaveatDecision{}, evalErr
	}
	return CaveatDecision{
		Status:         res.Status,
		Allowed:        res.Status == CaveatTrue,
		Conditional:    res.Status == CaveatConditional,
		MissingParams:  res.MissingParams,
		MatchedCaveat:  caveatName,
		ResolutionPath: path,
		Zookie:         FormatZookie(tenantID, epoch),
		Epoch:          epoch,
	}, nil
}

type caveatedEvaluator struct {
	eng             *Engine
	snap            *TenantSnapshot
	leopard         *LeopardGroupIndex
	contextualByObj map[string][]RelationshipTuple
	runtimeCtx      map[string]any
	subjType        string
	subjID          string
	subjRel         string
	effectiveRoles  []string
	steps           int
	maxSteps        int
	useLeopard      bool
	needProof       bool
	visited         map[string]bool
}

func (ev *caveatedEvaluator) resetForCandidate(subjType, subjID, subjRel string, effectiveRoles []string) {
	ev.subjType = subjType
	ev.subjID = subjID
	ev.subjRel = subjRel
	ev.effectiveRoles = effectiveRoles
	ev.steps = 0
	clear(ev.visited)
}

func (ev *caveatedEvaluator) tuplesForObject(resType, resID string) []RelationshipTuple {
	objKey := resType + ":" + resID
	base := ev.snap.TuplesByObj[objKey]
	extra := ev.contextualByObj[objKey]
	if len(extra) == 0 {
		return base
	}
	combined := make([]RelationshipTuple, 0, len(base)+len(extra))
	combined = append(combined, base...)
	combined = append(combined, extra...)
	return combined
}

func (ev *caveatedEvaluator) evalTupleCaveat(t RelationshipTuple) (CaveatEvalResult, string, error) {
	if t.CaveatName == "" {
		return CaveatEvalResult{Status: CaveatTrue}, "", nil
	}
	def, ok := ev.eng.lookupCaveatDef(ev.snap, t.CaveatName)
	if !ok {
		return CaveatEvalResult{Status: CaveatFalse}, "", fmt.Errorf("%w: unregistered caveat %q on tuple %s", ErrPolicyMalformed, t.CaveatName, t.TupleString())
	}
	res, err := EvaluateCaveat(def, t.CaveatContext, ev.runtimeCtx)
	if err != nil {
		return CaveatEvalResult{Status: CaveatFalse}, "", err
	}
	return res, t.CaveatName, nil
}

func (ev *caveatedEvaluator) checkObjectRelation3(resType, resID, rel string) (CaveatEvalResult, string, []string, error) {
	ev.steps++
	if ev.steps > ev.maxSteps {
		return CaveatEvalResult{Status: CaveatFalse}, "", nil, ErrDepthExceeded
	}

	// Leopard O(1) fast-path for transitive `group#member` reachability!
	if ev.useLeopard && ev.leopard != nil && resType == "group" && rel == "member" && ev.subjRel == "" && len(ev.contextualByObj) == 0 {
		if ev.leopard.CheckGroupTransitive(ev.subjType, ev.subjID, resID) {
			var path []string
			if ev.needProof {
				path = []string{"leopard:group:" + resID + "#member@" + ev.subjType + ":" + ev.subjID}
			}
			return CaveatEvalResult{Status: CaveatTrue}, "", path, nil
		}
		if !ev.leopard.GroupHasCaveats(resID) {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
		}
	}

	visitKey := resType + ":" + resID + "#" + rel
	if ev.visited[visitKey] {
		return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
	}
	ev.visited[visitKey] = true
	defer delete(ev.visited, visitKey)

	schema := ev.snap.Schemas[resType]
	if rule, hasRewrite := resolveRewriteRule(schema, rel); hasRewrite {
		res, cname, subPath, err := ev.evalRewriteRule3(resType, resID, rel, rule)
		if err != nil || res.Status == CaveatFalse {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
		}
		if ev.needProof {
			return res, cname, append([]string{visitKey}, subPath...), nil
		}
		return res, cname, nil, nil
	}

	// 1. Direct & userset tuples on (resType:resID#rel)
	directRes, directCaveat, subPath, err := ev.evalDirectThis3(resType, resID, rel)
	if err != nil {
		return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
	}
	if directRes.Status == CaveatTrue {
		if ev.needProof {
			return directRes, directCaveat, append([]string{visitKey}, subPath...), nil
		}
		return directRes, directCaveat, nil, nil
	}

	accRes := directRes
	accCaveat := directCaveat
	var accPath []string
	if directRes.Status == CaveatConditional && ev.needProof {
		accPath = append([]string{visitKey}, subPath...)
	}

	// 2. Follow "parent" or schema.ParentRelations
	tuples := ev.tuplesForObject(resType, resID)
	for _, t := range tuples {
		if t.Relation == "parent" || slices.Contains(schema.ParentRelations, t.Relation) {
			edgeRes, edgeCaveat, edgeErr := ev.evalTupleCaveat(t)
			if edgeErr != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, edgeErr
			}
			if edgeRes.Status == CaveatFalse {
				continue
			}

			parentKey := t.SubjectType + ":" + t.SubjectID
			cycleKey := parentKey + "#parent_cycle"
			if ev.visited[cycleKey] {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, ErrCycleDetected
			}
			ev.visited[cycleKey] = true
			pRes, pCaveat, pPath, pErr := ev.checkObjectRelation3(t.SubjectType, t.SubjectID, rel)
			delete(ev.visited, cycleKey)
			if pErr != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, pErr
			}

			combined := kleeneAnd(edgeRes, pRes)
			cname := pCaveat
			if cname == "" {
				cname = edgeCaveat
			}
			if combined.Status == CaveatTrue {
				if ev.needProof {
					return combined, cname, append([]string{visitKey, "parent(" + parentKey + ")"}, pPath...), nil
				}
				return combined, cname, nil, nil
			}
			if combined.Status == CaveatConditional {
				accRes = kleeneOr(accRes, combined)
				if accCaveat == "" {
					accCaveat = cname
				}
				if ev.needProof && len(accPath) == 0 {
					accPath = append([]string{visitKey, "parent(" + parentKey + ")"}, pPath...)
				}
			}
		}
	}
	return accRes, accCaveat, accPath, nil
}

func (ev *caveatedEvaluator) evalRewriteRule3(resType, resID, rel string, rule RewriteRule) (CaveatEvalResult, string, []string, error) {
	switch rule.Op {
	case "", RewriteThis:
		return ev.evalDirectThis3(resType, resID, rel)

	case RewriteComputedUserset:
		targetRel := strings.TrimSpace(rule.Relation)
		if targetRel == "" {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
		}
		return ev.checkObjectRelation3(resType, resID, targetRel)

	case RewriteTupleToUserset:
		tuplesetRel := strings.TrimSpace(rule.TuplesetRelation)
		computedRel := strings.TrimSpace(rule.ComputedUsersetRelation)
		tuples := ev.tuplesForObject(resType, resID)
		acc := CaveatEvalResult{Status: CaveatFalse}
		var accCaveat string
		var accPath []string

		for _, t := range tuples {
			if t.Relation != tuplesetRel {
				continue
			}
			if tuplesetRel == "parent" {
				if err := detectParentCycle(ev.snap.TuplesByObj, resType, resID, ev.maxSteps); err != nil {
					return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
				}
			}
			edgeRes, edgeCaveat, edgeErr := ev.evalTupleCaveat(t)
			if edgeErr != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, edgeErr
			}
			if edgeRes.Status == CaveatFalse {
				continue
			}
			subRes, subCaveat, subPath, err := ev.checkObjectRelation3(t.SubjectType, t.SubjectID, computedRel)
			if err != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
			}
			combined := kleeneAnd(edgeRes, subRes)
			cname := subCaveat
			if cname == "" {
				cname = edgeCaveat
			}
			if combined.Status == CaveatTrue {
				if ev.needProof {
					step := fmt.Sprintf("tuple_to_userset(%s->%s:%s#%s)", tuplesetRel, t.SubjectType, t.SubjectID, computedRel)
					return combined, cname, append([]string{step}, subPath...), nil
				}
				return combined, cname, nil, nil
			}
			if combined.Status == CaveatConditional {
				acc = kleeneOr(acc, combined)
				if accCaveat == "" {
					accCaveat = cname
				}
				if ev.needProof && len(accPath) == 0 {
					step := fmt.Sprintf("tuple_to_userset(%s->%s:%s#%s)", tuplesetRel, t.SubjectType, t.SubjectID, computedRel)
					accPath = append([]string{step}, subPath...)
				}
			}
		}
		return acc, accCaveat, accPath, nil

	case RewriteUnion:
		acc := CaveatEvalResult{Status: CaveatFalse}
		var accCaveat string
		var accPath []string
		for _, child := range rule.Children {
			cRes, cCaveat, cPath, err := ev.evalRewriteRule3(resType, resID, rel, child)
			if err != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
			}
			if cRes.Status == CaveatTrue {
				return cRes, cCaveat, cPath, nil
			}
			if cRes.Status == CaveatConditional {
				acc = kleeneOr(acc, cRes)
				if accCaveat == "" {
					accCaveat = cCaveat
				}
				if ev.needProof && len(accPath) == 0 {
					accPath = cPath
				}
			}
		}
		return acc, accCaveat, accPath, nil

	case RewriteIntersection:
		if len(rule.Children) == 0 {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
		}
		acc := CaveatEvalResult{Status: CaveatTrue}
		var accCaveat string
		var combinedPath []string
		for _, child := range rule.Children {
			cRes, cCaveat, cPath, err := ev.evalRewriteRule3(resType, resID, rel, child)
			if err != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
			}
			if cRes.Status == CaveatFalse {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
			}
			acc = kleeneAnd(acc, cRes)
			if accCaveat == "" && cCaveat != "" {
				accCaveat = cCaveat
			}
			if ev.needProof {
				combinedPath = append(combinedPath, cPath...)
			}
		}
		return acc, accCaveat, combinedPath, nil

	case RewriteExclusion:
		baseRule, subRule := resolveExclusionParts(rule)
		baseRes, baseCaveat, basePath, err := ev.evalRewriteRule3(resType, resID, rel, baseRule)
		if err != nil || baseRes.Status == CaveatFalse {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
		}
		subRes, subCaveat, _, subErr := ev.evalRewriteRule3(resType, resID, rel, subRule)
		if subErr != nil {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, subErr
		}
		// Base && !Subtract under Kleene 3-valued logic:
		if subRes.Status == CaveatTrue {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
		}
		var notSub CaveatEvalResult
		if subRes.Status == CaveatFalse {
			notSub = CaveatEvalResult{Status: CaveatTrue}
		} else {
			notSub = subRes // CaveatConditional
		}
		final := kleeneAnd(baseRes, notSub)
		cname := baseCaveat
		if cname == "" {
			cname = subCaveat
		}
		if ev.needProof && final.Status != CaveatFalse {
			return final, cname, append(basePath, "not(excluded)"), nil
		}
		return final, cname, nil, nil
	}
	return CaveatEvalResult{Status: CaveatFalse}, "", nil, nil
}

func (ev *caveatedEvaluator) evalDirectThis3(resType, resID, rel string) (CaveatEvalResult, string, []string, error) {
	tuples := ev.tuplesForObject(resType, resID)
	acc := CaveatEvalResult{Status: CaveatFalse}
	var accCaveat string
	var accPath []string

	for _, t := range tuples {
		if t.Relation != rel {
			continue
		}

		matchedTarget := false
		targetRes := CaveatEvalResult{Status: CaveatFalse}
		var targetCaveat string
		var subPath []string

		// 1. Direct subject match (including wildcard subjectType:*)
		if t.SubjectType == ev.subjType && (t.SubjectID == ev.subjID || t.SubjectID == "*") && t.SubjectRelation == ev.subjRel {
			matchedTarget = true
			targetRes = CaveatEvalResult{Status: CaveatTrue}
		} else if ev.subjType == "user" && t.SubjectType == "role" && t.SubjectRelation == "" && slices.Contains(ev.effectiveRoles, t.SubjectID) {
			// 2. Role subject match
			matchedTarget = true
			targetRes = CaveatEvalResult{Status: CaveatTrue}
			if ev.needProof {
				subPath = []string{"role:" + t.SubjectID + "@user:" + ev.subjID}
			}
		} else if t.SubjectRelation != "" {
			// 3. Explicit userset tuple: object#rel@subjectType:subjectID#subjectRelation
			sr, sc, sp, err := ev.checkObjectRelation3(t.SubjectType, t.SubjectID, t.SubjectRelation)
			if err != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
			}
			if sr.Status != CaveatFalse {
				matchedTarget = true
				targetRes = sr
				targetCaveat = sc
				subPath = sp
			}
		} else if t.SubjectType == "group" && t.SubjectRelation == "" {
			// 4. Implicit group membership shorthand: object#rel@group:groupID
			sr, sc, sp, err := ev.checkObjectRelation3("group", t.SubjectID, "member")
			if err != nil {
				return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
			}
			if sr.Status != CaveatFalse {
				matchedTarget = true
				targetRes = sr
				targetCaveat = sc
				subPath = sp
			}
		}

		if !matchedTarget {
			continue
		}

		tupleRes, tupleCaveat, err := ev.evalTupleCaveat(t)
		if err != nil {
			return CaveatEvalResult{Status: CaveatFalse}, "", nil, err
		}
		combined := kleeneAnd(tupleRes, targetRes)
		if combined.Status == CaveatFalse {
			continue
		}
		cname := tupleCaveat
		if cname == "" {
			cname = targetCaveat
		}
		if combined.Status == CaveatTrue {
			if ev.needProof {
				return combined, cname, append([]string{t.TupleString()}, subPath...), nil
			}
			return combined, cname, nil, nil
		}
		acc = kleeneOr(acc, combined)
		if accCaveat == "" {
			accCaveat = cname
		}
		if ev.needProof && len(accPath) == 0 {
			accPath = append([]string{t.TupleString()}, subPath...)
		}
	}
	return acc, accCaveat, accPath, nil
}

func buildRuntimeCaveatMapFromRequest(req Request, now time.Time) map[string]any {
	if len(req.Context) == 0 && len(req.Environment) == 0 {
		return map[string]any{"now": now}
	}
	out := make(map[string]any, len(req.Context)+len(req.Environment)+1)
	out["now"] = now
	for k, v := range req.Context {
		out[k] = v
	}
	for k, v := range req.Environment {
		out[k] = v
	}
	return out
}

func (e *Engine) evaluateReBACWithCaveats(snap *TenantSnapshot, req Request, subjID string, effectiveRoles []string, action string, now time.Time) (string, error) {
	res := req.Resource
	resType := strings.TrimSpace(res.Type)
	resID := strings.TrimSpace(res.ID)
	if resType == "" || resID == "" {
		return "", nil
	}

	var ctxTuples []RelationshipTuple
	if res.ParentType != "" && res.ParentID != "" {
		ctxTuples = append(ctxTuples, RelationshipTuple{
			TenantID:     snap.TenantID,
			ResourceType: resType,
			ResourceID:   resID,
			Relation:     "parent",
			SubjectType:  strings.TrimSpace(res.ParentType),
			SubjectID:    strings.TrimSpace(res.ParentID),
		})
	}

	runtimeMap := buildRuntimeCaveatMapFromRequest(req, now)
	useLeopard := !e.cfg.DisableLeopardIndex
	var leopard *LeopardGroupIndex
	if useLeopard {
		leopard = snap.LeopardIndex()
	}

	ev := &caveatedEvaluator{
		eng:             e,
		snap:            snap,
		leopard:         leopard,
		contextualByObj: indexContextualTuples(ctxTuples),
		runtimeCtx:      runtimeMap,
		subjType:        "user",
		subjID:          subjID,
		effectiveRoles:  effectiveRoles,
		maxSteps:        e.cfg.MaxTraversalSteps,
		useLeopard:      useLeopard,
		needProof:       true,
		visited:         make(map[string]bool, 16),
	}

	// 1. Evaluate Zanzibar rewrite / RelationPermissions graph (enforcing CaveatTrue strictly)
	cRes, _, path, err := ev.checkObjectRelation3(resType, resID, action)
	if err != nil {
		return "", err
	}
	if cRes.Status == CaveatTrue {
		if len(path) > 0 {
			return "rebac:" + path[0], nil
		}
		return "rebac:" + resType + ":" + resID + "#" + action, nil
	}

	// 2. Fallback traversal for inherited parent RelationPermissions (e.g. folder#viewer -> document.read on child document)
	queue := []objRef{{resType: resType, resID: resID}}
	if res.ParentType != "" && res.ParentID != "" {
		queue = append(queue, objRef{resType: strings.TrimSpace(res.ParentType), resID: strings.TrimSpace(res.ParentID)})
	}
	visitedObj := map[string]bool{
		resType + ":" + resID: true,
	}
	steps := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		objKey := cur.resType + ":" + cur.resID
		tuples := snap.TuplesByObj[objKey]
		schema := snap.Schemas[cur.resType]

		for _, t := range tuples {
			steps++
			if steps > e.cfg.MaxTraversalSteps {
				return "", ErrDepthExceeded
			}

			caveatRes, _, cErr := ev.evalTupleCaveat(t)
			if cErr != nil {
				return "", cErr
			}
			if caveatRes.Status != CaveatTrue {
				continue
			}

			subjectMatched := (t.SubjectType == "user" && (t.SubjectID == subjID || t.SubjectID == "*")) ||
				(t.SubjectType == "role" && slices.Contains(effectiveRoles, t.SubjectID))
			if !subjectMatched && t.SubjectType == "group" {
				if useLeopard && leopard != nil && !leopard.GroupHasCaveats(t.SubjectID) {
					subjectMatched = leopard.CheckGroupTransitive("user", subjID, t.SubjectID)
				} else {
					ev.steps = 0
					clear(ev.visited)
					gr, _, _, gErr := ev.checkObjectRelation3("group", t.SubjectID, "member")
					if gErr != nil {
						return "", gErr
					}
					subjectMatched = gr.Status == CaveatTrue
				}
			}

			if subjectMatched {
				for _, perm := range schema.RelationPermissions[t.Relation] {
					if MatchPermission(perm, action) {
						return fmt.Sprintf("rebac:%s:%s#%s@%s:%s", cur.resType, cur.resID, t.Relation, t.SubjectType, t.SubjectID), nil
					}
				}
			}

			isParentRel := t.Relation == "parent" || slices.Contains(schema.ParentRelations, t.Relation)
			if isParentRel {
				parentKey := t.SubjectType + ":" + t.SubjectID
				if visitedObj[parentKey] {
					return "", ErrCycleDetected
				}
				visitedObj[parentKey] = true
				queue = append(queue, objRef{resType: t.SubjectType, resID: t.SubjectID})
			}
		}
	}
	return "", nil
}

// -----------------------------------------------------------------------------
// 4. Reverse Zanzibar Graph Queries (`LookupResources` & `LookupSubjects`)
// -----------------------------------------------------------------------------

// ConditionalResourceCaveat records missing caveat parameters for a conditionally authorized resource.
type ConditionalResourceCaveat struct {
	ResourceID    string   `json:"resource_id"`
	CaveatName    string   `json:"caveat_name,omitempty"`
	MissingParams []string `json:"missing_params"`
}

// LookupResourcesRequest queries all resources of ResourceType on which Subject holds Action / Relation.
// Backward-compatible with v0.2.0 fields (`SubjectID`, `Relation`) and v0.3.0 fields
// (`Subject`, `Action`, `Context`, `Limit`, `Cursor`, `CandidateResources`).
type LookupResourcesRequest struct {
	TenantID           string              `json:"tenant_id,omitempty"`
	Subject            Subject             `json:"subject,omitempty"`
	Action             string              `json:"action,omitempty"`
	Relation           string              `json:"relation,omitempty"`
	ResourceType       string              `json:"resource_type"`
	SubjectType        string              `json:"subject_type,omitempty"`
	SubjectID          string              `json:"subject_id,omitempty"`
	SubjectRelation    string              `json:"subject_relation,omitempty"`
	EffectiveRoles     []string            `json:"effective_roles,omitempty"`
	Context            map[string]any      `json:"context,omitempty"`
	IncludeConditional bool                `json:"include_conditional,omitempty"`
	Limit              int                 `json:"limit,omitempty"`
	Cursor             string              `json:"cursor,omitempty"`
	CandidateIDs       []string            `json:"candidate_ids,omitempty"`
	CandidateResources []Resource          `json:"candidate_resources,omitempty"`
	ContextualTuples   []RelationshipTuple `json:"contextual_tuples,omitempty"`
}

// LookupResourcesResult (aliased as LookupResourcesPage) contains sorted matching ResourceIDs,
// pagination NextCursor, ConditionalCaveats metadata, and consistency Zookie.
type LookupResourcesResult struct {
	ResourceType       string                               `json:"resource_type"`
	Relation           string                               `json:"relation"`
	Action             string                               `json:"action,omitempty"`
	Subject            string                               `json:"subject"`
	ResourceIDs        []string                             `json:"resource_ids"`
	NextCursor         string                               `json:"next_cursor,omitempty"`
	ConditionalCaveats map[string]ConditionalResourceCaveat `json:"conditional_caveats,omitempty"`
	Proofs             map[string][]string                  `json:"proofs,omitempty"`
	Zookie             string                               `json:"zookie"`
	Epoch              uint64                               `json:"epoch"`
}

// LookupResourcesPage is a type alias for LookupResourcesResult for paginated LookupResources callers.
type LookupResourcesPage = LookupResourcesResult

// LookupResources returns a sorted, optionally cursor-paginated page of ResourceType IDs on which
// Subject holds Action/Relation across RBAC, ownership, direct grants, Zanzibar userset rewrites
// (`this`, `computed_userset`, `tuple_to_userset`, `union`, `intersection`, `exclusion`), and 3-valued caveats.
func (e *Engine) LookupResources(ctx context.Context, req LookupResourcesRequest) (LookupResourcesPage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LookupResourcesPage{}, err
	}

	tenantID := NormalizeTenant(req.TenantID)
	if strings.TrimSpace(req.TenantID) == "" && strings.TrimSpace(req.Subject.TenantID) != "" {
		tenantID = NormalizeTenant(req.Subject.TenantID)
	}
	resType := strings.TrimSpace(req.ResourceType)
	actOrRel := strings.TrimSpace(req.Action)
	if actOrRel == "" {
		actOrRel = strings.TrimSpace(req.Relation)
	}

	subj := req.Subject
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	subjID := strings.TrimSpace(subj.ID)
	if subjID == "" {
		subjID = strings.TrimSpace(req.SubjectID)
	}
	if subj.ID == "" {
		subj.ID = subjID
	}
	if strings.TrimSpace(subj.TenantID) == "" {
		subj.TenantID = tenantID
	}
	subjRel := strings.TrimSpace(req.SubjectRelation)

	if resType == "" || actOrRel == "" || subjID == "" {
		return LookupResourcesPage{}, ErrInvalidInput
	}
	if subjType == "user" && NormalizeTenant(subj.TenantID) != tenantID {
		return LookupResourcesPage{}, ErrTenantMismatch
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return LookupResourcesPage{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	now := e.now(time.Time{})
	effectiveRoles := slices.Clone(req.EffectiveRoles)
	if len(subj.Roles) > 0 {
		for _, r := range subj.Roles {
			if !slices.Contains(effectiveRoles, r) {
				effectiveRoles = append(effectiveRoles, r)
			}
		}
	}
	if subjType == "user" {
		roles, rErr := collectEffectiveRoles(snap, Subject{ID: subjID, TenantID: tenantID, Roles: effectiveRoles}, "", now, e.cfg.MaxHierarchyDepth)
		if rErr == nil {
			effectiveRoles = roles
		}
	}

	// Enforce scope ceiling if Subject.ConstrainByScopes is enabled.
	if subjType == "user" && subj.ConstrainByScopes {
		permitted := false
		for _, sc := range subj.Scopes {
			if MatchPermission(sc, actOrRel) || MatchPermission(sc, resType+":"+actOrRel) {
				permitted = true
				break
			}
		}
		if !permitted {
			return LookupResourcesPage{
				ResourceType: resType,
				Relation:     actOrRel,
				Action:       actOrRel,
				Subject:      subjType + ":" + subjID,
				Zookie:       FormatZookie(tenantID, epoch),
				Epoch:        epoch,
			}, nil
		}
	}

	gIdx := snap.ensureGraphIndex()
	ctxByObj := indexContextualTuples(req.ContextualTuples)
	candResByID := make(map[string]Resource, len(req.CandidateResources))
	for _, cr := range req.CandidateResources {
		if strings.TrimSpace(cr.ID) != "" && (cr.Type == "" || strings.TrimSpace(cr.Type) == resType) {
			candResByID[strings.TrimSpace(cr.ID)] = cr
		}
	}

	// Check whether tenant-wide RBAC, SuperAdmin, direct Subject.Permissions, or tenant-wide PermissionGrant
	// grants actOrRel across ALL known resources of ResourceType!
	tenantWideRBACGrant := false
	tenantWideExplicitDeny := false
	if subjType == "user" && subjRel == "" {
		for _, roleName := range effectiveRoles {
			if def, ok := snap.Roles[roleName]; ok {
				for _, dp := range def.DenyPermissions {
					if MatchPermission(dp, actOrRel) {
						tenantWideExplicitDeny = true
						break
					}
				}
			}
		}
		for _, g := range snap.Grants[subjID] {
			if g.Effect == EffectDeny && g.IsActiveAt(now) && g.Scope == "" &&
				(g.ResourceType == "" || g.ResourceType == "*" || g.ResourceType == resType) &&
				(g.ResourceID == "" || g.ResourceID == "*") &&
				MatchPermission(g.Permission, actOrRel) {
				tenantWideExplicitDeny = true
			}
		}
		if !tenantWideExplicitDeny {
			if e.cfg.SuperAdminRole != "" && slices.Contains(effectiveRoles, e.cfg.SuperAdminRole) {
				tenantWideRBACGrant = true
			}
			for _, sp := range subj.Permissions {
				if MatchPermission(sp, actOrRel) {
					tenantWideRBACGrant = true
					break
				}
			}
			if !tenantWideRBACGrant {
				for _, roleName := range effectiveRoles {
					if def, ok := snap.Roles[roleName]; ok {
						for _, perm := range def.Permissions {
							if MatchPermission(perm, actOrRel) {
								tenantWideRBACGrant = true
								break
							}
						}
					}
					if tenantWideRBACGrant {
						break
					}
				}
			}
			if !tenantWideRBACGrant {
				for _, g := range snap.Grants[subjID] {
					if g.Effect == EffectAllow && g.IsActiveAt(now) && g.Scope == "" &&
						(g.ResourceType == "" || g.ResourceType == "*" || g.ResourceType == resType) &&
						(g.ResourceID == "" || g.ResourceID == "*") &&
						MatchPermission(g.Permission, actOrRel) {
						tenantWideRBACGrant = true
						break
					}
				}
			}
		}
	}

	if tenantWideExplicitDeny {
		return LookupResourcesPage{
			ResourceType: resType,
			Relation:     actOrRel,
			Action:       actOrRel,
			Subject:      subjType + ":" + subjID,
			Zookie:       FormatZookie(tenantID, epoch),
			Epoch:        epoch,
		}, nil
	}

	// Build candidate set using reverse reachability index when no explicit CandidateIDs filter is passed!
	var sortedCandidates []string
	switch {
	case len(req.CandidateIDs) > 0 || len(candResByID) > 0:
		cSet := make(map[string]struct{}, len(req.CandidateIDs)+len(candResByID))
		for _, id := range req.CandidateIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				cSet[clean] = struct{}{}
			}
		}
		for id := range candResByID {
			cSet[id] = struct{}{}
		}
		sortedCandidates = make([]string, 0, len(cSet))
		for id := range cSet {
			sortedCandidates = append(sortedCandidates, id)
		}
		sort.Strings(sortedCandidates)

	case tenantWideRBACGrant || len(snap.Documents) > 0:
		// All known objects of ResourceType are candidates
		cSet := make(map[string]struct{}, len(gIdx.reverse.allIDsByType[resType])+len(ctxByObj))
		for _, id := range gIdx.reverse.allIDsByType[resType] {
			cSet[id] = struct{}{}
		}
		prefix := resType + ":"
		for objKey := range ctxByObj {
			if after, ok := strings.CutPrefix(objKey, prefix); ok && after != "" {
				cSet[after] = struct{}{}
			}
		}
		for _, g := range snap.Grants[subjID] {
			if g.ResourceType == resType && g.ResourceID != "" && g.ResourceID != "*" {
				cSet[g.ResourceID] = struct{}{}
			}
		}
		sortedCandidates = make([]string, 0, len(cSet))
		for id := range cSet {
			sortedCandidates = append(sortedCandidates, id)
		}
		sort.Strings(sortedCandidates)

	default:
		// Reverse BFS Reachability Narrowing from Subject + Wildcard + Transitive Leopard Groups + Effective Roles!
		sortedCandidates = collectReverseReachableCandidates(snap, gIdx, ctxByObj, resType, subjType, subjID, effectiveRoles, now)
	}

	strCtx := make(map[string]string, len(req.Context))
	for k, v := range req.Context {
		if s, ok := v.(string); ok {
			strCtx[k] = s
		}
	}
	runtimeMap := make(map[string]any, len(req.Context)+1)
	runtimeMap["now"] = now
	for k, v := range req.Context {
		runtimeMap[k] = v
	}

	useLeopard := !e.cfg.DisableLeopardIndex
	ev := &caveatedEvaluator{
		eng:             e,
		snap:            snap,
		leopard:         gIdx.leopard,
		contextualByObj: ctxByObj,
		runtimeCtx:      runtimeMap,
		subjType:        subjType,
		subjID:          subjID,
		subjRel:         subjRel,
		effectiveRoles:  effectiveRoles,
		maxSteps:        e.cfg.MaxTraversalSteps,
		useLeopard:      useLeopard,
		needProof:       false,
		visited:         make(map[string]bool, 16),
	}

	ownerMatchesAction := subjType == "user" && subjRel == "" && e.matchesOwnerAction(resType, actOrRel) != ""

	var matchedIDs []string
	var condCaveats map[string]ConditionalResourceCaveat

	for _, id := range sortedCandidates {
		resMeta, hasMeta := candResByID[id]
		if !hasMeta {
			resMeta = Resource{Type: resType, ID: id, TenantID: tenantID}
		} else if resMeta.Type == "" {
			resMeta.Type = resType
		}
		targetScope := NormalizeScope(resMeta.Scope)

		// Per-resource explicit deny check for user subjects
		if subjType == "user" && subjRel == "" {
			denied := false
			for _, g := range snap.Grants[subjID] {
				if g.Effect == EffectDeny && g.IsActiveAt(now) &&
					MatchScope(g.Scope, targetScope) &&
					matchResourceTarget(g.ResourceType, g.ResourceID, resType, id) &&
					MatchPermission(g.Permission, actOrRel) {
					denied = true
					break
				}
			}
			if !denied && len(snap.Documents) > 0 {
				evalReq := Request{Subject: subj, Action: actOrRel, Resource: resMeta, TenantID: tenantID, Scope: targetScope, Context: strCtx, Environment: req.Context, At: now}
				for _, doc := range snap.Documents {
					for _, rule := range doc.Rules {
						if rule.Effect == EffectDeny && matchDeclarativeRule(rule, evalReq, effectiveRoles, actOrRel, resType, targetScope) {
							denied = true
							break
						}
					}
				}
			}
			if denied {
				continue
			}

			// RBAC / Ownership / Direct Grant / Declarative Policy allow checks
			if tenantWideRBACGrant {
				matchedIDs = append(matchedIDs, id)
				continue
			}
			if ownerMatchesAction && resMeta.OwnerID != "" && resMeta.OwnerID == subjID {
				matchedIDs = append(matchedIDs, id)
				continue
			}
			directAllowed := false
			for _, g := range snap.Grants[subjID] {
				if g.Effect == EffectAllow && g.IsActiveAt(now) &&
					MatchScope(g.Scope, targetScope) &&
					matchResourceTarget(g.ResourceType, g.ResourceID, resType, id) &&
					MatchPermission(g.Permission, actOrRel) {
					directAllowed = true
					break
				}
			}
			if !directAllowed && len(snap.Documents) > 0 {
				evalReq := Request{Subject: subj, Action: actOrRel, Resource: resMeta, TenantID: tenantID, Scope: targetScope, Context: strCtx, Environment: req.Context, At: now}
				for _, doc := range snap.Documents {
					for _, rule := range doc.Rules {
						if rule.Effect == EffectAllow && matchDeclarativeRule(rule, evalReq, effectiveRoles, actOrRel, resType, targetScope) {
							directAllowed = true
							break
						}
					}
				}
			}
			if directAllowed {
				matchedIDs = append(matchedIDs, id)
				continue
			}
		}

		// Zanzibar 3-valued ReBAC + Caveat check (reusing evaluator map!)
		ev.steps = 0
		clear(ev.visited)
		cRes, cName, _, evalErr := ev.checkObjectRelation3(resType, id, actOrRel)
		if evalErr != nil {
			return LookupResourcesPage{}, evalErr
		}
		switch cRes.Status {
		case CaveatTrue:
			matchedIDs = append(matchedIDs, id)
		case CaveatConditional:
			if condCaveats == nil {
				condCaveats = make(map[string]ConditionalResourceCaveat)
			}
			condCaveats[id] = ConditionalResourceCaveat{
				ResourceID:    id,
				CaveatName:    cName,
				MissingParams: cRes.MissingParams,
			}
		default:
			// Also check inherited parent RelationPermissions if req.Action was a permission string (e.g. "document.read")
			if subjType == "user" && subjRel == "" {
				evalReq := Request{Subject: subj, Action: actOrRel, Resource: resMeta, TenantID: tenantID, Context: strCtx, Environment: req.Context, At: now}
				rebacRule, rErr := e.evaluateReBACWithCaveats(snap, evalReq, subjID, effectiveRoles, actOrRel, now)
				if rErr != nil {
					return LookupResourcesPage{}, rErr
				}
				if rebacRule != "" {
					matchedIDs = append(matchedIDs, id)
				}
			}
		}
	}

	// Cursor-based pagination over sorted matchedIDs
	var nextCursor string
	pagedIDs := matchedIDs
	if cursor := strings.TrimSpace(req.Cursor); cursor != "" && len(pagedIDs) > 0 {
		idx := sort.SearchStrings(pagedIDs, cursor)
		if idx < len(pagedIDs) && pagedIDs[idx] == cursor {
			idx++
		}
		if idx >= len(pagedIDs) {
			pagedIDs = nil
		} else {
			pagedIDs = pagedIDs[idx:]
		}
	}
	if req.Limit > 0 && len(pagedIDs) > req.Limit {
		nextCursor = pagedIDs[req.Limit-1]
		pagedIDs = pagedIDs[:req.Limit]
	}

	subjRef := subjType + ":" + subjID
	if subjRel != "" {
		subjRef += "#" + subjRel
	}
	return LookupResourcesPage{
		ResourceType:       resType,
		Relation:           actOrRel,
		Action:             actOrRel,
		Subject:            subjRef,
		ResourceIDs:        pagedIDs,
		NextCursor:         nextCursor,
		ConditionalCaveats: condCaveats,
		Zookie:             FormatZookie(tenantID, epoch),
		Epoch:              epoch,
	}, nil
}

func collectReverseReachableCandidates(
	snap *TenantSnapshot,
	gIdx *snapshotGraphIndex,
	ctxByObj map[string][]RelationshipTuple,
	targetResType, subjType, subjID string,
	effectiveRoles []string,
	now time.Time,
) []string {
	visitedSubj := make(map[string]bool, 32)
	var queue []string
	enqueue := func(key string) {
		if !visitedSubj[key] {
			visitedSubj[key] = true
			queue = append(queue, key)
		}
	}

	enqueue(subjType + ":" + subjID)
	enqueue(subjType + ":*")
	for _, grp := range gIdx.leopard.TransitiveGroupsForMember(subjType, subjID) {
		enqueue("group:" + grp)
	}
	// If any groups have caveated memberships, also seed caveated groups containing subjID directly or transitively
	if len(gIdx.leopard.caveatedGroups) > 0 {
		for grp := range gIdx.leopard.caveatedGroups {
			enqueue("group:" + grp)
		}
	}
	if subjType == "user" {
		for _, r := range effectiveRoles {
			enqueue("role:" + r)
		}
	}

	candidateSet := make(map[string]struct{})
	if subjType == "user" {
		for _, g := range snap.Grants[subjID] {
			if g.Effect == EffectAllow && g.IsActiveAt(now) && g.ResourceType == targetResType && g.ResourceID != "" && g.ResourceID != "*" {
				candidateSet[g.ResourceID] = struct{}{}
			}
		}
	}

	// Include contextual tuple reverse edges if present
	var ctxRev map[string][]objRelEdge
	if len(ctxByObj) > 0 {
		ctxRev = make(map[string][]objRelEdge, len(ctxByObj))
		for objKey, list := range ctxByObj {
			rt, rid, ok := strings.Cut(objKey, ":")
			if !ok {
				continue
			}
			for _, t := range list {
				sk := t.SubjectType + ":" + t.SubjectID
				ctxRev[sk] = append(ctxRev[sk], objRelEdge{resType: rt, resID: rid, relation: t.Relation})
			}
		}
	}

	for len(queue) > 0 {
		curSubj := queue[0]
		queue = queue[1:]

		for _, edge := range gIdx.reverse.bySubject[curSubj] {
			if edge.resType == targetResType {
				candidateSet[edge.resID] = struct{}{}
			}
			enqueue(edge.resType + ":" + edge.resID)
		}
		for _, edge := range ctxRev[curSubj] {
			if edge.resType == targetResType {
				candidateSet[edge.resID] = struct{}{}
			}
			enqueue(edge.resType + ":" + edge.resID)
		}
	}

	out := make([]string, 0, len(candidateSet))
	for id := range candidateSet {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ResolvedSubject represents a subject resolved by LookupSubjects along with its 3-valued caveat status.
type ResolvedSubject struct {
	SubjectType   string       `json:"subject_type"`
	SubjectID     string       `json:"subject_id"`
	CaveatStatus  CaveatStatus `json:"caveat_status"`
	CaveatName    string       `json:"caveat_name,omitempty"`
	MissingParams []string     `json:"missing_params,omitempty"`
	Proof         []string     `json:"proof,omitempty"`
}

// LookupSubjectsRequest queries all subjects of SubjectType that hold Relation (or computed permission)
// on Resource (or ResourceType:ResourceID), honoring Exclusion subtraction, Intersection, and Caveats.
type LookupSubjectsRequest struct {
	TenantID           string              `json:"tenant_id,omitempty"`
	Resource           Resource            `json:"resource,omitempty"`
	ResourceType       string              `json:"resource_type,omitempty"`
	ResourceID         string              `json:"resource_id,omitempty"`
	Relation           string              `json:"relation"`
	SubjectType        string              `json:"subject_type,omitempty"`
	Context            map[string]any      `json:"context,omitempty"`
	IncludeConditional bool                `json:"include_conditional,omitempty"`
	ContextualTuples   []RelationshipTuple `json:"contextual_tuples,omitempty"`
}

// LookupSubjectsResult contains all authorized SubjectIDs and detailed ResolvedSubjects.
type LookupSubjectsResult struct {
	ResourceType string              `json:"resource_type"`
	ResourceID   string              `json:"resource_id"`
	Relation     string              `json:"relation"`
	SubjectType  string              `json:"subject_type"`
	SubjectIDs   []string            `json:"subject_ids"`
	Subjects     []ResolvedSubject   `json:"subjects,omitempty"`
	Proofs       map[string][]string `json:"proofs,omitempty"`
	Zookie       string              `json:"zookie"`
	Epoch        uint64              `json:"epoch"`
}

// LookupResolvedSubjects returns the slice of ResolvedSubjects holding Relation on Resource.
func (e *Engine) LookupResolvedSubjects(ctx context.Context, req LookupSubjectsRequest) ([]ResolvedSubject, error) {
	res, err := e.LookupSubjects(ctx, req)
	if err != nil {
		return nil, err
	}
	return res.Subjects, nil
}

// LookupSubjects finds all subjects of SubjectType (default "user") that possess Relation on Resource
// (or ResourceType:ResourceID), honoring `Exclusion` subtraction, `Intersection`, `LeopardGroupIndex`, and Caveats.
func (e *Engine) LookupSubjects(ctx context.Context, req LookupSubjectsRequest) (LookupSubjectsResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LookupSubjectsResult{}, err
	}

	tenantID := NormalizeTenant(req.TenantID)
	if strings.TrimSpace(req.TenantID) == "" && strings.TrimSpace(req.Resource.TenantID) != "" {
		tenantID = NormalizeTenant(req.Resource.TenantID)
	}
	resType := strings.TrimSpace(req.Resource.Type)
	if resType == "" {
		resType = strings.TrimSpace(req.ResourceType)
	}
	resID := strings.TrimSpace(req.Resource.ID)
	if resID == "" {
		resID = strings.TrimSpace(req.ResourceID)
	}
	rel := strings.TrimSpace(req.Relation)
	subjType := strings.TrimSpace(req.SubjectType)
	if subjType == "" {
		subjType = "user"
	}
	if resType == "" || resID == "" || rel == "" {
		return LookupSubjectsResult{}, ErrInvalidInput
	}

	snap, epoch, err := e.store.Snapshot(ctx, tenantID)
	if err != nil || snap == nil {
		return LookupSubjectsResult{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	now := e.now(time.Time{})
	ctxByObj := indexContextualTuples(req.ContextualTuples)
	gIdx := snap.ensureGraphIndex()

	// Collect candidate subjects reachable forward from (resType:resID) across objects, groups, and roles
	candidates := collectForwardCandidateSubjects(snap, gIdx, ctxByObj, resType, resID, subjType)

	runtimeMap := make(map[string]any, len(req.Context)+1)
	runtimeMap["now"] = now
	for k, v := range req.Context {
		runtimeMap[k] = v
	}

	useLeopard := !e.cfg.DisableLeopardIndex
	ev := &caveatedEvaluator{
		eng:             e,
		snap:            snap,
		leopard:         gIdx.leopard,
		contextualByObj: ctxByObj,
		runtimeCtx:      runtimeMap,
		maxSteps:        e.cfg.MaxTraversalSteps,
		useLeopard:      useLeopard,
		needProof:       true,
		visited:         make(map[string]bool, 16),
	}

	var subjectIDs []string
	var resolved []ResolvedSubject
	proofs := make(map[string][]string)

	for _, cid := range candidates {
		var roles []string
		if subjType == "user" {
			roles, _ = collectEffectiveRoles(snap, Subject{ID: cid, TenantID: tenantID}, "", now, e.cfg.MaxHierarchyDepth)
		}
		ev.resetForCandidate(subjType, cid, "", roles)
		cRes, cName, path, evalErr := ev.checkObjectRelation3(resType, resID, rel)
		if evalErr != nil {
			return LookupSubjectsResult{}, evalErr
		}
		if cRes.Status == CaveatTrue {
			subjectIDs = append(subjectIDs, cid)
			proofs[cid] = path
			resolved = append(resolved, ResolvedSubject{
				SubjectType:  subjType,
				SubjectID:    cid,
				CaveatStatus: CaveatTrue,
				CaveatName:   cName,
				Proof:        path,
			})
		} else if cRes.Status == CaveatConditional && req.IncludeConditional {
			resolved = append(resolved, ResolvedSubject{
				SubjectType:   subjType,
				SubjectID:     cid,
				CaveatStatus:  CaveatConditional,
				CaveatName:    cName,
				MissingParams: cRes.MissingParams,
				Proof:         path,
			})
		}
	}

	return LookupSubjectsResult{
		ResourceType: resType,
		ResourceID:   resID,
		Relation:     rel,
		SubjectType:  subjType,
		SubjectIDs:   subjectIDs,
		Subjects:     resolved,
		Proofs:       proofs,
		Zookie:       FormatZookie(tenantID, epoch),
		Epoch:        epoch,
	}, nil
}

func collectForwardCandidateSubjects(
	snap *TenantSnapshot,
	gIdx *snapshotGraphIndex,
	ctxByObj map[string][]RelationshipTuple,
	resType, resID, wantSubjType string,
) []string {
	visitedObj := make(map[string]bool, 16)
	queue := []string{resType + ":" + resID}
	visitedObj[queue[0]] = true

	candSet := make(map[string]struct{})
	hasRoleRef := false
	hasWildcard := false

	prefix := wantSubjType + ":"
	for len(queue) > 0 {
		curObj := queue[0]
		queue = queue[1:]

		for _, src := range [][]RelationshipTuple{snap.TuplesByObj[curObj], ctxByObj[curObj]} {
			for _, t := range src {
				if t.SubjectType == wantSubjType && t.SubjectID != "" {
					if t.SubjectID == "*" {
						hasWildcard = true
					} else {
						candSet[t.SubjectID] = struct{}{}
					}
				}
				if t.SubjectType == "group" {
					for _, m := range gIdx.leopard.TransitiveMembersOfGroup(t.SubjectID) {
						if after, ok := strings.CutPrefix(m, prefix); ok && after != "" && after != "*" {
							candSet[after] = struct{}{}
						}
					}
				}
				if wantSubjType == "user" && t.SubjectType == "role" {
					hasRoleRef = true
				}
				nextObj := t.SubjectType + ":" + t.SubjectID
				if !visitedObj[nextObj] {
					visitedObj[nextObj] = true
					queue = append(queue, nextObj)
				}
			}
		}
	}

	if hasWildcard || hasRoleRef {
		for _, list := range snap.TuplesByObj {
			for _, t := range list {
				if t.SubjectType == wantSubjType && t.SubjectID != "" && t.SubjectID != "*" {
					candSet[t.SubjectID] = struct{}{}
				}
			}
		}
		if wantSubjType == "user" {
			for uid := range snap.Assignments {
				if uid != "" {
					candSet[uid] = struct{}{}
				}
			}
		}
	}

	out := make([]string, 0, len(candSet))
	for id := range candSet {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
