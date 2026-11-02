# `rawgo.local/primitives/storage` (`rawgo-fs`)

Standalone, zero-dependency full-stack virtual filesystem, content-addressable storage, transparent encryption/compression, chunked multipart upload, HTTP `206 Partial Content` range streaming, and AWS Signature V4 (`S3Disk`) object storage primitive for Go.

## 4 Architectural Pillars (`rawgo-fs`)

1. **Pillar 1 — Multi-Disk Virtual Filesystem (`Disk` & `MountManager`), Hierarchical Path Sandboxing & Standard `io/fs.FS` Interop**:
   - Unified `Disk` contract (`Put`, `PutStream`, `Get`, `GetStream`, `Exists`, `Missing`, `Stat`, `Copy`, `Move`, `Delete`, `MakeDirectory`, `DeleteDirectory`, `ListContents`, `Checksum`, `Size`, `LastModified`, `GetVisibility`, `SetVisibility`, `FS() fs.FS`).
   - Built-in `LocalDisk`, `MemoryDisk` (`201.3 ns/op`), and `MountManager` (`Mount`, `Disk`, `CopyAcross`, `MoveAcross`) with pre-mounted `"local"`, `"public"`, `"memory"`, and `"cas"` disks on `Storage`.
   - `NormalizeVirtualPath` enforces strict hierarchical path sandboxing (`reports/2026/q4/summary.txt`) while rejecting `..`, leading/trailing slashes, backslashes, hidden dot-segments, and control characters (`ErrPathTraversal`).
2. **Pillar 2 — Content-Addressable Storage (`CASDisk` & `Options.Deduplicate`), Transparent `AES-256-GCM` At-Rest Encryption (`EncryptedDisk`) & Gzip Compression (`CompressedDisk`)**:
   - `CASDisk` (`4,839 ns/op` deduplicated `Put`) deduplicates identical payloads by SHA-256 content address (`cas/<h0>/<sha256>.blob`) with reference counting, `O(1)` metadata-only `Copy`/`Move`, and `Stats() CASStats` (`LogicalFiles`, `UniqueBlobs`, `LogicalBytes`, `PhysicalBytes`, `SavedBytes`).
   - `NewEncryptedDisk(inner, masterSecret)` wraps any `Disk` with `AES-256-GCM` encryption (`crypto/hkdf` SHA-256 key derivation) and binds the normalized virtual path as `AAD` so swapping ciphertexts between paths is cryptographically rejected (`ErrAccessDenied`).
   - `NewCompressedDisk(inner)` wraps any `Disk` with transparent `compress/gzip` compression and decompression.
3. **Pillar 3 — Chunked / Resumable Multipart Uploads, Pre-Signed Upload (`PUT`) & Download (`GET`) URLs & HTTP `206 Partial Content` Range Streaming**:
   - Resumable chunked uploads via `InitiateMultipartUpload`, `UploadPart`, `CompleteMultipartUpload`, and `AbortMultipartUpload`.
   - Expiring HMAC-SHA256 pre-signed upload (`SignUploadURL`, `VerifySignedUpload`, `SignedUploadHandler`) and download (`SignDownloadURL`, `VerifySignedDownload`) URLs.
   - `ServeDiskRange` and `ServeRange` implement RFC 9110 `Range: bytes=start-end` (`206 Partial Content`, `416 Range Not Satisfiable`, `Accept-Ranges: bytes`, `ETag`, and `304 Not Modified`).
4. **Pillar 4 — Native AWS Signature V4 (`SigV4`) S3-Compatible Driver (`S3Disk`), In-Process `TestS3Server` & Streaming `.zip` Archives**:
   - `S3Disk` (`NewS3Disk`, `SignS3Request`, `PresignGetURL`) implements `AWS4-HMAC-SHA256` request signing and presigned URLs over standard `net/http`, verified end-to-end against `NewTestS3Server`.
   - `WriteZipArchive` and `ExtractZipArchive` stream multi-file `.zip` archives with Zip-Slip path traversal rejection (`ErrPathTraversal`) and decompression bomb byte limits (`maxTotalBytes`).

## Isolated Verification & Benchmarks

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run='^$' -bench=Benchmark -benchmem ./...
```
