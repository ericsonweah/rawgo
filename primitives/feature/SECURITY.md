# Security Policy — `primitives/feature`

- **Fail-Closed Unknown & Kill-Switched Flags**: Unknown flags (`ReasonNotFound`), disabled flags (`ReasonDisabled`), and kill-switched flags (`ReasonKillSwitch`) always evaluate to `Enabled: false`.
- **Cycle-Safe Prerequisites & Corruption-Checked WAL**: Prerequisite evaluation detects cycles deterministically, and interior WAL frame CRC mismatches fail closed with `ErrCorruptWAL`.
