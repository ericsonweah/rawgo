package discovery

import (
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// GeoEndpoint describes a regional routing target in a Geo-DNS / Anycast pool.
type GeoEndpoint struct {
	EndpointID        string `json:"endpoint_id"`
	Region            string `json:"region"`
	TargetHost        string `json:"target_host"`
	Weight            int    `json:"weight"` // 1..100
	ObservedLatencyMS int64  `json:"observed_latency_ms"`
	Healthy           bool   `json:"healthy"`
	Evacuated         bool   `json:"evacuated"`
	EvacuationReason  string `json:"evacuation_reason,omitempty"`
}

// GeoRoutingPolicy configures latency-weighted multi-region routing and automatic regional evacuation.
type GeoRoutingPolicy struct {
	PolicyID           string        `json:"policy_id"`
	Domain             string        `json:"domain"`
	Enabled            bool          `json:"enabled"`
	LatencyBiasPct     int           `json:"latency_bias_pct"`     // 0..100 (higher = stricter lowest-RTT preference)
	AutoEvacuateErrors int           `json:"auto_evacuate_errors"` // consecutive probe failures before regional auto-evacuation
	FailoverTTLSeconds int           `json:"failover_ttl_seconds"`
	Endpoints          []GeoEndpoint `json:"endpoints"`
}

// GeoCandidateScore reports the computed client-to-region effective latency and traffic share for one endpoint.
type GeoCandidateScore struct {
	EndpointID         string  `json:"endpoint_id"`
	Region             string  `json:"region"`
	TargetHost         string  `json:"target_host"`
	Eligible           bool    `json:"eligible"`
	GeoDistancePenalty int64   `json:"geo_distance_penalty_ms"`
	ObservedLatencyMS  int64   `json:"observed_latency_ms"`
	EffectiveLatencyMS int64   `json:"effective_latency_ms"`
	TrafficSharePct    float64 `json:"traffic_share_pct"`
	SkipReason         string  `json:"skip_reason,omitempty"`
}

// GeoRoutingDecision captures a deterministic client-region Anycast/Geo-DNS resolution verdict.
type GeoRoutingDecision struct {
	PolicyID               string              `json:"policy_id"`
	Domain                 string              `json:"domain"`
	ClientRegion           string              `json:"client_region"`
	SelectedEndpointID     string              `json:"selected_endpoint_id"`
	SelectedRegion         string              `json:"selected_region"`
	SelectedTargetHost     string              `json:"selected_target_host"`
	EffectiveLatencyMS     int64               `json:"effective_latency_ms"`
	FailoverTriggered      bool                `json:"failover_triggered"`
	EvacuatedPrimaryRegion string              `json:"evacuated_primary_region,omitempty"`
	HealthyEndpoints       int                 `json:"healthy_endpoints"`
	TotalEndpoints         int                 `json:"total_endpoints"`
	PoolHealthPct          int                 `json:"pool_health_pct"`
	Candidates             []GeoCandidateScore `json:"candidates"`
	EvaluatedAt            time.Time           `json:"evaluated_at"`
}

// GeoPoolTelemetry summarizes cumulative query and regional failover counters for a Geo-DNS policy.
type GeoPoolTelemetry struct {
	PolicyID           string               `json:"policy_id"`
	TotalQueries       int64                `json:"total_queries"`
	PrimaryRegionHits  int64                `json:"primary_region_hits"`
	FailoverHits       int64                `json:"failover_hits"`
	PoolHealthPct      int                  `json:"pool_health_pct"`
	EvacuatedRegions   []string             `json:"evacuated_regions,omitempty"`
	RecentSimulations  []GeoRoutingDecision `json:"recent_simulations,omitempty"`
}

const geoRecentRingSize = 12

type geoPoolSlot struct {
	mu                sync.Mutex
	policy            GeoRoutingPolicy
	policySnap        atomic.Pointer[GeoRoutingPolicy]
	consecutiveErrors map[string]int
	queries           atomic.Int64
	primaryHits       atomic.Int64
	failoverHits      atomic.Int64
	recentRing        [geoRecentRingSize]GeoRoutingDecision
	recentHead        int
	recentCount       int
}

func (s *geoPoolSlot) publishPolicyLocked() {
	cp := s.policy
	cp.Endpoints = slices.Clone(s.policy.Endpoints)
	s.policySnap.Store(&cp)
}

// GeoPoolRegistry coordinates multi-region Geo-DNS / Anycast pools with zero background goroutines.
type GeoPoolRegistry struct {
	mu    sync.RWMutex
	pools map[string]*geoPoolSlot
}

// NewGeoPoolRegistry constructs an isolated, concurrency-safe GeoPoolRegistry.
func NewGeoPoolRegistry() *GeoPoolRegistry {
	return &GeoPoolRegistry{
		pools: make(map[string]*geoPoolSlot),
	}
}

var regionCoords = map[string][2]float64{
	"us-east":      {39.04, -77.49},  // Ashburn / IAD
	"us-northeast": {40.71, -74.01},  // Newark / EWR
	"us-central":   {41.88, -87.63},  // Chicago / ORD
	"us-west":      {37.77, -122.42}, // San Francisco / SFO
	"eu-west":      {51.51, -0.13},   // London / LHR
	"eu-central":   {50.11, 8.68},    // Frankfurt / FRA
	"ap-northeast": {35.68, 139.65},  // Tokyo / NRT
	"ap-southeast": {1.35, 103.82},   // Singapore / SIN
	"sa-east":      {-23.55, -46.63}, // Sao Paulo / GRU
}

func normalizeGeoRegion(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	switch r {
	case "", "iad", "iad1", "us-east-1":
		return "us-east"
	case "ewr", "ewr1":
		return "us-northeast"
	case "sfo", "sfo1", "us-west-1", "us-west-2":
		return "us-west"
	case "lhr", "eu-west-1":
		return "eu-west"
	case "fra", "fra1", "eu-central-1":
		return "eu-central"
	case "nrt", "hnd", "ap-northeast-1":
		return "ap-northeast"
	case "sin", "ap-southeast-1":
		return "ap-southeast"
	case "gru", "sa-east-1":
		return "sa-east"
	default:
		return r
	}
}

// EstimateInterRegionRTTMS computes deterministic fiber great-circle propagation latency between two regions.
func EstimateInterRegionRTTMS(clientRegion, targetRegion string) int64 {
	cReg := normalizeGeoRegion(clientRegion)
	tReg := normalizeGeoRegion(targetRegion)
	if cReg == tReg {
		return 4
	}
	cCoord, okC := regionCoords[cReg]
	tCoord, okT := regionCoords[tReg]
	if !okC || !okT {
		return 65
	}
	// Haversine great-circle distance in km; ~0.014 ms/km round-trip fiber propagation + 6ms switching overhead
	const earthRadiusKM = 6371.0
	lat1 := cCoord[0] * math.Pi / 180.0
	lat2 := tCoord[0] * math.Pi / 180.0
	dLat := (tCoord[0] - cCoord[0]) * math.Pi / 180.0
	dLon := (tCoord[1] - cCoord[1]) * math.Pi / 180.0
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	distKM := 2 * earthRadiusKM * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return int64(math.Round(6.0 + distKM*0.014))
}

// UpsertPolicy installs or updates a multi-region Geo-DNS routing policy.
func (r *GeoPoolRegistry) UpsertPolicy(pol GeoRoutingPolicy) GeoRoutingPolicy {
	id := strings.TrimSpace(pol.PolicyID)
	if id == "" {
		id = "geo_default"
	}
	pol.PolicyID = id
	if pol.LatencyBiasPct < 0 {
		pol.LatencyBiasPct = 0
	} else if pol.LatencyBiasPct > 100 {
		pol.LatencyBiasPct = 100
	}
	if pol.AutoEvacuateErrors <= 0 {
		pol.AutoEvacuateErrors = 3
	}
	if pol.FailoverTTLSeconds <= 0 {
		pol.FailoverTTLSeconds = 30
	}
	eps := make([]GeoEndpoint, 0, len(pol.Endpoints))
	for i, ep := range pol.Endpoints {
		ep.Region = normalizeGeoRegion(ep.Region)
		if strings.TrimSpace(ep.EndpointID) == "" {
			ep.EndpointID = ep.Region + "-" + string(rune('a'+i))
		}
		if ep.Weight <= 0 {
			ep.Weight = 100
		} else if ep.Weight > 100 {
			ep.Weight = 100
		}
		if ep.ObservedLatencyMS < 1 {
			ep.ObservedLatencyMS = 12
		}
		eps = append(eps, ep)
	}
	pol.Endpoints = eps

	r.mu.Lock()
	slot := r.pools[id]
	if slot == nil {
		slot = &geoPoolSlot{
			consecutiveErrors: make(map[string]int),
		}
		r.pools[id] = slot
	}
	r.mu.Unlock()

	slot.mu.Lock()
	slot.policy = pol
	slot.publishPolicyLocked()
	slot.mu.Unlock()
	return pol
}

// SetRegionEvacuation cordons/evacuates or restores an entire geographic region in policyID.
func (r *GeoPoolRegistry) SetRegionEvacuation(policyID, region, reason string, evacuated bool) (GeoRoutingPolicy, bool) {
	r.mu.RLock()
	slot := r.pools[strings.TrimSpace(policyID)]
	r.mu.RUnlock()
	if slot == nil {
		return GeoRoutingPolicy{}, false
	}
	normReg := normalizeGeoRegion(region)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	changed := false
	for i := range slot.policy.Endpoints {
		if slot.policy.Endpoints[i].Region == normReg {
			slot.policy.Endpoints[i].Evacuated = evacuated
			if evacuated {
				slot.policy.Endpoints[i].EvacuationReason = strings.TrimSpace(reason)
			} else {
				slot.policy.Endpoints[i].EvacuationReason = ""
				slot.policy.Endpoints[i].Healthy = true
				delete(slot.consecutiveErrors, slot.policy.Endpoints[i].EndpointID)
			}
			changed = true
		}
	}
	if changed {
		slot.publishPolicyLocked()
	}
	cp := slot.policy
	cp.Endpoints = slices.Clone(slot.policy.Endpoints)
	return cp, changed
}

// RecordEndpointProbe updates observed health and RTT for an endpoint, auto-evacuating after AutoEvacuateErrors failures.
func (r *GeoPoolRegistry) RecordEndpointProbe(policyID, endpointID string, healthy bool, rttMS int64) (bool, GeoRoutingPolicy) {
	r.mu.RLock()
	slot := r.pools[strings.TrimSpace(policyID)]
	r.mu.RUnlock()
	if slot == nil {
		return false, GeoRoutingPolicy{}
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	autoEvacuated := false
	for i := range slot.policy.Endpoints {
		ep := &slot.policy.Endpoints[i]
		if ep.EndpointID != strings.TrimSpace(endpointID) {
			continue
		}
		if rttMS > 0 {
			ep.ObservedLatencyMS = rttMS
		}
		ep.Healthy = healthy
		if healthy {
			slot.consecutiveErrors[ep.EndpointID] = 0
		} else {
			slot.consecutiveErrors[ep.EndpointID]++
			if slot.consecutiveErrors[ep.EndpointID] >= slot.policy.AutoEvacuateErrors && !ep.Evacuated {
				ep.Evacuated = true
				ep.EvacuationReason = "auto-evacuated after consecutive probe failures"
				autoEvacuated = true
			}
		}
	}
	slot.publishPolicyLocked()
	cp := slot.policy
	cp.Endpoints = slices.Clone(slot.policy.Endpoints)
	return autoEvacuated, cp
}

// EvaluateClientRoute resolves the optimal healthy regional endpoint for clientRegion and computes traffic shares.
func (r *GeoPoolRegistry) EvaluateClientRoute(policyID, clientRegion string) GeoRoutingDecision {
	now := time.Now().UTC()
	cReg := normalizeGeoRegion(clientRegion)
	r.mu.RLock()
	slot := r.pools[strings.TrimSpace(policyID)]
	r.mu.RUnlock()
	if slot == nil {
		return GeoRoutingDecision{
			PolicyID:     policyID,
			ClientRegion: cReg,
			EvaluatedAt:  now,
		}
	}

	polPtr := slot.policySnap.Load()
	var pol GeoRoutingPolicy
	if polPtr != nil {
		pol = *polPtr
	} else {
		slot.mu.Lock()
		pol = slot.policy
		pol.Endpoints = slices.Clone(slot.policy.Endpoints)
		slot.mu.Unlock()
	}
	eps := pol.Endpoints

	bias := float64(pol.LatencyBiasPct) / 100.0
	candidates := make([]GeoCandidateScore, len(eps))

	// Identify which endpoint would be geographically closest if all endpoints were healthy.
	var nominalClosestRegion string
	var nominalBestRTT int64 = math.MaxInt64
	healthyCnt := 0

	var stackScores [16]float64
	var rawScores []float64
	if len(eps) <= len(stackScores) {
		rawScores = stackScores[:len(eps)]
	} else {
		rawScores = make([]float64, len(eps))
	}
	var scoreSum float64

	for i, ep := range eps {
		geoPen := EstimateInterRegionRTTMS(cReg, ep.Region)
		baseRTT := geoPen + ep.ObservedLatencyMS
		if baseRTT < nominalBestRTT {
			nominalBestRTT = baseRTT
			nominalClosestRegion = ep.Region
		}

		// Weight adjustment: lower weights add a synthetic latency penalty scaled by (1 - bias*0.5)
		weightPenalty := int64(math.Round(float64(100-ep.Weight) * (1.0 - 0.5*bias) * 0.6))
		effRTT := max(int64(1), int64(math.Round(float64(geoPen)*(0.5+bias)+float64(ep.ObservedLatencyMS)))+weightPenalty)

		eligible := ep.Healthy && !ep.Evacuated
		skipReason := ""
		if ep.Evacuated {
			skipReason = ep.EvacuationReason
			if skipReason == "" {
				skipReason = "region evacuated"
			}
		} else if !ep.Healthy {
			skipReason = "endpoint probe unhealthy"
		}
		if eligible {
			healthyCnt++
			invSq := (float64(ep.Weight) / 100.0) / math.Pow(float64(effRTT), 1.5+bias)
			rawScores[i] = invSq
			scoreSum += invSq
		}

		candidates[i] = GeoCandidateScore{
			EndpointID:         ep.EndpointID,
			Region:             ep.Region,
			TargetHost:         ep.TargetHost,
			Eligible:           eligible,
			GeoDistancePenalty: geoPen,
			ObservedLatencyMS:  ep.ObservedLatencyMS,
			EffectiveLatencyMS: effRTT,
			SkipReason:         skipReason,
		}
	}

	if scoreSum > 0 {
		for i := range candidates {
			if candidates[i].Eligible {
				candidates[i].TrafficSharePct = math.Round((rawScores[i]/scoreSum)*1000.0) / 10.0
			}
		}
	}

	// Zero-alloc stable insertion sort for typical pool counts <= 16; slices.SortStableFunc otherwise.
	if len(candidates) <= 16 {
		for i := 1; i < len(candidates); i++ {
			cur := candidates[i]
			j := i - 1
			for j >= 0 {
				prev := candidates[j]
				curBetter := false
				if cur.Eligible != prev.Eligible {
					curBetter = cur.Eligible
				} else {
					curBetter = cur.EffectiveLatencyMS < prev.EffectiveLatencyMS
				}
				if !curBetter {
					break
				}
				candidates[j+1] = prev
				j--
			}
			candidates[j+1] = cur
		}
	} else {
		slices.SortStableFunc(candidates, func(a, b GeoCandidateScore) int {
			if a.Eligible != b.Eligible {
				if a.Eligible {
					return -1
				}
				return 1
			}
			if a.EffectiveLatencyMS < b.EffectiveLatencyMS {
				return -1
			}
			if a.EffectiveLatencyMS > b.EffectiveLatencyMS {
				return 1
			}
			return 0
		})
	}

	healthPct := 0
	if len(eps) > 0 {
		healthPct = int(math.Round((float64(healthyCnt) / float64(len(eps))) * 100.0))
	}

	dec := GeoRoutingDecision{
		PolicyID:         pol.PolicyID,
		Domain:           pol.Domain,
		ClientRegion:     cReg,
		HealthyEndpoints: healthyCnt,
		TotalEndpoints:   len(eps),
		PoolHealthPct:    healthPct,
		Candidates:       candidates,
		EvaluatedAt:      now,
	}

	if len(candidates) > 0 && candidates[0].Eligible {
		win := candidates[0]
		dec.SelectedEndpointID = win.EndpointID
		dec.SelectedRegion = win.Region
		dec.SelectedTargetHost = win.TargetHost
		dec.EffectiveLatencyMS = win.EffectiveLatencyMS
		if nominalClosestRegion != "" && win.Region != nominalClosestRegion {
			dec.FailoverTriggered = true
			dec.EvacuatedPrimaryRegion = nominalClosestRegion
		}
	}

	slot.queries.Add(1)
	if dec.FailoverTriggered {
		slot.failoverHits.Add(1)
	} else if dec.SelectedEndpointID != "" {
		slot.primaryHits.Add(1)
	}

	slot.mu.Lock()
	slot.recentRing[slot.recentHead] = dec
	slot.recentHead = (slot.recentHead + 1) % geoRecentRingSize
	if slot.recentCount < geoRecentRingSize {
		slot.recentCount++
	}
	slot.mu.Unlock()

	return dec
}

// Telemetry returns live query, failover, health-percentage, and recent simulation snapshots for policyID.
func (r *GeoPoolRegistry) Telemetry(policyID string) GeoPoolTelemetry {
	r.mu.RLock()
	slot := r.pools[strings.TrimSpace(policyID)]
	r.mu.RUnlock()
	if slot == nil {
		return GeoPoolTelemetry{PolicyID: policyID}
	}
	slot.mu.Lock()
	eps := slices.Clone(slot.policy.Endpoints)
	var recent []GeoRoutingDecision
	if slot.recentCount > 0 {
		recent = make([]GeoRoutingDecision, slot.recentCount)
		for i := 0; i < slot.recentCount; i++ {
			idx := (slot.recentHead - 1 - i + geoRecentRingSize) % geoRecentRingSize
			recent[i] = slot.recentRing[idx]
		}
	}
	slot.mu.Unlock()

	healthy := 0
	var evacRegs []string
	for _, ep := range eps {
		if ep.Healthy && !ep.Evacuated {
			healthy++
		}
		if ep.Evacuated && !slices.Contains(evacRegs, ep.Region) {
			evacRegs = append(evacRegs, ep.Region)
		}
	}
	pct := 0
	if len(eps) > 0 {
		pct = int(math.Round((float64(healthy) / float64(len(eps))) * 100.0))
	}
	return GeoPoolTelemetry{
		PolicyID:          policyID,
		TotalQueries:      slot.queries.Load(),
		PrimaryRegionHits: slot.primaryHits.Load(),
		FailoverHits:      slot.failoverHits.Load(),
		PoolHealthPct:     pct,
		EvacuatedRegions:  evacRegs,
		RecentSimulations: recent,
	}
}
