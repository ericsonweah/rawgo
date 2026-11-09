# `primitives/wasi` — Zero-Dependency WebAssembly System Interface (WASI Preview1) Virtual Filesystem, Capability Sandbox & Deterministic Host ABI

`primitives/wasi` provides a 100% pure-Go, zero-dependency `wasi_snapshot_preview1` capability-based sandbox, virtual in-memory filesystem, linear-memory `iovec` reader/writer, path-traversal confinement guard (`ENOTCAPABLE`), and deterministic virtual clock & PRNG host ABI.

## Highlights

- **Capability-Attenuated File Descriptors (`PathOpen`, `FDRead`, `FDWrite`)**: Every preopened directory carries a 64-bit `Right` capability mask (`RightFDRead`, `RightFDWrite`, `RightPathOpen`, `RightPathCreateFile`). Child descriptors cannot escalate privileges beyond their parent directory's rights (`ErrnoNotcapable = 76`).
- **Path-Traversal Escape Prevention**: Rejects `..` parent traversal, leading `/` absolute paths, and null bytes with `ErrnoNotcapable`.
- **Linear-Memory `iovec` ABI & Deterministic Clocks/PRNG**: Supports both direct Go calls and raw Wasm linear-memory `(iovsPtr, iovsLen, nwrittenPtr)` scatter/gather buffers alongside deterministic `ClockTimeGet` and `RandomGet`.
