package html

import "strings"

// MetaTag defines a <meta> element in DocumentConfig.
type MetaTag struct {
	Name      string
	Property  string
	HTTPEquiv string
	Content   string
}

// LinkTag defines a <link> element in DocumentConfig.
type LinkTag struct {
	Rel         string
	Href        string
	Type        string
	Sizes       string
	As          string
	Integrity   string
	CrossOrigin string
	Nonce       string
	Media       string
}

// ScriptAsset defines an external <script src="..."> asset in DocumentConfig.
type ScriptAsset struct {
	Src         string
	Type        string
	Nonce       string
	Integrity   string
	CrossOrigin string
	Defer       bool
	Async       bool
}

// DocumentConfig provides ergonomic configuration for a complete HTML5 document.
type DocumentConfig struct {
	// Lang sets <html lang="..."> (defaults to "en" if empty).
	Lang string
	// Dir sets <html dir="..."> ("ltr", "rtl", "auto"; omitted if empty).
	Dir string
	// Charset sets <meta charset="..."> (defaults to "utf-8" if empty).
	Charset string
	// Viewport sets <meta name="viewport" content="..."> (defaults to "width=device-width, initial-scale=1" unless OmitDefaultViewport is true).
	Viewport            string
	OmitDefaultViewport bool
	// Title sets <title>...</title> (context-escaped in RCDATA mode).
	Title string
	// Description sets <meta name="description" content="..."> when non-empty.
	Description string
	// CanonicalURL sets <link rel="canonical" href="..."> when non-empty.
	CanonicalURL string
	// BaseHref sets <base href="..."> when non-empty.
	BaseHref string
	// CSPNonce is an optional Content-Security-Policy nonce applied to Stylesheets, Scripts, InlineCSS, and InlineJS when their own Nonce is empty.
	CSPNonce string
	// Meta appends additional <meta> elements to <head>.
	Meta []MetaTag
	// Links appends additional <link> elements to <head>.
	Links []LinkTag
	// Stylesheets appends <link rel="stylesheet" href="..."> elements to <head>.
	Stylesheets []string
	// InlineCSS appends a <style> element to <head> using TrustedStyle.
	InlineCSS string
	// JSONState, when non-nil, embeds a <script id="JSONStateID" type="application/json"> block in <head>.
	JSONState   any
	JSONStateID string
	// HeadScripts appends external <script> elements to <head>.
	HeadScripts []ScriptAsset
	// HeadExtra appends arbitrary metadata nodes to <head>.
	HeadExtra []Item
	// BodyAttrs appends attributes (e.g. Class, Data, ID) to <body>.
	BodyAttrs []Attribute
	// Body appends content items to <body>.
	Body []Item
	// BodyScripts appends external <script> elements at the end of <body>.
	BodyScripts []ScriptAsset
	// InlineJS appends a <script> element at the end of <body> using TrustedScript.
	InlineJS string
}

// Document constructs a complete HTML5 document (<!DOCTYPE html> + <html> + <head> + <body>) from cfg and optional body items.
func Document(cfg DocumentConfig, bodyItems ...Item) Node {
	lang := strings.TrimSpace(cfg.Lang)
	if lang == "" {
		lang = "en"
	}
	charset := strings.TrimSpace(cfg.Charset)
	if charset == "" {
		charset = "utf-8"
	}
	viewport := strings.TrimSpace(cfg.Viewport)
	if viewport == "" && !cfg.OmitDefaultViewport {
		viewport = "width=device-width, initial-scale=1"
	}

	var headItems []Item
	headItems = append(headItems, MetaCharset(charset))
	if viewport != "" {
		headItems = append(headItems, MetaName("viewport", viewport))
	}
	if cfg.Title != "" {
		headItems = append(headItems, Title(cfg.Title))
	}
	if strings.TrimSpace(cfg.BaseHref) != "" {
		headItems = append(headItems, Base(Href(cfg.BaseHref)))
	}
	if strings.TrimSpace(cfg.Description) != "" {
		headItems = append(headItems, MetaName("description", cfg.Description))
	}
	if strings.TrimSpace(cfg.CanonicalURL) != "" {
		headItems = append(headItems, Canonical(cfg.CanonicalURL))
	}
	for _, m := range cfg.Meta {
		var attrs []Item
		if m.Name != "" {
			attrs = append(attrs, Attr("name", m.Name))
		}
		if m.Property != "" {
			attrs = append(attrs, Attr("property", m.Property))
		}
		if m.HTTPEquiv != "" {
			attrs = append(attrs, Attr("http-equiv", m.HTTPEquiv))
		}
		attrs = append(attrs, Attr("content", m.Content))
		headItems = append(headItems, Meta(attrs...))
	}
	for _, cssHref := range cfg.Stylesheets {
		headItems = append(headItems, Stylesheet(cssHref, cfg.CSPNonce))
	}
	for _, l := range cfg.Links {
		var attrs []Item
		if l.Rel != "" {
			attrs = append(attrs, Rel(l.Rel))
		}
		if l.Href != "" {
			attrs = append(attrs, Href(l.Href))
		}
		if l.Type != "" {
			attrs = append(attrs, Type(l.Type))
		}
		if l.Sizes != "" {
			attrs = append(attrs, Attr("sizes", l.Sizes))
		}
		if l.As != "" {
			attrs = append(attrs, Attr("as", l.As))
		}
		if l.Integrity != "" {
			attrs = append(attrs, Integrity(l.Integrity))
		}
		if l.CrossOrigin != "" {
			attrs = append(attrs, CrossOrigin(l.CrossOrigin))
		}
		if l.Media != "" {
			attrs = append(attrs, Attr("media", l.Media))
		}
		nonce := l.Nonce
		if nonce == "" {
			nonce = cfg.CSPNonce
		}
		if nonce != "" {
			attrs = append(attrs, Nonce(nonce))
		}
		headItems = append(headItems, Link(attrs...))
	}
	if strings.TrimSpace(cfg.InlineCSS) != "" {
		headItems = append(headItems, TrustedStyle(cfg.InlineCSS, cfg.CSPNonce))
	}
	if cfg.JSONState != nil {
		stateID := cfg.JSONStateID
		if stateID == "" {
			stateID = "__RAWGO_STATE__"
		}
		headItems = append(headItems, JSONScript(stateID, cfg.JSONState))
	}
	for _, s := range cfg.HeadScripts {
		headItems = append(headItems, renderScriptAsset(s, cfg.CSPNonce))
	}
	headItems = append(headItems, cfg.HeadExtra...)

	var allBody []Item
	for _, a := range cfg.BodyAttrs {
		allBody = append(allBody, a)
	}
	allBody = append(allBody, cfg.Body...)
	allBody = append(allBody, bodyItems...)
	for _, s := range cfg.BodyScripts {
		allBody = append(allBody, renderScriptAsset(s, cfg.CSPNonce))
	}
	if strings.TrimSpace(cfg.InlineJS) != "" {
		allBody = append(allBody, TrustedScript(cfg.InlineJS, cfg.CSPNonce))
	}

	var htmlItems []Item
	htmlItems = append(htmlItems, Lang(lang))
	if strings.TrimSpace(cfg.Dir) != "" {
		htmlItems = append(htmlItems, Dir(cfg.Dir))
	}
	htmlItems = append(htmlItems, Head(headItems...), Body(allBody...))

	return Fragment(
		Doctype(),
		Html(htmlItems...),
	)
}

func renderScriptAsset(s ScriptAsset, defaultNonce string) Node {
	var items []Item
	items = append(items, Src(s.Src))
	if s.Type != "" {
		items = append(items, Type(s.Type))
	}
	nonce := s.Nonce
	if nonce == "" {
		nonce = defaultNonce
	}
	if nonce != "" {
		items = append(items, Nonce(nonce))
	}
	if s.Integrity != "" {
		items = append(items, Integrity(s.Integrity))
	}
	if s.CrossOrigin != "" {
		items = append(items, CrossOrigin(s.CrossOrigin))
	}
	if s.Defer {
		items = append(items, Defer(true))
	}
	if s.Async {
		items = append(items, Async(true))
	}
	return El("script", items...)
}

// ============================================================================
// Document & Metadata Elements
// ============================================================================

func Html(items ...Item) Node     { return El("html", items...) }
func Head(items ...Item) Node     { return El("head", items...) }
func Body(items ...Item) Node     { return El("body", items...) }
func Base(items ...Item) Node     { return El("base", items...) }
func Link(items ...Item) Node     { return El("link", items...) }
func Meta(items ...Item) Node     { return El("meta", items...) }
func Noscript(items ...Item) Node { return El("noscript", items...) }
func Template(items ...Item) Node { return El("template", items...) }
func Slot(items ...Item) Node     { return El("slot", items...) }

// Title constructs a <title> element with RCDATA context-escaped text.
func Title(titleText string, attrs ...Attribute) Node {
	items := make([]Item, 0, len(attrs)+1)
	for _, a := range attrs {
		items = append(items, a)
	}
	items = append(items, Text(titleText))
	return El("title", items...)
}

// MetaCharset constructs <meta charset="...">.
func MetaCharset(charset string) Node {
	return Meta(Attr("charset", charset))
}

// MetaName constructs <meta name="..." content="...">.
func MetaName(name, content string) Node {
	return Meta(Attr("name", name), Attr("content", content))
}

// MetaProperty constructs <meta property="..." content="..."> (e.g. OpenGraph tags).
func MetaProperty(property, content string) Node {
	return Meta(Attr("property", property), Attr("content", content))
}

// Stylesheet constructs <link rel="stylesheet" href="..."> with an optional CSP nonce.
func Stylesheet(href string, nonce ...string) Node {
	items := []Item{Rel("stylesheet"), Href(href)}
	if len(nonce) > 0 && strings.TrimSpace(nonce[0]) != "" {
		items = append(items, Nonce(nonce[0]))
	}
	return Link(items...)
}

// Canonical constructs <link rel="canonical" href="...">.
func Canonical(href string) Node {
	return Link(Rel("canonical"), Href(href))
}

// ScriptExternal constructs an external <script src="..."> element.
func ScriptExternal(src string, items ...Item) Node {
	all := make([]Item, 0, len(items)+1)
	all = append(all, Src(src))
	all = append(all, items...)
	return El("script", all...)
}

// ============================================================================
// Semantic Sectioning & Landmark Elements
// ============================================================================

func Header(items ...Item) Node  { return El("header", items...) }
func Nav(items ...Item) Node     { return El("nav", items...) }
func Main(items ...Item) Node    { return El("main", items...) }
func Aside(items ...Item) Node   { return El("aside", items...) }
func Footer(items ...Item) Node  { return El("footer", items...) }
func Section(items ...Item) Node { return El("section", items...) }
func Article(items ...Item) Node { return El("article", items...) }
func Address(items ...Item) Node { return El("address", items...) }
func Search(items ...Item) Node  { return El("search", items...) }
func Hgroup(items ...Item) Node  { return El("hgroup", items...) }

func H1(items ...Item) Node { return El("h1", items...) }
func H2(items ...Item) Node { return El("h2", items...) }
func H3(items ...Item) Node { return El("h3", items...) }
func H4(items ...Item) Node { return El("h4", items...) }
func H5(items ...Item) Node { return El("h5", items...) }
func H6(items ...Item) Node { return El("h6", items...) }

// ============================================================================
// Grouping & Text-Level Content Elements
// ============================================================================

func Div(items ...Item) Node        { return El("div", items...) }
func P(items ...Item) Node          { return El("p", items...) }
func Hr(items ...Item) Node         { return El("hr", items...) }
func Pre(items ...Item) Node        { return El("pre", items...) }
func Blockquote(items ...Item) Node { return El("blockquote", items...) }
func Ol(items ...Item) Node         { return El("ol", items...) }
func Ul(items ...Item) Node         { return El("ul", items...) }
func Menu(items ...Item) Node       { return El("menu", items...) }
func Li(items ...Item) Node         { return El("li", items...) }
func Dl(items ...Item) Node         { return El("dl", items...) }
func Dt(items ...Item) Node         { return El("dt", items...) }
func Dd(items ...Item) Node         { return El("dd", items...) }
func Figure(items ...Item) Node     { return El("figure", items...) }
func Figcaption(items ...Item) Node { return El("figcaption", items...) }

// ============================================================================
// Inline Text Semantics
// ============================================================================

func A(items ...Item) Node      { return El("a", items...) }
func Em(items ...Item) Node     { return El("em", items...) }
func Strong(items ...Item) Node { return El("strong", items...) }
func Small(items ...Item) Node  { return El("small", items...) }
func S(items ...Item) Node      { return El("s", items...) }
func Cite(items ...Item) Node   { return El("cite", items...) }
func Q(items ...Item) Node      { return El("q", items...) }
func Dfn(items ...Item) Node    { return El("dfn", items...) }
func Abbr(items ...Item) Node   { return El("abbr", items...) }
func DataEl(items ...Item) Node { return El("data", items...) }
func Time(items ...Item) Node   { return El("time", items...) }
func Code(items ...Item) Node   { return El("code", items...) }
func Var(items ...Item) Node    { return El("var", items...) }
func Samp(items ...Item) Node   { return El("samp", items...) }
func Kbd(items ...Item) Node    { return El("kbd", items...) }
func Sub(items ...Item) Node    { return El("sub", items...) }
func Sup(items ...Item) Node    { return El("sup", items...) }
func I(items ...Item) Node      { return El("i", items...) }
func B(items ...Item) Node      { return El("b", items...) }
func U(items ...Item) Node      { return El("u", items...) }
func Mark(items ...Item) Node   { return El("mark", items...) }
func Bdi(items ...Item) Node    { return El("bdi", items...) }
func Bdo(items ...Item) Node    { return El("bdo", items...) }
func Span(items ...Item) Node   { return El("span", items...) }
func Br(items ...Item) Node     { return El("br", items...) }
func Wbr(items ...Item) Node    { return El("wbr", items...) }

// ============================================================================
// Interactive & Embedded Media Elements
// ============================================================================

func Details(items ...Item) Node { return El("details", items...) }
func Summary(items ...Item) Node { return El("summary", items...) }
func Dialog(items ...Item) Node  { return El("dialog", items...) }
func Img(items ...Item) Node     { return El("img", items...) }
func Picture(items ...Item) Node { return El("picture", items...) }
func Source(items ...Item) Node  { return El("source", items...) }
func Audio(items ...Item) Node   { return El("audio", items...) }
func Video(items ...Item) Node   { return El("video", items...) }
func Track(items ...Item) Node   { return El("track", items...) }
func Canvas(items ...Item) Node  { return El("canvas", items...) }

// IframeSrcdoc constructs an <iframe> whose `srcdoc` attribute is safely rendered from docNode
// and escaped as an HTML attribute value (raw string `srcdoc` attributes are blocked by default).
func IframeSrcdoc(docNode Node, attrs ...Attribute) Node {
	cp := docNode.Clone()
	n := El("iframe")
	n.attrs = append(n.attrs, Attribute{
		name:     "srcdoc",
		isSrcdoc: true,
		srcdoc:   &cp,
	})
	n.attrs = append(n.attrs, attrs...)
	return n
}

// ============================================================================
// Foreign Content Elements (SVG & MathML)
// ============================================================================

// SVGEl constructs an element in the SVG foreign-content namespace.
func SVGEl(tag string, items ...Item) Node {
	n := El(tag, items...)
	n.ns = NamespaceSVG
	return n
}

// SVG constructs an <svg> root element with xmlns="http://www.w3.org/2000/svg" by default.
func SVG(items ...Item) Node {
	all := make([]Item, 0, len(items)+1)
	all = append(all, Attr("xmlns", "http://www.w3.org/2000/svg"))
	all = append(all, items...)
	return SVGEl("svg", all...)
}

func SVGG(items ...Item) Node              { return SVGEl("g", items...) }
func SVGPath(items ...Item) Node           { return SVGEl("path", items...) }
func SVGCircle(items ...Item) Node         { return SVGEl("circle", items...) }
func SVGEllipse(items ...Item) Node        { return SVGEl("ellipse", items...) }
func SVGRect(items ...Item) Node           { return SVGEl("rect", items...) }
func SVGLine(items ...Item) Node           { return SVGEl("line", items...) }
func SVGPolyline(items ...Item) Node       { return SVGEl("polyline", items...) }
func SVGPolygon(items ...Item) Node        { return SVGEl("polygon", items...) }
func SVGText(items ...Item) Node           { return SVGEl("text", items...) }
func SVGDefs(items ...Item) Node           { return SVGEl("defs", items...) }
func SVGLinearGradient(items ...Item) Node { return SVGEl("linearGradient", items...) }
func SVGStop(items ...Item) Node           { return SVGEl("stop", items...) }
func SVGUse(items ...Item) Node            { return SVGEl("use", items...) }
func SVGTitle(items ...Item) Node          { return SVGEl("title", items...) }

// MathEl constructs an element in the MathML foreign-content namespace.
func MathEl(tag string, items ...Item) Node {
	n := El(tag, items...)
	n.ns = NamespaceMathML
	return n
}

// Math constructs a <math> root element with xmlns="http://www.w3.org/1998/Math/MathML" by default.
func Math(items ...Item) Node {
	all := make([]Item, 0, len(items)+1)
	all = append(all, Attr("xmlns", "http://www.w3.org/1998/Math/MathML"))
	all = append(all, items...)
	return MathEl("math", all...)
}
