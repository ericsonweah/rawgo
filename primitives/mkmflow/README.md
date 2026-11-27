# `primitives/mkmflow` (`v0.1.0`)

Package mkmflow implements Malhotra, Pramodh Kumar & Maheshwari's O(|V|^3)
Reference-Potential Blocking-Flow & Min-Cut Certifier — the **550th
Milestone** standalone RawGo primitive (zero external/sibling dependencies),
grounded in V. M. Malhotra, M. Pramodh Kumar & S. N. Maheshwari (Information
Processing Letters 7(6):277-278, 1978 — "An O(|V|^3) Algorithm for Finding
Maximum Flows in Networks").

In each Dinic shortest-path level-DAG phase, MKM computes each alive vertex's
incoming/outgoing residual capacities in(v), out(v) and reference potential
rho(v) = min(in(v), out(v)) (with rho(s)=out(s), rho(t)=in(t)). Repeatedly
choosing r = argmin_v rho(v), greedily pushing rho(r) forward r -> t and
pulling rho(r) backward s <- r across topological levels without backtracking,
and pruning zero-potential vertices finds a blocking flow in O(V^2 + E) per
phase and O(V^3) total time without dynamic trees.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mkmflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mkmflow"
)

func main() {
	spec := mkmflow.PresetMKMFlowSpec("", "standalone-showcase")
	report, err := mkmflow.CertifyMKMFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified minimum cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated network link in Gbps.
- **`type MKMFlowReport`** — MKMFlowReport is the immutable SHA-256 certificate returned by CertifyMKMFlow.
  - `func CertifyMKMFlow(spec MKMFlowSpec) (*MKMFlowReport, error)` — CertifyMKMFlow executes Malhotra-Kumar-Maheshwari (1978) O(V^3) reference-potential max-flow/min-cut.
- **`type MKMFlowSpec`** — MKMFlowSpec configures an MKM (1978) O(V^3) reference-potential certification run.
  - `func PresetMKMFlowSpec(preset, topologyName string) MKMFlowSpec` — PresetMKMFlowSpec returns deterministic Spine-Leaf / Core-Edge topologies for the 550th Milestone primitive.

## Isolated Verification

```sh
cd primitives/mkmflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
