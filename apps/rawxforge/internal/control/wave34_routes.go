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

func (s *Service) registerWave34Routes(rt *router.Router) {
	// =========================================================================
	// 1. Dantzig-Wolfe Column Generation Packing Optimizer (/servers)
	// =========================================================================
	rt.Post("/servers/dantzigwolfe/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgDantzigWolfeOptimize(r.Context(), u, RunDantzigWolfeInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ClusterName: r.FormValue("cluster_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Dantzig-Wolfe Column Gen %s on %s (z_IP=%d/%d hosts, z_LP=%.2f, saved %d vs FFD, host_agent=%v).",
				rec.Verdict, rec.ClusterName, rec.OptimalIntegerHosts, rec.MaxFleetHosts, rec.LPMasterObjective, rec.HostsSavedVsFFD, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/dantzigwolfe-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDantzigWolfePlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/dantzigwolfe-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDantzigWolfeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDantzigWolfeOptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Aumann Correlated Equilibrium & Swap-Regret Coordinator (/networking)
	// =========================================================================
	rt.Post("/networking/aumanncep/coordinate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgAumannCEPCoordinate(r.Context(), u, RunAumannCEPInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			FabricName: r.FormValue("fabric_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Aumann Correlated Eq %s on %s (corr=%.2fms vs Nash=%.2fms, gain=%.2fms, host_agent=%v).",
				rec.Verdict, rec.FabricName, rec.CorrelatedAvgLatencyMS, rec.UncoordinatedSelfishNashMS, rec.MediationGainMS, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/aumanncep-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgAumannCEPProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/aumanncep-proofs/coordinate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunAumannCEPInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgAumannCEPCoordinate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Fractional Kelly + Doob Supermartingale Spot Allocator (/billing)
	// =========================================================================
	rt.Post("/billing/kellycriterion/allocate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgKellyCriterionAllocate(r.Context(), u, RunKellyCriterionInput{
			OrgID:         orgID,
			PortfolioName: r.FormValue("portfolio_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Fractional Kelly %s on %s (g*=+%.2f%%/epoch, Doob P(W<=80%%)<=%.2f%%).",
				rec.Verdict, rec.PortfolioName, rec.OptimalLogGrowthPct, rec.CertifiedDrawdownProbBoundPct)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/kellycriterion-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKellyCriterionPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/kellycriterion-plans/allocate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKellyCriterionInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKellyCriterionAllocate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Cuturi Entropic Sinkhorn Wasserstein Barycenter (/observability)
	// =========================================================================
	rt.Post("/observability/sinkhornbary/aggregate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSinkhornBaryAggregate(r.Context(), u, RunSinkhornBaryInput{
			OrgID:      orgID,
			MetricName: r.FormValue("metric_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sinkhorn Barycenter %s on %s (mean=%.1fms, P95=%.1f/%.1fms, Frechet RMS=%.2fms).",
				rec.Verdict, rec.MetricName, rec.BarycenterMeanMS, rec.BarycenterP95MS, rec.SLABarycenterP95CapMS, rec.FrechetDispersionRMSMS)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/sinkhornbary-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSinkhornBaryScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/sinkhornbary-scans/aggregate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSinkhornBaryInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSinkhornBaryAggregate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
