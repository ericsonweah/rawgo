# `github.com/ericsonweah/rawgo/primitives/kolmogorov`

Zero-dependency Algorithmic Information Theory, Lempel-Ziv (`LZ76` / `LZ78`) Phrase Complexity & Normalized Complexity Rate, Cilibrasi-Vitányi Normalized Compression Distance (`NCD`), and Rissanen Minimum Description Length (`MDL`) Two-Part Code Model Selection Engine.

## Highlights

- **Lempel-Ziv `LZ76` / `LZ78` Phrase Complexity**: `ComputeLZ76Complexity` partitions byte/symbol sequences into minimal novel phrase dictionaries $c(S)$ and computes normalized Lempel-Ziv complexity $C_{\text{LZ}}(S) = c(S) \cdot \frac{\log_2 n}{n}$.
- **Cilibrasi-Vitányi Normalized Compression Distance (`NCD`)**: `ComputeNormalizedCompressionDistance` computes parameter-free universal similarity $\mathrm{NCD}(x,y) = \frac{Z(xy) - \min(Z(x), Z(y))}{\max(Z(x), Z(y))}$ using both exact LZ78 dictionary code length and RFC 1951 DEFLATE bit length.
- **Rissanen Minimum Description Length (`MDL`) Polynomial Order Selection**: `SelectPolynomialOrderMDL` fits candidate polynomial degrees $d \in [0, D_{\max}]$ via Cholesky/Gauss-Jordan normal equations and minimizes Rissanen's two-part MDL criterion $\mathrm{MDL}(d) = \frac{n}{2} \log_2(\text{RSS}/n) + \frac{d+1}{2} \log_2 n$.
