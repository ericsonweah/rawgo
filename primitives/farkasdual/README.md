# `primitives/farkasdual` (`v0.1.0`)

Package farkasdual implements a zero-dependency Farkas Lemma / LP-Duality
Multi-Tenant Quota Feasibility & Infeasibility Witness Certifier.

For a linear quota system maximize c^T x subject to A x <= b, x >= 0,
CertifyQuotaFeasibility runs an exact Two-Phase Simplex solver with Bland's
anti-cycling rule. When feasible and bounded, it verifies strong LP duality
(c^T x* == b^T y*); when infeasible, it extracts and algebraically verifies
an exact Farkas dual ray y >= 0 satisfying A^T y >= 0 and b^T y < 0,
providing an irrefutable O(mn)-checkable proof of policy contradiction.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/farkasdual` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/farkasdual"
)

func main() {
	spec := farkasdual.PresetQuotaLPSpec("", "standalone-showcase")
	report, err := farkasdual.CertifyQuotaFeasibility(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConstraintRow`** — ConstraintRow represents one linear inequality sum_j A_ij x_j <= b_i.
- **`type DualConstraintCertificate`** — DualConstraintCertificate records dual multiplier / Farkas ray weight on one constraint.
- **`type QuotaLPReport`** — QuotaLPReport contains either a verified primal-dual optimum or a Farkas infeasibility witness.
  - `func CertifyQuotaFeasibility(spec QuotaLPSpec) (*QuotaLPReport, error)` — CertifyQuotaFeasibility solves the primal-dual quota LP or extracts a verified Farkas certificate.
- **`type QuotaLPSpec`** — QuotaLPSpec configures a multi-tenant quota feasibility & Farkas witness check.
  - `func PresetQuotaLPSpec(preset, policyName string) QuotaLPSpec` — PresetQuotaLPSpec returns one of three canonical multi-tenant quota LP policies.

## Isolated Verification

```sh
cd primitives/farkasdual && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
