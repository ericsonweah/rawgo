package wasm

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

type wasmSelfTestReport struct {
	OK        bool            `json:"ok"`
	Primitive string          `json:"primitive"`
	Checks    map[string]bool `json:"checks"`
	Error     string          `json:"error,omitempty"`
}

// RunCLI executes the standalone rawgo-wasm CLI with deterministic exit codes
// (0 = success, 1 = check/runtime failure, 2 = invalid usage).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printWasmUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		printWasmUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-wasm v0.4.0")
		return 0
	case "self-test":
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "emit machine-readable JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			_, _ = fmt.Fprintf(stderr, "rawgo-wasm self-test: unexpected arguments %v\n", fs.Args())
			return 2
		}
		rep := runWasmSelfTest(ctx)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			_ = enc.Encode(rep)
		} else if rep.OK {
			_, _ = fmt.Fprintf(stdout, "rawgo-wasm self-test: ok (%d checks passed)\n", len(rep.Checks))
		} else {
			_, _ = fmt.Fprintf(stderr, "rawgo-wasm self-test failed: %s\n", rep.Error)
		}
		if !rep.OK {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-wasm: unknown subcommand %q\n", args[0])
		printWasmUsage(stderr)
		return 2
	}
}

func printWasmUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-wasm <command> [flags]")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Assemble, parse, validate, instantiate, and invoke an add(i32, i32) -> i32 module")
	_, _ = fmt.Fprintln(w, "  version              Print version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help")
}

func runWasmSelfTest(ctx context.Context) wasmSelfTestReport {
	checks := make(map[string]bool, 4)
	fail := func(err error) wasmSelfTestReport {
		return wasmSelfTestReport{
			OK:        false,
			Primitive: "wasm",
			Checks:    checks,
			Error:     err.Error(),
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// Assemble minimal valid module with exported add(i32, i32) -> i32
	mb := NewModuleBuilder().
		WithMemory(1, 2).
		AddDataSegment(0, []byte("rawgo-wasm-view"))
	mb.AddFunction("add", []ValType{ValI32, ValI32}, []ValType{ValI32}, nil, []byte{
		OpLocalGet, 0,
		OpLocalGet, 1,
		OpI32Add,
		OpEnd,
	})
	raw := mb.Build()

	mod, err := ParseModule(raw)
	if err != nil {
		return fail(fmt.Errorf("parse module: %w", err))
	}
	checks["parse_module"] = true

	if err := ValidateModule(mod); err != nil {
		return fail(fmt.Errorf("validate module: %w", err))
	}
	checks["validate_module"] = true

	inst, err := Instantiate(mod)
	if err != nil {
		return fail(fmt.Errorf("instantiate: %w", err))
	}
	res, err := inst.Call(ctx, "add", 19, 23)
	if err != nil || len(res.Results) != 1 || uint32(res.Results[0]) != 42 {
		return fail(fmt.Errorf("call add(19, 23) unexpected: %+v err=%v", res, err))
	}
	checks["invoke_add"] = true

	view, err := inst.MemoryView(0, 15)
	if err != nil || string(view) != "rawgo-wasm-view" {
		return fail(fmt.Errorf("memory view mismatch: %q err=%v", string(view), err))
	}
	checks["memory_view"] = true

	return wasmSelfTestReport{
		OK:        true,
		Primitive: "wasm",
		Checks:    checks,
	}
}
