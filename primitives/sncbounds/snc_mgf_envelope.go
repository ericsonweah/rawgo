package sncbounds

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Stochastic Network Calculus (SNC) MGF Tail Backlog & Delay Certification.
const (
	VerdictCertifiedSNCMGFDelay     = "CERTIFIED_SNC_MGF_DELAY_ENVELOPE"
	VerdictWarnTightThetaCone       = "WARN_TIGHT_THETA_STABILITY_CONE"
	VerdictViolatedSuperServiceBurst = "VIOLATED_SUPER_SERVICE_BURST_OVERFLOW"
)

// SubGaussianFlow defines one multiplexed ingress flow with MGF envelope (sigma_f, rho_f(theta) = lambda_f + 0.5*tau_f^2*theta).
type SubGaussianFlow struct {
	FlowName     string  `json:"flow_name"`
	MeanRate     float64 `json:"mean_rate"`      // req/ms
	BurstStdTau  float64 `json:"burst_std_tau"`  // sub-Gaussian volatility
	InitialBurst float64 `json:"initial_burst"`  // initial token burst sigma_0
}

// SNCSpec configures a Moment-Generating-Function (MGF) arrival/service tail bound evaluation.
type SNCSpec struct {
	LinkName           string            `json:"link_name"`
	Preset             string            `json:"preset"`
	ServiceRateC       float64           `json:"service_rate_c"`
	ServiceJitterTau   float64           `json:"service_jitter_tau"`
	ServiceLatencySig0 float64           `json:"service_latency_sig0"`
	DelayBudgetMS      float64           `json:"delay_budget_ms"`
	BacklogBudgetReqs  float64           `json:"backlog_budget_reqs"`
	TargetViolationEps float64           `json:"target_violation_eps"`
	Flows              []SubGaussianFlow `json:"flows"`
}

// ThetaSweepSample records the MGF effective rate and Chernoff violation bound at candidate theta.
type ThetaSweepSample struct {
	Theta             float64 `json:"theta"`
	EffectiveArrival  float64 `json:"effective_arrival"`
	EffectiveService  float64 `json:"effective_service"`
	DelayViolationEps float64 `json:"delay_violation_eps"`
}

// SNCReport captures the optimal Chernoff-Bochner parameter theta*, stability cone, and non-asymptotic delay/backlog bounds.
type SNCReport struct {
	ProofID                 string             `json:"proof_id"`
	LinkName                string             `json:"link_name"`
	Preset                  string             `json:"preset"`
	FlowsCount              int                `json:"flows_count"`
	AggregateMeanRate       float64            `json:"aggregate_mean_rate"`
	ServiceRateC            float64            `json:"service_rate_c"`
	UtilizationPct          float64            `json:"utilization_pct"`
	StabilityConeThetaMax   float64            `json:"stability_cone_theta_max"`
	OptimalThetaStar        float64            `json:"optimal_theta_star"`
	DelayBudgetMS           float64            `json:"delay_budget_ms"`
	TargetViolationEps      float64            `json:"target_violation_eps"`
	CertifiedDelayBoundEps  float64            `json:"certified_delay_bound_eps"`
	CertifiedBacklogEps     float64            `json:"certified_backlog_eps"`
	StabilityConeNonEmpty   bool               `json:"stability_cone_non_empty"`
	SLABoundSatisfied       bool               `json:"sla_bound_satisfied"`
	MarginScorePct          int                `json:"margin_score_pct"`
	Diagnostic              string             `json:"diagnostic"`
	ThetaSweep              []ThetaSweepSample `json:"theta_sweep"`
	Verdict                 string             `json:"verdict"`
	GateHealthy             bool               `json:"gate_healthy"`
	ProofDigestSHA256       string             `json:"proof_digest_sha256"`
}

// PresetSNCSpec returns deterministic multiplexed ingress MGF regimes for Wave 29.
func PresetSNCSpec(preset, linkName string) SNCSpec {
	name := strings.TrimSpace(linkName)
	if name == "" {
		name = "edge-ingress-snc-mgf-link-v33"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "tight_theta_microburst_cone_warning":
		// 86% mean utilization + heavy microburst volatility: stability cone theta_max > 0 exists,
		// but optimal P(D > 5ms) ~= 0.017 exceeds strict 1e-4 target while remaining < 0.15!
		return SNCSpec{
			LinkName:           name,
			Preset:             p,
			ServiceRateC:       100.0,
			ServiceJitterTau:   6.0,
			ServiceLatencySig0: 30.0,
			DelayBudgetMS:      5.0,
			BacklogBudgetReqs:  350.0,
			TargetViolationEps: 1e-4,
			Flows: []SubGaussianFlow{
				{FlowName: "api-gateway", MeanRate: 29.0, BurstStdTau: 16.0, InitialBurst: 45.0},
				{FlowName: "webhook-fanout", MeanRate: 23.0, BurstStdTau: 17.0, InitialBurst: 50.0},
				{FlowName: "grpc-stream", MeanRate: 19.0, BurstStdTau: 14.0, InitialBurst: 40.0},
				{FlowName: "telemetry-ingest", MeanRate: 15.0, BurstStdTau: 13.0, InitialBurst: 35.0},
			},
		}
	case "super_service_burst_cone_collapse":
		// Aggregate arrival 111 req/ms >= ServiceRateC 100 req/ms: stability cone (0, theta_max) collapses!
		return SNCSpec{
			LinkName:           name,
			Preset:             p,
			ServiceRateC:       100.0,
			ServiceJitterTau:   6.0,
			ServiceLatencySig0: 30.0,
			DelayBudgetMS:      5.0,
			BacklogBudgetReqs:  350.0,
			TargetViolationEps: 1e-4,
			Flows: []SubGaussianFlow{
				{FlowName: "api-gateway", MeanRate: 36.0, BurstStdTau: 17.0, InitialBurst: 50.0},
				{FlowName: "webhook-fanout", MeanRate: 31.0, BurstStdTau: 18.0, InitialBurst: 55.0},
				{FlowName: "grpc-stream", MeanRate: 24.0, BurstStdTau: 15.0, InitialBurst: 42.0},
				{FlowName: "telemetry-ingest", MeanRate: 20.0, BurstStdTau: 14.0, InitialBurst: 38.0},
			},
		}
	default:
		// 58% utilization + well-shaped sub-Gaussian flows: P(D > 5ms) <= ~7.5e-10 << 1e-4!
		return SNCSpec{
			LinkName:           name,
			Preset:             "certified_subgaussian_mgf_sla_envelope",
			ServiceRateC:       100.0,
			ServiceJitterTau:   4.5,
			ServiceLatencySig0: 22.0,
			DelayBudgetMS:      5.0,
			BacklogBudgetReqs:  350.0,
			TargetViolationEps: 1e-4,
			Flows: []SubGaussianFlow{
				{FlowName: "api-gateway", MeanRate: 20.0, BurstStdTau: 14.0, InitialBurst: 30.0},
				{FlowName: "webhook-fanout", MeanRate: 14.0, BurstStdTau: 15.0, InitialBurst: 32.0},
				{FlowName: "grpc-stream", MeanRate: 13.0, BurstStdTau: 12.0, InitialBurst: 24.0},
				{FlowName: "telemetry-ingest", MeanRate: 11.0, BurstStdTau: 11.0, InitialBurst: 22.0},
			},
		}
	}
}

// CertifySNCMGFBounds optimizes the free Chernoff parameter theta in (0, theta_max) over the MGF
// stability cone to certify non-asymptotic tail delay and backlog violation probabilities.
func CertifySNCMGFBounds(spec SNCSpec) (*SNCReport, error) {
	if len(spec.Flows) == 0 {
		return nil, errors.New("sncbounds: Flows must be non-empty")
	}
	if spec.ServiceRateC <= 0 || spec.DelayBudgetMS <= 0 {
		return nil, errors.New("sncbounds: ServiceRateC and DelayBudgetMS must be > 0")
	}

	sumMean := 0.0
	sumVar := spec.ServiceJitterTau * spec.ServiceJitterTau
	sumSig0 := math.Max(0.0, spec.ServiceLatencySig0)
	for _, f := range spec.Flows {
		if f.MeanRate < 0 || f.BurstStdTau < 0 || f.InitialBurst < 0 {
			return nil, errors.New("sncbounds: negative flow parameter")
		}
		sumMean += f.MeanRate
		sumVar += f.BurstStdTau * f.BurstStdTau
		sumSig0 += f.InitialBurst
	}
	if sumVar < 1e-9 {
		sumVar = 1e-6
	}

	targetEps := spec.TargetViolationEps
	if targetEps <= 0 || targetEps >= 1.0 {
		targetEps = 1e-4
	}
	bMax := spec.BacklogBudgetReqs
	if bMax <= 0 {
		bMax = spec.ServiceRateC * spec.DelayBudgetMS * 0.5
	}
	utilPct := 100.0 * sumMean / spec.ServiceRateC

	// Stability cone: rho_A(theta) < rho_S(theta) <=> sumMean + 0.5*sumVar*theta < C
	thetaMax := 2.0 * (spec.ServiceRateC - sumMean) / sumVar
	coneNonEmpty := thetaMax > 1e-6

	evalDelayAndBacklog := func(th float64) (float64, float64, float64, float64) {
		rhoA := sumMean
		for _, f := range spec.Flows {
			rhoA += 0.5 * f.BurstStdTau * f.BurstStdTau * th
		}
		rhoS := spec.ServiceRateC - 0.5*spec.ServiceJitterTau*spec.ServiceJitterTau*th
		drift := rhoS - rhoA
		if drift <= 1e-9 || rhoS <= 1e-9 {
			return 1.0, 1.0, rhoA, math.Max(0.0, rhoS)
		}
		denom := 1.0 - math.Exp(-th*drift)
		if denom <= 1e-12 {
			return 1.0, 1.0, rhoA, rhoS
		}
		logDelay := th*(sumSig0-rhoS*spec.DelayBudgetMS) - math.Log(denom)
		logBack := th*(sumSig0-bMax) - math.Log(denom)
		dEps := 1.0
		if logDelay < 0 {
			dEps = math.Exp(math.Max(logDelay, -300.0))
		}
		bEps := 1.0
		if logBack < 0 {
			bEps = math.Exp(math.Max(logBack, -300.0))
		}
		return math.Min(1.0, dEps), math.Min(1.0, bEps), rhoA, rhoS
	}

	bestTheta := 0.0
	bestDelayEps := 1.0
	bestBackEps := 1.0
	sweep := make([]ThetaSweepSample, 0, 6)

	if coneNonEmpty {
		// Dense 200-point scan + golden-section refinement inside (0.01*thetaMax, 0.99*thetaMax):
		for k := 1; k <= 200; k++ {
			th := thetaMax * float64(k) / 201.0
			dEps, bEps, _, _ := evalDelayAndBacklog(th)
			if dEps < bestDelayEps || bestTheta == 0 {
				bestDelayEps = dEps
				bestBackEps = bEps
				bestTheta = th
			}
		}
		lo := math.Max(1e-6, bestTheta-0.02*thetaMax)
		hi := math.Min(0.999*thetaMax, bestTheta+0.02*thetaMax)
		const gr = 0.61803398875
		for it := 0; it < 40; it++ {
			m1 := hi - gr*(hi-lo)
			m2 := lo + gr*(hi-lo)
			e1, _, _, _ := evalDelayAndBacklog(m1)
			e2, _, _, _ := evalDelayAndBacklog(m2)
			if e1 < e2 {
				hi = m2
			} else {
				lo = m1
			}
		}
		optTh := 0.5 * (lo + hi)
		dOpt, bOpt, _, _ := evalDelayAndBacklog(optTh)
		if dOpt <= bestDelayEps {
			bestTheta = optTh
			bestDelayEps = dOpt
			bestBackEps = bOpt
		}

		for _, frac := range []float64{0.15, 0.35, 0.55, 0.75, 0.90} {
			th := thetaMax * frac
			dE, _, rA, rS := evalDelayAndBacklog(th)
			sweep = append(sweep, ThetaSweepSample{
				Theta:             th,
				EffectiveArrival:  rA,
				EffectiveService:  rS,
				DelayViolationEps: dE,
			})
		}
	} else {
		thetaMax = math.Max(-999.0, thetaMax)
		sweep = append(sweep, ThetaSweepSample{
			Theta:             0.0,
			EffectiveArrival:  sumMean,
			EffectiveService:  spec.ServiceRateC,
			DelayViolationEps: 1.0,
		})
	}

	slaOK := coneNonEmpty && bestDelayEps <= targetEps

	var verdict, diag string
	var gateHealthy bool
	var score int

	if !coneNonEmpty || bestDelayEps >= 0.15 {
		verdict = VerdictViolatedSuperServiceBurst
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("SNC MGF envelope VIOLATED: aggregate arrival %.1f req/ms vs service %.1f req/ms (utilization=%.1f%%, theta_max=%.4f, P(D>%.1fms)=%.4f).",
			sumMean, spec.ServiceRateC, utilPct, thetaMax, spec.DelayBudgetMS, bestDelayEps)
	} else if !slaOK {
		verdict = VerdictWarnTightThetaCone
		gateHealthy = true
		score = 66
		diag = fmt.Sprintf("Stability cone non-empty (theta*=%.4f / %.4f), but microburst tail P(D>%.1fms) <= %.4e exceeds strict target %.1e at %.1f%% utilization.",
			bestTheta, thetaMax, spec.DelayBudgetMS, bestDelayEps, targetEps, utilPct)
	} else {
		verdict = VerdictCertifiedSNCMGFDelay
		gateHealthy = true
		score = 99
		diag = fmt.Sprintf("Certified non-asymptotic SNC MGF bound at optimal Chernoff theta*=%.4f: P(D>%.1fms) <= %.3e <= %.1e and P(B>%.0f) <= %.3e.",
			bestTheta, spec.DelayBudgetMS, bestDelayEps, targetEps, bMax, bestBackEps)
	}

	lName := strings.TrimSpace(spec.LinkName)
	if lName == "" {
		lName = "edge-ingress-snc-mgf-link-v33"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeSNCDigest(lName, preset, verdict, thetaMax, bestTheta, bestDelayEps, bestBackEps)

	return &SNCReport{
		ProofID:                "snc_" + digest[:12],
		LinkName:               lName,
		Preset:                 preset,
		FlowsCount:             len(spec.Flows),
		AggregateMeanRate:      sumMean,
		ServiceRateC:           spec.ServiceRateC,
		UtilizationPct:         utilPct,
		StabilityConeThetaMax:  thetaMax,
		OptimalThetaStar:       bestTheta,
		DelayBudgetMS:          spec.DelayBudgetMS,
		TargetViolationEps:     targetEps,
		CertifiedDelayBoundEps: bestDelayEps,
		CertifiedBacklogEps:    bestBackEps,
		StabilityConeNonEmpty:  coneNonEmpty,
		SLABoundSatisfied:      slaOK,
		MarginScorePct:         score,
		Diagnostic:             diag,
		ThetaSweep:             sweep,
		Verdict:                verdict,
		GateHealthy:            gateHealthy,
		ProofDigestSHA256:      digest,
	}, nil
}

func computeSNCDigest(name, preset, verdict string, thMax, thOpt, dEps, bEps float64) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|thmax=%.6f|thopt=%.6f|deps=%.8e|beps=%.8e",
		name, preset, verdict, thMax, thOpt, dEps, bEps)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
