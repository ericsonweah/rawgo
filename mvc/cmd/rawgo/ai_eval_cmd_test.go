package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAIEvalCLI(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	if code := Run([]string{"ai-eval", "--self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo ai-eval --self-test --json failed (%d): %s", code, errBuf.String())
	}
	var summary map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, outBuf.String())
	}
	if summary["ok"] != true || summary["pass_rate"] != float64(1) {
		t.Fatalf("unexpected self-test summary: %+v", summary)
	}

	suiteFile := filepath.Join(t.TempDir(), "suite.json")
	suiteJSON := `[{"id":"c1","prompt":"Explain Go concurrency","expected_contains":["goroutine"]}]`
	if err := os.WriteFile(suiteFile, []byte(suiteJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"ai-eval", "--suite", suiteFile, "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo ai-eval --suite failed (%d): %s", code, errBuf.String())
	}
}
