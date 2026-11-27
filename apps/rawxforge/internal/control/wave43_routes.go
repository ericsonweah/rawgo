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

func (s *Service) registerWave43Routes(rt *router.Router) {
	// =========================================================================
	// 1. Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling (/servers)
	// =========================================================================
	rt.Post("/servers/simplex/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSimplexCertify(r.Context(), u, RunSimplexInput{
			OrgID:         orgID,
			ServerID:      r.FormValue("server_id"),
			PlacementName: r.FormValue("placement_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Simplex Placement %s on %s (status=%s, p*=$%.2f/$%.2f/hr, pivots=%d, host_agent=%v).",
				rec.Verdict, rec.PlacementName, rec.Status, rec.PrimalObjectiveUSD, rec.HourlyBudgetCapUSD, rec.TotalBlandPivots, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/simplex-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSimplexProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/simplex-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSimplexInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSimplexCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Brin-Page Power-Iteration & Perron-Frobenius Centrality (/networking)
	// =========================================================================
	rt.Post("/networking/pagerank/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		alphaVal := 0.0
		if rawAlpha := strings.TrimSpace(r.FormValue("damping_alpha_pct")); rawAlpha != "" {
			if pct, pErr := strconv.ParseFloat(rawAlpha, 64); pErr == nil && pct >= 50 && pct <= 98 {
				alphaVal = pct / 100.0
			}
		}
		rec, err := s.RunOrgPageRankAudit(r.Context(), u, RunPageRankInput{
			OrgID:        orgID,
			ServerID:     r.FormValue("server_id"),
			MeshName:     r.FormValue("mesh_name"),
			Preset:       r.FormValue("preset"),
			DampingAlpha: alphaVal,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("PageRank Centrality %s on %s (hub=%s %.1f%%/%.1f%%, gap=%.3f, host_agent=%v).",
				rec.Verdict, rec.MeshName, rec.DominantHubService, rec.MaxNodeCentralityPct, rec.MaxNodeCentralityCapPct, rec.SpectralGap, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/pagerank-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPageRankProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/pagerank-proofs/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunPageRankInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgPageRankAudit(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Householder Rank-Revealing QR Orthogonal Sensor Regression (/observability)
	// =========================================================================
	rt.Post("/observability/qrhouseholder/factorize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgQRHouseholderFactorize(r.Context(), u, RunQRHouseholderInput{
			OrgID:        orgID,
			AnalyzerName: r.FormValue("analyzer_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Householder RRQR %s on %s (rank=%d/%d, pruned=%d, cond2=%.2f, rel_res=%.4f).",
				rec.Verdict, rec.AnalyzerName, rec.NumericalRankR, rec.SensorsN, rec.PrunedCollinearSensors, rec.ActiveSubmatrixCond2, rec.RelativeFitResidual)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/qrhouseholder-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgQRHouseholderScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/qrhouseholder-scans/factorize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunQRHouseholderInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgQRHouseholderFactorize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Nelder-Mead Derivative-Free Polytope Autoscaler & Spend Tuner (/billing)
	// =========================================================================
	rt.Post("/billing/neldermead/tune", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgNelderMeadTune(r.Context(), u, RunNelderMeadInput{
			OrgID:     orgID,
			TunerName: r.FormValue("tuner_name"),
			Preset:    r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Nelder-Mead Tuner %s on %s (spend=$%.2f/$%.2f/hr, P99=%.2fms/%.1fms, evals=%d).",
				rec.Verdict, rec.TunerName, rec.TotalHourlySpendUSD, rec.HourlyBudgetCapUSD, rec.AchievedP99LatencyMS, rec.LatencySLACapMS, rec.FunctionEvaluations)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/neldermead-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgNelderMeadPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/neldermead-plans/tune", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunNelderMeadInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgNelderMeadTune(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
