package standalone

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/fmindex"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/stm"
	"github.com/ericsonweah/rawgo/primitives/succinct"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

var v180SQLiteSeedMu sync.Mutex

// V180TreasuryUnificationRequest parameterizes an institutional v1.8.0 Grand Unification IV evaluation.
// Zero-valued fields resolve to canonical G10 FX Treasury defaults so empty GET/POST requests
// and custom JSON POST bodies remain 100% bit-exact across standalone and MVC modes.
type V180TreasuryUnificationRequest struct {
	PortfolioID              string `json:"portfolio_id,omitempty"`
	EntityID                 string `json:"entity_id,omitempty"`
	NostroFundingCostBps     int64  `json:"nostro_funding_cost_bps,omitempty"`
	Camt053OpeningUSDMinor   int64  `json:"camt053_opening_usd_minor,omitempty"`
	TraderWireLimitUSDMinor  int64  `json:"trader_wire_limit_usd_minor,omitempty"`
	RaptorErasureLossPercent int    `json:"raptor_erasure_loss_percent,omitempty"`
}

// V180UnificationRequest aliases V180TreasuryUnificationRequest for symmetry with prior increments.
type V180UnificationRequest = V180TreasuryUnificationRequest

func (r V180TreasuryUnificationRequest) withDefaults() V180TreasuryUnificationRequest {
	out := r
	out.PortfolioID = strings.TrimSpace(out.PortfolioID)
	if out.PortfolioID == "" {
		out.PortfolioID = "FX-G10-TREASURY-V180-UNIFIED"
	}
	out.EntityID = strings.TrimSpace(out.EntityID)
	if out.EntityID == "" {
		out.EntityID = "RAWGO-SOVEREIGN-FX-BANK-V180"
	}
	if out.NostroFundingCostBps <= 0 {
		out.NostroFundingCostBps = 18 // 18 bps central RTGS Nostro intraday funding cost
	}
	if out.Camt053OpeningUSDMinor <= 0 {
		out.Camt053OpeningUSDMinor = 50_000_000_00 // USD 50.00M opening EOD Nostro balance
	}
	if out.TraderWireLimitUSDMinor <= 0 {
		out.TraderWireLimitUSDMinor = 35_000_000_00 // USD 35.00M Cedar ABAC senior dealer wire ceiling
	}
	if out.RaptorErasureLossPercent <= 0 || out.RaptorErasureLossPercent > 60 {
		out.RaptorErasureLossPercent = 50 // 50% packet erasure recovery target
	}
	return out
}

// TreasuryService exposes reusable institutional FX Treasury operations over a TreasuryBook / SQLite blotter
// with zero mvc imports so standalone HTTP/WS/TCP handlers and mvc.App controllers invoke identical code.
type TreasuryService struct {
	Book       *TreasuryBook
	SQLitePath string
	Mode       string
}

// NewTreasuryService constructs a TreasuryService bound to book and execution mode ("standalone" or "mvc").
func NewTreasuryService(book *TreasuryBook, mode string) *TreasuryService {
	var sqlPath string
	if book != nil {
		sqlPath = book.SQLitePath
	}
	m := strings.TrimSpace(mode)
	if m == "" {
		m = "standalone"
	}
	return &TreasuryService{
		Book:       book,
		SQLitePath: sqlPath,
		Mode:       m,
	}
}

// V180Camt053EODReport summarizes ISO 20022 camt.053.001.10 EOD statement generation, XML round-trip,
// and three-way Ledger + CRC32C FileJournal reconciliation.
type V180Camt053EODReport struct {
	Namespace                string   `json:"namespace"`
	MessageID                string   `json:"message_id"`
	StatementID              string   `json:"statement_id"`
	AccountIBAN              string   `json:"account_iban"`
	ServicerBIC              string   `json:"servicer_bic"`
	Currency                 string   `json:"currency"`
	OpeningBalanceMinor      int64    `json:"opening_balance_minor"`
	ClosingBalanceMinor      int64    `json:"closing_balance_minor"`
	InterimAvailableMinor    int64    `json:"interim_available_minor"`
	TotalCreditsMinor        int64    `json:"total_credits_minor"`
	TotalDebitsMinor         int64    `json:"total_debits_minor"`
	BookedUETRs              []string `json:"booked_uetrs"`
	CanonicalXMLBytes        int      `json:"canonical_xml_bytes"`
	CanonicalXMLSHA256       string   `json:"canonical_xml_sha256"`
	CanonicalXML             string   `json:"canonical_xml"`
	Balanced                 bool     `json:"balanced"`
	ThreeWayReconciled       bool     `json:"three_way_reconciled"`
	JournalVerified          bool     `json:"journal_verified"`
	JournalFrameCount        int      `json:"journal_frame_count"`
	MatchedCount             int      `json:"matched_count"`
	UnmatchedCount           int      `json:"unmatched_count"`
	IgnoredPendingCount      int      `json:"ignored_pending_count"`
	ReconcileAuditHashHex    string   `json:"reconcile_audit_hash_hex"`
	TamperedCLBDRejected     bool     `json:"tampered_clbd_rejected"`
}

// V180BaselNettingAndCamt053Pillar aggregates Pillar 1: Basel III MAR50 SA-CVA, OPE25 SMA OpRisk,
// Goldberg-Tarjan Cost-Scaling Multilateral Netting, and ISO 20022 camt.053.001.10 EOD reconciliation.
type V180BaselNettingAndCamt053Pillar struct {
	SACVA                     *ledger.SACVAReport                 `json:"sacva"`
	UnhedgedSACVACapitalMinor int64                               `json:"unhedged_sacva_capital_minor"`
	SACVAHedgeSavedMinor      int64                               `json:"sacva_hedge_saved_minor"`
	SMAOpRisk                 *ledger.SMAOpRiskReport             `json:"sma_oprisk"`
	MultilateralNettingPlan   mincostflow.MultilateralNettingPlan `json:"multilateral_netting_plan"`
	DirectCirculation         mincostflow.CostScalingReport       `json:"direct_circulation"`
	Camt053V10                V180Camt053EODReport                `json:"camt053_v10"`
}

// V180MergedDeskPosition represents a post-MERGE INTO intraday FX desk position row.
type V180MergedDeskPosition struct {
	PositionID       string `json:"position_id"`
	Desk             string `json:"desk"`
	Corridor         string `json:"corridor"`
	NetExposureMinor int64  `json:"net_exposure_minor"`
	SpreadBps        int64  `json:"spread_bps"`
	Status           string `json:"status"`
}

// V180MorselCorridorSummary captures deterministic per-corridor output from ExecuteMorselParallelScanAgg.
type V180MorselCorridorSummary struct {
	Corridor         string `json:"corridor"`
	DealCount        int64  `json:"deal_count"`
	SumNotionalMinor int64  `json:"sum_notional_minor"`
	MinSpreadBps     int64  `json:"min_spread_bps"`
	MaxSpreadBps     int64  `json:"max_spread_bps"`
}

// V180LakehouseGraphAndSuccinctPillar aggregates Pillar 2: SQLite v0.15.0 (MERGE INTO + Morsel Parallel Agg +
// SQL/PGQ Graph MATCH), OLAP v0.2.0 (DataCube + HLLSketch + DDSketch + Late Materialization),
// FM-Index v0.2.0 (WaveletFMIndex + BidirectionalFMIndex), and Succinct v0.2.0 (CompactRankSelect + RMQ + LOUDS).
type V180LakehouseGraphAndSuccinctPillar struct {
	MergeExplainStep               string                      `json:"merge_explain_step"`
	MergeAffectedRows              int64                       `json:"merge_affected_rows"`
	MergedPositions                []V180MergedDeskPosition    `json:"merged_positions"`
	MorselGroupCount               int                         `json:"morsel_group_count"`
	MorselRowsScanned              int64                       `json:"morsel_rows_scanned"`
	MorselCount                    int                         `json:"morsel_count"`
	MorselWorkersUsed              int                         `json:"morsel_workers_used"`
	MorselParityVerified           bool                        `json:"morsel_parity_verified"`
	MorselGroups                   []V180MorselCorridorSummary `json:"morsel_groups"`
	PGQVerticesLoaded              int                         `json:"pgq_vertices_loaded"`
	PGQEdgesLoaded                 int                         `json:"pgq_edges_loaded"`
	PGQMatchCount                  int                         `json:"pgq_match_count"`
	PGQCyclesPruned                int                         `json:"pgq_cycles_pruned"`
	PGQMinFeePath                  *sqlite.GraphPathMatch      `json:"pgq_min_fee_path"`
	PGQMaxCapacityPath             *sqlite.GraphPathMatch      `json:"pgq_max_capacity_path"`
	CubeRollupCuboids              int                         `json:"cube_rollup_cuboids"`
	CubeRollupCells                int                         `json:"cube_rollup_cells"`
	CubeFullCuboids                int                         `json:"cube_full_cuboids"`
	CubeFullCells                  int                         `json:"cube_full_cells"`
	CubeFullPrunedCells            int                         `json:"cube_full_pruned_cells"`
	CubeGrandTotalUSD              float64                     `json:"cube_grand_total_usd"`
	HLLPrecision                   uint8                       `json:"hll_precision"`
	HLLExactDistinct               int                         `json:"hll_exact_distinct"`
	HLLEstimatedDistinct           uint64                      `json:"hll_estimated_distinct"`
	DDSketchCount                  int64                       `json:"ddsketch_count"`
	DDSketchP50SpreadBps           float64                     `json:"ddsketch_p50_spread_bps"`
	DDSketchP95SpreadBps           float64                     `json:"ddsketch_p95_spread_bps"`
	DDSketchP99SpreadBps           float64                     `json:"ddsketch_p99_spread_bps"`
	LateMatInputRows               int                         `json:"late_mat_input_rows"`
	LateMatSelectedRows            int                         `json:"late_mat_selected_rows"`
	LateMatPredicateCellsEvaluated int                         `json:"late_mat_predicate_cells_evaluated"`
	LateMatPayloadCellsMaterialize int                         `json:"late_mat_payload_cells_materialized"`
	WaveletFMTextLen               int                         `json:"wavelet_fm_text_len"`
	WaveletFMAlphabetSize          int                         `json:"wavelet_fm_alphabet_size"`
	WaveletFMByteSize              int                         `json:"wavelet_fm_byte_size"`
	WaveletFMLocatedUETROffsets    []int                       `json:"wavelet_fm_located_uetr_offsets"`
	WaveletFMExtractVerified       bool                        `json:"wavelet_fm_extract_verified"`
	BidiFMExtendUETRMatches        int                         `json:"bidi_fm_extend_uetr_matches"`
	BidiFMOneMismatchHits          int                         `json:"bidi_fm_one_mismatch_hits"`
	SuccinctBitLen                 int                         `json:"succinct_bit_len"`
	SuccinctOnesCount              int                         `json:"succinct_ones_count"`
	SuccinctRankSelectExactOK      bool                        `json:"succinct_rank_select_exact_ok"`
	SuccinctRMQMinBufferIdx        int                         `json:"succinct_rmq_min_buffer_idx"`
	SuccinctRMQMinBufferMinor      int64                       `json:"succinct_rmq_min_buffer_minor"`
	LOUDSNodeCount                 int                         `json:"louds_node_count"`
	LOUDSBitLen                    int                         `json:"louds_bit_len"`
	LOUDSStmtSubtreeSize           int                         `json:"louds_stmt_subtree_size"`
	LOUDSEntriesLCA                int                         `json:"louds_entries_lca"`
	LOUDSTopologyVerified          bool                        `json:"louds_topology_verified"`
}

// V180ZeroTrustSupplyChainPillar aggregates Pillar 3: Vault v0.2.0 (TransitEngine + DualPQ + LeaseTreeManager),
// Policy v0.2.0 (EvaluateCedar + DiffCedarPoliciesSymbolic), SBOM v0.2.0 (RFC 9162 TransparencyLog + OpenVEX),
// and Auth v0.14.0 (WebAuthn PRF DEK Vault + RAR-Bound PQ-DPoP + RFC 9470 Step-Up + CAEP + Selective Merkle).
type V180ZeroTrustSupplyChainPillar struct {
	TransitKeyName                  string   `json:"transit_key_name"`
	TransitRotatedVersion           int      `json:"transit_rotated_version"`
	TransitConvergentEqualityOK     bool     `json:"transit_convergent_equality_ok"`
	TransitContextIsolationOK       bool     `json:"transit_context_isolation_ok"`
	TransitRewrapUpgradedToV2OK     bool     `json:"transit_rewrap_upgraded_to_v2_ok"`
	TransitMinVersionTrimRejectedOK bool     `json:"transit_min_version_trim_rejected_ok"`
	TransitDualPQAlgorithm          string   `json:"transit_dual_pq_algorithm"`
	TransitDualPQMLDSASigBytes      int      `json:"transit_dual_pq_mldsa_sig_bytes"`
	TransitDualPQEd25519SigBytes    int      `json:"transit_dual_pq_ed25519_sig_bytes"`
	TransitDualPQVerifiedOK         bool     `json:"transit_dual_pq_verified_ok"`
	TransitDualPQForgeryRejected    bool     `json:"transit_dual_pq_forgery_rejected"`
	LeaseChildTTLClampedToParentOK  bool     `json:"lease_child_ttl_clamped_to_parent_ok"`
	LeaseCascadeRevokedCount        int      `json:"lease_cascade_revoked_count"`
	CedarAuthorizedWireAllowed      bool     `json:"cedar_authorized_wire_allowed"`
	CedarOverLimitWireDenied        bool     `json:"cedar_over_limit_wire_denied"`
	CedarSanctionsForbidOverrodeOK  bool     `json:"cedar_sanctions_forbid_overrode_ok"`
	CedarRefactorEquivalent         bool     `json:"cedar_refactor_equivalent"`
	CedarRefactorNewlyPermitted     uint64   `json:"cedar_refactor_newly_permitted"`
	CedarRefactorROBDDNodes         int      `json:"cedar_refactor_robdd_nodes"`
	CedarEscalationDetectedCount    uint64   `json:"cedar_escalation_detected_count"`
	CedarSymbolicCrossVerified      bool     `json:"cedar_symbolic_cross_verified"`
	TLogTreeSize                    int      `json:"tlog_tree_size"`
	TLogRootHashHex                 string   `json:"tlog_root_hash_hex"`
	TLogInclusionVerified           bool     `json:"tlog_inclusion_verified"`
	TLogConsistencyVerified         bool     `json:"tlog_consistency_verified"`
	TLogCheckpointDualPQVerified    bool     `json:"tlog_checkpoint_dual_pq_verified"`
	VEXAdmitted                     bool     `json:"vex_admitted"`
	VEXVerifiedDocumentID           string   `json:"vex_verified_document_id"`
	VEXFixedCVEs                    []string `json:"vex_fixed_cves"`
	VEXSuppressedCVEs               []string `json:"vex_suppressed_cves"`
	VEXUnattestedBlockedOK          bool     `json:"vex_unattested_blocked_ok"`
	PRFEnvelopeVersion              string   `json:"prf_envelope_version"`
	PRFEpochInitial                 uint64   `json:"prf_epoch_initial"`
	PRFEpochRotated                 uint64   `json:"prf_epoch_rotated"`
	PRFKeySetIDEpoch1               string   `json:"prf_keyset_id_epoch1"`
	PRFKeySetIDEpoch2               string   `json:"prf_keyset_id_epoch2"`
	PRFWrapRotateUnwrapExactOK      bool     `json:"prf_wrap_rotate_unwrap_exact_ok"`
	PRFTamperRejectedOK             bool     `json:"prf_tamper_rejected_ok"`
	RARType                         string   `json:"rar_type"`
	RARCanonicalSHA256              string   `json:"rar_canonical_sha256"`
	RARHolderJKT                    string   `json:"rar_holder_jkt"`
	RARPQTokenSHA256                string   `json:"rar_pq_token_sha256"`
	RARPQDPoPProofSHA256            string   `json:"rar_pq_dpop_proof_sha256"`
	RARTransactionVerifiedOK        bool     `json:"rar_transaction_verified_ok"`
	RARAmountTamperRejectedOK       bool     `json:"rar_amount_tamper_rejected_ok"`
	RARUETRReplayRejectedOK         bool     `json:"rar_uetr_replay_rejected_ok"`
	RFC9470ChallengeStatusCode      int      `json:"rfc9470_challenge_status_code"`
	RFC9470WWWAuthenticate          string   `json:"rfc9470_www_authenticate"`
	CAEPEmittedEventTypes           []string `json:"caep_emitted_event_types"`
	CAEPIngestedVerifiedOK          bool     `json:"caep_ingested_verified_ok"`
	CAEPRevocationEnforcedOK        bool     `json:"caep_revocation_enforced_ok"`
	SelectiveMerkleVCT              string   `json:"selective_merkle_vct"`
	SelectiveMerkleLeafCount        int      `json:"selective_merkle_leaf_count"`
	SelectiveMerkleDisclosedClaims  []string `json:"selective_merkle_disclosed_claims"`
	SelectiveMerkleUndisclosedLeaks int      `json:"selective_merkle_undisclosed_leaks"`
	SelectiveMerkleVerifiedOK       bool     `json:"selective_merkle_verified_ok"`
	SelectiveMerkleTamperRejectedOK bool     `json:"selective_merkle_tamper_rejected_ok"`
}

// V180MechanicalSympathyAndRaptorPillar aggregates Pillar 4: Disruptor v0.2.0 DiamondPipeline,
// STM v0.2.0 TL2 TMap + AlwaysInvariant, and Fountain v0.2.0 SystematicRaptorCodec over GF(256).
type V180MechanicalSympathyAndRaptorPillar struct {
	DiamondRingCapacity            int64            `json:"diamond_ring_capacity"`
	DiamondEventsPublished         int              `json:"diamond_events_published"`
	DiamondJournalCursor           int64            `json:"diamond_journal_cursor"`
	DiamondReplicationCursor       int64            `json:"diamond_replication_cursor"`
	DiamondBusinessCursor          int64            `json:"diamond_business_cursor"`
	DiamondBarrierOrderViolations  int64            `json:"diamond_barrier_order_violations"`
	DiamondJournalChainSHA256      string           `json:"diamond_journal_chain_sha256"`
	DiamondReplicationDigestSHA256 string           `json:"diamond_replication_digest_sha256"`
	DiamondCommittedVolumeMinor    int64            `json:"diamond_committed_volume_minor"`
	STMNostroCurrencies            int              `json:"stm_nostro_currencies"`
	STMClosingBalancesMinor        map[string]int64 `json:"stm_closing_balances_minor"`
	STMConservedTotalMinor         int64            `json:"stm_conserved_total_minor"`
	STMOverdraftRollbackVerified   bool             `json:"stm_overdraft_rollback_verified"`
	STMAlwaysInvariantEnforced     bool             `json:"stm_always_invariant_enforced"`
	RaptorPayloadBytes             int              `json:"raptor_payload_bytes"`
	RaptorSymbolSize               int              `json:"raptor_symbol_size"`
	RaptorSourceSymbolsK           int              `json:"raptor_source_symbols_k"`
	RaptorIntermediateSymbolsL     int              `json:"raptor_intermediate_symbols_l"`
	RaptorPreCodeVerified          bool             `json:"raptor_pre_code_verified"`
	RaptorPacketsTransmitted       int              `json:"raptor_packets_transmitted"`
	RaptorPacketsErased            int              `json:"raptor_packets_erased"`
	RaptorPacketsReceived          int              `json:"raptor_packets_received"`
	RaptorSystematicErasedCount    int              `json:"raptor_systematic_erased_count"`
	RaptorErasureLossPercent       int              `json:"raptor_erasure_loss_percent"`
	RaptorPayloadSHA256            string           `json:"raptor_payload_sha256"`
	RaptorExactBlockRecovered      bool             `json:"raptor_exact_block_recovered"`
}

// V180TreasuryUnificationReport is the canonical v1.8.0 flagship unification report shared identically
// by standalone and MVC modes (`reflect.DeepEqual` equal after normalizing `Mode`).
type V180TreasuryUnificationReport struct {
	Version                     string                                `json:"version"`
	Mode                        string                                `json:"mode"`
	DeskID                      string                                `json:"desk_id"`
	InstitutionBIC              string                                `json:"institution_bic"`
	Request                     V180TreasuryUnificationRequest        `json:"request"`
	BaselNettingAndCamt053      V180BaselNettingAndCamt053Pillar      `json:"basel_netting_and_camt053"`
	LakehouseGraphAndSuccinct   V180LakehouseGraphAndSuccinctPillar   `json:"lakehouse_graph_and_succinct"`
	ZeroTrustAndSupplyChain     V180ZeroTrustSupplyChainPillar        `json:"zero_trust_and_supply_chain"`
	MechanicalSympathyAndRaptor V180MechanicalSympathyAndRaptorPillar `json:"mechanical_sympathy_and_raptor"`
	AllInvariantsVerified       bool                                  `json:"all_invariants_verified"`
	AuditDigestSHA256           string                                `json:"audit_digest_sha256"`
}

// ExecuteV180TreasuryUnification executes all 4 Wave-8 institutional FX Treasury unification pillars
// deterministically on s.
func (s *TreasuryService) ExecuteV180TreasuryUnification(
	ctx context.Context,
	rawReq V180TreasuryUnificationRequest,
) (*V180TreasuryUnificationReport, error) {
	var sqlPath, mode string
	if s != nil {
		sqlPath = s.SQLitePath
		if sqlPath == "" && s.Book != nil {
			sqlPath = s.Book.SQLitePath
		}
		mode = s.Mode
	}
	return executeV180TreasuryUnificationInternal(ctx, sqlPath, mode, rawReq)
}

// ExecuteV180TreasuryUnification executes all 4 Wave-8 institutional FX Treasury unification pillars deterministically.
func ExecuteV180TreasuryUnification(
	ctx context.Context,
	sqlitePath string,
	mode string,
	rawReq V180TreasuryUnificationRequest,
) (*V180TreasuryUnificationReport, error) {
	svc := &TreasuryService{
		SQLitePath: sqlitePath,
		Mode:       mode,
	}
	return svc.ExecuteV180TreasuryUnification(ctx, rawReq)
}

func executeV180TreasuryUnificationInternal(
	ctx context.Context,
	sqlitePath string,
	mode string,
	rawReq V180TreasuryUnificationRequest,
) (*V180TreasuryUnificationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := rawReq.withDefaults()
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "standalone"
	}

	pillar1, err := runV180BaselNettingAndCamt053Pillar(req)
	if err != nil {
		return nil, fmt.Errorf("v1.8.0 basel_netting_and_camt053: %w", err)
	}

	pillar2, err := runV180LakehouseGraphAndSuccinctPillar(ctx, sqlitePath, req, []byte(pillar1.Camt053V10.CanonicalXML), pillar1.Camt053V10.BookedUETRs)
	if err != nil {
		return nil, fmt.Errorf("v1.8.0 lakehouse_graph_and_succinct: %w", err)
	}

	pillar3, err := runV180ZeroTrustSupplyChainPillar(req, pillar1)
	if err != nil {
		return nil, fmt.Errorf("v1.8.0 zero_trust_and_supply_chain: %w", err)
	}

	pillar4, err := runV180MechanicalSympathyAndRaptorPillar(ctx, req, pillar1)
	if err != nil {
		return nil, fmt.Errorf("v1.8.0 mechanical_sympathy_and_raptor: %w", err)
	}

	allOK := pillar1.SACVA != nil &&
		pillar1.SACVA.TotalSACVACapitalMinor > 0 &&
		pillar1.SACVA.DeltaSACVACapitalMinor > 0 &&
		pillar1.SACVA.VegaSACVACapitalMinor > 0 &&
		pillar1.SACVAHedgeSavedMinor > 0 &&
		pillar1.SMAOpRisk != nil &&
		pillar1.SMAOpRisk.BIMinor > 0 &&
		pillar1.SMAOpRisk.BICMinor > 0 &&
		pillar1.SMAOpRisk.LossComponentMinor > 0 &&
		pillar1.SMAOpRisk.ORCMinor > 0 &&
		pillar1.MultilateralNettingPlan.CirculationReport.ComplementarySlacknessVerified &&
		pillar1.MultilateralNettingPlan.CirculationReport.FlowConservationVerified &&
		pillar1.MultilateralNettingPlan.CirculationReport.StrongDualityZeroGapVerified &&
		pillar1.MultilateralNettingPlan.CompressionBps > 0 &&
		pillar1.MultilateralNettingPlan.FundingCostSavedMinor > 0 &&
		pillar1.DirectCirculation.ComplementarySlacknessVerified &&
		pillar1.DirectCirculation.StrongDualityZeroGapVerified &&
		pillar1.Camt053V10.Balanced &&
		pillar1.Camt053V10.ThreeWayReconciled &&
		pillar1.Camt053V10.JournalVerified &&
		pillar1.Camt053V10.UnmatchedCount == 0 &&
		pillar1.Camt053V10.TamperedCLBDRejected &&
		pillar2.MergeAffectedRows == 4 &&
		len(pillar2.MergedPositions) == 3 &&
		pillar2.MorselParityVerified &&
		pillar2.PGQMinFeePath != nil &&
		pillar2.PGQMaxCapacityPath != nil &&
		pillar2.CubeRollupCuboids == 4 &&
		pillar2.CubeFullCuboids == 8 &&
		pillar2.HLLEstimatedDistinct > 0 &&
		pillar2.DDSketchP99SpreadBps >= pillar2.DDSketchP50SpreadBps &&
		pillar2.LateMatSelectedRows > 0 &&
		pillar2.WaveletFMExtractVerified &&
		len(pillar2.WaveletFMLocatedUETROffsets) == len(pillar1.Camt053V10.BookedUETRs) &&
		pillar2.BidiFMExtendUETRMatches == len(pillar1.Camt053V10.BookedUETRs)+pillar1.Camt053V10.IgnoredPendingCount &&
		pillar2.BidiFMOneMismatchHits >= 1 &&
		pillar2.SuccinctRankSelectExactOK &&
		pillar2.LOUDSTopologyVerified &&
		pillar3.TransitConvergentEqualityOK &&
		pillar3.TransitContextIsolationOK &&
		pillar3.TransitRewrapUpgradedToV2OK &&
		pillar3.TransitMinVersionTrimRejectedOK &&
		pillar3.TransitDualPQVerifiedOK &&
		pillar3.TransitDualPQForgeryRejected &&
		pillar3.LeaseChildTTLClampedToParentOK &&
		pillar3.LeaseCascadeRevokedCount == 3 &&
		pillar3.CedarAuthorizedWireAllowed &&
		pillar3.CedarOverLimitWireDenied &&
		pillar3.CedarSanctionsForbidOverrodeOK &&
		pillar3.CedarRefactorEquivalent &&
		pillar3.CedarRefactorNewlyPermitted == 0 &&
		pillar3.CedarEscalationDetectedCount > 0 &&
		pillar3.CedarSymbolicCrossVerified &&
		pillar3.TLogInclusionVerified &&
		pillar3.TLogConsistencyVerified &&
		pillar3.TLogCheckpointDualPQVerified &&
		pillar3.VEXAdmitted &&
		pillar3.VEXUnattestedBlockedOK &&
		pillar3.PRFWrapRotateUnwrapExactOK &&
		pillar3.PRFTamperRejectedOK &&
		pillar3.RARTransactionVerifiedOK &&
		pillar3.RARAmountTamperRejectedOK &&
		pillar3.RARUETRReplayRejectedOK &&
		pillar3.RFC9470ChallengeStatusCode == http.StatusUnauthorized &&
		pillar3.CAEPIngestedVerifiedOK &&
		pillar3.CAEPRevocationEnforcedOK &&
		pillar3.SelectiveMerkleVerifiedOK &&
		pillar3.SelectiveMerkleUndisclosedLeaks == 0 &&
		pillar3.SelectiveMerkleTamperRejectedOK &&
		pillar4.DiamondBarrierOrderViolations == 0 &&
		pillar4.DiamondBusinessCursor == int64(pillar4.DiamondEventsPublished-1) &&
		pillar4.STMAlwaysInvariantEnforced &&
		pillar4.STMOverdraftRollbackVerified &&
		pillar4.RaptorPreCodeVerified &&
		pillar4.RaptorExactBlockRecovered

	rep := &V180TreasuryUnificationReport{
		Version:                     "v1.8.0",
		Mode:                        mode,
		DeskID:                      DeskID,
		InstitutionBIC:              InstitutionBIC,
		Request:                     req,
		BaselNettingAndCamt053:      pillar1,
		LakehouseGraphAndSuccinct:   pillar2,
		ZeroTrustAndSupplyChain:     pillar3,
		MechanicalSympathyAndRaptor: pillar4,
		AllInvariantsVerified:       allOK,
	}

	canonCopy := *rep
	canonCopy.Mode = ""
	canonCopy.AuditDigestSHA256 = ""
	canonBytes, err := json.Marshal(canonCopy)
	if err != nil {
		return nil, fmt.Errorf("marshal canonical v1.8.0 report: %w", err)
	}
	sum := sha256.Sum256(canonBytes)
	rep.AuditDigestSHA256 = hex.EncodeToString(sum[:])

	return rep, nil
}

// ============================================================================
// Pillar 1: Basel III MAR50 SA-CVA + OPE25 SMA OpRisk + Multilateral Netting
//           + ISO 20022 camt.053.001.10 EOD 3-Way Reconciliation
// ============================================================================

func runV180BaselNettingAndCamt053Pillar(req V180TreasuryUnificationRequest) (V180BaselNettingAndCamt053Pillar, error) {
	// 1. Basel III MAR50 SA-CVA across FX + IR + CreditIG + CreditHY (Delta + Vega) with Single-Name & Index CVA Hedges.
	sensitivities := []ledger.SACVASensitivity{
		// FX CVA Delta & Vega buckets
		{SensitivityID: "CVA-FX-EURUSD-D", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD_SPOT", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 62_000_000_00},
		{SensitivityID: "CVA-FX-USDJPY-D", CounterpartyID: "BOTKJPJTXXX", RiskClass: ledger.SACVARiskClassFX, BucketID: "USDJPY", RiskFactor: "USDJPY_SPOT", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 48_000_000_00},
		{SensitivityID: "CVA-FX-GBPUSD-D", CounterpartyID: "BARCGB22XXX", RiskClass: ledger.SACVARiskClassFX, BucketID: "GBPUSD", RiskFactor: "GBPUSD_SPOT", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 31_000_000_00},
		{SensitivityID: "CVA-FX-EURUSD-V", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassFX, BucketID: "EURUSD", RiskFactor: "EURUSD_1Y_VOL", Tenor: "1Y", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 3_400_000_00},
		{SensitivityID: "CVA-FX-USDJPY-V", CounterpartyID: "BOTKJPJTXXX", RiskClass: ledger.SACVARiskClassFX, BucketID: "USDJPY", RiskFactor: "USDJPY_1Y_VOL", Tenor: "1Y", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 2_600_000_00},
		// IR CVA Delta & Vega across USD (2Y, 5Y, 10Y) and EUR (5Y, 10Y)
		{SensitivityID: "CVA-IR-USD-2Y-D", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|2Y", Tenor: "2Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 140_000_000_00},
		{SensitivityID: "CVA-IR-USD-5Y-D", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 210_000_000_00},
		{SensitivityID: "CVA-IR-USD-10Y-D", CounterpartyID: "DEUTDEFFXXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD|10Y", Tenor: "10Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 165_000_000_00},
		{SensitivityID: "CVA-IR-EUR-5Y-D", CounterpartyID: "DEUTDEFFXXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "EUR", RiskFactor: "EUR|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 125_000_000_00},
		{SensitivityID: "CVA-IR-EUR-10Y-D", CounterpartyID: "BARCGB22XXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "EUR", RiskFactor: "EUR|10Y", Tenor: "10Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 90_000_000_00},
		{SensitivityID: "CVA-IR-USD-5Y-V", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassIR, BucketID: "USD", RiskFactor: "USD_SWPTN|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 4_200_000_00},
		// Counterparty Credit Spread IG & HY (Delta + Vega)
		{SensitivityID: "CVA-CR-FIN-CHAS-5Y", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", RiskFactor: "CHASUS33XXX|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 95_000_000_00},
		{SensitivityID: "CVA-CR-FIN-DEUT-5Y", CounterpartyID: "DEUTDEFFXXX", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", RiskFactor: "DEUTDEFFXXX|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 82_000_000_00},
		{SensitivityID: "CVA-CR-CORP-ACME-5Y", CounterpartyID: "ACMECORPUS", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "CORP", RiskFactor: "ACMECORPUS|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 54_000_000_00},
		{SensitivityID: "CVA-CR-HY-EMFX-5Y", CounterpartyID: "EMFXBROKGB", RiskClass: ledger.SACVARiskClassCreditHY, BucketID: "FIN", RiskFactor: "EMFXBROKGB|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginDelta, SensitivityMinor: 28_000_000_00},
		{SensitivityID: "CVA-CR-FIN-VEGA-5Y", CounterpartyID: "CHASUS33XXX", RiskClass: ledger.SACVARiskClassCreditIG, BucketID: "FIN", RiskFactor: "CDS_OPT_FIN|5Y", Tenor: "5Y", MarginType: ledger.SACVAMarginVega, SensitivityMinor: 1_900_000_00},
	}

	hedges := []ledger.SACVAHedgeInstrument{
		{
			HedgeID:          "CVA-HEDGE-SN-CHAS-5Y",
			HedgeType:        "SINGLE_NAME",
			ProxyRelation:    "DIRECT",
			CounterpartyID:   "CHASUS33XXX",
			RiskClass:        ledger.SACVARiskClassCreditIG,
			BucketID:         "FIN",
			RiskFactor:       "CHASUS33XXX|5Y",
			Tenor:            "5Y",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 60_000_000_00,
		},
		{
			HedgeID:          "CVA-HEDGE-SN-DEUT-AFFIL",
			HedgeType:        "SINGLE_NAME",
			ProxyRelation:    "AFFILIATE",
			CounterpartyID:   "DEUTDEFFXXX",
			RiskClass:        ledger.SACVARiskClassCreditIG,
			BucketID:         "FIN",
			RiskFactor:       "DEUTDEFFXXX|5Y",
			Tenor:            "5Y",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 50_000_000_00,
		},
		{
			HedgeID:          "CVA-HEDGE-IDX-ITRAXX-FIN",
			HedgeType:        "INDEX",
			RiskClass:        ledger.SACVARiskClassCreditIG,
			BucketID:         "FIN",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 110_000_000_00,
		},
		{
			HedgeID:          "CVA-HEDGE-FX-EURUSD-FWD",
			HedgeType:        "SINGLE_NAME",
			ProxyRelation:    "DIRECT",
			RiskClass:        ledger.SACVARiskClassFX,
			BucketID:         "EURUSD",
			RiskFactor:       "EURUSD_SPOT",
			MarginType:       ledger.SACVAMarginDelta,
			SensitivityMinor: 35_000_000_00,
		},
	}

	unhedgedRep, err := ledger.ComputeBaselSACVA(ledger.SACVAInput{
		PortfolioID:       req.PortfolioID,
		ReportingCurrency: "USD",
		Sensitivities:     sensitivities,
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("ComputeBaselSACVA(unhedged): %w", err)
	}

	sacvaRep, err := ledger.ComputeBaselSACVA(ledger.SACVAInput{
		PortfolioID:       req.PortfolioID,
		ReportingCurrency: "USD",
		Sensitivities:     sensitivities,
		Hedges:            hedges,
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("ComputeBaselSACVA(hedged): %w", err)
	}

	// 2. Basel III OPE25 SMA Operational Risk (Bucket 2 institution: BI > $1B with 3-year financials & 10-year loss history).
	const usdCents = int64(100)
	smaRep, err := ledger.ComputeBaselSMAOpRisk(ledger.SMAOpRiskInput{
		EntityID:          req.EntityID,
		ReportingCurrency: "USD",
		ThreeYearFinancials: []ledger.SMAAnnualBIFinancials{
			{
				Year:                       2024,
				InterestIncomeMinor:        1_620_000_000 * usdCents,
				InterestExpenseMinor:       780_000_000 * usdCents,
				InterestEarningAssetsMinor: 34_000_000_000 * usdCents, // 2.25% cap = $765M binds against $840M NII
				DividendIncomeMinor:        42_000_000 * usdCents,
				OtherOperatingIncomeMinor:  185_000_000 * usdCents,
				OtherOperatingExpenseMinor: 210_000_000 * usdCents,
				FeeIncomeMinor:             640_000_000 * usdCents,
				FeeExpenseMinor:            290_000_000 * usdCents,
				NetPnLTradingBookMinor:     510_000_000 * usdCents,
				NetPnLBankingBookMinor:     -145_000_000 * usdCents,
			},
			{
				Year:                       2025,
				InterestIncomeMinor:        1_710_000_000 * usdCents,
				InterestExpenseMinor:       810_000_000 * usdCents,
				InterestEarningAssetsMinor: 36_000_000_000 * usdCents, // 2.25% cap = $810M binds against $900M NII
				DividendIncomeMinor:        48_000_000 * usdCents,
				OtherOperatingIncomeMinor:  195_000_000 * usdCents,
				OtherOperatingExpenseMinor: 225_000_000 * usdCents,
				FeeIncomeMinor:             690_000_000 * usdCents,
				FeeExpenseMinor:            305_000_000 * usdCents,
				NetPnLTradingBookMinor:     560_000_000 * usdCents,
				NetPnLBankingBookMinor:     160_000_000 * usdCents,
			},
			{
				Year:                       2026,
				InterestIncomeMinor:        1_790_000_000 * usdCents,
				InterestExpenseMinor:       845_000_000 * usdCents,
				InterestEarningAssetsMinor: 38_000_000_000 * usdCents, // 2.25% cap = $855M binds against $945M NII
				DividendIncomeMinor:        54_000_000 * usdCents,
				OtherOperatingIncomeMinor:  210_000_000 * usdCents,
				OtherOperatingExpenseMinor: 235_000_000 * usdCents,
				FeeIncomeMinor:             735_000_000 * usdCents,
				FeeExpenseMinor:            320_000_000 * usdCents,
				NetPnLTradingBookMinor:     605_000_000 * usdCents,
				NetPnLBankingBookMinor:     175_000_000 * usdCents,
			},
		},
		AnnualHistoricalLossesMinor: []int64{
			22_000_000 * usdCents,
			19_500_000 * usdCents,
			28_000_000 * usdCents,
			17_000_000 * usdCents,
			24_500_000 * usdCents,
			21_000_000 * usdCents,
			31_000_000 * usdCents,
			18_500_000 * usdCents,
			23_000_000 * usdCents,
			20_500_000 * usdCents,
		},
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("ComputeBaselSMAOpRisk: %w", err)
	}

	// 3. Goldberg-Tarjan Cost-Scaling Multilateral FX Netting & Direct Circulation Optimality.
	obligations := []mincostflow.NettingObligation{
		{ObligationID: "OBL-01", From: InstitutionBIC, To: "CHASUS33XXX", AmountMinor: 42_000_000_00},
		{ObligationID: "OBL-02", From: "CHASUS33XXX", To: "DEUTDEFFXXX", AmountMinor: 38_000_000_00},
		{ObligationID: "OBL-03", From: "DEUTDEFFXXX", To: InstitutionBIC, AmountMinor: 34_000_000_00},
		{ObligationID: "OBL-04", From: InstitutionBIC, To: "BARCGB22XXX", AmountMinor: 26_000_000_00},
		{ObligationID: "OBL-05", From: "BARCGB22XXX", To: "BOTKJPJTXXX", AmountMinor: 29_000_000_00},
		{ObligationID: "OBL-06", From: "BOTKJPJTXXX", To: InstitutionBIC, AmountMinor: 24_000_000_00},
		{ObligationID: "OBL-07", From: "DEUTDEFFXXX", To: "BARCGB22XXX", AmountMinor: 15_000_000_00},
		{ObligationID: "OBL-08", From: "BOTKJPJTXXX", To: "CHASUS33XXX", AmountMinor: 12_000_000_00},
	}
	corridors := []mincostflow.CreditLineCorridor{
		{CorridorID: "CSA-LINE-RAWG-CHAS", From: InstitutionBIC, To: "CHASUS33XXX", CapacityMinor: 15_000_000_00, FundingCostBps: 4, Collateralized: true},
		{CorridorID: "CSA-LINE-CHAS-DEUT", From: "CHASUS33XXX", To: "DEUTDEFFXXX", CapacityMinor: 15_000_000_00, FundingCostBps: 5, Collateralized: true},
		{CorridorID: "CSA-LINE-BARC-BOTK", From: "BARCGB22XXX", To: "BOTKJPJTXXX", CapacityMinor: 12_000_000_00, FundingCostBps: 4, Collateralized: true},
		{CorridorID: "CSA-LINE-BOTK-CHAS", From: "BOTKJPJTXXX", To: "CHASUS33XXX", CapacityMinor: 10_000_000_00, FundingCostBps: 5, Collateralized: true},
	}
	nettingPlan, err := mincostflow.OptimizeMultilateralNettingFlow(obligations, corridors, req.NostroFundingCostBps)
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("OptimizeMultilateralNettingFlow: %w", err)
	}

	directCirc, err := mincostflow.SolveCostScalingCirculation(mincostflow.CostScalingConfig{
		NumNodes: 4,
		Supplies: []int64{20_000_000_00, 5_000_000_00, -15_000_000_00, -10_000_000_00},
		Arcs: []mincostflow.CostScalingArc{
			{From: 0, To: 1, Lower: 2_000_000_00, Upper: 16_000_000_00, Cost: 3},
			{From: 0, To: 2, Lower: 0, Upper: 14_000_000_00, Cost: 9},
			{From: 1, To: 2, Lower: 0, Upper: 18_000_000_00, Cost: 4},
			{From: 1, To: 3, Lower: 0, Upper: 12_000_000_00, Cost: 5},
			{From: 2, To: 3, Lower: 0, Upper: 10_000_000_00, Cost: 2},
		},
		Alpha: 2,
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("SolveCostScalingCirculation: %w", err)
	}

	// 4. ISO 20022 camt.053.001.10 End-of-Day Statement & 3-Way Reconciliation with CRC32C FileJournal.
	jrnlDir, err := os.MkdirTemp("", "rawgo-v180-camt053-jrnl-*")
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("mktemp journal dir: %w", err)
	}
	defer os.RemoveAll(jrnlDir)

	jrnlPath := filepath.Join(jrnlDir, "v180_eod_nostro.jrnl")
	jrnl, err := ledger.OpenFileJournal(jrnlPath)
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("OpenFileJournal: %w", err)
	}
	defer func() { _ = jrnl.Close() }()

	eng := ledger.NewEngine()
	eng.AttachJournal(jrnl)
	for _, sp := range []ledger.AccountSpec{
		{ID: "nostro:usd:fedwire", Name: "USD Fedwire Nostro Clearing", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "equity:capital:usd", Name: "FX Treasury Tier-1 Capital", Type: ledger.AccountEquity, Currency: "USD"},
		{ID: "clearing:cls:usd", Name: "CLS PvP Settlement Clearing", Type: ledger.AccountLiability, Currency: "USD"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("RegisterAccount(%s): %w", sp.ID, err)
		}
	}

	fromTime := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	toTime := time.Date(2026, 11, 15, 23, 59, 59, 0, time.UTC)
	stmtCreTime := time.Date(2026, 11, 16, 0, 5, 0, 0, time.UTC)

	// Prior-day EOD opening balance before statement window.
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-V180-OPEN-NOSTRO",
		Description: "Prior EOD USD Nostro Opening Reserve",
		Timestamp:   fromTime.Add(-2 * time.Hour),
		Postings: []ledger.Posting{
			{AccountID: "nostro:usd:fedwire", Type: ledger.EntryDebit, AmountCents: req.Camt053OpeningUSDMinor, Currency: "USD"},
			{AccountID: "equity:capital:usd", Type: ledger.EntryCredit, AmountCents: req.Camt053OpeningUSDMinor, Currency: "USD"},
		},
	}); err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("CommitTransaction(open): %w", err)
	}

	uetrInPvP := ledger.DeterministicUETR("v180-camt053-cls-pvp-in|" + req.PortfolioID)
	uetrOutNet := ledger.DeterministicUETR("v180-camt053-mcf-net-out|" + req.PortfolioID)
	uetrInCover := ledger.DeterministicUETR("v180-camt053-cove-in|" + req.PortfolioID)

	inPvPMinor := int64(18_500_000_00)
	outNetMinor := nettingPlan.SurvivingSettlementMinor
	if outNetMinor <= 0 || outNetMinor >= req.Camt053OpeningUSDMinor+inPvPMinor {
		outNetMinor = 12_000_000_00
	}
	inCoverMinor := int64(9_250_000_00)

	bookedMovements := []struct {
		txID   string
		extRef string
		e2eID  string
		uetr   string
		amt    int64
		isCrdt bool
		ts     time.Time
		desc   string
		dbBIC  string
		cdBIC  string
	}{
		{
			txID:   "TX-V180-CLS-IN-01",
			extRef: uetrInPvP,
			e2eID:  "E2E-V180-CLS-IN-01",
			uetr:   uetrInPvP,
			amt:    inPvPMinor,
			isCrdt: true,
			ts:     fromTime.Add(9 * time.Hour),
			desc:   "CLS Atomic PvP USD Inbound Tranche",
			dbBIC:  "DEUTDEFFXXX",
			cdBIC:  InstitutionBIC,
		},
		{
			txID:   "TX-V180-MCF-OUT-02",
			extRef: uetrOutNet,
			e2eID:  "E2E-V180-MCF-OUT-02",
			uetr:   uetrOutNet,
			amt:    outNetMinor,
			isCrdt: false,
			ts:     fromTime.Add(14 * time.Hour),
			desc:   "Multilateral Netting Surviving Settlement Pay-Out",
			dbBIC:  InstitutionBIC,
			cdBIC:  "CHASUS33XXX",
		},
		{
			txID:   "TX-V180-COVE-IN-03",
			extRef: "E2E-V180-COVE-IN-03",
			e2eID:  "E2E-V180-COVE-IN-03",
			uetr:   uetrInCover,
			amt:    inCoverMinor,
			isCrdt: true,
			ts:     fromTime.Add(17 * time.Hour),
			desc:   "Correspondent FI Cover Settlement Receipt",
			dbBIC:  "BARCGB22XXX",
			cdBIC:  InstitutionBIC,
		},
	}

	camtEntries := make([]ledger.Camt053V10Entry, 0, 4)
	bookedUETRs := []string{uetrInPvP, uetrOutNet, uetrInCover}
	for idx, mv := range bookedMovements {
		var postings []ledger.Posting
		ind := "CRDT"
		bkTx := "PMNT-RCDT-ESCT"
		if mv.isCrdt {
			postings = []ledger.Posting{
				{AccountID: "nostro:usd:fedwire", Type: ledger.EntryDebit, AmountCents: mv.amt, Currency: "USD"},
				{AccountID: "clearing:cls:usd", Type: ledger.EntryCredit, AmountCents: mv.amt, Currency: "USD"},
			}
		} else {
			ind = "DBIT"
			bkTx = "PMNT-ICDT-ESCT"
			postings = []ledger.Posting{
				{AccountID: "clearing:cls:usd", Type: ledger.EntryDebit, AmountCents: mv.amt, Currency: "USD"},
				{AccountID: "nostro:usd:fedwire", Type: ledger.EntryCredit, AmountCents: mv.amt, Currency: "USD"},
			}
		}
		if _, err := eng.CommitTransaction(ledger.Transaction{
			TxID:        mv.txID,
			ExternalRef: mv.extRef,
			Description: mv.desc,
			Timestamp:   mv.ts,
			Postings:    postings,
		}); err != nil {
			return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("CommitTransaction(%s): %w", mv.txID, err)
		}
		camtEntries = append(camtEntries, ledger.Camt053V10Entry{
			EntryRef:         fmt.Sprintf("NTRY-V180-%02d", idx+1),
			Currency:         "USD",
			AmountMinor:      mv.amt,
			CreditDebitInd:   ind,
			Status:           "BOOK",
			BookingDate:      mv.ts,
			ValueDate:        mv.ts,
			AcctSvcrRef:      fmt.Sprintf("SVCR-V180-%02d", idx+1),
			BankTxCode:       bkTx,
			InstructionID:    fmt.Sprintf("INSTR-V180-%02d", idx+1),
			EndToEndID:       mv.e2eID,
			TxID:             mv.txID,
			UETR:             mv.uetr,
			DebtorName:       "G10 Clearing Counterparty",
			CreditorName:     InstitutionName,
			DebtorAgentBIC:   mv.dbBIC,
			CreditorAgentBIC: mv.cdBIC,
			RemittanceInfo:   mv.desc,
		})
	}
	// Append 1 intraday PDNG hold entry (excluded from booked OPBD->CLBD conservation, tracked in IgnoredPendingCount).
	camtEntries = append(camtEntries, ledger.Camt053V10Entry{
		EntryRef:       "NTRY-V180-PDNG-04",
		Currency:       "USD",
		AmountMinor:    1_250_000_00,
		CreditDebitInd: "DBIT",
		Status:         "PDNG",
		BookingDate:    fromTime.Add(20 * time.Hour),
		ValueDate:      fromTime.Add(20 * time.Hour),
		BankTxCode:     "PMNT-ICDT-ESCT",
		EndToEndID:     "E2E-V180-PDNG-04",
		RemittanceInfo: "Intraday CLS Asian-Window Hold",
	})

	closingExpected := req.Camt053OpeningUSDMinor + inPvPMinor - outNetMinor + inCoverMinor
	itavMinor := closingExpected - 1_250_000_00

	builtStmt, err := ledger.BuildCamt053V10Statement(ledger.Camt053V10StatementSpec{
		MessageID:                   "MSG-CAMT053V10-" + req.PortfolioID,
		CreationDateTime:            stmtCreTime,
		StatementID:                 "STMT-V180-USD-EOD",
		ElectronicSeqNumber:         180,
		AccountIBAN:                 "DE89370400440532013000",
		AccountName:                 "RawGo USD Nostro Clearing Account",
		Currency:                    "USD",
		ServicerBIC:                 "CHASUS33XXX",
		FromDateTime:                fromTime,
		ToDateTime:                  toTime,
		StatementDate:               toTime,
		OpeningBalanceSignedMinor:   req.Camt053OpeningUSDMinor,
		ClosingBalanceSignedMinor:   &closingExpected,
		InterimAvailableSignedMinor: &itavMinor,
		Entries:                     camtEntries,
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("BuildCamt053V10Statement: %w", err)
	}

	rawXML, err := ledger.MarshalCamt053V10XML(builtStmt)
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("MarshalCamt053V10XML: %w", err)
	}
	parsedStmt, err := ledger.ParseCamt053V10XML(rawXML)
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("ParseCamt053V10XML: %w", err)
	}

	// Verify 1-cent CLBD tamper is strictly rejected by ParseCamt053V10XML.
	clbdFormatted, _ := ledger.FormatMinorAmount(parsedStmt.ClosingBalance.AmountMinor, "USD")
	clbdTamperedStr, _ := ledger.FormatMinorAmount(parsedStmt.ClosingBalance.AmountMinor+1, "USD")
	tamperedXML := bytes.Replace(rawXML, []byte(clbdFormatted), []byte(clbdTamperedStr), 1)
	_, tamperErr := ledger.ParseCamt053V10XML(tamperedXML)

	reconRep, err := ledger.ReconcileCamt053V10Statement(ledger.Camt053V10ReconcileRequest{
		Engine:    eng,
		Journal:   jrnl,
		AccountID: "nostro:usd:fedwire",
		From:      fromTime,
		To:        toTime,
		RawXML:    rawXML,
	})
	if err != nil {
		return V180BaselNettingAndCamt053Pillar{}, fmt.Errorf("ReconcileCamt053V10Statement: %w", err)
	}

	xmlSHA := sha256.Sum256(rawXML)
	unmatchedTotal := len(reconRep.UnmatchedExternal) + len(reconRep.UnmatchedInternal) + len(reconRep.AmountMismatch)

	return V180BaselNettingAndCamt053Pillar{
		SACVA:                     sacvaRep,
		UnhedgedSACVACapitalMinor: unhedgedRep.TotalSACVACapitalMinor,
		SACVAHedgeSavedMinor:      unhedgedRep.TotalSACVACapitalMinor - sacvaRep.TotalSACVACapitalMinor,
		SMAOpRisk:                 smaRep,
		MultilateralNettingPlan:   nettingPlan,
		DirectCirculation:         directCirc,
		Camt053V10: V180Camt053EODReport{
			Namespace:             parsedStmt.Namespace,
			MessageID:             parsedStmt.MessageID,
			StatementID:           parsedStmt.StatementID,
			AccountIBAN:           parsedStmt.AccountIBAN,
			ServicerBIC:           parsedStmt.ServicerBIC,
			Currency:              parsedStmt.Currency,
			OpeningBalanceMinor:   parsedStmt.OpeningBalance.SignedAmountMinor,
			ClosingBalanceMinor:   parsedStmt.ClosingBalance.SignedAmountMinor,
			InterimAvailableMinor: itavMinor,
			TotalCreditsMinor:     parsedStmt.TotalCreditsMinor,
			TotalDebitsMinor:      parsedStmt.TotalDebitsMinor,
			BookedUETRs:           bookedUETRs,
			CanonicalXMLBytes:     len(rawXML),
			CanonicalXMLSHA256:    hex.EncodeToString(xmlSHA[:]),
			CanonicalXML:          string(rawXML),
			Balanced:              reconRep.ClosingBalanceParityOK && reconRep.ReconciliationBridgeZeroOK && parsedStmt.ConservationVerified,
			ThreeWayReconciled:    reconRep.ThreeWayReconciled,
			JournalVerified:       reconRep.JournalVerified,
			JournalFrameCount:     reconRep.JournalFrameCount,
			MatchedCount:          len(reconRep.Matched),
			UnmatchedCount:        unmatchedTotal,
			IgnoredPendingCount:   reconRep.IgnoredPendingCount,
			ReconcileAuditHashHex: reconRep.AuditHashHex,
			TamperedCLBDRejected:  errors.Is(tamperErr, ledger.ErrInvalidCamt053V10),
		},
	}, nil
}

// ============================================================================
// Pillar 2: SQLite v0.15.0 (MERGE INTO + Morsel Parallel Agg + SQL/PGQ MATCH)
//           + OLAP v0.2.0 + FM-Index v0.2.0 + Succinct v0.2.0
// ============================================================================

func seedSQLiteV0150OnEngine(ctx context.Context, eng *sqlite.Engine, isFileBacked bool) error {
	if isFileBacked {
		_, _ = eng.Exec(ctx, `PRAGMA journal_mode = WAL`)
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS fx_desk_positions_v180 (
			position_id TEXT PRIMARY KEY,
			desk TEXT NOT NULL,
			corridor TEXT NOT NULL,
			net_exposure_minor INTEGER NOT NULL,
			spread_bps INTEGER NOT NULL,
			status TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fx_intraday_deltas_v180 (
			position_id TEXT PRIMARY KEY,
			desk TEXT NOT NULL,
			corridor TEXT NOT NULL,
			delta_minor INTEGER NOT NULL,
			spread_bps INTEGER NOT NULL,
			retire_flag INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fx_morsel_ticks_v180 (
			tick_seq INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			notional_minor INTEGER NOT NULL,
			spread_bps INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fx_correspondent_nodes_v180 (
			bic TEXT PRIMARY KEY,
			hub_region TEXT NOT NULL,
			active INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS fx_correspondent_edges_v180 (
			edge_id INTEGER PRIMARY KEY,
			src_bic TEXT NOT NULL,
			dst_bic TEXT NOT NULL,
			capacity_minor INTEGER NOT NULL,
			fee_bps INTEGER NOT NULL
		)`,
		`DELETE FROM fx_desk_positions_v180`,
		`DELETE FROM fx_intraday_deltas_v180`,
		`DELETE FROM fx_morsel_ticks_v180`,
		`DELETE FROM fx_correspondent_nodes_v180`,
		`DELETE FROM fx_correspondent_edges_v180`,
		// Pre-MERGE intraday desk positions (4 rows: 1 will UPDATE, 1 will DELETE via retire_flag=1, 1 untouched, 1 STALE_INTRADAY deleted via NOT MATCHED BY SOURCE)
		`INSERT INTO fx_desk_positions_v180 VALUES ('POS-EURUSD-SPOT', 'G10-SPOT', 'EUR/USD', 1200000000, 11, 'OPEN')`,
		`INSERT INTO fx_desk_positions_v180 VALUES ('POS-GBPUSD-SPOT', 'G10-SPOT', 'GBP/USD', 650000000, 14, 'OPEN')`,
		`INSERT INTO fx_desk_positions_v180 VALUES ('POS-AUDUSD-FWD',  'G10-FWD',  'AUD/USD', 420000000, 19, 'STALE_INTRADAY')`,
		`INSERT INTO fx_desk_positions_v180 VALUES ('POS-USDCAD-SPOT', 'G10-SPOT', 'USD/CAD', 310000000, 13, 'HEDGED_HOLD')`,
		// Intraday deltas source relation (1 UPDATE on EUR/USD, 1 retire DELETE on GBP/USD, 1 INSERT on USD/JPY)
		`INSERT INTO fx_intraday_deltas_v180 VALUES ('POS-EURUSD-SPOT', 'G10-SPOT', 'EUR/USD', 350000000, 10, 0)`,
		`INSERT INTO fx_intraday_deltas_v180 VALUES ('POS-GBPUSD-SPOT', 'G10-SPOT', 'GBP/USD', -650000000, 14, 1)`,
		`INSERT INTO fx_intraday_deltas_v180 VALUES ('POS-USDJPY-SWAP', 'G10-SWAP', 'USD/JPY', 900000000, 9,  0)`,
		// Correspondent settlement graph vertices & directed fee/capacity edges (including cyclic Nostro feedback edge)
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('RAWGUS33XXX', 'US-NY',   1)`,
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('CHASUS33XXX', 'US-NY',   1)`,
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('DEUTDEFFXXX', 'EU-FRA',  1)`,
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('BARCGB22XXX', 'UK-LON',  1)`,
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('HSBCHKHHXXX', 'AP-HKG',  1)`,
		`INSERT INTO fx_correspondent_nodes_v180 VALUES ('BOTKJPJTXXX', 'AP-TYO',  1)`,
		// Direct high-capacity urgent rail (1 hop, capacity $95M, fee 14 bps)
		`INSERT INTO fx_correspondent_edges_v180 VALUES (1, 'RAWGUS33XXX', 'BOTKJPJTXXX', 9500000000, 14)`,
		// Lowest-fee 3-hop CLS/correspondent chain RAWG -> DEUT (2 bps, $60M) -> HSBCHKHH (2 bps, $55M) -> BOTK (2 bps, $55M) = 6 bps total!
		`INSERT INTO fx_correspondent_edges_v180 VALUES (2, 'RAWGUS33XXX', 'DEUTDEFFXXX', 6000000000, 2)`,
		`INSERT INTO fx_correspondent_edges_v180 VALUES (3, 'DEUTDEFFXXX', 'HSBCHKHHXXX', 5500000000, 2)`,
		`INSERT INTO fx_correspondent_edges_v180 VALUES (4, 'HSBCHKHHXXX', 'BOTKJPJTXXX', 5500000000, 2)`,
		// Medium-fee widest multi-hop chain RAWG -> CHAS (3 bps, $110M) -> BARC (3 bps, $105M) -> BOTK (3 bps, $105M) = 9 bps, capacity $105M!
		`INSERT INTO fx_correspondent_edges_v180 VALUES (5, 'RAWGUS33XXX', 'CHASUS33XXX', 11000000000, 3)`,
		`INSERT INTO fx_correspondent_edges_v180 VALUES (6, 'CHASUS33XXX', 'BARCGB22XXX', 10500000000, 3)`,
		`INSERT INTO fx_correspondent_edges_v180 VALUES (7, 'BARCGB22XXX', 'BOTKJPJTXXX', 10500000000, 3)`,
		// Directed cycle edges DEUT -> RAWG and BARC -> CHAS to exercise PGQ cycle pruning
		`INSERT INTO fx_correspondent_edges_v180 VALUES (8, 'DEUTDEFFXXX', 'RAWGUS33XXX', 4000000000, 2)`,
		`INSERT INTO fx_correspondent_edges_v180 VALUES (9, 'BARCGB22XXX', 'CHASUS33XXX', 4500000000, 2)`,
	}
	for _, q := range stmts {
		if _, err := eng.Exec(ctx, q); err != nil {
			return fmt.Errorf("seed v0.15.0 table (%s): %w", q, err)
		}
	}

	// Deterministically populate 64 morsel blotter ticks across 4 G10 corridors (16 per corridor).
	corridors := [4]string{"EUR/USD", "GBP/USD", "USD/CAD", "USD/JPY"}
	for seq := 1; seq <= 64; seq++ {
		cor := corridors[(seq-1)%4]
		notional := int64(25_000_000 + (seq%9)*5_000_000)
		spread := int64(8 + (seq%7)*2)
		q := fmt.Sprintf(
			`INSERT INTO fx_morsel_ticks_v180 (tick_seq, corridor, notional_minor, spread_bps) VALUES (%d, '%s', %d, %d)`,
			seq, cor, notional, spread,
		)
		if _, err := eng.Exec(ctx, q); err != nil {
			return fmt.Errorf("insert morsel tick %d: %w", seq, err)
		}
	}
	return nil
}

func runV180LakehouseGraphAndSuccinctPillar(
	ctx context.Context,
	sqlitePath string,
	_ V180TreasuryUnificationRequest,
	camt053XML []byte,
	bookedUETRs []string,
) (V180LakehouseGraphAndSuccinctPillar, error) {
	v180SQLiteSeedMu.Lock()
	defer v180SQLiteSeedMu.Unlock()

	isFileBacked := sqlitePath != "" && sqlitePath != ":memory:"
	if isFileBacked {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("mkdir sqlite v0.15.0 dir: %w", err)
		}
	}
	openPath := sqlitePath
	if strings.TrimSpace(openPath) == "" {
		openPath = ":memory:"
	}
	eng, err := sqlite.OpenEngine(openPath)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("open sqlite v0.15.0: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if err := seedSQLiteV0150OnEngine(ctx, eng, isFileBacked); err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, err
	}

	mergeSQL := `MERGE INTO fx_desk_positions_v180 AS p
		USING fx_intraday_deltas_v180 AS d
		ON p.position_id = d.position_id
		WHEN MATCHED AND d.retire_flag = 1 THEN
			DELETE
		WHEN MATCHED THEN
			UPDATE SET net_exposure_minor = p.net_exposure_minor + d.delta_minor,
			           spread_bps = d.spread_bps,
			           status = 'MERGED_ACTIVE'
		WHEN NOT MATCHED THEN
			INSERT (position_id, desk, corridor, net_exposure_minor, spread_bps, status)
			VALUES (d.position_id, d.desk, d.corridor, d.delta_minor, d.spread_bps, 'MERGED_NEW')
		WHEN NOT MATCHED BY SOURCE AND p.status = 'STALE_INTRADAY' THEN
			DELETE`

	var mergeExplainStep string
	expQR, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+mergeSQL)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("EXPLAIN QUERY PLAN MERGE INTO: %w", err)
	}
	for _, row := range expQR.Rows {
		if len(row) >= 4 {
			detail := row[3].AsString()
			if strings.Contains(detail, "MERGE INTO") {
				mergeExplainStep = detail
				break
			}
		}
	}

	mergeRes, err := eng.Exec(ctx, mergeSQL)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("exec MERGE INTO: %w", err)
	}

	posQR, err := eng.Query(ctx, `SELECT position_id, desk, corridor, net_exposure_minor, spread_bps, status FROM fx_desk_positions_v180 ORDER BY position_id ASC`)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("query merged positions: %w", err)
	}
	mergedPositions := make([]V180MergedDeskPosition, 0, len(posQR.Rows))
	for _, r := range posQR.Rows {
		mergedPositions = append(mergedPositions, V180MergedDeskPosition{
			PositionID:       r[0].AsString(),
			Desk:             r[1].AsString(),
			Corridor:         r[2].AsString(),
			NetExposureMinor: r[3].Int64(),
			SpreadBps:        r[4].Int64(),
			Status:           r[5].AsString(),
		})
	}

	morselRes, err := sqlite.ExecuteMorselParallelScanAgg(
		ctx,
		eng,
		sqlite.MorselParallelConfig{
			Table:        "fx_morsel_ticks_v180",
			GroupColumns: []string{"corridor"},
			MorselSize:   16,
			Workers:      4,
		},
		[]sqlite.MorselAggSpec{
			{Op: "COUNT", Column: "*", Alias: "deal_count"},
			{Op: "SUM", Column: "notional_minor", Alias: "sum_notional_minor"},
			{Op: "MIN", Column: "spread_bps", Alias: "min_spread_bps"},
			{Op: "MAX", Column: "spread_bps", Alias: "max_spread_bps"},
		},
	)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("ExecuteMorselParallelScanAgg: %w", err)
	}
	morselGroups := make([]V180MorselCorridorSummary, 0, len(morselRes.Rows))
	for _, r := range morselRes.Rows {
		morselGroups = append(morselGroups, V180MorselCorridorSummary{
			Corridor:         r[0].AsString(),
			DealCount:        r[1].Int64(),
			SumNotionalMinor: r[2].Int64(),
			MinSpreadBps:     r[3].Int64(),
			MaxSpreadBps:     r[4].Int64(),
		})
	}

	pgqRep, err := sqlite.ExecuteGraphPathMatch(
		ctx,
		eng,
		sqlite.GraphEdgeSpec{
			VertexTable:    "fx_correspondent_nodes_v180",
			VertexIDColumn: "bic",
			VertexWhere:    "active = 1",
			EdgeTable:      "fx_correspondent_edges_v180",
			EdgeIDColumn:   "edge_id",
			SrcColumn:      "src_bic",
			DstColumn:      "dst_bic",
			AmountColumn:   "capacity_minor",
			FeeBpsColumn:   "fee_bps",
		},
		sqlite.GraphPathQuery{
			SrcVertex:          InstitutionBIC,
			DstVertex:          "BOTKJPJTXXX",
			MinHops:            1,
			MaxHops:            4,
			MinBottleneckMinor: 20_000_000_00,
			MaxTotalFeeBps:     25,
			HasMaxTotalFeeBps:  true,
		},
	)
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("ExecuteGraphPathMatch: %w", err)
	}

	if isFileBacked {
		if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("wal_checkpoint v0.15.0: %w", err)
		}
	}

	// 2. OLAP v0.2.0: DataCube (ROLLUP & CUBE), HLLSketch + DDSketch, and Late-Materialized SelectionVector Scan.
	cubeRows := []olap.Row{
		{"deal_id": "DL-01", "desk": "G10-SPOT", "corridor": "EUR/USD", "rail": "CLS", "notional_usd": 12_500_000.0, "spread_bps": 9.5, "audit_payload": "CLS-MAIN-LD4-01"},
		{"deal_id": "DL-02", "desk": "G10-SPOT", "corridor": "EUR/USD", "rail": "CLS", "notional_usd": 18_000_000.0, "spread_bps": 10.2, "audit_payload": "CLS-MAIN-LD4-02"},
		{"deal_id": "DL-03", "desk": "G10-SPOT", "corridor": "USD/JPY", "rail": "CLS", "notional_usd": 15_000_000.0, "spread_bps": 11.0, "audit_payload": "CLS-MAIN-TY3-03"},
		{"deal_id": "DL-04", "desk": "G10-SWAP", "corridor": "EUR/USD", "rail": "RTGS", "notional_usd": 22_000_000.0, "spread_bps": 13.5, "audit_payload": "TARGET2-FRA-04"},
		{"deal_id": "DL-05", "desk": "G10-SWAP", "corridor": "GBP/USD", "rail": "RTGS", "notional_usd": 14_500_000.0, "spread_bps": 14.8, "audit_payload": "CHAPS-LON-05"},
		{"deal_id": "DL-06", "desk": "G10-FWD", "corridor": "USD/JPY", "rail": "BILAT", "notional_usd": 6_000_000.0, "spread_bps": 18.4, "audit_payload": "BOJNET-TYO-06"},
	}

	rollupCube, err := olap.BuildDataCube(cubeRows, olap.DataCubeSpec{
		Dimensions:    []string{"desk", "corridor", "rail"},
		MeasureColumn: "notional_usd",
		Mode:          olap.CubeRollup,
	})
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("BuildDataCube(ROLLUP): %w", err)
	}
	fullCube, err := olap.BuildDataCube(cubeRows, olap.DataCubeSpec{
		Dimensions:      []string{"desk", "corridor", "rail"},
		MeasureColumn:   "notional_usd",
		Mode:            olap.CubeFull,
		MinSupportCount: 2,
	})
	if err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("BuildDataCube(CUBE): %w", err)
	}
	var grandTotalUSD float64
	for _, cell := range rollupCube.Cells {
		if len(cell.ActiveDims) == 0 {
			grandTotalUSD = cell.Sum
			break
		}
	}

	hllNY := olap.NewHLLSketch(12)
	hllLDN := olap.NewHLLSketch(12)
	exactDistinct := 320
	for i := 0; i < exactDistinct; i++ {
		uetrTag := fmt.Sprintf("UETR-G10-SETTLE-%04d", i)
		if i < 200 {
			hllNY.AddString(uetrTag)
		}
		if i >= 120 { // 80 overlapping UETRs across NY and LDN desks
			hllLDN.AddString(uetrTag)
		}
	}
	if err := hllNY.Merge(hllLDN); err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("HLLSketch.Merge: %w", err)
	}

	ddNY := olap.NewDDSketch(0.01)
	ddLDN := olap.NewDDSketch(0.01)
	for i := 1; i <= 120; i++ {
		spreadBps := 6.0 + float64(i)*0.25
		if i%2 == 0 {
			ddNY.Add(spreadBps)
		} else {
			ddLDN.Add(spreadBps)
		}
	}
	if err := ddNY.Merge(ddLDN); err != nil {
		return V180LakehouseGraphAndSuccinctPillar{}, fmt.Errorf("DDSketch.Merge: %w", err)
	}
	p50 := math.Round(ddNY.Quantile(0.50)*10000) / 10000
	p95 := math.Round(ddNY.Quantile(0.95)*10000) / 10000
	p99 := math.Round(ddNY.Quantile(0.99)*10000) / 10000

	vb := olap.NewVectorBatch(cubeRows)
	lateScan := olap.FilterVectorBatchLateMaterialized(
		vb,
		[]olap.Predicate{
			{Column: "corridor", Op: "=", Value: "EUR/USD"},
			{Column: "notional_usd", Op: ">=", Value: 15_000_000.0},
		},
		[]string{"deal_id", "notional_usd"},
	)

	// 3. FM-Index v0.2.0 (WaveletFMIndex & BidirectionalFMIndex) over camt.053.001.10 XML statement.
	wfm := fmindex.BuildWaveletFMIndex(camt053XML, 8)
	locatedOffsets := make([]int, 0, len(bookedUETRs))
	extractOK := len(bookedUETRs) > 0
	for _, u := range bookedUETRs {
		offs := wfm.Locate([]byte(u))
		if len(offs) != 1 {
			extractOK = false
			continue
		}
		locatedOffsets = append(locatedOffsets, offs[0])
		extracted := wfm.Extract(offs[0], len(u))
		if !bytes.Equal(extracted, []byte(u)) {
			extractOK = false
		}
	}
	sort.Ints(locatedOffsets)

	bfm := fmindex.BuildBidirectionalFMIndex(camt053XML, 8)
	iv := bfm.FullInterval()
	coreTag := []byte("UETR")
	ivOK := true
	for i := 0; i < len(coreTag); i++ {
		iv, ivOK = bfm.ExtendRight(iv, coreTag[i])
		if !ivOK {
			break
		}
	}
	if ivOK {
		iv, ivOK = bfm.ExtendLeft(iv, '<')
	}
	if ivOK {
		iv, _ = bfm.ExtendRight(iv, '>')
	}
	// Bounded 1-mismatch search for mutated tag "<CdtDbtInX>" matching all "<CdtDbtInd>" tags in camt.053.001.10!
	kMismatchHits := bfm.SearchKBoundedMismatches([]byte("<CdtDbtInX>"), 1)

	// 4. Succinct v0.2.0: CompactRankSelect over XML '<' tag positions, SuccinctRMQ over intraday buffer series,
	//    and LOUDSNavigator over the 9-node camt.053.001.10 DOM hierarchy.
	tagBits := make([]bool, len(camt053XML))
	var expectedTagPositions []int
	for i, b := range camt053XML {
		if b == '<' {
			tagBits[i] = true
			expectedTagPositions = append(expectedTagPositions, i)
		}
	}
	crs := succinct.NewCompactRankSelect(tagBits)
	rankSelectOK := crs.OnesCount() == len(expectedTagPositions) && crs.OnesCount() > 0
	for k, pos := range expectedTagPositions {
		if crs.Select1(k) != pos || crs.Rank1(pos) != k {
			rankSelectOK = false
			break
		}
	}

	intradayBuffers := []int64{
		50_000_000_00,
		68_500_000_00,
		41_200_000_00,
		29_750_000_00, // minimum intraday liquidity trough at index 3
		46_500_000_00,
		55_750_000_00,
	}
	rmq := succinct.BuildSuccinctRMQ(intradayBuffers)
	minIdx := rmq.RangeMinIndex(0, len(intradayBuffers)-1)
	var minVal int64
	if minIdx >= 0 && minIdx < len(intradayBuffers) {
		minVal = intradayBuffers[minIdx]
	}

	// 9-node BFS tree of camt.053.001.10:
	// 0: Document -> [1: BkToCstmrStmt]
	// 1: BkToCstmrStmt -> [2: GrpHdr, 3: Stmt]
	// 2: GrpHdr -> []
	// 3: Stmt -> [4: Acct, 5: Bal_OPBD, 6: Bal_CLBD, 7: Ntry_1, 8: Ntry_2]
	louds := succinct.BuildLOUDSNavigator([][]int{
		{1},
		{2, 3},
		{},
		{4, 5, 6, 7, 8},
		{},
		{},
		{},
		{},
		{},
	})
	loudsOK := louds.NodeCount == 9 &&
		louds.BitLen() == 19 &&
		louds.Degree(3) == 5 &&
		louds.FirstChild(3) == 4 &&
		louds.LastChild(3) == 8 &&
		louds.Parent(7) == 3 &&
		louds.SubtreeSize(3) == 6 &&
		louds.LCA(7, 8) == 3 &&
		louds.LCA(2, 8) == 1

	return V180LakehouseGraphAndSuccinctPillar{
		MergeExplainStep:               mergeExplainStep,
		MergeAffectedRows:              mergeRes.RowsAffected,
		MergedPositions:                mergedPositions,
		MorselGroupCount:               morselRes.GroupCount,
		MorselRowsScanned:              morselRes.RowsScanned,
		MorselCount:                    morselRes.MorselCount,
		MorselWorkersUsed:              morselRes.WorkersUsed,
		MorselParityVerified:           morselRes.ParityVerified,
		MorselGroups:                   morselGroups,
		PGQVerticesLoaded:              pgqRep.VerticesLoaded,
		PGQEdgesLoaded:                 pgqRep.EdgesLoaded,
		PGQMatchCount:                  len(pgqRep.Matches),
		PGQCyclesPruned:                pgqRep.CyclesPruned,
		PGQMinFeePath:                  pgqRep.MinFeePath,
		PGQMaxCapacityPath:             pgqRep.MaxBottleneckPath,
		CubeRollupCuboids:              rollupCube.CuboidCount,
		CubeRollupCells:                len(rollupCube.Cells),
		CubeFullCuboids:                fullCube.CuboidCount,
		CubeFullCells:                  len(fullCube.Cells),
		CubeFullPrunedCells:            fullCube.PrunedCells,
		CubeGrandTotalUSD:              grandTotalUSD,
		HLLPrecision:                   hllNY.Precision(),
		HLLExactDistinct:               exactDistinct,
		HLLEstimatedDistinct:           hllNY.Estimate(),
		DDSketchCount:                  ddNY.Count(),
		DDSketchP50SpreadBps:           p50,
		DDSketchP95SpreadBps:           p95,
		DDSketchP99SpreadBps:           p99,
		LateMatInputRows:               lateScan.InputRows,
		LateMatSelectedRows:            lateScan.SelectedRows,
		LateMatPredicateCellsEvaluated: lateScan.PredicateCellsEvaluated,
		LateMatPayloadCellsMaterialize: lateScan.PayloadCellsMaterialized,
		WaveletFMTextLen:               wfm.TextLen(),
		WaveletFMAlphabetSize:          wfm.AlphabetSize(),
		WaveletFMByteSize:              wfm.ByteSize(),
		WaveletFMLocatedUETROffsets:    locatedOffsets,
		WaveletFMExtractVerified:       extractOK,
		BidiFMExtendUETRMatches:        iv.Size(),
		BidiFMOneMismatchHits:          len(kMismatchHits),
		SuccinctBitLen:                 crs.BitLen(),
		SuccinctOnesCount:              crs.OnesCount(),
		SuccinctRankSelectExactOK:      rankSelectOK,
		SuccinctRMQMinBufferIdx:        minIdx,
		SuccinctRMQMinBufferMinor:      minVal,
		LOUDSNodeCount:                 louds.NodeCount,
		LOUDSBitLen:                    louds.BitLen(),
		LOUDSStmtSubtreeSize:           louds.SubtreeSize(3),
		LOUDSEntriesLCA:                louds.LCA(7, 8),
		LOUDSTopologyVerified:          loudsOK,
	}, nil
}

// ============================================================================
// Pillar 3: HSM Transit Vault + Symbolic Cedar ABAC Diff + RFC 9162 TLog/VEX
//           + Auth v0.14.0 (WebAuthn PRF / RAR-DPoP / RFC 9470 / CAEP / Merkle)
// ============================================================================

func deriveDeterministicSeed64(label string) []byte {
	h1 := sha256.Sum256([]byte("rawgo.fx.v180.seed.part1|" + label))
	h2 := sha256.Sum256([]byte("rawgo.fx.v180.seed.part2|" + label))
	out := make([]byte, 64)
	copy(out[:32], h1[:])
	copy(out[32:], h2[:])
	return out
}

func runV180ZeroTrustSupplyChainPillar(
	req V180TreasuryUnificationRequest,
	pillar1 V180BaselNettingAndCamt053Pillar,
) (V180ZeroTrustSupplyChainPillar, error) {
	settlementPlaintext := []byte(fmt.Sprintf(
		"WIRE|%s|STMT=%s|CLBD=%d|DIGEST=%s",
		req.PortfolioID,
		pillar1.Camt053V10.StatementID,
		pillar1.Camt053V10.ClosingBalanceMinor,
		pillar1.Camt053V10.CanonicalXMLSHA256,
	))
	transitCtx := []byte("desk=" + DeskID + "|bic=" + InstitutionBIC)
	otherCtx := []byte("desk=OTHER-DESK|bic=" + InstitutionBIC)

	// 1. Vault v0.2.0: TransitEngine (EncryptConvergent, RotateTransitKey, RewrapCiphertext, SignTransitDualPQ) + LeaseTreeManager.
	transit := vault.NewTransitEngine()
	const transitKeyName = "fx-treasury-wire-kek-v180"
	if _, err := transit.CreateTransitKey(transitKeyName, true); err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("CreateTransitKey: %w", err)
	}
	ctV1A, err := transit.EncryptConvergent(transitKeyName, settlementPlaintext, transitCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EncryptConvergent(A): %w", err)
	}
	ctV1B, err := transit.EncryptConvergent(transitKeyName, settlementPlaintext, transitCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EncryptConvergent(B): %w", err)
	}
	ctOtherCtx, err := transit.EncryptConvergent(transitKeyName, settlementPlaintext, otherCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EncryptConvergent(otherCtx): %w", err)
	}
	rotInfo, err := transit.RotateTransitKey(transitKeyName)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("RotateTransitKey: %w", err)
	}
	ctV2, err := transit.RewrapCiphertext(transitKeyName, ctV1A, transitCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("RewrapCiphertext: %w", err)
	}
	if err := transit.SetMinDecryptionVersion(transitKeyName, 2); err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("SetMinDecryptionVersion: %w", err)
	}
	_, v1TrimErr := transit.DecryptTransit(transitKeyName, ctV1A, transitCtx)
	decV2, err := transit.DecryptTransit(transitKeyName, ctV2, transitCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DecryptTransit(v2): %w", err)
	}

	dualSig, err := transit.SignTransitDualPQ(transitKeyName, settlementPlaintext, transitCtx)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("SignTransitDualPQ: %w", err)
	}
	dualVerifyErr := transit.VerifyTransitDualPQ(transitKeyName, settlementPlaintext, transitCtx, dualSig)
	forgedSig := dualSig
	forgedEd := append([]byte(nil), dualSig.Ed25519Sig...)
	forgedEd[0] ^= 0xff
	forgedSig.Ed25519Sig = forgedEd
	dualForgeryErr := transit.VerifyTransitDualPQ(transitKeyName, settlementPlaintext, transitCtx, forgedSig)

	leaseMgr := vault.NewLeaseTreeManager()
	parentLease, err := leaseMgr.IssueHierarchicalLease("treasury/nostro/usd", "", 30*time.Minute, map[string]string{"desk": DeskID})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("IssueHierarchicalLease(parent): %w", err)
	}
	childLease, err := leaseMgr.IssueHierarchicalLease("treasury/nostro/usd/dealer-elena", parentLease.LeaseID, 2*time.Hour, map[string]string{"role": "chief_dealer"})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("IssueHierarchicalLease(child): %w", err)
	}
	grandChildLease, err := leaseMgr.IssueHierarchicalLease("treasury/nostro/usd/dealer-elena/wire-01", childLease.LeaseID, 15*time.Minute, map[string]string{"rail": "FEDWIRE"})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("IssueHierarchicalLease(grandchild): %w", err)
	}
	childClampedOK := !childLease.ExpiresAt.After(parentLease.ExpiresAt)
	revokedIDs, err := leaseMgr.RevokeLeasePrefix("treasury/nostro/usd")
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("RevokeLeasePrefix: %w", err)
	}
	nowCheck := time.Now().UTC()
	cascadeRevokedOK := len(revokedIDs) == 3 &&
		!leaseMgr.IsLeaseActive(parentLease.LeaseID, nowCheck) &&
		!leaseMgr.IsLeaseActive(childLease.LeaseID, nowCheck) &&
		!leaseMgr.IsLeaseActive(grandChildLease.LeaseID, nowCheck)
	revokedCnt := 0
	if cascadeRevokedOK {
		revokedCnt = len(revokedIDs)
	}

	// 2. Policy v0.2.0: Cedar Entity-Hierarchy ABAC & Symbolic ROBDD Equivalence / Privilege-Escalation Verification.
	seniorGroupUID := policy.NewCedarUID("DeskGroup", "g10-senior-dealers")
	elenaUID := policy.NewCedarUID("Dealer", "elena.vance")
	juniorUID := policy.NewCedarUID("Dealer", "junior.associate")
	approveWireAct := policy.NewCedarUID("Action", "ApproveWire")
	usdNostroRes := policy.NewCedarUID("NostroAccount", "usd-fedwire")

	cedarEntities := []policy.CedarEntity{
		{UID: seniorGroupUID},
		{UID: elenaUID, Parents: []policy.CedarEntityUID{seniorGroupUID}, Attributes: map[string]any{"desk": DeskID}},
		{UID: juniorUID, Attributes: map[string]any{"desk": DeskID}},
		{UID: approveWireAct},
		{UID: usdNostroRes, Attributes: map[string]any{"currency": "USD", "frozen": false}},
	}

	baselinePolicies := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-senior-dealer-within-limit",
				Effect:      policy.CedarPermit,
				PrincipalIn: &seniorGroupUID,
				ActionEq:    &approveWireAct,
				ResourceEq:  &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "amount_minor", Op: "<=", Value: req.TraderWireLimitUSDMinor},
					{Target: "context", Attribute: "mfa_verified", Op: "==", Value: true},
				},
			},
			{
				ID:         "forbid-sanctions-hit",
				Effect:     policy.CedarForbid,
				ActionEq:   &approveWireAct,
				ResourceEq: &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "sanctions_hit", Op: "==", Value: true},
				},
			},
		},
	}

	// Refactored policy set: expresses `mfa_verified == false` as an `unless` clause + explicit `has mfa_verified` guard,
	// preserving 100% identical boolean semantics across all principals, actions, resources, and context partitions!
	refactoredPolicies := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:         "forbid-sanctions-hit-v2",
				Effect:     policy.CedarForbid,
				ActionEq:   &approveWireAct,
				ResourceEq: &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "sanctions_hit", Op: "==", Value: true},
				},
			},
			{
				ID:          "permit-senior-dealer-refactored",
				Effect:      policy.CedarPermit,
				PrincipalIn: &seniorGroupUID,
				ActionEq:    &approveWireAct,
				ResourceEq:  &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "mfa_verified", Op: "==", Value: true},
					{Target: "context", Attribute: "amount_minor", Op: "<=", Value: req.TraderWireLimitUSDMinor},
				},
				Unless: []policy.CedarCondition{
					{Target: "context", Attribute: "sanctions_hit", Op: "==", Value: true},
				},
			},
		},
	}

	// Candidate misconfigured policy dropping the MFA check (must be caught by symbolic ROBDD diff!).
	escalatedCandidate := policy.CedarPolicySet{
		Policies: []policy.CedarPolicy{
			{
				ID:          "permit-senior-dealer-missing-mfa",
				Effect:      policy.CedarPermit,
				PrincipalIn: &seniorGroupUID,
				ActionEq:    &approveWireAct,
				ResourceEq:  &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "amount_minor", Op: "<=", Value: req.TraderWireLimitUSDMinor},
				},
			},
			{
				ID:         "forbid-sanctions-hit",
				Effect:     policy.CedarForbid,
				ActionEq:   &approveWireAct,
				ResourceEq: &usdNostroRes,
				When: []policy.CedarCondition{
					{Target: "context", Attribute: "sanctions_hit", Op: "==", Value: true},
				},
			},
		},
	}

	validWireMinor := req.TraderWireLimitUSDMinor - 5_000_000_00
	if validWireMinor <= 0 {
		validWireMinor = req.TraderWireLimitUSDMinor
	}
	decAllow := policy.EvaluateCedar(baselinePolicies, cedarEntities, policy.CedarRequest{
		Principal: elenaUID,
		Action:    approveWireAct,
		Resource:  usdNostroRes,
		Context: map[string]any{
			"amount_minor":  validWireMinor,
			"mfa_verified":  true,
			"sanctions_hit": false,
		},
	})
	decOverLimit := policy.EvaluateCedar(baselinePolicies, cedarEntities, policy.CedarRequest{
		Principal: elenaUID,
		Action:    approveWireAct,
		Resource:  usdNostroRes,
		Context: map[string]any{
			"amount_minor":  req.TraderWireLimitUSDMinor + 1_000_00,
			"mfa_verified":  true,
			"sanctions_hit": false,
		},
	})
	decSanctions := policy.EvaluateCedar(baselinePolicies, cedarEntities, policy.CedarRequest{
		Principal: elenaUID,
		Action:    approveWireAct,
		Resource:  usdNostroRes,
		Context: map[string]any{
			"amount_minor":  validWireMinor,
			"mfa_verified":  true,
			"sanctions_hit": true,
		},
	})

	diffEquiv, err := policy.DiffCedarPoliciesSymbolic(baselinePolicies, refactoredPolicies, cedarEntities)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DiffCedarPoliciesSymbolic(equiv): %w", err)
	}
	diffEsc, err := policy.DiffCedarPoliciesSymbolic(baselinePolicies, escalatedCandidate, cedarEntities)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DiffCedarPoliciesSymbolic(escalation): %w", err)
	}

	// 3. SBOM v0.2.0: RFC 9162 Merkle TransparencyLog + Hybrid PQ DSSE OpenVEX Release Gate.
	tlog := sbom.NewTransparencyLog("rawgo.fx.treasury.settlement.tlog/v180")
	leafIdx0, _, _, _ := tlog.AppendArtifact([]byte(pillar1.Camt053V10.CanonicalXML))
	_, _, size2, root2 := tlog.AppendArtifact([]byte("SACVA|" + pillar1.SACVA.AuditHashHex))
	_, _, _, _ = tlog.AppendArtifact([]byte("SMA|" + pillar1.SMAOpRisk.AuditHashHex))
	_, _, size4, root4 := tlog.AppendArtifact([]byte(fmt.Sprintf("MCF|saved=%d|comp=%d", pillar1.MultilateralNettingPlan.FundingCostSavedMinor, pillar1.MultilateralNettingPlan.CompressionBps)))

	incProof, err := tlog.ProveInclusion(leafIdx0, size4)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("ProveInclusion: %w", err)
	}
	incOK := sbom.VerifyInclusionProof(incProof, root4)

	consProof, err := tlog.ProveConsistency(size2, size4)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("ProveConsistency: %w", err)
	}
	consOK := sbom.VerifyConsistencyProof(consProof, root2, root4)

	sbomSeed := deriveDeterministicSeed64("v180-sbom-vex-dual-pq")
	sbomMLPriv, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), sbomSeed[:32])
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("mldsa.NewPrivateKey: %w", err)
	}
	sbomEdPriv := ed25519.NewKeyFromSeed(sbomSeed[32:64])
	sbomEdPub := sbomEdPriv.Public().(ed25519.PublicKey)

	ckpt, err := tlog.SignCheckpoint("fx-tlog-pq-1", sbomEdPriv, sbomMLPriv)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("SignCheckpoint: %w", err)
	}
	ckptOK := sbom.VerifyCheckpoint(ckpt, sbomEdPub, sbomMLPriv.PublicKey()) == nil

	fixedNow := time.Date(2026, 11, 16, 0, 10, 0, 0, time.UTC)
	vexDoc := sbom.VEXDocument{
		Context:   sbom.OpenVEXNamespaceV020,
		ID:        "https://treasury.rawgo.local/vex/fx-treasury-v180",
		Author:    InstitutionName,
		Version:   1,
		Timestamp: fixedNow,
		Statements: []sbom.VEXStatement{
			{
				VulnerabilityID: "CVE-2026-4101",
				Products:        []string{"pkg:golang/rawgo/examples/global-fx-treasury@v1.8.0"},
				Status:          sbom.VEXFixed,
				Timestamp:       fixedNow,
			},
			{
				VulnerabilityID: "CVE-2026-4102",
				Products:        []string{"pkg:golang/rawgo/examples/global-fx-treasury@v1.8.0"},
				Status:          sbom.VEXNotAffected,
				Justification:   sbom.VEXVulnerableCodeNotPresent,
				ImpactStatement: "100% pure-Go zero-third-party-dependency implementation does not link external C library.",
				Timestamp:       fixedNow,
			},
		},
	}
	vexBytes, err := json.Marshal(vexDoc)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("marshal VEXDocument: %w", err)
	}
	vexEnv, err := sbom.SignDSSEHybridMLDSA65(sbom.OpenVEXMediaType, vexBytes, "fx-sec-vex-key", sbomMLPriv, sbomEdPriv)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("SignDSSEHybridMLDSA65: %w", err)
	}
	vexPolicy := sbom.VEXAdmissionPolicy{
		TrustedMLDSAPublicKey:   sbomMLPriv.PublicKey(),
		TrustedEd25519PublicKey: sbomEdPub,
		TargetProducts:          []string{"pkg:golang/rawgo/examples/global-fx-treasury@v1.8.0"},
	}
	vexVerdict, err := sbom.EvaluateVEXReleaseGate(vexPolicy, []string{"CVE-2026-4101", "CVE-2026-4102"}, vexEnv)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EvaluateVEXReleaseGate: %w", err)
	}
	_, vexBlockErr := sbom.EvaluateVEXReleaseGate(vexPolicy, []string{"CVE-2026-4101", "CVE-2026-9999"}, vexEnv)

	// 4. Auth v0.14.0: WebAuthn Level 3 PRF DEK Wrap/Rotate/Unwrap, RAR-Bound PQ Token + PQ-DPoP + RFC 9470 Step-Up,
	//    CAEPStreamEngine (EmitCAEPEvent + IngestSignedCAEPEvent), and Selective-Disclosure Salted Merkle Credentials.
	prfFirst := sha256.Sum256([]byte("fido2-passkey-prf-first|elena.vance|" + req.PortfolioID))
	prfSecond := sha256.Sum256([]byte("fido2-passkey-prf-second|elena.vance|" + req.PortfolioID))
	vaultDEK := sha256.Sum256([]byte("nostro-signing-vault-dek-32b|" + req.PortfolioID))

	prfKS1, err := auth.DeriveWebAuthnPRFVaultKeySet("treasury.rawgo.local", "cred_elena_yubikey_bio_01", prfFirst[:], prfSecond[:], 1)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DeriveWebAuthnPRFVaultKeySet(1): %w", err)
	}
	prfKS2, err := auth.DeriveWebAuthnPRFVaultKeySet("treasury.rawgo.local", "cred_elena_yubikey_bio_01", prfFirst[:], prfSecond[:], 2)
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DeriveWebAuthnPRFVaultKeySet(2): %w", err)
	}
	wrappedE1, err := auth.WrapDEKWithWebAuthnPRF(prfKS1, "vault:g10:nostro:usd", vaultDEK[:])
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("WrapDEKWithWebAuthnPRF: %w", err)
	}
	wrappedE2, err := auth.RotateWebAuthnPRFEnvelope(prfKS1, prfKS2, wrappedE1, "vault:g10:nostro:usd")
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("RotateWebAuthnPRFEnvelope: %w", err)
	}
	unwrappedDEK, err := auth.UnwrapDEKWithWebAuthnPRF(prfKS2, wrappedE2, "vault:g10:nostro:usd")
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("UnwrapDEKWithWebAuthnPRF: %w", err)
	}
	tamperedPRF := wrappedE2.Clone()
	tamperedPRF.Commitment[0] ^= 0xaa
	_, prfTamperErr := auth.UnwrapDEKWithWebAuthnPRF(prfKS2, tamperedPRF, "vault:g10:nostro:usd")

	issuerKP, err := auth.DeriveCompositePQKeyPair(deriveDeterministicSeed64("v180-auth-issuer-mldsa65-ed25519"))
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DeriveCompositePQKeyPair(issuer): %w", err)
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(deriveDeterministicSeed64("v180-auth-holder-mldsa65-ed25519"))
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DeriveCompositePQKeyPair(holder): %w", err)
	}

	rarUETR := pillar1.Camt053V10.BookedUETRs[1]
	txDetail := auth.FinancialRARTxDetail{
		Type:                  auth.RARTypeFXSettlement,
		InstructedAmountMinor: validWireMinor,
		Currency:              "USD",
		CreditorBIC:           "CHASUS33XXX",
		UETR:                  rarUETR,
		Locations:             []string{"https://treasury.rawgo.local/api/treasury/v180-unification"},
		Actions:               []string{"settle", "nostro_debit"},
	}

	rarBundle, err := auth.IssueRARBoundPQToken(issuerKP, auth.RARBoundTokenIssueOptions{
		Issuer:        "https://treasury.rawgo.local",
		Subject:       "elena.vance",
		Audience:      "https://treasury.rawgo.local/api/treasury",
		ClientID:      "cls-fx-dealer-workstation",
		Scope:         "openid fx:settle",
		ACR:           "urn:rawgo:acr:fido2-prf-aal3",
		AuthTime:      fixedNow.Add(-30 * time.Second),
		IssuedAt:      fixedNow,
		ExpiresAt:     fixedNow.Add(5 * time.Minute),
		JWTID:         "at_rar_v180_" + req.PortfolioID,
		SessionID:     "sess-elena-v180-01",
		HolderKey:     holderKP,
		TxDetails:     []auth.FinancialRARTxDetail{txDetail},
		Deterministic: true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("IssueRARBoundPQToken: %w", err)
	}

	dpopProof, err := auth.CreateRARBoundPQDPoPProof(holderKP, auth.RARBoundPQDPoPOptions{
		Method:        http.MethodPost,
		TargetURI:     "https://treasury.rawgo.local/api/treasury/v180-unification",
		AccessToken:   rarBundle.AccessToken,
		TxDetails:     []auth.FinancialRARTxDetail{txDetail},
		JWTID:         "dpop_rar_v180_" + req.PortfolioID,
		IssuedAt:      fixedNow,
		Deterministic: true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("CreateRARBoundPQDPoPProof: %w", err)
	}
	rarBundle.DPoPProof = dpopProof

	stepUpPol := auth.StepUpPolicy{
		Realm:             "fx-treasury-v180",
		RequiredACRValues: []string{"urn:rawgo:acr:fido2-prf-aal3"},
		MaxAge:            5 * time.Minute,
		Scope:             "openid fx:settle",
		Now:               func() time.Time { return fixedNow },
	}
	rarReplay := auth.NewDPoPReplayCache(256)
	verifiedRARTx, err := auth.VerifyRARBoundPQTransaction(*rarBundle, auth.RARBoundTransactionVerifyOptions{
		IssuerPublicKey:      issuerKP,
		ExpectedIssuer:       "https://treasury.rawgo.local",
		ExpectedAudience:     "https://treasury.rawgo.local/api/treasury",
		ExpectedMethod:       http.MethodPost,
		ExpectedHTU:          "https://treasury.rawgo.local/api/treasury/v180-unification",
		ReplayCache:          rarReplay,
		EnforceUETRSingleUse: true,
		StepUpPolicy:         &stepUpPol,
		Now:                  func() time.Time { return fixedNow },
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("VerifyRARBoundPQTransaction: %w", err)
	}

	// Verify 1-cent transaction tampering is rejected by constant-time JCS RAR hash binding!
	tamperedBundle := rarBundle.Clone()
	tamperedTx := txDetail
	tamperedTx.InstructedAmountMinor += 1
	tamperedBundle.TxDetails = []auth.FinancialRARTxDetail{tamperedTx}
	tamperedBundle.AuthorizationDetails = nil
	_, rarTamperErr := auth.VerifyRARBoundPQTransaction(tamperedBundle, auth.RARBoundTransactionVerifyOptions{
		IssuerPublicKey:  issuerKP,
		ExpectedIssuer:   "https://treasury.rawgo.local",
		ExpectedAudience: "https://treasury.rawgo.local/api/treasury",
		ExpectedMethod:   http.MethodPost,
		ExpectedHTU:      "https://treasury.rawgo.local/api/treasury/v180-unification",
		ReplayCache:      auth.NewDPoPReplayCache(64),
		Now:              func() time.Time { return fixedNow },
	})

	// Verify UETR single-use replay rejection against rarReplay using a fresh DPoP JTI!
	replayDPoP, err := auth.CreateRARBoundPQDPoPProof(holderKP, auth.RARBoundPQDPoPOptions{
		Method:        http.MethodPost,
		TargetURI:     "https://treasury.rawgo.local/api/treasury/v180-unification",
		AccessToken:   rarBundle.AccessToken,
		TxDetails:     []auth.FinancialRARTxDetail{txDetail},
		JWTID:         "dpop_rar_v180_replay_" + req.PortfolioID,
		IssuedAt:      fixedNow,
		Deterministic: true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("CreateRARBoundPQDPoPProof(replay): %w", err)
	}
	replayBundle := rarBundle.Clone()
	replayBundle.DPoPProof = replayDPoP
	_, uetrReplayErr := auth.VerifyRARBoundPQTransaction(replayBundle, auth.RARBoundTransactionVerifyOptions{
		IssuerPublicKey:      issuerKP,
		ExpectedIssuer:       "https://treasury.rawgo.local",
		ExpectedAudience:     "https://treasury.rawgo.local/api/treasury",
		ExpectedMethod:       http.MethodPost,
		ExpectedHTU:          "https://treasury.rawgo.local/api/treasury/v180-unification",
		ReplayCache:          rarReplay,
		EnforceUETRSingleUse: true,
		StepUpPolicy:         &stepUpPol,
		Now:                  func() time.Time { return fixedNow },
	})

	// Evaluate RFC 9470 Step-Up Challenge when dealer presents low-assurance aal1 session.
	stepUpDecision, stepUpErr := auth.EvaluateRFC9470StepUpPolicy(stepUpPol, "urn:rawgo:acr:password-aal1", fixedNow.Add(-2*time.Minute))
	if !errors.Is(stepUpErr, auth.ErrInsufficientUserAuthentication) || stepUpDecision == nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("expected ErrInsufficientUserAuthentication from EvaluateRFC9470StepUpPolicy, got %v", stepUpErr)
	}

	// OpenID Shared Signals CAEP 1.0 Stream Engine: emit PQ-signed SETs and ingest into verifier engine.
	caepEmitter, err := auth.NewCAEPStreamEngine(auth.CAEPStreamEngineConfig{
		Issuer:         "https://treasury.rawgo.local",
		Audience:       []string{"https://treasury.rawgo.local/api/treasury"},
		SigningKeyPair: issuerKP,
		Now:            func() time.Time { return fixedNow },
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("NewCAEPStreamEngine(emitter): %w", err)
	}
	caepVerifier, err := auth.NewCAEPStreamEngine(auth.CAEPStreamEngineConfig{
		Issuer:         "https://treasury.rawgo.local",
		Audience:       []string{"https://treasury.rawgo.local/api/treasury"},
		SigningKeyPair: issuerKP,
		Now:            func() time.Time { return fixedNow },
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("NewCAEPStreamEngine(verifier): %w", err)
	}

	evAssurance, err := auth.EmitCAEPEvent(caepEmitter, auth.CAEPEventInput{
		EventType:      auth.CAEPEventTypeAssuranceLevelChange,
		Subject:        "elena.vance",
		SessionID:      "sess-elena-v180-01",
		CurrentACR:     "urn:rawgo:acr:password-aal1",
		PreviousACR:    "urn:rawgo:acr:fido2-prf-aal3",
		EventTimestamp: fixedNow.Add(5 * time.Second),
		Deterministic:  true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EmitCAEPEvent(assurance): %w", err)
	}
	evRevoke, err := auth.EmitCAEPEvent(caepEmitter, auth.CAEPEventInput{
		EventType:        auth.CAEPEventTypeSessionRevoked,
		Subject:          "elena.vance",
		SessionID:        "sess-elena-v180-01",
		Reason:           "End-of-shift hardware passkey lock",
		InitiatingEntity: "admin",
		EventTimestamp:   fixedNow.Add(10 * time.Second),
		Deterministic:    true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("EmitCAEPEvent(revoke): %w", err)
	}
	ingested1, err1 := caepVerifier.IngestSignedCAEPEvent(evAssurance.SET, issuerKP.PublicKey())
	ingested2, err2 := caepVerifier.IngestSignedCAEPEvent(evRevoke.SET, issuerKP.PublicKey())
	postureDec, postureErr := auth.EvaluateSessionZeroTrustPosture(caepVerifier, auth.SessionZeroTrustContext{
		Issuer:        "https://treasury.rawgo.local",
		Subject:       "elena.vance",
		SessionID:     "sess-elena-v180-01",
		TokenIssuedAt: fixedNow,
		TokenACR:      "urn:rawgo:acr:fido2-prf-aal3",
		AuthTime:      fixedNow.Add(-30 * time.Second),
		Now:           fixedNow.Add(15 * time.Second),
	})

	// Post-Quantum Selective-Disclosure Salted Merkle Credential (`vc+merkle-pq+jwt` + `kb+merkle-pq+jwt`).
	merkleCred, err := auth.IssueSelectiveMerkleCredential(issuerKP, auth.SelectiveMerkleIssueOptions{
		CredentialID: "vc_fx_dealer_v180_elena",
		Issuer:       "https://treasury.rawgo.local",
		Subject:      "elena.vance",
		VCT:          "urn:rawgo:vc:fx-chief-dealer:v180",
		Claims: map[string]any{
			"dealer_id":          "FX-DEALER-0077",
			"desk":               DeskID,
			"clearance_tier":     "G10_CHIEF_DEALER",
			"max_wire_usd_minor": req.TraderWireLimitUSDMinor,
			"home_lei":           "549300RAWGOFXTREAS80",
		},
		DecoyLeaves:   2,
		HolderKey:     holderKP,
		IssuedAt:      fixedNow,
		ExpiresAt:     fixedNow.Add(24 * time.Hour),
		Deterministic: true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("IssueSelectiveMerkleCredential: %w", err)
	}

	disclosedNames := []string{"desk", "max_wire_usd_minor"}
	merklePres, err := auth.DeriveSelectiveMerklePresentation(merkleCred, disclosedNames, auth.SelectivePresentationOptions{
		HolderKeyPair: holderKP,
		Audience:      "https://treasury.rawgo.local/api/treasury",
		Nonce:         "nonce-merkle-v180-" + req.PortfolioID,
		IssuedAt:      fixedNow,
		Deterministic: true,
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("DeriveSelectiveMerklePresentation: %w", err)
	}

	presJSON, _ := json.Marshal(merklePres)
	undisclosedLeaks := 0
	for _, secretStr := range []string{"FX-DEALER-0077", "G10_CHIEF_DEALER", "549300RAWGOFXTREAS80", "home_lei", "dealer_id"} {
		if bytes.Contains(presJSON, []byte(secretStr)) {
			undisclosedLeaks++
		}
	}

	verifiedMerkle, err := auth.VerifySelectiveMerklePresentation(merklePres, issuerKP, auth.SelectiveVerifyOptions{
		ExpectedIssuer:       "https://treasury.rawgo.local",
		ExpectedVCT:          "urn:rawgo:vc:fx-chief-dealer:v180",
		ExpectedAudience:     "https://treasury.rawgo.local/api/treasury",
		ExpectedNonce:        "nonce-merkle-v180-" + req.PortfolioID,
		RequireHolderBinding: true,
		RequiredClaims:       disclosedNames,
		ReplayCache:          auth.NewDPoPReplayCache(64),
		Now:                  func() time.Time { return fixedNow },
	})
	if err != nil {
		return V180ZeroTrustSupplyChainPillar{}, fmt.Errorf("VerifySelectiveMerklePresentation: %w", err)
	}

	tamperedPres := *merklePres
	tamperedLeaves := append([]auth.SelectiveDisclosedLeaf(nil), merklePres.DisclosedLeaves...)
	tamperedLeaves[0].Value = "TAMPERED-DESK"
	tamperedPres.DisclosedLeaves = tamperedLeaves
	_, merkleTamperErr := auth.VerifySelectiveMerklePresentation(&tamperedPres, issuerKP, auth.SelectiveVerifyOptions{
		ExpectedIssuer:       "https://treasury.rawgo.local",
		ExpectedVCT:          "urn:rawgo:vc:fx-chief-dealer:v180",
		ExpectedAudience:     "https://treasury.rawgo.local/api/treasury",
		ExpectedNonce:        "nonce-merkle-v180-" + req.PortfolioID,
		RequireHolderBinding: true,
		ReplayCache:          auth.NewDPoPReplayCache(64),
		Now:                  func() time.Time { return fixedNow },
	})

	tokSHA := sha256.Sum256([]byte(rarBundle.AccessToken))
	dpopSHA := sha256.Sum256([]byte(rarBundle.DPoPProof))

	return V180ZeroTrustSupplyChainPillar{
		TransitKeyName:                  transitKeyName,
		TransitRotatedVersion:           rotInfo.LatestVersion,
		TransitConvergentEqualityOK:     ctV1A == ctV1B && strings.HasPrefix(ctV1A, "vault:v1:"),
		TransitContextIsolationOK:       ctV1A != ctOtherCtx,
		TransitRewrapUpgradedToV2OK:     strings.HasPrefix(ctV2, "vault:v2:") && bytes.Equal(decV2, settlementPlaintext),
		TransitMinVersionTrimRejectedOK: errors.Is(v1TrimErr, vault.ErrKeyVersionTrimmed),
		TransitDualPQAlgorithm:          dualSig.Algorithm,
		TransitDualPQMLDSASigBytes:      len(dualSig.MLDSA65Sig),
		TransitDualPQEd25519SigBytes:    len(dualSig.Ed25519Sig),
		TransitDualPQVerifiedOK:         dualVerifyErr == nil,
		TransitDualPQForgeryRejected:    errors.Is(dualForgeryErr, vault.ErrDualPQSignatureInvalid),
		LeaseChildTTLClampedToParentOK:  childClampedOK,
		LeaseCascadeRevokedCount:        revokedCnt,
		CedarAuthorizedWireAllowed:      decAllow.Allowed && !decAllow.ExplicitlyForbidden,
		CedarOverLimitWireDenied:        !decOverLimit.Allowed,
		CedarSanctionsForbidOverrodeOK:  !decSanctions.Allowed && decSanctions.ExplicitlyForbidden,
		CedarRefactorEquivalent:         diffEquiv.Equivalent,
		CedarRefactorNewlyPermitted:     diffEquiv.NewlyPermittedCount,
		CedarRefactorROBDDNodes:         diffEquiv.ROBDDNodeCount,
		CedarEscalationDetectedCount:    diffEsc.NewlyPermittedCount,
		CedarSymbolicCrossVerified:      diffEquiv.CrossVerified && diffEsc.CrossVerified,
		TLogTreeSize:                    size4,
		TLogRootHashHex:                 hex.EncodeToString(root4[:]),
		TLogInclusionVerified:           incOK,
		TLogConsistencyVerified:         consOK,
		TLogCheckpointDualPQVerified:    ckptOK,
		VEXAdmitted:                     vexVerdict.Admitted,
		VEXVerifiedDocumentID:           vexVerdict.VerifiedVEXID,
		VEXFixedCVEs:                    vexVerdict.FixedCVEs,
		VEXSuppressedCVEs:               vexVerdict.SuppressedCVEs,
		VEXUnattestedBlockedOK:          errors.Is(vexBlockErr, sbom.ErrVEXBlockingAdvisory),
		PRFEnvelopeVersion:              wrappedE2.Version,
		PRFEpochInitial:                 wrappedE1.Epoch,
		PRFEpochRotated:                 wrappedE2.Epoch,
		PRFKeySetIDEpoch1:               prfKS1.KeySetID,
		PRFKeySetIDEpoch2:               prfKS2.KeySetID,
		PRFWrapRotateUnwrapExactOK:      bytes.Equal(unwrappedDEK, vaultDEK[:]),
		PRFTamperRejectedOK:             errors.Is(prfTamperErr, auth.ErrPRFVaultEnvelopeInvalid),
		RARType:                         auth.RARTypeFXSettlement,
		RARCanonicalSHA256:              rarBundle.RARSHA256,
		RARHolderJKT:                    rarBundle.HolderJKT,
		RARPQTokenSHA256:                hex.EncodeToString(tokSHA[:]),
		RARPQDPoPProofSHA256:            hex.EncodeToString(dpopSHA[:]),
		RARTransactionVerifiedOK:        verifiedRARTx != nil && verifiedRARTx.RARSHA256 == rarBundle.RARSHA256,
		RARAmountTamperRejectedOK:       errors.Is(rarTamperErr, auth.ErrRARTransactionBindingMismatch),
		RARUETRReplayRejectedOK:         uetrReplayErr != nil,
		RFC9470ChallengeStatusCode:      stepUpDecision.StatusCode,
		RFC9470WWWAuthenticate:          stepUpDecision.WWWAuthenticate,
		CAEPEmittedEventTypes:           []string{string(evAssurance.EventType), string(evRevoke.EventType)},
		CAEPIngestedVerifiedOK:          err1 == nil && err2 == nil && ingested1 != nil && ingested2 != nil,
		CAEPRevocationEnforcedOK:        errors.Is(postureErr, auth.ErrCAEPSessionRevoked) && postureDec != nil && !postureDec.Allowed && postureDec.DeniedByEvent == auth.CAEPEventTypeSessionRevoked,
		SelectiveMerkleVCT:              verifiedMerkle.VCT,
		SelectiveMerkleLeafCount:        verifiedMerkle.LeafCount,
		SelectiveMerkleDisclosedClaims:  disclosedNames,
		SelectiveMerkleUndisclosedLeaks: undisclosedLeaks,
		SelectiveMerkleVerifiedOK:       verifiedMerkle != nil && verifiedMerkle.DisclosedClaims["desk"] == DeskID,
		SelectiveMerkleTamperRejectedOK: merkleTamperErr != nil,
	}, nil
}

// ============================================================================
// Pillar 4: Mechanical-Sympathy DiamondPipeline + TL2 STM + Systematic Raptor
// ============================================================================

type v180SettlementEvent struct {
	SeqIndex        int
	SettlementID    string
	DebitCurrency   string
	CreditCurrency  string
	AmountUSDMinor  int64
	JournalRecorded atomic.Bool
	ReplicaRecorded atomic.Bool
}

func runV180MechanicalSympathyAndRaptorPillar(
	ctx context.Context,
	req V180TreasuryUnificationRequest,
	pillar1 V180BaselNettingAndCamt053Pillar,
) (V180MechanicalSympathyAndRaptorPillar, error) {
	// 1. Disruptor v0.2.0: LMAX DiamondPipeline (Stage 1A Journal || Stage 1B Replication -> Stage 2 Commit Barrier).
	const totalEvents = 16
	journalHasher := sha256.New()
	replicaHasher := sha256.New()
	var barrierViolations atomic.Int64
	var committedVolumeMinor atomic.Int64

	dp, err := disruptor.NewDiamondPipeline[v180SettlementEvent](
		64,
		disruptor.ProducerSingle,
		disruptor.YieldingWaitStrategy{SpinTries: 64},
		func(ev *v180SettlementEvent, seq int64, _ bool) {
			var b [16]byte
			binary.BigEndian.PutUint64(b[0:8], uint64(seq))
			binary.BigEndian.PutUint64(b[8:16], uint64(ev.AmountUSDMinor))
			_, _ = journalHasher.Write([]byte(ev.SettlementID))
			_, _ = journalHasher.Write(b[:])
			ev.JournalRecorded.Store(true)
		},
		func(ev *v180SettlementEvent, seq int64, _ bool) {
			var b [16]byte
			binary.LittleEndian.PutUint64(b[0:8], uint64(seq))
			binary.LittleEndian.PutUint64(b[8:16], uint64(ev.AmountUSDMinor))
			_, _ = replicaHasher.Write(b[:])
			_, _ = replicaHasher.Write([]byte(ev.DebitCurrency + "->" + ev.CreditCurrency))
			ev.ReplicaRecorded.Store(true)
		},
		func(ev *v180SettlementEvent, _ int64, _ bool) {
			if !ev.JournalRecorded.Load() || !ev.ReplicaRecorded.Load() {
				barrierViolations.Add(1)
			}
			committedVolumeMinor.Add(ev.AmountUSDMinor)
		},
	)
	if err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("NewDiamondPipeline: %w", err)
	}
	dp.Start()

	pairs := [4][2]string{
		{"USD", "EUR"},
		{"EUR", "USD"},
		{"GBP", "USD"},
		{"USD", "JPY"},
	}
	batchA := make([]v180SettlementEvent, 8)
	batchB := make([]v180SettlementEvent, 8)
	for i := 0; i < 8; i++ {
		pA := pairs[i%4]
		batchA[i] = v180SettlementEvent{
			SeqIndex:       i,
			SettlementID:   fmt.Sprintf("DP-V180-%02d", i+1),
			DebitCurrency:  pA[0],
			CreditCurrency: pA[1],
			AmountUSDMinor: int64(2_500_000_00 + i*500_000_00),
		}
		pB := pairs[(i+1)%4]
		batchB[i] = v180SettlementEvent{
			SeqIndex:       i + 8,
			SettlementID:   fmt.Sprintf("DP-V180-%02d", i+9),
			DebitCurrency:  pB[0],
			CreditCurrency: pB[1],
			AmountUSDMinor: int64(3_000_000_00 + i*500_000_00),
		}
	}
	dp.PublishBatch(batchA)
	_, hiSeq := dp.PublishBatch(batchB)
	dp.WaitUntilProcessed(hiSeq)
	dp.Shutdown()

	journalChainHex := hex.EncodeToString(journalHasher.Sum(nil))
	replicaDigestHex := hex.EncodeToString(replicaHasher.Sum(nil))

	// 2. STM v0.2.0: TL2 64-Stripe TMap + AlwaysInvariant Nostro Overdraft & Conservation Guard.
	nostroMap := stm.NewTMap[string, int64]()
	ccys := []string{"EUR", "GBP", "JPY", "USD"}
	initialBalances := map[string]int64{
		"USD": 40_000_000_00,
		"EUR": 30_000_000_00,
		"GBP": 20_000_000_00,
		"JPY": 15_000_000_00, // USD-equivalent minor units for unified conservation
	}
	const expectedConservedMinor = int64(105_000_000_00)

	if _, err := stm.AtomicallyWithContext(ctx, func(tx *stm.Tx) error {
		for _, c := range ccys {
			nostroMap.Put(tx, c, initialBalances[c])
		}
		return nil
	}); err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("seed STM TMap: %w", err)
	}

	// Register AlwaysInvariant on dedicated sentinel TVar + AlwaysInvariantScoped on nostroMap
	// so Nostro overdrafts and non-conserving mutations are automatically rolled back at commit time!
	reserveFloorGuard := stm.NewTVar[int64](expectedConservedMinor)
	if err := stm.AlwaysInvariant(func(tx *stm.Tx) error {
		if reserveFloorGuard.Read(tx) < 0 {
			return errors.New("negative global reserve floor")
		}
		return nil
	}); err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("AlwaysInvariant: %w", err)
	}

	unregNostroInv, err := stm.AlwaysInvariantScoped(func(tx *stm.Tx) error {
		var sum int64
		for _, c := range ccys {
			bal, ok := nostroMap.Get(tx, c)
			if !ok {
				return fmt.Errorf("missing Nostro currency %s", c)
			}
			if bal < 0 {
				return fmt.Errorf("%s Nostro overdraft (%d < 0)", c, bal)
			}
			sum += bal
		}
		if sum != expectedConservedMinor {
			return fmt.Errorf("Nostro conservation violated: got %d want %d", sum, expectedConservedMinor)
		}
		return nil
	})
	if err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("AlwaysInvariantScoped: %w", err)
	}
	defer unregNostroInv()

	// Execute two valid atomic PvP Nostro rebalancings.
	if _, err := stm.AtomicallyWithContext(ctx, func(tx *stm.Tx) error {
		usd, _ := nostroMap.Get(tx, "USD")
		eur, _ := nostroMap.Get(tx, "EUR")
		gbp, _ := nostroMap.Get(tx, "GBP")
		jpy, _ := nostroMap.Get(tx, "JPY")
		nostroMap.Put(tx, "USD", usd-6_500_000_00+2_000_000_00)
		nostroMap.Put(tx, "EUR", eur+6_500_000_00)
		nostroMap.Put(tx, "GBP", gbp-2_000_000_00+1_250_000_00)
		nostroMap.Put(tx, "JPY", jpy-1_250_000_00)
		return nil
	}); err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("valid STM Nostro transfer: %w", err)
	}

	// Attempt an overdraft transfer debiting $90M from GBP ($19.25M available) -> must fail with ErrInvariantViolated!
	_, overdraftErr := stm.AtomicallyWithContext(ctx, func(tx *stm.Tx) error {
		gbp, _ := nostroMap.Get(tx, "GBP")
		usd, _ := nostroMap.Get(tx, "USD")
		nostroMap.Put(tx, "GBP", gbp-90_000_000_00)
		nostroMap.Put(tx, "USD", usd+90_000_000_00)
		return nil
	})
	_, sentinelErr := stm.AtomicallyWithContext(ctx, func(tx *stm.Tx) error {
		reserveFloorGuard.Write(tx, -1)
		return nil
	})

	closingBalances := make(map[string]int64, len(ccys))
	var closingSum int64
	if _, err := stm.AtomicallyWithContext(ctx, func(tx *stm.Tx) error {
		for _, c := range ccys {
			v, _ := nostroMap.Get(tx, c)
			closingBalances[c] = v
			closingSum += v
		}
		return nil
	}); err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("snapshot STM TMap: %w", err)
	}

	// 3. Fountain v0.2.0: SystematicRaptorCodec over GF(256) recovering 100% of K source symbols under 50% packet erasure.
	settlementBlock := map[string]any{
		"portfolio_id":          req.PortfolioID,
		"desk_id":               DeskID,
		"institution_bic":       InstitutionBIC,
		"camt053_sha256":        pillar1.Camt053V10.CanonicalXMLSHA256,
		"sacva_audit_hash":      pillar1.SACVA.AuditHashHex,
		"sma_oprisk_audit_hash": pillar1.SMAOpRisk.AuditHashHex,
		"diamond_journal_hash":  journalChainHex,
		"diamond_replica_hash":  replicaDigestHex,
		"diamond_volume_minor":  committedVolumeMinor.Load(),
		"stm_closing_balances":  closingBalances,
		"netting_transfers":     pillar1.MultilateralNettingPlan.SurvivingTransfers,
	}
	blockBytes, err := json.Marshal(settlementBlock)
	if err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("marshal settlement block: %w", err)
	}
	blockSHA := sha256.Sum256(blockBytes)

	raptorCfg := fountain.RaptorConfig{
		SymbolSize: 64,
		Seed:       0x524157474F563138,
	}
	codec, err := fountain.NewSystematicRaptorCodec(blockBytes, raptorCfg)
	if err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("NewSystematicRaptorCodec: %w", err)
	}
	preCodeOK := codec.VerifyPreCodeConstraints()

	// Transmit N = 2*K + 8 packets (K systematic + K+8 repair) so even after 50% packet erasure,
	// >= K + 4 surviving packets arrive at the disaster-recovery site for exact GF(256) inactivation decoding!
	repairCount := codec.K + 8
	transmitted := codec.EncodeSourceAndRepair(repairCount)
	totalTx := len(transmitted)
	targetErase := (totalTx * req.RaptorErasureLossPercent) / 100
	if totalTx-targetErase < codec.K+3 {
		targetErase = totalTx - (codec.K + 3)
	}

	surviving := make([]fountain.RaptorPacket, 0, totalTx-targetErase)
	erasedCount := 0
	sysErasedCount := 0
	for idx, pkt := range transmitted {
		// Deterministically erase packets across the burst (including ~50% of systematic source symbols!)
		shouldDrop := erasedCount < targetErase && (idx%2 == 1 || (req.RaptorErasureLossPercent > 50 && idx%3 == 0))
		if shouldDrop {
			erasedCount++
			if pkt.IsSystematic {
				sysErasedCount++
			}
			continue
		}
		surviving = append(surviving, pkt)
	}
	// Top up deterministic erasure if targetErase > totalTx/2 so erasedCount matches targetErase.
	for erasedCount < targetErase && len(surviving) > codec.K+3 {
		dropped := surviving[0]
		surviving = surviving[1:]
		erasedCount++
		if dropped.IsSystematic {
			sysErasedCount++
		}
	}

	recoveredBytes, decStats, err := fountain.DecodeFromPacketsWithStats(surviving, codec.Config)
	if err != nil {
		return V180MechanicalSympathyAndRaptorPillar{}, fmt.Errorf("DecodeFromPacketsWithStats: %w", err)
	}

	return V180MechanicalSympathyAndRaptorPillar{
		DiamondRingCapacity:            dp.Ring().Capacity(),
		DiamondEventsPublished:         totalEvents,
		DiamondJournalCursor:           dp.JournalCursor(),
		DiamondReplicationCursor:       dp.ReplicationCursor(),
		DiamondBusinessCursor:          dp.BusinessCursor(),
		DiamondBarrierOrderViolations:  barrierViolations.Load(),
		DiamondJournalChainSHA256:      journalChainHex,
		DiamondReplicationDigestSHA256: replicaDigestHex,
		DiamondCommittedVolumeMinor:    committedVolumeMinor.Load(),
		STMNostroCurrencies:            len(closingBalances),
		STMClosingBalancesMinor:        closingBalances,
		STMConservedTotalMinor:         closingSum,
		STMOverdraftRollbackVerified:   errors.Is(overdraftErr, stm.ErrInvariantViolated),
		STMAlwaysInvariantEnforced:     errors.Is(overdraftErr, stm.ErrInvariantViolated) && errors.Is(sentinelErr, stm.ErrInvariantViolated) && closingSum == expectedConservedMinor,
		RaptorPayloadBytes:             len(blockBytes),
		RaptorSymbolSize:               codec.SymbolSize,
		RaptorSourceSymbolsK:           decStats.SourceSymbolsK,
		RaptorIntermediateSymbolsL:     decStats.IntermediateSymbolsL,
		RaptorPreCodeVerified:          preCodeOK,
		RaptorPacketsTransmitted:       totalTx,
		RaptorPacketsErased:            erasedCount,
		RaptorPacketsReceived:          decStats.PacketsReceived,
		RaptorSystematicErasedCount:    sysErasedCount,
		RaptorErasureLossPercent:       req.RaptorErasureLossPercent,
		RaptorPayloadSHA256:            hex.EncodeToString(blockSHA[:]),
		RaptorExactBlockRecovered:      bytes.Equal(recoveredBytes, blockBytes) && sysErasedCount > 0,
	}, nil
}

// ============================================================================
// Shared Multiprotocol Payload & HTTP/WS/TCP Helpers (Standalone ⇄ MVC Parity)
// ============================================================================

// V180UnificationPayload returns a shallow copy of book.V180Unification stamped with the requested mode
// ("standalone" or "mvc") for bit-exact standalone ⇄ MVC parity.
func V180UnificationPayload(book *TreasuryBook, mode string) *V180TreasuryUnificationReport {
	if book == nil || book.V180Unification == nil {
		return nil
	}
	cp := *book.V180Unification
	if strings.TrimSpace(mode) != "" {
		cp.Mode = mode
	}
	return &cp
}

// V180TCPPayload returns the compact FXTK V180 wire response shared by standalone and MVC TCP handlers.
func V180TCPPayload(book *TreasuryBook) map[string]any {
	u := book.V180Unification
	return map[string]any{
		"desk_id":                           DeskID,
		"wire_magic":                        CustomTCPMagic4,
		"version":                           u.Version,
		"sacva_total_capital_minor":         u.BaselNettingAndCamt053.SACVA.TotalSACVACapitalMinor,
		"sacva_hedge_saved_minor":           u.BaselNettingAndCamt053.SACVAHedgeSavedMinor,
		"sma_oprisk_orc_minor":              u.BaselNettingAndCamt053.SMAOpRisk.ORCMinor,
		"mcf_compression_bps":               u.BaselNettingAndCamt053.MultilateralNettingPlan.CompressionBps,
		"mcf_funding_saved_minor":           u.BaselNettingAndCamt053.MultilateralNettingPlan.FundingCostSavedMinor,
		"mcf_complementary_slackness_ok":    u.BaselNettingAndCamt053.MultilateralNettingPlan.CirculationReport.ComplementarySlacknessVerified,
		"camt053_v10_three_way_reconciled":  u.BaselNettingAndCamt053.Camt053V10.ThreeWayReconciled,
		"camt053_v10_unmatched_count":       u.BaselNettingAndCamt053.Camt053V10.UnmatchedCount,
		"sqlite_merge_affected_rows":        u.LakehouseGraphAndSuccinct.MergeAffectedRows,
		"sqlite_morsel_parity_verified":     u.LakehouseGraphAndSuccinct.MorselParityVerified,
		"pgq_min_fee_bps":                   u.LakehouseGraphAndSuccinct.PGQMinFeePath.TotalFeeBps,
		"olap_cube_full_cuboids":            u.LakehouseGraphAndSuccinct.CubeFullCuboids,
		"fmindex_extract_verified":          u.LakehouseGraphAndSuccinct.WaveletFMExtractVerified,
		"succinct_louds_verified":           u.LakehouseGraphAndSuccinct.LOUDSTopologyVerified,
		"vault_transit_dual_pq_ok":          u.ZeroTrustAndSupplyChain.TransitDualPQVerifiedOK,
		"cedar_symbolic_equiv_ok":           u.ZeroTrustAndSupplyChain.CedarRefactorEquivalent,
		"tlog_inclusion_consistency_ok":     u.ZeroTrustAndSupplyChain.TLogInclusionVerified && u.ZeroTrustAndSupplyChain.TLogConsistencyVerified,
		"auth_prf_rar_caep_merkle_ok":       u.ZeroTrustAndSupplyChain.PRFWrapRotateUnwrapExactOK && u.ZeroTrustAndSupplyChain.RARTransactionVerifiedOK && u.ZeroTrustAndSupplyChain.CAEPRevocationEnforcedOK && u.ZeroTrustAndSupplyChain.SelectiveMerkleVerifiedOK,
		"diamond_barrier_violations":        u.MechanicalSympathyAndRaptor.DiamondBarrierOrderViolations,
		"stm_always_invariant_enforced":     u.MechanicalSympathyAndRaptor.STMAlwaysInvariantEnforced,
		"raptor_50pct_erasure_recovered_ok": u.MechanicalSympathyAndRaptor.RaptorExactBlockRecovered,
		"all_invariants_verified":           u.AllInvariantsVerified,
		"v180_audit_digest_sha256":          u.AuditDigestSHA256,
	}
}

// ResolveV180WSRequest evaluates a WebSocket `treasury.v180_unification` RPC payload:
// empty `{}` or probe-only payloads return the precomputed book report in O(1); custom request fields
// dynamically execute TreasuryService.ExecuteV180TreasuryUnification.
func ResolveV180WSRequest(ctx context.Context, book *TreasuryBook, mode string, rawPayload []byte) (*V180TreasuryUnificationReport, error) {
	trimmed := bytes.TrimSpace(rawPayload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return V180UnificationPayload(book, mode), nil
	}
	var probeCheck map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probeCheck); err == nil {
		delete(probeCheck, "probe")
		if len(probeCheck) == 0 {
			return V180UnificationPayload(book, mode), nil
		}
	}
	var req V180TreasuryUnificationRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, fmt.Errorf("invalid v1.8.0 WS request JSON: %w", err)
	}
	return NewTreasuryService(book, mode).ExecuteV180TreasuryUnification(ctx, req)
}

// HandleV180UnificationHTTP serves GET and POST /api/treasury/v180-unification deterministically
// for both standalone HTTP server and MVC controller routes.
func HandleV180UnificationHTTP(book *TreasuryBook, mode string) http.HandlerFunc {
	svc := NewTreasuryService(book, mode)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet || r.Body == nil {
			_ = json.NewEncoder(w).Encode(V180UnificationPayload(book, mode))
			return
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		trimmed := bytes.TrimSpace(rawBody)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) {
			_ = json.NewEncoder(w).Encode(V180UnificationPayload(book, mode))
			return
		}
		var req V180TreasuryUnificationRequest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid v1.8.0 request JSON: " + err.Error()})
			return
		}
		rep, err := svc.ExecuteV180TreasuryUnification(r.Context(), req)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	}
}
