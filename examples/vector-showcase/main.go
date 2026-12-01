package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/vector"
)

func NewShowcaseHandler() http.Handler {
	idx := vector.NewMemory(vector.Options{
		Dimension:   4,
		Metric:      vector.MetricCosine,
		QuantizeSQ8: true,
	})
	_ = idx.UpsertBatch([]vector.Record{
		{ID: "doc-auth", Vector: []float32{0.95, 0.05, 0, 0}, Metadata: map[string]string{"title": "WebAuthn Passkeys"}},
		{ID: "doc-search", Vector: []float32{0.05, 0.95, 0, 0}, Metadata: map[string]string{"title": "Okapi BM25F Search"}},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("POST /batch", func(w http.ResponseWriter, r *http.Request) {
		var records []vector.Record
		if err := json.NewDecoder(r.Body).Decode(&records); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := idx.UpsertBatch(records); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"upserted": len(records), "stats": idx.Stats()})
	})
	mux.HandleFunc("GET /inspect", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"stats": idx.Stats(), "graph": idx.InspectGraph()})
	})
	mux.HandleFunc("POST /search", func(w http.ResponseWriter, r *http.Request) {
		var req vector.SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hits, err := idx.Search(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"hits": hits, "stats": idx.Stats()})
	})
	return mux
}

func main() {
	addr := "127.0.0.1:8098"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("vector-showcase listening on http://%s\n", addr)
	_ = http.ListenAndServe(addr, NewShowcaseHandler())
}
