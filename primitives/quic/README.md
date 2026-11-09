# RawGo `primitives/quic`

Zero-dependency QUIC/HTTP3-style multiplexed UDP stream transport, RFC 9000 variable-length framing, head-of-line-free out-of-order stream reassembly, RFC 9002 RTT & congestion controller, and replay-protected 0-RTT session tickets.

## Capabilities

- **RFC 9000 Variable-Length Integer & Frame Codec**: `EncodeVarInt` / `DecodeVarInt` (6-bit, 14-bit, 30-bit, 62-bit), `StreamFrame`, `AckFrame`, and authenticated packet sealing/opening.
- **Head-of-Line-Free Multiplexed Stream Reassembly**: Independent per-stream offset reassembly (`StreamBuffer`) so out-of-order or delayed segments on one stream never block delivery on sibling streams.
- **RFC 9002 RTT Estimator & Congestion Control**: Tracks `SmoothedRTT`, `RTTVar`, `MinRTT`, `Cwnd`, `Ssthresh`, and `BytesInFlight` across slow start, congestion avoidance, and loss recovery.
- **Replay-Protected 0-RTT Session Tickets**: HMAC-SHA256 signed session resumption tickets with early-data replay rejection.
