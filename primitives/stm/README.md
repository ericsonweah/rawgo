# RawGo `primitives/stm`

Zero-dependency Software Transactional Memory (STM), MVCC snapshot isolation, optimistic read-set validation, and composable `Atomically` / `OrElse` / `Retry` concurrency engine.

## Capabilities

- **Generic Transactional Variables (`TVar[T]`)**: Lock-order-canonical versioned memory cells with isolated read/write transaction logs.
- **Optimistic `Atomically` Execution**: Automatically retries transactions when concurrent commits invalidate any read `TVar` version, while user errors abort immediately without mutating state.
- **Composable `OrElse` & `Retry`**: Allows fallback transactional paths when a primary precondition calls `Retry()`.
