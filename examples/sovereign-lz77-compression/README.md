# Sovereign Telemetry Log Archival, Bit-Optimal LZSS & Adaptive Variable-Width LZW Studio (`examples/sovereign-lz77-compression`)

**Flagship #101** uniting 7 zero-third-party-dependency RawGo primitives:

1. **`primitives/lz77`**: Backward shortest-path dynamic-programming bit-optimal `LZSS` (`OptimalBeatsGreedyVerified = true`, self-referential `offset < length` matches) + Terry Welch 9–12 bit variable-width adaptive `LZW` with `KwKwK` & `CLEAR` reset + `LZ78` phrase complexity.
2. **`primitives/entropy`**: Companion `CompressLempelZivOptimalAndLZW` bit-optimal `LZSS` & variable-width `LZW` bridge.
3. **`primitives/bwt`**: Nong-Zhang-Chan $O(N)$ `SA-IS` suffix array + Burrows-Wheeler Transform + `MTF` + `RLE0` + $O(|P|)$ backward pattern search.
4. **`primitives/ukkonen`**: Linear-time Ukkonen Suffix Tree distinct substring census & Rubinchik-Shur palindromic Eertree.
5. **`primitives/live`**: RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `SplitPane`, `ShortcutAttrs`) + Exosphere v0.8 + Stratosphere v0.7 + Zenith v0.4.
6. **`primitives/router`**: Zero-dependency HTTP routing (`/`, `/healthz`, `/api/lz77/audit`).
7. **`primitives/view`**: Deterministic SHA-256 import-map CSP integrity hashing.

## Verification

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -count=1 .
```
