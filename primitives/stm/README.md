# RawGo `primitives/stm` (`v0.2.0`)

Zero-dependency Software Transactional Memory (STM), Transactional Locking II (`TL2`) global version-clock opacity, deterministic wait-channel `Retry` parking, commit-time `AlwaysInvariant` verification, and composable transactional data structures (`TChan[T]`, `TMap[K, V]`).

## Capabilities (`v0.2.0`)

- **Generic Transactional Variables (`TVar[T]`)**: Lock-order-canonical versioned memory cells with isolated read/write transaction logs.
- **TL2 Global Version-Clock Opacity (`stm.go`, `tl2_opacity_tchan_tmap.go`)**: Validates every read `TVar`'s committed version against the transaction's initial `readStamp` (`ver <= tx.readStamp`), immediately aborting and restarting stale transactions before user code can observe inconsistent mid-transaction zombie reads.
- **Zero-Spin Conditional `Retry` & `AtomicallyWithContext`**: Parks transactions calling `Retry(tx)` on per-`TVar` wait-channels attached ONLY to `tx`'s read-set, waking deterministically as soon as any watched `TVar` commits (with `context.Context` cancellation support).
- **Commit-Time `AlwaysInvariant` Enforcement**: Read-set-indexed invariants (`AlwaysInvariant`, `AlwaysInvariantScoped`) verified atomically against tentative post-write states and merged into the commit read-set to prevent write-skew and automatically roll back violating transactions.
- **Composable Transactional Structures (`TChan[T]`, `TMap[K, V]`)**: Bounded transactional channel (`NewTChan`, `Send`, `Recv`, composable via `OrElse` for multi-channel atomic `select`) and 64-way striped copy-on-write transactional hash map (`NewTMap`, `Get`, `Put`, `Delete`, `Len`).
