package smt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// FirewallRuleSpec describes a priority-ordered L3/L4 ingress policy rule encoded into DPLL(T) SMT.
type FirewallRuleSpec struct {
	RuleID      string `json:"rule_id"`
	Priority    int    `json:"priority"`
	SourceZone  string `json:"source_zone"` // "public", "mesh", "any"
	MinPort     int64  `json:"min_port"`
	MaxPort     int64  `json:"max_port"`
	RequireMTLS bool   `json:"require_mtls"`
	Action      string `json:"action"` // "ALLOW" or "DENY"
}

// IAMPolicyRuleSpec describes an RBAC / resource policy rule encoded into DPLL(T) SMT.
type IAMPolicyRuleSpec struct {
	RuleID     string `json:"rule_id"`
	Priority   int    `json:"priority"`
	MinRole    string `json:"min_role"`    // "viewer", "operator", "admin", "owner"
	ActionScope string `json:"action_scope"` // "*", "read_only", "privileged_admin"
	RequireMFA bool   `json:"require_mfa"`
	Effect     string `json:"effect"` // "ALLOW" or "DENY"
}

// PolicyReachabilitySpec bundles firewall and IAM rules (or a preset) for formal SMT verification.
type PolicyReachabilitySpec struct {
	PolicyName    string             `json:"policy_name"`
	Preset        string             `json:"preset,omitempty"`
	FirewallRules []FirewallRuleSpec `json:"firewall_rules,omitempty"`
	IAMRules      []IAMPolicyRuleSpec `json:"iam_rules,omitempty"`
}

// CounterexampleWitness represents a concrete SAT packet/principal assignment violating a safety theorem.
type CounterexampleWitness struct {
	TheoremID        string `json:"theorem_id"`
	SourceZone       string `json:"source_zone,omitempty"`
	DestPort         int64  `json:"dest_port,omitempty"`
	MTLSAuthenticated bool  `json:"mtls_authenticated"`
	PrincipalRole    string `json:"principal_role,omitempty"`
	TargetAction     string `json:"target_action,omitempty"`
	MFAPresent       bool   `json:"mfa_present"`
	MatchedAllowRule string `json:"matched_allow_rule"`
	ShadowedDenyRule string `json:"shadowed_deny_rule,omitempty"`
	Explanation      string `json:"explanation"`
}

// PolicyTheoremResult records the DPLL(T) UNSAT proof or SAT counterexample for one security property.
type PolicyTheoremResult struct {
	TheoremID           string                 `json:"theorem_id"`
	Title               string                 `json:"title"`
	SMTAssertion        string                 `json:"smt_assertion"`
	ProvenUnreachable   bool                   `json:"proven_unreachable"`
	Status              string                 `json:"status"` // "PROVEN_UNSAT" or "VIOLATED_SAT"
	DPLLCalls           int                    `json:"dpll_calls"`
	TheoryLemmasLearned int                    `json:"theory_lemmas_learned"`
	CertificateVerified bool                   `json:"certificate_verified"`
	Counterexample      *CounterexampleWitness `json:"counterexample,omitempty"`
}

// PolicyReachabilityReport summarizes formal SMT/CDCL firewall & IAM reachability verification.
type PolicyReachabilityReport struct {
	ProofID              string                `json:"proof_id"`
	PolicyName           string                `json:"policy_name"`
	Preset               string                `json:"preset"`
	FirewallRuleCount    int                   `json:"firewall_rule_count"`
	IAMRuleCount         int                   `json:"iam_rule_count"`
	TotalTheorems        int                   `json:"total_theorems"`
	ProvenCount          int                   `json:"proven_count"`
	ViolatedCount        int                   `json:"violated_count"`
	ShadowedDenyRules    []string              `json:"shadowed_deny_rules,omitempty"`
	TotalDPLLCalls       int                   `json:"total_dpll_calls"`
	TotalTheoryLemmas    int                   `json:"total_theory_lemmas"`
	Verdict              string                `json:"verdict"` // "PROVEN_ZERO_LEAKAGE" or "COUNTEREXAMPLE_FOUND"
	GatePassed           bool                  `json:"gate_passed"`
	Theorems             []PolicyTheoremResult `json:"theorems"`
	ProofDigestSHA256    string                `json:"proof_digest_sha256"`
	VerifiedAt           string                `json:"verified_at"`
}

func roleRank(role string) int64 {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return 4
	case "admin":
		return 3
	case "operator":
		return 2
	default:
		return 1 // viewer
	}
}

func rankToRoleName(rank int64) string {
	switch {
	case rank >= 4:
		return "owner"
	case rank == 3:
		return "admin"
	case rank == 2:
		return "operator"
	default:
		return "viewer"
	}
}

func defaultReachabilityPreset(preset string) ([]FirewallRuleSpec, []IAMPolicyRuleSpec, string) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "shadowed_public_db_ingress":
		return []FirewallRuleSpec{
				{RuleID: "fw-broad-ephemeral-allow", Priority: 10, SourceZone: "any", MinPort: 1024, MaxPort: 65535, RequireMTLS: false, Action: "ALLOW"},
				{RuleID: "fw-deny-postgres-public", Priority: 20, SourceZone: "public", MinPort: 5432, MaxPort: 5432, RequireMTLS: false, Action: "DENY"},
				{RuleID: "fw-deny-ssh-public", Priority: 30, SourceZone: "public", MinPort: 22, MaxPort: 22, RequireMTLS: false, Action: "DENY"},
			},
			[]IAMPolicyRuleSpec{
				{RuleID: "iam-deny-unmfa-priv", Priority: 10, MinRole: "viewer", ActionScope: "privileged_admin", RequireMFA: false, Effect: "DENY"},
				{RuleID: "iam-allow-admin-mfa", Priority: 20, MinRole: "admin", ActionScope: "privileged_admin", RequireMFA: true, Effect: "ALLOW"},
				{RuleID: "iam-allow-viewer-read", Priority: 30, MinRole: "viewer", ActionScope: "read_only", RequireMFA: false, Effect: "ALLOW"},
			}, "shadowed_public_db_ingress"

	case "wildcard_iam_escalation":
		return []FirewallRuleSpec{
				{RuleID: "fw-deny-public-sensitive", Priority: 10, SourceZone: "public", MinPort: 1, MaxPort: 10000, RequireMTLS: false, Action: "DENY"},
				{RuleID: "fw-allow-public-https", Priority: 5, SourceZone: "public", MinPort: 443, MaxPort: 443, RequireMTLS: false, Action: "ALLOW"},
				{RuleID: "fw-allow-mesh-mtls", Priority: 20, SourceZone: "mesh", MinPort: 1, MaxPort: 65535, RequireMTLS: true, Action: "ALLOW"},
			},
			[]IAMPolicyRuleSpec{
				{RuleID: "iam-legacy-wildcard-allow", Priority: 10, MinRole: "viewer", ActionScope: "*", RequireMFA: false, Effect: "ALLOW"},
				{RuleID: "iam-late-deny-viewer-priv", Priority: 20, MinRole: "viewer", ActionScope: "privileged_admin", RequireMFA: false, Effect: "DENY"},
			}, "wildcard_iam_escalation"

	default: // "zero_trust_hardened"
		return []FirewallRuleSpec{
				{RuleID: "fw-allow-public-https-443", Priority: 10, SourceZone: "public", MinPort: 443, MaxPort: 443, RequireMTLS: false, Action: "ALLOW"},
				{RuleID: "fw-allow-public-http-80", Priority: 15, SourceZone: "public", MinPort: 80, MaxPort: 80, RequireMTLS: false, Action: "ALLOW"},
				{RuleID: "fw-deny-public-all", Priority: 20, SourceZone: "public", MinPort: 1, MaxPort: 65535, RequireMTLS: false, Action: "DENY"},
				{RuleID: "fw-allow-mesh-mtls-rpc", Priority: 30, SourceZone: "mesh", MinPort: 9443, MaxPort: 9443, RequireMTLS: true, Action: "ALLOW"},
			},
			[]IAMPolicyRuleSpec{
				{RuleID: "iam-allow-admin-mfa-priv", Priority: 10, MinRole: "admin", ActionScope: "privileged_admin", RequireMFA: true, Effect: "ALLOW"},
				{RuleID: "iam-allow-viewer-read", Priority: 20, MinRole: "viewer", ActionScope: "read_only", RequireMFA: false, Effect: "ALLOW"},
			}, "zero_trust_hardened"
	}
}

// buildFirewallEncoding encodes first-match firewall ingress semantics into CNF + QF_IDL + QF_EUF:
//   ZERO = 0 (anchor), zone in {0=public, 1=mesh}, mtls in {0, 1}, port in [1..65535].
func checkPublicSensitivePortReachable(rules []FirewallRuleSpec, targetPort int64, portLabel string) (PolicyTheoremResult, error) {
	// Variables:
	// 1: zone_public (zone - ZERO <= 0 /\ ZERO - zone <= 0)
	// 2: mtls_off (mtls - ZERO <= 0 /\ ZERO - mtls <= 0)
	// 3: port_le_target (port - ZERO <= targetPort)
	// 4: port_ge_target (ZERO - port <= -targetPort)
	// 5: euf_sensitive_class: endpoint_class(port_sym) = sensitive_tier
	// For each rule i (0..R-1):
	//   base + 0: match_i
	//   base + 1: zone_match_i
	//   base + 2: mtls_match_i
	//   base + 3: port_min_i (ZERO - port <= -MinPort)
	//   base + 4: port_max_i (port - ZERO <= MaxPort)
	//   base + 5: hit_first_i (match_i /\ !match_0 /\ ... /\ !match_{i-1})

	numRules := len(rules)
	nextVar := 6
	var clauses [][]int
	var idl []IDLAtom
	euf := []EUFAtom{
		{Var: 5, LHS: App("tier", Const(portLabel)), RHS: Const("sensitive_plane")},
	}

	idl = append(idl,
		IDLAtom{Var: 1, X: "zone", Y: "ZERO", Bound: 0},
		IDLAtom{Var: 2, X: "mtls", Y: "ZERO", Bound: 0},
		IDLAtom{Var: 3, X: "port", Y: "ZERO", Bound: targetPort},
		IDLAtom{Var: 4, X: "ZERO", Y: "port", Bound: -targetPort},
	)
	// Assert packet comes from public internet (zone=0), without mTLS (mtls=0), targeting targetPort.
	clauses = append(clauses, []int{1}, []int{2}, []int{3}, []int{4}, []int{5})
	// Also bound zone >= 0 and mtls >= 0 via helper vars:
	vZoneNonNeg := nextVar
	nextVar++
	vMTLSNonNeg := nextVar
	nextVar++
	idl = append(idl,
		IDLAtom{Var: vZoneNonNeg, X: "ZERO", Y: "zone", Bound: 0},
		IDLAtom{Var: vMTLSNonNeg, X: "ZERO", Y: "mtls", Bound: 0},
	)
	clauses = append(clauses, []int{vZoneNonNeg}, []int{vMTLSNonNeg})

	matchVars := make([]int, numRules)
	var allowHitVars []int
	hitRuleByVar := make(map[int]string)

	for i, r := range rules {
		mVar := nextVar
		zVar := nextVar + 1
		mtVar := nextVar + 2
		pMinVar := nextVar + 3
		pMaxVar := nextVar + 4
		hitVar := nextVar + 5
		nextVar += 6
		matchVars[i] = mVar

		// Zone predicate under public packet (zone=0):
		switch strings.ToLower(strings.TrimSpace(r.SourceZone)) {
		case "mesh":
			// Requires zone >= 1: ZERO - zone <= -1
			idl = append(idl, IDLAtom{Var: zVar, X: "ZERO", Y: "zone", Bound: -1})
		default: // "public" or "any" matches zone == 0: zone - ZERO <= 1
			idl = append(idl, IDLAtom{Var: zVar, X: "zone", Y: "ZERO", Bound: 1})
		}

		if r.RequireMTLS {
			// Requires mtls >= 1: ZERO - mtls <= -1
			idl = append(idl, IDLAtom{Var: mtVar, X: "ZERO", Y: "mtls", Bound: -1})
		} else {
			idl = append(idl, IDLAtom{Var: mtVar, X: "mtls", Y: "ZERO", Bound: 1})
		}

		idl = append(idl,
			IDLAtom{Var: pMinVar, X: "ZERO", Y: "port", Bound: -r.MinPort},
			IDLAtom{Var: pMaxVar, X: "port", Y: "ZERO", Bound: r.MaxPort},
		)

		// Equivalence: mVar <-> (zVar /\ mtVar /\ pMinVar /\ pMaxVar)
		clauses = append(clauses,
			[]int{-mVar, zVar},
			[]int{-mVar, mtVar},
			[]int{-mVar, pMinVar},
			[]int{-mVar, pMaxVar},
			[]int{mVar, -zVar, -mtVar, -pMinVar, -pMaxVar},
		)

		// hitVar -> mVar and hitVar -> !matchVars[j] for j < i
		clauses = append(clauses, []int{-hitVar, mVar})
		backClause := []int{hitVar, -mVar}
		for j := 0; j < i; j++ {
			clauses = append(clauses, []int{-hitVar, -matchVars[j]})
			backClause = append(backClause, matchVars[j])
		}
		clauses = append(clauses, backClause)

		if strings.EqualFold(strings.TrimSpace(r.Action), "ALLOW") {
			allowHitVars = append(allowHitVars, hitVar)
			hitRuleByVar[hitVar] = r.RuleID
		}
	}

	if len(allowHitVars) == 0 {
		// Unsatisfiable: add contradictory unit clauses on fresh variable
		vFalse := nextVar
		nextVar++
		clauses = append(clauses, []int{vFalse}, []int{-vFalse})
	} else {
		clauses = append(clauses, allowHitVars)
	}

	res, err := Solve(FormulaRequest{
		Name:     "fw-unauth-port-" + portLabel,
		NumVars:  nextVar - 1,
		Clauses:  clauses,
		IDLAtoms: idl,
		EUFAtoms: euf,
	})
	if err != nil {
		return PolicyTheoremResult{}, err
	}

	thm := PolicyTheoremResult{
		TheoremID:           "THM_FW_" + strings.ToUpper(portLabel),
		Title:               fmt.Sprintf("Zero Unauthenticated Public Ingress to %s (TCP/%d)", portLabel, targetPort),
		SMTAssertion:        fmt.Sprintf("UNSAT(zone = public /\\ mtls = 0 /\\ dst_port = %d /\\ FirewallDecision = ALLOW)", targetPort),
		ProvenUnreachable:   !res.Satisfiable,
		DPLLCalls:           res.DPLLCalls,
		TheoryLemmasLearned: res.TheoryLemmasLearned,
		CertificateVerified: res.CertificateVerified,
	}
	if !res.Satisfiable {
		thm.Status = "PROVEN_UNSAT"
		return thm, nil
	}

	thm.Status = "VIOLATED_SAT"
	matchedRule := "fw-allow"
	for hv, rid := range hitRuleByVar {
		if res.BoolModel[hv] {
			matchedRule = rid
			break
		}
	}
	var shadowed string
	for _, r := range rules {
		if strings.EqualFold(r.Action, "DENY") && targetPort >= r.MinPort && targetPort <= r.MaxPort {
			shadowed = r.RuleID
			break
		}
	}
	portVal := targetPort
	if z, ok := res.IntModel["ZERO"]; ok {
		if p, okP := res.IntModel["port"]; okP {
			portVal = p - z
		}
	}
	thm.Counterexample = &CounterexampleWitness{
		TheoremID:         thm.TheoremID,
		SourceZone:        "public (0.0.0.0/0)",
		DestPort:          portVal,
		MTLSAuthenticated: false,
		MatchedAllowRule:  matchedRule,
		ShadowedDenyRule:  shadowed,
		Explanation:       fmt.Sprintf("Packet (zone=public, mtls=0, dst_port=%d) matched %s before %s could deny it.", portVal, matchedRule, defaultIfEmpty(shadowed, "default-deny")),
	}
	return thm, nil
}

func checkIAMTheorem(rules []IAMPolicyRuleSpec, theoremID, title, assertion string, maxRoleRank int64, forceNoMFA bool) (PolicyTheoremResult, error) {
	// Variables:
	// 1: role_upper (role - ZERO <= maxRoleRank)
	// 2: role_lower (ZERO - role <= -1)
	// 3: action_priv_lo (ZERO - act <= -2)  [act=2 represents privileged_admin]
	// 4: action_priv_hi (act - ZERO <= 2)
	// 5: mfa_bound
	nextVar := 6
	var clauses [][]int
	idl := []IDLAtom{
		{Var: 1, X: "role", Y: "ZERO", Bound: maxRoleRank},
		{Var: 2, X: "ZERO", Y: "role", Bound: -1},
		{Var: 3, X: "ZERO", Y: "act", Bound: -2},
		{Var: 4, X: "act", Y: "ZERO", Bound: 2},
	}
	if forceNoMFA {
		idl = append(idl, IDLAtom{Var: 5, X: "mfa", Y: "ZERO", Bound: 0})
	} else {
		idl = append(idl, IDLAtom{Var: 5, X: "mfa", Y: "ZERO", Bound: 1})
	}
	vMFANonNeg := nextVar
	nextVar++
	idl = append(idl, IDLAtom{Var: vMFANonNeg, X: "ZERO", Y: "mfa", Bound: 0})
	clauses = append(clauses, []int{1}, []int{2}, []int{3}, []int{4}, []int{5}, []int{vMFANonNeg})

	matchVars := make([]int, len(rules))
	var allowHitVars []int
	hitRuleByVar := make(map[int]string)

	for i, r := range rules {
		mVar := nextVar
		rMinVar := nextVar + 1
		aScopeVar := nextVar + 2
		mfaReqVar := nextVar + 3
		hitVar := nextVar + 4
		nextVar += 5
		matchVars[i] = mVar

		reqRank := roleRank(r.MinRole)
		idl = append(idl, IDLAtom{Var: rMinVar, X: "ZERO", Y: "role", Bound: -reqRank})

		switch strings.ToLower(strings.TrimSpace(r.ActionScope)) {
		case "read_only":
			// Matches act <= 1
			idl = append(idl, IDLAtom{Var: aScopeVar, X: "act", Y: "ZERO", Bound: 1})
		default: // "*" or "privileged_admin" matches act == 2
			idl = append(idl, IDLAtom{Var: aScopeVar, X: "act", Y: "ZERO", Bound: 2})
		}

		if r.RequireMFA {
			idl = append(idl, IDLAtom{Var: mfaReqVar, X: "ZERO", Y: "mfa", Bound: -1})
		} else {
			idl = append(idl, IDLAtom{Var: mfaReqVar, X: "mfa", Y: "ZERO", Bound: 1})
		}

		clauses = append(clauses,
			[]int{-mVar, rMinVar},
			[]int{-mVar, aScopeVar},
			[]int{-mVar, mfaReqVar},
			[]int{mVar, -rMinVar, -aScopeVar, -mfaReqVar},
		)

		clauses = append(clauses, []int{-hitVar, mVar})
		backClause := []int{hitVar, -mVar}
		for j := 0; j < i; j++ {
			clauses = append(clauses, []int{-hitVar, -matchVars[j]})
			backClause = append(backClause, matchVars[j])
		}
		clauses = append(clauses, backClause)

		if strings.EqualFold(strings.TrimSpace(r.Effect), "ALLOW") {
			allowHitVars = append(allowHitVars, hitVar)
			hitRuleByVar[hitVar] = r.RuleID
		}
	}

	if len(allowHitVars) == 0 {
		vFalse := nextVar
		nextVar++
		clauses = append(clauses, []int{vFalse}, []int{-vFalse})
	} else {
		clauses = append(clauses, allowHitVars)
	}

	res, err := Solve(FormulaRequest{
		Name:     strings.ToLower(theoremID),
		NumVars:  nextVar - 1,
		Clauses:  clauses,
		IDLAtoms: idl,
	})
	if err != nil {
		return PolicyTheoremResult{}, err
	}

	thm := PolicyTheoremResult{
		TheoremID:           theoremID,
		Title:               title,
		SMTAssertion:        assertion,
		ProvenUnreachable:   !res.Satisfiable,
		DPLLCalls:           res.DPLLCalls,
		TheoryLemmasLearned: res.TheoryLemmasLearned,
		CertificateVerified: res.CertificateVerified,
	}
	if !res.Satisfiable {
		thm.Status = "PROVEN_UNSAT"
		return thm, nil
	}

	thm.Status = "VIOLATED_SAT"
	matchedRule := "iam-allow"
	for hv, rid := range hitRuleByVar {
		if res.BoolModel[hv] {
			matchedRule = rid
			break
		}
	}
	var shadowed string
	for _, r := range rules {
		if strings.EqualFold(r.Effect, "DENY") {
			shadowed = r.RuleID
			break
		}
	}
	obsRank := int64(1)
	obsMFA := int64(0)
	if z, ok := res.IntModel["ZERO"]; ok {
		if rk, okR := res.IntModel["role"]; okR {
			obsRank = rk - z
		}
		if mf, okM := res.IntModel["mfa"]; okM {
			obsMFA = mf - z
		}
	}
	roleName := rankToRoleName(obsRank)
	thm.Counterexample = &CounterexampleWitness{
		TheoremID:        theoremID,
		PrincipalRole:    roleName,
		TargetAction:     "vault.unseal / production.cutover",
		MFAPresent:       obsMFA >= 1,
		MatchedAllowRule: matchedRule,
		ShadowedDenyRule: shadowed,
		Explanation:      fmt.Sprintf("Principal (role=%s, mfa=%t) obtained ALLOW on privileged_admin via %s.", roleName, obsMFA >= 1, matchedRule),
	}
	return thm, nil
}

func defaultIfEmpty(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// VerifyFirewallAndIAMReachability encodes network firewall and RBAC IAM rules into DPLL(T)
// (CNF + QF_IDL + QF_EUF) and proves unreachability or synthesizes exact SAT counterexamples.
func VerifyFirewallAndIAMReachability(spec PolicyReachabilitySpec) (*PolicyReachabilityReport, error) {
	fwRules := spec.FirewallRules
	iamRules := spec.IAMRules
	preset := strings.TrimSpace(spec.Preset)
	if len(fwRules) == 0 && len(iamRules) == 0 {
		var resolved string
		fwRules, iamRules, resolved = defaultReachabilityPreset(preset)
		preset = resolved
	} else if preset == "" {
		preset = "custom_policy"
	}
	name := strings.TrimSpace(spec.PolicyName)
	if name == "" {
		name = "zero-trust-perimeter-" + preset
	}

	t1, err := checkPublicSensitivePortReachable(fwRules, 5432, "postgres_5432")
	if err != nil {
		return nil, err
	}
	t2, err := checkPublicSensitivePortReachable(fwRules, 9443, "agent_rpc_9443")
	if err != nil {
		return nil, err
	}
	t3, err := checkIAMTheorem(
		iamRules,
		"THM_IAM_NO_ESCALATION",
		"No Viewer/Operator Escalation to Privileged Admin Operations",
		"UNSAT(role <= operator /\\ action = privileged_admin /\\ IAMDecision = ALLOW)",
		2,
		false,
	)
	if err != nil {
		return nil, err
	}
	t4, err := checkIAMTheorem(
		iamRules,
		"THM_IAM_MFA_REQUIRED",
		"Privileged Production Mutation Enforces Hardware/TOTP MFA",
		"UNSAT(mfa = 0 /\\ action = privileged_admin /\\ IAMDecision = ALLOW)",
		4,
		true,
	)
	if err != nil {
		return nil, err
	}

	theorems := []PolicyTheoremResult{t1, t2, t3, t4}
	proven := 0
	violated := 0
	dpllSum := 0
	lemmaSum := 0
	shadowSet := make(map[string]struct{})
	var shadowList []string

	for _, thm := range theorems {
		dpllSum += thm.DPLLCalls
		lemmaSum += thm.TheoryLemmasLearned
		if thm.ProvenUnreachable {
			proven++
		} else {
			violated++
			if thm.Counterexample != nil && thm.Counterexample.ShadowedDenyRule != "" {
				if _, seen := shadowSet[thm.Counterexample.ShadowedDenyRule]; !seen {
					shadowSet[thm.Counterexample.ShadowedDenyRule] = struct{}{}
					shadowList = append(shadowList, thm.Counterexample.ShadowedDenyRule)
				}
			}
		}
	}

	verdict := "PROVEN_ZERO_LEAKAGE"
	gatePassed := violated == 0
	if !gatePassed {
		verdict = "COUNTEREXAMPLE_FOUND"
	}

	now := time.Now().UTC()
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%d|%s",
		name, preset, len(fwRules), len(iamRules), proven, violated, now.Format(time.RFC3339Nano))))

	return &PolicyReachabilityReport{
		ProofID:           "smt_" + hex.EncodeToString(digest[:6]),
		PolicyName:        name,
		Preset:            preset,
		FirewallRuleCount: len(fwRules),
		IAMRuleCount:      len(iamRules),
		TotalTheorems:     len(theorems),
		ProvenCount:       proven,
		ViolatedCount:     violated,
		ShadowedDenyRules: shadowList,
		TotalDPLLCalls:    dpllSum,
		TotalTheoryLemmas: lemmaSum,
		Verdict:           verdict,
		GatePassed:        gatePassed,
		Theorems:          theorems,
		ProofDigestSHA256: hex.EncodeToString(digest[:]),
		VerifiedAt:        now.Format(time.RFC3339),
	}, nil
}
