package delaunay

import (
	"errors"
	"math"
)

// CentroidalVoronoiReport summarizes Stuart Lloyd Centroidal Voronoi Tessellation (CVT)
// relaxation and Gersho quantization distortion energy inside primitives/delaunay.
type CentroidalVoronoiReport struct {
	NumSites                           int       `json:"num_sites"`
	IterationsExecuted                 int       `json:"iterations_executed"`
	InitialGershoEnergy                float64   `json:"initial_gersho_energy"`
	FinalGershoEnergy                  float64   `json:"final_gersho_energy"`
	RelaxedSites                       []Point2D `json:"relaxed_sites"`
	CellAreas                          []float64 `json:"cell_areas"`
	MaxCentroidDisplacement            float64   `json:"max_centroid_displacement"`
	PartitionAreaConservationVerified  bool      `json:"partition_area_conservation_verified"`
	LloydMonotonicEnergyDescentVerified bool     `json:"lloyd_monotonic_energy_descent_verified"`
}

func cvtClipHalfPlane(poly []Point2D, p0 Point2D, nx, ny float64) []Point2D {
	m := len(poly)
	if m == 0 {
		return nil
	}
	const eps = 1e-13
	out := make([]Point2D, 0, m+2)
	for i := 0; i < m; i++ {
		a := poly[i]
		b := poly[(i+1)%m]
		fa := nx*(a.X-p0.X) + ny*(a.Y-p0.Y)
		fb := nx*(b.X-p0.X) + ny*(b.Y-p0.Y)
		inA := fa <= eps
		inB := fb <= eps
		if inA && inB {
			out = append(out, b)
		} else if inA && !inB {
			if denom := fa - fb; math.Abs(denom) > 1e-30 {
				t := fa / denom
				out = append(out, Point2D{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y)})
			}
		} else if !inA && inB {
			if denom := fa - fb; math.Abs(denom) > 1e-30 {
				t := fa / denom
				out = append(out, Point2D{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y)})
			}
			out = append(out, b)
		}
	}
	dedup := make([]Point2D, 0, len(out))
	for _, p := range out {
		if len(dedup) == 0 || dist2D(p, dedup[len(dedup)-1]) > 1e-12 {
			dedup = append(dedup, p)
		}
	}
	if len(dedup) > 1 && dist2D(dedup[0], dedup[len(dedup)-1]) <= 1e-12 {
		dedup = dedup[:len(dedup)-1]
	}
	return dedup
}

func cvtCellMoments(poly []Point2D, site Point2D) (area float64, cent Point2D, gersho float64) {
	m := len(poly)
	if m < 3 {
		return 0, site, 0
	}
	var sc, sx, sy, ix, iy float64
	for i := 0; i < m; i++ {
		p := poly[i]
		q := poly[(i+1)%m]
		c := p.X*q.Y - q.X*p.Y
		sc += c
		sx += (p.X + q.X) * c
		sy += (p.Y + q.Y) * c
		ix += (p.X*p.X + p.X*q.X + q.X*q.X) * c
		iy += (p.Y*p.Y + p.Y*q.Y + q.Y*q.Y) * c
	}
	area = 0.5 * sc
	if area <= 1e-15 {
		return 0, site, 0
	}
	cent = Point2D{X: sx / (6.0 * area), Y: sy / (6.0 * area), ID: site.ID}
	gersho = (ix+iy)/12.0 - 2.0*area*(site.X*cent.X+site.Y*cent.Y) + area*(site.X*site.X+site.Y*site.Y)
	if gersho < 0 {
		gersho = 0
	}
	return area, cent, gersho
}

// ComputeCentroidalVoronoiTessellation executes Stuart Lloyd's fixed-point CVT relaxation
// over [xMin, xMax] x [yMin, yMax] inside primitives/delaunay (zero sibling imports).
func ComputeCentroidalVoronoiTessellation(sites []Point2D, xMin, xMax, yMin, yMax float64, lloydIters int) (CentroidalVoronoiReport, error) {
	if len(sites) < 2 || !(xMax > xMin) || !(yMax > yMin) {
		return CentroidalVoronoiReport{}, errors.New("delaunay: require >= 2 sites and non-degenerate bounding box")
	}
	baseRect := []Point2D{
		{X: xMin, Y: yMin},
		{X: xMax, Y: yMin},
		{X: xMax, Y: yMax},
		{X: xMin, Y: yMax},
	}
	evalPartition := func(cur []Point2D) ([]float64, []Point2D, float64) {
		areas := make([]float64, len(cur))
		cents := make([]Point2D, len(cur))
		var totE float64
		for i, si := range cur {
			poly := make([]Point2D, 4)
			copy(poly, baseRect)
			for j, sj := range cur {
				if i == j {
					continue
				}
				mid := Point2D{X: 0.5 * (si.X + sj.X), Y: 0.5 * (si.Y + sj.Y)}
				poly = cvtClipHalfPlane(poly, mid, sj.X-si.X, sj.Y-si.Y)
			}
			a, c, g := cvtCellMoments(poly, si)
			areas[i] = a
			cents[i] = c
			totE += g
		}
		return areas, cents, totE
	}

	cur := make([]Point2D, len(sites))
	copy(cur, sites)
	areas, cents, initE := evalPartition(cur)
	prevE := initE
	monotonic := true
	iters := 0
	for it := 0; it < lloydIters; it++ {
		var maxShift float64
		for i := range cur {
			if d := dist2D(cur[i], cents[i]); d > maxShift {
				maxShift = d
			}
		}
		if maxShift <= 1e-9 {
			break
		}
		cur = cents
		var nextE float64
		areas, cents, nextE = evalPartition(cur)
		if nextE > prevE+1e-12 {
			monotonic = false
		}
		prevE = nextE
		iters++
	}

	var totArea, maxDisp float64
	for i, a := range areas {
		totArea += a
		if d := dist2D(cur[i], cents[i]); d > maxDisp {
			maxDisp = d
		}
	}
	domArea := (xMax - xMin) * (yMax - yMin)
	return CentroidalVoronoiReport{
		NumSites:                            len(cur),
		IterationsExecuted:                  iters,
		InitialGershoEnergy:                 initE,
		FinalGershoEnergy:                   prevE,
		RelaxedSites:                        cur,
		CellAreas:                           areas,
		MaxCentroidDisplacement:             maxDisp,
		PartitionAreaConservationVerified:   math.Abs(totArea-domArea) <= 1e-10*domArea,
		LloydMonotonicEnergyDescentVerified: monotonic && prevE <= initE+1e-12,
	}, nil
}
