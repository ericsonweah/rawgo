package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

var ErrEnclaveAttestationBlocked = errors.New("enclave PCR measurement mismatch; secret unwrap blocked")

// ============================================================================
// Pillar 1: Multi-Region Geo-DNS & Latency-Weighted Anycast Failover
// ============================================================================

// ConfigureGeoDNSPolicyInput configures a Multi-Region Geo-DNS & Latency-Weighted Anycast pool.
type ConfigureGeoDNSPolicyInput struct {
	OrgID              string                   `json:"org_id"`
	EnvID              string                   `json:"env_id"`
	Enabled            bool                     `json:"enabled"`
	LatencyBiasPct     int                      `json:"latency_bias_pct"`
	AutoEvacuateErrors int                      `json:"auto_evacuate_errors"`
	FailoverTTLSeconds int                      `json:"failover_ttl_seconds"`
	EndpointsCSV       string                   `json:"endpoints_csv,omitempty"` // e.g. "us-east=iad.edge.local=100=11, eu-central=fra.edge.local=100=14, ap-northeast=nrt.edge.local=100=18"
	Endpoints          []domain.GeoEndpointItem `json:"endpoints,omitempty"`
}

func parseGeoEndpointsSpec(csv string, explicit []domain.GeoEndpointItem, fallbackDomain string) []domain.GeoEndpointItem {
	if len(explicit) > 0 {
		out := make([]domain.GeoEndpointItem, len(explicit))
		for i, ep := range explicit {
			if ep.Weight <= 0 {
				ep.Weight = 100
			}
			if ep.ObservedLatencyMS <= 0 {
				ep.ObservedLatencyMS = 12
			}
			if ep.EndpointID == "" {
				ep.EndpointID = fmt.Sprintf("ep-%s-%d", strings.ToLower(strings.TrimSpace(ep.Region)), i+1)
			}
			out[i] = ep
		}
		return out
	}

	var out []domain.GeoEndpointItem
	for idx, tok := range strings.Split(csv, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		parts := strings.Split(tok, "=")
		reg := strings.TrimSpace(parts[0])
		host := reg + "." + defaultStr(fallbackDomain, "anycast.local")
		weight := 100
		rtt := int64(12)
		if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
			host = strings.TrimSpace(parts[1])
		}
		if len(parts) >= 3 {
			if w, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil && w > 0 {
				weight = w
			}
		}
		if len(parts) >= 4 {
			if l, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64); err == nil && l > 0 {
				rtt = l
			}
		}
		out = append(out, domain.GeoEndpointItem{
			EndpointID:        fmt.Sprintf("ep-%s-%d", strings.ToLower(reg), idx+1),
			Region:            reg,
			TargetHost:        host,
			Weight:            weight,
			ObservedLatencyMS: rtt,
			Healthy:           true,
		})
	}
	if len(out) == 0 {
		base := defaultStr(fallbackDomain, "anycast.local")
		out = []domain.GeoEndpointItem{
			{EndpointID: "ep-us-east-1", Region: "us-east", TargetHost: "iad." + base, Weight: 100, ObservedLatencyMS: 11, Healthy: true},
			{EndpointID: "ep-eu-central-2", Region: "eu-central", TargetHost: "fra." + base, Weight: 100, ObservedLatencyMS: 14, Healthy: true},
			{EndpointID: "ep-ap-northeast-3", Region: "ap-northeast", TargetHost: "nrt." + base, Weight: 100, ObservedLatencyMS: 18, Healthy: true},
		}
	}
	return out
}

func toDiscoveryGeoPolicy(rec domain.GeoDNSPolicyRecord) discovery.GeoRoutingPolicy {
	eps := make([]discovery.GeoEndpoint, 0, len(rec.Endpoints))
	for _, ep := range rec.Endpoints {
		eps = append(eps, discovery.GeoEndpoint{
			EndpointID:        ep.EndpointID,
			Region:            ep.Region,
			TargetHost:        ep.TargetHost,
			Weight:            ep.Weight,
			ObservedLatencyMS: ep.ObservedLatencyMS,
			Healthy:           ep.Healthy,
			Evacuated:         ep.Evacuated,
			EvacuationReason:  ep.EvacuationReason,
		})
	}
	return discovery.GeoRoutingPolicy{
		PolicyID:           rec.PolicyID,
		Domain:             rec.Domain,
		Enabled:            rec.Enabled,
		LatencyBiasPct:     rec.LatencyBiasPct,
		AutoEvacuateErrors: rec.AutoEvacuateErrors,
		FailoverTTLSeconds: rec.FailoverTTLSeconds,
		Endpoints:          eps,
	}
}

func applyGeoTelemetryToRecord(rec *domain.GeoDNSPolicyRecord, pol discovery.GeoRoutingPolicy, tel discovery.GeoPoolTelemetry) {
	eps := make([]domain.GeoEndpointItem, 0, len(pol.Endpoints))
	for _, ep := range pol.Endpoints {
		eps = append(eps, domain.GeoEndpointItem{
			EndpointID:        ep.EndpointID,
			Region:            ep.Region,
			TargetHost:        ep.TargetHost,
			Weight:            ep.Weight,
			ObservedLatencyMS: ep.ObservedLatencyMS,
			Healthy:           ep.Healthy,
			Evacuated:         ep.Evacuated,
			EvacuationReason:  ep.EvacuationReason,
		})
	}
	rec.Endpoints = eps
	rec.TotalQueries = tel.TotalQueries
	rec.PrimaryRegionHits = tel.PrimaryRegionHits
	rec.FailoverHits = tel.FailoverHits
	rec.PoolHealthPct = tel.PoolHealthPct
	rec.EvacuatedRegions = tel.EvacuatedRegions
	sims := make([]domain.GeoSimulationItem, 0, len(tel.RecentSimulations))
	for _, sim := range tel.RecentSimulations {
		cands := make([]domain.GeoCandidateScoreItem, 0, len(sim.Candidates))
		for _, c := range sim.Candidates {
			cands = append(cands, domain.GeoCandidateScoreItem{
				EndpointID:         c.EndpointID,
				Region:             c.Region,
				TargetHost:         c.TargetHost,
				Eligible:           c.Eligible,
				GeoDistancePenalty: c.GeoDistancePenalty,
				ObservedLatencyMS:  c.ObservedLatencyMS,
				EffectiveLatencyMS: c.EffectiveLatencyMS,
				TrafficSharePct:    c.TrafficSharePct,
				SkipReason:         c.SkipReason,
			})
		}
		sims = append(sims, domain.GeoSimulationItem{
			ClientRegion:           sim.ClientRegion,
			SelectedEndpointID:     sim.SelectedEndpointID,
			SelectedRegion:         sim.SelectedRegion,
			SelectedTargetHost:     sim.SelectedTargetHost,
			EffectiveLatencyMS:     sim.EffectiveLatencyMS,
			FailoverTriggered:      sim.FailoverTriggered,
			EvacuatedPrimaryRegion: sim.EvacuatedPrimaryRegion,
			PoolHealthPct:          sim.PoolHealthPct,
			Candidates:             cands,
			EvaluatedAt:            sim.EvaluatedAt,
		})
	}
	rec.RecentSimulations = sims
}

// ConfigureEnvGeoDNSPolicy configures Multi-Region Geo-DNS & Latency-Weighted Anycast Failover for an Environment.
func (s *Service) ConfigureEnvGeoDNSPolicy(
	ctx context.Context,
	actor *domain.User,
	in ConfigureGeoDNSPolicyInput,
) (domain.GeoDNSPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "geodns.configure")
	if err != nil {
		return domain.GeoDNSPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.GeoDNSPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.GeoDNSPolicyRecord{}, ErrNotFound
	}

	bias := in.LatencyBiasPct
	if bias <= 0 || bias > 100 {
		bias = 80
	}
	eps := parseGeoEndpointsSpec(in.EndpointsCSV, in.Endpoints, env.Domain)
	rec := domain.GeoDNSPolicyRecord{
		PolicyID:           "geo_" + env.EnvID,
		OrgID:              org.OrgID,
		EnvID:              env.EnvID,
		Domain:             defaultStr(env.Domain, env.Name+".local"),
		Enabled:            in.Enabled,
		LatencyBiasPct:     bias,
		AutoEvacuateErrors: max(2, in.AutoEvacuateErrors),
		FailoverTTLSeconds: max(15, in.FailoverTTLSeconds),
		Endpoints:          eps,
		UpdatedBy:          actor.Email,
		UpdatedAt:          time.Now().UTC(),
	}
	normPol := s.GeoDNSRegistry.UpsertPolicy(toDiscoveryGeoPolicy(rec))
	tel := s.GeoDNSRegistry.Telemetry(rec.PolicyID)
	applyGeoTelemetryToRecord(&rec, normPol, tel)

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableGeoDNSPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.GeoDNSPolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "geodns_policy", rec.PolicyID, "geodns.configure", "allow",
		fmt.Sprintf("configured %d-region Geo-DNS Anycast pool for %s (latency_bias=%d%%)", len(rec.Endpoints), rec.Domain, rec.LatencyBiasPct))
	return rec, nil
}

// EvacuateEnvGeoDNSRegion evacuates or restores an entire geographic region in an environment's Anycast pool.
func (s *Service) EvacuateEnvGeoDNSRegion(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, region, reason string,
	evacuated bool,
) (domain.GeoDNSPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "geodns.evacuate")
	if err != nil {
		return domain.GeoDNSPolicyRecord{}, err
	}
	rec, err := getScopedByID[domain.GeoDNSPolicyRecord](ctx, s.Core.DB, domain.TableGeoDNSPolicies, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.GeoDNSPolicyRecord{}, ErrNotFound
	}
	// Hydrate registry if needed
	s.GeoDNSRegistry.UpsertPolicy(toDiscoveryGeoPolicy(rec))
	updatedPol, ok := s.GeoDNSRegistry.SetRegionEvacuation(rec.PolicyID, region, defaultStr(reason, "operator regional evacuation"), evacuated)
	if !ok {
		return domain.GeoDNSPolicyRecord{}, fmt.Errorf("%w: region %q not found in Geo-DNS pool", ErrInvalidInput, region)
	}
	tel := s.GeoDNSRegistry.Telemetry(rec.PolicyID)
	applyGeoTelemetryToRecord(&rec, updatedPol, tel)
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableGeoDNSPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "geodns_policy", rec.PolicyID, "geodns.evacuate", "allow",
		fmt.Sprintf("region=%s evacuated=%t health=%d%%", region, evacuated, rec.PoolHealthPct))
	if evacuated {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "geodns.region_evacuated", map[string]any{
			"policy_id":      rec.PolicyID,
			"env_id":         rec.EnvID,
			"region":         region,
			"pool_health_pct": rec.PoolHealthPct,
		})
	}
	return rec, nil
}

// SimulateEnvGeoDNSRoute runs a synthetic client-region Anycast resolution and dispatches failover alerts if triggered.
func (s *Service) SimulateEnvGeoDNSRoute(
	ctx context.Context,
	actor *domain.User,
	orgID, envID, clientRegion string,
) (domain.GeoSimulationItem, domain.GeoDNSPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "geodns.simulate")
	if err != nil {
		return domain.GeoSimulationItem{}, domain.GeoDNSPolicyRecord{}, err
	}
	rec, err := getScopedByID[domain.GeoDNSPolicyRecord](ctx, s.Core.DB, domain.TableGeoDNSPolicies, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.GeoSimulationItem{}, domain.GeoDNSPolicyRecord{}, ErrNotFound
	}
	pol := s.GeoDNSRegistry.UpsertPolicy(toDiscoveryGeoPolicy(rec))
	// Preserve any previously persisted query counters/simulations by re-evaluating on the live registry
	_ = pol
	dec := s.GeoDNSRegistry.EvaluateClientRoute(rec.PolicyID, clientRegion)
	tel := s.GeoDNSRegistry.Telemetry(rec.PolicyID)
	applyGeoTelemetryToRecord(&rec, toDiscoveryGeoPolicy(rec), tel)
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableGeoDNSPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})

	var outSim domain.GeoSimulationItem
	if len(rec.RecentSimulations) > 0 {
		outSim = rec.RecentSimulations[0]
	}
	if dec.FailoverTriggered {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "geodns.failover_triggered", map[string]any{
			"policy_id":                rec.PolicyID,
			"client_region":            dec.ClientRegion,
			"evacuated_primary_region": dec.EvacuatedPrimaryRegion,
			"selected_region":          dec.SelectedRegion,
			"effective_latency_ms":     dec.EffectiveLatencyMS,
		})
	}
	return outSim, rec, nil
}

// ListOrgGeoDNSPolicies returns all Geo-DNS Anycast policies for orgID.
func (s *Service) ListOrgGeoDNSPolicies(ctx context.Context, orgID string) []domain.GeoDNSPolicyRecord {
	items := queryByOrg[domain.GeoDNSPolicyRecord](ctx, s.Core.DB, domain.TableGeoDNSPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// ============================================================================
// Pillar 2: Confidential Computing & TPM/Enclave Host Attestation
// ============================================================================

// AttestServerEnclaveInput configures golden TPM/TEE PCR baseline attestation and PCR-sealed Vault secret unwrap.
type AttestServerEnclaveInput struct {
	OrgID          string `json:"org_id"`
	ServerID       string `json:"server_id"`
	EnclaveProfile string `json:"enclave_profile"` // "tpm2-quote", "sev-snp", "tdx", "software-measured-boot"
	PinNewBaseline bool   `json:"pin_new_baseline"`
}

func (s *Service) deriveOrgPCRWrappingKey(orgID string) []byte {
	h := sha256.Sum256(append([]byte("rawxforge:pcr-wrap:v1|"+orgID+"|"), s.appSecretBytes...))
	return h[:]
}

// AttestAndSealServerEnclave challenges HostAgent for a fresh Ed25519 TPM/Enclave quote, verifies golden PCRs,
// and cryptographically seals + unwraps Vault secrets against the host's live PCR measurements.
func (s *Service) AttestAndSealServerEnclave(
	ctx context.Context,
	actor *domain.User,
	in AttestServerEnclaveInput,
) (domain.EnclaveAttestationRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "enclave.attest")
	if err != nil {
		return domain.EnclaveAttestationRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.EnclaveAttestationRecord{}, err
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, strings.TrimSpace(in.ServerID), org.OrgID)
	if err != nil {
		return domain.EnclaveAttestationRecord{}, ErrNotFound
	}

	prof := strings.ToLower(strings.TrimSpace(in.EnclaveProfile))
	if prof != "sev-snp" && prof != "tdx" && prof != "software-measured-boot" {
		prof = "tpm2-quote"
	}

	nonceBytes := make([]byte, 16)
	_, _ = rand.Read(nonceBytes)
	nonceHex := hex.EncodeToString(nonceBytes)

	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.EnclaveAttestationRecord{}, err
	}
	var qResp agent.AttestHostEnclaveResp
	cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "AttestHostEnclave", agent.AttestHostEnclaveReq{
		ChallengeNonceHex: nonceHex,
		EnclaveProfile:    prof,
	}, &qResp, rpc.CallOptions{Version: agent.AgentContractV2})
	_ = rpcCli.Close()
	if cErr != nil {
		return domain.EnclaveAttestationRecord{}, cErr
	}

	existing, hasExisting := getScopedByID[domain.EnclaveAttestationRecord](ctx, s.Core.DB, domain.TableEnclaveAttestations, srv.ServerID, org.OrgID)
	goldenPCR0 := qResp.Quote.Registers.PCR0Hex
	goldenPCR4 := qResp.Quote.Registers.PCR4Hex
	goldenPCR7 := qResp.Quote.Registers.PCR7Hex
	pinnedPub := qResp.Quote.QuotePublicKeyHex
	if hasExisting == nil && !in.PinNewBaseline && existing.GoldenPCR4Hex != "" {
		goldenPCR0 = existing.GoldenPCR0Hex
		goldenPCR4 = existing.GoldenPCR4Hex
		goldenPCR7 = existing.GoldenPCR7Hex
		pinnedPub = existing.QuotePublicKeyHex
	}

	baselinePol := crypto.AttestationBaselinePolicy{
		AllowedPCR0:       []string{goldenPCR0},
		AllowedPCR4:       []string{goldenPCR4},
		AllowedPCR7:       []string{goldenPCR7},
		PinnedQuotePubHex: pinnedPub,
		MaxQuoteAge:       5 * time.Minute,
	}
	verifyErr := crypto.VerifyHostAttestationQuote(qResp.Quote, nonceHex, baselinePol, time.Now().UTC())

	// Also perform cryptographic PCR-sealed Vault secret bundle unseal round-trip against golden PCRs!
	secrets := queryByOrg[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, org.OrgID)
	secretMap := map[string]string{"ENCLAVE_ATTESTED_HOST": srv.ServerID}
	for _, sm := range secrets {
		secretMap[sm.Key] = "vault-sealed:" + sm.SecretID
	}
	secretPayload, _ := json.Marshal(secretMap)

	wrapKey := s.deriveOrgPCRWrappingKey(org.OrgID)
	goldenRegs := crypto.HostMeasurementRegisters{
		EnclaveProfile: prof,
		PCR0Hex:        goldenPCR0,
		PCR4Hex:        goldenPCR4,
		PCR7Hex:        goldenPCR7,
	}
	envelope, sErr := crypto.SealSecretToPCRs(wrapKey, qResp.Quote.HostID, goldenRegs, secretPayload)
	if sErr != nil {
		return domain.EnclaveAttestationRecord{}, sErr
	}

	unsealNonceBytes := make([]byte, 16)
	_, _ = rand.Read(unsealNonceBytes)
	unsealNonceHex := hex.EncodeToString(unsealNonceBytes)

	rpcCli2, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
	if dErr != nil {
		return domain.EnclaveAttestationRecord{}, dErr
	}
	var uResp agent.UnsealHostPCRBundleResp
	opKey := genID("pcrseal")
	uErr := invokeAgentRPC(ctx, rpcCli2, agent.AgentServiceName, "UnsealHostPCRBundle", agent.UnsealHostPCRBundleReq{
		EnvID:             "srv_" + srv.ServerID,
		ChallengeNonceHex: unsealNonceHex,
		WrappingKeyHex:    hex.EncodeToString(wrapKey),
		Envelope:          envelope,
		Policy:            baselinePol,
	}, &uResp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: fmt.Sprintf("pcr-unseal:%s:%s", srv.ServerID, opKey),
	})
	_ = rpcCli2.Close()

	now := time.Now().UTC()
	status := "verified"
	unsealOK := verifyErr == nil && uErr == nil && uResp.Unsealed
	unsealReason := fmt.Sprintf("Cryptographically unsealed %d Vault secret(s) under %s PCR composite digest", len(secretMap), prof)
	if !unsealOK {
		status = "pcr_drift_blocked"
		if verifyErr != nil {
			unsealReason = verifyErr.Error()
		} else if uErr != nil {
			unsealReason = uErr.Error()
		} else {
			unsealReason = "host failed PCR-bound AES-256-GCM unwrap"
		}
	}

	rec := domain.EnclaveAttestationRecord{
		AttestationID:               "enc_" + srv.ServerID,
		OrgID:                       org.OrgID,
		ServerID:                    srv.ServerID,
		ServerName:                  srv.Name,
		EnclaveProfile:              prof,
		RequireVerifiedBeforeUnseal: true,
		PCR0Hex:                     qResp.Quote.Registers.PCR0Hex,
		PCR4Hex:                     qResp.Quote.Registers.PCR4Hex,
		PCR7Hex:                     qResp.Quote.Registers.PCR7Hex,
		CompositeMeasurementSHA256:  qResp.Quote.CompositeMeasurementSHA256,
		QuotePublicKeyHex:           qResp.Quote.QuotePublicKeyHex,
		QuoteSignatureHex:           qResp.Quote.QuoteSignatureHex,
		GoldenPCR0Hex:               goldenPCR0,
		GoldenPCR4Hex:               goldenPCR4,
		GoldenPCR7Hex:               goldenPCR7,
		Status:                      status,
		SealedSecretsCount:          len(secretMap),
		LastUnsealVerified:          unsealOK,
		LastUnsealReason:            unsealReason,
		VerifiedAt:                  now,
		UpdatedBy:                   actor.Email,
		UpdatedAt:                   now,
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableEnclaveAttestations, srv.ServerID, map[string]string{
		"server_id":   srv.ServerID,
		"org_id":      org.OrgID,
		"record_json": string(raw),
	})

	if !unsealOK {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "enclave_attestation", rec.AttestationID, "enclave.unseal_blocked", "deny",
			fmt.Sprintf("blocked Vault secret unwrap on %s due to PCR drift (%s)", srv.Name, unsealReason))
		s.DispatchAlertWebhooks(ctx, org.OrgID, "enclave.attestation_blocked", map[string]any{
			"server_id":     srv.ServerID,
			"server_name":   srv.Name,
			"observed_pcr4": rec.PCR4Hex,
			"golden_pcr4":   rec.GoldenPCR4Hex,
			"reason":        unsealReason,
		})
		return rec, fmt.Errorf("%w: %s", ErrEnclaveAttestationBlocked, unsealReason)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "enclave_attestation", rec.AttestationID, "enclave.attest", "allow",
		fmt.Sprintf("verified %s quote on %s and unsealed %d PCR-bound secret(s)", prof, srv.Name, rec.SealedSecretsCount))
	s.DispatchAlertWebhooks(ctx, org.OrgID, "enclave.host_attested", map[string]any{
		"server_id":                    srv.ServerID,
		"enclave_profile":              rec.EnclaveProfile,
		"composite_measurement_sha256": rec.CompositeMeasurementSHA256,
		"sealed_secrets_count":         rec.SealedSecretsCount,
	})
	return rec, nil
}

// ListOrgEnclaveAttestations returns all Confidential Enclave PCR attestation records for orgID.
func (s *Service) ListOrgEnclaveAttestations(ctx context.Context, orgID string) []domain.EnclaveAttestationRecord {
	items := queryByOrg[domain.EnclaveAttestationRecord](ctx, s.Core.DB, domain.TableEnclaveAttestations, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// ============================================================================
// Pillar 3: Immutable Change-Data-Capture (CDC) Event Streaming & Replay
// ============================================================================

func (s *Service) ensureOrgCDCStreamLocked(ctx context.Context, orgID string) (*cdc.ImmutableMutationStream, domain.CDCStreamLedgerRecord) {
	rec, err := getScopedByID[domain.CDCStreamLedgerRecord](ctx, s.Core.DB, domain.TableCDCStreams, orgID, orgID)
	if err != nil {
		rec = domain.CDCStreamLedgerRecord{
			StreamID:      "cdc_" + orgID,
			OrgID:         orgID,
			Enabled:       true,
			WebhookFanOut: false,
			ChainVerified: true,
			UpdatedAt:     time.Now().UTC(),
		}
	}
	stream := s.cdcStreams[orgID]
	if stream == nil {
		seed := make([]cdc.MutationStreamEvent, 0, len(rec.Events))
		for _, ev := range rec.Events {
			seed = append(seed, cdc.MutationStreamEvent{
				Seq:             ev.Seq,
				TenantID:        orgID,
				EntityType:      ev.EntityType,
				EntityID:        ev.EntityID,
				Operation:       cdc.CDCOpKind(ev.Operation),
				Actor:           ev.Actor,
				Payload:         ev.Payload,
				PrevHashSHA256:  ev.PrevHashSHA256,
				EventHashSHA256: ev.EventHashSHA256,
				OccurredAt:      ev.OccurredAt,
			})
		}
		stream = cdc.NewImmutableMutationStream(seed...)
		for _, cp := range rec.Checkpoints {
			stream.AdvanceCheckpoint(orgID, cp.ConsumerID, cp.LastAckedSeq)
		}
		s.cdcStreams[orgID] = stream
	}
	return stream, rec
}

func persistCDCStreamRecordLocked(ctx context.Context, s *Service, orgID string, stream *cdc.ImmutableMutationStream, rec *domain.CDCStreamLedgerRecord) {
	ok, head := stream.VerifyIntegrity()
	evs := stream.ReadTenantEvents(orgID, 0, 500)
	items := make([]domain.CDCStreamEventItem, 0, len(evs))
	for _, e := range evs {
		sum, _ := e.Payload["_summary"].(string)
		items = append(items, domain.CDCStreamEventItem{
			Seq:             e.Seq,
			EntityType:      e.EntityType,
			EntityID:        e.EntityID,
			Operation:       string(e.Operation),
			Actor:           e.Actor,
			Summary:         sum,
			Payload:         e.Payload,
			PrevHashSHA256:  e.PrevHashSHA256,
			EventHashSHA256: e.EventHashSHA256,
			OccurredAt:      e.OccurredAt,
		})
	}
	cps := stream.ListCheckpoints(orgID)
	cpItems := make([]domain.CDCConsumerCheckpointItem, 0, len(cps))
	for _, c := range cps {
		cpItems = append(cpItems, domain.CDCConsumerCheckpointItem{
			ConsumerID:   c.ConsumerID,
			LastAckedSeq: c.LastAckedSeq,
			LagEvents:    c.LagEvents,
			UpdatedAt:    c.UpdatedAt,
		})
	}
	rec.HeadSeq = head
	rec.ChainVerified = ok
	rec.Events = items
	rec.Checkpoints = cpItems
	rec.UpdatedAt = time.Now().UTC()

	raw, _ := json.Marshal(*rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableCDCStreams, orgID, map[string]string{
		"org_id":      orgID,
		"record_json": string(raw),
	})
}

func (s *Service) appendDomainCDCMutationFromAudit(ctx context.Context, aud domain.AuditEventRecord) {
	if aud.Outcome != "allow" || aud.ScopeType == "" || strings.HasPrefix(aud.Action, "cdc.") {
		return
	}
	op := cdc.CDCOpUpdate
	lowAct := strings.ToLower(aud.Action)
	if strings.Contains(lowAct, "create") || strings.Contains(lowAct, "enroll") || strings.Contains(lowAct, "mint") || strings.Contains(lowAct, "start") || strings.Contains(lowAct, "bootstrap") {
		op = cdc.CDCOpInsert
	} else if strings.Contains(lowAct, "delete") || strings.Contains(lowAct, "revoke") || strings.Contains(lowAct, "abort") {
		op = cdc.CDCOpDelete
	}

	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, aud.OrgID)
	if !rec.Enabled {
		s.cdcMu.Unlock()
		return
	}
	ev := stream.AppendMutation(aud.OrgID, aud.ScopeType, defaultStr(aud.ScopeID, aud.EventID), op, aud.ActorEmail, map[string]any{
		"action":   aud.Action,
		"_summary": aud.Summary,
	}, aud.CreatedAt)
	persistCDCStreamRecordLocked(ctx, s, aud.OrgID, stream, &rec)
	fanOut := rec.WebhookFanOut
	s.cdcMu.Unlock()

	s.Events.Publish(SSEEvent{
		OrgID: aud.OrgID,
		Type:  "cdc_mutation",
		Payload: map[string]any{
			"seq":         ev.Seq,
			"entity_type": ev.EntityType,
			"entity_id":   ev.EntityID,
			"operation":   ev.Operation,
			"event_hash":  ev.EventHashSHA256,
		},
	})
	if fanOut {
		s.DispatchAlertWebhooks(ctx, aud.OrgID, "cdc.mutation_emitted", map[string]any{
			"seq":               ev.Seq,
			"entity_type":       ev.EntityType,
			"entity_id":         ev.EntityID,
			"operation":         ev.Operation,
			"event_hash_sha256": ev.EventHashSHA256,
		})
	}
}

// ConfigureOrgCDCStream configures CDC stream capture and HMAC webhook fan-out for an organization.
func (s *Service) ConfigureOrgCDCStream(
	ctx context.Context,
	actor *domain.User,
	orgID string,
	enabled bool,
	webhookFanOut bool,
) (domain.CDCStreamLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cdc.configure")
	if err != nil {
		return domain.CDCStreamLedgerRecord{}, err
	}
	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, org.OrgID)
	rec.Enabled = enabled
	rec.WebhookFanOut = webhookFanOut
	persistCDCStreamRecordLocked(ctx, s, org.OrgID, stream, &rec)
	s.cdcMu.Unlock()
	return rec, nil
}

// EmitOrgCDCMutation appends an explicit domain entity state mutation to the org's hash-chained CDC log.
func (s *Service) EmitOrgCDCMutation(
	ctx context.Context,
	actor *domain.User,
	orgID, entityType, entityID, operation string,
	payload map[string]any,
) (domain.CDCStreamEventItem, domain.CDCStreamLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cdc.emit")
	if err != nil {
		return domain.CDCStreamEventItem{}, domain.CDCStreamLedgerRecord{}, err
	}
	op := cdc.CDCOpUpdate
	switch strings.ToUpper(strings.TrimSpace(operation)) {
	case "INSERT":
		op = cdc.CDCOpInsert
	case "DELETE":
		op = cdc.CDCOpDelete
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if _, ok := payload["_summary"]; !ok {
		payload["_summary"] = fmt.Sprintf("%s %s:%s", op, entityType, entityID)
	}

	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, org.OrgID)
	rec.Enabled = true
	ev := stream.AppendMutation(org.OrgID, defaultStr(entityType, "workload"), defaultStr(entityID, genID("ent")), op, actor.Email, payload, time.Now().UTC())
	persistCDCStreamRecordLocked(ctx, s, org.OrgID, stream, &rec)
	fanOut := rec.WebhookFanOut
	s.cdcMu.Unlock()

	s.Events.Publish(SSEEvent{
		OrgID: org.OrgID,
		Type:  "cdc_mutation",
		Payload: map[string]any{
			"seq":         ev.Seq,
			"entity_type": ev.EntityType,
			"entity_id":   ev.EntityID,
			"operation":   ev.Operation,
		},
	})
	if fanOut {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "cdc.mutation_emitted", map[string]any{
			"seq":               ev.Seq,
			"entity_type":       ev.EntityType,
			"entity_id":         ev.EntityID,
			"operation":         ev.Operation,
			"event_hash_sha256": ev.EventHashSHA256,
		})
	}

	sum, _ := ev.Payload["_summary"].(string)
	return domain.CDCStreamEventItem{
		Seq:             ev.Seq,
		EntityType:      ev.EntityType,
		EntityID:        ev.EntityID,
		Operation:       string(ev.Operation),
		Actor:           ev.Actor,
		Summary:         sum,
		Payload:         ev.Payload,
		PrevHashSHA256:  ev.PrevHashSHA256,
		EventHashSHA256: ev.EventHashSHA256,
		OccurredAt:      ev.OccurredAt,
	}, rec, nil
}

// AdvanceOrgCDCCheckpoint updates a named consumer's durable cursor position in the org's CDC stream.
func (s *Service) AdvanceOrgCDCCheckpoint(
	ctx context.Context,
	actor *domain.User,
	orgID, consumerID string,
	ackSeq uint64,
) (domain.CDCConsumerCheckpointItem, domain.CDCStreamLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cdc.checkpoint")
	if err != nil {
		return domain.CDCConsumerCheckpointItem{}, domain.CDCStreamLedgerRecord{}, err
	}
	cons := strings.TrimSpace(consumerID)
	if cons == "" {
		cons = "warehouse-replica-sink"
	}
	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, org.OrgID)
	cp := stream.AdvanceCheckpoint(org.OrgID, cons, ackSeq)
	persistCDCStreamRecordLocked(ctx, s, org.OrgID, stream, &rec)
	s.cdcMu.Unlock()

	return domain.CDCConsumerCheckpointItem{
		ConsumerID:   cp.ConsumerID,
		LastAckedSeq: cp.LastAckedSeq,
		LagEvents:    cp.LagEvents,
		UpdatedAt:    cp.UpdatedAt,
	}, rec, nil
}

// ReplayOrgCDCState executes a deterministic point-in-time state reconstruction up to upToSeq (0 = head).
func (s *Service) ReplayOrgCDCState(
	ctx context.Context,
	actor *domain.User,
	orgID, entityType string,
	upToSeq uint64,
) (cdc.ReplayProjectionResult, domain.CDCStreamLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "cdc.replay")
	if err != nil {
		return cdc.ReplayProjectionResult{}, domain.CDCStreamLedgerRecord{}, err
	}
	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, org.OrgID)
	proj := stream.ReplayStateAt(org.OrgID, strings.TrimSpace(entityType), upToSeq, nil)
	repItem := domain.CDCReplaySummaryItem{
		ReplayID:          genID("cdcrep"),
		EntityType:        defaultStr(strings.TrimSpace(entityType), "*"),
		TargetSeq:         proj.TargetSeq,
		AppliedEvents:     proj.AppliedEvents,
		ActiveEntityCount: proj.ActiveEntityCount,
		ChainVerified:     proj.ChainVerified,
		StateDigestSHA256: proj.StateDigestSHA256,
		ReplayedBy:        actor.Email,
		ReplayedAt:        proj.ReplayedAt,
	}
	rec.RecentReplays = append([]domain.CDCReplaySummaryItem{repItem}, rec.RecentReplays...)
	if len(rec.RecentReplays) > 10 {
		rec.RecentReplays = rec.RecentReplays[:10]
	}
	persistCDCStreamRecordLocked(ctx, s, org.OrgID, stream, &rec)
	s.cdcMu.Unlock()

	return proj, rec, nil
}

// GetOrgCDCStream returns the live hash-chained CDC stream ledger for orgID (with newest events first for UI display).
func (s *Service) GetOrgCDCStream(ctx context.Context, orgID string) domain.CDCStreamLedgerRecord {
	s.cdcMu.Lock()
	stream, rec := s.ensureOrgCDCStreamLocked(ctx, orgID)
	ok, head := stream.VerifyIntegrity()
	rec.ChainVerified = ok
	rec.HeadSeq = head
	cps := stream.ListCheckpoints(orgID)
	cpItems := make([]domain.CDCConsumerCheckpointItem, 0, len(cps))
	for _, c := range cps {
		cpItems = append(cpItems, domain.CDCConsumerCheckpointItem{
			ConsumerID:   c.ConsumerID,
			LastAckedSeq: c.LastAckedSeq,
			LagEvents:    c.LagEvents,
			UpdatedAt:    c.UpdatedAt,
		})
	}
	rec.Checkpoints = cpItems
	evs := slices.Clone(rec.Events)
	s.cdcMu.Unlock()

	// Reverse events so newest sequence appears at top of UI ledger (cap to latest 8 for crisp viewport framing)
	slices.Reverse(evs)
	if len(evs) > 8 {
		evs = evs[:8]
	}
	rec.Events = evs
	return rec
}

// ============================================================================
// Pillar 4: Adaptive Autoscaling & Queue-Lag Horizontal Replica Autopilot
// ============================================================================

// ConfigureAutoscalerInput configures PID + cooldown-stabilized horizontal replica scaling for an Environment.
type ConfigureAutoscalerInput struct {
	OrgID                    string  `json:"org_id"`
	EnvID                    string  `json:"env_id"`
	Enabled                  bool    `json:"enabled"`
	MinReplicas              int     `json:"min_replicas"`
	MaxReplicas              int     `json:"max_replicas"`
	TargetP95LatencyMS       float64 `json:"target_p95_latency_ms"`
	TargetInFlightPerReplica float64 `json:"target_in_flight_per_replica"`
	TargetQueueLag           float64 `json:"target_queue_lag"`
	ScaleUpCooldownSec       int     `json:"scale_up_cooldown_sec"`
	ScaleDownCooldownSec     int     `json:"scale_down_cooldown_sec"`
}

// EvaluateAutoscalerInput feeds live/observed p95 latency, concurrency, and queue lag into the closed-loop PID controller.
type EvaluateAutoscalerInput struct {
	OrgID            string  `json:"org_id"`
	EnvID            string  `json:"env_id"`
	ObservedP95MS    float64 `json:"observed_p95_ms"`
	ObservedInFlight int64   `json:"observed_in_flight"`
	ObservedQueueLag int64   `json:"observed_queue_lag"`
}

// ConfigureEnvAutoscaler pushes a PID horizontal replica autoscaling policy onto customer hosts.
func (s *Service) ConfigureEnvAutoscaler(
	ctx context.Context,
	actor *domain.User,
	in ConfigureAutoscalerInput,
) (domain.AutoscalerPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "autoscaler.configure")
	if err != nil {
		return domain.AutoscalerPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.AutoscalerPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.AutoscalerPolicyRecord{}, ErrNotFound
	}

	minRep := max(1, in.MinReplicas)
	maxRep := max(minRep, in.MaxReplicas)
	if maxRep == minRep && in.MaxReplicas == 0 {
		maxRep = max(minRep, 6)
	}
	targetP95 := in.TargetP95LatencyMS
	if targetP95 <= 0 {
		targetP95 = 100.0
	}
	targetInf := in.TargetInFlightPerReplica
	if targetInf <= 0 {
		targetInf = 16.0
	}
	targetLag := in.TargetQueueLag
	if targetLag <= 0 {
		targetLag = 25.0
	}

	pol := pidcontrol.AutoscalerPolicy{
		ScopeID:                  env.EnvID,
		Enabled:                  in.Enabled,
		MinReplicas:              minRep,
		MaxReplicas:              maxRep,
		TargetP95LatencyMS:       targetP95,
		TargetInFlightPerReplica: targetInf,
		TargetQueueLag:           targetLag,
		Kp:                       1.7,
		Ki:                       0.25,
		Kd:                       0.20,
		ScaleUpCooldownSec:       max(0, in.ScaleUpCooldownSec),
		ScaleDownCooldownSec:     max(0, in.ScaleDownCooldownSec),
		MaxStepUp:                3,
		MaxStepDown:              1,
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	curReplicas := minRep
	opKey := genID("autopol")
	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.AutoscalerPolicyRecord{}, dErr
		}
		var resp agent.ConfigureHostAutoscalerResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureHostAutoscaler", agent.ConfigureHostAutoscalerReq{
			EnvID:   env.EnvID,
			Domains: domains,
			Policy:  pol,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("autoscaler-cfg:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.AutoscalerPolicyRecord{}, cErr
		}
		if resp.CurrentReplicas > curReplicas {
			curReplicas = resp.CurrentReplicas
		}
	}

	capPct := int((float64(curReplicas)/float64(max(1, maxRep)))*100.0 + 0.5)
	rec := domain.AutoscalerPolicyRecord{
		PolicyID:                 "asc_" + env.EnvID,
		OrgID:                    org.OrgID,
		EnvID:                    env.EnvID,
		Enabled:                  in.Enabled,
		MinReplicas:              minRep,
		MaxReplicas:              maxRep,
		CurrentReplicas:          curReplicas,
		TargetP95LatencyMS:       targetP95,
		TargetInFlightPerReplica: targetInf,
		TargetQueueLag:           targetLag,
		ScaleUpCooldownSec:       pol.ScaleUpCooldownSec,
		ScaleDownCooldownSec:     pol.ScaleDownCooldownSec,
		CapacityAllocationPct:    capPct,
		LastAction:               "configured",
		UpdatedBy:                actor.Email,
		UpdatedAt:                time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableAutoscalerPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.AutoscalerPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "autoscaler_policy", rec.PolicyID, "autoscaler.configure", "allow",
		fmt.Sprintf("configured PID replica autoscaler min=%d max=%d target_p95=%.0fms", rec.MinReplicas, rec.MaxReplicas, rec.TargetP95LatencyMS))
	return rec, nil
}

// EvaluateEnvAutoscaler triggers a closed-loop PID horizontal scaling evaluation across the environment's hosts.
func (s *Service) EvaluateEnvAutoscaler(
	ctx context.Context,
	actor *domain.User,
	in EvaluateAutoscalerInput,
) (domain.AutoscalerPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "autoscaler.evaluate")
	if err != nil {
		return domain.AutoscalerPolicyRecord{}, err
	}
	rec, err := getScopedByID[domain.AutoscalerPolicyRecord](ctx, s.Core.DB, domain.TableAutoscalerPolicies, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.AutoscalerPolicyRecord{}, ErrNotFound
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, rec.EnvID, org.OrgID)
	if err != nil {
		return domain.AutoscalerPolicyRecord{}, ErrNotFound
	}

	domains := s.collectShadowEnvDomains(ctx, org.OrgID, env)
	opKey := genID("autoeval")
	var latest agent.EvaluateHostAutoscalerResp
	evaluated := false

	for _, srvID := range env.EffectiveServerIDs() {
		srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if sErr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, dErr := s.dialServerAgent(ctx, org.OrgID, srv)
		if dErr != nil {
			return domain.AutoscalerPolicyRecord{}, dErr
		}
		var resp agent.EvaluateHostAutoscalerResp
		cErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "EvaluateHostAutoscaler", agent.EvaluateHostAutoscalerReq{
			EnvID:            env.EnvID,
			Domains:          domains,
			ObservedP95MS:    in.ObservedP95MS,
			ObservedInFlight: in.ObservedInFlight,
			ObservedQueueLag: in.ObservedQueueLag,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("autoscaler-eval:%s:%s", env.EnvID, opKey),
		})
		_ = rpcCli.Close()
		if cErr != nil {
			return domain.AutoscalerPolicyRecord{}, cErr
		}
		latest = resp
		evaluated = true
	}
	if !evaluated {
		return domain.AutoscalerPolicyRecord{}, fmt.Errorf("%w: no online host available for autoscaler evaluation", ErrInvalidInput)
	}

	rec.CurrentReplicas = latest.CurrentReplicas
	rec.CompositeLoadPct = latest.Decision.CompositeLoadPct
	rec.CapacityAllocationPct = latest.Decision.CapacityAllocationPct
	rec.LastAction = latest.Decision.Action
	rec.LastDominantSignal = latest.Decision.DominantSignal
	rec.LastPIDOutput = latest.Decision.PIDOutput
	rec.LastP95LatencyMS = latest.Decision.P95LatencyMS
	rec.LastActiveInFlight = latest.Decision.ActiveInFlight
	rec.LastQueueLag = latest.Decision.QueueLag
	rec.UpdatedBy = actor.Email
	rec.UpdatedAt = time.Now().UTC()

	decs := make([]domain.AutoscaleDecisionItem, 0, len(latest.History))
	for _, h := range latest.History {
		if len(decs) >= 10 {
			break
		}
		decs = append(decs, domain.AutoscaleDecisionItem{
			Action:                h.Action,
			PreviousReplicas:      h.PreviousReplicas,
			DesiredReplicas:       h.DesiredReplicas,
			CompositeLoadPct:      h.CompositeLoadPct,
			CapacityAllocationPct: h.CapacityAllocationPct,
			PIDOutput:             h.PIDOutput,
			DominantSignal:        h.DominantSignal,
			P95LatencyMS:          h.P95LatencyMS,
			ActiveInFlight:        h.ActiveInFlight,
			QueueLag:              h.QueueLag,
			Reason:                h.Reason,
			EvaluatedAt:           h.EvaluatedAt,
		})
	}
	rec.RecentDecisions = decs

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableAutoscalerPolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "autoscaler_policy", rec.PolicyID, "autoscaler."+rec.LastAction, "allow",
		fmt.Sprintf("action=%s replicas=%d->%d load=%d%% signal=%s", latest.Decision.Action, latest.Decision.PreviousReplicas, latest.Decision.DesiredReplicas, rec.CompositeLoadPct, rec.LastDominantSignal))
	if latest.Decision.Action == "scale_out" || latest.Decision.Action == "scale_in" {
		s.DispatchAlertWebhooks(ctx, org.OrgID, "autoscaler.scaled", map[string]any{
			"policy_id":          rec.PolicyID,
			"env_id":             rec.EnvID,
			"action":             latest.Decision.Action,
			"previous_replicas":  latest.Decision.PreviousReplicas,
			"desired_replicas":   latest.Decision.DesiredReplicas,
			"composite_load_pct": rec.CompositeLoadPct,
			"dominant_signal":    rec.LastDominantSignal,
		})
	}
	return rec, nil
}

// ListOrgAutoscalerPolicies returns all PID Horizontal Replica Autopilot policies for orgID.
func (s *Service) ListOrgAutoscalerPolicies(ctx context.Context, orgID string) []domain.AutoscalerPolicyRecord {
	items := queryByOrg[domain.AutoscalerPolicyRecord](ctx, s.Core.DB, domain.TableAutoscalerPolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}
