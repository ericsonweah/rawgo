# `primitives/choreography` (`v0.1.0`)

Package choreography implements a Honda-Yoshida-Carbone Multiparty Asynchronous
Choreographic Projection Compiler with Full-Merge Knowledge-of-Choice verification
and bounded-FIFO Communicating Finite-State Machine (CFSM) deadlock & orphan-message
freedom model checking.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/choreography` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/choreography"
)

func main() {
	report, err := choreography.CompileAndVerifyChoreography(choreography.ChoreographySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChoreographyReport`** — ChoreographyReport contains projected endpoint types and asynchronous FIFO model-checking proofs.
  - `func CompileAndVerifyChoreography(spec ChoreographySpec) (*ChoreographyReport, error)` — CompileAndVerifyChoreography projects a global multiparty cutover choreography onto local CFSMs and model-checks asynchronous FIFO deadlock & orphan-message freedom.
- **`type ChoreographySpec`** — ChoreographySpec configures multiparty choreographic projection & asynchronous FIFO verification.
- **`type EndpointProjectionItem`** — EndpointProjectionItem summarizes one projected local CFSM endpoint.
- **`type GlobalBranch`** — GlobalBranch is one labeled message branch p -> q : Label(Payload) . Cont.
- **`type GlobalKind`** — GlobalKind enumerates Multiparty Global Choreography AST constructors.
- **`type GlobalType`** — GlobalType represents a global multiparty choreography G.
  - `func EndG() *GlobalType`
  - `func InteractG(sender, receiver string, branches ...GlobalBranch) *GlobalType`
- **`type LocalBranch`**
- **`type LocalKind`** — LocalKind enumerates Local Endpoint Session Type / CFSM constructors.
- **`type LocalType`**
  - `func ProjectEndpoint(g *GlobalType, role string) (*LocalType, error)` — ProjectEndpoint projects a GlobalType G onto participant role r (G | r).
  - `func (lt *LocalType) Format() string`

## Isolated Verification

```sh
cd primitives/choreography && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
