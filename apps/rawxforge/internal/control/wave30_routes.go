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

func (s *Service) registerWave30Routes(rt *router.Router) {
	// =========================================================================
	// 1. Zonotope Minkowski Reachability Verifier (/servers)
	// =========================================================================
	rt.Post("/servers/zonotope/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgZonotopeVerify(r.Context(), u, RunZonotopeVerifyInput{
			OrgID:           orgID,
			ServerID:        r.FormValue("server_id"),
			HostProfileName: r.FormValue("host_profile_name"),
			Preset:          r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Zonotope Reachability %s on %s (min margin=%+.4f on %s, host_agent=%v).",
				rec.Verdict, rec.HostProfileName, rec.MinSafetyMargin, rec.WorstGuardLabel, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/zonotope-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgZonotopeProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/zonotope-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunZonotopeVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgZonotopeVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. POMDP Point-Based Belief-Simplex Canary Planner (/deployments)
	// =========================================================================
	rt.Post("/deployments/pomdp/plan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgPOMDPPlan(r.Context(), u, RunPOMDPPlanInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			RolloutName: r.FormValue("rollout_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("POMDP Canary %s on %s (action=%s, P(Healthy)=%.3f, V*=%.2f, host_agent=%v).",
				rec.Verdict, rec.RolloutName, rec.OptimalAction, rec.PosteriorHealthyProb, rec.OptimalExpectedValueV, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/pomdp-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPOMDPPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/pomdp-plans/plan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunPOMDPPlanInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgPOMDPPlan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Wasserstein Distributionally Robust Optimization Gate (/billing)
	// =========================================================================
	rt.Post("/billing/wassersteindro/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgWassersteinDRO(r.Context(), u, RunWassersteinDROInput{
			OrgID:         orgID,
			PortfolioName: r.FormValue("portfolio_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Wasserstein DRO %s on %s (x*=%.1fu, W_1<=%.1f, worst-case=$%.2f vs cap $%.2f).",
				rec.Verdict, rec.PortfolioName, rec.OptimalDROReserveUnits, rec.WassersteinRadiusEps, rec.WorstCaseDROCostCents/100.0, rec.BudgetCapCents/100.0)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/wassersteindro-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWassersteinDROPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/wassersteindro-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunWassersteinDROInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgWassersteinDRO(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Monotone Submodular Lazy-Greedy Sensor Placement (/observability)
	// =========================================================================
	rt.Post("/observability/submodular/place", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSubmodularPlace(r.Context(), u, RunSubmodularPlaceInput{
			OrgID:            orgID,
			MeshTopologyName: r.FormValue("mesh_topology_name"),
			Preset:           r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Submodular Sensor Placement %s on %s (k=%d, %.1f%% coverage, %d lazy skips).",
				rec.Verdict, rec.MeshTopologyName, rec.BudgetK, rec.AchievedCoveragePct, rec.LazyEvaluationsSkipped)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/submodular-placements", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSubmodularPlacements(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"placements": items})
	})

	rt.Post("/api/v1/submodular-placements/place", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSubmodularPlaceInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSubmodularPlace(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
