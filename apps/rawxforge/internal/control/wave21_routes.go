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

func (s *Service) registerWave21Routes(rt *router.Router) {
	// =========================================================================
	// 1. Kleene Algebra with Tests / NetKAT Packet Equivalence Prover (/networking)
	// =========================================================================
	rt.Post("/networking/kat-packet/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		maxHops, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("max_hops")))

		rec, err := s.RunOrgKATPacketVerify(r.Context(), u, RunKATPacketVerifyInput{
			OrgID:        orgID,
			EnvID:        envID,
			PipelineName: r.FormValue("pipeline_name"),
			Preset:       r.FormValue("preset"),
			MaxHops:      maxHops,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("NetKAT packet equivalence %s on %s (bisimilar=%v, loop-free=%v, %d packet atoms).",
				rec.Verdict, rec.PipelineName, rec.BisimilarEquivalent, rec.LoopFree, rec.CompleteAtomsChecked)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/kat-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKATPacketProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/kat-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKATPacketVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKATPacketVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Differential Dynamic Logic (dL) Hybrid Cyber-Physical Safety Prover (/servers)
	// =========================================================================
	rt.Post("/servers/ddl-hybrid/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		setpointC, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("throttle_setpoint_c")), 64)
		pollSec, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("polling_period_sec")), 64)
		critC, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("critical_temp_c")), 64)

		rec, err := s.RunOrgDDLHybridVerify(r.Context(), u, RunDDLHybridVerifyInput{
			OrgID:             orgID,
			ServerID:          r.FormValue("server_id"),
			SystemName:        r.FormValue("system_name"),
			Preset:            r.FormValue("preset"),
			ThrottleSetpointC: setpointC,
			PollingPeriodSec:  pollSec,
			CriticalTempC:     critC,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("dL hybrid cyber-physical prover %s on %s (peak %.2f°C, margin %+.2f°C, Lie dB/dt=%.3f °C/s).",
				rec.Verdict, rec.SystemName, rec.WorstCasePeakTempC, rec.ThermalMarginC, rec.BoundaryLieDerivativeCPerS)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/ddl-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDDLHybridProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/ddl-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDDLHybridVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDDLHybridVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Matrix Profile / STOMP Subsequence Motif & Discord Detector (/observability)
	// =========================================================================
	rt.Post("/observability/matrixprofile/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		winM, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("window_length_m")))
		thresh, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("discord_threshold")), 64)

		rec, err := s.RunOrgMatrixProfileDetect(r.Context(), u, RunMatrixProfileDetectInput{
			OrgID:            orgID,
			StreamLabel:      r.FormValue("stream_label"),
			Preset:           r.FormValue("preset"),
			WindowLengthM:    winM,
			DiscordThreshold: thresh,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("STOMP Matrix Profile %s on %s (window m=%d, top discord=%.3f at index %d).",
				rec.Verdict, rec.StreamLabel, rec.WindowLengthM, rec.TopDiscordDistance, rec.TopDiscordIndex)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/matrixprofile-discords", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgMatrixProfileDiscords(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"discords": items})
	})

	rt.Post("/api/v1/matrixprofile-discords/detect", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunMatrixProfileDetectInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgMatrixProfileDetect(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Separation Logic / Heap-Frame Resource Ownership Verifier (/deployments)
	// =========================================================================
	rt.Post("/deployments/seplogic-frame/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))

		rec, err := s.RunOrgSepLogicFrameVerify(r.Context(), u, RunSepLogicFrameVerifyInput{
			OrgID:      orgID,
			EnvID:      envID,
			BundleName: r.FormValue("bundle_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Separation Logic Frame Rule %s on %s (disjoint *=%v, frame preserved=%v, %d heaplets).",
				rec.Verdict, rec.BundleName, rec.DisjointConjunctionValid, rec.FrameRulePreserved, rec.SpatialHeapletsCount)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/seplogic-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSepLogicFrameProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/seplogic-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSepLogicFrameVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSepLogicFrameVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
