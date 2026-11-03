# `rawgo.local/mvc`

RawGo's opinionated, batteries-included MVC framework and CLI (`cmd/rawgo`), composed directly from the public APIs of RawGo's 17 standalone primitives.

## Integrated Standalone Primitives (`v0.1.0`)

1. `rawgo.local/primitives/config`
2. `rawgo.local/primitives/observe`
3. `rawgo.local/primitives/validation`
4. `rawgo.local/primitives/security`
5. `rawgo.local/primitives/session`
6. `rawgo.local/primitives/router`
7. `rawgo.local/primitives/store`
8. `rawgo.local/primitives/cache`
9. `rawgo.local/primitives/view`
10. `rawgo.local/primitives/sdspa`
11. `rawgo.local/primitives/queue`
12. `rawgo.local/primitives/event`
13. `rawgo.local/primitives/realtime`
14. `rawgo.local/primitives/live`
15. `rawgo.local/primitives/mail`
16. `rawgo.local/primitives/notify`
17. `rawgo.local/primitives/storage`

## MVC-Specific Defaults

- **Session Store**: Durable `session.FileStore` under `<DATA_DIR>/sessions` (`IdleTimeout: 2h`, `AbsoluteLifetime: 24h`, `SameSiteLaxMode`, `HttpOnly: true`).
- **Database Store**: Durable ACID WAL `store.DB` under `<DATA_DIR>/db`.
- **Queue Store**: Durable `queue.Queue` under `<DATA_DIR>/queue/jobs.json` (`DefaultMaxRetries: 3`).
- **Notification Channels**: Pre-wires `in_app`, `mail` (`primitives/mail`), `realtime` (`primitives/realtime` SSE), and HMAC-SHA256 signed `webhook` (`notify.WebhookChannel`) into `primitives/notify.Dispatcher`.
- **Graceful HTTP Server & CLI Tooling**: `App.ListenAndServeGraceful(ctx, addr)` configures hardened HTTP server timeouts with context-triggered graceful drain; `cmd/rawgo` provides `version`, `doctor`, `primitives`, `routes`, `verify-deps`, `audit`, and `scaffold`.
- **Shared Business Operations**: `RegisterOperation` and `ExecuteOperation` allow identical business logic execution from HTTP controllers, CLI commands, and background queue jobs.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
