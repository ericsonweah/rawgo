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

func (s *Service) registerWave90Routes(rt *router.Router) {
	// =========================================================================
	// 1. Simon (1993) & Hancart (1993) Sparse Minimal-Delay Automaton (/servers, 581st)
	// =========================================================================
	rt.Post("/servers/simonautomaton/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSimonAutomatonCertify(r.Context(), u, RunSimonAutomatonInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Simon-Hancart Sparse Automaton (581st) %s on %s (backArcs=%d, comps=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalBackwardArcs, rec.TotalByteComparisons, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/simonautomaton-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSimonAutomatonProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/simonautomaton-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSimonAutomatonInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSimonAutomatonCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Orlin (1993) Strongly-Polynomial Delta-Scaling & Abundant-Arc (/networking, 582nd)
	// =========================================================================
	rt.Post("/networking/orlinscaling/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgOrlinScalingCertify(r.Context(), u, RunOrlinScalingInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			TopologyName:       r.FormValue("topology_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Orlin Delta-Scaling Min-Cut (582nd) %s on %s (minCut=%d Gbps, abundantMerges=%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.CertifiedMinCutGbps, rec.AbundantArcMerges, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/orlinscaling-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgOrlinScalingProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/orlinscaling-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunOrlinScalingInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgOrlinScalingCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Fraenkel-Simpson (1998) & Ilie (2007) Distinct-Squares (/observability, 583rd)
	// =========================================================================
	rt.Post("/observability/fraenkelsquares/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgFraenkelSquaresScan(r.Context(), u, RunFraenkelSquaresInput{
			OrgID:              orgID,
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Fraenkel-Simpson & Ilie Squares Scanner (583rd) %s on %s (squares=%d, maxRightmost=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalDistinctSquares, rec.MaxRightmostAtAnyPosition)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/fraenkelsquares-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgFraenkelSquaresScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/fraenkelsquares-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunFraenkelSquaresInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgFraenkelSquaresScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Stoer & Bulirsch Neville-Aitken h^2 Quadrature (/billing, 584th)
	// =========================================================================
	rt.Post("/billing/stoerneville/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgStoerNevilleSolve(r.Context(), u, RunStoerNevilleInput{
			OrgID:              orgID,
			PlannerName:        r.FormValue("planner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Stoer-Neville Quadrature Planner (584th) %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedIntegralSpendUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/stoerneville-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgStoerNevillePlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/stoerneville-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunStoerNevilleInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgStoerNevilleSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
