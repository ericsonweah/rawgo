package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func (s *Service) registerWave40Routes(rt *router.Router) {
	// =========================================================================
	// 1. Floyd-Warshall-Kleene All-Pairs Tropical Closure (/networking)
	// =========================================================================
	rt.Post("/networking/floydwarshall/compute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgFloydWarshallClosure(r.Context(), u, RunFloydWarshallInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ClosureName: r.FormValue("closure_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Floyd-Warshall %s on %s (diameter=%.1fms/%.1fms, D_ii=%.2fms, host_agent=%v).",
				rec.Verdict, rec.ClosureName, rec.NetworkDiameterMS, rec.DiameterBudgetMS, rec.MinDiagonalTraceMS, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/floydwarshall-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgFloydWarshallProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/floydwarshall-proofs/compute", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunFloydWarshallInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgFloydWarshallClosure(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Boruvka-Sollin Parallel Minimum-Spanning Broadcast Forest (/servers)
	// =========================================================================
	rt.Post("/servers/boruvka/synthesize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBoruvkaSynthesize(r.Context(), u, RunBoruvkaInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			ForestName: r.FormValue("forest_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Boruvka MST %s on %s (cost=%.1fus/%.1fus, rounds=%d, bridges=%d, host_agent=%v).",
				rec.Verdict, rec.ForestName, rec.TotalMSTCostMicros, rec.CostBudgetMicros, rec.BoruvkaRounds, rec.BridgeEdgesCount, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/boruvka-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBoruvkaProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/boruvka-proofs/synthesize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBoruvkaInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBoruvkaSynthesize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Sinkhorn-Knopp Entropic Optimal Transport Traffic Balancer (/deployments)
	// =========================================================================
	rt.Post("/deployments/sinkhornknopp/balance", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSinkhornKnoppBalance(r.Context(), u, RunSinkhornKnoppInput{
			OrgID:        orgID,
			BalancerName: r.FormValue("balancer_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sinkhorn-Knopp %s on %s (E[C]=%.2fms/%.2fms, sweeps=%d, L1=%.1e).",
				rec.Verdict, rec.BalancerName, rec.ExpectedTransportMS, rec.TransportCostCapMS, rec.ScalingSweepsRun, rec.MarginalL1Error)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/sinkhornknopp-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSinkhornKnoppPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/sinkhornknopp-plans/balance", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSinkhornKnoppInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSinkhornKnoppBalance(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Gomory-Chvatal Fractional Cutting-Plane Integer Quota Solver (/billing)
	// =========================================================================
	rt.Post("/billing/gomorycut/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgGomoryCutSolve(r.Context(), u, RunGomoryCutInput{
			OrgID:      orgID,
			SolverName: r.FormValue("solver_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Gomory Cut %s on %s (IP=$%.2f/hr, LP=$%.2f/hr, cuts=%d, pivots=%d).",
				rec.Verdict, rec.SolverName, rec.IntegralOptimumCostUSD, rec.LPRelaxationCostUSD, rec.GomoryCutsAdded, rec.DualSimplexPivots)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/gomorycut-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGomoryCutPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/gomorycut-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGomoryCutInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGomoryCutSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
