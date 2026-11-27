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

func (s *Service) registerWave28Routes(rt *router.Router) {
	// =========================================================================
	// 1. PRISM-Style PCTL Markov Decision Process Verifier (/deployments)
	// =========================================================================
	rt.Post("/deployments/prismmdp/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgPRISMMDPVerify(r.Context(), u, RunPRISMMDPVerifyInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			PolicyName: r.FormValue("policy_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("PRISM PCTL MDP %s on %s (Pmax=%.4f vs %.3f bound, host_agent=%v).",
				rec.Verdict, rec.PolicyName, rec.WorstCasePMaxFail, rec.MaxFailProbBound, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/prismmdp-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPRISMMDPProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/prismmdp-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunPRISMMDPVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgPRISMMDPVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Quantitative Signal Temporal Logic (STL) Robustness Verifier (/observability)
	// =========================================================================
	rt.Post("/observability/stlrobust/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSTLScan(r.Context(), u, RunSTLScanInput{
			OrgID:      orgID,
			StreamName: r.FormValue("stream_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Quantitative STL Robustness %s on %s (ρ=%+.4f at t*=%ds).",
				rec.Verdict, rec.StreamName, rec.RootRobustnessRho, rec.WorstStepSec)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/stlrobust-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSTLScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/stlrobust-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSTLScanInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSTLScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Multivariate Hawkes Self-Exciting Cascade Forecaster (/networking)
	// =========================================================================
	rt.Post("/networking/hawkesproc/analyze", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgHawkesAnalyze(r.Context(), u, RunHawkesAnalyzeInput{
			OrgID:    orgID,
			ServerID: r.FormValue("server_id"),
			MeshName: r.FormValue("mesh_name"),
			Preset:   r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Hawkes Point-Process %s on %s (ρ(Γ)=%.4f, %.2fx amplification, host_agent=%v).",
				rec.Verdict, rec.MeshName, rec.SpectralRadiusRho, rec.CascadeMultiplier, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/hawkes-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgHawkesScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/hawkes-scans/analyze", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunHawkesAnalyzeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgHawkesAnalyze(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Deferred-Acceptance Capacitated Stable Matching Engine (/servers)
	// =========================================================================
	rt.Post("/servers/galeshapley/match", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		hostProp := r.FormValue("host_proposing") == "on" || r.FormValue("host_proposing") == "true"
		rec, err := s.RunOrgGaleShapleyMatch(r.Context(), u, RunGaleShapleyMatchInput{
			OrgID:             orgID,
			ClusterMarketName: r.FormValue("cluster_market_name"),
			Preset:            r.FormValue("preset"),
			HostProposing:     hostProp,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Deferred-Acceptance %s on %s (%s: %d/%d matched, %d blocking pairs).",
				rec.Verdict, rec.ClusterMarketName, rec.ProposingSide, rec.MatchedWorkloadsCount, rec.WorkloadsCount, rec.BlockingPairsCount)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/galeshapley-matches", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGaleShapleyMatches(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"matches": items})
	})

	rt.Post("/api/v1/galeshapley-matches/match", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGaleShapleyMatchInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGaleShapleyMatch(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
