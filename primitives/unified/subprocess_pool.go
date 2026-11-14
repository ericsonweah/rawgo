package unified

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Subprocess supervision error codes complementing ErrorCode in config_and_errors.go.
const (
	ErrCodeSubprocessOverloaded      ErrorCode = "SUBPROCESS_OVERLOADED"
	ErrCodeSubprocessPayloadTooLarge ErrorCode = "SUBPROCESS_PAYLOAD_TOO_LARGE"
	ErrCodeSubprocessTaskTimedOut    ErrorCode = "SUBPROCESS_TASK_TIMED_OUT"
	ErrCodeSubprocessWorkerCrashed   ErrorCode = "SUBPROCESS_WORKER_CRASHED"
	ErrCodeSubprocessTaskFailed      ErrorCode = "SUBPROCESS_TASK_FAILED"
	ErrCodeSubprocessProtocol        ErrorCode = "SUBPROCESS_PROTOCOL_ERROR"
	ErrCodeSubprocessPoolNotStarted  ErrorCode = "SUBPROCESS_POOL_NOT_STARTED"
	ErrCodeSubprocessPoolClosed      ErrorCode = "SUBPROCESS_POOL_CLOSED"
)

// Sentinel errors for SubprocessExecutionPool and RunSubprocessWorkerLoop.
var (
	ErrSubprocessOverloaded = &UnifiedError{
		Code:      ErrCodeSubprocessOverloaded,
		Transport: "subprocess",
		Message:   "subprocess worker pool concurrency or queue limit exceeded",
		Temporary: true,
	}
	ErrSubprocessPayloadTooLarge = &UnifiedError{
		Code:      ErrCodeSubprocessPayloadTooLarge,
		Transport: "subprocess",
		Message:   "subprocess frame payload exceeds configured MaxPayloadBytes",
	}
	ErrSubprocessTaskTimedOut = &UnifiedError{
		Code:      ErrCodeSubprocessTaskTimedOut,
		Transport: "subprocess",
		Message:   "subprocess worker task exceeded wall-clock timeout and was preemptively terminated",
		Timeout:   true,
	}
	ErrSubprocessWorkerCrashed = &UnifiedError{
		Code:      ErrCodeSubprocessWorkerCrashed,
		Transport: "subprocess",
		Message:   "subprocess worker exited unexpectedly",
	}
	ErrSubprocessTaskFailed = &UnifiedError{
		Code:      ErrCodeSubprocessTaskFailed,
		Transport: "subprocess",
		Message:   "subprocess worker handler returned error",
	}
	ErrSubprocessProtocol = &UnifiedError{
		Code:      ErrCodeSubprocessProtocol,
		Transport: "subprocess",
		Message:   "malformed subprocess wire frame",
	}
	ErrSubprocessPoolNotStarted = &UnifiedError{
		Code:      ErrCodeSubprocessPoolNotStarted,
		Transport: "subprocess",
		Message:   "subprocess execution pool has not been started; call Start(ctx) first",
	}
	ErrSubprocessPoolClosed = &UnifiedError{
		Code:      ErrCodeSubprocessPoolClosed,
		Transport: "subprocess",
		Message:   "subprocess execution pool is shutting down or closed",
	}
)

// Binary length-prefixed wire protocol constants over child stdin/stdout:
//
//	[4-byte magic "RWKP"][1-byte msgType][4-byte big-endian payloadLen][payload]
const (
	SubprocessFrameMagic            = "RWKP"
	subprocessFrameHeaderBytes      = 9
	MaxSubprocessOpBytes            = 1024
	DefaultMaxSubprocessPayloadBytes = 8 << 20 // 8 MiB
	DefaultSubprocessStderrBytes     = 4 << 10 // 4 KiB
	DefaultSubprocessQueueTimeout    = 250 * time.Millisecond
	DefaultSubprocessTaskTimeout     = 5 * time.Second
	DefaultSubprocessGracePeriod     = 100 * time.Millisecond

	SubprocessMsgRequest   byte = 0x01
	SubprocessMsgResponse  byte = 0x02
	SubprocessMsgError     byte = 0x03
	SubprocessMsgPing      byte = 0x04
	SubprocessMsgPong      byte = 0x05
	SubprocessMsgShutdown  byte = 0x06
	SubprocessMsgOversized byte = 0x07

	// SubprocessRLimitsEnvVar is the internal environment variable used by SubprocessExecutionPool
	// to transmit configured SubprocessResourceProfile OS RLimits to warm child workers.
	SubprocessRLimitsEnvVar = "RAWGO_RWKP_RLIMITS"
)

var subprocessMagicBytes = [4]byte{'R', 'W', 'K', 'P'}

var subprocessTimerPool = sync.Pool{
	New: func() any {
		t := time.NewTimer(time.Hour)
		t.Stop()
		return t
	},
}

func acquireSubprocessTimer(d time.Duration) *time.Timer {
	t := subprocessTimerPool.Get().(*time.Timer)
	t.Reset(d)
	return t
}

func releaseSubprocessTimer(t *time.Timer) {
	if t == nil {
		return
	}
	t.Stop()
	subprocessTimerPool.Put(t)
}

// boundedStderrBuffer is a thread-safe fixed-capacity ring buffer that retains the
// trailing N bytes written to a child worker's stderr without unbounded heap growth.
type boundedStderrBuffer struct {
	mu   sync.Mutex
	buf  []byte
	pos  int
	full bool
}

func newBoundedStderrBuffer(capacity int) *boundedStderrBuffer {
	if capacity <= 0 {
		capacity = DefaultSubprocessStderrBytes
	}
	return &boundedStderrBuffer{
		buf: make([]byte, capacity),
	}
}

func (b *boundedStderrBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if origLen == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	capLen := len(b.buf)
	if origLen >= capLen {
		copy(b.buf, p[origLen-capLen:])
		b.pos = 0
		b.full = true
		return origLen, nil
	}

	first := capLen - b.pos
	if first > origLen {
		first = origLen
	}
	copy(b.buf[b.pos:b.pos+first], p[:first])
	rem := origLen - first
	if rem > 0 {
		copy(b.buf[:rem], p[first:])
		b.pos = rem
		b.full = true
	} else {
		b.pos += first
		if b.pos == capLen {
			b.pos = 0
			b.full = true
		}
	}
	return origLen, nil
}

func (b *boundedStderrBuffer) Bytes() []byte {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.full {
		if b.pos == 0 {
			return nil
		}
		out := make([]byte, b.pos)
		copy(out, b.buf[:b.pos])
		return out
	}
	out := make([]byte, len(b.buf))
	tailLen := len(b.buf) - b.pos
	copy(out[:tailLen], b.buf[b.pos:])
	copy(out[tailLen:], b.buf[:b.pos])
	return out
}

func (b *boundedStderrBuffer) String() string {
	return string(b.Bytes())
}

// WriteSubprocessFrame writes a single raw RWKP binary frame header and payload to w.
func WriteSubprocessFrame(w io.Writer, msgType byte, payload []byte) error {
	var hdr [subprocessFrameHeaderBytes]byte
	copy(hdr[:4], subprocessMagicBytes[:])
	hdr[4] = msgType
	binary.BigEndian.PutUint32(hdr[5:9], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

var lastAppliedWorkerRLimitReport atomic.Pointer[SubprocessRLimitReport]

// LastAppliedWorkerRLimitReport returns the most recent SubprocessRLimitReport automatically
// applied at worker startup by RunSubprocessWorkerLoop / RunSubprocessWorkerMain.
func LastAppliedWorkerRLimitReport() (SubprocessRLimitReport, bool) {
	if rep := lastAppliedWorkerRLimitReport.Load(); rep != nil {
		out := *rep
		out.AppliedRLimits = append([]string(nil), rep.AppliedRLimits...)
		out.ClampedRLimits = append([]string(nil), rep.ClampedRLimits...)
		out.SkippedRLimits = append([]string(nil), rep.SkippedRLimits...)
		out.Entries = append([]SubprocessRLimitEntry(nil), rep.Entries...)
		return out, true
	}
	return SubprocessRLimitReport{}, false
}

// RunSubprocessWorkerMain executes RunSubprocessWorkerLoop over os.Stdin and os.Stdout after
// automatically applying any OS resource limits passed by a supervising SubprocessExecutionPool.
func RunSubprocessWorkerMain(
	maxPayload int,
	handler func(ctx context.Context, op string, payload []byte) ([]byte, error),
) error {
	return RunSubprocessWorkerLoop(os.Stdin, os.Stdout, maxPayload, handler)
}

// RunSubprocessWorkerLoop serves warm binary length-prefixed RWKP requests over r (stdin)
// and writes framed responses over w (stdout), enforcing maxPayload BEFORE allocating buffers.
//
// Any standalone Go executable or self-exec mode (e.g. `--worker` or `-test.run=...`) can call
// RunSubprocessWorkerLoop(os.Stdin, os.Stdout, maxPayload, handler) to participate in a
// SubprocessExecutionPool. Clean EOF on r returns nil so recycled/draining workers exit 0.
func RunSubprocessWorkerLoop(
	r io.Reader,
	w io.Writer,
	maxPayload int,
	handler func(ctx context.Context, op string, payload []byte) ([]byte, error),
) error {
	if r == nil || w == nil || handler == nil {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "RunSubprocessWorkerLoop requires non-nil reader, writer, and handler",
		}
	}
	if maxPayload <= 0 {
		maxPayload = DefaultMaxSubprocessPayloadBytes
	}
	if rawLimits := strings.TrimSpace(os.Getenv(SubprocessRLimitsEnvVar)); rawLimits != "" {
		_ = os.Unsetenv(SubprocessRLimitsEnvVar)
		prof, err := parseSubprocessRLimitsEnv(rawLimits)
		if err != nil {
			return err
		}
		rep, err := ApplySubprocessResourceLimits(prof)
		if err != nil {
			return err
		}
		lastAppliedWorkerRLimitReport.Store(&rep)
	}

	br := bufio.NewReaderSize(r, 4096)
	bw := bufio.NewWriterSize(w, 4096)
	ctx := context.Background()

	var (
		hdr             [subprocessFrameHeaderBytes]byte
		opLenBuf        [2]byte
		opScratch       [MaxSubprocessOpBytes]byte
		lastOpBytes     []byte
		lastOpStr       string
		reusablePayload []byte
	)

	const maxRetainedScratch = 64 << 10 // 64 KiB cap on retained worker scratch slice

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !bytes.Equal(hdr[:4], subprocessMagicBytes[:]) {
			return &UnifiedError{
				Code:      ErrCodeSubprocessProtocol,
				Transport: "subprocess",
				Message:   "invalid RWKP magic in worker input stream",
			}
		}

		msgType := hdr[4]
		frameLen := binary.BigEndian.Uint32(hdr[5:9])

		switch msgType {
		case SubprocessMsgShutdown:
			if frameLen > 0 {
				if frameLen > 4096 {
					return ErrSubprocessPayloadTooLarge
				}
				if _, err := io.CopyN(io.Discard, br, int64(frameLen)); err != nil {
					return err
				}
			}
			return nil

		case SubprocessMsgPing:
			if uint64(frameLen) > uint64(maxPayload) {
				return ErrSubprocessPayloadTooLarge
			}
			var pingPayload []byte
			if frameLen > 0 {
				if int(frameLen) <= cap(reusablePayload) {
					pingPayload = reusablePayload[:frameLen]
				} else {
					pingPayload = make([]byte, int(frameLen))
				}
				if _, err := io.ReadFull(br, pingPayload); err != nil {
					return err
				}
			}
			if err := WriteSubprocessFrame(bw, SubprocessMsgPong, pingPayload); err != nil {
				return err
			}
			if err := bw.Flush(); err != nil {
				return err
			}

		case SubprocessMsgRequest:
			if frameLen < 2 {
				return &UnifiedError{
					Code:      ErrCodeSubprocessProtocol,
					Transport: "subprocess",
					Message:   "RWKP request frame too short for op header",
				}
			}
			if uint64(frameLen) > uint64(maxPayload)+2+MaxSubprocessOpBytes {
				return ErrSubprocessPayloadTooLarge
			}

			if _, err := io.ReadFull(br, opLenBuf[:]); err != nil {
				return err
			}
			opLen := int(binary.BigEndian.Uint16(opLenBuf[:]))
			if opLen > MaxSubprocessOpBytes || uint32(2+opLen) > frameLen {
				return &UnifiedError{
					Code:      ErrCodeSubprocessProtocol,
					Transport: "subprocess",
					Message:   "invalid RWKP request op length",
				}
			}

			taskPayloadLen := int(frameLen) - 2 - opLen
			if taskPayloadLen > maxPayload {
				return ErrSubprocessPayloadTooLarge
			}

			if opLen > 0 {
				if _, err := io.ReadFull(br, opScratch[:opLen]); err != nil {
					return err
				}
			}
			var op string
			if opLen == 0 {
				op = ""
			} else if bytes.Equal(opScratch[:opLen], lastOpBytes) {
				op = lastOpStr
			} else {
				op = string(opScratch[:opLen])
				lastOpBytes = append(lastOpBytes[:0], opScratch[:opLen]...)
				lastOpStr = op
			}

			var taskPayload []byte
			if taskPayloadLen > 0 {
				if taskPayloadLen <= cap(reusablePayload) {
					taskPayload = reusablePayload[:taskPayloadLen]
				} else {
					taskPayload = make([]byte, taskPayloadLen)
					if taskPayloadLen <= maxRetainedScratch {
						reusablePayload = taskPayload
					}
				}
				if _, err := io.ReadFull(br, taskPayload); err != nil {
					return err
				}
			}

			respPayload, hErr := handler(ctx, op, taskPayload)
			if hErr != nil {
				errBytes := []byte(hErr.Error())
				if len(errBytes) > maxPayload {
					errBytes = errBytes[:maxPayload]
				}
				if err := WriteSubprocessFrame(bw, SubprocessMsgError, errBytes); err != nil {
					return err
				}
				if err := bw.Flush(); err != nil {
					return err
				}
				continue
			}

			if len(respPayload) > maxPayload {
				// Signal oversized response with a 0-byte SubprocessMsgOversized frame so the
				// parent immediately surfaces ErrSubprocessPayloadTooLarge without allocating
				// or desynchronizing the warm worker stream.
				if err := WriteSubprocessFrame(bw, SubprocessMsgOversized, nil); err != nil {
					return err
				}
				if err := bw.Flush(); err != nil {
					return err
				}
				continue
			}

			if err := WriteSubprocessFrame(bw, SubprocessMsgResponse, respPayload); err != nil {
				return err
			}
			if err := bw.Flush(); err != nil {
				return err
			}

		default:
			return &UnifiedError{
				Code:      ErrCodeSubprocessProtocol,
				Transport: "subprocess",
				Message:   fmt.Sprintf("unknown RWKP message type 0x%02x", msgType),
			}
		}
	}
}

// SubprocessResourceProfile configures OS process-group isolation, confined per-worker
// 0700 scratch directories, strict allowlisted environment sanitization, and child OS
// RLimits enforced inside warm worker processes.
type SubprocessResourceProfile struct {
	// IsolateProcessGroup places each spawned worker in its own OS process group
	// (Setpgid: true on Unix) and signals -pgid on timeout/shutdown so spawned
	// grandchild processes cannot escape preemption or leak as orphans.
	IsolateProcessGroup bool `json:"isolate_process_group"`

	// IsolateTempDir provisions a dedicated 0700 ephemeral directory per worker
	// (under TempBaseDir or os.TempDir()), injects TMPDIR/TMP/TEMP into the child,
	// and recursively deletes it whenever the worker exits, recycles, or crashes.
	IsolateTempDir bool   `json:"isolate_temp_dir"`
	TempBaseDir    string `json:"temp_base_dir,omitempty"`

	// CleanEnv strips inherited parent environment variables from child workers
	// except keys listed in AllowedEnvKeys (plus PATH/HOME if included and internal RWKP vars),
	// preventing accidental leakage of host credentials (APP_KEY, AWS_*, DATABASE_URL) to workers.
	CleanEnv       bool     `json:"clean_env"`
	AllowedEnvKeys []string `json:"allowed_env_keys,omitempty"`

	// Child OS RLimits applied inside RunSubprocessWorkerLoop / ApplySubprocessResourceLimits on Unix:
	MaxCPUTimeSeconds uint64 `json:"max_cpu_time_seconds,omitempty"` // RLIMIT_CPU
	MaxFileSizeBytes  uint64 `json:"max_file_size_bytes,omitempty"`  // RLIMIT_FSIZE
	MaxOpenFiles      uint64 `json:"max_open_files,omitempty"`       // RLIMIT_NOFILE
	MaxDataSegBytes   uint64 `json:"max_data_seg_bytes,omitempty"`   // RLIMIT_DATA (where kernel-supported)

	// CgroupV2 optionally enrolls each spawned worker into a dedicated Linux cgroup v2 leaf
	// directory (<MountRoot>/<SlicePath>/worker-<seq>-<pid>) enforcing memory.max, memory.swap.max,
	// cpu.max, and pids.max, and removes the leaf directory when the worker exits or recycles.
	CgroupV2 *SubprocessCgroupV2Config `json:"cgroup_v2,omitempty"`
}

// HasRLimits reports whether any OS resource limit ceiling is configured on rp.
func (rp SubprocessResourceProfile) HasRLimits() bool {
	return rp.MaxCPUTimeSeconds > 0 ||
		rp.MaxFileSizeBytes > 0 ||
		rp.MaxOpenFiles > 0 ||
		rp.MaxDataSegBytes > 0
}

// Validate checks SubprocessResourceProfile bounds prior to pool construction or RLimit application.
func (rp SubprocessResourceProfile) Validate() error {
	if rp.MaxOpenFiles > 0 && rp.MaxOpenFiles < 16 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   fmt.Sprintf("SubprocessResourceProfile.MaxOpenFiles (%d) must be >= 16 when set (Go child runtime requires stdio and netpoll descriptors)", rp.MaxOpenFiles),
		}
	}
	if base := strings.TrimSpace(rp.TempBaseDir); base != "" {
		if strings.IndexByte(base, 0) >= 0 {
			return &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   "SubprocessResourceProfile.TempBaseDir contains NUL byte",
			}
		}
		if info, err := os.Stat(base); err == nil && !info.IsDir() {
			return &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("SubprocessResourceProfile.TempBaseDir %q is not a directory", base),
			}
		}
	}
	for _, k := range rp.AllowedEnvKeys {
		if strings.IndexByte(k, 0) >= 0 || strings.IndexByte(k, '=') >= 0 {
			return &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("SubprocessResourceProfile.AllowedEnvKeys contains invalid key %q", k),
			}
		}
	}
	if err := rp.CgroupV2.Validate(); err != nil {
		return err
	}
	return nil
}

// SubprocessRLimitEntry describes the requested, clamped, and kernel-applied state of a single
// OS resource ceiling inside a worker process.
type SubprocessRLimitEntry struct {
	Resource  string `json:"resource"`
	Requested uint64 `json:"requested"`
	Effective uint64 `json:"effective"`
	HardMax   uint64 `json:"hard_max"`
	Applied   bool   `json:"applied"`
	Clamped   bool   `json:"clamped"`
	Skipped   bool   `json:"skipped"`
	Reason    string `json:"reason,omitempty"`
}

// SubprocessRLimitReport reports which OS resource ceilings were enforced, clamped to the
// current unprivileged hard limit, or gracefully skipped (e.g. RLIMIT_DATA on XNU/Darwin or
// non-Unix targets).
type SubprocessRLimitReport struct {
	Supported      bool                    `json:"supported"`
	AppliedRLimits []string                `json:"applied_rlimits,omitempty"`
	ClampedRLimits []string                `json:"clamped_rlimits,omitempty"`
	SkippedRLimits []string                `json:"skipped_rlimits,omitempty"`
	Entries        []SubprocessRLimitEntry `json:"entries,omitempty"`
}

// ApplySubprocessResourceLimits validates profile and enforces configured child OS resource
// ceilings (RLIMIT_CPU, RLIMIT_FSIZE, RLIMIT_NOFILE, RLIMIT_DATA) inside the calling worker
// process on Unix platforms without raising hard limits above unprivileged kernel bounds.
//
// RunSubprocessWorkerLoop and RunSubprocessWorkerMain automatically invoke
// ApplySubprocessResourceLimits when spawned by a SubprocessExecutionPool with RLimits configured.
func ApplySubprocessResourceLimits(profile SubprocessResourceProfile) (SubprocessRLimitReport, error) {
	if err := profile.Validate(); err != nil {
		return SubprocessRLimitReport{Supported: subprocessRLimitSupported()}, err
	}
	return applySubprocessResourceLimitsPlatform(profile)
}

func formatSubprocessRLimitsEnv(rp SubprocessResourceProfile) string {
	if !rp.HasRLimits() {
		return ""
	}
	parts := make([]string, 0, 4)
	if rp.MaxCPUTimeSeconds > 0 {
		parts = append(parts, "cpu="+strconv.FormatUint(rp.MaxCPUTimeSeconds, 10))
	}
	if rp.MaxFileSizeBytes > 0 {
		parts = append(parts, "fsize="+strconv.FormatUint(rp.MaxFileSizeBytes, 10))
	}
	if rp.MaxOpenFiles > 0 {
		parts = append(parts, "nofile="+strconv.FormatUint(rp.MaxOpenFiles, 10))
	}
	if rp.MaxDataSegBytes > 0 {
		parts = append(parts, "data="+strconv.FormatUint(rp.MaxDataSegBytes, 10))
	}
	return strings.Join(parts, ",")
}

func parseSubprocessRLimitsEnv(raw string) (SubprocessResourceProfile, error) {
	var rp SubprocessResourceProfile
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		eq := strings.IndexByte(item, '=')
		if eq <= 0 || eq == len(item)-1 {
			return rp, &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("malformed %s token %q", SubprocessRLimitsEnvVar, item),
			}
		}
		key := strings.TrimSpace(item[:eq])
		valStr := strings.TrimSpace(item[eq+1:])
		val, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			return rp, &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("invalid %s integer value in %q", SubprocessRLimitsEnvVar, item),
				Cause:     err,
			}
		}
		switch key {
		case "cpu":
			rp.MaxCPUTimeSeconds = val
		case "fsize":
			rp.MaxFileSizeBytes = val
		case "nofile":
			rp.MaxOpenFiles = val
		case "data":
			rp.MaxDataSegBytes = val
		default:
			return rp, &UnifiedError{
				Code:      ErrCodeInvalidConfig,
				Transport: "subprocess",
				Message:   fmt.Sprintf("unknown %s key %q", SubprocessRLimitsEnvVar, key),
			}
		}
	}
	if err := rp.Validate(); err != nil {
		return rp, err
	}
	return rp, nil
}

// SubprocessResourceTelemetry exposes OS capability disclosures and cumulative reaped-worker
// rusage, isolation, and Linux cgroup v2 telemetry for a SubprocessExecutionPool.
type SubprocessResourceTelemetry struct {
	ProcessGroupSupported         bool   `json:"process_group_supported"`
	RLimitSupported               bool   `json:"rlimit_supported"`
	TotalUserCPUMicros            uint64 `json:"total_user_cpu_micros"`
	TotalSystemCPUMicros          uint64 `json:"total_system_cpu_micros"`
	PeakWorkerMaxRSSBytes         uint64 `json:"peak_worker_max_rss_bytes"`
	ProcessGroupKillsTotal        uint64 `json:"process_group_kills_total"`
	CleanedTempDirsTotal          uint64 `json:"cleaned_temp_dirs_total"`
	CgroupApplied                 bool   `json:"cgroup_applied"`
	CgroupLeafDir                 string `json:"cgroup_leaf_dir,omitempty"`
	CgroupMemoryPeakBytes         int64  `json:"cgroup_memory_peak_bytes,omitempty"`
	CgroupMemoryHighEventsTotal   uint64 `json:"cgroup_memory_high_events_total,omitempty"`
	CgroupMemoryMaxEventsTotal    uint64 `json:"cgroup_memory_max_events_total,omitempty"`
	CgroupOOMEventsTotal          uint64 `json:"cgroup_oom_events_total,omitempty"`
	CgroupOOMKillsTotal           uint64 `json:"cgroup_oom_kills_total,omitempty"`
	CgroupCPUUsageMicrosTotal     uint64 `json:"cgroup_cpu_usage_micros_total,omitempty"`
	CgroupCPUThrottledPeriodsTotal uint64 `json:"cgroup_cpu_throttled_periods_total,omitempty"`
	CgroupCPUThrottledMicrosTotal uint64 `json:"cgroup_cpu_throttled_micros_total,omitempty"`
	CgroupPidsMaxEventsTotal      uint64 `json:"cgroup_pids_max_events_total,omitempty"`
	CgroupKillsTotal              uint64 `json:"cgroup_kills_total,omitempty"`
}

// SubprocessPoolConfig configures bounded out-of-process worker supervision, environment
// isolation, admission backpressure, preemptive OS wall-clock termination, and worker recycling.
type SubprocessPoolConfig struct {
	// Command is the executable path to launch for each warm worker process (required).
	Command string

	// Args holds command-line arguments passed to Command.
	Args []string

	// Env holds explicit "KEY=VALUE" environment entries passed to child worker processes.
	Env []string

	// Dir sets the working directory of child worker processes ("" inherits parent cwd).
	Dir string

	// MinimalEnv, when true, prevents leaking parent process secrets (API keys, credentials,
	// session keys) by stripping os.Environ() and passing ONLY safe baseline OS variables
	// (PATH, TMPDIR/TEMP/TMP, TZ, LANG, HOME, SystemRoot/WINDIR, plus EnvAllowlist) merged
	// with explicit Env entries.
	MinimalEnv bool

	// EnvAllowlist lists optional additional environment variable names to copy from the
	// parent process environment when MinimalEnv is true.
	EnvAllowlist []string

	// ResourceProfile configures OS process-group isolation (-pgid signaling), confined
	// per-worker 0700 temporary scratch directories, strict CleanEnv allowlisting, and
	// child OS RLimits (CPU seconds, file size, open FDs, data segment).
	ResourceProfile SubprocessResourceProfile

	// MaxWorkers caps simultaneous warm/active child OS processes.
	// When <= 0, defaults to max(runtime.GOMAXPROCS(0)/2, 1).
	MaxWorkers int

	// PrewarmWorkers controls how many warm child processes Start(ctx) spawns eagerly.
	// When == 0, defaults to 1 (capped by MaxWorkers). Set < 0 to spawn all workers lazily
	// on Execute after Start(ctx).
	PrewarmWorkers int

	// AutoStart, when true, permits Execute to call Start lazily on first task dispatch.
	// Even when AutoStart is true, NewSubprocessExecutionPool never spawns processes or
	// goroutines on construction.
	AutoStart bool

	// MaxQueued bounds how many callers may wait in line when all MaxWorkers slots are busy.
	// When == 0, defaults to 2 * MaxWorkers. Set < 0 to disable queuing (immediate fail-fast).
	MaxQueued int

	// QueueTimeout bounds how long a queued caller waits for a worker slot before failing
	// fast with ErrSubprocessOverloaded. When == 0, defaults to 250ms. Set < 0 for non-blocking admission.
	QueueTimeout time.Duration

	// TaskTimeout enforces a maximum wall-clock execution duration per task once dispatched
	// to a child worker. When == 0, defaults to 5s. Exceeding TaskTimeout immediately triggers
	// graceful Interrupt -> GracePeriod -> Process.Kill() (SIGKILL) and child reaping.
	TaskTimeout time.Duration

	// GracePeriod sets the delay between sending os.Interrupt and issuing Process.Kill()
	// during preemptive termination or forced teardown. When <= 0, defaults to 100ms.
	GracePeriod time.Duration

	// MaxTasksPerWorker optionally recycles a warm worker cleanly after completing N tasks
	// (0 disables count-based recycling) to bound long-lived child heap drift.
	MaxTasksPerWorker uint64

	// MaxPayloadBytes bounds both outbound request payloads and inbound response frames,
	// rejecting oversized payloads with ErrSubprocessPayloadTooLarge before allocating.
	// When <= 0, defaults to 8 MiB (DefaultMaxSubprocessPayloadBytes).
	MaxPayloadBytes int

	// StderrCaptureBytes sets the per-worker bounded stderr ring-buffer size.
	// When <= 0, defaults to 4 KiB (DefaultSubprocessStderrBytes).
	StderrCaptureBytes int
}

// DefaultSubprocessPoolConfig returns an idiomatic SubprocessPoolConfig with MinimalEnv
// enabled by default so host credentials are not inherited by child workers unless explicitly passed.
func DefaultSubprocessPoolConfig(command string, args ...string) SubprocessPoolConfig {
	procs := runtime.GOMAXPROCS(0)
	maxWorkers := procs / 2
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	copiedArgs := append([]string(nil), args...)
	return SubprocessPoolConfig{
		Command:            command,
		Args:               copiedArgs,
		MinimalEnv:         true,
		MaxWorkers:         maxWorkers,
		PrewarmWorkers:     1,
		MaxQueued:          maxWorkers * 2,
		QueueTimeout:       DefaultSubprocessQueueTimeout,
		TaskTimeout:        DefaultSubprocessTaskTimeout,
		GracePeriod:        DefaultSubprocessGracePeriod,
		MaxPayloadBytes:    DefaultMaxSubprocessPayloadBytes,
		StderrCaptureBytes: DefaultSubprocessStderrBytes,
	}
}

func normalizeSubprocessPoolConfig(cfg SubprocessPoolConfig) (SubprocessPoolConfig, error) {
	cfg.Command = strings.TrimSpace(cfg.Command)
	if cfg.Command == "" {
		return cfg, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessPoolConfig.Command must not be empty",
		}
	}
	if cfg.TaskTimeout < 0 {
		return cfg, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   "SubprocessPoolConfig.TaskTimeout cannot be negative",
		}
	}
	cfg.ResourceProfile.TempBaseDir = strings.TrimSpace(cfg.ResourceProfile.TempBaseDir)
	if err := cfg.ResourceProfile.Validate(); err != nil {
		return cfg, err
	}
	if cfg.MaxWorkers <= 0 {
		procs := runtime.GOMAXPROCS(0)
		if procs/2 >= 1 {
			cfg.MaxWorkers = procs / 2
		} else {
			cfg.MaxWorkers = 1
		}
	}
	if cfg.MaxQueued == 0 {
		cfg.MaxQueued = cfg.MaxWorkers * 2
	}
	if cfg.QueueTimeout == 0 {
		cfg.QueueTimeout = DefaultSubprocessQueueTimeout
	}
	if cfg.TaskTimeout == 0 {
		cfg.TaskTimeout = DefaultSubprocessTaskTimeout
	}
	if cfg.GracePeriod <= 0 {
		cfg.GracePeriod = DefaultSubprocessGracePeriod
	}
	if cfg.MaxPayloadBytes <= 0 {
		cfg.MaxPayloadBytes = DefaultMaxSubprocessPayloadBytes
	}
	if cfg.StderrCaptureBytes <= 0 {
		cfg.StderrCaptureBytes = DefaultSubprocessStderrBytes
	}
	if cfg.PrewarmWorkers == 0 {
		cfg.PrewarmWorkers = 1
	}
	if cfg.PrewarmWorkers > cfg.MaxWorkers {
		cfg.PrewarmWorkers = cfg.MaxWorkers
	}
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.Env = append([]string(nil), cfg.Env...)
	cfg.EnvAllowlist = append([]string(nil), cfg.EnvAllowlist...)
	cfg.ResourceProfile.AllowedEnvKeys = append([]string(nil), cfg.ResourceProfile.AllowedEnvKeys...)
	cfg.ResourceProfile.CgroupV2 = cloneSubprocessCgroupV2Config(cfg.ResourceProfile.CgroupV2, true)
	return cfg, nil
}

var defaultMinimalEnvKeys = []string{
	"PATH",
	"TMPDIR",
	"TEMP",
	"TMP",
	"TZ",
	"LANG",
	"LC_ALL",
	"HOME",
	"SystemRoot",
	"WINDIR",
}

func normalizeEnvLookupKey(k string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(k)
	}
	return k
}

func buildWorkerEnv(cfg SubprocessPoolConfig, isolatedTempDir string) []string {
	hasRLimits := cfg.ResourceProfile.HasRLimits()
	if !cfg.ResourceProfile.CleanEnv && !cfg.MinimalEnv && len(cfg.Env) == 0 && !hasRLimits && isolatedTempDir == "" {
		return nil // nil tells os/exec to inherit parent environment directly
	}

	parentEnv := os.Environ()
	seen := make(map[string]int, len(parentEnv)+len(cfg.Env)+4)
	out := make([]string, 0, len(defaultMinimalEnvKeys)+len(cfg.Env)+4)

	putKV := func(entry string) {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			return
		}
		normKey := normalizeEnvLookupKey(entry[:eq])
		if idx, exists := seen[normKey]; exists {
			out[idx] = entry
			return
		}
		seen[normKey] = len(out)
		out = append(out, entry)
	}

	switch {
	case cfg.ResourceProfile.CleanEnv:
		// Strict CleanEnv mode: start from an empty env slice and copy ONLY keys from
		// os.Environ() explicitly listed in ResourceProfile.AllowedEnvKeys.
		allowSet := make(map[string]struct{}, len(cfg.ResourceProfile.AllowedEnvKeys))
		for _, rawKey := range cfg.ResourceProfile.AllowedEnvKeys {
			key := strings.TrimSpace(rawKey)
			if key == "" {
				continue
			}
			allowSet[normalizeEnvLookupKey(key)] = struct{}{}
		}
		if len(allowSet) > 0 {
			for _, entry := range parentEnv {
				eq := strings.IndexByte(entry, '=')
				if eq <= 0 {
					continue
				}
				k := entry[:eq]
				if normalizeEnvLookupKey(k) == normalizeEnvLookupKey(SubprocessRLimitsEnvVar) {
					continue
				}
				if _, ok := allowSet[normalizeEnvLookupKey(k)]; ok {
					putKV(entry)
				}
			}
		}

	case cfg.MinimalEnv:
		// MinimalEnv == true: construct an explicit non-nil slice so os/exec NEVER inherits os.Environ().
		for _, key := range defaultMinimalEnvKeys {
			if val, ok := os.LookupEnv(key); ok {
				putKV(key + "=" + val)
			}
		}
		for _, rawKey := range cfg.EnvAllowlist {
			key := strings.TrimSpace(rawKey)
			if key == "" {
				continue
			}
			if val, ok := os.LookupEnv(key); ok {
				putKV(key + "=" + val)
			}
		}

	default:
		// CleanEnv == false && MinimalEnv == false: preserve parent os.Environ() + explicit overrides.
		for _, entry := range parentEnv {
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				continue
			}
			if normalizeEnvLookupKey(entry[:eq]) == normalizeEnvLookupKey(SubprocessRLimitsEnvVar) {
				continue
			}
			putKV(entry)
		}
	}

	for _, entry := range cfg.Env {
		putKV(entry)
	}

	if hasRLimits {
		if encoded := formatSubprocessRLimitsEnv(cfg.ResourceProfile); encoded != "" {
			putKV(SubprocessRLimitsEnvVar + "=" + encoded)
		}
	}

	if isolatedTempDir != "" {
		putKV("TMPDIR=" + isolatedTempDir)
		putKV("TMP=" + isolatedTempDir)
		putKV("TEMP=" + isolatedTempDir)
	}

	if out == nil {
		out = []string{}
	}
	return out
}

// SubprocessPoolSnapshot reports point-in-time counters for a SubprocessExecutionPool.
type SubprocessPoolSnapshot struct {
	Started           bool                        `json:"started"`
	Closed            bool                        `json:"closed"`
	MaxWorkers        int                         `json:"max_workers"`
	MaxQueued         int                         `json:"max_queued"`
	ActiveWorkers     int64                       `json:"active_workers"`
	IdleWorkers       int64                       `json:"idle_workers"`
	QueuedTasks       int64                       `json:"queued_tasks"`
	CompletedTasks    uint64                      `json:"completed_tasks"`
	RejectedTasks     uint64                      `json:"rejected_tasks"`
	TimedOutTasks     uint64                      `json:"timed_out_tasks"`
	KilledWorkers     uint64                      `json:"killed_workers"`
	CrashedWorkers    uint64                      `json:"crashed_workers"`
	RecycledWorkers   uint64                      `json:"recycled_workers"`
	SpawnedWorkers    uint64                      `json:"spawned_workers"`
	ResourceProfile   SubprocessResourceProfile   `json:"resource_profile"`
	ResourceTelemetry SubprocessResourceTelemetry `json:"resource_telemetry"`
}

type subprocessTaskReq struct {
	op      string
	payload []byte
}

type subprocessTaskRes struct {
	payload []byte
	err     error
	crashed bool
}

type exitErrBox struct {
	err error
}

type subprocessWorker struct {
	id                uint64
	pid               int
	pgid              int
	tempDir           string
	cgroupApplied     bool
	cgroupLeafDir     string
	cgroupMemoryPeak  atomic.Int64
	cgroupLeafMetrics atomic.Pointer[CgroupV2LeafMetrics]
	cgroupKillUsed    atomic.Bool
	cmd               *exec.Cmd
	stdinW            *os.File
	stdoutR           *os.File
	stderr            *boundedStderrBuffer
	reqCh             chan subprocessTaskReq
	resCh             chan subprocessTaskRes
	stopCh            chan struct{}
	waitDone          chan struct{}
	exited            atomic.Bool
	killingGroup      atomic.Bool
	exitErr           atomic.Pointer[exitErrBox]
	tasksCompleted    uint64

	stopOnce        sync.Once
	closeStdinOnce  sync.Once
	pgKillOnce      sync.Once
	cgroupKillOnce  sync.Once
	cleanTempOnce   sync.Once
	cleanCgroupOnce sync.Once
}

func (w *subprocessWorker) isHealthy() bool {
	return w != nil && !w.exited.Load()
}

func (w *subprocessWorker) waitError() error {
	if w == nil {
		return nil
	}
	if box := w.exitErr.Load(); box != nil {
		return box.err
	}
	return nil
}

func (w *subprocessWorker) closeStdin() {
	if w == nil || w.stdinW == nil {
		return
	}
	w.closeStdinOnce.Do(func() {
		_ = w.stdinW.Close()
	})
}

func (w *subprocessWorker) closeReqAndStdin() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	w.closeStdin()
}

func (w *subprocessWorker) recordPGKill(p *SubprocessExecutionPool) {
	if w == nil || p == nil {
		return
	}
	w.pgKillOnce.Do(func() {
		p.processGroupKillsTotal.Add(1)
	})
}

func (w *subprocessWorker) cleanupTempDir(p *SubprocessExecutionPool) {
	if w == nil || w.tempDir == "" {
		return
	}
	_ = os.RemoveAll(w.tempDir)
	if _, statErr := os.Stat(w.tempDir); errors.Is(statErr, os.ErrNotExist) {
		w.cleanTempOnce.Do(func() {
			if p != nil {
				p.cleanedTempDirsTotal.Add(1)
			}
		})
	}
}

func (w *subprocessWorker) tryCgroupKill(p *SubprocessExecutionPool) {
	if w == nil || !w.cgroupApplied || w.cgroupLeafDir == "" {
		return
	}
	w.cgroupKillOnce.Do(func() {
		if killSubprocessWorkerCgroupV2(w.cgroupLeafDir) {
			w.cgroupKillUsed.Store(true)
			if p != nil {
				p.cgroupKillsTotal.Add(1)
			}
		}
	})
}

func (w *subprocessWorker) cleanupCgroup(p *SubprocessExecutionPool) {
	if w == nil || !w.cgroupApplied || w.cgroupLeafDir == "" {
		return
	}
	w.cleanCgroupOnce.Do(func() {
		metrics := teardownSubprocessWorkerCgroupV2(w.cgroupLeafDir)
		cpMetrics := metrics
		w.cgroupLeafMetrics.Store(&cpMetrics)
		if metrics.MemoryPeakBytes > 0 {
			w.cgroupMemoryPeak.Store(metrics.MemoryPeakBytes)
			if p != nil {
				p.updateCgroupMemoryPeak(metrics.MemoryPeakBytes)
			}
		}
		if p != nil {
			if metrics.MemoryHighEvents > 0 {
				p.cgroupMemoryHighEventsTotal.Add(metrics.MemoryHighEvents)
			}
			if metrics.MemoryMaxEvents > 0 {
				p.cgroupMemoryMaxEventsTotal.Add(metrics.MemoryMaxEvents)
			}
			if metrics.OOMEvents > 0 {
				p.cgroupOOMEventsTotal.Add(metrics.OOMEvents)
			}
			if metrics.OOMKillEvents > 0 {
				p.cgroupOOMKillsTotal.Add(metrics.OOMKillEvents)
			}
			if metrics.CPUUsageMicros > 0 {
				p.cgroupCPUUsageMicrosTotal.Add(metrics.CPUUsageMicros)
			}
			if metrics.CPUThrottledPeriods > 0 {
				p.cgroupCPUThrottledPeriodsTotal.Add(metrics.CPUThrottledPeriods)
			}
			if metrics.CPUThrottledMicros > 0 {
				p.cgroupCPUThrottledMicrosTotal.Add(metrics.CPUThrottledMicros)
			}
			if metrics.PidsMaxEvents > 0 {
				p.cgroupPidsMaxEventsTotal.Add(metrics.PidsMaxEvents)
			}
		}
	})
}

// SubprocessExecutionPool supervises a bounded pool of warm child OS processes speaking the
// length-prefixed RWKP binary protocol over stdin/stdout, providing preemptive OS-level
// termination (Interrupt -> GracePeriod -> Process.Kill + Wait reaping) for non-cooperative
// or untrusted CPU/memory-heavy tasks.
//
// Explicit lifecycle contract:
//   - NewSubprocessExecutionPool validates configuration without spawning any OS processes
//     or background goroutines.
//   - Start(ctx) activates the pool (and prewarms initial workers when PrewarmWorkers > 0).
//   - Shutdown(ctx) / Close() drains or preempts active tasks and reaps every child OS process
//     and helper goroutine before returning.
type SubprocessExecutionPool struct {
	cfg SubprocessPoolConfig

	execSem  chan struct{}
	queueSem chan struct{}
	procSem  chan struct{}
	idleCh   chan *subprocessWorker

	lifecycleMu sync.RWMutex
	started     atomic.Bool
	closing     atomic.Bool
	drainCh     chan struct{}
	killCh      chan struct{}
	killOnce    sync.Once

	liveMu      sync.Mutex
	liveWorkers map[uint64]*subprocessWorker
	workerSeq   atomic.Uint64

	inFlightWG sync.WaitGroup
	bgWG       sync.WaitGroup
	workerWG   sync.WaitGroup
	reaperWG   sync.WaitGroup

	activeWorkers   atomic.Int64
	queuedTasks     atomic.Int64
	completedTasks  atomic.Uint64
	rejectedTasks   atomic.Uint64
	timedOutTasks   atomic.Uint64
	killedWorkers   atomic.Uint64
	crashedWorkers  atomic.Uint64
	recycledWorkers atomic.Uint64
	spawnedWorkers  atomic.Uint64

	totalUserCPUMicros             atomic.Uint64
	totalSystemCPUMicros           atomic.Uint64
	peakWorkerMaxRSSBytes          atomic.Uint64
	processGroupKillsTotal         atomic.Uint64
	cleanedTempDirsTotal           atomic.Uint64
	cgroupApplied                  atomic.Bool
	cgroupMemoryPeakBytes          atomic.Int64
	cgroupMemoryHighEventsTotal    atomic.Uint64
	cgroupMemoryMaxEventsTotal     atomic.Uint64
	cgroupOOMEventsTotal           atomic.Uint64
	cgroupOOMKillsTotal            atomic.Uint64
	cgroupCPUUsageMicrosTotal      atomic.Uint64
	cgroupCPUThrottledPeriodsTotal atomic.Uint64
	cgroupCPUThrottledMicrosTotal  atomic.Uint64
	cgroupPidsMaxEventsTotal       atomic.Uint64
	cgroupKillsTotal               atomic.Uint64
	lastCgroupLeafDir              atomic.Pointer[string]
	lastReapedWorkerStats          atomic.Pointer[SubprocessWorkerResourceStats]

	lastStderr atomic.Pointer[string]
}

// NewSubprocessExecutionPool constructs a validated SubprocessExecutionPool without spawning
// any OS processes or background goroutines.
func NewSubprocessExecutionPool(cfg SubprocessPoolConfig) (*SubprocessExecutionPool, error) {
	norm, err := normalizeSubprocessPoolConfig(cfg)
	if err != nil {
		return nil, err
	}
	var qSem chan struct{}
	if norm.MaxQueued > 0 && norm.QueueTimeout >= 0 {
		qSem = make(chan struct{}, norm.MaxQueued)
	}
	return &SubprocessExecutionPool{
		cfg:         norm,
		execSem:     make(chan struct{}, norm.MaxWorkers),
		queueSem:    qSem,
		procSem:     make(chan struct{}, norm.MaxWorkers),
		idleCh:      make(chan *subprocessWorker, norm.MaxWorkers),
		drainCh:     make(chan struct{}),
		killCh:      make(chan struct{}),
		liveWorkers: make(map[uint64]*subprocessWorker, norm.MaxWorkers),
	}, nil
}

// Config returns a copy of the pool's normalized configuration.
func (p *SubprocessExecutionPool) Config() SubprocessPoolConfig {
	if p == nil {
		return SubprocessPoolConfig{}
	}
	out := p.cfg
	out.Args = append([]string(nil), p.cfg.Args...)
	out.Env = append([]string(nil), p.cfg.Env...)
	out.EnvAllowlist = append([]string(nil), p.cfg.EnvAllowlist...)
	out.ResourceProfile.AllowedEnvKeys = append([]string(nil), p.cfg.ResourceProfile.AllowedEnvKeys...)
	out.ResourceProfile.CgroupV2 = cloneSubprocessCgroupV2Config(p.cfg.ResourceProfile.CgroupV2, false)
	return out
}

// Snapshot returns a lock-free point-in-time snapshot of worker supervision counters.
func (p *SubprocessExecutionPool) Snapshot() SubprocessPoolSnapshot {
	if p == nil {
		return SubprocessPoolSnapshot{
			ResourceTelemetry: SubprocessResourceTelemetry{
				ProcessGroupSupported: subprocessProcessGroupSupported(),
				RLimitSupported:       subprocessRLimitSupported(),
			},
		}
	}
	maxQ := p.cfg.MaxQueued
	if maxQ < 0 {
		maxQ = 0
	}
	rp := p.cfg.ResourceProfile
	rp.AllowedEnvKeys = append([]string(nil), p.cfg.ResourceProfile.AllowedEnvKeys...)
	rp.CgroupV2 = cloneSubprocessCgroupV2Config(p.cfg.ResourceProfile.CgroupV2, false)

	cgroupLeaf := ""
	if s := p.lastCgroupLeafDir.Load(); s != nil {
		cgroupLeaf = *s
	}
	cgroupPeak := p.cgroupMemoryPeakBytes.Load()
	if cgroupPeak == 0 && cgroupLeaf != "" {
		if livePeak := readCgroupMemoryPeakBytes(cgroupLeaf); livePeak > 0 {
			cgroupPeak = livePeak
		}
	}

	return SubprocessPoolSnapshot{
		Started:         p.started.Load(),
		Closed:          p.closing.Load(),
		MaxWorkers:      p.cfg.MaxWorkers,
		MaxQueued:       maxQ,
		ActiveWorkers:   p.activeWorkers.Load(),
		IdleWorkers:     int64(len(p.idleCh)),
		QueuedTasks:     p.queuedTasks.Load(),
		CompletedTasks:  p.completedTasks.Load(),
		RejectedTasks:   p.rejectedTasks.Load(),
		TimedOutTasks:   p.timedOutTasks.Load(),
		KilledWorkers:   p.killedWorkers.Load(),
		CrashedWorkers:  p.crashedWorkers.Load(),
		RecycledWorkers: p.recycledWorkers.Load(),
		SpawnedWorkers:  p.spawnedWorkers.Load(),
		ResourceProfile: rp,
		ResourceTelemetry: SubprocessResourceTelemetry{
			ProcessGroupSupported:          subprocessProcessGroupSupported(),
			RLimitSupported:                subprocessRLimitSupported(),
			TotalUserCPUMicros:             p.totalUserCPUMicros.Load(),
			TotalSystemCPUMicros:           p.totalSystemCPUMicros.Load(),
			PeakWorkerMaxRSSBytes:          p.peakWorkerMaxRSSBytes.Load(),
			ProcessGroupKillsTotal:         p.processGroupKillsTotal.Load(),
			CleanedTempDirsTotal:           p.cleanedTempDirsTotal.Load(),
			CgroupApplied:                  p.cgroupApplied.Load(),
			CgroupLeafDir:                  cgroupLeaf,
			CgroupMemoryPeakBytes:          cgroupPeak,
			CgroupMemoryHighEventsTotal:    p.cgroupMemoryHighEventsTotal.Load(),
			CgroupMemoryMaxEventsTotal:     p.cgroupMemoryMaxEventsTotal.Load(),
			CgroupOOMEventsTotal:           p.cgroupOOMEventsTotal.Load(),
			CgroupOOMKillsTotal:            p.cgroupOOMKillsTotal.Load(),
			CgroupCPUUsageMicrosTotal:      p.cgroupCPUUsageMicrosTotal.Load(),
			CgroupCPUThrottledPeriodsTotal: p.cgroupCPUThrottledPeriodsTotal.Load(),
			CgroupCPUThrottledMicrosTotal:  p.cgroupCPUThrottledMicrosTotal.Load(),
			CgroupPidsMaxEventsTotal:       p.cgroupPidsMaxEventsTotal.Load(),
			CgroupKillsTotal:               p.cgroupKillsTotal.Load(),
		},
	}
}

// WorkerResourceStats returns point-in-time resource isolation and cgroup v2 stats for each live worker.
func (p *SubprocessExecutionPool) WorkerResourceStats() []SubprocessWorkerResourceStats {
	if p == nil {
		return nil
	}
	p.liveMu.Lock()
	workers := make([]*subprocessWorker, 0, len(p.liveWorkers))
	for _, w := range p.liveWorkers {
		workers = append(workers, w)
	}
	p.liveMu.Unlock()

	out := make([]SubprocessWorkerResourceStats, 0, len(workers))
	for _, w := range workers {
		var liveMetrics CgroupV2LeafMetrics
		if w.cgroupApplied && w.cgroupLeafDir != "" {
			liveMetrics = readCgroupLeafMetrics(w.cgroupLeafDir)
		}
		peak := w.cgroupMemoryPeak.Load()
		if liveMetrics.MemoryPeakBytes > peak {
			peak = liveMetrics.MemoryPeakBytes
		}
		out = append(out, SubprocessWorkerResourceStats{
			WorkerID:                  w.id,
			PID:                       w.pid,
			PGID:                      w.pgid,
			TempDir:                   w.tempDir,
			CgroupApplied:             w.cgroupApplied,
			CgroupLeafDir:             w.cgroupLeafDir,
			CgroupMemoryPeakBytes:     peak,
			CgroupMemoryHighEvents:    liveMetrics.MemoryHighEvents,
			CgroupMemoryMaxEvents:     liveMetrics.MemoryMaxEvents,
			CgroupOOMEvents:           liveMetrics.OOMEvents,
			CgroupOOMKillEvents:       liveMetrics.OOMKillEvents,
			CgroupCPUUsageMicros:      liveMetrics.CPUUsageMicros,
			CgroupCPUThrottledPeriods: liveMetrics.CPUThrottledPeriods,
			CgroupCPUThrottledMicros:  liveMetrics.CPUThrottledMicros,
			CgroupPidsMaxEvents:       liveMetrics.PidsMaxEvents,
			CgroupKillUsed:            w.cgroupKillUsed.Load(),
		})
	}
	return out
}

// LastReapedWorkerStats returns the SubprocessWorkerResourceStats recorded for the most recently reaped worker.
func (p *SubprocessExecutionPool) LastReapedWorkerStats() (SubprocessWorkerResourceStats, bool) {
	if p == nil {
		return SubprocessWorkerResourceStats{}, false
	}
	if st := p.lastReapedWorkerStats.Load(); st != nil {
		return *st, true
	}
	return SubprocessWorkerResourceStats{}, false
}

func (p *SubprocessExecutionPool) updateCgroupMemoryPeak(peak int64) {
	if p == nil || peak <= 0 {
		return
	}
	for {
		cur := p.cgroupMemoryPeakBytes.Load()
		if peak <= cur {
			return
		}
		if p.cgroupMemoryPeakBytes.CompareAndSwap(cur, peak) {
			return
		}
	}
}

// LiveWorkers returns the exact count of currently un-reaped child OS processes owned by p.
func (p *SubprocessExecutionPool) LiveWorkers() int {
	if p == nil {
		return 0
	}
	p.liveMu.Lock()
	defer p.liveMu.Unlock()
	return len(p.liveWorkers)
}

// LastWorkerStderr returns the most recently captured bounded stderr tail (up to 4 KiB by default)
// from a crashed or timed-out worker process.
func (p *SubprocessExecutionPool) LastWorkerStderr() string {
	if p == nil {
		return ""
	}
	if s := p.lastStderr.Load(); s != nil {
		return *s
	}
	return ""
}

func (p *SubprocessExecutionPool) storeLastStderr(s string) {
	if s == "" {
		return
	}
	cp := s
	p.lastStderr.Store(&cp)
}

// Start activates the pool and prewarms PrewarmWorkers child OS processes (default 1).
// Calling Start on an already started open pool is a safe no-op.
func (p *SubprocessExecutionPool) Start(ctx context.Context) error {
	if p == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "subprocess", Message: "nil SubprocessExecutionPool"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	p.lifecycleMu.Lock()
	if p.closing.Load() {
		p.lifecycleMu.Unlock()
		return ErrSubprocessPoolClosed
	}
	if p.started.Load() {
		p.lifecycleMu.Unlock()
		return nil
	}
	if err := validateCgroupV2AvailabilityOnStart(p.cfg.ResourceProfile.CgroupV2); err != nil {
		p.lifecycleMu.Unlock()
		return err
	}

	prewarmCount := p.cfg.PrewarmWorkers
	if prewarmCount < 0 {
		prewarmCount = 0
	}
	spawned := make([]*subprocessWorker, 0, prewarmCount)
	for i := 0; i < prewarmCount; i++ {
		if err := ctx.Err(); err != nil {
			p.lifecycleMu.Unlock()
			for _, w := range spawned {
				p.killAndReapWorker(w, p.cfg.GracePeriod)
			}
			return err
		}
		p.procSem <- struct{}{}
		w, err := p.spawnWorkerHoldingProcSem()
		if err != nil {
			p.lifecycleMu.Unlock()
			for _, sw := range spawned {
				p.killAndReapWorker(sw, p.cfg.GracePeriod)
			}
			return err
		}
		spawned = append(spawned, w)
	}

	for _, w := range spawned {
		p.idleCh <- w
	}
	p.started.Store(true)
	p.lifecycleMu.Unlock()
	return nil
}

// Execute dispatches (op, payload) to a warm child worker process within the pool's
// bounded concurrency and queue budget, enforcing MaxPayloadBytes before allocation and
// guaranteeing preemptive OS termination + reaping if TaskTimeout or ctx.Done() fires.
func (p *SubprocessExecutionPool) Execute(ctx context.Context, op string, payload []byte) ([]byte, error) {
	if p == nil {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "subprocess", Message: "nil SubprocessExecutionPool"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if len(op) > MaxSubprocessOpBytes {
		return nil, &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "subprocess",
			Message:   fmt.Sprintf("subprocess op exceeds %d bytes", MaxSubprocessOpBytes),
		}
	}
	// Reject oversized payloads BEFORE acquiring worker slots or allocating buffers.
	if len(payload) > p.cfg.MaxPayloadBytes {
		return nil, ErrSubprocessPayloadTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !p.started.Load() {
		if !p.cfg.AutoStart {
			return nil, ErrSubprocessPoolNotStarted
		}
		if err := p.Start(ctx); err != nil {
			return nil, err
		}
	}

	p.lifecycleMu.RLock()
	if p.closing.Load() {
		p.lifecycleMu.RUnlock()
		return nil, ErrSubprocessPoolClosed
	}
	if !p.started.Load() {
		p.lifecycleMu.RUnlock()
		return nil, ErrSubprocessPoolNotStarted
	}
	p.inFlightWG.Add(1)
	p.lifecycleMu.RUnlock()
	defer p.inFlightWG.Done()

	// 1. Bounded concurrency & queue admission (matching CPUExecutionBudget semantics).
	admitted := false
	if p.queuedTasks.Load() == 0 {
		select {
		case p.execSem <- struct{}{}:
			if err := ctx.Err(); err != nil {
				<-p.execSem
				return nil, err
			}
			if p.closing.Load() {
				<-p.execSem
				return nil, ErrSubprocessPoolClosed
			}
			admitted = true
		default:
		}
	}

	if !admitted {
		if p.queueSem == nil || p.cfg.QueueTimeout < 0 {
			p.rejectedTasks.Add(1)
			return nil, ErrSubprocessOverloaded
		}
		select {
		case p.queueSem <- struct{}{}:
		default:
			p.rejectedTasks.Add(1)
			return nil, ErrSubprocessOverloaded
		}

		p.queuedTasks.Add(1)
		qTimer := acquireSubprocessTimer(p.cfg.QueueTimeout)
		select {
		case p.execSem <- struct{}{}:
			releaseSubprocessTimer(qTimer)
			p.queuedTasks.Add(-1)
			<-p.queueSem
			if err := ctx.Err(); err != nil {
				<-p.execSem
				return nil, err
			}
			if p.closing.Load() {
				<-p.execSem
				return nil, ErrSubprocessPoolClosed
			}
		case <-ctx.Done():
			releaseSubprocessTimer(qTimer)
			p.queuedTasks.Add(-1)
			<-p.queueSem
			return nil, ctx.Err()
		case <-p.drainCh:
			releaseSubprocessTimer(qTimer)
			p.queuedTasks.Add(-1)
			<-p.queueSem
			return nil, ErrSubprocessPoolClosed
		case <-qTimer.C:
			releaseSubprocessTimer(qTimer)
			p.queuedTasks.Add(-1)
			<-p.queueSem
			p.rejectedTasks.Add(1)
			return nil, ErrSubprocessOverloaded
		}
	}

	p.activeWorkers.Add(1)
	defer func() {
		p.activeWorkers.Add(-1)
		<-p.execSem
	}()

	var taskTimer *time.Timer
	var taskTimeoutCh <-chan time.Time
	if p.cfg.TaskTimeout > 0 {
		taskTimer = acquireSubprocessTimer(p.cfg.TaskTimeout)
		taskTimeoutCh = taskTimer.C
	}

	// 2. Acquire a healthy warm worker from idleCh or spawn one within MaxWorkers.
	w, err := p.acquireWorker(ctx, taskTimeoutCh)
	if err != nil {
		releaseSubprocessTimer(taskTimer)
		return nil, err
	}

	// 3. Dispatch frame to worker ioLoop and supervise execution with preemptive OS kill.
	select {
	case w.reqCh <- subprocessTaskReq{op: op, payload: payload}:
	case <-w.stopCh:
		releaseSubprocessTimer(taskTimer)
		p.killAndReapWorker(w, p.cfg.GracePeriod)
		return nil, ErrSubprocessPoolClosed
	}

	select {
	case res := <-w.resCh:
		releaseSubprocessTimer(taskTimer)
		if res.crashed {
			if errors.Is(res.err, ErrSubprocessPayloadTooLarge) {
				p.killAndReapWorker(w, p.cfg.GracePeriod)
				p.killedWorkers.Add(1)
				p.scheduleReplacement()
				return nil, ErrSubprocessPayloadTooLarge
			}
			p.killAndReapWorker(w, p.cfg.GracePeriod)
			p.crashedWorkers.Add(1)
			stderrTail := strings.TrimSpace(w.stderr.String())
			p.storeLastStderr(stderrTail)
			cause := res.err
			if exitErr := w.waitError(); exitErr != nil {
				cause = exitErr
			}
			msg := "subprocess worker crashed mid-task"
			if stderrTail != "" {
				msg = fmt.Sprintf("subprocess worker crashed mid-task (stderr: %s)", stderrTail)
			}
			return nil, &UnifiedError{
				Code:      ErrCodeSubprocessWorkerCrashed,
				Transport: "subprocess",
				Message:   msg,
				Cause:     cause,
			}
		}

		w.tasksCompleted++
		if errors.Is(res.err, ErrSubprocessPayloadTooLarge) {
			p.recycleOrReturnWorker(w)
			return nil, ErrSubprocessPayloadTooLarge
		}
		p.completedTasks.Add(1)
		p.recycleOrReturnWorker(w)
		if res.err != nil {
			return nil, res.err
		}
		return res.payload, nil

	case <-taskTimeoutCh:
		releaseSubprocessTimer(taskTimer)
		p.killAndReapWorker(w, p.cfg.GracePeriod)
		p.timedOutTasks.Add(1)
		p.killedWorkers.Add(1)
		p.storeLastStderr(strings.TrimSpace(w.stderr.String()))
		p.scheduleReplacement()
		return nil, &UnifiedError{
			Code:      ErrCodeSubprocessTaskTimedOut,
			Transport: "subprocess",
			Message:   fmt.Sprintf("subprocess worker task %q exceeded TaskTimeout (%s) and was preemptively terminated", op, p.cfg.TaskTimeout),
			Cause:     context.DeadlineExceeded,
			Timeout:   true,
		}

	case <-ctx.Done():
		releaseSubprocessTimer(taskTimer)
		p.killAndReapWorker(w, p.cfg.GracePeriod)
		p.killedWorkers.Add(1)
		ctxErr := ctx.Err()
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			p.timedOutTasks.Add(1)
		}
		p.storeLastStderr(strings.TrimSpace(w.stderr.String()))
		p.scheduleReplacement()
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return nil, &UnifiedError{
				Code:      ErrCodeSubprocessTaskTimedOut,
				Transport: "subprocess",
				Message:   fmt.Sprintf("subprocess worker task %q context deadline exceeded and was preemptively terminated", op),
				Cause:     ctxErr,
				Timeout:   true,
			}
		}
		return nil, ctxErr

	case <-p.killCh:
		releaseSubprocessTimer(taskTimer)
		p.killAndReapWorker(w, p.cfg.GracePeriod)
		p.killedWorkers.Add(1)
		return nil, ErrSubprocessPoolClosed
	}
}

func (p *SubprocessExecutionPool) acquireWorker(ctx context.Context, taskTimeoutCh <-chan time.Time) (*subprocessWorker, error) {
	for {
		// Fast non-blocking reuse of an already warm worker.
		select {
		case w := <-p.idleCh:
			if w.isHealthy() {
				return w, nil
			}
			p.handleUnexpectedIdleExit(w)
			continue
		default:
		}

		select {
		case w := <-p.idleCh:
			if w.isHealthy() {
				return w, nil
			}
			p.handleUnexpectedIdleExit(w)
			continue

		case p.procSem <- struct{}{}:
			if p.closing.Load() {
				<-p.procSem
				return nil, ErrSubprocessPoolClosed
			}
			w, err := p.spawnWorkerHoldingProcSem()
			if err != nil {
				return nil, err
			}
			return w, nil

		case <-taskTimeoutCh:
			p.timedOutTasks.Add(1)
			return nil, &UnifiedError{
				Code:      ErrCodeSubprocessTaskTimedOut,
				Transport: "subprocess",
				Message:   "subprocess worker acquisition exceeded TaskTimeout",
				Cause:     context.DeadlineExceeded,
				Timeout:   true,
			}

		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				p.timedOutTasks.Add(1)
			}
			return nil, ctx.Err()

		case <-p.drainCh:
			return nil, ErrSubprocessPoolClosed
		}
	}
}

func (p *SubprocessExecutionPool) handleUnexpectedIdleExit(w *subprocessWorker) {
	if w == nil {
		return
	}
	p.killAndReapWorker(w, p.cfg.GracePeriod)
	p.crashedWorkers.Add(1)
	p.storeLastStderr(strings.TrimSpace(w.stderr.String()))
}

func (p *SubprocessExecutionPool) recycleOrReturnWorker(w *subprocessWorker) {
	if p.cfg.MaxTasksPerWorker > 0 && w.tasksCompleted >= p.cfg.MaxTasksPerWorker {
		p.retireAndReapWorker(w, p.cfg.GracePeriod)
		p.recycledWorkers.Add(1)
		p.scheduleReplacement()
		return
	}
	p.returnIdleWorker(w)
}

func (p *SubprocessExecutionPool) returnIdleWorker(w *subprocessWorker) {
	if w == nil {
		return
	}
	p.lifecycleMu.RLock()
	if p.closing.Load() || !w.isHealthy() {
		closing := p.closing.Load()
		p.lifecycleMu.RUnlock()
		if !closing && !w.isHealthy() {
			p.crashedWorkers.Add(1)
			p.storeLastStderr(strings.TrimSpace(w.stderr.String()))
		}
		p.retireAndReapWorker(w, p.cfg.GracePeriod)
		return
	}
	p.idleCh <- w
	p.lifecycleMu.RUnlock()
}

func (p *SubprocessExecutionPool) scheduleReplacement() {
	p.lifecycleMu.RLock()
	if p.closing.Load() {
		p.lifecycleMu.RUnlock()
		return
	}
	p.bgWG.Add(1)
	p.lifecycleMu.RUnlock()

	go func() {
		defer p.bgWG.Done()
		select {
		case p.procSem <- struct{}{}:
			if p.closing.Load() {
				<-p.procSem
				return
			}
			w, err := p.spawnWorkerHoldingProcSem()
			if err != nil {
				return
			}
			p.returnIdleWorker(w)
		default:
			// All MaxWorkers process slots are already active or warming.
		}
	}()
}

func durationToMicrosCeilSubMicro(d time.Duration) uint64 {
	if d <= 0 {
		return 0
	}
	us := uint64(d / time.Microsecond)
	if us == 0 {
		return 1
	}
	return us
}

func (p *SubprocessExecutionPool) recordProcessStateUsage(ps *os.ProcessState) (userMicros, sysMicros, rssBytes uint64) {
	if p == nil || ps == nil {
		return 0, 0, 0
	}
	if u := durationToMicrosCeilSubMicro(ps.UserTime()); u > 0 {
		userMicros = u
		p.totalUserCPUMicros.Add(u)
	}
	if s := durationToMicrosCeilSubMicro(ps.SystemTime()); s > 0 {
		sysMicros = s
		p.totalSystemCPUMicros.Add(s)
	}
	if rss := extractProcessMaxRSSBytes(ps); rss > 0 {
		rssBytes = rss
		for {
			cur := p.peakWorkerMaxRSSBytes.Load()
			if rss <= cur {
				break
			}
			if p.peakWorkerMaxRSSBytes.CompareAndSwap(cur, rss) {
				break
			}
		}
	}
	return userMicros, sysMicros, rssBytes
}

func provisionWorkerTempDir(rp SubprocessResourceProfile) (string, error) {
	if !rp.IsolateTempDir {
		return "", nil
	}
	baseDir := rp.TempBaseDir
	if baseDir != "" {
		if err := os.MkdirAll(baseDir, 0o700); err != nil {
			return "", &UnifiedError{
				Code:      ErrCodeSubprocessWorkerCrashed,
				Transport: "subprocess",
				Message:   fmt.Sprintf("failed preparing subprocess TempBaseDir %q", baseDir),
				Cause:     err,
			}
		}
	}
	dir, err := os.MkdirTemp(baseDir, "rawgo-subproc-*")
	if err != nil {
		return "", &UnifiedError{
			Code:      ErrCodeSubprocessWorkerCrashed,
			Transport: "subprocess",
			Message:   "failed creating isolated worker temporary directory",
			Cause:     err,
		}
	}
	if chmodErr := os.Chmod(dir, 0o700); chmodErr != nil {
		_ = os.RemoveAll(dir)
		return "", &UnifiedError{
			Code:      ErrCodeSubprocessWorkerCrashed,
			Transport: "subprocess",
			Message:   "failed setting 0700 permissions on isolated worker temporary directory",
			Cause:     chmodErr,
		}
	}
	return dir, nil
}

// spawnWorkerHoldingProcSem starts one child OS process and its dedicated reaper and I/O
// framing goroutines. Caller MUST hold one token in p.procSem; on error this function
// releases <-p.procSem before returning, while on success the reaper releases <-p.procSem
// strictly after cmd.Wait() finishes reaping the child process.
func (p *SubprocessExecutionPool) spawnWorkerHoldingProcSem() (*subprocessWorker, error) {
	if err := validateCgroupV2AvailabilityOnStart(p.cfg.ResourceProfile.CgroupV2); err != nil {
		<-p.procSem
		return nil, err
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		<-p.procSem
		return nil, &UnifiedError{Code: ErrCodeSubprocessWorkerCrashed, Transport: "subprocess", Message: "failed creating worker stdin pipe", Cause: err}
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		<-p.procSem
		return nil, &UnifiedError{Code: ErrCodeSubprocessWorkerCrashed, Transport: "subprocess", Message: "failed creating worker stdout pipe", Cause: err}
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		<-p.procSem
		return nil, &UnifiedError{Code: ErrCodeSubprocessWorkerCrashed, Transport: "subprocess", Message: "failed creating worker stderr pipe", Cause: err}
	}

	workerTempDir, tempErr := provisionWorkerTempDir(p.cfg.ResourceProfile)
	if tempErr != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		<-p.procSem
		return nil, tempErr
	}

	cmd := exec.Command(p.cfg.Command, p.cfg.Args...)
	cmd.Dir = p.cfg.Dir
	cmd.Env = buildWorkerEnv(p.cfg, workerTempDir)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	configureWorkerCmdProcessGroup(cmd, p.cfg.ResourceProfile.IsolateProcessGroup)

	stderrRing := newBoundedStderrBuffer(p.cfg.StderrCaptureBytes)

	if startErr := cmd.Start(); startErr != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		if workerTempDir != "" {
			_ = os.RemoveAll(workerTempDir)
			p.cleanedTempDirsTotal.Add(1)
		}
		<-p.procSem
		return nil, &UnifiedError{
			Code:      ErrCodeSubprocessWorkerCrashed,
			Transport: "subprocess",
			Message:   fmt.Sprintf("failed starting subprocess worker %q", p.cfg.Command),
			Cause:     startErr,
		}
	}

	// Close child-side descriptors immediately in the parent so child exit triggers immediate EOF.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	pgid := 0
	if p.cfg.ResourceProfile.IsolateProcessGroup && subprocessProcessGroupSupported() && pid > 1 {
		pgid = pid
	}

	seq := p.workerSeq.Add(1)
	var (
		cgroupLeafDir string
		cgroupApplied bool
	)
	if p.cfg.ResourceProfile.CgroupV2 != nil {
		var cgErr error
		cgroupLeafDir, cgroupApplied, cgErr = enrollSubprocessWorkerCgroupV2(p.cfg.ResourceProfile.CgroupV2, seq, pid)
		if cgErr != nil {
			_ = stdinW.Close()
			_ = stdoutR.Close()
			_ = stderrR.Close()
			if pgid > 1 {
				_ = signalProcessGroupKill(pgid)
			}
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			if workerTempDir != "" {
				_ = os.RemoveAll(workerTempDir)
				p.cleanedTempDirsTotal.Add(1)
			}
			<-p.procSem
			return nil, cgErr
		}
		p.cgroupApplied.Store(cgroupApplied)
		if cgroupApplied && cgroupLeafDir != "" {
			cpLeaf := cgroupLeafDir
			p.lastCgroupLeafDir.Store(&cpLeaf)
		}
	}

	w := &subprocessWorker{
		id:            seq,
		pid:           pid,
		pgid:          pgid,
		tempDir:       workerTempDir,
		cgroupApplied: cgroupApplied,
		cgroupLeafDir: cgroupLeafDir,
		cmd:           cmd,
		stdinW:        stdinW,
		stdoutR:       stdoutR,
		stderr:        stderrRing,
		reqCh:         make(chan subprocessTaskReq, 1),
		resCh:         make(chan subprocessTaskRes, 1),
		stopCh:        make(chan struct{}),
		waitDone:      make(chan struct{}),
	}

	p.liveMu.Lock()
	p.liveWorkers[w.id] = w
	p.liveMu.Unlock()
	p.spawnedWorkers.Add(1)

	stderrDone := make(chan struct{})
	p.reaperWG.Add(2)
	go func() {
		defer p.reaperWG.Done()
		_, _ = io.Copy(stderrRing, stderrR)
		_ = stderrR.Close()
		close(stderrDone)
	}()

	go func() {
		defer p.reaperWG.Done()
		waitErr := cmd.Wait()
		uMicros, sMicros, rssBytes := p.recordProcessStateUsage(cmd.ProcessState)

		// If process-group isolation is active and the worker exited on its own (crash/recycle)
		// while leaving behind background grandchild processes in its pgid, sweep them before
		// draining stderr or removing the confined temp/cgroup directories.
		if w.pgid > 1 && !w.killingGroup.Load() {
			p.sweepRemainingProcessGroup(w)
		}

		// Wait briefly for stderr pipe drain (already at EOF for direct child processes).
		select {
		case <-stderrDone:
		case <-time.After(100 * time.Millisecond):
			_ = stderrR.Close()
			<-stderrDone
		}
		w.cleanupCgroup(p)
		w.cleanupTempDir(p)
		var leafMetrics CgroupV2LeafMetrics
		if mp := w.cgroupLeafMetrics.Load(); mp != nil {
			leafMetrics = *mp
		}
		reapedStats := SubprocessWorkerResourceStats{
			WorkerID:                  w.id,
			PID:                       w.pid,
			PGID:                      w.pgid,
			TempDir:                   w.tempDir,
			UserCPUMicros:             uMicros,
			SystemCPUMicros:           sMicros,
			MaxRSSBytes:               rssBytes,
			CgroupApplied:             w.cgroupApplied,
			CgroupLeafDir:             w.cgroupLeafDir,
			CgroupMemoryPeakBytes:     w.cgroupMemoryPeak.Load(),
			CgroupMemoryHighEvents:    leafMetrics.MemoryHighEvents,
			CgroupMemoryMaxEvents:     leafMetrics.MemoryMaxEvents,
			CgroupOOMEvents:           leafMetrics.OOMEvents,
			CgroupOOMKillEvents:       leafMetrics.OOMKillEvents,
			CgroupCPUUsageMicros:      leafMetrics.CPUUsageMicros,
			CgroupCPUThrottledPeriods: leafMetrics.CPUThrottledPeriods,
			CgroupCPUThrottledMicros:  leafMetrics.CPUThrottledMicros,
			CgroupPidsMaxEvents:       leafMetrics.PidsMaxEvents,
			CgroupKillUsed:            w.cgroupKillUsed.Load(),
		}
		p.lastReapedWorkerStats.Store(&reapedStats)
		w.exitErr.Store(&exitErrBox{err: waitErr})
		w.exited.Store(true)

		p.liveMu.Lock()
		delete(p.liveWorkers, w.id)
		p.liveMu.Unlock()

		<-p.procSem
		close(w.waitDone)
	}()

	p.workerWG.Add(1)
	go func() {
		defer p.workerWG.Done()
		p.runWorkerIOLoop(w)
	}()

	return w, nil
}

func (p *SubprocessExecutionPool) runWorkerIOLoop(w *subprocessWorker) {
	defer func() {
		w.closeStdin()
		_ = w.stdoutR.Close()
	}()

	bw := bufio.NewWriterSize(w.stdinW, 4096)
	br := bufio.NewReaderSize(w.stdoutR, 4096)
	var hdr [subprocessFrameHeaderBytes + 2]byte

	for {
		var req subprocessTaskReq
		select {
		case <-w.stopCh:
			return
		case req = <-w.reqCh:
		}
		frameLen := 2 + len(req.op) + len(req.payload)
		copy(hdr[:4], subprocessMagicBytes[:])
		hdr[4] = SubprocessMsgRequest
		binary.BigEndian.PutUint32(hdr[5:9], uint32(frameLen))
		binary.BigEndian.PutUint16(hdr[9:11], uint16(len(req.op)))

		if _, err := bw.Write(hdr[:11]); err != nil {
			w.resCh <- subprocessTaskRes{err: err, crashed: true}
			return
		}
		if len(req.op) > 0 {
			if _, err := bw.WriteString(req.op); err != nil {
				w.resCh <- subprocessTaskRes{err: err, crashed: true}
				return
			}
		}
		if len(req.payload) > 0 {
			if _, err := bw.Write(req.payload); err != nil {
				w.resCh <- subprocessTaskRes{err: err, crashed: true}
				return
			}
		}
		if err := bw.Flush(); err != nil {
			w.resCh <- subprocessTaskRes{err: err, crashed: true}
			return
		}

		if _, err := io.ReadFull(br, hdr[:subprocessFrameHeaderBytes]); err != nil {
			w.resCh <- subprocessTaskRes{err: err, crashed: true}
			return
		}
		if !bytes.Equal(hdr[:4], subprocessMagicBytes[:]) {
			w.resCh <- subprocessTaskRes{
				err: &UnifiedError{
					Code:      ErrCodeSubprocessProtocol,
					Transport: "subprocess",
					Message:   "malformed RWKP magic in worker response",
				},
				crashed: true,
			}
			return
		}

		msgType := hdr[4]
		respLen := binary.BigEndian.Uint32(hdr[5:9])

		if msgType == SubprocessMsgOversized {
			if respLen > 0 {
				if respLen > 4096 {
					w.resCh <- subprocessTaskRes{err: ErrSubprocessPayloadTooLarge, crashed: true}
					return
				}
				if _, err := io.CopyN(io.Discard, br, int64(respLen)); err != nil {
					w.resCh <- subprocessTaskRes{err: err, crashed: true}
					return
				}
			}
			w.resCh <- subprocessTaskRes{err: ErrSubprocessPayloadTooLarge, crashed: false}
			continue
		}

		// Enforce MaxPayloadBytes BEFORE allocating response slice!
		if uint64(respLen) > uint64(p.cfg.MaxPayloadBytes) {
			w.resCh <- subprocessTaskRes{err: ErrSubprocessPayloadTooLarge, crashed: true}
			return
		}

		var out []byte
		if respLen > 0 {
			out = make([]byte, int(respLen))
			if _, err := io.ReadFull(br, out); err != nil {
				w.resCh <- subprocessTaskRes{err: err, crashed: true}
				return
			}
		}

		switch msgType {
		case SubprocessMsgResponse:
			w.resCh <- subprocessTaskRes{payload: out}
		case SubprocessMsgError:
			w.resCh <- subprocessTaskRes{
				err: &UnifiedError{
					Code:      ErrCodeSubprocessTaskFailed,
					Transport: "subprocess",
					Message:   string(out),
				},
			}
		default:
			w.resCh <- subprocessTaskRes{
				err: &UnifiedError{
					Code:      ErrCodeSubprocessProtocol,
					Transport: "subprocess",
					Message:   fmt.Sprintf("unexpected RWKP worker message type 0x%02x", msgType),
				},
				crashed: true,
			}
			return
		}
	}
}

// retireAndReapWorker cleanly closes an idle/recycled worker's stdin so RunSubprocessWorkerLoop
// exits on EOF, escalating to Interrupt -> Kill only if the child ignores EOF beyond gracePeriod.
func (p *SubprocessExecutionPool) retireAndReapWorker(w *subprocessWorker, gracePeriod time.Duration) {
	if w == nil {
		return
	}
	w.closeReqAndStdin()
	if gracePeriod <= 0 {
		gracePeriod = DefaultSubprocessGracePeriod
	}
	timer := acquireSubprocessTimer(gracePeriod)
	select {
	case <-w.waitDone:
		releaseSubprocessTimer(timer)
		return
	case <-timer.C:
		releaseSubprocessTimer(timer)
	}
	p.killAndReapWorker(w, gracePeriod/2)
}

func (p *SubprocessExecutionPool) sweepRemainingProcessGroup(w *subprocessWorker) {
	if w == nil || w.pgid <= 1 {
		return
	}
	if !isProcessGroupAlive(w.pgid) {
		return
	}
	_ = signalProcessGroupKill(w.pgid)
	w.recordPGKill(p)
	deadline := time.Now().Add(50 * time.Millisecond)
	for isProcessGroupAlive(w.pgid) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}

func (p *SubprocessExecutionPool) killAndReapProcessGroupWorker(w *subprocessWorker, gracePeriod time.Duration) {
	w.killingGroup.Store(true)

	// Send graceful SIGINT to the entire worker process group (-pgid).
	_ = signalProcessGroupInterrupt(w.pgid)
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Signal(os.Interrupt)
	}

	if gracePeriod > 0 && isProcessGroupAlive(w.pgid) {
		timer := acquireSubprocessTimer(gracePeriod)
		select {
		case <-w.waitDone:
			// Even if the direct worker process exited on SIGINT, give any remaining
			// grandchild in -pgid up to the remaining gracePeriod before SIGKILL.
			expired := false
			for isProcessGroupAlive(w.pgid) && !expired {
				select {
				case <-timer.C:
					expired = true
				default:
					time.Sleep(2 * time.Millisecond)
				}
			}
			releaseSubprocessTimer(timer)
		case <-timer.C:
			releaseSubprocessTimer(timer)
		}
	}

	// Trigger Linux 5.14+ atomic cgroup.kill (when present) and always sweep -pgid with SIGKILL
	// so detached grandchild processes cannot survive as orphans.
	w.tryCgroupKill(p)
	_ = signalProcessGroupKill(w.pgid)
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	w.recordPGKill(p)
	<-w.waitDone

	deadline := time.Now().Add(50 * time.Millisecond)
	for isProcessGroupAlive(w.pgid) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	w.cleanupCgroup(p)
	w.cleanupTempDir(p)
}

// killAndReapWorker enforces preemptive OS termination:
//  1. Closes stdin and sends os.Interrupt (or -pgid SIGINT when IsolateProcessGroup is true).
//  2. Waits up to gracePeriod for clean exit.
//  3. Issues uncatchable SIGKILL (including -pgid SIGKILL on Unix when IsolateProcessGroup is true)
//     and waits for cmd.Wait() reaping + isolated temp directory deletion.
func (p *SubprocessExecutionPool) killAndReapWorker(w *subprocessWorker, gracePeriod time.Duration) {
	if w == nil {
		return
	}
	w.closeReqAndStdin()
	if w.pgid > 1 {
		p.killAndReapProcessGroupWorker(w, gracePeriod)
		return
	}
	select {
	case <-w.waitDone:
		w.cleanupCgroup(p)
		w.cleanupTempDir(p)
		return
	default:
	}

	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Signal(os.Interrupt)
	}

	if gracePeriod > 0 {
		timer := acquireSubprocessTimer(gracePeriod)
		select {
		case <-w.waitDone:
			releaseSubprocessTimer(timer)
			w.cleanupCgroup(p)
			w.cleanupTempDir(p)
			return
		case <-timer.C:
			releaseSubprocessTimer(timer)
		}
	}

	w.tryCgroupKill(p)
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	<-w.waitDone
	w.cleanupCgroup(p)
	w.cleanupTempDir(p)
}

func (p *SubprocessExecutionPool) triggerKillCh() {
	p.killOnce.Do(func() {
		close(p.killCh)
	})
}

func (p *SubprocessExecutionPool) forceKillAllLiveWorkers() {
	p.liveMu.Lock()
	workers := make([]*subprocessWorker, 0, len(p.liveWorkers))
	for _, w := range p.liveWorkers {
		workers = append(workers, w)
	}
	p.liveMu.Unlock()

	for _, w := range workers {
		w.closeReqAndStdin()
		if w.pgid > 1 {
			w.killingGroup.Store(true)
			_ = signalProcessGroupKill(w.pgid)
			w.recordPGKill(p)
		}
		if w.cmd != nil && w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
	}
}

// Shutdown stops admitting new tasks, cleanly retires idle workers, waits up to ctx for
// in-flight tasks to complete, and if ctx expires, forcibly kills and reaps all remaining
// child worker processes so zero OS processes or goroutines ever leak.
func (p *SubprocessExecutionPool) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	p.lifecycleMu.Lock()
	alreadyClosing := p.closing.Swap(true)
	var idleList []*subprocessWorker
	if !alreadyClosing {
		close(p.drainCh)
		for {
			select {
			case w := <-p.idleCh:
				idleList = append(idleList, w)
			default:
				goto drainedIdle
			}
		}
	}
drainedIdle:
	p.lifecycleMu.Unlock()

	if len(idleList) > 0 {
		var idleWG sync.WaitGroup
		for _, w := range idleList {
			idleWG.Add(1)
			go func(worker *subprocessWorker) {
				defer idleWG.Done()
				p.retireAndReapWorker(worker, p.cfg.GracePeriod)
			}(w)
		}
		idleWG.Wait()
	}

	activeDone := make(chan struct{})
	go func() {
		p.inFlightWG.Wait()
		p.bgWG.Wait()
		close(activeDone)
	}()

	var shutdownErr error
	select {
	case <-activeDone:
	case <-ctx.Done():
		p.triggerKillCh()
		p.forceKillAllLiveWorkers()
		<-activeDone
		shutdownErr = &UnifiedError{
			Code:      ErrCodeShutdownTimeout,
			Transport: "subprocess",
			Message:   "subprocess pool shutdown deadline exceeded; remaining workers forcibly killed and reaped",
			Cause:     ctx.Err(),
			Timeout:   true,
		}
	}

	p.triggerKillCh()
	p.forceKillAllLiveWorkers()
	p.workerWG.Wait()
	p.reaperWG.Wait()
	return shutdownErr
}

// Close immediately terminates all idle and active worker processes and waits until every
// child process and supervision goroutine has exited cleanly.
func (p *SubprocessExecutionPool) Close() error {
	if p == nil {
		return nil
	}
	p.triggerKillCh()
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.GracePeriod)
	defer cancel()
	_ = p.Shutdown(ctx)
	return nil
}

// =============================================================================
// HTTP Middleware & Handler Integration
// =============================================================================

type subprocessPoolCtxKey struct{}

// SubprocessPoolFromContext retrieves a *SubprocessExecutionPool attached by pool.HTTPMiddleware().
func SubprocessPoolFromContext(ctx context.Context) *SubprocessExecutionPool {
	if ctx == nil {
		return nil
	}
	pool, _ := ctx.Value(subprocessPoolCtxKey{}).(*SubprocessExecutionPool)
	return pool
}

// WriteSubprocessHTTPError maps SubprocessExecutionPool errors to deterministic HTTP status codes:
//   - ErrSubprocessOverloaded      -> 429 Too Many Requests (with Retry-After: 1)
//   - ErrSubprocessPayloadTooLarge -> 413 Request Entity Too Large
//   - ErrSubprocessTaskTimedOut    -> 504 Gateway Timeout
//   - context.Canceled             -> 408 Request Timeout
//   - ErrSubprocessPoolClosed / ErrSubprocessPoolNotStarted -> 503 Service Unavailable
//   - Worker crash / task failure  -> 502 Bad Gateway
func WriteSubprocessHTTPError(w http.ResponseWriter, err error) {
	if w == nil || err == nil {
		return
	}
	switch {
	case errors.Is(err, ErrSubprocessPayloadTooLarge):
		_ = JSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": "subprocess_payload_too_large",
			"code":  string(ErrCodeSubprocessPayloadTooLarge),
		})
	case errors.Is(err, ErrSubprocessOverloaded):
		w.Header().Set("Retry-After", "1")
		_ = JSON(w, http.StatusTooManyRequests, map[string]any{
			"error": "subprocess_pool_overloaded",
			"code":  string(ErrCodeSubprocessOverloaded),
		})
	case errors.Is(err, ErrSubprocessTaskTimedOut) || errors.Is(err, context.DeadlineExceeded):
		_ = JSON(w, http.StatusGatewayTimeout, map[string]any{
			"error": "subprocess_task_timed_out",
			"code":  string(ErrCodeSubprocessTaskTimedOut),
		})
	case errors.Is(err, context.Canceled):
		_ = JSON(w, http.StatusRequestTimeout, map[string]any{
			"error": "request_cancelled",
		})
	case errors.Is(err, ErrSubprocessPoolClosed) || errors.Is(err, ErrSubprocessPoolNotStarted):
		w.Header().Set("Retry-After", "1")
		_ = JSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "subprocess_pool_unavailable",
		})
	default:
		code := string(ErrCodeSubprocessTaskFailed)
		if errors.Is(err, ErrSubprocessWorkerCrashed) {
			code = string(ErrCodeSubprocessWorkerCrashed)
		}
		_ = JSON(w, http.StatusBadGateway, map[string]any{
			"error": "subprocess_execution_failed",
			"code":  code,
		})
	}
}

// ExecuteSubprocessHTTP executes (op, payload) on pool using r.Context() and automatically writes
// the appropriate HTTP error status (429/413/504/502) to w when execution fails.
func ExecuteSubprocessHTTP(w http.ResponseWriter, r *http.Request, pool *SubprocessExecutionPool, op string, payload []byte) ([]byte, bool) {
	if pool == nil {
		WriteSubprocessHTTPError(w, ErrSubprocessPoolNotStarted)
		return nil, false
	}
	out, err := pool.Execute(r.Context(), op, payload)
	if err != nil {
		WriteSubprocessHTTPError(w, err)
		return nil, false
	}
	return out, true
}

// HTTPMiddleware attaches p to the HTTP request context and enforces MaxPayloadBytes on
// incoming request bodies upfront (returning 413 Request Entity Too Large before buffering
// oversized bodies).
func (p *SubprocessExecutionPool) HTTPMiddleware() HTTPMiddleware {
	return func(next http.Handler) http.Handler {
		if next == nil {
			next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p == nil {
				WriteSubprocessHTTPError(w, ErrSubprocessPoolNotStarted)
				return
			}
			maxBytes := int64(p.cfg.MaxPayloadBytes)
			if r.ContentLength > maxBytes {
				WriteSubprocessHTTPError(w, ErrSubprocessPayloadTooLarge)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			ctx := context.WithValue(r.Context(), subprocessPoolCtxKey{}, p)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Handler returns an http.HandlerFunc that reads the bounded HTTP request body (enforcing
// MaxPayloadBytes -> 413), dispatches op to p, maps overload/timeout/crash errors to
// 429/413/504/502, and writes the worker's response payload with 200 OK.
func (p *SubprocessExecutionPool) Handler(op string) http.HandlerFunc {
	return NewSubprocessHandler(p, op)
}

// NewSubprocessHandler wraps task execution on pool for HTTP endpoints, mapping:
//   - ErrSubprocessOverloaded      -> 429 Too Many Requests (Retry-After: 1)
//   - ErrSubprocessPayloadTooLarge -> 413 Request Entity Too Large
//   - ErrSubprocessTaskTimedOut    -> 504 Gateway Timeout
func NewSubprocessHandler(pool *SubprocessExecutionPool, op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			WriteSubprocessHTTPError(w, ErrSubprocessPoolNotStarted)
			return
		}
		maxBytes := pool.cfg.MaxPayloadBytes
		if r.ContentLength > int64(maxBytes) {
			WriteSubprocessHTTPError(w, ErrSubprocessPayloadTooLarge)
			return
		}

		var body []byte
		if r.Body != nil {
			defer r.Body.Close()
			var err error
			body, err = readBoundedSubprocessBody(r.Body, maxBytes)
			if err != nil {
				var maxBytesErr *http.MaxBytesError
				if errors.Is(err, ErrSubprocessPayloadTooLarge) || errors.As(err, &maxBytesErr) {
					WriteSubprocessHTTPError(w, ErrSubprocessPayloadTooLarge)
					return
				}
				_ = JSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request_body"})
				return
			}
		}

		effectiveOp := op
		if effectiveOp == "" {
			effectiveOp = strings.TrimSpace(r.Header.Get("X-Subprocess-Op"))
		}

		out, ok := ExecuteSubprocessHTTP(w, r, pool, effectiveOp, body)
		if !ok {
			return
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.WriteHeader(http.StatusOK)
		if len(out) > 0 {
			_, _ = w.Write(out)
		}
	}
}

func readBoundedSubprocessBody(r io.Reader, maxBytes int) ([]byte, error) {
	limited := io.LimitReader(r, int64(maxBytes)+1)
	var buf bytes.Buffer
	n, err := io.Copy(&buf, limited)
	if err != nil {
		return nil, err
	}
	if n > int64(maxBytes) {
		return nil, ErrSubprocessPayloadTooLarge
	}
	return buf.Bytes(), nil
}
