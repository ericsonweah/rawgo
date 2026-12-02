package scheduler

import (
	"slices"
	"strings"
	"time"
)

// RetentionPolicy defines deterministic snapshot/artifact lifecycle retention rules.
// Every distinct Scope retains at least MinHealthyKeep verified items even when older than MaxAge,
// ensuring automated pruning never destroys the last recoverable backup.
type RetentionPolicy struct {
	KeepLastN      int           `json:"keep_last_n"`
	MaxAge         time.Duration `json:"max_age"`
	MinHealthyKeep int           `json:"min_healthy_keep"`
	ProtectPinned  bool          `json:"protect_pinned"`
}

// RetentionCandidate describes a single snapshot, backup archive, or replica object evaluated for pruning.
type RetentionCandidate struct {
	ID        string            `json:"id"`
	Scope     string            `json:"scope"`
	CreatedAt time.Time         `json:"created_at"`
	Healthy   bool              `json:"healthy"`
	Pinned    bool              `json:"pinned"`
	SizeBytes int64             `json:"size_bytes"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// RetentionDecision records why a candidate was kept or marked for deletion.
type RetentionDecision struct {
	Candidate RetentionCandidate `json:"candidate"`
	Keep      bool               `json:"keep"`
	Reason    string             `json:"reason"`
}

// RetentionPlan summarizes the deterministic keep/prune partition computed by EvaluateRetentionPolicy.
type RetentionPlan struct {
	EvaluatedAt    time.Time            `json:"evaluated_at"`
	Kept           []RetentionCandidate `json:"kept"`
	Prune          []RetentionCandidate `json:"prune"`
	Decisions      []RetentionDecision  `json:"decisions"`
	ReclaimedBytes int64                `json:"reclaimed_bytes"`
}

// EvaluateRetentionPolicy partitions candidates per Scope (newest first) while enforcing
// pinned protection and the MinHealthyKeep safety floor.
func EvaluateRetentionPolicy(now time.Time, candidates []RetentionCandidate, policy RetentionPolicy) RetentionPlan {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	minHealthy := policy.MinHealthyKeep
	if minHealthy <= 0 {
		minHealthy = 1
	}

	byScope := make(map[string][]RetentionCandidate)
	var scopes []string
	for _, c := range candidates {
		sc := strings.TrimSpace(c.Scope)
		if sc == "" {
			sc = "default"
		}
		c.Scope = sc
		if _, exists := byScope[sc]; !exists {
			scopes = append(scopes, sc)
		}
		byScope[sc] = append(byScope[sc], c)
	}
	slices.Sort(scopes)

	plan := RetentionPlan{
		EvaluatedAt: now.UTC(),
	}

	for _, sc := range scopes {
		group := byScope[sc]
		// Sort newest CreatedAt first; break ties deterministically by ID descending.
		slices.SortFunc(group, func(a, b RetentionCandidate) int {
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if a.CreatedAt.After(b.CreatedAt) {
					return -1
				}
				return 1
			}
			return strings.Compare(b.ID, a.ID)
		})

		healthyKept := 0
		unpinnedRank := 0
		for _, item := range group {
			if policy.ProtectPinned && item.Pinned {
				if item.Healthy {
					healthyKept++
				}
				plan.Kept = append(plan.Kept, item)
				plan.Decisions = append(plan.Decisions, RetentionDecision{
					Candidate: item,
					Keep:      true,
					Reason:    "pinned",
				})
				continue
			}

			unpinnedRank++
			// Safety floor: never prune below MinHealthyKeep healthy snapshots for this scope.
			if item.Healthy && healthyKept < minHealthy {
				healthyKept++
				plan.Kept = append(plan.Kept, item)
				plan.Decisions = append(plan.Decisions, RetentionDecision{
					Candidate: item,
					Keep:      true,
					Reason:    "min_healthy_floor",
				})
				continue
			}

			exceedsCount := policy.KeepLastN > 0 && unpinnedRank > policy.KeepLastN
			exceedsAge := policy.MaxAge > 0 && !item.CreatedAt.IsZero() && now.Sub(item.CreatedAt) > policy.MaxAge

			if exceedsCount || exceedsAge {
				reason := "exceeded_keep_last_n"
				if exceedsAge && !exceedsCount {
					reason = "exceeded_max_age"
				} else if exceedsAge && exceedsCount {
					reason = "exceeded_keep_last_n_and_max_age"
				}
				plan.Prune = append(plan.Prune, item)
				plan.ReclaimedBytes += max(int64(0), item.SizeBytes)
				plan.Decisions = append(plan.Decisions, RetentionDecision{
					Candidate: item,
					Keep:      false,
					Reason:    reason,
				})
				continue
			}

			if item.Healthy {
				healthyKept++
			}
			plan.Kept = append(plan.Kept, item)
			plan.Decisions = append(plan.Decisions, RetentionDecision{
				Candidate: item,
				Keep:      true,
				Reason:    "within_retention_window",
			})
		}
	}

	return plan
}
