package pm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// OneShotSpec configures a single non-restarting command execution with bounded timeout,
// process-group descendant cleanup, and bounded stdout/stderr output capture.
type OneShotSpec struct {
	Command        string
	Args           []string
	WorkingDir     string
	Env            map[string]string
	InheritEnv     bool
	Timeout        time.Duration
	KillGrace      time.Duration
	MaxOutputBytes int
	OnLine         func(stream string, line string)
}

// OneShotResult captures the outcome, combined output, timing, and resource usage of a OneShotSpec.
type OneShotResult struct {
	ExitCode   int           `json:"exit_code"`
	Signal     string        `json:"signal,omitempty"`
	TimedOut   bool          `json:"timed_out,omitempty"`
	Truncated  bool          `json:"truncated,omitempty"`
	DurationMS int64         `json:"duration_ms"`
	Output     string        `json:"output"`
	Usage      ResourceUsage `json:"usage"`
}

type boundedStreamCollector struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	maxBytes int
	trunc    bool
}

func (c *boundedStreamCollector) appendChunk(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.maxBytes - c.buf.Len()
	if rem <= 0 {
		c.trunc = true
		return
	}
	if len(p) > rem {
		c.buf.Write(p[:rem])
		c.trunc = true
		return
	}
	c.buf.Write(p)
}

// RunOneShotTask executes spec once, streaming lines to OnLine if provided, enforcing Timeout
// via process-group SIGTERM -> SIGKILL cleanup so spawned descendants never leak.
func RunOneShotTask(ctx context.Context, spec OneShotSpec) (OneShotResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	bin := strings.TrimSpace(spec.Command)
	if bin == "" {
		return OneShotResult{}, fmt.Errorf("%w: empty command", ErrInvalidSpec)
	}
	if strings.ContainsRune(bin, 0) {
		return OneShotResult{}, fmt.Errorf("%w: null byte in command", ErrInvalidSpec)
	}
	for _, a := range spec.Args {
		if strings.ContainsRune(a, 0) {
			return OneShotResult{}, fmt.Errorf("%w: null byte in argument", ErrInvalidSpec)
		}
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	grace := spec.KillGrace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	maxOut := spec.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = 64 * 1024
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.Command(bin, spec.Args...)
	if dir := strings.TrimSpace(spec.WorkingDir); dir != "" {
		cmd.Dir = dir
	}
	var envSlice []string
	if spec.InheritEnv {
		envSlice = append(envSlice, os.Environ()...)
	} else {
		for _, k := range []string{"PATH", "HOME", "TMPDIR", "TMP", "TEMP", "LANG", "LC_ALL", "USER", "SYSTEMROOT"} {
			if v, ok := os.LookupEnv(k); ok {
				envSlice = append(envSlice, k+"="+v)
			}
		}
	}
	for k, v := range spec.Env {
		cleanK := strings.TrimSpace(k)
		if cleanK != "" && !strings.Contains(cleanK, "=") && !strings.ContainsRune(cleanK, 0) && !strings.ContainsRune(v, 0) {
			envSlice = append(envSlice, cleanK+"="+v)
		}
	}
	cmd.Env = envSlice
	configurePlatformSysProcAttr(cmd, true)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return OneShotResult{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return OneShotResult{}, err
	}

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return OneShotResult{}, err
	}
	pid := cmd.Process.Pid
	pgid := resolveProcessGroupID(pid, true)

	collector := &boundedStreamCollector{maxBytes: maxOut}
	var pumpWG sync.WaitGroup
	pump := func(stream string, r io.Reader) {
		defer pumpWG.Done()
		br := bufio.NewReaderSize(r, 4096)
		for {
			line, rerr := br.ReadBytes('\n')
			if len(line) > 0 {
				collector.appendChunk(line)
				if spec.OnLine != nil {
					spec.OnLine(stream, strings.TrimRight(string(line), "\r\n"))
				}
			}
			if rerr != nil {
				break
			}
		}
	}
	pumpWG.Add(2)
	go pump("stdout", stdoutPipe)
	go pump("stderr", stderrPipe)

	waitDone := make(chan error, 1)
	go func() {
		pumpWG.Wait()
		waitDone <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitDone:
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			timedOut = true
		}
		_ = sendPlatformSignal(pid, pgid, "SIGTERM", true)
		select {
		case waitErr = <-waitDone:
		case <-time.After(grace):
			_ = sendPlatformSignal(pid, pgid, "SIGKILL", true)
			waitErr = <-waitDone
		}
	}

	durMS := time.Since(started).Milliseconds()
	exitCode, sigName, usage := extractExitAndResourceUsage(cmd.ProcessState)
	if waitErr != nil && exitCode == 0 {
		exitCode = 1
	}

	collector.mu.Lock()
	outStr := collector.buf.String()
	truncated := collector.trunc
	collector.mu.Unlock()

	res := OneShotResult{
		ExitCode:   exitCode,
		Signal:     sigName,
		TimedOut:   timedOut,
		Truncated:  truncated,
		DurationMS: durMS,
		Output:     outStr,
		Usage:      usage,
	}
	if ctx.Err() != nil && !timedOut {
		return res, ctx.Err()
	}
	return res, nil
}
