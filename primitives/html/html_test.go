package html_test

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/html"
)

func TestDocumentAndElementCategories(t *testing.T) {
	ctx := context.Background()

	type pageState struct {
		User   string `json:"user"`
		Danger string `json:"danger"`
	}

	doc := html.Document(html.DocumentConfig{
		Lang:         "en",
		Dir:          "ltr",
		Title:        "Dashboard </title><script>alert(1)</script>",
		Description:  "Main operations portal",
		CanonicalURL: "https://app.example.com/dashboard",
		CSPNonce:     "nonce-abc123",
		Stylesheets:  []string{"/assets/app.css"},
		InlineCSS:    "body { margin: 0; font-family: sans-serif; }",
		JSONState: pageState{
			User:   "alice",
			Danger: "</script><!--<script>alert(1)</script>",
		},
		JSONStateID: "__APP_STATE__",
		BodyAttrs:   []html.Attribute{html.Class("theme-dark"), html.Data("env", "prod")},
		BodyScripts: []html.ScriptAsset{
			{Src: "/assets/app.js", Defer: true},
		},
		InlineJS: "console.log('booted');",
	},
		html.Header(
			html.Class("site-header"),
			html.H1(html.Text("Operations & Monitoring")),
		),
		html.Main(
			html.ID("main-content"),
			html.P(html.Text("Welcome, <Alice> & Team!")),
			html.Br(),
			html.Hr(),
			html.CustomElement("rawgo-status-badge", html.Data("state", "healthy"), html.Text("All Systems Nominal")),
			html.SVG(
				html.Attr("viewbox", "0 0 24 24"),
				html.SVGLinearGradient(html.ID("grad1"), html.SVGStop(html.Attr("offset", "0%"))),
				html.SVGPath(html.Attr("d", "M0 0h24v24H0z")),
			),
			html.Math(
				html.MathEl("mfrac",
					html.MathEl("mi", html.Text("x")),
					html.MathEl("mn", html.Text("2")),
				),
			),
		),
	)

	rendered, err := html.RenderString(ctx, doc)
	if err != nil {
		t.Fatalf("RenderString failed: %v", err)
	}

	// Verify doctype, lang, head, escaped RCDATA title, CSP nonces, and escaped JSON state
	mustContain := []string{
		`<!DOCTYPE html><html lang="en" dir="ltr"><head>`,
		`<meta charset="utf-8">`,
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
		`<title>Dashboard &lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt;</title>`,
		`<link rel="canonical" href="https://app.example.com/dashboard">`,
		`<link rel="stylesheet" href="/assets/app.css" nonce="nonce-abc123">`,
		`<style nonce="nonce-abc123">body { margin: 0; font-family: sans-serif; }</style>`,
		`<script id="__APP_STATE__" type="application/json">{"user":"alice","danger":"\u003c/script\u003e\u003c!--\u003cscript\u003ealert(1)\u003c/script\u003e"}</script>`,
		`<body class="theme-dark" data-env="prod">`,
		`<p>Welcome, &lt;Alice&gt; &amp; Team!</p><br><hr>`,
		`<rawgo-status-badge data-state="healthy">All Systems Nominal</rawgo-status-badge>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><linearGradient id="grad1"><stop offset="0%"></stop></linearGradient><path d="M0 0h24v24H0z"></path></svg>`,
		`<math xmlns="http://www.w3.org/1998/Math/MathML"><mfrac><mi>x</mi><mn>2</mn></mfrac></math>`,
		`<script src="/assets/app.js" nonce="nonce-abc123" defer></script>`,
		`<script nonce="nonce-abc123">console.log('booted');</script>`,
	}
	for _, sub := range mustContain {
		if !strings.Contains(rendered, sub) {
			t.Fatalf("rendered document missing %q\nFull output:\n%s", sub, rendered)
		}
	}

	// Void elements must reject child nodes
	badVoid := html.El("img", html.Src("/logo.png"), html.Span(html.Text("illegal child")))
	if _, err := html.RenderString(ctx, badVoid); !errors.Is(err, html.ErrVoidElementChildren) {
		t.Fatalf("expected ErrVoidElementChildren on void element with child, got %v", err)
	}

	// Custom element validation
	if _, err := html.RenderString(ctx, html.CustomElement("nohyphen")); !errors.Is(err, html.ErrInvalidTagName) {
		t.Fatalf("expected ErrInvalidTagName on custom element without hyphen, got %v", err)
	}
	if _, err := html.RenderString(ctx, html.CustomElement("font-face")); !errors.Is(err, html.ErrInvalidTagName) {
		t.Fatalf("expected ErrInvalidTagName on reserved custom element font-face, got %v", err)
	}
}

func TestAttributesClassesAndUTF8Policies(t *testing.T) {
	ctx := context.Background()

	// 1. Class merging, duplicate attribute last-write-wins, boolean attributes, empty vs omitted attributes
	node := html.Div(
		html.ID("first-id"),
		html.Class("btn btn-primary"),
		html.ClassIf(true, "btn", "btn-lg"),
		html.ClassIf(false, "btn-hidden"),
		html.ClassMap(map[string]bool{"active": true, "disabled": false, "focus": true}),
		html.Attr("data-mode", "initial"),
		html.Attr("data-mode", "override"),
		html.ID("final-id"),
		html.Attr("placeholder", ""),
		html.AttrIf(false, "title", "omitted"),
		html.Disabled(true),
		html.Required(false),
		html.Hidden(true),
		html.StyleAttr(map[string]string{
			"z-index": "10",
			"color":   "#112233",
		}),
	)

	got, err := html.RenderString(ctx, node)
	if err != nil {
		t.Fatalf("RenderString: %v", err)
	}
	want := `<div id="final-id" class="btn btn-primary btn-lg active focus" data-mode="override" placeholder="" disabled hidden style="color: #112233; z-index: 10;"></div>`
	if got != want {
		t.Fatalf("attribute serialization mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// 2. Sorted attributes option
	sortedGot, err := html.RenderString(ctx, node, html.RenderOptions{SortAttributes: true})
	if err != nil {
		t.Fatalf("RenderString SortAttributes: %v", err)
	}
	wantSorted := `<div class="btn btn-primary btn-lg active focus" data-mode="override" disabled hidden id="final-id" placeholder="" style="color: #112233; z-index: 10;"></div>`
	if sortedGot != wantSorted {
		t.Fatalf("sorted attribute mismatch:\ngot:  %s\nwant: %s", sortedGot, wantSorted)
	}

	// 3. Unicode preservation & invalid UTF-8 handling
	unicodeNode := html.P(
		html.Attr("title", "日本語・العربية・🚀"),
		html.Text("Hello 世界 🌍 — café"),
	)
	uOut, err := html.RenderString(ctx, unicodeNode)
	if err != nil {
		t.Fatalf("unicode RenderString: %v", err)
	}
	if uOut != `<p title="日本語・العربية・🚀">Hello 世界 🌍 — café</p>` {
		t.Fatalf("unexpected unicode output: %s", uOut)
	}

	invalidUTF8Node := html.P(html.Text("bad:\xff\xfe:nul:\x00:end"))
	replacedOut, err := html.RenderString(ctx, invalidUTF8Node)
	if err != nil {
		t.Fatalf("expected default invalid UTF-8 replacement, got err: %v", err)
	}
	if !strings.Contains(replacedOut, "\uFFFD") || strings.IndexByte(replacedOut, 0) >= 0 {
		t.Fatalf("expected U+FFFD replacement and no NUL byte, got %q", replacedOut)
	}

	if _, err := html.RenderString(ctx, invalidUTF8Node, html.RenderOptions{RejectInvalidUTF8: true}); !errors.Is(err, html.ErrInvalidUTF8) {
		t.Fatalf("expected ErrInvalidUTF8 when RejectInvalidUTF8=true, got %v", err)
	}
}

func TestAccessibleFormsTablesAndLandmarks(t *testing.T) {
	ctx := context.Background()

	errs := map[string][]string{
		"email": {"Enter a valid work email address."},
		"role":  {"Select an operational role."},
	}

	formNode := html.Form(
		html.Action("/users"),
		html.Method("POST"),
		html.Novalidate(true),
		html.CSRFInput("csrf-tok-123"),
		html.MethodInput("PATCH"),
		html.ErrorSummary("Please fix the following errors", errs, "email", "role"),
		html.Fieldset(
			html.Legend(html.Text("Account Details")),
			html.FormField(html.FieldConfig{
				Name:         "email",
				Label:        "Work Email",
				Type:         "email",
				Value:        "not-an-email",
				HelpText:     "We will send incident alerts to this address.",
				Errors:       errs["email"],
				Required:     true,
				Autocomplete: "email",
			}),
			html.SelectField(html.FieldConfig{
				Name:     "role",
				Label:    "Role",
				Value:    "",
				Errors:   errs["role"],
				Required: true,
			}, []html.SelectOption{
				{Value: "", Label: "Choose a role..."},
				{Value: "admin", Label: "Administrator"},
				{Value: "viewer", Label: "Read-Only Viewer"},
			}),
			html.TextareaField(html.FieldConfig{
				Name:  "bio",
				Label: "Notes",
				Value: "</textarea><script>alert(1)</script>",
			}, 4),
			html.CheckboxField(html.FieldConfig{
				Name:  "oncall",
				Label: "Enroll in primary on-call rotation",
			}, true),
		),
		html.Button(html.Type("submit"), html.Text("Save Changes")),
	)

	out, err := html.RenderString(ctx, formNode)
	if err != nil {
		t.Fatalf("Form RenderString failed: %v", err)
	}

	expectedFragments := []string{
		`<input type="hidden" name="_csrf" value="csrf-tok-123">`,
		`<input type="hidden" name="_method" value="PATCH">`,
		`<div class="error-summary" role="alert" aria-labelledby="error-summary-title" tabindex="-1">`,
		`<a href="#field-email">Enter a valid work email address.</a>`,
		`<label for="field-email" class="field-label">Work Email<span class="field-required" aria-hidden="true"> *</span></label>`,
		`id="field-email" name="email" type="email" value="not-an-email" autocomplete="email" required aria-required="true" aria-invalid="true" class="input-control input-invalid" aria-describedby="field-email-help field-email-error"`,
		`<div id="field-email-error" class="field-error" role="alert">Enter a valid work email address.</div>`,
		`<textarea id="field-bio" name="bio" class="input-control" rows="4">&lt;/textarea&gt;&lt;script&gt;alert(1)&lt;/script&gt;</textarea>`,
	}
	for _, frag := range expectedFragments {
		if !strings.Contains(out, frag) {
			t.Fatalf("accessible form missing %q\nFull output:\n%s", frag, out)
		}
	}

	// Data table & navigation components
	type rowItem struct {
		ID     string
		Status string
	}
	tableNode := html.RenderDataTable(html.DataTableConfig[rowItem]{
		ID:      "incidents-table",
		Caption: "Active Incidents",
		Columns: []html.TableColumn[rowItem]{
			{Header: "ID", Cell: func(r rowItem, _ int) html.Item { return html.Text(r.ID) }},
			{Header: "Status", Cell: func(r rowItem, _ int) html.Item { return html.Text(r.Status) }},
		},
		Rows: []rowItem{
			{ID: "INC-101", Status: "Investigating"},
		},
	})
	tableHTML, err := html.RenderString(ctx, tableNode)
	if err != nil {
		t.Fatalf("RenderDataTable failed: %v", err)
	}
	if !strings.Contains(tableHTML, `<caption>Active Incidents</caption>`) || !strings.Contains(tableHTML, `<th scope="col">ID</th>`) {
		t.Fatalf("unexpected table HTML: %s", tableHTML)
	}

	// Fragment context validation
	trFragment := html.Tr(html.Td(html.Text("cell-1")))
	if _, err := html.RenderString(ctx, trFragment, html.RenderOptions{
		FragmentContext:       html.ContextBody,
		StrictFragmentContext: true,
	}); !errors.Is(err, html.ErrFragmentContextMismatch) {
		t.Fatalf("expected ErrFragmentContextMismatch when rendering <tr> in ContextBody, got %v", err)
	}
	if _, err := html.RenderString(ctx, trFragment, html.RenderOptions{
		FragmentContext:       html.ContextTableSection,
		StrictFragmentContext: true,
	}); err != nil {
		t.Fatalf("expected <tr> to succeed in ContextTableSection, got %v", err)
	}
}

func TestSecurityTrustBoundariesAndSanitizer(t *testing.T) {
	ctx := context.Background()

	// 1. Tag injection attempts
	for _, badTag := range []string{"", "div><script>", "div onload=alert(1)", "123div", "script/evil"} {
		if _, err := html.RenderString(ctx, html.El(badTag)); !errors.Is(err, html.ErrInvalidTagName) {
			t.Fatalf("expected ErrInvalidTagName for %q, got %v", badTag, err)
		}
	}

	// 2. Attribute injection & inline event handler attempts
	for _, badAttr := range []string{"", "x\" onload=\"alert(1)", "1invalid", "a b"} {
		if _, err := html.RenderString(ctx, html.Div(html.Attr(badAttr, "v"))); !errors.Is(err, html.ErrInvalidAttrName) {
			t.Fatalf("expected ErrInvalidAttrName for %q, got %v", badAttr, err)
		}
	}
	for _, evAttr := range []string{"onclick", "ONERROR", "onLoad", "onmouseover", "onfocus"} {
		if _, err := html.RenderString(ctx, html.Div(html.Attr(evAttr, "alert(1)"))); !errors.Is(err, html.ErrInlineEventBlocked) {
			t.Fatalf("expected ErrInlineEventBlocked for %q, got %v", evAttr, err)
		}
	}

	// 3. Dangerous URL schemes and obfuscated schemes
	badURLs := []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"  \t\r\njavascript:alert(1)",
		"java\tscript:alert(1)",
		"java\x00script:alert(1)",
		"&#106;avascript:alert(1)",
		"&#x6a;avascript:alert(1)",
		"javascript&#58;alert(1)",
		"vbscript:msgbox(1)",
		"data:text/html,<script>alert(1)</script>",
		"//evil.example.com/payload.js",
	}
	for _, u := range badURLs {
		if _, err := html.RenderString(ctx, html.A(html.Href(u), html.Text("link"))); !errors.Is(err, html.ErrUnsafeURLScheme) {
			t.Fatalf("expected ErrUnsafeURLScheme for href=%q, got %v", u, err)
		}
	}

	// 4. srcset validation
	if _, err := html.RenderString(ctx, html.Img(html.Srcset("/img-1x.png 1x, /img-2x.png 2x"))); err != nil {
		t.Fatalf("valid srcset rejected: %v", err)
	}
	if _, err := html.RenderString(ctx, html.Img(html.Srcset("/img-1x.png 1x, javascript:alert(1) 2x"))); !errors.Is(err, html.ErrUnsafeURLScheme) {
		t.Fatalf("expected unsafe URL in srcset to fail with ErrUnsafeURLScheme, got %v", err)
	}

	// 5. CSS style attribute injection
	badStyles := []string{
		"width: expression(alert(1))",
		"background: url(javascript:alert(1))",
		"background: url(https://evil.example/track.png)",
		"@import 'https://evil.example/x.css'",
		"color: red; /* comment */",
		"color: red; <script>",
	}
	for _, st := range badStyles {
		if _, err := html.RenderString(ctx, html.Div(html.StyleRaw(st))); !errors.Is(err, html.ErrUnsafeStyleAttribute) {
			t.Fatalf("expected ErrUnsafeStyleAttribute for style=%q, got %v", st, err)
		}
	}

	// 6. Script & Style breakout protection
	if _, err := html.RenderString(ctx, html.El("script", html.Text("alert(1)"))); !errors.Is(err, html.ErrUntrustedScriptContent) {
		t.Fatalf("expected ErrUntrustedScriptContent on raw Text inside <script>, got %v", err)
	}
	if _, err := html.RenderString(ctx, html.TrustedScript("var x = '</script><script>evil()';", "")); !errors.Is(err, html.ErrScriptBreakout) {
		t.Fatalf("expected ErrScriptBreakout on </script> inside TrustedScript, got %v", err)
	}
	if _, err := html.RenderString(ctx, html.TrustedStyle("body { color: red; }</style><script>evil()", "")); !errors.Is(err, html.ErrStyleBreakout) {
		t.Fatalf("expected ErrStyleBreakout on </style> inside TrustedStyle, got %v", err)
	}
	for _, obfCSS := range []string{
		"@\\69mport 'https://evil.example/a.css';",
		"@/*mid*/import 'https://evil.example/a.css';",
		"body { width: exp\\72 ession(alert(1)); }",
		"body { background: url(java\\73 cript:alert(1)); }",
		"body { background: url(java\\000073cript:alert(1)); }",
		"body { background: url(java\\script:alert(1)); }",
	} {
		if _, err := html.RenderString(ctx, html.TrustedStyle(obfCSS, "")); !errors.Is(err, html.ErrStyleBreakout) {
			t.Fatalf("expected ErrStyleBreakout on obfuscated CSS %q, got %v", obfCSS, err)
		}
	}

	// 7. Comment breakout protection
	if _, err := html.RenderString(ctx, html.Comment("safe comment")); err != nil {
		t.Fatalf("valid comment failed: %v", err)
	}
	for _, badComment := range []string{"--> <script>", "--!>", ">breakout", "->breakout", "a--b"} {
		if _, err := html.RenderString(ctx, html.Comment(badComment)); !errors.Is(err, html.ErrInvalidComment) {
			t.Fatalf("expected ErrInvalidComment for %q, got %v", badComment, err)
		}
	}

	// 8. Iframe srcdoc protection
	if _, err := html.RenderString(ctx, html.El("iframe", html.Attr("srcdoc", "<script>alert(1)</script>"))); !errors.Is(err, html.ErrUnsafeAttribute) {
		t.Fatalf("expected ErrUnsafeAttribute on raw string srcdoc, got %v", err)
	}
	safeIframe := html.IframeSrcdoc(html.P(html.Text("Hello <frame>")))
	iframeOut, err := html.RenderString(ctx, safeIframe)
	if err != nil {
		t.Fatalf("IframeSrcdoc failed: %v", err)
	}
	if iframeOut != `<iframe srcdoc="&lt;p&gt;Hello &amp;lt;frame&amp;gt;&lt;/p&gt;"></iframe>` {
		t.Fatalf("unexpected IframeSrcdoc output: %s", iframeOut)
	}

	// 9. Foreign content security (<svg> / <math>)
	badSVG := html.SVG(html.SVGEl("script", html.Text("alert(1)")))
	if _, err := html.RenderString(ctx, badSVG); !errors.Is(err, html.ErrForeignContentViolation) {
		t.Fatalf("expected ErrForeignContentViolation on <script> inside <svg>, got %v", err)
	}
	badSVGForeignObj := html.SVG(html.SVGEl("foreignObject", html.Div()))
	if _, err := html.RenderString(ctx, badSVGForeignObj); !errors.Is(err, html.ErrForeignContentViolation) {
		t.Fatalf("expected ErrForeignContentViolation on unallowed <foreignObject> inside <svg>, got %v", err)
	}

	// 10. Allowlist HTML Fragment Sanitizer
	dirtyHTML := `<div><p onclick="evil()">Hello <strong>World</p><script>alert("xss")</script><style>body{display:none}</style><a href="javascript:alert(1)" target="_blank">Bad Link</a><a href="https://example.com/docs" target="_blank">Good Link</a><img src="x" onerror="alert(1)" alt="pic"><!-- secret comment -->`
	sanitized, err := html.SanitizeFragment(dirtyHTML)
	if err != nil {
		t.Fatalf("SanitizeFragment failed: %v", err)
	}
	sanitizedOut, err := html.RenderString(ctx, html.RawHTML(sanitized))
	if err != nil {
		t.Fatalf("Render sanitized failed: %v", err)
	}
	wantSanitized := `<div><p>Hello <strong>World</strong></p><a target="_blank" rel="noopener noreferrer">Bad Link</a><a href="https://example.com/docs" target="_blank" rel="noopener noreferrer">Good Link</a><img src="x" alt="pic"></div>`
	if sanitizedOut != wantSanitized {
		t.Fatalf("sanitizer mismatch:\ngot:  %s\nwant: %s", sanitizedOut, wantSanitized)
	}
}

type shortOrFailWriter struct {
	limit int
	short bool
	buf   bytes.Buffer
}

func (w *shortOrFailWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		avail := w.limit - w.buf.Len()
		if avail < 0 {
			avail = 0
		}
		if avail > 0 {
			_, _ = w.buf.Write(p[:avail])
		}
		if w.short {
			return avail, nil // short write without error!
		}
		return avail, errors.New("disk full")
	}
	return w.buf.Write(p)
}

func TestReliabilityBoundsConcurrencyAndInterop(t *testing.T) {
	ctx := context.Background()

	// 1. MaxDepth safeguard
	deep := html.Text("leaf")
	for i := 0; i < 20; i++ {
		deep = html.Div(deep)
	}
	if _, err := html.RenderString(ctx, deep, html.RenderOptions{MaxDepth: 10}); !errors.Is(err, html.ErrMaxDepthExceeded) {
		t.Fatalf("expected ErrMaxDepthExceeded, got %v", err)
	}

	// 2. MaxOutputBytes safeguard
	large := html.Div(html.Text(strings.Repeat("abcdef", 200)))
	if _, err := html.RenderString(ctx, large, html.RenderOptions{MaxOutputBytes: 100}); !errors.Is(err, html.ErrMaxOutputExceeded) {
		t.Fatalf("expected ErrMaxOutputExceeded, got %v", err)
	}

	// 3. Short write detection & partial byte count reporting
	sw := &shortOrFailWriter{limit: 10, short: true}
	written, err := html.RenderWithOptions(ctx, sw, html.Div(html.P(html.Text("hello world"))), html.DefaultRenderOptions())
	if !errors.Is(err, io.ErrShortWrite) || written != 10 {
		t.Fatalf("expected io.ErrShortWrite with written=10, got written=%d err=%v", written, err)
	}

	// 4. WriteHTTP buffered pre-commit safety on error
	rec := httptest.NewRecorder()
	badNode := html.A(html.Href("javascript:alert(1)"), html.Text("bad"))
	if err := html.WriteHTTP(ctx, rec, http.StatusCreated, badNode); !errors.Is(err, html.ErrUnsafeURLScheme) {
		t.Fatalf("expected ErrUnsafeURLScheme from WriteHTTP, got %v", err)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("WriteHTTP wrote partial body bytes on error: %q", rec.Body.String())
	}

	// 5. Context cancellation
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := html.Render(cancelCtx, io.Discard, html.Div(html.Text("hi"))); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 6. Concurrent rendering & Clone/With immutability under -race
	sharedBase := html.Card("System Status", html.P(html.Text("All workers online")))
	derived := sharedBase.With(html.Data("derived", "true"), html.Footer(html.Text("Updated just now")))

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s1, err1 := html.RenderString(ctx, sharedBase)
			s2, err2 := html.RenderString(ctx, derived)
			if err1 != nil || err2 != nil {
				t.Errorf("concurrent render error: %v / %v", err1, err2)
			}
			if strings.Contains(s1, "data-derived") {
				t.Errorf("sharedBase was mutated by With()!")
			}
			if !strings.Contains(s2, `data-derived="true"`) {
				t.Errorf("derived missing data-derived attribute: %s", s2)
			}
		}()
	}
	wg.Wait()

	// 7. Bidirectional html/template interoperability
	tmpl := template.Must(template.New("card").Funcs(html.TemplateFuncs()).Parse(
		`<article class="tmpl-wrap"><h3>{{.Heading}}</h3>{{renderHTML .Badge}}</article>`,
	))
	embedded := html.Section(
		html.Class("outer-section"),
		html.ExecuteTemplate(tmpl, "card", map[string]any{
			"Heading": "Untrusted <Heading>",
			"Badge":   html.Span(html.Class("badge"), html.Text("Verified & Safe")),
		}),
	)
	interopOut, err := html.RenderString(ctx, embedded)
	if err != nil {
		t.Fatalf("html/template interop failed: %v", err)
	}
	wantInterop := `<section class="outer-section"><article class="tmpl-wrap"><h3>Untrusted &lt;Heading&gt;</h3><span class="badge">Verified &amp; Safe</span></article></section>`
	if interopOut != wantInterop {
		t.Fatalf("interop mismatch:\ngot:  %s\nwant: %s", interopOut, wantInterop)
	}
}

func TestBrowserDOMInterpretationOptional(t *testing.T) {
	chromeCandidates := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"google-chrome",
		"chromium",
	}
	var chromeBin string
	for _, c := range chromeCandidates {
		if p, err := exec.LookPath(c); err == nil {
			chromeBin = p
			break
		}
	}
	if chromeBin == "" {
		t.Skip("headless browser binary not found; skipping optional live browser DOM check")
	}

	page := html.Document(html.DocumentConfig{
		Lang:  "en",
		Title: "Browser Verification </title>",
		JSONState: map[string]string{
			"check": "</script><script>window.__xss=1</script>",
		},
	},
		html.Main(
			html.Form(
				html.Action("/submit"),
				html.Method("POST"),
				html.FormField(html.FieldConfig{
					Name:     "username",
					Label:    "Username",
					Value:    "alice",
					Required: true,
					Errors:   []string{"Username is already taken"},
				}),
			),
			html.Table(
				html.Tbody(
					html.Tr(html.Td(html.ID("cell-1"), html.Text("Row 1"))),
				),
			),
		),
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = html.WriteHTTP(r.Context(), w, http.StatusOK, page)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless=new",
		"--user-data-dir="+t.TempDir(),
		"--disable-gpu",
		"--no-sandbox",
		"--dump-dom",
		srv.URL,
	)
	domBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("headless Chrome execution failed: %v\n%s", err, domBytes)
	}
	dom := string(domBytes)
	if !strings.Contains(dom, `aria-invalid="true"`) || !strings.Contains(dom, `<td id="cell-1">Row 1</td>`) {
		t.Fatalf("unexpected browser-parsed DOM:\n%s", dom)
	}
}
