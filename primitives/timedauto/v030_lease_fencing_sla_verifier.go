package timedauto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// LeaseFencingProtocolSpec configures Alur-Dill Timed Automaton DBM clock-zone safety verification
// for distributed leader leases, heartbeats, grace-period drains, and fencing-token handoffs.
type LeaseFencingProtocolSpec struct {
	ProtocolName          string `json:"protocol_name"`
	Preset                string `json:"preset"` // "fenced_grace_disjoint_lease", "premature_failover_clock_skew_overlap", "grace_drain_sla_breach"
	HeartbeatIntervalMS   int    `json:"heartbeat_interval_ms,omitempty"`
	LeaderLeaseTTLMS      int    `json:"leader_lease_ttl_ms,omitempty"`
	StandbyPromoteGuardMS int    `json:"standby_promote_guard_ms,omitempty"`
	MaxClockSkewMS        int    `json:"max_clock_skew_ms,omitempty"`
}

// LeaseTimedWitnessStep summarizes one concrete rational-timestamped transition in an unsafe timing trace.
type LeaseTimedWitnessStep struct {
	StepIndex     int     `json:"step_index"`
	Location      string  `json:"location"`
	DelayMS       float64 `json:"delay_ms"`
	DelayRational string  `json:"delay_rational"`
	Action        string  `json:"action,omitempty"`
	NextLocation  string  `json:"next_location,omitempty"`
}

// LeaseFencingVerificationReport summarizes symbolic DBM clock-zone reachability and trace witness verification.
type LeaseFencingVerificationReport struct {
	CertID                string                  `json:"cert_id"`
	ProtocolName          string                  `json:"protocol_name"`
	Preset                string                  `json:"preset"`
	HeartbeatIntervalMS   int                     `json:"heartbeat_interval_ms"`
	LeaderLeaseTTLMS      int                     `json:"leader_lease_ttl_ms"`
	EffectivePromoteMinMS int                     `json:"effective_promote_min_ms"`
	MaxClockSkewMS        int                     `json:"max_clock_skew_ms"`
	ExploredClockZones    int                     `json:"explored_clock_zones"`
	ReachableLocations    []string                `json:"reachable_locations"`
	ExtrapolationUsed     string                  `json:"extrapolation_used"`
	SplitBrainFree        bool                    `json:"split_brain_free"`
	TraceReplayVerified   bool                    `json:"trace_replay_verified"`
	ReachedUnsafeLocation string                  `json:"reached_unsafe_location,omitempty"`
	TotalWitnessMS        float64                 `json:"total_witness_ms,omitempty"`
	WitnessSteps          []LeaseTimedWitnessStep `json:"witness_steps,omitempty"`
	Verdict               string                  `json:"verdict"` // "CERTIFIED_SPLIT_BRAIN_FREE", "UNSAFE_SPLIT_BRAIN_WITNESS", "UNSAFE_SLA_DEADLINE_BREACH"
	GateAllowed           bool                    `json:"gate_allowed"`
	ProofDigestSHA256     string                  `json:"proof_digest_sha256"`
}

// VerifyLeaseAndFencingTimers builds an Alur-Dill Timed Automaton over clocks {c_hb, c_lease, c_promote, c_drain}
// and runs ExtraLU+ DBM clock-zone exploration to prove split-brain unreachability or synthesize a rational witness.
func VerifyLeaseAndFencingTimers(spec LeaseFencingProtocolSpec) (*LeaseFencingVerificationReport, error) {
	name := strings.TrimSpace(spec.ProtocolName)
	if name == "" {
		name = "lease-fencing-handoff-v24"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "fenced_grace_disjoint_lease"
	}

	hbMS := spec.HeartbeatIntervalMS
	if hbMS <= 0 {
		hbMS = 3000
	}
	leaseTTL := spec.LeaderLeaseTTLMS
	if leaseTTL <= 0 {
		leaseTTL = 10000
	}
	promoteGuard := spec.StandbyPromoteGuardMS
	skewMS := spec.MaxClockSkewMS

	drainCapMS := 4000
	drainSLAUpperMS := 5000

	switch preset {
	case "fenced_grace_disjoint_lease":
		if promoteGuard <= 0 {
			promoteGuard = 12500
		}
		if skewMS <= 0 {
			skewMS = 1500
		}
	case "premature_failover_clock_skew_overlap":
		if promoteGuard <= 0 {
			promoteGuard = 8000
		}
		if skewMS <= 0 {
			skewMS = 2000 // Effective standby wait 8000 - 2000 = 6000ms (+ 3000ms hb = 9000ms <= 10000ms lease TTL -> split-brain overlap!)
		}
	case "grace_drain_sla_breach":
		if promoteGuard <= 0 {
			promoteGuard = 12500
		}
		if skewMS <= 0 {
			skewMS = 1000
		}
		drainCapMS = 7500 // Allows drain to linger up to 7500ms > 5000ms SLA limit!
	default:
		return nil, fmt.Errorf("timedauto: unsupported lease/fencing preset %q", preset)
	}

	effPromoteMin := promoteGuard - skewMS
	if effPromoteMin < 500 {
		effPromoteMin = 500
	}

	ta := &TimedAutomaton{
		Clocks:          []string{"c_hb", "c_lease", "c_standby", "c_drain"},
		InitialLocation: "LeaderServing",
		Locations: []Location{
			{
				Name: "LeaderServing",
				Invariants: []ClockConstraint{
					{Clock: "c_lease", Op: "<=", Bound: leaseTTL},
				},
			},
			{
				Name: "HeartbeatMissedSuspect",
				Invariants: []ClockConstraint{
					{Clock: "c_standby", Op: "<=", Bound: effPromoteMin + 4000},
				},
			},
			{
				Name:   "SplitBrainDualLeader",
				Urgent: true,
			},
			{
				Name: "FencedGraceDrain",
				Invariants: []ClockConstraint{
					{Clock: "c_drain", Op: "<=", Bound: drainCapMS},
				},
			},
			{
				Name:   "DrainSLABreach",
				Urgent: true,
			},
			{
				Name: "StandbyPromotedClean",
			},
		},
		Edges: []Edge{
			// Normal heartbeat renewal before lease expiry
			{
				Source: "LeaderServing",
				Target: "LeaderServing",
				Action: "renew_heartbeat",
				Guards: []ClockConstraint{
					{Clock: "c_hb", Op: ">=", Bound: hbMS},
					{Clock: "c_lease", Op: "<=", Bound: leaseTTL - 500},
				},
				Resets: []string{"c_hb", "c_lease", "c_standby"},
			},
			// Network partition / missed heartbeat enters suspect monitoring
			{
				Source: "LeaderServing",
				Target: "HeartbeatMissedSuspect",
				Action: "suspect_missed_hb",
				Guards: []ClockConstraint{
					{Clock: "c_hb", Op: ">=", Bound: hbMS},
				},
				Resets: []string{"c_standby"},
			},
			// UNSAFE transition: Standby promotes while primary's lease clock c_lease is STILL <= leaseTTL!
			{
				Source: "HeartbeatMissedSuspect",
				Target: "SplitBrainDualLeader",
				Action: "premature_standby_promote",
				Guards: []ClockConstraint{
					{Clock: "c_standby", Op: ">=", Bound: effPromoteMin},
					{Clock: "c_lease", Op: "<=", Bound: leaseTTL},
				},
			},
			// SAFE fenced transition: Standby waits until c_standby >= effPromoteMin AND c_lease > leaseTTL
			{
				Source: "HeartbeatMissedSuspect",
				Target: "FencedGraceDrain",
				Action: "fence_epoch_and_drain",
				Guards: []ClockConstraint{
					{Clock: "c_standby", Op: ">=", Bound: effPromoteMin},
					{Clock: "c_lease", Op: ">", Bound: leaseTTL},
				},
				Resets: []string{"c_drain"},
			},
			// UNSAFE SLA breach: drain exceeds drainSLAUpperMS
			{
				Source: "FencedGraceDrain",
				Target: "DrainSLABreach",
				Action: "drain_sla_timeout",
				Guards: []ClockConstraint{
					{Clock: "c_drain", Op: ">", Bound: drainSLAUpperMS},
				},
			},
			// Clean promotion within SLA window
			{
				Source: "FencedGraceDrain",
				Target: "StandbyPromotedClean",
				Action: "complete_fenced_cutover",
				Guards: []ClockConstraint{
					{Clock: "c_drain", Op: "<=", Bound: drainSLAUpperMS},
				},
			},
		},
	}

	safetySpec := TimedSafetySpec{
		UnsafeLocations:  []string{"SplitBrainDualLeader", "DrainSLABreach"},
		MaxExploredZones: 512,
	}
	res, err := VerifyTimedSafetyWithWitness(ta, safetySpec)
	if err != nil {
		return nil, err
	}

	replayOK := false
	var witnessSteps []LeaseTimedWitnessStep
	if res.UnsafeReachable && len(res.CounterexampleTrace) > 0 {
		if rErr := ReplayConcreteTimedTrace(ta, res.CounterexampleTrace, safetySpec); rErr == nil {
			replayOK = true
		}
		for _, st := range res.CounterexampleTrace {
			witnessSteps = append(witnessSteps, LeaseTimedWitnessStep{
				StepIndex:     st.StepIndex,
				Location:      st.Location,
				DelayMS:       st.Delay,
				DelayRational: st.DelayRational.String(),
				Action:        st.Action,
				NextLocation:  st.NextLocation,
			})
		}
	}

	verdict := "CERTIFIED_SPLIT_BRAIN_FREE"
	gateAllowed := res.Safe && !res.UnsafeReachable
	if res.UnsafeReachable {
		if res.ReachedUnsafeLocation == "DrainSLABreach" {
			verdict = "UNSAFE_SLA_DEADLINE_BREACH"
		} else {
			verdict = "UNSAFE_SPLIT_BRAIN_WITNESS"
		}
	}

	digestIn := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%t|%s",
		name, preset, hbMS, leaseTTL, effPromoteMin, res.ExploredZones, gateAllowed, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &LeaseFencingVerificationReport{
		CertID:                "tma_" + digestHex[:12],
		ProtocolName:          name,
		Preset:                preset,
		HeartbeatIntervalMS:   hbMS,
		LeaderLeaseTTLMS:      leaseTTL,
		EffectivePromoteMinMS: effPromoteMin,
		MaxClockSkewMS:        skewMS,
		ExploredClockZones:    res.ExploredZones,
		ReachableLocations:    res.ReachableLocations,
		ExtrapolationUsed:     string(res.Extrapolation),
		SplitBrainFree:        res.ReachedUnsafeLocation != "SplitBrainDualLeader",
		TraceReplayVerified:   replayOK,
		ReachedUnsafeLocation: res.ReachedUnsafeLocation,
		TotalWitnessMS:        res.TotalTraceDuration,
		WitnessSteps:          witnessSteps,
		Verdict:               verdict,
		GateAllowed:           gateAllowed,
		ProofDigestSHA256:     digestHex,
	}, nil
}
