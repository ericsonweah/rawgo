package cicd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrEnvironmentLocked is returned when attempting a concurrent deployment to a locked environment.
	ErrEnvironmentLocked = errors.New("cicd: target deployment environment is currently locked")
	// ErrPromotionPrerequisiteFailed is returned when promoting to an environment without a healthy prerequisite release.
	ErrPromotionPrerequisiteFailed = errors.New("cicd: required prerequisite environment has not succeeded for this version")
	// ErrInvalidWebhookSignature is returned when an incoming webhook signature fails HMAC verification.
	ErrInvalidWebhookSignature = errors.New("cicd: invalid webhook HMAC-SHA256 signature")
)

// DeploymentStrategy defines how a release is rolled out across an environment.
type DeploymentStrategy string

const (
	StrategyRolling   DeploymentStrategy = "rolling"
	StrategyBlueGreen DeploymentStrategy = "blue_green"
	StrategyCanary    DeploymentStrategy = "canary"
)

// DeploymentTarget is a narrow consumer-implemented contract for applying traffic/version steps
// and executing rollbacks on an operational target.
type DeploymentTarget interface {
	ApplyStep(ctx context.Context, env, version string, weightPercent int) error
	VerifyHealth(ctx context.Context, env, version string) error
	Rollback(ctx context.Context, env, restoreVersion string) error
}

// ReleaseRecord captures the outcome and rollback state of an environment deployment.
type ReleaseRecord struct {
	ReleaseID       string             `json:"release_id"`
	Environment     string             `json:"environment"`
	Version         string             `json:"version"`
	ArtifactDigest  string             `json:"artifact_digest,omitempty"`
	Strategy        DeploymentStrategy `json:"strategy"`
	Status          RunStatus          `json:"status"`
	PreviousVersion string             `json:"previous_version,omitempty"`
	RolledBack      bool               `json:"rolled_back"`
	RollbackTo      string             `json:"rollback_to,omitempty"`
	Error           string             `json:"error,omitempty"`
	StepsApplied    []int              `json:"steps_applied,omitempty"`
	Timestamp       time.Time          `json:"timestamp"`
}

// DeployRequest specifies parameters for Deploy.
type DeployRequest struct {
	Environment         string
	RequirePromotedFrom string
	Version             string
	ArtifactDigest      string
	Strategy            DeploymentStrategy
	CanaryWeights       []int
	Target              DeploymentTarget
}

// DeploymentManager coordinates environment locking, promotion checks, progressive rollout
// (Rolling, Blue-Green, Canary), health verification, and automatic rollback.
type DeploymentManager struct {
	mu            sync.Mutex
	activeLocks   map[string]string
	activeVersion map[string]string
	history       []ReleaseRecord
}

// NewDeploymentManager creates a DeploymentManager.
func NewDeploymentManager() *DeploymentManager {
	return &DeploymentManager{
		activeLocks:   make(map[string]string),
		activeVersion: make(map[string]string),
	}
}

// Deploy executes a progressive deployment to req.Environment with concurrency lock protection
// and automatic rollback to the previous healthy version if ApplyStep or VerifyHealth fails.
func (dm *DeploymentManager) Deploy(ctx context.Context, req DeployRequest) (*ReleaseRecord, error) {
	env := strings.TrimSpace(req.Environment)
	ver := strings.TrimSpace(req.Version)
	if env == "" || ver == "" {
		return nil, errors.New("cicd: environment and version are required for deployment")
	}

	dm.mu.Lock()
	if _, locked := dm.activeLocks[env]; locked {
		dm.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrEnvironmentLocked, env)
	}
	if prereq := strings.TrimSpace(req.RequirePromotedFrom); prereq != "" {
		if dm.activeVersion[prereq] != ver {
			dm.mu.Unlock()
			return nil, fmt.Errorf("%w: %s requires %s=%s", ErrPromotionPrerequisiteFailed, env, prereq, ver)
		}
	}
	releaseID := generateID("rel")
	dm.activeLocks[env] = releaseID
	prevVer := dm.activeVersion[env]
	dm.mu.Unlock()

	defer func() {
		dm.mu.Lock()
		delete(dm.activeLocks, env)
		dm.mu.Unlock()
	}()

	strategy := req.Strategy
	if strategy == "" {
		strategy = StrategyRolling
	}
	var weights []int
	switch strategy {
	case StrategyCanary:
		if len(req.CanaryWeights) > 0 {
			weights = slices.Clone(req.CanaryWeights)
		} else {
			weights = []int{10, 50, 100}
		}
	case StrategyBlueGreen:
		weights = []int{100}
	default:
		weights = []int{25, 50, 100}
	}

	rec := ReleaseRecord{
		ReleaseID:       releaseID,
		Environment:     env,
		Version:         ver,
		ArtifactDigest:  req.ArtifactDigest,
		Strategy:        strategy,
		Status:          StatusRunning,
		PreviousVersion: prevVer,
		Timestamp:       time.Now().UTC(),
	}

	var deployErr error
	for _, w := range weights {
		if req.Target != nil {
			if err := req.Target.ApplyStep(ctx, env, ver, w); err != nil {
				deployErr = err
				break
			}
			rec.StepsApplied = append(rec.StepsApplied, w)
			if err := req.Target.VerifyHealth(ctx, env, ver); err != nil {
				deployErr = err
				break
			}
		} else {
			rec.StepsApplied = append(rec.StepsApplied, w)
		}
	}

	dm.mu.Lock()
	defer dm.mu.Unlock()

	if deployErr != nil {
		rec.Status = StatusFailed
		rec.Error = deployErr.Error()
		if prevVer != "" && req.Target != nil {
			if rbErr := req.Target.Rollback(ctx, env, prevVer); rbErr == nil {
				rec.RolledBack = true
				rec.RollbackTo = prevVer
			}
		}
		dm.history = append(dm.history, rec)
		cp := rec
		return &cp, deployErr
	}

	rec.Status = StatusSucceeded
	dm.activeVersion[env] = ver
	dm.history = append(dm.history, rec)
	cp := rec
	return &cp, nil
}

// ActiveVersion returns the currently deployed healthy version in env.
func (dm *DeploymentManager) ActiveVersion(env string) string {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	return dm.activeVersion[env]
}

// History returns all recorded ReleaseRecords newest-first.
func (dm *DeploymentManager) History() []ReleaseRecord {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	out := slices.Clone(dm.history)
	slices.Reverse(out)
	return out
}

// VerifyWebhookSignature verifies an HMAC-SHA256 webhook signature (with or without "sha256=" prefix)
// in constant time.
func VerifyWebhookSignature(payload []byte, signatureHeader string, secret []byte) error {
	if len(secret) == 0 {
		return ErrInvalidWebhookSignature
	}
	sig := strings.TrimSpace(signatureHeader)
	sig = strings.TrimPrefix(sig, "sha256=")
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return ErrInvalidWebhookSignature
	}
	return nil
}

// TriggerFilter defines branch and tag matching rules for automated pipeline triggers.
type TriggerFilter struct {
	Branches []string `json:"branches,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// Match reports whether branch or tag satisfies the TriggerFilter.
func (tf TriggerFilter) Match(branch, tag string) bool {
	if len(tf.Branches) == 0 && len(tf.Tags) == 0 {
		return true
	}
	for _, pat := range tf.Branches {
		if matchGlob(pat, branch) {
			return true
		}
	}
	for _, pat := range tf.Tags {
		if matchGlob(pat, tag) {
			return true
		}
	}
	return false
}

func matchGlob(pattern, value string) bool {
	if pattern == "*" {
		return value != ""
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(value, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == value
}

// DashboardHandler returns an http.Handler serving either a JSON snapshot (when Accept: application/json
// or ?format=json is requested) or a self-contained vanilla HTML/CSS/JS CI/CD operational dashboard.
func (e *Engine) DashboardHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs, _ := e.ListRuns()
		releases := e.Deployments.History()
		cacheStats := e.Cache.Stats()

		if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"runs":        runs,
				"releases":    releases,
				"cache_stats": cacheStats,
			})
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var b strings.Builder
		b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>RawGo CI/CD Dashboard</title>`)
		b.WriteString(`<style>body{font-family:system-ui,sans-serif;margin:2rem;background:#0f172a;color:#f8fafc}table{width:100%;border-collapse:collapse;margin-top:1rem}th,td{padding:.6rem;border-bottom:1px solid #334155;text-align:left}.badge{padding:.2rem .5rem;border-radius:4px;font-size:.85rem}</style></head><body>`)
		b.WriteString(`<h1>RawGo CI/CD Operational Dashboard</h1>`)
		b.WriteString(fmt.Sprintf(`<p>Cache Hits: <strong>%d</strong> | Cache Misses: <strong>%d</strong> | Bytes Saved: <strong>%d</strong></p>`, cacheStats.Hits, cacheStats.Misses, cacheStats.BytesSaved))
		b.WriteString(`<h2>Pipeline Runs</h2><table><thead><tr><th>Run ID</th><th>Pipeline</th><th>Status</th><th>Branch</th></tr></thead><tbody>`)
		for _, run := range runs {
			b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td><span class="badge">%s</span></td><td>%s</td></tr>`,
				html.EscapeString(run.RunID),
				html.EscapeString(run.PipelineID),
				html.EscapeString(string(run.Status)),
				html.EscapeString(run.Branch),
			))
		}
		b.WriteString(`</tbody></table></body></html>`)
		_, _ = w.Write([]byte(b.String()))
	})
}
