# github.com/ericsonweah/rawgo/primitives/bwt

Zero-dependency standalone Go primitive implementing the **Burrows-Wheeler Transform (`BWT`)** via Nong-Zhang-Chan **$O(N)$ Induced Suffix Sorting (`SA-IS`)**, Kasai **$O(N)$ Longest Common Prefix (`LCP`)**, **Move-To-Front (`MTF`)** + **Zero-Run-Length Encoding (`RLE0`)**, and **$O(N)$ Last-to-First (`LF`) Exact Lossless Inversion**.

## Capabilities
- **Recursive Linear-Time `SA-IS` (`BuildSuffixArraySAIS`)**: S/L-type suffix classification, LMS-substring induced sorting, lexical rank naming, recursive integer SA-IS reduction, and final induced sort in $O(N)$ time.
- **Full `BWT -> MTF -> RLE0` Compression & `LF`-Mapping Inversion (`Transform`)**: Sentinel-augmented lossless binary/text BWT, $O(|P|)$ FM backward pattern counting, and formal suffix-order, LF-cycle bijection, and byte-exact inversion certificates.
