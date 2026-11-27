// Package access includes self-contained Why/How-provenance semiring explanation for RBAC/ABAC grants
// incorporated from github.com/ericsonweah/rawgo/primitives/provenance per RawGo's zero-dependency policy.
package access

import (
	"sort"
	"strings"
)

// AccessFactBinding represents an elementary policy assignment tagged with a provenance token.
type AccessFactBinding struct {
	Subject    string `json:"subject"`
	Role       string `json:"role"`
	Permission string `json:"permission"`
	RoleToken  string `json:"role_token"`
	PermToken  string `json:"perm_token"`
}

// AccessProvenanceExplanation holds the How-provenance polynomial and minimal Why-witness sets
// explaining why a subject holds a permission, plus counterfactual survival under token revocation.
type AccessProvenanceExplanation struct {
	Subject              string     `json:"subject"`
	Permission           string     `json:"permission"`
	Granted              bool       `json:"granted"`
	HowPolynomial        string     `json:"how_polynomial"`
	WhyWitnesses         [][]string `json:"why_witnesses"`
	SurvivesAfterRevoke  bool       `json:"survives_after_revoke"`
	PostRevokePolynomial string     `json:"post_revoke_polynomial"`
}

// ExplainAccessDecisionProvenance computes the N[X] How-provenance polynomial and Why-witness sets
// for (subject, permission) across role-permission bindings, and evaluates whether access survives
// after revoking revokedTokens.
func ExplainAccessDecisionProvenance(subject, permission string, bindings []AccessFactBinding, revokedTokens []string) *AccessProvenanceExplanation {
	revoked := make(map[string]bool, len(revokedTokens))
	for _, t := range revokedTokens {
		revoked[t] = true
	}

	var monomials []string
	var witnesses [][]string
	var survivingMons []string

	for _, b := range bindings {
		if b.Subject != subject || b.Permission != permission {
			continue
		}
		toks := []string{b.RoleToken, b.PermToken}
		sort.Strings(toks)
		mon := strings.Join(toks, "*")
		monomials = append(monomials, mon)
		witnesses = append(witnesses, toks)
		if !revoked[b.RoleToken] && !revoked[b.PermToken] {
			survivingMons = append(survivingMons, mon)
		}
	}

	sort.Strings(monomials)
	sort.Strings(survivingMons)

	howPoly := "0"
	if len(monomials) > 0 {
		howPoly = strings.Join(monomials, " + ")
	}
	postPoly := "0"
	if len(survivingMons) > 0 {
		postPoly = strings.Join(survivingMons, " + ")
	}

	return &AccessProvenanceExplanation{
		Subject:              subject,
		Permission:           permission,
		Granted:              len(monomials) > 0,
		HowPolynomial:        howPoly,
		WhyWitnesses:         witnesses,
		SurvivesAfterRevoke:  len(survivingMons) > 0,
		PostRevokePolynomial: postPoly,
	}
}
