# `primitives/drummondlevin` (`v0.1.0`)

Package drummondlevin implements J. E. Drummond's ("A Formula for Summing Divergent
Series", Bulletin of the Australian Mathematical Society 6(1):69-84, 1972) and
D. Levin / E. J. Weniger's ("Nonlinear Sequence Transformations for the Acceleration of
Convergence and the Summation of Divergent Series", Comput. Phys. Rep. 10:189-371, 1989,
Section 8.2-8.3) Pochhammer-weighted rational forward-difference sequence transformation
(612th standalone RawGo primitive, zero external or sibling dependencies):

 1. Pure Drummond polynomial-remainder operator:
    D_k^{(n)} = Delta^k ( S_n / Delta S_n )  /  Delta^k ( 1 / Delta S_n )

 2. Pochhammer-weighted Drummond-Levin inverse-factorial operator (beta > 0):
    DL_k^{(n)} = Delta^k ( (beta + n)_k' * S_n / Delta S_n )
                 -------------------------------------------
                 Delta^k ( (beta + n)_k' *  1  / Delta S_n )

where (beta + n + j)_{k-1} = prod_{r=0}^{k-2} (beta + n + j + r) is the Pochhammer
rising factorial (1 when k == 1). At k == 1 both operators reduce identically to
Aitken's Delta^2 process, while for k >= 2 DL_k^{(n)} annihilates (k-1)-term inverse-
factorial asymptotic expansions to sub-picodollar precision.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/drummondlevin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
)

func main() {
	spec := drummondlevin.PresetDrummondLevinSpec("", "standalone-showcase")
	report, err := drummondlevin.SolveDrummondLevin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DrummondLevinReport`** — DrummondLevinReport summarizes Drummond-Levin rational sequence acceleration and kernel exactness.
  - `func SolveDrummondLevin(spec DrummondLevinSpec) (*DrummondLevinReport, error)` — SolveDrummondLevin evaluates the Pochhammer-weighted Drummond-Levin accelerator and verifies kernel exactness.
- **`type DrummondLevinSpec`** — DrummondLevinSpec configures a Drummond-Levin (1972) FinOps commitment sequence solve.
  - `func PresetDrummondLevinSpec(preset, plannerName string) DrummondLevinSpec` — PresetDrummondLevinSpec builds canonical FinOps commitment series for Drummond-Levin acceleration.

## Exported Functions

- `func AitkenDelta2(partialSums []float64) float64` — AitkenDelta2 computes classical order-1 Aitken acceleration on the final 3 partial sums.
- `func DrummondPolynomialTransform(partialSums []float64, n, k int) (float64, bool)` — DrummondPolynomialTransform evaluates pure Drummond (1972) D_k^{(n)} without Pochhammer weights, annihilating exact polynomial remainders S_n = S + Delta S_n * P_{k-1}(n).
- `func DrummondTransform(partialSums []float64, n, k int) (float64, bool)` — DrummondTransform evaluates the Pochhammer-weighted Drummond-Levin transformation DL_k^{(n)} (with shift parameter beta = 1.0) on partialSums[n .. n+k+1]. At k = 1, (beta+n+j)_0 = 1, reducing identically to Drummond's D_1^{(n)} and Aitken's Delta^2 process.
- `func VerifyPolynomialRemainderKernel() bool` — VerifyPolynomialRemainderKernel verifies BOTH: 1. Pure Drummond D_3^{(0)} exact annihilation on S_n = S + dS_n * P_2(n), AND 2. Pochhammer Drummond-Levin DL_3^{(0)} exact annihilation on inverse-Pochhammer remainders!

## Isolated Verification

```sh
cd primitives/drummondlevin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
