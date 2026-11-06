package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// OutputFormat selects the structured encoding format.
type OutputFormat int

const (
	// FormatJSON encodes each record as a single-line JSON object terminated by '\n'.
	FormatJSON OutputFormat = iota
	// FormatText encodes each record in human-readable key=value text format terminated by '\n'.
	FormatText
)

// Config configures a Logger and its underlying Handler, Redactor, Sink, and policies.
type Config struct {
	// Writer is the output destination (defaults to os.Stderr if neither Writer nor File is set).
	// Standard streams (os.Stdout, os.Stderr) and caller-supplied writers are never closed
	// on Logger.Close unless OwnWriter is explicitly set to true (and even then, os.Stdout
	// and os.Stderr are never closed).
	Writer io.Writer
	// OwnWriter transfers close ownership of Writer to the Logger when true.
	OwnWriter bool
	// File configures an optional module-managed rotating file sink. When non-nil,
	// Logger opens and owns the RotatingFileSink (or fans out to both Writer and File
	// if both Writer and File are provided).
	File *RotationConfig
	// Format selects FormatJSON (default) or FormatText.
	Format OutputFormat
	// Level is the minimum enabled severity level (defaults to LevelInfo).
	// Pass a *DynamicLevel or *slog.LevelVar for runtime-adjustable thresholds.
	Level slog.Leveler
	// AddSource includes caller file and line ("source") in emitted records.
	AddSource bool
	// StaticAttrs are key-value attributes attached to every emitted record and
	// subjected to the configured RedactPolicy.
	StaticAttrs []slog.Attr
	// ExtractContext enables synchronous extraction of correlation metadata
	// (correlation_id, trace_id, span_id, request_id, tenant_id, WithContextAttrs)
	// from the log call's context.Context before queuing.
	ExtractContext bool
	// ContextExtractors are additional opt-in extractors invoked synchronously at Handle time.
	ContextExtractors []ContextExtractor
	// Redact configures sensitive-data redaction. By default, DefaultRedactPolicy()
	// is applied unless DisableRedaction is true.
	Redact *RedactPolicy
	// Redactor allows sharing a dynamically updatable *Redactor across multiple loggers.
	// If nil, a new *Redactor is constructed from Redact (or DefaultRedactPolicy).
	Redactor *Redactor
	// DisableRedaction disables automatic key/path/value redaction (value safety
	// sanitization for NaN/Inf, cycles, and control characters remains active).
	DisableRedaction bool
	// DedupeAttributes removes duplicate attribute keys within the same group scope,
	// keeping the last value (last-wins) so JSON objects never contain duplicate keys.
	DedupeAttributes bool
	// PreventKeyCollisions prefixes top-level user attributes that collide with
	// reserved slog keys ("time", "level", "msg", "source") with CollisionPrefix (default "attr_").
	PreventKeyCollisions bool
	// CollisionPrefix is the prefix applied when PreventKeyCollisions is true (default "attr_").
	CollisionPrefix string
	// MaxRecordBytes bounds the maximum encoded byte length of a single record (default 256 KiB).
	MaxRecordBytes int64
	// TruncateOversize truncates oversized records into a valid JSON/text summary record
	// instead of rejecting them when MaxRecordBytes is exceeded.
	TruncateOversize bool
	// Async configures bounded in-memory buffering, asynchronous worker delivery,
	// and overflow backpressure.
	Async AsyncConfig
	// Sampling configures optional window-based rate suppression.
	Sampling *SamplingConfig
	// RingCapacity, when > 0, maintains an in-memory diagnostic RingBuffer of the
	// most recent N redacted records accessible via Logger.RecentEntries.
	RingCapacity int
	// ReplaceAttr is an optional post-redaction attribute transformer matching slog.HandlerOptions.ReplaceAttr.
	ReplaceAttr func(groups []string, a slog.Attr) slog.Attr
	// OnError is an optional recursion-safe callback invoked when encoding, redaction,
	// write, short-write, rotation, flush, or sync errors occur.
	OnError func(op string, err error)
	// OnDrop is an optional recursion-safe callback invoked when a record is dropped
	// or rejected due to backpressure, sampling, oversize, or post-close logging.
	OnDrop func(evt DropEvent)
}

// StatsSnapshot provides a comprehensive point-in-time view of logger and sink metrics.
type StatsSnapshot struct {
	AcceptedSeq          uint64
	WrittenSeq           uint64
	FlushedSeq           uint64
	SyncedSeq            uint64
	SupportsSync         bool
	AcceptedRecords      uint64
	WrittenRecords       uint64
	WrittenBytes         uint64
	FlushedRecords       uint64
	SyncedRecords        uint64
	QueuedRecords        int64
	QueuedBytes          int64
	DroppedRecords       uint64
	DroppedBytes         uint64
	DroppedQueueFull     uint64
	DroppedEvictedOldest uint64
	DroppedRejected      uint64
	DroppedSampled       uint64
	DroppedClosed        uint64
	DroppedOversize      uint64
	DroppedRecursive     uint64
	WriteErrors          uint64
	ShortWrites          uint64
	EncodingErrors       uint64
	RedactionErrors      uint64
	FlushErrors          uint64
	SyncErrors           uint64
	Rotations            uint64
	RotationErrors       uint64
	CompressedFiles      uint64
	DeletedBackups       uint64
	Health               SinkHealth
	LastError            string
	LastErrorTime        time.Time
}

type boundAttr struct {
	attr            slog.Attr
	alreadyRedacted bool
}

type boundStep struct {
	group          string
	groupsPath     []string
	boundAttrs     []boundAttr
	sanitizedAttrs []slog.Attr
	sanitizedGen   uint64
}

type loggerCore struct {
	cfg              Config
	level            slog.Leveler
	redactor         *Redactor
	primarySink      *managedSink
	secondarySink    *managedSink
	fileSink         *RotatingFileSink
	ring             *RingBuffer
	sampler          *samplerState
	staticSanitized  []slog.Attr
	staticRaw        []slog.Attr
	staticGen        uint64
	staticMu         sync.Mutex
	formatterPool    sync.Pool
	encodingErrors   atomic.Uint64
	redactionErrors  atomic.Uint64
	droppedSampled   atomic.Uint64
	droppedRecursive atomic.Uint64
	hookActiveCount  atomic.Int32
	hookGoroutineID  atomic.Uint64
	closed           atomic.Bool
}

type pooledFormatter struct {
	buf         bytes.Buffer
	jsonHandler *slog.JSONHandler
	textHandler *slog.TextHandler
	frames      []groupFrame
}

// Handler implements slog.Handler and LifecycleHandler, extending standard Go
// structured logging with redaction, context enrichment, buffering, and lifecycle management.
type Handler struct {
	core       *loggerCore
	steps      []boundStep
	level      slog.Leveler // optional override on derived logger
	isRoot     bool
	derivedOff atomic.Bool
}

// Logger wraps an *slog.Logger and its underlying *Handler with explicit
// lifecycle management (Flush, Close, Reopen), operational statistics (Stats, Health),
// dynamic redaction access (Redactor), and derived child logger ownership protection.
type Logger struct {
	slogLogger *slog.Logger
	handler    *Handler
	isOwner    bool
}

// New constructs a new root Logger from cfg.
// If cfg.File is non-nil, OpenRotatingFile is invoked and owned by the returned Logger.
func New(cfg Config) (*Logger, error) {
	h, err := NewHandler(cfg)
	if err != nil {
		return nil, err
	}
	return &Logger{
		slogLogger: slog.New(h),
		handler:    h,
		isOwner:    true,
	}, nil
}

// NewJSON constructs a synchronous or buffered JSON Logger writing to w at level
// with DefaultRedactPolicy() active and caller-retained writer ownership (OwnWriter: false).
func NewJSON(w io.Writer, level slog.Leveler) *Logger {
	l, _ := New(Config{
		Writer: w,
		Format: FormatJSON,
		Level:  level,
	})
	return l
}

// NewText constructs a synchronous or buffered Text Logger writing to w at level
// with DefaultRedactPolicy() active and caller-retained writer ownership (OwnWriter: false).
func NewText(w io.Writer, level slog.Leveler) *Logger {
	l, _ := New(Config{
		Writer: w,
		Format: FormatText,
		Level:  level,
	})
	return l
}

// NewHandler constructs a root *Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	lvl := cfg.Level
	if lvl == nil {
		lvl = LevelInfo
	}
	if cfg.MaxRecordBytes <= 0 {
		cfg.MaxRecordBytes = 256 * 1024
	}
	if cfg.CollisionPrefix == "" {
		cfg.CollisionPrefix = "attr_"
	}

	var redactor *Redactor
	if cfg.Redactor != nil {
		redactor = cfg.Redactor
	} else if cfg.DisableRedaction {
		redactor = NewRedactor(RedactPolicy{
			DisableDefaultFragments: true,
			ScrubValues:             false,
			ScrubMessages:           false,
		})
	} else if cfg.Redact != nil {
		redactor = NewRedactor(*cfg.Redact)
	} else {
		redactor = NewRedactor(DefaultRedactPolicy())
	}

	core := &loggerCore{
		cfg:      cfg,
		level:    lvl,
		redactor: redactor,
	}

	if cfg.RingCapacity > 0 {
		core.ring = NewRingBuffer(cfg.RingCapacity)
	}

	if cfg.Sampling != nil {
		scfg := *cfg.Sampling
		if scfg.Window <= 0 {
			scfg.Window = time.Second
		}
		if scfg.Initial <= 0 {
			scfg.Initial = 100
		}
		if scfg.MaxTrackedKeys <= 0 {
			scfg.MaxTrackedKeys = 1024
		}
		if scfg.Clock == nil {
			scfg.Clock = time.Now
		}
		core.sampler = &samplerState{
			cfg:         scfg,
			windowStart: scfg.Clock(),
			buckets:     make(map[string]*sampleBucket, 64),
		}
	}

	onErr := core.invokeOnError
	onDrop := core.invokeOnDrop

	if cfg.File != nil {
		fcfg := *cfg.File
		if fcfg.MaxRecordBytes <= 0 {
			fcfg.MaxRecordBytes = cfg.MaxRecordBytes
		}
		origFileErr := fcfg.OnError
		fcfg.OnError = func(op string, err error) {
			if origFileErr != nil {
				origFileErr(op, err)
			}
			onErr(op, err)
		}
		fsink, err := OpenRotatingFile(fcfg)
		if err != nil {
			return nil, err
		}
		core.fileSink = fsink

		if cfg.Writer != nil {
			core.primarySink = newManagedSink(cfg.Writer, cfg.OwnWriter, cfg.MaxRecordBytes, cfg.Async, onErr, onDrop)
			core.secondarySink = newManagedSink(fsink, true, cfg.MaxRecordBytes, cfg.Async, onErr, onDrop)
		} else {
			core.primarySink = newManagedSink(fsink, true, cfg.MaxRecordBytes, cfg.Async, onErr, onDrop)
		}
	} else {
		w := cfg.Writer
		if w == nil {
			w = os.Stderr
		}
		core.primarySink = newManagedSink(w, cfg.OwnWriter, cfg.MaxRecordBytes, cfg.Async, onErr, onDrop)
	}

	if len(cfg.StaticAttrs) > 0 {
		core.staticRaw = make([]slog.Attr, len(cfg.StaticAttrs))
		copy(core.staticRaw, cfg.StaticAttrs)
		core.staticSanitized = core.sanitizeSliceAtBind(nil, core.staticRaw)
		core.staticGen = redactor.Generation()
	}

	core.formatterPool.New = func() any {
		pf := &pooledFormatter{}
		pf.buf.Grow(512)
		hOpts := &slog.HandlerOptions{
			Level:       slog.Level(-1000), // level check already performed by Handler.Enabled
			AddSource:   cfg.AddSource,
			ReplaceAttr: cfg.ReplaceAttr,
		}
		pf.jsonHandler = slog.NewJSONHandler(&pf.buf, hOpts)
		pf.textHandler = slog.NewTextHandler(&pf.buf, hOpts)
		return pf
	}

	return &Handler{
		core:   core,
		isRoot: true,
	}, nil
}

func (c *loggerCore) invokeOnError(op string, err error) {
	if c.cfg.OnError == nil || err == nil {
		return
	}
	gid := currentGoroutineID()
	if c.hookActiveCount.Load() > 0 && c.hookGoroutineID.Load() == gid {
		return
	}
	c.hookActiveCount.Add(1)
	c.hookGoroutineID.Store(gid)
	defer func() {
		c.hookGoroutineID.Store(0)
		c.hookActiveCount.Add(-1)
		_ = recover()
	}()
	c.cfg.OnError(op, err)
}

func (c *loggerCore) invokeOnDrop(evt DropEvent) {
	if c.cfg.OnDrop == nil {
		return
	}
	gid := currentGoroutineID()
	if c.hookActiveCount.Load() > 0 && c.hookGoroutineID.Load() == gid {
		return
	}
	c.hookActiveCount.Add(1)
	c.hookGoroutineID.Store(gid)
	defer func() {
		c.hookGoroutineID.Store(0)
		c.hookActiveCount.Add(-1)
		_ = recover()
	}()
	c.cfg.OnDrop(evt)
}

func (c *loggerCore) redactionErrHook(path string, err error) {
	c.redactionErrors.Add(1)
	c.invokeOnError("redact:"+path, err)
}

func (c *loggerCore) sanitizeSliceAtBind(groups []string, attrs []slog.Attr) []slog.Attr {
	if len(attrs) == 0 {
		return nil
	}
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		if sa, keep := c.redactor.SanitizeAttr(groups, a, c.redactionErrHook); keep {
			if sa.Key == "" && sa.Value.Kind() == slog.KindGroup {
				out = append(out, sa.Value.Group()...)
			} else {
				out = append(out, sa)
			}
		}
	}
	return out
}

// scrubBoundAttrs scrubs any attribute that is already sensitive at bind time so raw
// secrets are never retained in memory, marking it alreadyRedacted=true so it will not
// be double-masked, while preserving non-sensitive attributes (alreadyRedacted=false)
// so a later Redactor.UpdatePolicy can tighten redaction on previously bound values.
func (c *loggerCore) scrubBoundAttrs(groups []string, attrs []slog.Attr) ([]boundAttr, []slog.Attr) {
	if len(attrs) == 0 {
		return nil, nil
	}
	p := c.redactor.policy.Load()
	bound := make([]boundAttr, 0, len(attrs))
	sanitized := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		val, failed := p.resolveValue(a.Value, joinPath(groups, a.Key), c.redactionErrHook)
		if a.Key == "" && val.Kind() == slog.KindGroup {
			subBound, subSan := c.scrubBoundAttrs(groups, val.Group())
			bound = append(bound, subBound...)
			sanitized = append(sanitized, subSan...)
			continue
		}
		if a.Key == "" && val.Equal(slog.Value{}) {
			continue
		}
		path := joinPath(groups, a.Key)
		if rule, matched := p.matchRule(path, a.Key); matched {
			if rule.Action == RedactRemove {
				continue
			}
			redVal := p.applyRule(path, val, failed, rule, c.redactionErrHook)
			sa := slog.Attr{Key: a.Key, Value: redVal}
			bound = append(bound, boundAttr{attr: sa, alreadyRedacted: true})
			sanitized = append(sanitized, sa)
			continue
		}
		if failed {
			sa := slog.Attr{Key: a.Key, Value: val}
			bound = append(bound, boundAttr{attr: sa, alreadyRedacted: true})
			sanitized = append(sanitized, sa)
			continue
		}
		if val.Kind() == slog.KindGroup {
			_, subSan := c.scrubBoundAttrs(appendGroup(groups, a.Key), val.Group())
			if len(subSan) > 0 {
				sa := slog.Attr{Key: a.Key, Value: slog.GroupValue(subSan...)}
				bound = append(bound, boundAttr{attr: sa, alreadyRedacted: false})
				sanitized = append(sanitized, sa)
			}
			continue
		}
		cleanLeaf := p.sanitizeLeafValue(groups, a.Key, path, val, 0, c.redactionErrHook)
		sa := slog.Attr{Key: a.Key, Value: cleanLeaf}
		bound = append(bound, boundAttr{attr: sa, alreadyRedacted: false})
		sanitized = append(sanitized, sa)
	}
	return bound, sanitized
}

func (c *loggerCore) reSanitizeBoundAttrs(groups []string, bound []boundAttr) []slog.Attr {
	out := make([]slog.Attr, 0, len(bound))
	for _, ba := range bound {
		if ba.alreadyRedacted {
			out = append(out, ba.attr)
			continue
		}
		if sa, keep := c.redactor.SanitizeAttr(groups, ba.attr, c.redactionErrHook); keep {
			if sa.Key == "" && sa.Value.Kind() == slog.KindGroup {
				out = append(out, sa.Value.Group()...)
			} else {
				out = append(out, sa)
			}
		}
	}
	return out
}

// Enabled reports whether the handler is enabled for the given level.
// Note that a canceled ctx does not disable logging.
func (h *Handler) Enabled(_ context.Context, level slog.Level) bool {
	if h == nil || h.core == nil {
		return false
	}
	if h.core.closed.Load() || h.derivedOff.Load() {
		return false
	}
	threshold := h.core.level.Level()
	if h.level != nil {
		threshold = h.level.Level()
	}
	return level >= threshold
}

type groupFrame struct {
	name       string
	groupsPath []string
	attrs      []slog.Attr
}

// Handle processes r synchronously through redaction, context correlation extraction,
// and formatting, then delivers the immutable frame to the configured sink(s).
// Cancellation of ctx never cancels Handle; lifecycle deadlines apply only to Flush and Close.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	if h == nil || h.core == nil {
		return nil
	}
	c := h.core

	// Guard against recursive self-logging from inside OnError or OnDrop callbacks.
	if c.hookActiveCount.Load() > 0 && c.hookGoroutineID.Load() == currentGoroutineID() {
		c.droppedRecursive.Add(1)
		return nil
	}

	if c.closed.Load() || h.derivedOff.Load() {
		c.primarySink.recordDrop(DropReasonClosed, 0, 0)
		return ErrLoggerClosed
	}

	if !h.Enabled(ctx, r.Level) {
		return nil
	}

	// Evaluate window sampling if configured.
	var suppressedCount uint64
	if c.sampler != nil {
		allow, sup := c.sampler.decide(r.Level, r.Message)
		if !allow {
			c.droppedSampled.Add(1)
			c.invokeOnDrop(DropEvent{Reason: DropReasonSampled})
			return nil
		}
		suppressedCount = sup
	}

	curGen := c.redactor.Generation()

	pf := c.formatterPool.Get().(*pooledFormatter)
	pf.buf.Reset()
	frames := pf.frames[:0]
	var rootSlice []slog.Attr
	if cap(pf.frames) > 0 {
		rootSlice = pf.frames[:1][0].attrs[:0]
	} else {
		rootSlice = make([]slog.Attr, 0, 12)
	}
	frames = append(frames, groupFrame{
		name:       "",
		groupsPath: nil,
		attrs:      rootSlice,
	})

	// 1. Static attributes at root level.
	if len(c.staticRaw) > 0 {
		c.staticMu.Lock()
		if c.staticGen != curGen {
			c.staticSanitized = c.sanitizeSliceAtBind(nil, c.staticRaw)
			c.staticGen = curGen
		}
		staticAttrs := c.staticSanitized
		c.staticMu.Unlock()
		frames[0].attrs = append(frames[0].attrs, staticAttrs...)
	}

	// 2. Opt-in context correlation metadata at root level (never retaining ctx).
	if c.cfg.ExtractContext && ctx != nil {
		for _, ca := range DefaultContextExtractor(ctx) {
			if sa, keep := c.redactor.SanitizeAttr(nil, ca, c.redactionErrHook); keep {
				frames[0].attrs = append(frames[0].attrs, sa)
			}
		}
	}
	if len(c.cfg.ContextExtractors) > 0 && ctx != nil {
		for _, ext := range c.cfg.ContextExtractors {
			if ext == nil {
				continue
			}
			for _, ca := range safeRunContextExtractor(ext, ctx, c.invokeOnError) {
				if sa, keep := c.redactor.SanitizeAttr(nil, ca, c.redactionErrHook); keep {
					frames[0].attrs = append(frames[0].attrs, sa)
				}
			}
		}
	}

	// 3. Walk bound WithGroup / WithAttrs steps.
	for i := range h.steps {
		step := &h.steps[i]
		if step.group != "" {
			var childSlice []slog.Attr
			idx := len(frames)
			if cap(frames) > idx {
				childSlice = frames[:idx+1][idx].attrs[:0]
			}
			frames = append(frames, groupFrame{
				name:       step.group,
				groupsPath: step.groupsPath,
				attrs:      childSlice,
			})
			continue
		}
		if len(step.boundAttrs) > 0 {
			top := &frames[len(frames)-1]
			if step.sanitizedGen == curGen {
				top.attrs = append(top.attrs, step.sanitizedAttrs...)
			} else {
				reSanitized := c.reSanitizeBoundAttrs(top.groupsPath, step.boundAttrs)
				top.attrs = append(top.attrs, reSanitized...)
			}
		}
	}

	// 4. Sanitize per-record attributes inside the innermost active group frame.
	inner := &frames[len(frames)-1]
	r.Attrs(func(a slog.Attr) bool {
		if sa, keep := c.redactor.SanitizeAttr(inner.groupsPath, a, c.redactionErrHook); keep {
			if sa.Key == "" && sa.Value.Kind() == slog.KindGroup {
				inner.attrs = append(inner.attrs, sa.Value.Group()...)
			} else {
				inner.attrs = append(inner.attrs, sa)
			}
		}
		return true
	})

	if suppressedCount > 0 && c.sampler != nil && c.sampler.cfg.EmitSuppressedAttr {
		frames[0].attrs = append(frames[0].attrs, slog.Uint64("_suppressed_count", suppressedCount))
	}

	// 5. Fold non-empty child group frames from innermost down to root frame[0].
	for i := len(frames) - 1; i >= 1; i-- {
		f := frames[i]
		if len(f.attrs) == 0 {
			continue
		}
		attrs := f.attrs
		if c.cfg.DedupeAttributes {
			attrs = dedupeAttrs(attrs)
		}
		// Copy into an immutable group slice so reusing pf.frames never aliases slog.GroupValue.
		groupAttrs := make([]slog.Attr, len(attrs))
		copy(groupAttrs, attrs)
		frames[i-1].attrs = append(frames[i-1].attrs, slog.Attr{
			Key:   f.name,
			Value: slog.GroupValue(groupAttrs...),
		})
	}

	rootAttrs := frames[0].attrs
	if c.cfg.DedupeAttributes {
		rootAttrs = dedupeAttrs(rootAttrs)
	}
	if c.cfg.PreventKeyCollisions {
		rootAttrs = resolveReservedKeyCollisions(rootAttrs, c.cfg.CollisionPrefix, c.cfg.AddSource && r.PC != 0)
	}

	cleanMsg := c.redactor.ScrubMessage(r.Message)
	cleanRec := slog.NewRecord(r.Time, r.Level, cleanMsg, r.PC)
	cleanRec.AddAttrs(rootAttrs...)

	// 6. Capture in diagnostic RingBuffer if enabled (already redacted!).
	if c.ring != nil {
		attrMap := make(map[string]any, len(rootAttrs))
		for _, a := range rootAttrs {
			attrMap[a.Key] = attrValueToAny(a.Value)
		}
		c.ring.append(CapturedEntry{
			Time:    r.Time,
			Level:   FormatLevel(r.Level),
			Message: cleanMsg,
			Attrs:   attrMap,
		})
	}

	// Retain frame capacity for next pooled use while clearing Attr references.
	for i := range frames {
		clear(frames[i].attrs)
		frames[i].attrs = frames[i].attrs[:0]
	}
	pf.frames = frames[:0]

	// 7. Format into pooled buffer using detached context.Background() so a canceled
	// log-call ctx never aborts formatting.

	var fmtErr error
	if c.cfg.Format == FormatText {
		fmtErr = pf.textHandler.Handle(context.Background(), cleanRec)
	} else {
		fmtErr = pf.jsonHandler.Handle(context.Background(), cleanRec)
	}
	if fmtErr != nil {
		c.encodingErrors.Add(1)
		c.invokeOnError("encode", fmtErr)
		pf.buf.Reset()
		writeFallbackFrame(&pf.buf, c.cfg.Format, r.Time, r.Level, cleanMsg)
	}

	rawBytes := pf.buf.Bytes()
	if c.cfg.MaxRecordBytes > 0 && int64(len(rawBytes)) > c.cfg.MaxRecordBytes {
		if c.cfg.TruncateOversize {
			origLen := len(rawBytes)
			pf.buf.Reset()
			writeTruncatedFrame(&pf.buf, c.cfg.Format, r.Time, r.Level, cleanMsg, origLen, int(c.cfg.MaxRecordBytes))
			rawBytes = pf.buf.Bytes()
		}
	}

	// Submit frame to sink(s).
	var submitErr error
	if c.primarySink.asyncCfg.Enabled || c.secondarySink != nil {
		// Make an immutable copy before returning pooled buffer so pooled memory is never aliased.
		ownedFrame := make([]byte, len(rawBytes))
		copy(ownedFrame, rawBytes)
		c.formatterPool.Put(pf)

		err1 := c.primarySink.submit(ownedFrame, true)
		var err2 error
		if c.secondarySink != nil {
			err2 = c.secondarySink.submit(ownedFrame, true)
		}
		submitErr = errors.Join(err1, err2)
	} else {
		submitErr = c.primarySink.submit(rawBytes, false)
		c.formatterPool.Put(pf)
	}

	return submitErr
}

func safeRunContextExtractor(ext ContextExtractor, ctx context.Context, onErr func(op string, err error)) (attrs []slog.Attr) {
	defer func() {
		if rec := recover(); rec != nil {
			attrs = nil
			if onErr != nil {
				onErr("context_extractor", fmt.Errorf("logger: ContextExtractor panicked: %v", rec))
			}
		}
	}()
	return ext(ctx)
}

func dedupeAttrs(attrs []slog.Attr) []slog.Attr {
	if len(attrs) <= 1 {
		return attrs
	}
	seen := make(map[string]int, len(attrs))
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		if a.Value.Kind() == slog.KindGroup {
			a.Value = slog.GroupValue(dedupeAttrs(a.Value.Group())...)
		}
		if a.Key == "" {
			out = append(out, a)
			continue
		}
		if idx, exists := seen[a.Key]; exists {
			out[idx] = a
		} else {
			seen[a.Key] = len(out)
			out = append(out, a)
		}
	}
	return out
}

func resolveReservedKeyCollisions(attrs []slog.Attr, prefix string, hasSource bool) []slog.Attr {
	for i := range attrs {
		k := attrs[i].Key
		if k == slog.TimeKey || k == slog.LevelKey || k == slog.MessageKey || (hasSource && k == slog.SourceKey) {
			attrs[i].Key = prefix + k
		}
	}
	return attrs
}

func writeFallbackFrame(buf *bytes.Buffer, format OutputFormat, t time.Time, lvl slog.Level, msg string) {
	if format == FormatText {
		if !t.IsZero() {
			buf.WriteString("time=")
			buf.WriteString(t.UTC().Format(time.RFC3339Nano))
			buf.WriteByte(' ')
		}
		buf.WriteString("level=")
		buf.WriteString(lvl.String())
		buf.WriteString(" msg=")
		buf.WriteString(strconv.Quote(msg))
		buf.WriteString(" _encoding_fallback=true\n")
		return
	}
	obj := map[string]any{
		"level":              lvl.String(),
		"msg":                msg,
		"_encoding_fallback": true,
	}
	if !t.IsZero() {
		obj["time"] = t.UTC().Format(time.RFC3339Nano)
	}
	b, _ := json.Marshal(obj)
	buf.Write(b)
	buf.WriteByte('\n')
}

func writeTruncatedFrame(buf *bytes.Buffer, format OutputFormat, t time.Time, lvl slog.Level, msg string, origBytes, maxBytes int) {
	maxMsg := 64
	if maxBytes > 160 && maxBytes-120 < maxMsg {
		maxMsg = maxBytes - 120
	}
	if len(msg) > maxMsg {
		msg = msg[:maxMsg] + "..."
	}
	if format == FormatText {
		if !t.IsZero() {
			buf.WriteString("time=")
			buf.WriteString(t.UTC().Format(time.RFC3339Nano))
			buf.WriteByte(' ')
		}
		fmt.Fprintf(buf, "level=%s msg=%q _truncated=true _original_bytes=%d\n", lvl.String(), msg, origBytes)
		return
	}
	obj := map[string]any{
		"level":           lvl.String(),
		"msg":             msg,
		"_truncated":      true,
		"_original_bytes": origBytes,
	}
	if !t.IsZero() {
		obj["time"] = t.UTC().Format(time.RFC3339Nano)
	}
	b, _ := json.Marshal(obj)
	buf.Write(b)
	buf.WriteByte('\n')
}

func (h *Handler) currentGroupsPath() []string {
	var path []string
	for _, s := range h.steps {
		if s.group != "" {
			path = append(path, s.group)
		}
	}
	return path
}

// WithAttrs returns a new derived *Handler with attrs prebound at the current group scope.
// Prebound attributes are immediately scrubbed against the current redaction policy and
// re-evaluated if Redactor.UpdatePolicy is subsequently called.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if h == nil || len(attrs) == 0 {
		return h
	}
	groups := h.currentGroupsPath()
	gen := h.core.redactor.Generation()
	bound, sanitized := h.core.scrubBoundAttrs(groups, attrs)
	if len(bound) == 0 {
		return h
	}

	nextSteps := make([]boundStep, len(h.steps)+1)
	copy(nextSteps, h.steps)
	nextSteps[len(h.steps)] = boundStep{
		boundAttrs:     bound,
		sanitizedAttrs: sanitized,
		sanitizedGen:   gen,
	}
	return &Handler{
		core:   h.core,
		steps:  nextSteps,
		level:  h.level,
		isRoot: false,
	}
}

// WithGroup returns a new derived *Handler that opens a named group for subsequent
// attributes. As required by log/slog, an empty group name is a no-op and a group
// with no subsequent non-empty attributes is omitted from output.
func (h *Handler) WithGroup(name string) slog.Handler {
	if h == nil || name == "" {
		return h
	}
	nextPath := appendGroup(h.currentGroupsPath(), name)
	nextSteps := make([]boundStep, len(h.steps)+1)
	copy(nextSteps, h.steps)
	nextSteps[len(h.steps)] = boundStep{
		group:      name,
		groupsPath: nextPath,
	}
	return &Handler{
		core:   h.core,
		steps:  nextSteps,
		level:  h.level,
		isRoot: false,
	}
}

// Flush flushes all queued and buffered records up to the current acceptance watermark.
func (h *Handler) Flush(ctx context.Context) error {
	if h == nil || h.core == nil {
		return nil
	}
	err1 := h.core.primarySink.Flush(ctx)
	var err2 error
	if h.core.secondarySink != nil {
		err2 = h.core.secondarySink.Flush(ctx)
	}
	return errors.Join(err1, err2)
}

// Close flushes and closes the handler. If h is a derived handler (created via
// WithAttrs or WithGroup), Close flushes pending records and deactivates only the
// derived handler without closing the shared parent sink.
func (h *Handler) Close(ctx context.Context) error {
	if h == nil || h.core == nil {
		return nil
	}
	if !h.isRoot {
		h.derivedOff.Store(true)
		return h.Flush(ctx)
	}
	h.core.closed.Store(true)
	err1 := h.core.primarySink.Close(ctx)
	var err2 error
	if h.core.secondarySink != nil {
		err2 = h.core.secondarySink.Close(ctx)
	}
	return errors.Join(err1, err2)
}

// Slog returns the standard *slog.Logger backed by l's Handler.
func (l *Logger) Slog() *slog.Logger {
	if l == nil {
		return slog.Default()
	}
	return l.slogLogger
}

// Handler returns l's underlying *Handler.
func (l *Logger) Handler() *Handler {
	if l == nil {
		return nil
	}
	return l.handler
}

// Redactor returns l's active *Redactor so policies can be inspected or dynamically updated.
func (l *Logger) Redactor() *Redactor {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return nil
	}
	return l.handler.core.redactor
}

// IsOwner reports whether l owns the underlying sink lifecycle. Derived loggers
// returned by With, WithAttrs, WithGroup, or WithLevel return false.
func (l *Logger) IsOwner() bool {
	return l != nil && l.isOwner
}

// With returns a derived child Logger with the given key-value pairs or slog.Attrs bound.
// Closing the derived Logger will not close the parent's shared sink.
func (l *Logger) With(args ...any) *Logger {
	if l == nil {
		return nil
	}
	attrs := argsToAttrs(args)
	if len(attrs) == 0 {
		return &Logger{
			slogLogger: l.slogLogger,
			handler:    l.handler,
			isOwner:    false,
		}
	}
	childHandler := l.handler.WithAttrs(attrs).(*Handler)
	return &Logger{
		slogLogger: slog.New(childHandler),
		handler:    childHandler,
		isOwner:    false,
	}
}

// WithAttrs returns a derived child Logger with attrs bound.
func (l *Logger) WithAttrs(attrs ...slog.Attr) *Logger {
	if l == nil {
		return nil
	}
	if len(attrs) == 0 {
		return &Logger{
			slogLogger: l.slogLogger,
			handler:    l.handler,
			isOwner:    false,
		}
	}
	childHandler := l.handler.WithAttrs(attrs).(*Handler)
	return &Logger{
		slogLogger: slog.New(childHandler),
		handler:    childHandler,
		isOwner:    false,
	}
}

// WithGroup returns a derived child Logger that opens a named attribute group.
func (l *Logger) WithGroup(name string) *Logger {
	if l == nil {
		return nil
	}
	if name == "" {
		return &Logger{
			slogLogger: l.slogLogger,
			handler:    l.handler,
			isOwner:    false,
		}
	}
	childHandler := l.handler.WithGroup(name).(*Handler)
	return &Logger{
		slogLogger: slog.New(childHandler),
		handler:    childHandler,
		isOwner:    false,
	}
}

// WithLevel returns a derived child Logger with its own minimum level threshold
// while sharing the parent's redaction policies and sink.
func (l *Logger) WithLevel(level slog.Leveler) *Logger {
	if l == nil {
		return nil
	}
	stepsCopy := make([]boundStep, len(l.handler.steps))
	copy(stepsCopy, l.handler.steps)
	childHandler := &Handler{
		core:   l.handler.core,
		steps:  stepsCopy,
		level:  level,
		isRoot: false,
	}
	return &Logger{
		slogLogger: slog.New(childHandler),
		handler:    childHandler,
		isOwner:    false,
	}
}

func argsToAttrs(args []any) []slog.Attr {
	var attrs []slog.Attr
	for len(args) > 0 {
		switch x := args[0].(type) {
		case string:
			if len(args) == 1 {
				attrs = append(attrs, slog.String("!BADKEY", x))
				args = nil
			} else {
				attrs = append(attrs, slog.Any(x, args[1]))
				args = args[2:]
			}
		case slog.Attr:
			attrs = append(attrs, x)
			args = args[1:]
		default:
			attrs = append(attrs, slog.Any("!BADKEY", x))
			args = args[1:]
		}
	}
	return attrs
}

// Enabled reports whether l is enabled for level.
func (l *Logger) Enabled(ctx context.Context, level slog.Level) bool {
	if l == nil || l.handler == nil {
		return false
	}
	return l.handler.Enabled(ctx, level)
}

// Log emits a structured log record at level with caller source tracking.
func (l *Logger) Log(ctx context.Context, level slog.Level, msg string, args ...any) {
	l.logDepth(ctx, level, msg, args...)
}

// LogAttrs emits a structured log record with typed slog.Attr values at level.
func (l *Logger) LogAttrs(ctx context.Context, level slog.Level, msg string, attrs ...slog.Attr) {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return
	}
	c := l.handler.core
	if c.hookActiveCount.Load() > 0 && c.hookGoroutineID.Load() == currentGoroutineID() {
		c.droppedRecursive.Add(1)
		return
	}
	if c.closed.Load() || l.handler.derivedOff.Load() {
		c.primarySink.recordDrop(DropReasonClosed, 0, 0)
		return
	}
	if !l.handler.Enabled(ctx, level) {
		return
	}
	var pcs [1]uintptr
	if c.cfg.AddSource {
		runtime.Callers(2, pcs[:])
	}
	r := slog.NewRecord(time.Now(), level, msg, pcs[0])
	r.AddAttrs(attrs...)
	_ = l.handler.Handle(ctx, r)
}

func (l *Logger) logDepth(ctx context.Context, level slog.Level, msg string, args ...any) {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return
	}
	c := l.handler.core
	if c.hookActiveCount.Load() > 0 && c.hookGoroutineID.Load() == currentGoroutineID() {
		c.droppedRecursive.Add(1)
		return
	}
	if c.closed.Load() || l.handler.derivedOff.Load() {
		c.primarySink.recordDrop(DropReasonClosed, 0, 0)
		return
	}
	if !l.handler.Enabled(ctx, level) {
		return
	}
	var pcs [1]uintptr
	if c.cfg.AddSource {
		runtime.Callers(3, pcs[:])
	}
	r := slog.NewRecord(time.Now(), level, msg, pcs[0])
	r.Add(args...)
	_ = l.handler.Handle(ctx, r)
}

// Trace logs at LevelTrace.
func (l *Logger) Trace(msg string, args ...any) {
	l.logDepth(context.Background(), LevelTrace, msg, args...)
}

// TraceContext logs at LevelTrace with context.
func (l *Logger) TraceContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelTrace, msg, args...)
}

// Debug logs at LevelDebug.
func (l *Logger) Debug(msg string, args ...any) {
	l.logDepth(context.Background(), LevelDebug, msg, args...)
}

// DebugContext logs at LevelDebug with context.
func (l *Logger) DebugContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelDebug, msg, args...)
}

// Info logs at LevelInfo.
func (l *Logger) Info(msg string, args ...any) {
	l.logDepth(context.Background(), LevelInfo, msg, args...)
}

// InfoContext logs at LevelInfo with context.
func (l *Logger) InfoContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelInfo, msg, args...)
}

// Notice logs at LevelNotice.
func (l *Logger) Notice(msg string, args ...any) {
	l.logDepth(context.Background(), LevelNotice, msg, args...)
}

// NoticeContext logs at LevelNotice with context.
func (l *Logger) NoticeContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelNotice, msg, args...)
}

// Warn logs at LevelWarn.
func (l *Logger) Warn(msg string, args ...any) {
	l.logDepth(context.Background(), LevelWarn, msg, args...)
}

// WarnContext logs at LevelWarn with context.
func (l *Logger) WarnContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelWarn, msg, args...)
}

// Error logs at LevelError.
func (l *Logger) Error(msg string, args ...any) {
	l.logDepth(context.Background(), LevelError, msg, args...)
}

// ErrorContext logs at LevelError with context.
func (l *Logger) ErrorContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelError, msg, args...)
}

// Critical logs at LevelCritical (without terminating the process or panicking).
func (l *Logger) Critical(msg string, args ...any) {
	l.logDepth(context.Background(), LevelCritical, msg, args...)
}

// CriticalContext logs at LevelCritical with context (without terminating the process or panicking).
func (l *Logger) CriticalContext(ctx context.Context, msg string, args ...any) {
	l.logDepth(ctx, LevelCritical, msg, args...)
}

// Flush drains all records accepted before Flush was called and flushes buffers
// to the underlying sink(s), respecting ctx's deadline.
func (l *Logger) Flush(ctx context.Context) error {
	if l == nil || l.handler == nil {
		return nil
	}
	return l.handler.Flush(ctx)
}

// Close flushes and closes owned resources if l is the root owning Logger.
// If l is a derived child Logger (created via With, WithAttrs, WithGroup, or WithLevel),
// Close flushes pending records and deactivates only the derived handle without
// invalidating the parent Logger or sibling derived loggers.
func (l *Logger) Close(ctx context.Context) error {
	if l == nil || l.handler == nil {
		return nil
	}
	if !l.isOwner {
		l.handler.derivedOff.Store(true)
		return l.handler.Flush(ctx)
	}
	return l.handler.Close(ctx)
}

// Shutdown is an alias for Close(ctx) for lifecycle consistency across RawGo modules.
func (l *Logger) Shutdown(ctx context.Context) error {
	return l.Close(ctx)
}

// Rotate triggers an immediate rotation if the Logger manages a RotatingFileSink.
func (l *Logger) Rotate() error {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return nil
	}
	if l.handler.core.fileSink != nil {
		if err := l.Flush(context.Background()); err != nil {
			return err
		}
		return l.handler.core.fileSink.Rotate()
	}
	return nil
}

// Reopen flushes buffered records and reopens the active log file descriptor
// (for external logrotate / SIGHUP signal handling).
func (l *Logger) Reopen(ctx context.Context) error {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return nil
	}
	err1 := l.handler.core.primarySink.Reopen(ctx)
	var err2 error
	if l.handler.core.secondarySink != nil {
		err2 = l.handler.core.secondarySink.Reopen(ctx)
	}
	return errors.Join(err1, err2)
}

// RecentEntries returns up to limit recent redacted log entries if RingCapacity > 0.
func (l *Logger) RecentEntries(limit int) []CapturedEntry {
	if l == nil || l.handler == nil || l.handler.core == nil || l.handler.core.ring == nil {
		return nil
	}
	return l.handler.core.ring.Recent(limit)
}

// Health returns the current SinkHealth of the Logger.
func (l *Logger) Health() SinkHealth {
	return l.Stats().Health
}

// Stats returns a comprehensive point-in-time snapshot of all logger, queue,
// redaction, and file rotation counters and watermarks.
func (l *Logger) Stats() StatsSnapshot {
	if l == nil || l.handler == nil || l.handler.core == nil {
		return StatsSnapshot{Health: HealthClosed}
	}
	c := l.handler.core
	p := c.primarySink
	health, lastErr, lastTime := p.healthStatus()

	snap := StatsSnapshot{
		AcceptedSeq:          p.acceptedSeq.Load(),
		WrittenSeq:           p.writtenSeq.Load(),
		FlushedSeq:           p.flushedSeq.Load(),
		SyncedSeq:            p.syncedSeq.Load(),
		SupportsSync:         p.supportsSync,
		AcceptedRecords:      p.acceptedRecords.Load(),
		WrittenRecords:       p.writtenRecords.Load(),
		WrittenBytes:         p.writtenBytes.Load(),
		FlushedRecords:       p.flushedRecords.Load(),
		SyncedRecords:        p.syncedRecords.Load(),
		QueuedRecords:        p.queuedRecordsAtomic.Load(),
		QueuedBytes:          p.queuedBytesAtomic.Load(),
		DroppedRecords:       p.droppedRecords.Load() + c.droppedSampled.Load() + c.droppedRecursive.Load(),
		DroppedBytes:         p.droppedBytes.Load(),
		DroppedQueueFull:     p.droppedQueueFull.Load(),
		DroppedEvictedOldest: p.droppedEvictedOldest.Load(),
		DroppedRejected:      p.droppedRejected.Load(),
		DroppedSampled:       c.droppedSampled.Load(),
		DroppedClosed:        p.droppedClosed.Load(),
		DroppedOversize:      p.droppedOversize.Load(),
		DroppedRecursive:     c.droppedRecursive.Load(),
		WriteErrors:          p.writeErrors.Load(),
		ShortWrites:          p.shortWrites.Load(),
		EncodingErrors:       c.encodingErrors.Load(),
		RedactionErrors:      c.redactionErrors.Load(),
		FlushErrors:          p.flushErrors.Load(),
		SyncErrors:           p.syncErrors.Load(),
		Health:               health,
		LastError:            lastErr,
		LastErrorTime:        lastTime,
	}

	if c.fileSink != nil {
		fstats := c.fileSink.Stats()
		snap.Rotations = fstats.Rotations
		snap.RotationErrors = fstats.RotationErrors + fstats.CompressionError + fstats.DeleteErrors
		snap.CompressedFiles = fstats.CompressedFiles
		snap.DeletedBackups = fstats.DeletedBackups
		if fstats.SyncedRecords > snap.SyncedRecords {
			snap.SyncedRecords = fstats.SyncedRecords
		}
		if fstats.SyncErrors > snap.SyncErrors {
			snap.SyncErrors = fstats.SyncErrors
		}
		if snap.RotationErrors > 0 && snap.Health == HealthOK {
			snap.Health = HealthDegraded
		}
	}

	return snap
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	// Stack begins with "goroutine <id> ["
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	s := buf[len(prefix):n]
	var id uint64
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < '0' || ch > '9' {
			break
		}
		id = id*10 + uint64(ch-'0')
	}
	return id
}
