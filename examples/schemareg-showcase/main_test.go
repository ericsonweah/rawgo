package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/schemareg"
)

func TestSchemaRegShowcaseEndToEnd(t *testing.T) {
	h, _, _ := buildSchemaRegShowcaseHandler()

	// 1. Register v1 and v2 schemas
	v1Body, _ := json.Marshal(schemareg.SchemaDef{
		Name:   "PaymentSettled",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "payment_id", Type: schemareg.TypeString, Required: true},
			{Name: "cents", Type: schemareg.TypeInt64, Required: true},
		},
	})
	req1 := httptest.NewRequest(http.MethodPost, "/subjects/payments.value/versions", bytes.NewReader(v1Body))
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("register v1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	v2Body, _ := json.Marshal(schemareg.SchemaDef{
		Name:   "PaymentSettled",
		Format: schemareg.FormatAvro,
		Fields: []schemareg.FieldDef{
			{Name: "payment_id", Type: schemareg.TypeString, Required: true},
			{Name: "cents", Type: schemareg.TypeInt64, Required: true},
			{Name: "region", Type: schemareg.TypeString, Required: true, HasDefault: true, DefaultValue: "US-EAST"},
		},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/subjects/payments.value/versions", bytes.NewReader(v2Body))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("register v2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 2. Mine a v1 CDC event and verify automatic upcast to v2
	mineBody, _ := json.Marshal(map[string]any{
		"route": schemareg.OutboxRoute{
			Subject:             "payments.value",
			Topic:               "cdc.payments.v2",
			TargetSchemaVersion: 2,
		},
		"events": []schemareg.WALChangeEvent{
			{
				LSN: 1, TxID: "tx-50", Committed: true, Subject: "payments.value", SchemaVersion: 1,
				Key: "pay-1", After: map[string]any{"payment_id": "pay-1", "cents": 9900},
			},
		},
	})
	reqMine := httptest.NewRequest(http.MethodPost, "/cdc/mine", bytes.NewReader(mineBody))
	recMine := httptest.NewRecorder()
	h.ServeHTTP(recMine, reqMine)
	if recMine.Code != http.StatusOK {
		t.Fatalf("POST /cdc/mine status=%d body=%s", recMine.Code, recMine.Body.String())
	}
	var out struct {
		Envelopes []schemareg.RoutedStreamEnvelope `json:"envelopes"`
	}
	if err := json.Unmarshal(recMine.Body.Bytes(), &out); err != nil || len(out.Envelopes) != 1 {
		t.Fatalf("expected 1 mined envelope, got %+v (err=%v)", out, err)
	}
	if out.Envelopes[0].DecodedAfter["region"] != "US-EAST" {
		t.Fatalf("expected upcasted region='US-EAST', got %+v", out.Envelopes[0].DecodedAfter)
	}
}
