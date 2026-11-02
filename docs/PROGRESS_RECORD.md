# RawGo — Durable Engineering Progress Record & Capability Ledger

## 1. Environment & Source Identity

- **Workspace**: `/Users/ericsonweah/Sites/projects/GoLang/RawGo`
- **Operating System / Hardware**: macOS `15.8.1` (`BuildVersion 24H32`), `Darwin 24.6.0 x86_64` (`darwin/amd64`), `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- **Go Toolchain**: `go version go1.27.3 darwin/amd64` (`GOROOT=/usr/local/Cellar/go/1.27.3/libexec`)
- **Browser Verified**: `Google Chrome 156.0.8078.74` (`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`)
- **Source Commit Identity**: `master` branch (initial implementation commit `91d76f1` + progress record update)
- **Handoff Preservation**: All 6 original handoff files (`AGENTS.md`, `RAWGO_ANTIGRAVITY_ASSIGNMENT.md`, `RAWGO_ACCEPTANCE_CRITERIA.md`, `START_HERE.md`, `START_PROMPT.txt`, `CONTINUE_PROMPT.txt`, `HANDOFF_MANIFEST.json`) are preserved unmodified in the workspace root (verified by SHA-256 against `HANDOFF_MANIFEST.json`).

---

## 2. Architecture Acceptance Gates (Section 1 of `RAWGO_ACCEPTANCE_CRITERIA.md`)

| Gate | Status | Concrete Evidence |
| :--- | :--- | :--- |
| **Independent products** | **Verified** | 15 standalone Go modules under `primitives/<name>`, each with its own `go.mod`, public API, `README.md`, and `*_test.go` suite. |
| **Self-contained implementation** | **Verified** | Every primitive `go.mod` has zero `require` and zero `replace` directives. Verified outside the workspace via [verify_isolation.sh](../scripts/verify_isolation.sh) (`GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` with a fresh empty `GOMODCACHE` and no sibling directories). |
| **First-party incorporation** | **Verified** | Zero inter-primitive imports exist. Primitives communicate at integration boundaries using Go standard library contracts (`http.Handler`, `context.Context`, `io.Reader`, `io.Writer`, `log/slog`). |
| **Native contracts** | **Verified** | Demonstrated in [examples/standalone-showcase/main.go](../examples/standalone-showcase/main.go) and [examples/standalone-showcase/main_test.go](../examples/standalone-showcase/main_test.go) using standard `net/http` without `mvc`. |
| **MVC composition** | **Verified** | [mvc/mvc.go](../mvc/mvc.go) composes all 15 standalone primitives through their public APIs (`mvc.IntegratedPrimitives()`). No MVC-specific fork of any primitive exists. |
| **Transferable knowledge** | **Verified** | Matched standalone ([examples/standalone-showcase/main.go](../examples/standalone-showcase/main.go)) and MVC ([examples/opsboard/opsboard.go](../examples/opsboard/opsboard.go)) usage of `config`, `router`, `validation`, `security`, `store`, and `cache`. |
| **Modular application** | **Verified** | `mvc.App` starts in-process with explicit `app.Start(ctx)` and `app.Shutdown(ctx)`. Importing any primitive or `mvc` never starts background workers or opens sockets. |
| **Reusable operations** | **Verified** | `app.RegisterOperation` / `app.ExecuteOperation` verified in [mvc/mvc_test.go](../mvc/mvc_test.go) (`item.create`) and [examples/opsboard/opsboard.go](../examples/opsboard/opsboard.go) (`incident.create`, `incident.generate_export`) across HTTP controllers, CLI (`cmd/opsboard create-incident`), and background queue workers (`incident.export_digest`). |

---

## 3. Zero-Dependency Acceptance Evidence (Section 2 of `RAWGO_ACCEPTANCE_CRITERIA.md`)

1. **Module Manifest Inventory**:
   - **Standalone Primitives (15 modules)**: `primitives/{config,observe,validation,security,session,router,store,cache,view,queue,event,realtime,mail,notify,storage}/go.mod` — each contains only `module rawgo.local/primitives/<name>` and `go 1.27`.
   - **MVC & Tooling (1 module)**: [mvc/go.mod](../mvc/go.mod) — requires only the 15 `rawgo.local/primitives/* v0.1.0` modules resolved via local relative `replace` directives (`../primitives/<name>`).
   - **Reference Applications (2 modules)**: [examples/standalone-showcase/go.mod](../examples/standalone-showcase/go.mod) and [examples/opsboard/go.mod](../examples/opsboard/go.mod) — require only `rawgo.local/*` modules via local relative `replace` directives.
   - **No `go.work` workspace file exists**, ensuring `GOWORK=off` is the default state and never masks missing module boundaries.
2. **Dependency Graph & Static Audit**:
   - Command: `cd mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/rawgo verify-deps --root ..`
   - Result: `verify-deps PASSED: 15 standalone primitives verified with 0 external/sibling dependencies; MVC and examples verified with 0 third-party dependencies.`
   - Zero `golang.org/x/...` packages, zero third-party Go modules, zero CGo libraries, and zero npm/CDN frontend dependencies exist anywhere in the codebase.
3. **Isolated Copy Verification**:
   - Command: `sh scripts/verify_isolation.sh`
   - Result: All 15 primitives copied individually to `/tmp/rawgo-isolation-proof.*/isolated-<name>/<name>` with an empty `GOMODCACHE`, `GOWORK=off`, `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and `CGO_ENABLED=0`; all 15 passed `go list -deps -test -json ./...`, `go vet ./...`, `go build ./...`, and `go test ./...`.

---

## 4. Complete 25-Capability Scope Ledger (Section 3 of `RAWGO_ACCEPTANCE_CRITERIA.md`)

| # | Capability | Standalone Owner | MVC Integration | Status | Verification Evidence | Known Limitations |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| 1 | **HTTP application development** | [primitives/router](../primitives/router/router.go) | `mvc.App.Router` | **Verified** | [router_test.go](../primitives/router/router_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Standard `net/http` HTTP/1.1 & HTTP/2 + RFC 9457 Problem Details + route deadlines |
| 2 | **Security** | [primitives/security](../primitives/security/security.go) | `mvc` middleware stack | **Verified** | [security_test.go](../primitives/security/security_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | AES-256-GCM & HMAC keyring rotation + CSRF + CSP + rate limiter |
| 3 | **Authentication** | [primitives/security](../primitives/security/security.go), [jwt.go](../primitives/security/jwt.go) | `mvc.App.JWT`, Session, Bearer, TOTP MFA, `/.well-known/jwks.json` | **Verified** | [security_test.go](../primitives/security/security_test.go), [jwt_test.go](../primitives/security/jwt_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | **`rawgo-jwt`** (`HS256`/`HS384`/`HS512`/`EdDSA`/`ES256`/`ES384`/`RS256`/`PS256`, `SealJWT`/`OpenJWT` `AES-256-GCM`, generic `SignJWT[T]`/`VerifyJWT[T]`, `KeyRing` + RFC 7517 `JWKS` + RFC 7638 `Thumbprint`, OAuth 2.1 `IssueTokenPair`/`RefreshTokenPair` with reuse detection, `RevokeJTI`/`RevokeFamily`/`RevokeSubjectBefore`) + PBKDF2-SHA256 + RFC 6238 TOTP MFA + RFC 7636 PKCE |
| 4 | **Authorization** | [primitives/security](../primitives/security/security.go) | `mvc.App.Gate` | **Verified** | [security_test.go](../primitives/security/security_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | In-process RBAC + resource policy functions |
| 5 | **Sessions** | [primitives/session](../primitives/session/session.go) | `mvc.App.Sessions` | **Verified** | [session_test.go](../primitives/session/session_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | **`rawgo-session`**: 32-shard `MemoryStore` (`338.5 ns/op`), L1-cached `FileStore`, `KVStore` (Redis/cache adapter), stateless `AES-256-GCM` `EncryptedCookieCodec`, generic `GetTyped[T]`/`SetTyped[T]`/`PullTyped[T]`, `FlashBag` & `OldInput`, multi-device `ListUserSessions`/`DestroyOtherSessions`/`MaxSessionsPerUser`, IP/UA fingerprint binding & step-up `RequireRecentAuthMiddleware` |
| 6 | **Validation** | [primitives/validation](../primitives/validation/validation.go) | `mvc` form/request validation | **Verified** | [validation_test.go](../primitives/validation/validation_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Synchronous rule evaluation |
| 7 | **Persistence** | [primitives/store](../primitives/store/store.go) | `mvc.App.DB`, `mvc.App.OpenSQL()` | **Verified** | [store_test.go](../primitives/store/store_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | ACID WAL + snapshot checkpointing + `O(1)` secondary indexes + fluent `QueryBuilder` + **`rawgo-orm`** (`Model[T]`, hooks, soft deletes, scopes, zero-N+1 `With(...)` eager loading) + **Embedded SQL Engine** (`database/sql` driver `"rawgo"`) + **Native PostgreSQL v3.0 Wire-Protocol Driver** (`"rawgo-postgres"` with SCRAM-SHA-256 & `TestPGServer`) |
| 8 | **Database evolution** | [primitives/store](../primitives/store/store.go) | `mvc.App.Migrator`, `mvc.App.Schema()`, `mvc.App.Seeders` | **Verified** | [store_test.go](../primitives/store/store_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Forward (`Up`) & reversible (`Down`) checksummed migrations + `AutoMigrate[T]` + fluent `Schema().Create` (`Blueprint` DSL) + `Factory[T]` + idempotent `SeederRunner` |
| 9 | **Caching** | [primitives/cache](../primitives/cache/cache.go), [redis.go](../primitives/cache/redis.go) | `mvc.App.Cache`, `mvc.App.Redis`, `mvc.App.RedisClient()` | **Verified** | [cache_test.go](../primitives/cache/cache_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | **`rawgo-cache`** (64-shard FNV-1a L1 with `O(1)` Clock-TinyLFU eviction, `O(1)` inverted tag index, `MaxBytes` budget, `RememberTyped[T]`/`TypedCache[T]` generics, Stale-While-Revalidate `RememberSWR`, L2 $\rightarrow$ L1 read-through promotion, multi-node Pub/Sub L1 coherence, and HTTP `ETag`/`304` middleware) + **`rawgo-redis`** (`RedisEngine` with all 6 core data structures, AOF & `RewriteAOF`, `WATCH`/`MULTI`/`EXEC`, distributed locks, sliding-window rate limiter, Pub/Sub, `RedisServer`, and pooled/pipelined `RedisClient`) |
| 10 | **Views** | [primitives/view](../primitives/view/view.go) | `mvc.App.Views` | **Verified** | [view_test.go](../primitives/view/view_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Isomorphic Laravel Blade engine ([blade.go](../primitives/view/blade.go), [blade_eval.go](../primitives/view/blade_eval.go)) matching `@rawgo/reactive` `VanillaBlade` + Go `html/template` |
| 11 | **Forms** | [primitives/view](../primitives/view/view.go) + `validation` | `mvc.App.RenderView` | **Verified** | [view_test.go](../primitives/view/view_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Server-rendered HTML + CSRF + `_method` spoofing |
| 12 | **Assets** | [primitives/view](../primitives/view/view.go) | `mvc.App.Assets` | **Verified** | [view_test.go](../primitives/view/view_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | SHA-256 content-hashed static serving (`ETag`, `304`) |
| 13 | **Frontend interactivity** | [primitives/view](../primitives/view/view.go) + [frontend/reactive](../frontend/reactive/package.json) | `rawgo.css`, `rawgo.js`, `rawgo-reactive.js`, `/reactive/*` | **Verified** | [view_test.go](../primitives/view/view_test.go), `TestBrowserDOMRenderingWithAndWithoutJS` | `@rawgo/reactive` v2.1.0 (0 npm deps) isomorphic state (`#__RAWNODE_STATE__`), `<script type="importmap">`, signals, hydration & **RawGo SDSPA** (`@sdspa`, `@persist`, `@spaOutlet`, `@navigate`, `@prefetch`, View Transitions, SPA form morphing & persistent WebSocket live re-hydration) |
| 14 | **Background work** | [primitives/queue](../primitives/queue/queue.go) | `mvc.App.Queue` | **Verified** | [queue_test.go](../primitives/queue/queue_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | **`rawgo-queue` & `rawgo-jobs`**: Priority (`PriorityCritical`..`PriorityLow`) & delayed scheduling (`19,266 ns/op`), named multi-queues, `PauseQueue`/`ResumeQueue`, `PermanentError` & `RetryAfterError`, generic `RegisterTyped[T]`/`DispatchTyped[T]`, `WithoutOverlapping` & `RateLimitJobs` middleware, `ReportProgress`/`Touch`, `JobChain` & `JobBatch`, and DLQ control plane (`DeadLetters`, `RetryJob`, `RetryAllFailed`, `CancelJob`, `PurgeCompleted`, `Stats`) |
| 15 | **Scheduling** | [primitives/queue](../primitives/queue/queue.go) | `mvc.App.Scheduler` | **Verified** | [queue_test.go](../primitives/queue/queue_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Interval & 5-field POSIX Cron (`ParseCron`) scheduler with jitter & overlap guard |
| 16 | **Events** | [primitives/event](../primitives/event/event.go) | `mvc.App.Events`, `PublishAfterCommit`, `EnableEventBroadcasting` | **Verified** | [event_test.go](../primitives/event/event_test.go), [mvc_test.go](../mvc/mvc_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Priority-ordered sync & bounded async bus + generic `SubscribeTyped[T]`/`PublishStruct[T]` + hierarchical wildcards (`store.*.committed`, `*.failed`, `**`) + interceptor middleware + Flight Recorder (`Recent`, `DeadLetters`, `Stats`) + Transactional Outbox (`tx.AfterCommit`) + full-system primitive telemetry bridge (`store`, `cache`, `queue`, `view`, `realtime`) |
| 17 | **Real-time communication** | [primitives/realtime](../primitives/realtime/realtime.go) | `mvc.App.Realtime` & `mvc.App.Live` | **Verified** | [realtime_test.go](../primitives/realtime/realtime_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Server-Sent Events (`text/event-stream`), native RFC 6455 WebSockets ([websocket.go](../primitives/realtime/websocket.go)), and **`rawgo-live`** WebSocket Protocol v2 live component hub ([live.go](../primitives/realtime/live.go)) |
| 18 | **Mail** | [primitives/mail](../primitives/mail/mail.go) | `mvc.App.Mailer` | **Verified** | [mail_test.go](../primitives/mail/mail_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Verified against local TCP `TestSMTPServer` fixture; external internet SMTP relays unverified in local sandbox |
| 19 | **Notifications** | [primitives/notify](../primitives/notify/notify.go) | `mvc.App.Notifications` | **Verified** | [notify_test.go](../primitives/notify/notify_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Durable `in_app` inbox + `mail` + `realtime` SSE + HMAC-SHA256 signed `webhook` (`WebhookChannel`) |
| 20 | **File handling** | [primitives/storage](../primitives/storage/storage.go) | `mvc.App.Storage` | **Verified** | [storage_test.go](../primitives/storage/storage_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Root-contained blob storage + expiring HMAC-SHA256 pre-signed download URLs (`SignDownloadURL`) & conditional `ETag` (`304`) |
| 21 | **Configuration** | [primitives/config](../primitives/config/config.go) | `mvc.App.Config` | **Verified** | [config_test.go](../primitives/config/config_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | `.env`, JSON, and environment variable layers |
| 22 | **Developer tooling** | [mvc/cmd/rawgo](../mvc/cmd/rawgo/main.go) | `rawgo` CLI | **Verified** | [main_test.go](../mvc/cmd/rawgo/main_test.go) | `version`, `doctor`, `primitives`, `routes`, `verify-deps`, `audit`, `scaffold` |
| 23 | **Observability** | [primitives/observe](../primitives/observe/observe.go) | `mvc` telemetry, `/metrics`, `/healthz` | **Verified** | [observe_test.go](../primitives/observe/observe_test.go), [opsboard_test.go](../examples/opsboard/opsboard_test.go) | Redacting `slog`, W3C `traceparent`, Prometheus OpenMetrics text + Go runtime telemetry |
| 24 | **Testing** | [mvc/testkit](../mvc/testkit/testkit.go) + stdlib `testing` | Full suite | **Verified** | `sh scripts/verify_all.sh` | Race detector, fuzzing, benchmarks, and headless Chrome 156 |
| 25 | **Documentation** | [README.md](../README.md), [docs/](../docs/) | Per-module `README.md`s | **Verified** | All 18 modules documented | Runtime verified on `darwin/amd64`; Linux/Windows runtime unverified on macOS host |

---

## 5. End-to-End Workflow & Negative-Path Matrix Evidence (Section 4 of `RAWGO_ACCEPTANCE_CRITERIA.md`)

All 12 workflows and their required negative/boundary checks are implemented and verified in [examples/opsboard/opsboard_test.go](../examples/opsboard/opsboard_test.go) and individual primitive test suites:

1. **First use**: `opsboard.NewApp` validates required config (`APP_SECRET >= 16 chars`, `DATA_DIR`); short `APP_SECRET` fails startup immediately with a descriptive `config.ValidationError`.
2. **Account and access**: Alice (`member`), Bob (`member`), Viewer (`viewer`), and Admin (`admin`) tested. Unauthenticated requests redirect to `/login` (`303`) or return `401`; wrong password returns `401`; session ID regenerates on login; session revokes on logout; `viewer` blocked from creating incidents (`403`); `bob` blocked from editing/deleting `alice`'s incident (`403`).
3. **Form to stored state**: `POST /incidents` validates fields (`422` with field errors and sanitized `Old` input on invalid submission), enforces `idempotency_key` (`409 Conflict` on duplicate submission), persists durably to `store.DB`, and HTML-escapes `<script>alert("xss")</script>` on `/dashboard`.
4. **Stored-state evolution**: 3 migrations (`v1` tables, `v2` `AlterTableAddColumn`, `v3` exports table) run atomically; repeat `Migrator.Up` is a no-op (`0` applied); failing migration step rolls back partial DDL; tampered checksum returns `ErrMigrationIncompatible`.
5. **Cache and authoritative state**: Dashboard stats cached via `Cache.Remember` under tag `"incidents"`, stampede-coalesced across concurrent callers, and invalidated automatically on incident create/update/delete/export.
6. **Background operation**: `POST /incidents/:id/export` enqueues durable job `incident.export_digest` with deduplication (`409` if duplicate active) and capacity bounds (`503` if full), processed asynchronously by `app.Queue` workers and observable on `/dashboard`.
7. **Event to notification**: `incident.created` event fans out to `app.Notifications`, delivering to Alice's in-app inbox and sending a real RFC 5322 email over TCP to `mail.TestSMTPServer`. Bob attempting `POST /notifications/:aliceNotifID/read` is denied (`403 Forbidden`).
8. **Real-time interaction**: `/events/stream` streams SSE events to Alice, replays missed events via `Last-Event-ID`, rejects unauthenticated clients (`401`), rejects Bob subscribing to `topic=user:u-alice` (`403`), and disconnects slow consumers (`DisconnectOnSlowConsumer: true`).
9. **Files**: `POST /attachments` stores valid files with SHA-256 digests, rejects `../evil.txt` (`400`), rejects files exceeding `MAX_UPLOAD_BYTES` (`413`), rejects HTML disguised as `.txt` via MIME sniffing (`415`), cleans up temp files on interrupted uploads, and blocks Bob from downloading Alice's file (`403`).
10. **Browser experience**: Verified with `Google Chrome 156.0.8078.74` (`TestBrowserDOMRenderingWithAndWithoutJS`) both with JavaScript enabled and with `--disable-javascript`.
11. **Shutdown and isolation**: `TestMVCCompositionReusableOperationsAndInstanceIsolation` runs two concurrent `mvc.App` instances (`AppA` and `AppB`) in-process and verifies zero state leakage and clean `Shutdown`.
12. **Diagnostics**: `TestFullStackEndToEndAndNegativePathMatrix` and `TestLoggerRedactsSensitiveAttrsAndMaintainsRingBuffer` verify that failed login passwords, `APP_SECRET`, `Authorization` headers, and session cookies never appear in logs or `/healthz` responses.

---

## 6. Qualification Scope & Honest Limitations

- **Verified Host Platform**: `darwin/amd64` (macOS 15.8.1) with `go1.27.3` and `Google Chrome 156.0.8078.74`.
- **Unverified Platforms / External Services**:
  - Linux and Windows runtime execution are **unverified** on this macOS host (cross-compilation is not claimed as runtime qualification).
  - External third-party internet SMTP relays (e.g., Postmark, SES, SendGrid) are **unverified** in this local offline assignment; SMTP wire protocol compliance is verified against the local TCP `mail.TestSMTPServer` protocol fixture.
  - `primitives/store` and `primitives/queue` provide single-node local filesystem WAL/atomic-file durability; distributed multi-node consensus or external SQL cluster drivers are outside the built-in zero-dependency baseline.
- **Publication Boundary**: Per `AGENTS.md`, no remote repository creation, `git push`, or module publication has been performed. All module paths use the provisional local namespace `rawgo.local/...`.
