# RawGo Mesh Primitive (`github.com/ericsonweah/rawgo/primitives/mesh`)

Zero-dependency WireGuard-style Noise protocol and mutual-TLS mesh tunnel engine.

## Capabilities
- **Authenticated Noise Key-Exchange Handshake**: X25519 static/ephemeral ECDH (`ee`, `es`, `se`, `ss`) + Ed25519 transcript signatures + HKDF-SHA256 key derivation (`InitiateHandshake`, `RespondHandshake`, `FinalizeHandshake`).
- **ChaCha20-Poly1305 Encrypted Multiprotocol Framing**: Pure-Go RFC 8439 ChaCha20-Poly1305 AEAD packet encryption and binary wire framing (`RGMS`) across `"http"`, `"ws"`, `"tcp"`, `"udp"`, `"raft"`, and `"cluster"` protocols.
- **64-Bit Sliding-Window Anti-Replay Bitmap**: Constant-time `ReplayWindow` rejecting replayed or expired packet counters while permitting out-of-order delivery within the 64-packet window.
- **Automatic Peer Session Key Rotation**: Rekeying by message count or duration (`RotateSessionKeys`, `RekeyAfterMessages`, `RekeyAfterDuration`) with previous-epoch grace decryption.
- **Mutual-TLS (mTLS) Certificate & TLS 1.3 Config Generation**: Pure-Go Ed25519 X.509 CA and peer certificate generation for zero-trust TLS 1.3 mTLS transport.
