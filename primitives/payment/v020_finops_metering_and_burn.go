package payment

import (
	"math"
	"sort"
	"strings"
	"time"
)

// FinOpsUsageRecord attributes resource consumption to a specific project and environment.
type FinOpsUsageRecord struct {
	ProjectID        string  `json:"project_id"`
	ProjectName      string  `json:"project_name"`
	EnvID            string  `json:"env_id"`
	EnvName          string  `json:"env_name"`
	ComputeHours     float64 `json:"compute_hours"`
	MemoryGiBHours   float64 `json:"memory_gib_hours"`
	EgressGiB        float64 `json:"egress_gib"`
	BackupStorageGiB float64 `json:"backup_storage_gib"`
}

// FinOpsRateCard defines deterministic minor-unit (e.g. cents) internal showback rates per resource unit.
type FinOpsRateCard struct {
	Currency               Currency `json:"currency"`
	ComputeHourMinor       int64    `json:"compute_hour_minor"`
	MemoryGiBHourMinor     int64    `json:"memory_gib_hour_minor"`
	EgressGiBMinor         int64    `json:"egress_gib_minor"`
	BackupStorageGiBMinor  int64    `json:"backup_storage_gib_minor"`
}

// DefaultFinOpsRateCard returns transparent default showback unit rates in minor currency units.
func DefaultFinOpsRateCard(cur Currency) FinOpsRateCard {
	if strings.TrimSpace(string(cur)) == "" {
		cur = USD
	}
	return FinOpsRateCard{
		Currency:              cur,
		ComputeHourMinor:      4,  // $0.04 / vCPU-hour
		MemoryGiBHourMinor:    2,  // $0.02 / GiB-hour
		EgressGiBMinor:        8,  // $0.08 / GiB egress
		BackupStorageGiBMinor: 10, // $0.10 / GiB-month snapshot storage
	}
}

// FinOpsBudgetSpec configures monthly showback budget caps and burn-rate alert thresholds.
type FinOpsBudgetSpec struct {
	MonthlyBudgetMinor int64 `json:"monthly_budget_minor"`
	AlertThresholdPct  int   `json:"alert_threshold_pct"` // e.g. 80%
}

// FinOpsShowbackLine summarizes attributed usage and cost in minor currency units for one environment.
type FinOpsShowbackLine struct {
	ProjectID        string  `json:"project_id"`
	ProjectName      string  `json:"project_name"`
	EnvID            string  `json:"env_id"`
	EnvName          string  `json:"env_name"`
	ComputeHours     float64 `json:"compute_hours"`
	MemoryGiBHours   float64 `json:"memory_gib_hours"`
	EgressGiB        float64 `json:"egress_gib"`
	BackupStorageGiB float64 `json:"backup_storage_gib"`
	TotalSpendMinor  int64   `json:"total_spend_minor"`
	SharePct         float64 `json:"share_pct"`
}

// FinOpsBurnReport reports month-to-date showback spend, projected end-of-month burn, and quota alert status.
type FinOpsBurnReport struct {
	Currency               Currency             `json:"currency"`
	MonthlyBudgetMinor     int64                `json:"monthly_budget_minor"`
	AlertThresholdPct      int                  `json:"alert_threshold_pct"`
	ActualSpendMinor       int64                `json:"actual_spend_minor"`
	DailyBurnMinor         int64                `json:"daily_burn_minor"`
	ProjectedMonthEndMinor int64                `json:"projected_month_end_minor"`
	UtilizationPct         float64              `json:"utilization_pct"`
	ProjectedPct           float64              `json:"projected_pct"`
	BurnStatus             string               `json:"burn_status"` // "within_budget", "warn_threshold", "projected_overrun", "budget_exceeded"
	AlertTriggered         bool                 `json:"alert_triggered"`
	Lines                  []FinOpsShowbackLine `json:"lines"`
}

// EvaluateFinOpsBurn aggregates environment resource usage against rates and evaluates monthly burn-rate thresholds at `now`.
func EvaluateFinOpsBurn(
	spec FinOpsBudgetSpec,
	rates FinOpsRateCard,
	usage []FinOpsUsageRecord,
	now time.Time,
) FinOpsBurnReport {
	if rates.Currency == "" {
		rates = DefaultFinOpsRateCard(USD)
	}
	thresh := spec.AlertThresholdPct
	if thresh <= 0 || thresh > 100 {
		thresh = 80
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	byEnv := make(map[string]*FinOpsShowbackLine)
	for _, u := range usage {
		key := strings.TrimSpace(u.EnvID)
		if key == "" {
			key = strings.TrimSpace(u.ProjectID) + ":" + strings.TrimSpace(u.EnvName)
		}
		line := byEnv[key]
		if line == nil {
			line = &FinOpsShowbackLine{
				ProjectID:   u.ProjectID,
				ProjectName: u.ProjectName,
				EnvID:       u.EnvID,
				EnvName:     u.EnvName,
			}
			byEnv[key] = line
		}
		line.ComputeHours += max(0, u.ComputeHours)
		line.MemoryGiBHours += max(0, u.MemoryGiBHours)
		line.EgressGiB += max(0, u.EgressGiB)
		line.BackupStorageGiB += max(0, u.BackupStorageGiB)
	}

	var totalMinor int64
	lines := make([]FinOpsShowbackLine, 0, len(byEnv))
	for _, l := range byEnv {
		cost := int64(math.Round(
			l.ComputeHours*float64(rates.ComputeHourMinor) +
				l.MemoryGiBHours*float64(rates.MemoryGiBHourMinor) +
				l.EgressGiB*float64(rates.EgressGiBMinor) +
				l.BackupStorageGiB*float64(rates.BackupStorageGiBMinor),
		))
		l.TotalSpendMinor = cost
		totalMinor += cost
		lines = append(lines, *l)
	}

	sort.Slice(lines, func(i, j int) bool {
		if lines[i].TotalSpendMinor != lines[j].TotalSpendMinor {
			return lines[i].TotalSpendMinor > lines[j].TotalSpendMinor
		}
		return lines[i].EnvName < lines[j].EnvName
	})
	for i := range lines {
		if totalMinor > 0 {
			lines[i].SharePct = float64(lines[i].TotalSpendMinor) * 100.0 / float64(totalMinor)
		}
	}

	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonth := monthStart.AddDate(0, 1, 0)
	totalDays := nextMonth.Sub(monthStart).Hours() / 24.0
	elapsedDays := math.Max(1.0, now.Sub(monthStart).Hours()/24.0)
	dailyBurn := int64(math.Round(float64(totalMinor) / elapsedDays))
	projected := int64(math.Round(float64(totalMinor) * (totalDays / elapsedDays)))

	var utilPct, projPct float64
	if spec.MonthlyBudgetMinor > 0 {
		utilPct = float64(totalMinor) * 100.0 / float64(spec.MonthlyBudgetMinor)
		projPct = float64(projected) * 100.0 / float64(spec.MonthlyBudgetMinor)
	}

	status := "within_budget"
	alert := false
	switch {
	case spec.MonthlyBudgetMinor > 0 && totalMinor >= spec.MonthlyBudgetMinor:
		status = "budget_exceeded"
		alert = true
	case spec.MonthlyBudgetMinor > 0 && utilPct >= float64(thresh):
		status = "warn_threshold"
		alert = true
	case spec.MonthlyBudgetMinor > 0 && projPct > 100.0:
		status = "projected_overrun"
		alert = true
	}

	return FinOpsBurnReport{
		Currency:               rates.Currency,
		MonthlyBudgetMinor:     spec.MonthlyBudgetMinor,
		AlertThresholdPct:      thresh,
		ActualSpendMinor:       totalMinor,
		DailyBurnMinor:         dailyBurn,
		ProjectedMonthEndMinor: projected,
		UtilizationPct:         utilPct,
		ProjectedPct:           projPct,
		BurnStatus:             status,
		AlertTriggered:         alert,
		Lines:                  lines,
	}
}
