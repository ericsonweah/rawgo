package journal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// Bounded Segment File Handle Pool (ReadAt Concurrency & Ref-Counted Eviction)
// ============================================================================

type pooledSegmentHandle struct {
	segID    uint64
	file     *os.File
	refs     int32
	lastUsed uint64
	evicted  bool
}

type segmentHandlePool struct {
	mu       sync.Mutex
	maxFiles int
	clock    uint64
	handles  map[uint64]*pooledSegmentHandle
}

func newSegmentHandlePool(maxFiles int) *segmentHandlePool {
	if maxFiles <= 0 {
		maxFiles = DefaultMaxOpenSegmentFiles
	}
	return &segmentHandlePool{
		maxFiles: maxFiles,
		handles:  make(map[uint64]*pooledSegmentHandle, maxFiles),
	}
}

func (p *segmentHandlePool) acquire(segID uint64, path string) (*pooledSegmentHandle, error) {
	p.mu.Lock()
	if h, ok := p.handles[segID]; ok && !h.evicted {
		h.refs++
		p.clock++
		h.lastUsed = p.clock
		p.mu.Unlock()
		return h, nil
	}
	p.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if existing, ok := p.handles[segID]; ok && !existing.evicted {
		existing.refs++
		p.clock++
		existing.lastUsed = p.clock
		p.mu.Unlock()
		_ = f.Close()
		return existing, nil
	}

	// Evict least-recently-used unreferenced handle if at capacity.
	if len(p.handles) >= p.maxFiles {
		var victimID uint64
		var victim *pooledSegmentHandle
		for id, cand := range p.handles {
			if cand.refs == 0 {
				if victim == nil || cand.lastUsed < victim.lastUsed {
					victimID = id
					victim = cand
				}
			}
		}
		if victim != nil {
			victim.evicted = true
			delete(p.handles, victimID)
			_ = victim.file.Close()
		}
	}

	p.clock++
	h := &pooledSegmentHandle{
		segID:    segID,
		file:     f,
		refs:     1,
		lastUsed: p.clock,
	}
	p.handles[segID] = h
	p.mu.Unlock()
	return h, nil
}

func (p *segmentHandlePool) release(h *pooledSegmentHandle) {
	if h == nil {
		return
	}
	p.mu.Lock()
	h.refs--
	shouldClose := h.evicted && h.refs <= 0
	p.mu.Unlock()
	if shouldClose {
		_ = h.file.Close()
	}
}

func (p *segmentHandlePool) evict(segID uint64) {
	p.mu.Lock()
	h, ok := p.handles[segID]
	if !ok {
		p.mu.Unlock()
		return
	}
	h.evicted = true
	delete(p.handles, segID)
	shouldClose := h.refs <= 0
	p.mu.Unlock()
	if shouldClose {
		_ = h.file.Close()
	}
}

func (p *segmentHandlePool) closeAll() error {
	p.mu.Lock()
	toClose := make([]*os.File, 0, len(p.handles))
	for id, h := range p.handles {
		h.evicted = true
		delete(p.handles, id)
		toClose = append(toClose, h.file)
	}
	p.mu.Unlock()

	var firstErr error
	for _, f := range toClose {
		if err := f.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ============================================================================
// Active Reader Pinning (Protects Active Readers/Followers During Retention)
// ============================================================================

func (j *Journal) pinReader(floorSeq uint64) uint64 {
	j.pinMu.Lock()
	j.nextPinID++
	id := j.nextPinID
	j.readerPins[id] = floorSeq
	j.pinMu.Unlock()
	return id
}

func (j *Journal) updateReaderPin(pinID uint64, floorSeq uint64) {
	if pinID == 0 {
		return
	}
	j.pinMu.Lock()
	if _, ok := j.readerPins[pinID]; ok {
		j.readerPins[pinID] = floorSeq
	}
	j.pinMu.Unlock()
}

func (j *Journal) unpinReader(pinID uint64) {
	if pinID == 0 {
		return
	}
	j.pinMu.Lock()
	delete(j.readerPins, pinID)
	j.pinMu.Unlock()
}

func (j *Journal) minPinnedReaderSeq() (uint64, bool) {
	j.pinMu.Lock()
	defer j.pinMu.Unlock()
	if len(j.readerPins) == 0 {
		return 0, false
	}
	var minSeq uint64
	first := true
	for _, seq := range j.readerPins {
		if seq == 0 {
			seq = 1
		}
		if first || seq < minSeq {
			minSeq = seq
			first = false
		}
	}
	return minSeq, !first
}

// ============================================================================
// Internal Record Lookup & Frame Reading
// ============================================================================

type locatedRecord struct {
	segID   uint64
	entry   indexEntry
	durable bool
}

func (j *Journal) upperReadableSeqLocked(opts ReadOptions) uint64 {
	upper := j.visibleSeq
	if opts.IncludeUnsynced && j.acceptedSeq > upper {
		upper = j.acceptedSeq
	}
	return upper
}

func (j *Journal) locateRecordLocked(seq uint64, upperSeq uint64) (locatedRecord, error) {
	if seq == 0 {
		return locatedRecord{}, fmt.Errorf("%w: sequence number cannot be 0", ErrInvalidArgument)
	}
	if j.firstSeq == 0 || upperSeq == 0 {
		return locatedRecord{}, ErrRecordNotFound
	}
	if seq < j.firstSeq {
		return locatedRecord{}, ErrCursorTruncated
	}
	if seq > upperSeq {
		return locatedRecord{}, ErrRecordNotFound
	}

	// Binary search j.segments for the segment containing seq.
	lo, hi := 0, len(j.segments)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		seg := j.segments[mid]
		if seg.recordCount == 0 {
			hi = mid - 1
			continue
		}
		if seq < seg.baseSeq {
			hi = mid - 1
		} else if seq > seg.lastSeq {
			lo = mid + 1
		} else {
			idx := int(seq - seg.baseSeq)
			if idx >= 0 && idx < len(seg.index) && seg.index[idx].seq == seq {
				return locatedRecord{
					segID:   seg.id,
					entry:   seg.index[idx],
					durable: seq <= j.durableSeq,
				}, nil
			}
			// Fallback binary search within seg.index.
			i := sort.Search(len(seg.index), func(k int) bool {
				return seg.index[k].seq >= seq
			})
			if i < len(seg.index) && seg.index[i].seq == seq {
				return locatedRecord{
					segID:   seg.id,
					entry:   seg.index[i],
					durable: seq <= j.durableSeq,
				}, nil
			}
			break
		}
	}
	return locatedRecord{}, ErrRecordNotFound
}

func (j *Journal) readLocatedRecord(loc locatedRecord) (Record, error) {
	segPath := j.segmentFilePath(loc.segID)
	h, err := j.handlePool.acquire(loc.segID, segPath)
	if err != nil {
		return Record{}, fmt.Errorf("journal: open segment %d for read: %w", loc.segID, err)
	}
	defer j.handlePool.release(h)

	if loc.entry.length < FrameHeaderSize+FrameTrailerSize {
		j.statsCorruptionErrors.Add(1)
		return Record{}, &CorruptionError{
			SegmentID: loc.segID,
			Offset:    loc.entry.offset,
			Seq:       loc.entry.seq,
			Reason:    fmt.Sprintf("invalid indexed frame length %d", loc.entry.length),
			Err:       ErrCorruptJournal,
		}
	}

	rawFrame := make([]byte, loc.entry.length)
	if _, err := h.file.ReadAt(rawFrame, loc.entry.offset); err != nil {
		j.statsCorruptionErrors.Add(1)
		return Record{}, &CorruptionError{
			SegmentID: loc.segID,
			Offset:    loc.entry.offset,
			Seq:       loc.entry.seq,
			Reason:    "failed to read indexed frame bytes: " + err.Error(),
			Err:       ErrCorruptJournal,
		}
	}

	hdr, _, hdrErr := parseAndValidateFrameHeader(rawFrame[:FrameHeaderSize], loc.segID, loc.entry.offset, j.limits())
	if hdrErr != nil {
		j.statsCorruptionErrors.Add(1)
		return Record{}, hdrErr
	}
	rec, decErr := decodeRecordFromFrame(rawFrame[:FrameHeaderSize], hdr, rawFrame[FrameHeaderSize:], loc.segID, loc.entry.offset, j.opts.MaxHeaderCount, loc.durable)
	if decErr != nil {
		j.statsCorruptionErrors.Add(1)
		return Record{}, decErr
	}
	j.statsRecordsRead.Add(1)
	return rec, nil
}

// ============================================================================
// Point Lookup, Ordered Range Reads & Replay API
// ============================================================================

// Get retrieves a single Record by its sequence number.
// If seq precedes FirstSeq due to retention, Get returns ErrCursorTruncated (which wraps ErrCursorOutOfRange).
// If seq does not exist or exceeds VisibleSeq, Get returns ErrRecordNotFound.
func (j *Journal) Get(ctx context.Context, seq uint64) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if j.closed.Load() {
		return Record{}, ErrJournalClosed
	}

	j.mu.RLock()
	if j.closed.Load() {
		j.mu.RUnlock()
		return Record{}, ErrJournalClosed
	}
	loc, err := j.locateRecordLocked(seq, j.visibleSeq)
	j.mu.RUnlock()
	if err != nil {
		return Record{}, err
	}
	return j.readLocatedRecord(loc)
}

// ReadRange reads up to limit ordered records starting at fromSeq (or FirstSeq when fromSeq <= 1).
// If earlier records were removed by retention (fromSeq > 0 && fromSeq < FirstSeq), ReadWindow.Truncated
// is set to true with GapFromSeq..GapToSeq populated, and reading begins at FirstSeq.
func (j *Journal) ReadRange(ctx context.Context, fromSeq uint64, limit int) (ReadWindow, error) {
	return j.ReadRangeWithOptions(ctx, fromSeq, limit, ReadOptions{})
}

// ReadRangeWithOptions reads up to limit ordered records starting at fromSeq using custom ReadOptions.
func (j *Journal) ReadRangeWithOptions(ctx context.Context, fromSeq uint64, limit int, opts ReadOptions) (ReadWindow, error) {
	if err := ctx.Err(); err != nil {
		return ReadWindow{}, err
	}
	if limit <= 0 {
		return ReadWindow{}, fmt.Errorf("%w: ReadRange limit must be > 0 (got %d)", ErrInvalidArgument, limit)
	}
	if j.closed.Load() {
		return ReadWindow{}, ErrJournalClosed
	}

	j.mu.RLock()
	if j.closed.Load() {
		j.mu.RUnlock()
		return ReadWindow{}, ErrJournalClosed
	}
	firstSeq := j.firstSeq
	visibleSeq := j.visibleSeq
	durableSeq := j.durableSeq
	upperSeq := j.upperReadableSeqLocked(opts)
	j.mu.RUnlock()

	if fromSeq == 0 {
		fromSeq = 1
	}
	win := ReadWindow{
		FromSeq:    fromSeq,
		FirstSeq:   firstSeq,
		VisibleSeq: visibleSeq,
		DurableSeq: durableSeq,
	}

	if firstSeq == 0 || upperSeq == 0 {
		if j.minRetainedSeq > 1 && fromSeq < j.minRetainedSeq {
			if opts.FailOnTruncatedCursor {
				return win, ErrCursorTruncated
			}
			win.Truncated = true
			win.GapFromSeq = fromSeq
			win.GapToSeq = j.minRetainedSeq - 1
		} else if fromSeq > 1 {
			win.FutureCursor = true
		}
		return win, nil
	}

	startSeq := fromSeq
	if startSeq < firstSeq {
		if opts.FailOnTruncatedCursor {
			return win, ErrCursorTruncated
		}
		win.Truncated = true
		win.GapFromSeq = startSeq
		win.GapToSeq = firstSeq - 1
		startSeq = firstSeq
	}
	if startSeq > upperSeq {
		win.FutureCursor = true
		return win, nil
	}

	pinID := j.pinReader(startSeq)
	defer j.unpinReader(pinID)

	records := make([]Record, 0, minInt(limit, int(upperSeq-startSeq+1)))
	for seq := startSeq; seq <= upperSeq && len(records) < limit; seq++ {
		if err := ctx.Err(); err != nil {
			return win, err
		}
		j.mu.RLock()
		loc, err := j.locateRecordLocked(seq, upperSeq)
		j.mu.RUnlock()
		if err != nil {
			if errors.Is(err, ErrCursorTruncated) {
				if opts.FailOnTruncatedCursor {
					return win, err
				}
				continue
			}
			return win, err
		}
		rec, err := j.readLocatedRecord(loc)
		if err != nil {
			return win, err
		}
		if opts.FilterKind != "" && rec.Kind != opts.FilterKind {
			continue
		}
		records = append(records, rec)
		win.LastSeq = rec.Seq
		j.updateReaderPin(pinID, rec.Seq)
	}
	win.Records = records
	return win, nil
}

// Replay streams ordered records starting from fromSeq (or FirstSeq when fromSeq <= 1) into fn
// until reaching VisibleSeq, ctx cancellation, or a non-nil error returned by fn.
//
// No internal Journal locks are held while invoking fn, so fn may safely call Journal methods
// such as SaveCheckpoint, Append, Stats, or Watermarks without deadlocking.
func (j *Journal) Replay(ctx context.Context, fromSeq uint64, fn func(Record) error) (ReplaySummary, error) {
	return j.ReplayWithOptions(ctx, fromSeq, ReadOptions{}, fn)
}

// ReplayWithOptions streams ordered records starting from fromSeq using custom ReadOptions.
func (j *Journal) ReplayWithOptions(ctx context.Context, fromSeq uint64, opts ReadOptions, fn func(Record) error) (ReplaySummary, error) {
	if fn == nil {
		return ReplaySummary{}, fmt.Errorf("%w: Replay callback fn cannot be nil", ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return ReplaySummary{}, err
	}
	if j.closed.Load() {
		return ReplaySummary{}, ErrJournalClosed
	}

	j.mu.RLock()
	if j.closed.Load() {
		j.mu.RUnlock()
		return ReplaySummary{}, ErrJournalClosed
	}
	firstSeq := j.firstSeq
	visibleSeq := j.visibleSeq
	durableSeq := j.durableSeq
	upperSeq := j.upperReadableSeqLocked(opts)
	j.mu.RUnlock()

	if fromSeq == 0 {
		fromSeq = 1
	}
	summary := ReplaySummary{
		FromSeq:    fromSeq,
		FirstSeq:   firstSeq,
		VisibleSeq: visibleSeq,
		DurableSeq: durableSeq,
	}

	if firstSeq == 0 || upperSeq == 0 {
		if j.minRetainedSeq > 1 && fromSeq < j.minRetainedSeq {
			if opts.FailOnTruncatedCursor {
				return summary, ErrCursorTruncated
			}
			summary.Truncated = true
			summary.GapFromSeq = fromSeq
			summary.GapToSeq = j.minRetainedSeq - 1
		} else if fromSeq > 1 {
			summary.FutureCursor = true
		}
		return summary, nil
	}

	startSeq := fromSeq
	if startSeq < firstSeq {
		if opts.FailOnTruncatedCursor {
			return summary, ErrCursorTruncated
		}
		summary.Truncated = true
		summary.GapFromSeq = startSeq
		summary.GapToSeq = firstSeq - 1
		startSeq = firstSeq
	}
	if startSeq > upperSeq {
		summary.FutureCursor = true
		return summary, nil
	}

	pinID := j.pinReader(startSeq)
	defer j.unpinReader(pinID)

	for seq := startSeq; seq <= upperSeq; seq++ {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		j.mu.RLock()
		if j.closed.Load() {
			j.mu.RUnlock()
			return summary, ErrJournalClosed
		}
		loc, err := j.locateRecordLocked(seq, upperSeq)
		j.mu.RUnlock()
		if err != nil {
			return summary, err
		}

		rec, err := j.readLocatedRecord(loc)
		if err != nil {
			return summary, err
		}
		j.updateReaderPin(pinID, seq)

		if opts.FilterKind != "" && rec.Kind != opts.FilterKind {
			continue
		}

		if summary.FirstReplayedSeq == 0 {
			summary.FirstReplayedSeq = rec.Seq
		}
		summary.LastReplayedSeq = rec.Seq
		summary.RecordsReplayed++
		summary.BytesReplayed += int64(len(rec.Payload))

		if err := fn(rec); err != nil {
			return summary, err
		}
	}

	return summary, nil
}

// ============================================================================
// Stateful Cursor Reader & Native io.ReadCloser Payload Streaming
// ============================================================================

// Reader provides stateful, cursor-based sequential reading and native io.ReadCloser
// payload streaming while pinning the reader's current sequence against retention removal.
//
// Callers must call Close() when finished with the Reader to release its retention pin.
type Reader struct {
	j          *Journal
	opts       ReadOptions
	mu         sync.Mutex
	cursor     uint64
	pinID      uint64
	truncated  bool
	gapFromSeq uint64
	gapToSeq   uint64
	closed     atomic.Bool
}

// OpenReader opens a pinned sequential Reader positioned at fromSeq (or FirstSeq when fromSeq <= 1).
func (j *Journal) OpenReader(fromSeq uint64, opts ...ReadOptions) (*Reader, error) {
	if j.closed.Load() {
		return nil, ErrJournalClosed
	}
	var ro ReadOptions
	if len(opts) > 0 {
		ro = opts[0]
	}
	if fromSeq == 0 {
		fromSeq = 1
	}

	j.mu.RLock()
	firstSeq := j.firstSeq
	minRetained := j.minRetainedSeq
	j.mu.RUnlock()

	var (
		truncated bool
		gapFrom   uint64
		gapTo     uint64
		startSeq  = fromSeq
	)
	if firstSeq > 0 && fromSeq < firstSeq {
		if ro.FailOnTruncatedCursor {
			return nil, ErrCursorTruncated
		}
		truncated = true
		gapFrom = fromSeq
		gapTo = firstSeq - 1
		startSeq = firstSeq
	} else if firstSeq == 0 && minRetained > 1 && fromSeq < minRetained {
		if ro.FailOnTruncatedCursor {
			return nil, ErrCursorTruncated
		}
		truncated = true
		gapFrom = fromSeq
		gapTo = minRetained - 1
		startSeq = minRetained
	}

	pinID := j.pinReader(startSeq)
	return &Reader{
		j:          j,
		opts:       ro,
		cursor:     startSeq,
		pinID:      pinID,
		truncated:  truncated,
		gapFromSeq: gapFrom,
		gapToSeq:   gapTo,
	}, nil
}

// Cursor returns the sequence number that will be read by the next call to Next or OpenPayloadReader.
func (r *Reader) Cursor() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cursor
}

// TruncatedGap reports whether the Reader's initial or sought cursor preceded FirstSeq due to retention.
func (r *Reader) TruncatedGap() (gapFrom, gapTo uint64, truncated bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gapFromSeq, r.gapToSeq, r.truncated
}

// Seek repositions the Reader cursor to seq and updates its active retention pin.
func (r *Reader) Seek(seq uint64) error {
	if r.closed.Load() || r.j.closed.Load() {
		return ErrJournalClosed
	}
	if seq == 0 {
		seq = 1
	}
	r.j.mu.RLock()
	firstSeq := r.j.firstSeq
	r.j.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if firstSeq > 0 && seq < firstSeq {
		if r.opts.FailOnTruncatedCursor {
			return ErrCursorTruncated
		}
		r.truncated = true
		r.gapFromSeq = seq
		r.gapToSeq = firstSeq - 1
		r.cursor = firstSeq
	} else {
		r.truncated = false
		r.gapFromSeq = 0
		r.gapToSeq = 0
		r.cursor = seq
	}
	r.j.updateReaderPin(r.pinID, r.cursor)
	return nil
}

// Next reads the record at the current cursor and advances the cursor by 1.
// When no more visible records are currently available, Next returns io.EOF.
func (r *Reader) Next(ctx context.Context) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if r.closed.Load() || r.j.closed.Load() {
		return Record{}, ErrJournalClosed
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return Record{}, err
		}
		r.j.mu.RLock()
		if r.j.closed.Load() {
			r.j.mu.RUnlock()
			return Record{}, ErrJournalClosed
		}
		upperSeq := r.j.upperReadableSeqLocked(r.opts)
		firstSeq := r.j.firstSeq
		if firstSeq == 0 || upperSeq == 0 || r.cursor > upperSeq {
			r.j.mu.RUnlock()
			return Record{}, io.EOF
		}
		if r.cursor < firstSeq {
			if r.opts.FailOnTruncatedCursor {
				r.j.mu.RUnlock()
				return Record{}, ErrCursorTruncated
			}
			r.truncated = true
			r.gapFromSeq = r.cursor
			r.gapToSeq = firstSeq - 1
			r.cursor = firstSeq
		}
		loc, err := r.j.locateRecordLocked(r.cursor, upperSeq)
		r.j.mu.RUnlock()
		if err != nil {
			return Record{}, err
		}

		rec, err := r.j.readLocatedRecord(loc)
		if err != nil {
			return Record{}, err
		}
		r.cursor++
		r.j.updateReaderPin(r.pinID, r.cursor)

		if r.opts.FilterKind != "" && rec.Kind != r.opts.FilterKind {
			continue
		}
		return rec, nil
	}
}

// OpenPayloadReader validates the record at the current cursor, advances the cursor, and returns
// its RecordMeta along with a standard-library compatible io.ReadCloser that streams the record's
// payload directly from the underlying segment file handle.
func (r *Reader) OpenPayloadReader(ctx context.Context) (RecordMeta, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return RecordMeta{}, nil, err
	}
	if r.closed.Load() || r.j.closed.Load() {
		return RecordMeta{}, nil, ErrJournalClosed
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return RecordMeta{}, nil, err
		}
		r.j.mu.RLock()
		if r.j.closed.Load() {
			r.j.mu.RUnlock()
			return RecordMeta{}, nil, ErrJournalClosed
		}
		upperSeq := r.j.upperReadableSeqLocked(r.opts)
		firstSeq := r.j.firstSeq
		if firstSeq == 0 || upperSeq == 0 || r.cursor > upperSeq {
			r.j.mu.RUnlock()
			return RecordMeta{}, nil, io.EOF
		}
		if r.cursor < firstSeq {
			if r.opts.FailOnTruncatedCursor {
				r.j.mu.RUnlock()
				return RecordMeta{}, nil, ErrCursorTruncated
			}
			r.truncated = true
			r.gapFromSeq = r.cursor
			r.gapToSeq = firstSeq - 1
			r.cursor = firstSeq
		}
		loc, err := r.j.locateRecordLocked(r.cursor, upperSeq)
		r.j.mu.RUnlock()
		if err != nil {
			return RecordMeta{}, nil, err
		}

		segPath := r.j.segmentFilePath(loc.segID)
		h, err := r.j.handlePool.acquire(loc.segID, segPath)
		if err != nil {
			return RecordMeta{}, nil, fmt.Errorf("journal: open segment %d for payload stream: %w", loc.segID, err)
		}

		rawFrame := make([]byte, loc.entry.length)
		if _, err := h.file.ReadAt(rawFrame, loc.entry.offset); err != nil {
			r.j.handlePool.release(h)
			r.j.statsCorruptionErrors.Add(1)
			return RecordMeta{}, nil, &CorruptionError{
				SegmentID: loc.segID,
				Offset:    loc.entry.offset,
				Seq:       loc.entry.seq,
				Reason:    "failed to read frame for payload stream: " + err.Error(),
				Err:       ErrCorruptJournal,
			}
		}

		hdr, _, hdrErr := parseAndValidateFrameHeader(rawFrame[:FrameHeaderSize], loc.segID, loc.entry.offset, r.j.limits())
		if hdrErr != nil {
			r.j.handlePool.release(h)
			r.j.statsCorruptionErrors.Add(1)
			return RecordMeta{}, nil, hdrErr
		}
		rec, decErr := decodeRecordFromFrame(rawFrame[:FrameHeaderSize], hdr, rawFrame[FrameHeaderSize:], loc.segID, loc.entry.offset, r.j.opts.MaxHeaderCount, loc.durable)
		if decErr != nil {
			r.j.handlePool.release(h)
			r.j.statsCorruptionErrors.Add(1)
			return RecordMeta{}, nil, decErr
		}

		r.cursor++
		r.j.updateReaderPin(r.pinID, r.cursor)

		if r.opts.FilterKind != "" && rec.Kind != r.opts.FilterKind {
			r.j.handlePool.release(h)
			continue
		}

		r.j.statsRecordsRead.Add(1)
		payloadOffset := loc.entry.offset + FrameHeaderSize + int64(hdr.kindLen) + int64(hdr.keyLen) + int64(hdr.headersLen)
		secReader := io.NewSectionReader(h.file, payloadOffset, int64(hdr.payloadLen))
		rc := &payloadSectionReadCloser{
			SectionReader: secReader,
			pool:          r.j.handlePool,
			handle:        h,
		}
		return rec.Meta(), rc, nil
	}
}

// Close releases the Reader's retention pin.
func (r *Reader) Close() error {
	if r.closed.Swap(true) {
		return nil
	}
	r.j.unpinReader(r.pinID)
	return nil
}

type payloadSectionReadCloser struct {
	*io.SectionReader
	pool   *segmentHandlePool
	handle *pooledSegmentHandle
	closed atomic.Bool
}

func (p *payloadSectionReadCloser) Close() error {
	if p.closed.Swap(true) {
		return nil
	}
	p.pool.release(p.handle)
	return nil
}

// ============================================================================
// Live Follower Subscription (Tail / Stream Following Without Busy Loops)
// ============================================================================

// Follower tails the journal from a starting sequence number, waking automatically whenever
// new records become visible without busy-polling.
//
// Callers must call Close() when finished to release the follower subscription and retention pin.
type Follower struct {
	j        *Journal
	id       uint64
	pinID    uint64
	opts     ReadOptions
	mu       sync.Mutex
	cursor   uint64
	wakeCh   chan struct{}
	closedCh chan struct{}
	closed   atomic.Bool
}

// Follow creates a live Follower starting at fromSeq (or FirstSeq when fromSeq <= 1).
func (j *Journal) Follow(ctx context.Context, fromSeq uint64, opts ...ReadOptions) (*Follower, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if j.closed.Load() {
		return nil, ErrJournalClosed
	}

	var ro ReadOptions
	if len(opts) > 0 {
		ro = opts[0]
	}
	if fromSeq == 0 {
		fromSeq = 1
	}

	j.mu.RLock()
	firstSeq := j.firstSeq
	if firstSeq > 0 && fromSeq < firstSeq {
		if ro.FailOnTruncatedCursor {
			j.mu.RUnlock()
			return nil, ErrCursorTruncated
		}
		fromSeq = firstSeq
	}
	j.mu.RUnlock()

	pinID := j.pinReader(fromSeq)

	j.followMu.Lock()
	j.nextSubID++
	subID := j.nextSubID
	f := &Follower{
		j:        j,
		id:       subID,
		pinID:    pinID,
		opts:     ro,
		cursor:   fromSeq,
		wakeCh:   make(chan struct{}, 1),
		closedCh: make(chan struct{}),
	}
	j.followers[subID] = f
	j.followMu.Unlock()

	return f, nil
}

// Cursor returns the next sequence number the Follower expects to read.
func (f *Follower) Cursor() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursor
}

// Next blocks until the next ordered Record at Cursor() is visible, ctx expires, or the
// Follower / Journal is closed.
func (f *Follower) Next(ctx context.Context) (Record, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Record{}, err
		}
		if f.closed.Load() || f.j.closed.Load() {
			return Record{}, ErrJournalClosed
		}

		f.mu.Lock()
		curSeq := f.cursor
		f.mu.Unlock()

		f.j.mu.RLock()
		if f.j.closed.Load() {
			f.j.mu.RUnlock()
			return Record{}, ErrJournalClosed
		}
		upperSeq := f.j.upperReadableSeqLocked(f.opts)
		firstSeq := f.j.firstSeq
		if firstSeq > 0 && curSeq < firstSeq {
			if f.opts.FailOnTruncatedCursor {
				f.j.mu.RUnlock()
				return Record{}, ErrCursorTruncated
			}
			curSeq = firstSeq
			f.mu.Lock()
			f.cursor = curSeq
			f.mu.Unlock()
		}
		hasData := firstSeq > 0 && upperSeq > 0 && curSeq <= upperSeq
		var loc locatedRecord
		var locErr error
		if hasData {
			loc, locErr = f.j.locateRecordLocked(curSeq, upperSeq)
		}
		f.j.mu.RUnlock()

		if hasData {
			if locErr != nil {
				return Record{}, locErr
			}
			rec, err := f.j.readLocatedRecord(loc)
			if err != nil {
				return Record{}, err
			}
			f.mu.Lock()
			f.cursor = curSeq + 1
			f.mu.Unlock()
			f.j.updateReaderPin(f.pinID, curSeq+1)

			if f.opts.FilterKind != "" && rec.Kind != f.opts.FilterKind {
				continue
			}
			return rec, nil
		}

		// Wait for notification from Append/Sync or cancellation/close.
		select {
		case <-ctx.Done():
			return Record{}, ctx.Err()
		case <-f.closedCh:
			return Record{}, ErrJournalClosed
		case <-f.wakeCh:
		}
	}
}

// Close unsubscribes the Follower, releases its retention pin, and wakes any blocked Next call.
func (f *Follower) Close() error {
	if f.closed.Swap(true) {
		return nil
	}
	f.j.followMu.Lock()
	delete(f.j.followers, f.id)
	f.j.followMu.Unlock()
	f.j.unpinReader(f.pinID)
	close(f.closedCh)
	return nil
}

func (j *Journal) notifyFollowers() {
	j.followMu.Lock()
	for _, f := range j.followers {
		select {
		case f.wakeCh <- struct{}{}:
		default:
		}
	}
	j.followMu.Unlock()
}

func (j *Journal) closeAllFollowers() {
	j.followMu.Lock()
	subs := make([]*Follower, 0, len(j.followers))
	for id, f := range j.followers {
		delete(j.followers, id)
		subs = append(subs, f)
	}
	j.followMu.Unlock()

	for _, f := range subs {
		if !f.closed.Swap(true) {
			j.unpinReader(f.pinID)
			close(f.closedCh)
		}
	}
}

// ============================================================================
// Retention, Segment Reclamation & Consumer Checkpoints
// ============================================================================

// CompactBefore reclaims sealed segments whose LastSeq is strictly less than minRetainedSeq,
// respecting any active Reader or Follower pins.
func (j *Journal) CompactBefore(ctx context.Context, minRetainedSeq uint64) (RetentionResult, error) {
	return j.ApplyRetention(ctx, RetentionPolicy{
		MinRetainedSeq: minRetainedSeq,
	})
}

// ApplyRetention evaluates sealed segments against policy and reclaims eligible oldest segments
// in a crash-safe order (updating MANIFEST before unlinking segment files).
//
// Active segments and segments pinned by an open Reader, Replay, or Follower are never removed.
func (j *Journal) ApplyRetention(ctx context.Context, policy RetentionPolicy) (RetentionResult, error) {
	if err := ctx.Err(); err != nil {
		return RetentionResult{}, err
	}
	if j.closed.Load() {
		return RetentionResult{}, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return RetentionResult{}, ErrJournalUnhealthy
	}

	j.commitMu.Lock()
	defer j.commitMu.Unlock()

	j.mu.Lock()
	defer j.mu.Unlock()

	if j.closed.Load() {
		return RetentionResult{}, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return RetentionResult{}, ErrJournalUnhealthy
	}

	return j.applyRetentionLocked(policy)
}

func (j *Journal) applyRetentionLocked(policy RetentionPolicy) (RetentionResult, error) {
	res := RetentionResult{
		NewFirstSeq: j.firstSeq,
	}
	if len(j.segments) <= 1 {
		return res, nil
	}

	pinnedFloor, hasPin := j.minPinnedReaderSeq()
	var checkpointFloor uint64
	hasCheckpointFloor := false
	if policy.RespectActiveCheckpoints && len(j.checkpoints) > 0 {
		for _, cp := range j.checkpoints {
			if cp.Seq == 0 {
				continue
			}
			if !hasCheckpointFloor || cp.Seq < checkpointFloor {
				checkpointFloor = cp.Seq
				hasCheckpointFloor = true
			}
		}
	}

	totalBytes := j.totalStorageBytesLocked()
	totalSegs := len(j.segments)
	now := time.Now().UTC()

	var toRemove []*segmentState
	// Only sealed segments preceding the final active segment (i.e., index < len(j.segments)-1) can be reclaimed.
	for i := 0; i < len(j.segments)-1; i++ {
		seg := j.segments[i]
		if !seg.sealed {
			break
		}

		eligible := false
		if policy.MinRetainedSeq > 0 && seg.lastSeq < policy.MinRetainedSeq {
			eligible = true
		}
		if !eligible && policy.MaxAge > 0 && !seg.lastTime.IsZero() && seg.lastTime.Before(now.Add(-policy.MaxAge)) {
			eligible = true
		}
		if !eligible && policy.MaxBytes > 0 && totalBytes > policy.MaxBytes {
			eligible = true
		}
		if !eligible && policy.MaxSegments > 0 && totalSegs > policy.MaxSegments {
			eligible = true
		}
		if !eligible {
			break
		}

		// Check whether an active reader/follower pin prevents reclaiming this segment.
		if hasPin && seg.lastSeq >= pinnedFloor {
			res.PinnedByReaders = true
			res.PinnedFloorSeq = pinnedFloor
			break
		}
		// Check whether an active consumer checkpoint prevents reclaiming this segment.
		if hasCheckpointFloor && seg.lastSeq >= checkpointFloor {
			res.PinnedByReaders = true
			res.PinnedFloorSeq = checkpointFloor
			break
		}

		toRemove = append(toRemove, seg)
		totalBytes -= seg.byteSize
		totalSegs--
	}

	if len(toRemove) == 0 {
		return res, nil
	}

	// Phase 1: Update in-memory segment slice, watermarks, and persist MANIFEST before unlinking files.
	prevSegments := j.segments
	prevFirstSeq := j.firstSeq
	prevMinRetained := j.minRetainedSeq

	remaining := j.segments[len(toRemove):]
	j.segments = remaining
	if len(remaining) > 0 {
		if remaining[0].recordCount > 0 {
			j.firstSeq = remaining[0].baseSeq
			j.minRetainedSeq = remaining[0].baseSeq
		} else {
			// Only the empty active segment remains.
			j.firstSeq = 0
			j.minRetainedSeq = remaining[0].baseSeq
		}
	}

	if err := j.writeManifestLocked(); err != nil {
		// Revert in-memory state if MANIFEST update failed before any files were deleted.
		j.segments = prevSegments
		j.firstSeq = prevFirstSeq
		j.minRetainedSeq = prevMinRetained
		return RetentionResult{NewFirstSeq: j.firstSeq}, err
	}

	// Phase 2: Evict cached read handles and unlink reclaimed segment and index files.
	var deleteErr error
	for _, seg := range toRemove {
		j.handlePool.evict(seg.id)
		if faultErr := j.injectFault(FaultRetentionDelete, seg.id, seg.lastSeq); faultErr != nil {
			// Leave remaining segment files on disk; startup recovery will clean them as orphans!
			deleteErr = faultErr
			break
		}
		_ = os.Remove(j.segmentFilePath(seg.id))
		_ = os.Remove(j.indexFilePath(seg.id))
		res.SegmentsRemoved++
		res.RecordsRemoved += uint64(seg.recordCount)
		res.BytesReclaimed += seg.byteSize
	}
	j.syncDir(j.segmentsDir)

	j.statsSegmentsReclaimed.Add(int64(res.SegmentsRemoved))
	j.statsBytesReclaimed.Add(res.BytesReclaimed)
	res.NewFirstSeq = j.firstSeq

	j.emitEvent(JournalEvent{
		Type:      "journal.retention_applied",
		Timestamp: now,
		Seq:       j.firstSeq,
		Bytes:     res.BytesReclaimed,
		Err:       deleteErr,
	})

	return res, deleteErr
}

// SaveCheckpoint persists a named consumer's processed sequence number and optional metadata
// in the journal's atomic checkpoint store (`checkpoints.json`).
//
// Saving a checkpoint does not delete journal records or acknowledge external queue/database work.
func (j *Journal) SaveCheckpoint(ctx context.Context, consumerID string, seq uint64, metadata map[string]string) (Checkpoint, error) {
	if err := ctx.Err(); err != nil {
		return Checkpoint{}, err
	}
	if j.closed.Load() {
		return Checkpoint{}, ErrJournalClosed
	}
	cleanID, err := validateConsumerID(consumerID)
	if err != nil {
		return Checkpoint{}, err
	}
	if _, err := encodeHeaders(metadata, j.opts.MaxHeaderCount, j.opts.MaxHeadersBytes); err != nil {
		return Checkpoint{}, err
	}

	var metaCopy map[string]string
	if len(metadata) > 0 {
		metaCopy = make(map[string]string, len(metadata))
		for k, v := range metadata {
			metaCopy[k] = v
		}
	}

	cp := Checkpoint{
		ConsumerID: cleanID,
		Seq:        seq,
		UpdatedAt:  time.Now().UTC(),
		Metadata:   metaCopy,
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed.Load() {
		return Checkpoint{}, ErrJournalClosed
	}
	prev, hadPrev := j.checkpoints[cleanID]
	j.checkpoints[cleanID] = cp
	if err := j.saveCheckpointsLocked(); err != nil {
		if hadPrev {
			j.checkpoints[cleanID] = prev
		} else {
			delete(j.checkpoints, cleanID)
		}
		return Checkpoint{}, err
	}
	return cp.Clone(), nil
}

// LoadCheckpoint retrieves a saved consumer checkpoint by consumerID.
func (j *Journal) LoadCheckpoint(ctx context.Context, consumerID string) (Checkpoint, bool, error) {
	if err := ctx.Err(); err != nil {
		return Checkpoint{}, false, err
	}
	if j.closed.Load() {
		return Checkpoint{}, false, ErrJournalClosed
	}
	cleanID, err := validateConsumerID(consumerID)
	if err != nil {
		return Checkpoint{}, false, err
	}

	j.mu.RLock()
	cp, ok := j.checkpoints[cleanID]
	j.mu.RUnlock()
	if !ok {
		return Checkpoint{}, false, nil
	}
	return cp.Clone(), true, nil
}

// ListCheckpoints returns all saved consumer checkpoints ordered by ConsumerID.
func (j *Journal) ListCheckpoints(ctx context.Context) ([]Checkpoint, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if j.closed.Load() {
		return nil, ErrJournalClosed
	}

	j.mu.RLock()
	out := make([]Checkpoint, 0, len(j.checkpoints))
	for _, cp := range j.checkpoints {
		out = append(out, cp.Clone())
	}
	j.mu.RUnlock()

	sort.Slice(out, func(i, k int) bool {
		return out[i].ConsumerID < out[k].ConsumerID
	})
	return out, nil
}

// DeleteCheckpoint removes a consumer checkpoint from the journal's checkpoint store.
func (j *Journal) DeleteCheckpoint(ctx context.Context, consumerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.closed.Load() {
		return ErrJournalClosed
	}
	cleanID, err := validateConsumerID(consumerID)
	if err != nil {
		return err
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed.Load() {
		return ErrJournalClosed
	}
	prev, existed := j.checkpoints[cleanID]
	if !existed {
		return nil
	}
	delete(j.checkpoints, cleanID)
	if err := j.saveCheckpointsLocked(); err != nil {
		j.checkpoints[cleanID] = prev
		return err
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
