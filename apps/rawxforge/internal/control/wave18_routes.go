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

func (s *Service) registerWave18Routes(rt *router.Router) {
	// =========================================================================
	// 1. SMT / CDCL Formal Firewall & IAM Reachability Prover (/networking)
	// =========================================================================
	rt.Post("/networking/smt-reachability/prove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.RunOrgSMTReachabilityProof(r.Context(), u, RunSMTReachabilityInput{
			OrgID:      orgID,
			EnvID:      envID,
			PolicyName: r.FormValue("policy_name"),
			Preset:     r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			if rec.GatePassed {
				msg = fmt.Sprintf("SMT DPLL(T) certified %s: %d/%d theorems PROVEN_UNSAT (%d DPLL calls).",
					rec.PolicyName, rec.ProvenCount, rec.TotalTheorems, rec.TotalDPLLCalls)
			} else {
				msg = fmt.Sprintf("SMT reachability caught %d SAT counterexample(s) on %s (%s).",
					rec.ViolatedCount, rec.PolicyName, rec.Verdict)
			}
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/smt-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSMTReachabilityProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/smt-proofs/prove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSMTReachabilityInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSMTReachabilityProof(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Oblivious RAM (Path-ORAM) Access-Pattern-Hidden Secret Store (/profiles)
	// =========================================================================
	rt.Post("/profiles/oram-vault/put", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.PutOrgORAMSecret(r.Context(), u, PutORAMSecretInput{
			OrgID:       orgID,
			SecretID:    r.FormValue("secret_id"),
			SecretLabel: r.FormValue("secret_label"),
			SecretValue: r.FormValue("secret_value"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sealed %s into Path-ORAM slot #%d (%d buckets re-encrypted across %d tree levels).",
				rec.SecretLabel, rec.LogicalSlotIndex, rec.BucketsReencryptedOnOp, rec.RecursionDepth)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Post("/profiles/oram-vault/read", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.ReadOrgORAMSecret(r.Context(), u, ReadORAMSecretInput{
			OrgID:       orgID,
			SecretLabel: r.FormValue("secret_label"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Oblivious Path-ORAM read of %s remapped leaf %d -> %d (%d buckets re-encrypted).",
				rec.SecretLabel, rec.PreviousLeaf, rec.RemappedLeaf, rec.BucketsReencryptedOnOp)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Post("/profiles/oram-vault/benchmark", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		slots, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("num_slots")))
		trials, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("trials")))
		rec, err := s.RunOrgORAMIndistinguishabilityAudit(r.Context(), u, BenchmarkORAMInput{
			OrgID:    orgID,
			NumSlots: slots,
			Trials:   trials,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Path-ORAM statistical audit %s: TVD=%.4f vs baseline %.4f (%.1f%% access-pattern leakage suppressed).",
				rec.Verdict, rec.TotalVariationDistance, rec.UnprotectedBaselineTVD, rec.LeakageSuppressionPct)
		}
		s.redirectWithSafeFlash(w, r, "/profiles", orgID, "", msg, err)
	})

	rt.Get("/api/v1/oram-receipts", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgORAMReceipts(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"receipts": items})
	})

	rt.Post("/api/v1/oram-receipts/put", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in PutORAMSecretInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.PutOrgORAMSecret(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/oram-receipts/read", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ReadORAMSecretInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ReadOrgORAMSecret(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/oram-receipts/benchmark", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in BenchmarkORAMInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgORAMIndistinguishabilityAudit(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Optimal Transport (Sinkhorn Wasserstein) Canary Latency Drift Gate (/deployments)
	// =========================================================================
	rt.Post("/deployments/wasserstein-canary/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		budgetMS, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_wasserstein_ms")), 64)
		tailPct, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_tail_shift_pct")), 64)
		rec, err := s.RunOrgWassersteinCanaryGate(r.Context(), u, RunWassersteinCanaryInput{
			OrgID:            orgID,
			EnvID:            envID,
			ReleaseLabel:     r.FormValue("release_label"),
			Preset:           r.FormValue("preset"),
			MaxWassersteinMS: budgetMS,
			MaxTailShiftPct:  tailPct,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sinkhorn Optimal Transport gate %s on %s: W1=%.2fms (budget %.1fms), tail transport=%.2f%%.",
				rec.Verdict, rec.ReleaseLabel, rec.Wasserstein1MS, rec.MaxWassersteinBudgetMS, rec.TailMassShiftPct)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/wasserstein-gates", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWassersteinCanaryGates(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"gates": items})
	})

	rt.Post("/api/v1/wasserstein-gates/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunWassersteinCanaryInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgWassersteinCanaryGate(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Petri-Net Deadlock & Liveness Verifier for Multi-Service Runbooks (/projects)
	// =========================================================================
	rt.Post("/projects/petri-runbook/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgPetriRunbookVerify(r.Context(), u, VerifyPetriRunbookInput{
			OrgID:       orgID,
			ProjectID:   r.FormValue("project_id"),
			ServerID:    r.FormValue("server_id"),
			RunbookName: r.FormValue("runbook_name"),
			Preset:      r.FormValue("preset"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Petri-Net runbook %s -> %s (%d reachable markings, Commoner siphon-trap=%t, bounded=%t).",
				rec.RunbookName, rec.Verdict, rec.ReachableMarkings, rec.CommonerSiphonTrapHolds, rec.IsBounded)
		}
		s.redirectWithSafeFlash(w, r, "/projects", orgID, "", msg, err)
	})

	rt.Get("/api/v1/petri-runbooks", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgPetriRunbookCerts(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"certs": items})
	})

	rt.Post("/api/v1/petri-runbooks/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in VerifyPetriRunbookInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgPetriRunbookVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
