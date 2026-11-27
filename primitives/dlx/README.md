# `primitives/dlx` — Dancing Links (`Algorithm X` & `Algorithm C`)

Zero-dependency standalone Go primitive implementing Donald E. Knuth's **Dancing Links** over a 4-way toroidal doubly-linked sparse matrix:
- **Algorithm X** for Exact Cover with Minimum-Remaining-Values (`S`-heuristic) primary column selection.
- **Algorithm C** for secondary items with at-most-once (`Color == 0`) and color-consistent (`Color > 0`) `purify`/`unpurify` constraints.
- Independent `VerifyCertificate` exact-cover and color-consistency verifier plus canonical Knuth `6x7`, `8`-Queens (`92` solutions), and `4x4` Shidoku benchmarks.
