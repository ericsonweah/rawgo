package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
)

func runDemo() (int, int, error) {
	src := `package sample
import "net/http"
import "os/exec"
func Run(r *http.Request) {
	cmd := r.URL.Query().Get("cmd")
	_ = exec.Command("sh", "-c", cmd)
}
`
	rep, err := analyzer.AnalyzeGoSource(src, analyzer.AnalyzeOptions{Filename: "sample.go"})
	if err != nil {
		return 0, 0, err
	}
	ref, err := analyzer.RefactorGoSource(src, []analyzer.SelectorRewriteRule{
		{FromPkg: "exec", FromSel: "Command", ToPkg: "safeexec", ToSel: "RunSafe"},
	})
	if err != nil {
		return 0, 0, err
	}
	return len(rep.Diagnostics), ref.Replacements, nil
}

func main() {
	diags, repls, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Diagnostics=%d Replacements=%d\n", diags, repls)
}
