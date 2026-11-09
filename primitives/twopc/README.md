# RawGo `primitives/twopc`

Zero-dependency Two-Phase Commit (2PC) distributed transaction coordinator, presumed-abort WAL recovery engine, deterministic reverse Saga compensator, and Wait-For Graph deadlock cycle detector.

## Capabilities

- **Two-Phase Commit Coordinator (`Coordinator`)**: Voting Phase (`Prepare`) + Decision Phase (`Commit` / `Abort`) with write-ahead decision logging and automatic reverse-order compensation when any participant votes `NO`.
- **Presumed-Abort Crash Recovery (`RecoverInFlight`)**: Replays the coordinator log to complete committed transactions and abort/compensate uncommitted prepared transactions.
- **Wait-For Graph Deadlock Detector (`LockManager`)**: Detects wait-for cycles (`ErrDeadlockDetected`) and reports the exact cycle of transaction IDs.
