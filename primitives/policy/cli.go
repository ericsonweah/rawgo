package policy

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

type policySelfTestReport struct {
	OK        bool            `json:"ok"`
	Primitive string          `json:"primitive"`
	Checks    map[string]bool `json:"checks"`
	Error     string          `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-policy CLI with deterministic exit codes
// (0 = success, 1 = check/runtime failure, 2 = invalid usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printPolicyUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printPolicyUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "rawgo-policy %s\n", Version)
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit machine-readable JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			_, _ = fmt.Fprintf(stderr, "rawgo-policy self-test: unexpected arguments %v\n", fs.Args())
			return 2
		}
		rep := runPolicySelfTest(ctx)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			_ = enc.Encode(rep)
		} else if rep.OK {
			_, _ = fmt.Fprintf(stdout, "rawgo-policy self-test: ok (%d checks passed)\n", len(rep.Checks))
		} else {
			_, _ = fmt.Fprintf(stderr, "rawgo-policy self-test failed: %s\n", rep.Error)
		}
		if !rep.OK {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-policy: unknown subcommand %q\n", args[0])
		printPolicyUsage(stderr)
		return 2
	}
}

func printPolicyUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-policy <command> [flags]")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify Cedar ABAC forbid-overrides-permit, DatalogRBACReasoner, and CDCL SAT")
	_, _ = fmt.Fprintln(w, "  version              Print version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help")
}

func runPolicySelfTest(ctx context.Context) policySelfTestReport {
	checks := make(map[string]bool, 3)
	fail := func(err error) policySelfTestReport {
		return policySelfTestReport{
			OK:        false,
			Primitive: "policy",
			Checks:    checks,
			Error:     err.Error(),
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// 1. EvaluateCedar ABAC with forbid-overrides-permit
	grp := NewCedarUID("Group", "ops")
	alice := NewCedarUID("User", "alice")
	bob := NewCedarUID("User", "bob")
	act := NewCedarUID("Action", "deploy")
	res := NewCedarUID("Service", "payments")
	entities := []CedarEntity{
		{UID: grp},
		{UID: alice, Parents: []CedarEntityUID{grp}, Attributes: map[string]any{"mfa": true}},
		{UID: bob, Parents: []CedarEntityUID{grp}, Attributes: map[string]any{"mfa": true, "suspended": true}},
		{UID: act},
		{UID: res},
	}
	ps := CedarPolicySet{
		Policies: []CedarPolicy{
			{
				ID:          "permit-ops-deploy",
				Effect:      CedarPermit,
				PrincipalIn: &grp,
				ActionEq:    &act,
				ResourceEq:  &res,
				When: []CedarCondition{
					{Target: "principal", Attribute: "mfa", Op: "==", Value: true},
				},
			},
			{
				ID:     "forbid-suspended",
				Effect: CedarForbid,
				When: []CedarCondition{
					{Target: "principal", Attribute: "suspended", Op: "==", Value: true},
				},
			},
		},
	}
	decAlice := EvaluateCedar(ps, entities, CedarRequest{Principal: alice, Action: act, Resource: res})
	decBob := EvaluateCedar(ps, entities, CedarRequest{Principal: bob, Action: act, Resource: res})
	if !decAlice.Allowed || decBob.Allowed || !decBob.ExplicitlyForbidden {
		return fail(fmt.Errorf("cedar forbid-overrides-permit unexpected: alice=%+v bob=%+v", decAlice, decBob))
	}
	checks["cedar_abac"] = true

	// 2. DatalogRBACReasoner cached transitive closure
	rbac := NewDatalogRBACReasoner()
	rbac.GrantPermission("viewer", "logs:read")
	rbac.GrantPermission("admin", "cluster:write")
	rbac.AddRoleInheritance("admin", "viewer")
	rbac.AssignRole("alice", "admin")
	if !rbac.CheckAccess("alice", "logs:read") || !rbac.CheckAccess("alice", "cluster:write") {
		return fail(fmt.Errorf("datalog rbac transitive CheckAccess failed"))
	}
	rbac.RevokeUser("alice")
	if rbac.CheckAccess("alice", "logs:read") {
		return fail(fmt.Errorf("datalog rbac revoked user still allowed"))
	}
	checks["datalog_rbac"] = true

	// 3. CDCL SAT policy conflict check (satisfiable vs unsatisfiable conflict)
	satRep, err := VerifyPolicyGuardConsistencyCDCL(2, [][]int{{1, 2}, {-1, 2}})
	if err != nil || !satRep.Consistent {
		return fail(fmt.Errorf("cdcl sat expected consistent: %+v err=%v", satRep, err))
	}
	unsatRep, err := VerifyPolicyGuardConsistencyCDCL(1, [][]int{{1}, {-1}})
	if err != nil || unsatRep.Consistent {
		return fail(fmt.Errorf("cdcl sat expected conflict/unsat: %+v err=%v", unsatRep, err))
	}
	checks["cdcl_sat"] = true

	return policySelfTestReport{
		OK:        true,
		Primitive: "policy",
		Checks:    checks,
	}
}
