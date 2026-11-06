package test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultMaxTestOutputBytes bounds retained output per individual test or package in a report (64 KiB).
	DefaultMaxTestOutputBytes = 64 * 1024
	// DefaultMaxScannerLineBytes bounds a single JSON event line from go test -json (1 MiB).
	DefaultMaxScannerLineBytes = 1024 * 1024
)

// GoTestJSONEvent represents a single event emitted by `go test -json` (or `go build -json`).
type GoTestJSONEvent struct {
	Time        time.Time `json:"Time,omitempty"`
	Action      string    `json:"Action"`
	Package     string    `json:"Package,omitempty"`
	Test        string    `json:"Test,omitempty"`
	Elapsed     float64   `json:"Elapsed,omitempty"`
	Output      string    `json:"Output,omitempty"`
	FailedBuild string    `json:"FailedBuild,omitempty"`
	ImportPath  string    `json:"ImportPath,omitempty"`
}

// TestStatus describes the terminal outcome of a single test or package.
type TestStatus string

const (
	StatusPassed      TestStatus = "passed"
	StatusFailed      TestStatus = "failed"
	StatusSkipped     TestStatus = "skipped"
	StatusIncomplete  TestStatus = "incomplete"
	StatusBuildFailed TestStatus = "build_failed"
	StatusFlakyFailed TestStatus = "flaky_failed"
)

// TestCaseResult summarizes a single test or subtest parsed from `go test -json`.
type TestCaseResult struct {
	Package         string     `json:"package"`
	Name            string     `json:"name"`
	Status          TestStatus `json:"status"`
	ElapsedSeconds  float64    `json:"elapsed_seconds"`
	Output          string     `json:"output,omitempty"`
	OutputTruncated bool       `json:"output_truncated,omitempty"`
	Paused          bool       `json:"paused,omitempty"`
	RerunPassed     bool       `json:"rerun_passed,omitempty"`
}

// PackageResult summarizes a single Go package's test execution.
type PackageResult struct {
	Package         string           `json:"package"`
	Status          TestStatus       `json:"status"`
	Cached          bool             `json:"cached,omitempty"`
	BuildFailed     bool             `json:"build_failed,omitempty"`
	PanicDetected   bool             `json:"panic_detected,omitempty"`
	ElapsedSeconds  float64          `json:"elapsed_seconds"`
	Tests           []TestCaseResult `json:"tests,omitempty"`
	PackageOutput   string           `json:"package_output,omitempty"`
	OutputTruncated bool             `json:"output_truncated,omitempty"`
}

// SuiteReport is a complete, machine-readable and human-renderable summary of a `go test -json` run.
type SuiteReport struct {
	OverallPassed     bool            `json:"overall_passed"`
	ProcessExitCode   int             `json:"process_exit_code"`
	TotalPackages     int             `json:"total_packages"`
	PassedPackages    int             `json:"passed_packages"`
	FailedPackages    int             `json:"failed_packages"`
	TotalTests        int             `json:"total_tests"`
	PassedTests       int             `json:"passed_tests"`
	FailedTests       int             `json:"failed_tests"`
	SkippedTests      int             `json:"skipped_tests"`
	IncompleteTests   int             `json:"incomplete_tests"`
	FlakyFailedTests  int             `json:"flaky_failed_tests,omitempty"`
	MalformedLines    int             `json:"malformed_lines,omitempty"`
	Packages          []PackageResult `json:"packages"`
	DiagnosticNotices []string        `json:"diagnostic_notices,omitempty"`
}

// ReportParseOptions configures ParseTestJSONStream bounds and strictness.
type ReportParseOptions struct {
	ProcessExitCode       int
	RequireAtLeastOneTest bool
	MaxOutputBytesPerTest int
}

type activeTestAccumulator struct {
	pkg             string
	name            string
	status          TestStatus
	elapsed         float64
	paused          bool
	output          bytes.Buffer
	outputTruncated bool
}

type activePackageAccumulator struct {
	pkg             string
	status          TestStatus
	cached          bool
	buildFailed     bool
	panicDetected   bool
	elapsed         float64
	output          bytes.Buffer
	outputTruncated bool
	testOrder       []string
	tests           map[string]*activeTestAccumulator
}

// ParseTestJSONStream parses a `go test -json` stream, accurately tracking interleaved
// parallel subtests, build failures, panics, cached runs, and interrupted/incomplete tests.
// Failed, incomplete, build-failed, or non-zero exit runs NEVER produce OverallPassed=true.
func ParseTestJSONStream(r io.Reader, opts ReportParseOptions) (*SuiteReport, error) {
	maxOut := opts.MaxOutputBytesPerTest
	if maxOut <= 0 {
		maxOut = DefaultMaxTestOutputBytes
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), DefaultMaxScannerLineBytes)

	pkgOrder := make([]string, 0, 8)
	pkgs := make(map[string]*activePackageAccumulator)
	var notices []string
	malformed := 0

	getPkg := func(name string) *activePackageAccumulator {
		if name == "" {
			name = "<unknown-package>"
		}
		p, ok := pkgs[name]
		if !ok {
			p = &activePackageAccumulator{
				pkg:    name,
				status: StatusIncomplete,
				tests:  make(map[string]*activeTestAccumulator),
			}
			pkgs[name] = p
			pkgOrder = append(pkgOrder, name)
		}
		return p
	}

	appendBounded := func(buf *bytes.Buffer, truncated *bool, text string) {
		if *truncated {
			return
		}
		rem := maxOut - buf.Len()
		if rem <= 0 {
			*truncated = true
			return
		}
		if len(text) > rem {
			buf.WriteString(text[:rem])
			buf.WriteString("\n... [truncated]")
			*truncated = true
			return
		}
		buf.WriteString(text)
	}

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev GoTestJSONEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			malformed++
			if len(notices) < 16 {
				notices = append(notices, fmt.Sprintf("unparsed JSON event line: %s", truncateString(string(line), 160)))
			}
			continue
		}

		pkgKey := ev.Package
		if pkgKey == "" && ev.ImportPath != "" {
			pkgKey = ev.ImportPath
		}
		p := getPkg(pkgKey)

		if ev.FailedBuild != "" || ev.Action == "build-fail" {
			p.buildFailed = true
			p.status = StatusBuildFailed
		}
		if strings.Contains(ev.Output, "panic:") || strings.Contains(ev.Output, "fatal error:") {
			p.panicDetected = true
		}
		if strings.Contains(ev.Output, "(cached)") {
			p.cached = true
		}

		if ev.Test != "" {
			tc, ok := p.tests[ev.Test]
			if !ok {
				tc = &activeTestAccumulator{
					pkg:    p.pkg,
					name:   ev.Test,
					status: StatusIncomplete,
				}
				p.tests[ev.Test] = tc
				p.testOrder = append(p.testOrder, ev.Test)
			}
			switch ev.Action {
			case "run":
				tc.status = StatusIncomplete
			case "pause":
				tc.paused = true
			case "cont":
				tc.paused = false
			case "output":
				appendBounded(&tc.output, &tc.outputTruncated, ev.Output)
			case "pass":
				tc.status = StatusPassed
				tc.elapsed = ev.Elapsed
			case "fail":
				tc.status = StatusFailed
				tc.elapsed = ev.Elapsed
			case "skip":
				tc.status = StatusSkipped
				tc.elapsed = ev.Elapsed
			}
			continue
		}

		switch ev.Action {
		case "output", "build-output":
			appendBounded(&p.output, &p.outputTruncated, ev.Output)
		case "pass":
			if !p.buildFailed {
				p.status = StatusPassed
			}
			p.elapsed = ev.Elapsed
		case "fail", "build-fail":
			if p.buildFailed {
				p.status = StatusBuildFailed
			} else {
				p.status = StatusFailed
			}
			p.elapsed = ev.Elapsed
		case "skip":
			if p.status == StatusIncomplete {
				p.status = StatusSkipped
			}
			p.elapsed = ev.Elapsed
		}
	}

	scanErr := scanner.Err()
	if scanErr != nil {
		notices = append(notices, fmt.Sprintf("scanner error: %v", scanErr))
	}

	sort.Strings(pkgOrder)
	report := &SuiteReport{
		ProcessExitCode:   opts.ProcessExitCode,
		MalformedLines:    malformed,
		DiagnosticNotices: notices,
	}

	for _, pkgName := range pkgOrder {
		p := pkgs[pkgName]
		pr := PackageResult{
			Package:         p.pkg,
			Status:          p.status,
			Cached:          p.cached,
			BuildFailed:     p.buildFailed,
			PanicDetected:   p.panicDetected,
			ElapsedSeconds:  p.elapsed,
			PackageOutput:   p.output.String(),
			OutputTruncated: p.outputTruncated,
		}
		hasFailedTest := false
		hasIncompleteTest := false
		for _, tName := range p.testOrder {
			tc := p.tests[tName]
			res := TestCaseResult{
				Package:         tc.pkg,
				Name:            tc.name,
				Status:          tc.status,
				ElapsedSeconds:  tc.elapsed,
				Output:          tc.output.String(),
				OutputTruncated: tc.outputTruncated,
				Paused:          tc.paused,
			}
			report.TotalTests++
			switch res.Status {
			case StatusPassed:
				report.PassedTests++
			case StatusFailed:
				report.FailedTests++
				hasFailedTest = true
			case StatusSkipped:
				report.SkippedTests++
			default:
				res.Status = StatusIncomplete
				report.IncompleteTests++
				hasIncompleteTest = true
			}
			pr.Tests = append(pr.Tests, res)
		}

		if pr.BuildFailed {
			pr.Status = StatusBuildFailed
		} else if pr.PanicDetected || hasFailedTest || pr.Status == StatusFailed {
			pr.Status = StatusFailed
		} else if hasIncompleteTest || pr.Status == StatusIncomplete {
			pr.Status = StatusIncomplete
		}

		report.TotalPackages++
		if pr.Status == StatusPassed || pr.Status == StatusSkipped {
			report.PassedPackages++
		} else {
			report.FailedPackages++
		}
		report.Packages = append(report.Packages, pr)
	}

	report.OverallPassed = report.ProcessExitCode == 0 &&
		scanErr == nil &&
		report.MalformedLines == 0 &&
		report.TotalPackages > 0 &&
		report.FailedPackages == 0 &&
		report.FailedTests == 0 &&
		report.IncompleteTests == 0 &&
		(!opts.RequireAtLeastOneTest || report.TotalTests > 0)

	return report, scanErr
}

// WriteHumanSummary renders a concise, deterministic human-readable report to w.
func (s *SuiteReport) WriteHumanSummary(w io.Writer) error {
	statusWord := "PASS"
	if !s.OverallPassed {
		statusWord = "FAIL"
	}
	if _, err := fmt.Fprintf(w, "=== RawGo Test Suite Report: %s (exit=%d, pkgs=%d/%d passed, tests=%d passed, %d failed, %d skipped, %d incomplete, %d flaky_failed) ===\n",
		statusWord, s.ProcessExitCode, s.PassedPackages, s.TotalPackages,
		s.PassedTests, s.FailedTests, s.SkippedTests, s.IncompleteTests, s.FlakyFailedTests); err != nil {
		return err
	}
	for _, pkg := range s.Packages {
		cachedNote := ""
		if pkg.Cached {
			cachedNote = " (cached)"
		}
		if _, err := fmt.Fprintf(w, "  [%s] %s (%.3fs)%s\n", strings.ToUpper(string(pkg.Status)), pkg.Package, pkg.ElapsedSeconds, cachedNote); err != nil {
			return err
		}
		for _, tc := range pkg.Tests {
			if tc.Status != StatusPassed {
				if _, err := fmt.Fprintf(w, "    - %s: %s (%.3fs)\n", tc.Name, tc.Status, tc.ElapsedSeconds); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// GoTestRunConfig configures optional direct execution of `go test -json` without shell interpolation.
type GoTestRunConfig struct {
	GoBinary         string
	Dir              string
	Packages         []string
	RunPattern       string
	Race             bool
	Count            int
	Shuffle          string
	Env              []string
	RerunFailedCount int
	MaxOutputBytes   int
}

// ValidateGoTestArgs ensures package patterns and flags do not inject arbitrary tooling flags.
func ValidateGoTestArgs(cfg GoTestRunConfig) error {
	if cfg.RunPattern != "" && strings.ContainsRune(cfg.RunPattern, 0) {
		return errors.New("RunPattern contains NUL byte")
	}
	for _, pkg := range cfg.Packages {
		if strings.ContainsRune(pkg, 0) {
			return errors.New("package pattern contains NUL byte")
		}
		if strings.HasPrefix(pkg, "-") {
			return fmt.Errorf("invalid package pattern %q: must not start with '-'", pkg)
		}
	}
	return nil
}

// RunGoTest invokes the Go toolchain directly (`exec.CommandContext`, zero shell interpolation),
// parses the `go test -json` stream, and optionally performs diagnostic reruns of failed tests.
// Any test that fails on the initial run permanently keeps OverallPassed=false (marked StatusFlakyFailed
// if a rerun later passes).
func RunGoTest(ctx context.Context, cfg GoTestRunConfig) (*SuiteReport, error) {
	if err := ValidateGoTestArgs(cfg); err != nil {
		return nil, err
	}
	goBin := strings.TrimSpace(cfg.GoBinary)
	if goBin == "" {
		goBin = "go"
	} else {
		goBin = filepath.Clean(goBin)
	}

	args := []string{"test", "-json"}
	if cfg.Race {
		args = append(args, "-race")
	}
	if cfg.Count > 0 {
		args = append(args, fmt.Sprintf("-count=%d", cfg.Count))
	}
	if strings.TrimSpace(cfg.Shuffle) != "" {
		args = append(args, "-shuffle="+strings.TrimSpace(cfg.Shuffle))
	}
	if strings.TrimSpace(cfg.RunPattern) != "" {
		args = append(args, "-run", cfg.RunPattern)
	}
	pkgs := cfg.Packages
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	args = append(args, pkgs...)

	rep, err := executeGoTestOnce(ctx, goBin, cfg.Dir, cfg.Env, args, cfg.MaxOutputBytes)
	if err != nil && rep == nil {
		return nil, err
	}

	if cfg.RerunFailedCount > 0 && rep != nil && rep.FailedTests > 0 {
		for pkgIdx := range rep.Packages {
			pkg := &rep.Packages[pkgIdx]
			for tcIdx := range pkg.Tests {
				tc := &pkg.Tests[tcIdx]
				if tc.Status != StatusFailed {
					continue
				}
				for attempt := 0; attempt < cfg.RerunFailedCount; attempt++ {
					rerunArgs := []string{"test", "-json", "-count=1", "-run", "^" + regexpQuoteMeta(tc.Name) + "$", pkg.Package}
					rerunRep, _ := executeGoTestOnce(ctx, goBin, cfg.Dir, cfg.Env, rerunArgs, cfg.MaxOutputBytes)
					if rerunRep != nil && rerunRep.OverallPassed && rerunRep.PassedTests > 0 {
						tc.Status = StatusFlakyFailed
						tc.RerunPassed = true
						rep.FlakyFailedTests++
						break
					}
				}
			}
		}
		// Never allow a diagnostic rerun to turn an initial failure into OverallPassed = true.
		rep.OverallPassed = false
		if rep.ProcessExitCode == 0 {
			rep.ProcessExitCode = 1
		}
	}

	return rep, nil
}

func executeGoTestOnce(ctx context.Context, goBin, dir string, extraEnv, args []string, maxOut int) (*SuiteReport, error) {
	cmd := exec.CommandContext(ctx, goBin, args...)
	if strings.TrimSpace(dir) != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Environ(), extraEnv...)
	}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}
	rep, parseErr := ParseTestJSONStream(&outBuf, ReportParseOptions{
		ProcessExitCode:       exitCode,
		MaxOutputBytesPerTest: maxOut,
	})
	if parseErr != nil {
		return rep, parseErr
	}
	if runErr != nil && rep.OverallPassed {
		rep.OverallPassed = false
	}
	return rep, nil
}

func regexpQuoteMeta(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '+', '*', '?', '(', ')', '|', '[', ']', '{', '}', '^', '$', '.':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
