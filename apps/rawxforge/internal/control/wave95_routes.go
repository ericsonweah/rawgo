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

func (s *Service) registerWave95Routes(rt *router.Router) {
	// =========================================================================
	// 1. Wu & Manber (1994) Block-Hash Multi-Pattern (/servers, 601st)
	// =========================================================================
	rt.Post("/servers/wumanber/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgWuManberCertify(r.Context(), u, RunWuManberInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Wu-Manber Block-Hash Multi-Pattern (601st) %s on %s (patterns=%d, skips=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.PatternCount, rec.TotalShiftSkips, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/wumanber-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWuManberProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/wumanber-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunWuManberInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgWuManberCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Minty-Fulkerson (1960/1961) Out-of-Kilter Circulation (/networking, 602nd)
	// =========================================================================
	rt.Post("/networking/outofkilter/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgOutOfKilterCertify(r.Context(), u, RunOutOfKilterInput{
			OrgID:        orgID,
			ServerID:     r.FormValue("server_id"),
			TopologyName: r.FormValue("topology_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Minty-Fulkerson Out-of-Kilter (602nd) %s on %s (K:%d->%d, cost=$%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.InitialTotalKilter, rec.FinalTotalKilter, rec.MinimumTotalCostUSD, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/outofkilter-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgOutOfKilterProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/outofkilter-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunOutOfKilterInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgOutOfKilterCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Apostolico & Breslauer (1996) Witness-Square Detector (/observability, 603rd)
	// =========================================================================
	rt.Post("/observability/apostolicobreslauer/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgApostolicoBreslauerScan(r.Context(), u, RunApostolicoBreslauerInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Apostolico-Breslauer Witness-Square (603rd) %s on %s (lce=%d, squares=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalLCEQueries, rec.TotalPrimitiveSquares)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/apostolicobreslauer-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgApostolicoBreslauerScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/apostolicobreslauer-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunApostolicoBreslauerInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgApostolicoBreslauerScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Overholt (1965) Nonlinear V-Process Accelerator (/billing, 604th)
	// =========================================================================
	rt.Post("/billing/overholtprocess/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgOverholtProcessSolve(r.Context(), u, RunOverholtProcessInput{
			OrgID:       orgID,
			PlannerName: r.FormValue("planner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Overholt V-Process Planner (604th) %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedOverholtLimitUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/overholtprocess-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgOverholtProcessPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/overholtprocess-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunOverholtProcessInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgOverholtProcessSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Builder Ed25519 Trust-Root Re-Sync API (Offline-Host Reconciliation)
	// =========================================================================
	rt.Post("/api/v1/security/builder-keys/reconcile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			OrgID string `json:"org_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.ReconcileOrgBuilderTrustRoots(r.Context(), u, body.OrgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
}
