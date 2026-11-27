# `primitives/homeierjtrans` (`v0.1.0`)

Package homeierjtrans implements H. H. H. Homeier's
(J. Comput. Appl. Math. 122(1-2):81-147, 2000) Hierarchical Iterative
Two-Step Nonlinear J-Transformation Sequence Accelerator
(616th standalone RawGo primitive, zero external or sibling dependencies).

Homeier's J-transformation computes nested divided differences on nodes
x_n = 1 / (beta + n):
  N_n^(0) = S_n / omega_n,   D_n^(0) = 1 / omega_n
  N_n^(j) = (N_{n+1}^(j-1) - N_n^(j-1)) / delta_{n, j-1}
  D_n^(j) = (D_{n+1}^(j-1) - D_n^(j-1)) / delta_{n, j-1}
with delta_{n, j-1} = x_{n+j} - x_n = 1/(beta + n + j) - 1/(beta + n).
Because the k-th Newton divided difference [x_n, ..., x_{n+k}] annihilates
every polynomial of degree <= k-1 in x_n = (beta + n)^(-1), J_k^(n) = N_n^(k)/D_n^(k)
annihilates asymptotic inverse-power Poincare tails without high-power overflow.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/homeierjtrans` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
)

func main() {
	spec := homeierjtrans.PresetHomeierJSpec("", "standalone-showcase")
	report, err := homeierjtrans.SolveHomeierJ(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HomeierJReport`** — HomeierJReport records certified Homeier (2000) J-transformation sequence acceleration results.
  - `func SolveHomeierJ(spec HomeierJSpec) (*HomeierJReport, error)` — SolveHomeierJ evaluates Homeier's (2000) iterative J-transformation and seals a FinOps receipt.
- **`type HomeierJSpec`** — HomeierJSpec configures a Homeier (2000) J-transformation FinOps reserve solver run.
  - `func PresetHomeierJSpec(preset, plannerName string) HomeierJSpec` — PresetHomeierJSpec returns deterministic equilibrium, warn, and breach presets (616th).

## Exported Functions

- `func AitkenDelta2(partialSums []float64) float64` — AitkenDelta2 computes Aitken's (1926) classic Delta^2 estimate on the last three partial sums.
- `func HomeierJTransform(partialSums []float64, k int, beta float64, remainderMode string) (float64, error)` — HomeierJTransform evaluates Homeier's (2000) iterative divided-difference J_k^(n) transformation using remainder mode ("v_aitken" | "t_delta" | "u_levin") and shift beta > 0.
- `func VerifyInversePowerKernelExactness() bool` — VerifyInversePowerKernelExactness verifies that Homeier's J-transformation annihilates S_n = S* + omega_n * sum_{m=0}^{k-1} c_m * (beta+n)^(-m) to machine precision AND reduces identically to Aitken's Delta^2 at k = 1 under t_delta remainder.

## Isolated Verification

```sh
cd primitives/homeierjtrans && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
