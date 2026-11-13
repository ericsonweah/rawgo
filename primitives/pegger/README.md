# `github.com/ericsonweah/rawgo/primitives/pegger`

Zero-dependency **Bryan Ford Parsing Expression Grammar (`PEG`) Packrat Memoized Parser, Ordered Choice (`/`), Syntactic Predicates (`&e`, `!e`), Linear-Time $O(N)$ Memoization Table & Left-Recursion Detector** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Parsing Expression Grammar (Ford, POPL 2004)**:
   - Unlike Context-Free Grammars (CFGs), PEGs are unambiguous by construction due to prioritized **ordered choice** $e_1 / e_2$: if $e_1$ succeeds at input position $p$, $e_2$ is never evaluated.
   - Supports unlimited-lookahead **syntactic predicates** (`&e` positive lookahead and `!e` negative lookahead) that consume zero input characters, enabling recognition of non-context-free languages such as $L = \{a^n b^n c^n \mid n \ge 1\}$ via `S <- &(A 'c') 'a'+ B !.`.
2. **Linear-Time $O(N)$ Packrat Memoization**:
   - Memoizes every `(RuleIndex, InputPos)` evaluation in a 2D table of size $|R| \times (|I|+1)$.
   - Guarantees that each non-terminal rule is evaluated at most once at any input offset, converting worst-case exponential backtracking into strict $O(|R| \cdot |I|)$ time and space.
3. **Left-Recursion Detection**:
   - Tracks active `(RuleIndex, InputPos)` frames on the call stack and flags direct or indirect left-recursion cycles deterministically.
