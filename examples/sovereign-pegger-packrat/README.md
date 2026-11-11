# Sovereign Packrat PEG Non-Context-Free Protocol Parser & String Verification Lab (Flagship #89)

Unites seven standalone RawGo primitives with zero third-party dependencies:
- `primitives/pegger`: Bryan Ford's O(N) Packrat PEG parser with syntactic predicates (`&e`, `!e`) recognizing $L = \{a^n b^n c^n \mid n \ge 1\}$.
- `primitives/analyzer`: Embedded `EvaluatePackratPEGGrammar` companion verification bridge.
- `primitives/earley`: Jay Earley CFG chart parser contrasting ambiguous Catalan derivation forests against deterministic PEG ordered choice.
- `primitives/ukkonen`: Online O(N) compressed suffix tree and Rubinchik-Shur palindromic Eertree.
- `primitives/live`: RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `SplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, and Zenith v0.4.
- `primitives/router` & `primitives/view`: HTTP routing and CSP import-map hash generation.
