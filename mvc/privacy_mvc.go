package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/faker"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/privacy"
)

// PrivacyManager integrates the standalone Differential Privacy, k-Anonymity, and
// Federated Averaging Engine (`primitives/privacy`) with `primitives/faker`.
type PrivacyManager struct {
	app        *App
	accountant *privacy.BudgetAccountant
	fedAvg     *privacy.FedAvgCoordinator
}

func (a *App) configurePrivacyIntegration() error {
	acc := privacy.NewBudgetAccountant(10.0, 1e-3, 2026)
	mgr := &PrivacyManager{
		app:        a,
		accountant: acc,
		fedAvg:     privacy.NewFedAvgCoordinator(5.0, acc),
	}
	a.Privacy = mgr
	mgr.registerRoutes()
	return nil
}

// Accountant returns the active Differential Privacy BudgetAccountant.
func (m *PrivacyManager) Accountant() *privacy.BudgetAccountant {
	return m.accountant
}

// FedAvg returns the L2-clipped DP Federated Averaging coordinator.
func (m *PrivacyManager) FedAvg() *privacy.FedAvgCoordinator {
	return m.fedAvg
}

// Anonymize enforces k-anonymity and l-diversity on a dataset.
func (m *PrivacyManager) Anonymize(records []map[string]any, cfg privacy.AnonymizeConfig) privacy.AnonymizeReport {
	return privacy.AnonymizeDataset(records, cfg)
}

// SynthesizeCohort generates a differentially private, k-anonymous cohort via `primitives/faker`.
func (m *PrivacyManager) SynthesizeCohort(records []map[string]any, spec faker.DPSyntheticSpec) []map[string]any {
	return faker.SynthesizePrivateCohort(records, spec)
}

func (m *PrivacyManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/privacy/anonymize", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Records []map[string]any        `json:"records"`
			Config  privacy.AnonymizeConfig `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep := m.Anonymize(req.Records, req.Config)
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	m.app.Router.Post("/api/privacy/fedavg", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Updates []privacy.ClientUpdate `json:"updates"`
			Epsilon float64                `json:"epsilon"`
			Delta   float64                `json:"delta"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := m.fedAvg.AggregateRound(req.Updates, req.Epsilon, req.Delta)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	m.app.Router.Get("/_rawgo/privacy/status", func(w http.ResponseWriter, r *http.Request) {
		eps, delta := m.accountant.Remaining()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":            "rawgo-differential-privacy-fedavg",
			"remaining_epsilon": eps,
			"remaining_delta":   delta,
			"audit_entries":     len(m.accountant.History()),
		})
	})
}
