# RawGo Flagship Application — Global Real-Time Streaming Media, WebRTC SFU & Edge CDN Studio (`examples/sovereign-media-cdn`)

`examples/sovereign-media-cdn` is a 100% zero-third-party-dependency flagship reference application uniting **9 standalone RawGo primitives**:

1. **WebRTC SFU Signaling, STUN/ICE & TURN DataChannel Relay (`primitives/webrtc`)**: Encodes and verifies RFC 5389 STUN `XOR-MAPPED-ADDRESS` + `FINGERPRINT` packets, prioritizes RFC 8445 ICE candidate pairs (`FormCandidatePairs`), formats/parses RFC 8866 SDP offers, and relays CRC32-verified `RGDC` DataChannel media frames (`RelayServer`).
2. **Orthonormal Daubechies D4 Wavelet Audio & 64-Bit Video pHash (`primitives/wavelet`)**: Decomposes and reconstructs multi-octave audio subbands (`DWT1DMultiLevel`/`IDWT1DMultiLevel`, error $< 10^{-14}$) and computes 2D DCT perceptual video keyframe hashes (`ComputePerceptualHash2D`, `HammingDistance64`).
3. **LZ77 + 64-Bit Range Asymmetric Numeral Systems (`rANS`) Compression (`primitives/entropy`)**: Compresses HLS/DASH manifest & media segments via sliding-window `LZ77Compress` chained with Jarek Duda's `RANSEncode`/`RANSDecode`.
4. **Systematic Cauchy Reed-Solomon `RS(4,2)` Self-Healing Edge Storage (`primitives/erasure`)**: Encodes media segments into 4 data + 2 parity shards over $\text{GF}(2^8)$ (`NewCodec(4, 2)`) and heals simultaneous data + parity shard loss via Gauss-Jordan matrix inversion (`Reconstruct`).
5. **FastCDC Multi-Bitrate Segment Delta Deduplication (`primitives/cdc`)**: Computes and applies content-defined Gear-rolling-hash binary delta patches (`BuildDeltaPatch`, `ApplyDeltaPatch`) between 4K and 8K video renditions.
6. **Bounded-Load Edge PoP Consistent Hashing (`primitives/sharding`)**: Distributes media segments across global PoPs (`GetBounded`, $c=1.25$) without hot-spot overload.
7. **Streaming QoE Telemetry Sketches (`primitives/sketch`)**: Tracks concurrent viewers (`HyperLogLog`), P99 startup latency (`TDigest`), and hot-channel frequency (`CountMinSketch`).
8. **Radix HTTP Router & Native ESM Import-Map Console (`primitives/router`, `primitives/view`)**: Serves `/api/media-cdn/summary` and `/studio/{channelID}/monitor`.

## Verification

```bash
cd examples/sovereign-media-cdn
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
