# `rawgo.local/primitives/router`

Standalone, zero-dependency HTTP router for Go with path parameters, route groups, middleware chains, named route URL generation, HTML `_method` spoofing, and request size limits.

## Capabilities

- **Segment & Wildcard Routing**: Named parameters (`:id`) and catch-all wildcards (`*filepath`) compatible with standard `http.Handler`.
- **Groups & Middleware**: Scoped route groups with prefix and middleware inheritance.
- **Reverse URL Generation**: Named routes (`Name("incidents.show")`) resolved via `URL(name, key, val...)`.
- **HTML Form Method Spoofing**: Translates `POST` requests with `_method=PUT|PATCH|DELETE` or `X-HTTP-Method-Override` for accessible HTML forms.
- **Defensive Defaults**: Enforces `MaxBodyBytes` via `http.MaxBytesReader`, emits `Allow` headers on `405 Method Not Allowed`, and recovers from handler panics.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
