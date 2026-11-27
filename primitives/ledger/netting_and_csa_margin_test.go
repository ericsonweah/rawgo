package ledger

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMultilateralNettingClosed4BankCycle100PercentCompression(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)

	// Closed 4-bank cycle in USD ($25M around the ring) and reverse cycle in EUR (€18M around the ring):
	// Every participant has exact 0 multilateral net position in both currencies!
	req := MultilateralNettingRequest{
		NettingRunID: "NET-CYCLE-4B-001",
		ValueDate:    "2026-11-16",
		Obligations: []NettingObligation{
			{ObligationID: "OB-USD-1", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "CHASUS33XXX", Currency: "USD", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-USD-2", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "USD", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-USD-3", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "USD", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-USD-4", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "RAWGUS33XXX", Currency: "USD", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-EUR-1", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "BARCGB22XXX", Currency: "EUR", AmountMinor: 18_000_000_00},
			{ObligationID: "OB-EUR-2", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "EUR", AmountMinor: 18_000_000_00},
			{ObligationID: "OB-EUR-3", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "CHASUS33XXX", Currency: "EUR", AmountMinor: 18_000_000_00},
			{ObligationID: "OB-EUR-4", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "RAWGUS33XXX", Currency: "EUR", AmountMinor: 18_000_000_00},
		},
	}

	rep, err := ComputeMultilateralNetting(req)
	if err != nil {
		t.Fatalf("ComputeMultilateralNetting failed: %v", err)
	}
	if !rep.ZeroSumConserved {
		t.Fatalf("expected ZeroSumConserved=true")
	}
	if rep.GrossInstructionCount != 8 || rep.NetInstructionCount != 0 || len(rep.SettlementInstructions) != 0 {
		t.Fatalf("expected 8 gross -> 0 net instructions, got gross=%d net=%d instructions=%+v",
			rep.GrossInstructionCount, rep.NetInstructionCount, rep.SettlementInstructions)
	}
	if rep.GrossVolumeByCurrency["USD"] != 100_000_000_00 || rep.NetSettlementVolumeByCurrency["USD"] != 0 ||
		rep.EliminatedVolumeByCurrency["USD"] != 100_000_000_00 {
		t.Fatalf("unexpected USD compression volumes: gross=%v net=%v elim=%v",
			rep.GrossVolumeByCurrency, rep.NetSettlementVolumeByCurrency, rep.EliminatedVolumeByCurrency)
	}
	if rep.GrossVolumeByCurrency["EUR"] != 72_000_000_00 || rep.NetSettlementVolumeByCurrency["EUR"] != 0 ||
		rep.EliminatedVolumeByCurrency["EUR"] != 72_000_000_00 {
		t.Fatalf("unexpected EUR compression volumes: gross=%v net=%v elim=%v",
			rep.GrossVolumeByCurrency, rep.NetSettlementVolumeByCurrency, rep.EliminatedVolumeByCurrency)
	}
	if rep.CompressionEfficiencyBps != 10_000 ||
		rep.CompressionEfficiencyByCurrencyBps["USD"] != 10_000 ||
		rep.CompressionEfficiencyByCurrencyBps["EUR"] != 10_000 ||
		rep.InstructionCompressionBps != 10_000 {
		t.Fatalf("expected 10000 bps (100%%) compression efficiency, got overall=%d byCcy=%v instr=%d",
			rep.CompressionEfficiencyBps, rep.CompressionEfficiencyByCurrencyBps, rep.InstructionCompressionBps)
	}
	for _, pos := range rep.ParticipantPositions {
		if pos.NetPositionMinor != 0 {
			t.Fatalf("expected 0 net position for %s (%s), got %+v", pos.Participant, pos.Currency, pos)
		}
	}

	// Settling a 100%-compressed closed cycle on FXTreasuryDesk requires $0 Nostro liquidity and commits 0 transfers
	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-NET-CYCLE",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	settleRes, err := desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
		NettingRunID: "NET-CYCLE-4B-001",
		Report:       rep,
		SettledAt:    t0,
	})
	if err != nil {
		t.Fatalf("SettleMultilateralNettingBatch failed: %v", err)
	}
	if settleRes.ZeroNetCurrencyCount != 2 || len(settleRes.CommittedTxIDs) != 0 || !settleRes.AllTrialBalancesOK {
		t.Fatalf("unexpected closed-cycle settlement result: %+v", settleRes)
	}
	assertFXDeskInvariants(t, desk, "closed-4-bank-cycle", t0)
}

func sample6Bank4CurrencyObligations() []NettingObligation {
	return []NettingObligation{
		// USD (2 decimals) — cyclic + asymmetric flows across 6 banks
		{ObligationID: "USD-01", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "CHASUS33XXX", Currency: "USD", AmountMinor: 12_500_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-02", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "USD", AmountMinor: 15_000_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-03", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "USD", AmountMinor: 9_250_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-04", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "BOTKJPJTXXX", Currency: "USD", AmountMinor: 11_000_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-05", PayerParticipant: "BOTKJPJTXXX", PayeeParticipant: "NBOBBHBMXXX", Currency: "USD", AmountMinor: 6_400_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-06", PayerParticipant: "NBOBBHBMXXX", PayeeParticipant: "RAWGUS33XXX", Currency: "USD", AmountMinor: 18_750_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-07", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "RAWGUS33XXX", Currency: "USD", AmountMinor: 4_100_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "USD-08", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BOTKJPJTXXX", Currency: "USD", AmountMinor: 3_300_000_00, ValueDate: "2026-11-16"},

		// EUR (2 decimals) — RAWGUS33XXX is net debtor here
		{ObligationID: "EUR-01", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "EUR", AmountMinor: 9_800_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "EUR-02", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "EUR", AmountMinor: 7_500_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "EUR-03", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "CHASUS33XXX", Currency: "EUR", AmountMinor: 6_200_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "EUR-04", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "BOTKJPJTXXX", Currency: "EUR", AmountMinor: 5_100_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "EUR-05", PayerParticipant: "BOTKJPJTXXX", PayeeParticipant: "NBOBBHBMXXX", Currency: "EUR", AmountMinor: 4_900_000_00, ValueDate: "2026-11-16"},
		{ObligationID: "EUR-06", PayerParticipant: "NBOBBHBMXXX", PayeeParticipant: "RAWGUS33XXX", Currency: "EUR", AmountMinor: 6_300_000_00, ValueDate: "2026-11-16"},

		// JPY (0 decimals) — RAWGUS33XXX is net creditor here
		{ObligationID: "JPY-01", PayerParticipant: "BOTKJPJTXXX", PayeeParticipant: "RAWGUS33XXX", Currency: "JPY", AmountMinor: 1_850_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "JPY-02", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "BARCGB22XXX", Currency: "JPY", AmountMinor: 920_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "JPY-03", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "JPY", AmountMinor: 1_100_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "JPY-04", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "CHASUS33XXX", Currency: "JPY", AmountMinor: 780_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "JPY-05", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "NBOBBHBMXXX", Currency: "JPY", AmountMinor: 640_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "JPY-06", PayerParticipant: "NBOBBHBMXXX", PayeeParticipant: "BOTKJPJTXXX", Currency: "JPY", AmountMinor: 1_450_000_000, ValueDate: "2026-11-16"},

		// BHD (3 decimals — fils) — RAWGUS33XXX is net debtor (-250,000.000 BHD = -250_000_000 fils)
		{ObligationID: "BHD-01", PayerParticipant: "RAWGUS33XXX", PayeeParticipant: "NBOBBHBMXXX", Currency: "BHD", AmountMinor: 600_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "BHD-02", PayerParticipant: "NBOBBHBMXXX", PayeeParticipant: "CHASUS33XXX", Currency: "BHD", AmountMinor: 420_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "BHD-03", PayerParticipant: "CHASUS33XXX", PayeeParticipant: "DEUTDEFFXXX", Currency: "BHD", AmountMinor: 390_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "BHD-04", PayerParticipant: "DEUTDEFFXXX", PayeeParticipant: "BARCGB22XXX", Currency: "BHD", AmountMinor: 310_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "BHD-05", PayerParticipant: "BARCGB22XXX", PayeeParticipant: "BOTKJPJTXXX", Currency: "BHD", AmountMinor: 280_000_000, ValueDate: "2026-11-16"},
		{ObligationID: "BHD-06", PayerParticipant: "BOTKJPJTXXX", PayeeParticipant: "RAWGUS33XXX", Currency: "BHD", AmountMinor: 350_000_000, ValueDate: "2026-11-16"},
	}
}

func TestMultilateralNetting6Banks4CurrenciesConservationAndValidation(t *testing.T) {
	obs := sample6Bank4CurrencyObligations()
	rep, err := ComputeMultilateralNetting(MultilateralNettingRequest{
		NettingRunID: "NET-6B4C-20261116",
		ValueDate:    "2026-11-16",
		Obligations:  obs,
	})
	if err != nil {
		t.Fatalf("ComputeMultilateralNetting failed: %v", err)
	}
	if !rep.ZeroSumConserved {
		t.Fatalf("expected ZeroSumConserved=true")
	}
	if rep.CompressionEfficiencyBps <= 0 || rep.CompressionEfficiencyBps > 10_000 {
		t.Fatalf("expected compression efficiency in (0, 10000], got %d", rep.CompressionEfficiencyBps)
	}

	// Verify exact conservation and <= N-1 (<= 5) minimal transfers in every currency
	instrCountByCcy := make(map[string]int)
	reconstructedNet := make(map[string]map[string]int64)
	for _, ccy := range []string{"BHD", "EUR", "JPY", "USD"} {
		reconstructedNet[ccy] = make(map[string]int64)
	}

	for _, inst := range rep.SettlementInstructions {
		if err := ValidateUETR(inst.UETR); err != nil {
			t.Fatalf("invalid instruction UETR %q: %v", inst.UETR, err)
		}
		if inst.AmountMinor <= 0 || inst.DebtorParticipant == inst.CreditorParticipant {
			t.Fatalf("invalid net settlement instruction: %+v", inst)
		}
		instrCountByCcy[inst.Currency]++
		reconstructedNet[inst.Currency][inst.DebtorParticipant] -= inst.AmountMinor
		reconstructedNet[inst.Currency][inst.CreditorParticipant] += inst.AmountMinor
	}

	for _, ccy := range []string{"BHD", "EUR", "JPY", "USD"} {
		if instrCountByCcy[ccy] > 5 {
			t.Fatalf("currency %s emitted %d instructions > N-1 (5)", ccy, instrCountByCcy[ccy])
		}
		var sumNet, sumRec, sumPay int64
		for _, pos := range rep.ParticipantPositions {
			if pos.Currency != ccy {
				continue
			}
			sumNet += pos.NetPositionMinor
			sumRec += pos.GrossReceivableMinor
			sumPay += pos.GrossPayableMinor
			if reconstructedNet[ccy][pos.Participant] != pos.NetPositionMinor {
				t.Fatalf("%s participant %s net %d != instruction-reconstructed %d",
					ccy, pos.Participant, pos.NetPositionMinor, reconstructedNet[ccy][pos.Participant])
			}
		}
		if sumNet != 0 {
			t.Fatalf("%s multilateral zero-sum broken: sumNet=%d", ccy, sumNet)
		}
		if sumRec != sumPay || sumRec != rep.GrossVolumeByCurrency[ccy] {
			t.Fatalf("%s gross receivable/payable mismatch: rec=%d pay=%d gross=%d",
				ccy, sumRec, sumPay, rep.GrossVolumeByCurrency[ccy])
		}
		if rep.NetSettlementVolumeByCurrency[ccy]+rep.EliminatedVolumeByCurrency[ccy] != rep.GrossVolumeByCurrency[ccy] {
			t.Fatalf("%s volume conservation broken: net=%d + elim=%d != gross=%d",
				ccy, rep.NetSettlementVolumeByCurrency[ccy], rep.EliminatedVolumeByCurrency[ccy], rep.GrossVolumeByCurrency[ccy])
		}
	}

	// Reversing the input obligation order must yield identical net positions and deterministic instructions
	reversedObs := make([]NettingObligation, len(obs))
	for i := range obs {
		reversedObs[i] = obs[len(obs)-1-i]
	}
	repRev, err := ComputeMultilateralNetting(MultilateralNettingRequest{
		NettingRunID: "NET-6B4C-20261116",
		ValueDate:    "2026-11-16",
		Obligations:  reversedObs,
	})
	if err != nil {
		t.Fatalf("reversed ComputeMultilateralNetting failed: %v", err)
	}
	if len(repRev.SettlementInstructions) != len(rep.SettlementInstructions) {
		t.Fatalf("instruction count changed under permutation")
	}
	for i := range rep.SettlementInstructions {
		a, b := rep.SettlementInstructions[i], repRev.SettlementInstructions[i]
		if a.Currency != b.Currency || a.DebtorParticipant != b.DebtorParticipant ||
			a.CreditorParticipant != b.CreditorParticipant || a.AmountMinor != b.AmountMinor {
			t.Fatalf("non-deterministic instruction[%d]: %+v vs %+v", i, a, b)
		}
	}

	// Reject malformed multilateral netting inputs
	badCases := []MultilateralNettingRequest{
		{NettingRunID: "EMPTY"},
		{Obligations: []NettingObligation{{ObligationID: "SELF", PayerParticipant: "BANK_A", PayeeParticipant: "BANK_A", Currency: "USD", AmountMinor: 100}}},
		{Obligations: []NettingObligation{{ObligationID: "NEG", PayerParticipant: "BANK_A", PayeeParticipant: "BANK_B", Currency: "USD", AmountMinor: 0}}},
		{Obligations: []NettingObligation{{ObligationID: "CCY", PayerParticipant: "BANK_A", PayeeParticipant: "BANK_B", Currency: "ZZZ", AmountMinor: 100}}},
		{Obligations: []NettingObligation{
			{ObligationID: "DUP", PayerParticipant: "BANK_A", PayeeParticipant: "BANK_B", Currency: "USD", AmountMinor: 100},
			{ObligationID: "DUP", PayerParticipant: "BANK_B", PayeeParticipant: "BANK_A", Currency: "USD", AmountMinor: 100},
		}},
	}
	for i, bc := range badCases {
		if _, err := ComputeMultilateralNetting(bc); !errors.Is(err, ErrInvalidNettingRequest) {
			t.Fatalf("bad case %d expected ErrInvalidNettingRequest, got %v", i, err)
		}
	}
}

func TestSettleMultilateralNettingBatchAtomicRollbackAndIdempotency(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-NET-SETTLE",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY", "BHD"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	rep, err := ComputeMultilateralNetting(MultilateralNettingRequest{
		NettingRunID: "NET-SETTLE-6B4C",
		ValueDate:    "2026-11-16",
		Obligations:  sample6Bank4CurrencyObligations(),
	})
	if err != nil {
		t.Fatalf("ComputeMultilateralNetting failed: %v", err)
	}

	// For RAWGUS33XXX in sample6Bank4CurrencyObligations:
	//   USD net: +10,350,000.00 (+1_035_000_000 cents)
	//   EUR net:  -3,500,000.00 (-350_000_000 cents)
	//   JPY net:    +930,000,000
	//   BHD net:    -250,000.000 (-250_000_000 fils)
	// Fund EUR sufficiently (€5,000,000), but underfund BHD (only 100,000.000 BHD < 250,000.000 BHD).
	if err := desk.FundNostro("EUR", 5_000_000_00, "INIT-EUR", t0); err != nil {
		t.Fatalf("FundNostro EUR failed: %v", err)
	}
	if err := desk.FundNostro("BHD", 100_000_000, "INIT-BHD-LOW", t0); err != nil {
		t.Fatalf("FundNostro BHD failed: %v", err)
	}

	// 1. Atomic failure when BHD Nostro lacks sufficient liquidity: NO currency leg may commit!
	_, err = desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
		NettingRunID: "NET-SETTLE-6B4C",
		Report:       rep,
		SettledAt:    t0.Add(time.Minute),
	})
	if !errors.Is(err, ErrInsufficientNostroLiquidity) {
		t.Fatalf("expected ErrInsufficientNostroLiquidity, got %v", err)
	}

	snapAfterFail := assertFXDeskInvariants(t, desk, "after-underfunded-rollback", t0.Add(time.Minute))
	if snapAfterFail.Balances["EUR"].NostroReserveMinor != 5_000_000_00 ||
		snapAfterFail.Balances["USD"].NostroReserveMinor != 0 ||
		snapAfterFail.Balances["JPY"].NostroReserveMinor != 0 ||
		snapAfterFail.Balances["BHD"].NostroReserveMinor != 100_000_000 {
		t.Fatalf("atomic pre-check leaked balance changes: %+v", snapAfterFail.Balances)
	}

	// 2. Top up BHD Nostro (+200,000.000 BHD -> 300,000.000 BHD total) and commit atomically across all 4 currencies
	if err := desk.FundNostro("BHD", 200_000_000, "TOPUP-BHD", t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("FundNostro BHD topup failed: %v", err)
	}

	res1, err := desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
		NettingRunID: "NET-SETTLE-6B4C",
		Report:       rep,
		SettledAt:    t0.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("SettleMultilateralNettingBatch failed after topup: %v", err)
	}
	if res1.IdempotentReplay || res1.SettledPayableCount != 2 || res1.SettledReceivableCount != 2 || !res1.AllTrialBalancesOK {
		t.Fatalf("unexpected settlement result: %+v", res1)
	}

	snapAfterCommit := assertFXDeskInvariants(t, desk, "after-multilateral-commit", t0.Add(3*time.Minute))
	if snapAfterCommit.Balances["USD"].NostroReserveMinor != 10_350_000_00 ||
		snapAfterCommit.Balances["EUR"].NostroReserveMinor != 1_500_000_00 ||
		snapAfterCommit.Balances["JPY"].NostroReserveMinor != 930_000_000 ||
		snapAfterCommit.Balances["BHD"].NostroReserveMinor != 50_000_000 {
		t.Fatalf("unexpected post-netting Nostro balances: %+v", snapAfterCommit.Balances)
	}

	// 3. Concurrent idempotent replays must return IdempotentReplay=true without double-settling
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replay, rErr := desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
				NettingRunID: "NET-SETTLE-6B4C",
				Report:       rep,
				SettledAt:    t0.Add(4 * time.Minute),
			})
			if rErr != nil || !replay.IdempotentReplay {
				t.Errorf("expected clean idempotent replay, got res=%+v err=%v", replay, rErr)
			}
		}()
	}
	wg.Wait()

	snapAfterReplay := assertFXDeskInvariants(t, desk, "after-idempotent-replay", t0.Add(4*time.Minute))
	if snapAfterReplay.Balances["EUR"].NostroReserveMinor != 1_500_000_00 ||
		snapAfterReplay.Balances["BHD"].NostroReserveMinor != 50_000_000 {
		t.Fatalf("idempotent replay mutated Nostro balances: %+v", snapAfterReplay.Balances)
	}

	// 4. Reusing NettingRunID with a different participant must return ErrNettingIdempotencyConflict
	_, err = desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
		NettingRunID:    "NET-SETTLE-6B4C",
		DeskParticipant: "CHASUS33XXX",
		Report:          rep,
		SettledAt:       t0.Add(5 * time.Minute),
	})
	if !errors.Is(err, ErrNettingIdempotencyConflict) {
		t.Fatalf("expected ErrNettingIdempotencyConflict, got %v", err)
	}

	// 5. Tampered report violating zero-sum conservation must be rejected before touching any subledger
	tamperedRep := *rep
	tamperedRep.NetPositionsByCurrency = map[string]map[string]int64{
		"USD": {"RAWGUS33XXX": 100_000_00, "CHASUS33XXX": -50_000_00}, // sum = +50_000_00 != 0
	}
	tamperedRep.ParticipantPositions = nil
	if _, err := desk.SettleMultilateralNettingBatch(MultilateralNettingSettlementRequest{
		NettingRunID: "NET-TAMPERED-SUM",
		Report:       &tamperedRep,
		SettledAt:    t0.Add(6 * time.Minute),
	}); !errors.Is(err, ErrNettingConservationBroken) {
		t.Fatalf("expected ErrNettingConservationBroken on non-zero-sum report, got %v", err)
	}
}

func sampleCSAAgreement() CSAAgreement {
	return CSAAgreement{
		AgreementID:                "CSA-DEUT-USD-2026",
		CounterpartyID:             "DEUTSCHE_BANK_AG",
		CounterpartyBIC:            "DEUTDEFFXXX",
		BaseCurrency:               "USD",
		ThresholdMinor:             1_000_000_00, // $1,000,000.00 TH
		MinimumTransferAmountMinor: 250_000_00,   // $250,000.00 MTA
		IndependentAmountMinor:     200_000_00,   // +$200,000.00 IA owed by Counterparty to Desk
		RoundingMinor:              10_000_00,    // $10,000.00 integral multiple
		EligibleCollateral: []CollateralHaircutSpec{
			{AssetCode: "USD_CASH", Currency: "USD", ValuationHaircutBps: 0, FXHaircutBps: 0},
			{AssetCode: "UST_10Y", Currency: "USD", ValuationHaircutBps: 200, FXHaircutBps: 0},      // 2% valuation haircut
			{AssetCode: "EUR_CASH", Currency: "EUR", ValuationHaircutBps: 0, FXHaircutBps: 800},     // 8% cross-currency FX haircut
			{AssetCode: "EUR_BUND_10Y", Currency: "EUR", ValuationHaircutBps: 200, FXHaircutBps: 800}, // 2% val + 8% FX haircut
			{AssetCode: "IG_CORP", Currency: "USD", ValuationHaircutBps: 800, FXHaircutBps: 0},      // 8% corporate bond haircut
			{AssetCode: "JGB_10Y", Currency: "JPY", ValuationHaircutBps: 200, FXHaircutBps: 800},    // 0-decimal JPY bond
		},
	}
}

func TestEvaluateCSAVariationMarginHaircutsRoundingAndActions(t *testing.T) {
	ag := sampleCSAAgreement()

	heldLots := []PostedCollateralLot{
		// $1,000,000.00 UST_10Y @ 2% haircut => $980,000.00 (98,000,000 cents)
		{LotID: "LOT-UST-1", AssetCode: "UST_10Y", Currency: "USD", Direction: CollateralHeld, MarketValueMinor: 1_000_000_00},
		// €500,000.00 EUR_BUND_10Y @ EUR/USD 1.10000000 ($550,000.00 gross) * 0.98 * 0.92 => $495,880.00 (49,588,000 cents)
		{LotID: "LOT-BUND-1", AssetCode: "EUR_BUND_10Y", Currency: "EUR", Direction: CollateralHeld, MarketValueMinor: 500_000_00, FXRateScaled: 110_000_000},
	}
	// Total PostHaircutHeldMinor = $980,000.00 + $495,880.00 = $1,475,880.00 (147,588,000 cents)

	// 1. CALL_DELIVERY: MTM = +$2,600,000 => TotalExp = $2,800,000 (+$200k IA) => CSA = $1,800,000 (-$1M TH)
	//    Deficit = $1,800,000 - $1,475,880 = $324,120.00 (>= $250k MTA) => rounds UP to $330,000.00!
	vmCall, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: 2_600_000_00,
		CollateralLots:      heldLots,
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin CALL_DELIVERY failed: %v", err)
	}
	if vmCall.PostHaircutHeldMinor != 1_475_880_00 ||
		vmCall.CreditSupportAmountMinor != 1_800_000_00 ||
		vmCall.Action != CSAActionCallDelivery ||
		vmCall.RequiredTransferMinor != 330_000_00 {
		t.Fatalf("unexpected CALL_DELIVERY result: %+v", vmCall)
	}

	// 2. WITHIN_MTA_NO_ACTION: MTM = +$2,400,000 => CSA = $1,600,000 => Deficit = $124,120.00 (< $250k MTA)
	vmMTA, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: 2_400_000_00,
		CollateralLots:      heldLots,
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin WITHIN_MTA failed: %v", err)
	}
	if vmMTA.Action != CSAActionWithinMTANoAction || vmMTA.RequiredTransferMinor != 0 {
		t.Fatalf("expected WITHIN_MTA_NO_ACTION with 0 transfer, got %+v", vmMTA)
	}

	// 3. RETURN_EXCESS: MTM = +$1,700,000 => TotalExp = $1,900,000 => CSA = $900,000
	//    Excess held = $1,475,880 - $900,000 = $575,880.00 (>= $250k MTA) => rounds DOWN to $570,000.00!
	vmRet, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: 1_700_000_00,
		CollateralLots:      heldLots,
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin RETURN_EXCESS failed: %v", err)
	}
	if vmRet.Action != CSAActionReturnExcess || vmRet.RequiredTransferMinor != 570_000_00 {
		t.Fatalf("expected RETURN_EXCESS $570,000.00 (rounded DOWN), got %+v", vmRet)
	}

	// 4. POST_DELIVERY (Desk out-of-the-money): MTM = -$3,000,000 (+ $200k IA = -$2,800,000) => Counterparty CSA = $1,800,000
	//    Desk has posted $1,200,000 USD_CASH + $200,000 IG_CORP (8% haircut -> $184,000) => PostHaircutPosted = $1,384,000
	//    Deficit = $1,800,000 - $1,384,000 = $416,000 => rounds UP to $420,000.00!
	postedLots := []PostedCollateralLot{
		{LotID: "POST-CASH-1", AssetCode: "USD_CASH", Currency: "USD", Direction: CollateralPosted, MarketValueMinor: 1_200_000_00},
		{LotID: "POST-CORP-1", AssetCode: "IG_CORP", Currency: "USD", Direction: CollateralPosted, MarketValueMinor: 200_000_00},
	}
	vmPost, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: -3_000_000_00,
		CollateralLots:      postedLots,
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin POST_DELIVERY failed: %v", err)
	}
	if vmPost.PostHaircutPostedMinor != 1_384_000_00 ||
		vmPost.Action != CSAActionPostDelivery ||
		vmPost.RequiredTransferMinor != 420_000_00 {
		t.Fatalf("expected POST_DELIVERY $420,000.00 (rounded UP), got %+v", vmPost)
	}

	// 5. RECALL_EXCESS: MTM recovers to -$1,800,000 (+ $200k IA = -$1,600,000) => Counterparty CSA = $600,000
	//    Excess posted = $1,384,000 - $600,000 = $784,000 => rounds DOWN to $780,000.00!
	vmRecall, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: -1_800_000_00,
		CollateralLots:      postedLots,
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin RECALL_EXCESS failed: %v", err)
	}
	if vmRecall.Action != CSAActionRecallExcess || vmRecall.RequiredTransferMinor != 780_000_00 {
		t.Fatalf("expected RECALL_EXCESS $780,000.00 (rounded DOWN), got %+v", vmRecall)
	}

	// 6. Verify 0-decimal JPY JGB_10Y cross-currency valuation (¥100,000,000 @ 0.00650000 USD/JPY = 650,000 scaled => $650,000 gross * 0.98 * 0.92 = $586,040.00)
	jpyLotVal, err := ValueCollateralLotPostHaircut(
		PostedCollateralLot{
			LotID:            "LOT-JGB-1",
			AssetCode:        "JGB_10Y",
			Currency:         "JPY",
			Direction:        CollateralHeld,
			MarketValueMinor: 100_000_000,
			FXRateScaled:     650_000, // 0.00650000 USD per JPY
		},
		CollateralHaircutSpec{AssetCode: "JGB_10Y", Currency: "JPY", ValuationHaircutBps: 200, FXHaircutBps: 800},
		"USD",
	)
	if err != nil {
		t.Fatalf("ValueCollateralLotPostHaircut JGB_10Y failed: %v", err)
	}
	if jpyLotVal.GrossBaseValueMinor != 650_000_00 || jpyLotVal.PostHaircutBaseMinor != 586_040_00 {
		t.Fatalf("unexpected JGB_10Y valuation: %+v", jpyLotVal)
	}

	// 7. Reject ineligible collateral asset
	_, err = EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		NetMTMExposureMinor: 2_000_000_00,
		CollateralLots: []PostedCollateralLot{
			{AssetCode: "HY_JUNK_BOND", Currency: "USD", Direction: CollateralHeld, MarketValueMinor: 500_000_00},
		},
	})
	if !errors.Is(err, ErrIneligibleCollateral) {
		t.Fatalf("expected ErrIneligibleCollateral, got %v", err)
	}
}

func TestFXTreasuryDeskSegregatedCSACollateralAccounting(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)

	desk, err := NewFXTreasuryDesk(FXTreasuryConfig{
		DeskID:              "DESK-CSA-COLL",
		ReportingCurrency:   "USD",
		SupportedCurrencies: []string{"USD", "EUR", "JPY"},
		InstitutionBIC:      "RAWGUS33XXX",
		InstitutionName:     "RawGo Treasury NA",
	})
	if err != nil {
		t.Fatalf("NewFXTreasuryDesk failed: %v", err)
	}

	ag := sampleCSAAgreement()
	if err := desk.RegisterCSAAgreement(ag); err != nil {
		t.Fatalf("RegisterCSAAgreement failed: %v", err)
	}
	// Idempotent re-registration succeeds; mutated re-registration fails
	if err := desk.RegisterCSAAgreement(ag); err != nil {
		t.Fatalf("idempotent RegisterCSAAgreement failed: %v", err)
	}
	mutatedAg := ag
	mutatedAg.ThresholdMinor = 500_000_00
	if err := desk.RegisterCSAAgreement(mutatedAg); !errors.Is(err, ErrDuplicateCSAAgreement) {
		t.Fatalf("expected ErrDuplicateCSAAgreement, got %v", err)
	}

	// Fund USD Nostro ($5M) and USD Securities Custody ($3M UST_10Y)
	if err := desk.FundNostro("USD", 5_000_000_00, "CSA-FUND-USD", t0); err != nil {
		t.Fatalf("FundNostro USD failed: %v", err)
	}
	if err := desk.FundCustody("USD", 3_000_000_00, "CSA-CUSTODY-UST", t0); err != nil {
		t.Fatalf("FundCustody USD failed: %v", err)
	}

	// 1. Desk POSTS $1,200,000 USD_CASH from Nostro -> fx:usd:asset:csa_margin_posted
	postCash, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-POST-CASH-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralPosted,
		AssetCode:     "USD_CASH",
		AmountMinor:   1_200_000_00,
		TransferredAt: t0.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("PostCSACollateral USD_CASH failed: %v", err)
	}
	if postCash.SegregatedAccountID != "fx:usd:asset:csa_margin_posted" ||
		postCash.SettlementAccountID != "fx:usd:nostro_reserve" ||
		!postCash.TrialBalanceOK {
		t.Fatalf("unexpected postCash result: %+v", postCash)
	}

	// 2. Desk POSTS $800,000 UST_10Y from Custody -> fx:usd:asset:csa_margin_posted
	postUST, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-POST-UST-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralPosted,
		AssetCode:     "UST_10Y",
		AmountMinor:   800_000_00,
		TransferredAt: t0.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("PostCSACollateral UST_10Y failed: %v", err)
	}
	if postUST.SegregatedAccountID != "fx:usd:asset:csa_margin_posted" ||
		postUST.SettlementAccountID != "fx:usd:asset:csa_custody" {
		t.Fatalf("unexpected postUST result: %+v", postUST)
	}

	// 3. Counterparty DELIVERS €600,000 EUR_CASH HELD by desk -> Dr fx:eur:nostro_reserve / Cr fx:eur:liability:csa_margin_held
	heldEUR, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-HELD-EUR-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralHeld,
		AssetCode:     "EUR_CASH",
		AmountMinor:   600_000_00,
		TransferredAt: t0.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("PostCSACollateral HELD EUR_CASH failed: %v", err)
	}
	if heldEUR.SegregatedAccountID != "fx:eur:liability:csa_margin_held" ||
		heldEUR.SettlementAccountID != "fx:eur:nostro_reserve" {
		t.Fatalf("unexpected heldEUR result: %+v", heldEUR)
	}

	snapMid := assertFXDeskInvariants(t, desk, "after-csa-pledges", t0.Add(3*time.Minute))
	if snapMid.Balances["USD"].NostroReserveMinor != 3_800_000_00 ||
		snapMid.Balances["USD"].CSACustodyMinor != 2_200_000_00 ||
		snapMid.Balances["USD"].CSAMarginPostedMinor != 2_000_000_00 ||
		snapMid.Balances["EUR"].NostroReserveMinor != 600_000_00 ||
		snapMid.Balances["EUR"].CSAMarginHeldMinor != 600_000_00 {
		t.Fatalf("unexpected segregated balances mid-lifecycle: %+v", snapMid.Balances)
	}

	// 4. Idempotent replay of CSA-TRF-POST-CASH-1
	replay, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-POST-CASH-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralPosted,
		AssetCode:     "USD_CASH",
		AmountMinor:   1_200_000_00,
		TransferredAt: t0.Add(time.Minute),
	})
	if err != nil || !replay.IdempotentReplay {
		t.Fatalf("expected idempotent replay, got res=%+v err=%v", replay, err)
	}

	// Conflicting TransferID reuse rejected
	if _, err := desk.PostCSACollateral(CSACollateralTransferRequest{
		TransferID:  "CSA-TRF-POST-CASH-1",
		AgreementID: ag.AgreementID,
		Direction:   CollateralPosted,
		AssetCode:   "USD_CASH",
		AmountMinor: 999_999_00,
	}); !errors.Is(err, ErrCSACollateralConflict) {
		t.Fatalf("expected ErrCSACollateralConflict, got %v", err)
	}

	// Over-release rejected cleanly without mutating TrialBalance
	if _, err := desk.ReleaseCSACollateral(CSACollateralTransferRequest{
		TransferID:  "CSA-TRF-OVER-REL",
		AgreementID: ag.AgreementID,
		Direction:   CollateralHeld,
		AssetCode:   "EUR_CASH",
		AmountMinor: 900_000_00, // > 600,000_00 held
	}); !errors.Is(err, ErrInsufficientCSACollateral) {
		t.Fatalf("expected ErrInsufficientCSACollateral, got %v", err)
	}

	// 5. Partial recall of $500,000 USD_CASH posted margin + return of €250,000 held EUR_CASH margin
	relPosted, err := desk.ReleaseCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-REL-CASH-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralPosted,
		AssetCode:     "USD_CASH",
		AmountMinor:   500_000_00,
		TransferredAt: t0.Add(4 * time.Minute),
	})
	if err != nil || !relPosted.TrialBalanceOK || relPosted.AgreementAssetBalanceMinor != 700_000_00 {
		t.Fatalf("ReleaseCSACollateral POSTED failed: res=%+v err=%v", relPosted, err)
	}

	relHeld, err := desk.ReleaseCSACollateral(CSACollateralTransferRequest{
		TransferID:    "CSA-TRF-REL-EUR-1",
		AgreementID:   ag.AgreementID,
		Direction:     CollateralHeld,
		AssetCode:     "EUR_CASH",
		AmountMinor:   250_000_00,
		TransferredAt: t0.Add(5 * time.Minute),
	})
	if err != nil || !relHeld.TrialBalanceOK || relHeld.AgreementAssetBalanceMinor != 350_000_00 {
		t.Fatalf("ReleaseCSACollateral HELD failed: res=%+v err=%v", relHeld, err)
	}

	snapFinal := assertFXDeskInvariants(t, desk, "after-csa-releases", t0.Add(5*time.Minute))
	if snapFinal.Balances["USD"].NostroReserveMinor != 4_300_000_00 ||
		snapFinal.Balances["USD"].CSAMarginPostedMinor != 1_500_000_00 ||
		snapFinal.Balances["EUR"].NostroReserveMinor != 350_000_00 ||
		snapFinal.Balances["EUR"].CSAMarginHeldMinor != 350_000_00 {
		t.Fatalf("unexpected final segregated balances: %+v", snapFinal.Balances)
	}
}

func TestISO20022Colr003AndColr004CodecsRoundTripAndValidation(t *testing.T) {
	valTime := time.Date(2026, 11, 14, 16, 30, 0, 0, time.UTC)
	ag := sampleCSAAgreement()

	vm, err := EvaluateCSAVariationMargin(CSAVariationMarginRequest{
		Agreement:           ag,
		ValuationTime:       valTime,
		NetMTMExposureMinor: 2_600_000_00,
		CollateralLots: []PostedCollateralLot{
			{AssetCode: "UST_10Y", Currency: "USD", Direction: CollateralHeld, MarketValueMinor: 1_000_000_00},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateCSAVariationMargin failed: %v", err)
	}
	// CSA = ($2.6M + $0.2M) - $1.0M = $1.8M; Held = $980k; Deficit = $820k => CALL_DELIVERY $820,000.00

	colr003Req, err := BuildColr003FromVariationMargin("MCR-20261114-001", ag, "RAWGUS33XXX", vm, valTime)
	if err != nil {
		t.Fatalf("BuildColr003FromVariationMargin failed: %v", err)
	}
	colr003Req.PartyAName = "RawGo Treasury NA"
	colr003Req.AgreementDate = "2024-06-01"
	colr003Req.ExpectedCollateralType = "CASH"
	colr003Req.Description = "ISDA CSA Daily Variation Margin Call"

	xml003, err := EncodeISO20022Colr003(colr003Req)
	if err != nil {
		t.Fatalf("EncodeISO20022Colr003 failed: %v", err)
	}
	for _, requiredTag := range []string{
		ISO20022Colr003Namespace,
		"<MrgnCallReqId>MCR-20261114-001</MrgnCallReqId>",
		"<AgrmtId>CSA-DEUT-USD-2026</AgrmtId>",
		`<XpsrAmt Ccy="USD">2600000.00</XpsrAmt>`,
		`<MrgnAmtDlvry Ccy="USD">820000.00</MrgnAmtDlvry>`,
	} {
		if !bytes.Contains(xml003, []byte(requiredTag)) {
			t.Fatalf("colr.003 XML missing %q:\n%s", requiredTag, string(xml003))
		}
	}

	parsed003, err := ParseISO20022Colr003(xml003)
	if err != nil {
		t.Fatalf("ParseISO20022Colr003 failed: %v", err)
	}
	if parsed003.MarginCallRequestID != "MCR-20261114-001" ||
		parsed003.AgreementID != ag.AgreementID ||
		parsed003.PartyABIC != "RAWGUS33XXX" ||
		parsed003.PartyBBIC != "DEUTDEFFXXX" ||
		parsed003.NetExposureMinor != 2_600_000_00 ||
		parsed003.IndependentAmountMinor != 200_000_00 ||
		parsed003.HeldCollateralMinor != 980_000_00 ||
		parsed003.MarginDeliveryMinor != 820_000_00 ||
		parsed003.MarginReturnMinor != 0 {
		t.Fatalf("colr.003 round-trip mismatch: %+v", parsed003)
	}

	// Test colr.003 MrgnAmtRtrn with negative exposure in 0-decimal JPY
	jpyReturnReq := &Colr003MarginCallRequest{
		MarginCallRequestID:        "MCR-JPY-RTRN-01",
		UETR:                       DeterministicUETR("colr003-jpy-rtrn"),
		CreationDateTime:           valTime,
		ValuationDate:              "2026-11-14",
		AgreementID:                "CSA-BOTK-JPY-01",
		BaseCurrency:               "JPY",
		PartyABIC:                  "RAWGUS33XXX",
		PartyBBIC:                  "BOTKJPJTXXX",
		NetExposureMinor:           -125_000_000,
		ThresholdMinor:             50_000_000,
		MinimumTransferAmountMinor: 10_000_000,
		RoundingMinor:              1_000_000,
		PostedCollateralMinor:      120_000_000,
		MarginReturnMinor:          45_000_000,
	}
	xmlJPY003, err := EncodeISO20022Colr003(jpyReturnReq)
	if err != nil {
		t.Fatalf("EncodeISO20022Colr003 JPY return failed: %v", err)
	}
	if !bytes.Contains(xmlJPY003, []byte(`<MrgnAmtRtrn Ccy="JPY">45000000</MrgnAmtRtrn>`)) {
		t.Fatalf("expected 0-decimal JPY MrgnAmtRtrn, got:\n%s", string(xmlJPY003))
	}
	parsedJPY003, err := ParseISO20022Colr003(xmlJPY003)
	if err != nil || parsedJPY003.NetExposureMinor != -125_000_000 || parsedJPY003.MarginReturnMinor != 45_000_000 {
		t.Fatalf("JPY colr.003 return round-trip failed: parsed=%+v err=%v", parsedJPY003, err)
	}

	// Test 3-decimal BHD colr.003 delivery round-trip (exact .000 fils formatting)
	bhdReq := &Colr003MarginCallRequest{
		MarginCallRequestID:        "MCR-BHD-DLV-01",
		CreationDateTime:           valTime,
		ValuationDate:              "2026-11-14",
		AgreementID:                "CSA-NBOB-BHD-01",
		BaseCurrency:               "BHD",
		PartyABIC:                  "RAWGUS33XXX",
		PartyBBIC:                  "NBOBBHBMXXX",
		NetExposureMinor:           750_125, // 750.125 BHD
		ThresholdMinor:             100_000,
		MinimumTransferAmountMinor: 50_000,
		MarginDeliveryMinor:        650_000, // 650.000 BHD
	}
	xmlBHD003, err := EncodeISO20022Colr003(bhdReq)
	if err != nil {
		t.Fatalf("EncodeISO20022Colr003 BHD failed: %v", err)
	}
	if !bytes.Contains(xmlBHD003, []byte(`<XpsrAmt Ccy="BHD">750.125</XpsrAmt>`)) ||
		!bytes.Contains(xmlBHD003, []byte(`<MrgnAmtDlvry Ccy="BHD">650.000</MrgnAmtDlvry>`)) {
		t.Fatalf("expected 3-decimal BHD XML formatting, got:\n%s", string(xmlBHD003))
	}
	parsedBHD003, err := ParseISO20022Colr003(xmlBHD003)
	if err != nil || parsedBHD003.NetExposureMinor != 750_125 || parsedBHD003.MarginDeliveryMinor != 650_000 {
		t.Fatalf("BHD colr.003 round-trip failed: parsed=%+v err=%v", parsedBHD003, err)
	}

	// Test colr.004 across ACPT, PART, and RJCT
	colr004Cases := []*Colr004MarginCallResponse{
		{
			MarginCallResponseID: "MCRSP-ACPT-01",
			MarginCallRequestID:  "MCR-20261114-001",
			UETR:                 colr003Req.UETR,
			CreationDateTime:     valTime.Add(15 * time.Minute),
			AgreementID:          ag.AgreementID,
			Currency:             "USD",
			PartyABIC:            "RAWGUS33XXX",
			PartyBBIC:            "DEUTDEFFXXX",
			ResponseStatus:       Colr004StatusAccepted,
			CalledAmountMinor:    820_000_00,
			AgreedAmountMinor:    820_000_00,
			DisputedAmountMinor:  0,
		},
		{
			MarginCallResponseID: "MCRSP-PART-01",
			MarginCallRequestID:  "MCR-20261114-001",
			UETR:                 colr003Req.UETR,
			CreationDateTime:     valTime.Add(15 * time.Minute),
			AgreementID:          ag.AgreementID,
			Currency:             "USD",
			PartyABIC:            "RAWGUS33XXX",
			PartyBBIC:            "DEUTDEFFXXX",
			ResponseStatus:       Colr004StatusPartial,
			CalledAmountMinor:    820_000_00,
			AgreedAmountMinor:    600_000_00,
			DisputedAmountMinor:  220_000_00,
			DisputeReasonCode:    "VALU",
			DisputeReasonText:    "OIS discounting curve spread disagreement on 10Y swap",
		},
		{
			MarginCallResponseID: "MCRSP-RJCT-01",
			MarginCallRequestID:  "MCR-20261114-001",
			UETR:                 colr003Req.UETR,
			CreationDateTime:     valTime.Add(15 * time.Minute),
			AgreementID:          ag.AgreementID,
			Currency:             "USD",
			PartyABIC:            "RAWGUS33XXX",
			PartyBBIC:            "DEUTDEFFXXX",
			ResponseStatus:       Colr004StatusRejected,
			CalledAmountMinor:    820_000_00,
			AgreedAmountMinor:    0,
			DisputedAmountMinor:  820_000_00,
			DisputeReasonCode:    "COLL",
			DisputeReasonText:    "In-transit UST_10Y pledge settled prior to valuation cutoff",
		},
	}

	for _, tc := range colr004Cases {
		xml004, err := EncodeISO20022Colr004(tc)
		if err != nil {
			t.Fatalf("EncodeISO20022Colr004 (%s) failed: %v", tc.ResponseStatus, err)
		}
		parsed004, err := ParseISO20022Colr004(xml004)
		if err != nil {
			t.Fatalf("ParseISO20022Colr004 (%s) failed: %v", tc.ResponseStatus, err)
		}
		if parsed004.ResponseStatus != tc.ResponseStatus ||
			parsed004.AgreedAmountMinor != tc.AgreedAmountMinor ||
			parsed004.DisputedAmountMinor != tc.DisputedAmountMinor ||
			parsed004.CalledAmountMinor != tc.CalledAmountMinor ||
			parsed004.DisputeReasonCode != tc.DisputeReasonCode {
			t.Fatalf("colr.004 (%s) round-trip mismatch: got %+v want %+v", tc.ResponseStatus, parsed004, tc)
		}
	}

	// Strict rejection of malformed XML, bad BIC, bad decimal scale, and unconserved PART amounts
	tamperedBIC := bytes.ReplaceAll(xml003, []byte("DEUTDEFFXXX"), []byte("BAD_BIC!"))
	if _, err := ParseISO20022Colr003(tamperedBIC); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on bad BIC, got %v", err)
	}

	tamperedScale := bytes.ReplaceAll(xml003, []byte("820000.00"), []byte("820000.0"))
	if _, err := ParseISO20022Colr003(tamperedScale); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on wrong USD decimal scale, got %v", err)
	}

	if _, err := ParseISO20022Colr003([]byte("<Document><Broken")); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 on malformed XML, got %v", err)
	}

	// PART without DisputeReasonCode or with AgrdAmt + DsptdAmt != ClldAmt must fail
	if _, err := EncodeISO20022Colr004(&Colr004MarginCallResponse{
		MarginCallResponseID: "BAD-PART-NO-RSN",
		MarginCallRequestID:  "MCR-1",
		AgreementID:          ag.AgreementID,
		Currency:             "USD",
		PartyABIC:            "RAWGUS33XXX",
		PartyBBIC:            "DEUTDEFFXXX",
		ResponseStatus:       Colr004StatusPartial,
		CalledAmountMinor:    820_000_00,
		AgreedAmountMinor:    500_000_00,
		DisputedAmountMinor:  320_000_00,
	}); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 for PART missing DisputeReasonCode, got %v", err)
	}

	if _, err := EncodeISO20022Colr004(&Colr004MarginCallResponse{
		MarginCallResponseID: "BAD-PART-SUM",
		MarginCallRequestID:  "MCR-1",
		AgreementID:          ag.AgreementID,
		Currency:             "USD",
		PartyABIC:            "RAWGUS33XXX",
		PartyBBIC:            "DEUTDEFFXXX",
		ResponseStatus:       Colr004StatusPartial,
		CalledAmountMinor:    820_000_00,
		AgreedAmountMinor:    500_000_00,
		DisputedAmountMinor:  100_000_00, // 500k + 100k != 820k
		DisputeReasonCode:    strings.ToLower("VALU"),
	}); !errors.Is(err, ErrInvalidISO20022) {
		t.Fatalf("expected ErrInvalidISO20022 for unconserved PART amounts, got %v", err)
	}
}

func BenchmarkMultilateralNetting6Banks4Currencies(b *testing.B) {
	req := MultilateralNettingRequest{
		NettingRunID: "BENCH-NET-6B4C",
		ValueDate:    "2026-11-16",
		Obligations:  sample6Bank4CurrencyObligations(),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := ComputeMultilateralNetting(req)
		if err != nil || !rep.ZeroSumConserved {
			b.Fatalf("benchmark failed: %v", err)
		}
	}
}

func BenchmarkEvaluateCSAVariationMarginAndColr003(b *testing.B) {
	valTime := time.Date(2026, 11, 14, 16, 30, 0, 0, time.UTC)
	ag := sampleCSAAgreement()
	vmReq := CSAVariationMarginRequest{
		Agreement:           ag,
		ValuationTime:       valTime,
		NetMTMExposureMinor: 2_600_000_00,
		CollateralLots: []PostedCollateralLot{
			{LotID: "UST-1", AssetCode: "UST_10Y", Currency: "USD", Direction: CollateralHeld, MarketValueMinor: 1_000_000_00},
			{LotID: "BUND-1", AssetCode: "EUR_BUND_10Y", Currency: "EUR", Direction: CollateralHeld, MarketValueMinor: 500_000_00, FXRateScaled: 110_000_000},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm, err := EvaluateCSAVariationMargin(vmReq)
		if err != nil {
			b.Fatalf("EvaluateCSAVariationMargin failed: %v", err)
		}
		colrReq, err := BuildColr003FromVariationMargin("MCR-BENCH-001", ag, "RAWGUS33XXX", vm, valTime)
		if err != nil {
			b.Fatalf("BuildColr003FromVariationMargin failed: %v", err)
		}
		xmlBytes, err := EncodeISO20022Colr003(colrReq)
		if err != nil {
			b.Fatalf("EncodeISO20022Colr003 failed: %v", err)
		}
		if _, err := ParseISO20022Colr003(xmlBytes); err != nil {
			b.Fatalf("ParseISO20022Colr003 failed: %v", err)
		}
	}
}
