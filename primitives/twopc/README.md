# RawGo `primitives/twopc` (`v0.2.0`)

Zero-dependency distributed transaction coordination primitive implementing classic Two-Phase Commit (`2PC`) with Saga reverse compensation, Mohan–Lindsay Presumed-Abort `2PC` with CRC-32 durable Binary/JSON WAL crash recovery (`1PC` & `VoteReadOnly` optimizations), Skeen's Non-Blocking Three-Phase Commit (`3PC`) with autonomous timeout termination, Wait-For Graph cycle detection, and Rosenkrantz–Stearns–Lewis timestamp-ordered `Wound-Wait` deadlock prevention.

## Capabilities (`v0.2.0`)

- **Presumed-Abort Durable `2PC` (`DurableCoordinator`, `WALLogStore`, `RecoverInDoubtTransactions`)**:
  - CRC-32 integrity-protected `WALFormatBinary` (`RGWL` framing) and `WALFormatJSON` stores (`MemoryWALStore`, `FileWALStore`) tolerant of torn tail writes on power loss.
  - **Presumed-Abort (`PrA`)**: Aborted transactions write zero forced abort records and are forgotten immediately; inquiries on unknown or uncommitted `PREPARED` transactions deterministically presume `ABORTED`.
  - **`VoteReadOnly` & Single-Cohort `OnePhaseCommit` (`1PC`) Optimizations**: Skips Phase 2 messages for read-only cohorts and eliminates coordinator WAL flushes for 100% read-only or single-cohort `1PC` transactions.
- **Non-Blocking Three-Phase Commit (`ThreePCCoordinator`, `TerminateAutonomous3PC`)**:
  - `CanCommit -> PreCommit -> DoCommit` barrier phases with per-phase timeouts and backup-coordinator autonomous termination (`UNCERTAIN -> ABORT`, `PRECOMMITTED -> COMMIT`).
- **Wound-Wait Deadlock Prevention (`WoundWaitLockManager`)**:
  - Timestamp-ordered `LockShared` / `LockExclusive` lock manager where older transactions preempt (`wound`) younger conflicting holders while younger transactions wait on older holders, guaranteeing strictly monotonic wait-for edges (`ts(waiter) > ts(holder)`), zero deadlock cycles, and starvation freedom on timestamp-preserving restarts.
- **Baseline `v0.1.0` Saga & WFG Compatibility (`Coordinator`, `LockManager`)**:
  - Preserves 100% backward compatibility with in-memory `2PC` reverse Saga compensation and explicit Wait-For Graph cycle detection.
