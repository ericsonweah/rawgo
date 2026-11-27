package editor

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzMarkdownAndSanitize(f *testing.F) {
	seeds := []string{
		"# Heading\n\nParagraph with **bold** and [link](https://example.com)",
		"<script>alert(1)</script><img src=x onerror=alert(1)>",
		"| A | B |\n|---|---|\n| 1 | 2 |",
		"```go\nfunc main() {}\n```",
		"[click](javascript:alert(1))",
		"- [x] Task 1\n- [ ] Task 2",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if !utf8.ValidString(input) || len(input) > 32768 {
			return
		}
		rendered := RenderMarkdown(input)
		lower := strings.ToLower(rendered)
		if strings.Contains(lower, "<script") || strings.Contains(lower, "href=\"javascript:") || strings.Contains(lower, "src=\"javascript:") {
			t.Fatalf("unsafe script or javascript: URI survived RenderMarkdown(%q): %q", input, rendered)
		}
		safeHTML, err := SanitizeHTML(input)
		if err != nil {
			t.Fatalf("SanitizeHTML failed on valid UTF-8 input: %v", err)
		}
		lowerSafe := strings.ToLower(safeHTML)
		if strings.Contains(lowerSafe, "<script") || strings.Contains(lowerSafe, "href=\"javascript:") || strings.Contains(lowerSafe, "src=\"javascript:") || strings.Contains(lowerSafe, "<iframe") {
			t.Fatalf("unsafe HTML survived SanitizeHTML(%q): %q", input, safeHTML)
		}
	})
}

func FuzzRichDocumentRoundTrip(f *testing.F) {
	seeds := []string{
		`<h1>Title</h1><p>Body with <strong>bold</strong> and <em>italic</em></p>`,
		`<ul><li data-checked="true">Item 1</li><li>Item 2</li></ul>`,
		`<pre data-language="go"><code>package main</code></pre>`,
		`<blockquote>Quote text</blockquote><hr>`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, rawHTML string) {
		if !utf8.ValidString(rawHTML) || len(rawHTML) > 16384 {
			return
		}
		doc, err := ImportRichHTML(rawHTML)
		if err != nil {
			t.Fatalf("ImportRichHTML failed: %v", err)
		}
		data, err := MarshalRichDocument(doc)
		if err != nil {
			t.Fatalf("MarshalRichDocument failed: %v", err)
		}
		parsed, err := ParseRichDocument(data)
		if err != nil {
			t.Fatalf("ParseRichDocument failed: %v", err)
		}
		data2, err := MarshalRichDocument(parsed)
		if err != nil {
			t.Fatalf("second MarshalRichDocument failed: %v", err)
		}
		if string(data) != string(data2) {
			t.Fatalf("RichDocument JSON round-trip mismatch:\n%s\nvs\n%s", string(data), string(data2))
		}
	})
}

func FuzzTextBufferOperations(f *testing.F) {
	f.Add("Initial\r\nBuffer\n🚀Test", 0, 5, "Inserted")
	f.Fuzz(func(t *testing.T, initial string, from, to int, insert string) {
		if !utf8.ValidString(initial) || !utf8.ValidString(insert) || len(initial) > 8192 || len(insert) > 8192 {
			return
		}
		buf, err := NewTextBuffer(BufferConfig{InitialContent: initial})
		if err != nil {
			return
		}
		before := buf.Content()
		_, err = buf.ApplyTransaction(EditTransaction{
			Operations:    []EditOperation{{From: from, To: to, Insert: insert}},
			AddToHistory:  true,
			ForceNewGroup: true,
		})
		if err != nil {
			return
		}
		if before != buf.Content() {
			if _, err := buf.Undo(); err != nil {
				t.Fatalf("Undo failed: %v", err)
			}
			if buf.Content() != before {
				t.Fatalf("Undo did not restore exact content: got %q, want %q", buf.Content(), before)
			}
		}
	})
}

func BenchmarkTextBufferApplyAndUndo(b *testing.B) {
	buf, _ := NewTextBuffer(BufferConfig{
		InitialContent: strings.Repeat("func example(x int) int { return x + 1 }\n", 100),
		Mode:           ModeCode,
		Language:       "go",
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = buf.ApplyTransaction(EditTransaction{
			Operations:    []EditOperation{{From: 10, To: 17, Insert: "updated"}},
			AddToHistory:  true,
			ForceNewGroup: true,
		})
		_, _ = buf.Undo()
	}
}

func BenchmarkHighlightCode(b *testing.B) {
	sample := strings.Repeat("package main\n\n// Comment\nfunc compute(n int) string {\n\treturn \"value\"\n}\n", 40)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = HighlightCode("go", sample)
	}
}

func BenchmarkRenderMarkdown(b *testing.B) {
	sample := strings.Repeat("# Section Heading\n\nParagraph with **bold**, *italic*, `code`, and [link](https://example.com).\n\n- [x] Task A\n- [ ] Task B\n\n```go\nfunc main() {}\n```\n\n", 25)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = RenderMarkdown(sample)
	}
}

func BenchmarkImportRichHTML(b *testing.B) {
	sample := strings.Repeat(`<h2>Section</h2><p>Paragraph with <strong>bold</strong> and <a href="https://rawgo.dev">link</a>.</p><ul><li>One</li><li>Two</li></ul>`, 25)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ImportRichHTML(sample)
	}
}

func BenchmarkLargeDocumentAndLongLine(b *testing.B) {
	// 5,000 lines + a 20,000-character single line
	large := strings.Repeat("line of text in large document\n", 5000) + strings.Repeat("x", 20000) + "\n"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf, _ := NewTextBuffer(BufferConfig{InitialContent: large, MaxBytes: 8 * 1024 * 1024})
		_ = buf.PositionAtRune(buf.RuneCount() - 10)
	}
}
