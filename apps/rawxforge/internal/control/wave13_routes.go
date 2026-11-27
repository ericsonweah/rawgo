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

func parseFormCheckbox(r *http.Request, name string, fallback bool) bool {
	vals, exists := r.Form[name]
	if !exists || len(vals) == 0 {
		return fallback
	}
	v := strings.ToLower(strings.TrimSpace(vals[len(vals)-1]))
	return v == "true" || v == "1" || v == "on" || v == "yes"
}

func (s *Service) registerWave13Routes(rt *router.Router) {
	// =========================================================================
	// 1. Zero-Knowledge Privacy & PII Differential Redaction Pipeline
	// =========================================================================
	rt.Post("/observability/privacy/configure", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		kCohort, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("k_anonymity_min_cohort")))
		maxEps, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("max_epsilon")), 64)
		perEps, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("per_release_epsilon")), 64)

		rec, err := s.ConfigureOrgPrivacyPipeline(r.Context(), u, ConfigurePrivacyPipelineInput{
			OrgID:               orgID,
			Enabled:             parseFormCheckbox(r, "enabled", true),
			Mode:                r.FormValue("mode"),
			SensitiveKeysCSV:    r.FormValue("sensitive_keys_csv"),
			ScrubEmails:         parseFormCheckbox(r, "scrub_emails", true),
			ScrubBearerTokens:   parseFormCheckbox(r, "scrub_bearer_tokens", true),
			ScrubCreditCards:    parseFormCheckbox(r, "scrub_credit_cards", true),
			ScrubSSNs:           parseFormCheckbox(r, "scrub_ssns", true),
			ScrubIPv4:           parseFormCheckbox(r, "scrub_ipv4", true),
			KAnonymityMinCohort: kCohort,
			MaxEpsilon:          maxEps,
			PerReleaseEpsilon:   perEps,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Saved Zero-Knowledge PII & DP pipeline (%s, k=%d, budget ε=%.2f).", rec.Mode, rec.KAnonymityMinCohort, rec.RemainingEpsilon)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Post("/observability/privacy/scrub", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rawMetric, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("raw_metric")), 64)
		cohort, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("cohort_count")))
		rcpt, _, err := s.ScrubOrgTelemetryPayload(r.Context(), u, ScrubTelemetryPayloadInput{
			OrgID:       orgID,
			ServerID:    r.FormValue("server_id"),
			Payload:     r.FormValue("payload"),
			RawMetric:   rawMetric,
			CohortCount: cohort,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Scrubbed %d PII token(s) with verified HMAC receipt %s (k-anonymity=%t, remaining ε=%.2f).",
				rcpt.TotalRedactions, rcpt.ReceiptID, rcpt.KAnonymitySatisfied, rcpt.RemainingEpsilon)
		}
		s.redirectWithSafeFlash(w, r, "/observability", orgID, "", msg, err)
	})

	rt.Get("/api/v1/privacy-pipeline", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rec, err := s.GetOrgPrivacyPipeline(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/privacy-pipeline", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigurePrivacyPipelineInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureOrgPrivacyPipeline(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/privacy-pipeline/scrub", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ScrubTelemetryPayloadInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rcpt, rec, err := s.ScrubOrgTelemetryPayload(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"receipt": rcpt, "pipeline": rec})
	})

	// =========================================================================
	// 2. Datalog / Rego-Style Declarative Policy-as-Code Admission Gatekeeper
	// =========================================================================
	rt.Post("/organizations/policy-gatekeeper/configure", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		rec, err := s.ConfigureOrgAdmissionPolicy(r.Context(), u, ConfigureAdmissionPolicyInput{
			OrgID:           orgID,
			BundleID:        r.FormValue("bundle_id"),
			Version:         r.FormValue("version"),
			Enabled:         parseFormCheckbox(r, "enabled", true),
			EnforceOnDeploy: parseFormCheckbox(r, "enforce_on_deploy", false),
			Source:          r.FormValue("source"),
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Compiled & signed Datalog Admission Gatekeeper bundle %s@%s (%d rules).", rec.BundleID, rec.Version, rec.RuleCount)
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Post("/organizations/policy-gatekeeper/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		reps, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("replica_count")))
		verdict, _, err := s.EvaluateOrgAdmissionPolicy(r.Context(), u, EvaluateAdmissionPolicyInput{
			OrgID:              orgID,
			EnvID:              r.FormValue("env_id"),
			Subject:            r.FormValue("subject"),
			ActorRole:          r.FormValue("actor_role"),
			Action:             r.FormValue("action"),
			Resource:           r.FormValue("resource"),
			EnvironmentKind:    r.FormValue("environment_kind"),
			HasPQCSignature:    parseFormCheckbox(r, "has_pqc_signature", false),
			EnclavePCRVerified: parseFormCheckbox(r, "enclave_pcr_verified", false),
			EgressRestricted:   parseFormCheckbox(r, "egress_restricted", false),
			SandboxEnforced:    parseFormCheckbox(r, "sandbox_enforced", false),
			PublicCIDRExposed:  parseFormCheckbox(r, "public_cidr_exposed", false),
			ReplicaCount:       reps,
		})
		msg := ""
		if err == nil {
			if verdict.Allowed {
				msg = fmt.Sprintf("Gatekeeper ADMITTED %s on %s (%d derived facts).", verdict.Action, verdict.Resource, verdict.DerivedCount)
			} else {
				msg = fmt.Sprintf("Gatekeeper REJECTED %s on %s (%s).", verdict.Action, verdict.Resource, strings.Join(verdict.DenyReasons, ", "))
			}
		}
		s.redirectWithSafeFlash(w, r, "/organizations", orgID, "", msg, err)
	})

	rt.Get("/api/v1/admission-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		rec, err := s.GetOrgAdmissionPolicy(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/admission-policy", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureAdmissionPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureOrgAdmissionPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/admission-policy/evaluate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in EvaluateAdmissionPolicyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		verdict, rec, err := s.EvaluateOrgAdmissionPolicy(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"verdict": verdict, "policy": rec})
	})

	// =========================================================================
	// 3. CRDT Multi-Master Edge Config & Session State Convergence
	// =========================================================================
	rt.Post("/networking/crdt-mesh/mutate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		delta, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("delta")), 10, 64)
		var partPtr *bool
		if rawPart := strings.TrimSpace(r.FormValue("partitioned")); rawPart != "" {
			b := rawPart == "true" || rawPart == "1"
			partPtr = &b
		}
		rec, err := s.MutateEnvCRDTMesh(r.Context(), u, MutateCRDTMeshInput{
			OrgID:       orgID,
			EnvID:       envID,
			ReplicaID:   r.FormValue("replica_id"),
			Region:      r.FormValue("region"),
			Kind:        r.FormValue("kind"),
			Key:         r.FormValue("key"),
			Value:       r.FormValue("value"),
			Delta:       delta,
			Partitioned: partPtr,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Applied CRDT mutation on %s (%d replicas, unique digests=%d, converged=%t).",
				defaultStr(r.FormValue("replica_id"), "control-plane-hub"), rec.ReplicaCount, rec.UniqueDigests, rec.Converged)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Post("/networking/crdt-mesh/sync", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		envID := strings.TrimSpace(r.FormValue("env_id"))
		rec, err := s.SyncEnvCRDTMesh(r.Context(), u, orgID, envID)
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("CRDT anti-entropy gossip complete (converged=%t, %d replicas, %d deltas synced).",
				rec.Converged, rec.ReplicaCount, rec.LastDeltasSynced)
		}
		s.redirectWithSafeFlash(w, r, "/networking", orgID, envID, msg, err)
	})

	rt.Get("/api/v1/crdt-meshes", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgCRDTMeshes(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"meshes": items})
	})

	rt.Post("/api/v1/crdt-meshes/mutate", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in MutateCRDTMeshInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.MutateEnvCRDTMesh(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/crdt-meshes/sync", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in struct {
			OrgID string `json:"org_id"`
			EnvID string `json:"env_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.SyncEnvCRDTMesh(r.Context(), u, in.OrgID, in.EnvID)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	// =========================================================================
	// 4. eBPF-Style Syscall & Process Behavioral Sandboxing Profiles
	// =========================================================================
	rt.Post("/servers/sandboxes/configure", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		relQ := parseFormCheckbox(r, "release_quarantine", false)
		rec, err := s.ConfigureServerSandboxProfile(r.Context(), u, ConfigureSandboxProfileInput{
			OrgID:                    orgID,
			ServerID:                 r.FormValue("server_id"),
			Enabled:                  parseFormCheckbox(r, "enabled", true),
			Mode:                     r.FormValue("mode"),
			AllowedExecPathsCSV:      r.FormValue("allowed_exec_paths_csv"),
			AllowedWritePrefixesCSV:  r.FormValue("allowed_write_prefixes_csv"),
			AllowedNetPortsCSV:       r.FormValue("allowed_net_ports_csv"),
			DeniedSyscallsCSV:        r.FormValue("denied_syscalls_csv"),
			AutoQuarantineOnCritical: parseFormCheckbox(r, "auto_quarantine_on_critical", true),
			ReleaseQuarantine:        relQ,
			WorkloadID:               r.FormValue("workload_id"),
		})
		msg := ""
		if err == nil {
			if relQ {
				msg = fmt.Sprintf("Released behavioral sandbox quarantine on %s.", rec.ServerName)
			} else {
				msg = fmt.Sprintf("Saved Behavioral Sandbox profile on %s (mode=%s, auto_quarantine=%t).", rec.ServerName, rec.Mode, rec.AutoQuarantineOnCritical)
			}
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Post("/servers/sandboxes/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireUIUser(w, r)
		if u == nil {
			return
		}
		_ = r.ParseForm()
		orgID := strings.TrimSpace(r.FormValue("org_id"))
		port, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("target_port")))
		verdict, rec, err := s.AuditServerSandboxEvent(r.Context(), u, AuditSandboxEventInput{
			OrgID:      orgID,
			ServerID:   r.FormValue("server_id"),
			WorkloadID: r.FormValue("workload_id"),
			Category:   r.FormValue("category"),
			Syscall:    r.FormValue("syscall"),
			TargetPath: r.FormValue("target_path"),
			TargetPort: port,
		})
		msg := ""
		if err == nil {
			msg = fmt.Sprintf("Sandbox audit on %s -> %s (%s:%s, quarantined=%t).",
				rec.ServerName, strings.ToUpper(verdict.Action), verdict.Category, verdict.Subject, verdict.Quarantined)
		}
		s.redirectWithSafeFlash(w, r, "/servers", orgID, "", msg, err)
	})

	rt.Get("/api/v1/sandbox-profiles", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		items, err := s.ListOrgSandboxProfiles(r.Context(), u, strings.TrimSpace(r.URL.Query().Get("org_id")))
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"profiles": items})
	})

	rt.Post("/api/v1/sandbox-profiles", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in ConfigureSandboxProfileInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		rec, err := s.ConfigureServerSandboxProfile(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rec)
	})

	rt.Post("/api/v1/sandbox-profiles/audit", func(w http.ResponseWriter, r *http.Request) {
		u := s.requireAPIUser(w, r)
		if u == nil {
			return
		}
		var in AuditSandboxEventInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		verdict, rec, err := s.AuditServerSandboxEvent(r.Context(), u, in)
		if err != nil {
			writeAPIError(w, mapStatus(err), err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"verdict": verdict, "profile": rec})
	})
}
