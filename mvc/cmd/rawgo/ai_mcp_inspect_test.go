package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestAIMCPInspectSelfTests(t *testing.T) {
	var out, errBuf bytes.Buffer

	if code := Run([]string{"ai-inspect", "--self-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("ai-inspect --self-test exited %d: %s", code, errBuf.String())
	}
	var aiRep map[string]any
	if err := json.Unmarshal(out.Bytes(), &aiRep); err != nil {
		t.Fatalf("unmarshal ai-inspect JSON: %v\n%s", err, out.String())
	}
	if aiRep["self_test"] != "PASS" || aiRep["concurrent_tool_batch"] != float64(2) {
		t.Fatalf("unexpected ai-inspect report: %+v", aiRep)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"mcp-inspect", "--self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("mcp-inspect --self-test --json exited %d: %s", code, errBuf.String())
	}
	var mcpRep map[string]any
	if err := json.Unmarshal(out.Bytes(), &mcpRep); err != nil {
		t.Fatalf("unmarshal mcp-inspect JSON: %v\n%s", err, out.String())
	}
	if mcpRep["status"] != "ok" || mcpRep["lineage_revocation_ok"] != true {
		t.Fatalf("unexpected mcp-inspect report: %+v", mcpRep)
	}
}
