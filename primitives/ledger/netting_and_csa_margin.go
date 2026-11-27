package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Constants, Segregated Account IDs & Error Sentinels (v0.6.0)
// ============================================================================

const (
	// ISO20022Colr003Namespace is the canonical ISO 20022 MarginCallRequestV04 XML namespace.
	ISO20022Colr003Namespace = "urn:iso:std:iso:20022:tech:xsd:colr.003.001.04"
	// ISO20022Colr004Namespace is the canonical ISO 20022 MarginCallResponseV04 XML namespace.
	ISO20022Colr004Namespace = "urn:iso:std:iso:20022:tech:xsd:colr.004.001.04"

	// ISDA CSA Paragraph 3 Variation Margin Actions.
	CSAActionCallDelivery      = "CALL_DELIVERY"
	CSAActionReturnExcess      = "RETURN_EXCESS"
	CSAActionPostDelivery      = "POST_DELIVERY"
	CSAActionRecallExcess      = "RECALL_EXCESS"
	CSAActionWithinMTANoAction = "WITHIN_MTA_NO_ACTION"

	// ISO 20022 colr.004.001.04 MarginCallResponse Status Codes.
	Colr004StatusAccepted = "ACPT"
	Colr004StatusPartial  = "PART"
	Colr004StatusRejected = "RJCT"
)

// CollateralDirection distinguishes collateral held from a counterparty vs. posted to a counterparty.
type CollateralDirection string

const (
	// CollateralHeld indicates collateral pledged by the counterparty and held in segregation by the desk.
	CollateralHeld CollateralDirection = "HELD"
	// CollateralPosted indicates collateral pledged by the desk and held by the counterparty.
	CollateralPosted CollateralDirection = "POSTED"
)

var (
	// ErrInvalidNettingRequest indicates malformed obligations, participants, currencies, or amounts in multilateral netting.
	ErrInvalidNettingRequest = errors.New("ledger: invalid multilateral FX netting request")
	// ErrNettingConservationBroken indicates multilateral net positions fail exact per-currency zero-sum conservation.
	ErrNettingConservationBroken = errors.New("ledger: multilateral netting zero-sum conservation invariant violated")
	// ErrNettingIdempotencyConflict indicates a NettingRunID was reused with conflicting settlement parameters.
	ErrNettingIdempotencyConflict = errors.New("ledger: multilateral netting run ID reused with conflicting parameters")
	// ErrInvalidCSAAgreement indicates invalid thresholds, MTA, rounding, BIC, currency, or haircuts on a CSAAgreement.
	ErrInvalidCSAAgreement = errors.New("ledger: invalid ISDA/CSA collateral agreement")
	// ErrDuplicateCSAAgreement indicates an AgreementID was re-registered with conflicting terms.
	ErrDuplicateCSAAgreement = errors.New("ledger: CSA agreement already registered with conflicting specification")
	// ErrCSAAgreementNotFound indicates the referenced AgreementID is not registered on FXTreasuryDesk.
	ErrCSAAgreementNotFound = errors.New("ledger: CSA agreement not found")
	// ErrIneligibleCollateral indicates a collateral lot or transfer references an AssetCode not eligible under the CSA.
	ErrIneligibleCollateral = errors.New("ledger: collateral asset is not eligible under CSA agreement")
	// ErrInvalidCSAMarginRequest indicates malformed collateral lots, FX rates, or direction in EvaluateCSAVariationMargin.
	ErrInvalidCSAMarginRequest = errors.New("ledger: invalid CSA variation margin valuation request")
	// ErrCSACollateralConflict indicates a collateral TransferID was reused with mutated parameters or operation.
	ErrCSACollateralConflict = errors.New("ledger: CSA collateral transfer ID reused with conflicting parameters")
	// ErrInsufficientCSACollateral indicates a release/return exceeds the segregated CSA collateral balance for the agreement.
	ErrInsufficientCSACollateral = errors.New("ledger: insufficient segregated CSA collateral balance for release")
)

// FXCSAMarginPostedAccountID returns the dedicated segregated CSA Margin Posted asset account ID (`fx:<ccy>:asset:csa_margin_posted`).
func FXCSAMarginPostedAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:csa_margin_posted"
}

// FXCSAMarginHeldAccountID returns the dedicated segregated CSA Margin Held liability account ID (`fx:<ccy>:liability:csa_margin_held`).
func FXCSAMarginHeldAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":liability:csa_margin_held"
}

// FXCSACustodyAccountID returns the dedicated CSA Securities Custody asset account ID (`fx:<ccy>:asset:csa_custody`).
func FXCSACustodyAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":asset:csa_custody"
}

// ============================================================================
// 2. Multilateral FX Obligation Netting & Settlement Compression
// ============================================================================

// NettingObligation represents a gross bilateral payment or FX leg obligation submitted for multilateral netting.
type NettingObligation struct {
	ObligationID     string `json:"obligation_id"`
	PayerParticipant string `json:"payer_participant"`
	PayeeParticipant string `json:"payee_participant"`
	Currency         string `json:"currency"`
	AmountMinor      int64  `json:"amount_minor"`
	ValueDate        string `json:"value_date,omitempty"`
	Reference        string `json:"reference,omitempty"`
}

// MultilateralNettingRequest submits a batch of gross obligations to ComputeMultilateralNetting.
type MultilateralNettingRequest struct {
	NettingRunID string              `json:"netting_run_id,omitempty"`
	ValueDate    string              `json:"value_date,omitempty"`
	Obligations  []NettingObligation `json:"obligations"`
}

// ParticipantNetPosition summarizes one participant's gross and multilateral net position in a currency.
type ParticipantNetPosition struct {
	Participant          string `json:"participant"`
	Currency             string `json:"currency"`
	GrossReceivableMinor int64  `json:"gross_receivable_minor"`
	GrossPayableMinor    int64  `json:"gross_payable_minor"`
	NetPositionMinor     int64  `json:"net_position_minor"` // GrossReceivableMinor - GrossPayableMinor
}

// NetSettlementInstruction is a minimal multilateral settlement transfer generated by ComputeMultilateralNetting.
type NetSettlementInstruction struct {
	InstructionID       string `json:"instruction_id"`
	UETR                string `json:"uetr"`
	Currency            string `json:"currency"`
	DebtorParticipant   string `json:"debtor_participant"`
	CreditorParticipant string `json:"creditor_participant"`
	AmountMinor         int64  `json:"amount_minor"`
	ValueDate           string `json:"value_date,omitempty"`
}

// MultilateralNettingReport contains multilateral net positions, minimal settlement instructions, and compression metrics.
type MultilateralNettingReport struct {
	NettingRunID                       string                      `json:"netting_run_id"`
	ValueDate                          string                      `json:"value_date,omitempty"`
	GrossInstructionCount              int                         `json:"gross_instruction_count"`
	NetInstructionCount                int                         `json:"net_instruction_count"`
	GrossVolumeByCurrency              map[string]int64            `json:"gross_volume_by_currency"`
	NetSettlementVolumeByCurrency      map[string]int64            `json:"net_settlement_volume_by_currency"`
	EliminatedVolumeByCurrency         map[string]int64            `json:"eliminated_volume_by_currency"`
	CompressionEfficiencyByCurrencyBps map[string]int64            `json:"compression_efficiency_by_currency_bps"`
	CompressionEfficiencyBps           int64                       `json:"compression_efficiency_bps"`
	InstructionCompressionBps          int64                       `json:"instruction_compression_bps"`
	ParticipantPositions               []ParticipantNetPosition    `json:"participant_positions"`
	NetPositionsByCurrency             map[string]map[string]int64 `json:"net_positions_by_currency"`
	SettlementInstructions             []NetSettlementInstruction  `json:"settlement_instructions"`
	ZeroSumConserved                   bool                        `json:"zero_sum_conserved"`
}

type nettingPartyAcc struct {
	receivable int64
	payable    int64
}

type remainingNetParty struct {
	participant string
	amount      int64
}

// ComputeMultilateralNetting validates gross obligations, computes exact per-currency multilateral net positions
// verifying zero-sum conservation (`sum_p net[ccy][p] == 0`), generates minimal (`<= N-1` per currency) deterministic
// settlement instructions eliminating all cyclic obligations, and reports exact compression metrics in basis points.
func ComputeMultilateralNetting(req MultilateralNettingRequest) (*MultilateralNettingReport, error) {
	if len(req.Obligations) == 0 {
		return nil, fmt.Errorf("%w: obligations batch must not be empty", ErrInvalidNettingRequest)
	}

	runValDate := strings.TrimSpace(req.ValueDate)
	if runValDate != "" {
		normDt, err := parseISODateStrict(runValDate, "MultilateralNettingRequest.ValueDate")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidNettingRequest, err)
		}
		runValDate = normDt
	}

	seenObligationIDs := make(map[string]struct{}, len(req.Obligations))
	byCurrency := make(map[string]map[string]*nettingPartyAcc)
	grossVolumeByCurrency := make(map[string]int64)
	currencyValueDates := make(map[string]string)

	hashSeed := sha256.New()
	runID := strings.TrimSpace(req.NettingRunID)
	hashSeed.Write([]byte(runID))
	hashSeed.Write([]byte{0})

	for i, ob := range req.Obligations {
		obID := strings.TrimSpace(ob.ObligationID)
		if obID == "" {
			return nil, fmt.Errorf("%w: obligation[%d] ObligationID is required", ErrInvalidNettingRequest, i)
		}
		if _, dup := seenObligationIDs[obID]; dup {
			return nil, fmt.Errorf("%w: duplicate ObligationID %q", ErrInvalidNettingRequest, obID)
		}
		seenObligationIDs[obID] = struct{}{}

		payer := strings.TrimSpace(ob.PayerParticipant)
		payee := strings.TrimSpace(ob.PayeeParticipant)
		if payer == "" || payee == "" {
			return nil, fmt.Errorf("%w: obligation[%d] (%s) requires non-empty PayerParticipant and PayeeParticipant",
				ErrInvalidNettingRequest, i, obID)
		}
		if payer == payee {
			return nil, fmt.Errorf("%w: obligation[%d] (%s) self-transfer %q == %q is forbidden",
				ErrInvalidNettingRequest, i, obID, payer, payee)
		}

		ccy := strings.ToUpper(strings.TrimSpace(ob.Currency))
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return nil, fmt.Errorf("%w: obligation[%d] (%s): %w", ErrInvalidNettingRequest, i, obID, err)
		}
		if ob.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: obligation[%d] (%s) AmountMinor (%d) must be > 0",
				ErrInvalidNettingRequest, i, obID, ob.AmountMinor)
		}

		obValDate := strings.TrimSpace(ob.ValueDate)
		if obValDate != "" {
			normObDt, err := parseISODateStrict(obValDate, fmt.Sprintf("obligation[%d].ValueDate", i))
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidNettingRequest, err)
			}
			obValDate = normObDt
			if prevDt, hasDt := currencyValueDates[ccy]; !hasDt {
				currencyValueDates[ccy] = obValDate
			} else if prevDt != obValDate {
				currencyValueDates[ccy] = runValDate
			}
		}

		nextGross, ok := safeAddInt64(grossVolumeByCurrency[ccy], ob.AmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		grossVolumeByCurrency[ccy] = nextGross

		cmap := byCurrency[ccy]
		if cmap == nil {
			cmap = make(map[string]*nettingPartyAcc)
			byCurrency[ccy] = cmap
		}
		payerAcc := cmap[payer]
		if payerAcc == nil {
			payerAcc = &nettingPartyAcc{}
			cmap[payer] = payerAcc
		}
		payeeAcc := cmap[payee]
		if payeeAcc == nil {
			payeeAcc = &nettingPartyAcc{}
			cmap[payee] = payeeAcc
		}

		nextPayable, ok := safeAddInt64(payerAcc.payable, ob.AmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		payerAcc.payable = nextPayable

		nextReceivable, ok := safeAddInt64(payeeAcc.receivable, ob.AmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		payeeAcc.receivable = nextReceivable

		hashSeed.Write([]byte(obID))
		hashSeed.Write([]byte{'|'})
		hashSeed.Write([]byte(payer))
		hashSeed.Write([]byte{'|'})
		hashSeed.Write([]byte(payee))
		hashSeed.Write([]byte{'|'})
		hashSeed.Write([]byte(ccy))
		hashSeed.Write([]byte{'|'})
		hashSeed.Write([]byte(strconv.FormatInt(ob.AmountMinor, 10)))
		hashSeed.Write([]byte{';'})
	}

	batchSeedHex := hex.EncodeToString(hashSeed.Sum(nil))[:16]
	effectiveRunID := runID
	if effectiveRunID == "" {
		effectiveRunID = "NET-" + batchSeedHex[:12]
	}

	currencies := make([]string, 0, len(byCurrency))
	for ccy := range byCurrency {
		currencies = append(currencies, ccy)
	}
	sort.Strings(currencies)

	netVolumeByCurrency := make(map[string]int64, len(currencies))
	eliminatedByCurrency := make(map[string]int64, len(currencies))
	effByCurrencyBps := make(map[string]int64, len(currencies))
	netPositionsByCurrency := make(map[string]map[string]int64, len(currencies))
	var participantPositions []ParticipantNetPosition
	var instructions []NetSettlementInstruction

	effSumRat := new(big.Rat)

	for _, ccy := range currencies {
		cmap := byCurrency[ccy]
		participants := make([]string, 0, len(cmap))
		for p := range cmap {
			participants = append(participants, p)
		}
		sort.Strings(participants)

		netMap := make(map[string]int64, len(participants))
		netPositionsByCurrency[ccy] = netMap

		sumNetBig := big.NewInt(0)
		var debtors []remainingNetParty
		var creditors []remainingNetParty

		for _, p := range participants {
			acc := cmap[p]
			net, ok := safeAddInt64(acc.receivable, -acc.payable)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			netMap[p] = net
			sumNetBig.Add(sumNetBig, big.NewInt(net))

			participantPositions = append(participantPositions, ParticipantNetPosition{
				Participant:          p,
				Currency:             ccy,
				GrossReceivableMinor: acc.receivable,
				GrossPayableMinor:    acc.payable,
				NetPositionMinor:     net,
			})

			if net < 0 {
				if net == math.MinInt64 {
					return nil, ErrArithmeticOverflow
				}
				debtors = append(debtors, remainingNetParty{participant: p, amount: -net})
			} else if net > 0 {
				creditors = append(creditors, remainingNetParty{participant: p, amount: net})
			}
		}

		// Verify exact zero-sum conservation: sum_p net[ccy][p] == 0
		if sumNetBig.Sign() != 0 {
			return nil, fmt.Errorf("%w: currency %s sum of net positions == %s (expected 0)",
				ErrNettingConservationBroken, ccy, sumNetBig.String())
		}

		// Greedy largest-magnitude deterministic matching (ties broken lexicographically by participant ID).
		// Each step zeroes out at least one remaining debtor or creditor, guaranteeing <= N-1 transfers!
		valDt := runValDate
		if valDt == "" {
			valDt = currencyValueDates[ccy]
		}

		var ccyNetVolume int64
		seq := 0
		for len(debtors) > 0 && len(creditors) > 0 {
			sort.Slice(debtors, func(i, j int) bool {
				if debtors[i].amount != debtors[j].amount {
					return debtors[i].amount > debtors[j].amount
				}
				return debtors[i].participant < debtors[j].participant
			})
			sort.Slice(creditors, func(i, j int) bool {
				if creditors[i].amount != creditors[j].amount {
					return creditors[i].amount > creditors[j].amount
				}
				return creditors[i].participant < creditors[j].participant
			})

			transferAmt := debtors[0].amount
			if creditors[0].amount < transferAmt {
				transferAmt = creditors[0].amount
			}

			seq++
			instrID := fmt.Sprintf("%s-%s-%04d", effectiveRunID, ccy, seq)
			uetr := DeterministicUETR(fmt.Sprintf("netting:%s:%s:%s:%d:%s:%s:%d",
				effectiveRunID, batchSeedHex, ccy, seq, debtors[0].participant, creditors[0].participant, transferAmt))

			instructions = append(instructions, NetSettlementInstruction{
				InstructionID:       instrID,
				UETR:                uetr,
				Currency:            ccy,
				DebtorParticipant:   debtors[0].participant,
				CreditorParticipant: creditors[0].participant,
				AmountMinor:         transferAmt,
				ValueDate:           valDt,
			})

			var ok bool
			ccyNetVolume, ok = safeAddInt64(ccyNetVolume, transferAmt)
			if !ok {
				return nil, ErrArithmeticOverflow
			}

			debtors[0].amount -= transferAmt
			creditors[0].amount -= transferAmt
			if debtors[0].amount == 0 {
				debtors = debtors[1:]
			}
			if creditors[0].amount == 0 {
				creditors = creditors[1:]
			}
		}

		if len(debtors) != 0 || len(creditors) != 0 {
			return nil, fmt.Errorf("%w: unmatched residual debtor/creditor in %s", ErrNettingConservationBroken, ccy)
		}

		grossVol := grossVolumeByCurrency[ccy]
		eliminatedVol := grossVol - ccyNetVolume
		netVolumeByCurrency[ccy] = ccyNetVolume
		eliminatedByCurrency[ccy] = eliminatedVol

		// Per-currency compression efficiency in bps (0..10000)
		ccyEffBps := RoundBigQuoRem(
			new(big.Int).Mul(big.NewInt(eliminatedVol), big.NewInt(10_000)),
			big.NewInt(grossVol),
			RoundHalfEven,
		).Int64()
		effByCurrencyBps[ccy] = ccyEffBps

		ccyRat := new(big.Rat).SetFrac(big.NewInt(eliminatedVol), big.NewInt(grossVol))
		effSumRat.Add(effSumRat, ccyRat)
	}

	// Overall scale-invariant compression efficiency in bps (0..10000)
	avgEffRat := new(big.Rat).Quo(effSumRat, big.NewRat(int64(len(currencies)), 1))
	avgEffBpsRat := new(big.Rat).Mul(avgEffRat, big.NewRat(10_000, 1))
	overallEffBps, err := RoundRatToInt64(avgEffBpsRat, RoundHalfEven)
	if err != nil {
		return nil, err
	}

	grossCount := len(req.Obligations)
	netCount := len(instructions)
	instrCompBps := RoundBigQuoRem(
		new(big.Int).Mul(big.NewInt(int64(grossCount-netCount)), big.NewInt(10_000)),
		big.NewInt(int64(grossCount)),
		RoundHalfEven,
	).Int64()

	return &MultilateralNettingReport{
		NettingRunID:                       effectiveRunID,
		ValueDate:                          runValDate,
		GrossInstructionCount:              grossCount,
		NetInstructionCount:                netCount,
		GrossVolumeByCurrency:              grossVolumeByCurrency,
		NetSettlementVolumeByCurrency:      netVolumeByCurrency,
		EliminatedVolumeByCurrency:         eliminatedByCurrency,
		CompressionEfficiencyByCurrencyBps: effByCurrencyBps,
		CompressionEfficiencyBps:           overallEffBps,
		InstructionCompressionBps:          instrCompBps,
		ParticipantPositions:               participantPositions,
		NetPositionsByCurrency:             netPositionsByCurrency,
		SettlementInstructions:             instructions,
		ZeroSumConserved:                   true,
	}, nil
}

// MultilateralNettingSettlementRequest settles an FXTreasuryDesk's own multilateral net positions across currencies.
type MultilateralNettingSettlementRequest struct {
	NettingRunID    string                     `json:"netting_run_id,omitempty"`
	DeskParticipant string                     `json:"desk_participant,omitempty"`
	Report          *MultilateralNettingReport `json:"report"`
	SettledAt       time.Time                  `json:"settled_at,omitempty"`
}

// MultilateralNettingSettlementResult reports the atomic multi-currency settlement of a multilateral netting run.
type MultilateralNettingSettlementResult struct {
	NettingRunID           string            `json:"netting_run_id"`
	DeskParticipant        string            `json:"desk_participant"`
	SettledAt              time.Time         `json:"settled_at"`
	NetPositionsByCurrency map[string]int64  `json:"net_positions_by_currency"`
	CommittedTxIDs         map[string]string `json:"committed_tx_ids"`
	SettledPayableCount    int               `json:"settled_payable_count"`
	SettledReceivableCount int               `json:"settled_receivable_count"`
	ZeroNetCurrencyCount   int               `json:"zero_net_currency_count"`
	AllTrialBalancesOK     bool              `json:"all_trial_balances_ok"`
	IdempotentReplay       bool              `json:"idempotent_replay"`
}

type nettingSettlementIdemEntry struct {
	fingerprint string
	result      *MultilateralNettingSettlementResult
}

func cloneNettingSettlementResult(r *MultilateralNettingSettlementResult, replay bool) *MultilateralNettingSettlementResult {
	cp := *r
	cp.NetPositionsByCurrency = make(map[string]int64, len(r.NetPositionsByCurrency))
	for k, v := range r.NetPositionsByCurrency {
		cp.NetPositionsByCurrency[k] = v
	}
	cp.CommittedTxIDs = make(map[string]string, len(r.CommittedTxIDs))
	for k, v := range r.CommittedTxIDs {
		cp.CommittedTxIDs[k] = v
	}
	cp.IdempotentReplay = replay
	return &cp
}

func extractVerifiedNetPositionsFromReport(rep *MultilateralNettingReport) (map[string]map[string]int64, []string, error) {
	if rep == nil {
		return nil, nil, fmt.Errorf("%w: nil MultilateralNettingReport", ErrInvalidNettingRequest)
	}
	combined := make(map[string]map[string]int64)
	for _, pos := range rep.ParticipantPositions {
		ccy := strings.ToUpper(strings.TrimSpace(pos.Currency))
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidNettingRequest, err)
		}
		p := strings.TrimSpace(pos.Participant)
		if p == "" {
			return nil, nil, fmt.Errorf("%w: empty participant in report", ErrInvalidNettingRequest)
		}
		if pos.GrossReceivableMinor != 0 || pos.GrossPayableMinor != 0 {
			expectedNet, ok := safeAddInt64(pos.GrossReceivableMinor, -pos.GrossPayableMinor)
			if !ok {
				return nil, nil, ErrArithmeticOverflow
			}
			if expectedNet != pos.NetPositionMinor {
				return nil, nil, fmt.Errorf("%w: participant %s (%s) net %d != receivable(%d) - payable(%d)",
					ErrNettingConservationBroken, p, ccy, pos.NetPositionMinor, pos.GrossReceivableMinor, pos.GrossPayableMinor)
			}
		}
		if combined[ccy] == nil {
			combined[ccy] = make(map[string]int64)
		}
		combined[ccy][p] = pos.NetPositionMinor
	}

	for rawCcy, pmap := range rep.NetPositionsByCurrency {
		ccy := strings.ToUpper(strings.TrimSpace(rawCcy))
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidNettingRequest, err)
		}
		if combined[ccy] == nil {
			combined[ccy] = make(map[string]int64, len(pmap))
		}
		for rawP, net := range pmap {
			p := strings.TrimSpace(rawP)
			if existing, ok := combined[ccy][p]; ok && existing != net {
				return nil, nil, fmt.Errorf("%w: conflicting net position for %s in %s (%d vs %d)",
					ErrNettingConservationBroken, p, ccy, existing, net)
			}
			combined[ccy][p] = net
		}
	}

	if len(combined) == 0 {
		return nil, nil, fmt.Errorf("%w: report contains no currency positions", ErrInvalidNettingRequest)
	}

	currencies := make([]string, 0, len(combined))
	for ccy, pmap := range combined {
		sum := big.NewInt(0)
		for _, net := range pmap {
			sum.Add(sum, big.NewInt(net))
		}
		if sum.Sign() != 0 {
			return nil, nil, fmt.Errorf("%w: currency %s net sum == %s != 0",
				ErrNettingConservationBroken, ccy, sum.String())
		}
		currencies = append(currencies, ccy)
	}
	sort.Strings(currencies)
	return combined, currencies, nil
}

func computeNettingSettlementFingerprint(runID, deskParticipant string, currencies []string, deskNets map[string]int64) string {
	h := sha256.New()
	h.Write([]byte(runID))
	h.Write([]byte{0})
	h.Write([]byte(deskParticipant))
	h.Write([]byte{0})
	for _, ccy := range currencies {
		h.Write([]byte(ccy))
		h.Write([]byte{'='})
		h.Write([]byte(strconv.FormatInt(deskNets[ccy], 10)))
		h.Write([]byte{';'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SettleMultilateralNettingBatch settles the desk's own multilateral net payable/receivable positions
// from req.Report idempotently (keyed by NettingRunID) across each isolated currency subledger
// (`FXNostroReserveAccountID(ccy)` <-> `FXCounterpartyClearingAccountID(ccy)`).
// Sufficient Nostro liquidity is verified across ALL payable currencies prior to committing ANY leg,
// with defensive contra-reversal rollback so partial failures roll back cleanly with zero leaked state.
func (d *FXTreasuryDesk) SettleMultilateralNettingBatch(req MultilateralNettingSettlementRequest) (*MultilateralNettingSettlementResult, error) {
	if req.Report == nil {
		return nil, fmt.Errorf("%w: Report is required", ErrInvalidNettingRequest)
	}
	runID := strings.TrimSpace(req.NettingRunID)
	if runID == "" {
		runID = strings.TrimSpace(req.Report.NettingRunID)
	}
	if runID == "" {
		return nil, fmt.Errorf("%w: NettingRunID is required", ErrInvalidNettingRequest)
	}

	verifiedMap, currencies, err := extractVerifiedNetPositionsFromReport(req.Report)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	deskParticipant := strings.TrimSpace(req.DeskParticipant)
	if deskParticipant == "" {
		deskParticipant = d.cfg.InstitutionBIC
	}

	deskNets := make(map[string]int64, len(currencies))
	for _, ccy := range currencies {
		deskNets[ccy] = verifiedMap[ccy][deskParticipant]
	}

	fp := computeNettingSettlementFingerprint(runID, deskParticipant, currencies, deskNets)
	if existing, exists := d.nettingRuns[runID]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: netting_run_id=%q reused with mutated positions or participant",
				ErrNettingIdempotencyConflict, runID)
		}
		return cloneNettingSettlementResult(existing.result, true), nil
	}

	// Phase 1: Atomic all-or-nothing currency support & Nostro liquidity pre-check across ALL currencies
	for _, ccy := range currencies {
		sub, ok := d.subLedgers[ccy]
		if !ok {
			if _, involved := verifiedMap[ccy][deskParticipant]; involved || deskNets[ccy] != 0 {
				return nil, fmt.Errorf("%w: %s is not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
			}
			continue
		}
		netMinor := deskNets[ccy]
		if netMinor < 0 {
			if netMinor == math.MinInt64 {
				return nil, ErrArithmeticOverflow
			}
			payableMinor := -netMinor
			availNostro := sub.Balance(FXNostroReserveAccountID(ccy))
			if availNostro < payableMinor {
				return nil, fmt.Errorf("%w: multilateral netting run %s requires %d %s Nostro liquidity, available %d",
					ErrInsufficientNostroLiquidity, runID, payableMinor, ccy, availNostro)
			}
		}
	}

	settledAt := req.SettledAt
	if settledAt.IsZero() {
		settledAt = time.Now().UTC()
	}

	// Phase 2: Commit non-zero currency legs atomically with defensive rollback on any unexpected subledger error
	type committedLeg struct {
		ccy  string
		txID string
	}
	var committedLegs []committedLeg
	committedTxIDs := make(map[string]string)
	payableCount := 0
	receivableCount := 0
	zeroCount := 0

	rollbackCommitted := func() {
		for i := len(committedLegs) - 1; i >= 0; i-- {
			leg := committedLegs[i]
			if sub := d.subLedgers[leg.ccy]; sub != nil {
				_, _ = sub.ReverseTransaction(
					leg.txID,
					leg.txID+"-rollback",
					"atomic multilateral netting batch rollback",
					settledAt,
				)
			}
		}
	}

	for _, ccy := range currencies {
		netMinor := deskNets[ccy]
		if netMinor == 0 {
			zeroCount++
			continue
		}
		sub := d.subLedgers[ccy]
		nostroID := FXNostroReserveAccountID(ccy)
		clearingID := FXCounterpartyClearingAccountID(ccy)
		txID := fmt.Sprintf("fx-netting-%s-%s", runID, strings.ToLower(ccy))
		uetr := DeterministicUETR(fmt.Sprintf("fx-netting-settle:%s:%s:%s:%d", runID, deskParticipant, ccy, netMinor))

		var postings []Posting
		var desc string
		if netMinor > 0 {
			receivableCount++
			desc = fmt.Sprintf("Multilateral FX netting %s net receivable settlement (%s)", ccy, runID)
			postings = []Posting{
				{
					AccountID:   nostroID,
					Type:        EntryDebit,
					AmountCents: netMinor,
					AmountMinor: netMinor,
					Currency:    ccy,
					Memo:        "multilateral net receivable inflow " + runID,
				},
				{
					AccountID:   clearingID,
					Type:        EntryCredit,
					AmountCents: netMinor,
					AmountMinor: netMinor,
					Currency:    ccy,
					Memo:        "clear multilateral net receivable " + runID,
				},
			}
		} else {
			payableCount++
			payableMinor := -netMinor
			desc = fmt.Sprintf("Multilateral FX netting %s net payable settlement (%s)", ccy, runID)
			postings = []Posting{
				{
					AccountID:   clearingID,
					Type:        EntryDebit,
					AmountCents: payableMinor,
					AmountMinor: payableMinor,
					Currency:    ccy,
					Memo:        "clear multilateral net payable " + runID,
				},
				{
					AccountID:   nostroID,
					Type:        EntryCredit,
					AmountCents: payableMinor,
					AmountMinor: payableMinor,
					Currency:    ccy,
					Memo:        "multilateral net payable outflow " + runID,
				},
			}
		}

		committed, err := sub.CommitTransaction(Transaction{
			TxID:           txID,
			IdempotencyKey: txID,
			ExternalRef:    uetr,
			Description:    desc,
			Timestamp:      settledAt,
			Metadata: map[string]string{
				"netting_run_id":   runID,
				"desk_participant": deskParticipant,
				"uetr":             uetr,
			},
			Postings: postings,
		})
		if err != nil {
			rollbackCommitted()
			return nil, err
		}
		committedLegs = append(committedLegs, committedLeg{ccy: ccy, txID: committed.TxID})
		committedTxIDs[ccy] = committed.TxID
	}

	allTBOK := true
	for _, ccy := range d.currencies {
		tb, tbErr := d.subLedgers[ccy].TrialBalance(ccy)
		if tbErr != nil || !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor {
			allTBOK = false
			break
		}
	}

	res := &MultilateralNettingSettlementResult{
		NettingRunID:           runID,
		DeskParticipant:        deskParticipant,
		SettledAt:              settledAt,
		NetPositionsByCurrency: deskNets,
		CommittedTxIDs:         committedTxIDs,
		SettledPayableCount:    payableCount,
		SettledReceivableCount: receivableCount,
		ZeroNetCurrencyCount:   zeroCount,
		AllTrialBalancesOK:     allTBOK,
		IdempotentReplay:       false,
	}
	d.nettingRuns[runID] = &nettingSettlementIdemEntry{
		fingerprint: fp,
		result:      res,
	}
	return cloneNettingSettlementResult(res, false), nil
}

// ============================================================================
// 3. ISDA/CSA Variation Margin & Haircut Collateral Valuation Engine
// ============================================================================

// CollateralHaircutSpec configures valuation and cross-currency FX haircuts for an eligible CSA collateral asset.
type CollateralHaircutSpec struct {
	AssetCode           string `json:"asset_code"`
	Currency            string `json:"currency"`
	ValuationHaircutBps int64  `json:"valuation_haircut_bps"` // 0..9999 (e.g. 200 = 2% for UST_10Y)
	FXHaircutBps        int64  `json:"fx_haircut_bps"`        // 0..9999 (applied when Currency != BaseCurrency)
}

// CSAAgreement defines the bilateral ISDA Credit Support Annex (CSA) Paragraph 3 parameters.
type CSAAgreement struct {
	AgreementID                string                  `json:"agreement_id"`
	CounterpartyID             string                  `json:"counterparty_id"`
	CounterpartyBIC            string                  `json:"counterparty_bic"`
	BaseCurrency               string                  `json:"base_currency"`
	ThresholdMinor             int64                   `json:"threshold_minor"`               // TH >= 0
	MinimumTransferAmountMinor int64                   `json:"minimum_transfer_amount_minor"` // MTA >= 0
	IndependentAmountMinor     int64                   `json:"independent_amount_minor"`      // IA (signed: + counterparty owes desk, - desk owes counterparty)
	RoundingMinor              int64                   `json:"rounding_minor"`                // > 0 integral multiple (delivery UP, return DOWN)
	EligibleCollateral         []CollateralHaircutSpec `json:"eligible_collateral"`
}

// PostedCollateralLot represents an existing held or posted collateral position to be valued post-haircut.
type PostedCollateralLot struct {
	LotID            string              `json:"lot_id,omitempty"`
	AssetCode        string              `json:"asset_code"`
	Currency         string              `json:"currency,omitempty"`
	Direction        CollateralDirection `json:"direction"`          // "HELD" or "POSTED"
	MarketValueMinor int64               `json:"market_value_minor"` // Gross market value in collateral Currency minor units (> 0)
	FXRateScaled     int64               `json:"fx_rate_scaled,omitempty"`
}

// ValuedCollateralLot details the exact pre- and post-haircut BaseCurrency valuation of a PostedCollateralLot.
type ValuedCollateralLot struct {
	LotID                 string              `json:"lot_id,omitempty"`
	AssetCode             string              `json:"asset_code"`
	Currency              string              `json:"currency"`
	Direction             CollateralDirection `json:"direction"`
	MarketValueMinor      int64               `json:"market_value_minor"`
	FXRateScaled          int64               `json:"fx_rate_scaled"`
	ValuationHaircutBps   int64               `json:"valuation_haircut_bps"`
	EffectiveFXHaircutBps int64               `json:"effective_fx_haircut_bps"`
	GrossBaseValueMinor   int64               `json:"gross_base_value_minor"`
	PostHaircutBaseMinor  int64               `json:"post_haircut_base_minor"`
}

// CSAVariationMarginRequest specifies inputs for an ISDA CSA Paragraph 3 variation margin calculation.
type CSAVariationMarginRequest struct {
	Agreement           CSAAgreement          `json:"agreement"`
	ValuationTime       time.Time             `json:"valuation_time,omitempty"`
	NetMTMExposureMinor int64                 `json:"net_mtm_exposure_minor"` // + desk ITM (cpty owes), - desk OTM (desk owes)
	CollateralLots      []PostedCollateralLot `json:"collateral_lots,omitempty"`
}

// CSAVariationMarginResult reports exact ISDA CSA Paragraph 3 credit support, post-haircut collateral, action, and transfer amount.
type CSAVariationMarginResult struct {
	AgreementID                string                `json:"agreement_id"`
	CounterpartyID             string                `json:"counterparty_id"`
	BaseCurrency               string                `json:"base_currency"`
	NetMTMExposureMinor        int64                 `json:"net_mtm_exposure_minor"`
	IndependentAmountMinor     int64                 `json:"independent_amount_minor"`
	TotalExposureMinor         int64                 `json:"total_exposure_minor"`
	ThresholdMinor             int64                 `json:"threshold_minor"`
	MinimumTransferAmountMinor int64                 `json:"minimum_transfer_amount_minor"`
	RoundingMinor              int64                 `json:"rounding_minor"`
	CreditSupportAmountMinor   int64                 `json:"credit_support_amount_minor"`
	GrossHeldBaseMinor         int64                 `json:"gross_held_base_minor"`
	PostHaircutHeldMinor       int64                 `json:"post_haircut_held_minor"`
	GrossPostedBaseMinor       int64                 `json:"gross_posted_base_minor"`
	PostHaircutPostedMinor     int64                 `json:"post_haircut_posted_minor"`
	UnroundedTransferMinor     int64                 `json:"unrounded_transfer_minor"`
	Action                     string                `json:"action"`
	RequiredTransferMinor      int64                 `json:"required_transfer_minor"`
	ValuedLots                 []ValuedCollateralLot `json:"valued_lots,omitempty"`
}

func normalizeAndValidateCSAAgreement(ag CSAAgreement) (CSAAgreement, map[string]CollateralHaircutSpec, error) {
	ag.AgreementID = strings.TrimSpace(ag.AgreementID)
	ag.CounterpartyID = strings.TrimSpace(ag.CounterpartyID)
	ag.CounterpartyBIC = strings.TrimSpace(ag.CounterpartyBIC)
	ag.BaseCurrency = strings.ToUpper(strings.TrimSpace(ag.BaseCurrency))

	if ag.AgreementID == "" {
		return CSAAgreement{}, nil, fmt.Errorf("%w: agreement_id is required", ErrInvalidCSAAgreement)
	}
	if ag.CounterpartyID == "" {
		return CSAAgreement{}, nil, fmt.Errorf("%w: counterparty_id is required", ErrInvalidCSAAgreement)
	}
	if err := ValidateBICFI(ag.CounterpartyBIC); err != nil {
		return CSAAgreement{}, nil, fmt.Errorf("%w: counterparty_bic: %w", ErrInvalidCSAAgreement, err)
	}
	if _, err := CurrencyMinorDigits(ag.BaseCurrency); err != nil {
		return CSAAgreement{}, nil, fmt.Errorf("%w: base_currency: %w", ErrInvalidCSAAgreement, err)
	}
	if ag.ThresholdMinor < 0 {
		return CSAAgreement{}, nil, fmt.Errorf("%w: threshold_minor (%d) must be >= 0", ErrInvalidCSAAgreement, ag.ThresholdMinor)
	}
	if ag.MinimumTransferAmountMinor < 0 {
		return CSAAgreement{}, nil, fmt.Errorf("%w: minimum_transfer_amount_minor (%d) must be >= 0",
			ErrInvalidCSAAgreement, ag.MinimumTransferAmountMinor)
	}
	if ag.RoundingMinor <= 0 {
		return CSAAgreement{}, nil, fmt.Errorf("%w: rounding_minor (%d) must be > 0", ErrInvalidCSAAgreement, ag.RoundingMinor)
	}

	specMap := make(map[string]CollateralHaircutSpec, len(ag.EligibleCollateral))
	normSpecs := make([]CollateralHaircutSpec, 0, len(ag.EligibleCollateral))
	for i, sp := range ag.EligibleCollateral {
		code := strings.ToUpper(strings.TrimSpace(sp.AssetCode))
		if code == "" {
			return CSAAgreement{}, nil, fmt.Errorf("%w: eligible_collateral[%d] asset_code is required", ErrInvalidCSAAgreement, i)
		}
		if _, dup := specMap[code]; dup {
			return CSAAgreement{}, nil, fmt.Errorf("%w: duplicate eligible_collateral asset_code %q", ErrInvalidCSAAgreement, code)
		}
		ccy := strings.ToUpper(strings.TrimSpace(sp.Currency))
		if _, err := CurrencyMinorDigits(ccy); err != nil {
			return CSAAgreement{}, nil, fmt.Errorf("%w: eligible_collateral[%d] (%s): %w", ErrInvalidCSAAgreement, i, code, err)
		}
		if sp.ValuationHaircutBps < 0 || sp.ValuationHaircutBps > 9999 {
			return CSAAgreement{}, nil, fmt.Errorf("%w: eligible_collateral[%d] (%s) valuation_haircut_bps (%d) outside [0, 9999]",
				ErrInvalidCSAAgreement, i, code, sp.ValuationHaircutBps)
		}
		if sp.FXHaircutBps < 0 || sp.FXHaircutBps > 9999 {
			return CSAAgreement{}, nil, fmt.Errorf("%w: eligible_collateral[%d] (%s) fx_haircut_bps (%d) outside [0, 9999]",
				ErrInvalidCSAAgreement, i, code, sp.FXHaircutBps)
		}
		norm := CollateralHaircutSpec{
			AssetCode:           code,
			Currency:            ccy,
			ValuationHaircutBps: sp.ValuationHaircutBps,
			FXHaircutBps:        sp.FXHaircutBps,
		}
		specMap[code] = norm
		normSpecs = append(normSpecs, norm)
	}
	ag.EligibleCollateral = normSpecs
	return ag, specMap, nil
}

// ValidateCSAAgreement validates all fields, BICFI, ISO 4217 currencies, thresholds, rounding, and haircuts of ag.
func ValidateCSAAgreement(ag CSAAgreement) error {
	_, _, err := normalizeAndValidateCSAAgreement(ag)
	return err
}

func cloneCSAAgreement(ag *CSAAgreement) CSAAgreement {
	cp := *ag
	cp.EligibleCollateral = append([]CollateralHaircutSpec(nil), ag.EligibleCollateral...)
	return cp
}

func csaAgreementsEqual(a, b CSAAgreement) bool {
	if a.AgreementID != b.AgreementID ||
		a.CounterpartyID != b.CounterpartyID ||
		a.CounterpartyBIC != b.CounterpartyBIC ||
		a.BaseCurrency != b.BaseCurrency ||
		a.ThresholdMinor != b.ThresholdMinor ||
		a.MinimumTransferAmountMinor != b.MinimumTransferAmountMinor ||
		a.IndependentAmountMinor != b.IndependentAmountMinor ||
		a.RoundingMinor != b.RoundingMinor ||
		len(a.EligibleCollateral) != len(b.EligibleCollateral) {
		return false
	}
	for i := range a.EligibleCollateral {
		if a.EligibleCollateral[i] != b.EligibleCollateral[i] {
			return false
		}
	}
	return true
}

func roundUpToIntegralMultiple(amount, multiple int64) (int64, error) {
	if amount <= 0 {
		return 0, nil
	}
	rem := amount % multiple
	if rem == 0 {
		return amount, nil
	}
	res, ok := safeAddInt64(amount, multiple-rem)
	if !ok {
		return 0, ErrArithmeticOverflow
	}
	return res, nil
}

func roundDownToIntegralMultiple(amount, multiple int64) int64 {
	if amount <= 0 {
		return 0
	}
	return amount - (amount % multiple)
}

var (
	bigBpsScale   = big.NewInt(10_000)
	bigBpsSquared = big.NewInt(100_000_000) // 10000^2
)

// ValueCollateralLotPostHaircut computes the exact pre-haircut and post-haircut BaseCurrency valuation of lot
// using single-step math/big.Int half-to-even banker's rounding:
//
//	PostHaircutBaseMinor = round_half_even(MarketValueMinor * FXRateScaled * (10000 - ValuationHaircutBps) * (10000 - EffectiveFXHaircutBps) * 10^baseDigits / (10^8 * 10000^2 * 10^lotDigits))
func ValueCollateralLotPostHaircut(lot PostedCollateralLot, spec CollateralHaircutSpec, baseCurrency string) (ValuedCollateralLot, error) {
	baseCur := strings.ToUpper(strings.TrimSpace(baseCurrency))
	baseDigits, err := CurrencyMinorDigits(baseCur)
	if err != nil {
		return ValuedCollateralLot{}, err
	}
	specCur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	lotDigits, err := CurrencyMinorDigits(specCur)
	if err != nil {
		return ValuedCollateralLot{}, err
	}
	if lotCur := strings.ToUpper(strings.TrimSpace(lot.Currency)); lotCur != "" && lotCur != specCur {
		return ValuedCollateralLot{}, fmt.Errorf("%w: lot currency %s != eligible asset %s currency %s",
			ErrInvalidCSAMarginRequest, lotCur, spec.AssetCode, specCur)
	}

	dir := CollateralDirection(strings.ToUpper(strings.TrimSpace(string(lot.Direction))))
	if dir != CollateralHeld && dir != CollateralPosted {
		return ValuedCollateralLot{}, fmt.Errorf("%w: invalid collateral direction %q (expected HELD or POSTED)",
			ErrInvalidCSAMarginRequest, lot.Direction)
	}
	if lot.MarketValueMinor <= 0 {
		return ValuedCollateralLot{}, fmt.Errorf("%w: lot MarketValueMinor (%d) must be > 0",
			ErrInvalidCSAMarginRequest, lot.MarketValueMinor)
	}

	fxRate := lot.FXRateScaled
	if specCur == baseCur {
		if fxRate == 0 {
			fxRate = FXRateScale
		} else if fxRate != FXRateScale {
			return ValuedCollateralLot{}, fmt.Errorf("%w: same-currency (%s) collateral FXRateScaled must be %d, got %d",
				ErrInvalidFXRate, baseCur, FXRateScale, fxRate)
		}
	} else if fxRate <= 0 {
		return ValuedCollateralLot{}, fmt.Errorf("%w: cross-currency collateral %s->%s requires FXRateScaled > 0 (got %d)",
			ErrInvalidFXRate, specCur, baseCur, fxRate)
	}

	effFXHaircutBps := int64(0)
	if specCur != baseCur {
		effFXHaircutBps = spec.FXHaircutBps
	}

	// Gross valuation in BaseCurrency minor units
	grossBaseMinor, err := ConvertMinorUnitsBankers(lot.MarketValueMinor, specCur, baseCur, fxRate)
	if err != nil {
		return ValuedCollateralLot{}, err
	}

	// Exact single-step math/big post-haircut valuation:
	// num = MarketValueMinor * fxRate * (10000 - valHaircutBps) * (10000 - effFXHaircutBps) * 10^baseDigits
	// den = FXRateScale * 10000^2 * 10^lotDigits
	num := big.NewInt(lot.MarketValueMinor)
	num.Mul(num, big.NewInt(fxRate))
	num.Mul(num, big.NewInt(10_000-spec.ValuationHaircutBps))
	num.Mul(num, big.NewInt(10_000-effFXHaircutBps))
	if baseDigits > 0 {
		num.Mul(num, pow10Big(baseDigits))
	}

	den := new(big.Int).Mul(denomForSellScale(lotDigits), bigBpsSquared)
	postHaircutBig := RoundBigQuoRem(num, den, RoundHalfEven)
	if !postHaircutBig.IsInt64() {
		return ValuedCollateralLot{}, ErrArithmeticOverflow
	}

	return ValuedCollateralLot{
		LotID:                 strings.TrimSpace(lot.LotID),
		AssetCode:             spec.AssetCode,
		Currency:              specCur,
		Direction:             dir,
		MarketValueMinor:      lot.MarketValueMinor,
		FXRateScaled:          fxRate,
		ValuationHaircutBps:   spec.ValuationHaircutBps,
		EffectiveFXHaircutBps: effFXHaircutBps,
		GrossBaseValueMinor:   grossBaseMinor,
		PostHaircutBaseMinor:  postHaircutBig.Int64(),
	}, nil
}

// EvaluateCSAVariationMargin computes the exact ISDA CSA Paragraph 3 Credit Support Amount, post-haircut held/posted
// collateral values, margin action (`CALL_DELIVERY`, `RETURN_EXCESS`, `POST_DELIVERY`, `RECALL_EXCESS`, or `WITHIN_MTA_NO_ACTION`),
// and rounded RequiredTransferMinor (rounding UP on deliveries and DOWN on returns).
func EvaluateCSAVariationMargin(req CSAVariationMarginRequest) (*CSAVariationMarginResult, error) {
	ag, specMap, err := normalizeAndValidateCSAAgreement(req.Agreement)
	if err != nil {
		return nil, err
	}

	var grossHeld, postHeld, grossPosted, postPosted int64
	valuedLots := make([]ValuedCollateralLot, 0, len(req.CollateralLots))

	for i, lot := range req.CollateralLots {
		code := strings.ToUpper(strings.TrimSpace(lot.AssetCode))
		spec, eligible := specMap[code]
		if !eligible {
			return nil, fmt.Errorf("%w: lot[%d] asset_code %q is not in CSA %s EligibleCollateral",
				ErrIneligibleCollateral, i, lot.AssetCode, ag.AgreementID)
		}
		vLot, err := ValueCollateralLotPostHaircut(lot, spec, ag.BaseCurrency)
		if err != nil {
			return nil, err
		}
		valuedLots = append(valuedLots, vLot)

		var ok bool
		if vLot.Direction == CollateralHeld {
			grossHeld, ok = safeAddInt64(grossHeld, vLot.GrossBaseValueMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			postHeld, ok = safeAddInt64(postHeld, vLot.PostHaircutBaseMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		} else {
			grossPosted, ok = safeAddInt64(grossPosted, vLot.GrossBaseValueMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			postPosted, ok = safeAddInt64(postPosted, vLot.PostHaircutBaseMinor)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
		}
	}

	totalExp, ok := safeAddInt64(req.NetMTMExposureMinor, ag.IndependentAmountMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	var csaMinor int64
	var unrounded int64
	action := CSAActionWithinMTANoAction
	var requiredTransfer int64

	if totalExp >= 0 {
		// Desk is in-the-money (or flat): Counterparty is Pledgor for exposure above ThresholdMinor
		if totalExp > ag.ThresholdMinor {
			csaMinor = totalExp - ag.ThresholdMinor
		}
		if csaMinor == 0 && postHeld == 0 && postPosted > 0 {
			// Exposure fell within threshold while Counterparty still holds collateral posted by Desk -> Desk recalls excess
			unrounded = postPosted
			if unrounded >= ag.MinimumTransferAmountMinor {
				rounded := roundDownToIntegralMultiple(unrounded, ag.RoundingMinor)
				if rounded > 0 {
					action = CSAActionRecallExcess
					requiredTransfer = rounded
				}
			}
		} else {
			netHeld, ok := safeAddInt64(postHeld, -postPosted)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			if csaMinor > netHeld {
				def, ok := safeAddInt64(csaMinor, -netHeld)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				unrounded = def
				if unrounded >= ag.MinimumTransferAmountMinor {
					rounded, err := roundUpToIntegralMultiple(unrounded, ag.RoundingMinor)
					if err != nil {
						return nil, err
					}
					action = CSAActionCallDelivery
					requiredTransfer = rounded
				}
			} else if netHeld > csaMinor {
				exc := netHeld - csaMinor
				if exc > postHeld {
					exc = postHeld
				}
				unrounded = exc
				if unrounded >= ag.MinimumTransferAmountMinor {
					rounded := roundDownToIntegralMultiple(unrounded, ag.RoundingMinor)
					if rounded > 0 {
						action = CSAActionReturnExcess
						requiredTransfer = rounded
					}
				}
			}
		}
	} else {
		// Desk is out-of-the-money: Desk is Pledgor for |totalExp| above ThresholdMinor
		if totalExp == math.MinInt64 {
			return nil, ErrArithmeticOverflow
		}
		absExp := -totalExp
		if absExp > ag.ThresholdMinor {
			csaMinor = absExp - ag.ThresholdMinor
		}
		if csaMinor == 0 && postPosted == 0 && postHeld > 0 {
			// Exposure within threshold while Desk still holds collateral pledged by Counterparty -> Desk returns excess
			unrounded = postHeld
			if unrounded >= ag.MinimumTransferAmountMinor {
				rounded := roundDownToIntegralMultiple(unrounded, ag.RoundingMinor)
				if rounded > 0 {
					action = CSAActionReturnExcess
					requiredTransfer = rounded
				}
			}
		} else {
			netPosted, ok := safeAddInt64(postPosted, -postHeld)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			if csaMinor > netPosted {
				def, ok := safeAddInt64(csaMinor, -netPosted)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				unrounded = def
				if unrounded >= ag.MinimumTransferAmountMinor {
					rounded, err := roundUpToIntegralMultiple(unrounded, ag.RoundingMinor)
					if err != nil {
						return nil, err
					}
					action = CSAActionPostDelivery
					requiredTransfer = rounded
				}
			} else if netPosted > csaMinor {
				exc := netPosted - csaMinor
				if exc > postPosted {
					exc = postPosted
				}
				unrounded = exc
				if unrounded >= ag.MinimumTransferAmountMinor {
					rounded := roundDownToIntegralMultiple(unrounded, ag.RoundingMinor)
					if rounded > 0 {
						action = CSAActionRecallExcess
						requiredTransfer = rounded
					}
				}
			}
		}
	}

	return &CSAVariationMarginResult{
		AgreementID:                ag.AgreementID,
		CounterpartyID:             ag.CounterpartyID,
		BaseCurrency:               ag.BaseCurrency,
		NetMTMExposureMinor:        req.NetMTMExposureMinor,
		IndependentAmountMinor:     ag.IndependentAmountMinor,
		TotalExposureMinor:         totalExp,
		ThresholdMinor:             ag.ThresholdMinor,
		MinimumTransferAmountMinor: ag.MinimumTransferAmountMinor,
		RoundingMinor:              ag.RoundingMinor,
		CreditSupportAmountMinor:   csaMinor,
		GrossHeldBaseMinor:         grossHeld,
		PostHaircutHeldMinor:       postHeld,
		GrossPostedBaseMinor:       grossPosted,
		PostHaircutPostedMinor:     postPosted,
		UnroundedTransferMinor:     unrounded,
		Action:                     action,
		RequiredTransferMinor:      requiredTransfer,
		ValuedLots:                 valuedLots,
	}, nil
}

// ============================================================================
// 4. Segregated Double-Entry CSA Collateral Postings on FXTreasuryDesk
// ============================================================================

// CSACollateralTransferRequest specifies a segregated double-entry collateral pledge/receipt or release/return.
type CSACollateralTransferRequest struct {
	TransferID          string              `json:"transfer_id"`
	UETR                string              `json:"uetr,omitempty"`
	AgreementID         string              `json:"agreement_id"`
	Direction           CollateralDirection `json:"direction"` // "POSTED" (desk margin) or "HELD" (counterparty margin)
	AssetCode           string              `json:"asset_code"`
	Currency            string              `json:"currency,omitempty"`
	AmountMinor         int64               `json:"amount_minor"`
	SettlementAccountID string              `json:"settlement_account_id,omitempty"`
	TransferredAt       time.Time           `json:"transferred_at,omitempty"`
	Reference           string              `json:"reference,omitempty"`
}

// CSACollateralTransferResult reports a committed segregated double-entry CSA collateral posting.
type CSACollateralTransferResult struct {
	TransferID                    string              `json:"transfer_id"`
	UETR                          string              `json:"uetr"`
	AgreementID                   string              `json:"agreement_id"`
	Operation                     string              `json:"operation"` // "POST" or "RELEASE"
	Direction                     CollateralDirection `json:"direction"`
	AssetCode                     string              `json:"asset_code"`
	Currency                      string              `json:"currency"`
	AmountMinor                   int64               `json:"amount_minor"`
	LedgerTxID                    string              `json:"ledger_tx_id"`
	SegregatedAccountID           string              `json:"segregated_account_id"`
	SettlementAccountID           string              `json:"settlement_account_id"`
	AgreementAssetBalanceMinor    int64               `json:"agreement_asset_balance_minor"`
	SegregatedAccountBalanceMinor int64               `json:"segregated_account_balance_minor"`
	TrialBalanceOK                bool                `json:"trial_balance_ok"`
	IdempotentReplay              bool                `json:"idempotent_replay"`
}

type csaTransferIdemEntry struct {
	fingerprint string
	result      *CSACollateralTransferResult
}

func cloneCSATransferResult(r *CSACollateralTransferResult, replay bool) *CSACollateralTransferResult {
	cp := *r
	cp.IdempotentReplay = replay
	return &cp
}

func computeCSATransferFingerprint(op string, req CSACollateralTransferRequest) string {
	return strings.Join([]string{
		op,
		strings.TrimSpace(req.TransferID),
		strings.TrimSpace(req.UETR),
		strings.TrimSpace(req.AgreementID),
		strings.ToUpper(strings.TrimSpace(string(req.Direction))),
		strings.ToUpper(strings.TrimSpace(req.AssetCode)),
		strings.ToUpper(strings.TrimSpace(req.Currency)),
		strconv.FormatInt(req.AmountMinor, 10),
		strings.TrimSpace(req.SettlementAccountID),
		strings.TrimSpace(req.Reference),
	}, "|")
}

func csaPositionBucketKey(agreementID string, dir CollateralDirection, assetCode, ccy string) string {
	return agreementID + "|" + string(dir) + "|" + assetCode + "|" + ccy
}

func isCashCollateralAsset(assetCode, ccy string) bool {
	u := strings.ToUpper(strings.TrimSpace(assetCode))
	return strings.HasSuffix(u, "_CASH") || u == "CASH" || u == strings.ToUpper(strings.TrimSpace(ccy))
}

// RegisterCSAAgreement validates and registers an ISDA CSAAgreement on FXTreasuryDesk.
// Re-registering an identical agreement is idempotent; conflicting specifications return ErrDuplicateCSAAgreement.
func (d *FXTreasuryDesk) RegisterCSAAgreement(ag CSAAgreement) error {
	norm, _, err := normalizeAndValidateCSAAgreement(ag)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.subLedgers[norm.BaseCurrency]; !ok {
		return fmt.Errorf("%w: base_currency %s is not configured on desk %s",
			ErrUnsupportedCurrency, norm.BaseCurrency, d.cfg.DeskID)
	}
	for _, sp := range norm.EligibleCollateral {
		if _, ok := d.subLedgers[sp.Currency]; !ok {
			return fmt.Errorf("%w: eligible collateral %s currency %s is not configured on desk %s",
				ErrUnsupportedCurrency, sp.AssetCode, sp.Currency, d.cfg.DeskID)
		}
	}

	if existing, exists := d.csaAgreements[norm.AgreementID]; exists {
		if csaAgreementsEqual(*existing, norm) {
			return nil
		}
		return fmt.Errorf("%w: %q", ErrDuplicateCSAAgreement, norm.AgreementID)
	}

	stored := cloneCSAAgreement(&norm)
	d.csaAgreements[norm.AgreementID] = &stored
	return nil
}

// GetCSAAgreement returns a copy of a registered CSAAgreement by agreementID.
func (d *FXTreasuryDesk) GetCSAAgreement(agreementID string) (CSAAgreement, bool) {
	id := strings.TrimSpace(agreementID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	ag, ok := d.csaAgreements[id]
	if !ok {
		return CSAAgreement{}, false
	}
	return cloneCSAAgreement(ag), true
}

// FundCustody credits unencumbered securities custody inventory into currency's isolated subledger
// (`Dr fx:<ccy>:asset:csa_custody` / `Cr fx:<ccy>:counterparty_clearing`).
func (d *FXTreasuryDesk) FundCustody(currency string, amountMinor int64, ref string, at time.Time) error {
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	if amountMinor <= 0 {
		return fmt.Errorf("%w: FundCustody amountMinor (%d) must be > 0", ErrUnbalancedPostings, amountMinor)
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return fmt.Errorf("%w: %q is not configured on desk %s", ErrUnsupportedCurrency, currency, d.cfg.DeskID)
	}

	cleanRef := strings.TrimSpace(ref)
	var txID, idemKey string
	if cleanRef != "" {
		txID = fmt.Sprintf("csa-custody-fund-%s-%s", strings.ToLower(ccy), cleanRef)
		idemKey = txID
	} else {
		d.custodyFundSeq++
		txID = fmt.Sprintf("csa-custody-fund-%s-seq-%d", strings.ToLower(ccy), d.custodyFundSeq)
	}

	_, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: idemKey,
		ExternalRef:    cleanRef,
		Description:    fmt.Sprintf("Fund %s CSA securities custody (%s)", ccy, cleanRef),
		Timestamp:      at,
		Postings: []Posting{
			{
				AccountID:   FXCSACustodyAccountID(ccy),
				Type:        EntryDebit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "csa custody securities funding " + cleanRef,
			},
			{
				AccountID:   FXCounterpartyClearingAccountID(ccy),
				Type:        EntryCredit,
				AmountCents: amountMinor,
				AmountMinor: amountMinor,
				Currency:    ccy,
				Memo:        "treasury custody source " + cleanRef,
			},
		},
	})
	return err
}

// CSACollateralBalance returns the active gross minor-unit balance segregated under (agreementID, direction, assetCode).
func (d *FXTreasuryDesk) CSACollateralBalance(agreementID string, direction CollateralDirection, assetCode string) int64 {
	agID := strings.TrimSpace(agreementID)
	dir := CollateralDirection(strings.ToUpper(strings.TrimSpace(string(direction))))
	code := strings.ToUpper(strings.TrimSpace(assetCode))

	d.mu.RLock()
	defer d.mu.RUnlock()

	ag, ok := d.csaAgreements[agID]
	if !ok {
		return 0
	}
	for _, sp := range ag.EligibleCollateral {
		if sp.AssetCode == code {
			return d.csaBalances[csaPositionBucketKey(agID, dir, code, sp.Currency)]
		}
	}
	return 0
}

// PostCSACollateral posts a balanced double-entry collateral pledge (`Direction == "POSTED"` -> `Dr fx:<ccy>:asset:csa_margin_posted` /
// `Cr Nostro|Custody`) or counterparty margin receipt (`Direction == "HELD"` -> `Dr Nostro|Custody` / `Cr fx:<ccy>:liability:csa_margin_held`)
// with TransferID idempotency and exact TrialBalance conservation.
func (d *FXTreasuryDesk) PostCSACollateral(req CSACollateralTransferRequest) (*CSACollateralTransferResult, error) {
	return d.executeCSACollateralTransfer("POST", req)
}

// ReleaseCSACollateral posts a balanced double-entry collateral recall/release (`Direction == "POSTED"` -> `Dr Nostro|Custody` /
// `Cr fx:<ccy>:asset:csa_margin_posted`) or excess margin return to counterparty (`Direction == "HELD"` -> `Dr fx:<ccy>:liability:csa_margin_held` /
// `Cr Nostro|Custody`) with TransferID idempotency, agreement-level balance bounds, and exact TrialBalance conservation.
func (d *FXTreasuryDesk) ReleaseCSACollateral(req CSACollateralTransferRequest) (*CSACollateralTransferResult, error) {
	return d.executeCSACollateralTransfer("RELEASE", req)
}

func (d *FXTreasuryDesk) executeCSACollateralTransfer(op string, req CSACollateralTransferRequest) (*CSACollateralTransferResult, error) {
	trfID := strings.TrimSpace(req.TransferID)
	if trfID == "" {
		return nil, fmt.Errorf("%w: transfer_id is required", ErrInvalidTxID)
	}
	agID := strings.TrimSpace(req.AgreementID)
	if agID == "" {
		return nil, fmt.Errorf("%w: agreement_id is required", ErrCSAAgreementNotFound)
	}
	dir := CollateralDirection(strings.ToUpper(strings.TrimSpace(string(req.Direction))))
	if dir != CollateralHeld && dir != CollateralPosted {
		return nil, fmt.Errorf("%w: invalid direction %q (expected HELD or POSTED)", ErrInvalidCSAMarginRequest, req.Direction)
	}
	if req.AmountMinor <= 0 {
		return nil, fmt.Errorf("%w: amount_minor (%d) must be > 0", ErrUnbalancedPostings, req.AmountMinor)
	}

	uetr := strings.TrimSpace(req.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, err
		}
	} else {
		uetr = DeterministicUETR(fmt.Sprintf("csa-collateral:%s:%s:%s", op, agID, trfID))
	}

	fp := computeCSATransferFingerprint(op, req)

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing, exists := d.csaTransfers[trfID]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: transfer_id=%q reused with conflicting parameters", ErrCSACollateralConflict, trfID)
		}
		return cloneCSATransferResult(existing.result, true), nil
	}

	ag, ok := d.csaAgreements[agID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrCSAAgreementNotFound, agID)
	}

	assetCode := strings.ToUpper(strings.TrimSpace(req.AssetCode))
	var matchedSpec *CollateralHaircutSpec
	for i := range ag.EligibleCollateral {
		if ag.EligibleCollateral[i].AssetCode == assetCode {
			matchedSpec = &ag.EligibleCollateral[i]
			break
		}
	}
	if matchedSpec == nil {
		return nil, fmt.Errorf("%w: asset %q is not eligible under CSA %s", ErrIneligibleCollateral, req.AssetCode, agID)
	}

	ccy := matchedSpec.Currency
	if reqCur := strings.ToUpper(strings.TrimSpace(req.Currency)); reqCur != "" && reqCur != ccy {
		return nil, fmt.Errorf("%w: currency %s != eligible asset %s currency %s",
			ErrCurrencyMismatch, reqCur, assetCode, ccy)
	}

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %s not configured on desk %s", ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	bucketKey := csaPositionBucketKey(agID, dir, assetCode, ccy)
	currentBucketBal := d.csaBalances[bucketKey]
	if op == "RELEASE" && currentBucketBal < req.AmountMinor {
		return nil, fmt.Errorf("%w: CSA %s %s %s has %d minor units, cannot release %d",
			ErrInsufficientCSACollateral, agID, dir, assetCode, currentBucketBal, req.AmountMinor)
	}

	// Resolve settlement asset account (Nostro Reserve vs CSA Securities Custody)
	settlementAcctID := strings.TrimSpace(req.SettlementAccountID)
	if settlementAcctID != "" {
		accSpec, registered := sub.Account(settlementAcctID)
		if !registered {
			return nil, fmt.Errorf("%w: settlement_account_id %q in %s subledger", ErrAccountNotFound, settlementAcctID, ccy)
		}
		if accSpec.Type != AccountAsset {
			return nil, fmt.Errorf("%w: settlement_account_id %q must be an ASSET account (got %s)",
				ErrInvalidCSAMarginRequest, settlementAcctID, accSpec.Type)
		}
	} else if op == "POST" {
		if isCashCollateralAsset(assetCode, ccy) {
			settlementAcctID = FXNostroReserveAccountID(ccy)
		} else if dir == CollateralHeld {
			settlementAcctID = FXCSACustodyAccountID(ccy)
		} else {
			// CollateralPosted for non-cash security: prefer Custody if funded, else Nostro cash-settled pledge
			custodyID := FXCSACustodyAccountID(ccy)
			if sub.Balance(custodyID) > 0 {
				settlementAcctID = custodyID
			} else {
				settlementAcctID = FXNostroReserveAccountID(ccy)
			}
		}
	} else {
		// op == "RELEASE": match the settlement account where this CSA bucket is held/funded
		acctMap := d.csaAccountBuckets[bucketKey]
		custodyID := FXCSACustodyAccountID(ccy)
		nostroID := FXNostroReserveAccountID(ccy)
		if acctMap != nil && acctMap[custodyID] >= req.AmountMinor {
			settlementAcctID = custodyID
		} else if acctMap != nil && acctMap[nostroID] >= req.AmountMinor {
			settlementAcctID = nostroID
		} else if isCashCollateralAsset(assetCode, ccy) {
			settlementAcctID = nostroID
		} else {
			settlementAcctID = custodyID
		}
	}

	if op == "RELEASE" {
		if acctMap := d.csaAccountBuckets[bucketKey]; acctMap != nil && acctMap[settlementAcctID] < req.AmountMinor {
			return nil, fmt.Errorf("%w: CSA %s %s %s has only %d backed by %s, cannot release %d",
				ErrInsufficientCSACollateral, agID, dir, assetCode, acctMap[settlementAcctID], settlementAcctID, req.AmountMinor)
		}
	}

	// Enforce sufficient source asset liquidity when debiting from Nostro/Custody (POSTED pledge or HELD return)
	if (op == "POST" && dir == CollateralPosted) || (op == "RELEASE" && dir == CollateralHeld) {
		avail := sub.Balance(settlementAcctID)
		if avail < req.AmountMinor {
			return nil, fmt.Errorf("%w: %s (%s) balance %d < required %d",
				ErrInsufficientNostroLiquidity, settlementAcctID, ccy, avail, req.AmountMinor)
		}
	}

	segregatedAcctID := FXCSAMarginPostedAccountID(ccy)
	if dir == CollateralHeld {
		segregatedAcctID = FXCSAMarginHeldAccountID(ccy)
	}

	at := req.TransferredAt
	if at.IsZero() {
		at = time.Now().UTC()
	}

	txID := fmt.Sprintf("csa-%s-%s", strings.ToLower(op), trfID)
	var postings []Posting
	var desc string

	switch {
	case op == "POST" && dir == CollateralPosted:
		// Desk pledges margin to counterparty: Dr csa_margin_posted (Asset +), Cr Nostro/Custody (Asset -)
		desc = fmt.Sprintf("Post CSA %s collateral %s (%s)", ccy, assetCode, agID)
		postings = []Posting{
			{
				AccountID:   segregatedAcctID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "segregated csa margin posted " + agID,
			},
			{
				AccountID:   settlementAcctID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "pledge collateral " + assetCode + " " + trfID,
			},
		}
	case op == "RELEASE" && dir == CollateralPosted:
		// Desk recalls/releases its posted margin from counterparty: Dr Nostro/Custody (Asset +), Cr csa_margin_posted (Asset -)
		desc = fmt.Sprintf("Release/recall posted CSA %s collateral %s (%s)", ccy, assetCode, agID)
		postings = []Posting{
			{
				AccountID:   settlementAcctID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "recall posted collateral " + assetCode + " " + trfID,
			},
			{
				AccountID:   segregatedAcctID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "relieve segregated csa margin posted " + agID,
			},
		}
	case op == "POST" && dir == CollateralHeld:
		// Counterparty delivers margin to desk: Dr Nostro/Custody (Asset +), Cr csa_margin_held (Liability +)
		desc = fmt.Sprintf("Receive held CSA %s collateral %s (%s)", ccy, assetCode, agID)
		postings = []Posting{
			{
				AccountID:   settlementAcctID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "receive counterparty collateral " + assetCode + " " + trfID,
			},
			{
				AccountID:   segregatedAcctID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "segregated csa margin held liability " + agID,
			},
		}
	case op == "RELEASE" && dir == CollateralHeld:
		// Desk returns excess held margin to counterparty: Dr csa_margin_held (Liability -), Cr Nostro/Custody (Asset -)
		desc = fmt.Sprintf("Return held CSA %s collateral %s (%s)", ccy, assetCode, agID)
		postings = []Posting{
			{
				AccountID:   segregatedAcctID,
				Type:        EntryDebit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "reduce segregated csa margin held liability " + agID,
			},
			{
				AccountID:   settlementAcctID,
				Type:        EntryCredit,
				AmountCents: req.AmountMinor,
				AmountMinor: req.AmountMinor,
				Currency:    ccy,
				Memo:        "return counterparty collateral " + assetCode + " " + trfID,
			},
		}
	}

	committed, err := sub.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: txID,
		ExternalRef:    uetr,
		Description:    desc,
		Timestamp:      at,
		Metadata: map[string]string{
			"csa_agreement_id": agID,
			"csa_transfer_id":  trfID,
			"csa_operation":    op,
			"csa_direction":    string(dir),
			"csa_asset_code":   assetCode,
			"uetr":             uetr,
		},
		Postings: postings,
	})
	if err != nil {
		return nil, err
	}

	if d.csaAccountBuckets[bucketKey] == nil {
		d.csaAccountBuckets[bucketKey] = make(map[string]int64)
	}
	if op == "POST" {
		d.csaBalances[bucketKey] = currentBucketBal + req.AmountMinor
		d.csaAccountBuckets[bucketKey][settlementAcctID] += req.AmountMinor
	} else {
		d.csaBalances[bucketKey] = currentBucketBal - req.AmountMinor
		d.csaAccountBuckets[bucketKey][settlementAcctID] -= req.AmountMinor
	}

	tb, tbErr := sub.TrialBalance(ccy)
	tbOK := tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor

	res := &CSACollateralTransferResult{
		TransferID:                    trfID,
		UETR:                          uetr,
		AgreementID:                   agID,
		Operation:                     op,
		Direction:                     dir,
		AssetCode:                     assetCode,
		Currency:                      ccy,
		AmountMinor:                   req.AmountMinor,
		LedgerTxID:                    committed.TxID,
		SegregatedAccountID:           segregatedAcctID,
		SettlementAccountID:           settlementAcctID,
		AgreementAssetBalanceMinor:    d.csaBalances[bucketKey],
		SegregatedAccountBalanceMinor: sub.Balance(segregatedAcctID),
		TrialBalanceOK:                tbOK,
		IdempotentReplay:              false,
	}
	d.csaTransfers[trfID] = &csaTransferIdemEntry{
		fingerprint: fp,
		result:      res,
	}
	return cloneCSATransferResult(res, false), nil
}

// ============================================================================
// 5. ISO 20022 colr.003.001.04 (MarginCallRequestV04) & colr.004.001.04 (MarginCallResponseV04)
// ============================================================================

// Colr003MarginCallRequest represents an ISO 20022 colr.003.001.04 MarginCallRequestV04 document.
type Colr003MarginCallRequest struct {
	MarginCallRequestID        string    `json:"margin_call_request_id"`
	UETR                       string    `json:"uetr,omitempty"`
	CreationDateTime           time.Time `json:"creation_date_time"`
	ValuationDate              string    `json:"valuation_date"`
	AgreementID                string    `json:"agreement_id"`
	AgreementDate              string    `json:"agreement_date,omitempty"`
	BaseCurrency               string    `json:"base_currency"`
	PartyABIC                  string    `json:"party_a_bic"`
	PartyAName                 string    `json:"party_a_name,omitempty"`
	PartyBBIC                  string    `json:"party_b_bic"`
	PartyBName                 string    `json:"party_b_name,omitempty"`
	NetExposureMinor           int64     `json:"net_exposure_minor"`
	IndependentAmountMinor     int64     `json:"independent_amount_minor,omitempty"`
	ThresholdMinor             int64     `json:"threshold_minor"`
	MinimumTransferAmountMinor int64     `json:"minimum_transfer_amount_minor"`
	RoundingMinor              int64     `json:"rounding_minor,omitempty"`
	HeldCollateralMinor        int64     `json:"held_collateral_minor"`
	PostedCollateralMinor      int64     `json:"posted_collateral_minor"`
	MarginDeliveryMinor        int64     `json:"margin_delivery_minor,omitempty"`
	MarginReturnMinor          int64     `json:"margin_return_minor,omitempty"`
	ExpectedCollateralType     string    `json:"expected_collateral_type,omitempty"` // "CASH", "SECU", "MIXE"
	Description                string    `json:"description,omitempty"`
}

// Colr004MarginCallResponse represents an ISO 20022 colr.004.001.04 MarginCallResponseV04 document.
type Colr004MarginCallResponse struct {
	MarginCallResponseID string    `json:"margin_call_response_id"`
	MarginCallRequestID  string    `json:"margin_call_request_id"`
	UETR                 string    `json:"uetr,omitempty"`
	CreationDateTime     time.Time `json:"creation_date_time"`
	AgreementID          string    `json:"agreement_id"`
	Currency             string    `json:"currency"`
	PartyABIC            string    `json:"party_a_bic"`
	PartyAName           string    `json:"party_a_name,omitempty"`
	PartyBBIC            string    `json:"party_b_bic"`
	PartyBName           string    `json:"party_b_name,omitempty"`
	ResponseStatus       string    `json:"response_status"` // "ACPT", "PART", or "RJCT"
	CalledAmountMinor    int64     `json:"called_amount_minor,omitempty"`
	AgreedAmountMinor    int64     `json:"agreed_amount_minor"`
	DisputedAmountMinor  int64     `json:"disputed_amount_minor"`
	DisputeReasonCode    string    `json:"dispute_reason_code,omitempty"`
	DisputeReasonText    string    `json:"dispute_reason_text,omitempty"`
}

// BuildColr003FromVariationMargin constructs a Colr003MarginCallRequest from an EvaluateCSAVariationMargin result.
func BuildColr003FromVariationMargin(
	marginCallRequestID string,
	ag CSAAgreement,
	partyABIC string,
	vm *CSAVariationMarginResult,
	valuationTime time.Time,
) (*Colr003MarginCallRequest, error) {
	if vm == nil {
		return nil, fmt.Errorf("%w: nil CSAVariationMarginResult", ErrInvalidISO20022)
	}
	if vm.RequiredTransferMinor <= 0 || vm.Action == CSAActionWithinMTANoAction {
		return nil, fmt.Errorf("%w: CSA variation margin action %q requires no margin call transfer",
			ErrInvalidISO20022, vm.Action)
	}
	if valuationTime.IsZero() {
		valuationTime = time.Now().UTC()
	}

	req := &Colr003MarginCallRequest{
		MarginCallRequestID:        strings.TrimSpace(marginCallRequestID),
		UETR:                       DeterministicUETR("colr003:" + strings.TrimSpace(marginCallRequestID) + ":" + ag.AgreementID),
		CreationDateTime:           valuationTime.UTC(),
		ValuationDate:              valuationTime.UTC().Format("2006-01-02"),
		AgreementID:                strings.TrimSpace(ag.AgreementID),
		BaseCurrency:               strings.ToUpper(strings.TrimSpace(ag.BaseCurrency)),
		PartyABIC:                  strings.TrimSpace(partyABIC),
		PartyBBIC:                  strings.TrimSpace(ag.CounterpartyBIC),
		PartyBName:                 strings.TrimSpace(ag.CounterpartyID),
		NetExposureMinor:           vm.NetMTMExposureMinor,
		IndependentAmountMinor:     vm.IndependentAmountMinor,
		ThresholdMinor:             vm.ThresholdMinor,
		MinimumTransferAmountMinor: vm.MinimumTransferAmountMinor,
		RoundingMinor:              vm.RoundingMinor,
		HeldCollateralMinor:        vm.PostHaircutHeldMinor,
		PostedCollateralMinor:      vm.PostHaircutPostedMinor,
	}

	switch vm.Action {
	case CSAActionCallDelivery, CSAActionPostDelivery:
		req.MarginDeliveryMinor = vm.RequiredTransferMinor
	case CSAActionReturnExcess, CSAActionRecallExcess:
		req.MarginReturnMinor = vm.RequiredTransferMinor
	default:
		return nil, fmt.Errorf("%w: unsupported variation margin action %q", ErrInvalidISO20022, vm.Action)
	}
	return req, nil
}

type xmlColrParty struct {
	AnyBIC string `xml:"AnyBIC"`
	Nm     string `xml:"Nm,omitempty"`
}

type xmlColrOblgtn struct {
	PtyA xmlColrParty `xml:"PtyA"`
	PtyB xmlColrParty `xml:"PtyB"`
}

type xmlColrAgrmt struct {
	AgrmtId string `xml:"AgrmtId"`
	AgrmtDt string `xml:"AgrmtDt,omitempty"`
	BaseCcy string `xml:"BaseCcy"`
}

type xmlColr003MrgnDtls struct {
	XpsrAmt          xmlActiveCurrencyAndAmt  `xml:"XpsrAmt"`
	XpsrCdtDbtInd    string                   `xml:"XpsrCdtDbtInd"`
	IndpdntAmt       *xmlActiveCurrencyAndAmt `xml:"IndpdntAmt,omitempty"`
	IndpdntCdtDbtInd string                   `xml:"IndpdntCdtDbtInd,omitempty"`
	ThrshldAmt       xmlActiveCurrencyAndAmt  `xml:"ThrshldAmt"`
	MinTrfAmt        xmlActiveCurrencyAndAmt  `xml:"MinTrfAmt"`
	RndgAmt          *xmlActiveCurrencyAndAmt `xml:"RndgAmt,omitempty"`
	HldCollVal       xmlActiveCurrencyAndAmt  `xml:"HldCollVal"`
	PstdCollVal      xmlActiveCurrencyAndAmt  `xml:"PstdCollVal"`
}

type xmlColr003CallRslt struct {
	MrgnAmtDlvry *xmlActiveCurrencyAndAmt `xml:"MrgnAmtDlvry,omitempty"`
	MrgnAmtRtrn  *xmlActiveCurrencyAndAmt `xml:"MrgnAmtRtrn,omitempty"`
}

type xmlColr003Root struct {
	MrgnCallReqId string             `xml:"MrgnCallReqId"`
	UETR          string             `xml:"UETR,omitempty"`
	CreDtTm       string             `xml:"CreDtTm"`
	ValtnDt       string             `xml:"ValtnDt"`
	Oblgtn        xmlColrOblgtn      `xml:"Oblgtn"`
	Agrmt         xmlColrAgrmt       `xml:"Agrmt"`
	MrgnDtls      xmlColr003MrgnDtls `xml:"MrgnDtls"`
	MrgnCallRslt  xmlColr003CallRslt `xml:"MrgnCallRslt"`
	ExpctdCollTp  string             `xml:"ExpctdCollTp,omitempty"`
	AddtlInf      string             `xml:"AddtlInf,omitempty"`
}

type xmlColr003Document struct {
	XMLName     xml.Name       `xml:"Document"`
	Xmlns       string         `xml:"xmlns,attr"`
	MrgnCallReq xmlColr003Root `xml:"MrgnCallReq"`
}

func validateDisputeReasonCode(code string) error {
	if len(code) < 3 || len(code) > 35 {
		return fmt.Errorf("%w: DisputeReasonCode %q length must be in [3, 35]", ErrInvalidISO20022, code)
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return fmt.Errorf("%w: DisputeReasonCode %q contains invalid character %q", ErrInvalidISO20022, code, c)
		}
	}
	return nil
}

// EncodeISO20022Colr003 validates all BICs, ISO 4217 currency scales, UETR, agreement identifiers, exposure,
// and mutually exclusive delivery/return margin call amounts, emitting canonical ISO 20022 colr.003.001.04 XML.
func EncodeISO20022Colr003(req *Colr003MarginCallRequest) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil Colr003MarginCallRequest", ErrInvalidISO20022)
	}
	callID := strings.TrimSpace(req.MarginCallRequestID)
	if callID == "" {
		return nil, fmt.Errorf("%w: colr.003 MrgnCallReqId is required", ErrInvalidISO20022)
	}
	agID := strings.TrimSpace(req.AgreementID)
	if agID == "" {
		return nil, fmt.Errorf("%w: colr.003 AgrmtId is required", ErrInvalidISO20022)
	}

	uetr := strings.TrimSpace(req.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: colr.003 UETR: %w", ErrInvalidISO20022, err)
		}
	}

	ccy := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: colr.003 BaseCurrency: %w", ErrInvalidISO20022, err)
	}

	ptyABIC := strings.TrimSpace(req.PartyABIC)
	if err := ValidateBICFI(ptyABIC); err != nil {
		return nil, fmt.Errorf("%w: colr.003 PartyABIC: %w", ErrInvalidISO20022, err)
	}
	ptyBBIC := strings.TrimSpace(req.PartyBBIC)
	if err := ValidateBICFI(ptyBBIC); err != nil {
		return nil, fmt.Errorf("%w: colr.003 PartyBBIC: %w", ErrInvalidISO20022, err)
	}

	creTime := req.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	valDt := strings.TrimSpace(req.ValuationDate)
	if valDt == "" {
		valDt = creTime.UTC().Format("2006-01-02")
	} else {
		var err error
		valDt, err = parseISODateStrict(valDt, "ValtnDt")
		if err != nil {
			return nil, err
		}
	}

	agDt := strings.TrimSpace(req.AgreementDate)
	if agDt != "" {
		var err error
		agDt, err = parseISODateStrict(agDt, "AgrmtDt")
		if err != nil {
			return nil, err
		}
	}

	if req.ThresholdMinor < 0 {
		return nil, fmt.Errorf("%w: colr.003 ThresholdMinor (%d) must be >= 0", ErrInvalidISO20022, req.ThresholdMinor)
	}
	if req.MinimumTransferAmountMinor < 0 {
		return nil, fmt.Errorf("%w: colr.003 MinimumTransferAmountMinor (%d) must be >= 0",
			ErrInvalidISO20022, req.MinimumTransferAmountMinor)
	}
	if req.RoundingMinor < 0 {
		return nil, fmt.Errorf("%w: colr.003 RoundingMinor (%d) must be >= 0", ErrInvalidISO20022, req.RoundingMinor)
	}
	if req.HeldCollateralMinor < 0 || req.PostedCollateralMinor < 0 {
		return nil, fmt.Errorf("%w: colr.003 HeldCollateralMinor (%d) and PostedCollateralMinor (%d) must be >= 0",
			ErrInvalidISO20022, req.HeldCollateralMinor, req.PostedCollateralMinor)
	}

	if req.MarginDeliveryMinor < 0 || req.MarginReturnMinor < 0 {
		return nil, fmt.Errorf("%w: colr.003 MarginDeliveryMinor (%d) and MarginReturnMinor (%d) cannot be negative",
			ErrInvalidISO20022, req.MarginDeliveryMinor, req.MarginReturnMinor)
	}
	if (req.MarginDeliveryMinor == 0 && req.MarginReturnMinor == 0) ||
		(req.MarginDeliveryMinor > 0 && req.MarginReturnMinor > 0) {
		return nil, fmt.Errorf("%w: colr.003 requires exactly one positive MarginDeliveryMinor (%d) or MarginReturnMinor (%d)",
			ErrInvalidISO20022, req.MarginDeliveryMinor, req.MarginReturnMinor)
	}

	xpsrStr, xpsrInd, err := formatSignedBalanceToAmtInd(req.NetExposureMinor, ccy)
	if err != nil {
		return nil, err
	}

	var indpdntElem *xmlActiveCurrencyAndAmt
	var indpdntInd string
	if req.IndependentAmountMinor != 0 {
		iaStr, iaInd, err := formatSignedBalanceToAmtInd(req.IndependentAmountMinor, ccy)
		if err != nil {
			return nil, err
		}
		indpdntElem = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: iaStr}
		indpdntInd = iaInd
	}

	thStr, err := FormatMinorAmount(req.ThresholdMinor, ccy)
	if err != nil {
		return nil, err
	}
	mtaStr, err := FormatMinorAmount(req.MinimumTransferAmountMinor, ccy)
	if err != nil {
		return nil, err
	}
	var rndElem *xmlActiveCurrencyAndAmt
	if req.RoundingMinor > 0 {
		rndStr, err := FormatMinorAmount(req.RoundingMinor, ccy)
		if err != nil {
			return nil, err
		}
		rndElem = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: rndStr}
	}
	hldStr, err := FormatMinorAmount(req.HeldCollateralMinor, ccy)
	if err != nil {
		return nil, err
	}
	pstdStr, err := FormatMinorAmount(req.PostedCollateralMinor, ccy)
	if err != nil {
		return nil, err
	}

	var callRslt xmlColr003CallRslt
	if req.MarginDeliveryMinor > 0 {
		dlvStr, err := FormatMinorAmount(req.MarginDeliveryMinor, ccy)
		if err != nil {
			return nil, err
		}
		callRslt.MrgnAmtDlvry = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: dlvStr}
	} else {
		rtrnStr, err := FormatMinorAmount(req.MarginReturnMinor, ccy)
		if err != nil {
			return nil, err
		}
		callRslt.MrgnAmtRtrn = &xmlActiveCurrencyAndAmt{Ccy: ccy, Value: rtrnStr}
	}

	expColl := strings.ToUpper(strings.TrimSpace(req.ExpectedCollateralType))
	if expColl != "" && expColl != "CASH" && expColl != "SECU" && expColl != "MIXE" {
		return nil, fmt.Errorf("%w: unsupported colr.003 ExpectedCollateralType %q (expected CASH, SECU, or MIXE)",
			ErrInvalidISO20022, req.ExpectedCollateralType)
	}

	doc := xmlColr003Document{
		Xmlns: ISO20022Colr003Namespace,
		MrgnCallReq: xmlColr003Root{
			MrgnCallReqId: callID,
			UETR:          uetr,
			CreDtTm:       formatRFC3339UTC(creTime),
			ValtnDt:       valDt,
			Oblgtn: xmlColrOblgtn{
				PtyA: xmlColrParty{AnyBIC: ptyABIC, Nm: strings.TrimSpace(req.PartyAName)},
				PtyB: xmlColrParty{AnyBIC: ptyBBIC, Nm: strings.TrimSpace(req.PartyBName)},
			},
			Agrmt: xmlColrAgrmt{
				AgrmtId: agID,
				AgrmtDt: agDt,
				BaseCcy: ccy,
			},
			MrgnDtls: xmlColr003MrgnDtls{
				XpsrAmt:          xmlActiveCurrencyAndAmt{Ccy: ccy, Value: xpsrStr},
				XpsrCdtDbtInd:    xpsrInd,
				IndpdntAmt:       indpdntElem,
				IndpdntCdtDbtInd: indpdntInd,
				ThrshldAmt:       xmlActiveCurrencyAndAmt{Ccy: ccy, Value: thStr},
				MinTrfAmt:        xmlActiveCurrencyAndAmt{Ccy: ccy, Value: mtaStr},
				RndgAmt:          rndElem,
				HldCollVal:       xmlActiveCurrencyAndAmt{Ccy: ccy, Value: hldStr},
				PstdCollVal:      xmlActiveCurrencyAndAmt{Ccy: ccy, Value: pstdStr},
			},
			MrgnCallRslt: callRslt,
			ExpctdCollTp: expColl,
			AddtlInf:     strings.TrimSpace(req.Description),
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func parseColrAmountMatchingCurrency(elem xmlActiveCurrencyAndAmt, expectedCur, fieldName string, strictlyPositive bool) (int64, error) {
	c := strings.ToUpper(strings.TrimSpace(elem.Ccy))
	if c == "" {
		return 0, fmt.Errorf("%w: missing Ccy attribute on %s", ErrInvalidISO20022, fieldName)
	}
	if c != expectedCur {
		return 0, fmt.Errorf("%w: %s Ccy %s != agreement BaseCcy %s", ErrInvalidISO20022, fieldName, c, expectedCur)
	}
	if strictlyPositive {
		return parseStrictMinorAmountExactScale(elem.Value, expectedCur, fieldName)
	}
	return parseNonNegativeMinorAmountExactScale(elem.Value, expectedCur, fieldName)
}

// ParseISO20022Colr003 parses and strictly validates an ISO 20022 colr.003.001.04 MarginCallRequestV04 XML document.
func ParseISO20022Colr003(xmlData []byte) (*Colr003MarginCallRequest, error) {
	var doc xmlColr003Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: colr.003 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Colr003Namespace {
		return nil, fmt.Errorf("%w: unexpected colr.003 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Colr003Namespace)
	}

	r := doc.MrgnCallReq
	callID := strings.TrimSpace(r.MrgnCallReqId)
	if callID == "" {
		return nil, fmt.Errorf("%w: missing MrgnCallReqId", ErrInvalidISO20022)
	}
	uetr := strings.TrimSpace(r.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: colr.003 UETR: %w", ErrInvalidISO20022, err)
		}
	}

	creDt, err := parseRFC3339Strict(r.CreDtTm, "MrgnCallReq.CreDtTm")
	if err != nil {
		return nil, err
	}
	valDt, err := parseISODateStrict(r.ValtnDt, "MrgnCallReq.ValtnDt")
	if err != nil {
		return nil, err
	}

	agID := strings.TrimSpace(r.Agrmt.AgrmtId)
	if agID == "" {
		return nil, fmt.Errorf("%w: missing Agrmt.AgrmtId", ErrInvalidISO20022)
	}
	var agDt string
	if strings.TrimSpace(r.Agrmt.AgrmtDt) != "" {
		agDt, err = parseISODateStrict(r.Agrmt.AgrmtDt, "Agrmt.AgrmtDt")
		if err != nil {
			return nil, err
		}
	}

	ccy := strings.ToUpper(strings.TrimSpace(r.Agrmt.BaseCcy))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: Agrmt.BaseCcy: %w", ErrInvalidISO20022, err)
	}

	ptyABIC := strings.TrimSpace(r.Oblgtn.PtyA.AnyBIC)
	if err := ValidateBICFI(ptyABIC); err != nil {
		return nil, fmt.Errorf("%w: Oblgtn.PtyA.AnyBIC: %w", ErrInvalidISO20022, err)
	}
	ptyBBIC := strings.TrimSpace(r.Oblgtn.PtyB.AnyBIC)
	if err := ValidateBICFI(ptyBBIC); err != nil {
		return nil, fmt.Errorf("%w: Oblgtn.PtyB.AnyBIC: %w", ErrInvalidISO20022, err)
	}

	xpsrAbs, err := parseColrAmountMatchingCurrency(r.MrgnDtls.XpsrAmt, ccy, "MrgnDtls.XpsrAmt", false)
	if err != nil {
		return nil, err
	}
	xpsrInd := strings.ToUpper(strings.TrimSpace(r.MrgnDtls.XpsrCdtDbtInd))
	if xpsrInd == "" {
		xpsrInd = "CRDT"
	}
	if xpsrInd != "CRDT" && xpsrInd != "DBIT" {
		return nil, fmt.Errorf("%w: invalid MrgnDtls.XpsrCdtDbtInd %q", ErrInvalidISO20022, r.MrgnDtls.XpsrCdtDbtInd)
	}
	netExp := xpsrAbs
	if xpsrInd == "DBIT" {
		netExp = -xpsrAbs
	}

	var iaSigned int64
	if r.MrgnDtls.IndpdntAmt != nil {
		iaAbs, err := parseColrAmountMatchingCurrency(*r.MrgnDtls.IndpdntAmt, ccy, "MrgnDtls.IndpdntAmt", false)
		if err != nil {
			return nil, err
		}
		iaInd := strings.ToUpper(strings.TrimSpace(r.MrgnDtls.IndpdntCdtDbtInd))
		if iaInd == "" {
			iaInd = "CRDT"
		}
		if iaInd != "CRDT" && iaInd != "DBIT" {
			return nil, fmt.Errorf("%w: invalid MrgnDtls.IndpdntCdtDbtInd %q", ErrInvalidISO20022, r.MrgnDtls.IndpdntCdtDbtInd)
		}
		iaSigned = iaAbs
		if iaInd == "DBIT" {
			iaSigned = -iaAbs
		}
	}

	thMinor, err := parseColrAmountMatchingCurrency(r.MrgnDtls.ThrshldAmt, ccy, "MrgnDtls.ThrshldAmt", false)
	if err != nil {
		return nil, err
	}
	mtaMinor, err := parseColrAmountMatchingCurrency(r.MrgnDtls.MinTrfAmt, ccy, "MrgnDtls.MinTrfAmt", false)
	if err != nil {
		return nil, err
	}
	var rndMinor int64
	if r.MrgnDtls.RndgAmt != nil {
		rndMinor, err = parseColrAmountMatchingCurrency(*r.MrgnDtls.RndgAmt, ccy, "MrgnDtls.RndgAmt", true)
		if err != nil {
			return nil, err
		}
	}
	hldMinor, err := parseColrAmountMatchingCurrency(r.MrgnDtls.HldCollVal, ccy, "MrgnDtls.HldCollVal", false)
	if err != nil {
		return nil, err
	}
	pstdMinor, err := parseColrAmountMatchingCurrency(r.MrgnDtls.PstdCollVal, ccy, "MrgnDtls.PstdCollVal", false)
	if err != nil {
		return nil, err
	}

	hasDlv := r.MrgnCallRslt.MrgnAmtDlvry != nil
	hasRtrn := r.MrgnCallRslt.MrgnAmtRtrn != nil
	if hasDlv == hasRtrn {
		return nil, fmt.Errorf("%w: MrgnCallRslt must specify exactly one of MrgnAmtDlvry or MrgnAmtRtrn", ErrInvalidISO20022)
	}

	var dlvMinor, rtrnMinor int64
	if hasDlv {
		dlvMinor, err = parseColrAmountMatchingCurrency(*r.MrgnCallRslt.MrgnAmtDlvry, ccy, "MrgnCallRslt.MrgnAmtDlvry", true)
		if err != nil {
			return nil, err
		}
	} else {
		rtrnMinor, err = parseColrAmountMatchingCurrency(*r.MrgnCallRslt.MrgnAmtRtrn, ccy, "MrgnCallRslt.MrgnAmtRtrn", true)
		if err != nil {
			return nil, err
		}
	}

	expColl := strings.ToUpper(strings.TrimSpace(r.ExpctdCollTp))
	if expColl != "" && expColl != "CASH" && expColl != "SECU" && expColl != "MIXE" {
		return nil, fmt.Errorf("%w: unsupported ExpctdCollTp %q", ErrInvalidISO20022, r.ExpctdCollTp)
	}

	return &Colr003MarginCallRequest{
		MarginCallRequestID:        callID,
		UETR:                       uetr,
		CreationDateTime:           creDt,
		ValuationDate:              valDt,
		AgreementID:                agID,
		AgreementDate:              agDt,
		BaseCurrency:               ccy,
		PartyABIC:                  ptyABIC,
		PartyAName:                 strings.TrimSpace(r.Oblgtn.PtyA.Nm),
		PartyBBIC:                  ptyBBIC,
		PartyBName:                 strings.TrimSpace(r.Oblgtn.PtyB.Nm),
		NetExposureMinor:           netExp,
		IndependentAmountMinor:     iaSigned,
		ThresholdMinor:             thMinor,
		MinimumTransferAmountMinor: mtaMinor,
		RoundingMinor:              rndMinor,
		HeldCollateralMinor:        hldMinor,
		PostedCollateralMinor:      pstdMinor,
		MarginDeliveryMinor:        dlvMinor,
		MarginReturnMinor:          rtrnMinor,
		ExpectedCollateralType:     expColl,
		Description:                strings.TrimSpace(r.AddtlInf),
	}, nil
}

type xmlColr004DsptDtls struct {
	DsptRsnCd  string `xml:"DsptRsnCd"`
	DsptRsnTxt string `xml:"DsptRsnTxt,omitempty"`
}

type xmlColr004RspnDtls struct {
	RspnSts  string                   `xml:"RspnSts"`
	ClldAmt  xmlActiveCurrencyAndAmt  `xml:"ClldAmt"`
	AgrdAmt  xmlActiveCurrencyAndAmt  `xml:"AgrdAmt"`
	DsptdAmt xmlActiveCurrencyAndAmt  `xml:"DsptdAmt"`
	DsptDtls *xmlColr004DsptDtls      `xml:"DsptDtls,omitempty"`
}

type xmlColr004Root struct {
	MrgnCallRspnId string             `xml:"MrgnCallRspnId"`
	MrgnCallReqId  string             `xml:"MrgnCallReqId"`
	UETR           string             `xml:"UETR,omitempty"`
	CreDtTm        string             `xml:"CreDtTm"`
	Oblgtn         xmlColrOblgtn      `xml:"Oblgtn"`
	Agrmt          xmlColrAgrmt       `xml:"Agrmt"`
	RspnDtls       xmlColr004RspnDtls `xml:"RspnDtls"`
}

type xmlColr004Document struct {
	XMLName      xml.Name       `xml:"Document"`
	Xmlns        string         `xml:"xmlns,attr"`
	MrgnCallRspn xmlColr004Root `xml:"MrgnCallRspn"`
}

func validateColr004AmountsAndDispute(
	sts string,
	calledMinor int64,
	agreedMinor int64,
	disputedMinor int64,
	reasonCode string,
) (effectiveCalled int64, normReason string, err error) {
	if agreedMinor < 0 || disputedMinor < 0 || calledMinor < 0 {
		return 0, "", fmt.Errorf("%w: colr.004 amounts cannot be negative (called=%d agreed=%d disputed=%d)",
			ErrInvalidISO20022, calledMinor, agreedMinor, disputedMinor)
	}
	sumMinor, ok := safeAddInt64(agreedMinor, disputedMinor)
	if !ok {
		return 0, "", ErrArithmeticOverflow
	}
	if calledMinor > 0 && calledMinor != sumMinor {
		return 0, "", fmt.Errorf("%w: colr.004 conservation failed: AgrdAmt(%d) + DsptdAmt(%d) == %d != ClldAmt(%d)",
			ErrInvalidISO20022, agreedMinor, disputedMinor, sumMinor, calledMinor)
	}
	effectiveCalled = sumMinor
	normReason = strings.ToUpper(strings.TrimSpace(reasonCode))

	switch sts {
	case Colr004StatusAccepted:
		if agreedMinor <= 0 {
			return 0, "", fmt.Errorf("%w: colr.004 ACPT requires AgreedAmountMinor > 0 (got %d)", ErrInvalidISO20022, agreedMinor)
		}
		if disputedMinor != 0 {
			return 0, "", fmt.Errorf("%w: colr.004 ACPT requires DisputedAmountMinor == 0 (got %d)", ErrInvalidISO20022, disputedMinor)
		}
		if normReason != "" {
			return 0, "", fmt.Errorf("%w: colr.004 ACPT cannot include DisputeReasonCode %q", ErrInvalidISO20022, normReason)
		}
	case Colr004StatusPartial:
		if agreedMinor <= 0 || disputedMinor <= 0 {
			return 0, "", fmt.Errorf("%w: colr.004 PART requires both AgreedAmountMinor (%d) > 0 and DisputedAmountMinor (%d) > 0",
				ErrInvalidISO20022, agreedMinor, disputedMinor)
		}
		if err := validateDisputeReasonCode(normReason); err != nil {
			return 0, "", err
		}
	case Colr004StatusRejected:
		if agreedMinor != 0 {
			return 0, "", fmt.Errorf("%w: colr.004 RJCT requires AgreedAmountMinor == 0 (got %d)", ErrInvalidISO20022, agreedMinor)
		}
		if disputedMinor <= 0 {
			return 0, "", fmt.Errorf("%w: colr.004 RJCT requires DisputedAmountMinor > 0 (got %d)", ErrInvalidISO20022, disputedMinor)
		}
		if err := validateDisputeReasonCode(normReason); err != nil {
			return 0, "", err
		}
	default:
		return 0, "", fmt.Errorf("%w: unsupported colr.004 ResponseStatus %q (expected ACPT, PART, or RJCT)",
			ErrInvalidISO20022, sts)
	}
	return effectiveCalled, normReason, nil
}

// EncodeISO20022Colr004 validates BICs, ISO 4217 currency scales, UETR, response status (`ACPT`, `PART`, `RJCT`),
// agreed + disputed amount conservation, and dispute reason codes, emitting canonical ISO 20022 colr.004.001.04 XML.
func EncodeISO20022Colr004(rsp *Colr004MarginCallResponse) ([]byte, error) {
	if rsp == nil {
		return nil, fmt.Errorf("%w: nil Colr004MarginCallResponse", ErrInvalidISO20022)
	}
	rspID := strings.TrimSpace(rsp.MarginCallResponseID)
	if rspID == "" {
		return nil, fmt.Errorf("%w: colr.004 MrgnCallRspnId is required", ErrInvalidISO20022)
	}
	reqID := strings.TrimSpace(rsp.MarginCallRequestID)
	if reqID == "" {
		return nil, fmt.Errorf("%w: colr.004 MrgnCallReqId is required", ErrInvalidISO20022)
	}
	agID := strings.TrimSpace(rsp.AgreementID)
	if agID == "" {
		return nil, fmt.Errorf("%w: colr.004 AgrmtId is required", ErrInvalidISO20022)
	}

	uetr := strings.TrimSpace(rsp.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: colr.004 UETR: %w", ErrInvalidISO20022, err)
		}
	}

	ccy := strings.ToUpper(strings.TrimSpace(rsp.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: colr.004 Currency: %w", ErrInvalidISO20022, err)
	}

	ptyABIC := strings.TrimSpace(rsp.PartyABIC)
	if err := ValidateBICFI(ptyABIC); err != nil {
		return nil, fmt.Errorf("%w: colr.004 PartyABIC: %w", ErrInvalidISO20022, err)
	}
	ptyBBIC := strings.TrimSpace(rsp.PartyBBIC)
	if err := ValidateBICFI(ptyBBIC); err != nil {
		return nil, fmt.Errorf("%w: colr.004 PartyBBIC: %w", ErrInvalidISO20022, err)
	}

	sts := strings.ToUpper(strings.TrimSpace(rsp.ResponseStatus))
	calledMinor, normReason, err := validateColr004AmountsAndDispute(
		sts,
		rsp.CalledAmountMinor,
		rsp.AgreedAmountMinor,
		rsp.DisputedAmountMinor,
		rsp.DisputeReasonCode,
	)
	if err != nil {
		return nil, err
	}

	creTime := rsp.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	clldStr, err := FormatMinorAmount(calledMinor, ccy)
	if err != nil {
		return nil, err
	}
	agrdStr, err := FormatMinorAmount(rsp.AgreedAmountMinor, ccy)
	if err != nil {
		return nil, err
	}
	dsptStr, err := FormatMinorAmount(rsp.DisputedAmountMinor, ccy)
	if err != nil {
		return nil, err
	}

	var dsptElem *xmlColr004DsptDtls
	if sts == Colr004StatusPartial || sts == Colr004StatusRejected {
		dsptElem = &xmlColr004DsptDtls{
			DsptRsnCd:  normReason,
			DsptRsnTxt: strings.TrimSpace(rsp.DisputeReasonText),
		}
	}

	doc := xmlColr004Document{
		Xmlns: ISO20022Colr004Namespace,
		MrgnCallRspn: xmlColr004Root{
			MrgnCallRspnId: rspID,
			MrgnCallReqId:  reqID,
			UETR:           uetr,
			CreDtTm:        formatRFC3339UTC(creTime),
			Oblgtn: xmlColrOblgtn{
				PtyA: xmlColrParty{AnyBIC: ptyABIC, Nm: strings.TrimSpace(rsp.PartyAName)},
				PtyB: xmlColrParty{AnyBIC: ptyBBIC, Nm: strings.TrimSpace(rsp.PartyBName)},
			},
			Agrmt: xmlColrAgrmt{
				AgrmtId: agID,
				BaseCcy: ccy,
			},
			RspnDtls: xmlColr004RspnDtls{
				RspnSts:  sts,
				ClldAmt:  xmlActiveCurrencyAndAmt{Ccy: ccy, Value: clldStr},
				AgrdAmt:  xmlActiveCurrencyAndAmt{Ccy: ccy, Value: agrdStr},
				DsptdAmt: xmlActiveCurrencyAndAmt{Ccy: ccy, Value: dsptStr},
				DsptDtls: dsptElem,
			},
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseISO20022Colr004 parses and strictly validates an ISO 20022 colr.004.001.04 MarginCallResponseV04 XML document.
func ParseISO20022Colr004(xmlData []byte) (*Colr004MarginCallResponse, error) {
	var doc xmlColr004Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: colr.004 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Colr004Namespace {
		return nil, fmt.Errorf("%w: unexpected colr.004 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Colr004Namespace)
	}

	r := doc.MrgnCallRspn
	rspID := strings.TrimSpace(r.MrgnCallRspnId)
	if rspID == "" {
		return nil, fmt.Errorf("%w: missing MrgnCallRspnId", ErrInvalidISO20022)
	}
	reqID := strings.TrimSpace(r.MrgnCallReqId)
	if reqID == "" {
		return nil, fmt.Errorf("%w: missing MrgnCallReqId", ErrInvalidISO20022)
	}
	uetr := strings.TrimSpace(r.UETR)
	if uetr != "" {
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: colr.004 UETR: %w", ErrInvalidISO20022, err)
		}
	}
	creDt, err := parseRFC3339Strict(r.CreDtTm, "MrgnCallRspn.CreDtTm")
	if err != nil {
		return nil, err
	}

	agID := strings.TrimSpace(r.Agrmt.AgrmtId)
	if agID == "" {
		return nil, fmt.Errorf("%w: missing Agrmt.AgrmtId", ErrInvalidISO20022)
	}
	ccy := strings.ToUpper(strings.TrimSpace(r.Agrmt.BaseCcy))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: Agrmt.BaseCcy: %w", ErrInvalidISO20022, err)
	}

	ptyABIC := strings.TrimSpace(r.Oblgtn.PtyA.AnyBIC)
	if err := ValidateBICFI(ptyABIC); err != nil {
		return nil, fmt.Errorf("%w: Oblgtn.PtyA.AnyBIC: %w", ErrInvalidISO20022, err)
	}
	ptyBBIC := strings.TrimSpace(r.Oblgtn.PtyB.AnyBIC)
	if err := ValidateBICFI(ptyBBIC); err != nil {
		return nil, fmt.Errorf("%w: Oblgtn.PtyB.AnyBIC: %w", ErrInvalidISO20022, err)
	}

	sts := strings.ToUpper(strings.TrimSpace(r.RspnDtls.RspnSts))
	clldMinor, err := parseColrAmountMatchingCurrency(r.RspnDtls.ClldAmt, ccy, "RspnDtls.ClldAmt", true)
	if err != nil {
		return nil, err
	}
	agrdMinor, err := parseColrAmountMatchingCurrency(r.RspnDtls.AgrdAmt, ccy, "RspnDtls.AgrdAmt", false)
	if err != nil {
		return nil, err
	}
	dsptMinor, err := parseColrAmountMatchingCurrency(r.RspnDtls.DsptdAmt, ccy, "RspnDtls.DsptdAmt", false)
	if err != nil {
		return nil, err
	}

	var rsnCode, rsnText string
	if r.RspnDtls.DsptDtls != nil {
		rsnCode = r.RspnDtls.DsptDtls.DsptRsnCd
		rsnText = strings.TrimSpace(r.RspnDtls.DsptDtls.DsptRsnTxt)
	}

	effectiveCalled, normReason, err := validateColr004AmountsAndDispute(
		sts,
		clldMinor,
		agrdMinor,
		dsptMinor,
		rsnCode,
	)
	if err != nil {
		return nil, err
	}

	return &Colr004MarginCallResponse{
		MarginCallResponseID: rspID,
		MarginCallRequestID:  reqID,
		UETR:                 uetr,
		CreationDateTime:     creDt,
		AgreementID:          agID,
		Currency:             ccy,
		PartyABIC:            ptyABIC,
		PartyAName:           strings.TrimSpace(r.Oblgtn.PtyA.Nm),
		PartyBBIC:            ptyBBIC,
		PartyBName:           strings.TrimSpace(r.Oblgtn.PtyB.Nm),
		ResponseStatus:       sts,
		CalledAmountMinor:    effectiveCalled,
		AgreedAmountMinor:    agrdMinor,
		DisputedAmountMinor:  dsptMinor,
		DisputeReasonCode:    normReason,
		DisputeReasonText:    rsnText,
	}, nil
}
