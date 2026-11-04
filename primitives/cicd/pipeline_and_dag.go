package cicd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Version is the semantic version of rawgo-cicd (primitives/cicd).
const Version = "v0.2.0"

var (
	// ErrEmptyPipeline is returned when a pipeline specification has no tasks.
	ErrEmptyPipeline = errors.New("cicd: pipeline must contain at least one task")
	// ErrDuplicateTaskID is returned when two tasks share the same ID.
	ErrDuplicateTaskID = errors.New("cicd: duplicate task ID in pipeline")
	// ErrUnknownDependency is returned when a task references a non-existent upstream task in Needs.
	ErrUnknownDependency = errors.New("cicd: task references unknown dependency")
	// ErrCycleDetected is returned when task dependencies form a directed cycle.
	ErrCycleDetected = errors.New("cicd: dependency cycle detected in pipeline DAG")
)

// RunStatus represents the lifecycle state of a pipeline or task execution.
type RunStatus string

const (
	StatusPending          RunStatus = "pending"
	StatusRunning          RunStatus = "running"
	StatusAwaitingApproval RunStatus = "awaiting_approval"
	StatusSucceeded        RunStatus = "succeeded"
	StatusFailed           RunStatus = "failed"
	StatusSkipped          RunStatus = "skipped"
	StatusCancelled        RunStatus = "cancelled"
)

// ConditionFunc evaluates whether a task should execute given the current run parameters and environment.
type ConditionFunc func(params map[string]string, env map[string]string) bool

// TaskSpec defines a single task (or matrix template) within a PipelineSpec.
type TaskSpec struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	Stage            string                `json:"stage,omitempty"`
	Needs            []string              `json:"needs,omitempty"`
	Matrix           map[string][]string   `json:"matrix,omitempty"`
	Action           string                `json:"action"`
	Command          []string              `json:"command,omitempty"`
	Env              map[string]string     `json:"env,omitempty"`
	IfParamEquals    map[string]string     `json:"if_param_equals,omitempty"`
	Condition        ConditionFunc         `json:"-"`
	Timeout          time.Duration         `json:"timeout,omitempty"`
	Retries          int                   `json:"retries,omitempty"`
	RetryBackoff     time.Duration         `json:"retry_backoff,omitempty"`
	ContinueOnError  bool                  `json:"continue_on_error,omitempty"`
	RequiresApproval bool                  `json:"requires_approval,omitempty"`
	CacheKey         string                `json:"cache_key,omitempty"`
	Artifacts        []string              `json:"artifacts,omitempty"`
}

// PipelineSpec defines a declarative or programmatic CI/CD pipeline workflow.
type PipelineSpec struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Version        string            `json:"version,omitempty"`
	Parameters     map[string]string `json:"parameters,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	DefaultTimeout time.Duration     `json:"default_timeout,omitempty"`
	FailFast       bool              `json:"fail_fast,omitempty"`
	Tasks          []TaskSpec        `json:"tasks"`
}

// PlannedTask is a fully expanded, validated task node in an ExecutionPlan.
type PlannedTask struct {
	Spec       TaskSpec          `json:"spec"`
	MatrixVars map[string]string `json:"matrix_vars,omitempty"`
	Layer      int               `json:"layer"`
}

// ExecutionPlan is a validated, topologically ordered DAG execution plan.
type ExecutionPlan struct {
	PipelineID string                  `json:"pipeline_id"`
	Tasks      map[string]PlannedTask  `json:"tasks"`
	Order      []string                `json:"order"`
	Layers     [][]PlannedTask         `json:"layers"`
}

// ParsePipelineJSON parses and validates a JSON pipeline definition.
func ParsePipelineJSON(data []byte) (PipelineSpec, error) {
	var spec PipelineSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return PipelineSpec{}, fmt.Errorf("cicd: invalid pipeline JSON: %w", err)
	}
	if _, err := CompilePlan(spec); err != nil {
		return PipelineSpec{}, err
	}
	return spec, nil
}

// CompilePlan expands matrix tasks, validates all dependencies, detects cycles,
// and computes deterministic parallel topological execution layers.
func CompilePlan(spec PipelineSpec) (*ExecutionPlan, error) {
	if strings.TrimSpace(spec.ID) == "" {
		return nil, errors.New("cicd: pipeline ID is required")
	}
	if len(spec.Tasks) == 0 {
		return nil, ErrEmptyPipeline
	}

	// Step 1: Expand matrix tasks and map template task ID -> expanded task IDs
	expandedTasks := make([]PlannedTask, 0, len(spec.Tasks))
	templateToExpanded := make(map[string][]string, len(spec.Tasks))
	seenRawIDs := make(map[string]struct{}, len(spec.Tasks))

	for _, rawTask := range spec.Tasks {
		tid := strings.TrimSpace(rawTask.ID)
		if tid == "" {
			return nil, errors.New("cicd: task ID is required")
		}
		if _, dup := seenRawIDs[tid]; dup {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateTaskID, tid)
		}
		seenRawIDs[tid] = struct{}{}

		combos := expandMatrixCombinations(rawTask.Matrix)
		if len(combos) == 0 {
			cp := cloneTaskSpec(rawTask)
			cp.ID = tid
			if cp.Name == "" {
				cp.Name = tid
			}
			expandedTasks = append(expandedTasks, PlannedTask{Spec: cp})
			templateToExpanded[tid] = []string{tid}
			continue
		}

		var expIDs []string
		for _, combo := range combos {
			suffix := formatMatrixSuffix(combo)
			instID := fmt.Sprintf("%s[%s]", tid, suffix)
			cp := cloneTaskSpec(rawTask)
			cp.ID = instID
			if cp.Name == "" {
				cp.Name = instID
			} else {
				cp.Name = fmt.Sprintf("%s (%s)", cp.Name, suffix)
			}
			cp.Matrix = nil
			for k, v := range combo {
				cp.Env["MATRIX_"+strings.ToUpper(k)] = v
			}
			expandedTasks = append(expandedTasks, PlannedTask{
				Spec:       cp,
				MatrixVars: combo,
			})
			expIDs = append(expIDs, instID)
		}
		templateToExpanded[tid] = expIDs
	}

	// Step 2: Rewrite Needs references to expanded task IDs and verify existence
	taskMap := make(map[string]PlannedTask, len(expandedTasks))
	for _, pt := range expandedTasks {
		taskMap[pt.Spec.ID] = pt
	}

	inDegree := make(map[string]int, len(expandedTasks))
	dependents := make(map[string][]string, len(expandedTasks))

	for i := range expandedTasks {
		pt := &expandedTasks[i]
		var resolvedNeeds []string
		seenNeeds := make(map[string]struct{})
		for _, dep := range pt.Spec.Needs {
			dep = strings.TrimSpace(dep)
			if expList, ok := templateToExpanded[dep]; ok {
				for _, eid := range expList {
					if eid == pt.Spec.ID {
						return nil, fmt.Errorf("%w: self-dependency on %s", ErrCycleDetected, eid)
					}
					if _, seen := seenNeeds[eid]; !seen {
						seenNeeds[eid] = struct{}{}
						resolvedNeeds = append(resolvedNeeds, eid)
					}
				}
			} else if _, ok := taskMap[dep]; ok {
				if dep == pt.Spec.ID {
					return nil, fmt.Errorf("%w: self-dependency on %s", ErrCycleDetected, dep)
				}
				if _, seen := seenNeeds[dep]; !seen {
					seenNeeds[dep] = struct{}{}
					resolvedNeeds = append(resolvedNeeds, dep)
				}
			} else {
				return nil, fmt.Errorf("%w: task %q depends on %q", ErrUnknownDependency, pt.Spec.ID, dep)
			}
		}
		slices.Sort(resolvedNeeds)
		pt.Spec.Needs = resolvedNeeds
		taskMap[pt.Spec.ID] = *pt
		inDegree[pt.Spec.ID] = len(resolvedNeeds)
		for _, depID := range resolvedNeeds {
			dependents[depID] = append(dependents[depID], pt.Spec.ID)
		}
	}

	// Step 3: Kahn's level-by-level topological sort for deterministic parallel DAG layers
	var currentLayerIDs []string
	for id, deg := range inDegree {
		if deg == 0 {
			currentLayerIDs = append(currentLayerIDs, id)
		}
	}
	slices.Sort(currentLayerIDs)

	var order []string
	var layers [][]PlannedTask
	layerIdx := 0

	for len(currentLayerIDs) > 0 {
		layerTasks := make([]PlannedTask, 0, len(currentLayerIDs))
		var nextLayerIDs []string
		for _, id := range currentLayerIDs {
			pt := taskMap[id]
			pt.Layer = layerIdx
			taskMap[id] = pt
			layerTasks = append(layerTasks, pt)
			order = append(order, id)

			for _, childID := range dependents[id] {
				inDegree[childID]--
				if inDegree[childID] == 0 {
					nextLayerIDs = append(nextLayerIDs, childID)
				}
			}
		}
		slices.Sort(nextLayerIDs)
		layers = append(layers, layerTasks)
		currentLayerIDs = nextLayerIDs
		layerIdx++
	}

	if len(order) != len(expandedTasks) {
		return nil, ErrCycleDetected
	}

	return &ExecutionPlan{
		PipelineID: spec.ID,
		Tasks:      taskMap,
		Order:      order,
		Layers:     layers,
	}, nil
}

func cloneTaskSpec(t TaskSpec) TaskSpec {
	cp := t
	cp.Needs = slices.Clone(t.Needs)
	cp.Command = slices.Clone(t.Command)
	cp.Artifacts = slices.Clone(t.Artifacts)
	cp.Env = make(map[string]string, len(t.Env))
	maps.Copy(cp.Env, t.Env)
	cp.IfParamEquals = make(map[string]string, len(t.IfParamEquals))
	maps.Copy(cp.IfParamEquals, t.IfParamEquals)
	return cp
}

func expandMatrixCombinations(matrix map[string][]string) []map[string]string {
	if len(matrix) == 0 {
		return nil
	}
	keys := make([]string, 0, len(matrix))
	for k, vals := range matrix {
		if len(vals) > 0 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.SortFunc(keys, cmp.Compare[string])

	combos := []map[string]string{{}}
	for _, k := range keys {
		vals := matrix[k]
		var next []map[string]string
		for _, existing := range combos {
			for _, v := range vals {
				m := make(map[string]string, len(existing)+1)
				maps.Copy(m, existing)
				m[k] = v
				next = append(next, m)
			}
		}
		combos = next
	}
	return combos
}

func formatMatrixSuffix(combo map[string]string) string {
	keys := make([]string, 0, len(combo))
	for k := range combo {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + combo[k]
	}
	return strings.Join(parts, ",")
}
