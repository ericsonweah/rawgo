package view

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// BladeExprNode is a node in the portable Blade recursive-descent expression AST.
type BladeExprNode interface {
	bladeExprNode()
}

// BladeExprSyntaxError reports a lexical or grammatical error in a Blade expression
// with its 0-based byte offset within the expression string.
type BladeExprSyntaxError struct {
	Offset  int
	Token   string
	Message string
}

func (e *BladeExprSyntaxError) Error() string {
	if e.Token != "" {
		return fmt.Sprintf("%s (near %q at offset %d)", e.Message, e.Token, e.Offset)
	}
	return fmt.Sprintf("%s (at offset %d)", e.Message, e.Offset)
}

// AST node types for portable Blade expressions.

type BladeLiteralExpr struct {
	Value any
}

func (*BladeLiteralExpr) bladeExprNode() {}

type BladeIdentExpr struct {
	Name string // e.g. "$user", "user", ".", "$"
}

func (*BladeIdentExpr) bladeExprNode() {}

type BladeUnaryExpr struct {
	Op      string // "!", "not", "-", "+"
	Operand BladeExprNode
}

func (*BladeUnaryExpr) bladeExprNode() {}

type BladeUpdateExpr struct {
	Op     string // "++", "--"
	Prefix bool
	Target BladeExprNode
}

func (*BladeUpdateExpr) bladeExprNode() {}

type BladeBinaryExpr struct {
	Op    string
	Left  BladeExprNode
	Right BladeExprNode
}

func (*BladeBinaryExpr) bladeExprNode() {}

type BladeConditionalExpr struct {
	Test       BladeExprNode
	Consequent BladeExprNode // nil when IsElvis == true (a ?: b)
	Alternate  BladeExprNode
	IsElvis    bool
}

func (*BladeConditionalExpr) bladeExprNode() {}

type BladeAssignExpr struct {
	Name  string
	Value BladeExprNode
}

func (*BladeAssignExpr) bladeExprNode() {}

type BladeMemberExpr struct {
	Object   BladeExprNode
	Property string
	Operator string // ".", "?.", "->", "?->"
	Optional bool   // true for "?." and "?->"
}

func (*BladeMemberExpr) bladeExprNode() {}

type BladeIndexExpr struct {
	Object   BladeExprNode
	Index    BladeExprNode
	Optional bool
}

func (*BladeIndexExpr) bladeExprNode() {}

type BladeCallExpr struct {
	Callee   BladeExprNode
	Args     []BladeExprNode
	Optional bool
}

func (*BladeCallExpr) bladeExprNode() {}

type BladePipeExpr struct {
	Value  BladeExprNode
	Filter string
	Args   []BladeExprNode
}

func (*BladePipeExpr) bladeExprNode() {}

type BladeCollectionEntry struct {
	Key    BladeExprNode
	Value  BladeExprNode
	HasKey bool
	RawKey string
}

type BladeArrayMapExpr struct {
	IsBracket bool
	Entries   []BladeCollectionEntry
}

func (*BladeArrayMapExpr) bladeExprNode() {}

// --- Lexer ---

type exprTokKind int

const (
	exprTokEOF exprTokKind = iota
	exprTokIdent
	exprTokNumber
	exprTokString
	exprTokOp
	exprTokPunct
)

type exprToken struct {
	kind   exprTokKind
	val    string
	offset int
}

var forbiddenExprIdentifiers = map[string]bool{
	"__proto__":   true,
	"prototype":   true,
	"constructor": true,
	"eval":        true,
	"Function":    true,
}

var unsupportedExprKeywords = map[string]bool{
	"new":      true,
	"function": true,
	"class":    true,
	"typeof":   true,
	"delete":   true,
	"void":     true,
	"import":   true,
	"return":   true,
	"throw":    true,
	"while":    true,
	"for":      true,
}

func tokenizeBladeExpr(input string) ([]exprToken, error) {
	var tokens []exprToken
	i := 0
	n := len(input)

	for i < n {
		ch := input[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}

		start := i

		// String literals: '...', "...", `...`
		if ch == '\'' || ch == '"' || ch == '`' {
			quote := ch
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				c := input[i]
				if c == '\\' {
					if i+1 >= n {
						return nil, &BladeExprSyntaxError{
							Offset:  start,
							Token:   string(quote),
							Message: "unterminated escape in string literal",
						}
					}
					next := input[i+1]
					switch next {
					case 'n':
						sb.WriteByte('\n')
					case 'r':
						sb.WriteByte('\r')
					case 't':
						sb.WriteByte('\t')
					case '\\', '\'', '"', '`', '$':
						sb.WriteByte(next)
					default:
						sb.WriteByte(next)
					}
					i += 2
					continue
				}
				if quote == '`' && c == '$' && i+1 < n && input[i+1] == '{' {
					return nil, &BladeExprSyntaxError{
						Offset:  i,
						Token:   "${",
						Message: "template literal interpolation ${...} is not part of the portable Blade expression subset; use + or {{ ... }}",
					}
				}
				if c == quote {
					closed = true
					i++
					break
				}
				sb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, &BladeExprSyntaxError{
					Offset:  start,
					Token:   string(quote),
					Message: "unclosed string literal in Blade expression",
				}
			}
			tokens = append(tokens, exprToken{kind: exprTokString, val: sb.String(), offset: start})
			continue
		}

		// Number literals: 123, 123.45, 1e5
		if ch >= '0' && ch <= '9' {
			for i < n && ((input[i] >= '0' && input[i] <= '9') || input[i] == '_') {
				i++
			}
			if i < n && input[i] == '.' && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9' {
				i++
				for i < n && ((input[i] >= '0' && input[i] <= '9') || input[i] == '_') {
					i++
				}
			}
			if i < n && (input[i] == 'e' || input[i] == 'E') {
				i++
				if i < n && (input[i] == '+' || input[i] == '-') {
					i++
				}
				expStart := i
				for i < n && input[i] >= '0' && input[i] <= '9' {
					i++
				}
				if i == expStart {
					return nil, &BladeExprSyntaxError{
						Offset:  start,
						Token:   input[start:i],
						Message: "malformed exponent in numeric literal",
					}
				}
			}
			rawNum := strings.ReplaceAll(input[start:i], "_", "")
			tokens = append(tokens, exprToken{kind: exprTokNumber, val: rawNum, offset: start})
			continue
		}

		// 3-char operators
		if i+3 <= n {
			three := input[i : i+3]
			switch three {
			case "===", "!==", "?->":
				tokens = append(tokens, exprToken{kind: exprTokOp, val: three, offset: start})
				i += 3
				continue
			case "...":
				return nil, &BladeExprSyntaxError{
					Offset:  start,
					Token:   "...",
					Message: "spread operator '...' is not supported in portable Blade expressions",
				}
			}
		}

		// 2-char operators
		if i+2 <= n {
			two := input[i : i+2]
			switch two {
			case "**":
				return nil, &BladeExprSyntaxError{
					Offset:  start,
					Token:   "**",
					Message: "exponentiation operator '**' is not supported in portable Blade expressions",
				}
			case "==", "!=", "<=", ">=", "&&", "||", "??", "?:", "?.", "->", "=>", "++", "--", "+=", "-=", "*=", "/=":
				tokens = append(tokens, exprToken{kind: exprTokOp, val: two, offset: start})
				i += 2
				continue
			}
		}

		// Identifiers (including $var)
		if isExprIdentStart(ch) {
			i++
			for i < n && isExprIdentPart(input[i]) {
				i++
			}
			ident := input[start:i]
			bare := strings.TrimPrefix(ident, "$")
			if forbiddenExprIdentifiers[ident] || forbiddenExprIdentifiers[bare] {
				return nil, &BladeExprSyntaxError{
					Offset:  start,
					Token:   ident,
					Message: fmt.Sprintf("forbidden identifier %q in Blade expression", ident),
				}
			}
			switch ident {
			case "and":
				tokens = append(tokens, exprToken{kind: exprTokOp, val: "&&", offset: start})
			case "or":
				tokens = append(tokens, exprToken{kind: exprTokOp, val: "||", offset: start})
			case "not":
				tokens = append(tokens, exprToken{kind: exprTokOp, val: "!", offset: start})
			default:
				tokens = append(tokens, exprToken{kind: exprTokIdent, val: ident, offset: start})
			}
			continue
		}

		// Single-char operators & punctuators
		switch ch {
		case '+', '-', '*', '/', '%', '!', '<', '>', '?', ':', '|', '=', '.':
			tokens = append(tokens, exprToken{kind: exprTokOp, val: string(ch), offset: start})
			i++
			continue
		case '(', ')', '[', ']', '{', '}', ',':
			tokens = append(tokens, exprToken{kind: exprTokPunct, val: string(ch), offset: start})
			i++
			continue
		}

		return nil, &BladeExprSyntaxError{
			Offset:  start,
			Token:   string(ch),
			Message: fmt.Sprintf("unexpected character %q in Blade expression", ch),
		}
	}

	tokens = append(tokens, exprToken{kind: exprTokEOF, offset: n})
	return tokens, nil
}

func isExprIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '$'
}

func isExprIdentPart(ch byte) bool {
	return isExprIdentStart(ch) || (ch >= '0' && ch <= '9')
}

// --- Recursive-Descent / Pratt Parser ---

type bladeExprParser struct {
	tokens          []exprToken
	pos             int
	depth           int
	allowAssignment bool
}

const maxBladeExprDepth = 64

var (
	compiledExprCache     sync.Map // string -> BladeExprNode
	compiledExprCacheSize atomic.Int64
	compiledStmtCache     sync.Map // string -> BladeExprNode
)

// ParseBladeExpression lexes and parses a portable Blade expression into an AST,
// returning a *BladeExprSyntaxError on malformed or unsupported syntax (including assignments).
func ParseBladeExpression(expr string) (BladeExprNode, error) {
	return parseBladeExprInternal(expr, false)
}

// ParseBladeStatement lexes and parses a Blade statement (such as a @for initializer/step
// or server-side @php statement) where assignments and ++/-- updates are permitted.
func ParseBladeStatement(expr string) (BladeExprNode, error) {
	return parseBladeExprInternal(expr, true)
}

func parseBladeExprInternal(expr string, allowAssignment bool) (BladeExprNode, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, &BladeExprSyntaxError{
			Offset:  0,
			Message: "empty Blade expression",
		}
	}
	if !allowAssignment {
		if cached, ok := compiledExprCache.Load(trimmed); ok {
			return cached.(BladeExprNode), nil
		}
	} else {
		if cached, ok := compiledStmtCache.Load(trimmed); ok {
			return cached.(BladeExprNode), nil
		}
	}

	tokens, err := tokenizeBladeExpr(expr)
	if err != nil {
		return nil, err
	}
	p := &bladeExprParser{tokens: tokens, allowAssignment: allowAssignment}
	node, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != exprTokEOF {
		tok := p.peek()
		if tok.kind == exprTokOp && tok.val == "=" && !allowAssignment {
			return nil, &BladeExprSyntaxError{
				Offset:  tok.offset,
				Token:   "=",
				Message: "assignment '=' is not allowed in portable Blade expressions",
			}
		}
		return nil, &BladeExprSyntaxError{
			Offset:  tok.offset,
			Token:   tok.val,
			Message: fmt.Sprintf("unexpected token %q after expression", tok.val),
		}
	}

	if len(trimmed) <= 512 && compiledExprCacheSize.Load() < 8192 {
		if !allowAssignment {
			if _, loaded := compiledExprCache.LoadOrStore(trimmed, node); !loaded {
				compiledExprCacheSize.Add(1)
			}
		} else {
			if _, loaded := compiledStmtCache.LoadOrStore(trimmed, node); !loaded {
				compiledExprCacheSize.Add(1)
			}
		}
	}
	return node, nil
}

func (p *bladeExprParser) peek() exprToken {
	if p.pos >= len(p.tokens) {
		return exprToken{kind: exprTokEOF}
	}
	return p.tokens[p.pos]
}

func (p *bladeExprParser) peekAt(offset int) exprToken {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		return exprToken{kind: exprTokEOF}
	}
	return p.tokens[idx]
}

func (p *bladeExprParser) next() exprToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *bladeExprParser) enter() error {
	p.depth++
	if p.depth > maxBladeExprDepth {
		tok := p.peek()
		return &BladeExprSyntaxError{
			Offset:  tok.offset,
			Token:   tok.val,
			Message: "expression exceeds maximum nesting depth",
		}
	}
	return nil
}

func (p *bladeExprParser) leave() {
	p.depth--
}

func (p *bladeExprParser) parseExpression() (BladeExprNode, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	return p.parseAssignment()
}

func (p *bladeExprParser) parseAssignment() (BladeExprNode, error) {
	// Support optional let/const/var x = rhs (used in @php / @for initializers)
	tok := p.peek()
	if tok.kind == exprTokIdent && (tok.val == "let" || tok.val == "const" || tok.val == "var") {
		if !p.allowAssignment {
			return nil, &BladeExprSyntaxError{
				Offset:  tok.offset,
				Token:   tok.val,
				Message: fmt.Sprintf("variable declaration %q is not allowed in portable Blade expressions", tok.val),
			}
		}
		if p.peekAt(1).kind == exprTokIdent && p.peekAt(2).kind == exprTokOp && p.peekAt(2).val == "=" {
			p.next() // let/const/var
			idTok := p.next()
			p.next() // '='
			rhs, err := p.parseAssignment()
			if err != nil {
				return nil, err
			}
			return &BladeAssignExpr{Name: idTok.val, Value: rhs}, nil
		}
	}
	if tok.kind == exprTokIdent && p.peekAt(1).kind == exprTokOp {
		op := p.peekAt(1).val
		if op == "=" || op == "+=" || op == "-=" || op == "*=" || op == "/=" {
			if !p.allowAssignment {
				eqTok := p.peekAt(1)
				return nil, &BladeExprSyntaxError{
					Offset:  eqTok.offset,
					Token:   op,
					Message: fmt.Sprintf("assignment %q is not allowed in portable Blade expressions", op),
				}
			}
			idTok := p.next()
			p.next() // op
			rhs, err := p.parseAssignment()
			if err != nil {
				return nil, err
			}
			if op != "=" {
				binOp := string(op[0])
				rhs = &BladeBinaryExpr{
					Op:    binOp,
					Left:  &BladeIdentExpr{Name: idTok.val},
					Right: rhs,
				}
			}
			return &BladeAssignExpr{Name: idTok.val, Value: rhs}, nil
		}
	}
	return p.parsePipe()
}

func (p *bladeExprParser) parsePipe() (BladeExprNode, error) {
	left, err := p.parseConditional()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && p.peek().val == "|" {
		pipeTok := p.next()
		nextTok := p.peek()
		if nextTok.kind == exprTokIdent && !isLiteralKeywordIdent(nextTok.val) {
			filterTok := p.next()
			var args []BladeExprNode
			if p.peek().kind == exprTokPunct && p.peek().val == "(" {
				var callErr error
				args, callErr = p.parseArgList()
				if callErr != nil {
					return nil, callErr
				}
			}
			left = &BladePipeExpr{
				Value:  left,
				Filter: filterTok.val,
				Args:   args,
			}
			continue
		}
		// Numeric bitwise-OR fallback when RHS is a numeric/parenthesized expression
		if nextTok.kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  pipeTok.offset,
				Token:   "|",
				Message: "missing filter or operand after '|'",
			}
		}
		rhs, err := p.parseConditional()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: "|", Left: left, Right: rhs}
	}
	return left, nil
}

func isLiteralKeywordIdent(s string) bool {
	switch s {
	case "true", "TRUE", "false", "FALSE", "null", "NULL", "nil", "undefined":
		return true
	}
	return false
}

func (p *bladeExprParser) parseConditional() (BladeExprNode, error) {
	test, err := p.parseNullish()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == exprTokOp && p.peek().val == "?:" {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   "?:",
				Message: "missing fallback expression after '?:'",
			}
		}
		alt, err := p.parseConditional()
		if err != nil {
			return nil, err
		}
		return &BladeConditionalExpr{Test: test, Alternate: alt, IsElvis: true}, nil
	}
	if p.peek().kind == exprTokOp && p.peek().val == "?" {
		qTok := p.next()
		// Also handle `? :` spaced Elvis
		if p.peek().kind == exprTokOp && p.peek().val == ":" {
			p.next()
			alt, err := p.parseConditional()
			if err != nil {
				return nil, err
			}
			return &BladeConditionalExpr{Test: test, Alternate: alt, IsElvis: true}, nil
		}
		cons, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != exprTokOp || p.peek().val != ":" {
			return nil, &BladeExprSyntaxError{
				Offset:  qTok.offset,
				Token:   "?",
				Message: "missing ':' in ternary conditional expression",
			}
		}
		p.next() // ':'
		alt, err := p.parseConditional()
		if err != nil {
			return nil, err
		}
		return &BladeConditionalExpr{Test: test, Consequent: cons, Alternate: alt}, nil
	}
	return test, nil
}

func (p *bladeExprParser) parseNullish() (BladeExprNode, error) {
	left, err := p.parseLogicalOr()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && p.peek().val == "??" {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   "??",
				Message: "missing right-hand operand after '??'",
			}
		}
		right, err := p.parseLogicalOr()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: "??", Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseLogicalOr() (BladeExprNode, error) {
	left, err := p.parseLogicalAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && p.peek().val == "||" {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   "||",
				Message: "missing right-hand operand after '||'",
			}
		}
		right, err := p.parseLogicalAnd()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: "||", Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseLogicalAnd() (BladeExprNode, error) {
	left, err := p.parseEquality()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && p.peek().val == "&&" {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   "&&",
				Message: "missing right-hand operand after '&&'",
			}
		}
		right, err := p.parseEquality()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: "&&", Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseEquality() (BladeExprNode, error) {
	left, err := p.parseRelational()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp {
		op := p.peek().val
		if op != "==" && op != "!=" && op != "===" && op != "!==" {
			break
		}
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   op,
				Message: fmt.Sprintf("missing right-hand operand after %q", op),
			}
		}
		right, err := p.parseRelational()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseRelational() (BladeExprNode, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp {
		op := p.peek().val
		if op != "<" && op != "<=" && op != ">" && op != ">=" {
			break
		}
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   op,
				Message: fmt.Sprintf("missing right-hand operand after %q", op),
			}
		}
		right, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseAdditive() (BladeExprNode, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && (p.peek().val == "+" || p.peek().val == "-") {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   opTok.val,
				Message: fmt.Sprintf("missing right-hand operand after %q", opTok.val),
			}
		}
		right, err := p.parseMultiplicative()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: opTok.val, Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseMultiplicative() (BladeExprNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == exprTokOp && (p.peek().val == "*" || p.peek().val == "/" || p.peek().val == "%") {
		opTok := p.next()
		if p.peek().kind == exprTokEOF {
			return nil, &BladeExprSyntaxError{
				Offset:  opTok.offset,
				Token:   opTok.val,
				Message: fmt.Sprintf("missing right-hand operand after %q", opTok.val),
			}
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &BladeBinaryExpr{Op: opTok.val, Left: left, Right: right}
	}
	return left, nil
}

func (p *bladeExprParser) parseUnary() (BladeExprNode, error) {
	tok := p.peek()
	if tok.kind == exprTokOp && (tok.val == "!" || tok.val == "-" || tok.val == "+") {
		p.next()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &BladeUnaryExpr{Op: tok.val, Operand: operand}, nil
	}
	if tok.kind == exprTokOp && (tok.val == "++" || tok.val == "--") {
		if !p.allowAssignment {
			return nil, &BladeExprSyntaxError{
				Offset:  tok.offset,
				Token:   tok.val,
				Message: fmt.Sprintf("mutation operator %q is not allowed in portable Blade expressions", tok.val),
			}
		}
		p.next()
		target, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}
		return &BladeUpdateExpr{Op: tok.val, Prefix: true, Target: target}, nil
	}
	return p.parsePostfix()
}

func (p *bladeExprParser) parsePostfix() (BladeExprNode, error) {
	expr, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	for {
		tok := p.peek()
		// Member access: ., ?., ->, ?->
		if tok.kind == exprTokOp && (tok.val == "." || tok.val == "?." || tok.val == "->" || tok.val == "?->") {
			opTok := p.next()
			isOpt := opTok.val == "?." || opTok.val == "?->"

			// Optional index/call shorthand: $arr?.[0] or $fn?.()
			if opTok.val == "?." && p.peek().kind == exprTokPunct && p.peek().val == "[" {
				p.next() // '['
				idxExpr, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				if p.peek().kind != exprTokPunct || p.peek().val != "]" {
					return nil, &BladeExprSyntaxError{
						Offset:  p.peek().offset,
						Token:   p.peek().val,
						Message: "missing closing ']' in index access",
					}
				}
				p.next()
				expr = &BladeIndexExpr{Object: expr, Index: idxExpr, Optional: true}
				continue
			}
			if opTok.val == "?." && p.peek().kind == exprTokPunct && p.peek().val == "(" {
				args, err := p.parseArgList()
				if err != nil {
					return nil, err
				}
				expr = &BladeCallExpr{Callee: expr, Args: args, Optional: true}
				continue
			}

			propTok := p.peek()
			if propTok.kind != exprTokIdent {
				return nil, &BladeExprSyntaxError{
					Offset:  propTok.offset,
					Token:   propTok.val,
					Message: fmt.Sprintf("expected property or method identifier after %q", opTok.val),
				}
			}
			p.next()
			propName := propTok.val
			if forbiddenExprIdentifiers[propName] {
				return nil, &BladeExprSyntaxError{
					Offset:  propTok.offset,
					Token:   propName,
					Message: fmt.Sprintf("forbidden property %q in Blade expression", propName),
				}
			}
			expr = &BladeMemberExpr{
				Object:   expr,
				Property: propName,
				Operator: opTok.val,
				Optional: isOpt,
			}
			continue
		}

		// Index access: [expr]
		if tok.kind == exprTokPunct && tok.val == "[" {
			openTok := p.next()
			if p.peek().kind == exprTokPunct && p.peek().val == "]" {
				return nil, &BladeExprSyntaxError{
					Offset:  openTok.offset,
					Token:   "[]",
					Message: "empty index expression '[]'",
				}
			}
			idxTokOffset := p.peek().offset
			idxExpr, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if lit, isLit := idxExpr.(*BladeLiteralExpr); isLit {
				if ks, isS := lit.Value.(string); isS && forbiddenExprIdentifiers[ks] {
					return nil, &BladeExprSyntaxError{
						Offset:  idxTokOffset,
						Token:   ks,
						Message: fmt.Sprintf("forbidden index key %q in Blade expression", ks),
					}
				}
			}
			if p.peek().kind != exprTokPunct || p.peek().val != "]" {
				return nil, &BladeExprSyntaxError{
					Offset:  openTok.offset,
					Token:   "[",
					Message: "unclosed '[' in index expression",
				}
			}
			p.next() // ']'
			expr = &BladeIndexExpr{Object: expr, Index: idxExpr}
			continue
		}

		// Function or method call: (arg1, arg2, ...)
		if tok.kind == exprTokPunct && tok.val == "(" {
			args, err := p.parseArgList()
			if err != nil {
				return nil, err
			}
			expr = &BladeCallExpr{Callee: expr, Args: args}
			continue
		}

		// Postfix ++ / --
		if tok.kind == exprTokOp && (tok.val == "++" || tok.val == "--") {
			if !p.allowAssignment {
				return nil, &BladeExprSyntaxError{
					Offset:  tok.offset,
					Token:   tok.val,
					Message: fmt.Sprintf("mutation operator %q is not allowed in portable Blade expressions", tok.val),
				}
			}
			p.next()
			expr = &BladeUpdateExpr{Op: tok.val, Prefix: false, Target: expr}
			continue
		}

		break
	}

	return expr, nil
}

func (p *bladeExprParser) parseArgList() ([]BladeExprNode, error) {
	openTok := p.next() // '('
	var args []BladeExprNode
	if p.peek().kind == exprTokPunct && p.peek().val == ")" {
		p.next()
		return args, nil
	}
	for {
		arg, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if p.peek().kind == exprTokPunct && p.peek().val == "," {
			p.next()
			// Allow trailing comma in call args
			if p.peek().kind == exprTokPunct && p.peek().val == ")" {
				break
			}
			continue
		}
		break
	}
	if p.peek().kind != exprTokPunct || p.peek().val != ")" {
		return nil, &BladeExprSyntaxError{
			Offset:  openTok.offset,
			Token:   "(",
			Message: "unclosed '(' in call arguments",
		}
	}
	p.next()
	return args, nil
}

func (p *bladeExprParser) parsePrimary() (BladeExprNode, error) {
	tok := p.peek()

	switch tok.kind {
	case exprTokString:
		p.next()
		return &BladeLiteralExpr{Value: tok.val}, nil

	case exprTokNumber:
		p.next()
		val, err := parseExactNumberLiteral(tok.val, tok.offset)
		if err != nil {
			return nil, err
		}
		return &BladeLiteralExpr{Value: val}, nil

	case exprTokIdent:
		if unsupportedExprKeywords[tok.val] {
			return nil, &BladeExprSyntaxError{
				Offset:  tok.offset,
				Token:   tok.val,
				Message: fmt.Sprintf("keyword %q is not supported in portable Blade expressions", tok.val),
			}
		}
		p.next()
		switch tok.val {
		case "true", "TRUE":
			return &BladeLiteralExpr{Value: true}, nil
		case "false", "FALSE":
			return &BladeLiteralExpr{Value: false}, nil
		case "null", "NULL", "nil", "undefined":
			return &BladeLiteralExpr{Value: nil}, nil
		}
		// Reject arrow function `x => ...` outside array/map key context
		if p.peek().kind == exprTokOp && p.peek().val == "=>" {
			return nil, &BladeExprSyntaxError{
				Offset:  p.peek().offset,
				Token:   "=>",
				Message: "arrow functions are not supported in portable Blade expressions",
			}
		}
		return &BladeIdentExpr{Name: tok.val}, nil

	case exprTokOp:
		// Standalone "." or ".Title" Go-template root shorthand
		if tok.val == "." {
			p.next()
			root := BladeExprNode(&BladeIdentExpr{Name: "."})
			if p.peek().kind == exprTokIdent {
				propTok := p.next()
				if forbiddenExprIdentifiers[propTok.val] {
					return nil, &BladeExprSyntaxError{
						Offset:  propTok.offset,
						Token:   propTok.val,
						Message: fmt.Sprintf("forbidden property %q in Blade expression", propTok.val),
					}
				}
				return &BladeMemberExpr{
					Object:   root,
					Property: propTok.val,
					Operator: ".",
				}, nil
			}
			return root, nil
		}

	case exprTokPunct:
		if tok.val == "(" {
			openTok := p.next()
			if p.peek().kind == exprTokPunct && p.peek().val == ")" {
				p.next()
				if p.peek().kind == exprTokOp && p.peek().val == "=>" {
					return nil, &BladeExprSyntaxError{
						Offset:  p.peek().offset,
						Token:   "=>",
						Message: "arrow functions are not supported in portable Blade expressions",
					}
				}
				return nil, &BladeExprSyntaxError{
					Offset:  openTok.offset,
					Token:   "()",
					Message: "empty parenthesized expression '()'",
				}
			}
			inner, err := p.parseExpression()
			if err != nil {
				if p.peek().kind == exprTokPunct && p.peek().val == "," {
					// Could be `(a, b) => ...`
					for p.peek().kind != exprTokEOF && !(p.peek().kind == exprTokPunct && p.peek().val == ")") {
						p.next()
					}
					if p.peek().kind == exprTokPunct && p.peek().val == ")" && p.peekAt(1).kind == exprTokOp && p.peekAt(1).val == "=>" {
						return nil, &BladeExprSyntaxError{
							Offset:  p.peekAt(1).offset,
							Token:   "=>",
							Message: "arrow functions are not supported in portable Blade expressions",
						}
					}
				}
				return nil, err
			}
			if p.peek().kind == exprTokPunct && p.peek().val == "," {
				for p.peek().kind != exprTokEOF && !(p.peek().kind == exprTokPunct && p.peek().val == ")") {
					p.next()
				}
				if p.peek().kind == exprTokPunct && p.peek().val == ")" && p.peekAt(1).kind == exprTokOp && p.peekAt(1).val == "=>" {
					return nil, &BladeExprSyntaxError{
						Offset:  p.peekAt(1).offset,
						Token:   "=>",
						Message: "arrow functions are not supported in portable Blade expressions",
					}
				}
			}
			if p.peek().kind != exprTokPunct || p.peek().val != ")" {
				return nil, &BladeExprSyntaxError{
					Offset:  openTok.offset,
					Token:   "(",
					Message: "unclosed '(' in Blade expression",
				}
			}
			p.next()
			if p.peek().kind == exprTokOp && p.peek().val == "=>" {
				return nil, &BladeExprSyntaxError{
					Offset:  p.peek().offset,
					Token:   "=>",
					Message: "arrow functions are not supported in portable Blade expressions",
				}
			}
			return inner, nil
		}
		if tok.val == "[" {
			return p.parseBracketCollection()
		}
		if tok.val == "{" {
			return p.parseBraceCollection()
		}
	}

	return nil, &BladeExprSyntaxError{
		Offset:  tok.offset,
		Token:   tok.val,
		Message: fmt.Sprintf("unexpected token %q in Blade expression", tok.val),
	}
}

func (p *bladeExprParser) parseBracketCollection() (BladeExprNode, error) {
	openTok := p.next() // '['
	var entries []BladeCollectionEntry
	if p.peek().kind == exprTokPunct && p.peek().val == "]" {
		p.next()
		return &BladeArrayMapExpr{IsBracket: true, Entries: entries}, nil
	}
	for {
		if p.peek().kind == exprTokIdent &&
			p.peekAt(1).kind == exprTokOp && (p.peekAt(1).val == "=>" || p.peekAt(1).val == ":") {
			keyTok := p.next()
			if forbiddenExprIdentifiers[keyTok.val] {
				return nil, &BladeExprSyntaxError{
					Offset:  keyTok.offset,
					Token:   keyTok.val,
					Message: fmt.Sprintf("forbidden array/map key %q", keyTok.val),
				}
			}
			p.next() // '=>' or ':'
			valExpr, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if strings.HasPrefix(keyTok.val, "$") {
				entries = append(entries, BladeCollectionEntry{
					Key:    &BladeIdentExpr{Name: keyTok.val},
					Value:  valExpr,
					HasKey: true,
				})
			} else {
				entries = append(entries, BladeCollectionEntry{
					RawKey: keyTok.val,
					Value:  valExpr,
					HasKey: true,
				})
			}
		} else {
			keyOffset := p.peek().offset
			first, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if p.peek().kind == exprTokOp && (p.peek().val == "=>" || p.peek().val == ":") {
				if lit, isLit := first.(*BladeLiteralExpr); isLit {
					if ks, isS := lit.Value.(string); isS && forbiddenExprIdentifiers[ks] {
						return nil, &BladeExprSyntaxError{
							Offset:  keyOffset,
							Token:   ks,
							Message: fmt.Sprintf("forbidden array/map key %q", ks),
						}
					}
				}
				p.next()
				valExpr, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				entries = append(entries, BladeCollectionEntry{
					Key:    first,
					Value:  valExpr,
					HasKey: true,
				})
			} else {
				entries = append(entries, BladeCollectionEntry{
					Value:  first,
					HasKey: false,
				})
			}
		}
		if p.peek().kind == exprTokPunct && p.peek().val == "," {
			p.next()
			if p.peek().kind == exprTokPunct && p.peek().val == "]" {
				break
			}
			continue
		}
		break
	}
	if p.peek().kind != exprTokPunct || p.peek().val != "]" {
		return nil, &BladeExprSyntaxError{
			Offset:  openTok.offset,
			Token:   "[",
			Message: "unclosed '[' in array literal",
		}
	}
	p.next()
	return &BladeArrayMapExpr{IsBracket: true, Entries: entries}, nil
}

func (p *bladeExprParser) parseBraceCollection() (BladeExprNode, error) {
	openTok := p.next() // '{'
	var entries []BladeCollectionEntry
	if p.peek().kind == exprTokPunct && p.peek().val == "}" {
		p.next()
		return &BladeArrayMapExpr{IsBracket: false, Entries: entries}, nil
	}
	for {
		// Support { ident: val }, { 'str': val }, { [computed]: val }, or shorthand { ident }
		if p.peek().kind == exprTokPunct && p.peek().val == "[" {
			p.next()
			keyExpr, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if p.peek().kind != exprTokPunct || p.peek().val != "]" {
				return nil, &BladeExprSyntaxError{
					Offset:  openTok.offset,
					Token:   "[",
					Message: "unclosed '[' in computed object key",
				}
			}
			p.next()
			if p.peek().kind != exprTokOp || (p.peek().val != ":" && p.peek().val != "=>") {
				return nil, &BladeExprSyntaxError{
					Offset:  p.peek().offset,
					Token:   p.peek().val,
					Message: "expected ':' after computed object key",
				}
			}
			p.next()
			valExpr, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			entries = append(entries, BladeCollectionEntry{Key: keyExpr, Value: valExpr, HasKey: true})
		} else if p.peek().kind == exprTokIdent && !strings.HasPrefix(p.peek().val, "$") &&
			p.peekAt(1).kind == exprTokOp && (p.peekAt(1).val == ":" || p.peekAt(1).val == "=>") {
			keyTok := p.next()
			if forbiddenExprIdentifiers[keyTok.val] {
				return nil, &BladeExprSyntaxError{
					Offset:  keyTok.offset,
					Token:   keyTok.val,
					Message: fmt.Sprintf("forbidden object key %q", keyTok.val),
				}
			}
			p.next() // ':' or '=>'
			valExpr, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			entries = append(entries, BladeCollectionEntry{
				RawKey: keyTok.val,
				Value:  valExpr,
				HasKey: true,
			})
		} else {
			first, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if p.peek().kind == exprTokOp && (p.peek().val == ":" || p.peek().val == "=>") {
				p.next()
				valExpr, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				entries = append(entries, BladeCollectionEntry{Key: first, Value: valExpr, HasKey: true})
			} else if id, ok := first.(*BladeIdentExpr); ok {
				entries = append(entries, BladeCollectionEntry{
					RawKey: strings.TrimPrefix(id.Name, "$"),
					Value:  first,
					HasKey: true,
				})
			} else {
				entries = append(entries, BladeCollectionEntry{Value: first, HasKey: false})
			}
		}

		if p.peek().kind == exprTokPunct && p.peek().val == "," {
			p.next()
			if p.peek().kind == exprTokPunct && p.peek().val == "}" {
				break
			}
			continue
		}
		break
	}
	if p.peek().kind != exprTokPunct || p.peek().val != "}" {
		return nil, &BladeExprSyntaxError{
			Offset:  openTok.offset,
			Token:   "{",
			Message: "unclosed '{' in object literal",
		}
	}
	p.next()
	return &BladeArrayMapExpr{IsBracket: false, Entries: entries}, nil
}

func parseExactNumberLiteral(raw string, offset int) (any, error) {
	if !strings.ContainsAny(raw, ".eE") {
		if iv, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if iv >= -9007199254740991 && iv <= 9007199254740991 && iv >= int64(math.MinInt) && iv <= int64(math.MaxInt) {
				return int(iv), nil
			}
			return iv, nil
		}
		if uv, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return uv, nil
		}
		return nil, &BladeExprSyntaxError{
			Offset:  offset,
			Token:   raw,
			Message: fmt.Sprintf("integer literal %q overflows 64-bit integer range", raw),
		}
	}
	fv, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, &BladeExprSyntaxError{
			Offset:  offset,
			Token:   raw,
			Message: fmt.Sprintf("invalid numeric literal %q", raw),
		}
	}
	return fv, nil
}

// --- Evaluator ---

// EvalBladeExpression parses and evaluates a portable Blade expression against data.
func EvalBladeExpression(expr string, data any) (any, error) {
	node, err := ParseBladeExpression(expr)
	if err != nil {
		return nil, err
	}
	env := &bladeRenderEnv{
		sections:  make(map[string]string),
		stacks:    make(map[string][]string),
		onceSet:   make(map[string]bool),
		macros:    make(map[string]bladeMacro),
		fragments: make(map[string]string),
	}
	scope := buildRootScope(data)
	return env.evalASTNode(node, scope)
}

func (env *bladeRenderEnv) evalASTNode(node BladeExprNode, scope *bladeScope) (any, error) {
	if node == nil {
		return nil, nil
	}
	switch n := node.(type) {
	case *BladeLiteralExpr:
		return n.Value, nil

	case *BladeIdentExpr:
		if n.Name == "." || n.Name == "$" {
			v, _ := scope.get("__root__")
			return v, nil
		}
		if v, ok := scope.get(n.Name); ok {
			return v, nil
		}
		if rootVal, hasRoot := scope.get("__root__"); hasRoot && rootVal != nil {
			return bladeLookupProp(rootVal, strings.TrimPrefix(n.Name, "$")), nil
		}
		return nil, nil

	case *BladeAssignExpr:
		val, err := env.evalASTNode(n.Value, scope)
		if err != nil {
			return nil, err
		}
		scope.assignOrSet(n.Name, val)
		return val, nil

	case *BladeUpdateExpr:
		id, ok := n.Target.(*BladeIdentExpr)
		if !ok {
			cur, err := env.evalASTNode(n.Target, scope)
			if err != nil {
				return nil, err
			}
			return cur, nil
		}
		cur, _ := env.evalASTNode(id, scope)
		var next any
		if iv, okInt := bladeTryExactInt64(cur); okInt {
			if n.Op == "++" {
				next = iv + 1
			} else {
				next = iv - 1
			}
		} else {
			fv := bladeToFloat(cur)
			if n.Op == "++" {
				next = fv + 1
			} else {
				next = fv - 1
			}
		}
		scope.assignOrSet(id.Name, next)
		if n.Prefix {
			return next, nil
		}
		return cur, nil

	case *BladeUnaryExpr:
		val, err := env.evalASTNode(n.Operand, scope)
		if err != nil {
			return nil, err
		}
		switch n.Op {
		case "!":
			return !bladeIsTruthy(val), nil
		case "-":
			if iv, ok := bladeTryExactInt64(val); ok && iv != math.MinInt64 {
				return -iv, nil
			}
			if uv, ok := bladeTryExactUint64(val); ok && uv == uint64(math.MaxInt64)+1 {
				return int64(math.MinInt64), nil
			}
			return -bladeToFloat(val), nil
		case "+":
			if iv, ok := bladeTryExactInt64(val); ok {
				return iv, nil
			}
			return bladeToFloat(val), nil
		}
		return val, nil

	case *BladeConditionalExpr:
		testVal, err := env.evalASTNode(n.Test, scope)
		if err != nil {
			return nil, err
		}
		if n.IsElvis {
			if bladeIsTruthy(testVal) {
				return testVal, nil
			}
			return env.evalASTNode(n.Alternate, scope)
		}
		if bladeIsTruthy(testVal) {
			return env.evalASTNode(n.Consequent, scope)
		}
		return env.evalASTNode(n.Alternate, scope)

	case *BladeBinaryExpr:
		return env.evalBinaryExpr(n, scope)

	case *BladeMemberExpr:
		obj, err := env.evalASTNode(n.Object, scope)
		if err != nil {
			return nil, err
		}
		if obj == nil {
			return nil, nil
		}
		return bladeLookupProp(obj, n.Property), nil

	case *BladeIndexExpr:
		obj, err := env.evalASTNode(n.Object, scope)
		if err != nil {
			return nil, err
		}
		if obj == nil {
			return nil, nil
		}
		idx, err := env.evalASTNode(n.Index, scope)
		if err != nil {
			return nil, err
		}
		return bladeLookupIndex(obj, idx), nil

	case *BladeCallExpr:
		return env.evalCallExpr(n, scope)

	case *BladePipeExpr:
		return env.evalPipeExpr(n, scope)

	case *BladeArrayMapExpr:
		return env.evalCollectionExpr(n, scope)
	}
	return nil, nil
}

func (s *bladeScope) assignOrSet(k string, v any) {
	bare := strings.TrimPrefix(strings.TrimSpace(k), "$")
	if bare == "" {
		return
	}
	for cur := s; cur != nil; cur = cur.parent {
		if _, ok := cur.vars[bare]; ok {
			cur.vars[bare] = v
			cur.vars["$"+bare] = v
			return
		}
		if _, ok := cur.vars["$"+bare]; ok {
			cur.vars[bare] = v
			cur.vars["$"+bare] = v
			return
		}
	}
	s.setLocal(bare, v)
}

func (env *bladeRenderEnv) evalBinaryExpr(n *BladeBinaryExpr, scope *bladeScope) (any, error) {
	switch n.Op {
	case "??":
		lhs, err := env.evalASTNode(n.Left, scope)
		if err != nil {
			return nil, err
		}
		if lhs != nil && lhs != "" {
			return lhs, nil
		}
		return env.evalASTNode(n.Right, scope)

	case "||":
		lhs, err := env.evalASTNode(n.Left, scope)
		if err != nil {
			return nil, err
		}
		if bladeIsTruthy(lhs) {
			return true, nil
		}
		rhs, err := env.evalASTNode(n.Right, scope)
		if err != nil {
			return nil, err
		}
		return bladeIsTruthy(rhs), nil

	case "&&":
		lhs, err := env.evalASTNode(n.Left, scope)
		if err != nil {
			return nil, err
		}
		if !bladeIsTruthy(lhs) {
			return false, nil
		}
		rhs, err := env.evalASTNode(n.Right, scope)
		if err != nil {
			return nil, err
		}
		return bladeIsTruthy(rhs), nil
	}

	lhs, err := env.evalASTNode(n.Left, scope)
	if err != nil {
		return nil, err
	}
	rhs, err := env.evalASTNode(n.Right, scope)
	if err != nil {
		return nil, err
	}

	switch n.Op {
	case "==":
		return bladeEqual(lhs, rhs), nil
	case "!=":
		return !bladeEqual(lhs, rhs), nil
	case "===":
		return bladeStrictEqual(lhs, rhs), nil
	case "!==":
		return !bladeStrictEqual(lhs, rhs), nil
	case "<":
		return bladeCompare(lhs, rhs) < 0, nil
	case "<=":
		return bladeCompare(lhs, rhs) <= 0, nil
	case ">":
		return bladeCompare(lhs, rhs) > 0, nil
	case ">=":
		return bladeCompare(lhs, rhs) >= 0, nil
	case "+":
		if isBladeStringLike(lhs) || isBladeStringLike(rhs) {
			return formatPortableString(lhs) + formatPortableString(rhs), nil
		}
		if li, okL := bladeTryExactInt64(lhs); okL {
			if ri, okR := bladeTryExactInt64(rhs); okR {
				if sum, ok := addInt64Checked(li, ri); ok {
					return sum, nil
				}
			}
		}
		return bladeToFloat(lhs) + bladeToFloat(rhs), nil
	case "-":
		if li, okL := bladeTryExactInt64(lhs); okL {
			if ri, okR := bladeTryExactInt64(rhs); okR {
				if diff, ok := subInt64Checked(li, ri); ok {
					return diff, nil
				}
			}
		}
		return bladeToFloat(lhs) - bladeToFloat(rhs), nil
	case "*":
		if li, okL := bladeTryExactInt64(lhs); okL {
			if ri, okR := bladeTryExactInt64(rhs); okR {
				if prod, ok := mulInt64Checked(li, ri); ok {
					return prod, nil
				}
			}
		}
		return bladeToFloat(lhs) * bladeToFloat(rhs), nil
	case "/":
		if li, okL := bladeTryExactInt64(lhs); okL {
			if ri, okR := bladeTryExactInt64(rhs); okR {
				if ri == 0 {
					return int64(0), nil
				}
				if li != math.MinInt64 || ri != -1 {
					if li%ri == 0 {
						return li / ri, nil
					}
				}
			}
		}
		rf := bladeToFloat(rhs)
		if rf == 0 {
			return float64(0), nil
		}
		return bladeToFloat(lhs) / rf, nil
	case "%":
		if li, okL := bladeTryExactInt64(lhs); okL {
			if ri, okR := bladeTryExactInt64(rhs); okR {
				if ri == 0 {
					return int64(0), nil
				}
				if li == math.MinInt64 && ri == -1 {
					return int64(0), nil
				}
				return li % ri, nil
			}
		}
		rf := int64(bladeToFloat(rhs))
		if rf == 0 {
			return int64(0), nil
		}
		return int64(bladeToFloat(lhs)) % rf, nil
	case "|":
		li, _ := bladeTryExactInt64(lhs)
		ri, _ := bladeTryExactInt64(rhs)
		return li | ri, nil
	}
	return nil, nil
}

func isBladeStringLike(v any) bool {
	switch v.(type) {
	case string, SafeHTML, template.HTML, template.HTMLAttr:
		return true
	}
	return false
}

func addInt64Checked(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func subInt64Checked(a, b int64) (int64, bool) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, false
	}
	return a - b, true
}

func mulInt64Checked(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		return 0, false
	}
	res := a * b
	if res/a != b {
		return 0, false
	}
	return res, true
}

func bladeTryExactInt64(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint:
		if uint64(n) <= uint64(math.MaxInt64) {
			return int64(n), true
		}
		return 0, false
	case uint64:
		if n <= uint64(math.MaxInt64) {
			return int64(n), true
		}
		return 0, false
	case json.Number:
		s := strings.TrimSpace(n.String())
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				return iv, true
			}
		}
		return 0, false
	case map[string]any:
		if t, _ := n[rawgoTypeKey].(string); t == rawgoTypeInt64 || t == rawgoTypeUint64 {
			if valStr, ok := n["value"].(string); ok {
				if iv, err := strconv.ParseInt(strings.TrimSpace(valStr), 10, 64); err == nil {
					return iv, true
				}
			}
		}
	}
	return 0, false
}

func bladeTryExactUint64(v any) (uint64, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case uint:
		return uint64(n), true
	case uint8:
		return uint64(n), true
	case uint16:
		return uint64(n), true
	case uint32:
		return uint64(n), true
	case uint64:
		return n, true
	case int:
		if n >= 0 {
			return uint64(n), true
		}
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	case json.Number:
		s := strings.TrimSpace(n.String())
		if !strings.ContainsAny(s, ".eE") && !strings.HasPrefix(s, "-") {
			if uv, err := strconv.ParseUint(s, 10, 64); err == nil {
				return uv, true
			}
		}
	case map[string]any:
		if t, _ := n[rawgoTypeKey].(string); t == rawgoTypeUint64 || t == rawgoTypeInt64 {
			if valStr, ok := n["value"].(string); ok && !strings.HasPrefix(strings.TrimSpace(valStr), "-") {
				if uv, err := strconv.ParseUint(strings.TrimSpace(valStr), 10, 64); err == nil {
					return uv, true
				}
			}
		}
	}
	return 0, false
}

func bladeStrictEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	// Booleans only equal booleans in ===
	ab, aIsBool := a.(bool)
	bb, bIsBool := b.(bool)
	if aIsBool || bIsBool {
		return aIsBool && bIsBool && ab == bb
	}
	// Strings only equal strings in ===
	as, aIsStr := a.(string)
	bs, bIsStr := b.(string)
	if aIsStr || bIsStr {
		return aIsStr && bIsStr && as == bs
	}
	// Exact numeric comparison (int/int64/uint64/float64/$rawgo_type:int64)
	if ai, okA := bladeTryExactInt64(a); okA {
		if bi, okB := bladeTryExactInt64(b); okB {
			return ai == bi
		}
	}
	if au, okA := bladeTryExactUint64(a); okA {
		if bu, okB := bladeTryExactUint64(b); okB {
			return au == bu
		}
	}
	if af, okA := bladeTryNumericOnlyFloat(a); okA {
		if bf, okB := bladeTryNumericOnlyFloat(b); okB {
			return af == bf
		}
	}
	return formatPortableString(a) == formatPortableString(b)
}

func formatPortableString(val any) string {
	if val == nil {
		return ""
	}
	if s, ok := FormatPortableValue(val); ok {
		return s
	}
	switch v := val.(type) {
	case string:
		return v
	case SafeHTML:
		return string(v)
	case template.HTML:
		return string(v)
	case template.HTMLAttr:
		return string(v)
	case *AttributesBag:
		if v == nil {
			return ""
		}
		return v.String()
	}
	return fmt.Sprint(val)
}

func bladeTryNumericOnlyFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func (env *bladeRenderEnv) evalCollectionExpr(n *BladeArrayMapExpr, scope *bladeScope) (any, error) {
	if len(n.Entries) == 0 {
		if n.IsBracket {
			return []any{}, nil
		}
		return map[string]any{}, nil
	}
	hasAssoc := !n.IsBracket
	for _, e := range n.Entries {
		if e.HasKey {
			hasAssoc = true
			break
		}
	}
	if !hasAssoc {
		out := make([]any, 0, len(n.Entries))
		for _, e := range n.Entries {
			v, err := env.evalASTNode(e.Value, scope)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}

	out := make(map[string]any, len(n.Entries))
	for _, e := range n.Entries {
		if !e.HasKey {
			v, err := env.evalASTNode(e.Value, scope)
			if err != nil {
				return nil, err
			}
			out[formatPortableString(v)] = true
			continue
		}
		var key string
		if e.RawKey != "" {
			key = e.RawKey
		} else {
			kv, err := env.evalASTNode(e.Key, scope)
			if err != nil {
				return nil, err
			}
			key = formatPortableString(kv)
		}
		val, err := env.evalASTNode(e.Value, scope)
		if err != nil {
			return nil, err
		}
		if key == "__proto__" || key == "constructor" || key == "prototype" {
			continue
		}
		out[key] = val
	}
	return out, nil
}

func (env *bladeRenderEnv) evalCallExpr(n *BladeCallExpr, scope *bladeScope) (any, error) {
	args := make([]any, 0, len(n.Args))
	for _, argNode := range n.Args {
		v, err := env.evalASTNode(argNode, scope)
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}

	// 1. Direct helper/builtin/macro call: fn(a, b)
	if id, ok := n.Callee.(*BladeIdentExpr); ok {
		// Special case: defined('varName') checks whether variable key exists in scope/root even if nil!
		if id.Name == "defined" && len(n.Args) >= 1 {
			if lit, isLit := n.Args[0].(*BladeLiteralExpr); isLit {
				if keyStr, isS := lit.Value.(string); isS {
					return scopeHasDefinedKey(scope, keyStr), nil
				}
			}
			if argID, isID := n.Args[0].(*BladeIdentExpr); isID {
				return scopeHasDefinedKey(scope, argID.Name), nil
			}
		}
		return env.evalBuiltinOrCustomFuncValues(id.Name, args, scope)
	}

	// 2. Method call: obj.method(a, b) / obj->method(a, b) / obj?->method(a, b)
	if mem, ok := n.Callee.(*BladeMemberExpr); ok {
		target, err := env.evalASTNode(mem.Object, scope)
		if err != nil {
			return nil, err
		}
		if target == nil {
			return nil, nil
		}
		return env.invokeMethodValues(target, mem.Property, args), nil
	}

	// 3. Callable value
	calleeVal, err := env.evalASTNode(n.Callee, scope)
	if err != nil {
		return nil, err
	}
	if calleeVal == nil {
		return nil, nil
	}
	return callReflectValue(calleeVal, args), nil
}

func (env *bladeRenderEnv) evalPipeExpr(n *BladePipeExpr, scope *bladeScope) (any, error) {
	val, err := env.evalASTNode(n.Value, scope)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(n.Args)+1)
	args = append(args, val)
	for _, argNode := range n.Args {
		av, err := env.evalASTNode(argNode, scope)
		if err != nil {
			return nil, err
		}
		args = append(args, av)
	}
	return env.evalBuiltinOrCustomFuncValues(n.Filter, args, scope)
}

func scopeHasDefinedKey(scope *bladeScope, rawKey string) bool {
	bare := strings.TrimPrefix(strings.TrimSpace(rawKey), "$")
	if bare == "" {
		return false
	}
	if _, ok := scope.get(bare); ok {
		return true
	}
	if rootVal, hasRoot := scope.get("__root__"); hasRoot && rootVal != nil {
		return mapOrStructHasKey(rootVal, bare)
	}
	return false
}

func mapOrStructHasKey(target any, key string) bool {
	if target == nil {
		return false
	}
	if mp, ok := target.(map[string]any); ok {
		if _, exists := mp[key]; exists {
			return true
		}
		for k := range mp {
			if strings.EqualFold(k, key) {
				return true
			}
		}
		return false
	}
	mp := toExportedMap(target)
	if mp == nil {
		return false
	}
	if _, exists := mp[key]; exists {
		return true
	}
	for k := range mp {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}
