package control

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// ============================================================================
// Pillar 1: Zero-Knowledge Privacy & PII Differential Redaction Pipeline
// ============================================================================

// ConfigurePrivacyPipelineInput configures PII/secret redaction, k-anonymity, and DP telemetry budgets.
type ConfigurePrivacyPipelineInput struct {
	OrgID               string   `json:"org_id"`
	Enabled             bool     `json:"enabled"`
	Mode                string   `json:"mode"` // "tokenize_hmac" or "mask"
	SensitiveKeysCSV    string   `json:"sensitive_keys_csv,omitempty"`
	SensitiveKeys       []string `json:"sensitive_keys,omitempty"`
	ScrubEmails         bool     `json:"scrub_emails"`
	ScrubBearerTokens   bool     `json:"scrub_bearer_tokens"`
	ScrubCreditCards    bool     `json:"scrub_credit_cards"`
	ScrubSSNs           bool     `json:"scrub_ssns"`
	ScrubIPv4           bool     `json:"scrub_ipv4"`
	KAnonymityMinCohort int      `json:"k_anonymity_min_cohort"`
	MaxEpsilon          float64  `json:"max_epsilon"`
	MaxDelta            float64  `json:"max_delta"`
	PerReleaseEpsilon   float64  `json:"per_release_epsilon"`
}

// ScrubTelemetryPayloadInput submits a raw log/trace payload + cohort metric to the privacy redaction pipeline.
type ScrubTelemetryPayloadInput struct {
	OrgID       string  `json:"org_id"`
	ServerID    string  `json:"server_id,omitempty"`
	Payload     string  `json:"payload"`
	RawMetric   float64 `json:"raw_metric"`
	CohortCount int     `json:"cohort_count"`
}

func toPrimitivePrivacyPolicy(rec domain.PrivacyPipelinePolicyRecord) privacy.PIIRedactionPolicy {
	return privacy.PIIRedactionPolicy{
		ScopeID:             rec.OrgID,
		Enabled:             rec.Enabled,
		Mode:                rec.Mode,
		SensitiveKeys:       rec.SensitiveKeys,
		ScrubEmails:         rec.ScrubEmails,
		ScrubBearerTokens:   rec.ScrubBearerTokens,
		ScrubCreditCards:    rec.ScrubCreditCards,
		ScrubSSNs:           rec.ScrubSSNs,
		ScrubIPv4:           rec.ScrubIPv4,
		KAnonymityMinCohort: rec.KAnonymityMinCohort,
		MaxEpsilon:          rec.MaxEpsilon,
		MaxDelta:            rec.MaxDelta,
		PerReleaseEpsilon:   rec.PerReleaseEpsilon,
	}
}

func splitCSVNonEmpty(csv string, explicit []string) []string {
	if len(explicit) > 0 {
		var out []string
		for _, item := range explicit {
			if clean := strings.TrimSpace(item); clean != "" {
				out = append(out, clean)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []string
	for _, tok := range strings.Split(csv, ",") {
		if clean := strings.TrimSpace(tok); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

// ConfigureOrgPrivacyPipeline configures an organization's Zero-Knowledge PII & Differential Privacy pipeline
// and synchronizes the active redaction policy to online customer HostAgents.
func (s *Service) ConfigureOrgPrivacyPipeline(
	ctx context.Context,
	actor *domain.User,
	in ConfigurePrivacyPipelineInput,
) (domain.PrivacyPipelinePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "privacy.configure")
	if err != nil {
		return domain.PrivacyPipelinePolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.PrivacyPipelinePolicyRecord{}, err
	}

	def := privacy.DefaultPIIRedactionPolicy(org.OrgID)
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "mask" {
		mode = "tokenize_hmac"
	}
	keys := splitCSVNonEmpty(in.SensitiveKeysCSV, in.SensitiveKeys)
	if len(keys) == 0 {
		keys = def.SensitiveKeys
	}
	kCohort := in.KAnonymityMinCohort
	if kCohort <= 0 {
		kCohort = def.KAnonymityMinCohort
	}
	maxEps := in.MaxEpsilon
	if maxEps <= 0 {
		maxEps = def.MaxEpsilon
	}
	maxDelta := in.MaxDelta
	if maxDelta <= 0 || maxDelta >= 1 {
		maxDelta = def.MaxDelta
	}
	perEps := in.PerReleaseEpsilon
	if perEps <= 0 || perEps > maxEps {
		perEps = 0.25
		if perEps > maxEps {
			perEps = maxEps / 4.0
		}
	}

	existing, _ := getScopedByID[domain.PrivacyPipelinePolicyRecord](ctx, s.Core.DB, domain.TablePrivacyPipelines, org.OrgID, org.OrgID)
	rec := domain.PrivacyPipelinePolicyRecord{
		PipelineID:          "priv_" + org.OrgID,
		OrgID:               org.OrgID,
		Enabled:             in.Enabled,
		Mode:                mode,
		SensitiveKeys:       keys,
		ScrubEmails:         in.ScrubEmails,
		ScrubBearerTokens:   in.ScrubBearerTokens,
		ScrubCreditCards:    in.ScrubCreditCards,
		ScrubSSNs:           in.ScrubSSNs,
		ScrubIPv4:           in.ScrubIPv4,
		KAnonymityMinCohort: kCohort,
		MaxEpsilon:          maxEps,
		MaxDelta:            maxDelta,
		PerReleaseEpsilon:   perEps,
		PayloadsScrubbed:    existing.PayloadsScrubbed,
		TokensRedacted:      existing.TokensRedacted,
		CohortsSuppressed:   existing.CohortsSuppressed,
		RecentReceipts:      existing.RecentReceipts,
		UpdatedBy:           actor.Email,
		UpdatedAt:           time.Now().UTC(),
	}

	primPol := toPrimitivePrivacyPolicy(rec)
	metrics, err := s.PrivacyRegistry.SetPolicy(primPol)
	if err != nil {
		return domain.PrivacyPipelinePolicyRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	rec.RemainingEpsilon = metrics.RemainingEpsilon
	rec.RemainingDelta = metrics.RemainingDelta

	// Push active privacy policy to all online servers in this organization
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	for _, srv := range servers {
		if srv.State != domain.ServerOnline || strings.TrimSpace(srv.RPCAddr) == "" {
			continue
		}
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var hResp agent.ConfigureHostPrivacyPipelineResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureHostPrivacyPipeline", agent.ConfigureHostPrivacyPipelineReq{
				ScopeID: org.OrgID,
				Policy:  primPol,
			}, &hResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("priv-cfg:%s:%d", srv.ServerID, rec.UpdatedAt.UnixNano()),
			})
			_ = cli.Close()
		}
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TablePrivacyPipelines, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.PrivacyPipelinePolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "privacy_pipeline", rec.PipelineID, "privacy.configure", "allow",
		fmt.Sprintf("configured PII redaction pipeline (mode=%s, k=%d, max_eps=%.2f)", rec.Mode, rec.KAnonymityMinCohort, rec.MaxEpsilon))
	return rec, nil
}

// ScrubOrgTelemetryPayload scrubs PII/secrets, enforces k-anonymity, releases Laplace DP noisy telemetry,
// and persists a verified HMAC-SHA256 RedactionReceipt.
func (s *Service) ScrubOrgTelemetryPayload(
	ctx context.Context,
	actor *domain.User,
	in ScrubTelemetryPayloadInput,
) (domain.PrivacyRedactionReceiptItem, domain.PrivacyPipelinePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "privacy.scrub")
	if err != nil {
		return domain.PrivacyRedactionReceiptItem{}, domain.PrivacyPipelinePolicyRecord{}, err
	}
	rec, err := getScopedByID[domain.PrivacyPipelinePolicyRecord](ctx, s.Core.DB, domain.TablePrivacyPipelines, org.OrgID, org.OrgID)
	if err != nil || !rec.Enabled {
		// Auto-initialize default policy if not yet configured so interactive scrubbing works seamlessly
		rec, err = s.ConfigureOrgPrivacyPipeline(ctx, actor, ConfigurePrivacyPipelineInput{
			OrgID:               org.OrgID,
			Enabled:             true,
			Mode:                "tokenize_hmac",
			ScrubEmails:         true,
			ScrubBearerTokens:   true,
			ScrubCreditCards:    true,
			ScrubSSNs:           true,
			ScrubIPv4:           true,
			KAnonymityMinCohort: 5,
			MaxEpsilon:          4.0,
			MaxDelta:            1e-5,
			PerReleaseEpsilon:   0.25,
		})
		if err != nil {
			return domain.PrivacyRedactionReceiptItem{}, domain.PrivacyPipelinePolicyRecord{}, err
		}
	}

	// Ensure in-memory registry is hydrated after any restart
	if !s.PrivacyRegistry.Metrics(org.OrgID).Enabled {
		_, _ = s.PrivacyRegistry.SetPolicy(toPrimitivePrivacyPolicy(rec))
	}

	var (
		rcpt             privacy.RedactionReceipt
		verified         bool
		scrubbedOnHostID string
		executedOnHost   bool
	)

	// Prefer executing on the requested or first online HostAgent so host-side edge telemetry scrubbing is proven live!
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	for _, srv := range servers {
		if strings.TrimSpace(in.ServerID) != "" && srv.ServerID != strings.TrimSpace(in.ServerID) {
			continue
		}
		if srv.State != domain.ServerOnline || strings.TrimSpace(srv.RPCAddr) == "" {
			continue
		}
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			// Ensure HostAgent has the policy installed
			var cfgResp agent.ConfigureHostPrivacyPipelineResp
			_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureHostPrivacyPipeline", agent.ConfigureHostPrivacyPipelineReq{
				ScopeID: org.OrgID,
				Policy:  toPrimitivePrivacyPolicy(rec),
			}, &cfgResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("priv-ensure:%s:%s", srv.ServerID, rec.PipelineID),
			})
			var sResp agent.ScrubHostTelemetryPayloadResp
			opID := genID("scrub")
			sErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ScrubHostTelemetryPayload", agent.ScrubHostTelemetryPayloadReq{
				ScopeID:     org.OrgID,
				Payload:     in.Payload,
				RawMetric:   in.RawMetric,
				CohortCount: in.CohortCount,
			}, &sResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("priv-scrub:%s:%s", srv.ServerID, opID),
			})
			_ = cli.Close()
			if sErr == nil {
				rcpt = sResp.Receipt
				verified = sResp.VerifiedReceipt
				scrubbedOnHostID = sResp.HostID
				executedOnHost = true
				// Charge local accountant too so control-plane RemainingEpsilon stays synchronized
				_, _ = s.PrivacyRegistry.ScrubAndAggregate(org.OrgID, in.Payload, in.RawMetric, in.CohortCount)
				break
			}
		}
	}

	if !executedOnHost {
		rcpt, err = s.PrivacyRegistry.ScrubAndAggregate(org.OrgID, in.Payload, in.RawMetric, in.CohortCount)
		if err != nil {
			return domain.PrivacyRedactionReceiptItem{}, domain.PrivacyPipelinePolicyRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		verified = s.PrivacyRegistry.VerifyReceipt(rcpt)
	}

	metrics := s.PrivacyRegistry.Metrics(org.OrgID)
	item := domain.PrivacyRedactionReceiptItem{
		ReceiptID:            rcpt.ReceiptID,
		Mode:                 rcpt.Mode,
		InputDigestSHA256:    rcpt.InputDigestSHA256,
		RedactedDigestSHA256: rcpt.RedactedDigestSHA256,
		RedactedText:         rcpt.RedactedText,
		TotalRedactions:      rcpt.TotalRedactions,
		CountsByCategory:     rcpt.CountsByCategory,
		CohortCount:          rcpt.CohortCount,
		KAnonymitySatisfied:  rcpt.KAnonymitySatisfied,
		SuppressedMetric:     rcpt.SuppressedMetric,
		RawMetric:            rcpt.RawMetric,
		DPNoisyMetric:        rcpt.DPNoisyMetric,
		EpsilonConsumed:      rcpt.EpsilonConsumed,
		RemainingEpsilon:     metrics.RemainingEpsilon,
		ReceiptVerified:      verified,
		ReceiptHMAC:          rcpt.ReceiptHMAC,
		ScrubbedOnHostID:     scrubbedOnHostID,
		ScrubbedAt:           rcpt.ScrubbedAt,
	}

	rec.PayloadsScrubbed++
	rec.TokensRedacted += int64(item.TotalRedactions)
	if item.SuppressedMetric {
		rec.CohortsSuppressed++
	}
	rec.RemainingEpsilon = metrics.RemainingEpsilon
	rec.RemainingDelta = metrics.RemainingDelta
	rec.RecentReceipts = append([]domain.PrivacyRedactionReceiptItem{item}, rec.RecentReceipts...)
	if len(rec.RecentReceipts) > 8 {
		rec.RecentReceipts = rec.RecentReceipts[:8]
	}
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TablePrivacyPipelines, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.PrivacyRedactionReceiptItem{}, domain.PrivacyPipelinePolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "privacy_pipeline", rec.PipelineID, "privacy.scrub", "allow",
		fmt.Sprintf("scrubbed %d PII tokens (cohort=%d, suppressed=%t, verified=%t)", item.TotalRedactions, item.CohortCount, item.SuppressedMetric, item.ReceiptVerified))
	return item, rec, nil
}

// GetOrgPrivacyPipeline returns the organization's Zero-Knowledge PII & DP redaction pipeline record.
func (s *Service) GetOrgPrivacyPipeline(ctx context.Context, actor *domain.User, orgID string) (domain.PrivacyPipelinePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "privacy.read")
	if err != nil {
		return domain.PrivacyPipelinePolicyRecord{}, err
	}
	rec, err := getScopedByID[domain.PrivacyPipelinePolicyRecord](ctx, s.Core.DB, domain.TablePrivacyPipelines, org.OrgID, org.OrgID)
	if err != nil {
		def := privacy.DefaultPIIRedactionPolicy(org.OrgID)
		return domain.PrivacyPipelinePolicyRecord{
			PipelineID:          "priv_" + org.OrgID,
			OrgID:               org.OrgID,
			Enabled:             false,
			Mode:                def.Mode,
			SensitiveKeys:       def.SensitiveKeys,
			ScrubEmails:         true,
			ScrubBearerTokens:   true,
			ScrubCreditCards:    true,
			ScrubSSNs:           true,
			ScrubIPv4:           true,
			KAnonymityMinCohort: def.KAnonymityMinCohort,
			MaxEpsilon:          def.MaxEpsilon,
			MaxDelta:            def.MaxDelta,
			PerReleaseEpsilon:   def.PerReleaseEpsilon,
			RemainingEpsilon:    def.MaxEpsilon,
			RemainingDelta:      def.MaxDelta,
		}, nil
	}
	return rec, nil
}

// ============================================================================
// Pillar 2: Datalog / Rego-Style Declarative Policy-as-Code Gatekeeper
// ============================================================================

// ConfigureAdmissionPolicyInput installs or updates a signed Datalog / Rego-style Admission Gatekeeper bundle.
type ConfigureAdmissionPolicyInput struct {
	OrgID           string `json:"org_id"`
	BundleID        string `json:"bundle_id,omitempty"`
	Version         string `json:"version,omitempty"`
	Enabled         bool   `json:"enabled"`
	EnforceOnDeploy bool   `json:"enforce_on_deploy"`
	Source          string `json:"source"`
}

// EvaluateAdmissionPolicyInput evaluates a deployment, route, or server workload against the active Datalog bundle.
type EvaluateAdmissionPolicyInput struct {
	OrgID              string `json:"org_id"`
	EnvID              string `json:"env_id,omitempty"`
	Subject            string `json:"subject,omitempty"`
	ActorRole          string `json:"actor_role,omitempty"`
	Action             string `json:"action"`
	Resource           string `json:"resource"`
	EnvironmentKind    string `json:"environment_kind"`
	HasPQCSignature    bool   `json:"has_pqc_signature"`
	EnclavePCRVerified bool   `json:"enclave_pcr_verified"`
	EgressRestricted   bool   `json:"egress_restricted"`
	SandboxEnforced    bool   `json:"sandbox_enforced"`
	PublicCIDRExposed  bool   `json:"public_cidr_exposed"`
	ReplicaCount       int    `json:"replica_count"`
}

func flattenProofNodes(nodes []policy.ProofNode) []domain.AdmissionProofStepItem {
	var out []domain.AdmissionProofStepItem
	seen := make(map[string]bool)
	var walk func(ns []policy.ProofNode)
	walk = func(ns []policy.ProofNode) {
		for _, n := range ns {
			key := n.Fact + "|" + n.Rule
			if n.Fact != "" && !seen[key] {
				seen[key] = true
				out = append(out, domain.AdmissionProofStepItem{
					Fact: n.Fact,
					Rule: n.Rule,
				})
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	return out
}

// ConfigureOrgAdmissionPolicy compiles, signs, and activates an organization's Datalog / Rego Policy-as-Code bundle.
func (s *Service) ConfigureOrgAdmissionPolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureAdmissionPolicyInput,
) (domain.AdmissionPolicyBundleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "policy_gatekeeper.configure")
	if err != nil {
		return domain.AdmissionPolicyBundleRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.AdmissionPolicyBundleRecord{}, err
	}

	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = policy.DefaultProductionGatekeeperSource()
	}
	bundleID := defaultStr(strings.TrimSpace(in.BundleID), "bndl_"+org.Slug)
	ver := defaultStr(strings.TrimSpace(in.Version), "v1.0.0")

	sum, err := s.Gatekeeper.InstallBundle(org.OrgID, policy.Bundle{
		ID:      bundleID,
		Version: ver,
		Source:  src,
	})
	if err != nil {
		return domain.AdmissionPolicyBundleRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	existing, _ := getScopedByID[domain.AdmissionPolicyBundleRecord](ctx, s.Core.DB, domain.TableAdmissionPolicies, org.OrgID, org.OrgID)
	rec := domain.AdmissionPolicyBundleRecord{
		PolicyID:           "pol_" + org.OrgID,
		OrgID:              org.OrgID,
		BundleID:           sum.BundleID,
		Version:            sum.Version,
		Enabled:            in.Enabled,
		EnforceOnDeploy:    in.EnforceOnDeploy,
		Source:             sum.Source,
		RuleCount:          sum.RuleCount,
		FactCount:          sum.FactCount,
		SourceDigestSHA256: sum.SourceDigestSHA256,
		Signature:          sum.Signature,
		EvaluatedCount:     existing.EvaluatedCount,
		AllowedCount:       existing.AllowedCount,
		DeniedCount:        existing.DeniedCount,
		RecentVerdicts:     existing.RecentVerdicts,
		UpdatedBy:          actor.Email,
		UpdatedAt:          time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAdmissionPolicies, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.AdmissionPolicyBundleRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "admission_policy", rec.PolicyID, "policy_gatekeeper.configure", "allow",
		fmt.Sprintf("installed signed Datalog bundle %s@%s (%d rules, digest=%s)", rec.BundleID, rec.Version, rec.RuleCount, rec.SourceDigestSHA256[:12]))
	return rec, nil
}

// EvaluateOrgAdmissionPolicy evaluates a candidate deployment/network spec against the organization's Datalog bundle
// and returns the allow/deny verdict with its full proof-tree derivation trace.
func (s *Service) EvaluateOrgAdmissionPolicy(
	ctx context.Context,
	actor *domain.User,
	in EvaluateAdmissionPolicyInput,
) (domain.AdmissionEvalVerdictItem, domain.AdmissionPolicyBundleRecord, error) {
	org, mem, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleViewer, "policy_gatekeeper.evaluate")
	if err != nil {
		return domain.AdmissionEvalVerdictItem{}, domain.AdmissionPolicyBundleRecord{}, err
	}

	rec, err := getScopedByID[domain.AdmissionPolicyBundleRecord](ctx, s.Core.DB, domain.TableAdmissionPolicies, org.OrgID, org.OrgID)
	if err != nil {
		// Initialize default signed bundle if none persisted yet
		sum, iErr := s.Gatekeeper.InstallBundle(org.OrgID, policy.Bundle{
			ID:      "bndl_" + org.Slug,
			Version: "v1.0.0",
			Source:  policy.DefaultProductionGatekeeperSource(),
		})
		if iErr != nil {
			return domain.AdmissionEvalVerdictItem{}, domain.AdmissionPolicyBundleRecord{}, iErr
		}
		rec = domain.AdmissionPolicyBundleRecord{
			PolicyID:           "pol_" + org.OrgID,
			OrgID:              org.OrgID,
			BundleID:           sum.BundleID,
			Version:            sum.Version,
			Enabled:            true,
			Source:             sum.Source,
			RuleCount:          sum.RuleCount,
			FactCount:          sum.FactCount,
			SourceDigestSHA256: sum.SourceDigestSHA256,
			Signature:          sum.Signature,
			UpdatedBy:          actor.Email,
			UpdatedAt:          time.Now().UTC(),
		}
	} else if _, sErr := s.Gatekeeper.Summary(org.OrgID); sErr != nil {
		_, _ = s.Gatekeeper.InstallBundle(org.OrgID, policy.Bundle{
			ID:      rec.BundleID,
			Version: rec.Version,
			Source:  rec.Source,
		})
	}

	subj := defaultStr(strings.TrimSpace(in.Subject), actor.Email)
	role := defaultStr(strings.TrimSpace(in.ActorRole), mem.Role)
	act := defaultStr(strings.TrimSpace(in.Action), "deploy")
	res := strings.TrimSpace(in.Resource)
	envKind := strings.TrimSpace(in.EnvironmentKind)

	// Enrich resource name if EnvID supplied
	if strings.TrimSpace(in.EnvID) != "" {
		if env, eErr := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID); eErr == nil {
			if res == "" {
				res = "env:" + env.Name + "/" + env.Domain
			}
			if envKind == "" {
				envKind = env.Kind
			}
		}
	}
	if res == "" {
		res = "env:production/api"
	}
	if envKind == "" {
		envKind = "production"
	}

	verdict, err := s.Gatekeeper.EvaluateAdmission(org.OrgID, policy.AdmissionWorkloadSpec{
		Subject:            subj,
		Action:             act,
		Resource:           res,
		TenantID:           org.OrgID,
		ActorRole:          role,
		EnvironmentKind:    envKind,
		HasPQCSignature:    in.HasPQCSignature,
		EnclavePCRVerified: in.EnclavePCRVerified,
		EgressRestricted:   in.EgressRestricted,
		SandboxEnforced:    in.SandboxEnforced,
		PublicCIDRExposed:  in.PublicCIDRExposed,
		ReplicaCount:       max(1, in.ReplicaCount),
	})
	if err != nil {
		return domain.AdmissionEvalVerdictItem{}, domain.AdmissionPolicyBundleRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	item := domain.AdmissionEvalVerdictItem{
		EvalID:       genID("adm"),
		Subject:      verdict.Subject,
		ActorRole:    role,
		Action:       verdict.Action,
		Resource:     verdict.Resource,
		EnvKind:      envKind,
		Allowed:      verdict.Allowed,
		Verdict:      verdict.Verdict,
		DenyReasons:  verdict.DenyReasons,
		MatchedRules: verdict.MatchedRules,
		InputFacts:   verdict.InputFacts,
		ProofSteps:   flattenProofNodes(verdict.ProofTree),
		DerivedCount: verdict.DerivedCount,
		VerdictHMAC:  verdict.VerdictHMAC,
		EvaluatedAt:  verdict.EvaluatedAt,
	}

	rec.EvaluatedCount++
	if item.Allowed {
		rec.AllowedCount++
	} else {
		rec.DeniedCount++
	}
	rec.RecentVerdicts = append([]domain.AdmissionEvalVerdictItem{item}, rec.RecentVerdicts...)
	if len(rec.RecentVerdicts) > 8 {
		rec.RecentVerdicts = rec.RecentVerdicts[:8]
	}
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableAdmissionPolicies, org.OrgID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	})

	auditDecision := "allow"
	if !item.Allowed {
		auditDecision = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "admission_policy", rec.PolicyID, "policy_gatekeeper.evaluate", auditDecision,
		fmt.Sprintf("gatekeeper verdict=%s for %s %s (reasons=%s)", item.Verdict, item.Action, item.Resource, strings.Join(item.DenyReasons, ",")))
	return item, rec, nil
}

// GetOrgAdmissionPolicy returns the active Datalog / Rego Policy-as-Code bundle for an organization.
func (s *Service) GetOrgAdmissionPolicy(ctx context.Context, actor *domain.User, orgID string) (domain.AdmissionPolicyBundleRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "policy_gatekeeper.read")
	if err != nil {
		return domain.AdmissionPolicyBundleRecord{}, err
	}
	rec, err := getScopedByID[domain.AdmissionPolicyBundleRecord](ctx, s.Core.DB, domain.TableAdmissionPolicies, org.OrgID, org.OrgID)
	if err != nil {
		src := policy.DefaultProductionGatekeeperSource()
		prog, _ := policy.ParseProgram(src)
		ruleCnt := 0
		if prog != nil {
			ruleCnt = len(prog.Rules)
		}
		return domain.AdmissionPolicyBundleRecord{
			PolicyID: "pol_" + org.OrgID,
			OrgID:    org.OrgID,
			BundleID: "bndl_" + org.Slug,
			Version:  "v1.0.0",
			Enabled:  false,
			Source:   src,
			RuleCount: ruleCnt,
		}, nil
	}
	return rec, nil
}

// ============================================================================
// Pillar 3: CRDT Multi-Master Edge Config & Session State Convergence
// ============================================================================

// MutateCRDTMeshInput applies a conflict-free write or partition toggle to an edge replica in an environment's CRDT mesh.
type MutateCRDTMeshInput struct {
	OrgID       string `json:"org_id"`
	EnvID       string `json:"env_id"`
	ReplicaID   string `json:"replica_id"`
	Region      string `json:"region,omitempty"`
	Kind        string `json:"kind"` // "set_register", "add_set", "remove_set", "inc_counter", "toggle_partition"
	Key         string `json:"key,omitempty"`
	Value       string `json:"value,omitempty"`
	Delta       int64  `json:"delta,omitempty"`
	Partitioned *bool  `json:"partitioned,omitempty"`
}

func (s *Service) ensureEnvCRDTTopology(ctx context.Context, orgID string, env domain.Environment) []domain.Server {
	_, _ = s.CRDTMesh.EnsureReplica(env.EnvID, "control-plane-hub", "us-east")
	_, _ = s.CRDTMesh.EnsureReplica(env.EnvID, "edge-eu-west", "eu-west")
	_, _ = s.CRDTMesh.EnsureReplica(env.EnvID, "edge-ap-south", "ap-south")

	var targetServers []domain.Server
	for _, srvID := range env.EffectiveServerIDs() {
		if srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID); err == nil {
			repID := defaultStr(strings.TrimSpace(srv.AgentHostID), srv.ServerID)
			_, _ = s.CRDTMesh.EnsureReplica(env.EnvID, repID, defaultStr(srv.Region, "us-east"))
			targetServers = append(targetServers, srv)
		}
	}
	return targetServers
}

func crdtReportToRecord(orgID, envID, updatedBy string, rep crdt.EdgeMeshConvergenceReport, servers []domain.Server) domain.CRDTMeshStateRecord {
	hostByRep := make(map[string]string)
	for _, srv := range servers {
		repID := defaultStr(strings.TrimSpace(srv.AgentHostID), srv.ServerID)
		hostByRep[repID] = srv.ServerID
	}
	items := make([]domain.CRDTMeshReplicaItem, 0, len(rep.Replicas))
	for _, r := range rep.Replicas {
		items = append(items, domain.CRDTMeshReplicaItem{
			ReplicaID:      r.ReplicaID,
			HostID:         hostByRep[r.ReplicaID],
			Region:         r.Region,
			Partitioned:    r.Partitioned,
			MerkleDigest:   r.MerkleDigest,
			OpCount:        r.OpCount,
			RegisterCount:  r.RegisterCount,
			ActiveSetItems: r.ActiveSetItems,
			Registers:      r.Registers,
			Sets:           r.Sets,
			Counters:       r.Counters,
			LastSyncedAt:   r.LastSyncedAt,
		})
	}
	return domain.CRDTMeshStateRecord{
		MeshID:           "crdt_" + envID,
		OrgID:            orgID,
		EnvID:            envID,
		Converged:        rep.Converged,
		ConnectedSynced:  rep.ConnectedSynced,
		ReplicaCount:     rep.ReplicaCount,
		PartitionedCount: rep.PartitionedCount,
		UniqueDigests:    rep.UniqueDigests,
		ConsensusDigest:  rep.ConsensusDigest,
		LastDeltasSynced: rep.DeltasExchanged,
		LastOpsApplied:   rep.OpsApplied,
		Replicas:         items,
		UpdatedBy:        updatedBy,
		UpdatedAt:        time.Now().UTC(),
	}
}

// MutateEnvCRDTMesh applies a conflict-free LWWRegister / ORSet / PNCounter write or network partition toggle
// on any replica in an environment's multi-master CRDT mesh (including live customer HostAgents).
func (s *Service) MutateEnvCRDTMesh(
	ctx context.Context,
	actor *domain.User,
	in MutateCRDTMeshInput,
) (domain.CRDTMeshStateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "crdt_mesh.mutate")
	if err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.CRDTMeshStateRecord{}, ErrNotFound
	}

	targetServers := s.ensureEnvCRDTTopology(ctx, org.OrgID, env)
	repID := defaultStr(strings.TrimSpace(in.ReplicaID), "control-plane-hub")
	kind := strings.ToLower(strings.TrimSpace(in.Kind))

	if kind == "toggle_partition" || in.Partitioned != nil {
		part := true
		if in.Partitioned != nil {
			part = *in.Partitioned
		}
		if _, err := s.CRDTMesh.SetPartitioned(env.EnvID, repID, part); err != nil {
			return domain.CRDTMeshStateRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		// Mirror partition flag onto matching HostAgent if this replica is a live server
		for _, srv := range targetServers {
			hostRep := defaultStr(strings.TrimSpace(srv.AgentHostID), srv.ServerID)
			if (hostRep == repID || srv.ServerID == repID) && srv.State == domain.ServerOnline && srv.RPCAddr != "" {
				if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
					var hResp agent.MutateHostCRDTStateResp
					_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "MutateHostCRDTState", agent.MutateHostCRDTStateReq{
						EnvID:       env.EnvID,
						Region:      srv.Region,
						Partitioned: &part,
					}, &hResp, rpc.CallOptions{
						Version:        agent.AgentContractV2,
						Idempotent:     true,
						IdempotencyKey: fmt.Sprintf("crdt-part:%s:%t:%d", srv.ServerID, part, time.Now().UnixNano()),
					})
					_ = cli.Close()
				}
			}
		}
	} else {
		mut := crdt.EdgeMeshMutation{
			MeshID:    env.EnvID,
			ReplicaID: repID,
			Region:    in.Region,
			Kind:      kind,
			Key:       strings.TrimSpace(in.Key),
			Value:     in.Value,
			Delta:     in.Delta,
		}
		// If targeting a live HostAgent replica, execute mutation directly on HostAgent first and import its causal delta into coordinator replica!
		mutatedOnHost := false
		for _, srv := range targetServers {
			hostRep := defaultStr(strings.TrimSpace(srv.AgentHostID), srv.ServerID)
			if (hostRep == repID || srv.ServerID == repID) && srv.State == domain.ServerOnline && srv.RPCAddr != "" {
				if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
					var hResp agent.MutateHostCRDTStateResp
					mErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "MutateHostCRDTState", agent.MutateHostCRDTStateReq{
						EnvID:    env.EnvID,
						Region:   defaultStr(in.Region, srv.Region),
						Mutation: &mut,
					}, &hResp, rpc.CallOptions{
						Version:        agent.AgentContractV2,
						Idempotent:     true,
						IdempotencyKey: fmt.Sprintf("crdt-mut:%s:%s", srv.ServerID, genID("op")),
					})
					_ = cli.Close()
					if mErr == nil {
						if strings.TrimSpace(hResp.DeltaJSON) != "" {
							var hostDelta crdt.DeltaBatch
							if json.Unmarshal([]byte(hResp.DeltaJSON), &hostDelta) == nil {
								_, _, _ = s.CRDTMesh.ImportDelta(env.EnvID, hostRep, defaultStr(in.Region, srv.Region), hostDelta)
							}
						}
						mutatedOnHost = true
						break
					}
				}
			}
		}
		if !mutatedOnHost {
			if _, err := s.CRDTMesh.ApplyMutation(mut); err != nil {
				return domain.CRDTMeshStateRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
			}
		}
	}

	rep, err := s.CRDTMesh.Status(env.EnvID)
	if err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	rec := crdtReportToRecord(org.OrgID, env.EnvID, actor.Email, rep, targetServers)
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableCRDTMeshes, env.EnvID, map[string]string{
		"env_id":      env.EnvID,
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crdt_mesh", rec.MeshID, "crdt_mesh.mutate", "allow",
		fmt.Sprintf("applied CRDT %s on replica %s (converged=%t, unique_digests=%d)", kind, repID, rec.Converged, rec.UniqueDigests))
	return rec, nil
}

// SyncEnvCRDTMesh runs bidirectional causal DeltaBatch anti-entropy across all non-partitioned replicas
// (including live customer HostAgents) and verifies SHA-256 Merkle digest convergence.
func (s *Service) SyncEnvCRDTMesh(
	ctx context.Context,
	actor *domain.User,
	orgID, envID string,
) (domain.CRDTMeshStateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "crdt_mesh.sync")
	if err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.CRDTMeshStateRecord{}, ErrNotFound
	}

	targetServers := s.ensureEnvCRDTTopology(ctx, org.OrgID, env)

	// Pass 1: Sync coordinator mesh internally among non-partitioned replicas
	rep1, err := s.CRDTMesh.SyncAntiEntropy(env.EnvID)
	if err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}

	// Pass 2: Exchange causal DeltaBatches with every online, non-partitioned HostAgent
	partitionedSet := make(map[string]bool)
	for _, r := range rep1.Replicas {
		if r.Partitioned {
			partitionedSet[r.ReplicaID] = true
		}
	}

	hostDeltas := 0
	hostOps := 0
	for _, srv := range targetServers {
		hostRep := defaultStr(strings.TrimSpace(srv.AgentHostID), srv.ServerID)
		if partitionedSet[hostRep] || srv.State != domain.ServerOnline || srv.RPCAddr == "" {
			continue
		}
		hubDelta, eErr := s.CRDTMesh.ExportDelta(env.EnvID, "control-plane-hub", nil)
		if eErr != nil {
			continue
		}
		hubRaw, _ := json.Marshal(hubDelta)
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var syncResp agent.SyncHostCRDTDeltaResp
			sErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SyncHostCRDTDelta", agent.SyncHostCRDTDeltaReq{
				EnvID:            env.EnvID,
				Region:           defaultStr(srv.Region, "us-east"),
				InboundDeltaJSON: string(hubRaw),
			}, &syncResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("crdt-sync:%s:%s", srv.ServerID, genID("sync")),
			})
			_ = cli.Close()
			if sErr == nil {
				hostDeltas++
				hostOps += syncResp.AppliedOps
				if strings.TrimSpace(syncResp.OutboundDeltaJSON) != "" {
					var outDelta crdt.DeltaBatch
					if json.Unmarshal([]byte(syncResp.OutboundDeltaJSON), &outDelta) == nil {
						n, _, _ := s.CRDTMesh.ImportDelta(env.EnvID, hostRep, defaultStr(srv.Region, "us-east"), outDelta)
						hostOps += n
					}
				}
			}
		}
	}

	// Final pass: converge any newly imported host deltas across all connected replicas
	finalRep, err := s.CRDTMesh.SyncAntiEntropy(env.EnvID)
	if err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	finalRep.DeltasExchanged += rep1.DeltasExchanged + hostDeltas
	finalRep.OpsApplied += rep1.OpsApplied + hostOps

	rec := crdtReportToRecord(org.OrgID, env.EnvID, actor.Email, finalRep, targetServers)
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableCRDTMeshes, env.EnvID, map[string]string{
		"env_id":      env.EnvID,
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.CRDTMeshStateRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "crdt_mesh", rec.MeshID, "crdt_mesh.sync", "allow",
		fmt.Sprintf("synced CRDT mesh %s (converged=%t, consensus=%s, deltas=%d)", env.Name, rec.Converged, defaultStr(rec.ConsensusDigest, "none")[:min(12, len(rec.ConsensusDigest))], rec.LastDeltasSynced))
	return rec, nil
}

// ListOrgCRDTMeshes lists all persisted CRDT Multi-Master Edge State Meshes in an organization.
func (s *Service) ListOrgCRDTMeshes(ctx context.Context, actor *domain.User, orgID string) ([]domain.CRDTMeshStateRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "crdt_mesh.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CRDTMeshStateRecord](ctx, s.Core.DB, domain.TableCRDTMeshes, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: eBPF-Style Syscall & Process Behavioral Sandboxing Profiles
// ============================================================================

// ConfigureSandboxProfileInput configures a per-server behavioral capability & syscall sandbox profile.
type ConfigureSandboxProfileInput struct {
	OrgID                    string   `json:"org_id"`
	ServerID                 string   `json:"server_id"`
	Enabled                  bool     `json:"enabled"`
	Mode                     string   `json:"mode"` // "enforce" or "audit_only"
	AllowedExecPathsCSV      string   `json:"allowed_exec_paths_csv,omitempty"`
	AllowedExecPaths         []string `json:"allowed_exec_paths,omitempty"`
	AllowedWritePrefixesCSV  string   `json:"allowed_write_prefixes_csv,omitempty"`
	AllowedWritePrefixes     []string `json:"allowed_write_prefixes,omitempty"`
	AllowedNetPortsCSV       string   `json:"allowed_net_ports_csv,omitempty"`
	AllowedNetPorts          []int    `json:"allowed_net_ports,omitempty"`
	DeniedSyscallsCSV        string   `json:"denied_syscalls_csv,omitempty"`
	DeniedSyscalls           []string `json:"denied_syscalls,omitempty"`
	AutoQuarantineOnCritical bool     `json:"auto_quarantine_on_critical"`
	ReleaseQuarantine        bool     `json:"release_quarantine,omitempty"`
	WorkloadID               string   `json:"workload_id,omitempty"`
}

// AuditSandboxEventInput evaluates an observed or synthetic syscall/exec/fs/net event against a server's sandbox profile.
type AuditSandboxEventInput struct {
	OrgID      string `json:"org_id"`
	ServerID   string `json:"server_id"`
	WorkloadID string `json:"workload_id"`
	Category   string `json:"category"` // "syscall", "exec", "file_write", "net_connect"
	Syscall    string `json:"syscall,omitempty"`
	TargetPath string `json:"target_path,omitempty"`
	TargetPort int    `json:"target_port,omitempty"`
}

func parsePortsCSV(csv string, explicit []int, fallback []int) []int {
	if len(explicit) > 0 {
		return explicit
	}
	var out []int
	for _, tok := range strings.Split(csv, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if p, err := strconv.Atoi(tok); err == nil && p >= 1 && p <= 65535 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

func toPrimitiveSandboxProfile(rec domain.BehavioralSandboxProfileRecord) security.BehavioralSandboxProfile {
	return security.BehavioralSandboxProfile{
		ScopeID:                  rec.ServerID,
		Enabled:                  rec.Enabled,
		Mode:                     rec.Mode,
		AllowedExecPaths:         rec.AllowedExecPaths,
		AllowedWritePrefixes:     rec.AllowedWritePrefixes,
		AllowedNetPorts:          rec.AllowedNetPorts,
		DeniedSyscalls:           rec.DeniedSyscalls,
		AutoQuarantineOnCritical: rec.AutoQuarantineOnCritical,
	}
}

func applySandboxMetricsToRecord(rec *domain.BehavioralSandboxProfileRecord, m security.BehavioralSandboxMetrics) {
	rec.Quarantined = m.Quarantined
	rec.QuarantinedWorkloads = m.QuarantinedWorkloads
	rec.EvaluatedCount = m.EvaluatedCount
	rec.AllowedCount = m.AllowedCount
	rec.BlockedCount = m.BlockedCount
	rec.CriticalViolationCount = m.CriticalViolationCount
	rec.AuditedCount = m.AuditedCount
	evs := make([]domain.SandboxViolationItem, 0, min(10, len(m.RecentEvents)))
	for i := 0; i < len(m.RecentEvents) && i < 10; i++ {
		e := m.RecentEvents[i]
		evs = append(evs, domain.SandboxViolationItem{
			Allowed:     e.Allowed,
			Action:      e.Action,
			Severity:    e.Severity,
			Category:    e.Category,
			Subject:     e.Subject,
			WorkloadID:  e.WorkloadID,
			MatchedRule: e.MatchedRule,
			Reason:      e.Reason,
			Quarantined: e.Quarantined,
			ReceiptHMAC: e.ReceiptHMAC,
			EvaluatedAt: e.EvaluatedAt,
		})
	}
	rec.RecentEvents = evs
}

// ConfigureServerSandboxProfile installs, updates, or unquarantines a BehavioralSandboxProfile on a target server.
func (s *Service) ConfigureServerSandboxProfile(
	ctx context.Context,
	actor *domain.User,
	in ConfigureSandboxProfileInput,
) (domain.BehavioralSandboxProfileRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "sandbox.configure")
	if err != nil {
		return domain.BehavioralSandboxProfileRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.BehavioralSandboxProfileRecord{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ServerID), org.OrgID)
	if err != nil {
		return domain.BehavioralSandboxProfileRecord{}, ErrNotFound
	}

	existing, exErr := getScopedByID[domain.BehavioralSandboxProfileRecord](ctx, s.Core.DB, domain.TableSandboxProfiles, srv.ServerID, org.OrgID)
	if in.ReleaseQuarantine && exErr == nil {
		m := s.SandboxRegistry.ReleaseQuarantine(srv.ServerID, in.WorkloadID)
		if srv.State == domain.ServerOnline && srv.RPCAddr != "" {
			if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
				var hResp agent.ConfigureHostSandboxProfileResp
				if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureHostSandboxProfile", agent.ConfigureHostSandboxProfileReq{
					ScopeID:           srv.ServerID,
					ReleaseQuarantine: true,
					WorkloadID:        in.WorkloadID,
				}, &hResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("sb-rel:%s:%d", srv.ServerID, time.Now().UnixNano()),
				}); rErr == nil {
					m = hResp.Metrics
				}
				_ = cli.Close()
			}
		}
		applySandboxMetricsToRecord(&existing, m)
		existing.Quarantined = false
		existing.QuarantinedWorkloads = nil
		existing.UpdatedBy = actor.Email
		existing.UpdatedAt = time.Now().UTC()
		raw, _ := json.Marshal(existing)
		_ = upsertRow(ctx, s.Core.DB, domain.TableSandboxProfiles, srv.ServerID, map[string]string{
			"server_id":   srv.ServerID,
			"org_id":      org.OrgID,
			"record_json": string(raw),
		})
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sandbox_profile", existing.ProfileID, "sandbox.release_quarantine", "allow",
			fmt.Sprintf("released behavioral sandbox quarantine on server %s", srv.Name))
		return existing, nil
	}

	def := security.DefaultBehavioralSandboxProfile(srv.ServerID)
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "audit_only" {
		mode = "enforce"
	}
	execPaths := splitCSVNonEmpty(in.AllowedExecPathsCSV, in.AllowedExecPaths)
	if len(execPaths) == 0 {
		execPaths = def.AllowedExecPaths
	}
	writePrefixes := splitCSVNonEmpty(in.AllowedWritePrefixesCSV, in.AllowedWritePrefixes)
	if len(writePrefixes) == 0 {
		writePrefixes = def.AllowedWritePrefixes
	}
	ports := parsePortsCSV(in.AllowedNetPortsCSV, in.AllowedNetPorts, def.AllowedNetPorts)
	deniedSyscalls := splitCSVNonEmpty(in.DeniedSyscallsCSV, in.DeniedSyscalls)
	if len(deniedSyscalls) == 0 {
		deniedSyscalls = def.DeniedSyscalls
	}

	rec := domain.BehavioralSandboxProfileRecord{
		ProfileID:                "sbx_" + srv.ServerID,
		OrgID:                    org.OrgID,
		ServerID:                 srv.ServerID,
		ServerName:               srv.Name,
		Enabled:                  in.Enabled,
		Mode:                     mode,
		AllowedExecPaths:         execPaths,
		AllowedWritePrefixes:     writePrefixes,
		AllowedNetPorts:          ports,
		DeniedSyscalls:           deniedSyscalls,
		AutoQuarantineOnCritical: in.AutoQuarantineOnCritical,
		UpdatedBy:                actor.Email,
		UpdatedAt:                time.Now().UTC(),
	}

	primProf := toPrimitiveSandboxProfile(rec)
	m, err := s.SandboxRegistry.SetProfile(primProf)
	if err != nil {
		return domain.BehavioralSandboxProfileRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	if srv.State == domain.ServerOnline && srv.RPCAddr != "" {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			var hResp agent.ConfigureHostSandboxProfileResp
			if rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureHostSandboxProfile", agent.ConfigureHostSandboxProfileReq{
				ScopeID: srv.ServerID,
				Profile: primProf,
			}, &hResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("sb-cfg:%s:%d", srv.ServerID, rec.UpdatedAt.UnixNano()),
			}); rErr == nil {
				m = hResp.Metrics
			}
			_ = cli.Close()
		}
	}

	applySandboxMetricsToRecord(&rec, m)
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSandboxProfiles, srv.ServerID, map[string]string{
		"server_id":   srv.ServerID,
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.BehavioralSandboxProfileRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sandbox_profile", rec.ProfileID, "sandbox.configure", "allow",
		fmt.Sprintf("configured behavioral sandbox profile on %s (mode=%s, auto_quarantine=%t)", srv.Name, rec.Mode, rec.AutoQuarantineOnCritical))
	return rec, nil
}

// AuditServerSandboxEvent evaluates a process/kernel behavioral event against a server's sandbox profile
// over TLS 1.3 HostAgent RPC and persists any quarantine or violation telemetry.
func (s *Service) AuditServerSandboxEvent(
	ctx context.Context,
	actor *domain.User,
	in AuditSandboxEventInput,
) (domain.SandboxViolationItem, domain.BehavioralSandboxProfileRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "sandbox.audit")
	if err != nil {
		return domain.SandboxViolationItem{}, domain.BehavioralSandboxProfileRecord{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ServerID), org.OrgID)
	if err != nil {
		return domain.SandboxViolationItem{}, domain.BehavioralSandboxProfileRecord{}, ErrNotFound
	}
	rec, err := getScopedByID[domain.BehavioralSandboxProfileRecord](ctx, s.Core.DB, domain.TableSandboxProfiles, srv.ServerID, org.OrgID)
	if err != nil || !rec.Enabled {
		rec, err = s.ConfigureServerSandboxProfile(ctx, actor, ConfigureSandboxProfileInput{
			OrgID:                    org.OrgID,
			ServerID:                 srv.ServerID,
			Enabled:                  true,
			Mode:                     "enforce",
			AutoQuarantineOnCritical: true,
		})
		if err != nil {
			return domain.SandboxViolationItem{}, domain.BehavioralSandboxProfileRecord{}, err
		}
	}

	if !s.SandboxRegistry.Metrics(srv.ServerID).Enabled {
		_, _ = s.SandboxRegistry.SetProfile(toPrimitiveSandboxProfile(rec))
	}

	ev := security.BehavioralEvent{
		WorkloadID: defaultStr(strings.TrimSpace(in.WorkloadID), "app-worker"),
		Category:   defaultStr(strings.TrimSpace(in.Category), "syscall"),
		Syscall:    strings.TrimSpace(in.Syscall),
		TargetPath: strings.TrimSpace(in.TargetPath),
		TargetPort: in.TargetPort,
	}

	verdict := s.SandboxRegistry.EvaluateEvent(srv.ServerID, ev)
	metrics := s.SandboxRegistry.Metrics(srv.ServerID)

	if srv.State == domain.ServerOnline && srv.RPCAddr != "" {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
			// Ensure HostAgent profile is synced
			var cfgResp agent.ConfigureHostSandboxProfileResp
			if !rec.Quarantined {
				_ = invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ConfigureHostSandboxProfile", agent.ConfigureHostSandboxProfileReq{
					ScopeID: srv.ServerID,
					Profile: toPrimitiveSandboxProfile(rec),
				}, &cfgResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("sb-ensure:%s:%s", srv.ServerID, rec.ProfileID),
				})
			}
			var aResp agent.AuditHostSandboxEventResp
			if aErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "AuditHostSandboxEvent", agent.AuditHostSandboxEventReq{
				ScopeID: srv.ServerID,
				Event:   ev,
			}, &aResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("sb-audit:%s:%s", srv.ServerID, genID("ev")),
			}); aErr == nil {
				verdict = aResp.Verdict
				metrics = aResp.Metrics
			}
			_ = cli.Close()
		}
	}

	applySandboxMetricsToRecord(&rec, metrics)
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSandboxProfiles, srv.ServerID, map[string]string{
		"server_id":   srv.ServerID,
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.SandboxViolationItem{}, domain.BehavioralSandboxProfileRecord{}, err
	}

	item := domain.SandboxViolationItem{
		Allowed:     verdict.Allowed,
		Action:      verdict.Action,
		Severity:    verdict.Severity,
		Category:    verdict.Category,
		Subject:     verdict.Subject,
		WorkloadID:  verdict.WorkloadID,
		MatchedRule: verdict.MatchedRule,
		Reason:      verdict.Reason,
		Quarantined: verdict.Quarantined,
		ReceiptHMAC: verdict.ReceiptHMAC,
		EvaluatedAt: verdict.EvaluatedAt,
	}
	auditOutcome := "allow"
	if !item.Allowed {
		auditOutcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sandbox_profile", rec.ProfileID, "sandbox.audit", auditOutcome,
		fmt.Sprintf("sandbox verdict=%s (%s:%s) on %s (quarantined=%t)", item.Action, item.Category, item.Subject, srv.Name, item.Quarantined))
	return item, rec, nil
}

// ListOrgSandboxProfiles returns all configured behavioral sandbox profiles in an organization.
func (s *Service) ListOrgSandboxProfiles(ctx context.Context, actor *domain.User, orgID string) ([]domain.BehavioralSandboxProfileRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "sandbox.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BehavioralSandboxProfileRecord](ctx, s.Core.DB, domain.TableSandboxProfiles, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items, nil
}
