package scheduler

import "math"

// WorkerTaskAssignment represents an optimal O(N^3) Hungarian worker-to-job assignment inside primitives/scheduler.
type WorkerTaskAssignment struct {
	WorkerToJob []int   `json:"worker_to_job"`
	TotalCost   float64 `json:"total_cost"`
}

// AssignJobsHungarian solves the minimum-latency/minimum-cost worker-to-job assignment in O(N^2 * M) time.
func AssignJobsHungarian(costMatrix [][]float64) WorkerTaskAssignment {
	n := len(costMatrix)
	if n == 0 {
		return WorkerTaskAssignment{}
	}
	m := len(costMatrix[0])
	if m < n {
		return WorkerTaskAssignment{}
	}
	u := make([]float64, n+1)
	v := make([]float64, m+1)
	p := make([]int, m+1)
	way := make([]int, m+1)

	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]float64, m+1)
		used := make([]bool, m+1)
		for j := 1; j <= m; j++ {
			minv[j] = math.Inf(1)
		}
		for {
			used[j0] = true
			i0 := p[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= m; j++ {
				if !used[j] {
					cur := costMatrix[i0-1][j-1] - u[i0] - v[j]
					if cur < minv[j] {
						minv[j] = cur
						way[j] = j0
					}
					if minv[j] < delta {
						delta = minv[j]
						j1 = j
					}
				}
			}
			for j := 0; j <= m; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
			if j0 == 0 {
				break
			}
		}
	}

	assign := make([]int, n)
	total := 0.0
	for j := 1; j <= m; j++ {
		if p[j] > 0 {
			w := p[j] - 1
			job := j - 1
			assign[w] = job
			total += costMatrix[w][job]
		}
	}
	return WorkerTaskAssignment{
		WorkerToJob: assign,
		TotalCost:   total,
	}
}
