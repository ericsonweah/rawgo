package test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

const (
	// DefaultMaxSnapshotBytes bounds golden file sizes (2 MiB).
	DefaultMaxSnapshotBytes = 2 * 1024 * 1024
)

var (
	// ErrUnsafeSnapshotPath is returned when a snapshot name escapes the golden directory or is a symlink.
	ErrUnsafeSnapshotPath = errors.New("rawgo-test: unsafe snapshot path")
	// ErrSnapshotUpdateForbiddenInCI is returned when snapshot update mode is enabled while CI=true.
	ErrSnapshotUpdateForbiddenInCI = errors.New("rawgo-test: snapshot update refused while CI=true")
	// ErrSnapshotTooLarge is returned when snapshot content exceeds MaxSnapshotBytes.
	ErrSnapshotTooLarge = errors.New("rawgo-test: snapshot exceeds maximum byte limit")
)

var (
	goldenLocksMu sync.Mutex
	goldenLocks   = make(map[string]*sync.Mutex)

	iso8601ScrubberRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})\b`)
	uuidScrubberRe    = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
)

func lockForGoldenPath(absPath string) *sync.Mutex {
	goldenLocksMu.Lock()
	defer goldenLocksMu.Unlock()
	m, ok := goldenLocks[absPath]
	if !ok {
		m = &sync.Mutex{}
		goldenLocks[absPath] = m
	}
	return m
}

// Scrubber normalizes dynamic text before snapshot comparison or persistence.
type Scrubber func(string) string

// GoldenConfig configures GoldenSnapshot behavior.
type GoldenConfig struct {
	Dir              string
	Update           bool
	AllowUpdateInCI  bool
	AllowSymlinks    bool
	MaxSnapshotBytes int
	Scrubbers        []Scrubber
}

// GoldenOption customizes GoldenConfig.
type GoldenOption func(*GoldenConfig)

func defaultGoldenConfig() GoldenConfig {
	update := os.Getenv("RAWGO_UPDATE_GOLDEN") == "1"
	return GoldenConfig{
		Dir:              "testdata/golden",
		Update:           update,
		MaxSnapshotBytes: DefaultMaxSnapshotBytes,
	}
}

// WithGoldenDir sets the base directory for golden files (default "testdata/golden").
func WithGoldenDir(dir string) GoldenOption {
	return func(c *GoldenConfig) {
		if strings.TrimSpace(dir) != "" {
			c.Dir = dir
		}
	}
}

// WithUpdateGolden explicitly enables or disables golden file update mode.
func WithUpdateGolden(update bool) GoldenOption {
	return func(c *GoldenConfig) {
		c.Update = update
	}
}

// WithAllowUpdateInCI permits golden file updates even when CI=true.
func WithAllowUpdateInCI(allow bool) GoldenOption {
	return func(c *GoldenConfig) {
		c.AllowUpdateInCI = allow
	}
}

// WithMaxSnapshotBytes sets the maximum allowed snapshot size in bytes.
func WithMaxSnapshotBytes(maxBytes int) GoldenOption {
	return func(c *GoldenConfig) {
		if maxBytes > 0 {
			c.MaxSnapshotBytes = maxBytes
		}
	}
}

// WithScrubber appends a deterministic Scrubber applied to actual output.
func WithScrubber(s Scrubber) GoldenOption {
	return func(c *GoldenConfig) {
		if s != nil {
			c.Scrubbers = append(c.Scrubbers, s)
		}
	}
}

// WithTimestampScrubber replaces RFC3339/ISO-8601 timestamps with "<TIMESTAMP>".
func WithTimestampScrubber() GoldenOption {
	return WithScrubber(func(s string) string {
		return iso8601ScrubberRe.ReplaceAllString(s, "<TIMESTAMP>")
	})
}

// WithUUIDScrubber replaces standard UUID strings with "<UUID>".
func WithUUIDScrubber() GoldenOption {
	return WithScrubber(func(s string) string {
		return uuidScrubberRe.ReplaceAllString(s, "<UUID>")
	})
}

// WithRegexScrubber replaces matches of pattern with replacement.
func WithRegexScrubber(pattern, replacement string) GoldenOption {
	re := regexp.MustCompile(pattern)
	return WithScrubber(func(s string) string {
		return re.ReplaceAllString(s, replacement)
	})
}

// AssertGolden compares actual against the named golden file under testdata/golden (or WithGoldenDir).
// Comparison is the default; files are only created or updated when explicitly opted in via
// WithUpdateGolden(true) or RAWGO_UPDATE_GOLDEN=1.
func AssertGolden(tb testing.TB, name string, actual []byte, opts ...GoldenOption) bool {
	tb.Helper()
	err := CompareOrUpdateGolden(name, actual, opts...)
	if err == nil {
		return true
	}
	reportFailure(tb, false, fmt.Sprintf("[AssertGolden %q] %v", name, err))
	return false
}

// RequireGolden compares actual against the named golden file and stops the test on mismatch.
func RequireGolden(tb testing.TB, name string, actual []byte, opts ...GoldenOption) {
	tb.Helper()
	if !AssertGolden(tb, name, actual, opts...) {
		failNowSafe(tb)
	}
}

// AssertGoldenJSON canonicalizes actualJSON (or marshals v if not a string/[]byte) and compares it against name.
func AssertGoldenJSON(tb testing.TB, name string, actualJSON []byte, opts ...GoldenOption) bool {
	tb.Helper()
	canon, err := CanonicalizeJSON(actualJSON)
	if err != nil {
		reportFailure(tb, false, fmt.Sprintf("[AssertGoldenJSON %q] invalid JSON: %v", name, err))
		return false
	}
	canon = append(canon, '\n')
	return AssertGolden(tb, name, canon, opts...)
}

// CompareOrUpdateGolden executes the golden comparison or atomic update and returns an error on mismatch or safety violation.
func CompareOrUpdateGolden(name string, actual []byte, opts ...GoldenOption) error {
	cfg := defaultGoldenConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	cleanRel, err := ValidateSafeRelPath(name)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafeSnapshotPath, err)
	}
	if cfg.MaxSnapshotBytes > 0 && len(actual) > cfg.MaxSnapshotBytes {
		return fmt.Errorf("%w: got %d bytes, limit %d bytes", ErrSnapshotTooLarge, len(actual), cfg.MaxSnapshotBytes)
	}

	normActual := normalizeLineEndings(string(actual))
	for _, scrub := range cfg.Scrubbers {
		normActual = scrub(normActual)
	}

	baseAbs, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return err
	}
	targetAbs := filepath.Join(baseAbs, cleanRel)
	relCheck, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || strings.HasPrefix(relCheck, "..") {
		return fmt.Errorf("%w: %q escapes %q", ErrUnsafeSnapshotPath, name, cfg.Dir)
	}

	pathLock := lockForGoldenPath(targetAbs)
	pathLock.Lock()
	defer pathLock.Unlock()

	if !cfg.AllowSymlinks {
		if err := rejectSymlinkComponents(baseAbs, targetAbs); err != nil {
			return err
		}
	}

	if cfg.Update {
		if isCIEnvironment() && !cfg.AllowUpdateInCI {
			return ErrSnapshotUpdateForbiddenInCI
		}
		return writeGoldenAtomically(targetAbs, []byte(normActual))
	}

	rawExpected, err := os.ReadFile(targetAbs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("golden file %q does not exist (re-run with RAWGO_UPDATE_GOLDEN=1 or WithUpdateGolden(true) to create)", targetAbs)
		}
		return fmt.Errorf("read golden file %q: %w", targetAbs, err)
	}
	if cfg.MaxSnapshotBytes > 0 && len(rawExpected) > cfg.MaxSnapshotBytes {
		return fmt.Errorf("%w: existing golden file is %d bytes, limit %d bytes", ErrSnapshotTooLarge, len(rawExpected), cfg.MaxSnapshotBytes)
	}

	normExpected := normalizeLineEndings(string(rawExpected))
	if normActual == normExpected {
		return nil
	}
	return fmt.Errorf("snapshot mismatch for %s:\n%s", cleanRel, DiffStrings(normExpected, normActual, DefaultMaxDiffBytes))
}

func normalizeLineEndings(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func isCIEnvironment() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("CI")))
	return v == "true" || v == "1"
}

func rejectSymlinkComponents(baseAbs, targetAbs string) error {
	// Check every existing path component from baseAbs down to targetAbs.
	cur := baseAbs
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(baseAbs); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: base golden directory %q is a symlink", ErrUnsafeSnapshotPath, baseAbs)
		}
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: target path component %q is a symlink", ErrUnsafeSnapshotPath, cur)
		}
	}
	return nil
}

func writeGoldenAtomically(targetAbs string, data []byte) error {
	parent := filepath.Dir(targetAbs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("mkdir %q: %w", parent, err)
	}
	tmp, err := os.CreateTemp(parent, ".golden-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp golden file: %w", err)
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetAbs); err != nil {
		return fmt.Errorf("atomic rename golden file: %w", err)
	}
	success = true
	return nil
}
