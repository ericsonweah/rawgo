package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPart6InspectorsSelfTestAndJSON(t *testing.T) {
	for _, cmd := range []string{
		"logic-inspect",
		"quant-inspect",
		"scicomp-inspect",
		"saga-inspect",
		"proof-inspect",
		"homotopy-inspect",
		"univalence-inspect",
		"cohesive-inspect",
		"zkp-inspect",
		"wasm-inspect",
		"real-cohesive-inspect",
	} {
		var out, errBuf bytes.Buffer
		code := Run([]string{cmd, "--self-test", "--json"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("%s --self-test --json exited %d: stderr=%s", cmd, code, errBuf.String())
		}
		var parsed map[string]any
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatalf("%s invalid JSON output: %v\nraw=%s", cmd, err, out.String())
		}
		if parsed["status"] != "ok" {
			t.Fatalf("%s expected status=ok, got %v", cmd, parsed)
		}
	}
}
