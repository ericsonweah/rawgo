package datalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// DeductiveAuthzSpec configures stratified semi-naive Datalog authorization, Magic-Sets demand
// specialization, N[X] provenance polynomial lineage, and Berge minimal revocation cut-set synthesis.
type DeductiveAuthzSpec struct {
	PolicyLabel string `json:"policy_label"`
	Preset      string `json:"preset"` // "transitive_jit_delegation_allow", "suspended_principal_stratified_deny", "sod_toxic_combination_block"
	Principal   string `json:"principal,omitempty"`
	Action      string `json:"action,omitempty"`
	Resource    string `json:"resource,omitempty"`
}

// ProvenanceFactLineage maps a provenance semiring variable ("e1", "e2", ...) back to its human-readable EDB fact.
type ProvenanceFactLineage struct {
	Tag      string `json:"tag"`
	FactAtom string `json:"fact_atom"`
}

// DeductiveAuthzReport summarizes stratified semi-naive authorization, N[X] Why-provenance, and minimal revocation cut-sets.
type DeductiveAuthzReport struct {
	EvaluationID            string                  `json:"evaluation_id"`
	PolicyLabel             string                  `json:"policy_label"`
	Preset                  string                  `json:"preset"`
	Principal               string                  `json:"principal"`
	Action                  string                  `json:"action"`
	Resource                string                  `json:"resource"`
	QueryGoal               string                  `json:"query_goal"`
	Authorized              bool                    `json:"authorized"`
	StrataCount             int                     `json:"strata_count"`
	FixpointIterations      int                     `json:"fixpoint_iterations"`
	BaseEDBFacts            int                     `json:"base_edb_facts"`
	DerivedIDBFacts         int                     `json:"derived_idb_facts"`
	DifferentialJoinSteps   int                     `json:"differential_join_steps"`
	MagicAdornedGoal        string                  `json:"magic_adorned_goal"`
	MagicPredicatesCount    int                     `json:"magic_predicates_count"`
	ProvenancePolynomial    string                  `json:"provenance_polynomial"`
	MinimalWitnessSets      [][]string              `json:"minimal_witness_sets,omitempty"`
	MinimalRevocationCuts   [][]string              `json:"minimal_revocation_cuts,omitempty"`
	TaggedEDBLineage        []ProvenanceFactLineage `json:"tagged_edb_lineage"`
	BlockingNegationReasons []string                `json:"blocking_negation_reasons,omitempty"`
	Verdict                 string                  `json:"verdict"` // "ALLOW_PROVENANCE_CERTIFIED", "DENY_STRATIFIED_NEGATION", "DENY_SOD_CONFLICT"
	ProofDigestSHA256       string                  `json:"proof_digest_sha256"`
}

// EvaluateDeductiveAuthzProvenance evaluates multi-hop RBAC + delegation + stratified negation rules,
// explains positive grants via N[X] provenance polynomials + Berge minimal revocation cut-sets,
// and explains denials via stratified negation blockers.
func EvaluateDeductiveAuthzProvenance(spec DeductiveAuthzSpec) (*DeductiveAuthzReport, error) {
	label := strings.TrimSpace(spec.PolicyLabel)
	if label == "" {
		label = "tenant-zero-trust-rbac-v23"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "transitive_jit_delegation_allow"
	}

	prog := NewStratifiedProgram()
	var lineage []ProvenanceFactLineage
	addFact := func(tag, pred string, args ...string) error {
		if err := prog.AddTaggedFact(tag, pred, args...); err != nil {
			return err
		}
		quoted := make([]string, len(args))
		for i, a := range args {
			quoted[i] = fmt.Sprintf("%q", a)
		}
		lineage = append(lineage, ProvenanceFactLineage{
			Tag:      tag,
			FactAtom: fmt.Sprintf("%s(%s)", pred, strings.Join(quoted, ", ")),
		})
		return nil
	}

	// Stratified Deductive RBAC + Transitive Group + JIT Delegation + Separation-of-Duties Rules:
	// Stratum 0: member_trans, role_inherits, has_role, jit_grant, sod_conflict
	// Stratum 1 (Negation over Stratum 0): effective_grant, can_access
	rulesSrc := `
member_trans(U, G) :- group_member(U, G).
member_trans(U, G2) :- member_trans(U, G1), group_parent(G1, G2).
role_inherits(R, R2) :- role_edge(R, R2).
role_inherits(R, R3) :- role_inherits(R, R2), role_edge(R2, R3).
has_role(U, R) :- direct_role(U, R).
has_role(U, R) :- member_trans(U, G), group_role(G, R).
has_role(U, R2) :- has_role(U, R1), role_inherits(R1, R2).
sod_conflict(U, Res) :- release_author(U, Res), release_approver(U, Res).
effective_path(U, Act, Res) :- has_role(U, R), role_perm(R, Act, Res).
effective_path(U, Act, Res) :- delegated_by(Delegate, U, Res), direct_role(Delegate, "owner"), jit_ticket(U, Act, Res).
can_access(U, Act, Res) :- effective_path(U, Act, Res), not suspended(U), not sod_conflict(U, Res).
`
	if err := prog.LoadProgram(rulesSrc); err != nil {
		return nil, err
	}

	principal := strings.TrimSpace(spec.Principal)
	action := strings.TrimSpace(spec.Action)
	resource := strings.TrimSpace(spec.Resource)
	if action == "" {
		action = "deploy_cutover"
	}
	if resource == "" {
		resource = "env:prod-payments"
	}

	switch preset {
	case "transitive_jit_delegation_allow":
		if principal == "" {
			principal = "sre-oncall@firstprinciple.io"
		}
		// Path 1: sre-oncall -> group:platform-oncall -> group:core-infra -> role:release_captain -> deploy_cutover
		_ = addFact("f1_member", "group_member", principal, "group:platform-oncall")
		_ = addFact("f2_parent", "group_parent", "group:platform-oncall", "group:core-infra")
		_ = addFact("f3_grole", "group_role", "group:core-infra", "role:release_captain")
		_ = addFact("f4_perm", "role_perm", "role:release_captain", action, resource)
		// Path 2 (Independent Redundant Witness!): owner delegation + active JIT ticket
		_ = addFact("f5_owner", "direct_role", "founder@firstprinciple.io", "owner")
		_ = addFact("f6_deleg", "delegated_by", "founder@firstprinciple.io", principal, resource)
		_ = addFact("f7_jit", "jit_ticket", principal, action, resource)
	case "suspended_principal_stratified_deny":
		if principal == "" {
			principal = "contractor-07@partner.example"
		}
		_ = addFact("f1_member", "group_member", principal, "group:platform-oncall")
		_ = addFact("f2_grole", "group_role", "group:platform-oncall", "role:release_captain")
		_ = addFact("f3_perm", "role_perm", "role:release_captain", action, resource)
		_ = addFact("f4_susp", "suspended", principal)
	case "sod_toxic_combination_block":
		if principal == "" {
			principal = "release-lead@firstprinciple.io"
		}
		_ = addFact("f1_role", "direct_role", principal, "role:release_captain")
		_ = addFact("f2_perm", "role_perm", "role:release_captain", action, resource)
		_ = addFact("f3_author", "release_author", principal, resource)
		_ = addFact("f4_approver", "release_approver", principal, resource)
	default:
		return nil, fmt.Errorf("datalog: unsupported deductive authz preset %q", preset)
	}

	stats, err := prog.EvaluateSemiNaive()
	if err != nil {
		return nil, err
	}

	goal := Atom{
		Predicate: "can_access",
		Terms: []Term{
			{Value: principal, IsVariable: false},
			{Value: action, IsVariable: false},
			{Value: resource, IsVariable: false},
		},
	}

	// Goal-directed Magic Sets specialization check
	magicGoalStr := goal.Key()
	magicPredCnt := 0
	if magicProg, mErr := RewriteMagicSets(prog, goal); mErr == nil && magicProg.MagicInfo != nil {
		magicGoalStr = magicProg.MagicInfo.AdornedGoal.Key()
		magicPredCnt = len(magicProg.MagicInfo.MagicPredicates)
	}

	why := prog.ExplainWhyProvenance("can_access", []string{principal, action, resource})
	authorized := why.Found

	var revocationCuts [][]string
	if authorized && len(why.MinimalWitnessSets) > 0 {
		// Map unique provenance tags across minimal witness derivations to indices 0..k-1
		tagIdx := make(map[string]int)
		var idxToTag []string
		cores := make([][]int, 0, len(why.MinimalWitnessSets))
		for _, ws := range why.MinimalWitnessSets {
			var core []int
			for _, tag := range ws {
				idx, ok := tagIdx[tag]
				if !ok && len(idxToTag) < 20 {
					idx = len(idxToTag)
					tagIdx[tag] = idx
					idxToTag = append(idxToTag, tag)
					ok = true
				}
				if ok {
					core = append(core, idx)
				}
			}
			if len(core) > 0 {
				cores = append(cores, core)
			}
		}
		if len(idxToTag) > 0 && len(cores) > 0 {
			if hitRep, hErr := ComputeMinimalDiagnosisHittingSets(len(idxToTag), cores); hErr == nil {
				for _, cut := range hitRep.MinimalDiagnoses {
					names := make([]string, len(cut))
					for i, ci := range cut {
						names[i] = idxToTag[ci]
					}
					sort.Strings(names)
					revocationCuts = append(revocationCuts, names)
				}
			}
		}
	}

	var negBlockers []string
	verdict := "ALLOW_PROVENANCE_CERTIFIED"
	if !authorized {
		suspWhy := prog.ExplainWhyProvenance("suspended", []string{principal})
		sodWhy := prog.ExplainWhyProvenance("sod_conflict", []string{principal, resource})
		if sodWhy.Found {
			verdict = "DENY_SOD_CONFLICT"
			negBlockers = append(negBlockers, fmt.Sprintf("not sod_conflict(%q, %q) violated via %s", principal, resource, sodWhy.PolynomialString))
		} else if suspWhy.Found {
			verdict = "DENY_STRATIFIED_NEGATION"
			negBlockers = append(negBlockers, fmt.Sprintf("not suspended(%q) violated via %s", principal, suspWhy.PolynomialString))
		} else {
			verdict = "DENY_STRATIFIED_NEGATION"
			negBlockers = append(negBlockers, "no positive derivation path satisfied effective_path(Principal, Action, Resource)")
		}
	}

	digestIn := fmt.Sprintf("%s|%s|%s|%t|%s|%s",
		label, preset, goal.Key(), authorized, why.PolynomialString, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &DeductiveAuthzReport{
		EvaluationID:            "dlg_" + digestHex[:12],
		PolicyLabel:             label,
		Preset:                  preset,
		Principal:               principal,
		Action:                  action,
		Resource:                resource,
		QueryGoal:               goal.Key(),
		Authorized:              authorized,
		StrataCount:             stats.StrataCount,
		FixpointIterations:      stats.TotalIterations,
		BaseEDBFacts:            stats.BaseEDBFacts,
		DerivedIDBFacts:         stats.DerivedIDBFacts,
		DifferentialJoinSteps:   stats.DifferentialJoinSteps,
		MagicAdornedGoal:        magicGoalStr,
		MagicPredicatesCount:    magicPredCnt,
		ProvenancePolynomial:    why.PolynomialString,
		MinimalWitnessSets:      why.MinimalWitnessSets,
		MinimalRevocationCuts:   revocationCuts,
		TaggedEDBLineage:        lineage,
		BlockingNegationReasons: negBlockers,
		Verdict:                 verdict,
		ProofDigestSHA256:       digestHex,
	}, nil
}
