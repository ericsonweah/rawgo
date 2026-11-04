# Performance Report (`rawgo-auth`)

## 1. Benchmark Environment

- **OS / Architecture**: `darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical threads)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```bash
  cd primitives/auth
  GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
  ```

---

## 2. Observed Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Operational Interpretation |
| :--- | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkPasswordHashAndVerify_Argon2id_Default19MiB-12` | 13 | `85,934,669 ns/op` (~85.9 ms) | `19,923,683 B/op` | `21 allocs/op` | Intentionally memory-hard OWASP default (`19 MiB`, `t=2`, `p=1`). Bounded by `MaxConcurrent` semaphore. |
| `BenchmarkPasswordHashAndVerify_PBKDF2SHA256-12` | 6 | `180,921,918 ns/op` (~180.9 ms) | `997 B/op` | `16 allocs/op` | CPU-intensive OWASP 210,000-iteration `PBKDF2-HMAC-SHA256` with < 1 KiB heap overhead. |
| `BenchmarkAlreadyAuthenticatedRequest-12` | 268,977 | `4,202 ns/op` (~4.20 µs) | `1,624 B/op` | `16 allocs/op` | Hot-path HTTP request authentication via `SignedCookieSessionBridge` + `PrincipalFromContext` (~238,000 req/s/core). |
| `BenchmarkVerifyAPIKey_Opaque-12` | 477,525 | `2,175 ns/op` (~2.18 µs) | `1,248 B/op` | `9 allocs/op` | Constant-time SHA-256 verification, account status check, and scope enforcement (~459,000 verifications/s/core). |
| `BenchmarkGateAuthorize_RBACAndTenant-12` | 12,939,198 | `87.75 ns/op` | `0 B/op` | `0 allocs/op` | Zero-allocation RBAC wildcard permission + tenant boundary check (~11.4M checks/s/core). |
| `BenchmarkInvalidAndRevokedCredentials-12` | 920,547 | `1,302 ns/op` (~1.30 µs) | `496 B/op` | `6 allocs/op` | Fast-path rejection of revoked/invalid tokens without invoking expensive password KDFs. |
| `BenchmarkConcurrentTokenVerification-12` | 502,315 | `2,413 ns/op` (~2.41 µs) | `1,216 B/op` | `9 allocs/op` | Parallel `b.RunParallel` verification across 12 hardware threads with minimal lock contention. |

---

## 3. Architectural Performance Tradeoffs

1. **Hot-Path vs. Cold-Path Separation**:
   - **Cold Path (Login / Registration / Password Change)**: Intentionally executes memory-hard `Argon2id` (~85.9 ms at 19 MiB) to maximize attacker cost against offline hash dumps. To prevent an attacker from turning this KDF cost into a denial-of-service vector, `PasswordHasher` enforces a non-blocking/timed channel semaphore (`MaxConcurrent`, `AcquireTimeout`) and `LoginThrottler` rejects abusive IPs before KDF execution.
2. **Hot Path (Authenticated Browser & API Requests)**:
   - Once authenticated, subsequent HTTP requests never touch a password KDF. Browser session validation (`~4.20 µs`), opaque API key verification (`~2.18 µs`), and `Gate.Authorize` (`87.75 ns/op`, `0 B/op`, `0 allocs/op`) operate in microseconds or nanoseconds.
