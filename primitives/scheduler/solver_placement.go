package scheduler

import (
	"fmt"
	"sort"
	"strings"
)

// WorkerNodeProfile describes the CPU, Memory, and topological label capacity of a scheduler worker node.
type WorkerNodeProfile struct {
	NodeID    string            `json:"node_id"`
	CPUMillis int               `json:"cpu_millis"`
	MemoryMB  int               `json:"memory_mb"`
	Zone      string            `json:"zone,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// ScheduleResourceDemand describes the resource requirements and affinity rules for a scheduled job.
type ScheduleResourceDemand struct {
	ScheduleID        string            `json:"schedule_id"`
	CPUMillis         int               `json:"cpu_millis"`
	MemoryMB          int               `json:"memory_mb"`
	RequiredLabels    map[string]string `json:"required_labels,omitempty"`
	AntiAffinityGroup string            `json:"anti_affinity_group,omitempty"`
}

// ComputeSchedulePlacement assigns scheduled jobs to worker nodes using best-fit decreasing bin-packing
// with anti-affinity and label verification.
func ComputeSchedulePlacement(workers []WorkerNodeProfile, demands []ScheduleResourceDemand) (map[string]string, error) {
	sorted := make([]ScheduleResourceDemand, len(demands))
	copy(sorted, demands)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].CPUMillis*2+sorted[i].MemoryMB > sorted[j].CPUMillis*2+sorted[j].MemoryMB
	})

	rem := make([]WorkerNodeProfile, len(workers))
	copy(rem, workers)
	assign := make(map[string]string, len(demands))
	anti := make(map[string]map[string]bool)

	var dfs func(idx int) bool
	dfs = func(idx int) bool {
		if idx >= len(sorted) {
			return true
		}
		d := sorted[idx]
		type cand struct {
			idx   int
			slack int
		}
		var cands []cand
		for i, w := range rem {
			if w.CPUMillis < d.CPUMillis || w.MemoryMB < d.MemoryMB {
				continue
			}
			if d.AntiAffinityGroup != "" && anti[w.NodeID][d.AntiAffinityGroup] {
				continue
			}
			ok := true
			for k, v := range d.RequiredLabels {
				if strings.TrimSpace(w.Labels[k]) != strings.TrimSpace(v) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			cands = append(cands, cand{idx: i, slack: (w.CPUMillis - d.CPUMillis) + (w.MemoryMB - d.MemoryMB)})
		}
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].slack < cands[j].slack })
		for _, c := range cands {
			wID := rem[c.idx].NodeID
			rem[c.idx].CPUMillis -= d.CPUMillis
			rem[c.idx].MemoryMB -= d.MemoryMB
			if d.AntiAffinityGroup != "" {
				if anti[wID] == nil {
					anti[wID] = make(map[string]bool)
				}
				anti[wID][d.AntiAffinityGroup] = true
			}
			assign[d.ScheduleID] = wID
			if dfs(idx + 1) {
				return true
			}
			delete(assign, d.ScheduleID)
			if d.AntiAffinityGroup != "" {
				delete(anti[wID], d.AntiAffinityGroup)
			}
			rem[c.idx].CPUMillis += d.CPUMillis
			rem[c.idx].MemoryMB += d.MemoryMB
		}
		return false
	}

	if !dfs(0) {
		return nil, fmt.Errorf("%w: no feasible worker placement for scheduled demands", ErrCapacityExceeded)
	}
	return assign, nil
}
