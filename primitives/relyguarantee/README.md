# `primitives/relyguarantee` (`v0.1.0`)

Package relyguarantee implements Cliff Jones's Compositional Rely-Guarantee
quintuple verification ({Pre, Rely} C {Guar, Post}) and Hoare-Möller-Struth
Concurrent Kleene Algebra (CKA) exchange-law checks over shared-state workers.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/relyguarantee` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
)

func main() {
	report, err := relyguarantee.VerifyConcurrentMigrationInterference(relyguarantee.RelyGuaranteeSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AtomicTransition`** — AtomicTransition represents one concrete transition step of a concurrent worker.
- **`type DecodedState`** — DecodedState unpacks an integer state ID in [0..27).
  - `func DecodeState(id int) DecodedState`
- **`type InterferencePairCheck`** — InterferencePairCheck documents one ordered pair G_i subseteq R_j check across concurrent workers.
- **`type RelyGuaranteeReport`** — RelyGuaranteeReport summarizes Jones Rely-Guarantee stability, G_i subseteq R_j non-interference, and CKA exchange.
  - `func VerifyConcurrentMigrationInterference(spec RelyGuaranteeSpec) (*RelyGuaranteeReport, error)` — VerifyConcurrentMigrationInterference checks Jones compositional Rely-Guarantee obligations across 3 concurrent deployment workers: schema-migrator, canary-cutover, and replica-autoscaler.
- **`type RelyGuaranteeSpec`** — RelyGuaranteeSpec configures a multi-worker concurrent interference proof.
- **`type StatePred`** — StatePred is a subset P subseteq S.
- **`type StateRel`** — StateRel is a binary transition relation R subseteq S x S.
- **`type WorkerProofSummary`** — WorkerProofSummary summarizes per-worker stability and guarantee obligations.
- **`type WorkerQuintuple`** — WorkerQuintuple specifies {Pre, Rely} Worker {Guar, PostInv} in Jones Rely-Guarantee logic.

## Exported Functions

- `func EncodeState(s DecodedState) int`
- `func FormatState(id int) string` — FormatState renders a human-readable shared state valuation.

## Isolated Verification

```sh
cd primitives/relyguarantee && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
