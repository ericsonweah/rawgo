# `github.com/ericsonweah/rawgo/examples/standalone-showcase`

Demonstrates an ordinary Go `net/http` application consuming RawGo standalone primitives (`config`, `router`, `validation`, `security`, `store`, `cache`) directly without importing `github.com/ericsonweah/rawgo/mvc`.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
