// Package convexhull implements Barber-Dobkin-Huhdanpaa 3D Quickhull with
// horizon-ridge polytope expansion, Euler characteristic V - E + F = 2 verification,
// exact volume/surface-area integration, and signed halfspace support-margin evaluation
// to detect correlated multi-metric telemetry excursions missed by 1D marginal thresholds.
package convexhull

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Point3D represents one 3D operating-regime telemetry vector (e.g., CPU%, P99ms, IOPSk).
type Point3D struct {
	Label string     `json:"label"`
	Coord [3]float64 `json:"coord"`
}

// ConvexHullSpec configures a 3D Quickhull performance-envelope analysis.
type ConvexHullSpec struct {
	EnvelopeName   string    `json:"envelope_name"`
	Preset         string    `json:"preset"`
	AxisNames      [3]string `json:"axis_names"`
	SkinMarginWarn float64   `json:"skin_margin_warn"`
	BaselineCloud  []Point3D `json:"baseline_cloud"`
	LiveProbes     []Point3D `json:"live_probes"`
}

// HullFacetItem summarizes one outward-oriented triangular facet {x : <Normal, x> <= Offset}.
type HullFacetItem struct {
	FacetIndex   int        `json:"facet_index"`
	VertexLabels [3]string  `json:"vertex_labels"`
	UnitNormal   [3]float64 `json:"unit_normal"`
	OffsetB      float64    `json:"offset_b"`
	Area         float64    `json:"area"`
}

// ProbeMarginAudit records one live telemetry window's signed Euclidean distance to the hull boundary.
type ProbeMarginAudit struct {
	ProbeLabel        string     `json:"probe_label"`
	Coord             [3]float64 `json:"coord"`
	SignedFacetMargin float64    `json:"signed_facet_margin"` // <= 0 inside conv(P), > 0 outside conv(P)
	ActiveFacetIndex  int        `json:"active_facet_index"`
	Inside1DBox       bool       `json:"inside_1d_box"`
	InsideConvexHull  bool       `json:"inside_convex_hull"`
	MarginalBoxMissed bool       `json:"marginal_box_missed"`
	Status            string     `json:"status"`
}

// ConvexHullReport contains Quickhull polytope invariants, Euler characteristic proof, and probe audits.
type ConvexHullReport struct {
	ScanID                     string             `json:"scan_id"`
	EnvelopeName               string             `json:"envelope_name"`
	Preset                     string             `json:"preset"`
	BaselinePointsCount        int                `json:"baseline_points_count"`
	ExtremeVerticesCount       int                `json:"extreme_vertices_count"`
	TriangularEdgesCount       int                `json:"triangular_edges_count"`
	FacetsCount                int                `json:"facets_count"`
	EulerCharacteristic        int                `json:"euler_characteristic"`
	HullVolume                 float64            `json:"hull_volume"`
	HullSurfaceArea            float64            `json:"hull_surface_area"`
	WorstSignedMargin          float64            `json:"worst_signed_margin"`
	EulerManifoldVerified      bool               `json:"euler_manifold_verified"`
	AllBaselineEnclosed        bool               `json:"all_baseline_enclosed"`
	CorrelatedExcursionCaught  bool               `json:"correlated_excursion_caught"`
	HealthScorePct             int                `json:"health_score_pct"`
	Diagnostic                 string             `json:"diagnostic"`
	TopFacets                  []HullFacetItem    `json:"top_facets"`
	ProbeAudits                []ProbeMarginAudit `json:"probe_audits"`
	Verdict                    string             `json:"verdict"`
	GateHealthy                bool               `json:"gate_healthy"`
	ProofDigestSHA256          string             `json:"proof_digest_sha256"`
}

// PresetConvexHullSpec returns one of three canonical 3D telemetry convex-hull regimes.
// Note how healthy load exhibits positive correlation between CPU%, P99 latency, and IOPS,
// forming a tilted 3D convex tube inside the 1D bounding box [15..82% CPU, 8..44ms P99, 10..75k IOPS]!
func PresetConvexHullSpec(preset, envelopeName string) ConvexHullSpec {
	name := strings.TrimSpace(envelopeName)
	if name == "" {
		name = "quickhull-telemetry-polytope-v37"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_interior_pareto_hull_envelope"
	}

	// Tilted 3D healthy operating polytope around the load curve (cpu, p99, iops) with generous interior core
	baseline := []Point3D{
		{Label: "idle_floor_a", Coord: [3]float64{14, 7, 10}},
		{Label: "idle_floor_b", Coord: [3]float64{28, 8, 24}},
		{Label: "idle_floor_c", Coord: [3]float64{16, 17, 11}},
		{Label: "idle_floor_d", Coord: [3]float64{26, 16, 10}},
		{Label: "mid_cruise_a", Coord: [3]float64{44, 17, 36}},
		{Label: "mid_cruise_b", Coord: [3]float64{56, 30, 50}},
		{Label: "mid_cruise_c", Coord: [3]float64{40, 28, 30}},
		{Label: "mid_cruise_d", Coord: [3]float64{54, 18, 49}},
		{Label: "peak_healthy_a", Coord: [3]float64{74, 33, 66}},
		{Label: "peak_healthy_b", Coord: [3]float64{84, 46, 78}},
		{Label: "peak_healthy_c", Coord: [3]float64{72, 45, 60}},
		{Label: "peak_healthy_d", Coord: [3]float64{82, 35, 76}},
	}

	switch p {
	case "facet_skin_boundary_graze_warning":
		return ConvexHullSpec{
			EnvelopeName:   name,
			Preset:         p,
			AxisNames:      [3]string{"cpu_util_pct", "p99_latency_ms", "nvme_iops_k"},
			SkinMarginWarn: 0.75,
			BaselineCloud:  baseline,
			LiveProbes: []Point3D{
				{Label: "window_steady_01", Coord: [3]float64{48, 23, 41}},
				{Label: "window_skin_graze_02", Coord: [3]float64{55.2, 29.4, 49.1}},
				{Label: "window_nominal_03", Coord: [3]float64{34, 17, 27}},
			},
		}
	case "correlated_excursion_outside_facet_breach":
		// Mutex lock-convoy pathology: CPU is LOW (24%), IOPS is LOW (15k), yet P99 latency spikes to 40ms!
		// Every 1D marginal check passes (24 in [14,84], 40 in [7,46], 15 in [10,78]),
		// yet Quickhull catches it strictly outside the 3D convex hull!
		return ConvexHullSpec{
			EnvelopeName:   name,
			Preset:         p,
			AxisNames:      [3]string{"cpu_util_pct", "p99_latency_ms", "nvme_iops_k"},
			SkinMarginWarn: 0.75,
			BaselineCloud:  baseline,
			LiveProbes: []Point3D{
				{Label: "window_steady_01", Coord: [3]float64{48, 23, 41}},
				{Label: "window_mutex_stall_02", Coord: [3]float64{24, 40, 15}},
				{Label: "window_nominal_03", Coord: [3]float64{58, 28, 50}},
			},
		}
	default:
		return ConvexHullSpec{
			EnvelopeName:   name,
			Preset:         "certified_interior_pareto_hull_envelope",
			AxisNames:      [3]string{"cpu_util_pct", "p99_latency_ms", "nvme_iops_k"},
			SkinMarginWarn: 0.75,
			BaselineCloud:  baseline,
			LiveProbes: []Point3D{
				{Label: "window_steady_01", Coord: [3]float64{48, 23, 41}},
				{Label: "window_burst_02", Coord: [3]float64{66, 33, 58}},
				{Label: "window_offpeak_03", Coord: [3]float64{30, 15, 24}},
			},
		}
	}
}

type triFace struct {
	v       [3]int
	normal  [3]float64
	offset  float64
	area    float64
	outside []int
	alive   bool
}

func sub3(a, b [3]float64) [3]float64 {
	return [3]float64{a[0] - b[0], a[1] - b[1], a[2] - b[2]}
}

func dot3(a, b [3]float64) float64 {
	return a[0]*b[0] + a[1]*b[1] + a[2]*b[2]
}

func cross3(a, b [3]float64) [3]float64 {
	return [3]float64{
		a[1]*b[2] - a[2]*b[1],
		a[2]*b[0] - a[0]*b[2],
		a[0]*b[1] - a[1]*b[0],
	}
}

func norm3(a [3]float64) float64 {
	return math.Sqrt(dot3(a, a))
}

func makeOrientedFace(pts []Point3D, a, b, c int, interior [3]float64) triFace {
	nRaw := cross3(sub3(pts[b].Coord, pts[a].Coord), sub3(pts[c].Coord, pts[a].Coord))
	lenN := norm3(nRaw)
	area := 0.5 * lenN
	var unit [3]float64
	if lenN > 1e-12 {
		unit = [3]float64{nRaw[0] / lenN, nRaw[1] / lenN, nRaw[2] / lenN}
	}
	off := dot3(unit, pts[a].Coord)
	// Ensure outward normal: <unit, interior> < off
	if dot3(unit, interior) > off {
		b, c = c, b
		unit = [3]float64{-unit[0], -unit[1], -unit[2]}
		off = -off
	}
	return triFace{v: [3]int{a, b, c}, normal: unit, offset: off, area: area, alive: true}
}

// AnalyzeConvexHull constructs the exact 3D Quickhull polytope, verifies V - E + F = 2,
// and audits live telemetry probes against all facet hyperplanes.
func AnalyzeConvexHull(spec ConvexHullSpec) (*ConvexHullReport, error) {
	nP := len(spec.BaselineCloud)
	if nP < 4 || len(spec.LiveProbes) == 0 {
		return nil, errors.New("convexhull: baseline_cloud needs >= 4 non-coplanar points and live_probes >= 1")
	}

	pts := spec.BaselineCloud
	// Compute 1D marginal bounding box of baseline cloud
	var boxMin, boxMax [3]float64
	for ax := 0; ax < 3; ax++ {
		boxMin[ax] = pts[0].Coord[ax]
		boxMax[ax] = pts[0].Coord[ax]
	}
	for _, pt := range pts[1:] {
		for ax := 0; ax < 3; ax++ {
			if pt.Coord[ax] < boxMin[ax] {
				boxMin[ax] = pt.Coord[ax]
			}
			if pt.Coord[ax] > boxMax[ax] {
				boxMax[ax] = pt.Coord[ax]
			}
		}
	}

	// Step 1: Initial non-degenerate simplex (i0, i1, i2, i3) maximizing distance / area / volume
	i0, i1 := 0, 1
	maxDist := -1.0
	for i := 0; i < nP; i++ {
		for j := i + 1; j < nP; j++ {
			d := norm3(sub3(pts[j].Coord, pts[i].Coord))
			if d > maxDist {
				maxDist = d
				i0, i1 = i, j
			}
		}
	}
	i2 := -1
	maxArea := -1.0
	lineDir := sub3(pts[i1].Coord, pts[i0].Coord)
	for i := 0; i < nP; i++ {
		if i == i0 || i == i1 {
			continue
		}
		ar := norm3(cross3(lineDir, sub3(pts[i].Coord, pts[i0].Coord)))
		if ar > maxArea {
			maxArea = ar
			i2 = i
		}
	}
	if i2 < 0 || maxArea < 1e-9 {
		return nil, errors.New("convexhull: baseline points are collinear")
	}

	baseCross := cross3(lineDir, sub3(pts[i2].Coord, pts[i0].Coord))
	i3 := -1
	maxVol := -1.0
	for i := 0; i < nP; i++ {
		if i == i0 || i == i1 || i == i2 {
			continue
		}
		vol := math.Abs(dot3(baseCross, sub3(pts[i].Coord, pts[i0].Coord)))
		if vol > maxVol {
			maxVol = vol
			i3 = i
		}
	}
	if i3 < 0 || maxVol < 1e-9 {
		return nil, errors.New("convexhull: baseline points are coplanar")
	}

	var interior [3]float64
	for ax := 0; ax < 3; ax++ {
		interior[ax] = 0.25 * (pts[i0].Coord[ax] + pts[i1].Coord[ax] + pts[i2].Coord[ax] + pts[i3].Coord[ax])
	}

	faces := []triFace{
		makeOrientedFace(pts, i0, i1, i2, interior),
		makeOrientedFace(pts, i0, i1, i3, interior),
		makeOrientedFace(pts, i0, i2, i3, interior),
		makeOrientedFace(pts, i1, i2, i3, interior),
	}

	const eps = 1e-7
	used := make([]bool, nP)
	used[i0], used[i1], used[i2], used[i3] = true, true, true, true

	assignPoint := func(pIdx int) {
		bestF := -1
		bestDist := eps
		for fIdx := range faces {
			if !faces[fIdx].alive {
				continue
			}
			d := dot3(faces[fIdx].normal, pts[pIdx].Coord) - faces[fIdx].offset
			if d > bestDist {
				bestDist = d
				bestF = fIdx
			}
		}
		if bestF >= 0 {
			faces[bestF].outside = append(faces[bestF].outside, pIdx)
		}
	}

	for pIdx := 0; pIdx < nP; pIdx++ {
		if !used[pIdx] {
			assignPoint(pIdx)
		}
	}

	// Step 2: Quickhull Horizon-Ridge Expansion Loop
	for {
		pivotFace := -1
		eyePt := -1
		eyeDist := -1.0
		for fIdx := range faces {
			if !faces[fIdx].alive || len(faces[fIdx].outside) == 0 {
				continue
			}
			for _, pIdx := range faces[fIdx].outside {
				d := dot3(faces[fIdx].normal, pts[pIdx].Coord) - faces[fIdx].offset
				if d > eyeDist {
					eyeDist = d
					pivotFace = fIdx
					eyePt = pIdx
				}
			}
		}
		if pivotFace < 0 || eyePt < 0 {
			break
		}

		// Mark all alive faces visible from eyePt
		visible := make(map[int]bool)
		var orphans []int
		for fIdx := range faces {
			if !faces[fIdx].alive {
				continue
			}
			if dot3(faces[fIdx].normal, pts[eyePt].Coord)-faces[fIdx].offset > eps {
				visible[fIdx] = true
				for _, pIdx := range faces[fIdx].outside {
					if pIdx != eyePt {
						orphans = append(orphans, pIdx)
					}
				}
			}
		}

		// Horizon ridges: directed edges (u -> w) of visible faces whose reverse (w -> u) is NOT in any visible face!
		type dirEdge struct{ u, w int }
		visEdges := make(map[dirEdge]bool)
		for fIdx := range visible {
			fv := faces[fIdx].v
			visEdges[dirEdge{fv[0], fv[1]}] = true
			visEdges[dirEdge{fv[1], fv[2]}] = true
			visEdges[dirEdge{fv[2], fv[0]}] = true
			faces[fIdx].alive = false
			faces[fIdx].outside = nil
		}

		used[eyePt] = true
		for ed := range visEdges {
			if !visEdges[dirEdge{ed.w, ed.u}] {
				faces = append(faces, makeOrientedFace(pts, ed.u, ed.w, eyePt, interior))
			}
		}

		seenOrphan := make(map[int]bool, len(orphans))
		for _, pIdx := range orphans {
			if !used[pIdx] && !seenOrphan[pIdx] {
				seenOrphan[pIdx] = true
				assignPoint(pIdx)
			}
		}
	}

	// Collect active faces, verify baseline containment, Euler V - E + F = 2, volume, and surface area
	var activeFaces []triFace
	vertSet := make(map[int]bool)
	type undirEdge struct{ a, b int }
	edgeSet := make(map[undirEdge]int)
	volume := 0.0
	surfArea := 0.0

	for _, f := range faces {
		if !f.alive {
			continue
		}
		activeFaces = append(activeFaces, f)
		surfArea += f.area
		v0 := sub3(pts[f.v[0]].Coord, interior)
		v1 := sub3(pts[f.v[1]].Coord, interior)
		v2 := sub3(pts[f.v[2]].Coord, interior)
		volume += math.Abs(dot3(v0, cross3(v1, v2))) / 6.0

		for k := 0; k < 3; k++ {
			a := f.v[k]
			b := f.v[(k+1)%3]
			vertSet[a] = true
			if a > b {
				a, b = b, a
			}
			edgeSet[undirEdge{a, b}]++
		}
	}

	vCnt := len(vertSet)
	eCnt := len(edgeSet)
	fCnt := len(activeFaces)
	euler := vCnt - eCnt + fCnt
	closedManifold := euler == 2
	for _, cnt := range edgeSet {
		if cnt != 2 {
			closedManifold = false
		}
	}

	allBaselineOK := true
	for _, pt := range pts {
		for _, f := range activeFaces {
			if dot3(f.normal, pt.Coord)-f.offset > 1e-4 {
				allBaselineOK = false
			}
		}
	}

	topFacets := make([]HullFacetItem, 0, minInt(6, len(activeFaces)))
	for i := 0; i < len(activeFaces) && i < 6; i++ {
		f := activeFaces[i]
		topFacets = append(topFacets, HullFacetItem{
			FacetIndex: i,
			VertexLabels: [3]string{
				pts[f.v[0]].Label,
				pts[f.v[1]].Label,
				pts[f.v[2]].Label,
			},
			UnitNormal: f.normal,
			OffsetB:    f.offset,
			Area:       f.area,
		})
	}

	// Evaluate live probes against all facet halfspaces {x : <n_f, x> <= b_f}
	probeAudits := make([]ProbeMarginAudit, len(spec.LiveProbes))
	worstMargin := math.Inf(-1)
	correlatedCaught := false

	for idx, pr := range spec.LiveProbes {
		inBox := true
		for ax := 0; ax < 3; ax++ {
			if pr.Coord[ax] < boxMin[ax]-1e-9 || pr.Coord[ax] > boxMax[ax]+1e-9 {
				inBox = false
			}
		}
		maxSigned := math.Inf(-1)
		activeF := 0
		for fIdx, f := range activeFaces {
			d := dot3(f.normal, pr.Coord) - f.offset
			if d > maxSigned {
				maxSigned = d
				activeF = fIdx
			}
		}
		if maxSigned > worstMargin {
			worstMargin = maxSigned
		}
		inHull := maxSigned <= 1e-6
		missedBy1D := inBox && !inHull
		if missedBy1D {
			correlatedCaught = true
		}
		status := "INTERIOR_SAFE"
		if !inHull {
			status = "OUTSIDE_CONVEX_HULL"
		} else if maxSigned >= -spec.SkinMarginWarn {
			status = "FACET_SKIN_GRAZE"
		}
		probeAudits[idx] = ProbeMarginAudit{
			ProbeLabel:        pr.Label,
			Coord:             pr.Coord,
			SignedFacetMargin: maxSigned,
			ActiveFacetIndex:  activeF,
			Inside1DBox:       inBox,
			InsideConvexHull:  inHull,
			MarginalBoxMissed: missedBy1D,
			Status:            status,
		}
	}

	verdict := "CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL"
	gateHealthy := true
	score := 98
	diag := fmt.Sprintf("Certified Quickhull 3D polytope (V=%d, E=%d, F=%d, Euler=%d): all probes strictly inside hull (worst margin=%.2f <= -%.1f).",
		vCnt, eCnt, fCnt, euler, worstMargin, spec.SkinMarginWarn)

	if worstMargin > 1e-6 || !closedManifold || !allBaselineOK {
		verdict = "VIOLATED_OUT_OF_HULL_REGIME_EXCURSION"
		gateHealthy = false
		score = 17
		diag = fmt.Sprintf("Out-of-hull regime EXCURSION: probe exceeds facet hyperplane by +%.2f (1D marginal box missed=%v, Euler=%d).",
			worstMargin, correlatedCaught, euler)
	} else if worstMargin >= -spec.SkinMarginWarn {
		verdict = "WARN_FACET_BOUNDARY_SKIN_PROXIMITY"
		gateHealthy = true
		score = 84
		diag = fmt.Sprintf("Telemetry probe grazes Pareto facet skin (signed margin=%.2f in [-%.1f, 0.0], V=%d, F=%d).",
			worstMargin, spec.SkinMarginWarn, vCnt, fCnt)
	}

	canon := fmt.Sprintf("convexhull:v1|env=%s|preset=%s|V=%d|E=%d|F=%d|vol=%.4f|margin=%.4f|verdict=%s",
		spec.EnvelopeName, spec.Preset, vCnt, eCnt, fCnt, volume, worstMargin, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ConvexHullReport{
		ScanID:                    "cvh_" + digest[:12],
		EnvelopeName:              spec.EnvelopeName,
		Preset:                    spec.Preset,
		BaselinePointsCount:       nP,
		ExtremeVerticesCount:      vCnt,
		TriangularEdgesCount:      eCnt,
		FacetsCount:               fCnt,
		EulerCharacteristic:       euler,
		HullVolume:                volume,
		HullSurfaceArea:           surfArea,
		WorstSignedMargin:         worstMargin,
		EulerManifoldVerified:     closedManifold,
		AllBaselineEnclosed:       allBaselineOK,
		CorrelatedExcursionCaught: correlatedCaught,
		HealthScorePct:            score,
		Diagnostic:                diag,
		TopFacets:                 topFacets,
		ProbeAudits:               probeAudits,
		Verdict:                   verdict,
		GateHealthy:               gateHealthy,
		ProofDigestSHA256:         digest,
	}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
