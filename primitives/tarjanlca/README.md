# `primitives/tarjanlca` (`v0.1.0`)

Package `tarjanlca` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/tarjanlca`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tarjanlca` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
)

func main() {
	spec := tarjanlca.PresetTarjanLCASpec("", "standalone-showcase")
	report, err := tarjanlca.CertifyTarjanLCA(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LCAPairQuery`** — LCAPairQuery specifies one offline supervision fault-containment pair query (UnitU, UnitV).
- **`type LCAResolvedItem`** — LCAResolvedItem records one offline query resolved during post-order Union-Find traversal.
- **`type TarjanLCAReport`** — TarjanLCAReport summarizes Tarjan's offline Union-Find LCA and blast-radius certification.
  - `func CertifyTarjanLCA(spec TarjanLCASpec) (*TarjanLCAReport, error)` — CertifyTarjanLCA executes Tarjan's offline Disjoint-Set Union-Find O((V + Q) alpha(V)) LCA certification.
- **`type TarjanLCASpec`** — TarjanLCASpec configures Tarjan's Offline Disjoint-Set Union-Find O((V + Q) alpha(V)) LCA certifier.
  - `func PresetTarjanLCASpec(preset, name string) TarjanLCASpec` — PresetTarjanLCASpec returns deterministic supervision tree topologies for Tarjan offline LCA certification.

## Isolated Verification

```sh
cd primitives/tarjanlca && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
