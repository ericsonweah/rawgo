package view

import (
	"sort"
	"strings"
)

const bladeParentToken = "\u0000__RN_PARENT__\u0000"

// SafeHTML marks a string as pre-escaped/trusted HTML so Blade {{ ... }} interpolation
// outputs it without double-escaping (isomorphic with __RNSafeHtml in @rawgo/reactive).
type SafeHTML string

// String returns the raw HTML string.
func (s SafeHTML) String() string { return string(s) }

// ToHTML returns the raw HTML string.
func (s SafeHTML) ToHTML() string { return string(s) }

// isValidSafeAttrName matches ^[a-zA-Z_:][a-zA-Z0-9:._-]*$ without regexp overhead.
func isValidSafeAttrName(s string) bool {
	if len(s) == 0 {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z') || c0 == '_' || c0 == ':') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == ':' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AttributesBag models Laravel Blade / @rawgo/reactive component $attributes with
// .Merge, .Class, .Style, .Only, .Except, .Forget, .Has, and .Get.
type AttributesBag struct {
	keys  []string
	attrs map[string]any
}

// NewAttributesBag creates a component attribute bag from a map of props/attributes.
func NewAttributesBag(initial map[string]any) *AttributesBag {
	if len(initial) == 0 {
		return &AttributesBag{
			attrs: make(map[string]any),
		}
	}
	attrs := make(map[string]any, len(initial))
	keys := make([]string, 0, len(initial))
	for k, v := range initial {
		keys = append(keys, k)
		attrs[k] = v
	}
	sort.Strings(keys)
	return &AttributesBag{
		keys:  keys,
		attrs: attrs,
	}
}

func (b *AttributesBag) clone() *AttributesBag {
	if b == nil {
		return NewAttributesBag(nil)
	}
	out := &AttributesBag{
		keys:  append([]string(nil), b.keys...),
		attrs: make(map[string]any, len(b.attrs)),
	}
	for k, v := range b.attrs {
		out.attrs[k] = v
	}
	return out
}

// All returns a shallow copy of the attributes map.
func (b *AttributesBag) All() map[string]any {
	return b.clone().attrs
}

// Has reports whether key is present in the attribute bag.
func (b *AttributesBag) Has(key string) bool {
	if b == nil {
		return false
	}
	_, ok := b.attrs[key]
	return ok
}

// Get returns the attribute value for key or defaultVal if absent.
func (b *AttributesBag) Get(key string, defaultVal ...any) any {
	if b != nil {
		if v, ok := b.attrs[key]; ok {
			return v
		}
	}
	if len(defaultVal) > 0 {
		return defaultVal[0]
	}
	return nil
}

// Forget removes one or more keys in-place (used by @props) and returns the bag.
func (b *AttributesBag) Forget(keys ...string) *AttributesBag {
	if b == nil {
		return NewAttributesBag(nil)
	}
	drop := make(map[string]bool, len(keys))
	for _, k := range keys {
		drop[k] = true
		delete(b.attrs, k)
	}
	filtered := b.keys[:0]
	for _, k := range b.keys {
		if !drop[k] {
			filtered = append(filtered, k)
		}
	}
	b.keys = filtered
	return b
}

// Only returns a new AttributesBag containing only the specified keys.
func (b *AttributesBag) Only(keys ...string) *AttributesBag {
	keep := make(map[string]bool, len(keys))
	for _, k := range keys {
		keep[k] = true
	}
	out := NewAttributesBag(nil)
	if b == nil {
		return out
	}
	for _, k := range b.keys {
		if keep[k] {
			out.keys = append(out.keys, k)
			out.attrs[k] = b.attrs[k]
		}
	}
	return out
}

// Except returns a new AttributesBag excluding the specified keys.
func (b *AttributesBag) Except(keys ...string) *AttributesBag {
	drop := make(map[string]bool, len(keys))
	for _, k := range keys {
		drop[k] = true
	}
	out := NewAttributesBag(nil)
	if b == nil {
		return out
	}
	for _, k := range b.keys {
		if !drop[k] {
			out.keys = append(out.keys, k)
			out.attrs[k] = b.attrs[k]
		}
	}
	return out
}

// Merge returns a new AttributesBag combining defaults with existing attributes
// (concatenating/deduplicating classes and merging inline styles).
func (b *AttributesBag) Merge(more map[string]any) *AttributesBag {
	out := b.clone()
	if len(more) == 0 {
		return out
	}
	moreKeys := make([]string, 0, len(more))
	for k := range more {
		moreKeys = append(moreKeys, k)
	}
	sort.Strings(moreKeys)
	for _, k := range moreKeys {
		v := more[k]
		if !out.Has(k) {
			out.keys = append(out.keys, k)
		}
		switch k {
		case "class":
			out.attrs["class"] = bladeMergeClass(v, out.attrs["class"])
		case "style":
			out.attrs["style"] = bladeMergeStyle(v, out.attrs["style"])
		default:
			if !out.Has(k) || out.attrs[k] == nil || out.attrs[k] == "" {
				out.attrs[k] = v
			}
		}
	}
	return out
}

// Class merges conditional class definitions into the attribute bag.
func (b *AttributesBag) Class(value any) *AttributesBag {
	return b.Merge(map[string]any{"class": value})
}

// Style merges conditional style definitions into the attribute bag.
func (b *AttributesBag) Style(value any) *AttributesBag {
	return b.Merge(map[string]any{"style": value})
}

// ToHTML renders the attribute bag as a safe HTML attribute string.
func (b *AttributesBag) ToHTML() string {
	return b.String()
}

// String renders the attribute bag as an HTML attribute string (matching @rawgo/reactive AttributesBag.toString).
func (b *AttributesBag) String() string {
	if b == nil || len(b.attrs) == 0 {
		return ""
	}
	var sb strings.Builder
	wrote := false
	for _, k := range b.keys {
		vRaw, ok := b.attrs[k]
		if !ok || vRaw == nil || vRaw == false {
			continue
		}
		if !isValidSafeAttrName(k) {
			continue
		}
		if wrote {
			sb.WriteByte(' ')
		}
		wrote = true
		if vRaw == true {
			sb.WriteString(k)
			continue
		}
		valStr := bladeEscapeString(vRaw)
		sb.WriteString(k)
		sb.WriteString(`="`)
		sb.WriteString(valStr)
		sb.WriteByte('"')
	}
	return sb.String()
}

// SlotsBag models $slots inside a Blade component (matching __rn_createSlotsBag in @rawgo/reactive).
type SlotsBag struct {
	slots map[string]string
}

// NewSlotsBag creates a SlotsBag from named slot strings.
var emptySlotsBag = &SlotsBag{}

func NewSlotsBag(slots map[string]string) *SlotsBag {
	if len(slots) == 0 {
		return emptySlotsBag
	}
	cp := make(map[string]string, len(slots))
	for k, v := range slots {
		cp[k] = v
	}
	return &SlotsBag{slots: cp}
}

// Has reports whether the named slot exists and has non-whitespace content.
func (s *SlotsBag) Has(name string) bool {
	if s == nil {
		return false
	}
	v, ok := s.slots[name]
	return ok && strings.TrimSpace(v) != ""
}

// Render returns the named slot content as SafeHTML or fallback if empty.
func (s *SlotsBag) Render(name string, def ...string) SafeHTML {
	if s.Has(name) {
		return SafeHTML(strings.TrimSpace(s.slots[name]))
	}
	if len(def) > 0 {
		return SafeHTML(def[0])
	}
	return ""
}

// Any reports whether any named slot has non-empty content.
func (s *SlotsBag) Any() bool {
	if s == nil {
		return false
	}
	for _, v := range s.slots {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// LoopMeta models Laravel Blade's $loop variable inside @foreach and @forelse loops.
type LoopMeta struct {
	Index     int       `json:"index"`
	Iteration int       `json:"iteration"`
	Remaining int       `json:"remaining"`
	Count     int       `json:"count"`
	First     bool      `json:"first"`
	Last      bool      `json:"last"`
	Even      bool      `json:"even"`
	Odd       bool      `json:"odd"`
	Depth     int       `json:"depth"`
	Parent    *LoopMeta `json:"parent,omitempty"`
}

// CustomDirectiveFunc is the signature for custom Blade directives registered via Engine.Directive.
type CustomDirectiveFunc func(args string, eval func(expr string) (any, error)) (string, error)

// BladeTokenType identifies a lexed Blade token.
type BladeTokenType string

const (
	TokenText             BladeTokenType = "TEXT"
	TokenInterpolation    BladeTokenType = "INTERPOLATION"
	TokenRawInterpolation BladeTokenType = "RAW_INTERPOLATION"
	TokenDirective        BladeTokenType = "DIRECTIVE"
	TokenComponentOpen    BladeTokenType = "COMPONENT_OPEN"
	TokenComponentClose   BladeTokenType = "COMPONENT_CLOSE"
)

// BladeToken represents a single token produced by BladeLexer.
type BladeToken struct {
	Type        BladeTokenType
	Value       string
	Name        string
	Args        string
	HasArgs     bool
	Attrs       string
	SelfClosing bool
}

// BladeLexer tokenizes Blade templates with the exact same lexical rules as @rawgo/reactive/parser/Lexer.js.
type BladeLexer struct {
	input  string
	cursor int
	tokens []BladeToken
}

// NewBladeLexer creates a new BladeLexer for input.
func NewBladeLexer(input string) *BladeLexer {
	return &BladeLexer{input: input}
}

// Tokenize scans the input into a slice of BladeTokens.
func (l *BladeLexer) Tokenize() []BladeToken {
	if l.tokens == nil && len(l.input) > 0 {
		est := len(l.input)/24 + 4
		if est > 256 {
			est = 256
		}
		l.tokens = make([]BladeToken, 0, est)
	}
	for l.cursor < len(l.input) {
		// 1. Blade comments: {{-- ... --}}
		if l.startsWith("{{--") {
			end := strings.Index(l.input[l.cursor+4:], "--}}")
			if end == -1 {
				l.cursor = len(l.input)
			} else {
				l.cursor += 4 + end + 4
			}
			continue
		}

		// 2. Escapes: @@ and @{{
		if l.startsWith("@@") {
			l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: "@"})
			l.cursor += 2
			continue
		}
		if l.startsWith("@{{") {
			l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: "{{"})
			l.cursor += 3
			continue
		}

		// 3. Raw interpolation: {!! ... !!}
		if l.startsWith("{!!") {
			l.readRawInterpolation()
			continue
		}

		// 4. Escaped interpolation: {{ ... }}
		if l.startsWith("{{") {
			l.readInterpolation()
			continue
		}

		// 5. Component tags: <x-foo>, <x:foo>, </x-foo>, </x:foo>
		if l.startsWith("<x-") || l.startsWith("<x:") {
			l.readComponentOpen()
			continue
		}
		if l.startsWith("</x-") || l.startsWith("</x:") {
			l.readComponentClose()
			continue
		}

		// 6. Directives: @if(...), @foreach(...), @csrf, etc.
		if l.input[l.cursor] == '@' {
			if l.isEmailOrWordAt() {
				l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: "@"})
				l.cursor++
				continue
			}
			l.readDirectiveOrText()
			continue
		}

		// 7. Plain text
		l.readText()
	}
	return l.tokens
}

func (l *BladeLexer) startsWith(prefix string) bool {
	return strings.HasPrefix(l.input[l.cursor:], prefix)
}

func (l *BladeLexer) isEmailOrWordAt() bool {
	if l.cursor == 0 {
		return false
	}
	prev := l.input[l.cursor-1]
	isPrevWord := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '.' || prev == '-'
	if !isPrevWord {
		return false
	}
	// Check if followed by domain.tld (e.g. @ops.rawgo.local)
	i := l.cursor + 1
	for i < len(l.input) && isDirectiveIdentChar(l.input[i]) {
		i++
	}
	if i > l.cursor+1 && i+1 < len(l.input) && l.input[i] == '.' && isDirectiveIdentChar(l.input[i+1]) {
		return true
	}
	return false
}

func (l *BladeLexer) readText() {
	start := l.cursor
	input := l.input
	n := len(input)
	for l.cursor < n {
		ch := input[l.cursor]
		if ch != '{' && ch != '@' && ch != '<' {
			l.cursor++
			continue
		}
		if ch == '@' {
			break
		}
		if ch == '{' {
			if l.cursor+1 < n && (input[l.cursor+1] == '{' || (l.cursor+2 < n && input[l.cursor+1] == '!' && input[l.cursor+2] == '!')) {
				break
			}
			l.cursor++
			continue
		}
		// ch == '<'
		if l.startsWith("<x-") || l.startsWith("<x:") || l.startsWith("</x-") || l.startsWith("</x:") {
			break
		}
		l.cursor++
	}
	if l.cursor > start {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: input[start:l.cursor]})
	}
}

func (l *BladeLexer) readInterpolation() {
	start := l.cursor + 2
	end := findClosingDelimiterOutsideQuotes(l.input, start, "}}")
	if end == -1 {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[l.cursor:]})
		l.cursor = len(l.input)
		return
	}
	expr := strings.TrimSpace(l.input[start:end])
	l.tokens = append(l.tokens, BladeToken{Type: TokenInterpolation, Value: expr})
	l.cursor = end + 2
}

func (l *BladeLexer) readRawInterpolation() {
	start := l.cursor + 3
	end := findClosingDelimiterOutsideQuotes(l.input, start, "!!}")
	if end == -1 {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[l.cursor:]})
		l.cursor = len(l.input)
		return
	}
	expr := strings.TrimSpace(l.input[start:end])
	l.tokens = append(l.tokens, BladeToken{Type: TokenRawInterpolation, Value: expr})
	l.cursor = end + 3
}

func findClosingDelimiterOutsideQuotes(s string, start int, delim string) int {
	var quote byte
	esc := false
	for i := start; i <= len(s)-len(delim); i++ {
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
		if strings.HasPrefix(s[i:], delim) {
			return i
		}
	}
	return -1
}

func (l *BladeLexer) readDirectiveOrText() {
	name, args, hasArgs, ok := l.readDirective()
	if !ok {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: "@"})
		l.cursor++
		return
	}

	l.tokens = append(l.tokens, BladeToken{
		Type:    TokenDirective,
		Name:    name,
		Args:    args,
		HasArgs: hasArgs,
	})

	if name == "verbatim" {
		l.readRawUntilEndDirective("endverbatim")
		return
	}
	if name == "docscode" {
		l.readRawUntilEndDirective("enddocscode")
		return
	}
	if name == "markdown" {
		isInline := hasArgs && strings.TrimSpace(args) != "" && !hasMatchingMarkdownEndDirective(l.input, l.cursor)
		if !isInline {
			l.readMarkdownUntilEndDirective()
			return
		}
	}
	if name == "php" && !hasArgs {
		l.readRawUntilEndDirective("endphp")
		return
	}
	if (name == "presence" || name == "livePresence") && hasMatchingEndDirective(l.input, l.cursor, name, "endpresence") {
		l.readRawUntilEndDirective("endpresence")
		return
	}
	if (name == "crdt" || name == "liveCrdt") && hasMatchingEndDirective(l.input, l.cursor, name, "endcrdt") {
		l.readRawUntilEndDirective("endcrdt")
		return
	}
	if name == "island" {
		l.maybeReadIslandFallbackChain()
	}
}

func (l *BladeLexer) readDirective() (name string, args string, hasArgs bool, ok bool) {
	if l.cursor >= len(l.input) || l.input[l.cursor] != '@' {
		return "", "", false, false
	}
	start := l.cursor
	l.cursor++ // '@'
	nameStart := l.cursor
	for l.cursor < len(l.input) && isDirectiveIdentChar(l.input[l.cursor]) {
		l.cursor++
	}
	name = l.input[nameStart:l.cursor]
	if name == "" {
		l.cursor = start
		return "", "", false, false
	}

	// If followed immediately by '=' or '.modifier=' (DOM event shorthand like @click="..." or @submit.prevent="..."),
	// or if name is a standard CSS at-rule, treat '@' as literal text rather than a Blade directive.
	if l.cursor < len(l.input) && (l.input[l.cursor] == '=' || (l.input[l.cursor] == '.' && !strings.HasPrefix(l.input[l.cursor:], ".fallback"))) {
		l.cursor = start
		return "", "", false, false
	}
	switch strings.ToLower(name) {
	case "media", "supports", "container", "keyframes", "layer", "font-face", "charset", "property", "scope", "starting-style", "view-transition", "page", "counter-style", "font-palette-values":
		l.cursor = start
		return "", "", false, false
	}

	// Allow optional whitespace before '(' for control directives like @if (...)
	wsCursor := l.cursor
	for wsCursor < len(l.input) && (l.input[wsCursor] == ' ' || l.input[wsCursor] == '\t') {
		wsCursor++
	}
	if wsCursor < len(l.input) && l.input[wsCursor] == '(' {
		inner, endPos := readBalancedParens(l.input, wsCursor)
		args = strings.TrimSpace(inner)
		hasArgs = true
		l.cursor = endPos
	}
	return name, args, hasArgs, true
}

func isDirectiveIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func readBalancedParens(input string, pos int) (string, int) {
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
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return input[pos+1 : i], i + 1
			}
		}
	}
	return "", len(input)
}

func (l *BladeLexer) readRawUntilEndDirective(endName string) {
	endTag := "@" + endName
	start := l.cursor
	idx := strings.Index(l.input[start:], endTag)
	if idx == -1 {
		if start < len(l.input) {
			l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[start:]})
		}
		l.cursor = len(l.input)
		return
	}
	absIdx := start + idx
	if absIdx > start {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[start:absIdx]})
	}
	l.cursor = absIdx
	if name, args, hasArgs, ok := l.readDirective(); ok {
		l.tokens = append(l.tokens, BladeToken{
			Type:    TokenDirective,
			Name:    name,
			Args:    args,
			HasArgs: hasArgs,
		})
	}
}

func (l *BladeLexer) maybeReadIslandFallbackChain() {
	i := l.cursor
	for i < len(l.input) && (l.input[i] == ' ' || l.input[i] == '\t' || l.input[i] == '\n' || l.input[i] == '\r') {
		i++
	}
	if !strings.HasPrefix(l.input[i:], ".fallback") {
		return
	}
	i += len(".fallback")
	for i < len(l.input) && (l.input[i] == ' ' || l.input[i] == '\t') {
		i++
	}
	if i >= len(l.input) || l.input[i] != '(' {
		return
	}
	inner, endPos := readBalancedParens(l.input, i)
	l.cursor = endPos
	l.tokens = append(l.tokens,
		BladeToken{Type: TokenDirective, Name: "islandfallback", Args: strings.TrimSpace(inner), HasArgs: true},
		BladeToken{Type: TokenDirective, Name: "endisland"},
	)
}

func (l *BladeLexer) readComponentOpen() {
	l.cursor += 3 // "<x-" or "<x:"
	nameStart := l.cursor
	for l.cursor < len(l.input) && isComponentNameChar(l.input[l.cursor]) {
		l.cursor++
	}
	name := l.input[nameStart:l.cursor]

	attrsStart := l.cursor
	var quote byte
	esc := false
	for l.cursor < len(l.input) {
		ch := l.input[l.cursor]
		if quote != 0 {
			if esc {
				esc = false
				l.cursor++
				continue
			}
			if ch == '\\' {
				esc = true
				l.cursor++
				continue
			}
			if ch == quote {
				quote = 0
			}
			l.cursor++
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			l.cursor++
			continue
		}
		if ch == '>' {
			break
		}
		l.cursor++
	}
	rawInside := l.input[attrsStart:l.cursor]
	trimmedInside := strings.TrimSpace(rawInside)
	selfClosing := strings.HasSuffix(trimmedInside, "/")
	attrs := rawInside
	if selfClosing {
		lastSlash := strings.LastIndex(rawInside, "/")
		if lastSlash != -1 {
			attrs = rawInside[:lastSlash]
		}
	}
	if l.cursor < len(l.input) && l.input[l.cursor] == '>' {
		l.cursor++
	}
	l.tokens = append(l.tokens, BladeToken{
		Type:        TokenComponentOpen,
		Name:        name,
		Attrs:       attrs,
		SelfClosing: selfClosing,
	})
	if !selfClosing && isRawLiveBodyComponent(name) {
		l.readRawUntilComponentClose(name)
	}
}

func isRawLiveBodyComponent(name string) bool {
	clean := strings.TrimSpace(name)
	switch clean {
	case "presence", "live-presence", "live:presence", "live.presence",
		"crdt", "live-crdt", "live:crdt", "live.crdt",
		"markdown":
		return true
	}
	return false
}

func (l *BladeLexer) readRawUntilComponentClose(name string) {
	closeHyphen := "</x-" + name + ">"
	closeColon := "</x:" + name + ">"
	start := l.cursor
	idx := strings.Index(l.input[start:], closeHyphen)
	closeLen := len(closeHyphen)
	if idx == -1 {
		idx = strings.Index(l.input[start:], closeColon)
		closeLen = len(closeColon)
	}
	if idx == -1 {
		return
	}
	absIdx := start + idx
	if absIdx > start {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[start:absIdx]})
	}
	l.cursor = absIdx + closeLen
	l.tokens = append(l.tokens, BladeToken{
		Type: TokenComponentClose,
		Name: name,
	})
}

func hasMatchingEndDirective(input string, start int, openName, endName string) bool {
	endIdx := findDirectiveAt(input, start, endName)
	if endIdx == -1 {
		return false
	}
	nextOpenIdx := findDirectiveAt(input, start, openName)
	if nextOpenIdx != -1 && nextOpenIdx < endIdx {
		return false
	}
	return true
}

func findDirectiveAt(input string, start int, name string) int {
	needle := "@" + name
	pos := start
	for pos < len(input) {
		idx := strings.Index(input[pos:], needle)
		if idx == -1 {
			return -1
		}
		abs := pos + idx
		after := abs + len(needle)
		if after >= len(input) || !isDirectiveIdentChar(input[after]) {
			return abs
		}
		pos = abs + 1
	}
	return -1
}

// findMarkdownEndDirective locates the closing @endmarkdown outside fenced code blocks (``` / ~~~) and inline code spans (`...`).
func findMarkdownEndDirective(input string, start int) int {
	pos := start
	var inFence byte
	fenceLen := 0
	atLineStart := true

	for pos < len(input) {
		if atLineStart {
			lineEnd := strings.IndexByte(input[pos:], '\n')
			var line string
			if lineEnd == -1 {
				line = input[pos:]
			} else {
				line = input[pos : pos+lineEnd]
			}
			trimmedLine := strings.TrimRight(line, "\r")
			if inFence != 0 {
				if matchFenceClose(trimmedLine, inFence, fenceLen) {
					inFence = 0
					fenceLen = 0
				}
				if lineEnd == -1 {
					return -1
				}
				pos += lineEnd + 1
				atLineStart = true
				continue
			}
			if fc, fl, _, _, ok := matchFenceOpen(trimmedLine); ok {
				inFence = fc
				fenceLen = fl
				if lineEnd == -1 {
					return -1
				}
				pos += lineEnd + 1
				atLineStart = true
				continue
			}
		}

		ch := input[pos]
		if ch == '\n' {
			atLineStart = true
			pos++
			continue
		}
		atLineStart = false

		if ch == '`' {
			lineRemEnd := strings.IndexByte(input[pos:], '\n')
			var lineRem string
			if lineRemEnd == -1 {
				lineRem = input[pos:]
			} else {
				lineRem = input[pos : pos+lineRemEnd]
			}
			ticks := 0
			for ticks < len(lineRem) && lineRem[ticks] == '`' {
				ticks++
			}
			if cp := findMatchingBackticks(lineRem, ticks, ticks); cp != -1 {
				pos += cp + ticks
				continue
			}
			pos += ticks
			continue
		}

		if strings.HasPrefix(input[pos:], "@endmarkdown") {
			after := pos + len("@endmarkdown")
			if after >= len(input) || !isDirectiveIdentChar(input[after]) {
				return pos
			}
		}
		pos++
	}
	return -1
}

func hasMatchingMarkdownEndDirective(input string, start int) bool {
	endIdx := findMarkdownEndDirective(input, start)
	if endIdx == -1 {
		return false
	}
	nextOpenIdx := findDirectiveAt(input, start, "markdown")
	if nextOpenIdx != -1 && nextOpenIdx < endIdx {
		return false
	}
	return true
}

func (l *BladeLexer) readMarkdownUntilEndDirective() {
	start := l.cursor
	absIdx := findMarkdownEndDirective(l.input, start)
	if absIdx == -1 {
		if start < len(l.input) {
			l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[start:]})
		}
		l.cursor = len(l.input)
		return
	}
	if absIdx > start {
		l.tokens = append(l.tokens, BladeToken{Type: TokenText, Value: l.input[start:absIdx]})
	}
	l.cursor = absIdx
	if name, args, hasArgs, ok := l.readDirective(); ok {
		l.tokens = append(l.tokens, BladeToken{
			Type:    TokenDirective,
			Name:    name,
			Args:    args,
			HasArgs: hasArgs,
		})
	}
}

func (l *BladeLexer) readComponentClose() {
	l.cursor += 4 // "</x-" or "</x:"
	nameStart := l.cursor
	for l.cursor < len(l.input) && isComponentNameChar(l.input[l.cursor]) {
		l.cursor++
	}
	name := l.input[nameStart:l.cursor]
	for l.cursor < len(l.input) && l.input[l.cursor] != '>' {
		l.cursor++
	}
	if l.cursor < len(l.input) && l.input[l.cursor] == '>' {
		l.cursor++
	}
	l.tokens = append(l.tokens, BladeToken{
		Type: TokenComponentClose,
		Name: name,
	})
}

func isComponentNameChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '.' || ch == ':' || ch == '-'
}

// BladeNodeType identifies an AST node produced by BladeParser.
type BladeNodeType string

const (
	NodeRoot             BladeNodeType = "ROOT"
	NodeText             BladeNodeType = "TEXT"
	NodeInterpolation    BladeNodeType = "INTERPOLATION"
	NodeRawInterpolation BladeNodeType = "RAW_INTERPOLATION"
	NodeComponent        BladeNodeType = "COMPONENT"
	NodeDirective        BladeNodeType = "DIRECTIVE"
)

// BladeIfBranch represents one branch of an @if / @elseif / @else block.
type BladeIfBranch struct {
	Condition string // empty for @else
	IsElse    bool
	Children  []*BladeNode
}

// BladeSwitchCase represents one @case or @default branch in a @switch block.
type BladeSwitchCase struct {
	Value     string
	IsDefault bool
	Children  []*BladeNode
}

type bladeParsedAttr struct {
	key     string
	rawVal  string
	dynamic bool
	isBool  bool
}

type bladeForeachSpec struct {
	collExpr string
	keyVar   string
	valVar   string
}

func preParseComponentAttrs(attrs string) []bladeParsedAttr {
	s := strings.TrimSpace(attrs)
	if s == "" {
		return nil
	}
	var out []bladeParsedAttr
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
			out = append(out, bladeParsedAttr{
				key:    strings.TrimPrefix(rawKey, ":"),
				isBool: true,
			})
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
		isDynamic := len(rawKey) > 0 && rawKey[0] == ':'
		key := rawKey
		if isDynamic {
			key = rawKey[1:]
		}
		out = append(out, bladeParsedAttr{
			key:     key,
			rawVal:  rawVal,
			dynamic: isDynamic,
		})
	}
	return out
}

func preParseForeachSpec(rawArgs string) *bladeForeachSpec {
	args := strings.TrimSpace(rawArgs)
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
	return &bladeForeachSpec{
		collExpr: collExpr,
		keyVar:   keyVar,
		valVar:   valVar,
	}
}

// BladeNode is a node in the parsed Blade AST.
type BladeNode struct {
	Type          BladeNodeType
	Value         string
	Name          string
	Args          string
	HasArgs       bool
	Attrs         string
	Closer        string
	Children      []*BladeNode
	EmptyChildren []*BladeNode
	Branches      []BladeIfBranch
	Cases         []BladeSwitchCase
	parsedAttrs   []bladeParsedAttr
	foreachSpec   *bladeForeachSpec
	hasScriptOpen bool
}

var bladeBlockClosers = map[string][]string{
	"if":             {"endif"},
	"unless":         {"endunless"},
	"foreach":        {"endforeach"},
	"forelse":        {"empty", "endforelse"},
	"for":            {"endfor"},
	"while":          {"endwhile"},
	"isset":          {"endisset"},
	"empty":          {"endempty"},
	"error":          {"enderror"},
	"auth":           {"endauth"},
	"guest":          {"endguest"},
	"switch":         {"endswitch"},
	"section":        {"endsection", "show", "append", "overwrite"},
	"push":           {"endpush"},
	"prepend":        {"endprepend"},
	"once":           {"endonce"},
	"macro":          {"endmacro"},
	"component":      {"endcomponent"},
	"slot":           {"endslot"},
	"hasslot":        {"endhasslot"},
	"slotexists":     {"endslotexists"},
	"unlessslot":     {"endunlessslot"},
	"hasanyslot":     {"endhasanyslot"},
	"hasSection":     {"endhasSection", "endif"},
	"sectionMissing": {"endsectionMissing", "endif"},
	"island":         {"endisland"},
	"verbatim":       {"endverbatim"},
	"docscode":       {"enddocscode"},
	"markdown":       {"endmarkdown"},
	"php":            {"endphp"},
	"fragment":       {"endfragment"},
	"persist":        {"endpersist"},
	"presence":       {"endpresence"},
	"livePresence":   {"endpresence"},
	"crdt":           {"endcrdt"},
	"liveCrdt":       {"endcrdt"},
}

// BladeParser parses BladeTokens into a BladeNode AST.
type BladeParser struct {
	tokens []BladeToken
	cursor int
}

// NewBladeParser creates a BladeParser for tokens.
func NewBladeParser(tokens []BladeToken) *BladeParser {
	return &BladeParser{tokens: tokens}
}

// Parse constructs the root BladeNode AST.
func (p *BladeParser) Parse() *BladeNode {
	root := &BladeNode{Type: NodeRoot}
	for !p.eof() {
		root.Children = append(root.Children, p.walk())
	}
	return root
}

func (p *BladeParser) eof() bool {
	return p.cursor >= len(p.tokens)
}

func (p *BladeParser) walk() *BladeNode {
	t := p.tokens[p.cursor]
	switch t.Type {
	case TokenText:
		p.cursor++
		return &BladeNode{
			Type:          NodeText,
			Value:         t.Value,
			hasScriptOpen: len(t.Value) >= 7 && lastIndexScriptTagOpen(t.Value, len(t.Value)) != -1,
		}
	case TokenInterpolation:
		p.cursor++
		return &BladeNode{Type: NodeInterpolation, Value: t.Value}
	case TokenRawInterpolation:
		p.cursor++
		return &BladeNode{Type: NodeRawInterpolation, Value: t.Value}
	case TokenComponentOpen:
		return p.parseComponent()
	case TokenDirective:
		return p.parseDirective()
	default:
		p.cursor++
		return &BladeNode{Type: NodeText, Value: ""}
	}
}

func (p *BladeParser) parseComponent() *BladeNode {
	open := p.tokens[p.cursor]
	p.cursor++
	node := &BladeNode{
		Type:        NodeComponent,
		Name:        open.Name,
		Attrs:       open.Attrs,
		parsedAttrs: preParseComponentAttrs(open.Attrs),
	}
	if open.SelfClosing {
		return node
	}
	for !p.eof() {
		t := p.tokens[p.cursor]
		if t.Type == TokenComponentClose && (t.Name == open.Name || (strings.HasPrefix(open.Name, "slot:") && t.Name == "slot")) {
			p.cursor++
			break
		}
		node.Children = append(node.Children, p.walk())
	}
	return node
}

func (p *BladeParser) parseDirective() *BladeNode {
	tok := p.tokens[p.cursor]
	name, args, hasArgs := tok.Name, tok.Args, tok.HasArgs
	p.cursor++

	// Inline @php(...)
	if name == "php" && hasArgs && strings.TrimSpace(args) != "" {
		return &BladeNode{Type: NodeDirective, Name: name, Args: args, HasArgs: true}
	}

	// Inline @section('title', 'Value') has 2 top-level CSV arguments and no @endsection
	if name == "section" {
		parts := splitTopLevelCSV(args)
		if len(parts) >= 2 {
			return &BladeNode{Type: NodeDirective, Name: name, Args: args, HasArgs: true}
		}
	}

	closers, isBlock := bladeBlockClosers[name]
	if !isBlock {
		return &BladeNode{Type: NodeDirective, Name: name, Args: args, HasArgs: hasArgs}
	}
	if (name == "presence" || name == "livePresence" || name == "crdt" || name == "liveCrdt") && !p.hasUpcomingCloser(name, closers) {
		return &BladeNode{Type: NodeDirective, Name: name, Args: args, HasArgs: hasArgs}
	}
	if name == "markdown" && hasArgs && strings.TrimSpace(args) != "" && !p.hasUpcomingCloser(name, closers) {
		return &BladeNode{Type: NodeDirective, Name: name, Args: args, HasArgs: true}
	}

	switch name {
	case "if":
		return p.parseIf(args)
	case "forelse":
		return p.parseForelse(args)
	case "switch":
		return p.parseSwitch(args)
	}

	node := &BladeNode{
		Type:    NodeDirective,
		Name:    name,
		Args:    args,
		HasArgs: hasArgs,
	}
	if name == "foreach" {
		node.foreachSpec = preParseForeachSpec(args)
	}
	inElse := false
	for !p.eof() {
		t := p.tokens[p.cursor]
		if t.Type == TokenDirective && t.Name == "else" && strings.TrimSpace(t.Args) == "" {
			inElse = true
			p.cursor++
			continue
		}
		if t.Type == TokenDirective && containsString(closers, t.Name) {
			node.Closer = t.Name
			p.cursor++
			break
		}
		child := p.walk()
		if inElse {
			node.EmptyChildren = append(node.EmptyChildren, child)
		} else {
			node.Children = append(node.Children, child)
		}
	}
	return node
}

func (p *BladeParser) parseIf(initialCond string) *BladeNode {
	node := &BladeNode{
		Type:    NodeDirective,
		Name:    "if",
		Args:    initialCond,
		HasArgs: true,
	}
	current := BladeIfBranch{Condition: initialCond}
	for !p.eof() {
		t := p.tokens[p.cursor]
		if t.Type == TokenDirective {
			if t.Name == "elseif" {
				node.Branches = append(node.Branches, current)
				current = BladeIfBranch{Condition: t.Args}
				p.cursor++
				continue
			}
			if t.Name == "else" {
				node.Branches = append(node.Branches, current)
				current = BladeIfBranch{IsElse: true}
				p.cursor++
				continue
			}
			if t.Name == "endif" {
				node.Closer = "endif"
				p.cursor++
				break
			}
		}
		current.Children = append(current.Children, p.walk())
	}
	node.Branches = append(node.Branches, current)
	return node
}

func (p *BladeParser) parseForelse(args string) *BladeNode {
	node := &BladeNode{
		Type:        NodeDirective,
		Name:        "forelse",
		Args:        args,
		HasArgs:     true,
		foreachSpec: preParseForeachSpec(args),
	}
	inEmpty := false
	for !p.eof() {
		t := p.tokens[p.cursor]
		if t.Type == TokenDirective && t.Name == "empty" && strings.TrimSpace(t.Args) == "" {
			inEmpty = true
			p.cursor++
			continue
		}
		if t.Type == TokenDirective && t.Name == "endforelse" {
			node.Closer = "endforelse"
			p.cursor++
			break
		}
		child := p.walk()
		if inEmpty {
			node.EmptyChildren = append(node.EmptyChildren, child)
		} else {
			node.Children = append(node.Children, child)
		}
	}
	return node
}

func (p *BladeParser) parseSwitch(args string) *BladeNode {
	node := &BladeNode{
		Type:    NodeDirective,
		Name:    "switch",
		Args:    args,
		HasArgs: true,
	}
	var current *BladeSwitchCase
	for !p.eof() {
		t := p.tokens[p.cursor]
		if t.Type == TokenDirective {
			if t.Name == "case" {
				if current != nil {
					node.Cases = append(node.Cases, *current)
				}
				current = &BladeSwitchCase{Value: t.Args}
				p.cursor++
				continue
			}
			if t.Name == "default" {
				if current != nil {
					node.Cases = append(node.Cases, *current)
				}
				current = &BladeSwitchCase{IsDefault: true}
				p.cursor++
				continue
			}
			if t.Name == "endswitch" {
				node.Closer = "endswitch"
				p.cursor++
				break
			}
		}
		child := p.walk()
		if current != nil {
			current.Children = append(current.Children, child)
		}
	}
	if current != nil {
		node.Cases = append(node.Cases, *current)
	}
	return node
}

func (p *BladeParser) hasUpcomingCloser(openName string, closers []string) bool {
	for i := p.cursor; i < len(p.tokens); i++ {
		t := p.tokens[i]
		if t.Type == TokenDirective {
			if containsString(closers, t.Name) {
				return true
			}
			if t.Name == openName {
				return false
			}
		}
	}
	return false
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
