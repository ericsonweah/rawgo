package analyzer

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
)

// RuleID identifies a static analysis or security taint rule.
type RuleID string

const (
	RuleTaintSink            RuleID = "RULE_TAINT_SINK"
	RuleGoroutineLoopCapture RuleID = "RULE_GOROUTINE_LOOP_CAPTURE"
	RuleForbiddenImport      RuleID = "RULE_FORBIDDEN_IMPORT"
)

// Diagnostic reports a static analysis finding with exact file/line/column coordinates.
type Diagnostic struct {
	Rule     RuleID `json:"rule"`
	Severity string `json:"severity"` // "HIGH", "MEDIUM", "LOW"
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Message  string `json:"message"`
}

// AnalyzeOptions configures architectural import boundaries and custom taint sources/sinks.
type AnalyzeOptions struct {
	Filename         string   `json:"filename,omitempty"`
	ForbiddenImports []string `json:"forbidden_imports,omitempty"`
}

// AnalyzeReport summarizes all static analysis diagnostics for a Go source file.
type AnalyzeReport struct {
	Filename    string       `json:"filename"`
	Passed      bool         `json:"passed"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// AnalyzeGoSource parses Go source code and executes AST security taint dataflow analysis,
// goroutine loop-variable capture detection, and architectural import boundary checks.
func AnalyzeGoSource(src string, opts AnalyzeOptions) (AnalyzeReport, error) {
	fname := strings.TrimSpace(opts.Filename)
	if fname == "" {
		fname = "source.go"
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, fname, src, parser.ParseComments)
	if err != nil {
		return AnalyzeReport{}, err
	}

	var diags []Diagnostic

	// 1. Check forbidden architectural imports
	for _, imp := range file.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		for _, forbidden := range opts.ForbiddenImports {
			forbidden = strings.TrimSpace(forbidden)
			if forbidden != "" && (impPath == forbidden || strings.HasPrefix(impPath, forbidden+"/")) {
				pos := fset.Position(imp.Pos())
				diags = append(diags, Diagnostic{
					Rule:     RuleForbiddenImport,
					Severity: "HIGH",
					File:     fname,
					Line:     pos.Line,
					Column:   pos.Column,
					Message:  fmt.Sprintf("import %q violates architectural boundary rule (%q)", impPath, forbidden),
				})
			}
		}
	}

	// 2. Per-function intra-procedural dataflow taint analysis & concurrency hazard checks
	for _, decl := range file.Decls {
		fnDecl, ok := decl.(*ast.FuncDecl)
		if !ok || fnDecl.Body == nil {
			continue
		}
		taintedVars := make(map[string]string) // varName -> taint source description
		inspectBlock(fset, fname, fnDecl.Body.List, taintedVars, nil, &diags)
	}

	return AnalyzeReport{
		Filename:    fname,
		Passed:      len(diags) == 0,
		Diagnostics: diags,
	}, nil
}

func inspectBlock(fset *token.FileSet, fname string, stmts []ast.Stmt, tainted map[string]string, loopVars map[string]bool, diags *[]Diagnostic) {
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.AssignStmt:
			for i, rhs := range s.Rhs {
				if i >= len(s.Lhs) {
					break
				}
				ident, ok := s.Lhs[i].(*ast.Ident)
				if !ok {
					continue
				}
				if srcDesc, isTainted := exprTaintSource(rhs, tainted); isTainted {
					tainted[ident.Name] = srcDesc
				} else {
					delete(tainted, ident.Name)
				}
			}
			checkCallSinksInNode(fset, fname, s, tainted, diags)

		case *ast.ExprStmt:
			checkCallSinksInNode(fset, fname, s.X, tainted, diags)

		case *ast.IfStmt:
			if s.Init != nil {
				inspectBlock(fset, fname, []ast.Stmt{s.Init}, tainted, loopVars, diags)
			}
			if s.Body != nil {
				inspectBlock(fset, fname, s.Body.List, tainted, loopVars, diags)
			}
			if s.Else != nil {
				if elseBlk, ok := s.Else.(*ast.BlockStmt); ok {
					inspectBlock(fset, fname, elseBlk.List, tainted, loopVars, diags)
				}
			}

		case *ast.RangeStmt:
			nextLoopVars := cloneBoolMap(loopVars)
			if kIdent, ok := s.Key.(*ast.Ident); ok && kIdent.Name != "_" {
				nextLoopVars[kIdent.Name] = true
			}
			if vIdent, ok := s.Value.(*ast.Ident); ok && vIdent.Name != "_" {
				nextLoopVars[vIdent.Name] = true
			}
			if s.Body != nil {
				inspectBlock(fset, fname, s.Body.List, tainted, nextLoopVars, diags)
			}

		case *ast.ForStmt:
			nextLoopVars := cloneBoolMap(loopVars)
			if assign, ok := s.Init.(*ast.AssignStmt); ok {
				for _, lhs := range assign.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						nextLoopVars[id.Name] = true
					}
				}
			}
			if s.Body != nil {
				inspectBlock(fset, fname, s.Body.List, tainted, nextLoopVars, diags)
			}

		case *ast.GoStmt:
			checkGoroutineLoopCapture(fset, fname, s, loopVars, diags)
			checkCallSinksInNode(fset, fname, s.Call, tainted, diags)
		}
	}
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func exprTaintSource(expr ast.Expr, tainted map[string]string) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch e := expr.(type) {
	case *ast.Ident:
		if src, ok := tainted[e.Name]; ok {
			return src, true
		}
	case *ast.BinaryExpr:
		if srcL, ok := exprTaintSource(e.X, tainted); ok {
			return srcL, true
		}
		if srcR, ok := exprTaintSource(e.Y, tainted); ok {
			return srcR, true
		}
	case *ast.ParenExpr:
		return exprTaintSource(e.X, tainted)
	case *ast.CallExpr:
		callName := formatCallName(e.Fun)
		if isSanitizerCall(callName) {
			return "", false
		}
		if isUntrustedSourceCall(callName) {
			return callName, true
		}
		// String formatting / propagation functions propagate taint from arguments
		for _, arg := range e.Args {
			if src, ok := exprTaintSource(arg, tainted); ok {
				return src, true
			}
		}
	}
	return "", false
}

func isUntrustedSourceCall(callName string) bool {
	return strings.HasSuffix(callName, ".FormValue") ||
		strings.HasSuffix(callName, ".Get") ||
		strings.HasSuffix(callName, "os.Getenv")
}

func isSanitizerCall(callName string) bool {
	return strings.Contains(callName, "Sanitize") ||
		strings.Contains(callName, "EscapeString") ||
		strings.HasSuffix(callName, "strconv.Atoi") ||
		strings.HasSuffix(callName, "filepath.Clean")
}

func isSensitiveSinkCall(callName string) (string, bool) {
	switch {
	case strings.HasSuffix(callName, ".Query") || strings.HasSuffix(callName, ".Exec") || strings.HasSuffix(callName, ".QueryRow"):
		return "SQL execution sink (" + callName + ")", true
	case strings.HasSuffix(callName, "exec.Command") || strings.HasSuffix(callName, "exec.CommandContext"):
		return "OS command execution sink (" + callName + ")", true
	case strings.HasSuffix(callName, "os.ReadFile") || strings.HasSuffix(callName, "os.Open"):
		return "filesystem path sink (" + callName + ")", true
	}
	return "", false
}

func checkCallSinksInNode(fset *token.FileSet, fname string, node ast.Node, tainted map[string]string, diags *[]Diagnostic) {
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callName := formatCallName(call.Fun)
		sinkDesc, isSink := isSensitiveSinkCall(callName)
		if !isSink {
			return true
		}
		for _, arg := range call.Args {
			if srcDesc, isTainted := exprTaintSource(arg, tainted); isTainted {
				pos := fset.Position(call.Pos())
				*diags = append(*diags, Diagnostic{
					Rule:     RuleTaintSink,
					Severity: "HIGH",
					File:     fname,
					Line:     pos.Line,
					Column:   pos.Column,
					Message:  fmt.Sprintf("untrusted input from %s flows into %s without sanitization", srcDesc, sinkDesc),
				})
				break
			}
		}
		return true
	})
}

func checkGoroutineLoopCapture(fset *token.FileSet, fname string, goStmt *ast.GoStmt, loopVars map[string]bool, diags *[]Diagnostic) {
	if len(loopVars) == 0 {
		return
	}
	fnLit, ok := goStmt.Call.Fun.(*ast.FuncLit)
	if !ok {
		return
	}
	// Collect parameter names of the goroutine closure
	shadowed := make(map[string]bool)
	if fnLit.Type != nil && fnLit.Type.Params != nil {
		for _, field := range fnLit.Type.Params.List {
			for _, name := range field.Names {
				shadowed[name.Name] = true
			}
		}
	}
	reported := make(map[string]bool)
	ast.Inspect(fnLit.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if loopVars[id.Name] && !shadowed[id.Name] && !reported[id.Name] {
			reported[id.Name] = true
			pos := fset.Position(id.Pos())
			*diags = append(*diags, Diagnostic{
				Rule:     RuleGoroutineLoopCapture,
				Severity: "MEDIUM",
				File:     fname,
				Line:     pos.Line,
				Column:   pos.Column,
				Message:  fmt.Sprintf("goroutine closure captures loop variable %q directly instead of passing as parameter", id.Name),
			})
		}
		return true
	})
}

func formatCallName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return formatCallName(e.X) + "." + e.Sel.Name
	case *ast.CallExpr:
		return formatCallName(e.Fun)
	}
	return ""
}

// ============================================================================
// 2. Automated AST Refactoring & Go Source Formatter
// ============================================================================

// SelectorRewriteRule specifies replacing `FromPkg.FromSel(...)` with `ToPkg.ToSel(...)`.
type SelectorRewriteRule struct {
	FromPkg string `json:"from_pkg"`
	FromSel string `json:"from_sel"`
	ToPkg   string `json:"to_pkg"`
	ToSel   string `json:"to_sel"`
}

// RefactorResult contains the gofmt-formatted refactored Go source and replacement count.
type RefactorResult struct {
	FormattedSource string `json:"formatted_source"`
	Replacements    int    `json:"replacements"`
}

// RefactorGoSource applies SelectorRewriteRules across the parsed Go AST and formats the resulting code via `go/format`.
func RefactorGoSource(src string, rules []SelectorRewriteRule) (RefactorResult, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "refactor.go", src, parser.ParseComments)
	if err != nil {
		return RefactorResult{}, err
	}

	replacements := 0
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		for _, r := range rules {
			if pkgIdent.Name == r.FromPkg && sel.Sel.Name == r.FromSel {
				pkgIdent.Name = r.ToPkg
				sel.Sel.Name = r.ToSel
				replacements++
				break
			}
		}
		return true
	})

	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return RefactorResult{}, err
	}
	return RefactorResult{
		FormattedSource: buf.String(),
		Replacements:    replacements,
	}, nil
}
