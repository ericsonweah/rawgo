# `rawgo.local/mvc`

RawGo's opinionated, batteries-included MVC framework and CLI (`cmd/rawgo`), composed directly from the public APIs of RawGo's 21 standalone primitives.

## Integrated Standalone Primitives (`v0.1.0`)

1. `rawgo.local/primitives/dotenv`
2. `rawgo.local/primitives/config`
3. `rawgo.local/primitives/observe`
4. `rawgo.local/primitives/validation`
5. `rawgo.local/primitives/security`
6. `rawgo.local/primitives/session`
7. `rawgo.local/primitives/router`
8. `rawgo.local/primitives/store`
9. `rawgo.local/primitives/bson`
10. `rawgo.local/primitives/rawmongo`
11. `rawgo.local/primitives/cache`
12. `rawgo.local/primitives/redis`
13. `rawgo.local/primitives/view`
14. `rawgo.local/primitives/sdspa`
15. `rawgo.local/primitives/queue`
16. `rawgo.local/primitives/event`
17. `rawgo.local/primitives/realtime`
18. `rawgo.local/primitives/live`
19. `rawgo.local/primitives/mail`
20. `rawgo.local/primitives/notify`
21. `rawgo.local/primitives/storage`

## MVC-Specific Defaults

- **Session Store**: Durable `session.FileStore` under `<DATA_DIR>/sessions` (`IdleTimeout: 2h`, `AbsoluteLifetime: 24h`, `SameSiteLaxMode`, `HttpOnly: true`).
- **Database Store, MongoDB ORM & BSON Interchange**: Durable ACID WAL `store.DB` under `<DATA_DIR>/db` with streaming `App.ExportTableBSON` / `App.ImportTableBSON`, `mvc.BSONCacheCodec` (`cache.Codec` preserving `ObjectID`, `Decimal128`, `time.Time`), `mvc.BindBSON` / `mvc.NegotiateBSON` (`application/bson` & `application/vnd.mongodb.extjson+json`), and full MongoDB wire-protocol ORM composition (`App.MongoClient`, `App.MongoDB`, `App.MongoMigrator`, `mvc.MongoModel[T]`, `mvc.MongoRepository[T]`, `mvc.AutoMigrateMongo[T]`, `mvc.WithMongoTransaction`, and `mvc.WithMongoTransactionEvents`).
- **Queue Store**: Durable `queue.Queue` under `<DATA_DIR>/queue/jobs.json` (`DefaultMaxRetries: 3`).
- **Notification Channels**: Pre-wires `in_app`, `mail` (`primitives/mail`), `realtime` (`primitives/realtime` SSE), and HMAC-SHA256 signed `webhook` (`notify.WebhookChannel`) into `primitives/notify.Dispatcher`.
- **Graceful HTTP Server & CLI Tooling**: `App.ListenAndServeGraceful(ctx, addr)` configures hardened HTTP server timeouts with context-triggered graceful drain; `cmd/rawgo` provides `version`, `doctor`, `primitives`, `routes`, `verify-deps`, `audit`, `env-check`, `config-check`, `redis-ping`, `cache-bench`, `bson-inspect`, and `scaffold`.
- **Shared Business Operations**: `RegisterOperation` and `ExecuteOperation` allow identical business logic execution from HTTP controllers, CLI commands, and background queue jobs.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
