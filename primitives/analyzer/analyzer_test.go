package analyzer

import (
	"strings"
	"testing"
)

func TestAnalyzeGoSourceTaintGoroutineCaptureForbiddenImportsAndASTRefactor(t *testing.T) {
	vulnerableSrc := `package demo

import (
	"database/sql"
	"net/http"
	"github.com/ericsonweah/rawgo/mvc"
)

func HandleUser(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	userID := r.URL.Query().Get("id")
	query := "SELECT * FROM users WHERE id = '" + userID + "'"
	_, _ = db.Query(query)

	safeID := Sanitize(r.FormValue("safe_id"))
	_, _ = db.Query("SELECT * FROM users WHERE id = '" + safeID + "'")

	items := []string{"a", "b"}
	for _, item := range items {
		go func() {
			println(item)
		}()
	}
}
`
	rep, err := AnalyzeGoSource(vulnerableSrc, AnalyzeOptions{
		Filename:         "handler.go",
		ForbiddenImports: []string{"github.com/ericsonweah/rawgo/mvc"},
	})
	if err != nil {
		t.Fatalf("AnalyzeGoSource failed: %v", err)
	}
	if rep.Passed || len(rep.Diagnostics) != 3 {
		t.Fatalf("expected exactly 3 diagnostics (forbidden import, SQL taint sink, goroutine loop capture), got %+v", rep.Diagnostics)
	}

	rulesSeen := make(map[RuleID]bool)
	for _, d := range rep.Diagnostics {
		rulesSeen[d.Rule] = true
	}
	if !rulesSeen[RuleForbiddenImport] || !rulesSeen[RuleTaintSink] || !rulesSeen[RuleGoroutineLoopCapture] {
		t.Fatalf("missing expected diagnostic rule in %+v", rep.Diagnostics)
	}

	// Automated AST Refactoring test
	legacySrc := `package demo

import "io/ioutil"

func LoadConfig(p string) ([]byte, error) {
	return ioutil.ReadFile(p)
}
`
	refRes, err := RefactorGoSource(legacySrc, []SelectorRewriteRule{
		{FromPkg: "ioutil", FromSel: "ReadFile", ToPkg: "os", ToSel: "ReadFile"},
	})
	if err != nil {
		t.Fatalf("RefactorGoSource failed: %v", err)
	}
	if refRes.Replacements != 1 || !strings.Contains(refRes.FormattedSource, "os.ReadFile(p)") {
		t.Fatalf("unexpected RefactorGoSource result: %+v", refRes)
	}
}
