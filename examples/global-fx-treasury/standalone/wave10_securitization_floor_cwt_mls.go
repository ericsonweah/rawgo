package standalone

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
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
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/aho"
	"github.com/ericsonweah/rawgo/primitives/arithcode"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawcrypto "github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
	"github.com/ericsonweah/rawgo/primitives/repair"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

var wave10SQLiteMu sync.Mutex

// Wave10SecuritizationFloorCWTMLSRequest parameterizes an institutional v1.15.0 Grand Unification VI
// evaluation across Basel III CRE40–CRE44 Securitization & RBC25 72.5% Output Floor, Cunningham
// Strongly-Feasible Primal Network Simplex & ISO 20022 colr.016/semt.002 Triparty Custody Reconciliation
// (+ rANS/Re-Pair SLP/Ukkonen/Double-Array Aho-Corasick), SQLite v0.17.0 QUALIFY + LATERAL + ZoneMap,
// and Zero-Trust CWT-PoP + FAPI 2.0 JARM + Hardware-Bound Passkey Policy + 4-Dealer MLS TreeKEM + CQRS.
// Zero-valued fields resolve to canonical G10 FX Sovereign Treasury defaults so empty GET/POST requests
// and custom JSON POST bodies remain 100% bit-exact across standalone and MVC modes.
type Wave10SecuritizationFloorCWTMLSRequest struct {
	PortfolioID                string `json:"portfolio_id,omitempty"`
	EntityID                   string `json:"entity_id,omitempty"`
	SecuritizationPoolEADMinor int64  `json:"securitization_pool_ead_minor,omitempty"`
	CET1CapitalUSDMinor        int64  `json:"cet1_capital_usd_minor,omitempty"`
	NostroTransferSupplyMinor  int64  `json:"nostro_transfer_supply_minor,omitempty"`
	HighValueWireUSDMinor      int64  `json:"high_value_wire_usd_minor,omitempty"`
}

// V1150TreasuryUnificationRequest aliases Wave10SecuritizationFloorCWTMLSRequest for symmetry across releases.
type V1150TreasuryUnificationRequest = Wave10SecuritizationFloorCWTMLSRequest

func (r Wave10SecuritizationFloorCWTMLSRequest) withDefaults() Wave10SecuritizationFloorCWTMLSRequest {
	out := r
	out.PortfolioID = strings.TrimSpace(out.PortfolioID)
	if out.PortfolioID == "" {
		out.PortfolioID = "FX-G10-CLO-TRADEFIN-V1150"
	}
	out.EntityID = strings.TrimSpace(out.EntityID)
	if out.EntityID == "" {
		out.EntityID = "RAWGO-SOVEREIGN-FX-BANK-V1150"
	}
	if out.SecuritizationPoolEADMinor <= 0 {
		out.SecuritizationPoolEADMinor = 500_000_000_00 // USD 500.00M G10 Trade-Finance / CLO securitization pool
	}
	if out.CET1CapitalUSDMinor <= 0 {
		out.CET1CapitalUSDMinor = 7_200_000_000_00 // USD 7.20B G-SIB CET1 capital
	}
	if out.NostroTransferSupplyMinor <= 0 {
		out.NostroTransferSupplyMinor = 80_000_000_00 // USD 80.00M correspondent liquidity supply
	}
	if out.HighValueWireUSDMinor <= 0 {
		out.HighValueWireUSDMinor = 25_000_000_00 // USD 25.00M high-value dealer settlement wire
	}
	return out
}

// Wave10QualifyTopTradeRow captures one top-2 corridor trade returned by native SQL QUALIFY.
type Wave10QualifyTopTradeRow struct {
	CurrencyPair    string `json:"currency_pair"`
	TradeID         int64  `json:"trade_id"`
	CounterpartyBIC string `json:"counterparty_bic"`
	NotionalMinor   int64  `json:"notional_minor"`
	PairRank        int64  `json:"pair_rank"`
}

// Wave10LateralHaircutRow captures one counterparty's latest collateral schedule row from LEFT JOIN LATERAL.
type Wave10LateralHaircutRow struct {
	CounterpartyBIC  string `json:"counterparty_bic"`
	LegalName        string `json:"legal_name"`
	LatestAssetClass string `json:"latest_asset_class"`
	LatestHaircutBps int64  `json:"latest_haircut_bps"`
	EffectiveEpoch   int64  `json:"effective_epoch"`
}

// Wave10BaselSecuritizationFloorPillar aggregates Pillar 1: Basel III CRE40–CRE44 Trade-Finance/CLO
// Tranche Securitization (SEC-IRBA & SEC-SA) and RBC25 Consolidated 72.5% Output Floor + RBC30 MDA Stack.
type Wave10BaselSecuritizationFloorPillar struct {
	SecIRBAPortfolio                 *ledger.SecuritizationPortfolioReport `json:"sec_irba_portfolio"`
	SecSAPortfolio                   *ledger.SecuritizationPortfolioReport `json:"sec_sa_portfolio"`
	NonSTCSeniorControlRiskWeightBps int64                                 `json:"non_stc_senior_control_risk_weight_bps"`
	SeniorSTCRiskWeightBps           int64                                 `json:"senior_stc_risk_weight_bps"`
	MezzanineIRBARiskWeightBps       int64                                 `json:"mezzanine_irba_risk_weight_bps"`
	EquityIRBARiskWeightBps          int64                                 `json:"equity_irba_risk_weight_bps"`
	SeniorSTCFloor10PctVerified      bool                                  `json:"senior_stc_floor_10pct_verified"`
	MonotoneSubordinationIRBAOK      bool                                  `json:"monotone_subordination_irba_ok"`
	MonotoneSubordinationSAOK        bool                                  `json:"monotone_subordination_sa_ok"`
	SecSAExceedsSecIRBARWA           bool                                  `json:"sec_sa_exceeds_sec_irba_rwa"`
	OutputFloorCapitalStack          *ledger.BaselOutputFloorCapitalReport `json:"output_floor_capital_stack"`
	StressedMDACapitalStack          *ledger.BaselOutputFloorCapitalReport `json:"stressed_mda_capital_stack"`
	OutputFloor725BindingOK          bool                                  `json:"output_floor_725_binding_ok"`
	MDAHeadroomPositiveOK            bool                                  `json:"mda_headroom_positive_ok"`
	StressedMDARestrictionVerifiedOK bool                                  `json:"stressed_mda_restriction_verified_ok"`
}

// Wave10SimplexCustodyCompressionPillar aggregates Pillar 2: Cunningham Strongly-Feasible Primal Network
// Simplex Correspondent Routing, ISO 20022 colr.016.001.05 & semt.002.001.11 Triparty Custody Reconciliation,
// 4-Way Interleaved rANS, Re-Pair SLPIndex O(h) Random-Access ISIN Extraction, Ukkonen Suffix Trees, and
// Zero-Allocation Double-Array Aho-Corasick Sanctions/BIC Scanning.
type Wave10SimplexCustodyCompressionPillar struct {
	SimplexResult                    *networksimplex.NetworkSimplexResult   `json:"simplex_result"`
	SimplexDualityGap                int64                                  `json:"simplex_duality_gap"`
	SimplexComplementarySlacknessOK  bool                                   `json:"simplex_complementary_slackness_ok"`
	SimplexLowerBoundHonoredOK       bool                                   `json:"simplex_lower_bound_honored_ok"`
	TripartyColr016Report            *ledger.CollateralAndExposureReportV05 `json:"triparty_colr016_report"`
	Colr016XMLBytes                  int                                    `json:"colr016_xml_bytes"`
	Colr016RoundTripVerifiedOK       bool                                   `json:"colr016_round_trip_verified_ok"`
	CustodySemt002Statement          *ledger.CustodyStatementOfHoldingsV11  `json:"custody_semt002_statement"`
	Semt002XMLBytes                  int                                    `json:"semt002_xml_bytes"`
	Semt002RoundTripVerifiedOK       bool                                   `json:"semt002_round_trip_verified_ok"`
	CustodyReconciliation            *ledger.CustodyReconciliationReport    `json:"custody_reconciliation"`
	TimingDiffReconciliation         *ledger.CustodyReconciliationReport    `json:"timing_diff_reconciliation"`
	BlotterRawXMLBytes               int                                    `json:"blotter_raw_xml_bytes"`
	InterleavedRANSCompressedBytes   int                                    `json:"interleaved_rans_compressed_bytes"`
	InterleavedRANSCompressionRatio  float64                                `json:"interleaved_rans_compression_ratio"`
	InterleavedRANSRoundTripExactOK  bool                                   `json:"interleaved_rans_round_trip_exact_ok"`
	RePairSLPStats                   repair.SLPCompressionStats             `json:"repair_slp_stats"`
	RePairSLPDAGVerifiedOK           bool                                   `json:"repair_slp_dag_verified_ok"`
	RePairExtractedISINs             []string                               `json:"repair_extracted_isins"`
	RePairRandomAccessISINExactOK    bool                                   `json:"repair_random_access_isin_exact_ok"`
	UkkonenOnlineContainsAllISINsOK  bool                                   `json:"ukkonen_online_contains_all_isins_ok"`
	UkkonenGeneralizedSharedMotifLen int                                    `json:"ukkonen_generalized_shared_motif_len"`
	DoubleArrayACG10CorrespondentHit int                                    `json:"double_array_ac_g10_correspondent_hits"`
	DoubleArrayACSanctionsBlotterHit int                                    `json:"double_array_ac_sanctions_blotter_hits"`
	DoubleArrayACSanctionsProbeBlock bool                                   `json:"double_array_ac_sanctions_probe_blocked"`
}

// Wave10SQLiteAnalyticalBlotterPillar aggregates Pillar 3: SQLite v0.17.0 native QUALIFY window filtering,
// PostgreSQL-style LEFT JOIN LATERAL latest-collateral-haircut lookups, and CompressedZoneMapColumn
// block-pruned historical tick range filtering (> 90% cold blocks skipped).
type Wave10SQLiteAnalyticalBlotterPillar struct {
	QualifyTop2Rows            []Wave10QualifyTopTradeRow `json:"qualify_top2_rows"`
	QualifyReferenceParityOK   bool                       `json:"qualify_reference_parity_ok"`
	LateralCounterpartyRows    []Wave10LateralHaircutRow  `json:"lateral_counterparty_rows"`
	LateralNullPreservedOK     bool                       `json:"lateral_null_preserved_ok"`
	LateralScheduleParityOK    bool                       `json:"lateral_schedule_parity_ok"`
	ZoneMapScanStats           sqlite.ZoneMapScanStats    `json:"zonemap_scan_stats"`
	ZoneMapColdSkipRatioPct    float64                    `json:"zonemap_cold_skip_ratio_pct"`
	ZoneMapOver90PctSkippedOK  bool                       `json:"zonemap_over_90pct_skipped_ok"`
	ZoneMapShadowReloadExactOK bool                       `json:"zonemap_shadow_reload_exact_ok"`
	IntegrityCheckResult       string                     `json:"integrity_check_result"`
	IntegrityCheckOK           bool                       `json:"integrity_check_ok"`
}

// Wave10ZeroTrustCWTPoPMLSPillar aggregates Pillar 4: RFC 8747 CWT-PoP Dealer Wire Instructions (+ jwt CWT /
// COSE_Encrypt0 cross-verification), FAPI 2.0 JARM Signed Authorization Responses, Hardware-Bound Passkey
// Assurance Policy, 4-Dealer MLS TreeKEM Epoch Rotation, SchemaRegistry Transitive Wire Framing, and
// SnapshotEventStore + ProjectionRunner CQRS Audit Projection.
type Wave10ZeroTrustCWTPoPMLSPillar struct {
	CWTPoPSubject                       string                    `json:"cwt_pop_subject"`
	CWTPoPAudience                      string                    `json:"cwt_pop_audience"`
	CWTPoPTargetURI                     string                    `json:"cwt_pop_target_uri"`
	CWTPoPHolderThumbprintHex           string                    `json:"cwt_pop_holder_thumbprint_hex"`
	CWTPoPVerifiedOK                    bool                      `json:"cwt_pop_verified_ok"`
	CWTPoPReplayBlockedOK               bool                      `json:"cwt_pop_replay_blocked_ok"`
	CWTPoPRogueHolderBlockedOK          bool                      `json:"cwt_pop_rogue_holder_blocked_ok"`
	JWTCWTCrossValidatedOK              bool                      `json:"jwt_cwt_cross_validated_ok"`
	COSEEncrypt0WireBytes               int                       `json:"cose_encrypt0_wire_bytes"`
	COSEEncrypt0RoundTripOK             bool                      `json:"cose_encrypt0_round_trip_ok"`
	JARMResponseMode                    string                    `json:"jarm_response_mode"`
	JARMAlgorithm                       string                    `json:"jarm_algorithm"`
	JARMVerifiedCode                    string                    `json:"jarm_verified_code"`
	JARMVerifiedOK                      bool                      `json:"jarm_verified_ok"`
	JARMReplayBlockedOK                 bool                      `json:"jarm_replay_blocked_ok"`
	JARMStateMismatchBlockedOK          bool                      `json:"jarm_state_mismatch_blocked_ok"`
	PasskeyPolicyTier                   auth.PasskeyAssuranceTier `json:"passkey_policy_tier"`
	SyncedPasskeyRejectedForHighValueOK bool                      `json:"synced_passkey_rejected_for_high_value_ok"`
	HardwarePasskeyAcceptedOK           bool                      `json:"hardware_passkey_accepted_ok"`
	HardwarePasskeyAssuranceACR         string                    `json:"hardware_passkey_assurance_acr"`
	ClonedSignCountRejectedOK           bool                      `json:"cloned_sign_count_rejected_ok"`
	MLSCipherSuite                      uint16                    `json:"mls_cipher_suite"`
	MLSMemberCount                      int                       `json:"mls_member_count"`
	MLSEpochAfterUpdatePath             uint64                    `json:"mls_epoch_after_update_path"`
	MLSUpdatePathCiphertextCount        int                       `json:"mls_update_path_ciphertext_count"`
	MLSTreeHashAgreementOK              bool                      `json:"mls_tree_hash_agreement_ok"`
	MLSEpochAuthenticatorMatchOK        bool                      `json:"mls_epoch_authenticator_match_ok"`
	MLSAllDealersDecryptedExact         bool                      `json:"mls_all_dealers_decrypted_exact"`
	MLSReplayRejectedOK                 bool                      `json:"mls_replay_rejected_ok"`
	SchemaSubject                       string                    `json:"schema_subject"`
	SchemaRegisteredVersions            int                       `json:"schema_registered_versions"`
	SchemaWireFrameBytes                int                       `json:"schema_wire_frame_bytes"`
	SchemaBidirectionalLensOK           bool                      `json:"schema_bidirectional_lens_ok"`
	EventSourceSnapshotVersion          int                       `json:"eventsource_snapshot_version"`
	EventSourceDeltaReplayed            int                       `json:"eventsource_delta_replayed"`
	EventSourceSnapshotGenesisParityOK  bool                      `json:"eventsource_snapshot_genesis_parity_ok"`
	CQRSProjectedEventCount             int                       `json:"cqrs_projected_event_count"`
	CQRSCheckpointSeq                   int64                     `json:"cqrs_checkpoint_seq"`
	CQRSIdempotentDedupOK               bool                      `json:"cqrs_idempotent_dedup_ok"`
}

// Wave10SecuritizationFloorCWTMLSReport is the canonical v1.15.0 Grand Unification VI treasury report
// shared identically across standalone and MVC HTTP, WebSocket, and "FXTK V1150" TCP wire protocols.
type Wave10SecuritizationFloorCWTMLSReport struct {
	Version                              string                                 `json:"version"`
	DeskID                               string                                 `json:"desk_id"`
	Mode                                 string                                 `json:"mode"`
	Request                              Wave10SecuritizationFloorCWTMLSRequest `json:"request"`
	BaselSecuritizationAndOutputFloor    Wave10BaselSecuritizationFloorPillar   `json:"basel_securitization_and_output_floor"`
	SimplexTripartyCustodyAndCompression Wave10SimplexCustodyCompressionPillar  `json:"simplex_triparty_custody_and_compression"`
	SQLiteQualifyLateralAndZoneMap       Wave10SQLiteAnalyticalBlotterPillar    `json:"sqlite_qualify_lateral_and_zonemap"`
	ZeroTrustCWTPoPJARMPasskeyAndMLS     Wave10ZeroTrustCWTPoPMLSPillar         `json:"zero_trust_cwt_pop_jarm_passkey_and_mls"`
	AllInvariantsVerified                bool                                   `json:"all_invariants_verified"`
	AuditDigestSHA256                    string                                 `json:"audit_digest_sha256"`
}

// V1150TreasuryUnificationReport aliases Wave10SecuritizationFloorCWTMLSReport for symmetry across releases.
type V1150TreasuryUnificationReport = Wave10SecuritizationFloorCWTMLSReport

// ExecuteWave10SecuritizationFloorCWTMLS runs the full v1.15.0 Grand Unification VI treasury evaluation
// against the service's underlying SQLite blotter database and stamps s.Mode ("standalone" or "mvc").
func (s *TreasuryService) ExecuteWave10SecuritizationFloorCWTMLS(
	ctx context.Context,
	req Wave10SecuritizationFloorCWTMLSRequest,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	sqlitePath := ":memory:"
	mode := "standalone"
	if s != nil {
		if strings.TrimSpace(s.Mode) != "" {
			mode = s.Mode
		}
		if strings.TrimSpace(s.SQLitePath) != "" {
			sqlitePath = s.SQLitePath
		} else if s.Book != nil && strings.TrimSpace(s.Book.SQLitePath) != "" {
			sqlitePath = s.Book.SQLitePath
		}
	}
	return ExecuteWave10SecuritizationFloorCWTMLS(ctx, sqlitePath, mode, req)
}

// ExecuteV1150TreasuryUnification aliases ExecuteWave10SecuritizationFloorCWTMLS.
func (s *TreasuryService) ExecuteV1150TreasuryUnification(
	ctx context.Context,
	req Wave10SecuritizationFloorCWTMLSRequest,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	return s.ExecuteWave10SecuritizationFloorCWTMLS(ctx, req)
}

// ExecuteV1150TreasuryUnification aliases ExecuteWave10SecuritizationFloorCWTMLS.
func ExecuteV1150TreasuryUnification(
	ctx context.Context,
	sqlitePath string,
	mode string,
	req Wave10SecuritizationFloorCWTMLSRequest,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	return ExecuteWave10SecuritizationFloorCWTMLS(ctx, sqlitePath, mode, req)
}

// ExecuteWave10SecuritizationFloorCWTMLS deterministically evaluates all 4 Grand Unification VI (v1.15.0)
// treasury pillars and produces a canonical SHA-256 audit digest invariant to execution mode.
func ExecuteWave10SecuritizationFloorCWTMLS(
	ctx context.Context,
	sqlitePath string,
	mode string,
	req Wave10SecuritizationFloorCWTMLSRequest,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normReq := req.withDefaults()
	if strings.TrimSpace(mode) == "" {
		mode = "standalone"
	}

	p1, err := evalWave10BaselSecuritizationAndFloor(normReq)
	if err != nil {
		return nil, fmt.Errorf("wave10 pillar1 (Basel CRE40-44 + RBC25 72.5%% output floor): %w", err)
	}
	p2, err := evalWave10SimplexCustodyAndCompression(normReq)
	if err != nil {
		return nil, fmt.Errorf("wave10 pillar2 (NetworkSimplex + colr.016/semt.002 + rANS/SLP/Aho): %w", err)
	}
	p3, err := evalWave10SQLiteQualifyLateralZoneMap(ctx, sqlitePath)
	if err != nil {
		return nil, fmt.Errorf("wave10 pillar3 (SQLite v0.17.0 QUALIFY + LATERAL + ZoneMap): %w", err)
	}
	p4, err := evalWave10ZeroTrustCWTPoPJARMPasskeyMLS(ctx, normReq)
	if err != nil {
		return nil, fmt.Errorf("wave10 pillar4 (CWT-PoP + JARM + Passkey + 4-Dealer MLS + CQRS): %w", err)
	}

	allOK := p1.SeniorSTCFloor10PctVerified &&
		p1.MonotoneSubordinationIRBAOK &&
		p1.MonotoneSubordinationSAOK &&
		p1.SecSAExceedsSecIRBARWA &&
		p1.OutputFloor725BindingOK &&
		p1.MDAHeadroomPositiveOK &&
		p1.StressedMDARestrictionVerifiedOK &&
		p2.SimplexComplementarySlacknessOK &&
		p2.SimplexDualityGap == 0 &&
		p2.SimplexLowerBoundHonoredOK &&
		p2.Colr016RoundTripVerifiedOK &&
		p2.Semt002RoundTripVerifiedOK &&
		p2.CustodyReconciliation.IsFullyReconciled &&
		p2.TimingDiffReconciliation.IsEconomicallyReconciled &&
		p2.InterleavedRANSRoundTripExactOK &&
		p2.RePairSLPDAGVerifiedOK &&
		p2.RePairRandomAccessISINExactOK &&
		p2.UkkonenOnlineContainsAllISINsOK &&
		p2.DoubleArrayACG10CorrespondentHit > 0 &&
		p2.DoubleArrayACSanctionsBlotterHit == 0 &&
		p2.DoubleArrayACSanctionsProbeBlock &&
		p3.QualifyReferenceParityOK &&
		p3.LateralNullPreservedOK &&
		p3.LateralScheduleParityOK &&
		p3.ZoneMapOver90PctSkippedOK &&
		p3.ZoneMapShadowReloadExactOK &&
		p3.IntegrityCheckOK &&
		p4.CWTPoPVerifiedOK &&
		p4.CWTPoPReplayBlockedOK &&
		p4.CWTPoPRogueHolderBlockedOK &&
		p4.JWTCWTCrossValidatedOK &&
		p4.COSEEncrypt0RoundTripOK &&
		p4.JARMVerifiedOK &&
		p4.JARMReplayBlockedOK &&
		p4.JARMStateMismatchBlockedOK &&
		p4.SyncedPasskeyRejectedForHighValueOK &&
		p4.HardwarePasskeyAcceptedOK &&
		p4.ClonedSignCountRejectedOK &&
		p4.MLSEpochAfterUpdatePath == 5 &&
		p4.MLSUpdatePathCiphertextCount == 2 &&
		p4.MLSTreeHashAgreementOK &&
		p4.MLSEpochAuthenticatorMatchOK &&
		p4.MLSAllDealersDecryptedExact &&
		p4.MLSReplayRejectedOK &&
		p4.SchemaBidirectionalLensOK &&
		p4.EventSourceSnapshotGenesisParityOK &&
		p4.CQRSIdempotentDedupOK

	rep := &Wave10SecuritizationFloorCWTMLSReport{
		Version:                              "v1.15.0",
		DeskID:                               DeskID,
		Mode:                                 mode,
		Request:                              normReq,
		BaselSecuritizationAndOutputFloor:    p1,
		SimplexTripartyCustodyAndCompression: p2,
		SQLiteQualifyLateralAndZoneMap:       p3,
		ZeroTrustCWTPoPJARMPasskeyAndMLS:     p4,
		AllInvariantsVerified:                allOK,
	}

	// Compute canonical mode-independent SHA-256 audit digest so standalone and MVC match bit-for-bit.
	canonCopy := *rep
	canonCopy.Mode = "canonical"
	canonCopy.AuditDigestSHA256 = ""
	canonBytes, err := json.Marshal(canonCopy)
	if err != nil {
		return nil, fmt.Errorf("marshal canonical wave10 report: %w", err)
	}
	sum := sha256.Sum256(canonBytes)
	rep.AuditDigestSHA256 = hex.EncodeToString(sum[:])

	return rep, nil
}

// ============================================================================
// Pillar 1: Basel III CRE40–CRE44 Securitization & RBC25 72.5% Output Floor
// ============================================================================

func evalWave10BaselSecuritizationAndFloor(req Wave10SecuritizationFloorCWTMLSRequest) (Wave10BaselSecuritizationFloorPillar, error) {
	poolEAD := req.SecuritizationPoolEADMinor
	equityEAD := (poolEAD * 4) / 100
	mezzEAD := (poolEAD * 10) / 100
	seniorEAD := poolEAD - equityEAD - mezzEAD
	if equityEAD <= 0 || mezzEAD <= 0 || seniorEAD <= 0 {
		return Wave10BaselSecuritizationFloorPillar{}, errors.New("securitization tranche EADs must be positive")
	}

	// 1A. SEC-IRBA (CRE44): Wholesale Trade-Finance/CLO pool (K_IRB=5.0%, N=45 granular, LGD=35%, M_T=3.0y).
	//   - Equity [0.00, 0.04]: 100% below K_IRB=0.05 -> 1250% (125,000 bps) deduction equivalent
	//   - Mezzanine [0.04, 0.14]: straddles K_IRB=0.05 -> intermediate SSFA RW in (15%, 1250%)
	//   - Senior STC [0.14, 1.00] (IsSTC=true): binds at exact 10% (1,000 bps) CRE40.66 STC floor
	secIRBAIn := ledger.SecuritizationPortfolioInput{
		PortfolioID:       req.PortfolioID + "-SEC-IRBA",
		ReportingCurrency: "USD",
		Tranches: []ledger.SecuritizationTrancheInput{
			{
				TrancheID:               "TR-CLO-EQUITY-00-04",
				PoolID:                  "POOL-G10-TRADEFIN-2026",
				Currency:                "USD",
				ExposureEADMinor:        equityEAD,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.00,
				DetachmentPoint:         0.04,
				EffectiveMaturityYears:  3.0,
				IsSTC:                   false,
				KIRB:                    0.05,
				EffectivePoolExposuresN: 45,
				PoolExposureWeightedLGD: 0.35,
			},
			{
				TrancheID:               "TR-CLO-MEZZ-04-14",
				PoolID:                  "POOL-G10-TRADEFIN-2026",
				Currency:                "USD",
				ExposureEADMinor:        mezzEAD,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.04,
				DetachmentPoint:         0.14,
				EffectiveMaturityYears:  3.0,
				IsSTC:                   false,
				KIRB:                    0.05,
				EffectivePoolExposuresN: 45,
				PoolExposureWeightedLGD: 0.35,
			},
			{
				TrancheID:               "TR-CLO-SENIOR-STC-14-100",
				PoolID:                  "POOL-G10-TRADEFIN-2026",
				Currency:                "USD",
				ExposureEADMinor:        seniorEAD,
				Approach:                ledger.SecApproachIRBA,
				PoolType:                ledger.SecPoolWholesale,
				AttachmentPoint:         0.14,
				DetachmentPoint:         1.00,
				EffectiveMaturityYears:  3.0,
				IsSTC:                   true,
				KIRB:                    0.05,
				EffectivePoolExposuresN: 45,
				PoolExposureWeightedLGD: 0.35,
			},
		},
	}
	secIRBARep, err := ledger.ComputeBaselSecuritizationRWA(secIRBAIn)
	if err != nil {
		return Wave10BaselSecuritizationFloorPillar{}, fmt.Errorf("ComputeBaselSecuritizationRWA(SEC-IRBA): %w", err)
	}

	// Non-STC Senior control tranche on identical pool [0.14, 1.00] to verify 10% STC floor < 15% non-STC floor.
	nonSTCSeniorCtrl, err := ledger.ComputeSecuritizationTrancheRWA(ledger.SecuritizationTrancheInput{
		TrancheID:               "TR-CLO-SENIOR-NONSTC-CTRL",
		PoolID:                  "POOL-G10-TRADEFIN-2026",
		Currency:                "USD",
		ExposureEADMinor:        seniorEAD,
		Approach:                ledger.SecApproachIRBA,
		PoolType:                ledger.SecPoolWholesale,
		AttachmentPoint:         0.14,
		DetachmentPoint:         1.00,
		EffectiveMaturityYears:  3.0,
		IsSTC:                   false,
		KIRB:                    0.05,
		EffectivePoolExposuresN: 45,
		PoolExposureWeightedLGD: 0.35,
	})
	if err != nil {
		return Wave10BaselSecuritizationFloorPillar{}, fmt.Errorf("ComputeSecuritizationTrancheRWA(non-STC ctrl): %w", err)
	}

	// 1B. SEC-SA (CRE41) Standardized counterpart on the same 3 tranches (K_SA=6.0%, W=2.0% -> K_A=6.88%).
	secSAIn := ledger.SecuritizationPortfolioInput{
		PortfolioID:       req.PortfolioID + "-SEC-SA",
		ReportingCurrency: "USD",
		Tranches: []ledger.SecuritizationTrancheInput{
			{
				TrancheID:              "TR-CLO-EQUITY-00-04",
				PoolID:                 "POOL-G10-TRADEFIN-2026",
				Currency:               "USD",
				ExposureEADMinor:       equityEAD,
				Approach:               ledger.SecApproachSA,
				PoolType:               ledger.SecPoolWholesale,
				AttachmentPoint:        0.00,
				DetachmentPoint:        0.04,
				EffectiveMaturityYears: 3.0,
				IsSTC:                  false,
				KSA:                    0.06,
				DelinquencyRatioW:      0.02,
			},
			{
				TrancheID:              "TR-CLO-MEZZ-04-14",
				PoolID:                 "POOL-G10-TRADEFIN-2026",
				Currency:               "USD",
				ExposureEADMinor:       mezzEAD,
				Approach:               ledger.SecApproachSA,
				PoolType:               ledger.SecPoolWholesale,
				AttachmentPoint:        0.04,
				DetachmentPoint:        0.14,
				EffectiveMaturityYears: 3.0,
				IsSTC:                  false,
				KSA:                    0.06,
				DelinquencyRatioW:      0.02,
			},
			{
				TrancheID:              "TR-CLO-SENIOR-STC-14-100",
				PoolID:                 "POOL-G10-TRADEFIN-2026",
				Currency:               "USD",
				ExposureEADMinor:       seniorEAD,
				Approach:               ledger.SecApproachSA,
				PoolType:               ledger.SecPoolWholesale,
				AttachmentPoint:        0.14,
				DetachmentPoint:        1.00,
				EffectiveMaturityYears: 3.0,
				IsSTC:                  true,
				KSA:                    0.06,
				DelinquencyRatioW:      0.02,
			},
		},
	}
	secSARep, err := ledger.ComputeBaselSecuritizationRWA(secSAIn)
	if err != nil {
		return Wave10BaselSecuritizationFloorPillar{}, fmt.Errorf("ComputeBaselSecuritizationRWA(SEC-SA): %w", err)
	}

	irbaEq := secIRBARep.Tranches[0]
	irbaMezz := secIRBARep.Tranches[1]
	irbaSen := secIRBARep.Tranches[2]

	saEq := secSARep.Tranches[0]
	saMezz := secSARep.Tranches[1]
	saSen := secSARep.Tranches[2]

	stcFloorOK := irbaSen.RiskWeightBps == 1_000 &&
		saSen.RiskWeightBps == 1_000 &&
		nonSTCSeniorCtrl.RiskWeightBps == 1_500 &&
		irbaSen.RiskWeightBps < nonSTCSeniorCtrl.RiskWeightBps
	monoIRBAOK := irbaSen.RiskWeightBps < irbaMezz.RiskWeightBps &&
		irbaMezz.RiskWeightBps < irbaEq.RiskWeightBps &&
		irbaEq.RiskWeightBps == 125_000
	monoSAOK := saSen.RiskWeightBps < saMezz.RiskWeightBps &&
		saMezz.RiskWeightBps < saEq.RiskWeightBps &&
		saEq.RiskWeightBps == 125_000
	saExceedsIRBA := secSARep.TotalRWAMinor > secIRBARep.TotalRWAMinor

	// 2. Basel III RBC25 Consolidated 72.5% Output Floor & RBC30 Maximum Distributable Amount (MDA) Stack.
	floorInput := ledger.BaselOutputFloorCapitalInput{
		EntityID:          req.EntityID,
		ReportingCurrency: "USD",
		ModelledRWA: ledger.BaselModelledRWAComponents{
			CreditIRB:          22_000_000_000_00, // USD 22.00B
			MarketIMA_FRTB:     4_500_000_000_00,  // USD 4.50B
			CVA:                1_800_000_000_00,  // USD 1.80B
			SecuritizationIRBA: secIRBARep.TotalRWAMinor,
			OpRiskSMA:          3_200_000_000_00, // USD 3.20B
		},
		StandardizedRWA: ledger.BaselStandardizedRWAComponents{
			CreditSA:         42_000_000_000_00, // USD 42.00B
			MarketSA:         7_800_000_000_00,  // USD 7.80B
			CVASA:            2_900_000_000_00,  // USD 2.90B
			SecuritizationSA: secSARep.TotalRWAMinor,
			OpRiskSMA:        3_200_000_000_00, // USD 3.20B
		},
		FloorRate:                 ledger.BaselFinalOutputFloorRate, // 72.5% (7250 bps)
		CET1Minor:                 req.CET1CapitalUSDMinor,
		AT1Minor:                  1_000_000_000_00, // USD 1.00B AT1
		Tier2Minor:                1_400_000_000_00, // USD 1.40B Tier 2
		CapitalConservationBuffer: 0.025,            // 2.5% CCB
		CountercyclicalBuffer:     0.005,            // 0.5% CCyB
		GSIBBuffer:                0.015,            // 1.5% G-SIB surcharge (CBR = 4.5%)
		Pillar2CET1Requirement:    0.010,            // 1.0% Pillar 2 CET1
	}
	floorRep, err := ledger.ComputeBaselOutputFloorCapitalStack(floorInput)
	if err != nil {
		return Wave10BaselSecuritizationFloorPillar{}, fmt.Errorf("ComputeBaselOutputFloorCapitalStack: %w", err)
	}

	// Stressed CET1 control stack: dip CET1 into 3rd quartile (62.5% of CBR above Pillar 1+2 min) -> 40% MDA payout factor.
	stressedInput := floorInput
	stressedInput.EntityID = req.EntityID + "-MDA-STRESS"
	// Min CET1 = 5.5% of FlooredRWA (with plenty of AT1/T2); 62.5% of 4.5% CBR = 2.8125% -> 8.3125% of FlooredRWA.
	stressedInput.CET1Minor = (floorRep.FlooredRWA * 83125) / 1_000_000
	stressedRep, err := ledger.ComputeBaselOutputFloorCapitalStack(stressedInput)
	if err != nil {
		return Wave10BaselSecuritizationFloorPillar{}, fmt.Errorf("ComputeBaselOutputFloorCapitalStack(stressed): %w", err)
	}

	return Wave10BaselSecuritizationFloorPillar{
		SecIRBAPortfolio:                 secIRBARep,
		SecSAPortfolio:                   secSARep,
		NonSTCSeniorControlRiskWeightBps: nonSTCSeniorCtrl.RiskWeightBps,
		SeniorSTCRiskWeightBps:           irbaSen.RiskWeightBps,
		MezzanineIRBARiskWeightBps:       irbaMezz.RiskWeightBps,
		EquityIRBARiskWeightBps:          irbaEq.RiskWeightBps,
		SeniorSTCFloor10PctVerified:      stcFloorOK,
		MonotoneSubordinationIRBAOK:      monoIRBAOK,
		MonotoneSubordinationSAOK:        monoSAOK,
		SecSAExceedsSecIRBARWA:           saExceedsIRBA,
		OutputFloorCapitalStack:          floorRep,
		StressedMDACapitalStack:          stressedRep,
		OutputFloor725BindingOK:          floorRep.FloorRateBps == 7_250 && floorRep.IsFloorBinding && floorRep.OutputFloorAddOn > 0 && floorRep.FlooredRWA == floorRep.FlooredStandardizedBenchmark,
		MDAHeadroomPositiveOK:            floorRep.Pillar1MinimumsCompliant && !floorRep.MDARestrictionTriggered && floorRep.MDATriggerHeadroomMinor > 0 && floorRep.MDADistributableFactorPct == 100,
		StressedMDARestrictionVerifiedOK: stressedRep.Pillar1MinimumsCompliant && stressedRep.MDARestrictionTriggered && stressedRep.MDADistributableFactorPct == 40,
	}, nil
}

// ============================================================================
// Pillar 2: Cunningham Network Simplex + ISO 20022 colr.016/semt.002 +
//           4-Way Interleaved rANS + Re-Pair SLPIndex + Ukkonen + DoubleArrayAC
// ============================================================================

// computeSovereignISIN derives the exact ISO 6166 Luhn check digit for an 11-char alphanumeric stem.
func computeSovereignISIN(stem11 string) string {
	var digits []int
	for i := 0; i < len(stem11); i++ {
		ch := stem11[i]
		if ch >= '0' && ch <= '9' {
			digits = append(digits, int(ch-'0'))
		} else {
			val := int(ch-'A') + 10
			digits = append(digits, val/10, val%10)
		}
	}
	sum := 0
	// Rightmost payload digit is multiplied by 2 in ISO 6166 Luhn (since check digit will be at position 1 from right).
	double := true
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if double {
			d *= 2
			if d > 9 {
				d = d/10 + d%10
			}
		}
		sum += d
		double = !double
	}
	check := (10 - (sum % 10)) % 10
	return stem11 + string(rune('0'+check))
}

func evalWave10SimplexCustodyAndCompression(req Wave10SecuritizationFloorCWTMLSRequest) (Wave10SimplexCustodyCompressionPillar, error) {
	// 1. Cunningham Strongly-Feasible Spanning-Tree Primal Network Simplex across 6 G10 correspondent hubs:
	//    0: NYC_FEDWIRE_CLS (+s1), 1: FRA_TARGET2_HUB (+s2), 2: LON_CHAPS_BRIDGE (0),
	//    3: ZRH_SIC_BRIDGE (0),   4: TYO_BOJNET_SINK (-d1), 5: SGP_MEPS_SINK (-d2).
	// Scale flow units in $1,000 blocks so OptimalCost fits comfortably with zero risk of int64 overflow on huge inputs.
	unitScale := int64(100_00) // $1,000.00 minor units per flow unit
	s1 := req.NostroTransferSupplyMinor / unitScale
	if s1 < 80 {
		s1 = 80
	}
	s2 := s1 / 2
	totalSupply := s1 + s2
	d1 := totalSupply / 2
	d2 := totalSupply - d1
	nycLonFloor := s1 / 8

	simplexProb := networksimplex.NetworkSimplexProblem{
		NumNodes: 6,
		Supply:   []int64{s1, s2, 0, 0, -d1, -d2},
		Arcs: []networksimplex.NetworkSimplexArc{
			{Tail: 0, Head: 2, LowerBound: nycLonFloor, Capacity: (s1 * 3) / 4, UnitCost: 4, Label: "NYC_FEDWIRE->LON_CHAPS_CLS"},
			{Tail: 0, Head: 3, LowerBound: 0, Capacity: (s1 * 3) / 4, UnitCost: 6, Label: "NYC_FEDWIRE->ZRH_SIC_SWAP"},
			{Tail: 0, Head: 4, LowerBound: 0, Capacity: s1 / 2, UnitCost: 11, Label: "NYC_FEDWIRE->TYO_BOJNET_DIRECT"},
			{Tail: 1, Head: 2, LowerBound: 0, Capacity: s2, UnitCost: 3, Label: "FRA_TARGET2->LON_CHAPS_PVP"},
			{Tail: 1, Head: 3, LowerBound: 0, Capacity: s2, UnitCost: 2, Label: "FRA_TARGET2->ZRH_SIC_PVP"},
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: s1, UnitCost: 2, Label: "LON_CHAPS->ZRH_SIC_BRIDGE"},
			{Tail: 2, Head: 4, LowerBound: 0, Capacity: d1, UnitCost: 5, Label: "LON_CHAPS->TYO_BOJNET_CLS"},
			{Tail: 3, Head: 5, LowerBound: 0, Capacity: d2, UnitCost: 4, Label: "ZRH_SIC->SGP_MEPS_CLS"},
			{Tail: 2, Head: 5, LowerBound: 0, Capacity: d2, UnitCost: 7, Label: "LON_CHAPS->SGP_MEPS_CORR"},
		},
	}
	simplexRes, err := networksimplex.SolveNetworkSimplex(simplexProb)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("SolveNetworkSimplex: %w", err)
	}
	csErr := networksimplex.VerifyComplementarySlackness(simplexRes)
	dualityGap := simplexRes.OptimalCost - simplexRes.DualObjective
	lowerBoundOK := len(simplexRes.Flows) > 0 && simplexRes.Flows[0] >= nycLonFloor

	// 2A. ISO 20022 colr.016.001.05 Triparty Collateral & Exposure Valuation Report.
	fixedValuationTime := time.Date(2026, 11, 16, 17, 0, 0, 0, time.UTC)
	isinUST := computeSovereignISIN("US912828ZT0")
	isinBund := computeSovereignISIN("DE000110239")
	isinGilt := computeSovereignISIN("GB00BDRHNP0")

	colrIn := ledger.CollateralAndExposureReportV05{
		ReportID:            "COLR016-G10-TRIPARTY-20261116",
		ReportDateTime:      fixedValuationTime,
		ValuationDate:       "2026-11-16",
		Frequency:           "DAIL",
		AgreementID:         "GMRA-G10-CLS-TRIPARTY-01",
		CollateralAccountID: "SFK-IRVT-RAWG-9901",
		ValuationCurrency:   "USD",
		CollateralGiverBIC:  InstitutionBIC,
		CollateralGiverName: InstitutionName,
		CollateralTakerBIC:  "DEUTDEFFXXX",
		CollateralTakerName: "Deutsche Bank AG Frankfurt",
		TripartyAgentBIC:    "IRVTUS3NXXX",
		TripartyAgentName:   "BNY Mellon Triparty Custody",
		RequiredMarginMinor: 72_000_000_00, // USD 72.00M required margin
		CollateralLots: []ledger.Colr016CollateralLot{
			{
				CollateralID:          "LOT-01-UST-10Y",
				AssetType:             "SECU",
				ISIN:                  isinUST,
				Description:           "US Treasury 4.125% 2036 HQLA Level 1",
				SafekeepingAccountID:  "SFK-IRVT-RAWG-9901",
				QuantityUnits:         380_000,
				LotCurrency:           "USD",
				GrossMarketValueMinor: 38_000_000_00,
				FXRateScaled:          ledger.FXRateScale,
				HaircutBps:            200, // 2.0% -> $37,240,000.00
			},
			{
				CollateralID:          "LOT-02-DBR-BUND",
				AssetType:             "SECU",
				ISIN:                  isinBund,
				Description:           "Bundesrepublik 2.50% Bund HQLA Level 1",
				SafekeepingAccountID:  "SFK-IRVT-RAWG-9901",
				QuantityUnits:         200_000,
				LotCurrency:           "EUR",
				GrossMarketValueMinor: 20_000_000_00,
				FXRateScaled:          108_500_000, // 1.0850 USD/EUR -> $21,700,000.00 gross
				HaircutBps:            250,         // 2.5% -> $21,157,500.00
			},
			{
				CollateralID:          "LOT-03-UKT-GILT",
				AssetType:             "SECU",
				ISIN:                  isinGilt,
				Description:           "UK Gilt 3.75% 2031 HQLA Level 1",
				SafekeepingAccountID:  "SFK-IRVT-RAWG-9901",
				QuantityUnits:         120_000,
				LotCurrency:           "GBP",
				GrossMarketValueMinor: 12_000_000_00,
				FXRateScaled:          126_800_000, // 1.2680 USD/GBP -> $15,216,000.00 gross
				HaircutBps:            300,         // 3.0% -> $14,759,520.00
			},
			{
				CollateralID:          "LOT-04-USD-CASH",
				AssetType:             "CASH",
				Description:           "USD Fedwire Triparty Cash Buffer",
				LotCurrency:           "USD",
				GrossMarketValueMinor: 3_500_000_00,
				FXRateScaled:          ledger.FXRateScale,
				HaircutBps:            0, // 0% -> $3,500,000.00
			},
		},
	}
	colrEval, err := ledger.EvaluateTripartyCollateralValuation(colrIn)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("EvaluateTripartyCollateralValuation: %w", err)
	}
	colrXML, err := ledger.MarshalISO20022Colr016XML(colrEval)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("MarshalISO20022Colr016XML: %w", err)
	}
	parsedColr, err := ledger.ParseISO20022Colr016XML(colrXML)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("ParseISO20022Colr016XML: %w", err)
	}
	colrRoundTripOK := parsedColr.CollateralStatus == "SURPLUS" &&
		parsedColr.TotalPostHaircutCollateralMinor == colrEval.TotalPostHaircutCollateralMinor &&
		parsedColr.MarginSurplusDeficitMinor == colrEval.MarginSurplusDeficitMinor &&
		parsedColr.MarginSurplusDeficitMinor > 0

	// 2B. ISO 20022 semt.002.001.11 CustodyStatementOfHoldingsV11 & ISIN Sub-Balance Reconciliation.
	semtStmt := &ledger.CustodyStatementOfHoldingsV11{
		StatementID:          "SEMT002-IRVT-RAWG-20261116",
		CreationDateTime:     fixedValuationTime.Add(5 * time.Minute),
		StatementDate:        "2026-11-16",
		AccountOwnerBIC:      InstitutionBIC,
		AccountOwnerName:     InstitutionName,
		CustodianBIC:         "IRVTUS3NXXX",
		CustodianName:        "BNY Mellon Triparty Custody",
		SafekeepingAccountID: "SFK-IRVT-RAWG-9901",
		ReportingCurrency:    "USD",
		AuditedStatement:     true,
		Holdings: []ledger.Semt002SecurityHolding{
			{
				ISIN:              isinUST,
				Description:       "US Treasury 4.125% 2036 HQLA Level 1",
				SettledUnits:      500_000,
				AvailableUnits:    120_000,
				PledgedUnits:      380_000,
				UnitPriceMinor:    100_00,
				PriceCurrency:     "USD",
				HoldingValueMinor: 50_000_000_00,
			},
			{
				ISIN:              isinBund,
				Description:       "Bundesrepublik 2.50% Bund HQLA Level 1",
				SettledUnits:      300_000,
				AvailableUnits:    100_000,
				PledgedUnits:      200_000,
				UnitPriceMinor:    100_00,
				PriceCurrency:     "EUR",
				HoldingValueMinor: 32_550_000_00,
			},
			{
				ISIN:              isinGilt,
				Description:       "UK Gilt 3.75% 2031 HQLA Level 1",
				SettledUnits:      200_000,
				AvailableUnits:    80_000,
				PledgedUnits:      120_000,
				UnitPriceMinor:    100_00,
				PriceCurrency:     "GBP",
				HoldingValueMinor: 25_360_000_00,
			},
		},
	}
	semtXML, err := ledger.MarshalISO20022Semt002XML(semtStmt)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("MarshalISO20022Semt002XML: %w", err)
	}
	parsedSemt, err := ledger.ParseISO20022Semt002XML(semtXML)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("ParseISO20022Semt002XML: %w", err)
	}
	semtRoundTripOK := parsedSemt.TotalHoldingsValueMinor == (50_000_000_00+32_550_000_00+25_360_000_00) &&
		len(parsedSemt.Holdings) == 3

	ledgerBooksExact := []ledger.LedgerCustodyPosition{
		{ISIN: isinUST, SettledUnits: 500_000, AvailableUnits: 120_000, PledgedUnits: 380_000, BookValueMinor: 50_000_000_00},
		{ISIN: isinBund, SettledUnits: 300_000, AvailableUnits: 100_000, PledgedUnits: 200_000, BookValueMinor: 32_550_000_00},
		{ISIN: isinGilt, SettledUnits: 200_000, AvailableUnits: 80_000, PledgedUnits: 120_000, BookValueMinor: 25_360_000_00},
	}
	exactRecon, err := ledger.ReconcileCustodyHoldings(parsedSemt, ledgerBooksExact)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("ReconcileCustodyHoldings(exact): %w", err)
	}

	// Also verify T+1 DvP unsettled trade-date vs. settlement-date timing classification (SETTLEMENT_TIMING_DIFF).
	semtPending := *parsedSemt
	semtPending.Holdings = append([]ledger.Semt002SecurityHolding(nil), parsedSemt.Holdings...)
	for i := range semtPending.Holdings {
		if semtPending.Holdings[i].ISIN == isinUST {
			semtPending.Holdings[i].PendingReceiveUnits = 25_000 // Unsettled inbound DvP at custodian
		}
	}
	ledgerTradeDateBooks := []ledger.LedgerCustodyPosition{
		{ISIN: isinUST, SettledUnits: 525_000, AvailableUnits: 145_000, PledgedUnits: 380_000, BookValueMinor: 50_000_000_00},
		{ISIN: isinBund, SettledUnits: 300_000, AvailableUnits: 100_000, PledgedUnits: 200_000, BookValueMinor: 32_550_000_00},
		{ISIN: isinGilt, SettledUnits: 200_000, AvailableUnits: 80_000, PledgedUnits: 120_000, BookValueMinor: 25_360_000_00},
	}
	timingRecon, err := ledger.ReconcileCustodyHoldings(&semtPending, ledgerTradeDateBooks)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("ReconcileCustodyHoldings(timing): %w", err)
	}

	// 3A. Build multi-snapshot ISO 20022 colr.016 + semt.002 XML Custody Blotter & compress via 4-way interleaved rANS.
	var blotterBuf bytes.Buffer
	for snapIdx := 1; snapIdx <= 4; snapIdx++ {
		_, _ = fmt.Fprintf(&blotterBuf, "<!-- ISO20022-TRIPARTY-SNAPSHOT-%02d -->\n", snapIdx)
		blotterBuf.Write(colrXML)
		blotterBuf.WriteByte('\n')
		blotterBuf.Write(semtXML)
		blotterBuf.WriteByte('\n')
	}
	blotterBytes := blotterBuf.Bytes()

	ransStream, err := arithcode.InterleavedRANSEncode(blotterBytes, 12)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("InterleavedRANSEncode: %w", err)
	}
	ransDecoded, err := arithcode.InterleavedRANSDecode(ransStream)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("InterleavedRANSDecode: %w", err)
	}
	ransExactOK := bytes.Equal(ransDecoded, blotterBytes) && len(ransStream) < len(blotterBytes)
	ransRatio := math.Round((float64(len(ransStream))/float64(len(blotterBytes)))*1e6) / 1e6

	// 3B. Larsson-Sadakane / Larsson-Moffat Re-Pair SLPIndex with O(h) random-access ISIN extraction without full decompression!
	slpIdx, err := repair.BuildSLPIndex(blotterBytes)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("BuildSLPIndex: %w", err)
	}
	dagOK := slpIdx.VerifyDAG() == nil
	slpBin, err := slpIdx.MarshalBinary()
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("SLPIndex.MarshalBinary: %w", err)
	}
	reloadedSLP, err := repair.UnmarshalSLPIndex(slpBin)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("UnmarshalSLPIndex: %w", err)
	}
	slpStats := reloadedSLP.CompressionStats()
	slpStats.CompressionRatio = math.Round(slpStats.CompressionRatio*1e6) / 1e6

	targetISINs := []string{isinUST, isinBund, isinGilt}
	extractedISINs := make([]string, 0, len(targetISINs))
	isinRandomAccessOK := slpStats.SerializedBytes < slpStats.OriginalBytes
	for _, wantISIN := range targetISINs {
		off := bytes.Index(blotterBytes, []byte(wantISIN))
		if off < 0 {
			isinRandomAccessOK = false
			continue
		}
		sub, sErr := reloadedSLP.ExtractSubstring(off, len(wantISIN))
		b0, bErr := reloadedSLP.ByteAt(off)
		if sErr != nil || bErr != nil || string(sub) != wantISIN || b0 != wantISIN[0] {
			isinRandomAccessOK = false
		}
		extractedISINs = append(extractedISINs, string(sub))
	}

	// 3C. Ukkonen Online & Generalized Suffix Tree over streaming ISO 20022 colr.016 and semt.002 XML frames.
	ost := ukkonen.NewOnlineSuffixTree()
	ost.ExtendBytes(colrXML)
	ost.ExtendBytes(semtXML)
	ukkonenContainsOK := ost.Contains([]byte(isinUST)) &&
		ost.Contains([]byte(isinBund)) &&
		ost.Contains([]byte(isinGilt)) &&
		ost.Contains([]byte("IRVTUS3NXXX")) &&
		!ost.Contains([]byte("SANCIRTHXXX"))

	gst, err := ukkonen.BuildGeneralizedSuffixTree([][]byte{colrXML, semtXML})
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("BuildGeneralizedSuffixTree: %w", err)
	}
	sharedMotif, sharedDocs := gst.LongestCommonSubstringK(2)
	if len(sharedDocs) < 2 {
		ukkonenContainsOK = false
	}

	// 3D. Zero-Allocation CompiledDoubleArrayAC multi-pattern BIC + ISIN + OFAC sanctions watchlist scan.
	watchPatterns := []string{
		InstitutionBIC, // 0: G10 owner
		"DEUTDEFFXXX",  // 1: G10 taker
		"IRVTUS3NXXX",  // 2: G10 triparty custodian
		isinUST,        // 3: HQLA ISIN 1
		isinBund,       // 4: HQLA ISIN 2
		isinGilt,       // 5: HQLA ISIN 3
		"SANCIRTHXXX",  // 6: Sanctions watchlist BIC 1
		"SANCRUMMXXX",  // 7: Sanctions watchlist BIC 2
		"BLCKKPJJXXX",  // 8: Sanctions watchlist BIC 3
	}
	daAC, err := aho.CompileDoubleArrayACStrings(watchPatterns)
	if err != nil {
		return Wave10SimplexCustodyCompressionPillar{}, fmt.Errorf("CompileDoubleArrayACStrings: %w", err)
	}
	var g10Hits, sanctionsHits int
	daAC.ScanCallback(blotterBytes, func(m aho.Match) bool {
		if m.PatternIndex >= 6 {
			sanctionsHits++
		} else {
			g10Hits++
		}
		return true
	})

	sanctionsProbeWire := []byte(`<CdtTrfTxInf><CdtrAgt><FinInstnId><BICFI>SANCRUMMXXX</BICFI></FinInstnId></CdtrAgt></CdtTrfTxInf>`)
	var probeSanctionDetected bool
	daAC.ScanCallback(sanctionsProbeWire, func(m aho.Match) bool {
		if m.PatternIndex >= 6 {
			probeSanctionDetected = true
			return false
		}
		return true
	})

	return Wave10SimplexCustodyCompressionPillar{
		SimplexResult:                    simplexRes,
		SimplexDualityGap:                dualityGap,
		SimplexComplementarySlacknessOK:  csErr == nil,
		SimplexLowerBoundHonoredOK:       lowerBoundOK,
		TripartyColr016Report:            parsedColr,
		Colr016XMLBytes:                  len(colrXML),
		Colr016RoundTripVerifiedOK:       colrRoundTripOK,
		CustodySemt002Statement:          parsedSemt,
		Semt002XMLBytes:                  len(semtXML),
		Semt002RoundTripVerifiedOK:       semtRoundTripOK,
		CustodyReconciliation:            exactRecon,
		TimingDiffReconciliation:         timingRecon,
		BlotterRawXMLBytes:               len(blotterBytes),
		InterleavedRANSCompressedBytes:   len(ransStream),
		InterleavedRANSCompressionRatio:  ransRatio,
		InterleavedRANSRoundTripExactOK:  ransExactOK,
		RePairSLPStats:                   slpStats,
		RePairSLPDAGVerifiedOK:           dagOK,
		RePairExtractedISINs:             extractedISINs,
		RePairRandomAccessISINExactOK:    isinRandomAccessOK,
		UkkonenOnlineContainsAllISINsOK:  ukkonenContainsOK,
		UkkonenGeneralizedSharedMotifLen: len(sharedMotif),
		DoubleArrayACG10CorrespondentHit: g10Hits,
		DoubleArrayACSanctionsBlotterHit: sanctionsHits,
		DoubleArrayACSanctionsProbeBlock: probeSanctionDetected,
	}, nil
}

// ============================================================================
// Pillar 3: SQLite v0.17.0 QUALIFY + LEFT JOIN LATERAL + CompressedZoneMapColumn
// ============================================================================

func evalWave10SQLiteQualifyLateralZoneMap(ctx context.Context, sqlitePath string) (Wave10SQLiteAnalyticalBlotterPillar, error) {
	wave10SQLiteMu.Lock()
	defer wave10SQLiteMu.Unlock()

	dbTarget := strings.TrimSpace(sqlitePath)
	if dbTarget == "" {
		dbTarget = ":memory:"
	} else if dbTarget != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbTarget), 0o755); err != nil {
			return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("mkdir sqlite dir: %w", err)
		}
	}

	eng, err := sqlite.OpenEngine(dbTarget)
	if err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("sqlite.OpenEngine: %w", err)
	}
	defer func() { _ = eng.Close() }()

	if _, err := eng.Exec(ctx, `
		DROP TABLE IF EXISTS wave10_fx_blotter_trades;
		DROP TABLE IF EXISTS wave10_collateral_haircut_schedules;
		DROP TABLE IF EXISTS wave10_counterparties;
		DROP TABLE IF EXISTS wave10_zonemap_segments;

		CREATE TABLE wave10_fx_blotter_trades (
			trade_id INTEGER PRIMARY KEY,
			currency_pair TEXT NOT NULL,
			counterparty_bic TEXT NOT NULL,
			notional_minor INTEGER NOT NULL,
			spread_bps INTEGER NOT NULL
		);

		CREATE TABLE wave10_counterparties (
			bic TEXT PRIMARY KEY,
			legal_name TEXT NOT NULL
		);

		CREATE TABLE wave10_collateral_haircut_schedules (
			schedule_id INTEGER PRIMARY KEY,
			counterparty_bic TEXT NOT NULL,
			asset_class TEXT NOT NULL,
			haircut_bps INTEGER NOT NULL,
			effective_epoch INTEGER NOT NULL
		);
	`); err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("wave10 DDL: %w", err)
	}

	if _, err := eng.Exec(ctx, `
		INSERT INTO wave10_fx_blotter_trades (trade_id, currency_pair, counterparty_bic, notional_minor, spread_bps) VALUES
			(101, 'EUR/USD', 'DEUTDEFFXXX', 4800000000, 4),
			(102, 'EUR/USD', 'BNPAFRPPXXX', 3100000000, 5),
			(103, 'EUR/USD', 'DEUTDEFFXXX', 1900000000, 3),
			(104, 'GBP/USD', 'BARCGB22XXX', 3900000000, 4),
			(105, 'GBP/USD', 'BARCGB22XXX', 2750000000, 5),
			(106, 'GBP/USD', 'BNPAFRPPXXX', 1200000000, 6),
			(107, 'USD/CHF', 'UBSWCHZH80A', 2900000000, 4),
			(108, 'USD/CHF', 'UBSWCHZH80A', 2100000000, 5),
			(109, 'USD/CHF', 'DEUTDEFFXXX', 950000000, 6),
			(110, 'USD/JPY', 'BOTKJPJTXXX', 5400000000, 3),
			(111, 'USD/JPY', 'BOTKJPJTXXX', 3600000000, 4),
			(112, 'USD/JPY', 'BARCGB22XXX', 1500000000, 5);

		INSERT INTO wave10_counterparties (bic, legal_name) VALUES
			('BARCGB22XXX', 'Barclays Bank PLC London'),
			('BOTKJPJTXXX', 'MUFG Bank Ltd Tokyo'),
			('CORPUS33XXX', 'Global Corporate Treasury LLC'),
			('DEUTDEFFXXX', 'Deutsche Bank AG Frankfurt');

		INSERT INTO wave10_collateral_haircut_schedules (schedule_id, counterparty_bic, asset_class, haircut_bps, effective_epoch) VALUES
			(1, 'DEUTDEFFXXX', 'DE_BUND_10Y', 300, 1763000000),
			(2, 'DEUTDEFFXXX', 'DE_BUND_10Y', 250, 1763250000),
			(3, 'BARCGB22XXX', 'UK_GILT_05Y', 350, 1763100000),
			(4, 'BARCGB22XXX', 'UK_GILT_05Y', 300, 1763280000),
			(5, 'BOTKJPJTXXX', 'JP_JGB_10Y', 450, 1762900000),
			(6, 'BOTKJPJTXXX', 'US_UST_10Y', 200, 1763300000);
	`); err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("seed wave10 tables: %w", err)
	}

	// 1. Native SQL QUALIFY: top-2 trades by notional_minor per currency_pair.
	qualifyQR, err := eng.Query(ctx, `
		SELECT
			currency_pair,
			trade_id,
			counterparty_bic,
			notional_minor,
			ROW_NUMBER() OVER (PARTITION BY currency_pair ORDER BY notional_minor DESC, trade_id ASC) AS pair_rank
		FROM wave10_fx_blotter_trades
		QUALIFY ROW_NUMBER() OVER (PARTITION BY currency_pair ORDER BY notional_minor DESC, trade_id ASC) <= 2
		ORDER BY currency_pair ASC, pair_rank ASC
	`)
	if err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("QUALIFY query: %w", err)
	}

	expectedQualify := []Wave10QualifyTopTradeRow{
		{CurrencyPair: "EUR/USD", TradeID: 101, CounterpartyBIC: "DEUTDEFFXXX", NotionalMinor: 4_800_000_000, PairRank: 1},
		{CurrencyPair: "EUR/USD", TradeID: 102, CounterpartyBIC: "BNPAFRPPXXX", NotionalMinor: 3_100_000_000, PairRank: 2},
		{CurrencyPair: "GBP/USD", TradeID: 104, CounterpartyBIC: "BARCGB22XXX", NotionalMinor: 3_900_000_000, PairRank: 1},
		{CurrencyPair: "GBP/USD", TradeID: 105, CounterpartyBIC: "BARCGB22XXX", NotionalMinor: 2_750_000_000, PairRank: 2},
		{CurrencyPair: "USD/CHF", TradeID: 107, CounterpartyBIC: "UBSWCHZH80A", NotionalMinor: 2_900_000_000, PairRank: 1},
		{CurrencyPair: "USD/CHF", TradeID: 108, CounterpartyBIC: "UBSWCHZH80A", NotionalMinor: 2_100_000_000, PairRank: 2},
		{CurrencyPair: "USD/JPY", TradeID: 110, CounterpartyBIC: "BOTKJPJTXXX", NotionalMinor: 5_400_000_000, PairRank: 1},
		{CurrencyPair: "USD/JPY", TradeID: 111, CounterpartyBIC: "BOTKJPJTXXX", NotionalMinor: 3_600_000_000, PairRank: 2},
	}

	qualifyRows := make([]Wave10QualifyTopTradeRow, 0, len(qualifyQR.Rows))
	qualifyParity := len(qualifyQR.Rows) == len(expectedQualify)
	for i, r := range qualifyQR.Rows {
		row := Wave10QualifyTopTradeRow{
			CurrencyPair:    r[0].AsString(),
			TradeID:         r[1].Int64(),
			CounterpartyBIC: r[2].AsString(),
			NotionalMinor:   r[3].Int64(),
			PairRank:        r[4].Int64(),
		}
		qualifyRows = append(qualifyRows, row)
		if i < len(expectedQualify) && row != expectedQualify[i] {
			qualifyParity = false
		}
	}

	// 2. Native SQL LEFT JOIN LATERAL: correlated top-1 latest collateral haircut schedule per counterparty
	//    (including NULL-preservation for uncollateralized CORPUS33XXX).
	lateralQR, err := eng.Query(ctx, `
		SELECT
			cp.bic,
			cp.legal_name,
			COALESCE(h.asset_class, 'UNCOLLATERALIZED') AS latest_asset_class,
			COALESCE(h.haircut_bps, 1000) AS latest_haircut_bps,
			COALESCE(h.effective_epoch, 0) AS effective_epoch
		FROM wave10_counterparties cp
		LEFT JOIN LATERAL (
			SELECT s.asset_class, s.haircut_bps, s.effective_epoch
			FROM wave10_collateral_haircut_schedules s
			WHERE s.counterparty_bic = cp.bic
			ORDER BY s.effective_epoch DESC
			LIMIT 1
		) h ON 1 = 1
		ORDER BY cp.bic ASC
	`)
	if err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("LEFT JOIN LATERAL query: %w", err)
	}

	expectedLateral := []Wave10LateralHaircutRow{
		{CounterpartyBIC: "BARCGB22XXX", LegalName: "Barclays Bank PLC London", LatestAssetClass: "UK_GILT_05Y", LatestHaircutBps: 300, EffectiveEpoch: 1763280000},
		{CounterpartyBIC: "BOTKJPJTXXX", LegalName: "MUFG Bank Ltd Tokyo", LatestAssetClass: "US_UST_10Y", LatestHaircutBps: 200, EffectiveEpoch: 1763300000},
		{CounterpartyBIC: "CORPUS33XXX", LegalName: "Global Corporate Treasury LLC", LatestAssetClass: "UNCOLLATERALIZED", LatestHaircutBps: 1000, EffectiveEpoch: 0},
		{CounterpartyBIC: "DEUTDEFFXXX", LegalName: "Deutsche Bank AG Frankfurt", LatestAssetClass: "DE_BUND_10Y", LatestHaircutBps: 250, EffectiveEpoch: 1763250000},
	}
	lateralRows := make([]Wave10LateralHaircutRow, 0, len(lateralQR.Rows))
	lateralParity := len(lateralQR.Rows) == len(expectedLateral)
	nullPreserved := false
	for i, r := range lateralQR.Rows {
		row := Wave10LateralHaircutRow{
			CounterpartyBIC:  r[0].AsString(),
			LegalName:        r[1].AsString(),
			LatestAssetClass: r[2].AsString(),
			LatestHaircutBps: r[3].Int64(),
			EffectiveEpoch:   r[4].Int64(),
		}
		if row.CounterpartyBIC == "CORPUS33XXX" && row.LatestAssetClass == "UNCOLLATERALIZED" && row.EffectiveEpoch == 0 {
			nullPreserved = true
		}
		lateralRows = append(lateralRows, row)
		if i < len(expectedLateral) && row != expectedLateral[i] {
			lateralParity = false
		}
	}

	// 3. CompressedZoneMapColumn: 4,096 historical FX ticks partitioned into 32 blocks of 128 rows;
	//    hot CLS settlement window spans 200 ticks across 2 blocks -> 30 / 32 (93.75% > 90%) cold blocks skipped!
	const totalTicks = 4096
	const blockSize = 128
	const baseEpoch int64 = 1_763_000_000
	rowIDs := make([]int64, totalTicks)
	tickEpochs := make([]int64, totalTicks)
	for i := 0; i < totalTicks; i++ {
		rowIDs[i] = int64(i + 1)
		tickEpochs[i] = baseEpoch + int64(i)*10
	}
	zmCol, err := sqlite.BuildInt64ZoneMapColumn(rowIDs, tickEpochs, nil, sqlite.ZoneMapConfig{
		BlockSize:  blockSize,
		ColumnName: "tick_epoch",
	})
	if err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("BuildInt64ZoneMapColumn: %w", err)
	}
	if err := sqlite.PersistZoneMapShadowSegment(ctx, eng, "wave10_zonemap_segments", "fx_ticks_epoch_v1150", zmCol); err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("PersistZoneMapShadowSegment: %w", err)
	}
	reloadedZM, err := sqlite.LoadZoneMapShadowSegment(ctx, eng, "wave10_zonemap_segments", "fx_ticks_epoch_v1150")
	if err != nil {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("LoadZoneMapShadowSegment: %w", err)
	}

	// Target ticks [3840 .. 4039] (200 ticks inside blocks 30 and 31 -> blocks 0..29 [30/32 = 93.75%] skipped!).
	winLow := baseEpoch + 3840*10
	winHigh := baseEpoch + 4039*10
	memHits, memStats := zmCol.FilterRowIDs(sqlite.ZoneMapRangeInt64(winLow, winHigh))
	diskHits, diskStats := reloadedZM.FilterRowIDs(sqlite.ZoneMapRangeInt64(winLow, winHigh))

	skipRatioPct := math.Round(diskStats.SkipRatio()*10000) / 100
	reloadExactOK := len(diskHits) == 200 &&
		reflect.DeepEqual(memHits, diskHits) &&
		memStats.BlocksSkipped == diskStats.BlocksSkipped &&
		diskHits[0] == 3841 &&
		diskHits[len(diskHits)-1] == 4040

	icQR, err := eng.Query(ctx, `PRAGMA integrity_check`)
	if err != nil || len(icQR.Rows) == 0 {
		return Wave10SQLiteAnalyticalBlotterPillar{}, fmt.Errorf("PRAGMA integrity_check: %w", err)
	}
	icMsg := icQR.Rows[0][0].AsString()

	return Wave10SQLiteAnalyticalBlotterPillar{
		QualifyTop2Rows:            qualifyRows,
		QualifyReferenceParityOK:   qualifyParity,
		LateralCounterpartyRows:    lateralRows,
		LateralNullPreservedOK:     nullPreserved,
		LateralScheduleParityOK:    lateralParity,
		ZoneMapScanStats:           diskStats,
		ZoneMapColdSkipRatioPct:    skipRatioPct,
		ZoneMapOver90PctSkippedOK:  diskStats.SkipRatio() > 0.90,
		ZoneMapShadowReloadExactOK: reloadExactOK,
		IntegrityCheckResult:       icMsg,
		IntegrityCheckOK:           icMsg == "ok",
	}, nil
}

// ============================================================================
// Pillar 4: Zero-Trust CWT-PoP + JARM + Hardware Passkey + 4-Dealer MLS + CQRS
// ============================================================================

func deterministicEd25519KeyPair(domainLabel string) (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte("rawgo-fx-wave10-v1150:" + domainLabel))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func buildRawWebAuthnAssertionAuthData(rpID string, flags byte, signCount uint32) []byte {
	out := make([]byte, 37)
	rpHash := sha256.Sum256([]byte(rpID))
	copy(out[0:32], rpHash[:])
	out[32] = flags
	binary.BigEndian.PutUint32(out[33:37], signCount)
	return out
}

func evalWave10ZeroTrustCWTPoPJARMPasskeyMLS(
	ctx context.Context,
	req Wave10SecuritizationFloorCWTMLSRequest,
) (Wave10ZeroTrustCWTPoPMLSPillar, error) {
	fixedNow := time.Date(2026, 11, 16, 17, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	issuerPub, issuerPriv := deterministicEd25519KeyPair("idp-cwt-jarm-issuer-ed25519")
	holderPub, holderPriv := deterministicEd25519KeyPair("dealer-elena-cwt-pop-holder-ed25519")
	_, roguePriv := deterministicEd25519KeyPair("rogue-dealer-attacker-ed25519")

	// 1. RFC 8747 CWT-PoP Dealer Wire Instruction + jwt CWT & COSE_Encrypt0 cross-verification.
	const (
		cwtIssuer   = "https://idp.treasury.rawgo.internal"
		cwtSubject  = "dealer:elena.vance"
		cwtAudience = "https://cls-wire.treasury.rawgo.internal"
		targetURI   = "https://cls-wire.treasury.rawgo.internal/api/treasury/securitization-floor-cwt-mls"
		wireNonce   = "cls-wire-nonce-20261116-0001"
	)
	cwtCTI := []byte("cwt-fx-wire-1150")
	popCTI := []byte("pop-fx-wire-1150")

	issuedCWT, err := auth.IssuePoPCWT(auth.PoPCWTIssueOptions{
		Issuer:           cwtIssuer,
		Subject:          cwtSubject,
		Audience:         cwtAudience,
		Scope:            "fx:wire:high_value fx:custody:triparty",
		CTI:              cwtCTI,
		IssuedAt:         fixedNow,
		TTL:              10 * time.Minute,
		IssuerSigner:     issuerPriv,
		IssuerKeyID:      "fx-idp-cose-ed25519-1",
		HolderPublicKey:  holderPub,
		ConfirmationMode: auth.CWTConfirmationCOSEKey,
		WrapCBORTags:     true,
		ExtraClaims: map[int64]any{
			-70001: req.HighValueWireUSDMinor,
			-70002: req.EntityID,
		},
	})
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("IssuePoPCWT: %w", err)
	}

	// Cross-verify the issued CWT with primitives/jwt RFC 8392/8747/9679 CWT & COSE_Key validator!
	issuerCOSEKey, err := jwt.NewCOSEOKPKey([]byte("fx-idp-cose-ed25519-1"), nil, issuerPub)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("NewCOSEOKPKey(issuer): %w", err)
	}
	holderCOSEKey, err := jwt.NewCOSEOKPKey(nil, nil, holderPub)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("NewCOSEOKPKey(holder): %w", err)
	}
	holderThumbJWT, err := jwt.COSEKeyThumbprint(holderCOSEKey)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("jwt.COSEKeyThumbprint: %w", err)
	}
	jwtVerifiedCWT, jwtVerifyErr := jwt.VerifyAndValidateCWT(issuedCWT.Raw, issuerCOSEKey, jwt.CWTValidationPolicy{
		AllowedAlgorithms:     []jwt.COSEAlgorithm{jwt.COSEAlgEdDSA},
		Issuer:                cwtIssuer,
		Audience:              cwtAudience,
		Subject:               cwtSubject,
		ExpectedCTI:           cwtCTI,
		RequireExpiresAt:      true,
		ExpectedPoPThumbprint: holderThumbJWT,
		Now:                   nowFn,
	})
	jwtCrossOK := jwtVerifyErr == nil &&
		jwtVerifiedCWT != nil &&
		bytes.Equal(holderThumbJWT, issuedCWT.HolderKeyThumbprint[:])

	// Deterministic COSE_Encrypt0 (A256GCM) confidential wire settlement payload envelope.
	symSeed := sha256.Sum256([]byte("rawgo-fx-wave10-cose-encrypt0-key"))
	ivHash := sha256.Sum256([]byte("rawgo-fx-wave10-cose-encrypt0-iv"))
	coseSymKey, err := jwt.NewCOSESymmetricKey([]byte("fx-wire-a256gcm-1"), jwt.COSEAlgA256GCM, symSeed[:])
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("NewCOSESymmetricKey: %w", err)
	}
	wirePlain := []byte(fmt.Sprintf(`{"entity_id":%q,"wire_usd_minor":%d,"rail":"CLS_PVP"}`, req.EntityID, req.HighValueWireUSDMinor))
	wireAAD := []byte("rawgo:fx:wave10:cose-encrypt0:v1")
	coseEnc0Bytes, err := jwt.EncryptCOSEEncrypt0(wirePlain, coseSymKey, wireAAD, jwt.COSEEncrypt0Options{
		IV:          ivHash[:12],
		ContentType: "application/fx-wire+json",
	})
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("EncryptCOSEEncrypt0: %w", err)
	}
	decPlain, decErr := jwt.DecryptCOSEEncrypt0(coseEnc0Bytes, coseSymKey, wireAAD)
	_, badAADErr := jwt.DecryptCOSEEncrypt0(coseEnc0Bytes, coseSymKey, []byte("tampered-aad"))
	coseEnc0OK := decErr == nil && bytes.Equal(decPlain, wirePlain) && errors.Is(badAADErr, jwt.ErrCOSEDecryptionFailed)

	// Holder PoP presentation & anti-replay / rogue-holder verification.
	popPres, err := auth.CreateCWTPoPPresentation(auth.CWTPoPPresentationOptions{
		CWT:          issuedCWT.Raw,
		HolderSigner: holderPriv,
		Audience:     cwtAudience,
		Nonce:        wireNonce,
		HTTPMethod:   http.MethodPost,
		TargetURI:    targetURI,
		CTI:          popCTI,
		IssuedAt:     fixedNow,
		TTL:          2 * time.Minute,
	})
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("CreateCWTPoPPresentation: %w", err)
	}
	popReplayCache := auth.NewCWTPoPReplayCache(256)
	popVerifyOpts := auth.CWTPoPVerifyOptions{
		TrustedIssuerKeys:   []crypto.PublicKey{issuerPub},
		ExpectedIssuer:      cwtIssuer,
		ExpectedCWTAudience: cwtAudience,
		ExpectedAudience:    cwtAudience,
		ExpectedNonce:       wireNonce,
		ExpectedHTTPMethod:  http.MethodPost,
		ExpectedTargetURI:   targetURI,
		ReplayCache:         popReplayCache,
		Now:                 nowFn,
	}
	verifiedPoP, popErr := auth.VerifyCWTPoPPresentation(popPres.Raw, popVerifyOpts)
	_, popReplayErr := auth.VerifyCWTPoPPresentation(popPres.Raw, popVerifyOpts)

	roguePres, err := auth.CreateCWTPoPPresentation(auth.CWTPoPPresentationOptions{
		CWT:          issuedCWT.Raw,
		HolderSigner: roguePriv,
		Audience:     cwtAudience,
		Nonce:        "cls-wire-nonce-rogue-0002",
		HTTPMethod:   http.MethodPost,
		TargetURI:    targetURI,
		CTI:          []byte("pop-fx-rogue-999"),
		IssuedAt:     fixedNow,
		TTL:          2 * time.Minute,
	})
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("CreateCWTPoPPresentation(rogue): %w", err)
	}
	_, rogueVerifyErr := auth.VerifyCWTPoPPresentation(roguePres.Raw, popVerifyOpts)

	// 2. OAuth 2.0 / FAPI 2.0 JARM Signed Authorization Response (`query.jwt`).
	const (
		jarmClientID = "cls-fx-dealer-terminal"
		jarmState    = "csrf-state-wave10-fx-wire"
		jarmCode     = "fapi2-authz-code-wave10-001"
	)
	jarmIssued, err := auth.IssueJARMAuthorizationResponse(auth.JARMIssueOptions{
		Issuer:       cwtIssuer,
		ClientID:     jarmClientID,
		RedirectURI:  "https://dealer.treasury.rawgo.internal/oauth/callback",
		ResponseMode: auth.JARMResponseModeQueryJWT,
		State:        jarmState,
		Code:         jarmCode,
		Scope:        "openid fx:wire:high_value",
		JTI:          "jarm-jti-wave10-fx-0001",
		IssuedAt:     fixedNow,
		TTL:          5 * time.Minute,
		Signer:       issuerPriv,
		KeyID:        "fx-idp-jarm-ed25519-1",
	})
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("IssueJARMAuthorizationResponse: %w", err)
	}
	extractedJARMJWT, extractedMode, err := auth.ExtractJARMResponseToken(jarmIssued.RedirectURL, auth.JARMResponseModeQueryJWT)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ExtractJARMResponseToken: %w", err)
	}
	jarmReplayCache := auth.NewJARMReplayCache(256)
	jarmVerifyOpts := auth.JARMVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{issuerPub},
		ExpectedIssuer:    cwtIssuer,
		ExpectedClientID:  jarmClientID,
		ExpectedState:     jarmState,
		ReplayCache:       jarmReplayCache,
		Now:               nowFn,
	}
	verifiedJARM, jarmVerifyErr := auth.VerifyJARMAuthorizationResponse(extractedJARMJWT, jarmVerifyOpts)
	_, jarmReplayErr := auth.VerifyJARMAuthorizationResponse(extractedJARMJWT, jarmVerifyOpts)
	mismatchOpts := jarmVerifyOpts
	mismatchOpts.ExpectedState = "wrong-csrf-state"
	mismatchOpts.ReplayCache = auth.NewJARMReplayCache(16)
	_, jarmStateErr := auth.VerifyJARMAuthorizationResponse(extractedJARMJWT, mismatchOpts)
	gotJARMCode := ""
	if verifiedJARM != nil {
		gotJARMCode, _ = verifiedJARM.RequireCode()
	}

	// 3. WebAuthn / FIDO2 Hardware-Bound Passkey Policy (`TierHighAssuranceHardwareBound`):
	//    reject synced cloud passkeys (`BE=1, BS=1`) for high-value wires while accepting hardware-bound (`BE=0, BS=0`).
	const (
		rpID              = "treasury.rawgo.internal"
		hardwareKeyAAGUID = "2fc0579f-8113-47ea-b116-bb5a8db9202a"
		syncedCloudAAGUID = "ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4"
	)
	highValuePolicy := auth.PasskeyAuthenticatorPolicy{
		Tier:             auth.TierHighAssuranceHardwareBound,
		AllowedAAGUIDs:   []string{hardwareKeyAAGUID},
		RejectZeroAAGUID: true,
		ExpectedRPID:     rpID,
	}

	syncedAuthData := buildRawWebAuthnAssertionAuthData(
		rpID,
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagBE|auth.AuthDataFlagBS,
		0,
	)
	_, syncedErr := auth.EvaluatePasskeyAuthenticatorPolicy(auth.PasskeyPolicyEvaluationInput{
		AuthenticatorData: syncedAuthData,
		Ceremony:          auth.PasskeyCeremonyAssertion,
		StoredCredential: &auth.PasskeyRecord{
			CredentialID:   "cred-synced-cloud-01",
			AAGUID:         syncedCloudAAGUID,
			SignCount:      0,
			BackupEligible: true,
			BackupState:    true,
		},
	}, highValuePolicy)

	hwAuthData := buildRawWebAuthnAssertionAuthData(
		rpID,
		auth.AuthDataFlagUP|auth.AuthDataFlagUV, // BE=0, BS=0 hardware-bound!
		42,
	)
	hwStored := &auth.PasskeyRecord{
		CredentialID:   "cred-yubikey-fips-hw-01",
		AAGUID:         hardwareKeyAAGUID,
		SignCount:      41,
		BackupEligible: false,
		BackupState:    false,
	}
	hwDecision, hwErr := auth.EvaluatePasskeyAuthenticatorPolicy(auth.PasskeyPolicyEvaluationInput{
		AuthenticatorData: hwAuthData,
		Ceremony:          auth.PasskeyCeremonyAssertion,
		StoredCredential:  hwStored,
	}, highValuePolicy)

	// Cloned hardware token presenting non-advancing signCount (42 -> 42) must be rejected!
	_, clonedErr := auth.EvaluatePasskeyAuthenticatorPolicy(auth.PasskeyPolicyEvaluationInput{
		AuthenticatorData: hwAuthData,
		Ceremony:          auth.PasskeyCeremonyAssertion,
		StoredCredential: &auth.PasskeyRecord{
			CredentialID:   "cred-yubikey-fips-hw-01",
			AAGUID:         hardwareKeyAAGUID,
			SignCount:      42,
			BackupEligible: false,
			BackupState:    false,
		},
	}, highValuePolicy)

	// 4. SchemaRegistry Transitive Wire Framing (`schemareg v0.2.0`) + 4-Dealer MLS TreeKEM Channel (`crypto v0.2.0`).
	const wireSchemaSubject = "rawgo.fx.dealer_wire_instruction"
	reg := schemareg.NewSchemaRegistry(schemareg.CompatFullTransitive)
	v1SchemaRaw := `{
		// v1 High-Value FX Dealer Wire Schema
		"name": "DealerWireInstruction",
		"namespace": "rawgo.fx.v1150",
		"format": "AVRO",
		"fields": [
			{"name": "wire_id", "type": "string", "tag": 1},
			{"name": "entity_id", "type": "string", "tag": 2},
			{"name": "amount_usd_minor", "type": "long", "tag": 3}
		]
	}`
	v2SchemaRaw := `{
		/* v2 FULL_TRANSITIVE evolution adding settlement_rail with default */
		"name": "DealerWireInstruction",
		"namespace": "rawgo.fx.v1150",
		"format": "AVRO",
		"fields": [
			{"name": "wire_id", "type": "string", "tag": 1},
			{"name": "entity_id", "type": "string", "tag": 2},
			{"name": "amount_usd_minor", "type": "long", "tag": 3},
			{"name": "settlement_rail", "type": "string", "tag": 4, "default": "CLS_PVP_MLS"}
		]
	}`
	regV1, err := reg.RegisterRawSchema(wireSchemaSubject, v1SchemaRaw)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("RegisterRawSchema(v1): %w", err)
	}
	regV2, err := reg.RegisterRawSchema(wireSchemaSubject, v2SchemaRaw)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("RegisterRawSchema(v2): %w", err)
	}
	lensV1ToV2 := schemareg.SchemaLens{
		FromVersion: 1,
		ToVersion:   2,
		Rules: []schemareg.FieldLensRule{
			{Op: schemareg.LensDefault, Field: "settlement_rail", ForwardDefault: "CLS_PVP_MLS"},
		},
	}
	v1WireRec := map[string]any{
		"wire_id":          "WIRE-MLS-V1150-0001",
		"entity_id":        req.EntityID,
		"amount_usd_minor": req.HighValueWireUSDMinor,
	}
	upcastWireRec, err := schemareg.ProjectRecordBetweenVersions(reg, wireSchemaSubject, 1, 2, v1WireRec, lensV1ToV2)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ProjectRecordBetweenVersions(1->2): %w", err)
	}
	downcastWireRec, err := schemareg.ProjectRecordBetweenVersions(reg, wireSchemaSubject, 2, 1, upcastWireRec, lensV1ToV2)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ProjectRecordBetweenVersions(2->1): %w", err)
	}
	lensRoundTripOK := regV1.Version == 1 &&
		regV2.Version == 2 &&
		upcastWireRec["settlement_rail"] == "CLS_PVP_MLS" &&
		reflect.DeepEqual(downcastWireRec, v1WireRec)

	wireRecJSON, err := json.Marshal(upcastWireRec)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, err
	}
	framedWirePayload, err := schemareg.EncodeSchemaFramedPayload(regV2.ID, wireRecJSON)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("EncodeSchemaFramedPayload: %w", err)
	}

	// 4-Dealer MLSGroup TreeKEM (NYC, LON, FRA, TYO) + CommitUpdatePath epoch rotation!
	dealerIDs := []string{
		"dealer:nyc:elena.vance",
		"dealer:lon:marcus.sterling",
		"dealer:fra:klara.weber",
		"dealer:tyo:kenji.takahashi",
	}
	bundles := make([]*rawcrypto.MLSKeyPackageBundle, len(dealerIDs))
	for i, id := range dealerIDs {
		b, gErr := rawcrypto.GenerateMLSKeyPackage(id, rawcrypto.MLSSuiteX25519AES256GCM)
		if gErr != nil {
			return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("GenerateMLSKeyPackage(%s): %w", id, gErr)
		}
		bundles[i] = b
	}
	mlsGroupID := []byte("rawgo-g10-fx-dealers-mls-v1150")
	groups := make([]*rawcrypto.MLSGroup, len(dealerIDs))
	groups[0], err = rawcrypto.CreateMLSGroup(mlsGroupID, bundles[0])
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("CreateMLSGroup: %w", err)
	}
	for joinIdx := 1; joinIdx < len(dealerIDs); joinIdx++ {
		addCommit, welcome, aErr := groups[0].AddMember(&bundles[joinIdx].Public)
		if aErr != nil {
			return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS AddMember(%d): %w", joinIdx, aErr)
		}
		for peerIdx := 1; peerIdx < joinIdx; peerIdx++ {
			if pErr := groups[peerIdx].ProcessCommit(addCommit); pErr != nil {
				return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS peer %d ProcessCommit(add %d): %w", peerIdx, joinIdx, pErr)
			}
		}
		groups[joinIdx], err = rawcrypto.JoinMLSGroupFromWelcome(welcome, bundles[joinIdx])
		if err != nil {
			return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("JoinMLSGroupFromWelcome(%d): %w", joinIdx, err)
		}
	}

	// First merge the right-hand subtree via Frankfurt dealer (leaf 2) CommitUpdatePath (Epoch 3 -> 4),
	// then rotate Chief Dealer (leaf 0) CommitUpdatePath (Epoch 4 -> 5) demonstrating exact O(log2 N) = 2 ciphertexts!
	mergeCommit, err := groups[2].CommitUpdatePath()
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS right-subtree CommitUpdatePath: %w", err)
	}
	for peerIdx := 0; peerIdx < len(groups); peerIdx++ {
		if peerIdx == 2 {
			continue
		}
		if pErr := groups[peerIdx].ProcessCommit(mergeCommit); pErr != nil {
			return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS peer %d ProcessCommit(mergeCommit): %w", peerIdx, pErr)
		}
	}

	updateCommit, err := groups[0].CommitUpdatePath()
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS CommitUpdatePath: %w", err)
	}
	for peerIdx := 1; peerIdx < len(groups); peerIdx++ {
		if pErr := groups[peerIdx].ProcessCommit(updateCommit); pErr != nil {
			return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS peer %d ProcessCommit(updatePath): %w", peerIdx, pErr)
		}
	}

	rootTreeHash := groups[0].ComputeTreeHash()
	rootAuth := groups[0].EpochAuthenticator()
	treeHashAgree := groups[0].RatchetTree().ActiveMemberCount() == 4
	epochAuthAgree := groups[0].Epoch() == 5
	for peerIdx := 1; peerIdx < len(groups); peerIdx++ {
		if groups[peerIdx].Epoch() != 5 {
			epochAuthAgree = false
		}
		if groups[peerIdx].ComputeTreeHash() != rootTreeHash {
			treeHashAgree = false
		}
		if groups[peerIdx].EpochAuthenticator() != rootAuth {
			epochAuthAgree = false
		}
	}

	mlsAAD := []byte("mls:fx:high-value-wire:v1150")
	appMsg, err := groups[0].EncryptApplicationMessage(framedWirePayload, mlsAAD)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("MLS EncryptApplicationMessage: %w", err)
	}
	allDecryptedExact := true
	for peerIdx := 1; peerIdx < len(groups); peerIdx++ {
		decBytes, dErr := groups[peerIdx].DecryptApplicationMessage(appMsg, mlsAAD)
		if dErr != nil || !bytes.Equal(decBytes, framedWirePayload) {
			allDecryptedExact = false
			continue
		}
		decSchemaID, decInner, fErr := schemareg.DecodeSchemaFramedPayload(decBytes)
		if fErr != nil || decSchemaID != regV2.ID || !bytes.Equal(decInner, wireRecJSON) {
			allDecryptedExact = false
		}
	}
	_, mlsReplayErr := groups[1].DecryptApplicationMessage(appMsg, mlsAAD)

	// 5. SnapshotEventStore + UpcasterChain + ProjectionRunner CQRS Audit Projection (`eventsource v0.2.0`).
	upcasters := eventsource.NewUpcasterChain()
	if err := upcasters.Register("TreasuryWireAuthorized", 1, 2, func(payload map[string]any) (map[string]any, error) {
		out := make(map[string]any, len(payload)+1)
		for k, v := range payload {
			out[k] = v
		}
		if _, ok := out["assurance_tier"]; !ok {
			out["assurance_tier"] = string(auth.TierHighAssuranceHardwareBound)
		}
		return out, nil
	}); err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("UpcasterChain.Register: %w", err)
	}

	evStore := eventsource.NewSnapshotEventStore(eventsource.SnapshotEventStoreConfig{
		SnapshotInterval: 3,
		Upcasters:        upcasters,
	})
	const auditStreamID = "treasury-wave10-audit-stream"
	auditEvents := []eventsource.DomainEvent{
		{
			EventType:     "SecuritizationOutputFloorEvaluated",
			SchemaVersion: 1,
			Timestamp:     fixedNow,
			Payload:       map[string]any{"portfolio_id": req.PortfolioID, "floor_bps": int64(7250)},
		},
		{
			EventType:     "SimplexAndTripartyCustodyReconciled",
			SchemaVersion: 1,
			Timestamp:     fixedNow.Add(1 * time.Second),
			Payload:       map[string]any{"duality_gap": int64(0), "custody_status": "MATCHED"},
		},
		{
			EventType:     "ZoneMapBlotterPruned",
			SchemaVersion: 1,
			Timestamp:     fixedNow.Add(2 * time.Second),
			Payload:       map[string]any{"zonemap_blocks": int64(32), "cold_blocks_skipped": int64(30)},
		},
		{
			EventType:     "TreasuryWireAuthorized",
			SchemaVersion: 1, // Persisted at v1, transparently upcasted to v2 on snapshot delta read & CQRS!
			Timestamp:     fixedNow.Add(3 * time.Second),
			Payload:       map[string]any{"wire_usd_minor": req.HighValueWireUSDMinor, "cwt_pop_sub": cwtSubject},
		},
		{
			EventType:     "MLSTreeKEMEpochRotated",
			SchemaVersion: 1,
			Timestamp:     fixedNow.Add(4 * time.Second),
			Payload:       map[string]any{"mls_epoch": int64(5), "mls_dealers": int64(4)},
		},
	}
	if _, err := evStore.Append(auditStreamID, eventsource.ExpectedVersionEmpty, auditEvents...); err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("SnapshotEventStore.Append: %w", err)
	}
	fromSnap, err := evStore.LoadAggregateFromSnapshot(auditStreamID)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("LoadAggregateFromSnapshot: %w", err)
	}
	fromGenesis, err := evStore.ReplayAggregateFromGenesis(auditStreamID)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ReplayAggregateFromGenesis: %w", err)
	}
	snapGenesisOK := fromSnap.SnapshotVersion == 3 &&
		fromSnap.DeltaEventsReplayed == 2 &&
		fromSnap.State["assurance_tier"] == string(auth.TierHighAssuranceHardwareBound) &&
		reflect.DeepEqual(fromSnap.State, fromGenesis.State)

	checkpoints := eventsource.NewMemoryCheckpointStore()
	runner := eventsource.NewProjectionRunner(evStore, checkpoints)
	var projectedCount int
	var projectedUpcastedTier string
	if err := runner.Register("wave10_treasury_cqrs_audit", func(_ context.Context, ev eventsource.DomainEvent) error {
		projectedCount++
		if ev.EventType == "TreasuryWireAuthorized" {
			if t, ok := ev.Payload["assurance_tier"].(string); ok {
				projectedUpcastedTier = t
			}
		}
		return nil
	}); err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ProjectionRunner.Register: %w", err)
	}
	caughtUp, err := runner.CatchUp(ctx)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ProjectionRunner.CatchUp: %w", err)
	}
	dupStream, err := evStore.ReadGlobalFrom(0, 16)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ReadGlobalFrom: %w", err)
	}
	dupApplied, err := runner.ApplyBatch(ctx, "wave10_treasury_cqrs_audit", dupStream)
	if err != nil {
		return Wave10ZeroTrustCWTPoPMLSPillar{}, fmt.Errorf("ProjectionRunner.ApplyBatch(dup): %w", err)
	}
	cqrsDedupOK := caughtUp == 5 &&
		projectedCount == 5 &&
		dupApplied == 0 &&
		runner.Checkpoint("wave10_treasury_cqrs_audit") == 5 &&
		projectedUpcastedTier == string(auth.TierHighAssuranceHardwareBound)

	hwACR := ""
	hwAllowed := false
	if hwDecision != nil {
		hwACR = hwDecision.AssuranceACR
		hwAllowed = hwDecision.Allowed && hwDecision.IsHardwareBound && !hwDecision.IsSyncedPasskey
	}

	return Wave10ZeroTrustCWTPoPMLSPillar{
		CWTPoPSubject:                       cwtSubject,
		CWTPoPAudience:                      cwtAudience,
		CWTPoPTargetURI:                     popPres.TargetURI,
		CWTPoPHolderThumbprintHex:           hex.EncodeToString(issuedCWT.HolderKeyThumbprint[:]),
		CWTPoPVerifiedOK:                    popErr == nil && verifiedPoP != nil && verifiedPoP.Subject == cwtSubject,
		CWTPoPReplayBlockedOK:               errors.Is(popReplayErr, auth.ErrCWTPoPReplay),
		CWTPoPRogueHolderBlockedOK:          errors.Is(rogueVerifyErr, auth.ErrInvalidCWTPoP),
		JWTCWTCrossValidatedOK:              jwtCrossOK,
		COSEEncrypt0WireBytes:               len(coseEnc0Bytes),
		COSEEncrypt0RoundTripOK:             coseEnc0OK,
		JARMResponseMode:                    extractedMode,
		JARMAlgorithm:                       jarmIssued.Algorithm,
		JARMVerifiedCode:                    gotJARMCode,
		JARMVerifiedOK:                      jarmVerifyErr == nil && gotJARMCode == jarmCode,
		JARMReplayBlockedOK:                 errors.Is(jarmReplayErr, auth.ErrJARMReplay),
		JARMStateMismatchBlockedOK:          errors.Is(jarmStateErr, auth.ErrJARMStateMismatch),
		PasskeyPolicyTier:                   auth.TierHighAssuranceHardwareBound,
		SyncedPasskeyRejectedForHighValueOK: errors.Is(syncedErr, auth.ErrPasskeySyncedCredentialDisallowed),
		HardwarePasskeyAcceptedOK:           hwErr == nil && hwAllowed,
		HardwarePasskeyAssuranceACR:         hwACR,
		ClonedSignCountRejectedOK:           errors.Is(clonedErr, auth.ErrPasskeyClonedOrReplayed),
		MLSCipherSuite:                      uint16(rawcrypto.MLSSuiteX25519AES256GCM),
		MLSMemberCount:                      len(groups),
		MLSEpochAfterUpdatePath:             groups[0].Epoch(),
		MLSUpdatePathCiphertextCount:        updateCommit.CiphertextCount(),
		MLSTreeHashAgreementOK:              treeHashAgree,
		MLSEpochAuthenticatorMatchOK:        epochAuthAgree,
		MLSAllDealersDecryptedExact:         allDecryptedExact,
		MLSReplayRejectedOK:                 errors.Is(mlsReplayErr, rawcrypto.ErrMLSDecryptionFailed),
		SchemaSubject:                       wireSchemaSubject,
		SchemaRegisteredVersions:            2,
		SchemaWireFrameBytes:                len(framedWirePayload),
		SchemaBidirectionalLensOK:           lensRoundTripOK,
		EventSourceSnapshotVersion:          fromSnap.SnapshotVersion,
		EventSourceDeltaReplayed:            fromSnap.DeltaEventsReplayed,
		EventSourceSnapshotGenesisParityOK:  snapGenesisOK,
		CQRSProjectedEventCount:             projectedCount,
		CQRSCheckpointSeq:                   runner.Checkpoint("wave10_treasury_cqrs_audit"),
		CQRSIdempotentDedupOK:               cqrsDedupOK,
	}, nil
}

// ============================================================================
// Shared Multiprotocol Payload & HTTP/WS/TCP Helpers (Standalone ⇄ MVC Parity)
// ============================================================================

// Wave10SecuritizationFloorCWTMLSPayload returns a shallow copy of book.V1150Unification stamped with
// the requested mode ("standalone" or "mvc") for bit-exact standalone ⇄ MVC parity.
func Wave10SecuritizationFloorCWTMLSPayload(book *TreasuryBook, mode string) *Wave10SecuritizationFloorCWTMLSReport {
	if book == nil || book.V1150Unification == nil {
		return nil
	}
	cp := *book.V1150Unification
	if strings.TrimSpace(mode) != "" {
		cp.Mode = mode
	}
	return &cp
}

// V1150UnificationPayload aliases Wave10SecuritizationFloorCWTMLSPayload.
func V1150UnificationPayload(book *TreasuryBook, mode string) *Wave10SecuritizationFloorCWTMLSReport {
	return Wave10SecuritizationFloorCWTMLSPayload(book, mode)
}

// V1150TCPPayload returns the compact FXTK V1150 / FXTK WAVE10 wire response shared by standalone and MVC TCP handlers.
func V1150TCPPayload(book *TreasuryBook) map[string]any {
	u := book.V1150Unification
	return map[string]any{
		"desk_id":                           DeskID,
		"wire_magic":                        CustomTCPMagic4,
		"version":                           u.Version,
		"sec_irba_total_rwa_minor":          u.BaselSecuritizationAndOutputFloor.SecIRBAPortfolio.TotalRWAMinor,
		"sec_sa_total_rwa_minor":            u.BaselSecuritizationAndOutputFloor.SecSAPortfolio.TotalRWAMinor,
		"senior_stc_floor_10pct_ok":         u.BaselSecuritizationAndOutputFloor.SeniorSTCFloor10PctVerified,
		"monotone_subordination_ok":         u.BaselSecuritizationAndOutputFloor.MonotoneSubordinationIRBAOK && u.BaselSecuritizationAndOutputFloor.MonotoneSubordinationSAOK,
		"output_floor_725_floored_rwa":      u.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.FlooredRWA,
		"output_floor_725_add_on_minor":     u.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.OutputFloorAddOn,
		"mda_headroom_minor":                u.BaselSecuritizationAndOutputFloor.OutputFloorCapitalStack.MDATriggerHeadroomMinor,
		"simplex_optimal_cost":              u.SimplexTripartyCustodyAndCompression.SimplexResult.OptimalCost,
		"simplex_zero_duality_gap_ok":       u.SimplexTripartyCustodyAndCompression.SimplexDualityGap == 0 && u.SimplexTripartyCustodyAndCompression.SimplexComplementarySlacknessOK,
		"colr016_and_semt002_reconciled_ok": u.SimplexTripartyCustodyAndCompression.Colr016RoundTripVerifiedOK && u.SimplexTripartyCustodyAndCompression.CustodyReconciliation.IsFullyReconciled,
		"rans_and_repair_slp_isin_ok":       u.SimplexTripartyCustodyAndCompression.InterleavedRANSRoundTripExactOK && u.SimplexTripartyCustodyAndCompression.RePairRandomAccessISINExactOK,
		"double_array_ac_sanctions_clean":   u.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsBlotterHit == 0 && u.SimplexTripartyCustodyAndCompression.DoubleArrayACSanctionsProbeBlock,
		"sqlite_qualify_and_lateral_ok":     u.SQLiteQualifyLateralAndZoneMap.QualifyReferenceParityOK && u.SQLiteQualifyLateralAndZoneMap.LateralScheduleParityOK,
		"sqlite_zonemap_skip_pct":           u.SQLiteQualifyLateralAndZoneMap.ZoneMapColdSkipRatioPct,
		"cwt_pop_jarm_passkey_hw_ok":        u.ZeroTrustCWTPoPJARMPasskeyAndMLS.CWTPoPVerifiedOK && u.ZeroTrustCWTPoPJARMPasskeyAndMLS.JARMVerifiedOK && u.ZeroTrustCWTPoPJARMPasskeyAndMLS.SyncedPasskeyRejectedForHighValueOK && u.ZeroTrustCWTPoPJARMPasskeyAndMLS.HardwarePasskeyAcceptedOK,
		"mls_4dealer_epoch4_cqrs_ok":        u.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSEpochAfterUpdatePath == 5 && u.ZeroTrustCWTPoPJARMPasskeyAndMLS.MLSAllDealersDecryptedExact && u.ZeroTrustCWTPoPJARMPasskeyAndMLS.CQRSIdempotentDedupOK,
		"all_invariants_verified":           u.AllInvariantsVerified,
		"v1150_audit_digest_sha256":         u.AuditDigestSHA256,
	}
}

// ResolveWave10WSRequest evaluates a WebSocket `treasury.securitization_floor_cwt_mls` or
// `treasury.v1150_unification` RPC payload: empty `{}` or probe-only payloads return the precomputed
// book report in O(1); custom request fields dynamically execute ExecuteWave10SecuritizationFloorCWTMLS.
func ResolveWave10WSRequest(
	ctx context.Context,
	book *TreasuryBook,
	mode string,
	rawPayload []byte,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	trimmed := bytes.TrimSpace(rawPayload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return Wave10SecuritizationFloorCWTMLSPayload(book, mode), nil
	}
	var probeCheck map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probeCheck); err == nil {
		delete(probeCheck, "probe")
		if len(probeCheck) == 0 {
			return Wave10SecuritizationFloorCWTMLSPayload(book, mode), nil
		}
	}
	var req Wave10SecuritizationFloorCWTMLSRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, fmt.Errorf("invalid v1.15.0 WS request JSON: %w", err)
	}
	return NewTreasuryService(book, mode).ExecuteWave10SecuritizationFloorCWTMLS(ctx, req)
}

// ResolveV1150WSRequest aliases ResolveWave10WSRequest.
func ResolveV1150WSRequest(
	ctx context.Context,
	book *TreasuryBook,
	mode string,
	rawPayload []byte,
) (*Wave10SecuritizationFloorCWTMLSReport, error) {
	return ResolveWave10WSRequest(ctx, book, mode, rawPayload)
}

// HandleWave10SecuritizationFloorCWTMLSHTTP serves GET and POST /api/treasury/securitization-floor-cwt-mls
// (and /api/treasury/v1150-unification) deterministically for both standalone and MVC HTTP routers.
func HandleWave10SecuritizationFloorCWTMLSHTTP(book *TreasuryBook, mode string) http.HandlerFunc {
	svc := NewTreasuryService(book, mode)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet || r.Body == nil {
			_ = json.NewEncoder(w).Encode(Wave10SecuritizationFloorCWTMLSPayload(book, mode))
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
			_ = json.NewEncoder(w).Encode(Wave10SecuritizationFloorCWTMLSPayload(book, mode))
			return
		}
		var req Wave10SecuritizationFloorCWTMLSRequest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid v1.15.0 request JSON: " + err.Error()})
			return
		}
		rep, err := svc.ExecuteWave10SecuritizationFloorCWTMLS(r.Context(), req)
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	}
}

// HandleV1150UnificationHTTP aliases HandleWave10SecuritizationFloorCWTMLSHTTP.
func HandleV1150UnificationHTTP(book *TreasuryBook, mode string) http.HandlerFunc {
	return HandleWave10SecuritizationFloorCWTMLSHTTP(book, mode)
}
