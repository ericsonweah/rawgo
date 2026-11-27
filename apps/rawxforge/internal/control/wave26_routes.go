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

func (s *Service) registerWave26Routes(rt *router.Router) {
	// =========================================================================
	// 1. Asymmetric Byzantine Quorum B^3 Verifier (/servers)
	// =========================================================================
	rt.Post("/servers/byzquorum/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgByzQuorumVerify(r.Context(), u, RunByzQuorumVerifyInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ClusterName: r.FormValue("cluster_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Asymmetric Byzantine Quorum %s on %s (min honest overlap=%d, host_agent=%v).",
				rec.Verdict, rec.ClusterName, rec.MinHonestOverlap, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/byzquorum-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgByzQuorumProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/byzquorum-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunByzQuorumVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgByzQuorumVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. DPOR & Mazurkiewicz Trace Concurrency Verifier (/networking)
	// =========================================================================
	rt.Post("/networking/dpor/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgDPORVerify(r.Context(), u, RunDPORVerifyInput{
			OrgID:        orgID,
			ProtocolName: r.FormValue("protocol_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("DPOR Concurrency %s on %s (%d/%d Mazurkiewicz classes, %.1f%% pruned).",
				rec.Verdict, rec.ProtocolName, rec.MazurkiewiczClasses, rec.NaiveInterleavingsTotal, rec.PruningReductionPct)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/dpor-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDPORProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/dpor-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDPORVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDPORVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Adaptive Online Conformal Prediction SLA Verifier (/observability)
	// =========================================================================
	rt.Post("/observability/conformal/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgConformalScan(r.Context(), u, RunConformalScanInput{
			OrgID:      orgID,
			StreamName: r.FormValue("stream_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Conformal Prediction %s on %s (coverage=%.1f%%, α_T=%.3f).",
				rec.Verdict, rec.StreamName, rec.EmpiricalCoveragePct, rec.FinalAdaptedAlpha)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/conformal-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgConformalScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/conformal-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunConformalScanInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgConformalScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Farkas Lemma / LP-Duality Quota Certifier (/organizations)
	// =========================================================================
	rt.Post("/organizations/farkas/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgFarkasCertify(r.Context(), u, RunFarkasCertifyInput{
			OrgID:      orgID,
			PolicyName: r.FormValue("policy_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Farkas LP-Duality %s on %s (%d simplex pivots, strong duality=%v).",
				rec.Verdict, rec.PolicyName, rec.SimplexPivots, rec.StrongDualityVerified)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/farkas-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgFarkasProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/farkas-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunFarkasCertifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgFarkasCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
