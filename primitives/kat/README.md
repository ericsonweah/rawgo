# `primitives/kat` (`v0.1.0`)

Package kat implements Kleene Algebra with Tests (KAT) and NetKAT packet-history
symbolic automata, coalgebraic bisimulation equivalence proofs, and multi-hop loop detection.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kat` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kat"
)

func main() {
	report, err := kat.VerifyPacketPipelineNetKAT(kat.NetKATPipelineSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AlgebraicLawCheck`** — AlgebraicLawCheck documents a verified KAT/NetKAT equational axiom checked during proof construction.
- **`type AtomMatrix`** — AtomMatrix represents a Boolean relation R subseteq At x At for dup-free NetKAT policies.
  - `func EvalDupFree(p *Policy) (AtomMatrix, error)` — EvalDupFree computes the exact input-output packet atom relation for a dup-free policy.
- **`type DecodedPacket`** — DecodedPacket represents a human-readable header valuation corresponding to a PacketAtom.
  - `func DecodeAtom(atom int) DecodedPacket` — DecodeAtom unpacks an atom index in [0..NumPacketAtoms) into header fields.
- **`type HeaderField`** — HeaderField enumerates modeled NetKAT packet header fields.
- **`type MultiHopPipeline`** — NetKATAutomaton models a coalgebraic multi-hop NetKAT guarded-string automaton: Each hop applies SwitchPolicy (AtomMatrix S), records `dup`, and traverses Topology (AtomMatrix T), up to bounded Kleene closure or exact subset-automaton state space, terminating at EgressPolicy (AtomMatrix E).
- **`type NetKATPipelineSpec`** — NetKATPipelineSpec configures a Kleene Algebra with Tests packet equivalence & loop proof.
- **`type NetKATVerificationReport`** — NetKATVerificationReport summarizes coalgebraic bisimulation equivalence, loop-freedom, and waypointing.
  - `func VerifyPacketPipelineNetKAT(spec NetKATPipelineSpec) (*NetKATVerificationReport, error)` — VerifyPacketPipelineNetKAT proves packet-history equivalence, loop freedom, and WAF waypointing across multi-hop ingress/egress network policies using Kleene Algebra with Tests.
- **`type PacketTraceHop`** — PacketTraceHop records one packet valuation in a multi-hop guarded string history.
- **`type Policy`** — Policy represents a NetKAT algebraic packet forwarding and filtering program.
  - `func Drop() *Policy`
  - `func Dup() *Policy`
  - `func Mod(f HeaderField, v int) *Policy`
  - `func Not(b *Policy) *Policy`
  - `func Pass() *Policy`
  - `func Seq(items ...*Policy) *Policy`
  - `func Star(a *Policy) *Policy`
  - `func Test(f HeaderField, v int) *Policy`
  - `func Union(a, b *Policy) *Policy`
  - `func (p *Policy) String() string` — String formats a NetKAT policy expression in algebraic syntax.
- **`type PolicyKind`** — PolicyKind enumerates NetKAT policy AST constructors.

## Exported Functions

- `func EncodeAtom(p DecodedPacket) int` — EncodeAtom maps (port, vlan, proto, wafTag) into [0..NumPacketAtoms).
- `func EvaluateMultiHopHistories(mp MultiHopPipeline, maxHops int) (histories map[string]bool, loopTrace []PacketTraceHop, waypointViolation []PacketTraceHop)` — EvaluateBoundedHistories enumerates canonical multi-hop packet histories (guarded strings) up to maxHops, detecting forwarding loops (revisiting an identical atom along an active cycle) and collecting exact input->history sets for coalgebraic equivalence checking.
- `func FormatAtom(atom int) string` — FormatAtom renders a compact canonical packet valuation string.

## Isolated Verification

```sh
cd primitives/kat && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
