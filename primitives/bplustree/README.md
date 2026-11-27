# `primitives/bplustree` (`v0.1.0`)

Package bplustree implements a Bayer-McCreight / Comer balanced B+ Tree
with internal routing separators and forward-linked leaf buckets for O(log_B N + K)
ordered time-window range queries using 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bplustree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bplustree"
)

func main() {
	spec := bplustree.PresetBPlusSpec("", "standalone-showcase")
	report, err := bplustree.ScanBPlusTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BPlusEvent`** — BPlusEvent represents one timestamp-indexed telemetry record stored in a B+ leaf.
- **`type BPlusQueryStat`** — BPlusQueryStat summarizes one linked-leaf range scan [LoKey, HiKey].
- **`type BPlusReport`** — BPlusReport certifies uniform leaf depth, occupancy invariants, and linked-leaf range exactness.
  - `func ScanBPlusTree(spec BPlusSpec) (*BPlusReport, error)` — ScanBPlusTree builds the B+ Tree, verifies structural invariants, and executes linked-leaf range scans.
- **`type BPlusSpec`** — BPlusSpec configures an Order-M linked-leaf B+ Tree range-index scan.
  - `func PresetBPlusSpec(preset, indexName string) BPlusSpec` — PresetBPlusSpec returns deterministic linked-leaf B+ Tree telemetry range scenarios.
- **`type BPlusWindowQuery`** — BPlusWindowQuery defines a closed [LoKey, HiKey] range scan across linked leaves.
- **`type Tree`** — Tree implements an Order-M linked-leaf B+ tree.
  - `func NewTree(maxKeys int) *Tree` — NewTree constructs an empty B+ Tree with maximum keys per node maxKeys >= 3.
  - `func (t *Tree) Insert(ev BPlusEvent)`
  - `func (t *Tree) RangeScan(lo, hi int64) (out []BPlusEvent, leavesVisited int)` — RangeScan descends O(log_B N) to lo and walks linked leaves horizontally through hi.

## Isolated Verification

```sh
cd primitives/bplustree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
