package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/geodb"
)

func TestGeoDBShowcaseEndToEnd(t *testing.T) {
	h, _ := buildGeoDBShowcaseHandler()

	// 1. Write to EU-ONLY table -> routes to eu-frankfurt-primary and issues CausalToken
	writeBody, _ := json.Marshal(geodb.QueryIntent{
		SQL:          "INSERT INTO eu_ledger_accounts (id, balance) VALUES ('acc-1', 5000)",
		Table:        "eu_ledger_accounts",
		PartitionKey: "acc-1",
	})
	reqW := httptest.NewRequest(http.MethodPost, "/route", bytes.NewReader(writeBody))
	recW := httptest.NewRecorder()
	h.ServeHTTP(recW, reqW)
	if recW.Code != http.StatusOK {
		t.Fatalf("POST /route write status=%d body=%s", recW.Code, recW.Body.String())
	}
	var writePlan geodb.CompiledRoutePlan
	_ = json.Unmarshal(recW.Body.Bytes(), &writePlan)
	if writePlan.SelectedNode.NodeID != "eu-frankfurt-primary" || writePlan.IssuedCausalToken == "" {
		t.Fatalf("expected eu-frankfurt-primary and IssuedCausalToken, got %+v", writePlan)
	}

	// 2. Read-Your-Own-Writes with IssuedCausalToken -> fences lagging eu-dublin-replica (LSN 50 < 51) and falls back to primary
	readBody, _ := json.Marshal(geodb.QueryIntent{
		SQL:         "SELECT id, balance FROM eu_ledger_accounts WHERE id = 'acc-1'",
		Table:       "eu_ledger_accounts",
		CausalToken: writePlan.IssuedCausalToken,
	})
	reqR := httptest.NewRequest(http.MethodPost, "/route", bytes.NewReader(readBody))
	recR := httptest.NewRecorder()
	h.ServeHTTP(recR, reqR)
	if recR.Code != http.StatusOK {
		t.Fatalf("POST /route read status=%d body=%s", recR.Code, recR.Body.String())
	}
	var readPlan geodb.CompiledRoutePlan
	_ = json.Unmarshal(recR.Body.Bytes(), &readPlan)
	if !readPlan.UsedCausalFallbackToPrimary || readPlan.SelectedNode.NodeID != "eu-frankfurt-primary" {
		t.Fatalf("expected causal fallback to eu-frankfurt-primary, got %+v", readPlan)
	}
}
