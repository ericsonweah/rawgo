# `rawgo-mail` Performance & Benchmarks

Measured on `darwin/amd64` (Apple Virtualization, `go1.27.3`) with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`:

```sh
cd primitives/mail
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem ./...
```

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkComposeMultipartMessage-12` | 38,524 | `30,885 ns/op` | ~32,378 msgs/sec | `35,291 B/op` | `113 allocs/op` |
| `BenchmarkSignAndVerifyDKIMEd25519-12` | 6,931 | `170,048 ns/op` | ~5,880 signs+verifies/sec | `13,604 B/op` | `191 allocs/op` |
| `BenchmarkParseInboundMIME-12` | 29,928 | `39,816 ns/op` | `25.07 MB/s` | `29,877 B/op` | `207 allocs/op` |
| `BenchmarkPooledSMTPSend-12` | 1,984 | `595,143 ns/op` | ~1,680 ESMTP deliveries/sec | `40,120 B/op` | `468 allocs/op` |

## Key Optimizations
1. **Streaming `io.WriterTo` Serialization & Dot-Stuffing**: `Message.WriteTo` streams headers, `quoted-printable` bodies, and 76-column `base64` chunks directly without splitting the entire message on `\r\n`, and `dotStuffingWriter` streams RFC 5321 transparency directly to the SMTP socket buffer.
2. **Idle ESMTP Connection Pooling**: `SMTPClient` reuses authenticated TLS/TCP sessions across consecutive deliveries (`MaxIdleConns`, `RSET` health probe), eliminating repeated TCP + TLS + `EHLO` + `AUTH` handshakes.
3. **Pre-Compiled Template Registry**: `TemplateRegistry` compiles `text/template` and `html/template` specs once at registration time and executes them under a read lock (`sync.RWMutex`).
