package colors

import (
	"io"
	"sync"
)

// Renderer binds a pre-resolved output Profile and a local semantic Theme.
//
// Concurrency Guarantees:
// Renderer is immutable after construction. Its string-formatting methods
// (Render, RenderTrusted, Sprint, Sprintf, RenderSpans, Status) are safe for
// concurrent use by multiple goroutines without synchronization. Its io.Writer
// output methods (Fprint, Fprintf, Fprintln, WriteSpans) are safe for concurrent
// use only if the caller-supplied io.Writer is itself concurrency-safe (such as
// a *SyncWriter).
type Renderer struct {
	profile Profile
	theme   Theme
}

// NewRenderer constructs an immutable Renderer for the given pre-resolved Profile
// using DefaultTheme().
func NewRenderer(profile Profile) *Renderer {
	return &Renderer{
		profile: profile,
		theme:   DefaultTheme(),
	}
}

// NewRendererFromConfig resolves cfg into an immutable Profile once and returns
// a Renderer bound to that Profile.
func NewRendererFromConfig(cfg ProfileConfig) *Renderer {
	return NewRenderer(ResolveProfile(cfg))
}

// Profile returns the Renderer's resolved Profile.
func (r *Renderer) Profile() Profile {
	if r == nil {
		return PlainProfile()
	}
	return r.profile
}

// Theme returns the Renderer's local semantic Theme.
func (r *Renderer) Theme() Theme {
	if r == nil {
		return PlainTheme()
	}
	return r.theme
}

// WithTheme returns a new Renderer sharing r's Profile and using theme t.
func (r *Renderer) WithTheme(t Theme) *Renderer {
	p := r.Profile()
	return &Renderer{
		profile: p,
		theme:   t,
	}
}

// Render styles and concatenates literal string segments under r's Profile.
// Untrusted text is sanitized automatically and literal '%' signs are preserved.
func (r *Renderer) Render(s Style, strs ...string) string {
	return s.RenderWith(r.Profile(), strs...)
}

// RenderTrusted styles a caller-verified Trusted sequence under r's Profile.
func (r *Renderer) RenderTrusted(s Style, t Trusted) string {
	return s.RenderTrustedWith(r.Profile(), t)
}

// Sprint renders items under Style s using r's Profile.
func (r *Renderer) Sprint(s Style, a ...any) string {
	return s.SprintWith(r.Profile(), a...)
}

// Sprintf formats and styles items under Style s using r's Profile.
func (r *Renderer) Sprintf(s Style, format string, a ...any) string {
	return s.SprintfWith(r.Profile(), format, a...)
}

// RenderSpans renders adjacent or nested Spans using r's Profile.
func (r *Renderer) RenderSpans(spans ...Span) string {
	return RenderSpansWith(r.Profile(), spans...)
}

// Fprint renders items under Style s using r's Profile and writes the complete
// record to w. It propagates write errors and returns io.ErrShortWrite if w
// writes fewer bytes than requested without returning an error.
func (r *Renderer) Fprint(w io.Writer, s Style, a ...any) (int, error) {
	out := r.Sprint(s, a...)
	return writeFullString(w, out)
}

// Fprintln renders items under Style s using r's Profile, appends a trailing
// newline (after closing any active SGR state so background colors never bleed),
// and writes the complete record to w.
func (r *Renderer) Fprintln(w io.Writer, s Style, a ...any) (int, error) {
	out := r.Sprint(s, a...) + "\n"
	return writeFullString(w, out)
}

// Fprintf formats and styles under Style s using r's Profile and writes the
// complete record to w.
func (r *Renderer) Fprintf(w io.Writer, s Style, format string, a ...any) (int, error) {
	out := r.Sprintf(s, format, a...)
	return writeFullString(w, out)
}

// WriteSpans renders spans under r's Profile and writes the complete record to w.
func (r *Renderer) WriteSpans(w io.Writer, spans ...Span) (int, error) {
	out := r.RenderSpans(spans...)
	return writeFullString(w, out)
}

func writeFullString(w io.Writer, s string) (int, error) {
	if w == nil {
		return 0, io.ErrShortWrite
	}
	if s == "" {
		return 0, nil
	}
	n, err := io.WriteString(w, s)
	if err != nil {
		return n, err
	}
	if n < len(s) {
		return n, io.ErrShortWrite
	}
	return n, nil
}

// Writer wraps a caller-owned io.Writer with a resolved Profile and a default Style.
//
// Ownership and Partial Write Semantics:
//   - Writer never closes or flushes the underlying io.Writer.
//   - Each complete Write/Print/Println/Printf call leaves terminal styling in the
//     reset state ("\x1b[0m").
//   - If the underlying io.Writer fails partway through a write (returning an error
//     or a short byte count), the trailing reset sequence may not reach the destination;
//     Writer reports the exact bytes written and error (or io.ErrShortWrite) without
//     attempting unrequested recovery writes on a failing stream.
//
// Concurrency:
// Writer is not synchronized for concurrent writes across goroutines; wrap it with
// NewSyncWriter when multiple goroutines share a destination.
type Writer struct {
	dst      io.Writer
	renderer *Renderer
	base     Style
}

// NewWriter constructs a Writer targeting dst with the given Profile and base Style.
func NewWriter(dst io.Writer, profile Profile, base Style) *Writer {
	return &Writer{
		dst:      dst,
		renderer: NewRenderer(profile),
		base:     base,
	}
}

// Profile returns w's resolved Profile.
func (w *Writer) Profile() Profile {
	if w == nil || w.renderer == nil {
		return PlainProfile()
	}
	return w.renderer.Profile()
}

// Renderer returns w's bound *Renderer.
func (w *Writer) Renderer() *Renderer {
	if w == nil || w.renderer == nil {
		return NewRenderer(PlainProfile())
	}
	return w.renderer
}

// Write sanitizes and renders p using w's base Style and Profile, writing the
// resulting bytes to the underlying io.Writer.
// On success it returns len(p), nil in accordance with io.Writer.
func (w *Writer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	rendered := w.base.RenderWith(w.Profile(), string(p))
	if rendered == "" {
		return len(p), nil
	}
	n, err := writeFullString(w.dst, rendered)
	if err != nil {
		if n > len(p) {
			n = len(p)
		}
		return n, err
	}
	return len(p), nil
}

// WriteString sanitizes and renders s using w's base Style and Profile.
func (w *Writer) WriteString(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	rendered := w.base.RenderWith(w.Profile(), s)
	if rendered == "" {
		return len(s), nil
	}
	n, err := writeFullString(w.dst, rendered)
	if err != nil {
		if n > len(s) {
			n = len(s)
		}
		return n, err
	}
	return len(s), nil
}

// Print renders items under Style s (inheriting w's base Style) and writes to dst.
func (w *Writer) Print(s Style, a ...any) (int, error) {
	eff := w.base.Merge(s)
	return w.renderer.Fprint(w.dst, eff, a...)
}

// Println renders items under Style s (inheriting w's base Style) followed by '\n'.
func (w *Writer) Println(s Style, a ...any) (int, error) {
	eff := w.base.Merge(s)
	return w.renderer.Fprintln(w.dst, eff, a...)
}

// Printf formats and renders under Style s (inheriting w's base Style) and writes to dst.
func (w *Writer) Printf(s Style, format string, a ...any) (int, error) {
	eff := w.base.Merge(s)
	return w.renderer.Fprintf(w.dst, eff, format, a...)
}

// WriteSpans renders spans under w's Profile and writes the complete record to dst.
func (w *Writer) WriteSpans(spans ...Span) (int, error) {
	return w.renderer.WriteSpans(w.dst, spans...)
}

// SyncWriter wraps a *Writer with a mutex so concurrent goroutines can emit
// styled records without interleaving escape sequences.
//
// Record Boundary and Coordination Limits:
//   - Each call to Write, WriteString, Print, Println, Printf, or WriteSpans is
//     serialized as one atomic record.
//   - SyncWriter coordinates only goroutines writing through the same *SyncWriter
//     instance; it cannot prevent interleaving if other code writes directly to
//     the underlying io.Writer or OS file descriptor.
type SyncWriter struct {
	mu sync.Mutex
	w  *Writer
}

// NewSyncWriter constructs a concurrency-safe SyncWriter wrapping dst with profile and base Style.
func NewSyncWriter(dst io.Writer, profile Profile, base Style) *SyncWriter {
	return &SyncWriter{
		w: NewWriter(dst, profile, base),
	}
}

// Profile returns the underlying Writer's Profile.
func (sw *SyncWriter) Profile() Profile {
	return sw.w.Profile()
}

// Write renders and writes p as a single synchronized record.
func (sw *SyncWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}

// WriteString renders and writes s as a single synchronized record.
func (sw *SyncWriter) WriteString(s string) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.WriteString(s)
}

// Print renders and writes items under Style s as a single synchronized record.
func (sw *SyncWriter) Print(s Style, a ...any) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Print(s, a...)
}

// Println renders and writes items under Style s with a trailing newline as a single synchronized record.
func (sw *SyncWriter) Println(s Style, a ...any) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Println(s, a...)
}

// Printf formats, renders, and writes under Style s as a single synchronized record.
func (sw *SyncWriter) Printf(s Style, format string, a ...any) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Printf(s, format, a...)
}

// WriteSpans renders and writes spans as a single synchronized record.
func (sw *SyncWriter) WriteSpans(spans ...Span) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.WriteSpans(spans...)
}
