package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

var (
	// ErrChangeFreezeActive indicates an environment mutation is blocked by an active change-freeze window without emergency break-glass.
	ErrChangeFreezeActive = errors.New("control: mutation blocked by active production change freeze")
	// ErrPeerApprovalRequired indicates a protected mutation has been queued for two-person (4-eyes) peer approval.
	ErrPeerApprovalRequired = errors.New("control: mutation queued for two-person peer approval")
)

// ============================================================================
// Pillar 1: Deterministic Feature Flags, Rollouts & Instant Kill-Switches
// ============================================================================

// UpsertFeatureFlagInput configures an environment-scoped feature flag, percentage rollout, targeting rule, and kill-switch.
type UpsertFeatureFlagInput struct {
	OrgID              string   `json:"org_id"`
	EnvID              string   `json:"env_id"`
	Key                string   `json:"key"`
	Description        string   `json:"description,omitempty"`
	Enabled            bool     `json:"enabled"`
	KillSwitch         bool     `json:"kill_switch"`
	RolloutPct         int      `json:"rollout_pct"` // 0..100
	TargetingAttribute string   `json:"targeting_attribute,omitempty"`
	TargetingValues    []string `json:"targeting_values,omitempty"`
	ServeVariant       string   `json:"serve_variant,omitempty"`
	DefaultVariant     string   `json:"default_variant,omitempty"`
}

func toPrimitiveFlag(rec domain.FeatureFlagRecord) feature.Flag {
	bps := min(10000, max(0, rec.RolloutPct*100))
	var rules []feature.TargetingRule
	if attr := strings.TrimSpace(rec.TargetingAttribute); attr != "" && len(rec.TargetingValues) > 0 {
		rules = append(rules, feature.TargetingRule{
			ID:           "rule_" + rec.FlagID,
			ServeEnabled: true,
			ServeVariant: defaultStr(rec.ServeVariant, "targeted"),
			Conditions: []feature.Condition{
				{
					Attribute: attr,
					Operator:  feature.OpIn,
					Values:    rec.TargetingValues,
				},
			},
		})
	}
	return feature.Flag{
		Key:                rec.Key,
		Description:        rec.Description,
		Enabled:            rec.Enabled,
		KillSwitch:         rec.KillSwitch,
		Salt:               defaultStr(rec.Salt, rec.EnvID),
		RolloutBasisPoints: bps,
		Rules:              rules,
		DefaultVariant:     defaultStr(rec.DefaultVariant, "control"),
		UpdatedAt:          rec.UpdatedAt,
	}
}

func cleanCSVTokens(raw []string) []string {
	var out []string
	for _, s := range raw {
		for _, tok := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			if clean := strings.TrimSpace(tok); clean != "" && !slices.Contains(out, clean) {
				out = append(out, clean)
			}
		}
	}
	return out
}

func (s *Service) buildAndPushEnvFlagBundle(ctx context.Context, orgID string, env domain.Environment) (feature.FlagBundle, error) {
	allOrgFlags := queryByOrg[domain.FeatureFlagRecord](ctx, s.Core.DB, domain.TableFeatureFlags, orgID)
	var pFlags []feature.Flag
	var maxRev uint64
	for _, rf := range allOrgFlags {
		if rf.EnvID == env.EnvID {
			pFlags = append(pFlags, toPrimitiveFlag(rf))
			if rf.Revision > maxRev {
				maxRev = rf.Revision
			}
		}
	}
	rev := maxRev
	if rev == 0 {
		rev = uint64(time.Now().UnixMilli())
	}

	bundle, err := feature.SignFlagBundleEd25519(env.EnvID, rev, pFlags, s.builderPriv, time.Now().UTC())
	if err != nil {
		return feature.FlagBundle{}, err
	}

	domains := s.collectEnvironmentEdgeDomains(ctx, orgID, env)
	for _, srvID := range env.EffectiveServerIDs() {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, orgID)
		if serr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, derr := s.dialServerAgent(ctx, orgID, srv)
		if derr != nil {
			continue
		}
		var resp agent.SyncFeatureFlagBundleResp
		_ = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "SyncFeatureFlagBundle", agent.SyncFeatureFlagBundleReq{
			EnvID:   env.EnvID,
			Domains: domains,
			Bundle:  bundle,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("flags:%s:%d", env.EnvID, bundle.Revision),
		})
		_ = rpcCli.Close()
	}
	return bundle, nil
}

// UpsertEnvironmentFeatureFlag creates or updates a deterministic feature flag and pushes an Ed25519-signed bundle to all online hosts.
func (s *Service) UpsertEnvironmentFeatureFlag(
	ctx context.Context,
	actor *domain.User,
	in UpsertFeatureFlagInput,
) (domain.FeatureFlagRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "feature_flag.upsert")
	if err != nil {
		return domain.FeatureFlagRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.FeatureFlagRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.FeatureFlagRecord{}, ErrNotFound
	}
	cleanKey := strings.TrimSpace(in.Key)
	if cleanKey == "" || len(cleanKey) > 128 {
		return domain.FeatureFlagRecord{}, fmt.Errorf("%w: valid flag key is required", ErrInvalidInput)
	}
	if in.RolloutPct < 0 || in.RolloutPct > 100 {
		return domain.FeatureFlagRecord{}, fmt.Errorf("%w: rollout_pct must be between 0 and 100", ErrInvalidInput)
	}

	existing := queryByOrg[domain.FeatureFlagRecord](ctx, s.Core.DB, domain.TableFeatureFlags, org.OrgID)
	var rec domain.FeatureFlagRecord
	var maxEnvRev uint64
	found := false
	for _, ef := range existing {
		if ef.EnvID == env.EnvID && ef.Revision > maxEnvRev {
			maxEnvRev = ef.Revision
		}
		if ef.EnvID == env.EnvID && ef.Key == cleanKey {
			rec = ef
			found = true
		}
	}

	now := time.Now().UTC()
	if !found {
		rec = domain.FeatureFlagRecord{
			FlagID:    genID("flg"),
			OrgID:     org.OrgID,
			EnvID:     env.EnvID,
			Key:       cleanKey,
			Salt:      env.EnvID + ":" + cleanKey,
			CreatedAt: now,
		}
	}
	rec.Description = strings.TrimSpace(in.Description)
	rec.Enabled = in.Enabled
	rec.KillSwitch = in.KillSwitch
	rec.RolloutPct = in.RolloutPct
	rec.TargetingAttribute = strings.TrimSpace(in.TargetingAttribute)
	rec.TargetingValues = cleanCSVTokens(in.TargetingValues)
	rec.ServeVariant = strings.TrimSpace(in.ServeVariant)
	rec.DefaultVariant = defaultStr(strings.TrimSpace(in.DefaultVariant), "control")
	rec.Revision = maxEnvRev + 1
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = now

	if err := toPrimitiveFlag(rec).Validate(); err != nil {
		return domain.FeatureFlagRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableFeatureFlags, rec.FlagID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"flag_key":    rec.Key,
		"record_json": string(raw),
	}); err != nil {
		return domain.FeatureFlagRecord{}, err
	}

	_, _ = s.buildAndPushEnvFlagBundle(ctx, org.OrgID, env)

	action := "feature_flag.upsert"
	if rec.KillSwitch {
		action = "feature_flag.kill_switch"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "feature_flag", rec.FlagID, action, "allow",
		fmt.Sprintf("flag %s on %s enabled=%v kill_switch=%v rollout=%d%% rev=%d",
			rec.Key, env.Name, rec.Enabled, rec.KillSwitch, rec.RolloutPct, rec.Revision))
	return rec, nil
}

// ToggleFeatureFlagKillSwitch flips the instant zero-redeploy kill-switch or enabled state of an existing flag.
func (s *Service) ToggleFeatureFlagKillSwitch(
	ctx context.Context,
	actor *domain.User,
	orgID, flagID string,
	killSwitch bool,
	enabled *bool,
) (domain.FeatureFlagRecord, error) {
	rec, err := getScopedByID[domain.FeatureFlagRecord](ctx, s.Core.DB, domain.TableFeatureFlags, strings.TrimSpace(flagID), strings.TrimSpace(orgID))
	if err != nil {
		return domain.FeatureFlagRecord{}, ErrNotFound
	}
	en := rec.Enabled
	if enabled != nil {
		en = *enabled
	}
	return s.UpsertEnvironmentFeatureFlag(ctx, actor, UpsertFeatureFlagInput{
		OrgID:              rec.OrgID,
		EnvID:              rec.EnvID,
		Key:                rec.Key,
		Description:        rec.Description,
		Enabled:            en,
		KillSwitch:         killSwitch,
		RolloutPct:         rec.RolloutPct,
		TargetingAttribute: rec.TargetingAttribute,
		TargetingValues:    rec.TargetingValues,
		ServeVariant:       rec.ServeVariant,
		DefaultVariant:     rec.DefaultVariant,
	})
}

// ListOrgFeatureFlags lists all feature flags for orgID ordered by newest update.
func (s *Service) ListOrgFeatureFlags(ctx context.Context, orgID string) []domain.FeatureFlagRecord {
	items := queryByOrg[domain.FeatureFlagRecord](ctx, s.Core.DB, domain.TableFeatureFlags, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// EvaluateFeatureFlagsInput specifies context for evaluating one or all flags on an Environment.
type EvaluateFeatureFlagsInput struct {
	OrgID      string            `json:"org_id"`
	EnvID      string            `json:"env_id"`
	Keys       []string          `json:"keys,omitempty"`
	SubjectKey string            `json:"subject_key"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// EvaluateEnvironmentFeatureFlags deterministically evaluates environment flags via primitives/feature.
func (s *Service) EvaluateEnvironmentFeatureFlags(
	ctx context.Context,
	actor *domain.User,
	in EvaluateFeatureFlagsInput,
) ([]feature.EvaluationResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleViewer, "feature_flag.evaluate")
	if err != nil {
		return nil, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return nil, ErrNotFound
	}
	eng := feature.NewMemory()
	for _, rf := range queryByOrg[domain.FeatureFlagRecord](ctx, s.Core.DB, domain.TableFeatureFlags, org.OrgID) {
		if rf.EnvID == env.EnvID {
			_ = eng.Upsert(toPrimitiveFlag(rf))
		}
	}
	return eng.EvaluateBatch(in.Keys, feature.EvalContext{
		SubjectKey: defaultStr(strings.TrimSpace(in.SubjectKey), "anonymous"),
		Attributes: in.Attributes,
		Now:        time.Now().UTC(),
	}), nil
}

// ============================================================================
// Pillar 2: Production Change-Freeze Windows & Two-Person (4-Eyes) Approvals
// ============================================================================

// ConfigureGuardrailPolicyInput configures change-freeze windows and 4-eyes approval gates for an Environment.
type ConfigureGuardrailPolicyInput struct {
	OrgID               string   `json:"org_id"`
	EnvID               string   `json:"env_id"`
	Enabled             bool     `json:"enabled"`
	FreezeActive        bool     `json:"freeze_active"`
	FreezeReason        string   `json:"freeze_reason,omitempty"`
	FreezeDays          []string `json:"freeze_days,omitempty"`
	FreezeStartHourUTC  int      `json:"freeze_start_hour_utc,omitempty"`
	FreezeEndHourUTC    int      `json:"freeze_end_hour_utc,omitempty"`
	AllowBreakGlass     bool     `json:"allow_break_glass"`
	RequirePeerApproval bool     `json:"require_peer_approval"`
	RequiredApprovals   int      `json:"required_approvals,omitempty"`
	ApprovalTTLMinutes  int      `json:"approval_ttl_minutes,omitempty"`
}

func parseWeekdays(names []string) []time.Weekday {
	var out []time.Weekday
	for _, raw := range cleanCSVTokens(names) {
		switch strings.ToLower(raw) {
		case "sun", "sunday":
			out = append(out, time.Sunday)
		case "mon", "monday":
			out = append(out, time.Monday)
		case "tue", "tues", "tuesday":
			out = append(out, time.Tuesday)
		case "wed", "wednesday":
			out = append(out, time.Wednesday)
		case "thu", "thur", "thurs", "thursday":
			out = append(out, time.Thursday)
		case "fri", "friday":
			out = append(out, time.Friday)
		case "sat", "saturday":
			out = append(out, time.Saturday)
		}
	}
	return out
}

func toPrimitiveGuardrailPolicy(rec domain.GuardrailPolicyRecord) policy.EnvironmentGuardrailPolicy {
	var windows []policy.FreezeScheduleWindow
	days := parseWeekdays(rec.FreezeDays)
	if len(days) > 0 || rec.FreezeStartHourUTC != 0 || rec.FreezeEndHourUTC != 0 {
		windows = append(windows, policy.FreezeScheduleWindow{
			Name:         defaultStr(rec.FreezeReason, "Scheduled Change Freeze"),
			DaysOfWeek:   days,
			StartHourUTC: rec.FreezeStartHourUTC,
			EndHourUTC:   rec.FreezeEndHourUTC,
		})
	}
	return policy.EnvironmentGuardrailPolicy{
		PolicyID:                "grd_" + rec.EnvID,
		Enabled:                 rec.Enabled,
		ProtectedActions:        []string{"deploy.*", "secret.rotate"},
		FreezeActive:            rec.FreezeActive,
		FreezeReason:            rec.FreezeReason,
		FreezeWindows:           windows,
		AllowBreakGlass:         rec.AllowBreakGlass,
		MinBreakGlassReasonChar: 12,
		RequirePeerApproval:     rec.RequirePeerApproval,
		RequiredApprovals:       max(1, rec.RequiredApprovals),
		ApprovalTTLMinutes:      max(5, rec.ApprovalTTLMinutes),
	}
}

// ConfigureEnvironmentGuardrailPolicy saves declarative change-freeze and 4-eyes peer approval rules for EnvID.
func (s *Service) ConfigureEnvironmentGuardrailPolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureGuardrailPolicyInput,
) (domain.GuardrailPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "guardrail.configure")
	if err != nil {
		return domain.GuardrailPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.GuardrailPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.GuardrailPolicyRecord{}, ErrNotFound
	}

	reqApp := in.RequiredApprovals
	if reqApp <= 0 {
		reqApp = 1
	}
	ttlMin := in.ApprovalTTLMinutes
	if ttlMin <= 0 {
		ttlMin = 120
	}

	rec := domain.GuardrailPolicyRecord{
		EnvID:               env.EnvID,
		OrgID:               org.OrgID,
		Enabled:             in.Enabled,
		FreezeActive:        in.FreezeActive,
		FreezeReason:        strings.TrimSpace(in.FreezeReason),
		FreezeDays:          cleanCSVTokens(in.FreezeDays),
		FreezeStartHourUTC:  min(23, max(0, in.FreezeStartHourUTC)),
		FreezeEndHourUTC:    min(24, max(0, in.FreezeEndHourUTC)),
		AllowBreakGlass:     in.AllowBreakGlass,
		RequirePeerApproval: in.RequirePeerApproval,
		RequiredApprovals:   reqApp,
		ApprovalTTLMinutes:  ttlMin,
		UpdatedBy:           actor.Email,
		UpdatedAt:           time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableGuardrailPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.GuardrailPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "guardrail.configure", "allow",
		fmt.Sprintf("configured guardrail policy enabled=%v freeze=%v 4eyes=%v (quorum=%d) break_glass=%v",
			rec.Enabled, rec.FreezeActive, rec.RequirePeerApproval, rec.RequiredApprovals, rec.AllowBreakGlass))
	return rec, nil
}

// ListOrgGuardrailPolicies returns all configured GuardrailPolicyRecord items for orgID.
func (s *Service) ListOrgGuardrailPolicies(ctx context.Context, orgID string) []domain.GuardrailPolicyRecord {
	items := queryByOrg[domain.GuardrailPolicyRecord](ctx, s.Core.DB, domain.TableGuardrailPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// ListOrgApprovalRequests returns all 4-eyes approval requests for orgID sorted newest-first.
func (s *Service) ListOrgApprovalRequests(ctx context.Context, orgID string) []domain.ApprovalRequestRecord {
	items := queryByOrg[domain.ApprovalRequestRecord](ctx, s.Core.DB, domain.TableApprovalRequests, orgID)
	now := time.Now().UTC()
	for i := range items {
		if items[i].Status == "pending" && !items[i].ExpiresAt.IsZero() && now.After(items[i].ExpiresAt) {
			items[i].Status = "expired"
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

func (s *Service) enforceDeployGuardrailGate(
	ctx context.Context,
	actor *domain.User,
	org domain.Organization,
	env domain.Environment,
	in TriggerDeployInput,
) error {
	polRec, err := getScopedByID[domain.GuardrailPolicyRecord](ctx, s.Core.DB, domain.TableGuardrailPolicies, env.EnvID, org.OrgID)
	if err != nil || !polRec.Enabled {
		return nil
	}

	now := time.Now().UTC()
	var votes []policy.PeerApprovalVote
	initiatorID := actor.UserID

	if appID := strings.TrimSpace(in.ApprovedRequestID); appID != "" {
		appRec, aErr := getScopedByID[domain.ApprovalRequestRecord](ctx, s.Core.DB, domain.TableApprovalRequests, appID, org.OrgID)
		if aErr == nil && appRec.EnvID == env.EnvID {
			initiatorID = appRec.InitiatorID
			for _, v := range appRec.Votes {
				votes = append(votes, policy.PeerApprovalVote{
					VoterID:  v.VoterID,
					Decision: v.Decision,
					Reason:   v.Reason,
					VotedAt:  v.VotedAt,
				})
			}
		}
	}

	verdict := policy.EvaluateGuardrailGate(toPrimitiveGuardrailPolicy(polRec), policy.GuardrailGateContext{
		Action:           "deploy.trigger",
		InitiatorID:      initiatorID,
		Now:              now,
		BreakGlass:       in.BreakGlass,
		BreakGlassReason: in.BreakGlassReason,
		Approvals:        votes,
	})

	if verdict.Allowed {
		if verdict.BreakGlassUsed {
			s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "guardrail.break_glass", "allow",
				fmt.Sprintf("emergency break-glass override on %s: %s", env.Name, strings.TrimSpace(in.BreakGlassReason)))
			s.DispatchAlertWebhooks(ctx, org.OrgID, "guardrail.break_glass", map[string]any{
				"env_id":   env.EnvID,
				"env_name": env.Name,
				"actor":    actor.Email,
				"reason":   strings.TrimSpace(in.BreakGlassReason),
			})
		}
		return nil
	}

	if verdict.Status == "blocked_change_freeze" {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "deploy.trigger", "deny", verdict.Reason)
		return fmt.Errorf("%w: %s", ErrChangeFreezeActive, verdict.Reason)
	}

	if verdict.Status == "pending_peer_approval" {
		payloadCopy := in
		payloadCopy.BreakGlass = false
		payloadCopy.BreakGlassReason = ""
		rawPayload, _ := json.Marshal(payloadCopy)
		ttl := time.Duration(max(5, polRec.ApprovalTTLMinutes)) * time.Minute
		reqRec := domain.ApprovalRequestRecord{
			ApprovalID:        genID("apr"),
			OrgID:             org.OrgID,
			EnvID:             env.EnvID,
			Action:            "deploy.trigger",
			Summary:           fmt.Sprintf("Deploy branch %s (commit %s) to %s", defaultStr(in.Branch, "main"), defaultStr(shortSHA(in.CommitSHA), "HEAD"), env.Name),
			PayloadJSON:       string(rawPayload),
			InitiatorID:       actor.UserID,
			InitiatorEmail:    actor.Email,
			Status:            "pending",
			RequiredApprovals: max(1, polRec.RequiredApprovals),
			CreatedAt:         now,
			UpdatedAt:         now,
			ExpiresAt:         now.Add(ttl),
		}
		rawRec, _ := json.Marshal(reqRec)
		_ = upsertRow(ctx, s.Core.DB, domain.TableApprovalRequests, reqRec.ApprovalID, map[string]string{
			"org_id":      reqRec.OrgID,
			"env_id":      reqRec.EnvID,
			"status":      reqRec.Status,
			"record_json": string(rawRec),
		})
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "approval_request", reqRec.ApprovalID, "guardrail.approval_requested", "allow",
			fmt.Sprintf("queued 4-eyes approval %s for %s on %s", reqRec.ApprovalID, reqRec.Action, env.Name))
		return fmt.Errorf("%w: approval_id=%s (%s)", ErrPeerApprovalRequired, reqRec.ApprovalID, verdict.Reason)
	}

	return fmt.Errorf("%w: %s", ErrInsufficientRole, verdict.Reason)
}

// DecideApprovalRequestInput records a peer operator's approve or reject vote on a pending ApprovalRequestRecord.
type DecideApprovalRequestInput struct {
	OrgID      string `json:"org_id"`
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"` // "approve" or "reject"
	Reason     string `json:"reason,omitempty"`
}

// DecideApprovalRequest records a peer operator's vote, strictly rejecting self-approval,
// and automatically dispatches the queued mutation once the 4-eyes quorum is satisfied.
func (s *Service) DecideApprovalRequest(
	ctx context.Context,
	actor *domain.User,
	in DecideApprovalRequestInput,
) (domain.ApprovalRequestRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "guardrail.approval_decide")
	if err != nil {
		return domain.ApprovalRequestRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ApprovalRequestRecord{}, err
	}
	rec, err := getScopedByID[domain.ApprovalRequestRecord](ctx, s.Core.DB, domain.TableApprovalRequests, strings.TrimSpace(in.ApprovalID), org.OrgID)
	if err != nil {
		return domain.ApprovalRequestRecord{}, ErrNotFound
	}
	now := time.Now().UTC()
	if rec.Status != "pending" {
		return domain.ApprovalRequestRecord{}, fmt.Errorf("%w: approval request %s is already %s", ErrInvalidInput, rec.ApprovalID, rec.Status)
	}
	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		rec.Status = "expired"
		raw, _ := json.Marshal(rec)
		_ = upsertRow(ctx, s.Core.DB, domain.TableApprovalRequests, rec.ApprovalID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"status":      rec.Status,
			"record_json": string(raw),
		})
		return domain.ApprovalRequestRecord{}, fmt.Errorf("%w: approval request %s has expired", ErrInvalidInput, rec.ApprovalID)
	}

	dec := strings.ToLower(strings.TrimSpace(in.Decision))
	if dec != "approve" && dec != "reject" {
		return domain.ApprovalRequestRecord{}, fmt.Errorf("%w: decision must be approve or reject", ErrInvalidInput)
	}
	if dec == "approve" && actor.UserID == rec.InitiatorID {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "approval_request", rec.ApprovalID, "guardrail.self_approval_blocked", "deny",
			"4-eyes guardrail forbids initiator from approving their own request")
		return domain.ApprovalRequestRecord{}, fmt.Errorf("%w: 4-eyes policy forbids self-approval by request initiator", ErrInsufficientRole)
	}

	rec.Votes = append(rec.Votes, domain.ApprovalVoteEntry{
		VoterID:    actor.UserID,
		VoterEmail: actor.Email,
		Decision:   dec,
		Reason:     strings.TrimSpace(in.Reason),
		VotedAt:    now,
	})
	rec.UpdatedAt = now

	if dec == "reject" {
		rec.Status = "rejected"
		raw, _ := json.Marshal(rec)
		_ = upsertRow(ctx, s.Core.DB, domain.TableApprovalRequests, rec.ApprovalID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"status":      rec.Status,
			"record_json": string(raw),
		})
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "approval_request", rec.ApprovalID, "guardrail.approval_rejected", "allow",
			fmt.Sprintf("rejected approval %s: %s", rec.ApprovalID, strings.TrimSpace(in.Reason)))
		return rec, nil
	}

	polRec, pErr := getScopedByID[domain.GuardrailPolicyRecord](ctx, s.Core.DB, domain.TableGuardrailPolicies, rec.EnvID, org.OrgID)
	if pErr != nil {
		polRec = domain.GuardrailPolicyRecord{
			EnvID:               rec.EnvID,
			OrgID:               org.OrgID,
			Enabled:             true,
			RequirePeerApproval: true,
			RequiredApprovals:   rec.RequiredApprovals,
			ApprovalTTLMinutes:  120,
		}
	}

	var pVotes []policy.PeerApprovalVote
	for _, v := range rec.Votes {
		pVotes = append(pVotes, policy.PeerApprovalVote{
			VoterID:  v.VoterID,
			Decision: v.Decision,
			Reason:   v.Reason,
			VotedAt:  v.VotedAt,
		})
	}
	verdict := policy.EvaluateGuardrailGate(toPrimitiveGuardrailPolicy(polRec), policy.GuardrailGateContext{
		Action:      rec.Action,
		InitiatorID: rec.InitiatorID,
		Now:         now,
		Approvals:   pVotes,
	})

	// Persist vote first so TriggerDeployment sees the satisfied quorum when validating ApprovedRequestID!
	rawVote, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableApprovalRequests, rec.ApprovalID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"status":      rec.Status,
		"record_json": string(rawVote),
	})

	if verdict.Allowed && rec.Action == "deploy.trigger" {
		var depIn TriggerDeployInput
		if json.Unmarshal([]byte(rec.PayloadJSON), &depIn) == nil {
			depIn.ApprovedRequestID = rec.ApprovalID
			op, dErr := s.TriggerDeployment(ctx, actor, depIn)
			if dErr != nil {
				return domain.ApprovalRequestRecord{}, dErr
			}
			rec.Status = "executed"
			rec.ResultOperationID = op.OperationID
			rec.UpdatedAt = time.Now().UTC()
			rawExec, _ := json.Marshal(rec)
			_ = upsertRow(ctx, s.Core.DB, domain.TableApprovalRequests, rec.ApprovalID, map[string]string{
				"org_id":      rec.OrgID,
				"env_id":      rec.EnvID,
				"status":      rec.Status,
				"record_json": string(rawExec),
			})
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "approval_request", rec.ApprovalID, "guardrail.approval_approved", "allow",
		fmt.Sprintf("approved %s (status=%s op=%s)", rec.ApprovalID, rec.Status, defaultStr(rec.ResultOperationID, "quorum_pending")))
	return rec, nil
}

// ============================================================================
// Pillar 3: Zero-Drop Host Cordoning, Drain Evacuation & Pool Circuit-Breaking
// ============================================================================

// ServerDrainResult summarizes host cordoning, active connection drain evacuation, and multi-host failover.
type ServerDrainResult struct {
	Server                domain.Server              `json:"server"`
	ActiveInFlight        int64                      `json:"active_in_flight"`
	Drained               bool                       `json:"drained"`
	FailoverSwitchedEnvs  []string                   `json:"failover_switched_envs,omitempty"`
	PoolNodeState         discovery.HostNodeDrainState `json:"pool_node_state"`
}

// SetServerDrainMode cordons (drains) or uncordons a customer host via SetHostDrainState RPC,
// tracks pool state in s.PoolCoordinator, and shifts multi-host environments to eligible uncordoned peers.
func (s *Service) SetServerDrainMode(
	ctx context.Context,
	actor *domain.User,
	orgID, serverID string,
	cordoned bool,
	reason string,
	waitDrainMS int,
) (ServerDrainResult, error) {
	action := "server.drain"
	if !cordoned {
		action = "server.uncordon"
	}
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, action)
	if err != nil {
		return ServerDrainResult{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return ServerDrainResult{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(serverID), org.OrgID)
	if err != nil {
		return ServerDrainResult{}, ErrNotFound
	}

	now := time.Now().UTC()
	var poolState discovery.HostNodeDrainState
	if cordoned {
		poolState = s.PoolCoordinator.Cordon(srv.ServerID, defaultStr(reason, "planned host maintenance"), now)
	} else {
		poolState = s.PoolCoordinator.Uncordon(srv.ServerID, now)
	}

	var inFlight int64
	drained := cordoned
	if srv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv); derr == nil {
			var resp agent.SetHostDrainStateResp
			if waitDrainMS <= 0 && cordoned {
				waitDrainMS = 1500
			}
			if invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "SetHostDrainState", agent.SetHostDrainStateReq{
				Cordoned:    cordoned,
				Reason:      defaultStr(reason, "planned host maintenance"),
				WaitDrainMS: waitDrainMS,
			}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				inFlight = resp.ActiveInFlight
				drained = resp.Drained
			}
			_ = rpcCli.Close()
		}
	}

	srv.Cordoned = cordoned
	if cordoned {
		srv.CordonedReason = defaultStr(strings.TrimSpace(reason), "planned host maintenance")
		srv.CordonedAt = &now
		srv.Drained = drained
	} else {
		srv.CordonedReason = ""
		srv.CordonedAt = nil
		srv.Drained = false
	}
	srv.UpdatedAt = now
	rawSrv, _ := json.Marshal(srv)
	_ = upsertRow(ctx, s.Core.DB, domain.TableServers, srv.ServerID, map[string]string{
		"org_id":      srv.OrgID,
		"state":       string(srv.State),
		"record_json": string(rawSrv),
	})

	// Zero-drop pool failover: if an environment has ClusterServerIDs and its primary ObservedHTTPAddr points to the cordoned server,
	// repoint ObservedHTTPAddr/ObservedHTTPSAddr to the first eligible uncordoned online peer in the pool!
	var switchedEnvs []string
	if cordoned {
		for _, env := range queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID) {
			candidates := env.EffectiveServerIDs()
			if len(candidates) <= 1 || !slices.Contains(candidates, srv.ServerID) {
				continue
			}
			eligible, _ := s.PoolCoordinator.SelectEligibleNodes(candidates, now)
			for _, altID := range eligible {
				if altID == srv.ServerID {
					continue
				}
				altSrv, aErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, altID, org.OrgID)
				if aErr == nil && altSrv.State == domain.ServerOnline {
					env.ObservedHTTPAddr = normalizeEdgeAddrForRPC(altSrv.RPCAddr, altSrv.HTTPAddr)
					env.ObservedHTTPSAddr = normalizeEdgeAddrForRPC(altSrv.RPCAddr, altSrv.HTTPSAddr)
					if env.HostStatuses == nil {
						env.HostStatuses = make(map[string]domain.ClusterHostStatus)
					}
					st := env.HostStatuses[srv.ServerID]
					st.ServerID = srv.ServerID
					st.ServerName = srv.Name
					st.ActiveReleaseID = defaultStr(st.ActiveReleaseID, env.ActiveReleaseID)
					st.HTTPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, srv.HTTPAddr)
					st.HTTPSAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, srv.HTTPSAddr)
					st.HealthState = "draining"
					st.ErrorDetail = srv.CordonedReason
					st.LastCheckedAt = now
					env.HostStatuses[srv.ServerID] = st
					env.UpdatedAt = now
					s.persistEnvironmentRecord(ctx, env)
					switchedEnvs = append(switchedEnvs, env.Name)
					break
				}
			}
		}
	} else if srv.State == domain.ServerOnline {
		for _, env := range queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID) {
			candidates := env.EffectiveServerIDs()
			if !slices.Contains(candidates, srv.ServerID) {
				continue
			}
			if env.HostStatuses == nil {
				env.HostStatuses = make(map[string]domain.ClusterHostStatus)
			}
			st := env.HostStatuses[srv.ServerID]
			st.ServerID = srv.ServerID
			st.ServerName = srv.Name
			st.ActiveReleaseID = defaultStr(st.ActiveReleaseID, env.ActiveReleaseID)
			st.HTTPAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, srv.HTTPAddr)
			st.HTTPSAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, srv.HTTPSAddr)
			st.HealthState = "healthy"
			st.ErrorDetail = ""
			st.LastCheckedAt = now
			env.HostStatuses[srv.ServerID] = st
			if env.ServerID == srv.ServerID {
				env.ObservedHTTPAddr = st.HTTPAddr
				env.ObservedHTTPSAddr = st.HTTPSAddr
			}
			env.UpdatedAt = now
			s.persistEnvironmentRecord(ctx, env)
		}
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "server", srv.ServerID, action, "allow",
		fmt.Sprintf("host %s cordoned=%v drained=%v in_flight=%d failover_envs=%v",
			srv.Name, cordoned, drained, inFlight, switchedEnvs))

	return ServerDrainResult{
		Server:               srv,
		ActiveInFlight:       inFlight,
		Drained:              drained,
		FailoverSwitchedEnvs: switchedEnvs,
		PoolNodeState:        poolState,
	}, nil
}

// ============================================================================
// Pillar 4: Time-Series Telemetry Rollups & Streaming EWMA/MAD Anomaly Alerts
// ============================================================================

func (s *Service) ingestOrgTelemetryPoint(orgID, scopeType, scopeID, scopeName, metric string, value float64, ts time.Time) {
	if s.TSDB == nil || strings.TrimSpace(orgID) == "" || strings.TrimSpace(metric) == "" {
		return
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_ = s.TSDB.Ingest(metric, map[string]string{
		"org_id":     orgID,
		"scope_type": scopeType,
		"scope_id":   scopeID,
		"scope_name": scopeName,
	}, ts.UnixMilli(), value)
}

// RecordTelemetrySampleInput ingests an explicit operational metric point into the Gorilla TSDB ledger.
type RecordTelemetrySampleInput struct {
	OrgID       string  `json:"org_id"`
	ScopeType   string  `json:"scope_type"` // "server", "probe", "environment"
	ScopeID     string  `json:"scope_id"`
	ScopeName   string  `json:"scope_name,omitempty"`
	Metric      string  `json:"metric"`
	Value       float64 `json:"value"`
	TimestampMS int64   `json:"timestamp_ms,omitempty"`
}

// RecordTelemetrySample ingests a tenant-scoped metric point into s.TSDB.
func (s *Service) RecordTelemetrySample(ctx context.Context, actor *domain.User, in RecordTelemetrySampleInput) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "telemetry.ingest")
	if err != nil {
		return err
	}
	ts := time.Now().UTC()
	if in.TimestampMS > 0 {
		ts = time.UnixMilli(in.TimestampMS).UTC()
	}
	s.ingestOrgTelemetryPoint(
		org.OrgID,
		defaultStr(strings.TrimSpace(in.ScopeType), "environment"),
		strings.TrimSpace(in.ScopeID),
		defaultStr(strings.TrimSpace(in.ScopeName), strings.TrimSpace(in.ScopeID)),
		strings.TrimSpace(in.Metric),
		in.Value,
		ts,
	)
	return nil
}

// TelemetryAnomalyScanReport summarizes TSDB engine stats, evaluated metric series, and newly detected anomalies.
type TelemetryAnomalyScanReport struct {
	OrgID          string                          `json:"org_id"`
	SeriesScanned  int                             `json:"series_scanned"`
	TSDBStats      tsdb.EngineStats                `json:"tsdb_stats"`
	Verdicts       []anomaly.MetricAnomalyVerdict  `json:"verdicts"`
	DetectedAlerts []domain.TelemetryAnomalyRecord `json:"detected_alerts"`
}

func parseTSDBSeriesLabels(seriesKey string) map[string]string {
	out := make(map[string]string)
	openIdx := strings.IndexByte(seriesKey, '{')
	closeIdx := strings.LastIndexByte(seriesKey, '}')
	if openIdx < 0 || closeIdx <= openIdx {
		return out
	}
	inner := seriesKey[openIdx+1 : closeIdx]
	for _, part := range strings.Split(inner, ",") {
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(part[:eq])
		v := strings.Trim(strings.TrimSpace(part[eq+1:]), `"`)
		out[k] = v
	}
	return out
}

// ScanOrgTelemetryAnomalies queries recent time-series windows in s.TSDB for orgID, runs EWMA + robust MAD
// anomaly detection across every tracked series, persists detected anomalies, and dispatches incident webhooks.
func (s *Service) ScanOrgTelemetryAnomalies(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	zWarn, zCrit float64,
) (TelemetryAnomalyScanReport, error) {
	if actor != nil {
		if _, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "telemetry.anomaly_scan"); err != nil {
			return TelemetryAnomalyScanReport{}, err
		}
	}
	rep := TelemetryAnomalyScanReport{OrgID: orgID}
	if s.TSDB == nil {
		return rep, nil
	}
	rep.TSDBStats = s.TSDB.DetailedStats()

	now := time.Now().UTC()
	startMs := now.Add(-24 * time.Hour).UnixMilli()
	endMs := now.Add(time.Minute).UnixMilli()

	metrics := []string{"probe_latency_ms", "host_heap_mib", "edge_error_rate_pct", "custom_metric"}
	for _, metricName := range metrics {
		rollups := s.TSDB.Downsample(metricName, []tsdb.LabelMatcher{
			{Name: "org_id", Op: tsdb.MatchEqual, Value: orgID},
		}, startMs, endMs, 1)
		if len(rollups) == 0 {
			continue
		}
		keys := make([]string, 0, len(rollups))
		for sk := range rollups {
			keys = append(keys, sk)
		}
		sort.Strings(keys)

		for _, sKey := range keys {
			rList := rollups[sKey]
			if len(rList) == 0 {
				continue
			}
			labels := parseTSDBSeriesLabels(sKey)
			pts := make([]anomaly.MetricSamplePoint, len(rList))
			for i, rp := range rList {
				pts[i] = anomaly.MetricSamplePoint{
					Timestamp: time.UnixMilli(rp.WindowStartMs).UTC(),
					Value:     rp.Avg,
				}
			}

			rep.SeriesScanned++
			verdict := anomaly.EvaluateMetricWindow(metricName, pts, zWarn, zCrit)
			rep.Verdicts = append(rep.Verdicts, verdict)

			if verdict.IsAnomaly {
				anomRec := domain.TelemetryAnomalyRecord{
					AnomalyID:    genID("anm"),
					OrgID:        orgID,
					ScopeType:    defaultStr(labels["scope_type"], "environment"),
					ScopeID:      labels["scope_id"],
					ScopeName:    defaultStr(labels["scope_name"], labels["scope_id"]),
					Metric:       metricName,
					LatestValue:  verdict.LatestValue,
					BaselineEWMA: verdict.BaselineEWMA,
					RobustMAD:    verdict.RobustMAD,
					ZScore:       verdict.Score,
					Severity:     verdict.Severity,
					Direction:    verdict.Direction,
					Summary:      verdict.Summary,
					DetectedAt:   now,
				}
				rawAnom, _ := json.Marshal(anomRec)
				_ = upsertRow(ctx, s.Core.DB, domain.TableTelemetryAnomalies, anomRec.AnomalyID, map[string]string{
					"org_id":      anomRec.OrgID,
					"scope_id":    anomRec.ScopeID,
					"record_json": string(rawAnom),
				})
				rep.DetectedAlerts = append(rep.DetectedAlerts, anomRec)

				if verdict.Severity == "critical" {
					s.DispatchAlertWebhooks(ctx, orgID, "telemetry.anomaly", map[string]any{
						"anomaly_id":    anomRec.AnomalyID,
						"scope_type":    anomRec.ScopeType,
						"scope_id":      anomRec.ScopeID,
						"scope_name":    anomRec.ScopeName,
						"metric":        anomRec.Metric,
						"latest_value":  anomRec.LatestValue,
						"baseline_ewma": anomRec.BaselineEWMA,
						"z_score":       anomRec.ZScore,
						"severity":      anomRec.Severity,
						"summary":       anomRec.Summary,
					})
				}
			}
		}
	}

	if actor != nil && len(rep.DetectedAlerts) > 0 {
		s.RecordAudit(ctx, orgID, actor.UserID, actor.Email, "telemetry", orgID, "telemetry.anomaly_scan", "allow",
			fmt.Sprintf("scanned %d TSDB series; detected %d anomaly alert(s)", rep.SeriesScanned, len(rep.DetectedAlerts)))
	}
	return rep, nil
}

// ListOrgTelemetryAnomalies returns recorded TelemetryAnomalyRecord alerts for orgID newest-first.
func (s *Service) ListOrgTelemetryAnomalies(ctx context.Context, orgID string) []domain.TelemetryAnomalyRecord {
	items := queryByOrg[domain.TelemetryAnomalyRecord](ctx, s.Core.DB, domain.TableTelemetryAnomalies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].DetectedAt.After(items[j].DetectedAt) })
	return items
}
