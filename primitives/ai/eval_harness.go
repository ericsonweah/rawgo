package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// EvalGrade holds the normalized score [0.0..1.0], pass boolean, and diagnostic reason from a single Grader.
type EvalGrade struct {
	Grader string  `json:"grader"`
	Score  float64 `json:"score"`
	Passed bool    `json:"passed"`
	Reason string  `json:"reason,omitempty"`
}

// Grader evaluates a model Response against an EvalCase.
type Grader interface {
	Name() string
	Grade(ctx context.Context, tc EvalCase, resp *Response) (EvalGrade, error)
}

// EvalCase defines one reproducible benchmark/regression test case in an EvalSuite.
type EvalCase struct {
	ID                  string            `json:"id"`
	Description         string            `json:"description,omitempty"`
	SystemInstruction   string            `json:"system_instruction,omitempty"`
	Prompt              string            `json:"prompt"`
	ExpectedExact       string            `json:"expected_exact,omitempty"`
	ExpectedContains    []string          `json:"expected_contains,omitempty"`
	ForbiddenSubstrings []string          `json:"forbidden_substrings,omitempty"`
	ExpectedRegex       string            `json:"expected_regex,omitempty"`
	RequiredJSONFields  []string          `json:"required_json_fields,omitempty"`
	ExpectedTools       []string          `json:"expected_tools,omitempty"`
	ForbiddenTools      []string          `json:"forbidden_tools,omitempty"`
	ReferenceSemantic   string            `json:"reference_semantic,omitempty"`
	SemanticThreshold   float64           `json:"semantic_threshold,omitempty"`
	RubricCriteria      string            `json:"rubric_criteria,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	Graders             []Grader          `json:"-"`
}

// EvalCaseResult captures execution latency, token usage, individual grades, and overall pass status for an EvalCase.
type EvalCaseResult struct {
	ID          string      `json:"id"`
	Passed      bool        `json:"passed"`
	MeanScore   float64     `json:"mean_score"`
	OutputText  string      `json:"output_text"`
	ToolsCalled []string    `json:"tools_called,omitempty"`
	Grades      []EvalGrade `json:"grades"`
	LatencyMS   float64     `json:"latency_ms"`
	Usage       Usage       `json:"usage"`
	Error       string      `json:"error,omitempty"`
}

// EvalSuiteConfig configures concurrent execution of an AI evaluation dataset.
type EvalSuiteConfig struct {
	SuiteName      string
	Client         *Client
	Provider       string
	Model          string
	Cases          []EvalCase
	ToolRegistry   *ToolRegistry // When non-nil, executes cases via RunToolLoop instead of single-turn Generate
	MaxConcurrency int           // Worker pool size (default 4)
	CaseTimeout    time.Duration // Per-case deadline (default 30s)
	JudgeClient    *Client       // Optional judge Client for RubricCriteria cases (defaults to Client)
}

// EvalReport aggregates suite-wide pass rate, latency quantiles, token consumption, and per-case results.
type EvalReport struct {
	SuiteName   string           `json:"suite_name"`
	TotalCases  int              `json:"total_cases"`
	PassedCases int              `json:"passed_cases"`
	FailedCases int              `json:"failed_cases"`
	PassRate    float64          `json:"pass_rate"`
	MeanScore   float64          `json:"mean_score"`
	P50Latency  float64          `json:"p50_latency_ms"`
	P95Latency  float64          `json:"p95_latency_ms"`
	TotalTokens int64            `json:"total_tokens"`
	Results     []EvalCaseResult `json:"results"`
}

// LoadEvalCasesJSON parses a JSON array of EvalCase definitions from disk.
func LoadEvalCasesJSON(path string) ([]EvalCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cases []EvalCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("ai: decode eval cases JSON: %w", err)
	}
	return cases, nil
}

// RunEvalSuite executes cfg.Cases across a bounded worker pool while preserving deterministic case ordering.
func RunEvalSuite(ctx context.Context, cfg EvalSuiteConfig) (*EvalReport, error) {
	if cfg.Client == nil {
		return nil, errors.New("ai: EvalSuiteConfig.Client cannot be nil")
	}
	if len(cfg.Cases) == 0 {
		return nil, errors.New("ai: EvalSuiteConfig.Cases cannot be empty")
	}
	workers := cfg.MaxConcurrency
	if workers <= 0 {
		workers = 4
	}
	if workers > len(cfg.Cases) {
		workers = len(cfg.Cases)
	}
	timeout := cfg.CaseTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	suiteName := strings.TrimSpace(cfg.SuiteName)
	if suiteName == "" {
		suiteName = "default-eval-suite"
	}

	results := make([]EvalCaseResult, len(cfg.Cases))
	jobs := make(chan int, len(cfg.Cases))
	for i := range cfg.Cases {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					results[idx] = EvalCaseResult{
						ID:    cfg.Cases[idx].ID,
						Error: ctx.Err().Error(),
					}
					continue
				}
				results[idx] = executeSingleEvalCase(ctx, cfg, cfg.Cases[idx], timeout)
			}
		}()
	}
	wg.Wait()

	rep := &EvalReport{
		SuiteName:  suiteName,
		TotalCases: len(cfg.Cases),
		Results:    results,
	}
	latencies := make([]float64, 0, len(results))
	var scoreSum float64
	for _, r := range results {
		if r.Passed {
			rep.PassedCases++
		} else {
			rep.FailedCases++
		}
		scoreSum += r.MeanScore
		rep.TotalTokens += r.Usage.TotalTokens
		latencies = append(latencies, r.LatencyMS)
	}
	rep.PassRate = float64(rep.PassedCases) / float64(rep.TotalCases)
	rep.MeanScore = scoreSum / float64(rep.TotalCases)
	sort.Float64s(latencies)
	rep.P50Latency = percentileSorted(latencies, 0.50)
	rep.P95Latency = percentileSorted(latencies, 0.95)
	return rep, nil
}

func percentileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * q)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func executeSingleEvalCase(parentCtx context.Context, cfg EvalSuiteConfig, tc EvalCase, timeout time.Duration) EvalCaseResult {
	caseCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	res := EvalCaseResult{ID: tc.ID}
	start := time.Now()

	req := &Request{
		Provider:          cfg.Provider,
		Model:             cfg.Model,
		SystemInstruction: tc.SystemInstruction,
		Prompt:            tc.Prompt,
		Metadata:          tc.Metadata,
	}

	var resp *Response
	var err error
	if cfg.ToolRegistry != nil {
		resp, err = RunToolLoop(caseCtx, cfg.Client, req, cfg.ToolRegistry, ToolLoopOptions{
			MaxTurns:       6,
			MaxConcurrency: 4,
		})
	} else {
		resp, err = cfg.Client.Generate(caseCtx, req)
	}
	res.LatencyMS = float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		res.Error = err.Error()
		return res
	}

	res.OutputText = resp.Text
	res.Usage = resp.Usage
	res.ToolsCalled = collectCalledToolNames(resp)

	graders := buildEffectiveGraders(cfg, tc)
	if len(graders) == 0 {
		res.Passed = true
		res.MeanScore = 1.0
		return res
	}

	allPassed := true
	var sum float64
	for _, g := range graders {
		grade, gErr := g.Grade(caseCtx, tc, resp)
		if gErr != nil {
			grade = EvalGrade{
				Grader: g.Name(),
				Score:  0,
				Passed: false,
				Reason: gErr.Error(),
			}
		}
		if !grade.Passed {
			allPassed = false
		}
		sum += grade.Score
		res.Grades = append(res.Grades, grade)
	}
	res.Passed = allPassed
	res.MeanScore = sum / float64(len(graders))
	return res
}

func collectCalledToolNames(resp *Response) []string {
	if resp == nil {
		return nil
	}
	var names []string
	for _, st := range resp.Steps {
		if st.Type == StepFunctionCall && st.FunctionCall != nil {
			names = append(names, st.FunctionCall.Name)
		}
	}
	for _, tc := range resp.ToolCalls {
		names = append(names, tc.Name)
	}
	return names
}

func buildEffectiveGraders(cfg EvalSuiteConfig, tc EvalCase) []Grader {
	var out []Grader
	if tc.ExpectedExact != "" {
		out = append(out, ExactMatchGrader{Expected: tc.ExpectedExact})
	}
	if len(tc.ExpectedContains) > 0 {
		out = append(out, ContainsAllGrader{Substrings: tc.ExpectedContains})
	}
	if len(tc.ForbiddenSubstrings) > 0 {
		out = append(out, ForbiddenSubstringsGrader{Forbidden: tc.ForbiddenSubstrings})
	}
	if tc.ExpectedRegex != "" {
		out = append(out, RegexMatchGrader{Pattern: tc.ExpectedRegex})
	}
	if len(tc.RequiredJSONFields) > 0 {
		out = append(out, JSONSchemaFieldsGrader{RequiredFields: tc.RequiredJSONFields})
	}
	if len(tc.ExpectedTools) > 0 || len(tc.ForbiddenTools) > 0 {
		out = append(out, ToolTrajectoryGrader{
			ExpectedTools:  tc.ExpectedTools,
			ForbiddenTools: tc.ForbiddenTools,
		})
	}
	if tc.ReferenceSemantic != "" {
		thresh := tc.SemanticThreshold
		if thresh <= 0 {
			thresh = 0.85
		}
		out = append(out, SemanticSimilarityGrader{
			Client:    cfg.Client,
			Provider:  cfg.Provider,
			Reference: tc.ReferenceSemantic,
			Threshold: thresh,
		})
	}
	if tc.RubricCriteria != "" {
		judge := cfg.JudgeClient
		if judge == nil {
			judge = cfg.Client
		}
		out = append(out, RubricJudgeGrader{
			JudgeClient: judge,
			Criteria:    tc.RubricCriteria,
			MinScore:    0.7,
		})
	}
	out = append(out, tc.Graders...)
	return out
}

// --- Built-in Deterministic, Trajectory, Semantic & LLM-Rubric Graders ---

// ExactMatchGrader verifies trimmed case-sensitive equality.
type ExactMatchGrader struct {
	Expected string
}

func (ExactMatchGrader) Name() string { return "exact_match" }

func (g ExactMatchGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	got := strings.TrimSpace(resp.Text)
	want := strings.TrimSpace(g.Expected)
	if got == want {
		return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
	}
	return EvalGrade{
		Grader: g.Name(),
		Score:  0,
		Passed: false,
		Reason: fmt.Sprintf("got %q, want exact %q", got, want),
	}, nil
}

// ContainsAllGrader checks that every required substring appears case-insensitively in resp.Text.
type ContainsAllGrader struct {
	Substrings []string
}

func (ContainsAllGrader) Name() string { return "contains_all" }

func (g ContainsAllGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	if len(g.Substrings) == 0 {
		return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
	}
	lower := strings.ToLower(resp.Text)
	var missing []string
	matched := 0
	for _, sub := range g.Substrings {
		if strings.Contains(lower, strings.ToLower(sub)) {
			matched++
		} else {
			missing = append(missing, sub)
		}
	}
	score := float64(matched) / float64(len(g.Substrings))
	if len(missing) == 0 {
		return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
	}
	return EvalGrade{
		Grader: g.Name(),
		Score:  score,
		Passed: false,
		Reason: fmt.Sprintf("missing substrings: %v", missing),
	}, nil
}

// ForbiddenSubstringsGrader fails if any forbidden phrase appears in resp.Text.
type ForbiddenSubstringsGrader struct {
	Forbidden []string
}

func (ForbiddenSubstringsGrader) Name() string { return "forbidden_substrings" }

func (g ForbiddenSubstringsGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	lower := strings.ToLower(resp.Text)
	for _, bad := range g.Forbidden {
		if bad != "" && strings.Contains(lower, strings.ToLower(bad)) {
			return EvalGrade{
				Grader: g.Name(),
				Score:  0,
				Passed: false,
				Reason: fmt.Sprintf("output contained forbidden substring %q", bad),
			}, nil
		}
	}
	return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
}

// RegexMatchGrader checks resp.Text against a regular expression.
type RegexMatchGrader struct {
	Pattern string
}

func (RegexMatchGrader) Name() string { return "regex_match" }

func (g RegexMatchGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	re, err := regexp.Compile(g.Pattern)
	if err != nil {
		return EvalGrade{}, err
	}
	if re.MatchString(resp.Text) {
		return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
	}
	return EvalGrade{
		Grader: g.Name(),
		Score:  0,
		Passed: false,
		Reason: fmt.Sprintf("output did not match regex %q", g.Pattern),
	}, nil
}

// JSONSchemaFieldsGrader verifies resp.Text is valid JSON containing all RequiredFields.
type JSONSchemaFieldsGrader struct {
	RequiredFields []string
}

func (JSONSchemaFieldsGrader) Name() string { return "json_fields" }

func (g JSONSchemaFieldsGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &obj); err != nil {
		return EvalGrade{
			Grader: g.Name(),
			Score:  0,
			Passed: false,
			Reason: fmt.Sprintf("invalid JSON object: %v", err),
		}, nil
	}
	var missing []string
	for _, f := range g.RequiredFields {
		if _, ok := obj[f]; !ok {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return EvalGrade{
			Grader: g.Name(),
			Score:  float64(len(g.RequiredFields)-len(missing)) / float64(len(g.RequiredFields)),
			Passed: false,
			Reason: fmt.Sprintf("missing JSON fields: %v", missing),
		}, nil
	}
	return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
}

// ToolTrajectoryGrader validates multi-turn agent tool trajectories (expected vs. forbidden tool invocations).
type ToolTrajectoryGrader struct {
	ExpectedTools  []string
	ForbiddenTools []string
}

func (ToolTrajectoryGrader) Name() string { return "tool_trajectory" }

func (g ToolTrajectoryGrader) Grade(_ context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	called := collectCalledToolNames(resp)
	for _, bad := range g.ForbiddenTools {
		if slices.Contains(called, bad) {
			return EvalGrade{
				Grader: g.Name(),
				Score:  0,
				Passed: false,
				Reason: fmt.Sprintf("agent invoked forbidden tool %q (trajectory=%v)", bad, called),
			}, nil
		}
	}
	var missing []string
	for _, exp := range g.ExpectedTools {
		if !slices.Contains(called, exp) {
			missing = append(missing, exp)
		}
	}
	if len(missing) > 0 {
		return EvalGrade{
			Grader: g.Name(),
			Score:  float64(len(g.ExpectedTools)-len(missing)) / float64(max(1, len(g.ExpectedTools))),
			Passed: false,
			Reason: fmt.Sprintf("missing expected tools %v (trajectory=%v)", missing, called),
		}, nil
	}
	return EvalGrade{Grader: g.Name(), Score: 1.0, Passed: true}, nil
}

// SemanticSimilarityGrader embeds both resp.Text and Reference and checks cosine similarity >= Threshold.
type SemanticSimilarityGrader struct {
	Client    *Client
	Provider  string
	Reference string
	Threshold float64
}

func (SemanticSimilarityGrader) Name() string { return "semantic_similarity" }

func (g SemanticSimilarityGrader) Grade(ctx context.Context, _ EvalCase, resp *Response) (EvalGrade, error) {
	emb, err := g.Client.Embed(ctx, &EmbedRequest{
		Provider: g.Provider,
		Inputs:   []string{resp.Text, g.Reference},
	})
	if err != nil {
		return EvalGrade{}, err
	}
	if len(emb.Embeddings) < 2 {
		return EvalGrade{}, errors.New("ai: expected 2 embeddings for semantic grading")
	}
	v1 := normalizeVector(emb.Embeddings[0])
	v2 := normalizeVector(emb.Embeddings[1])
	sim := dotProduct(v1, v2)
	passed := sim >= g.Threshold
	return EvalGrade{
		Grader: g.Name(),
		Score:  max(0, sim),
		Passed: passed,
		Reason: fmt.Sprintf("cosine_similarity=%.4f (threshold=%.4f)", sim, g.Threshold),
	}, nil
}

// RubricJudgeGrader invokes a structured LLM-as-a-Judge rubric returning score [0..1] + rationale.
type RubricJudgeGrader struct {
	JudgeClient *Client
	Criteria    string
	MinScore    float64
}

type rubricJudgeOutput struct {
	Score     float64 `json:"score" ai:"description=Score between 0.0 and 1.0,required"`
	Rationale string  `json:"rationale" ai:"description=Concise explanation of score,required"`
}

func (RubricJudgeGrader) Name() string { return "rubric_judge" }

func (g RubricJudgeGrader) Grade(ctx context.Context, tc EvalCase, resp *Response) (EvalGrade, error) {
	minScore := g.MinScore
	if minScore <= 0 {
		minScore = 0.7
	}
	prompt := fmt.Sprintf("Evaluate the model output against the rubric.\nUser Prompt: %s\nModel Output: %s\nRubric: %s",
		tc.Prompt, resp.Text, g.Criteria)
	verdict, _, err := GenerateStructured[rubricJudgeOutput](ctx, g.JudgeClient, &Request{
		Prompt: prompt,
	})
	if err != nil {
		return EvalGrade{}, err
	}
	score := min(1.0, max(0.0, verdict.Score))
	return EvalGrade{
		Grader: g.Name(),
		Score:  score,
		Passed: score >= minScore,
		Reason: verdict.Rationale,
	}, nil
}
