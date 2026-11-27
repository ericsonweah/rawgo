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

func (s *Service) registerWave51Routes(rt *router.Router) {
	// =========================================================================
	// 1. Tarjan's Offline Union-Find O((V + Q) alpha(V)) LCA (/servers)
	// =========================================================================
	rt.Post("/servers/tarjanlca/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgTarjanLCACertify(r.Context(), u, RunTarjanLCAInput{
			OrgID:    orgID,
			ServerID: r.FormValue("server_id"),
			TreeName: r.FormValue("tree_name"),
			Preset:   r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Tarjan Offline LCA %s on %s (queries=%d, unions=%d, blast=%d/%d, host_agent=%v).",
				rec.Verdict, rec.TreeName, rec.QueriesCount, rec.UnionByRankMerges, rec.MaxQueriedBlastNodes, rec.MaxBlastCapNodes, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/tarjanlca-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTarjanLCAProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/tarjanlca-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTarjanLCAInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTarjanLCACertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Kirkpatrick-Seidel O(n log h) Marriage-Before-Conquest (/networking)
	// =========================================================================
	rt.Post("/networking/kirkpatrickseidel/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgKirkpatrickSeidelCertify(r.Context(), u, RunKirkpatrickSeidelInput{
			OrgID:     orgID,
			ServerID:  r.FormValue("server_id"),
			CloudName: r.FormValue("cloud_name"),
			Preset:    r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Kirkpatrick-Seidel Bridge Hull %s on %s (h=%d/%d, bridges=%d+%d, pruned=%d, host_agent=%v).",
				rec.Verdict, rec.CloudName, rec.HullVerticesH, rec.TotalSamplesN, rec.UpperBridgesCount, rec.LowerBridgesCount, rec.PrunedBridgePointsCount, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/kirkpatrickseidel-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKirkpatrickSeidelProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/kirkpatrickseidel-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKirkpatrickSeidelInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKirkpatrickSeidelCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Sonneveld-van Gijzen Induced Dimension Reduction IDR(s) (/observability)
	// =========================================================================
	rt.Post("/observability/idrs/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgIDRSScan(r.Context(), u, RunIDRSInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sonneveld IDR(s=%d) %s on %s (A=%d, A^T=%d, subspaces=%d, rel_res=%.2e).",
				rec.ShadowDimensionS, rec.Verdict, rec.ScannerName, rec.ForwardMatVecsA, rec.AdjointMatVecsAT, rec.SonneveldSubspacesEntered, rec.RelativeResidualNorm2)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/idrs-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgIDRSScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/idrs-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunIDRSInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgIDRSScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Ridders' Exponential-Factor False-Position Tariff Optimizer (/billing)
	// =========================================================================
	rt.Post("/billing/ridderroot/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgRidderRootSolve(r.Context(), u, RunRidderRootInput{
			OrgID:      orgID,
			SolverName: r.FormValue("solver_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ridders Exponential %s on %s (spend=$%.2f/hr, evals=%d vs %d Regula Falsi).",
				rec.Verdict, rec.SolverName, rec.TotalEquilibriumSpendUSD, rec.TotalRidderEvaluations, rec.TotalRegulaFalsiEvals)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/ridderroot-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRidderRootPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/ridderroot-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRidderRootInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRidderRootSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
