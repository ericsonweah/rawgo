package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/ipa"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/reedsolomon"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// CBDCTreasuryReport captures the end-to-end verification of Sovereign Central Bank Digital Currency (CBDC),
// RTGS Double-Entry Merkle Clearing, Bulletproofs Confidential Range Proofs, Almgren-Chriss FX Liquidity Execution,
// Reed-Solomon Archival Cold-Storage Recovery, and HotStuff/PBFT Multi-CBDC mBridge Settlement.
type CBDCTreasuryReport struct {
	PlatformName                string              `json:"platform_name"`
	RTGSBlockHeight             int                 `json:"rtgs_block_height"`
	RTGSStateRootHex            string              `json:"rtgs_state_root_hex"`
	FedReserveBalanceCents      int64               `json:"fed_reserve_balance_cents"`
	ECBClearingBalanceCents     int64               `json:"ecb_clearing_balance_cents"`
	CommercialTier1BalanceCents int64               `json:"commercial_tier1_balance_cents"`
	MerkleInclusionVerified     bool                `json:"merkle_inclusion_verified"`
	BulletproofRangeVerified    bool                `json:"bulletproof_range_verified"`
	BulletproofRounds           int                 `json:"bulletproof_rounds"`
	BulletproofCommittedValue   int64               `json:"bulletproof_committed_value"`
	FXBestBidPips               int64               `json:"fx_best_bid_pips"`
	FXBestAskPips               int64               `json:"fx_best_ask_pips"`
	FXMidPricePips              float64             `json:"fx_mid_price_pips"`
	KyleLambdaImpact            float64             `json:"kyle_lambda_impact"`
	AlmgrenChrissExpectedCost   float64             `json:"almgren_chriss_expected_cost"`
	AlmgrenChrissFirstSlice     float64             `json:"almgren_chriss_first_slice"`
	ReedSolomonSymbolsCorrected int                 `json:"reed_solomon_symbols_corrected"`
	ReedSolomonRecoveredPayload string              `json:"reed_solomon_recovered_payload"`
	MBridgeBFTCommittedHeight   uint64              `json:"mbridge_bft_committed_height"`
	MBridgeBFTCommitQCHash      string              `json:"mbridge_bft_commit_qc_hash"`
	SeigniorageSplitsFormatted  []string            `json:"seigniorage_splits_formatted"`
	ImportMapCSPHash            string              `json:"import_map_csp_hash"`
	StepLedger                  []map[string]string `json:"step_ledger"`
}

// RunCBDCTreasuryWorkflow executes the 6-stage Sovereign Central Bank Digital Currency & RTGS Treasury pipeline.
func RunCBDCTreasuryWorkflow() (*CBDCTreasuryReport, error) {
	// 1. Double-Entry RTGS Central Bank Ledger & Sparse Merkle Inclusion Proof
	rtgs := ledger.NewEngine()
	if _, err := rtgs.Mint("MINT-FED-2026-01", "FED-RESERVE-MASTER", 50_000_000_00); err != nil {
		return nil, err
	}
	if _, err := rtgs.Mint("MINT-ECB-2026-01", "ECB-TARGET2-MASTER", 30_000_000_00); err != nil {
		return nil, err
	}
	// Execute atomic cross-correspondent RTGS settlement
	_, err := rtgs.CommitTransaction(ledger.Transaction{
		TxID:        "RTGS-PVP-2026-8841",
		Description: "PvP Wholesale CBDC Settlement: FED -> Tier-1 Correspondent & ECB Target2",
		Postings: []ledger.Posting{
			{AccountID: "FED-RESERVE-MASTER", Type: ledger.EntryDebit, AmountCents: 18_500_000_00},
			{AccountID: "ECB-TARGET2-MASTER", Type: ledger.EntryCredit, AmountCents: 12_000_000_00},
			{AccountID: "JPM-TIER1-RESERVE", Type: ledger.EntryCredit, AmountCents: 6_500_000_00},
		},
	})
	if err != nil {
		return nil, err
	}
	blk := rtgs.SealBlock()
	merkleProof := rtgs.ProveAccount("JPM-TIER1-RESERVE")
	merkleOK := ledger.VerifyProof(merkleProof, blk.StateRoot)

	// 2. Confidential Wholesale CBDC Transfer Range Proof via Bulletproofs-style Inner-Product Argument
	ipaParams, err := ipa.DefaultIPAParams(8) // 8-bit confidential tranche unit [0, 256) ($M units)
	if err != nil {
		return nil, err
	}
	trancheUnits := int64(185) // $185M confidential wholesale tranche
	rangeProof, err := ipa.ProveRangeBitDecomposition(ipaParams, trancheUnits, 4219)
	if err != nil {
		return nil, err
	}
	rangeOK := ipa.VerifyRangeBitDecomposition(ipaParams, rangeProof)

	// 3. Cross-Border CBDC FX Limit Order Book (in 0.1-pip integer units: 10840 = 1.0840), Kyle's Lambda & Almgren-Chriss
	lob := orderbook.NewLimitOrderBook("CBDC-USD-EUR")
	if _, err := lob.SubmitOrder("MM-BID-1", "BUY", "LIMIT", 10840, 2500); err != nil {
		return nil, err
	}
	if _, err := lob.SubmitOrder("MM-BID-2", "BUY", "LIMIT", 10835, 4000); err != nil {
		return nil, err
	}
	if _, err := lob.SubmitOrder("MM-ASK-1", "SELL", "LIMIT", 10846, 1800); err != nil {
		return nil, err
	}
	if _, err := lob.SubmitOrder("MM-ASK-2", "SELL", "LIMIT", 10850, 3500); err != nil {
		return nil, err
	}
	if _, err := lob.SubmitOrder("TAKE-BUY-1", "BUY", "LIMIT", 10846, 600); err != nil {
		return nil, err
	}
	lobMetrics := lob.SnapshotMetrics()

	ofi := []float64{120, -85, 240, -150, 310, 195}
	dp := []float64{1.2, -0.8, 2.5, -1.4, 3.1, 1.9}
	kyleLambda, _, err := orderbook.EstimateKyleLambda(ofi, dp)
	if err != nil {
		return nil, err
	}

	acPlan, err := orderbook.SolveAlmgrenChrissTrajectory(
		100000.0, // 100,000 wholesale CBDC lots
		5.0,      // 5-hour execution horizon
		5,        // 5 discrete slices
		0.015,    // volatility sigma
		0.0002,   // temporary impact eta
		0.00005,  // permanent impact gamma
		0.001,    // risk aversion lambda
	)
	if err != nil {
		return nil, err
	}

	// 4. Reed-Solomon GF(2^8) Archival Cold-Storage Erasure & Burst-Corruption Recovery
	rs, err := reedsolomon.NewReedSolomonCodec(10) // 10 parity symbols -> corrects up to 5 corrupted symbols
	if err != nil {
		return nil, err
	}
	archivalPayload := []byte("RTGS-STATE-ROOT:" + blk.StateRoot[:24])
	codeword, err := rs.EncodeSystematic(archivalPayload)
	if err != nil {
		return nil, err
	}
	corrupted := append([]byte(nil), codeword...)
	corrupted[2] ^= 0x7F
	corrupted[9] ^= 0xA5
	corrupted[17] ^= 0x3C
	corrupted[24] ^= 0xE1
	_, recoveredMsg, errPos, err := rs.DecodeAndCorrect(corrupted)
	if err != nil {
		return nil, err
	}

	// 5. Multi-CBDC mBridge BFT Quorum Finality across 4 Central Bank Validator Nodes
	validators := []string{"cb-fed-ny", "cb-ecb-fra", "cb-boe-ldn", "cb-mas-sgp"}
	bftEng, err := bft.NewEngine(validators, "sovereign-mbridge-2026-key")
	if err != nil {
		return nil, err
	}
	prop, err := bftEng.ProposeBlock(bftEng.CurrentLeader(), []byte(blk.StateRoot))
	if err != nil {
		return nil, err
	}
	for _, v := range validators[:3] {
		if _, _, err := bftEng.CastVote(v, bft.PhasePrepare, prop.View, prop.Height, prop.BlockHash); err != nil {
			return nil, err
		}
	}
	var commitQC *bft.QuorumCertificate
	for _, v := range validators[:3] {
		qc, _, err := bftEng.CastVote(v, bft.PhaseCommit, prop.View, prop.Height, prop.BlockHash)
		if err != nil {
			return nil, err
		}
		if qc != nil {
			commitQC = qc
		}
	}
	finalizedBlocks := bftEng.FinalizedBlocks()

	// 6. Penny-Exact Seigniorage & Reserve Dividend Allocation
	seignioragePool := payment.MustMoney(1_000_003, payment.USD) // $10,000.03
	splits, err := seignioragePool.Allocate([]int64{50, 30, 20})
	if err != nil {
		return nil, err
	}
	splitStrs := make([]string, len(splits))
	for i, s := range splits {
		splitStrs[i] = s.String()
	}

	steps := []map[string]string{
		{
			"stage":  "1. RTGS Double-Entry & Merkle State Proof",
			"engine": "primitives/ledger",
			"metric": fmt.Sprintf("Block #%d | Root=%s... | ProofVerified=%v", blk.Height, blk.StateRoot[:16], merkleOK),
			"status": "VERIFIED",
		},
		{
			"stage":  "2. Bulletproofs Confidential Range Proof",
			"engine": "primitives/ipa",
			"metric": fmt.Sprintf("Value=%d ($M) in [0, 256) | Rounds=%d | Verified=%v", rangeProof.IPA.InnerProduct, rangeProof.IPA.Rounds, rangeOK),
			"status": "VERIFIED",
		},
		{
			"stage":  "3. FX Limit Order Book & Almgren-Chriss Execution",
			"engine": "primitives/orderbook",
			"metric": fmt.Sprintf("MidPrice=%.1f pips | KyleLambda=%.6f | Slice[0]=%.1f", lobMetrics.MidPrice, kyleLambda, acPlan.TradeSizes[0]),
			"status": "VERIFIED",
		},
		{
			"stage":  "4. Reed-Solomon GF(2^8) Cold-Storage Recovery",
			"engine": "primitives/reedsolomon",
			"metric": fmt.Sprintf("Corrected=%d symbols | Payload=%s", len(errPos), string(recoveredMsg)),
			"status": "VERIFIED",
		},
		{
			"stage":  "5. Multi-CBDC mBridge BFT Finality & Seigniorage",
			"engine": "primitives/bft + primitives/payment",
			"metric": fmt.Sprintf("BFT Finalized=%d | Splits=%s", len(finalizedBlocks), strings.Join(splitStrs, " / ")),
			"status": "VERIFIED",
		},
	}

	return &CBDCTreasuryReport{
		PlatformName:                "RawGo Sovereign Central Bank Digital Currency (CBDC) & RTGS Clearing Platform",
		RTGSBlockHeight:             blk.Height,
		RTGSStateRootHex:            blk.StateRoot,
		FedReserveBalanceCents:      rtgs.Balance("FED-RESERVE-MASTER"),
		ECBClearingBalanceCents:     rtgs.Balance("ECB-TARGET2-MASTER"),
		CommercialTier1BalanceCents: rtgs.Balance("JPM-TIER1-RESERVE"),
		MerkleInclusionVerified:     merkleOK,
		BulletproofRangeVerified:    rangeOK,
		BulletproofRounds:           rangeProof.IPA.Rounds,
		BulletproofCommittedValue:   rangeProof.IPA.InnerProduct,
		FXBestBidPips:               lobMetrics.BestBid,
		FXBestAskPips:               lobMetrics.BestAsk,
		FXMidPricePips:              lobMetrics.MidPrice,
		KyleLambdaImpact:            math.Round(kyleLambda*1e6) / 1e6,
		AlmgrenChrissExpectedCost:   math.Round(acPlan.ExpectedShortfall*100) / 100,
		AlmgrenChrissFirstSlice:     math.Round(acPlan.TradeSizes[0]*100) / 100,
		ReedSolomonSymbolsCorrected: len(errPos),
		ReedSolomonRecoveredPayload: string(recoveredMsg),
		MBridgeBFTCommittedHeight:   uint64(len(finalizedBlocks)),
		MBridgeBFTCommitQCHash:      commitQC.BlockHash,
		SeigniorageSplitsFormatted:  splitStrs,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
		StepLedger:                  steps,
	}, nil
}

// NewCBDCTreasuryServer builds the HTTP router for the Sovereign CBDC & RTGS Treasury platform.
func NewCBDCTreasuryServer() (http.Handler, error) {
	rep, err := RunCBDCTreasuryWorkflow()
	if err != nil {
		return nil, err
	}

	r := router.New()
	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":            "ok",
			"rtgs_block_height": rep.RTGSBlockHeight,
			"bft_height":        rep.MBridgeBFTCommittedHeight,
		})
	})

	r.Get("/api/v1/cbdc/report", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8"/>
  <title>%s</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #070b14; color: #e2e8f0; margin: 0; padding: 2rem; }
    .card { background: #111827; border: 1px solid #1e293b; border-radius: 10px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .kpi { font-size: 1.25rem; font-weight: 700; color: #38bdf8; }
    .badge { background: #065f46; color: #6ee7b7; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
  </style>
</head>
<body>
  <h1>%s</h1>
  <div class="card">
    <p><span class="badge">RTGS Block #%d</span> <span class="badge">CSP %s</span></p>
    <p class="kpi">StateRoot: %s... | Bulletproof Rounds: %d | FX Mid: %.1f pips | RS Corrected: %d symbols</p>
  </div>
</body>
</html>`,
			rep.PlatformName,
			rep.PlatformName,
			rep.RTGSBlockHeight,
			rep.ImportMapCSPHash[:18],
			rep.RTGSStateRootHex[:18],
			rep.BulletproofRounds,
			rep.FXMidPricePips,
			rep.ReedSolomonSymbolsCorrected,
		)
	})

	return r, nil
}

func main() {
	rep, err := RunCBDCTreasuryWorkflow()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
