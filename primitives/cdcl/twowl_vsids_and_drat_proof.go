package cdcl

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Version is the semantic version of the cdcl primitive module.
const Version = "v0.2.0"

// DRATStep represents a single clause addition or deletion (`d`) step in a DRAT
// (Deletion Resolution Asymmetric Tautology) unsatisfiability proof.
// An addition step with len(Literals) == 0 represents the terminal empty clause (`0`).
type DRATStep struct {
	IsDelete bool  `json:"is_delete"`
	Literals []int `json:"literals"`
}

// CDCL2WLStats captures telemetry from the Two-Watched-Literals + VSIDS + Phase-Saving + Luby solver.
type CDCL2WLStats struct {
	Decisions       int `json:"decisions"`
	Propagations    int `json:"propagations"`
	Conflicts       int `json:"conflicts"`
	LearnedClauses  int `json:"learned_clauses"`
	DeletedClauses  int `json:"deleted_clauses"`
	Restarts        int `json:"restarts"`
	WatchInspected  int `json:"watch_inspected"`
	WatchMoves      int `json:"watch_moves"`
	BlockerSkips    int `json:"blocker_skips"`
	PhaseSaveHits   int `json:"phase_save_hits"`
}

// CDCL2WLResult reports the satisfiability verdict, satisfying model (if SAT), DRAT proof (if UNSAT),
// solver statistics, and independent certificate verification status.
type CDCL2WLResult struct {
	NumVars             int          `json:"num_vars"`
	NumInputClauses     int          `json:"num_input_clauses"`
	Satisfiable         bool         `json:"satisfiable"`
	Assignment          map[int]bool `json:"assignment,omitempty"`
	SignedModel         []int        `json:"signed_model,omitempty"`
	DRATProof           []DRATStep   `json:"drat_proof,omitempty"`
	Stats               CDCL2WLStats `json:"stats"`
	CertificateVerified bool         `json:"certificate_verified"`
}

type twoWLWatcher struct {
	clauseIdx int
	blocker   int
}

// lubyUnit computes the 0-indexed Luby restart multiplier: 1, 1, 2, 1, 1, 2, 4, 1, ...
func lubyUnit(idx int) int {
	if idx <= 0 {
		return 1
	}
	size := 1
	seq := 0
	for size < idx+1 {
		seq++
		size = 2*size + 1
	}
	for size-1 != idx {
		size = (size - 1) >> 1
		seq--
		idx %= size
	}
	return 1 << seq
}

func litToWatchIdx(lit int) int {
	if lit > 0 {
		return 2 * lit
	}
	return 2*(-lit) + 1
}

// SolveCDCL2WL decides a CNF formula using Two-Watched-Literals (2WL) unit propagation,
// implication-graph 1-UIP asserting clause learning, VSIDS activity decay, phase-saving,
// Luby restarts, and machine-checked DRAT proof emission for UNSAT instances.
// If numVars <= 0, the maximum variable index occurring in clauses is inferred automatically.
func SolveCDCL2WL(numVars int, rawClauses [][]int) (CDCL2WLResult, error) {
	if len(rawClauses) == 0 {
		return CDCL2WLResult{}, errors.New("cdcl: at least one clause is required")
	}

	inferredMax := 0
	for ci, cl := range rawClauses {
		for _, lit := range cl {
			if lit == 0 {
				return CDCL2WLResult{}, fmt.Errorf("cdcl: clause %d contains invalid literal 0", ci)
			}
			v := absInt(lit)
			if v > inferredMax {
				inferredMax = v
			}
		}
	}
	if numVars <= 0 {
		numVars = inferredMax
	}
	if inferredMax > numVars {
		return CDCL2WLResult{}, fmt.Errorf("cdcl: literal variable %d exceeds numVars %d", inferredMax, numVars)
	}
	if numVars < 1 {
		numVars = 1
	}

	var stats CDCL2WLStats
	var dratProof []DRATStep

	// Quick check for an input empty clause
	for _, raw := range rawClauses {
		if len(raw) == 0 {
			dratProof = append(dratProof, DRATStep{IsDelete: false, Literals: nil})
			ok, _ := VerifyDRATProof(rawClauses, dratProof)
			return CDCL2WLResult{
				NumVars:             numVars,
				NumInputClauses:     len(rawClauses),
				Satisfiable:         false,
				DRATProof:           dratProof,
				Stats:               stats,
				CertificateVerified: ok,
			}, nil
		}
	}

	activity := make([]float64, numVars+1)
	savedPhase := make([]int8, numVars+1) // 0 = unset, 1 = true, -1 = false
	posCount := make([]int, numVars+1)
	negCount := make([]int, numVars+1)
	varInc := 1.0
	const varDecay = 0.95

	clauses := make([][]int, 0, len(rawClauses)*2)
	isLearned := make([]bool, 0, len(rawClauses)*2)
	isDeleted := make([]bool, 0, len(rawClauses)*2)
	clauseLBD := make([]int, 0, len(rawClauses)*2)

	// Normalize input clauses (deduplicate literals, drop tautologies)
	var unitInputClauses []int
	for _, raw := range rawClauses {
		seen := make(map[int]bool, len(raw))
		taut := false
		clean := make([]int, 0, len(raw))
		for _, lit := range raw {
			if seen[-lit] {
				taut = true
				break
			}
			if !seen[lit] {
				seen[lit] = true
				clean = append(clean, lit)
				v := absInt(lit)
				activity[v] += 1.0
				if lit > 0 {
					posCount[v]++
				} else {
					negCount[v]++
				}
			}
		}
		if taut {
			continue
		}
		ci := len(clauses)
		clauses = append(clauses, clean)
		isLearned = append(isLearned, false)
		isDeleted = append(isDeleted, false)
		clauseLBD = append(clauseLBD, 0)
		if len(clean) == 1 {
			unitInputClauses = append(unitInputClauses, ci)
		}
	}

	// Initialize initial polarity heuristic before phase-saving takes over
	for v := 1; v <= numVars; v++ {
		if posCount[v] > negCount[v] {
			savedPhase[v] = 1
		} else {
			savedPhase[v] = -1
		}
	}

	// Assignment state: val[v] in {0 (unassigned), 1 (true), -1 (false)}
	val := make([]int8, numVars+1)
	level := make([]int, numVars+1)
	reason := make([]int, numVars+1)
	for i := range reason {
		reason[i] = -1
	}

	trail := make([]int, 0, numVars)
	trailLim := make([]int, 0, numVars)
	qhead := 0

	litValue := func(lit int) int8 {
		v := absInt(lit)
		vv := val[v]
		if vv == 0 {
			return 0
		}
		if lit > 0 {
			return vv
		}
		return -vv
	}

	assign := func(lit int, dl int, ante int) {
		v := absInt(lit)
		if lit > 0 {
			val[v] = 1
			savedPhase[v] = 1
		} else {
			val[v] = -1
			savedPhase[v] = -1
		}
		level[v] = dl
		reason[v] = ante
		trail = append(trail, lit)
	}

	backtrack := func(targetLevel int) {
		if targetLevel >= len(trailLim) {
			return
		}
		cut := trailLim[targetLevel]
		for i := len(trail) - 1; i >= cut; i-- {
			v := absInt(trail[i])
			val[v] = 0
			level[v] = 0
			reason[v] = -1
		}
		trail = trail[:cut]
		trailLim = trailLim[:targetLevel]
		if qhead > len(trail) {
			qhead = len(trail)
		}
	}

	// Build 2WL watch lists: watches[litToWatchIdx(L)] triggers when L becomes FALSE (i.e. -L is assigned TRUE).
	watches := make([][]twoWLWatcher, 2*(numVars+1)+2)
	attachClauseWatches := func(ci int) {
		cl := clauses[ci]
		if len(cl) < 2 {
			return
		}
		l0, l1 := cl[0], cl[1]
		w0 := litToWatchIdx(l0)
		w1 := litToWatchIdx(l1)
		watches[w0] = append(watches[w0], twoWLWatcher{clauseIdx: ci, blocker: l1})
		watches[w1] = append(watches[w1], twoWLWatcher{clauseIdx: ci, blocker: l0})
	}

	for ci, cl := range clauses {
		if len(cl) >= 2 {
			attachClauseWatches(ci)
		}
	}

	// Enqueue root-level unit input clauses
	for _, ci := range unitInputClauses {
		uLit := clauses[ci][0]
		lv := litValue(uLit)
		if lv == -1 {
			// Immediate root-level conflict among input unit clauses!
			dratProof = append(dratProof, DRATStep{IsDelete: false, Literals: nil})
			ok, _ := VerifyDRATProof(rawClauses, dratProof)
			return CDCL2WLResult{
				NumVars:             numVars,
				NumInputClauses:     len(rawClauses),
				Satisfiable:         false,
				DRATProof:           dratProof,
				Stats:               stats,
				CertificateVerified: ok,
			}, nil
		}
		if lv == 0 {
			assign(uLit, 0, ci)
			stats.Propagations++
		}
	}

	// Two-Watched-Literals (2WL) Boolean Constraint Propagation
	propagate2WL := func() int {
		for qhead < len(trail) {
			p := trail[qhead]
			qhead++
			falseLit := -p
			wIdx := litToWatchIdx(falseLit)
			ws := watches[wIdx]

			i, j := 0, 0
			conflictCi := -1
			for i < len(ws) {
				w := ws[i]
				i++
				if isDeleted[w.clauseIdx] {
					// Lazy removal of retired learned clause watcher
					continue
				}
				stats.WatchInspected++

				// Blocker literal fast-skip
				if litValue(w.blocker) == 1 {
					ws[j] = w
					j++
					stats.BlockerSkips++
					continue
				}

				cl := clauses[w.clauseIdx]
				// Place the falsified watched literal at cl[1]
				if cl[0] == falseLit {
					cl[0], cl[1] = cl[1], cl[0]
				}
				first := cl[0]
				firstVal := litValue(first)
				if firstVal == 1 {
					ws[j] = twoWLWatcher{clauseIdx: w.clauseIdx, blocker: first}
					j++
					continue
				}

				// Search cl[2:] for a non-false replacement watch
				moved := false
				for k := 2; k < len(cl); k++ {
					if litValue(cl[k]) != -1 {
						cl[1], cl[k] = cl[k], cl[1]
						newWatchIdx := litToWatchIdx(cl[1])
						watches[newWatchIdx] = append(watches[newWatchIdx], twoWLWatcher{
							clauseIdx: w.clauseIdx,
							blocker:   first,
						})
						stats.WatchMoves++
						moved = true
						break
					}
				}
				if moved {
					continue
				}

				// All cl[1:] literals are false; keep watch on falseLit
				ws[j] = twoWLWatcher{clauseIdx: w.clauseIdx, blocker: first}
				j++
				if firstVal == -1 {
					// Conflict! Preserve remaining watchers in ws and abort propagation
					conflictCi = w.clauseIdx
					for i < len(ws) {
						if !isDeleted[ws[i].clauseIdx] {
							ws[j] = ws[i]
							j++
						}
						i++
					}
					break
				}

				// Unit propagation of cl[0]
				assign(first, len(trailLim), w.clauseIdx)
				stats.Propagations++
			}
			watches[wIdx] = ws[:j]
			if conflictCi >= 0 {
				qhead = len(trail)
				return conflictCi
			}
		}
		return -1
	}

	seenConflict := make([]bool, numVars+1)
	lbdStamp := make([]int, numVars+1)
	lbdEpoch := 0

	// 1-UIP conflict analysis on implication graph
	analyze1UIP := func(conflictCi int) (learnt []int, btLevel int, lbd int) {
		currLevel := len(trailLim)
		learnt = make([]int, 1, 8) // learnt[0] reserved for asserting 1-UIP literal
		var touched []int
		pathC := 0

		resolveClause := clauses[conflictCi]
		trIdx := len(trail) - 1

		for {
			for _, lit := range resolveClause {
				v := absInt(lit)
				if !seenConflict[v] && level[v] > 0 {
					seenConflict[v] = true
					touched = append(touched, v)
					activity[v] += varInc
					if level[v] >= currLevel {
						pathC++
					} else {
						learnt = append(learnt, lit)
					}
				}
			}

			for trIdx >= 0 {
				v := absInt(trail[trIdx])
				if seenConflict[v] && level[v] >= currLevel {
					break
				}
				trIdx--
			}
			if trIdx < 0 {
				break
			}

			pLit := trail[trIdx]
			pVar := absInt(pLit)
			seenConflict[pVar] = false
			pathC--
			if pathC <= 0 {
				learnt[0] = -pLit
				break
			}
			ante := reason[pVar]
			if ante < 0 {
				learnt[0] = -pLit
				break
			}
			// Skip pivot pLit in resolveClause so we don't re-mark pVar
			nextCl := clauses[ante]
			filtered := make([]int, 0, len(nextCl)-1)
			for _, l := range nextCl {
				if absInt(l) != pVar {
					filtered = append(filtered, l)
				}
			}
			resolveClause = filtered
			trIdx--
		}

		for _, v := range touched {
			seenConflict[v] = false
		}

		varInc /= varDecay
		if varInc > 1e100 {
			for v := 1; v <= numVars; v++ {
				activity[v] *= 1e-100
			}
			varInc *= 1e-100
		}

		// Compute LBD (Glucose Literal Block Distance = distinct decision levels in learnt)
		lbdEpoch++
		lbd = 1 // current decision level for learnt[0]
		btLevel = 0
		if len(learnt) > 1 {
			maxIdx := 1
			for i := 1; i < len(learnt); i++ {
				dl := level[absInt(learnt[i])]
				if lbdStamp[dl] != lbdEpoch {
					lbdStamp[dl] = lbdEpoch
					lbd++
				}
				if dl > level[absInt(learnt[maxIdx])] {
					maxIdx = i
				}
			}
			// Place highest prior-level literal at learnt[1] so 2WL watch invariant holds after backjump!
			learnt[1], learnt[maxIdx] = learnt[maxIdx], learnt[1]
			btLevel = level[absInt(learnt[1])]
		}
		return learnt, btLevel, lbd
	}

	// Periodic learned-clause database reduction (emits DRAT `d` deletion steps)
	activeLearned := 0
	reduceLimit := max(128, len(clauses)*2)

	reduceLearnedDB := func() {
		locked := make(map[int]bool, len(trail))
		for _, lit := range trail {
			if r := reason[absInt(lit)]; r >= 0 {
				locked[r] = true
			}
		}
		type cand struct {
			ci  int
			lbd int
			sz  int
		}
		var cands []cand
		for ci := range clauses {
			if isLearned[ci] && !isDeleted[ci] && !locked[ci] && len(clauses[ci]) >= 4 && clauseLBD[ci] > 2 {
				cands = append(cands, cand{ci: ci, lbd: clauseLBD[ci], sz: len(clauses[ci])})
			}
		}
		if len(cands) < 8 {
			return
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].lbd != cands[j].lbd {
				return cands[i].lbd > cands[j].lbd
			}
			return cands[i].sz > cands[j].sz
		})
		toRemove := len(cands) / 2
		for i := 0; i < toRemove; i++ {
			ci := cands[i].ci
			isDeleted[ci] = true
			activeLearned--
			stats.DeletedClauses++
			dratProof = append(dratProof, DRATStep{
				IsDelete: true,
				Literals: append([]int(nil), clauses[ci]...),
			})
		}
	}

	pickVSIDSBranchLit := func() int {
		bestVar := 0
		bestAct := -1.0
		for v := 1; v <= numVars; v++ {
			if val[v] == 0 && activity[v] > bestAct {
				bestAct = activity[v]
				bestVar = v
			}
		}
		if bestVar == 0 {
			return 0
		}
		stats.PhaseSaveHits++
		if savedPhase[bestVar] >= 0 {
			return bestVar
		}
		return -bestVar
	}

	const lubyBase = 64
	restartIdx := 0
	conflictsUntilRestart := lubyUnit(restartIdx) * lubyBase

	for {
		conflictCi := propagate2WL()
		if conflictCi >= 0 {
			stats.Conflicts++
			if len(trailLim) == 0 {
				// Root-level conflict -> UNSAT! Append terminal empty clause `0` to DRAT proof.
				dratProof = append(dratProof, DRATStep{IsDelete: false, Literals: nil})
				verified, _ := VerifyDRATProof(rawClauses, dratProof)
				return CDCL2WLResult{
					NumVars:             numVars,
					NumInputClauses:     len(rawClauses),
					Satisfiable:         false,
					DRATProof:           dratProof,
					Stats:               stats,
					CertificateVerified: verified,
				}, nil
			}

			learnt, btLevel, lbd := analyze1UIP(conflictCi)
			dratProof = append(dratProof, DRATStep{
				IsDelete: false,
				Literals: append([]int(nil), learnt...),
			})

			backtrack(btLevel)

			newCi := len(clauses)
			clauses = append(clauses, learnt)
			isLearned = append(isLearned, true)
			isDeleted = append(isDeleted, false)
			clauseLBD = append(clauseLBD, lbd)
			stats.LearnedClauses++
			activeLearned++

			if len(learnt) >= 2 {
				attachClauseWatches(newCi)
			}
			assign(learnt[0], len(trailLim), newCi)
			stats.Propagations++

			conflictsUntilRestart--
			if conflictsUntilRestart <= 0 {
				backtrack(0)
				stats.Restarts++
				restartIdx++
				conflictsUntilRestart = lubyUnit(restartIdx) * lubyBase
				if activeLearned >= reduceLimit {
					reduceLearnedDB()
					reduceLimit += 64
				}
			}
		} else {
			nextLit := pickVSIDSBranchLit()
			if nextLit == 0 {
				// All variables assigned with zero conflicts -> SAT!
				assignment := make(map[int]bool, numVars)
				signedModel := make([]int, numVars)
				for v := 1; v <= numVars; v++ {
					isTrue := val[v] >= 0
					assignment[v] = isTrue
					if isTrue {
						signedModel[v-1] = v
					} else {
						signedModel[v-1] = -v
					}
				}
				verified := VerifyCNFModel(rawClauses, assignment)
				return CDCL2WLResult{
					NumVars:             numVars,
					NumInputClauses:     len(rawClauses),
					Satisfiable:         true,
					Assignment:          assignment,
					SignedModel:         signedModel,
					Stats:               stats,
					CertificateVerified: verified,
				}, nil
			}
			stats.Decisions++
			trailLim = append(trailLim, len(trail))
			assign(nextLit, len(trailLim), -1)
		}
	}
}

// FormatDRATText serializes a DRAT proof into standard DIMACS DRAT text format
// (clause additions as `"l1 l2 ... 0\n"`, deletions as `"d l1 l2 ... 0\n"`, empty clause as `"0\n"`).
func FormatDRATText(proof []DRATStep) string {
	var sb strings.Builder
	for _, step := range proof {
		if step.IsDelete {
			sb.WriteString("d ")
		}
		for _, lit := range step.Literals {
			sb.WriteString(strconv.Itoa(lit))
			sb.WriteByte(' ')
		}
		sb.WriteString("0\n")
	}
	return sb.String()
}

// ParseDRATText parses a standard DIMACS DRAT proof text into a slice of DRATStep records.
func ParseDRATText(text string) ([]DRATStep, error) {
	var steps []DRATStep
	lines := strings.Split(text, "\n")
	for lineNo, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "c ") || line == "c" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		isDel := false
		idx := 0
		if fields[0] == "d" {
			isDel = true
			idx = 1
		}
		var lits []int
		terminated := false
		for ; idx < len(fields); idx++ {
			n, err := strconv.Atoi(fields[idx])
			if err != nil {
				return nil, fmt.Errorf("cdcl/drat: line %d invalid integer %q: %w", lineNo+1, fields[idx], err)
			}
			if n == 0 {
				terminated = true
				steps = append(steps, DRATStep{
					IsDelete: isDel,
					Literals: lits,
				})
				lits = nil
				isDel = false
				continue
			}
			lits = append(lits, n)
		}
		if !terminated && (len(lits) > 0 || isDel) {
			return nil, fmt.Errorf("cdcl/drat: line %d missing terminating 0", lineNo+1)
		}
	}
	return steps, nil
}

// VerifyDRATProof independently machine-checks an UNSAT DRAT proof certificate against originalClauses
// using Reverse Unit Propagation (RUP) and Resolution Asymmetric Tautology (RAT).
// It returns (true, nil) if and only if every addition step is RUP or RAT and the proof derives the empty clause `0`.
func VerifyDRATProof(originalClauses [][]int, proof []DRATStep) (bool, error) {
	if len(originalClauses) == 0 {
		return false, errors.New("cdcl/drat: original clause set is empty")
	}
	if len(proof) == 0 {
		return false, errors.New("cdcl/drat: empty DRAT proof")
	}

	maxVar := 0
	for _, cl := range originalClauses {
		for _, lit := range cl {
			if lit == 0 {
				return false, errors.New("cdcl/drat: invalid literal 0 in input clause")
			}
			if v := absInt(lit); v > maxVar {
				maxVar = v
			}
		}
	}
	for _, step := range proof {
		for _, lit := range step.Literals {
			if lit == 0 {
				return false, errors.New("cdcl/drat: invalid literal 0 inside DRATStep.Literals")
			}
			if v := absInt(lit); v > maxVar {
				maxVar = v
			}
		}
	}
	if maxVar < 1 {
		maxVar = 1
	}

	type activeClause struct {
		lits    []int
		normKey string
		alive   bool
	}

	canonicalClauseKey := func(cl []int) ([]int, bool, string) {
		seen := make(map[int]bool, len(cl))
		dedup := make([]int, 0, len(cl))
		for _, l := range cl {
			if seen[-l] {
				return nil, true, "TAUT"
			}
			if !seen[l] {
				seen[l] = true
				dedup = append(dedup, l)
			}
		}
		sort.Ints(dedup)
		var sb strings.Builder
		for i, l := range dedup {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(strconv.Itoa(l))
		}
		return dedup, false, sb.String()
	}

	db := make([]activeClause, 0, len(originalClauses)+len(proof))
	hasEmptyClauseInDB := false
	for _, cl := range originalClauses {
		if len(cl) == 0 {
			hasEmptyClauseInDB = true
			db = append(db, activeClause{lits: nil, normKey: "", alive: true})
			continue
		}
		dedup, taut, key := canonicalClauseKey(cl)
		if taut {
			continue
		}
		db = append(db, activeClause{lits: dedup, normKey: key, alive: true})
	}

	// Independent RUP checker: assigns -lit for every lit in candidate; returns true iff unit propagation derives conflict.
	assign := make([]int8, maxVar+1) // 0=unassigned, 1=true, -1=false
	assignedVars := make([]int, 0, maxVar)

	resetAssign := func() {
		for _, v := range assignedVars {
			assign[v] = 0
		}
		assignedVars = assignedVars[:0]
	}

	setLitTrue := func(lit int) bool {
		v := absInt(lit)
		want := int8(1)
		if lit < 0 {
			want = -1
		}
		cur := assign[v]
		if cur != 0 {
			return cur == want
		}
		assign[v] = want
		assignedVars = append(assignedVars, v)
		return true
	}

	evalLit := func(lit int) int8 {
		vv := assign[absInt(lit)]
		if vv == 0 {
			return 0
		}
		if lit > 0 {
			return vv
		}
		return -vv
	}

	isRUP := func(candidate []int) bool {
		if hasEmptyClauseInDB {
			return true
		}
		resetAssign()
		// Negate all literals in candidate: if candidate itself is tautological (contains L and -L),
		// negating both assigns L false and -L false -> immediate conflict (trivially RUP).
		for _, lit := range candidate {
			if !setLitTrue(-lit) {
				return true
			}
		}

		// Fixpoint Boolean Constraint Propagation over alive clauses in db
		for {
			progressed := false
			for i := range db {
				if !db[i].alive {
					continue
				}
				cl := db[i].lits
				if len(cl) == 0 {
					return true
				}
				unassignedLit := 0
				unassignedCount := 0
				satisfied := false
				for _, lit := range cl {
					ev := evalLit(lit)
					if ev == 1 {
						satisfied = true
						break
					}
					if ev == 0 {
						unassignedLit = lit
						unassignedCount++
						if unassignedCount > 1 {
							break
						}
					}
				}
				if satisfied || unassignedCount > 1 {
					continue
				}
				if unassignedCount == 0 {
					// Falsified clause -> RUP conflict verified!
					return true
				}
				// Unit clause: propagate unassignedLit
				if !setLitTrue(unassignedLit) {
					return true
				}
				progressed = true
			}
			if !progressed {
				return false
			}
		}
	}

	// Independent RAT checker on pivot literal candidate[0]:
	// Every alive clause D containing -pivot must yield a resolvent (candidate \ {pivot}) U (D \ {-pivot})
	// that is either tautological or RUP.
	isRAT := func(candidate []int) bool {
		if len(candidate) == 0 {
			return false
		}
		pivot := candidate[0]
		negPivot := -pivot

		for i := range db {
			if !db[i].alive {
				continue
			}
			hasNegPivot := false
			for _, l := range db[i].lits {
				if l == negPivot {
					hasNegPivot = true
					break
				}
			}
			if !hasNegPivot {
				continue
			}

			// Construct resolvent R = (candidate \ {pivot}) U (D \ {-pivot})
			seen := make(map[int]bool, len(candidate)+len(db[i].lits))
			resolvent := make([]int, 0, len(candidate)+len(db[i].lits))
			taut := false
			for _, l := range candidate {
				if l == pivot {
					continue
				}
				if seen[-l] {
					taut = true
					break
				}
				if !seen[l] {
					seen[l] = true
					resolvent = append(resolvent, l)
				}
			}
			if !taut {
				for _, l := range db[i].lits {
					if l == negPivot {
						continue
					}
					if seen[-l] {
						taut = true
						break
					}
					if !seen[l] {
						seen[l] = true
						resolvent = append(resolvent, l)
					}
				}
			}
			if taut {
				continue
			}
			if !isRUP(resolvent) {
				return false
			}
		}
		return true
	}

	for stepIdx, step := range proof {
		if step.IsDelete {
			if len(step.Literals) == 0 {
				continue
			}
			_, taut, key := canonicalClauseKey(step.Literals)
			if taut {
				continue
			}
			for i := len(db) - 1; i >= 0; i-- {
				if db[i].alive && db[i].normKey == key {
					db[i].alive = false
					break
				}
			}
			continue
		}

		// Addition step: verify RUP first, then RAT fallback
		if !isRUP(step.Literals) && !isRAT(step.Literals) {
			return false, fmt.Errorf("cdcl/drat: step %d clause %v failed both RUP and RAT verification", stepIdx, step.Literals)
		}

		if len(step.Literals) == 0 {
			return true, nil
		}

		dedup, taut, key := canonicalClauseKey(step.Literals)
		if !taut {
			db = append(db, activeClause{lits: dedup, normKey: key, alive: true})
		}
	}

	return false, errors.New("cdcl/drat: proof completed without deriving empty clause 0")
}
