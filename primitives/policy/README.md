# github.com/ericsonweah/rawgo/primitives/policy

Zero-dependency Policy-as-Code Rule Engine and Datalog/Rego-style declarative evaluator:

- **Datalog & Rego-Style Parser**: Parses facts, multi-clause rules (`head(X, Y) :- body1(X), not body2(Y), X != "guest".`), and `allow` / `deny[Reason]` admission rules.
- **Stratified Negation & Bottom-Up Fixpoint Evaluator**: Partitions rules into dependency strata, rejects negative cycles (`ErrUnstratifiableNegation`), and evaluates each stratum to fixpoint.
- **Decision Explanation Proof Trees**: Produces full derivation trees (`ProofNode`) showing which rules, facts, and variable bindings justified `Allowed` or `Denied`.
- **Cryptographically Signed Policy Bundles**: HMAC-SHA256 signed `Bundle` verification (`SignBundle`, `VerifyAndLoadBundle`) for zero-trust policy distribution.
