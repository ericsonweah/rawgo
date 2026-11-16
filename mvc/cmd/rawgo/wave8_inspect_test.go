package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWave8CLIInspectorsSelfTestAndJSON(t *testing.T) {
	commands := []struct {
		name      string
		wantField string
	}{
		{name: "sqlite-inspect", wantField: "v0150_merge_morsel_pgq"},
		{name: "olap-succinct-inspect", wantField: "louds_lca_verified"},
		{name: "vault-policy-sbom-inspect", wantField: "vex_gate_admitted"},
		{name: "disruptor-fountain-cdcl-inspect", wantField: "camt053_v10_three_way_reconciled"},
		{name: "hopf-amg-weno-inspect", wantField: "s3_separated_from_s2_x_s1"},
	}

	for _, tc := range commands {
		// 1. Plain --self-test mode (sqlite-inspect plain mode is covered in wave6/wave7; run JSON mode once here to avoid duplicate fsync storm)
		if tc.name != "sqlite-inspect" {
			var plainOut, plainErr bytes.Buffer
			if code := Run([]string{tc.name, "--self-test"}, &plainOut, &plainErr); code != 0 {
				t.Fatalf("%s --self-test exited %d: stderr=%s", tc.name, code, plainErr.String())
			}
			if !strings.Contains(plainOut.String(), "OK") {
				t.Fatalf("%s --self-test unexpected plain output: %q", tc.name, plainOut.String())
			}
		}

		// 2. Structured --self-test --json mode
		var jsonOut, jsonErr bytes.Buffer
		if code := Run([]string{tc.name, "--self-test", "--json"}, &jsonOut, &jsonErr); code != 0 {
			t.Fatalf("%s --self-test --json exited %d: stderr=%s", tc.name, code, jsonErr.String())
		}
		var parsed map[string]any
		if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
			t.Fatalf("%s --self-test --json invalid JSON: %v\nraw=%s", tc.name, err, jsonOut.String())
		}
		if parsed["status"] != "ok" {
			t.Fatalf("%s expected status=ok, got %v", tc.name, parsed)
		}
		if _, ok := parsed[tc.wantField]; !ok {
			t.Fatalf("%s expected JSON field %q in %v", tc.name, tc.wantField, parsed)
		}

		// 3. Missing required flags returns usage exit code 2
		var missOut, missErr bytes.Buffer
		if code := Run([]string{tc.name}, &missOut, &missErr); code != 2 {
			t.Fatalf("%s without flags expected exit code 2, got %d", tc.name, code)
		}
	}
}
