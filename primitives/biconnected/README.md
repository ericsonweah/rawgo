# `primitives/biconnected` (`v0.1.0`)

Package `biconnected` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/biconnected`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/biconnected` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/biconnected"
)

func main() {
	spec := biconnected.PresetBiconnectedSpec("", "standalone-showcase")
	report, err := biconnected.CertifyBiconnected(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BiconnectedBlockItem`** — BiconnectedBlockItem records one maximal 2-vertex-connected block extracted from the Hopcroft-Tarjan edge stack.
- **`type BiconnectedReport`** — BiconnectedReport summarizes Hopcroft-Tarjan O(V + E) biconnected block and articulation cut-vertex certification.
  - `func CertifyBiconnected(spec BiconnectedSpec) (*BiconnectedReport, error)` — CertifyBiconnected executes Hopcroft & Tarjan's O(V + E) edge-stack biconnected components & cut-vertex certifier.
- **`type BiconnectedSpec`** — BiconnectedSpec configures the Hopcroft-Tarjan O(V + E) edge-stack biconnected components certifier.
  - `func PresetBiconnectedSpec(preset, name string) BiconnectedSpec` — PresetBiconnectedSpec returns deterministic supervision meshes for Hopcroft-Tarjan biconnected certification.
- **`type MeshEdge`** — MeshEdge represents an undirected supervision link {U, V}.

## Isolated Verification

```sh
cd primitives/biconnected && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
