package html_test

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/html"
)

func FuzzEscapeAndRender(f *testing.F) {
	seeds := []string{
		"plain text",
		"<script>alert(1)</script>",
		"\"'&<>`",
		"hello\x00world\xff\xfe",
		"--> <!-- </textarea> </title> <![CDATA[",
		"data-value=\"1\" onclick=alert(1)",
	}
	for _, s := range seeds {
		f.Add(s, s, s)
	}

	f.Fuzz(func(t *testing.T, textVal, attrVal, commentVal string) {
		doc := html.Document(
			html.DocumentConfig{
				Lang:  "en",
				Title: textVal,
			},
			html.Div(
				html.Attr("data-fuzz", attrVal),
				html.Text(textVal),
				html.Textarea(textVal, html.Name("bio")),
			),
		)

		out, err := html.RenderString(context.Background(), doc)
		if err != nil {
			// Invalid UTF-8 or NUL bytes in text/attributes are deterministically rejected with ErrInvalidUTF8
			return
		}
		if strings.Contains(out, "\x00") {
			t.Fatalf("rendered output must never contain NUL bytes: %q", out)
		}

		// Test comment validation
		commentOut, commentErr := html.RenderString(context.Background(), html.Comment(commentVal))
		if commentErr == nil {
			inner := strings.TrimSuffix(strings.TrimPrefix(commentOut, "<!--"), "-->")
			if strings.Contains(inner, "--") {
				t.Fatalf("rendered comment contains '--': %q", commentOut)
			}
		}
	})
}

func FuzzURLAndStyleSecurity(f *testing.F) {
	seeds := []string{
		"https://example.com/path?a=1&b=2",
		"javascript:alert(1)",
		"java&#x09;script:alert(1)",
		"&#106;avascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"/relative/path",
		"color: #111; background: url(javascript:alert(1))",
		"width: expression(alert(1))",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		link := html.A(html.Href(input), html.Text("link"))
		out, err := html.RenderString(context.Background(), link)
		if err == nil {
			lower := strings.ToLower(out)
			if strings.Contains(lower, `href="javascript:`) || strings.Contains(lower, `href="vbscript:`) || strings.Contains(lower, `href="data:`) {
				t.Fatalf("unsafe scheme leaked into rendered href: %q (from %q)", out, input)
			}
		}

		styled := html.Div(html.Attr("style", input))
		styleOut, styleErr := html.RenderString(context.Background(), styled)
		if styleErr == nil {
			lower := strings.ToLower(styleOut)
			if strings.Contains(lower, "expression(") || strings.Contains(lower, "javascript:") || strings.Contains(lower, "@import") {
				t.Fatalf("unsafe CSS construct leaked into rendered style: %q (from %q)", styleOut, input)
			}
		}
	})
}

func FuzzSanitizeFragment(f *testing.F) {
	seeds := []string{
		`<p>Hello <strong>World</strong>!</p>`,
		`<img src=x onerror=alert(1)>`,
		`<a href="javascript:alert(1)" onclick="evil()">Click</a>`,
		`<script>alert(1)</script><style>body{display:none}</style>`,
		`<div style="background:url(javascript:alert(1))">Text</div>`,
		`<<script>alert(1)//<</script>`,
		`<a href="&#x6a;&#x61;&#x76;&#x61;&#x73;&#x63;&#x72;&#x69;&#x70;&#x74;:alert(1)">X</a>`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		frag, err := html.SanitizeFragment(raw)
		if err != nil {
			return
		}
		out, err := html.RenderString(context.Background(), html.RawHTML(frag))
		if err != nil {
			return
		}
		lower := strings.ToLower(out)
		// Inspect every emitted HTML tag `<...>` in the sanitized output
		rem := lower
		for {
			start := strings.IndexByte(rem, '<')
			if start < 0 {
				break
			}
			rem = rem[start:]
			end := strings.IndexByte(rem, '>')
			if end < 0 {
				t.Fatalf("unclosed '<' in sanitized output: %q (input %q)", out, raw)
			}
			tagChunk := rem[:end+1]
			for _, forbidden := range []string{"<script", "<iframe", "<object", "<embed", "<style", " onerror=", " onload=", " onclick=", `href="javascript:`, `src="javascript:`, `href="vbscript:`, `src="vbscript:`} {
				if strings.Contains(tagChunk, forbidden) {
					t.Fatalf("sanitized tag %q contains forbidden token %q in %q (input %q)", tagChunk, forbidden, out, raw)
				}
			}
			rem = rem[end+1:]
		}
	})
}

// ============================================================================
// Comparative Benchmarks: rawgo-html vs html/template vs strings.Builder
// ============================================================================

type benchRow struct {
	ID     int
	Name   string
	Email  string
	Status string
}

var (
	smallPageTmpl = template.Must(template.New("small").Parse(
		`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title></head><body><main class="container"><h1>{{.Heading}}</h1><p>{{.Body}}</p></main></body></html>`,
	))

	largeTableTmpl = template.Must(template.New("table").Parse(
		`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Users</title></head><body><table class="data-table"><thead><tr><th scope="col">Name</th><th scope="col">Email</th><th scope="col">Status</th></tr></thead><tbody>{{range .}}<tr><td>{{.Name}}</td><td>{{.Email}}</td><td><span class="badge">{{.Status}}</span></td></tr>{{end}}</tbody></table></body></html>`,
	))

	benchRows100 = func() []benchRow {
		rows := make([]benchRow, 100)
		for i := range rows {
			rows[i] = benchRow{
				ID:     i + 1,
				Name:   fmt.Sprintf("Engineer #%d <Team & Ops>", i+1),
				Email:  fmt.Sprintf("eng%d@rawgo.example.com", i+1),
				Status: "Active",
			}
		}
		return rows
	}()
)

func buildSmallDoc(title, heading, body string) html.Node {
	return html.Document(
		html.DocumentConfig{
			Lang:  "en",
			Title: title,
		},
		html.Main(
			html.Class("container"),
			html.H1(html.Text(heading)),
			html.P(html.Text(body)),
		),
	)
}

func BenchmarkSmallPage_RawGoHTML_EndToEnd(b *testing.B) {
	ctx := context.Background()
	var buf bytes.Buffer
	buf.Grow(512)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		doc := buildSmallDoc("Dashboard & Status", "Welcome <User>", "System status is 100% operational & healthy.")
		if err := html.Render(ctx, &buf, doc); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkSmallPage_RawGoHTML_RenderOnly(b *testing.B) {
	ctx := context.Background()
	doc := buildSmallDoc("Dashboard & Status", "Welcome <User>", "System status is 100% operational & healthy.")
	var buf bytes.Buffer
	buf.Grow(512)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := html.Render(ctx, &buf, doc); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkSmallPage_HTMLTemplate(b *testing.B) {
	data := struct {
		Title   string
		Heading string
		Body    string
	}{
		Title:   "Dashboard & Status",
		Heading: "Welcome <User>",
		Body:    "System status is 100% operational & healthy.",
	}
	var buf bytes.Buffer
	buf.Grow(512)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := smallPageTmpl.Execute(&buf, data); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkSmallPage_StringsBuilder(b *testing.B) {
	title := "Dashboard & Status"
	heading := "Welcome <User>"
	body := "System status is 100% operational & healthy."
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var sb strings.Builder
		sb.Grow(512)
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>`)
		sb.WriteString(template.HTMLEscapeString(title))
		sb.WriteString(`</title></head><body><main class="container"><h1>`)
		sb.WriteString(template.HTMLEscapeString(heading))
		sb.WriteString(`</h1><p>`)
		sb.WriteString(template.HTMLEscapeString(body))
		sb.WriteString(`</p></main></body></html>`)
		b.SetBytes(int64(sb.Len()))
	}
}

func BenchmarkLargeTable100Rows_RawGoHTML_EndToEnd(b *testing.B) {
	ctx := context.Background()
	var buf bytes.Buffer
	buf.Grow(16384)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		doc := html.Document(
			html.DocumentConfig{
				Lang:  "en",
				Title: "Users",
			},
			html.Table(
				html.Class("data-table"),
				html.Thead(
					html.Tr(
						html.Th(html.Attr("scope", "col"), html.Text("Name")),
						html.Th(html.Attr("scope", "col"), html.Text("Email")),
						html.Th(html.Attr("scope", "col"), html.Text("Status")),
					),
				),
				html.Tbody(
					html.Each(benchRows100, func(r benchRow) html.Item {
						return html.Tr(
							html.Td(html.Text(r.Name)),
							html.Td(html.Text(r.Email)),
							html.Td(html.Span(html.Class("badge"), html.Text(r.Status))),
						)
					}),
				),
			),
		)
		if err := html.Render(ctx, &buf, doc); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkLargeTable100Rows_HTMLTemplate(b *testing.B) {
	var buf bytes.Buffer
	buf.Grow(16384)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := largeTableTmpl.Execute(&buf, benchRows100); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkAccessibleForm_RawGoHTML(b *testing.B) {
	ctx := context.Background()
	var buf bytes.Buffer
	buf.Grow(2048)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		form := html.Form(
			html.Method("POST"),
			html.Action("/register"),
			html.FormField(html.FieldConfig{
				ID:       "email",
				Name:     "email",
				Label:    "Work Email",
				Type:     "email",
				Value:    "bad-email",
				Required: true,
				HelpText: "We never share your email.",
				Errors:   []string{"Enter a valid work email address."},
			}),
			html.SelectField(
				html.FieldConfig{
					ID:       "role",
					Name:     "role",
					Label:    "Team Role",
					Value:    "eng",
					Required: true,
				},
				[]html.SelectOption{
					{Value: "eng", Label: "Engineering"},
					{Value: "sec", Label: "Security"},
				},
			),
			html.Button(html.Type("submit"), html.Text("Submit")),
		)
		if err := html.Render(ctx, &buf, form); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkConcurrentRender_RawGoHTML(b *testing.B) {
	ctx := context.Background()
	doc := buildSmallDoc("Concurrent Page", "High Throughput", "Shared read-only node tree rendered across goroutines.")
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		var buf bytes.Buffer
		buf.Grow(512)
		for pb.Next() {
			buf.Reset()
			if err := html.Render(ctx, &buf, doc); err != nil {
				b.Fatal(err)
			}
		}
	})
}
