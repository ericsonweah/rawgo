# `primitives/kargerstein` (`v0.1.0`)

Package kargerstein implements David R. Karger & Clifford Stein's (1996)
O(n^2 log^3 n) recursive randomized contraction algorithm ("A New Approach to
the Minimum Cut Problem", Journal of the ACM 43(4):601-640), splitting at
t = ceil(1 + n/sqrt(2)) with exact base-case enumeration and deterministic
Edmonds-Karp max-flow cross-certification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kargerstein` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kargerstein"
)

func main() {
	spec := kargerstein.PresetKargerSteinSpec("", "standalone-showcase")
	report, err := kargerstein.CertifyKargerStein(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KargerSteinEdge`** — KargerSteinEdge defines an undirected weighted peering link between two nodes.
- **`type KargerSteinReport`** — KargerSteinReport summarizes Karger-Stein (1996) recursive FastCut global min-cut certification.
  - `func CertifyKargerStein(spec KargerSteinSpec) (*KargerSteinReport, error)` — CertifyKargerStein executes Karger-Stein (1996) recursive FastCut across boosted trials and verifies the global minimum cut against deterministic Edmonds-Karp s-t max-flow.
- **`type KargerSteinSpec`** — KargerSteinSpec configures a Karger-Stein FastCut global minimum-cut certification run.
  - `func PresetKargerSteinSpec(preset, topologyName string) KargerSteinSpec` — PresetKargerSteinSpec returns deterministic mesh presets for Karger-Stein (1996) FastCut certification.
- **`type KargerSteinTrialAudit`** — KargerSteinTrialAudit records per-trial FastCut tree recursion telemetry.

## Exported Functions

- `func SqrtTwoSplitTarget(k int) int` — SqrtTwoSplitTarget computes Karger-Stein's exact split threshold ceil(1 + k/sqrt(2)).

## Isolated Verification

```sh
cd primitives/kargerstein && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
