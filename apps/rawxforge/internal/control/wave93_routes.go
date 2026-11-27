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

func (s *Service) registerWave93Routes(rt *router.Router) {
	// =========================================================================
	// 1. Crochemore et al. (1994) Turbo-Reverse-Factor DAWG(P^R) (/servers, 593rd)
	// =========================================================================
	rt.Post("/servers/reversefactor/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgReverseFactorCertify(r.Context(), u, RunReverseFactorInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Turbo-Reverse-Factor DAWG(P^R) (593rd) %s on %s (insp=%d/%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalByteInspections, rec.TotalLinearWorstCaseCap, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/reversefactor-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgReverseFactorProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/reversefactor-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunReverseFactorInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgReverseFactorCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Orlin (1993) Strongly Polynomial Min-Cost Flow (/networking, 594th)
	// =========================================================================
	rt.Post("/networking/orlinlinmincost/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgOrlinLinMinCostCertify(r.Context(), u, RunOrlinLinMinCostInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			TopologyName:       r.FormValue("topology_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Orlin Strongly Polynomial Min-Cost Flow (594th) %s on %s (flow=%d Gbps, cost=$%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.RoutedSupplyGbps, rec.MinimumTotalCostUSD, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/orlinlinmincost-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgOrlinLinMinCostProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/orlinlinmincost-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunOrlinLinMinCostInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgOrlinLinMinCostCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Apostolico & Preparata (1983) O(n log n) Leaf Merging (/observability, 595th)
	// =========================================================================
	rt.Post("/observability/apostolicopreparata/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgApostolicoPreparataScan(r.Context(), u, RunApostolicoPreparataInput{
			OrgID:              orgID,
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Apostolico-Preparata Leaf-Merging Scanner (595th) %s on %s (merges=%d, squares=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalSmallToLargeMerges, rec.TotalPrimitiveSquares)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/apostolicopreparata-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgApostolicoPreparataScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/apostolicopreparata-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunApostolicoPreparataInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgApostolicoPreparataScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Ford & Sidi (1987) Recursive psi-Extrapolation (/billing, 596th)
	// =========================================================================
	rt.Post("/billing/fordsidi/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgFordSidiSolve(r.Context(), u, RunFordSidiInput{
			OrgID:              orgID,
			PlannerName:        r.FormValue("planner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ford-Sidi psi-Extrapolation Planner (596th) %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedExtrapolatedUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/fordsidi-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgFordSidiPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/fordsidi-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunFordSidiInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgFordSidiSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Scoped API Token CIDR/Overlap Rotation & Repo Deploy-Key Overlap APIs
	// =========================================================================
	rt.Post("/api/v1/api-tokens/mint-scoped", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in MintScopedAPITokenInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, rawTok, err := s.MintScopedAPITokenWithCIDRs(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"token":     rec,
			"raw_token": rawTok,
		})
	})

	rt.Post("/api/v1/api-tokens/:token_id/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in BeginAPITokenOverlapInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, rawTok, err := s.BeginAPITokenOverlapRotation(r.Context(), u, router.Param(r, "token_id"), in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"rotation":  rep,
			"raw_token": rawTok,
		})
	})

	rt.Post("/api/v1/api-tokens/:token_id/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID         string `json:"org_id"`
			ActiveTokenID string `json:"active_token_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.FinalizeAPITokenRotation(r.Context(), u, body.OrgID, router.Param(r, "token_id"), body.ActiveTokenID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/repos/:repo_id/deploy-key/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in BeginRepoDeployKeyOverlapInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		in.RepoID = router.Param(r, "repo_id")
		rep, err := s.BeginRepoDeployKeyOverlapRotation(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/repos/:repo_id/deploy-key/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		rep, err := s.FinalizeRepoDeployKeyRotation(r.Context(), u, body.OrgID, router.Param(r, "repo_id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
}
