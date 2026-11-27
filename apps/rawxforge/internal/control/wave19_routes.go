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

func (s *Service) registerWave19Routes(rt *router.Router) {
	// =========================================================================
	// 1. Abstract Interpretation & Numerical Interval Guardrail Verifier (/deployments)
	// =========================================================================
	rt.Post("/deployments/absinterp-guardrails/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		minRep, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("min_replicas")), 10, 64)
		maxRep, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("max_replicas")), 10, 64)
		maxStep, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("max_step_delta")), 10, 64)

		rec, err := s.RunOrgAbsInterpGuardrailVerify(r.Context(), u, RunAbsInterpGuardrailInput{
			OrgID:        orgID,
			EnvID:        envID,
			PolicyName:   r.FormValue("policy_name"),
			Preset:       r.FormValue("preset"),
			MinReplicas:  minRep,
			MaxReplicas:  maxRep,
			MaxStepDelta: maxStep,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Abstract Interpretation + Octagon verifier %s on %s (safety score %d%%, %s).",
				rec.Verdict, rec.PolicyName, rec.SafetyScorePct, rec.MaxStepInvariant)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/absinterp-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgAbsInterpGuardrailProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/absinterp-proofs/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunAbsInterpGuardrailInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgAbsInterpGuardrailVerify(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Garbled Circuits / Yao Millionaires Multi-Cloud SLA Reserve Auction (/servers)
	// =========================================================================
	rt.Post("/servers/garbled-sla-auction/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		capCents, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("tenant_reserve_cap_cents_hr")), 10, 64)
		tamper := r.FormValue("inject_wire_tamper") == "on" || r.FormValue("inject_wire_tamper") == "true" || r.FormValue("inject_wire_tamper") == "1"

		rec, err := s.RunOrgGarbledSLAAuction(r.Context(), u, RunGarbledSLAAuctionInput{
			OrgID:                   orgID,
			ServerID:                r.FormValue("server_id"),
			AuctionLabel:            r.FormValue("auction_label"),
			Preset:                  r.FormValue("preset"),
			TenantReserveCapCentsHr: capCents,
			InjectWireTamper:        tamper,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Yao Garbled SLA Reserve Auction %s: %s (%d Free-XOR gates / %.1f%% zero-ciphertext, %d losing bids redacted).",
				rec.AuctionLabel, rec.Verdict, rec.FreeXORGates, rec.FreeXORSavingsPct, rec.LosingBidsRedacted)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/garbled-auctions", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgGarbledSLAAuctions(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"auctions": items})
	})

	rt.Post("/api/v1/garbled-auctions/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunGarbledSLAAuctionInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgGarbledSLAAuction(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Streaming Heavy-Hitter & Count-Min / HyperLogLog DDoS Sketch Telemetry (/networking)
	// =========================================================================
	rt.Post("/networking/sketch-ddos/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		phiPct, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("heavy_hitter_phi_pct")), 64)
		cardCap, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("cardinality_cap_ips")), 10, 64)

		rec, err := s.RunOrgSketchDDoSTelemetry(r.Context(), u, RunSketchDDoSInput{
			OrgID:             orgID,
			EnvID:             envID,
			WindowLabel:       r.FormValue("window_label"),
			Preset:            r.FormValue("preset"),
			HeavyHitterPhiPct: phiPct,
			CardinalityCapIPs: cardCap,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sub-linear DDoS sketch scan %s -> %s: HLL distinct IPs=%d, memory savings=%.1f%%.",
				rec.WindowLabel, rec.Verdict, rec.HLLDistinctSourceIPs, rec.MemorySavingsPct)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/sketch-telemetry", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSketchDDoSTelemetry(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"telemetry": items})
	})

	rt.Post("/api/v1/sketch-telemetry/scan", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunSketchDDoSInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgSketchDDoSTelemetry(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Datalog / Semi-Naive Deductive Authorization & Provenance Engine (/organizations)
	// =========================================================================
	rt.Post("/organizations/datalog-authz/prove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.RunOrgDatalogAuthzProvenance(r.Context(), u, RunDatalogAuthzInput{
			OrgID:       orgID,
			PolicyLabel: r.FormValue("policy_label"),
			Preset:      r.FormValue("preset"),
			Principal:   r.FormValue("principal"),
			Action:      r.FormValue("action"),
			Resource:    r.FormValue("resource"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Stratified Datalog provenance %s -> %s (N[X]=%s, %d minimal revocation cut-sets).",
				rec.QueryGoal, rec.Verdict, rec.ProvenancePolynomial, len(rec.MinimalRevocationCuts))
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/datalog-proofs", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDatalogAuthzProofs(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"proofs": items})
	})

	rt.Post("/api/v1/datalog-proofs/prove", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in RunDatalogAuthzInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.RunOrgDatalogAuthzProvenance(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
