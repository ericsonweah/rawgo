package pagerank

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// DirectedCallEdge represents weighted RPC traffic from FromService -> ToService.
type DirectedCallEdge struct {
	FromService string  `json:"from_service"`
	ToService   string  `json:"to_service"`
	WeightRPS   float64 `json:"weight_rps"`
}

// PageRankSpec configures Brin-Page power iteration & Perron-Frobenius spectral damping centrality analysis.
type PageRankSpec struct {
	MeshName             string             `json:"mesh_name"`
	Preset               string             `json:"preset"`
	Services             []string           `json:"services"`
	Edges                []DirectedCallEdge `json:"edges"`
	DampingAlpha         float64            `json:"damping_alpha"`
	Personalization      []float64          `json:"personalization,omitempty"`
	MaxNodeCentralityCap float64            `json:"max_node_centrality_cap"`
	Tolerance            float64            `json:"tolerance"`
	MaxIterations        int                `json:"max_iterations"`
}

// NodeCentralityItem reports stationary PageRank mass and structural degree metadata for one service.
type NodeCentralityItem struct {
	RankOrder            int     `json:"rank_order"`
	ServiceName          string  `json:"service_name"`
	StationaryMass       float64 `json:"stationary_mass"`
	StationaryPct        float64 `json:"stationary_pct"`
	OutDegreeEdges       int     `json:"out_degree_edges"`
	InDegreeEdges        int     `json:"in_degree_edges"`
	IsDanglingSink       bool    `json:"is_dangling_sink"`
	ClampedCentralityPct int     `json:"clamped_centrality_pct"`
}

// PageRankReport captures Perron-Frobenius stationary & spectral damping audit certificates.
type PageRankReport struct {
	ProofID                       string               `json:"proof_id"`
	MeshName                      string               `json:"mesh_name"`
	Preset                        string               `json:"preset"`
	ServicesCount                 int                  `json:"services_count"`
	EdgesCount                    int                  `json:"edges_count"`
	DanglingSinksCount            int                  `json:"dangling_sinks_count"`
	PowerIterationsRun            int                  `json:"power_iterations_run"`
	DampingAlpha                  float64              `json:"damping_alpha"`
	SubdominantEigenMag           float64              `json:"subdominant_eigen_mag"`
	SpectralGap                   float64              `json:"spectral_gap"`
	ObservedContractionRatio      float64              `json:"observed_contraction_ratio"`
	StationaryL1Residual          float64              `json:"stationary_l1_residual"`
	APosterioriL1ErrorBound       float64              `json:"a_posteriori_l1_error_bound"`
	DominantHubService            string               `json:"dominant_hub_service"`
	MaxNodeCentrality             float64              `json:"max_node_centrality"`
	MaxNodeCentralityCap          float64              `json:"max_node_centrality_cap"`
	HerfindahlIndex               float64              `json:"herfindahl_index"`
	EffectiveNodesSpread          float64              `json:"effective_nodes_spread"`
	ShannonEntropyBits            float64              `json:"shannon_entropy_bits"`
	CentralityCapUtilizationPct   float64              `json:"centrality_cap_utilization_pct"`
	ClampedCentralityRingPct      int                  `json:"clamped_centrality_ring_pct"`
	StochasticConservationOK      bool                 `json:"stochastic_conservation_ok"`
	BanachContractionVerified     bool                 `json:"banach_contraction_verified"`
	StationaryFixedPointVerified  bool                 `json:"stationary_fixed_point_verified"`
	AssuranceScorePct             int                  `json:"assurance_score_pct"`
	Diagnostic                    string               `json:"diagnostic"`
	NodeCentralities              []NodeCentralityItem `json:"node_centralities"`
	Verdict                       string               `json:"verdict"`
	GateCentralitySafe            bool                 `json:"gate_centrality_safe"`
	ProofDigestSHA256             string               `json:"proof_digest_sha256"`
}

// PresetPageRankSpec returns deterministic service-mesh PageRank centrality presets.
func PresetPageRankSpec(preset, meshName string) PageRankSpec {
	name := strings.TrimSpace(meshName)
	if name == "" {
		name = "pagerank-mesh-centrality-v47"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_pagerank_spectral_balanced"
	}

	services := []string{
		"edge_ingress_gw",
		"api_graphql_router",
		"authn_session_svc",
		"catalog_search_svc",
		"checkout_saga_svc",
		"ledger_commit_svc",
		"immutable_audit_sink", // dangling sink (outdeg=0) repaired via v^T teleportation
	}

	switch p {
	case "concentrated_hub_damping_graze_warn":
		// High damping alpha=0.90 + heavy fan-in onto authn_session_svc places max centrality near [86%..98%] of 0.34 cap.
		return PageRankSpec{
			MeshName:     name,
			Preset:       p,
			Services:     services,
			DampingAlpha: 0.90,
			Edges: []DirectedCallEdge{
				{FromService: "edge_ingress_gw", ToService: "api_graphql_router", WeightRPS: 55},
				{FromService: "edge_ingress_gw", ToService: "authn_session_svc", WeightRPS: 45},
				{FromService: "api_graphql_router", ToService: "authn_session_svc", WeightRPS: 50},
				{FromService: "api_graphql_router", ToService: "catalog_search_svc", WeightRPS: 30},
				{FromService: "api_graphql_router", ToService: "checkout_saga_svc", WeightRPS: 20},
				{FromService: "catalog_search_svc", ToService: "authn_session_svc", WeightRPS: 40},
				{FromService: "catalog_search_svc", ToService: "edge_ingress_gw", WeightRPS: 20},
				{FromService: "checkout_saga_svc", ToService: "authn_session_svc", WeightRPS: 45},
				{FromService: "checkout_saga_svc", ToService: "ledger_commit_svc", WeightRPS: 35},
				{FromService: "ledger_commit_svc", ToService: "authn_session_svc", WeightRPS: 30},
				{FromService: "ledger_commit_svc", ToService: "immutable_audit_sink", WeightRPS: 20},
				{FromService: "authn_session_svc", ToService: "api_graphql_router", WeightRPS: 40},
				{FromService: "authn_session_svc", ToService: "catalog_search_svc", WeightRPS: 30},
				{FromService: "authn_session_svc", ToService: "checkout_saga_svc", WeightRPS: 30},
			},
			MaxNodeCentralityCap: 0.34,
			Tolerance:            1e-12,
			MaxIterations:        400,
		}

	case "single_point_chokepoint_breach":
		// Extreme star topology funneling all downstream & retry edges into ledger_commit_svc (stationary mass > 0.42 > 0.29 cap).
		return PageRankSpec{
			MeshName:     name,
			Preset:       p,
			Services:     services,
			DampingAlpha: 0.88,
			Edges: []DirectedCallEdge{
				{FromService: "edge_ingress_gw", ToService: "ledger_commit_svc", WeightRPS: 90},
				{FromService: "edge_ingress_gw", ToService: "api_graphql_router", WeightRPS: 10},
				{FromService: "api_graphql_router", ToService: "ledger_commit_svc", WeightRPS: 85},
				{FromService: "authn_session_svc", ToService: "ledger_commit_svc", WeightRPS: 95},
				{FromService: "catalog_search_svc", ToService: "ledger_commit_svc", WeightRPS: 90},
				{FromService: "checkout_saga_svc", ToService: "ledger_commit_svc", WeightRPS: 95},
				{FromService: "ledger_commit_svc", ToService: "ledger_commit_svc", WeightRPS: 70},
				{FromService: "ledger_commit_svc", ToService: "immutable_audit_sink", WeightRPS: 30},
			},
			MaxNodeCentralityCap: 0.29,
			Tolerance:            1e-12,
			MaxIterations:        400,
		}

	default:
		return PageRankSpec{
			MeshName:     name,
			Preset:       "certified_pagerank_spectral_balanced",
			Services:     services,
			DampingAlpha: 0.85,
			Edges: []DirectedCallEdge{
				{FromService: "edge_ingress_gw", ToService: "api_graphql_router", WeightRPS: 50},
				{FromService: "edge_ingress_gw", ToService: "authn_session_svc", WeightRPS: 30},
				{FromService: "edge_ingress_gw", ToService: "catalog_search_svc", WeightRPS: 20},
				{FromService: "api_graphql_router", ToService: "catalog_search_svc", WeightRPS: 40},
				{FromService: "api_graphql_router", ToService: "checkout_saga_svc", WeightRPS: 35},
				{FromService: "api_graphql_router", ToService: "authn_session_svc", WeightRPS: 25},
				{FromService: "authn_session_svc", ToService: "edge_ingress_gw", WeightRPS: 35},
				{FromService: "authn_session_svc", ToService: "api_graphql_router", WeightRPS: 35},
				{FromService: "authn_session_svc", ToService: "immutable_audit_sink", WeightRPS: 30},
				{FromService: "catalog_search_svc", ToService: "edge_ingress_gw", WeightRPS: 45},
				{FromService: "catalog_search_svc", ToService: "checkout_saga_svc", WeightRPS: 35},
				{FromService: "catalog_search_svc", ToService: "ledger_commit_svc", WeightRPS: 20},
				{FromService: "checkout_saga_svc", ToService: "ledger_commit_svc", WeightRPS: 50},
				{FromService: "checkout_saga_svc", ToService: "immutable_audit_sink", WeightRPS: 25},
				{FromService: "checkout_saga_svc", ToService: "edge_ingress_gw", WeightRPS: 25},
				{FromService: "ledger_commit_svc", ToService: "immutable_audit_sink", WeightRPS: 45},
				{FromService: "ledger_commit_svc", ToService: "authn_session_svc", WeightRPS: 30},
				{FromService: "ledger_commit_svc", ToService: "catalog_search_svc", WeightRPS: 25},
			},
			MaxNodeCentralityCap: 0.28,
			Tolerance:            1e-12,
			MaxIterations:        300,
		}
	}
}

// AuditPageRankCentrality computes stationary PageRank centrality and Perron-Frobenius spectral damping certificates.
func AuditPageRankCentrality(spec PageRankSpec) (*PageRankReport, error) {
	n := len(spec.Services)
	if n < 2 {
		return nil, errors.New("pagerank: at least 2 services are required")
	}
	alpha := spec.DampingAlpha
	if alpha <= 0 || alpha >= 1.0 {
		return nil, fmt.Errorf("pagerank: damping_alpha must be in (0, 1), got %v", alpha)
	}
	tol := spec.Tolerance
	if tol <= 0 {
		tol = 1e-12
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 300
	}
	capMass := spec.MaxNodeCentralityCap
	if capMass <= 0 {
		capMass = 0.30
	}
	name := strings.TrimSpace(spec.MeshName)
	if name == "" {
		name = "pagerank-mesh-centrality-v47"
	}

	idxByName := make(map[string]int, n)
	for i, s := range spec.Services {
		clean := strings.TrimSpace(s)
		if clean == "" {
			return nil, errors.New("pagerank: empty service name")
		}
		if _, dup := idxByName[clean]; dup {
			return nil, fmt.Errorf("pagerank: duplicate service %q", clean)
		}
		idxByName[clean] = i
	}

	v := make([]float64, n)
	if len(spec.Personalization) == n {
		sumV := 0.0
		for i, pv := range spec.Personalization {
			if pv <= 0 {
				return nil, errors.New("pagerank: personalization entries must be strictly positive")
			}
			v[i] = pv
			sumV += pv
		}
		for i := range v {
			v[i] /= sumV
		}
	} else {
		for i := range v {
			v[i] = 1.0 / float64(n)
		}
	}

	rawW := make([]float64, n*n)
	outSum := make([]float64, n)
	outDeg := make([]int, n)
	inDeg := make([]int, n)
	for _, e := range spec.Edges {
		u, okU := idxByName[strings.TrimSpace(e.FromService)]
		w, okW := idxByName[strings.TrimSpace(e.ToService)]
		if !okU || !okW {
			return nil, fmt.Errorf("pagerank: unknown endpoint in edge %s -> %s", e.FromService, e.ToService)
		}
		if e.WeightRPS < 0 {
			return nil, fmt.Errorf("pagerank: negative edge weight %v", e.WeightRPS)
		}
		if e.WeightRPS == 0 {
			continue
		}
		if rawW[u*n+w] == 0 {
			outDeg[u]++
			inDeg[w]++
		}
		rawW[u*n+w] += e.WeightRPS
		outSum[u] += e.WeightRPS
	}

	transP := make([]float64, n*n)
	isDangling := make([]bool, n)
	danglingCnt := 0
	for i := 0; i < n; i++ {
		if outSum[i] <= 0 {
			isDangling[i] = true
			danglingCnt++
		} else {
			for j := 0; j < n; j++ {
				transP[i*n+j] = rawW[i*n+j] / outSum[i]
			}
		}
	}

	// Apply Google operator y = x * G
	applyGoogle := func(x, y []float64) {
		dangMass := 0.0
		sumX := 0.0
		for i := 0; i < n; i++ {
			sumX += x[i]
			if isDangling[i] {
				dangMass += x[i]
			}
		}
		teleScale := alpha*dangMass + (1.0-alpha)*sumX
		for j := 0; j < n; j++ {
			y[j] = teleScale * v[j]
		}
		for i := 0; i < n; i++ {
			if isDangling[i] || x[i] == 0 {
				continue
			}
			ax := alpha * x[i]
			row := transP[i*n : (i+1)*n]
			for j := 0; j < n; j++ {
				y[j] += ax * row[j]
			}
		}
	}

	pi := make([]float64, n)
	copy(pi, v)
	nextPi := make([]float64, n)
	prevDiff := 0.0
	maxContraction := 0.0
	banachOK := true
	iters := 0
	lastDiff := 0.0

	for it := 1; it <= maxIter; it++ {
		applyGoogle(pi, nextPi)
		diff := 0.0
		for j := 0; j < n; j++ {
			diff += math.Abs(nextPi[j] - pi[j])
		}
		if prevDiff > 1e-13 {
			ratio := diff / prevDiff
			if ratio > maxContraction {
				maxContraction = ratio
			}
			if ratio > alpha+1e-7 {
				banachOK = false
			}
		}
		copy(pi, nextPi)
		iters = it
		lastDiff = diff
		prevDiff = diff
		if diff <= tol && (alpha/(1.0-alpha))*diff <= 10.0*tol {
			break
		}
	}

	// Stationary fixed-point audit
	applyGoogle(pi, nextPi)
	statRes := 0.0
	massSum := 0.0
	minPos := math.Inf(1)
	for j := 0; j < n; j++ {
		statRes += math.Abs(nextPi[j] - pi[j])
		massSum += pi[j]
		if pi[j] < minPos {
			minPos = pi[j]
		}
	}
	minExpected := (1.0 - alpha) * v[0]
	for _, vj := range v {
		if (1.0-alpha)*vj < minExpected {
			minExpected = (1.0 - alpha) * vj
		}
	}
	stochOK := math.Abs(massSum-1.0) <= 1e-11 && minPos >= minExpected-1e-11
	fixedOK := statRes <= 1e-10
	aPostBound := (alpha / (1.0 - alpha)) * lastDiff

	// Deflated power iteration on zero-sum invariant subspace {u : sum(u) = 0} to estimate |lambda_2(G)| <= alpha
	uVec := make([]float64, n)
	for j := 0; j < n; j++ {
		if j%2 == 0 {
			uVec[j] = 1.0
		} else {
			uVec[j] = -1.0
		}
	}
	meanU := 0.0
	for _, val := range uVec {
		meanU += val
	}
	meanU /= float64(n)
	normU := 0.0
	for j := range uVec {
		uVec[j] -= meanU
		normU += math.Abs(uVec[j])
	}
	for j := range uVec {
		uVec[j] /= normU
	}

	subEigen := 0.0
	uNext := make([]float64, n)
	for step := 0; step < 45; step++ {
		applyGoogle(uVec, uNext)
		mU := 0.0
		for _, val := range uNext {
			mU += val
		}
		mU /= float64(n)
		l1 := 0.0
		for j := range uNext {
			uNext[j] -= mU
			l1 += math.Abs(uNext[j])
		}
		subEigen = l1
		if l1 <= 1e-14 {
			subEigen = 0
			break
		}
		for j := range uVec {
			uVec[j] = uNext[j] / l1
		}
	}
	if subEigen > alpha {
		subEigen = alpha
	}
	spectralGap := 1.0 - subEigen

	hhi := 0.0
	entropy := 0.0
	maxMass := -1.0
	domHub := spec.Services[0]
	for i, pMass := range pi {
		hhi += pMass * pMass
		if pMass > 0 {
			entropy -= pMass * math.Log2(pMass)
		}
		if pMass > maxMass {
			maxMass = pMass
			domHub = spec.Services[i]
		}
	}
	effNodes := 1.0 / math.Max(1e-12, hhi)

	items := make([]NodeCentralityItem, n)
	for i := 0; i < n; i++ {
		barPct := int(math.Round((pi[i] / capMass) * 100.0))
		if barPct < 0 {
			barPct = 0
		}
		if barPct > 100 {
			barPct = 100
		}
		items[i] = NodeCentralityItem{
			ServiceName:          spec.Services[i],
			StationaryMass:       pi[i],
			StationaryPct:        pi[i] * 100.0,
			OutDegreeEdges:       outDeg[i],
			InDegreeEdges:        inDeg[i],
			IsDanglingSink:       isDangling[i],
			ClampedCentralityPct: barPct,
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if math.Abs(items[i].StationaryMass-items[j].StationaryMass) > 1e-15 {
			return items[i].StationaryMass > items[j].StationaryMass
		}
		return items[i].ServiceName < items[j].ServiceName
	})
	for i := range items {
		items[i].RankOrder = i + 1
	}

	utilPct := (maxMass / capMass) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_PAGERANK_SPECTRAL_BALANCED"
	gateSafe := true
	score := 98
	var diag string

	switch {
	case !stochOK || !fixedOK || maxMass > capMass+1e-9:
		verdict = "VIOLATED_SINGLE_POINT_CENTRALITY_BREACH"
		gateSafe = false
		score = 27
		diag = fmt.Sprintf("Chokepoint hub %s concentrates %.1f%% PageRank mass (> %.1f%% blast-radius cap) on %s.",
			domHub, maxMass*100.0, capMass*100.0, name)
	case utilPct >= 85.0:
		verdict = "WARN_HUB_CENTRALITY_CONCENTRATED"
		gateSafe = true
		score = 83
		diag = fmt.Sprintf("Hub %s grazes centrality cap (%.1f%% of %.1f%% cap, gap=%.3f, %d sweeps) on %s.",
			domHub, maxMass*100.0, capMass*100.0, spectralGap, iters, name)
	default:
		diag = fmt.Sprintf("Perron-Frobenius stationary distribution certified on %s: max hub %s=%.1f%% (<= %.1f%%), spectral gap=%.3f, %d dangling sinks repaired.",
			name, domHub, maxMass*100.0, capMass*100.0, spectralGap, danglingCnt)
	}

	rep := &PageRankReport{
		MeshName:                     name,
		Preset:                       spec.Preset,
		ServicesCount:                n,
		EdgesCount:                   len(spec.Edges),
		DanglingSinksCount:           danglingCnt,
		PowerIterationsRun:           iters,
		DampingAlpha:                 alpha,
		SubdominantEigenMag:          subEigen,
		SpectralGap:                  spectralGap,
		ObservedContractionRatio:     maxContraction,
		StationaryL1Residual:         statRes,
		APosterioriL1ErrorBound:      aPostBound,
		DominantHubService:           domHub,
		MaxNodeCentrality:            maxMass,
		MaxNodeCentralityCap:         capMass,
		HerfindahlIndex:              hhi,
		EffectiveNodesSpread:         effNodes,
		ShannonEntropyBits:           entropy,
		CentralityCapUtilizationPct:  utilPct,
		ClampedCentralityRingPct:     ringPct,
		StochasticConservationOK:     stochOK,
		BanachContractionVerified:    banachOK,
		StationaryFixedPointVerified: fixedOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		NodeCentralities:             items,
		Verdict:                      verdict,
		GateCentralitySafe:           gateSafe,
	}
	rep.ProofDigestSHA256 = computePageRankDigest(rep)
	rep.ProofID = "prk_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computePageRankDigest(r *PageRankReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "mesh=%s|preset=%s|verdict=%s|alpha=%.6f|iters=%d|max=%.10f|gap=%.8f|hhi=%.10f|",
		r.MeshName, r.Preset, r.Verdict, r.DampingAlpha, r.PowerIterationsRun, r.MaxNodeCentrality, r.SpectralGap, r.HerfindahlIndex)
	for _, it := range r.NodeCentralities {
		fmt.Fprintf(&b, "%s:%.10f|", it.ServiceName, it.StationaryMass)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
