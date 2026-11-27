package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/quantum"
)

func TestQuantumShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/quantum/grover", "application/json", bytes.NewReader([]byte(`{"num_qubits":5,"target_state":23}`)))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out struct {
		Grover quantum.GroverResult `json:"grover"`
		CHSH   quantum.CHSHReport   `json:"chsh"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if out.Grover.MostLikelyState != 23 || out.Grover.TargetProbability < 0.99 || !out.CHSH.ViolatesLocalRealism {
		t.Fatalf("unexpected quantum output: %+v", out)
	}
}
