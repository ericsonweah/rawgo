# `github.com/ericsonweah/rawgo/primitives/sessiontype`

Zero-dependency **Girard Intuitionistic Linear Logic (`ILL`) Sequent Prover**, **Honda–Yoshida–Carbone Multiparty Session Type Verifier** (duality, third-role branch mergeability, and deadlock-freedom exploration), Milner Strong Bisimulation ($\sim$) prover, and Hoare Communicating Sequential Processes (`CSP`) Trace/Stable-Failures refinement checker (`v0.2.0`) for RawGo.

## Highlights

- **Girard Intuitionistic Linear Logic (`ProveLinearSequent`)**: Dyadic sequent calculus ($\Gamma ; \Delta \vdash C$) over $\otimes, \multimap, \&, \oplus, \mathbf{1}, \top, \mathbf{0}, !A$ enforcing strict linear resource accounting (forbidding structural Weakening and Contraction on $\Delta$) with explicit proof trees and `weakening_resource_leak` vs. `contraction_double_spend` diagnostics.
- **Multiparty Branching Choreography Projection & Deadlock-Freedom (`VerifyMultipartyChoreography`, `VerifyMultipartyLocalSystem`)**: Projects branching `GlobalType` protocols onto local endpoints with Honda–Yoshida–Carbone choice-blindness mergeability checks and synchronous state-space deadlock verification.
- **Milner Bisimulation & Hoare CSP Refinement (`AreStronglyBisimilar`, `CheckFailuresRefinement`)**: Verifies process equivalence and stable-failures refinement.
