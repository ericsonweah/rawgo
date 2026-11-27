# `primitives/cholesky` (`v0.1.0`)

Package `cholesky` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/cholesky`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cholesky` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cholesky"
)

func main() {
	spec := cholesky.PresetCholeskySpec("", "standalone-showcase")
	report, err := cholesky.CertifyCholeskyInertia(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CholeskyPivotItem`** — CholeskyPivotItem reports L_kk / D_k diagonal pivot and solved response for one bare-metal NUMA/RDMA node.
- **`type CholeskyReport`** — CholeskyReport captures Banachiewicz-Cholesky L*L^T and Sylvester inertia (n_+, n_-, n_0) certificates.
  - `func CertifyCholeskyInertia(spec CholeskySpec) (*CholeskyReport, error)` — CertifyCholeskyInertia runs Banachiewicz-Cholesky L*L^T and Bunch-Kaufman/pivoted L*D*L^T Sylvester inertia analysis.
- **`type CholeskySpec`** — CholeskySpec configures Banachiewicz-Cholesky SPD L*L^T and diagonal-pivoted P*A*P^T = L*D*L^T Sylvester inertia certification.
  - `func PresetCholeskySpec(preset, matrixName string) CholeskySpec` — PresetCholeskySpec returns deterministic NUMA/RDMA stiffness & affinity Gramian presets.

## Isolated Verification

```sh
cd primitives/cholesky && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
