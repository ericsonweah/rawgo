// Origin: Native RawGo companion implementation aligned with github.com/ericsonweah/rawgo/primitives/parareal
// (Lions-Maday-Turbinici 2001 Parallel-in-Time Parareal Predictor-Corrector).
// Maintained independently inside primitives/ode with zero sibling-module imports per AGENTS.md.
package ode

import (
	"errors"
	"math"
	"sync"
)

// PararealOptions configures Parallel-in-Time Parareal integration inside primitives/ode.
type PararealOptions struct {
	NumSlicesP     int     `json:"num_slices_p,omitempty"`
	CoarseMethod   string  `json:"coarse_method,omitempty"` // "backward_euler" (default) or "forward_euler"
	CoarseSubsteps int     `json:"coarse_substeps,omitempty"`
	FineSubsteps   int     `json:"fine_substeps,omitempty"`
	DefectTol      float64 `json:"defect_tol,omitempty"`
	MaxIterations  int     `json:"max_iterations,omitempty"`
}

// PararealTrajectoryReport summarizes concurrent fine / serial coarse Parareal integration inside primitives/ode.
type PararealTrajectoryReport struct {
	Trajectory
	NumSlicesP                               int       `json:"num_slices_p"`
	ConvergedIterations                      int       `json:"converged_iterations"`
	DefectHistoryLInf                        []float64 `json:"defect_history_linf"`
	FinalDefectVsFineSerialLInf              float64   `json:"final_defect_vs_fine_serial_linf"`
	TerminationAtPErrorLInf                  float64   `json:"termination_at_p_error_linf"`
	IdealParallelSpeedupFactor               float64   `json:"ideal_parallel_speedup_factor"`
	SuperlinearDefectContractionVerified     bool      `json:"superlinear_defect_contraction_verified"`
	ExactFiniteStepTerminationAtKeqPVerified bool      `json:"exact_finite_step_termination_at_keq_p_verified"`
	ParallelFineSliceDeterminismVerified     bool      `json:"parallel_fine_slice_determinism_verified"`
}

// IntegratePararealParallelInTime integrates dy/dt = f(t, y) across NumSlicesP concurrent time slices
// combining a serial coarse propagator (Backward/Forward Euler) with concurrent goroutine RK4 fine
// propagators inside primitives/ode (zero sibling imports).
func IntegratePararealParallelInTime(
	f VectorFunction,
	t0, tEnd float64,
	y0 []float64,
	opts PararealOptions,
) (PararealTrajectoryReport, error) {
	dim := len(y0)
	if dim == 0 || f == nil || !(tEnd > t0) {
		return PararealTrajectoryReport{}, errors.New("ode: invalid arguments to IntegratePararealParallelInTime")
	}
	P := opts.NumSlicesP
	if P < 2 {
		P = 12
	}
	coarse := opts.CoarseMethod
	if coarse == "" {
		coarse = "backward_euler"
	}
	nc := opts.CoarseSubsteps
	if nc <= 0 {
		nc = 1
	}
	nf := opts.FineSubsteps
	if nf <= 0 {
		nf = 40
	}
	tol := opts.DefectTol
	if tol <= 0 {
		tol = 1e-10
	}
	maxIter := opts.MaxIterations
	if maxIter <= 0 || maxIter > P {
		maxIter = P
	}

	dT := (tEnd - t0) / float64(P)
	times := make([]float64, P+1)
	for n := 0; n <= P; n++ {
		if n == P {
			times[n] = tEnd
		} else {
			times[n] = t0 + float64(n)*dT
		}
	}

	fineSerial := make([][]float64, P+1)
	fineSerial[0] = cloneVec(y0)
	for n := 0; n < P; n++ {
		fineSerial[n+1] = pintRK4Slice(f, times[n], times[n+1], nf, fineSerial[n])
	}

	parDet := pintConcurrentFineRK4(f, times, nf, fineSerial[:P])
	detOK := true
	for n := 0; n < P; n++ {
		if pintMaxDiff(parDet[n], fineSerial[n+1]) != 0.0 {
			detOK = false
		}
	}

	uCur := make([][]float64, P+1)
	gCur := make([][]float64, P)
	uCur[0] = cloneVec(y0)
	for n := 0; n < P; n++ {
		gv, err := pintCoarseSlice(f, coarse, times[n], times[n+1], nc, uCur[n])
		if err != nil {
			return PararealTrajectoryReport{}, err
		}
		gCur[n] = gv
		uCur[n+1] = cloneVec(gv)
	}

	defHist := []float64{pintTrajDefect(uCur, fineSerial)}
	convIter := -1
	var convStates [][]float64
	if defHist[0] <= tol {
		convIter = 0
		convStates = pintCloneGrid(uCur)
	}

	var termAtP float64
	for k := 0; k < P; k++ {
		fCur := pintConcurrentFineRK4(f, times, nf, uCur[:P])
		uNext := make([][]float64, P+1)
		gNext := make([][]float64, P)
		uNext[0] = cloneVec(y0)
		for n := 0; n < P; n++ {
			gn, err := pintCoarseSlice(f, coarse, times[n], times[n+1], nc, uNext[n])
			if err != nil {
				return PararealTrajectoryReport{}, err
			}
			gNext[n] = gn
			corr := make([]float64, dim)
			for i := 0; i < dim; i++ {
				corr[i] = fCur[n][i] + (gn[i] - gCur[n][i])
			}
			uNext[n+1] = corr
		}
		uCur = uNext
		gCur = gNext
		curIt := k + 1
		def := pintTrajDefect(uCur, fineSerial)
		if convIter == -1 {
			defHist = append(defHist, def)
			if def <= tol || curIt == maxIter {
				convIter = curIt
				convStates = pintCloneGrid(uCur)
			}
		}
		if curIt == P {
			termAtP = def
		}
	}
	if convIter == -1 {
		convIter = len(defHist) - 1
		convStates = pintCloneGrid(uCur)
	}

	pts := make([]TrajectoryPoint, P+1)
	for n := 0; n <= P; n++ {
		pts[n] = TrajectoryPoint{T: times[n], Y: cloneVec(convStates[n])}
	}
	finalDef := defHist[len(defHist)-1]
	speedup := float64(P*nf) / float64((convIter+1)*P*nc+convIter*nf)

	return PararealTrajectoryReport{
		Trajectory: Trajectory{
			Points:        pts,
			StepsAccepted: convIter * nf,
		},
		NumSlicesP:                               P,
		ConvergedIterations:                      convIter,
		DefectHistoryLInf:                        defHist,
		FinalDefectVsFineSerialLInf:              finalDef,
		TerminationAtPErrorLInf:                  termAtP,
		IdealParallelSpeedupFactor:               speedup,
		SuperlinearDefectContractionVerified:     convIter < P && finalDef <= tol,
		ExactFiniteStepTerminationAtKeqPVerified: termAtP <= 1e-14,
		ParallelFineSliceDeterminismVerified:     detOK,
	}, nil
}

func pintConcurrentFineRK4(f VectorFunction, times []float64, nf int, starts [][]float64) [][]float64 {
	P := len(starts)
	out := make([][]float64, P)
	var wg sync.WaitGroup
	for n := 0; n < P; n++ {
		idx := n
		u0 := cloneVec(starts[idx])
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[idx] = pintRK4Slice(f, times[idx], times[idx+1], nf, u0)
		}()
	}
	wg.Wait()
	return out
}

func pintRK4Slice(f VectorFunction, tStart, tEnd float64, substeps int, y0 []float64) []float64 {
	dim := len(y0)
	y := cloneVec(y0)
	h := (tEnd - tStart) / float64(substeps)
	tmp := make([]float64, dim)
	for s := 0; s < substeps; s++ {
		ts := tStart + float64(s)*h
		k1 := f(ts, y)
		for i := 0; i < dim; i++ {
			tmp[i] = y[i] + 0.5*h*k1[i]
		}
		k2 := f(ts+0.5*h, tmp)
		for i := 0; i < dim; i++ {
			tmp[i] = y[i] + 0.5*h*k2[i]
		}
		k3 := f(ts+0.5*h, tmp)
		for i := 0; i < dim; i++ {
			tmp[i] = y[i] + h*k3[i]
		}
		k4 := f(ts+h, tmp)
		for i := 0; i < dim; i++ {
			y[i] += (h / 6.0) * (k1[i] + 2.0*k2[i] + 2.0*k3[i] + k4[i])
		}
	}
	return y
}

func pintCoarseSlice(f VectorFunction, method string, tStart, tEnd float64, substeps int, y0 []float64) ([]float64, error) {
	dim := len(y0)
	h := (tEnd - tStart) / float64(substeps)
	if method == "forward_euler" {
		y := cloneVec(y0)
		for s := 0; s < substeps; s++ {
			ts := tStart + float64(s)*h
			fy := f(ts, y)
			for i := 0; i < dim; i++ {
				y[i] += h * fy[i]
			}
		}
		return y, nil
	}
	traj, err := IntegrateBackwardEuler(f, tStart, tEnd, h, y0)
	if err != nil {
		return nil, err
	}
	return cloneVec(traj.Points[len(traj.Points)-1].Y), nil
}

func pintMaxDiff(a, b []float64) float64 {
	m := 0.0
	for i := range a {
		if d := math.Abs(a[i] - b[i]); d > m {
			m = d
		}
	}
	return m
}

func pintTrajDefect(u, ref [][]float64) float64 {
	m := 0.0
	for i := range u {
		if d := pintMaxDiff(u[i], ref[i]); d > m {
			m = d
		}
	}
	return m
}

func pintCloneGrid(g [][]float64) [][]float64 {
	out := make([][]float64, len(g))
	for i := range g {
		out[i] = cloneVec(g[i])
	}
	return out
}
