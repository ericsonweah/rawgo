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

func (s *Service) registerWave96Routes(rt *router.Router) {
	// =========================================================================
	// 1. Commentz-Walter (1979) Reversed-Trie Boyer-Moore (/servers, 605th)
	// =========================================================================
	rt.Post("/servers/commentzwalter/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCommentzWalterCertify(r.Context(), u, RunCommentzWalterInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Commentz-Walter Reversed-Trie Boyer-Moore (605th) %s on %s (nodes=%d, skips=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.ReversedTrieNodes, rec.TotalShiftSkips, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/commentzwalter-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCommentzWalterProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/commentzwalter-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCommentzWalterInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCommentzWalterCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Morton Klein (1967) Primal Negative-Cycle Canceling (/networking, 606th)
	// =========================================================================
	rt.Post("/networking/kleincyclecanceling/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgKleinCycleCancelingCertify(r.Context(), u, RunKleinCycleCancelingInput{
			OrgID:        orgID,
			ServerID:     r.FormValue("server_id"),
			TopologyName: r.FormValue("topology_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Klein Primal Negative-Cycle Canceling (606th) %s on %s ($%d->$%d, cycles=%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.InitialFeasibleCostUSD, rec.MinimumTotalCostUSD, rec.NegativeCyclesCanceled, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/kleincyclecanceling-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKleinCycleCancelingProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/kleincyclecanceling-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKleinCycleCancelingInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKleinCycleCancelingCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Maxime Crochemore (1981) Partition Refinement (/observability, 607th)
	// =========================================================================
	rt.Post("/observability/crochemoreroutine/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCrochemoreRoutineScan(r.Context(), u, RunCrochemoreRoutineInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Crochemore Partition-Refinement (607th) %s on %s (squares=%d, moves=%d).",
				rec.Verdict, rec.ScannerName, rec.PrimitiveSquaresFound, rec.TotalRefinementMoves)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/crochemoreroutine-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCrochemoreRoutineScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/crochemoreroutine-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCrochemoreRoutineInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCrochemoreRoutineScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. David Levin (1973) Nonlinear v-Transformation (/billing, 608th · v100!)
	// =========================================================================
	rt.Post("/billing/levinvtrans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgLevinVTransSolve(r.Context(), u, RunLevinVTransInput{
			OrgID:       orgID,
			PlannerName: r.FormValue("planner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Levin v-Transformation (608th · Schema v100!) %s on %s (v=%0.2f USD, gain=%0.1ex).",
				rec.Verdict, rec.PlannerName, rec.LevinVEstimateUSD, rec.PrecisionGainOverRaw)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/levinvtrans-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgLevinVTransPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/levinvtrans-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunLevinVTransInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgLevinVTransSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Cross-Host Weighted Canary & Coupled Agent Credential Endpoints
	// =========================================================================
	rt.Post("/api/v1/environments/cross-host-canary/step", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureCrossHostCanaryStepInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.ConfigureCrossHostWeightedCanaryStep(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/environments/cross-host-canary/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EvaluateCrossHostCanary5xxInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.EvaluateCrossHostCanaryAndAbortOn5xx(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/servers/coupled-credentials/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CoupledServerCredentialInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.BeginCoupledServerCredentialOverlap(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/servers/coupled-credentials/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID    string `json:"org_id"`
			ServerID string `json:"server_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.FinalizeCoupledServerCredentialRotation(r.Context(), u, body.OrgID, body.ServerID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
}
