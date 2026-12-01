package pm

import (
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
// via process-group SIGTERM -> SIGKILL cleanup so spawned descendants never leak and bounding
// heap memory to O(MaxOutputBytes) even on newline-less binary/log floods.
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
	maxLineBuf := maxOut
	if maxLineBuf < 4096 {
		maxLineBuf = 4096
	} else if maxLineBuf > 64*1024 {
		maxLineBuf = 64 * 1024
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
		var readBuf [4096]byte
		var lineBuf []byte
		if spec.OnLine != nil {
			lineBuf = make([]byte, 0, 256)
		}
		for {
			n, rerr := r.Read(readBuf[:])
			if n > 0 {
				chunk := readBuf[:n]
				collector.appendChunk(chunk)
				if spec.OnLine != nil {
					rem := chunk
					for len(rem) > 0 {
						nl := bytes.IndexByte(rem, '\n')
						if nl < 0 {
							if space := maxLineBuf - len(lineBuf); space > 0 {
								if len(rem) <= space {
									lineBuf = append(lineBuf, rem...)
								} else {
									lineBuf = append(lineBuf, rem[:space]...)
								}
							}
							break
						}
						seg := rem[:nl]
						if space := maxLineBuf - len(lineBuf); space > 0 && len(seg) > 0 {
							if len(seg) <= space {
								lineBuf = append(lineBuf, seg...)
							} else {
								lineBuf = append(lineBuf, seg[:space]...)
							}
						}
						spec.OnLine(stream, strings.TrimRight(string(lineBuf), "\r\n"))
						lineBuf = lineBuf[:0]
						rem = rem[nl+1:]
					}
				}
			}
			if rerr != nil {
				if spec.OnLine != nil && len(lineBuf) > 0 {
					spec.OnLine(stream, strings.TrimRight(string(lineBuf), "\r\n"))
				}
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
