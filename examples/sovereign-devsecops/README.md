# RawGo Sovereign DevSecOps, Formal Verification & WASI Sandbox Forge (`examples/sovereign-devsecops`)

A flagship zero-trust DevSecOps, formal verification, and WASI sandbox forge reference application built on **RawGo** with **100% zero third-party dependencies**.

## Integrated Primitives & Architecture

1. **Git-Style Content-Addressable VCS Object Store & Three-Way Branch Merge (`github.com/ericsonweah/rawgo/primitives/vcs`)**:
   - Commits source trees into a content-addressable DAG (`CommitFiles`), creates feature branches (`CreateBranch`), and executes conflict-free three-way merges (`MergeBranches`, `Checkout`).
2. **Static AST Security Taint Scanner & Automated Refactoring Engine (`github.com/ericsonweah/rawgo/primitives/analyzer`)**:
   - Scans untrusted Go source via `go/ast` for command-injection taint (`AnalyzeGoSource`) and automatically rewrites unsafe `exec.Command` calls to `safeexec.RunSafe` (`RefactorGoSource`).
3. **Reduced Ordered Binary Decision Diagrams (`ROBDD`) Equivalence Prover & Exact `#SAT` Model Counter (`github.com/ericsonweah/rawgo/primitives/bdd`)**:
   - Compiles Boolean security policies into canonical hash-consed ROBDDs (`CompileFormula`), proves $O(1)$ equivalence (`AreEquivalent`), and counts exact satisfying assignments (`SatCount`).
4. **WASI Preview1 Capability-Attenuated Sandbox, FastCDC Rolling-Hash Dedup & SPDX/CycloneDX SBOM (`github.com/ericsonweah/rawgo/primitives/wasi`, `github.com/ericsonweah/rawgo/primitives/cdc`, `github.com/ericsonweah/rawgo/primitives/sbom`)**:
   - Blocks `../` path traversal escapes with `ErrnoNotcapable (76)` inside `wasi.Sandbox`, computes boundary-shift-resistant Gear rolling-hash delta patches (`BuildDeltaPatch`, `ApplyDeltaPatch`), and generates SPDX 2.3 + CycloneDX 1.5 SBOMs.
5. **NexosJS v0.2.0 DevSecOps Forge Console (`github.com/ericsonweah/rawgo/primitives/nexosjs`)**:
   - Serves `/repos/:repoId/{commits,formal-verification,supply-chain}` with Nested Layouts (`root` -> `repo-shell`), Parallel Slots (`@sidebar`, `@security-inspector`), Out-of-Order Streaming Suspense (`B2-robdd-ast-taint` flushing ahead of `B1-fastcdc-wasi-sbom`), RSC Flight Wire Protocol, and R1.49 Quarantine Epoch Recovery (`409 Conflict`).

## Verification

```bash
cd examples/sovereign-devsecops
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
