# `primitives/kuhnmunkres` (`v0.1.0`)

Package kuhnmunkres implements the O(n^3) Kuhn-Munkres (Hungarian) primal-dual
shortest-augmenting-path solver for minimum-cost bipartite workload-to-host-slot
bijection with exact complementary-slackness and reduced-cost certification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kuhnmunkres` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
)

func main() {
	spec := kuhnmunkres.PresetKuhnMunkresSpec("", "standalone-showcase")
	report, err := kuhnmunkres.CertifyKuhnMunkresAssignment(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KuhnMunkresPairItem`** — KuhnMunkresPairItem captures one matched workload -> host slot edge and its dual witnesses.
- **`type KuhnMunkresReport`** — KuhnMunkresReport contains the machine-checkable Kuhn-Munkres primal-dual assignment certificate.
  - `func CertifyKuhnMunkresAssignment(spec KuhnMunkresSpec) (*KuhnMunkresReport, error)` — CertifyKuhnMunkresAssignment solves the O(n^3) Kuhn-Munkres primal-dual assignment problem and verifies strong duality, dual feasibility, and complementary slackness.
- **`type KuhnMunkresSpec`** — KuhnMunkresSpec defines an N x M bipartite workload-to-NUMA/GPU slot assignment problem.
  - `func PresetKuhnMunkresSpec(preset, assignmentName string) KuhnMunkresSpec` — PresetKuhnMunkresSpec returns deterministic bare-metal NUMA/GPU slot assignment topologies.

## Isolated Verification

```sh
cd primitives/kuhnmunkres && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
