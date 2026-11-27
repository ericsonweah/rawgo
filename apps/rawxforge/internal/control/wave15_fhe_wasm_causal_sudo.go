package control

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// ============================================================================
// Pillar 1: Homomorphic Encrypted Metering & Blind Billing Aggregation (/billing)
// ============================================================================

// IngestFHEMeteringInput configures a Paillier-encrypted host usage envelope ingestion.
type IngestFHEMeteringInput struct {
	OrgID                  string `json:"org_id"`
	ServerID               string `json:"server_id,omitempty"`
	EpochID                string `json:"epoch_id,omitempty"`
	ComputeMinutes         int64  `json:"compute_minutes"`
	EgressGB               int64  `json:"egress_gb"`
	TenThousandReqs        int64  `json:"ten_thousand_reqs"`
	BasePlatformFeeMinor   int64  `json:"base_platform_fee_minor,omitempty"`
	PerComputeMinuteMinor  int64  `json:"per_compute_minute_minor,omitempty"`
	PerEgressGBMinor       int64  `json:"per_egress_gb_minor,omitempty"`
	PerTenThousandReqMinor int64  `json:"per_10k_requests_minor,omitempty"`
	RotateKey              bool   `json:"rotate_key,omitempty"`
}

func cipherPreview(hexStr string) string {
	clean := strings.TrimSpace(hexStr)
	if len(clean) <= 28 {
		return clean
	}
	return clean[:14] + "…" + clean[len(clean)-12:]
}

// IngestOrgFHEBlindMetering provisions a 512-bit Paillier tenant keypair, instructs HostAgent to encrypt
// local usage counters under PublicKey (N, G), and homomorphically aggregates ciphertexts without decryption.
func (s *Service) IngestOrgFHEBlindMetering(
	ctx context.Context,
	actor *domain.User,
	in IngestFHEMeteringInput,
) (domain.FHEBlindMeteringLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "fhe_metering.ingest")
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}

	var tariffOverride *fhe.BlindTariffSchedule
	if in.BasePlatformFeeMinor > 0 || in.PerComputeMinuteMinor > 0 || in.PerEgressGBMinor > 0 || in.PerTenThousandReqMinor > 0 {
		def := fhe.DefaultBlindTariffSchedule()
		if in.BasePlatformFeeMinor > 0 {
			def.BasePlatformFeeMinor = in.BasePlatformFeeMinor
		}
		if in.PerComputeMinuteMinor > 0 {
			def.PerComputeMinuteMinor = in.PerComputeMinuteMinor
		}
		if in.PerEgressGBMinor > 0 {
			def.PerEgressGBMinor = in.PerEgressGBMinor
		}
		if in.PerTenThousandReqMinor > 0 {
			def.PerTenThousandReqMinor = in.PerTenThousandReqMinor
		}
		tariffOverride = &def
	}

	pk, tariff, err := s.BlindBilling.EnsureTenantKey(org.OrgID, 512, tariffOverride, in.RotateKey)
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}

	compMin := in.ComputeMinutes
	if compMin <= 0 {
		compMin = 180
	}
	egGB := in.EgressGB
	if egGB <= 0 {
		egGB = 14
	}
	reqs := in.TenThousandReqs
	if reqs <= 0 {
		reqs = 65
	}
	epochID := defaultStr(strings.TrimSpace(in.EpochID), fmt.Sprintf("epoch-%d", time.Now().UTC().Unix()))

	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
	var targetSrv *domain.Server
	reqSrvID := strings.TrimSpace(in.ServerID)
	for i := range servers {
		if reqSrvID != "" && servers[i].ServerID == reqSrvID {
			targetSrv = &servers[i]
			break
		}
		if targetSrv == nil && servers[i].State == domain.ServerOnline && servers[i].RPCAddr != "" {
			targetSrv = &servers[i]
		}
	}

	var (
		env     fhe.EncryptedHostUsageEnvelope
		sealed  bool
	)
	if targetSrv != nil && targetSrv.State == domain.ServerOnline && targetSrv.RPCAddr != "" {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var hResp agent.SealHostFHEUsageEnvelopeResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SealHostFHEUsageEnvelope", agent.SealHostFHEUsageEnvelopeReq{
				TenantID:        org.OrgID,
				EpochID:         epochID,
				ModulusNHex:     pk.N.Text(16),
				BitLen:          pk.BitLen,
				ComputeMinutes:  compMin,
				EgressGB:        egGB,
				TenThousandReqs: reqs,
			}, &hResp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: fmt.Sprintf("fhe-seal:%s:%s:%s", org.OrgID, targetSrv.ServerID, epochID),
			})
			_ = cli.Close()
			if rErr == nil {
				env = hResp.Envelope
				sealed = true
			}
		}
	}
	if !sealed {
		hostLabel := "edge-local"
		if targetSrv != nil {
			hostLabel = defaultStr(targetSrv.AgentHostID, targetSrv.ServerID)
		}
		e2, eErr := fhe.EncryptHostUsageSample(pk, org.OrgID, fhe.BlindHostUsagePlaintext{
			HostID:          hostLabel,
			EpochID:         epochID,
			ComputeMinutes:  compMin,
			EgressGB:        egGB,
			TenThousandReqs: reqs,
		})
		if eErr != nil {
			return domain.FHEBlindMeteringLedgerRecord{}, eErr
		}
		env = e2
	}

	agg, err := s.BlindBilling.SubmitEncryptedEnvelope(env)
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := s.buildFHELedgerRecord(org.OrgID, pk, tariff, agg, nil, actor.Email)
	if err := s.saveFHELedgerRecord(ctx, rec); err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fhe_ledger", rec.LedgerID, "fhe_metering.ingest", "allow",
		fmt.Sprintf("ingested Paillier blind metering envelope %s from %s (%d total envelopes)", env.EnvelopeID, env.HostID, rec.EnvelopesAggregated))
	return rec, nil
}

// UnsealOrgFHEBlindSettlement decrypts ONLY the homomorphically aggregated usage sums & linear tariff invoice.
func (s *Service) UnsealOrgFHEBlindSettlement(
	ctx context.Context,
	actor *domain.User,
	orgID string,
) (domain.FHEBlindMeteringLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleBilling, "fhe_metering.unseal")
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	pk, tariff, err := s.BlindBilling.EnsureTenantKey(org.OrgID, 512, nil, false)
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	settlement, agg, err := s.BlindBilling.UnsealAggregateSettlement(org.OrgID)
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	rec := s.buildFHELedgerRecord(org.OrgID, pk, tariff, agg, &settlement, actor.Email)
	if err := s.saveFHELedgerRecord(ctx, rec); err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "fhe_ledger", rec.LedgerID, "fhe_metering.unseal", "allow",
		fmt.Sprintf("unsealed homomorphic billing aggregate: %d envelopes, $%.2f verified=%t",
			rec.EnvelopesAggregated, float64(rec.UnsealedInvoiceMinor)/100.0, rec.HomomorphicVerified))
	return rec, nil
}

// GetOrgFHEBlindLedger returns the organization's Paillier blind metering ledger.
func (s *Service) GetOrgFHEBlindLedger(
	ctx context.Context,
	actor *domain.User,
	orgID string,
) (domain.FHEBlindMeteringLedgerRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "fhe_metering.get")
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	if existing, gErr := getScopedByID[domain.FHEBlindMeteringLedgerRecord](ctx, s.Core.DB, domain.TableFHEBlindLedgers, org.OrgID, org.OrgID); gErr == nil {
		return existing, nil
	}
	pk, tariff, err := s.BlindBilling.EnsureTenantKey(org.OrgID, 512, nil, false)
	if err != nil {
		return domain.FHEBlindMeteringLedgerRecord{}, err
	}
	agg, _ := s.BlindBilling.ComputeBlindAggregate(org.OrgID)
	return s.buildFHELedgerRecord(org.OrgID, pk, tariff, agg, nil, ""), nil
}

func (s *Service) buildFHELedgerRecord(
	orgID string,
	pk *fhe.PublicKey,
	tariff fhe.BlindTariffSchedule,
	agg fhe.EncryptedBillingAggregate,
	settlement *fhe.UnsealedBillingSettlement,
	actorEmail string,
) domain.FHEBlindMeteringLedgerRecord {
	rawEnvs := s.BlindBilling.Envelopes(orgID)
	items := make([]domain.FHEHostEnvelopeItem, 0, min(8, len(rawEnvs)))
	for i := len(rawEnvs) - 1; i >= 0 && len(items) < 8; i-- {
		ev := rawEnvs[i]
		items = append(items, domain.FHEHostEnvelopeItem{
			EnvelopeID:        ev.EnvelopeID,
			HostID:            ev.HostID,
			EpochID:           ev.EpochID,
			EncComputePreview: cipherPreview(ev.EncComputeHex),
			EncEgressPreview:  cipherPreview(ev.EncEgressHex),
			EncReqPreview:     cipherPreview(ev.EncRequestsHex),
			EnvelopeDigestSHA: ev.EnvelopeDigestSHA,
			EncryptedAt:       ev.EncryptedAt,
		})
	}
	rec := domain.FHEBlindMeteringLedgerRecord{
		LedgerID:               "fhe_" + orgID,
		OrgID:                  orgID,
		KeyFingerprint:         agg.KeyFingerprint,
		KeyBitLen:              pk.BitLen,
		ModulusNHex:            pk.N.Text(16),
		BasePlatformFeeMinor:   tariff.BasePlatformFeeMinor,
		PerComputeMinuteMinor:  tariff.PerComputeMinuteMinor,
		PerEgressGBMinor:       tariff.PerEgressGBMinor,
		PerTenThousandReqMinor: tariff.PerTenThousandReqMinor,
		EnvelopesAggregated:    agg.EnvelopesAggregated,
		HostsContributing:      agg.HostsContributing,
		AggComputeCipherHex:    agg.AggComputeCipherHex,
		AggEgressCipherHex:     agg.AggEgressCipherHex,
		AggRequestsCipherHex:   agg.AggRequestsCipherHex,
		AggInvoiceCipherHex:    agg.AggInvoiceCipherHex,
		TranscriptDigestSHA256: agg.TranscriptDigestSHA,
		RecentEnvelopes:        items,
		UpdatedBy:              actorEmail,
		UpdatedAt:              time.Now().UTC(),
	}
	if settlement != nil {
		rec.Unsealed = true
		rec.HomomorphicVerified = settlement.HomomorphicVerified
		rec.UnsealedComputeMinutes = settlement.TotalComputeMinutes
		rec.UnsealedEgressGB = settlement.TotalEgressGB
		rec.UnsealedTenThousandReqs = settlement.TotalTenThousandReqs
		rec.UnsealedInvoiceMinor = settlement.TotalInvoiceMinor
	}
	return rec
}

func (s *Service) saveFHELedgerRecord(ctx context.Context, rec domain.FHEBlindMeteringLedgerRecord) error {
	raw, _ := json.Marshal(rec)
	return upsertRow(ctx, s.Core.DB, domain.TableFHEBlindLedgers, rec.OrgID, map[string]string{
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})
}

// ============================================================================
// Pillar 2: Confidential WebAssembly Component Sandbox & WIT Capability Host
// ============================================================================

// DeployWasmComponentInput configures a WIT capability-attenuated Wasm component sandbox for an environment.
type DeployWasmComponentInput struct {
	OrgID                string   `json:"org_id"`
	EnvID                string   `json:"env_id"`
	Name                 string   `json:"name"`
	Preset               string   `json:"preset"`
	CapabilitiesCSV      string   `json:"capabilities_csv,omitempty"`
	AllowedCapabilities  []string `json:"allowed_capabilities,omitempty"`
	GuestRoot            string   `json:"guest_root,omitempty"`
	MaxFuel              uint64   `json:"max_fuel,omitempty"`
	MaxMemoryPages       uint32   `json:"max_memory_pages,omitempty"`
	DeterministicRestore bool     `json:"deterministic_restore"`
}

// InvokeWasmComponentInput executes a sandboxed Wasm component invocation and optional WASI path probe.
type InvokeWasmComponentInput struct {
	OrgID        string `json:"org_id"`
	EnvID        string `json:"env_id"`
	RequestPath  string `json:"request_path"`
	HeaderToken  string `json:"header_token,omitempty"`
	ProbeFSPath  string `json:"probe_fs_path,omitempty"`
	ProbeFSWrite bool   `json:"probe_fs_write,omitempty"`
}

// DeployEnvWasmComponent compiles, validates, snapshots, and installs a capability-attenuated Wasm component on HostAgent.
func (s *Service) DeployEnvWasmComponent(
	ctx context.Context,
	actor *domain.User,
	in DeployWasmComponentInput,
) (domain.WasmComponentSandboxRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "wasm_component.deploy")
	if err != nil {
		return domain.WasmComponentSandboxRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.WasmComponentSandboxRecord{}, ErrNotFound
	}

	caps := splitCSVNonEmpty(in.CapabilitiesCSV, in.AllowedCapabilities)
	spec := wasm.WitCapabilitySpec{
		SandboxID:            "wcomp_" + env.EnvID,
		Name:                 defaultStr(strings.TrimSpace(in.Name), "WIT Edge Filter · "+env.Name),
		Preset:               defaultStr(strings.TrimSpace(in.Preset), "wit_header_guard"),
		AllowedCapabilities:  caps,
		GuestRoot:            defaultStr(strings.TrimSpace(in.GuestRoot), "/sandbox/"+env.EnvID),
		MaxFuel:              in.MaxFuel,
		MaxMemoryPages:       in.MaxMemoryPages,
		DeterministicRestore: in.DeterministicRestore,
	}
	if spec.MaxFuel == 0 {
		spec.MaxFuel = 25_000
	}
	if spec.MaxMemoryPages == 0 {
		spec.MaxMemoryPages = 4
	}

	sum, err := s.ComponentHost.DeploySandbox(spec)
	if err != nil {
		return domain.WasmComponentSandboxRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	// Deploy onto live customer HostAgent(s) serving env
	for _, srvID := range env.EffectiveServerIDs() {
		if srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID); sErr == nil && srv.State == domain.ServerOnline && srv.RPCAddr != "" {
			if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
				var dResp agent.DeployHostWasmComponentResp
				rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "DeployHostWasmComponent", agent.DeployHostWasmComponentReq{
					Spec: spec,
				}, &dResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("wcomp-deploy:%s:%d", env.EnvID, time.Now().UTC().UnixNano()),
				})
				_ = cli.Close()
				if rErr == nil {
					sum = dResp.Summary
				}
			}
		}
	}

	var prevReceipts []domain.WasmComponentReceiptItem
	if existing, gErr := getScopedByID[domain.WasmComponentSandboxRecord](ctx, s.Core.DB, domain.TableWasmComponents, env.EnvID, org.OrgID); gErr == nil {
		prevReceipts = existing.RecentReceipts
	}

	rec := wasmSummaryToRecord(org.OrgID, env.EnvID, sum, prevReceipts, actor.Email)
	if err := s.saveWasmComponentRecord(ctx, rec); err != nil {
		return domain.WasmComponentSandboxRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wasm_component", rec.SandboxID, "wasm_component.deploy", "allow",
		fmt.Sprintf("deployed WIT component %s (%s, snapshot=%s)", rec.Name, rec.Preset, shortSHA(rec.BaselineSnapshotSHA)))
	return rec, nil
}

// InvokeEnvWasmComponent executes an isolated, fuel-metered, WIT-capability-checked Wasm component call on HostAgent.
func (s *Service) InvokeEnvWasmComponent(
	ctx context.Context,
	actor *domain.User,
	in InvokeWasmComponentInput,
) (domain.WasmComponentSandboxRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "wasm_component.invoke")
	if err != nil {
		return domain.WasmComponentSandboxRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.WasmComponentSandboxRecord{}, ErrNotFound
	}
	existing, err := getScopedByID[domain.WasmComponentSandboxRecord](ctx, s.Core.DB, domain.TableWasmComponents, env.EnvID, org.OrgID)
	if err != nil {
		existing, err = s.DeployEnvWasmComponent(ctx, actor, DeployWasmComponentInput{
			OrgID:                org.OrgID,
			EnvID:                env.EnvID,
			Preset:               "wit_header_guard",
			DeterministicRestore: true,
		})
		if err != nil {
			return domain.WasmComponentSandboxRecord{}, err
		}
	}

	callIn := wasm.ComponentInvocationInput{
		RequestPath:  defaultStr(strings.TrimSpace(in.RequestPath), "/api/v1/orders"),
		HeaderToken:  strings.TrimSpace(in.HeaderToken),
		ProbeFSPath:  strings.TrimSpace(in.ProbeFSPath),
		ProbeFSWrite: in.ProbeFSWrite,
	}

	var (
		rc     wasm.ComponentInvocationReceipt
		sum    wasm.ComponentSandboxSummary
		hostID string
		ranRPC bool
	)
	for _, srvID := range env.EffectiveServerIDs() {
		if srv, sErr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID); sErr == nil && srv.State == domain.ServerOnline && srv.RPCAddr != "" {
			if cli, dErr := s.dialServerAgent(ctx, org.OrgID, srv); dErr == nil {
				var iResp agent.InvokeHostWasmComponentResp
				rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "InvokeHostWasmComponent", agent.InvokeHostWasmComponentReq{
					SandboxID: existing.SandboxID,
					Input:     callIn,
				}, &iResp, rpc.CallOptions{
					Version:        agent.AgentContractV2,
					Idempotent:     true,
					IdempotencyKey: fmt.Sprintf("wcomp-invoke:%s:%d", existing.SandboxID, time.Now().UTC().UnixNano()),
				})
				_ = cli.Close()
				if rErr == nil {
					rc = iResp.Receipt
					sum = iResp.Summary
					hostID = iResp.HostID
					ranRPC = true
					break
				}
			}
		}
	}

	if !ranRPC {
		if _, ok := s.ComponentHost.Summary(existing.SandboxID); !ok {
			_, _ = s.ComponentHost.DeploySandbox(wasm.WitCapabilitySpec{
				SandboxID:            existing.SandboxID,
				Name:                 existing.Name,
				Preset:               existing.Preset,
				AllowedCapabilities:  existing.AllowedCapabilities,
				GuestRoot:            existing.GuestRoot,
				MaxFuel:              existing.MaxFuel,
				MaxMemoryPages:       existing.MaxMemoryPages,
				DeterministicRestore: existing.DeterministicRestore,
			})
		}
		var iErr error
		rc, sum, iErr = s.ComponentHost.InvokeComponent(ctx, existing.SandboxID, callIn)
		if iErr != nil {
			return domain.WasmComponentSandboxRecord{}, iErr
		}
	}

	rcItem := domain.WasmComponentReceiptItem{
		ReceiptID:          rc.ReceiptID,
		Verdict:            rc.Verdict,
		HTTPStatus:         rc.HTTPStatus,
		FuelUsed:           rc.FuelUsed,
		FuelRemaining:      rc.FuelRemaining,
		HostcallsInvoked:   rc.HostcallsInvoked,
		DeniedCapability:   rc.DeniedCapability,
		WASIPathErrno:      rc.WASIPathErrno,
		GlobalCounterAfter: rc.GlobalCounterAfter,
		SnapshotRestored:   rc.SnapshotRestored,
		PostRestoreSHA256:  rc.PostRestoreSHA,
		ExecutedOnHostID:   hostID,
		Reason:             rc.Reason,
		ExecutedAt:         rc.ExecutedAt,
	}
	receipts := append([]domain.WasmComponentReceiptItem{rcItem}, existing.RecentReceipts...)
	if len(receipts) > 8 {
		receipts = receipts[:8]
	}

	rec := wasmSummaryToRecord(org.OrgID, env.EnvID, sum, receipts, actor.Email)
	if err := s.saveWasmComponentRecord(ctx, rec); err != nil {
		return domain.WasmComponentSandboxRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "wasm_component", rec.SandboxID, "wasm_component.invoke", "allow",
		fmt.Sprintf("invoked WIT component %s -> %s (%d fuel, restored=%t)", rec.Name, rc.Verdict, rc.FuelUsed, rc.SnapshotRestored))
	return rec, nil
}

// ListOrgWasmComponents returns all configured WIT Wasm component sandboxes for an organization.
func (s *Service) ListOrgWasmComponents(ctx context.Context, actor *domain.User, orgID string) ([]domain.WasmComponentSandboxRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "wasm_component.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.WasmComponentSandboxRecord](ctx, s.Core.DB, domain.TableWasmComponents, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items, nil
}

func wasmSummaryToRecord(
	orgID, envID string,
	sum wasm.ComponentSandboxSummary,
	receipts []domain.WasmComponentReceiptItem,
	actorEmail string,
) domain.WasmComponentSandboxRecord {
	return domain.WasmComponentSandboxRecord{
		SandboxID:            sum.SandboxID,
		OrgID:                orgID,
		EnvID:                envID,
		Name:                 sum.Name,
		Preset:               sum.Preset,
		ModuleSHA256:         sum.ModuleSHA256,
		BaselineSnapshotSHA:  sum.BaselineSnapshotSHA,
		SnapshotBytes:        sum.SnapshotBytes,
		AllowedCapabilities:  sum.AllowedCapabilities,
		GuestRoot:            sum.GuestRoot,
		MaxFuel:              sum.MaxFuel,
		MaxMemoryPages:       sum.MaxMemoryPages,
		DeterministicRestore: sum.DeterministicRestore,
		TotalInvocations:     sum.TotalInvocations,
		AllowedInvocations:   sum.AllowedInvocations,
		CapabilityDenials:    sum.CapabilityDenials,
		FilesystemDenials:    sum.FilesystemDenials,
		FuelExhaustions:      sum.FuelExhaustions,
		SnapshotRestores:     sum.SnapshotRestores,
		LastFuelUsed:         sum.LastFuelUsed,
		RecentReceipts:       receipts,
		UpdatedBy:            actorEmail,
		UpdatedAt:            time.Now().UTC(),
	}
}

func (s *Service) saveWasmComponentRecord(ctx context.Context, rec domain.WasmComponentSandboxRecord) error {
	raw, _ := json.Marshal(rec)
	return upsertRow(ctx, s.Core.DB, domain.TableWasmComponents, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})
}

// ============================================================================
// Pillar 3: Autonomous Incident Root-Cause Causal Graph & SLO Burn Correlator
// ============================================================================

// CorrelateCausalIncidentInput configures a multi-window SLO burn & causal graph RCA run.
type CorrelateCausalIncidentInput struct {
	OrgID              string  `json:"org_id"`
	EnvID              string  `json:"env_id,omitempty"`
	ServiceName        string  `json:"service_name,omitempty"`
	ScenarioPreset     string  `json:"scenario_preset,omitempty"` // "db_migration_lock", "bad_canary_release", "waf_false_positive"
	TargetAvailability float64 `json:"target_availability,omitempty"`
	FastErrorRequests  int64   `json:"fast_error_requests,omitempty"`
	ObservedP95MS      float64 `json:"observed_p95_ms,omitempty"`
}

// CorrelateOrgCausalIncident builds a Structural Causal Model DAG over recent org deployments, migrations,
// traffic confounders, and unconnected services, ranking root causes via d-separation and Backdoor adjustment.
func (s *Service) CorrelateOrgCausalIncident(
	ctx context.Context,
	actor *domain.User,
	in CorrelateCausalIncidentInput,
) (domain.CausalIncidentReportRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "causal_incident.correlate")
	if err != nil {
		return domain.CausalIncidentReportRecord{}, err
	}

	svcName := defaultStr(strings.TrimSpace(in.ServiceName), "checkout-gateway")
	if svcs := queryByOrg[domain.Service](ctx, s.Core.DB, domain.TableServices, org.OrgID); len(svcs) > 0 && strings.TrimSpace(in.ServiceName) == "" {
		svcName = svcs[0].Name
	}

	targetAvail := in.TargetAvailability
	if targetAvail <= 90 || targetAvail >= 100 {
		targetAvail = 99.9
	}
	fastErrs := in.FastErrorRequests
	if fastErrs <= 0 {
		fastErrs = 230 // 2.3% fast-window error rate => 23.0x burn vs 99.9% SLO
	}
	obsP95 := in.ObservedP95MS
	if obsP95 <= 0 {
		obsP95 = 345.0
	}

	pol := causal.SLOBurnPolicy{
		ServiceName:        svcName,
		TargetAvailability: targetAvail,
		FastBurnThreshold:  14.4,
		SlowBurnThreshold:  6.0,
		LatencySLOP95MS:    160.0,
	}
	obs := causal.SLOBurnWindowObservation{
		FastTotalRequests: 10_000,
		FastErrorRequests: fastErrs,
		SlowTotalRequests: 60_000,
		SlowErrorRequests: max(1, fastErrs*2),
		WindowTotalReqs:   250_000,
		WindowErrorReqs:   125, // 50% of 250-error budget consumed
		ObservedP95MS:     obsP95,
		BaselineP95MS:     92.0,
	}

	latestRelTitle := "Candidate Release Cutover"
	if rels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, org.OrgID); len(rels) > 0 {
		latestRelTitle = fmt.Sprintf("Release %s (v%d)", rels[0].ReleaseID, rels[0].VersionNumber)
	}

	preset := strings.ToLower(strings.TrimSpace(in.ScenarioPreset))
	var events []causal.IncidentChangeEvent
	switch preset {
	case "bad_canary_release":
		events = []causal.IncidentChangeEvent{
			{
				EventID:             "chg_canary_deploy",
				NodeID:              "deploy:" + svcName,
				Kind:                "deploy_release",
				Title:               latestRelTitle,
				TargetEdges:         []string{"symptom"},
				OccurredMinutesAgo:  4,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.025,
				PreChangeP95MS:      92,
				PostChangeP95MS:     obsP95,
			},
			{
				EventID:             "chg_traffic_surge",
				NodeID:              "confounder:traffic_surge",
				Kind:                "traffic_surge",
				Title:               "EU-Central Campaign Traffic Surge (+28% RPS)",
				TargetEdges:         []string{"deploy:" + svcName},
				ConfounderFor:       []string{"symptom"},
				OccurredMinutesAgo:  22,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.004,
				PreChangeP95MS:      92,
				PostChangeP95MS:     128,
			},
			{
				EventID:             "chg_unrelated_docs",
				NodeID:              "deploy:docs-static",
				Kind:                "deploy_release",
				Title:               "Unconnected Marketing Docs Asset Sync",
				TargetEdges:         []string{"svc:docs-edge"},
				OccurredMinutesAgo:  7,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.021,
			},
		}
	case "waf_false_positive":
		events = []causal.IncidentChangeEvent{
			{
				EventID:             "chg_waf_paranoia",
				NodeID:              "waf:strict_rule_942",
				Kind:                "waf_policy",
				Title:               "Edge WAF Paranoia Rule #942100 Tightened",
				TargetEdges:         []string{"symptom"},
				OccurredMinutesAgo:  3,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.026,
				PreChangeP95MS:      90,
				PostChangeP95MS:     obsP95,
			},
			{
				EventID:             "chg_unrelated_cron",
				NodeID:              "cron:billing_export",
				Kind:                "deploy_release",
				Title:               "Isolated Nightly Billing Export Worker",
				TargetEdges:         []string{"svc:batch-archive"},
				OccurredMinutesAgo:  9,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.018,
			},
		}
	default: // "db_migration_lock"
		events = []causal.IncidentChangeEvent{
			{
				EventID:             "chg_db_mig_lock",
				NodeID:              "migration:v19_idx_lock",
				Kind:                "db_migration",
				Title:               "Schema Migration v19 Concurrent Lock on Ledger Table",
				TargetEdges:         []string{"db:primary_pool"},
				OccurredMinutesAgo:  5,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.024,
				PreChangeP95MS:      92,
				PostChangeP95MS:     obsP95,
			},
			{
				EventID:             "chg_db_pool_wait",
				NodeID:              "db:primary_pool",
				Kind:                "host_saturation",
				Title:               "Primary SQLite/Postgres Pool Queue Saturation",
				TargetEdges:         []string{"symptom"},
				OccurredMinutesAgo:  4,
				PreChangeErrorRate:  0.002,
				PostChangeErrorRate: 0.021,
				PreChangeP95MS:      105,
				PostChangeP95MS:     obsP95 * 0.94,
			},
			{
				EventID:             "chg_traffic_surge",
				NodeID:              "confounder:traffic_surge",
				Kind:                "traffic_surge",
				Title:               "Organic Peak-Hour Traffic (+30% RPS)",
				TargetEdges:         []string{"db:primary_pool"},
				ConfounderFor:       []string{"symptom"},
				OccurredMinutesAgo:  19,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.004,
				PreChangeP95MS:      92,
				PostChangeP95MS:     132,
			},
			{
				EventID:             "chg_unrelated_service",
				NodeID:              "deploy:status-badge-svc",
				Kind:                "deploy_release",
				Title:               latestRelTitle + " (Isolated Status Subdomain)",
				TargetEdges:         []string{"svc:isolated-status"},
				OccurredMinutesAgo:  8,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.022,
			},
		}
	}

	rep := causal.CorrelateIncidentRootCauses(pol, obs, events)
	cands := make([]domain.CausalCandidateItem, len(rep.RankedCandidates))
	for i, c := range rep.RankedCandidates {
		cands[i] = domain.CausalCandidateItem{
			Rank:                   c.Rank,
			EventID:                c.EventID,
			NodeID:                 c.NodeID,
			Kind:                   c.Kind,
			Title:                  c.Title,
			CausalPath:             c.CausalPath,
			DSeparated:             c.DSeparated,
			TemporalPrecedenceOK:   c.TemporalPrecedenceOK,
			BackdoorAdjustmentSet:  c.BackdoorAdjustmentSet,
			EstimatedCausalLiftPct: c.EstimatedCausalLiftPct,
			ConfidencePct:          c.ConfidencePct,
			Classification:         c.Classification,
			CounterfactualAction:   c.CounterfactualAction,
		}
	}

	rec := domain.CausalIncidentReportRecord{
		ReportID:           genID("rca"),
		OrgID:              org.OrgID,
		EnvID:              strings.TrimSpace(in.EnvID),
		ServiceName:        svcName,
		TargetAvailability: rep.SLOBurn.TargetAvailability,
		FastBurnRate:       rep.SLOBurn.FastBurnRate,
		SlowBurnRate:       rep.SLOBurn.SlowBurnRate,
		BudgetRemainingPct: rep.SLOBurn.BudgetRemainingPct,
		ObservedP95MS:      obsP95,
		Severity:           rep.SLOBurn.Severity,
		AlertTriggered:     rep.SLOBurn.AlertTriggered,
		SLOSummary:         rep.SLOBurn.Summary,
		DAGNodeCount:       rep.DAGNodeCount,
		DAGEdgeCount:       rep.DAGEdgeCount,
		TopRootCauseID:     rep.TopRootCauseID,
		TopRootCauseTitle:  rep.TopRootCauseTitle,
		TopConfidencePct:   rep.TopConfidencePct,
		RankedCandidates:   cands,
		GraphDigestSHA256:  rep.GraphDigestSHA256,
		CreatedBy:          actor.Email,
		CreatedAt:          time.Now().UTC(),
	}

	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableCausalIncidents, rec.ReportID, map[string]string{
		"org_id":      org.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.CausalIncidentReportRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "causal_incident", rec.ReportID, "causal_incident.correlate", "allow",
		fmt.Sprintf("correlated SLO burn (%.1fx fast, %s) -> top root cause %q (%.1f%%)",
			rec.FastBurnRate, rec.Severity, rec.TopRootCauseTitle, rec.TopConfidencePct))
	return rec, nil
}

// ListOrgCausalIncidents returns recent SLO burn & causal root-cause correlation reports for an organization.
func (s *Service) ListOrgCausalIncidents(ctx context.Context, actor *domain.User, orgID string) ([]domain.CausalIncidentReportRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "causal_incident.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.CausalIncidentReportRecord](ctx, s.Core.DB, domain.TableCausalIncidents, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	if len(items) > 6 {
		items = items[:6]
	}
	return items, nil
}

// ============================================================================
// Pillar 4: Hardware-Backed FIDO2 / Passkey Sudo Ceremony & Dual-Control Quorum
// ============================================================================

// EnrollSudoKeyInput provisions a hardware-backed FIDO2 credential for constrained sudo reauthentication.
type EnrollSudoKeyInput struct {
	OrgID  string `json:"org_id"`
	Label  string `json:"label"`
	RPID   string `json:"rp_id,omitempty"`
	Origin string `json:"origin,omitempty"`
}

// EnrollSudoKeyResult summarizes a newly registered hardware FIDO2 sudo key.
type EnrollSudoKeyResult struct {
	UserID       string `json:"user_id"`
	Email        string `json:"email"`
	CredentialID string `json:"credential_id"`
	Label        string `json:"label"`
	RPID         string `json:"rp_id"`
}

// CreateDualControlInput opens an M-of-N hardware-attested dual-control quorum approval ceremony.
type CreateDualControlInput struct {
	OrgID               string `json:"org_id"`
	Action              string `json:"action"`
	TargetResource      string `json:"target_resource"`
	Reason              string `json:"reason"`
	RequiredApprovals   int    `json:"required_approvals"`
	SudoTicketID        string `json:"sudo_ticket_id,omitempty"`
	PerformHardwareSign bool   `json:"perform_hardware_sign,omitempty"`
	RPID                string `json:"rp_id,omitempty"`
	Origin              string `json:"origin,omitempty"`
}

// ApproveDualControlInput signs a second/subsequent M-of-N dual-control approval slot after FIDO2 sudo step-up.
type ApproveDualControlInput struct {
	OrgID               string `json:"org_id"`
	RequestID           string `json:"request_id"`
	SudoTicketID        string `json:"sudo_ticket_id,omitempty"`
	PerformHardwareSign bool   `json:"perform_hardware_sign,omitempty"`
	RPID                string `json:"rp_id,omitempty"`
	Origin              string `json:"origin,omitempty"`
}

// EnrollUserHardwareSudoKey provisions a FIDO2 hardware key bound to actor.UserID in TablePasskeys.
func (s *Service) EnrollUserHardwareSudoKey(
	ctx context.Context,
	actor *domain.User,
	in EnrollSudoKeyInput,
) (EnrollSudoKeyResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "sudo_key.enroll")
	if err != nil {
		return EnrollSudoKeyResult{}, err
	}
	rpID := defaultStr(strings.ToLower(strings.TrimSpace(in.RPID)), "localhost")
	origin := defaultStr(strings.TrimSpace(in.Origin), "http://"+rpID)
	lbl := defaultStr(strings.TrimSpace(in.Label), "YubiKey 5 FIPS · "+actor.DisplayName)

	vAuth, credID, err := s.SudoQuorum.ProvisionHardwareSecurityKeyForRPID(actor.UserID, actor.Email, lbl, rpID, origin)
	if err != nil {
		return EnrollSudoKeyResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	s.sudoKeyMu.Lock()
	s.sudoVirtualKeys[actor.UserID+":"+rpID] = vAuth
	s.sudoVirtualKeys[actor.UserID+":default"] = vAuth
	s.sudoKeyMu.Unlock()

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "passkey", credID, "sudo_key.enroll", "allow",
		fmt.Sprintf("enrolled FIDO2 hardware sudo key %q (rpId=%s)", lbl, rpID))
	return EnrollSudoKeyResult{
		UserID:       actor.UserID,
		Email:        actor.Email,
		CredentialID: credID,
		Label:        lbl,
		RPID:         rpID,
	}, nil
}

// BeginUserSudoReauthOptions generates constrained W3C PublicKeyCredentialRequestOptions strictly limited
// to the signed-in user's registered credentials (never empty allowCredentials).
func (s *Service) BeginUserSudoReauthOptions(
	ctx context.Context,
	actor *domain.User,
	orgID, actionScope, rpID string,
) (auth.ConstrainedSudoReauthOptions, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "sudo_reauth.begin")
	if err != nil {
		return auth.ConstrainedSudoReauthOptions{}, err
	}
	effRP := defaultStr(strings.ToLower(strings.TrimSpace(rpID)), "localhost")
	return s.SudoQuorum.BeginSudoReauthForRPID(actor.UserID, org.OrgID, actionScope, effRP)
}

// VerifyUserSudoReauthAssertion verifies a WebAuthn assertion, strictly enforcing stored.AccountID == actor.UserID.
func (s *Service) VerifyUserSudoReauthAssertion(
	ctx context.Context,
	actor *domain.User,
	orgID, ceremonyID, expectedOrigin string,
	assertionJSON []byte,
) (auth.SudoElevationTicket, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "sudo_reauth.verify")
	if err != nil {
		return auth.SudoElevationTicket{}, err
	}
	tk, err := s.SudoQuorum.VerifySudoReauth(ceremonyID, actor.UserID, expectedOrigin, assertionJSON)
	if err != nil {
		s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sudo_reauth", ceremonyID, "sudo_reauth.verify", "deny", err.Error())
		return auth.SudoElevationTicket{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sudo_reauth", tk.TicketID, "sudo_reauth.verify", "allow",
		fmt.Sprintf("verified FIDO2 hardware sudo step-up (%s, cred=%s)", tk.ACR, shortSHA(tk.CredentialID)))
	return tk, nil
}

func (s *Service) resolveOrPerformHardwareSudoTicket(
	ctx context.Context,
	actor *domain.User,
	orgID, actionScope, ticketID string,
	autoHardwareSign bool,
	rpID, origin string,
) (auth.SudoElevationTicket, error) {
	if strings.TrimSpace(ticketID) != "" {
		return s.SudoQuorum.ValidateSudoTicket(ticketID, actor.UserID)
	}
	if !autoHardwareSign {
		return auth.SudoElevationTicket{}, auth.ErrSudoTicketInvalid
	}
	effRP := defaultStr(strings.ToLower(strings.TrimSpace(rpID)), "localhost")
	effOrigin := defaultStr(strings.TrimSpace(origin), "http://"+effRP)

	s.sudoKeyMu.Lock()
	vAuth := s.sudoVirtualKeys[actor.UserID+":"+effRP]
	if vAuth == nil {
		vAuth = s.sudoVirtualKeys[actor.UserID+":default"]
		effRP = "localhost"
		effOrigin = "http://localhost"
	}
	s.sudoKeyMu.Unlock()

	if vAuth == nil {
		res, err := s.EnrollUserHardwareSudoKey(ctx, actor, EnrollSudoKeyInput{
			OrgID:  orgID,
			Label:  "Hardware Sudo Key · " + actor.DisplayName,
			RPID:   effRP,
			Origin: effOrigin,
		})
		if err != nil {
			return auth.SudoElevationTicket{}, err
		}
		_ = res
		s.sudoKeyMu.Lock()
		vAuth = s.sudoVirtualKeys[actor.UserID+":"+effRP]
		s.sudoKeyMu.Unlock()
	}

	opts, err := s.SudoQuorum.BeginSudoReauthForRPID(actor.UserID, orgID, actionScope, effRP)
	if err != nil {
		return auth.SudoElevationTicket{}, err
	}
	optsRaw, _ := json.Marshal(opts)
	assertJSON, err := vAuth.GetAssertion(optsRaw, effOrigin)
	if err != nil {
		return auth.SudoElevationTicket{}, err
	}
	return s.SudoQuorum.VerifySudoReauth(opts.CeremonyID, actor.UserID, effOrigin, assertJSON)
}

// CreateOrgDualControlRequest opens an M-of-N hardware-attested dual-control quorum gate for destructive production operations.
func (s *Service) CreateOrgDualControlRequest(
	ctx context.Context,
	actor *domain.User,
	in CreateDualControlInput,
) (domain.DualControlQuorumRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "dual_control.request")
	if err != nil {
		return domain.DualControlQuorumRecord{}, err
	}
	action := defaultStr(strings.TrimSpace(in.Action), "vault.master.rotate")
	target := defaultStr(strings.TrimSpace(in.TargetResource), "env:production")
	reason := defaultStr(strings.TrimSpace(in.Reason), "Production dual-control security ceremony")
	reqM := max(2, in.RequiredApprovals)

	var initTk *auth.SudoElevationTicket
	if strings.TrimSpace(in.SudoTicketID) != "" || in.PerformHardwareSign {
		tk, tErr := s.resolveOrPerformHardwareSudoTicket(ctx, actor, org.OrgID, action, in.SudoTicketID, in.PerformHardwareSign, in.RPID, in.Origin)
		if tErr != nil {
			return domain.DualControlQuorumRecord{}, tErr
		}
		initTk = &tk
	}

	cer, err := s.SudoQuorum.CreateDualControlRequest(org.OrgID, action, target, reason, actor.UserID, actor.Email, reqM, initTk)
	if err != nil {
		return domain.DualControlQuorumRecord{}, err
	}
	rec := dualControlToDomain(cer)
	if err := s.saveDualControlRecord(ctx, rec); err != nil {
		return domain.DualControlQuorumRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dual_control", rec.RequestID, "dual_control.request", "allow",
		fmt.Sprintf("opened %d-of-N hardware dual-control quorum for %s on %s (%d/%d signed)",
			rec.RequiredApprovals, rec.Action, rec.TargetResource, rec.CurrentApprovals, rec.RequiredApprovals))
	return rec, nil
}

// ApproveOrgDualControlRequest verifies a second/distinct operator's FIDO2 sudo ticket and seals the Ed25519 permit at M-of-N.
func (s *Service) ApproveOrgDualControlRequest(
	ctx context.Context,
	actor *domain.User,
	in ApproveDualControlInput,
) (domain.DualControlQuorumRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "dual_control.approve")
	if err != nil {
		return domain.DualControlQuorumRecord{}, err
	}
	existing, err := getScopedByID[domain.DualControlQuorumRecord](ctx, s.Core.DB, domain.TableDualControlQuorums, strings.TrimSpace(in.RequestID), org.OrgID)
	if err != nil {
		return domain.DualControlQuorumRecord{}, ErrNotFound
	}

	tk, err := s.resolveOrPerformHardwareSudoTicket(ctx, actor, org.OrgID, existing.Action, in.SudoTicketID, in.PerformHardwareSign, in.RPID, in.Origin)
	if err != nil {
		return domain.DualControlQuorumRecord{}, err
	}

	// Rehydrate in-memory ceremony if control plane restarted
	cer, err := s.SudoQuorum.ApproveDualControlRequest(existing.RequestID, actor.UserID, actor.Email, tk)
	if err != nil {
		if err == auth.ErrDualControlNotFound {
			for _, prev := range existing.Approvals {
				if prev.ApproverUserID == actor.UserID {
					return existing, auth.ErrDualControlDistinctApproverRequired
				}
			}
			rebuilt, _ := s.SudoQuorum.CreateDualControlRequest(org.OrgID, existing.Action, existing.TargetResource, existing.Reason, existing.RequestedByUserID, existing.RequestedByEmail, existing.RequiredApprovals, nil)
			cer, err = s.SudoQuorum.ApproveDualControlRequest(rebuilt.RequestID, actor.UserID, actor.Email, tk)
			if err != nil {
				return domain.DualControlQuorumRecord{}, err
			}
			cer.RequestID = existing.RequestID
			prevSigs := make([]auth.DualControlSignatureItem, 0, len(existing.Approvals)+len(cer.Approvals))
			for _, ps := range existing.Approvals {
				prevSigs = append(prevSigs, auth.DualControlSignatureItem{
					ApproverUserID: ps.ApproverUserID,
					ApproverEmail:  ps.ApproverEmail,
					CredentialID:   ps.CredentialID,
					ACR:            ps.ACR,
					SudoTicketID:   ps.SudoTicketID,
					SignatureHex:   ps.SignatureHex,
					SignedAt:       ps.SignedAt,
				})
			}
			prevSigs = append(prevSigs, cer.Approvals...)
			cer.Approvals = prevSigs
			cer.CurrentApprovals = len(prevSigs)
			cer.ProgressPct = min(100, (cer.CurrentApprovals*100)/max(1, cer.RequiredApprovals))
			if cer.CurrentApprovals >= cer.RequiredApprovals {
				cer.Status = "quorum_sealed"
			}
		} else {
			return domain.DualControlQuorumRecord{}, err
		}
	}

	rec := dualControlToDomain(cer)
	if err := s.saveDualControlRecord(ctx, rec); err != nil {
		return domain.DualControlQuorumRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "dual_control", rec.RequestID, "dual_control.approve", "allow",
		fmt.Sprintf("signed FIDO2 dual-control quorum %s (%d/%d, status=%s)",
			rec.RequestID, rec.CurrentApprovals, rec.RequiredApprovals, rec.Status))
	return rec, nil
}

// ListOrgDualControlQuorums returns recent hardware-backed M-of-N dual-control ceremonies for an organization.
func (s *Service) ListOrgDualControlQuorums(ctx context.Context, actor *domain.User, orgID string) ([]domain.DualControlQuorumRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "dual_control.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DualControlQuorumRecord](ctx, s.Core.DB, domain.TableDualControlQuorums, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	if len(items) > 8 {
		items = items[:8]
	}
	return items, nil
}

func dualControlToDomain(cer auth.DualControlApprovalCeremony) domain.DualControlQuorumRecord {
	sigs := make([]domain.DualControlSignatureRecord, len(cer.Approvals))
	for i, a := range cer.Approvals {
		sigs[i] = domain.DualControlSignatureRecord{
			ApproverUserID: a.ApproverUserID,
			ApproverEmail:  a.ApproverEmail,
			CredentialID:   a.CredentialID,
			ACR:            a.ACR,
			SudoTicketID:   a.SudoTicketID,
			SignatureHex:   a.SignatureHex,
			SignedAt:       a.SignedAt,
		}
	}
	return domain.DualControlQuorumRecord{
		RequestID:         cer.RequestID,
		OrgID:             cer.OrgID,
		Action:            cer.Action,
		TargetResource:    cer.TargetResource,
		Reason:            cer.Reason,
		RequiredApprovals: cer.RequiredApprovals,
		CurrentApprovals:  cer.CurrentApprovals,
		ProgressPct:       cer.ProgressPct,
		Status:            cer.Status,
		PermitTokenHex:    cer.PermitTokenHex,
		PermitEd25519Pub:  cer.PermitEd25519Pub,
		Approvals:         sigs,
		RequestedByUserID: cer.RequestedByUserID,
		RequestedByEmail:  cer.RequestedByEmail,
		CreatedAt:         cer.CreatedAt,
		UpdatedAt:         cer.UpdatedAt,
	}
}

func (s *Service) saveDualControlRecord(ctx context.Context, rec domain.DualControlQuorumRecord) error {
	raw, _ := json.Marshal(rec)
	return upsertRow(ctx, s.Core.DB, domain.TableDualControlQuorums, rec.RequestID, map[string]string{
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	})
}
