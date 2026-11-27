# github.com/ericsonweah/rawgo/primitives/lyndon

Zero-dependency standalone Go primitive implementing **Jean-Pierre Duval's $O(N)$ Chen-Fox-Lyndon Factorization**, **Kellogg S. Booth's $O(N)$ KMP-Failure Lexicographically Minimal Cyclic Rotation** (canonical necklace representative), **Fredricksen-Maiorana De Bruijn Necklace Sequence Generation**, and **Dan Gusfield's $O(N)$ `Z-Algorithm` Prefix-Match & Sentinel-Free Pattern Matcher**.

## Public API

- `Analyze(req AnalyzeRequest) (AnalyzeResult, error)`
- `FactorizeLyndon(text string) []string`
- `MinimalCyclicRotation(text string) (offset int, canonical string, period int)`
- `BoothMinimalRotation(text string) int`
- `ZArray(text string) []int`
- `DeBruijnSequence(alphabet string, order int) (string, error)`
- `BuildDeBruijnAndPlasmidLyndonBenchmark() AnalyzeRequest`
