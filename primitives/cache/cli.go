package cache

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SelfTestReport captures the structured output of `rawgo-cache self-test`.
type SelfTestReport struct {
	OK               bool    `json:"ok"`
	Healthy          bool    `json:"healthy"`
	Hits             int64   `json:"hits"`
	Misses           int64   `json:"misses"`
	HitRatio         float64 `json:"hit_ratio"`
	Entries          int     `json:"entries"`
	GenericWTinyHits uint64  `json:"generic_wtinylfu_hits"`
}

// RunCLI executes the standalone zero-dependency rawgo-cache CLI.
// Exit codes: 0 = ok, 1 = runtime/verification failure, 2 = invalid usage.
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
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-cache: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printCacheCLIUsage(stderr)
		return 2
	}

	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printCacheCLIUsage(stdout)
		return 0
	case "self-test":
		return runCacheSelfTestCLI(ctx, args[1:], stdout, stderr)
	case "inspect-file":
		return runCacheInspectFileCLI(ctx, args[1:], stdout, stderr)
	case "bench":
		return runCacheBenchCLI(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-cache: unknown subcommand %q\n", args[0])
		printCacheCLIUsage(stderr)
		return 2
	}
}

func printCacheCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-cache <self-test|inspect-file|bench> [flags]")
	_, _ = fmt.Fprintln(w, "  self-test    [--json]                                       Verify NewChecked (PolicyWTinyLFU), RememberSWR, NewWTinyLFUCache, CheckHealth, Stats & Close")
	_, _ = fmt.Fprintln(w, "  inspect-file --file <path> [--json]                         Inspect a persistent FileBackend log offline")
	_, _ = fmt.Fprintln(w, "  bench        [--ops 4000] [--workers 4] [--keys 256] [--json] Benchmark concurrent W-TinyLFU L1 throughput")
}

func runCacheSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printCacheCLIUsage(stderr)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-cache self-test: %v\n", err)
		return 1
	}

	c, err := NewChecked(Options{
		MaxCapacity: 512,
		Policy:      PolicyWTinyLFU,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-cache self-test NewChecked: %v\n", err)
		return 1
	}

	loads := 0
	v1, err := c.RememberSWR(ctx, "profile:42", time.Minute, 2*time.Minute, func(context.Context) (any, error) {
		loads++
		return "user-42", nil
	}, "users")
	if err != nil {
		_ = c.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-cache self-test RememberSWR (cold): %v\n", err)
		return 1
	}
	v2, err := c.RememberSWR(ctx, "profile:42", time.Minute, 2*time.Minute, func(context.Context) (any, error) {
		loads++
		return "unexpected", nil
	}, "users")
	if err != nil {
		_ = c.Close()
		_, _ = fmt.Fprintf(stderr, "rawgo-cache self-test RememberSWR (warm): %v\n", err)
		return 1
	}

	wt := NewWTinyLFUCache[string, int](128)
	wt.Set("k1", 100)
	wtVal, wtHit := wt.Get("k1")
	wtStats := wt.Stats()

	health := c.CheckHealth(ctx)
	st := c.Stats()
	if err := c.Close(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-cache self-test Close: %v\n", err)
		return 1
	}

	ok := loads == 1 &&
		v1 == "user-42" &&
		v2 == "user-42" &&
		wtHit &&
		wtVal == 100 &&
		health.Healthy &&
		st.Hits >= 1 &&
		st.Entries >= 1

	rep := SelfTestReport{
		OK:               ok,
		Healthy:          health.Healthy,
		Hits:             st.Hits,
		Misses:           st.Misses,
		HitRatio:         st.HitRatio,
		Entries:          st.Entries,
		GenericWTinyHits: wtStats.Hits,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-cache self-test: ok=%v healthy=%v hits=%d entries=%d wtinylfu_hits=%d\n",
			rep.OK, rep.Healthy, rep.Hits, rep.Entries, rep.GenericWTinyHits)
	}
	if !ok {
		return 1
	}
	return 0
}

func runCacheInspectFileCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect-file", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "FileBackend path to inspect")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-cache inspect-file: %v\n", err)
		return 1
	}
	target := strings.TrimSpace(*filePath)
	if target == "" && fs.NArg() == 1 {
		target = strings.TrimSpace(fs.Arg(0))
	}
	if target == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-cache inspect-file: --file is required")
		return 2
	}

	rep, err := InspectFileBackend(target)
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-cache inspect-file: path=%s valid_records=%d live_keys=%d crc_valid=%v err=%v\n",
			rep.Path, rep.ValidRecords, rep.LiveKeys, rep.CRC32Valid, err)
	}
	if err != nil || !rep.CRC32Valid {
		return 1
	}
	return 0
}

func runCacheBenchCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ops := fs.Int("ops", 4000, "Total operations")
	workers := fs.Int("workers", 4, "Concurrent worker goroutines")
	keys := fs.Int("keys", 256, "Distinct keys")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ops <= 0 {
		*ops = 4000
	}
	if *workers <= 0 {
		*workers = 4
	}
	if *keys <= 0 {
		*keys = 256
	}

	c := NewWithOptions(Options{
		MaxCapacity: max(*keys, 128),
		Policy:      PolicyWTinyLFU,
	})
	defer func() { _ = c.Close() }()

	keyPool := make([]string, *keys)
	for i := range keyPool {
		keyPool[i] = "bench:" + strconv.Itoa(i)
		_ = c.Set(ctx, keyPool[i], i, time.Minute)
	}

	perWorker := (*ops + *workers - 1) / *workers
	started := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if ctx.Err() != nil {
					return
				}
				k := keyPool[(id*31+i)%len(keyPool)]
				if i&7 == 0 {
					_ = c.Set(ctx, k, i, time.Minute)
				} else {
					_, _, _ = c.Get(ctx, k)
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(started)
	if err := ctx.Err(); err != nil {
		return 1
	}
	st := c.Stats()
	totalDone := perWorker * *workers
	opsPerSec := 0.0
	if elapsed > 0 {
		opsPerSec = float64(totalDone) / elapsed.Seconds()
	}
	out := map[string]any{
		"ok":          true,
		"ops":         totalDone,
		"workers":     *workers,
		"keys":        *keys,
		"hit_ratio":   st.HitRatio,
		"elapsed_ms":  elapsed.Milliseconds(),
		"ops_per_sec": opsPerSec,
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(out)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-cache bench: ops=%d workers=%d hit_ratio=%.3f ops_per_sec=%.0f\n",
			totalDone, *workers, st.HitRatio, opsPerSec)
	}
	return 0
}
