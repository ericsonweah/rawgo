// Package standalone implements the Global FX Treasury & Atomic CLS-Style PvP Clearing Desk
// using ONLY RawGo's self-contained primitives (auth, deploy, ledger, router, security, sqlite,
// unified, view) and the Go standard library — with ZERO import of github.com/ericsonweah/rawgo/mvc.
//
// Both standalone.TreasuryServer and the mvc.App showcase in examples/global-fx-treasury/main.go
// execute the exact same deterministic Nostro funding, multi-currency FX quotes, CLS-style atomic
// Payment-versus-Payment (PvP) settlements, ISO 20022 pacs.009.001.08 / camt.053.001.08 / camt.054.001.08
// flows, Nostro statement reconciliation, Basel III BCBS 248 intraday liquidity stress simulation,
// pure-Go SQLite v0.8.0 sqlite_stat4 + AUTOMATIC COVERING INDEX + FTS5 NEAR/UNINDEXED analytics,
// and Blade SSR/hydration templates so standalone↔MVC parity is verified bit-for-bit.
package standalone

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

const (
	// InstitutionBIC is the canonical SWIFT BICFI for the Global FX Treasury showcase desk.
	InstitutionBIC = "RAWGUS33XXX"
	// InstitutionName is the legal institution name in ISO 20022 pacs.009 messages.
	InstitutionName = "RawGo Sovereign FX Treasury Bank NA"
	// DeskID identifies the G10 FX desk across ledger, SQLite analytics, and Blade views.
	DeskID = "FX-G10-CLS"
	// CustomTCPMagic4 is the 4-byte wire frame magic ("FXTK") multiplexed on the unified TCP port.
	CustomTCPMagic4 = "FXTK"
)

// TicketView represents one executed or guardrailed FX PvP ticket rendered by <x-fx-ticket>.
type TicketView struct {
	ID              string `json:"id"`
	UETR            string `json:"uetr"`
	Pair            string `json:"pair"`
	Rail            string `json:"rail"`
	Status          string `json:"status"`
	SoldLabel       string `json:"soldLabel"`
	BoughtLabel     string `json:"boughtLabel"`
	RateLabel       string `json:"rateLabel"`
	CounterpartyBIC string `json:"counterpartyBIC"`
}

// CorridorAnalyticsRow captures a SQLite v0.8.0 multi-table join + GROUPS window analytics row.
type CorridorAnalyticsRow struct {
	DealID            int64  `json:"deal_id"`
	Corridor          string `json:"corridor"`
	CounterpartyBIC   string `json:"counterparty_bic"`
	Rail              string `json:"rail"`
	TierBand          int64  `json:"tier_band"`
	SpreadPnLBps      int64  `json:"spread_pnl_bps"`
	PeerBandPnLBpsSum int64  `json:"peer_band_pnl_bps_sum"`
	SettlementCutoff  string `json:"settlement_cutoff,omitempty"`
}

// CommentarySearchHit represents a SQLite v0.8.0 FTS5 NEAR/^ + AUTOMATIC COVERING INDEX search result.
type CommentarySearchHit struct {
	RowID            int64   `json:"rowid"`
	Corridor         string  `json:"corridor"`
	CounterpartyBIC  string  `json:"counterparty_bic"`
	Commentary       string  `json:"commentary"`
	NostroAgent      string  `json:"nostro_agent"`
	SettlementCutoff string  `json:"settlement_cutoff"`
	BM25Score        float64 `json:"bm25_score"`
}

// TreasuryBook holds the deterministic multi-currency FX Treasury state, ISO 20022 pacs.009 / camt.053 / camt.054 payloads,
// Nostro reconciliation report, BCBS 248 intraday liquidity stress report, zero-Herstatt-risk proof, revaluation report,
// and SQLite v0.8.0 analytics snapshot.
type TreasuryBook struct {
	Desk                        *ledger.FXTreasuryDesk                      `json:"-"`
	SQLitePath                  string                                      `json:"-"`
	Snapshot                    ledger.FXTreasurySnapshot                   `json:"snapshot"`
	Revaluation                 *ledger.FXRevaluationReport                 `json:"revaluation"`
	EURUSDPvP                   *ledger.PvPSettlementResult                 `json:"eurusd_pvp"`
	GBPUSDPvP                   *ledger.PvPSettlementResult                 `json:"gbpusd_pvp"`
	USDJPYPvP                   *ledger.PvPSettlementResult                 `json:"usdjpy_pvp"`
	AbortedHerstattCheck        *ledger.PvPSettlementResult                 `json:"aborted_herstatt_check"`
	SampleOutboundPacs009       string                                      `json:"sample_outbound_pacs009"`
	EURCamt053XML               string                                      `json:"eur_camt053_xml"`
	EURNostroReconcile          *ledger.NostroReconcileReport               `json:"eur_nostro_reconcile"`
	USDCamt054XML               string                                      `json:"usd_camt054_xml"`
	USDCamt054Ingest            *ledger.Camt054IngestResult                 `json:"usd_camt054_ingest"`
	EURIntradayStress           *ledger.IntradayLiquidityReport             `json:"eur_intraday_stress"`
	ZeroHerstattVerified        bool                                        `json:"zero_herstatt_verified"`
	LedgerSequence              int64                                       `json:"ledger_sequence"`
	Tickets                     []TicketView                                `json:"tickets"`
	AnalyticsRows               []CorridorAnalyticsRow                      `json:"analytics_rows"`
	JoinExplainFirstStep        string                                      `json:"join_explain_first_step"`
	AutoIndexExplainStep        string                                      `json:"auto_index_explain_step"`
	MergeJoinExplainStep        string                                      `json:"merge_join_explain_step"`
	BloomJoinExplainStep        string                                      `json:"bloom_join_explain_step"`
	JSONBAuditCount             int                                         `json:"jsonb_audit_count"`
	PageChecksumRoot            string                                      `json:"page_checksum_root"`
	Stat4SampleCount            int                                         `json:"stat4_sample_count"`
	MultilateralNetting         *ledger.MultilateralNettingReport           `json:"multilateral_netting"`
	NettingSettlement           *ledger.MultilateralNettingSettlementResult `json:"netting_settlement"`
	CSAVariationMargin          *ledger.CSAVariationMarginResult            `json:"csa_variation_margin"`
	CSACollateralPost           *ledger.CSACollateralTransferResult         `json:"csa_collateral_post"`
	Colr003XML                  string                                      `json:"colr003_xml"`
	Colr004XML                  string                                      `json:"colr004_xml"`
	UMRInitialMargin            *ledger.SIMMCalculationResult               `json:"umr_initial_margin"`
	UMRCustodianPosition        *ledger.SIMMCollateralPosition              `json:"umr_custodian_position"`
	CorrespondentWire           *ledger.CorrespondentWireResult             `json:"correspondent_wire"`
	PaymentRecall               *ledger.PaymentRecallRecord                 `json:"payment_recall"`
	Camt056XML                  string                                      `json:"camt056_xml"`
	Camt029XML                  string                                      `json:"camt029_xml"`
	UpdateFromRows              int                                         `json:"update_from_rows"`
	ReplicaPatchsetBytes        int                                         `json:"replica_patchset_bytes"`
	CapitalEvaluation           *ledger.DeskCapitalEvaluationReport         `json:"capital_evaluation"`
	LiquiditySweep              *ledger.LiquiditySweepExecutionResult       `json:"liquidity_sweep"`
	Camt052XML                  string                                      `json:"camt052_xml"`
	RollupGroupingRows          int                                         `json:"rollup_grouping_rows"`
	RTreeKNNNearestHub          string                                      `json:"rtree_knn_nearest_hub"`
	WALStreamBatchBytes         int                                         `json:"wal_stream_batch_bytes"`
	FRTBEvaluation              *ledger.DeskFRTBEvaluationResult            `json:"frtb_evaluation"`
	ReturnableCorrespondentWire *ledger.CorrespondentWireResult             `json:"returnable_correspondent_wire"`
	PaymentReturnPacs004        *ledger.CorrespondentPaymentReturnResult    `json:"payment_return_pacs004"`
	Pacs004XML                  string                                      `json:"pacs004_xml"`
	StrictExprIndexStep         string                                      `json:"strict_expr_index_step"`
	SpreadP95Bps                float64                                     `json:"spread_p95_bps"`
	SpreadMedianBps             float64                                     `json:"spread_median_bps"`
	SpreadModeCorridor          string                                      `json:"spread_mode_corridor"`
	SolvencyProof               *zkp.ConfidentialSolvencyProof              `json:"-"`
	SolvencyOpenings            []zkp.LiabilityInclusionOpening             `json:"-"`
	SolvencyProofVerified       bool                                        `json:"solvency_proof_verified"`
	SolvencyCustomerInclusionOK bool                                        `json:"solvency_customer_inclusion_ok"`
	SolvencyMinBufferMinor      int64                                       `json:"solvency_min_buffer_minor"`
	SolvencyRangeBits           int                                         `json:"solvency_range_bits"`
	SolvencyAssetCount          int                                         `json:"solvency_asset_count"`
	SolvencyLiabilityCount      int                                         `json:"solvency_liability_count"`

	// Increment 11 (v1.6.0): Unified Pillar-1 Capital (FRTB SBM + DRC + RRAO), camt.054.001.08 & BCBS 248 Intraday Ladder,
	// SQLite v0.13.0 Vectorized / Window EXCLUDE / Composite Row-Value Seek, DKG v0.2.0 FROST (3,5) Custody, and MPC v0.2.0 SPDZ + ECDH-PSI.
	Pillar1Capital                *ledger.FRTBPillar1Report           `json:"pillar1_capital"`
	TotalPillar1CapitalMinor      int64                               `json:"total_pillar1_capital_minor"`
	DRCCapitalChargeMinor         int64                               `json:"drc_capital_charge_minor"`
	RRAOCapitalChargeMinor        int64                               `json:"rrao_capital_charge_minor"`
	Camt054CreditXML              string                              `json:"camt054_credit_xml"`
	Camt054DebitXML               string                              `json:"camt054_debit_xml"`
	IntradayLiquidityLadder       *ledger.BCBS248IntradayLadderReport `json:"intraday_liquidity_ladder"`
	ClosingAvailableMinor         int64                               `json:"closing_available_minor"`
	PeakIntradayUsageMinor        int64                               `json:"peak_intraday_usage_minor"`
	MaxNetNegativeCumulativeMinor int64                               `json:"max_net_negative_cumulative_minor"`
	VectorizedGroupByRowCount     int                                 `json:"vectorized_group_by_row_count"`
	VectorizedHashJoinRowCount    int                                 `json:"vectorized_hash_join_row_count"`
	VectorizedSQLParityOK         bool                                `json:"vectorized_sql_parity_ok"`
	WindowExcludePeerSumBps       int64                               `json:"window_exclude_peer_sum_bps"`
	RowValueSeekExplainStep       string                              `json:"row_value_seek_explain_step"`
	RowValueSeekDealCount         int                                 `json:"row_value_seek_deal_count"`
	FROSTThreshold                int                                 `json:"frost_threshold"`
	FROSTParticipants             int                                 `json:"frost_participants"`
	FROSTSettlementDigestHex      string                              `json:"frost_settlement_digest_hex"`
	FROSTCustodianQuorumOK        bool                                `json:"frost_custodian_quorum_ok"`
	FROSTShareRefreshOK           bool                                `json:"frost_share_refresh_ok"`
	SPDZMACVerifiedOK             bool                                `json:"spdz_mac_verified_ok"`
	SPDZNetExposuresMinor         []int64                             `json:"spdz_net_exposures_minor"`
	SPDZGrossExposureMinor        int64                               `json:"spdz_gross_exposure_minor"`
	SPDZHHIBps                    int64                               `json:"spdz_hhi_bps"`
	PSIMatchedUETRCount           int                                 `json:"psi_matched_uetr_count"`
	PSIMatchedUETRs               []string                            `json:"psi_matched_uetrs"`

	// Increment 12 (v1.7.0): Basel III SRP31 IRRBB + BCP40 LCR + NSF30 NSFR + pacs.009.001.10 COVE,
	// L3 CLOB (Iceberg + STP + Microprice/OFI + VWAP) + FBA / UST / VCG Auctions,
	// SQLite v0.14.0 (DPccp + Vectorized Bloom Hash Join + ASOF JOIN) + Parquet SBBF + Roaring64 + Erasure LRC,
	// and Post-Quantum Composite MLDSA65-Ed25519 JWT/DPoP/HPKE + Recursive Path-ORAM + Rényi DP.
	V170Unification *V170TreasuryUnificationReport `json:"v170_unification"`

	// Increment 13 (v1.8.0): Basel III MAR50 SA-CVA + OPE25 SMA + Multilateral Min-Cost Netting + camt.053.001.10,
	// SQLite v0.15.0 (MERGE INTO + Morsel Parallel Agg + SQL/PGQ MATCH) + OLAP Cube/Sketches + FM-Index/Succinct,
	// HSM Transit Vault + Symbolic Cedar ABAC Diff + RFC 9162 Transparency Log + WebAuthn PRF/RAR-DPoP/CAEP/Merkle,
	// and Mechanical-Sympathy DiamondPipeline + TL2 STM + Systematic Raptor Fountain Replication.
	V180Unification *V180TreasuryUnificationReport `json:"v180_unification"`

	// Increment 14 (v1.12.0): SQLite v0.16.0 (AQE Broadcast/Skew-Split + Z-Bag IVM + SQL PIVOT/UNPIVOT),
	// FST v0.2.0 + SA-IS v0.2.0 ESA + CSA v0.2.0 Self-Index, Magnanti–Wong Benders Collateral + Basel III CRE30–36 IRB +
	// LEV30/LEX10–40 + ISO 20022 sese.023/sese.025 DvP + pacs.010, and Auth v0.15.0 (VOPRF PrivacyPass + DBSC +
	// PQ RFC 9421) + ACME v0.2.0 + WAF v0.2.0 + Provenance v0.2.0 + Compliance v0.2.0 + Sharding/2PC/NetCalc PBOO.
	V1120Unification *V1120TreasuryUnificationReport `json:"v1120_unification"`

	// Increment 15 (v1.15.0 / Wave 10 Grand Unification VI): Basel III CRE40–CRE44 Trade-Finance/CLO Tranche
	// Securitization (SEC-IRBA & SEC-SA, 10% STC floor) + RBC25 72.5% Output Floor & RBC30 MDA Stack, Cunningham
	// Strongly-Feasible Primal Network Simplex + ISO 20022 colr.016.001.05 & semt.002.001.11 Triparty Custody
	// Reconciliation + 4-way rANS + Re-Pair SLPIndex O(h) ISIN extraction + Ukkonen + DoubleArrayAC, SQLite v0.17.0
	// QUALIFY + LEFT JOIN LATERAL + CompressedZoneMapColumn (>90% cold blocks skipped), and Zero-Trust RFC 8747
	// CWT-PoP + FAPI 2.0 JARM + Hardware-Bound Passkey Policy + 4-Dealer MLS TreeKEM + SnapshotEventStore CQRS.
	V1150Unification *Wave10SecuritizationFloorCWTMLSReport `json:"v1150_unification"`
}

// BuildDeterministicTreasuryBook constructs the canonical 4-currency (USD, EUR, GBP, JPY) Nostro book,
// executes 3 settled CLS-style atomic PvP deals (EUR/USD, GBP/USD, USD/JPY) + 1 simulated counterparty
// pay-in failure proving HerstattExposureMinor == 0, computes USD mark-to-market revaluation, and populates
// + queries a pure-Go SQLite v0.7.0 WAL analytics database using ANALYZE cost-based join reordering,
// INDEXED BY verification, and GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING EXCLUDE TIES window frames.
func BuildDeterministicTreasuryBook(ctx context.Context, sqlitePath string) (*TreasuryBook, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	desk, err := ledger.NewFXTreasuryDesk(ledger.FXTreasuryConfig{
		DeskID:              DeskID,
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "GBP", "JPY"},
		InstitutionBIC:      InstitutionBIC,
		InstitutionName:     InstitutionName,
	})
	if err != nil {
		return nil, fmt.Errorf("NewFXTreasuryDesk: %w", err)
	}

	t0 := time.Date(2026, 11, 14, 13, 30, 0, 0, time.UTC)

	// 1. Seed G10 Nostro reserves (note JPY uses 0 minor digits per ISO 4217!).
	nostroSeeds := []struct {
		ccy string
		amt int64
		ref string
	}{
		{"USD", 25_000_000_00, "NOSTRO-OPEN-FEDNOW-USD"},
		{"EUR", 18_000_000_00, "NOSTRO-OPEN-TARGET2-EUR"},
		{"GBP", 12_000_000_00, "NOSTRO-OPEN-CHAPS-GBP"},
		{"JPY", 3_200_000_000, "NOSTRO-OPEN-BOJNET-JPY"},
	}
	for _, s := range nostroSeeds {
		if err := desk.FundNostro(s.ccy, s.amt, s.ref, t0); err != nil {
			return nil, fmt.Errorf("FundNostro(%s): %w", s.ccy, err)
		}
	}

	// 2. Issue single-use institutional quotes.
	quotes := []ledger.FXQuote{
		{
			QuoteID:       "QT-G10-EURUSD-01",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_500_000, // 1.08500000
			MidScaled:     108_520_000,
			AskScaled:     108_540_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-GBPUSD-02",
			BaseCurrency:  "GBP",
			QuoteCurrency: "USD",
			BidScaled:     126_800_000, // 1.26800000
			MidScaled:     126_825_000,
			AskScaled:     126_850_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-USDJPY-03",
			BaseCurrency:  "USD",
			QuoteCurrency: "JPY",
			BidScaled:     154_200_000_00, // 154.20000000 JPY per USD
			MidScaled:     154_220_000_00,
			AskScaled:     154_240_000_00,
			SpreadBps:     3,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
		{
			QuoteID:       "QT-G10-EURUSD-ABORT-04",
			BaseCurrency:  "EUR",
			QuoteCurrency: "USD",
			BidScaled:     108_550_000,
			MidScaled:     108_570_000,
			AskScaled:     108_590_000,
			SpreadBps:     4,
			IssuedAt:      t0,
			ExpiresAt:     t0.Add(15 * time.Minute),
		},
	}
	for _, q := range quotes {
		if _, err := desk.CreateQuote(q); err != nil {
			return nil, fmt.Errorf("CreateQuote(%s): %w", q.QuoteID, err)
		}
	}

	// 3. Execute 3 atomic CLS-style PvP settlements + 1 counterparty shortfall abort (proving 0 Herstatt exposure).
	eurusdRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0001",
		UETR:                "a18f4b62-3d19-4c9a-9f11-7102c81a4001",
		QuoteID:             "QT-G10-EURUSD-01",
		SellCurrency:        "EUR",
		SellAmountMinor:     2_500_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 2_710_000_00,
		CounterpartyBIC:     "DEUTDEFFXXX",
		CounterpartyName:    "Deutsche Bank AG Frankfurt",
		SettledAt:           t0.Add(1 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(EURUSD): %w", err)
	}

	gbpusdRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0002",
		UETR:                "b29e5c73-4e20-4d8b-8a22-8213d92b5002",
		QuoteID:             "QT-G10-GBPUSD-02",
		SellCurrency:        "GBP",
		SellAmountMinor:     1_500_000_00,
		BuyCurrency:         "USD",
		ExpectedBuyMinMinor: 1_900_000_00,
		CounterpartyBIC:     "BARCGB22XXX",
		CounterpartyName:    "Barclays Bank PLC London",
		SettledAt:           t0.Add(2 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(GBPUSD): %w", err)
	}

	usdjpyRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:        "FX-PVP-2026-0003",
		UETR:                "c30f6d84-5f31-4e7c-9b33-9324ea3c6003",
		QuoteID:             "QT-G10-USDJPY-03",
		SellCurrency:        "USD",
		SellAmountMinor:     3_000_000_00,
		BuyCurrency:         "JPY",
		ExpectedBuyMinMinor: 462_000_000,
		CounterpartyBIC:     "BOTKJPJTXXX",
		CounterpartyName:    "MUFG Bank Ltd Tokyo",
		SettledAt:           t0.Add(3 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(USDJPY): %w", err)
	}

	abortRes, err := desk.ExecutePvPSettlement(ledger.PvPSettlementRequest{
		SettlementID:           "FX-PVP-2026-0004-GUARD",
		UETR:                   "d41a7e95-6a42-4f6d-ac44-0435fb4d7004",
		QuoteID:                "QT-G10-EURUSD-ABORT-04",
		SellCurrency:           "EUR",
		SellAmountMinor:        4_000_000_00,
		BuyCurrency:            "USD",
		ExpectedBuyMinMinor:    4_340_000_00,
		CounterpartyBIC:        "BNPAFRPPXXX",
		CounterpartyName:       "BNP Paribas SA Paris",
		CounterpartyFailReason: "CLS_PAY_IN_TIMED_OUT_COUNTERPARTY",
		SettledAt:              t0.Add(4 * time.Minute),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePvPSettlement(ABORT): %w", err)
	}

	// Verify outbound ISO 20022 pacs.009.001.08 parses cleanly.
	if _, err := ledger.ParseISO20022Pacs009(eurusdRes.OutboundPacs009XML); err != nil {
		return nil, fmt.Errorf("ParseISO20022Pacs009 verification: %w", err)
	}

	// 4. Reconcile EUR TARGET2 Nostro statement via ISO 20022 camt.053.001.08 (matching the settled
	//    2,500,000.00 EUR PvP pay-in + booking a 25.00 EUR correspondent clearing fee), and ingest
	//    a real-time USD FedNow camt.054.001.08 pending intraday credit notification.
	eurCamt053Msg := &ledger.Camt053Message{
		MessageID:        "MSG-CAMT053-TARGET2-20261114",
		CreationDateTime: t0.Add(4*time.Minute + 30*time.Second),
		Statements: []ledger.Camt053Statement{
			{
				StatementID:         "STMT-EUR-TARGET2-20261114-01",
				CreationDateTime:    t0.Add(4*time.Minute + 30*time.Second),
				AccountOtherID:      "TARGET2-NOSTRO-RAWGUS33-EUR",
				ServicerBIC:         "MARKDEFFXXX",
				Currency:            "EUR",
				OpeningBalanceMinor: 18_000_000_00,
				OpeningBalanceDate:  t0,
				ClosingBalanceMinor: 15_499_975_00, // 18,000,000.00 - 2,500,000.00 - 25.00
				ClosingBalanceDate:  t0.Add(4*time.Minute + 30*time.Second),
				Entries: []ledger.Camt053Entry{
					{
						EntryRef:         "T2-NTRY-0001",
						Currency:         "EUR",
						AmountMinor:      2_500_000_00,
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(1 * time.Minute),
						ValueDate:        t0.Add(1 * time.Minute),
						EndToEndID:       "E2E-SELL-FX-PVP-2026-0001",
						UETR:             eurusdRes.UETR,
						DebtorAgentBIC:   InstitutionBIC,
						CreditorAgentBIC: "DEUTDEFFXXX",
						UnstructuredInfo: "CLS EUR/USD PvP Pay-In FX-PVP-2026-0001",
					},
					{
						EntryRef:         "T2-NTRY-0002-FEE",
						Currency:         "EUR",
						AmountMinor:      2_500, // 25.00 EUR correspondent fee
						CreditDebitInd:   "DBIT",
						Status:           "BOOK",
						BookingDate:      t0.Add(4 * time.Minute),
						ValueDate:        t0.Add(4 * time.Minute),
						AcctSvcrRef:      "TARGET2-FEE-20261114-01",
						UnstructuredInfo: "TARGET2 CORRESPONDENT CLEARING FEE",
					},
				},
			},
		},
	}
	eurCamt053Bytes, err := ledger.EncodeISO20022Camt053(eurCamt053Msg)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Camt053: %w", err)
	}
	parsedCamt053, err := ledger.ParseISO20022Camt053Message(eurCamt053Bytes)
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt053Message: %w", err)
	}
	eurRecon, err := desk.ReconcileNostroStatement(&parsedCamt053.Statements[0], ledger.NostroReconcileOptions{
		PostSuspenseAdjustments: true,
		ReconciledAt:            t0.Add(4*time.Minute + 30*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("ReconcileNostroStatement(EUR): %w", err)
	}

	usdCamt054Ntf := &ledger.Camt054Notification{
		MessageID:        "MSG-CAMT054-FED-20261114-01",
		NotificationID:   "NTF-USD-FED-20261114-01",
		CreationDateTime: t0.Add(4*time.Minute + 45*time.Second),
		AccountOtherID:   "FEDNOW-NOSTRO-RAWGUS33-USD",
		ServicerBIC:      "FRNYUS33XXX",
		Currency:         "USD",
		Entries: []ledger.Camt054Entry{
			{
				EntryRef:         "FED-INTRADAY-PDNG-01",
				Currency:         "USD",
				AmountMinor:      1_250_000_00,
				CreditDebitInd:   "CRDT",
				Status:           "PDNG",
				BookingDate:      t0.Add(4*time.Minute + 45*time.Second),
				ValueDate:        t0.Add(45 * time.Minute),
				UETR:             "91a2b3c4-5d6e-4f7a-8b9c-0d1e2f3a4b5c",
				DebtorAgentBIC:   "CITIUS33XXX",
				CreditorAgentBIC: InstitutionBIC,
				RemittanceUstrd:  "Scheduled CLS USD Pay-Out Sweep Advice",
			},
		},
	}
	usdCamt054Bytes, err := ledger.EncodeISO20022Camt054(usdCamt054Ntf)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Camt054: %w", err)
	}
	parsedCamt054, err := ledger.ParseISO20022Camt054(usdCamt054Bytes)
	if err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt054: %w", err)
	}
	usdCamt054Res, err := desk.IngestIntradayCamt054(parsedCamt054)
	if err != nil {
		return nil, fmt.Errorf("IngestIntradayCamt054(USD): %w", err)
	}

	// 5. Execute Basel III BCBS 248 Intraday Liquidity Stress Simulation on EUR Nostro.
	eurStress, err := desk.SimulateNostroIntradayStress(ledger.IntradayLiquidityRequest{
		Currency:                 "EUR",
		WindowStart:              t0,
		WindowEnd:                t0.Add(6 * time.Hour),
		BucketMinutes:            15,
		CommittedCreditLineMinor: 5_000_000_00,
		ReserveFloorMinor:        10_000_000_00,
		Scenario: ledger.IntradayStressScenario{
			ScenarioID:             "BCBS248-EUR-COMBINED-STRESS",
			CreditLineHaircutBps:   1500, // 15% committed line haircut
			InboundDelayMinutes:    30,   // +30m non-central-bank inflow delay
			CounterpartyDefaultIDs: []string{"BNPAFRPPXXX"},
			OutflowStressBps:       500, // +5% discretionary outflow stress
		},
		Events: []ledger.IntradayCashflowEvent{
			{
				EventID:                    "CLS-EUR-PAYIN-WINDOW-1",
				Timestamp:                  t0.Add(30 * time.Minute),
				Currency:                   "EUR",
				AmountMinor:                3_000_000_00,
				Direction:                  "DBIT",
				CounterpartyID:             "DEUTDEFFXXX",
				TimeSpecificObligationFlag: true,
				ExemptFromOutflowStress:    true,
				Description:                "CLS CET 14:00 Time-Specific EUR Pay-In Obligation",
			},
			{
				EventID:                 "BNP-DEFAULTED-PVP-OUT",
				Timestamp:               t0.Add(45 * time.Minute),
				Currency:                "EUR",
				AmountMinor:             4_000_000_00,
				Direction:               "DBIT",
				CounterpartyID:          "BNPAFRPPXXX",
				PvPProtected:            true,
				ExemptFromOutflowStress: true,
				UETR:                    abortRes.UETR,
				Description:             "CLS PvP-Protected Outbound Leg (Withheld on Counterparty Default)",
			},
			{
				EventID:        "BNP-DEFAULTED-CORR-IN",
				Timestamp:      t0.Add(45 * time.Minute),
				Currency:       "EUR",
				AmountMinor:    3_600_000_00,
				Direction:      "CRDT",
				CounterpartyID: "BNPAFRPPXXX",
				Description:    "Defaulted Counterparty Inbound Sweep",
			},
			{
				EventID:        "BARC-CORR-EUR-INFLOW",
				Timestamp:      t0.Add(60 * time.Minute),
				Currency:       "EUR",
				AmountMinor:    2_200_000_00,
				Direction:      "CRDT",
				CounterpartyID: "BARCGB22XXX",
				Description:    "Barclays Frankfurt Correspondent EUR Funding",
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("SimulateNostroIntradayStress(EUR): %w", err)
	}

	// 6. Execute 4-bank / 4-currency Multilateral FX Obligation Netting & Atomic Nostro Batch Settlement (v0.6.0).
	nettingReport, err := ledger.ComputeMultilateralNetting(ledger.MultilateralNettingRequest{
		NettingRunID: "CLS-MNET-20261114-CYCLE1",
		ValueDate:    "2026-11-14",
		Obligations: []ledger.NettingObligation{
			{ObligationID: "OB-EUR-01", PayerParticipant: InstitutionBIC, PayeeParticipant: "DEUTDEFFXXX", Currency: "EUR", AmountMinor: 1_200_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-EUR-02", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "EUR", AmountMinor: 950_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-EUR-03", PayerParticipant: "BARCGB22XXX", PayeeParticipant: InstitutionBIC, Currency: "EUR", AmountMinor: 1_050_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-USD-01", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: InstitutionBIC, Currency: "USD", AmountMinor: 1_400_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-USD-02", PayerParticipant: InstitutionBIC, PayeeParticipant: "BARCGB22XXX", Currency: "USD", AmountMinor: 1_100_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-GBP-01", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "GBP", AmountMinor: 600_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-GBP-02", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "GBP", AmountMinor: 600_000_00, ValueDate: "2026-11-14"},
			{ObligationID: "OB-JPY-01", PayerParticipant: "BOTKJPJTXXX", PayeeParticipant: InstitutionBIC, Currency: "JPY", AmountMinor: 85_000_000, ValueDate: "2026-11-14"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("ComputeMultilateralNetting: %w", err)
	}
	nettingSettle, err := desk.SettleMultilateralNettingBatch(ledger.MultilateralNettingSettlementRequest{
		NettingRunID:    nettingReport.NettingRunID,
		DeskParticipant: InstitutionBIC,
		Report:          nettingReport,
		SettledAt:       t0.Add(4*time.Minute + 50*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("SettleMultilateralNettingBatch: %w", err)
	}

	// 7. Register ISDA/CSA Agreement, evaluate Variation Margin with valuation + cross-currency FX haircuts,
	//    segregate inbound cash margin, and generate ISO 20022 colr.003.001.04 / colr.004.001.04 messages (v0.6.0).
	csaAgreement := ledger.CSAAgreement{
		AgreementID:                "CSA-ISDA2016-DEUT-USD",
		CounterpartyID:             "Deutsche Bank AG Frankfurt",
		CounterpartyBIC:            "DEUTDEFFXXX",
		BaseCurrency:               "USD",
		ThresholdMinor:             250_000_00, // USD 250,000.00 TH
		MinimumTransferAmountMinor: 100_000_00, // USD 100,000.00 MTA
		IndependentAmountMinor:     150_000_00, // USD 150,000.00 IA
		RoundingMinor:              10_000_00,  // USD 10,000.00 integral multiple
		EligibleCollateral: []ledger.CollateralHaircutSpec{
			{AssetCode: "USD", Currency: "USD", ValuationHaircutBps: 0, FXHaircutBps: 0},
			{AssetCode: "UST_10Y", Currency: "USD", ValuationHaircutBps: 200, FXHaircutBps: 0},
			{AssetCode: "BUND_10Y", Currency: "EUR", ValuationHaircutBps: 150, FXHaircutBps: 800},
		},
	}
	if err := desk.RegisterCSAAgreement(csaAgreement); err != nil {
		return nil, fmt.Errorf("RegisterCSAAgreement: %w", err)
	}
	csaVM, err := ledger.EvaluateCSAVariationMargin(ledger.CSAVariationMarginRequest{
		Agreement:           csaAgreement,
		ValuationTime:       t0.Add(4*time.Minute + 55*time.Second),
		NetMTMExposureMinor: 1_850_000_00, // Desk is USD 1.85M in-the-money
		CollateralLots: []ledger.PostedCollateralLot{
			{
				LotID:            "LOT-BUND10Y-HELD-01",
				AssetCode:        "BUND_10Y",
				Currency:         "EUR",
				Direction:        ledger.CollateralHeld,
				MarketValueMinor: 800_000_00,  // EUR 800,000.00 sovereign Bund
				FXRateScaled:     109_150_000, // 1.09150000 USD/EUR
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("EvaluateCSAVariationMargin: %w", err)
	}
	colr003Req, err := ledger.BuildColr003FromVariationMargin(
		"MCALL-20261114-DEUT-01",
		csaAgreement,
		InstitutionBIC,
		csaVM,
		t0.Add(4*time.Minute+55*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("BuildColr003FromVariationMargin: %w", err)
	}
	colr003Req.ExpectedCollateralType = "CASH"
	colr003Bytes, err := ledger.EncodeISO20022Colr003(colr003Req)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Colr003: %w", err)
	}
	if _, err := ledger.ParseISO20022Colr003(colr003Bytes); err != nil {
		return nil, fmt.Errorf("ParseISO20022Colr003: %w", err)
	}
	colr004Resp := &ledger.Colr004MarginCallResponse{
		MarginCallResponseID: "MRESP-20261114-DEUT-01",
		MarginCallRequestID:  colr003Req.MarginCallRequestID,
		UETR:                 colr003Req.UETR,
		CreationDateTime:     t0.Add(4*time.Minute + 58*time.Second),
		AgreementID:          csaAgreement.AgreementID,
		Currency:             "USD",
		PartyABIC:            InstitutionBIC,
		PartyBBIC:            "DEUTDEFFXXX",
		ResponseStatus:       ledger.Colr004StatusAccepted,
		CalledAmountMinor:    csaVM.RequiredTransferMinor,
		AgreedAmountMinor:    csaVM.RequiredTransferMinor,
		DisputedAmountMinor:  0,
	}
	colr004Bytes, err := ledger.EncodeISO20022Colr004(colr004Resp)
	if err != nil {
		return nil, fmt.Errorf("EncodeISO20022Colr004: %w", err)
	}
	if _, err := ledger.ParseISO20022Colr004(colr004Bytes); err != nil {
		return nil, fmt.Errorf("ParseISO20022Colr004: %w", err)
	}
	csaPostRes, err := desk.PostCSACollateral(ledger.CSACollateralTransferRequest{
		TransferID:    "CSA-VM-POST-20261114-01",
		UETR:          colr003Req.UETR,
		AgreementID:   csaAgreement.AgreementID,
		Direction:     ledger.CollateralHeld,
		AssetCode:     "USD",
		Currency:      "USD",
		AmountMinor:   csaVM.RequiredTransferMinor,
		TransferredAt: t0.Add(4*time.Minute + 59*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("PostCSACollateral: %w", err)
	}

	// 7b. Register BCBS-IOSCO UMR Segregated Custodian Agreement, evaluate ISDA SIMM Initial Margin
	//     (proving 0 CSA Variation Margin offset), and post segregated IM to bankruptcy-remote custody (v0.7.0).
	umrAgreement := ledger.UMRCustodianAgreement{
		AgreementID:               "UMR-BNYM-DEUT-2026-USD",
		CounterpartyID:            "Deutsche Bank AG Frankfurt",
		CounterpartyBIC:           "DEUTDEFFXXX",
		CustodianBIC:              "IRVTUS3NXXX",
		CustodianName:             "BNY Mellon Tri-Party Segregated Custody",
		CustodianAccountRef:       "BNYM-UMR-SEG-RAWG-DEUT-001",
		BaseCurrency:              "USD",
		EligibleCurrencies:        []string{"USD", "EUR"},
		UMRThresholdMinor:         5_000_000_00, // USD 5,000,000.00 contractual UMR IM threshold
		MTAMinor:                  250_000_00,   // USD 250,000.00 minimum transfer amount
		RoundingMinor:             50_000_00,    // USD 50,000.00 integral multiple
		RehypothecationProhibited: true,
	}
	if err := desk.RegisterUMRCustodianAgreement(umrAgreement); err != nil {
		return nil, fmt.Errorf("RegisterUMRCustodianAgreement: %w", err)
	}
	umrIM, err := desk.EvaluateUMRInitialMargin(ledger.UMRMarginEvaluationRequest{
		AgreementID: umrAgreement.AgreementID,
		PortfolioID: "G10-FX-NDF-SWAP-BOOK",
		Direction:   ledger.CollateralPosted,
		Sensitivities: []ledger.SIMMSensitivity{
			{SensitivityID: "S-FX-EURUSD-D", RiskClass: ledger.SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "EURUSD", Currency: "EUR", AmountBaseMinor: 65_000_000_00, Kind: ledger.SIMMSensitivityDelta},
			{SensitivityID: "S-FX-USDJPY-V", RiskClass: ledger.SIMMRiskClassFX, Bucket: "FX_LIQUID", RiskFactor: "USDJPY", Currency: "JPY", AmountBaseMinor: 12_000_000_00, Kind: ledger.SIMMSensitivityVega},
			{SensitivityID: "S-GIRR-USD-5Y", RiskClass: ledger.SIMMRiskClassGIRR, Bucket: "USD", RiskFactor: "USD_OIS", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 45_000_000_00, Kind: ledger.SIMMSensitivityDelta},
			{SensitivityID: "S-CRQ-IG-5Y", RiskClass: ledger.SIMMRiskClassCreditQualifying, Bucket: "IG_CORP", RiskFactor: "CDX_IG_S45", Tenor: "5Y", Currency: "USD", AmountBaseMinor: 18_000_000_00, Kind: ledger.SIMMSensitivityCurvature},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("EvaluateUMRInitialMargin: %w", err)
	}
	if err := desk.FundSIMMPledgedReserve("USD", umrIM.RequiredTransferMinor, "UMR-SIMM-RESERVE-SEED-USD", t0.Add(5*time.Minute)); err != nil {
		return nil, fmt.Errorf("FundSIMMPledgedReserve: %w", err)
	}
	umrPos, err := desk.PostInitialMarginSIMM(ledger.SIMMCollateralTransferRequest{
		TransferID:    "UMR-SIMM-POST-20261114-01",
		AgreementID:   umrAgreement.AgreementID,
		Direction:     ledger.CollateralPosted,
		Currency:      "USD",
		AmountMinor:   umrIM.RequiredTransferMinor,
		TransferredAt: t0.Add(5*time.Minute + 2*time.Second),
		Reference:     "ISDA-SIMM-PHASE6-SEGREGATED-IM",
	})
	if err != nil {
		return nil, fmt.Errorf("PostInitialMarginSIMM: %w", err)
	}

	// 7c. Settle Correspondent pacs.009 EUR wire and execute stateful ISO 20022 camt.056 / camt.029 recall (PDCR) (v0.7.0).
	corrWire, err := desk.SettleCorrespondentPacs009(ledger.CorrespondentWireRequest{
		SettlementID:     "CORR-PACS009-EUR-2026-01",
		UETR:             "f62c9a17-8c64-4b8e-9e66-2657bd6f9006",
		Direction:        "OUTBOUND",
		Currency:         "EUR",
		AmountMinor:      150_000_00, // EUR 150,000.00 duplicate correspondent cover wire
		CounterpartyBIC:  "DEUTDEFFXXX",
		CounterpartyName: "Deutsche Bank AG Frankfurt",
		SettlementMethod: "CLRG",
		ClearingSystem:   "TGT",
		RemittanceInfo:   "Correspondent EUR Liquidity Cover Sweep",
		SettledAt:        t0.Add(5*time.Minute + 5*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("SettleCorrespondentPacs009: %w", err)
	}
	_, camt056Bytes, err := desk.InitiatePaymentRecallCamt056(ledger.PaymentRecallRequest{
		RecallID:             "RECALL-CAMT056-EUR-2026-01",
		CaseID:               "CASE-EUR-DUPL-20261114",
		OriginalSettlementID: corrWire.SettlementID,
		OriginalUETR:         corrWire.UETR,
		ReasonCode:           ledger.RecallReasonDuplicate,
		AdditionalInfo:       "Duplicate TARGET2 correspondent cover wire recall",
		RequestedAt:          t0.Add(5*time.Minute + 10*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("InitiatePaymentRecallCamt056: %w", err)
	}
	resolvedRecall, camt029Bytes, err := desk.ResolvePaymentRecallCamt029(ledger.PaymentRecallResolutionRequest{
		RecallID:            "RECALL-CAMT056-EUR-2026-01",
		ResolutionID:        "RES-CAMT029-EUR-2026-01",
		ConfirmationStatus:  ledger.Camt029StatusPartialReturn,
		ReturnedAmountMinor: 149_950_00, // EUR 149,950.00 returned net of EUR 50.00 recall fee
		ReturnFeeMinor:      50_00,
		AdditionalInfo:      "Returned net of EUR 50.00 TARGET2 recall investigation fee",
		ResolvedAt:          t0.Add(5*time.Minute + 20*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("ResolvePaymentRecallCamt029: %w", err)
	}

	// 7d. Evaluate live Basel III CRE52 SA-CCR + MAR50 BA-CVA Counterparty Credit Capital & execute Automated Nostro Target-Band Liquidity Sweep + ISO 20022 camt.052.001.08 (v0.8.0).
	capitalRep, err := desk.EvaluateDeskCounterpartyCapital(ledger.DeskCapitalEvaluationRequest{
		EvaluationID: "BASEL3-SACCR-BACVA-20261114-01",
		BaseCurrency: "USD",
		FXRatesToBase: map[string]int64{
			"USD": ledger.FXRateScale,
			"EUR": 109_150_000,
			"GBP": 127_400_000,
			"JPY": 652_000,
		},
		Counterparties: []ledger.DeskCounterpartyCapitalInput{
			{
				NettingSetID:              "NS-DEUT-ISDA-2026",
				CounterpartyID:            "DEUTDEFFXXX",
				AgreementID:               csaAgreement.AgreementID,
				UMRAgreementID:            umrAgreement.AgreementID,
				MPORDays:                  10,
				CounterpartyRiskWeightBps: 5_000, // 50% bank risk weight
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades: []ledger.SACCRTrade{
					{
						TradeID:               "FX-FWD-EURUSD-01",
						AssetClass:            "FX",
						HedgingSet:            "EURUSD",
						AdjustedNotionalMinor: 25_000_000_00,
						MtMMinor:              1_200_000_00,
						DeltaSignBps:          10_000,
						EndYearsScaled:        10_000, // 1.0Y
					},
					{
						TradeID:               "IRS-USD-OIS-5Y",
						AssetClass:            "IR",
						HedgingSet:            "USD",
						AdjustedNotionalMinor: 40_000_000_00,
						MtMMinor:              650_000_00,
						DeltaSignBps:          10_000,
						StartYearsScaled:      0,
						EndYearsScaled:        50_000, // 5.0Y
					},
					{
						TradeID:               "CDS-CDX-IG-5Y",
						AssetClass:            "CREDIT",
						HedgingSet:            "CDX_IG",
						CreditEntity:          "CDX.NA.IG.S45",
						RatingBucket:          "INDEX_IG",
						AdjustedNotionalMinor: 15_000_000_00,
						MtMMinor:              -150_000_00,
						DeltaSignBps:          -10_000,
						StartYearsScaled:      0,
						EndYearsScaled:        50_000,
					},
				},
			},
			{
				NettingSetID:              "NS-BARC-UNMARGINED-2026",
				CounterpartyID:            "BARCGB22XXX",
				CounterpartyRiskWeightBps: 5_000,
				CVASector:                 "FINANCIAL",
				CVARating:                 "IG",
				Trades: []ledger.SACCRTrade{
					{
						TradeID:               "FX-SWAP-GBPUSD-01",
						AssetClass:            "FX",
						HedgingSet:            "GBPUSD",
						AdjustedNotionalMinor: 18_000_000_00,
						MtMMinor:              320_000_00,
						DeltaSignBps:          10_000,
						EndYearsScaled:        5_000, // 0.5Y
					},
				},
			},
		},
		Hedges: []ledger.CVAHedge{
			{
				HedgeID:                  "CDS-SN-DEUT-3Y",
				HedgeType:                ledger.CVAHedgeSingleName,
				CounterpartyID:           "DEUTDEFFXXX",
				NotionalMinor:            5_000_000_00,
				MaturityYearsScaled:      30_000,
				SupervisoryRiskWeightBps: 500,
				CorrelationBps:           10_000,
			},
			{
				HedgeID:                  "CDS-IDX-ITRAXX-FIN-5Y",
				HedgeType:                ledger.CVAHedgeIndex,
				NotionalMinor:            4_000_000_00,
				MaturityYearsScaled:      50_000,
				SupervisoryRiskWeightBps: 500,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("EvaluateDeskCounterpartyCapital: %w", err)
	}

	if err := desk.ConfigureLiquiditySweepPolicy(ledger.LiquiditySweepPolicy{
		Currency:               "USD",
		LowerFloorMinor:        12_000_000_00,
		TargetBalanceMinor:     15_000_000_00,
		UpperBandMinor:         17_500_000_00,
		MinSweepIncrementMinor: 25_000_00,
		DeskBIC:                InstitutionBIC,
		CentralBankBIC:         "FRNYUS33XXX",
		NostroAccountID:        "FEDNOW-NOSTRO-RAWGUS33-USD",
		FacilityAccountID:      "FEDWIRE-ONRRP-RAWGUS33-USD",
		AllowIntradayRepoDraw:  true,
		MaxIntradayRepoMinor:   10_000_000_00,
		ClearingSystem:         "FDW",
	}); err != nil {
		return nil, fmt.Errorf("ConfigureLiquiditySweepPolicy: %w", err)
	}
	if err := desk.FundCentralBankFacility("FED-ONRRP-FACILITY-OPEN-USD", "USD", 10_000_000_00); err != nil {
		return nil, fmt.Errorf("FundCentralBankFacility: %w", err)
	}
	sweepRes, err := desk.ExecuteIntradayLiquiditySweep(ledger.LiquiditySweepExecutionRequest{
		SweepID:    "SWEEP-FED-USD-20261114-01",
		UETR:       "d4e5f6a7-b8c9-4d0e-9f1a-2b3c4d5e6f70",
		Currency:   "USD",
		ExecutedAt: t0.Add(5*time.Minute + 30*time.Second),
		Reference:  "Automated Intraday Excess USD Nostro Sweep to FRBNY Facility",
	})
	if err != nil {
		return nil, fmt.Errorf("ExecuteIntradayLiquiditySweep: %w", err)
	}
	if _, err := ledger.ParseISO20022Camt052(sweepRes.IntradayCamt052XML); err != nil {
		return nil, fmt.Errorf("ParseISO20022Camt052: %w", err)
	}

	// 7e. Settle GBP Correspondent pacs.009 cover wire & execute stateful ISO 20022 pacs.004.001.09 Payment Return (v0.9.0).
	pacs004OrigWire, err := desk.SettleCorrespondentPacs009(ledger.CorrespondentWireRequest{
		SettlementID:     "CORR-PACS009-GBP-2026-02",
		UETR:             "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d",
		Direction:        "OUTBOUND",
		Currency:         "GBP",
		AmountMinor:      120_000_00, // GBP 120,000.00 CHAPS correspondent cover wire
		CounterpartyBIC:  "BARCGB22XXX",
		CounterpartyName: "Barclays Bank PLC London",
		SettlementMethod: "CLRG",
		ClearingSystem:   "CHAPS",
		RemittanceInfo:   "Correspondent GBP CHAPS Beneficiary Cover",
		SettledAt:        t0.Add(5*time.Minute + 35*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("SettleCorrespondentPacs009(GBP): %w", err)
	}
	pacs004Ret, err := desk.ExecutePaymentReturnPacs004(ledger.CorrespondentPaymentReturnRequest{
		ReturnID:             "RET-PACS004-GBP-2026-01",
		MessageID:            "MSG-PACS004-GBP-20261114-01",
		OriginalSettlementID: pacs004OrigWire.SettlementID,
		OriginalUETR:         pacs004OrigWire.UETR,
		ReturnedAmountMinor:  119_960_00, // GBP 119,960.00 returned net of GBP 40.00 return fee
		ReturnChargeMinor:    40_00,
		ChargeAgentBIC:       "BARCGB22XXX",
		ChargeBearer:         "SLEV",
		ReturnReasonCode:     "AC04",
		AdditionalInfo:       "Closed beneficiary CHAPS sub-account; returned net of GBP 40.00 SLEV charge",
		SettlementMethod:     "CLRG",
		ClearingSystem:       "CHAPS",
		ReturnedAt:           t0.Add(5*time.Minute + 40*time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("ExecutePaymentReturnPacs004: %w", err)
	}
	if _, err := ledger.ParseISO20022Pacs004(pacs004Ret.Pacs004XML); err != nil {
		return nil, fmt.Errorf("ParseISO20022Pacs004: %w", err)
	}

	// 7f. Evaluate Basel III MAR21 FRTB-SBM Market Risk Capital across FX + GIRR + CSR (Delta, Vega, Curvature) over exact 30-digit math/big (v0.9.0).
	spotRatesUSD := map[string]int64{
		"USD": ledger.FXRateScale,
		"EUR": 109_150_000, // 1.09150000 USD per EUR
		"GBP": 127_400_000, // 1.27400000 USD per GBP
		"JPY": 652_000,     // 0.00652000 USD per JPY
	}
	frtbLiquidFXPairs := map[string]bool{
		"EURUSD": true,
		"GBPUSD": true,
		"USDJPY": true,
	}
	frtbLiquidGIRR := map[string]bool{
		"USD": true,
		"EUR": true,
		"GBP": true,
		"JPY": true,
	}
	frtbAdditionalSensitivities := []ledger.FRTBSensitivity{
		{
			InstrumentID:     "OPT-EURUSD-1Y-VEGA",
			RiskClass:        ledger.FRTBRiskClassFX,
			RiskMeasure:      ledger.FRTBMeasureVega,
			Bucket:           "EUR",
			RiskFactor:       "EURUSD",
			OptionMaturity:   "1Y",
			SensitivityMinor: 420_000_00,
		},
		{
			InstrumentID:     "OPT-USDJPY-6M-VEGA",
			RiskClass:        ledger.FRTBRiskClassFX,
			RiskMeasure:      ledger.FRTBMeasureVega,
			Bucket:           "JPY",
			RiskFactor:       "USDJPY",
			OptionMaturity:   "0.5Y",
			SensitivityMinor: 310_000_00,
		},
		{
			InstrumentID:          "BARRIER-EURUSD-CURV",
			RiskClass:             ledger.FRTBRiskClassFX,
			RiskMeasure:           ledger.FRTBMeasureCurvature,
			Bucket:                "EUR",
			RiskFactor:            "EURUSD",
			SensitivityMinor:      1_500_000_00,
			UpwardShockPnLMinor:   110_000_00,
			DownwardShockPnLMinor: -245_000_00,
		},
		{
			InstrumentID:     "IRS-USD-SOFR-2Y",
			RiskClass:        ledger.FRTBRiskClassGIRR,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           "USD",
			Curve:            "SOFR-OIS",
			Tenor:            "2Y",
			SensitivityMinor: 85_000_00,
		},
		{
			InstrumentID:     "IRS-USD-SOFR-5Y",
			RiskClass:        ledger.FRTBRiskClassGIRR,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           "USD",
			Curve:            "SOFR-OIS",
			Tenor:            "5Y",
			SensitivityMinor: -120_000_00,
		},
		{
			InstrumentID:     "IRS-EUR-ESTR-5Y",
			RiskClass:        ledger.FRTBRiskClassGIRR,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           "EUR",
			Curve:            "ESTR-OIS",
			Tenor:            "5Y",
			SensitivityMinor: 95_000_00,
		},
		{
			InstrumentID:     "SWPT-USD-1Yx5Y-VEGA",
			RiskClass:        ledger.FRTBRiskClassGIRR,
			RiskMeasure:      ledger.FRTBMeasureVega,
			Bucket:           "USD",
			Curve:            "SOFR-OIS",
			Tenor:            "5Y",
			OptionMaturity:   "1Y",
			SensitivityMinor: 65_000_00,
		},
		{
			InstrumentID:          "SWPT-USD-5Y-CURV",
			RiskClass:             ledger.FRTBRiskClassGIRR,
			RiskMeasure:           ledger.FRTBMeasureCurvature,
			Bucket:                "USD",
			Curve:                 "SOFR-OIS",
			Tenor:                 "5Y",
			SensitivityMinor:      -120_000_00,
			UpwardShockPnLMinor:   -42_000_00,
			DownwardShockPnLMinor: 18_000_00,
		},
		{
			InstrumentID:     "CDS-DEUT-SNR-5Y",
			RiskClass:        ledger.FRTBRiskClassCSR,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           "IG_FIN",
			RiskFactor:       "DEUT_SNR_5Y",
			Curve:            "CDS",
			Tenor:            "5Y",
			SensitivityMinor: 75_000_00,
		},
		{
			InstrumentID:     "BOND-CORP-IG-5Y",
			RiskClass:        ledger.FRTBRiskClassCSR,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           "IG_CORP",
			RiskFactor:       "CDX_IG_5Y",
			Curve:            "BOND",
			Tenor:            "5Y",
			SensitivityMinor: -50_000_00,
		},
		{
			InstrumentID:     "CDSOPT-ITRAXX-FIN-1Y",
			RiskClass:        ledger.FRTBRiskClassCSR,
			RiskMeasure:      ledger.FRTBMeasureVega,
			Bucket:           "IG_FIN",
			RiskFactor:       "ITRAXX_FIN_OPT",
			Tenor:            "5Y",
			OptionMaturity:   "1Y",
			SensitivityMinor: 35_000_00,
		},
		{
			InstrumentID:          "CDS-HY-FIN-5Y-CURV",
			RiskClass:             ledger.FRTBRiskClassCSR,
			RiskMeasure:           ledger.FRTBMeasureCurvature,
			Bucket:                "HY_FIN",
			RiskFactor:            "EU_SUB_FIN_5Y",
			Tenor:                 "5Y",
			SensitivityMinor:      40_000_00,
			UpwardShockPnLMinor:   5_000_00,
			DownwardShockPnLMinor: -38_000_00,
		},
	}
	frtbEval, err := desk.EvaluateDeskFRTBCapital(ledger.DeskFRTBEvaluationRequest{
		PortfolioID:             "FX-G10-CLS-FRTB-MAR21-2026",
		RatesToReporting:        spotRatesUSD,
		IncludeNostroReserves:   false,
		LiquidFXPairs:           frtbLiquidFXPairs,
		LiquidGIRRCurrencies:    frtbLiquidGIRR,
		AdditionalSensitivities: frtbAdditionalSensitivities,
	})
	if err != nil {
		return nil, fmt.Errorf("EvaluateDeskFRTBCapital: %w", err)
	}

	// 7g. Evaluate Unified Basel III Pillar-1 Market Risk Capital (FRTB-SBM MAR21 + FRTB-DRC MAR22 + FRTB-RRAO MAR23)
	// via ComputeFRTBPillar1Capital, plus deterministic ISO 20022 camt.054.001.08 credit/debit intraday notifications
	// and BCBS 248 hourly settlement-window intraday liquidity ladder (ledger v0.10.0).
	liveFXCurrencies := make([]string, 0, len(frtbEval.LiveFXSensitivityReportingMinor))
	for ccy := range frtbEval.LiveFXSensitivityReportingMinor {
		liveFXCurrencies = append(liveFXCurrencies, ccy)
	}
	sort.Strings(liveFXCurrencies)
	pillar1Sens := make([]ledger.FRTBSensitivity, 0, len(liveFXCurrencies)+len(frtbAdditionalSensitivities))
	for _, ccy := range liveFXCurrencies {
		sensMinor := frtbEval.LiveFXSensitivityReportingMinor[ccy]
		if sensMinor == 0 {
			continue
		}
		pillar1Sens = append(pillar1Sens, ledger.FRTBSensitivity{
			InstrumentID:     "LIVE-FX-POS-" + ccy,
			RiskClass:        ledger.FRTBRiskClassFX,
			RiskMeasure:      ledger.FRTBMeasureDelta,
			Bucket:           ccy,
			RiskFactor:       ccy + "USD",
			SensitivityMinor: sensMinor,
		})
	}
	pillar1Sens = append(pillar1Sens, frtbAdditionalSensitivities...)

	sovCDSMtM := int64(15_000_00)
	bankCDSMtM := int64(10_000_00)
	pillar1Rep, err := ledger.ComputeFRTBPillar1Capital(ledger.FRTBPillar1Portfolio{
		PortfolioID:          "FX-G10-CLS-PILLAR1-MAR20-2026",
		ReportingCurrency:    "USD",
		Sensitivities:        pillar1Sens,
		LiquidFXPairs:        frtbLiquidFXPairs,
		LiquidGIRRCurrencies: frtbLiquidGIRR,
		DRCPositions: []ledger.FRTBDRCPosition{
			{
				PositionID:       "DRC-SOV-DE-BUND-LONG",
				ObligorID:        "DE-SOVEREIGN-BUND",
				Bucket:           ledger.FRTBDRCBucketSovereign,
				CreditRating:     ledger.FRTBRatingAAA,
				Seniority:        ledger.FRTBDRCSenioritySenior,
				Direction:        ledger.FRTBDRCLong,
				Currency:         "USD",
				NotionalMinor:    8_000_000_00,
				MarketValueMinor: 8_120_000_00,
				MaturityYears:    1.0,
			},
			{
				PositionID:    "DRC-SOV-DE-CDS-SHORT",
				ObligorID:     "DE-SOVEREIGN-BUND",
				Bucket:        ledger.FRTBDRCBucketSovereign,
				CreditRating:  ledger.FRTBRatingAAA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCShort,
				Currency:      "USD",
				NotionalMinor: 3_000_000_00,
				MtMPnLMinor:   &sovCDSMtM,
				IsDerivative:  true,
				MaturityYears: 0.75,
			},
			{
				PositionID:       "DRC-SOV-GB-GILT-LONG",
				ObligorID:        "GB-SOVEREIGN-GILT",
				Bucket:           ledger.FRTBDRCBucketSovereign,
				CreditRating:     ledger.FRTBRatingAA,
				Seniority:        ledger.FRTBDRCSenioritySenior,
				Direction:        ledger.FRTBDRCLong,
				Currency:         "USD",
				NotionalMinor:    5_000_000_00,
				MarketValueMinor: 5_040_000_00,
				MaturityYears:    1.0,
			},
			{
				PositionID:       "DRC-BANK-DEUT-SNR-LONG",
				ObligorID:        "DEUTDEFFXXX",
				Bucket:           ledger.FRTBDRCBucketCorporate,
				CreditRating:     ledger.FRTBRatingA,
				Seniority:        ledger.FRTBDRCSenioritySenior,
				Direction:        ledger.FRTBDRCLong,
				Currency:         "USD",
				NotionalMinor:    6_000_000_00,
				MarketValueMinor: 6_090_000_00,
				MaturityYears:    1.0,
			},
			{
				PositionID:       "DRC-BANK-BARC-SNR-LONG",
				ObligorID:        "BARCGB22XXX",
				Bucket:           ledger.FRTBDRCBucketCorporate,
				CreditRating:     ledger.FRTBRatingA,
				Seniority:        ledger.FRTBDRCSenioritySenior,
				Direction:        ledger.FRTBDRCLong,
				Currency:         "USD",
				NotionalMinor:    4_500_000_00,
				MarketValueMinor: 4_530_000_00,
				MaturityYears:    1.0,
			},
			{
				PositionID:    "DRC-BANK-BOTK-CDS-SHORT",
				ObligorID:     "BOTKJPJTXXX",
				Bucket:        ledger.FRTBDRCBucketCorporate,
				CreditRating:  ledger.FRTBRatingA,
				Seniority:     ledger.FRTBDRCSenioritySenior,
				Direction:     ledger.FRTBDRCShort,
				Currency:      "USD",
				NotionalMinor: 2_000_000_00,
				MtMPnLMinor:   &bankCDSMtM,
				IsDerivative:  true,
				MaturityYears: 0.5,
			},
		},
		RRAOPositions: []ledger.FRTBRRAOPosition{
			{
				PositionID:    "RRAO-FX-EURUSD-DNT-01",
				Category:      ledger.FRTBRRAOExoticUnderlying,
				Description:   "EUR/USD Double-No-Touch Digital (MAR23 exotic path-dependent)",
				Currency:      "USD",
				NotionalMinor: 10_000_000_00,
			},
			{
				PositionID:    "RRAO-FX-USDJPY-KIKO-02",
				Category:      ledger.FRTBRRAOOtherResidual,
				Description:   "USD/JPY Reverse Knock-In Barrier Option (MAR23 residual gap risk)",
				Currency:      "USD",
				NotionalMinor: 15_000_000_00,
			},
			{
				PositionID:            "RRAO-FX-GBPUSD-BTB-EXEMPT",
				Category:              ledger.FRTBRRAOOtherResidual,
				Description:           "GBP/USD Digital Back-to-Back Client Hedge (MAR23.8 exempt)",
				Currency:              "USD",
				NotionalMinor:         5_000_000_00,
				ExemptBackToBackHedge: true,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("ComputeFRTBPillar1Capital: %w", err)
	}
	if pillar1Rep.SBMCapitalMinor != frtbEval.Capital.TotalCapitalMinor {
		return nil, fmt.Errorf("Pillar-1 SBM (%d) != Desk FRTB-SBM (%d)", pillar1Rep.SBMCapitalMinor, frtbEval.Capital.TotalCapitalMinor)
	}

	intradayDay := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	camt054CreAt := intradayDay.Add(16*time.Hour + 15*time.Minute)
	camt054DebitDoc := &ledger.BankToCustomerDebitCreditNotificationV08{
		MessageID:        "MSG-CAMT054-CLS-DBIT-20261114-01",
		CreationDateTime: camt054CreAt,
		Notifications: []ledger.Camt054V08NotificationBlock{{
			NotificationID:   "NTF-CLS-USD-DBIT-01",
			CreationDateTime: camt054CreAt,
			AccountOtherID:   "CLS-USD-NOSTRO-RAWGUS33",
			Currency:         "USD",
			ServicerBIC:      "CLSBUS33XXX",
			Entries: []ledger.Camt054IntradayEntry{
				{
					EntryRef:               "CLS-DBIT-0830-01",
					Currency:               "USD",
					AmountMinor:            6_500_000_00,
					CreditDebitInd:         "DBIT",
					Status:                 "BOOK",
					BookingDate:            intradayDay.Add(8*time.Hour + 30*time.Minute),
					ValueDate:              intradayDay.Add(8*time.Hour + 30*time.Minute),
					EndToEndID:             "E2E-CLS-PAYIN-W1",
					UETR:                   eurusdRes.UETR,
					DebtorAgentBIC:         InstitutionBIC,
					CreditorAgentBIC:       "CLSBUS33XXX",
					TimeSpecificObligation: true,
					RemittanceInfo:         "CLS Pay-In Window 1 Time-Specific Obligation",
				},
				{
					EntryRef:               "CLS-DBIT-0945-02",
					Currency:               "USD",
					AmountMinor:            4_200_000_00,
					CreditDebitInd:         "DBIT",
					Status:                 "BOOK",
					BookingDate:            intradayDay.Add(9*time.Hour + 45*time.Minute),
					ValueDate:              intradayDay.Add(9*time.Hour + 45*time.Minute),
					EndToEndID:             "E2E-CLS-PAYIN-W2",
					UETR:                   gbpusdRes.UETR,
					DebtorAgentBIC:         InstitutionBIC,
					CreditorAgentBIC:       "CLSBUS33XXX",
					TimeSpecificObligation: true,
					RemittanceInfo:         "CLS Pay-In Window 2 Time-Specific Obligation",
				},
				{
					EntryRef:               "CLS-DBIT-1520-03",
					Currency:               "USD",
					AmountMinor:            3_000_000_00,
					CreditDebitInd:         "DBIT",
					Status:                 "BOOK",
					BookingDate:            intradayDay.Add(15*time.Hour + 20*time.Minute),
					ValueDate:              intradayDay.Add(15*time.Hour + 20*time.Minute),
					EndToEndID:             "E2E-FEDNOW-OUT-03",
					UETR:                   usdjpyRes.UETR,
					DebtorAgentBIC:         InstitutionBIC,
					CreditorAgentBIC:       "DEUTDEFFXXX",
					TimeSpecificObligation: false,
					RemittanceInfo:         "FedNow Afternoon Correspondent Outbound Settlement",
				},
			},
		}},
	}
	camt054DebitBytes, err := ledger.MarshalCamt054V08XML(camt054DebitDoc)
	if err != nil {
		return nil, fmt.Errorf("MarshalCamt054V08XML(debit): %w", err)
	}
	parsedCamt054Debit, err := ledger.ParseCamt054V08XML(camt054DebitBytes)
	if err != nil {
		return nil, fmt.Errorf("ParseCamt054V08XML(debit): %w", err)
	}

	camt054CreditDoc := &ledger.BankToCustomerDebitCreditNotificationV08{
		MessageID:        "MSG-CAMT054-CLS-CRDT-20261114-01",
		CreationDateTime: camt054CreAt,
		Notifications: []ledger.Camt054V08NotificationBlock{{
			NotificationID:   "NTF-CLS-USD-CRDT-01",
			CreationDateTime: camt054CreAt,
			AccountOtherID:   "CLS-USD-NOSTRO-RAWGUS33",
			Currency:         "USD",
			ServicerBIC:      "CLSBUS33XXX",
			Entries: []ledger.Camt054IntradayEntry{
				{
					EntryRef:         "CLS-CRDT-1115-01",
					Currency:         "USD",
					AmountMinor:      8_400_000_00,
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					BookingDate:      intradayDay.Add(11*time.Hour + 15*time.Minute),
					ValueDate:        intradayDay.Add(11*time.Hour + 15*time.Minute),
					EndToEndID:       "E2E-CLS-PAYOUT-A",
					UETR:             "11111111-2222-4333-8444-555555555501",
					DebtorAgentBIC:   "CLSBUS33XXX",
					CreditorAgentBIC: InstitutionBIC,
					RemittanceInfo:   "CLS Pay-Out Distribution Tranche A",
				},
				{
					EntryRef:         "CLS-CRDT-1410-02",
					Currency:         "USD",
					AmountMinor:      7_100_000_00,
					CreditDebitInd:   "CRDT",
					Status:           "BOOK",
					BookingDate:      intradayDay.Add(14*time.Hour + 10*time.Minute),
					ValueDate:        intradayDay.Add(14*time.Hour + 10*time.Minute),
					EndToEndID:       "E2E-CLS-PAYOUT-B",
					UETR:             "11111111-2222-4333-8444-555555555502",
					DebtorAgentBIC:   "CLSBUS33XXX",
					CreditorAgentBIC: InstitutionBIC,
					RemittanceInfo:   "CLS Pay-Out Distribution Tranche B",
				},
			},
		}},
	}
	camt054CreditBytes, err := ledger.MarshalCamt054V08XML(camt054CreditDoc)
	if err != nil {
		return nil, fmt.Errorf("MarshalCamt054V08XML(credit): %w", err)
	}
	parsedCamt054Credit, err := ledger.ParseCamt054V08XML(camt054CreditBytes)
	if err != nil {
		return nil, fmt.Errorf("ParseCamt054V08XML(credit): %w", err)
	}

	ladderEntries := append(parsedCamt054Debit.FlattenIntradayEntries(), parsedCamt054Credit.FlattenIntradayEntries()...)
	intradayLadder, err := ledger.ComputeBCBS248IntradayLadder(20_000_000_00, ladderEntries)
	if err != nil {
		return nil, fmt.Errorf("ComputeBCBS248IntradayLadder: %w", err)
	}
	maxNetNegativeCumulativeMinor := -intradayLadder.MaxIntradayLiquidityUsageMinor

	// 7h. Certify (3, 5) FROST Threshold Schnorr custodian settlement authorization + proactive share refresh (dkg v0.2.0),
	// and execute maliciously-secure SPDZ confidential net exposure + ECDH-PSI bilateral CLS UETR matching (mpc v0.2.0).
	frostQuorumOK, frostRefreshOK, frostDigestHex, err := certifyFROSTCustodianSettlement(pillar1Rep, intradayLadder)
	if err != nil {
		return nil, err
	}
	spdzMACOK, spdzNetMinor, spdzGrossMinor, spdzHHIBps, psiMatchedCount, psiMatchedUETRs, err := evaluateMPCConfidentialNettingAndPSI(
		eurusdRes.UETR,
		gbpusdRes.UETR,
		usdjpyRes.UETR,
		abortRes.UETR,
	)
	if err != nil {
		return nil, err
	}

	// 8. Mark-to-market revaluation in USD reporting currency.
	reval, err := desk.RevaluePositions(spotRatesUSD, t0.Add(6*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("RevaluePositions: %w", err)
	}

	snap := desk.Snapshot()

	// 8b. Confidential Zero-Knowledge Proof-of-Solvency over Nostro USD-eqv reserves vs Vostro liabilities + FRTB-SBM capital buffer (zkp v0.2.0).
	eurReserveUSD, err := ledger.ConvertMinorUnitsBankers(snap.Balances["EUR"].NostroReserveMinor, "EUR", "USD", spotRatesUSD["EUR"])
	if err != nil {
		return nil, fmt.Errorf("ConvertMinorUnitsBankers(EUR->USD): %w", err)
	}
	gbpReserveUSD, err := ledger.ConvertMinorUnitsBankers(snap.Balances["GBP"].NostroReserveMinor, "GBP", "USD", spotRatesUSD["GBP"])
	if err != nil {
		return nil, fmt.Errorf("ConvertMinorUnitsBankers(GBP->USD): %w", err)
	}
	solvencyAssetsMinor := []int64{
		snap.Balances["USD"].NostroReserveMinor,
		eurReserveUSD,
		gbpReserveUSD,
	}
	solvencyLiabilitiesMinor := []int64{
		11_250_000_00, // DEUTDEFFXXX USD-eqv clearing Vostro liability
		9_400_000_00,  // BARCGB22XXX USD-eqv clearing Vostro liability
		6_850_000_00,  // BOTKJPJTXXX USD-eqv clearing Vostro liability
	}
	solvencyMinBufferMinor := frtbEval.Capital.TotalCapitalMinor
	const solvencyRangeBits = 48
	solvProof, solvOpenings, err := zkp.ProveConfidentialSolvency(
		solvencyAssetsMinor,
		solvencyLiabilitiesMinor,
		solvencyMinBufferMinor,
		solvencyRangeBits,
	)
	if err != nil {
		return nil, fmt.Errorf("zkp.ProveConfidentialSolvency: %w", err)
	}
	if err := zkp.VerifyConfidentialSolvency(solvProof); err != nil {
		return nil, fmt.Errorf("zkp.VerifyConfidentialSolvency: %w", err)
	}
	allInclusionsOK := len(solvOpenings) == len(solvencyLiabilitiesMinor)
	for _, op := range solvOpenings {
		if err := zkp.VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, op); err != nil {
			return nil, fmt.Errorf("zkp.VerifyCustomerLiabilityInclusion[%d]: %w", op.CustomerIndex, err)
		}
	}

	zeroHerstatt := snap.AllTrialBalancesOK &&
		nettingReport.ZeroSumConserved &&
		nettingSettle.AllTrialBalancesOK &&
		csaPostRes.TrialBalanceOK &&
		umrIM.UMRSegregatedFromVM &&
		umrIM.VMOffsetAppliedMinor == 0 &&
		!umrIM.RehypothecationAllowed &&
		resolvedRecall.TrialBalanceOK &&
		pacs004Ret.TrialBalanceOK &&
		eurRecon.ClosingReconciled &&
		eurRecon.TrialBalanceOK &&
		eurStress.HerstattExposureMinor == 0 &&
		eurStress.PvPProtectedOutflowsSavedMinor == 4_000_000_00 &&
		abortRes.Status == ledger.PvPStatusAborted &&
		abortRes.HerstattExposureMinor == 0 &&
		snap.Balances["EUR"].NostroPvPHoldMinor == 0

	tickets := []TicketView{
		{
			ID:              eurusdRes.SettlementID,
			UETR:            eurusdRes.UETR,
			Pair:            "EUR/USD",
			Rail:            "CLS_PVP_PACS009",
			Status:          eurusdRes.Status,
			SoldLabel:       "EUR 2,500,000.00",
			BoughtLabel:     fmt.Sprintf("USD %.2f", float64(eurusdRes.BuyAmountMinor)/100.0),
			RateLabel:       "1.08500000",
			CounterpartyBIC: "DEUTDEFFXXX",
		},
		{
			ID:              gbpusdRes.SettlementID,
			UETR:            gbpusdRes.UETR,
			Pair:            "GBP/USD",
			Rail:            "CLS_PVP_PACS009",
			Status:          gbpusdRes.Status,
			SoldLabel:       "GBP 1,500,000.00",
			BoughtLabel:     fmt.Sprintf("USD %.2f", float64(gbpusdRes.BuyAmountMinor)/100.0),
			RateLabel:       "1.26800000",
			CounterpartyBIC: "BARCGB22XXX",
		},
		{
			ID:              usdjpyRes.SettlementID,
			UETR:            usdjpyRes.UETR,
			Pair:            "USD/JPY",
			Rail:            "CLS_PVP_PACS009",
			Status:          usdjpyRes.Status,
			SoldLabel:       "USD 3,000,000.00",
			BoughtLabel:     fmt.Sprintf("JPY %d", usdjpyRes.BuyAmountMinor),
			RateLabel:       "154.20000000",
			CounterpartyBIC: "BOTKJPJTXXX",
		},
		{
			ID:              abortRes.SettlementID,
			UETR:            abortRes.UETR,
			Pair:            "EUR/USD",
			Rail:            "CLS_PVP_GUARD",
			Status:          abortRes.Status,
			SoldLabel:       "EUR 4,000,000.00 (Hold Released)",
			BoughtLabel:     "USD 0.00 (0 Herstatt Exposure)",
			RateLabel:       "1.08550000",
			CounterpartyBIC: "BNPAFRPPXXX",
		},
	}

	// 9. Persist & analyze FX blotter in pure-Go SQLite v0.12.0 (STRICT tables + Expression Indexes + PERCENTILE_CONT/MEDIAN/MODE + WAL + RGW1 physical WAL stream + R*-Tree +aux k-NN + GROUP BY ROLLUP + sqlite_stat4 + AUTOMATIC COVERING INDEX + MERGE JOIN + Bloom semi-join + JSONB + UPDATE...FROM...RETURNING + Session Patchset + VerifyPageChecksums).
	analyticsRows, firstEQP, autoEQP, mergeEQP, bloomEQP, jsonbCount, csumRoot, stat4Count, updFromRows, patchBytesLen, err := populateAndQuerySQLiteAnalytics(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}
	rollupRows, nearestHub, walStreamBytes, err := verifySQLiteV0110BlotterExtensions(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}
	strictExprStep, spreadP95Bps, spreadMedianBps, spreadModeCorridor, finalCsumRoot, err := verifySQLiteV0120BlotterExtensions(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}
	if finalCsumRoot != "" {
		csumRoot = finalCsumRoot
	}
	vecGroupRows, vecJoinRows, vecParityOK, winExcludeBps, rvSeekStep, rvSeekCount, err := verifySQLiteV0130BlotterExtensions(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}
	v140CsumRoot, err := SeedSQLiteV0140TemporalTables(ctx, sqlitePath)
	if err != nil {
		return nil, err
	}
	if v140CsumRoot != "" {
		csumRoot = v140CsumRoot
	}
	v170Rep, err := ExecuteV170TreasuryUnification(ctx, sqlitePath, "standalone", V170UnificationRequest{})
	if err != nil {
		return nil, err
	}
	v180Rep, err := ExecuteV180TreasuryUnification(ctx, sqlitePath, "standalone", V180TreasuryUnificationRequest{})
	if err != nil {
		return nil, err
	}
	v1120Rep, err := ExecuteV1120TreasuryUnification(ctx, sqlitePath, "standalone", V1120TreasuryUnificationRequest{})
	if err != nil {
		return nil, err
	}
	v1150Rep, err := ExecuteWave10SecuritizationFloorCWTMLS(ctx, sqlitePath, "standalone", Wave10SecuritizationFloorCWTMLSRequest{})
	if err != nil {
		return nil, err
	}

	return &TreasuryBook{
		Desk:                        desk,
		SQLitePath:                  sqlitePath,
		Snapshot:                    snap,
		Revaluation:                 reval,
		EURUSDPvP:                   eurusdRes,
		GBPUSDPvP:                   gbpusdRes,
		USDJPYPvP:                   usdjpyRes,
		AbortedHerstattCheck:        abortRes,
		SampleOutboundPacs009:       string(eurusdRes.OutboundPacs009XML),
		EURCamt053XML:               string(eurCamt053Bytes),
		EURNostroReconcile:          eurRecon,
		USDCamt054XML:               string(usdCamt054Bytes),
		USDCamt054Ingest:            usdCamt054Res,
		EURIntradayStress:           eurStress,
		ZeroHerstattVerified:        zeroHerstatt && sweepRes.TrialBalanceOK && sweepRes.BalanceSheetOK,
		LedgerSequence:              int64(snap.SettledPvPCount + snap.AbortedPvPCount + 16),
		Tickets:                     tickets,
		AnalyticsRows:               analyticsRows,
		JoinExplainFirstStep:        firstEQP,
		AutoIndexExplainStep:        autoEQP,
		MergeJoinExplainStep:        mergeEQP,
		BloomJoinExplainStep:        bloomEQP,
		JSONBAuditCount:             jsonbCount,
		PageChecksumRoot:            csumRoot,
		Stat4SampleCount:            stat4Count,
		MultilateralNetting:         nettingReport,
		NettingSettlement:           nettingSettle,
		CSAVariationMargin:          csaVM,
		CSACollateralPost:           csaPostRes,
		Colr003XML:                  string(colr003Bytes),
		Colr004XML:                  string(colr004Bytes),
		UMRInitialMargin:            umrIM,
		UMRCustodianPosition:        umrPos,
		CorrespondentWire:           corrWire,
		PaymentRecall:               resolvedRecall,
		Camt056XML:                  string(camt056Bytes),
		Camt029XML:                  string(camt029Bytes),
		UpdateFromRows:              updFromRows,
		ReplicaPatchsetBytes:        patchBytesLen,
		CapitalEvaluation:           capitalRep,
		LiquiditySweep:              sweepRes,
		Camt052XML:                  string(sweepRes.IntradayCamt052XML),
		RollupGroupingRows:          rollupRows,
		RTreeKNNNearestHub:          nearestHub,
		WALStreamBatchBytes:         walStreamBytes,
		FRTBEvaluation:              frtbEval,
		ReturnableCorrespondentWire: pacs004OrigWire,
		PaymentReturnPacs004:        pacs004Ret,
		Pacs004XML:                  string(pacs004Ret.Pacs004XML),
		StrictExprIndexStep:         strictExprStep,
		SpreadP95Bps:                spreadP95Bps,
		SpreadMedianBps:             spreadMedianBps,
		SpreadModeCorridor:          spreadModeCorridor,
		SolvencyProof:               solvProof,
		SolvencyOpenings:            solvOpenings,
		SolvencyProofVerified:       true,
		SolvencyCustomerInclusionOK: allInclusionsOK,
		SolvencyMinBufferMinor:      solvencyMinBufferMinor,
		SolvencyRangeBits:           solvencyRangeBits,
		SolvencyAssetCount:          len(solvencyAssetsMinor),
		SolvencyLiabilityCount:      len(solvencyLiabilitiesMinor),

		Pillar1Capital:                pillar1Rep,
		TotalPillar1CapitalMinor:      pillar1Rep.TotalPillar1CapitalMinor,
		DRCCapitalChargeMinor:         pillar1Rep.DRCCapitalMinor,
		RRAOCapitalChargeMinor:        pillar1Rep.RRAOCapitalMinor,
		Camt054CreditXML:              string(camt054CreditBytes),
		Camt054DebitXML:               string(camt054DebitBytes),
		IntradayLiquidityLadder:       intradayLadder,
		ClosingAvailableMinor:         intradayLadder.ClosingAvailableMinor,
		PeakIntradayUsageMinor:        intradayLadder.MaxIntradayLiquidityUsageMinor,
		MaxNetNegativeCumulativeMinor: maxNetNegativeCumulativeMinor,
		VectorizedGroupByRowCount:     vecGroupRows,
		VectorizedHashJoinRowCount:    vecJoinRows,
		VectorizedSQLParityOK:         vecParityOK,
		WindowExcludePeerSumBps:       winExcludeBps,
		RowValueSeekExplainStep:       rvSeekStep,
		RowValueSeekDealCount:         rvSeekCount,
		FROSTThreshold:                3,
		FROSTParticipants:             5,
		FROSTSettlementDigestHex:      frostDigestHex,
		FROSTCustodianQuorumOK:        frostQuorumOK,
		FROSTShareRefreshOK:           frostRefreshOK,
		SPDZMACVerifiedOK:             spdzMACOK,
		SPDZNetExposuresMinor:         spdzNetMinor,
		SPDZGrossExposureMinor:        spdzGrossMinor,
		SPDZHHIBps:                    spdzHHIBps,
		PSIMatchedUETRCount:           psiMatchedCount,
		PSIMatchedUETRs:               psiMatchedUETRs,
		V170Unification:               v170Rep,
		V180Unification:               v180Rep,
		V1120Unification:              v1120Rep,
		V1150Unification:              v1150Rep,
	}, nil
}

func populateAndQuerySQLiteAnalytics(ctx context.Context, sqlitePath string) ([]CorridorAnalyticsRow, string, string, string, string, int, string, int, int, int, error) {
	if sqlitePath != "" && sqlitePath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("mkdir sqlite dir: %w", err)
		}
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("sqlite.OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		DROP TABLE IF EXISTS deal_commentary_fts;
		DROP TABLE IF EXISTS correspondent_directory;
		DROP TABLE IF EXISTS deal_audit_log;
		DROP TABLE IF EXISTS fx_deals;
		DROP TABLE IF EXISTS nostro_corridors;
		DROP TABLE IF EXISTS counterparties;

		CREATE TABLE counterparties (
			bic TEXT PRIMARY KEY,
			legal_name TEXT NOT NULL,
			tier_band INTEGER NOT NULL
		) WITHOUT ROWID;

		CREATE TABLE nostro_corridors (
			corridor TEXT PRIMARY KEY,
			clearing_rail TEXT NOT NULL
		);

		CREATE TABLE fx_deals (
			id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			counterparty_bic TEXT NOT NULL,
			status TEXT NOT NULL,
			spread_pnl_bps INTEGER NOT NULL
		);
		CREATE INDEX idx_fx_deals_status ON fx_deals(status);
		CREATE INDEX idx_fx_deals_corridor ON fx_deals(corridor);
		CREATE INDEX idx_fx_deals_status_corridor ON fx_deals(status, corridor);

		CREATE TABLE deal_audit_log (
			id INTEGER PRIMARY KEY,
			deal_id INTEGER NOT NULL,
			uetr TEXT NOT NULL,
			audit_jsonb BLOB
		);
		CREATE INDEX idx_deal_audit_deal_id ON deal_audit_log(deal_id);

		-- Unindexed >= 64-row reference table exercised by SQLite v0.8.0 AUTOMATIC COVERING INDEX joins.
		CREATE TABLE correspondent_directory (
			bic TEXT NOT NULL,
			nostro_agent TEXT NOT NULL,
			settlement_cutoff_utc TEXT NOT NULL
		);

		-- FTS5 virtual table with UNINDEXED internal_audit_tag for NEAR(...) and ^ initial-token queries.
		CREATE VIRTUAL TABLE deal_commentary_fts USING fts5(
			corridor,
			bic,
			commentary,
			internal_audit_tag UNINDEXED
		);
	`); err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("sqlite schema setup: %w", err)
	}

	if _, err := eng.Exec(ctx, `
		INSERT INTO counterparties (bic, legal_name, tier_band) VALUES
			('DEUTDEFFXXX', 'Deutsche Bank AG Frankfurt', 10),
			('BARCGB22XXX', 'Barclays Bank PLC London', 10),
			('BOTKJPJTXXX', 'MUFG Bank Ltd Tokyo', 20),
			('BNPAFRPPXXX', 'BNP Paribas SA Paris', 30);

		INSERT INTO nostro_corridors (corridor, clearing_rail) VALUES
			('EUR/USD', 'CLS_PVP_PACS009'),
			('GBP/USD', 'CLS_PVP_PACS009'),
			('USD/JPY', 'CLS_PVP_PACS009');

		INSERT INTO correspondent_directory (bic, nostro_agent, settlement_cutoff_utc) VALUES
			('DEUTDEFFXXX', 'TARGET2-FRANKFURT-CLM', '16:00Z'),
			('BARCGB22XXX', 'BOE-CHAPS-LONDON-RTGS', '15:30Z'),
			('BOTKJPJTXXX', 'BOJ-NET-TOKYO-PVP', '06:00Z'),
			('BNPAFRPPXXX', 'TARGET2-PARIS-CLM', '16:00Z');
	`); err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("seed counterparties/corridors: %w", err)
	}

	for i := 1; i <= 68; i++ {
		if i <= 20 {
			if _, err := eng.Exec(ctx,
				`INSERT INTO counterparties (bic, legal_name, tier_band) VALUES (?, ?, 40)`,
				fmt.Sprintf("REGIONAL%02dXX", i), fmt.Sprintf("Regional Correspondent Bank %02d", i),
			); err != nil {
				return nil, "", "", "", "", 0, "", 0, 0, 0, err
			}
			if _, err := eng.Exec(ctx,
				`INSERT INTO nostro_corridors (corridor, clearing_rail) VALUES (?, 'SWIFT_PACS009')`,
				fmt.Sprintf("CCY%02d/USD", i),
			); err != nil {
				return nil, "", "", "", "", 0, "", 0, 0, 0, err
			}
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO correspondent_directory (bic, nostro_agent, settlement_cutoff_utc) VALUES (?, ?, '17:00Z')`,
			fmt.Sprintf("REGIONAL%02dXX", i), fmt.Sprintf("REGIONAL-RTGS-%02d", i),
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
	}

	// Insert 60 historical deal batches (distinct status tags so sqlite_stat1 avgEq == 2)
	// while deal_audit_log is listed FIRST in FROM with 63 rows.
	for i := 100; i < 160; i++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, 'EUR/USD', 'DEUTDEFFXXX', ?, 4)`,
			i, fmt.Sprintf("ARCHIVED_BATCH_%03d", i),
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr, audit_jsonb) VALUES (?, ?, ?, jsonb(?))`,
			i, i, fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			fmt.Sprintf(`{"batch":%d,"rail":"ARCHIVE","herstatt":0}`, i),
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
	}

	settledDeals := []struct {
		id      int64
		corr    string
		bic     string
		bps     int64
		uetr    string
		comment string
		audit   string
	}{
		{1, "EUR/USD", "DEUTDEFFXXX", 14, "a18f4b62-3d19-4c9a-9f11-7102c81a4001", "CLS atomic PvP settlement confirmed against TARGET2 Frankfurt Nostro", "INTERNAL_AUDIT_ONLY_DEUT_01"},
		{2, "GBP/USD", "BARCGB22XXX", 18, "b29e5c73-4e20-4d8b-8a22-8213d92b5002", "CLS atomic PvP liquidity window cleared via CHAPS London", "INTERNAL_AUDIT_ONLY_BARC_02"},
		{3, "USD/JPY", "BOTKJPJTXXX", 11, "c30f6d84-5f31-4e7c-9b33-9324ea3c6003", "CLS atomic PvP BOJ-NET Tokyo zero-decimal JPY finality verified", "INTERNAL_AUDIT_ONLY_BOTK_03"},
	}
	for _, d := range settledDeals {
		if _, err := eng.Exec(ctx,
			`INSERT INTO fx_deals (id, corridor, counterparty_bic, status, spread_pnl_bps) VALUES (?, ?, ?, 'SETTLED', ?)`,
			d.id, d.corr, d.bic, d.bps,
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_audit_log (id, deal_id, uetr, audit_jsonb) VALUES (?, ?, ?, jsonb(?))`,
			d.id, d.id, d.uetr,
			fmt.Sprintf(`{"deal_id":%d,"corridor":%q,"rail":"CLS_PVP","herstatt":0}`, d.id, d.corr),
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
		if _, err := eng.Exec(ctx,
			`INSERT INTO deal_commentary_fts (rowid, corridor, bic, commentary, internal_audit_tag) VALUES (?, ?, ?, ?, ?)`,
			d.id, d.corr, d.bic, d.comment, d.audit,
		); err != nil {
			return nil, "", "", "", "", 0, "", 0, 0, 0, err
		}
	}
	if _, err := eng.Exec(ctx, `
		INSERT INTO deal_commentary_fts (rowid, corridor, bic, commentary, internal_audit_tag) VALUES
			(4, 'EUR/USD', 'BNPAFRPPXXX', 'Guardrailed Herstatt pay-in timeout aborted with zero principal exposure', 'INTERNAL_AUDIT_ONLY_BNPA_04');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('integrity-check');
		INSERT INTO deal_commentary_fts(deal_commentary_fts) VALUES ('optimize');
		ANALYZE;
	`); err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("FTS5 control + ANALYZE: %w", err)
	}

	stat4QR, err := eng.Query(ctx, `SELECT COUNT(*) FROM sqlite_stat4`)
	if err != nil || len(stat4QR.Rows) == 0 {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("query sqlite_stat4 count: %w", err)
	}
	stat4Count := int(stat4QR.Rows[0][0].Int64())

	// Verify cost-based join reordering + AUTOMATIC COVERING INDEX on unindexed correspondent_directory!
	eqp, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT d.id, d.corridor, d.counterparty_bic, c.clearing_rail, cp.tier_band, d.spread_pnl_bps, cd.settlement_cutoff_utc
		FROM deal_audit_log a
		INNER JOIN fx_deals d ON d.id = a.deal_id
		INNER JOIN nostro_corridors c ON c.corridor = d.corridor
		INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
		INNER JOIN correspondent_directory cd ON cd.bic = d.counterparty_bic
		WHERE d.status = 'SETTLED'
	`)
	if err != nil || len(eqp.Rows) == 0 {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("EXPLAIN QUERY PLAN join failed: %w", err)
	}
	firstStep := eqp.Rows[0][3].AsString()
	var autoStep string
	for _, r := range eqp.Rows {
		stepText := r[3].AsString()
		if strings.Contains(stepText, "AUTOMATIC COVERING INDEX") {
			autoStep = stepText
			break
		}
	}

	// Verify SQLite v0.9.0 streaming Sort-Merge Equi-Join, Bloom-filter Hash Semi-Join, and binary JSONB extraction!
	_, _ = eng.Exec(ctx, `PRAGMA prefer_merge_join = ON`)
	mergeEQP, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT d.id, a.uetr
		FROM fx_deals d
		INNER JOIN deal_audit_log a ON a.deal_id = d.id
	`)
	_, _ = eng.Exec(ctx, `PRAGMA prefer_merge_join = OFF`)
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("EXPLAIN MERGE JOIN failed: %w", err)
	}
	var mergeStep string
	for _, r := range mergeEQP.Rows {
		if strings.Contains(r[3].AsString(), "MERGE JOIN") {
			mergeStep = r[3].AsString()
			break
		}
	}

	bloomEQP, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT id FROM fx_deals WHERE corridor IN (SELECT corridor FROM nostro_corridors WHERE clearing_rail = 'CLS_PVP_PACS009')
	`)
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("EXPLAIN BLOOM SEMI JOIN failed: %w", err)
	}
	var bloomStep string
	for _, r := range bloomEQP.Rows {
		if strings.Contains(r[3].AsString(), "BLOOM") {
			bloomStep = r[3].AsString()
			break
		}
	}

	jsonbQR, err := eng.Query(ctx, `
		SELECT COUNT(*) FROM deal_audit_log
		WHERE json_valid(audit_jsonb, 8) = 1 AND jsonb_extract(audit_jsonb, '$.rail') = 'CLS_PVP'
	`)
	if err != nil || len(jsonbQR.Rows) == 0 {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("JSONB audit query failed: %w", err)
	}
	jsonbCount := int(jsonbQR.Rows[0][0].Int64())

	// Execute multi-table join + explicit INDEXED BY + AUTOMATIC COVERING INDEX + SQL:2011 GROUPS window peer-band analytics.
	qr, err := eng.Query(ctx, `
		WITH joined AS (
			SELECT
				d.id AS deal_id,
				d.corridor AS corridor,
				d.counterparty_bic AS counterparty_bic,
				c.clearing_rail AS rail,
				cp.tier_band AS tier_band,
				d.spread_pnl_bps AS spread_pnl_bps,
				cd.settlement_cutoff_utc AS settlement_cutoff
			FROM deal_audit_log a
			INNER JOIN fx_deals d INDEXED BY idx_fx_deals_status ON d.id = a.deal_id
			INNER JOIN nostro_corridors c ON c.corridor = d.corridor
			INNER JOIN counterparties cp ON cp.bic = d.counterparty_bic
			INNER JOIN correspondent_directory cd ON cd.bic = d.counterparty_bic
			WHERE d.status = 'SETTLED'
		)
		SELECT
			deal_id,
			corridor,
			counterparty_bic,
			rail,
			tier_band,
			spread_pnl_bps,
			SUM(spread_pnl_bps) OVER (
				ORDER BY tier_band
				GROUPS BETWEEN 0 PRECEDING AND 1 FOLLOWING
				EXCLUDE TIES
			) AS peer_band_pnl_sum,
			settlement_cutoff
		FROM joined
		ORDER BY deal_id
	`)
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("SQLite v0.10.0 join + GROUPS window query: %w", err)
	}

	rows := make([]CorridorAnalyticsRow, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		rows = append(rows, CorridorAnalyticsRow{
			DealID:            r[0].Int64(),
			Corridor:          r[1].AsString(),
			CounterpartyBIC:   r[2].AsString(),
			Rail:              r[3].AsString(),
			TierBand:          r[4].Int64(),
			SpreadPnLBps:      r[5].Int64(),
			PeerBandPnLBpsSum: r[6].Int64(),
			SettlementCutoff:  r[7].AsString(),
		})
	}

	// Verify SQLite v0.10.0 PostgreSQL / SQLite 3.33+ UPDATE ... FROM ... RETURNING + Session Patchset Replication!
	if _, err := eng.Exec(ctx, `
		DROP TABLE IF EXISTS umr_corridor_margins;
		CREATE TABLE umr_corridor_margins (
			deal_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			tier_weight_bps INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO umr_corridor_margins (deal_id, corridor) VALUES (1, 'EUR/USD'), (2, 'GBP/USD'), (3, 'USD/JPY');
	`); err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("umr_corridor_margins DDL: %w", err)
	}
	sess, err := eng.StartSession("umr_corridor_margins")
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("StartSession: %w", err)
	}
	updQR, err := eng.Query(ctx, `
		UPDATE umr_corridor_margins AS m
		SET tier_weight_bps = d.spread_pnl_bps * 10
		FROM fx_deals AS d
		WHERE d.id = m.deal_id AND d.status = 'SETTLED'
		RETURNING m.deal_id, m.tier_weight_bps
	`)
	if err != nil {
		_ = sess.Close()
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("UPDATE ... FROM ... RETURNING: %w", err)
	}
	patchBytes, err := sess.Patchset()
	_ = sess.Close()
	if err != nil || len(patchBytes) == 0 {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("Session.Patchset: len=%d err=%v", len(patchBytes), err)
	}
	replicaEng, err := sqlite.OpenEngine(":memory:")
	if err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, err
	}
	_, _ = replicaEng.Exec(ctx, `CREATE TABLE umr_corridor_margins (deal_id INTEGER PRIMARY KEY, corridor TEXT NOT NULL, tier_weight_bps INTEGER NOT NULL DEFAULT 0); INSERT INTO umr_corridor_margins (deal_id, corridor) VALUES (1, 'EUR/USD'), (2, 'GBP/USD'), (3, 'USD/JPY');`)
	repStats, err := replicaEng.ApplyChangeset(ctx, patchBytes, func(_ sqlite.ConflictInfo) sqlite.ConflictAction {
		return sqlite.ConflictReplace
	})
	_ = replicaEng.Close()
	if err != nil || repStats.Updated != 3 {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("replica ApplyChangeset: stats=%+v err=%v", repStats, err)
	}

	if _, err := eng.Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("wal_checkpoint: %w", err)
	}
	csumRep, err := eng.VerifyPageChecksums(ctx)
	if err != nil || !csumRep.IntegrityOK {
		return nil, "", "", "", "", 0, "", 0, 0, 0, fmt.Errorf("VerifyPageChecksums: rep=%+v err=%v", csumRep, err)
	}
	return rows, firstStep, autoStep, mergeStep, bloomStep, jsonbCount, csumRep.MerkleRootSHA256, stat4Count, len(updQR.Rows), len(patchBytes), nil
}

func verifySQLiteV0110BlotterExtensions(ctx context.Context, sqlitePath string) (int, string, int, error) {
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return 0, "", 0, fmt.Errorf("verifySQLiteV0110 OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		DROP TABLE IF EXISTS clearing_hubs_rtree;
		CREATE VIRTUAL TABLE clearing_hubs_rtree USING rtree(id, min_lat, max_lat, min_lon, max_lon, +hub_code, +rail_tier);
		INSERT INTO clearing_hubs_rtree (id, min_lat, max_lat, min_lon, max_lon, hub_code, rail_tier) VALUES
			(1, 51.50, 51.52, -0.10, -0.08, 'LONDON-CHAPS-CLS', 'G10-PRIMARY'),
			(2, 50.10, 50.12, 8.67, 8.69, 'FRANKFURT-TARGET2', 'G10-PRIMARY'),
			(3, 40.70, 40.72, -74.02, -74.00, 'NEWYORK-FEDWIRE', 'G10-PRIMARY'),
			(4, 35.67, 35.69, 139.75, 139.77, 'TOKYO-BOJNET', 'G10-PRIMARY');
	`); err != nil {
		return 0, "", 0, fmt.Errorf("clearing_hubs_rtree DDL/seed: %w", err)
	}
	knnHits, err := eng.QueryRTreeKNN(ctx, "clearing_hubs_rtree", []float64{51.51, -0.09}, 2)
	if err != nil || len(knnHits) < 1 || len(knnHits[0].AuxValues) < 1 {
		return 0, "", 0, fmt.Errorf("QueryRTreeKNN failed: hits=%+v err=%v", knnHits, err)
	}
	nearestHub := knnHits[0].AuxValues[0].AsString()

	rollupQR, err := eng.Query(ctx, `
		SELECT corridor, counterparty_bic, GROUPING(corridor, counterparty_bic) AS gmask, SUM(spread_pnl_bps)
		FROM fx_deals
		WHERE status = 'SETTLED'
		GROUP BY ROLLUP(corridor, counterparty_bic)
	`)
	if err != nil || len(rollupQR.Rows) < 4 {
		return 0, "", 0, fmt.Errorf("GROUP BY ROLLUP failed: rows=%d err=%v", len(rollupQR.Rows), err)
	}

	// Verify RGW1 Online Physical WAL-Frame Streaming Replication on an ephemeral primary/replica pair
	walDir, err := os.MkdirTemp("", "rawgo-fx-walstream-*")
	if err != nil {
		return 0, "", 0, err
	}
	defer os.RemoveAll(walDir)
	primPath := filepath.Join(walDir, "primary.sqlite")
	repPath := filepath.Join(walDir, "replica.sqlite")
	primEng, err := sqlite.OpenEngine(primPath)
	if err != nil {
		return 0, "", 0, err
	}
	_, _ = primEng.Exec(ctx, `PRAGMA journal_mode = WAL; CREATE TABLE sweep_watermarks (ccy TEXT PRIMARY KEY, target_minor INTEGER NOT NULL); INSERT INTO sweep_watermarks VALUES ('USD', 2000000000);`)
	snapPos, err := primEng.SnapshotWithPosition(ctx, repPath)
	if err != nil {
		_ = primEng.Close()
		return 0, "", 0, err
	}
	_, _ = primEng.Exec(ctx, `UPDATE sweep_watermarks SET target_minor = 2050000000 WHERE ccy = 'USD'; INSERT INTO sweep_watermarks VALUES ('EUR', 1500000000);`)
	walBatch, expPos, err := primEng.ExportWALFramesSince(snapPos.CommitSeq)
	_ = primEng.Close()
	if err != nil || len(walBatch) == 0 {
		return 0, "", 0, fmt.Errorf("ExportWALFramesSince: %w", err)
	}
	repEng, err := sqlite.OpenEngine(repPath)
	if err != nil {
		return 0, "", 0, err
	}
	appPos, err := repEng.ApplyWALStreamBatch(ctx, walBatch)
	_ = repEng.Close()
	if err != nil || appPos.CommitSeq != expPos.CommitSeq {
		return 0, "", 0, fmt.Errorf("ApplyWALStreamBatch: appPos=%+v expPos=%+v err=%v", appPos, expPos, err)
	}

	if _, err := eng.Exec(ctx, `ANALYZE; PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		return 0, "", 0, fmt.Errorf("final ANALYZE + wal_checkpoint: %w", err)
	}
	return len(rollupQR.Rows), nearestHub, len(walBatch), nil
}

func verifySQLiteV0120BlotterExtensions(ctx context.Context, sqlitePath string) (string, float64, float64, string, string, error) {
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return "", 0, 0, "", "", fmt.Errorf("verifySQLiteV0120 OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		DROP TABLE IF EXISTS strict_spread_quotes;
		CREATE TABLE strict_spread_quotes (
			quote_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			spread_bps REAL NOT NULL,
			latency_us INT NOT NULL,
			desk_tier TEXT NOT NULL
		) STRICT;
		CREATE INDEX idx_strict_spread_corridor_expr ON strict_spread_quotes(LOWER(corridor), (latency_us / 10), quote_id);
	`); err != nil {
		return "", 0, 0, "", "", fmt.Errorf("strict_spread_quotes DDL: %w", err)
	}

	// Verify STRICT runtime type enforcement rejects non-numeric text into REAL column.
	if _, err := eng.Exec(ctx, `INSERT INTO strict_spread_quotes VALUES (999, 'EUR/USD', 'invalid-bps', 100, 'G10-CLS')`); !errors.Is(err, sqlite.ErrConstraint) {
		return "", 0, 0, "", "", fmt.Errorf("expected sqlite.ErrConstraint on STRICT table type violation, got %v", err)
	}

	if _, err := eng.Exec(ctx, `
		INSERT INTO strict_spread_quotes (quote_id, corridor, spread_bps, latency_us, desk_tier) VALUES
			(1, 'EUR/USD', 1.20, 110, 'G10-CLS'),
			(2, 'EUR/USD', 1.40, 120, 'G10-CLS'),
			(3, 'EUR/USD', 1.60, 130, 'G10-CLS'),
			(4, 'GBP/USD', 1.80, 140, 'G10-CLS'),
			(5, 'EUR/USD', 2.00, 150, 'G10-CLS'),
			(6, 'USD/JPY', 2.20, 160, 'G10-CLS'),
			(7, 'GBP/USD', 2.50, 180, 'G10-CLS'),
			(8, 'USD/JPY', 3.10, 210, 'G10-CLS'),
			(9, 'EUR/USD', 4.50, 290, 'G10-CLS');
	`); err != nil {
		return "", 0, 0, "", "", fmt.Errorf("strict_spread_quotes seed: %w", err)
	}

	eqpExpr, err := eng.Query(ctx, `
		EXPLAIN QUERY PLAN
		SELECT quote_id, LOWER(corridor)
		FROM strict_spread_quotes
		WHERE LOWER(corridor) = 'eur/usd' AND (latency_us / 10) = 12
	`)
	if err != nil {
		return "", 0, 0, "", "", fmt.Errorf("EXPLAIN QUERY PLAN strict_spread_quotes: %w", err)
	}
	var strictExprStep string
	for _, r := range eqpExpr.Rows {
		if strings.Contains(r[3].AsString(), "idx_strict_spread_corridor_expr") {
			strictExprStep = r[3].AsString()
			break
		}
	}
	if strictExprStep == "" {
		return "", 0, 0, "", "", fmt.Errorf("expected expression index pushdown in EQP, got %+v", eqpExpr.Rows)
	}

	covRes, err := eng.Query(ctx, `
		SELECT quote_id, LOWER(corridor)
		FROM strict_spread_quotes
		WHERE LOWER(corridor) = 'eur/usd' AND (latency_us / 10) = 12
	`)
	if err != nil || len(covRes.Rows) != 1 || covRes.Rows[0][0].Int64() != 2 {
		return "", 0, 0, "", "", fmt.Errorf("covering expression index lookup failed: rows=%+v err=%v", covRes, err)
	}
	if lookups := eng.TableLookupsLastQuery(); lookups != 0 {
		return "", 0, 0, "", "", fmt.Errorf("expected 0 base-table lookups on covering expression index, got %d", lookups)
	}

	pctQR, err := eng.Query(ctx, `
		SELECT
			PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY spread_bps ASC),
			MEDIAN(spread_bps),
			MODE() WITHIN GROUP (ORDER BY corridor ASC)
		FROM strict_spread_quotes
	`)
	if err != nil || len(pctQR.Rows) != 1 {
		return "", 0, 0, "", "", fmt.Errorf("ordered-set quantiles query failed: rows=%+v err=%v", pctQR, err)
	}
	spreadP95 := pctQR.Rows[0][0].Float64()
	spreadMedian := pctQR.Rows[0][1].Float64()
	spreadMode := pctQR.Rows[0][2].AsString()

	if _, err := eng.Exec(ctx, `ANALYZE; PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		return "", 0, 0, "", "", fmt.Errorf("v0120 ANALYZE + wal_checkpoint: %w", err)
	}
	csumRep, err := eng.VerifyPageChecksums(ctx)
	if err != nil || !csumRep.IntegrityOK {
		return "", 0, 0, "", "", fmt.Errorf("v0120 VerifyPageChecksums: rep=%+v err=%v", csumRep, err)
	}
	return strictExprStep, spreadP95, spreadMedian, spreadMode, csumRep.MerkleRootSHA256, nil
}

func certifyFROSTCustodianSettlement(pillar1 *ledger.FRTBPillar1Report, ladder *ledger.BCBS248IntradayLadderReport) (bool, bool, string, error) {
	msgDigest := sha256.Sum256([]byte(fmt.Sprintf(
		"CLS-PILLAR1-SETTLE|%s|CAP=%d|CLOSE=%d|PEAK=%d",
		pillar1.AuditHashHex,
		pillar1.TotalPillar1CapitalMinor,
		ladder.ClosingAvailableMinor,
		ladder.MaxIntradayLiquidityUsageMinor,
	)))
	digestHex := hex.EncodeToString(msgDigest[:])

	keyGen, err := dkg.RunFROSTKeyGen(3, 5)
	if err != nil {
		return false, false, "", fmt.Errorf("dkg.RunFROSTKeyGen(3, 5): %w", err)
	}

	signWithQuorum := func(kg *dkg.FROSTKeyGenOutput, indices []int) (*dkg.FROSTSignature, error) {
		nonces := make([]*dkg.FROSTSigningNonces, len(indices))
		commitments := make([]dkg.FROSTCommitment, len(indices))
		for k, idx := range indices {
			n, c, cErr := dkg.FROSTRound1Commit(kg.SignerShares[idx])
			if cErr != nil {
				return nil, fmt.Errorf("FROSTRound1Commit[%d]: %w", idx, cErr)
			}
			nonces[k] = n
			commitments[k] = c
		}
		sigShares := make([]dkg.FROSTSignatureShare, len(indices))
		for k, idx := range indices {
			sh, sErr := dkg.FROSTRound2SignShare(
				kg.SignerShares[idx],
				nonces[k],
				msgDigest[:],
				commitments,
				kg.GroupPublic.GroupPublicKey,
				3,
			)
			if sErr != nil {
				return nil, fmt.Errorf("FROSTRound2SignShare[%d]: %w", idx, sErr)
			}
			sigShares[k] = sh
		}
		sig, cheaters, aErr := dkg.FROSTAggregate(kg.GroupPublic, msgDigest[:], commitments, sigShares)
		if aErr != nil || len(cheaters) != 0 {
			return nil, fmt.Errorf("FROSTAggregate: err=%v cheaters=%v", aErr, cheaters)
		}
		return sig, nil
	}

	sigInitial, err := signWithQuorum(keyGen, []int{0, 2, 4})
	if err != nil {
		return false, false, "", err
	}
	quorumOK := dkg.FROSTVerify(keyGen.GroupPublic.GroupPublicKey, msgDigest[:], sigInitial)
	if !quorumOK {
		return false, false, "", errors.New("initial FROST (3, 5) custodian signature verification failed")
	}

	refreshed, err := dkg.FROSTRefreshShares(keyGen)
	if err != nil {
		return false, false, "", fmt.Errorf("dkg.FROSTRefreshShares: %w", err)
	}
	if !refreshed.GroupPublic.GroupPublicKey.Equal(keyGen.GroupPublic.GroupPublicKey) {
		return false, false, "", errors.New("FROSTRefreshShares altered group public key")
	}
	sigRefreshed, err := signWithQuorum(refreshed, []int{1, 3, 4})
	if err != nil {
		return false, false, "", err
	}
	// Verify refreshed quorum signature against the preserved ORIGINAL group public key.
	refreshOK := dkg.FROSTVerify(keyGen.GroupPublic.GroupPublicKey, msgDigest[:], sigRefreshed)
	if !refreshOK {
		return false, false, "", errors.New("refreshed FROST (3, 5) custodian signature verification failed")
	}
	return quorumOK, refreshOK, digestHex, nil
}

func evaluateMPCConfidentialNettingAndPSI(eurusdUETR, gbpusdUETR, usdjpyUETR, abortUETR string) (bool, []int64, int64, int64, int, []string, error) {
	// 4 correspondent FX desks submitting confidential signed currency bucket positions [EUR, GBP, JPY] in USD minor units.
	correspondentDeskBooks := [][]int64{
		{4_200_000_00, -1_800_000_00, 2_500_000_00},  // Desk 1: RAWGUS33XXX New York
		{-3_100_000_00, 2_400_000_00, -900_000_00},   // Desk 2: DEUTDEFFXXX Frankfurt
		{1_500_000_00, -1_900_000_00, -2_100_000_00}, // Desk 3: BARCGB22XXX London
		{-1_400_000_00, 800_000_00, 1_300_000_00},    // Desk 4: BOTKJPJTXXX Tokyo
	}
	spdzRep, err := mpc.ComputeConfidentialNetExposureSPDZ(correspondentDeskBooks)
	if err != nil {
		return false, nil, 0, 0, 0, nil, fmt.Errorf("mpc.ComputeConfidentialNetExposureSPDZ: %w", err)
	}
	macOK := spdzRep.MACTranscript != nil && spdzRep.MACTranscript.TotalSigma.IsZero()
	if !macOK {
		return false, nil, 0, 0, 0, nil, errors.New("SPDZ MAC check transcript failed")
	}

	localUETRs := []string{
		eurusdUETR,
		gbpusdUETR,
		usdjpyUETR,
		abortUETR,
		"f91a0c11-7b22-4d33-8e44-001122334455",
	}
	counterpartyUETRs := []string{
		usdjpyUETR,
		"e82b1d22-8c33-4e44-9f55-6677889900aa",
		eurusdUETR,
		gbpusdUETR,
		"d73c2e33-9d44-4f55-8a66-bbccddeeff00",
	}
	psiRes, err := mpc.RunECDHPrivateSetIntersection(localUETRs, counterpartyUETRs)
	if err != nil {
		return false, nil, 0, 0, 0, nil, fmt.Errorf("mpc.RunECDHPrivateSetIntersection: %w", err)
	}
	if psiRes.Cardinality != 3 || len(psiRes.Intersection) != 3 {
		return false, nil, 0, 0, 0, nil, fmt.Errorf("expected 3 matched CLS UETRs from ECDH-PSI, got %d (%v)", psiRes.Cardinality, psiRes.Intersection)
	}
	matched := append([]string(nil), psiRes.Intersection...)
	sort.Strings(matched)
	return macOK, append([]int64(nil), spdzRep.NetPositions...), spdzRep.GrossNetExposure, spdzRep.HHIConcentrationBps, psiRes.Cardinality, matched, nil
}

func verifySQLiteV0130BlotterExtensions(ctx context.Context, sqlitePath string) (int, int, bool, int64, string, int, error) {
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("verifySQLiteV0130 OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	// 1. Vectorized table scan, ExecuteVectorizedGroupBy & ExecuteVectorizedHashJoin with exact SQL parity verification.
	dealBatches, err := eng.ScanTableVectorized(ctx, "fx_deals", []string{"id", "corridor", "status", "spread_pnl_bps"}, 32)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("ScanTableVectorized(fx_deals): %w", err)
	}
	auditBatches, err := eng.ScanTableVectorized(ctx, "deal_audit_log", []string{"deal_id", "uetr"}, 32)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("ScanTableVectorized(deal_audit_log): %w", err)
	}

	vecGroup, err := sqlite.ExecuteVectorizedGroupBy(dealBatches, []int{1}, []sqlite.VectorAggSpec{
		{Op: sqlite.VectorAggCountStar, Alias: "deal_count"},
		{Op: sqlite.VectorAggSum, ColIdx: 3, Alias: "sum_bps"},
	})
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("ExecuteVectorizedGroupBy: %w", err)
	}
	sqlGroupQR, err := eng.Query(ctx, `SELECT corridor, COUNT(*), SUM(spread_pnl_bps) FROM fx_deals GROUP BY corridor ORDER BY corridor ASC`)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("SQL GROUP BY fx_deals: %w", err)
	}
	vecByCorridor := make(map[string][2]int64, vecGroup.RowCount)
	for r := 0; r < vecGroup.RowCount; r++ {
		corr := vecGroup.Columns[0].Strings[r]
		cnt := vecGroup.Columns[1].Int64s[r]
		sumBps := vecGroup.Columns[2].Int64s[r]
		vecByCorridor[corr] = [2]int64{cnt, sumBps}
	}
	parityOK := vecGroup.RowCount == len(sqlGroupQR.Rows) && vecGroup.RowCount == 3
	for _, row := range sqlGroupQR.Rows {
		got, exists := vecByCorridor[row[0].AsString()]
		if !exists || got[0] != row[1].Int64() || got[1] != row[2].Int64() {
			parityOK = false
			break
		}
	}

	vecJoinBatches, err := sqlite.ExecuteVectorizedHashJoin(dealBatches, 0, auditBatches, 0, []int{0, 1, 3}, []int{1}, 32)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("ExecuteVectorizedHashJoin: %w", err)
	}
	vecJoinRows := 0
	var vecJoinSumBps int64
	for _, jb := range vecJoinBatches {
		vecJoinRows += jb.RowCount
		for r := 0; r < jb.RowCount; r++ {
			bps := jb.Columns[2].Int64s[r]
			vecJoinSumBps += bps
		}
	}
	sqlJoinQR, err := eng.Query(ctx, `SELECT COUNT(*), SUM(d.spread_pnl_bps) FROM fx_deals d INNER JOIN deal_audit_log a ON a.deal_id = d.id`)
	if err != nil || len(sqlJoinQR.Rows) != 1 {
		return 0, 0, false, 0, "", 0, fmt.Errorf("SQL INNER JOIN parity query: %w", err)
	}
	if int64(vecJoinRows) != sqlJoinQR.Rows[0][0].Int64() || vecJoinSumBps != sqlJoinQR.Rows[0][1].Int64() {
		parityOK = false
	}
	if !parityOK {
		return 0, 0, false, 0, "", 0, fmt.Errorf("vectorized group-by/hash-join parity mismatch: groupRows=%d joinRows=%d joinSum=%d", vecGroup.RowCount, vecJoinRows, vecJoinSumBps)
	}

	// 2. SQL:2011 Window Frame EXCLUDE CURRENT ROW & EXCLUDE GROUP over settled FX deals.
	winQR, err := eng.Query(ctx, `
		SELECT
			id,
			SUM(spread_pnl_bps) OVER (
				ORDER BY id ASC
				ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING
				EXCLUDE CURRENT ROW
			) AS peer_exclude_row_bps,
			SUM(spread_pnl_bps) OVER (
				ORDER BY corridor ASC
				GROUPS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING
				EXCLUDE GROUP
			) AS peer_exclude_group_bps
		FROM fx_deals
		WHERE status = 'SETTLED'
		ORDER BY id ASC
	`)
	if err != nil || len(winQR.Rows) != 3 {
		return 0, 0, false, 0, "", 0, fmt.Errorf("window EXCLUDE query failed: rows=%+v err=%v", winQR, err)
	}
	// Settled deals: id=1 EUR/USD (14 bps), id=2 GBP/USD (18 bps), id=3 USD/JPY (11 bps); total = 43 bps.
	// For id=1 (EUR/USD), peer sum excluding current row / corridor group = 18 + 11 = 29 bps; sum across all 3 rows = (29 + 25 + 32) = 86 bps.
	var peerExcludeRowTotal int64
	for _, r := range winQR.Rows {
		if r[1].Int64() != r[2].Int64() {
			return 0, 0, false, 0, "", 0, fmt.Errorf("expected EXCLUDE CURRENT ROW == EXCLUDE GROUP on distinct settled corridors, got %+v", winQR.Rows)
		}
		peerExcludeRowTotal += r[1].Int64()
	}
	if winQR.Rows[0][1].Int64() != 29 || peerExcludeRowTotal != 86 {
		return 0, 0, false, 0, "", 0, fmt.Errorf("unexpected window EXCLUDE sums: first=%d total=%d", winQR.Rows[0][1].Int64(), peerExcludeRowTotal)
	}

	// 3. Multi-column row-value keyset cursor `(status, corridor) > ('ARCHIVED_BATCH_159', 'EUR/USD')` + `(status, corridor) IN (...)` composite B-Tree seeks.
	rvSQL := `
		SELECT id, status, corridor
		FROM fx_deals
		WHERE (status, corridor) > ('ARCHIVED_BATCH_159', 'EUR/USD')
		ORDER BY status ASC, corridor ASC
	`
	rvEQP, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+rvSQL)
	if err != nil {
		return 0, 0, false, 0, "", 0, fmt.Errorf("EXPLAIN QUERY PLAN row-value seek: %w", err)
	}
	var rvSeekStep string
	for _, r := range rvEQP.Rows {
		step := r[3].AsString()
		if strings.Contains(step, "idx_fx_deals_status_corridor") {
			rvSeekStep = step
			break
		}
	}
	if rvSeekStep == "" {
		return 0, 0, false, 0, "", 0, fmt.Errorf("expected idx_fx_deals_status_corridor composite B-Tree seek in EQP, got %+v", rvEQP.Rows)
	}
	rvQR, err := eng.Query(ctx, rvSQL)
	if err != nil || len(rvQR.Rows) != 3 {
		return 0, 0, false, 0, "", 0, fmt.Errorf("row-value keyset seek expected 3 settled deals, got rows=%+v err=%v", rvQR, err)
	}
	rvInQR, err := eng.Query(ctx, `
		SELECT id
		FROM fx_deals
		WHERE (status, corridor) IN (('SETTLED', 'EUR/USD'), ('SETTLED', 'USD/JPY'))
		ORDER BY id ASC
	`)
	if err != nil || len(rvInQR.Rows) != 2 || rvInQR.Rows[0][0].Int64() != 1 || rvInQR.Rows[1][0].Int64() != 3 {
		return 0, 0, false, 0, "", 0, fmt.Errorf("row-value IN composite seek mismatch: rows=%+v err=%v", rvInQR, err)
	}

	return vecGroup.RowCount, vecJoinRows, parityOK, peerExcludeRowTotal, rvSeekStep, len(rvQR.Rows), nil
}

// SearchDealCommentary executes a SQLite v0.8.0 FTS5 MATCH query (supporting NEAR(...) proximity
// and '^' initial-token anchors while keeping UNINDEXED audit tags non-searchable) joined against
// correspondent_directory via an AUTOMATIC COVERING INDEX.
func SearchDealCommentary(ctx context.Context, sqlitePath, rawQuery string) ([]CommentarySearchHit, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		q = "NEAR(atomic settlement, 3)"
	}
	eng, err := sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = eng.Close() }()

	sqlText := `
		SELECT
			deal_commentary_fts.rowid,
			deal_commentary_fts.corridor,
			deal_commentary_fts.bic,
			deal_commentary_fts.commentary,
			cd.nostro_agent,
			cd.settlement_cutoff_utc,
			bm25(deal_commentary_fts) AS score
		FROM deal_commentary_fts
		CROSS JOIN correspondent_directory cd
		WHERE deal_commentary_fts MATCH ? AND cd.bic = deal_commentary_fts.bic
		ORDER BY deal_commentary_fts.rowid
	`
	eqp, err := eng.Query(ctx, "EXPLAIN QUERY PLAN "+sqlText, q)
	if err != nil {
		return nil, "", err
	}
	var autoPlan string
	for _, r := range eqp.Rows {
		if strings.Contains(r[3].AsString(), "AUTOMATIC COVERING INDEX") {
			autoPlan = r[3].AsString()
			break
		}
	}

	qr, err := eng.Query(ctx, sqlText, q)
	if err != nil {
		return nil, "", err
	}
	hits := make([]CommentarySearchHit, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		hits = append(hits, CommentarySearchHit{
			RowID:            r[0].Int64(),
			Corridor:         r[1].AsString(),
			CounterpartyBIC:  r[2].AsString(),
			Commentary:       r[3].AsString(),
			NostroAgent:      r[4].AsString(),
			SettlementCutoff: r[5].AsString(),
			BM25Score:        r[6].Float64(),
		})
	}
	return hits, autoPlan, nil
}

// BuildBlotterTemplateData constructs the deterministic Blade template context and lossless
// PortableMoney + int64 JSON hydration state shared identically by Go view.Engine and JS IsomorphicBladeEngine.
func BuildBlotterTemplateData(book *TreasuryBook, chiefDealerName string) (map[string]any, []byte, error) {
	if book == nil {
		return nil, nil, errors.New("standalone: nil TreasuryBook")
	}

	var chiefDealer any
	if strings.TrimSpace(chiefDealerName) != "" {
		chiefDealer = map[string]any{
			"name":     strings.TrimSpace(chiefDealerName),
			"deskCode": DeskID,
		}
	}

	usdNostro := view.NewPortableMoney(book.Snapshot.Balances["USD"].NostroReserveMinor, "USD", 2)
	eurNostro := view.NewPortableMoney(book.Snapshot.Balances["EUR"].NostroReserveMinor, "EUR", 2)
	gbpNostro := view.NewPortableMoney(book.Snapshot.Balances["GBP"].NostroReserveMinor, "GBP", 2)
	jpyNostro := view.NewPortableMoney(book.Snapshot.Balances["JPY"].NostroReserveMinor, "JPY", 0)
	unrealizedPnL := view.NewPortableMoney(book.Revaluation.TotalUnrealizedPnLReportingMinor, "USD", 2)

	var (
		wave10Verified           bool
		wave10FlooredRWA         = view.NewPortableMoney(0, "USD", 2)
		wave10MDAHeadroom        = view.NewPortableMoney(0, "USD", 2)
		wave10Colr016PostHaircut = view.NewPortableMoney(0, "USD", 2)
		wave10SeniorSTCRWBps     int64
		wave10SimplexCost        int64
		wave10ZoneMapSkipPct     = "0.00%"
		wave10MLSEpoch           int64
		wave10AuditDigest        string
	)
	if u := book.V1150Unification; u != nil {
		wave10Verified = u.AllInvariantsVerified
		wave10FlooredRWA = view.NewPortableMoney(u.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.FlooredRWA, "USD", 2)
		wave10MDAHeadroom = view.NewPortableMoney(u.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.MDATriggerHeadroomMinor, "USD", 2)
		wave10Colr016PostHaircut = view.NewPortableMoney(u.SimplexTripartyCustodyAndCompression.TripartyColr016Report.TotalPostHaircutCollateralMinor, "USD", 2)
		wave10SeniorSTCRWBps = u.BaselSecuritizationAndOutputFloor.SeniorSTCRiskWeightBps
		wave10SimplexCost = u.SimplexTripartyCustodyAndCompression.SimplexResult.OptimalCost
		wave10ZoneMapSkipPct = fmt.Sprintf("%.2f%%", u.SQLiteQualifyLateralAndZoneMap.ZoneMapColdSkipRatioPct)
		wave10MLSEpoch = int64(u.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSEpochAfterUpdatePath)
		wave10AuditDigest = u.AuditDigestSHA256
	}

	portableRaw, err := view.EncodePortableState(map[string]any{
		"usd_nostro":              usdNostro,
		"eur_nostro":              eurNostro,
		"gbp_nostro":              gbpNostro,
		"jpy_nostro":              jpyNostro,
		"unrealized_pnl_usd":      unrealizedPnL,
		"wave10_floored_rwa_usd":  wave10FlooredRWA,
		"wave10_mda_headroom_usd": wave10MDAHeadroom,
		"treasury_epoch_i64":      int64(9_007_199_254_742_999),
		"herstatt_exposure":       book.AbortedHerstattCheck.HerstattExposureMinor,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("EncodePortableState: %w", err)
	}

	ticketMaps := make([]map[string]any, len(book.Tickets))
	for i, t := range book.Tickets {
		ticketMaps[i] = map[string]any{
			"id":              t.ID,
			"pair":            t.Pair,
			"rail":            t.Rail,
			"status":          t.Status,
			"soldLabel":       t.SoldLabel,
			"boughtLabel":     t.BoughtLabel,
			"rateLabel":       t.RateLabel,
			"counterpartyBIC": t.CounterpartyBIC,
		}
	}

	data := map[string]any{
		"desk": map[string]any{
			"chiefDealer": chiefDealer,
		},
		"institutionBIC":           InstitutionBIC,
		"ledgerSequence":           book.LedgerSequence,
		"usdNostro":                usdNostro,
		"eurNostro":                eurNostro,
		"gbpNostro":                gbpNostro,
		"jpyNostro":                jpyNostro,
		"unrealizedPnLUSD":         unrealizedPnL,
		"zeroHerstattVerified":     book.ZeroHerstattVerified,
		"dealerCommentary":         "**G10 Liquidity Normal** — Review [CLS Settlement Schedule](https://cls.treasury.rawgo.example/windows) and block [Untrusted Script](javascript:alert(1)).",
		"tickets":                  ticketMaps,
		"wave10Verified":           wave10Verified,
		"wave10FlooredRWA":         wave10FlooredRWA,
		"wave10MDAHeadroom":        wave10MDAHeadroom,
		"wave10Colr016PostHaircut": wave10Colr016PostHaircut,
		"wave10SeniorSTCRWBps":     wave10SeniorSTCRWBps,
		"wave10SimplexCost":        wave10SimplexCost,
		"wave10ZoneMapSkipPct":     wave10ZoneMapSkipPct,
		"wave10MLSEpoch":           wave10MLSEpoch,
		"wave10AuditDigest":        wave10AuditDigest,
		"portableStateJSON":        string(portableRaw),
	}
	return data, portableRaw, nil
}

// RenderBlotter renders resources/views/treasury/blotter.blade.html through viewEng.
func RenderBlotter(viewEng *view.Engine, templateName string, book *TreasuryBook, chiefDealerName string) (string, []byte, error) {
	if viewEng == nil {
		return "", nil, errors.New("standalone: nil view.Engine")
	}
	data, portableRaw, err := BuildBlotterTemplateData(book, chiefDealerName)
	if err != nil {
		return "", nil, err
	}
	rendered, err := viewEng.RenderBladeFragment(templateName, data)
	if err != nil {
		return "", nil, err
	}
	return rendered, portableRaw, nil
}

// SummaryPayload returns the canonical JSON summary exposed identically over HTTP, WS, TCP ("FXTK"), and UDP.
func SummaryPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":                           DeskID,
		"institution_bic":                   InstitutionBIC,
		"zero_herstatt_verified":            book.ZeroHerstattVerified,
		"all_trial_balances_ok":             book.Snapshot.AllTrialBalancesOK,
		"settled_pvp_count":                 book.Snapshot.SettledPvPCount,
		"aborted_pvp_count":                 book.Snapshot.AbortedPvPCount,
		"balances":                          book.Snapshot.Balances,
		"revaluation":                       book.Revaluation,
		"eur_nostro_reconciled":             book.EURNostroReconcile.ClosingReconciled,
		"usd_intraday_pending":              book.USDCamt054Ingest.IntradayPendingNetMinor,
		"bcbs248_pvp_saved_minor":           book.EURIntradayStress.PvPProtectedOutflowsSavedMinor,
		"analytics_rows":                    book.AnalyticsRows,
		"join_explain_first_step":           book.JoinExplainFirstStep,
		"auto_index_explain_step":           book.AutoIndexExplainStep,
		"merge_join_explain_step":           book.MergeJoinExplainStep,
		"bloom_join_explain_step":           book.BloomJoinExplainStep,
		"jsonb_audit_count":                 book.JSONBAuditCount,
		"page_checksum_root":                book.PageChecksumRoot,
		"stat4_sample_count":                book.Stat4SampleCount,
		"netting_compression_bps":           book.MultilateralNetting.CompressionEfficiencyBps,
		"csa_required_margin_usd":           book.CSAVariationMargin.RequiredTransferMinor,
		"umr_simm_posted_usd":               book.UMRInitialMargin.RequiredTransferMinor,
		"umr_vm_offset_usd":                 book.UMRInitialMargin.VMOffsetAppliedMinor,
		"recall_status":                     book.PaymentRecall.Status,
		"update_from_rows":                  book.UpdateFromRows,
		"replica_patchset_bytes":            book.ReplicaPatchsetBytes,
		"total_ccr_cva_cap_usd":             book.CapitalEvaluation.TotalCCRandCVACapitalMinor,
		"usd_sweep_action":                  book.LiquiditySweep.Action,
		"rollup_grouping_rows":              book.RollupGroupingRows,
		"rtree_knn_nearest_hub":             book.RTreeKNNNearestHub,
		"wal_stream_batch_bytes":            book.WALStreamBatchBytes,
		"frtb_total_capital_usd":            book.FRTBEvaluation.Capital.TotalCapitalMinor,
		"frtb_binding_scenario":             book.FRTBEvaluation.Capital.BindingScenario,
		"frtb_audit_hash_hex":               book.FRTBEvaluation.Capital.AuditHashHex,
		"pacs004_returned_gbp_minor":        book.PaymentReturnPacs004.ReturnedInterbankAmtMinor,
		"strict_expr_index_step":            book.StrictExprIndexStep,
		"spread_p95_bps":                    book.SpreadP95Bps,
		"spread_median_bps":                 book.SpreadMedianBps,
		"spread_mode_corridor":              book.SpreadModeCorridor,
		"solvency_proof_verified":           book.SolvencyProofVerified,
		"solvency_customer_inclusion_ok":    book.SolvencyCustomerInclusionOK,
		"solvency_min_buffer_minor":         book.SolvencyMinBufferMinor,
		"total_pillar1_capital_minor":       book.TotalPillar1CapitalMinor,
		"drc_capital_charge_minor":          book.DRCCapitalChargeMinor,
		"rrao_capital_charge_minor":         book.RRAOCapitalChargeMinor,
		"closing_available_minor":           book.ClosingAvailableMinor,
		"peak_intraday_usage_minor":         book.PeakIntradayUsageMinor,
		"row_value_seek_explain_step":       book.RowValueSeekExplainStep,
		"window_exclude_peer_sum_bps":       book.WindowExcludePeerSumBps,
		"frost_custodian_quorum_ok":         book.FROSTCustodianQuorumOK,
		"frost_share_refresh_ok":            book.FROSTShareRefreshOK,
		"spdz_mac_verified_ok":              book.SPDZMACVerifiedOK,
		"psi_matched_uetr_count":            book.PSIMatchedUETRCount,
		"irrbb_max_eve_loss_minor":          book.V170Unification.BaselAndSettlement.IRRBB.MaxEVELossMinor,
		"irrbb_max_eve_scenario":            book.V170Unification.BaselAndSettlement.IRRBB.MaxEVEShockScenario,
		"irrbb_outlier_breached":            book.V170Unification.BaselAndSettlement.IRRBB.OutlierBreached,
		"basel_lcr_bps":                     book.V170Unification.BaselAndSettlement.LCR.LCRBps,
		"basel_nsfr_bps":                    book.V170Unification.BaselAndSettlement.NSFR.NSFRBps,
		"pacs009_v10_settled_minor":         book.V170Unification.BaselAndSettlement.Pacs009V10.TotalSettledMinor,
		"l3_microprice_ticks":               book.V170Unification.MicrostructureAndAuctions.Microstructure.MicropriceTicks,
		"fba_clearing_price_ticks":          book.V170Unification.MicrostructureAndAuctions.FrequentBatchAuction.ClearingPriceTicks,
		"ust_single_stop_out_bps":           book.V170Unification.MicrostructureAndAuctions.TreasurySinglePrice.StopOutRateBps,
		"asof_aligned_trade_count":          len(book.V170Unification.LakehouseAndAnalytics.AsofAlignedRows),
		"parquet_bloom_pruned":              book.V170Unification.LakehouseAndAnalytics.ParquetBloomPruned,
		"roaring64_jaccard":                 book.V170Unification.LakehouseAndAnalytics.Roaring64JaccardIndex,
		"wal_lrc_repaired":                  book.V170Unification.LakehouseAndAnalytics.WALPostRepairExactMatch,
		"pq_composite_jwt_dpop_ok":          book.V170Unification.ZeroTrustPQAndPrivacy.CompositeJWTAndDPoPOK,
		"oram_oblivious_reads_ok":           book.V170Unification.ZeroTrustPQAndPrivacy.ORAMObliviousReadsOK,
		"rdp_approx_epsilon":                book.V170Unification.ZeroTrustPQAndPrivacy.RDPApproxEpsilon,
		"v170_all_invariants_verified":      book.V170Unification.AllInvariantsVerified,
		"v170_audit_digest_sha256":          book.V170Unification.AuditDigestSHA256,
		"sacva_total_capital_minor":         book.V180Unification.BaselNettingAndCamt053.SACVA.TotalSACVACapitalMinor,
		"sacva_hedge_saved_minor":           book.V180Unification.BaselNettingAndCamt053.SACVAHedgeSavedMinor,
		"sma_oprisk_orc_minor":              book.V180Unification.BaselNettingAndCamt053.SMAOpRisk.ORCMinor,
		"mcf_netting_compression_bps":       book.V180Unification.BaselNettingAndCamt053.MultilateralNettingPlan.CompressionBps,
		"mcf_funding_saved_minor":           book.V180Unification.BaselNettingAndCamt053.MultilateralNettingPlan.FundingCostSavedMinor,
		"camt053_v10_three_way_reconciled":  book.V180Unification.BaselNettingAndCamt053.Camt053V10.ThreeWayReconciled,
		"sqlite_merge_affected_rows":        book.V180Unification.LakehouseGraphAndSuccinct.MergeAffectedRows,
		"sqlite_morsel_parity_verified":     book.V180Unification.LakehouseGraphAndSuccinct.MorselParityVerified,
		"pgq_min_fee_bps":                   book.V180Unification.LakehouseGraphAndSuccinct.PGQMinFeePath.TotalFeeBps,
		"vault_transit_dual_pq_ok":          book.V180Unification.ZeroTrustAndSupplyChain.TransitDualPQVerifiedOK,
		"cedar_symbolic_equiv_ok":           book.V180Unification.ZeroTrustAndSupplyChain.CedarRefactorEquivalent,
		"tlog_inclusion_consistency_ok":     book.V180Unification.ZeroTrustAndSupplyChain.TLogInclusionVerified && book.V180Unification.ZeroTrustAndSupplyChain.TLogConsistencyVerified,
		"auth_prf_rar_caep_merkle_ok":       book.V180Unification.ZeroTrustAndSupplyChain.PRFWrapRotateUnwrapExactOK && book.V180Unification.ZeroTrustAndSupplyChain.RARTransactionVerifiedOK && book.V180Unification.ZeroTrustAndSupplyChain.CAEPRevocationEnforcedOK && book.V180Unification.ZeroTrustAndSupplyChain.SelectiveMerkleVerifiedOK,
		"raptor_50pct_erasure_recovered_ok": book.V180Unification.MechanicalSympathyAndRaptor.RaptorExactBlockRecovered,
		"v180_all_invariants_verified":      book.V180Unification.AllInvariantsVerified,
		"v180_audit_digest_sha256":          book.V180Unification.AuditDigestSHA256,
		"sqlite_aqe_broadcast_ok":           book.V1120Unification.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.ConvertedToBroadcast && book.V1120Unification.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.SQLParityVerified,
		"sqlite_aqe_skew_split_ok":          book.V1120Unification.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SkewDetected && book.V1120Unification.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SQLParityVerified,
		"sqlite_ivm_parity_ok":              book.V1120Unification.SQLiteAQEIVMAndPivot.IVMSQLParityVerified,
		"sqlite_pivot_unpivot_ok":           book.V1120Unification.SQLiteAQEIVMAndPivot.PivotUnpivotRoundTripExact,
		"fst_fuzzy_bic_ok":                  book.V1120Unification.LexiconESAAndSelfIndexCSA.FSTExactLookupOK && len(book.V1120Unification.LexiconESAAndSelfIndexCSA.FSTFuzzyLevenshteinHits) >= 1 && len(book.V1120Unification.LexiconESAAndSelfIndexCSA.FSTFuzzyDamerauHits) >= 1,
		"sais_esa_lce_motifs_ok":            book.V1120Unification.LexiconESAAndSelfIndexCSA.ESALCEExactVerified && book.V1120Unification.LexiconESAAndSelfIndexCSA.ESASupermaximalMotifCount > 0,
		"csa_self_index_extract_ok":         book.V1120Unification.LexiconESAAndSelfIndexCSA.CSAExtractExactVerified,
		"benders_magnanti_wong_verified":    book.V1120Unification.BendersBaselIRBDvP.CollateralPlan.BendersResult.MagnantiWongEnabled && book.V1120Unification.BendersBaselIRBDvP.CollateralPlan.BendersResult.ExtensiveFormVerified,
		"irb_total_credit_rwa_minor":        book.V1120Unification.BendersBaselIRBDvP.IRBCreditShortfallReport.TotalCreditRWAMinor,
		"lev30_ratio_bps":                   book.V1120Unification.BendersBaselIRBDvP.LeverageAndLargeExposures.LeverageRatioBps,
		"lex_all_compliant":                 book.V1120Unification.BendersBaselIRBDvP.LeverageAndLargeExposures.AllLargeExposuresCompliant,
		"sese023_dvp_and_pacs010_ok":        book.V1120Unification.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.CashTrialBalanceOK && book.V1120Unification.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.ShortfallDvPRolledBackZeroLeak && book.V1120Unification.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified,
		"auth_voprf_dbsc_pqhttpsig_ok":      book.V1120Unification.ZeroTrustGovernanceAnd2PC.PrivacyPassRedeemOK && book.V1120Unification.ZeroTrustGovernanceAnd2PC.PrivacyPassDoubleSpendBlocked && book.V1120Unification.ZeroTrustGovernanceAnd2PC.DBSCRefreshedCookieVerifiedOK && book.V1120Unification.ZeroTrustGovernanceAnd2PC.PQHTTPSigVerifiedOK,
		"acme_alpn_ip_ari_ok":               book.V1120Unification.ZeroTrustGovernanceAnd2PC.ACMETLSALPN01VerifiedOK && book.V1120Unification.ZeroTrustGovernanceAnd2PC.ACMERFC8738IPCertValidOK && book.V1120Unification.ZeroTrustGovernanceAnd2PC.ACMEARICertIDParsedOK,
		"waf_sqli_xss_blocked_ok":           book.V1120Unification.ZeroTrustGovernanceAnd2PC.WAFBlockedSQLiStatus == http.StatusForbidden && book.V1120Unification.ZeroTrustGovernanceAnd2PC.WAFBlockedXSSStatus == http.StatusForbidden && book.V1120Unification.ZeroTrustGovernanceAnd2PC.WAFAllowedCleanTreasuryStatus == http.StatusOK,
		"slsa_v11_pq_hermetic_l3_ok":        book.V1120Unification.ZeroTrustGovernanceAnd2PC.SLSAHermeticChainAllowed && book.V1120Unification.ZeroTrustGovernanceAnd2PC.SLSAAchievedLevel == 3,
		"oscal_4fw_bundle_verified_ok":      book.V1120Unification.ZeroTrustGovernanceAnd2PC.OSCALFullyCompliant && book.V1120Unification.ZeroTrustGovernanceAnd2PC.OSCALBundleVerifiedOK,
		"maglev_2pc_pboo_sla_ok":            book.V1120Unification.ZeroTrustGovernanceAnd2PC.ShardSplitCutover.ParityVerified && book.V1120Unification.ZeroTrustGovernanceAnd2PC.TwoPCCommittedMultiShard.ForcedWALWrites == 1 && book.V1120Unification.ZeroTrustGovernanceAnd2PC.NetCalcStrictlyTighter && book.V1120Unification.ZeroTrustGovernanceAnd2PC.NetCalcWithinWireSLABound,
		"v1120_all_invariants_verified":     book.V1120Unification.AllInvariantsVerified,
		"v1120_audit_digest_sha256":         book.V1120Unification.AuditDigestSHA256,
		"sec_irba_total_rwa_minor":          book.V1150Unification.BaselSecuritizationAndOutputFloor.SecIRBAPortfolio.TotalRWAMinor,
		"sec_sa_total_rwa_minor":            book.V1150Unification.BaselSecuritizationAndOutputFloor.SecSAPortfolio.TotalRWAMinor,
		"senior_stc_floor_10pct_ok":         book.V1150Unification.BaselSecuritizationAndOutputFloor.SeniorSTCFloor10PctVerified,
		"output_floor_725_floored_rwa":      book.V1150Unification.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.FlooredRWA,
		"output_floor_725_add_on_minor":     book.V1150Unification.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.OutputFloorAddOn,
		"mda_headroom_minor":                book.V1150Unification.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.MDATriggerHeadroomMinor,
		"simplex_optimal_cost":              book.V1150Unification.SimplexTripartyCustodyAndCompression.SimplexResult.OptimalCost,
		"simplex_zero_duality_gap_ok":       book.V1150Unification.SimplexTripartyCustodyAndCompression.SimplexDualityGap == 0 && book.V1150Unification.SimplexTripartyCustodyAndCompression.SimplexComplementarySlacknessOK,
		"colr016_and_semt002_reconciled_ok": book.V1150Unification.SimplexTripartyCustodyAndCompression.Colr016RoundTripVerifiedOK && book.V1150Unification.SimplexTripartyCustodyAndCompression.CustodyReconciliation.IsFullyReconciled,
		"rans_and_repair_slp_isin_ok":       book.V1150Unification.SimplexTripartyCustodyAndCompression.InterleavedRANSRoundTripExactOK && book.V1150Unification.SimplexTripartyCustodyAndCompression.RePairRandomAccessISINExactOK,
		"double_array_ac_sanctions_clean":   book.V1150Unification.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsBlotterHit == 0 && book.V1150Unification.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsProbeBlock,
		"sqlite_qualify_and_lateral_ok":     book.V1150Unification.SQLiteQualifyLateralAndZoneMap.QualifyReferenceParityOK && book.V1150Unification.SQLiteQualifyLateralAndZoneMap.LateralScheduleParityOK,
		"sqlite_zonemap_skip_pct":           book.V1150Unification.SQLiteQualifyLateralAndZoneMap.ZoneMapColdSkipRatioPct,
		"cwt_pop_jarm_passkey_hw_ok":        book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.CWTPoPVerifiedOK && book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.JARMVerifiedOK && book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.SyncedPasskeyRejectedForHighValueOK && book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.HardwarePasskeyAcceptedOK,
		"mls_4dealer_epoch4_cqrs_ok":        book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSEpochAfterUpdatePath == 5 && book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSAllDealersDecryptedExact && book.V1150Unification.ZeroTrustCWTPoPJARMPasskeyAndMLS.CQRSIdempotentDedupOK,
		"v1150_all_invariants_verified":     book.V1150Unification.AllInvariantsVerified,
		"v1150_audit_digest_sha256":         book.V1150Unification.AuditDigestSHA256,
	}
}

// Pillar1AndIntradayPayload returns the canonical Increment 11 (v1.6.0) Unified Basel III Pillar-1 Capital
// (FRTB SBM + DRC + RRAO), ISO 20022 camt.054.001.08 intraday notifications & BCBS 248 intraday liquidity ladder,
// SQLite v0.13.0 vectorized/window-EXCLUDE/row-value-seek telemetry, DKG v0.2.0 FROST (3, 5) custody attestation,
// and MPC v0.2.0 SPDZ + ECDH-PSI bilateral clearing payload.
func Pillar1AndIntradayPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":                           DeskID,
		"pillar1_capital":                   book.Pillar1Capital,
		"total_pillar1_capital_minor":       book.TotalPillar1CapitalMinor,
		"sbm_capital_charge_minor":          book.Pillar1Capital.SBMCapitalMinor,
		"drc_capital_charge_minor":          book.DRCCapitalChargeMinor,
		"rrao_capital_charge_minor":         book.RRAOCapitalChargeMinor,
		"pillar1_audit_hash_hex":            book.Pillar1Capital.AuditHashHex,
		"camt054_credit_xml":                book.Camt054CreditXML,
		"camt054_debit_xml":                 book.Camt054DebitXML,
		"intraday_liquidity_ladder":         book.IntradayLiquidityLadder,
		"closing_available_minor":           book.ClosingAvailableMinor,
		"peak_intraday_usage_minor":         book.PeakIntradayUsageMinor,
		"max_net_negative_cumulative_minor": book.MaxNetNegativeCumulativeMinor,
		"vectorized_group_by_row_count":     book.VectorizedGroupByRowCount,
		"vectorized_hash_join_row_count":    book.VectorizedHashJoinRowCount,
		"vectorized_sql_parity_ok":          book.VectorizedSQLParityOK,
		"window_exclude_peer_sum_bps":       book.WindowExcludePeerSumBps,
		"row_value_seek_explain_step":       book.RowValueSeekExplainStep,
		"row_value_seek_deal_count":         book.RowValueSeekDealCount,
		"frost_threshold":                   book.FROSTThreshold,
		"frost_participants":                book.FROSTParticipants,
		"frost_settlement_digest_hex":       book.FROSTSettlementDigestHex,
		"frost_custodian_quorum_ok":         book.FROSTCustodianQuorumOK,
		"frost_share_refresh_ok":            book.FROSTShareRefreshOK,
		"spdz_mac_verified_ok":              book.SPDZMACVerifiedOK,
		"spdz_net_exposures_minor":          book.SPDZNetExposuresMinor,
		"spdz_gross_exposure_minor":         book.SPDZGrossExposureMinor,
		"spdz_hhi_bps":                      book.SPDZHHIBps,
		"psi_matched_uetr_count":            book.PSIMatchedUETRCount,
		"psi_matched_uetrs":                 book.PSIMatchedUETRs,
	}
}

// FRTBAndReturnsPayload returns the canonical Basel III MAR21 FRTB-SBM capital evaluation,
// ISO 20022 pacs.004.001.09 payment return, SQLite v0.12.0 STRICT/Expression-Index/Percentile telemetry,
// and deterministic ZKP confidential solvency verification payload.
func FRTBAndReturnsPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":                        DeskID,
		"frtb_evaluation":                book.FRTBEvaluation,
		"returnable_correspondent_wire":  book.ReturnableCorrespondentWire,
		"payment_return_pacs004":         book.PaymentReturnPacs004,
		"pacs004_xml":                    book.Pacs004XML,
		"strict_expr_index_step":         book.StrictExprIndexStep,
		"spread_p95_bps":                 book.SpreadP95Bps,
		"spread_median_bps":              book.SpreadMedianBps,
		"spread_mode_corridor":           book.SpreadModeCorridor,
		"solvency_proof_verified":        book.SolvencyProofVerified,
		"solvency_customer_inclusion_ok": book.SolvencyCustomerInclusionOK,
		"solvency_min_buffer_minor":      book.SolvencyMinBufferMinor,
		"solvency_range_bits":            book.SolvencyRangeBits,
		"solvency_asset_count":           book.SolvencyAssetCount,
		"solvency_liability_count":       book.SolvencyLiabilityCount,
	}
}

// CapitalAndSweepPayload returns the canonical Basel III CRE52 SA-CCR + MAR50 BA-CVA capital report and automated USD Nostro sweep + camt.052 payload.
func CapitalAndSweepPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":            DeskID,
		"capital_evaluation": book.CapitalEvaluation,
		"liquidity_sweep":    book.LiquiditySweep,
		"camt052_xml":        book.Camt052XML,
	}
}

// UMRSIMMPayload returns the canonical BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM) & Custodian Position payload.
func UMRSIMMPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":                 DeskID,
		"simm":                    book.UMRInitialMargin,
		"custodian_position":      book.UMRCustodianPosition,
		"umr_segregated_from_vm":  book.UMRInitialMargin.UMRSegregatedFromVM,
		"vm_offset_applied_minor": book.UMRInitialMargin.VMOffsetAppliedMinor,
		"rehypothecation_allowed": book.UMRInitialMargin.RehypothecationAllowed,
	}
}

// RecallsPayload returns the canonical Correspondent pacs.009 wire & ISO 20022 camt.056 / camt.029 payment recall payload.
func RecallsPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":            DeskID,
		"correspondent_wire": book.CorrespondentWire,
		"recall":             book.PaymentRecall,
		"camt056_xml":        book.Camt056XML,
		"camt029_xml":        book.Camt029XML,
	}
}

// NettingPayload returns the canonical 4-bank / 4-currency multilateral FX netting & Nostro batch settlement payload.
func NettingPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":       DeskID,
		"report":        book.MultilateralNetting,
		"settlement":    book.NettingSettlement,
		"zero_sum_ok":   book.MultilateralNetting.ZeroSumConserved,
		"trial_balance": book.NettingSettlement.AllTrialBalancesOK,
	}
}

// CSAMarginPayload returns the canonical ISDA/CSA Paragraph 3 Variation Margin, collateral haircuts, and ISO 20022 colr.003/colr.004 payload.
func CSAMarginPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":          DeskID,
		"variation_margin": book.CSAVariationMargin,
		"collateral_post":  book.CSACollateralPost,
		"colr003_xml":      book.Colr003XML,
		"colr004_xml":      book.Colr004XML,
	}
}

// ReconcilePayload returns the canonical ISO 20022 camt.053 Nostro reconciliation + camt.054 intraday advice payload.
func ReconcilePayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":              DeskID,
		"eur_nostro_reconcile": book.EURNostroReconcile,
		"eur_camt053_xml":      book.EURCamt053XML,
		"usd_camt054_ingest":   book.USDCamt054Ingest,
		"usd_camt054_xml":      book.USDCamt054XML,
	}
}

// LiquidityStressPayload returns the canonical Basel III BCBS 248 intraday liquidity stress report.
func LiquidityStressPayload(book *TreasuryBook) map[string]any {
	return map[string]any{
		"desk_id":       DeskID,
		"eur_stress":    book.EURIntradayStress,
		"zero_herstatt": book.EURIntradayStress.HerstattExposureMinor == 0,
		"pvp_saved_eur": book.EURIntradayStress.PvPProtectedOutflowsSavedMinor,
	}
}

// TreasuryServer runs a standalone single-port unified server (HTTP + WS + "FXTK" TCP + UDP)
// protected by unified.AdaptiveConcurrencyLimiter (AlgorithmVegas) with zero mvc import.
type TreasuryServer struct {
	Book    *TreasuryBook
	Views   *view.Engine
	Limiter *unified.AdaptiveConcurrencyLimiter
	Server  *unified.Server
}

// NewTreasuryServer constructs an unstarted standalone TreasuryServer bound to listenAddr.
func NewTreasuryServer(ctx context.Context, listenAddr, dataDir, viewsDir string) (*TreasuryServer, error) {
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "127.0.0.1:0"
	}
	book, err := BuildDeterministicTreasuryBook(ctx, filepath.Join(dataDir, "standalone_fx_blotter.sqlite"))
	if err != nil {
		return nil, err
	}

	viewEng := view.NewEngine(view.NewAssetManager("/assets"), nil)
	if strings.TrimSpace(viewsDir) != "" {
		if absDir, absErr := filepath.Abs(viewsDir); absErr == nil {
			if st, stErr := os.Stat(absDir); stErr == nil && st.IsDir() {
				viewEng.SetRoot(absDir)
			}
		}
	}
	limiter := unified.NewAdaptiveConcurrencyLimiter(unified.AdaptiveConcurrencyConfig{
		Algorithm:    unified.AlgorithmVegas,
		InitialLimit: 16,
		MinLimit:     4,
		MaxLimit:     128,
		Smoothing:    0.25,
	})

	srvCfg := unified.DefaultServerConfig()
	srvCfg.Addr = listenAddr
	srvCfg.ShutdownTimeout = 5 * time.Second
	srv, err := unified.NewServer(srvCfg)
	if err != nil {
		return nil, fmt.Errorf("unified.NewServer: %w", err)
	}

	rt := router.New()
	rt.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":             true,
			"mode":           "standalone",
			"desk_id":        DeskID,
			"port":           srv.Port(),
			"adaptive_limit": limiter.Snapshot().CurrentLimit,
		})
	})
	rt.Get("/treasury/summary", func(w http.ResponseWriter, r *http.Request) {
		limiter.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(SummaryPayload(book))
		})).ServeHTTP(w, r)
	})
	rt.Get("/treasury/reconcile", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ReconcilePayload(book))
	})
	rt.Get("/treasury/liquidity-stress", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(LiquidityStressPayload(book))
	})
	rt.Get("/treasury/netting", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(NettingPayload(book))
	})
	rt.Get("/treasury/csa-margin", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(CSAMarginPayload(book))
	})
	rt.Get("/treasury/umr-simm", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(UMRSIMMPayload(book))
	})
	rt.Get("/treasury/recalls", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(RecallsPayload(book))
	})
	rt.Get("/treasury/capital-and-sweep", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(CapitalAndSweepPayload(book))
	})
	rt.Get("/treasury/frtb-and-returns", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(FRTBAndReturnsPayload(book))
	})
	rt.Get("/treasury/pillar1-and-intraday", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Pillar1AndIntradayPayload(book))
	})
	rt.Post("/api/treasury/v170-unification", HandleV170UnificationHTTP(book, "standalone"))
	rt.Get("/api/treasury/v170-unification", HandleV170UnificationHTTP(book, "standalone"))
	rt.Get("/treasury/v170-unification", HandleV170UnificationHTTP(book, "standalone"))
	rt.Post("/api/treasury/v180-unification", HandleV180UnificationHTTP(book, "standalone"))
	rt.Get("/api/treasury/v180-unification", HandleV180UnificationHTTP(book, "standalone"))
	rt.Get("/treasury/v180-unification", HandleV180UnificationHTTP(book, "standalone"))
	rt.Post("/api/treasury/v1120-unification", HandleV1120UnificationHTTP(book, "standalone"))
	rt.Get("/api/treasury/v1120-unification", HandleV1120UnificationHTTP(book, "standalone"))
	rt.Get("/treasury/v1120-unification", HandleV1120UnificationHTTP(book, "standalone"))
	rt.Post("/api/treasury/securitization-floor-cwt-mls", HandleWave10SecuritizationFloorCWTMLSHTTP(book, "standalone"))
	rt.Get("/api/treasury/securitization-floor-cwt-mls", HandleWave10SecuritizationFloorCWTMLSHTTP(book, "standalone"))
	rt.Get("/treasury/securitization-floor-cwt-mls", HandleWave10SecuritizationFloorCWTMLSHTTP(book, "standalone"))
	rt.Post("/api/treasury/v1150-unification", HandleV1150UnificationHTTP(book, "standalone"))
	rt.Get("/api/treasury/v1150-unification", HandleV1150UnificationHTTP(book, "standalone"))
	rt.Get("/treasury/v1150-unification", HandleV1150UnificationHTTP(book, "standalone"))
	rt.Get("/ws/treasury", srv.WSServer().ServeHTTP)
	rt.Get("/treasury/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		hits, autoPlan, sErr := SearchDealCommentary(r.Context(), book.SQLitePath, q)
		if sErr != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": sErr.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"query":                   q,
			"hits":                    hits,
			"auto_index_explain_step": autoPlan,
		})
	})
	rt.Get("/treasury/blotter", func(w http.ResponseWriter, r *http.Request) {
		dealer := "Elena Vance"
		if r.URL.Query().Get("anonymous") == "1" {
			dealer = ""
		}
		htmlOut, _, rErr := RenderBlotter(viewEng, "treasury.blotter", book, dealer)
		if rErr != nil {
			http.Error(w, rErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, htmlOut)
	})

	if err := srv.SetHTTPHandler(rt); err != nil {
		return nil, fmt.Errorf("SetHTTPHandler: %w", err)
	}

	srv.WS().On("treasury.summary", func(c *unified.WSContext) error {
		return c.Reply(200, SummaryPayload(book))
	})
	srv.WS().On("treasury.netting", func(c *unified.WSContext) error {
		return c.Reply(200, NettingPayload(book))
	})
	srv.WS().On("treasury.umr_simm", func(c *unified.WSContext) error {
		return c.Reply(200, UMRSIMMPayload(book))
	})
	srv.WS().On("treasury.recalls", func(c *unified.WSContext) error {
		return c.Reply(200, RecallsPayload(book))
	})
	srv.WS().On("treasury.capital_sweep", func(c *unified.WSContext) error {
		return c.Reply(200, CapitalAndSweepPayload(book))
	})
	srv.WS().On("treasury.frtb_returns", func(c *unified.WSContext) error {
		return c.Reply(200, FRTBAndReturnsPayload(book))
	})
	srv.WS().On("treasury.pillar1_intraday", func(c *unified.WSContext) error {
		return c.Reply(200, Pillar1AndIntradayPayload(book))
	})
	srv.WS().On("treasury.v170_unification", func(c *unified.WSContext) error {
		return c.Reply(200, V170UnificationPayload(book, "standalone"))
	})
	srv.WS().On("treasury.v180_unification", func(c *unified.WSContext) error {
		rep, wErr := ResolveV180WSRequest(c.Context(), book, "standalone", c.Envelope().Payload)
		if wErr != nil {
			return c.Reply(400, map[string]any{"error": wErr.Error()})
		}
		return c.Reply(200, rep)
	})
	srv.WS().On("treasury.v1120_unification", func(c *unified.WSContext) error {
		rep, wErr := ResolveV1120WSRequest(c.Context(), book, "standalone", c.Envelope().Payload)
		if wErr != nil {
			return c.Reply(400, map[string]any{"error": wErr.Error()})
		}
		return c.Reply(200, rep)
	})
	srv.WS().On("treasury.securitization_floor_cwt_mls", func(c *unified.WSContext) error {
		rep, wErr := ResolveWave10WSRequest(c.Context(), book, "standalone", c.Envelope().Payload)
		if wErr != nil {
			return c.Reply(400, map[string]any{"error": wErr.Error()})
		}
		return c.Reply(200, rep)
	})
	srv.WS().On("treasury.v1150_unification", func(c *unified.WSContext) error {
		rep, wErr := ResolveV1150WSRequest(c.Context(), book, "standalone", c.Envelope().Payload)
		if wErr != nil {
			return c.Reply(400, map[string]any{"error": wErr.Error()})
		}
		return c.Reply(200, rep)
	})

	if err := srv.RegisterTCPService(BuildFXTKTCPService(book)); err != nil {
		return nil, fmt.Errorf("RegisterTCPService: %w", err)
	}

	if err := srv.RegisterUDPService(unified.UDPService{
		Name:                   "fxudp-wire",
		Prefix:                 []byte("FXUDP:"),
		MaxAmplificationFactor: 16,
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			cmd := strings.TrimSpace(string(packet[len("FXUDP:"):]))
			reply := fmt.Sprintf("FXUDP:OK cmd=%s port=%d balanced=%t herstatt=0", cmd, srv.Port(), book.Snapshot.AllTrialBalancesOK)
			_, wErr := pc.WriteTo([]byte(reply), remoteAddr)
			return wErr
		},
	}); err != nil {
		return nil, fmt.Errorf("RegisterUDPService: %w", err)
	}

	return &TreasuryServer{
		Book:    book,
		Views:   viewEng,
		Limiter: limiter,
		Server:  srv,
	}, nil
}

// Start binds and starts the single-port HTTP + WS + "FXTK " TCP + "FXUDP:" UDP server.
func (s *TreasuryServer) Start(ctx context.Context) error {
	return s.Server.Start(ctx)
}

// Addr returns the bound host:port address shared by TCP and UDP.
func (s *TreasuryServer) Addr() string {
	return s.Server.Addr()
}

// Port returns the bound numeric port shared by TCP and UDP.
func (s *TreasuryServer) Port() int {
	return s.Server.Port()
}

// Service returns a standalone TreasuryService bound to the server's deterministic TreasuryBook.
func (s *TreasuryServer) Service() *TreasuryService {
	return NewTreasuryService(s.Book, "standalone")
}

// Shutdown cleanly drains and stops all listeners.
func (s *TreasuryServer) Shutdown(ctx context.Context) error {
	return s.Server.Shutdown(ctx)
}

// BuildFXTKTCPService constructs the canonical "FXTK " wire-protocol TCP service shared identically
// by standalone TreasuryServer and mvc.App.UnifiedServer (QUOTES, NETTING, UMR, CAPITAL, FRTB, PIL1, V170, V180, V1120).
func BuildFXTKTCPService(book *TreasuryBook) unified.TCPService {
	return unified.TCPService{
		Name:        "fxtk-wire",
		Prefix:      []byte("FXTK "),
		IdleTimeout: 5 * time.Second,
		ConnHandler: func(connCtx context.Context, conn net.Conn) error {
			defer conn.Close()
			scanner := bufio.NewScanner(conn)
			for scanner.Scan() {
				if err := connCtx.Err(); err != nil {
					return err
				}
				line := strings.TrimSpace(scanner.Text())
				var resp map[string]any
				switch line {
				case "FXTK QUOTES":
					resp = map[string]any{
						"desk_id":           DeskID,
						"wire_magic":        CustomTCPMagic4,
						"settled_pvp_count": book.Snapshot.SettledPvPCount,
						"eurusd_rate":       book.EURUSDPvP.RateScaled,
						"usdjpy_rate":       book.USDJPYPvP.RateScaled,
						"zero_herstatt":     book.ZeroHerstattVerified,
					}
				case "FXTK NETTING":
					resp = map[string]any{
						"desk_id":                 DeskID,
						"wire_magic":              CustomTCPMagic4,
						"netting_run_id":          book.MultilateralNetting.NettingRunID,
						"gross_instructions":      book.MultilateralNetting.GrossInstructionCount,
						"net_instructions":        book.MultilateralNetting.NetInstructionCount,
						"compression_bps":         book.MultilateralNetting.CompressionEfficiencyBps,
						"zero_sum_conserved":      book.MultilateralNetting.ZeroSumConserved,
						"csa_required_margin_usd": book.CSAVariationMargin.RequiredTransferMinor,
					}
				case "FXTK UMR":
					resp = map[string]any{
						"desk_id":                 DeskID,
						"wire_magic":              CustomTCPMagic4,
						"umr_posted_im_usd":       book.UMRCustodianPosition.PostedIMMinor,
						"vm_offset_applied_minor": book.UMRInitialMargin.VMOffsetAppliedMinor,
						"rehypothecation_allowed": book.UMRInitialMargin.RehypothecationAllowed,
						"recall_status":           book.PaymentRecall.Status,
					}
				case "FXTK CAPITAL":
					resp = map[string]any{
						"desk_id":                   DeskID,
						"wire_magic":                CustomTCPMagic4,
						"total_ead_usd":             book.CapitalEvaluation.TotalEADMinor,
						"total_ccr_and_cva_cap_usd": book.CapitalEvaluation.TotalCCRandCVACapitalMinor,
						"sweep_action":              book.LiquiditySweep.Action,
						"sweep_amount_usd":          book.LiquiditySweep.SweepAmountMinor,
						"sweep_trial_balance_ok":    book.LiquiditySweep.TrialBalanceOK,
					}
				case "FXTK FRTB":
					resp = map[string]any{
						"desk_id":                        DeskID,
						"wire_magic":                     CustomTCPMagic4,
						"frtb_total_capital_usd":         book.FRTBEvaluation.Capital.TotalCapitalMinor,
						"frtb_total_rwa_usd":             book.FRTBEvaluation.Capital.TotalRWAMinor,
						"frtb_binding_scenario":          book.FRTBEvaluation.Capital.BindingScenario,
						"frtb_precision_digits":          book.FRTBEvaluation.Capital.PrecisionDigits,
						"frtb_audit_hash_hex":            book.FRTBEvaluation.Capital.AuditHashHex,
						"pacs004_return_id":              book.PaymentReturnPacs004.ReturnID,
						"pacs004_returned_gbp_minor":     book.PaymentReturnPacs004.ReturnedInterbankAmtMinor,
						"pacs004_trial_balance_ok":       book.PaymentReturnPacs004.TrialBalanceOK,
						"solvency_proof_verified":        book.SolvencyProofVerified,
						"solvency_customer_inclusion_ok": book.SolvencyCustomerInclusionOK,
					}
				case "FXTK PIL1":
					resp = map[string]any{
						"desk_id":                           DeskID,
						"wire_magic":                        CustomTCPMagic4,
						"total_pillar1_capital_minor":       book.TotalPillar1CapitalMinor,
						"sbm_capital_charge_minor":          book.Pillar1Capital.SBMCapitalMinor,
						"drc_capital_charge_minor":          book.DRCCapitalChargeMinor,
						"rrao_capital_charge_minor":         book.RRAOCapitalChargeMinor,
						"pillar1_audit_hash_hex":            book.Pillar1Capital.AuditHashHex,
						"closing_available_minor":           book.ClosingAvailableMinor,
						"peak_intraday_usage_minor":         book.PeakIntradayUsageMinor,
						"max_net_negative_cumulative_minor": book.MaxNetNegativeCumulativeMinor,
						"row_value_seek_deal_count":         book.RowValueSeekDealCount,
						"window_exclude_peer_sum_bps":       book.WindowExcludePeerSumBps,
						"frost_custodian_quorum_ok":         book.FROSTCustodianQuorumOK,
						"frost_share_refresh_ok":            book.FROSTShareRefreshOK,
						"spdz_mac_verified_ok":              book.SPDZMACVerifiedOK,
						"psi_matched_uetr_count":            book.PSIMatchedUETRCount,
					}
				case "FXTK V170":
					resp = V170TCPPayload(book)
				case "FXTK V180":
					resp = V180TCPPayload(book)
				case "FXTK V1120":
					resp = V1120TCPPayload(book)
				case "FXTK V1150", "FXTK WAVE10":
					resp = V1150TCPPayload(book)
				default:
					resp = map[string]any{"error": "unknown_command", "line": line}
				}
				raw, _ := json.Marshal(resp)
				raw = append(raw, '\n')
				if _, wErr := conn.Write(raw); wErr != nil {
					return wErr
				}
			}
			return scanner.Err()
		},
	}
}
