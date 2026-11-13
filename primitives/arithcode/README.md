# github.com/ericsonweah/rawgo/primitives/arithcode

Zero-third-party-dependency standalone **Rissanen-Langdon & Witten-Neal-Cleary Exact 32-Bit Integer Arithmetic Coding**, **Adaptive Fenwick-Tree Cumulative Frequency Modeling**, **Jarek Duda Range Asymmetric Numeral Systems (`rANS`)**, and **Shannon Source-Coding Sub-Bit Efficiency Verifier** primitive.

## Highlights

- **Adaptive Fenwick-Tree Arithmetic Coding (`EncodeAdaptiveArithmetic` / `DecodeAdaptiveArithmetic`)**: Single-pass $O(N \log |\Sigma|)$ Witten-Neal-Cleary integer interval coding with straddle/underflow carry resolution and automatic halving frequency rescaling.
- **Static Empirical Arithmetic Coding & 64-Bit `rANS`**: Supports exact two-pass empirical probability tables and byte-renormalized `rANS`, achieving sub-1-bit-per-symbol compression on skewed distributions ($H_0(X) \ll 1$ bit/byte) where prefix codes are bounded below by $1$ bit/symbol.
- **Verification**: Certifies exact byte-for-byte lossless roundtrips across adaptive arithmetic, static arithmetic, and `rANS`, Fenwick prefix-sum consistency, and Shannon source-coding rate bounds.
