package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWave9InspectSubcommandsJSON(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "fst-sais-csa-inspect", args: []string{"fst-sais-csa-inspect", "--self-test", "--json"}},
		{name: "acme-waf-provenance-inspect", args: []string{"acme-waf-provenance-inspect", "--self-test", "--json"}},
		{name: "twopc-netcalc-lr1-inspect", args: []string{"twopc-netcalc-lr1-inspect", "--self-test", "--json"}},
		{name: "freudenthal-sdp-fvm-inspect", args: []string{"freudenthal-sdp-fvm-inspect", "--self-test", "--json"}},
		{name: "sqlite-inspect-v0160", args: []string{"sqlite-inspect", "--self-test", "--json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(tc.args, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("Run(%v) exited with %d; stderr=%s", tc.args, code, stderr.String())
			}
			var parsed map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
				t.Fatalf("invalid JSON from %v: %v\nraw=%s", tc.args, err, stdout.String())
			}
			if parsed["status"] != "ok" {
				t.Fatalf("expected status=ok from %v, got %+v", tc.args, parsed)
			}
			if tc.name == "sqlite-inspect-v0160" {
				if parsed["primitive_version"] != "v0.16.0" || parsed["v0160_aqe_ivm_pivot"] != "PASS" {
					t.Fatalf("expected sqlite v0.16.0 PASS fields, got %+v", parsed)
				}
			} else if parsed["all_certified"] != true {
				t.Fatalf("expected all_certified=true from %v, got %+v", tc.args, parsed)
			}
		})
	}
}
