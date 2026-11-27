package access

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// ExportedPolicyFact represents a Datalog/Rego-compatible ground fact exported from
// an access Engine's RBAC, ABAC, and Zanzibar ReBAC snapshot or evaluation Request.
type ExportedPolicyFact struct {
	Predicate string   `json:"predicate"`
	Args      []string `json:"args"`
}

// String formats the fact as a canonical Datalog ground fact statement: pred("a", "b").
func (f ExportedPolicyFact) String() string {
	quoted := make([]string, len(f.Args))
	for i, a := range f.Args {
		escaped := strings.ReplaceAll(a, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		quoted[i] = `"` + escaped + `"`
	}
	return fmt.Sprintf("%s(%s).", f.Predicate, strings.Join(quoted, ", "))
}

// ExportPolicyFacts exports a tenant's active RBAC roles, role assignments, direct permission
// grants, Zanzibar ReBAC relationship tuples, and active delegations as Datalog ground facts
// along with a formatted Datalog source block.
func (e *Engine) ExportPolicyFacts(ctx context.Context, tenantID string) ([]ExportedPolicyFact, string, error) {
	snap, _, err := e.store.Snapshot(ctx, tenantID)
	if err != nil {
		return nil, "", err
	}
	now := e.cfg.Clock()
	var facts []ExportedPolicyFact

	roleNames := make([]string, 0, len(snap.Roles))
	for name := range snap.Roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)
	for _, name := range roleNames {
		role := snap.Roles[name]
		for _, perm := range role.Permissions {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "role_permission",
				Args:      []string{role.Name, perm},
			})
		}
		for _, deny := range role.DenyPermissions {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "role_deny_permission",
				Args:      []string{role.Name, deny},
			})
		}
		for _, parent := range role.Parents {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "role_inherits",
				Args:      []string{role.Name, parent},
			})
		}
	}

	subjIDs := make([]string, 0, len(snap.Assignments))
	for sid := range snap.Assignments {
		subjIDs = append(subjIDs, sid)
	}
	sort.Strings(subjIDs)
	for _, sid := range subjIDs {
		for _, a := range snap.Assignments[sid] {
			if !a.IsActiveAt(now) {
				continue
			}
			facts = append(facts, ExportedPolicyFact{
				Predicate: "has_role",
				Args:      []string{a.SubjectID, a.Role, a.Scope},
			})
		}
	}

	grantSubjs := make([]string, 0, len(snap.Grants))
	for sid := range snap.Grants {
		grantSubjs = append(grantSubjs, sid)
	}
	sort.Strings(grantSubjs)
	for _, sid := range grantSubjs {
		for _, g := range snap.Grants[sid] {
			if !g.IsActiveAt(now) {
				continue
			}
			pred := "permission_grant"
			if g.Effect == EffectDeny {
				pred = "permission_deny"
			}
			facts = append(facts, ExportedPolicyFact{
				Predicate: pred,
				Args:      []string{g.SubjectID, g.Permission, g.ResourceType, g.ResourceID},
			})
		}
	}

	objKeys := make([]string, 0, len(snap.TuplesByObj))
	for k := range snap.TuplesByObj {
		objKeys = append(objKeys, k)
	}
	sort.Strings(objKeys)
	for _, k := range objKeys {
		for _, t := range snap.TuplesByObj[k] {
			objRef := t.ResourceType + ":" + t.ResourceID
			subjRef := t.SubjectType + ":" + t.SubjectID
			if t.SubjectRelation != "" {
				subjRef += "#" + t.SubjectRelation
			}
			facts = append(facts, ExportedPolicyFact{
				Predicate: "rebac_tuple",
				Args:      []string{objRef, t.Relation, subjRef},
			})
		}
	}

	var b strings.Builder
	for i, f := range facts {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(f.String())
	}
	return facts, b.String(), nil
}

// ExportRequestFacts converts an access Request into Datalog-compatible ground facts.
func ExportRequestFacts(req Request) []ExportedPolicyFact {
	var facts []ExportedPolicyFact
	tenant := NormalizeTenant(req.Subject.TenantID)
	facts = append(facts,
		ExportedPolicyFact{Predicate: "request_subject", Args: []string{req.Subject.ID, tenant}},
		ExportedPolicyFact{Predicate: "request_action", Args: []string{req.Action}},
		ExportedPolicyFact{Predicate: "request_resource", Args: []string{req.Resource.Type, req.Resource.ID, req.Resource.OwnerID}},
	)
	for _, r := range req.Subject.Roles {
		facts = append(facts, ExportedPolicyFact{
			Predicate: "subject_role",
			Args:      []string{req.Subject.ID, r},
		})
	}
	if len(req.Subject.Attributes) > 0 {
		keys := make([]string, 0, len(req.Subject.Attributes))
		for k := range req.Subject.Attributes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "subject_attr",
				Args:      []string{req.Subject.ID, k, req.Subject.Attributes[k]},
			})
		}
	}
	if len(req.Resource.Attributes) > 0 {
		keys := make([]string, 0, len(req.Resource.Attributes))
		for k := range req.Resource.Attributes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "resource_attr",
				Args:      []string{req.Resource.Type + ":" + req.Resource.ID, k, req.Resource.Attributes[k]},
			})
		}
	}
	if len(req.Context) > 0 {
		keys := make([]string, 0, len(req.Context))
		for k := range req.Context {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			facts = append(facts, ExportedPolicyFact{
				Predicate: "context_attr",
				Args:      []string{k, req.Context[k]},
			})
		}
	}
	return facts
}

// RegisterDeclarativePolicyHook registers a wildcard PolicyFunc on the Engine that automatically
// exports tenant RBAC/ReBAC facts and Request facts and delegates evaluation to evaluator.
func (e *Engine) RegisterDeclarativePolicyHook(evaluator func(ctx context.Context, req Request, facts []ExportedPolicyFact) (Effect, string, error)) {
	if evaluator == nil {
		return
	}
	e.RegisterPolicy("*", "*", func(ctx context.Context, req Request) (Effect, string, error) {
		tenantFacts, _, err := e.ExportPolicyFacts(ctx, req.Subject.TenantID)
		if err != nil {
			return EffectError, "declarative_policy_export_error", err
		}
		reqFacts := ExportRequestFacts(req)
		allFacts := make([]ExportedPolicyFact, 0, len(tenantFacts)+len(reqFacts))
		allFacts = append(allFacts, tenantFacts...)
		allFacts = append(allFacts, reqFacts...)
		return evaluator(ctx, req, allFacts)
	})
}
