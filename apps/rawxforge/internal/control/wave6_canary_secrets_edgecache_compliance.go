package control

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

// ============================================================================
// Pillar 1: Automated Progressive Canary Analysis & Auto-Rollback
// ============================================================================

// ConfigureCanaryPolicyInput defines progressive canary steps and SLO error/latency budgets for an Environment.
type ConfigureCanaryPolicyInput struct {
	OrgID           string  `json:"org_id"`
	EnvID           string  `json:"env_id"`
	Enabled         bool    `json:"enabled"`
	Steps           []int   `json:"steps,omitempty"`
	StepsCSV        string  `json:"steps_csv,omitempty"`
	MinSampleCount  int     `json:"min_sample_count"`
	MaxErrorRate    float64 `json:"max_error_rate"`
	MaxP95LatencyMS float64 `json:"max_p95_latency_ms"`
	AutoRollback    bool    `json:"auto_rollback"`
}

func parseCanaryStepsInput(steps []int, csv string) []int {
	raw := slices.Clone(steps)
	if strings.TrimSpace(csv) != "" {
		for _, tok := range strings.FieldsFunc(csv, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '>' || r == '-'
		}) {
			tok = strings.TrimSuffix(strings.TrimSpace(tok), "%")
			if v, err := strconv.Atoi(tok); err == nil {
				raw = append(raw, v)
			}
		}
	}
	var out []int
	for _, s := range raw {
		if s > 0 && s <= 100 && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	if len(out) == 0 {
		return []int{10, 50, 100}
	}
	if out[len(out)-1] < 100 {
		out = append(out, 100)
	}
	return out
}

// ConfigureEnvironmentCanaryPolicy validates and persists progressive canary rollout gates for EnvID.
func (s *Service) ConfigureEnvironmentCanaryPolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureCanaryPolicyInput,
) (domain.CanaryPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "canary_policy.configure")
	if err != nil {
		return domain.CanaryPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.CanaryPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.CanaryPolicyRecord{}, ErrNotFound
	}

	steps := parseCanaryStepsInput(in.Steps, in.StepsCSV)
	minSamples := in.MinSampleCount
	if minSamples <= 0 {
		minSamples = 5
	}
	maxErrRate := in.MaxErrorRate
	if maxErrRate > 1.0 && maxErrRate <= 100.0 {
		// Accept percentage entry (e.g., 5 -> 0.05) when operator supplies >1..100.
		maxErrRate = maxErrRate / 100.0
	}
	if maxErrRate < 0 || maxErrRate > 1.0 {
		return domain.CanaryPolicyRecord{}, fmt.Errorf("%w: max_error_rate must be between 0 and 1", ErrInvalidInput)
	}
	if maxErrRate == 0 {
		maxErrRate = 0.05
	}
	maxP95 := in.MaxP95LatencyMS
	if maxP95 <= 0 {
		maxP95 = 500
	}

	rec := domain.CanaryPolicyRecord{
		EnvID:           env.EnvID,
		OrgID:           org.OrgID,
		Enabled:         in.Enabled,
		Steps:           steps,
		MinSampleCount:  minSamples,
		MaxErrorRate:    maxErrRate,
		MaxP95LatencyMS: maxP95,
		AutoRollback:    in.AutoRollback,
		UpdatedBy:       actor.Email,
		UpdatedAt:       time.Now().UTC(),
	}
	if prev, perr := getScopedByID[domain.CanaryPolicyRecord](ctx, s.Core.DB, domain.TableCanaryPolicies, env.EnvID, org.OrgID); perr == nil {
		rec.LastEvaluatedAt = prev.LastEvaluatedAt
		rec.LastAction = prev.LastAction
		rec.LastObservedErrorRate = prev.LastObservedErrorRate
		rec.LastObservedP95MS = prev.LastObservedP95MS
		rec.LastReason = prev.LastReason
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableCanaryPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.CanaryPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "canary_policy.configure", "allow",
		fmt.Sprintf("configured canary policy enabled=%v steps=%v max_err=%.2f%% max_p95=%.0fms auto_rollback=%v",
			rec.Enabled, rec.Steps, rec.MaxErrorRate*100, rec.MaxP95LatencyMS, rec.AutoRollback))
	return rec, nil
}

// GetEnvironmentCanaryPolicy returns the stored CanaryPolicyRecord for envID or sensible defaults.
func (s *Service) GetEnvironmentCanaryPolicy(ctx context.Context, orgID, envID string) domain.CanaryPolicyRecord {
	if rec, err := getScopedByID[domain.CanaryPolicyRecord](ctx, s.Core.DB, domain.TableCanaryPolicies, envID, orgID); err == nil {
		if len(rec.Steps) == 0 {
			rec.Steps = []int{10, 50, 100}
		}
		return rec
	}
	return domain.CanaryPolicyRecord{
		EnvID:           envID,
		OrgID:           orgID,
		Enabled:         false,
		Steps:           []int{10, 50, 100},
		MinSampleCount:  5,
		MaxErrorRate:    0.05,
		MaxP95LatencyMS: 500,
		AutoRollback:    true,
	}
}

// ListOrgCanaryPolicies returns all configured canary rollout policies for orgID.
func (s *Service) ListOrgCanaryPolicies(ctx context.Context, orgID string) []domain.CanaryPolicyRecord {
	items := queryByOrg[domain.CanaryPolicyRecord](ctx, s.Core.DB, domain.TableCanaryPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// EvaluateCanaryInput carries either explicit telemetry samples or triggers live edge HTTP sampling when TotalRequests == 0.
type EvaluateCanaryInput struct {
	OrgID               string    `json:"org_id"`
	EnvID               string    `json:"env_id"`
	TotalRequests       int       `json:"total_requests,omitempty"`
	ErrorCount          int       `json:"error_count,omitempty"`
	LatenciesMS         []float64 `json:"latencies_ms,omitempty"`
	P95LatencyMS        float64   `json:"p95_latency_ms,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures,omitempty"`
	SampleProbesCount   int       `json:"sample_probes_count,omitempty"`
	ProbePath           string    `json:"probe_path,omitempty"`
}

// CanaryEvaluationResult reports the evaluated SLO gate decision and the live rollout transition executed.
type CanaryEvaluationResult struct {
	Environment    domain.Environment            `json:"environment"`
	Policy         domain.CanaryPolicyRecord     `json:"policy"`
	Decision       resilience.CanaryGateDecision `json:"decision"`
	ExecutedAction string                        `json:"executed_action"`
}

func (s *Service) sampleLiveEnvironmentTelemetry(
	ctx context.Context,
	orgID string,
	env domain.Environment,
	sampleCount int,
	probePath string,
) resilience.CanaryObservationWindow {
	obs := resilience.CanaryObservationWindow{
		CurrentWeightPct: env.CanaryWeightPct,
	}
	if sampleCount <= 0 {
		sampleCount = 6
	}
	if sampleCount > 24 {
		sampleCount = 24
	}
	path := strings.TrimSpace(probePath)
	if path == "" {
		if svc, err := getScopedByID[domain.Service](ctx, s.Core.DB, domain.TableServices, env.ServiceID, orgID); err == nil && strings.TrimSpace(svc.HealthPath) != "" {
			path = svc.HealthPath
		} else {
			path = "/"
		}
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	httpAddr := strings.TrimSpace(env.ObservedHTTPAddr)
	if srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, orgID); err == nil {
		if httpAddr == "" {
			httpAddr = srv.HTTPAddr
		}
		httpAddr = normalizeEdgeAddrForRPC(srv.RPCAddr, httpAddr)
	}
	if httpAddr == "" {
		return obs
	}

	targetURL := "http://" + httpAddr + path
	cli := &http.Client{Timeout: 3 * time.Second}
	consecFail := 0
	maxConsecFail := 0

	for i := 0; i < sampleCount; i++ {
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			break
		}
		if env.Domain != "" {
			req.Host = env.Domain
		}
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("User-Agent", "RawXForge-CanaryGate/1.0")
		resp, callErr := cli.Do(req)
		latMS := float64(time.Since(start).Microseconds()) / 1000.0
		obs.TotalRequests++
		obs.LatenciesMS = append(obs.LatenciesMS, latMS)

		if callErr != nil {
			obs.ErrorCount++
			consecFail++
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 500 {
				obs.ErrorCount++
				consecFail++
			} else {
				consecFail = 0
			}
		}
		if consecFail > maxConsecFail {
			maxConsecFail = consecFail
		}
	}
	obs.ConsecutiveFailures = maxConsecFail

	for _, p := range s.ListOrgUptimeProbes(ctx, orgID) {
		if p.Enabled && p.EnvID == env.EnvID && p.ConsecutiveFailures > obs.ConsecutiveFailures {
			obs.ConsecutiveFailures = p.ConsecutiveFailures
		}
	}
	return obs
}

// EvaluateEnvironmentCanary evaluates live or supplied telemetry against the environment's CanaryPolicyRecord
// and executes progressive weight advancement, 100% promotion, or fenced auto-rollback + signed incident alert.
func (s *Service) EvaluateEnvironmentCanary(
	ctx context.Context,
	actor *domain.User,
	in EvaluateCanaryInput,
) (CanaryEvaluationResult, error) {
	var effectiveActor *domain.User
	orgID := strings.TrimSpace(in.OrgID)
	if actor != nil {
		org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "canary.evaluate")
		if err != nil {
			return CanaryEvaluationResult{}, err
		}
		if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
			return CanaryEvaluationResult{}, err
		}
		effectiveActor = actor
	} else {
		effectiveActor = s.findOrgOwnerUser(ctx, orgID)
		if effectiveActor == nil {
			return CanaryEvaluationResult{}, ErrNotFound
		}
	}

	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), orgID)
	if err != nil {
		return CanaryEvaluationResult{}, ErrNotFound
	}
	if env.CanaryReleaseID == "" {
		return CanaryEvaluationResult{}, fmt.Errorf("%w: environment %s does not have an active canary release", ErrInvalidInput, env.Name)
	}

	pol := s.GetEnvironmentCanaryPolicy(ctx, orgID, env.EnvID)
	canaryRelID := env.CanaryReleaseID

	var obs resilience.CanaryObservationWindow
	if in.TotalRequests > 0 || in.ConsecutiveFailures > 0 {
		obs = resilience.CanaryObservationWindow{
			CurrentWeightPct:    env.CanaryWeightPct,
			TotalRequests:       in.TotalRequests,
			ErrorCount:          in.ErrorCount,
			LatenciesMS:         in.LatenciesMS,
			P95LatencyMS:        in.P95LatencyMS,
			ConsecutiveFailures: in.ConsecutiveFailures,
		}
	} else {
		nSamples := in.SampleProbesCount
		if nSamples <= 0 {
			nSamples = max(6, pol.MinSampleCount+2)
		}
		obs = s.sampleLiveEnvironmentTelemetry(ctx, orgID, env, nSamples, in.ProbePath)
	}

	decision := resilience.EvaluateCanarySLOGate(resilience.CanarySLOPolicy{
		Steps:                  pol.Steps,
		MinSampleCount:         pol.MinSampleCount,
		MinAbortSampleCount:    min(3, max(1, pol.MinSampleCount)),
		MaxErrorRate:           pol.MaxErrorRate,
		MaxP95LatencyMS:        pol.MaxP95LatencyMS,
		MaxConsecutiveFailures: 2,
	}, obs)

	executed := string(decision.Action)
	updatedEnv := env

	switch decision.Action {
	case resilience.CanaryActionAdvance:
		nextEnv, uErr := s.UpdateCanaryWeight(ctx, effectiveActor, orgID, env.EnvID, decision.NextWeightPct)
		if uErr != nil {
			return CanaryEvaluationResult{}, uErr
		}
		updatedEnv = nextEnv
	case resilience.CanaryActionPromoteComplete:
		nextEnv, pErr := s.PromoteCanaryRelease(ctx, effectiveActor, orgID, env.EnvID)
		if pErr != nil {
			return CanaryEvaluationResult{}, pErr
		}
		updatedEnv = nextEnv
	case resilience.CanaryActionRollback:
		if pol.AutoRollback {
			nextEnv, aErr := s.AbortCanaryRelease(ctx, effectiveActor, orgID, env.EnvID)
			if aErr != nil {
				return CanaryEvaluationResult{}, aErr
			}
			updatedEnv = nextEnv
			s.DispatchAlertWebhooks(ctx, orgID, "canary.auto_rollback", map[string]any{
				"env_id":              env.EnvID,
				"env_name":            env.Name,
				"aborted_canary_id":   canaryRelID,
				"restored_release_id": updatedEnv.ActiveReleaseID,
				"observed_error_rate": decision.ObservedErrorRate,
				"observed_p95_ms":     decision.ObservedP95MS,
				"reason":              decision.Reason,
			})
		} else {
			executed = "rollback_recommended"
		}
	}

	now := time.Now().UTC()
	pol.LastEvaluatedAt = &now
	pol.LastAction = executed
	pol.LastObservedErrorRate = decision.ObservedErrorRate
	pol.LastObservedP95MS = decision.ObservedP95MS
	pol.LastReason = decision.Reason
	pol.UpdatedAt = now
	rawPol, _ := json.Marshal(pol)
	_ = upsertRow(ctx, s.Core.DB, domain.TableCanaryPolicies, pol.EnvID, map[string]string{
		"env_id":      pol.EnvID,
		"org_id":      pol.OrgID,
		"record_json": string(rawPol),
	})

	s.RecordAudit(ctx, orgID, effectiveActor.UserID, effectiveActor.Email, "environment", env.EnvID, "canary.evaluate", "allow",
		fmt.Sprintf("canary %s action=%s (%d%%->%d%%) err=%.2f%% p95=%.1fms: %s",
			canaryRelID, executed, decision.CurrentWeightPct, decision.NextWeightPct,
			decision.ObservedErrorRate*100, decision.ObservedP95MS, decision.Reason))
	s.Events.Publish(SSEEvent{
		OrgID: orgID,
		Type:  "canary.evaluated",
		Payload: map[string]any{
			"env_id":          env.EnvID,
			"executed_action": executed,
			"next_weight_pct": decision.NextWeightPct,
			"reason":          decision.Reason,
		},
	})

	return CanaryEvaluationResult{
		Environment:    updatedEnv,
		Policy:         pol,
		Decision:       decision,
		ExecutedAction: executed,
	}, nil
}

// ============================================================================
// Pillar 2: Scheduled Vault Secret Rotation & Zero-Downtime Reload
// ============================================================================

// ConfigureSecretRotationInput configures automated and on-demand secret rotation for an Environment secret key.
type ConfigureSecretRotationInput struct {
	OrgID          string `json:"org_id"`
	EnvID          string `json:"env_id"`
	Key            string `json:"key"`
	Enabled        bool   `json:"enabled"`
	IntervalDays   int    `json:"interval_days"`
	GraceMinutes   int    `json:"grace_minutes"`
	Prefix         string `json:"prefix,omitempty"`
	LengthBytes    int    `json:"length_bytes"`
	AutoRestartEnv bool   `json:"auto_restart_env"`
}

func (s *Service) findEnvironmentSecretMeta(ctx context.Context, orgID, envID, key string) (domain.SecretMetadata, error) {
	cleanKey := strings.TrimSpace(key)
	for _, m := range queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, orgID) {
		if m.EnvID == envID && m.Key == cleanKey && !m.Revoked {
			return m, nil
		}
	}
	return domain.SecretMetadata{}, ErrNotFound
}

// ConfigureSecretRotationPolicy saves scheduled Vault rotation & dual-version grace window policy for a secret.
func (s *Service) ConfigureSecretRotationPolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureSecretRotationInput,
) (domain.SecretRotationPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "secret.rotation_policy")
	if err != nil {
		return domain.SecretRotationPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.SecretRotationPolicyRecord{}, err
	}
	meta, err := s.findEnvironmentSecretMeta(ctx, org.OrgID, strings.TrimSpace(in.EnvID), in.Key)
	if err != nil {
		return domain.SecretRotationPolicyRecord{}, fmt.Errorf("%w: active secret %q not found on environment", ErrNotFound, in.Key)
	}

	intervalDays := in.IntervalDays
	if intervalDays <= 0 {
		intervalDays = 30
	}
	graceMin := in.GraceMinutes
	if graceMin < 0 {
		graceMin = 0
	}
	if graceMin == 0 && in.Enabled {
		graceMin = 60
	}
	lenBytes := in.LengthBytes
	if lenBytes < 16 {
		lenBytes = 24
	}

	rec := domain.SecretRotationPolicyRecord{
		SecretID:       meta.SecretID,
		OrgID:          org.OrgID,
		EnvID:          meta.EnvID,
		Key:            meta.Key,
		Enabled:        in.Enabled,
		IntervalDays:   intervalDays,
		GraceMinutes:   graceMin,
		Prefix:         strings.TrimSpace(in.Prefix),
		LengthBytes:    lenBytes,
		AutoRestartEnv: in.AutoRestartEnv,
		CurrentVersion: meta.Version,
		LastRotatedAt:  meta.RotatedAt,
		UpdatedBy:      actor.Email,
		UpdatedAt:      time.Now().UTC(),
	}
	if prev, perr := getScopedByID[domain.SecretRotationPolicyRecord](ctx, s.Core.DB, domain.TableSecretRotationPolicies, meta.SecretID, org.OrgID); perr == nil {
		rec.DualActiveUntil = prev.DualActiveUntil
		if prev.LastRotatedAt != nil {
			rec.LastRotatedAt = prev.LastRotatedAt
		}
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSecretRotationPolicies, rec.SecretID, map[string]string{
		"secret_id":   rec.SecretID,
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	}); err != nil {
		return domain.SecretRotationPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "secret", meta.SecretID, "secret.rotation_policy", "allow",
		fmt.Sprintf("configured secret rotation policy key=%s interval=%dd grace=%dm auto_restart=%v",
			rec.Key, rec.IntervalDays, rec.GraceMinutes, rec.AutoRestartEnv))
	return rec, nil
}

// ListOrgSecretRotationPolicies returns all secret rotation policies for orgID.
func (s *Service) ListOrgSecretRotationPolicies(ctx context.Context, orgID string) []domain.SecretRotationPolicyRecord {
	items := queryByOrg[domain.SecretRotationPolicyRecord](ctx, s.Core.DB, domain.TableSecretRotationPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// RotateSecretInput triggers versioned Vault secret rotation with an optional dual-key grace window and zero-downtime host reload.
type RotateSecretInput struct {
	OrgID            string `json:"org_id"`
	EnvID            string `json:"env_id"`
	Key              string `json:"key"`
	GraceMinutes     int    `json:"grace_minutes,omitempty"`
	Prefix           string `json:"prefix,omitempty"`
	LengthBytes      int    `json:"length_bytes,omitempty"`
	ExplicitNewValue string `json:"new_value,omitempty"`
	RestartEnv       *bool  `json:"restart_env,omitempty"`
}

// RotateSecretResult returns non-sensitive metadata and zero-downtime reload confirmation after rotating a secret.
type RotateSecretResult struct {
	Secret          domain.SecretMetadata           `json:"secret"`
	Rotation        vault.RotatedSecretVersion      `json:"rotation"`
	Policy          domain.SecretRotationPolicyRecord `json:"policy"`
	Restarted       bool                            `json:"restarted"`
	ActiveReleaseID string                          `json:"active_release_id,omitempty"`
}

// RotateEnvironmentSecretWithGrace rotates an environment secret inside Vault while preserving <KEY>_PREVIOUS
// during GraceMinutes and optionally performing a health-checked zero-downtime RestartEnvironment.
func (s *Service) RotateEnvironmentSecretWithGrace(
	ctx context.Context,
	actor *domain.User,
	in RotateSecretInput,
) (RotateSecretResult, error) {
	orgID := strings.TrimSpace(in.OrgID)
	var effectiveActor *domain.User
	if actor != nil {
		org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "secret.rotate")
		if err != nil {
			return RotateSecretResult{}, err
		}
		if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
			return RotateSecretResult{}, err
		}
		effectiveActor = actor
	} else {
		effectiveActor = s.findOrgOwnerUser(ctx, orgID)
		if effectiveActor == nil {
			return RotateSecretResult{}, ErrNotFound
		}
	}

	envID := strings.TrimSpace(in.EnvID)
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, envID, orgID)
	if err != nil {
		return RotateSecretResult{}, ErrNotFound
	}
	meta, err := s.findEnvironmentSecretMeta(ctx, orgID, envID, in.Key)
	if err != nil {
		return RotateSecretResult{}, fmt.Errorf("%w: active secret %q not found on environment %s", ErrNotFound, in.Key, env.Name)
	}

	pol, hasPol := getScopedByID[domain.SecretRotationPolicyRecord](ctx, s.Core.DB, domain.TableSecretRotationPolicies, meta.SecretID, orgID)
	graceMin := in.GraceMinutes
	if graceMin <= 0 {
		if hasPol == nil && pol.GraceMinutes > 0 {
			graceMin = pol.GraceMinutes
		} else {
			graceMin = 60
		}
	}
	prefix := strings.TrimSpace(in.Prefix)
	if prefix == "" && hasPol == nil {
		prefix = pol.Prefix
	}
	lenBytes := in.LengthBytes
	if lenBytes <= 0 {
		if hasPol == nil && pol.LengthBytes >= 16 {
			lenBytes = pol.LengthBytes
		} else {
			lenBytes = 24
		}
	}

	now := time.Now().UTC()
	rotVer, newVal, err := s.Vault.RotateTenantSecretWithGrace(orgID, orgID, meta.VaultPath, "value", vault.SecretRotationSpec{
		LengthBytes:      lenBytes,
		Prefix:           prefix,
		GraceTTL:         time.Duration(graceMin) * time.Minute,
		ExplicitNewValue: in.ExplicitNewValue,
	}, now)
	if err != nil {
		return RotateSecretResult{}, err
	}

	s.registerRedactionValue(orgID, newVal)
	s.registerRedactionValue(orgID+":"+envID, newVal)

	meta.Version = rotVer.Version
	meta.RotatedAt = &now
	meta.KeyFingerprint = computeSecretFingerprint(s.appSecretBytes, newVal)
	meta.UpdatedBy = effectiveActor.UserID
	rawMeta, _ := json.Marshal(meta)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSecrets, meta.SecretID, map[string]string{
		"org_id":      orgID,
		"env_id":      envID,
		"secret_key":  meta.Key,
		"record_json": string(rawMeta),
	}); err != nil {
		return RotateSecretResult{}, err
	}

	if hasPol != nil {
		pol = domain.SecretRotationPolicyRecord{
			SecretID:       meta.SecretID,
			OrgID:          orgID,
			EnvID:          envID,
			Key:            meta.Key,
			Enabled:        false,
			IntervalDays:   30,
			GraceMinutes:   graceMin,
			Prefix:         prefix,
			LengthBytes:    lenBytes,
			AutoRestartEnv: true,
		}
	}
	pol.CurrentVersion = rotVer.Version
	pol.DualActiveUntil = rotVer.PreviousExpiresAt
	pol.LastRotatedAt = &now
	pol.UpdatedBy = effectiveActor.Email
	pol.UpdatedAt = now
	rawPol, _ := json.Marshal(pol)
	_ = upsertRow(ctx, s.Core.DB, domain.TableSecretRotationPolicies, pol.SecretID, map[string]string{
		"secret_id":   pol.SecretID,
		"org_id":      pol.OrgID,
		"env_id":      pol.EnvID,
		"record_json": string(rawPol),
	})

	shouldRestart := true
	if in.RestartEnv != nil {
		shouldRestart = *in.RestartEnv
	} else if hasPol == nil {
		shouldRestart = pol.AutoRestartEnv
	}

	restarted := false
	activeRel := env.ActiveReleaseID
	if shouldRestart && env.ActiveReleaseID != "" && env.DesiredState != "stopped" {
		if reResp, rErr := s.RestartEnvironment(ctx, effectiveActor, orgID, envID); rErr == nil {
			restarted = true
			activeRel = reResp.ActiveReleaseID
		} else {
			return RotateSecretResult{}, rErr
		}
	}

	s.RecordAudit(ctx, orgID, effectiveActor.UserID, effectiveActor.Email, "secret", meta.SecretID, "secret.rotate", "allow",
		fmt.Sprintf("rotated secret %s to v%d (fp=%s dual_active=%v grace=%dm restarted=%v)",
			meta.Key, rotVer.Version, rotVer.CurrentFingerprint, rotVer.DualActive, graceMin, restarted))

	return RotateSecretResult{
		Secret:          meta,
		Rotation:        rotVer,
		Policy:          pol,
		Restarted:       restarted,
		ActiveReleaseID: activeRel,
	}, nil
}

// runDueSecretRotationsAndCanaryGates executes scheduled due secret rotations and active automated canary gates.
func (s *Service) runDueSecretRotationsAndCanaryGates(ctx context.Context) {
	now := time.Now().UTC()
	var dueRotations []domain.SecretRotationPolicyRecord
	var activeCanaryPolicies []domain.CanaryPolicyRecord

	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if rows, err := txAll(tx, domain.TableSecretRotationPolicies); err == nil {
			for _, r := range rows {
				var p domain.SecretRotationPolicyRecord
				if json.Unmarshal([]byte(r.String("record_json")), &p) == nil && p.Enabled && p.IntervalDays > 0 {
					interval := time.Duration(p.IntervalDays) * 24 * time.Hour
					if p.LastRotatedAt == nil || now.Sub(*p.LastRotatedAt) >= interval {
						dueRotations = append(dueRotations, p)
					}
				}
			}
		}
		if rows, err := txAll(tx, domain.TableCanaryPolicies); err == nil {
			for _, r := range rows {
				var cp domain.CanaryPolicyRecord
				if json.Unmarshal([]byte(r.String("record_json")), &cp) == nil && cp.Enabled {
					activeCanaryPolicies = append(activeCanaryPolicies, cp)
				}
			}
		}
		return nil
	})

	for _, p := range dueRotations {
		restart := p.AutoRestartEnv
		_, _ = s.RotateEnvironmentSecretWithGrace(ctx, nil, RotateSecretInput{
			OrgID:        p.OrgID,
			EnvID:        p.EnvID,
			Key:          p.Key,
			GraceMinutes: p.GraceMinutes,
			Prefix:       p.Prefix,
			LengthBytes:  p.LengthBytes,
			RestartEnv:   &restart,
		})
	}
	for _, cp := range activeCanaryPolicies {
		if env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, cp.EnvID, cp.OrgID); err == nil && env.CanaryReleaseID != "" {
			_, _ = s.EvaluateEnvironmentCanary(ctx, nil, EvaluateCanaryInput{
				OrgID: cp.OrgID,
				EnvID: cp.EnvID,
			})
		}
	}
}

// ============================================================================
// Pillar 3: Edge Microcaching, Origin Shield & Instant Release Purge
// ============================================================================

// ConfigureEdgeCacheInput configures HTTP EdgeMicrocache behavior on customer hosts for an Environment.
type ConfigureEdgeCacheInput struct {
	OrgID                   string   `json:"org_id"`
	EnvID                   string   `json:"env_id"`
	Enabled                 bool     `json:"enabled"`
	FreshTTLSec             int      `json:"fresh_ttl_sec"`
	StaleWhileRevalidateSec int      `json:"stale_while_revalidate_sec"`
	StaleIfErrorSec         int      `json:"stale_if_error_sec"`
	PathPrefixes            []string `json:"path_prefixes,omitempty"`
	PurgeOnCutover          bool     `json:"purge_on_cutover"`
}

func cleanPathPrefixes(raw []string) []string {
	var out []string
	for _, item := range raw {
		for _, tok := range strings.FieldsFunc(item, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';' || r == ' '
		}) {
			p := strings.TrimSpace(tok)
			if p == "" {
				continue
			}
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func (s *Service) collectEnvironmentEdgeDomains(ctx context.Context, orgID string, env domain.Environment) []string {
	var domains []string
	if env.Domain != "" {
		domains = append(domains, env.Domain)
	}
	for _, tlsRec := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, orgID) {
		if tlsRec.EnvID == env.EnvID && tlsRec.Domain != "" && !slices.Contains(domains, tlsRec.Domain) {
			domains = append(domains, tlsRec.Domain)
		}
	}
	return domains
}

// ConfigureEnvironmentEdgeCache pushes Vary/ETag-safe HTTP microcache, SWR, and stale-if-error origin shield settings to all online cluster hosts.
func (s *Service) ConfigureEnvironmentEdgeCache(
	ctx context.Context,
	actor *domain.User,
	in ConfigureEdgeCacheInput,
) (domain.EdgeCachePolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "edge_cache.configure")
	if err != nil {
		return domain.EdgeCachePolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.EdgeCachePolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.EdgeCachePolicyRecord{}, ErrNotFound
	}

	freshSec := in.FreshTTLSec
	if freshSec <= 0 {
		freshSec = 30
	}
	swrSec := max(0, in.StaleWhileRevalidateSec)
	sieSec := max(0, in.StaleIfErrorSec)
	prefixes := cleanPathPrefixes(in.PathPrefixes)
	domains := s.collectEnvironmentEdgeDomains(ctx, org.OrgID, env)

	var agg agent.ConfigureEdgeCacheResp
	for _, srvID := range env.EffectiveServerIDs() {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if serr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			return domain.EdgeCachePolicyRecord{}, derr
		}
		var resp agent.ConfigureEdgeCacheResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureEdgeCache", agent.ConfigureEdgeCacheReq{
			EnvID:                   env.EnvID,
			Domains:                 domains,
			Enabled:                 in.Enabled,
			FreshTTLSec:             freshSec,
			StaleWhileRevalidateSec: swrSec,
			StaleIfErrorSec:         sieSec,
			PathPrefixes:            prefixes,
			PurgeOnCutover:          in.PurgeOnCutover,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("edge-cache:%s:%d", env.EnvID, time.Now().UnixNano()),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.EdgeCachePolicyRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, callErr)
		}
		agg.HitsTotal += resp.HitsTotal
		agg.MissesTotal += resp.MissesTotal
		agg.StaleServedTotal += resp.StaleServedTotal
		agg.BypassedTotal += resp.BypassedTotal
		agg.PurgedTotal += resp.PurgedTotal
		agg.EntriesCurrent += resp.EntriesCurrent
	}

	rec := domain.EdgeCachePolicyRecord{
		EnvID:                   env.EnvID,
		OrgID:                   org.OrgID,
		Enabled:                 in.Enabled,
		FreshTTLSec:             freshSec,
		StaleWhileRevalidateSec: swrSec,
		StaleIfErrorSec:         sieSec,
		PathPrefixes:            prefixes,
		PurgeOnCutover:          in.PurgeOnCutover,
		HitsTotal:               agg.HitsTotal,
		MissesTotal:             agg.MissesTotal,
		StaleServedTotal:        agg.StaleServedTotal,
		BypassedTotal:           agg.BypassedTotal,
		PurgedTotal:             agg.PurgedTotal,
		EntriesCurrent:          agg.EntriesCurrent,
		UpdatedBy:               actor.Email,
		UpdatedAt:               time.Now().UTC(),
	}
	if prev, perr := getScopedByID[domain.EdgeCachePolicyRecord](ctx, s.Core.DB, domain.TableEdgeCachePolicies, env.EnvID, org.OrgID); perr == nil {
		rec.LastPurgedAt = prev.LastPurgedAt
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableEdgeCachePolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.EdgeCachePolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "edge_cache.configure", "allow",
		fmt.Sprintf("configured edge cache enabled=%v ttl=%ds swr=%ds sie=%ds purge_on_cutover=%v",
			rec.Enabled, rec.FreshTTLSec, rec.StaleWhileRevalidateSec, rec.StaleIfErrorSec, rec.PurgeOnCutover))
	return rec, nil
}

// ListOrgEdgeCachePolicies lists all EdgeCachePolicyRecord entries for orgID, refreshing live hit/miss counters from online agents.
func (s *Service) ListOrgEdgeCachePolicies(ctx context.Context, orgID string) []domain.EdgeCachePolicyRecord {
	items := queryByOrg[domain.EdgeCachePolicyRecord](ctx, s.Core.DB, domain.TableEdgeCachePolicies, orgID)
	for i := range items {
		env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, items[i].EnvID, orgID)
		if err != nil {
			continue
		}
		domains := s.collectEnvironmentEdgeDomains(ctx, orgID, env)
		var agg agent.ConfigureEdgeCacheResp
		var probed bool
		rctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		for _, srvID := range env.EffectiveServerIDs() {
			srv, serr := getScopedByID[domain.Server](rctx, s.Core.DB, domain.TableServers, srvID, orgID)
			if serr != nil || srv.State != domain.ServerOnline {
				continue
			}
			rpcCli, derr := s.dialServerAgent(rctx, orgID, srv)
			if derr != nil {
				continue
			}
			var resp agent.ConfigureEdgeCacheResp
			if invokeAgentRPC(rctx, rpcCli, agent.AgentServiceName, "GetEdgeCacheMetrics", agent.GetEdgeCacheMetricsReq{
				EnvID:   items[i].EnvID,
				Domains: domains,
			}, &resp, rpc.CallOptions{Version: agent.AgentContractV2}) == nil {
				probed = true
				agg.HitsTotal += resp.HitsTotal
				agg.MissesTotal += resp.MissesTotal
				agg.StaleServedTotal += resp.StaleServedTotal
				agg.BypassedTotal += resp.BypassedTotal
				agg.PurgedTotal += resp.PurgedTotal
				agg.EntriesCurrent += resp.EntriesCurrent
			}
			_ = rpcCli.Close()
		}
		cancel()
		if probed {
			items[i].HitsTotal = agg.HitsTotal
			items[i].MissesTotal = agg.MissesTotal
			items[i].StaleServedTotal = agg.StaleServedTotal
			items[i].BypassedTotal = agg.BypassedTotal
			items[i].PurgedTotal = agg.PurgedTotal
			items[i].EntriesCurrent = agg.EntriesCurrent
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// PurgeEnvironmentEdgeCache immediately evicts cached HTTP responses across all cluster hosts for envID.
func (s *Service) PurgeEnvironmentEdgeCache(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, pathPrefix string,
) (int, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "edge_cache.purge")
	if err != nil {
		return 0, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return 0, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return 0, ErrNotFound
	}
	cleanPrefix := strings.TrimSpace(pathPrefix)
	if cleanPrefix != "" && !strings.HasPrefix(cleanPrefix, "/") {
		cleanPrefix = "/" + cleanPrefix
	}
	domains := s.collectEnvironmentEdgeDomains(ctx, org.OrgID, env)

	totalEvicted := 0
	for _, srvID := range env.EffectiveServerIDs() {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if serr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			return totalEvicted, derr
		}
		var resp agent.PurgeEdgeCacheResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "PurgeEdgeCache", agent.PurgeEdgeCacheReq{
			EnvID:      env.EnvID,
			Domains:    domains,
			PathPrefix: cleanPrefix,
		}, &resp, rpc.CallOptions{Version: agent.AgentContractV2})
		_ = rpcCli.Close()
		if callErr != nil {
			return totalEvicted, callErr
		}
		totalEvicted += resp.EvictedCount
	}

	now := time.Now().UTC()
	if rec, perr := getScopedByID[domain.EdgeCachePolicyRecord](ctx, s.Core.DB, domain.TableEdgeCachePolicies, env.EnvID, org.OrgID); perr == nil {
		rec.LastPurgedAt = &now
		rec.PurgedTotal += uint64(max(0, totalEvicted))
		rec.UpdatedAt = now
		raw, _ := json.Marshal(rec)
		_ = upsertRow(ctx, s.Core.DB, domain.TableEdgeCachePolicies, rec.EnvID, map[string]string{
			"env_id":      rec.EnvID,
			"org_id":      rec.OrgID,
			"record_json": string(raw),
		})
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "edge_cache.purge", "allow",
		fmt.Sprintf("purged %d edge cache entries on %s (prefix=%q)", totalEvicted, env.Name, defaultStr(cleanPrefix, "*")))
	return totalEvicted, nil
}

// ============================================================================
// Pillar 4: Tamper-Evident Hash-Chained Audit Ledger & Signed Compliance Packs
// ============================================================================

func toJournalChainedEntry(r domain.AuditChainEntryRecord) journal.ChainedAuditEntry {
	return journal.ChainedAuditEntry{
		Seq:           r.Seq,
		EventID:       r.EventID,
		TenantID:      r.OrgID,
		Actor:         r.Actor,
		Action:        r.Action,
		Scope:         r.Scope,
		Outcome:       r.Outcome,
		PayloadSHA256: r.PayloadSHA256,
		Timestamp:     r.Timestamp,
		PrevHash:      r.PrevHash,
		EntryHash:     r.EntryHash,
	}
}

func (s *Service) loadOrderedAuditChain(ctx context.Context, orgID string) ([]domain.AuditChainEntryRecord, []journal.ChainedAuditEntry) {
	rows := queryByOrg[domain.AuditChainEntryRecord](ctx, s.Core.DB, domain.TableAuditChain, orgID)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Seq < rows[j].Seq })
	jEntries := make([]journal.ChainedAuditEntry, len(rows))
	for i, r := range rows {
		jEntries[i] = toJournalChainedEntry(r)
	}
	return rows, jEntries
}

// appendTamperEvidentAuditChain appends a SHA-256 hash-chained record into domain.TableAuditChain for every tenant audit event.
func (s *Service) appendTamperEvidentAuditChain(ctx context.Context, ev domain.AuditEventRecord) {
	if s.Core == nil || s.Core.DB == nil || strings.TrimSpace(ev.OrgID) == "" || ev.OrgID == "platform" {
		return
	}
	s.auditChainMu.Lock()
	defer s.auditChainMu.Unlock()

	rows, _ := s.loadOrderedAuditChain(ctx, ev.OrgID)
	var prev *journal.ChainedAuditEntry
	if len(rows) > 0 {
		tail := toJournalChainedEntry(rows[len(rows)-1])
		prev = &tail
	}

	actorLabel := defaultStr(strings.TrimSpace(ev.ActorEmail), ev.ActorID)
	scopeLabel := strings.Trim(ev.ScopeType+":"+ev.ScopeID, ":")
	chained := journal.AppendChainedAuditEntry(
		prev,
		ev.EventID,
		ev.OrgID,
		actorLabel,
		ev.Action,
		scopeLabel,
		ev.Outcome,
		[]byte(ev.Summary),
		ev.CreatedAt,
	)

	rec := domain.AuditChainEntryRecord{
		ChainID:       fmt.Sprintf("%s_%08d", ev.OrgID, chained.Seq),
		OrgID:         ev.OrgID,
		Seq:           chained.Seq,
		EventID:       chained.EventID,
		Actor:         chained.Actor,
		Action:        chained.Action,
		Scope:         chained.Scope,
		Outcome:       chained.Outcome,
		PayloadSHA256: chained.PayloadSHA256,
		Timestamp:     chained.Timestamp,
		PrevHash:      chained.PrevHash,
		EntryHash:     chained.EntryHash,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableAuditChain, rec.ChainID, map[string]string{
		"org_id":      rec.OrgID,
		"event_id":    rec.EventID,
		"record_json": string(raw),
	})
}

// AuditChainVerificationSummary summarizes live SHA-256 chain integrity and Ed25519 Merkle checkpoint status for an Organization.
type AuditChainVerificationSummary struct {
	OrgID              string                         `json:"org_id"`
	Verified           bool                           `json:"verified"`
	VerifiedCount      int                            `json:"verified_count"`
	HeadSeq            uint64                         `json:"head_seq"`
	HeadEntryHash      string                         `json:"head_entry_hash"`
	MerkleRootHex      string                         `json:"merkle_root_hex"`
	LatestCheckpoint   *domain.AuditCheckpointRecord  `json:"latest_checkpoint,omitempty"`
	CheckpointVerified bool                           `json:"checkpoint_verified"`
	Error              string                         `json:"error,omitempty"`
	RecentEntries      []domain.AuditChainEntryRecord `json:"recent_entries,omitempty"`
}

// VerifyOrgAuditChain cryptographically verifies the entire SHA-256 audit hash chain and latest Ed25519 checkpoint for orgID.
func (s *Service) VerifyOrgAuditChain(ctx context.Context, orgID string) AuditChainVerificationSummary {
	s.auditChainMu.Lock()
	rows, jEntries := s.loadOrderedAuditChain(ctx, orgID)
	s.auditChainMu.Unlock()

	out := AuditChainVerificationSummary{
		OrgID:         orgID,
		HeadEntryHash: "0000000000000000000000000000000000000000000000000000000000000000",
	}

	n, err := journal.VerifyAuditHashChain(jEntries)
	out.VerifiedCount = n
	if err != nil {
		out.Verified = false
		out.Error = err.Error()
		return out
	}
	out.Verified = true
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		out.HeadSeq = last.Seq
		out.HeadEntryHash = last.EntryHash
		start := 0
		if len(rows) > 8 {
			start = len(rows) - 8
		}
		for i := len(rows) - 1; i >= start; i-- {
			out.RecentEntries = append(out.RecentEntries, rows[i])
		}
	}
	if len(s.builderPriv) == ed25519.PrivateKeySize {
		if ephemeralCP, sErr := journal.SignAuditCheckpointEd25519(orgID, jEntries, "rawxforge-control-ed25519", s.builderPriv, time.Now().UTC()); sErr == nil {
			out.MerkleRootHex = ephemeralCP.MerkleRootHex
		}
	}

	checkpoints := queryByOrg[domain.AuditCheckpointRecord](ctx, s.Core.DB, domain.TableAuditCheckpoints, orgID)
	sort.Slice(checkpoints, func(i, j int) bool { return checkpoints[i].SignedAt.After(checkpoints[j].SignedAt) })
	if len(checkpoints) > 0 {
		cp := checkpoints[0]
		out.LatestCheckpoint = &cp
		if cp.EntryCount <= len(jEntries) && len(s.builderPub) == ed25519.PublicKeySize {
			jCP := journal.SignedAuditCheckpoint{
				TenantID:      cp.OrgID,
				ThroughSeq:    cp.ThroughSeq,
				EntryCount:    cp.EntryCount,
				HeadEntryHash: cp.HeadEntryHash,
				MerkleRootHex: cp.MerkleRootHex,
				SignerKeyID:   cp.SignerKeyID,
				PublicKeyHex:  cp.PublicKeyHex,
				SignatureHex:  cp.SignatureHex,
				SignedAt:      cp.SignedAt,
			}
			if journal.VerifyAuditCheckpointEd25519(jCP, jEntries[:cp.EntryCount], s.builderPub) == nil {
				out.CheckpointVerified = true
			}
		}
	}
	return out
}

// SignOrgAuditCheckpoint signs and persists a durable Ed25519 RFC 9162 Merkle checkpoint over orgID's audit chain.
func (s *Service) SignOrgAuditCheckpoint(ctx context.Context, actor *domain.User, orgID string) (domain.AuditCheckpointRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "compliance.checkpoint_sign")
	if err != nil {
		return domain.AuditCheckpointRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.AuditCheckpointRecord{}, err
	}

	s.auditChainMu.Lock()
	_, jEntries := s.loadOrderedAuditChain(ctx, org.OrgID)
	s.auditChainMu.Unlock()

	now := time.Now().UTC()
	signedCP, err := journal.SignAuditCheckpointEd25519(org.OrgID, jEntries, "rawxforge-control-ed25519", s.builderPriv, now)
	if err != nil {
		return domain.AuditCheckpointRecord{}, err
	}

	rec := domain.AuditCheckpointRecord{
		CheckpointID:  genID("acp"),
		OrgID:         org.OrgID,
		ThroughSeq:    signedCP.ThroughSeq,
		EntryCount:    signedCP.EntryCount,
		HeadEntryHash: signedCP.HeadEntryHash,
		MerkleRootHex: signedCP.MerkleRootHex,
		SignerKeyID:   signedCP.SignerKeyID,
		PublicKeyHex:  signedCP.PublicKeyHex,
		SignatureHex:  signedCP.SignatureHex,
		SignedAt:      signedCP.SignedAt,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAuditCheckpoints, rec.CheckpointID, map[string]string{
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.AuditCheckpointRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "audit_checkpoint", rec.CheckpointID, "compliance.checkpoint_sign", "allow",
		fmt.Sprintf("signed Ed25519 audit Merkle checkpoint through seq=%d root=%s", rec.ThroughSeq, rec.MerkleRootHex[:16]))
	return rec, nil
}

// ComplianceAccessPosture summarizes zero-secret RBAC, MFA, Passkey, and Enterprise OIDC SSO controls.
type ComplianceAccessPosture struct {
	MemberCount      int               `json:"member_count"`
	MFAEnabledUsers  int               `json:"mfa_enabled_users"`
	RegisteredPasskeys int             `json:"registered_passkeys"`
	OIDCSSOEnabled   bool              `json:"oidc_sso_enabled"`
	OIDCIssuerURL    string            `json:"oidc_issuer_url,omitempty"`
	OIDCDefaultRole  string            `json:"oidc_default_role,omitempty"`
	RoleDistribution map[string]int    `json:"role_distribution"`
}

// ComplianceTLSEvidence records active X.509 domain certificate posture without private keys.
type ComplianceTLSEvidence struct {
	Domain     string     `json:"domain"`
	EnvID      string     `json:"env_id"`
	IssuerMode string     `json:"issuer_mode"`
	Status     string     `json:"status"`
	CertSerial string     `json:"cert_serial,omitempty"`
	NotAfter   *time.Time `json:"not_after,omitempty"`
	AutoRenew  bool       `json:"auto_renew"`
}

// ComplianceAttestationEvidence summarizes CycloneDX/SPDX SBOM + Ed25519 SLSA v1.0 provenance per release.
type ComplianceAttestationEvidence struct {
	ReleaseID        string    `json:"release_id"`
	ArtifactID       string    `json:"artifact_id"`
	EnvID            string    `json:"env_id"`
	ManifestDigest   string    `json:"manifest_digest"`
	BuilderID        string    `json:"builder_id"`
	ComponentCount   int       `json:"component_count"`
	ZeroThirdPartyOK bool      `json:"zero_third_party_ok"`
	VerifiedOnHost   bool      `json:"verified_on_host"`
	CycloneDXSHA256  string    `json:"cyclonedx_sha256"`
	SPDXSHA256       string    `json:"spdx_sha256"`
	CreatedAt        time.Time `json:"created_at"`
}

// ComplianceBackupEvidence summarizes verified stateful backup and off-host S3 replication receipts.
type ComplianceBackupEvidence struct {
	BackupID          string    `json:"backup_id"`
	EnvID             string    `json:"env_id"`
	SHA256            string    `json:"sha256"`
	SizeBytes         int64     `json:"size_bytes"`
	IntegrityVerified bool      `json:"integrity_verified"`
	RestoreTested     bool      `json:"restore_tested"`
	S3ObjectKey       string    `json:"s3_object_key,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// ComplianceSecretEvidence summarizes non-secret Vault key versions and rotation fingerprints.
type ComplianceSecretEvidence struct {
	EnvID          string     `json:"env_id"`
	Key            string     `json:"key"`
	Version        int        `json:"version"`
	KeyFingerprint string     `json:"key_fingerprint"`
	RotatedAt      *time.Time `json:"rotated_at,omitempty"`
}

// ComplianceEvidencePack is a self-contained, zero-secret, Ed25519-signed SOC2/ISO-ready compliance evidence bundle.
type ComplianceEvidencePack struct {
	SchemaVersion           string                          `json:"schema_version"`
	PackID                  string                          `json:"pack_id"`
	OrgID                   string                          `json:"org_id"`
	OrgName                 string                          `json:"org_name"`
	OrgSlug                 string                          `json:"org_slug"`
	GeneratedAt             time.Time                       `json:"generated_at"`
	GeneratedBy             string                          `json:"generated_by"`
	AuditChainVerified      bool                            `json:"audit_chain_verified"`
	AuditEntryCount         int                             `json:"audit_entry_count"`
	AuditCheckpoint         journal.SignedAuditCheckpoint   `json:"audit_checkpoint"`
	AuditEntries            []journal.ChainedAuditEntry     `json:"audit_entries"`
	AccessControl           ComplianceAccessPosture         `json:"access_control"`
	TLSInventory            []ComplianceTLSEvidence         `json:"tls_inventory"`
	SupplyChainAttestations []ComplianceAttestationEvidence `json:"supply_chain_attestations"`
	BackupReceipts          []ComplianceBackupEvidence      `json:"backup_receipts"`
	SecretRotationPosture   []ComplianceSecretEvidence      `json:"secret_rotation_posture"`
	PackPayloadSHA256       string                          `json:"pack_payload_sha256"`
	SignerPublicKeyHex      string                          `json:"signer_public_key_hex"`
	PackSignatureHex        string                          `json:"pack_signature_hex"`
}

func computeCompliancePackPayloadSHA256(p ComplianceEvidencePack) (string, error) {
	cp := p
	cp.PackPayloadSHA256 = ""
	cp.PackSignatureHex = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ExportSignedComplianceEvidencePack builds and Ed25519-signs a zero-secret compliance evidence pack for orgID.
func (s *Service) ExportSignedComplianceEvidencePack(ctx context.Context, actor *domain.User, orgID string) (ComplianceEvidencePack, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "compliance.export")
	if err != nil {
		return ComplianceEvidencePack{}, err
	}

	// Record the export action first so it is included inside the signed audit checkpoint of the exported pack.
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "organization", org.OrgID, "compliance.export", "allow",
		"exported Ed25519-signed compliance evidence pack")

	s.auditChainMu.Lock()
	_, jEntries := s.loadOrderedAuditChain(ctx, org.OrgID)
	s.auditChainMu.Unlock()

	now := time.Now().UTC()
	signedCP, err := journal.SignAuditCheckpointEd25519(org.OrgID, jEntries, "rawxforge-control-ed25519", s.builderPriv, now)
	if err != nil {
		return ComplianceEvidencePack{}, err
	}

	cpRec := domain.AuditCheckpointRecord{
		CheckpointID:  genID("acp"),
		OrgID:         org.OrgID,
		ThroughSeq:    signedCP.ThroughSeq,
		EntryCount:    signedCP.EntryCount,
		HeadEntryHash: signedCP.HeadEntryHash,
		MerkleRootHex: signedCP.MerkleRootHex,
		SignerKeyID:   signedCP.SignerKeyID,
		PublicKeyHex:  signedCP.PublicKeyHex,
		SignatureHex:  signedCP.SignatureHex,
		SignedAt:      signedCP.SignedAt,
	}
	if rawCP, mErr := json.Marshal(cpRec); mErr == nil {
		_ = upsertRow(ctx, s.Core.DB, domain.TableAuditCheckpoints, cpRec.CheckpointID, map[string]string{
			"org_id":      cpRec.OrgID,
			"record_json": string(rawCP),
		})
	}

	// Access control posture
	members := queryByOrg[domain.Membership](ctx, s.Core.DB, domain.TableMemberships, org.OrgID)
	roleDist := make(map[string]int)
	mfaCount := 0
	passkeyCount := 0
	for _, m := range members {
		roleDist[m.Role]++
		if u, uErr := s.getUserByID(ctx, m.UserID); uErr == nil && u != nil && u.MFAEnabled {
			mfaCount++
		}
		_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			if rows, rErr := txAll(tx, domain.TablePasskeys); rErr == nil {
				for _, r := range rows {
					if r.String("user_id") == m.UserID {
						passkeyCount++
					}
				}
			}
			return nil
		})
	}
	access := ComplianceAccessPosture{
		MemberCount:        len(members),
		MFAEnabledUsers:    mfaCount,
		RegisteredPasskeys: passkeyCount,
		RoleDistribution:   roleDist,
	}
	if ssoCfg, sErr := getScopedByID[domain.OIDCSSOConfigRecord](ctx, s.Core.DB, domain.TableSSOConfigs, org.OrgID, org.OrgID); sErr == nil {
		access.OIDCSSOEnabled = ssoCfg.Enabled
		access.OIDCIssuerURL = ssoCfg.IssuerURL
		access.OIDCDefaultRole = ssoCfg.DefaultRole
	}

	// TLS certificate inventory (strictly zero private keys)
	var tlsEvidence []ComplianceTLSEvidence
	for _, t := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID) {
		tlsEvidence = append(tlsEvidence, ComplianceTLSEvidence{
			Domain:     t.Domain,
			EnvID:      t.EnvID,
			IssuerMode: t.IssuerMode,
			Status:     t.Status,
			CertSerial: t.CertSerial,
			NotAfter:   t.NotAfter,
			AutoRenew:  t.AutoRenew,
		})
	}
	sort.Slice(tlsEvidence, func(i, j int) bool { return tlsEvidence[i].Domain < tlsEvidence[j].Domain })

	// Supply-chain SBOM & SLSA attestations
	var attEvidence []ComplianceAttestationEvidence
	for _, a := range queryByOrg[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, org.OrgID) {
		attEvidence = append(attEvidence, ComplianceAttestationEvidence{
			ReleaseID:        a.ReleaseID,
			ArtifactID:       a.ArtifactID,
			EnvID:            a.EnvID,
			ManifestDigest:   a.ManifestDigest,
			BuilderID:        a.BuilderID,
			ComponentCount:   a.ComponentCount,
			ZeroThirdPartyOK: a.ZeroThirdPartyOK,
			VerifiedOnHost:   a.VerifiedOnHost,
			CycloneDXSHA256:  a.CycloneDXSHA256,
			SPDXSHA256:       a.SPDXSHA256,
			CreatedAt:        a.CreatedAt,
		})
	}
	sort.Slice(attEvidence, func(i, j int) bool { return attEvidence[i].CreatedAt.After(attEvidence[j].CreatedAt) })

	// Verified backup receipts
	var bkEvidence []ComplianceBackupEvidence
	for _, b := range queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, org.OrgID) {
		bkEvidence = append(bkEvidence, ComplianceBackupEvidence{
			BackupID:          b.BackupID,
			EnvID:             b.EnvID,
			SHA256:            b.SHA256,
			SizeBytes:         b.SizeBytes,
			IntegrityVerified: b.IntegrityVerified,
			RestoreTested:     b.RestoreTested,
			S3ObjectKey:       b.S3ObjectKey,
			CreatedAt:         b.CreatedAt,
		})
	}
	sort.Slice(bkEvidence, func(i, j int) bool { return bkEvidence[i].CreatedAt.After(bkEvidence[j].CreatedAt) })

	// Secret rotation posture (strictly fingerprints & versions, zero secret values)
	var secEvidence []ComplianceSecretEvidence
	for _, sm := range queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, org.OrgID) {
		if sm.Revoked {
			continue
		}
		secEvidence = append(secEvidence, ComplianceSecretEvidence{
			EnvID:          sm.EnvID,
			Key:            sm.Key,
			Version:        sm.Version,
			KeyFingerprint: sm.KeyFingerprint,
			RotatedAt:      sm.RotatedAt,
		})
	}
	sort.Slice(secEvidence, func(i, j int) bool {
		if secEvidence[i].EnvID == secEvidence[j].EnvID {
			return secEvidence[i].Key < secEvidence[j].Key
		}
		return secEvidence[i].EnvID < secEvidence[j].EnvID
	})

	pack := ComplianceEvidencePack{
		SchemaVersion:           "rawxforge.compliance_pack.v1",
		PackID:                  genID("cmp"),
		OrgID:                   org.OrgID,
		OrgName:                 org.Name,
		OrgSlug:                 org.Slug,
		GeneratedAt:             now,
		GeneratedBy:             actor.Email,
		AuditChainVerified:      true,
		AuditEntryCount:         len(jEntries),
		AuditCheckpoint:         signedCP,
		AuditEntries:            jEntries,
		AccessControl:           access,
		TLSInventory:            tlsEvidence,
		SupplyChainAttestations: attEvidence,
		BackupReceipts:          bkEvidence,
		SecretRotationPosture:   secEvidence,
		SignerPublicKeyHex:      hex.EncodeToString(s.builderPub),
	}
	payloadHash, err := computeCompliancePackPayloadSHA256(pack)
	if err != nil {
		return ComplianceEvidencePack{}, err
	}
	pack.PackPayloadSHA256 = payloadHash
	sig := ed25519.Sign(s.builderPriv, []byte("rawxforge.compliance_pack.v1|"+payloadHash))
	pack.PackSignatureHex = hex.EncodeToString(sig)
	return pack, nil
}

// VerifySignedComplianceEvidencePack verifies the outer Ed25519 pack signature, canonical payload digest,
// RFC 9162 Merkle audit checkpoint signature, and every SHA-256 hash-chained audit entry inside pack.
func VerifySignedComplianceEvidencePack(pack ComplianceEvidencePack) error {
	if pack.SchemaVersion != "rawxforge.compliance_pack.v1" {
		return errors.New("compliance: unsupported schema_version")
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(pack.SignerPublicKeyHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return errors.New("compliance: invalid signer_public_key_hex")
	}
	pub := ed25519.PublicKey(pubBytes)

	if err := journal.VerifyAuditCheckpointEd25519(pack.AuditCheckpoint, pack.AuditEntries, pub); err != nil {
		return fmt.Errorf("compliance: audit checkpoint verification failed: %w", err)
	}
	wantHash, err := computeCompliancePackPayloadSHA256(pack)
	if err != nil {
		return err
	}
	if pack.PackPayloadSHA256 != wantHash {
		return errors.New("compliance: pack_payload_sha256 mismatch (bundle tampered)")
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(pack.PackSignatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("compliance: invalid pack_signature_hex")
	}
	if !ed25519.Verify(pub, []byte("rawxforge.compliance_pack.v1|"+pack.PackPayloadSHA256), sigBytes) {
		return errors.New("compliance: Ed25519 pack signature verification failed")
	}
	return nil
}
