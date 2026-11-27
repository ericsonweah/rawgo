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

func (s *Service) registerWave23Routes(rt *router.Router) {
	// =========================================================================
	// 1. Homotopy Type Theory / Higher-Inductive Pushout Verifier (/projects)
	// =========================================================================
	rt.Post("/projects/hott-merge/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgHoTTPushoutVerify(r.Context(), u, RunHoTTPushoutInput{
			OrgID:     orgID,
			MergeName: r.FormValue("merge_name"),
			Preset:    r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("HoTT Cubical Pushout %s on %s (Kan square=%v, π_1 trivial=%v).",
				rec.Verdict, rec.MergeName, rec.KanSquareFillable, rec.TrivialPi1Holonomy)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", msg, err)
	})

	rt.Get("/api/v1/hott-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgHoTTPushoutProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/hott-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunHoTTPushoutInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgHoTTPushoutVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Model Predictive Control Receding-Horizon Optimizer (/servers)
	// =========================================================================
	rt.Post("/servers/rhmpc/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		steps, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("horizon_steps")))
		slew, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_dvfs_slew_ghz")), 64)
		qCeil, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("queue_ceiling_ms")), 64)

		rec, err := s.RunOrgRHMPCOptimize(r.Context(), u, RunRHMPCOptimizeInput{
			OrgID:          orgID,
			ServerID:       r.FormValue("server_id"),
			ControllerName: r.FormValue("controller_name"),
			Preset:         r.FormValue("preset"),
			HorizonSteps:   steps,
			MaxDVFSSlewGHz: slew,
			QueueCeilingMS: qCeil,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Receding-Horizon MPC %s on %s (u0=%.2f GHz, peak queue=%.2f ms, ADMM iters=%d).",
				rec.Verdict, rec.ControllerName, rec.OptimalFirstDVFSGHz, rec.PeakPredictedQueueMS, rec.ADMMIterations)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/rhmpc-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRHMPCPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/rhmpc-plans/optimize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRHMPCOptimizeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRHMPCOptimize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Renormalization Group & Wavelet Cascade Analyzer (/observability)
	// =========================================================================
	rt.Post("/observability/waveletrg/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgWaveletRGScan(r.Context(), u, RunWaveletRGScanInput{
			OrgID:      orgID,
			StreamName: r.FormValue("stream_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Daubechies-D4 Wavelet-RG %s on %s (H=%.4f, Δα=%.3f, Parseval=%v).",
				rec.Verdict, rec.StreamName, rec.EstimatedHurstExponentH, rec.SingularityWidthDeltaA, rec.ParsevalExactVerified)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/waveletrg-scans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWaveletRGScans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"scans": items})
	})

	rt.Post("/api/v1/waveletrg-scans/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunWaveletRGScanInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgWaveletRGScan(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Multiparty Asynchronous Choreographic Projection Compiler (/deployments)
	// =========================================================================
	rt.Post("/deployments/choreography/compile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.RunOrgChoreographyCompile(r.Context(), u, RunChoreographyCompileInput{
			OrgID:        orgID,
			EnvID:        envID,
			ProtocolName: r.FormValue("protocol_name"),
			Preset:       r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("MPST Choreography Compiler %s on %s (KnowledgeOfChoice=%v, OrphanFree=%v).",
				rec.Verdict, rec.ProtocolName, rec.KnowledgeOfChoiceValid, rec.OrphanMessageFree)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/choreography-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgChoreographyProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/choreography-proofs/compile", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunChoreographyCompileInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgChoreographyCompile(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
