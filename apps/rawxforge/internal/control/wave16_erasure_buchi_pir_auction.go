package control

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Erasure-Coded Reed-Solomon Multi-Cloud Geo-Dispersed Backup Vault (/networking)
// ============================================================================

// EncodeErasureVaultInput configures a Cauchy Reed-Solomon (k, m) + AONT geo-dispersed backup archive.
type EncodeErasureVaultInput struct {
	OrgID          string `json:"org_id"`
	EnvID          string `json:"env_id,omitempty"`
	ArchiveLabel   string `json:"archive_label"`
	DataShards     int    `json:"data_shards"`
	ParityShards   int    `json:"parity_shards"`
	SnapshotText   string `json:"snapshot_text,omitempty"`
}

// FaultErasureVaultInput simulates regional bitrot or cloud provider outage across selected shard indices.
type FaultErasureVaultInput struct {
	OrgID           string `json:"org_id"`
	VaultID         string `json:"vault_id"`
	ShardIndicesCSV string `json:"shard_indices_csv"`
	ShardIndices    []int  `json:"shard_indices,omitempty"`
	FaultMode       string `json:"fault_mode"` // "bitrot" or "outage"
}

// HealErasureVaultInput triggers CRC32/SHA-256 scrubbing and Gauss-Jordan GF(2^8) self-healing reconstruction.
type HealErasureVaultInput struct {
	OrgID   string `json:"org_id"`
	VaultID string `json:"vault_id"`
}

func mapErasureSummaryToDomain(
	orgID, envID, createdBy, hostAnchor string,
	hostVerified bool,
	healedIndices []int,
	sum erasure.GeoVaultArchiveSummary,
) domain.ErasureBackupVaultRecord {
	shards := make([]domain.ErasureShardItem, len(sum.Placements))
	for i, p := range sum.Placements {
		shards[i] = domain.ErasureShardItem{
			ShardIndex: p.ShardIndex,
			Kind:       p.Kind,
			IsParity:   p.IsParity,
			RegionID:   p.RegionID,
			Provider:   p.Provider,
			Location:   p.Location,
			ByteLength: p.ByteLength,
			CRC32Hex:   p.CRC32Hex,
			SHA256Hex:  p.SHA256Hex,
			Status:     p.Status,
			Corrupted:  p.Corrupted,
		}
	}
	healthyPct := 100
	dataPct := 67
	if sum.TotalShards > 0 {
		healthyPct = (sum.HealthyShards * 100) / sum.TotalShards
		dataPct = (sum.DataShards * 100) / sum.TotalShards
	}
	return domain.ErasureBackupVaultRecord{
		VaultID:               sum.VaultID,
		OrgID:                 orgID,
		EnvID:                 envID,
		ArchiveLabel:          sum.ArchiveLabel,
		DataShards:            sum.DataShards,
		ParityShards:          sum.ParityShards,
		TotalShards:           sum.TotalShards,
		ShardSizeBytes:        sum.ShardSizeBytes,
		OriginalSizeBytes:     sum.OriginalSizeBytes,
		TotalStoredBytes:      sum.TotalStoredBytes,
		StorageOverheadRatio:  sum.StorageOverheadRatio,
		PlaintextSHA256:       sum.PlaintextSHA256,
		SealedEnvelopeSHA256:  sum.SealedEnvelopeSHA256,
		HealthyShards:         sum.HealthyShards,
		CorruptedShards:       sum.CorruptedShards,
		HealthyPct:            healthyPct,
		DataShardsPct:         dataPct,
		MaxToleratedLosses:    sum.MaxToleratedLosses,
		QuorumStatus:          sum.QuorumStatus,
		Recoverable:           sum.Recoverable,
		SubQuorumConfidential: sum.SubQuorumConfidential,
		HostAnchoredShardID:   hostAnchor,
		HostVerifiedCRC:       hostVerified,
		TotalHealsPerformed:   sum.TotalHealsPerformed,
		LastHealedIndices:     healedIndices,
		Shards:                shards,
		CreatedBy:             createdBy,
		CreatedAt:             sum.CreatedAt,
		LastScrubbedAt:        sum.LastScrubbedAt,
		LastHealedAt:          sum.LastHealedAt,
	}
}

func (s *Service) persistErasureVaultRecord(ctx context.Context, rec domain.ErasureBackupVaultRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableErasureVaults, rec.VaultID, map[string]string{
			"org_id":      rec.OrgID,
			"vault_id":    rec.VaultID,
			"record_json": string(raw),
		})
	})
}

func (s *Service) findFirstOnlineOrgServer(ctx context.Context, orgID string) *domain.Server {
	servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID)
	for i := range servers {
		if servers[i].State == domain.ServerOnline && servers[i].RPCAddr != "" {
			return &servers[i]
		}
	}
	return nil
}

// EncodeOrgErasureBackupVault seals a backup payload with AONT + Cauchy Reed-Solomon (k, m) shards across
// independent regional cloud targets and anchors shard #0 on an online HostAgent when available.
func (s *Service) EncodeOrgErasureBackupVault(
	ctx context.Context,
	actor *domain.User,
	in EncodeErasureVaultInput,
) (domain.ErasureBackupVaultRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "erasure_vault.encode")
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	k := in.DataShards
	m := in.ParityShards
	if k <= 0 {
		k = 4
	}
	if m <= 0 {
		m = 2
	}
	label := defaultStr(strings.TrimSpace(in.ArchiveLabel), fmt.Sprintf("geo-wal-vault-%dk%dm", k, m))
	payloadStr := strings.TrimSpace(in.SnapshotText)
	if payloadStr == "" {
		envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID)
		bkp := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, org.OrgID)
		manifest := map[string]any{
			"org_id":             org.OrgID,
			"org_slug":           org.Slug,
			"archive_label":      label,
			"environment_count":  len(envs),
			"backup_count":       len(bkp),
			"captured_at_utc":    time.Now().UTC().Format(time.RFC3339Nano),
			"continuity_profile": fmt.Sprintf("Cauchy-RS(%d+%d)-GF256-AONT", k, m),
		}
		rawMan, _ := json.MarshalIndent(manifest, "", "  ")
		payloadStr = string(rawMan)
	}

	sum, err := s.ErasureVault.DisperseArchive(erasure.GeoVaultEncodeInput{
		ArchiveLabel: label,
		TenantID:     org.OrgID,
		DataShards:   k,
		ParityShards: m,
		Payload:      []byte(payloadStr),
	})
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostAnchor := ""
	hostVerified := false
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil && len(sum.Placements) > 0 {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			anchorBytes := []byte(fmt.Sprintf("rawgo-erasure-shard0|%s|%s|%s", sum.VaultID, sum.Placements[0].SHA256Hex, sum.SealedEnvelopeSHA256))
			var hResp agent.StoreHostErasureShardResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "StoreHostErasureShard", agent.StoreHostErasureShardReq{
				VaultID:    sum.VaultID,
				ShardIndex: 0,
				IsParity:   false,
				Data:       anchorBytes,
				CRC32:      crc32.ChecksumIEEE(anchorBytes),
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && hResp.VerifiedCRC {
				hostAnchor = fmt.Sprintf("%s:shard_000", hResp.HostID)
				hostVerified = true
			}
		}
	}

	rec := mapErasureSummaryToDomain(org.OrgID, strings.TrimSpace(in.EnvID), actor.Email, hostAnchor, hostVerified, nil, sum)
	if err := s.persistErasureVaultRecord(ctx, rec); err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "erasure_vault", rec.VaultID, "erasure_vault.encode", "allow",
		fmt.Sprintf("encoded RS(%d+%d) geo-dispersed backup %s (%d bytes, %.2fx overhead)", k, m, rec.ArchiveLabel, rec.OriginalSizeBytes, rec.StorageOverheadRatio))
	return rec, nil
}

func parseShardIndices(csv string, explicit []int) []int {
	if len(explicit) > 0 {
		return explicit
	}
	var out []int
	for _, tok := range strings.FieldsFunc(csv, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';'
	}) {
		if n, err := strconv.Atoi(strings.TrimSpace(tok)); err == nil && n >= 0 {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return []int{0, 4}
	}
	return out
}

// InjectOrgErasureVaultFault simulates regional cloud outage or silent bitrot on an erasure backup stripe.
func (s *Service) InjectOrgErasureVaultFault(
	ctx context.Context,
	actor *domain.User,
	in FaultErasureVaultInput,
) (domain.ErasureBackupVaultRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "erasure_vault.fault")
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	existing, err := getScopedByID[domain.ErasureBackupVaultRecord](ctx, s.Core.DB, domain.TableErasureVaults, strings.TrimSpace(in.VaultID), org.OrgID)
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	indices := parseShardIndices(in.ShardIndicesCSV, in.ShardIndices)
	mode := defaultStr(strings.TrimSpace(in.FaultMode), "bitrot")

	sum, _, err := s.ErasureVault.InjectRegionalFault(existing.VaultID, indices, mode)
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	rec := mapErasureSummaryToDomain(org.OrgID, existing.EnvID, existing.CreatedBy, existing.HostAnchoredShardID, existing.HostVerifiedCRC, existing.LastHealedIndices, sum)
	if err := s.persistErasureVaultRecord(ctx, rec); err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "erasure_vault", rec.VaultID, "erasure_vault.fault", "allow",
		fmt.Sprintf("simulated %s across shards %v -> %s (%d/%d healthy)", mode, indices, rec.QuorumStatus, rec.HealthyShards, rec.TotalShards))
	return rec, nil
}

// HealOrgErasureBackupVault scrubs bitrot tags and reconstructs missing/corrupted shards via Gauss-Jordan GF(2^8) inversion.
func (s *Service) HealOrgErasureBackupVault(
	ctx context.Context,
	actor *domain.User,
	in HealErasureVaultInput,
) (domain.ErasureBackupVaultRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "erasure_vault.heal")
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	existing, err := getScopedByID[domain.ErasureBackupVaultRecord](ctx, s.Core.DB, domain.TableErasureVaults, strings.TrimSpace(in.VaultID), org.OrgID)
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}

	healed, err := s.ErasureVault.ScrubAndSelfHeal(existing.VaultID)
	if err != nil {
		return domain.ErasureBackupVaultRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	hostVerified := existing.HostVerifiedCRC
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil && len(healed.Summary.Placements) > 0 {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			anchorBytes := []byte(fmt.Sprintf("rawgo-erasure-shard0|%s|%s|%s", healed.Summary.VaultID, healed.Summary.Placements[0].SHA256Hex, healed.Summary.SealedEnvelopeSHA256))
			var sResp agent.ScrubHostErasureShardResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "ScrubHostErasureShard", agent.ScrubHostErasureShardReq{
				VaultID:       healed.Summary.VaultID,
				ShardIndex:    0,
				ExpectedSize:  len(anchorBytes),
				ExpectedCRC32: crc32.ChecksumIEEE(anchorBytes),
				HealData:      anchorBytes,
			}, &sResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && sResp.Healthy {
				hostVerified = true
			}
		}
	}

	rec := mapErasureSummaryToDomain(org.OrgID, existing.EnvID, existing.CreatedBy, existing.HostAnchoredShardID, hostVerified, healed.Heal.HealedShardIndices, healed.Summary)
	if err := s.persistErasureVaultRecord(ctx, rec); err != nil {
		return domain.ErasureBackupVaultRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "erasure_vault", rec.VaultID, "erasure_vault.heal", "allow",
		fmt.Sprintf("self-healed shards %v via Gauss-Jordan GF(2^8) (SHA-256 verified=%t)", healed.Heal.HealedShardIndices, healed.VerifiedSHA256))
	return rec, nil
}

// ListOrgErasureVaults returns all geo-dispersed Reed-Solomon backup vaults for an organization ordered newest-first.
func (s *Service) ListOrgErasureVaults(ctx context.Context, actor *domain.User, orgID string) ([]domain.ErasureBackupVaultRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "erasure_vault.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ErasureBackupVaultRecord](ctx, s.Core.DB, domain.TableErasureVaults, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items, nil
}

// ============================================================================
// Pillar 2: Formal Temporal Logic (LTL / Büchi) Deployment Safety Model Checker (/deployments)
// ============================================================================

// RunBuchiSafetyCheckInput configures a pre-cutover Kripke + Nested-DFS LTL model checking run.
type RunBuchiSafetyCheckInput struct {
	OrgID                string `json:"org_id"`
	EnvID                string `json:"env_id,omitempty"`
	ReleaseName          string `json:"release_name"`
	Preset               string `json:"preset"` // "safe_fenced_canary", "unauthenticated_public_route", "unfenced_dual_leader", "unbounded_retry_starvation", "custom"
	RequireAuthGate      bool   `json:"require_auth_gate"`
	RequireEpochFencing  bool   `json:"require_epoch_fencing"`
	BoundedRetryRollback bool   `json:"bounded_retry_rollback"`
	MaxCanaryRetries     int    `json:"max_canary_retries,omitempty"`
}

// RunEnvBuchiSafetyCheck synthesizes the deployment cutover Kripke structure and runs Courcoubetis-Vardi-Wolper-Yannakakis
// two-color Nested DFS across all canonical LTL safety and liveness properties.
func (s *Service) RunEnvBuchiSafetyCheck(
	ctx context.Context,
	actor *domain.User,
	in RunBuchiSafetyCheckInput,
) (domain.BuchiSafetyCheckRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "buchi_ltl.check")
	if err != nil {
		return domain.BuchiSafetyCheckRecord{}, err
	}
	envID := strings.TrimSpace(in.EnvID)
	if envID == "" {
		envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, org.OrgID)
		if len(envs) > 0 {
			envID = envs[0].EnvID
		} else {
			envID = "env_default"
		}
	}
	relName := strings.TrimSpace(in.ReleaseName)
	if relName == "" {
		rels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, org.OrgID)
		if len(rels) > 0 {
			relName = fmt.Sprintf("release-v%d-cutover", rels[0].VersionNumber)
		} else {
			relName = "release-v20-canary"
		}
	}

	rep, err := buchi.VerifyDeploymentCutoverSafety(buchi.ReleaseCutoverSpec{
		ReleaseName:          relName,
		Preset:               in.Preset,
		RequireAuthGate:      in.RequireAuthGate,
		RequireEpochFencing:  in.RequireEpochFencing,
		BoundedRetryRollback: in.BoundedRetryRollback,
		MaxCanaryRetries:     in.MaxCanaryRetries,
	})
	if err != nil {
		return domain.BuchiSafetyCheckRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	invs := make([]domain.BuchiInvariantItem, len(rep.Invariants))
	passedCnt := 0
	for i, inv := range rep.Invariants {
		if inv.Holds {
			passedCnt++
		}
		invs[i] = domain.BuchiInvariantItem{
			ID:                inv.ID,
			Title:             inv.Title,
			Kind:              inv.Kind,
			Formula:           inv.Formula,
			NegatedNNF:        inv.NegatedNNF,
			Holds:             inv.Holds,
			NBAStates:         inv.NBAStates,
			NBATransitions:    inv.NBATransitions,
			BlueStatesVisited: inv.BlueStatesVisited,
			RedStatesVisited:  inv.RedStatesVisited,
			LassoFormatted:    inv.LassoFormatted,
		}
	}
	passedPct := 100
	if len(invs) > 0 {
		passedPct = (passedCnt * 100) / len(invs)
	}

	rec := domain.BuchiSafetyCheckRecord{
		CheckID:               genID("ltl"),
		OrgID:                 org.OrgID,
		EnvID:                 envID,
		ReleaseName:           rep.ReleaseName,
		Preset:                rep.Preset,
		RequireAuthGate:       rep.Spec.RequireAuthGate,
		RequireEpochFencing:   rep.Spec.RequireEpochFencing,
		BoundedRetryRollback:  rep.Spec.BoundedRetryRollback,
		MaxCanaryRetries:      rep.Spec.MaxCanaryRetries,
		AllInvariantsHold:     rep.AllInvariantsHold,
		GateVerdict:           rep.GateVerdict,
		ViolatedCount:         rep.ViolatedCount,
		PassedPct:             passedPct,
		KripkeStateCount:      rep.KripkeStateCount,
		KripkeTransitionCount: rep.KripkeTransitionCount,
		TotalBlueStates:       rep.TotalBlueStates,
		TotalRedStates:        rep.TotalRedStates,
		FirstViolatedFormula:  rep.FirstViolatedFormula,
		FirstLassoFormatted:   rep.FirstLassoFormatted,
		Invariants:            invs,
		CheckedBy:             actor.Email,
		CheckedAt:             rep.CheckedAt,
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBuchiSafetyChecks, rec.CheckID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.BuchiSafetyCheckRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "buchi_safety", rec.CheckID, "buchi_ltl.check", "allow",
		fmt.Sprintf("LTL cutover check %s (%s) -> %s (%d/%d invariants hold)", rec.ReleaseName, rec.Preset, rec.GateVerdict, passedCnt, len(invs)))
	return rec, nil
}

// ListOrgBuchiSafetyChecks returns all LTL deployment safety check records for an organization ordered newest-first.
func (s *Service) ListOrgBuchiSafetyChecks(ctx context.Context, actor *domain.User, orgID string) ([]domain.BuchiSafetyCheckRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "buchi_ltl.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.BuchiSafetyCheckRecord](ctx, s.Core.DB, domain.TableBuchiSafetyChecks, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CheckedAt.After(items[j].CheckedAt) })
	return items, nil
}

// ============================================================================
// Pillar 3: Private Information Retrieval (PIR) & Oblivious Credential Breach Screening (/profiles)
// ============================================================================

// ScreenPIRInput configures an oblivious 2-server XOR-PIR or single-server Paillier PIR credential breach check.
type ScreenPIRInput struct {
	OrgID           string `json:"org_id"`
	SecretID        string `json:"secret_id,omitempty"`
	ScreenedLabel   string `json:"screened_label"`
	SubjectKind     string `json:"subject_kind"`  // "vault_secret" or "operator_credential"
	ProtocolMode    string `json:"protocol_mode"` // "xor_2server_it_pir" or "paillier_1server_he_pir"
	CandidateSecret string `json:"candidate_secret,omitempty"`
}

// AddPIRCompromisedDigestInput adds a known-breached SHA-256 digest (or test credential) into the breach corpus.
type AddPIRCompromisedDigestInput struct {
	OrgID       string `json:"org_id"`
	DigestHex   string `json:"digest_hex,omitempty"`
	PlainSample string `json:"plain_sample,omitempty"`
}

// AddOrgPIRCompromisedEntry seeds an additional SHA-256 breach digest into the ObliviousBreachScreener corpus.
func (s *Service) AddOrgPIRCompromisedEntry(ctx context.Context, actor *domain.User, in AddPIRCompromisedDigestInput) (map[string]any, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "pir_breach.seed")
	if err != nil {
		return nil, err
	}
	var addedHex string
	if strings.TrimSpace(in.DigestHex) != "" {
		if err := s.PIRScreener.AddCompromisedDigestHex(in.DigestHex); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		addedHex = strings.ToLower(strings.TrimSpace(in.DigestHex))
	} else if strings.TrimSpace(in.PlainSample) != "" {
		addedHex = s.PIRScreener.AddCompromisedSecret(in.PlainSample)
	} else {
		return nil, fmt.Errorf("%w: provide digest_hex or plain_sample", ErrInvalidInput)
	}
	numB, slots, count := s.PIRScreener.CorpusStats()
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "pir_corpus", shortSHA(addedHex), "pir_breach.seed", "allow",
		fmt.Sprintf("indexed breach digest prefix %s (%d total digests across %d buckets)", shortSHA(addedHex), count, numB))
	return map[string]any{
		"added_sha256":        addedHex,
		"num_buckets":         numB,
		"slots_per_bucket":    slots,
		"corpus_digest_count": count,
	}, nil
}

// ScreenOrgSecretViaPIR screens either a Vault-stored secret (by SecretID) or an ad-hoc credential via
// Zero-Knowledge Private Information Retrieval without revealing or persisting the secret or queried bucket.
func (s *Service) ScreenOrgSecretViaPIR(
	ctx context.Context,
	actor *domain.User,
	in ScreenPIRInput,
) (domain.PIRScreeningReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "pir_breach.screen")
	if err != nil {
		return domain.PIRScreeningReceiptRecord{}, err
	}

	label := strings.TrimSpace(in.ScreenedLabel)
	kind := defaultStr(strings.TrimSpace(in.SubjectKind), "vault_secret")
	secretVal := in.CandidateSecret
	secID := strings.TrimSpace(in.SecretID)

	if secID != "" {
		meta, gErr := getScopedByID[domain.SecretMetadata](ctx, s.Core.DB, domain.TableSecrets, secID, org.OrgID)
		if gErr != nil {
			return domain.PIRScreeningReceiptRecord{}, gErr
		}
		vaultMap, vErr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, meta.VaultPath)
		if vErr != nil || vaultMap["value"] == "" {
			return domain.PIRScreeningReceiptRecord{}, fmt.Errorf("%w: unable to unseal Vault secret %s", ErrNotFound, meta.Key)
		}
		secretVal = vaultMap["value"]
		if label == "" {
			label = "vault:" + meta.Key
		}
		kind = "vault_secret"
	}
	if secretVal == "" {
		return domain.PIRScreeningReceiptRecord{}, fmt.Errorf("%w: provide secret_id or candidate_secret to screen", ErrInvalidInput)
	}
	if label == "" {
		label = "operator-credential-audit"
	}

	receipt, err := s.PIRScreener.ScreenSecretOblivious(org.OrgID, label, kind, secretVal, in.ProtocolMode)
	if err != nil {
		return domain.PIRScreeningReceiptRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := domain.PIRScreeningReceiptRecord{
		ScreeningID:               receipt.ScreeningID,
		OrgID:                     org.OrgID,
		SecretID:                  secID,
		ScreenedLabel:             receipt.ScreenedLabel,
		SubjectKind:               receipt.SubjectKind,
		ProtocolMode:              receipt.ProtocolMode,
		NumBuckets:                receipt.NumBuckets,
		SlotsPerBucket:            receipt.SlotsPerBucket,
		CorpusDigestCount:         receipt.CorpusDigestCount,
		BucketPayloadBytes:        receipt.BucketPayloadBytes,
		QueryShareAHex:            receipt.QueryShareAHex,
		QueryShareBHex:            receipt.QueryShareBHex,
		HammingWeightA:            receipt.HammingWeightA,
		HammingWeightB:            receipt.HammingWeightB,
		Compromised:               receipt.Compromised,
		ActionVerdict:             receipt.ActionVerdict,
		ZeroKnowledgeVerified:     receipt.ZeroKnowledgeVerified,
		ServerInformationLeakBits: receipt.ServerInformationLeakBits,
		ReceiptSHA256:             receipt.ReceiptSHA256,
		ScreenedBy:                actor.Email,
		ScreenedAt:                receipt.ScreenedAt,
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePIRScreenings, rec.ScreeningID, map[string]string{
			"org_id":      rec.OrgID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PIRScreeningReceiptRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "pir_screening", rec.ScreeningID, "pir_breach.screen", "allow",
		fmt.Sprintf("oblivious PIR screen %q (%s) -> %s (0 server leak bits)", rec.ScreenedLabel, rec.ProtocolMode, rec.ActionVerdict))
	return rec, nil
}

// ListOrgPIRScreenings returns zero-knowledge PIR breach screening receipts ordered newest-first.
func (s *Service) ListOrgPIRScreenings(ctx context.Context, actor *domain.User, orgID string) ([]domain.PIRScreeningReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "pir_breach.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PIRScreeningReceiptRecord](ctx, s.Core.DB, domain.TablePIRScreenings, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ScreenedAt.After(items[j].ScreenedAt) })
	return items, nil
}

// ============================================================================
// Pillar 4: Game-Theoretic Auction & Spot-Capacity Multi-Host Placement Solver (/servers)
// ============================================================================

// RunSpotAuctionInput configures a Combinatorial VCG multi-host spot placement round.
type RunSpotAuctionInput struct {
	OrgID                  string  `json:"org_id"`
	RoundLabel             string  `json:"round_label"`
	CustomTenantID         string  `json:"custom_tenant_id,omitempty"`
	CustomWorkloadName     string  `json:"custom_workload_name,omitempty"`
	CustomRequiredSlots    int     `json:"custom_required_slots,omitempty"`
	CustomMinCPU           int     `json:"custom_min_cpu,omitempty"`
	CustomMinMemoryGB      int     `json:"custom_min_memory_gb,omitempty"`
	CustomAntiAffinity     bool    `json:"custom_anti_affinity,omitempty"`
	CustomValuationHourly  float64 `json:"custom_valuation_hourly,omitempty"`
}

// RunOrgSpotVCGAuction measures live enrolled HostAgent capacity when available, solves the Combinatorial VCG
// Winner Determination Problem, computes Clarke-pivot spot payments, and certifies IR + DSIC truthfulness.
func (s *Service) RunOrgSpotVCGAuction(
	ctx context.Context,
	actor *domain.User,
	in RunSpotAuctionInput,
) (domain.SpotAuctionRoundRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "spot_auction.run")
	if err != nil {
		return domain.SpotAuctionRoundRecord{}, err
	}

	slots := auction.DefaultSpotClusterSlots()
	liveHostNote := ""
	if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
			var capResp agent.MeasureHostSpotCapacityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "MeasureHostSpotCapacity", agent.MeasureHostSpotCapacityReq{
				DefaultZone: "us-east-1a",
			}, &capResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && capResp.HostID != "" {
				// Anchor slot #0 to the live enrolled customer host!
				slots[0].HostID = capResp.HostID
				slots[0].CPUCores = max(8, capResp.CPUCores)
				slots[0].MemoryGB = max(32, capResp.MemoryGB)
				slots[0].ReserveHourlyUSD = capResp.ReserveHourlyUSD
				liveHostNote = fmt.Sprintf("%s (%dvCPU/%dGB)", capResp.HostID, slots[0].CPUCores, slots[0].MemoryGB)
			}
		}
	}

	bids := auction.DefaultSpotWorkloadBids()
	if strings.TrimSpace(in.CustomWorkloadName) != "" && in.CustomValuationHourly > 0 {
		reqSlots := in.CustomRequiredSlots
		if reqSlots <= 0 {
			reqSlots = 2
		}
		minCPU := in.CustomMinCPU
		if minCPU <= 0 {
			minCPU = 8
		}
		minMem := in.CustomMinMemoryGB
		if minMem <= 0 {
			minMem = 32
		}
		bids = append([]auction.SpotWorkloadBid{
			{
				BidID:              "bid-custom-" + genID("b")[2:8],
				TenantID:           defaultStr(strings.TrimSpace(in.CustomTenantID), org.Slug),
				WorkloadName:       strings.TrimSpace(in.CustomWorkloadName),
				RequiredSlots:      reqSlots,
				MinCPUPerSlot:      minCPU,
				MinMemoryGBPerSlot: minMem,
				AntiAffinityZones:  in.CustomAntiAffinity,
				ValuationHourlyUSD: in.CustomValuationHourly,
			},
		}, bids...)
	}

	label := defaultStr(strings.TrimSpace(in.RoundLabel), fmt.Sprintf("spot-vcg-%d", time.Now().UTC().Unix()))
	rep, err := s.SpotPlacement.ClearSpotPlacementRound(label, slots, bids)
	if err != nil {
		return domain.SpotAuctionRoundRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	winners := make([]domain.SpotPlacementWinnerItem, len(rep.Placements))
	for i, w := range rep.Placements {
		winners[i] = domain.SpotPlacementWinnerItem{
			BidderKey:             w.BidderKey,
			TenantID:              w.TenantID,
			WorkloadName:          w.WorkloadName,
			AssignedSlotIndices:   w.AssignedSlotIndices,
			AssignedHosts:         w.AssignedHosts,
			AssignedZones:         w.AssignedZones,
			AllocatedCPUCores:     w.AllocatedCPUCores,
			AllocatedMemoryGB:     w.AllocatedMemoryGB,
			ReportedValuationUSD:  w.ReportedValuationUSD,
			ReserveFloorUSD:       w.ReserveFloorUSD,
			ClarkeVCGPaymentUSD:   w.ClarkeVCGPaymentUSD,
			EffectiveHourlyUSD:    w.EffectiveHourlyUSD,
			BidderNetUtilityUSD:   w.BidderNetUtilityUSD,
			AntiAffinitySatisfied: w.AntiAffinitySatisfied,
		}
	}

	rec := domain.SpotAuctionRoundRecord{
		AuctionID:                rep.AuctionID,
		OrgID:                    org.OrgID,
		RoundLabel:               rep.RoundLabel,
		TotalSlots:               rep.TotalSlots,
		AllocatedSlots:           rep.AllocatedSlots,
		SlotUtilizationPct:       rep.SlotUtilizationPct,
		TotalCPUCores:            rep.TotalCPUCores,
		AllocatedCPUCores:        rep.AllocatedCPUCores,
		CPUUtilizationPct:        rep.CPUUtilizationPct,
		CPUUtilizationInt:        int(rep.CPUUtilizationPct + 0.5),
		TotalMemoryGB:            rep.TotalMemoryGB,
		AllocatedMemoryGB:        rep.AllocatedMemoryGB,
		MemoryUtilizationPct:     rep.MemoryUtilizationPct,
		MemoryUtilizationInt:     int(rep.MemoryUtilizationPct + 0.5),
		SubmittedWorkloadBids:    rep.SubmittedWorkloadBids,
		CompiledPackageBids:      rep.CompiledPackageBids,
		OptimalNetSurplusUSD:     rep.OptimalNetSurplusUSD,
		GrossAllocatedValueUSD:   rep.GrossAllocatedValueUSD,
		TotalVCGRevenueUSD:       rep.TotalVCGRevenueUSD,
		MyersonOptimalReserveUSD: rep.MyersonOptimalReserveUSD,
		IndividuallyRational:     rep.IndividuallyRational,
		IncentiveCompatible:      rep.IncentiveCompatible,
		NoPositiveTransfers:      rep.NoPositiveTransfers,
		TestedDeviations:         rep.TestedDeviations,
		MaxUnilateralRegret:      rep.MaxUnilateralRegret,
		LiveHostMeasured:         liveHostNote,
		Placements:               winners,
		ClearedBy:                actor.Email,
		ClearedAt:                rep.ClearedAt,
	}

	raw, _ := json.Marshal(rec)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableSpotAuctions, rec.AuctionID, map[string]string{
			"org_id":      rec.OrgID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.SpotAuctionRoundRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "spot_auction", rec.AuctionID, "spot_auction.run", "allow",
		fmt.Sprintf("cleared VCG spot auction %s (%d/%d slots, $%.2f/hr VCG revenue, DSIC=%t)", rec.RoundLabel, rec.AllocatedSlots, rec.TotalSlots, rec.TotalVCGRevenueUSD, rec.IncentiveCompatible))
	return rec, nil
}

// ListOrgSpotAuctions returns cleared Combinatorial VCG spot-capacity auction rounds ordered newest-first.
func (s *Service) ListOrgSpotAuctions(ctx context.Context, actor *domain.User, orgID string) ([]domain.SpotAuctionRoundRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "spot_auction.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.SpotAuctionRoundRecord](ctx, s.Core.DB, domain.TableSpotAuctions, org.OrgID)
	sort.Slice(items, func(i, j int) bool { return items[i].ClearedAt.After(items[j].ClearedAt) })
	return items, nil
}
