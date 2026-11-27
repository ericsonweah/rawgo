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

func (s *Service) registerWave91Routes(rt *router.Router) {
	// =========================================================================
	// 1. Crochemore-Perrin-Lecroq Two-Way Critical-Factorization (/servers, 585th)
	// =========================================================================
	rt.Post("/servers/crochemorelecroq/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCrochemoreLecroqCertify(r.Context(), u, RunCrochemoreLecroqInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Crochemore-Lecroq Two-Way Automaton (585th) %s on %s (comps=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalByteComparisons, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/crochemorelecroq-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCrochemoreLecroqProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/crochemorelecroq-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCrochemoreLecroqInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCrochemoreLecroqCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Ahuja-Mehlhorn-Orlin-Tarjan Excess-Scaling & Radix-Bucket (/networking, 586th)
	// =========================================================================
	rt.Post("/networking/ahujaorlinradix/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgAhujaOrlinRadixCertify(r.Context(), u, RunAhujaOrlinRadixInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			TopologyName:       r.FormValue("topology_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ahuja-Orlin Excess-Scaling Min-Cut (586th) %s on %s (minCut=%d Gbps, phases=%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.CertifiedMinCutGbps, rec.ScalingPhasesCount, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/ahujaorlinradix-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgAhujaOrlinRadixProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/ahujaorlinradix-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunAhujaOrlinRadixInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgAhujaOrlinRadixCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Bannai et al. (2017) Lyndon-Root Maximal-Runs & MUS (/observability, 587th)
	// =========================================================================
	rt.Post("/observability/bannaitandem/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBannaiTandemScan(r.Context(), u, RunBannaiTandemInput{
			OrgID:              orgID,
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Bannai Lyndon-Runs & MUS Scanner (587th) %s on %s (runs=%d, mus=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalMaximalRuns, rec.TotalMinimalUniqueSpans)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/bannaitandem-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBannaiTandemScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/bannaitandem-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBannaiTandemInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBannaiTandemScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Levin (1973) & Weniger (1989) delta-Transformation (/billing, 588th)
	// =========================================================================
	rt.Post("/billing/levinweniger/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgLevinWenigerSolve(r.Context(), u, RunLevinWenigerInput{
			OrgID:              orgID,
			PlannerName:        r.FormValue("planner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Levin-Weniger FinOps Accelerator (588th) %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedAcceleratedUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/levinweniger-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgLevinWenigerPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/levinweniger-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunLevinWenigerInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgLevinWenigerSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
