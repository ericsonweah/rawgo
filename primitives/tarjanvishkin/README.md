# `primitives/tarjanvishkin` (`v0.1.0`)

Package tarjanvishkin implements Tarjan-Vishkin (SIAM J. Comput., 1985) biconnected
ear-decomposition, articulation cut-vertex / bridge detection, Menger 2-vertex-disjoint
path witnesses, and vertex-removal BFS oracle parity verification (489th RawGo Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tarjanvishkin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
)

func main() {
	spec := tarjanvishkin.PresetTarjanVishkinSpec("", "standalone-showcase")
	report, err := tarjanvishkin.CertifyTarjanVishkin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BackboneEdge`** — BackboneEdge defines an undirected weighted transit link in the multiregion topology.
- **`type DisjointPairAudit`** — DisjointPairAudit summarizes Menger 2-vertex-disjoint routing verification for one site pair.
- **`type DisjointPairQuery`** — DisjointPairQuery asks for two internally vertex-disjoint simple paths between Source and Target.
- **`type EarChainItem`** — EarChainItem summarizes one ear P_k in the open ear decomposition.
- **`type TarjanVishkinReport`** — TarjanVishkinReport summarizes a verified Tarjan-Vishkin ear decomposition & biconnectivity run.
  - `func CertifyTarjanVishkin(spec TarjanVishkinSpec) (*TarjanVishkinReport, error)` — CertifyTarjanVishkin executes Tarjan-Vishkin cut-vertex/bridge analysis, open ear decomposition, Menger 2-vertex-disjoint path synthesis, and vertex-removal BFS oracle parity verification.
- **`type TarjanVishkinSpec`** — TarjanVishkinSpec configures a Tarjan-Vishkin open ear decomposition & Menger certification run.
  - `func PresetTarjanVishkinSpec(preset, topologyName string) TarjanVishkinSpec` — PresetTarjanVishkinSpec returns one of the three canonical Tarjan-Vishkin biconnected ear presets.

## Isolated Verification

```sh
cd primitives/tarjanvishkin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
