# `github.com/ericsonweah/rawgo/primitives/wasm`

Zero-dependency WebAssembly (Wasm 1.0 MVP + WASI subset) binary bytecode parser, assembler, stack-machine interpreter, and hot-swappable sandboxed plugin runtime for Go.

## Capabilities

- **Pure-Go Wasm 1.0 Binary Decoder & Validator**: Parses standard `\x00asm\x01\x00\x00\x00` binary modules (`Type`, `Import`, `Function`, `Memory`, `Global`, `Export`, `Code`, and `Data` sections) with LEB128 encoding/decoding.
- **Deterministic Fuel & Instruction Metering**: Every executed Wasm instruction consumes fuel from a per-invocation `MaxFuel` budget, returning `ErrFuelExhausted` deterministically when exceeded.
- **Linear Memory Sandboxing**: Bounds-checked 64 KiB page allocation (`MaxMemoryPages`), `i32`/`i64` loads and stores, and active data segments.
- **Host Capability Imports & WASI Subset**: Built-in host bindings for `env.log`, `env.kv_get`, `env.kv_set`, `env.http_fetch`, and `wasi_snapshot_preview1.fd_write`, with capability allowlists (`AllowLog`, `AllowKV`, `AllowHTTP`).
- **Hot-Swappable Plugin Registry (`Runtime`)**: Atomic hot-reloading of Wasm modules for HTTP middleware, webhook payload transformations, CEP user-defined functions (UDFs), and edge functions.
- **Zero-Dependency Programmatic `ModuleBuilder`**: Assemble spec-compliant `.wasm` binary bytecode directly in Go without external toolchains.
