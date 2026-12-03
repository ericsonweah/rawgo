package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ============================================================================
// V40 Suite 1: WordPress Interactivity API — server-side directive processing
// (`wp_interactivity_process_directives`), `wp_interactivity_state` /
// `wp_interactivity_config` hydration & interactive custom blocks.
// ============================================================================

// SetInteractivityState merges server state for a store namespace (`wp_interactivity_state`). Values may be
// JSON-compatible data or derived-state functions (`func() any` / `func(context map[string]any) any`), which are
// evaluated during server rendering but never serialized to the client.
func (p *Panel) SetInteractivityState(namespace string, state map[string]any) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.v40IAState == nil {
		p.v40IAState = make(map[string]map[string]any)
	}
	cur := p.v40IAState[ns]
	if cur == nil {
		cur = make(map[string]any, len(state))
		p.v40IAState[ns] = cur
	}
	for k, v := range state {
		cur[k] = v
	}
}

// SetInteractivityConfig merges immutable client configuration for a namespace (`wp_interactivity_config`).
func (p *Panel) SetInteractivityConfig(namespace string, cfg map[string]any) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.v40IAConfig == nil {
		p.v40IAConfig = make(map[string]map[string]any)
	}
	cur := p.v40IAConfig[ns]
	if cur == nil {
		cur = make(map[string]any, len(cfg))
		p.v40IAConfig[ns] = cur
	}
	for k, v := range cfg {
		cur[k] = v
	}
}

func (p *Panel) interactivitySnapshot() (map[string]map[string]any, map[string]map[string]any) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	clone := func(src map[string]map[string]any) map[string]map[string]any {
		out := make(map[string]map[string]any, len(src))
		for ns, m := range src {
			cp := make(map[string]any, len(m))
			for k, v := range m {
				cp[k] = v
			}
			out[ns] = cp
		}
		return out
	}
	return clone(p.v40IAState), clone(p.v40IAConfig)
}

var iaVoidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true,
}

var iaRawTextElements = map[string]bool{"script": true, "style": true, "textarea": true, "title": true}

type iaAttr struct {
	name     string
	value    string
	hasValue bool
}

type iaTag struct {
	name        string
	attrs       []iaAttr
	selfClosing bool
	raw         string
}

func (t *iaTag) get(name string) (string, bool) {
	for _, a := range t.attrs {
		if a.name == name {
			return a.value, true
		}
	}
	return "", false
}

func (t *iaTag) set(name, value string, hasValue bool) {
	for i := range t.attrs {
		if t.attrs[i].name == name {
			t.attrs[i].value, t.attrs[i].hasValue = value, hasValue
			return
		}
	}
	t.attrs = append(t.attrs, iaAttr{name: name, value: value, hasValue: hasValue})
}

func (t *iaTag) remove(name string) {
	t.attrs = slices.DeleteFunc(t.attrs, func(a iaAttr) bool { return a.name == name })
}

func (t *iaTag) serialize() string {
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(t.name)
	for _, a := range t.attrs {
		b.WriteByte(' ')
		b.WriteString(a.name)
		if a.hasValue {
			b.WriteString(`="`)
			b.WriteString(html.EscapeString(a.value))
			b.WriteByte('"')
		}
	}
	if t.selfClosing {
		b.WriteString(" /")
	}
	b.WriteByte('>')
	return b.String()
}

func isIASpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

func isIANameChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == ':' || c == '_'
}

// parseIATag parses one start tag at s[0] == '<' (RawGo-owned minimal HTML tokenizer; zero external parsers).
func parseIATag(s string) (iaTag, int, bool) {
	i := 1
	for i < len(s) && isIANameChar(s[i]) {
		i++
	}
	if i == 1 {
		return iaTag{}, 0, false
	}
	t := iaTag{name: strings.ToLower(s[1:i])}
	for i < len(s) {
		for i < len(s) && isIASpace(s[i]) {
			i++
		}
		if i >= len(s) {
			return iaTag{}, 0, false
		}
		switch {
		case s[i] == '>':
			t.raw = s[:i+1]
			return t, i + 1, true
		case s[i] == '/' && i+1 < len(s) && s[i+1] == '>':
			t.selfClosing = true
			t.raw = s[:i+2]
			return t, i + 2, true
		case s[i] == '/':
			i++
			continue
		}
		start := i
		for i < len(s) && !isIASpace(s[i]) && s[i] != '=' && s[i] != '>' && s[i] != '/' {
			i++
		}
		name := strings.ToLower(s[start:i])
		for i < len(s) && isIASpace(s[i]) {
			i++
		}
		if i < len(s) && s[i] == '=' {
			i++
			for i < len(s) && isIASpace(s[i]) {
				i++
			}
			if i >= len(s) {
				return iaTag{}, 0, false
			}
			var val string
			if q := s[i]; q == '"' || q == '\'' {
				end := strings.IndexByte(s[i+1:], q)
				if end < 0 {
					return iaTag{}, 0, false
				}
				val = s[i+1 : i+1+end]
				i += end + 2
			} else {
				vs := i
				for i < len(s) && !isIASpace(s[i]) && s[i] != '>' {
					i++
				}
				val = s[vs:i]
			}
			t.attrs = append(t.attrs, iaAttr{name: name, value: html.UnescapeString(val), hasValue: true})
		} else if name != "" {
			t.attrs = append(t.attrs, iaAttr{name: name})
		}
	}
	return iaTag{}, 0, false
}

// captureIARawUntilEnd returns the raw content up to (not including) `</name` and the bytes consumed including
// the end tag; nested same-name elements are counted for `template`.
func captureIARawUntilEnd(s, name string, nested bool) (string, int) {
	lower := strings.ToLower(s)
	open, closeTag := "<"+name, "</"+name
	depth := 1
	for i := 0; i < len(lower); {
		j := strings.IndexByte(lower[i:], '<')
		if j < 0 {
			break
		}
		k := i + j
		switch {
		case strings.HasPrefix(lower[k:], closeTag) && (k+len(closeTag) >= len(lower) || !isIANameChar(lower[k+len(closeTag)])):
			depth--
			if depth == 0 {
				gt := strings.IndexByte(lower[k:], '>')
				if gt < 0 {
					return s, len(s)
				}
				return s[:k], k + gt + 1
			}
		case nested && strings.HasPrefix(lower[k:], open) && k+len(open) < len(lower) && !isIANameChar(lower[k+len(open)]):
			depth++
		}
		i = k + 1
	}
	return s, len(s)
}

type iaProcessor struct {
	src      string
	pos      int
	states   map[string]map[string]any
	nsStack  []string
	ctxStack []map[string]map[string]any
	open     []string
	used     map[string]bool
	markTop  bool
}

func (ip *iaProcessor) currentNS() string {
	if len(ip.nsStack) == 0 {
		return ""
	}
	return ip.nsStack[len(ip.nsStack)-1]
}

func (ip *iaProcessor) currentCtx() map[string]map[string]any {
	if len(ip.ctxStack) == 0 {
		return map[string]map[string]any{}
	}
	return ip.ctxStack[len(ip.ctxStack)-1]
}

func iaLookup(cur any, key string) any {
	switch v := cur.(type) {
	case map[string]any:
		return v[key]
	case Record:
		return v[key]
	case map[string]string:
		if s, ok := v[key]; ok {
			return s
		}
		return nil
	case []any:
		if key == "length" {
			return float64(len(v))
		}
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(v) {
			return v[i]
		}
	case []string:
		if key == "length" {
			return float64(len(v))
		}
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(v) {
			return v[i]
		}
	case string:
		if key == "length" {
			return float64(utf8.RuneCountInString(v))
		}
	}
	return nil
}

// eval resolves `state.a.b`, `context.item.title`, `!state.isOpen` and `other/ns::state.x` references.
func (ip *iaProcessor) eval(expr string) (any, bool) {
	e := strings.TrimSpace(expr)
	neg := false
	for strings.HasPrefix(e, "!") {
		neg = !neg
		e = strings.TrimSpace(e[1:])
	}
	ns := ip.currentNS()
	if i := strings.Index(e, "::"); i >= 0 {
		ns, e = e[:i], e[i+2:]
	}
	parts := strings.Split(e, ".")
	var cur any
	ctx := ip.currentCtx()[ns]
	switch parts[0] {
	case "state":
		cur = ip.states[ns]
	case "context":
		cur = ctx
	default:
		return nil, false
	}
	if cur == nil {
		return nil, false
	}
	for _, part := range parts[1:] {
		cur = iaLookup(cur, part)
		switch fn := cur.(type) {
		case func() any:
			cur = fn()
		case func(map[string]any) any:
			cur = fn(ctx)
		}
	}
	if neg {
		return !iaTruthy(cur), true
	}
	return cur, true
}

// iaTruthy mirrors JavaScript truthiness (only false, 0, NaN, "", null/undefined are falsy).
func iaTruthy(v any) bool {
	switch tv := v.(type) {
	case nil:
		return false
	case bool:
		return tv
	case string:
		return tv != ""
	case float64:
		return tv != 0 && !math.IsNaN(tv)
	case float32:
		return tv != 0
	case int:
		return tv != 0
	case int64:
		return tv != 0
	case json.Number:
		f, err := tv.Float64()
		return err == nil && f != 0
	default:
		return true
	}
}

func iaStringify(v any) (string, bool) {
	switch tv := v.(type) {
	case nil:
		return "", true
	case string:
		return tv, true
	case bool:
		return strconv.FormatBool(tv), true
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(tv), 'f', -1, 32), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case json.Number:
		return tv.String(), true
	default:
		return "", false // objects/arrays are not rendered as text (WordPress parity)
	}
}

func iaKebabToCamel(s string) string {
	parts := strings.Split(s, "-")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

func iaSetBound(t *iaTag, target string, val any) {
	if target == "" || target == "style" || strings.HasPrefix(target, "on") {
		return // never bind inline styles or event handlers (strict CSP)
	}
	switch v := val.(type) {
	case nil:
		t.remove(target)
		return
	case bool:
		switch {
		case strings.HasPrefix(target, "aria-") || strings.HasPrefix(target, "data-"):
			t.set(target, strconv.FormatBool(v), true)
		case v:
			t.set(target, "", false)
		default:
			t.remove(target)
		}
		return
	}
	s, ok := iaStringify(val)
	if !ok {
		return
	}
	if (target == "href" || target == "src" || target == "action" || target == "formaction" || target == "poster") && !IsSafeHrefOrSrc(s) {
		t.remove(target)
		return
	}
	t.set(target, s, true)
}

func iaToggleClass(t *iaTag, cls string, on bool) {
	cur, _ := t.get("class")
	fields := strings.Fields(cur)
	has := slices.Contains(fields, cls)
	switch {
	case on && !has:
		fields = append(fields, cls)
	case !on && has:
		fields = slices.DeleteFunc(fields, func(f string) bool { return f == cls })
	default:
		return
	}
	if len(fields) == 0 {
		t.remove("class")
		return
	}
	t.set("class", strings.Join(fields, " "), true)
}

func parseIANamespace(v string) string {
	s := strings.TrimSpace(v)
	if strings.HasPrefix(s, "{") {
		var obj struct {
			Namespace string `json:"namespace"`
		}
		if json.Unmarshal([]byte(s), &obj) == nil {
			return strings.TrimSpace(obj.Namespace)
		}
		return ""
	}
	return s
}

func parseIAContext(v, curNS string) (string, map[string]any) {
	s := strings.TrimSpace(v)
	ns := curNS
	if i := strings.Index(s, "::"); i >= 0 && i < strings.IndexByte(s+"{", '{') {
		ns, s = strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+2:])
	}
	var obj map[string]any
	if json.Unmarshal([]byte(s), &obj) != nil {
		return ns, nil
	}
	return ns, obj
}

func iaToItems(v any) []any {
	switch tv := v.(type) {
	case []any:
		return tv
	case []string:
		out := make([]any, len(tv))
		for i, s := range tv {
			out[i] = s
		}
		return out
	case []map[string]any:
		out := make([]any, len(tv))
		for i, m := range tv {
			out[i] = m
		}
		return out
	case nil:
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// children processes nodes until the end tag of `parent` (consumed, not written), EOF, or an ancestor's end tag.
func (ip *iaProcessor) children(out *strings.Builder, parent string) {
	for ip.pos < len(ip.src) {
		lt := strings.IndexByte(ip.src[ip.pos:], '<')
		if lt < 0 {
			out.WriteString(ip.src[ip.pos:])
			ip.pos = len(ip.src)
			return
		}
		out.WriteString(ip.src[ip.pos : ip.pos+lt])
		ip.pos += lt
		rest := ip.src[ip.pos:]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				out.WriteString(rest)
				ip.pos = len(ip.src)
				return
			}
			out.WriteString(rest[:end+7])
			ip.pos += end + 7
		case strings.HasPrefix(rest, "</"):
			gt := strings.IndexByte(rest, '>')
			if gt < 0 {
				out.WriteString(rest)
				ip.pos = len(ip.src)
				return
			}
			name := strings.ToLower(strings.TrimSpace(rest[2:gt]))
			if i := strings.IndexFunc(name, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }); i >= 0 {
				name = name[:i]
			}
			if parent != "" && name == parent {
				ip.pos += gt + 1
				return
			}
			if slices.Contains(ip.open, name) {
				return // implicitly closes the current element
			}
			out.WriteString(rest[:gt+1])
			ip.pos += gt + 1
		case strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?"):
			gt := strings.IndexByte(rest, '>')
			if gt < 0 {
				out.WriteString(rest)
				ip.pos = len(ip.src)
				return
			}
			out.WriteString(rest[:gt+1])
			ip.pos += gt + 1
		default:
			if len(rest) < 2 || !((rest[1] >= 'a' && rest[1] <= 'z') || (rest[1] >= 'A' && rest[1] <= 'Z')) {
				out.WriteByte('<')
				ip.pos++
				continue
			}
			tag, n, ok := parseIATag(rest)
			if !ok {
				out.WriteString(rest)
				ip.pos = len(ip.src)
				return
			}
			ip.pos += n
			ip.element(out, tag)
		}
	}
}

func (ip *iaProcessor) element(out *strings.Builder, tag iaTag) {
	nsDepth, ctxDepth := len(ip.nsStack), len(ip.ctxStack)
	defer func() {
		ip.nsStack = ip.nsStack[:nsDepth]
		ip.ctxStack = ip.ctxStack[:ctxDepth]
	}()
	if v, ok := tag.get("data-wp-interactive"); ok {
		if ns := parseIANamespace(v); ns != "" {
			ip.nsStack = append(ip.nsStack, ns)
			ip.used[ns] = true
		}
	}
	if v, ok := tag.get("data-wp-context"); ok {
		ns, obj := parseIAContext(v, ip.currentNS())
		if obj != nil {
			parent := ip.currentCtx()
			next := make(map[string]map[string]any, len(parent)+1)
			for k, m := range parent {
				next[k] = m
			}
			merged := make(map[string]any, len(parent[ns])+len(obj))
			for k, val := range parent[ns] {
				merged[k] = val
			}
			for k, val := range obj {
				merged[k] = val
			}
			next[ns] = merged
			ip.ctxStack = append(ip.ctxStack, next)
		}
	}
	if tag.name == "template" {
		if expr, ok := iaEachExpr(&tag); ok {
			ip.each(out, tag, expr)
			return
		}
	}

	modified := false
	for _, a := range slices.Clone(tag.attrs) {
		switch {
		case strings.HasPrefix(a.name, "data-wp-bind--"):
			if v, ok := ip.eval(a.value); ok {
				iaSetBound(&tag, strings.TrimPrefix(a.name, "data-wp-bind--"), v)
				modified = true
			}
		case strings.HasPrefix(a.name, "data-wp-class--"):
			if v, ok := ip.eval(a.value); ok {
				iaToggleClass(&tag, strings.TrimPrefix(a.name, "data-wp-class--"), iaTruthy(v))
				modified = true
			}
		}
	}
	void := iaVoidElements[tag.name] || tag.selfClosing
	textVal, textOK := "", false
	if expr, ok := tag.get("data-wp-text"); ok && !void {
		if v, okE := ip.eval(expr); okE {
			textVal, textOK = iaStringify(v)
		}
	}
	if ip.markTop && len(ip.open) == 0 {
		tag.set("data-wp-each-child", "", false)
		modified = true
	}
	if modified {
		out.WriteString(tag.serialize())
	} else {
		out.WriteString(tag.raw)
	}
	if void {
		return
	}
	if iaRawTextElements[tag.name] {
		inner, n := captureIARawUntilEnd(ip.src[ip.pos:], tag.name, false)
		out.WriteString(inner)
		out.WriteString("</" + tag.name + ">")
		ip.pos += n
		return
	}
	ip.open = append(ip.open, tag.name)
	if textOK {
		var discard strings.Builder
		ip.children(&discard, tag.name)
		out.WriteString(html.EscapeString(textVal))
	} else {
		ip.children(out, tag.name)
	}
	ip.open = ip.open[:len(ip.open)-1]
	out.WriteString("</" + tag.name + ">")
}

// iaEachExpr returns the `data-wp-each` / `data-wp-each--{item}` expression of a template tag.
func iaEachExpr(t *iaTag) (string, bool) {
	for _, a := range t.attrs {
		if a.name == "data-wp-each" || strings.HasPrefix(a.name, "data-wp-each--") {
			return a.value, true
		}
	}
	return "", false
}

// each renders `<template data-wp-each="state.items">` server-side: the template stays in place for the client
// runtime and one processed copy per item follows it, each top-level element marked `data-wp-each-child`.
func (ip *iaProcessor) each(out *strings.Builder, tag iaTag, expr string) {
	inner, n := captureIARawUntilEnd(ip.src[ip.pos:], "template", true)
	ip.pos += n
	out.WriteString(tag.raw)
	out.WriteString(inner)
	out.WriteString("</template>")
	val, ok := ip.eval(expr)
	if !ok {
		return
	}
	itemName := "item"
	for _, a := range tag.attrs {
		if strings.HasPrefix(a.name, "data-wp-each--") {
			itemName = iaKebabToCamel(strings.TrimPrefix(a.name, "data-wp-each--"))
		}
	}
	ns := ip.currentNS()
	for _, item := range iaToItems(val) {
		parent := ip.currentCtx()
		next := make(map[string]map[string]any, len(parent)+1)
		for k, m := range parent {
			next[k] = m
		}
		nsCtx := make(map[string]any, len(parent[ns])+1)
		for k, v := range parent[ns] {
			nsCtx[k] = v
		}
		nsCtx[itemName] = item
		next[ns] = nsCtx
		sub := &iaProcessor{src: inner, states: ip.states, nsStack: slices.Clone(ip.nsStack), ctxStack: []map[string]map[string]any{next}, used: ip.used, markTop: true}
		sub.children(out, "")
	}
}

// ProcessInteractivityDirectives renders server-side Interactivity API directives (`data-wp-bind--*`,
// `data-wp-class--*`, `data-wp-text`, `data-wp-each`, `data-wp-context`) against per-namespace state and returns
// the namespaces encountered. Tags without server directives are copied byte-for-byte; `data-wp-style--*` is
// intentionally unsupported because inline styles violate `style-src 'self'`.
func ProcessInteractivityDirectives(src string, states map[string]map[string]any) (string, []string) {
	ip := &iaProcessor{src: src, states: states, used: make(map[string]bool)}
	var out strings.Builder
	out.Grow(len(src) + len(src)/8)
	ip.children(&out, "")
	used := make([]string, 0, len(ip.used))
	for ns := range ip.used {
		used = append(used, ns)
	}
	sort.Strings(used)
	return out.String(), used
}

func iaJSONSafe(v any) (any, bool) {
	switch tv := v.(type) {
	case func() any, func(map[string]any) any:
		return nil, false
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, x := range tv {
			if sx, ok := iaJSONSafe(x); ok {
				out[k] = sx
			}
		}
		return out, true
	case Record:
		return iaJSONSafe(map[string]any(tv))
	case []any:
		out := make([]any, 0, len(tv))
		for _, x := range tv {
			if sx, ok := iaJSONSafe(x); ok {
				out = append(out, sx)
			}
		}
		return out, true
	}
	if _, err := json.Marshal(v); err != nil {
		return nil, false
	}
	return v, true
}

const interactivityHydrationScriptID = "wp-script-module-data-@wordpress/interactivity"

func iaNeedsServerPass(src string) bool {
	return strings.Contains(src, "data-wp-bind--") || strings.Contains(src, "data-wp-text") ||
		strings.Contains(src, "data-wp-class--") || strings.Contains(src, "data-wp-each")
}

// RenderInteractivityHTML processes directives in src with the panel's registered state and appends the
// WordPress hydration payload (`<script type="application/json" id="wp-script-module-data-@wordpress/interactivity">`,
// a non-executable data block permitted under `script-src 'self'`) for the namespaces used.
func (p *Panel) RenderInteractivityHTML(src string) string {
	if p == nil || !strings.Contains(src, "data-wp-") {
		return src
	}
	states, configs := p.interactivitySnapshot()
	if len(states) == 0 && len(configs) == 0 && !iaNeedsServerPass(src) {
		return src
	}
	out, used := ProcessInteractivityDirectives(src, states)
	stateOut, cfgOut := map[string]any{}, map[string]any{}
	for _, ns := range used {
		if st, ok := states[ns]; ok && len(st) > 0 {
			if safe, okS := iaJSONSafe(map[string]any(st)); okS {
				stateOut[ns] = safe
			}
		}
		if cfg, ok := configs[ns]; ok && len(cfg) > 0 {
			if safe, okS := iaJSONSafe(map[string]any(cfg)); okS {
				cfgOut[ns] = safe
			}
		}
	}
	if len(stateOut) == 0 && len(cfgOut) == 0 {
		return out
	}
	raw, err := json.Marshal(map[string]any{"state": stateOut, "config": cfgOut}) // escapes <, >, & (no `</script>` breakout)
	if err != nil {
		return out
	}
	return out + `<script type="application/json" id="` + interactivityHydrationScriptID + `">` + string(raw) + `</script>`
}

var (
	iaDangerousPairRe = regexp.MustCompile(`(?is)<(script|iframe|object|embed|style|form|meta|link)\b[^>]*>.*?</(script|iframe|object|embed|style|form|meta|link)>`)
	iaDangerousTagRe  = regexp.MustCompile(`(?is)</?(script|iframe|object|embed|style|form|input|meta|link)\b[^>]*>`)
)

var allowedInteractiveBlockTags = map[string]bool{"button": true, "template": true}

func allowedInteractiveAttr(name string) bool {
	return allowedCustomBlockAttrs[name] || strings.HasPrefix(name, "data-wp-") || strings.HasPrefix(name, "aria-") ||
		name == "hidden" || name == "id" || name == "type" || name == "tabindex"
}

// SanitizeInteractiveBlockHTML extends SanitizeCustomBlockHTML for interactive blocks: Interactivity API directives,
// `aria-*`, `hidden`, `id`, `<template>` and `<button type="button">` are kept; scripts, inline styles, `on*`
// handlers and unsafe URLs are still removed.
func SanitizeInteractiveBlockHTML(raw string) string {
	cleaned := iaDangerousPairRe.ReplaceAllString(raw, "")
	cleaned = iaDangerousTagRe.ReplaceAllString(cleaned, "")
	var out strings.Builder
	last := 0
	for _, loc := range anyHTMLTagRe.FindAllStringSubmatchIndex(cleaned, -1) {
		out.WriteString(html.EscapeString(html.UnescapeString(cleaned[last:loc[0]])))
		slash := cleaned[loc[2]:loc[3]]
		tag := strings.ToLower(cleaned[loc[4]:loc[5]])
		attrChunk := cleaned[loc[6]:loc[7]]
		last = loc[1]
		if !allowedCustomBlockTags[tag] && !allowedInteractiveBlockTags[tag] {
			continue
		}
		if slash == "/" {
			if tag != "hr" && tag != "br" && tag != "img" {
				out.WriteString("</" + tag + ">")
			}
			continue
		}
		out.WriteString("<" + tag)
		for _, m := range safeAttrPairRe.FindAllStringSubmatch(attrChunk, -1) {
			name := strings.ToLower(m[1])
			val := html.UnescapeString(m[2])
			if strings.HasPrefix(name, "on") || name == "style" || !allowedInteractiveAttr(name) {
				continue
			}
			if (name == "href" || name == "src") && !IsSafeHrefOrSrc(val) {
				continue
			}
			if name == "type" && (tag != "button" || val != "button") {
				continue
			}
			fmt.Fprintf(&out, ` %s="%s"`, name, html.EscapeString(val))
		}
		if tag == "button" && !strings.Contains(attrChunk, `type="button"`) {
			out.WriteString(` type="button"`)
		}
		out.WriteString(">")
	}
	out.WriteString(html.EscapeString(html.UnescapeString(cleaned[last:])))
	return out.String()
}

// ============================================================================
// V40 Suite 2: Per-route REST rate limiting — sharded token buckets, IETF
// `RateLimit` / `RateLimit-Policy` headers, `429` + `Retry-After`, trusted proxies.
// ============================================================================

// RESTRateLimitRule limits requests to REST routes under /wp-json.
type RESTRateLimitRule struct {
	Name             string   `json:"name"`
	Route            string   `json:"route"`             // e.g. "/wp/v2/comments", "/batch/v1", "/wp/v2/*", "/*"
	Methods          []string `json:"methods,omitempty"` // empty = all methods
	Limit            int      `json:"limit"`             // tokens refilled per window
	WindowSeconds    int      `json:"window_seconds"`
	Burst            int      `json:"burst,omitempty"`             // bucket capacity (default Limit)
	KeyBy            string   `json:"key_by,omitempty"`            // principal (default; anonymous -> IP) | ip
	ExemptCapability string   `json:"exempt_capability,omitempty"` // e.g. manage_options
}

// WPRESTRateLimitPolicy is the network-wide REST rate limiting policy.
type WPRESTRateLimitPolicy struct {
	Enabled           bool                `json:"enabled"`
	Rules             []RESTRateLimitRule `json:"rules"`
	TrustedProxyCIDRs []string            `json:"trusted_proxy_cidrs,omitempty"`
}

type restRateLimitRuntime struct {
	pol     WPRESTRateLimitPolicy
	proxies []netip.Prefix
}

const (
	restRateShardCount      = 16
	restRateShardMaxBuckets = 4096
	restRateLimitSettingKey = "__wp_v40_rest_rate_limits__"
)

type restRateBucket struct {
	tokens   float64
	capacity float64
	rate     float64
	last     time.Time
}

type restRateShard struct {
	mu      sync.Mutex
	buckets map[string]*restRateBucket
}

// restRateLimiter is a zero-value-usable, 16-way sharded token-bucket table with bounded size per shard and lazy
// refill (no background goroutines).
type restRateLimiter struct {
	seedOnce sync.Once
	seed     maphash.Seed
	shards   [restRateShardCount]restRateShard
}

func (l *restRateLimiter) shard(key string) *restRateShard {
	l.seedOnce.Do(func() { l.seed = maphash.MakeSeed() })
	return &l.shards[maphash.String(l.seed, key)%restRateShardCount]
}

func (b *restRateBucket) refill(now time.Time) {
	if el := now.Sub(b.last).Seconds(); el > 0 {
		b.tokens = math.Min(b.capacity, b.tokens+el*b.rate)
		b.last = now
	}
}

func (l *restRateLimiter) take(key string, capacity, rate, cost float64, now time.Time) (bool, float64, float64) {
	s := l.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets[key]
	if b == nil {
		if s.buckets == nil {
			s.buckets = make(map[string]*restRateBucket)
		}
		if len(s.buckets) >= restRateShardMaxBuckets {
			s.evictLocked()
		}
		b = &restRateBucket{tokens: capacity, capacity: capacity, rate: rate, last: now}
		s.buckets[key] = b
	}
	b.capacity, b.rate = capacity, rate
	b.refill(now)
	if b.tokens >= cost {
		b.tokens -= cost
		return true, b.tokens, (b.capacity - b.tokens) / b.rate
	}
	return false, b.tokens, (cost - b.tokens) / b.rate
}

func (l *restRateLimiter) refund(key string, cost float64) {
	s := l.shard(key)
	s.mu.Lock()
	if b := s.buckets[key]; b != nil {
		b.tokens = math.Min(b.capacity, b.tokens+cost)
	}
	s.mu.Unlock()
}

// evictLocked drops the least-recently-used bucket (callers hold s.mu).
func (s *restRateShard) evictLocked() {
	var oldestKey string
	var oldest time.Time
	for k, b := range s.buckets {
		if oldestKey == "" || b.last.Before(oldest) {
			oldestKey, oldest = k, b.last
		}
	}
	delete(s.buckets, oldestKey)
}

func (l *restRateLimiter) reset() {
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		s.buckets = nil
		s.mu.Unlock()
	}
}

// RESTRateLimitUsage is a live snapshot of one rate-limit bucket.
type RESTRateLimitUsage struct {
	Rule         string  `json:"rule"`
	Subject      string  `json:"subject"`
	Remaining    float64 `json:"remaining"`
	Capacity     float64 `json:"capacity"`
	ResetSeconds int     `json:"reset_seconds"`
}

func normalizeRESTRateLimitPolicy(pol WPRESTRateLimitPolicy) (*restRateLimitRuntime, error) {
	verr := &ValidationError{}
	seen := make(map[string]bool)
	out := WPRESTRateLimitPolicy{Enabled: pol.Enabled}
	for i, r := range pol.Rules {
		name := Slugify(r.Name)
		route := "/" + strings.Trim(strings.TrimSpace(r.Route), "/")
		if strings.HasSuffix(strings.TrimSpace(r.Route), "*") && !strings.HasSuffix(route, "*") {
			route += "*"
		}
		switch {
		case name == "":
			verr.Add(fmt.Sprintf("rules[%d].name", i), "Rule name is required.")
		case seen[name]:
			verr.Add(fmt.Sprintf("rules[%d].name", i), "Rule names must be unique.")
		}
		seen[name] = true
		if r.Limit < 1 || r.Limit > 1_000_000 {
			verr.Add(fmt.Sprintf("rules[%d].limit", i), "Limit must be between 1 and 1000000.")
		}
		if r.WindowSeconds < 1 || r.WindowSeconds > 86400 {
			verr.Add(fmt.Sprintf("rules[%d].window_seconds", i), "Window must be between 1 and 86400 seconds.")
		}
		if r.Burst < 0 {
			verr.Add(fmt.Sprintf("rules[%d].burst", i), "Burst cannot be negative.")
		}
		keyBy := strings.ToLower(strings.TrimSpace(r.KeyBy))
		if keyBy == "" {
			keyBy = "principal"
		}
		if keyBy != "principal" && keyBy != "ip" {
			verr.Add(fmt.Sprintf("rules[%d].key_by", i), "key_by must be principal or ip.")
		}
		var methods []string
		for _, m := range r.Methods {
			mm := strings.ToUpper(strings.TrimSpace(m))
			if mm == "" {
				continue
			}
			if !slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, mm) {
				verr.Add(fmt.Sprintf("rules[%d].methods", i), "Unsupported method "+mm+".")
			}
			if !slices.Contains(methods, mm) {
				methods = append(methods, mm)
			}
		}
		out.Rules = append(out.Rules, RESTRateLimitRule{
			Name: name, Route: route, Methods: methods, Limit: r.Limit, WindowSeconds: r.WindowSeconds,
			Burst: r.Burst, KeyBy: keyBy, ExemptCapability: strings.TrimSpace(r.ExemptCapability),
		})
	}
	rt := &restRateLimitRuntime{}
	for _, c := range pol.TrustedProxyCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(c)
		if err != nil {
			if addr, aErr := netip.ParseAddr(c); aErr == nil {
				pfx = netip.PrefixFrom(addr, addr.BitLen())
			} else {
				verr.Add("trusted_proxy_cidrs", "Invalid CIDR "+c+".")
				continue
			}
		}
		rt.proxies = append(rt.proxies, pfx.Masked())
		out.TrustedProxyCIDRs = append(out.TrustedProxyCIDRs, pfx.Masked().String())
	}
	if verr.HasAny() {
		return nil, verr
	}
	rt.pol = out
	return rt, nil
}

// ConfigureWPRESTRateLimits installs a policy programmatically (not persisted) and clears live buckets.
func (p *Panel) ConfigureWPRESTRateLimits(pol WPRESTRateLimitPolicy) error {
	rt, err := normalizeRESTRateLimitPolicy(pol)
	if err != nil {
		return err
	}
	p.v40RateLimit.Store(rt)
	p.v40Limiter.reset()
	return nil
}

// SaveWPRESTRateLimitPolicy validates, persists and activates a policy (requires `manage_options`).
func (p *Panel) SaveWPRESTRateLimitPolicy(ctx context.Context, pr *Principal, pol WPRESTRateLimitPolicy) (WPRESTRateLimitPolicy, error) {
	if err := p.checkCapability(ctx, pr, "rest.rate_limits", "settings", "manage_options"); err != nil {
		return WPRESTRateLimitPolicy{}, err
	}
	rt, err := normalizeRESTRateLimitPolicy(pol)
	if err != nil {
		return WPRESTRateLimitPolicy{}, err
	}
	if p.cms != nil {
		raw, mErr := json.Marshal(rt.pol)
		if mErr != nil {
			return WPRESTRateLimitPolicy{}, mErr
		}
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[restRateLimitSettingKey] = Record{"policy_json": string(raw)}
		pErr := p.cms.persistLocked()
		p.cms.mu.Unlock()
		if pErr != nil {
			return WPRESTRateLimitPolicy{}, pErr
		}
	}
	p.v40RateLimit.Store(rt)
	_ = p.recordAudit(ctx, pr, "rest.rate_limits.saved", "settings", "rest", fmt.Sprintf("REST rate limits saved (enabled=%v, %d rules)", rt.pol.Enabled, len(rt.pol.Rules)), nil)
	return rt.pol, nil
}

func (p *Panel) rateLimitRuntime() *restRateLimitRuntime {
	if rt := p.v40RateLimit.Load(); rt != nil {
		return rt
	}
	rt := &restRateLimitRuntime{}
	if p.cms != nil {
		p.cms.mu.RLock()
		var raw string
		if rec := p.cms.Settings[restRateLimitSettingKey]; rec != nil {
			raw, _ = rec["policy_json"].(string)
		}
		p.cms.mu.RUnlock()
		var pol WPRESTRateLimitPolicy
		if raw != "" && json.Unmarshal([]byte(raw), &pol) == nil {
			if loaded, err := normalizeRESTRateLimitPolicy(pol); err == nil {
				rt = loaded
			}
		}
	}
	p.v40RateLimit.CompareAndSwap(nil, rt)
	return p.v40RateLimit.Load()
}

// GetWPRESTRateLimitPolicy returns the active REST rate limiting policy.
func (p *Panel) GetWPRESTRateLimitPolicy() WPRESTRateLimitPolicy {
	rt := p.rateLimitRuntime()
	pol := rt.pol
	pol.Rules = slices.Clone(pol.Rules)
	pol.TrustedProxyCIDRs = slices.Clone(pol.TrustedProxyCIDRs)
	return pol
}

// RESTRateLimitUsage returns up to limit live buckets ordered by fewest remaining tokens.
func (p *Panel) RESTRateLimitUsage(limit int) []RESTRateLimitUsage {
	now := time.Now()
	var out []RESTRateLimitUsage
	for i := range p.v40Limiter.shards {
		s := &p.v40Limiter.shards[i]
		s.mu.Lock()
		for key, b := range s.buckets {
			tokens := math.Min(b.capacity, b.tokens+math.Max(0, now.Sub(b.last).Seconds())*b.rate)
			rule, subject, _ := strings.Cut(key, "|")
			out = append(out, RESTRateLimitUsage{Rule: rule, Subject: subject, Remaining: math.Floor(tokens), Capacity: b.capacity,
				ResetSeconds: int(math.Ceil((b.capacity - tokens) / b.rate))})
		}
		s.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Remaining/out[i].Capacity != out[j].Remaining/out[j].Capacity {
			return out[i].Remaining/out[i].Capacity < out[j].Remaining/out[j].Capacity
		}
		return out[i].Rule+out[i].Subject < out[j].Rule+out[j].Subject
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func restRateRuleMatches(rule RESTRateLimitRule, route, method string) bool {
	if len(rule.Methods) > 0 && !slices.Contains(rule.Methods, method) {
		return false
	}
	if prefix, ok := strings.CutSuffix(rule.Route, "*"); ok {
		return strings.HasPrefix(route, strings.TrimSuffix(prefix, "/")) || prefix == "/"
	}
	return route == rule.Route || strings.HasPrefix(route, rule.Route+"/")
}

// rateLimitClientIP returns the peer IP, walking X-Forwarded-For right-to-left only through trusted proxies.
func rateLimitClientIP(r *http.Request, proxies []netip.Prefix) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	trusted := func(a netip.Addr) bool {
		for _, p := range proxies {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if len(proxies) == 0 || !trusted(addr) {
		return addr.Unmap().String()
	}
	hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, hErr := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if hErr != nil {
			break
		}
		if !trusted(hop) {
			return hop.Unmap().String()
		}
		addr = hop
	}
	return addr.Unmap().String()
}

type restBatchSubRequestKey struct{}

// enforceRESTRateLimits charges `cost` tokens on every matching rule for this phase ("ip" rules run before
// authentication so credential stuffing is throttled; "principal" rules run after) and writes `429` when exhausted.
func (p *Panel) enforceRESTRateLimits(w http.ResponseWriter, r *http.Request, pr *Principal, subPath, phase string, cost float64) bool {
	if cost <= 0 || r.Context().Value(restBatchSubRequestKey{}) != nil {
		return false
	}
	rt := p.rateLimitRuntime()
	if rt == nil || !rt.pol.Enabled || len(rt.pol.Rules) == 0 {
		return false
	}
	route := "/" + strings.Trim(subPath, "/")
	now := time.Now()
	ip := ""
	type charged struct {
		key  string
		cost float64
	}
	var taken []charged
	for _, rule := range rt.pol.Rules {
		if !restRateRuleMatches(rule, route, r.Method) {
			continue
		}
		if (phase == "ip") != (rule.KeyBy == "ip") {
			continue
		}
		if rule.ExemptCapability != "" && pr != nil && (pr.IsSuperAdmin || p.PrincipalHasCapability(pr, rule.ExemptCapability)) {
			continue
		}
		if ip == "" {
			ip = rateLimitClientIP(r, rt.proxies)
		}
		subject := "ip:" + ip
		if rule.KeyBy == "principal" && pr != nil && strings.TrimSpace(pr.ID) != "" {
			subject = "user:" + pr.ID
		}
		key := rule.Name + "|" + subject
		capacity := float64(rule.Limit)
		if rule.Burst > 0 {
			capacity = float64(rule.Burst)
		}
		rate := float64(rule.Limit) / float64(rule.WindowSeconds)
		ok, remaining, wait := p.v40Limiter.take(key, capacity, rate, cost, now)
		w.Header().Add("RateLimit-Policy", fmt.Sprintf(`"%s";q=%d;w=%d`, rule.Name, int(capacity), rule.WindowSeconds))
		if !ok {
			for _, t := range taken {
				p.v40Limiter.refund(t.key, t.cost)
			}
			retry := max(1, int(math.Ceil(wait)))
			w.Header().Add("RateLimit", fmt.Sprintf(`"%s";r=0;t=%d`, rule.Name, retry))
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			writeWPRESTError(w, http.StatusTooManyRequests, "rest_too_many_requests",
				fmt.Sprintf("Too many requests to %s (rule %s). Retry after %d second(s).", route, rule.Name, retry))
			return true
		}
		w.Header().Add("RateLimit", fmt.Sprintf(`"%s";r=%d;t=%d`, rule.Name, int(math.Floor(remaining)), int(math.Ceil(wait))))
		taken = append(taken, charged{key: key, cost: cost})
	}
	return false
}

// ============================================================================
// V40 Suite 3: WordPress Abilities API (6.9) — `wp_register_ability`,
// categories, JSON Schema input/output validation, permission callbacks,
// deadline-budgeted execution & `/wp-json/wp-abilities/v1`.
// ============================================================================

// AbilityAnnotations mirrors WordPress ability `meta.annotations`.
type AbilityAnnotations struct {
	ReadOnly    bool `json:"readonly"`
	Destructive bool `json:"destructive"`
	Idempotent  bool `json:"idempotent"`
}

// AbilityCategorySpec mirrors `wp_register_ability_category`.
type AbilityCategorySpec struct {
	Slug        string `json:"slug"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// AbilitySpec mirrors `wp_register_ability`: a named, schema-described unit of site functionality that humans,
// REST clients and AI agents can discover and execute.
type AbilitySpec struct {
	Name         string                                                           `json:"name"` // namespace/ability-name
	Label        string                                                           `json:"label"`
	Description  string                                                           `json:"description"`
	Category     string                                                           `json:"category"`
	InputSchema  map[string]any                                                   `json:"input_schema,omitempty"`
	OutputSchema map[string]any                                                   `json:"output_schema,omitempty"`
	Annotations  AbilityAnnotations                                               `json:"annotations"`
	ShowInREST   bool                                                             `json:"show_in_rest"`
	Capability   string                                                           `json:"capability,omitempty"` // used when Permission is nil
	Timeout      time.Duration                                                    `json:"-"`                    // default 10s; Execute must honor ctx
	Execute      func(ctx context.Context, pr *Principal, input any) (any, error) `json:"-"`
	Permission   func(ctx context.Context, pr *Principal, input any) bool         `json:"-"`
}

// AbilityError is a typed execution failure carrying a REST status and code.
type AbilityError struct {
	Status  int
	Code    string
	Message string
}

func (e *AbilityError) Error() string { return e.Code + ": " + e.Message }

var abilityNameRe = regexp.MustCompile(`^[a-z0-9-]+/[a-z0-9-]+$`)

// RegisterAbilityCategory registers an ability category (required before abilities reference it).
func (p *Panel) RegisterAbilityCategory(spec AbilityCategorySpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" || strings.TrimSpace(spec.Label) == "" {
		return errors.New("admin: ability category requires slug and label")
	}
	spec.Slug = slug
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.v40AbilityCats == nil {
		p.v40AbilityCats = make(map[string]AbilityCategorySpec)
	}
	p.v40AbilityCats[slug] = spec
	return nil
}

// RegisterAbility registers an ability. Names must match `namespace/ability-name` and the category must exist.
func (p *Panel) RegisterAbility(spec AbilitySpec) error {
	p.ensureCoreAbilities()
	return p.registerAbility(spec)
}

func (p *Panel) registerAbility(spec AbilitySpec) error {
	spec.Name = strings.ToLower(strings.TrimSpace(spec.Name))
	if !abilityNameRe.MatchString(spec.Name) {
		return fmt.Errorf("admin: ability name %q must match namespace/ability-name", spec.Name)
	}
	if strings.TrimSpace(spec.Label) == "" || strings.TrimSpace(spec.Description) == "" {
		return fmt.Errorf("admin: ability %q requires label and description", spec.Name)
	}
	if spec.Execute == nil {
		return fmt.Errorf("admin: ability %q requires an Execute callback", spec.Name)
	}
	if spec.Annotations.ReadOnly && spec.Annotations.Destructive {
		return fmt.Errorf("admin: ability %q cannot be both readonly and destructive", spec.Name)
	}
	spec.Category = Slugify(spec.Category)
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.v40AbilityCats[spec.Category]; !ok {
		return fmt.Errorf("admin: ability %q references unknown category %q", spec.Name, spec.Category)
	}
	if p.v40Abilities == nil {
		p.v40Abilities = make(map[string]AbilitySpec)
	}
	if _, exists := p.v40Abilities[spec.Name]; exists {
		return fmt.Errorf("admin: ability %q is already registered", spec.Name)
	}
	p.v40Abilities[spec.Name] = spec
	return nil
}

// UnregisterAbility removes an ability by name.
func (p *Panel) UnregisterAbility(name string) {
	p.mu.Lock()
	delete(p.v40Abilities, strings.ToLower(strings.TrimSpace(name)))
	p.mu.Unlock()
}

// ListAbilityCategories returns registered categories ordered by slug.
func (p *Panel) ListAbilityCategories() []AbilityCategorySpec {
	p.ensureCoreAbilities()
	p.mu.RLock()
	out := make([]AbilityCategorySpec, 0, len(p.v40AbilityCats))
	for _, c := range p.v40AbilityCats {
		out = append(out, c)
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// ListAbilities returns abilities (optionally filtered by category) ordered by name.
func (p *Panel) ListAbilities(category string) []AbilitySpec {
	p.ensureCoreAbilities()
	want := Slugify(category)
	p.mu.RLock()
	out := make([]AbilitySpec, 0, len(p.v40Abilities))
	for _, a := range p.v40Abilities {
		if want == "" || a.Category == want {
			out = append(out, a)
		}
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GetAbility looks up an ability by name.
func (p *Panel) GetAbility(name string) (AbilitySpec, bool) {
	p.ensureCoreAbilities()
	p.mu.RLock()
	defer p.mu.RUnlock()
	a, ok := p.v40Abilities[strings.ToLower(strings.TrimSpace(name))]
	return a, ok
}

func normalizeJSONValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func jsonSchemaNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func jsonSchemaTypeMatches(t string, v any) bool {
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := jsonSchemaNumber(v)
		return ok
	case "integer":
		f, ok := jsonSchemaNumber(v)
		return ok && math.Trunc(f) == f
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	}
	return true
}

func jsonSchemaTypes(schema map[string]any) []string {
	switch t := schema["type"].(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	}
	return nil
}

func asSchemaMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// ApplyJSONSchemaDefaults fills `default` values for missing object properties (and a nil root).
func ApplyJSONSchemaDefaults(schema map[string]any, v any) any {
	if len(schema) == 0 {
		return v
	}
	if v == nil {
		if d, ok := schema["default"]; ok {
			nd, _ := normalizeJSONValue(d)
			return nd
		}
		if slices.Contains(jsonSchemaTypes(schema), "object") && asSchemaMap(schema["properties"]) != nil {
			v = map[string]any{}
		} else {
			return nil
		}
	}
	obj, ok := v.(map[string]any)
	props := asSchemaMap(schema["properties"])
	if !ok || props == nil {
		return v
	}
	out := make(map[string]any, len(obj)+len(props))
	for k, x := range obj {
		out[k] = x
	}
	for k, rawSub := range props {
		sub := asSchemaMap(rawSub)
		if cur, present := out[k]; present {
			out[k] = ApplyJSONSchemaDefaults(sub, cur)
		} else if d, has := sub["default"]; has {
			nd, _ := normalizeJSONValue(d)
			out[k] = nd
		}
	}
	return out
}

// ValidateJSONSchema validates v against a JSON Schema subset used by WordPress REST/Abilities: type, enum,
// minimum/maximum (+exclusive), minLength/maxLength, pattern, format (email, uri, date-time), properties,
// required, additionalProperties, items, minItems/maxItems.
func ValidateJSONSchema(schema map[string]any, v any, path string) error {
	if len(schema) == 0 {
		return nil
	}
	if types := jsonSchemaTypes(schema); len(types) > 0 {
		if !slices.ContainsFunc(types, func(t string) bool { return jsonSchemaTypeMatches(t, v) }) {
			return fmt.Errorf("%s is not of type %s", path, strings.Join(types, ","))
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		match := false
		for _, e := range enum {
			ne, _ := normalizeJSONValue(e)
			if fmt.Sprint(ne) == fmt.Sprint(v) {
				match = true
				break
			}
		}
		if !match {
			return fmt.Errorf("%s is not one of the allowed values", path)
		}
	}
	switch tv := v.(type) {
	case string:
		n := utf8.RuneCountInString(tv)
		if m, ok := jsonSchemaNumber(schema["minLength"]); ok && float64(n) < m {
			return fmt.Errorf("%s must be at least %v characters long", path, m)
		}
		if m, ok := jsonSchemaNumber(schema["maxLength"]); ok && float64(n) > m {
			return fmt.Errorf("%s must be at most %v characters long", path, m)
		}
		if pat, ok := schema["pattern"].(string); ok && pat != "" {
			re, err := regexp.Compile(pat)
			if err != nil || !re.MatchString(tv) {
				return fmt.Errorf("%s does not match pattern %s", path, pat)
			}
		}
		switch schema["format"] {
		case "email":
			if _, err := mail.ParseAddress(tv); err != nil {
				return fmt.Errorf("%s is not a valid email address", path)
			}
		case "uri":
			if u, err := url.Parse(tv); err != nil || u.Scheme == "" || !IsSafeHrefOrSrc(tv) {
				return fmt.Errorf("%s is not a valid URI", path)
			}
		case "date-time":
			if _, err := time.Parse(time.RFC3339, tv); err != nil {
				return fmt.Errorf("%s is not a valid RFC 3339 date-time", path)
			}
		}
	case map[string]any:
		if req, ok := schema["required"].([]any); ok {
			for _, r := range req {
				if k, okK := r.(string); okK {
					if _, present := tv[k]; !present {
						return fmt.Errorf("%s.%s is a required property", path, k)
					}
				}
			}
		}
		props := asSchemaMap(schema["properties"])
		for k, x := range tv {
			if sub, ok := props[k]; ok {
				if err := ValidateJSONSchema(asSchemaMap(sub), x, path+"."+k); err != nil {
					return err
				}
				continue
			}
			switch ap := schema["additionalProperties"].(type) {
			case bool:
				if !ap {
					return fmt.Errorf("%s.%s is not a valid property", path, k)
				}
			case map[string]any:
				if err := ValidateJSONSchema(ap, x, path+"."+k); err != nil {
					return err
				}
			}
		}
	case []any:
		if m, ok := jsonSchemaNumber(schema["minItems"]); ok && float64(len(tv)) < m {
			return fmt.Errorf("%s must contain at least %v items", path, m)
		}
		if m, ok := jsonSchemaNumber(schema["maxItems"]); ok && float64(len(tv)) > m {
			return fmt.Errorf("%s must contain at most %v items", path, m)
		}
		if items := asSchemaMap(schema["items"]); items != nil {
			for i, x := range tv {
				if err := ValidateJSONSchema(items, x, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	default:
		if f, ok := jsonSchemaNumber(v); ok {
			if m, okM := jsonSchemaNumber(schema["minimum"]); okM && f < m {
				return fmt.Errorf("%s must be greater than or equal to %v", path, m)
			}
			if m, okM := jsonSchemaNumber(schema["maximum"]); okM && f > m {
				return fmt.Errorf("%s must be less than or equal to %v", path, m)
			}
			if m, okM := jsonSchemaNumber(schema["exclusiveMinimum"]); okM && f <= m {
				return fmt.Errorf("%s must be greater than %v", path, m)
			}
			if m, okM := jsonSchemaNumber(schema["exclusiveMaximum"]); okM && f >= m {
				return fmt.Errorf("%s must be less than %v", path, m)
			}
		}
	}
	return nil
}

// ExecuteAbility validates input, checks permissions, runs the ability synchronously under a deadline (no detached
// goroutines: Execute must honor ctx), recovers panics, and validates the output.
func (p *Panel) ExecuteAbility(ctx context.Context, pr *Principal, name string, input any) (out any, err error) {
	spec, ok := p.GetAbility(name)
	if !ok {
		return nil, &AbilityError{Status: http.StatusNotFound, Code: "rest_ability_not_found", Message: "Ability not found."}
	}
	input, nErr := normalizeJSONValue(input)
	if nErr != nil {
		return nil, &AbilityError{Status: http.StatusBadRequest, Code: "ability_invalid_input", Message: nErr.Error()}
	}
	if len(spec.InputSchema) == 0 {
		if input != nil {
			return nil, &AbilityError{Status: http.StatusBadRequest, Code: "ability_invalid_input", Message: "Ability does not accept input."}
		}
	} else {
		input = ApplyJSONSchemaDefaults(spec.InputSchema, input)
		if vErr := ValidateJSONSchema(spec.InputSchema, input, "input"); vErr != nil {
			return nil, &AbilityError{Status: http.StatusBadRequest, Code: "ability_invalid_input", Message: vErr.Error()}
		}
	}
	allowed := pr != nil
	switch {
	case spec.Permission != nil:
		allowed = spec.Permission(ctx, pr, input)
	case spec.Capability != "":
		allowed = pr != nil && (pr.IsSuperAdmin || p.PrincipalHasCapability(pr, spec.Capability))
	}
	if !allowed {
		return nil, &AbilityError{Status: http.StatusForbidden, Code: "rest_ability_cannot_execute", Message: "Sorry, you are not allowed to execute this ability."}
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		if rec := recover(); rec != nil {
			out, err = nil, &AbilityError{Status: http.StatusInternalServerError, Code: "ability_execution_failed", Message: fmt.Sprintf("ability panicked: %v", rec)}
		}
	}()
	raw, execErr := spec.Execute(runCtx, pr, input)
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return nil, &AbilityError{Status: http.StatusGatewayTimeout, Code: "ability_timeout", Message: fmt.Sprintf("Ability exceeded its %s deadline.", timeout)}
	}
	if execErr != nil {
		var ae *AbilityError
		if errors.As(execErr, &ae) {
			return nil, ae
		}
		return nil, &AbilityError{Status: http.StatusInternalServerError, Code: "ability_execution_failed", Message: execErr.Error()}
	}
	normalized, oErr := normalizeJSONValue(raw)
	if oErr != nil {
		return nil, &AbilityError{Status: http.StatusInternalServerError, Code: "ability_invalid_output", Message: oErr.Error()}
	}
	if vErr := ValidateJSONSchema(spec.OutputSchema, normalized, "output"); vErr != nil {
		return nil, &AbilityError{Status: http.StatusInternalServerError, Code: "ability_invalid_output", Message: vErr.Error()}
	}
	if !spec.Annotations.ReadOnly {
		_ = p.recordAudit(ctx, pr, "ability.executed", "abilities", spec.Name, "Executed ability "+spec.Name, nil)
	}
	return normalized, nil
}

// ensureCoreAbilities lazily registers WordPress core categories/abilities on first use (no init side effects).
func (p *Panel) ensureCoreAbilities() {
	p.v40CoreAbilitiesOnce.Do(func() {
		_ = p.RegisterAbilityCategory(AbilityCategorySpec{Slug: "site", Label: "Site", Description: "Abilities that read or manage site-wide information."})
		_ = p.RegisterAbilityCategory(AbilityCategorySpec{Slug: "user", Label: "User", Description: "Abilities about the current user."})
		strProp := map[string]any{"type": "string"}
		_ = p.registerAbility(AbilitySpec{
			Name: "core/get-site-info", Label: "Get Site Information", Category: "site", ShowInREST: true,
			Description: "Returns the site title, tagline, URL, language, timezone and platform version.",
			Annotations: AbilityAnnotations{ReadOnly: true, Idempotent: true},
			OutputSchema: map[string]any{"type": "object", "required": []any{"name", "url"}, "properties": map[string]any{
				"name": strProp, "description": strProp, "url": strProp, "language": strProp, "timezone": strProp,
				"version": strProp, "multisite": map[string]any{"type": "boolean"},
			}},
			Execute: func(_ context.Context, pr *Principal, _ any) (any, error) {
				tid := effectiveTenantID(pr, true)
				gs := p.GetGeneralSettings(tid)
				return map[string]any{
					"name": firstNonEmpty(gs.SiteTitle, p.cfg.BrandTitle), "description": gs.Tagline,
					"url": firstNonEmpty(gs.HomeURL, p.cfg.SiteURL), "language": gs.SiteLanguage, "timezone": gs.Timezone,
					"version": RawGoAdminCoreVersion, "multisite": p.IsMultisiteEnabled(),
				}, nil
			},
		})
		_ = p.registerAbility(AbilitySpec{
			Name: "core/get-user-info", Label: "Get Current User", Category: "user", ShowInREST: true,
			Description: "Returns the authenticated user's ID, display name, email and roles.",
			Annotations: AbilityAnnotations{ReadOnly: true, Idempotent: true},
			OutputSchema: map[string]any{"type": "object", "required": []any{"id"}, "properties": map[string]any{
				"id": strProp, "name": strProp, "email": strProp, "roles": map[string]any{"type": "array", "items": strProp},
			}},
			Execute: func(_ context.Context, pr *Principal, _ any) (any, error) {
				roles := []any{}
				for _, r := range pr.Roles {
					roles = append(roles, r)
				}
				return map[string]any{"id": pr.ID, "name": pr.Name, "email": pr.Email, "roles": roles}, nil
			},
		})
		_ = p.registerAbility(AbilitySpec{
			Name: "core/get-environment-info", Label: "Get Environment Information", Category: "site", ShowInREST: true,
			Description: "Returns the runtime environment (Go version, OS/architecture, static CGO-free build).",
			Annotations: AbilityAnnotations{ReadOnly: true, Idempotent: true}, Capability: "manage_options",
			OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"go_version": strProp, "os": strProp, "arch": strProp, "rawgo_admin_version": strProp,
			}},
			Execute: func(_ context.Context, _ *Principal, _ any) (any, error) {
				return map[string]any{"go_version": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH, "rawgo_admin_version": RawGoAdminCoreVersion}, nil
			},
		})
	})
}

// AbilityRunMethod returns the HTTP method WordPress requires for `/run`: GET for readonly, DELETE for
// destructive+idempotent, otherwise POST.
func AbilityRunMethod(a AbilitySpec) string {
	switch {
	case a.Annotations.ReadOnly:
		return http.MethodGet
	case a.Annotations.Destructive && a.Annotations.Idempotent:
		return http.MethodDelete
	default:
		return http.MethodPost
	}
}

func formatAbilityForREST(a AbilitySpec, restBaseURL string) map[string]any {
	in, out := a.InputSchema, a.OutputSchema
	if in == nil {
		in = map[string]any{}
	}
	if out == nil {
		out = map[string]any{}
	}
	return map[string]any{
		"name": a.Name, "label": a.Label, "description": a.Description, "category": a.Category,
		"input_schema": in, "output_schema": out,
		"meta": map[string]any{"annotations": a.Annotations, "show_in_rest": a.ShowInREST},
		"_links": map[string]any{
			"self":          []map[string]any{{"href": restBaseURL + "/wp-abilities/v1/abilities/" + a.Name}},
			"collection":    []map[string]any{{"href": restBaseURL + "/wp-abilities/v1/abilities"}},
			"wp:action-run": []map[string]any{{"href": restBaseURL + "/wp-abilities/v1/abilities/" + a.Name + "/run"}},
		},
	}
}

func writeAbilityError(w http.ResponseWriter, err error) {
	var ae *AbilityError
	if errors.As(err, &ae) {
		writeWPRESTError(w, ae.Status, ae.Code, ae.Message)
		return
	}
	writeWPRESTError(w, http.StatusInternalServerError, "ability_execution_failed", err.Error())
}

// serveWPAbilitiesRESTHTTP serves `/wp-json/wp-abilities/v1/{abilities,categories}` and `/abilities/{name}/run`.
func (p *Panel) serveWPAbilitiesRESTHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, restBaseURL string, segs []string) {
	if pr == nil {
		writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "You are not currently logged in.")
		return
	}
	if len(segs) == 0 {
		writeWPRESTJSON(w, http.StatusOK, map[string]any{"namespace": "wp-abilities/v1", "routes": []string{
			"/wp-abilities/v1/abilities", "/wp-abilities/v1/abilities/(?P<name>[a-z0-9-]+/[a-z0-9-]+)",
			"/wp-abilities/v1/abilities/(?P<name>[a-z0-9-]+/[a-z0-9-]+)/run", "/wp-abilities/v1/categories",
		}})
		return
	}
	switch segs[0] {
	case "categories":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
			return
		}
		cats := p.ListAbilityCategories()
		if len(segs) == 2 {
			for _, c := range cats {
				if c.Slug == segs[1] {
					writeWPRESTJSON(w, http.StatusOK, c)
					return
				}
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_ability_category_not_found", "Ability category not found.")
			return
		}
		writeWPRESTJSON(w, http.StatusOK, cats)
		return
	case "abilities":
	default:
		writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
		return
	}
	if len(segs) == 1 {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
			return
		}
		list := []map[string]any{}
		for _, a := range p.ListAbilities(r.URL.Query().Get("category")) {
			if a.ShowInREST {
				list = append(list, formatAbilityForREST(a, restBaseURL))
			}
		}
		w.Header().Set("X-WP-Total", strconv.Itoa(len(list)))
		writeWPRESTJSON(w, http.StatusOK, list)
		return
	}
	if len(segs) < 3 {
		writeWPRESTError(w, http.StatusNotFound, "rest_ability_not_found", "Ability not found.")
		return
	}
	name := segs[1] + "/" + segs[2]
	a, ok := p.GetAbility(name)
	if !ok || !a.ShowInREST {
		writeWPRESTError(w, http.StatusNotFound, "rest_ability_not_found", "Ability not found.")
		return
	}
	if len(segs) == 3 {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
			return
		}
		writeWPRESTJSON(w, http.StatusOK, formatAbilityForREST(a, restBaseURL))
		return
	}
	if len(segs) != 4 || segs[3] != "run" {
		writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
		return
	}
	want := AbilityRunMethod(a)
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	if method != want {
		w.Header().Set("Allow", want)
		writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_ability_invalid_method", fmt.Sprintf("Ability %s must be run with %s.", a.Name, want))
		return
	}
	var input any
	if method == http.MethodGet {
		if raw := strings.TrimSpace(r.URL.Query().Get("input")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &input); err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "ability_invalid_input", "The input query parameter must be JSON.")
				return
			}
		}
	} else if r.ContentLength != 0 {
		var body struct {
			Input any `json:"input"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", "Invalid JSON body passed.")
			return
		}
		input = body.Input
	}
	out, err := p.ExecuteAbility(r.Context(), pr, a.Name, input)
	if err != nil {
		writeAbilityError(w, err)
		return
	}
	writeWPRESTJSON(w, http.StatusOK, out)
}

// runV40CLICommand implements `wp ability list|get|run` (RawGo extension mirroring the Abilities REST API).
func (p *Panel) runV40CLICommand(ctx context.Context, pr *Principal, format string, pos []string, flags map[string]string, stdout, stderr io.Writer) (int, bool) {
	if len(pos) < 2 || pos[0] != "ability" {
		return 0, false
	}
	switch pos[1] {
	case "list":
		list := p.ListAbilities(flags["category"])
		rows := make([][]string, 0, len(list))
		for _, a := range list {
			rows = append(rows, []string{a.Name, a.Category, AbilityRunMethod(a), a.Label})
		}
		writeCLIRows(stdout, format, []string{"name", "category", "method", "label"}, rows, list)
		return 0, true
	case "get":
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "Error: ability get requires <name>")
			return 2, true
		}
		a, ok := p.GetAbility(pos[2])
		if !ok {
			fmt.Fprintf(stderr, "Error: ability %q not found.\n", pos[2])
			return 1, true
		}
		writeCLIRows(stdout, "json", nil, nil, formatAbilityForREST(a, ""))
		return 0, true
	case "run":
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "Error: ability run requires <name> [--input=<json>]")
			return 2, true
		}
		var input any
		if raw := strings.TrimSpace(flags["input"]); raw != "" {
			if err := json.Unmarshal([]byte(raw), &input); err != nil {
				fmt.Fprintf(stderr, "Error: --input must be valid JSON: %v\n", err)
				return 2, true
			}
		}
		out, err := p.ExecuteAbility(ctx, pr, pos[2], input)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		writeCLIRows(stdout, "json", nil, nil, out)
		return 0, true
	}
	return 0, false
}
