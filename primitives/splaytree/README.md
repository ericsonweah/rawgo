# `primitives/splaytree` (`v0.1.0`)

Package splaytree implements Sleator & Tarjan's (1985, JACM 32(3):652-686)
self-adjusting Splay Tree with zig, zig-zig, and zig-zag rotations and exact
rank-potential Access Lemma verification for hot inter-POP flow routing caches.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/splaytree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/splaytree"
)

func main() {
	spec := splaytree.PresetSplayTreeSpec("", "standalone-showcase")
	report, err := splaytree.CertifySplayTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FlowEntry`** — FlowEntry defines one routed flow key inserted into the Splay Tree.
- **`type SplayNodeSnapshot`** — SplayNodeSnapshot summarizes a top-of-tree hot flow after splaying the access trace.
- **`type SplayTreeReport`** — SplayTreeReport summarizes a Sleator-Tarjan Splay Tree working-set & Access Lemma proof.
  - `func CertifySplayTree(spec SplayTreeSpec) (*SplayTreeReport, error)` — CertifySplayTree executes Sleator-Tarjan splay operations and verifies the 3(r(t)-r(x))+1 Access Lemma at every step.
- **`type SplayTreeSpec`** — SplayTreeSpec configures a Sleator-Tarjan Splay Tree working-set certification run.
  - `func PresetSplayTreeSpec(preset, cacheName string) SplayTreeSpec` — PresetSplayTreeSpec returns one of three deterministic 16-flow POP cache workloads.

## Isolated Verification

```sh
cd primitives/splaytree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
