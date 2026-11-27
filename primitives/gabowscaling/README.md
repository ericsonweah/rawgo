# `primitives/gabowscaling` (`v0.1.0`)

Package gabowscaling implements Harold N. Gabow's O(|V||E| log U) Bit-Scaling
Capacity-Doubling Maximum-Flow & Minimum-Cut Certifier (566th standalone
RawGo primitive, zero external/sibling dependencies), grounded in H. N. Gabow
(Journal of Computer and System Sciences 31(2):148-168, 1985 — "Scaling
Algorithms for Network Problems").

Scales integer arc capacities bit-by-bit from most-significant bit
b = floor(log2(U)) down to 0: at phase b, doubles the valid s-t flow
f(e) <- 2*f(e) and updates scaled capacities c_b(e) = 2*c_{b+1}(e) + ((c(e)>>b)&1).
Because the previous phase ended with a saturated cut of capacity c_{b+1}(S, T),
doubling and adding at most +1 per crossing arc leaves residual cut capacity
<= |E|, bounding total phase augmentation DeltaF_b <= |E| at every bit phase!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gabowscaling` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
)

func main() {
	spec := gabowscaling.PresetGabowScalingSpec("", "standalone-showcase")
	report, err := gabowscaling.CertifyGabowScaling(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BitPhaseTelemetry`** — BitPhaseTelemetry records flow doubling and augmentation work at bit position b.
- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified minimum cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated network link in Gbps.
- **`type FlowCertificate`** — FlowCertificate captures low-level Graph.MaxFlow bit-scaling invariants.
- **`type GabowScalingReport`** — GabowScalingReport is the immutable SHA-256 certificate returned by CertifyGabowScaling.
  - `func CertifyGabowScaling(spec GabowScalingSpec) (*GabowScalingReport, error)` — CertifyGabowScaling runs Gabow's (1985) O(|V||E| log U) bit-scaling max-flow & min-cut certifier on spec and emits a deterministic SHA-256 certificate.
- **`type GabowScalingSpec`** — GabowScalingSpec configures a Gabow (1985) bit-scaling max-flow / min-cut run.
  - `func PresetGabowScalingSpec(preset, topologyName string) GabowScalingSpec` — PresetGabowScalingSpec returns canonical bit-scaling backbone presets for RawGo /networking.
- **`type Graph`** — Graph is a standalone directed capacitated network for Gabow bit-scaling.
  - `func NewGraph(n int) *Graph` — NewGraph allocates a directed graph on n >= 2 vertices.
  - `func (g *Graph) AddEdge(u, v int, cap int64) error` — AddEdge adds a directed arc u -> v with non-negative integer capacity cap.
  - `func (g *Graph) MaxFlow(s, t int) (*FlowCertificate, error)` — MaxFlow executes Gabow's (1985) O(|V||E| log U) bit-scaling capacity-doubling maximum-flow algorithm and cross-verifies against Edmonds-Karp.

## Isolated Verification

```sh
cd primitives/gabowscaling && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
