package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Byzantine Fault-Tolerant Transparency Log & Gossip Split-View Detector (/observability)
// ============================================================================

// AppendTransparencyEntryInput appends a domain-tagged entry into an organization's RFC 9162 Transparency Log.
type AppendTransparencyEntryInput struct {
	OrgID     string `json:"org_id"`
	DomainTag string `json:"domain_tag"`
	SubjectID string `json:"subject_id"`
	Payload   string `json:"payload"`
}

// AppendTransparencyEntryResult bundles the appended leaf, updated STH, witness cosignatures, and inclusion proof.
type AppendTransparencyEntryResult struct {
	Entry          merkle.TransparencyEntry    `json:"entry"`
	Checkpoint     merkle.SignedTreeHead       `json:"checkpoint"`
	Cosignatures   []merkle.WitnessCosignature `json:"cosignatures"`
	InclusionProof merkle.InclusionProof       `json:"inclusion_proof"`
}

// RunTransparencyGossipAuditInput configures cross-witness gossip checkpoint verification and optional split-view drill.
type RunTransparencyGossipAuditInput struct {
	OrgID            string `json:"org_id"`
	MinWitnessQuorum int    `json:"min_witness_quorum"`
	InjectSplitView  bool   `json:"inject_split_view"`
}

// TransparencyConsistencyBundle bundles verified RFC 9162 inclusion and prefix consistency proofs.
type TransparencyConsistencyBundle struct {
	OrgID             string                 `json:"org_id"`
	CurrentCheckpoint merkle.SignedTreeHead  `json:"current_checkpoint"`
	ConsistencyProof  merkle.ConsistencyProof `json:"consistency_proof"`
	ConsistencyValid  bool                   `json:"consistency_valid"`
	LatestInclusion   *merkle.InclusionProof `json:"latest_inclusion,omitempty"`
	InclusionValid    bool                   `json:"inclusion_valid"`
}

func (s *Service) orgTransparencyEngine(ctx context.Context, org domain.Organization) (*merkle.TransparencyGossipEngine, error) {
	s.tlogMu.Lock()
	defer s.tlogMu.Unlock()

	if eng, ok := s.tlogEngines[org.OrgID]; ok && eng != nil {
		return eng, nil
	}
	eng, err := merkle.NewTransparencyGossipEngine("rawxforge.transparency/" + org.Slug)
	if err != nil {
		return nil, err
	}
	// Seed initial deterministic audit/release leaves so every organization starts with an anchored Merkle prefix.
	rels := queryByOrg[domain.Release](ctx, s.Core.DB, domain.TableReleases, org.OrgID)
	for i := 0; i < min(3, len(rels)); i++ {
		_, _, _, _ = eng.AppendRecord("release.manifest", rels[i].ReleaseID, []byte(rels[i].ArtifactID+"|"+rels[i].SourceCommit))
	}
	for eng.TreeSize() < 3 {
		idx := eng.TreeSize() + 1
		_, _, _, _ = eng.AppendRecord("audit.genesis", fmt.Sprintf("%s-epoch-%d", org.Slug, idx),
			[]byte(fmt.Sprintf("org=%s|checkpoint=%d", org.OrgID, idx)))
	}
	s.tlogEngines[org.OrgID] = eng
	return eng, nil
}

// AppendOrgTransparencyEntry appends a signed entry to the organization's RFC 9162 Merkle log.
func (s *Service) AppendOrgTransparencyEntry(ctx context.Context, actor *domain.User, in AppendTransparencyEntryInput) (AppendTransparencyEntryResult, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "transparency_log.append")
	if err != nil {
		return AppendTransparencyEntryResult{}, err
	}
	eng, err := s.orgTransparencyEngine(ctx, org)
	if err != nil {
		return AppendTransparencyEntryResult{}, err
	}
	domainTag := defaultStr(strings.TrimSpace(in.DomainTag), "release.attestation")
	subjectID := defaultStr(strings.TrimSpace(in.SubjectID), fmt.Sprintf("rel-%d", time.Now().UTC().Unix()))
	payload := defaultStr(strings.TrimSpace(in.Payload), fmt.Sprintf("org=%s|actor=%s|ts=%d", org.OrgID, actor.Email, time.Now().UTC().UnixNano()))

	entry, sth, cosigs, err := eng.AppendRecord(domainTag, subjectID, []byte(payload))
	if err != nil {
		return AppendTransparencyEntryResult{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	inc, err := eng.ProveInclusion(entry.LeafIndex, sth.TreeSize)
	if err != nil {
		return AppendTransparencyEntryResult{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "transparency_log", subjectID, "transparency_log.append", "allow",
		fmt.Sprintf("anchored leaf #%d (%s:%s) -> tree_size=%d root=%s", entry.LeafIndex, domainTag, subjectID, sth.TreeSize, sth.RootHashHex[:16]))
	return AppendTransparencyEntryResult{
		Entry:          entry,
		Checkpoint:     sth,
		Cosignatures:   cosigs,
		InclusionProof: inc,
	}, nil
}

// ProveOrgTransparencyConsistency generates and verifies RFC 9162 consistency + inclusion proofs for an organization.
func (s *Service) ProveOrgTransparencyConsistency(ctx context.Context, actor *domain.User, orgID string, firstSize, secondSize int) (TransparencyConsistencyBundle, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "transparency_log.prove")
	if err != nil {
		return TransparencyConsistencyBundle{}, err
	}
	eng, err := s.orgTransparencyEngine(ctx, org)
	if err != nil {
		return TransparencyConsistencyBundle{}, err
	}
	cur := eng.CurrentCheckpoint()
	if secondSize <= 0 || secondSize > cur.TreeSize {
		secondSize = cur.TreeSize
	}
	if firstSize <= 0 || firstSize > secondSize {
		firstSize = max(1, secondSize-1)
	}
	cp, err := eng.ProveConsistency(firstSize, secondSize)
	if err != nil {
		return TransparencyConsistencyBundle{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	bundle := TransparencyConsistencyBundle{
		OrgID:             org.OrgID,
		CurrentCheckpoint: cur,
		ConsistencyProof:  cp,
		ConsistencyValid:  merkle.VerifyConsistency(cp),
	}
	if secondSize > 0 {
		if inc, iErr := eng.ProveInclusion(secondSize-1, secondSize); iErr == nil {
			bundle.LatestInclusion = &inc
			bundle.InclusionValid = merkle.VerifyInclusion(inc)
		}
	}
	return bundle, nil
}

// RunOrgTransparencyGossipAudit audits regional witness checkpoints and detects Byzantine split-view equivocation.
func (s *Service) RunOrgTransparencyGossipAudit(ctx context.Context, actor *domain.User, in RunTransparencyGossipAuditInput) (domain.TransparencyGossipAuditRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "transparency_gossip.audit")
	if err != nil {
		return domain.TransparencyGossipAuditRecord{}, err
	}
	eng, err := s.orgTransparencyEngine(ctx, org)
	if err != nil {
		return domain.TransparencyGossipAuditRecord{}, err
	}
	quorum := in.MinWitnessQuorum
	if quorum <= 0 {
		quorum = 2
	}

	var extraCosigs []merkle.WitnessCosignature
	hostCosigned := false
	hostWitnessID := ""
	if !in.InjectSplitView {
		if srv := s.findFirstOnlineOrgServer(ctx, org.OrgID); srv != nil {
			if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *srv); dErr == nil {
				curSTH := eng.CurrentCheckpoint()
				var hResp agent.SignHostWitnessCheckpointResp
				rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "SignHostWitnessCheckpoint", agent.SignHostWitnessCheckpointReq{
					Region: "host-witness-" + srv.Name,
					STH:    curSTH,
				}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
				_ = cli.Close()
				if rErr == nil && hResp.Cosignature.SignatureHex != "" {
					extraCosigs = append(extraCosigs, hResp.Cosignature)
					hostCosigned = true
					hostWitnessID = hResp.Cosignature.WitnessID
				}
			}
		}
	}

	views, err := eng.BuildRegionalGossipViews(in.InjectSplitView, extraCosigs)
	if err != nil {
		return domain.TransparencyGossipAuditRecord{}, err
	}
	rep, auditErr := eng.AuditWitnessGossip(views, quorum)
	if auditErr != nil && !errors.Is(auditErr, merkle.ErrSplitViewEquivocation) {
		return domain.TransparencyGossipAuditRecord{}, auditErr
	}

	wItems := make([]domain.TransparencyWitnessSummaryItem, len(rep.WitnessSummaries))
	for i, w := range rep.WitnessSummaries {
		wItems[i] = domain.TransparencyWitnessSummaryItem{
			WitnessID:        w.WitnessID,
			Region:           w.Region,
			ObservedSize:     w.ObservedSize,
			ObservedRootHex:  w.ObservedRootHex,
			SignatureValid:   w.SignatureValid,
			PrefixConsistent: w.PrefixConsistent,
			Status:           w.Status,
		}
	}

	rec := domain.TransparencyGossipAuditRecord{
		AuditID:                   rep.AuditID,
		OrgID:                     org.OrgID,
		LogID:                     rep.LogID,
		Origin:                    rep.Origin,
		Verdict:                   rep.Verdict,
		QuorumSatisfied:           rep.QuorumSatisfied,
		RequiredWitnesses:         rep.RequiredWitnesses,
		VerifiedWitnesses:         rep.VerifiedWitnesses,
		MaxTreeSize:               rep.MaxTreeSize,
		CanonicalRootHashHex:      rep.CanonicalRootHashHex,
		LogPublicKeyHex:           eng.LogPublicKeyHex(),
		PairwiseConsistencyChecks: rep.PairwiseConsistencyChecks,
		VerifiedConsistencyProofs: rep.VerifiedConsistencyProofs,
		HostWitnessCosigned:       hostCosigned,
		HostWitnessID:             hostWitnessID,
		WitnessSummaries:          wItems,
		AuditedBy:                 actor.Email,
		AuditedAt:                 time.Now().UTC(),
	}
	if rep.Equivocation != nil {
		rec.EquivocationDetected = true
		rec.EquivocationReason = rep.Equivocation.ConflictReason
		rec.EquivocationObserverA = rep.Equivocation.ObserverA
		rec.EquivocationObserverB = rep.Equivocation.ObserverB
		rec.EquivocationProofSHA256 = rep.Equivocation.ProofDigestSHA256
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.TransparencyGossipAuditRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableTransparencyGossipAudits, rec.AuditID, map[string]string{
			"org_id":      rec.OrgID,
			"verdict":     rec.Verdict,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.TransparencyGossipAuditRecord{}, err
	}

	outcome := "allow"
	if rec.EquivocationDetected {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "transparency_gossip", rec.AuditID, "transparency_gossip.audit", outcome,
		fmt.Sprintf("gossip audit %s: witnesses=%d/%d tree_size=%d equivocation=%t",
			rec.Verdict, rec.VerifiedWitnesses, rec.RequiredWitnesses, rec.MaxTreeSize, rec.EquivocationDetected))
	return rec, nil
}

// ListOrgTransparencyGossipAudits returns recent BFT transparency gossip audit records ordered newest-first.
func (s *Service) ListOrgTransparencyGossipAudits(ctx context.Context, actor *domain.User, orgID string) ([]domain.TransparencyGossipAuditRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "transparency_gossip.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.TransparencyGossipAuditRecord](ctx, s.Core.DB, domain.TableTransparencyGossipAudits, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].AuditedAt.After(items[j].AuditedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 2: Confidential Multi-Party SQL / PSI Cohort Analytics (/billing)
// ============================================================================

// RunPSICohortInput executes a 2-party NIST P-256 ECDH-OPRF PSI + SPDZ Cohort SQL query.
type RunPSICohortInput struct {
	OrgID              string `json:"org_id"`
	TenantCohortLabel  string `json:"tenant_cohort_label"`
	PartnerCohortLabel string `json:"partner_cohort_label"`
	Preset             string `json:"preset,omitempty"`
	MinKAnonymity      int    `json:"min_k_anonymity"`
	TenantCohortCSV    string `json:"tenant_cohort_csv,omitempty"`
	PartnerCohortCSV   string `json:"partner_cohort_csv,omitempty"`
}

func parseCohortCSV(raw string) []mpc.CohortMemberRecord {
	var out []mpc.CohortMemberRecord
	for _, entry := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == ';'
	}) {
		tok := strings.TrimSpace(entry)
		if tok == "" {
			continue
		}
		parts := strings.Split(tok, ":")
		id := strings.TrimSpace(parts[0])
		if id == "" {
			continue
		}
		metric := int64(9900)
		conv := true
		if len(parts) >= 2 {
			if v, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err == nil {
				metric = v
			}
		}
		if len(parts) >= 3 {
			flag := strings.ToLower(strings.TrimSpace(parts[2]))
			conv = flag == "1" || flag == "true" || flag == "yes" || flag == "converted"
		}
		out = append(out, mpc.CohortMemberRecord{
			MemberID:    id,
			MetricMinor: metric,
			Converted:   conv,
		})
	}
	return out
}

func defaultPresetCohorts(orgSlug, preset string) ([]mpc.CohortMemberRecord, []mpc.CohortMemberRecord, string, string, int) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "k_anonymity_singleton_guard":
		return []mpc.CohortMemberRecord{
				{MemberID: "cfo@" + orgSlug + ".io", MetricMinor: 49000, Converted: true},
				{MemberID: "vp-eng@" + orgSlug + ".io", MetricMinor: 29000, Converted: true},
				{MemberID: "sec-lead@" + orgSlug + ".io", MetricMinor: 19000, Converted: false},
			},
			[]mpc.CohortMemberRecord{
				{MemberID: "cfo@" + orgSlug + ".io", MetricMinor: 8500, Converted: true},
				{MemberID: "ext-buyer-1@partner.cloud", MetricMinor: 12000, Converted: true},
			},
			"enterprise_annual_orgs", "strategic_co_sell_leads", 3

	default: // "marketplace_attribution_join"
		return []mpc.CohortMemberRecord{
				{MemberID: "acct-alpha@" + orgSlug + ".io", MetricMinor: 24900, Converted: true},
				{MemberID: "acct-bravo@" + orgSlug + ".io", MetricMinor: 39900, Converted: true},
				{MemberID: "acct-charlie@" + orgSlug + ".io", MetricMinor: 19900, Converted: true},
				{MemberID: "acct-delta@" + orgSlug + ".io", MetricMinor: 14900, Converted: true},
				{MemberID: "acct-echo@" + orgSlug + ".io", MetricMinor: 9900, Converted: false},
				{MemberID: "acct-foxtrot@" + orgSlug + ".io", MetricMinor: 7900, Converted: false},
			},
			[]mpc.CohortMemberRecord{
				{MemberID: "acct-alpha@" + orgSlug + ".io", MetricMinor: 4500, Converted: true},
				{MemberID: "acct-bravo@" + orgSlug + ".io", MetricMinor: 6200, Converted: true},
				{MemberID: "acct-charlie@" + orgSlug + ".io", MetricMinor: 3800, Converted: true},
				{MemberID: "acct-delta@" + orgSlug + ".io", MetricMinor: 3100, Converted: false},
				{MemberID: "lead-golf@marketplace.io", MetricMinor: 5100, Converted: false},
			},
			"tenant_paid_subscriptions", "cloud_marketplace_cohorts", 3
	}
}

// RunOrgPSICohortAnalytics executes Confidential Multi-Party ECDH-OPRF PSI + SPDZ Cohort SQL without disclosing member IDs.
func (s *Service) RunOrgPSICohortAnalytics(ctx context.Context, actor *domain.User, in RunPSICohortInput) (domain.PSICohortAnalyticsRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "psi_cohort_sql.evaluate")
	if err != nil {
		return domain.PSICohortAnalyticsRecord{}, err
	}

	tRecs := parseCohortCSV(in.TenantCohortCSV)
	pRecs := parseCohortCSV(in.PartnerCohortCSV)
	defTLabel, defPLabel, defK := "tenant_paid_subscriptions", "cloud_marketplace_cohorts", 3
	if len(tRecs) == 0 || len(pRecs) == 0 {
		tDef, pDef, tl, pl, dk := defaultPresetCohorts(org.Slug, in.Preset)
		if len(tRecs) == 0 {
			tRecs = tDef
		}
		if len(pRecs) == 0 {
			pRecs = pDef
		}
		defTLabel, defPLabel, defK = tl, pl, dk
	}
	minK := in.MinKAnonymity
	if minK <= 0 {
		minK = defK
	}

	rep, err := mpc.ExecuteConfidentialCohortSQL(mpc.ConfidentialCohortQuery{
		TenantCohortLabel:  defaultStr(strings.TrimSpace(in.TenantCohortLabel), defTLabel),
		PartnerCohortLabel: defaultStr(strings.TrimSpace(in.PartnerCohortLabel), defPLabel),
		MinKAnonymity:      minK,
		TenantRecords:      tRecs,
		PartnerRecords:     pRecs,
	})
	if err != nil {
		return domain.PSICohortAnalyticsRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	rec := domain.PSICohortAnalyticsRecord{
		QueryID:                     rep.QueryID,
		OrgID:                       org.OrgID,
		TenantCohortLabel:           rep.TenantCohortLabel,
		PartnerCohortLabel:          rep.PartnerCohortLabel,
		SQLProjection:               rep.SQLProjection,
		TenantCohortSize:            rep.TenantCohortSize,
		PartnerCohortSize:           rep.PartnerCohortSize,
		IntersectionCardinality:     rep.IntersectionCardinality,
		MinKAnonymity:               rep.MinKAnonymity,
		KAnonymitySatisfied:         rep.KAnonymitySatisfied,
		JaccardOverlapPct:           rep.JaccardOverlapPct,
		JaccardOverlapInt:           int(rep.JaccardOverlapPct + 0.5),
		TenantOverlapRatePct:        rep.TenantOverlapRatePct,
		TenantOverlapInt:            int(rep.TenantOverlapRatePct + 0.5),
		PartnerConversionLiftPct:    rep.PartnerConversionLiftPct,
		JointConvertedCount:         rep.JointConvertedCount,
		ConfidentialTenantSumMinor:  rep.ConfidentialTenantSumMinor,
		ConfidentialPartnerSumMinor: rep.ConfidentialPartnerSumMinor,
		CombinedAttributedMinor:     rep.CombinedAttributedMinor,
		AvgIntersectRevenueMinor:    rep.AvgIntersectRevenueMinor,
		SampleDoubleBlindTags:       rep.SampleDoubleBlindTags,
		SPDZCommitmentRootHex:       rep.SPDZCommitmentRootHex,
		SPDZMACVerified:             rep.SPDZMACVerified,
		Verdict:                     rep.Verdict,
		EvaluatedBy:                 actor.Email,
		EvaluatedAt:                 time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.PSICohortAnalyticsRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TablePSICohortAnalytics, rec.QueryID, map[string]string{
			"org_id":      rec.OrgID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.PSICohortAnalyticsRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "psi_cohort_sql", rec.QueryID, "psi_cohort_sql.evaluate", "allow",
		fmt.Sprintf("confidential PSI+SPDZ cohort join %s ∩ %s: cardinality=%d (min_k=%d) verdict=%s",
			rec.TenantCohortLabel, rec.PartnerCohortLabel, rec.IntersectionCardinality, rec.MinKAnonymity, rec.Verdict))
	return rec, nil
}

// ListOrgPSICohortAnalytics returns Confidential Multi-Party PSI + SPDZ Cohort SQL reports ordered newest-first.
func (s *Service) ListOrgPSICohortAnalytics(ctx context.Context, actor *domain.User, orgID string) ([]domain.PSICohortAnalyticsRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "psi_cohort_sql.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.PSICohortAnalyticsRecord](ctx, s.Core.DB, domain.TablePSICohortAnalytics, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].EvaluatedAt.After(items[j].EvaluatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 3: Deterministic Discrete-Event Network & Cutover Digital Twin Simulator (/deployments)
// ============================================================================

// RunCutoverDigitalTwinInput configures a seeded discrete-event production rollout digital twin simulation.
type RunCutoverDigitalTwinInput struct {
	OrgID                  string  `json:"org_id"`
	EnvID                  string  `json:"env_id,omitempty"`
	ScenarioLabel          string  `json:"scenario_label"`
	TargetRPS              float64 `json:"target_rps"`
	BaseServiceLatencyMS   float64 `json:"base_service_latency_ms"`
	WorkerReplicas         int     `json:"worker_replicas"`
	PerReplicaConcurrency  int     `json:"per_replica_concurrency"`
	MaxQueueDepth          int     `json:"max_queue_depth"`
	ClientTimeoutMS        float64 `json:"client_timeout_ms"`
	MaxRetries             int     `json:"max_retries"`
	RetryBackoffMS         float64 `json:"retry_backoff_ms"`
	DurationSec            float64 `json:"duration_sec"`
	DrainExistingInFlight  int     `json:"drain_existing_in_flight"`
	InjectNetworkPartition bool    `json:"inject_network_partition"`
	PartitionDurationMS    float64 `json:"partition_duration_ms"`
	PartitionDropPct       float64 `json:"partition_drop_pct"`
	Seed                   uint64  `json:"seed"`
}

// CompareCutoverDigitalTwinsInput compares baseline vs candidate scenarios side by side.
type CompareCutoverDigitalTwinsInput struct {
	OrgID     string                     `json:"org_id"`
	Baseline  RunCutoverDigitalTwinInput `json:"baseline"`
	Candidate RunCutoverDigitalTwinInput `json:"candidate"`
}

func toTwinScenario(in RunCutoverDigitalTwinInput) sim.CutoverTwinScenario {
	seed := in.Seed
	if seed == 0 {
		seed = 20261120
	}
	replicas := in.WorkerReplicas
	if replicas <= 0 {
		replicas = 3
	}
	conc := in.PerReplicaConcurrency
	if conc <= 0 {
		conc = 4
	}
	rps := in.TargetRPS
	if rps <= 0 {
		rps = 210
	}
	lat := in.BaseServiceLatencyMS
	if lat <= 0 {
		lat = 18
	}
	qDepth := in.MaxQueueDepth
	if qDepth <= 0 {
		qDepth = 64
	}
	timeout := in.ClientTimeoutMS
	if timeout <= 0 {
		timeout = 180
	}
	retries := in.MaxRetries
	if retries < 0 {
		retries = 0
	}
	if retries == 0 && in.InjectNetworkPartition {
		retries = 3
	} else if retries == 0 {
		retries = 2
	}
	drain := in.DrainExistingInFlight
	if drain <= 0 {
		drain = 18
	}
	return sim.CutoverTwinScenario{
		ScenarioLabel:          defaultStr(strings.TrimSpace(in.ScenarioLabel), "canary-cutover-v21"),
		TargetRPS:              rps,
		BaseServiceLatencyMS:   lat,
		WorkerReplicas:         replicas,
		PerReplicaConcurrency:  conc,
		MaxQueueDepth:          qDepth,
		ClientTimeoutMS:        timeout,
		MaxRetries:             retries,
		RetryBackoffMS:         max(10, in.RetryBackoffMS),
		DurationSec:            max(6, in.DurationSec),
		DrainExistingInFlight:  drain,
		InjectNetworkPartition: in.InjectNetworkPartition,
		PartitionDurationMS:    in.PartitionDurationMS,
		PartitionDropPct:       in.PartitionDropPct,
		Seed:                   seed,
	}
}

// RunOrgCutoverDigitalTwin runs and persists a deterministic discrete-event network & cutover simulation.
func (s *Service) RunOrgCutoverDigitalTwin(ctx context.Context, actor *domain.User, in RunCutoverDigitalTwinInput) (domain.DigitalTwinRunRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "digital_twin.simulate")
	if err != nil {
		return domain.DigitalTwinRunRecord{}, err
	}

	sc := toTwinScenario(in)
	rep, err := sim.SimulateCutoverDigitalTwin(sc)
	if err != nil {
		return domain.DigitalTwinRunRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bItems := make([]domain.DigitalTwinBucketItem, len(rep.TimelineBuckets))
	for i, b := range rep.TimelineBuckets {
		bItems[i] = domain.DigitalTwinBucketItem{
			BucketIndex:      b.BucketIndex,
			WindowStartMS:    b.WindowStartMS,
			WindowEndMS:      b.WindowEndMS,
			Phase:            b.Phase,
			DispatchedCount:  b.DispatchedCount,
			RetryCount:       b.RetryCount,
			DroppedCount:     b.DroppedCount,
			BucketP99MS:      b.BucketP99MS,
			PeakQueueInSlice: b.PeakQueueInSlice,
		}
	}

	now := time.Now().UTC()
	idSum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", org.OrgID, rep.ScenarioLabel, rep.Seed, now.UnixNano())))
	rec := domain.DigitalTwinRunRecord{
		RunID:                    "twr_" + hex.EncodeToString(idSum[:6]),
		OrgID:                    org.OrgID,
		EnvID:                    strings.TrimSpace(in.EnvID),
		ScenarioLabel:            rep.ScenarioLabel,
		Seed:                     rep.Seed,
		TargetRPS:                sc.TargetRPS,
		BaseServiceLatencyMS:     sc.BaseServiceLatencyMS,
		WorkerReplicas:           sc.WorkerReplicas,
		PerReplicaConcurrency:    sc.PerReplicaConcurrency,
		EffectiveServers:         rep.EffectiveServers,
		MaxQueueDepth:            sc.MaxQueueDepth,
		ClientTimeoutMS:          sc.ClientTimeoutMS,
		MaxRetries:               sc.MaxRetries,
		InjectNetworkPartition:   sc.InjectNetworkPartition,
		PartitionDurationMS:      sc.PartitionDurationMS,
		PartitionDropPct:         sc.PartitionDropPct,
		OriginatingRequests:      rep.OriginatingRequests,
		TotalDispatchedAttempts:  rep.TotalDispatchedAttempts,
		SucceededRequests:        rep.SucceededRequests,
		QueueRejectedAttempts:    rep.QueueRejectedAttempts,
		TimedOutAttempts:         rep.TimedOutAttempts,
		ExhaustedRequests:        rep.ExhaustedRequests,
		RetryAmplificationFactor: rep.RetryAmplificationFactor,
		SuccessRatePct:           rep.SuccessRatePct,
		SuccessRateInt:           int(rep.SuccessRatePct + 0.5),
		QueueDropPct:             rep.QueueDropPct,
		P50LatencyMS:             rep.P50LatencyMS,
		P95LatencyMS:             rep.P95LatencyMS,
		P99LatencyMS:             rep.P99LatencyMS,
		MaxQueueDepthObserved:    rep.MaxQueueDepthObserved,
		DrainCompletionMS:        rep.DrainCompletionMS,
		SteadyStateUtilization:   rep.SteadyStateUtilization,
		SteadyUtilizationInt:     min(100, int(rep.SteadyStateUtilization*100.0+0.5)),
		AnalyticalErlangCWaitMS:  rep.AnalyticalErlangCWaitMS,
		USLPeakConcurrency:       rep.USLPeakConcurrency,
		USLPredictedMaxRPS:       rep.USLPredictedMaxRPS,
		Verdict:                  rep.Verdict,
		GatePassed:               rep.GatePassed,
		TimelineBuckets:          bItems,
		Recommendations:          rep.Recommendations,
		SimulatedBy:              actor.Email,
		SimulatedAt:              now,
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.DigitalTwinRunRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableDigitalTwinRuns, rec.RunID, map[string]string{
			"org_id":      rec.OrgID,
			"env_id":      rec.EnvID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.DigitalTwinRunRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "digital_twin", rec.RunID, "digital_twin.simulate", "allow",
		fmt.Sprintf("simulated cutover twin %s (seed=%d): p99=%.2fms retry_amp=%.2fx verdict=%s",
			rec.ScenarioLabel, rec.Seed, rec.P99LatencyMS, rec.RetryAmplificationFactor, rec.Verdict))
	return rec, nil
}

// CompareOrgCutoverDigitalTwins compares baseline vs candidate twin scenarios deterministically.
func (s *Service) CompareOrgCutoverDigitalTwins(ctx context.Context, actor *domain.User, in CompareCutoverDigitalTwinsInput) (*sim.CutoverTwinComparison, error) {
	if _, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleViewer, "digital_twin.compare"); err != nil {
		return nil, err
	}
	return sim.CompareCutoverTwinScenarios(toTwinScenario(in.Baseline), toTwinScenario(in.Candidate))
}

// ListOrgCutoverDigitalTwins returns recent Cutover Digital Twin simulation runs ordered newest-first.
func (s *Service) ListOrgCutoverDigitalTwins(ctx context.Context, actor *domain.User, orgID string) ([]domain.DigitalTwinRunRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "digital_twin.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.DigitalTwinRunRecord](ctx, s.Core.DB, domain.TableDigitalTwinRuns, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].SimulatedAt.After(items[j].SimulatedAt)
	})
	return items, nil
}

// ============================================================================
// Pillar 4: Supply-Chain Binary Reproducibility & Deterministic Tar/ELF Verifier (/servers)
// ============================================================================

// VerifyReproducibilityInput triggers dual-pass canonical tar & ELF/Mach-O symbol normalization verification.
type VerifyReproducibilityInput struct {
	OrgID                  string `json:"org_id"`
	ServerID               string `json:"server_id,omitempty"`
	EnvID                  string `json:"env_id,omitempty"`
	ArtifactLabel          string `json:"artifact_label,omitempty"`
	SourcePath             string `json:"source_path,omitempty"`
	RequireStrippedSymbols bool   `json:"require_stripped_symbols"`
	InjectTimestampDrift   bool   `json:"inject_timestamp_drift"`
}

// RunOrgArtifactReproducibilityVerify verifies bit-for-bit reproducibility via HostAgent RPC or local verifier.
func (s *Service) RunOrgArtifactReproducibilityVerify(ctx context.Context, actor *domain.User, in VerifyReproducibilityInput) (domain.ReproducibilityReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(in.OrgID), domain.RoleOperator, "repro_build.verify")
	if err != nil {
		return domain.ReproducibilityReceiptRecord{}, err
	}

	var targetSrv *domain.Server
	if cleanSrvID := strings.TrimSpace(in.ServerID); cleanSrvID != "" {
		servers := queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, org.OrgID)
		for i := range servers {
			if servers[i].ServerID == cleanSrvID {
				targetSrv = &servers[i]
				break
			}
		}
	}
	if targetSrv == nil {
		targetSrv = s.findFirstOnlineOrgServer(ctx, org.OrgID)
	}

	var rep *sbom.ReproducibilityVerificationReport
	hostAttested := false
	serverID := ""
	serverName := "control-plane-local"

	if targetSrv != nil {
		serverID = targetSrv.ServerID
		serverName = targetSrv.Name
		if cli, dErr := s.dialServerAgent(ctx, org.OrgID, *targetSrv); dErr == nil {
			var hResp agent.VerifyHostArtifactReproducibilityResp
			rErr := invokeAgentRPC(ctx, cli, agent.AgentServiceName, "VerifyHostArtifactReproducibility", agent.VerifyHostArtifactReproducibilityReq{
				EnvID:                  strings.TrimSpace(in.EnvID),
				ArtifactLabel:          strings.TrimSpace(in.ArtifactLabel),
				SourcePath:             strings.TrimSpace(in.SourcePath),
				RequireStrippedSymbols: in.RequireStrippedSymbols,
				InjectTimestampDrift:   in.InjectTimestampDrift,
			}, &hResp, rpc.CallOptions{Version: agent.AgentContractV2})
			_ = cli.Close()
			if rErr == nil && sbom.VerifyReproducibilityReceiptSignature(hResp.Report) == nil {
				rep = &hResp.Report
				hostAttested = true
			}
		}
	}

	if rep == nil {
		srcPath := strings.TrimSpace(in.SourcePath)
		if srcPath == "" || srcPath == "active_release" {
			// Prefer a staged archive directory or running control-plane binary.
			archDir := filepath.Join(s.DataDir, "artifacts", "archives")
			if entries, rErr := os.ReadDir(archDir); rErr == nil && len(entries) > 0 {
				srcPath = archDir
			} else if exe, eErr := os.Executable(); eErr == nil {
				srcPath = exe
			} else {
				srcPath = filepath.Join(s.AppRoot, "config")
			}
		}
		localRep, vErr := s.ReproVerifier.VerifyArtifactReproducibility(sbom.CanonicalTarOptions{
			ArtifactLabel:          defaultStr(strings.TrimSpace(in.ArtifactLabel), "release-stage-bundle"),
			HostID:                 defaultStr(serverID, "control-plane-local"),
			SourcePath:             srcPath,
			RequireStrippedSymbols: in.RequireStrippedSymbols,
			InjectTimestampDrift:   in.InjectTimestampDrift,
		})
		if vErr != nil {
			return domain.ReproducibilityReceiptRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, vErr)
		}
		rep = localRep
	}

	insps := make([]domain.ReproBinaryInspectionItem, len(rep.Inspections))
	for i, bi := range rep.Inspections {
		insps[i] = domain.ReproBinaryInspectionItem{
			RelativePath:       bi.RelativePath,
			Format:             bi.Format,
			Arch:               bi.Arch,
			SizeBytes:          bi.SizeBytes,
			SectionCount:       bi.SectionCount,
			HasDebugSymbols:    bi.HasDebugSymbols,
			HasSymtab:          bi.HasSymtab,
			ContentSHA256:      bi.ContentSHA256,
			BuildIDHex:         bi.BuildIDHex,
			DeterministicClean: bi.DeterministicClean,
			Findings:           bi.Findings,
		}
	}

	rec := domain.ReproducibilityReceiptRecord{
		ReceiptID:               rep.ReceiptID,
		OrgID:                   org.OrgID,
		ServerID:                serverID,
		ServerName:              serverName,
		EnvID:                   strings.TrimSpace(in.EnvID),
		ArtifactLabel:           rep.ArtifactLabel,
		SourcePath:              rep.SourcePath,
		Pass1CanonicalTarSHA256: rep.Pass1CanonicalTarSHA256,
		Pass2CanonicalTarSHA256: rep.Pass2CanonicalTarSHA256,
		CanonicalTarBytes:       rep.CanonicalTarBytes,
		EntryCount:              rep.EntryCount,
		BinaryFilesInspected:    rep.BinaryFilesInspected,
		BitForBitIdentical:      rep.BitForBitIdentical,
		NormalizedMtimeEpoch:    rep.NormalizedMtimeEpoch,
		ZeroedUIDGID:            rep.ZeroedUIDGID,
		RequireStrippedSymbols:  in.RequireStrippedSymbols,
		SymbolsPolicyClean:      rep.SymbolsPolicyClean,
		HostAgentAttested:       hostAttested,
		Verdict:                 rep.Verdict,
		GateAllowed:             rep.GateAllowed,
		DiffEntries:             rep.DiffEntries,
		Inspections:             insps,
		SignerPublicKeyHex:      rep.SignerPublicKeyHex,
		SignatureHex:            rep.SignatureHex,
		VerifiedBy:              actor.Email,
		VerifiedAt:              time.Now().UTC(),
	}

	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.ReproducibilityReceiptRecord{}, err
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableReproducibilityReceipts, rec.ReceiptID, map[string]string{
			"org_id":      rec.OrgID,
			"server_id":   rec.ServerID,
			"record_json": string(raw),
		})
	}); err != nil {
		return domain.ReproducibilityReceiptRecord{}, err
	}

	outcome := "allow"
	if !rec.GateAllowed {
		outcome = "deny"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "repro_build", rec.ReceiptID, "repro_build.verify", outcome,
		fmt.Sprintf("verified artifact reproducibility %s on %s: verdict=%s identical=%t entries=%d",
			rec.ArtifactLabel, rec.ServerName, rec.Verdict, rec.BitForBitIdentical, rec.EntryCount))
	return rec, nil
}

// ListOrgReproducibilityReceipts returns supply-chain reproducibility receipts ordered newest-first.
func (s *Service) ListOrgReproducibilityReceipts(ctx context.Context, actor *domain.User, orgID string) ([]domain.ReproducibilityReceiptRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, strings.TrimSpace(orgID), domain.RoleViewer, "repro_build.list")
	if err != nil {
		return nil, err
	}
	items := queryByOrg[domain.ReproducibilityReceiptRecord](ctx, s.Core.DB, domain.TableReproducibilityReceipts, org.OrgID)
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt.After(items[j].VerifiedAt)
	})
	return items, nil
}
