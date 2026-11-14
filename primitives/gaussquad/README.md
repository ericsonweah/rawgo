# `primitives/gaussquad` (`github.com/ericsonweah/rawgo/primitives/gaussquad`)

Zero-third-party-dependency standalone Go numerical quadrature, safeguarded 1D root-finding, and shape-preserving/smooth piecewise-cubic interpolation primitive (`CGO_ENABLED=0` compatible).

---

## Capabilities, Convergence Guarantees & Error Contracts

1. **Golub-Welsch Jacobi-Matrix Orthogonal Polynomial Quadrature (`BuildGolubWelschRule`, `IntegrateOnInterval`)**:
   - Symmetric tridiagonal Jacobi-matrix eigensolver (`tql2` Wilkinson-shift QR) generating sorted nodes $x_i$ and positive weights $w_i = \mu_0 v_{0,i}^2$ exact up to polynomial degree $2n - 1$ across `FamilyLegendre`, `FamilyChebyshev1`, `FamilyChebyshev2`, `FamilyLaguerre` ($x^\alpha e^{-x}, \alpha > -1$), `FamilyHermite` ($e^{-x^2}$), and `FamilyJacobi` ($(1-x)^\alpha (1+x)^\beta, \alpha,\beta > -1$).
   - Validates `OrderN >= 1` (`ErrInvalidOrder`), weight exponents (`ErrInvalidFamily`), and QR convergence (`ErrQRNonConvergence`).
2. **Embedded `G7-K15` Adaptive Quadrature & Non-Finite Guards (`IntegrateAdaptiveG7K15`)**:
   - Max-heap priority-queue adaptive interval bisection sharing 7 Legendre nodes inside 15 Kronrod nodes (`AbsTol`, `RelTol`, `MaxSubdivisions`).
   - **Non-Finite Integrand Guard**: Both `IntegrateOnInterval` and `IntegrateAdaptiveG7K15` inspect every integrand sample and immediately abort with `ErrNonFiniteIntegrand` if `fn(x)` returns `NaN` or `±Inf` (preventing silent `NaN` heap corruption), or `ErrInvalidInterval` on nil callbacks / non-finite bounds.
3. **Safeguarded Dekkers-Brent 1D Root-Finding (`BrentRoot`)**:
   - Combines inverse quadratic interpolation, secant steps, and guaranteed bisection fallback on a sign-change bracket $[a, b]$ with $f(a)f(b) \le 0$.
   - Requires finite endpoints and opposite signs (`ErrInvalidBracket`), guards against `NaN`/`±Inf` evaluations (`ErrNonFiniteIntegrand`), enforces `XTol`, `FTol`, and `MaxIterations` (`ErrRootNonConvergence`), and returns `BrentResult` (`Root`, `Residual`, `BracketWidth`, `Iterations`, `FunctionEvaluations`).
4. **1D Piecewise-Cubic Interpolation (`NaturalCubicSpline`, `PCHIPInterpolator`)**:
   - **`NaturalCubicSpline`**: $C^2$-continuous cubic spline solving the tridiagonal system with zero second derivatives at endpoints ($S''(x_0) = S''(x_{n-1}) = 0$); reproduces cubic polynomials to machine precision.
   - **`PCHIPInterpolator`**: Fritsch-Carlson monotone piecewise cubic Hermite interpolator ($C^1$-continuous) that preserves local monotonicity and eliminates Gibbs/Runge overshoot on step or monotone data.
   - Both provide `Eval(x)`, `Derivative(x)`, `SecondDerivative(x)`, and exact analytic `Integrate(a, b)`, and validate $\ge 2$ finite, strictly increasing knots $x_0 < x_1 < \dots < x_{n-1}$ (`ErrInvalidInterpolationData`).

---

## Limitations

- `IntegrateAdaptiveG7K15`, `BrentRoot`, `NaturalCubicSpline`, and `PCHIPInterpolator` target 1D scalar functions on finite intervals; out-of-range queries on splines extrapolate using the boundary cubic segment, so callers requiring clamped extrapolation should clamp $x$ to $[x_0, x_{n-1}]$.

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
