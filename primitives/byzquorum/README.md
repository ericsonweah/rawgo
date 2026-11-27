# `primitives/byzquorum` (`v0.1.0`)

Package byzquorum implements a zero-dependency Asymmetric Byzantine Quorum
System & Fail-Prone Slice Verifier (Cachin & Tackmann B^3 consistency and
availability model).

Each participating node declares subjective quorum slices over the fleet
universe. VerifyAsymmetricByzantineQuorum enumerates all minimal valid
quorums closed under slice satisfaction, checks pairwise honest intersection
(Q_i ∩ Q_j) \ F != ∅ across every admissible Byzantine fault set F of size
up to MaxByzantineFaults, and verifies per-node liveness availability.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/byzquorum` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/byzquorum"
)

func main() {
	spec := byzquorum.PresetAsymmetricQuorumSpec("", "standalone-showcase")
	report, err := byzquorum.VerifyAsymmetricByzantineQuorum(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AsymmetricQuorumReport`** — AsymmetricQuorumReport summarizes Cachin-Tackmann B^3 safety and liveness results.
  - `func VerifyAsymmetricByzantineQuorum(spec AsymmetricQuorumSpec) (*AsymmetricQuorumReport, error)` — VerifyAsymmetricByzantineQuorum enumerates minimal quorums and verifies Cachin-Tackmann B^3 safety & liveness.
- **`type AsymmetricQuorumSpec`** — AsymmetricQuorumSpec configures an asymmetric Byzantine quorum verification.
  - `func PresetAsymmetricQuorumSpec(preset, clusterName string) AsymmetricQuorumSpec` — PresetAsymmetricQuorumSpec returns one of three canonical multi-region fleet quorum topologies.
- **`type NodeSlicePolicy`** — NodeSlicePolicy defines a host's subjective trust slices (any one slice suffices locally).
- **`type QuorumPairAudit`** — QuorumPairAudit records the worst-case honest intersection between two minimal quorums.

## Isolated Verification

```sh
cd primitives/byzquorum && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
