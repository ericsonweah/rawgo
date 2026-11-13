# `rawgo-fs` (`github.com/ericsonweah/rawgo/primitives/storage`) — Performance & Benchmark Evidence

## Memory & Streaming Design

1. **Zero-Full-File-Buffering HTTP `206 Partial Content` (`ServeDiskRange`)**:
   - When serving byte ranges from any `Disk` whose `GetStream` implements `io.ReadSeeker` (including `LocalDisk` `*os.File` and `MemoryDisk`), `ServeDiskRange` seeks directly to the requested start offset (`seeker.Seek(start, io.SeekStart)`) and streams only the requested slice using a pooled `32 KiB` buffer.
   - Serving a `4 KiB` byte range from a `1 MiB` file on `LocalDisk` allocates only **7,065 B/op** (`37 allocs/op`).
2. **Pooled `32 KiB` I/O Copy Buffers (`sync.Pool`)**:
   - `LocalDisk.PutStream`, `Storage.Put`, `Equal`, and `ServeDiskRange` reuse `*[32768]byte` buffers via `ioBufPool`, eliminating per-transfer `32 KiB` heap allocations.
3. **Atomic `os.Rename` Fast-Path in `LocalDisk.Move`**:
   - Intra-disk moves on `LocalDisk` execute an `O(1)` atomic `os.Rename` instead of copying and deleting the file payload.
4. **Content-Addressable Deduplication (`CASDisk`)**:
   - Identical payloads stored under multiple logical paths hash to a single physical blob (`cas/<prefix>/<sha256>.blob`), and `CASDisk.Copy` / `CASDisk.Move` are `O(1)` metadata operations.

## Comparative Benchmark Results (`go1.27.3 darwin/amd64`, Intel Core i9-8950HK)

Command:
```sh
cd primitives/storage
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -benchtime=200ms ./...
```

| Benchmark | Throughput (`ns/op`) | Bandwidth | Bytes / Op (`B/op`) | Allocs / Op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkStdlibOSWriteRead4KB-12` (stdlib `os.WriteFile` + `os.ReadFile`) | `273,462 ns/op` | `14.98 MB/s` | `5,504 B/op` | `8 allocs/op` |
| `BenchmarkLocalDiskPutGet4KB-12` (atomic temp-file + SHA-256 + rename + read) | `648,745 ns/op` | `6.31 MB/s` | `15,439 B/op` | `48 allocs/op` |
| `BenchmarkMemoryDiskPutGet4KB-12` | `17,974 ns/op` | `227.89 MB/s` | `8,720 B/op` | `8 allocs/op` |
| `BenchmarkCASDiskDeduplicatedPut64KB-12` | `216,540 ns/op` | `302.65 MB/s` | `769 B/op` | `8 allocs/op` |
| `BenchmarkEncryptedDiskPutGet4KB-12` (`AES-256-GCM` + `SHA-256`) | `39,379 ns/op` | `104.01 MB/s` | `19,504 B/op` | `18 allocs/op` |
| `BenchmarkServeDiskRangeStreaming1MBFile-12` (`4 KiB` slice from `1 MiB` file) | `67,580 ns/op` | `60.61 MB/s` | `7,065 B/op` | `37 allocs/op` |
| `BenchmarkMemoryDiskPutAndGet-12` (`64 B` payload) | `296.5 ns/op` | — | `96 B/op` | `2 allocs/op` |
| `BenchmarkCASDiskDeduplicatedPut-12` (`1 KiB` payload) | `4,411 ns/op` | — | `704 B/op` | `8 allocs/op` |
