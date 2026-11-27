package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/pegger"
)

// PeggerManager exposes primitives/pegger through the MVC application layer.
type PeggerManager struct {
	app           *App
	parses        atomic.Uint64
	lastConsumed  atomic.Int64
}

func (a *App) configurePeggerIntegration() error {
	mgr := &PeggerManager{app: a}
	a.Pegger = mgr

	if a.Router != nil {
		a.Router.Post("/api/pegger/parse", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req pegger.ParseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if len(req.Rules) == 0 {
				req.Rules = pegger.BuildAnBnCnGrammar()
				req.StartRule = "S"
			}
			res, err := pegger.ParsePEG(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.parses.Add(1)
			mgr.lastConsumed.Store(int64(res.ConsumedBytes))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/pegger/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":     "github.com/ericsonweah/rawgo/primitives/pegger",
				"status":        "ready",
				"parses":        mgr.parses.Load(),
				"last_consumed": mgr.lastConsumed.Load(),
			})
		}))
	}
	return nil
}
