# `primitives/sosprog` (`v0.1.0`)

Package `sosprog` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/sosprog`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sosprog` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sosprog"
)

func main() {
	spec := sosprog.PresetBarrierPolynomialSpec("", "standalone-showcase")
	report, err := sosprog.CertifySOSPolynomialBarrier(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BarrierPolynomialSpec`** — BarrierPolynomialSpec configures a bivariate degree-4 host thermal/power/CPU stability polynomial.
  - `func PresetBarrierPolynomialSpec(preset, profileName string) BarrierPolynomialSpec` — PresetBarrierPolynomialSpec returns deterministic degree-4 host thermal/power stability polynomials.
- **`type PolynomialTerm`** — PolynomialTerm represents c * x1^Exp1 * x2^Exp2 with Exp1 + Exp2 <= 4.
- **`type SOSBarrierReport`** — SOSBarrierReport captures the Gram matrix optimization, spectral/Cholesky SOS certificate, or counterexample.
  - `func CertifySOSPolynomialBarrier(spec BarrierPolynomialSpec) (*SOSBarrierReport, error)` — CertifySOSPolynomialBarrier searches the exact 6-parameter Gram affine subspace Q(theta) = Q0 + sum_m theta_m B_m to maximize lambda_min(Q(theta)), verifies Cholesky L*L^T and exact polynomial identity p(x) == sum_k q_k(x)^2, or extracts a concrete counterexample (x1*, x2*) where p(x1*, x2*) < 0.
- **`type SOSSquareFactor`** — SOSSquareFactor records one polynomial q_k(x1, x2) in the decomposition p(x) = sum_k q_k(x)^2.

## Isolated Verification

```sh
cd primitives/sosprog && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
