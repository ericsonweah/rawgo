package session

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// RunCLI executes the standalone zero-dependency rawgo-session CLI.
// Exit codes: 0 = success, 1 = runtime/verification failure, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printSessionCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printSessionCLIUsage(stdout)
		return 0
	case "self-test":
		return runSessionCLISelfTest(ctx, args[1:], stdout, stderr)
	case "bench":
		return runSessionCLIBench(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-session: unknown subcommand %q\n\n", sub)
		printSessionCLIUsage(stderr)
		return 2
	}
}

func printSessionCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-session <self-test|bench> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test  [--json]                               Verify fixation-safe sessions, scoped AAL3 step-up, and SecurityEpoch revocation")
	_, _ = fmt.Fprintln(w, "  bench      [--ops 40000] [--workers 8] [--json]   Benchmark concurrent session LoadRequest + Commit + StepUp verification")
}

func runSessionCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: %v\n", err)
		return 1
	}

	start := time.Now()
	store := NewMemoryStore()
	mgr, err := NewManager(Options{
		Secret: []byte("rawgo-session-selftest-secret-key-32b"),
		Store:  store,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: NewManager: %v\n", err)
		return 1
	}

	req1 := httptest.NewRequest(http.MethodPost, "/login", nil)
	req1.RemoteAddr = "203.0.113.10:54321"
	req1.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/129.0")
	sess, err := mgr.LoadRequest(req1)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: LoadRequest: %v\n", err)
		return 1
	}
	sess.SetUserID("user:42")
	initialID := sess.ID()

	// Elevate with WebAuthn AAL3 one-time step-up for "wire:transfer", rotating session ID.
	if _, err := sess.ElevateStepUp(ctx, StepUpGrantOptions{
		Scope:             "wire:transfer",
		AssuranceLevel:    AssuranceAAL3,
		AMR:               []string{"webauthn", "hwk"},
		TTL:               5 * time.Minute,
		OneTime:           true,
		BindClientNetwork: true,
		ClientIP:          "203.0.113.10",
		RotateSessionID:   true,
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: ElevateStepUp: %v\n", err)
		return 1
	}
	rotatedID := sess.ID()
	if rotatedID == initialID {
		_, _ = fmt.Fprintln(stderr, "rawgo-session self-test: expected RotateSessionID to rotate ID")
		return 1
	}

	// First one-time consumption succeeds; second replay attempt fails with ErrStepUpRequired.
	if _, err := sess.VerifyStepUp(StepUpRequirement{
		Scope:            "wire:transfer",
		MinAssurance:     AssuranceAAL3,
		AnyRequiredAMR:   []string{"webauthn"},
		EnforceIPBinding: true,
		ClientIP:         "203.0.113.44", // same /24 subnet
		ConsumeOneTime:   true,
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: VerifyStepUp #1 failed: %v\n", err)
		return 1
	}
	if _, err := sess.VerifyStepUp(StepUpRequirement{
		Scope:          "wire:transfer",
		ConsumeOneTime: true,
	}); !errors.Is(err, ErrStepUpRequired) {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: expected ErrStepUpRequired on consumed one-time grant, got %v\n", err)
		return 1
	}

	rec1 := httptest.NewRecorder()
	if err := mgr.Commit(ctx, rec1, sess); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: Commit: %v\n", err)
		return 1
	}
	cookies := rec1.Result().Cookies()
	if len(cookies) == 0 {
		_, _ = fmt.Fprintln(stderr, "rawgo-session self-test: missing session cookie")
		return 1
	}

	// Bump per-user SecurityEpoch -> instant fleet invalidation on next LoadRequest!
	if _, err := store.BumpUserSecurityEpoch(ctx, "user:42"); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: BumpUserSecurityEpoch: %v\n", err)
		return 1
	}
	req2 := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req2.AddCookie(cookies[0])
	if _, err := mgr.LoadRequest(req2); !errors.Is(err, ErrSessionEpochRevoked) {
		_, _ = fmt.Fprintf(stderr, "rawgo-session self-test: expected ErrSessionEpochRevoked, got %v\n", err)
		return 1
	}

	out := map[string]any{
		"ok":                    true,
		"id_rotated":            true,
		"one_time_step_up_ok":   true,
		"epoch_revocation_ok":   true,
		"duration_ms":           time.Since(start).Milliseconds(),
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(out)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-session self-test OK (%dms): fixation rotation + scoped AAL3 step-up + SecurityEpoch fleet revocation verified\n",
		out["duration_ms"])
	return 0
}

func runSessionCLIBench(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ops := fs.Int("ops", 40000, "Total HTTP session load+verify operations")
	workers := fs.Int("workers", 8, "Concurrent worker goroutines")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ops <= 0 {
		*ops = 40000
	}
	if *workers <= 0 {
		*workers = 8
	}

	mgr, err := NewManager(Options{
		Secret: []byte("rawgo-session-bench-secret-key-32b"),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-session bench: %v\n", err)
		return 1
	}

	// Seed one active session per worker.
	workerCookies := make([]*http.Cookie, *workers)
	for w := 0; w < *workers; w++ {
		r := httptest.NewRequest(http.MethodPost, "/seed", nil)
		s, _ := mgr.LoadRequest(r)
		s.SetUserID(fmt.Sprintf("user:%d", w))
		_, _ = s.ElevateStepUp(ctx, StepUpGrantOptions{
			Scope:          "billing:read",
			AssuranceLevel: AssuranceAAL2,
			AMR:            []string{"mfa"},
			TTL:            10 * time.Minute,
		})
		rec := httptest.NewRecorder()
		_ = mgr.Commit(ctx, rec, s)
		workerCookies[w] = rec.Result().Cookies()[0]
	}

	perWorker := (*ops + *workers - 1) / *workers
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			ck := workerCookies[wid]
			for i := 0; i < perWorker; i++ {
				if ctx.Err() != nil {
					return
				}
				r := httptest.NewRequest(http.MethodGet, "/billing", nil)
				r.AddCookie(ck)
				s, lErr := mgr.LoadRequest(r)
				if lErr == nil {
					_, _ = s.VerifyStepUp(StepUpRequirement{Scope: "billing:read", MinAssurance: AssuranceAAL2})
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)
	if elapsed <= 0 {
		elapsed = time.Nanosecond
	}
	totalDone := perWorker * (*workers)
	opsPerSec := float64(totalDone) / elapsed.Seconds()

	res := map[string]any{
		"ok":          true,
		"ops":         totalDone,
		"workers":     *workers,
		"elapsed_ms":  elapsed.Milliseconds(),
		"ops_per_sec": opsPerSec,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "rawgo-session bench (workers=%d): %.0f ops/sec (%d ops in %dms)\n",
		*workers, opsPerSec, totalDone, elapsed.Milliseconds())
	return 0
}
