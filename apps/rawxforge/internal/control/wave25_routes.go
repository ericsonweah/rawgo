package control

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func (s *Service) registerWave25Routes(rt *router.Router) {
	// =========================================================================
	// 1. Relational Algebra Chase & Conjunctive-Query Equivalence (/projects)
	// =========================================================================
	rt.Post("/projects/relalg/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgRelAlgVerify(r.Context(), u, RunRelAlgVerifyInput{
			OrgID:      orgID,
			PolicyName: r.FormValue("policy_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("RelAlg Chase %s on %s (Q1⊑Q2=%v, Q2⊑Q1=%v, chase steps=%d).",
				rec.Verdict, rec.PolicyName, rec.LegacyContainedInNew, rec.NewContainedInLegacy, rec.ChaseStepsApplied)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", msg, err)
	})

	rt.Get("/api/v1/relalg-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRelAlgProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/relalg-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRelAlgVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRelAlgVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. HJI Differential-Game Reachability Safety Tube (/deployments)
	// =========================================================================
	rt.Post("/deployments/hjireach/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		disturbD, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("adversary_disturb_d")), 64)
		rec, err := s.RunOrgHJIReachVerify(r.Context(), u, RunHJIReachVerifyInput{
			OrgID:             orgID,
			EnvID:             r.FormValue("env_id"),
			ServerID:          r.FormValue("server_id"),
			PolicyName:        r.FormValue("policy_name"),
			Preset:            r.FormValue("preset"),
			AdversaryDisturbD: disturbD,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("HJI Reachability %s on %s (V0=%.4f, safe tube=%.1f%%, host_agent=%v).",
				rec.Verdict, rec.PolicyName, rec.BackwardTubeValueV0, rec.SafeTubeCoveragePct, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/hjireach-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgHJIReachProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/hjireach-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunHJIReachVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgHJIReachVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Rough-Path Chen Signature & Lévy-Area Verifier (/observability)
	// =========================================================================
	rt.Post("/observability/roughpath/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		regCap, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("regime_break_cap")), 64)
		rec, err := s.RunOrgRoughPathScan(r.Context(), u, RunRoughPathScanInput{
			OrgID:          orgID,
			StreamLabel:    r.FormValue("stream_label"),
			Preset:         r.FormValue("preset"),
			RegimeBreakCap: regCap,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Rough-Path Signature %s on %s (||Δlog S||=%.4f, max Lévy=%.4f).",
				rec.Verdict, rec.StreamLabel, rec.LogSignatureL2Distance, rec.MaxLevyAreaDrift)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/roughpath-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRoughPathScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/roughpath-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRoughPathScanInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRoughPathScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. VCG / Groves-Clarke Cloud Capacity Mechanism Verifier (/billing)
	// =========================================================================
	rt.Post("/billing/vcgmech/clear", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgVCGMechClear(r.Context(), u, RunVCGMechClearInput{
			OrgID:        orgID,
			ClearingName: r.FormValue("clearing_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("VCG Mechanism %s on %s (winners=%d, revenue=$%.2f, DSIC=%v).",
				rec.Verdict, rec.ClearingName, rec.WinnersCount, float64(rec.TotalRevenueCents)/100.0, rec.DSICVerified)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/vcgmech-clearings", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgVCGMechClearings(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"clearings": items})
	})

	rt.Post("/api/v1/vcgmech-clearings/clear", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunVCGMechClearInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgVCGMechClear(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
