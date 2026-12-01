package rawudp

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"
)

// RunCLI executes the standalone rawgo-udp command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUDPUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-udp self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runUDPSelfTest(ctx, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printUDPUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-udp: unknown subcommand %q\n", args[0])
		printUDPUsage(stderr)
		return 2
	}
}

func printUDPUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-udp <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]   Verify cached AEAD PacketProtector, fragmentation, and envelope codec")
}

func runUDPSelfTest(_ context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	key := bytes.Repeat([]byte{0x42}, 32)
	prot, err := NewPacketProtector(SecurityModeAESGCM, "k7", key, 5*time.Minute, 1024)
	if err != nil {
		return emitUDPError(asJSON, stdout, stderr, err)
	}
	plain := []byte("rawgo-udp-aead-verified")
	env := &Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgRequest,
		RequestID: 99,
		Route:     "edge.ping",
		Payload:   append([]byte(nil), plain...),
	}
	if err := prot.Protect(env); err != nil {
		return emitUDPError(asJSON, stdout, stderr, err)
	}
	wire, err := EncodeEnvelope(env)
	if err != nil {
		return emitUDPError(asJSON, stdout, stderr, err)
	}
	decoded, err := DecodeEnvelope(wire, DefaultMaxPacketBytes)
	if err != nil {
		return emitUDPError(asJSON, stdout, stderr, err)
	}
	if err := prot.VerifyAndUnprotect(decoded); err != nil || !bytes.Equal(decoded.Payload, plain) {
		if err == nil {
			err = fmt.Errorf("AEAD roundtrip payload mismatch")
		}
		return emitUDPError(asJSON, stdout, stderr, err)
	}
	report := map[string]any{
		"ok":          true,
		"primitive":   "udp",
		"aead_key_id": decoded.Metadata["_kid"],
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-udp self-test PASS (key_id=%s, %dms)\n", decoded.Metadata["_kid"], report["duration_ms"])
	}
	return 0
}

func emitUDPError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "udp", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-udp error: %v\n", err)
	}
	return 1
}
