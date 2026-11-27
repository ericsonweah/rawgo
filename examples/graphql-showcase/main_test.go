package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/graphql"
)

func TestGraphQLShowcaseStandalone(t *testing.T) {
	srv := httptest.NewServer(NewShowcaseHandler())
	defer srv.Close()

	body, _ := json.Marshal(graphql.Request{
		Query: `{ s1: service(id: "svc-1") { id name host } s2: service(id: "svc-2") { id name } }`,
	})
	resp, err := http.Post(srv.URL+"/graphql", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /graphql failed: %v", err)
	}
	defer resp.Body.Close()

	var gqlResp graphql.Response
	if err := json.NewDecoder(resp.Body).Decode(&gqlResp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if gqlResp.HasErrors() {
		t.Fatalf("unexpected GraphQL errors: %+v", gqlResp.Errors)
	}
	dataMap, _ := gqlResp.Data.(map[string]any)
	s1, _ := dataMap["s1"].(map[string]any)
	if s1["name"] != "Multiprotocol Gateway" {
		t.Fatalf("unexpected s1: %+v", s1)
	}
}
