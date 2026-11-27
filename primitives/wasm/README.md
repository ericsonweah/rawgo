# `github.com/ericsonweah/rawgo/primitives/wasm` (`v0.2.0`)

Zero-dependency WebAssembly (Wasm 1.0 + Bulk Memory + WASI subset) binary bytecode parser, W3C Appendix A static validator, assembler, stack-machine interpreter, instant snapshot/restore engine, and hot-swappable sandboxed plugin runtime for Go.

## Capabilities

- **Static W3C WebAssembly 1.0 Bytecode Validator (`ValidateModule`, `ParseAndValidateModule`)**: Full abstract operand-stack and structured control-frame typechecker handling polymorphic unreachable states (`unreachable`, `br`, `br_table`, `return`), local/global bounds, global mutability enforcement (`global.set` on immutable globals rejected), natural memory alignment (`2^align <= memop_width`), direct & indirect call signatures, and exact function return arities before execution.
- **Tables, Element Segments, Type-Checked `call_indirect`, `select` & Bulk Memory**: Parses and assembles (`ModuleBuilder.WithTable`, `AddElementSegment`) `funcref` tables (`0x04`) and active element segments (`0x09`); executes `call_indirect` (`0x11`) with runtime bounds/null checks (`ErrIndirectCallOOB`) and dynamic `FuncType` structural verification (`ErrIndirectCallTypeMismatch`), `select` (`0x1b`), and overlap-safe fuel-metered `memory.copy` (`0xfc 0x0a`) / `memory.fill` (`0xfc 0x0b`).
- **Instant Deterministic Sandbox Snapshots (`CaptureSnapshot`, `RestoreSnapshot`)**: Captures linear memory, mutable globals, and `funcref` table state with a canonical SHA-256 digest (`VerifyDigest`) for sub-microsecond, zero-allocation sandbox reset between untrusted tenant invocations.
- **Deterministic Fuel & Linear Memory Sandboxing**: Every executed instruction and bulk-memory byte consumes fuel from `MaxFuel` (`ErrFuelExhausted`), with bounds-checked 64 KiB pages (`MaxMemoryPages`).
- **Host Capability Imports & Hot-Swappable `Runtime`**: Built-in capability-gated bindings (`env.log`, `env.kv_get`, `env.kv_set`, `env.http_fetch`, `wasi_snapshot_preview1.fd_write`) and atomic plugin hot-swapping.
