package view

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

var (
	errBladeBreak    = errors.New("blade: break")
	errBladeContinue = errors.New("blade: continue")
)

type bladeMacro struct {
	Params   []string
	Children []*BladeNode
}

type bladeRenderEnv struct {
	engine         *Engine
	opts           *RenderOptions
	sections       map[string]string
	stacks         map[string][]string
	onceSet        map[string]bool
	macros         map[string]bladeMacro
	fragments      map[string]string
	extendsName    string
	markdownEscMap map[string]string
	markdownEscSeq int
	sawScriptOpen  bool
}

func (env *bladeRenderEnv) lookupBladeView(name string) (string, bool) {
	if env == nil || env.engine == nil {
		return "", false
	}
	return env.engine.lookupBladeViewWithOpts(name, env.opts)
}

func (env *bladeRenderEnv) cspNonce(scope *bladeScope) string {
	if env != nil && env.opts != nil && strings.TrimSpace(env.opts.CSPNonce) != "" {
		return strings.TrimSpace(env.opts.CSPNonce)
	}
	if scope != nil {
		for _, key := range []string{"cspNonce", "CSPNonce", "nonce"} {
			if v, ok := scope.get(key); ok && v != nil {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func injectScriptNonce(rawHTML, nonce string) string {
	if nonce == "" || !strings.HasPrefix(rawHTML, "<script") || strings.Contains(rawHTML, " nonce=") {
		return rawHTML
	}
	return `<script nonce="` + bladeEscapeString(nonce) + `"` + rawHTML[len("<script"):]
}

type bladeScope struct {
	vars   map[string]any
	parent *bladeScope
}

func newBladeScope(parent *bladeScope, initial map[string]any) *bladeScope {
	hint := len(initial)
	if hint < 4 {
		hint = 4
	}
	s := &bladeScope{
		vars:   make(map[string]any, hint),
		parent: parent,
	}
	for k, v := range initial {
		s.setLocal(k, v)
	}
	return s
}

func newBladeScopeWithHint(parent *bladeScope, capHint int) *bladeScope {
	return &bladeScope{
		vars:   make(map[string]any, capHint),
		parent: parent,
	}
}

func bareScopeKey(k string) string {
	n := len(k)
	if n == 0 {
		return ""
	}
	if k[0] > ' ' && k[n-1] > ' ' {
		if k[0] == '$' {
			return k[1:]
		}
		return k
	}
	return strings.TrimPrefix(strings.TrimSpace(k), "$")
}

func (s *bladeScope) setLocal(k string, v any) {
	bare := bareScopeKey(k)
	if bare == "" {
		return
	}
	s.vars[bare] = v
}

func (s *bladeScope) get(k string) (any, bool) {
	bare := bareScopeKey(k)
	if bare == "" {
		return nil, false
	}
	for cur := s; cur != nil; cur = cur.parent {
		if v, ok := cur.vars[bare]; ok {
			return v, true
		}
	}
	// Case-insensitive fallback on scope keys
	for cur := s; cur != nil; cur = cur.parent {
		for sk, sv := range cur.vars {
			if strings.EqualFold(sk, bare) {
				return sv, true
			}
		}
	}
	return nil, false
}

func lowerFirstKey(s string) string {
	if len(s) == 0 {
		return ""
	}
	c0 := s[0]
	if c0 >= 'a' && c0 <= 'z' {
		return s
	}
	if c0 >= 'A' && c0 <= 'Z' {
		return string(c0+('a'-'A')) + s[1:]
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// buildRootScope converts arbitrary Go data (such as PageData, structs, or maps)
// into a Blade root scope where both Go PascalCase fields (Title, CSRFToken, Data)
// and Blade/JS camelCase/snake_case variables ($title, title, $csrfToken, _csrf, old, errors) work.
func buildRootScope(data any) *bladeScope {
	if data == nil {
		scope := newBladeScopeWithHint(nil, 2)
		scope.vars["__root__"] = nil
		return scope
	}
	if mp, ok := data.(map[string]any); ok {
		scope := newBladeScopeWithHint(nil, len(mp)+1)
		scope.vars["__root__"] = data
		for k, v := range mp {
			scope.setLocal(k, v)
		}
		return scope
	}
	if pdPtr, ok := data.(*PageData); ok && pdPtr != nil {
		return buildRootScope(*pdPtr)
	}

	scope := newBladeScopeWithHint(nil, 14)
	scope.vars["__root__"] = data

	populateFromValue := func(val any) {
		if val == nil {
			return
		}
		if mp, ok := val.(map[string]any); ok {
			for k, v := range mp {
				scope.setLocal(k, v)
			}
			return
		}
		rv := reflect.ValueOf(val)
		for rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return
			}
			rv = rv.Elem()
		}
		switch rv.Kind() {
		case reflect.Map:
			iter := rv.MapRange()
			for iter.Next() {
				k := fmt.Sprint(iter.Key().Interface())
				v := iter.Value().Interface()
				scope.setLocal(k, v)
			}
		case reflect.Struct:
			rt := rv.Type()
			for i := 0; i < rv.NumField(); i++ {
				sf := rt.Field(i)
				if !sf.IsExported() {
					continue
				}
				fv := rv.Field(i).Interface()
				scope.setLocal(sf.Name, fv)
				if lf := lowerFirstKey(sf.Name); lf != sf.Name {
					scope.setLocal(lf, fv)
				}
				if jsonTag := sf.Tag.Get("json"); jsonTag != "" {
					tagName, _, _ := strings.Cut(jsonTag, ",")
					if tagName != "" && tagName != "-" {
						scope.setLocal(tagName, fv)
					}
				}
			}
		}
	}

	populateFromValue(data)

	// If data is PageData (or has a Data field), also expose nested Data keys at top level if not colliding
	if pd, ok := data.(PageData); ok {
		scope.setLocal("csrfToken", pd.CSRFToken)
		scope.setLocal("_csrf", pd.CSRFToken)
		scope.setLocal("errors", pd.Errors)
		scope.setLocal("old", pd.Old)
		if pd.Data != nil {
			if mp, ok := pd.Data.(map[string]any); ok {
				for k, v := range mp {
					if _, exists := scope.get(k); !exists {
						scope.setLocal(k, v)
					}
				}
			} else {
				rv := reflect.ValueOf(pd.Data)
				for rv.Kind() == reflect.Pointer {
					if rv.IsNil() {
						break
					}
					rv = rv.Elem()
				}
				if rv.IsValid() && rv.Kind() == reflect.Map {
					iter := rv.MapRange()
					for iter.Next() {
						k := fmt.Sprint(iter.Key().Interface())
						if _, exists := scope.get(k); !exists {
							scope.setLocal(k, iter.Value().Interface())
						}
					}
				} else if rv.IsValid() && rv.Kind() == reflect.Struct {
					rt := rv.Type()
					for i := 0; i < rv.NumField(); i++ {
						sf := rt.Field(i)
						if !sf.IsExported() {
							continue
						}
						fv := rv.Field(i).Interface()
						if _, exists := scope.get(sf.Name); !exists {
							scope.setLocal(sf.Name, fv)
							if lf := lowerFirstKey(sf.Name); lf != sf.Name {
								scope.setLocal(lf, fv)
							}
						}
					}
				}
			}
		}
	}

	return scope
}

func (env *bladeRenderEnv) parseBlade(src string) *BladeNode {
	if env != nil && env.engine != nil {
		return env.engine.parseBladeCached(src)
	}
	return NewBladeParser(NewBladeLexer(src).Tokenize()).Parse()
}

// RenderBladeString compiles and renders a Blade template string with the given data context.
func (e *Engine) RenderBladeString(templateSource string, data any) (string, error) {
	return e.renderBladeSource(templateSource, "", data)
}

// RenderBlade renders a logical Blade view name from the canonical root (or inline source)
// including any @extends layout inheritance.
func (e *Engine) RenderBlade(viewOrSource string, data any) (string, error) {
	src := viewOrSource
	if registered, ok := e.lookupBladeView(strings.TrimSpace(viewOrSource)); ok {
		src = registered
	}
	return e.renderBladeSource(src, "", data)
}

// RenderBladeFragment renders a registered Blade view/component/partial name or an inline
// Blade template string without wrapping it in the Engine's default page layout (unless the
// template itself explicitly declares @extends).
func (e *Engine) RenderBladeFragment(viewOrSource string, data any) (string, error) {
	src := viewOrSource
	if registered, ok := e.lookupBladeView(strings.TrimSpace(viewOrSource)); ok {
		src = registered
	}
	ast := e.parseBladeCached(src)
	env := &bladeRenderEnv{
		engine: e,
	}
	scope := buildRootScope(data)
	var buf strings.Builder
	if err := env.evalNodes(ast.Children, scope, &buf); err != nil {
		return "", err
	}
	return env.evalExtendsChain(buf.String(), false, scope)
}

func (e *Engine) renderBladeSource(templateSource, fragmentName string, data any) (string, error) {
	return e.renderBladeSourceWithOpts(templateSource, fragmentName, data, nil)
}

func (e *Engine) renderBladeSourceWithOpts(templateSource, fragmentName string, data any, opts *RenderOptions) (string, error) {
	ast := e.parseBladeCached(templateSource)
	env := &bladeRenderEnv{
		engine: e,
		opts:   opts,
	}
	scope := buildRootScope(data)
	if opts != nil && strings.TrimSpace(opts.CSPNonce) != "" {
		if _, exists := scope.get("cspNonce"); !exists {
			scope.setLocal("cspNonce", strings.TrimSpace(opts.CSPNonce))
		}
	}
	out, err := env.renderRoot(ast, scope)
	if err != nil {
		return "", err
	}
	if fragmentName != "" {
		if fragHTML, ok := env.fragments[fragmentName]; ok {
			return fragHTML, nil
		}
		if secHTML, ok := env.sections[fragmentName]; ok {
			return secHTML, nil
		}
		if _, ok := env.lookupBladeView(fragmentName); ok {
			return env.includeView(fragmentName, nil, scope)
		}
	}
	if e != nil && e.AutoInjectDevToolbar() {
		out = InjectDevToolbarBeforeBodyClose(out, e.RenderDevToolbar(nil))
	}
	return out, nil
}

const maxBladeExtendsDepth = 16

func (env *bladeRenderEnv) renderRoot(ast *BladeNode, scope *bladeScope) (string, error) {
	var buf strings.Builder
	buf.Grow(512)
	if err := env.evalNodes(ast.Children, scope, &buf); err != nil {
		return "", err
	}
	return env.evalExtendsChain(buf.String(), true, scope)
}

func (env *bladeRenderEnv) evalExtendsChain(pageHTML string, applyDefaultLayout bool, scope *bladeScope) (string, error) {
	layoutName := strings.TrimSpace(env.extendsName)
	var layoutSrc string
	if layoutName != "" {
		var ok bool
		layoutSrc, ok = env.lookupBladeView(layoutName)
		if !ok && applyDefaultLayout && env.engine != nil && env.engine.layout != "" {
			layoutSrc = env.engine.layout
		}
	} else if applyDefaultLayout && env.engine != nil && env.engine.layout != "" && isBladeTemplate(env.engine.layout) {
		layoutSrc = env.engine.layout
		layoutName = "__default_layout__"
		if _, hasContent := env.sections["content"]; !hasContent && strings.TrimSpace(pageHTML) != "" {
			if env.sections == nil {
				env.sections = make(map[string]string, 2)
			}
			env.sections["content"] = pageHTML
		}
	}

	if layoutSrc == "" {
		return pageHTML, nil
	}

	seen := make(map[string]bool, 4)
	curKey := NormalizeLogicalViewName(layoutName)
	seen[curKey] = true

	var lastOut string
	for depth := 0; depth < maxBladeExtendsDepth; depth++ {
		childSections := make(map[string]string, len(env.sections))
		for k, v := range env.sections {
			childSections[k] = v
		}
		layoutAST := env.parseBlade(layoutSrc)
		env.extendsName = ""
		env.sections = make(map[string]string, 4)

		var layoutBuf strings.Builder
		layoutBuf.Grow(len(layoutSrc) + len(pageHTML) + 128)
		scope.setLocal("__child_sections__", childSections)
		if err := env.evalNodes(layoutAST.Children, scope, &layoutBuf); err != nil {
			return "", err
		}
		lastOut = layoutBuf.String()

		// Merge descendant sections with this layout's sections so multi-level @extends
		// and @parent composition carry cleanly to ancestor layouts and fragment lookups.
		merged := make(map[string]string, len(env.sections)+len(childSections))
		for k, v := range env.sections {
			merged[k] = v
		}
		for k, descVal := range childSections {
			if parentVal, definedHere := env.sections[k]; definedHere {
				if strings.Contains(descVal, bladeParentToken) {
					merged[k] = strings.ReplaceAll(descVal, bladeParentToken, parentVal)
				} else if descVal != "" {
					merged[k] = descVal
				}
			} else {
				merged[k] = descVal
			}
		}
		env.sections = merged
		if env.fragments == nil {
			env.fragments = make(map[string]string, len(merged))
		}
		for k, v := range merged {
			if _, exists := env.fragments[k]; !exists {
				env.fragments[k] = v
			}
		}

		nextName := strings.TrimSpace(env.extendsName)
		if nextName == "" {
			return lastOut, nil
		}
		nextKey := NormalizeLogicalViewName(nextName)
		if seen[nextKey] {
			return "", fmt.Errorf("view: cyclic @extends inheritance detected at %q", nextName)
		}
		seen[nextKey] = true

		nextSrc, ok := env.lookupBladeView(nextName)
		if !ok || nextSrc == "" {
			return lastOut, nil
		}
		layoutSrc = nextSrc
	}

	return "", fmt.Errorf("view: @extends chain exceeded maximum depth of %d", maxBladeExtendsDepth)
}

func (env *bladeRenderEnv) evalNodes(nodes []*BladeNode, scope *bladeScope, buf *strings.Builder) error {
	for _, node := range nodes {
		if err := env.evalNode(node, scope, buf); err != nil {
			return err
		}
	}
	return nil
}

func writeBladeEscapedString(buf *strings.Builder, s string) {
	last := 0
	for i := 0; i < len(s); i++ {
		var repl string
		switch s[i] {
		case 0:
			repl = "\uFFFD"
		case '"':
			repl = "&#34;"
		case '\'':
			repl = "&#39;"
		case '&':
			repl = "&amp;"
		case '<':
			repl = "&lt;"
		case '>':
			repl = "&gt;"
		default:
			continue
		}
		if last < i {
			buf.WriteString(s[last:i])
		}
		buf.WriteString(repl)
		last = i + 1
	}
	if last == 0 {
		buf.WriteString(s)
	} else if last < len(s) {
		buf.WriteString(s[last:])
	}
}

func writeBladeEscapedValue(buf *strings.Builder, val any) {
	if val == nil {
		return
	}
	switch v := val.(type) {
	case string:
		writeBladeEscapedString(buf, v)
	case int:
		var b [24]byte
		buf.Write(strconv.AppendInt(b[:0], int64(v), 10))
	case int64:
		var b [24]byte
		buf.Write(strconv.AppendInt(b[:0], v, 10))
	case uint64:
		var b [24]byte
		buf.Write(strconv.AppendUint(b[:0], v, 10))
	case uint:
		var b [24]byte
		buf.Write(strconv.AppendUint(b[:0], uint64(v), 10))
	case SafeHTML:
		buf.WriteString(string(v))
	case template.HTML:
		buf.WriteString(string(v))
	case template.HTMLAttr:
		buf.WriteString(string(v))
	case *AttributesBag:
		buf.WriteString(v.String())
	case PortableMoney:
		cur := strings.TrimSpace(v.Currency)
		if cur != "" {
			writeBladeEscapedString(buf, cur)
			buf.WriteByte(' ')
		}
		if v.AmountMinor != 0 && v.Scale >= 0 && v.Decimal != "" && v.Decimal[0] > ' ' && v.Decimal[len(v.Decimal)-1] > ' ' {
			buf.WriteString(v.Decimal)
		} else {
			buf.WriteString(v.NormalizedDecimal())
		}
	default:
		writeBladeEscapedString(buf, formatPortableString(val))
	}
}

func (env *bladeRenderEnv) evalNode(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	switch node.Type {
	case NodeText:
		if node.hasScriptOpen {
			env.sawScriptOpen = true
		}
		buf.WriteString(node.Value)
		return nil

	case NodeInterpolation:
		val, err := env.evalExpr(node.Value, scope)
		if err != nil {
			return nil
		}
		if env.markdownEscMap != nil {
			escaped := bladeEscapeString(val)
			if escaped != "" {
				var tokBuf [32]byte
				tb := append(tokBuf[:0], bladeEscSentinelPrefix...)
				tb = strconv.AppendInt(tb, int64(env.markdownEscSeq), 10)
				tb = append(tb, 0)
				tok := string(tb)
				env.markdownEscSeq++
				env.markdownEscMap[tok] = escaped
				buf.WriteString(tok)
			}
			return nil
		}
		if env.sawScriptOpen && isInsideScriptBody(buf.String()) {
			switch v := val.(type) {
			case SafeHTML:
				buf.WriteString(string(v))
			case template.HTML:
				buf.WriteString(string(v))
			default:
				buf.WriteString(bladeSafeJSON(val))
			}
			return nil
		}
		if isInsideURLAttributeStart(buf.String()) {
			switch val.(type) {
			case SafeHTML, template.HTML, template.HTMLAttr:
				writeBladeEscapedValue(buf, val)
			default:
				writeBladeEscapedString(buf, sanitizeBladeAttrURL(formatPortableString(val)))
			}
			return nil
		}
		writeBladeEscapedValue(buf, val)
		return nil

	case NodeRawInterpolation:
		val, err := env.evalExpr(node.Value, scope)
		if err != nil {
			return nil
		}
		rawStr := bladeRawString(val)
		if env.markdownEscMap != nil && strings.Contains(rawStr, bladeEscSentinelPrefix) {
			env.markdownEscSeq = advancePastLiteralEscSentinels(rawStr, env.markdownEscSeq)
		}
		if !env.sawScriptOpen && len(rawStr) >= 7 && lastIndexScriptTagOpen(rawStr, len(rawStr)) != -1 {
			env.sawScriptOpen = true
		}
		buf.WriteString(rawStr)
		return nil

	case NodeComponent:
		return env.evalComponentNode(node, scope, buf)

	case NodeDirective:
		return env.evalDirectiveNode(node, scope, buf)
	}
	return nil
}

func (env *bladeRenderEnv) evalPreParsedAttrs(parsed []bladeParsedAttr, rawAttrs string, scope *bladeScope) map[string]any {
	if len(parsed) == 0 {
		if rawAttrs == "" {
			return nil
		}
		return env.parseComponentAttrs(rawAttrs, scope)
	}
	props := make(map[string]any, len(parsed))
	for i := range parsed {
		pa := &parsed[i]
		if pa.isBool {
			props[pa.key] = true
		} else if pa.dynamic {
			val, _ := env.evalExpr(pa.rawVal, scope)
			props[pa.key] = val
		} else {
			props[pa.key] = pa.rawVal
		}
	}
	return props
}

func (env *bladeRenderEnv) evalComponentNode(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	propsMap := env.evalPreParsedAttrs(node.parsedAttrs, node.Attrs, scope)

	hasNamedSlots := false
	for _, child := range node.Children {
		if child.Type == NodeComponent && (child.Name == "slot" || strings.HasPrefix(child.Name, "slot:")) {
			hasNamedSlots = true
			break
		}
	}

	var slots map[string]string
	defaultChildren := node.Children
	if hasNamedSlots {
		slots = make(map[string]string, 2)
		defaultChildren = make([]*BladeNode, 0, len(node.Children))
		for _, child := range node.Children {
			if child.Type == NodeComponent && (child.Name == "slot" || strings.HasPrefix(child.Name, "slot:")) {
				slotName := "slot"
				if strings.HasPrefix(child.Name, "slot:") {
					slotName = strings.TrimPrefix(child.Name, "slot:")
				} else {
					childProps := env.evalPreParsedAttrs(child.parsedAttrs, child.Attrs, scope)
					if n, ok := childProps["name"]; ok && fmt.Sprint(n) != "" {
						slotName = fmt.Sprint(n)
					}
				}
				var slotBuf strings.Builder
				if err := env.evalNodes(child.Children, scope, &slotBuf); err != nil {
					return err
				}
				slots[slotName] = strings.TrimSpace(slotBuf.String())
			} else {
				defaultChildren = append(defaultChildren, child)
			}
		}
	}

	var defaultBuf strings.Builder
	if len(defaultChildren) > 0 {
		defaultBuf.Grow(256)
	}
	if err := env.evalNodes(defaultChildren, scope, &defaultBuf); err != nil {
		return err
	}
	defaultSlot := strings.TrimSpace(defaultBuf.String())
	cleanCompName := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(node.Name), "x-"), "x:")
	if cleanCompName == "markdown" {
		defaultSlot = defaultBuf.String()
	}
	rendered, err := env.renderComponent(node.Name, propsMap, slots, defaultSlot, scope)
	if err != nil {
		return err
	}
	if !env.sawScriptOpen && len(rendered) >= 7 && lastIndexScriptTagOpen(rendered, len(rendered)) != -1 {
		env.sawScriptOpen = true
	}
	buf.WriteString(rendered)
	return nil
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// lastIndexScriptTagOpen finds the last ASCII case-insensitive occurrence of "<script" in s[:limit].
func lastIndexScriptTagOpen(s string, limit int) int {
	for i := limit - 7; i >= 0; i-- {
		if s[i] == '<' &&
			asciiLowerByte(s[i+1]) == 's' &&
			asciiLowerByte(s[i+2]) == 'c' &&
			asciiLowerByte(s[i+3]) == 'r' &&
			asciiLowerByte(s[i+4]) == 'i' &&
			asciiLowerByte(s[i+5]) == 'p' &&
			asciiLowerByte(s[i+6]) == 't' {
			return i
		}
	}
	return -1
}

// indexScriptTagClose finds the first ASCII case-insensitive occurrence of "</script" in s.
func indexScriptTagClose(s string) int {
	n := len(s) - 8
	for i := 0; i <= n; i++ {
		if s[i] == '<' && s[i+1] == '/' &&
			asciiLowerByte(s[i+2]) == 's' &&
			asciiLowerByte(s[i+3]) == 'c' &&
			asciiLowerByte(s[i+4]) == 'r' &&
			asciiLowerByte(s[i+5]) == 'i' &&
			asciiLowerByte(s[i+6]) == 'p' &&
			asciiLowerByte(s[i+7]) == 't' {
			return i
		}
	}
	return -1
}

// isInsideScriptBody reports whether written HTML ends inside an open <script ...> element body
// (after the opening <script ...>'s '>' and before its closing '</script>'), excluding <script> attributes.
func isInsideScriptBody(written string) bool {
	if len(written) < 8 {
		return false
	}
	searchPos := len(written)
	for searchPos >= 7 {
		idx := lastIndexScriptTagOpen(written, searchPos)
		if idx == -1 {
			return false
		}
		afterName := idx + len("<script")
		if afterName < len(written) {
			ch := written[afterName]
			if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' && ch != '/' {
				searchPos = idx
				continue
			}
		}
		// Scan forward from afterName to find closing '>' of <script ...> respecting quotes
		var quote byte
		gtIdx := -1
		for i := afterName; i < len(written); i++ {
			c := written[i]
			if quote != 0 {
				if c == '\\' && i+1 < len(written) {
					i++
					continue
				}
				if c == quote {
					quote = 0
				}
				continue
			}
			if c == '"' || c == '\'' {
				quote = c
				continue
			}
			if c == '>' {
				gtIdx = i
				break
			}
		}
		if gtIdx == -1 {
			// Still inside <script ...> opening tag attributes
			return false
		}
		// Self-closing <script ... />
		prev := gtIdx - 1
		for prev > idx && (written[prev] == ' ' || written[prev] == '\t' || written[prev] == '\n' || written[prev] == '\r') {
			prev--
		}
		if prev >= idx && written[prev] == '/' {
			return false
		}
		// Check if closed by </script after gtIdx
		closeIdx := indexScriptTagClose(written[gtIdx+1:])
		if closeIdx != -1 {
			afterClose := gtIdx + 1 + closeIdx + len("</script")
			if afterClose >= len(written) || written[afterClose] == '>' || written[afterClose] == ' ' || written[afterClose] == '\t' || written[afterClose] == '\n' || written[afterClose] == '\r' {
				return false
			}
		}
		return true
	}
	return false
}

func (env *bladeRenderEnv) parseComponentAttrs(attrs string, scope *bladeScope) map[string]any {
	props := make(map[string]any)
	s := strings.TrimSpace(attrs)
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= len(s) {
			break
		}
		keyStart := i
		for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			i++
		}
		rawKey := s[keyStart:i]
		if rawKey == "" {
			i++
			continue
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			// Boolean attribute
			key := strings.TrimPrefix(rawKey, ":")
			props[key] = true
			continue
		}
		i++ // '='
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		var rawVal string
		if s[i] == '"' || s[i] == '\'' {
			quote := s[i]
			i++
			valStart := i
			for i < len(s) {
				if s[i] == '\\' && i+1 < len(s) {
					i += 2
					continue
				}
				if s[i] == quote {
					break
				}
				i++
			}
			rawVal = s[valStart:i]
			if i < len(s) && s[i] == quote {
				i++
			}
		} else {
			valStart := i
			for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			rawVal = s[valStart:i]
		}

		isDynamic := strings.HasPrefix(rawKey, ":")
		key := strings.TrimPrefix(rawKey, ":")
		if isDynamic {
			val, _ := env.evalExpr(rawVal, scope)
			props[key] = val
		} else {
			props[key] = rawVal
		}
	}
	return props
}

func (env *bladeRenderEnv) mountLiveComponent(name string, props map[string]any) (string, error) {
	env.engine.mu.RLock()
	mounter := env.engine.liveMounter
	env.engine.mu.RUnlock()
	if mounter == nil {
		return "", errors.New("view/blade: @live requires Engine.SetLiveMounter to be configured")
	}
	return mounter(context.Background(), strings.TrimSpace(name), props)
}

func (env *bladeRenderEnv) renderComponent(rawName string, props map[string]any, slots map[string]string, defaultSlot string, parentScope *bladeScope) (string, error) {
	cleanName := strings.TrimSpace(rawName)
	cleanName = strings.TrimPrefix(cleanName, "x-")
	cleanName = strings.TrimPrefix(cleanName, "x:")
	if cleanName == "live" || cleanName == "livewire" {
		if n, ok := props["name"]; ok && strings.TrimSpace(fmt.Sprint(n)) != "" {
			return env.mountLiveComponent(fmt.Sprint(n), props)
		}
	}
	if cleanName == "live-query" || cleanName == "livewire-query" || cleanName == "live:query" || cleanName == "live.query" {
		return env.mountLiveComponent("live-query", props)
	}
	if cleanName == "presence" || cleanName == "live-presence" || cleanName == "live:presence" || cleanName == "live.presence" {
		if strings.TrimSpace(defaultSlot) != "" && props["template"] == nil && props["view"] == nil {
			props["template"] = strings.TrimSpace(defaultSlot)
		}
		return env.mountLiveComponent("presence", props)
	}
	if cleanName == "crdt" || cleanName == "live-crdt" || cleanName == "live:crdt" || cleanName == "live.crdt" {
		if strings.TrimSpace(defaultSlot) != "" && props["template"] == nil && props["view"] == nil {
			props["template"] = strings.TrimSpace(defaultSlot)
		}
		return env.mountLiveComponent("crdt", props)
	}
	if strings.HasPrefix(cleanName, "live:") || strings.HasPrefix(cleanName, "live.") {
		liveName := strings.TrimPrefix(strings.TrimPrefix(cleanName, "live:"), "live.")
		return env.mountLiveComponent(liveName, props)
	}
	if cleanName == "dev-toolbar" || cleanName == "rawgo-dev-toolbar" || cleanName == "inspector-toolbar" || cleanName == "devtoolbar" {
		if env.engine != nil {
			return env.engine.RenderDevToolbar(props), nil
		}
		return "", nil
	}
	if cleanName == "markdown" {
		hasCustomMarkdownComp := false
		if env.engine != nil {
			if _, ok := env.lookupBladeView("components/markdown"); ok {
				hasCustomMarkdownComp = true
			}
		}
		if !hasCustomMarkdownComp {
			trusted := parseMarkdownBoolProp(props["trusted"])
			plain := parseMarkdownBoolProp(props["plain"])
			if strings.TrimSpace(defaultSlot) == "" {
				if contentProp, hasContent := props["content"]; hasContent && contentProp != nil {
					contentStr := formatPortableString(contentProp)
					if plain {
						return bladeEscapeString(RenderMarkdownText(contentStr)), nil
					}
					return RenderMarkdownHTML(contentStr, MarkdownOptions{Trusted: trusted})
				}
			}
			return env.renderBladeMarkdownBody(defaultSlot, trusted, plain, parentScope)
		}
	}
	if cleanName == "theme-layout" {
		if _, ok := env.lookupBladeView("components/theme-layout"); !ok {
			if themeLayoutSrc, hasTheme := env.lookupBladeView("layouts/theme"); hasTheme {
				subEnv := &bladeRenderEnv{
					engine:   env.engine,
					opts:     env.opts,
					sections: make(map[string]string, len(slots)+2),
					stacks:   env.stacks,
					onceSet:  env.onceSet,
					macros:   env.macros,
				}
				subEnv.sections["content"] = defaultSlot
				for k, v := range slots {
					subEnv.sections[k] = v
				}
				subScope := newBladeScope(parentScope, props)
				subEnv.extendsName = "layouts/theme"
				_ = themeLayoutSrc
				return subEnv.evalExtendsChain(defaultSlot, false, subScope)
			}
		}
	}
	nsPrefix := ""
	targetComp := cleanName
	if ns, rest, hasNS := splitViewNamespace(cleanName); hasNS {
		nsPrefix = strings.ToLower(strings.TrimSpace(ns)) + "::"
		targetComp = rest
	}
	slashName := targetComp
	if strings.IndexByte(slashName, '.') != -1 || strings.IndexByte(slashName, ':') != -1 {
		slashName = strings.ReplaceAll(strings.ReplaceAll(targetComp, ".", "/"), ":", "/")
	}
	bareName := strings.TrimPrefix(slashName, "components/")

	var compSrc string
	var found bool
	if src, ok := env.lookupBladeView(nsPrefix + "components/" + bareName); ok {
		compSrc, found = src, true
	} else if src, ok := env.lookupBladeView(nsPrefix + "components." + strings.ReplaceAll(bareName, "/", ".")); ok {
		compSrc, found = src, true
	} else if src, ok := env.lookupBladeView(nsPrefix + bareName); ok {
		compSrc, found = src, true
	} else if bareName != cleanName {
		if src, ok := env.lookupBladeView(cleanName); ok {
			compSrc, found = src, true
		}
	}
	if !found {
		return "", nil
	}

	needsAttrBag := strings.Contains(compSrc, "attributes") || strings.Contains(compSrc, "@props")
	var attrBag *AttributesBag
	if needsAttrBag {
		attrBag = NewAttributesBag(props)
	}
	slotsBag := NewSlotsBag(slots)
	slotHTML := SafeHTML(defaultSlot)

	compScope := newBladeScopeWithHint(parentScope, len(props)+len(slots)*2+4)
	for k, v := range props {
		compScope.setLocal(k, v)
	}
	if needsAttrBag {
		compScope.vars["attributes"] = attrBag
	}
	compScope.vars["slot"] = slotHTML
	compScope.vars["slots"] = slotsBag

	for k, v := range slots {
		trimmed := strings.TrimSpace(v)
		safe := SafeHTML(trimmed)
		compScope.setLocal(k, safe)
		capKey := bladeCapitalize(k)
		if capKey != "" {
			has := trimmed != ""
			compScope.setLocal("has"+capKey, has)
		}
	}

	ast := env.parseBlade(compSrc)
	var buf strings.Builder
	buf.Grow(len(compSrc) + len(defaultSlot) + 64)
	if err := env.evalNodes(ast.Children, compScope, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (env *bladeRenderEnv) evalDirectiveNode(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	switch node.Name {
	case "extends":
		val, _ := env.evalExpr(node.Args, scope)
		env.extendsName = strings.TrimSpace(fmt.Sprint(val))
		return nil

	case "section":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		secName := fmt.Sprint(nameVal)
		var secContent string
		if len(node.Children) > 0 {
			var secBuf strings.Builder
			if err := env.evalNodes(node.Children, scope, &secBuf); err != nil {
				return err
			}
			secContent = secBuf.String()
		} else if len(parts) >= 2 {
			inlineVal, _ := env.evalExpr(parts[1], scope)
			secContent = bladeEscapeString(inlineVal)
		}

		if env.sections == nil {
			env.sections = make(map[string]string, 4)
		}
		if env.fragments == nil {
			env.fragments = make(map[string]string, 4)
		}
		mode := strings.ToLower(node.Closer)
		if mode == "append" {
			env.sections[secName] = env.sections[secName] + secContent
		} else {
			env.sections[secName] = secContent
		}
		env.fragments[secName] = env.sections[secName]

		if mode == "show" {
			resolved := env.resolveSectionOrYield(secName, secContent, scope)
			buf.WriteString(resolved)
		}
		return nil

	case "yield":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		secName := fmt.Sprint(nameVal)
		defStr := ""
		if len(parts) >= 2 {
			defVal, _ := env.evalExpr(parts[1], scope)
			defStr = bladeRawString(defVal)
		}
		parentSec := env.sections[secName]
		if parentSec == "" {
			parentSec = defStr
		}
		buf.WriteString(env.resolveSectionOrYield(secName, parentSec, scope))
		return nil

	case "parent":
		buf.WriteString(bladeParentToken)
		return nil

	case "hasSection":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		secName := fmt.Sprint(nameVal)
		if env.hasSection(secName, scope) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return nil

	case "sectionMissing":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		secName := fmt.Sprint(nameVal)
		if !env.hasSection(secName, scope) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return nil

	case "push":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		stackName := fmt.Sprint(nameVal)
		var pBuf strings.Builder
		if err := env.evalNodes(node.Children, scope, &pBuf); err != nil {
			return err
		}
		if env.stacks == nil {
			env.stacks = make(map[string][]string, 2)
		}
		env.stacks[stackName] = append(env.stacks[stackName], pBuf.String())
		return nil

	case "prepend":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		stackName := fmt.Sprint(nameVal)
		var pBuf strings.Builder
		if err := env.evalNodes(node.Children, scope, &pBuf); err != nil {
			return err
		}
		if env.stacks == nil {
			env.stacks = make(map[string][]string, 2)
		}
		env.stacks[stackName] = append([]string{pBuf.String()}, env.stacks[stackName]...)
		return nil

	case "stack":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		stackName := fmt.Sprint(nameVal)
		items := env.stacks[stackName]
		if len(items) > 0 {
			buf.WriteString(strings.Join(items, ""))
		} else if len(parts) >= 2 {
			defVal, _ := env.evalExpr(parts[1], scope)
			buf.WriteString(bladeRawString(defVal))
		}
		return nil

	case "include", "includeIf":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		viewVal, _ := env.evalExpr(parts[0], scope)
		viewName := fmt.Sprint(viewVal)
		extra := make(map[string]any)
		if len(parts) >= 2 {
			if m, err := env.evalExpr(parts[1], scope); err == nil {
				if mp, ok := m.(map[string]any); ok {
					extra = mp
				}
			}
		}
		out, _ := env.includeView(viewName, extra, scope)
		buf.WriteString(out)
		return nil

	case "includeWhen", "includeUnless":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) < 2 {
			return nil
		}
		condVal, _ := env.evalExpr(parts[0], scope)
		truthy := bladeIsTruthy(condVal)
		if (node.Name == "includeWhen" && !truthy) || (node.Name == "includeUnless" && truthy) {
			return nil
		}
		viewVal, _ := env.evalExpr(parts[1], scope)
		viewName := fmt.Sprint(viewVal)
		extra := make(map[string]any)
		if len(parts) >= 3 {
			if m, err := env.evalExpr(parts[2], scope); err == nil {
				if mp, ok := m.(map[string]any); ok {
					extra = mp
				}
			}
		}
		out, _ := env.includeView(viewName, extra, scope)
		buf.WriteString(out)
		return nil

	case "includeFirst":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		listVal, _ := env.evalExpr(parts[0], scope)
		extra := make(map[string]any)
		if len(parts) >= 2 {
			if m, err := env.evalExpr(parts[1], scope); err == nil {
				if mp, ok := m.(map[string]any); ok {
					extra = mp
				}
			}
		}
		entries := bladeToEntries(listVal)
		for _, entry := range entries {
			vName := fmt.Sprint(entry.Val)
			if _, ok := env.lookupBladeView(vName); ok {
				out, _ := env.includeView(vName, extra, scope)
				buf.WriteString(out)
				break
			}
		}
		return nil

	case "each":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) < 3 {
			return nil
		}
		viewVal, _ := env.evalExpr(parts[0], scope)
		viewName := fmt.Sprint(viewVal)
		itemsVal, _ := env.evalExpr(parts[1], scope)
		asVal, _ := env.evalExpr(parts[2], scope)
		asVar := strings.TrimPrefix(fmt.Sprint(asVal), "$")
		emptyView := ""
		if len(parts) >= 4 {
			ev, _ := env.evalExpr(parts[3], scope)
			emptyView = fmt.Sprint(ev)
		}
		entries := bladeToEntries(itemsVal)
		if len(entries) == 0 {
			if emptyView != "" {
				out, _ := env.includeView(emptyView, nil, scope)
				buf.WriteString(out)
			}
			return nil
		}
		for _, entry := range entries {
			out, _ := env.includeView(viewName, map[string]any{
				asVar: entry.Val,
				"key": entry.Key,
			}, scope)
			buf.WriteString(out)
		}
		return nil

	case "if":
		for _, branch := range node.Branches {
			if branch.IsElse {
				return env.evalNodes(branch.Children, scope, buf)
			}
			val, _ := env.evalExpr(branch.Condition, scope)
			if bladeIsTruthy(val) {
				return env.evalNodes(branch.Children, scope, buf)
			}
		}
		return nil

	case "unless":
		val, _ := env.evalExpr(node.Args, scope)
		if !bladeIsTruthy(val) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "isset":
		val, _ := env.evalExpr(node.Args, scope)
		if val != nil {
			return env.evalNodes(node.Children, scope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "empty":
		val, _ := env.evalExpr(node.Args, scope)
		if bladeIsEmpty(val) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "auth":
		u, _ := scope.get("user")
		if !bladeIsEmpty(u) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "guest":
		u, _ := scope.get("user")
		if bladeIsEmpty(u) {
			return env.evalNodes(node.Children, scope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "switch":
		switchVal, _ := env.evalExpr(node.Args, scope)
		for _, c := range node.Cases {
			if c.IsDefault {
				err := env.evalNodes(c.Children, scope, buf)
				if errors.Is(err, errBladeBreak) {
					return nil
				}
				return err
			}
			caseVal, _ := env.evalExpr(c.Value, scope)
			if bladeEqual(switchVal, caseVal) {
				err := env.evalNodes(c.Children, scope, buf)
				if errors.Is(err, errBladeBreak) {
					return nil
				}
				return err
			}
		}
		return nil

	case "foreach":
		return env.evalForeach(node, scope, buf, false)

	case "forelse":
		return env.evalForeach(node, scope, buf, true)

	case "for":
		return env.evalFor(node, scope, buf)

	case "while":
		maxIter := 10000
		for i := 0; i < maxIter; i++ {
			condVal, _ := env.evalExpr(node.Args, scope)
			if !bladeIsTruthy(condVal) {
				break
			}
			err := env.evalNodes(node.Children, scope, buf)
			if errors.Is(err, errBladeBreak) {
				break
			}
			if errors.Is(err, errBladeContinue) {
				continue
			}
			if err != nil {
				return err
			}
		}
		return nil

	case "break":
		if node.HasArgs && strings.TrimSpace(node.Args) != "" {
			v, _ := env.evalExpr(node.Args, scope)
			if !bladeIsTruthy(v) {
				return nil
			}
		}
		return errBladeBreak

	case "continue":
		if node.HasArgs && strings.TrimSpace(node.Args) != "" {
			v, _ := env.evalExpr(node.Args, scope)
			if !bladeIsTruthy(v) {
				return nil
			}
		}
		return errBladeContinue

	case "csrf":
		tok := env.csrfToken(scope)
		escaped := template.HTMLEscapeString(tok)
		buf.WriteString(`<input type="hidden" name="_csrf" value="` + escaped + `">`)
		return nil

	case "method":
		val, _ := env.evalExpr(node.Args, scope)
		m := strings.ToUpper(strings.TrimSpace(fmt.Sprint(val)))
		escaped := template.HTMLEscapeString(m)
		buf.WriteString(`<input type="hidden" name="_method" value="` + escaped + `">`)
		return nil

	case "error":
		fieldVal, _ := env.evalExpr(node.Args, scope)
		field := fmt.Sprint(fieldVal)
		if msg, ok := env.fieldError(field, scope); ok {
			errScope := newBladeScope(scope, map[string]any{
				"message":  msg,
				"$message": msg,
			})
			return env.evalNodes(node.Children, errScope, buf)
		}
		return env.evalNodes(node.EmptyChildren, scope, buf)

	case "class":
		cls := env.evalOrderedClassExpr(node.Args, scope)
		if cls != "" {
			buf.WriteString(` class="` + bladeEscapeString(cls) + `"`)
		}
		return nil

	case "style":
		st := env.evalOrderedStyleExpr(node.Args, scope)
		if st != "" {
			buf.WriteString(` style="` + bladeEscapeString(st) + `"`)
		}
		return nil

	case "checked", "selected", "disabled", "readonly", "required":
		val, _ := env.evalExpr(node.Args, scope)
		if bladeIsTruthy(val) {
			buf.WriteString(" " + node.Name)
		}
		return nil

	case "json", "js":
		parts := splitTopLevelCSV(node.Args)
		expr := "null"
		if len(parts) > 0 {
			expr = parts[0]
		}
		val, _ := env.evalExpr(expr, scope)
		buf.WriteString(bladeSafeJSON(val))
		return nil

	case "jsondd":
		val, _ := env.evalExpr(node.Args, scope)
		buf.WriteString("<pre>" + bladeSafeJSON(val) + "</pre>")
		return nil

	case "props":
		pairs := parseBladePropsPairs(node.Args)
		var attrBag *AttributesBag
		if ab, ok := scope.get("$attributes"); ok {
			attrBag, _ = ab.(*AttributesBag)
		}
		for _, p := range pairs {
			key := p.KeyExpr
			if !p.StaticKey {
				kv, _ := env.evalExpr(p.KeyExpr, scope)
				key = fmt.Sprint(kv)
			}
			defVal, _ := env.evalExpr(p.ValExpr, scope)
			if existing, ok := scope.get(key); !ok || existing == nil {
				scope.setLocal(key, defVal)
			}
			if attrBag != nil {
				attrBag.Forget(key)
			}
		}
		return nil

	case "component":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		compName := fmt.Sprint(nameVal)
		props := make(map[string]any)
		if len(parts) >= 2 {
			if m, err := env.evalExpr(parts[1], scope); err == nil {
				if mp, ok := m.(map[string]any); ok {
					props = mp
				}
			}
		}
		slots := make(map[string]string)
		var defaultChildren []*BladeNode
		for _, child := range node.Children {
			if child.Type == NodeDirective && child.Name == "slot" {
				sParts := splitTopLevelCSV(child.Args)
				sName := "slot"
				if len(sParts) > 0 {
					sv, _ := env.evalExpr(sParts[0], scope)
					sName = fmt.Sprint(sv)
				}
				var sBuf strings.Builder
				if err := env.evalNodes(child.Children, scope, &sBuf); err != nil {
					return err
				}
				slots[sName] = strings.TrimSpace(sBuf.String())
			} else {
				defaultChildren = append(defaultChildren, child)
			}
		}
		var defBuf strings.Builder
		if err := env.evalNodes(defaultChildren, scope, &defBuf); err != nil {
			return err
		}
		rendered, err := env.renderComponent(compName, props, slots, strings.TrimSpace(defBuf.String()), scope)
		if err != nil {
			return err
		}
		buf.WriteString(rendered)
		return nil

	case "hasslot", "slotexists":
		nameVal, _ := env.evalExpr(node.Args, scope)
		slotName := fmt.Sprint(nameVal)
		if sb, ok := scope.get("$slots"); ok {
			if slotsBag, ok := sb.(*SlotsBag); ok && slotsBag.Has(slotName) {
				return env.evalNodes(node.Children, scope, buf)
			}
		}
		return nil

	case "unlessslot":
		nameVal, _ := env.evalExpr(node.Args, scope)
		slotName := fmt.Sprint(nameVal)
		has := false
		if sb, ok := scope.get("$slots"); ok {
			if slotsBag, ok := sb.(*SlotsBag); ok && slotsBag.Has(slotName) {
				has = true
			}
		}
		if !has {
			return env.evalNodes(node.Children, scope, buf)
		}
		return nil

	case "hasanyslot":
		if sb, ok := scope.get("$slots"); ok {
			if slotsBag, ok := sb.(*SlotsBag); ok && slotsBag.Any() {
				return env.evalNodes(node.Children, scope, buf)
			}
		}
		return nil

	case "slotdefault":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) < 2 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		slotName := fmt.Sprint(nameVal)
		has := false
		if sb, ok := scope.get("$slots"); ok {
			if slotsBag, ok := sb.(*SlotsBag); ok && slotsBag.Has(slotName) {
				has = true
			}
		}
		if !has {
			defVal, _ := env.evalExpr(parts[1], scope)
			buf.WriteString(bladeRawString(defVal))
		}
		return nil

	case "once":
		var onceBuf strings.Builder
		if err := env.evalNodes(node.Children, scope, &onceBuf); err != nil {
			return err
		}
		content := onceBuf.String()
		key := content
		if strings.TrimSpace(node.Args) != "" {
			kv, _ := env.evalExpr(node.Args, scope)
			key = fmt.Sprint(kv)
		}
		if !env.onceSet[key] {
			if env.onceSet == nil {
				env.onceSet = make(map[string]bool, 4)
			}
			env.onceSet[key] = true
			buf.WriteString(content)
		}
		return nil

	case "macro":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		name := strings.Trim(parts[0], `'"()$ `)
		var params []string
		for _, p := range parts[1:] {
			clean := strings.TrimPrefix(strings.Trim(p, `'" `), "$")
			if clean != "" {
				params = append(params, clean)
			}
		}
		if env.macros == nil {
			env.macros = make(map[string]bladeMacro, 2)
		}
		env.macros[name] = bladeMacro{
			Params:   params,
			Children: node.Children,
		}
		return nil

	case "call":
		out, err := env.evalCallDirective(node.Args, scope)
		if err != nil {
			return err
		}
		buf.WriteString(out)
		return nil

	case "island":
		parts := splitTopLevelCSV(node.Args)
		idStr := ""
		if len(parts) > 0 {
			iv, _ := env.evalExpr(parts[0], scope)
			idStr = fmt.Sprint(iv)
		}
		buf.WriteString(`<div data-rn-island="` + bladeEscapeString(idStr) + `">`)
		if err := env.evalNodes(node.Children, scope, buf); err != nil {
			return err
		}
		buf.WriteString(`</div>`)
		return nil

	case "islandfallback":
		val, _ := env.evalExpr(node.Args, scope)
		buf.WriteString(bladeRawString(val))
		return nil

	case "verbatim":
		for _, child := range node.Children {
			buf.WriteString(child.Value)
		}
		return nil

	case "docscode":
		var raw strings.Builder
		for _, child := range node.Children {
			raw.WriteString(child.Value)
		}
		buf.WriteString("<pre><code>" + bladeEscapeString(raw.String()) + "</code></pre>")
		return nil

	case "markdown":
		if node.HasArgs && len(node.Children) == 0 && node.Closer == "" {
			parts := splitTopLevelCSV(node.Args)
			if len(parts) == 0 {
				return nil
			}
			val, _ := env.evalExpr(parts[0], scope)
			trusted := false
			if len(parts) >= 2 {
				tv, _ := env.evalExpr(parts[1], scope)
				trusted = parseMarkdownBoolProp(tv)
			}
			rendered, err := RenderMarkdownHTML(formatPortableString(val), MarkdownOptions{Trusted: trusted})
			if err != nil {
				return err
			}
			buf.WriteString(rendered)
			return nil
		}
		trusted := false
		plain := false
		if node.HasArgs && strings.TrimSpace(node.Args) != "" {
			argVal, _ := env.evalExpr(node.Args, scope)
			if mp, ok := argVal.(map[string]any); ok {
				trusted = parseMarkdownBoolProp(mp["trusted"])
				plain = parseMarkdownBoolProp(mp["plain"])
			} else {
				trusted = parseMarkdownBoolProp(argVal)
			}
		}
		var raw strings.Builder
		for _, child := range node.Children {
			raw.WriteString(child.Value)
		}
		rendered, err := env.renderBladeMarkdownBody(raw.String(), trusted, plain, scope)
		if err != nil {
			return err
		}
		buf.WriteString(rendered)
		return nil

	case "php", "do":
		if node.HasArgs && strings.TrimSpace(node.Args) != "" {
			_, _ = env.evalStatements(node.Args, scope)
			return nil
		}
		var code strings.Builder
		for _, child := range node.Children {
			code.WriteString(child.Value)
		}
		_, _ = env.evalStatements(code.String(), scope)
		return nil

	case "reactiveImportMap":
		prefix := "/reactive"
		if strings.TrimSpace(node.Args) != "" {
			pv, _ := env.evalExpr(node.Args, scope)
			if s := strings.TrimSpace(fmt.Sprint(pv)); s != "" {
				prefix = s
			}
		}
		buf.WriteString(injectScriptNonce(string(ReactiveImportMap(prefix)), env.cspNonce(scope)))
		return nil

	case "frontendImportMap":
		prefix := "/_frontend"
		if strings.TrimSpace(node.Args) != "" {
			pv, _ := env.evalExpr(node.Args, scope)
			if s := strings.TrimSpace(fmt.Sprint(pv)); s != "" {
				prefix = s
			}
		}
		buf.WriteString(injectScriptNonce(string(FrontendImportMap(prefix)), env.cspNonce(scope)))
		return nil

	case "reactiveState":
		parts := splitTopLevelCSV(node.Args)
		var stateMap, sigMap map[string]any
		if len(parts) >= 1 {
			if v, err := env.evalExpr(parts[0], scope); err == nil {
				stateMap = toStringAnyMap(v)
			}
		}
		if len(parts) >= 2 {
			if v, err := env.evalExpr(parts[1], scope); err == nil {
				sigMap = toStringAnyMap(v)
			}
		}
		script, err := ReactiveStateScript(stateMap, sigMap, nil, "rawgo-v1")
		if err == nil {
			buf.WriteString(injectScriptNonce(string(script), env.cspNonce(scope)))
		}
		return nil

	case "live", "livewire":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		nameVal, _ := env.evalExpr(parts[0], scope)
		compName := fmt.Sprint(nameVal)
		props := make(map[string]any)
		if len(parts) >= 2 {
			if m, err := env.evalExpr(parts[1], scope); err == nil {
				if mp := toStringAnyMap(m); mp != nil {
					props = mp
				}
			}
		}
		mounted, err := env.mountLiveComponent(compName, props)
		if err != nil {
			return err
		}
		buf.WriteString(mounted)
		return nil

	case "liveQuery", "livewireQuery":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		props := make(map[string]any)
		firstVal, _ := env.evalExpr(parts[0], scope)
		if len(parts) == 1 {
			if mp := toStringAnyMap(firstVal); mp != nil {
				props = mp
			} else {
				props["view"] = fmt.Sprint(firstVal)
			}
		} else {
			if m, err := env.evalExpr(parts[1], scope); err == nil {
				if mp := toStringAnyMap(m); mp != nil {
					for k, v := range mp {
						props[k] = v
					}
				}
			}
			props["view"] = fmt.Sprint(firstVal)
		}
		mounted, err := env.mountLiveComponent("live-query", props)
		if err != nil {
			return err
		}
		buf.WriteString(mounted)
		return nil

	case "presence", "livePresence":
		parts := splitTopLevelCSV(node.Args)
		props := make(map[string]any)
		if len(parts) >= 1 {
			firstVal, _ := env.evalExpr(parts[0], scope)
			if mp := toStringAnyMap(firstVal); mp != nil {
				for k, v := range mp {
					props[k] = v
				}
			} else if s := strings.TrimSpace(fmt.Sprint(firstVal)); s != "" {
				props["channel"] = s
			}
		}
		if len(parts) >= 2 {
			secondVal, _ := env.evalExpr(parts[1], scope)
			if mp := toStringAnyMap(secondVal); mp != nil {
				for k, v := range mp {
					props[k] = v
				}
			} else if s := strings.TrimSpace(fmt.Sprint(secondVal)); s != "" {
				props["view"] = s
			}
		}
		if len(parts) >= 3 {
			thirdVal, _ := env.evalExpr(parts[2], scope)
			if mp := toStringAnyMap(thirdVal); mp != nil {
				for k, v := range mp {
					props[k] = v
				}
			}
		}
		if len(node.Children) > 0 {
			var rawTpl strings.Builder
			for _, child := range node.Children {
				rawTpl.WriteString(child.Value)
			}
			if trimmed := strings.TrimSpace(rawTpl.String()); trimmed != "" {
				props["template"] = trimmed
			}
		}
		mounted, err := env.mountLiveComponent("presence", props)
		if err != nil {
			return err
		}
		buf.WriteString(mounted)
		return nil

	case "crdt", "liveCrdt":
		parts := splitTopLevelCSV(node.Args)
		props := make(map[string]any)
		if len(parts) == 1 {
			firstVal, _ := env.evalExpr(parts[0], scope)
			if mp := toStringAnyMap(firstVal); mp != nil {
				for k, v := range mp {
					props[k] = v
				}
			} else if s := strings.TrimSpace(fmt.Sprint(firstVal)); s != "" {
				props["channel"] = s
			}
		} else if len(parts) >= 2 {
			firstVal, _ := env.evalExpr(parts[0], scope)
			if s := strings.TrimSpace(fmt.Sprint(firstVal)); s != "" {
				props["channel"] = s
			}
			secondVal, _ := env.evalExpr(parts[1], scope)
			if mp := toStringAnyMap(secondVal); mp != nil {
				for k, v := range mp {
					props[k] = v
				}
			} else if s := strings.TrimSpace(fmt.Sprint(secondVal)); s != "" {
				props["doc"] = s
			}
			if len(parts) >= 3 {
				thirdVal, _ := env.evalExpr(parts[2], scope)
				if mp := toStringAnyMap(thirdVal); mp != nil {
					for k, v := range mp {
						props[k] = v
					}
				} else if s := strings.TrimSpace(fmt.Sprint(thirdVal)); s != "" {
					props["view"] = s
				}
			}
			if len(parts) >= 4 {
				fourthVal, _ := env.evalExpr(parts[3], scope)
				if mp := toStringAnyMap(fourthVal); mp != nil {
					for k, v := range mp {
						props[k] = v
					}
				}
			}
		}
		if len(node.Children) > 0 {
			var rawTpl strings.Builder
			for _, child := range node.Children {
				rawTpl.WriteString(child.Value)
			}
			if trimmed := strings.TrimSpace(rawTpl.String()); trimmed != "" {
				props["template"] = trimmed
			}
		}
		mounted, err := env.mountLiveComponent("crdt", props)
		if err != nil {
			return err
		}
		buf.WriteString(mounted)
		return nil

	case "liveScripts", "rawgoLiveScripts":
		if env.engine != nil && env.engine.assets != nil {
			tag := `<script type="module" src="` + env.engine.assets.Path("rawgo-reactive.js") + `" defer></script>`
			buf.WriteString(injectScriptNonce(tag, env.cspNonce(scope)))
		}
		return nil

	case "nonce", "cspNonce":
		if n := env.cspNonce(scope); n != "" {
			buf.WriteString(`nonce="` + bladeEscapeString(n) + `"`)
		}
		return nil

	case "entangle":
		parts := splitTopLevelCSV(node.Args)
		if len(parts) == 0 {
			return nil
		}
		fv, _ := env.evalExpr(parts[0], scope)
		field := strings.TrimSpace(fmt.Sprint(fv))
		if field == "" {
			return nil
		}
		isLive := false
		if len(parts) >= 2 {
			lv, _ := env.evalExpr(parts[1], scope)
			isLive = bladeIsTruthy(lv)
		}
		esc := template.HTMLEscapeString(field)
		attrName := "raw:entangle"
		if isLive {
			attrName = "raw:entangle.live"
		}
		buf.WriteString(attrName + `="` + esc + `" data-rn-signal="` + esc + `"`)
		return nil

	case "fragment":
		parts := splitTopLevelCSV(node.Args)
		fragName := ""
		if len(parts) > 0 {
			fv, _ := env.evalExpr(parts[0], scope)
			fragName = fmt.Sprint(fv)
		}
		var fragBuf strings.Builder
		if err := env.evalNodes(node.Children, scope, &fragBuf); err != nil {
			return err
		}
		content := fragBuf.String()
		if fragName != "" {
			if env.fragments == nil {
				env.fragments = make(map[string]string, 4)
			}
			env.fragments[fragName] = content
		}
		buf.WriteString(content)
		return nil

	case "persist":
		parts := splitTopLevelCSV(node.Args)
		persistKey := "default"
		if len(parts) > 0 {
			pv, _ := env.evalExpr(parts[0], scope)
			if s := strings.TrimSpace(fmt.Sprint(pv)); s != "" {
				persistKey = s
			}
		}
		escKey := bladeEscapeString(persistKey)
		domID := "raw-persist-" + escKey
		buf.WriteString(`<div id="` + domID + `" data-rn-key="` + domID + `" data-rn-permanent="` + escKey + `" raw:permanent="` + escKey + `">`)
		if err := env.evalNodes(node.Children, scope, buf); err != nil {
			return err
		}
		buf.WriteString(`</div>`)
		return nil

	case "sdspa", "spa":
		wsPath := "/ws/live"
		if strings.TrimSpace(node.Args) != "" {
			wv, _ := env.evalExpr(node.Args, scope)
			if s := strings.TrimSpace(fmt.Sprint(wv)); s != "" {
				wsPath = s
			}
		}
		buf.WriteString(`data-raw-spa="true" data-rawgo-live-ws="` + bladeEscapeString(wsPath) + `"`)
		return nil

	case "spaOutlet", "outlet":
		name := "main"
		if strings.TrimSpace(node.Args) != "" {
			nv, _ := env.evalExpr(node.Args, scope)
			if s := strings.TrimSpace(fmt.Sprint(nv)); s != "" {
				name = s
			}
		}
		escName := bladeEscapeString(name)
		buf.WriteString(`data-raw-spa-outlet="` + escName + `"`)
		return nil

	case "navigate":
		mode := ""
		if strings.TrimSpace(node.Args) != "" {
			mv, _ := env.evalExpr(node.Args, scope)
			mode = strings.ToLower(strings.TrimSpace(fmt.Sprint(mv)))
		}
		switch mode {
		case "hover", "prefetch":
			buf.WriteString(`raw:navigate.hover`)
		case "replace":
			buf.WriteString(`raw:navigate.replace`)
		default:
			buf.WriteString(`raw:navigate`)
		}
		return nil

	case "prefetch":
		buf.WriteString(`raw:prefetch`)
		return nil

	case "devtoolbar", "devToolbar", "rawgoDevToolbar", "inspectorToolbar":
		var props map[string]any
		if strings.TrimSpace(node.Args) != "" {
			if v, err := env.evalExpr(node.Args, scope); err == nil {
				props = toStringAnyMap(v)
			}
		}
		if env.engine != nil {
			buf.WriteString(env.engine.RenderDevToolbar(props))
		}
		return nil

	default:
		if env.opts != nil && len(env.opts.ExtraDirectives) > 0 {
			if extraFn, ok := env.opts.ExtraDirectives[node.Name]; ok && extraFn != nil {
				out, err := extraFn(node.Args, func(expr string) (any, error) {
					return env.evalExpr(expr, scope)
				})
				if err != nil {
					return err
				}
				buf.WriteString(out)
				return nil
			}
		}
		if customFn, ok := env.engine.lookupDirective(node.Name); ok {
			out, err := customFn(node.Args, func(expr string) (any, error) {
				return env.evalExpr(expr, scope)
			})
			if err != nil {
				return err
			}
			buf.WriteString(out)
			return nil
		}
		return nil
	}
}

func (env *bladeRenderEnv) resolveSectionOrYield(secName, parentContent string, scope *bladeScope) string {
	var childContent string
	hasChild := false
	if cs, ok := scope.get("__child_sections__"); ok {
		if m, ok := cs.(map[string]string); ok {
			if v, exists := m[secName]; exists && v != "" {
				childContent = v
				hasChild = true
			}
		}
	}
	if !hasChild {
		return parentContent
	}
	if strings.Contains(childContent, bladeParentToken) {
		return strings.ReplaceAll(childContent, bladeParentToken, parentContent)
	}
	return childContent
}

func (env *bladeRenderEnv) hasSection(secName string, scope *bladeScope) bool {
	if cs, ok := scope.get("__child_sections__"); ok {
		if m, ok := cs.(map[string]string); ok {
			if strings.TrimSpace(m[secName]) != "" {
				return true
			}
		}
	}
	return strings.TrimSpace(env.sections[secName]) != ""
}

func (env *bladeRenderEnv) includeView(viewName string, extra map[string]any, parentScope *bladeScope) (string, error) {
	src, ok := env.lookupBladeView(viewName)
	if !ok {
		return "", ErrTemplateNotFound
	}
	childScope := newBladeScope(parentScope, extra)
	ast := env.parseBlade(src)
	var buf strings.Builder
	if err := env.evalNodes(ast.Children, childScope, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// isInsideURLAttributeStart reports whether written HTML ends right at the start of an open
// URL-bearing attribute value (e.g. `<a href="`, `<img src='`, `<form action=`), so interpolated
// user strings cannot inject javascript:, vbscript:, or unsafe data: schemes.
func isInsideURLAttributeStart(written string) bool {
	n := len(written)
	if n < 6 {
		return false
	}
	// Fast check: must be inside an unclosed '<...' tag
	ltIdx := strings.LastIndexByte(written, '<')
	if ltIdx < 0 {
		return false
	}
	if strings.IndexByte(written[ltIdx:], '>') >= 0 {
		return false
	}
	pos := n - 1
	if written[pos] == '"' || written[pos] == '\'' {
		pos--
	}
	for pos >= ltIdx && (written[pos] == ' ' || written[pos] == '\t' || written[pos] == '\n' || written[pos] == '\r') {
		pos--
	}
	if pos < ltIdx || written[pos] != '=' {
		return false
	}
	pos--
	for pos >= ltIdx && (written[pos] == ' ' || written[pos] == '\t' || written[pos] == '\n' || written[pos] == '\r') {
		pos--
	}
	nameEnd := pos + 1
	for pos >= ltIdx {
		c := written[pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == ':' || c == '_' {
			pos--
			continue
		}
		break
	}
	if pos < ltIdx {
		return false
	}
	prev := written[pos]
	if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' && prev != '"' && prev != '\'' {
		return false
	}
	attrName := strings.ToLower(written[pos+1 : nameEnd])
	switch attrName {
	case "href", "src", "action", "formaction", "xlink:href", "poster":
		return true
	default:
		return false
	}
}

func sanitizeBladeAttrURL(raw string) string {
	var cleaned strings.Builder
	cleaned.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b <= 0x20 || b == 0x7f {
			continue
		}
		cleaned.WriteByte(b)
	}
	norm := strings.ToLower(cleaned.String())
	if strings.HasPrefix(norm, "javascript:") || strings.HasPrefix(norm, "vbscript:") {
		return "#"
	}
	if strings.HasPrefix(norm, "data:") {
		if strings.HasPrefix(norm, "data:image/png;base64,") ||
			strings.HasPrefix(norm, "data:image/jpeg;base64,") ||
			strings.HasPrefix(norm, "data:image/gif;base64,") ||
			strings.HasPrefix(norm, "data:image/webp;base64,") {
			return raw
		}
		return "#"
	}
	return raw
}

type bladeEntry struct {
	Key any
	Val any
}

func (env *bladeRenderEnv) evalForeach(node *BladeNode, scope *bladeScope, buf *strings.Builder, isForelse bool) error {
	spec := node.foreachSpec
	if spec == nil {
		spec = preParseForeachSpec(node.Args)
		if spec == nil {
			return nil
		}
	}
	collExpr, keyVar, valVar := spec.collExpr, spec.keyVar, spec.valVar

	collVal, _ := env.evalExpr(collExpr, scope)
	if collVal == nil {
		if isForelse {
			return env.evalNodes(node.EmptyChildren, scope, buf)
		}
		return nil
	}

	var (
		sliceMaps []map[string]any
		sliceAny  []any
		sliceStr  []string
		entries   []bladeEntry
		total     int
		sliceMode int // 1: []map[string]any, 2: []any, 3: []string, 0: entries
	)
	switch s := collVal.(type) {
	case []map[string]any:
		sliceMaps = s
		total = len(s)
		sliceMode = 1
	case []any:
		sliceAny = s
		total = len(s)
		sliceMode = 2
	case []string:
		sliceStr = s
		total = len(s)
		sliceMode = 3
	default:
		entries = bladeToEntries(collVal)
		total = len(entries)
	}

	if total == 0 {
		if isForelse {
			return env.evalNodes(node.EmptyChildren, scope, buf)
		}
		return nil
	}

	var parentLoop *LoopMeta
	if pl, ok := scope.get("loop"); ok {
		parentLoop, _ = pl.(*LoopMeta)
	}
	depth := 1
	if parentLoop != nil {
		depth = parentLoop.Depth + 1
	}

	loopMeta := &LoopMeta{
		Count:  total,
		Depth:  depth,
		Parent: parentLoop,
	}
	expectedVars := 1
	if keyVar != "" {
		expectedVars++
	}
	if valVar != "" && valVar != keyVar {
		expectedVars++
	}
	iterScope := newBladeScopeWithHint(scope, expectedVars)
	iterScope.vars["loop"] = loopMeta

	for i := 0; i < total; i++ {
		if i > 0 && len(iterScope.vars) > expectedVars {
			for k := range iterScope.vars {
				if k != "loop" && k != keyVar && k != valVar {
					delete(iterScope.vars, k)
				}
			}
		}
		loopMeta.Index = i
		loopMeta.Iteration = i + 1
		loopMeta.Remaining = total - i - 1
		loopMeta.First = i == 0
		loopMeta.Last = i == total-1
		loopMeta.Even = (i & 1) == 1
		loopMeta.Odd = (i & 1) == 0

		switch sliceMode {
		case 1:
			if keyVar != "" {
				iterScope.vars[keyVar] = i
			}
			if valVar != "" {
				iterScope.vars[valVar] = sliceMaps[i]
			}
		case 2:
			if keyVar != "" {
				iterScope.vars[keyVar] = i
			}
			if valVar != "" {
				iterScope.vars[valVar] = sliceAny[i]
			}
		case 3:
			if keyVar != "" {
				iterScope.vars[keyVar] = i
			}
			if valVar != "" {
				iterScope.vars[valVar] = sliceStr[i]
			}
		default:
			entry := entries[i]
			if keyVar != "" {
				iterScope.vars[keyVar] = entry.Key
			}
			if valVar != "" {
				iterScope.vars[valVar] = entry.Val
			}
		}

		err := env.evalNodes(node.Children, iterScope, buf)
		if err != nil {
			if err == errBladeContinue || errors.Is(err, errBladeContinue) {
				continue
			}
			if err == errBladeBreak || errors.Is(err, errBladeBreak) {
				break
			}
			return err
		}
	}
	return nil
}

func (env *bladeRenderEnv) evalFor(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	parts := strings.Split(node.Args, ";")
	if len(parts) != 3 {
		return nil
	}
	forScope := newBladeScope(scope, nil)
	_, _ = env.evalStmt(strings.TrimSpace(parts[0]), forScope)
	maxIter := 10000
	for i := 0; i < maxIter; i++ {
		condVal, _ := env.evalExpr(strings.TrimSpace(parts[1]), forScope)
		if !bladeIsTruthy(condVal) {
			break
		}
		err := env.evalNodes(node.Children, forScope, buf)
		if errors.Is(err, errBladeBreak) {
			break
		}
		if err != nil && !errors.Is(err, errBladeContinue) {
			return err
		}
		_, _ = env.evalStmt(strings.TrimSpace(parts[2]), forScope)
	}
	return nil
}

func parseMarkdownBoolProp(v any) bool {
	if v == nil {
		return false
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		s := strings.ToLower(strings.TrimSpace(b))
		if s == "" || s == "false" || s == "0" || s == "no" || s == "off" {
			return false
		}
		return true
	}
	return bladeIsTruthy(v)
}

func advancePastLiteralEscSentinels(s string, seq int) int {
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], bladeEscSentinelPrefix)
		if idx == -1 {
			break
		}
		numStart := pos + idx + len(bladeEscSentinelPrefix)
		end := strings.IndexByte(s[numStart:], '\x00')
		if end == -1 {
			break
		}
		if end > 0 && end <= 18 {
			if n, err := strconv.Atoi(s[numStart : numStart+end]); err == nil && n >= seq {
				seq = n + 1
			}
		}
		pos = numStart + end + 1
	}
	return seq
}

func (env *bladeRenderEnv) renderBladeMarkdownBody(rawBody string, trusted bool, plain bool, scope *bladeScope) (string, error) {
	var cached bladeCachedMarkdownBody
	if env != nil && env.engine != nil {
		cached = env.engine.parseMarkdownBodyCached(rawBody)
	} else {
		cached = (*Engine)(nil).parseMarkdownBodyCached(rawBody)
	}
	if cached.empty {
		return "", nil
	}

	prevEscMap := env.markdownEscMap
	if prevEscMap == nil {
		env.markdownEscSeq = 0
	}
	if strings.Contains(rawBody, bladeEscSentinelPrefix) {
		env.markdownEscSeq = advancePastLiteralEscSentinels(rawBody, env.markdownEscSeq)
	}
	escMap := make(map[string]string, 4)
	env.markdownEscMap = escMap
	var mdBuf strings.Builder
	mdBuf.Grow(len(rawBody))
	evalErr := env.evalNodes(cached.ast.Children, scope, &mdBuf)
	env.markdownEscMap = prevEscMap
	if prevEscMap == nil {
		env.markdownEscSeq = 0
	}
	if evalErr != nil {
		return "", evalErr
	}

	restored := restoreMarkdownCodeGuards(mdBuf.String(), cached.guards)
	if plain {
		doc := parseMarkdownWithPlaceholders(restored, escMap)
		var txtBuf strings.Builder
		renderBlocksTextWithEsc(&txtBuf, doc.Blocks, escMap)
		return bladeEscapeString(strings.TrimSpace(txtBuf.String())), nil
	}
	return RenderMarkdownHTML(restored, MarkdownOptions{
		Trusted:      trusted,
		bladeEscaped: escMap,
	})
}

func (env *bladeRenderEnv) evalCallDirective(args string, scope *bladeScope) (string, error) {
	trimmed := strings.TrimSpace(args)
	// Support both @call(badge('Admin')) and @call('badge', 'Admin')
	if paren := strings.IndexByte(trimmed, '('); paren > 0 && strings.HasSuffix(trimmed, ")") {
		name := strings.TrimPrefix(strings.TrimSpace(trimmed[:paren]), "$")
		if macro, ok := env.macros[name]; ok {
			inner := trimmed[paren+1 : len(trimmed)-1]
			argExprs := splitTopLevelCSV(inner)
			return env.invokeMacro(macro, argExprs, scope)
		}
	}
	parts := splitTopLevelCSV(trimmed)
	if len(parts) > 0 {
		nameVal, _ := env.evalExpr(parts[0], scope)
		name := strings.TrimPrefix(fmt.Sprint(nameVal), "$")
		if macro, ok := env.macros[name]; ok {
			return env.invokeMacro(macro, parts[1:], scope)
		}
	}
	val, _ := env.evalExpr(trimmed, scope)
	return bladeRawString(val), nil
}

func (env *bladeRenderEnv) invokeMacro(macro bladeMacro, argExprs []string, scope *bladeScope) (string, error) {
	macroScope := newBladeScope(scope, nil)
	for i, param := range macro.Params {
		var val any
		if i < len(argExprs) {
			val, _ = env.evalExpr(argExprs[i], scope)
		}
		macroScope.setLocal(param, val)
	}
	var buf strings.Builder
	if err := env.evalNodes(macro.Children, macroScope, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (env *bladeRenderEnv) evalStatements(code string, scope *bladeScope) (any, error) {
	stmts := strings.Split(code, ";")
	var last any
	for _, st := range stmts {
		s := strings.TrimSpace(st)
		if s == "" {
			continue
		}
		last, _ = env.evalStmt(s, scope)
	}
	return last, nil
}

func (env *bladeRenderEnv) csrfToken(scope *bladeScope) string {
	for _, k := range []string{"CSRFToken", "csrfToken", "_csrf"} {
		if v, ok := scope.get(k); ok && v != nil {
			if s := fmt.Sprint(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func (env *bladeRenderEnv) fieldError(field string, scope *bladeScope) (string, bool) {
	errsVal, ok := scope.get("Errors")
	if !ok || errsVal == nil {
		errsVal, ok = scope.get("errors")
	}
	if !ok || errsVal == nil {
		return "", false
	}
	switch m := errsVal.(type) {
	case map[string][]string:
		if list := m[field]; len(list) > 0 {
			return list[0], true
		}
		for k, list := range m {
			if strings.EqualFold(k, field) && len(list) > 0 {
				return list[0], true
			}
		}
	case map[string]string:
		if msg := m[field]; msg != "" {
			return msg, true
		}
		for k, msg := range m {
			if strings.EqualFold(k, field) && msg != "" {
				return msg, true
			}
		}
	case map[string]any:
		if v, exists := m[field]; exists && v != nil {
			entries := bladeToEntries(v)
			if len(entries) > 0 {
				return fmt.Sprint(entries[0].Val), true
			}
			if s := fmt.Sprint(v); s != "" {
				return s, true
			}
		}
		for k, v := range m {
			if strings.EqualFold(k, field) && v != nil {
				entries := bladeToEntries(v)
				if len(entries) > 0 {
					return fmt.Sprint(entries[0].Val), true
				}
				if s := fmt.Sprint(v); s != "" {
					return s, true
				}
			}
		}
	}
	return "", false
}

func (env *bladeRenderEnv) oldValue(field, fallback string, scope *bladeScope) string {
	oldVal, ok := scope.get("Old")
	if !ok || oldVal == nil {
		oldVal, ok = scope.get("old")
	}
	if ok && oldVal != nil {
		switch m := oldVal.(type) {
		case map[string]string:
			if v, exists := m[field]; exists {
				return v
			}
		case map[string]any:
			if v, exists := m[field]; exists && v != nil {
				return fmt.Sprint(v)
			}
		}
	}
	return fallback
}

// evalExpr evaluates a portable Blade expression against scope using the recursive-descent AST parser.
func (env *bladeRenderEnv) evalExpr(raw string, scope *bladeScope) (any, error) {
	s := raw
	if len(s) > 0 && (s[0] <= ' ' || s[len(s)-1] <= ' ') {
		s = strings.TrimSpace(s)
	}
	if s == "" {
		return nil, nil
	}
	node, err := ParseBladeExpression(s)
	if err != nil {
		return nil, err
	}
	return env.evalASTNode(node, scope)
}

// evalStmt evaluates a Blade statement (allowing assignments and ++/-- updates in @for and @php).
func (env *bladeRenderEnv) evalStmt(raw string, scope *bladeScope) (any, error) {
	s := raw
	if len(s) > 0 && (s[0] <= ' ' || s[len(s)-1] <= ' ') {
		s = strings.TrimSpace(s)
	}
	if s == "" {
		return nil, nil
	}
	node, err := ParseBladeStatement(s)
	if err != nil {
		return nil, err
	}
	return env.evalASTNode(node, scope)
}

func (env *bladeRenderEnv) evalArrayOrMapLiteral(inner string, scope *bladeScope, isBracket bool) (any, error) {
	parts := splitTopLevelCSV(inner)
	if len(parts) == 0 {
		if isBracket {
			return []any{}, nil
		}
		return map[string]any{}, nil
	}

	hasAssoc := !isBracket
	for _, p := range parts {
		if findTopLevelArrow(p) != -1 || findTopLevelColon(p) != -1 {
			hasAssoc = true
			break
		}
	}

	if !hasAssoc {
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			v, _ := env.evalExpr(p, scope)
			out = append(out, v)
		}
		return out, nil
	}

	out := make(map[string]any, len(parts))
	for _, p := range parts {
		arrowIdx := findTopLevelArrow(p)
		colonIdx := findTopLevelColon(p)
		delimIdx := -1
		delimLen := 1
		if arrowIdx != -1 {
			delimIdx = arrowIdx
			delimLen = 2
		} else if colonIdx != -1 {
			delimIdx = colonIdx
			delimLen = 1
		}
		if delimIdx == -1 {
			// Bare item inside associative array (e.g. @class(['font-bold', 'bg-red' => isRed]))
			v, _ := env.evalExpr(p, scope)
			out[fmt.Sprint(v)] = true
			continue
		}
		rawKey := strings.TrimSpace(p[:delimIdx])
		rawVal := strings.TrimSpace(p[delimIdx+delimLen:])
		var key string
		if (strings.HasPrefix(rawKey, "'") && strings.HasSuffix(rawKey, "'")) ||
			(strings.HasPrefix(rawKey, `"`) && strings.HasSuffix(rawKey, `"`)) {
			key = unescapeBladeString(rawKey[1 : len(rawKey)-1])
		} else if !isBracket && isIdentString(rawKey) {
			key = rawKey
		} else {
			kv, _ := env.evalExpr(rawKey, scope)
			key = fmt.Sprint(kv)
		}
		val, _ := env.evalExpr(rawVal, scope)
		out[key] = val
	}
	return out, nil
}

type pathStepKind int

const (
	stepProp pathStepKind = iota
	stepIndex
	stepCall
)

type pathStep struct {
	kind pathStepKind
	name string
	args string
}

func (env *bladeRenderEnv) evalPathOrCall(expr string, scope *bladeScope) (any, error) {
	// Normalize -> and ?. to . outside quotes
	norm := normalizeMemberOperatorsOutsideQuotes(expr)
	norm = strings.TrimPrefix(norm, "$.")
	norm = strings.TrimPrefix(norm, ".")

	steps := parseChainSteps(norm)
	if len(steps) == 0 {
		return nil, nil
	}

	// Check if step[0] is a top-level function call: fn(a, b)
	if len(steps) >= 2 && steps[0].kind == stepProp && steps[1].kind == stepCall {
		fnName := steps[0].name
		res, err := env.evalBuiltinOrCustomFunc(fnName, steps[1].args, scope)
		if err != nil {
			return nil, err
		}
		cur := res
		for i := 2; i < len(steps); i++ {
			cur = env.applyStep(cur, steps[i], scope)
		}
		return cur, nil
	}

	cur, ok := scope.get(steps[0].name)
	if !ok {
		// Also try resolving against __root__
		if rootVal, hasRoot := scope.get("__root__"); hasRoot && rootVal != nil {
			cur = bladeLookupProp(rootVal, steps[0].name)
		}
	}

	for i := 1; i < len(steps); i++ {
		if cur == nil {
			return nil, nil
		}
		if i+1 < len(steps) && steps[i].kind == stepProp && steps[i+1].kind == stepCall {
			cur = env.invokeMethod(cur, steps[i].name, steps[i+1].args, scope)
			i++
			continue
		}
		cur = env.applyStep(cur, steps[i], scope)
	}
	return cur, nil
}

func (env *bladeRenderEnv) applyStep(cur any, st pathStep, scope *bladeScope) any {
	if cur == nil {
		return nil
	}
	switch st.kind {
	case stepProp:
		return bladeLookupProp(cur, st.name)
	case stepIndex:
		idxVal, _ := env.evalExpr(st.args, scope)
		return bladeLookupIndex(cur, idxVal)
	case stepCall:
		return env.invokeCallable(cur, st.args, scope)
	}
	return nil
}

func (env *bladeRenderEnv) evalBuiltinOrCustomFunc(name string, rawArgs string, scope *bladeScope) (any, error) {
	argExprs := splitTopLevelCSV(rawArgs)
	args := make([]any, 0, len(argExprs))
	for _, ae := range argExprs {
		v, _ := env.evalExpr(ae, scope)
		args = append(args, v)
	}
	return env.evalBuiltinOrCustomFuncValues(name, args, scope)
}

func (env *bladeRenderEnv) evalBuiltinOrCustomFuncValues(name string, args []any, scope *bladeScope) (any, error) {
	evalArg := func(i int) any {
		if i < 0 || i >= len(args) {
			return nil
		}
		return args[i]
	}

	switch name {
	case "asset":
		p := formatPortableString(evalArg(0))
		if env.engine != nil && env.engine.assets != nil {
			return env.engine.assets.Path(p), nil
		}
		if strings.HasPrefix(p, "/") {
			return p, nil
		}
		return "/assets/" + p, nil

	case "old", "oldValue":
		if len(args) >= 2 {
			// Support both old('email', 'default') and Go-template style oldValue(Old, 'email', 'default')
			if len(args) >= 3 {
				field := formatPortableString(evalArg(1))
				fallback := formatPortableString(evalArg(2))
				return env.oldValue(field, fallback, scope), nil
			}
			field := formatPortableString(evalArg(0))
			fallback := formatPortableString(evalArg(1))
			return env.oldValue(field, fallback, scope), nil
		}
		field := formatPortableString(evalArg(0))
		return env.oldValue(field, "", scope), nil

	case "hasError", "error":
		fieldIdx := 0
		if len(args) >= 2 {
			fieldIdx = 1
		}
		field := formatPortableString(evalArg(fieldIdx))
		_, ok := env.fieldError(field, scope)
		return ok, nil

	case "fieldError", "getError":
		fieldIdx := 0
		if len(args) >= 2 {
			fieldIdx = 1
		}
		field := formatPortableString(evalArg(fieldIdx))
		msg, _ := env.fieldError(field, scope)
		return msg, nil

	case "ariaInvalid":
		fieldIdx := 0
		if len(args) >= 2 {
			fieldIdx = 1
		}
		field := formatPortableString(evalArg(fieldIdx))
		if _, ok := env.fieldError(field, scope); ok {
			return SafeHTML(`aria-invalid="true"`), nil
		}
		return SafeHTML(""), nil

	case "entangle":
		field := strings.TrimSpace(formatPortableString(evalArg(0)))
		if field == "" {
			return SafeHTML(""), nil
		}
		isLive := len(args) >= 2 && bladeIsTruthy(evalArg(1))
		esc := template.HTMLEscapeString(field)
		attrName := "raw:entangle"
		if isLive {
			attrName = "raw:entangle.live"
		}
		return SafeHTML(attrName + `="` + esc + `" data-rn-signal="` + esc + `"`), nil

	case "csrfToken", "csrf_token":
		return env.csrfToken(scope), nil

	case "csrfField", "csrf_field":
		tok := env.csrfToken(scope)
		if len(args) >= 1 {
			if s := formatPortableString(evalArg(0)); s != "" {
				tok = s
			}
		}
		escaped := template.HTMLEscapeString(tok)
		return SafeHTML(`<input type="hidden" name="_csrf" value="` + escaped + `">`), nil

	case "methodField", "method_field":
		m := strings.ToUpper(strings.TrimSpace(formatPortableString(evalArg(0))))
		escaped := template.HTMLEscapeString(m)
		return SafeHTML(`<input type="hidden" name="_method" value="` + escaped + `">`), nil

	case "count", "len", "length":
		return len(bladeToEntries(evalArg(0))), nil

	case "empty", "isEmpty":
		return bladeIsEmpty(evalArg(0)), nil

	case "isset":
		return evalArg(0) != nil, nil

	case "String", "string":
		return formatPortableString(evalArg(0)), nil

	case "upper", "strtoupper":
		return strings.ToUpper(formatPortableString(evalArg(0))), nil

	case "lower", "strtolower":
		return strings.ToLower(formatPortableString(evalArg(0))), nil

	case "ucfirst", "capitalize":
		return bladeCapitalize(formatPortableString(evalArg(0))), nil

	case "trim":
		return strings.TrimSpace(formatPortableString(evalArg(0))), nil

	case "default":
		if v := evalArg(0); v != nil && v != "" {
			return v, nil
		}
		return evalArg(1), nil

	case "join", "implode":
		entries := bladeToEntries(evalArg(0))
		sep := ""
		if len(args) >= 2 {
			sep = formatPortableString(evalArg(1))
		}
		strs := make([]string, 0, len(entries))
		for _, e := range entries {
			strs = append(strs, formatPortableString(e.Val))
		}
		return strings.Join(strs, sep), nil

	case "json":
		return SafeHTML(bladeSafeJSON(evalArg(0))), nil

	case "safeHtml", "raw":
		return SafeHTML(formatPortableString(evalArg(0))), nil

	case "markdown":
		trusted := len(args) >= 2 && parseMarkdownBoolProp(evalArg(1))
		rendered, err := RenderMarkdownHTML(formatPortableString(evalArg(0)), MarkdownOptions{Trusted: trusted})
		if err != nil {
			return SafeHTML(""), err
		}
		return SafeHTML(rendered), nil

	case "markdownInline":
		trusted := len(args) >= 2 && parseMarkdownBoolProp(evalArg(1))
		rendered, err := RenderMarkdownInline(formatPortableString(evalArg(0)), MarkdownOptions{Trusted: trusted})
		if err != nil {
			return SafeHTML(""), err
		}
		return SafeHTML(rendered), nil

	case "markdownText":
		return RenderMarkdownText(formatPortableString(evalArg(0))), nil

	case "formatMoney":
		return formatPortableMoneyBuiltin(args), nil

	case "reactiveImportMap":
		prefix := "/reactive"
		if len(args) >= 1 {
			if s := strings.TrimSpace(formatPortableString(evalArg(0))); s != "" {
				prefix = s
			}
		}
		return SafeHTML(ReactiveImportMap(prefix)), nil

	case "reactiveState":
		var stateMap, sigMap map[string]any
		if len(args) >= 1 {
			stateMap = toStringAnyMap(evalArg(0))
		}
		if len(args) >= 2 {
			sigMap = toStringAnyMap(evalArg(1))
		}
		script, _ := ReactiveStateScript(stateMap, sigMap, nil, "rawgo-v1")
		return SafeHTML(script), nil
	}

	// Check macros
	if macro, ok := env.macros[strings.TrimPrefix(name, "$")]; ok {
		out, err := env.invokeMacroValues(macro, args, scope)
		return SafeHTML(out), err
	}

	// Check per-request ExtraFuncs first, then Engine.funcs
	if env != nil && env.opts != nil && len(env.opts.ExtraFuncs) > 0 {
		if fn, ok := env.opts.ExtraFuncs[name]; ok && fn != nil {
			return callReflectValue(fn, args), nil
		}
	}
	if env.engine != nil {
		env.engine.mu.RLock()
		fn, ok := env.engine.funcs[name]
		env.engine.mu.RUnlock()
		if ok && fn != nil {
			return callReflectValue(fn, args), nil
		}
	}

	// Also allow calling a function stored in scope under name
	if fnVal, ok := scope.get(name); ok && fnVal != nil {
		return callReflectValue(fnVal, args), nil
	}

	return nil, nil
}

func formatPortableMoneyBuiltin(args []any) string {
	if len(args) == 0 || args[0] == nil {
		return ""
	}
	switch v := args[0].(type) {
	case PortableMoney:
		return v.Format()
	case *PortableMoney:
		if v == nil {
			return ""
		}
		return v.Format()
	case map[string]any:
		if pm, isPM, err := decodePortableMoneyMap(v); err == nil && isPM {
			return pm.Format()
		}
	}
	currency := ""
	if len(args) >= 2 && args[1] != nil {
		currency = formatPortableString(args[1])
	}
	scale := 2
	if len(args) >= 3 && args[2] != nil {
		if iv, ok := bladeTryExactInt64(args[2]); ok {
			scale = int(iv)
		}
	}
	if minor, ok := bladeTryExactInt64(args[0]); ok {
		return NewPortableMoney(minor, currency, scale).Format()
	}
	s := strings.TrimSpace(formatPortableString(args[0]))
	if pm, err := ParsePortableMoney(s, currency, scale); err == nil {
		return pm.Format()
	}
	return s
}

func (env *bladeRenderEnv) invokeMacroValues(macro bladeMacro, args []any, scope *bladeScope) (string, error) {
	macroScope := newBladeScope(scope, nil)
	for i, param := range macro.Params {
		var val any
		if i < len(args) {
			val = args[i]
		}
		macroScope.setLocal(param, val)
	}
	var buf strings.Builder
	if err := env.evalNodes(macro.Children, macroScope, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (env *bladeRenderEnv) invokeMethod(target any, methodName string, rawArgs string, scope *bladeScope) any {
	argExprs := splitTopLevelCSV(rawArgs)
	args := make([]any, 0, len(argExprs))
	for _, ae := range argExprs {
		v, _ := env.evalExpr(ae, scope)
		args = append(args, v)
	}
	return env.invokeMethodValues(target, methodName, args)
}

func (env *bladeRenderEnv) invokeMethodValues(target any, methodName string, args []any) any {
	if target == nil {
		return nil
	}

	// Special handling for *AttributesBag and *SlotsBag (supports camelCase & PascalCase)
	if bag, ok := target.(*AttributesBag); ok {
		switch strings.ToLower(methodName) {
		case "merge":
			if len(args) > 0 {
				if mp, ok := args[0].(map[string]any); ok {
					return bag.Merge(mp)
				}
			}
			return bag
		case "class":
			if len(args) > 0 {
				return bag.Class(args[0])
			}
			return bag
		case "style":
			if len(args) > 0 {
				return bag.Style(args[0])
			}
			return bag
		case "only":
			return bag.Only(toStringSlice(args)...)
		case "except":
			return bag.Except(toStringSlice(args)...)
		case "forget":
			return bag.Forget(toStringSlice(args)...)
		case "has":
			if len(args) > 0 {
				return bag.Has(formatPortableString(args[0]))
			}
			return false
		case "get":
			if len(args) == 1 {
				return bag.Get(formatPortableString(args[0]))
			} else if len(args) >= 2 {
				return bag.Get(formatPortableString(args[0]), args[1])
			}
			return nil
		}
	}

	if sb, ok := target.(*SlotsBag); ok {
		switch strings.ToLower(methodName) {
		case "has":
			if len(args) > 0 {
				return sb.Has(formatPortableString(args[0]))
			}
			return false
		case "any":
			return sb.Any()
		case "render":
			if len(args) == 1 {
				return sb.Render(formatPortableString(args[0]))
			} else if len(args) >= 2 {
				return sb.Render(formatPortableString(args[0]), formatPortableString(args[1]))
			}
			return SafeHTML("")
		}
	}

	if pm, ok := target.(PortableMoney); ok {
		switch strings.ToLower(methodName) {
		case "format", "string", "tostring":
			return pm.Format()
		case "normalizeddecimal":
			return pm.NormalizedDecimal()
		}
	}
	if mp, ok := target.(map[string]any); ok {
		if pm, isPM, err := decodePortableMoneyMap(mp); err == nil && isPM {
			switch strings.ToLower(methodName) {
			case "format", "string", "tostring":
				return pm.Format()
			case "normalizeddecimal":
				return pm.NormalizedDecimal()
			}
		}
	}

	// Portable string methods
	if str, isStr := target.(string); isStr {
		switch methodName {
		case "toUpperCase", "upper":
			return strings.ToUpper(str)
		case "toLowerCase", "lower":
			return strings.ToLower(str)
		case "trim":
			return strings.TrimSpace(str)
		case "includes", "contains":
			if len(args) > 0 {
				return strings.Contains(str, formatPortableString(args[0]))
			}
			return false
		case "startsWith":
			if len(args) > 0 {
				return strings.HasPrefix(str, formatPortableString(args[0]))
			}
			return false
		case "endsWith":
			if len(args) > 0 {
				return strings.HasSuffix(str, formatPortableString(args[0]))
			}
			return false
		}
	}

	// Portable slice/array methods (e.g. join)
	rv := reflect.ValueOf(target)
	if !rv.IsValid() {
		return nil
	}
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		if methodName == "join" {
			sep := ","
			if len(args) > 0 {
				sep = formatPortableString(args[0])
			}
			parts := make([]string, 0, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				parts = append(parts, formatPortableString(rv.Index(i).Interface()))
			}
			return strings.Join(parts, sep)
		}
	}

	// Reflection method call on struct/pointer
	m := rv.MethodByName(methodName)
	if !m.IsValid() {
		m = rv.MethodByName(bladeCapitalize(methodName))
	}
	if m.IsValid() {
		return callReflectFunc(m, args)
	}
	return nil
}

func callReflectValue(fn any, args []any) any {
	rv := reflect.ValueOf(fn)
	if !rv.IsValid() || rv.Kind() != reflect.Func {
		return fn
	}
	return callReflectFunc(rv, args)
}

func (env *bladeRenderEnv) invokeCallable(fn any, rawArgs string, scope *bladeScope) any {
	argExprs := splitTopLevelCSV(rawArgs)
	args := make([]any, 0, len(argExprs))
	for _, ae := range argExprs {
		v, _ := env.evalExpr(ae, scope)
		args = append(args, v)
	}
	return callReflectValue(fn, args)
}

func callReflectFunc(fn reflect.Value, args []any) any {
	ft := fn.Type()
	numFixed := ft.NumIn()
	if ft.IsVariadic() {
		numFixed = ft.NumIn() - 1
	}
	in := make([]reflect.Value, 0, len(args)+numFixed)
	for i := 0; i < numFixed; i++ {
		paramType := ft.In(i)
		if i < len(args) && args[i] != nil {
			av := reflect.ValueOf(args[i])
			if av.Type().AssignableTo(paramType) {
				in = append(in, av)
			} else if av.Type().ConvertibleTo(paramType) {
				in = append(in, av.Convert(paramType))
			} else {
				in = append(in, reflect.Zero(paramType))
			}
		} else {
			in = append(in, reflect.Zero(paramType))
		}
	}
	if ft.IsVariadic() {
		elemType := ft.In(ft.NumIn() - 1).Elem()
		for i := numFixed; i < len(args); i++ {
			if args[i] == nil {
				in = append(in, reflect.Zero(elemType))
				continue
			}
			av := reflect.ValueOf(args[i])
			if av.Type().AssignableTo(elemType) {
				in = append(in, av)
			} else if av.Type().ConvertibleTo(elemType) {
				in = append(in, av.Convert(elemType))
			} else {
				in = append(in, reflect.Zero(elemType))
			}
		}
	}
	out := fn.Call(in)
	if len(out) == 0 {
		return nil
	}
	return out[0].Interface()
}

func bladeLookupProp(target any, prop string) any {
	if target == nil || prop == "__proto__" || prop == "constructor" || prop == "prototype" {
		return nil
	}
	switch v := target.(type) {
	case PortableMoney:
		switch prop {
		case "currency", "Currency":
			return v.Currency
		case "decimal", "Decimal":
			return v.NormalizedDecimal()
		case "scale", "Scale":
			return v.Scale
		case "amount_minor", "amountMinor", "AmountMinor":
			return v.NormalizedAmountMinor()
		}
	case *PortableMoney:
		if v == nil {
			return nil
		}
		return bladeLookupProp(*v, prop)
	case map[string]any:
		if val, ok := v[prop]; ok {
			return val
		}
		for k, val := range v {
			if strings.EqualFold(k, prop) {
				return val
			}
		}
		return nil
	case map[string]string:
		if val, ok := v[prop]; ok {
			return val
		}
		for k, val := range v {
			if strings.EqualFold(k, prop) {
				return val
			}
		}
		return nil
	case *SlotsBag:
		if v.Has(prop) {
			return v.Render(prop)
		}
		return SafeHTML("")
	}

	rv := reflect.ValueOf(target)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		for _, mk := range rv.MapKeys() {
			ks := fmt.Sprint(mk.Interface())
			if ks == prop || strings.EqualFold(ks, prop) {
				return rv.MapIndex(mk).Interface()
			}
		}
		return nil
	}
	if rv.Kind() == reflect.Struct {
		if f := rv.FieldByName(prop); f.IsValid() && f.CanInterface() {
			return f.Interface()
		}
		rt := rv.Type()
		for i := 0; i < rv.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			if strings.EqualFold(sf.Name, prop) {
				return rv.Field(i).Interface()
			}
			if jsonTag := sf.Tag.Get("json"); jsonTag != "" {
				tagName, _, _ := strings.Cut(jsonTag, ",")
				if strings.EqualFold(tagName, prop) {
					return rv.Field(i).Interface()
				}
			}
		}
	}
	return nil
}

func bladeLookupIndex(target any, idx any) any {
	if target == nil || idx == nil {
		return nil
	}
	rv := reflect.ValueOf(target)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		var i int
		if iv, ok := bladeTryExactInt64(idx); ok {
			i = int(iv)
		} else {
			i = int(bladeToFloat(idx))
		}
		if i >= 0 && i < rv.Len() {
			return rv.Index(i).Interface()
		}
		return nil
	default:
		return bladeLookupProp(target, formatPortableString(idx))
	}
}

func bladeEscapeString(val any) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case SafeHTML:
		return string(v)
	case template.HTML:
		return string(v)
	case template.HTMLAttr:
		return string(v)
	case *AttributesBag:
		return v.String()
	}
	return template.HTMLEscapeString(formatPortableString(val))
}

func bladeRawString(val any) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case SafeHTML:
		return string(v)
	case template.HTML:
		return string(v)
	case *AttributesBag:
		return v.String()
	}
	return formatPortableString(val)
}

func bladeSafeJSON(val any) string {
	rawBytes, err := EncodePortableState(val)
	if err != nil {
		return "null"
	}
	raw := string(rawBytes)
	raw = strings.ReplaceAll(raw, "<", `\u003c`)
	raw = strings.ReplaceAll(raw, ">", `\u003e`)
	raw = strings.ReplaceAll(raw, "&", `\u0026`)
	raw = strings.ReplaceAll(raw, "\u2028", `\u2028`)
	raw = strings.ReplaceAll(raw, "\u2029", `\u2029`)
	return raw
}

func bladeNormClass(value any) []string {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		return strings.Fields(v)
	case []string:
		var out []string
		for _, item := range v {
			out = append(out, strings.Fields(item)...)
		}
		return out
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, bladeNormClass(item)...)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			if bladeIsTruthy(v[k]) {
				out = append(out, strings.Fields(k)...)
			}
		}
		return out
	default:
		return strings.Fields(fmt.Sprint(v))
	}
}

func bladeMergeClass(a, b any) string {
	seen := make(map[string]bool)
	var out []string
	for _, c := range append(bladeNormClass(a), bladeNormClass(b)...) {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return strings.Join(out, " ")
}

func bladeNormStyle(value any) []string {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		var out []string
		for _, part := range strings.Split(v, ";") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, bladeNormStyle(item)...)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []string
		for _, k := range keys {
			val := v[k]
			if !bladeIsTruthy(val) {
				continue
			}
			if bVal, isBool := val.(bool); isBool && bVal {
				out = append(out, strings.TrimSuffix(strings.TrimSpace(k), ";"))
			} else if strings.Contains(k, ":") {
				out = append(out, strings.TrimSuffix(strings.TrimSpace(k), ";"))
			} else {
				out = append(out, fmt.Sprintf("%s: %v", strings.TrimSpace(k), val))
			}
		}
		return out
	default:
		return nil
	}
}

func bladeMergeStyle(a, b any) string {
	list := append(bladeNormStyle(a), bladeNormStyle(b)...)
	return strings.Join(list, "; ")
}

func (env *bladeRenderEnv) evalOrderedClassExpr(raw string, scope *bladeScope) string {
	s := strings.TrimSpace(raw)
	if (strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")) || (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) {
		isBracket := strings.HasPrefix(s, "[")
		parts := splitTopLevelCSV(s[1 : len(s)-1])
		seen := make(map[string]bool)
		var out []string
		addTokens := func(tokens []string) {
			for _, tok := range tokens {
				if tok == "" || seen[tok] {
					continue
				}
				seen[tok] = true
				out = append(out, tok)
			}
		}
		for _, p := range parts {
			arrowIdx := findTopLevelArrow(p)
			colonIdx := findTopLevelColon(p)
			delimIdx := -1
			delimLen := 1
			if arrowIdx != -1 {
				delimIdx = arrowIdx
				delimLen = 2
			} else if colonIdx != -1 {
				delimIdx = colonIdx
				delimLen = 1
			}
			if delimIdx == -1 {
				v, _ := env.evalExpr(p, scope)
				addTokens(bladeNormClass(v))
				continue
			}
			rawKey := strings.TrimSpace(p[:delimIdx])
			rawVal := strings.TrimSpace(p[delimIdx+delimLen:])
			var key string
			if (strings.HasPrefix(rawKey, "'") && strings.HasSuffix(rawKey, "'")) ||
				(strings.HasPrefix(rawKey, `"`) && strings.HasSuffix(rawKey, `"`)) {
				key = unescapeBladeString(rawKey[1 : len(rawKey)-1])
			} else if !isBracket && isIdentString(rawKey) {
				key = rawKey
			} else {
				kv, _ := env.evalExpr(rawKey, scope)
				key = fmt.Sprint(kv)
			}
			val, _ := env.evalExpr(rawVal, scope)
			if bladeIsTruthy(val) {
				addTokens(strings.Fields(key))
			}
		}
		return strings.Join(out, " ")
	}
	val, _ := env.evalExpr(raw, scope)
	return bladeMergeClass(nil, val)
}

func (env *bladeRenderEnv) evalOrderedStyleExpr(raw string, scope *bladeScope) string {
	s := strings.TrimSpace(raw)
	if (strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")) || (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) {
		isBracket := strings.HasPrefix(s, "[")
		parts := splitTopLevelCSV(s[1 : len(s)-1])
		var out []string
		for _, p := range parts {
			arrowIdx := findTopLevelArrow(p)
			colonIdx := findTopLevelColon(p)
			delimIdx := -1
			delimLen := 1
			if arrowIdx != -1 {
				delimIdx = arrowIdx
				delimLen = 2
			} else if colonIdx != -1 {
				delimIdx = colonIdx
				delimLen = 1
			}
			if delimIdx == -1 {
				v, _ := env.evalExpr(p, scope)
				out = append(out, bladeNormStyle(v)...)
				continue
			}
			rawKey := strings.TrimSpace(p[:delimIdx])
			rawVal := strings.TrimSpace(p[delimIdx+delimLen:])
			var key string
			if (strings.HasPrefix(rawKey, "'") && strings.HasSuffix(rawKey, "'")) ||
				(strings.HasPrefix(rawKey, `"`) && strings.HasSuffix(rawKey, `"`)) {
				key = unescapeBladeString(rawKey[1 : len(rawKey)-1])
			} else if !isBracket && isIdentString(rawKey) {
				key = rawKey
			} else {
				kv, _ := env.evalExpr(rawKey, scope)
				key = fmt.Sprint(kv)
			}
			val, _ := env.evalExpr(rawVal, scope)
			if !bladeIsTruthy(val) {
				continue
			}
			if bVal, isBool := val.(bool); isBool && bVal {
				out = append(out, strings.TrimSuffix(strings.TrimSpace(key), ";"))
			} else if strings.Contains(key, ":") {
				out = append(out, strings.TrimSuffix(strings.TrimSpace(key), ";"))
			} else {
				out = append(out, fmt.Sprintf("%s: %v", strings.TrimSpace(key), val))
			}
		}
		return strings.Join(out, "; ")
	}
	val, _ := env.evalExpr(raw, scope)
	return bladeMergeStyle(nil, val)
}

func bladeToEntries(val any) []bladeEntry {
	if val == nil {
		return nil
	}
	switch s := val.(type) {
	case []map[string]any:
		out := make([]bladeEntry, len(s))
		for i, item := range s {
			out[i] = bladeEntry{Key: i, Val: item}
		}
		return out
	case []any:
		out := make([]bladeEntry, len(s))
		for i, item := range s {
			out[i] = bladeEntry{Key: i, Val: item}
		}
		return out
	case []string:
		out := make([]bladeEntry, len(s))
		for i, item := range s {
			out[i] = bladeEntry{Key: i, Val: item}
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(s))
		for k := range s {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]bladeEntry, len(keys))
		for i, k := range keys {
			out[i] = bladeEntry{Key: k, Val: s[k]}
		}
		return out
	case map[string]string:
		keys := make([]string, 0, len(s))
		for k := range s {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]bladeEntry, len(keys))
		for i, k := range keys {
			out[i] = bladeEntry{Key: k, Val: s[k]}
		}
		return out
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]bladeEntry, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out = append(out, bladeEntry{Key: i, Val: rv.Index(i).Interface()})
		}
		return out
	case reflect.Map:
		keys := rv.MapKeys()
		sort.Slice(keys, func(i, j int) bool {
			return fmt.Sprint(keys[i].Interface()) < fmt.Sprint(keys[j].Interface())
		})
		out := make([]bladeEntry, 0, len(keys))
		for _, k := range keys {
			out = append(out, bladeEntry{Key: k.Interface(), Val: rv.MapIndex(k).Interface()})
		}
		return out
	}
	return nil
}

func bladeIsEmpty(val any) bool {
	if val == nil {
		return true
	}
	switch v := val.(type) {
	case bool:
		return !v
	case string:
		return v == ""
	case SafeHTML:
		return string(v) == ""
	case int:
		return v == 0
	case int8:
		return v == 0
	case int16:
		return v == 0
	case int32:
		return v == 0
	case int64:
		return v == 0
	case uint:
		return v == 0
	case uint8:
		return v == 0
	case uint16:
		return v == 0
	case uint32:
		return v == 0
	case uint64:
		return v == 0
	case float32:
		return v == 0
	case float64:
		return v == 0
	case json.Number:
		if iv, ok := bladeTryExactInt64(v); ok {
			return iv == 0
		}
		if uv, ok := bladeTryExactUint64(v); ok {
			return uv == 0
		}
		f, err := v.Float64()
		return err == nil && f == 0
	case PortableMoney:
		return v.NormalizedAmountMinor() == 0
	case map[string]any:
		if rawType, ok := v[rawgoTypeKey].(string); ok {
			switch rawType {
			case rawgoTypeInt64:
				iv, okI := bladeTryExactInt64(v)
				return okI && iv == 0
			case rawgoTypeUint64:
				uv, okU := bladeTryExactUint64(v)
				return okU && uv == 0
			case rawgoTypeMoney:
				if pm, isPM, err := decodePortableMoneyMap(v); err == nil && isPM {
					return pm.NormalizedAmountMinor() == 0
				}
			}
		}
		return len(v) == 0
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return true
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map, reflect.String:
		return rv.Len() == 0
	}
	return false
}

func bladeIsTruthy(val any) bool {
	return !bladeIsEmpty(val)
}

func bladeTryExactIntString(v any) (int64, uint64, bool, bool) {
	if iv, ok := bladeTryExactInt64(v); ok {
		return iv, 0, true, false
	}
	if uv, ok := bladeTryExactUint64(v); ok {
		return 0, uv, false, true
	}
	if s, ok := v.(string); ok {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !strings.ContainsAny(trimmed, ".eE") {
			if iv, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				return iv, 0, true, false
			}
			if !strings.HasPrefix(trimmed, "-") {
				if uv, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
					return 0, uv, false, true
				}
			}
		}
	}
	return 0, 0, false, false
}

func bladeTryPortableMoney(v any) (PortableMoney, bool) {
	switch m := v.(type) {
	case PortableMoney:
		return m, true
	case *PortableMoney:
		if m != nil {
			return *m, true
		}
	case map[string]any:
		if pm, isPM, err := decodePortableMoneyMap(m); err == nil && isPM {
			return pm, true
		}
	}
	return PortableMoney{}, false
}

func bladeEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if pmA, okA := bladeTryPortableMoney(a); okA {
		if pmB, okB := bladeTryPortableMoney(b); okB {
			return strings.EqualFold(strings.TrimSpace(pmA.Currency), strings.TrimSpace(pmB.Currency)) &&
				pmA.Scale == pmB.Scale &&
				pmA.NormalizedAmountMinor() == pmB.NormalizedAmountMinor()
		}
	}
	ai, au, aSigned, aUnsigned := bladeTryExactIntString(a)
	bi, bu, bSigned, bUnsigned := bladeTryExactIntString(b)
	if (aSigned || aUnsigned) && (bSigned || bUnsigned) {
		if aSigned && bSigned {
			return ai == bi
		}
		if aUnsigned && bUnsigned {
			return au == bu
		}
		if aSigned && bUnsigned {
			return ai >= 0 && uint64(ai) == bu
		}
		return bi >= 0 && au == uint64(bi)
	}
	if af, okA := bladeTryFloat(a); okA {
		if bf, okB := bladeTryFloat(b); okB {
			return af == bf
		}
	}
	return formatPortableString(a) == formatPortableString(b)
}

func bladeCompare(a, b any) int {
	if pmA, okA := bladeTryPortableMoney(a); okA {
		if pmB, okB := bladeTryPortableMoney(b); okB &&
			strings.EqualFold(strings.TrimSpace(pmA.Currency), strings.TrimSpace(pmB.Currency)) &&
			pmA.Scale == pmB.Scale {
			ma, mb := pmA.NormalizedAmountMinor(), pmB.NormalizedAmountMinor()
			if ma < mb {
				return -1
			}
			if ma > mb {
				return 1
			}
			return 0
		}
	}
	ai, au, aSigned, aUnsigned := bladeTryExactIntString(a)
	bi, bu, bSigned, bUnsigned := bladeTryExactIntString(b)
	if (aSigned || aUnsigned) && (bSigned || bUnsigned) {
		if aSigned && bSigned {
			if ai < bi {
				return -1
			}
			if ai > bi {
				return 1
			}
			return 0
		}
		if aUnsigned && bUnsigned {
			if au < bu {
				return -1
			}
			if au > bu {
				return 1
			}
			return 0
		}
		if aSigned && bUnsigned {
			if ai < 0 || uint64(ai) < bu {
				return -1
			}
			if uint64(ai) > bu {
				return 1
			}
			return 0
		}
		if bi < 0 || au > uint64(bi) {
			return 1
		}
		if au < uint64(bi) {
			return -1
		}
		return 0
	}
	if af, okA := bladeTryFloat(a); okA {
		if bf, okB := bladeTryFloat(b); okB {
			if af < bf {
				return -1
			}
			if af > bf {
				return 1
			}
			return 0
		}
	}
	as, bs := formatPortableString(a), formatPortableString(b)
	return strings.Compare(as, bs)
}

func bladeTryFloat(v any) (float64, bool) {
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
	case map[string]any:
		if rawType, ok := n[rawgoTypeKey].(string); ok && (rawType == rawgoTypeInt64 || rawType == rawgoTypeUint64) {
			f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(n["value"])), 64)
			return f, err == nil
		}
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

func bladeToFloat(v any) float64 {
	f, _ := bladeTryFloat(v)
	return f
}

func bladeCapitalize(s string) string {
	clean := strings.TrimSpace(s)
	if clean == "" {
		return ""
	}
	return strings.ToUpper(clean[:1]) + clean[1:]
}

func toStringAnyMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func toStringSlice(items []any) []string {
	var out []string
	for _, it := range items {
		switch s := it.(type) {
		case []any:
			for _, sub := range s {
				out = append(out, fmt.Sprint(sub))
			}
		case []string:
			out = append(out, s...)
		default:
			out = append(out, fmt.Sprint(it))
		}
	}
	return out
}

// --- Parsing & Operator Helpers (matching @rawgo/reactive/compiler/Compiler.js) ---

type bladePropPair struct {
	StaticKey bool
	KeyExpr   string
	ValExpr   string
}

func parseBladePropsPairs(raw string) []bladePropPair {
	a := strings.TrimSpace(raw)
	if a == "" {
		return nil
	}
	if strings.HasPrefix(a, "(") && strings.HasSuffix(a, ")") {
		a = strings.TrimSpace(a[1 : len(a)-1])
	}
	objStart := strings.HasPrefix(a, "{")
	arrStart := strings.HasPrefix(a, "[")
	if !objStart && !arrStart {
		parts := splitTopLevelCSV(a)
		out := make([]bladePropPair, 0, len(parts))
		for _, p := range parts {
			out = append(out, bladePropPair{StaticKey: true, KeyExpr: strings.Trim(p, `'" `), ValExpr: "null"})
		}
		return out
	}
	inner := strings.TrimSpace(a[1 : len(a)-1])
	if inner == "" {
		return nil
	}
	parts := splitTopLevelCSV(inner)
	out := make([]bladePropPair, 0, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(part)
		isArrow := false
		delimIdx := -1
		if arrStart {
			if ai := findTopLevelArrow(p); ai != -1 {
				isArrow = true
				delimIdx = ai
			} else {
				delimIdx = findTopLevelColon(p)
			}
		} else {
			delimIdx = findTopLevelColon(p)
			if delimIdx == -1 {
				if ai := findTopLevelArrow(p); ai != -1 {
					isArrow = true
					delimIdx = ai
				}
			}
		}
		keyRaw := p
		valExpr := "null"
		if delimIdx != -1 {
			keyRaw = strings.TrimSpace(p[:delimIdx])
			step := 1
			if isArrow {
				step = 2
			}
			valExpr = strings.TrimSpace(p[delimIdx+step:])
		}
		if (strings.HasPrefix(keyRaw, "'") && strings.HasSuffix(keyRaw, "'")) ||
			(strings.HasPrefix(keyRaw, `"`) && strings.HasSuffix(keyRaw, `"`)) {
			out = append(out, bladePropPair{StaticKey: true, KeyExpr: keyRaw[1 : len(keyRaw)-1], ValExpr: valExpr})
			continue
		}
		if isIdentString(keyRaw) && !strings.HasPrefix(keyRaw, "$") {
			out = append(out, bladePropPair{StaticKey: true, KeyExpr: keyRaw, ValExpr: valExpr})
			continue
		}
		if strings.HasPrefix(keyRaw, "[") && strings.HasSuffix(keyRaw, "]") {
			out = append(out, bladePropPair{StaticKey: false, KeyExpr: strings.TrimSpace(keyRaw[1 : len(keyRaw)-1]), ValExpr: valExpr})
			continue
		}
		out = append(out, bladePropPair{StaticKey: false, KeyExpr: keyRaw, ValExpr: valExpr})
	}
	return out
}

func isIdentString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if i == 0 {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '$') {
				return false
			}
		} else {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '$') {
				return false
			}
		}
	}
	return true
}

func splitTopLevelCSV(str string) []string {
	var out []string
	s := strings.TrimSpace(str)
	for s != "" {
		idx := findTopLevelComma(s)
		if idx == -1 {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
			break
		}
		if part := strings.TrimSpace(s[:idx]); part != "" {
			out = append(out, part)
		}
		s = strings.TrimSpace(s[idx+1:])
	}
	return out
}

func findTopLevelComma(s string) int {
	return findTopLevelChar(s, ',')
}

func findTopLevelColon(s string) int {
	return findTopLevelChar(s, ':')
}

func findTopLevelChar(s string, target byte) int {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && ch == target {
			return i
		}
	}
	return -1
}

func findTopLevelArrow(s string) int {
	return findTopLevelOperator(s, "=>")
}

func findTopLevelOperator(s string, op string) int {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i <= len(s)-len(op); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && strings.HasPrefix(s[i:], op) {
			return i
		}
	}
	return -1
}

func findTopLevelWordOperator(s string, word string) int {
	depth := 0
	var quote byte
	esc := false
	target := " " + word + " "
	for i := 0; i <= len(s)-len(target); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && strings.HasPrefix(s[i:], target) {
			return i + 1
		}
	}
	return -1
}

func findTopLevelAssignment(s string) int {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && ch == '=' {
			if i > 0 && (s[i-1] == '=' || s[i-1] == '!' || s[i-1] == '<' || s[i-1] == '>') {
				continue
			}
			if i+1 < len(s) && (s[i+1] == '=' || s[i+1] == '>') {
				continue
			}
			return i
		}
	}
	return -1
}

func findTopLevelComparison(s string, op string) int {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i <= len(s)-len(op); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && strings.HasPrefix(s[i:], op) {
			if op == "==" && ((i > 0 && s[i-1] == '!') || (i+2 < len(s) && s[i+2] == '=')) {
				continue
			}
			if op == "!=" && (i+2 < len(s) && s[i+2] == '=') {
				continue
			}
			if op == "<" && (i+1 < len(s) && s[i+1] == '=') {
				continue
			}
			if op == ">" && ((i > 0 && (s[i-1] == '=' || s[i-1] == '-')) || (i+1 < len(s) && s[i+1] == '=')) {
				continue
			}
			return i
		}
	}
	return -1
}

func findTopLevelAdditive(s string) int {
	depth := 0
	var quote byte
	esc := false
	lastIdx := -1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && (ch == '+' || ch == '-') && i > 0 {
			// Ignore ->
			if ch == '-' && i+1 < len(s) && s[i+1] == '>' {
				i++
				continue
			}
			// Ignore ++ and --
			if (i+1 < len(s) && s[i+1] == ch) || s[i-1] == ch {
				continue
			}
			lastIdx = i
		}
	}
	return lastIdx
}

func findTopLevelMultiplicative(s string) int {
	depth := 0
	var quote byte
	esc := false
	lastIdx := -1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && (ch == '*' || ch == '/' || ch == '%') && i > 0 {
			lastIdx = i
		}
	}
	return lastIdx
}

func findKeywordAsOutsideQuotes(s string) int {
	depth := 0
	var quote byte
	esc := false
	for i := 0; i <= len(s)-4; i++ {
		ch := s[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' || ch == '{' || ch == '[' {
			depth++
		} else if ch == ')' || ch == '}' || ch == ']' {
			depth--
		}
		if depth == 0 && (s[i] == ' ' || s[i] == '\t') && (s[i+1] == 'a' || s[i+1] == 'A') && (s[i+2] == 's' || s[i+2] == 'S') && (s[i+3] == ' ' || s[i+3] == '\t') {
			return i
		}
	}
	return -1
}

func normalizeMemberOperatorsOutsideQuotes(s string) string {
	var out strings.Builder
	var quote byte
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			out.WriteByte(ch)
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			out.WriteByte(ch)
			continue
		}
		if ch == '-' && i+1 < len(s) && s[i+1] == '>' {
			out.WriteByte('.')
			i++
			continue
		}
		if ch == '?' && i+1 < len(s) && s[i+1] == '.' {
			out.WriteByte('.')
			i++
			continue
		}
		out.WriteByte(ch)
	}
	return out.String()
}

func parseChainSteps(s string) []pathStep {
	var steps []pathStep
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '.') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '(' {
			inner, endPos := readBalancedParens(s, i)
			steps = append(steps, pathStep{kind: stepCall, args: inner})
			i = endPos
			continue
		}
		if s[i] == '[' {
			inner, endPos := readBalancedBrackets(s, i)
			steps = append(steps, pathStep{kind: stepIndex, args: inner})
			i = endPos
			continue
		}
		start := i
		for i < len(s) && s[i] != '.' && s[i] != '(' && s[i] != '[' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		if i > start {
			steps = append(steps, pathStep{kind: stepProp, name: s[start:i]})
		}
	}
	return steps
}

func readBalancedBrackets(input string, pos int) (string, int) {
	depth := 0
	var quote byte
	esc := false
	for i := pos; i < len(input); i++ {
		ch := input[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				return input[pos+1 : i], i + 1
			}
		}
	}
	return "", len(input)
}

func isSingleStringLiteral(s string) bool {
	if len(s) < 2 {
		return false
	}
	q := s[0]
	if (q != '\'' && q != '"' && q != '`') || s[len(s)-1] != q {
		return false
	}
	esc := false
	for i := 1; i < len(s)-1; i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if ch == '\\' {
			esc = true
			continue
		}
		if ch == q {
			return false
		}
	}
	return !esc
}

func unescapeBladeString(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			default:
				out.WriteByte(s[i])
			}
			continue
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

func isBladeTemplate(src string) bool {
	if strings.Contains(src, "{{--") ||
		strings.Contains(src, "{!!") ||
		strings.Contains(src, "<x-") ||
		strings.Contains(src, "<x:") {
		return true
	}
	for _, marker := range []string{
		"@extends", "@section", "@yield", "@include", "@if", "@unless",
		"@foreach", "@forelse", "@for(", "@while(", "@switch", "@csrf",
		"@method", "@error", "@class", "@style", "@props", "@component",
		"@slot", "@push", "@prepend", "@stack", "@once", "@verbatim",
		"@island", "@json", "@php", "@auth", "@guest", "@isset", "@empty",
		"@markdown", "@reactiveImportMap", "@reactiveState", "@fragment",
		"@devtoolbar", "@devToolbar", "@rawgoDevToolbar", "@inspectorToolbar",
	} {
		if strings.Contains(src, marker) {
			return true
		}
	}
	return false
}
