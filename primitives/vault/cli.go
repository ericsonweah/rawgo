package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"
)

type vaultSelfTestReport struct {
	OK        bool            `json:"ok"`
	Primitive string          `json:"primitive"`
	Checks    map[string]bool `json:"checks"`
	Error     string          `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-vault CLI with deterministic exit codes
// (0 = success, 1 = check/runtime failure, 2 = invalid usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printVaultUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printVaultUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "rawgo-vault %s\n", Version)
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit machine-readable JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			_, _ = fmt.Fprintf(stderr, "rawgo-vault self-test: unexpected arguments %v\n", fs.Args())
			return 2
		}
		rep := runVaultSelfTest(ctx)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			_ = enc.Encode(rep)
		} else if rep.OK {
			_, _ = fmt.Fprintf(stdout, "rawgo-vault self-test: ok (%d checks passed)\n", len(rep.Checks))
		} else {
			_, _ = fmt.Fprintf(stderr, "rawgo-vault self-test failed: %s\n", rep.Error)
		}
		if !rep.OK {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-vault: unknown subcommand %q\n", args[0])
		printVaultUsage(stderr)
		return 2
	}
}

func printVaultUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-vault <command> [flags]")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify Vault KV, TransitEngine convergent encryption/rotation, and leases")
	_, _ = fmt.Fprintln(w, "  version              Print version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help")
}

func runVaultSelfTest(ctx context.Context) vaultSelfTestReport {
	checks := make(map[string]bool, 4)
	fail := func(err error) vaultSelfTestReport {
		return vaultSelfTestReport{
			OK:        false,
			Primitive: "vault",
			Checks:    checks,
			Error:     err.Error(),
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// 1. Initialize Vault + PutSecret / GetSecret
	v := New()
	if _, err := v.Initialize(2, 3); err != nil {
		return fail(fmt.Errorf("vault initialize: %w", err))
	}
	if err := v.PutSecret("kv/app/db", map[string]string{"password": "s3cr3t-db-pw"}); err != nil {
		return fail(fmt.Errorf("put secret: %w", err))
	}
	got, err := v.GetSecret("kv/app/db")
	if err != nil || got["password"] != "s3cr3t-db-pw" {
		return fail(fmt.Errorf("get secret mismatch: %v", err))
	}
	checks["kv_secrets"] = true

	// 2. TransitEngine convergent encrypt/decrypt + key rotation & rewrap
	te := NewTransitEngine(v)
	if _, err := te.CreateTransitKey("pii-key", true); err != nil {
		return fail(fmt.Errorf("transit create key: %w", err))
	}
	plain := []byte("acct-99887766")
	tctx := []byte("tenant:selftest")
	ct1, err := te.EncryptConvergent("pii-key", plain, tctx)
	if err != nil {
		return fail(fmt.Errorf("transit encrypt: %w", err))
	}
	ct2, err := te.EncryptConvergent("pii-key", plain, tctx)
	if err != nil || ct1 != ct2 {
		return fail(fmt.Errorf("transit convergent determinism failed"))
	}
	if _, err := te.RotateTransitKey("pii-key"); err != nil {
		return fail(fmt.Errorf("transit rotate: %w", err))
	}
	rewrapped, err := te.RewrapCiphertext("pii-key", ct1, tctx)
	if err != nil {
		return fail(fmt.Errorf("transit rewrap: %w", err))
	}
	dec, err := te.DecryptTransit("pii-key", rewrapped, tctx)
	if err != nil || !bytes.Equal(dec, plain) {
		return fail(fmt.Errorf("transit decrypt failed: %v", err))
	}
	checks["transit_convergent_rotation"] = true

	// 3. Lease issue / revoke
	lease, err := v.IssueSecretLease("kv/app/db", "worker-1", 5*time.Minute, 2)
	if err != nil || lease.LeaseID == "" {
		return fail(fmt.Errorf("issue lease: %w", err))
	}
	if err := v.RevokeLease(lease.LeaseID); err != nil {
		return fail(fmt.Errorf("revoke lease: %w", err))
	}
	if _, err := v.RenewLease(lease.LeaseID, time.Minute); err == nil {
		return fail(fmt.Errorf("renew revoked lease unexpectedly succeeded"))
	}
	checks["leases"] = true

	if !v.VerifyAuditChain() {
		return fail(fmt.Errorf("audit chain verification failed"))
	}
	checks["audit_chain"] = true

	return vaultSelfTestReport{
		OK:        true,
		Primitive: "vault",
		Checks:    checks,
	}
}
