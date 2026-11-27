package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/gaussquad"
)

// GaussQuadManager exposes Golub-Welsch Jacobi-Matrix Orthogonal Polynomial Gaussian Quadrature
// (Legendre, Chebyshev, Laguerre, Hermite, Jacobi) and Adaptive Gauss-Kronrod G7-K15 to RawGo MVC.
type GaussQuadManager struct {
	rulesBuilt atomic.Uint64
	lastOrderN atomic.Int64
}

func (a *App) configureGaussQuadIntegration() error {
	m := &GaussQuadManager{}
	a.GaussQuad = m

	a.Router.Post("/api/gaussquad/rule", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var spec gaussquad.RuleSpec
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if spec.OrderN == 0 {
			spec = gaussquad.RuleSpec{Family: gaussquad.FamilyLegendre, OrderN: 8}
		}
		if spec.Family == "" {
			spec.Family = gaussquad.FamilyLegendre
		}
		var rule gaussquad.QuadratureRule
		var ruleErr error
		execErr := a.ExecuteCPUBounded(r.Context(), func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			rule, ruleErr = gaussquad.BuildGolubWelschRule(spec)
			return nil
		})
		if execErr != nil {
			writeCPUExecutionError(w, execErr)
			return
		}
		if ruleErr != nil {
			http.Error(w, ruleErr.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.rulesBuilt.Add(1)
		m.lastOrderN.Store(int64(rule.OrderN))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rule)
	}))

	a.Router.Get("/_rawgo/gaussquad/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fam, errF := gaussquad.BuildGolubWelschOrthogonalFamiliesBenchmark()
		adp, errA := gaussquad.BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                                "github.com/ericsonweah/rawgo/primitives/gaussquad",
			"rules_built":                              m.rulesBuilt.Load(),
			"last_order_n":                             m.lastOrderN.Load(),
			"positive_weights_sorted_nodes_verified":   errF == nil && fam.PositiveWeightsAndSortedNodesVerified,
			"exact_polynomial_2n_minus_1_verified":     errF == nil && fam.ExactPolynomialDegree2NMinus1Verified,
			"orthogonality_gram_identity_verified":     errF == nil && fam.OrthogonalityGramIdentityVerified,
			"kronrod_adaptive_tolerance_verified":      errA == nil && adp.KronrodAdaptiveToleranceVerified,
		})
	}))
	return nil
}
