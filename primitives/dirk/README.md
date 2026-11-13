# github.com/ericsonweah/rawgo/primitives/dirk

Zero-dependency standalone Go primitive implementing **Singly-Diagonally-Implicit & Explicit-First-Stage Diagonally-Implicit $L$-Stable Runge-Kutta Integrators (`SDIRK4(3)` & `ESDIRK3(2)`)** for stiff ODEs and singular-mass-matrix Index-1 DAEs $M y' = f(t, y)$, reusing **1 real $n \times n$ LU factorization of $W = M - h \gamma J$ per step** across all implicit stages and Modified-Newton iterations, with Butcher tree order, stage-order, and $A$/$L$-stability verification.

## Public API

- `Integrate(req IntegrateRequest) (IntegrateResult, error)`
- `IntegrateDAE(fn EvalFunc, jac JacobianFunc, mass [][]float64, req IntegrateRequest) (IntegrateResult, error)`
- `VerifyDIRKTableau(method string) (TableauVerification, error)`
- `BuildRobertsonSDIRKDAEBenchmark() IntegrateRequest`
- `BuildProtheroRobinsonESDIRKStageOrderBenchmark() IntegrateRequest`
