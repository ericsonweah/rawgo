# `github.com/ericsonweah/rawgo/primitives/graphql` (`v0.3.0`)

Standalone, zero-dependency GraphQL lexer, recursive-descent AST parser, schema builder, static query security/complexity analyzer, Automatic Persisted Queries (`APQ` v1), `@defer` incremental stream executor, N+1 batching `DataLoader[K, V]`, execution engine (`Query`, `Mutation`, `Subscription`), introspection (`__schema`, `__type`, `__typename`), and standard `http.Handler` for Go.

## Capabilities

- **Static Query Cost, Depth, & Alias-Amplification Analyzer (`AnalyzeQuerySecurity`, `AnalyzeDocumentSecurity`, `QuerySecurityPolicy`, `ExecuteWithSecurity`)** (`v0.2.0`):
  - Enforces `MaxDepth`, `MaxAliases`, `MaxDirectives`, `MaxRootFields`, and weighted `MaxComplexity` with per-field base weights (`FieldWeights`) and pagination list multipliers (`first`, `last`, `limit`, `pageSize`, `take`), recursively expanding inline and named fragments while detecting fragment cycles.
- **Automatic Persisted Queries (`APQStore`, `ExecuteWithAPQ`, `ComputeQuerySHA256`, `WithAPQExtension`)** (`v0.2.0`):
  - Implements the SHA-256 `persistedQuery` v1 protocol: `PersistedQueryNotFound` on hash-only cache miss, constant-time `PersistedQueryHashMismatch` rejection if `sha256(query) != sha256Hash`, and bounded-LRU parsed `*Document` AST caching so hash-only hits execute with zero re-lexing or re-parsing.
- **Incremental Delivery `@defer` Stream Execution (`ExecuteIncrementalDefer`, `IncrementalInitialResponse`, `IncrementalPatch`)** (`v0.2.0`):
  - Returns the initial non-deferred response payload immediately (`hasNext: true`) and streams subsequent `IncrementalPatch` (`path`, `label`, `data`, `errors`, `hasNext`) chunks as `@defer`-annotated inline and named fragments complete.
- **Pure-Go GraphQL Lexer & Recursive-Descent AST Parser (`Parse`)**:
  - Supports `query`, `mutation`, `subscription`, shorthand anonymous queries, operation names, variable definitions with default values (`$limit: Int = 10`), field aliases, arguments, `@include(if: ...)` and `@skip(if: ...)`, inline & named fragments, block strings (`"""..."""`), comments, and fragment cycle validation.
- **Schema Builder, Reflection & Generic N+1 Batching `DataLoader[K, V]`**:
  - Built-in scalars (`GraphQLString`, `GraphQLInt`, `GraphQLFloat`, `GraphQLBoolean`, `GraphQLID`, `GraphQLJSON`), custom scalars, enums, interfaces, unions, input objects, `StructToObjectType[T]` (redacting `db:"hidden"` fields), built-in Introspection, and generic `DataLoader[K, V]` coalescing.
- **Standard `http.Handler` (`NewHandler`)**:
  - Serves `POST /graphql`, read-only `GET /graphql?query=...`, and an optional zero-dependency interactive GraphQL Playground UI.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=1 go test -race -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=50ms -count=3 ./...
```


## v0.2.0 Capabilities

- **Apollo Federation v2 Subgraphs & Gateway (`FederatedSubgraph`, `FederationGateway`)**: Mounts `_service { sdl }` and batched `_entities(representations: [JSON!]!)` with cross-subgraph `@key` entity joins (`62.39 µs/op`).
- **Static AST Complexity & Alias Budgeting (`EvaluateASTCost`, `ASTCostBudget`)**: Pre-execution depth, alias fan-out, and weighted field cost admission.
- **Trusted Persisted Documents (`TrustedDocumentStore`)**: SHA-256 query allowlisting rejecting unregistered ad-hoc queries when configured.
