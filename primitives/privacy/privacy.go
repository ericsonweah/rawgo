package privacy

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrPrivacyBudgetExceeded = errors.New("privacy: differential privacy (epsilon, delta) budget exceeded")
	ErrInvalidParameters     = errors.New("privacy: epsilon and sensitivity must be positive")
	ErrNoClientUpdates       = errors.New("privacy: no federated client updates submitted")
)

// AuditEntry records a single differential-privacy query consumption event.
type AuditEntry struct {
	Operation string  `json:"operation"`
	Epsilon   float64 `json:"epsilon"`
	Delta     float64 `json:"delta"`
}

// BudgetAccountant tracks cumulative (epsilon, delta) expenditure across queries.
type BudgetAccountant struct {
	mu          sync.Mutex
	maxEpsilon  float64
	maxDelta    float64
	usedEpsilon float64
	usedDelta   float64
	history     []AuditEntry
	rngState    uint64
}

// NewBudgetAccountant creates a Differential Privacy accountant with maximum (maxEpsilon, maxDelta) budget.
func NewBudgetAccountant(maxEpsilon, maxDelta float64, seed uint64) *BudgetAccountant {
	if seed == 0 {
		var b [8]byte
		_, _ = rand.Read(b[:])
		seed = binary.LittleEndian.Uint64(b[:])
		if seed == 0 {
			seed = 0x9e3779b97f4a7c15
		}
	}
	return &BudgetAccountant{
		maxEpsilon: maxEpsilon,
		maxDelta:   maxDelta,
		rngState:   seed,
	}
}

func (a *BudgetAccountant) nextUniformOpen() float64 {
	// SplitMix64 step mapped into open interval (0, 1)
	a.rngState += 0x9e3779b97f4a7c15
	z := a.rngState
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	u := (float64(z>>11) + 0.5) / float64(uint64(1)<<53)
	if u <= 1e-15 {
		u = 1e-15
	}
	if u >= 1.0-1e-15 {
		u = 1.0 - 1e-15
	}
	return u
}

func (a *BudgetAccountant) consumeLocked(op string, eps, delta float64) error {
	if eps <= 0 {
		return ErrInvalidParameters
	}
	if delta < 0 {
		return ErrInvalidParameters
	}
	if a.usedEpsilon+eps > a.maxEpsilon+1e-12 || a.usedDelta+delta > a.maxDelta+1e-12 {
		return ErrPrivacyBudgetExceeded
	}
	a.usedEpsilon += eps
	a.usedDelta += delta
	a.history = append(a.history, AuditEntry{Operation: op, Epsilon: eps, Delta: delta})
	return nil
}

// Remaining returns the remaining (epsilon, delta) budget.
func (a *BudgetAccountant) Remaining() (epsilon float64, delta float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	remEps := a.maxEpsilon - a.usedEpsilon
	if remEps < 0 {
		remEps = 0
	}
	remDelta := a.maxDelta - a.usedDelta
	if remDelta < 0 {
		remDelta = 0
	}
	return remEps, remDelta
}

// History returns a copy of all recorded DP budget audit entries.
func (a *BudgetAccountant) History() []AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, len(a.history))
	copy(out, a.history)
	return out
}

// LaplaceMechanism adds calibrated Laplace(0, sensitivity/epsilon) noise and charges epsilon to the accountant.
func (a *BudgetAccountant) LaplaceMechanism(op string, value, sensitivity, epsilon float64) (float64, error) {
	if sensitivity <= 0 || epsilon <= 0 {
		return 0, ErrInvalidParameters
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.consumeLocked(op, epsilon, 0); err != nil {
		return 0, err
	}
	scale := sensitivity / epsilon
	u := a.nextUniformOpen() - 0.5
	sign := 1.0
	if u < 0 {
		sign = -1.0
	}
	noise := -scale * sign * math.Log(1.0-2.0*math.Abs(u))
	return value + noise, nil
}

// GaussianMechanism adds calibrated Gaussian N(0, sigma^2) noise for (epsilon, delta)-DP and charges the budget.
func (a *BudgetAccountant) GaussianMechanism(op string, value, sensitivity, epsilon, delta float64) (float64, error) {
	if sensitivity <= 0 || epsilon <= 0 || delta <= 0 || delta >= 1 {
		return 0, ErrInvalidParameters
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.consumeLocked(op, epsilon, delta); err != nil {
		return 0, err
	}
	sigma := sensitivity * math.Sqrt(2.0*math.Log(1.25/delta)) / epsilon
	u1 := a.nextUniformOpen()
	u2 := a.nextUniformOpen()
	z0 := math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
	return value + z0*sigma, nil
}

// DPHistogram computes an epsilon-differentially private histogram over categorical bucket counts.
func (a *BudgetAccountant) DPHistogram(op string, counts map[string]int, epsilon float64) (map[string]float64, error) {
	// Disjoint histogram sensitivity is 1 under single-record change (parallel composition).
	if epsilon <= 0 {
		return nil, ErrInvalidParameters
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.consumeLocked(op, epsilon, 0); err != nil {
		return nil, err
	}
	scale := 1.0 / epsilon
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]float64, len(counts))
	for _, k := range keys {
		u := a.nextUniformOpen() - 0.5
		sign := 1.0
		if u < 0 {
			sign = -1.0
		}
		noise := -scale * sign * math.Log(1.0-2.0*math.Abs(u))
		noisy := float64(counts[k]) + noise
		if noisy < 0 {
			noisy = 0
		}
		out[k] = noisy
	}
	return out, nil
}

// AnonymizeConfig specifies direct identifiers, quasi-identifiers, sensitive attribute, k-anonymity, and l-diversity thresholds.
type AnonymizeConfig struct {
	DirectIdentifiers []string `json:"direct_identifiers"`
	PrefixMaskFields  map[string]int `json:"prefix_mask_fields"` // field -> visible prefix length
	NumericBuckets    map[string]int `json:"numeric_buckets"`    // field -> bucket width
	QuasiIdentifiers  []string `json:"quasi_identifiers"`
	SensitiveField    string   `json:"sensitive_field"`
	K                 int      `json:"k"`
	L                 int      `json:"l"`
}

// AnonymizeReport summarizes dataset anonymization results.
type AnonymizeReport struct {
	RecordsIn          int              `json:"records_in"`
	RecordsOut         int              `json:"records_out"`
	SuppressedRecords  int              `json:"suppressed_records"`
	EquivalenceClasses int              `json:"equivalence_classes"`
	MinClassSize       int              `json:"min_class_size"`
	MinLDiversity      int              `json:"min_l_diversity"`
	Records            []map[string]any `json:"records"`
}

// AnonymizeDataset enforces k-anonymity and l-diversity after suppressing direct identifiers and generalizing quasi-identifiers.
func AnonymizeDataset(records []map[string]any, cfg AnonymizeConfig) AnonymizeReport {
	if cfg.K <= 0 {
		cfg.K = 2
	}
	if cfg.L <= 0 {
		cfg.L = 1
	}

	generalized := make([]map[string]any, 0, len(records))
	for _, r := range records {
		cp := make(map[string]any, len(r))
		for k, v := range r {
			cp[k] = v
		}
		for _, di := range cfg.DirectIdentifiers {
			delete(cp, di)
		}
		for field, prefixLen := range cfg.PrefixMaskFields {
			if raw, ok := cp[field]; ok {
				s := fmt.Sprint(raw)
				if len(s) > prefixLen {
					cp[field] = s[:prefixLen] + strings.Repeat("*", len(s)-prefixLen)
				}
			}
		}
		for field, width := range cfg.NumericBuckets {
			if width <= 0 {
				continue
			}
			if raw, ok := cp[field]; ok {
				var val int
				switch n := raw.(type) {
				case int:
					val = n
				case float64:
					val = int(n)
				}
				lo := (val / width) * width
				hi := lo + width - 1
				cp[field] = fmt.Sprintf("[%d-%d]", lo, hi)
			}
		}
		generalized = append(generalized, cp)
	}

	// Group by quasi-identifier equivalence classes
	groups := make(map[string][]map[string]any)
	var groupOrder []string
	for _, rec := range generalized {
		var keyParts []string
		for _, qi := range cfg.QuasiIdentifiers {
			keyParts = append(keyParts, fmt.Sprintf("%s=%v", qi, rec[qi]))
		}
		key := strings.Join(keyParts, "|")
		if _, exists := groups[key]; !exists {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], rec)
	}

	var kept []map[string]any
	suppressed := 0
	eqClasses := 0
	minClass := 0
	minL := 0

	for _, key := range groupOrder {
		members := groups[key]
		distinctSensitive := make(map[string]struct{})
		if cfg.SensitiveField != "" {
			for _, m := range members {
				distinctSensitive[fmt.Sprint(m[cfg.SensitiveField])] = struct{}{}
			}
		}
		lCount := len(distinctSensitive)
		if cfg.SensitiveField == "" {
			lCount = cfg.L
		}
		if len(members) < cfg.K || lCount < cfg.L {
			suppressed += len(members)
			continue
		}
		eqClasses++
		if minClass == 0 || len(members) < minClass {
			minClass = len(members)
		}
		if minL == 0 || lCount < minL {
			minL = lCount
		}
		kept = append(kept, members...)
	}

	return AnonymizeReport{
		RecordsIn:          len(records),
		RecordsOut:         len(kept),
		SuppressedRecords:  suppressed,
		EquivalenceClasses: eqClasses,
		MinClassSize:       minClass,
		MinLDiversity:      minL,
		Records:            kept,
	}
}

// ClientUpdate represents a local model update from a federated learning participant.
type ClientUpdate struct {
	ClientID   string    `json:"client_id"`
	NumSamples int       `json:"num_samples"`
	Weights    []float64 `json:"weights"`
}

// FederatedResult contains the aggregated global weights and DP clipping diagnostics.
type FederatedResult struct {
	Round            int       `json:"round"`
	Participants     int       `json:"participants"`
	TotalSamples     int       `json:"total_samples"`
	ClippedClients   int       `json:"clipped_clients"`
	GlobalWeights    []float64 `json:"global_weights"`
	RemainingEpsilon float64   `json:"remaining_epsilon"`
}

// FedAvgCoordinator executes L2-norm clipped, sample-weighted Federated Averaging with central Differential Privacy.
type FedAvgCoordinator struct {
	mu         sync.Mutex
	round      int
	clipNorm   float64
	accountant *BudgetAccountant
}

// NewFedAvgCoordinator creates a Federated Averaging coordinator with L2 clipping norm and a DP BudgetAccountant.
func NewFedAvgCoordinator(clipNorm float64, accountant *BudgetAccountant) *FedAvgCoordinator {
	if clipNorm <= 0 {
		clipNorm = 1.0
	}
	return &FedAvgCoordinator{
		clipNorm:   clipNorm,
		accountant: accountant,
	}
}

// AggregateRound clips each client update to L2 norm <= clipNorm, computes weighted FedAvg, and injects DP Gaussian noise.
func (c *FedAvgCoordinator) AggregateRound(updates []ClientUpdate, epsilon, delta float64) (FederatedResult, error) {
	if len(updates) == 0 {
		return FederatedResult{}, ErrNoClientUpdates
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	dim := len(updates[0].Weights)
	agg := make([]float64, dim)
	totalSamples := 0
	clippedCount := 0

	for _, u := range updates {
		if len(u.Weights) != dim || u.NumSamples <= 0 {
			continue
		}
		var normSq float64
		for _, w := range u.Weights {
			normSq += w * w
		}
		norm := math.Sqrt(normSq)
		scale := 1.0
		if norm > c.clipNorm {
			scale = c.clipNorm / norm
			clippedCount++
		}
		totalSamples += u.NumSamples
		for i, w := range u.Weights {
			agg[i] += (w * scale) * float64(u.NumSamples)
		}
	}
	if totalSamples == 0 {
		return FederatedResult{}, ErrNoClientUpdates
	}

	sensitivity := c.clipNorm / float64( len(updates) )
	perCoordEps := epsilon / float64(dim)
	perCoordDelta := delta / float64(dim)

	for i := range agg {
		mean := agg[i] / float64(totalSamples)
		noisy, err := c.accountant.GaussianMechanism("fedavg_round", mean, sensitivity, perCoordEps, perCoordDelta)
		if err != nil {
			return FederatedResult{}, err
		}
		agg[i] = noisy
	}

	c.round++
	remEps, _ := c.accountant.Remaining()
	return FederatedResult{
		Round:            c.round,
		Participants:     len(updates),
		TotalSamples:     totalSamples,
		ClippedClients:   clippedCount,
		GlobalWeights:    agg,
		RemainingEpsilon: remEps,
	}, nil
}
