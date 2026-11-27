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

func (s *Service) registerWave36Routes(rt *router.Router) {
	// =========================================================================
	// 1. Gittins Index & Whittle Restless Bandit Scheduler (/deployments)
	// =========================================================================
	rt.Post("/deployments/gittinsindex/schedule", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgGittinsIndexSchedule(r.Context(), u, RunGittinsIndexInput{
			OrgID:         orgID,
			ServerID:      r.FormValue("server_id"),
			SchedulerName: r.FormValue("scheduler_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Gittins/Whittle Bandit %s on %s (V*=%.1f, +%.1f%% vs Myopic, stale=%.1f%%/%.1f%%, host_agent=%v).",
				rec.Verdict, rec.SchedulerName, rec.IndexDiscountedReward, rec.RewardGainPct, rec.PeakStaleMassPct, rec.MaxStaleMassCapPct, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, "", msg, err)
	})

	rt.Get("/api/v1/gittinsindex-schedules", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGittinsIndexSchedules(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"schedules": items})
	})

	rt.Post("/api/v1/gittinsindex-schedules/schedule", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGittinsIndexInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGittinsIndexSchedule(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Birkhoff-von Neumann Doubly-Stochastic Switch Scheduler (/networking)
	// =========================================================================
	rt.Post("/networking/birkhoffvon/decompose", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgBirkhoffSwitchDecompose(r.Context(), u, RunBirkhoffSwitchInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			SwitchName: r.FormValue("switch_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Birkhoff-von Neumann %s on %s (%d matchings, frame_load=%.1f%%, L_inf=%.2e, host_agent=%v).",
				rec.Verdict, rec.SwitchName, rec.PermutationsCount, rec.EffectiveFrameLoadPct, rec.DecompositionErrorLInf, rec.HostAgentVerified)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/birkhoffvon-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgBirkhoffSwitchProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/birkhoffvon-proofs/decompose", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunBirkhoffSwitchInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgBirkhoffSwitchDecompose(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Wald Sequential Probability Ratio Test (SPRT) Canary Gate (/observability)
	// =========================================================================
	rt.Post("/observability/waldsequential/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgWaldSPRTEvaluate(r.Context(), u, RunWaldSPRTInput{
			OrgID:      orgID,
			CanaryName: r.FormValue("canary_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Wald SPRT %s on %s (LLR=%.2f, samples=%d vs %d fixed, peak_e=%.1f).",
				rec.Verdict, rec.CanaryName, rec.TerminalLLR, rec.SamplesAtDecision, rec.FixedHorizonSamples, rec.PeakMixtureEValue)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/waldsequential-gates", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWaldSequentialGates(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"gates": items})
	})

	rt.Post("/api/v1/waldsequential-gates/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunWaldSPRTInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgWaldSPRTEvaluate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Unscented Kalman Filter (UKF) Sigma-Point Spend Estimator (/billing)
	// =========================================================================
	rt.Post("/billing/kalmanukf/estimate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgKalmanUKFEstimate(r.Context(), u, RunKalmanUKFInput{
			OrgID:         orgID,
			EstimatorName: r.FormValue("estimator_name"),
			Preset:        r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Kalman UKF %s on %s (P95=$%.0f/$%.0f, EKF bias=$%.1f/hr, NIS=%.2f).",
				rec.Verdict, rec.EstimatorName, rec.TerminalUKFP95BurnUSD, rec.SpendCeilingP95USD, rec.EKFJensenUnderestimateUSD, rec.MeanInnovationNIS)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/kalmanukf-plans", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKalmanUKFPlans(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"plans": items})
	})

	rt.Post("/api/v1/kalmanukf-plans/estimate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKalmanUKFInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKalmanUKFEstimate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
