package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ORAMManager integrates primitives/oram (Stefanov Path ORAM, 2-Server PIR, Curtmola SSE) and primitives/store into MVC.
type ORAMManager struct {
	Tree       *oram.PathORAM
	SSE        *oram.SSEIndex
	StoreVault *store.ObliviousStoreVault
}

func (app *App) configureORAMIntegration(secretBytes []byte) error {
	mgr := &ORAMManager{
		Tree: oram.NewPathORAM(4, 4, 32, 32),
		SSE:  oram.NewSSEIndex(),
		StoreVault: store.NewObliviousStoreVault(secretBytes, []string{
			"record-0-alpha",
			"record-1-bravo",
			"record-2-charlie",
		}),
	}
	app.ORAM = mgr

	app.Router.Post("/api/oram/access", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BlockID   int    `json:"block_id"`
			Value     string `json:"value"`
			PIRTarget int    `json:"pir_target"`
			Keyword   string `json:"keyword"`
			DocID     string `json:"doc_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, traceW, err := mgr.Tree.Access(true, req.BlockID, []byte(req.Value))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		readBytes, traceR, err := mgr.Tree.Access(false, req.BlockID, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		end := len(readBytes)
		for end > 0 && readBytes[end-1] == 0 {
			end--
		}

		td := oram.DeriveSSETrapdoor(secretBytes, req.Keyword)
		mgr.SSE.AddEncryptedPosting(td, req.DocID)
		sseHits := mgr.SSE.SearchTrapdoor(td)

		mgr.StoreVault.IndexDocumentKeyword(req.Keyword, req.DocID)
		storePIR := mgr.StoreVault.RetrievePrivateRecordAndSSE(req.PIRTarget, req.Keyword)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"oram_value":   string(readBytes[:end]),
			"write_trace":  traceW,
			"read_trace":   traceR,
			"sse_hits":     sseHits,
			"store_pir":    storePIR,
		})
	}))

	app.Router.Get("/_rawgo/oram/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine": "rawgo-oram",
			"status": "ready",
		})
	}))

	return nil
}
