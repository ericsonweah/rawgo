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

func (s *Service) registerWave97Routes(rt *router.Router) {
	// =========================================================================
	// 1. Baeza-Yates & Gonnet (1992) Shift-Or / k-Mismatch (/servers, 609th)
	// =========================================================================
	rt.Post("/servers/baezayatesgonnet/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBaezaYatesGonnetCertify(r.Context(), u, RunBaezaYatesGonnetInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Baeza-Yates & Gonnet Shift-Or/Bitap (609th) %s on %s (word_ops=%d, approx=%d, host_agent=%v).",
				rec.Verdict, rec.ScannerName, rec.TotalWordOperations, rec.ApproximateMatches, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/baezayatesgonnet-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBaezaYatesGonnetProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/baezayatesgonnet-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBaezaYatesGonnetInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBaezaYatesGonnetCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Barahona & Tardos (1989) Disjoint Cycle Canceling (/networking, 610th)
	// =========================================================================
	rt.Post("/networking/barahonatardos/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBarahonaTardosCertify(r.Context(), u, RunBarahonaTardosInput{
			OrgID:        orgID,
			ServerID:     r.FormValue("server_id"),
			TopologyName: r.FormValue("topology_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Barahona-Tardos Disjoint Cycle Canceling (610th) %s on %s ($%d->$%d, packings=%d, host_agent=%v).",
				rec.Verdict, rec.TopologyName, rec.InitialFeasibleCostUSD, rec.MinimumTotalCostUSD, rec.DisjointPackingsExecuted, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/barahonatardos-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBarahonaTardosProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/barahonatardos-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBarahonaTardosInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBarahonaTardosCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Main & Lorentz (1984) Maximal-Run Enumerator (/observability, 611th)
	// =========================================================================
	rt.Post("/observability/mainlorentzmax/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgMainLorentzMaxScan(r.Context(), u, RunMainLorentzMaxInput{
			OrgID:       orgID,
			ScannerName: r.FormValue("scanner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Main-Lorentz Maximal Runs (611th) %s on %s (runs=%d, z_comps=%d).",
				rec.Verdict, rec.ScannerName, rec.MaximalRunsFound, rec.TotalZComparisons)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/mainlorentzmax-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgMainLorentzMaxScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/mainlorentzmax-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunMainLorentzMaxInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgMainLorentzMaxScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Drummond-Levin (1972) Rational Accelerator (/billing, 612th · v101)
	// =========================================================================
	rt.Post("/billing/drummondlevin/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgDrummondLevinSolve(r.Context(), u, RunDrummondLevinInput{
			OrgID:       orgID,
			PlannerName: r.FormValue("planner_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Drummond-Levin Rational Accelerator (612th · Schema v101) %s on %s ($%0.2f USD, gain=%0.1ex).",
				rec.Verdict, rec.PlannerName, rec.DrummondEstimateUSD, rec.PrecisionGainOverRaw)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/drummondlevin-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDrummondLevinPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/drummondlevin-plans/solve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDrummondLevinInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDrummondLevinSolve(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 5. Blue/Green Active-Standby Evacuation & Snapshot KEK Overlap Endpoints
	// =========================================================================
	rt.Post("/api/v1/environments/bluegreen-evacuation/configure", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureCrossHostBlueGreenInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.ConfigureCrossHostBlueGreenPool(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/environments/bluegreen-evacuation/switch", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in SwitchCrossHostBlueGreenInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.SwitchCrossHostBlueGreenActiveHost(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/platform/snapshot-kek/init", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			KeyID      string `json:"key_id"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.InitSnapshotKEKRing(r.Context(), u, in.KeyID, in.Passphrase)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/platform/snapshot-kek/rotate-begin", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			NewKeyID      string `json:"new_key_id"`
			NewPassphrase string `json:"new_passphrase"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rep, err := s.BeginSnapshotKEKOverlap(r.Context(), u, in.NewKeyID, in.NewPassphrase)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/platform/snapshot-kek/rewrap", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			SnapshotBase64 string `json:"snapshot_base64"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rawBytes, err := base64.StdEncoding.DecodeString(in.SnapshotBase64)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rewrapped, rep, err := s.RewrapSnapshotWithActiveKEK(r.Context(), u, rawBytes)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"status":          rep,
			"snapshot_base64": base64.StdEncoding.EncodeToString(rewrapped),
		})
	})

	rt.Post("/api/v1/platform/snapshot-kek/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			SnapshotBase64 string `json:"snapshot_base64"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rawBytes, err := base64.StdEncoding.DecodeString(in.SnapshotBase64)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		_, rep, err := s.VerifySnapshotAgainstKEKRing(r.Context(), u, rawBytes)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})

	rt.Post("/api/v1/platform/snapshot-kek/rotate-finalize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rep, err := s.FinalizeSnapshotKEKRotation(r.Context(), u)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
}
