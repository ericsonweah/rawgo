# RawGo Redis (`rawgo-redis`) — Security & Reliability Guide

`rawgo-redis` is engineered for hostile networks, strict memory budgets, zero credential leakage, and deterministic failure recovery using only Go's standard library (`crypto/tls`, `crypto/x509`, `crypto/rand`, `crypto/sha1`).

---

## 1. Transport Encryption (TLS 1.2+) & Certificate Validation

- **Secure Defaults**: Passing `rediss://...` to [`ParseURL`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/proto.go) or supplying a non-nil `Options.TLSConfig` enables native TLS over TCP.
- **Minimum TLS Version**: When `TLSConfig.MinVersion` is unset (`0`), `rawgo-redis` enforces **`tls.VersionTLS12`** (supporting TLS 1.2 and TLS 1.3) and populates `ServerName` from the target host so SNI and X.509 hostname verification are active by default.
- **Never Insecure by Default**: `InsecureSkipVerify` is **never** enabled automatically. Self-signed or internal PKI deployments should attach a root pool via `x509.CertPool` on `TLSConfig.RootCAs`, and mTLS deployments can supply client certificates via `TLSConfig.Certificates` or `TLSConfig.GetClientCertificate`.

```go
rootPool := x509.NewCertPool()
rootPool.AppendCertsFromPEM(caPEM)

client := redis.NewClient(redis.Options{
    Addr: "redis.internal:6380",
    TLSConfig: &tls.Config{
        MinVersion: tls.VersionTLS13,
        ServerName: "redis.internal",
        RootCAs:    rootPool,
    },
})
```

---

## 2. Authentication, Redis 6+ ACLs, and Zero-Downtime Credential Rotation

- **Redis 6+ ACL & Legacy AUTH**:
  - When negotiating RESP3 (`Protocol: 3`), authentication piggybacks atomically on `HELLO 3 AUTH <username> <password>` (defaulting `<username>` to `"default"` if omitted with a password), saving an entire network round-trip during connection setup.
  - When configured for RESP2 (`Protocol: 2`) or when fallback from `HELLO 3` occurs on older servers, `rawgo-redis` issues `AUTH <username> <password>` (or single-arg `AUTH <password>` when `Username == ""`).
- **Live Credential Rotation (`CredentialsProvider`)**:
  - Setting `Options.CredentialsProvider func(ctx context.Context) (username, password string, err error)` invokes the provider on every newly dialed or re-established physical socket.
  - Works seamlessly with short-lived Vault leases, cloud IAM tokens, or rotated Kubernetes Secrets without restarting the application or recreating the `Client`.

---

## 3. Secret Redaction & Safe Observability

Secrets must never leak into logs, panic traces, metrics labels, or error messages:

1. **`Options.String()` and `Options.GoString()`**: Automatically replace non-empty `Password` values with `[REDACTED]` whenever an `Options` struct is formatted via `%v`, `%+v`, `%#v`, or `slog`.
2. **`RedactedURL(rawURL)`**: Parses `redis://` and `rediss://` URLs and masks userinfo passwords (`rediss://svc-user:REDACTED@redis.internal:6380/0`).
3. **`RedactCommandArgs(args)`**: Masks sensitive arguments in `AUTH`, `HELLO ... AUTH`, `CONFIG SET requirepass`, `CONFIG SET masterauth`, and `MIGRATE ... AUTH/AUTH2` before passing metadata to `Hook` or `ObserverFunc` callbacks.

---

## 4. Malformed & Hostile Wire Frame Defenses (`ProtoLimits`)

Even if a Redis endpoint, proxy, or MITM peer emits corrupted or maliciously oversized RESP frames, `Reader` enforces strict memory and recursion caps before allocating buffers:

| Guard | Default (`DefaultProtoLimits()`) | Purpose |
|---|---|---|
| `MaxLineBytes` | `64 KiB` (`65,536` B) | Rejects unbounded single-line `+`, `-`, `:`, `,` frames lacking `\r\n` before exhausting memory |
| `MaxBulkBytes` | `64 MiB` (`67,108,864` B) | Rejects oversized `$N`, `=N`, or `!N` bulk length headers **prior** to slice allocation (`ErrFrameTooLarge`) |
| `MaxCollectionLen` | `1,048,576` elements | Rejects huge `*N`, `%N`, `~N`, `>N` aggregate element counts before allocating `[]Value` / `[]KeyValue` slices |
| `MaxNestingDepth` | `32` levels | Prevents goroutine stack overflow from deeply nested aggregate RESP frames |

Streaming readers (`GetWriter` / `ReadBulkTo`) additionally copy bulk payloads in fixed 32 KiB chunks directly into an `io.Writer` while still enforcing `MaxBulkBytes`.

---

## 5. Binary Safety & Injection Resistance

- Every command parameter sent through `Do`, `Commands`, `Pipeline`, `Tx`, or `Script` is serialized as a length-prefixed RESP bulk string (`$<byte-len>\r\n<raw-bytes>\r\n`) — **never** interpolated into whitespace-delimited inline commands.
- Arbitrary untrusted user strings containing `\r`, `\n`, `\x00`, quotes, or Redis command keywords (`FLUSHALL`, `CONFIG`, `EVAL`) are treated strictly as inert binary data payloads and cannot break wire framing or inject extra commands.
- Native Go fuzzers (`FuzzRESPReader`, `FuzzParseURLAndRedaction`, `FuzzClusterSlotAndKeyExtraction`) continuously test hostile byte sequences and arbitrary binary keys.

---

## 6. Reliability Boundaries & Operational Assumptions

What **client configuration** guarantees vs what **Redis server deployment** must provide:

- **Idempotency & Ambiguous Outcomes**: If a socket drops *after* a non-idempotent command (`INCR`, `LPUSH`, `XADD`, `PUBLISH`, `EVAL`) was written to the kernel buffer, no client can know whether Redis executed it before dying. `rawgo-redis` refuses to blindly replay it and returns `*AmbiguousOutcomeError` (`errors.Is(err, ErrAmbiguousOutcome)`). Design business mutations with idempotency keys or Lua checks when retrying across network partitions.
- **Distributed Lock Fencing Caveat**: `Lock` (`SET key token NX PX ttl` + Lua token-checked `DEL`/`PEXPIRE`) prevents accidental unlock by another holder and cleanly handles single-primary crash/expiry, **but** asynchronous Redis replication (Sentinel failover or Cluster primary crash before replicating `SET`) does not provide linearizable consensus (unlike Raft/Paxos). Use `Lock` for efficiency/deduplication, and validate monotonic fencing tokens at the storage boundary when strict mutual exclusion is required.
- **Pub/Sub vs Streams Delivery Semantics**:
  - Redis **Pub/Sub** (`SUBSCRIBE`, `PSUBSCRIBE`, `SSUBSCRIBE`) is fire-and-forget at-most-once delivery; messages published while a client is disconnected are not persisted by Redis. Configure `PubSubOptions.Backpressure` (`BackpressureBlock`, `BackpressureDropNewest`, `BackpressureDisconnect`) explicitly for slow consumers, and monitor `PubSub.DroppedMessages()`.
  - Redis **Streams** (`XADD` + `XREADGROUP` + `XACK` + `XAUTOCLAIM` / `StreamWorker`) persist entries in the log and track unacknowledged deliveries in the Pending Entries List (PEL), providing **at-least-once** processing across consumer crashes. Handlers passed to `StreamWorker` should be idempotent.
- **Graceful Shutdown**: Always call `Close()` on `Client`, `PubSub`, `SentinelClient`, and `ClusterClient` during process shutdown so background idle reapers, failover watchers, and pooled sockets release deterministically without leaking descriptors or goroutines.
