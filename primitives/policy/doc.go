// Package policy provides zero-third-party-dependency authorization, governance,
// and formal verification engines for Go services.
//
// Capabilities include Cedar-style entity-hierarchy ABAC with explicit
// forbid-overrides-permit semantics, canonical ROBDD symbolic policy equivalence
// and privilege-escalation synthesis, stratified Datalog/Rego fixpoint evaluation
// with derivation proof trees and HMAC-SHA256 signed bundles, lock-free cached
// deductive RBAC closure, CDCL (1-UIP + VSIDS) SAT guard consistency checking,
// change-freeze and quorum approval gates, and admission gatekeepers.
package policy
