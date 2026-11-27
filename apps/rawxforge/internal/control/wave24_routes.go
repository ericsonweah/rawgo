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

func (s *Service) registerWave24Routes(rt *router.Router) {
	// =========================================================================
	// 1. Linear Logic / Girard Proof-Net Verifier (/profiles)
	// =========================================================================
	rt.Post("/profiles/linearlogic/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		strict := r.FormValue("strict_linear_1x") == "on" || r.FormValue("strict_linear_1x") == "true"
		rec, err := s.RunOrgLinearLogicVerify(r.Context(), u, RunLinearLogicInput{
			OrgID:          orgID,
			PolicyName:     r.FormValue("policy_name"),
			Preset:         r.FormValue("preset"),
			StrictLinear1X: strict,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Linear Logic Proof-Net %s on %s (%d DR switchings checked, acyclic=%v).",
				rec.Verdict, rec.PolicyName, rec.SwitchingsEvaluated, rec.AllSwitchingsAcyclic)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Get("/api/v1/linearlogic-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgLinearLogicProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/linearlogic-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunLinearLogicInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgLinearLogicVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. H-Infinity Minimax Disturbance-Attenuation Controller (/servers)
	// =========================================================================
	rt.Post("/servers/hinfinity/synthesize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		budget, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("gamma_budget")), 64)
		rec, err := s.RunOrgHInfinitySynthesize(r.Context(), u, RunHInfinityInput{
			OrgID:           orgID,
			ServerID:        r.FormValue("server_id"),
			SynthesizerName: r.FormValue("synthesizer_name"),
			Preset:          r.FormValue("preset"),
			GammaBudget:     budget,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("H-Infinity GARE %s on %s (γ*=%.4f, ||T_zw||_∞=%.4f).",
				rec.Verdict, rec.SynthesizerName, rec.OptimalGammaStar, rec.PeakTransferGainHInf)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/hinfinity-syntheses", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgHInfinitySyntheses(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"syntheses": items})
	})

	rt.Post("/api/v1/hinfinity-syntheses/synthesize", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunHInfinityInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgHInfinitySynthesize(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Cellular Sheaf Cohomology & Cech H^1 Detector (/networking)
	// =========================================================================
	rt.Post("/networking/sheaf/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgSheafCohomologyVerify(r.Context(), u, RunSheafVerifyInput{
			OrgID:    orgID,
			MeshName: r.FormValue("mesh_name"),
			Preset:   r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Cellular Sheaf Cohomology %s on %s (dim H^0=%d, λ_0=%.4f).",
				rec.Verdict, rec.MeshName, rec.DimensionH0GlobalSections, rec.SmallestLaplacianLambda0)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, "", msg, err)
	})

	rt.Get("/api/v1/sheaf-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSheafCohomologyProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/sheaf-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSheafVerifyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSheafCohomologyVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. HyperLTL 2-Safety Non-Interference Verifier (/organizations)
	// =========================================================================
	rt.Post("/organizations/hyperprop/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		enforceCT := r.FormValue("enforce_const_time") == "on" || r.FormValue("enforce_const_time") == "true"
		rec, err := s.RunOrgHyperPropVerify(r.Context(), u, RunHyperPropInput{
			OrgID:             orgID,
			TargetHandlerName: r.FormValue("target_handler_name"),
			Preset:            r.FormValue("preset"),
			EnforceConstTime:  enforceCT,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("HyperLTL 2-Safety %s on %s (min-entropy leak=%.4f bits, pairs=%d).",
				rec.Verdict, rec.TargetHandlerName, rec.MinEntropyLeakageBits, rec.ProductPairsExplored)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/hyperprop-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgHyperPropProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/hyperprop-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunHyperPropInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgHyperPropVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
