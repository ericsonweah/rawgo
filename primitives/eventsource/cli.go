package eventsource

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// RunCLI executes the standalone CGO_ENABLED=0 rawgo-eventsource CLI.
// Exit codes: 0 = success, 1 = verification/runtime error, 2 = invalid usage.
func RunCLI(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printEventSourceCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printEventSourceCLIUsage(stdout)
		return 0
	case "self-test":
		return runEventSourceSelfTest(args[1:], stdout, stderr)
	case "verify":
		return runEventSourceVerify(args[1:], stdout, stderr)
	case "shred":
		return runEventSourceShred(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-eventsource: unknown subcommand %q\n", args[0])
		printEventSourceCLIUsage(stderr)
		return 2
	}
}

func printEventSourceCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-eventsource <command> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  self-test  Verify durable CRC32 WAL, SHA-256 hash chain, GDPR crypto-shredding & SSE catch-up")
	fmt.Fprintln(w, "  verify     Verify SHA-256 hash-chain integrity of a durable event store (--dir <path>)")
	fmt.Fprintln(w, "  shred      Cryptographically erase a subject's DEK (--dir <path> --subject <id>)")
}

func runEventSourceSelfTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-eventsource-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "self-test: mkdir temp: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	vault, err := NewCryptoShreddingVault(filepath.Join(tmpDir, "keys.json"))
	if err != nil {
		fmt.Fprintf(stderr, "self-test: vault: %v\n", err)
		return 1
	}
	store, err := OpenDurableEventStore(tmpDir, DurableEventStoreConfig{
		SnapshotInterval: 2,
		SyncEveryAppend:  true,
		CryptoVault:      vault,
	})
	if err != nil {
		fmt.Fprintf(stderr, "self-test: open store: %v\n", err)
		return 1
	}

	sealed, err := vault.SealPayload("user_1", []string{"email"}, map[string]any{
		"email": "alice@example.com",
		"plan":  "pro",
	})
	if err != nil {
		_ = store.Close()
		fmt.Fprintf(stderr, "self-test: seal: %v\n", err)
		return 1
	}
	if _, err := store.Append("acct-1", ExpectedVersionEmpty, DomainEvent{
		EventType: "AccountCreated",
		SubjectID: "user_1",
		Payload:   sealed,
	}); err != nil {
		_ = store.Close()
		fmt.Fprintf(stderr, "self-test: append: %v\n", err)
		return 1
	}

	if err := store.ShredSubjectData("user_1"); err != nil {
		_ = store.Close()
		fmt.Fprintf(stderr, "self-test: shred: %v\n", err)
		return 1
	}
	state, err := store.LoadAggregateFromSnapshot("acct-1")
	if err != nil || state.State["email"] != CryptoShreddedMask {
		_ = store.Close()
		fmt.Fprintf(stderr, "self-test: expected shredded email, got %+v (err=%v)\n", state, err)
		return 1
	}

	chainRep, err := store.VerifyHashChain()
	_ = store.Close()
	if err != nil || !chainRep.Intact {
		fmt.Fprintf(stderr, "self-test: hash chain failed after shred: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                      true,
			"verified_events":         chainRep.VerifiedEvents,
			"head_hash":               chainRep.HeadHash,
			"crypto_shredding_intact": true,
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo-eventsource self-test PASS (events=%d head_hash=%s)\n",
		chainRep.VerifiedEvents, chainRep.HeadHash[:16])
	return 0
}

func runEventSourceVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Durable event store directory")
	asJSON := fs.Bool("json", false, "Emit JSON verification report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "rawgo-eventsource verify: --dir is required")
		return 2
	}
	store, err := OpenDurableEventStore(*dir, DurableEventStoreConfig{})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-eventsource verify: %v\n", err)
		return 1
	}
	defer func() { _ = store.Close() }()

	rep, err := store.VerifyHashChain()
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else if rep != nil {
		fmt.Fprintf(stdout, "HashChain intact=%v verified_events=%d head_seq=%d head_hash=%s\n",
			rep.Intact, rep.VerifiedEvents, rep.HeadSeq, rep.HeadHash)
	}
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-eventsource verify FAILED: %v\n", err)
		return 1
	}
	return 0
}

func runEventSourceShred(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("shred", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "Durable event store directory")
	subject := fs.String("subject", "", "Subject identifier whose DEK should be destroyed")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dir) == "" || strings.TrimSpace(*subject) == "" {
		fmt.Fprintln(stderr, "rawgo-eventsource shred: both --dir and --subject are required")
		return 2
	}
	vault, err := NewCryptoShreddingVault(filepath.Join(*dir, "keys.json"))
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-eventsource shred: %v\n", err)
		return 1
	}
	store, err := OpenDurableEventStore(*dir, DurableEventStoreConfig{CryptoVault: vault})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-eventsource shred: %v\n", err)
		return 1
	}
	defer func() { _ = store.Close() }()

	if err := store.ShredSubjectData(*subject); err != nil {
		fmt.Fprintf(stderr, "rawgo-eventsource shred: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Shredded subject %q in %s\n", *subject, *dir)
	return 0
}
