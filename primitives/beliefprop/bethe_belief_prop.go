package beliefprop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Factor-Graph Loopy Belief Propagation & Bethe Free-Energy Fault Localization.
const (
	VerdictCertifiedBetheIsolated     = "CERTIFIED_BETHE_CONVERGED_FAULT_ISOLATED"
	VerdictWarnLoopyCycleFrustration  = "WARN_LOOPY_CYCLE_FRUSTRATION_DAMPED"
	VerdictCriticalMultiFaultCascade  = "CRITICAL_MULTI_FAULT_CASCADE_POSTERIOR"
)

// ServiceNodeEvidence defines a binary fault variable X_i in {0, 1} with unary symptom potential [psi(0), psi(1)].
type ServiceNodeEvidence struct {
	ServiceName string  `json:"service_name"`
	HealthyPot  float64 `json:"healthy_pot"` // psi_i(0) > 0
	FaultyPot   float64 `json:"faulty_pot"`  // psi_i(1) > 0
}

// PairwiseFactorPotential defines a binary factor psi_a(x_u, x_v) over [00, 01, 10, 11].
type PairwiseFactorPotential struct {
	FactorLabel string     `json:"factor_label"`
	ServiceU    string     `json:"service_u"`
	ServiceV    string     `json:"service_v"`
	PotTable    [4]float64 `json:"pot_table"` // [u=0,v=0], [u=0,v=1], [u=1,v=0], [u=1,v=1]
}

// FactorGraphSpec configures damped Sum-Product Loopy BP and Bethe Free-Energy diagnostics.
type FactorGraphSpec struct {
	TopologyName string                    `json:"topology_name"`
	Preset       string                    `json:"preset"`
	DampingEta   float64                   `json:"damping_eta"`
	MaxIters     int                       `json:"max_iters"`
	Nodes        []ServiceNodeEvidence     `json:"nodes"`
	Factors      []PairwiseFactorPotential `json:"factors"`
}

// NodeMarginalItem reports Loopy BP posterior P(X_i=1) vs exact brute-force posterior for validation.
type NodeMarginalItem struct {
	ServiceName       string  `json:"service_name"`
	PosteriorFaultProb float64 `json:"posterior_fault_prob"`
	ExactFaultProb    float64 `json:"exact_fault_prob"`
	Classification    string  `json:"classification"` // "ROOT_CAUSE_SUSPECT", "AMBIGUOUS_CYCLE", "CLEARED_HEALTHY"
}

// BeliefPropReport captures posterior fault marginals, Bethe Free Energy F_Bethe, and exact -ln Z comparison.
type BeliefPropReport struct {
	ScanID                  string             `json:"scan_id"`
	TopologyName            string             `json:"topology_name"`
	Preset                  string             `json:"preset"`
	VariablesCount          int                `json:"variables_count"`
	FactorsCount            int                `json:"factors_count"`
	IterationsUsed          int                `json:"iterations_used"`
	MessageResidual         float64            `json:"message_residual"`
	BetheFreeEnergy         float64            `json:"bethe_free_energy"`
	ExactNegLogZ            float64            `json:"exact_neg_log_z"`
	BetheApproximationGap   float64            `json:"bethe_approximation_gap"`
	TopSuspectService       string             `json:"top_suspect_service"`
	TopSuspectProb          float64            `json:"top_suspect_prob"`
	HighProbFaultCount      int                `json:"high_prob_fault_count"`
	MessagePassingConverged bool               `json:"message_passing_converged"`
	ConfidenceScorePct      int                `json:"confidence_score_pct"`
	Diagnostic              string             `json:"diagnostic"`
	Marginals               []NodeMarginalItem `json:"marginals"`
	Verdict                 string             `json:"verdict"`
	GateHealthy             bool               `json:"gate_healthy"`
	ProofDigestSHA256       string             `json:"proof_digest_sha256"`
}

// PresetFactorGraphSpec returns deterministic 5-service cyclic microservice fault factor graphs.
func PresetFactorGraphSpec(preset, topologyName string) FactorGraphSpec {
	name := strings.TrimSpace(topologyName)
	if name == "" {
		name = "mesh-loopy-bp-bethe-v33"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "loopy_frustrated_cycle_ambiguous_marginals":
		// Frustrated 3-cycle with anti-ferromagnetic / conflicting parity telemetry + moderate unary priors:
		// Bethe approximation gap widens and top posterior stays ambiguous in [0.45, 0.74)!
		return FactorGraphSpec{
			TopologyName: name,
			Preset:       p,
			DampingEta:   0.50,
			MaxIters:     60,
			Nodes: []ServiceNodeEvidence{
				{ServiceName: "edge-proxy", HealthyPot: 0.46, FaultyPot: 0.54},
				{ServiceName: "auth-service", HealthyPot: 0.45, FaultyPot: 0.55},
				{ServiceName: "token-cache", HealthyPot: 0.44, FaultyPot: 0.56},
				{ServiceName: "billing-db", HealthyPot: 0.88, FaultyPot: 0.12},
				{ServiceName: "kms-signer", HealthyPot: 0.90, FaultyPot: 0.10},
			},
			Factors: []PairwiseFactorPotential{
				{FactorLabel: "f_edge_auth", ServiceU: "edge-proxy", ServiceV: "auth-service", PotTable: [4]float64{0.30, 2.40, 2.40, 0.30}},
				{FactorLabel: "f_auth_cache", ServiceU: "auth-service", ServiceV: "token-cache", PotTable: [4]float64{0.30, 2.40, 2.40, 0.30}},
				{FactorLabel: "f_cache_edge", ServiceU: "token-cache", ServiceV: "edge-proxy", PotTable: [4]float64{0.30, 2.40, 2.40, 0.30}},
				{FactorLabel: "f_auth_db", ServiceU: "auth-service", ServiceV: "billing-db", PotTable: [4]float64{1.80, 0.50, 1.10, 1.40}},
				{FactorLabel: "f_auth_kms", ServiceU: "auth-service", ServiceV: "kms-signer", PotTable: [4]float64{1.90, 0.40, 1.00, 1.30}},
			},
		}
	case "correlated_multi_node_cascade_outage":
		// Strong fault telemetry + ferromagnetic cascade coupling drives >=3 core services above P(X_i=1) >= 0.80!
		return FactorGraphSpec{
			TopologyName: name,
			Preset:       p,
			DampingEta:   0.65,
			MaxIters:     60,
			Nodes: []ServiceNodeEvidence{
				{ServiceName: "edge-proxy", HealthyPot: 0.25, FaultyPot: 0.75},
				{ServiceName: "auth-service", HealthyPot: 0.12, FaultyPot: 0.88},
				{ServiceName: "token-cache", HealthyPot: 0.10, FaultyPot: 0.90},
				{ServiceName: "billing-db", HealthyPot: 0.11, FaultyPot: 0.89},
				{ServiceName: "kms-signer", HealthyPot: 0.78, FaultyPot: 0.22},
			},
			Factors: []PairwiseFactorPotential{
				{FactorLabel: "f_edge_auth", ServiceU: "edge-proxy", ServiceV: "auth-service", PotTable: [4]float64{2.0, 0.4, 0.5, 2.6}},
				{FactorLabel: "f_auth_cache", ServiceU: "auth-service", ServiceV: "token-cache", PotTable: [4]float64{2.2, 0.3, 0.4, 2.8}},
				{FactorLabel: "f_cache_db", ServiceU: "token-cache", ServiceV: "billing-db", PotTable: [4]float64{2.1, 0.4, 0.4, 2.7}},
				{FactorLabel: "f_edge_db", ServiceU: "edge-proxy", ServiceV: "billing-db", PotTable: [4]float64{1.9, 0.5, 0.5, 2.3}},
				{FactorLabel: "f_auth_kms", ServiceU: "auth-service", ServiceV: "kms-signer", PotTable: [4]float64{1.8, 0.7, 1.2, 1.1}},
			},
		}
	default:
		// Sharp single root-cause isolation on token-cache (P > 0.92) while clearing upstream/sibling nodes (< 0.22):
		return FactorGraphSpec{
			TopologyName: name,
			Preset:       "single_root_cause_isolated_bethe",
			DampingEta:   0.65,
			MaxIters:     60,
			Nodes: []ServiceNodeEvidence{
				{ServiceName: "edge-proxy", HealthyPot: 0.84, FaultyPot: 0.16},
				{ServiceName: "auth-service", HealthyPot: 0.82, FaultyPot: 0.18},
				{ServiceName: "token-cache", HealthyPot: 0.05, FaultyPot: 0.95},
				{ServiceName: "billing-db", HealthyPot: 0.92, FaultyPot: 0.08},
				{ServiceName: "kms-signer", HealthyPot: 0.94, FaultyPot: 0.06},
			},
			Factors: []PairwiseFactorPotential{
				{FactorLabel: "f_edge_auth", ServiceU: "edge-proxy", ServiceV: "auth-service", PotTable: [4]float64{1.8, 0.9, 0.9, 1.4}},
				{FactorLabel: "f_auth_cache", ServiceU: "auth-service", ServiceV: "token-cache", PotTable: [4]float64{1.6, 1.4, 0.6, 1.5}},
				{FactorLabel: "f_edge_cache", ServiceU: "edge-proxy", ServiceV: "token-cache", PotTable: [4]float64{1.6, 1.3, 0.6, 1.4}},
				{FactorLabel: "f_cache_db", ServiceU: "token-cache", ServiceV: "billing-db", PotTable: [4]float64{1.7, 0.7, 1.4, 1.1}},
				{FactorLabel: "f_auth_kms", ServiceU: "auth-service", ServiceV: "kms-signer", PotTable: [4]float64{1.9, 0.6, 0.8, 1.2}},
			},
		}
	}
}

// RunLoopyBeliefPropagation executes damped Sum-Product message passing, computes Bethe variational
// free energy F_Bethe, and cross-checks exact brute-force -ln Z when |V| <= 12.
func RunLoopyBeliefPropagation(spec FactorGraphSpec) (*BeliefPropReport, error) {
	n := len(spec.Nodes)
	if n < 2 || n > 12 {
		return nil, errors.New("beliefprop: Nodes count must be in 2..12")
	}
	idxBySvc := make(map[string]int, n)
	unary := make([][2]float64, n)
	for i, nd := range spec.Nodes {
		s := strings.TrimSpace(nd.ServiceName)
		if s == "" || nd.HealthyPot <= 0 || nd.FaultyPot <= 0 {
			return nil, errors.New("beliefprop: ServiceName required and unary potentials must be > 0")
		}
		if _, dup := idxBySvc[s]; dup {
			return nil, fmt.Errorf("beliefprop: duplicate node %q", s)
		}
		idxBySvc[s] = i
		unary[i] = [2]float64{nd.HealthyPot, nd.FaultyPot}
	}

	type normFactor struct {
		u, v int
		pot  [4]float64
	}
	m := len(spec.Factors)
	if m == 0 {
		return nil, errors.New("beliefprop: at least one factor is required")
	}
	factors := make([]normFactor, m)
	deg := make([]int, n)
	for a, fc := range spec.Factors {
		u, okU := idxBySvc[strings.TrimSpace(fc.ServiceU)]
		v, okV := idxBySvc[strings.TrimSpace(fc.ServiceV)]
		if !okU || !okV || u == v {
			return nil, fmt.Errorf("beliefprop: invalid factor endpoints (%q, %q)", fc.ServiceU, fc.ServiceV)
		}
		for _, p := range fc.PotTable {
			if p <= 0 {
				return nil, errors.New("beliefprop: factor potentials must be strictly positive")
			}
		}
		factors[a] = normFactor{u: u, v: v, pot: fc.PotTable}
		deg[u]++
		deg[v]++
	}

	eta := spec.DampingEta
	if eta <= 0 || eta > 1.0 {
		eta = 0.60
	}
	maxIters := spec.MaxIters
	if maxIters < 5 || maxIters > 200 {
		maxIters = 60
	}

	// Messages: msgFtoU[a] is m_{a -> u}(x_u), msgFtoV[a] is m_{a -> v}(x_v)
	msgFtoU := make([][2]float64, m)
	msgFtoV := make([][2]float64, m)
	msgUtoF := make([][2]float64, m)
	msgVtoF := make([][2]float64, m)
	for a := 0; a < m; a++ {
		msgFtoU[a] = [2]float64{0.5, 0.5}
		msgFtoV[a] = [2]float64{0.5, 0.5}
	}

	residual := 1.0
	itersUsed := 0
	converged := false

	for it := 1; it <= maxIters; it++ {
		itersUsed = it
		// 1. Variable-to-factor messages:
		for a, fc := range factors {
			muU := unary[fc.u]
			muV := unary[fc.v]
			for b, fb := range factors {
				if b == a {
					continue
				}
				if fb.u == fc.u {
					muU[0] *= msgFtoU[b][0]
					muU[1] *= msgFtoU[b][1]
				} else if fb.v == fc.u {
					muU[0] *= msgFtoV[b][0]
					muU[1] *= msgFtoV[b][1]
				}
				if fb.u == fc.v {
					muV[0] *= msgFtoU[b][0]
					muV[1] *= msgFtoU[b][1]
				} else if fb.v == fc.v {
					muV[0] *= msgFtoV[b][0]
					muV[1] *= msgFtoV[b][1]
				}
			}
			msgUtoF[a] = norm2(muU)
			msgVtoF[a] = norm2(muV)
		}

		// 2. Factor-to-variable messages with damping:
		maxDiff := 0.0
		for a, fc := range factors {
			var rawToU, rawToV [2]float64
			// rawToU[xu] = sum_{xv} pot[2*xu + xv] * msgVtoF[a][xv]
			rawToU[0] = fc.pot[0]*msgVtoF[a][0] + fc.pot[1]*msgVtoF[a][1]
			rawToU[1] = fc.pot[2]*msgVtoF[a][0] + fc.pot[3]*msgVtoF[a][1]
			rawToU = norm2(rawToU)

			rawToV[0] = fc.pot[0]*msgUtoF[a][0] + fc.pot[2]*msgUtoF[a][1]
			rawToV[1] = fc.pot[1]*msgUtoF[a][0] + fc.pot[3]*msgUtoF[a][1]
			rawToV = norm2(rawToV)

			newU := norm2([2]float64{
				(1.0-eta)*msgFtoU[a][0] + eta*rawToU[0],
				(1.0-eta)*msgFtoU[a][1] + eta*rawToU[1],
			})
			newV := norm2([2]float64{
				(1.0-eta)*msgFtoV[a][0] + eta*rawToV[0],
				(1.0-eta)*msgFtoV[a][1] + eta*rawToV[1],
			})

			d := math.Abs(newU[1]-msgFtoU[a][1]) + math.Abs(newV[1]-msgFtoV[a][1])
			if d > maxDiff {
				maxDiff = d
			}
			msgFtoU[a] = newU
			msgFtoV[a] = newV
		}
		residual = maxDiff
		if residual < 1e-8 {
			converged = true
			break
		}
	}

	// Single-node beliefs b_i(x_i)
	beliefNode := make([][2]float64, n)
	for i := 0; i < n; i++ {
		b := unary[i]
		for a, fc := range factors {
			if fc.u == i {
				b[0] *= msgFtoU[a][0]
				b[1] *= msgFtoU[a][1]
			} else if fc.v == i {
				b[0] *= msgFtoV[a][0]
				b[1] *= msgFtoV[a][1]
			}
		}
		beliefNode[i] = norm2(b)
	}

	// Bethe Free Energy F_Bethe = U_Bethe - H_Bethe (with unary potentials folded into node energy):
	fBethe := 0.0
	for a, fc := range factors {
		var ba [4]float64
		sumBa := 0.0
		for xu := 0; xu < 2; xu++ {
			for xv := 0; xv < 2; xv++ {
				idx := 2*xu + xv
				val := fc.pot[idx] * msgUtoF[a][xu] * msgVtoF[a][xv]
				ba[idx] = val
				sumBa += val
			}
		}
		for idx := 0; idx < 4; idx++ {
			p := ba[idx] / sumBa
			if p > 1e-15 {
				fBethe += p * math.Log(p/fc.pot[idx])
			}
		}
	}
	for i := 0; i < n; i++ {
		for x := 0; x < 2; x++ {
			p := beliefNode[i][x]
			if p > 1e-15 {
				fBethe -= p * math.Log(unary[i][x])
				fBethe -= float64(deg[i]-1) * p * math.Log(p)
			}
		}
	}

	// Exact partition function Z & exact marginals over 2^n states:
	exactZ := 0.0
	exactOne := make([]float64, n)
	totalStates := 1 << n
	for mask := 0; mask < totalStates; mask++ {
		w := 1.0
		for i := 0; i < n; i++ {
			xi := (mask >> i) & 1
			w *= unary[i][xi]
		}
		for _, fc := range factors {
			xu := (mask >> fc.u) & 1
			xv := (mask >> fc.v) & 1
			w *= fc.pot[2*xu+xv]
		}
		exactZ += w
		for i := 0; i < n; i++ {
			if ((mask >> i) & 1) == 1 {
				exactOne[i] += w
			}
		}
	}
	negLogZ := -math.Log(math.Max(exactZ, 1e-300))
	betheGap := math.Abs(fBethe - negLogZ)

	marginals := make([]NodeMarginalItem, n)
	highFaultCnt := 0
	for i, nd := range spec.Nodes {
		bpP := beliefNode[i][1]
		exP := exactOne[i] / math.Max(exactZ, 1e-300)
		cls := "CLEARED_HEALTHY"
		if bpP >= 0.75 {
			cls = "ROOT_CAUSE_SUSPECT"
			highFaultCnt++
		} else if bpP >= 0.38 {
			cls = "AMBIGUOUS_CYCLE"
		}
		marginals[i] = NodeMarginalItem{
			ServiceName:        nd.ServiceName,
			PosteriorFaultProb: bpP,
			ExactFaultProb:     exP,
			Classification:     cls,
		}
	}
	sort.SliceStable(marginals, func(i, j int) bool {
		return marginals[i].PosteriorFaultProb > marginals[j].PosteriorFaultProb
	})

	topSvc := marginals[0].ServiceName
	topProb := marginals[0].PosteriorFaultProb

	var verdict, diag string
	var gateHealthy bool
	var score int

	if highFaultCnt >= 3 {
		verdict = VerdictCriticalMultiFaultCascade
		gateHealthy = false
		score = 0
		diag = fmt.Sprintf("CRITICAL multi-service fault cascade: %d/%d services exceed P(fault)>=0.75 (lead %s=%.3f, F_Bethe=%.3f, gap=%.4f).",
			highFaultCnt, n, topSvc, topProb, fBethe, betheGap)
	} else if topProb < 0.78 || betheGap > 0.12 {
		verdict = VerdictWarnLoopyCycleFrustration
		gateHealthy = true
		score = 65
		diag = fmt.Sprintf("Frustrated cyclic factor graph damped (%d iters): ambiguous top posterior %s=%.3f and Bethe variational gap |F_Bethe+lnZ|=%.4f.",
			itersUsed, topSvc, topProb, betheGap)
	} else {
		verdict = VerdictCertifiedBetheIsolated
		gateHealthy = true
		score = 96
		diag = fmt.Sprintf("Certified Loopy BP root-cause isolation in %d iterations: %s P(fault)=%.3f (exact=%.3f, F_Bethe=%.3f, Bethe gap=%.4f).",
			itersUsed, topSvc, topProb, marginals[0].ExactFaultProb, fBethe, betheGap)
	}

	tName := strings.TrimSpace(spec.TopologyName)
	if tName == "" {
		tName = "mesh-loopy-bp-bethe-v33"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeBPDigest(tName, preset, verdict, fBethe, negLogZ, marginals)

	return &BeliefPropReport{
		ScanID:                  "bp_" + digest[:12],
		TopologyName:            tName,
		Preset:                  preset,
		VariablesCount:          n,
		FactorsCount:            m,
		IterationsUsed:          itersUsed,
		MessageResidual:         residual,
		BetheFreeEnergy:         fBethe,
		ExactNegLogZ:            negLogZ,
		BetheApproximationGap:   betheGap,
		TopSuspectService:       topSvc,
		TopSuspectProb:          topProb,
		HighProbFaultCount:      highFaultCnt,
		MessagePassingConverged: converged,
		ConfidenceScorePct:      score,
		Diagnostic:              diag,
		Marginals:               marginals,
		Verdict:                 verdict,
		GateHealthy:             gateHealthy,
		ProofDigestSHA256:       digest,
	}, nil
}

func norm2(v [2]float64) [2]float64 {
	s := v[0] + v[1]
	if s <= 1e-30 {
		return [2]float64{0.5, 0.5}
	}
	return [2]float64{v[0] / s, v[1] / s}
}

func computeBPDigest(name, preset, verdict string, fb, nlz float64, marginals []NodeMarginalItem) string {
	parts := make([]string, 0, len(marginals)+2)
	parts = append(parts, fmt.Sprintf("name=%s|preset=%s|verdict=%s|fb=%.6f|nlz=%.6f", name, preset, verdict, fb, nlz))
	for _, mg := range marginals {
		parts = append(parts, fmt.Sprintf("%s:bp=%.6f:ex=%.6f", mg.ServiceName, mg.PosteriorFaultProb, mg.ExactFaultProb))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
