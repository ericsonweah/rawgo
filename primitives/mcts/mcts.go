package mcts

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidGame indicates an unsupported built-in game or invalid board/heap state.
	ErrInvalidGame = errors.New("mcts: invalid game specification or terminal/illegal root state")
	// ErrInvalidPolicy indicates an unknown MCTS selection policy.
	ErrInvalidPolicy = errors.New("mcts: unsupported selection policy (expected \"uct\", \"puct\", or \"rave\")")
)

// GameState defines the zero-dependency sequential two-player zero-sum game contract.
// Players are +1 (Maximizer) and -1 (Minimizer); TerminalOutcome returns payoff in [-1, +1] for Player +1.
type GameState interface {
	CurrentPlayer() int
	LegalActions() []int
	ApplyAction(action int) GameState
	IsTerminal() bool
	TerminalOutcome() float64
	StateKey() string
}

// ActionStat summarizes root child statistics after MCTS search.
type ActionStat struct {
	Action           int     `json:"action"`
	Visits           int     `json:"visits"`
	VisitShare       float64 `json:"visit_share"`
	MeanValuePlayer  float64 `json:"mean_value_player"`
	AMAFVisits       int     `json:"amaf_visits,omitempty"`
	AMAFValuePlayer  float64 `json:"amaf_value_player,omitempty"`
	ExactMinimaxVal  float64 `json:"exact_minimax_val"`
	IsMinimaxOptimal bool    `json:"is_minimax_optimal"`
}

// SearchRequest configures Kocsis-Szepesvari UCT, AlphaZero PUCT, or Gelly-Silver MC-RAVE search.
type SearchRequest struct {
	Game              string  `json:"game,omitempty"`               // "tictactoe" (default) or "nim"
	Policy            string  `json:"policy,omitempty"`             // "uct" (default), "puct", or "rave"
	Board             []int   `json:"board,omitempty"`              // 9-cell row-major Tic-Tac-Toe board in {-1, 0, +1}
	PlayerToMove      int     `json:"player_to_move,omitempty"`     // +1 or -1
	NimHeaps          []int   `json:"nim_heaps,omitempty"`          // heap sizes >= 0 for Sprague-Grundy Nim
	Iterations        int     `json:"iterations,omitempty"`         // default 2000
	ExplorationC      float64 `json:"exploration_c,omitempty"`      // default sqrt(2)
	RAVEBias          float64 `json:"rave_bias,omitempty"`          // default 0.02
	Seed              uint64  `json:"seed,omitempty"`               // deterministic PRNG seed
	VerifyWithMinimax bool    `json:"verify_with_minimax,omitempty"`
}

// SearchResult summarizes the MCTS search tree, root action statistics, Principal Variation,
// exact Alpha-Beta Minimax cross-check, and formal conservation & optimality certificates.
type SearchResult struct {
	Game                       string       `json:"game"`
	Policy                     string       `json:"policy"`
	PlayerToMove               int          `json:"player_to_move"`
	Iterations                 int          `json:"iterations"`
	TreeNodesAllocated         int          `json:"tree_nodes_allocated"`
	MaxTreeDepth               int          `json:"max_tree_depth"`
	BestAction                 int          `json:"best_action"`
	RootMeanValuePlusOne       float64      `json:"root_mean_value_plus_one"`
	ExactMinimaxValuePlusOne   float64      `json:"exact_minimax_value_plus_one"`
	OptimalRootActions         []int        `json:"optimal_root_actions"`
	PrincipalVariation         []int        `json:"principal_variation"`
	ActionStats                []ActionStat `json:"action_stats"`
	VisitConservationVerified  bool         `json:"visit_conservation_verified"`
	ValueBoundsVerified        bool         `json:"value_bounds_verified"`
	MinimaxOptimalMoveVerified bool         `json:"minimax_optimal_move_verified"`
}

// --- Built-in Game 1: 3x3 Tic-Tac-Toe ---

type ticTacToeState struct {
	board  [9]int
	player int
}

var tttLines = [8][3]int{
	{0, 1, 2}, {3, 4, 5}, {6, 7, 8},
	{0, 3, 6}, {1, 4, 7}, {2, 5, 8},
	{0, 4, 8}, {2, 4, 6},
}

func (s ticTacToeState) winner() int {
	for _, ln := range tttLines {
		a := s.board[ln[0]]
		if a != 0 && a == s.board[ln[1]] && a == s.board[ln[2]] {
			return a
		}
	}
	return 0
}

func (s ticTacToeState) CurrentPlayer() int { return s.player }

func (s ticTacToeState) LegalActions() []int {
	if s.winner() != 0 {
		return nil
	}
	out := make([]int, 0, 9)
	for i, v := range s.board {
		if v == 0 {
			out = append(out, i)
		}
	}
	return out
}

func (s ticTacToeState) ApplyAction(action int) GameState {
	ns := s
	ns.board[action] = s.player
	ns.player = -s.player
	return ns
}

func (s ticTacToeState) IsTerminal() bool {
	if s.winner() != 0 {
		return true
	}
	for _, v := range s.board {
		if v == 0 {
			return false
		}
	}
	return true
}

func (s ticTacToeState) TerminalOutcome() float64 {
	return float64(s.winner())
}

func (s ticTacToeState) StateKey() string {
	var b [11]byte
	for i, v := range s.board {
		switch v {
		case 1:
			b[i] = 'X'
		case -1:
			b[i] = 'O'
		default:
			b[i] = '.'
		}
	}
	b[9] = ':'
	if s.player == 1 {
		b[10] = '+'
	} else {
		b[10] = '-'
	}
	return string(b[:])
}

// --- Built-in Game 2: Multi-Heap Sprague-Grundy Normal-Play Nim ---
// Action encoding: (heapIndex * 100) + removeCount (removeCount >= 1).

type nimState struct {
	heaps  []int
	player int
}

func (s nimState) CurrentPlayer() int { return s.player }

func (s nimState) IsTerminal() bool {
	for _, h := range s.heaps {
		if h > 0 {
			return false
		}
	}
	return true
}

func (s nimState) TerminalOutcome() float64 {
	// In normal-play Nim, the player who just took the last stone (-s.player) wins!
	return float64(-s.player)
}

func (s nimState) LegalActions() []int {
	var actions []int
	for i, h := range s.heaps {
		for rem := 1; rem <= h; rem++ {
			actions = append(actions, i*100+rem)
		}
	}
	return actions
}

func (s nimState) ApplyAction(action int) GameState {
	hi := action / 100
	rem := action % 100
	nh := make([]int, len(s.heaps))
	copy(nh, s.heaps)
	nh[hi] -= rem
	return nimState{heaps: nh, player: -s.player}
}

func (s nimState) StateKey() string {
	var sb strings.Builder
	for i, h := range s.heaps {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(h))
	}
	sb.WriteByte(':')
	sb.WriteString(strconv.Itoa(s.player))
	return sb.String()
}

// --- Deterministic xorshift64* PRNG ---

type xorShift64 struct {
	s uint64
}

func newRNG(seed uint64) *xorShift64 {
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	return &xorShift64{s: seed}
}

func (r *xorShift64) intn(n int) int {
	x := r.s
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.s = x
	return int((x * 0x2545F4914F6CDD1D) % uint64(n))
}

// --- MCTS Tree Node ---

type treeNode struct {
	state       GameState
	parent      *treeNode
	actionFromP int
	depth       int
	untried     []int
	children    []*treeNode
	prior       float64
	visits      int
	valueSum    float64 // cumulative TerminalOutcome for Player +1
	amafVisits  map[int]int
	amafSum     map[int]float64
}

func newTreeNode(st GameState, parent *treeNode, action int, prior float64) *treeNode {
	var untried []int
	if !st.IsTerminal() {
		untried = st.LegalActions()
	}
	d := 0
	if parent != nil {
		d = parent.depth + 1
	}
	return &treeNode{
		state:       st,
		parent:      parent,
		actionFromP: action,
		depth:       d,
		untried:     untried,
		prior:       prior,
		amafVisits:  make(map[int]int),
		amafSum:     make(map[int]float64),
	}
}

func selectChildScore(parent *treeNode, ch *treeNode, policy string, cParam, raveBias float64) float64 {
	pSign := float64(parent.state.CurrentPlayer())
	if ch.visits == 0 {
		if policy == "puct" {
			return cParam * ch.prior * math.Sqrt(float64(parent.visits)+1.0)
		}
		return 1e9
	}
	qPlayer := pSign * (ch.valueSum / float64(ch.visits))
	switch policy {
	case "uct":
		return qPlayer + cParam*math.Sqrt(math.Log(float64(parent.visits))/float64(ch.visits))
	case "puct":
		return qPlayer + cParam*ch.prior*math.Sqrt(float64(parent.visits))/(1.0+float64(ch.visits))
	case "rave":
		nA := ch.amafVisits[ch.actionFromP]
		// Parent holds AMAF stats for moves played by parent.state.CurrentPlayer()
		nA = parent.amafVisits[ch.actionFromP]
		qBlend := qPlayer
		if nA > 0 {
			qAMAF := pSign * (parent.amafSum[ch.actionFromP] / float64(nA))
			nf := float64(ch.visits)
			naf := float64(nA)
			beta := naf / (nf + naf + 4.0*raveBias*raveBias*nf*naf)
			qBlend = (1.0-beta)*qPlayer + beta*qAMAF
		}
		return qBlend + cParam*math.Sqrt(math.Log(float64(parent.visits))/float64(ch.visits))
	default:
		return qPlayer
	}
}

// ExactMinimaxAlphaBeta solves a finite GameState via memoized Alpha-Beta pruning,
// returning exact payoff V*(s) for Player +1 and all minimax-optimal root actions.
func ExactMinimaxAlphaBeta(root GameState) (float64, []int) {
	memo := make(map[string]float64, 1024)
	var alphabeta func(st GameState, alpha, beta float64) float64
	alphabeta = func(st GameState, alpha, beta float64) float64 {
		if st.IsTerminal() {
			return st.TerminalOutcome()
		}
		key := st.StateKey()
		if v, ok := memo[key]; ok && alpha <= -1.0 && beta >= 1.0 {
			return v
		}
		actions := st.LegalActions()
		if st.CurrentPlayer() == 1 {
			val := -2.0
			for _, a := range actions {
				sc := alphabeta(st.ApplyAction(a), alpha, beta)
				if sc > val {
					val = sc
				}
				if val > alpha {
					alpha = val
				}
				if alpha >= beta {
					break
				}
			}
			if alpha <= -1.0 && beta >= 1.0 {
				memo[key] = val
			}
			return val
		}
		val := 2.0
		for _, a := range actions {
			sc := alphabeta(st.ApplyAction(a), alpha, beta)
			if sc < val {
				val = sc
			}
			if val < beta {
				beta = val
			}
			if alpha >= beta {
				break
			}
		}
		if alpha <= -1.0 && beta >= 1.0 {
			memo[key] = val
		}
		return val
	}

	if root.IsTerminal() {
		return root.TerminalOutcome(), nil
	}
	actions := root.LegalActions()
	scores := make([]float64, len(actions))
	best := -2.0
	if root.CurrentPlayer() == -1 {
		best = 2.0
	}
	for i, a := range actions {
		sc := alphabeta(root.ApplyAction(a), -2.0, 2.0)
		scores[i] = sc
		if root.CurrentPlayer() == 1 && sc > best {
			best = sc
		} else if root.CurrentPlayer() == -1 && sc < best {
			best = sc
		}
	}
	var opt []int
	for i, a := range actions {
		if math.Abs(scores[i]-best) <= 1e-12 {
			opt = append(opt, a)
		}
	}
	return best, opt
}

// SearchState executes MCTS over any GameState implementation.
func SearchState(rootState GameState, gameName string, req SearchRequest) (SearchResult, error) {
	if rootState == nil || rootState.IsTerminal() {
		return SearchResult{}, ErrInvalidGame
	}
	policy := req.Policy
	if policy == "" {
		policy = "uct"
	}
	if policy != "uct" && policy != "puct" && policy != "rave" {
		return SearchResult{}, ErrInvalidPolicy
	}
	iters := req.Iterations
	if iters <= 0 {
		iters = 2000
	}
	cParam := req.ExplorationC
	if cParam <= 0 {
		cParam = math.Sqrt2
	}
	raveBias := req.RAVEBias
	if raveBias <= 0 {
		raveBias = 0.02
	}
	rng := newRNG(req.Seed)

	root := newTreeNode(rootState, nil, -1, 1.0)
	nodesAllocated := 1
	maxDepth := 0

	type playedMove struct {
		player int
		action int
	}

	for it := 0; it < iters; it++ {
		node := root
		var trajectory []playedMove

		// 1. Selection
		for !node.state.IsTerminal() && len(node.untried) == 0 && len(node.children) > 0 {
			bestScore := -1e18
			var bestChild *treeNode
			for _, ch := range node.children {
				sc := selectChildScore(node, ch, policy, cParam, raveBias)
				if sc > bestScore {
					bestScore = sc
					bestChild = ch
				}
			}
			trajectory = append(trajectory, playedMove{player: node.state.CurrentPlayer(), action: bestChild.actionFromP})
			node = bestChild
		}

		// 2. Expansion
		if !node.state.IsTerminal() && len(node.untried) > 0 {
			pick := rng.intn(len(node.untried))
			act := node.untried[pick]
			node.untried[pick] = node.untried[len(node.untried)-1]
			node.untried = node.untried[:len(node.untried)-1]

			nextSt := node.state.ApplyAction(act)
			prior := 1.0 / float64(len(node.state.LegalActions()))
			ch := newTreeNode(nextSt, node, act, prior)
			node.children = append(node.children, ch)
			trajectory = append(trajectory, playedMove{player: node.state.CurrentPlayer(), action: act})
			node = ch
			nodesAllocated++
			if node.depth > maxDepth {
				maxDepth = node.depth
			}
		}

		// 3. Simulation (Playout)
		simSt := node.state
		for !simSt.IsTerminal() {
			acts := simSt.LegalActions()
			a := acts[rng.intn(len(acts))]
			trajectory = append(trajectory, playedMove{player: simSt.CurrentPlayer(), action: a})
			simSt = simSt.ApplyAction(a)
		}
		outcome := simSt.TerminalOutcome()

		// 4. Backpropagation (+ AMAF update for RAVE)
		treeDepth := node.depth
		for cur := node; cur != nil; cur = cur.parent {
			cur.visits++
			cur.valueSum += outcome
			if policy == "rave" && !cur.state.IsTerminal() {
				pCur := cur.state.CurrentPlayer()
				seen := make(map[int]bool)
				for idx := cur.depth; idx < len(trajectory); idx++ {
					pm := trajectory[idx]
					if pm.player == pCur && !seen[pm.action] {
						seen[pm.action] = true
						cur.amafVisits[pm.action]++
						cur.amafSum[pm.action] += outcome
					}
				}
			}
			_ = treeDepth
		}
	}

	// Verify node invariants across entire tree
	boundsOK := true
	var auditTree func(n *treeNode)
	auditTree = func(n *treeNode) {
		if n.visits > 0 {
			mean := n.valueSum / float64(n.visits)
			if math.Abs(mean) > 1.0+1e-11 {
				boundsOK = false
			}
		}
		for _, ch := range n.children {
			auditTree(ch)
		}
	}
	auditTree(root)

	childVisitSum := 0
	for _, ch := range root.children {
		childVisitSum += ch.visits
	}
	// Root absorbs 0 terminal expansions when root is non-terminal; on it==0 root expands a child
	// so root.visits == childVisitSum!
	visitConsOK := root.visits == iters && childVisitSum == iters

	exactVal, optActs := 0.0, []int(nil)
	optSet := make(map[int]bool)
	childMinimax := make(map[int]float64)
	if req.VerifyWithMinimax {
		exactVal, optActs = ExactMinimaxAlphaBeta(rootState)
		for _, oa := range optActs {
			optSet[oa] = true
		}
		for _, ch := range root.children {
			cv, _ := ExactMinimaxAlphaBeta(ch.state)
			childMinimax[ch.actionFromP] = cv
		}
	}

	sort.Slice(root.children, func(i, j int) bool {
		if root.children[i].visits != root.children[j].visits {
			return root.children[i].visits > root.children[j].visits
		}
		return root.children[i].actionFromP < root.children[j].actionFromP
	})

	pSign := float64(rootState.CurrentPlayer())
	stats := make([]ActionStat, len(root.children))
	for i, ch := range root.children {
		amafN := root.amafVisits[ch.actionFromP]
		amafV := 0.0
		if amafN > 0 {
			amafV = pSign * (root.amafSum[ch.actionFromP] / float64(amafN))
		}
		stats[i] = ActionStat{
			Action:           ch.actionFromP,
			Visits:           ch.visits,
			VisitShare:       float64(ch.visits) / float64(root.visits),
			MeanValuePlayer:  pSign * (ch.valueSum / float64(ch.visits)),
			AMAFVisits:       amafN,
			AMAFValuePlayer:  amafV,
			ExactMinimaxVal:  childMinimax[ch.actionFromP],
			IsMinimaxOptimal: optSet[ch.actionFromP],
		}
	}

	bestAction := root.children[0].actionFromP
	// Extract Principal Variation along highest-visit path
	var pv []int
	for cur := root; len(cur.children) > 0; {
		bestCh := cur.children[0]
		for _, ch := range cur.children[1:] {
			if ch.visits > bestCh.visits {
				bestCh = ch
			}
		}
		if bestCh.visits == 0 {
			break
		}
		pv = append(pv, bestCh.actionFromP)
		cur = bestCh
	}

	minimaxOK := !req.VerifyWithMinimax || optSet[bestAction]

	return SearchResult{
		Game:                       gameName,
		Policy:                     policy,
		PlayerToMove:               rootState.CurrentPlayer(),
		Iterations:                 iters,
		TreeNodesAllocated:         nodesAllocated,
		MaxTreeDepth:               maxDepth,
		BestAction:                 bestAction,
		RootMeanValuePlusOne:       root.valueSum / float64(root.visits),
		ExactMinimaxValuePlusOne:   exactVal,
		OptimalRootActions:         optActs,
		PrincipalVariation:         pv,
		ActionStats:                stats,
		VisitConservationVerified:  visitConsOK,
		ValueBoundsVerified:        boundsOK,
		MinimaxOptimalMoveVerified: minimaxOK,
	}, nil
}

// Search builds one of the built-in games ("tictactoe" or "nim") and runs MCTS + optional Alpha-Beta verification.
func Search(req SearchRequest) (SearchResult, error) {
	game := req.Game
	if game == "" {
		game = "tictactoe"
	}
	player := req.PlayerToMove
	if player != 1 && player != -1 {
		player = 1
	}

	switch game {
	case "tictactoe":
		var b [9]int
		if len(req.Board) > 0 {
			if len(req.Board) != 9 {
				return SearchResult{}, ErrInvalidGame
			}
			for i, v := range req.Board {
				if v != -1 && v != 0 && v != 1 {
					return SearchResult{}, ErrInvalidGame
				}
				b[i] = v
			}
		}
		return SearchState(ticTacToeState{board: b, player: player}, "tictactoe", req)

	case "nim":
		if len(req.NimHeaps) == 0 {
			return SearchResult{}, ErrInvalidGame
		}
		heaps := make([]int, len(req.NimHeaps))
		for i, h := range req.NimHeaps {
			if h < 0 || h > 20 {
				return SearchResult{}, ErrInvalidGame
			}
			heaps[i] = h
		}
		return SearchState(nimState{heaps: heaps, player: player}, "nim", req)

	default:
		return SearchResult{}, fmt.Errorf("mcts: unsupported game %q", game)
	}
}

// BuildTacticalForkMCTSBenchmark returns a 3x3 Tic-Tac-Toe midgame position for X (+1):
//
//	X . .
//	. O .
//	. X O
//
// Wait: let's inspect exact threats:
// Board = [1, 0, 0,  0, 0, -1,  -1, 0, 1] -> X at (0,8) diagonal, O at (5,6):
// Playing action 2 (top-right corner) creates a lethal double-threat fork on (0,1,2) AND (2,5? no, 5 is O -> wait: let's check!)
// With X at 0 and 2, and O at 3 and 6? Wait: O at 3 and 1 -> let's use X at {0, 6}? If O is at {3, 4}, O threatens 5.
// Even cleaner: X at {0, 8}, O at {1, 5}:
//   X O .   (0=+1, 1=-1, 2=0)
//   . . O   (3=0,  4=0,  5=-1)
//   . . X   (6=0,  7=0,  8=+1)
// If X plays 6 (bottom-left): X simultaneously threatens 3 (col 0: 0,3,6) AND 7 (row 2: 6,7,8) AND 4 (diag? no)!
// O has NO two-in-a-row threat, so 6 (or 4!) is a forced winning move (+1), whereas playing 2 or 7 allows O to defend!
func BuildTacticalForkMCTSBenchmark() SearchRequest {
	return SearchRequest{
		Game:              "tictactoe",
		Policy:            "uct",
		Board:             []int{1, -1, 0, 0, 0, -1, 0, 0, 1},
		PlayerToMove:      1,
		Iterations:        2400,
		ExplorationC:      math.Sqrt2,
		Seed:              20261110,
		VerifyWithMinimax: true,
	}
}
