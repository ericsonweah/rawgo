package auth

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"
)

// RunCLI executes the standalone rawgo-auth command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printAuthUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-auth self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runAuthSelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printAuthUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-auth: unknown subcommand %q\n", args[0])
		printAuthUsage(stderr)
		return 2
	}
}

func printAuthUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-auth <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify Argon2id password hashing, lock-free RBAC Gate, and striped LoginThrottler")
}

func runAuthSelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	ph := TestPasswordHasher()
	secret := "Sovereign#GoAuth2026!"
	encoded, err := ph.HashContext(ctx, secret)
	if err != nil {
		return emitAuthError(asJSON, stdout, stderr, err)
	}
	ok, _, err := ph.VerifyContext(ctx, secret, encoded)
	if err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("Argon2id verification returned false")
		}
		return emitAuthError(asJSON, stdout, stderr, err)
	}

	gate := NewGate()
	gate.GrantRolePermissions("sre", "deploy.*")
	p := &Principal{
		AccountID: "usr-1",
		TenantID:  "prod",
		Method:    MethodPassword,
		Roles:     []string{"sre"},
	}
	if err := gate.Authorize(ctx, p, "deploy.promote", "prod"); err != nil {
		return emitAuthError(asJSON, stdout, stderr, err)
	}

	throttler := NewLoginThrottler(ThrottleConfig{MaxPairFailures: 2})
	now := time.Now().UTC()
	_, _ = throttler.RecordFailure("203.0.113.9", "alice@rawgo.dev", now)
	_, rateErr := throttler.RecordFailure("203.0.113.9", "alice@rawgo.dev", now)
	if rateErr == nil {
		return emitAuthError(asJSON, stdout, stderr, fmt.Errorf("expected LoginThrottler lockout on 2nd failure"))
	}

	report := map[string]any{
		"ok":               true,
		"primitive":        "auth",
		"argon2id_checked": true,
		"rbac_gate_ok":     true,
		"throttler_ok":     true,
		"duration_ms":      time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-auth self-test PASS (%dms)\n", report["duration_ms"])
	}
	return 0
}

func emitAuthError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "auth", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-auth error: %v\n", err)
	}
	return 1
}
