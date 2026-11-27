package fem

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInvalidSimplicialComplex is returned when vertices, edges, or triangles violate 2D simplicial invariants.
	ErrInvalidSimplicialComplex = errors.New("fem: invalid 2D simplicial complex topology or geometry")
	// ErrCochainDimensionMismatch is returned when a discrete k-form slice length does not match the k-simplex count.
	ErrCochainDimensionMismatch = errors.New("fem: discrete cochain length does not match simplex dimension")
)

type decAdjEdge struct {
	edgeIdx int
	toVert  int
	sign    float64 // +1 if canonical edge is (v, toVert), -1 if (toVert, v)
}

// SimplicialComplex2D represents an oriented 2D simplicial complex K = (V, E, F) equipped with
// strictly positive-definite Discrete Exterior Calculus (DEC) Hodge star operators.
//
//   - Vertices (0-simplices): N0 points in R^2.
//   - Edges (1-simplices): N1 canonically oriented edges [2]int{u, v} with u < v, sorted lexicographically.
//   - Triangles (2-simplices): N2 counter-clockwise oriented triangles [3]int{i0, i1, i2}.
type SimplicialComplex2D struct {
	Vertices            [][2]float64   `json:"vertices"`
	Edges               [][2]int       `json:"edges"`
	Triangles           [][3]int       `json:"triangles"`
	TriangleEdgeIndices [][3]int       `json:"triangle_edge_indices"`
	TriangleEdgeSigns   [][3]float64   `json:"triangle_edge_signs"`
	TriangleAreas       []float64      `json:"triangle_areas"`
	EdgeLengths         []float64      `json:"edge_lengths"`
	Star0               []float64      `json:"star0"` // dual Voronoi/mixed-barycentric cell areas (> 0)
	Star1               []float64      `json:"star1"` // circumcentric cotangent |e*|/|e| with positive fallback (> 0)
	Star2               []float64      `json:"star2"` // inverse primal triangle areas 1/|f| (> 0)
	Betti0              int            `json:"betti0"`
	Betti1              int            `json:"betti1"`
	EulerCharacteristic int            `json:"euler_characteristic"`
	Components          [][]int        `json:"components"`
	edgeMap             map[[2]int]int // canonical [min, max] -> edge index
	vertAdj             [][]decAdjEdge // sparse 1-skeleton incidence per vertex
}

// NewSimplicialComplex2D constructs and validates an oriented 2D simplicial complex from 0-simplices,
// optional explicit 1-simplices, and 2-simplices. All boundary edges of triangles are automatically
// included to enforce simplicial closure, edges are canonically oriented (u < v) and sorted, and
// triangles are canonically oriented counter-clockwise in R^2.
func NewSimplicialComplex2D(vertices [][2]float64, edges [][2]int, triangles [][3]int) (*SimplicialComplex2D, error) {
	n0 := len(vertices)
	if n0 < 2 {
		return nil, ErrInvalidSimplicialComplex
	}
	verts := make([][2]float64, n0)
	for i, p := range vertices {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsInf(p[0], 0) || math.IsInf(p[1], 0) {
			return nil, ErrInvalidSimplicialComplex
		}
		verts[i] = p
	}

	edgeSet := make(map[[2]int]struct{}, len(edges)+3*len(triangles))
	addCanonicalEdge := func(u, v int) error {
		if u < 0 || u >= n0 || v < 0 || v >= n0 || u == v {
			return ErrInvalidSimplicialComplex
		}
		if u > v {
			u, v = v, u
		}
		edgeSet[[2]int{u, v}] = struct{}{}
		return nil
	}

	for _, e := range edges {
		if err := addCanonicalEdge(e[0], e[1]); err != nil {
			return nil, err
		}
	}

	seenTri := make(map[[3]int]struct{}, len(triangles))
	tris := make([][3]int, 0, len(triangles))
	triAreas := make([]float64, 0, len(triangles))

	for _, t := range triangles {
		a, b, c := t[0], t[1], t[2]
		if a < 0 || a >= n0 || b < 0 || b >= n0 || c < 0 || c >= n0 {
			return nil, ErrInvalidSimplicialComplex
		}
		if a == b || b == c || a == c {
			return nil, ErrInvalidSimplicialComplex
		}
		key := [3]int{a, b, c}
		if key[0] > key[1] {
			key[0], key[1] = key[1], key[0]
		}
		if key[1] > key[2] {
			key[1], key[2] = key[2], key[1]
		}
		if key[0] > key[1] {
			key[0], key[1] = key[1], key[0]
		}
		if _, dup := seenTri[key]; dup {
			continue
		}
		seenTri[key] = struct{}{}

		p0, p1, p2 := verts[a], verts[b], verts[c]
		detJ := (p1[0]-p0[0])*(p2[1]-p0[1]) - (p2[0]-p0[0])*(p1[1]-p0[1])
		if math.Abs(detJ) <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex
		}
		// Canonicalize to counter-clockwise orientation (detJ > 0)
		if detJ < 0 {
			b, c = c, b
			detJ = -detJ
		}
		area := 0.5 * detJ
		tris = append(tris, [3]int{a, b, c})
		triAreas = append(triAreas, area)

		_ = addCanonicalEdge(a, b)
		_ = addCanonicalEdge(b, c)
		_ = addCanonicalEdge(c, a)
	}

	if len(edgeSet) == 0 {
		return nil, ErrInvalidSimplicialComplex
	}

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
	n2 := len(tris)
	edgeMap := make(map[[2]int]int, n1)
	edgeLengths := make([]float64, n1)
	vertAdj := make([][]decAdjEdge, n0)

	for idx, e := range canonEdges {
		edgeMap[e] = idx
		dx := verts[e[1]][0] - verts[e[0]][0]
		dy := verts[e[1]][1] - verts[e[0]][1]
		length := math.Hypot(dx, dy)
		if length <= 1e-14 {
			return nil, ErrInvalidSimplicialComplex
		}
		edgeLengths[idx] = length
		vertAdj[e[0]] = append(vertAdj[e[0]], decAdjEdge{edgeIdx: idx, toVert: e[1], sign: 1.0})
		vertAdj[e[1]] = append(vertAdj[e[1]], decAdjEdge{edgeIdx: idx, toVert: e[0], sign: -1.0})
	}

	// Build triangle boundary coboundary incidence and Hodge star operators
	triEdgeIdx := make([][3]int, n2)
	triEdgeSgn := make([][3]float64, n2)
	star0 := make([]float64, n0)
	star1Cot := make([]float64, n1)
	star1Bary := make([]float64, n1)
	star1IncidentTris := make([]int, n1)
	star2 := make([]float64, n2)

	lookupEdge := func(u, v int) (int, float64) {
		if u < v {
			return edgeMap[[2]int{u, v}], 1.0
		}
		return edgeMap[[2]int{v, u}], -1.0
	}

	for ti, t := range tris {
		i0, i1, i2 := t[0], t[1], t[2]
		area := triAreas[ti]
		star2[ti] = 1.0 / area

		// CCW boundary of [i0, i1, i2] is (i0 -> i1) + (i1 -> i2) + (i2 -> i0)
		e01, s01 := lookupEdge(i0, i1)
		e12, s12 := lookupEdge(i1, i2)
		e20, s20 := lookupEdge(i2, i0)
		triEdgeIdx[ti] = [3]int{e01, e12, e20}
		triEdgeSgn[ti] = [3]float64{s01, s12, s20}

		p0, p1, p2 := verts[i0], verts[i1], verts[i2]
		// Vectors from opposite vertices:
		// At i0 (opposite edge e12): u = p1 - p0, v = p2 - p0
		cot0 := ((p1[0]-p0[0])*(p2[0]-p0[0]) + (p1[1]-p0[1])*(p2[1]-p0[1])) / (2.0 * area)
		// At i1 (opposite edge e20): u = p2 - p1, v = p0 - p1
		cot1 := ((p2[0]-p1[0])*(p0[0]-p1[0]) + (p2[1]-p1[1])*(p0[1]-p1[1])) / (2.0 * area)
		// At i2 (opposite edge e01): u = p0 - p2, v = p1 - p2
		cot2 := ((p0[0]-p2[0])*(p1[0]-p2[0]) + (p0[1]-p2[1])*(p1[1]-p2[1])) / (2.0 * area)

		l01Sq := edgeLengths[e01] * edgeLengths[e01]
		l12Sq := edgeLengths[e12] * edgeLengths[e12]
		l20Sq := edgeLengths[e20] * edgeLengths[e20]

		// Star0: Meyer et al. (2003) mixed circumcentric Voronoi / barycentric dual cell area (> 0)
		if cot0 > 0 && cot1 > 0 && cot2 > 0 {
			star0[i0] += 0.125 * (l01Sq*cot2 + l20Sq*cot1)
			star0[i1] += 0.125 * (l12Sq*cot0 + l01Sq*cot2)
			star0[i2] += 0.125 * (l20Sq*cot1 + l12Sq*cot0)
		} else if cot0 <= 0 {
			star0[i0] += 0.5 * area
			star0[i1] += 0.25 * area
			star0[i2] += 0.25 * area
		} else if cot1 <= 0 {
			star0[i1] += 0.5 * area
			star0[i0] += 0.25 * area
			star0[i2] += 0.25 * area
		} else {
			star0[i2] += 0.5 * area
			star0[i0] += 0.25 * area
			star0[i1] += 0.25 * area
		}

		// Star1: circumcentric dual/primal ratio 0.5 * cot(theta_opp) plus positive barycentric reference 2*A/(3*|e|^2)
		star1Cot[e12] += 0.5 * cot0
		star1Bary[e12] += (2.0 * area) / (3.0 * l12Sq)
		star1IncidentTris[e12]++

		star1Cot[e20] += 0.5 * cot1
		star1Bary[e20] += (2.0 * area) / (3.0 * l20Sq)
		star1IncidentTris[e20]++

		star1Cot[e01] += 0.5 * cot2
		star1Bary[e01] += (2.0 * area) / (3.0 * l01Sq)
		star1IncidentTris[e01]++
	}

	// Ensure strictly positive Star0 on vertices that belong only to free 1D edges (e.g. network holes)
	for v := 0; v < n0; v++ {
		if star0[v] <= 1e-14 {
			var halfLenSum float64
			for _, adj := range vertAdj[v] {
				halfLenSum += 0.5 * edgeLengths[adj.edgeIdx]
			}
			if halfLenSum > 1e-14 {
				star0[v] = halfLenSum
			} else {
				star0[v] = 1.0
			}
		}
	}

	// Finalize strictly positive Star1 (> 0)
	star1 := make([]float64, n1)
	for eIdx := 0; eIdx < n1; eIdx++ {
		if star1IncidentTris[eIdx] == 0 {
			// Pure 1-skeleton edge (no incident 2-simplex)
			star1[eIdx] = 1.0 / math.Max(edgeLengths[eIdx], 1e-6)
			continue
		}
		floorVal := 0.25 * star1Bary[eIdx]
		if star1Cot[eIdx] >= floorVal {
			star1[eIdx] = star1Cot[eIdx]
		} else {
			star1[eIdx] = floorVal
		}
	}

	// Connected components of (V, E) via BFS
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

	betti0 := len(comps)
	euler := n0 - n1 + n2
	// For 2-complexes in R^2, beta_2 = 0 (no 3-simplices and planar embedding prevents closed 2-manifolds);
	// in general beta_1 = N1 - (N0 - beta_0) - rank(d_1). For planar/network complexes rank(d_1) = N2 - dim(ker(d_1^T)).
	betti1 := betti0 - euler
	if betti1 < 0 {
		betti1 = 0
	}

	return &SimplicialComplex2D{
		Vertices:            verts,
		Edges:               canonEdges,
		Triangles:           tris,
		TriangleEdgeIndices: triEdgeIdx,
		TriangleEdgeSigns:   triEdgeSgn,
		TriangleAreas:       triAreas,
		EdgeLengths:         edgeLengths,
		Star0:               star0,
		Star1:               star1,
		Star2:               star2,
		Betti0:              betti0,
		Betti1:              betti1,
		EulerCharacteristic: euler,
		Components:          comps,
		edgeMap:             edgeMap,
		vertAdj:             vertAdj,
	}, nil
}

// BuildPlanarGridComplex2D constructs a simply connected 2D simplicial mesh on [0, 1]^2
// with nx * ny cells (2*nx*ny counter-clockwise triangles, Betti0 = 1, Betti1 = 0).
func BuildPlanarGridComplex2D(nx, ny int) (*SimplicialComplex2D, error) {
	if nx < 1 || ny < 1 || nx > 200 || ny > 200 {
		return nil, ErrInvalidSimplicialComplex
	}
	verts := make([][2]float64, (nx+1)*(ny+1))
	for j := 0; j <= ny; j++ {
		y := float64(j) / float64(ny)
		for i := 0; i <= nx; i++ {
			x := float64(i) / float64(nx)
			verts[j*(nx+1)+i] = [2]float64{x, y}
		}
	}
	tris := make([][3]int, 0, 2*nx*ny)
	for j := 0; j < ny; j++ {
		for i := 0; i < nx; i++ {
			v00 := j*(nx+1) + i
			v10 := j*(nx+1) + (i + 1)
			v01 := (j+1)*(nx+1) + i
			v11 := (j+1)*(nx+1) + (i + 1)
			tris = append(tris, [3]int{v00, v10, v11}, [3]int{v00, v11, v01})
		}
	}
	return NewSimplicialComplex2D(verts, nil, tris)
}

// BuildPuncturedAnnulusComplex2D constructs a 2D simplicial mesh on the punctured annulus
// {(x, y) : r in [0.35, 1.0]} with a central topological hole (Betti0 = 1, Betti1 = 1, H^1 ~= R).
// Odd radial rings are staggered by half an angular sector to produce acute well-shaped triangles.
func BuildPuncturedAnnulusComplex2D(nRadial, nAngular int) (*SimplicialComplex2D, error) {
	if nRadial < 1 || nAngular < 3 || nRadial > 200 || nAngular > 400 {
		return nil, ErrInvalidSimplicialComplex
	}
	const rIn = 0.35
	const rOut = 1.0

	verts := make([][2]float64, (nRadial+1)*nAngular)
	dTheta := 2.0 * math.Pi / float64(nAngular)
	for i := 0; i <= nRadial; i++ {
		r := rIn + (float64(i)/float64(nRadial))*(rOut-rIn)
		offset := 0.0
		if i%2 == 1 {
			offset = 0.5 * dTheta
		}
		for j := 0; j < nAngular; j++ {
			theta := float64(j)*dTheta + offset
			verts[i*nAngular+j] = [2]float64{r * math.Cos(theta), r * math.Sin(theta)}
		}
	}

	tris := make([][3]int, 0, 2*nRadial*nAngular)
	for i := 0; i < nRadial; i++ {
		for j := 0; j < nAngular; j++ {
			jn := (j + 1) % nAngular
			v0 := i*nAngular + j
			v1 := i*nAngular + jn
			u0 := (i+1)*nAngular + j
			u1 := (i+1)*nAngular + jn
			if i%2 == 0 {
				// u0 sits angularly between v0 and v1
				tris = append(tris, [3]int{v0, v1, u0}, [3]int{v1, u1, u0})
			} else {
				// v0 sits angularly between u_{j} and u_{j+1} shifted back: u1 sits above v1
				tris = append(tris, [3]int{v0, u1, u0}, [3]int{v0, v1, u1})
			}
		}
	}
	return NewSimplicialComplex2D(verts, nil, tris)
}

// FindEdge returns the canonical edge index and relative orientation (+1 if u < v, -1 if u > v).
func (sc *SimplicialComplex2D) FindEdge(u, v int) (edgeIdx int, sign float64, ok bool) {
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

// ApplyD0 applies the discrete exterior derivative d_0 : Omega^0 -> Omega^1,
// evaluating (d_0 f)[e] = f[v_j] - f[v_i] on each canonically oriented edge e = (v_i, v_j).
func (sc *SimplicialComplex2D) ApplyD0(f []float64) ([]float64, error) {
	if sc == nil || len(f) != len(sc.Vertices) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Edges))
	for eIdx, e := range sc.Edges {
		out[eIdx] = f[e[1]] - f[e[0]]
	}
	return out, nil
}

// ApplyD1 applies the discrete exterior derivative d_1 : Omega^1 -> Omega^2,
// evaluating the oriented boundary circulation around each counter-clockwise 2-simplex.
func (sc *SimplicialComplex2D) ApplyD1(omega []float64) ([]float64, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Triangles))
	for ti := range sc.Triangles {
		ei := sc.TriangleEdgeIndices[ti]
		es := sc.TriangleEdgeSigns[ti]
		out[ti] = es[0]*omega[ei[0]] + es[1]*omega[ei[1]] + es[2]*omega[ei[2]]
	}
	return out, nil
}

// MatrixD1D0MaxAbs computes ||D_1 * D_0||_inf directly on the coboundary operators,
// verifying the exact topological chain identity d_1 o d_0 == 0 identically.
func (sc *SimplicialComplex2D) MatrixD1D0MaxAbs() float64 {
	if sc == nil {
		return math.NaN()
	}
	var maxAbs float64
	for ti := range sc.Triangles {
		ei := sc.TriangleEdgeIndices[ti]
		es := sc.TriangleEdgeSigns[ti]
		var accum [6]int
		var coeff [6]float64
		cnt := 0
		add := func(v int, c float64) {
			for k := 0; k < cnt; k++ {
				if accum[k] == v {
					coeff[k] += c
					return
				}
			}
			accum[cnt] = v
			coeff[cnt] = c
			cnt++
		}
		for m := 0; m < 3; m++ {
			edge := sc.Edges[ei[m]]
			sgn := es[m]
			add(edge[0], -sgn)
			add(edge[1], +sgn)
		}
		for k := 0; k < cnt; k++ {
			if a := math.Abs(coeff[k]); a > maxAbs {
				maxAbs = a
			}
		}
	}
	return maxAbs
}

// ApplyDelta1 applies the discrete codifferential delta_1 = star_0^{-1} d_0^T star_1 : Omega^1 -> Omega^0.
func (sc *SimplicialComplex2D) ApplyDelta1(omega []float64) ([]float64, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Vertices))
	for eIdx, e := range sc.Edges {
		flux := sc.Star1[eIdx] * omega[eIdx]
		out[e[0]] -= flux
		out[e[1]] += flux
	}
	for v := range out {
		out[v] /= sc.Star0[v]
	}
	return out, nil
}

// ApplyDelta2 applies the discrete codifferential delta_2 = star_1^{-1} d_1^T star_2 : Omega^2 -> Omega^1.
func (sc *SimplicialComplex2D) ApplyDelta2(beta []float64) ([]float64, error) {
	if sc == nil || len(beta) != len(sc.Triangles) {
		return nil, ErrCochainDimensionMismatch
	}
	out := make([]float64, len(sc.Edges))
	for ti := range sc.Triangles {
		dualVal := sc.Star2[ti] * beta[ti]
		ei := sc.TriangleEdgeIndices[ti]
		es := sc.TriangleEdgeSigns[ti]
		out[ei[0]] += es[0] * dualVal
		out[ei[1]] += es[1] * dualVal
		out[ei[2]] += es[2] * dualVal
	}
	for eIdx := range out {
		out[eIdx] /= sc.Star1[eIdx]
	}
	return out, nil
}

// ApplyHodge1Laplacian applies the discrete Hodge 1-Laplacian Delta_1 = d_0 delta_1 + delta_2 d_1 : Omega^1 -> Omega^1.
func (sc *SimplicialComplex2D) ApplyHodge1Laplacian(omega []float64) ([]float64, error) {
	del1, err := sc.ApplyDelta1(omega)
	if err != nil {
		return nil, err
	}
	exactPart, err := sc.ApplyD0(del1)
	if err != nil {
		return nil, err
	}
	d1w, err := sc.ApplyD1(omega)
	if err != nil {
		return nil, err
	}
	coexactPart, err := sc.ApplyDelta2(d1w)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(sc.Edges))
	for i := range out {
		out[i] = exactPart[i] + coexactPart[i]
	}
	return out, nil
}

// InnerProduct0 computes the Hodge star_0 inner product <a, b>_{star_0} on Omega^0.
func (sc *SimplicialComplex2D) InnerProduct0(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star0 {
		sum += a[i] * sc.Star0[i] * b[i]
	}
	return sum
}

// InnerProduct1 computes the Hodge star_1 inner product <a, b>_{star_1} on Omega^1.
func (sc *SimplicialComplex2D) InnerProduct1(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star1 {
		sum += a[i] * sc.Star1[i] * b[i]
	}
	return sum
}

// InnerProduct2 computes the Hodge star_2 inner product <a, b>_{star_2} on Omega^2.
func (sc *SimplicialComplex2D) InnerProduct2(a, b []float64) float64 {
	var sum float64
	for i := range sc.Star2 {
		sum += a[i] * sc.Star2[i] * b[i]
	}
	return sum
}

// CycleCirculation integrates a discrete 1-form around an ordered closed vertex loop [v_0, v_1, ..., v_{k-1}]
// (closing implicitly from v_{k-1} back to v_0 unless v_{k-1} == v_0).
func (sc *SimplicialComplex2D) CycleCirculation(cycle []int, form []float64) (float64, error) {
	if sc == nil || len(form) != len(sc.Edges) || len(cycle) < 3 {
		return 0, ErrCochainDimensionMismatch
	}
	k := len(cycle)
	limit := k
	closedExplicit := cycle[0] == cycle[k-1]
	if closedExplicit {
		if k < 4 {
			return 0, ErrInvalidSimplicialComplex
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
		eIdx, sgn, ok := sc.FindEdge(u, v)
		if !ok {
			return 0, ErrInvalidSimplicialComplex
		}
		sum += sgn * form[eIdx]
	}
	return sum, nil
}

// HodgeDecompositionResult certifies the discrete Hodge-Helmholtz-Jiang orthogonal decomposition
// omega = d_0 alpha + delta_2 beta + gamma in (Omega^1, <., .>_{star_1}).
type HodgeDecompositionResult struct {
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

// DecomposeHodge1Form computes the unique orthogonal Discrete Hodge-Helmholtz-Jiang decomposition
//
//	omega = omega_exact + omega_coexact + omega_harmonic = d_0 alpha + delta_2 beta + gamma
//
// with zero-mean gauge fixing sum_{i in C} alpha_i = 0 on each connected component C and
// gamma in ker(d_1) cap ker(delta_1) = ker(Delta_1).
func DecomposeHodge1Form(sc *SimplicialComplex2D, omega []float64) (HodgeDecompositionResult, error) {
	if sc == nil || len(omega) != len(sc.Edges) {
		return HodgeDecompositionResult{}, ErrCochainDimensionMismatch
	}
	n0 := len(sc.Vertices)
	n1 := len(sc.Edges)
	n2 := len(sc.Triangles)

	// 1. Exact potential solve: (d_0^T star_1 d_0) alpha = d_0^T star_1 omega, pinning 1 node per component.
	dofOfVert := make([]int, n0)
	for i := range dofOfVert {
		dofOfVert[i] = -1
	}
	nRed := 0
	for _, comp := range sc.Components {
		for idx := 1; idx < len(comp); idx++ {
			dofOfVert[comp[idx]] = nRed
			nRed++
		}
	}

	alpha := make([]float64, n0)
	if nRed > 0 {
		rhs0 := make([]float64, nRed)
		for eIdx, e := range sc.Edges {
			wFlux := sc.Star1[eIdx] * omega[eIdx]
			if d0 := dofOfVert[e[0]]; d0 >= 0 {
				rhs0[d0] -= wFlux
			}
			if d1 := dofOfVert[e[1]]; d1 >= 0 {
				rhs0[d1] += wFlux
			}
		}

		var alphaRed []float64
		if nRed <= 400 {
			mat0 := make([]float64, nRed*nRed)
			for eIdx, e := range sc.Edges {
				w := sc.Star1[eIdx]
				u, v := dofOfVert[e[0]], dofOfVert[e[1]]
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
			alphaRed = solveSPDCholeskyOrPivoted(mat0, rhs0, nRed)
		} else {
			applyL0 := func(x, dst []float64) {
				for i := range dst {
					dst[i] = 0
				}
				for eIdx, e := range sc.Edges {
					w := sc.Star1[eIdx]
					u, v := dofOfVert[e[0]], dofOfVert[e[1]]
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
			diag0 := make([]float64, nRed)
			for eIdx, e := range sc.Edges {
				w := sc.Star1[eIdx]
				if u := dofOfVert[e[0]]; u >= 0 {
					diag0[u] += w
				}
				if v := dofOfVert[e[1]]; v >= 0 {
					diag0[v] += w
				}
			}
			alphaRed = solveJacobiPCG(applyL0, diag0, rhs0, 1e-15, 4*nRed+200)
		}

		for v := 0; v < n0; v++ {
			if d := dofOfVert[v]; d >= 0 {
				alpha[v] = alphaRed[d]
			}
		}
		// Enforce zero-sum gauge sum_{v in C} alpha[v] == 0 on each connected component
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

	// 2. Coexact curl solve: (d_1 star_1^{-1} d_1^T) betaTilde = d_1 omega,
	//    omega_coexact = star_1^{-1} d_1^T betaTilde, beta = star_2^{-1} betaTilde.
	omegaCoexact := make([]float64, n1)
	beta := make([]float64, n2)
	if n2 > 0 {
		d1w, _ := sc.ApplyD1(omega)
		var maxD1 float64
		for _, v := range d1w {
			if a := math.Abs(v); a > maxD1 {
				maxD1 = a
			}
		}
		if maxD1 > 0 {
			invStar1 := make([]float64, n1)
			for i := range invStar1 {
				invStar1[i] = 1.0 / sc.Star1[i]
			}

			var betaTilde []float64
			if n2 <= 400 {
				// Build edge -> incident triangles list (at most 2 for manifold, general for 2-complex)
				edgeTris := make([][]int, n1)
				edgeTriSigns := make([][]float64, n1)
				for ti := 0; ti < n2; ti++ {
					for m := 0; m < 3; m++ {
						eIdx := sc.TriangleEdgeIndices[ti][m]
						sgn := sc.TriangleEdgeSigns[ti][m]
						edgeTris[eIdx] = append(edgeTris[eIdx], ti)
						edgeTriSigns[eIdx] = append(edgeTriSigns[eIdx], sgn)
					}
				}
				mat2 := make([]float64, n2*n2)
				for eIdx := 0; eIdx < n1; eIdx++ {
					ts := edgeTris[eIdx]
					ss := edgeTriSigns[eIdx]
					w := invStar1[eIdx]
					for a := 0; a < len(ts); a++ {
						ta, sa := ts[a], ss[a]
						for b := 0; b < len(ts); b++ {
							tb, sb := ts[b], ss[b]
							mat2[ta*n2+tb] += w * sa * sb
						}
					}
				}
				betaTilde = solveSPDCholeskyOrPivoted(mat2, d1w, n2)
			} else {
				tmpEdge := make([]float64, n1)
				applyL2 := func(x, dst []float64) {
					for i := range tmpEdge {
						tmpEdge[i] = 0
					}
					for ti := 0; ti < n2; ti++ {
						ei := sc.TriangleEdgeIndices[ti]
						es := sc.TriangleEdgeSigns[ti]
						xv := x[ti]
						tmpEdge[ei[0]] += es[0] * xv
						tmpEdge[ei[1]] += es[1] * xv
						tmpEdge[ei[2]] += es[2] * xv
					}
					for i := range tmpEdge {
						tmpEdge[i] *= invStar1[i]
					}
					for ti := 0; ti < n2; ti++ {
						ei := sc.TriangleEdgeIndices[ti]
						es := sc.TriangleEdgeSigns[ti]
						dst[ti] = es[0]*tmpEdge[ei[0]] + es[1]*tmpEdge[ei[1]] + es[2]*tmpEdge[ei[2]]
					}
				}
				diag2 := make([]float64, n2)
				for ti := 0; ti < n2; ti++ {
					ei := sc.TriangleEdgeIndices[ti]
					diag2[ti] = invStar1[ei[0]] + invStar1[ei[1]] + invStar1[ei[2]]
				}
				betaTilde = solveJacobiPCG(applyL2, diag2, d1w, 1e-15, 4*n2+200)
			}

			for ti := 0; ti < n2; ti++ {
				beta[ti] = betaTilde[ti] / sc.Star2[ti]
				ei := sc.TriangleEdgeIndices[ti]
				es := sc.TriangleEdgeSigns[ti]
				bt := betaTilde[ti]
				omegaCoexact[ei[0]] += es[0] * bt
				omegaCoexact[ei[1]] += es[1] * bt
				omegaCoexact[ei[2]] += es[2] * bt
			}
			for eIdx := 0; eIdx < n1; eIdx++ {
				omegaCoexact[eIdx] *= invStar1[eIdx]
			}
		}
	}

	// 3. Harmonic 1-form gamma = omega - omega_exact - omega_coexact in ker(d_1) cap ker(delta_1)
	gamma := make([]float64, n1)
	var reconMaxErr float64
	for i := 0; i < n1; i++ {
		gamma[i] = omega[i] - omegaExact[i] - omegaCoexact[i]
		recon := omegaExact[i] + omegaCoexact[i] + gamma[i]
		if errAbs := math.Abs(omega[i] - recon); errAbs > reconMaxErr {
			reconMaxErr = errAbs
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

	maxAbsSlice := func(s []float64) float64 {
		var m float64
		for _, v := range s {
			if a := math.Abs(v); a > m {
				m = a
			}
		}
		return m
	}

	d1Max := maxAbsSlice(d1Gamma)
	del1Max := maxAbsSlice(del1Gamma)
	lapMax := maxAbsSlice(lap1Gamma)

	scale := math.Max(1.0, eTot)
	certified := reconMaxErr < 1e-11 &&
		math.Abs(ipExCo) < 1e-10*scale &&
		math.Abs(ipExHa) < 1e-10*scale &&
		math.Abs(ipCoHa) < 1e-10*scale &&
		pythErr < 1e-10*scale &&
		d1Max < 1e-10*math.Sqrt(scale) &&
		del1Max < 1e-10*math.Sqrt(scale)

	return HodgeDecompositionResult{
		Exact:                   omegaExact,
		Coexact:                 omegaCoexact,
		Harmonic:                gamma,
		ScalarPotential0:        alpha,
		CurlPotential2:          beta,
		ReconstructionMaxErr:    reconMaxErr,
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
		HarmonicLaplacianMaxErr: lapMax,
		CertifiedOrthogonal:     certified,
	}, nil
}

// DecomposeHodge1Form is a convenience method delegating to package-level DecomposeHodge1Form.
func (sc *SimplicialComplex2D) DecomposeHodge1Form(omega []float64) (HodgeDecompositionResult, error) {
	return DecomposeHodge1Form(sc, omega)
}

// FXArbitrageReport summarizes topological Hodge-Helmholtz-Jiang currency arbitrage decomposition.
type FXArbitrageReport struct {
	Currencies                    []string                 `json:"currencies"`
	Complex                       *SimplicialComplex2D     `json:"complex"`
	Betti0                        int                      `json:"betti0"`
	Betti1                        int                      `json:"betti1"`
	Input1Form                    []float64                `json:"input_1form"`
	Decomposition                 HodgeDecompositionResult `json:"decomposition"`
	IntrinsicLogPotentials        []float64                `json:"intrinsic_log_potentials"`
	LocalTriangularCurlL2         float64                  `json:"local_triangular_curl_l2"`
	GlobalHarmonicArbitrageL2     float64                  `json:"global_harmonic_arbitrage_l2"`
	MaxTriangularDiscrepancy      float64                  `json:"max_triangular_discrepancy"`
	HasLocalTriangularArbitrage   bool                     `json:"has_local_triangular_arbitrage"`
	HasGlobalTopologicalArbitrage bool                     `json:"has_global_topological_arbitrage"`
}

// AnalyzeFXTopologicalArbitrage models a foreign-exchange quote network as a 2D simplicial complex
// where quoted pairs are 1-simplices with skew-symmetric log-rates omega_{ij} = ln(R_{ij}), liquid
// 3-way market-made cliques are 2-simplices, and missing cross-rate 4+ loops form topological holes.
//
// Hodge decomposition separates:
//   - Exact (d_0 alpha): arbitrage-free consistent currency log-valuations alpha_j - alpha_i,
//   - Coexact (delta_2 beta): local 3-currency triangular arbitrage curl,
//   - Harmonic (gamma): global non-local topological loop arbitrage around unquoted holes!
func AnalyzeFXTopologicalArbitrage(
	currencies []string,
	coords [][2]float64,
	logRates map[[2]int]float64,
	liquidTriangles [][3]int,
) (FXArbitrageReport, error) {
	n := len(currencies)
	if n < 3 || len(logRates) == 0 {
		return FXArbitrageReport{}, ErrInvalidSimplicialComplex
	}
	verts := coords
	if len(verts) == 0 {
		verts = make([][2]float64, n)
		for i := 0; i < n; i++ {
			theta := 2.0 * math.Pi * float64(i) / float64(n)
			verts[i] = [2]float64{math.Cos(theta), math.Sin(theta)}
		}
	} else if len(verts) != n {
		return FXArbitrageReport{}, ErrInvalidSimplicialComplex
	}

	rawEdges := make([][2]int, 0, len(logRates))
	for pair := range logRates {
		if pair[0] < 0 || pair[0] >= n || pair[1] < 0 || pair[1] >= n || pair[0] == pair[1] {
			return FXArbitrageReport{}, ErrInvalidSimplicialComplex
		}
		rawEdges = append(rawEdges, pair)
	}

	sc, err := NewSimplicialComplex2D(verts, rawEdges, liquidTriangles)
	if err != nil {
		return FXArbitrageReport{}, err
	}

	omega := make([]float64, len(sc.Edges))
	for eIdx, e := range sc.Edges {
		u, v := e[0], e[1] // u < v
		fwd, hasFwd := logRates[[2]int{u, v}]
		rev, hasRev := logRates[[2]int{v, u}]
		switch {
		case hasFwd && hasRev:
			omega[eIdx] = 0.5 * (fwd - rev)
		case hasFwd:
			omega[eIdx] = fwd
		case hasRev:
			omega[eIdx] = -rev
		default:
			omega[eIdx] = 0
		}
	}

	decomp, err := DecomposeHodge1Form(sc, omega)
	if err != nil {
		return FXArbitrageReport{}, err
	}

	d1w, _ := sc.ApplyD1(omega)
	var maxTriDisc float64
	for _, v := range d1w {
		if a := math.Abs(v); a > maxTriDisc {
			maxTriDisc = a
		}
	}
	curlL2 := math.Sqrt(math.Max(0, decomp.EnergyCoexactSq))
	harmL2 := math.Sqrt(math.Max(0, decomp.EnergyHarmonicSq))

	return FXArbitrageReport{
		Currencies:                    append([]string(nil), currencies...),
		Complex:                       sc,
		Betti0:                        sc.Betti0,
		Betti1:                        sc.Betti1,
		Input1Form:                    omega,
		Decomposition:                 decomp,
		IntrinsicLogPotentials:        decomp.ScalarPotential0,
		LocalTriangularCurlL2:         curlL2,
		GlobalHarmonicArbitrageL2:     harmL2,
		MaxTriangularDiscrepancy:      maxTriDisc,
		HasLocalTriangularArbitrage:   curlL2 > 1e-9,
		HasGlobalTopologicalArbitrage: harmL2 > 1e-9,
	}, nil
}

// solveSPDCholeskyOrPivoted solves A x = b for flat n x n SPD/PSD matrix A using Cholesky
// factorization with one double-precision iterative refinement pass, falling back to complete
// pivoting Gaussian elimination if A is positive semi-definite.
func solveSPDCholeskyOrPivoted(a []float64, b []float64, n int) []float64 {
	if n == 0 {
		return nil
	}
	l := make([]float64, n*n)
	spdOK := true
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := a[i*n+j]
			rowI := i * n
			rowJ := j * n
			for k := 0; k < j; k++ {
				sum -= l[rowI+k] * l[rowJ+k]
			}
			if i == j {
				if sum <= 1e-14 {
					spdOK = false
					break
				}
				l[rowI+i] = math.Sqrt(sum)
			} else {
				l[rowI+j] = sum / l[rowJ+j]
			}
		}
		if !spdOK {
			break
		}
	}

	cholSolve := func(rhs []float64) []float64 {
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			s := rhs[i]
			rowI := i * n
			for k := 0; k < i; k++ {
				s -= l[rowI+k] * y[k]
			}
			y[i] = s / l[rowI+i]
		}
		x := make([]float64, n)
		for i := n - 1; i >= 0; i-- {
			s := y[i]
			for k := i + 1; k < n; k++ {
				s -= l[k*n+i] * x[k]
			}
			x[i] = s / l[i*n+i]
		}
		return x
	}

	if spdOK {
		x := cholSolve(b)
		// One iterative refinement pass to polish residual to machine precision
		res := make([]float64, n)
		for i := 0; i < n; i++ {
			var ax float64
			rowI := i * n
			for j := 0; j < n; j++ {
				ax += a[rowI+j] * x[j]
			}
			res[i] = b[i] - ax
		}
		dx := cholSolve(res)
		for i := 0; i < n; i++ {
			x[i] += dx[i]
		}
		return x
	}

	// Rank-revealing Gaussian elimination fallback for positive semi-definite systems
	aug := make([]float64, n*(n+1))
	stride := n + 1
	for i := 0; i < n; i++ {
		copy(aug[i*stride:i*stride+n], a[i*n:(i+1)*n])
		aug[i*stride+n] = b[i]
	}
	for k := 0; k < n; k++ {
		piv := k
		maxAbs := math.Abs(aug[k*stride+k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(aug[i*stride+k]); v > maxAbs {
				maxAbs = v
				piv = i
			}
		}
		if piv != k {
			for j := k; j <= n; j++ {
				aug[k*stride+j], aug[piv*stride+j] = aug[piv*stride+j], aug[k*stride+j]
			}
		}
		diag := aug[k*stride+k]
		if math.Abs(diag) <= 1e-14 {
			aug[k*stride+n] = 0
			continue
		}
		invD := 1.0 / diag
		for j := k; j <= n; j++ {
			aug[k*stride+j] *= invD
		}
		for i := 0; i < n; i++ {
			if i == k {
				continue
			}
			f := aug[i*stride+k]
			if f == 0 {
				continue
			}
			for j := k; j <= n; j++ {
				aug[i*stride+j] -= f * aug[k*stride+j]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = aug[i*stride+n]
	}
	return x
}

func solveJacobiPCG(applyA func(x, dst []float64), diag, b []float64, tol float64, maxIter int) []float64 {
	n := len(b)
	x := make([]float64, n)
	r := make([]float64, n)
	copy(r, b)
	z := make([]float64, n)
	p := make([]float64, n)
	ap := make([]float64, n)

	invDiag := make([]float64, n)
	var bNormSq float64
	for i := 0; i < n; i++ {
		if diag[i] > 1e-14 {
			invDiag[i] = 1.0 / diag[i]
		} else {
			invDiag[i] = 1.0
		}
		z[i] = invDiag[i] * r[i]
		p[i] = z[i]
		bNormSq += b[i] * b[i]
	}
	if bNormSq == 0 {
		return x
	}
	rzOld := 0.0
	for i := 0; i < n; i++ {
		rzOld += r[i] * z[i]
	}
	stopSq := tol * tol * math.Max(1.0, bNormSq)

	for it := 0; it < maxIter; it++ {
		var rSq float64
		for i := 0; i < n; i++ {
			rSq += r[i] * r[i]
		}
		if rSq <= stopSq {
			break
		}
		applyA(p, ap)
		var pAp float64
		for i := 0; i < n; i++ {
			pAp += p[i] * ap[i]
		}
		if math.Abs(pAp) <= 1e-30 {
			break
		}
		alpha := rzOld / pAp
		rzNew := 0.0
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
			z[i] = invDiag[i] * r[i]
			rzNew += r[i] * z[i]
		}
		if rzOld == 0 {
			break
		}
		beta := rzNew / rzOld
		for i := 0; i < n; i++ {
			p[i] = z[i] + beta*p[i]
		}
		rzOld = rzNew
	}
	return x
}
