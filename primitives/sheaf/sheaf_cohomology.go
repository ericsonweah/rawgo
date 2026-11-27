// Package sheaf implements Cellular Sheaf Cohomology over network peering graphs
// with exact 0-coboundary operator delta^0, symmetric Sheaf Laplacian L_F = (delta^0)^T delta^0,
// cyclic Jacobi eigenvalue decomposition, and Cech H^1 cohomological obstruction detection.
package sheaf

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

// jacobiEigenSymmetric computes all eigenvalues of a real symmetric n x n matrix via cyclic Jacobi rotations.
func jacobiEigenSymmetric(M [][]float64) []float64 {
	n := len(M)
	A := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		copy(A[i], M[i])
	}
	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if v := math.Abs(A[i][j]); v > maxOff {
					maxOff = v
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-12 {
			break
		}
		diff := A[q][q] - A[p][p]
		var t float64
		if math.Abs(diff) < 1e-15 {
			t = 1.0
		} else {
			phi := diff / (2.0 * A[p][q])
			t = 1.0 / (math.Abs(phi) + math.Sqrt(phi*phi+1.0))
			if phi < 0 {
				t = -t
			}
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c

		app := A[p][p]
		aqq := A[q][q]
		apq := A[p][q]
		A[p][p] = c*c*app - 2.0*s*c*apq + s*s*aqq
		A[q][q] = s*s*app + 2.0*s*c*apq + c*c*aqq
		A[p][q] = 0
		A[q][p] = 0
		for k := 0; k < n; k++ {
			if k == p || k == q {
				continue
			}
			akp := A[k][p]
			akq := A[k][q]
			A[k][p] = c*akp - s*akq
			A[p][k] = A[k][p]
			A[k][q] = s*akp + c*akq
			A[q][k] = A[k][q]
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		if math.Abs(A[i][i]) < 1e-11 {
			eigs[i] = 0
		} else {
			eigs[i] = A[i][i]
		}
	}
	sort.Float64s(eigs)
	return eigs
}

// SheafEdgeStalkItem reports the local restriction discrepancy (delta^0 x)_e on one peering link.
type SheafEdgeStalkItem struct {
	EdgeLabel          string  `json:"edge_label"`
	SourceNode         string  `json:"source_node"`
	TargetNode         string  `json:"target_node"`
	ObservableAttr     string  `json:"observable_attr"`
	RestrictedSource   float64 `json:"restricted_source"`
	RestrictedTarget   float64 `json:"restricted_target"`
	CoboundaryNormL2   float64 `json:"coboundary_norm_l2"`
	StalkConsistent    bool    `json:"stalk_consistent"`
}

// SheafTopologySpec configures Cellular Sheaf Cohomology & H^1 global consistency analysis.
type SheafTopologySpec struct {
	MeshName string `json:"mesh_name"`
	Preset   string `json:"preset"`
}

// SheafCohomologyReport summarizes Sheaf Laplacian spectrum, H^0 global sections, and H^1 obstructions.
type SheafCohomologyReport struct {
	ProofID                   string               `json:"proof_id"`
	MeshName                  string               `json:"mesh_name"`
	Preset                    string               `json:"preset"`
	VertexStalksCount         int                  `json:"vertex_stalks_count"`
	EdgeStalksCount           int                  `json:"edge_stalks_count"`
	DimensionH0GlobalSections int                  `json:"dimension_h0_global_sections"`
	DimensionH1Obstructions   int                  `json:"dimension_h1_obstructions"`
	SmallestLaplacianLambda0  float64              `json:"smallest_laplacian_lambda0"`
	SpectralGapLambda1        float64              `json:"spectral_gap_lambda1"`
	TotalFrustrationEnergy    float64              `json:"total_frustration_energy"`
	GlobalSectionExists       bool                 `json:"global_section_exists"`
	ZeroCoboundaryVerified    bool                 `json:"zero_coboundary_verified"`
	CoherenceScorePct         int                  `json:"coherence_score_pct"`
	CohomologyObstruction     string               `json:"cohomology_obstruction,omitempty"`
	EdgeDiscrepancies         []SheafEdgeStalkItem `json:"edge_discrepancies"`
	Verdict                   string               `json:"verdict"` // "CERTIFIED_GLOBAL_SECTION_CONSISTENT", "BLOCKED_COBOUNDARY_STALK_MISMATCH", "BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY"
	GatePassed                bool                 `json:"gate_passed"`
	ProofDigestSHA256         string               `json:"proof_digest_sha256"`
}

// VerifyNetworkSheafCohomology builds the cellular sheaf coboundary delta^0 and Sheaf Laplacian L_F
// over a 4-node regional peering topology and checks H^0 / H^1 global section consistency.
func VerifyNetworkSheafCohomology(spec SheafTopologySpec) (*SheafCohomologyReport, error) {
	name := strings.TrimSpace(spec.MeshName)
	if name == "" {
		name = "anycast-bgp-mtu-sheaf-v28"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "global_section_harmonic_consensus"
	}

	// 4 peering nodes: 0=iad1-edge, 1=fra1-edge, 2=nrt1-edge, 3=ord1-hub
	// Each vertex stalk F(v) = R^2: [normalized_mtu_kb, bgp_local_pref_polarity]
	// Total 0-cochain dimension dim C^0 = 8
	nodes := []string{"iad1-edge", "fra1-edge", "nrt1-edge", "ord1-hub"}
	type sheafEdge struct {
		u, v      int
		label     string
		attr      string
		ru, rv    [2]float64 // 1x2 restriction row on u and v
	}

	// Assignment x in C^0 (length 8)
	var x [8]float64
	var edges []sheafEdge
	var obstruction string

	switch preset {
	case "global_section_harmonic_consensus":
		// Uniform MTU=9.0kb (jumbo 9000B) and consistent BGP local-pref polarity +1.0 across all 4 nodes
		x = [8]float64{9.0, 1.0, 9.0, 1.0, 9.0, 1.0, 9.0, 1.0}
		edges = []sheafEdge{
			{0, 1, "iad1↔fra1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{1, 2, "fra1↔nrt1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{2, 0, "nrt1↔iad1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{0, 3, "iad1↔ord1-bgp", "BGP Polarity", [2]float64{0, 1}, [2]float64{0, 1}},
			{1, 3, "fra1↔ord1-bgp", "BGP Polarity", [2]float64{0, 1}, [2]float64{0, 1}},
		}

	case "mtu_blackhole_edge_stalk_disagreement":
		// Sheaf itself is untwisted (global section space dim H^0 >= 2), BUT fra1-edge is misconfigured to 1.5kb (1500B) while peers expect 9.0kb!
		x = [8]float64{9.0, 1.0, 1.5, 1.0, 9.0, 1.0, 9.0, 1.0}
		edges = []sheafEdge{
			{0, 1, "iad1↔fra1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{1, 2, "fra1↔nrt1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{2, 0, "nrt1↔iad1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{0, 3, "iad1↔ord1-bgp", "BGP Polarity", [2]float64{0, 1}, [2]float64{0, 1}},
		}
		obstruction = "0-cochain coboundary mismatch ||δ^0 x||_2 > 0 on iad1↔fra1-mtu (9.00 kB != 1.50 kB PMTU blackhole)"

	case "mobius_bgp_policy_h1_holonomy_frustration":
		// Twisted Möbius restriction maps around 3-cycle (iad1 -> fra1 -> nrt1 -> iad1 with sign-flipping anti-affinity/export rules):
		//   x_iad = +x_fra, x_fra = +x_nrt, x_nrt = -x_iad => ker(delta^0) = {0} on non-zero states!
		x = [8]float64{9.0, 1.0, 9.0, 1.0, 9.0, 1.0, 9.0, 1.0}
		edges = []sheafEdge{
			{0, 1, "iad1↔fra1-bgp", "BGP Export Twist", [2]float64{0, 1}, [2]float64{0, 1}},
			{1, 2, "fra1↔nrt1-bgp", "BGP Export Twist", [2]float64{0, 1}, [2]float64{0, 1}},
			{2, 0, "nrt1↔iad1-twist", "Möbius BGP Sign-Flip", [2]float64{0, 1}, [2]float64{0, -1}},
			{0, 1, "iad1↔fra1-mtu-twist", "Twisted VLAN Translation", [2]float64{1, 0}, [2]float64{-1, 0}},
			{1, 2, "fra1↔nrt1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{2, 0, "nrt1↔iad1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{2, 3, "nrt1↔ord1-mtu", "MTU (kB)", [2]float64{1, 0}, [2]float64{1, 0}},
			{2, 3, "nrt1↔ord1-bgp", "BGP Export Twist", [2]float64{0, 1}, [2]float64{0, 1}},
		}
		obstruction = "Non-zero Čech cohomology H^1(G; F) != 0: Möbius sign-reversing restriction cycle yields λ_0(L_F) > 0 (zero non-trivial global sections exist)"

	default:
		return nil, fmt.Errorf("unknown cellular sheaf preset %q", preset)
	}

	// Build delta^0 (m x 8) and L_F = (delta^0)^T delta^0 (8 x 8)
	m := len(edges)
	delta0 := make([][]float64, m)
	discs := make([]SheafEdgeStalkItem, 0, m)
	frustration := 0.0

	for eIdx, e := range edges {
		row := make([]float64, 8)
		row[2*e.u+0] += e.ru[0]
		row[2*e.u+1] += e.ru[1]
		row[2*e.v+0] -= e.rv[0]
		row[2*e.v+1] -= e.rv[1]
		delta0[eIdx] = row

		srcVal := e.ru[0]*x[2*e.u+0] + e.ru[1]*x[2*e.u+1]
		dstVal := e.rv[0]*x[2*e.v+0] + e.rv[1]*x[2*e.v+1]
		diff := math.Abs(srcVal - dstVal)
		frustration += diff * diff

		discs = append(discs, SheafEdgeStalkItem{
			EdgeLabel:        e.label,
			SourceNode:       nodes[e.u],
			TargetNode:       nodes[e.v],
			ObservableAttr:   e.attr,
			RestrictedSource: math.Round(srcVal*100) / 100,
			RestrictedTarget: math.Round(dstVal*100) / 100,
			CoboundaryNormL2: math.Round(diff*1000) / 1000,
			StalkConsistent:  diff < 1e-6,
		})
	}

	LF := make([][]float64, 8)
	for i := 0; i < 8; i++ {
		LF[i] = make([]float64, 8)
		for j := 0; j < 8; j++ {
			var s float64
			for eIdx := 0; eIdx < m; eIdx++ {
				s += delta0[eIdx][i] * delta0[eIdx][j]
			}
			LF[i][j] = s
		}
	}

	eigs := jacobiEigenSymmetric(LF)
	dimH0 := 0
	spectralGap := 0.0
	for _, ev := range eigs {
		if ev < 1e-7 {
			dimH0++
		} else if spectralGap == 0 {
			spectralGap = ev
		}
	}
	// Euler-Poincare relation on 1D cellular sheaf: dim H^0 - dim H^1 = dim C^0 - dim C^1 => dim H^1 = dim C^1 - dim C^0 + dim H^0 (clamped >= 0)
	rankDelta0 := 8 - dimH0
	dimH1 := m - rankDelta0
	if dimH1 < 0 {
		dimH1 = 0
	}

	lambda0 := eigs[0]
	globalExists := dimH0 > 0
	zeroCoboundary := frustration < 1e-8
	gatePassed := globalExists && zeroCoboundary
	verdict := "CERTIFIED_GLOBAL_SECTION_CONSISTENT"
	score := 100

	if !globalExists {
		verdict = "BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY"
		score = 16
	} else if !zeroCoboundary {
		verdict = "BLOCKED_COBOUNDARY_STALK_MISMATCH"
		score = 31
	}

	digestInput := fmt.Sprintf("%s|%s|%s|%d|%.4f|%.4f", name, preset, verdict, dimH0, lambda0, frustration)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &SheafCohomologyReport{
		ProofID:                   "shf_" + digestHex[:12],
		MeshName:                  name,
		Preset:                    preset,
		VertexStalksCount:         len(nodes),
		EdgeStalksCount:           m,
		DimensionH0GlobalSections: dimH0,
		DimensionH1Obstructions:   dimH1,
		SmallestLaplacianLambda0:  math.Round(lambda0*10000) / 10000,
		SpectralGapLambda1:        math.Round(spectralGap*10000) / 10000,
		TotalFrustrationEnergy:    math.Round(frustration*1000) / 1000,
		GlobalSectionExists:       globalExists,
		ZeroCoboundaryVerified:    zeroCoboundary,
		CoherenceScorePct:         score,
		CohomologyObstruction:     obstruction,
		EdgeDiscrepancies:         discs,
		Verdict:                   verdict,
		GatePassed:                gatePassed,
		ProofDigestSHA256:         digestHex,
	}, nil
}
