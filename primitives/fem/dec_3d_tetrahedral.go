package fem

import (
	"errors"
	"math"
	"sort"
	"sync"
)

// ErrInvalidSimplicialComplex3D is returned when vertices, edges, faces, or tetrahedra violate 3D simplicial invariants.
var ErrInvalidSimplicialComplex3D = errors.New("fem: invalid 3D simplicial complex topology or geometry")

type spsdCholeskyFactor struct {
	n    int
	rank int
	perm []int
	l    []float64 // rank x rank lower-triangular Cholesky factor (row-major: row*rank + col)
	subA []float64 // rank x rank pivot submatrix of A for iterative refinement
}

// SimplicialComplex3D represents an oriented 3D simplicial complex K = (V, E, F, T) equipped with
// strictly positive-definite diagonal Discrete Exterior Calculus (DEC) Hodge star operators
// (Star0, Star1, Star2, Star3) and exact cochain complex Omega^0 -> Omega^1 -> Omega^2 -> Omega^3.
//
//   - Vertices (0-simplices): N0 points in R^3.
//   - Edges (1-simplices): N1 canonically oriented edges [2]int{u, v} with u < v, sorted lexicographically.
//   - Faces (2-simplices): N2 canonically oriented triangular faces [3]int{a, b, c} with a < b < c, sorted lexicographically.
//   - Tetrahedra (3-simplices): N3 positively oriented tetrahedra [4]int{t0, t1, t2, t3} with det[t1-t0, t2-t0, t3-t0] > 0.
type SimplicialComplex3D struct {
	Vertices            [][3]float64 `json:"vertices"`
	Edges               [][2]int     `json:"edges"`
	Faces               [][3]int     `json:"faces"`
	Tetrahedra          [][4]int     `json:"tetrahedra"`
	FaceEdgeIndices     [][3]int     `json:"face_edge_indices"`
	FaceEdgeSigns       [][3]float64 `json:"face_edge_signs"`
	TetFaceIndices      [][4]int     `json:"tet_face_indices"`
	TetFaceSigns        [][4]float64 `json:"tet_face_signs"`
	EdgeLengths         []float64    `json:"edge_lengths"`
	FaceAreas           []float64    `json:"face_areas"`
	FaceAreaVectors     [][3]float64 `json:"face_area_vectors"`
	TetVolumes          []float64    `json:"tet_volumes"`
	TotalVolume         float64      `json:"total_volume"`
	Star0               []float64    `json:"star0"` // > 0 dual 3-cell volumes
	Star1               []float64    `json:"star1"` // > 0 dual 2-cell / primal 1-cell ratios (L2 constant-field calibrated)
	Star2               []float64    `json:"star2"` // > 0 dual 1-cell / primal 2-cell ratios (L2 constant-field calibrated)
	Star3               []float64    `json:"star3"` // > 0 inverse primal tet volumes 1/|T|
	Betti0              int          `json:"betti0"`
	Betti1              int          `json:"betti1"`
	Betti2              int          `json:"betti2"`
	Betti3              int          `json:"betti3"`
	EulerCharacteristic int          `json:"euler_characteristic"`
	BoundaryFaceIndices []int        `json:"boundary_face_indices"`
	BoundaryFaceSigns   []float64    `json:"boundary_face_signs"`
	Components          [][]int      `json:"components"`

	edgeMap map[[2]int]int
	faceMap map[[3]int]int
	vertAdj [][]decAdjEdge

	once1Form sync.Once
	dof0Map   []int
	nRed0     int
	chol0     *spsdCholeskyFactor
	cholD1    *spsdCholeskyFactor

	once2Form sync.Once
	cholCurl1 *spsdCholeskyFactor
	cholDiv3  *spsdCholeskyFactor
}

// NewSimplicialComplex3D constructs and validates an oriented 3D tetrahedral complex from 3D vertices
// and 3-simplices, auto-orienting any inverted tetrahedron so det[v1-v0, v2-v0, v3-v0] > 0 and extracting
// all canonical sorted edges and triangular faces.
func NewSimplicialComplex3D(vertices [][3]float64, tetrahedra [][4]int) (*SimplicialComplex3D, error) {
	if len(tetrahedra) == 0 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	return NewSimplicialComplex3DWithSkeleton(vertices, nil, nil, tetrahedra)
}

// NewSimplicialComplex3DWithSkeleton constructs an oriented 3D simplicial complex supporting optional
// explicit 1-simplices and 2-simplices in addition to 3-simplices (enforcing full simplicial closure).
func NewSimplicialComplex3DWithSkeleton(
	vertices [][3]float64,
	edges [][2]int,
	faces [][3]int,
	tetrahedra [][4]int,
) (*SimplicialComplex3D, error) {
	n0 := len(vertices)
	if n0 < 2 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	verts := make([][3]float64, n0)
	for i, p := range vertices {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsNaN(p[2]) ||
			math.IsInf(p[0], 0) || math.IsInf(p[1], 0) || math.IsInf(p[2], 0) {
			return nil, ErrInvalidSimplicialComplex3D
		}
		verts[i] = p
	}

	edgeSet := make(map[[2]int]struct{}, len(edges)+3*len(faces)+6*len(tetrahedra))
	addEdge := func(u, v int) error {
		if u < 0 || u >= n0 || v < 0 || v >= n0 || u == v {
			return ErrInvalidSimplicialComplex3D
		}
		if u > v {
			u, v = v, u
		}
		edgeSet[[2]int{u, v}] = struct{}{}
		return nil
	}

	faceSet := make(map[[3]int]struct{}, len(faces)+4*len(tetrahedra))
	addFace := func(a, b, c int) ([3]int, float64, error) {
		if a < 0 || a >= n0 || b < 0 || b >= n0 || c < 0 || c >= n0 {
			return [3]int{}, 0, ErrInvalidSimplicialComplex3D
		}
		if a == b || b == c || a == c {
			return [3]int{}, 0, ErrInvalidSimplicialComplex3D
		}
		key, parity := sort3WithParity(a, b, c)
		faceSet[key] = struct{}{}
		_ = addEdge(key[0], key[1])
		_ = addEdge(key[0], key[2])
		_ = addEdge(key[1], key[2])
		return key, parity, nil
	}

	for _, e := range edges {
		if err := addEdge(e[0], e[1]); err != nil {
			return nil, err
		}
	}
	for _, f := range faces {
		if _, _, err := addFace(f[0], f[1], f[2]); err != nil {
			return nil, err
		}
	}

	seenTet := make(map[[4]int]struct{}, len(tetrahedra))
	tets := make([][4]int, 0, len(tetrahedra))
	tetVols := make([]float64, 0, len(tetrahedra))
	var totalVol float64

	for _, rawT := range tetrahedra {
		for k := 0; k < 4; k++ {
			if rawT[k] < 0 || rawT[k] >= n0 {
				return nil, ErrInvalidSimplicialComplex3D
			}
		}
		key := sort4Ints(rawT[0], rawT[1], rawT[2], rawT[3])
		if key[0] == key[1] || key[1] == key[2] || key[2] == key[3] {
			return nil, ErrInvalidSimplicialComplex3D
		}
		if _, dup := seenTet[key]; dup {
			continue
		}
		seenTet[key] = struct{}{}

		t0, t1, t2, t3 := key[0], key[1], key[2], key[3]
		det6 := tetOrientDet3D(verts[t0], verts[t1], verts[t2], verts[t3])
		if math.Abs(det6) <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex3D
		}
		if det6 < 0 {
			t2, t3 = t3, t2
			det6 = -det6
		}
		vol := det6 / 6.0
		tets = append(tets, [4]int{t0, t1, t2, t3})
		tetVols = append(tetVols, vol)
		totalVol += vol

		_, _, _ = addFace(t1, t2, t3)
		_, _, _ = addFace(t0, t2, t3)
		_, _, _ = addFace(t0, t1, t3)
		_, _, _ = addFace(t0, t1, t2)
	}

	if len(edgeSet) == 0 {
		return nil, ErrInvalidSimplicialComplex3D
	}

	// Canonical lexicographically sorted edges
	canonEdges := make([][2]int, 0, len(edgeSet))
	for e := range edgeSet {
		canonEdges = append(canonEdges, e)
	}
	sort.Slice(canonEdges, func(i, j int) bool {
		if canonEdges[i][0] != canonEdges[j][0] {
			return canonEdges[i][0] < canonEdges[j][0]
		}
		return canonEdges[i][1] < canonEdges[j][1]
	})

	n1 := len(canonEdges)
	edgeMap := make(map[[2]int]int, n1)
	edgeLengths := make([]float64, n1)
	edgeVectors := make([][3]float64, n1)
	vertAdj := make([][]decAdjEdge, n0)
	for idx, e := range canonEdges {
		edgeMap[e] = idx
		ev := sub3(verts[e[1]], verts[e[0]])
		l := norm3(ev)
		if l <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex3D
		}
		edgeVectors[idx] = ev
		edgeLengths[idx] = l
		vertAdj[e[0]] = append(vertAdj[e[0]], decAdjEdge{edgeIdx: idx, toVert: e[1], sign: 1.0})
		vertAdj[e[1]] = append(vertAdj[e[1]], decAdjEdge{edgeIdx: idx, toVert: e[0], sign: -1.0})
	}

	// Canonical lexicographically sorted faces [a0 < a1 < a2]
	canonFaces := make([][3]int, 0, len(faceSet))
	for f := range faceSet {
		canonFaces = append(canonFaces, f)
	}
	sort.Slice(canonFaces, func(i, j int) bool {
		if canonFaces[i][0] != canonFaces[j][0] {
			return canonFaces[i][0] < canonFaces[j][0]
		}
		if canonFaces[i][1] != canonFaces[j][1] {
			return canonFaces[i][1] < canonFaces[j][1]
		}
		return canonFaces[i][2] < canonFaces[j][2]
	})

	n2 := len(canonFaces)
	faceMap := make(map[[3]int]int, n2)
	faceAreas := make([]float64, n2)
	faceAreaVecs := make([][3]float64, n2)
	faceEdgeIdx := make([][3]int, n2)
	faceEdgeSgn := make([][3]float64, n2)

	for fi, f := range canonFaces {
		faceMap[f] = fi
		u := sub3(verts[f[1]], verts[f[0]])
		v := sub3(verts[f[2]], verts[f[0]])
		cr := cross3(u, v)
		area := 0.5 * norm3(cr)
		if area <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex3D
		}
		faceAreas[fi] = area
		faceAreaVecs[fi] = [3]float64{0.5 * cr[0], 0.5 * cr[1], 0.5 * cr[2]}
		// Boundary of [a0, a1, a2] (a0 < a1 < a2): +[a0, a1] - [a0, a2] + [a1, a2]
		e01 := edgeMap[[2]int{f[0], f[1]}]
		e02 := edgeMap[[2]int{f[0], f[2]}]
		e12 := edgeMap[[2]int{f[1], f[2]}]
		faceEdgeIdx[fi] = [3]int{e01, e02, e12}
		faceEdgeSgn[fi] = [3]float64{1.0, -1.0, 1.0}
	}

	// Tetrahedron-to-face incidence & boundary detection
	n3 := len(tets)
	tetFaceIdx := make([][4]int, n3)
	tetFaceSgn := make([][4]float64, n3)
	faceIncidentTets := make([]int, n2)
	faceSingleSign := make([]float64, n2)

	for ti, t := range tets {
		// partial_3 [t0, t1, t2, t3] = +[t1,t2,t3] - [t0,t2,t3] + [t0,t1,t3] - [t0,t1,t2]
		subFaces := [4][3]int{
			{t[1], t[2], t[3]},
			{t[0], t[2], t[3]},
			{t[0], t[1], t[3]},
			{t[0], t[1], t[2]},
		}
		baseSigns := [4]float64{1.0, -1.0, 1.0, -1.0}
		for m := 0; m < 4; m++ {
			key, par := sort3WithParity(subFaces[m][0], subFaces[m][1], subFaces[m][2])
			fi := faceMap[key]
			sgn := baseSigns[m] * par
			tetFaceIdx[ti][m] = fi
			tetFaceSgn[ti][m] = sgn
			faceIncidentTets[fi]++
			faceSingleSign[fi] += sgn
		}
	}

	var bndFaces []int
	var bndSigns []float64
	for fi := 0; fi < n2; fi++ {
		if faceIncidentTets[fi] == 1 {
			bndFaces = append(bndFaces, fi)
			bndSigns = append(bndSigns, faceSingleSign[fi])
		}
	}

	// Build strictly positive 3D Well-Centered Voronoi / Barycentric Dual Hodge Stars
	// with exact 6-parameter entropic constant-field L^2 inner-product calibration!
	star0, star1, star2, star3 := buildHodgeStars3D(
		verts, canonEdges, edgeVectors, edgeLengths,
		canonFaces, faceAreaVecs, faceAreas, faceEdgeIdx,
		tets, tetFaceIdx, tetVols, totalVol,
		edgeMap, vertAdj,
	)

	// Connected components of 1-skeleton (V, E)
	visited := make([]bool, n0)
	var comps [][]int
	for v := 0; v < n0; v++ {
		if visited[v] {
			continue
		}
		visited[v] = true
		comp := []int{v}
		for head := 0; head < len(comp); head++ {
			cur := comp[head]
			for _, adj := range vertAdj[cur] {
				if !visited[adj.toVert] {
					visited[adj.toVert] = true
					comp = append(comp, adj.toVert)
				}
			}
		}
		comps = append(comps, comp)
	}

	// Exact Betti numbers (beta_0, beta_1, beta_2, beta_3) via exact sparse F_p rank of d_1 and d_2
	betti0 := len(comps)
	rankD0 := n0 - betti0
	rankD1 := exactRankD1ModP(n1, faceEdgeIdx, faceEdgeSgn)
	rankD2 := exactRankD2ModP(n2, tetFaceIdx, tetFaceSgn)
	betti1 := (n1 - rankD1) - rankD0
	betti2 := (n2 - rankD2) - rankD1
	betti3 := n3 - rankD2
	euler := n0 - n1 + n2 - n3

	return &SimplicialComplex3D{
		Vertices:            verts,
		Edges:               canonEdges,
		Faces:               canonFaces,
		Tetrahedra:          tets,
		FaceEdgeIndices:     faceEdgeIdx,
		FaceEdgeSigns:       faceEdgeSgn,
		TetFaceIndices:      tetFaceIdx,
		TetFaceSigns:        tetFaceSgn,
		EdgeLengths:         edgeLengths,
		FaceAreas:           faceAreas,
		FaceAreaVectors:     faceAreaVecs,
		TetVolumes:          tetVols,
		TotalVolume:         totalVol,
		Star0:               star0,
		Star1:               star1,
		Star2:               star2,
		Star3:               star3,
		Betti0:              betti0,
		Betti1:              betti1,
		Betti2:              betti2,
		Betti3:              betti3,
		EulerCharacteristic: euler,
		BoundaryFaceIndices: bndFaces,
		BoundaryFaceSigns:   bndSigns,
		Components:          comps,
		edgeMap:             edgeMap,
		faceMap:             faceMap,
		vertAdj:             vertAdj,
	}, nil
}

func buildHodgeStars3D(
	verts [][3]float64,
	edges [][2]int,
	edgeVecs [][3]float64,
	edgeLens []float64,
	faces [][3]int,
	faceAreaVecs [][3]float64,
	faceAreas []float64,
	faceEdgeIdx [][3]int,
	tets [][4]int,
	tetFaceIdx [][4]int,
	tetVols []float64,
	totalVol float64,
	edgeMap map[[2]int]int,
	vertAdj [][]decAdjEdge,
) (star0, star1, star2, star3 []float64) {
	n0, n1, n2, n3 := len(verts), len(edges), len(faces), len(tets)
	star0 = make([]float64, n0)
	star1 = make([]float64, n1)
	star2 = make([]float64, n2)
	star3 = make([]float64, n3)

	edgeTetCount := make([]int, n1)
	faceTetCount := make([]int, n2)

	for ti, t := range tets {
		vol := tetVols[ti]
		star3[ti] = 1.0 / vol

		v0, v1, v2, v3 := verts[t[0]], verts[t[1]], verts[t[2]], verts[t[3]]
		cT, wellCentered := tetWellCenteredCircumcenter3D(v0, v1, v2, v3, vol)

		var faceCC [4][3]float64
		if wellCentered {
			for m := 0; m < 4; m++ {
				fi := tetFaceIdx[ti][m]
				f := faces[fi]
				cc, acute := triangleAcuteCircumcenter3D(verts[f[0]], verts[f[1]], verts[f[2]])
				if !acute {
					wellCentered = false
					break
				}
				faceCC[m] = cc
			}
		}

		if wellCentered {
			// Verify all 24 Hirani elementary dual simplices conv(p_v, m_e, c_f, c_T) have strictly positive volume
			var vContrib [4]float64
			var eContrib [6]float64
			var fContrib [4]float64
			localPairs := [6][2]int{{0, 1}, {0, 2}, {0, 3}, {1, 2}, {1, 3}, {2, 3}}
			var globalEdges [6]int
			for epIdx, lp := range localPairs {
				a, b := t[lp[0]], t[lp[1]]
				if a > b {
					a, b = b, a
				}
				globalEdges[epIdx] = edgeMap[[2]int{a, b}]
			}

			allElemPos := true
			floorElem := 1e-10 * vol
			for epIdx, lp := range localPairs {
				la, lb := lp[0], lp[1]
				pa, pb := verts[t[la]], verts[t[lb]]
				midE := [3]float64{0.5 * (pa[0] + pb[0]), 0.5 * (pa[1] + pb[1]), 0.5 * (pa[2] + pb[2])}
				// The 2 faces of T containing edge (la, lb) are the faces opposite the other 2 vertices
				for fm := 0; fm < 4; fm++ {
					if fm == la || fm == lb {
						continue
					}
					cf := faceCC[fm]
					volA := math.Abs(tetOrientDet3D(pa, midE, cf, cT)) / 6.0
					volB := math.Abs(tetOrientDet3D(pb, midE, cf, cT)) / 6.0
					if volA <= floorElem || volB <= floorElem {
						allElemPos = false
						break
					}
					vContrib[la] += volA
					vContrib[lb] += volB
					eContrib[epIdx] += volA + volB
					fContrib[fm] += volA + volB
				}
				if !allElemPos {
					break
				}
			}

			sumCheck := vContrib[0] + vContrib[1] + vContrib[2] + vContrib[3]
			if allElemPos && math.Abs(sumCheck-vol) <= 1e-9*vol {
				for k := 0; k < 4; k++ {
					star0[t[k]] += vContrib[k]
				}
				for epIdx, ge := range globalEdges {
					lSq := edgeLens[ge] * edgeLens[ge]
					star1[ge] += 3.0 * eContrib[epIdx] / lSq
					edgeTetCount[ge]++
				}
				for fm := 0; fm < 4; fm++ {
					fi := tetFaceIdx[ti][fm]
					aSq := faceAreas[fi] * faceAreas[fi]
					star2[fi] += 3.0 * fContrib[fm] / aSq
					faceTetCount[fi]++
				}
				continue
			}
		}

		// Strictly positive 3D barycentric dual cell contributions:
		// V_{T,v} = |T|/4, V_{T,e} = |T|/6 => 3*V_{T,e}/|e|^2 = |T|/(2|e|^2), V_{T,f} = |T|/4 => 3*V_{T,f}/|f|^2 = 3|T|/(4|f|^2).
		qVol := 0.25 * vol
		for k := 0; k < 4; k++ {
			star0[t[k]] += qVol
		}
		for a := 0; a < 4; a++ {
			for b := a + 1; b < 4; b++ {
				u, v := t[a], t[b]
				if u > v {
					u, v = v, u
				}
				ge := edgeMap[[2]int{u, v}]
				lSq := edgeLens[ge] * edgeLens[ge]
				star1[ge] += 0.5 * vol / lSq
				edgeTetCount[ge]++
			}
		}
		for fm := 0; fm < 4; fm++ {
			fi := tetFaceIdx[ti][fm]
			aSq := faceAreas[fi] * faceAreas[fi]
			star2[fi] += 0.75 * vol / aSq
			faceTetCount[fi]++
		}
	}

	// Calibrate volumetric Star1 and Star2 via 6D entropic mirror projection so that
	// sum_e Star1[e] e_e e_e^T == |Omega| I_3 and sum_f Star2[f] a_f a_f^T == |Omega| I_3
	// while strictly preserving Star1 > 0 and Star2 > 0!
	if n3 > 0 && totalVol > 0 {
		calibrateEntropicMetric3D(star1, edgeVecs, edgeLens, edgeTetCount, totalVol)
		calibrateEntropicMetric3D(star2, faceAreaVecs, faceAreas, faceTetCount, totalVol)
	}

	// Lower-dimensional positive fallbacks for free skeleton simplices with 0 incident tetrahedra
	edgeFaceCount := make([]int, n1)
	for fi := 0; fi < n2; fi++ {
		if faceTetCount[fi] == 0 {
			area := faceAreas[fi]
			star2[fi] = 1.0 / area
			f := faces[fi]
			star0[f[0]] += area / 3.0
			star0[f[1]] += area / 3.0
			star0[f[2]] += area / 3.0
			for m := 0; m < 3; m++ {
				ei := faceEdgeIdx[fi][m]
				if edgeTetCount[ei] == 0 {
					lSq := edgeLens[ei] * edgeLens[ei]
					star1[ei] += (2.0 * area) / (3.0 * lSq)
					edgeFaceCount[ei]++
				}
			}
		}
	}
	for ei := 0; ei < n1; ei++ {
		if edgeTetCount[ei] == 0 && edgeFaceCount[ei] == 0 {
			star1[ei] = 1.0 / math.Max(edgeLens[ei], 1e-6)
		}
	}
	for v := 0; v < n0; v++ {
		if star0[v] <= 1e-14 {
			var halfSum float64
			for _, adj := range vertAdj[v] {
				halfSum += 0.5 * edgeLens[adj.edgeIdx]
			}
			if halfSum > 1e-14 {
				star0[v] = halfSum
			} else {
				star0[v] = 1.0
			}
		}
	}

	return star0, star1, star2, star3
}

// calibrateEntropicMetric3D adjusts positive weights w[i] -> w[i] * exp(u_i^T Lambda u_i)
// for active volumetric simplices (incCount[i] > 0) so sum_i w[i] vec_i vec_i^T = targetVol * I_3
// while strictly guaranteeing w[i] > 0.
func calibrateEntropicMetric3D(
	w []float64,
	vecs [][3]float64,
	norms []float64,
	incCount []int,
	targetVol float64,
) {
	type item struct {
		idx int
		mu  float64
		phi [6]float64
	}
	items := make([]item, 0, len(w))
	for i := range w {
		if incCount[i] == 0 || w[i] <= 0 || norms[i] <= 1e-14 {
			continue
		}
		invN := 1.0 / norms[i]
		ux, uy, uz := vecs[i][0]*invN, vecs[i][1]*invN, vecs[i][2]*invN
		items = append(items, item{
			idx: i,
			mu:  w[i] * norms[i] * norms[i],
			phi: [6]float64{ux * ux, uy * uy, uz * uz, 2.0 * ux * uy, 2.0 * ux * uz, 2.0 * uy * uz},
		})
	}
	if len(items) < 6 {
		return
	}

	var lam [6]float64
	tau := [6]float64{targetVol, targetVol, targetVol, 0, 0, 0}

	evalObjGradHess := func(l [6]float64) (obj float64, grad [6]float64, hess [6][6]float64, maxGrad float64) {
		for r := 0; r < 6; r++ {
			grad[r] = -tau[r]
		}
		obj = -targetVol * (l[0] + l[1] + l[2])
		for _, it := range items {
			dot := l[0]*it.phi[0] + l[1]*it.phi[1] + l[2]*it.phi[2] +
				l[3]*it.phi[3] + l[4]*it.phi[4] + l[5]*it.phi[5]
			ew := it.mu * math.Exp(dot)
			obj += ew
			for r := 0; r < 6; r++ {
				ep := ew * it.phi[r]
				grad[r] += ep
				for s := r; s < 6; s++ {
					hess[r][s] += ep * it.phi[s]
				}
			}
		}
		for r := 0; r < 6; r++ {
			if a := math.Abs(grad[r]); a > maxGrad {
				maxGrad = a
			}
			for s := 0; s < r; s++ {
				hess[r][s] = hess[s][r]
			}
		}
		return
	}

	obj, grad, hess, initGrad := evalObjGradHess(lam)
	if initGrad <= 1e-14*targetVol {
		return
	}

	bestLam := lam
	bestGrad := initGrad

	for it := 0; it < 60; it++ {
		if bestGrad <= 1e-14*targetVol {
			break
		}
		step, ok := solveSPD6x6Neg(hess, grad, 1e-13*targetVol)
		if !ok {
			break
		}
		accepted := false
		alpha := 1.0
		for ls := 0; ls < 20; ls++ {
			var cand [6]float64
			withinBound := true
			for r := 0; r < 6; r++ {
				cand[r] = lam[r] + alpha*step[r]
				if math.Abs(cand[r]) > 40.0 {
					withinBound = false
					break
				}
			}
			if withinBound {
				cObj, cGrad, cHess, cMax := evalObjGradHess(cand)
				if cObj <= obj+1e-13*math.Max(1.0, math.Abs(obj)) || cMax < bestGrad {
					lam = cand
					obj = cObj
					grad = cGrad
					hess = cHess
					if cMax < bestGrad {
						bestGrad = cMax
						bestLam = cand
					}
					accepted = true
					break
				}
			}
			alpha *= 0.5
		}
		if !accepted {
			break
		}
	}

	if bestGrad < initGrad {
		for _, it := range items {
			dot := bestLam[0]*it.phi[0] + bestLam[1]*it.phi[1] + bestLam[2]*it.phi[2] +
				bestLam[3]*it.phi[3] + bestLam[4]*it.phi[4] + bestLam[5]*it.phi[5]
			w[it.idx] *= math.Exp(dot)
		}
	}
}

func solveSPD6x6Neg(h [6][6]float64, g [6]float64, pivotFloor float64) ([6]float64, bool) {
	var l [6][6]float64
	for i := 0; i < 6; i++ {
		for j := 0; j <= i; j++ {
			sum := h[i][j]
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= pivotFloor {
					return [6]float64{}, false
				}
				l[i][i] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	var y, x [6]float64
	for i := 0; i < 6; i++ {
		s := -g[i]
		for k := 0; k < i; k++ {
			s -= l[i][k] * y[k]
		}
		y[i] = s / l[i][i]
	}
	for i := 5; i >= 0; i-- {
		s := y[i]
		for k := i + 1; k < 6; k++ {
			s -= l[k][i] * x[k]
		}
		x[i] = s / l[i][i]
	}
	return x, true
}

// ============================================================================
// Canonical 3D Simplicial Mesh Generators (Cube, Solid Torus, Hollow Cavity)
// ============================================================================

// appendAlternating5Tets subdivides the hexahedral cell [v000..v111] at integer grid cell (i, j, k)
// into 5 positively-orientable tetrahedra whose square-face diagonals connect vertices with
// (I + J + K) even, guaranteeing 100% conforming shared faces across arbitrary cubical subcomplexes.
func appendAlternating5Tets(dst [][4]int, v [2][2][2]int, parity int) [][4]int {
	if parity%2 == 0 {
		// Cut off odd-parity corners (1,0,0), (0,1,0), (0,0,1), (1,1,1) + central regular tet
		return append(dst,
			[4]int{v[1][0][0], v[0][0][0], v[1][1][0], v[1][0][1]},
			[4]int{v[0][1][0], v[0][0][0], v[0][1][1], v[1][1][0]},
			[4]int{v[0][0][1], v[0][0][0], v[1][0][1], v[0][1][1]},
			[4]int{v[1][1][1], v[1][1][0], v[0][1][1], v[1][0][1]},
			[4]int{v[0][0][0], v[1][1][0], v[1][0][1], v[0][1][1]},
		)
	}
	// Cut off even-parity corners (0,0,0), (1,1,0), (1,0,1), (0,1,1) + central regular tet
	return append(dst,
		[4]int{v[0][0][0], v[1][0][0], v[0][1][0], v[0][0][1]},
		[4]int{v[1][1][0], v[1][0][0], v[1][1][1], v[0][1][0]},
		[4]int{v[1][0][1], v[1][0][0], v[0][0][1], v[1][1][1]},
		[4]int{v[0][1][1], v[0][1][0], v[1][1][1], v[0][0][1]},
		[4]int{v[1][0][0], v[0][1][0], v[0][0][1], v[1][1][1]},
	)
}

// appendFreudenthal6Tets subdivides a hexahedral cell [v000..v111] along its (0,0,0)->(1,1,1)
// main diagonal into 6 conforming Freudenthal/Kuhn tetrahedra (used when periodic toroidal seam is odd).
func appendFreudenthal6Tets(dst [][4]int, v [2][2][2]int) [][4]int {
	return append(dst,
		[4]int{v[0][0][0], v[1][0][0], v[1][1][0], v[1][1][1]},
		[4]int{v[0][0][0], v[1][0][0], v[1][0][1], v[1][1][1]},
		[4]int{v[0][0][0], v[0][1][0], v[1][1][0], v[1][1][1]},
		[4]int{v[0][0][0], v[0][1][0], v[0][1][1], v[1][1][1]},
		[4]int{v[0][0][0], v[0][0][1], v[1][0][1], v[1][1][1]},
		[4]int{v[0][0][0], v[0][0][1], v[0][1][1], v[1][1][1]},
	)
}

// BuildCubeTetrahedralComplex3D constructs a contractible 3D tetrahedral mesh on [0, 1]^3
// with nx * ny * nz hexahedral cells (5*nx*ny*nz tetrahedra, Betti = (1, 0, 0, 0), chi = 1).
func BuildCubeTetrahedralComplex3D(nx, ny, nz int) (*SimplicialComplex3D, error) {
	if nx < 1 || ny < 1 || nz < 1 || nx > 40 || ny > 40 || nz > 40 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	vid := func(i, j, k int) int {
		return (k*(ny+1)+j)*(nx+1) + i
	}
	verts := make([][3]float64, (nx+1)*(ny+1)*(nz+1))
	for k := 0; k <= nz; k++ {
		z := float64(k) / float64(nz)
		for j := 0; j <= ny; j++ {
			y := float64(j) / float64(ny)
			for i := 0; i <= nx; i++ {
				x := float64(i) / float64(nx)
				verts[vid(i, j, k)] = [3]float64{x, y, z}
			}
		}
	}
	tets := make([][4]int, 0, 5*nx*ny*nz)
	for k := 0; k < nz; k++ {
		for j := 0; j < ny; j++ {
			for i := 0; i < nx; i++ {
				var c [2][2][2]int
				for a := 0; a < 2; a++ {
					for b := 0; b < 2; b++ {
						for d := 0; d < 2; d++ {
							c[a][b][d] = vid(i+a, j+b, k+d)
						}
					}
				}
				tets = appendAlternating5Tets(tets, c, i+j+k)
			}
		}
	}
	return NewSimplicialComplex3D(verts, tets)
}

// BuildSolidTorusComplex3D constructs a 3D tetrahedral Solid Torus S^1 x D^2 around the z-axis
// with major radius R = 1.0, square cross-section [-0.32, 0.32]^2 subdivided into nCross x nCross cells,
// and nToroidal (>= 4) azimuthal segments (Betti = (1, 1, 0, 0), chi = V - E + F - T = 0).
func BuildSolidTorusComplex3D(nToroidal, nCross int) (*SimplicialComplex3D, error) {
	if nToroidal < 4 || nToroidal > 120 || nCross < 1 || nCross > 20 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	const majorR = 1.0
	const halfWidth = 0.32

	strideCross := (nCross + 1) * (nCross + 1)
	vid := func(i, j, k int) int {
		im := ((i % nToroidal) + nToroidal) % nToroidal
		return im*strideCross + k*(nCross+1) + j
	}

	verts := make([][3]float64, nToroidal*strideCross)
	dTheta := 2.0 * math.Pi / float64(nToroidal)
	for i := 0; i < nToroidal; i++ {
		theta := float64(i) * dTheta
		ct, st := math.Cos(theta), math.Sin(theta)
		for k := 0; k <= nCross; k++ {
			z := -halfWidth + 2.0*halfWidth*(float64(k)/float64(nCross))
			for j := 0; j <= nCross; j++ {
				u := -halfWidth + 2.0*halfWidth*(float64(j)/float64(nCross))
				r := majorR + u
				verts[vid(i, j, k)] = [3]float64{r * ct, r * st, z}
			}
		}
	}

	useAlt5 := nToroidal%2 == 0
	capPerCell := 6
	if useAlt5 {
		capPerCell = 5
	}
	tets := make([][4]int, 0, capPerCell*nToroidal*nCross*nCross)

	for i := 0; i < nToroidal; i++ {
		for k := 0; k < nCross; k++ {
			for j := 0; j < nCross; j++ {
				var c [2][2][2]int
				for a := 0; a < 2; a++ {
					for b := 0; b < 2; b++ {
						for d := 0; d < 2; d++ {
							c[a][b][d] = vid(i+a, j+b, k+d)
						}
					}
				}
				if useAlt5 {
					tets = appendAlternating5Tets(tets, c, i+j+k)
				} else {
					tets = appendFreudenthal6Tets(tets, c)
				}
			}
		}
	}
	return NewSimplicialComplex3D(verts, tets)
}

// BuildHollowCavityShellComplex3D constructs a 3D Hollow Cavitation Shell on [-1, 1]^3 with an excised
// interior cavity [-1 + 2/n, 1 - 2/n]^3 (homotopy equivalent to S^2 x [0, 1], Betti = (1, 0, 1, 0), chi = 2).
func BuildHollowCavityShellComplex3D(n int) (*SimplicialComplex3D, error) {
	if n < 3 || n > 20 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	isCavityCell := func(i, j, k int) bool {
		return i >= 1 && i <= n-2 && j >= 1 && j <= n-2 && k >= 1 && k <= n-2
	}

	// Retain only vertices incident to at least one shell cell (excludes strictly interior cavity nodes when n >= 4)
	rawUsed := make([]bool, (n+1)*(n+1)*(n+1))
	rawIdx := func(i, j, k int) int {
		return (k*(n+1)+j)*(n+1) + i
	}
	for k := 0; k < n; k++ {
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				if isCavityCell(i, j, k) {
					continue
				}
				for a := 0; a < 2; a++ {
					for b := 0; b < 2; b++ {
						for d := 0; d < 2; d++ {
							rawUsed[rawIdx(i+a, j+b, k+d)] = true
						}
					}
				}
			}
		}
	}

	remap := make([]int, len(rawUsed))
	var verts [][3]float64
	for k := 0; k <= n; k++ {
		z := -1.0 + 2.0*float64(k)/float64(n)
		for j := 0; j <= n; j++ {
			y := -1.0 + 2.0*float64(j)/float64(n)
			for i := 0; i <= n; i++ {
				r := rawIdx(i, j, k)
				if !rawUsed[r] {
					remap[r] = -1
					continue
				}
				remap[r] = len(verts)
				x := -1.0 + 2.0*float64(i)/float64(n)
				verts = append(verts, [3]float64{x, y, z})
			}
		}
	}

	var tets [][4]int
	for k := 0; k < n; k++ {
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				if isCavityCell(i, j, k) {
					continue
				}
				var c [2][2][2]int
				for a := 0; a < 2; a++ {
					for b := 0; b < 2; b++ {
						for d := 0; d < 2; d++ {
							c[a][b][d] = remap[rawIdx(i+a, j+b, k+d)]
						}
					}
				}
				tets = appendAlternating5Tets(tets, c, i+j+k)
			}
		}
	}
	return NewSimplicialComplex3D(verts, tets)
}

// ============================================================================
// 3D Cochain Derivatives (d0, d1, d2), Codifferentials (delta1, delta2, delta3),
// Hodge 1- and 2-Laplacians, Inner Products, and Geometric Cochain Helpers
// ============================================================================

// FindEdge returns the canonical edge index and relative orientation (+1 if u < v, -1 if u > v).
func (sc *SimplicialComplex3D) FindEdge(u, v int) (edgeIdx int, sign float64, ok bool) {
	if sc == nil || u == v {
		return -1, 0, false
	}
	sign = 1.0
	a, b := u, v
	if a > b {
		a, b = b, a
		sign = -1.0
	}
	idx, exists := sc.edgeMap[[2]int{a, b}]
	if !exists {
		return -1, 0, false
	}
	return idx, sign, true
}

// FindFace returns the canonical face index and permutation parity (+1 or -1) relative to [a, b, c].
func (sc *SimplicialComplex3D) FindFace(a, b, c int) (faceIdx int, sign float64, ok bool) {
	if sc == nil || a == b || b == c || a == c {
		return -1, 0, false
	}
	key, par := sort3WithParity(a, b, c)
	idx, exists := sc.faceMap[key]
	if !exists {
		return -1, 0, false
	}
	return idx, par, true
}

// ApplyD0 evaluates the discrete gradient d_0 : Omega^0 -> Omega^1, (d_0 f)[u,v] = f[v] - f[u].
func (sc *SimplicialComplex3D) ApplyD0(f []float64) ([]float64, error) {
	if sc == nil || len(f) != len(sc.Vertices) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Edges))
	for ei, e := range sc.Edges {
		out[ei] = f[e[1]] - f[e[0]]
	}
	return out, nil
}

// ApplyD1 evaluates the discrete curl d_1 : Omega^1 -> Omega^2 around each canonically oriented face.
func (sc *SimplicialComplex3D) ApplyD1(omega []float64) ([]float64, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Faces))
	for fi := range sc.Faces {
		ei := sc.FaceEdgeIndices[fi]
		es := sc.FaceEdgeSigns[fi]
		out[fi] = es[0]*omega[ei[0]] + es[1]*omega[ei[1]] + es[2]*omega[ei[2]]
	}
	return out, nil
}

// ApplyD2 evaluates the discrete divergence d_2 : Omega^2 -> Omega^3 across the outward boundary of each tetrahedron.
func (sc *SimplicialComplex3D) ApplyD2(flux []float64) ([]float64, error) {
	if sc == nil || len(flux) != len(sc.Faces) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Tetrahedra))
	for ti := range sc.Tetrahedra {
		fi := sc.TetFaceIndices[ti]
		fs := sc.TetFaceSigns[ti]
		out[ti] = fs[0]*flux[fi[0]] + fs[1]*flux[fi[1]] + fs[2]*flux[fi[2]] + fs[3]*flux[fi[3]]
	}
	return out, nil
}

// MatrixD1D0MaxAbs computes ||d_1 o d_0||_inf directly on the coboundary incidence operators,
// certifying exact algebraic cochain nilpotence d_1 o d_0 == 0 to machine zero.
func (sc *SimplicialComplex3D) MatrixD1D0MaxAbs() float64 {
	if sc == nil {
		return math.NaN()
	}
	var maxAbs float64
	for fi := range sc.Faces {
		ei := sc.FaceEdgeIndices[fi]
		es := sc.FaceEdgeSigns[fi]
		var verts [6]int
		var coeffs [6]float64
		cnt := 0
		add := func(v int, c float64) {
			for k := 0; k < cnt; k++ {
				if verts[k] == v {
					coeffs[k] += c
					return
				}
			}
			verts[cnt] = v
			coeffs[cnt] = c
			cnt++
		}
		for m := 0; m < 3; m++ {
			e := sc.Edges[ei[m]]
			s := es[m]
			add(e[0], -s)
			add(e[1], +s)
		}
		for k := 0; k < cnt; k++ {
			if a := math.Abs(coeffs[k]); a > maxAbs {
				maxAbs = a
			}
		}
	}
	return maxAbs
}

// MatrixD2D1MaxAbs computes ||d_2 o d_1||_inf directly on the coboundary incidence operators,
// certifying exact algebraic cochain nilpotence d_2 o d_1 == 0 to machine zero.
func (sc *SimplicialComplex3D) MatrixD2D1MaxAbs() float64 {
	if sc == nil {
		return math.NaN()
	}
	var maxAbs float64
	for ti := range sc.Tetrahedra {
		fi := sc.TetFaceIndices[ti]
		fs := sc.TetFaceSigns[ti]
		var edges [12]int
		var coeffs [12]float64
		cnt := 0
		add := func(e int, c float64) {
			for k := 0; k < cnt; k++ {
				if edges[k] == e {
					coeffs[k] += c
					return
				}
			}
			edges[cnt] = e
			coeffs[cnt] = c
			cnt++
		}
		for m := 0; m < 4; m++ {
			faceIdx := fi[m]
			sTet := fs[m]
			ei := sc.FaceEdgeIndices[faceIdx]
			es := sc.FaceEdgeSigns[faceIdx]
			for r := 0; r < 3; r++ {
				add(ei[r], sTet*es[r])
			}
		}
		for k := 0; k < cnt; k++ {
			if a := math.Abs(coeffs[k]); a > maxAbs {
				maxAbs = a
			}
		}
	}
	return maxAbs
}

// ApplyDelta1 evaluates delta_1 = star_0^{-1} d_0^T star_1 : Omega^1 -> Omega^0.
func (sc *SimplicialComplex3D) ApplyDelta1(omega []float64) ([]float64, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Vertices))
	for ei, e := range sc.Edges {
		fl := sc.Star1[ei] * omega[ei]
		out[e[0]] -= fl
		out[e[1]] += fl
	}
	for v := range out {
		out[v] /= sc.Star0[v]
	}
	return out, nil
}

// ApplyDelta2 evaluates delta_2 = star_1^{-1} d_1^T star_2 : Omega^2 -> Omega^1.
func (sc *SimplicialComplex3D) ApplyDelta2(flux []float64) ([]float64, error) {
	if sc == nil || len(flux) != len(sc.Faces) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Edges))
	for fi := range sc.Faces {
		dual := sc.Star2[fi] * flux[fi]
		ei := sc.FaceEdgeIndices[fi]
		es := sc.FaceEdgeSigns[fi]
		out[ei[0]] += es[0] * dual
		out[ei[1]] += es[1] * dual
		out[ei[2]] += es[2] * dual
	}
	for ei := range out {
		out[ei] /= sc.Star1[ei]
	}
	return out, nil
}

// ApplyDelta3 evaluates delta_3 = star_2^{-1} d_2^T star_3 : Omega^3 -> Omega^2.
func (sc *SimplicialComplex3D) ApplyDelta3(density []float64) ([]float64, error) {
	if sc == nil || len(density) != len(sc.Tetrahedra) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Faces))
	for ti := range sc.Tetrahedra {
		dual := sc.Star3[ti] * density[ti]
		fi := sc.TetFaceIndices[ti]
		fs := sc.TetFaceSigns[ti]
		out[fi[0]] += fs[0] * dual
		out[fi[1]] += fs[1] * dual
		out[fi[2]] += fs[2] * dual
		out[fi[3]] += fs[3] * dual
	}
	for fi := range out {
		out[fi] /= sc.Star2[fi]
	}
	return out, nil
}

// ApplyHodge1Laplacian evaluates Delta_1 = d_0 delta_1 + delta_2 d_1 : Omega^1 -> Omega^1.
func (sc *SimplicialComplex3D) ApplyHodge1Laplacian(omega []float64) ([]float64, error) {
	del1, err := sc.ApplyDelta1(omega)
	if err != nil {
		return nil, err
	}
	p0, err := sc.ApplyD0(del1)
	if err != nil {
		return nil, err
	}
	d1w, err := sc.ApplyD1(omega)
	if err != nil {
		return nil, err
	}
	p2, err := sc.ApplyDelta2(d1w)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(sc.Edges))
	for i := range out {
		out[i] = p0[i] + p2[i]
	}
	return out, nil
}

// ApplyHodge2Laplacian evaluates Delta_2 = d_1 delta_2 + delta_3 d_2 : Omega^2 -> Omega^2.
func (sc *SimplicialComplex3D) ApplyHodge2Laplacian(flux []float64) ([]float64, error) {
	del2, err := sc.ApplyDelta2(flux)
	if err != nil {
		return nil, err
	}
	p1, err := sc.ApplyD1(del2)
	if err != nil {
		return nil, err
	}
	d2f, err := sc.ApplyD2(flux)
	if err != nil {
		return nil, err
	}
	p3, err := sc.ApplyDelta3(d2f)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(sc.Faces))
	for i := range out {
		out[i] = p1[i] + p3[i]
	}
	return out, nil
}

// InnerProduct0 computes <a, b>_{star_0} = a^T star_0 b on Omega^0.
func (sc *SimplicialComplex3D) InnerProduct0(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star0 {
		sum += a[i] * sc.Star0[i] * b[i]
	}
	return sum
}

// InnerProduct1 computes <a, b>_{star_1} = a^T star_1 b on Omega^1.
func (sc *SimplicialComplex3D) InnerProduct1(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star1 {
		sum += a[i] * sc.Star1[i] * b[i]
	}
	return sum
}

// InnerProduct2 computes <a, b>_{star_2} = a^T star_2 b on Omega^2.
func (sc *SimplicialComplex3D) InnerProduct2(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star2 {
		sum += a[i] * sc.Star2[i] * b[i]
	}
	return sum
}

// InnerProduct3 computes <a, b>_{star_3} = a^T star_3 b on Omega^3.
func (sc *SimplicialComplex3D) InnerProduct3(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star3 {
		sum += a[i] * sc.Star3[i] * b[i]
	}
	return sum
}

// CycleCirculation integrates a discrete 1-form around a closed vertex loop [v_0, ..., v_{k-1}].
func (sc *SimplicialComplex3D) CycleCirculation(cycle []int, omega []float64) (float64, error) {
	if sc == nil || len(omega) != len(sc.Edges) || len(cycle) < 3 {
		return 0, ErrCochainDimensionMismatch
	}
	k := len(cycle)
	limit := k
	closedExplicit := cycle[0] == cycle[k-1]
	if closedExplicit {
		if k < 4 {
			return 0, ErrInvalidSimplicialComplex3D
		}
		limit = k - 1
	}
	var sum float64
	for i := 0; i < limit; i++ {
		u := cycle[i]
		v := cycle[(i+1)%k]
		if closedExplicit && i == limit-1 {
			v = cycle[k-1]
		}
		ei, sgn, ok := sc.FindEdge(u, v)
		if !ok {
			return 0, ErrInvalidSimplicialComplex3D
		}
		sum += sgn * omega[ei]
	}
	return sum, nil
}

// BoundaryFlux integrates a discrete 2-form Phi across the entire oriented boundary d(Omega) of the 3-complex.
func (sc *SimplicialComplex3D) BoundaryFlux(flux []float64) (float64, error) {
	if sc == nil || len(flux) != len(sc.Faces) {
		return 0, ErrCochainDimensionMismatch
	}
	var sum float64
	for idx, fi := range sc.BoundaryFaceIndices {
		sum += sc.BoundaryFaceSigns[idx] * flux[fi]
	}
	return sum, nil
}

// Azimuthal1Form3D evaluates the closed azimuthal 1-form d(theta) around the z-axis on every 1-simplex.
func Azimuthal1Form3D(sc *SimplicialComplex3D) ([]float64, error) {
	if sc == nil {
		return nil, ErrInvalidSimplicialComplex3D
	}
	omega := make([]float64, len(sc.Edges))
	for ei, e := range sc.Edges {
		p0, p1 := sc.Vertices[e[0]], sc.Vertices[e[1]]
		omega[ei] = math.Atan2(p0[0]*p1[1]-p0[1]*p1[0], p0[0]*p1[0]+p0[1]*p1[1])
	}
	return omega, nil
}

// SolidAngle2Form3D evaluates Van Oosterom & Strackee's exact subtended solid-angle 2-form around center
// on every canonically oriented 2-simplex (satisfying d_2 Phi == 0 on any tetrahedron not containing center,
// and integrating to 4*pi across any closed surface enclosing center).
func SolidAngle2Form3D(sc *SimplicialComplex3D, center [3]float64) ([]float64, error) {
	if sc == nil {
		return nil, ErrInvalidSimplicialComplex3D
	}
	flux := make([]float64, len(sc.Faces))
	for fi, f := range sc.Faces {
		a := sub3(sc.Vertices[f[0]], center)
		b := sub3(sc.Vertices[f[1]], center)
		c := sub3(sc.Vertices[f[2]], center)
		ra, rb, rc := norm3(a), norm3(b), norm3(c)
		if ra <= 1e-14 || rb <= 1e-14 || rc <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex3D
		}
		num := dot3(a, cross3(b, c))
		den := ra*rb*rc + dot3(a, b)*rc + dot3(b, c)*ra + dot3(c, a)*rb
		flux[fi] = 2.0 * math.Atan2(num, den)
	}
	return flux, nil
}

// InnerCavitySurfaceFlux3D integrates a discrete 2-form outward from the enclosed cavity of a hollow shell
// (selecting boundary faces strictly inside max(|x|,|y|,|z|) < outerHalfExtent - 1e-6 and orienting outward
// from the cavity interior).
func InnerCavitySurfaceFlux3D(sc *SimplicialComplex3D, flux []float64, outerHalfExtent float64) (float64, error) {
	if sc == nil || len(flux) != len(sc.Faces) {
		return 0, ErrCochainDimensionMismatch
	}
	var sum float64
	thresh := outerHalfExtent - 1e-5
	for idx, fi := range sc.BoundaryFaceIndices {
		f := sc.Faces[fi]
		cx := (sc.Vertices[f[0]][0] + sc.Vertices[f[1]][0] + sc.Vertices[f[2]][0]) / 3.0
		cy := (sc.Vertices[f[0]][1] + sc.Vertices[f[1]][1] + sc.Vertices[f[2]][1]) / 3.0
		cz := (sc.Vertices[f[0]][2] + sc.Vertices[f[1]][2] + sc.Vertices[f[2]][2]) / 3.0
		if math.Abs(cx) < thresh && math.Abs(cy) < thresh && math.Abs(cz) < thresh {
			// BoundaryFaceSigns points outward from the solid shell (into the cavity); negate for outward from cavity!
			sum -= sc.BoundaryFaceSigns[idx] * flux[fi]
		}
	}
	return sum, nil
}

// ============================================================================
// 3D Hodge-Helmholtz-Maxwell Decompositions on Omega^1 and Omega^2
// ============================================================================

// Hodge3D1FormResult certifies the 3D orthogonal decomposition omega = d_0 alpha + delta_2 beta + gamma.
type Hodge3D1FormResult struct {
	Exact                   []float64 `json:"exact"`
	Coexact                 []float64 `json:"coexact"`
	Harmonic                []float64 `json:"harmonic"`
	ScalarPotential0        []float64 `json:"scalar_potential_0"`
	CurlPotential2          []float64 `json:"curl_potential_2"`
	ReconstructionMaxErr    float64   `json:"reconstruction_max_err"`
	InnerExactCoexact       float64   `json:"inner_exact_coexact"`
	InnerExactHarmonic      float64   `json:"inner_exact_harmonic"`
	InnerCoexactHarmonic    float64   `json:"inner_coexact_harmonic"`
	EnergyTotalSq           float64   `json:"energy_total_sq"`
	EnergyExactSq           float64   `json:"energy_exact_sq"`
	EnergyCoexactSq         float64   `json:"energy_coexact_sq"`
	EnergyHarmonicSq        float64   `json:"energy_harmonic_sq"`
	PythagoreanEnergyErr    float64   `json:"pythagorean_energy_err"`
	HarmonicD1MaxErr        float64   `json:"harmonic_d1_max_err"`
	HarmonicDelta1MaxErr    float64   `json:"harmonic_delta1_max_err"`
	HarmonicLaplacianMaxErr float64   `json:"harmonic_laplacian_max_err"`
	CertifiedOrthogonal     bool      `json:"certified_orthogonal"`
}

// Hodge3D2FormResult certifies the 3D Maxwell flux decomposition Phi = d_1 A + delta_3 psi + h_2.
type Hodge3D2FormResult struct {
	ExactCurl               []float64 `json:"exact_curl"`
	CoexactDiv              []float64 `json:"coexact_div"`
	Harmonic                []float64 `json:"harmonic"`
	VectorPotential1        []float64 `json:"vector_potential_1"`
	VolumePotential3        []float64 `json:"volume_potential_3"`
	ReconstructionMaxErr    float64   `json:"reconstruction_max_err"`
	InnerExactCoexact       float64   `json:"inner_exact_coexact"`
	InnerExactHarmonic      float64   `json:"inner_exact_harmonic"`
	InnerCoexactHarmonic    float64   `json:"inner_coexact_harmonic"`
	EnergyTotalSq           float64   `json:"energy_total_sq"`
	EnergyExactSq           float64   `json:"energy_exact_sq"`
	EnergyCoexactSq         float64   `json:"energy_coexact_sq"`
	EnergyHarmonicSq        float64   `json:"energy_harmonic_sq"`
	PythagoreanEnergyErr    float64   `json:"pythagorean_energy_err"`
	HarmonicD2MaxErr        float64   `json:"harmonic_d2_max_err"`
	HarmonicDelta2MaxErr    float64   `json:"harmonic_delta2_max_err"`
	HarmonicLaplacianMaxErr float64   `json:"harmonic_laplacian_max_err"`
	CertifiedOrthogonal     bool      `json:"certified_orthogonal"`
}

func (sc *SimplicialComplex3D) init1FormFactors() {
	sc.once1Form.Do(func() {
		n0, n1, n2 := len(sc.Vertices), len(sc.Edges), len(sc.Faces)
		dof := make([]int, n0)
		for i := range dof {
			dof[i] = -1
		}
		nRed := 0
		for _, comp := range sc.Components {
			for idx := 1; idx < len(comp); idx++ {
				dof[comp[idx]] = nRed
				nRed++
			}
		}
		sc.dof0Map = dof
		sc.nRed0 = nRed

		if nRed > 0 && nRed <= 600 {
			mat0 := make([]float64, nRed*nRed)
			for ei, e := range sc.Edges {
				w := sc.Star1[ei]
				u, v := dof[e[0]], dof[e[1]]
				if u >= 0 {
					mat0[u*nRed+u] += w
				}
				if v >= 0 {
					mat0[v*nRed+v] += w
				}
				if u >= 0 && v >= 0 {
					mat0[u*nRed+v] -= w
					mat0[v*nRed+u] -= w
				}
			}
			sc.chol0 = factorSPSDPivotedCholesky(mat0, nRed)
		}

		if n2 > 0 && n2 <= 600 {
			edgeFaces := make([][]int, n1)
			edgeSigns := make([][]float64, n1)
			for fi := 0; fi < n2; fi++ {
				for m := 0; m < 3; m++ {
					ei := sc.FaceEdgeIndices[fi][m]
					sgn := sc.FaceEdgeSigns[fi][m]
					edgeFaces[ei] = append(edgeFaces[ei], fi)
					edgeSigns[ei] = append(edgeSigns[ei], sgn)
				}
			}
			mat2 := make([]float64, n2*n2)
			for ei := 0; ei < n1; ei++ {
				invW := 1.0 / sc.Star1[ei]
				fs := edgeFaces[ei]
				ss := edgeSigns[ei]
				for a := 0; a < len(fs); a++ {
					fa, sa := fs[a], ss[a]
					for b := 0; b < len(fs); b++ {
						fb, sb := fs[b], ss[b]
						mat2[fa*n2+fb] += invW * sa * sb
					}
				}
			}
			sc.cholD1 = factorSPSDPivotedCholesky(mat2, n2)
		}
	})
}

func (sc *SimplicialComplex3D) init2FormFactors() {
	sc.once2Form.Do(func() {
		n1, n2, n3 := len(sc.Edges), len(sc.Faces), len(sc.Tetrahedra)
		if n1 > 0 && n1 <= 600 && n2 > 0 {
			// M_1 = d_1^T star_2 d_1 (n1 x n1 SPSD)
			mat1 := make([]float64, n1*n1)
			for fi := 0; fi < n2; fi++ {
				w2 := sc.Star2[fi]
				ei := sc.FaceEdgeIndices[fi]
				es := sc.FaceEdgeSigns[fi]
				for a := 0; a < 3; a++ {
					ea, sa := ei[a], es[a]
					for b := 0; b < 3; b++ {
						eb, sb := ei[b], es[b]
						mat1[ea*n1+eb] += w2 * sa * sb
					}
				}
			}
			sc.cholCurl1 = factorSPSDPivotedCholesky(mat1, n1)
		}
		if n3 > 0 && n3 <= 600 {
			// M_3 = d_2 star_2^{-1} d_2^T (n3 x n3 SPD/SPSD)
			faceTets := make([][]int, n2)
			faceSigns := make([][]float64, n2)
			for ti := 0; ti < n3; ti++ {
				for m := 0; m < 4; m++ {
					fi := sc.TetFaceIndices[ti][m]
					sgn := sc.TetFaceSigns[ti][m]
					faceTets[fi] = append(faceTets[fi], ti)
					faceSigns[fi] = append(faceSigns[fi], sgn)
				}
			}
			mat3 := make([]float64, n3*n3)
			for fi := 0; fi < n2; fi++ {
				invW2 := 1.0 / sc.Star2[fi]
				ts := faceTets[fi]
				ss := faceSigns[fi]
				for a := 0; a < len(ts); a++ {
					ta, sa := ts[a], ss[a]
					for b := 0; b < len(ts); b++ {
						tb, sb := ts[b], ss[b]
						mat3[ta*n3+tb] += invW2 * sa * sb
					}
				}
			}
			sc.cholDiv3 = factorSPSDPivotedCholesky(mat3, n3)
		}
	})
}

// Decompose3D1Form splits any 3D edge 1-form omega = d_0 alpha + delta_2 beta + gamma into
// pairwise star_1-orthogonal exact gradient, coexact curl, and harmonic 1-cohomology (gamma in ker Delta_1).
func (sc *SimplicialComplex3D) Decompose3D1Form(omega []float64) (Hodge3D1FormResult, error) {
	return Decompose3D1Form(sc, omega)
}

// Decompose3D1Form computes the 3D orthogonal Hodge-Helmholtz-Maxwell decomposition of a 1-form omega.
func Decompose3D1Form(sc *SimplicialComplex3D, omega []float64) (Hodge3D1FormResult, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return Hodge3D1FormResult{}, ErrCochainDimensionMismatch
	}
	sc.init1FormFactors()
	n0, n1, n2 := len(sc.Vertices), len(sc.Edges), len(sc.Faces)

	// 1. Exact gradient component omega_exact = d_0 alpha
	alpha := make([]float64, n0)
	if sc.nRed0 > 0 {
		rhs0 := make([]float64, sc.nRed0)
		for ei, e := range sc.Edges {
			fl := sc.Star1[ei] * omega[ei]
			if d0 := sc.dof0Map[e[0]]; d0 >= 0 {
				rhs0[d0] -= fl
			}
			if d1 := sc.dof0Map[e[1]]; d1 >= 0 {
				rhs0[d1] += fl
			}
		}
		var alphaRed []float64
		if sc.chol0 != nil {
			alphaRed = sc.chol0.solve(rhs0)
		} else {
			applyL0 := func(x, dst []float64) {
				for i := range dst {
					dst[i] = 0
				}
				for ei, e := range sc.Edges {
					w := sc.Star1[ei]
					u, v := sc.dof0Map[e[0]], sc.dof0Map[e[1]]
					var xu, xv float64
					if u >= 0 {
						xu = x[u]
					}
					if v >= 0 {
						xv = x[v]
					}
					diff := w * (xv - xu)
					if u >= 0 {
						dst[u] -= diff
					}
					if v >= 0 {
						dst[v] += diff
					}
				}
			}
			diag0 := make([]float64, sc.nRed0)
			for ei, e := range sc.Edges {
				w := sc.Star1[ei]
				if u := sc.dof0Map[e[0]]; u >= 0 {
					diag0[u] += w
				}
				if v := sc.dof0Map[e[1]]; v >= 0 {
					diag0[v] += w
				}
			}
			alphaRed = solveJacobiPCG(applyL0, diag0, rhs0, 1e-15, 6*sc.nRed0+200)
		}
		for v := 0; v < n0; v++ {
			if d := sc.dof0Map[v]; d >= 0 {
				alpha[v] = alphaRed[d]
			}
		}
		for _, comp := range sc.Components {
			var mean float64
			for _, v := range comp {
				mean += alpha[v]
			}
			mean /= float64(len(comp))
			for _, v := range comp {
				alpha[v] -= mean
			}
		}
	}
	omegaExact, _ := sc.ApplyD0(alpha)

	// 2. Coexact curl component omega_coexact = delta_2 beta = star_1^{-1} d_1^T betaTilde
	omegaCoexact := make([]float64, n1)
	beta := make([]float64, n2)
	if n2 > 0 {
		d1w, _ := sc.ApplyD1(omega)
		if sliceMaxAbs3D(d1w) > 0 {
			var betaTilde []float64
			if sc.cholD1 != nil {
				betaTilde = sc.cholD1.solve(d1w)
			} else {
				tmpEdge := make([]float64, n1)
				applySPSD := func(x, dst []float64) {
					for i := range tmpEdge {
						tmpEdge[i] = 0
					}
					for fi := 0; fi < n2; fi++ {
						ei := sc.FaceEdgeIndices[fi]
						es := sc.FaceEdgeSigns[fi]
						xv := x[fi]
						tmpEdge[ei[0]] += es[0] * xv
						tmpEdge[ei[1]] += es[1] * xv
						tmpEdge[ei[2]] += es[2] * xv
					}
					for ei := range tmpEdge {
						tmpEdge[ei] /= sc.Star1[ei]
					}
					for fi := 0; fi < n2; fi++ {
						ei := sc.FaceEdgeIndices[fi]
						es := sc.FaceEdgeSigns[fi]
						dst[fi] = es[0]*tmpEdge[ei[0]] + es[1]*tmpEdge[ei[1]] + es[2]*tmpEdge[ei[2]]
					}
				}
				ones := make([]float64, n2)
				for i := range ones {
					ones[i] = 1.0
				}
				betaTilde = solveJacobiPCG(applySPSD, ones, d1w, 1e-14, 8*n2+400)
			}
			for fi := 0; fi < n2; fi++ {
				bt := betaTilde[fi]
				beta[fi] = bt / sc.Star2[fi]
				ei := sc.FaceEdgeIndices[fi]
				es := sc.FaceEdgeSigns[fi]
				omegaCoexact[ei[0]] += es[0] * bt
				omegaCoexact[ei[1]] += es[1] * bt
				omegaCoexact[ei[2]] += es[2] * bt
			}
			for ei := 0; ei < n1; ei++ {
				omegaCoexact[ei] /= sc.Star1[ei]
			}
		}
	}

	// 3. Harmonic 1-cohomology component gamma = omega - omega_exact - omega_coexact in ker(Delta_1)
	gamma := make([]float64, n1)
	var reconMax float64
	for i := 0; i < n1; i++ {
		gamma[i] = omega[i] - omegaExact[i] - omegaCoexact[i]
		recon := omegaExact[i] + omegaCoexact[i] + gamma[i]
		if e := math.Abs(omega[i] - recon); e > reconMax {
			reconMax = e
		}
	}

	ipExCo := sc.InnerProduct1(omegaExact, omegaCoexact)
	ipExHa := sc.InnerProduct1(omegaExact, gamma)
	ipCoHa := sc.InnerProduct1(omegaCoexact, gamma)

	eTot := sc.InnerProduct1(omega, omega)
	eEx := sc.InnerProduct1(omegaExact, omegaExact)
	eCo := sc.InnerProduct1(omegaCoexact, omegaCoexact)
	eHa := sc.InnerProduct1(gamma, gamma)
	pythErr := math.Abs(eTot - (eEx + eCo + eHa))

	d1Gamma, _ := sc.ApplyD1(gamma)
	del1Gamma, _ := sc.ApplyDelta1(gamma)
	lap1Gamma, _ := sc.ApplyHodge1Laplacian(gamma)

	d1Max := sliceMaxAbs3D(d1Gamma)
	del1Max := sliceMaxAbs3D(del1Gamma)
	lap1Max := sliceMaxAbs3D(lap1Gamma)

	scale := math.Max(1.0, eTot)
	certified := reconMax < 1e-9 &&
		math.Abs(ipExCo) < 1e-9*scale &&
		math.Abs(ipExHa) < 1e-9*scale &&
		math.Abs(ipCoHa) < 1e-9*scale &&
		pythErr < 1e-9*scale &&
		d1Max < 1e-9*math.Sqrt(scale) &&
		del1Max < 1e-9*math.Sqrt(scale)

	return Hodge3D1FormResult{
		Exact:                   omegaExact,
		Coexact:                 omegaCoexact,
		Harmonic:                gamma,
		ScalarPotential0:        alpha,
		CurlPotential2:          beta,
		ReconstructionMaxErr:    reconMax,
		InnerExactCoexact:       ipExCo,
		InnerExactHarmonic:      ipExHa,
		InnerCoexactHarmonic:    ipCoHa,
		EnergyTotalSq:           eTot,
		EnergyExactSq:           eEx,
		EnergyCoexactSq:         eCo,
		EnergyHarmonicSq:        eHa,
		PythagoreanEnergyErr:    pythErr,
		HarmonicD1MaxErr:        d1Max,
		HarmonicDelta1MaxErr:    del1Max,
		HarmonicLaplacianMaxErr: lap1Max,
		CertifiedOrthogonal:     certified,
	}, nil
}

// Decompose3D2Form splits any 3D face 2-form Phi = d_1 A + delta_3 psi + h_2 into
// pairwise star_2-orthogonal exact curl, coexact divergence potential, and harmonic 2-cohomology (h_2 in ker Delta_2).
func (sc *SimplicialComplex3D) Decompose3D2Form(flux []float64) (Hodge3D2FormResult, error) {
	return Decompose3D2Form(sc, flux)
}

// Decompose3D2Form computes the 3D orthogonal Maxwell Hodge decomposition of a face 2-form Phi.
func Decompose3D2Form(sc *SimplicialComplex3D, flux []float64) (Hodge3D2FormResult, error) {
	if sc == nil || len(flux) != len(sc.Faces) {
		return Hodge3D2FormResult{}, ErrCochainDimensionMismatch
	}
	sc.init2FormFactors()
	n1, n2, n3 := len(sc.Edges), len(sc.Faces), len(sc.Tetrahedra)

	// 1. Exact curl part Phi_exact = d_1 A via (d_1^T star_2 d_1) A = d_1^T star_2 Phi
	vecPotA := make([]float64, n1)
	if n1 > 0 && n2 > 0 {
		rhs1 := make([]float64, n1)
		for fi := 0; fi < n2; fi++ {
			dual := sc.Star2[fi] * flux[fi]
			ei := sc.FaceEdgeIndices[fi]
			es := sc.FaceEdgeSigns[fi]
			rhs1[ei[0]] += es[0] * dual
			rhs1[ei[1]] += es[1] * dual
			rhs1[ei[2]] += es[2] * dual
		}
		if sliceMaxAbs3D(rhs1) > 0 {
			if sc.cholCurl1 != nil {
				vecPotA = sc.cholCurl1.solve(rhs1)
			} else {
				tmpFace := make([]float64, n2)
				applyM1 := func(x, dst []float64) {
					for i := range dst {
						dst[i] = 0
					}
					for fi := 0; fi < n2; fi++ {
						ei := sc.FaceEdgeIndices[fi]
						es := sc.FaceEdgeSigns[fi]
						tmpFace[fi] = sc.Star2[fi] * (es[0]*x[ei[0]] + es[1]*x[ei[1]] + es[2]*x[ei[2]])
					}
					for fi := 0; fi < n2; fi++ {
						ei := sc.FaceEdgeIndices[fi]
						es := sc.FaceEdgeSigns[fi]
						tf := tmpFace[fi]
						dst[ei[0]] += es[0] * tf
						dst[ei[1]] += es[1] * tf
						dst[ei[2]] += es[2] * tf
					}
				}
				ones := make([]float64, n1)
				for i := range ones {
					ones[i] = 1.0
				}
				vecPotA = solveJacobiPCG(applyM1, ones, rhs1, 1e-14, 8*n1+400)
			}
		}
	}
	fluxExact, _ := sc.ApplyD1(vecPotA)

	// 2. Coexact divergence part Phi_coexact = delta_3 psi = star_2^{-1} d_2^T psiTilde
	fluxCoexact := make([]float64, n2)
	psi := make([]float64, n3)
	if n3 > 0 {
		d2Phi, _ := sc.ApplyD2(flux)
		if sliceMaxAbs3D(d2Phi) > 0 {
			var psiTilde []float64
			if sc.cholDiv3 != nil {
				psiTilde = sc.cholDiv3.solve(d2Phi)
			} else {
				tmpFace := make([]float64, n2)
				applyM3 := func(x, dst []float64) {
					for i := range tmpFace {
						tmpFace[i] = 0
					}
					for ti := 0; ti < n3; ti++ {
						fi := sc.TetFaceIndices[ti]
						fs := sc.TetFaceSigns[ti]
						xv := x[ti]
						tmpFace[fi[0]] += fs[0] * xv
						tmpFace[fi[1]] += fs[1] * xv
						tmpFace[fi[2]] += fs[2] * xv
						tmpFace[fi[3]] += fs[3] * xv
					}
					for fi := range tmpFace {
						tmpFace[fi] /= sc.Star2[fi]
					}
					for ti := 0; ti < n3; ti++ {
						fi := sc.TetFaceIndices[ti]
						fs := sc.TetFaceSigns[ti]
						dst[ti] = fs[0]*tmpFace[fi[0]] + fs[1]*tmpFace[fi[1]] + fs[2]*tmpFace[fi[2]] + fs[3]*tmpFace[fi[3]]
					}
				}
				diag3 := make([]float64, n3)
				for ti := 0; ti < n3; ti++ {
					fi := sc.TetFaceIndices[ti]
					diag3[ti] = 1.0/sc.Star2[fi[0]] + 1.0/sc.Star2[fi[1]] + 1.0/sc.Star2[fi[2]] + 1.0/sc.Star2[fi[3]]
				}
				psiTilde = solveJacobiPCG(applyM3, diag3, d2Phi, 1e-15, 6*n3+200)
			}
			for ti := 0; ti < n3; ti++ {
				pt := psiTilde[ti]
				psi[ti] = pt / sc.Star3[ti]
				fi := sc.TetFaceIndices[ti]
				fs := sc.TetFaceSigns[ti]
				fluxCoexact[fi[0]] += fs[0] * pt
				fluxCoexact[fi[1]] += fs[1] * pt
				fluxCoexact[fi[2]] += fs[2] * pt
				fluxCoexact[fi[3]] += fs[3] * pt
			}
			for fi := 0; fi < n2; fi++ {
				fluxCoexact[fi] /= sc.Star2[fi]
			}
		}
	}

	// 3. Harmonic 2-cohomology part h_2 = Phi - Phi_exact - Phi_coexact in ker(Delta_2)
	h2 := make([]float64, n2)
	var reconMax float64
	for i := 0; i < n2; i++ {
		h2[i] = flux[i] - fluxExact[i] - fluxCoexact[i]
		recon := fluxExact[i] + fluxCoexact[i] + h2[i]
		if e := math.Abs(flux[i] - recon); e > reconMax {
			reconMax = e
		}
	}

	ipExCo := sc.InnerProduct2(fluxExact, fluxCoexact)
	ipExHa := sc.InnerProduct2(fluxExact, h2)
	ipCoHa := sc.InnerProduct2(fluxCoexact, h2)

	eTot := sc.InnerProduct2(flux, flux)
	eEx := sc.InnerProduct2(fluxExact, fluxExact)
	eCo := sc.InnerProduct2(fluxCoexact, fluxCoexact)
	eHa := sc.InnerProduct2(h2, h2)
	pythErr := math.Abs(eTot - (eEx + eCo + eHa))

	d2H2, _ := sc.ApplyD2(h2)
	del2H2, _ := sc.ApplyDelta2(h2)
	lap2H2, _ := sc.ApplyHodge2Laplacian(h2)

	d2Max := sliceMaxAbs3D(d2H2)
	del2Max := sliceMaxAbs3D(del2H2)
	lap2Max := sliceMaxAbs3D(lap2H2)

	scale := math.Max(1.0, eTot)
	certified := reconMax < 1e-9 &&
		math.Abs(ipExCo) < 1e-9*scale &&
		math.Abs(ipExHa) < 1e-9*scale &&
		math.Abs(ipCoHa) < 1e-9*scale &&
		pythErr < 1e-9*scale &&
		d2Max < 1e-9*math.Sqrt(scale) &&
		del2Max < 1e-9*math.Sqrt(scale)

	return Hodge3D2FormResult{
		ExactCurl:               fluxExact,
		CoexactDiv:              fluxCoexact,
		Harmonic:                h2,
		VectorPotential1:        vecPotA,
		VolumePotential3:        psi,
		ReconstructionMaxErr:    reconMax,
		InnerExactCoexact:       ipExCo,
		InnerExactHarmonic:      ipExHa,
		InnerCoexactHarmonic:    ipCoHa,
		EnergyTotalSq:           eTot,
		EnergyExactSq:           eEx,
		EnergyCoexactSq:         eCo,
		EnergyHarmonicSq:        eHa,
		PythagoreanEnergyErr:    pythErr,
		HarmonicD2MaxErr:        d2Max,
		HarmonicDelta2MaxErr:    del2Max,
		HarmonicLaplacianMaxErr: lap2Max,
		CertifiedOrthogonal:     certified,
	}, nil
}

// ============================================================================
// Quantitative Application: 3D (Currency x Tenor x Credit-Tier) Arbitrage Cube
// ============================================================================

// CrossTenorCubeConfig parameterizes a 3D (Currency x Tenor x Credit-Tier) swap/basis quote complex.
// When Complex is nil, a toroidal 3D Solid-Torus lattice S^1_{currency} x [Tenor] x [CreditTier] is
// constructed automatically (modeling liquid adjacent cross-currency/tenor/credit swap desks with
// unquoted non-adjacent currency diagonals, yielding Betti_1 = 1).
type CrossTenorCubeConfig struct {
	Currencies  []string             `json:"currencies"`
	Tenors      []float64            `json:"tenors"`
	CreditTiers []string             `json:"credit_tiers"`
	Complex     *SimplicialComplex3D `json:"-"`
	// EdgeSpreads maps directed node pairs [u, v] (using NodeIndex3DCube(c, t, k)) to log-discount / basis flows.
	// Alternatively, Edge1Form may be supplied directly with len == len(Complex.Edges).
	EdgeSpreads map[[2]int]float64 `json:"-"`
	Edge1Form   []float64          `json:"edge_1form"`
}

// CrossTenorArbitrage3DReport summarizes the 3D Hodge-Helmholtz-Maxwell decomposition of cross-currency,
// cross-tenor, and credit-tier basis swap flows.
type CrossTenorArbitrage3DReport struct {
	Currencies                     []string             `json:"currencies"`
	Tenors                         []float64            `json:"tenors"`
	CreditTiers                    []string             `json:"credit_tiers"`
	Complex                        *SimplicialComplex3D `json:"complex"`
	Betti0                         int                  `json:"betti0"`
	Betti1                         int                  `json:"betti1"`
	Betti2                         int                  `json:"betti2"`
	Betti3                         int                  `json:"betti3"`
	Input1Form                     []float64            `json:"input_1form"`
	Decomposition                  Hodge3D1FormResult   `json:"decomposition"`
	DiscountPotentials             []float64            `json:"discount_potentials"`
	LocalButterflyCurlL2           float64              `json:"local_butterfly_curl_l2"`
	StructuralHarmonicArbitrageL2  float64              `json:"structural_harmonic_arbitrage_l2"`
	MaxLocalTriangleDiscrepancy    float64              `json:"max_local_triangle_discrepancy"`
	PrimaryCurrencyRingCirculation float64              `json:"primary_currency_ring_circulation"`
	HasLocalButterflyArbitrage     bool                 `json:"has_local_butterfly_arbitrage"`
	HasStructuralHarmonicArbitrage bool                 `json:"has_structural_harmonic_arbitrage"`
}

// NodeIndex3DCube returns the canonical vertex index in the 3D (Currency x Tenor x Credit-Tier) toroidal lattice.
func NodeIndex3DCube(ccyIdx, tenorIdx, creditIdx, numTenors, numCredits int) int {
	return ccyIdx*(numTenors*numCredits) + creditIdx*numTenors + tenorIdx
}

// BuildCrossTenorToroidalLattice3D constructs the 3D tetrahedral Solid-Torus lattice for
// (len(currencies) >= 4) x (len(tenors) >= 2) x (len(creditTiers) >= 2).
func BuildCrossTenorToroidalLattice3D(currencies []string, tenors []float64, creditTiers []string) (*SimplicialComplex3D, error) {
	nc, nt, nk := len(currencies), len(tenors), len(creditTiers)
	if nc < 4 || nt < 2 || nk < 2 {
		return nil, ErrInvalidSimplicialComplex3D
	}
	const majorR = 1.2
	const rSpan = 0.35

	verts := make([][3]float64, nc*nt*nk)
	dTheta := 2.0 * math.Pi / float64(nc)
	for c := 0; c < nc; c++ {
		theta := float64(c) * dTheta
		ct, st := math.Cos(theta), math.Sin(theta)
		for k := 0; k < nk; k++ {
			z := -rSpan + 2.0*rSpan*(float64(k)/float64(nk-1))
			for t := 0; t < nt; t++ {
				u := -rSpan + 2.0*rSpan*(float64(t)/float64(nt-1))
				r := majorR + u
				verts[NodeIndex3DCube(c, t, k, nt, nk)] = [3]float64{r * ct, r * st, z}
			}
		}
	}

	useAlt5 := nc%2 == 0
	var tets [][4]int
	for c := 0; c < nc; c++ {
		cn := (c + 1) % nc
		for k := 0; k < nk-1; k++ {
			for t := 0; t < nt-1; t++ {
				var cell [2][2][2]int
				for a := 0; a < 2; a++ {
					cc := c
					if a == 1 {
						cc = cn
					}
					for b := 0; b < 2; b++ {
						for d := 0; d < 2; d++ {
							cell[a][b][d] = NodeIndex3DCube(cc, t+b, k+d, nt, nk)
						}
					}
				}
				if useAlt5 {
					tets = appendAlternating5Tets(tets, cell, c+t+k)
				} else {
					tets = appendFreudenthal6Tets(tets, cell)
				}
			}
		}
	}
	return NewSimplicialComplex3D(verts, tets)
}

// Analyze3DCrossTenorArbitrageCube decomposes 3D (Currency x Tenor x Credit-Tier) swap/basis edge flows
// into arbitrage-free discount potentials (d_0 alpha), local triangular/butterfly desk curl (delta_2 beta),
// and non-local structural cross-tenor harmonic arbitrage (gamma in ker Delta_1).
func Analyze3DCrossTenorArbitrageCube(cfg CrossTenorCubeConfig) (CrossTenorArbitrage3DReport, error) {
	sc := cfg.Complex
	var err error
	if sc == nil {
		sc, err = BuildCrossTenorToroidalLattice3D(cfg.Currencies, cfg.Tenors, cfg.CreditTiers)
		if err != nil {
			return CrossTenorArbitrage3DReport{}, err
		}
	}
	if len(cfg.Edge1Form) == 0 && len(cfg.EdgeSpreads) == 0 {
		return CrossTenorArbitrage3DReport{}, ErrInvalidSimplicialComplex3D
	}

	omega := make([]float64, len(sc.Edges))
	if len(cfg.Edge1Form) > 0 {
		if len(cfg.Edge1Form) != len(sc.Edges) {
			return CrossTenorArbitrage3DReport{}, ErrCochainDimensionMismatch
		}
		copy(omega, cfg.Edge1Form)
	} else {
		for ei, e := range sc.Edges {
			u, v := e[0], e[1]
			fwd, hasFwd := cfg.EdgeSpreads[[2]int{u, v}]
			rev, hasRev := cfg.EdgeSpreads[[2]int{v, u}]
			switch {
			case hasFwd && hasRev:
				omega[ei] = 0.5 * (fwd - rev)
			case hasFwd:
				omega[ei] = fwd
			case hasRev:
				omega[ei] = -rev
			}
		}
	}

	decomp, err := Decompose3D1Form(sc, omega)
	if err != nil {
		return CrossTenorArbitrage3DReport{}, err
	}
	d1w, _ := sc.ApplyD1(omega)
	maxTri := sliceMaxAbs3D(d1w)
	curlL2 := math.Sqrt(math.Max(0, decomp.EnergyCoexactSq))
	harmL2 := math.Sqrt(math.Max(0, decomp.EnergyHarmonicSq))

	var ringCirc float64
	if len(cfg.Currencies) >= 4 && len(cfg.Tenors) >= 2 && len(cfg.CreditTiers) >= 2 &&
		len(sc.Vertices) == len(cfg.Currencies)*len(cfg.Tenors)*len(cfg.CreditTiers) {
		loop := make([]int, len(cfg.Currencies))
		for c := 0; c < len(cfg.Currencies); c++ {
			loop[c] = NodeIndex3DCube(c, 0, 0, len(cfg.Tenors), len(cfg.CreditTiers))
		}
		if circ, errC := sc.CycleCirculation(loop, decomp.Harmonic); errC == nil {
			ringCirc = circ
		}
	}

	return CrossTenorArbitrage3DReport{
		Currencies:                     append([]string(nil), cfg.Currencies...),
		Tenors:                         append([]float64(nil), cfg.Tenors...),
		CreditTiers:                    append([]string(nil), cfg.CreditTiers...),
		Complex:                        sc,
		Betti0:                         sc.Betti0,
		Betti1:                         sc.Betti1,
		Betti2:                         sc.Betti2,
		Betti3:                         sc.Betti3,
		Input1Form:                     omega,
		Decomposition:                  decomp,
		DiscountPotentials:             decomp.ScalarPotential0,
		LocalButterflyCurlL2:           curlL2,
		StructuralHarmonicArbitrageL2:  harmL2,
		MaxLocalTriangleDiscrepancy:    maxTri,
		PrimaryCurrencyRingCirculation: ringCirc,
		HasLocalButterflyArbitrage:     curlL2 > 1e-9,
		HasStructuralHarmonicArbitrage: harmL2 > 1e-9,
	}, nil
}

// ============================================================================
// Internal 3D Geometric, Modular Homology Rank, and SPSD Cholesky Helpers
// ============================================================================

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
	return math.Sqrt(a[0]*a[0] + a[1]*a[1] + a[2]*a[2])
}

func tetOrientDet3D(p0, p1, p2, p3 [3]float64) float64 {
	return dot3(sub3(p1, p0), cross3(sub3(p2, p0), sub3(p3, p0)))
}

func sort3WithParity(a, b, c int) ([3]int, float64) {
	sgn := 1.0
	if a > b {
		a, b = b, a
		sgn = -sgn
	}
	if b > c {
		b, c = c, b
		sgn = -sgn
	}
	if a > b {
		a, b = b, a
		sgn = -sgn
	}
	return [3]int{a, b, c}, sgn
}

func sort4Ints(a, b, c, d int) [4]int {
	arr := [4]int{a, b, c, d}
	for i := 0; i < 3; i++ {
		for j := i + 1; j < 4; j++ {
			if arr[i] > arr[j] {
				arr[i], arr[j] = arr[j], arr[i]
			}
		}
	}
	return arr
}

func triangleAcuteCircumcenter3D(q0, q1, q2 [3]float64) ([3]float64, bool) {
	e12 := sub3(q2, q1)
	e02 := sub3(q2, q0)
	e01 := sub3(q1, q0)
	a2 := dot3(e12, e12)
	b2 := dot3(e02, e02)
	c2 := dot3(e01, e01)
	w0 := a2 * (b2 + c2 - a2)
	w1 := b2 * (c2 + a2 - b2)
	w2 := c2 * (a2 + b2 - c2)
	sumW := w0 + w1 + w2
	if sumW <= 1e-24 {
		return [3]float64{}, false
	}
	floorW := 1e-6 * sumW
	if w0 <= floorW || w1 <= floorW || w2 <= floorW {
		return [3]float64{}, false
	}
	inv := 1.0 / sumW
	return [3]float64{
		(w0*q0[0] + w1*q1[0] + w2*q2[0]) * inv,
		(w0*q0[1] + w1*q1[1] + w2*q2[1]) * inv,
		(w0*q0[2] + w1*q1[2] + w2*q2[2]) * inv,
	}, true
}

func tetWellCenteredCircumcenter3D(p0, p1, p2, p3 [3]float64, vol float64) ([3]float64, bool) {
	u1 := sub3(p1, p0)
	u2 := sub3(p2, p0)
	u3 := sub3(p3, p0)
	det := 6.0 * vol // dot3(u1, cross3(u2, u3)) > 0
	if det <= 1e-24 {
		return [3]float64{}, false
	}
	r1 := 0.5 * dot3(u1, u1)
	r2 := 0.5 * dot3(u2, u2)
	r3 := 0.5 * dot3(u3, u3)

	// Solve [u1^T; u2^T; u3^T] delta = [r1; r2; r3] using exact reciprocal basis vectors
	c23 := cross3(u2, u3)
	c31 := cross3(u3, u1)
	c12 := cross3(u1, u2)
	invDet := 1.0 / det
	delta := [3]float64{
		(r1*c23[0] + r2*c31[0] + r3*c12[0]) * invDet,
		(r1*c23[1] + r2*c31[1] + r3*c12[1]) * invDet,
		(r1*c23[2] + r2*c31[2] + r3*c12[2]) * invDet,
	}

	// Barycentric coordinates of p0 + delta in [p0, p1, p2, p3]: [u1, u2, u3] * [mu1, mu2, mu3]^T = delta
	mu1 := dot3(delta, c23) * invDet
	mu2 := dot3(delta, c31) * invDet
	mu3 := dot3(delta, c12) * invDet
	mu0 := 1.0 - mu1 - mu2 - mu3
	const eps = 1e-5
	if mu0 <= eps || mu1 <= eps || mu2 <= eps || mu3 <= eps {
		return [3]float64{}, false
	}
	return [3]float64{p0[0] + delta[0], p0[1] + delta[1], p0[2] + delta[2]}, true
}

func sliceMaxAbs3D(s []float64) float64 {
	var m float64
	for _, v := range s {
		if a := math.Abs(v); a > m {
			m = a
		}
	}
	return m
}

const homologyPrimeP int64 = 1000000007

func modInvPrime(a int64) int64 {
	a = ((a % homologyPrimeP) + homologyPrimeP) % homologyPrimeP
	res := int64(1)
	exp := homologyPrimeP - 2
	base := a
	for exp > 0 {
		if exp&1 == 1 {
			res = (res * base) % homologyPrimeP
		}
		base = (base * base) % homologyPrimeP
		exp >>= 1
	}
	return res
}

type sparseModEntry struct {
	col int
	val int64
}

func exactRankSparseModP(numCols int, rows [][]sparseModEntry) int {
	pivRow := make([][]sparseModEntry, numCols)
	rank := 0
	for _, raw := range rows {
		cur := make([]sparseModEntry, 0, len(raw))
		for _, e := range raw {
			v := ((e.val % homologyPrimeP) + homologyPrimeP) % homologyPrimeP
			if v != 0 {
				cur = append(cur, sparseModEntry{col: e.col, val: v})
			}
		}
		sort.Slice(cur, func(i, j int) bool { return cur[i].col < cur[j].col })

		for len(cur) > 0 {
			leadCol := cur[0].col
			leadVal := cur[0].val
			piv := pivRow[leadCol]
			if piv == nil {
				inv := modInvPrime(leadVal)
				for k := range cur {
					cur[k].val = (cur[k].val * inv) % homologyPrimeP
				}
				pivRow[leadCol] = cur
				rank++
				break
			}
			// cur <- cur - leadVal * piv (piv[0].val == 1)
			merged := make([]sparseModEntry, 0, len(cur)+len(piv))
			i, j := 1, 1
			for i < len(cur) && j < len(piv) {
				if cur[i].col < piv[j].col {
					merged = append(merged, cur[i])
					i++
				} else if piv[j].col < cur[i].col {
					v := (homologyPrimeP - (leadVal*piv[j].val)%homologyPrimeP) % homologyPrimeP
					if v != 0 {
						merged = append(merged, sparseModEntry{col: piv[j].col, val: v})
					}
					j++
				} else {
					v := (cur[i].val - (leadVal*piv[j].val)%homologyPrimeP + homologyPrimeP) % homologyPrimeP
					if v != 0 {
						merged = append(merged, sparseModEntry{col: cur[i].col, val: v})
					}
					i++
					j++
				}
			}
			for ; i < len(cur); i++ {
				merged = append(merged, cur[i])
			}
			for ; j < len(piv); j++ {
				v := (homologyPrimeP - (leadVal*piv[j].val)%homologyPrimeP) % homologyPrimeP
				if v != 0 {
					merged = append(merged, sparseModEntry{col: piv[j].col, val: v})
				}
			}
			cur = merged
		}
	}
	return rank
}

func exactRankD1ModP(n1 int, faceEdges [][3]int, faceSigns [][3]float64) int {
	rows := make([][]sparseModEntry, len(faceEdges))
	for fi := range faceEdges {
		r := make([]sparseModEntry, 3)
		for m := 0; m < 3; m++ {
			v := int64(1)
			if faceSigns[fi][m] < 0 {
				v = -1
			}
			r[m] = sparseModEntry{col: faceEdges[fi][m], val: v}
		}
		rows[fi] = r
	}
	return exactRankSparseModP(n1, rows)
}

func exactRankD2ModP(n2 int, tetFaces [][4]int, tetSigns [][4]float64) int {
	if len(tetFaces) == 0 {
		return 0
	}
	rows := make([][]sparseModEntry, len(tetFaces))
	for ti := range tetFaces {
		r := make([]sparseModEntry, 4)
		for m := 0; m < 4; m++ {
			v := int64(1)
			if tetSigns[ti][m] < 0 {
				v = -1
			}
			r[m] = sparseModEntry{col: tetFaces[ti][m], val: v}
		}
		rows[ti] = r
	}
	return exactRankSparseModP(n2, rows)
}

// factorSPSDPivotedCholesky computes a complete diagonal-pivoted Cholesky factorization of an n x n
// Symmetric Positive Semi-Definite (SPSD) matrix A, automatically isolating a full-rank SPD basis
// of size rank = rank(A) and eliminating gauge-nullspace directions cleanly.
func factorSPSDPivotedCholesky(a []float64, n int) *spsdCholeskyFactor {
	if n == 0 {
		return &spsdCholeskyFactor{}
	}
	m := make([]float64, n*n)
	copy(m, a)
	lFull := make([]float64, n*n)
	perm := make([]int, n)
	for i := 0; i < n; i++ {
		perm[i] = i
	}

	var maxDiag0 float64
	for i := 0; i < n; i++ {
		if d := m[i*n+i]; d > maxDiag0 {
			maxDiag0 = d
		}
	}
	if maxDiag0 <= 1e-30 {
		return &spsdCholeskyFactor{n: n, rank: 0, perm: perm}
	}
	tol := 1e-12 * maxDiag0
	rank := 0

	for k := 0; k < n; k++ {
		piv := k
		bestD := m[k*n+k]
		for i := k + 1; i < n; i++ {
			if d := m[i*n+i]; d > bestD {
				bestD = d
				piv = i
			}
		}
		if bestD <= tol {
			break
		}
		if piv != k {
			perm[k], perm[piv] = perm[piv], perm[k]
			// Swap rows k and piv in active Schur complement m[:, k..n-1] and cols k and piv in m[k..n-1, :]
			for j := k; j < n; j++ {
				m[k*n+j], m[piv*n+j] = m[piv*n+j], m[k*n+j]
			}
			for i := k; i < n; i++ {
				m[i*n+k], m[i*n+piv] = m[i*n+piv], m[i*n+k]
			}
			// Swap already-computed Cholesky rows k and piv for columns 0..k-1
			for j := 0; j < k; j++ {
				lFull[k*n+j], lFull[piv*n+j] = lFull[piv*n+j], lFull[k*n+j]
			}
		}

		diagSqrt := math.Sqrt(bestD)
		lFull[k*n+k] = diagSqrt
		invD := 1.0 / diagSqrt
		for i := k + 1; i < n; i++ {
			lFull[i*n+k] = m[i*n+k] * invD
		}
		for i := k + 1; i < n; i++ {
			lik := lFull[i*n+k]
			if lik == 0 {
				continue
			}
			rowI := i * n
			for j := k + 1; j <= i; j++ {
				val := m[rowI+j] - lik*lFull[j*n+k]
				m[rowI+j] = val
				m[j*n+i] = val
			}
		}
		rank++
	}

	l := make([]float64, rank*rank)
	subA := make([]float64, rank*rank)
	for i := 0; i < rank; i++ {
		pi := perm[i]
		for j := 0; j <= i; j++ {
			l[i*rank+j] = lFull[i*n+j]
		}
		for j := 0; j < rank; j++ {
			subA[i*rank+j] = a[pi*n+perm[j]]
		}
	}

	return &spsdCholeskyFactor{
		n:    n,
		rank: rank,
		perm: perm[:rank],
		l:    l,
		subA: subA,
	}
}

func (f *spsdCholeskyFactor) solve(b []float64) []float64 {
	x := make([]float64, f.n)
	r := f.rank
	if r == 0 {
		return x
	}
	rhs := make([]float64, r)
	for i := 0; i < r; i++ {
		rhs[i] = b[f.perm[i]]
	}

	y := make([]float64, r)
	xp := make([]float64, r)
	triSolve := func(in, out []float64) {
		for i := 0; i < r; i++ {
			s := in[i]
			row := i * r
			for k := 0; k < i; k++ {
				s -= f.l[row+k] * y[k]
			}
			y[i] = s / f.l[row+i]
		}
		for i := r - 1; i >= 0; i-- {
			s := y[i]
			for k := i + 1; k < r; k++ {
				s -= f.l[k*r+i] * out[k]
			}
			out[i] = s / f.l[i*r+i]
		}
	}

	triSolve(rhs, xp)

	// One iterative refinement pass on the full-rank SPD pivot submatrix
	res := make([]float64, r)
	dx := make([]float64, r)
	for i := 0; i < r; i++ {
		var ax float64
		row := i * r
		for j := 0; j < r; j++ {
			ax += f.subA[row+j] * xp[j]
		}
		res[i] = rhs[i] - ax
	}
	triSolve(res, dx)
	for i := 0; i < r; i++ {
		x[f.perm[i]] = xp[i] + dx[i]
	}
	return x
}
