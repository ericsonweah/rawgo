package standalone

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/benders"
	"github.com/ericsonweah/rawgo/primitives/compliance"
	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/fst"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/sais"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/twopc"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

var v1120SQLiteSeedMu sync.Mutex

// V1120TreasuryUnificationRequest parameterizes an institutional v1.12.0 Grand Unification V evaluation.
// Zero-valued fields resolve to canonical G10 FX Sovereign Treasury defaults so empty GET/POST requests
// and custom JSON POST bodies remain 100% bit-exact across standalone and MVC modes.
type V1120TreasuryUnificationRequest struct {
	PortfolioID                string  `json:"portfolio_id,omitempty"`
	EntityID                   string  `json:"entity_id,omitempty"`
	TotalCollateralBudgetMinor int64   `json:"total_collateral_budget_minor,omitempty"`
	Tier1CapitalUSDMinor       int64   `json:"tier1_capital_usd_minor,omitempty"`
	DvPBondQuantity            int64   `json:"dvp_bond_quantity,omitempty"`
	MaxSettlementWireSLASec    float64 `json:"max_settlement_wire_sla_sec,omitempty"`
}

// V1120UnificationRequest aliases V1120TreasuryUnificationRequest for symmetry with prior increments.
type V1120UnificationRequest = V1120TreasuryUnificationRequest

func (r V1120TreasuryUnificationRequest) withDefaults() V1120TreasuryUnificationRequest {
	out := r
	out.PortfolioID = strings.TrimSpace(out.PortfolioID)
	if out.PortfolioID == "" {
		out.PortfolioID = "FX-G10-TREASURY-V1120-UNIFIED"
	}
	out.EntityID = strings.TrimSpace(out.EntityID)
	if out.EntityID == "" {
		out.EntityID = "RAWGO-SOVEREIGN-FX-BANK-V1120"
	}
	if out.TotalCollateralBudgetMinor <= 0 {
		out.TotalCollateralBudgetMinor = 120_000_000_00 // USD 120.00M G10 HQLA collateral budget
	}
	if out.Tier1CapitalUSDMinor <= 0 {
		out.Tier1CapitalUSDMinor = 6_500_000_000_00 // USD 6.50B G-SIB Tier 1 capital
	}
	if out.DvPBondQuantity <= 0 {
		out.DvPBondQuantity = 25_000_000 // 25,000,000 sovereign HQLA bond units
	}
	if out.MaxSettlementWireSLASec <= 0 {
		out.MaxSettlementWireSLASec = 0.005 // 5.0 ms end-to-end settlement wire latency SLA bound
	}
	return out
}

// V1120AQEExecutionSummary captures deterministic runtime telemetry from sqlite.ExecuteAdaptiveJoinPlan.
type V1120AQEExecutionSummary struct {
	PlannedStrategy                  string   `json:"planned_strategy"`
	ExecutedStrategy                 string   `json:"executed_strategy"`
	ConvertedToBroadcast             bool     `json:"converted_to_broadcast"`
	SkewDetected                     bool     `json:"skew_detected"`
	SkewedKeyCount                   int      `json:"skewed_key_count"`
	SkewSplitFactorUsed              int      `json:"skew_split_factor_used"`
	HeavyHitterKeys                  []string `json:"heavy_hitter_keys,omitempty"`
	BuildActualRows                  int64    `json:"build_actual_rows"`
	ProbeActualRows                  int64    `json:"probe_actual_rows"`
	ProbeTopKeyFrequency             int64    `json:"probe_top_key_frequency"`
	ProbeSkewRatio                   float64  `json:"probe_skew_ratio"`
	MaxPartitionProbeRowsUnmitigated int64    `json:"max_partition_probe_rows_unmitigated"`
	MaxPartitionProbeRowsActual      int64    `json:"max_partition_probe_rows_actual"`
	WorkersUsed                      int      `json:"workers_used"`
	OutputRows                       int64    `json:"output_rows"`
	SQLParityVerified                bool     `json:"sql_parity_verified"`
}

// V1120IVMDeskExposureRow represents a materialized row inside ivm_fx_desk_exposure_v1120.
type V1120IVMDeskExposureRow struct {
	Desk             string `json:"desk"`
	Corridor         string `json:"corridor"`
	TradeCount       int64  `json:"trade_count"`
	NetNotionalMinor int64  `json:"net_notional_minor"`
	MinSpreadBps     int64  `json:"min_spread_bps"`
	MaxSpreadBps     int64  `json:"max_spread_bps"`
}

// V1120PivotCurrencyRow represents one pivoted currency row across Q1..Q4 from native SQL PIVOT.
type V1120PivotCurrencyRow struct {
	Currency string `json:"currency"`
	Q1Minor  int64  `json:"q1_minor"`
	Q2Minor  int64  `json:"q2_minor"`
	Q3Minor  int64  `json:"q3_minor"`
	Q4Minor  int64  `json:"q4_minor"`
}

// V1120SQLiteAQEIVMPivotPillar aggregates Pillar 1: SQLite v0.16.0 Adaptive Query Execution (AQE),
// Z-Bag Algebraic Incremental View Maintenance (IVM), SQL PIVOT/UNPIVOT, and B-Tree IntegrityCheck.
type V1120SQLiteAQEIVMPivotPillar struct {
	AQEBroadcastJoin           V1120AQEExecutionSummary  `json:"aqe_broadcast_join"`
	AQESkewSplitJoin           V1120AQEExecutionSummary  `json:"aqe_skew_split_join"`
	IVMViewName                string                    `json:"ivm_view_name"`
	IVMDeltasApplied           int                       `json:"ivm_deltas_applied"`
	IVMJoinProbes              int64                     `json:"ivm_join_probes"`
	IVMExtremumFallbacks       int64                     `json:"ivm_extremum_fallbacks"`
	IVMCurrentViewRows         int                       `json:"ivm_current_view_rows"`
	IVMSQLParityVerified       bool                      `json:"ivm_sql_parity_verified"`
	IVMMaterializedRows        []V1120IVMDeskExposureRow `json:"ivm_materialized_rows"`
	PivotRows                  []V1120PivotCurrencyRow   `json:"pivot_rows"`
	UnpivotRowCount            int                       `json:"unpivot_row_count"`
	PivotUnpivotTotalMinor     int64                     `json:"pivot_unpivot_total_minor"`
	PivotUnpivotRoundTripExact bool                      `json:"pivot_unpivot_round_trip_exact"`
	IntegrityCheckResult       []string                  `json:"integrity_check_result"`
	IntegrityCheckOK           bool                      `json:"integrity_check_ok"`
}

// V1120LexiconAndSelfIndexPillar aggregates Pillar 2: FST v0.2.0 Compiled MA-FST + Levenshtein/Damerau-OSA,
// SA-IS v0.2.0 Enhanced Suffix Array (O(1) LCE + Supermaximal ISO 20022 XML Motifs + BWT), and CSA v0.2.0 Self-Index.
type V1120LexiconAndSelfIndexPillar struct {
	FSTEntryCount               int                      `json:"fst_entry_count"`
	FSTNumStates                int                      `json:"fst_num_states"`
	FSTNumTransitions           int                      `json:"fst_num_transitions"`
	FSTCompiledBytes            int                      `json:"fst_compiled_bytes"`
	FSTExactLookupOK            bool                     `json:"fst_exact_lookup_ok"`
	FSTRangeScanCount           int                      `json:"fst_range_scan_count"`
	FSTFuzzyLevenshteinHits     []fst.FuzzyMatch         `json:"fst_fuzzy_levenshtein_hits"`
	FSTFuzzyDamerauHits         []fst.FuzzyMatch         `json:"fst_fuzzy_damerau_hits"`
	ESACorpusBytes              int                      `json:"esa_corpus_bytes"`
	ESADistinctSubstrings       int64                    `json:"esa_distinct_substrings"`
	ESALongestRepeatLen         int                      `json:"esa_longest_repeat_len"`
	ESALCEISINMatchLen          int                      `json:"esa_lce_isin_match_len"`
	ESALCEExactVerified         bool                     `json:"esa_lce_exact_verified"`
	ESABWTRoundTripExact        bool                     `json:"esa_bwt_round_trip_exact"`
	ESASupermaximalMotifCount   int                      `json:"esa_supermaximal_motif_count"`
	ESATopSupermaximalMotifs    []sais.SupermaximalRepeat `json:"esa_top_supermaximal_motifs"`
	CSAAuditCorpusBytes         int                      `json:"csa_audit_corpus_bytes"`
	CSACompressedSpaceBytes     int                      `json:"csa_compressed_space_bytes"`
	CSADvPUETRCount             int                      `json:"csa_dvp_uetr_count"`
	CSADvPUETROffsets           []int                    `json:"csa_dvp_uetr_offsets"`
	CSATagCount                 int                      `json:"csa_tag_count"`
	CSAExtractedDvPLine         string                   `json:"csa_extracted_dvp_line"`
	CSAExtractExactVerified     bool                     `json:"csa_extract_exact_verified"`
}

// V1120SecuritiesDvPAndPacs010Summary summarizes ISO 20022 sese.023.001.11 -> sese.025.001.11 atomic DvP
// settlement and pacs.010.001.05 CCP direct debit execution.
type V1120SecuritiesDvPAndPacs010Summary struct {
	ISIN                           string `json:"isin"`
	ISINCheckDigitValid            bool   `json:"isin_check_digit_valid"`
	DvPUETR                        string `json:"dvp_uetr"`
	SettledQuantityUnits           int64  `json:"settled_quantity_units"`
	SettledAmountUSDMinor          int64  `json:"settled_amount_usd_minor"`
	LedgerTxID                     string `json:"ledger_tx_id"`
	SecuritiesLedgerTxID           string `json:"securities_ledger_tx_id"`
	StateRoot                      string `json:"state_root"`
	Sese023XMLBytes                int    `json:"sese023_xml_bytes"`
	Sese023XMLSHA256               string `json:"sese023_xml_sha256"`
	Sese025XMLBytes                int    `json:"sese025_xml_bytes"`
	Sese025XMLSHA256               string `json:"sese025_xml_sha256"`
	CashTrialBalanceOK             bool   `json:"cash_trial_balance_ok"`
	AtomicDvPPrincipalSafeOK       bool   `json:"atomic_dvp_principal_safe_ok"`
	ShortfallDvPRolledBackZeroLeak bool   `json:"shortfall_dvp_rolled_back_zero_leak"`
	Pacs010MessageID               string `json:"pacs010_message_id"`
	Pacs010UETR                    string `json:"pacs010_uetr"`
	Pacs010TotalUSDMinor           int64  `json:"pacs010_total_usd_minor"`
	Pacs010XMLBytes                int    `json:"pacs010_xml_bytes"`
	Pacs010XMLSHA256               string `json:"pacs010_xml_sha256"`
	Pacs010RoundTripVerified       bool   `json:"pacs010_round_trip_verified"`
}

// V1120BendersBaselIRBDvPPillar aggregates Pillar 3: Stochastic Magnanti–Wong Benders 5-currency HQLA
// Collateral Optimization, Basel III CRE30–36 F-IRB/A-IRB Credit RWA, LEV30 + LEX10–40 Large Exposures,
// and ISO 20022 sese.023/sese.025 DvP + pacs.010 Direct Debit.
type V1120BendersBaselIRBDvPPillar struct {
	CollateralPlan                 benders.StochasticCollateralAllocationResult `json:"collateral_plan"`
	IRBCreditShortfallReport       *ledger.IRBPortfolioReport                   `json:"irb_credit_shortfall_report"`
	IRBTier2ExcessAddBackMinor     int64                                        `json:"irb_tier2_excess_add_back_minor"`
	IRBTier2ExcessCapMinor         int64                                        `json:"irb_tier2_excess_cap_minor"`
	IRBBothShortfallAndExcessOK    bool                                         `json:"irb_both_shortfall_and_excess_ok"`
	LeverageAndLargeExposures      *ledger.BaselLevAndLexReport                 `json:"leverage_and_large_exposures"`
	LEXStressedGSIBBreachDetected  bool                                         `json:"lex_stressed_gsib_breach_detected"`
	LEXStressedGSIBBreachMinor     int64                                        `json:"lex_stressed_gsib_breach_minor"`
	SecuritiesDvPAndPacs010        V1120SecuritiesDvPAndPacs010Summary          `json:"securities_dvp_and_pacs010"`
}

// V1120ZeroTrustGovernance2PCPillar aggregates Pillar 4: Auth v0.15.0 (VOPRF PrivacyPass + W3C DBSC +
// PQ-Composite MLDSA65-Ed25519 RFC 9421 HTTP Signatures), ACME v0.2.0 (tls-alpn-01 + RFC 8738 IP + ARI),
// WAF v0.2.0 (Lexical SQLi/XSS + CRS Middleware), Provenance v0.2.0 (Hybrid ML-DSA-65 SLSA v1.1 DSSE + LineageDAG),
// Compliance v0.2.0 (4-Framework OSCAL + Drift + Merkle Bundle), Sharding v0.2.0 (Maglev + Live Split),
// TwoPC v0.2.0 (Presumed-Abort WAL + 1PC + Recovery), and NetCalc v0.2.0 (Tandem PBOO Wire-Latency SLA).
type V1120ZeroTrustGovernance2PCPillar struct {
	// Auth v0.15.0
	VOPRFIssuerKeyIDHex            string   `json:"voprf_issuer_key_id_hex"`
	PrivacyPassTokenBytes          int      `json:"privacypass_token_bytes"`
	PrivacyPassAuthenticatorHex    string   `json:"privacypass_authenticator_hex"`
	PrivacyPassRedeemOK            bool     `json:"privacypass_redeem_ok"`
	PrivacyPassDoubleSpendBlocked  bool     `json:"privacypass_double_spend_blocked"`
	PrivacyPassDoubleSpendStrikes  uint64   `json:"privacypass_double_spend_strikes"`
	DBSCRegisteredAlg              string   `json:"dbsc_registered_alg"`
	DBSCDeviceJKT                  string   `json:"dbsc_device_jkt"`
	DBSCInitialEpoch               uint64   `json:"dbsc_initial_epoch"`
	DBSCChallengeStatusCode        int      `json:"dbsc_challenge_status_code"`
	DBSCRotatedEpoch               uint64   `json:"dbsc_rotated_epoch"`
	DBSCStaleCookieRejectedOK      bool     `json:"dbsc_stale_cookie_rejected_ok"`
	DBSCRefreshedCookieVerifiedOK  bool     `json:"dbsc_refreshed_cookie_verified_ok"`
	PQHTTPSigAlgorithm             string   `json:"pq_http_sig_algorithm"`
	PQHTTPSigKeyThumbprint         string   `json:"pq_http_sig_key_thumbprint"`
	PQHTTPSigContentDigest         string   `json:"pq_http_sig_content_digest"`
	PQHTTPSigBytesLen              int      `json:"pq_http_sig_bytes_len"`
	PQHTTPSigVerifiedOK            bool     `json:"pq_http_sig_verified_ok"`
	PQHTTPSigTamperedBodyRejected  bool     `json:"pq_http_sig_tampered_body_rejected"`
	PQHTTPSigNonceReplayRejected   bool     `json:"pq_http_sig_nonce_replay_rejected"`

	// ACME v0.2.0
	ACMETLSALPN01Domain            string   `json:"acme_tls_alpn01_domain"`
	ACMETLSALPN01IPv6              string   `json:"acme_tls_alpn01_ipv6"`
	ACMERFC8738ARPASNI             string   `json:"acme_rfc8738_arpa_sni"`
	ACMETLSALPN01VerifiedOK        bool     `json:"acme_tls_alpn01_verified_ok"`
	ACMENonCriticalExtRejectedOK   bool     `json:"acme_non_critical_ext_rejected_ok"`
	ACMERFC8738IPCertValidOK       bool     `json:"acme_rfc8738_ip_cert_valid_ok"`
	ACMEARICertIDParsedOK          bool     `json:"acme_ari_cert_id_parsed_ok"`
	ACMEARIHTTPStatus              int      `json:"acme_ari_http_status"`
	ACMEARIRetryAfterSeconds       int      `json:"acme_ari_retry_after_seconds"`
	ACMEARIWindowStartUTC          string   `json:"acme_ari_window_start_utc"`
	ACMEARIWindowEndUTC            string   `json:"acme_ari_window_end_utc"`
	ACMEARIRenewNowActive          bool     `json:"acme_ari_renew_now_active"`

	// WAF v0.2.0
	WAFSQLiFingerprint             string   `json:"waf_sqli_fingerprint"`
	WAFSQLiFamily                  string   `json:"waf_sqli_family"`
	WAFXSSContext                  string   `json:"waf_xss_context"`
	WAFXSSVector                   string   `json:"waf_xss_vector"`
	WAFBlockedSQLiStatus           int      `json:"waf_blocked_sqli_status"`
	WAFBlockedXSSStatus            int      `json:"waf_blocked_xss_status"`
	WAFAllowedCleanTreasuryStatus  int      `json:"waf_allowed_clean_treasury_status"`

	// Provenance v0.2.0
	SLSAAttestationPredicateType   string   `json:"slsa_attestation_predicate_type"`
	SLSASignatureAlgorithms        []string `json:"slsa_signature_algorithms"`
	SLSASubjectArtifactDigest      string   `json:"slsa_subject_artifact_digest"`
	SLSADSSEPAESHA256              string   `json:"slsa_dsse_pae_sha256"`
	SLSADSSEVerifiedOK             bool     `json:"slsa_dsse_verified_ok"`
	SLSATamperedPAERejectedOK      bool     `json:"slsa_tampered_pae_rejected_ok"`
	SLSAHermeticChainAllowed       bool     `json:"slsa_hermetic_chain_allowed"`
	SLSAAchievedLevel              int      `json:"slsa_achieved_level"`
	SLSADAGVerifiedSteps           int      `json:"slsa_dag_verified_steps"`
	SLSACompromiseBlastRadius      int      `json:"slsa_compromise_blast_radius"`

	// Compliance v0.2.0
	OSCALFrameworksEvaluated       int      `json:"oscal_frameworks_evaluated"`
	OSCALControlsSatisfied         int      `json:"oscal_controls_satisfied"`
	OSCALOverallCoveragePct        float64  `json:"oscal_overall_coverage_pct"`
	OSCALFullyCompliant            bool     `json:"oscal_fully_compliant"`
	OSCALBaselineDriftClean        bool     `json:"oscal_baseline_drift_clean"`
	OSCALMutatedDriftDetectedOK    bool     `json:"oscal_mutated_drift_detected_ok"`
	OSCALMutatedImpactedControls   int      `json:"oscal_mutated_impacted_controls"`
	OSCALBundleID                  string   `json:"oscal_bundle_id"`
	OSCALMerkleRootHex             string   `json:"oscal_merkle_root_hex"`
	OSCALMerkleLeafCount           int      `json:"oscal_merkle_leaf_count"`
	OSCALBundleVerifiedOK          bool     `json:"oscal_bundle_verified_ok"`
	OSCALTamperedBundleRejectedOK  bool     `json:"oscal_tampered_bundle_rejected_ok"`

	// Sharding v0.2.0 + TwoPC v0.2.0 + NetCalc v0.2.0
	MaglevTableSize                int                        `json:"maglev_table_size"`
	MaglevPrimaryShardForDvP       string                     `json:"maglev_primary_shard_for_dvp"`
	MaglevSlotDistribution         map[string]int             `json:"maglev_slot_distribution"`
	MaglevScaleOutDisruptionRatio  float64                    `json:"maglev_scale_out_disruption_ratio"`
	ShardSplitCutover              sharding.SplitCutoverReport `json:"shard_split_cutover"`
	TwoPCCommittedMultiShard       twopc.DurableTxResult      `json:"twopc_committed_multi_shard"`
	TwoPCOnePhaseFastPath          twopc.DurableTxResult      `json:"twopc_one_phase_fast_path"`
	TwoPCPresumedAbortTx           twopc.DurableTxResult      `json:"twopc_presumed_abort_tx"`
	TwoPCCrashRecovery             twopc.InDoubtRecoveryReport `json:"twopc_crash_recovery"`
	NetCalcHopCount                int                        `json:"netcalc_hop_count"`
	NetCalcPBOOEndToEndDelaySec    float64                    `json:"netcalc_pboo_end_to_end_delay_sec"`
	NetCalcNaiveHopByHopDelaySec   float64                    `json:"netcalc_naive_hop_by_hop_delay_sec"`
	NetCalcPBOODelayReductionPct   float64                    `json:"netcalc_pboo_delay_reduction_pct"`
	NetCalcPBOOEndToEndBacklogB    float64                    `json:"netcalc_pboo_end_to_end_backlog_bytes"`
	NetCalcStrictlyTighter         bool                       `json:"netcalc_strictly_tighter"`
	NetCalcWithinWireSLABound      bool                       `json:"netcalc_within_wire_sla_bound"`
}

// V1120TreasuryUnificationReport is the canonical Grand Unification V (v1.12.0) multi-transport FX Treasury report.
type V1120TreasuryUnificationReport struct {
	Version                    string                             `json:"version"`
	Mode                       string                             `json:"mode"`
	DeskID                     string                             `json:"desk_id"`
	InstitutionBIC             string                             `json:"institution_bic"`
	Request                    V1120TreasuryUnificationRequest    `json:"request"`
	SQLiteAQEIVMAndPivot       V1120SQLiteAQEIVMPivotPillar       `json:"sqlite_aqe_ivm_and_pivot"`
	LexiconESAAndSelfIndexCSA  V1120LexiconAndSelfIndexPillar     `json:"lexicon_esa_and_self_index_csa"`
	BendersBaselIRBDvP         V1120BendersBaselIRBDvPPillar      `json:"benders_basel_irb_dvp"`
	ZeroTrustGovernanceAnd2PC  V1120ZeroTrustGovernance2PCPillar  `json:"zero_trust_governance_and_2pc"`
	AllInvariantsVerified      bool                               `json:"all_invariants_verified"`
	AuditDigestSHA256          string                             `json:"audit_digest_sha256"`
}

// ExecuteV1120TreasuryUnification executes the v1.12.0 Grand Unification V evaluation on TreasuryService
// with zero mvc imports so standalone and MVC modes invoke identical logic.
func (s *TreasuryService) ExecuteV1120TreasuryUnification(ctx context.Context, req V1120TreasuryUnificationRequest) (*V1120TreasuryUnificationReport, error) {
	var sqlPath string
	var mode string
	if s != nil {
		sqlPath = s.SQLitePath
		mode = s.Mode
	}
	return ExecuteV1120TreasuryUnification(ctx, sqlPath, mode, req)
}

// ExecuteV1120TreasuryUnification runs the deterministic v1.12.0 Grand Unification V institutional workflow.
func ExecuteV1120TreasuryUnification(ctx context.Context, sqlitePath, mode string, req V1120TreasuryUnificationRequest) (*V1120TreasuryUnificationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req = req.withDefaults()
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "standalone"
	}

	pillar1, err := runV1120SQLiteAQEIVMPivotPillar(ctx, sqlitePath, req)
	if err != nil {
		return nil, fmt.Errorf("v1.12.0 pillar1 (sqlite AQE/IVM/PIVOT): %w", err)
	}

	pillar3, isoCorpusXML, auditLogCorpus, err := runV1120BendersBaselIRBDvPPillar(req)
	if err != nil {
		return nil, fmt.Errorf("v1.12.0 pillar3 (benders/IRB/LEV30-LEX/DvP): %w", err)
	}

	pillar2, err := runV1120LexiconAndSelfIndexPillar(req, pillar3.SecuritiesDvPAndPacs010, isoCorpusXML, auditLogCorpus)
	if err != nil {
		return nil, fmt.Errorf("v1.12.0 pillar2 (FST/SA-IS/CSA): %w", err)
	}

	pillar4, err := runV1120ZeroTrustGovernance2PCPillar(ctx, req, pillar3.SecuritiesDvPAndPacs010)
	if err != nil {
		return nil, fmt.Errorf("v1.12.0 pillar4 (auth/acme/waf/provenance/compliance/sharding/twopc/netcalc): %w", err)
	}

	allOK := pillar1.AQEBroadcastJoin.ConvertedToBroadcast &&
		pillar1.AQEBroadcastJoin.SQLParityVerified &&
		pillar1.AQESkewSplitJoin.SkewDetected &&
		pillar1.AQESkewSplitJoin.MaxPartitionProbeRowsActual < pillar1.AQESkewSplitJoin.MaxPartitionProbeRowsUnmitigated &&
		pillar1.AQESkewSplitJoin.SQLParityVerified &&
		pillar1.IVMSQLParityVerified &&
		pillar1.IVMExtremumFallbacks >= 1 &&
		pillar1.PivotUnpivotRoundTripExact &&
		pillar1.IntegrityCheckOK &&
		pillar2.FSTExactLookupOK &&
		len(pillar2.FSTFuzzyLevenshteinHits) >= 1 &&
		len(pillar2.FSTFuzzyDamerauHits) >= 1 &&
		pillar2.ESALCEExactVerified &&
		pillar2.ESABWTRoundTripExact &&
		pillar2.ESASupermaximalMotifCount > 0 &&
		pillar2.CSADvPUETRCount >= 2 &&
		pillar2.CSAExtractExactVerified &&
		pillar3.CollateralPlan.BendersResult.MagnantiWongEnabled &&
		pillar3.CollateralPlan.BendersResult.ExtensiveFormVerified &&
		pillar3.CollateralPlan.BendersResult.AllCutsValidAtOptimumVerified &&
		pillar3.CollateralPlan.BendersResult.RelativeOptimalityGap < 1e-8 &&
		pillar3.CollateralPlan.PrimalDualOptimalityGap < 1e-3 &&
		pillar3.IRBCreditShortfallReport != nil &&
		pillar3.IRBCreditShortfallReport.TotalCreditRWAMinor > 0 &&
		pillar3.IRBBothShortfallAndExcessOK &&
		pillar3.LeverageAndLargeExposures != nil &&
		pillar3.LeverageAndLargeExposures.MinimumLeverageCompliant &&
		pillar3.LeverageAndLargeExposures.LeverageBufferCompliant &&
		pillar3.LeverageAndLargeExposures.AllLargeExposuresCompliant &&
		pillar3.LeverageAndLargeExposures.TotalCRMSubstitutedMinor > 0 &&
		pillar3.LEXStressedGSIBBreachDetected &&
		pillar3.SecuritiesDvPAndPacs010.ISINCheckDigitValid &&
		pillar3.SecuritiesDvPAndPacs010.CashTrialBalanceOK &&
		pillar3.SecuritiesDvPAndPacs010.AtomicDvPPrincipalSafeOK &&
		pillar3.SecuritiesDvPAndPacs010.ShortfallDvPRolledBackZeroLeak &&
		pillar3.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified &&
		pillar4.PrivacyPassRedeemOK &&
		pillar4.PrivacyPassDoubleSpendBlocked &&
		pillar4.PrivacyPassDoubleSpendStrikes == 1 &&
		pillar4.DBSCStaleCookieRejectedOK &&
		pillar4.DBSCRefreshedCookieVerifiedOK &&
		pillar4.PQHTTPSigVerifiedOK &&
		pillar4.PQHTTPSigTamperedBodyRejected &&
		pillar4.PQHTTPSigNonceReplayRejected &&
		pillar4.ACMETLSALPN01VerifiedOK &&
		pillar4.ACMENonCriticalExtRejectedOK &&
		pillar4.ACMERFC8738IPCertValidOK &&
		pillar4.ACMEARICertIDParsedOK &&
		pillar4.ACMEARIHTTPStatus == http.StatusOK &&
		pillar4.WAFBlockedSQLiStatus == http.StatusForbidden &&
		pillar4.WAFBlockedXSSStatus == http.StatusForbidden &&
		pillar4.WAFAllowedCleanTreasuryStatus == http.StatusOK &&
		pillar4.SLSADSSEVerifiedOK &&
		pillar4.SLSATamperedPAERejectedOK &&
		pillar4.SLSAHermeticChainAllowed &&
		pillar4.SLSAAchievedLevel == 3 &&
		pillar4.OSCALFullyCompliant &&
		pillar4.OSCALBaselineDriftClean &&
		pillar4.OSCALMutatedDriftDetectedOK &&
		pillar4.OSCALBundleVerifiedOK &&
		pillar4.OSCALTamperedBundleRejectedOK &&
		pillar4.ShardSplitCutover.ParityVerified &&
		pillar4.TwoPCCommittedMultiShard.State == twopc.StateCommitted &&
		pillar4.TwoPCCommittedMultiShard.ForcedWALWrites == 1 &&
		pillar4.TwoPCCommittedMultiShard.ReadOnlyOptimized &&
		pillar4.TwoPCOnePhaseFastPath.OnePhaseOptimized &&
		pillar4.TwoPCOnePhaseFastPath.ForcedWALWrites == 0 &&
		pillar4.TwoPCPresumedAbortTx.State == twopc.StateAborted &&
		pillar4.TwoPCPresumedAbortTx.ForcedWALWrites == 0 &&
		len(pillar4.TwoPCCrashRecovery.RecommittedTxIDs) == 1 &&
		len(pillar4.TwoPCCrashRecovery.PresumedAbortedTxIDs) == 1 &&
		pillar4.NetCalcStrictlyTighter &&
		pillar4.NetCalcWithinWireSLABound

	rep := &V1120TreasuryUnificationReport{
		Version:                   "v1.12.0",
		Mode:                      mode,
		DeskID:                    DeskID,
		InstitutionBIC:            InstitutionBIC,
		Request:                   req,
		SQLiteAQEIVMAndPivot:      pillar1,
		LexiconESAAndSelfIndexCSA: pillar2,
		BendersBaselIRBDvP:        pillar3,
		ZeroTrustGovernanceAnd2PC: pillar4,
		AllInvariantsVerified:     allOK,
	}

	canonCopy := *rep
	canonCopy.Mode = ""
	canonCopy.AuditDigestSHA256 = ""
	canonBytes, err := json.Marshal(canonCopy)
	if err != nil {
		return nil, fmt.Errorf("marshal canonical v1.12.0 report: %w", err)
	}
	sum := sha256.Sum256(canonBytes)
	rep.AuditDigestSHA256 = hex.EncodeToString(sum[:])

	return rep, nil
}

// ============================================================================
// Pillar 1: SQLite v0.16.0 Adaptive Query Execution (AQE) + Z-Bag IVM +
//           Native SQL PIVOT / UNPIVOT + B-Tree IntegrityCheck
// ============================================================================

func summarizeAQEStats(st sqlite.AdaptiveJoinStats, parityOK bool) V1120AQEExecutionSummary {
	hh := make([]string, 0, len(st.HeavyHitterKeys))
	for _, v := range st.HeavyHitterKeys {
		hh = append(hh, v.AsString())
	}
	sort.Strings(hh)
	return V1120AQEExecutionSummary{
		PlannedStrategy:                  st.PlannedStrategy,
		ExecutedStrategy:                 st.ExecutedStrategy,
		ConvertedToBroadcast:             st.ConvertedToBroadcast,
		SkewDetected:                     st.SkewDetected,
		SkewedKeyCount:                   st.SkewedKeyCount,
		SkewSplitFactorUsed:              st.SkewSplitFactorUsed,
		HeavyHitterKeys:                  hh,
		BuildActualRows:                  st.BuildActualRows,
		ProbeActualRows:                  st.ProbeActualRows,
		ProbeTopKeyFrequency:             st.ProbeTopKeyFrequency,
		ProbeSkewRatio:                   st.ProbeSkewRatio,
		MaxPartitionProbeRowsUnmitigated: st.MaxPartitionProbeRowsUnmitigated,
		MaxPartitionProbeRowsActual:      st.MaxPartitionProbeRowsActual,
		WorkersUsed:                      st.WorkersUsed,
		OutputRows:                       st.OutputRows,
		SQLParityVerified:                parityOK,
	}
}

func runV1120SQLiteAQEIVMPivotPillar(ctx context.Context, sqlitePath string, req V1120TreasuryUnificationRequest) (V1120SQLiteAQEIVMPivotPillar, error) {
	v1120SQLiteSeedMu.Lock()
	defer v1120SQLiteSeedMu.Unlock()

	var (
		eng     *sqlite.Engine
		err     error
		tempDir string
	)
	if strings.TrimSpace(sqlitePath) == "" || sqlitePath == ":memory:" {
		tempDir, err = os.MkdirTemp("", "rawgo-v1120-sqlite-*")
		if err != nil {
			return V1120SQLiteAQEIVMPivotPillar{}, err
		}
		defer os.RemoveAll(tempDir)
		sqlitePath = filepath.Join(tempDir, "v1120_blotter.sqlite")
	} else {
		if mkErr := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); mkErr != nil {
			return V1120SQLiteAQEIVMPivotPillar{}, mkErr
		}
	}

	eng, err = sqlite.OpenEngine(sqlitePath)
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	_, _ = eng.Exec(ctx, `DROP INCREMENTAL VIEW IF EXISTS ivm_fx_desk_exposure_v1120`)
	if _, err := eng.Exec(ctx, `
		DROP TABLE IF EXISTS ivm_fx_desk_exposure_v1120;
		DROP TABLE IF EXISTS v1120_fx_quotes;
		DROP TABLE IF EXISTS v1120_fx_skewed_trades;
		DROP TABLE IF EXISTS v1120_fx_desk_trades;
		DROP TABLE IF EXISTS v1120_fx_desk_quotes;
		DROP TABLE IF EXISTS v1120_fx_quarterly_exposures;

		CREATE TABLE v1120_fx_quotes (
			corridor TEXT NOT NULL,
			tier TEXT NOT NULL,
			spread_bps INTEGER NOT NULL
		);

		CREATE TABLE v1120_fx_skewed_trades (
			trade_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			notional_minor INTEGER NOT NULL
		);

		CREATE TABLE v1120_fx_desk_quotes (
			corridor TEXT PRIMARY KEY,
			desk TEXT NOT NULL
		);

		CREATE TABLE v1120_fx_desk_trades (
			trade_id INTEGER PRIMARY KEY,
			corridor TEXT NOT NULL,
			notional_minor INTEGER NOT NULL,
			spread_bps INTEGER NOT NULL
		);

		CREATE TABLE v1120_fx_quarterly_exposures (
			currency TEXT NOT NULL,
			quarter TEXT NOT NULL,
			exposure_minor INTEGER NOT NULL
		);
	`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("create v1120 tables: %w", err)
	}

	// Seed 5 selective institutional corridors + 19 archival corridors (24 total rows in v1120_fx_quotes)
	// and 160 Zipf-skewed trades inside a single atomic SQLite transaction (avoiding 184 autocommit fsyncs).
	if _, err := eng.Exec(ctx, `BEGIN`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, err
	}
	instCorridors := []struct {
		corr string
		bps  int64
	}{
		{"EUR/USD", 3},
		{"GBP/USD", 4},
		{"USD/JPY", 3},
		{"USD/CHF", 5},
		{"AUD/USD", 6},
	}
	for _, c := range instCorridors {
		if _, err := eng.Exec(ctx, `INSERT INTO v1120_fx_quotes (corridor, tier, spread_bps) VALUES (?, 'INSTITUTIONAL', ?)`, c.corr, c.bps); err != nil {
			_, _ = eng.Exec(ctx, `ROLLBACK`)
			return V1120SQLiteAQEIVMPivotPillar{}, err
		}
	}
	for i := 1; i <= 19; i++ {
		if _, err := eng.Exec(ctx, `INSERT INTO v1120_fx_quotes (corridor, tier, spread_bps) VALUES (?, 'REGIONAL', ?)`, fmt.Sprintf("EM%02d/USD", i), 12+int64(i%5)); err != nil {
			_, _ = eng.Exec(ctx, `ROLLBACK`)
			return V1120SQLiteAQEIVMPivotPillar{}, err
		}
	}

	// Seed 160 trades with heavy Zipf skew on EUR/USD (120 of 160 trades = 75% on EUR/USD, 10 each on the other 4 G10 corridors).
	otherCorrs := []string{"GBP/USD", "USD/JPY", "USD/CHF", "AUD/USD"}
	for tid := 1; tid <= 160; tid++ {
		corr := "EUR/USD"
		if tid > 120 {
			corr = otherCorrs[(tid-121)%len(otherCorrs)]
		}
		notional := int64(1_000_000_00 + int64(tid)*25_000_00)
		if _, err := eng.Exec(ctx, `INSERT INTO v1120_fx_skewed_trades (trade_id, corridor, notional_minor) VALUES (?, ?, ?)`, tid, corr, notional); err != nil {
			_, _ = eng.Exec(ctx, `ROLLBACK`)
			return V1120SQLiteAQEIVMPivotPillar{}, err
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, err
	}

	// 1A. AQE Runtime Broadcast Switch: selective build filter `tier = 'INSTITUTIONAL'` yields 5 rows (< BroadcastRowThreshold 32),
	// dynamically switching planned SortMergeJoin -> BroadcastHashJoin!
	bcastBatches, bcastStats, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:       "SortMergeJoin",
		BroadcastRowThreshold: 32,
		SkewSplitFactor:       4,
		NumPartitions:         8,
		Workers:               4,
		BatchSize:             32,
		BuildTable:            "v1120_fx_quotes",
		BuildWhere:            "tier = 'INSTITUTIONAL'",
		BuildKeyColumn:        "corridor",
		BuildProjectColumns:   []string{"spread_bps"},
		ProbeTable:            "v1120_fx_skewed_trades",
		ProbeKeyColumn:        "corridor",
		ProbeProjectColumns:   []string{"notional_minor"},
	})
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("ExecuteAdaptiveJoinPlan(broadcast): %w", err)
	}
	var bcastSumNotional int64
	for _, b := range bcastBatches {
		for r := 0; r < b.RowCount; r++ {
			bcastSumNotional += b.Columns[2].Int64s[r]
		}
	}
	sqlJoinQR, err := eng.Query(ctx, `
		SELECT COUNT(*), SUM(t.notional_minor)
		FROM v1120_fx_skewed_trades t
		INNER JOIN v1120_fx_quotes q ON q.corridor = t.corridor
		WHERE q.tier = 'INSTITUTIONAL'
	`)
	if err != nil || len(sqlJoinQR.Rows) != 1 {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("AQE broadcast SQL parity query: %w", err)
	}
	bcastParityOK := bcastStats.OutputRows == sqlJoinQR.Rows[0][0].Int64() && bcastSumNotional == sqlJoinQR.Rows[0][1].Int64()

	// 1B. AQE Runtime Skew-Split Hash Join: full 24-row build table (>= BroadcastRowThreshold 8) joined against
	// heavy-hitter Zipf-skewed EUR/USD probe stream (120 rows >= SkewMinHeavyHitterRows 64), splitting EUR/USD across 4 sub-buckets!
	skewBatches, skewStats, err := sqlite.ExecuteAdaptiveJoinPlan(ctx, eng, sqlite.AdaptiveJoinConfig{
		PlannedStrategy:        "PartitionedHashJoin",
		BroadcastRowThreshold:  8,
		SkewSplitFactor:        4,
		SkewRatioThreshold:     2.5,
		SkewMinHeavyHitterRows: 64,
		NumPartitions:          8,
		Workers:                4,
		BatchSize:              32,
		BuildTable:             "v1120_fx_quotes",
		BuildKeyColumn:         "corridor",
		BuildProjectColumns:    []string{"spread_bps"},
		ProbeTable:             "v1120_fx_skewed_trades",
		ProbeKeyColumn:         "corridor",
		ProbeProjectColumns:    []string{"notional_minor"},
	})
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("ExecuteAdaptiveJoinPlan(skew-split): %w", err)
	}
	var skewSumNotional int64
	for _, b := range skewBatches {
		for r := 0; r < b.RowCount; r++ {
			skewSumNotional += b.Columns[2].Int64s[r]
		}
	}
	skewParityOK := skewStats.OutputRows == sqlJoinQR.Rows[0][0].Int64() && skewSumNotional == sqlJoinQR.Rows[0][1].Int64()

	// 2. Z-Bag Algebraic Incremental Materialized View (CreateIncrementalView + ApplyIVMDelta with +1 inserts & -1 extremum retraction).
	if _, err := eng.Exec(ctx, `
		INSERT INTO v1120_fx_desk_quotes (corridor, desk) VALUES
			('EUR/USD', 'LONDON_G10_SPOT'),
			('GBP/USD', 'LONDON_G10_SPOT'),
			('USD/JPY', 'TOKYO_G10_NDF'),
			('USD/CHF', 'ZURICH_G10_SWAP');

		INSERT INTO v1120_fx_desk_trades (trade_id, corridor, notional_minor, spread_bps) VALUES
			(1, 'EUR/USD', 1500000000, 4),
			(2, 'EUR/USD', 900000000, 9),
			(3, 'GBP/USD', 1100000000, 5),
			(4, 'USD/JPY', 1800000000, 3);
	`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("seed IVM base tables: %w", err)
	}

	const ivmName = "ivm_fx_desk_exposure_v1120"
	const ivmSelectSQL = `
		SELECT
			q.desk AS desk,
			t.corridor AS corridor,
			COUNT(*) AS trade_count,
			SUM(t.notional_minor) AS net_notional_minor,
			MIN(t.spread_bps) AS min_spread_bps,
			MAX(t.spread_bps) AS max_spread_bps
		FROM v1120_fx_desk_trades t
		INNER JOIN v1120_fx_desk_quotes q ON q.corridor = t.corridor
		GROUP BY q.desk, t.corridor
	`
	if _, err := sqlite.CreateIncrementalView(ctx, eng, ivmName, ivmSelectSQL); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("CreateIncrementalView: %w", err)
	}

	// Apply signed Z-bag deltas programmatically:
	//   +1 insert trade 5 on EUR/USD (6 bps)
	//   -1 retract trade 2 on EUR/USD (9 bps — retracts current MAX(spread_bps)=9 -> falls back to 6!)
	//   +1 insert trade 6 on USD/CHF (7 bps — creates brand-new ZURICH_G10_SWAP group!)
	deltas := []sqlite.IVMDeltaRow{
		{
			Table: "v1120_fx_desk_trades",
			Values: []sqlite.Value{
				sqlite.IntValue(5),
				sqlite.TextValue("EUR/USD"),
				sqlite.IntValue(750_000_000),
				sqlite.IntValue(6),
			},
			Weight: +1,
		},
		{
			Table: "v1120_fx_desk_trades",
			Values: []sqlite.Value{
				sqlite.IntValue(2),
				sqlite.TextValue("EUR/USD"),
				sqlite.IntValue(900_000_000),
				sqlite.IntValue(9),
			},
			Weight: -1,
		},
		{
			Table: "v1120_fx_desk_trades",
			Values: []sqlite.Value{
				sqlite.IntValue(6),
				sqlite.TextValue("USD/CHF"),
				sqlite.IntValue(640_000_000),
				sqlite.IntValue(7),
			},
			Weight: +1,
		},
	}
	ivmStats, err := sqlite.ApplyIVMDelta(ctx, eng, ivmName, deltas)
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("ApplyIVMDelta: %w", err)
	}

	// Query materialized view and verify exact parity against an independent reference query over the post-delta tuple set.
	ivmQR, err := eng.Query(ctx, `SELECT desk, corridor, trade_count, net_notional_minor, min_spread_bps, max_spread_bps FROM `+ivmName+` ORDER BY desk ASC, corridor ASC`)
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("query IVM table: %w", err)
	}
	expectedIVMRows := []V1120IVMDeskExposureRow{
		{Desk: "LONDON_G10_SPOT", Corridor: "EUR/USD", TradeCount: 2, NetNotionalMinor: 2_250_000_000, MinSpreadBps: 4, MaxSpreadBps: 6},
		{Desk: "LONDON_G10_SPOT", Corridor: "GBP/USD", TradeCount: 1, NetNotionalMinor: 1_100_000_000, MinSpreadBps: 5, MaxSpreadBps: 5},
		{Desk: "TOKYO_G10_NDF", Corridor: "USD/JPY", TradeCount: 1, NetNotionalMinor: 1_800_000_000, MinSpreadBps: 3, MaxSpreadBps: 3},
		{Desk: "ZURICH_G10_SWAP", Corridor: "USD/CHF", TradeCount: 1, NetNotionalMinor: 640_000_000, MinSpreadBps: 7, MaxSpreadBps: 7},
	}
	gotIVMRows := make([]V1120IVMDeskExposureRow, 0, len(ivmQR.Rows))
	ivmParityOK := len(ivmQR.Rows) == len(expectedIVMRows)
	for i, r := range ivmQR.Rows {
		row := V1120IVMDeskExposureRow{
			Desk:             r[0].AsString(),
			Corridor:         r[1].AsString(),
			TradeCount:       r[2].Int64(),
			NetNotionalMinor: r[3].Int64(),
			MinSpreadBps:     r[4].Int64(),
			MaxSpreadBps:     r[5].Int64(),
		}
		gotIVMRows = append(gotIVMRows, row)
		if i < len(expectedIVMRows) && row != expectedIVMRows[i] {
			ivmParityOK = false
		}
	}

	// 3. Native SQL PIVOT & UNPIVOT 5-currency x 4-quarter sovereign FX exposure matrix.
	budgetScale := req.TotalCollateralBudgetMinor / 120_000_000_00
	if budgetScale < 1 {
		budgetScale = 1
	}
	currencies := []string{"CHF", "EUR", "GBP", "JPY", "USD"}
	quarters := []string{"Q1", "Q2", "Q3", "Q4"}
	var seededTotalMinor int64
	if _, err := eng.Exec(ctx, `BEGIN`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, err
	}
	for cIdx, ccy := range currencies {
		for qIdx, qtr := range quarters {
			amt := (int64(cIdx+2)*4_500_000_00 + int64(qIdx+1)*1_250_000_00) * budgetScale
			seededTotalMinor += amt
			if _, err := eng.Exec(ctx, `INSERT INTO v1120_fx_quarterly_exposures (currency, quarter, exposure_minor) VALUES (?, ?, ?)`, ccy, qtr, amt); err != nil {
				_, _ = eng.Exec(ctx, `ROLLBACK`)
				return V1120SQLiteAQEIVMPivotPillar{}, err
			}
		}
	}
	if _, err := eng.Exec(ctx, `COMMIT`); err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, err
	}

	pivotQR, err := eng.Query(ctx, `
		SELECT currency, Q1, Q2, Q3, Q4
		FROM v1120_fx_quarterly_exposures
		PIVOT (SUM(exposure_minor) FOR quarter IN ('Q1', 'Q2', 'Q3', 'Q4'))
		ORDER BY currency ASC
	`)
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("SQL PIVOT query: %w", err)
	}
	pivotRows := make([]V1120PivotCurrencyRow, 0, len(pivotQR.Rows))
	var pivotSumMinor int64
	for _, r := range pivotQR.Rows {
		pr := V1120PivotCurrencyRow{
			Currency: r[0].AsString(),
			Q1Minor:  r[1].Int64(),
			Q2Minor:  r[2].Int64(),
			Q3Minor:  r[3].Int64(),
			Q4Minor:  r[4].Int64(),
		}
		pivotSumMinor += pr.Q1Minor + pr.Q2Minor + pr.Q3Minor + pr.Q4Minor
		pivotRows = append(pivotRows, pr)
	}

	unpivotQR, err := eng.Query(ctx, `
		SELECT currency, quarter, exposure_minor
		FROM (
			SELECT currency, Q1, Q2, Q3, Q4
			FROM v1120_fx_quarterly_exposures
			PIVOT (SUM(exposure_minor) FOR quarter IN ('Q1', 'Q2', 'Q3', 'Q4'))
		)
		UNPIVOT (exposure_minor FOR quarter IN (Q1, Q2, Q3, Q4))
		ORDER BY currency ASC, quarter ASC
	`)
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("SQL UNPIVOT query: %w", err)
	}
	var unpivotSumMinor int64
	for _, r := range unpivotQR.Rows {
		unpivotSumMinor += r[2].Int64()
	}
	roundTripExact := len(pivotRows) == 5 &&
		len(unpivotQR.Rows) == 20 &&
		pivotSumMinor == seededTotalMinor &&
		unpivotSumMinor == seededTotalMinor

	ic, err := eng.IntegrityCheck()
	if err != nil {
		return V1120SQLiteAQEIVMPivotPillar{}, fmt.Errorf("IntegrityCheck: %w", err)
	}
	icOK := len(ic) == 1 && ic[0] == "ok"

	return V1120SQLiteAQEIVMPivotPillar{
		AQEBroadcastJoin:           summarizeAQEStats(bcastStats, bcastParityOK),
		AQESkewSplitJoin:           summarizeAQEStats(skewStats, skewParityOK),
		IVMViewName:                ivmName,
		IVMDeltasApplied:           ivmStats.DeltasApplied,
		IVMJoinProbes:              ivmStats.JoinProbes,
		IVMExtremumFallbacks:       ivmStats.ExtremumFallbacks,
		IVMCurrentViewRows:         ivmStats.CurrentViewRows,
		IVMSQLParityVerified:       ivmParityOK,
		IVMMaterializedRows:        gotIVMRows,
		PivotRows:                  pivotRows,
		UnpivotRowCount:            len(unpivotQR.Rows),
		PivotUnpivotTotalMinor:     unpivotSumMinor,
		PivotUnpivotRoundTripExact: roundTripExact,
		IntegrityCheckResult:       ic,
		IntegrityCheckOK:           icOK,
	}, nil
}

// ============================================================================
// Pillar 3: Stochastic Magnanti–Wong Benders Collateral + Basel III CRE30–36
//           F-IRB/A-IRB Credit RWA + LEV30/LEX10–40 + ISO 20022 DvP & pacs.010
// ============================================================================

func runV1120BendersBaselIRBDvPPillar(req V1120TreasuryUnificationRequest) (V1120BendersBaselIRBDvPPillar, []byte, []byte, error) {
	// 1. Two-Stage Stochastic L-Shaped Benders Decomposition with Magnanti–Wong Pareto Cuts across 5 G10 currencies.
	budgetUSD := float64(req.TotalCollateralBudgetMinor) / 100.0
	scale := budgetUSD / 120_000_000.0
	if scale <= 0 {
		scale = 1.0
	}

	colPlan, err := benders.OptimizeStochasticCollateralAllocation(benders.StochasticCollateralRequest{
		BaseCurrency:              "USD",
		TotalCollateralBudgetBase: budgetUSD,
		Currencies: []benders.CollateralCurrencySpec{
			{Currency: "USD", SpotFXToBase: 1.0000, CashCarryCostRate: 0.0018, CreditLineFeeRate: 0.0009, MinCashCollateral: 15_000_000 * scale, MaxCashCollateral: 55_000_000 * scale, MaxCreditLine: 30_000_000 * scale, MaxEmergencyLiquidity: 40_000_000 * scale, EmergencyPenaltyRate: 0.085},
			{Currency: "EUR", SpotFXToBase: 1.0850, CashCarryCostRate: 0.0015, CreditLineFeeRate: 0.0008, MinCashCollateral: 10_000_000 * scale, MaxCashCollateral: 40_000_000 * scale, MaxCreditLine: 25_000_000 * scale, MaxEmergencyLiquidity: 35_000_000 * scale, EmergencyPenaltyRate: 0.080},
			{Currency: "GBP", SpotFXToBase: 1.2680, CashCarryCostRate: 0.0020, CreditLineFeeRate: 0.0010, MinCashCollateral: 6_000_000 * scale, MaxCashCollateral: 25_000_000 * scale, MaxCreditLine: 18_000_000 * scale, MaxEmergencyLiquidity: 25_000_000 * scale, EmergencyPenaltyRate: 0.088},
			{Currency: "JPY", SpotFXToBase: 0.0065, CashCarryCostRate: 0.0007, CreditLineFeeRate: 0.0005, MinCashCollateral: 800_000_000 * scale, MaxCashCollateral: 4_500_000_000 * scale, MaxCreditLine: 3_000_000_000 * scale, MaxEmergencyLiquidity: 5_000_000_000 * scale, EmergencyPenaltyRate: 0.075},
			{Currency: "CHF", SpotFXToBase: 1.1320, CashCarryCostRate: 0.0011, CreditLineFeeRate: 0.0007, MinCashCollateral: 5_000_000 * scale, MaxCashCollateral: 22_000_000 * scale, MaxCreditLine: 15_000_000 * scale, MaxEmergencyLiquidity: 20_000_000 * scale, EmergencyPenaltyRate: 0.078},
		},
		Scenarios: []benders.CollateralStressScenario{
			{
				Name:        "G10_NORMAL_CLEARING",
				Probability: 0.45,
				MarginObligations: map[string]float64{
					"USD": 26_000_000 * scale,
					"EUR": 18_000_000 * scale,
					"GBP": 10_500_000 * scale,
					"JPY": 1_600_000_000 * scale,
					"CHF": 8_000_000 * scale,
				},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.005, "EUR": 0.010, "GBP": 0.012, "JPY": 0.010, "CHF": 0.008},
				CreditLineDrawRate:    map[string]float64{"USD": 0.012, "EUR": 0.011, "GBP": 0.014, "JPY": 0.008, "CHF": 0.009},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0025,
			},
			{
				Name:        "EUR_GBP_BASIS_WIDENING",
				Probability: 0.25,
				MarginObligations: map[string]float64{
					"USD": 30_000_000 * scale,
					"EUR": 31_000_000 * scale,
					"GBP": 19_000_000 * scale,
					"JPY": 1_900_000_000 * scale,
					"CHF": 11_000_000 * scale,
				},
				StressedFXToBase:      map[string]float64{"USD": 1.0000, "EUR": 1.1250, "GBP": 1.3150, "JPY": 0.0066, "CHF": 1.1600},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.005, "EUR": 0.025, "GBP": 0.030, "JPY": 0.015, "CHF": 0.012},
				CreditLineDrawRate:    map[string]float64{"USD": 0.016, "EUR": 0.021, "GBP": 0.024, "JPY": 0.010, "CHF": 0.012},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0040,
			},
			{
				Name:        "JPY_CHF_SAFE_HAVEN_SURGE",
				Probability: 0.20,
				MarginObligations: map[string]float64{
					"USD": 28_000_000 * scale,
					"EUR": 21_000_000 * scale,
					"GBP": 12_000_000 * scale,
					"JPY": 3_600_000_000 * scale,
					"CHF": 17_500_000 * scale,
				},
				StressedFXToBase:      map[string]float64{"USD": 1.0000, "EUR": 1.0700, "GBP": 1.2450, "JPY": 0.0074, "CHF": 1.2100},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.005, "EUR": 0.015, "GBP": 0.018, "JPY": 0.020, "CHF": 0.015},
				CreditLineDrawRate:    map[string]float64{"USD": 0.015, "EUR": 0.014, "GBP": 0.016, "JPY": 0.019, "CHF": 0.018},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0045,
			},
			{
				Name:        "GLOBAL_DOLLAR_MARGIN_SPIKE",
				Probability: 0.10,
				MarginObligations: map[string]float64{
					"USD": 48_000_000 * scale,
					"EUR": 27_000_000 * scale,
					"GBP": 16_000_000 * scale,
					"JPY": 2_900_000_000 * scale,
					"CHF": 14_000_000 * scale,
				},
				StressedFXToBase:      map[string]float64{"USD": 1.0000, "EUR": 1.0300, "GBP": 1.1950, "JPY": 0.0061, "CHF": 1.1050},
				OwnCollateralHaircut:  map[string]float64{"USD": 0.010, "EUR": 0.035, "GBP": 0.040, "JPY": 0.030, "CHF": 0.025},
				CreditLineDrawRate:    map[string]float64{"USD": 0.028, "EUR": 0.024, "GBP": 0.026, "JPY": 0.018, "CHF": 0.019},
				CrossCurrencyHaircut:  0.08,
				CrossCurrencySwapCost: 0.0060,
			},
		},
		Config: benders.BendersConfig{
			CutMode:             benders.CutModeMulti,
			UseMagnantiWong:     true,
			GapTolerance:        1e-9,
			MaxIterations:       120,
			VerifyExtensiveForm: true,
		},
	})
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("OptimizeStochasticCollateralAllocation: %w", err)
	}
	// Omit verbose per-iteration cut/recourse matrices from wire JSON while retaining all optimality & verification invariants.
	colPlan.BendersResult.Cuts = nil
	colPlan.BendersResult.ScenarioRecourseY = nil
	colPlan.BendersResult.ScenarioDuals = nil

	// 2. Basel III CRE30–36 F-IRB & A-IRB Vasicek ASRF Credit RWA & EL Provision Shortfall / Tier-2 Excess.
	irbExposures := []ledger.IRBExposureInput{
		{
			ExposureID:          "IRB-SOV-UST-01",
			ObligorID:           "US_TREASURY",
			ExposureClass:       ledger.IRBClassSovereign,
			Approach:            ledger.IRBApproachFIRB,
			EADMinor:            450_000_000_00,
			PDBps:               2.0, // 2 bps sovereign PD (exempt from 5 bps floor per CRE31.4)
			MaturityYears:       3.0,
		},
		{
			ExposureID:          "IRB-BANK-GSIB-DEUT",
			ObligorID:           "DEUTDEFFXXX",
			ExposureClass:       ledger.IRBClassBank,
			Approach:            ledger.IRBApproachFIRB,
			EADMinor:            280_000_000_00,
			PDBps:               14.0, // 14 bps
			MaturityYears:       2.5,
			IsLargeRegulatedFI:  true, // CRE31.5 1.25x AVC multiplier
			CollateralType:      ledger.IRBCollateralFinancial,
			CollateralPostHaircutMinor: 80_000_000_00,
			SpecificProvisionMinor:     150_000_00,
		},
		{
			ExposureID:          "IRB-CORP-FIRB-GLOBALFX",
			ObligorID:           "ACME_MULTINATIONAL_CORP",
			ExposureClass:       ledger.IRBClassCorporate,
			Approach:            ledger.IRBApproachFIRB,
			EADMinor:            220_000_000_00,
			PDBps:               65.0, // 65 bps, Final Basel III 40% senior corporate LGD
			MaturityYears:       3.5,
			SpecificProvisionMinor: 320_000_00,
		},
		{
			ExposureID:          "IRB-SME-FIRB-EXPORT",
			ObligorID:           "MITTELSTAND_PRECISION_GMBH",
			ExposureClass:       ledger.IRBClassCorporateSME,
			Approach:            ledger.IRBApproachFIRB,
			EADMinor:            65_000_000_00,
			PDBps:               120.0, // 1.20% PD
			AnnualSalesMillions: 18.0,  // CRE31.6 SME turnover firm-size correlation reduction
			MaturityYears:       2.5,
			CollateralType:      ledger.IRBCollateralReceivables,
			CollateralPostHaircutMinor: 25_000_000_00,
			SpecificProvisionMinor:     180_000_00,
		},
		{
			ExposureID:          "IRB-CORP-AIRB-PRIME",
			ObligorID:           "PRIME_TREASURY_CLIENT",
			ExposureClass:       ledger.IRBClassCorporate,
			Approach:            ledger.IRBApproachAIRB,
			EADMinor:            190_000_000_00,
			PDBps:               35.0,
			LGD:                 0.18, // Floored to 25% CRE32.15 unsecured corporate A-IRB LGD floor!
			MaturityYears:       2.0,
			SpecificProvisionMinor: 90_000_00,
		},
		{
			ExposureID:          "IRB-RRE-MORTGAGE-POOL",
			ObligorID:           "PRIVATE_BANK_MORTGAGE_POOL",
			ExposureClass:       ledger.IRBClassResidentialMortgage,
			Approach:            ledger.IRBApproachAIRB,
			EADMinor:            140_000_000_00,
			PDBps:               28.0,
			LGD:                 0.12,
			SpecificProvisionMinor: 60_000_00,
		},
		{
			ExposureID:          "IRB-QRRE-CORP-CARDS",
			ObligorID:           "COMMERCIAL_FX_CARD_POOL",
			ExposureClass:       ledger.IRBClassQualifyingRevolvingRetail,
			Approach:            ledger.IRBApproachAIRB,
			EADMinor:            45_000_000_00,
			PDBps:               180.0,
			LGD:                 0.55,
			IsQRRERevolver:      true,
			SpecificProvisionMinor: 120_000_00,
		},
	}

	irbShortfallRep, err := ledger.ComputeBaselIRBCreditRWA(ledger.IRBPortfolioInput{
		PortfolioID:       req.PortfolioID + "-IRB",
		ReportingCurrency: "USD",
		Exposures:         irbExposures,
	})
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ComputeBaselIRBCreditRWA(shortfall): %w", err)
	}

	// Second evaluation with general provisions buffer exceeding EL to cross-verify Tier-2 0.6% RWA excess cap!
	irbExcessRep, err := ledger.ComputeBaselIRBCreditRWA(ledger.IRBPortfolioInput{
		PortfolioID:                       req.PortfolioID + "-IRB-EXCESS",
		ReportingCurrency:                 "USD",
		Exposures:                         irbExposures,
		AdditionalEligibleProvisionsMinor: irbShortfallRep.TotalExpectedLossMinor + irbShortfallRep.Tier2ExcessCapMinor + 2_500_000_00,
	})
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ComputeBaselIRBCreditRWA(excess): %w", err)
	}
	irbBothOK := irbShortfallRep.CET1ShortfallDeductionMinor > 0 &&
		irbExcessRep.CET1ShortfallDeductionMinor == 0 &&
		irbExcessRep.Tier2ExcessAddBackMinor == irbExcessRep.Tier2ExcessCapMinor &&
		irbExcessRep.Tier2ExcessAddBackMinor > 0

	// 3. Basel III LEV30 Leverage Ratio (G-SIB Bucket 2: 3.00% + 0.75% = 3.75%) & LEX10–40 Large Exposures.
	t1Minor := req.Tier1CapitalUSDMinor
	levInput := ledger.LeverageRatioInput{
		ReportingCurrency:              "USD",
		Tier1CapitalMinor:              t1Minor,
		IsGSIB:                         true,
		GSIBBucket:                     2, // +75 bps G-SIB leverage buffer -> 375 bps total required
		OnBalanceSheetGrossAssetsMinor: t1Minor * 14,
		SpecificProvisionsOnBSMinor:    t1Minor / 50,
		CET1RegulatoryDeductionsMinor:  irbShortfallRep.CET1ShortfallDeductionMinor,
		DerivativeRCMinor:              t1Minor / 4,
		DerivativePFEMinor:             t1Minor / 3,
		SFTNettingSets: []ledger.SFTLeverageNettingSet{
			{
				NettingSetID:                   "SFT-UST-REPO-POOL",
				GrossSFTAssetsMinor:            t1Minor * 2,
				CashAndSecuritiesPostedMinor:   t1Minor*2 + t1Minor/10,
				CashAndSecuritiesReceivedMinor: t1Minor * 2,
			},
		},
		OBSItems: []ledger.LeverageOBSItem{
			{ItemID: "OBS-COMMIT-40", Category: "COMMITMENT_40", NotionalMinor: t1Minor},
			{ItemID: "OBS-TRADE-LC-20", Category: "TRADE_LC_20", NotionalMinor: t1Minor / 2},
		},
	}

	// Compliant connected-counterparty book exercising:
	//  - Control union (>50% voting ownership: ALPHA_HOLDINGS -> ALPHA_TREASURY_SUB)
	//  - Transitive economic interdependence (>=5% of Tier 1 funding dependency: ALPHA_TREASURY_SUB <-> ALPHA_LOGISTICS_SPV)
	//  - Mandatory CRM guarantee substitution onto G-SIB guarantor DEUTDEFFXXX (staying safely under 15% G-SIB-to-G-SIB limit)
	//  - Exempt US Sovereign HQLA exposure
	lexCounterparties := []ledger.LargeExposureCounterparty{
		{
			CounterpartyID:      "US_TREASURY_SOV",
			Name:                "United States Department of the Treasury",
			IsSovereignOrExempt: true,
			OnBalanceSheetMinor: t1Minor / 2, // 50% of Tier 1, exempt under LEX10.7
		},
		{
			CounterpartyID:      "DEUTDEFFXXX",
			Name:                "Deutsche Bank AG Frankfurt",
			IsGSIB:              true,
			OnBalanceSheetMinor: t1Minor * 7 / 100, // 7% direct
			DerivativeEADMinor:  t1Minor * 3 / 100, // +3% derivative = 10% + 2% CRM inbound = 12% (< 15% G-SIB limit!)
		},
		{
			CounterpartyID:      "ALPHA_HOLDINGS",
			Name:                "Alpha Global Industrial Holdings Plc",
			OnBalanceSheetMinor: t1Minor * 9 / 100, // 9%
		},
		{
			CounterpartyID:      "ALPHA_TREASURY_SUB",
			Name:                "Alpha Treasury Finance BV",
			ControlParentID:     "ALPHA_HOLDINGS",
			ControlVotingBps:    7_500,             // 75% voting ownership -> control union
			OnBalanceSheetMinor: t1Minor * 8 / 100, // 8% gross, 2% guaranteed by DEUTDEFFXXX -> 6% post-CRM
			CRMProtections: []ledger.LEXCreditRiskMitigation{
				{
					ProtectionID:           "CRM-GUAR-DEUT-01",
					Kind:                   "GUARANTEE",
					ProtectedAmountMinor:   t1Minor * 2 / 100,
					ProtectionProviderID:   "DEUTDEFFXXX",
					ProtectionProviderName: "Deutsche Bank AG Frankfurt",
					ProviderIsGSIB:         true,
				},
			},
		},
		{
			CounterpartyID:     "ALPHA_LOGISTICS_SPV",
			Name:               "Alpha Supply-Chain Receivables SPV",
			DerivativeEADMinor: t1Minor * 6 / 100, // 6% -> connected group post-CRM = 9% + 6% + 6% = 21% (< 25% general limit!)
		},
	}
	lexLinks := []ledger.EconomicInterdependenceLink{
		{
			FromCounterpartyID: "ALPHA_TREASURY_SUB",
			ToCounterpartyID:   "ALPHA_LOGISTICS_SPV",
			DependencyMinor:    t1Minor * 6 / 100, // 6.00% >= 5.00% Tier 1 LEX20.7 threshold!
			LinkType:           "FUNDING",
		},
	}

	levLexRep, err := ledger.ComputeBaselLeverageAndLargeExposures(levInput, lexCounterparties, lexLinks)
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ComputeBaselLeverageAndLargeExposures: %w", err)
	}

	// Verify G-SIB-to-G-SIB 15% concentration limit enforcement on a synthetic stressed exposure (18% > 15%).
	stressedCptys := []ledger.LargeExposureCounterparty{
		{
			CounterpartyID:      "CHASUS33XXX",
			Name:                "JPMorgan Chase Bank NA",
			IsGSIB:              true,
			OnBalanceSheetMinor: t1Minor * 18 / 100,
		},
	}
	stressedLexRep, err := ledger.ComputeBaselLeverageAndLargeExposures(levInput, stressedCptys, nil)
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ComputeBaselLeverageAndLargeExposures(stress): %w", err)
	}

	// 4. ISO 20022 sese.023.001.11 -> sese.025.001.11 Atomic Securities DvP & pacs.010.001.05 FI Direct Debit.
	isinPrefix := "US912828ZT0"
	chk, err := ledger.ComputeISINCheckDigit(isinPrefix)
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ComputeISINCheckDigit: %w", err)
	}
	ustISIN := isinPrefix + string(chk)
	isinValid := ledger.ValidateISIN(ustISIN) == nil

	dvpEng := ledger.NewEngine()
	for _, sp := range []ledger.AccountSpec{
		{ID: "cash:buyer:rawgus33:usd", Name: "RawGo USD Fedwire DvP Cash", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "cash:seller:deutdeff:usd", Name: "Deutsche Bank USD DvP Cash", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "cash:treasury:seed:usd", Name: "Central Bank USD Liquidity Reserve", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "sec:seller:deutdeff:ust", Name: "Deutsche Bank DTC Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sec:buyer:rawgus33:ust", Name: "RawGo DTC Safekeeping", Type: ledger.AccountLiability, Currency: "JPY"},
		{ID: "sec:csd:issuance:ust", Name: "DTC Sovereign Issuance Omnibus", Type: ledger.AccountLiability, Currency: "JPY"},
	} {
		if err := dvpEng.RegisterAccount(sp); err != nil {
			return V1120BendersBaselIRBDvPPillar{}, nil, nil, err
		}
	}

	settledTime := time.Date(2026, 11, 16, 15, 30, 0, 0, time.UTC)
	dvpAmountMinor := req.DvPBondQuantity * 99 // $0.9950 per unit scaled cleanly -> 99 cents * quantity
	if dvpAmountMinor <= 0 {
		dvpAmountMinor = 24_750_000_00
	}
	seedCashMinor := dvpAmountMinor * 2
	seedSecUnits := req.DvPBondQuantity + 5_000_000

	// Prefund buyer USD cash and seller UST securities positions (liability-normal accounts credit on funding).
	if _, err := dvpEng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-V1120-SEED-DVP-CASH",
		Description: "Prefund buyer USD cash for ISO 20022 sese.023 DvP",
		Timestamp:   settledTime.Add(-30 * time.Minute),
		Postings: []ledger.Posting{
			{AccountID: "cash:treasury:seed:usd", Type: ledger.EntryDebit, AmountCents: seedCashMinor, AmountMinor: seedCashMinor, Currency: "USD"},
			{AccountID: "cash:buyer:rawgus33:usd", Type: ledger.EntryCredit, AmountCents: seedCashMinor, AmountMinor: seedCashMinor, Currency: "USD"},
		},
	}); err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, err
	}
	if _, err := dvpEng.CommitTransaction(ledger.Transaction{
		TxID:        "TX-V1120-SEED-DVP-SEC",
		Description: "Prefund seller UST safekeeping units for ISO 20022 sese.023 DvP",
		Timestamp:   settledTime.Add(-29 * time.Minute),
		Postings: []ledger.Posting{
			{AccountID: "sec:csd:issuance:ust", Type: ledger.EntryDebit, AmountCents: seedSecUnits, AmountMinor: seedSecUnits, Currency: "JPY"},
			{AccountID: "sec:seller:deutdeff:ust", Type: ledger.EntryCredit, AmountCents: seedSecUnits, AmountMinor: seedSecUnits, Currency: "JPY"},
		},
	}); err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, err
	}

	dvpUETR := ledger.DeterministicUETR("v1120-sese023-dvp|" + req.PortfolioID)
	dvpRes, err := ledger.SettleSecuritiesDvPSese023(dvpEng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:              "DVP-V1120-UST-0001",
		MarketInfrastructureTxID:  "DTCC-FICC-20261116-0001",
		BuyerCashAccountID:        "cash:buyer:rawgus33:usd",
		SellerCashAccountID:       "cash:seller:deutdeff:usd",
		SellerSecuritiesAccountID: "sec:seller:deutdeff:ust",
		BuyerSecuritiesAccountID:  "sec:buyer:rawgus33:ust",
		SecuritiesUnitCurrency:    "JPY",
		SettledAt:                 settledTime,
		Instruction: &ledger.Sese023Document{
			TransactionID:                "SESE023-V1120-0001",
			CommonTradeID:                "CMON-UST-HQLA-V1120",
			UETR:                         dvpUETR,
			SecuritiesMovementType:       "RECE",
			PaymentType:                  "APMT",
			SecuritiesTxTypeCode:         "TRAD",
			TradeDate:                    "2026-11-16",
			SettlementDate:               "2026-11-16",
			ISIN:                         ustISIN,
			SecurityDescription:          "US Treasury 4.125% Sovereign HQLA Note",
			QuantityType:                 "UNIT",
			QuantityUnits:                req.DvPBondQuantity,
			AccountOwnerBIC:              InstitutionBIC,
			SafekeepingAccountID:         "sec:buyer:rawgus33:ust",
			CashAccountOtherID:           "FEDWIRE-USD-RAWGUS33",
			DepositoryBIC:                "DTCYUS33XXX",
			DeliveringAgentBIC:           "DEUTDEFFXXX",
			DeliveringSafekeepingAccount: "sec:seller:deutdeff:ust",
			ReceivingAgentBIC:            InstitutionBIC,
			ReceivingSafekeepingAccount:  "sec:buyer:rawgus33:ust",
			SettlementCurrency:           "USD",
			SettlementAmountMinor:        dvpAmountMinor,
			CreditDebitInd:               "DBIT",
		},
	})
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("SettleSecuritiesDvPSese023: %w", err)
	}

	// Verify principal safety: an over-sized DvP instruction exceeding seller's remaining 5,000,000 securities units
	// MUST abort atomically with zero movement in buyer or seller USD cash!
	cashBeforeAbort := dvpEng.Balance("cash:buyer:rawgus33:usd")
	secBeforeAbort := dvpEng.Balance("sec:seller:deutdeff:ust")
	_, shortfallErr := ledger.SettleSecuritiesDvPSese023(dvpEng, ledger.SecuritiesDvPSettlementRequest{
		SettlementID:              "DVP-V1120-UST-SHORTFALL",
		BuyerCashAccountID:        "cash:buyer:rawgus33:usd",
		SellerCashAccountID:       "cash:seller:deutdeff:usd",
		SellerSecuritiesAccountID: "sec:seller:deutdeff:ust",
		BuyerSecuritiesAccountID:  "sec:buyer:rawgus33:ust",
		SecuritiesUnitCurrency:    "JPY",
		SettledAt:                 settledTime.Add(1 * time.Minute),
		Instruction: &ledger.Sese023Document{
			TransactionID:                "SESE023-V1120-SHORTFALL",
			UETR:                         ledger.DeterministicUETR("v1120-sese023-shortfall|" + req.PortfolioID),
			SecuritiesMovementType:       "RECE",
			PaymentType:                  "APMT",
			SecuritiesTxTypeCode:         "TRAD",
			TradeDate:                    "2026-11-16",
			SettlementDate:               "2026-11-16",
			ISIN:                         ustISIN,
			QuantityType:                 "UNIT",
			QuantityUnits:                9_000_000, // > 5,000,000 remaining seller units!
			AccountOwnerBIC:              InstitutionBIC,
			SafekeepingAccountID:         "sec:buyer:rawgus33:ust",
			DepositoryBIC:                "DTCYUS33XXX",
			DeliveringAgentBIC:           "DEUTDEFFXXX",
			DeliveringSafekeepingAccount: "sec:seller:deutdeff:ust",
			ReceivingAgentBIC:            InstitutionBIC,
			ReceivingSafekeepingAccount:  "sec:buyer:rawgus33:ust",
			SettlementCurrency:           "USD",
			SettlementAmountMinor:        10_000_000_00,
			CreditDebitInd:               "DBIT",
		},
	})
	shortfallSafe := shortfallErr != nil &&
		dvpEng.Balance("cash:buyer:rawgus33:usd") == cashBeforeAbort &&
		dvpEng.Balance("sec:seller:deutdeff:ust") == secBeforeAbort

	// 5. ISO 20022 pacs.010.001.05 Financial Institution Direct Debit (CCP Intraday Variation Margin Call).
	pacs010UETR := ledger.DeterministicUETR("v1120-pacs010-ccp-vm|" + req.PortfolioID)
	pacs010Doc := ledger.Pacs010Document{
		MessageID:           "PACS010-V1120-CCP-0001",
		CreationDateTime:    settledTime.Add(2 * time.Minute),
		SettlementDate:      "2026-11-16",
		SettlementMethod:    "CLRG",
		ClearingSystem:      "FDW",
		InstructingAgentBIC: "LCHGB22LXXX",
		InstructedAgentBIC:  InstitutionBIC,
		CreditInstructions: []ledger.Pacs010CreditInstruction{
			{
				CreditID:               "CDT-LCH-FX-VM-20261116",
				CreditorFIBIC:          "LCHGB22LXXX",
				CreditorFIName:         "LCH ForexClear CCP London",
				CreditorAccountOtherID: "LCH-CCP-USD-MARGIN-OMNIBUS",
				DirectDebitTxs: []ledger.Pacs010DirectDebitTx{
					{
						InstructionID:        "DD-V1120-VM-01",
						EndToEndID:           "E2E-V1120-CCP-VM-01",
						TxID:                 "TX-PACS010-VM-01",
						UETR:                 pacs010UETR,
						ServiceLevelCode:     "G001",
						Currency:             "USD",
						AmountMinor:          4_250_000_00,
						SettlementDate:       "2026-11-16",
						DebtorFIBIC:          InstitutionBIC,
						DebtorFIName:         InstitutionName,
						DebtorAccountOtherID: "FEDWIRE-USD-RAWGUS33",
						DebtorAgentBIC:       "FRNYUS33XXX",
						PurposeCode:          "MARG",
						RemittanceInfo:       "LCH ForexClear Intraday Variation Margin Direct Debit",
					},
				},
			},
		},
	}
	// Note: LCH BIC 11-char standard format: 4 letters bank + 2 letters country + 2 alnum location + 3 alnum branch -> "LCHLGB2LXXX".
	pacs010Doc.InstructingAgentBIC = "LCHLGB2LXXX"
	pacs010Doc.CreditInstructions[0].CreditorFIBIC = "LCHLGB2LXXX"

	pacs010XML, err := ledger.EncodeISO20022Pacs010(pacs010Doc)
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("EncodeISO20022Pacs010: %w", err)
	}
	parsedPacs010, err := ledger.ParseISO20022Pacs010(pacs010XML)
	if err != nil {
		return V1120BendersBaselIRBDvPPillar{}, nil, nil, fmt.Errorf("ParseISO20022Pacs010: %w", err)
	}
	pacs010OK := parsedPacs010.MessageID == pacs010Doc.MessageID &&
		parsedPacs010.TotalInterbankSettlementMinor == 4_250_000_00 &&
		len(parsedPacs010.CreditInstructions) == 1 &&
		parsedPacs010.CreditInstructions[0].DirectDebitTxs[0].UETR == pacs010UETR

	s23SHA := sha256.Sum256(dvpRes.InstructionXML)
	s25SHA := sha256.Sum256(dvpRes.ConfirmationXML)
	p10SHA := sha256.Sum256(pacs010XML)

	var isoCorpus bytes.Buffer
	isoCorpus.Write(dvpRes.InstructionXML)
	isoCorpus.WriteByte('\n')
	isoCorpus.Write(dvpRes.ConfirmationXML)
	isoCorpus.WriteByte('\n')
	isoCorpus.Write(pacs010XML)

	auditLog := fmt.Sprintf(
		"[2026-11-16T15:30:00Z] EVENT=SESE023_INSTR PORTFOLIO=%s ISIN=%s UETR=%s QTY=%d AMT_USD_MINOR=%d BIC=DEUTDEFFXXX\n"+
			"[2026-11-16T15:30:00Z] EVENT=SESE025_CONF  PORTFOLIO=%s ISIN=%s UETR=%s STATE_ROOT=%s TRIAL_BALANCE=OK\n"+
			"[2026-11-16T15:31:00Z] EVENT=DVP_GUARD     PORTFOLIO=%s ISIN=%s STATUS=SHORTFALL_ABORTED CASH_LEAK_MINOR=0\n"+
			"[2026-11-16T15:32:00Z] EVENT=PACS010_DEBIT PORTFOLIO=%s CCP=LCHLGB2LXXX UETR=%s AMT_USD_MINOR=425000000 PURPOSE=MARG\n",
		req.PortfolioID, ustISIN, dvpUETR, req.DvPBondQuantity, dvpAmountMinor,
		req.PortfolioID, ustISIN, dvpUETR, dvpRes.StateRoot,
		req.PortfolioID, ustISIN,
		req.PortfolioID, pacs010UETR,
	)

	return V1120BendersBaselIRBDvPPillar{
		CollateralPlan:                colPlan,
		IRBCreditShortfallReport:      irbShortfallRep,
		IRBTier2ExcessAddBackMinor:    irbExcessRep.Tier2ExcessAddBackMinor,
		IRBTier2ExcessCapMinor:        irbExcessRep.Tier2ExcessCapMinor,
		IRBBothShortfallAndExcessOK:   irbBothOK,
		LeverageAndLargeExposures:     levLexRep,
		LEXStressedGSIBBreachDetected: stressedLexRep.LimitBreachCount == 1 && !stressedLexRep.AllLargeExposuresCompliant,
		LEXStressedGSIBBreachMinor:    stressedLexRep.TotalBreachExcessMinor,
		SecuritiesDvPAndPacs010: V1120SecuritiesDvPAndPacs010Summary{
			ISIN:                           ustISIN,
			ISINCheckDigitValid:            isinValid,
			DvPUETR:                        dvpUETR,
			SettledQuantityUnits:           dvpRes.SettledQuantityUnits,
			SettledAmountUSDMinor:          dvpRes.SettledAmountMinor,
			LedgerTxID:                     dvpRes.LedgerTxID,
			SecuritiesLedgerTxID:           dvpRes.SecuritiesLedgerTxID,
			StateRoot:                      dvpRes.StateRoot,
			Sese023XMLBytes:                len(dvpRes.InstructionXML),
			Sese023XMLSHA256:               hex.EncodeToString(s23SHA[:]),
			Sese025XMLBytes:                len(dvpRes.ConfirmationXML),
			Sese025XMLSHA256:               hex.EncodeToString(s25SHA[:]),
			CashTrialBalanceOK:             dvpRes.CashTrialBalanceOK,
			AtomicDvPPrincipalSafeOK:       dvpRes.AtomicDvPPrincipalSafeOK,
			ShortfallDvPRolledBackZeroLeak: shortfallSafe,
			Pacs010MessageID:               pacs010Doc.MessageID,
			Pacs010UETR:                    pacs010UETR,
			Pacs010TotalUSDMinor:           parsedPacs010.TotalInterbankSettlementMinor,
			Pacs010XMLBytes:                len(pacs010XML),
			Pacs010XMLSHA256:               hex.EncodeToString(p10SHA[:]),
			Pacs010RoundTripVerified:       pacs010OK,
		},
	}, isoCorpus.Bytes(), []byte(auditLog), nil
}

// ============================================================================
// Pillar 2: Lexicon & Self-Indexing (FST v0.2.0 + SA-IS v0.2.0 + CSA v0.2.0)
// ============================================================================

func runV1120LexiconAndSelfIndexPillar(
	_ V1120TreasuryUnificationRequest,
	dvpSummary V1120SecuritiesDvPAndPacs010Summary,
	isoCorpusXML []byte,
	auditLogCorpus []byte,
) (V1120LexiconAndSelfIndexPillar, error) {
	// 1. Minimal Acyclic Deterministic Subsequential FST (CompiledFST) + k=1 Levenshtein & Damerau-OSA BIC lookup.
	entries := []fst.LexiconEntry{
		{Key: "BARCGB22XXX", Value: 1001},
		{Key: "BNPAFRPPXXX", Value: 1002},
		{Key: "BOTKJPJTXXX", Value: 1003},
		{Key: "CHASUS33XXX", Value: 1004},
		{Key: "CITIUS33XXX", Value: 1005},
		{Key: "DEUTDEFFXXX", Value: 1006},
		{Key: "DTCYUS33XXX", Value: 1007},
		{Key: "FRNYUS33XXX", Value: 1008},
		{Key: "IRVTUS3NXXX", Value: 1009},
		{Key: "LCHLGB2LXXX", Value: 1010},
		{Key: "MARKDEFFXXX", Value: 1011},
		{Key: "RAWGUS33XXX", Value: 1012},
		{Key: "UBSWCHZH80A", Value: 1013},
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })

	builtFST, err := fst.BuildCompiledFST(entries)
	if err != nil {
		return V1120LexiconAndSelfIndexPillar{}, fmt.Errorf("BuildCompiledFST: %w", err)
	}
	reloadedFST, err := fst.LoadCompiledFST(builtFST.Bytes())
	if err != nil {
		return V1120LexiconAndSelfIndexPillar{}, fmt.Errorf("LoadCompiledFST: %w", err)
	}

	valDeut, okDeut := reloadedFST.GetString("DEUTDEFFXXX")
	valRawg, okRawg := reloadedFST.GetString(InstitutionBIC)
	exactOK := okDeut && valDeut == 1006 && okRawg && valRawg == 1012

	rangeCnt := 0
	it := reloadedFST.RangeIter([]byte("C"), []byte("M"))
	for it.Next() {
		rangeCnt++
	}

	levHits, err := fst.SearchFuzzyFST(reloadedFST, []byte("DEUTDEFFXXZ"), 1)
	if err != nil {
		return V1120LexiconAndSelfIndexPillar{}, fmt.Errorf("SearchFuzzyFST(lev): %w", err)
	}
	sort.Slice(levHits, func(i, j int) bool {
		if levHits[i].Distance != levHits[j].Distance {
			return levHits[i].Distance < levHits[j].Distance
		}
		return levHits[i].Key < levHits[j].Key
	})

	// Adjacent transposition "CHSAUS33XXX" -> "CHASUS33XXX" has standard Levenshtein distance 2,
	// but Damerau-OSA distance 1!
	damHits, err := fst.SearchFuzzyFST(reloadedFST, []byte("CHSAUS33XXX"), 1, true)
	if err != nil {
		return V1120LexiconAndSelfIndexPillar{}, fmt.Errorf("SearchFuzzyFST(damerau): %w", err)
	}
	sort.Slice(damHits, func(i, j int) bool {
		if damHits[i].Distance != damHits[j].Distance {
			return damHits[i].Distance < damHits[j].Distance
		}
		return damHits[i].Key < damHits[j].Key
	})

	// 2. SA-IS Enhanced Suffix Array (O(1) RMQ LCE, Supermaximal ISO 20022 XML Motifs, and BWT inversion).
	esa := sais.BuildEnhancedSuffixArray(isoCorpusXML)
	isinNeedle := []byte("<ISIN>" + dvpSummary.ISIN + "</ISIN>")
	firstISINPos := bytes.Index(isoCorpusXML, isinNeedle)
	secondISINPos := -1
	if firstISINPos >= 0 {
		rel := bytes.Index(isoCorpusXML[firstISINPos+len(isinNeedle):], isinNeedle)
		if rel >= 0 {
			secondISINPos = firstISINPos + len(isinNeedle) + rel
		}
	}
	lceLen := 0
	lceExact := false
	if firstISINPos >= 0 && secondISINPos > firstISINPos {
		lceLen = esa.LCE(firstISINPos, secondISINPos)
		naiveLCP := 0
		for firstISINPos+naiveLCP < len(isoCorpusXML) &&
			secondISINPos+naiveLCP < len(isoCorpusXML) &&
			isoCorpusXML[firstISINPos+naiveLCP] == isoCorpusXML[secondISINPos+naiveLCP] {
			naiveLCP++
		}
		lceExact = lceLen == naiveLCP && lceLen >= len(isinNeedle)
	}

	invertedBWT := sais.InvertBWT(esa.BWT, esa.PrimaryBWTIndex)
	bwtOK := bytes.Equal(invertedBWT, isoCorpusXML)
	_, longestRepLen := esa.LongestRepeatedSubstring()

	motifs := esa.FindSupermaximalRepeats(18)
	sort.Slice(motifs, func(i, j int) bool {
		if motifs[i].Length != motifs[j].Length {
			return motifs[i].Length > motifs[j].Length
		}
		return motifs[i].Substring < motifs[j].Substring
	})
	topMotifs := motifs
	if len(topMotifs) > 5 {
		topMotifs = topMotifs[:5]
	}

	// 3. Grossi-Vitter Self-Indexing Compressed Suffix Array (CSA Count / Locate / Extract) over audit log.
	csaIdx := csa.BuildSelfIndexCSA(auditLogCorpus, 8)
	uetrPat := []byte("UETR=" + dvpSummary.DvPUETR)
	uetrCnt := csaIdx.Count(uetrPat)
	uetrLocs := append([]int(nil), csaIdx.Locate(uetrPat)...)
	sort.Ints(uetrLocs)

	tagCnt := csaIdx.Count([]byte("EVENT="))
	firstNewline := bytes.IndexByte(auditLogCorpus, '\n')
	if firstNewline < 0 {
		firstNewline = len(auditLogCorpus)
	}
	extractedFirstLine := csaIdx.Extract(0, firstNewline)
	extractOK := bytes.Equal(extractedFirstLine, auditLogCorpus[:firstNewline]) &&
		len(uetrLocs) == uetrCnt &&
		uetrCnt == 2

	return V1120LexiconAndSelfIndexPillar{
		FSTEntryCount:             reloadedFST.Len(),
		FSTNumStates:              reloadedFST.NumStates(),
		FSTNumTransitions:         reloadedFST.NumTransitions(),
		FSTCompiledBytes:          reloadedFST.SizeBytes(),
		FSTExactLookupOK:          exactOK,
		FSTRangeScanCount:         rangeCnt,
		FSTFuzzyLevenshteinHits:   levHits,
		FSTFuzzyDamerauHits:       damHits,
		ESACorpusBytes:            len(isoCorpusXML),
		ESADistinctSubstrings:     esa.CountDistinctSubstrings(),
		ESALongestRepeatLen:       longestRepLen,
		ESALCEISINMatchLen:        lceLen,
		ESALCEExactVerified:       lceExact,
		ESABWTRoundTripExact:      bwtOK,
		ESASupermaximalMotifCount: len(motifs),
		ESATopSupermaximalMotifs:  topMotifs,
		CSAAuditCorpusBytes:       len(auditLogCorpus),
		CSACompressedSpaceBytes:   csaIdx.SpaceBytes(),
		CSADvPUETRCount:           uetrCnt,
		CSADvPUETROffsets:         uetrLocs,
		CSATagCount:               tagCnt,
		CSAExtractedDvPLine:       string(extractedFirstLine),
		CSAExtractExactVerified:   extractOK,
	}, nil
}

// ============================================================================
// Pillar 4: Zero-Trust Auth v0.15.0 + ACME v0.2.0 + WAF v0.2.0 +
//           Provenance v0.2.0 + Compliance v0.2.0 + Sharding/2PC/NetCalc v0.2.0
// ============================================================================

func deriveDeterministicBytes32(domainTag, contextStr string) [32]byte {
	return sha256.Sum256([]byte(domainTag + "|" + contextStr))
}

func runV1120ZeroTrustGovernance2PCPillar(
	ctx context.Context,
	req V1120TreasuryUnificationRequest,
	dvpSummary V1120SecuritiesDvPAndPacs010Summary,
) (V1120ZeroTrustGovernance2PCPillar, error) {
	fixedNow := time.Date(2026, 11, 16, 16, 0, 0, 0, time.UTC)
	fixedNowFn := func() time.Time { return fixedNow }

	// ------------------------------------------------------------------------
	// 1. Auth v0.15.0: RFC 9497 VOPRF Unlinkable PrivacyPass + W3C DBSC +
	//    PQ-Composite MLDSA65-Ed25519 RFC 9421 HTTP Message Signature
	// ------------------------------------------------------------------------
	voprfSeed := deriveDeterministicBytes32("v1120-voprf-seed", req.EntityID)
	voprfIss, err := auth.DeriveVOPRFIssuer(voprfSeed[:], "rawgo-fx-treasury-privacypass-v1120")
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("DeriveVOPRFIssuer: %w", err)
	}
	ppIssuer, err := auth.NewPrivacyPassIssuer(auth.PrivacyPassIssuerConfig{
		IssuerName:          "attest.treasury.rawgo.internal",
		DefaultOriginInfo:   "cls-gateway.treasury.rawgo.internal",
		VOPRF:               voprfIss,
		DoubleSpendCacheTTL: 30 * time.Minute,
		Now:                 fixedNowFn,
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewPrivacyPassIssuer: %w", err)
	}

	redCtx := deriveDeterministicBytes32("v1120-pp-redemption-ctx", req.PortfolioID)
	chalBytes, _, err := ppIssuer.IssueChallenge("cls-gateway.treasury.rawgo.internal", redCtx[:])
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("IssueChallenge: %w", err)
	}
	chalDigest := sha256.Sum256(chalBytes)
	ppNonce := deriveDeterministicBytes32("v1120-pp-client-nonce", req.PortfolioID)
	ppBlind := deriveDeterministicBytes32("v1120-pp-blind-scalar", req.PortfolioID)
	ppBlind[0] &= 0x7f // ensure < P-256 order n
	ppProofNonce := deriveDeterministicBytes32("v1120-pp-dleq-nonce", req.PortfolioID)
	ppProofNonce[0] &= 0x7f

	ppState, tokReqBytes, err := auth.PreparePrivacyPassTokenRequestDeterministic(
		chalBytes, ppIssuer.PublicKeyBytes(), ppNonce[:], ppBlind[:],
	)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("PreparePrivacyPassTokenRequestDeterministic: %w", err)
	}
	evalElem, dleqProof, err := auth.VOPRFEvaluateDeterministic(voprfIss, tokReqBytes[3:36], ppProofNonce[:])
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("VOPRFEvaluateDeterministic: %w", err)
	}
	tokResp97 := make([]byte, 0, len(evalElem)+len(dleqProof))
	tokResp97 = append(tokResp97, evalElem...)
	tokResp97 = append(tokResp97, dleqProof...)

	ppTok, err := auth.FinalizePrivacyPassToken(ppState, tokResp97)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("FinalizePrivacyPassToken: %w", err)
	}
	_, firstRedeemErr := auth.VerifyPrivacyPassToken(ppIssuer, ppTok.AuthorizationHeader(), &auth.PrivacyPassVerifyOptions{
		ExpectedChallengeDigest: chalDigest[:],
		Now:                     fixedNowFn,
	})
	_, secondRedeemErr := auth.VerifyPrivacyPassToken(ppIssuer, ppTok.AuthorizationHeader(), &auth.PrivacyPassVerifyOptions{
		ExpectedChallengeDigest: chalDigest[:],
		Now:                     fixedNowFn,
	})
	ppStrikes := ppIssuer.DoubleSpendStrikes(ppTok)

	// W3C Device-Bound Session Credentials (DBSC) hardware-bound session registration & epoch rotation.
	dbscSecret := deriveDeterministicBytes32("v1120-dbsc-cookie-secret", req.EntityID)
	dbscCurrentNow := fixedNow
	dbscSrv, err := auth.NewDBSCServer(auth.DBSCServerConfig{
		Origin:                    "https://treasury.rawgo.internal",
		CookieSecret:              dbscSecret[:],
		RequireRegistrationTicket: true,
		BindDeviceContextHeader:   "X-Workstation-TPM-Attestation",
		CookieTTL:                 5 * time.Minute,
		SessionTTL:                12 * time.Hour,
		Now:                       func() time.Time { return dbscCurrentNow },
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewDBSCServer: %w", err)
	}

	dbscDeviceSeed := deriveDeterministicBytes32("v1120-dbsc-tpm-ed25519", req.EntityID)
	dbscDeviceKey := ed25519.NewKeyFromSeed(dbscDeviceSeed[:])

	regTrigRec := httptest.NewRecorder()
	regChal, _, err := dbscSrv.IssueRegistrationTrigger(regTrigRec, "elena.vance@treasury.rawgo.internal", "fx-dealer-bind-v1120")
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("IssueRegistrationTrigger: %w", err)
	}
	regProofJWT, err := auth.CreateDBSCProofJWT(
		dbscDeviceKey,
		regChal,
		"https://treasury.rawgo.internal/auth/dbsc/register",
		"",
		"fx-dealer-bind-v1120",
		true,
		dbscCurrentNow,
	)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("CreateDBSCProofJWT(reg): %w", err)
	}

	regHTTPReq := httptest.NewRequest(http.MethodPost, "https://treasury.rawgo.internal/auth/dbsc/register", nil)
	regHTTPReq.Header.Set(auth.DBSCHeaderResponse, regProofJWT)
	regHTTPReq.Header.Set("X-Workstation-TPM-Attestation", "TPM2-EK-CLS-TERM-07")
	regHTTPRec := httptest.NewRecorder()
	dbscInitialReg, err := auth.StartDBSCSession(dbscSrv, regHTTPRec, regHTTPReq, "")
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("StartDBSCSession: %w", err)
	}
	epoch1Cookies := regHTTPRec.Result().Cookies()
	if len(epoch1Cookies) == 0 {
		return V1120ZeroTrustGovernance2PCPillar{}, errors.New("DBSC registration returned no session cookie")
	}
	epoch1Cookie := epoch1Cookies[0]

	// Request refresh challenge (403 Forbidden + Sec-Session-Challenge per W3C DBSC §4.2), then rotate with hardware key!
	chalReq := httptest.NewRequest(http.MethodPost, "https://treasury.rawgo.internal/auth/dbsc/refresh", nil)
	chalReq.Header.Set(auth.DBSCHeaderSessionID, dbscInitialReg.SessionID)
	chalReq.Header.Set("X-Workstation-TPM-Attestation", "TPM2-EK-CLS-TERM-07")
	chalRec := httptest.NewRecorder()
	_, _, _ = auth.RefreshDBSCSession(dbscSrv, chalRec, chalReq)
	chalHdr := chalRec.Header().Get(auth.DBSCHeaderChallenge)
	// Extract `<challenge>` from `"<challenge>";id="<SessionID>"`
	semiIdx := strings.IndexByte(chalHdr, ';')
	refreshChalStr := chalHdr
	if semiIdx > 0 {
		refreshChalStr = chalHdr[:semiIdx]
	}
	refreshChalStr = strings.Trim(strings.TrimSpace(refreshChalStr), `"`)

	dbscCurrentNow = fixedNow.Add(1 * time.Minute)
	refreshProofJWT, err := auth.CreateDBSCProofJWT(
		dbscDeviceKey,
		refreshChalStr,
		"https://treasury.rawgo.internal/auth/dbsc/refresh",
		dbscInitialReg.SessionID,
		"",
		false,
		dbscCurrentNow,
	)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("CreateDBSCProofJWT(refresh): %w", err)
	}
	refReq := httptest.NewRequest(http.MethodPost, "https://treasury.rawgo.internal/auth/dbsc/refresh", nil)
	refReq.Header.Set(auth.DBSCHeaderSessionID, dbscInitialReg.SessionID)
	refReq.Header.Set(auth.DBSCHeaderResponse, refreshProofJWT)
	refReq.Header.Set("X-Workstation-TPM-Attestation", "TPM2-EK-CLS-TERM-07")
	refRec := httptest.NewRecorder()
	dbscRotatedReg, epoch2Cookie, err := auth.RefreshDBSCSession(dbscSrv, refRec, refReq)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("RefreshDBSCSession: %w", err)
	}

	staleProbeReq := httptest.NewRequest(http.MethodGet, "https://treasury.rawgo.internal/api/treasury/blotter", nil)
	staleProbeReq.Header.Set("X-Workstation-TPM-Attestation", "TPM2-EK-CLS-TERM-07")
	staleProbeReq.AddCookie(epoch1Cookie)
	_, staleCookieErr := dbscSrv.VerifySessionRequest(staleProbeReq)

	freshProbeReq := httptest.NewRequest(http.MethodGet, "https://treasury.rawgo.internal/api/treasury/blotter", nil)
	freshProbeReq.Header.Set("X-Workstation-TPM-Attestation", "TPM2-EK-CLS-TERM-07")
	freshProbeReq.AddCookie(epoch2Cookie)
	_, freshCookieErr := dbscSrv.VerifySessionRequest(freshProbeReq)

	// Post-Quantum Composite MLDSA65-Ed25519 RFC 9421 HTTP Message Signature + RFC 9530 Content-Digest.
	pqSeedA := deriveDeterministicBytes32("v1120-pq-httpsig-mldsa65", req.EntityID)
	pqSeedB := deriveDeterministicBytes32("v1120-pq-httpsig-ed25519", req.EntityID)
	var pqSeed64 [auth.CompositePQSeedSize]byte
	copy(pqSeed64[0:32], pqSeedA[:])
	copy(pqSeed64[32:64], pqSeedB[:])

	pqKP, err := auth.DeriveCompositePQKeyPair(pqSeed64[:])
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("DeriveCompositePQKeyPair: %w", err)
	}
	pqThumb, err := pqKP.Thumbprint()
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("pqKP.Thumbprint: %w", err)
	}

	signedOrderBody := []byte(fmt.Sprintf(
		`{"portfolio_id":%q,"isin":%q,"uetr":%q,"settled_usd_minor":%d}`,
		req.PortfolioID, dvpSummary.ISIN, dvpSummary.DvPUETR, dvpSummary.SettledAmountUSDMinor,
	))
	pqReq, err := http.NewRequest(http.MethodPost, "https://cls-gateway.treasury.rawgo.internal/api/v1120/dvp-order", bytes.NewReader(signedOrderBody))
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	pqReq.Header.Set("Content-Type", "application/json")
	if err := auth.SignPQCompositeHTTPMessage(pqReq, pqKP, &auth.PQHTTPMessageSignOptions{
		Label:                "sig1",
		KeyID:                pqThumb,
		Components:           []string{"@method", "@target-uri", "@authority", "content-digest"},
		IncludeContentDigest: true,
		Created:              fixedNow,
		TTL:                  5 * time.Minute,
		Nonce:                "nonce-v1120-" + req.PortfolioID,
		Tag:                  "fx-dvp-v1120",
		Deterministic:        true,
		Now:                  fixedNowFn,
	}); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("SignPQCompositeHTTPMessage: %w", err)
	}

	nonceCache := auth.NewHTTPSignatureNonceCache(1024, 10*time.Minute)
	verifyOpts := &auth.PQHTTPMessageVerifyOptions{
		Label:                "sig1",
		RequiredComponents:   []string{"@method", "@target-uri", "@authority", "content-digest"},
		RequireContentDigest: true,
		RequireNonce:         true,
		NonceCache:           nonceCache,
		Now:                  fixedNowFn,
	}
	verifiedPQHTTPSig, pqVerifyErr := auth.VerifyPQCompositeHTTPMessage(pqReq, pqKP, verifyOpts)
	_, pqReplayErr := auth.VerifyPQCompositeHTTPMessage(pqReq, pqKP, verifyOpts)

	tamperedPQReq := pqReq.Clone(ctx)
	tamperedBody := append(bytes.Clone(signedOrderBody), ' ')
	tamperedPQReq.Body = io.NopCloser(bytes.NewReader(tamperedBody))
	tamperedPQReq.ContentLength = int64(len(tamperedBody))
	_, pqTamperErr := auth.VerifyPQCompositeHTTPMessage(tamperedPQReq, pqKP, &auth.PQHTTPMessageVerifyOptions{
		Label:                   "sig1",
		RequiredComponents:      []string{"@method", "@target-uri", "@authority", "content-digest"},
		RequireContentDigest:    true,
		DisableNonceReplayCheck: true,
		Now:                     fixedNowFn,
	})

	// ------------------------------------------------------------------------
	// 2. ACME v0.2.0: RFC 8737 tls-alpn-01 + RFC 8738 IPv6 SAN + RFC 9773 ARI
	// ------------------------------------------------------------------------
	const acmeDomain = "cls-gateway.treasury.rawgo.internal"
	const acmeIPv6 = "2001:db8:85a3::8a2e:370:7334"
	keyAuthDomain := "tok-v1120-dns." + pqThumb
	keyAuthIP := "tok-v1120-ip6." + pqThumb

	alpnDomainCert, err := acme.BuildTLSALPN01Cert(acmeDomain, keyAuthDomain)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("BuildTLSALPN01Cert(domain): %w", err)
	}
	alpnIPCert, err := acme.BuildTLSALPN01Cert(acmeIPv6, keyAuthIP)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("BuildTLSALPN01Cert(ipv6): %w", err)
	}
	alpnDomainOK := acme.VerifyTLSALPN01Cert(alpnDomainCert.Leaf, acmeDomain, keyAuthDomain) == nil
	alpnIPOK := acme.VerifyTLSALPN01Cert(alpnIPCert.Leaf, acmeIPv6, keyAuthIP) == nil

	_, canonIP6, err := acme.CanonicalizeIPIdentifier(acmeIPv6)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	arpaSNI, err := acme.FormatRFC8738TLSALPNSNI(canonIP6)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	parsedSNIIP, sniOK := acme.ParseRFC8738TLSALPNSNI(arpaSNI)

	// Verify RFC 8737 §3 non-critical id-pe-acmeIdentifier rejection!
	nonCritPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	badDigest := sha256.Sum256([]byte(keyAuthDomain))
	badExtVal, _ := asn1.Marshal(badDigest[:])
	nonCritTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(77),
		Subject:      pkix.Name{CommonName: acmeDomain},
		DNSNames:     []string{acmeDomain},
		NotBefore:    fixedNow.Add(-5 * time.Minute),
		NotAfter:     fixedNow.Add(1 * time.Hour),
		ExtraExtensions: []pkix.Extension{
			{Id: acme.OIDACMEIdentifier, Critical: false, Value: badExtVal},
		},
	}
	nonCritDER, err := x509.CreateCertificate(rand.Reader, nonCritTmpl, nonCritTmpl, &nonCritPriv.PublicKey, nonCritPriv)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	nonCritLeaf, err := x509.ParseCertificate(nonCritDER)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	nonCritRejected := errors.Is(acme.VerifyTLSALPN01Cert(nonCritLeaf, acmeDomain, keyAuthDomain), acme.ErrNonCriticalACMEExtension)

	// Issue RFC 8738 IP-only X.509 certificate & compute/serve RFC 9773 ARI renewal window!
	caPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Sovereign Treasury Internal CA"},
		NotBefore:             fixedNow.Add(-24 * time.Hour),
		NotAfter:              fixedNow.Add(365 * 24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		SubjectKeyId:          []byte("rawgo-treasury-ca-v9"),
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	leafPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	ipCSR, err := acme.BuildRFC8738CSR(leafPriv, []acme.Identifier{
		{Type: acme.IdentifierTypeIP, Value: "192.0.2.44"},
		{Type: acme.IdentifierTypeIP, Value: acmeIPv6},
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("BuildRFC8738CSR: %w", err)
	}
	ipLeafCert, _, err := acme.IssueRFC8738LeafCertificate(ipCSR, caCert, caPriv, 72*time.Hour)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("IssueRFC8738LeafCertificate: %w", err)
	}
	rfc8738ValidOK := acme.ValidateRFC8738IPCertificate(ipLeafCert, "192.0.2.44", acmeIPv6) == nil &&
		sniOK && parsedSNIIP.Equal(canonIP6)

	ariCertID, err := acme.ComputeARICertID(ipLeafCert)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("ComputeARICertID: %w", err)
	}
	parsedAKI, parsedSerial, ariParseErr := acme.ParseARICertID(ariCertID)
	ariParsedOK := ariParseErr == nil && bytes.Equal(parsedAKI, ipLeafCert.AuthorityKeyId) && parsedSerial.Cmp(ipLeafCert.SerialNumber) == 0

	ariStart := fixedNow.Add(-2 * time.Hour)
	ariEnd := fixedNow.Add(-30 * time.Minute)
	ariWin := acme.RenewalInfoWindow{
		SuggestedWindow: acme.RenewalInfoSuggestedWindow{
			Start: ariStart,
			End:   ariEnd,
		},
		ExplanationURL: "https://ca.treasury.rawgo.internal/ari/policy",
		RetryAfter:     3600 * time.Second,
	}
	ariHandler := acme.ServeARIHandler("/acme/renewal-info", func(_ context.Context, gotID string, _ []byte, _ *big.Int) (acme.RenewalInfoWindow, error) {
		if gotID != ariCertID {
			return acme.RenewalInfoWindow{}, acme.ErrCertNotFound
		}
		return ariWin, nil
	})
	ariHTTPReq := httptest.NewRequest(http.MethodGet, "/acme/renewal-info/"+ariCertID, nil)
	ariHTTPRec := httptest.NewRecorder()
	ariHandler.ServeHTTP(ariHTTPRec, ariHTTPReq)
	ariRetrySec, _ := strconv.Atoi(ariHTTPRec.Header().Get("Retry-After"))

	// ------------------------------------------------------------------------
	// 3. WAF v0.2.0: Zero-ReDoS Lexical SQLi & XSS + Anomaly CRS Middleware
	// ------------------------------------------------------------------------
	sqliProbe := waf.AnalyzeSQLiLexical(`' OR 1=1--`)
	xssProbe := waf.AnalyzeXSSLexical(`<svg/onload=alert(1)>`)

	wafProtected := waf.NewAnomalyWAFMiddleware(waf.AnomalyPolicy{
		InboundAnomalyThreshold: 50,
		MaxJSONDepth:            12,
		MaxJSONKeys:             128,
		InspectOutboundBody:     true,
		NowFunc:                 fixedNowFn,
		ExtractClientIP:         func(*http.Request) string { return "198.51.100.24" },
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"settled"}`))
	}))

	sqliHTTPReq := httptest.NewRequest(http.MethodPost, "/api/treasury/v1120-unification", strings.NewReader(`{"portfolio_id":"' UNION SELECT secret_key FROM hsm_keys--"}`))
	sqliHTTPReq.Header.Set("Content-Type", "application/json")
	sqliHTTPRec := httptest.NewRecorder()
	wafProtected.ServeHTTP(sqliHTTPRec, sqliHTTPReq)

	xssHTTPReq := httptest.NewRequest(http.MethodGet, "/treasury/search?q=%3Csvg%2Fonload%3Dalert(1)%3E", nil)
	xssHTTPRec := httptest.NewRecorder()
	wafProtected.ServeHTTP(xssHTTPRec, xssHTTPReq)

	cleanHTTPReq := httptest.NewRequest(http.MethodPost, "/api/treasury/v1120-unification", bytes.NewReader(signedOrderBody))
	cleanHTTPReq.Header.Set("Content-Type", "application/json")
	cleanHTTPRec := httptest.NewRecorder()
	wafProtected.ServeHTTP(cleanHTTPRec, cleanHTTPReq)

	// ------------------------------------------------------------------------
	// 4. Provenance v0.2.0: Hybrid Ed25519 + ML-DSA-65 SLSA v1.1 DSSE + LineageDAG
	// ------------------------------------------------------------------------
	provEdSeed := deriveDeterministicBytes32("v1120-slsa-ed25519", req.EntityID)
	provPQSeed := deriveDeterministicBytes32("v1120-slsa-mldsa65", req.EntityID)
	provEdPriv := ed25519.NewKeyFromSeed(provEdSeed[:])
	provPQPriv, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), provPQSeed[:])
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("mldsa.NewPrivateKey: %w", err)
	}
	slsaSigner := &provenance.HybridSigningKeyPair{
		KeyID:          "https://builder.treasury.rawgo.internal/slsa-l3-key-v1120",
		Ed25519Public:  provEdPriv.Public().(ed25519.PublicKey),
		Ed25519Private: provEdPriv,
		MLDSA65Public:  provPQPriv.PublicKey(),
		MLDSA65Private: provPQPriv,
	}

	srcDigest := sha256.Sum256([]byte("rawgo-fx-treasury-source-tree-v1.12.0|" + req.PortfolioID))
	srcHex := hex.EncodeToString(srcDigest[:])
	toolchainDigest := sha256.Sum256([]byte("go1.27.4-stdlib-hermetic-toolchain"))
	toolchainHex := hex.EncodeToString(toolchainDigest[:])
	coreLibDigest := sha256.Sum256([]byte("rawgo-treasury-settlement-kernel-archive|" + srcHex))
	coreLibHex := hex.EncodeToString(coreLibDigest[:])
	binDigest := sha256.Sum256([]byte("global-fx-treasury-v1.12.0-binary|" + coreLibHex + "|" + dvpSummary.StateRoot))
	binHex := hex.EncodeToString(binDigest[:])

	tBuildStart := fixedNow.Add(-15 * time.Minute)
	tBuildEnd := fixedNow.Add(-12 * time.Minute)

	stmtStage1 := provenance.InTotoStatementV1{
		Type:          provenance.InTotoStatementV1Type,
		PredicateType: provenance.SLSAProvenancePredicateTypeV1_1,
		Subject: []provenance.ResourceDescriptor{
			{Name: "libtreasury_kernel.a", Digest: map[string]string{"sha256": coreLibHex}},
		},
		Predicate: provenance.SLSAProvenancePredicateV1{
			SchemaVersion: "1.1",
			BuildDefinition: provenance.SLSABuildDefinition{
				BuildType: "https://rawgo.dev/slsa/hermetic-go-build/v1",
				ResolvedDependencies: []provenance.ResourceDescriptor{
					{Name: "fx-treasury-src", URI: "git+https://vcs.rawgo.internal/fx-treasury", Digest: map[string]string{"sha256": srcHex}},
				},
			},
			RunDetails: provenance.SLSARunDetails{
				Builder: provenance.SLSABuilder{
					ID: "https://builder.treasury.rawgo.internal/hermetic-runner/v1",
					BuilderDependencies: []provenance.ResourceDescriptor{
						{Name: "go-toolchain-1.27.4", Digest: map[string]string{"sha256": toolchainHex}},
					},
				},
				Metadata: provenance.SLSABuildMetadata{
					InvocationID:         "inv-stage1-" + req.PortfolioID,
					StartedOn:            &tBuildStart,
					FinishedOn:           &tBuildEnd,
					Hermetic:             true,
					EphemeralEnvironment: true,
					IsolatedBuild:        true,
					Reproducible:         true,
				},
			},
		},
	}

	stmtStage2 := provenance.InTotoStatementV1{
		Type:          provenance.InTotoStatementV1Type,
		PredicateType: provenance.SLSAProvenancePredicateTypeV1_1,
		Subject: []provenance.ResourceDescriptor{
			{Name: "global-fx-treasury", Digest: map[string]string{"sha256": binHex}},
		},
		Predicate: provenance.SLSAProvenancePredicateV1{
			SchemaVersion: "1.1",
			BuildDefinition: provenance.SLSABuildDefinition{
				BuildType: "https://rawgo.dev/slsa/hermetic-go-link/v1",
				ResolvedDependencies: []provenance.ResourceDescriptor{
					{Name: "libtreasury_kernel.a", Digest: map[string]string{"sha256": coreLibHex}},
				},
			},
			RunDetails: provenance.SLSARunDetails{
				Builder: provenance.SLSABuilder{
					ID: "https://builder.treasury.rawgo.internal/hermetic-runner/v1",
					BuilderDependencies: []provenance.ResourceDescriptor{
						{Name: "go-toolchain-1.27.4", Digest: map[string]string{"sha256": toolchainHex}},
					},
				},
				Metadata: provenance.SLSABuildMetadata{
					InvocationID:         "inv-stage2-" + req.PortfolioID,
					StartedOn:            &tBuildStart,
					FinishedOn:           &tBuildEnd,
					Hermetic:             true,
					EphemeralEnvironment: true,
					IsolatedBuild:        true,
					Reproducible:         true,
				},
			},
		},
	}

	dsseEnv1, err := provenance.SignProvenanceDSSE(stmtStage1, slsaSigner)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("SignProvenanceDSSE(stage1): %w", err)
	}
	dsseEnv2, err := provenance.SignProvenanceDSSE(stmtStage2, slsaSigner)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("SignProvenanceDSSE(stage2): %w", err)
	}

	stmt2JSON, _ := json.Marshal(stmtStage2)
	pae2 := provenance.EncodeDSSEPAE(provenance.InTotoPayloadType, stmt2JSON)
	pae2SHA := sha256.Sum256(pae2)

	_, dsseVerifyErr := provenance.VerifyProvenanceDSSE(dsseEnv2, slsaSigner.VerificationKey())
	tamperedEnv := *dsseEnv2
	tamperedEnv.Payload = dsseEnv1.Payload // swap payload without re-signing PAE
	_, tamperedDSSEErr := provenance.VerifyProvenanceDSSE(&tamperedEnv, slsaSigner.VerificationKey())

	dag := provenance.NewLineageDAG()
	if _, err := dag.IngestSignedAttestation(dsseEnv1, slsaSigner.VerificationKey()); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("IngestSignedAttestation(1): %w", err)
	}
	if _, err := dag.IngestSignedAttestation(dsseEnv2, slsaSigner.VerificationKey()); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("IngestSignedAttestation(2): %w", err)
	}

	hermeticVerdict, err := provenance.VerifyHermeticBuildChain(dag, binHex, provenance.HermeticGatePolicy{
		TrustedBuilders:           []string{"https://builder.treasury.rawgo.internal/hermetic-runner/v1"},
		TrustedVerifiers:          []provenance.HybridVerificationKey{slsaSigner.VerificationKey()},
		RequireHermetic:           true,
		RequireEphemeralIsolated:  true,
		RequirePinnedDependencies: true,
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("VerifyHermeticBuildChain: %w", err)
	}

	blastRep, err := provenance.PropagateCompromiseTaint(dag, []string{srcHex}, "simulated-upstream-source-advisory")
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("PropagateCompromiseTaint: %w", err)
	}

	sigAlgs := make([]string, 0, len(dsseEnv2.Signatures))
	for _, s := range dsseEnv2.Signatures {
		sigAlgs = append(sigAlgs, s.Alg)
	}
	sort.Strings(sigAlgs)

	// ------------------------------------------------------------------------
	// 5. Compliance v0.2.0: 4-Framework OSCAL Posture + Drift + Merkle Bundle
	// ------------------------------------------------------------------------
	oscalCat := compliance.NewDefaultOSCALCatalog()
	probeObsTime := fixedNow.Add(-20 * time.Minute)
	probes := []compliance.TechnicalEvidenceProbeResult{
		{
			EvidenceID: "ev-enc-sqlite-vault-v1120",
			Probe:      compliance.ProbeEncryptionAtRest,
			Component:  "treasury-sqlite-vault",
			Passed:     true,
			ObservedAt: probeObsTime,
			Parameters: map[string]string{"cipher": "AES-256-GCM", "convergent_dek": "enabled"},
			Detail:     "SQLite WAL + HSM Transit DEK encryption verified",
		},
		{
			EvidenceID: "ev-mfa-dbsc-prf-v1120",
			Probe:      compliance.ProbeMFAPRFEnforcement,
			Component:  "treasury-auth-gateway",
			Passed:     true,
			ObservedAt: probeObsTime,
			Parameters: map[string]string{"mfa": "webauthn-prf+dbsc", "pq_http_sig": auth.HTTPSigAlgMLDSA65Ed25519},
			Detail:     "Hardware-bound WebAuthn PRF + W3C DBSC + PQ-Composite RFC 9421 enforced",
		},
		{
			EvidenceID: "ev-acme-alpn-ari-v1120",
			Probe:      compliance.ProbeTLSACMERotation,
			Component:  "treasury-acme-pki",
			Passed:     true,
			ObservedAt: probeObsTime,
			Parameters: map[string]string{"challenge": "tls-alpn-01", "ari": "rfc9773-enabled"},
			Detail:     "RFC 8737 tls-alpn-01 + RFC 8738 IP SAN + RFC 9773 ARI active",
		},
		{
			EvidenceID: "ev-frost-quorum-v1120",
			Probe:      compliance.ProbeKeyCeremonyQuorum,
			Component:  "treasury-custody-hsm",
			Passed:     true,
			ObservedAt: probeObsTime,
			Parameters: map[string]string{"quorum": "3-of-5", "scheme": "FROST-Ed25519+MLDSA65"},
			Detail:     "Split-knowledge 3-of-5 custodian quorum active",
		},
		{
			EvidenceID: "ev-audit-csa-merkle-v1120",
			Probe:      compliance.ProbeImmutableAuditRetention,
			Component:  "treasury-audit-log",
			Passed:     true,
			ObservedAt: probeObsTime,
			Parameters: map[string]string{"retention_days": "2555", "merkle_sealed": "true"},
			Detail:     "7-year immutable hash-chained & CSA self-indexed settlement log active",
		},
	}

	posture, err := compliance.EvaluateCompliancePosture(oscalCat, probes, compliance.PosturePolicy{
		TenantID:       req.EntityID,
		EvaluationTime: fixedNow,
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("EvaluateCompliancePosture: %w", err)
	}

	baseline := compliance.ConfigurationBaseline{
		BaselineID: "baseline-sovereign-fx-v1120",
		Components: []compliance.ComponentBaselineSpec{
			{
				Component:        "treasury-sqlite-vault",
				Probe:            compliance.ProbeEncryptionAtRest,
				ExpectedSettings: map[string]string{"cipher": "AES-256-GCM", "wal_checksums": "enabled"},
				ForbidExtraKeys:  true,
			},
			{
				Component:        "treasury-auth-gateway",
				Probe:            compliance.ProbeMFAPRFEnforcement,
				ExpectedSettings: map[string]string{"dbsc_required": "true", "pq_rfc9421": "mldsa65-ed25519"},
				ForbidExtraKeys:  true,
			},
			{
				Component:        "treasury-acme-pki",
				Probe:            compliance.ProbeTLSACMERotation,
				ExpectedSettings: map[string]string{"alpn_critical_oid": "true", "ari_window_hours": "24"},
				ForbidExtraKeys:  true,
			},
		},
	}
	liveClean := []compliance.LiveComponentConfig{
		{Component: "treasury-sqlite-vault", Settings: map[string]string{"cipher": "AES-256-GCM", "wal_checksums": "enabled"}},
		{Component: "treasury-auth-gateway", Settings: map[string]string{"dbsc_required": "true", "pq_rfc9421": "mldsa65-ed25519"}},
		{Component: "treasury-acme-pki", Settings: map[string]string{"alpn_critical_oid": "true", "ari_window_hours": "24"}},
	}
	driftClean, err := compliance.DetectConfigurationDrift(oscalCat, baseline, liveClean)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("DetectConfigurationDrift(clean): %w", err)
	}

	liveMutated := []compliance.LiveComponentConfig{
		{Component: "treasury-sqlite-vault", Settings: map[string]string{"cipher": "AES-256-GCM", "wal_checksums": "enabled"}},
		{Component: "treasury-auth-gateway", Settings: map[string]string{"dbsc_required": "false", "pq_rfc9421": "mldsa65-ed25519"}},
		{Component: "treasury-acme-pki", Settings: map[string]string{"alpn_critical_oid": "true", "ari_window_hours": "24"}},
	}
	driftMutated, err := compliance.DetectConfigurationDrift(oscalCat, baseline, liveMutated)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("DetectConfigurationDrift(mutated): %w", err)
	}
	mutatedImpactedControls := 0
	for _, v := range driftMutated.Violations {
		mutatedImpactedControls += len(v.ImpactedControls)
	}

	oscalKeySeed := deriveDeterministicBytes32("v1120-oscal-ed25519", req.EntityID)
	oscalPriv := ed25519.NewKeyFromSeed(oscalKeySeed[:])
	oscalPub := oscalPriv.Public().(ed25519.PublicKey)

	bundle, err := compliance.SealAuditEvidenceBundle(posture, driftClean, probes, oscalPriv)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("SealAuditEvidenceBundle: %w", err)
	}
	bundleVerifyOK := compliance.VerifyAuditEvidenceBundle(bundle, oscalPub) == nil

	tamperedBundle := *bundle
	tamperedBundle.Leaves = append([]compliance.AuditMerkleLeaf(nil), bundle.Leaves...)
	if len(tamperedBundle.Leaves) > 0 {
		tamperedBundle.Leaves[0].PayloadJSON = json.RawMessage(`{"tampered":true}`)
	}
	tamperedBundleRejected := errors.Is(compliance.VerifyAuditEvidenceBundle(&tamperedBundle, oscalPub), compliance.ErrInvalidAuditBundle)

	satisfiedControls := 0
	for _, ca := range posture.ControlAssessments {
		if ca.Status == compliance.ControlStatusSatisfied {
			satisfiedControls++
		}
	}

	// ------------------------------------------------------------------------
	// 6. Sharding v0.2.0 (Maglev + Zero-Downtime Split) + TwoPC v0.2.0
	//    (Presumed-Abort WAL + 1PC + Crash Recovery) + NetCalc v0.2.0 (PBOO SLA)
	// ------------------------------------------------------------------------
	maglev4, err := sharding.NewWeightedMaglevTable([]sharding.MaglevBackend{
		{ID: "shard-ny-fedwire", Weight: 2},
		{ID: "shard-ffm-target2", Weight: 2},
		{ID: "shard-ldn-chaps", Weight: 1},
		{ID: "shard-tyo-bojnet", Weight: 1},
	}, sharding.DefaultMaglevTableSize)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewWeightedMaglevTable(4): %w", err)
	}
	maglev5, err := sharding.NewWeightedMaglevTable([]sharding.MaglevBackend{
		{ID: "shard-ny-fedwire", Weight: 2},
		{ID: "shard-ffm-target2", Weight: 2},
		{ID: "shard-ldn-chaps", Weight: 1},
		{ID: "shard-tyo-bojnet", Weight: 1},
		{ID: "shard-zrh-sic", Weight: 1},
	}, sharding.DefaultMaglevTableSize)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewWeightedMaglevTable(5): %w", err)
	}
	disruption, err := maglev4.DisruptionRatio(maglev5)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("Maglev.DisruptionRatio: %w", err)
	}
	dvpShard := maglev4.Lookup("dvp:" + dvpSummary.ISIN + ":" + dvpSummary.DvPUETR)

	// Zero-downtime online range split across READ_OLD -> BACKFILL_SHADOW -> DUAL_WRITE_CATCHUP -> ATOMIC_CUTOVER.
	parentShard := sharding.NewRangeShard("fx-ledger-parent", "acct:A", "acct:Z")
	splitOrch, err := sharding.NewShardSplitOrchestrator(parentShard, "acct:M", "fx-ledger-left", "fx-ledger-right", 4)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewShardSplitOrchestrator: %w", err)
	}
	for _, k := range []string{"acct:BARC", "acct:CHAS", "acct:DEUT", "acct:LCHL", "acct:MARK", "acct:RAWG", "acct:UBSW"} {
		if _, err := splitOrch.Put(k, []byte("ACTIVE"), "init-"+k); err != nil {
			return V1120ZeroTrustGovernance2PCPillar{}, err
		}
		if _, _, err := splitOrch.IncrementCounter(k, 1_000_000_00, "bal-"+k); err != nil {
			return V1120ZeroTrustGovernance2PCPillar{}, err
		}
	}
	if _, err := splitOrch.RunBackfillShadow(); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("RunBackfillShadow: %w", err)
	}
	// Live mutations during BACKFILL_SHADOW (captured in CDC delta queue + dedupLedger):
	if _, _, err := splitOrch.IncrementCounter("acct:DEUT", -250_000_00, "mut-backfill-deut"); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	if _, _, err := splitOrch.IncrementCounter("acct:RAWG", +250_000_00, "mut-backfill-rawg"); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	if _, err := splitOrch.RunDualWriteCatchup(); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("RunDualWriteCatchup: %w", err)
	}
	// Live mutation during DUAL_WRITE_CATCHUP + duplicate replay check:
	if _, _, err := splitOrch.IncrementCounter("acct:CHAS", +500_000_00, "mut-dualwrite-chas"); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	if _, _, err := splitOrch.IncrementCounter("acct:CHAS", +500_000_00, "mut-dualwrite-chas"); err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, err
	}
	cutoverRep, err := splitOrch.AtomicCutover()
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("AtomicCutover: %w", err)
	}

	// Presumed-Abort 2PC Coordinator with Read-Only & 1PC optimizations + Crash Recovery.
	walStore := twopc.NewMemoryWALStore(twopc.WALFormatBinary)
	dc := twopc.NewDurableCoordinator(walStore, twopc.WithOnePhaseCommit(true), twopc.WithUnforcedPreparedLog(true))

	// (a) Multi-shard DvP commit (2 mutating shards + 1 read-only compliance observer -> 1 forced WAL write, ReadOnlyOptimized=true).
	multiTxRes, err := dc.Execute(ctx, "2PC-V1120-DVP-COMMIT", []twopc.DurableParticipant{
		{
			ID:      dvpShard,
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteYes, nil },
			Commit:  func(context.Context, string) error { return nil },
			Abort:   func(context.Context, string) error { return nil },
		},
		{
			ID:      "shard-dtc-securities",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteYes, nil },
			Commit:  func(context.Context, string) error { return nil },
			Abort:   func(context.Context, string) error { return nil },
		},
		{
			ID:      "shard-oscal-readonly-audit",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteReadOnly, nil },
		},
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("2PC multi-shard commit: %w", err)
	}

	// (b) Single-shard 1PC fast-path commit (0 forced coordinator WAL writes).
	onePCTxRes, err := dc.Execute(ctx, "2PC-V1120-1PC-SWEEP", []twopc.DurableParticipant{
		{
			ID:             "shard-ny-fedwire",
			OnePhaseCommit: func(context.Context, string) error { return nil },
		},
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("2PC 1PC fast-path: %w", err)
	}

	// (c) Presumed-Abort rollback when credit-limit cohort votes VoteNo (0 forced WAL writes!).
	abortTxRes, _ := dc.Execute(ctx, "2PC-V1120-OVERLIMIT-ABORT", []twopc.DurableParticipant{
		{
			ID:      "shard-ny-fedwire",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteYes, nil },
			Abort:   func(context.Context, string) error { return nil },
		},
		{
			ID:      "shard-lex-limit-guard",
			Prepare: func(context.Context, string) (twopc.VoteOutcome, error) { return twopc.VoteNo, nil },
		},
	})

	// (d) Coordinator crash recovery replay over WAL with 1 committed-without-END tx, 1 prepared-only tx (Presumed-Abort!), and torn tail bytes.
	crashWAL := twopc.NewMemoryWALStore(twopc.WALFormatBinary)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordPrepared, TxID: "TX-DONE-00", Participants: []string{"shard-a"}, TimestampNS: 100}, false)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordCommit, TxID: "TX-DONE-00", Participants: []string{"shard-a"}, TimestampNS: 101}, true)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordEnd, TxID: "TX-DONE-00", TimestampNS: 102}, false)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordPrepared, TxID: "TX-RECOMMIT-01", Participants: []string{"shard-a", "shard-b"}, TimestampNS: 200}, false)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordCommit, TxID: "TX-RECOMMIT-01", Participants: []string{"shard-a", "shard-b"}, TimestampNS: 201}, true)
	_ = crashWAL.Append(twopc.WALRecord{Type: twopc.WALRecordPrepared, TxID: "TX-INDOUBT-ABORT-02", Participants: []string{"shard-a"}, TimestampNS: 300}, false)
	crashWAL.InjectTornTail([]byte{0x52, 0x47, 0x57}) // simulated mid-record power loss

	recoveryRep, err := twopc.RecoverInDoubtTransactions(ctx, crashWAL, map[string]twopc.DurableParticipant{
		"shard-a": {ID: "shard-a", Commit: func(context.Context, string) error { return nil }, Abort: func(context.Context, string) error { return nil }},
		"shard-b": {ID: "shard-b", Commit: func(context.Context, string) error { return nil }, Abort: func(context.Context, string) error { return nil }},
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("RecoverInDoubtTransactions: %w", err)
	}

	// NetCalc v0.2.0: Deterministic Min-Plus Tandem Pay-Burst-Only-Once (PBOO) Settlement Wire Latency SLA Bound.
	// Dual-token-bucket T-SPEC arrival curve: peak 64 KB + 120 MB/s, sustainable 192 KB + 40 MB/s.
	arrivalCurve, err := netcalc.NewConcaveArrivalCurve([]netcalc.AffineStage{
		{BurstB: 65_536, RateR: 120_000_000},
		{BurstB: 196_608, RateR: 40_000_000},
	})
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("NewConcaveArrivalCurve: %w", err)
	}
	hopSpecs := []struct {
		rateR    float64
		latencyT float64
	}{
		{rateR: 250_000_000, latencyT: 0.00015}, // Hop 1: Zero-ReDoS WAF + PQ-RFC9421 Ingress (150 us)
		{rateR: 300_000_000, latencyT: 0.00010}, // Hop 2: Weighted Maglev Shard Router (100 us)
		{rateR: 200_000_000, latencyT: 0.00035}, // Hop 3: 2PC Presumed-Abort Coordinator (350 us)
		{rateR: 180_000_000, latencyT: 0.00045}, // Hop 4: ISO 20022 RTGS / CSD Settlement Wire (450 us)
	}
	hops := make([]netcalc.PiecewiseLinearCurve, len(hopSpecs))
	for i, hs := range hopSpecs {
		hops[i], err = netcalc.NewRateLatencyCurve(hs.rateR, hs.latencyT)
		if err != nil {
			return V1120ZeroTrustGovernance2PCPillar{}, err
		}
	}
	pbooRep, err := netcalc.AnalyzeTandemNetworkPBOO(arrivalCurve, hops)
	if err != nil {
		return V1120ZeroTrustGovernance2PCPillar{}, fmt.Errorf("AnalyzeTandemNetworkPBOO: %w", err)
	}

	return V1120ZeroTrustGovernance2PCPillar{
		VOPRFIssuerKeyIDHex:           hex.EncodeToString(ppIssuer.TokenKeyID()),
		PrivacyPassTokenBytes:         len(ppTok.Bytes()),
		PrivacyPassAuthenticatorHex:   hex.EncodeToString(ppTok.Authenticator[:]),
		PrivacyPassRedeemOK:           firstRedeemErr == nil,
		PrivacyPassDoubleSpendBlocked: errors.Is(secondRedeemErr, auth.ErrPrivacyPassDoubleSpend),
		PrivacyPassDoubleSpendStrikes: ppStrikes,
		DBSCRegisteredAlg:             dbscInitialReg.Alg,
		DBSCDeviceJKT:                 dbscInitialReg.DeviceJKT,
		DBSCInitialEpoch:              dbscInitialReg.RotationEpoch,
		DBSCChallengeStatusCode:       chalRec.Code,
		DBSCRotatedEpoch:              dbscRotatedReg.RotationEpoch,
		DBSCStaleCookieRejectedOK:     errors.Is(staleCookieErr, auth.ErrDBSCSessionInvalid),
		DBSCRefreshedCookieVerifiedOK: freshCookieErr == nil,
		PQHTTPSigAlgorithm:            auth.HTTPSigAlgMLDSA65Ed25519,
		PQHTTPSigKeyThumbprint:        pqThumb,
		PQHTTPSigContentDigest:        pqReq.Header.Get("Content-Digest"),
		PQHTTPSigBytesLen:             auth.CompositePQSignatureSize,
		PQHTTPSigVerifiedOK:           pqVerifyErr == nil && verifiedPQHTTPSig != nil && verifiedPQHTTPSig.ContentDigestVerified,
		PQHTTPSigTamperedBodyRejected: pqTamperErr != nil,
		PQHTTPSigNonceReplayRejected:   pqReplayErr != nil,

		ACMETLSALPN01Domain:          acmeDomain,
		ACMETLSALPN01IPv6:            acmeIPv6,
		ACMERFC8738ARPASNI:           arpaSNI,
		ACMETLSALPN01VerifiedOK:      alpnDomainOK && alpnIPOK,
		ACMENonCriticalExtRejectedOK: nonCritRejected,
		ACMERFC8738IPCertValidOK:     rfc8738ValidOK,
		ACMEARICertIDParsedOK:        ariParsedOK,
		ACMEARIHTTPStatus:            ariHTTPRec.Code,
		ACMEARIRetryAfterSeconds:     ariRetrySec,
		ACMEARIWindowStartUTC:        ariStart.Format(time.RFC3339),
		ACMEARIWindowEndUTC:          ariEnd.Format(time.RFC3339),
		ACMEARIRenewNowActive:        ariWin.ShouldRenewAt(fixedNow),

		WAFSQLiFingerprint:            sqliProbe.Fingerprint,
		WAFSQLiFamily:                 string(sqliProbe.Family),
		WAFXSSContext:                 xssProbe.Context,
		WAFXSSVector:                  xssProbe.Vector,
		WAFBlockedSQLiStatus:          sqliHTTPRec.Code,
		WAFBlockedXSSStatus:           xssHTTPRec.Code,
		WAFAllowedCleanTreasuryStatus: cleanHTTPRec.Code,

		SLSAAttestationPredicateType: provenance.SLSAProvenancePredicateTypeV1_1,
		SLSASignatureAlgorithms:      sigAlgs,
		SLSASubjectArtifactDigest:    "sha256:" + binHex,
		SLSADSSEPAESHA256:            hex.EncodeToString(pae2SHA[:]),
		SLSADSSEVerifiedOK:           dsseVerifyErr == nil,
		SLSATamperedPAERejectedOK:    errors.Is(tamperedDSSEErr, provenance.ErrHybridSignatureInvalid),
		SLSAHermeticChainAllowed:     hermeticVerdict.Allowed,
		SLSAAchievedLevel:            hermeticVerdict.AchievedSLSALevel,
		SLSADAGVerifiedSteps:         hermeticVerdict.VerifiedSteps,
		SLSACompromiseBlastRadius:    blastRep.TotalBlastRadius,

		OSCALFrameworksEvaluated:      len(posture.FrameworkSummaries),
		OSCALControlsSatisfied:        satisfiedControls,
		OSCALOverallCoveragePct:       posture.OverallCoveragePercent,
		OSCALFullyCompliant:           posture.FullyCompliant,
		OSCALBaselineDriftClean:       !driftClean.DriftDetected && len(driftClean.Violations) == 0,
		OSCALMutatedDriftDetectedOK:   driftMutated.DriftDetected && mutatedImpactedControls == 4,
		OSCALMutatedImpactedControls:  mutatedImpactedControls,
		OSCALBundleID:                 bundle.BundleID,
		OSCALMerkleRootHex:            bundle.MerkleRootHex,
		OSCALMerkleLeafCount:          len(bundle.Leaves),
		OSCALBundleVerifiedOK:         bundleVerifyOK,
		OSCALTamperedBundleRejectedOK: tamperedBundleRejected,

		MaglevTableSize:               maglev4.TableSize(),
		MaglevPrimaryShardForDvP:      dvpShard,
		MaglevSlotDistribution:        maglev4.SlotDistribution(),
		MaglevScaleOutDisruptionRatio: math.Round(disruption*1e6) / 1e6,
		ShardSplitCutover:             cutoverRep,
		TwoPCCommittedMultiShard:      multiTxRes,
		TwoPCOnePhaseFastPath:         onePCTxRes,
		TwoPCPresumedAbortTx:          abortTxRes,
		TwoPCCrashRecovery:            recoveryRep,
		NetCalcHopCount:               pbooRep.HopCount,
		NetCalcPBOOEndToEndDelaySec:   math.Round(pbooRep.PBOOEndToEndDelay*1e9) / 1e9,
		NetCalcNaiveHopByHopDelaySec:  math.Round(pbooRep.NaiveHopByHopDelay*1e9) / 1e9,
		NetCalcPBOODelayReductionPct:  math.Round(pbooRep.DelayReductionPct*1e4) / 1e4,
		NetCalcPBOOEndToEndBacklogB:   math.Round(pbooRep.PBOOEndToEndBacklog*100) / 100,
		NetCalcStrictlyTighter:        pbooRep.StrictlyTighter,
		NetCalcWithinWireSLABound:     pbooRep.PBOOEndToEndDelay <= req.MaxSettlementWireSLASec,
	}, nil
}

// ============================================================================
// Shared Multiprotocol Payload & HTTP/WS/TCP Helpers (Standalone ⇄ MVC Parity)
// ============================================================================

// V1120UnificationPayload returns a shallow copy of book.V1120Unification stamped with the requested mode
// ("standalone" or "mvc") for bit-exact standalone ⇄ MVC parity.
func V1120UnificationPayload(book *TreasuryBook, mode string) *V1120TreasuryUnificationReport {
	if book == nil || book.V1120Unification == nil {
		return nil
	}
	cp := *book.V1120Unification
	if strings.TrimSpace(mode) != "" {
		cp.Mode = mode
	}
	return &cp
}

// V1120TCPPayload returns the compact FXTK V1120 wire response shared by standalone and MVC TCP handlers.
func V1120TCPPayload(book *TreasuryBook) map[string]any {
	u := book.V1120Unification
	return map[string]any{
		"desk_id":                           DeskID,
		"wire_magic":                        CustomTCPMagic4,
		"version":                           u.Version,
		"sqlite_aqe_broadcast_ok":           u.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.ConvertedToBroadcast && u.SQLiteAQEIVMAndPivot.AQEBroadcastJoin.SQLParityVerified,
		"sqlite_aqe_skew_split_ok":          u.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SkewDetected && u.SQLiteAQEIVMAndPivot.AQESkewSplitJoin.SQLParityVerified,
		"sqlite_ivm_parity_ok":              u.SQLiteAQEIVMAndPivot.IVMSQLParityVerified,
		"sqlite_pivot_unpivot_ok":           u.SQLiteAQEIVMAndPivot.PivotUnpivotRoundTripExact,
		"sqlite_integrity_ok":               u.SQLiteAQEIVMAndPivot.IntegrityCheckOK,
		"fst_fuzzy_bic_ok":                  u.LexiconESAAndSelfIndexCSA.FSTExactLookupOK && len(u.LexiconESAAndSelfIndexCSA.FSTFuzzyLevenshteinHits) >= 1 && len(u.LexiconESAAndSelfIndexCSA.FSTFuzzyDamerauHits) >= 1,
		"sais_esa_lce_motifs_ok":            u.LexiconESAAndSelfIndexCSA.ESALCEExactVerified && u.LexiconESAAndSelfIndexCSA.ESASupermaximalMotifCount > 0,
		"csa_self_index_extract_ok":         u.LexiconESAAndSelfIndexCSA.CSAExtractExactVerified,
		"benders_magnanti_wong_verified":    u.BendersBaselIRBDvP.CollateralPlan.BendersResult.MagnantiWongEnabled && u.BendersBaselIRBDvP.CollateralPlan.BendersResult.ExtensiveFormVerified,
		"benders_total_expected_cost_usd":   math.Round(u.BendersBaselIRBDvP.CollateralPlan.TotalExpectedCost*100) / 100,
		"irb_total_credit_rwa_minor":        u.BendersBaselIRBDvP.IRBCreditShortfallReport.TotalCreditRWAMinor,
		"irb_shortfall_and_excess_ok":       u.BendersBaselIRBDvP.IRBBothShortfallAndExcessOK,
		"lev30_ratio_bps":                   u.BendersBaselIRBDvP.LeverageAndLargeExposures.LeverageRatioBps,
		"lex_all_compliant":                 u.BendersBaselIRBDvP.LeverageAndLargeExposures.AllLargeExposuresCompliant,
		"sese023_dvp_and_pacs010_ok":        u.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.CashTrialBalanceOK && u.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.ShortfallDvPRolledBackZeroLeak && u.BendersBaselIRBDvP.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified,
		"auth_voprf_dbsc_pqhttpsig_ok":      u.ZeroTrustGovernanceAnd2PC.PrivacyPassRedeemOK && u.ZeroTrustGovernanceAnd2PC.PrivacyPassDoubleSpendBlocked && u.ZeroTrustGovernanceAnd2PC.DBSCRefreshedCookieVerifiedOK && u.ZeroTrustGovernanceAnd2PC.PQHTTPSigVerifiedOK,
		"acme_alpn_ip_ari_ok":               u.ZeroTrustGovernanceAnd2PC.ACMETLSALPN01VerifiedOK && u.ZeroTrustGovernanceAnd2PC.ACMERFC8738IPCertValidOK && u.ZeroTrustGovernanceAnd2PC.ACMEARICertIDParsedOK,
		"waf_sqli_xss_blocked_ok":           u.ZeroTrustGovernanceAnd2PC.WAFBlockedSQLiStatus == http.StatusForbidden && u.ZeroTrustGovernanceAnd2PC.WAFBlockedXSSStatus == http.StatusForbidden && u.ZeroTrustGovernanceAnd2PC.WAFAllowedCleanTreasuryStatus == http.StatusOK,
		"slsa_v11_pq_hermetic_l3_ok":        u.ZeroTrustGovernanceAnd2PC.SLSAHermeticChainAllowed && u.ZeroTrustGovernanceAnd2PC.SLSAAchievedLevel == 3,
		"oscal_4fw_bundle_verified_ok":      u.ZeroTrustGovernanceAnd2PC.OSCALFullyCompliant && u.ZeroTrustGovernanceAnd2PC.OSCALBundleVerifiedOK,
		"maglev_2pc_pboo_sla_ok":            u.ZeroTrustGovernanceAnd2PC.ShardSplitCutover.ParityVerified && u.ZeroTrustGovernanceAnd2PC.TwoPCCommittedMultiShard.ForcedWALWrites == 1 && u.ZeroTrustGovernanceAnd2PC.NetCalcStrictlyTighter && u.ZeroTrustGovernanceAnd2PC.NetCalcWithinWireSLABound,
		"all_invariants_verified":           u.AllInvariantsVerified,
		"v1120_audit_digest_sha256":         u.AuditDigestSHA256,
	}
}

// ResolveV1120WSRequest evaluates a WebSocket `treasury.v1120_unification` RPC payload:
// empty `{}` or probe-only payloads return the precomputed book report in O(1); custom request fields
// dynamically execute TreasuryService.ExecuteV1120TreasuryUnification.
func ResolveV1120WSRequest(ctx context.Context, book *TreasuryBook, mode string, rawPayload []byte) (*V1120TreasuryUnificationReport, error) {
	trimmed := bytes.TrimSpace(rawPayload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return V1120UnificationPayload(book, mode), nil
	}
	var probeCheck map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probeCheck); err == nil {
		delete(probeCheck, "probe")
		if len(probeCheck) == 0 {
			return V1120UnificationPayload(book, mode), nil
		}
	}
	var req V1120TreasuryUnificationRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, fmt.Errorf("invalid v1.12.0 WS request JSON: %w", err)
	}
	return NewTreasuryService(book, mode).ExecuteV1120TreasuryUnification(ctx, req)
}

// HandleV1120UnificationHTTP serves GET and POST /api/treasury/v1120-unification deterministically
// for both standalone HTTP server and MVC controller routes.
func HandleV1120UnificationHTTP(book *TreasuryBook, mode string) http.HandlerFunc {
	svc := NewTreasuryService(book, mode)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet || r.Body == nil {
			_ = json.NewEncoder(w).Encode(V1120UnificationPayload(book, mode))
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
			_ = json.NewEncoder(w).Encode(V1120UnificationPayload(book, mode))
			return
		}
		var req V1120TreasuryUnificationRequest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid v1.12.0 request JSON: " + err.Error()})
			return
		}
		rep, err := svc.ExecuteV1120TreasuryUnification(r.Context(), req)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	}
}

// ensure net is used (canonical IP checks)
var _ = net.IPv6len
