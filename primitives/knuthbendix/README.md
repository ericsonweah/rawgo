# github.com/ericsonweah/rawgo/primitives/knuthbendix

Zero-third-party-dependency standalone **Donald Knuth & Peter Bendix (1970) Equational Term-Rewriting Completion**, **Lexicographic Path Ordering (`LPO`)**, **Knuth-Bendix Ordering (`KBO`)**, **Robinson Unification Critical-Pair Deduction**, **Huet Interreduction**, and **Newman's Lemma Confluence & Word-Problem Verifier** primitive.

## Highlights

- **Reduction Orderings (`LPO` & `KBO`)**: Supports recursive Lexicographic Path Ordering (`"lpo"`) and Knuth-Bendix weight-plus-precedence Ordering (`"kbo"`, including Knuth & Bendix's unary weight-0 maximum-precedence operator clause for algebraic involutions/inverses).
- **Huet Interreduced Completion (`Complete`)**: Implements `Simplify`, `Orient`, `Compose`, `Collapse`, and critical-pair `Deduce` via Martelli-Montanari / Robinson syntactic unification with occurs-check.
- **Machine-Checked Confluence Certificates**: Independently verifies strict rule orientation, input-axiom provability, exhaustive critical-pair joinability (`Newman's Lemma`), Huet interreduction minimality, and word-problem decision queries (`RewriteToNormalForm`).
