package control

import (
	"math"
	"testing"
)

func TestKalmanFilterJosephFormDiscreteLQRAndAntiWindupPID(t *testing.T) {
	// 1. 1D Position-Velocity Kalman Filter tracking a constant-velocity target v = 2.0 m/s
	dt := 0.1
	f := [][]float64{{1, dt}, {0, 1}}
	h := [][]float64{{1, 0}}
	q := [][]float64{{1e-4, 0}, {0, 1e-4}}
	r := [][]float64{{0.05}}
	p0 := [][]float64{{1, 0}, {0, 1}}

	kf, err := NewKalmanFilter([]float64{0, 0}, p0, f, nil, h, q, r)
	if err != nil {
		t.Fatalf("NewKalmanFilter failed: %v", err)
	}
	for k := 1; k <= 50; k++ {
		truePos := 2.0 * float64(k) * dt
		_, _ = kf.Predict(nil)
		_, _ = kf.Update([]float64{truePos})
	}
	st := kf.State()
	if math.Abs(st[0]-10.0) > 0.05 || math.Abs(st[1]-2.0) > 0.05 {
		t.Fatalf("expected KF state near (pos=10.0, vel=2.0), got %v", st)
	}

	// 2. Discrete LQR stabilizing double-integrator x_{k+1} = A x_k + B u_k
	a := [][]float64{{1, 0.1}, {0, 1}}
	b := [][]float64{{0.005}, {0.1}}
	qMat := [][]float64{{1, 0}, {0, 1}}
	rMat := [][]float64{{0.1}}

	lqr, err := SolveDiscreteLQR(a, b, qMat, rMat, 500, 1e-11)
	if err != nil {
		t.Fatalf("SolveDiscreteLQR failed: %v", err)
	}
	if lqr.Residual > 1e-9 {
		t.Fatalf("expected DARE residual <= 1e-9, got %e", lqr.Residual)
	}
	// Simulate closed-loop trajectory x_{k+1} = (A - B*K) x_k from initial state [5, -2]
	x := []float64{5.0, -2.0}
	for step := 0; step < 120; step++ {
		u := -(lqr.GainK[0][0]*x[0] + lqr.GainK[0][1]*x[1])
		x0Next := a[0][0]*x[0] + a[0][1]*x[1] + b[0][0]*u
		x1Next := a[1][0]*x[0] + a[1][1]*x[1] + b[1][0]*u
		x[0], x[1] = x0Next, x1Next
	}
	if math.Abs(x[0]) > 1e-3 || math.Abs(x[1]) > 1e-3 {
		t.Fatalf("expected LQR closed-loop state to converge to 0, got %v", x)
	}

	// 3. Anti-Windup PID Controller
	pid := ZieglerNicholsPID(4.0, 1.0, -10.0, 10.0)
	plant := 0.0
	for step := 0; step < 200; step++ {
		u := pid.Step(1.0, plant, 0.02)
		plant += 0.02 * (-plant + u)
	}
	if math.Abs(plant-1.0) > 0.02 {
		t.Fatalf("expected PID plant to track setpoint 1.0, got %.4f", plant)
	}
}
