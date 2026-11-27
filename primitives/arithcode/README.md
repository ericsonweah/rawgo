# github.com/ericsonweah/rawgo/primitives/arithcode

Zero-third-party-dependency standalone **Rissanen–Langdon & Witten–Neal–Cleary Exact 32-Bit Integer Arithmetic Coding**, **Order-0 & Order-1 Conditional Fenwick-Tree Context Modeling**, **Jarek Duda Asymmetric Numeral Systems (`rANS`, 4-Way Interleaved `rANS`, and Tabled `tANS` / Finite State Entropy `FSE`)**, and **Shannon Source-Coding Verifier** primitive (`v0.2.0`).

## Capabilities

- **Exact Power-of-Two ANS Frequency Normalization (`BuildNormalizedANSTable`)**:
  - Normalizes empirical symbol histograms into $\sum_s F_s = 2^B$ (`ScaleBits` $\in [8, 16]$) with $F_s \ge 1$ guaranteed for every active symbol via globally optimal discrete concave KL-divergence minimization.
- **32-Bit / 64-Bit Range ANS & 4-Way Interleaved `rANS` (`RANSCodec`, `InterleavedRANSEncode`, `InterleavedRANSDecode`)**:
  - Byte-renormalized 32-bit and 16-bit word-renormalized 64-bit `rANS` plus 4-lane superscalar interleaved `rANS` with zero divisions in the hot decode loop and $< 0.03$ bits/symbol Shannon entropy gap on strongly skewed sources ($H_0 \approx 0.1$ bits/byte).
- **Tabled ANS / Finite State Entropy (`TANSCodec`, `BuildTANSTables`)**:
  - Precomputed bijective state-transition encode and decode tables executing with zero divisions in both hot loops.
- **Adaptive Order-1 Context Arithmetic Coding (`EncodeAdaptiveOrder1`, `DecodeAdaptiveOrder1`, `ComputeOrder1ConditionalEntropy`)**:
  - 256 conditional Fenwick-tree models with periodic halving rescaling, achieving strictly tighter compression than order-0 coding on structured English, JSON, and ISO 20022 XML payloads.
- **Order-0 Adaptive & Static Arithmetic Coding (`EncodeAdaptiveArithmetic`, `EncodeStaticArithmetic`, `Compress`)**:
  - Single-pass $O(N \log |\Sigma|)$ Fenwick-tree interval coding and static empirical probability coding with formal round-trip and Shannon rate verification.
