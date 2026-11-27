# `primitives/relalg` (`v0.1.0`)

Package relalg implements a zero-dependency Relational Algebra Chase &
Chandra-Merlin Conjunctive-Query Containment and Equivalence Certifier.

Given two conjunctive queries Q1 and Q2 over a relational schema constrained
by Tuple-Generating Dependencies (TGDs, e.g., foreign keys / materialized
view definitions) and Equality-Generating Dependencies (EGDs, e.g., primary
keys / functional dependencies), VerifyConjunctiveEquivalence freezes each
query into its canonical database, runs the bounded Chase to fixed-point,
and decides bidirectional query containment (Q1 <= Q2 and Q2 <= Q1) via
exact backtracking homomorphism search.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/relalg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/relalg"
)

func main() {
	spec := relalg.PresetRewriteSpec("", "standalone-showcase")
	report, err := relalg.VerifyConjunctiveEquivalence(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Atom`** — Atom represents a relational predicate R(t1, ..., tk) where each term is either a variable (lowercase identifier) or a string constant prefixed with "'".
- **`type ConjunctiveQuery`** — ConjunctiveQuery represents Head(x1,...,xn) :- Body_1 ∧ ... ∧ Body_m.
- **`type EGD`** — EGD represents an Equality-Generating Dependency: Premise -> LeftVar = RightVar.
- **`type HomomorphismMapping`** — HomomorphismMapping records one variable-to-term binding in a Chandra-Merlin witness.
- **`type RewriteReport`** — RewriteReport is the certified output of Chase + Chandra-Merlin equivalence analysis.
  - `func VerifyConjunctiveEquivalence(spec RewriteSpec) (*RewriteReport, error)` — VerifyConjunctiveEquivalence executes the Chase & Chandra-Merlin equivalence check.
- **`type RewriteSpec`** — RewriteSpec configures a relational algebra conjunctive equivalence verification.
  - `func PresetRewriteSpec(preset, policyName string) RewriteSpec` — PresetRewriteSpec returns one of three production migration verification scenarios.
- **`type TGD`** — TGD represents a Tuple-Generating Dependency: Premise -> Exists fresh, Conclusion.

## Isolated Verification

```sh
cd primitives/relalg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
