# `primitives/wasi` (`v0.2.0`) — Zero-Dependency WebAssembly System Interface (`wasi_snapshot_preview1`) Virtual Filesystem, Multi-Tenant Quotas & Merkle State Digest

`primitives/wasi` provides a 100% pure-Go, zero-dependency `wasi_snapshot_preview1` capability-based sandbox, virtual in-memory filesystem, directory & metadata syscalls, stateless positional scatter/gather I/O, multi-tenant resource quotas, and canonical Merkle `StateDigest` verification.

## Highlights (`v0.2.0`)

- **Capability-Attenuated File Descriptors & Directory Syscalls**:
  - Fine-grained 64-bit `Right` bitmasks (`RightFDRead`, `RightFDSeek`, `RightFDWrite`, `RightPathOpen`, `RightPathCreateFile`, `RightPathCreateDirectory`, `RightPathUnlinkFile`, `RightPathRenameSource`, `RightPathRenameTarget`, `RightFDReaddir`, `RightFDFilestatGet`, plus `RightReadOnly` and `RightAll`).
  - `PathCreateDirectory`, `PathUnlinkFile` (with instant VFS quota reclamation), and `PathRename` (supporting same-mount and cross-mount file/subtree moves while rejecting `..` / `/` path traversal and read-only mount escapes with `ErrnoNotcapable`).
  - `FDReaddir` with deterministic lexicographical sorting and resume `Cookie` pagination, plus `FDFilestatGet` and `PathFilestatGet` returning `Filetype`, `Size`, and deterministic virtual `MtimeNano`.
- **Stateless Positional I/O (`FDPread`, `FDPwrite`, `FDPreadIovs`, `FDPwriteIovs`)**:
  - Reads and writes at explicit 64-bit offsets (both native Go slices and Wasm linear-memory `iovec` arrays) without mutating the file descriptor's sequential seek cursor.
- **Hard Multi-Tenant Quotas & Deterministic Merkle `StateDigest`**:
  - Pre-allocation enforcement of `MaxVFSBytes`, `MaxStdoutBytes`, and `MaxStderrBytes` (`ErrnoNospec = 51`), plus `MaxOpenFDs` (`ErrnoMfile = 33`).
  - `Sandbox.StateDigest() [32]byte` computes a domain-separated SHA-256 Merkle root over all VFS mounts, sorted directory/file paths, file contents, `stdout`, and `stderr` to prove bit-identical execution across nodes.
