package view

import (
	"bytes"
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
	engine      *Engine
	sections    map[string]string
	stacks      map[string][]string
	onceSet     map[string]bool
	macros      map[string]bladeMacro
	fragments   map[string]string
	extendsName string
}

type bladeScope struct {
	vars   map[string]any
	parent *bladeScope
}

func newBladeScope(parent *bladeScope, initial map[string]any) *bladeScope {
	s := &bladeScope{
		vars:   make(map[string]any),
		parent: parent,
	}
	for k, v := range initial {
		s.setLocal(k, v)
	}
	return s
}

func (s *bladeScope) setLocal(k string, v any) {
	bare := strings.TrimPrefix(strings.TrimSpace(k), "$")
	if bare == "" {
		return
	}
	s.vars[bare] = v
	s.vars["$"+bare] = v
}

func (s *bladeScope) get(k string) (any, bool) {
	bare := strings.TrimPrefix(strings.TrimSpace(k), "$")
	for cur := s; cur != nil; cur = cur.parent {
		if v, ok := cur.vars[bare]; ok {
			return v, true
		}
		if v, ok := cur.vars[k]; ok {
			return v, true
		}
		// Case-insensitive fallback on scope keys
		for sk, sv := range cur.vars {
			if strings.EqualFold(strings.TrimPrefix(sk, "$"), bare) {
				return sv, true
			}
		}
	}
	return nil, false
}

// buildRootScope converts arbitrary Go data (such as PageData, structs, or maps)
// into a Blade root scope where both Go PascalCase fields (Title, CSRFToken, Data)
// and Blade/JS camelCase/snake_case variables ($title, title, $csrfToken, _csrf, old, errors) work.
func buildRootScope(data any) *bladeScope {
	scope := newBladeScope(nil, nil)
	scope.setLocal("__root__", data)
	if data == nil {
		return scope
	}

	populateFromValue := func(val any) {
		if val == nil {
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
				lowerFirst := strings.ToLower(sf.Name[:1]) + sf.Name[1:]
				scope.setLocal(lowerFirst, fv)
				if jsonTag := sf.Tag.Get("json"); jsonTag != "" {
					tagName := strings.Split(jsonTag, ",")[0]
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
			subScope := newBladeScope(nil, nil)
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
						lowerFirst := strings.ToLower(sf.Name[:1]) + sf.Name[1:]
						scope.setLocal(lowerFirst, fv)
					}
					_ = subScope
				}
			}
		}
	} else if pdPtr, ok := data.(*PageData); ok && pdPtr != nil {
		return buildRootScope(*pdPtr)
	}

	return scope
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
	tokens := NewBladeLexer(src).Tokenize()
	ast := NewBladeParser(tokens).Parse()
	env := &bladeRenderEnv{
		engine:    e,
		sections:  make(map[string]string),
		stacks:    make(map[string][]string),
		onceSet:   make(map[string]bool),
		macros:    make(map[string]bladeMacro),
		fragments: make(map[string]string),
	}
	scope := buildRootScope(data)
	var buf strings.Builder
	if err := env.evalNodes(ast.Children, scope, &buf); err != nil {
		return "", err
	}
	if env.extendsName != "" {
		if layoutSrc, ok := e.lookupBladeView(env.extendsName); ok && layoutSrc != "" {
			childSections := make(map[string]string, len(env.sections))
			for k, v := range env.sections {
				childSections[k] = v
			}
			layoutTokens := NewBladeLexer(layoutSrc).Tokenize()
			layoutAST := NewBladeParser(layoutTokens).Parse()
			env.extendsName = ""
			var layoutBuf strings.Builder
			scope.setLocal("__child_sections__", childSections)
			if err := env.evalNodes(layoutAST.Children, scope, &layoutBuf); err != nil {
				return "", err
			}
			return layoutBuf.String(), nil
		}
	}
	return buf.String(), nil
}

func (e *Engine) renderBladeSource(templateSource, fragmentName string, data any) (string, error) {
	tokens := NewBladeLexer(templateSource).Tokenize()
	ast := NewBladeParser(tokens).Parse()
	env := &bladeRenderEnv{
		engine:    e,
		sections:  make(map[string]string),
		stacks:    make(map[string][]string),
		onceSet:   make(map[string]bool),
		macros:    make(map[string]bladeMacro),
		fragments: make(map[string]string),
	}
	scope := buildRootScope(data)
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
		if _, ok := e.lookupBladeView(fragmentName); ok {
			return env.includeView(fragmentName, nil, scope)
		}
	}
	if e != nil && e.AutoInjectDevToolbar() {
		out = InjectDevToolbarBeforeBodyClose(out, e.RenderDevToolbar(nil))
	}
	return out, nil
}

func (env *bladeRenderEnv) renderRoot(ast *BladeNode, scope *bladeScope) (string, error) {
	var buf strings.Builder
	if err := env.evalNodes(ast.Children, scope, &buf); err != nil {
		return "", err
	}
	pageHTML := buf.String()

	layoutName := env.extendsName
	var layoutSrc string
	if layoutName != "" {
		var ok bool
		layoutSrc, ok = env.engine.lookupBladeView(layoutName)
		if !ok && env.engine.layout != "" {
			layoutSrc = env.engine.layout
		}
	} else if env.engine.layout != "" && isBladeTemplate(env.engine.layout) {
		layoutSrc = env.engine.layout
		if _, hasContent := env.sections["content"]; !hasContent && strings.TrimSpace(pageHTML) != "" {
			env.sections["content"] = pageHTML
		}
	}

	if layoutSrc != "" {
		childSections := make(map[string]string, len(env.sections))
		for k, v := range env.sections {
			childSections[k] = v
		}
		layoutTokens := NewBladeLexer(layoutSrc).Tokenize()
		layoutAST := NewBladeParser(layoutTokens).Parse()
		env.extendsName = ""
		var layoutBuf strings.Builder
		scope.setLocal("__child_sections__", childSections)
		if err := env.evalNodes(layoutAST.Children, scope, &layoutBuf); err != nil {
			return "", err
		}
		return layoutBuf.String(), nil
	}

	return pageHTML, nil
}

func (env *bladeRenderEnv) evalNodes(nodes []*BladeNode, scope *bladeScope, buf *strings.Builder) error {
	for _, node := range nodes {
		if err := env.evalNode(node, scope, buf); err != nil {
			return err
		}
	}
	return nil
}

func (env *bladeRenderEnv) evalNode(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	switch node.Type {
	case NodeText:
		buf.WriteString(node.Value)
		return nil

	case NodeInterpolation:
		val, err := env.evalExpr(node.Value, scope)
		if err != nil {
			return nil
		}
		buf.WriteString(bladeEscapeString(val))
		return nil

	case NodeRawInterpolation:
		val, err := env.evalExpr(node.Value, scope)
		if err != nil {
			return nil
		}
		buf.WriteString(bladeRawString(val))
		return nil

	case NodeComponent:
		return env.evalComponentNode(node, scope, buf)

	case NodeDirective:
		return env.evalDirectiveNode(node, scope, buf)
	}
	return nil
}

func (env *bladeRenderEnv) evalComponentNode(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	propsMap := env.parseComponentAttrs(node.Attrs, scope)

	slots := make(map[string]string)
	var defaultChildren []*BladeNode

	for _, child := range node.Children {
		if child.Type == NodeComponent && (child.Name == "slot" || strings.HasPrefix(child.Name, "slot:")) {
			slotName := "slot"
			if strings.HasPrefix(child.Name, "slot:") {
				slotName = strings.TrimPrefix(child.Name, "slot:")
			} else {
				childProps := env.parseComponentAttrs(child.Attrs, scope)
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

	var defaultBuf strings.Builder
	if err := env.evalNodes(defaultChildren, scope, &defaultBuf); err != nil {
		return err
	}
	rendered, err := env.renderComponent(node.Name, propsMap, slots, strings.TrimSpace(defaultBuf.String()), scope)
	if err != nil {
		return err
	}
	buf.WriteString(rendered)
	return nil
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
	slashName := strings.ReplaceAll(strings.ReplaceAll(cleanName, ".", "/"), ":", "/")
	bareName := strings.TrimPrefix(slashName, "components/")

	var compSrc string
	var found bool
	candidates := []string{
		"components/" + bareName,
		"components." + strings.ReplaceAll(bareName, "/", "."),
		bareName,
		cleanName,
	}
	for _, cand := range candidates {
		if src, ok := env.engine.lookupBladeView(cand); ok {
			compSrc = src
			found = true
			break
		}
	}
	if !found {
		return "", nil
	}

	attrBag := NewAttributesBag(props)
	slotsBag := NewSlotsBag(slots)
	slotHTML := SafeHTML(defaultSlot)

	compScope := newBladeScope(parentScope, props)
	compScope.setLocal("attributes", attrBag)
	compScope.setLocal("$attributes", attrBag)
	compScope.setLocal("slot", slotHTML)
	compScope.setLocal("$slot", slotHTML)
	compScope.setLocal("slots", slotsBag)
	compScope.setLocal("$slots", slotsBag)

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

	tokens := NewBladeLexer(compSrc).Tokenize()
	ast := NewBladeParser(tokens).Parse()
	var buf strings.Builder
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
			if _, ok := env.engine.lookupBladeView(vName); ok {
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
		buf.WriteString(string(ReactiveImportMap(prefix)))
		return nil

	case "frontendImportMap":
		prefix := "/_frontend"
		if strings.TrimSpace(node.Args) != "" {
			pv, _ := env.evalExpr(node.Args, scope)
			if s := strings.TrimSpace(fmt.Sprint(pv)); s != "" {
				prefix = s
			}
		}
		buf.WriteString(string(FrontendImportMap(prefix)))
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
			buf.WriteString(string(script))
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
		if env.engine.assets != nil {
			buf.WriteString(`<script type="module" src="` + env.engine.assets.Path("rawgo-reactive.js") + `" defer></script>`)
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
	src, ok := env.engine.lookupBladeView(viewName)
	if !ok {
		return "", ErrTemplateNotFound
	}
	childScope := newBladeScope(parentScope, extra)
	tokens := NewBladeLexer(src).Tokenize()
	ast := NewBladeParser(tokens).Parse()
	var buf strings.Builder
	if err := env.evalNodes(ast.Children, childScope, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

type bladeEntry struct {
	Key any
	Val any
}

func (env *bladeRenderEnv) evalForeach(node *BladeNode, scope *bladeScope, buf *strings.Builder, isForelse bool) error {
	args := strings.TrimSpace(node.Args)
	asIdx := findKeywordAsOutsideQuotes(args)
	if asIdx == -1 {
		return nil
	}
	collExpr := strings.TrimSpace(args[:asIdx])
	varsExpr := strings.TrimSpace(args[asIdx+4:])

	var keyVar, valVar string
	arrowIdx := findTopLevelArrow(varsExpr)
	if arrowIdx != -1 {
		keyVar = strings.TrimPrefix(strings.TrimSpace(varsExpr[:arrowIdx]), "$")
		valVar = strings.TrimPrefix(strings.TrimSpace(varsExpr[arrowIdx+2:]), "$")
	} else {
		valVar = strings.TrimPrefix(strings.TrimSpace(varsExpr), "$")
	}

	collVal, _ := env.evalExpr(collExpr, scope)
	entries := bladeToEntries(collVal)
	if len(entries) == 0 {
		if isForelse {
			return env.evalNodes(node.EmptyChildren, scope, buf)
		}
		return nil
	}

	var parentLoop *LoopMeta
	if pl, ok := scope.get("$loop"); ok {
		parentLoop, _ = pl.(*LoopMeta)
	}
	depth := 1
	if parentLoop != nil {
		depth = parentLoop.Depth + 1
	}

	total := len(entries)
	for i, entry := range entries {
		loopMeta := &LoopMeta{
			Index:     i,
			Iteration: i + 1,
			Remaining: total - i - 1,
			Count:     total,
			First:     i == 0,
			Last:      i == total-1,
			Even:      (i+1)%2 == 0,
			Odd:       (i+1)%2 == 1,
			Depth:     depth,
			Parent:    parentLoop,
		}
		iterScope := newBladeScope(scope, nil)
		iterScope.setLocal("loop", loopMeta)
		if keyVar != "" {
			iterScope.setLocal(keyVar, entry.Key)
		}
		if valVar != "" {
			iterScope.setLocal(valVar, entry.Val)
		}

		err := env.evalNodes(node.Children, iterScope, buf)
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
}

func (env *bladeRenderEnv) evalFor(node *BladeNode, scope *bladeScope, buf *strings.Builder) error {
	parts := strings.Split(node.Args, ";")
	if len(parts) != 3 {
		return nil
	}
	forScope := newBladeScope(scope, nil)
	_, _ = env.evalExpr(strings.TrimSpace(parts[0]), forScope)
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
		_, _ = env.evalExpr(strings.TrimSpace(parts[2]), forScope)
	}
	return nil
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
		last, _ = env.evalExpr(s, scope)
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

// evalExpr evaluates a Blade/JS/Go template expression against scope.
func (env *bladeRenderEnv) evalExpr(raw string, scope *bladeScope) (any, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}

	// Strip outer balanced parentheses
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		inner, endPos := readBalancedParens(s, 0)
		if endPos == len(s) {
			s = strings.TrimSpace(inner)
		} else {
			break
		}
	}

	// 1. Increment / Decrement: $i++, i++, ++$i, $i--
	if strings.HasSuffix(s, "++") || strings.HasSuffix(s, "--") {
		isInc := strings.HasSuffix(s, "++")
		varName := strings.TrimSpace(s[:len(s)-2])
		cur, _ := env.evalExpr(varName, scope)
		next := bladeToFloat(cur) + 1
		if !isInc {
			next = bladeToFloat(cur) - 1
		}
		if float64(int64(next)) == next {
			scope.setLocal(varName, int(next))
		} else {
			scope.setLocal(varName, next)
		}
		return cur, nil
	}
	if strings.HasPrefix(s, "++") || strings.HasPrefix(s, "--") {
		isInc := strings.HasPrefix(s, "++")
		varName := strings.TrimSpace(s[2:])
		cur, _ := env.evalExpr(varName, scope)
		next := bladeToFloat(cur) + 1
		if !isInc {
			next = bladeToFloat(cur) - 1
		}
		var res any = next
		if float64(int64(next)) == next {
			res = int(next)
		}
		scope.setLocal(varName, res)
		return res, nil
	}

	// 2. Variable assignment: $x = expr or let x = expr
	if assignIdx := findTopLevelAssignment(s); assignIdx != -1 {
		lhs := strings.TrimSpace(s[:assignIdx])
		for _, kw := range []string{"let ", "const ", "var "} {
			if strings.HasPrefix(lhs, kw) {
				lhs = strings.TrimSpace(strings.TrimPrefix(lhs, kw))
			}
		}
		rhs := strings.TrimSpace(s[assignIdx+1:])
		val, err := env.evalExpr(rhs, scope)
		if err != nil {
			return nil, err
		}
		scope.setLocal(lhs, val)
		return val, nil
	}

	// 3. Ternary & Elvis: cond ? a : b or a ?: b
	if qIdx := findTopLevelOperator(s, "?"); qIdx != -1 {
		// Make sure it's not ?? or ?.
		if (qIdx+1 >= len(s) || (s[qIdx+1] != '?' && s[qIdx+1] != '.')) && (qIdx == 0 || s[qIdx-1] != '?') {
			condStr := strings.TrimSpace(s[:qIdx])
			rest := strings.TrimSpace(s[qIdx+1:])
			if strings.HasPrefix(rest, ":") {
				// Elvis operator: a ?: b
				lhsVal, _ := env.evalExpr(condStr, scope)
				if bladeIsTruthy(lhsVal) {
					return lhsVal, nil
				}
				return env.evalExpr(strings.TrimSpace(rest[1:]), scope)
			}
			cIdx := findTopLevelColon(rest)
			if cIdx != -1 {
				condVal, _ := env.evalExpr(condStr, scope)
				if bladeIsTruthy(condVal) {
					return env.evalExpr(rest[:cIdx], scope)
				}
				return env.evalExpr(rest[cIdx+1:], scope)
			}
		}
	}

	// 4. Nullish coalescing: a ?? b
	if idx := findTopLevelOperator(s, "??"); idx != -1 {
		lhs, _ := env.evalExpr(s[:idx], scope)
		if lhs != nil && lhs != "" {
			return lhs, nil
		}
		return env.evalExpr(s[idx+2:], scope)
	}

	// 5. Logical OR: || or ` or `
	if idx := findTopLevelOperator(s, "||"); idx != -1 {
		lhs, _ := env.evalExpr(s[:idx], scope)
		if bladeIsTruthy(lhs) {
			return true, nil
		}
		rhs, _ := env.evalExpr(s[idx+2:], scope)
		return bladeIsTruthy(rhs), nil
	}
	if idx := findTopLevelWordOperator(s, "or"); idx != -1 {
		lhs, _ := env.evalExpr(s[:idx], scope)
		if bladeIsTruthy(lhs) {
			return true, nil
		}
		rhs, _ := env.evalExpr(s[idx+2:], scope)
		return bladeIsTruthy(rhs), nil
	}

	// 6. Logical AND: && or ` and `
	if idx := findTopLevelOperator(s, "&&"); idx != -1 {
		lhs, _ := env.evalExpr(s[:idx], scope)
		if !bladeIsTruthy(lhs) {
			return false, nil
		}
		rhs, _ := env.evalExpr(s[idx+2:], scope)
		return bladeIsTruthy(rhs), nil
	}
	if idx := findTopLevelWordOperator(s, "and"); idx != -1 {
		lhs, _ := env.evalExpr(s[:idx], scope)
		if !bladeIsTruthy(lhs) {
			return false, nil
		}
		rhs, _ := env.evalExpr(s[idx+3:], scope)
		return bladeIsTruthy(rhs), nil
	}

	// 7. Equality & Comparison: ===, !==, ==, !=, <=, >=, <, >
	for _, op := range []string{"===", "!==", "==", "!=", "<=", ">=", "<", ">"} {
		if idx := findTopLevelComparison(s, op); idx != -1 {
			lhs, _ := env.evalExpr(s[:idx], scope)
			rhs, _ := env.evalExpr(s[idx+len(op):], scope)
			switch op {
			case "===", "==":
				return bladeEqual(lhs, rhs), nil
			case "!==", "!=":
				return !bladeEqual(lhs, rhs), nil
			case "<":
				return bladeCompare(lhs, rhs) < 0, nil
			case "<=":
				return bladeCompare(lhs, rhs) <= 0, nil
			case ">":
				return bladeCompare(lhs, rhs) > 0, nil
			case ">=":
				return bladeCompare(lhs, rhs) >= 0, nil
			}
		}
	}

	// 8. Additive: +, -
	if idx := findTopLevelAdditive(s); idx != -1 {
		op := s[idx]
		lhs, _ := env.evalExpr(s[:idx], scope)
		rhs, _ := env.evalExpr(s[idx+1:], scope)
		if op == '+' {
			if _, okL := lhs.(string); okL {
				return fmt.Sprint(lhs) + fmt.Sprint(rhs), nil
			}
			if _, okR := rhs.(string); okR {
				return fmt.Sprint(lhs) + fmt.Sprint(rhs), nil
			}
			sum := bladeToFloat(lhs) + bladeToFloat(rhs)
			if float64(int64(sum)) == sum {
				return int(sum), nil
			}
			return sum, nil
		}
		diff := bladeToFloat(lhs) - bladeToFloat(rhs)
		if float64(int64(diff)) == diff {
			return int(diff), nil
		}
		return diff, nil
	}

	// 9. Multiplicative: *, /, %
	if idx := findTopLevelMultiplicative(s); idx != -1 {
		op := s[idx]
		lhs, _ := env.evalExpr(s[:idx], scope)
		rhs, _ := env.evalExpr(s[idx+1:], scope)
		lf, rf := bladeToFloat(lhs), bladeToFloat(rhs)
		switch op {
		case '*':
			res := lf * rf
			if float64(int64(res)) == res {
				return int(res), nil
			}
			return res, nil
		case '/':
			if rf == 0 {
				return 0, nil
			}
			return lf / rf, nil
		case '%':
			if int(rf) == 0 {
				return 0, nil
			}
			return int(lf) % int(rf), nil
		}
	}

	// 10. Unary: !, not, -
	if strings.HasPrefix(s, "!") {
		v, _ := env.evalExpr(s[1:], scope)
		return !bladeIsTruthy(v), nil
	}
	if strings.HasPrefix(s, "not ") {
		v, _ := env.evalExpr(s[4:], scope)
		return !bladeIsTruthy(v), nil
	}
	if strings.HasPrefix(s, "-") && len(s) > 1 && (s[1] < '0' || s[1] > '9') {
		v, _ := env.evalExpr(s[1:], scope)
		neg := -bladeToFloat(v)
		if float64(int64(neg)) == neg {
			return int(neg), nil
		}
		return neg, nil
	}

	// 11. Literals: string, boolean, null, number, array/map, object
	if isSingleStringLiteral(s) {
		return unescapeBladeString(s[1 : len(s)-1]), nil
	}
	switch s {
	case "true", "TRUE":
		return true, nil
	case "false", "FALSE":
		return false, nil
	case "null", "NULL", "nil", "undefined":
		return nil, nil
	case ".", "$":
		v, _ := scope.get("__root__")
		return v, nil
	}
	if iv, err := strconv.Atoi(s); err == nil {
		return iv, nil
	}
	if fv, err := strconv.ParseFloat(s, 64); err == nil {
		return fv, nil
	}

	// Array or PHP associative array literal: [...]
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return env.evalArrayOrMapLiteral(s[1:len(s)-1], scope, true)
	}
	// Object literal: {...}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return env.evalArrayOrMapLiteral(s[1:len(s)-1], scope, false)
	}

	// 12. Chained path / function / method / index evaluation
	return env.evalPathOrCall(s, scope)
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
	evalArg := func(i int) any {
		if i >= len(argExprs) {
			return nil
		}
		v, _ := env.evalExpr(argExprs[i], scope)
		return v
	}

	switch name {
	case "asset":
		p := fmt.Sprint(evalArg(0))
		if env.engine != nil && env.engine.assets != nil {
			return env.engine.assets.Path(p), nil
		}
		if strings.HasPrefix(p, "/") {
			return p, nil
		}
		return "/assets/" + p, nil

	case "old", "oldValue":
		if len(argExprs) >= 2 {
			// Support both old('email', 'default') and Go-template style oldValue(Old, 'email', 'default')
			if len(argExprs) >= 3 {
				field := fmt.Sprint(evalArg(1))
				fallback := fmt.Sprint(evalArg(2))
				return env.oldValue(field, fallback, scope), nil
			}
			field := fmt.Sprint(evalArg(0))
			fallback := fmt.Sprint(evalArg(1))
			return env.oldValue(field, fallback, scope), nil
		}
		field := fmt.Sprint(evalArg(0))
		return env.oldValue(field, "", scope), nil

	case "hasError", "error":
		fieldIdx := 0
		if len(argExprs) >= 2 {
			fieldIdx = 1
		}
		field := fmt.Sprint(evalArg(fieldIdx))
		_, ok := env.fieldError(field, scope)
		return ok, nil

	case "fieldError", "getError":
		fieldIdx := 0
		if len(argExprs) >= 2 {
			fieldIdx = 1
		}
		field := fmt.Sprint(evalArg(fieldIdx))
		msg, _ := env.fieldError(field, scope)
		return msg, nil

	case "ariaInvalid":
		fieldIdx := 0
		if len(argExprs) >= 2 {
			fieldIdx = 1
		}
		field := fmt.Sprint(evalArg(fieldIdx))
		if _, ok := env.fieldError(field, scope); ok {
			return SafeHTML(`aria-invalid="true"`), nil
		}
		return SafeHTML(""), nil

	case "entangle":
		field := strings.TrimSpace(fmt.Sprint(evalArg(0)))
		if field == "" {
			return SafeHTML(""), nil
		}
		isLive := len(argExprs) >= 2 && bladeIsTruthy(evalArg(1))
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
		if len(argExprs) >= 1 {
			if s := fmt.Sprint(evalArg(0)); s != "" {
				tok = s
			}
		}
		escaped := template.HTMLEscapeString(tok)
		return SafeHTML(`<input type="hidden" name="_csrf" value="` + escaped + `">`), nil

	case "methodField", "method_field":
		m := strings.ToUpper(strings.TrimSpace(fmt.Sprint(evalArg(0))))
		escaped := template.HTMLEscapeString(m)
		return SafeHTML(`<input type="hidden" name="_method" value="` + escaped + `">`), nil

	case "count", "len", "length":
		return len(bladeToEntries(evalArg(0))), nil

	case "empty", "isEmpty":
		return bladeIsEmpty(evalArg(0)), nil

	case "isset":
		return evalArg(0) != nil, nil

	case "upper", "strtoupper":
		return strings.ToUpper(fmt.Sprint(evalArg(0))), nil

	case "lower", "strtolower":
		return strings.ToLower(fmt.Sprint(evalArg(0))), nil

	case "ucfirst", "capitalize":
		return bladeCapitalize(fmt.Sprint(evalArg(0))), nil

	case "trim":
		return strings.TrimSpace(fmt.Sprint(evalArg(0))), nil

	case "join", "implode":
		entries := bladeToEntries(evalArg(0))
		sep := ""
		if len(argExprs) >= 2 {
			sep = fmt.Sprint(evalArg(1))
		}
		strs := make([]string, 0, len(entries))
		for _, e := range entries {
			strs = append(strs, fmt.Sprint(e.Val))
		}
		return strings.Join(strs, sep), nil

	case "json":
		return SafeHTML(bladeSafeJSON(evalArg(0))), nil

	case "safeHtml", "raw":
		return SafeHTML(fmt.Sprint(evalArg(0))), nil

	case "reactiveImportMap":
		prefix := "/reactive"
		if len(argExprs) >= 1 {
			if s := strings.TrimSpace(fmt.Sprint(evalArg(0))); s != "" {
				prefix = s
			}
		}
		return SafeHTML(ReactiveImportMap(prefix)), nil

	case "reactiveState":
		var stateMap, sigMap map[string]any
		if len(argExprs) >= 1 {
			stateMap = toStringAnyMap(evalArg(0))
		}
		if len(argExprs) >= 2 {
			sigMap = toStringAnyMap(evalArg(1))
		}
		script, _ := ReactiveStateScript(stateMap, sigMap, nil, "rawgo-v1")
		return SafeHTML(script), nil
	}

	// Check macros
	if macro, ok := env.macros[strings.TrimPrefix(name, "$")]; ok {
		out, err := env.invokeMacro(macro, argExprs, scope)
		return SafeHTML(out), err
	}

	// Check Engine.funcs
	if env.engine != nil {
		env.engine.mu.RLock()
		fn, ok := env.engine.funcs[name]
		env.engine.mu.RUnlock()
		if ok && fn != nil {
			return env.invokeCallable(fn, rawArgs, scope), nil
		}
	}

	return nil, nil
}

func (env *bladeRenderEnv) invokeMethod(target any, methodName string, rawArgs string, scope *bladeScope) any {
	argExprs := splitTopLevelCSV(rawArgs)
	args := make([]any, 0, len(argExprs))
	for _, ae := range argExprs {
		v, _ := env.evalExpr(ae, scope)
		args = append(args, v)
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
				return bag.Has(fmt.Sprint(args[0]))
			}
			return false
		case "get":
			if len(args) == 1 {
				return bag.Get(fmt.Sprint(args[0]))
			} else if len(args) >= 2 {
				return bag.Get(fmt.Sprint(args[0]), args[1])
			}
			return nil
		}
	}

	if sb, ok := target.(*SlotsBag); ok {
		switch strings.ToLower(methodName) {
		case "has":
			if len(args) > 0 {
				return sb.Has(fmt.Sprint(args[0]))
			}
			return false
		case "any":
			return sb.Any()
		case "render":
			if len(args) == 1 {
				return sb.Render(fmt.Sprint(args[0]))
			} else if len(args) >= 2 {
				return sb.Render(fmt.Sprint(args[0]), fmt.Sprint(args[1]))
			}
			return SafeHTML("")
		}
	}

	// Reflection method call on struct/pointer
	rv := reflect.ValueOf(target)
	if !rv.IsValid() {
		return nil
	}
	m := rv.MethodByName(methodName)
	if !m.IsValid() {
		m = rv.MethodByName(bladeCapitalize(methodName))
	}
	if m.IsValid() {
		return callReflectFunc(m, args)
	}
	return nil
}

func (env *bladeRenderEnv) invokeCallable(fn any, rawArgs string, scope *bladeScope) any {
	rv := reflect.ValueOf(fn)
	if !rv.IsValid() || rv.Kind() != reflect.Func {
		return fn
	}
	argExprs := splitTopLevelCSV(rawArgs)
	args := make([]any, 0, len(argExprs))
	for _, ae := range argExprs {
		v, _ := env.evalExpr(ae, scope)
		args = append(args, v)
	}
	return callReflectFunc(rv, args)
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
	if target == nil {
		return nil
	}
	switch v := target.(type) {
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
				tagName := strings.Split(jsonTag, ",")[0]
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
		i := int(bladeToFloat(idx))
		if i >= 0 && i < rv.Len() {
			return rv.Index(i).Interface()
		}
		return nil
	default:
		return bladeLookupProp(target, fmt.Sprint(idx))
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
	return template.HTMLEscapeString(fmt.Sprint(val))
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
	return fmt.Sprint(val)
}

func bladeSafeJSON(val any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(val); err != nil {
		return "null"
	}
	raw := strings.TrimSuffix(buf.String(), "\n")
	raw = strings.ReplaceAll(raw, "<", `\u003c`)
	raw = strings.ReplaceAll(raw, ">", `\u003e`)
	raw = strings.ReplaceAll(raw, "&", `\u0026`)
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
	case int64:
		return v == 0
	case float64:
		return v == 0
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

func bladeEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if af, okA := bladeTryFloat(a); okA {
		if bf, okB := bladeTryFloat(b); okB {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func bladeCompare(a, b any) int {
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
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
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
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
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
		"@reactiveImportMap", "@reactiveState", "@fragment",
		"@devtoolbar", "@devToolbar", "@rawgoDevToolbar", "@inspectorToolbar",
	} {
		if strings.Contains(src, marker) {
			return true
		}
	}
	return false
}
