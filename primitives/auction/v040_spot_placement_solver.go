package auction

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidSpotCluster indicates no valid host capacity slots or feasible workload bids were supplied.
	ErrInvalidSpotCluster = errors.New("auction/spot: cluster requires at least one host slot and one feasible workload bid")
)

// SpotHostSlot represents an indivisible compute capacity slice (e.g., 4 vCPU + 16 GB RAM in an availability zone)
// offered into the multi-host spot placement auction.
type SpotHostSlot struct {
	SlotIndex        int     `json:"slot_index"`
	HostID           string  `json:"host_id"`
	Zone             string  `json:"zone"`
	CPUCores         int     `json:"cpu_cores"`
	MemoryGB         int     `json:"memory_gb"`
	ReserveHourlyUSD float64 `json:"reserve_hourly_usd"`
}

// SpotWorkloadBid represents a tenant's spot compute request with CPU/RAM requirements, optional fault-domain
// anti-affinity (requiring replicas on distinct zones/hosts), and reported maximum hourly valuation ($/hr).
type SpotWorkloadBid struct {
	BidID              string  `json:"bid_id,omitempty"`
	TenantID           string  `json:"tenant_id"`
	WorkloadName       string  `json:"workload_name"`
	RequiredSlots      int     `json:"required_slots"`
	MinCPUPerSlot      int     `json:"min_cpu_per_slot"`
	MinMemoryGBPerSlot int     `json:"min_memory_gb_per_slot"`
	AntiAffinityZones  bool    `json:"anti_affinity_zones"`
	ValuationHourlyUSD float64 `json:"valuation_hourly_usd"`
}

// DefaultSpotClusterSlots returns a canonical 6-slot multi-zone spot capacity pool across 3 fault domains.
func DefaultSpotClusterSlots() []SpotHostSlot {
	return []SpotHostSlot{
		{SlotIndex: 0, HostID: "srv-iad-spot-01", Zone: "us-east-1a", CPUCores: 8, MemoryGB: 32, ReserveHourlyUSD: 0.18},
		{SlotIndex: 1, HostID: "srv-iad-spot-01", Zone: "us-east-1a", CPUCores: 8, MemoryGB: 32, ReserveHourlyUSD: 0.18},
		{SlotIndex: 2, HostID: "srv-fra-spot-02", Zone: "eu-central-1b", CPUCores: 8, MemoryGB: 32, ReserveHourlyUSD: 0.20},
		{SlotIndex: 3, HostID: "srv-fra-spot-02", Zone: "eu-central-1b", CPUCores: 8, MemoryGB: 32, ReserveHourlyUSD: 0.20},
		{SlotIndex: 4, HostID: "srv-nrt-spot-03", Zone: "ap-northeast-1c", CPUCores: 16, MemoryGB: 64, ReserveHourlyUSD: 0.34},
		{SlotIndex: 5, HostID: "srv-sfo-spot-04", Zone: "us-west-1a", CPUCores: 16, MemoryGB: 64, ReserveHourlyUSD: 0.32},
	}
}

// DefaultSpotWorkloadBids returns canonical multi-tenant spot bids exercising anti-affinity, high-mem bin-packing, and Clarke pivot externalities.
func DefaultSpotWorkloadBids() []SpotWorkloadBid {
	return []SpotWorkloadBid{
		{
			BidID:              "bid-ml-infer",
			TenantID:           "tenant-alpha",
			WorkloadName:       "llm-quantized-inference",
			RequiredSlots:      2,
			MinCPUPerSlot:      16,
			MinMemoryGBPerSlot: 64,
			AntiAffinityZones:  true,
			ValuationHourlyUSD: 3.40,
		},
		{
			BidID:              "bid-edge-ha",
			TenantID:           "tenant-bravo",
			WorkloadName:       "ha-checkout-workers",
			RequiredSlots:      2,
			MinCPUPerSlot:      8,
			MinMemoryGBPerSlot: 32,
			AntiAffinityZones:  true,
			ValuationHourlyUSD: 2.15,
		},
		{
			BidID:              "bid-batch-etl",
			TenantID:           "tenant-charlie",
			WorkloadName:       "parquet-compaction-batch",
			RequiredSlots:      2,
			MinCPUPerSlot:      8,
			MinMemoryGBPerSlot: 32,
			AntiAffinityZones:  false,
			ValuationHourlyUSD: 1.60,
		},
		{
			BidID:              "bid-contender-gpu-sim",
			TenantID:           "tenant-delta",
			WorkloadName:       "monte-carlo-risk-sweep",
			RequiredSlots:      2,
			MinCPUPerSlot:      16,
			MinMemoryGBPerSlot: 64,
			AntiAffinityZones:  false,
			ValuationHourlyUSD: 2.60,
		},
		{
			BidID:              "bid-lowball-scavenger",
			TenantID:           "tenant-echo",
			WorkloadName:       "opportunistic-log-reindex",
			RequiredSlots:      2,
			MinCPUPerSlot:      8,
			MinMemoryGBPerSlot: 32,
			AntiAffinityZones:  false,
			ValuationHourlyUSD: 0.95,
		},
	}
}

// SpotWinnerPlacement details a winning tenant's assigned host slots, Clarke VCG payment, and net utility.
type SpotWinnerPlacement struct {
	BidderKey            string   `json:"bidder_key"`
	TenantID             string   `json:"tenant_id"`
	WorkloadName         string   `json:"workload_name"`
	AssignedSlotIndices  []int    `json:"assigned_slot_indices"`
	AssignedHosts        []string `json:"assigned_hosts"`
	AssignedZones        []string `json:"assigned_zones"`
	AllocatedCPUCores    int      `json:"allocated_cpu_cores"`
	AllocatedMemoryGB    int      `json:"allocated_memory_gb"`
	ReportedValuationUSD float64  `json:"reported_valuation_usd"`
	ReserveFloorUSD      float64  `json:"reserve_floor_usd"`
	ClarkeVCGPaymentUSD  float64  `json:"clarke_vcg_payment_usd"`
	EffectiveHourlyUSD   float64  `json:"effective_hourly_usd"`
	BidderNetUtilityUSD  float64  `json:"bidder_net_utility_usd"`
	AntiAffinitySatisfied bool    `json:"anti_affinity_satisfied"`
}

// SpotPlacementRoundReport summarizes a combinatorial VCG multi-host spot placement round and DSIC verification.
type SpotPlacementRoundReport struct {
	AuctionID               string                `json:"auction_id"`
	RoundLabel              string                `json:"round_label"`
	TotalSlots              int                   `json:"total_slots"`
	AllocatedSlots          int                   `json:"allocated_slots"`
	SlotUtilizationPct      float64               `json:"slot_utilization_pct"`
	TotalCPUCores           int                   `json:"total_cpu_cores"`
	AllocatedCPUCores       int                   `json:"allocated_cpu_cores"`
	CPUUtilizationPct       float64               `json:"cpu_utilization_pct"`
	TotalMemoryGB           int                   `json:"total_memory_gb"`
	AllocatedMemoryGB       int                   `json:"allocated_memory_gb"`
	MemoryUtilizationPct    float64               `json:"memory_utilization_pct"`
	SubmittedWorkloadBids   int                   `json:"submitted_workload_bids"`
	CompiledPackageBids     int                   `json:"compiled_package_bids"`
	OptimalNetSurplusUSD    float64               `json:"optimal_net_surplus_usd"`
	GrossAllocatedValueUSD  float64               `json:"gross_allocated_value_usd"`
	TotalVCGRevenueUSD      float64               `json:"total_vcg_revenue_usd"`
	MyersonOptimalReserveUSD float64              `json:"myerson_optimal_reserve_usd"`
	IndividuallyRational    bool                  `json:"individually_rational"`
	IncentiveCompatible     bool                  `json:"incentive_compatible"`
	NoPositiveTransfers     bool                  `json:"no_positive_transfers"`
	TestedDeviations        int                   `json:"tested_deviations"`
	MaxUnilateralRegret     float64               `json:"max_unilateral_regret"`
	Slots                   []SpotHostSlot        `json:"slots"`
	Placements              []SpotWinnerPlacement `json:"placements"`
	ClearedAt               time.Time             `json:"cleared_at"`
}

// SpotCapacityPlacementEngine runs truthful Combinatorial VCG multi-host spot-capacity placement rounds.
type SpotCapacityPlacementEngine struct {
	mu      sync.RWMutex
	seq     uint64
	history []SpotPlacementRoundReport
}

// NewSpotCapacityPlacementEngine creates a new SpotCapacityPlacementEngine.
func NewSpotCapacityPlacementEngine() *SpotCapacityPlacementEngine {
	return &SpotCapacityPlacementEngine{}
}

type compiledBidMeta struct {
	workload      SpotWorkloadBid
	reserveCost   float64
	grossValueUSD float64
}

// ClearSpotPlacementRound compiles multi-host CPU/RAM + fault-domain anti-affinity constraints into a
// Combinatorial VCG auction over net surplus (valuation - host reserve cost), solves the exact WDP,
// computes Clarke-pivot spot payments, and machine-verifies Individual Rationality + DSIC truthfulness.
func (e *SpotCapacityPlacementEngine) ClearSpotPlacementRound(roundLabel string, slots []SpotHostSlot, bids []SpotWorkloadBid) (SpotPlacementRoundReport, error) {
	if len(slots) == 0 {
		slots = DefaultSpotClusterSlots()
	}
	if len(bids) == 0 {
		bids = DefaultSpotWorkloadBids()
	}
	if len(slots) > 60 {
		return SpotPlacementRoundReport{}, errors.New("auction/spot: at most 60 host slots supported per combinatorial round")
	}

	cleanSlots := make([]SpotHostSlot, len(slots))
	totalCPU := 0
	totalMem := 0
	for i, sl := range slots {
		sl.SlotIndex = i
		if strings.TrimSpace(sl.HostID) == "" {
			sl.HostID = fmt.Sprintf("srv-spot-%02d", i+1)
		}
		if strings.TrimSpace(sl.Zone) == "" {
			sl.Zone = fmt.Sprintf("zone-%d", (i%3)+1)
		}
		if sl.CPUCores <= 0 {
			sl.CPUCores = 4
		}
		if sl.MemoryGB <= 0 {
			sl.MemoryGB = 8
		}
		if sl.ReserveHourlyUSD < 0 {
			sl.ReserveHourlyUSD = 0
		}
		cleanSlots[i] = sl
		totalCPU += sl.CPUCores
		totalMem += sl.MemoryGB
	}

	var pkgBids []PackageBid
	var pkgMeta []compiledBidMeta

	for bIdx, wb := range bids {
		reqSlots := wb.RequiredSlots
		if reqSlots <= 0 {
			reqSlots = 1
		}
		if reqSlots > len(cleanSlots) {
			continue
		}
		bidderKey := strings.TrimSpace(wb.BidID)
		if bidderKey == "" {
			bidderKey = fmt.Sprintf("%s:%s:%d", strings.TrimSpace(wb.TenantID), strings.TrimSpace(wb.WorkloadName), bIdx)
		}
		wb.BidID = bidderKey
		if strings.TrimSpace(wb.TenantID) == "" {
			wb.TenantID = fmt.Sprintf("tenant-%d", bIdx+1)
		}
		if strings.TrimSpace(wb.WorkloadName) == "" {
			wb.WorkloadName = fmt.Sprintf("spot-job-%d", bIdx+1)
		}

		// Enumerate feasible slot combinations of size reqSlots satisfying CPU, RAM, and anti-affinity constraints,
		// keeping up to the top 4 lowest-reserve-cost bundles per workload so total compiled XOR bids stay <= 32.
		combos := enumerateFeasibleSlotBundles(cleanSlots, reqSlots, wb.MinCPUPerSlot, wb.MinMemoryGBPerSlot, wb.AntiAffinityZones)
		for _, bundle := range combos {
			if len(pkgBids) >= 32 {
				break
			}
			reserveSum := 0.0
			for _, sIdx := range bundle {
				reserveSum += cleanSlots[sIdx].ReserveHourlyUSD
			}
			netSurplus := wb.ValuationHourlyUSD - reserveSum
			if netSurplus <= 1e-9 {
				continue
			}
			pkgBids = append(pkgBids, PackageBid{
				BidderID: bidderKey,
				Items:    bundle,
				Value:    roundCurrency4(netSurplus),
			})
			pkgMeta = append(pkgMeta, compiledBidMeta{
				workload:      wb,
				reserveCost:   reserveSum,
				grossValueUSD: wb.ValuationHourlyUSD,
			})
		}
	}

	if len(pkgBids) == 0 {
		return SpotPlacementRoundReport{}, ErrInvalidSpotCluster
	}

	vcgCfg := Config{
		NumItems: len(cleanSlots),
		Bids:     pkgBids,
	}
	verifyRep, err := VerifyVCGProperties(vcgCfg)
	if err != nil {
		return SpotPlacementRoundReport{}, err
	}

	outcome := verifyRep.TruthfulOutcome
	placements := make([]SpotWinnerPlacement, 0, len(outcome.Winners))
	allocSlots := 0
	allocCPU := 0
	allocMem := 0
	grossValSum := 0.0
	totalEffectiveRev := 0.0

	for _, win := range outcome.Winners {
		meta := pkgMeta[win.BidIndex]
		var hosts []string
		var zones []string
		zoneSet := make(map[string]bool)
		cpuSum := 0
		memSum := 0
		for _, sIdx := range win.Items {
			sl := cleanSlots[sIdx]
			hosts = append(hosts, sl.HostID)
			zones = append(zones, sl.Zone)
			zoneSet[sl.Zone] = true
			cpuSum += sl.CPUCores
			memSum += sl.MemoryGB
		}
		allocSlots += len(win.Items)
		allocCPU += cpuSum
		allocMem += memSum
		grossValSum += meta.grossValueUSD

		// Under VCG over net surplus (v_i - c_S), total payment collected from winner i is reserveFloor + ClarkeSurplusPivot,
		// ensuring total payment >= reserveFloor AND payment <= v_i (since v_i - payment = netSurplus - clarkePayment >= 0)!
		effectivePayment := roundCurrency4(meta.reserveCost + win.VCGPayment)
		netUtil := roundCurrency4(meta.grossValueUSD - effectivePayment)
		if netUtil < 0 && netUtil > -1e-6 {
			netUtil = 0
		}
		totalEffectiveRev += effectivePayment

		aaOK := len(win.Items) > 1 && len(zoneSet) == len(win.Items)

		placements = append(placements, SpotWinnerPlacement{
			BidderKey:             win.BidderID,
			TenantID:              meta.workload.TenantID,
			WorkloadName:          meta.workload.WorkloadName,
			AssignedSlotIndices:   win.Items,
			AssignedHosts:         hosts,
			AssignedZones:         zones,
			AllocatedCPUCores:     cpuSum,
			AllocatedMemoryGB:     memSum,
			ReportedValuationUSD:  roundCurrency4(meta.grossValueUSD),
			ReserveFloorUSD:       roundCurrency4(meta.reserveCost),
			ClarkeVCGPaymentUSD:   roundCurrency4(win.VCGPayment),
			EffectiveHourlyUSD:    effectivePayment,
			BidderNetUtilityUSD:   netUtil,
			AntiAffinitySatisfied: aaOK,
		})
	}

	now := time.Now().UTC()
	cleanLabel := strings.TrimSpace(roundLabel)
	if cleanLabel == "" {
		cleanLabel = "spot-vcg-epoch"
	}

	e.mu.Lock()
	e.seq++
	auctionID := fmt.Sprintf("vcg_%d_%04x", now.Unix(), e.seq)
	report := SpotPlacementRoundReport{
		AuctionID:                auctionID,
		RoundLabel:               cleanLabel,
		TotalSlots:               len(cleanSlots),
		AllocatedSlots:           allocSlots,
		SlotUtilizationPct:       pct2(allocSlots, len(cleanSlots)),
		TotalCPUCores:            totalCPU,
		AllocatedCPUCores:        allocCPU,
		CPUUtilizationPct:        pct2(allocCPU, totalCPU),
		TotalMemoryGB:            totalMem,
		AllocatedMemoryGB:        allocMem,
		MemoryUtilizationPct:     pct2(allocMem, totalMem),
		SubmittedWorkloadBids:    len(bids),
		CompiledPackageBids:      len(pkgBids),
		OptimalNetSurplusUSD:     roundCurrency4(outcome.OptimalSocialWelfare),
		GrossAllocatedValueUSD:   roundCurrency4(grossValSum),
		TotalVCGRevenueUSD:       roundCurrency4(totalEffectiveRev),
		MyersonOptimalReserveUSD: roundCurrency4(outcome.MyersonOptimalReserve),
		IndividuallyRational:     verifyRep.IndividuallyRational,
		IncentiveCompatible:      verifyRep.IncentiveCompatible,
		NoPositiveTransfers:      verifyRep.NoPositiveTransfers,
		TestedDeviations:         verifyRep.TestedDeviations,
		MaxUnilateralRegret:      verifyRep.MaxUnilateralRegret,
		Slots:                    cleanSlots,
		Placements:               placements,
		ClearedAt:                now,
	}
	e.history = append(e.history, report)
	e.mu.Unlock()
	return report, nil
}

// ListRounds returns cleared spot placement auction rounds ordered newest-first.
func (e *SpotCapacityPlacementEngine) ListRounds() []SpotPlacementRoundReport {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := append([]SpotPlacementRoundReport(nil), e.history...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ClearedAt.Equal(out[j].ClearedAt) {
			return out[i].ClearedAt.After(out[j].ClearedAt)
		}
		return out[i].AuctionID > out[j].AuctionID
	})
	return out
}

func enumerateFeasibleSlotBundles(slots []SpotHostSlot, k, minCPU, minMem int, antiAffinity bool) [][]int {
	var eligible []int
	for i, sl := range slots {
		if sl.CPUCores >= minCPU && sl.MemoryGB >= minMem {
			eligible = append(eligible, i)
		}
	}
	if len(eligible) < k {
		return nil
	}

	type scoredBundle struct {
		items       []int
		reserveCost float64
		excessCPU   int
	}
	var all []scoredBundle
	var cur []int
	usedZones := make(map[string]bool)

	var bt func(pos int)
	bt = func(pos int) {
		if len(cur) == k {
			cost := 0.0
			excess := 0
			for _, idx := range cur {
				cost += slots[idx].ReserveHourlyUSD
				excess += (slots[idx].CPUCores - minCPU) + (slots[idx].MemoryGB - minMem)
			}
			all = append(all, scoredBundle{
				items:       append([]int(nil), cur...),
				reserveCost: cost,
				excessCPU:   excess,
			})
			return
		}
		if pos >= len(eligible) || len(cur)+(len(eligible)-pos) < k {
			return
		}
		sIdx := eligible[pos]
		z := slots[sIdx].Zone
		if !antiAffinity || !usedZones[z] {
			if antiAffinity {
				usedZones[z] = true
			}
			cur = append(cur, sIdx)
			bt(pos + 1)
			cur = cur[:len(cur)-1]
			if antiAffinity {
				delete(usedZones, z)
			}
		}
		bt(pos + 1)
	}
	bt(0)

	// Prefer tightest bin-packing (lowest excess CPU/RAM, then lowest reserve floor) and cap at 4 XOR bundles per bidder.
	sort.Slice(all, func(i, j int) bool {
		if all[i].excessCPU != all[j].excessCPU {
			return all[i].excessCPU < all[j].excessCPU
		}
		return all[i].reserveCost < all[j].reserveCost
	})
	limit := len(all)
	if limit > 4 {
		limit = 4
	}
	out := make([][]int, limit)
	for i := 0; i < limit; i++ {
		out[i] = all[i].items
	}
	return out
}

func roundCurrency4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func pct2(num, den int) float64 {
	if den <= 0 {
		return 0
	}
	return math.Round((float64(num)*10000.0)/float64(den)) / 100.0
}
