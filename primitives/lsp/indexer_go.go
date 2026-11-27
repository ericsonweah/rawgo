package lsp

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type goStructDecl struct {
	name           string
	uri            DocumentURI
	rng            Range
	selectionRange Range
	embedsLiveBase bool
}

type goMethodInfo struct {
	recvType       string
	name           string
	uri            DocumentURI
	rng            Range
	selectionRange Range
	returnLiteral  string
	switchActions  []LiveActionSymbol
}

type goFileExtract struct {
	uri        DocumentURI
	dir        string
	pkgName    string
	routes     []RouteSymbol
	operations []OperationSymbol
	structs    map[string]goStructDecl
	methods    map[string][]goMethodInfo
	regAliases map[string][]string // structName -> registered component names
}

func tokenRange(fset *token.FileSet, src string, startPos, endPos token.Pos) Range {
	startOff := 0
	endOff := 0
	if startPos.IsValid() {
		startOff = fset.Position(startPos).Offset
	}
	if endPos.IsValid() {
		endOff = fset.Position(endPos).Offset
	}
	if endOff < startOff {
		endOff = startOff
	}
	return ByteOffsetsToRange(src, startOff, endOff)
}

func parseGoFileSymbols(uri DocumentURI, fsPath, src string) *goFileExtract {
	fset := token.NewFileSet()
	fileAST, _ := parser.ParseFile(fset, fsPath, src, parser.ParseComments|parser.AllErrors)
	if fileAST == nil {
		return nil
	}

	dir := filepath.Dir(fsPath)
	pkgName := ""
	if fileAST.Name != nil {
		pkgName = fileAST.Name.Name
	}

	ext := &goFileExtract{
		uri:        uri,
		dir:        dir,
		pkgName:    pkgName,
		structs:    make(map[string]goStructDecl),
		methods:    make(map[string][]goMethodInfo),
		regAliases: make(map[string][]string),
	}

	// Pass 1: Collect struct declarations and receiver methods.
	for _, decl := range fileAST.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				embedsBase := false
				if st.Fields != nil {
					for _, fld := range st.Fields.List {
						if len(fld.Names) == 0 {
							typeName := exprName(fld.Type)
							if typeName == "ComponentBase" || strings.HasSuffix(typeName, ".ComponentBase") {
								embedsBase = true
							}
						}
					}
				}
				ext.structs[ts.Name.Name] = goStructDecl{
					name:           ts.Name.Name,
					uri:            uri,
					rng:            tokenRange(fset, src, ts.Pos(), ts.End()),
					selectionRange: tokenRange(fset, src, ts.Name.Pos(), ts.Name.End()),
					embedsLiveBase: embedsBase,
				}
			}

		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) == 0 || d.Name == nil {
				continue
			}
			recvName := receiverBaseTypeName(d.Recv.List[0].Type)
			if recvName == "" {
				continue
			}
			mi := goMethodInfo{
				recvType:       recvName,
				name:           d.Name.Name,
				uri:            uri,
				rng:            tokenRange(fset, src, d.Pos(), d.End()),
				selectionRange: tokenRange(fset, src, d.Name.Pos(), d.Name.End()),
			}
			if d.Name.Name == "Name" && d.Body != nil {
				mi.returnLiteral = extractSingleReturnString(d.Body)
			}
			if d.Name.Name == "Action" && d.Body != nil {
				mi.switchActions = extractSwitchCaseActions(fset, src, uri, recvName, d.Body)
			}
			ext.methods[recvName] = append(ext.methods[recvName], mi)
		}
	}

	// Pass 2: Collect HTTP routes, group prefixes, RegisterOperation calls, and Live component registrations.
	visitedCalls := make(map[*ast.CallExpr]bool)
	groupPrefixes := make(map[string]string)

	var walkNode func(n ast.Node, scopePrefixes map[string]string)
	walkNode = func(n ast.Node, scopePrefixes map[string]string) {
		if n == nil {
			return
		}
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			// Capture `api := r.Group("/api")`
			if len(stmt.Lhs) == 1 && len(stmt.Rhs) == 1 {
				if lhsIdent, ok := stmt.Lhs[0].(*ast.Ident); ok {
					if call, ok := stmt.Rhs[0].(*ast.CallExpr); ok {
						if grpPrefix, okG := extractGroupPrefix(call, scopePrefixes); okG {
							scopePrefixes[lhsIdent.Name] = grpPrefix
						}
					}
				}
			}
		case *ast.CallExpr:
			// Check callback group: `r.Group("/orders", func(g *Router) { ... })`
			if grpPrefix, cbLit, okG := extractGroupCallback(stmt, scopePrefixes); okG {
				visitedCalls[stmt] = true
				childPrefixes := copyStringMap(scopePrefixes)
				if cbLit.Type != nil && cbLit.Type.Params != nil && len(cbLit.Type.Params.List) > 0 {
					if len(cbLit.Type.Params.List[0].Names) > 0 {
						paramName := cbLit.Type.Params.List[0].Names[0].Name
						childPrefixes[paramName] = grpPrefix
					}
				}
				walkNode(cbLit.Body, childPrefixes)
				return
			}

			if !visitedCalls[stmt] {
				if rt, chainCalls, okR := extractRouteFromCallChain(fset, src, uri, stmt, scopePrefixes); okR {
					for _, c := range chainCalls {
						visitedCalls[c] = true
					}
					ext.routes = append(ext.routes, rt)
				} else if op, okO := extractOperationCall(fset, src, uri, stmt); okO {
					visitedCalls[stmt] = true
					ext.operations = append(ext.operations, op)
				} else if compAlias, structName, okL := extractLiveRegistrationCall(stmt); okL {
					ext.regAliases[structName] = append(ext.regAliases[structName], compAlias)
				}
			}
		}

		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			switch child.(type) {
			case *ast.AssignStmt, *ast.CallExpr:
				walkNode(child, scopePrefixes)
				return false
			}
			return true
		})
	}

	walkNode(fileAST, groupPrefixes)
	return ext
}

func copyStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func extractGroupPrefix(call *ast.CallExpr, scopePrefixes map[string]string) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "Group" && sel.Sel.Name != "Prefix" && sel.Sel.Name != "Route") {
		return "", false
	}
	if len(call.Args) == 0 {
		return "", false
	}
	sub, ok := stringLiteralValue(call.Args[0])
	if !ok {
		return "", false
	}
	parentPrefix := ""
	if recvIdent, ok := sel.X.(*ast.Ident); ok {
		parentPrefix = scopePrefixes[recvIdent.Name]
	}
	return joinURLPaths(parentPrefix, sub), true
}

func extractGroupCallback(call *ast.CallExpr, scopePrefixes map[string]string) (string, *ast.FuncLit, bool) {
	prefix, ok := extractGroupPrefix(call, scopePrefixes)
	if !ok || len(call.Args) < 2 {
		return "", nil, false
	}
	fnLit, ok := call.Args[len(call.Args)-1].(*ast.FuncLit)
	if !ok || fnLit.Body == nil {
		return "", nil, false
	}
	return prefix, fnLit, true
}

func extractRouteFromCallChain(
	fset *token.FileSet,
	src string,
	uri DocumentURI,
	outerCall *ast.CallExpr,
	scopePrefixes map[string]string,
) (RouteSymbol, []*ast.CallExpr, bool) {
	var chain []*ast.CallExpr
	var routeName string
	var nameLit *ast.BasicLit

	cur := outerCall
	for cur != nil {
		chain = append(chain, cur)
		sel, ok := cur.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		methodName := sel.Sel.Name
		if (methodName == "Named" || methodName == "Name" || methodName == "As") && len(cur.Args) >= 1 {
			if val, lit, okS := stringLiteralNode(cur.Args[0]); okS && routeName == "" {
				routeName = val
				nameLit = lit
			}
			if inner, okInner := sel.X.(*ast.CallExpr); okInner {
				cur = inner
				continue
			}
		}
		// Unwrap fluent modifiers (.Where, .Middleware, .WithMiddleware, .Defaults, etc.)
		if isFluentRouteModifier(methodName) {
			if inner, okInner := sel.X.(*ast.CallExpr); okInner {
				cur = inner
				continue
			}
		}
		break
	}

	rootCall := chain[len(chain)-1]
	method, rawPath, handlerName, pathLit, rootName, rootNameLit, recvIdent, ok := parseRootRouteCall(rootCall)
	if !ok {
		return RouteSymbol{}, nil, false
	}
	if routeName == "" && rootName != "" {
		routeName = rootName
		nameLit = rootNameLit
	}

	prefix := ""
	if recvIdent != "" {
		prefix = scopePrefixes[recvIdent]
	}
	fullPath := joinURLPaths(prefix, rawPath)

	fullRng := tokenRange(fset, src, outerCall.Pos(), outerCall.End())
	selRng := fullRng
	if nameLit != nil {
		selRng = tokenRange(fset, src, nameLit.Pos(), nameLit.End())
	} else if pathLit != nil {
		selRng = tokenRange(fset, src, pathLit.Pos(), pathLit.End())
	}

	return RouteSymbol{
		Name:           routeName,
		Method:         method,
		Path:           fullPath,
		Handler:        handlerName,
		URI:            uri,
		Range:          fullRng,
		SelectionRange: selRng,
		Line:           selRng.Start.Line + 1,
		Column:         selRng.Start.Character + 1,
	}, chain, true
}

func isFluentRouteModifier(name string) bool {
	switch name {
	case "Where", "WhereInt", "WhereUUID", "WhereIn", "WhereRegex", "WhereFunc",
		"Middleware", "WithMiddleware", "Use", "Defaults", "Domain", "Version", "Meta":
		return true
	}
	return false
}

func parseRootRouteCall(call *ast.CallExpr) (
	method, path, handler string,
	pathLit *ast.BasicLit,
	explicitName string,
	nameLit *ast.BasicLit,
	recvIdent string,
	ok bool,
) {
	funcName := ""
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		funcName = fn.Sel.Name
		if id, okID := fn.X.(*ast.Ident); okID {
			recvIdent = id.Name
		}
	case *ast.Ident:
		funcName = fn.Name
	default:
		return "", "", "", nil, "", nil, "", false
	}

	// Case 1: HTTP verb helpers (.Get, .GetErr, .Post, .PostErr, .Put, .Patch, .Delete, .Any, etc.)
	if verb, okV := httpVerbFromMethodName(funcName); okV {
		if len(call.Args) < 1 {
			return "", "", "", nil, "", nil, "", false
		}
		pVal, pLit, okP := stringLiteralNode(call.Args[0])
		if !okP {
			return "", "", "", nil, "", nil, "", false
		}
		hName := ""
		if len(call.Args) >= 2 {
			hName = exprName(call.Args[1])
		}
		return verb, normalizeRoutePath(pVal), hName, pLit, "", nil, recvIdent, true
	}

	// Case 2: Match([]string{"GET", "POST"}, "/path", handler)
	if funcName == "Match" && len(call.Args) >= 2 {
		pVal, pLit, okP := stringLiteralNode(call.Args[1])
		if okP {
			hName := ""
			if len(call.Args) >= 3 {
				hName = exprName(call.Args[2])
			}
			return "MATCH", normalizeRoutePath(pVal), hName, pLit, "", nil, recvIdent, true
		}
	}

	// Case 3: Go 1.22+ Handle / HandleFunc ("GET /users/{id}" or "/users")
	if (funcName == "Handle" || funcName == "HandleFunc") && len(call.Args) >= 2 {
		patVal, pLit, okP := stringLiteralNode(call.Args[0])
		if !okP {
			return "", "", "", nil, "", nil, "", false
		}
		m, p := splitMethodAndPattern(patVal)
		if !strings.HasPrefix(p, "/") {
			return "", "", "", nil, "", nil, "", false
		}
		hName := exprName(call.Args[1])
		return m, p, hName, pLit, "", nil, recvIdent, true
	}

	// Case 4: RegisterRoute(...)
	if funcName == "RegisterRoute" && len(call.Args) >= 1 {
		// Struct literal form: RegisterRoute(Route{Name: "...", Method: "GET", Path: "/..."})
		if comp, okC := unwrapCompositeLit(call.Args[0]); okC {
			var sMethod, sPath, sName, sHandler string
			var sPathLit, sNameLit *ast.BasicLit
			for _, elt := range comp.Elts {
				kv, okKV := elt.(*ast.KeyValueExpr)
				if !okKV {
					continue
				}
				field := exprName(kv.Key)
				switch field {
				case "Method":
					if v, _, okS := stringLiteralNode(kv.Value); okS {
						sMethod = strings.ToUpper(strings.TrimSpace(v))
					}
				case "Path", "Pattern", "URI":
					if v, l, okS := stringLiteralNode(kv.Value); okS {
						sPath = v
						sPathLit = l
					}
				case "Name":
					if v, l, okS := stringLiteralNode(kv.Value); okS {
						sName = v
						sNameLit = l
					}
				case "Handler", "Action":
					sHandler = exprName(kv.Value)
				}
			}
			if sPath != "" {
				if sMethod == "" {
					sMethod, sPath = splitMethodAndPattern(sPath)
				}
				return sMethod, normalizeRoutePath(sPath), sHandler, sPathLit, sName, sNameLit, recvIdent, true
			}
		}

		// Positional string forms:
		//   RegisterRoute("GET", "/users/{id}", "users.show", handler)
		//   RegisterRoute("GET", "/users/{id}", handler)
		//   RegisterRoute("users.show", "GET /users/{id}", handler)
		if len(call.Args) >= 2 {
			arg0, arg0Lit, ok0 := stringLiteralNode(call.Args[0])
			arg1, arg1Lit, ok1 := stringLiteralNode(call.Args[1])
			if ok0 && ok1 {
				upper0 := strings.ToUpper(strings.TrimSpace(arg0))
				if isHTTPMethodToken(upper0) {
					rName := ""
					var rNameLit *ast.BasicLit
					hIdx := 2
					if len(call.Args) >= 3 {
						if s2, l2, ok2 := stringLiteralNode(call.Args[2]); ok2 {
							rName = s2
							rNameLit = l2
							hIdx = 3
						}
					}
					hName := ""
					if len(call.Args) > hIdx {
						hName = exprName(call.Args[hIdx])
					}
					return upper0, normalizeRoutePath(arg1), hName, arg1Lit, rName, rNameLit, recvIdent, true
				}
				// arg0 is route name, arg1 is "GET /path" or "/path"
				m, p := splitMethodAndPattern(arg1)
				hName := ""
				if len(call.Args) >= 3 {
					hName = exprName(call.Args[2])
				}
				return m, normalizeRoutePath(p), hName, arg1Lit, arg0, arg0Lit, recvIdent, true
			}
		}
	}

	return "", "", "", nil, "", nil, "", false
}

func unwrapCompositeLit(expr ast.Expr) (*ast.CompositeLit, bool) {
	switch e := expr.(type) {
	case *ast.CompositeLit:
		return e, true
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			if cl, ok := e.X.(*ast.CompositeLit); ok {
				return cl, true
			}
		}
	}
	return nil, false
}

func httpVerbFromMethodName(name string) (string, bool) {
	switch name {
	case "Get", "GetErr", "GET":
		return "GET", true
	case "Post", "PostErr", "POST":
		return "POST", true
	case "Put", "PutErr", "PUT":
		return "PUT", true
	case "Patch", "PatchErr", "PATCH":
		return "PATCH", true
	case "Delete", "DeleteErr", "DELETE":
		return "DELETE", true
	case "Options", "OptionsErr", "OPTIONS":
		return "OPTIONS", true
	case "Head", "HeadErr", "HEAD":
		return "HEAD", true
	case "Any", "ANY":
		return "ANY", true
	}
	return "", false
}

func isHTTPMethodToken(s string) bool {
	switch s {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "ANY", "CONNECT", "TRACE":
		return true
	}
	return false
}

func splitMethodAndPattern(pattern string) (string, string) {
	trimmed := strings.TrimSpace(pattern)
	if space := strings.IndexAny(trimmed, " \t"); space > 0 {
		maybeMethod := strings.ToUpper(strings.TrimSpace(trimmed[:space]))
		rest := strings.TrimSpace(trimmed[space+1:])
		if isHTTPMethodToken(maybeMethod) && strings.HasPrefix(rest, "/") {
			return maybeMethod, rest
		}
	}
	return "ANY", trimmed
}

func normalizeRoutePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return "/"
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "/" + trimmed
	}
	return trimmed
}

func joinURLPaths(prefix, sub string) string {
	p := strings.TrimSpace(prefix)
	s := strings.TrimSpace(sub)
	if p == "" || p == "/" {
		return normalizeRoutePath(s)
	}
	p = "/" + strings.Trim(p, "/")
	if s == "" || s == "/" {
		return p
	}
	return p + "/" + strings.TrimPrefix(s, "/")
}

func extractOperationCall(fset *token.FileSet, src string, uri DocumentURI, call *ast.CallExpr) (OperationSymbol, bool) {
	fnName := ""
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		fnName = fn.Sel.Name
	case *ast.Ident:
		fnName = fn.Name
	}
	if fnName != "RegisterOperation" || len(call.Args) < 1 {
		return OperationSymbol{}, false
	}
	opName, lit, ok := stringLiteralNode(call.Args[0])
	if !ok || strings.TrimSpace(opName) == "" {
		return OperationSymbol{}, false
	}
	fullRng := tokenRange(fset, src, call.Pos(), call.End())
	selRng := tokenRange(fset, src, lit.Pos(), lit.End())
	return OperationSymbol{
		Name:           opName,
		URI:            uri,
		Range:          fullRng,
		SelectionRange: selRng,
		Line:           selRng.Start.Line + 1,
		Column:         selRng.Start.Character + 1,
	}, true
}

func extractLiveRegistrationCall(call *ast.CallExpr) (compAlias, structName string, ok bool) {
	fnName := ""
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		fnName = fn.Sel.Name
	case *ast.Ident:
		fnName = fn.Name
	}
	switch fnName {
	case "RegisterComponent", "RegisterLive", "RegisterLiveComponent", "Register":
	default:
		return "", "", false
	}
	if len(call.Args) < 2 {
		return "", "", false
	}
	alias, ok := stringLiteralValue(call.Args[0])
	if !ok || strings.TrimSpace(alias) == "" {
		return "", "", false
	}
	// Inspect second arg (`func() Component { return &OrderCounter{} }` or `&OrderCounter{}`)
	var foundStruct string
	ast.Inspect(call.Args[1], func(n ast.Node) bool {
		if cl, okCL := n.(*ast.CompositeLit); okCL {
			tName := exprName(cl.Type)
			if dot := strings.LastIndexByte(tName, '.'); dot >= 0 {
				tName = tName[dot+1:]
			}
			if tName != "" {
				foundStruct = tName
				return false
			}
		}
		return true
	})
	if foundStruct == "" {
		return "", "", false
	}
	return alias, foundStruct, true
}

func extractSingleReturnString(body *ast.BlockStmt) string {
	for _, stmt := range body.List {
		ret, ok := stmt.(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		if s, okS := stringLiteralValue(ret.Results[0]); okS {
			return s
		}
	}
	return ""
}

func extractSwitchCaseActions(
	fset *token.FileSet,
	src string,
	uri DocumentURI,
	structName string,
	body *ast.BlockStmt,
) []LiveActionSymbol {
	var actions []LiveActionSymbol
	seen := make(map[string]bool)

	ast.Inspect(body, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok || sw.Body == nil {
			return true
		}
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok || len(cc.List) == 0 {
				continue
			}
			caseEnd := cc.Colon + 1
			caseRng := tokenRange(fset, src, cc.Pos(), caseEnd)
			for _, expr := range cc.List {
				actName, lit, okS := stringLiteralNode(expr)
				if !okS || strings.TrimSpace(actName) == "" || seen[actName] {
					continue
				}
				seen[actName] = true
				selRng := tokenRange(fset, src, lit.Pos(), lit.End())
				actions = append(actions, LiveActionSymbol{
					Name:           actName,
					StructName:     structName,
					URI:            uri,
					Range:          caseRng,
					SelectionRange: selRng,
					Line:           selRng.Start.Line + 1,
					Column:         selRng.Start.Character + 1,
				})
			}
		}
		return true
	})
	return actions
}

func resolvePackageLiveComponents(files []*goFileExtract) []LiveComponentSymbol {
	structs := make(map[string]goStructDecl)
	methods := make(map[string][]goMethodInfo)
	regAliases := make(map[string][]string)

	for _, f := range files {
		for name, st := range f.structs {
			if _, exists := structs[name]; !exists {
				structs[name] = st
			}
		}
		for recv, ms := range f.methods {
			methods[recv] = append(methods[recv], ms...)
		}
		for stName, aliases := range f.regAliases {
			regAliases[stName] = append(regAliases[stName], aliases...)
		}
	}

	structNames := make([]string, 0, len(structs))
	for name := range structs {
		structNames = append(structNames, name)
	}
	sort.Strings(structNames)

	var out []LiveComponentSymbol
	for _, stName := range structNames {
		st := structs[stName]
		ms := methods[stName]

		var hasMount, hasAction, hasRender bool
		var explicitName string
		var actions []LiveActionSymbol
		seenActions := make(map[string]bool)

		for _, m := range ms {
			switch m.name {
			case "Mount":
				hasMount = true
			case "Action":
				hasAction = true
				for _, act := range m.switchActions {
					if !seenActions[act.Name] {
						seenActions[act.Name] = true
						actions = append(actions, act)
					}
				}
			case "Render":
				hasRender = true
			case "Name":
				if m.returnLiteral != "" && explicitName == "" {
					explicitName = m.returnLiteral
				}
			}
		}

		isLive := (hasMount && hasRender) ||
			(hasAction && hasRender) ||
			(hasMount && hasAction) ||
			(st.embedsLiveBase && (hasMount || hasAction || hasRender || explicitName != "")) ||
			(explicitName != "" && (hasMount || hasAction || hasRender)) ||
			(len(regAliases[stName]) > 0 && (hasMount || hasAction || hasRender))
		if !isLive {
			continue
		}

		canonical := explicitName
		if canonical == "" && len(regAliases[stName]) > 0 {
			canonical = regAliases[stName][0]
		}
		if canonical == "" {
			trimmed := strings.TrimSuffix(stName, "Component")
			if trimmed == "" {
				trimmed = stName
			}
			canonical = toKebabCase(trimmed)
		}

		for i := range actions {
			actions[i].Component = canonical
		}

		aliases := buildComponentAliases(canonical, explicitName, stName, regAliases[stName])
		out = append(out, LiveComponentSymbol{
			Name:           canonical,
			StructName:     stName,
			Aliases:        aliases,
			HasMount:       hasMount,
			HasAction:      hasAction,
			HasRender:      hasRender,
			Actions:        actions,
			URI:            st.uri,
			Range:          st.rng,
			SelectionRange: st.selectionRange,
			Line:           st.selectionRange.Start.Line + 1,
			Column:         st.selectionRange.Start.Character + 1,
		})
	}
	return out
}

func buildComponentAliases(canonical, explicitName, structName string, registered []string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(canonical)
	add(explicitName)
	for _, r := range registered {
		add(r)
	}
	add(structName)
	add(toKebabCase(structName))
	trimmed := strings.TrimSuffix(structName, "Component")
	if trimmed != "" && trimmed != structName {
		add(trimmed)
		add(toKebabCase(trimmed))
	}
	return out
}

func toKebabCase(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('-')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func receiverBaseTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverBaseTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverBaseTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverBaseTypeName(t.X)
	}
	return ""
}

func stringLiteralNode(expr ast.Expr) (string, *ast.BasicLit, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", nil, false
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", nil, false
	}
	return val, lit, true
}

func stringLiteralValue(expr ast.Expr) (string, bool) {
	s, _, ok := stringLiteralNode(expr)
	return s, ok
}

func exprName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		left := exprName(e.X)
		if left == "" {
			return e.Sel.Name
		}
		return left + "." + e.Sel.Name
	case *ast.StarExpr:
		return exprName(e.X)
	case *ast.FuncLit:
		return "func(...)"
	case *ast.CallExpr:
		return exprName(e.Fun) + "(...)"
	}
	return ""
}

func goDocumentSymbols(doc Document, idx *WorkspaceIndex) []DocumentSymbol {
	fsPath, err := URIToPath(doc.URI)
	if err != nil {
		fsPath = "buffer.go"
	}
	ext := parseGoFileSymbols(doc.URI, fsPath, doc.Text)
	if ext == nil {
		return nil
	}

	var syms []DocumentSymbol
	for _, rt := range ext.routes {
		name := rt.Method + " " + rt.Path
		detail := rt.Name
		if rt.Name != "" {
			name = rt.Name
			detail = fmt.Sprintf("%s %s", rt.Method, rt.Path)
		}
		syms = append(syms, DocumentSymbol{
			Name:           name,
			Detail:         detail,
			Kind:           SymbolKindFunction,
			Range:          rt.Range,
			SelectionRange: rt.SelectionRange,
		})
	}

	// Include Live components declared in this file
	var comps []LiveComponentSymbol
	if idx != nil {
		for _, c := range idx.LiveComponents() {
			if c.URI == doc.URI {
				comps = append(comps, c)
			}
		}
	}
	if len(comps) == 0 {
		comps = resolvePackageLiveComponents([]*goFileExtract{ext})
	}
	for _, comp := range comps {
		var children []DocumentSymbol
		for _, act := range comp.Actions {
			if act.URI == doc.URI {
				children = append(children, DocumentSymbol{
					Name:           act.Name,
					Detail:         "live action",
					Kind:           SymbolKindEvent,
					Range:          act.Range,
					SelectionRange: act.SelectionRange,
				})
			}
		}
		syms = append(syms, DocumentSymbol{
			Name:           comp.StructName,
			Detail:         fmt.Sprintf("live component (%s)", comp.Name),
			Kind:           SymbolKindStruct,
			Range:          comp.Range,
			SelectionRange: comp.SelectionRange,
			Children:       children,
		})
	}

	for _, op := range ext.operations {
		syms = append(syms, DocumentSymbol{
			Name:           op.Name,
			Detail:         "operation",
			Kind:           SymbolKindMethod,
			Range:          op.Range,
			SelectionRange: op.SelectionRange,
		})
	}
	return syms
}
