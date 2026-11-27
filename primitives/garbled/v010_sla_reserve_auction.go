package garbled

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// ProviderSLABidInput represents a cloud/bare-metal provider's private spot bid and SLA penalty.
type ProviderSLABidInput struct {
	ProviderID       string `json:"provider_id"`
	Region           string `json:"region"`
	RawBidCentsHr    uint64 `json:"raw_bid_cents_hr"`
	SLAPenaltyCents  uint64 `json:"sla_penalty_cents"`
}

// ProviderMaskedCommitment exposes only cryptographic OT wire commitments for non-winning bids.
type ProviderMaskedCommitment struct {
	ProviderID          string `json:"provider_id"`
	Region              string `json:"region"`
	OTSelectionRootHex  string `json:"ot_selection_root_hex"`
	WonAllocation       bool   `json:"won_allocation"`
	BidRevealedInClear  bool   `json:"bid_revealed_in_clear"`
}

// SLAReserveAuctionSpec configures a constant-round Yao Garbled Circuit SLA Reserve-Price clearing round.
type SLAReserveAuctionSpec struct {
	AuctionLabel            string                `json:"auction_label"`
	Preset                  string                `json:"preset"` // "competitive_baremetal_reserve_clear", "sub_reserve_collusion_reject", "tampered_wire_label_audit"
	TenantReserveCapCentsHr uint64                `json:"tenant_reserve_cap_cents_hr"`
	Bids                    []ProviderSLABidInput `json:"bids,omitempty"`
	InjectWireTamper        bool                  `json:"inject_wire_tamper"`
}

// SLAReserveAuctionReport summarizes the constant-round garbled circuit execution and clearing proof.
type SLAReserveAuctionReport struct {
	AuctionID              string                     `json:"auction_id"`
	AuctionLabel           string                     `json:"auction_label"`
	Preset                 string                     `json:"preset"`
	BitWidth               int                        `json:"bit_width"`
	TotalGates             int                        `json:"total_gates"`
	FreeXORGates           int                        `json:"free_xor_gates"`
	CiphertextGates        int                        `json:"ciphertext_gates"`
	FreeXORSavingsPct      float64                    `json:"free_xor_savings_pct"`
	FreeXORSavingsInt      int                        `json:"free_xor_savings_int"`
	ReserveCleared         bool                       `json:"reserve_cleared"`
	AuthenticDecodeOK      bool                       `json:"authentic_decode_ok"`
	WinningProviderID      string                     `json:"winning_provider_id,omitempty"`
	WinningRegion          string                     `json:"winning_region,omitempty"`
	ClearedEffectiveCents  uint64                     `json:"cleared_effective_cents"` // Second-price / VCG or winning cap only when cleared; 0 when rejected
	LosingBidsRedacted     int                        `json:"losing_bids_redacted"`
	ProviderCommitments    []ProviderMaskedCommitment `json:"provider_commitments"`
	TranscriptSHA256       string                     `json:"transcript_sha256"`
	Verdict                string                     `json:"verdict"` // "CLEARED_PRIVATE_RESERVE", "REJECTED_EXCEEDS_PRIVATE_RESERVE", "TAMPERED_WIRE_REJECTED"
	GateAllowed            bool                       `json:"gate_allowed"`
}

// EvaluateMultiCloudSLAReserveAuction executes a 16-bit Yao Garbled Circuit over 3 multi-cloud provider bids
// and the tenant's confidential SLA reserve cap, computing argmin(effective_bid) AND (min_bid <= reserve_cap)
// without revealing losing bids or the private reserve threshold!
func EvaluateMultiCloudSLAReserveAuction(spec SLAReserveAuctionSpec) (*SLAReserveAuctionReport, error) {
	label := strings.TrimSpace(spec.AuctionLabel)
	if label == "" {
		label = "sla-reserve-spot-round-v23"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "competitive_baremetal_reserve_clear"
	}

	reserveCap := spec.TenantReserveCapCentsHr
	bids := spec.Bids
	tamper := spec.InjectWireTamper

	if len(bids) == 0 {
		switch preset {
		case "competitive_baremetal_reserve_clear":
			if reserveCap == 0 {
				reserveCap = 185 // $1.85/hr confidential SLA-adjusted ceiling
			}
			bids = []ProviderSLABidInput{
				{ProviderID: "hetzner-baremetal-ax102", Region: "eu-central", RawBidCentsHr: 148, SLAPenaltyCents: 6},  // eff 154
				{ProviderID: "equinix-metal-m3-large", Region: "us-east", RawBidCentsHr: 134, SLAPenaltyCents: 4},     // eff 138 (winner!)
				{ProviderID: "ovhcloud-hgr-hci-2", Region: "ca-east", RawBidCentsHr: 162, SLAPenaltyCents: 11},       // eff 173
			}
		case "sub_reserve_collusion_reject":
			if reserveCap == 0 {
				reserveCap = 140 // $1.40/hr confidential reserve cap
			}
			bids = []ProviderSLABidInput{
				{ProviderID: "hetzner-baremetal-ax102", Region: "eu-central", RawBidCentsHr: 189, SLAPenaltyCents: 12},
				{ProviderID: "equinix-metal-m3-large", Region: "us-east", RawBidCentsHr: 176, SLAPenaltyCents: 9},
				{ProviderID: "ovhcloud-hgr-hci-2", Region: "ca-east", RawBidCentsHr: 194, SLAPenaltyCents: 15},
			}
		case "tampered_wire_label_audit":
			if reserveCap == 0 {
				reserveCap = 185
			}
			tamper = true
			bids = []ProviderSLABidInput{
				{ProviderID: "hetzner-baremetal-ax102", Region: "eu-central", RawBidCentsHr: 148, SLAPenaltyCents: 6},
				{ProviderID: "equinix-metal-m3-large", Region: "us-east", RawBidCentsHr: 134, SLAPenaltyCents: 4},
				{ProviderID: "ovhcloud-hgr-hci-2", Region: "ca-east", RawBidCentsHr: 162, SLAPenaltyCents: 11},
			}
		default:
			return nil, fmt.Errorf("garbled: unsupported auction preset %q", preset)
		}
	}
	if len(bids) < 2 {
		return nil, errors.New("garbled: require at least 2 provider bids")
	}
	if reserveCap == 0 {
		reserveCap = 185
	}

	const bitWidth = 16
	ckt := NewCircuit()
	reserveWires := ckt.AllocInputs(bitWidth)

	providerWires := make([][]int, len(bids))
	for i := range bids {
		providerWires[i] = ckt.AllocInputs(bitWidth)
	}

	// Build garbled tournament argmin across k providers in 16-bit unsigned arithmetic:
	// Track minValWires (16 wires) and winnerIdxWires (4 bits supporting up to 16 providers).
	const idxWidth = 4
	constIdxBits := func(idx int) []int {
		w := make([]int, idxWidth)
		for b := 0; b < idxWidth; b++ {
			if ((idx >> uint(b)) & 1) == 1 {
				w[b] = ckt.ConstOneW
			} else {
				w[b] = ckt.ConstZeroW
			}
		}
		return w
	}

	minWires := providerWires[0]
	winIdxWires := constIdxBits(0)
	// Also track second-best effective price for VCG second-price settlement!
	secondWires := make([]int, bitWidth)
	for b := 0; b < bitWidth; b++ {
		secondWires[b] = ckt.ConstOneW // initialize second-best to 0xFFFF
	}

	for i := 1; i < len(bids); i++ {
		cand := providerWires[i]
		// candWins == 1 iff cand <= minWires
		candWins := ckt.LessOrEqualUnsigned(cand, minWires)

		nextMin := make([]int, bitWidth)
		loserVal := make([]int, bitWidth)
		for b := 0; b < bitWidth; b++ {
			nextMin[b] = ckt.MUX(candWins, minWires[b], cand[b])
			loserVal[b] = ckt.MUX(candWins, cand[b], minWires[b])
		}
		candIdx := constIdxBits(i)
		nextIdx := make([]int, idxWidth)
		for b := 0; b < idxWidth; b++ {
			nextIdx[b] = ckt.MUX(candWins, winIdxWires[b], candIdx[b])
		}
		// Update second-best = min(secondWires, loserVal)
		loserBeatsSecond := ckt.LessOrEqualUnsigned(loserVal, secondWires)
		nextSecond := make([]int, bitWidth)
		for b := 0; b < bitWidth; b++ {
			nextSecond[b] = ckt.MUX(loserBeatsSecond, secondWires[b], loserVal[b])
		}

		minWires = nextMin
		winIdxWires = nextIdx
		secondWires = nextSecond
	}

	// Confidential Reserve Gate: reserveMet == 1 iff minWires <= reserveWires!
	reserveMet := ckt.LessOrEqualUnsigned(minWires, reserveWires)

	// Gate outputs so if reserveMet == 0, EVERY output price/index bit is zeroed inside the garbled circuit!
	// Settlement price is min(secondWires, reserveWires) when reserveMet == 1 (truthful capped second-price!).
	secondLeqCap := ckt.LessOrEqualUnsigned(secondWires, reserveWires)
	cappedSettlement := make([]int, bitWidth)
	for b := 0; b < bitWidth; b++ {
		capped := ckt.MUX(secondLeqCap, reserveWires[b], secondWires[b])
		cappedSettlement[b] = ckt.AND(reserveMet, capped)
	}
	gatedIdx := make([]int, idxWidth)
	for b := 0; b < idxWidth; b++ {
		gatedIdx[b] = ckt.AND(reserveMet, winIdxWires[b])
	}

	// Output wires: [0] = reserveMet, [1..4] = gatedIdx, [5..20] = cappedSettlement
	ckt.OutputWires = append([]int{reserveMet}, gatedIdx...)
	ckt.OutputWires = append(ckt.OutputWires, cappedSettlement...)

	bundle, secret, err := Garble(ckt)
	if err != nil {
		return nil, err
	}

	activeInputs := make(map[int]WireLabel, (1+len(bids))*bitWidth)
	resLabels, err := secret.EncodeUnsignedBits(reserveWires, reserveCap)
	if err != nil {
		return nil, err
	}
	for w, l := range resLabels {
		activeInputs[w] = l
	}

	otCommits := make([]ProviderMaskedCommitment, len(bids))
	for i, bid := range bids {
		eff := bid.RawBidCentsHr + bid.SLAPenaltyCents
		if eff > 0xFFFF {
			eff = 0xFFFF
		}
		pLabels, otRec, oErr := SelectCommittedWireLabels(secret, bid.ProviderID, providerWires[i], eff)
		if oErr != nil {
			return nil, oErr
		}
		for w, l := range pLabels {
			activeInputs[w] = l
		}
		otCommits[i] = ProviderMaskedCommitment{
			ProviderID:         bid.ProviderID,
			Region:             bid.Region,
			OTSelectionRootHex: otRec.SelectionRootHex,
			BidRevealedInClear: false,
		}
	}

	if tamper {
		// Flip 64 bits of one active provider wire label to simulate a malicious evaluator forgery!
		w0 := providerWires[0][0]
		forged := activeInputs[w0]
		forged.Hi ^= 0xdeadbeefcafebabe
		activeInputs[w0] = forged
	}

	outBits, _, evalErr := Evaluate(bundle, activeInputs)
	savingsPct := 0.0
	if bundle.TotalGates > 0 {
		savingsPct = (float64(bundle.FreeXORGates) * 100.0) / float64(bundle.TotalGates)
	}

	digestSeed := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%t", label, preset, bundle.TranscriptSHA256, tamper)))
	auctionID := "gc_" + hex.EncodeToString(digestSeed[:6])

	if evalErr != nil {
		return &SLAReserveAuctionReport{
			AuctionID:           auctionID,
			AuctionLabel:        label,
			Preset:              preset,
			BitWidth:            bitWidth,
			TotalGates:          bundle.TotalGates,
			FreeXORGates:        bundle.FreeXORGates,
			CiphertextGates:     bundle.CiphertextGates,
			FreeXORSavingsPct:   savingsPct,
			FreeXORSavingsInt:   int(savingsPct + 0.5),
			ReserveCleared:      false,
			AuthenticDecodeOK:   false,
			LosingBidsRedacted:  len(bids),
			ProviderCommitments: otCommits,
			TranscriptSHA256:    bundle.TranscriptSHA256,
			Verdict:             "TAMPERED_WIRE_REJECTED",
			GateAllowed:         false,
		}, nil
	}

	cleared := outBits[0] == 1
	var winIdx int
	for b := 0; b < idxWidth; b++ {
		winIdx |= int(outBits[1+b]) << uint(b)
	}
	var settlement uint64
	for b := 0; b < bitWidth; b++ {
		settlement |= uint64(outBits[1+idxWidth+b]) << uint(b)
	}

	winProvider := ""
	winRegion := ""
	redactedCount := len(bids)
	verdict := "REJECTED_EXCEEDS_PRIVATE_RESERVE"
	if cleared && winIdx >= 0 && winIdx < len(bids) {
		winProvider = bids[winIdx].ProviderID
		winRegion = bids[winIdx].Region
		otCommits[winIdx].WonAllocation = true
		redactedCount = len(bids) - 1
		verdict = "CLEARED_PRIVATE_RESERVE"
	}

	return &SLAReserveAuctionReport{
		AuctionID:             auctionID,
		AuctionLabel:          label,
		Preset:                preset,
		BitWidth:              bitWidth,
		TotalGates:            bundle.TotalGates,
		FreeXORGates:          bundle.FreeXORGates,
		CiphertextGates:       bundle.CiphertextGates,
		FreeXORSavingsPct:     savingsPct,
		FreeXORSavingsInt:     int(savingsPct + 0.5),
		ReserveCleared:        cleared,
		AuthenticDecodeOK:     true,
		WinningProviderID:     winProvider,
		WinningRegion:         winRegion,
		ClearedEffectiveCents: settlement,
		LosingBidsRedacted:    redactedCount,
		ProviderCommitments:   otCommits,
		TranscriptSHA256:      bundle.TranscriptSHA256,
		Verdict:               verdict,
		GateAllowed:           cleared,
	}, nil
}
