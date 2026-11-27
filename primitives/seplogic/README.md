# `primitives/seplogic` (`v0.1.0`)

Package seplogic implements Reynolds/O'Hearn Concurrent Separation Logic
symbolic heaps (Pi | Sigma), Boyland fractional read/write permissions,
spatial separating conjunction (*), magic wand (-*), and Frame Rule verification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/seplogic` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/seplogic"
)

func main() {
	report, err := seplogic.VerifyWorkloadResourceSeparation(seplogic.WorkloadSeparationSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CommandOp`** — CommandOp models a Hoare/Separation-Logic resource mutation step {P} cmd {Q}.
- **`type Heaplet`** — Heaplet represents an atomic spatial resource assertion in a Symbolic Heap Sigma: - PointsTo: ResourceID |->_{PermNum/PermDen} (Owner, Value) - ShmRange: [ShmStart .. ShmStart+ShmBytes) owned with fractional permission PermNum/PermDen
  - `func CheckSeparatingConjunction(workloads map[string][]Heaplet) (merged []Heaplet, collisions []string)` — CheckSeparatingConjunction checks whether P * Q is defined (consistent) under Boyland's fractional permission algebra: 1. For every discrete resource r, total permission sum(p_i) <= 1 (so 1/2 + 1/2 = 1 read-sharing is valid, whereas 1 + 1 or 1 + 1/2 > 1 is an exclusive write/alias collision -> P * Q |- false!). 2. For overlapping byte-addressed /dev/shm segments [a1, b1) cap [a2, b2) != empty, total fractional permission on the overlap must also be <= 1.
  - `func (h Heaplet) Format() string` — Format renders a Separation Logic points-to heaplet assertion.
- **`type SeparationProofReport`** — SeparationProofReport summarizes spatial conjunction consistency, Frame Rule derivations, and leak checks.
  - `func VerifyWorkloadResourceSeparation(spec WorkloadSeparationSpec) (*SeparationProofReport, error)` — VerifyWorkloadResourceSeparation executes Concurrent Separation Logic spatial conjunction (*), Boyland fractional permission accounting, and Frame Rule symbolic execution over co-located workloads.
- **`type StepDerivation`** — StepDerivation records the symbolic execution and Frame Rule check for one command step.
- **`type SymbolicHeap`** — SymbolicHeap represents (Pi | Sigma_1 * Sigma_2 * ... * Sigma_k).
  - `func (sh SymbolicHeap) Format() string` — Format renders a Symbolic Heap formula.
- **`type WorkloadSeparationSpec`** — WorkloadSeparationSpec configures a Concurrent Separation Logic heap-frame proof.

## Isolated Verification

```sh
cd primitives/seplogic && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
