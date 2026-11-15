package eikonal

import (
	"math"
	"testing"
)

func TestViscosityHJB2DWindObstacleAndRollout(t *testing.T) {
	w, h := 25, 25
	driftX := make([][]float64, h)
	driftY := make([][]float64, h)
	obs := make([][]bool, h)
	for y := 0; y < h; y++ {
		driftX[y] = make([]float64, w)
		driftY[y] = make([]float64, w)
		obs[y] = make([]bool, w)
		for x := 0; x < w; x++ {
			// Swirl/crosswind bounded well below unit control speed v=1.0
			driftX[y][x] = 0.25 * math.Sin(float64(y)/4.0)
			driftY[y][x] = 0.20 * math.Cos(float64(x)/5.0)
		}
	}
	// Central obstacle barrier forcing non-convex viscosity path steering
	for y := 5; y <= 18; y++ {
		obs[y][12] = true
	}

	rep, err := SolveViscosityHJB2D(ViscosityHJBSpec{
		Width:         w,
		Height:        h,
		H:             0.2,
		DriftX:        driftX,
		DriftY:        driftY,
		Obstacles:     obs,
		TargetCells:   [][2]int{{21, 12}},
		ControlAngles: 32,
		Start:         [2]float64{3, 12},
	})
	if err != nil {
		t.Fatalf("SolveViscosityHJB2D failed: %v", err)
	}
	if !rep.Converged || !rep.MonotoneResidualPassed {
		t.Fatalf("expected converged monotone HJB solution, got converged=%v maxRes=%g sweeps=%d",
			rep.Converged, rep.MaxUpwindResidual, rep.Sweeps)
	}
	if rep.MaxUpwindResidual >= 1e-9 {
		t.Fatalf("expected machine-level upwind HJB residual < 1e-9, got %g", rep.MaxUpwindResidual)
	}
	if !rep.RolloutReachedTarget || len(rep.Trajectory) < 10 {
		t.Fatalf("expected closed-loop HJB rollout to steer around obstacle to target, reached=%v len=%d",
			rep.RolloutReachedTarget, len(rep.Trajectory))
	}
	for _, pt := range rep.Trajectory {
		ix, iy := int(math.Round(pt[0])), int(math.Round(pt[1]))
		if obs[iy][ix] {
			t.Fatalf("trajectory collided with obstacle cell (%d,%d)", ix, iy)
		}
	}
}

func TestIsaacsReachAvoidZeroSumSaddleAndDominance(t *testing.T) {
	w, h := 21, 21
	obs := make([][]bool, h)
	ctrl := make([][]float64, h)
	dist := make([][]float64, h)
	for y := 0; y < h; y++ {
		obs[y] = make([]bool, w)
		ctrl[y] = make([]float64, w)
		dist[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			ctrl[y][x] = 1.2
			dist[y][x] = 0.35
		}
	}
	for x := 6; x <= 14; x++ {
		obs[10][x] = true
	}

	rep, err := SolveIsaacsReachAvoid2D(IsaacsReachAvoidSpec{
		Width:            w,
		Height:           h,
		H:                0.25,
		ControlSpeed:     ctrl,
		DisturbanceBound: dist,
		Obstacles:        obs,
		TargetCells:      [][2]int{{10, 18}},
		GameAngles:       32,
		Start:            [2]float64{10, 2},
	})
	if err != nil {
		t.Fatalf("SolveIsaacsReachAvoid2D failed: %v", err)
	}
	if !rep.Converged || !rep.IsaacsConditionVerified {
		t.Fatalf("expected verified Isaacs saddle & HJI convergence, got converged=%v saddleGap=%g res=%g",
			rep.Converged, rep.MaxIsaacsSaddleGap, rep.MaxUpwindResidual)
	}
	if !rep.RobustDominatesNominal || !(rep.StartGameValue > rep.StartNominalValue) {
		t.Fatalf("expected robust Isaacs game value (%g) > nominal HJB value (%g), dominates=%v",
			rep.StartGameValue, rep.StartNominalValue, rep.RobustDominatesNominal)
	}
	if !rep.RobustRolloutReached {
		t.Fatalf("expected robust reach-avoid trajectory to reach target")
	}

	// Verify fail-closed rejection when disturbance authority >= control authority
	dist[5][5] = 1.2
	if _, err := SolveIsaacsReachAvoid2D(IsaacsReachAvoidSpec{
		Width:            w,
		Height:           h,
		H:                0.25,
		ControlSpeed:     ctrl,
		DisturbanceBound: dist,
		TargetCells:      [][2]int{{10, 18}},
		Start:            [2]float64{10, 2},
	}); err != ErrUncontrollableDisturbance {
		t.Fatalf("expected ErrUncontrollableDisturbance, got %v", err)
	}
}

func BenchmarkViscosityHJBAndIsaacs2D(b *testing.B) {
	w, h := 21, 21
	obs := make([][]bool, h)
	for y := 0; y < h; y++ {
		obs[y] = make([]bool, w)
	}
	for y := 4; y <= 15; y++ {
		obs[y][10] = true
	}
	spec := IsaacsReachAvoidSpec{
		Width:       w,
		Height:      h,
		H:           0.25,
		Obstacles:   obs,
		TargetCells: [][2]int{{17, 10}},
		GameAngles:  32,
		Start:       [2]float64{3, 10},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := SolveIsaacsReachAvoid2D(spec)
		if err != nil || !rep.IsaacsConditionVerified {
			b.Fatalf("unexpected error: %v", err)
		}
	}
}
