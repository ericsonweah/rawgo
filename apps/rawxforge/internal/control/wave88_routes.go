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

func (s *Service) registerWave88Routes(rt *router.Router) {
	// =========================================================================
	// 1. Gąsieniec-Plandowski-Rytter & Galil-Seiferas Scanner (/servers, 573rd)
	// =========================================================================
	rt.Post("/servers/gasieniecgalil/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgGasieniecGalilCertify(r.Context(), u, RunGasieniecGalilInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Gąsieniec-Galil k-Period Scanner (573rd) %s on %s (comps=%d, witnessRejects=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalByteComparisons, rec.TotalWitnessFastRejects, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/gasieniecgalil-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGasieniecGalilProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/gasieniecgalil-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGasieniecGalilInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGasieniecGalilCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Goldberg & Rao (1998) Binary-Length Blocking Flow (/networking, 574th)
	// =========================================================================
	rt.Post("/networking/goldbergblocking/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgGoldbergBlockingCertify(r.Context(), u, RunGoldbergBlockingInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			TopologyName:       r.FormValue("topology_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Goldberg-Rao Binary-Length Blocking Flow (574th) %s on %s (minCut=%d Gbps, zeroSCCs=%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.CertifiedMinCutGbps, rec.ContractedZeroLengthSCCs, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/goldbergblocking-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGoldbergBlockingProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/goldbergblocking-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGoldbergBlockingInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGoldbergBlockingCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Radoszewski & Rytter Cubic-Runs & Internal Periodicity (/observability, 575th)
	// =========================================================================
	rt.Post("/observability/radoszewskiruns/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgRadoszewskiRunsScan(r.Context(), u, RunRadoszewskiRunsInput{
			OrgID:              orgID,
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Radoszewski-Rytter Cubic-Runs (575th) %s on %s (cubics=%d, runs=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalCubicRuns, rec.TotalMaximalRuns)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/radoszewskiruns-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRadoszewskiRunsScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/radoszewskiruns-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRadoszewskiRunsInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRadoszewskiRunsScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Brezinski-Wynn Samelson Coupled Vector Epsilon (/billing, 576th)
	// =========================================================================
	rt.Post("/billing/brezinskiepsilon/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBrezinskiEpsilonSolve(r.Context(), u, RunBrezinskiEpsilonInput{
			OrgID:              orgID,
			PlannerName:        r.FormValue("planner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Brezinski-Wynn Coupled Vector Epsilon (576th) %s on %s (vecSpend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedMonthlySpendUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/brezinskiepsilon-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBrezinskiEpsilonPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/brezinskiepsilon-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBrezinskiEpsilonInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBrezinskiEpsilonSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
