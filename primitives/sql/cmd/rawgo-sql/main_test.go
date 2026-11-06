package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCLIHelpAndValidationGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Help returns exit code 0
	var out, errBuf bytes.Buffer
	if code := Run(ctx, []string{"--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("Run(--help) code = %d, want 0; stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "resolve-dirty") || !strings.Contains(out.String(), "repair-checksum") {
		t.Fatalf("help output missing expected subcommands: %s", out.String())
	}

	// 2. Unknown subcommand returns exit code 2
	out.Reset()
	errBuf.Reset()
	if code := Run(ctx, []string{"drop-everything"}, &out, &errBuf); code != 2 {
		t.Fatalf("unknown subcommand code = %d, want 2", code)
	}

	// 3. Missing --dsn fails cleanly with non-zero exit code
	out.Reset()
	errBuf.Reset()
	if code := Run(ctx, []string{"ping", "--dialect=mysql"}, &out, &errBuf); code != 2 {
		t.Fatalf("ping without --dsn code = %d, want 2", code)
	}

	// 4. Destructive / administrative operations require --confirm
	for _, sub := range [][]string{
		{"baseline", "--dsn=mysql://u:p@127.0.0.1:3306/db?tls=disable", "--dir=.", "--version=0001"},
		{"resolve-dirty", "--dsn=mysql://u:p@127.0.0.1:3306/db?tls=disable", "--dir=.", "--version=0001", "--mark=applied"},
		{"repair-checksum", "--dsn=mysql://u:p@127.0.0.1:3306/db?tls=disable", "--dir=.", "--version=0001"},
	} {
		out.Reset()
		errBuf.Reset()
		code := Run(ctx, sub, &out, &errBuf)
		if code == 0 {
			t.Fatalf("subcommand %v succeeded without --confirm!", sub)
		}
		if strings.Contains(errBuf.String(), ":p@") {
			t.Fatalf("CLI leaked DSN password in error output: %s", errBuf.String())
		}
	}
}
