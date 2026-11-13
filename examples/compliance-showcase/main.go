package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/compliance"
)

func buildComplianceShowcaseMux() (http.Handler, *compliance.Engine) {
	eng, _ := compliance.NewEngine("sovereign-clinic")
	eng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "http.intake",
		Kind:             compliance.NodeIngress,
		Name:             "HTTP Intake",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})
	eng.Lineage().RegisterNode(compliance.LineageNode{
		ID:               "store.vault",
		Kind:             compliance.NodeStorageSink,
		Name:             "Encrypted Vault",
		MaxSensitivity:   compliance.SensitivityCriticalPCI,
		EncryptionAtRest: true,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/api/compliance/classify", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rep := compliance.ClassifyPayload(payload)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("/api/compliance/shred", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SubjectID string `json:"subject_id"`
			Reason    string `json:"reason"`
			Actor     string `json:"actor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		cert, err := eng.CryptoShredSubject(req.SubjectID, req.Reason, req.Actor)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cert)
	})
	mux.HandleFunc("/api/compliance/evidence", func(w http.ResponseWriter, r *http.Request) {
		b := eng.GenerateEvidenceBundle()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(b)
	})
	return mux, eng
}

func main() {
	mux, eng := buildComplianceShowcaseMux()
	if os.Getenv("COMPLIANCE_SHOWCASE_DRY_RUN") == "1" {
		b := eng.GenerateEvidenceBundle()
		raw, _ := json.Marshal(b)
		fmt.Println(string(raw))
		return
	}
	_ = http.ListenAndServe("127.0.0.1:0", mux)
}
