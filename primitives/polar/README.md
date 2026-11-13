# `github.com/ericsonweah/rawgo/primitives/polar`

Zero-dependency **Erdal Arıkan Channel-Polarizing Codes ($G_N = F^{\otimes n}$)** + **Bhattacharyya Synthetic Channel-Reliability Construction** + **Tal-Vardy `CRC`-Aided Successive-Cancellation List (`CA-SCL`) Decoder**.

## Highlights

- **Channel Polarization & Capacity Conservation**: Exact Bhattacharyya recursion ($Z(W^-) = 2Z - Z^2$, $Z(W^+) = Z^2$) conserving symmetric capacity $\frac{1}{N}\sum_{i=1}^N (1 - Z_N^{(i)}) = 1 - Z_0$ while polarizing channels toward `0` and `1`.
- **Tal-Vardy `CA-SCL` & Exact Balatsoukas-Stimming Path Metrics**: $O(L N \log N)$ list decoding with DVB-S2 CRC-8 / ITU-T CRC-4 disambiguation and exhaustive Maximum-Likelihood (`ML`) cross-verification.
