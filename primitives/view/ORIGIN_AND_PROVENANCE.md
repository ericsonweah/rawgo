# Origin and Provenance Record — `github.com/ericsonweah/rawgo/primitives/view`

## Standalone Module Independence

`github.com/ericsonweah/rawgo/primitives/view` is a 100% zero-third-party-dependency standalone Go module. It imports only the Go standard library and builds and tests in complete isolation (`GOWORK=off go test ./...`) without sibling checkouts or MVC runtime dependencies.

## Shared Isomorphic View Contract & Conformance Corpus (`v1.0.0`)

To guarantee that both `github.com/ericsonweah/rawgo/primitives/view` (Go SSR) and `@rawgo/reactive` / `@rawgo/frontend/view/universal` (Browser rendering & hydration) pass the exact same versioned conformance corpus while remaining independently testable in isolation without cross-directory dependencies, an identical copy of the RawGo-owned conformance fixture is maintained in each module:

| Artifact | Canonical Origin | Independently Maintained Copy | Contract Version |
| :--- | :--- | :--- | :--- |
| Isomorphic View Conformance Corpus | `primitives/view/testdata/view_conformance_v1.json` | `frontend/reactive/tests/contract/fixtures/view_conformance_v1.json` | `1.0.0` (`RAWGO_VIEW_CONTRACT_VERSION`) |
| Isomorphic Blade AST/Evaluation Specification | `primitives/view/isomorphic_contract.go`, `primitives/view/blade.go`, `primitives/view/blade_eval.go` | `frontend/reactive/isomorphic/IsomorphicBladeEngine.js` | `1.0.0` (`RAWGO_VIEW_CONTRACT_VERSION`) |

Cross-module byte-for-byte SHA-256 identity of the two conformance corpus files is verified in `mvc/isomorphic_mvc_test.go`.
