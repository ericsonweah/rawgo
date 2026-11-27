# RawGo `primitives/webrtc` (`v0.2.0`)

Zero-dependency RFC 8489 STUN wire codec, RFC 8445 ICE / ICE-Lite checklist & candidate pair engine, RFC 7675 consent freshness monitor, RFC 8866 SDP offer/answer codec, TURN-style relay allocations, and RFC 8832 `DCEP` + ordered/partial-reliable WebRTC DataChannel transport over live UDP sockets.

## Capabilities (`v0.2.0`)

- **RFC 8489 STUN Wire Codec (`EncodeSTUNBinding`, `ParseSTUNMessage`)**:
  - Magic cookie `0x2112A442`, IPv4 & IPv6 `XOR-MAPPED-ADDRESS` (`0x0020`), `USERNAME`, `PRIORITY`, `USE-CANDIDATE`, `ICE-CONTROLLING`/`ICE-CONTROLLED`, RFC 8489 §14.5 length-adjusted HMAC-SHA1 `MESSAGE-INTEGRITY` (`0x0008`), and CRC-32 `^ 0x5354554e` `FINGERPRINT` (`0x8028`).
- **RFC 8445 ICE-Lite Checklist & RFC 7675 Consent Freshness (`ICELiteAgent`, `ConsentFreshnessTracker`)**:
  - Controlled ICE-Lite connectivity responder with automatic peer-reflexive (`prflx`) candidate synthesis, `USE-CANDIDATE` nomination, `[0.8x, 1.2x]` jittered consent probe scheduling, 30s consent expiry, and immediate revocation.
- **RFC 8832 `DCEP` & Live UDP Ordered/Partial-Reliable DataChannels (`EncodeDCEPOpen`, `DecodeDCEPMessage`, `UDPDataChannelEndpoint`)**:
  - `DATA_CHANNEL_OPEN` (`0x03`) / `DATA_CHANNEL_ACK` (`0x02`) negotiation (`PPID = 50`) and `PPID` 51/53/56/57 user framing multiplexed via RFC 7983 over live `127.0.0.1:0` UDP sockets with SSN reorder buffers, SACK retransmission, and `ForwardSSN` head-of-line unblocking for `maxRetransmits` and `maxPacketLifeTime` channels.
- **SDP Offer/Answer (`FormatSDP`, `ParseSDP`) & TURN-Style Relay (`RelayServer`)**.
