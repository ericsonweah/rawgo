package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
)

// BeliefManager exposes Dempster-Shafer evidence fusion and Smets pignistic transforms in MVC.
type BeliefManager struct {
	mu          sync.RWMutex
	fusionsRun  int
	lastOutcome belief.FusionResult
}

func (a *App) configureBeliefIntegration() error {
	mgr := &BeliefManager{}
	res, err := belief.FuseEvidence(belief.FusionRequest{
		Frame: []string{"hardware_fault", "network_partition", "software_bug"},
		Rule:  "dempster",
		Sources: [][]belief.FocalSet{
			{
				{Elements: []string{"hardware_fault", "network_partition"}, Mass: 0.55},
				{Elements: []string{"hardware_fault"}, Mass: 0.30},
				{Elements: []string{"hardware_fault", "network_partition", "software_bug"}, Mass: 0.15},
			},
			{
				{Elements: []string{"hardware_fault"}, Mass: 0.50},
				{Elements: []string{"network_partition", "software_bug"}, Mass: 0.30},
				{Elements: []string{"hardware_fault", "network_partition", "software_bug"}, Mass: 0.20},
			},
		},
	})
	if err != nil {
		return err
	}
	mgr.fusionsRun = 1
	mgr.lastOutcome = res
	a.Belief = mgr

	a.Router.Post("/api/belief/fuse", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req belief.FusionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := belief.FuseEvidence(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.fusionsRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/belief/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.fusionsRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		aiRep, _ := ai.FuseMultiAgentEvidenceDempster(
			3,
			[]ai.AgentEvidenceFocalSet{{Mask: 0b011, Mass: 0.6}, {Mask: 0b001, Mass: 0.3}, {Mask: 0b111, Mass: 0.1}},
			[]ai.AgentEvidenceFocalSet{{Mask: 0b001, Mass: 0.5}, {Mask: 0b110, Mass: 0.3}, {Mask: 0b111, Mass: 0.2}},
		)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":   "belief",
			"fusions_run": runs,
			"last_fusion": last,
			"ai_bridge":   aiRep,
		})
	}))

	return nil
}
