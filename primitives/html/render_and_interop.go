package html

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// DefaultMaxDepth is the default maximum element/component nesting depth.
	DefaultMaxDepth = 128
	// DefaultMaxOutputBytes is the default maximum rendered HTML size (16 MiB).
	DefaultMaxOutputBytes int64 = 16 << 20
	// DefaultMaxAttributesPerElement is the default maximum attributes on a single element.
	DefaultMaxAttributesPerElement = 128
	// DefaultMaxChildrenPerElement is the default maximum direct child nodes on a single element.
	DefaultMaxChildrenPerElement = 65536

	maxPooledBufferCap = 64 * 1024
)

var renderBufferPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 4096))
	},
}

func acquireBuffer() *bytes.Buffer {
	buf := renderBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func releaseBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledBufferCap {
		return
	}
	buf.Reset()
	renderBufferPool.Put(buf)
}

// RenderOptions configures validation, security, formatting, and resource bounds during rendering.
type RenderOptions struct {
	// MaxDepth bounds maximum element and component nesting depth (0 = DefaultMaxDepth 128, <0 = unlimited).
	MaxDepth int
	// MaxOutputBytes bounds total bytes emitted during a single render (0 = DefaultMaxOutputBytes 16 MiB, <0 = unlimited).
	MaxOutputBytes int64
	// MaxAttributesPerElement bounds attributes per element (0 = DefaultMaxAttributesPerElement 128).
	MaxAttributesPerElement int
	// MaxChildrenPerElement bounds direct children per element (0 = DefaultMaxChildrenPerElement 65536).
	MaxChildrenPerElement int
	// AllowedURLSchemes overrides DefaultAllowedURLSchemes when non-empty.
	AllowedURLSchemes []string
	// AllowInlineEventHandlers permits on* attributes only when explicitly true (default false).
	AllowInlineEventHandlers bool
	// AllowForeignObjectInSVG permits <foreignObject> inside <svg> only when explicitly true (default false).
	AllowForeignObjectInSVG bool
	// RejectInvalidUTF8 returns ErrInvalidUTF8 on invalid UTF-8 sequences instead of replacing with U+FFFD (default false).
	RejectInvalidUTF8 bool
	// SortAttributes sorts deduplicated attributes alphabetically instead of preserving first-seen declaration order (default false).
	SortAttributes bool
	// FragmentContext specifies the expected parent container for top-level fragment elements.
	FragmentContext FragmentContext
	// StrictFragmentContext rejects context-bound elements (such as <tr>, <td>, <th>, <thead>, <tbody>, <tfoot>, <col>, <option>, <optgroup>)
	// at the root of a ContextBody or ContextAny render unless FragmentContext matches their required parent container.
	StrictFragmentContext bool
}

// DefaultRenderOptions returns production-safe defaults for HTML rendering.
func DefaultRenderOptions() RenderOptions {
	return RenderOptions{
		MaxDepth:                DefaultMaxDepth,
		MaxOutputBytes:          DefaultMaxOutputBytes,
		MaxAttributesPerElement: DefaultMaxAttributesPerElement,
		MaxChildrenPerElement:   DefaultMaxChildrenPerElement,
		AllowedURLSchemes:       DefaultAllowedURLSchemes,
	}
}

func normalizeRenderOptions(opts RenderOptions) RenderOptions {
	if opts.MaxDepth == 0 {
		opts.MaxDepth = DefaultMaxDepth
	}
	if opts.MaxOutputBytes == 0 {
		opts.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if opts.MaxAttributesPerElement == 0 {
		opts.MaxAttributesPerElement = DefaultMaxAttributesPerElement
	}
	if opts.MaxChildrenPerElement == 0 {
		opts.MaxChildrenPerElement = DefaultMaxChildrenPerElement
	}
	if len(opts.AllowedURLSchemes) == 0 {
		opts.AllowedURLSchemes = DefaultAllowedURLSchemes
	}
	return opts
}

type checkedWriter struct {
	w        io.Writer
	sw       io.StringWriter
	written  int64
	maxBytes int64
	path     string
	lastTag  string
}

func (cw *checkedWriter) checkLimit(add int) error {
	if cw.maxBytes > 0 && cw.written+int64(add) > cw.maxBytes {
		return newRenderError(CodeMaxOutputExceeded, ErrMaxOutputExceeded, cw.path, cw.lastTag, "",
			fmt.Sprintf("rendered output exceeds limit of %d bytes", cw.maxBytes))
	}
	return nil
}

func (cw *checkedWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := cw.checkLimit(len(p)); err != nil {
		return 0, err
	}
	n, err := cw.w.Write(p)
	cw.written += int64(n)
	if err != nil {
		return n, newRenderError(CodeWriteFailed, err, cw.path, cw.lastTag, "", err.Error())
	}
	if n != len(p) {
		return n, newRenderError(CodeWriteFailed, io.ErrShortWrite, cw.path, cw.lastTag, "", io.ErrShortWrite.Error())
	}
	return n, nil
}

func (cw *checkedWriter) WriteString(s string) (int, error) {
	if len(s) == 0 {
		return 0, nil
	}
	if err := cw.checkLimit(len(s)); err != nil {
		return 0, err
	}
	var (
		n   int
		err error
	)
	if cw.sw != nil {
		n, err = cw.sw.WriteString(s)
	} else {
		n, err = io.WriteString(cw.w, s)
	}
	cw.written += int64(n)
	if err != nil {
		return n, newRenderError(CodeWriteFailed, err, cw.path, cw.lastTag, "", err.Error())
	}
	if n != len(s) {
		return n, newRenderError(CodeWriteFailed, io.ErrShortWrite, cw.path, cw.lastTag, "", io.ErrShortWrite.Error())
	}
	return n, nil
}

func (cw *checkedWriter) writeByte(b byte) error {
	switch b {
	case '<':
		_, err := cw.WriteString("<")
		return err
	case '>':
		_, err := cw.WriteString(">")
		return err
	case ' ':
		_, err := cw.WriteString(" ")
		return err
	case '"':
		_, err := cw.WriteString(`"`)
		return err
	default:
		_, err := cw.WriteString(string(b))
		return err
	}
}

// Required parent context for context-dependent HTML5 elements.
var requiredElementParentContext = map[string]FragmentContext{
	"caption":  ContextTable,
	"colgroup": ContextTable,
	"thead":    ContextTable,
	"tbody":    ContextTable,
	"tfoot":    ContextTable,
	"tr":       ContextTableSection, // also valid directly in ContextTable
	"td":       ContextTableRow,
	"th":       ContextTableRow,
	"col":      ContextColgroup,
	"optgroup": ContextSelect,
	"option":   ContextSelect, // also valid in ContextOptgroup
	"legend":   ContextFieldset,
}

func childContextForTag(tag string, currentNS ForeignNamespace) FragmentContext {
	if currentNS == NamespaceSVG {
		return ContextSVG
	}
	if currentNS == NamespaceMathML {
		return ContextMathML
	}
	switch tag {
	case "head":
		return ContextHead
	case "body":
		return ContextBody
	case "table":
		return ContextTable
	case "thead", "tbody", "tfoot":
		return ContextTableSection
	case "tr":
		return ContextTableRow
	case "colgroup":
		return ContextColgroup
	case "select", "datalist":
		return ContextSelect
	case "optgroup":
		return ContextOptgroup
	case "fieldset":
		return ContextFieldset
	default:
		return ContextBody
	}
}

func validateElementFragmentContext(tag string, parentCtx FragmentContext, strict bool) error {
	reqCtx, hasReq := requiredElementParentContext[tag]
	if !hasReq {
		switch parentCtx {
		case ContextTable:
			return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
				fmt.Sprintf("<%s> cannot be inserted directly inside <table>", tag))
		case ContextTableSection:
			return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
				fmt.Sprintf("<%s> cannot be inserted directly inside <thead>/<tbody>/<tfoot> (expected <tr>)", tag))
		case ContextTableRow:
			return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
				fmt.Sprintf("<%s> cannot be inserted directly inside <tr> (expected <td> or <th>)", tag))
		case ContextColgroup:
			return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
				fmt.Sprintf("<%s> cannot be inserted directly inside <colgroup> (expected <col>)", tag))
		case ContextSelect, ContextOptgroup:
			if tag != "hr" {
				return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
					fmt.Sprintf("<%s> cannot be inserted inside <select> or <optgroup>", tag))
			}
		}
		return nil
	}

	if parentCtx == ContextAny && !strict {
		return nil
	}

	switch tag {
	case "tr":
		if parentCtx == ContextTable || parentCtx == ContextTableSection {
			return nil
		}
	case "option":
		if parentCtx == ContextSelect || parentCtx == ContextOptgroup {
			return nil
		}
	default:
		if parentCtx == reqCtx {
			return nil
		}
	}

	return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, "<"+tag+">", tag, "",
		fmt.Sprintf("<%s> requires parent context %q, got %q", tag, reqCtx, parentCtx))
}

// Render streams item to w using DefaultRenderOptions().
func Render(ctx context.Context, w io.Writer, item Item) error {
	_, err := RenderWithOptions(ctx, w, item, DefaultRenderOptions())
	return err
}

// RenderWithOptions streams item to w using opts and returns the number of bytes written and any error.
// Note: When rendering directly to an unbuffered io.Writer, bytes may already have been written prior
// to a mid-tree validation or writer error; inspect the returned byte count or use RenderBytes / WriteHTTP
// when atomic all-or-nothing buffered output is required.
func RenderWithOptions(ctx context.Context, w io.Writer, item Item, opts RenderOptions) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if w == nil {
		return 0, newRenderError(CodeWriteFailed, io.ErrShortWrite, "", "", "", "io.Writer cannot be nil")
	}
	if item == nil {
		return 0, nil
	}

	opts = normalizeRenderOptions(opts)
	root := itemToNode(item)
	sw, _ := w.(io.StringWriter)
	cw := &checkedWriter{
		w:        w,
		sw:       sw,
		maxBytes: opts.MaxOutputBytes,
	}
	err := renderNode(ctx, cw, root, opts, 0, "", NamespaceHTML, opts.FragmentContext)
	return cw.written, err
}

// RenderBytes renders item into a byte slice using pooled buffers.
// If any validation or rendering error occurs, nil is returned.
func RenderBytes(ctx context.Context, item Item, opts ...RenderOptions) ([]byte, error) {
	ro := DefaultRenderOptions()
	if len(opts) > 0 {
		ro = opts[0]
	}
	buf := acquireBuffer()
	defer releaseBuffer(buf)

	if _, err := RenderWithOptions(ctx, buf, item, ro); err != nil {
		return nil, err
	}
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, nil
}

// RenderString renders item into a string.
func RenderString(ctx context.Context, item Item, opts ...RenderOptions) (string, error) {
	ro := DefaultRenderOptions()
	if len(opts) > 0 {
		ro = opts[0]
	}
	buf := acquireBuffer()
	defer releaseBuffer(buf)

	if _, err := RenderWithOptions(ctx, buf, item, ro); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// MustRenderString renders item into a string and panics on error. Intended for static initialization and tests.
func MustRenderString(item Item) string {
	s, err := RenderString(context.Background(), item)
	if err != nil {
		panic(err)
	}
	return s
}

// ToTemplateHTML renders item and returns a standard-library template.HTML value for safe embedding in html/template.
func ToTemplateHTML(ctx context.Context, item Item, opts ...RenderOptions) (template.HTML, error) {
	s, err := RenderString(ctx, item, opts...)
	if err != nil {
		return "", err
	}
	return template.HTML(s), nil
}

func itemToNode(item Item) Node {
	if item == nil {
		return Empty()
	}
	switch v := item.(type) {
	case Node:
		return v
	case Component:
		return FromComponent(v)
	default:
		f := Fragment(item)
		return f
	}
}

func renderNode(
	ctx context.Context,
	cw *checkedWriter,
	n Node,
	opts RenderOptions,
	depth int,
	path string,
	parentNS ForeignNamespace,
	parentFragCtx FragmentContext,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.MaxDepth > 0 && depth > opts.MaxDepth {
		return newRenderError(CodeMaxDepthExceeded, ErrMaxDepthExceeded, path, n.tag, "",
			fmt.Sprintf("nesting depth %d exceeds maximum %d", depth, opts.MaxDepth))
	}
	if n.err != nil {
		return n.err
	}

	switch n.kind {
	case KindEmpty:
		return nil

	case KindDoctype:
		_, err := cw.WriteString("<!DOCTYPE html>")
		return err

	case KindText:
		cw.path = path
		return EscapeText(cw, n.text, opts.RejectInvalidUTF8)

	case KindComment:
		cw.path = path
		if err := ValidateComment(n.text); err != nil {
			return err
		}
		if _, err := cw.WriteString("<!--"); err != nil {
			return err
		}
		if opts.RejectInvalidUTF8 {
			if err := checkValidUTF8(n.text, path); err != nil {
				return err
			}
			if _, err := cw.WriteString(n.text); err != nil {
				return err
			}
		} else {
			if _, err := cw.WriteString(strings.ToValidUTF8(n.text, utf8Replacement)); err != nil {
				return err
			}
		}
		_, err := cw.WriteString("-->")
		return err

	case KindRawHTML:
		cw.path = path
		if opts.RejectInvalidUTF8 {
			if err := checkValidUTF8(n.text, path); err != nil {
				return err
			}
			_, err := cw.WriteString(n.text)
			return err
		}
		_, err := cw.WriteString(strings.ToValidUTF8(n.text, utf8Replacement))
		return err

	case KindFragment:
		if len(n.attrs) > 0 {
			return newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, path, "", n.attrs[0].name,
				"standalone Attribute cannot be rendered at root without an enclosing element")
		}
		if opts.MaxChildrenPerElement > 0 && len(n.children) > opts.MaxChildrenPerElement {
			return newRenderError(CodeMaxChildrenExceeded, ErrMaxChildrenExceeded, path, "", "",
				fmt.Sprintf("fragment child count %d exceeds maximum %d", len(n.children), opts.MaxChildrenPerElement))
		}
		for _, child := range n.children {
			if err := renderNode(ctx, cw, child, opts, depth+1, path, parentNS, parentFragCtx); err != nil {
				return err
			}
		}
		return nil

	case KindComponent:
		if n.component == nil {
			return nil
		}
		resolved, err := n.component.RenderNode(ctx)
		if err != nil {
			return err
		}
		compPath := path + "/@component"
		return renderNode(ctx, cw, resolved, opts, depth+1, compPath, parentNS, parentFragCtx)

	case KindElement, KindCustomElement:
		return renderElement(ctx, cw, n, opts, depth, path, parentNS, parentFragCtx)

	default:
		return nil
	}
}

type resolvedAttr struct {
	name    string
	value   string
	boolean bool
}

func renderElement(
	ctx context.Context,
	cw *checkedWriter,
	n Node,
	opts RenderOptions,
	depth int,
	parentPath string,
	parentNS ForeignNamespace,
	parentFragCtx FragmentContext,
) error {
	isCustom := n.kind == KindCustomElement
	ns := n.ns
	if ns == NamespaceHTML && parentNS != NamespaceHTML {
		ns = parentNS
	}

	var canonTag string
	var err error
	if ns == NamespaceSVG {
		lower := strings.ToLower(strings.TrimSpace(n.tag))
		if lower == "foreignobject" && opts.AllowForeignObjectInSVG {
			canonTag = "foreignObject"
		} else if mapped, ok := allowedSVGElements[lower]; ok {
			canonTag = mapped
		} else {
			return newRenderError(CodeForeignContentViolation, ErrForeignContentViolation, parentPath, n.tag, "",
				fmt.Sprintf("tag %q is not permitted in SVG foreign content", n.tag))
		}
	} else if ns == NamespaceMathML {
		lower := strings.ToLower(strings.TrimSpace(n.tag))
		if mapped, ok := allowedMathElements[lower]; ok {
			canonTag = mapped
		} else {
			return newRenderError(CodeForeignContentViolation, ErrForeignContentViolation, parentPath, n.tag, "",
				fmt.Sprintf("tag %q is not permitted in MathML foreign content", n.tag))
		}
	} else {
		canonTag, err = ValidateTagName(n.tag, isCustom)
		if err != nil {
			return err
		}
		if canonTag == "svg" {
			ns = NamespaceSVG
		} else if canonTag == "math" {
			ns = NamespaceMathML
		}
	}

	elemPath := canonTag
	cw.path = elemPath
	cw.lastTag = canonTag

	if ns == NamespaceHTML {
		if err := validateElementFragmentContext(canonTag, parentFragCtx, opts.StrictFragmentContext); err != nil {
			return err
		}
	}

	if opts.MaxAttributesPerElement > 0 && len(n.attrs) > opts.MaxAttributesPerElement {
		return newRenderError(CodeMaxAttributesExceeded, ErrMaxAttributesExceeded, elemPath, canonTag, "",
			fmt.Sprintf("attribute count %d exceeds maximum %d", len(n.attrs), opts.MaxAttributesPerElement))
	}
	if opts.MaxChildrenPerElement > 0 && len(n.children) > opts.MaxChildrenPerElement {
		return newRenderError(CodeMaxChildrenExceeded, ErrMaxChildrenExceeded, elemPath, canonTag, "",
			fmt.Sprintf("child count %d exceeds maximum %d", len(n.children), opts.MaxChildrenPerElement))
	}

	isVoid := ns == NamespaceHTML && voidElements[canonTag]
	if isVoid && len(n.children) > 0 {
		return newRenderError(CodeVoidElementChildren, ErrVoidElementChildren, elemPath, canonTag, "",
			fmt.Sprintf("void element <%s> cannot have child nodes", canonTag))
	}

	// Deduplicate and validate attributes using stack-allocated storage for the common case (<= 8 attrs)
	var attrStack [8]resolvedAttr
	attrs := attrStack[:0]
	var classStack [8]string
	classTokens := classStack[:0]
	classAttrIdx := -1

	for _, a := range n.attrs {
		if a.omitted {
			continue
		}
		if a.err != nil {
			return a.err
		}
		canonAttr, err := ValidateAttrName(a.name, opts.AllowInlineEventHandlers, ns == NamespaceSVG)
		if err != nil {
			return newRenderError(CodeInvalidAttrName, err, elemPath, canonTag, a.name, err.Error())
		}

		// Merge class tokens deterministically in first-seen order without allocating a map
		if canonAttr == "class" {
			val := a.value
			for len(val) > 0 {
				for len(val) > 0 && (val[0] == ' ' || val[0] == '\t' || val[0] == '\n' || val[0] == '\r') {
					val = val[1:]
				}
				if len(val) == 0 {
					break
				}
				end := 0
				for end < len(val) && val[end] != ' ' && val[end] != '\t' && val[end] != '\n' && val[end] != '\r' {
					end++
				}
				tok := val[:end]
				val = val[end:]
				dup := false
				for _, existing := range classTokens {
					if existing == tok {
						dup = true
						break
					}
				}
				if !dup {
					classTokens = append(classTokens, tok)
				}
			}
			if classAttrIdx < 0 && len(classTokens) > 0 {
				classAttrIdx = len(attrs)
				attrs = append(attrs, resolvedAttr{name: "class"})
			}
			continue
		}

		var val string
		if a.isSrcdoc {
			if canonTag != "iframe" {
				return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, elemPath, canonTag, "srcdoc",
					"srcdoc attribute is only valid on <iframe>")
			}
			if a.srcdoc != nil {
				renderedSrcdoc, err := RenderString(ctx, *a.srcdoc, opts)
				if err != nil {
					return err
				}
				val = renderedSrcdoc
			}
		} else if canonAttr == "srcdoc" {
			return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, elemPath, canonTag, "srcdoc",
				"raw string srcdoc attribute is blocked; use IframeSrcdoc(node)")
		} else if len(a.styleMap) > 0 {
			formattedStyle, err := FormatStyleMap(a.styleMap)
			if err != nil {
				return err
			}
			val = formattedStyle
		} else {
			val = a.value
		}

		if canonAttr == "style" && len(a.styleMap) == 0 {
			if err := ValidateStyleValue(val); err != nil {
				return err
			}
		}
		if urlAttributes[canonAttr] {
			if err := ValidateURLValue(canonAttr, val, opts.AllowedURLSchemes); err != nil {
				return err
			}
		}
		if canonAttr == "srcset" {
			if err := ValidateSrcsetValue(val, opts.AllowedURLSchemes); err != nil {
				return err
			}
		}
		if canonTag == "meta" && canonAttr == "http-equiv" {
			eqVal := strings.ToLower(strings.TrimSpace(val))
			if eqVal == "refresh" || eqVal == "set-cookie" || eqVal == "content-security-policy" {
				return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, elemPath, canonTag, "http-equiv",
					fmt.Sprintf("meta http-equiv=%q is disallowed in document markup", val))
			}
		}

		isBool := a.boolean || (ns == NamespaceHTML && booleanAttributes[canonAttr] && a.boolean)
		foundIdx := -1
		for idx := range attrs {
			if attrs[idx].name == canonAttr {
				foundIdx = idx
				break
			}
		}
		if foundIdx >= 0 {
			attrs[foundIdx] = resolvedAttr{name: canonAttr, value: val, boolean: isBool}
		} else {
			attrs = append(attrs, resolvedAttr{name: canonAttr, value: val, boolean: isBool})
		}
	}

	if classAttrIdx >= 0 {
		if len(classTokens) == 1 {
			attrs[classAttrIdx].value = classTokens[0]
		} else {
			attrs[classAttrIdx].value = strings.Join(classTokens, " ")
		}
	}

	if opts.SortAttributes && len(attrs) > 1 {
		for i := 1; i < len(attrs); i++ {
			cur := attrs[i]
			j := i - 1
			for j >= 0 && attrs[j].name > cur.name {
				attrs[j+1] = attrs[j]
				j--
			}
			attrs[j+1] = cur
		}
	}

	// Write opening tag
	if err := cw.writeByte('<'); err != nil {
		return err
	}
	if _, err := cw.WriteString(canonTag); err != nil {
		return err
	}
	for _, ra := range attrs {
		if err := cw.writeByte(' '); err != nil {
			return err
		}
		if _, err := cw.WriteString(ra.name); err != nil {
			return err
		}
		if !ra.boolean {
			if _, err := cw.WriteString(`="`); err != nil {
				return err
			}
			if err := EscapeAttr(cw, ra.value, opts.RejectInvalidUTF8); err != nil {
				return err
			}
			if err := cw.writeByte('"'); err != nil {
				return err
			}
		}
	}
	if err := cw.writeByte('>'); err != nil {
		return err
	}

	if isVoid {
		return nil
	}

	// Special handling for <script>, <style>, and RCDATA (<title>, <textarea>)
	if ns == NamespaceHTML && canonTag == "script" {
		for _, child := range n.children {
			switch child.kind {
			case KindEmpty:
				continue
			case KindTrustedScript:
				if err := ValidateTrustedScript(child.text); err != nil {
					return err
				}
				if opts.RejectInvalidUTF8 {
					if err := checkValidUTF8(child.text, elemPath); err != nil {
						return err
					}
					if _, err := cw.WriteString(child.text); err != nil {
						return err
					}
				} else {
					if _, err := cw.WriteString(strings.ToValidUTF8(child.text, utf8Replacement)); err != nil {
						return err
					}
				}
			case KindJSONScript:
				safeJSON, err := SafeJSONForScript(child.jsonVal)
				if err != nil {
					return newRenderError(CodeUntrustedScriptContent, err, elemPath, canonTag, "", err.Error())
				}
				if _, err := cw.WriteString(safeJSON); err != nil {
					return err
				}
			default:
				return newRenderError(CodeUntrustedScriptContent, ErrUntrustedScriptContent, elemPath, canonTag, "",
					"arbitrary child nodes are forbidden inside <script>; use JSONScript, TrustedScript, or ScriptExternal")
			}
		}
		_, err := cw.WriteString("</script>")
		return err
	}

	if ns == NamespaceHTML && canonTag == "style" {
		for _, child := range n.children {
			switch child.kind {
			case KindEmpty:
				continue
			case KindTrustedStyle:
				if err := ValidateTrustedStyle(child.text); err != nil {
					return err
				}
				if opts.RejectInvalidUTF8 {
					if err := checkValidUTF8(child.text, elemPath); err != nil {
						return err
					}
					if _, err := cw.WriteString(child.text); err != nil {
						return err
					}
				} else {
					if _, err := cw.WriteString(strings.ToValidUTF8(child.text, utf8Replacement)); err != nil {
						return err
					}
				}
			default:
				return newRenderError(CodeUntrustedStyleContent, ErrUntrustedStyleContent, elemPath, canonTag, "",
					"arbitrary child nodes are forbidden inside <style>; use TrustedStyle")
			}
		}
		_, err := cw.WriteString("</style>")
		return err
	}

	if ns == NamespaceHTML && rcdataElements[canonTag] {
		for _, child := range n.children {
			if child.kind == KindEmpty {
				continue
			}
			if child.kind != KindText {
				return newRenderError(CodeFragmentContextMismatch, ErrFragmentContextMismatch, elemPath, canonTag, "",
					fmt.Sprintf("RCDATA element <%s> may only contain Text nodes", canonTag))
			}
			if err := EscapeText(cw, child.text, opts.RejectInvalidUTF8); err != nil {
				return err
			}
		}
		if _, err := cw.WriteString("</"); err != nil {
			return err
		}
		if _, err := cw.WriteString(canonTag); err != nil {
			return err
		}
		return cw.writeByte('>')
	}

	childFragCtx := childContextForTag(canonTag, ns)
	for _, child := range n.children {
		if err := renderNode(ctx, cw, child, opts, depth+1, elemPath, ns, childFragCtx); err != nil {
			return err
		}
	}

	if _, err := cw.WriteString("</"); err != nil {
		return err
	}
	if _, err := cw.WriteString(canonTag); err != nil {
		return err
	}
	return cw.writeByte('>')
}

func checkValidUTF8(s, path string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return newRenderError(CodeInvalidUTF8, ErrInvalidUTF8, path, "", "", "string contains NUL byte")
	}
	if !utf8.ValidString(s) {
		return newRenderError(CodeInvalidUTF8, ErrInvalidUTF8, path, "", "", "string contains invalid UTF-8 byte sequence")
	}
	return nil
}

// ============================================================================
// net/http and html/template Interoperability
// ============================================================================

// WriteHTTP renders item into a pooled buffer BEFORE writing HTTP status headers to w.
// If rendering fails, no headers or bytes are written to w and the error is returned so
// the caller can emit a clean error page.
func WriteHTTP(ctx context.Context, w http.ResponseWriter, status int, item Item, opts ...RenderOptions) error {
	ro := DefaultRenderOptions()
	if len(opts) > 0 {
		ro = opts[0]
	}
	buf := acquireBuffer()
	defer releaseBuffer(buf)

	if _, err := RenderWithOptions(ctx, buf, item, ro); err != nil {
		return err
	}
	if status <= 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// StreamHTTP sets Content-Type and X-Content-Type-Options headers, commits status, and streams
// item directly to w. It returns the number of bytes written and any error encountered.
func StreamHTTP(ctx context.Context, w http.ResponseWriter, status int, item Item, opts ...RenderOptions) (int64, error) {
	ro := DefaultRenderOptions()
	if len(opts) > 0 {
		ro = opts[0]
	}
	if status <= 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	return RenderWithOptions(ctx, w, item, ro)
}

// ExecuteTemplate executes a trusted standard-library *html/template.Template (which applies
// its own contextual escaping to data) and wraps the resulting fragment as a Node that can
// be composed inside any rawgo-html element tree.
// Note: html/template assumes the template source itself is developer-authored and trusted;
// never compile untrusted user strings as template source.
func ExecuteTemplate(tmpl *template.Template, name string, data any) Node {
	return Node{
		kind: KindComponent,
		component: ComponentFunc(func(_ context.Context) (Node, error) {
			if tmpl == nil {
				return Empty(), newRenderError(CodeTemplateError, fmt.Errorf("html/template is nil"), "", "", "", "template cannot be nil")
			}
			buf := acquireBuffer()
			defer releaseBuffer(buf)

			var err error
			if strings.TrimSpace(name) == "" {
				err = tmpl.Execute(buf, data)
			} else {
				err = tmpl.ExecuteTemplate(buf, name, data)
			}
			if err != nil {
				return Empty(), newRenderError(CodeTemplateError, err, "", "", "", err.Error())
			}
			return RawHTML(TrustedHTML(buf.String())), nil
		}),
	}
}

// TemplateFuncs returns a standard html/template.FuncMap allowing rawgo-html Node and Component
// values to be rendered directly inside html/template or rawgo-view templates via `{{ renderHTML .MyNode }}`.
func TemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"renderHTML": func(item Item) (template.HTML, error) {
			return ToTemplateHTML(context.Background(), item)
		},
	}
}
