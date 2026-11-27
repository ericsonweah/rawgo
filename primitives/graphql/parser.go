package graphql

import "fmt"

// Parse parses a GraphQL executable query document into a *Document AST.
func Parse(query string) (*Document, error) {
	lex := newLexer(query)
	var toks []token
	for {
		tok, err := lex.nextToken()
		if err != nil {
			return nil, err
		}
		toks = append(toks, tok)
		if tok.kind == tokEOF {
			break
		}
	}
	p := &parser{
		tokens: toks,
		pos:    0,
	}
	return p.parseDocument()
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.pos]
}

func (p *parser) next() token {
	tok := p.peek()
	if p.pos < len(p.tokens)-1 {
		p.pos++
	}
	return tok
}

func (p *parser) expect(k tokenKind) (token, error) {
	tok := p.peek()
	if tok.kind != k {
		return token{}, GraphQLError{
			Message:   fmt.Sprintf("unexpected token %q", tok.val),
			Locations: []Location{tok.loc},
		}
	}
	return p.next(), nil
}

func (p *parser) parseDocument() (*Document, error) {
	doc := &Document{
		Fragments: make(map[string]*FragmentDefinition),
	}
	if p.peek().kind == tokEOF {
		return nil, GraphQLError{Message: "empty GraphQL document", Locations: []Location{{Line: 1, Column: 1}}}
	}
	for p.peek().kind != tokEOF {
		tok := p.peek()
		if tok.kind == tokBraceL {
			op, err := p.parseAnonymousQuery()
			if err != nil {
				return nil, err
			}
			doc.Operations = append(doc.Operations, op)
			continue
		}
		if tok.kind == tokName {
			switch tok.val {
			case "query", "mutation", "subscription":
				op, err := p.parseOperationDefinition()
				if err != nil {
					return nil, err
				}
				doc.Operations = append(doc.Operations, op)
				continue
			case "fragment":
				frag, err := p.parseFragmentDefinition()
				if err != nil {
					return nil, err
				}
				if _, exists := doc.Fragments[frag.Name]; exists {
					return nil, GraphQLError{
						Message:   fmt.Sprintf("duplicate fragment definition %q", frag.Name),
						Locations: []Location{frag.Location},
					}
				}
				doc.Fragments[frag.Name] = frag
				continue
			}
		}
		return nil, GraphQLError{
			Message:   fmt.Sprintf("unexpected token %q at top level", tok.val),
			Locations: []Location{tok.loc},
		}
	}
	if err := validateFragmentCycles(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func (p *parser) parseAnonymousQuery() (*OperationDefinition, error) {
	loc := p.peek().loc
	sel, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	return &OperationDefinition{
		Operation:    OperationQuery,
		SelectionSet: sel,
		Location:     loc,
	}, nil
}

func (p *parser) parseOperationDefinition() (*OperationDefinition, error) {
	opTok := p.next()
	op := &OperationDefinition{
		Operation: OperationType(opTok.val),
		Location:  opTok.loc,
	}
	if p.peek().kind == tokName {
		op.Name = p.next().val
	}
	if p.peek().kind == tokParenL {
		vars, err := p.parseVariableDefinitions()
		if err != nil {
			return nil, err
		}
		op.VariableDefinitions = vars
	}
	if p.peek().kind == tokAt {
		dirs, err := p.parseDirectives()
		if err != nil {
			return nil, err
		}
		op.Directives = dirs
	}
	sel, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	op.SelectionSet = sel
	return op, nil
}

func (p *parser) parseVariableDefinitions() ([]*VariableDefinition, error) {
	if _, err := p.expect(tokParenL); err != nil {
		return nil, err
	}
	var out []*VariableDefinition
	for p.peek().kind != tokParenR && p.peek().kind != tokEOF {
		dollarTok, err := p.expect(tokDollar)
		if err != nil {
			return nil, err
		}
		nameTok, err := p.expect(tokName)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tokColon); err != nil {
			return nil, err
		}
		tRef, err := p.parseTypeRef()
		if err != nil {
			return nil, err
		}
		vDef := &VariableDefinition{
			Variable: nameTok.val,
			Type:     tRef,
			Location: dollarTok.loc,
		}
		if p.peek().kind == tokEquals {
			p.next()
			defVal, err := p.parseValue(true)
			if err != nil {
				return nil, err
			}
			vDef.DefaultValue = defVal
		}
		if p.peek().kind == tokAt {
			if _, err := p.parseDirectives(); err != nil {
				return nil, err
			}
		}
		out = append(out, vDef)
	}
	if _, err := p.expect(tokParenR); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *parser) parseTypeRef() (TypeRef, error) {
	var ref TypeRef
	if p.peek().kind == tokBracketL {
		p.next()
		inner, err := p.parseTypeRef()
		if err != nil {
			return TypeRef{}, err
		}
		if _, err := p.expect(tokBracketR); err != nil {
			return TypeRef{}, err
		}
		ref = TypeRef{Elem: &inner}
	} else {
		nameTok, err := p.expect(tokName)
		if err != nil {
			return TypeRef{}, err
		}
		ref = TypeRef{Named: nameTok.val}
	}
	if p.peek().kind == tokBang {
		p.next()
		ref.NonNull = true
	}
	return ref, nil
}

func (p *parser) parseDirectives() ([]*Directive, error) {
	var dirs []*Directive
	for p.peek().kind == tokAt {
		atTok := p.next()
		nameTok, err := p.expect(tokName)
		if err != nil {
			return nil, err
		}
		d := &Directive{
			Name:     nameTok.val,
			Location: atTok.loc,
		}
		if p.peek().kind == tokParenL {
			args, err := p.parseArguments(false)
			if err != nil {
				return nil, err
			}
			d.Arguments = args
		}
		dirs = append(dirs, d)
	}
	return dirs, nil
}

func (p *parser) parseArguments(isConst bool) (map[string]Value, error) {
	if _, err := p.expect(tokParenL); err != nil {
		return nil, err
	}
	args := make(map[string]Value)
	for p.peek().kind != tokParenR && p.peek().kind != tokEOF {
		nameTok, err := p.expect(tokName)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tokColon); err != nil {
			return nil, err
		}
		val, err := p.parseValue(isConst)
		if err != nil {
			return nil, err
		}
		args[nameTok.val] = val
	}
	if _, err := p.expect(tokParenR); err != nil {
		return nil, err
	}
	return args, nil
}

func (p *parser) parseValue(isConst bool) (Value, error) {
	tok := p.peek()
	switch tok.kind {
	case tokDollar:
		if isConst {
			return Value{}, GraphQLError{Message: "variables are not allowed in constant values", Locations: []Location{tok.loc}}
		}
		p.next()
		nameTok, err := p.expect(tokName)
		if err != nil {
			return Value{}, err
		}
		return Value{Kind: ValueVariable, Raw: nameTok.val, Location: tok.loc}, nil
	case tokInt:
		p.next()
		return Value{Kind: ValueInt, Raw: tok.val, Location: tok.loc}, nil
	case tokFloat:
		p.next()
		return Value{Kind: ValueFloat, Raw: tok.val, Location: tok.loc}, nil
	case tokString:
		p.next()
		return Value{Kind: ValueString, Raw: tok.val, Location: tok.loc}, nil
	case tokName:
		p.next()
		switch tok.val {
		case "true":
			return Value{Kind: ValueBoolean, Raw: "true", Bool: true, Location: tok.loc}, nil
		case "false":
			return Value{Kind: ValueBoolean, Raw: "false", Bool: false, Location: tok.loc}, nil
		case "null":
			return Value{Kind: ValueNull, Raw: "null", Location: tok.loc}, nil
		default:
			return Value{Kind: ValueEnum, Raw: tok.val, Location: tok.loc}, nil
		}
	case tokBracketL:
		p.next()
		var list []Value
		for p.peek().kind != tokBracketR && p.peek().kind != tokEOF {
			elem, err := p.parseValue(isConst)
			if err != nil {
				return Value{}, err
			}
			list = append(list, elem)
		}
		if _, err := p.expect(tokBracketR); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValueList, List: list, Location: tok.loc}, nil
	case tokBraceL:
		p.next()
		obj := make(map[string]Value)
		for p.peek().kind != tokBraceR && p.peek().kind != tokEOF {
			keyTok, err := p.expect(tokName)
			if err != nil {
				return Value{}, err
			}
			if _, err := p.expect(tokColon); err != nil {
				return Value{}, err
			}
			val, err := p.parseValue(isConst)
			if err != nil {
				return Value{}, err
			}
			obj[keyTok.val] = val
		}
		if _, err := p.expect(tokBraceR); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValueObject, Object: obj, Location: tok.loc}, nil
	default:
		return Value{}, GraphQLError{
			Message:   fmt.Sprintf("unexpected value token %q", tok.val),
			Locations: []Location{tok.loc},
		}
	}
}

func (p *parser) parseSelectionSet() ([]Selection, error) {
	openTok, err := p.expect(tokBraceL)
	if err != nil {
		return nil, err
	}
	var selections []Selection
	for p.peek().kind != tokBraceR && p.peek().kind != tokEOF {
		if p.peek().kind == tokSpread {
			sel, err := p.parseFragmentSelection()
			if err != nil {
				return nil, err
			}
			selections = append(selections, sel)
			continue
		}
		field, err := p.parseField()
		if err != nil {
			return nil, err
		}
		selections = append(selections, field)
	}
	if _, err := p.expect(tokBraceR); err != nil {
		return nil, err
	}
	if len(selections) == 0 {
		return nil, GraphQLError{
			Message:   "selection set cannot be empty",
			Locations: []Location{openTok.loc},
		}
	}
	return selections, nil
}

func (p *parser) parseField() (*Field, error) {
	firstTok, err := p.expect(tokName)
	if err != nil {
		return nil, err
	}
	alias := ""
	name := firstTok.val
	if p.peek().kind == tokColon {
		p.next()
		nameTok, err := p.expect(tokName)
		if err != nil {
			return nil, err
		}
		alias = firstTok.val
		name = nameTok.val
	}
	f := &Field{
		Alias:    alias,
		Name:     name,
		Location: firstTok.loc,
	}
	if p.peek().kind == tokParenL {
		args, err := p.parseArguments(false)
		if err != nil {
			return nil, err
		}
		f.Arguments = args
	}
	if p.peek().kind == tokAt {
		dirs, err := p.parseDirectives()
		if err != nil {
			return nil, err
		}
		f.Directives = dirs
	}
	if p.peek().kind == tokBraceL {
		sub, err := p.parseSelectionSet()
		if err != nil {
			return nil, err
		}
		f.SelectionSet = sub
	}
	return f, nil
}

func (p *parser) parseFragmentSelection() (Selection, error) {
	spreadTok, err := p.expect(tokSpread)
	if err != nil {
		return nil, err
	}
	// Check if inline fragment: `... on Type { ... }` or `... @dir { ... }` or `... { ... }`
	if (p.peek().kind == tokName && p.peek().val == "on") || p.peek().kind == tokAt || p.peek().kind == tokBraceL {
		inline := &InlineFragment{Location: spreadTok.loc}
		if p.peek().kind == tokName && p.peek().val == "on" {
			p.next()
			typeTok, err := p.expect(tokName)
			if err != nil {
				return nil, err
			}
			inline.TypeCondition = typeTok.val
		}
		if p.peek().kind == tokAt {
			dirs, err := p.parseDirectives()
			if err != nil {
				return nil, err
			}
			inline.Directives = dirs
		}
		sel, err := p.parseSelectionSet()
		if err != nil {
			return nil, err
		}
		inline.SelectionSet = sel
		return inline, nil
	}

	nameTok, err := p.expect(tokName)
	if err != nil {
		return nil, err
	}
	spread := &FragmentSpread{
		Name:     nameTok.val,
		Location: spreadTok.loc,
	}
	if p.peek().kind == tokAt {
		dirs, err := p.parseDirectives()
		if err != nil {
			return nil, err
		}
		spread.Directives = dirs
	}
	return spread, nil
}

func (p *parser) parseFragmentDefinition() (*FragmentDefinition, error) {
	fragTok := p.next() // "fragment"
	nameTok, err := p.expect(tokName)
	if err != nil {
		return nil, err
	}
	if nameTok.val == "on" {
		return nil, GraphQLError{Message: `fragment cannot be named "on"`, Locations: []Location{nameTok.loc}}
	}
	onTok, err := p.expect(tokName)
	if err != nil || onTok.val != "on" {
		return nil, GraphQLError{Message: `expected "on" in fragment definition`, Locations: []Location{p.peek().loc}}
	}
	typeTok, err := p.expect(tokName)
	if err != nil {
		return nil, err
	}
	frag := &FragmentDefinition{
		Name:          nameTok.val,
		TypeCondition: typeTok.val,
		Location:      fragTok.loc,
	}
	if p.peek().kind == tokAt {
		dirs, err := p.parseDirectives()
		if err != nil {
			return nil, err
		}
		frag.Directives = dirs
	}
	sel, err := p.parseSelectionSet()
	if err != nil {
		return nil, err
	}
	frag.SelectionSet = sel
	return frag, nil
}

func validateFragmentCycles(doc *Document) error {
	visited := make(map[string]int) // 0=unvisited, 1=visiting, 2=done
	var visit func(fragName string, loc Location) error
	visit = func(fragName string, loc Location) error {
		state := visited[fragName]
		if state == 1 {
			return GraphQLError{
				Message:   fmt.Sprintf("cannot spread fragment %q within itself", fragName),
				Locations: []Location{loc},
			}
		}
		if state == 2 {
			return nil
		}
		frag, ok := doc.Fragments[fragName]
		if !ok {
			return nil
		}
		visited[fragName] = 1
		if err := walkSelectionsForSpreads(frag.SelectionSet, visit); err != nil {
			return err
		}
		visited[fragName] = 2
		return nil
	}
	for name, frag := range doc.Fragments {
		if err := visit(name, frag.Location); err != nil {
			return err
		}
	}
	return nil
}

func walkSelectionsForSpreads(sels []Selection, fn func(name string, loc Location) error) error {
	for _, s := range sels {
		switch tv := s.(type) {
		case *FragmentSpread:
			if err := fn(tv.Name, tv.Location); err != nil {
				return err
			}
		case *InlineFragment:
			if err := walkSelectionsForSpreads(tv.SelectionSet, fn); err != nil {
				return err
			}
		case *Field:
			if err := walkSelectionsForSpreads(tv.SelectionSet, fn); err != nil {
				return err
			}
		}
	}
	return nil
}
