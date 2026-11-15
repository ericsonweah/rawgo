package scicomp

import (
	"context"
	"math"

	"github.com/ericsonweah/rawgo/primitives/eikonal"
)

// HJBIsaacsDiagnosticsRequest configures 2D Viscosity Hamilton-Jacobi-Bellman optimal control
// and 2-player zero-sum Hamilton-Jacobi-Isaacs reach-avoid PDE diagnostics under CPUBudget.
type HJBIsaacsDiagnosticsRequest struct {
	GridSize         int     `json:"grid_size,omitempty"`
	GridSpacing      float64 `json:"grid_spacing,omitempty"`
	ControlSpeed     float64 `json:"control_speed,omitempty"`
	DisturbanceBound float64 `json:"disturbance_bound,omitempty"`
	ControlAngles    int     `json:"control_angles,omitempty"`
}

// HJBIsaacsDiagnosticsResult reports converged viscosity HJB and zero-sum Isaacs game certificates.
type HJBIsaacsDiagnosticsResult struct {
	ViscosityHJB   eikonal.ViscosityHJBReport     `json:"viscosity_hjb"`
	IsaacsGame     eikonal.IsaacsReachAvoidReport `json:"isaacs_game"`
	AllCertified   bool                           `json:"all_certified"`
}

// RunViscosityHJBAndIsaacsDiagnostics executes Crandall-Lions monotone Zhao Fast-Sweeping 2D
// Viscosity HJB and 2-player zero-sum Isaacs reach-avoid PDEs under bounded CPU admission control.
func (p *Pack) RunViscosityHJBAndIsaacsDiagnostics(ctx context.Context, req HJBIsaacsDiagnosticsRequest) (*HJBIsaacsDiagnosticsResult, error) {
	var out *HJBIsaacsDiagnosticsResult
	err := p.CPUBudget.Execute(ctx, func(_ context.Context) error {
		n := req.GridSize
		if n < 11 {
			n = 21
		}
		if n > 61 {
			n = 61
		}
		h := req.GridSpacing
		if !(h > 0) {
			h = 0.25
		}
		vc := req.ControlSpeed
		if !(vc > 0) {
			vc = 1.20
		}
		db := req.DisturbanceBound
		if !(db > 0) {
			db = 0.30
		}
		angles := req.ControlAngles
		if angles <= 0 {
			angles = 32
		}

		driftX := make([][]float64, n)
		driftY := make([][]float64, n)
		ctrl := make([][]float64, n)
		dist := make([][]float64, n)
		obs := make([][]bool, n)
		mid := n / 2
		for y := 0; y < n; y++ {
			driftX[y] = make([]float64, n)
			driftY[y] = make([]float64, n)
			ctrl[y] = make([]float64, n)
			dist[y] = make([]float64, n)
			obs[y] = make([]bool, n)
			for x := 0; x < n; x++ {
				driftX[y][x] = 0.15 * math.Sin(float64(y)/4.0)
				driftY[y][x] = 0.12 * math.Cos(float64(x)/4.0)
				ctrl[y][x] = vc
				dist[y][x] = db
			}
		}
		for y := n / 4; y <= (3*n)/4; y++ {
			obs[y][mid] = true
		}
		start := [2]float64{2, float64(mid)}
		targets := [][2]int{{n - 3, mid}}

		hjbRep, err := eikonal.SolveViscosityHJB2D(eikonal.ViscosityHJBSpec{
			Width:         n,
			Height:        n,
			H:             h,
			ControlSpeed:  ctrl,
			DriftX:        driftX,
			DriftY:        driftY,
			Obstacles:     obs,
			TargetCells:   targets,
			ControlAngles: angles,
			Start:         start,
		})
		if err != nil {
			return err
		}

		isaacsRep, err := eikonal.SolveIsaacsReachAvoid2D(eikonal.IsaacsReachAvoidSpec{
			Width:            n,
			Height:           n,
			H:                h,
			ControlSpeed:     ctrl,
			DisturbanceBound: dist,
			DriftX:           driftX,
			DriftY:           driftY,
			Obstacles:        obs,
			TargetCells:      targets,
			GameAngles:       angles,
			Start:            start,
		})
		if err != nil {
			return err
		}

		out = &HJBIsaacsDiagnosticsResult{
			ViscosityHJB: hjbRep,
			IsaacsGame:   isaacsRep,
			AllCertified: hjbRep.MonotoneResidualPassed &&
				hjbRep.RolloutReachedTarget &&
				isaacsRep.IsaacsConditionVerified &&
				isaacsRep.RobustDominatesNominal &&
				isaacsRep.RobustRolloutReached,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
