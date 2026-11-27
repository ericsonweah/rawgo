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

func (s *Service) registerWave44Routes(rt *router.Router) {
	// =========================================================================
	// 1. Banachiewicz-Cholesky SPD L*L^T & Sylvester Inertia (/servers)
	// =========================================================================
	rt.Post("/servers/cholesky/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCholeskyCertify(r.Context(), u, RunCholeskyInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			MatrixName: r.FormValue("matrix_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Cholesky Inertia %s on %s (inertia=%d+/%d-/%d0, kappa_2=%.2f, host_agent=%v).",
				rec.Verdict, rec.MatrixName, rec.InertiaPositivePlus, rec.InertiaNegativeMinus, rec.InertiaZeroNull, rec.SpectralCondition2, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/cholesky-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCholeskyProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/cholesky-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCholeskyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCholeskyCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Gabow Capacity-Scaling Ford-Fulkerson Max-Flow & Min-Cut (/networking)
	// =========================================================================
	rt.Post("/networking/fordfulkerson/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgFordFulkersonCertify(r.Context(), u, RunFordFulkersonInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			NetworkName: r.FormValue("network_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Gabow Scaling Max-Flow %s on %s (flow=%.1f Gbps = cut=%.1f Gbps, phases=%d, host_agent=%v).",
				rec.Verdict, rec.NetworkName, rec.MaxFlowGbps, rec.MinCutCapacityGbps, rec.ScalingPhasesRun, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/fordfulkerson-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgFordFulkersonProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/fordfulkerson-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunFordFulkersonInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgFordFulkersonCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Levinson-Durbin Toeplitz Yule-Walker & Schur Scanner (/observability)
	// =========================================================================
	rt.Post("/observability/levinson/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgLevinsonScan(r.Context(), u, RunLevinsonInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Levinson-Durbin AR(%d) %s on %s (max |k_m|=%.4f, var_red=%.1f%%, yw_res=%.1e).",
				rec.ModelOrderP, rec.Verdict, rec.ScannerName, rec.MaxReflectionAbs, rec.VarianceReductionPct, rec.YuleWalkerRelativeResidual)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/levinson-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgLevinsonScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/levinson-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunLevinsonInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgLevinsonScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Polyak Step-Size Subgradient Nonsmooth Spend Optimizer (/billing)
	// =========================================================================
	rt.Post("/billing/subgradient/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSubgradientOptimize(r.Context(), u, RunSubgradientInput{
			OrgID:         orgID,
			OptimizerName: r.FormValue("optimizer_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Polyak Subgradient %s on %s (p*=$%.2f/hr, d*=$%.2f/hr, gap=$%.3f, %d active planes).",
				rec.Verdict, rec.OptimizerName, rec.BestPrimalSpendUSD, rec.BestDualLowerBoundUSD, rec.PrimalDualSubgradGapUSD, rec.ActiveCreasePiecesCount)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/subgradient-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSubgradientPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/subgradient-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSubgradientInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSubgradientOptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
