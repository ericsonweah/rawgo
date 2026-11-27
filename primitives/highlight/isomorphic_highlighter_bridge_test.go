package highlight

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestIsomorphicHighlighterTokenContractAndDocsCodeParity(t *testing.T) {
	eng := NewHighlighter(nil)
	src := "package main\n\n// Greeting returns a sovereign message.\nfunc Greeting(name string) string {\n\treturn \"Hello, \" + name\n}\n"

	res, err := eng.Tokenize(context.Background(), src, Options{Language: "go"})
	if err != nil {
		t.Fatalf("eng.Tokenize: %v", err)
	}

	env := res.ExportIsomorphicTokens()
	if env.TokenSchema != 2 || env.Language != "go" || len(env.Tokens) == 0 {
		t.Fatalf("unexpected IsomorphicTokenEnvelope: %+v", env)
	}

	// Verify strict lossless source reconstruction & token contract invariants
	var reconstructed strings.Builder
	for i, tok := range env.Tokens {
		if tok.Type == "" {
			t.Fatalf("token[%d] has empty Type: %+v", i, tok)
		}
		reconstructed.WriteString(tok.Value)
	}
	if reconstructed.String() != env.Source || env.Source != src {
		t.Fatalf("reconstructed token stream mismatch:\ngot:  %q\nwant: %q", reconstructed.String(), src)
	}

	rawEnv, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("json.Marshal env: %v", err)
	}
	var roundTrip IsomorphicTokenEnvelope
	if err := json.Unmarshal(rawEnv, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal env: %v", err)
	}
	if roundTrip.TokenSchema != 2 || len(roundTrip.Tokens) != len(env.Tokens) {
		t.Fatalf("unexpected round-trip envelope: %+v", roundTrip)
	}

	docsHTML := RenderDocsCodeElement(src, DocsCodeOptions{
		Language:       "go",
		Theme:          "vs-modern",
		Title:          "Greeting Example",
		HighlightLines: "4-6",
		LineNumbers:    true,
	})
	if !strings.Contains(docsHTML, `<docs-code lang="go" theme="vs-modern"`) || !strings.Contains(docsHTML, `highlight-lines="4-6"`) {
		t.Fatalf("unexpected docsHTML: %s", docsHTML)
	}
}
