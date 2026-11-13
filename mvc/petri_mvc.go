package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// PetriManager integrates the standalone Place/Transition Petri-Net Formal Verification &
// Model Checking Engine (`primitives/petri`) with `primitives/workflow`.
type PetriManager struct {
	app *App
}

func (a *App) configurePetriIntegration() error {
	mgr := &PetriManager{app: a}
	a.Petri = mgr
	mgr.registerRoutes()
	return nil
}

// VerifyWorkflowTopology verifies a workflow Petri-Net topology using both `primitives/petri`
// and `primitives/workflow`.
func (m *PetriManager) VerifyWorkflowTopology(name string, places []petri.Place, transitions []petri.Transition, invariants []petri.InvariantSpec) (*petri.VerificationReport, *workflow.WorkflowPetriResult) {
	net := petri.NewNet(name)
	wfNet := workflow.NewWorkflowPetriNet(name)
	for _, p := range places {
		net.AddPlace(p.ID, p.InitialTokens, p.Capacity, p.Terminal)
		wfNet.AddPlace(p.ID, p.InitialTokens, p.Terminal)
	}
	for _, tr := range transitions {
		net.AddTransition(tr.ID, tr.Inputs, tr.Outputs, tr.Inhibitors)
		wfNet.AddTransition(tr.ID, tr.Inputs, tr.Outputs)
	}
	return net.Explore(2000, invariants...), wfNet.VerifyStateSpace(2000)
}

func (m *PetriManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/petri/verify", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name        string                `json:"name"`
			Places      []petri.Place         `json:"places"`
			Transitions []petri.Transition    `json:"transitions"`
			Invariants  []petri.InvariantSpec `json:"invariants"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		petriRep, wfRep := m.VerifyWorkflowTopology(req.Name, req.Places, req.Transitions, req.Invariants)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"petri_report":    petriRep,
			"workflow_report": wfRep,
		})
	})

	m.app.Router.Get("/_rawgo/petri/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-petri-net-ltl-model-checker",
			"ready":  true,
		})
	})
}
