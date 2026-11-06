package colors

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unsafe"
)

// ErrInvalidStyle is returned when a Style contains an invalid Color or unknown Attribute bit.
var ErrInvalidStyle = errors.New("colors: invalid style configuration")

// Attr is a bitmask of ECMA-48 Select Graphic Rendition (SGR) text attributes.
type Attr uint16

const (
	// AttrBold enables bold / increased intensity (SGR 1, reset by SGR 22).
	// Note: AttrBold is distinct from bright basic colors (SGR 90-97 / 100-107).
	AttrBold Attr = 1 << iota
	// AttrDim enables faint / decreased intensity (SGR 2, reset by SGR 22).
	AttrDim
	// AttrItalic enables italic style (SGR 3, reset by SGR 23).
	// Terminal note: legacy consoles without italic glyphs may ignore SGR 3 or
	// render it as oblique/reverse without corrupting character text.
	AttrItalic
	// AttrUnderline enables single underline (SGR 4, reset by SGR 24).
	AttrUnderline
	// AttrInverse enables reverse video / swapped foreground and background (SGR 7, reset by SGR 27).
	AttrInverse
	// AttrStrikethrough enables crossed-out text (SGR 9, reset by SGR 29).
	// Terminal note: older minimal VT100 emulators may ignore SGR 9 without corrupting text.
	AttrStrikethrough

	// AttrFaint is an alias for AttrDim (SGR 2).
	AttrFaint = AttrDim
	// AttrReverse is an alias for AttrInverse (SGR 7).
	AttrReverse = AttrInverse

	allKnownAttrs = AttrBold | AttrDim | AttrItalic | AttrUnderline | AttrInverse | AttrStrikethrough
)

// Style is an immutable, comparable, concurrency-safe value representing foreground
// color, background color, and SGR attribute overrides.
//
// Builder methods return a new Style without mutating the receiver.
type Style struct {
	fg         Color
	bg         Color
	setAttrs   Attr
	clearAttrs Attr
}

// NewStyle returns an empty Style with no color or attribute overrides.
func NewStyle() Style {
	return Style{}
}

// Foreground returns a copy of s with the foreground color set to c.
func (s Style) Foreground(c Color) Style {
	s.fg = c
	return s
}

// Fg is a shorthand alias for Foreground.
func (s Style) Fg(c Color) Style {
	return s.Foreground(c)
}

// Background returns a copy of s with the background color set to c.
func (s Style) Background(c Color) Style {
	s.bg = c
	return s
}

// Bg is a shorthand alias for Background.
func (s Style) Bg(c Color) Style {
	return s.Background(c)
}

// DefaultForeground returns a copy of s that explicitly restores the terminal's
// default foreground color (SGR 39), overriding any enclosing span's foreground.
func (s Style) DefaultForeground() Style {
	s.fg = DefaultColor()
	return s
}

// DefaultBackground returns a copy of s that explicitly restores the terminal's
// default background color (SGR 49), overriding any enclosing span's background.
func (s Style) DefaultBackground() Style {
	s.bg = DefaultColor()
	return s
}

// Bold returns a copy of s with AttrBold (SGR 1) enabled.
func (s Style) Bold() Style {
	return s.withAttr(AttrBold)
}

// NoBold returns a copy of s that explicitly clears AttrBold (via SGR 22).
func (s Style) NoBold() Style {
	return s.withoutAttr(AttrBold)
}

// Dim returns a copy of s with AttrDim (SGR 2) enabled.
func (s Style) Dim() Style {
	return s.withAttr(AttrDim)
}

// Faint is an alias for Dim (SGR 2).
func (s Style) Faint() Style {
	return s.withAttr(AttrDim)
}

// NoDim returns a copy of s that explicitly clears AttrDim (via SGR 22).
func (s Style) NoDim() Style {
	return s.withoutAttr(AttrDim)
}

// NormalIntensity returns a copy of s that explicitly clears both AttrBold and AttrDim (SGR 22).
func (s Style) NormalIntensity() Style {
	return s.withoutAttr(AttrBold | AttrDim)
}

// Italic returns a copy of s with AttrItalic (SGR 3) enabled.
func (s Style) Italic() Style {
	return s.withAttr(AttrItalic)
}

// NoItalic returns a copy of s that explicitly clears AttrItalic (SGR 23).
func (s Style) NoItalic() Style {
	return s.withoutAttr(AttrItalic)
}

// Underline returns a copy of s with AttrUnderline (SGR 4) enabled.
func (s Style) Underline() Style {
	return s.withAttr(AttrUnderline)
}

// NoUnderline returns a copy of s that explicitly clears AttrUnderline (SGR 24).
func (s Style) NoUnderline() Style {
	return s.withoutAttr(AttrUnderline)
}

// Inverse returns a copy of s with AttrInverse (SGR 7) enabled.
func (s Style) Inverse() Style {
	return s.withAttr(AttrInverse)
}

// Reverse is an alias for Inverse (SGR 7).
func (s Style) Reverse() Style {
	return s.withAttr(AttrInverse)
}

// NoInverse returns a copy of s that explicitly clears AttrInverse (SGR 27).
func (s Style) NoInverse() Style {
	return s.withoutAttr(AttrInverse)
}

// Strikethrough returns a copy of s with AttrStrikethrough (SGR 9) enabled.
func (s Style) Strikethrough() Style {
	return s.withAttr(AttrStrikethrough)
}

// NoStrikethrough returns a copy of s that explicitly clears AttrStrikethrough (SGR 29).
func (s Style) NoStrikethrough() Style {
	return s.withoutAttr(AttrStrikethrough)
}

func (s Style) withAttr(a Attr) Style {
	s.setAttrs |= a
	s.clearAttrs &^= a
	return s
}

func (s Style) withoutAttr(a Attr) Style {
	s.clearAttrs |= a
	s.setAttrs &^= a
	return s
}

// ForegroundColor returns the foreground Color configured on s.
func (s Style) ForegroundColor() Color {
	return s.fg
}

// BackgroundColor returns the background Color configured on s.
func (s Style) BackgroundColor() Color {
	return s.bg
}

// Attrs returns the enabled Attr bitmask on s.
func (s Style) Attrs() Attr {
	return s.setAttrs
}

// ClearedAttrs returns the explicitly cleared Attr bitmask on s.
func (s Style) ClearedAttrs() Attr {
	return s.clearAttrs
}

// IsZero reports whether s has no foreground, background, or attribute rules.
func (s Style) IsZero() bool {
	return s.fg.IsZero() && s.bg.IsZero() && s.setAttrs == 0 && s.clearAttrs == 0
}

// Validate checks that s's foreground color, background color, and attribute masks are valid.
func (s Style) Validate() error {
	if err := s.fg.Validate(); err != nil {
		return fmt.Errorf("%w: foreground: %v", ErrInvalidStyle, err)
	}
	if err := s.bg.Validate(); err != nil {
		return fmt.Errorf("%w: background: %v", ErrInvalidStyle, err)
	}
	if s.setAttrs&^allKnownAttrs != 0 || s.clearAttrs&^allKnownAttrs != 0 {
		return fmt.Errorf("%w: unknown attribute bitmask", ErrInvalidStyle)
	}
	return nil
}

// Merge returns a new Style combining s (as parent/base) with child overrides.
// Child color and attribute settings take precedence over s.
func (s Style) Merge(child Style) Style {
	out := s
	if !child.fg.IsZero() || child.fg.invalid {
		out.fg = child.fg
	}
	if !child.bg.IsZero() || child.bg.invalid {
		out.bg = child.bg
	}
	out.setAttrs = (out.setAttrs &^ child.clearAttrs) | child.setAttrs
	out.clearAttrs = (out.clearAttrs &^ child.setAttrs) | child.clearAttrs
	return out
}

// Inherit applies parent defaults underneath s where s has not specified an override.
func (s Style) Inherit(parent Style) Style {
	return parent.Merge(s)
}

// Span represents an immutable node in a composable styled text tree.
// A Span may hold sanitized literal text, an explicitly Trusted raw sequence,
// or child Spans wrapped in an enclosing Style.
type Span struct {
	style    Style
	text     string
	trusted  bool
	children []Span
}

// Text constructs an unstyled leaf Span containing untrusted text that will be
// sanitized before output.
func Text(s string) Span {
	return Span{text: s}
}

// Textf constructs an unstyled leaf Span from fmt.Sprintf whose result is
// sanitized as untrusted text before output.
func Textf(format string, a ...any) Span {
	return Span{text: fmt.Sprintf(format, a...)}
}

// TrustedSpan constructs an unstyled leaf Span containing a caller-verified
// Trusted terminal sequence that bypasses sanitization.
func TrustedSpan(t Trusted) Span {
	return Span{text: string(t), trusted: true}
}

// Span constructs a styled Span wrapping one or more items under s.
// Each item may be a nested Span, a Trusted sequence, or any value (which is
// converted to a string via fmt.Sprint and sanitized as untrusted text).
func (s Style) Span(items ...any) Span {
	if len(items) == 0 {
		return Span{style: s}
	}
	if len(items) == 1 {
		switch v := items[0].(type) {
		case string:
			return Span{style: s, text: v}
		case Trusted:
			return Span{style: s, text: string(v), trusted: true}
		case Span:
			return Span{style: s, children: []Span{v}}
		}
	}
	children := make([]Span, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case Span:
			children = append(children, v)
		case Trusted:
			children = append(children, Span{text: string(v), trusted: true})
		case string:
			children = append(children, Span{text: v})
		default:
			children = append(children, Span{text: fmt.Sprint(v)})
		}
	}
	return Span{style: s, children: children}
}

// Spanf constructs a styled Span using a format string and arguments.
// Any Span or Trusted argument preserves its nested style or trusted status;
// all other arguments and the format string itself are sanitized as untrusted text.
func (s Style) Spanf(format string, a ...any) Span {
	return formatToSpan(s, format, a...)
}

// String renders the Span under DefaultProfile().
func (sp Span) String() string {
	return renderSpansWithProfile(DefaultProfile(), sp)
}

// RenderWith renders the Span using the specified Profile.
func (sp Span) RenderWith(p Profile) string {
	return renderSpansWithProfile(p, sp)
}

// Render styles and concatenates literal string segments under DefaultProfile().
// Untrusted text is sanitized automatically, and literal '%' characters are never
// interpreted as format verbs.
func (s Style) Render(strs ...string) string {
	return s.RenderWith(DefaultProfile(), strs...)
}

// RenderWith styles and concatenates literal string segments under Profile p.
func (s Style) RenderWith(p Profile, strs ...string) string {
	if len(strs) == 0 {
		return ""
	}
	if len(strs) == 1 {
		return renderSingleString(p, s, strs[0], false)
	}
	return renderSingleString(p, s, strings.Join(strs, ""), false)
}

// RenderTrusted styles a caller-verified Trusted string under DefaultProfile()
// without stripping embedded terminal sequences. If the Trusted content contains
// an SGR reset ("\x1b[0m" or "\x1b[m"), s's active SGR state is re-asserted
// immediately afterward so surrounding text retains s's style.
func (s Style) RenderTrusted(t Trusted) string {
	return s.RenderTrustedWith(DefaultProfile(), t)
}

// RenderTrustedWith styles a caller-verified Trusted string under Profile p.
func (s Style) RenderTrustedWith(p Profile, t Trusted) string {
	return renderSingleString(p, s, string(t), true)
}

// Sprint renders items under s using DefaultProfile().
// Items may include plain strings/values (which are sanitized as untrusted text),
// nested Span values (whose styles compose and restore s upon completion), and
// Trusted values. Literal '%' signs in strings are preserved verbatim.
func (s Style) Sprint(a ...any) string {
	return s.SprintWith(DefaultProfile(), a...)
}

// SprintWith renders items under s using Profile p.
func (s Style) SprintWith(p Profile, a ...any) string {
	if len(a) == 0 {
		return ""
	}
	if len(a) == 1 {
		if str, ok := a[0].(string); ok {
			return renderSingleString(p, s, str, false)
		}
	}
	return renderSpansWithProfile(p, s.Span(a...))
}

// Sprintf formats according to a format specifier and styles the result under s
// using DefaultProfile(). Plain arguments are sanitized before formatting; nested
// Span and Trusted arguments preserve their styling and restore s afterward.
func (s Style) Sprintf(format string, a ...any) string {
	return s.SprintfWith(DefaultProfile(), format, a...)
}

// SprintfWith formats and styles under Profile p.
func (s Style) SprintfWith(p Profile, format string, a ...any) string {
	return renderSpansWithProfile(p, formatToSpan(s, format, a...))
}

// RenderSpans renders a sequence of adjacent or nested Spans under DefaultProfile().
func RenderSpans(spans ...Span) string {
	return RenderSpansWith(DefaultProfile(), spans...)
}

// RenderSpansWith renders a sequence of adjacent or nested Spans under Profile p.
func RenderSpansWith(p Profile, spans ...Span) string {
	return renderSpansWithProfile(p, spans...)
}

// resolvedStyle represents the flattened, profile-downgraded SGR state at a point in the tree.
type resolvedStyle struct {
	fg    Color
	bg    Color
	attrs Attr
}

func (r resolvedStyle) isEmpty() bool {
	return r.fg.Kind() == ColorNone && r.bg.Kind() == ColorNone && r.attrs == 0
}

func resolveChildStyle(parent resolvedStyle, st Style, p Profile) resolvedStyle {
	out := parent
	if p.ColorEnabled() {
		if !st.fg.IsZero() && st.fg.Validate() == nil {
			out.fg = st.fg.Downgrade(p.ColorDepth())
		}
		if !st.bg.IsZero() && st.bg.Validate() == nil {
			out.bg = st.bg.Downgrade(p.ColorDepth())
		}
	} else {
		out.fg = NoColor()
		out.bg = NoColor()
	}
	if p.AllowAttributes() {
		validClear := st.clearAttrs & allKnownAttrs
		validSet := st.setAttrs & allKnownAttrs
		out.attrs = (out.attrs &^ validClear) | validSet
	} else {
		out.attrs = 0
	}
	return out
}

// transitionSGR appends the minimal ECMA-48 SGR escape sequence needed to transition
// from 'from' to 'to'.
func transitionSGR(dst []byte, from, to resolvedStyle) []byte {
	if from == to {
		return dst
	}
	if to.isEmpty() {
		return append(dst, "\x1b[0m"...)
	}

	dst = append(dst, "\x1b["...)
	startLen := len(dst)

	removedAttrs := from.attrs &^ to.attrs
	addedAttrs := to.attrs &^ from.attrs

	// SGR 22 resets BOTH Bold (1) and Dim (2).
	// If either Bold or Dim is removed, we emit 22; if the other remains active
	// in 'to', we must re-assert it in addedAttrs.
	if removedAttrs&(AttrBold|AttrDim) != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 22, 10)
		if to.attrs&AttrBold != 0 {
			addedAttrs |= AttrBold
		}
		if to.attrs&AttrDim != 0 {
			addedAttrs |= AttrDim
		}
	}
	if removedAttrs&AttrItalic != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 23, 10)
	}
	if removedAttrs&AttrUnderline != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 24, 10)
	}
	if removedAttrs&AttrInverse != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 27, 10)
	}
	if removedAttrs&AttrStrikethrough != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 29, 10)
	}

	if addedAttrs&AttrBold != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 1, 10)
	}
	if addedAttrs&AttrDim != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 2, 10)
	}
	if addedAttrs&AttrItalic != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 3, 10)
	}
	if addedAttrs&AttrUnderline != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 4, 10)
	}
	if addedAttrs&AttrInverse != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 7, 10)
	}
	if addedAttrs&AttrStrikethrough != 0 {
		dst = appendSepIfNeeded(dst)
		dst = strconv.AppendInt(dst, 9, 10)
	}

	if from.fg != to.fg {
		if to.fg.Kind() == ColorNone {
			dst = appendSepIfNeeded(dst)
			dst = strconv.AppendInt(dst, 39, 10)
		} else {
			dst = to.fg.appendSGRParams(dst, false)
		}
	}
	if from.bg != to.bg {
		if to.bg.Kind() == ColorNone {
			dst = appendSepIfNeeded(dst)
			dst = strconv.AppendInt(dst, 49, 10)
		} else {
			dst = to.bg.appendSGRParams(dst, true)
		}
	}

	if len(dst) == startLen {
		// Nothing was appended; roll back "\x1b["
		return dst[:startLen-2]
	}
	return append(dst, 'm')
}

// renderSingleString is a fast-path renderer for a single leaf string under Style s and Profile p.
func renderSingleString(p Profile, s Style, raw string, trusted bool) string {
	text := raw
	if !trusted {
		text = Sanitize(raw)
	}
	if text == "" {
		return ""
	}
	if !p.StylingEnabled() {
		return text
	}
	target := resolveChildStyle(resolvedStyle{}, s, p)
	if target.isEmpty() {
		return text
	}
	var st sgrRenderState
	st.profile = p
	capHint := len(text) + 32
	if p.ResetPerLine() {
		if nl := strings.Count(text, "\n"); nl > 0 {
			capHint += nl * 24
		}
	}
	st.buf = make([]byte, 0, capHint)
	st.writeSegment(target, text, trusted)
	st.finish()
	if len(st.buf) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(st.buf), len(st.buf))
}

func renderSpansWithProfile(p Profile, spans ...Span) string {
	if len(spans) == 0 {
		return ""
	}
	var st sgrRenderState
	st.profile = p
	st.buf = make([]byte, 0, 64)
	root := resolvedStyle{}
	for _, sp := range spans {
		st.renderSpan(root, sp)
	}
	st.finish()
	if len(st.buf) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(st.buf), len(st.buf))
}

type sgrRenderState struct {
	profile      Profile
	buf          []byte
	activeOnLine resolvedStyle
}

func (st *sgrRenderState) renderSpan(parent resolvedStyle, sp Span) {
	curr := resolveChildStyle(parent, sp.style, st.profile)
	if len(sp.children) == 0 {
		if sp.text == "" {
			return
		}
		text := sp.text
		if !sp.trusted {
			text = Sanitize(text)
			if text == "" {
				return
			}
		}
		st.writeSegment(curr, text, sp.trusted)
		return
	}
	for _, child := range sp.children {
		st.renderSpan(curr, child)
	}
}

func (st *sgrRenderState) writeSegment(target resolvedStyle, text string, trusted bool) {
	if !st.profile.StylingEnabled() {
		st.buf = append(st.buf, text...)
		return
	}
	if !st.profile.ResetPerLine() {
		if st.activeOnLine != target {
			st.buf = transitionSGR(st.buf, st.activeOnLine, target)
			st.activeOnLine = target
		}
		st.appendSegmentBytes(target, text, trusted)
		return
	}

	// Per-line reset mode: close active SGR before each '\n' or '\r\n' so background
	// and foreground attributes never bleed across line breaks, and lazily re-open
	// on the next non-empty line.
	i := 0
	for i < len(text) {
		nlIdx := strings.IndexByte(text[i:], '\n')
		if nlIdx < 0 {
			chunk := text[i:]
			if len(chunk) > 0 {
				if st.activeOnLine != target {
					st.buf = transitionSGR(st.buf, st.activeOnLine, target)
					st.activeOnLine = target
				}
				st.appendSegmentBytes(target, chunk, trusted)
			}
			break
		}
		lineEnd := i + nlIdx
		hasCR := lineEnd > i && text[lineEnd-1] == '\r'
		contentEnd := lineEnd
		if hasCR {
			contentEnd--
		}
		chunk := text[i:contentEnd]
		if len(chunk) > 0 {
			if st.activeOnLine != target {
				st.buf = transitionSGR(st.buf, st.activeOnLine, target)
				st.activeOnLine = target
			}
			st.appendSegmentBytes(target, chunk, trusted)
		}
		if !st.activeOnLine.isEmpty() {
			st.buf = transitionSGR(st.buf, st.activeOnLine, resolvedStyle{})
			st.activeOnLine = resolvedStyle{}
		}
		if hasCR {
			st.buf = append(st.buf, "\r\n"...)
		} else {
			st.buf = append(st.buf, '\n')
		}
		i = lineEnd + 1
	}
}

func (st *sgrRenderState) appendSegmentBytes(target resolvedStyle, chunk string, trusted bool) {
	if !trusted || target.isEmpty() || !strings.Contains(chunk, "\x1b[") {
		st.buf = append(st.buf, chunk...)
		return
	}
	// If a Trusted chunk contains an explicit SGR reset ("\x1b[0m" or "\x1b[m"),
	// re-establish the enclosing target style immediately after that reset so
	// subsequent characters in the enclosing span do not lose their styling.
	i := 0
	for i < len(chunk) {
		idx := strings.Index(chunk[i:], "\x1b[")
		if idx < 0 {
			st.buf = append(st.buf, chunk[i:]...)
			break
		}
		escStart := i + idx
		st.buf = append(st.buf, chunk[i:escStart]...)
		j := escStart + 2
		for j < len(chunk) && ((chunk[j] >= '0' && chunk[j] <= '9') || chunk[j] == ';') {
			j++
		}
		if j < len(chunk) && chunk[j] == 'm' {
			params := chunk[escStart+2 : j]
			st.buf = append(st.buf, chunk[escStart:j+1]...)
			if params == "" || params == "0" || strings.HasSuffix(params, ";0") || strings.HasPrefix(params, "0;") {
				st.activeOnLine = resolvedStyle{}
				if j+1 < len(chunk) {
					st.buf = transitionSGR(st.buf, resolvedStyle{}, target)
					st.activeOnLine = target
				}
			}
			i = j + 1
			continue
		}
		st.buf = append(st.buf, "\x1b["...)
		i = escStart + 2
	}
}

func (st *sgrRenderState) finish() {
	if !st.activeOnLine.isEmpty() {
		st.buf = transitionSGR(st.buf, st.activeOnLine, resolvedStyle{})
		st.activeOnLine = resolvedStyle{}
	}
}

// formatToSpan implements Sprintf / Spanf while preserving nested Span and Trusted
// arguments and sanitizing all untrusted arguments and format text.
func formatToSpan(s Style, format string, a ...any) Span {
	if len(a) == 0 {
		return Span{style: s, text: Sanitize(format)}
	}
	hasSpecial := false
	for _, arg := range a {
		switch arg.(type) {
		case Span, Trusted:
			hasSpecial = true
		}
	}
	cleanFormat := Sanitize(format)
	if !hasSpecial {
		return Span{style: s, text: Sanitize(fmt.Sprintf(cleanFormat, a...))}
	}

	// Replace Span/Trusted args with unique sentinel tokens during fmt.Sprintf,
	// sanitize all untrusted segments, and splice the Span/Trusted nodes back in.
	type replacement struct {
		token string
		span  Span
	}
	repls := make([]replacement, 0, len(a))
	fmtArgs := make([]any, len(a))
	for idx, arg := range a {
		switch v := arg.(type) {
		case Span:
			tok := fmt.Sprintf("\x00__RAWGO_SPAN_%d__\x00", idx)
			repls = append(repls, replacement{token: tok, span: v})
			fmtArgs[idx] = tok
		case Trusted:
			tok := fmt.Sprintf("\x00__RAWGO_SPAN_%d__\x00", idx)
			repls = append(repls, replacement{token: tok, span: TrustedSpan(v)})
			fmtArgs[idx] = tok
		case string:
			fmtArgs[idx] = Sanitize(v)
		default:
			fmtArgs[idx] = Sanitize(fmt.Sprint(arg))
		}
	}

	formatted := fmt.Sprintf(cleanFormat, fmtArgs...)
	children := []Span{{text: formatted}}
	for _, rep := range repls {
		var next []Span
		for _, ch := range children {
			if ch.trusted || len(ch.children) > 0 || !strings.Contains(ch.text, rep.token) {
				next = append(next, ch)
				continue
			}
			parts := strings.Split(ch.text, rep.token)
			for pi, part := range parts {
				if part != "" {
					next = append(next, Span{text: Sanitize(part)})
				}
				if pi < len(parts)-1 {
					next = append(next, rep.span)
				}
			}
		}
		children = next
	}
	return Span{style: s, children: children}
}
