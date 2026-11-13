package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/disruptor"
)

func TestDisruptorShowcaseEndToEnd(t *testing.T) {
	h, eng, err := buildDisruptorShowcaseHandler()
	if err != nil {
		t.Fatalf("buildDisruptorShowcaseHandler: %v", err)
	}

	// Place resting ask order
	askBody, _ := json.Marshal(disruptor.OrderCommand{
		OrderID:      "ask-100",
		AccountID:    "mm-1",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideSell,
		Type:         disruptor.OrderLimit,
		PriceTicks:   50000,
		QuantityLots: 10,
	})
	req1 := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewReader(askBody))
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST /orders ask status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	// Place crossing buy order for 4 lots
	buyBody, _ := json.Marshal(disruptor.OrderCommand{
		OrderID:      "buy-100",
		AccountID:    "taker-1",
		Symbol:       "BTC-USD",
		Side:         disruptor.SideBuy,
		Type:         disruptor.OrderLimit,
		PriceTicks:   50100,
		QuantityLots: 4,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/orders", bytes.NewReader(buyBody))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /orders buy status=%d", rec2.Code)
	}
	if len(eng.Fills) != 1 || eng.Fills[0].QuantityLots != 4 || eng.Fills[0].PriceTicks != 50000 {
		t.Fatalf("expected 1 fill of 4 lots @ 50000, got %+v", eng.Fills)
	}

	// Inspect L2 book
	reqBook := httptest.NewRequest(http.MethodGet, "/book", nil)
	recBook := httptest.NewRecorder()
	h.ServeHTTP(recBook, reqBook)
	if recBook.Code != http.StatusOK {
		t.Fatalf("GET /book status=%d", recBook.Code)
	}
}
