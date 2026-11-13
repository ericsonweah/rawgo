# github.com/ericsonweah/rawgo/primitives/manacher

Zero-dependency standalone Go primitive implementing **Glenn K. Manacher's $O(N)$ All-Centers Odd/Even Palindrome Radius Algorithm**, **Mikhail Rubinchik & Arseny M. Shur's $O(N)$ Palindromic Automaton (`Eertree`)**, and **Fici-Gagie-Kärkkäinen-Kempa $O(N \log N)$ Series-Link Minimum Palindrome Factorization**, with $O(1)$ substring palindrome queries, Droubay-Justin-Pirillo palindromic richness certificates, and exact $O(N^2)$ interval-DP oracle cross-verification.

## Public API

- `Analyze(req AnalyzeRequest) (AnalyzeResult, error)`
- `NewIndex(text string) *PalindromeIndex`
- `ManacherRadii(text string) (oddRadii []int, evenRadii []int)`
- `BuildCRISPRInvertedRepeatPalindromeBenchmark() AnalyzeRequest`
