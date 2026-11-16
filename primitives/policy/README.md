# `github.com/ericsonweah/rawgo/primitives/policy` (`v0.2.0`)

Zero-dependency Policy-as-Code Rule Engine: Cedar-style Entity-Hierarchy ABAC, Symbolic ROBDD Policy Equivalence & Privilege-Escalation Synthesis, Stratified Datalog/Rego, CDCL Guard SAT, and Game-Theoretic Minimax Posture.

## Capabilities (`v0.2.0`)
- **Cedar-Style `permit` / `forbid` Entity-Hierarchy ABAC Engine (`EvaluateCedar`)**:
  - Evaluates transitive entity-hierarchy DAG memberships (`principal in Group::"..."`, `resource in AccountFolder::"..."`, `action in [...]`), rich `when` / `unless` attribute guards (`==`, `!=`, `<`, `<=`, `>`, `>=`, `contains`, `has`, cross-entity `CedarAttrRef`), default-deny, and explicit **`forbid`-overrides-`permit`** semantics with `DeterminingPolicyIDs` and diagnostics.
- **Symbolic Canonical ROBDD Policy Equivalence & Privilege-Escalation Synthesis (`DiffCedarPoliciesSymbolic`)**:
  - Native self-contained ROBDD compiler inside `primitives/policy` (zero sibling imports) lowering two `CedarPolicySet`s ($P_{\text{old}}, P_{\text{new}}$) over finite-domain entity hierarchies and interval-partitioned context attributes into canonical ROBDDs.
  - Proves exact semantic equivalence ($P_{\text{old}} \equiv P_{\text{new}}$ in $O(1)$ root node ID equality) or synthesizes concrete `NewlyPermitted` ($P_{\text{new}} \land \neg P_{\text{old}}$) and `NewlyRevoked` ($P_{\text{old}} \land \neg P_{\text{new}}$) `EscalationWitness` requests cross-verified via `EvaluateCedar`.
- **v0.1 Foundations Preserved**:
  - Stratified Datalog & Rego-style bottom-up fixpoint evaluator (`ParseProgram`, `Engine.Evaluate`) with derivation `ProofNode` trees, HMAC-SHA256 signed `Bundle` distribution, `DatalogRBACReasoner`, `VerifyPolicyGuardConsistencyCDCL`, and `ComputeMinimaxSecurityPosture`.
