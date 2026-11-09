// Package pareto provides a zero-dependency multi-objective and black-box evolutionary
// optimization engine implementing Deb's NSGA-II (Fast Non-Dominated Sorting and Crowding
// Distance), 2D Lebesgue Hypervolume indicator, Metropolis-Hastings Simulated Annealing,
// and adaptive (mu/mu_W, lambda) Evolution Strategy using only the Go standard library.
package pareto

import (
	"errors"
	"math"
	"sort"
)

var (
	ErrEmptyPopulation = errors.New("pareto: candidate population must not be empty")
	ErrInvalidBounds   = errors.New("pareto: invalid variable bounds")
)

// Candidate represents a multi-objective decision vector and its evaluated objectives (minimization).
type Candidate struct {
	ID               string    `json:"id"`
	Variables        []float64 `json:"variables"`
	Objectives       []float64 `json:"objectives"`
	Rank             int       `json:"rank"`
	CrowdingDistance float64   `json:"crowding_distance"`
}

// Dominates returns true iff objective vector a Pareto-dominates b (all a[i] <= b[i] and at least one a[i] < b[i]).
func Dominates(a, b []float64) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	strictlyBetter := false
	for i := range a {
		if a[i] > b[i] {
			return false
		}
		if a[i] < b[i] {
			strictlyBetter = true
		}
	}
	return strictlyBetter
}

// FastNonDominatedSort partitions candidates into Pareto fronts F_0, F_1, ... using Deb's O(M N^2)
// algorithm, populates Rank and CrowdingDistance in-place, and returns the sorted fronts of indices.
func FastNonDominatedSort(pop []Candidate) ([][]int, error) {
	n := len(pop)
	if n == 0 {
		return nil, ErrEmptyPopulation
	}
	domCount := make([]int, n)
	dominatedSet := make([][]int, n)
	var fronts [][]int
	var firstFront []int

	for p := 0; p < n; p++ {
		for q := 0; q < n; q++ {
			if p == q {
				continue
			}
			if Dominates(pop[p].Objectives, pop[q].Objectives) {
				dominatedSet[p] = append(dominatedSet[p], q)
			} else if Dominates(pop[q].Objectives, pop[p].Objectives) {
				domCount[p]++
			}
		}
		if domCount[p] == 0 {
			pop[p].Rank = 0
			firstFront = append(firstFront, p)
		}
	}

	fronts = append(fronts, firstFront)
	rank := 0
	for len(fronts[rank]) > 0 {
		var nextFront []int
		for _, p := range fronts[rank] {
			for _, q := range dominatedSet[p] {
				domCount[q]--
				if domCount[q] == 0 {
					pop[q].Rank = rank + 1
					nextFront = append(nextFront, q)
				}
			}
		}
		if len(nextFront) == 0 {
			break
		}
		fronts = append(fronts, nextFront)
		rank++
	}

	for _, front := range fronts {
		ComputeCrowdingDistances(pop, front)
	}
	return fronts, nil
}

// ComputeCrowdingDistances calculates NSGA-II crowding distances for the candidate indices in front.
func ComputeCrowdingDistances(pop []Candidate, front []int) {
	l := len(front)
	if l == 0 {
		return
	}
	for _, idx := range front {
		pop[idx].CrowdingDistance = 0
	}
	if l <= 2 {
		for _, idx := range front {
			pop[idx].CrowdingDistance = 1e9
		}
		return
	}
	numObj := len(pop[front[0]].Objectives)
	order := make([]int, l)
	copy(order, front)

	for m := 0; m < numObj; m++ {
		sort.Slice(order, func(i, j int) bool {
			return pop[order[i]].Objectives[m] < pop[order[j]].Objectives[m]
		})
		pop[order[0]].CrowdingDistance = 1e9
		pop[order[l-1]].CrowdingDistance = 1e9
		fMin := pop[order[0]].Objectives[m]
		fMax := pop[order[l-1]].Objectives[m]
		span := fMax - fMin
		if span <= 1e-12 {
			continue
		}
		for i := 1; i < l-1; i++ {
			if pop[order[i]].CrowdingDistance < 1e8 {
				pop[order[i]].CrowdingDistance += (pop[order[i+1]].Objectives[m] - pop[order[i-1]].Objectives[m]) / span
			}
		}
	}
}

// Hypervolume2D computes the exact 2D Lebesgue hypervolume dominated by a set of 2-objective
// candidates relative to reference point ref = [ref0, ref1] (minimization).
func Hypervolume2D(candidates []Candidate, ref [2]float64) float64 {
	var valid [][2]float64
	for _, c := range candidates {
		if len(c.Objectives) >= 2 && c.Objectives[0] < ref[0] && c.Objectives[1] < ref[1] {
			valid = append(valid, [2]float64{c.Objectives[0], c.Objectives[1]})
		}
	}
	if len(valid) == 0 {
		return 0
	}
	// Sort ascending by objective 0
	sort.Slice(valid, func(i, j int) bool {
		if math.Abs(valid[i][0]-valid[j][0]) > 1e-12 {
			return valid[i][0] < valid[j][0]
		}
		return valid[i][1] < valid[j][1]
	})

	hv := 0.0
	currentTopY := ref[1]
	for _, pt := range valid {
		if pt[1] < currentTopY {
			width := ref[0] - pt[0]
			height := currentTopY - pt[1]
			hv += width * height
			currentTopY = pt[1]
		}
	}
	return hv
}

type splitMix64 struct {
	state uint64
}

func (s *splitMix64) nextUint64() uint64 {
	s.state += 0x9E3779B97F4A7C15
	z := s.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (s *splitMix64) nextFloat64() float64 {
	return float64(s.nextUint64()>>11) / float64(uint64(1)<<53)
}

func (s *splitMix64) nextNormFloat64() float64 {
	u1 := math.Max(1e-12, s.nextFloat64())
	u2 := s.nextFloat64()
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
}

// OptimizeNSGA2 runs Deb's elitist NSGA-II multi-objective evolutionary algorithm for popSize
// candidates over generations and returns the final Pareto-sorted population.
func OptimizeNSGA2(
	lower, upper []float64,
	popSize, generations int,
	seed uint64,
	eval func(x []float64) []float64,
) ([]Candidate, error) {
	dim := len(lower)
	if dim == 0 || len(upper) != dim || popSize < 4 {
		return nil, ErrInvalidBounds
	}
	for d := 0; d < dim; d++ {
		if upper[d] <= lower[d] {
			return nil, ErrInvalidBounds
		}
	}
	rng := &splitMix64{state: seed ^ 0xA5A5A5A55A5A5A5A}

	pop := make([]Candidate, popSize)
	for i := 0; i < popSize; i++ {
		x := make([]float64, dim)
		for d := 0; d < dim; d++ {
			x[d] = lower[d] + rng.nextFloat64()*(upper[d]-lower[d])
		}
		pop[i] = Candidate{
			Variables:  x,
			Objectives: eval(x),
		}
	}
	_, _ = FastNonDominatedSort(pop)

	betterInTournament := func(a, b Candidate) Candidate {
		if a.Rank != b.Rank {
			if a.Rank < b.Rank {
				return a
			}
			return b
		}
		if a.CrowdingDistance > b.CrowdingDistance {
			return a
		}
		return b
	}

	for gen := 0; gen < generations; gen++ {
		offspring := make([]Candidate, 0, popSize)
		for len(offspring) < popSize {
			p1 := betterInTournament(
				pop[int(rng.nextUint64()%uint64(popSize))],
				pop[int(rng.nextUint64()%uint64(popSize))],
			)
			p2 := betterInTournament(
				pop[int(rng.nextUint64()%uint64(popSize))],
				pop[int(rng.nextUint64()%uint64(popSize))],
			)
			childX := make([]float64, dim)
			for d := 0; d < dim; d++ {
				alpha := rng.nextFloat64()
				v := alpha*p1.Variables[d] + (1.0-alpha)*p2.Variables[d]
				if rng.nextFloat64() < 0.25 {
					v += rng.nextNormFloat64() * 0.08 * (upper[d] - lower[d])
				}
				if v < lower[d] {
					v = lower[d]
				} else if v > upper[d] {
					v = upper[d]
				}
				childX[d] = v
			}
			offspring = append(offspring, Candidate{
				Variables:  childX,
				Objectives: eval(childX),
			})
		}

		combined := append(pop, offspring...)
		fronts, _ := FastNonDominatedSort(combined)

		nextPop := make([]Candidate, 0, popSize)
		for _, front := range fronts {
			if len(nextPop)+len(front) <= popSize {
				for _, idx := range front {
					nextPop = append(nextPop, combined[idx])
				}
			} else {
				sort.Slice(front, func(i, j int) bool {
					return combined[front[i]].CrowdingDistance > combined[front[j]].CrowdingDistance
				})
				rem := popSize - len(nextPop)
				for k := 0; k < rem; k++ {
					nextPop = append(nextPop, combined[front[k]])
				}
				break
			}
		}
		pop = nextPop
	}

	_, _ = FastNonDominatedSort(pop)
	return pop, nil
}

// AnnealingResult reports the best solution discovered by Simulated Annealing.
type AnnealingResult struct {
	BestVariables []float64 `json:"best_variables"`
	BestEnergy    float64   `json:"best_energy"`
	AcceptedMoves int       `json:"accepted_moves"`
}

// OptimizeSimulatedAnnealing minimizes energy(x) over [lower, upper] using Metropolis-Hastings
// Boltzmann acceptance and geometric cooling.
func OptimizeSimulatedAnnealing(
	lower, upper []float64,
	initialTemp, coolingRate float64,
	steps int,
	seed uint64,
	energy func(x []float64) float64,
) (*AnnealingResult, error) {
	dim := len(lower)
	if dim == 0 || len(upper) != dim || initialTemp <= 0 || coolingRate <= 0 || coolingRate >= 1 {
		return nil, ErrInvalidBounds
	}
	rng := &splitMix64{state: seed ^ 0x123456789ABCDEF0}

	curX := make([]float64, dim)
	bestX := make([]float64, dim)
	for d := 0; d < dim; d++ {
		if upper[d] <= lower[d] {
			return nil, ErrInvalidBounds
		}
		curX[d] = 0.5 * (lower[d] + upper[d])
		bestX[d] = curX[d]
	}
	curE := energy(curX)
	bestE := curE
	temp := initialTemp
	accepted := 0

	candX := make([]float64, dim)
	for step := 0; step < steps; step++ {
		scale := math.Max(0.005, math.Sqrt(temp/initialTemp))
		useBest := (step%4 == 0)
		for d := 0; d < dim; d++ {
			base := curX[d]
			if useBest {
				base = bestX[d]
			}
			v := base + rng.nextNormFloat64()*0.25*scale*(upper[d]-lower[d])
			if v < lower[d] {
				v = lower[d]
			} else if v > upper[d] {
				v = upper[d]
			}
			candX[d] = v
		}
		candE := energy(candX)
		delta := candE - curE
		if delta < 0 || rng.nextFloat64() < math.Exp(-delta/math.Max(1e-12, temp)) {
			copy(curX, candX)
			curE = candE
			accepted++
			if curE < bestE {
				bestE = curE
				copy(bestX, curX)
			}
		}
		temp *= coolingRate
	}

	return &AnnealingResult{
		BestVariables: bestX,
		BestEnergy:    bestE,
		AcceptedMoves: accepted,
	}, nil
}
