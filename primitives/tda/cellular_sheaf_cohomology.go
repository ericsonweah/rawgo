package tda

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInvalidSheafSpec indicates malformed vertex/edge/triangle stalk dimensions, indices, or restriction matrices.
	ErrInvalidSheafSpec = errors.New("tda: invalid cellular sheaf specification")
	// ErrInvalidStalkClamp indicates empty, out-of-range, or dimension-mismatched vertex boundary clamps.
	ErrInvalidStalkClamp = errors.New("tda: invalid clamped vertex stalk specification")
	// ErrInvalidDiffusionSpec indicates invalid initial 0-cochain dimension, non-positive time step, or negative step count.
	ErrInvalidDiffusionSpec = errors.New("tda: invalid sheaf diffusion parameters")
)

// SheafEdge represents an oriented 1-cell e = (U -> V) in a cellular sheaf together with its
// edge stalk dimension d_e and linear restriction maps F_{U <= e} in R^{d_e x d_U} and F_{V <= e} in R^{d_e x d_V}.
type SheafEdge struct {
	U            int         `json:"u"`
	V            int         `json:"v"`
	StalkDim     int         `json:"stalk_dim"`
	RestrictionU [][]float64 `json:"restriction_u"`
	RestrictionV [][]float64 `json:"restriction_v"`
}

// SheafTriangle represents an oriented 2-cell f bounded by three 1-cells (E01, E12, E02) with
// induced orientation signs (Sign01, Sign12, Sign02), face stalk dimension d_f, and linear
// edge-to-face restriction maps F_{e <= f} in R^{d_f x d_e}.
type SheafTriangle struct {
	Vertices      [3]int      `json:"vertices"`
	E01           int         `json:"e01"`
	E12           int         `json:"e12"`
	E02           int         `json:"e02"`
	Sign01        float64     `json:"sign_01"`
	Sign12        float64     `json:"sign_12"`
	Sign02        float64     `json:"sign_02"`
	StalkDim      int         `json:"stalk_dim"`
	Restriction01 [][]float64 `json:"restriction_01"`
	Restriction12 [][]float64 `json:"restriction_12"`
	Restriction02 [][]float64 `json:"restriction_02"`
}

// CellularSheaf represents a Hansen-Ghrist cellular sheaf F over a 1D network or 2D simplicial complex.
type CellularSheaf struct {
	VertexStalkDims []int           `json:"vertex_stalk_dims"`
	Edges           []SheafEdge     `json:"edges"`
	Triangles       []SheafTriangle `json:"triangles,omitempty"`
	VenueNames      []string        `json:"venue_names,omitempty"`
}

// SheafCommutativityReport summarizes verification of the cochain complex axiom delta^1 o delta^0 = 0.
type SheafCommutativityReport struct {
	Commutative             bool    `json:"commutative"`
	MaxChainComplexResidual float64 `json:"max_chain_complex_residual"`
	FrobeniusResidual       float64 `json:"frobenius_residual"`
}

// SheafQuoteEdge parameterizes a cross-venue or cross-asset rate-ratio / log-basis edge for NewCrossVenueBasisSheaf.
type SheafQuoteEdge struct {
	SourceVenue string  `json:"source_venue"`
	TargetVenue string  `json:"target_venue"`
	SourceIdx   int     `json:"source_idx"`
	TargetIdx   int     `json:"target_idx"`
	RateRatio   float64 `json:"rate_ratio"`
	LogBasis    float64 `json:"log_basis"`
	Weight      float64 `json:"weight"`
}

// SheafCohomologyReport holds spectral sheaf cohomology dimensions, harmonic bases, and consensus gap diagnostics.
type SheafCohomologyReport struct {
	Dim0                      int         `json:"dim_0"`
	Dim1                      int         `json:"dim_1"`
	Dim2                      int         `json:"dim_2"`
	DimH0                     int         `json:"dim_h0"`
	DimH1                     int         `json:"dim_h1"`
	RankCoboundary0           int         `json:"rank_coboundary_0"`
	RankCoboundary1           int         `json:"rank_coboundary_1"`
	SmallestEigenvalue0       float64     `json:"smallest_eigenvalue_0"`
	SpectralGap0              float64     `json:"spectral_gap_0"`
	SpectralGap1              float64     `json:"spectral_gap_1"`
	Eigenvalues0              []float64   `json:"eigenvalues_0"`
	Eigenvalues1              []float64   `json:"eigenvalues_1"`
	GlobalSectionBasis        [][]float64 `json:"global_section_basis"`
	HarmonicObstruction1Basis [][]float64 `json:"harmonic_obstruction_1_basis"`
	ChainComplexExact         bool        `json:"chain_complex_exact"`
	MaxDelta1Delta0Norm       float64     `json:"max_delta1_delta0_norm"`
}

// SheafExtensionResult holds the minimum-energy Dirichlet harmonic extension x* subject to boundary stalk clamps.
type SheafExtensionResult struct {
	HarmonicCochain         []float64   `json:"harmonic_cochain"`
	VertexStalks            [][]float64 `json:"vertex_stalks"`
	TotalDisagreementEnergy float64     `json:"total_disagreement_energy"`
	EdgeFrustrations        []float64   `json:"edge_frustrations"`
	EdgeResidualNorms       []float64   `json:"edge_residual_norms"`
	MaxFrustratedEdge       int         `json:"max_frustrated_edge"`
	GloballyConsistent      bool        `json:"globally_consistent"`
}

// SheafDiffusionResult holds the discrete sheaf heat flow trajectory evolving dx/dt = -L_F^0 x.
type SheafDiffusionResult struct {
	InitialState              []float64   `json:"initial_state"`
	FinalState                []float64   `json:"final_state"`
	ProjectedH0State          []float64   `json:"projected_h0_state"`
	Trajectory                [][]float64 `json:"trajectory"`
	DisagreementEnergyHistory []float64   `json:"disagreement_energy_history"`
	InitialDisagreementNormSq float64     `json:"initial_disagreement_norm_sq"`
	FinalDisagreementNormSq   float64     `json:"final_disagreement_norm_sq"`
	ProjectionResidualL2      float64     `json:"projection_residual_l2"`
	MonotoneNonIncreasing     bool        `json:"monotone_non_increasing"`
}

// MultiOracleSheafSpec configures cross-venue / multi-oracle consensus obstruction analysis.
type MultiOracleSheafSpec struct {
	Venues          []string           `json:"venues"`
	Quotes          []SheafQuoteEdge   `json:"quotes"`
	ClampedOracles  map[string]float64 `json:"clamped_oracles,omitempty"`
	CustomSheaf     *CellularSheaf     `json:"custom_sheaf,omitempty"`
	ClampedVertices map[int][]float64  `json:"clamped_vertices,omitempty"`
	Tolerance       float64            `json:"tolerance,omitempty"`
}

// MultiOracleSheafReport summarizes sheaf cohomology and harmonic frustration across venues/oracles.
type MultiOracleSheafReport struct {
	NumVenues               int       `json:"num_venues"`
	NumEdges                int       `json:"num_edges"`
	DimH0                   int       `json:"dim_h0"`
	DimH1                   int       `json:"dim_h1"`
	SpectralGap0            float64   `json:"spectral_gap_0"`
	GloballyConsistent      bool      `json:"globally_consistent"`
	TotalDisagreementEnergy float64   `json:"total_disagreement_energy"`
	HarmonicSection         []float64 `json:"harmonic_section"`
	EdgeFrustrations        []float64 `json:"edge_frustrations"`
	MaxFrustratedEdgeIdx    int       `json:"max_frustrated_edge_idx"`
	MaxFrustratedSource     string    `json:"max_frustrated_source"`
	MaxFrustratedTarget     string    `json:"max_frustrated_target"`
	MaxEdgeFrustration      float64   `json:"max_edge_frustration"`
}

func isFiniteFloat(x float64) bool {
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

func validateMatrixShape(mat [][]float64, rows, cols int) bool {
	if len(mat) != rows {
		return false
	}
	for r := 0; r < rows; r++ {
		if len(mat[r]) != cols {
			return false
		}
		for c := 0; c < cols; c++ {
			if !isFiniteFloat(mat[r][c]) {
				return false
			}
		}
	}
	return true
}

func allocDenseMatrix(rows, cols int) [][]float64 {
	if rows == 0 {
		return [][]float64{}
	}
	mat := make([][]float64, rows)
	if cols == 0 {
		for i := 0; i < rows; i++ {
			mat[i] = []float64{}
		}
		return mat
	}
	slab := make([]float64, rows*cols)
	for i := 0; i < rows; i++ {
		mat[i] = slab[i*cols : (i+1)*cols]
	}
	return mat
}

func identityMatrix(d int) [][]float64 {
	m := allocDenseMatrix(d, d)
	for i := 0; i < d; i++ {
		m[i][i] = 1.0
	}
	return m
}

// Validate checks structural and numerical validity of all vertices, edges, triangles, and restriction maps.
func (s *CellularSheaf) Validate() error {
	if s == nil || len(s.VertexStalkDims) == 0 {
		return ErrInvalidSheafSpec
	}
	numV := len(s.VertexStalkDims)
	for _, dv := range s.VertexStalkDims {
		if dv < 1 {
			return ErrInvalidSheafSpec
		}
	}
	numE := len(s.Edges)
	for _, e := range s.Edges {
		if e.U < 0 || e.U >= numV || e.V < 0 || e.V >= numV || e.U == e.V || e.StalkDim < 1 {
			return ErrInvalidSheafSpec
		}
		if !validateMatrixShape(e.RestrictionU, e.StalkDim, s.VertexStalkDims[e.U]) {
			return ErrInvalidSheafSpec
		}
		if !validateMatrixShape(e.RestrictionV, e.StalkDim, s.VertexStalkDims[e.V]) {
			return ErrInvalidSheafSpec
		}
	}
	for _, f := range s.Triangles {
		if f.E01 < 0 || f.E01 >= numE || f.E12 < 0 || f.E12 >= numE || f.E02 < 0 || f.E02 >= numE {
			return ErrInvalidSheafSpec
		}
		if f.E01 == f.E12 || f.E12 == f.E02 || f.E01 == f.E02 || f.StalkDim < 1 {
			return ErrInvalidSheafSpec
		}
		if !isFiniteFloat(f.Sign01) || !isFiniteFloat(f.Sign12) || !isFiniteFloat(f.Sign02) {
			return ErrInvalidSheafSpec
		}
		if !validateMatrixShape(f.Restriction01, f.StalkDim, s.Edges[f.E01].StalkDim) {
			return ErrInvalidSheafSpec
		}
		if !validateMatrixShape(f.Restriction12, f.StalkDim, s.Edges[f.E12].StalkDim) {
			return ErrInvalidSheafSpec
		}
		if !validateMatrixShape(f.Restriction02, f.StalkDim, s.Edges[f.E02].StalkDim) {
			return ErrInvalidSheafSpec
		}
	}
	return nil
}

// TotalDim0 returns D_0 = sum_{v in V} d_v, the dimension of C^0(X; F).
func (s *CellularSheaf) TotalDim0() int {
	if s == nil {
		return 0
	}
	sum := 0
	for _, d := range s.VertexStalkDims {
		sum += d
	}
	return sum
}

// TotalDim1 returns D_1 = sum_{e in E} d_e, the dimension of C^1(X; F).
func (s *CellularSheaf) TotalDim1() int {
	if s == nil {
		return 0
	}
	sum := 0
	for _, e := range s.Edges {
		sum += e.StalkDim
	}
	return sum
}

// TotalDim2 returns D_2 = sum_{f in F} d_f, the dimension of C^2(X; F).
func (s *CellularSheaf) TotalDim2() int {
	if s == nil {
		return 0
	}
	sum := 0
	for _, f := range s.Triangles {
		sum += f.StalkDim
	}
	return sum
}

// VertexOffsets returns the starting coordinate offset in C^0(X; F) for each vertex, plus sentinel D_0.
func (s *CellularSheaf) VertexOffsets() []int {
	offs := make([]int, len(s.VertexStalkDims)+1)
	acc := 0
	for i, d := range s.VertexStalkDims {
		offs[i] = acc
		acc += d
	}
	offs[len(s.VertexStalkDims)] = acc
	return offs
}

// EdgeOffsets returns the starting coordinate offset in C^1(X; F) for each edge, plus sentinel D_1.
func (s *CellularSheaf) EdgeOffsets() []int {
	offs := make([]int, len(s.Edges)+1)
	acc := 0
	for i, e := range s.Edges {
		offs[i] = acc
		acc += e.StalkDim
	}
	offs[len(s.Edges)] = acc
	return offs
}

// TriangleOffsets returns the starting coordinate offset in C^2(X; F) for each 2-cell, plus sentinel D_2.
func (s *CellularSheaf) TriangleOffsets() []int {
	offs := make([]int, len(s.Triangles)+1)
	acc := 0
	for i, f := range s.Triangles {
		offs[i] = acc
		acc += f.StalkDim
	}
	offs[len(s.Triangles)] = acc
	return offs
}

func findOrientedEdge(edges []SheafEdge, a, b int) (idx int, sign float64, ok bool) {
	for i, e := range edges {
		if e.U == a && e.V == b {
			return i, 1.0, true
		}
		if e.U == b && e.V == a {
			return i, -1.0, true
		}
	}
	return -1, 0, false
}

// AddTriangle appends an oriented 2-simplex (u, v, w) by matching existing edges (u,v), (v,w), (u,w)
// with boundary orientation [u,v] + [v,w] - [u,w].
func (s *CellularSheaf) AddTriangle(u, v, w, stalkDim int, r01, r12, r02 [][]float64) error {
	if s == nil || stalkDim < 1 || u == v || v == w || u == w {
		return ErrInvalidSheafSpec
	}
	e01, s01, ok01 := findOrientedEdge(s.Edges, u, v)
	e12, s12, ok12 := findOrientedEdge(s.Edges, v, w)
	e02, s02, ok02 := findOrientedEdge(s.Edges, u, w)
	if !ok01 || !ok12 || !ok02 {
		return ErrInvalidSheafSpec
	}
	if !validateMatrixShape(r01, stalkDim, s.Edges[e01].StalkDim) ||
		!validateMatrixShape(r12, stalkDim, s.Edges[e12].StalkDim) ||
		!validateMatrixShape(r02, stalkDim, s.Edges[e02].StalkDim) {
		return ErrInvalidSheafSpec
	}
	s.Triangles = append(s.Triangles, SheafTriangle{
		Vertices:      [3]int{u, v, w},
		E01:           e01,
		E12:           e12,
		E02:           e02,
		Sign01:        s01,
		Sign12:        s12,
		Sign02:        -s02,
		StalkDim:      stalkDim,
		Restriction01: r01,
		Restriction12: r12,
		Restriction02: r02,
	})
	return nil
}

// NewConstantSheaf constructs the constant sheaf R^{stalkDim} over a 1D graph or 2D simplicial complex,
// recovering classical simplicial cohomology H^0(X; R^{stalkDim}) and H^1(X; R^{stalkDim}).
// Any boundary edge of a supplied triangle not already present in edges is automatically added to the 1-skeleton.
func NewConstantSheaf(numVertices int, stalkDim int, edges [][2]int, triangles [][3]int) (*CellularSheaf, error) {
	if numVertices < 1 || stalkDim < 1 {
		return nil, ErrInvalidSheafSpec
	}
	vDims := make([]int, numVertices)
	for i := 0; i < numVertices; i++ {
		vDims[i] = stalkDim
	}
	id := identityMatrix(stalkDim)

	sheafEdges := make([]SheafEdge, 0, len(edges)+len(triangles))
	edgeMap := make(map[[2]int]int, len(edges)+len(triangles))

	addOrGetEdge := func(u, v int, alwaysAppend bool) (int, error) {
		if u < 0 || u >= numVertices || v < 0 || v >= numVertices || u == v {
			return -1, ErrInvalidSheafSpec
		}
		key := [2]int{u, v}
		if key[0] > key[1] {
			key = [2]int{v, u}
		}
		if !alwaysAppend {
			if idx, exists := edgeMap[key]; exists {
				return idx, nil
			}
		}
		idx := len(sheafEdges)
		sheafEdges = append(sheafEdges, SheafEdge{
			U:            u,
			V:            v,
			StalkDim:     stalkDim,
			RestrictionU: id,
			RestrictionV: id,
		})
		if _, exists := edgeMap[key]; !exists {
			edgeMap[key] = idx
		}
		return idx, nil
	}

	for _, e := range edges {
		if _, err := addOrGetEdge(e[0], e[1], true); err != nil {
			return nil, err
		}
	}

	sheaf := &CellularSheaf{
		VertexStalkDims: vDims,
		Edges:           sheafEdges,
	}

	for _, tri := range triangles {
		a, b, c := tri[0], tri[1], tri[2]
		if a < 0 || a >= numVertices || b < 0 || b >= numVertices || c < 0 || c >= numVertices {
			return nil, ErrInvalidSheafSpec
		}
		if a == b || b == c || a == c {
			return nil, ErrInvalidSheafSpec
		}
		if _, err := addOrGetEdge(a, b, false); err != nil {
			return nil, err
		}
		if _, err := addOrGetEdge(b, c, false); err != nil {
			return nil, err
		}
		if _, err := addOrGetEdge(a, c, false); err != nil {
			return nil, err
		}
		sheaf.Edges = sheafEdges
		if err := sheaf.AddTriangle(a, b, c, stalkDim, id, id, id); err != nil {
			return nil, err
		}
	}

	if err := sheaf.Validate(); err != nil {
		return nil, err
	}
	return sheaf, nil
}

// NewTwistedSignCycleSheaf constructs the discrete Mobius bundle over the n-cycle C_n (n >= 3),
// where edge twistedEdgeIdx carries restriction (-1, +1) (anti-periodic sign flip) and all other
// n-1 edges carry identity (+1, +1) restrictions.
func NewTwistedSignCycleSheaf(n int, twistedEdgeIdx int) (*CellularSheaf, error) {
	if n < 3 || twistedEdgeIdx < 0 || twistedEdgeIdx >= n {
		return nil, ErrInvalidSheafSpec
	}
	vDims := make([]int, n)
	edges := make([]SheafEdge, n)
	posOne := [][]float64{{1.0}}
	negOne := [][]float64{{-1.0}}
	for i := 0; i < n; i++ {
		vDims[i] = 1
		ru := posOne
		if i == twistedEdgeIdx {
			ru = negOne
		}
		edges[i] = SheafEdge{
			U:            i,
			V:            (i + 1) % n,
			StalkDim:     1,
			RestrictionU: ru,
			RestrictionV: posOne,
		}
	}
	return &CellularSheaf{
		VertexStalkDims: vDims,
		Edges:           edges,
	}, nil
}

// NewOrthogonalSyncSheaf2D constructs an SO(2) connection Laplacian sheaf over numVertices nodes with 2D stalks,
// where each directed edge (u -> v) transports x_u to R(theta_{uv}) x_u via 2D rotation matrix R(theta_{uv}).
func NewOrthogonalSyncSheaf2D(numVertices int, edgeAngles map[[2]int]float64) (*CellularSheaf, error) {
	if numVertices < 1 {
		return nil, ErrInvalidSheafSpec
	}
	vDims := make([]int, numVertices)
	for i := 0; i < numVertices; i++ {
		vDims[i] = 2
	}

	keys := make([][2]int, 0, len(edgeAngles))
	for k, theta := range edgeAngles {
		if k[0] < 0 || k[0] >= numVertices || k[1] < 0 || k[1] >= numVertices || k[0] == k[1] || !isFiniteFloat(theta) {
			return nil, ErrInvalidSheafSpec
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})

	id2 := identityMatrix(2)
	edges := make([]SheafEdge, len(keys))
	for idx, k := range keys {
		theta := edgeAngles[k]
		c, sn := math.Cos(theta), math.Sin(theta)
		rot := [][]float64{
			{c, -sn},
			{sn, c},
		}
		edges[idx] = SheafEdge{
			U:            k[0],
			V:            k[1],
			StalkDim:     2,
			RestrictionU: rot,
			RestrictionV: id2,
		}
	}
	return &CellularSheaf{
		VertexStalkDims: vDims,
		Edges:           edges,
	}, nil
}

// NewCrossVenueBasisSheaf constructs a gauge-symmetric 1D rate-ratio / log-basis cellular sheaf over
// trading venues or currency/asset nodes. On quote edge e = (u -> v) with effective rate ratio
// r = RateRatio * exp(LogBasis) (defaulting RateRatio to 1 when 0) and confidence weight w > 0,
// the restriction maps are F_{u <= e} = sqrt(w * r) and F_{v <= e} = sqrt(w / r), so
// (delta^0 x)_e = 0 iff x_v = r * x_u while remaining invariant under quote inversion (u <-> v, r <-> 1/r).
func NewCrossVenueBasisSheaf(venues []string, quotes []SheafQuoteEdge) (*CellularSheaf, error) {
	if len(venues) < 1 {
		return nil, ErrInvalidSheafSpec
	}
	venueIdx := make(map[string]int, len(venues))
	names := make([]string, len(venues))
	vDims := make([]int, len(venues))
	for i, name := range venues {
		if name == "" {
			return nil, ErrInvalidSheafSpec
		}
		if _, dup := venueIdx[name]; dup {
			return nil, ErrInvalidSheafSpec
		}
		venueIdx[name] = i
		names[i] = name
		vDims[i] = 1
	}

	edges := make([]SheafEdge, len(quotes))
	for i, q := range quotes {
		u, v := q.SourceIdx, q.TargetIdx
		if q.SourceVenue != "" {
			idx, ok := venueIdx[q.SourceVenue]
			if !ok {
				return nil, ErrInvalidSheafSpec
			}
			u = idx
		}
		if q.TargetVenue != "" {
			idx, ok := venueIdx[q.TargetVenue]
			if !ok {
				return nil, ErrInvalidSheafSpec
			}
			v = idx
		}
		if u < 0 || u >= len(venues) || v < 0 || v >= len(venues) || u == v {
			return nil, ErrInvalidSheafSpec
		}
		if !isFiniteFloat(q.RateRatio) || !isFiniteFloat(q.LogBasis) || !isFiniteFloat(q.Weight) {
			return nil, ErrInvalidSheafSpec
		}
		if q.RateRatio < 0 || q.Weight < 0 {
			return nil, ErrInvalidSheafSpec
		}
		baseRatio := q.RateRatio
		if baseRatio == 0 {
			baseRatio = 1.0
		}
		r := baseRatio * math.Exp(q.LogBasis)
		if r <= 0 || !isFiniteFloat(r) {
			return nil, ErrInvalidSheafSpec
		}
		w := q.Weight
		if w == 0 {
			w = 1.0
		}
		sw := math.Sqrt(w)
		sr := math.Sqrt(r)
		edges[i] = SheafEdge{
			U:            u,
			V:            v,
			StalkDim:     1,
			RestrictionU: [][]float64{{sw * sr}},
			RestrictionV: [][]float64{{sw / sr}},
		}
	}

	return &CellularSheaf{
		VertexStalkDims: vDims,
		Edges:           edges,
		VenueNames:      names,
	}, nil
}

// AssembleCoboundary0 assembles the 0-coboundary matrix delta^0 in R^{D_1 x D_0} where
// (delta^0 x)_e = F_{v <= e} x_v - F_{u <= e} x_u for each oriented edge e = (u -> v).
func (s *CellularSheaf) AssembleCoboundary0() ([][]float64, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	vOff := s.VertexOffsets()
	eOff := s.EdgeOffsets()
	d0 := vOff[len(vOff)-1]
	d1 := eOff[len(eOff)-1]
	mat := allocDenseMatrix(d1, d0)

	for eIdx, e := range s.Edges {
		rBase := eOff[eIdx]
		uBase := vOff[e.U]
		vBase := vOff[e.V]
		du := s.VertexStalkDims[e.U]
		dv := s.VertexStalkDims[e.V]
		for r := 0; r < e.StalkDim; r++ {
			row := mat[rBase+r]
			ru := e.RestrictionU[r]
			for c := 0; c < du; c++ {
				row[uBase+c] -= ru[c]
			}
			rv := e.RestrictionV[r]
			for c := 0; c < dv; c++ {
				row[vBase+c] += rv[c]
			}
		}
	}
	return mat, nil
}

// AssembleCoboundary1 assembles the 1-coboundary matrix delta^1 in R^{D_2 x D_1} from 2-cell restrictions.
func (s *CellularSheaf) AssembleCoboundary1() ([][]float64, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	eOff := s.EdgeOffsets()
	tOff := s.TriangleOffsets()
	d1 := eOff[len(eOff)-1]
	d2 := tOff[len(tOff)-1]
	mat := allocDenseMatrix(d2, d1)

	addBlock := func(rBase, cBase, rows, cols int, sign float64, block [][]float64) {
		if sign == 0 {
			return
		}
		for r := 0; r < rows; r++ {
			dst := mat[rBase+r]
			src := block[r]
			for c := 0; c < cols; c++ {
				dst[cBase+c] += sign * src[c]
			}
		}
	}

	for fIdx, f := range s.Triangles {
		rBase := tOff[fIdx]
		addBlock(rBase, eOff[f.E01], f.StalkDim, s.Edges[f.E01].StalkDim, f.Sign01, f.Restriction01)
		addBlock(rBase, eOff[f.E12], f.StalkDim, s.Edges[f.E12].StalkDim, f.Sign12, f.Restriction12)
		addBlock(rBase, eOff[f.E02], f.StalkDim, s.Edges[f.E02].StalkDim, f.Sign02, f.Restriction02)
	}
	return mat, nil
}

func (s *CellularSheaf) assembleLaplacian0Flat(vOff []int) []float64 {
	d0 := vOff[len(vOff)-1]
	l0 := make([]float64, d0*d0)
	for _, e := range s.Edges {
		uBase := vOff[e.U]
		vBase := vOff[e.V]
		du := s.VertexStalkDims[e.U]
		dv := s.VertexStalkDims[e.V]
		for k := 0; k < e.StalkDim; k++ {
			ru := e.RestrictionU[k]
			rv := e.RestrictionV[k]
			for i := 0; i < du; i++ {
				rui := ru[i]
				if rui == 0 {
					continue
				}
				uRow := (uBase + i) * d0
				for j := 0; j < du; j++ {
					l0[uRow+uBase+j] += rui * ru[j]
				}
				for j := 0; j < dv; j++ {
					val := rui * rv[j]
					l0[uRow+vBase+j] -= val
					l0[(vBase+j)*d0+uBase+i] -= val
				}
			}
			for i := 0; i < dv; i++ {
				rvi := rv[i]
				if rvi == 0 {
					continue
				}
				vRow := (vBase + i) * d0
				for j := 0; j < dv; j++ {
					l0[vRow+vBase+j] += rvi * rv[j]
				}
			}
		}
	}
	return l0
}

// AssembleSheafLaplacian0 assembles the symmetric positive semi-definite degree-0 sheaf Laplacian
// L_F^0 = (delta^0)^T delta^0 in R^{D_0 x D_0}.
func (s *CellularSheaf) AssembleSheafLaplacian0() ([][]float64, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	vOff := s.VertexOffsets()
	d0 := vOff[len(vOff)-1]
	flat := s.assembleLaplacian0Flat(vOff)
	mat := make([][]float64, d0)
	for i := 0; i < d0; i++ {
		mat[i] = flat[i*d0 : (i+1)*d0]
	}
	return mat, nil
}

func (s *CellularSheaf) assembleHodgeLaplacian1Flat(vOff, eOff, tOff []int) []float64 {
	d0 := vOff[len(vOff)-1]
	d1 := eOff[len(eOff)-1]
	if d1 == 0 {
		return nil
	}
	l1 := make([]float64, d1*d1)

	// 1. Down-Laplacian delta^0 (delta^0)^T in R^{D_1 x D_1}
	// Assemble delta^0 in flat D_1 x D_0 and accumulate delta^0 * (delta^0)^T
	d0Flat := make([]float64, d1*d0)
	for eIdx, e := range s.Edges {
		rBase := eOff[eIdx]
		uBase := vOff[e.U]
		vBase := vOff[e.V]
		du := s.VertexStalkDims[e.U]
		dv := s.VertexStalkDims[e.V]
		for r := 0; r < e.StalkDim; r++ {
			row := d0Flat[(rBase+r)*d0 : (rBase+r+1)*d0]
			for c := 0; c < du; c++ {
				row[uBase+c] -= e.RestrictionU[r][c]
			}
			for c := 0; c < dv; c++ {
				row[vBase+c] += e.RestrictionV[r][c]
			}
		}
	}
	for i := 0; i < d1; i++ {
		rowI := d0Flat[i*d0 : (i+1)*d0]
		for j := i; j < d1; j++ {
			rowJ := d0Flat[j*d0 : (j+1)*d0]
			var sum float64
			for k := 0; k < d0; k++ {
				sum += rowI[k] * rowJ[k]
			}
			l1[i*d1+j] += sum
			if j != i {
				l1[j*d1+i] += sum
			}
		}
	}

	// 2. Up-Laplacian (delta^1)^T delta^1 in R^{D_1 x D_1}
	d2 := tOff[len(tOff)-1]
	if d2 > 0 {
		d1Flat := make([]float64, d2*d1)
		for fIdx, f := range s.Triangles {
			rBase := tOff[fIdx]
			for r := 0; r < f.StalkDim; r++ {
				dst := d1Flat[(rBase+r)*d1 : (rBase+r+1)*d1]
				c01 := eOff[f.E01]
				for c := 0; c < s.Edges[f.E01].StalkDim; c++ {
					dst[c01+c] += f.Sign01 * f.Restriction01[r][c]
				}
				c12 := eOff[f.E12]
				for c := 0; c < s.Edges[f.E12].StalkDim; c++ {
					dst[c12+c] += f.Sign12 * f.Restriction12[r][c]
				}
				c02 := eOff[f.E02]
				for c := 0; c < s.Edges[f.E02].StalkDim; c++ {
					dst[c02+c] += f.Sign02 * f.Restriction02[r][c]
				}
			}
		}
		for r := 0; r < d2; r++ {
			rowR := d1Flat[r*d1 : (r+1)*d1]
			for i := 0; i < d1; i++ {
				ri := rowR[i]
				if ri == 0 {
					continue
				}
				lRow := l1[i*d1 : (i+1)*d1]
				for j := 0; j < d1; j++ {
					lRow[j] += ri * rowR[j]
				}
			}
		}
	}
	return l1
}

// AssembleHodgeSheafLaplacian1 assembles the symmetric positive semi-definite degree-1 Hodge sheaf
// Laplacian L_F^1 = delta^0 (delta^0)^T + (delta^1)^T delta^1 in R^{D_1 x D_1}.
func (s *CellularSheaf) AssembleHodgeSheafLaplacian1() ([][]float64, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	vOff := s.VertexOffsets()
	eOff := s.EdgeOffsets()
	tOff := s.TriangleOffsets()
	d1 := eOff[len(eOff)-1]
	if d1 == 0 {
		return [][]float64{}, nil
	}
	flat := s.assembleHodgeLaplacian1Flat(vOff, eOff, tOff)
	mat := make([][]float64, d1)
	for i := 0; i < d1; i++ {
		mat[i] = flat[i*d1 : (i+1)*d1]
	}
	return mat, nil
}

// VerifySheafCommutativity checks the cellular sheaf cochain complex identity delta^1 o delta^0 = 0
// up to entrywise tolerance tol (defaulting to 1e-11 when tol <= 0).
func (s *CellularSheaf) VerifySheafCommutativity(tol float64) (SheafCommutativityReport, error) {
	if err := s.Validate(); err != nil {
		return SheafCommutativityReport{}, err
	}
	if tol <= 0 {
		tol = 1e-11
	}
	if len(s.Triangles) == 0 {
		return SheafCommutativityReport{
			Commutative:             true,
			MaxChainComplexResidual: 0,
			FrobeniusResidual:       0,
		}, nil
	}

	d0, err := s.AssembleCoboundary0()
	if err != nil {
		return SheafCommutativityReport{}, err
	}
	d1, err := s.AssembleCoboundary1()
	if err != nil {
		return SheafCommutativityReport{}, err
	}

	rows2 := len(d1)
	cols1 := len(d0)
	cols0 := 0
	if cols1 > 0 {
		cols0 = len(d0[0])
	}

	var maxAbs, frobSq float64
	for i := 0; i < rows2; i++ {
		d1Row := d1[i]
		for j := 0; j < cols0; j++ {
			var sum float64
			for k := 0; k < cols1; k++ {
				if d1Row[k] != 0 {
					sum += d1Row[k] * d0[k][j]
				}
			}
			absVal := math.Abs(sum)
			if absVal > maxAbs {
				maxAbs = absVal
			}
			frobSq += sum * sum
		}
	}

	return SheafCommutativityReport{
		Commutative:             maxAbs <= tol,
		MaxChainComplexResidual: maxAbs,
		FrobeniusResidual:       math.Sqrt(frobSq),
	}, nil
}

// jacobiSymmetricEigenFlat computes all eigenvalues (sorted ascending) and corresponding orthonormal
// eigenvectors of an n x n real symmetric matrix stored in row-major flat slice sym (mutated as scratch).
// Returned basis vectors are rows: evecs[k] is the unit eigenvector for evals[k].
func jacobiSymmetricEigenFlat(sym []float64, n int) (evals []float64, evecs [][]float64) {
	if n == 0 {
		return nil, nil
	}
	if n == 1 {
		return []float64{sym[0]}, [][]float64{{1.0}}
	}

	vFlat := make([]float64, n*n)
	d := make([]float64, n)
	var frobSq float64
	for i := 0; i < n; i++ {
		vFlat[i*n+i] = 1.0
		d[i] = sym[i*n+i]
		for j := 0; j < n; j++ {
			val := sym[i*n+j]
			frobSq += val * val
		}
	}
	scale := math.Max(1.0, math.Sqrt(frobSq))
	eps := 1e-14 * scale

	const maxSweeps = 60
	for sweep := 0; sweep < maxSweeps; sweep++ {
		var offSq float64
		for p := 0; p < n-1; p++ {
			pRow := p * n
			for q := p + 1; q < n; q++ {
				apq := sym[pRow+q]
				offSq += apq * apq
			}
		}
		offNorm := math.Sqrt(2.0 * offSq)
		if offNorm <= eps {
			break
		}
		var thresh float64
		if sweep < 3 {
			thresh = 0.2 * offNorm / float64(n*n)
		}

		rotated := false
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := sym[p*n+q]
				absApq := math.Abs(apq)
				if absApq <= thresh {
					continue
				}
				if sweep >= 3 && absApq <= 1e-15*scale {
					sym[p*n+q] = 0
					sym[q*n+p] = 0
					continue
				}
				rotated = true

				diff := d[q] - d[p]
				var t float64
				if math.Abs(diff) > 1e18*absApq {
					t = apq / diff
				} else {
					tau := diff / (2.0 * apq)
					if tau >= 0 {
						t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
					} else {
						t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
					}
				}

				c := 1.0 / math.Sqrt(1.0+t*t)
				sn := t * c
				tauRot := sn / (1.0 + c)
				h := t * apq

				d[p] -= h
				d[q] += h
				sym[p*n+q] = 0
				sym[q*n+p] = 0

				for k := 0; k < p; k++ {
					g := sym[k*n+p]
					hk := sym[k*n+q]
					sym[k*n+p] = g - sn*(hk+g*tauRot)
					sym[k*n+q] = hk + sn*(g-hk*tauRot)
				}
				for k := p + 1; k < q; k++ {
					g := sym[p*n+k]
					hk := sym[k*n+q]
					sym[p*n+k] = g - sn*(hk+g*tauRot)
					sym[k*n+q] = hk + sn*(g-hk*tauRot)
				}
				for k := q + 1; k < n; k++ {
					g := sym[p*n+k]
					hk := sym[q*n+k]
					sym[p*n+k] = g - sn*(hk+g*tauRot)
					sym[q*n+k] = hk + sn*(g-hk*tauRot)
				}

				for k := 0; k < n; k++ {
					kn := k * n
					g := vFlat[kn+p]
					hk := vFlat[kn+q]
					vFlat[kn+p] = g - sn*(hk+g*tauRot)
					vFlat[kn+q] = hk + sn*(g-hk*tauRot)
				}
			}
		}
		if !rotated && sweep >= 3 {
			break
		}
	}

	order := make([]int, n)
	for i := 0; i < n; i++ {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return d[order[i]] < d[order[j]]
	})

	evals = make([]float64, n)
	vecSlab := make([]float64, n*n)
	evecs = make([][]float64, n)
	for idx, col := range order {
		evals[idx] = d[col]
		vec := vecSlab[idx*n : (idx+1)*n]
		signFlip := 1.0
		foundSign := false
		for r := 0; r < n; r++ {
			val := vFlat[r*n+col]
			vec[r] = val
			if !foundSign && math.Abs(val) > 1e-9 {
				if val < 0 {
					signFlip = -1.0
				}
				foundSign = true
			}
		}
		if signFlip < 0 {
			for r := 0; r < n; r++ {
				vec[r] = -vec[r]
			}
		}
		evecs[idx] = vec
	}
	return evals, evecs
}

// ComputeSheafCohomology computes spectral cellular sheaf cohomology H^0(X; F) and H^1(X; F),
// orthonormal global section and harmonic obstruction bases, and the degree-0 spectral consensus gap.
func ComputeSheafCohomology(sheaf *CellularSheaf, tol float64) (SheafCohomologyReport, error) {
	if err := sheaf.Validate(); err != nil {
		return SheafCohomologyReport{}, err
	}
	if tol <= 0 {
		tol = 1e-9
	}

	comm, err := sheaf.VerifySheafCommutativity(tol)
	if err != nil {
		return SheafCohomologyReport{}, err
	}

	vOff := sheaf.VertexOffsets()
	eOff := sheaf.EdgeOffsets()
	tOff := sheaf.TriangleOffsets()
	d0 := vOff[len(vOff)-1]
	d1 := eOff[len(eOff)-1]
	d2 := tOff[len(tOff)-1]

	l0Flat := sheaf.assembleLaplacian0Flat(vOff)
	evals0, evecs0 := jacobiSymmetricEigenFlat(l0Flat, d0)

	maxLam0 := 0.0
	if len(evals0) > 0 && evals0[len(evals0)-1] > maxLam0 {
		maxLam0 = evals0[len(evals0)-1]
	}
	kerTol0 := tol * math.Max(1.0, maxLam0)

	var globalBasis [][]float64
	spectralGap0 := 0.0
	foundGap0 := false
	for i, lam := range evals0 {
		if math.Abs(lam) <= kerTol0 {
			evals0[i] = 0.0
			globalBasis = append(globalBasis, evecs0[i])
		} else if lam > kerTol0 && !foundGap0 {
			spectralGap0 = lam
			foundGap0 = true
		}
	}
	dimH0 := len(globalBasis)
	rankD0 := d0 - dimH0
	smallestEig0 := 0.0
	if len(evals0) > 0 {
		smallestEig0 = evals0[0]
	}

	var evals1 []float64
	var harm1Basis [][]float64
	spectralGap1 := 0.0
	if d1 > 0 {
		l1Flat := sheaf.assembleHodgeLaplacian1Flat(vOff, eOff, tOff)
		var evecs1 [][]float64
		evals1, evecs1 = jacobiSymmetricEigenFlat(l1Flat, d1)
		maxLam1 := 0.0
		if len(evals1) > 0 && evals1[len(evals1)-1] > maxLam1 {
			maxLam1 = evals1[len(evals1)-1]
		}
		kerTol1 := tol * math.Max(1.0, maxLam1)
		foundGap1 := false
		for i, lam := range evals1 {
			if math.Abs(lam) <= kerTol1 {
				evals1[i] = 0.0
				harm1Basis = append(harm1Basis, evecs1[i])
			} else if lam > kerTol1 && !foundGap1 {
				spectralGap1 = lam
				foundGap1 = true
			}
		}
	}
	dimH1 := len(harm1Basis)
	rankD1 := 0
	if d2 > 0 && comm.Commutative {
		rankD1 = d1 - rankD0 - dimH1
		if rankD1 < 0 {
			rankD1 = 0
		}
	}

	return SheafCohomologyReport{
		Dim0:                      d0,
		Dim1:                      d1,
		Dim2:                      d2,
		DimH0:                     dimH0,
		DimH1:                     dimH1,
		RankCoboundary0:           rankD0,
		RankCoboundary1:           rankD1,
		SmallestEigenvalue0:       smallestEig0,
		SpectralGap0:              spectralGap0,
		SpectralGap1:              spectralGap1,
		Eigenvalues0:              evals0,
		Eigenvalues1:              evals1,
		GlobalSectionBasis:        globalBasis,
		HarmonicObstruction1Basis: harm1Basis,
		ChainComplexExact:         comm.Commutative,
		MaxDelta1Delta0Norm:       comm.MaxChainComplexResidual,
	}, nil
}

// choleskyDecomposeInPlace computes lower-triangular L in-place such that A = L * L^T for an n x n SPD matrix.
func choleskyDecomposeInPlace(a []float64, n int, minPivotSq float64) bool {
	for i := 0; i < n; i++ {
		iRow := i * n
		for j := 0; j <= i; j++ {
			jRow := j * n
			sum := a[iRow+j]
			for k := 0; k < j; k++ {
				sum -= a[iRow+k] * a[jRow+k]
			}
			if i == j {
				if sum <= minPivotSq {
					return false
				}
				a[iRow+i] = math.Sqrt(sum)
			} else {
				a[iRow+j] = sum / a[jRow+j]
			}
		}
	}
	return true
}

// choleskySolve solves (L * L^T) dst = rhs using lower-triangular factor L stored in-place in chol (n x n).
func choleskySolve(chol []float64, n int, rhs, dst []float64) {
	// Forward substitution: L * y = rhs
	for i := 0; i < n; i++ {
		iRow := i * n
		sum := rhs[i]
		for k := 0; k < i; k++ {
			sum -= chol[iRow+k] * dst[k]
		}
		dst[i] = sum / chol[iRow+i]
	}
	// Backward substitution: L^T * x = y
	for i := n - 1; i >= 0; i-- {
		sum := dst[i]
		for k := i + 1; k < n; k++ {
			sum -= chol[k*n+i] * dst[k]
		}
		dst[i] = sum / chol[i*n+i]
	}
}

func (s *CellularSheaf) evalCoboundaryNormSq(vOff []int, x []float64) float64 {
	var totalSq float64
	for _, e := range s.Edges {
		uBase := vOff[e.U]
		vBase := vOff[e.V]
		du := s.VertexStalkDims[e.U]
		dv := s.VertexStalkDims[e.V]
		for r := 0; r < e.StalkDim; r++ {
			var diff float64
			rv := e.RestrictionV[r]
			for c := 0; c < dv; c++ {
				diff += rv[c] * x[vBase+c]
			}
			ru := e.RestrictionU[r]
			for c := 0; c < du; c++ {
				diff -= ru[c] * x[uBase+c]
			}
			totalSq += diff * diff
		}
	}
	return totalSq
}

// SolveSheafHarmonicExtension minimizes sheaf Dirichlet disagreement energy
//
//	E(x) = (1/2) ||delta^0 x||_2^2 = (1/2) x^T L_F^0 x
//
// subject to boundary stalk clamps x_v = clampedVertices[v]. Uses a fast Cholesky Schur solver when
// the interior Laplacian block L_{UU} is strictly positive definite, with an exact spectral
// Moore-Penrose pseudoinverse fallback when unclamped components carry local kernel modes.
func SolveSheafHarmonicExtension(sheaf *CellularSheaf, clampedVertices map[int][]float64) (SheafExtensionResult, error) {
	if err := sheaf.Validate(); err != nil {
		return SheafExtensionResult{}, err
	}
	if len(clampedVertices) == 0 {
		return SheafExtensionResult{}, ErrInvalidStalkClamp
	}

	numV := len(sheaf.VertexStalkDims)
	vOff := sheaf.VertexOffsets()
	d0 := vOff[numV]

	isClampedCoord := make([]bool, d0)
	xStar := make([]float64, d0)
	var clampNormSq float64

	for v, val := range clampedVertices {
		if v < 0 || v >= numV || len(val) != sheaf.VertexStalkDims[v] {
			return SheafExtensionResult{}, ErrInvalidStalkClamp
		}
		base := vOff[v]
		for c, z := range val {
			if !isFiniteFloat(z) {
				return SheafExtensionResult{}, ErrInvalidStalkClamp
			}
			isClampedCoord[base+c] = true
			xStar[base+c] = z
			clampNormSq += z * z
		}
	}

	var freeIdx, clampedIdx []int
	for i := 0; i < d0; i++ {
		if isClampedCoord[i] {
			clampedIdx = append(clampedIdx, i)
		} else {
			freeIdx = append(freeIdx, i)
		}
	}

	nFree := len(freeIdx)
	if nFree > 0 {
		l0 := sheaf.assembleLaplacian0Flat(vOff)
		luu := make([]float64, nFree*nFree)
		rhs := make([]float64, nFree)
		for i, ui := range freeIdx {
			uRow := ui * d0
			for j, uj := range freeIdx {
				luu[i*nFree+j] = l0[uRow+uj]
			}
			var sumB float64
			for _, bj := range clampedIdx {
				sumB += l0[uRow+bj] * xStar[bj]
			}
			rhs[i] = -sumB
		}

		xU := make([]float64, nFree)
		cholBuf := make([]float64, len(luu))
		copy(cholBuf, luu)
		maxDiag := 0.0
		for i := 0; i < nFree; i++ {
			if luu[i*nFree+i] > maxDiag {
				maxDiag = luu[i*nFree+i]
			}
		}
		pivTol := 1e-11 * math.Max(1.0, maxDiag)
		cholOK := choleskyDecomposeInPlace(cholBuf, nFree, pivTol)
		if cholOK {
			choleskySolve(cholBuf, nFree, rhs, xU)
			var maxRes, maxRhs float64
			for i := 0; i < nFree; i++ {
				var ax float64
				row := luu[i*nFree : (i+1)*nFree]
				for j := 0; j < nFree; j++ {
					ax += row[j] * xU[j]
				}
				res := math.Abs(ax - rhs[i])
				if res > maxRes {
					maxRes = res
				}
				if ar := math.Abs(rhs[i]); ar > maxRhs {
					maxRhs = ar
				}
			}
			if maxRes > 1e-8*math.Max(1.0, maxRhs) {
				cholOK = false
				for i := range xU {
					xU[i] = 0
				}
			}
		}
		if !cholOK {
			// Rank-deficient interior block (e.g. disconnected free component or redundant stalk dimension):
			// compute exact minimum-norm solution x_U = L_{UU}^+ rhs via symmetric Jacobi spectral decomposition.
			evals, evecs := jacobiSymmetricEigenFlat(luu, nFree)
			maxLam := 0.0
			if len(evals) > 0 && evals[len(evals)-1] > maxLam {
				maxLam = evals[len(evals)-1]
			}
			pinvTol := 1e-11 * math.Max(1.0, maxLam)
			for k, lam := range evals {
				if lam > pinvTol {
					vec := evecs[k]
					var proj float64
					for i := 0; i < nFree; i++ {
						proj += vec[i] * rhs[i]
					}
					scale := proj / lam
					for i := 0; i < nFree; i++ {
						xU[i] += scale * vec[i]
					}
				}
			}
		}

		for i, ui := range freeIdx {
			xStar[ui] = xU[i]
		}
	}

	edgeFrustrations := make([]float64, len(sheaf.Edges))
	edgeResiduals := make([]float64, len(sheaf.Edges))
	var totalEnergy float64
	maxEdgeIdx := -1
	maxEdgeEnergy := -1.0

	for eIdx, e := range sheaf.Edges {
		uBase := vOff[e.U]
		vBase := vOff[e.V]
		du := sheaf.VertexStalkDims[e.U]
		dv := sheaf.VertexStalkDims[e.V]
		var edgeSq float64
		for r := 0; r < e.StalkDim; r++ {
			var diff float64
			rv := e.RestrictionV[r]
			for c := 0; c < dv; c++ {
				diff += rv[c] * xStar[vBase+c]
			}
			ru := e.RestrictionU[r]
			for c := 0; c < du; c++ {
				diff -= ru[c] * xStar[uBase+c]
			}
			edgeSq += diff * diff
		}
		eEnergy := 0.5 * edgeSq
		edgeFrustrations[eIdx] = eEnergy
		edgeResiduals[eIdx] = math.Sqrt(edgeSq)
		totalEnergy += eEnergy
		if eEnergy > maxEdgeEnergy {
			maxEdgeEnergy = eEnergy
			maxEdgeIdx = eIdx
		}
	}

	vertexStalks := make([][]float64, numV)
	stalkSlab := make([]float64, d0)
	copy(stalkSlab, xStar)
	for v := 0; v < numV; v++ {
		vertexStalks[v] = stalkSlab[vOff[v]:vOff[v+1]]
	}

	consistent := totalEnergy <= 1e-10*math.Max(1.0, clampNormSq)
	return SheafExtensionResult{
		HarmonicCochain:         xStar,
		VertexStalks:            vertexStalks,
		TotalDisagreementEnergy: totalEnergy,
		EdgeFrustrations:        edgeFrustrations,
		EdgeResidualNorms:       edgeResiduals,
		MaxFrustratedEdge:       maxEdgeIdx,
		GloballyConsistent:      consistent,
	}, nil
}

// SimulateSheafDiffusion evolves the sheaf heat diffusion PDE dx/dt = -L_F^0 x from initial 0-cochain x0
// over steps time steps of size dt > 0 using unconditionally L-stable implicit Backward Euler
// (I + dt * L_F^0) x^{(k+1)} = x^{(k)}, guaranteeing monotone decrease of ||delta^0 x(t)||_2^2
// and exact conservation of the orthogonal projection P_{H^0}(x0) onto global sections H^0(X; F).
func SimulateSheafDiffusion(sheaf *CellularSheaf, x0 []float64, dt float64, steps int) (SheafDiffusionResult, error) {
	if err := sheaf.Validate(); err != nil {
		return SheafDiffusionResult{}, err
	}
	vOff := sheaf.VertexOffsets()
	d0 := vOff[len(vOff)-1]
	if len(x0) != d0 || dt <= 0 || !isFiniteFloat(dt) || steps < 1 {
		return SheafDiffusionResult{}, ErrInvalidDiffusionSpec
	}
	for _, val := range x0 {
		if !isFiniteFloat(val) {
			return SheafDiffusionResult{}, ErrInvalidDiffusionSpec
		}
	}

	l0 := sheaf.assembleLaplacian0Flat(vOff)

	// Factorize SPD implicit operator M = I + dt * L_F^0 = R * R^T once upfront.
	mChol := make([]float64, d0*d0)
	for i := 0; i < d0; i++ {
		iRow := i * d0
		for j := 0; j < d0; j++ {
			mChol[iRow+j] = dt * l0[iRow+j]
		}
		mChol[iRow+i] += 1.0
	}
	if !choleskyDecomposeInPlace(mChol, d0, 1e-12) {
		return SheafDiffusionResult{}, ErrInvalidDiffusionSpec
	}

	trajSlab := make([]float64, (steps+1)*d0)
	traj := make([][]float64, steps+1)
	for s := 0; s <= steps; s++ {
		traj[s] = trajSlab[s*d0 : (s+1)*d0]
	}
	copy(traj[0], x0)

	energies := make([]float64, steps+1)
	energies[0] = sheaf.evalCoboundaryNormSq(vOff, traj[0])
	monotone := true

	for s := 0; s < steps; s++ {
		choleskySolve(mChol, d0, traj[s], traj[s+1])
		eNext := sheaf.evalCoboundaryNormSq(vOff, traj[s+1])
		energies[s+1] = eNext
		if eNext > energies[s]+1e-12*math.Max(1.0, energies[0]) {
			monotone = false
		}
	}

	// Orthogonal projection of x0 onto H^0(X; F) = ker(L_F^0)
	evals0, evecs0 := jacobiSymmetricEigenFlat(l0, d0)
	maxLam := 0.0
	if len(evals0) > 0 && evals0[len(evals0)-1] > maxLam {
		maxLam = evals0[len(evals0)-1]
	}
	kerTol := 1e-9 * math.Max(1.0, maxLam)
	projH0 := make([]float64, d0)
	for k, lam := range evals0 {
		if math.Abs(lam) <= kerTol {
			vec := evecs0[k]
			var ip float64
			for i := 0; i < d0; i++ {
				ip += vec[i] * x0[i]
			}
			for i := 0; i < d0; i++ {
				projH0[i] += ip * vec[i]
			}
		}
	}

	finalState := make([]float64, d0)
	copy(finalState, traj[steps])
	initCopy := make([]float64, d0)
	copy(initCopy, x0)

	var resSq float64
	for i := 0; i < d0; i++ {
		diff := finalState[i] - projH0[i]
		resSq += diff * diff
	}

	return SheafDiffusionResult{
		InitialState:              initCopy,
		FinalState:                finalState,
		ProjectedH0State:          projH0,
		Trajectory:                traj,
		DisagreementEnergyHistory: energies,
		InitialDisagreementNormSq: energies[0],
		FinalDisagreementNormSq:   energies[steps],
		ProjectionResidualL2:      math.Sqrt(resSq),
		MonotoneNonIncreasing:     monotone,
	}, nil
}

// AnalyzeMultiOracleConsensusSheaf runs full cellular sheaf cohomology and harmonic boundary extension
// over a multi-venue / multi-oracle specification to detect consensus obstructions (DimH0 == 0 or
// conflicting boundary clamps) and pinpoint the maximally frustrated quote/oracle edge.
func AnalyzeMultiOracleConsensusSheaf(spec MultiOracleSheafSpec) (MultiOracleSheafReport, error) {
	sheaf := spec.CustomSheaf
	var err error
	if sheaf == nil {
		sheaf, err = NewCrossVenueBasisSheaf(spec.Venues, spec.Quotes)
		if err != nil {
			return MultiOracleSheafReport{}, err
		}
	} else if err := sheaf.Validate(); err != nil {
		return MultiOracleSheafReport{}, err
	}

	cohom, err := ComputeSheafCohomology(sheaf, spec.Tolerance)
	if err != nil {
		return MultiOracleSheafReport{}, err
	}

	clamps := make(map[int][]float64)
	for v, stalk := range spec.ClampedVertices {
		cp := make([]float64, len(stalk))
		copy(cp, stalk)
		clamps[v] = cp
	}
	if len(spec.ClampedOracles) > 0 {
		nameToIdx := make(map[string]int, len(sheaf.VenueNames))
		for i, nm := range sheaf.VenueNames {
			nameToIdx[nm] = i
		}
		for name, val := range spec.ClampedOracles {
			idx, ok := nameToIdx[name]
			if !ok || sheaf.VertexStalkDims[idx] != 1 {
				return MultiOracleSheafReport{}, ErrInvalidStalkClamp
			}
			clamps[idx] = []float64{val}
		}
	}
	if len(clamps) == 0 {
		// Anchor vertex 0 unit reference numeraire [1, 0, ...] so topological holonomy obstructions
		// manifest as strictly positive harmonic disagreement energy rather than the trivial 0-section.
		ref := make([]float64, sheaf.VertexStalkDims[0])
		ref[0] = 1.0
		clamps[0] = ref
	}

	ext, err := SolveSheafHarmonicExtension(sheaf, clamps)
	if err != nil {
		return MultiOracleSheafReport{}, err
	}

	var srcName, dstName string
	maxFrust := 0.0
	if ext.MaxFrustratedEdge >= 0 && ext.MaxFrustratedEdge < len(sheaf.Edges) {
		e := sheaf.Edges[ext.MaxFrustratedEdge]
		maxFrust = ext.EdgeFrustrations[ext.MaxFrustratedEdge]
		if e.U < len(sheaf.VenueNames) {
			srcName = sheaf.VenueNames[e.U]
		}
		if e.V < len(sheaf.VenueNames) {
			dstName = sheaf.VenueNames[e.V]
		}
	}

	return MultiOracleSheafReport{
		NumVenues:               len(sheaf.VertexStalkDims),
		NumEdges:                len(sheaf.Edges),
		DimH0:                   cohom.DimH0,
		DimH1:                   cohom.DimH1,
		SpectralGap0:            cohom.SpectralGap0,
		GloballyConsistent:      ext.GloballyConsistent && (len(spec.ClampedOracles) > 0 || len(spec.ClampedVertices) > 0 || cohom.DimH0 > 0),
		TotalDisagreementEnergy: ext.TotalDisagreementEnergy,
		HarmonicSection:         ext.HarmonicCochain,
		EdgeFrustrations:        ext.EdgeFrustrations,
		MaxFrustratedEdgeIdx:    ext.MaxFrustratedEdge,
		MaxFrustratedSource:     srcName,
		MaxFrustratedTarget:     dstName,
		MaxEdgeFrustration:      maxFrust,
	}, nil
}
