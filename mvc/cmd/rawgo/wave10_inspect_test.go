package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWave10InspectSubcommandsPlainAndJSON(t *testing.T) {
	commands := []struct {
		name      string
		wantField string
	}{
		{name: "ukkonen-aho-rans-inspect", wantField: "repair_slp_substring_exact_ok"},
		{name: "cose-mls-cqrs-inspect", wantField: "mls_post_removal_eviction_ok"},
		{name: "ldpc-polar-graphql-inspect", wantField: "output_floor_binding"},
		{name: "poincare-vass-sqp-lbm-inspect", wantField: "lbm_cavity_mass_conserved"},
		{name: "sqlite-inspect", wantField: "v0170_qualify_lateral_zonemap"},
	}

	for _, tc := range commands {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "sqlite-inspect" {
				var plainOut, plainErr bytes.Buffer
				if code := Run([]string{tc.name, "--self-test"}, &plainOut, &plainErr); code != 0 {
					t.Fatalf("%s --self-test exited %d: stderr=%s", tc.name, code, plainErr.String())
				}
				if !strings.Contains(plainOut.String(), "OK") {
					t.Fatalf("%s --self-test unexpected plain output: %q", tc.name, plainOut.String())
				}
			}

			var jsonOut, jsonErr bytes.Buffer
			if code := Run([]string{tc.name, "--self-test", "--json"}, &jsonOut, &jsonErr); code != 0 {
				t.Fatalf("%s --self-test --json exited %d: stderr=%s", tc.name, code, jsonErr.String())
			}
			var parsed map[string]any
			if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
				t.Fatalf("%s --self-test --json invalid JSON: %v\nraw=%s", tc.name, err, jsonOut.String())
			}
			if parsed["status"] != "ok" {
				t.Fatalf("%s expected status=ok, got %+v", tc.name, parsed)
			}
			if _, ok := parsed[tc.wantField]; !ok {
				t.Fatalf("%s missing expected field %q in %+v", tc.name, tc.wantField, parsed)
			}
			if tc.name == "sqlite-inspect" {
				if parsed["primitive_version"] != "v0.17.0" || parsed["v0170_qualify_lateral_zonemap"] != "PASS" {
					t.Fatalf("expected sqlite v0.17.0 PASS fields, got %+v", parsed)
				}
			} else if parsed["all_certified"] != true {
				t.Fatalf("%s expected all_certified=true, got %+v", tc.name, parsed)
			}

			var missOut, missErr bytes.Buffer
			if code := Run([]string{tc.name}, &missOut, &missErr); code != 2 {
				t.Fatalf("%s without flags expected exit code 2, got %d", tc.name, code)
			}
		})
	}
}
