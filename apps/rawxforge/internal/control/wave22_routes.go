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

func (s *Service) registerWave22Routes(rt *router.Router) {
	// =========================================================================
	// 1. Coq/Lean-Style Calculus of Constructions Dependent Proof Kernel (/organizations)
	// =========================================================================
	rt.Post("/organizations/cic-kernel/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgCICDependentVerify(r.Context(), u, RunCICDependentVerifyInput{
			OrgID:            orgID,
			CertificateLabel: r.FormValue("certificate_label"),
			Preset:           r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("CIC Dependent Proof Kernel %s on %s (%s, %d reduction steps).",
				rec.Verdict, rec.CertificateLabel, rec.NormalizedIotaWitness, rec.ReductionSteps)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/cic-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCICDependentProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/cic-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCICDependentVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCICDependentVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Control Barrier Functions (CBF-CLF-QP) Real-Time Safety Filter (/servers)
	// =========================================================================
	rt.Post("/servers/cbf-filter/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		alpha, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("class_k_alpha")), 64)
		admitU1, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("nominal_admit_scale")), 64)
		compactU2, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("nominal_compact_boost")), 64)

		rec, err := s.RunOrgCBFSafetyFilter(r.Context(), u, RunCBFSafetyFilterInput{
			OrgID:               orgID,
			ServerID:            r.FormValue("server_id"),
			FilterName:          r.FormValue("filter_name"),
			Preset:              r.FormValue("preset"),
			ClassKAlpha:         alpha,
			NominalAdmitScale:   admitU1,
			NominalCompactBoost: compactU2,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("CBF-CLF-QP Safety Filter %s on %s (u_nom=(%.2f,%.2f) -> u*=(%.2f,%.2f), KKT=%v).",
				rec.Verdict, rec.FilterName, rec.NominalAdmitU1, rec.NominalCompactU2, rec.SafeFilteredAdmitU1, rec.SafeFilteredCompactU2, rec.KKTOptimalVerified)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/cbf-filters", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCBFSafetyFilters(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"filters": items})
	})

	rt.Post("/api/v1/cbf-filters/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunCBFSafetyFilterInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgCBFSafetyFilter(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Extended Dynamic Mode Decomposition & Koopman Predictor (/observability)
	// =========================================================================
	rt.Post("/observability/koopman/forecast", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		steps, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("forecast_steps")))
		satQ, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("saturation_queue_ms")), 64)

		rec, err := s.RunOrgKoopmanForecast(r.Context(), u, RunKoopmanForecastInput{
			OrgID:            orgID,
			ObservableWindow: r.FormValue("observable_window"),
			Preset:           r.FormValue("preset"),
			ForecastSteps:    steps,
			SaturationQueue:  satQ,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Koopman EDMD Spectral Predictor %s on %s (spectral radius |λ|=%.4f, peak queue=%.2f ms).",
				rec.Verdict, rec.ObservableWindow, rec.DynamicSpectralRadius, rec.ForecastPeakQueueMS)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/koopman-forecasts", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgKoopmanForecasts(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"forecasts": items})
	})

	rt.Post("/api/v1/koopman-forecasts/forecast", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunKoopmanForecastInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgKoopmanForecast(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Rely-Guarantee & Concurrent Kleene Algebra Verifier (/deployments)
	// =========================================================================
	rt.Post("/deployments/relyguarantee/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))

		rec, err := s.RunOrgRelyGuaranteeVerify(r.Context(), u, RunRelyGuaranteeInput{
			OrgID:            orgID,
			EnvID:            envID,
			ChoreographyName: r.FormValue("choreography_name"),
			Preset:           r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Rely-Guarantee Verifier %s on %s (%d ordered pairs G_i ⊆ R_j checked, CKA exchange=%v).",
				rec.Verdict, rec.ChoreographyName, rec.OrderedPairsChecked, rec.CKAExchangeLawVerified)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/relyguarantee-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgRelyGuaranteeProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/relyguarantee-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunRelyGuaranteeInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgRelyGuaranteeVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
