package pm

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunOneShotTaskStreamingEnvCapAndTimeoutCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sh fixture")
	}

	var mu sync.Mutex
	var streamed []string
	res, err := RunOneShotTask(context.Background(), OneShotSpec{
		Command: "/bin/sh",
		Args:    []string{"-c", `printf "migrating=%s\n" "$MIGRATE_TARGET"; printf "warn-line\n" >&2`},
		Env: map[string]string{
			"MIGRATE_TARGET": "schema_v8",
		},
		Timeout:        5 * time.Second,
		MaxOutputBytes: 4096,
		OnLine: func(stream, line string) {
			mu.Lock()
			streamed = append(streamed, stream+":"+line)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("RunOneShotTask: %v", err)
	}
	if res.ExitCode != 0 || res.TimedOut || !strings.Contains(res.Output, "migrating=schema_v8") || !strings.Contains(res.Output, "warn-line") {
		t.Fatalf("unexpected oneshot result: %+v", res)
	}
	if len(streamed) < 2 {
		t.Fatalf("expected >=2 streamed lines, got %v", streamed)
	}

	// Timeout & output truncation check
	tRes, err := RunOneShotTask(context.Background(), OneShotSpec{
		Command:        "/bin/sh",
		Args:           []string{"-c", `printf "0123456789abcdef0123456789abcdef\n"; sleep 10`},
		Timeout:        120 * time.Millisecond,
		KillGrace:      80 * time.Millisecond,
		MaxOutputBytes: 16,
	})
	if err != nil {
		t.Fatalf("RunOneShotTask timeout run: %v", err)
	}
	if !tRes.TimedOut || !tRes.Truncated || len(tRes.Output) != 16 {
		t.Fatalf("expected TimedOut && Truncated len=16, got %+v (len=%d)", tRes, len(tRes.Output))
	}
}
