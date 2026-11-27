package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// KripkeManager coordinates Explicit-State Kripke Structure Computation Tree Logic (CTL) model checking in MVC.
type KripkeManager struct {
	mu           sync.RWMutex
	checks       int
	lastResult   kripke.ModelCheckResult
	lastWorkflow workflow.WorkflowKripkeCTLReport
}

func (a *App) configureKripkeIntegration() error {
	mgr := &KripkeManager{}
	res, err := kripke.CheckCTLModel(kripke.ModelCheckRequest{
		States: []kripke.State{
			{ID: "n1_n2", Initial: true, Labels: []string{"idle1", "idle2", "fair_sched"}},
			{ID: "t1_n2", Labels: []string{"try1", "idle2", "fair_sched"}},
			{ID: "n1_t2", Labels: []string{"idle1", "try2", "fair_sched"}},
			{ID: "c1_n2", Labels: []string{"crit1", "idle2", "fair_sched"}},
			{ID: "n1_c2", Labels: []string{"idle1", "crit2", "fair_sched"}},
			{ID: "c1_t2", Labels: []string{"crit1", "try2", "fair_sched"}},
			{ID: "t1_c2", Labels: []string{"try1", "crit2", "fair_sched"}},
		},
		Transitions: []kripke.Transition{
			{From: "n1_n2", To: "t1_n2"},
			{From: "n1_n2", To: "n1_t2"},
			{From: "t1_n2", To: "c1_n2"},
			{From: "t1_n2", To: "c1_t2"},
			{From: "n1_t2", To: "n1_c2"},
			{From: "n1_t2", To: "t1_c2"},
			{From: "c1_n2", To: "n1_n2"},
			{From: "n1_c2", To: "n1_n2"},
			{From: "c1_t2", To: "n1_t2"},
			{From: "t1_c2", To: "t1_n2"},
		},
		FairnessAtoms: []string{"fair_sched"},
		Properties: []kripke.NamedProperty{
			{
				Name: "mutual_exclusion_AG_not_both_crit",
				Formula: kripke.CTLFormula{
					Op: "AG",
					Left: &kripke.CTLFormula{
						Op: "NOT",
						Left: &kripke.CTLFormula{
							Op:    "AND",
							Left:  &kripke.CTLFormula{Op: "atom", Atom: "crit1"},
							Right: &kripke.CTLFormula{Op: "atom", Atom: "crit2"},
						},
					},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	mgr.lastResult = res
	mgr.checks = 1
	if wRep, err := workflow.VerifyWorkflowKripkeCTL(
		[]workflow.WorkflowKripkeState{
			{ID: "init", Initial: true, Labels: []string{"pending"}},
			{ID: "validating", Labels: []string{"pending"}},
			{ID: "committed", Labels: []string{"committed", "done"}},
			{ID: "aborted", Labels: []string{"hazard", "done"}},
		},
		[][2]string{
			{"init", "validating"},
			{"validating", "committed"},
			{"validating", "aborted"},
			{"committed", "committed"},
			{"aborted", "aborted"},
		},
		"hazard", "committed", "pending", "done",
	); err == nil {
		mgr.lastWorkflow = wRep
	}
	a.Kripke = mgr

	a.Router.Post("/api/kripke/check", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req kripke.ModelCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := kripke.CheckCTLModel(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.checks++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/kripke/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":        "kripke",
			"checks":           mgr.checks,
			"last_result":      mgr.lastResult,
			"workflow_summary": mgr.lastWorkflow,
		})
	}))

	return nil
}
