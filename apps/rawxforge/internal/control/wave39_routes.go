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

func (s *Service) registerWave39Routes(rt *router.Router) {
	// =========================================================================
	// 1. Bellman-Ford-Tarjan Negative-Cycle & Arbitrage Detector (/networking)
	// =========================================================================
	rt.Post("/networking/bellmanford/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBellmanFordDetect(r.Context(), u, RunBellmanFordInput{
			OrgID:    orgID,
			ServerID: r.FormValue("server_id"),
			MeshName: r.FormValue("mesh_name"),
			Preset:   r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Bellman-Ford %s on %s (path=%.1fms/%.1fms, Karp mean=%.2fms/hop, host_agent=%v).",
				rec.Verdict, rec.MeshName, rec.ShortestPathMS, rec.SLALatencyBudgetMS, rec.KarpMinMeanCycleMS, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/bellmanford-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBellmanFordProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/bellmanford-proofs/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBellmanFordInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBellmanFordDetect(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Tarjan O(V+E) SCC & 2-SAT Dependency Condenser (/deployments)
	// =========================================================================
	rt.Post("/deployments/tarjanscc/condense", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgTarjanSCCCondense(r.Context(), u, RunTarjanSCCInput{
			OrgID:     orgID,
			ServerID:  r.FormValue("server_id"),
			GraphName: r.FormValue("graph_name"),
			Preset:    r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Tarjan SCC & 2-SAT %s on %s (%d SCCs, %d waves, max_scc=%d, 2-SAT=%v, host_agent=%v).",
				rec.Verdict, rec.GraphName, rec.SCCCount, rec.RolloutWavesCount, rec.MaxSCCSize, rec.TwoSATSatisfiable, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/tarjanscc-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgTarjanSCCProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/tarjanscc-proofs/condense", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunTarjanSCCInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgTarjanSCCCondense(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Khachiyan-Shor Volume-Shrinking Ellipsoid Certifier (/servers)
	// =========================================================================
	rt.Post("/servers/ellipsoid/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgEllipsoidCertify(r.Context(), u, RunEllipsoidInput{
			OrgID:        orgID,
			EnvelopeName: r.FormValue("envelope_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Ellipsoid Feasibility %s on %s (r*=%.2f, shrink=10^-%.1f, iters=%d).",
				rec.Verdict, rec.EnvelopeName, rec.ChebyshevSafetyRadius, rec.Log10VolumeShrinkRatio, rec.IterationsRun)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/ellipsoid-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgEllipsoidProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/ellipsoid-proofs/certify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunEllipsoidInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgEllipsoidCertify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Extended Motzkin-Kaczmarz Telemetry Tomographer (/observability)
	// =========================================================================
	rt.Post("/observability/kaczmarz/reconstruct", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgKaczmarzReconstruct(r.Context(), u, RunKaczmarzInput{
			OrgID:           orgID,
			TomographerName: r.FormValue("tomographer_name"),
			Preset:          r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Kaczmarz Tomography %s on %s (peak=%s %.1fms/%.1fms, ||A^T r||=%.1e).",
				rec.Verdict, rec.TomographerName, rec.PeakBottleneckHop, rec.PeakHopLatencyMS, rec.HopLatencyCapMS, rec.NormalEqResidualNorm)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/kaczmarz-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKaczmarzScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/kaczmarz-scans/reconstruct", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKaczmarzInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKaczmarzReconstruct(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
