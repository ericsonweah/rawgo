# RawGo `primitives/sketch`

Zero-dependency probabilistic data structures and sub-linear streaming sketch engine: HyperLogLog++, Conservative-Update Count-Min Sketch, Deletable Cuckoo Filter, and Streaming t-Digest Quantiles.

## Capabilities

- **HyperLogLog++ (`HyperLogLog`)**: Distinct cardinality estimator with LinearCounting small-range correction and lossless sketch merging.
- **Count-Min Sketch (`CountMinSketch`)**: Heavy-hitter frequency table with conservative updates to minimize overestimation.
- **Deletable Cuckoo Filter (`CuckooFilter`)**: Fingerprint bucket table with cuckoo kick-out relocation supporting `Insert`, `Lookup`, and `Delete`.
- **Streaming t-Digest (`TDigest`)**: Online centroid clustering for accurate tail quantiles (`P50`, `P90`, `P95`, `P99`).
