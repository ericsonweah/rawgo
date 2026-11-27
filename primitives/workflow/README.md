# `github.com/ericsonweah/rawgo/primitives/workflow`

Zero-dependency durable workflow & event-sourced execution engine (`v0.2.0`) with deterministic replay, durable timers (`Sleep`), signals (`WaitForSignal`), child workflows, **Girard Linear Capability Tokens** (runtime enforcement against structural Weakening leaks and Contraction double-spends), and **`StatusQuarantined` Uncertain-Outcome Reconciliation**.

## Highlights

- **Deterministic Event-Sourced Replay**: Reconstructs workflow state across crashes, signals, and durable timers without re-executing completed side effects.
- **Girard Linear Capability Tokens (`MintLinearToken`, `ConsumeLinearToken`, `CompensateLinearToken`)**: Enforces exact-once resource discharge across event-sourced replay, failing leaked tokens with `ErrLinearWeakeningLeak` and duplicate discharges with `ErrLinearContractionDoubleSpend`.
- **Uncertain-Outcome Quarantine (`AwaitQuarantineResolution`, `ResolveQuarantinedToken`)**: Halts workflows in `StatusQuarantined` upon post-send network ambiguity instead of blindly retrying or compensating, resuming deterministically once out-of-band reconciliation is recorded.
