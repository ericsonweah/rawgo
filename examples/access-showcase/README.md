# `examples/access-showcase` — Standalone `rawgo-access` Application

This standalone Go application demonstrates using [`github.com/ericsonweah/rawgo/primitives/access`](../../primitives/access) directly with the Go standard library (`net/http`, `encoding/json`, `context`) **without** importing `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive.

## Capabilities Demonstrated

1. **Scoped RBAC with Bounded Role Inheritance (`viewer` <- `editor` <- `security-admin`)**
2. **Resource Ownership (`AllowOwnerActions`)**
3. **Relationship-Based Access Control (ReBAC) (`folder_architecture` -> `doc_shared`)**
4. **Collection Filtering (`access.FilterAuthorized`)** on `GET /api/documents`
5. **Native `net/http` Middleware (`SubjectMiddleware`, `RequireActionMiddleware`, `RequireAdminMiddleware`)**
6. **Shared `OperationGuard` and Background Worker Revalidation (`AuthorizeEnqueue` + `AuthorizeAndRunWorker`)**

## Verification

```bash
cd examples/access-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
```
