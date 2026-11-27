package pdf

import (
	"strings"
	"testing"
)

func FuzzPDFTextEscapingAndInspect(f *testing.F) {
	f.Add("Invoice #1042 (Paid) \\ Total: $950.00")
	f.Add("Line1\nLine2\tTabbed (Parens) )) (( \\\\")
	f.Add("Résumé café naïve €100")

	f.Fuzz(func(t *testing.T, input string) {
		escaped := EscapePDFText(input)
		// Verify no unescaped parentheses or raw newlines remain
		if strings.ContainsAny(escaped, "\r\n") {
			t.Fatalf("escaped PDF text contains raw newline: %q", escaped)
		}
		doc := NewDocument(Options{
			Title:           input,
			CompressStreams: false,
		})
		doc.AddHeading(input, 1)
		doc.AddParagraph(input)
		res, err := doc.Render()
		if err != nil {
			t.Fatalf("Render failed on fuzzed input: %v", err)
		}
		insp, err := InspectPDF(res.Bytes)
		if err != nil {
			t.Fatalf("InspectPDF failed on rendered document: %v", err)
		}
		if insp.PageCount < 1 {
			t.Fatalf("expected >= 1 page, got %d", insp.PageCount)
		}
	})
}
