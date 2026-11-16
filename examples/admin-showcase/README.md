# `examples/admin-showcase`

Standalone ordinary-Go reference application demonstrating `github.com/ericsonweah/rawgo/primitives/admin` (`v0.1.0`) mounted directly on standard library `net/http.ServeMux` with **zero MVC imports** and **zero third-party dependencies**.

## Run Tests

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
