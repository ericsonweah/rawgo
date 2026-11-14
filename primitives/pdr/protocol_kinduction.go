package pdr

import (
	"fmt"
	"sort"
	"strings"
)

// ProtocolAction defines a TLA+-style guarded non-deterministic protocol transition:
// when GuardExpr holds on (X, U), variables in Updates transition to their assigned Boolean formulas,
// and all unlisted state variables preserve their frame value (UNCHANGED: v' == v).
type ProtocolAction struct {
	Name      string            `json:"name"`
	GuardExpr string            `json:"guard_expr"`
	Updates   map[string]string `json:"updates"`
}

// GuardedProtocolSpec defines a TLA+-style distributed protocol transition system
// N(X, X') = Stutter(X, X') \/ \/_k (Guard_k(X, U) /\ Action_k(X, U, X')).
type GuardedProtocolSpec struct {
	Name         string           `json:"name,omitempty"`
	StateVars    []string         `json:"state_vars"`
	AuxInputVars []string         `json:"aux_input_vars,omitempty"`
	InitExpr     string           `json:"init_expr"`
	Actions      []ProtocolAction `json:"actions"`
	SafetyExpr   string           `json:"safety_expr"`
	MaxFrames    int              `json:"max_frames,omitempty"`
}

// ActionTraceStep annotates a falsifying distributed protocol trace step with the fired action name.
type ActionTraceStep struct {
	Cycle      int             `json:"cycle"`
	ActionName string          `json:"action_name"`
	States     map[string]bool `json:"states"`
}

// ProtocolProveResult summarizes IC3/PDR verification + minimal inductive core extraction on a GuardedProtocolSpec.
type ProtocolProveResult struct {
	ProveResult
	MinimalCoreClauses       [][]int           `json:"minimal_core_clauses,omitempty"`
	MinimalCoreReadable      []string          `json:"minimal_core_readable,omitempty"`
	MinimalCoreIrreducible   bool              `json:"minimal_core_irreducible"`
	ActionCounterexample     []ActionTraceStep `json:"action_counterexample,omitempty"`
}

// CompileGuardedProtocolToSystem compiles a TLA+-style GuardedProtocolSpec with M actions into an
// exact stuttering-equivalent synchronous SystemSpec using ceil(log2(M)) binary action-selector inputs.
func CompileGuardedProtocolToSystem(proto GuardedProtocolSpec) (SystemSpec, []string, error) {
	if len(proto.StateVars) == 0 || len(proto.Actions) == 0 ||
		strings.TrimSpace(proto.InitExpr) == "" || strings.TrimSpace(proto.SafetyExpr) == "" {
		return SystemSpec{}, nil, ErrInvalidSystem
	}
	numActions := len(proto.Actions)
	numSelBits := 1
	for (1 << numSelBits) < numActions {
		numSelBits++
	}
	selVars := make([]string, numSelBits)
	for b := 0; b < numSelBits; b++ {
		selVars[b] = fmt.Sprintf("__act_b%d", b)
	}
	allInputs := append([]string(nil), proto.AuxInputVars...)
	allInputs = append(allInputs, selVars...)

	selMatch := func(k int) string {
		parts := make([]string, numSelBits)
		for b := 0; b < numSelBits; b++ {
			if (k & (1 << b)) != 0 {
				parts[b] = selVars[b]
			} else {
				parts[b] = "!" + selVars[b]
			}
		}
		return "(" + strings.Join(parts, " & ") + ")"
	}

	nextExprs := make(map[string]string, len(proto.StateVars))
	for _, sv := range proto.StateVars {
		var branches []string
		var firedConds []string
		for k, act := range proto.Actions {
			g := strings.TrimSpace(act.GuardExpr)
			if g == "" {
				g = "1"
			}
			fireK := fmt.Sprintf("(%s & (%s))", selMatch(k), g)
			if upd, has := act.Updates[sv]; has && strings.TrimSpace(upd) != sv {
				firedConds = append(firedConds, fireK)
				branches = append(branches, fmt.Sprintf("(%s & (%s))", fireK, upd))
			}
		}
		if len(branches) == 0 {
			nextExprs[sv] = sv
		} else {
			keep := fmt.Sprintf("(!(%s) & %s)", strings.Join(firedConds, " | "), sv)
			branches = append(branches, keep)
			nextExprs[sv] = strings.Join(branches, " | ")
		}
	}

	return SystemSpec{
		Name:           proto.Name,
		StateVars:      append([]string(nil), proto.StateVars...),
		InputVars:      allInputs,
		InitExpr:       proto.InitExpr,
		NextStateExprs: nextExprs,
		SafetyExpr:     proto.SafetyExpr,
		MaxFrames:      proto.MaxFrames,
	}, selVars, nil
}

// ProveProtocolPDR compiles a TLA+-style guarded-action distributed protocol, proves or falsifies it
// via IC3/PDR, extracts a minimal irreducible inductive invariant core if SAFE, or reconstructs named
// protocol actions along the counterexample trace if UNSAFE.
func ProveProtocolPDR(proto GuardedProtocolSpec) (ProtocolProveResult, error) {
	sys, selVars, err := CompileGuardedProtocolToSystem(proto)
	if err != nil {
		return ProtocolProveResult{}, err
	}
	res, err := Prove(sys)
	if err != nil {
		return ProtocolProveResult{}, err
	}
	out := ProtocolProveResult{ProveResult: res}
	if res.Safe {
		core, irred, err := MinimizeInductiveInvariant(sys, res.InductiveInvariantClauses)
		if err != nil {
			return ProtocolProveResult{}, err
		}
		out.MinimalCoreClauses = core
		out.MinimalCoreReadable = formatInvariantClauses(core, sys.StateVars)
		out.MinimalCoreIrreducible = irred
		return out, nil
	}

	// Decode named actions along the counterexample trace
	actionTrace := make([]ActionTraceStep, len(res.Counterexample))
	for idx, step := range res.Counterexample {
		actName := "FINAL_VIOLATION"
		if idx+1 < len(res.Counterexample) {
			selIdx := 0
			for b, sv := range selVars {
				if step.Inputs[sv] {
					selIdx |= (1 << b)
				}
			}
			if selIdx >= 0 && selIdx < len(proto.Actions) {
				actName = proto.Actions[selIdx].Name
			} else {
				actName = "STUTTER"
			}
		}
		actionTrace[idx] = ActionTraceStep{
			Cycle:      step.Cycle,
			ActionName: actName,
			States:     step.States,
		}
	}
	out.ActionCounterexample = actionTrace
	return out, nil
}

// MinimizeInductiveInvariant shrinks a verified IC3 inductive invariant into an irreducible minimal
// inductive core by greedily removing redundant clauses while preserving Initiation, Consecution, and Safety.
func MinimizeInductiveInvariant(spec SystemSpec, invClauses [][]int) ([][]int, bool, error) {
	n := len(spec.StateVars)
	m := len(spec.InputVars)
	if n == 0 || len(spec.NextStateExprs) != n {
		return nil, false, ErrInvalidSystem
	}
	primeShift := n + m
	stateVarMap := make(map[string]int, n)
	stateInputMap := make(map[string]int, n+m)
	for i, sv := range spec.StateVars {
		stateVarMap[sv] = i + 1
		stateInputMap[sv] = i + 1
	}
	for j, iv := range spec.InputVars {
		stateInputMap[iv] = n + j + 1
	}
	initAST, err := parseBoolExpr(spec.InitExpr)
	if err != nil {
		return nil, false, err
	}
	propAST, err := parseBoolExpr(spec.SafetyExpr)
	if err != nil {
		return nil, false, err
	}
	tb := &tseitinBuilder{nextVar: 2*n + m + 1}
	tb.resetMemo()
	s0 := len(tb.clauses)
	initRoot, err := tb.encode(initAST, stateVarMap)
	if err != nil {
		return nil, false, err
	}
	initClauses := append(append([][]int(nil), tb.clauses[s0:]...), []int{initRoot})

	tb.resetMemo()
	s1 := len(tb.clauses)
	propRoot, err := tb.encode(propAST, stateVarMap)
	if err != nil {
		return nil, false, err
	}
	badClauses := append(append([][]int(nil), tb.clauses[s1:]...), []int{-propRoot})

	tb.resetMemo()
	s2 := len(tb.clauses)
	for i, sv := range spec.StateVars {
		ast, err := parseBoolExpr(spec.NextStateExprs[sv])
		if err != nil {
			return nil, false, err
		}
		rhs, err := tb.encode(ast, stateInputMap)
		if err != nil {
			return nil, false, err
		}
		xp := primeShift + i + 1
		tb.addClause(-xp, rhs)
		tb.addClause(xp, -rhs)
	}
	transClauses := append([][]int(nil), tb.clauses[s2:]...)
	totalVars := tb.nextVar - 1

	cur := make([][]int, len(invClauses))
	for i, cl := range invClauses {
		cur[i] = canonicalClause(cl)
	}
	// Sort longest (weakest) clauses first so unit/short invariant facts are retained preferentially
	sort.SliceStable(cur, func(i, j int) bool { return len(cur[i]) > len(cur[j]) })

	idx := 0
	for idx < len(cur) {
		cand := make([][]int, 0, len(cur)-1)
		cand = append(cand, cur[:idx]...)
		cand = append(cand, cur[idx+1:]...)
		initOK, consecOK, safeOK := verifyInductiveInvariant(totalVars, primeShift, initClauses, transClauses, badClauses, cand)
		if initOK && consecOK && safeOK {
			cur = cand
		} else {
			idx++
		}
	}

	// Verify irreducibility: dropping ANY single remaining clause breaks at least one of the 3 obligations!
	irreducible := true
	if len(cur) > 0 {
		for i := range cur {
			cand := make([][]int, 0, len(cur)-1)
			cand = append(cand, cur[:i]...)
			cand = append(cand, cur[i+1:]...)
			iOK, cOK, sOK := verifyInductiveInvariant(totalVars, primeShift, initClauses, transClauses, badClauses, cand)
			if iOK && cOK && sOK {
				irreducible = false
				break
			}
		}
	}
	return cur, irreducible, nil
}

// --- Sheeran-Singh-Stalmarck SAT Temporal k-Induction ---

// KInductionResult reports temporal k-induction safety verification (with simple-path loop freedom)
// or shortest bounded counterexample falsification.
type KInductionResult struct {
	Safe                   bool        `json:"safe"`
	InductionDepthK        int         `json:"induction_depth_k"`
	SATCalls               int         `json:"sat_calls"`
	BaseCaseVerified       bool        `json:"base_case_verified"`
	SimplePathStepVerified bool        `json:"simple_path_step_verified"`
	Counterexample         []TraceStep `json:"counterexample,omitempty"`
}

// ProveKInduction runs Sheeran-Singh-Stalmarck temporal k-induction up to depth maxK:
//   Base(k):  Init(X_0) /\ /\_{t=0}^{k-1} T(X_t, U_t, X_{t+1}) => /\_{t=0}^k P(X_t)
//   Step(k):  /\_{t=0}^{k-1} (P(X_t) /\ T(X_t, U_t, X_{t+1})) /\ AllDistinct(X_0..X_k) => P(X_k).
func ProveKInduction(spec SystemSpec, maxK int) (KInductionResult, error) {
	n := len(spec.StateVars)
	m := len(spec.InputVars)
	if n == 0 || len(spec.NextStateExprs) != n || strings.TrimSpace(spec.InitExpr) == "" || strings.TrimSpace(spec.SafetyExpr) == "" {
		return KInductionResult{}, ErrInvalidSystem
	}
	if maxK <= 0 {
		maxK = 16
	}

	initAST, err := parseBoolExpr(spec.InitExpr)
	if err != nil {
		return KInductionResult{}, err
	}
	propAST, err := parseBoolExpr(spec.SafetyExpr)
	if err != nil {
		return KInductionResult{}, err
	}
	nextASTs := make([]*boolExpr, n)
	for i, sv := range spec.StateVars {
		ast, err := parseBoolExpr(spec.NextStateExprs[sv])
		if err != nil {
			return KInductionResult{}, err
		}
		nextASTs[i] = ast
	}

	satCalls := 0
	stateVarAt := func(step, i int) int { return step*(n+m) + i + 1 }
	inputVarAt := func(step, j int) int { return step*(n+m) + n + j + 1 }

	for k := 0; k <= maxK; k++ {
		baseReserve := (k + 1) * (n + m)
		tbBase := &tseitinBuilder{nextVar: baseReserve + 1}

		mapStepState := func(step int) map[string]int {
			mp := make(map[string]int, n)
			for i, sv := range spec.StateVars {
				mp[sv] = stateVarAt(step, i)
			}
			return mp
		}
		mapStepStateInput := func(step int) map[string]int {
			mp := make(map[string]int, n+m)
			for i, sv := range spec.StateVars {
				mp[sv] = stateVarAt(step, i)
			}
			for j, iv := range spec.InputVars {
				mp[iv] = inputVarAt(step, j)
			}
			return mp
		}

		// 1. Base Case at horizon k: check if Init(X_0) /\ T^{k} /\ !P(X_k) is SAT
		// (since 0..k-1 were already checked UNSAT at smaller horizons!).
		initLit, err := tbBase.encode(initAST, mapStepState(0))
		if err != nil {
			return KInductionResult{}, err
		}
		tbBase.addClause(initLit)
		for t := 0; t < k; t++ {
			siMap := mapStepStateInput(t)
			for i := 0; i < n; i++ {
				rhs, err := tbBase.encode(nextASTs[i], siMap)
				if err != nil {
					return KInductionResult{}, err
				}
				xp := stateVarAt(t+1, i)
				tbBase.addClause(-xp, rhs)
				tbBase.addClause(xp, -rhs)
			}
		}
		propKLit, err := tbBase.encode(propAST, mapStepState(k))
		if err != nil {
			return KInductionResult{}, err
		}
		tbBase.addClause(-propKLit)

		satCalls++
		satBase, model := solveCNF(tbBase.nextVar-1, tbBase.clauses, nil)
		if satBase {
			trace := make([]TraceStep, k+1)
			for t := 0; t <= k; t++ {
				st := make(map[string]bool, n)
				for i, sv := range spec.StateVars {
					st[sv] = model[stateVarAt(t, i)]
				}
				var inp map[string]bool
				if t < k && m > 0 {
					inp = make(map[string]bool, m)
					for j, iv := range spec.InputVars {
						inp[iv] = model[inputVarAt(t, j)]
					}
				}
				trace[t] = TraceStep{Cycle: t, States: st, Inputs: inp}
			}
			return KInductionResult{
				Safe:            false,
				InductionDepthK: k,
				SATCalls:        satCalls,
				Counterexample:  trace,
			}, nil
		}

		if k == 0 {
			continue
		}

		// 2. Simple-Path Inductive Step at depth k:
		//    /\_{t=0}^{k-1} P(X_t) /\ /\_{t=0}^{k-1} T(X_t, U_t, X_{t+1}) /\ AllDistinct(X_0..X_k) /\ !P(X_k)
		tbStep := &tseitinBuilder{nextVar: baseReserve + 1}
		for t := 0; t < k; t++ {
			pLit, err := tbStep.encode(propAST, mapStepState(t))
			if err != nil {
				return KInductionResult{}, err
			}
			tbStep.addClause(pLit)

			siMap := mapStepStateInput(t)
			for i := 0; i < n; i++ {
				rhs, err := tbStep.encode(nextASTs[i], siMap)
				if err != nil {
					return KInductionResult{}, err
				}
				xp := stateVarAt(t+1, i)
				tbStep.addClause(-xp, rhs)
				tbStep.addClause(xp, -rhs)
			}
		}
		// Simple-path pairwise state distinctness for all 0 <= s < r <= k: \/_{i=0}^{n-1} (X_s[i] ^ X_r[i])
		for s := 0; s <= k; s++ {
			for r := s + 1; r <= k; r++ {
				diffLits := make([]int, n)
				for i := 0; i < n; i++ {
					xs := stateVarAt(s, i)
					xr := stateVarAt(r, i)
					d := tbStep.allocVar()
					// d -> (xs != xr) i.e. (!d | xs | xr) and (!d | !xs | !xr)
					tbStep.addClause(-d, xs, xr)
					tbStep.addClause(-d, -xs, -xr)
					diffLits[i] = d
				}
				tbStep.addClause(diffLits...)
			}
		}
		pEndLit, err := tbStep.encode(propAST, mapStepState(k))
		if err != nil {
			return KInductionResult{}, err
		}
		tbStep.addClause(-pEndLit)

		satCalls++
		satStep, _ := solveCNF(tbStep.nextVar-1, tbStep.clauses, nil)
		if !satStep {
			return KInductionResult{
				Safe:                   true,
				InductionDepthK:        k,
				SATCalls:               satCalls,
				BaseCaseVerified:       true,
				SimplePathStepVerified: true,
			}, nil
		}
	}

	return KInductionResult{}, ErrFrameBoundReached
}

// --- Distributed BFT Quorum-Lock Symbolic Protocol Benchmarks ---

// BuildBFTQuorumLockSafeProtocol models a 4-validator (v0, v1, v2, v3), f=1, q=3 BFT commit protocol:
//   - Validators v0, v1, v2 are HONEST (each casts a vote for at most one value in {0, 1}).
//   - Validator v3 is BYZANTINE (can equivocate by voting for BOTH 0 and 1!).
//   - Commit0 / Commit1 require any 3-of-4 quorum of votes for 0 / 1 respectively.
// Safety `!(decided_0 & decided_1)` is NOT 1-step inductive alone (if honest nodes had already double-voted,
// both Commit0 and Commit1 could fire), forcing IC3/PDR to synthesize the honest single-vote + quorum
// exclusion inductive invariant!
func BuildBFTQuorumLockSafeProtocol() GuardedProtocolSpec {
	quorum3of4 := func(v0, v1, v2, v3 string) string {
		return fmt.Sprintf("((%s & %s & %s) | (%s & %s & %s) | (%s & %s & %s) | (%s & %s & %s))",
			v0, v1, v2,
			v0, v1, v3,
			v0, v2, v3,
			v1, v2, v3,
		)
	}
	return GuardedProtocolSpec{
		Name: "BFT-4Node-f1-Quorum3-Safe",
		StateVars: []string{
			"v0_0", "v0_1",
			"v1_0", "v1_1",
			"v2_0", "v2_1",
			"byz3_0", "byz3_1",
			"decided_0", "decided_1",
		},
		InitExpr: "!v0_0 & !v0_1 & !v1_0 & !v1_1 & !v2_0 & !v2_1 & !byz3_0 & !byz3_1 & !decided_0 & !decided_1",
		Actions: []ProtocolAction{
			{Name: "Honest0_Vote0", GuardExpr: "!v0_0 & !v0_1", Updates: map[string]string{"v0_0": "1"}},
			{Name: "Honest0_Vote1", GuardExpr: "!v0_0 & !v0_1", Updates: map[string]string{"v0_1": "1"}},
			{Name: "Honest1_Vote0", GuardExpr: "!v1_0 & !v1_1", Updates: map[string]string{"v1_0": "1"}},
			{Name: "Honest1_Vote1", GuardExpr: "!v1_0 & !v1_1", Updates: map[string]string{"v1_1": "1"}},
			{Name: "Honest2_Vote0", GuardExpr: "!v2_0 & !v2_1", Updates: map[string]string{"v2_0": "1"}},
			{Name: "Honest2_Vote1", GuardExpr: "!v2_0 & !v2_1", Updates: map[string]string{"v2_1": "1"}},
			// Byzantine validator v3 has NO mutual-exclusion guard: it can double-sign both 0 and 1!
			{Name: "Byzantine3_EquivocateBoth", GuardExpr: "1", Updates: map[string]string{"byz3_0": "1", "byz3_1": "1"}},
			{Name: "FormCommitQC_0", GuardExpr: quorum3of4("v0_0", "v1_0", "v2_0", "byz3_0"), Updates: map[string]string{"decided_0": "1"}},
			{Name: "FormCommitQC_1", GuardExpr: quorum3of4("v0_1", "v1_1", "v2_1", "byz3_1"), Updates: map[string]string{"decided_1": "1"}},
		},
		SafetyExpr: "!(decided_0 & decided_1)",
		MaxFrames:  32,
	}
}

// BuildBFTSplitBrainUnsafeProtocol corrupts a SECOND validator (v2) in the 4-node cluster (f=2 >= n/3),
// allowing IC3/PDR to synthesize a concrete multi-step split-brain trace reaching `decided_0 & decided_1`.
func BuildBFTSplitBrainUnsafeProtocol() GuardedProtocolSpec {
	proto := BuildBFTQuorumLockSafeProtocol()
	proto.Name = "BFT-4Node-f2-SplitBrain-Unsafe"
	proto.Actions = append(proto.Actions, ProtocolAction{
		Name:      "Byzantine2_EquivocateVote1",
		GuardExpr: "v2_0",
		Updates:   map[string]string{"v2_1": "1"},
	})
	return proto
}
