# `primitives/cic` (`v0.1.0`)

Package cic implements a Coq/Lean-style Calculus of Inductive Constructions (CIC)
bidirectional dependent type-checker with predicative universes (Prop, Type_i),
strict positivity verification, and beta-delta-iota-zeta normalization.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cic` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cic"
)

func main() {
	report, err := cic.VerifyDependentGovernanceProof(cic.DependentGovernanceSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConstDecl`** — ConstDecl declares a global axiom (Body == nil) or transparent definition (Body != nil).
- **`type CtorDecl`** — CtorDecl declares one constructor of an inductive family.
- **`type DependentGovernanceSpec`** — DependentGovernanceSpec configures a Calculus of Inductive Constructions proof check.
- **`type DependentProofReport`** — DependentProofReport summarizes CIC kernel type-checking, iota-reduction, and positivity verification.
  - `func VerifyDependentGovernanceProof(spec DependentGovernanceSpec) (*DependentProofReport, error)` — VerifyDependentGovernanceProof executes the trusted CIC kernel over a proof-carrying governance certificate.
- **`type InductiveDecl`** — InductiveDecl declares an inductive type and its constructors.
- **`type KernelEnv`** — KernelEnv holds verified global declarations and reduction counters.
  - `func NewKernelEnv() *KernelEnv` — NewKernelEnv creates an empty Calculus of Inductive Constructions kernel environment.
  - `func (env *KernelEnv) AddConstant(decl ConstDecl) error` — AddConstant type-checks a global axiom or transparent definition and registers it.
  - `func (env *KernelEnv) AddInductive(decl InductiveDecl) error` — AddInductive checks arity sort, strict positivity of all constructors, and registers decl.
  - `func (env *KernelEnv) InferType(ctx []localBinding, t *Term) (*Term, error)` — InferType synthesizes the unique principal type of t in local context ctx.
  - `func (env *KernelEnv) IsConvertible(a, b *Term) bool` — IsConvertible decides definitional alpha-beta-delta-iota-zeta equality.
  - `func (env *KernelEnv) IsSubtype(sub, sup *Term) bool` — IsSubtype checks CIC universe cumulativity (Prop <= Type_0 <= Type_1 ..., covariant codomains).
  - `func (env *KernelEnv) NormalizeFull(t *Term) *Term` — NormalizeFull reduces all subterms of t to full beta-delta-iota-zeta normal form.
  - `func (env *KernelEnv) NormalizeWHNF(t *Term) *Term` — NormalizeWHNF reduces t to Weak Head Normal Form under beta, delta, iota, and zeta rules.
- **`type KernelJudgmentItem`** — KernelJudgmentItem documents one verified typing judgment in a CIC proof certificate.
- **`type Term`** — Term is an immutable core CIC expression checked by the trusted proof kernel.
  - `func App(fn *Term, args ...*Term) *Term` — App applies fn to one or more left-associative arguments.
  - `func Arrow(dom, cod *Term) *Term`
  - `func Const(name string) *Term`
  - `func Ctor(indName, ctorName string) *Term`
  - `func Ind(name string) *Term`
  - `func Lam(x string, dom, body *Term) *Term`
  - `func LetIn(x string, ty, val, body *Term) *Term`
  - `func NatRec(motive, base, step, target *Term) *Term`
  - `func Pi(x string, dom, cod *Term) *Term`
  - `func Prop() *Term` — Prop returns the impredicative sort of propositions (Sort 0).
  - `func Subst(t *Term, x string, repl *Term) *Term` — Subst performs capture-avoiding substitution t[x := repl].
  - `func TypeU(u int) *Term` — TypeU returns predicative universe Type_u (Sort(u+1)).
  - `func Var(name string) *Term`
  - `func (t *Term) Format() string` — Format renders a CIC term in readable dependent type notation.
- **`type TermKind`** — TermKind enumerates core Calculus of Inductive Constructions AST forms.

## Exported Functions

- `func CheckStrictPositivity(indName string, ctorType *Term) error` — CheckStrictPositivity verifies that indName never appears in a negative position (to the left of an arrow inside any constructor parameter domain), preventing Girard/Russell paradoxes.

## Isolated Verification

```sh
cd primitives/cic && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
