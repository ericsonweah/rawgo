# Evidence package

Start with [the audit ledger](../AUDIT.md) and [verification commands](../VERIFICATION.md).

- `declared-versions.json`: versions reported by root MVC and core public catalogs;
  publication and local source/version equivalence remain separate checks.
- `inventory.json`: module, Go directive, public declaration, import, document,
  executable and build-constraint index.
- `PRIMITIVES.md`: all 301 primitives, latest isolated command result and consumer
  mapping. A passing command is not a blanket independence or readiness claim.
- `runs/index.json`: every retained module sweep and follow-up; each named JSON
  contains revision, dirty paths, toolchain, commands, durations and terminal Go
  test events. `latest-module-results.json` selects the latest attempt per module.
- `runs/root-mvc-full.json` and `root-mvc-followup.json`: terminal root-package
  test events. These are not whole-module completion evidence.
- `logs/`: compact reproduced failures, final check results and unresolved
  diagnostics. Raw huge compiler/browser output stays in the original local
  `/tmp/rawgo-audit-*` directories; it is not required to understand these results.
- `source-checksums.json`: checkpoint source identity, not a retroactive claim
  that every earlier run used those exact bytes. Earlier reports record the base
  revision and dirty paths; source edits overlapped some initial sweeps. Impacted
  checks were followed up and failures were retained.

All final checks use `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`.
Go command caches were at `/tmp/rawgo-audit-baseline/gocache` and `gomodcache`;
isolation instead creates a fresh module cache for each copied primitive. Active
module concurrency was bounded with `-workers` and `GOMAXPROCS=2`; build/test
package parallelism was 2 in the audit runner. Race runs use `CGO_ENABLED=1` and
the host C toolchain; other Go checks use `CGO_ENABLED=0`.

Refresh declared catalog versions from the public APIs (run in `mvc`):

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ../docs/audit/repro/catalog/main.go
```

Reproduce current Inspector HTTP exposure (disposable in-process app, no real data):

```sh
cd mvc
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run ../docs/audit/repro/inspector_http/main.go
```

The output currently reports anonymous 200 responses; this is a release blocker,
not a passing security test. The repaired private-broadcast regression is
`TestAuditMVCTenantAndCSRFTrustBoundaries/inspector-broadcast-is-private`.

Selected actual verification invocations (run in `mvc`):

```sh
go test -p=2 -race -count=1 -timeout=4m ./core
go test -p=2 -count=1 -run '^TestAuditMVCCatalogMatchesModuleRequirements$' .
go test -p=2 -race -count=1 -timeout=5m ./core ./cmd/rawgo -run 'TestAudit|TestCore'
go test -p=2 -race -count=1 -timeout=6m -run 'TestAuditMVCTenantAndCSRFTrustBoundaries|TestMVCLiveSkylineV3|TestIncrement7WorkflowB|TestMVCReconcileIntegration|TestMVCLiveHotReloadDevOverlay' .
go run ./cmd/rawgo verify-deps --root .. --workers 2
```

`logs/core-packs-race.log` contains an earlier failed ops run; the successful
`ops-race-followup.log` is separate. `logs/baseline-verifier-and-release.log` is the
initial baseline, not the repaired strict verifier. The final strict scan predates
browser fixture argument/assertion changes and root/core version-catalog consistency
regressions and metadata corrections (standard os/strings imports only); these add
no dependencies.
The temporary-build-output runner defect is preserved in `isolation-followup.json`;
it is a harness failure, resolved in later runs, not an editor/SQLite product defect.

The source scanner checks module Go sources across tags and a limited static JS
import set. It does not certify provenance, active foreign-platform dependency
resolution or the filesystem references responsible for the nine sibling skips.
External runtime/example boundary review is still required.
