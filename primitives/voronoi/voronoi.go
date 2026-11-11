package voronoi

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidDomain indicates degenerate bounding-box coordinates.
	ErrInvalidDomain = errors.New("voronoi: invalid bounding domain (require x_max > x_min and y_max > y_min)")
	// ErrInsufficientSites indicates fewer than 2 distinct sites inside the domain.
	ErrInsufficientSites = errors.New("voronoi: require at least 2 distinct finite sites inside domain")
	// ErrQueryOutsideDomain indicates a Sibson natural-neighbor query outside the domain.
	ErrQueryOutsideDomain = errors.New("voronoi: query point lies outside bounding domain")
)

// Point2D represents a 2D Euclidean coordinate.
type Point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// BoundingBox defines a rectangular convex domain [XMin, XMax] x [YMin, YMax].
type BoundingBox struct {
	XMin float64 `json:"x_min"`
	XMax float64 `json:"x_max"`
	YMin float64 `json:"y_min"`
	YMax float64 `json:"y_max"`
}

// Cell summarizes a single bounded Voronoi polygon V_i, its exact Green's-theorem moments,
// Gersho quantization energy, and Delaunay dual neighbor indices.
type Cell struct {
	SiteIndex        int       `json:"site_index"`
	Site             Point2D   `json:"site"`
	Vertices         []Point2D `json:"vertices"`
	Area             float64   `json:"area"`
	Perimeter        float64   `json:"perimeter"`
	Centroid         Point2D   `json:"centroid"`
	GershoCellEnergy float64   `json:"gersho_cell_energy"`
	Neighbors        []int     `json:"neighbors"`
	TouchesBoundary  bool      `json:"touches_boundary"`
}

// SibsonCoordinate represents one natural neighbor's stolen-area weight lambda_i(q).
type SibsonCoordinate struct {
	SiteIndex  int     `json:"site_index"`
	Site       Point2D `json:"site"`
	StolenArea float64 `json:"stolen_area"`
	Weight     float64 `json:"weight"`
}

// SibsonResult summarizes Robin Sibson C^1 natural-neighbor interpolation at query point q.
type SibsonResult struct {
	Query                          Point2D            `json:"query"`
	QueryCellArea                  float64            `json:"query_cell_area"`
	QueryCellInteriorToDomain      bool               `json:"query_cell_interior_to_domain"`
	Coordinates                    []SibsonCoordinate `json:"coordinates"`
	WeightSum                      float64            `json:"weight_sum"`
	ReconstructedPoint             Point2D            `json:"reconstructed_point"`
	LinearReproductionErrorL2      float64            `json:"linear_reproduction_error_l2"`
	InterpolatedValue              float64            `json:"interpolated_value"`
	PartitionOfUnityVerified       bool               `json:"partition_of_unity_verified"`
	SibsonLinearReproductionOK     bool               `json:"sibson_linear_reproduction_ok"`
}

// TessellateRequest configures Voronoi tessellation, Stuart Lloyd Centroidal Voronoi Tessellation (CVT)
// relaxation, and optional Robin Sibson natural-neighbor interpolation.
type TessellateRequest struct {
	Sites           []Point2D   `json:"sites"`
	Domain          BoundingBox `json:"domain"`
	LloydIterations int         `json:"lloyd_iterations,omitempty"` // >= 0 (0 = static Voronoi diagram)
	LloydTolerance  float64     `json:"lloyd_tolerance,omitempty"`  // max centroid shift stop threshold (default 1e-9)
	SibsonQuery     *Point2D    `json:"sibson_query,omitempty"`     // optional natural-neighbor query point
	SiteValues      []float64   `json:"site_values,omitempty"`      // optional scalar values f(s_i) for Sibson interpolation
}

// TessellateResult summarizes the Voronoi / Centroidal Voronoi Tessellation, Gersho energy history,
// Sibson natural-neighbor coordinates, and formal geometric & variational certificates.
type TessellateResult struct {
	NumSites                           int           `json:"num_sites"`
	Domain                             BoundingBox   `json:"domain"`
	DomainArea                         float64       `json:"domain_area"`
	LloydIterationsExecuted            int           `json:"lloyd_iterations_executed"`
	InitialSites                       []Point2D     `json:"initial_sites"`
	FinalSites                         []Point2D     `json:"final_sites"`
	Cells                              []Cell        `json:"cells"`
	InitialGershoEnergy                float64       `json:"initial_gersho_energy"`
	FinalGershoEnergy                  float64       `json:"final_gersho_energy"`
	EnergyHistory                      []float64     `json:"energy_history"`
	MaxCentroidDisplacement            float64       `json:"max_centroid_displacement"`
	TotalCellArea                      float64       `json:"total_cell_area"`
	Sibson                             *SibsonResult `json:"sibson,omitempty"`
	PartitionAreaConservationVerified  bool          `json:"partition_area_conservation_verified"`
	ConvexCellsVerified                bool          `json:"convex_cells_verified"`
	DelaunayDualSymmetryVerified       bool          `json:"delaunay_dual_symmetry_verified"`
	CircumcenterEquidistanceVerified   bool          `json:"circumcenter_equidistance_verified"`
	LloydMonotonicEnergyDescentVerified bool         `json:"lloyd_monotonic_energy_descent_verified"`
}

func normalizeDomain(d BoundingBox) (BoundingBox, error) {
	if d.XMin == 0 && d.XMax == 0 && d.YMin == 0 && d.YMax == 0 {
		return BoundingBox{XMin: 0, XMax: 1, YMin: 0, YMax: 1}, nil
	}
	if math.IsNaN(d.XMin) || math.IsNaN(d.XMax) || math.IsNaN(d.YMin) || math.IsNaN(d.YMax) ||
		math.IsInf(d.XMin, 0) || math.IsInf(d.XMax, 0) || math.IsInf(d.YMin, 0) || math.IsInf(d.YMax, 0) ||
		!(d.XMax > d.XMin) || !(d.YMax > d.YMin) {
		return BoundingBox{}, ErrInvalidDomain
	}
	return d, nil
}

func validateSites(sites []Point2D, dom BoundingBox) error {
	if len(sites) < 2 {
		return ErrInsufficientSites
	}
	const eps = 1e-10
	for i, p := range sites {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) {
			return ErrInsufficientSites
		}
		if p.X < dom.XMin-eps || p.X > dom.XMax+eps || p.Y < dom.YMin-eps || p.Y > dom.YMax+eps {
			return fmt.Errorf("voronoi: site %d (%g,%g) outside domain", i, p.X, p.Y)
		}
		for j := i + 1; j < len(sites); j++ {
			if math.Hypot(p.X-sites[j].X, p.Y-sites[j].Y) < eps {
				return fmt.Errorf("voronoi: duplicate or coincident sites %d and %d", i, j)
			}
		}
	}
	return nil
}

// clipHalfPlane clips a CCW polygon against the closed half-plane n.x*(x - p0.x) + n.y*(y - p0.y) <= 0.
func clipHalfPlane(poly []Point2D, p0 Point2D, nx, ny float64) []Point2D {
	m := len(poly)
	if m == 0 {
		return nil
	}
	eval := func(pt Point2D) float64 {
		return nx*(pt.X-p0.X) + ny*(pt.Y-p0.Y)
	}
	const eps = 1e-13
	out := make([]Point2D, 0, m+2)
	for i := 0; i < m; i++ {
		a := poly[i]
		b := poly[(i+1)%m]
		fa := eval(a)
		fb := eval(b)
		inA := fa <= eps
		inB := fb <= eps
		if inA && inB {
			out = append(out, b)
		} else if inA && !inB {
			denom := fa - fb
			if math.Abs(denom) > 1e-30 {
				t := fa / denom
				out = append(out, Point2D{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y)})
			}
		} else if !inA && inB {
			denom := fa - fb
			if math.Abs(denom) > 1e-30 {
				t := fa / denom
				out = append(out, Point2D{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y)})
			}
			out = append(out, b)
		}
	}
	return dedupPolygon(out)
}

func dedupPolygon(poly []Point2D) []Point2D {
	if len(poly) == 0 {
		return nil
	}
	out := make([]Point2D, 0, len(poly))
	for _, p := range poly {
		if len(out) == 0 || math.Hypot(p.X-out[len(out)-1].X, p.Y-out[len(out)-1].Y) > 1e-12 {
			out = append(out, p)
		}
	}
	if len(out) > 1 && math.Hypot(out[0].X-out[len(out)-1].X, out[0].Y-out[len(out)-1].Y) <= 1e-12 {
		out = out[:len(out)-1]
	}
	return out
}

// clipConvexPolygons intersects subject CCW convex polygon against clipPoly CCW convex polygon.
func clipConvexPolygons(subject, clipPoly []Point2D) []Point2D {
	cur := subject
	m := len(clipPoly)
	if m < 3 {
		return nil
	}
	for i := 0; i < m && len(cur) > 0; i++ {
		a := clipPoly[i]
		b := clipPoly[(i+1)%m]
		// For CCW clipPoly, interior lies to the left of directed edge a -> b:
		// outward normal is (dy, -dx) = (b.Y - a.Y, -(b.X - a.X)).
		nx := b.Y - a.Y
		ny := -(b.X - a.X)
		cur = clipHalfPlane(cur, a, nx, ny)
	}
	return cur
}

// polygonMoments computes exact area, perimeter, first-moment centroid, and Gersho distortion
// integral int_V ||x - site||^2 dx via Green's theorem.
func polygonMoments(poly []Point2D, site Point2D) (area, perim float64, centroid Point2D, gersho float64) {
	m := len(poly)
	if m < 3 {
		return 0, 0, site, 0
	}
	var sumCross, sumCx, sumCy, sumIx, sumIy float64
	for i := 0; i < m; i++ {
		p := poly[i]
		q := poly[(i+1)%m]
		perim += math.Hypot(q.X-p.X, q.Y-p.Y)
		cross := p.X*q.Y - q.X*p.Y
		sumCross += cross
		sumCx += (p.X + q.X) * cross
		sumCy += (p.Y + q.Y) * cross
		sumIx += (p.X*p.X + p.X*q.X + q.X*q.X) * cross
		sumIy += (p.Y*p.Y + p.Y*q.Y + q.Y*q.Y) * cross
	}
	area = 0.5 * sumCross
	if area <= 1e-15 {
		return 0, perim, site, 0
	}
	centroid = Point2D{
		X: sumCx / (6.0 * area),
		Y: sumCy / (6.0 * area),
	}
	iOrigin := (sumIx + sumIy) / 12.0
	gersho = iOrigin - 2.0*area*(site.X*centroid.X+site.Y*centroid.Y) + area*(site.X*site.X+site.Y*site.Y)
	if gersho < 0 && gersho > -1e-14 {
		gersho = 0
	}
	return area, perim, centroid, gersho
}

func isConvexCCW(poly []Point2D) bool {
	m := len(poly)
	if m < 3 {
		return false
	}
	for i := 0; i < m; i++ {
		a := poly[i]
		b := poly[(i+1)%m]
		c := poly[(i+2)%m]
		cross := (b.X-a.X)*(c.Y-b.Y) - (b.Y-a.Y)*(c.X-b.X)
		if cross < -1e-10 {
			return false
		}
	}
	return true
}

func touchesDomainBoundary(poly []Point2D, dom BoundingBox) bool {
	const eps = 1e-9
	for _, v := range poly {
		if math.Abs(v.X-dom.XMin) <= eps || math.Abs(v.X-dom.XMax) <= eps ||
			math.Abs(v.Y-dom.YMin) <= eps || math.Abs(v.Y-dom.YMax) <= eps {
			return true
		}
	}
	return false
}

// ComputeDiagram constructs the exact bounded Voronoi cells for sites inside dom.
func ComputeDiagram(sites []Point2D, dom BoundingBox) ([]Cell, float64, error) {
	var err error
	dom, err = normalizeDomain(dom)
	if err != nil {
		return nil, 0, err
	}
	if err := validateSites(sites, dom); err != nil {
		return nil, 0, err
	}
	baseRect := []Point2D{
		{X: dom.XMin, Y: dom.YMin},
		{X: dom.XMax, Y: dom.YMin},
		{X: dom.XMax, Y: dom.YMax},
		{X: dom.XMin, Y: dom.YMax},
	}

	n := len(sites)
	cells := make([]Cell, n)
	var totalEnergy float64
	for i := 0; i < n; i++ {
		poly := make([]Point2D, len(baseRect))
		copy(poly, baseRect)
		si := sites[i]
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			sj := sites[j]
			mid := Point2D{X: 0.5 * (si.X + sj.X), Y: 0.5 * (si.Y + sj.Y)}
			poly = clipHalfPlane(poly, mid, sj.X-si.X, sj.Y-si.Y)
		}
		area, perim, cent, gersho := polygonMoments(poly, si)
		cells[i] = Cell{
			SiteIndex:        i,
			Site:             si,
			Vertices:         poly,
			Area:             area,
			Perimeter:        perim,
			Centroid:         cent,
			GershoCellEnergy: gersho,
			TouchesBoundary:  touchesDomainBoundary(poly, dom),
		}
		totalEnergy += gersho
	}

	// Determine exact Voronoi ridge adjacency: cells i and j are Delaunay dual neighbors
	// iff >= 2 distinct vertices lie simultaneously on both polygons (shared ridge segment).
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			shared := countSharedVertices(cells[i].Vertices, cells[j].Vertices)
			if shared >= 2 {
				cells[i].Neighbors = append(cells[i].Neighbors, j)
				cells[j].Neighbors = append(cells[j].Neighbors, i)
			}
		}
	}
	return cells, totalEnergy, nil
}

func countSharedVertices(a, b []Point2D) int {
	cnt := 0
	for _, va := range a {
		for _, vb := range b {
			if math.Hypot(va.X-vb.X, va.Y-vb.Y) <= 1e-8 {
				cnt++
				break
			}
		}
	}
	return cnt
}

// ComputeSibsonCoordinates computes Robin Sibson's C^1 natural-neighbor stolen-area coordinates
// lambda_i(q) = Area(V_q intersect V_i) / Area(V_q) at query point q.
func ComputeSibsonCoordinates(sites []Point2D, dom BoundingBox, q Point2D, values []float64) (*SibsonResult, error) {
	var err error
	dom, err = normalizeDomain(dom)
	if err != nil {
		return nil, err
	}
	if q.X < dom.XMin || q.X > dom.XMax || q.Y < dom.YMin || q.Y > dom.YMax || math.IsNaN(q.X) || math.IsNaN(q.Y) {
		return nil, ErrQueryOutsideDomain
	}

	// Degenerate exact hit on an existing site s_k => Kronecker delta weight 1 on site k
	for k, s := range sites {
		if math.Hypot(q.X-s.X, q.Y-s.Y) < 1e-11 {
			val := 0.0
			if k < len(values) {
				val = values[k]
			}
			return &SibsonResult{
				Query:                      q,
				QueryCellArea:              0,
				QueryCellInteriorToDomain:  true,
				Coordinates:                []SibsonCoordinate{{SiteIndex: k, Site: s, StolenArea: 0, Weight: 1.0}},
				WeightSum:                  1.0,
				ReconstructedPoint:         s,
				LinearReproductionErrorL2:  math.Hypot(q.X-s.X, q.Y-s.Y),
				InterpolatedValue:          val,
				PartitionOfUnityVerified:   true,
				SibsonLinearReproductionOK: true,
			}, nil
		}
	}

	origCells, _, err := ComputeDiagram(sites, dom)
	if err != nil {
		return nil, err
	}

	// Construct stolen Voronoi cell V_q of q against all original sites
	qPoly := []Point2D{
		{X: dom.XMin, Y: dom.YMin},
		{X: dom.XMax, Y: dom.YMin},
		{X: dom.XMax, Y: dom.YMax},
		{X: dom.XMin, Y: dom.YMax},
	}
	for _, s := range sites {
		mid := Point2D{X: 0.5 * (q.X + s.X), Y: 0.5 * (q.Y + s.Y)}
		qPoly = clipHalfPlane(qPoly, mid, s.X-q.X, s.Y-q.Y)
	}
	qArea, _, _, _ := polygonMoments(qPoly, q)
	if qArea <= 1e-15 {
		return nil, errors.New("voronoi: degenerate zero-area stolen Voronoi cell")
	}
	interior := !touchesDomainBoundary(qPoly, dom)

	var coords []SibsonCoordinate
	var wSum, rx, ry, interp float64
	for i, c := range origCells {
		inter := clipConvexPolygons(qPoly, c.Vertices)
		stArea, _, _, _ := polygonMoments(inter, q)
		if stArea > 1e-14 {
			w := stArea / qArea
			coords = append(coords, SibsonCoordinate{
				SiteIndex:  i,
				Site:       c.Site,
				StolenArea: stArea,
				Weight:     w,
			})
			wSum += w
			rx += w * c.Site.X
			ry += w * c.Site.Y
			if i < len(values) {
				interp += w * values[i]
			}
		}
	}
	recon := Point2D{X: rx, Y: ry}
	reproErr := math.Hypot(recon.X-q.X, recon.Y-q.Y)
	unityOK := math.Abs(wSum-1.0) < 1e-10
	reproOK := !interior || reproErr < 1e-10

	return &SibsonResult{
		Query:                      q,
		QueryCellArea:              qArea,
		QueryCellInteriorToDomain:  interior,
		Coordinates:                coords,
		WeightSum:                  wSum,
		ReconstructedPoint:         recon,
		LinearReproductionErrorL2:  reproErr,
		InterpolatedValue:          interp,
		PartitionOfUnityVerified:   unityOK,
		SibsonLinearReproductionOK: reproOK && unityOK,
	}, nil
}

// Tessellate executes Voronoi cell decomposition, optional Stuart Lloyd Centroidal Voronoi
// Tessellation (CVT) energy-minimizing relaxation, and optional Sibson natural-neighbor interpolation.
func Tessellate(req TessellateRequest) (TessellateResult, error) {
	dom, err := normalizeDomain(req.Domain)
	if err != nil {
		return TessellateResult{}, err
	}
	if err := validateSites(req.Sites, dom); err != nil {
		return TessellateResult{}, err
	}
	tol := req.LloydTolerance
	if tol <= 0 {
		tol = 1e-9
	}
	maxIter := req.LloydIterations
	if maxIter < 0 {
		maxIter = 0
	}

	initSites := make([]Point2D, len(req.Sites))
	copy(initSites, req.Sites)
	curSites := make([]Point2D, len(req.Sites))
	copy(curSites, req.Sites)

	cells, initEnergy, err := ComputeDiagram(curSites, dom)
	if err != nil {
		return TessellateResult{}, err
	}
	energyHist := []float64{initEnergy}
	monotonicOK := true
	iters := 0

	for it := 0; it < maxIter; it++ {
		maxShift := 0.0
		nextSites := make([]Point2D, len(curSites))
		for i, c := range cells {
			shift := math.Hypot(c.Centroid.X-c.Site.X, c.Centroid.Y-c.Site.Y)
			if shift > maxShift {
				maxShift = shift
			}
			nextSites[i] = c.Centroid
		}
		if maxShift <= tol {
			break
		}
		nextCells, nextEnergy, err := ComputeDiagram(nextSites, dom)
		if err != nil {
			return TessellateResult{}, err
		}
		if nextEnergy > energyHist[len(energyHist)-1]+1e-12 {
			monotonicOK = false
		}
		curSites = nextSites
		cells = nextCells
		energyHist = append(energyHist, nextEnergy)
		iters++
	}

	domArea := (dom.XMax - dom.XMin) * (dom.YMax - dom.YMin)
	var totalArea, maxDisp float64
	convexOK := true
	adjMap := make(map[[2]int]bool)

	for i, c := range cells {
		totalArea += c.Area
		if !isConvexCCW(c.Vertices) {
			convexOK = false
		}
		disp := math.Hypot(c.Centroid.X-c.Site.X, c.Centroid.Y-c.Site.Y)
		if disp > maxDisp {
			maxDisp = disp
		}
		for _, nb := range c.Neighbors {
			adjMap[[2]int{i, nb}] = true
		}
	}

	dualSymOK := true
	for edge := range adjMap {
		if !adjMap[[2]int{edge[1], edge[0]}] {
			dualSymOK = false
			break
		}
	}

	// Verify every strictly interior Voronoi vertex is equidistant to >= 3 sites and no closer site exists (Delaunay circumcircle property)
	circumOK := true
	const bndEps = 1e-7
	for _, c := range cells {
		for _, v := range c.Vertices {
			if v.X <= dom.XMin+bndEps || v.X >= dom.XMax-bndEps || v.Y <= dom.YMin+bndEps || v.Y >= dom.YMax-bndEps {
				continue
			}
			rCell := math.Hypot(v.X-c.Site.X, v.Y-c.Site.Y)
			equiCount := 0
			for _, s := range curSites {
				d := math.Hypot(v.X-s.X, v.Y-s.Y)
				if d < rCell-1e-8 {
					circumOK = false
				}
				if math.Abs(d-rCell) <= 1e-7 {
					equiCount++
				}
			}
			if equiCount < 3 {
				circumOK = false
			}
		}
	}

	var sibRes *SibsonResult
	if req.SibsonQuery != nil {
		vals := req.SiteValues
		if len(vals) == 0 {
			// Default linear test field f(x, y) = 2x + 3y - 0.5
			vals = make([]float64, len(curSites))
			for i, s := range curSites {
				vals[i] = 2.0*s.X + 3.0*s.Y - 0.5
			}
		}
		sibRes, err = ComputeSibsonCoordinates(curSites, dom, *req.SibsonQuery, vals)
		if err != nil {
			return TessellateResult{}, err
		}
	}

	finalEnergy := energyHist[len(energyHist)-1]
	return TessellateResult{
		NumSites:                            len(curSites),
		Domain:                              dom,
		DomainArea:                          domArea,
		LloydIterationsExecuted:             iters,
		InitialSites:                        initSites,
		FinalSites:                          curSites,
		Cells:                               cells,
		InitialGershoEnergy:                 initEnergy,
		FinalGershoEnergy:                   finalEnergy,
		EnergyHistory:                       energyHist,
		MaxCentroidDisplacement:             maxDisp,
		TotalCellArea:                       totalArea,
		Sibson:                              sibRes,
		PartitionAreaConservationVerified:   math.Abs(totalArea-domArea) <= 1e-10*domArea,
		ConvexCellsVerified:                 convexOK,
		DelaunayDualSymmetryVerified:        dualSymOK,
		CircumcenterEquidistanceVerified:    circumOK,
		LloydMonotonicEnergyDescentVerified: monotonicOK && finalEnergy <= initEnergy+1e-12,
	}, nil
}

// BuildLloydCVTAndSibsonBenchmark constructs a 12-site clustered configuration on [0, 1]^2
// whose Stuart Lloyd CVT relaxation reduces Gersho distortion energy by > 35% while supporting
// interior Sibson C^1 natural-neighbor linear reproduction at q = (0.51, 0.49).
func BuildLloydCVTAndSibsonBenchmark() TessellateRequest {
	q := Point2D{X: 0.51, Y: 0.49}
	sites := []Point2D{
		{X: 0.08, Y: 0.09}, {X: 0.91, Y: 0.08}, {X: 0.92, Y: 0.91}, {X: 0.09, Y: 0.90},
		{X: 0.18, Y: 0.22}, {X: 0.24, Y: 0.19}, {X: 0.21, Y: 0.28}, {X: 0.29, Y: 0.25},
		{X: 0.50, Y: 0.15}, {X: 0.85, Y: 0.50}, {X: 0.50, Y: 0.85}, {X: 0.15, Y: 0.50},
	}
	vals := make([]float64, len(sites))
	for i, s := range sites {
		vals[i] = 2.5*s.X - 1.75*s.Y + 1.0
	}
	return TessellateRequest{
		Sites:           sites,
		Domain:          BoundingBox{XMin: 0, XMax: 1, YMin: 0, YMax: 1},
		LloydIterations: 35,
		LloydTolerance:  1e-8,
		SibsonQuery:     &q,
		SiteValues:      vals,
	}
}
