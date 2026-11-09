package cicd

import (
	"sync"
	"time"
)

// StaticAnalysisGateResult records the outcome of a CI/CD static analysis & security taint gate check.
type StaticAnalysisGateResult struct {
	PipelineName string    `json:"pipeline_name"`
	Filename     string    `json:"filename"`
	Passed       bool      `json:"passed"`
	IssueCount   int       `json:"issue_count"`
	EvaluatedAt  time.Time `json:"evaluated_at"`
}

// StaticAnalysisGateTracker tracks static analysis quality gate evaluations across CI/CD pipelines.
type StaticAnalysisGateTracker struct {
	mu      sync.RWMutex
	results []StaticAnalysisGateResult
}

// NewStaticAnalysisGateTracker creates a new StaticAnalysisGateTracker.
func NewStaticAnalysisGateTracker() *StaticAnalysisGateTracker {
	return &StaticAnalysisGateTracker{}
}

// RecordGate records a StaticAnalysisGateResult.
func (t *StaticAnalysisGateTracker) RecordGate(pipelineName, filename string, issueCount int) StaticAnalysisGateResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	res := StaticAnalysisGateResult{
		PipelineName: pipelineName,
		Filename:     filename,
		Passed:       issueCount == 0,
		IssueCount:   issueCount,
		EvaluatedAt:  time.Now().UTC(),
	}
	t.results = append(t.results, res)
	return res
}

// Results returns a copy of all recorded StaticAnalysisGateResults.
func (t *StaticAnalysisGateTracker) Results() []StaticAnalysisGateResult {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]StaticAnalysisGateResult, len(t.results))
	copy(out, t.results)
	return out
}
