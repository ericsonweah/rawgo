# `github.com/ericsonweah/rawgo/primitives/graphql` (`v0.1.0`)

Standalone, zero-dependency GraphQL lexer, recursive-descent AST parser, schema builder, N+1 batching `DataLoader[K, V]`, execution engine (`Query`, `Mutation`, `Subscription`), introspection (`__schema`, `__type`, `__typename`), and standard `http.Handler` for Go.

## Capabilities

- **Pure-Go GraphQL Lexer & Recursive-Descent AST Parser (`Parse`)**:
  - Supports `query`, `mutation`, `subscription`, shorthand anonymous queries, operation names, variable definitions with default values (`$limit: Int = 10`), field aliases, arguments, `@include(if: ...)` and `@skip(if: ...)` directives, inline fragments (`... on Post`), named fragment definitions (`fragment Fields on Post`), block strings (`"""..."""`), comments, and fragment cycle + query depth validation.
- **Schema Builder & Struct Reflection (`NewSchema`, `NewObject`, `StructToObjectType[T]`)**:
  - Built-in scalars (`GraphQLString`, `GraphQLInt`, `GraphQLFloat`, `GraphQLBoolean`, `GraphQLID`, `GraphQLJSON`) plus custom scalars (`NewScalar`), enums (`NewEnum`), interfaces (`NewInterface`), unions (`NewUnion`), input objects (`NewInputObject`), lists (`NewList`), and non-null types (`NewNonNull`).
  - Automatic Go struct and `map[string]any` default field resolution (honoring `json:"..."` and `db:"..."` tags while redacting `db:"hidden"` fields).
  - Built-in GraphQL Introspection (`__typename`, `__schema`, `__type(name: String!)`).
- **Generic N+1 Batching `DataLoader[K, V]` (`NewDataLoader`, `LoaderRegistry`, `WithLoaders`, `GetLoader`)**:
  - Coalesces concurrent `Load(ctx, key)` and `LoadMany(ctx, keys)` calls within a configurable batch window into a single `BatchFunc` call, with per-request promise memoization (`Prime`, `Clear`, `ClearAll`) and batch telemetry (`BatchCalls()`, `TotalKeysLoaded()`, `CacheHits()`).
- **Parallel Query, Serial Mutation & Real-Time Subscription Execution (`Execute`, `Subscribe`)**:
  - Executes `Query` fields and list elements concurrently (maximizing `DataLoader` coalescing), `Mutation` top-level fields serially in document order per the GraphQL specification, and `Subscription` event streams over Go channels (`Schema.Subscribe`).
- **Standard `http.Handler` (`NewHandler`)**:
  - Serves `POST /graphql` (`application/json` and `application/graphql`), `GET /graphql?query=...` (enforcing read-only `query` operations over `GET`), and an optional zero-dependency interactive GraphQL Playground UI.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```


## v0.2.0 Capabilities

- **Apollo Federation v2 Subgraphs & Gateway (`FederatedSubgraph`, `FederationGateway`)**: Mounts `_service { sdl }` and batched `_entities(representations: [JSON!]!)` with cross-subgraph `@key` entity joins (`62.39 µs/op`).
- **Static AST Complexity & Alias Budgeting (`EvaluateASTCost`, `ASTCostBudget`)**: Pre-execution depth, alias fan-out, and weighted field cost admission.
- **Trusted Persisted Documents (`TrustedDocumentStore`)**: SHA-256 query allowlisting rejecting unregistered ad-hoc queries when configured.
