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

func requestOriginHeader(r *http.Request) string {
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		return orig
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Service) registerWave15Routes(rt *router.Router) {
	// =========================================================================
	// 1. Homomorphic Encrypted Metering & Blind Billing Aggregation (/billing)
	// =========================================================================
	rt.Post("/billing/fhe-metering/ingest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		compMin, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("compute_minutes")), 10, 64)
		egGB, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("egress_gb")), 10, 64)
		reqs, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("ten_thousand_reqs")), 10, 64)
		rec, err := s.IngestOrgFHEBlindMetering(r.Context(), u, IngestFHEMeteringInput{
			OrgID:           orgID,
			ServerID:        r.FormValue("server_id"),
			EpochID:         r.FormValue("epoch_id"),
			ComputeMinutes:  compMin,
			EgressGB:        egGB,
			TenThousandReqs: reqs,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Aggregated Paillier blind metering envelope (#%d, key=%s) without decrypting host counters.",
				rec.EnvelopesAggregated, rec.KeyFingerprint[:12])
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Post("/billing/fhe-metering/unseal", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.UnsealOrgFHEBlindSettlement(r.Context(), u, orgID)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Unsealed homomorphic billing settlement: $%.2f across %d encrypted envelopes (verified=%t).",
				float64(rec.UnsealedInvoiceMinor)/100.0, rec.EnvelopesAggregated, rec.HomomorphicVerified)
		}
		s.redirectWithSafeFlash(w, r, "/billing", orgID, "", msg, err)
	})

	rt.Get("/api/v1/fhe-metering", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rec, err := s.GetOrgFHEBlindLedger(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/fhe-metering/ingest", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in IngestFHEMeteringInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.IngestOrgFHEBlindMetering(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/fhe-metering/unseal", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.UnsealOrgFHEBlindSettlement(r.Context(), u, in.OrgID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 2. Confidential WebAssembly Component Sandbox & WIT Capability Host (/deployments)
	// =========================================================================
	rt.Post("/deployments/wasm-components/deploy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		fuel, _ := strconv.ParseUint(strings.TrimSpace(r.FormValue("max_fuel")), 10, 64)
		detRestore := r.FormValue("deterministic_restore") == "true" || r.FormValue("deterministic_restore") == "on"
		rec, err := s.DeployEnvWasmComponent(r.Context(), u, DeployWasmComponentInput{
			OrgID:                orgID,
			EnvID:                envID,
			Name:                 r.FormValue("name"),
			Preset:               r.FormValue("preset"),
			CapabilitiesCSV:      r.FormValue("capabilities_csv"),
			GuestRoot:            r.FormValue("guest_root"),
			MaxFuel:              fuel,
			DeterministicRestore: detRestore,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Deployed WIT component %s (snapshot SHA-256 %s, %d WIT capabilities).",
				rec.Name, shortSHA(rec.BaselineSnapshotSHA), len(rec.AllowedCapabilities))
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Post("/deployments/wasm-components/invoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.InvokeEnvWasmComponent(r.Context(), u, InvokeWasmComponentInput{
			OrgID:        orgID,
			EnvID:        envID,
			RequestPath:  r.FormValue("request_path"),
			HeaderToken:  r.FormValue("header_token"),
			ProbeFSPath:  r.FormValue("probe_fs_path"),
			ProbeFSWrite: r.FormValue("probe_fs_write") == "true",
		})
		msg := ""
		if err == nil && len(rec.RecentReceipts) > 0 {
			top := rec.RecentReceipts[0]
			msg = fmt.Sprintf("WIT component %s -> %s (HTTP %d, %d fuel, snapshot_restored=%t).",
				rec.Name, top.Verdict, top.HTTPStatus, top.FuelUsed, top.SnapshotRestored)
		}
		s.redirectWithSafeFlash(w, r, "/deployments", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/wasm-components", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgWasmComponents(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"components": items})
	})

	rt.Post("/api/v1/wasm-components/deploy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in DeployWasmComponentInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.DeployEnvWasmComponent(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/wasm-components/invoke", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in InvokeWasmComponentInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.InvokeEnvWasmComponent(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 3. Autonomous Incident Root-Cause Causal Graph & SLO Burn Correlator (/observability)
	// =========================================================================
	rt.Post("/observability/causal-rca/correlate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		targetAvail, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("target_availability")), 64)
		fastErrs, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("fast_error_requests")), 10, 64)
		p95, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("observed_p95_ms")), 64)
		rec, err := s.CorrelateOrgCausalIncident(r.Context(), u, CorrelateCausalIncidentInput{
			OrgID:              orgID,
			ServiceName:        r.FormValue("service_name"),
			ScenarioPreset:     r.FormValue("scenario_preset"),
			TargetAvailability: targetAvail,
			FastErrorRequests:  fastErrs,
			ObservedP95MS:      p95,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Causal RCA (%s, %.1fx fast burn) ranked %q #1 (%.1f%% confidence).",
				rec.Severity, rec.FastBurnRate, rec.TopRootCauseTitle, rec.TopConfidencePct)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/causal-incidents", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCausalIncidents(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"incidents": items})
	})

	rt.Post("/api/v1/causal-incidents/correlate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CorrelateCausalIncidentInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.CorrelateOrgCausalIncident(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. Hardware-Backed FIDO2 / Passkey Sudo Ceremony & Dual-Control Quorum (/organizations)
	// =========================================================================
	rt.Post("/organizations/sudo-quorum/enroll-key", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		res, err := s.EnrollUserHardwareSudoKey(r.Context(), u, EnrollSudoKeyInput{
			OrgID:  orgID,
			Label:  r.FormValue("label"),
			RPID:   ResolveWebAuthnRPID(r),
			Origin: requestOriginHeader(r),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Registered FIDO2 hardware sudo credential %s (%s).", shortSHA(res.CredentialID), res.Label)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Post("/organizations/sudo-quorum/request", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		reqM, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("required_approvals")))
		ticketID := strings.TrimSpace(r.FormValue("sudo_ticket_id"))
		rec, err := s.CreateOrgDualControlRequest(r.Context(), u, CreateDualControlInput{
			OrgID:               orgID,
			Action:              r.FormValue("action"),
			TargetResource:      r.FormValue("target_resource"),
			Reason:              r.FormValue("reason"),
			RequiredApprovals:   reqM,
			SudoTicketID:        ticketID,
			PerformHardwareSign: ticketID == "",
			RPID:                ResolveWebAuthnRPID(r),
			Origin:              requestOriginHeader(r),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Opened %d-of-N dual-control quorum %s (%d/%d FIDO2 signatures).",
				rec.RequiredApprovals, rec.RequestID, rec.CurrentApprovals, rec.RequiredApprovals)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Post("/organizations/sudo-quorum/approve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		ticketID := strings.TrimSpace(r.FormValue("sudo_ticket_id"))
		rec, err := s.ApproveOrgDualControlRequest(r.Context(), u, ApproveDualControlInput{
			OrgID:               orgID,
			RequestID:           r.FormValue("request_id"),
			SudoTicketID:        ticketID,
			PerformHardwareSign: ticketID == "",
			RPID:                ResolveWebAuthnRPID(r),
			Origin:              requestOriginHeader(r),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Dual-control quorum %s -> %s (%d/%d FIDO2 hardware approvals).",
				rec.RequestID, rec.Status, rec.CurrentApprovals, rec.RequiredApprovals)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	// Browser Passkey Reauthentication endpoints (session-authenticated JSON)
	rt.Post("/api/v1/sudo-reauth/options", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID       string `json:"org_id"`
			ActionScope string `json:"action_scope"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in)
		opts, err := s.BeginUserSudoReauthOptions(r.Context(), u, in.OrgID, in.ActionScope, ResolveWebAuthnRPID(r))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, opts)
	})

	rt.Post("/api/v1/sudo-reauth/verify", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID      string          `json:"org_id"`
			CeremonyID string          `json:"ceremony_id"`
			Credential json.RawMessage `json:"credential"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		tk, err := s.VerifyUserSudoReauthAssertion(r.Context(), u, in.OrgID, in.CeremonyID, requestOriginHeader(r), in.Credential)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, tk)
	})

	rt.Post("/api/v1/sudo-keys/enroll", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EnrollSudoKeyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if in.RPID == "" {
			in.RPID = ResolveWebAuthnRPID(r)
		}
		if in.Origin == "" {
			in.Origin = requestOriginHeader(r)
		}
		res, err := s.EnrollUserHardwareSudoKey(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	rt.Get("/api/v1/dual-control-quorums", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgDualControlQuorums(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"quorums": items})
	})

	rt.Post("/api/v1/dual-control-quorums/request", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in CreateDualControlInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if in.RPID == "" {
			in.RPID = ResolveWebAuthnRPID(r)
		}
		if in.Origin == "" {
			in.Origin = requestOriginHeader(r)
		}
		rec, err := s.CreateOrgDualControlRequest(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/dual-control-quorums/approve", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ApproveDualControlInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		if in.RPID == "" {
			in.RPID = ResolveWebAuthnRPID(r)
		}
		if in.Origin == "" {
			in.Origin = requestOriginHeader(r)
		}
		rec, err := s.ApproveOrgDualControlRequest(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})
}
