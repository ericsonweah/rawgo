package highlight

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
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

	rawEnv, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("json.Marshal env: %v", err)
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

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/highlighter/core/TokenContract.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go token export verified")
	}

	script := `
import {
  validateTokenResult,
  enrichTokenPositions,
  reconstructTokens,
} from '../../frontend/highlighter/core/TokenContract.js';
import { HtmlRenderer } from '../../frontend/highlighter/core/HtmlRenderer.js';

const env = JSON.parse(process.argv[1]);

// Validate Go-exported tokens against TokenContract.js strict mode (preserveSource: true, strict: true)
const validated = validateTokenResult(env.source, env.tokens, {
  preserveSource: true,
  strict: true,
});

if (reconstructTokens(validated) !== env.source) {
  throw new Error('reconstructed source mismatch');
}

const positioned = enrichTokenPositions(validated);
const renderer = new HtmlRenderer();
const html = renderer.render(positioned, { wrapLines: true, startLine: 1 });
if (!html.includes('Greeting') || !html.includes('package')) {
  throw new Error('unexpected rendered HTML: ' + html);
}
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(rawEnv))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node TokenContract + HtmlRenderer verification failed: %v\nOutput: %s", err, string(out))
	}
}
