package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func (s *Service) registerWave29Routes(rt *router.Router) {
	// =========================================================================
	// 1. Mean-Field Game Fokker-Planck-HJB Autoscaling Solver (/deployments)
	// =========================================================================
	rt.Post("/deployments/meanfield/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgMeanFieldSolve(r.Context(), u, RunMeanFieldSolveInput{
			OrgID:     orgID,
			ServerID:  r.FormValue("server_id"),
			FleetName: r.FormValue("fleet_name"),
			Preset:    r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Mean-Field Game %s on %s (%d iters, L1=%.2e, peak=%.3f, host_agent=%v).",
				rec.Verdict, rec.FleetName, rec.FixedPointIterations, rec.FinalL1Residual, rec.PeakBinConcentration, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/meanfield-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgMeanFieldProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/meanfield-proofs/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunMeanFieldSolveInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgMeanFieldSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Stochastic Network Calculus MGF Delay/Backlog Certifier (/networking)
	// =========================================================================
	rt.Post("/networking/sncbounds/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		delayMS, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("delay_budget_ms")), 64)
		rec, err := s.RunOrgSNCCertify(r.Context(), u, RunSNCCertifyInput{
			OrgID:         orgID,
			ServerID:      r.FormValue("server_id"),
			LinkName:      r.FormValue("link_name"),
			Preset:        r.FormValue("preset"),
			DelayBudgetMS: delayMS,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("SNC MGF Bound %s on %s (θ*=%.4f, P(D>%.1fms)<=%.2e, host_agent=%v).",
				rec.Verdict, rec.LinkName, rec.OptimalThetaStar, rec.DelayBudgetMS, rec.CertifiedDelayBoundEps, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/sncbounds-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSNCBoundsProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/sncbounds-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSNCCertifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSNCCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Factor-Graph Loopy Belief Propagation & Bethe Fault Localizer (/observability)
	// =========================================================================
	rt.Post("/observability/beliefprop/localize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBeliefPropLocalize(r.Context(), u, RunBeliefPropLocalizeInput{
			OrgID:        orgID,
			TopologyName: r.FormValue("topology_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Loopy Belief Propagation %s on %s (suspect=%s P=%.3f, Bethe gap=%.4f).",
				rec.Verdict, rec.TopologyName, rec.TopSuspectService, rec.TopSuspectProb, rec.BetheApproximationGap)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/beliefprop-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBeliefPropScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/beliefprop-scans/localize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBeliefPropLocalizeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBeliefPropLocalize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Rockafellar-Uryasev Coherent CVaR Capacity Planner (/billing)
	// =========================================================================
	rt.Post("/billing/cvares/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCVaROptimize(r.Context(), u, RunCVaROptimizeInput{
			OrgID:         orgID,
			PortfolioName: r.FormValue("portfolio_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Coherent CVaR %s on %s (r*=%.1fu, CVaR95=$%.2f vs cap $%.2f).",
				rec.Verdict, rec.PortfolioName, rec.OptimalReserveUnits, rec.OptimalCVaRCents/100.0, rec.TailBudgetCapCents/100.0)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/cvares-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCVaRCapacityPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/cvares-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCVaROptimizeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCVaROptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
