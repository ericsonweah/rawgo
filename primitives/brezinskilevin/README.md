# `primitives/brezinskilevin` (`v0.1.0`)

Package brezinskilevin implements C. Brezinski's (Numerische Mathematik 35:175-187,
1980, "A general extrapolation algorithm") & T. Havie's (BIT 19:204-213, 1979)
Recursive Triangular General Extrapolation Algorithm (E-Algorithm) & Multi-Basis
Auxiliary-Sequence FinOps Series Planner as RawGo's 592nd standalone zero-dependency
primitive.

Key mathematical guarantees verified on every run:
 1. Exact Multi-Basis Kernel Annihilation: For any sequence S_n = S* + sum_{j=1}^K c_j g_j(n),
    Brezinski's O(K^2) matrix-free triangular recurrence computes E_K^(0) == S* to IEEE-754
    machine precision without matrix inversion.
 2. Exact Bordered Linear-System Oracle Equivalence: E_K^(0) matches an independent
    (K+1)x(K+1) Gaussian-elimination partial-pivoting bordered determinant solver.
 3. High-Order Acceleration of Alternating & Monotone FinOps Series: Accelerates both
    alternating logarithmic/Gregory-Leibniz tails and monotone Euler-Maclaurin Basel
    (pi^2/6) reserve series to < 10^-11 absolute dollar error (> 10^8x precision gain).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brezinskilevin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brezinskilevin"
)

func main() {
	spec := brezinskilevin.PresetBrezinskiLevinSpec("", "standalone-showcase")
	report, err := brezinskilevin.SolveBrezinskiLevin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrezinskiLevinReport`** — BrezinskiLevinReport summarizes a Wave 92 (592nd) Brezinski E-Algorithm FinOps plan.
  - `func SolveBrezinskiLevin(spec BrezinskiLevinSpec) (*BrezinskiLevinReport, error)` — SolveBrezinskiLevin executes Brezinski's (592nd) General Extrapolation E-Algorithm FinOps planner.
- **`type BrezinskiLevinSpec`** — BrezinskiLevinSpec configures a Wave 92 (592nd) Brezinski E-Algorithm FinOps plan.
  - `func PresetBrezinskiLevinSpec(preset, plannerName string) BrezinskiLevinSpec` — PresetBrezinskiLevinSpec returns deterministic Wave 92 (592nd) FinOps presets.
- **`type ChannelExtrapolationAudit`** — ChannelExtrapolationAudit captures per-channel E-algorithm vs Gaussian-oracle & analytical metrics.
- **`type ExtrapolationChannel`** — ExtrapolationChannel configures one slowly converging FinOps reserve/discount series.

## Exported Functions

- `func BrezinskiEAlgorithm(seq []float64, aux [][]float64, orderK int) (estK float64, estPrev float64, cells int, err error)` — BrezinskiEAlgorithm executes Brezinski's (1980) recursive general extrapolation algorithm: seq has length >= orderK+1 (S_0..S_K), and aux has length orderK (aux[j-1][n] = g_j(n) for j=1..K, n=0..K). Returns E_K^(0), subdiagonal E_{K-1}^(1), and total triangular cells evaluated.
- `func SolveBorderedLinearOracle(seq []float64, aux [][]float64, orderK int) (float64, error)` — SolveBorderedLinearOracle solves the (K+1)x(K+1) linear system S_n = S* + sum_{j=1}^K c_j g_j(n) (n = 0..K) directly via Gaussian elimination with partial pivoting to cross-check E_K^(0).

## Isolated Verification

```sh
cd primitives/brezinskilevin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
