# `github.com/ericsonweah/rawgo/primitives/tsdb`

Zero-dependency Time-Series Database (TSDB), Facebook Gorilla-style delta-of-delta timestamp & XOR IEEE-754 float bit-packing codec, inverted tag postings index, downsampling compaction, and PromQL-style instant/range query evaluator for Go.

## Capabilities

- **Gorilla-Style Bit-Packed Chunk Codec (`GorillaChunk`, `EncodeGorillaChunk`, `DecodeGorillaChunk`)**:
  - Compresses monotonic millisecond timestamps via variable-length delta-of-delta bit-packing and IEEE-754 `float64` values via XOR leading/trailing zero window reuse.
- **Inverted Label/Tag Postings Index (`Engine`, `SeriesLabels`, `LabelMatcher`)**:
  - Canonical series key construction and postings lists supporting `=`, `!=`, `=~` (regex), and `!~` matchers.
- **Downsampling & Retention Compaction (`Downsample`, `CompactRetention`)**:
  - Aggregates raw high-resolution series into lower-resolution rollup buckets (`min`, `max`, `avg`, `sum`, `count`) and purges expired samples.
- **PromQL-Style Query Evaluator (`QueryInstant`, `QueryRange`)**:
  - Evaluates instant selectors (`http_requests_total{env="prod"}`), range functions (`rate(metric[5m])`, `increase(metric[5m])`, `avg_over_time(metric[5m])`, `max_over_time`, `min_over_time`, `sum_over_time`), and grouped aggregations (`sum(...) by (service)`, `avg(...) by (env)`).
