# Flagship #38 — Sovereign Pan-Genomic & Malware Threat-Signature Intelligence Lab, Ukkonen $O(N)$ Suffix Trees, Palindromic Eertree CRISPR Hairpins & FCA Concept Lattice (`examples/sovereign-genomic-stringology`)

A 100% zero-third-party-dependency computational pan-genomics, linear-time stringology, Formal Concept Analysis (FCA), and epistatic cooperative game theory lab:

- **Ukkonen $O(N)$ Online Suffix Tree & Generalized Multi-Strain LCS (`primitives/ukkonen`, `primitives/search`)**: Builds compressed suffix trees in linear time (`BuildUkkonenSuffixTree`) to count exact distinct $k$-mer substrings (`CountDistinctSubstrings`), extract maximal tandem repeats (`LongestRepeatedSubstring`), locate promoter motifs (`SearchPattern`), and identify conserved multi-strain receptor-binding domains (`GeneralizedLongestCommonSubstring`).
- **Rubinchik-Shur $O(N)$ Palindromic Tree (`Eertree`) (`primitives/ukkonen`, `primitives/search`)**: Constructs the exact palindromic tree (`BuildEertree` and `ExtractMultiDocCommonSubstringAndPalindromes`) over CRISPR repeat arrays to enumerate all distinct palindromic stem-loop structures and their frequencies.
- **Ganter FCA Clade Concept Lattice & Epistatic Shapley Attribution (`primitives/fca`, `primitives/shapley`)**: Applies Ganter's Next-Closure algorithm (`ComputeConceptLattice`, `CloseUnderImplications`) to viral/bacterial mutation-phenotype matrices and computes exact Bondareva-Shapley Core-stable epistatic fitness attributions (`ComputeShapleyValues`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
