package payment_test

import (
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/payment"
)

func TestEvaluateFinOpsBurnAndShowbackLedger(t *testing.T) {
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	rep := payment.EvaluateFinOpsBurn(
		payment.FinOpsBudgetSpec{
			MonthlyBudgetMinor: 5000, // $50.00
			AlertThresholdPct:  80,
		},
		payment.DefaultFinOpsRateCard(payment.USD),
		[]payment.FinOpsUsageRecord{
			{
				ProjectID:        "prj_1",
				ProjectName:      "Core Commerce",
				EnvID:            "env_prod",
				EnvName:          "Production",
				ComputeHours:     600,
				MemoryGiBHours:   800,
				EgressGiB:        50,
				BackupStorageGiB: 20,
			},
			{
				ProjectID:      "prj_1",
				ProjectName:    "Core Commerce",
				EnvID:          "env_stage",
				EnvName:        "Staging",
				ComputeHours:   50,
				MemoryGiBHours: 50,
			},
		},
		now,
	)

	if !rep.AlertTriggered || rep.BurnStatus != "warn_threshold" {
		t.Fatalf("expected warn_threshold alert triggered, got %+v", rep)
	}
	if len(rep.Lines) != 2 || rep.Lines[0].EnvID != "env_prod" || rep.ProjectedMonthEndMinor <= rep.ActualSpendMinor {
		t.Fatalf("unexpected FinOpsBurnReport lines/projection: %+v", rep)
	}
}
