# `examples/admin-showcase`

Standalone ordinary-Go reference application demonstrating `github.com/ericsonweah/rawgo/primitives/admin` (`v0.2.1`) mounted directly on standard library `net/http.ServeMux` with **zero MVC imports** and **zero third-party dependencies** — featuring Saved Views, Resource State-Machine Workflows (`deployments`), Rich Multi-Attribute Visual Block Studio, Visual Navigation Menu Builder, Custom Sanitized Blocks (`pricing_card`), Workspace & Public Storefront Theme Switcher, Signed Draft/Theme Previews, Revision Diff Inspector, and Collaborative Block Studio.

## Run Tests

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
