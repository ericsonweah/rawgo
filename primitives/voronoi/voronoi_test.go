package voronoi

import (
	"math"
	"testing"
)

func TestVoronoiLloydCVTAndSibsonLinearReproduction(t *testing.T) {
	req := BuildLloydCVTAndSibsonBenchmark()
	// Recompute site values at final CVT sites after running static Sibson check first
	staticReq := req
	staticReq.LloydIterations = 0
	staticRes, err := Tessellate(staticReq)
	if err != nil {
		t.Fatalf("static Tessellate failed: %v", err)
	}
	if !staticRes.PartitionAreaConservationVerified || !staticRes.ConvexCellsVerified ||
		!staticRes.DelaunayDualSymmetryVerified || !staticRes.CircumcenterEquidistanceVerified {
		t.Fatalf("expected static Voronoi geometric certificates: %+v", staticRes)
	}
	if staticRes.Sibson == nil || !staticRes.Sibson.QueryCellInteriorToDomain ||
		!staticRes.Sibson.PartitionOfUnityVerified || !staticRes.Sibson.SibsonLinearReproductionOK {
		t.Fatalf("expected exact Sibson linear reproduction on interior cell: %+v", staticRes.Sibson)
	}
	exactLinear := 2.5*req.SibsonQuery.X - 1.75*req.SibsonQuery.Y + 1.0
	if math.Abs(staticRes.Sibson.InterpolatedValue-exactLinear) > 1e-11 {
		t.Fatalf("expected Sibson affine exactness %g, got %g", exactLinear, staticRes.Sibson.InterpolatedValue)
	}

	// Full Stuart Lloyd CVT relaxation
	cvtRes, err := Tessellate(req)
	if err != nil {
		t.Fatalf("CVT Tessellate failed: %v", err)
	}
	if !cvtRes.PartitionAreaConservationVerified || !cvtRes.ConvexCellsVerified ||
		!cvtRes.DelaunayDualSymmetryVerified || !cvtRes.CircumcenterEquidistanceVerified ||
		!cvtRes.LloydMonotonicEnergyDescentVerified {
		t.Fatalf("expected all CVT certificates verified: %+v", cvtRes)
	}
	if cvtRes.FinalGershoEnergy >= 0.70*cvtRes.InitialGershoEnergy {
		t.Fatalf("expected substantial Gersho energy reduction: init=%g final=%g", cvtRes.InitialGershoEnergy, cvtRes.FinalGershoEnergy)
	}
	if cvtRes.Sibson == nil || !cvtRes.Sibson.SibsonLinearReproductionOK {
		t.Fatalf("expected Sibson linear reproduction after CVT relaxation: %+v", cvtRes.Sibson)
	}
}

func TestVoronoiValidationErrors(t *testing.T) {
	if _, err := Tessellate(TessellateRequest{Sites: []Point2D{{X: 0.5, Y: 0.5}}}); err == nil {
		t.Fatalf("expected error for < 2 sites")
	}
	if _, err := Tessellate(TessellateRequest{
		Sites:  []Point2D{{X: 0.2, Y: 0.2}, {X: 0.2, Y: 0.2}},
		Domain: BoundingBox{XMin: 0, XMax: 1, YMin: 0, YMax: 1},
	}); err == nil {
		t.Fatalf("expected error for duplicate sites")
	}
	if _, err := Tessellate(TessellateRequest{
		Sites:  []Point2D{{X: 0.2, Y: 0.2}, {X: 0.8, Y: 0.8}},
		Domain: BoundingBox{XMin: 1, XMax: 0, YMin: 0, YMax: 1},
	}); err == nil {
		t.Fatalf("expected error for inverted domain")
	}
}
