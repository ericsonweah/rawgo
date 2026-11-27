package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/schemareg"
)

func buildSchemaRegShowcaseHandler() (http.Handler, *schemareg.SchemaRegistry, *schemareg.CDCLogMiner) {
	reg := schemareg.NewSchemaRegistry(schemareg.CompatFullTransitive)
	migrator := schemareg.NewSchemaMigrator(reg)
	miner := schemareg.NewCDCLogMiner(reg, migrator)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /subjects/{subject}/versions", func(w http.ResponseWriter, r *http.Request) {
		subject := r.PathValue("subject")
		var def schemareg.SchemaDef
		if err := json.NewDecoder(r.Body).Decode(&def); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		entry, err := reg.Register(subject, def)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(entry)
	})

	mux.HandleFunc("POST /cdc/mine", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Route  schemareg.OutboxRoute    `json:"route"`
			Events []schemareg.WALChangeEvent `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Route.Subject != "" {
			miner.RegisterRoute(req.Route)
		}
		envelopes, err := miner.MineBatch(req.Events)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"envelopes":      envelopes,
			"checkpoint_lsn": miner.CheckpointLSN(),
			"dead_letters":   miner.DeadLetters(),
		})
	})

	return mux, reg, miner
}

func main() {
	h, _, _ := buildSchemaRegShowcaseHandler()
	fmt.Println("Schema Registry & CDC Miner Showcase listening on :8096")
	_ = http.ListenAndServe(":8096", h)
}
