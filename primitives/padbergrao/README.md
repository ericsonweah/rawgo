# `primitives/padbergrao` (`v0.1.0`)

Package padbergrao implements Manfred W. Padberg and M. R. Rao's (1982,
Mathematics of Operations Research 7(1):67-80, "Odd Minimum Cut-Sets and b-Matchings")
minimum T-odd cutset certifier via Gusfield/Gomory-Hu cut-tree decomposition as
RawGo's 526th standalone zero-dependency primitive.

Given an undirected capacitated topology G = (V, E, w) and an even-cardinality set of
quorum/voter terminals T subseteq V (|T| >= 2 even), Padberg & Rao's Theorem 2.1 proves
that among the |V|-1 fundamental tree cuts of any Gomory-Hu cut tree of G, at least one
separates V into (A, B) with |A intersect T| odd and achieves the exact global minimum
T-odd cut capacity min_{S subset V, |S intersect T| odd} delta_G(S).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/padbergrao` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/padbergrao"
)

func main() {
	spec := padbergrao.PresetPadbergRaoSpec("", "standalone-showcase")
	report, err := padbergrao.CertifyPadbergRao(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingLinkItem`** — CrossingLinkItem describes a physical link crossing the certified minimum T-odd cut.
- **`type CutTreeEdgeAudit`** — CutTreeEdgeAudit records each of the |V|-1 edges of the Gomory-Hu cut tree and its T-parity.
- **`type LinkSpec`** — LinkSpec defines an undirected capacitated backbone link in Gbps.
- **`type PadbergRaoReport`** — PadbergRaoReport summarizes a Padberg-Rao (1982) T-odd minimum cutset proof.
  - `func CertifyPadbergRao(spec PadbergRaoSpec) (*PadbergRaoReport, error)` — CertifyPadbergRao computes the Gomory-Hu cut tree and certifies the exact minimum T-odd cutset.
- **`type PadbergRaoSpec`** — PadbergRaoSpec configures a Padberg-Rao (1982) minimum T-odd cutset certification run.
  - `func PresetPadbergRaoSpec(preset, topologyName string) PadbergRaoSpec` — PresetPadbergRaoSpec returns deterministic quorum/voter fault-domain topologies.

## Exported Functions

- `func BruteForceOddMinCut(capMat [][]int, isTerminal []bool) int` — BruteForceOddMinCut evaluates all 2^(n-1)-1 vertex partitions (for n <= 16) to cross-check Padberg-Rao.

## Isolated Verification

```sh
cd primitives/padbergrao && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
