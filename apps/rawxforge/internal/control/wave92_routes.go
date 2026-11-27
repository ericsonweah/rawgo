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

func (s *Service) registerWave92Routes(rt *router.Router) {
	// =========================================================================
	// 1. Colussi & Hancart Partitioned No-Backup LSM Verifier (/servers, 589th)
	// =========================================================================
	rt.Post("/servers/colussihancart/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgColussiHancartCertify(r.Context(), u, RunColussiHancartInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Colussi-Hancart Partitioned LSM (589th) %s on %s (comps=%d/%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalByteComparisons, rec.TotalWorstCaseComparisonCap, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/colussihancart-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgColussiHancartProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/colussihancart-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunColussiHancartInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgColussiHancartCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Goldberg-Tarjan Cost-Scaling Push-Relabel (/networking, 590th Milestone!)
	// =========================================================================
	rt.Post("/networking/goldbergtarjanradix/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgGoldbergTarjanRadixCertify(r.Context(), u, RunGoldbergTarjanRadixInput{
			OrgID:              orgID,
			ServerID:           r.FormValue("server_id"),
			TopologyName:       r.FormValue("topology_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Goldberg-Tarjan Cost-Scaling (590th Milestone!) %s on %s (flow=%d Gbps, minCost=$%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.RoutedFlowGbps, rec.MinimumTotalCostUSD, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/goldbergtarjanradix-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGoldbergTarjanRadixProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/goldbergtarjanradix-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGoldbergTarjanRadixInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGoldbergTarjanRadixCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Main & Lorentz (1984) O(n log n) Tandem-Repeats & Square-Free (/observability, 591st)
	// =========================================================================
	rt.Post("/observability/mainlorentzsquares/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgMainLorentzSquaresScan(r.Context(), u, RunMainLorentzSquaresInput{
			OrgID:              orgID,
			ScannerName:        r.FormValue("scanner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Main-Lorentz Tandem-Repeats Scanner (591st) %s on %s (blocks=%d, squares=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalRepetitionBlocks, rec.TotalTandemSquares)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/mainlorentzsquares-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgMainLorentzSquaresScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/mainlorentzsquares-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunMainLorentzSquaresInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgMainLorentzSquaresScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Brezinski (1980) General Extrapolation E-Algorithm (/billing, 592nd)
	// =========================================================================
	rt.Post("/billing/brezinskilevin/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBrezinskiLevinSolve(r.Context(), u, RunBrezinskiLevinInput{
			OrgID:              orgID,
			PlannerName:        r.FormValue("planner_name"),
			Preset:             r.FormValue("preset"),
			StrictOracleSwitch: r.FormValue("strict_oracle") == "1",
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Brezinski E-Algorithm FinOps Planner (592nd) %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedExtrapolatedUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/brezinskilevin-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBrezinskiLevinPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/brezinskilevin-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBrezinskiLevinInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBrezinskiLevinSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Dual-Key Webhook HMAC-SHA256 & Scoped Metrics Token Overlap Rotation APIs
	// =========================================================================
	rt.Post("/api/v1/repos/:repo_id/webhook-secret/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in BeginRepoWebhookSecretOverlapInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		in.RepoID = router.Param(r, "repo_id")
		rep, err := s.BeginRepoWebhookSecretOverlapRotation(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/repos/:repo_id/webhook-secret/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
		rep, err := s.FinalizeRepoWebhookSecretRotation(r.Context(), u, body.OrgID, router.Param(r, "repo_id"))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/metrics-tokens/:token_id/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID            string `json:"org_id"`
			ReplacementName  string `json:"replacement_name"`
			GraceTTLSeconds  int    `json:"grace_ttl_seconds"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, rawTok, err := s.BeginMetricsScrapeTokenOverlapRotation(
			r.Context(), u, body.OrgID, router.Param(r, "token_id"), body.ReplacementName, body.GraceTTLSeconds)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"rotation":  rep,
			"raw_token": rawTok,
		})
	})

	rt.Post("/api/v1/metrics-tokens/:token_id/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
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
		rep, err := s.FinalizeMetricsScrapeTokenRotation(
			r.Context(), u, body.OrgID, router.Param(r, "token_id"), body.ActiveTokenID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
}
