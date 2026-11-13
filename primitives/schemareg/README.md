# github.com/ericsonweah/rawgo/primitives/schemareg

Standalone zero-dependency Distributed Change-Data-Capture (CDC) Log Miner, Versioned Schema Registry (`AVRO`/`JSON`/`WIRE`), Upcaster/Downcaster Pipeline, and Outbox Router for RawGo.

## Capabilities
- **Versioned Schema Registry & Compatibility Enforcement (`registry_and_compat.go`)**: Supports `NONE`, `BACKWARD`, `BACKWARD_TRANSITIVE`, `FORWARD`, `FORWARD_TRANSITIVE`, `FULL`, and `FULL_TRANSITIVE` compatibility checks across schema evolutions, SHA-256 canonical schema fingerprinting, and strict payload validation.
- **Automatic Upcasting/Downcasting & Confluent-Compatible Wire Framing (`upcaster_and_cdc_miner.go`)**: 5-byte wire framing (`0x00` magic byte + 4-byte big-endian `SchemaID`), multi-hop `v1 <-> v2 <-> v3` upcasting/downcasting with alias resolution and default injection, and zero-loss transactional `CDCLogMiner` with LSN watermark checkpointing and dead-letter routing.
