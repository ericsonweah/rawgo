# RawMongo Standalone Showcase (`examples/rawmongo-showcase`)

This example demonstrates consuming `github.com/ericsonweah/rawgo/primitives/rawmongo` directly in a standard Go `net/http` application **without** importing `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive.

## Capabilities Demonstrated

- `rawmongo.AutoMigrate[T]` automatic collection creation, `$jsonSchema` validator installation, and index reconciliation.
- Declarative struct tags (`mongo:"primary"`, `mongo:"required,unique,trim,lowercase"`, `mongo:"default=...,in=..."`).
- Multi-document ACID transactions via `client.UseSession` and `Session.WithTransaction`.
- `HasMany` relationship eager loading via `rawmongo.Model[Organization](db).With("Projects")`.
- Exact decimal currency persistence via `rawmongo.Decimal128`.

## Verification

```bash
cd examples/rawmongo-showcase
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go run .
```
