# Origin and Provenance (`rawgo-reconcile`)

## 1. Clean-Room First-Party Implementation

`rawgo-reconcile` (`primitives/reconcile`) is a 100% first-party RawGo implementation written against the Go 1.27 standard library (`container/heap`, `context`, `crypto/sha256`, `encoding/hex`, `encoding/json`, `errors`, `fmt`, `hash/crc32`, `io`, `math`, `math/rand/v2`, `os`, `path/filepath`, `runtime/debug`, `sort`, `strings`, `sync`, `sync/atomic`, `syscall`, `time`).

No third-party or `golang.org/x/...` code was copied, vendored, renamed, or adapted.

## 2. Cross-Primitive Provenance Tracking

Per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"):

| File in `primitives/reconcile` | Related First-Party Pattern | Maintenance & Origin Notes |
| :--- | :--- | :--- |
| `flock_unix.go` / `flock_other.go` | `primitives/journal/flock_unix.go`, `primitives/journal/flock_other.go`, `primitives/queue/flock_unix.go` | Uses standard `syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)` on `darwin`/`linux`/`freebsd`/`openbsd`/`netbsd`/`dragonfly` and a no-op stub on `windows` (where single-process file handle ownership is coordinated by `FileEffectLedger`). Maintained independently inside `primitives/reconcile`. |
| `effects_and_ledger.go` (`FileEffectLedger`) | Conceptually parallel to `primitives/queue` external effect journal and `primitives/journal` CRC-framed storage | Implemented specifically for `rawgo-reconcile`'s per-key `EffectRecord` lifecycle (`in_flight` -> `committed` / `aborted_absent` / `uncertain` -> `resolved_confirmed` / `resolved_absent`), with CRC32-IEEE line framing, torn-tail truncation vs. interior corruption fail-closed `ErrCorruptLedger`, and atomic `.tmp` compaction. |
