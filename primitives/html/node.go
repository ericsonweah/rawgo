package html

import (
	"context"
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"
)

// TrustedHTML represents a developer-vouched or sanitizer-produced HTML fragment.
// It is distinct from string so untrusted strings can never be rendered unescaped by accident.
// A TrustedHTML value is valid ONLY in HTML body/element content contexts, never inside
// attribute values, <script>, or <style> elements.
type TrustedHTML string

// NodeKind identifies the structural category of a Node in an HTML tree.
type NodeKind uint8

const (
	KindEmpty NodeKind = iota
	KindDoctype
	KindElement
	KindCustomElement
	KindText
	KindComment
	KindRawHTML
	KindTrustedScript
	KindTrustedStyle
	KindJSONScript
	KindFragment
	KindComponent
	KindError
)

// ForeignNamespace identifies whether an element belongs to HTML, SVG, or MathML namespace rules.
type ForeignNamespace uint8

const (
	NamespaceHTML ForeignNamespace = iota
	NamespaceSVG
	NamespaceMathML
)

// FragmentContext describes the intended parent insertion context when rendering an HTML fragment.
type FragmentContext string

const (
	// ContextAny allows any top-level fragment element except context-bound table/select internals when StrictFragmentContext is enabled.
	ContextAny FragmentContext = ""
	// ContextDocument requires a full HTML document root.
	ContextDocument FragmentContext = "document"
	// ContextBody represents normal flow content inside <body>, <div>, <main>, etc.
	ContextBody FragmentContext = "body"
	// ContextHead represents metadata content inside <head>.
	ContextHead FragmentContext = "head"
	// ContextTable represents children of <table> (<caption>, <colgroup>, <thead>, <tbody>, <tfoot>, <tr>).
	ContextTable FragmentContext = "table"
	// ContextTableSection represents children of <thead>, <tbody>, or <tfoot> (<tr>).
	ContextTableSection FragmentContext = "table_section"
	// ContextTableRow represents children of <tr> (<td>, <th>).
	ContextTableRow FragmentContext = "table_row"
	// ContextColgroup represents children of <colgroup> (<col>).
	ContextColgroup FragmentContext = "colgroup"
	// ContextSelect represents children of <select> (<option>, <optgroup>).
	ContextSelect FragmentContext = "select"
	// ContextOptgroup represents children of <optgroup> (<option>).
	ContextOptgroup FragmentContext = "optgroup"
	// ContextFieldset represents children of <fieldset> (<legend> and flow content).
	ContextFieldset FragmentContext = "fieldset"
	// ContextSVG represents SVG foreign content inside <svg>.
	ContextSVG FragmentContext = "svg"
	// ContextMathML represents MathML foreign content inside <math>.
	ContextMathML FragmentContext = "math"
)

// Item is implemented by both Node and Attribute so element constructors can accept
// attributes, classes, conditional modifiers, child elements, text, and components in any order.
type Item interface {
	applyToElement(el *Node)
}

// Component is a focused interface for stateful or context-aware reusable UI components.
// Implementations must be safe for concurrent invocation if shared across goroutines.
type Component interface {
	Item
	RenderNode(ctx context.Context) (Node, error)
}

// ComponentFunc adapts a function into a Component.
type ComponentFunc func(ctx context.Context) (Node, error)

// RenderNode calls f(ctx).
func (f ComponentFunc) RenderNode(ctx context.Context) (Node, error) {
	if f == nil {
		return Empty(), nil
	}
	return f(ctx)
}

func (f ComponentFunc) applyToElement(el *Node) {
	if f == nil {
		return
	}
	el.children = append(el.children, Node{
		kind:      KindComponent,
		component: f,
	})
}

// Attribute represents an HTML attribute or attribute group modifier on an element.
type Attribute struct {
	name      string
	value     string
	boolean   bool
	omitted   bool
	err       error
	multi     []Attribute
	styleMap  map[string]string
	isSrcdoc  bool
	srcdoc    *Node
}

func (a Attribute) applyToElement(el *Node) {
	if a.omitted {
		return
	}
	if len(a.multi) > 0 {
		for _, sub := range a.multi {
			sub.applyToElement(el)
		}
		return
	}
	el.attrs = append(el.attrs, a)
}

// Node represents an immutable-by-convention HTML element, text node, fragment, or component.
// Once constructed, a Node tree that is not mutated is safe for concurrent rendering across goroutines.
type Node struct {
	kind      NodeKind
	ns        ForeignNamespace
	tag       string
	text      string
	jsonVal   any
	attrs     []Attribute
	children  []Node
	component Component
	err       error
}

func (n Node) applyToElement(el *Node) {
	if n.kind == KindEmpty {
		return
	}
	if n.kind == KindFragment && len(n.attrs) > 0 && len(n.children) == 0 {
		for _, a := range n.attrs {
			a.applyToElement(el)
		}
		return
	}
	el.children = append(el.children, n)
}

// Kind returns the NodeKind of n.
func (n Node) Kind() NodeKind { return n.kind }

// Tag returns the element tag name if n is an element node.
func (n Node) Tag() string { return n.tag }

// IsEmpty reports whether n is an empty/no-op node.
func (n Node) IsEmpty() bool { return n.kind == KindEmpty }

// With clones n and applies additional attributes or child items, leaving the receiver n unmodified.
func (n Node) With(items ...Item) Node {
	cp := n.Clone()
	if cp.kind != KindElement && cp.kind != KindCustomElement && cp.kind != KindFragment {
		return cp
	}
	for _, it := range items {
		if it != nil {
			it.applyToElement(&cp)
		}
	}
	return cp
}

// Clone returns a deep copy of n so callers can safely derive modified trees from a shared template Node.
func (n Node) Clone() Node {
	cp := n
	if len(n.attrs) > 0 {
		cp.attrs = make([]Attribute, len(n.attrs))
		for i, a := range n.attrs {
			cp.attrs[i] = a.clone()
		}
	}
	if len(n.children) > 0 {
		cp.children = make([]Node, len(n.children))
		for i, c := range n.children {
			cp.children[i] = c.Clone()
		}
	}
	return cp
}

func (a Attribute) clone() Attribute {
	cp := a
	if len(a.multi) > 0 {
		cp.multi = make([]Attribute, len(a.multi))
		for i, m := range a.multi {
			cp.multi[i] = m.clone()
		}
	}
	if len(a.styleMap) > 0 {
		cp.styleMap = make(map[string]string, len(a.styleMap))
		for k, v := range a.styleMap {
			cp.styleMap[k] = v
		}
	}
	if a.srcdoc != nil {
		sd := a.srcdoc.Clone()
		cp.srcdoc = &sd
	}
	return cp
}

// Empty returns a no-op Node that renders nothing.
func Empty() Node {
	return Node{kind: KindEmpty}
}

// Doctype returns the standard HTML5 <!DOCTYPE html> declaration node.
func Doctype() Node {
	return Node{kind: KindDoctype, text: "html"}
}

// El constructs a standard HTML5 element node with the given tag and items (attributes or children).
func El(tag string, items ...Item) Node {
	node := Node{
		kind: KindElement,
		tag:  tag,
	}
	for _, it := range items {
		if it != nil {
			it.applyToElement(&node)
		}
	}
	return node
}

// CustomElement constructs a validated HTML5 custom element (whose tag name must contain a hyphen, e.g. "rawgo-card").
func CustomElement(tag string, items ...Item) Node {
	node := Node{
		kind: KindCustomElement,
		tag:  tag,
	}
	for _, it := range items {
		if it != nil {
			it.applyToElement(&node)
		}
	}
	return node
}

// Text constructs a text node whose content is automatically context-escaped during rendering.
func Text(s string) Node {
	if s == "" {
		return Empty()
	}
	return Node{
		kind: KindText,
		text: s,
	}
}

// Textf constructs a formatted text node whose content is automatically context-escaped during rendering.
func Textf(format string, args ...any) Node {
	return Text(fmt.Sprintf(format, args...))
}

// Comment constructs a validated HTML5 comment node (<!-- ... -->).
// Comments containing "--", "-->", or starting with ">" are rejected at render time with ErrInvalidComment.
func Comment(text string) Node {
	return Node{
		kind: KindComment,
		text: text,
	}
}

// RawHTML constructs a node from an explicitly trusted TrustedHTML value.
// It is valid only inside normal element body content, never inside <script>, <style>, or attributes.
func RawHTML(trusted TrustedHTML) Node {
	if trusted == "" {
		return Empty()
	}
	return Node{
		kind: KindRawHTML,
		text: string(trusted),
	}
}

// FromTemplateHTML adapts a standard-library template.HTML value into a RawHTML node.
func FromTemplateHTML(h template.HTML) Node {
	return RawHTML(TrustedHTML(h))
}

// TrustedScript constructs a <script> element containing developer-authored JavaScript code
// and an optional CSP nonce. It validates that code contains no "</script" or "<!--" breakout sequences.
func TrustedScript(code string, nonce string, extraAttrs ...Attribute) Node {
	n := Node{
		kind: KindElement,
		tag:  "script",
		children: []Node{
			{
				kind: KindTrustedScript,
				text: code,
			},
		},
	}
	if strings.TrimSpace(nonce) != "" {
		n.attrs = append(n.attrs, Attr("nonce", nonce))
	}
	n.attrs = append(n.attrs, extraAttrs...)
	return n
}

// JSONScript constructs a <script type="application/json"> (or custom JSON MIME type such as
// "application/ld+json") element that safely serializes v with '<', '>', '&', U+2028, and U+2029 escaped.
func JSONScript(id string, v any, mimeType ...string) Node {
	scriptType := "application/json"
	if len(mimeType) > 0 && strings.TrimSpace(mimeType[0]) != "" {
		scriptType = strings.TrimSpace(mimeType[0])
	}
	n := Node{
		kind: KindElement,
		tag:  "script",
		attrs: []Attribute{
			Attr("type", scriptType),
		},
		children: []Node{
			{
				kind:    KindJSONScript,
				jsonVal: v,
			},
		},
	}
	if strings.TrimSpace(id) != "" {
		n.attrs = append([]Attribute{Attr("id", id)}, n.attrs...)
	}
	return n
}

// TrustedStyle constructs a <style> element containing developer-authored CSS rules and an optional CSP nonce.
// It validates that css contains no "</style", "<!--", "@import", or "expression(" sequences.
func TrustedStyle(css string, nonce string, extraAttrs ...Attribute) Node {
	n := Node{
		kind: KindElement,
		tag:  "style",
		children: []Node{
			{
				kind: KindTrustedStyle,
				text: css,
			},
		},
	}
	if strings.TrimSpace(nonce) != "" {
		n.attrs = append(n.attrs, Attr("nonce", nonce))
	}
	n.attrs = append(n.attrs, extraAttrs...)
	return n
}

// Fragment groups multiple items (elements, text, or attributes) without introducing a wrapper tag.
func Fragment(items ...Item) Node {
	f := Node{kind: KindFragment}
	for _, it := range items {
		if it != nil {
			it.applyToElement(&f)
		}
	}
	return f
}

// Group is an alias for Fragment.
func Group(items ...Item) Node {
	return Fragment(items...)
}

// FromComponent wraps a Component into a Node.
func FromComponent(c Component) Node {
	if c == nil {
		return Empty()
	}
	return Node{
		kind:      KindComponent,
		component: c,
	}
}

// If returns item when cond is true, or an omitted Item when cond is false.
func If(cond bool, item Item) Item {
	if !cond || item == nil {
		return Empty()
	}
	return item
}

// IfFunc evaluates fn() only when cond is true, avoiding nil-dereference when building conditional subtrees.
func IfFunc(cond bool, fn func() Item) Item {
	if !cond || fn == nil {
		return Empty()
	}
	it := fn()
	if it == nil {
		return Empty()
	}
	return it
}

// IfElse returns thenItem when cond is true, and elseItem when cond is false.
func IfElse(cond bool, thenItem, elseItem Item) Item {
	if cond {
		if thenItem == nil {
			return Empty()
		}
		return thenItem
	}
	if elseItem == nil {
		return Empty()
	}
	return elseItem
}

// Unless returns item when cond is false, or Empty() when cond is true.
func Unless(cond bool, item Item) Item {
	return If(!cond, item)
}

// Map transforms a slice of values into a Fragment of items using fn(value, index).
func Map[T any](items []T, fn func(item T, index int) Item) Node {
	if len(items) == 0 || fn == nil {
		return Empty()
	}
	f := Node{
		kind:     KindFragment,
		children: make([]Node, 0, len(items)),
	}
	for i, v := range items {
		if it := fn(v, i); it != nil {
			it.applyToElement(&f)
		}
	}
	return f
}

// Each transforms a slice of values into a Fragment of items using fn(value).
func Each[T any](items []T, fn func(item T) Item) Node {
	if len(items) == 0 || fn == nil {
		return Empty()
	}
	return Map(items, func(item T, _ int) Item {
		return fn(item)
	})
}

// ============================================================================
// Attribute Constructors
// ============================================================================

// Attr creates a standard key="value" HTML attribute.
// Empty string values render explicitly as key=""; use AttrIf to conditionally omit an attribute.
func Attr(name, value string) Attribute {
	return Attribute{
		name:  name,
		value: value,
	}
}

// AttrIf creates an attribute when cond is true, and omits it when cond is false.
func AttrIf(cond bool, name, value string) Attribute {
	if !cond {
		return Attribute{omitted: true}
	}
	return Attr(name, value)
}

// BoolAttr creates a boolean HTML attribute (e.g., disabled, required, checked).
// When enabled is true, it renders in canonical HTML5 minimized form (e.g. `disabled`).
// When enabled is false, it is omitted completely.
func BoolAttr(name string, enabled bool) Attribute {
	if !enabled {
		return Attribute{omitted: true}
	}
	return Attribute{
		name:    name,
		boolean: true,
	}
}

// Attrs groups multiple attributes into a single Item.
func Attrs(attrs ...Attribute) Attribute {
	return Attribute{multi: attrs}
}

// ID sets the `id` attribute.
func ID(id string) Attribute { return Attr("id", id) }

// Class appends one or more CSS class names to the element's `class` attribute.
// Multiple Class/Classes/ClassMap attributes on the same element are merged deterministically
// in first-seen token order with duplicates removed.
func Class(classes ...string) Attribute {
	var tokens []string
	for _, c := range classes {
		for _, tok := range strings.Fields(c) {
			if tok != "" {
				tokens = append(tokens, tok)
			}
		}
	}
	if len(tokens) == 0 {
		return Attribute{omitted: true}
	}
	return Attribute{
		name:  "class",
		value: strings.Join(tokens, " "),
	}
}

// Classes is an alias for Class.
func Classes(classes ...string) Attribute {
	return Class(classes...)
}

// ClassIf includes classes when cond is true.
func ClassIf(cond bool, classes ...string) Attribute {
	if !cond {
		return Attribute{omitted: true}
	}
	return Class(classes...)
}

// ClassMap includes all keys from classes whose boolean value is true, sorted alphabetically for determinism.
func ClassMap(classes map[string]bool) Attribute {
	if len(classes) == 0 {
		return Attribute{omitted: true}
	}
	keys := make([]string, 0, len(classes))
	for k, enabled := range classes {
		if enabled && strings.TrimSpace(k) != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return Attribute{omitted: true}
	}
	sort.Strings(keys)
	return Class(keys...)
}

// Data sets a `data-<key>` attribute (automatically prefixing "data-" if not already present).
func Data(key, value string) Attribute {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return Attribute{
			name: "",
			err:  newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, "", "", "data-", "data-* attribute key cannot be empty"),
		}
	}
	if !strings.HasPrefix(strings.ToLower(clean), "data-") {
		clean = "data-" + clean
	}
	return Attr(clean, value)
}

// DataMap sets multiple `data-*` attributes in deterministic sorted key order.
func DataMap(kv map[string]string) Attribute {
	if len(kv) == 0 {
		return Attribute{omitted: true}
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Attribute, 0, len(keys))
	for _, k := range keys {
		out = append(out, Data(k, kv[k]))
	}
	return Attribute{multi: out}
}

// Aria sets an `aria-<key>` attribute (automatically prefixing "aria-" if not already present).
func Aria(key, value string) Attribute {
	clean := strings.TrimSpace(key)
	if clean == "" {
		return Attribute{
			name: "",
			err:  newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, "", "", "aria-", "aria-* attribute key cannot be empty"),
		}
	}
	if !strings.HasPrefix(strings.ToLower(clean), "aria-") {
		clean = "aria-" + clean
	}
	return Attr(clean, value)
}

// AriaBool sets an `aria-<key>="true"` or `aria-<key>="false"` attribute (ARIA boolean states require explicit "true"/"false" strings).
func AriaBool(key string, val bool) Attribute {
	if val {
		return Aria(key, "true")
	}
	return Aria(key, "false")
}

// Role sets the ARIA `role` attribute.
func Role(role string) Attribute { return Attr("role", role) }

// StyleAttr sets the `style` attribute from a validated map of CSS property->value pairs in deterministic sorted order.
func StyleAttr(declarations map[string]string) Attribute {
	if len(declarations) == 0 {
		return Attribute{omitted: true}
	}
	cp := make(map[string]string, len(declarations))
	for k, v := range declarations {
		cp[k] = v
	}
	return Attribute{
		name:     "style",
		styleMap: cp,
	}
}

// StyleRaw sets a validated inline CSS `style` string attribute.
func StyleRaw(css string) Attribute {
	return Attr("style", css)
}

// Href sets the `href` URL attribute (validated against safe URL schemes).
func Href(url string) Attribute { return Attr("href", url) }

// Src sets the `src` URL attribute (validated against safe URL schemes).
func Src(url string) Attribute { return Attr("src", url) }

// Srcset sets the `srcset` responsive image attribute (each candidate URL validated).
func Srcset(srcset string) Attribute { return Attr("srcset", srcset) }

// Action sets the form `action` URL attribute (validated against safe URL schemes).
func Action(url string) Attribute { return Attr("action", url) }

// FormAction sets the button/input `formaction` URL attribute (validated against safe URL schemes).
func FormAction(url string) Attribute { return Attr("formaction", url) }

// Method sets the form `method` attribute.
func Method(method string) Attribute { return Attr("method", method) }

// Type sets the `type` attribute.
func Type(t string) Attribute { return Attr("type", t) }

// Name sets the `name` attribute.
func Name(name string) Attribute { return Attr("name", name) }

// Value sets the `value` attribute.
func Value(val string) Attribute { return Attr("value", val) }

// Placeholder sets the `placeholder` attribute.
func Placeholder(text string) Attribute { return Attr("placeholder", text) }

// For sets the label `for` attribute.
func For(id string) Attribute { return Attr("for", id) }

// TitleAttr sets the `title` attribute.
func TitleAttr(title string) Attribute { return Attr("title", title) }

// Alt sets the `alt` attribute.
func Alt(alt string) Attribute { return Attr("alt", alt) }

// Target sets the `target` attribute.
func Target(target string) Attribute { return Attr("target", target) }

// Rel sets the `rel` attribute.
func Rel(rel string) Attribute { return Attr("rel", rel) }

// Nonce sets the CSP `nonce` attribute.
func Nonce(nonce string) Attribute {
	if strings.TrimSpace(nonce) == "" {
		return Attribute{omitted: true}
	}
	return Attr("nonce", nonce)
}

// Integrity sets the Subresource Integrity (`integrity`) attribute.
func Integrity(sri string) Attribute { return Attr("integrity", sri) }

// CrossOrigin sets the `crossorigin` attribute.
func CrossOrigin(v string) Attribute { return Attr("crossorigin", v) }

// Autocomplete sets the `autocomplete` attribute.
func Autocomplete(v string) Attribute { return Attr("autocomplete", v) }

// TabIndex sets the `tabindex` attribute.
func TabIndex(idx int) Attribute { return Attr("tabindex", strconv.Itoa(idx)) }

// Lang sets the `lang` attribute.
func Lang(lang string) Attribute { return Attr("lang", lang) }

// Dir sets the `dir` attribute ("ltr", "rtl", "auto").
func Dir(dir string) Attribute { return Attr("dir", dir) }

// Standard HTML5 boolean attribute helpers:

// Disabled sets the boolean `disabled` attribute.
func Disabled(b bool) Attribute { return BoolAttr("disabled", b) }

// Checked sets the boolean `checked` attribute.
func Checked(b bool) Attribute { return BoolAttr("checked", b) }

// Required sets the boolean `required` attribute.
func Required(b bool) Attribute { return BoolAttr("required", b) }

// Readonly sets the boolean `readonly` attribute.
func Readonly(b bool) Attribute { return BoolAttr("readonly", b) }

// Multiple sets the boolean `multiple` attribute.
func Multiple(b bool) Attribute { return BoolAttr("multiple", b) }

// Selected sets the boolean `selected` attribute.
func Selected(b bool) Attribute { return BoolAttr("selected", b) }

// Hidden sets the boolean `hidden` attribute.
func Hidden(b bool) Attribute { return BoolAttr("hidden", b) }

// Autofocus sets the boolean `autofocus` attribute.
func Autofocus(b bool) Attribute { return BoolAttr("autofocus", b) }

// Novalidate sets the boolean `novalidate` attribute.
func Novalidate(b bool) Attribute { return BoolAttr("novalidate", b) }

// Open sets the boolean `open` attribute on <details> or <dialog>.
func Open(b bool) Attribute { return BoolAttr("open", b) }

// Defer sets the boolean `defer` attribute on <script>.
func Defer(b bool) Attribute { return BoolAttr("defer", b) }

// Async sets the boolean `async` attribute on <script>.
func Async(b bool) Attribute { return BoolAttr("async", b) }

// Inert sets the boolean `inert` attribute.
func Inert(b bool) Attribute { return BoolAttr("inert", b) }
