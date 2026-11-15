package standalone

import (
	"bytes"
	"context"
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
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/parquet"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/roaring"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// V170UnificationRequest parameterizes an institutional v1.7.0 unification evaluation.
// Zero-valued fields resolve to canonical G10 FX Treasury defaults so empty GET/POST requests
// and custom JSON POST bodies remain 100% bit-exact across standalone and MVC modes.
type V170UnificationRequest struct {
	PortfolioID         string  `json:"portfolio_id,omitempty"`
	Tier1CapitalMinor   int64   `json:"tier1_capital_minor,omitempty"`
	Pacs009CoverMinor   int64   `json:"pacs009_cover_minor,omitempty"`
	TargetSweepQty      int64   `json:"target_sweep_qty,omitempty"`
	ParquetTargetTickID int64   `json:"parquet_target_tick_id,omitempty"`
	PrivacyDelta        float64 `json:"privacy_delta,omitempty"`
}

func (r V170UnificationRequest) withDefaults() V170UnificationRequest {
	out := r
	out.PortfolioID = strings.TrimSpace(out.PortfolioID)
	if out.PortfolioID == "" {
		out.PortfolioID = "FX-G10-TREASURY-V170-ALM"
	}
	if out.Tier1CapitalMinor <= 0 {
		out.Tier1CapitalMinor = 1_800_000_000_00 // USD 1.80B Tier-1 Capital
	}
	if out.Pacs009CoverMinor <= 0 {
		out.Pacs009CoverMinor = 25_000_000_00 // USD 25.00M FI Cover Wire
	}
	if out.TargetSweepQty <= 0 {
		out.TargetSweepQty = 2_500_000 // EUR 2.50M L3 VWAP execution sweep
	}
	if out.ParquetTargetTickID <= 0 {
		out.ParquetTargetTickID = 2051
	}
	if out.PrivacyDelta <= 0 || out.PrivacyDelta >= 1 || math.IsNaN(out.PrivacyDelta) {
		out.PrivacyDelta = 1e-6
	}
	return out
}

// V170Pacs009CoverReport summarizes ISO 20022 pacs.009.001.10 FI Cover Transfer settlement.
type V170Pacs009CoverReport struct {
	SettlementID         string                       `json:"settlement_id"`
	MessageID            string                       `json:"message_id"`
	Namespace            string                       `json:"namespace"`
	SettlementMethod     string                       `json:"settlement_method"`
	Direction            string                       `json:"direction"`
	UETR                 string                       `json:"uetr"`
	Currency             string                       `json:"currency"`
	TotalSettledMinor    int64                        `json:"total_settled_minor"`
	UnderlyingDebtor     string                       `json:"underlying_debtor"`
	UnderlyingCreditor   string                       `json:"underlying_creditor"`
	NostroClosingMinor   int64                        `json:"nostro_closing_minor"`
	VostroClosingMinor   int64                        `json:"vostro_closing_minor"`
	Legs                 []ledger.Pacs009V10SettledLeg `json:"legs"`
	CanonicalXMLSHA256   string                       `json:"canonical_xml_sha256"`
	CanonicalXML         string                       `json:"canonical_xml"`
	TrialBalanceOK       bool                         `json:"trial_balance_ok"`
	BalanceSheetBalanced bool                         `json:"balance_sheet_balanced"`
	IdempotentReplayOK   bool                         `json:"idempotent_replay_ok"`
}

// V170BaselAndSettlementPillar aggregates Basel III SRP31 IRRBB, BCP40 LCR, NSF30 NSFR & pacs.009.001.10.
type V170BaselAndSettlementPillar struct {
	IRRBB       *ledger.IRRBBStandardizedReport `json:"irrbb"`
	LCR         *ledger.BaselLCRReport          `json:"lcr"`
	NSFR        *ledger.BaselNSFRReport         `json:"nsfr"`
	Pacs009V10  V170Pacs009CoverReport          `json:"pacs009_v10"`
}

// V170MicrostructureAndAuctionsPillar aggregates L3 CLOB (Iceberg + STP + OFI + VWAP) and FBA / UST / VCG auctions.
type V170MicrostructureAndAuctionsPillar struct {
	Symbol                   string                                `json:"symbol"`
	IcebergReplenished       bool                                  `json:"iceberg_replenished"`
	IcebergRemainingDisplay  int64                                 `json:"iceberg_remaining_display"`
	IcebergRemainingHidden   int64                                 `json:"iceberg_remaining_hidden"`
	STPTriggeredCount        int                                   `json:"stp_triggered_count"`
	STPMakerCanceledQty      int64                                 `json:"stp_maker_canceled_qty"`
	ModifiedQueuePreservedOK bool                                  `json:"modified_queue_preserved_ok"`
	Microstructure           orderbook.L3MicrostructureAnalytics   `json:"microstructure"`
	VWAPSweep                orderbook.L3VWAPSweepResult           `json:"vwap_sweep"`
	FrequentBatchAuction     auction.FrequentBatchOutcome          `json:"frequent_batch_auction"`
	TreasurySinglePrice      auction.TreasuryAuctionOutcome        `json:"treasury_single_price"`
	TreasuryMultiplePrice    auction.TreasuryAuctionOutcome        `json:"treasury_multiple_price"`
	DealerCapTrimmedUnits    int64                                 `json:"dealer_cap_trimmed_units"`
	VCGVerification          auction.VCGVerificationReport         `json:"vcg_verification"`
}

// V170AlignedTradeQuoteRow records one FX spot trade aligned to its latest pre-trade L1 quote via SQL ASOF JOIN.
type V170AlignedTradeQuoteRow struct {
	TradeID          int64  `json:"trade_id"`
	Corridor         string `json:"corridor"`
	TradeTsNs        int64  `json:"trade_ts_ns"`
	ExecPips         int64  `json:"exec_pips"`
	NotionalUSDMinor int64  `json:"notional_usd_minor"`
	QuoteID          int64  `json:"quote_id"`
	QuoteTsNs        int64  `json:"quote_ts_ns"`
	BidPips          int64  `json:"bid_pips"`
	AskPips          int64  `json:"ask_pips"`
	QuoteAgeNs       int64  `json:"quote_age_ns"`
}

// V170LakehouseAndAnalyticsPillar aggregates SQLite v0.14.0, Parquet v0.2.0, Roaring64 v0.2.0, and Erasure LRC v0.2.0.
type V170LakehouseAndAnalyticsPillar struct {
	DPccpLeafOrder               []int                      `json:"dpccp_leaf_order"`
	DPccpOperator                string                     `json:"dpccp_operator"`
	DPccpEstimatedRows           float64                    `json:"dpccp_estimated_rows"`
	DPccpTotalCost               float64                    `json:"dpccp_total_cost"`
	DPccpConnectedSubgraphs      int                        `json:"dpccp_connected_subgraphs"`
	DPccpComplementPairs         int                        `json:"dpccp_complement_pairs"`
	VectorizedBloomJoinStats     sqlite.BloomJoinStats      `json:"vectorized_bloom_join_stats"`
	AsofExplainPlanStep          string                     `json:"asof_explain_plan_step"`
	AsofAlignedRows              []V170AlignedTradeQuoteRow `json:"asof_aligned_rows"`
	AsofVectorizedParityOK       bool                       `json:"asof_vectorized_parity_ok"`
	ParquetArchiveBytes          int                        `json:"parquet_archive_bytes"`
	ParquetArchiveSHA256         string                     `json:"parquet_archive_sha256"`
	ParquetTotalRowGroups        int                        `json:"parquet_total_row_groups"`
	ParquetZoneMapPruned         int                        `json:"parquet_zone_map_pruned"`
	ParquetBloomPruned           int                        `json:"parquet_bloom_pruned"`
	ParquetRowGroupsScanned      int                        `json:"parquet_row_groups_scanned"`
	ParquetRowsReturned          int                        `json:"parquet_rows_returned"`
	ParquetProjectedCols         []string                   `json:"parquet_projected_cols"`
	ParquetMatchedCorridor       string                     `json:"parquet_matched_corridor"`
	ParquetMatchedMidPrice       float64                    `json:"parquet_matched_mid_price"`
	Roaring64CLSCount            uint64                     `json:"roaring64_cls_count"`
	Roaring64PrimeBrokerCount    uint64                     `json:"roaring64_prime_broker_count"`
	Roaring64IntersectionCount   uint64                     `json:"roaring64_intersection_count"`
	Roaring64UnionCount          uint64                     `json:"roaring64_union_count"`
	Roaring64XorCount            uint64                     `json:"roaring64_xor_count"`
	Roaring64JaccardIndex        float64                    `json:"roaring64_jaccard_index"`
	Roaring64WireBytes           int                        `json:"roaring64_wire_bytes"`
	Roaring64WireSHA256          string                     `json:"roaring64_wire_sha256"`
	WALStripeDataShards          int                        `json:"wal_stripe_data_shards"`
	WALStripeLocalGroups         int                        `json:"wal_stripe_local_groups"`
	WALStripeGlobalParity        int                        `json:"wal_stripe_global_parity"`
	WALLocalRepairPeersRead      []int                      `json:"wal_local_repair_peers_read"`
	WALSilentCorruptionAudit     erasure.CorruptionAuditReport `json:"wal_silent_corruption_audit"`
	WALPayloadSHA256             string                     `json:"wal_payload_sha256"`
	WALPostRepairExactMatch      bool                       `json:"wal_post_repair_exact_match"`
}

// V170ZeroTrustPQPrivacyPillar aggregates PQC v0.2.0, Auth v0.13.0, ORAM v0.2.0, and Privacy v0.2.0.
type V170ZeroTrustPQPrivacyPillar struct {
	MLDSALevel                 string   `json:"mldsa_level"`
	MLDSAPublicKeyBytes        int      `json:"mldsa_public_key_bytes"`
	MLDSASignatureBytes        int      `json:"mldsa_signature_bytes"`
	MLDSADeterministicSigSHA   string   `json:"mldsa_deterministic_sig_sha256"`
	MLDSAVerifiedOK            bool     `json:"mldsa_verified_ok"`
	CompositeAlgorithm         string   `json:"composite_algorithm"`
	IssuerKID                  string   `json:"issuer_kid"`
	HolderConfirmationJKT      string   `json:"holder_confirmation_jkt"`
	CompositeJWTSHA256         string   `json:"composite_jwt_sha256"`
	PQDPoPProofSHA256          string   `json:"pq_dpop_proof_sha256"`
	PQDPoPAccessTokenHash      string   `json:"pq_dpop_access_token_hash"`
	HPKEVersion                string   `json:"hpke_version"`
	HPKEKID                    string   `json:"hpke_kid"`
	HPKEKEMID                  uint16   `json:"hpke_kem_id"`
	HPKEKDFID                  uint16   `json:"hpke_kdf_id"`
	HPKEAEADID                 uint16   `json:"hpke_aead_id"`
	HPKEEncapsulatedKeyBytes   int      `json:"hpke_encapsulated_key_bytes"`
	HPKECiphertextBytes        int      `json:"hpke_ciphertext_bytes"`
	CompositeJWTAndDPoPOK      bool     `json:"composite_jwt_and_dpop_ok"`
	ClassicalOnlyForgeryReject bool     `json:"classical_only_forgery_rejected"`
	PQOnlyForgeryReject        bool     `json:"pq_only_forgery_rejected"`
	ORAMRecursionDepth         int      `json:"oram_recursion_depth"`
	ORAMClientPosMapBytes      int      `json:"oram_client_pos_map_bytes"`
	ORAMCounterpartiesVerified []string `json:"oram_counterparties_verified"`
	ORAMAggregateLimitUSDMinor int64    `json:"oram_aggregate_limit_usd_minor"`
	ORAMPlaintextServerLeaks   int      `json:"oram_plaintext_server_leaks"`
	ORAMObliviousReadsOK       bool     `json:"oram_oblivious_reads_ok"`
	ORAMActiveTamperRejected   bool     `json:"oram_active_tamper_rejected"`
	RDPCompositions            int      `json:"rdp_compositions"`
	RDPTargetDelta             float64  `json:"rdp_target_delta"`
	RDPApproxEpsilon           float64  `json:"rdp_approx_epsilon"`
	RDPOptimalAlpha            float64  `json:"rdp_optimal_alpha"`
	RDPBudgetCompliant         bool     `json:"rdp_budget_compliant"`
}

// V170TreasuryUnificationReport is the canonical v1.7.0 flagship unification report shared identically
// by standalone and MVC modes (`reflect.DeepEqual` equal after normalizing `Mode`).
type V170TreasuryUnificationReport struct {
	Version                     string                              `json:"version"`
	Mode                        string                              `json:"mode"`
	DeskID                      string                              `json:"desk_id"`
	InstitutionBIC              string                              `json:"institution_bic"`
	Request                     V170UnificationRequest              `json:"request"`
	BaselAndSettlement          V170BaselAndSettlementPillar        `json:"basel_and_settlement"`
	MicrostructureAndAuctions   V170MicrostructureAndAuctionsPillar `json:"microstructure_and_auctions"`
	LakehouseAndAnalytics       V170LakehouseAndAnalyticsPillar     `json:"lakehouse_and_analytics"`
	ZeroTrustPQAndPrivacy       V170ZeroTrustPQPrivacyPillar        `json:"zero_trust_pq_and_privacy"`
	AllInvariantsVerified       bool                                `json:"all_invariants_verified"`
	AuditDigestSHA256           string                              `json:"audit_digest_sha256"`
}

// SeedSQLiteV0140TemporalTables seeds the deterministic FX L1 quotes and FX spot trade blotter tables
// into sqlitePath for SQL ASOF JOIN temporal alignment while preserving 100% `/usr/bin/sqlite3`
// `PRAGMA integrity_check` format compatibility.
func seedSQLiteV0140OnEngine(ctx context.Context, eng *sqlite.Engine, isFileBacked bool) error {
	if isFileBacked {
		_, _ = eng.Exec(ctx, `PRAGMA journal_mode = WAL`)
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS fx_l1_quotes_v170 (
			quote_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			quote_ts_ns INTEGER NOT NULL,
			bid_pips INTEGER NOT NULL,
			ask_pips INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_fx_l1_quotes_v170_corridor_ts ON fx_l1_quotes_v170(corridor, quote_ts_ns)`,
		`CREATE TABLE IF NOT EXISTS fx_spot_trades_v170 (
			trade_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			trade_ts_ns INTEGER NOT NULL,
			exec_pips INTEGER NOT NULL,
			notional_usd_minor INTEGER NOT NULL
		)`,
		`DELETE FROM fx_l1_quotes_v170`,
		`DELETE FROM fx_spot_trades_v170`,
		// EUR/USD L1 quotes (ns timestamps around 1_763_215_200_000_000_000)
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (101, 'EUR/USD', 1763215200000100000, 10849, 10851)`,
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (102, 'EUR/USD', 1763215200000250000, 10850, 10852)`,
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (103, 'EUR/USD', 1763215200000500000, 10851, 10853)`,
		// USD/JPY L1 quotes
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (201, 'USD/JPY', 1763215200000120000, 15240, 15242)`,
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (202, 'USD/JPY', 1763215200000400000, 15243, 15245)`,
		// GBP/USD L1 quotes
		`INSERT INTO fx_l1_quotes_v170 (quote_id, corridor, quote_ts_ns, bid_pips, ask_pips) VALUES (301, 'GBP/USD', 1763215200000300000, 12678, 12681)`,
		// Spot trades aligned to latest pre-trade L1 quote (trade_ts_ns >= quote_ts_ns)
		`INSERT INTO fx_spot_trades_v170 (trade_id, corridor, trade_ts_ns, exec_pips, notional_usd_minor) VALUES (901, 'EUR/USD', 1763215200000250000, 10852, 500000000)`,
		`INSERT INTO fx_spot_trades_v170 (trade_id, corridor, trade_ts_ns, exec_pips, notional_usd_minor) VALUES (902, 'EUR/USD', 1763215200000475000, 10851, 750000000)`,
		`INSERT INTO fx_spot_trades_v170 (trade_id, corridor, trade_ts_ns, exec_pips, notional_usd_minor) VALUES (903, 'USD/JPY', 1763215200000450000, 15245, 400000000)`,
		`INSERT INTO fx_spot_trades_v170 (trade_id, corridor, trade_ts_ns, exec_pips, notional_usd_minor) VALUES (904, 'GBP/USD', 1763215200000360000, 12680, 325000000)`,
		`ANALYZE`,
	}
	for _, q := range stmts {
		if _, err := eng.Exec(ctx, q); err != nil {
			return fmt.Errorf("seed v0.14.0 temporal table (%s): %w", q, err)
		}
	}
	if isFileBacked {
		if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return fmt.Errorf("wal_checkpoint v0.14.0 seed: %w", err)
		}
	}
	return nil
}

func SeedSQLiteV0140TemporalTables(ctx context.Context, sqlitePath string) (string, error) {
	isFileBacked := sqlitePath != "" && sqlitePath != ":memory:"
	if isFileBacked {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return "", fmt.Errorf("mkdir sqlite v0.14.0 dir: %w", err)
		}
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return "", fmt.Errorf("open sqlite v0.14.0 blotter: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if err := seedSQLiteV0140OnEngine(ctx, eng, isFileBacked); err != nil {
		return "", err
	}
	if !isFileBacked {
		return "", nil
	}
	csumRep, err := eng.VerifyPageChecksums(ctx)
	if err != nil || !csumRep.IntegrityOK {
		return "", fmt.Errorf("VerifyPageChecksums after v0.14.0 seed: rep=%+v err=%v", csumRep, err)
	}
	return csumRep.MerkleRootSHA256, nil
}

// ExecuteV170TreasuryUnification executes all 4 institutional v1.7.0 pillars deterministically.
func ExecuteV170TreasuryUnification(
	ctx context.Context,
	sqlitePath string,
	mode string,
	rawReq V170UnificationRequest,
) (*V170TreasuryUnificationReport, error) {
	req := rawReq.withDefaults()
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "standalone"
	}

	baselPillar, err := runV170BaselAndSettlementPillar(req)
	if err != nil {
		return nil, fmt.Errorf("v1.7.0 basel_and_settlement: %w", err)
	}

	microPillar, err := runV170MicrostructureAndAuctionsPillar(req)
	if err != nil {
		return nil, fmt.Errorf("v1.7.0 microstructure_and_auctions: %w", err)
	}

	lakehousePillar, err := runV170LakehouseAndAnalyticsPillar(ctx, sqlitePath, req)
	if err != nil {
		return nil, fmt.Errorf("v1.7.0 lakehouse_and_analytics: %w", err)
	}

	zeroTrustPillar, err := runV170ZeroTrustPQPrivacyPillar(req, baselPillar.IRRBB.AuditHashHex)
	if err != nil {
		return nil, fmt.Errorf("v1.7.0 zero_trust_pq_and_privacy: %w", err)
	}

	allOK := len(baselPillar.IRRBB.Scenarios) == 6 &&
		!baselPillar.IRRBB.OutlierBreached &&
		baselPillar.LCR.Compliant &&
		baselPillar.LCR.LCRBps >= ledger.LCRMinimumComplianceBps &&
		baselPillar.NSFR.Compliant &&
		baselPillar.NSFR.NSFRBps >= ledger.NSFRMinimumComplianceBps &&
		baselPillar.Pacs009V10.TrialBalanceOK &&
		baselPillar.Pacs009V10.BalanceSheetBalanced &&
		baselPillar.Pacs009V10.IdempotentReplayOK &&
		microPillar.IcebergReplenished &&
		microPillar.STPTriggeredCount > 0 &&
		microPillar.ModifiedQueuePreservedOK &&
		microPillar.VWAPSweep.FullyFillable &&
		microPillar.FrequentBatchAuction.Cleared &&
		microPillar.FrequentBatchAuction.ExactConservationOK &&
		microPillar.DealerCapTrimmedUnits > 0 &&
		microPillar.VCGVerification.IndividuallyRational &&
		microPillar.VCGVerification.IncentiveCompatible &&
		microPillar.VCGVerification.NoPositiveTransfers &&
		lakehousePillar.DPccpConnectedSubgraphs == 11 &&
		lakehousePillar.VectorizedBloomJoinStats.BloomFilteredRows > 0 &&
		lakehousePillar.AsofVectorizedParityOK &&
		len(lakehousePillar.AsofAlignedRows) == 4 &&
		lakehousePillar.ParquetBloomPruned >= 1 &&
		lakehousePillar.ParquetRowGroupsScanned == 1 &&
		lakehousePillar.WALPostRepairExactMatch &&
		lakehousePillar.WALSilentCorruptionAudit.LocatedViaSyndrome &&
		lakehousePillar.WALSilentCorruptionAudit.Repaired &&
		zeroTrustPillar.MLDSAVerifiedOK &&
		zeroTrustPillar.CompositeJWTAndDPoPOK &&
		zeroTrustPillar.ClassicalOnlyForgeryReject &&
		zeroTrustPillar.PQOnlyForgeryReject &&
		zeroTrustPillar.ORAMObliviousReadsOK &&
		zeroTrustPillar.ORAMActiveTamperRejected &&
		zeroTrustPillar.ORAMPlaintextServerLeaks == 0 &&
		zeroTrustPillar.RDPBudgetCompliant

	rep := &V170TreasuryUnificationReport{
		Version:                   "v1.7.0",
		Mode:                      mode,
		DeskID:                    DeskID,
		InstitutionBIC:            InstitutionBIC,
		Request:                   req,
		BaselAndSettlement:        baselPillar,
		MicrostructureAndAuctions: microPillar,
		LakehouseAndAnalytics:     lakehousePillar,
		ZeroTrustPQAndPrivacy:     zeroTrustPillar,
		AllInvariantsVerified:     allOK,
	}

	// Compute Mode-independent SHA-256 audit digest over the canonical JSON representation.
	canonCopy := *rep
	canonCopy.Mode = ""
	canonCopy.AuditDigestSHA256 = ""
	canonBytes, err := json.Marshal(canonCopy)
	if err != nil {
		return nil, fmt.Errorf("marshal canonical v1.7.0 report: %w", err)
	}
	sum := sha256.Sum256(canonBytes)
	rep.AuditDigestSHA256 = hex.EncodeToString(sum[:])

	return rep, nil
}

func runV170BaselAndSettlementPillar(req V170UnificationRequest) (V170BaselAndSettlementPillar, error) {
	// 1. Basel III SRP31 Standardized IRRBB across 10 repricing buckets & all 6 BCBS rate shock scenarios.
	irrbbRep, err := ledger.ComputeIRRBBStandardized(ledger.IRRBBPortfolioInput{
		PortfolioID:       req.PortfolioID,
		Currency:          "USD",
		Tier1CapitalMinor: req.Tier1CapitalMinor,
		BaseYieldCurveBps: 365,
		BucketBaseRatesBps: map[ledger.IRRBBTimeBucket]int64{
			ledger.IRRBBBucketOvernight: 325,
			ledger.IRRBBBucket1M:        330,
			ledger.IRRBBBucket1MTo3M:    340,
			ledger.IRRBBBucket3MTo6M:    350,
			ledger.IRRBBBucket6MTo9M:    355,
			ledger.IRRBBBucket9MTo1Y:    360,
			ledger.IRRBBBucket1YTo1_5Y:  370,
			ledger.IRRBBBucket2YTo3Y:    385,
			ledger.IRRBBBucket5YTo6Y:    405,
			ledger.IRRBBBucket10YTo15Y:  430,
		},
		Cashflows: []ledger.IRRBBRepricingCashflow{
			{PositionID: "LIAB-ON-FEDFUNDS", Side: "LIABILITY", Bucket: ledger.IRRBBBucketOvernight, AmountMinor: 420_000_000_00},
			{PositionID: "LIAB-1M-EURODOLLAR", Side: "LIABILITY", Bucket: ledger.IRRBBBucket1M, AmountMinor: 380_000_000_00},
			{PositionID: "LIAB-3M-CORP-DEPOSIT", Side: "LIABILITY", Bucket: ledger.IRRBBBucket1MTo3M, AmountMinor: 510_000_000_00},
			{PositionID: "LIAB-6M-CD-ISSUANCE", Side: "LIABILITY", Bucket: ledger.IRRBBBucket3MTo6M, AmountMinor: 340_000_000_00},
			{PositionID: "LIAB-2Y-MTN-SENIOR", Side: "LIABILITY", Bucket: ledger.IRRBBBucket2YTo3Y, AmountMinor: 450_000_000_00},
			{PositionID: "ASSET-ON-FRBNY-RES", Side: "ASSET", Bucket: ledger.IRRBBBucketOvernight, AmountMinor: 310_000_000_00},
			{PositionID: "ASSET-6M-FX-SWAP-LEG", Side: "ASSET", Bucket: ledger.IRRBBBucket6MTo9M, AmountMinor: 490_000_000_00},
			{PositionID: "ASSET-1Y-UST-BILL", Side: "ASSET", Bucket: ledger.IRRBBBucket9MTo1Y, AmountMinor: 420_000_000_00},
			{PositionID: "ASSET-18M-SOFR-LOAN", Side: "ASSET", Bucket: ledger.IRRBBBucket1YTo1_5Y, AmountMinor: 360_000_000_00},
			{PositionID: "ASSET-5Y-UST-NOTE", Side: "ASSET", Bucket: ledger.IRRBBBucket5YTo6Y, AmountMinor: 480_000_000_00},
			{PositionID: "ASSET-10Y-UST-BOND", Side: "ASSET", Bucket: ledger.IRRBBBucket10YTo15Y, AmountMinor: 290_000_000_00},
		},
	})
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("ComputeIRRBBStandardized: %w", err)
	}

	// 2. Basel III BCP40 / LCR30 Liquidity Coverage Ratio (>= 100%).
	lcrRep, err := ledger.ComputeBaselLCR(ledger.BaselLCRInput{
		InstitutionID: InstitutionBIC,
		Currency:      "USD",
		HQLAAssets: []ledger.LCRHQLAAsset{
			{AssetID: "HQLA-L1-FRBNY-RESERVES", Level: ledger.LCRHQLALevel1, MarketValueMinor: 640_000_000_00},
			{AssetID: "HQLA-L1-UST-NOTES", Level: ledger.LCRHQLALevel1, MarketValueMinor: 410_000_000_00},
			{AssetID: "HQLA-L2A-AGENCY-MBS", Level: ledger.LCRHQLALevel2A, MarketValueMinor: 320_000_000_00},
			{AssetID: "HQLA-L2B-QUAL-RMBS", Level: ledger.LCRHQLALevel2BRMBS, MarketValueMinor: 120_000_000_00},
			{AssetID: "HQLA-L2B-IG-CORP", Level: ledger.LCRHQLALevel2B, MarketValueMinor: 90_000_000_00},
		},
		CashOutflows: []ledger.LCRCashOutflow{
			{CategoryID: "RETAIL-STABLE-3PCT", AmountMinor: 1_500_000_000_00, RunOffRateBps: 300},
			{CategoryID: "CORP-OPERATIONAL-25PCT", AmountMinor: 1_400_000_000_00, RunOffRateBps: 2500},
			{CategoryID: "NONFIN-WHOLESALE-40PCT", AmountMinor: 1_650_000_000_00, RunOffRateBps: 4000},
			{CategoryID: "FI-NOSTRO-CLEARING-100PCT", AmountMinor: 380_000_000_00, RunOffRateBps: 10_000},
		},
		CashInflows: []ledger.LCRCashInflow{
			{CategoryID: "PERF-CORP-MATURING-50PCT", AmountMinor: 520_000_000_00, InflowRateBps: 5000},
			{CategoryID: "FI-REVERSE-REPO-100PCT", AmountMinor: 210_000_000_00, InflowRateBps: 10_000},
		},
	})
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("ComputeBaselLCR: %w", err)
	}

	// 3. Basel III NSF30 Net Stable Funding Ratio (>= 100%).
	nsfrRep, err := ledger.ComputeBaselNSFR(ledger.BaselNSFRInput{
		InstitutionID: InstitutionBIC,
		Currency:      "USD",
		FundingItems: []ledger.NSFRFundingItem{
			{ItemID: "ASF-CET1-AND-LT-DEBT", Tier: ledger.NSFRASFCapitalAndLongTerm100, CarryingAmountMinor: 1_950_000_000_00},
			{ItemID: "ASF-STABLE-RETAIL", Tier: ledger.NSFRASFStableRetail95, CarryingAmountMinor: 1_600_000_000_00},
			{ItemID: "ASF-OPERATIONAL-DEPOSITS", Tier: ledger.NSFRASFWholesaleOperational50, CarryingAmountMinor: 1_400_000_000_00},
		},
		AssetItems: []ledger.NSFRAssetItem{
			{ItemID: "RSF-FRBNY-RESERVES", Tier: ledger.NSFRRSFCashAndCentralBank0, CarryingAmountMinor: 640_000_000_00},
			{ItemID: "RSF-UNENCUMBERED-UST", Tier: ledger.NSFRRSFUnencumberedLevel1_5, CarryingAmountMinor: 820_000_000_00},
			{ItemID: "RSF-L2A-AND-SHORT-FI", Tier: ledger.NSFRRSFLevel2AAndShortFin15, CarryingAmountMinor: 680_000_000_00},
			{ItemID: "RSF-QUALIFYING-MORTGAGES", Tier: ledger.NSFRRSFResidentialMortgage65, CarryingAmountMinor: 1_750_000_000_00},
			{ItemID: "RSF-PERFORMING-CORP-LOANS", Tier: ledger.NSFRRSFPerformingLoans85, CarryingAmountMinor: 2_350_000_000_00},
		},
	})
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("ComputeBaselNSFR: %w", err)
	}

	// 4. ISO 20022 pacs.009.001.10 Financial Institution Credit Transfer (COVE Cover Method).
	fixedT0 := time.Date(2026, 11, 16, 14, 0, 0, 0, time.UTC)
	uetr := "e71a9b24-6c53-4d8e-9a77-1526fc8e9010"
	covDoc, err := ledger.BuildPacs009V10FITransfer(ledger.Pacs009V10TransferSpec{
		MessageID:           "RAWG-PACS009V10-COV-20261116-01",
		CreationDateTime:    fixedT0,
		SettlementDate:      "2026-11-16",
		SettlementMethod:    "COVE",
		InstructingAgentBIC: InstitutionBIC,
		InstructedAgentBIC:  "CITIUS33XXX",
		EndToEndID:          "E2E-SIEMENS-RR-TURBINE-2026",
		UETR:                uetr,
		ServiceLevelCode:    "G004",
		SettlementPriority:  "HIGH",
		AmountMinor:         req.Pacs009CoverMinor,
		Currency:            "USD",
		DebtorFIBIC:         "DEUTDEFFXXX",
		DebtorFIName:        "Deutsche Bank AG Frankfurt",
		CreditorFIBIC:       "BARCGB22XXX",
		CreditorFIName:      "Barclays Bank PLC London",
		PurposeCode:         "INTC",
		RemittanceInfo:      "CLS Institutional USD Cover Settlement for pacs.008 Customer Wire",
		UnderlyingCustomerTransfer: &ledger.Pacs009V10UnderlyingCustomerCreditTransfer{
			DebtorName:            "Siemens Energy Treasury GmbH",
			DebtorAgentBIC:        "DEUTDEFFXXX",
			CreditorAgentBIC:      "BARCGB22XXX",
			CreditorName:          "Rolls-Royce Power Systems Treasury PLC",
			InstructedAmountMinor: req.Pacs009CoverMinor,
			InstructedCurrency:    "USD",
			RemittanceInfo:        "Invoice INV-2026-88412 Cross-Border Grid Transformer Supply",
		},
	})
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("BuildPacs009V10FITransfer: %w", err)
	}
	rawXML, err := ledger.MarshalPacs009V10XML(covDoc)
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("MarshalPacs009V10XML: %w", err)
	}
	parsedCov, err := ledger.ParsePacs009V10XML(rawXML)
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("ParsePacs009V10XML: %w", err)
	}

	eng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "nostro:usd:citius33", Name: "USD Correspondent Nostro at Citibank NY", Type: ledger.AccountAsset, Currency: "USD", EnforceNonNegative: true},
		{ID: "vostro:usd:deutdeff", Name: "USD Vostro Clearing for Deutsche Bank", Type: ledger.AccountLiability, Currency: "USD", EnforceNonNegative: true},
		{ID: "equity:usd:treasury", Name: "USD Treasury Paid-In Capital", Type: ledger.AccountEquity, Currency: "USD"},
	} {
		if err := eng.RegisterAccount(sp); err != nil {
			return V170BaselAndSettlementPillar{}, fmt.Errorf("RegisterAccount(%s): %w", sp.ID, err)
		}
	}
	nostroOpen := req.Pacs009CoverMinor + 15_000_000_00
	if _, err := eng.CommitTransaction(ledger.Transaction{
		TxID:        "v170-pacs009v10-prefund",
		Description: "Prefund USD Correspondent Nostro and Vostro Cover Accounts",
		Timestamp:   fixedT0.Add(-time.Minute),
		Postings: []ledger.Posting{
			{AccountID: "nostro:usd:citius33", Type: ledger.EntryDebit, AmountCents: nostroOpen, Currency: "USD"},
			{AccountID: "vostro:usd:deutdeff", Type: ledger.EntryCredit, AmountCents: req.Pacs009CoverMinor, Currency: "USD"},
			{AccountID: "equity:usd:treasury", Type: ledger.EntryCredit, AmountCents: 15_000_000_00, Currency: "USD"},
		},
	}); err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("prefund pacs.009.001.10 ledger: %w", err)
	}

	settleReq := ledger.Pacs009V10SettlementRequest{
		SettlementID:    "SETTLE-PACS009V10-COV-2026-01",
		Direction:       ledger.Pacs009V10OutboundNostro,
		NostroAccountID: "nostro:usd:citius33",
		VostroAccountID: "vostro:usd:deutdeff",
		RawXML:          rawXML,
		SettledAt:       fixedT0,
	}
	settleRes, err := ledger.SettlePacs009V10FITransfer(eng, settleReq)
	if err != nil {
		return V170BaselAndSettlementPillar{}, fmt.Errorf("SettlePacs009V10FITransfer: %w", err)
	}
	nostroAfter := eng.Balance("nostro:usd:citius33")
	vostroAfter := eng.Balance("vostro:usd:deutdeff")

	// Verify UETR-scoped idempotent replay leaves Nostro/Vostro balances strictly unchanged.
	replayRes, replayErr := ledger.SettlePacs009V10FITransfer(eng, settleReq)
	replayOK := replayErr == nil &&
		replayRes != nil &&
		replayRes.TrialBalanceOK &&
		eng.Balance("nostro:usd:citius33") == nostroAfter &&
		eng.Balance("vostro:usd:deutdeff") == vostroAfter

	bs, bsErr := eng.BalanceSheet("USD", fixedT0.Add(time.Second))
	bsOK := bsErr == nil && bs != nil && bs.Balanced
	xmlSum := sha256.Sum256(settleRes.CanonicalXML)

	return V170BaselAndSettlementPillar{
		IRRBB: irrbbRep,
		LCR:   lcrRep,
		NSFR:  nsfrRep,
		Pacs009V10: V170Pacs009CoverReport{
			SettlementID:         settleRes.SettlementID,
			MessageID:            settleRes.MessageID,
			Namespace:            parsedCov.Namespace,
			SettlementMethod:     settleRes.SettlementMethod,
			Direction:            string(settleRes.Direction),
			UETR:                 uetr,
			Currency:             settleRes.Currency,
			TotalSettledMinor:    settleRes.TotalSettledMinor,
			UnderlyingDebtor:     parsedCov.Transactions[0].UnderlyingCustomerTransfer.DebtorName,
			UnderlyingCreditor:   parsedCov.Transactions[0].UnderlyingCustomerTransfer.CreditorName,
			NostroClosingMinor:   nostroAfter,
			VostroClosingMinor:   vostroAfter,
			Legs:                 settleRes.Legs,
			CanonicalXMLSHA256:   hex.EncodeToString(xmlSum[:]),
			CanonicalXML:         string(settleRes.CanonicalXML),
			TrialBalanceOK:       settleRes.TrialBalanceOK,
			BalanceSheetBalanced: bsOK,
			IdempotentReplayOK:   replayOK,
		},
	}, nil
}

func runV170MicrostructureAndAuctionsPillar(req V170UnificationRequest) (V170MicrostructureAndAuctionsPillar, error) {
	ob := orderbook.NewL3OrderBook("EUR/USD")

	// Seed multi-level resting bids and asks, including an institutional Iceberg ask at 10852 ticks.
	restingOrders := []orderbook.L3Order{
		{ID: "BID-DEUT-L1-A", ParticipantID: "DEUTDEFFXXX", Side: "BUY", Price: 10850, TimeInForce: orderbook.GTC, DisplayQty: 1_200_000},
		{ID: "BID-BNPA-L1-B", ParticipantID: "BNPAFRPPXXX", Side: "BUY", Price: 10850, TimeInForce: orderbook.GTC, DisplayQty: 900_000},
		{ID: "BID-UBSW-L2", ParticipantID: "UBSWCHZH80A", Side: "BUY", Price: 10849, TimeInForce: orderbook.GTC, DisplayQty: 1_500_000},
		{ID: "BID-CITI-L3", ParticipantID: "CITIUS33XXX", Side: "BUY", Price: 10848, TimeInForce: orderbook.GTC, DisplayQty: 2_000_000},
		// Resting ask from DEUTDEFFXXX at 10851 that will be self-trade prevented when DEUTDEFFXXX sweeps!
		{ID: "ASK-DEUT-SELF", ParticipantID: "DEUTDEFFXXX", Side: "SELL", Price: 10851, TimeInForce: orderbook.GTC, DisplayQty: 500_000},
		// Resting Iceberg ask from CITIUS33XXX at 10852 (1.0M visible peak + 2.5M hidden reserve).
		{ID: "ASK-CITI-ICEBERG", ParticipantID: "CITIUS33XXX", Side: "SELL", Price: 10852, TimeInForce: orderbook.GTC, PeakDisplayQty: 1_000_000, DisplayQty: 1_000_000, HiddenReserveQty: 2_500_000},
		{ID: "ASK-HSBC-L2", ParticipantID: "MIDLGB22XXX", Side: "SELL", Price: 10853, TimeInForce: orderbook.GTC, DisplayQty: 1_800_000},
		{ID: "ASK-JPMC-L3", ParticipantID: "CHASUS33XXX", Side: "SELL", Price: 10854, TimeInForce: orderbook.GTC, DisplayQty: 2_400_000},
	}
	for _, ord := range restingOrders {
		if _, err := ob.SubmitOrder(ord); err != nil {
			return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("SubmitOrder(%s): %w", ord.ID, err)
		}
	}

	// In-place size-down modification on BID-DEUT-L1-A preserves FIFO head priority ahead of BID-BNPA-L1-B.
	modRep, err := ob.ModifyOrder(orderbook.L3ModifyRequest{
		OrderID:       "BID-DEUT-L1-A",
		NewPrice:      10850,
		NewDisplayQty: 1_000_000,
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("ModifyOrder: %w", err)
	}
	l1Bids := ob.QueueOrderIDsAtPrice("BUY", 10850)
	queuePreserved := modRep.PriorityPreserved && len(l1Bids) == 2 && l1Bids[0] == "BID-DEUT-L1-A" && l1Bids[1] == "BID-BNPA-L1-B"

	// Aggressive BUY from DEUTDEFFXXX at 10852 with STPCancelOldest:
	//   - Cancels resting ASK-DEUT-SELF (500k) via STP without wash-trading!
	//   - Sweeps 1,200,000 against ASK-CITI-ICEBERG at 10852, exhausting the initial 1.0M visible peak,
	//     triggering automatic Iceberg replenishment from hidden reserve, and filling 200k of the replenished tranche!
	execRep, err := ob.SubmitOrder(orderbook.L3Order{
		ID:            "BUY-DEUT-SWEEP-STP",
		ParticipantID: "DEUTDEFFXXX",
		Side:          "BUY",
		Price:         10852,
		TimeInForce:   orderbook.IOC,
		STPMode:       orderbook.STPCancelOldest,
		DisplayQty:    1_200_000,
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("SubmitOrder sweep: %w", err)
	}

	icebergReplenished := false
	for _, f := range execRep.Fills {
		if f.MakerReplenished {
			icebergReplenished = true
		}
	}
	var stpMakerCanceled int64
	for _, ev := range execRep.STPEvents {
		stpMakerCanceled += ev.MakerCanceledQty
	}
	iceSnap, ok := ob.GetOrder("ASK-CITI-ICEBERG")
	if !ok {
		return V170MicrostructureAndAuctionsPillar{}, errors.New("expected replenished ASK-CITI-ICEBERG to remain resting")
	}

	// Post additional resting bid liquidity to generate non-trivial multi-level OFI before microstructure + VWAP sweep.
	if _, err := ob.SubmitOrder(orderbook.L3Order{
		ID:            "BID-BARC-L1-BOOST",
		ParticipantID: "BARCGB22XXX",
		Side:          "BUY",
		Price:         10851,
		TimeInForce:   orderbook.GTC,
		DisplayQty:    1_400_000,
	}); err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("SubmitOrder boost: %w", err)
	}

	micro := orderbook.ComputeL3Microstructure(ob, 5)
	vwapRes, err := ob.VWAPExecutionSweep("BUY", req.TargetSweepQty)
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("VWAPExecutionSweep: %w", err)
	}

	// 2. Frequent Batch Auction (Budish-Cramton-Shim uniform clearing price + pro-rata tie-breaking).
	fbaOut, err := auction.ClearFrequentBatchAuction(auction.FrequentBatchConfig{
		BatchID:  "WMR-4PM-LDN-EURUSD-FBA-01",
		Symbol:   "EUR/USD",
		TickSize: 1,
		Orders: []auction.BatchOrder{
			{OrderID: "FBA-BUY-1", ParticipantID: "DEUTDEFFXXX", Side: "BUY", LimitPriceTicks: 10855, Quantity: 3_000_000},
			{OrderID: "FBA-BUY-2", ParticipantID: "BARCGB22XXX", Side: "BUY", LimitPriceTicks: 10852, Quantity: 2_500_000},
			{OrderID: "FBA-BUY-3", ParticipantID: "BNPAFRPPXXX", Side: "BUY", LimitPriceTicks: 10852, Quantity: 1_500_000},
			{OrderID: "FBA-SELL-1", ParticipantID: "CITIUS33XXX", Side: "SELL", LimitPriceTicks: 10849, Quantity: 2_800_000},
			{OrderID: "FBA-SELL-2", ParticipantID: "CHASUS33XXX", Side: "SELL", LimitPriceTicks: 10852, Quantity: 2_200_000},
			{OrderID: "FBA-SELL-3", ParticipantID: "UBSWCHZH80A", Side: "SELL", LimitPriceTicks: 10856, Quantity: 2_000_000},
		},
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("ClearFrequentBatchAuction: %w", err)
	}

	// 3. Multi-Unit US Treasury Reopening Auction (Uniform/Dutch vs Discriminatory with 35% dealer concentration cap).
	wiRateBps := int64(418)
	ustBids := []auction.TreasuryBid{
		{BidID: "UST-NC-PENSION", BidderID: "CALPERS-NC", NonCompetitive: true, Quantity: 100_000_000},
		// Aggressive primary dealer bid for $600M on a $1B offering -> trimmed by the 35% ($350M) dealer cap!
		{BidID: "UST-PD-CITI-AGG", BidderID: "CITIUS33XXX", RateBps: 415, Quantity: 600_000_000},
		{BidID: "UST-PD-JPMC-MID", BidderID: "CHASUS33XXX", RateBps: 418, Quantity: 320_000_000},
		{BidID: "UST-PD-BARC-STOP", BidderID: "BARCGB22XXX", RateBps: 421, Quantity: 280_000_000},
		{BidID: "UST-PD-DEUT-STOP", BidderID: "DEUTDEFFXXX", RateBps: 421, Quantity: 220_000_000},
		{BidID: "UST-PD-BNPA-OUT", BidderID: "BNPAFRPPXXX", RateBps: 425, Quantity: 250_000_000},
	}
	ustSingle, err := auction.ClearMultiUnitTreasuryAuction(auction.TreasuryAuctionConfig{
		AuctionID:         "UST-10Y-REOPEN-20261116-SINGLE",
		SecurityTerm:      "10Y-UST",
		Mechanism:         auction.TreasurySinglePrice,
		OfferingAmount:    1_000_000_000,
		MaxBidderShareBps: 3500, // 35% primary dealer cap
		WhenIssuedRateBps: &wiRateBps,
		Bids:              ustBids,
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("ClearMultiUnitTreasuryAuction(single): %w", err)
	}
	ustMulti, err := auction.ClearMultiUnitTreasuryAuction(auction.TreasuryAuctionConfig{
		AuctionID:         "UST-10Y-REOPEN-20261116-MULTI",
		SecurityTerm:      "10Y-UST",
		Mechanism:         auction.TreasuryMultiplePrice,
		OfferingAmount:    1_000_000_000,
		MaxBidderShareBps: 3500,
		WhenIssuedRateBps: &wiRateBps,
		Bids:              ustBids,
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("ClearMultiUnitTreasuryAuction(multi): %w", err)
	}
	var capTrimmed int64
	for _, alloc := range ustSingle.Allocations {
		capTrimmed += alloc.CapTrimmedQty
	}

	// 4. Combinatorial VCG Clarke-Pivot Truthfulness & Individual Rationality Verification over 3 FX swap tranches.
	vcgRep, err := auction.VerifyVCGProperties(auction.Config{
		NumItems: 3,
		Bids: []auction.PackageBid{
			{BidderID: "DEUTDEFFXXX", Items: []int{0, 1}, Value: 185.0},
			{BidderID: "BARCGB22XXX", Items: []int{2}, Value: 95.0},
			{BidderID: "CITIUS33XXX", Items: []int{0, 1, 2}, Value: 255.0},
			{BidderID: "BNPAFRPPXXX", Items: []int{1, 2}, Value: 170.0},
		},
	})
	if err != nil {
		return V170MicrostructureAndAuctionsPillar{}, fmt.Errorf("VerifyVCGProperties: %w", err)
	}

	return V170MicrostructureAndAuctionsPillar{
		Symbol:                   "EUR/USD",
		IcebergReplenished:       icebergReplenished,
		IcebergRemainingDisplay:  iceSnap.DisplayQty,
		IcebergRemainingHidden:   iceSnap.HiddenReserveQty,
		STPTriggeredCount:        len(execRep.STPEvents),
		STPMakerCanceledQty:      stpMakerCanceled,
		ModifiedQueuePreservedOK: queuePreserved,
		Microstructure:           micro,
		VWAPSweep:                vwapRes,
		FrequentBatchAuction:     fbaOut,
		TreasurySinglePrice:      ustSingle,
		TreasuryMultiplePrice:    ustMulti,
		DealerCapTrimmedUnits:    capTrimmed,
		VCGVerification:          vcgRep,
	}, nil
}

func runV170LakehouseAndAnalyticsPillar(
	ctx context.Context,
	sqlitePath string,
	req V170UnificationRequest,
) (V170LakehouseAndAnalyticsPillar, error) {
	// 1a. Moerkotte-Neumann DPccp Join-Order Optimizer across a 4-way institutional FX join star graph
	// (evaluates only the 11 connected subgraphs out of 2^4-1 = 15, skipping disconnected cross-products!).
	dpPlan, err := sqlite.PlanJoinOrderDP(
		[]sqlite.JoinRelationStats{
			{Name: "fx_spot_trades_v170", Alias: "t", RowCount: 250_000, FilterSelectivity: 0.12, HasPrimaryKey: true},
			{Name: "fx_l1_quotes_v170", Alias: "q", RowCount: 2_400_000, FilterSelectivity: 0.25, HasPrimaryKey: true},
			{Name: "nostro_settlement_legs", Alias: "s", RowCount: 180_000, FilterSelectivity: 0.15, HasPrimaryKey: true},
			{Name: "counterparty_csa_limits", Alias: "c", RowCount: 64, FilterSelectivity: 0.50, HasPrimaryKey: true},
		},
		[]sqlite.JoinEdgeSpec{
			{LeftRel: 0, RightRel: 3, Selectivity: 1.0 / 64.0, RightIndexed: true, RightAvgEqRows: 1.0, PredicateSummary: "t.cpty_bic = c.cpty_bic"},
			{LeftRel: 0, RightRel: 2, Selectivity: 1.0 / 180_000.0, LeftIndexed: true, RightIndexed: true, LeftAvgEqRows: 1.0, RightAvgEqRows: 1.0, PredicateSummary: "t.trade_id = s.trade_id"},
			{LeftRel: 0, RightRel: 1, Selectivity: 1.0 / 500_000.0, RightIndexed: true, RightAvgEqRows: 1.2, PredicateSummary: "t.corridor = q.corridor"},
		},
	)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("PlanJoinOrderDP: %w", err)
	}

	// 1b. Vectorized Columnar Blocked-Bloom Hash Join over desk CSA counterparty IDs vs spot blotter probe batch.
	buildBatch := sqlite.NewVectorizedBatch(
		4,
		[]string{"cpty_id", "cpty_bic"},
		[]sqlite.VectorColumnKind{sqlite.VectorColInt64, sqlite.VectorColString},
	)
	for idx, row := range []struct {
		id  int64
		bic string
	}{
		{1001, "DEUTDEFFXXX"},
		{1002, "BARCGB22XXX"},
		{1003, "CITIUS33XXX"},
		{1004, "BNPAFRPPXXX"},
	} {
		buildBatch.Columns[0].Int64s[idx] = row.id
		buildBatch.Columns[0].SetValid(idx)
		buildBatch.Columns[1].Strings[idx] = row.bic
		buildBatch.Columns[1].SetValid(idx)
	}
	buildBatch.RowCount = 4

	probeBatch := sqlite.NewVectorizedBatch(
		64,
		[]string{"cpty_id", "notional_usd_minor"},
		[]sqlite.VectorColumnKind{sqlite.VectorColInt64, sqlite.VectorColInt64},
	)
	for i := 0; i < 64; i++ {
		var cptyKey int64
		if i%8 == 0 {
			cptyKey = 1001 + int64((i/8)%4) // 8 matching trades
		} else {
			cptyKey = 90_000 + int64(i*37) // 56 non-matching ECN market-data noise probe keys pruned by Bloom filter
		}
		probeBatch.Columns[0].Int64s[i] = cptyKey
		probeBatch.Columns[0].SetValid(i)
		probeBatch.Columns[1].Int64s[i] = int64(1_000_000_00 + i*25_000_00)
		probeBatch.Columns[1].SetValid(i)
	}
	probeBatch.RowCount = 64

	_, bloomStats, err := sqlite.ExecuteVectorizedBloomHashJoin(
		[]*sqlite.VectorizedBatch{buildBatch}, 0,
		[]*sqlite.VectorizedBatch{probeBatch}, 0,
		[]int{0, 1}, []int{1},
		32,
	)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("ExecuteVectorizedBloomHashJoin: %w", err)
	}

	// 1c. SQL ASOF JOIN aligning FX spot trades to latest pre-trade L1 quotes + Vectorized ASOF parity check.
	isFileBacked := sqlitePath != "" && sqlitePath != ":memory:"
	if isFileBacked {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("mkdir sqlite dir for ASOF JOIN: %w", err)
		}
	}
	openPath := sqlitePath
	if strings.TrimSpace(openPath) == "" {
		openPath = ":memory:"
	}
	eng, err := sqlite.OpenEngine(openPath)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("open sqlite for ASOF JOIN: %w", err)
	}
	defer func() { _ = eng.Close() }()

	cntQR, cntErr := eng.Query(ctx, `SELECT COUNT(*) FROM fx_spot_trades_v170`)
	if cntErr != nil || len(cntQR.Rows) == 0 || cntQR.Rows[0][0].Int64() != 4 {
		if err := seedSQLiteV0140OnEngine(ctx, eng, isFileBacked); err != nil {
			return V170LakehouseAndAnalyticsPillar{}, err
		}
	}

	asofSQL := `SELECT t.trade_id, t.corridor, t.trade_ts_ns, t.exec_pips, t.notional_usd_minor,
	                   q.quote_id, q.quote_ts_ns, q.bid_pips, q.ask_pips
	              FROM fx_spot_trades_v170 t
	              ASOF JOIN fx_l1_quotes_v170 q
	                ON t.corridor = q.corridor AND t.trade_ts_ns >= q.quote_ts_ns
	             ORDER BY t.trade_id ASC`

	var asofExplainStep string
	expQR, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+asofSQL)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("EXPLAIN QUERY PLAN ASOF JOIN: %w", err)
	}
	for _, row := range expQR.Rows {
		if len(row) >= 4 {
			detail := row[3].AsString()
			if strings.Contains(detail, "ASOF JOIN") {
				asofExplainStep = detail
			}
		}
	}

	asofQR, err := eng.Query(ctx, asofSQL)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("query ASOF JOIN: %w", err)
	}
	alignedRows := make([]V170AlignedTradeQuoteRow, 0, len(asofQR.Rows))
	for _, row := range asofQR.Rows {
		if len(row) < 9 {
			return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("unexpected ASOF JOIN column count: %d", len(row))
		}
		r := V170AlignedTradeQuoteRow{
			TradeID:          row[0].Int64(),
			Corridor:         row[1].AsString(),
			TradeTsNs:        row[2].Int64(),
			ExecPips:         row[3].Int64(),
			NotionalUSDMinor: row[4].Int64(),
			QuoteID:          row[5].Int64(),
			QuoteTsNs:        row[6].Int64(),
			BidPips:          row[7].Int64(),
			AskPips:          row[8].Int64(),
		}
		r.QuoteAgeNs = r.TradeTsNs - r.QuoteTsNs
		alignedRows = append(alignedRows, r)
	}

	// Cross-check SQL ASOF JOIN against sqlite.ExecuteVectorizedAsofJoin!
	vecLeft := sqlite.NewVectorizedBatch(
		len(alignedRows),
		[]string{"trade_id", "corridor", "trade_ts_ns"},
		[]sqlite.VectorColumnKind{sqlite.VectorColInt64, sqlite.VectorColString, sqlite.VectorColInt64},
	)
	for i, r := range alignedRows {
		vecLeft.Columns[0].Int64s[i] = r.TradeID
		vecLeft.Columns[0].SetValid(i)
		vecLeft.Columns[1].Strings[i] = r.Corridor
		vecLeft.Columns[1].SetValid(i)
		vecLeft.Columns[2].Int64s[i] = r.TradeTsNs
		vecLeft.Columns[2].SetValid(i)
	}
	vecLeft.RowCount = len(alignedRows)

	vecRight := sqlite.NewVectorizedBatch(
		6,
		[]string{"quote_id", "corridor", "quote_ts_ns"},
		[]sqlite.VectorColumnKind{sqlite.VectorColInt64, sqlite.VectorColString, sqlite.VectorColInt64},
	)
	for i, qRow := range []struct {
		qid int64
		cor string
		ts  int64
	}{
		{101, "EUR/USD", 1763215200000100000},
		{102, "EUR/USD", 1763215200000250000},
		{103, "EUR/USD", 1763215200000500000},
		{201, "USD/JPY", 1763215200000120000},
		{202, "USD/JPY", 1763215200000400000},
		{301, "GBP/USD", 1763215200000300000},
	} {
		vecRight.Columns[0].Int64s[i] = qRow.qid
		vecRight.Columns[0].SetValid(i)
		vecRight.Columns[1].Strings[i] = qRow.cor
		vecRight.Columns[1].SetValid(i)
		vecRight.Columns[2].Int64s[i] = qRow.ts
		vecRight.Columns[2].SetValid(i)
	}
	vecRight.RowCount = 6

	vecAsofOut, err := sqlite.ExecuteVectorizedAsofJoin(
		[]*sqlite.VectorizedBatch{vecLeft},
		[]*sqlite.VectorizedBatch{vecRight},
		1, 2, 1, 2,
		false,
	)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("ExecuteVectorizedAsofJoin: %w", err)
	}
	asofParityOK := vecAsofOut != nil && vecAsofOut.RowCount == len(alignedRows)
	if asofParityOK {
		for i, r := range alignedRows {
			if vecAsofOut.Columns[3].Int64s[i] != r.QuoteID {
				asofParityOK = false
				break
			}
		}
	}

	// 2. Parquet v0.2.0 Columnar Tick Archive with SplitBlockBloomFilter Row-Group Pruning & Column Projection.
	pqSchema := []parquet.ColumnSchema{
		{Name: "tick_id", Type: parquet.ColInt64},
		{Name: "corridor", Type: parquet.ColString},
		{Name: "mid_price", Type: parquet.ColFloat64},
		{Name: "spread_tenths_pip", Type: parquet.ColInt64},
		{Name: "venue_audit_blob", Type: parquet.ColString},
	}
	pqWriter := parquet.NewColumnarTableWriter(pqSchema)
	pqWriter.SetBloomFPP(0.001)

	appendTickRG := func(ids []int64, baseCorridor string, baseMid float64) error {
		corridors := make([]string, len(ids))
		mids := make([]float64, len(ids))
		spreads := make([]int64, len(ids))
		blobs := make([]string, len(ids))
		for i, id := range ids {
			corridors[i] = baseCorridor
			mids[i] = math.Round((baseMid+float64(i)*0.0001)*100000) / 100000
			spreads[i] = 12 + int64(i%5)
			blobs[i] = fmt.Sprintf("ECN-EBS-LD4-TICK-%d-AUDIT-TRAIL", id)
		}
		return pqWriter.WriteRowGroup(parquet.ColumnarRowGroupBatch{
			NumRows: len(ids),
			Int64Cols: map[string][]int64{
				"tick_id":           ids,
				"spread_tenths_pip": spreads,
			},
			Float64Cols: map[string][]float64{
				"mid_price": mids,
			},
			StringCols: map[string][]string{
				"corridor":         corridors,
				"venue_audit_blob": blobs,
			},
		})
	}

	// RG0: [1000..1031] -> ZoneMapPruned for target 2051
	rg0 := make([]int64, 32)
	for i := range rg0 {
		rg0[i] = 1000 + int64(i)
	}
	// RG1: EVEN IDs [2000, 2002, ..., 2198] -> ZoneMap [2000..2198] overlaps odd target 2051, so SplitBlockBloomFilter prunes RG1!
	rg1Even := make([]int64, 100)
	for i := range rg1Even {
		rg1Even[i] = 2000 + int64(i*2)
	}
	// RG2: ODD IDs [2001, 2003, ..., 2199] (or containing req.ParquetTargetTickID) -> Scanned & matched!
	rg2Odd := make([]int64, 100)
	hasTarget := false
	for i := range rg2Odd {
		rg2Odd[i] = 2001 + int64(i*2)
		if rg2Odd[i] == req.ParquetTargetTickID {
			hasTarget = true
		}
	}
	if !hasTarget {
		rg2Odd[len(rg2Odd)-1] = req.ParquetTargetTickID
	}
	// RG3: [3000..3031] -> ZoneMapPruned for target 2051
	rg3 := make([]int64, 32)
	for i := range rg3 {
		rg3[i] = 3000 + int64(i)
	}
	for idx, slice := range [][]int64{rg0, rg1Even, rg2Odd, rg3} {
		cor := "EUR/USD"
		mid := 1.0850
		if idx == 1 {
			cor = "USD/JPY"
			mid = 152.4000
		} else if idx == 3 {
			cor = "GBP/USD"
			mid = 1.2680
		}
		if err := appendTickRG(slice, cor, mid); err != nil {
			return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("WriteRowGroup(%d): %w", idx, err)
		}
	}

	pqBytes, err := pqWriter.Bytes()
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("pqWriter.Bytes: %w", err)
	}
	pqSHA := sha256.Sum256(pqBytes)

	scanner, err := parquet.NewColumnarTableScanner(pqBytes)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("NewColumnarTableScanner: %w", err)
	}
	projCols := []string{"tick_id", "corridor", "mid_price"}
	scanRes, err := scanner.Scan(parquet.ColumnarScanOptions{
		ProjectedColumns: projCols,
		Predicates:       []parquet.ColumnPredicate{parquet.EqInt64("tick_id", req.ParquetTargetTickID)},
	})
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("scanner.Scan: %w", err)
	}
	var matchedCorridor string
	var matchedMid float64
	if len(scanRes.Rows) > 0 {
		matchedCorridor, _ = scanRes.Rows[0]["corridor"].(string)
		matchedMid, _ = scanRes.Rows[0]["mid_price"].(float64)
	}

	// 3. Roaring64Bitmap v0.2.0 Multi-Epoch 64-Bit Trade Index Set Analytics.
	bmCLS := roaring.NewRoaring64Bitmap()
	bmPB := roaring.NewRoaring64Bitmap()
	const epochEU = uint64(1) << 34
	const epochNY = uint64(7) << 36
	bmCLS.AddRange(epochEU+10_000, epochEU+11_500) // RLE Run container in EU epoch
	bmCLS.AddRange(epochNY+50_000, epochNY+50_800) // RLE Run container in NY epoch
	for i := uint64(0); i < 200; i++ {
		bmCLS.Add(epochNY + 90_000 + i*3) // Sparse Array container
	}

	bmPB.AddRange(epochEU+10_500, epochEU+12_000)
	bmPB.AddRange(epochNY+50_400, epochNY+51_200)
	for i := uint64(0); i < 200; i++ {
		bmPB.Add(epochNY + 90_000 + i*6)
	}

	roaringWire, err := bmCLS.MarshalBinary()
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("bmCLS.MarshalBinary: %w", err)
	}
	roaringSHA := sha256.Sum256(roaringWire)

	// 4. Erasure v0.2.0 Azure-Style LRC(6, 2, 2) Cold WAL Stripe + Silent Bit-Rot Algebraic Scrub.
	lrcCodec, err := erasure.NewLRCCodec(6, 2, 2)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("NewLRCCodec: %w", err)
	}
	const shardBytes = 512
	walPayload := make([]byte, 6*shardBytes)
	for i := 0; i < 6; i++ {
		hdr := fmt.Sprintf("RAWGO-V170-COLD-WAL-SHARD-%02d|DESK=%s|AUDIT=%s|", i, DeskID, dpPlan.Operator)
		copy(walPayload[i*shardBytes:], []byte(hdr))
		for b := len(hdr); b < shardBytes; b++ {
			walPayload[i*shardBytes+b] = byte((i*31 + b*17 + 0x5A) & 0xFF)
		}
	}
	walOrigSHA := sha256.Sum256(walPayload)

	shards := make([][]byte, lrcCodec.TotalShards())
	for d := 0; d < 6; d++ {
		shards[d] = make([]byte, shardBytes)
		copy(shards[d], walPayload[d*shardBytes:(d+1)*shardBytes])
	}
	if err := lrcCodec.EncodeShards(shards); err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("lrcCodec.EncodeShards: %w", err)
	}
	_ = erasure.ComputeStripeSeals(shards)

	// 4a. Single-shard failure repaired locally reading ONLY O(k/l) = 3 local-group peers!
	clear(shards[1])
	localPeersRead, err := lrcCodec.RepairSingleShardLocal(shards, 1)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("RepairSingleShardLocal: %w", err)
	}

	// 4b. Unannounced silent bit-rot injected into data shard 4 (with nil seals to prove pure GF(2^8) syndrome localization!).
	shards[4][19] ^= 0xA5
	shards[4][277] ^= 0x3C
	scrubAudit, err := lrcCodec.ScrubAndLocateCorruptedShard(shards, nil)
	if err != nil {
		return V170LakehouseAndAnalyticsPillar{}, fmt.Errorf("ScrubAndLocateCorruptedShard: %w", err)
	}

	rebuiltWAL := make([]byte, 0, 6*shardBytes)
	for d := 0; d < 6; d++ {
		rebuiltWAL = append(rebuiltWAL, shards[d]...)
	}
	rebuiltSHA := sha256.Sum256(rebuiltWAL)

	return V170LakehouseAndAnalyticsPillar{
		DPccpLeafOrder:             dpPlan.LeafOrder,
		DPccpOperator:              string(dpPlan.Operator),
		DPccpEstimatedRows:         math.Round(dpPlan.EstimatedRows*1e6) / 1e6,
		DPccpTotalCost:             math.Round(dpPlan.TotalCost*1e6) / 1e6,
		DPccpConnectedSubgraphs:    dpPlan.ConnectedSubgraphsEvaluated,
		DPccpComplementPairs:       dpPlan.ComplementPairsEvaluated,
		VectorizedBloomJoinStats:   bloomStats,
		AsofExplainPlanStep:        asofExplainStep,
		AsofAlignedRows:            alignedRows,
		AsofVectorizedParityOK:     asofParityOK,
		ParquetArchiveBytes:        len(pqBytes),
		ParquetArchiveSHA256:       hex.EncodeToString(pqSHA[:]),
		ParquetTotalRowGroups:      scanRes.Stats.TotalRowGroups,
		ParquetZoneMapPruned:       scanRes.Stats.ZoneMapPruned,
		ParquetBloomPruned:         scanRes.Stats.BloomPruned,
		ParquetRowGroupsScanned:    scanRes.Stats.RowGroupsScanned,
		ParquetRowsReturned:        len(scanRes.Rows),
		ParquetProjectedCols:       projCols,
		ParquetMatchedCorridor:     matchedCorridor,
		ParquetMatchedMidPrice:     matchedMid,
		Roaring64CLSCount:          bmCLS.Cardinality(),
		Roaring64PrimeBrokerCount:  bmPB.Cardinality(),
		Roaring64IntersectionCount: bmCLS.AndCardinality(bmPB),
		Roaring64UnionCount:        bmCLS.OrCardinality(bmPB),
		Roaring64XorCount:          bmCLS.OrCardinality(bmPB) - bmCLS.AndCardinality(bmPB),
		Roaring64JaccardIndex:      math.Round(bmCLS.JaccardIndex(bmPB)*1e9) / 1e9,
		Roaring64WireBytes:         len(roaringWire),
		Roaring64WireSHA256:        hex.EncodeToString(roaringSHA[:]),
		WALStripeDataShards:        lrcCodec.DataShards(),
		WALStripeLocalGroups:       lrcCodec.LocalGroups(),
		WALStripeGlobalParity:      lrcCodec.GlobalParityShards(),
		WALLocalRepairPeersRead:    localPeersRead,
		WALSilentCorruptionAudit:   scrubAudit,
		WALPayloadSHA256:           hex.EncodeToString(walOrigSHA[:]),
		WALPostRepairExactMatch:    rebuiltSHA == walOrigSHA,
	}, nil
}

func deterministicSeedBytes(domain string, n int) []byte {
	out := make([]byte, 0, n)
	for ctr := uint32(0); len(out) < n; ctr++ {
		h := sha256.New()
		h.Write([]byte("rawgo-v170-deterministic-seed:"))
		h.Write([]byte(domain))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], ctr)
		h.Write(b[:])
		out = append(out, h.Sum(nil)...)
	}
	return out[:n]
}

func runV170ZeroTrustPQPrivacyPillar(req V170UnificationRequest, irrbbAuditHex string) (V170ZeroTrustPQPrivacyPillar, error) {
	// 1. Direct FIPS 204 ML-DSA-65 deterministic attestation over the IRRBB supervisory audit digest.
	var mldsaSeed [32]byte
	copy(mldsaSeed[:], deterministicSeedBytes("pqc-mldsa65-treasury-attestor", 32))
	mldsaKP, err := pqc.DeriveMLDSAKeyPairFromSeed(pqc.MLDSA65, mldsaSeed)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("DeriveMLDSAKeyPairFromSeed: %w", err)
	}
	attestMsg := []byte("RAWGO-V170-IRRBB-ATTEST:" + irrbbAuditHex)
	mldsaSig, err := pqc.SignMLDSA(mldsaKP, attestMsg, "rawgo-fx-treasury-v170-mldsa", true)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("SignMLDSA: %w", err)
	}
	mldsaVerifyErr := pqc.VerifyMLDSA(pqc.MLDSA65, mldsaKP.PublicKeyBytes, attestMsg, mldsaSig, "rawgo-fx-treasury-v170-mldsa")
	mldsaSigSum := sha256.Sum256(mldsaSig)

	// 2. Composite Hybrid PQ JWT (MLDSA65-Ed25519) + Sender-Constrained PQ-DPoP + RFC 9180 HPKE Token Envelope.
	issuerKP, err := auth.DeriveCompositePQKeyPair(deterministicSeedBytes("auth-composite-pq-issuer-v170", 64))
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("DeriveCompositePQKeyPair(issuer): %w", err)
	}
	holderKP, err := auth.DeriveCompositePQKeyPair(deterministicSeedBytes("auth-composite-pq-holder-v170", 64))
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("DeriveCompositePQKeyPair(holder): %w", err)
	}
	fixedUnix := int64(1794837600) // 2026-11-16T14:00:00Z
	fixedNow := time.Unix(fixedUnix, 0).UTC()

	claims := map[string]any{
		"iss":     "https://id.rawgo.internal/treasury",
		"sub":     "dealer:elena.vance@rawgus33",
		"aud":     "https://treasury.rawgo.internal/api/treasury/v170-unification",
		"desk_id": DeskID,
		"scope":   "treasury:irrbb:execute treasury:pacs009v10:settle",
		"iat":     fixedUnix,
		"nbf":     fixedUnix - 30,
		"exp":     fixedUnix + 900,
	}
	holderJKT, err := auth.BindCompositePQConfirmationJKT(claims, holderKP)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("BindCompositePQConfirmationJKT: %w", err)
	}

	jwtToken, err := auth.SignCompositePQJWT(issuerKP, claims, &auth.CompositePQSignOptions{
		Deterministic: true,
		Context:       "rawgo-fx-treasury-v170",
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("SignCompositePQJWT: %w", err)
	}

	targetURI := "https://treasury.rawgo.internal/api/treasury/v170-unification"
	dpopNonce := "nonce-v170-cls-window-20261116"
	dpopProof, err := auth.CreatePQDPoPProof(holderKP, auth.PQDPoPProofOptions{
		Method:        http.MethodPost,
		TargetURI:     targetURI,
		AccessToken:   jwtToken,
		Nonce:         dpopNonce,
		JWTID:         "dpop-jti-v170-0001",
		IssuedAt:      fixedNow,
		Deterministic: true,
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("CreatePQDPoPProof: %w", err)
	}

	hpkePub, hpkePriv, err := auth.DeriveHPKERecipientKeyPair(nil, deterministicSeedBytes("auth-hpke-gateway-v170", 32))
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("DeriveHPKERecipientKeyPair: %w", err)
	}

	bundlePayload, err := json.Marshal(map[string]string{
		"access_token": jwtToken,
		"dpop_proof":   dpopProof,
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, err
	}
	tokenCtx := auth.HPKETokenContext{
		Issuer:     "https://id.rawgo.internal/treasury",
		Audience:   targetURI,
		Purpose:    "pq-composite-jwt+dpop-v170",
		Additional: []byte("req-v170-unification-0001"),
	}
	sealedEnv, err := auth.SealHPKETokenEnvelope(hpkePub, bundlePayload, tokenCtx, &auth.HPKESealOptions{
		KID: "hpke-fx-gateway-xwing-v170",
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("SealHPKETokenEnvelope: %w", err)
	}
	compactEnv, err := sealedEnv.EncodeCompact()
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("EncodeCompact: %w", err)
	}
	decodedEnv, err := auth.DecodeHPKETokenEnvelopeCompact(compactEnv)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("DecodeHPKETokenEnvelopeCompact: %w", err)
	}
	openedBytes, err := auth.OpenHPKETokenEnvelope(hpkePriv, decodedEnv, tokenCtx)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("OpenHPKETokenEnvelope: %w", err)
	}
	var openedBundle map[string]string
	if err := json.Unmarshal(openedBytes, &openedBundle); err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, err
	}

	verifiedJWT, err := auth.VerifyCompositePQJWT(openedBundle["access_token"], issuerKP.PublicKey(), auth.CompositePQVerifyOptions{
		Context:          "rawgo-fx-treasury-v170",
		ExpectedIssuer:   "https://id.rawgo.internal/treasury",
		ExpectedAudience: targetURI,
		Now:              func() time.Time { return fixedNow },
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("VerifyCompositePQJWT: %w", err)
	}

	httpReq, err := http.NewRequest(http.MethodPost, targetURI, nil)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, err
	}
	httpReq.Header.Set("Authorization", "DPoP "+openedBundle["access_token"])
	httpReq.Header.Set("DPoP", openedBundle["dpop_proof"])

	verifiedDPoP, err := auth.VerifyPQDPoPProof(httpReq, auth.PQDPoPVerifyOptions{
		ExpectedMethod:      http.MethodPost,
		ExpectedHTU:         targetURI,
		ExpectedAccessToken: openedBundle["access_token"],
		ExpectedJKT:         holderJKT,
		ExpectedTokenClaims: verifiedJWT.Claims,
		RequireNonce:        true,
		ExpectedNonce:       dpopNonce,
		DisableReplayCache:  true,
		Now:                 func() time.Time { return fixedNow },
	})
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("VerifyPQDPoPProof: %w", err)
	}

	// Verify BOTH classical-only and PQ-only signature component forgeries are strictly rejected!
	classicalForgeryRejected, pqForgeryRejected := verifyCompositeComponentForgeryRejection(jwtToken, issuerKP.PublicKey(), fixedNow, targetURI)

	jwtSum := sha256.Sum256([]byte(jwtToken))
	dpopSum := sha256.Sum256([]byte(dpopProof))

	// 3. Recursive Path-ORAM v0.2.0 Oblivious Counterparty Credit Limit Vault + Active Tamper Rejection.
	oramKey := deterministicSeedBytes("oram-aes256gcm-cpty-limits-v170", 32)
	recORAM, err := oram.NewRecursivePathORAM(64, 64, oram.DefaultBucketSizeZ, 4, 4, oramKey)
	if err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("NewRecursivePathORAM: %w", err)
	}
	cptyLimits := []struct {
		blockID  int
		bic      string
		limitUSD int64
	}{
		{3, "DEUTDEFFXXX", 450_000_000_00},
		{17, "BARCGB22XXX", 380_000_000_00},
		{29, "CITIUS33XXX", 620_000_000_00},
		{54, "BNPAFRPPXXX", 350_000_000_00},
	}
	secretMarkers := make([][]byte, 0, len(cptyLimits))
	for _, item := range cptyLimits {
		rec := fmt.Sprintf("CPTY_LIMIT|%s|%015d|CONFIDENTIAL", item.bic, item.limitUSD)
		secretMarkers = append(secretMarkers, []byte(rec))
		if _, err := recORAM.Write(item.blockID, []byte(rec)); err != nil {
			return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("recORAM.Write(%d): %w", item.blockID, err)
		}
	}

	// Oblivious reads (including repeated hot-key reads on block 3) must return exact decrypted records
	// while re-randomizing server paths and leaking 0 plaintext bytes on server buckets.
	obliviousOK := true
	var aggLimit int64
	verifiedBICs := make([]string, 0, len(cptyLimits))
	for pass := 0; pass < 2; pass++ {
		for _, item := range cptyLimits {
			got, _, rErr := recORAM.Read(item.blockID)
			if rErr != nil {
				return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("recORAM.Read(%d): %w", item.blockID, rErr)
			}
			wantPrefix := fmt.Sprintf("CPTY_LIMIT|%s|%015d|CONFIDENTIAL", item.bic, item.limitUSD)
			if !strings.HasPrefix(string(got), wantPrefix) {
				obliviousOK = false
			}
			if pass == 0 {
				aggLimit += item.limitUSD
				verifiedBICs = append(verifiedBICs, item.bic)
			}
		}
	}

	serverLeaks := 0
	if ctRoot, err := recORAM.ServerBucketCiphertext(recORAM.RecursionDepth()-1, 1); err == nil {
		for _, m := range secretMarkers {
			if bytes.Contains(ctRoot, m) {
				serverLeaks++
			}
		}
	}
	oramStats := recORAM.Stats()

	// Active storage tamper on root bucket (node 1, always on every root-to-leaf path!) must fail AES-256-GCM authentication.
	if err := recORAM.TamperServerBucketByte(oramStats.RecursionDepth-1, 1, 16); err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("TamperServerBucketByte: %w", err)
	}
	_, _, tamperErr := recORAM.Read(cptyLimits[0].blockID)
	tamperRejected := errors.Is(tamperErr, oram.ErrBucketAuthenticationFailed)

	// 4. Mironov Rényi Differential Privacy (RDPAccountant) for Regulatory Blotter Analytics Queries.
	rdpAcc := privacy.NewRDPAccountant()
	if err := rdpAcc.RecordGaussianMechanism(4.0, 1.0); err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("RecordGaussianMechanism: %w", err)
	}
	if err := rdpAcc.RecordSubsampledGaussian(0.05, 2.5, 20); err != nil {
		return V170ZeroTrustPQPrivacyPillar{}, fmt.Errorf("RecordSubsampledGaussian: %w", err)
	}
	approxEps, optAlpha := rdpAcc.ConvertToApproxDP(req.PrivacyDelta)
	roundedEps := math.Round(approxEps*1e9) / 1e9

	return V170ZeroTrustPQPrivacyPillar{
		MLDSALevel:                 string(pqc.MLDSA65),
		MLDSAPublicKeyBytes:        len(mldsaKP.PublicKeyBytes),
		MLDSASignatureBytes:        len(mldsaSig),
		MLDSADeterministicSigSHA:   hex.EncodeToString(mldsaSigSum[:]),
		MLDSAVerifiedOK:            mldsaVerifyErr == nil,
		CompositeAlgorithm:         auth.AlgMLDSA65Ed25519,
		IssuerKID:                  issuerKP.KID,
		HolderConfirmationJKT:      holderJKT,
		CompositeJWTSHA256:         hex.EncodeToString(jwtSum[:]),
		PQDPoPProofSHA256:          hex.EncodeToString(dpopSum[:]),
		PQDPoPAccessTokenHash:      verifiedDPoP.AccessTokenHash,
		HPKEVersion:                decodedEnv.Version,
		HPKEKID:                    decodedEnv.KID,
		HPKEKEMID:                  decodedEnv.KEMID,
		HPKEKDFID:                  decodedEnv.KDFID,
		HPKEAEADID:                 decodedEnv.AEADID,
		HPKEEncapsulatedKeyBytes:   len(decodedEnv.EncapsulatedKey),
		HPKECiphertextBytes:        len(decodedEnv.Ciphertext),
		CompositeJWTAndDPoPOK:      verifiedJWT != nil && verifiedDPoP != nil,
		ClassicalOnlyForgeryReject: classicalForgeryRejected,
		PQOnlyForgeryReject:        pqForgeryRejected,
		ORAMRecursionDepth:         oramStats.RecursionDepth,
		ORAMClientPosMapBytes:      oramStats.ClientPositionMapBytes,
		ORAMCounterpartiesVerified: verifiedBICs,
		ORAMAggregateLimitUSDMinor: aggLimit,
		ORAMPlaintextServerLeaks:   serverLeaks,
		ORAMObliviousReadsOK:       obliviousOK,
		ORAMActiveTamperRejected:   tamperRejected,
		RDPCompositions:            rdpAcc.Compositions(),
		RDPTargetDelta:             req.PrivacyDelta,
		RDPApproxEpsilon:           roundedEps,
		RDPOptimalAlpha:            optAlpha,
		RDPBudgetCompliant:         roundedEps > 0 && roundedEps < 2.5,
	}, nil
}

func verifyCompositeComponentForgeryRejection(
	jwtToken string,
	pub *auth.CompositePQPublicKey,
	fixedNow time.Time,
	expectedAud string,
) (classicalForgeryRejected bool, pqForgeryRejected bool) {
	parts := strings.Split(jwtToken, ".")
	if len(parts) != 3 {
		return false, false
	}
	sigSeg := []byte(parts[2])
	if len(sigSeg) < 128 {
		return false, false
	}
	mutateChar := func(b byte) byte {
		if b == 'A' {
			return 'B'
		}
		return 'A'
	}

	// Mutate near the end of base64url signature (inside the 64-byte trailing Ed25519 signature component).
	edTampered := append([]byte(nil), sigSeg...)
	edTampered[len(edTampered)-4] = mutateChar(edTampered[len(edTampered)-4])
	tokEdBad := parts[0] + "." + parts[1] + "." + string(edTampered)
	_, errEd := auth.VerifyCompositePQJWT(tokEdBad, pub, auth.CompositePQVerifyOptions{
		Context:          "rawgo-fx-treasury-v170",
		ExpectedAudience: expectedAud,
		Now:              func() time.Time { return fixedNow },
	})

	// Mutate near the start of base64url signature (inside the leading 3309-byte ML-DSA-65 signature component).
	pqTampered := append([]byte(nil), sigSeg...)
	pqTampered[12] = mutateChar(pqTampered[12])
	tokPQBad := parts[0] + "." + parts[1] + "." + string(pqTampered)
	_, errPQ := auth.VerifyCompositePQJWT(tokPQBad, pub, auth.CompositePQVerifyOptions{
		Context:          "rawgo-fx-treasury-v170",
		ExpectedAudience: expectedAud,
		Now:              func() time.Time { return fixedNow },
	})

	return errEd != nil, errPQ != nil
}

// V170UnificationPayload returns a shallow copy of book.V170Unification stamped with the requested mode
// ("standalone" or "mvc") for bit-exact standalone ⇄ MVC parity.
func V170UnificationPayload(book *TreasuryBook, mode string) *V170TreasuryUnificationReport {
	if book == nil || book.V170Unification == nil {
		return nil
	}
	cp := *book.V170Unification
	if strings.TrimSpace(mode) != "" {
		cp.Mode = mode
	}
	return &cp
}

// V170TCPPayload returns the compact FXTK V170 wire response shared by standalone and MVC TCP handlers.
func V170TCPPayload(book *TreasuryBook) map[string]any {
	u := book.V170Unification
	return map[string]any{
		"desk_id":                     DeskID,
		"wire_magic":                  CustomTCPMagic4,
		"version":                     u.Version,
		"irrbb_max_eve_loss_minor":    u.BaselAndSettlement.IRRBB.MaxEVELossMinor,
		"irrbb_max_eve_scenario":      u.BaselAndSettlement.IRRBB.MaxEVEShockScenario,
		"irrbb_outlier_breached":      u.BaselAndSettlement.IRRBB.OutlierBreached,
		"basel_lcr_bps":               u.BaselAndSettlement.LCR.LCRBps,
		"basel_nsfr_bps":              u.BaselAndSettlement.NSFR.NSFRBps,
		"pacs009_v10_settled_minor":   u.BaselAndSettlement.Pacs009V10.TotalSettledMinor,
		"l3_microprice_ticks":         u.MicrostructureAndAuctions.Microstructure.MicropriceTicks,
		"fba_clearing_price_ticks":    u.MicrostructureAndAuctions.FrequentBatchAuction.ClearingPriceTicks,
		"ust_single_stop_out_bps":     u.MicrostructureAndAuctions.TreasurySinglePrice.StopOutRateBps,
		"asof_aligned_trade_count":    len(u.LakehouseAndAnalytics.AsofAlignedRows),
		"parquet_bloom_pruned":        u.LakehouseAndAnalytics.ParquetBloomPruned,
		"roaring64_jaccard":           u.LakehouseAndAnalytics.Roaring64JaccardIndex,
		"wal_lrc_repaired":            u.LakehouseAndAnalytics.WALPostRepairExactMatch,
		"pq_composite_jwt_dpop_ok":    u.ZeroTrustPQAndPrivacy.CompositeJWTAndDPoPOK,
		"oram_oblivious_reads_ok":     u.ZeroTrustPQAndPrivacy.ORAMObliviousReadsOK,
		"rdp_approx_epsilon":          u.ZeroTrustPQAndPrivacy.RDPApproxEpsilon,
		"all_invariants_verified":     u.AllInvariantsVerified,
		"v170_audit_digest_sha256":    u.AuditDigestSHA256,
	}
}

// HandleV170UnificationHTTP serves GET and POST /api/treasury/v170-unification deterministically
// for both standalone HTTP server and MVC controller routes.
func HandleV170UnificationHTTP(book *TreasuryBook, mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet || r.Body == nil {
			_ = json.NewEncoder(w).Encode(V170UnificationPayload(book, mode))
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
			_ = json.NewEncoder(w).Encode(V170UnificationPayload(book, mode))
			return
		}
		var req V170UnificationRequest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid v1.7.0 request JSON: " + err.Error()})
			return
		}
		rep, err := ExecuteV170TreasuryUnification(r.Context(), book.SQLitePath, mode, req)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	}
}
