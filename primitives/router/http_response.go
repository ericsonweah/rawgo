package router

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// StatusCoder may be implemented by application errors passed back from ErrorHandlerFunc
// to indicate an HTTP status code when the default ErrorHandler is used.
type StatusCoder interface {
	StatusCode() int
}

// ErrorHandlerFunc is an expressive HTTP handler signature that returns an error
// instead of requiring manual error response boilerplate at every return site.
//
// Business functions remain ordinary Go functions; AdaptError / HandleErr bridges them
// into standard net/http.HandlerFunc values without forcing a mandatory JSON envelope.
type ErrorHandlerFunc func(w http.ResponseWriter, r *http.Request) error

// HTTPErrorHandler handles non-nil errors returned by an ErrorHandlerFunc.
// committed reports whether response headers, body bytes, Flush(), or Hijack() have
// already occurred on w. Implementations MUST NOT call w.WriteHeader or write an error
// payload when committed is true.
type HTTPErrorHandler func(w http.ResponseWriter, r *http.Request, err error, committed bool)

// PanicRecoveryFunc handles panics recovered during HTTP dispatch when panic recovery is enabled.
// committed reports whether response headers, body bytes, Flush(), or Hijack() have
// already occurred on w. Implementations MUST NOT write HTTP error headers when committed is true.
type PanicRecoveryFunc func(w http.ResponseWriter, r *http.Request, recovered any, committed bool)

// RouteOutcome classifies the final dispatch outcome of an HTTP request for low-cardinality observability.
type RouteOutcome string

const (
	OutcomeMatched          RouteOutcome = "matched"
	OutcomeNotFound         RouteOutcome = "not_found"
	OutcomeMethodNotAllowed RouteOutcome = "method_not_allowed"
	OutcomeOptions          RouteOutcome = "options"
	OutcomeRedirected       RouteOutcome = "redirected"
	OutcomeBadRequest       RouteOutcome = "bad_request"
	OutcomeFallback         RouteOutcome = "fallback"
	OutcomePanicked         RouteOutcome = "panicked"
)

// RouteEvent contains low-cardinality, PII-free telemetry emitted to Options.Observer
// at the completion of an HTTP request.
//
// By design, RouteEvent exposes RouteID, RouteName, and MatchedPattern (e.g. "/users/:id")
// and NEVER includes raw URLs, query strings, headers, bearer tokens, or extracted parameter values.
type RouteEvent struct {
	Method         string
	RouteID        string
	RouteName      string
	MatchedPattern string
	Status         int
	BytesWritten   int64
	Duration       time.Duration
	Outcome        RouteOutcome
	Committed      bool
	Hijacked       bool
}

// ResponseCommitted reports whether w (or any wrapped tracker in its Unwrap chain)
// has already committed status headers, body bytes, a stream flush, or a connection hijack.
func ResponseCommitted(w http.ResponseWriter) bool {
	for curr := w; curr != nil; {
		if ct, ok := curr.(commitmentInspector); ok {
			return ct.isCommitted()
		}
		u, ok := curr.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		curr = u.Unwrap()
	}
	return false
}

type commitmentInspector interface {
	isCommitted() bool
}

type trackerCore struct {
	w           http.ResponseWriter
	flusher     http.Flusher
	hijacker    http.Hijacker
	readerFrom  io.ReaderFrom
	status      int
	wroteHeader bool
	flushed     bool
	hijacked    bool
	bytes       int64
	mask        uint8
}

func (c *trackerCore) reset(w http.ResponseWriter, f http.Flusher, h http.Hijacker, rf io.ReaderFrom, mask uint8) {
	c.w = w
	c.flusher = f
	c.hijacker = h
	c.readerFrom = rf
	c.status = http.StatusOK
	c.wroteHeader = false
	c.flushed = false
	c.hijacked = false
	c.bytes = 0
	c.mask = mask
}

func (c *trackerCore) clearRefs() {
	c.w = nil
	c.flusher = nil
	c.hijacker = nil
	c.readerFrom = nil
}

func (c *trackerCore) Header() http.Header {
	return c.w.Header()
}

func (c *trackerCore) WriteHeader(code int) {
	if c.hijacked || c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true
	c.w.WriteHeader(code)
}

func (c *trackerCore) Write(p []byte) (int, error) {
	if !c.wroteHeader {
		c.status = http.StatusOK
		c.wroteHeader = true
	}
	n, err := c.w.Write(p)
	c.bytes += int64(n)
	return n, err
}

func (c *trackerCore) Unwrap() http.ResponseWriter {
	return c.w
}

func (c *trackerCore) isCommitted() bool {
	return c.wroteHeader || c.flushed || c.hijacked || c.bytes > 0
}

func (c *trackerCore) doFlush() {
	c.flushed = true
	if !c.wroteHeader {
		c.wroteHeader = true
	}
	c.flusher.Flush()
}

func (c *trackerCore) doHijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := c.hijacker.Hijack()
	if err == nil {
		c.hijacked = true
		if !c.wroteHeader {
			c.status = http.StatusSwitchingProtocols
		}
	}
	return conn, rw, err
}

func (c *trackerCore) doReadFrom(src io.Reader) (int64, error) {
	if !c.wroteHeader {
		c.status = http.StatusOK
		c.wroteHeader = true
	}
	n, err := c.readerFrom.ReadFrom(src)
	c.bytes += n
	return n, err
}

// Capability bitmask:
// bit 0 (1): http.Flusher
// bit 1 (2): http.Hijacker
// bit 2 (4): io.ReaderFrom
//
// Eight concrete pointer types preserve the exact dynamic interface set of the
// underlying ResponseWriter without ever advertising an unsupported capability.

type rwTracker0 struct{ trackerCore }
type rwTracker1 struct{ trackerCore } // Flusher
type rwTracker2 struct{ trackerCore } // Hijacker
type rwTracker3 struct{ trackerCore } // Flusher + Hijacker
type rwTracker4 struct{ trackerCore } // ReaderFrom
type rwTracker5 struct{ trackerCore } // Flusher + ReaderFrom
type rwTracker6 struct{ trackerCore } // Hijacker + ReaderFrom
type rwTracker7 struct{ trackerCore } // Flusher + Hijacker + ReaderFrom

func (t *rwTracker1) Flush() { t.doFlush() }

func (t *rwTracker2) Hijack() (net.Conn, *bufio.ReadWriter, error) { return t.doHijack() }

func (t *rwTracker3) Flush()                                       { t.doFlush() }
func (t *rwTracker3) Hijack() (net.Conn, *bufio.ReadWriter, error) { return t.doHijack() }

func (t *rwTracker4) ReadFrom(r io.Reader) (int64, error) { return t.doReadFrom(r) }

func (t *rwTracker5) Flush()                              { t.doFlush() }
func (t *rwTracker5) ReadFrom(r io.Reader) (int64, error) { return t.doReadFrom(r) }

func (t *rwTracker6) Hijack() (net.Conn, *bufio.ReadWriter, error) { return t.doHijack() }
func (t *rwTracker6) ReadFrom(r io.Reader) (int64, error)          { return t.doReadFrom(r) }

func (t *rwTracker7) Flush()                                       { t.doFlush() }
func (t *rwTracker7) Hijack() (net.Conn, *bufio.ReadWriter, error) { return t.doHijack() }
func (t *rwTracker7) ReadFrom(r io.Reader) (int64, error)          { return t.doReadFrom(r) }

type trackedWriter interface {
	http.ResponseWriter
	core() *trackerCore
}

func (t *rwTracker0) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker1) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker2) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker3) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker4) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker5) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker6) core() *trackerCore { return &t.trackerCore }
func (t *rwTracker7) core() *trackerCore { return &t.trackerCore }

var trackerPools = [8]sync.Pool{
	0: {New: func() any { return new(rwTracker0) }},
	1: {New: func() any { return new(rwTracker1) }},
	2: {New: func() any { return new(rwTracker2) }},
	3: {New: func() any { return new(rwTracker3) }},
	4: {New: func() any { return new(rwTracker4) }},
	5: {New: func() any { return new(rwTracker5) }},
	6: {New: func() any { return new(rwTracker6) }},
	7: {New: func() any { return new(rwTracker7) }},
}

func acquireResponseTracker(w http.ResponseWriter) (trackedWriter, *trackerCore) {
	f, hasF := w.(http.Flusher)
	h, hasH := w.(http.Hijacker)
	rf, hasRF := w.(io.ReaderFrom)

	var mask uint8
	if hasF {
		mask |= 1
	}
	if hasH {
		mask |= 2
	}
	if hasRF {
		mask |= 4
	}

	tw := trackerPools[mask].Get().(trackedWriter)
	c := tw.core()
	c.reset(w, f, h, rf, mask)
	return tw, c
}

func releaseResponseTracker(tw trackedWriter, c *trackerCore, panicked bool) {
	if tw == nil || c == nil || panicked || c.hijacked {
		// Never pool trackers from hijacked sockets or panicked executions.
		return
	}
	mask := c.mask
	c.clearRefs()
	trackerPools[mask].Put(tw)
}

func invokeObserverSafely(obs func(RouteEvent), ev RouteEvent) {
	if obs == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	obs(ev)
}
