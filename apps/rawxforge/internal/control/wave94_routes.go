package control

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func (s *Service) registerWave94Routes(rt *router.Router) {
	// =========================================================================
	// 1. Allauzen, Crochemore & Raffinot (1999/2001) BOM (/servers, 597th)
	// =========================================================================
	rt.Post("/servers/allauzenraffinot/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgAllauzenRaffinotCertify(r.Context(), u, RunAllauzenRaffinotInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Allauzen-Crochemore-Raffinot BOM (597th) %s on %s (states=%d, trans=%d/%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalOracleStates, rec.TotalOracleTransitions, rec.TotalTransitionLinearCap, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/allauzenraffinot-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgAllauzenRaffinotProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/allauzenraffinot-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunAllauzenRaffinotInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgAllauzenRaffinotCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Tardos (1985) Strongly Polynomial Min-Cost Circulation (/networking, 598th)
	// =========================================================================
	rt.Post("/networking/tardosmincost/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgTardosMinCostCertify(r.Context(), u, RunTardosMinCostInput{
			OrgID:        orgID,
			ServerID:     r.FormValue("server_id"),
			TopologyName: r.FormValue("topology_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Tardos Strongly Polynomial Circulation (598th) %s on %s (flow=%d Gbps, cost=$%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.RoutedSupplyGbps, rec.MinimumTotalCostUSD, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/tardosmincost-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTardosMinCostProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/tardosmincost-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTardosMinCostInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTardosMinCostCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Stoye & Gusfield (2002) BTR + Left-Rotation (/observability, 599th)
	// =========================================================================
	rt.Post("/observability/stoyegusfield/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgStoyeGusfieldScan(r.Context(), u, RunStoyeGusfieldInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Stoye-Gusfield BTR + Left-Rotation (599th) %s on %s (seeds=%d, total_tandems=%d).",
				rec.Verdict, rec.ScannerName, rec.TotalBranchingSeeds, rec.TotalTandemRepeats)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/stoyegusfield-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgStoyeGusfieldScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/stoyegusfield-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunStoyeGusfieldInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgStoyeGusfieldScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Brezinski (1971) Theta-Algorithm — 600th Milestone!! (/billing, 600th)
	// =========================================================================
	rt.Post("/billing/brezinskitheta/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBrezinskiThetaSolve(r.Context(), u, RunBrezinskiThetaInput{
			OrgID:       orgID,
			PlannerName: r.FormValue("planner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("600th Milestone! Brezinski Theta Planner %s on %s (spend=$%.2f/$%.2f).",
				rec.Verdict, rec.PlannerName, rec.ProjectedThetaLimitUSD, rec.WindowBudgetCapUSD)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/brezinskitheta-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBrezinskiThetaPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/brezinskitheta-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBrezinskiThetaInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBrezinskiThetaSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Platform-Admin Encrypted `.rfdr` Snapshot Export & Cross-Key Re-Wrap APIs
	// =========================================================================
	rt.Post("/api/v1/platform/snapshots/export", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var body struct {
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		outerBytes, outerSHA, err := s.ExportControlPlaneSnapshot(r.Context(), u, body.Passphrase)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"outer_sha256": outerSHA,
			"size_bytes":   len(outerBytes),
			"rfdr_base64":  base64.StdEncoding.EncodeToString(outerBytes),
		})
	})

	rt.Post("/api/v1/platform/snapshots/rewrap", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		if !u.IsPlatformAdmin {
			writeAPIError(w, http.StatusForbidden, ErrInsufficientRole)
			return
		}
		var body struct {
			RFDRBase64    string `json:"rfdr_base64"`
			OldPassphrase string `json:"old_passphrase"`
			NewPassphrase string `json:"new_passphrase"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rawRFDR, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.RFDRBase64))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rewrappedBytes, rep, err := RewrapControlPlaneSnapshotPassphrase(rawRFDR, body.OldPassphrase, body.NewPassphrase)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		s.RecordAudit(r.Context(), "platform", u.UserID, u.Email, "platform", "snapshot", "platform.snapshot_rewrap", "allow",
			fmt.Sprintf("rewrapped .rfdr snapshot envelope gen %d -> %d (inner_sha=%s)", rep.PreviousGeneration, rep.NewGeneration, rep.InnerSHA256[:12]))
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"report":      rep,
			"rfdr_base64": base64.StdEncoding.EncodeToString(rewrappedBytes),
		})
	})
}
