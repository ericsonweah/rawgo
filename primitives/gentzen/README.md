# github.com/ericsonweah/rawgo/primitives/gentzen

Zero-third-party-dependency standalone Go implementation of **Gerhard Gentzen's (1935) Propositional Sequent Calculus (`LK` & Intuitionistic `LJ`), Constructive `Hauptsatz` Cut-Elimination, Kripke Countermodels, and Shin'ichi Maehara / William Craig Logical Interpolation**:

- **Classical `LK` & Intuitionistic `LJ` Sequent Calculi**: Multi-succedent classical `LK` and single-succedent intuitionistic `LJ` ($|\Delta| \le 1$) proof search with independent bottom-up derivation verification, separating classical tautologies such as Peirce's Law $((P \to Q) \to P) \to P$ from intuitionistic validity via finite Kripke frame countermodels $(W, \le, V)$.
- **Constructive Gentzen `Hauptsatz` Cut-Elimination**: Height-preserving weakening, rule inversion, contraction, atomic permutation, and compound degree reduction constructively rewrite derivations containing `Cut` (including non-subformula lemmas) into cut-free proofs satisfying Gentzen's **Subformula Property**.
- **Maehara-Craig Logical Interpolation**: Extracts Craig interpolants $I$ directly from partitioned cut-free `LK` derivations such that $A \vdash I$, $I \vdash B$, and $\operatorname{Vars}(I) \subseteq \operatorname{Vars}(A) \cap \operatorname{Vars}(B)$.
