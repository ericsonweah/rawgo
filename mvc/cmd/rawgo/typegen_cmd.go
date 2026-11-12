package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// TypegenRouteSpec describes a statically discovered named route.
type TypegenRouteSpec struct {
	Name    string   `json:"name"`
	Method  string   `json:"method"`
	Pattern string   `json:"pattern"`
	Params  []string `json:"params,omitempty"`
	File    string   `json:"file"`
	Line    int      `json:"line"`
}

// TypegenOperationSpec describes a statically discovered RegisterOperation call.
type TypegenOperationSpec struct {
	Name string `json:"name"`
	File string `json:"file"`
	Line int    `json:"line"`
}

// TypegenFieldSpec describes a Go struct field annotated with json/validate tags.
type TypegenFieldSpec struct {
	GoName   string `json:"go_name"`
	JSONName string `json:"json_name"`
	GoType   string `json:"go_type"`
	JSType   string `json:"js_type"`
	Validate string `json:"validate,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// TypegenSchemaSpec describes an exported Go struct model/payload schema.
type TypegenSchemaSpec struct {
	Name   string             `json:"name"`
	Fields []TypegenFieldSpec `json:"fields"`
	File   string             `json:"file"`
	Line   int                `json:"line"`
}

// TypegenViewSpec describes a server-rendered HTML/Blade template and its referenced props/routes.
type TypegenViewSpec struct {
	Name           string   `json:"name"`
	RelPath        string   `json:"rel_path"`
	Fields         []string `json:"fields,omitempty"`
	RouteRefs      []string `json:"route_refs,omitempty"`
	LiveComponents []string `json:"live_components,omitempty"`
}

// TypegenDiagnostic reports static cross-reference warnings/errors (such as unknown route() calls in templates).
type TypegenDiagnostic struct {
	Code    string `json:"code"`
	File    string `json:"file"`
	Message string `json:"message"`
}

// TypegenResult summarizes all discovered contracts and generated code artifacts.
type TypegenResult struct {
	PackageName string                 `json:"package_name"`
	Routes      []TypegenRouteSpec     `json:"routes"`
	Operations  []TypegenOperationSpec `json:"operations"`
	Schemas     []TypegenSchemaSpec    `json:"schemas"`
	Views       []TypegenViewSpec      `json:"views"`
	Diagnostics []TypegenDiagnostic    `json:"diagnostics,omitempty"`
	GoCode      string                 `json:"-"`
	JSCode      string                 `json:"-"`
}

var (
	reTemplateDotField = regexp.MustCompile(`\{\{\s*(?:-[ \t]*)?\.([A-Z][A-Za-z0-9_]*)`)
	reTemplateRouteRef = regexp.MustCompile(`\broute\s*\(?\s*"([^"]+)"`)
	reTemplateLiveRef  = regexp.MustCompile(`@live\s*\(\s*"([^"]+)"`)
)

func cmdTypegen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("typegen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "Application workspace directory to analyze")
	pkgName := fs.String("pkg", "generated", "Package name for generated Go helpers")
	outGo := fs.String("out-go", "", "Optional output path for generated typed Go helpers")
	outJS := fs.String("out-js", "", "Optional output path for generated Vanilla JS ESM + JSDoc @typedef contract")
	strict := fs.Bool("strict", false, "Fail if templates reference unknown named routes")
	asJSON := fs.Bool("json", false, "Emit analysis manifest as JSON")
	selfTest := fs.Bool("self-test", false, "Run end-to-end AOT typegen + gofmt + JS check self-test")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runTypegenSelfTest(stdout, stderr, *asJSON)
	}

	res, err := AnalyzeAndGenerateTypes(*dir, *pkgName)
	if err != nil {
		fmt.Fprintf(stderr, "typegen FAILED: %v\n", err)
		return 1
	}

	if *strict && len(res.Diagnostics) > 0 {
		for _, d := range res.Diagnostics {
			fmt.Fprintf(stderr, "typegen diagnostic [%s] %s: %s\n", d.Code, d.File, d.Message)
		}
		return 1
	}

	if *outGo != "" {
		if err := os.MkdirAll(filepath.Dir(*outGo), 0o755); err != nil {
			fmt.Fprintf(stderr, "typegen FAILED mkdir %s: %v\n", *outGo, err)
			return 1
		}
		if err := os.WriteFile(*outGo, []byte(res.GoCode), 0o644); err != nil {
			fmt.Fprintf(stderr, "typegen FAILED write %s: %v\n", *outGo, err)
			return 1
		}
	}
	if *outJS != "" {
		if err := os.MkdirAll(filepath.Dir(*outJS), 0o755); err != nil {
			fmt.Fprintf(stderr, "typegen FAILED mkdir %s: %v\n", *outJS, err)
			return 1
		}
		if err := os.WriteFile(*outJS, []byte(res.JSCode), 0o644); err != nil {
			fmt.Fprintf(stderr, "typegen FAILED write %s: %v\n", *outJS, err)
			return 1
		}
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	fmt.Fprintf(stdout, "typegen OK: routes=%d operations=%d schemas=%d views=%d diagnostics=%d\n",
		len(res.Routes), len(res.Operations), len(res.Schemas), len(res.Views), len(res.Diagnostics))
	return 0
}

// AnalyzeAndGenerateTypes performs static Go AST + template analysis on rootDir and generates Go + ESM JSDoc code.
func AnalyzeAndGenerateTypes(rootDir, pkgName string) (*TypegenResult, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(pkgName) == "" {
		pkgName = "generated"
	}

	res := &TypegenResult{PackageName: pkgName}
	routeSeen := make(map[string]struct{})
	opSeen := make(map[string]struct{})
	schemaSeen := make(map[string]struct{})

	fset := token.NewFileSet()
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			base := d.Name()
			if strings.HasPrefix(base, ".") || base == "vendor" || base == "node_modules" || base == "testdata" {
				if path != absRoot {
					return filepath.SkipDir
				}
			}
			return nil
		}

		rel, _ := filepath.Rel(absRoot, path)
		rel = filepath.ToSlash(rel)

		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") && !strings.HasSuffix(path, ".gen.go") {
			fileAST, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return nil
			}
			extractGoASTContracts(fset, fileAST, rel, res, routeSeen, opSeen, schemaSeen)
			return nil
		}

		if strings.HasSuffix(path, ".blade.html") || strings.HasSuffix(path, ".rawgo.html") ||
			(strings.Contains(rel, "views/") && strings.HasSuffix(path, ".html")) {
			raw, rerr := os.ReadFile(path)
			if rerr == nil {
				v := parseTemplateContract(rel, string(raw))
				res.Views = append(res.Views, v)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(res.Routes, func(i, j int) bool { return res.Routes[i].Name < res.Routes[j].Name })
	sort.Slice(res.Operations, func(i, j int) bool { return res.Operations[i].Name < res.Operations[j].Name })
	sort.Slice(res.Schemas, func(i, j int) bool { return res.Schemas[i].Name < res.Schemas[j].Name })
	sort.Slice(res.Views, func(i, j int) bool { return res.Views[i].Name < res.Views[j].Name })

	// Validate cross-references from templates -> named routes
	if len(res.Routes) > 0 {
		for _, v := range res.Views {
			for _, ref := range v.RouteRefs {
				if _, ok := routeSeen[ref]; !ok {
					res.Diagnostics = append(res.Diagnostics, TypegenDiagnostic{
						Code:    "RAWGO_UNKNOWN_ROUTE",
						File:    v.RelPath,
						Message: fmt.Sprintf("template %q references undefined named route %q", v.Name, ref),
					})
				}
			}
		}
	}

	goSrc, err := emitTypedGoHelpers(res)
	if err != nil {
		return nil, err
	}
	res.GoCode = goSrc
	res.JSCode = emitTypedJSDocESM(res)
	return res, nil
}

func extractGoASTContracts(
	fset *token.FileSet,
	f *ast.File,
	rel string,
	res *TypegenResult,
	routeSeen, opSeen, schemaSeen map[string]struct{},
) {
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.GenDecl:
			if node.Tok != token.TYPE {
				return true
			}
			for _, spec := range node.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				var fields []TypegenFieldSpec
				hasTaggedField := false
				for _, fld := range st.Fields.List {
					if len(fld.Names) == 0 || !fld.Names[0].IsExported() || fld.Tag == nil {
						continue
					}
					rawTag, uerr := strconv.Unquote(fld.Tag.Value)
					if uerr != nil {
						continue
					}
					stTag := reflect.StructTag(rawTag)
					jsonTag := stTag.Get("json")
					valTag := stTag.Get("validate")
					if jsonTag == "-" || (jsonTag == "" && valTag == "") {
						continue
					}
					hasTaggedField = true
					jsonName := fld.Names[0].Name
					optional := false
					if jsonTag != "" {
						parts := strings.Split(jsonTag, ",")
						if parts[0] != "" {
							jsonName = parts[0]
						}
						for _, p := range parts[1:] {
							if p == "omitempty" {
								optional = true
							}
						}
					}
					goType, jsType := exprToGoAndJSType(fld.Type)
					fields = append(fields, TypegenFieldSpec{
						GoName:   fld.Names[0].Name,
						JSONName: jsonName,
						GoType:   goType,
						JSType:   jsType,
						Validate: valTag,
						Optional: optional && !strings.Contains(valTag, "required"),
					})
				}
				if hasTaggedField && len(fields) > 0 {
					if _, exists := schemaSeen[ts.Name.Name]; !exists {
						schemaSeen[ts.Name.Name] = struct{}{}
						pos := fset.Position(ts.Pos())
						res.Schemas = append(res.Schemas, TypegenSchemaSpec{
							Name:   ts.Name.Name,
							Fields: fields,
							File:   rel,
							Line:   pos.Line,
						})
					}
				}
			}

		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			// Match .RegisterOperation("name", ...)
			if sel.Sel.Name == "RegisterOperation" && len(node.Args) >= 2 {
				if name, ok := stringLitValue(node.Args[0]); ok && name != "" {
					if _, exists := opSeen[name]; !exists {
						opSeen[name] = struct{}{}
						pos := fset.Position(node.Pos())
						res.Operations = append(res.Operations, TypegenOperationSpec{
							Name: name,
							File: rel,
							Line: pos.Line,
						})
					}
				}
			}
			// Match chained route registration: rt.Handle(method, "/users/{id}", h).Name("users.show")
			// or rt.Get("/users/{id}", h).Name("users.show")
			if sel.Sel.Name == "Name" && len(node.Args) == 1 {
				routeName, ok := stringLitValue(node.Args[0])
				if !ok || routeName == "" {
					return true
				}
				innerCall, ok := sel.X.(*ast.CallExpr)
				if !ok {
					return true
				}
				innerSel, ok := innerCall.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				method, pattern := extractRouteMethodAndPattern(innerSel.Sel.Name, innerCall.Args)
				if pattern != "" {
					if _, exists := routeSeen[routeName]; !exists {
						routeSeen[routeName] = struct{}{}
						pos := fset.Position(innerCall.Pos())
						res.Routes = append(res.Routes, TypegenRouteSpec{
							Name:    routeName,
							Method:  method,
							Pattern: pattern,
							Params:  extractRouteParams(pattern),
							File:    rel,
							Line:    pos.Line,
						})
					}
				}
			}
		}
		return true
	})
}

func extractRouteMethodAndPattern(fnName string, args []ast.Expr) (string, string) {
	switch fnName {
	case "Handle":
		if len(args) >= 2 {
			m := extractHTTPMethodExpr(args[0])
			if pat, ok := stringLitValue(args[1]); ok {
				return m, pat
			}
		}
	case "Get", "Post", "Put", "Patch", "Delete":
		if len(args) >= 1 {
			if pat, ok := stringLitValue(args[0]); ok {
				return strings.ToUpper(fnName), pat
			}
		}
	}
	return "", ""
}

func extractHTTPMethodExpr(e ast.Expr) string {
	if s, ok := stringLitValue(e); ok {
		return strings.ToUpper(s)
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		switch sel.Sel.Name {
		case "MethodGet":
			return "GET"
		case "MethodPost":
			return "POST"
		case "MethodPut":
			return "PUT"
		case "MethodPatch":
			return "PATCH"
		case "MethodDelete":
			return "DELETE"
		}
	}
	return "ANY"
}

func extractRouteParams(pattern string) []string {
	var params []string
	seen := make(map[string]struct{})
	for _, seg := range strings.Split(pattern, "/") {
		seg = strings.TrimSpace(seg)
		var p string
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			p = strings.Trim(seg[1:len(seg)-1], ".")
		} else if strings.HasPrefix(seg, ":") && len(seg) > 1 {
			p = seg[1:]
		}
		if idx := strings.IndexByte(p, ':'); idx > 0 {
			p = p[:idx]
		}
		if p != "" {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				params = append(params, p)
			}
		}
	}
	return params
}

func stringLitValue(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func exprToGoAndJSType(e ast.Expr) (string, string) {
	switch t := e.(type) {
	case *ast.Ident:
		switch t.Name {
		case "string":
			return "string", "string"
		case "bool":
			return "bool", "boolean"
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
			return t.Name, "number"
		default:
			return "any", "any"
		}
	case *ast.ArrayType:
		_, elemJS := exprToGoAndJSType(t.Elt)
		return "[]any", elemJS + "[]"
	case *ast.StarExpr:
		goT, jsT := exprToGoAndJSType(t.X)
		return goT, "(" + jsT + "|null)"
	case *ast.MapType:
		return "map[string]any", "Record<string, any>"
	default:
		return "any", "any"
	}
}

func parseTemplateContract(relPath, content string) TypegenViewSpec {
	name := relPath
	for _, pfx := range []string{"resources/views/", "views/"} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			break
		}
	}
	for _, sfx := range []string{".blade.html", ".rawgo.html", ".html"} {
		if strings.HasSuffix(name, sfx) {
			name = strings.TrimSuffix(name, sfx)
			break
		}
	}
	name = strings.ReplaceAll(name, "/", ".")

	fieldSet := make(map[string]struct{})
	for _, m := range reTemplateDotField.FindAllStringSubmatch(content, -1) {
		fieldSet[m[1]] = struct{}{}
	}
	routeSet := make(map[string]struct{})
	for _, m := range reTemplateRouteRef.FindAllStringSubmatch(content, -1) {
		routeSet[m[1]] = struct{}{}
	}
	liveSet := make(map[string]struct{})
	for _, m := range reTemplateLiveRef.FindAllStringSubmatch(content, -1) {
		liveSet[m[1]] = struct{}{}
	}

	return TypegenViewSpec{
		Name:           name,
		RelPath:        relPath,
		Fields:         sortedKeys(fieldSet),
		RouteRefs:      sortedKeys(routeSet),
		LiveComponents: sortedKeys(liveSet),
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func toExportedGoIdent(raw string) string {
	var b strings.Builder
	capNext := true
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if capNext {
				b.WriteRune(unicode.ToUpper(r))
				capNext = false
			} else {
				b.WriteRune(r)
			}
		} else {
			capNext = true
		}
	}
	out := b.String()
	if out == "" {
		return "Unnamed"
	}
	if unicode.IsDigit(rune(out[0])) {
		return "N" + out
	}
	return out
}

func toSafeGoParamIdent(raw string) string {
	var b strings.Builder
	for i, r := range raw {
		if unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r)) {
			if i == 0 {
				b.WriteRune(unicode.ToLower(r))
			} else {
				b.WriteRune(r)
			}
		}
	}
	out := b.String()
	switch out {
	case "", "type", "func", "map", "range", "select", "case", "default", "package", "import", "return", "var", "const":
		return "param" + toExportedGoIdent(raw)
	default:
		return out
	}
}

func emitTypedGoHelpers(res *TypegenResult) (string, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by rawgo typegen; DO NOT EDIT.\n")
	fmt.Fprintf(&buf, "package %s\n\n", res.PackageName)

	needURL := len(res.Routes) > 0
	needStrings := len(res.Routes) > 0
	needContext := len(res.Operations) > 0
	if needContext || needStrings || needURL {
		buf.WriteString("import (\n")
		if needContext {
			buf.WriteString("\t\"context\"\n")
		}
		if needURL {
			buf.WriteString("\t\"net/url\"\n")
		}
		if needStrings {
			buf.WriteString("\t\"strings\"\n")
		}
		buf.WriteString(")\n\n")
	}

	if len(res.Operations) > 0 {
		buf.WriteString("// OperationExecutor is satisfied by both *mvc.App and *core.App.\n")
		buf.WriteString("type OperationExecutor interface {\n")
		buf.WriteString("\tExecuteOperation(ctx context.Context, name string, input map[string]any) (any, error)\n")
		buf.WriteString("}\n\n")
	}

	if len(res.Routes) > 0 {
		buf.WriteString("// Named route constants.\nconst (\n")
		for _, r := range res.Routes {
			fmt.Fprintf(&buf, "\tRouteName%s = %q\n", toExportedGoIdent(r.Name), r.Name)
		}
		buf.WriteString(")\n\n")
		for _, r := range res.Routes {
			fnName := "Route" + toExportedGoIdent(r.Name)
			var sigParams []string
			for _, p := range r.Params {
				sigParams = append(sigParams, fmt.Sprintf("%s string", toSafeGoParamIdent(p)))
			}
			fmt.Fprintf(&buf, "// %s builds the URL path for %s %s (%s).\n", fnName, r.Method, r.Pattern, r.Name)
			fmt.Fprintf(&buf, "func %s(%s) string {\n", fnName, strings.Join(sigParams, ", "))
			fmt.Fprintf(&buf, "\tp := %q\n", r.Pattern)
			for _, p := range r.Params {
				ident := toSafeGoParamIdent(p)
				fmt.Fprintf(&buf, "\tesc%s := url.PathEscape(%s)\n", toExportedGoIdent(p), ident)
				fmt.Fprintf(&buf, "\tp = strings.ReplaceAll(p, %q, esc%s)\n", "{"+p+"}", toExportedGoIdent(p))
				fmt.Fprintf(&buf, "\tp = strings.ReplaceAll(p, %q, esc%s)\n", ":"+p, toExportedGoIdent(p))
			}
			buf.WriteString("\t_ = strings.TrimSpace\n\t_ = url.PathEscape\n\treturn p\n}\n\n")
		}
	}

	for _, op := range res.Operations {
		id := toExportedGoIdent(op.Name)
		fmt.Fprintf(&buf, "// OperationName%s is the canonical operation identifier for %q.\n", id, op.Name)
		fmt.Fprintf(&buf, "const OperationName%s = %q\n\n", id, op.Name)
		fmt.Fprintf(&buf, "// Exec%s invokes registered operation %q with compile-time name safety.\n", id, op.Name)
		fmt.Fprintf(&buf, "func Exec%s(ctx context.Context, exec OperationExecutor, input map[string]any) (any, error) {\n", id)
		fmt.Fprintf(&buf, "\treturn exec.ExecuteOperation(ctx, OperationName%s, input)\n}\n\n", id)
	}

	for _, v := range res.Views {
		id := toExportedGoIdent(v.Name)
		fmt.Fprintf(&buf, "// ViewName%s is the template identifier for %s.\n", id, v.RelPath)
		fmt.Fprintf(&buf, "const ViewName%s = %q\n\n", id, v.Name)
		fmt.Fprintf(&buf, "// ViewData%s provides compile-time typed template variables for %q.\n", id, v.Name)
		fmt.Fprintf(&buf, "type ViewData%s struct {\n", id)
		for _, f := range v.Fields {
			fmt.Fprintf(&buf, "\t%s any\n", f)
		}
		buf.WriteString("}\n\n")
		fmt.Fprintf(&buf, "// ToMap converts ViewData%s into a map[string]any suitable for view.Engine.\n", id)
		fmt.Fprintf(&buf, "func (d ViewData%s) ToMap() map[string]any {\n", id)
		fmt.Fprintf(&buf, "\treturn map[string]any{\n")
		for _, f := range v.Fields {
			fmt.Fprintf(&buf, "\t\t%q: d.%s,\n", f, f)
		}
		buf.WriteString("\t}\n}\n\n")
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return buf.String(), fmt.Errorf("gofmt generated Go code: %w", err)
	}
	return string(formatted), nil
}

func emitTypedJSDocESM(res *TypegenResult) string {
	var b strings.Builder
	b.WriteString("// @ts-check\n")
	b.WriteString("// Code generated by rawgo typegen; DO NOT EDIT.\n\n")

	for _, s := range res.Schemas {
		fmt.Fprintf(&b, "/**\n * @typedef {Object} %s\n", s.Name)
		for _, f := range s.Fields {
			prop := f.JSONName
			if f.Optional {
				prop = "[" + prop + "]"
			}
			fmt.Fprintf(&b, " * @property {%s} %s\n", f.JSType, prop)
		}
		b.WriteString(" */\n\n")
	}

	b.WriteString("export const Routes = Object.freeze({\n")
	for _, r := range res.Routes {
		jsParams := make([]string, len(r.Params))
		for i, p := range r.Params {
			jsParams[i] = toSafeGoParamIdent(p)
		}
		if len(r.Params) > 0 {
			b.WriteString("  /**\n")
			for _, p := range jsParams {
				fmt.Fprintf(&b, "   * @param {string|number} %s\n", p)
			}
			b.WriteString("   * @returns {string}\n   */\n")
		}
		fmt.Fprintf(&b, "  %q: (%s) => {\n", r.Name, strings.Join(jsParams, ", "))
		fmt.Fprintf(&b, "    let p = %q;\n", r.Pattern)
		for i, rawP := range r.Params {
			jp := jsParams[i]
			fmt.Fprintf(&b, "    p = p.replaceAll(%q, encodeURIComponent(String(%s))).replaceAll(%q, encodeURIComponent(String(%s)));\n",
				"{"+rawP+"}", jp, ":"+rawP, jp)
		}
		b.WriteString("    return p;\n  },\n")
	}
	b.WriteString("});\n\n")

	b.WriteString("export const Operations = Object.freeze({\n")
	for _, op := range res.Operations {
		fmt.Fprintf(&b, "  %s: %q,\n", toExportedGoIdent(op.Name), op.Name)
	}
	b.WriteString("});\n\n")

	b.WriteString("export const ValidationSchemas = Object.freeze({\n")
	for _, s := range res.Schemas {
		fmt.Fprintf(&b, "  %s: Object.freeze({\n", s.Name)
		for _, f := range s.Fields {
			if f.Validate != "" {
				fmt.Fprintf(&b, "    %q: %q,\n", f.JSONName, f.Validate)
			}
		}
		b.WriteString("  }),\n")
	}
	b.WriteString("});\n")
	return b.String()
}

func runTypegenSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	tmpDir, err := os.MkdirTemp("", "rawgo-typegen-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	appGo := `package sample

import "net/http"

type CreateOrderInput struct {
	SKU      string ` + "`json:\"sku\" validate:\"required,min=3\"`" + `
	Quantity int    ` + "`json:\"quantity\" validate:\"required,min=1\"`" + `
	Note     string ` + "`json:\"note,omitempty\"`" + `
}

type mockRoute struct{}
func (mockRoute) Name(string) {}
type mockRouter struct{}
func (mockRouter) Handle(string, string, http.Handler) mockRoute { return mockRoute{} }
type mockApp struct{}
func (mockApp) RegisterOperation(string, any) {}

func wire(rt mockRouter, app mockApp) {
	rt.Handle(http.MethodGet, "/orders/{id}", nil).Name("orders.show")
	rt.Handle(http.MethodPost, "/orders", nil).Name("orders.create")
	app.RegisterOperation("orders.place", nil)
}
`
	viewHTML := `<section>
  <h1>{{ .Title }}</h1>
  <p>{{ .OrderCount }}</p>
  <a href="{{ route "orders.show" }}">Inspect</a>
  @live("order-ticker")
</section>
`
	if err := os.MkdirAll(filepath.Join(tmpDir, "resources", "views", "orders"), 0o755); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module sample.local/app\n\ngo 1.24.0\n"), 0o644); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "app.go"), []byte(appGo), 0o644); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "resources", "views", "orders", "index.blade.html"), []byte(viewHTML), 0o644); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}

	res, err := AnalyzeAndGenerateTypes(tmpDir, "typed")
	if err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED analyze: %v\n", err)
		return 1
	}
	if len(res.Routes) != 2 || len(res.Operations) != 1 || len(res.Schemas) != 1 || len(res.Views) != 1 || len(res.Diagnostics) != 0 {
		fmt.Fprintf(stderr, "typegen self-test unexpected counts: %+v\n", res)
		return 1
	}

	// Compile generated Go package with go vet to prove zero syntax/type errors!
	genDir := filepath.Join(tmpDir, "typed")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(genDir, "contracts.gen.go"), []byte(res.GoCode), 0o644); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}
	jsPath := filepath.Join(genDir, "contracts.gen.mjs")
	if err := os.WriteFile(jsPath, []byte(res.JSCode), 0o644); err != nil {
		fmt.Fprintf(stderr, "typegen self-test FAILED: %v\n", err)
		return 1
	}

	vetCmd := exec.Command("go", "vet", "./typed/...")
	vetCmd.Dir = tmpDir
	if out, verr := vetCmd.CombinedOutput(); verr != nil {
		fmt.Fprintf(stderr, "typegen self-test go vet FAILED: %v\n%s\n", verr, string(out))
		return 1
	}

	nodeValidated := false
	if nodeBin, nerr := exec.LookPath("node"); nerr == nil {
		chk := exec.Command(nodeBin, "--check", jsPath)
		if out, cerr := chk.CombinedOutput(); cerr != nil {
			fmt.Fprintf(stderr, "typegen self-test node --check FAILED: %v\n%s\n", cerr, string(out))
			return 1
		}
		nodeValidated = true
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":         "ok",
			"routes":         len(res.Routes),
			"operations":     len(res.Operations),
			"schemas":        len(res.Schemas),
			"views":          len(res.Views),
			"go_vet_passed":  true,
			"node_validated": nodeValidated,
		})
		return 0
	}
	fmt.Fprintf(stdout, "typegen self-test OK: routes=%d operations=%d schemas=%d views=%d go_vet=PASS node_esm=%v\n",
		len(res.Routes), len(res.Operations), len(res.Schemas), len(res.Views), nodeValidated)
	return 0
}
