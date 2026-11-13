package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/analytics"
)

func NewShowcaseHandler() http.Handler {
	eng := analytics.NewEngine()
	_, _ = eng.DefineRollup(analytics.RollupDefinition{
		Name:    "revenue_by_region_hour",
		Table:   "orders",
		GroupBy: []string{"region"},
		TimeBucket: &analytics.TimeBucketSpec{
			Column:   "created_at",
			Interval: "hour",
			Alias:    "hour",
		},
		Aggregates: []analytics.AggSpec{
			{Function: analytics.AggCount, Alias: "orders"},
			{Function: analytics.AggSum, Column: "amount", Alias: "revenue"},
			{Function: analytics.AggAvg, Column: "amount", Alias: "aov"},
		},
	})

	_, _ = eng.InsertBatch("orders", []map[string]any{
		{"id": "o-1", "region": "us-east", "amount": 120.0, "created_at": "2026-07-01T10:05:00Z"},
		{"id": "o-2", "region": "us-east", "amount": 180.0, "created_at": "2026-07-01T10:25:00Z"},
		{"id": "o-3", "region": "eu-west", "amount": 250.0, "created_at": "2026-07-01T10:40:00Z"},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(eng.Stats())
	})
	mux.HandleFunc("POST /ingest", func(w http.ResponseWriter, r *http.Request) {
		var ev analytics.CDCEvent
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := eng.ApplyCDC(ev); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "stats": eng.Stats()})
	})
	mux.HandleFunc("POST /query", func(w http.ResponseWriter, r *http.Request) {
		var req analytics.QueryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := eng.Query(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("POST /rollup/query", func(w http.ResponseWriter, r *http.Request) {
		var req analytics.QueryRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		res, err := eng.QueryRollup("revenue_by_region_hour", req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})
	return mux
}

func main() {
	addr := "127.0.0.1:8099"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("analytics-showcase listening on http://%s\n", addr)
	_ = http.ListenAndServe(addr, NewShowcaseHandler())
}
