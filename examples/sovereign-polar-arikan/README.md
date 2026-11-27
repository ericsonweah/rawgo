# Sovereign Arikan Polar Codes & Tal-Vardy CA-SCL 5G Studio (Flagship #132)

Sovereign Flagship Application **#132** uniting **7 standalone RawGo primitives** (`polar`, `erasure`, `ldpc`, `arithcode`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/polar`**: Erdal Arikan channel-polarizing codes ($G_N = F^{\otimes n}$), recursive Bhattacharyya synthetic channel-reliability construction, $O(N \log N)$ exact-boxplus `SC` decoding, and Tal-Vardy CRC-Aided Successive-Cancellation List (`CA-SCL`) decoding with exact likelihood & ML cross-verification.
2. **`github.com/ericsonweah/rawgo/primitives/erasure`**: Companion parity bridge (`EncodePolarCRC8`, `DecodePolarSuccessiveCancellationList`).
3. **`github.com/ericsonweah/rawgo/primitives/ldpc`** & **`github.com/ericsonweah/rawgo/primitives/arithcode`**: Gallager girth-6 Sum-Product LDPC belief propagation and Fenwick adaptive arithmetic / 64-bit `rANS` entropy coding.
4. **`github.com/ericsonweah/rawgo/primitives/live`**, **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
