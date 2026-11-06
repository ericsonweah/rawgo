package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func manifestPath(dir string) string {
	return filepath.Join(dir, "MANIFEST")
}

func manifestTmpPath(dir string) string {
	return filepath.Join(dir, "MANIFEST.tmp")
}

func checkpointsPath(dir string) string {
	return filepath.Join(dir, "checkpoints.json")
}

func checkpointsTmpPath(dir string) string {
	return filepath.Join(dir, "checkpoints.json.tmp")
}

func parseSegmentFilename(name string) (uint64, bool) {
	if !strings.HasPrefix(name, "seg-") || !strings.HasSuffix(name, ".jnl") {
		return 0, false
	}
	numPart := strings.TrimSuffix(strings.TrimPrefix(name, "seg-"), ".jnl")
	if len(numPart) != 20 {
		return 0, false
	}
	id, err := strconv.ParseUint(numPart, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}
	return id, true
}

func readAndValidateManifest(dir string) (*manifestFile, bool, error) {
	p := manifestPath(dir)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("journal: read MANIFEST: %w", err)
	}
	var m manifestFile
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, true, &CorruptionError{
			Reason: "failed to parse MANIFEST JSON: " + err.Error(),
			Err:    ErrCorruptManifest,
		}
	}
	if m.FormatVersion != FormatVersion {
		return nil, true, &CorruptionError{
			Reason: fmt.Sprintf("unsupported MANIFEST format_version %d (supported=%d)", m.FormatVersion, FormatVersion),
			Err:    ErrUnsupportedVersion,
		}
	}
	if strings.TrimSpace(m.SHA256) == "" {
		return nil, true, &CorruptionError{
			Reason: "MANIFEST is missing sha256 digest",
			Err:    ErrCorruptManifest,
		}
	}
	expectedDigest, err := computeManifestDigest(m)
	if err != nil {
		return nil, true, &CorruptionError{
			Reason: "failed to compute MANIFEST digest: " + err.Error(),
			Err:    ErrCorruptManifest,
		}
	}
	if !strings.EqualFold(m.SHA256, expectedDigest) {
		return nil, true, &CorruptionError{
			Reason: fmt.Sprintf("MANIFEST sha256 mismatch (got %s, want %s)", m.SHA256, expectedDigest),
			Err:    ErrCorruptManifest,
		}
	}
	return &m, true, nil
}

func (j *Journal) writeManifestLocked() error {
	segEntries := make([]segmentManifestEntry, 0, len(j.segments))
	for _, s := range j.segments {
		segEntries = append(segEntries, s.manifestEntry())
	}
	m := manifestFile{
		FormatVersion:   FormatVersion,
		MinRetainedSeq:  j.minRetainedSeq,
		NextSeq:         j.acceptedSeq + 1,
		DurableSeq:      j.durableSeq,
		ActiveSegmentID: j.activeSegmentIDLocked(),
		UpdatedAtUTC:    time.Now().UTC(),
		Segments:        segEntries,
	}
	digest, err := computeManifestDigest(m)
	if err != nil {
		return fmt.Errorf("journal: compute manifest digest: %w", err)
	}
	m.SHA256 = digest

	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("journal: marshal manifest: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := j.injectFault(FaultManifestWrite, m.ActiveSegmentID, m.DurableSeq); err != nil {
		return err
	}

	tmpPath := manifestTmpPath(j.dir)
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("journal: open MANIFEST.tmp: %w", err)
	}
	if _, err := tf.Write(encoded); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("journal: write MANIFEST.tmp: %w", err)
	}
	if err := j.injectFault(FaultManifestSync, m.ActiveSegmentID, m.DurableSeq); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %v", ErrSyncFailed, err)
	}
	tSync := time.Now()
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		j.statsSyncFailures.Add(1)
		return fmt.Errorf("%w: sync MANIFEST.tmp: %v", ErrSyncFailed, err)
	}
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	j.statsSyncCalls.Add(1)
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("journal: close MANIFEST.tmp: %w", err)
	}

	if err := j.injectFault(FaultManifestRename, m.ActiveSegmentID, m.DurableSeq); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, manifestPath(j.dir)); err != nil {
		return fmt.Errorf("journal: rename MANIFEST.tmp: %w", err)
	}
	j.syncDir(j.dir)
	return nil
}

func readAndValidateCheckpoints(dir string) (map[string]Checkpoint, error) {
	p := checkpointsPath(dir)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]Checkpoint), nil
		}
		return nil, fmt.Errorf("journal: read checkpoints: %w", err)
	}
	var env checkpointFileEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &CorruptionError{
			Reason: "failed to parse checkpoints.json: " + err.Error(),
			Err:    ErrCorruptCheckpoint,
		}
	}
	if env.FormatVersion != FormatVersion {
		return nil, &CorruptionError{
			Reason: fmt.Sprintf("unsupported checkpoints.json format_version %d (supported=%d)", env.FormatVersion, FormatVersion),
			Err:    ErrUnsupportedVersion,
		}
	}
	if strings.TrimSpace(env.SHA256) == "" {
		return nil, &CorruptionError{
			Reason: "checkpoints.json is missing sha256 digest",
			Err:    ErrCorruptCheckpoint,
		}
	}
	expected, err := computeCheckpointDigest(env)
	if err != nil {
		return nil, &CorruptionError{
			Reason: "failed to compute checkpoints.json digest: " + err.Error(),
			Err:    ErrCorruptCheckpoint,
		}
	}
	if !strings.EqualFold(env.SHA256, expected) {
		return nil, &CorruptionError{
			Reason: fmt.Sprintf("checkpoints.json sha256 mismatch (got %s, want %s)", env.SHA256, expected),
			Err:    ErrCorruptCheckpoint,
		}
	}
	out := make(map[string]Checkpoint, len(env.Checkpoints))
	for k, cp := range env.Checkpoints {
		cleanID, err := validateConsumerID(k)
		if err != nil {
			return nil, &CorruptionError{
				Reason: fmt.Sprintf("invalid consumer_id %q in checkpoints.json: %v", k, err),
				Err:    ErrCorruptCheckpoint,
			}
		}
		cp.ConsumerID = cleanID
		out[cleanID] = cp.Clone()
	}
	return out, nil
}

func (j *Journal) saveCheckpointsLocked() error {
	cpMap := make(map[string]Checkpoint, len(j.checkpoints))
	for k, v := range j.checkpoints {
		cpMap[k] = v.Clone()
	}
	env := checkpointFileEnvelope{
		FormatVersion: FormatVersion,
		UpdatedAtUTC:  time.Now().UTC(),
		Checkpoints:   cpMap,
	}
	digest, err := computeCheckpointDigest(env)
	if err != nil {
		return fmt.Errorf("journal: compute checkpoints digest: %w", err)
	}
	env.SHA256 = digest

	encoded, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return fmt.Errorf("journal: marshal checkpoints: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := j.injectFault(FaultCheckpointWrite, 0, j.durableSeq); err != nil {
		return err
	}

	tmpPath := checkpointsTmpPath(j.dir)
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("journal: open checkpoints.json.tmp: %w", err)
	}
	if _, err := tf.Write(encoded); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("journal: write checkpoints.json.tmp: %w", err)
	}
	tSync := time.Now()
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		j.statsSyncFailures.Add(1)
		return fmt.Errorf("%w: sync checkpoints.json.tmp: %v", ErrSyncFailed, err)
	}
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	j.statsSyncCalls.Add(1)
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("journal: close checkpoints.json.tmp: %w", err)
	}

	if err := j.injectFault(FaultCheckpointRename, 0, j.durableSeq); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, checkpointsPath(j.dir)); err != nil {
		return fmt.Errorf("journal: rename checkpoints.json.tmp: %w", err)
	}
	j.syncDir(j.dir)
	return nil
}

type scannedSegment struct {
	state                   *segmentState
	maxBatchID              uint64
	hasIncompleteTail       bool
	incompleteTailOffset    int64
	incompleteTailBytes     int64
	incompleteTailFrames    int
	incompleteTailFirstSeq  uint64
	incompleteTailReason    string
}

// scanSegmentFile validates a single segment file and returns its recovered in-memory state
// and index entries.
//
// Only when isLastSegment is true can an incomplete frame or incomplete atomic batch at EOF
// (whose sequence numbers strictly exceed durableFloorSeq) be classified as an uncommitted
// incomplete tail rather than hard corruption.
func scanSegmentFile(
	segPath string,
	expectedSegID uint64,
	expectedFirstSeq uint64,
	durableFloorSeq uint64,
	isLastSegment bool,
	limits frameLimits,
) (scannedSegment, error) {
	f, err := os.Open(segPath)
	if err != nil {
		return scannedSegment{}, fmt.Errorf("journal: open segment %q: %w", segPath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return scannedSegment{}, fmt.Errorf("journal: stat segment %q: %w", segPath, err)
	}
	fileSize := info.Size()
	if fileSize < SegmentHeaderSize {
		return scannedSegment{}, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Reason:    fmt.Sprintf("segment file truncated below %d-byte segment header (%d bytes)", SegmentHeaderSize, fileSize),
			Err:       ErrCorruptJournal,
		}
	}

	var segHdrBuf [SegmentHeaderSize]byte
	if _, err := io.ReadFull(f, segHdrBuf[:]); err != nil {
		return scannedSegment{}, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Reason:    "failed to read segment header: " + err.Error(),
			Err:       ErrCorruptJournal,
		}
	}
	_, hdrSegID, baseSeq, err := decodeSegmentHeader(segHdrBuf[:])
	if err != nil {
		var ce *CorruptionError
		if errors.As(err, &ce) {
			ce.SegmentID = expectedSegID
			return scannedSegment{}, ce
		}
		return scannedSegment{}, err
	}
	if hdrSegID != expectedSegID {
		return scannedSegment{}, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Reason:    fmt.Sprintf("segment header ID %d does not match filename segment ID %d", hdrSegID, expectedSegID),
			Err:       ErrCorruptJournal,
		}
	}
	if baseSeq == 0 {
		return scannedSegment{}, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Reason:    "segment header base_seq cannot be 0",
			Err:       ErrCorruptJournal,
		}
	}
	if expectedFirstSeq > 0 && baseSeq != expectedFirstSeq {
		return scannedSegment{}, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Seq:       baseSeq,
			Reason:    fmt.Sprintf("segment base_seq %d does not match expected sequence %d", baseSeq, expectedFirstSeq),
			Err:       ErrCorruptJournal,
		}
	}

	segState := &segmentState{
		id:          expectedSegID,
		baseSeq:     baseSeq,
		lastSeq:     baseSeq - 1,
		recordCount: 0,
		byteSize:    SegmentHeaderSize,
		sealed:      !isLastSegment,
	}

	var (
		offset               int64 = SegmentHeaderSize
		expectedSeq          uint64 = baseSeq
		maxBatchID           uint64
		openBatchID          uint64
		openBatchCount       uint32
		openBatchNextIdx     uint32
		openBatchStartOffset int64
		openBatchFirstSeq    uint64
		openBatchFrames      int
		openBatchPrevLastSeq uint64
		openBatchPrevRecCnt  int
		openBatchPrevLastTS  time.Time
		openBatchPrevFirstTS time.Time
		hdrBuf               [FrameHeaderSize]byte
	)

	revertOpenBatchToTail := func(reason string) scannedSegment {
		segState.index = segState.index[:len(segState.index)-openBatchFrames]
		segState.recordCount = openBatchPrevRecCnt
		segState.lastSeq = openBatchPrevLastSeq
		segState.firstTime = openBatchPrevFirstTS
		segState.lastTime = openBatchPrevLastTS
		segState.byteSize = openBatchStartOffset
		return scannedSegment{
			state:                  segState,
			maxBatchID:             maxBatchID,
			hasIncompleteTail:      true,
			incompleteTailOffset:   openBatchStartOffset,
			incompleteTailBytes:    fileSize - openBatchStartOffset,
			incompleteTailFrames:   openBatchFrames + 1,
			incompleteTailFirstSeq: openBatchFirstSeq,
			incompleteTailReason:   reason,
		}
	}

	for offset < fileSize {
		remaining := fileSize - offset
		readLen := FrameHeaderSize
		if remaining < int64(FrameHeaderSize) {
			readLen = int(remaining)
		}
		if _, err := f.ReadAt(hdrBuf[:readLen], offset); err != nil && !errors.Is(err, io.EOF) {
			return scannedSegment{}, fmt.Errorf("journal: read frame header at segment %d offset %d: %w", expectedSegID, offset, err)
		}

		hdr, isTruncPrefix, hdrErr := parseAndValidateFrameHeader(hdrBuf[:readLen], expectedSegID, offset, limits)
		if hdrErr != nil {
			if isTruncPrefix && isLastSegment {
				tailSeq := expectedSeq
				if openBatchID != 0 {
					tailSeq = openBatchFirstSeq
				}
				if tailSeq > durableFloorSeq {
					if openBatchID != 0 {
						return revertOpenBatchToTail("truncated frame header inside uncommitted atomic batch at EOF"), nil
					}
					segState.byteSize = offset
					return scannedSegment{
						state:                  segState,
						maxBatchID:             maxBatchID,
						hasIncompleteTail:      true,
						incompleteTailOffset:   offset,
						incompleteTailBytes:    fileSize - offset,
						incompleteTailFrames:   1,
						incompleteTailFirstSeq: expectedSeq,
						incompleteTailReason:   "truncated frame header at EOF of active segment",
					}, nil
				}
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       tailSeq,
					Reason:    fmt.Sprintf("durable record seq %d (durable_seq=%d) has truncated frame header", tailSeq, durableFloorSeq),
					Err:       ErrCorruptJournal,
				}
			}
			return scannedSegment{}, hdrErr
		}

		// Verify strict sequence continuity.
		if hdr.seq != expectedSeq {
			return scannedSegment{}, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    fmt.Sprintf("sequence discontinuity: got seq %d, expected %d", hdr.seq, expectedSeq),
				Err:       ErrCorruptJournal,
			}
		}

		// Verify atomic batch continuity before reading body.
		if openBatchID != 0 {
			if hdr.batchID != openBatchID || hdr.batchCount != openBatchCount || hdr.batchIndex != openBatchNextIdx {
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       hdr.seq,
					Reason: fmt.Sprintf("interrupted atomic batch %d at index %d/%d (got batch=%d index=%d/%d)",
						openBatchID, openBatchNextIdx, openBatchCount, hdr.batchID, hdr.batchIndex, hdr.batchCount),
					Err: ErrCorruptJournal,
				}
			}
		} else {
			if hdr.batchIndex != 0 {
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       hdr.seq,
					Reason:    fmt.Sprintf("batch frame starts at non-zero batch_index %d", hdr.batchIndex),
					Err:       ErrCorruptJournal,
				}
			}
			if hdr.batchID == 0 && hdr.batchCount > 1 {
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       hdr.seq,
					Reason:    fmt.Sprintf("multi-record batch frame has batch_id=0 (count=%d)", hdr.batchCount),
					Err:       ErrCorruptJournal,
				}
			}
		}

		totalFrameBytes := hdr.totalFrameSize()
		if offset+totalFrameBytes > fileSize {
			// Frame header is valid, but the body/trailer is truncated at EOF!
			if !isLastSegment {
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       hdr.seq,
					Reason:    fmt.Sprintf("sealed segment truncated mid-frame at offset %d (need %d bytes, have %d)", offset, totalFrameBytes, fileSize-offset),
					Err:       ErrCorruptJournal,
				}
			}
			tailSeq := hdr.seq
			if openBatchID != 0 {
				tailSeq = openBatchFirstSeq
			}
			if tailSeq <= durableFloorSeq {
				return scannedSegment{}, &CorruptionError{
					SegmentID: expectedSegID,
					Offset:    offset,
					Seq:       hdr.seq,
					Reason:    fmt.Sprintf("acknowledged durable record seq %d (durable_seq=%d) is truncated mid-frame", hdr.seq, durableFloorSeq),
					Err:       ErrCorruptJournal,
				}
			}
			if openBatchID != 0 {
				return revertOpenBatchToTail("truncated frame body inside uncommitted atomic batch at EOF"), nil
			}
			segState.byteSize = offset
			return scannedSegment{
				state:                  segState,
				maxBatchID:             maxBatchID,
				hasIncompleteTail:      true,
				incompleteTailOffset:   offset,
				incompleteTailBytes:    fileSize - offset,
				incompleteTailFrames:   1,
				incompleteTailFirstSeq: hdr.seq,
				incompleteTailReason:   "truncated frame body at EOF of active segment",
			}, nil
		}

		bodyAndTrailer := make([]byte, int(hdr.bodyAndTrailerSize()))
		if _, err := f.ReadAt(bodyAndTrailer, offset+FrameHeaderSize); err != nil {
			return scannedSegment{}, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    "failed to read frame body: " + err.Error(),
				Err:       ErrCorruptJournal,
			}
		}

		rec, decErr := decodeRecordFromFrame(hdrBuf[:], hdr, bodyAndTrailer, expectedSegID, offset, limits.maxHeaderCount, true)
		if decErr != nil {
			return scannedSegment{}, decErr
		}

		// Track multi-record batch state.
		if hdr.batchCount > 1 {
			if openBatchID == 0 {
				openBatchID = hdr.batchID
				openBatchCount = hdr.batchCount
				openBatchNextIdx = 1
				openBatchStartOffset = offset
				openBatchFirstSeq = hdr.seq
				openBatchFrames = 1
				openBatchPrevLastSeq = segState.lastSeq
				openBatchPrevRecCnt = segState.recordCount
				openBatchPrevFirstTS = segState.firstTime
				openBatchPrevLastTS = segState.lastTime
			} else {
				openBatchNextIdx++
				openBatchFrames++
				if openBatchNextIdx == openBatchCount {
					openBatchID = 0
					openBatchCount = 0
					openBatchNextIdx = 0
					openBatchFrames = 0
				}
			}
		}
		if hdr.batchID > maxBatchID {
			maxBatchID = hdr.batchID
		}

		segState.index = append(segState.index, indexEntry{
			seq:    hdr.seq,
			offset: offset,
			length: int(totalFrameBytes),
		})
		segState.lastSeq = hdr.seq
		segState.recordCount++
		if segState.firstTime.IsZero() {
			segState.firstTime = rec.Timestamp
		}
		segState.lastTime = rec.Timestamp
		offset += totalFrameBytes
		segState.byteSize = offset
		expectedSeq++
	}

	// If EOF was reached while an atomic multi-record batch was still open:
	if openBatchID != 0 {
		if !isLastSegment {
			return scannedSegment{}, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    openBatchStartOffset,
				Seq:       openBatchFirstSeq,
				Reason:    fmt.Sprintf("sealed segment ends with incomplete atomic batch %d (%d/%d records)", openBatchID, openBatchFrames, openBatchCount),
				Err:       ErrCorruptJournal,
			}
		}
		if openBatchFirstSeq <= durableFloorSeq || segState.lastSeq <= durableFloorSeq {
			return scannedSegment{}, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    openBatchStartOffset,
				Seq:       openBatchFirstSeq,
				Reason:    fmt.Sprintf("durable atomic batch %d is incomplete at EOF (%d/%d records, durable_seq=%d)", openBatchID, openBatchFrames, openBatchCount, durableFloorSeq),
				Err:       ErrCorruptJournal,
			}
		}
		return revertOpenBatchToTail(fmt.Sprintf("incomplete uncommitted atomic batch %d at EOF (%d/%d records)", openBatchID, openBatchFrames, openBatchCount)), nil
	}

	return scannedSegment{
		state:      segState,
		maxBatchID: maxBatchID,
	}, nil
}

func validateSegmentIndexFile(idxPath string, seg *segmentState) bool {
	raw, err := os.ReadFile(idxPath)
	if err != nil {
		return false
	}
	expectedSize := IndexHeaderSize + len(seg.index)*IndexEntrySize
	if len(raw) != expectedSize {
		return false
	}
	if err := decodeIndexHeader(raw[:IndexHeaderSize], seg.id); err != nil {
		return false
	}
	pos := IndexHeaderSize
	for i, want := range seg.index {
		got, err := decodeIndexEntry(raw[pos : pos+IndexEntrySize])
		if err != nil {
			return false
		}
		if got.seq != want.seq || got.offset != want.offset || got.length != want.length {
			_ = i
			return false
		}
		pos += IndexEntrySize
	}
	return true
}

func writeSegmentIndexFile(idxPath string, seg *segmentState) error {
	totalSize := IndexHeaderSize + len(seg.index)*IndexEntrySize
	buf := make([]byte, totalSize)
	hdr := encodeIndexHeader(seg.id)
	copy(buf[0:IndexHeaderSize], hdr[:])
	pos := IndexHeaderSize
	for _, ie := range seg.index {
		enc := encodeIndexEntry(ie)
		copy(buf[pos:pos+IndexEntrySize], enc[:])
		pos += IndexEntrySize
	}
	tmpPath := idxPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, idxPath)
}

func cleanTempFilesInDir(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cleaned := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tmp") {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				cleaned++
			}
		}
	}
	return cleaned
}

func discoverSegmentIDs(segmentsDir string) ([]uint64, error) {
	entries, err := os.ReadDir(segmentsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("journal: read segments directory %q: %w", segmentsDir, err)
	}
	var ids []uint64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".idx") {
			continue
		}
		if strings.HasSuffix(name, ".jnl") {
			id, ok := parseSegmentFilename(name)
			if !ok {
				return nil, &CorruptionError{
					Reason: fmt.Sprintf("invalid segment filename %q in segments directory", name),
					Err:    ErrCorruptJournal,
				}
			}
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

func (j *Journal) recoverFromDisk() error {
	tStart := time.Now()
	var report RecoveryReport

	// 1. Clean leftover temporary files from interrupted atomic renames.
	report.TempFilesCleaned += cleanTempFilesInDir(j.dir)
	report.TempFilesCleaned += cleanTempFilesInDir(j.segmentsDir)

	// 2. Read and validate MANIFEST and checkpoints.json if present.
	manifest, hasManifest, err := readAndValidateManifest(j.dir)
	if err != nil {
		j.statsCorruptionErrors.Add(1)
		return err
	}
	checkpoints, err := readAndValidateCheckpoints(j.dir)
	if err != nil {
		j.statsCorruptionErrors.Add(1)
		return err
	}
	j.checkpoints = checkpoints

	// 3. Discover segment files on disk.
	segIDs, err := discoverSegmentIDs(j.segmentsDir)
	if err != nil {
		j.statsCorruptionErrors.Add(1)
		return err
	}

	// 4. Reconcile MANIFEST against discovered segment files (including interrupted retention cleanup).
	var durableFloorSeq uint64
	if hasManifest && manifest != nil {
		durableFloorSeq = manifest.DurableSeq
		j.minRetainedSeq = manifest.MinRetainedSeq

		if len(manifest.Segments) > 0 {
			manifestSegMap := make(map[uint64]segmentManifestEntry, len(manifest.Segments))
			firstManifestSegID := manifest.Segments[0].SegmentID
			for _, ms := range manifest.Segments {
				manifestSegMap[ms.SegmentID] = ms
			}

			// Remove orphaned segment files whose IDs precede firstManifestSegID (interrupted retention unlink).
			filteredIDs := make([]uint64, 0, len(segIDs))
			for _, id := range segIDs {
				if id < firstManifestSegID {
					_ = os.Remove(j.segmentFilePath(id))
					_ = os.Remove(j.indexFilePath(id))
					report.OrphanSegmentsRemoved++
					report.ManifestReconciled = true
					continue
				}
				filteredIDs = append(filteredIDs, id)
			}
			segIDs = filteredIDs

			// Verify that every committed segment listed in MANIFEST exists on disk.
			onDiskSet := make(map[uint64]bool, len(segIDs))
			for _, id := range segIDs {
				onDiskSet[id] = true
			}
			for _, ms := range manifest.Segments {
				if !onDiskSet[ms.SegmentID] {
					j.statsCorruptionErrors.Add(1)
					return &CorruptionError{
						SegmentID: ms.SegmentID,
						Seq:       ms.BaseSeq,
						Reason:    fmt.Sprintf("MANIFEST references committed segment %d (seq %d..%d) that is missing on disk", ms.SegmentID, ms.BaseSeq, ms.LastSeq),
						Err:       ErrCorruptJournal,
					}
				}
			}
		}
	}

	// Remove any orphaned .idx files whose corresponding .jnl does not exist.
	if entries, err := os.ReadDir(j.segmentsDir); err == nil {
		onDiskSet := make(map[uint64]bool, len(segIDs))
		for _, id := range segIDs {
			onDiskSet[id] = true
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".idx") {
				jnlName := strings.TrimSuffix(e.Name(), ".idx") + ".jnl"
				if id, ok := parseSegmentFilename(jnlName); !ok || !onDiskSet[id] {
					_ = os.Remove(filepath.Join(j.segmentsDir, e.Name()))
				}
			}
		}
	}

	// 5. If no segments exist yet, verify durableFloorSeq == 0 and initialize segment 1.
	if len(segIDs) == 0 {
		if durableFloorSeq > 0 && (manifest == nil || len(manifest.Segments) > 0) {
			j.statsCorruptionErrors.Add(1)
			return &CorruptionError{
				Seq:    durableFloorSeq,
				Reason: fmt.Sprintf("MANIFEST durable_seq is %d but no segment files exist on disk", durableFloorSeq),
				Err:    ErrCorruptJournal,
			}
		}
		var startSeq uint64 = 1
		if hasManifest && manifest != nil && manifest.NextSeq > 1 {
			startSeq = manifest.NextSeq
		}
		j.acceptedSeq = startSeq - 1
		j.visibleSeq = startSeq - 1
		j.durableSeq = startSeq - 1
		if err := j.openNewActiveSegmentLocked(startSeq); err != nil {
			return err
		}
		if err := j.writeManifestLocked(); err != nil {
			return err
		}
		report.RecoveredSegments = 1
		report.RecoveryNanos = time.Since(tStart).Nanoseconds()
		j.lastRecovery = report
		return nil
	}

	// 6. Scan all segments in ascending ID order.
	limits := j.limits()
	var (
		expectedFirstSeq uint64
		maxBatchID       uint64
		totalRecords     int
		firstSeq         uint64
		lastSeq          uint64
	)
	j.segments = make([]*segmentState, 0, len(segIDs))

	for idx, segID := range segIDs {
		isLast := idx == len(segIDs)-1
		segPath := j.segmentFilePath(segID)
		scanned, scanErr := scanSegmentFile(segPath, segID, expectedFirstSeq, durableFloorSeq, isLast, limits)
		if scanErr != nil {
			j.statsCorruptionErrors.Add(1)
			return scanErr
		}
		if scanned.maxBatchID > maxBatchID {
			maxBatchID = scanned.maxBatchID
		}

		if scanned.hasIncompleteTail {
			if j.opts.StrictRejectIncompleteTail {
				j.statsCorruptionErrors.Add(1)
				return &CorruptionError{
					SegmentID: segID,
					Offset:    scanned.incompleteTailOffset,
					Seq:       scanned.incompleteTailFirstSeq,
					Reason:    scanned.incompleteTailReason,
					Err:       ErrIncompleteTail,
				}
			}
			// Truncate the uncommitted tail from the active segment file.
			wf, err := os.OpenFile(segPath, os.O_RDWR, 0o600)
			if err != nil {
				return fmt.Errorf("journal: open active segment %d for tail truncation: %w", segID, err)
			}
			if err := wf.Truncate(scanned.incompleteTailOffset); err != nil {
				_ = wf.Close()
				return fmt.Errorf("journal: truncate active segment %d at %d: %w", segID, scanned.incompleteTailOffset, err)
			}
			if err := wf.Sync(); err != nil {
				_ = wf.Close()
				return fmt.Errorf("%w: sync truncated active segment %d: %v", ErrSyncFailed, segID, err)
			}
			_ = wf.Close()

			report.IncompleteTailTruncated = true
			report.TruncatedSegmentID = segID
			report.TruncatedFromOffset = scanned.incompleteTailOffset
			report.TruncatedBytes = scanned.incompleteTailBytes
			report.TruncatedFrames = scanned.incompleteTailFrames
			report.ManifestReconciled = true
		}

		seg := scanned.state
		if seg.recordCount > 0 {
			if firstSeq == 0 {
				firstSeq = seg.baseSeq
			}
			lastSeq = seg.lastSeq
			expectedFirstSeq = seg.lastSeq + 1
			totalRecords += seg.recordCount
		} else {
			if !isLast {
				j.statsCorruptionErrors.Add(1)
				return &CorruptionError{
					SegmentID: segID,
					Offset:    SegmentHeaderSize,
					Seq:       seg.baseSeq,
					Reason:    fmt.Sprintf("non-final sealed segment %d contains 0 records", segID),
					Err:       ErrCorruptJournal,
				}
			}
			expectedFirstSeq = seg.baseSeq
		}

		// Validate or rebuild derived .idx file for this segment.
		idxPath := j.indexFilePath(segID)
		if scanned.hasIncompleteTail || !validateSegmentIndexFile(idxPath, seg) {
			if err := writeSegmentIndexFile(idxPath, seg); err != nil {
				return fmt.Errorf("journal: rebuild index %q: %w", idxPath, err)
			}
			report.IndexesRebuilt++
		}

		j.segments = append(j.segments, seg)
	}

	// 7. Verify that acknowledged durable records from MANIFEST were not lost.
	if hasManifest && manifest != nil && manifest.DurableSeq > 0 {
		if lastSeq < manifest.DurableSeq {
			lastSegID := segIDs[len(segIDs)-1]
			j.statsCorruptionErrors.Add(1)
			return &CorruptionError{
				SegmentID: lastSegID,
				Seq:       lastSeq + 1,
				Reason:    fmt.Sprintf("acknowledged durable records missing: recovered last_seq=%d, MANIFEST durable_seq=%d", lastSeq, manifest.DurableSeq),
				Err:       ErrCorruptJournal,
			}
		}
	}

	// 8. Open the final segment as the active writable segment and sync it.
	activeSeg := j.segments[len(j.segments)-1]
	activeSeg.sealed = false
	activePath := j.segmentFilePath(activeSeg.id)
	af, err := os.OpenFile(activePath, os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("journal: open active segment %q: %w", activePath, err)
	}
	if _, err := af.Seek(activeSeg.byteSize, io.SeekStart); err != nil {
		_ = af.Close()
		return fmt.Errorf("journal: seek active segment %q: %w", activePath, err)
	}
	if err := af.Sync(); err != nil {
		_ = af.Close()
		return fmt.Errorf("%w: sync active segment %q: %v", ErrSyncFailed, activePath, err)
	}

	activeIdxPath := j.indexFilePath(activeSeg.id)
	aif, err := os.OpenFile(activeIdxPath, os.O_RDWR, 0o600)
	if err == nil {
		_, _ = aif.Seek(0, io.SeekEnd)
	}

	j.activeSeg = activeSeg
	j.activeFile = af
	j.activeIdxFile = aif
	j.firstSeq = firstSeq
	if j.minRetainedSeq == 0 && firstSeq > 0 {
		j.minRetainedSeq = firstSeq
	}
	if lastSeq == 0 && activeSeg.baseSeq > 1 {
		// All prior segments were reclaimed and active segment is empty.
		j.acceptedSeq = activeSeg.baseSeq - 1
		j.visibleSeq = activeSeg.baseSeq - 1
		j.durableSeq = activeSeg.baseSeq - 1
	} else {
		j.acceptedSeq = lastSeq
		j.visibleSeq = lastSeq
		j.durableSeq = lastSeq
	}
	j.nextBatchID = maxBatchID

	if !hasManifest || manifest.DurableSeq != j.durableSeq || manifest.ActiveSegmentID != activeSeg.id || len(manifest.Segments) != len(j.segments) {
		report.ManifestReconciled = true
	}
	if err := j.writeManifestLocked(); err != nil {
		return err
	}

	report.RecoveredSegments = len(j.segments)
	report.RecoveredRecords = totalRecords
	report.FirstSeq = j.firstSeq
	report.LastSeq = j.durableSeq
	report.DurableSeq = j.durableSeq
	report.RecoveryNanos = time.Since(tStart).Nanoseconds()
	j.lastRecovery = report

	if report.IncompleteTailTruncated {
		j.emitEvent(JournalEvent{
			Type:      "journal.tail_repaired",
			Timestamp: time.Now().UTC(),
			Seq:       j.durableSeq,
			SegmentID: report.TruncatedSegmentID,
			Bytes:     report.TruncatedBytes,
		})
	}

	return nil
}

// ============================================================================
// Standalone Inspection, Verification & Explicit Repair Tooling
// ============================================================================

// Verify performs a read-only structural and cryptographic integrity verification of a
// journal directory on disk without modifying any files.
//
// If the active segment contains an uncommitted incomplete tail, Verify sets
// report.HasIncompleteTail = true and returns a *CorruptionError wrapping ErrIncompleteTail.
func Verify(dir string, opts ...Options) (VerificationReport, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return VerificationReport{}, fmt.Errorf("%w: directory cannot be empty", ErrInvalidArgument)
	}
	cleanDir = filepath.Clean(cleanDir)

	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	normOpts, err := normalizeOptions(rawOpts)
	if err != nil {
		return VerificationReport{}, err
	}
	limits := frameLimits{
		maxRecordBytes:  normOpts.MaxRecordBytes,
		maxKeyBytes:     normOpts.MaxKeyBytes,
		maxKindBytes:    normOpts.MaxKindBytes,
		maxHeadersBytes: normOpts.MaxHeadersBytes,
		maxHeaderCount:  normOpts.MaxHeaderCount,
	}

	report := VerificationReport{
		FormatVersion: FormatVersion,
	}

	manifest, hasManifest, err := readAndValidateManifest(cleanDir)
	if err != nil {
		return report, err
	}
	report.ManifestValid = hasManifest

	cps, err := readAndValidateCheckpoints(cleanDir)
	if err != nil {
		return report, err
	}
	report.CheckpointsVerified = len(cps)

	segDir := filepath.Join(cleanDir, "segments")
	segIDs, err := discoverSegmentIDs(segDir)
	if err != nil {
		return report, err
	}

	var durableFloorSeq uint64
	if hasManifest && manifest != nil {
		durableFloorSeq = manifest.DurableSeq
		if len(manifest.Segments) > 0 {
			firstManifestSegID := manifest.Segments[0].SegmentID
			filtered := make([]uint64, 0, len(segIDs))
			for _, id := range segIDs {
				if id >= firstManifestSegID {
					filtered = append(filtered, id)
				}
			}
			segIDs = filtered

			onDiskSet := make(map[uint64]bool, len(segIDs))
			for _, id := range segIDs {
				onDiskSet[id] = true
			}
			for _, ms := range manifest.Segments {
				if !onDiskSet[ms.SegmentID] {
					return report, &CorruptionError{
						SegmentID: ms.SegmentID,
						Seq:       ms.BaseSeq,
						Reason:    fmt.Sprintf("MANIFEST references missing segment %d", ms.SegmentID),
						Err:       ErrCorruptJournal,
					}
				}
			}
		}
	}

	var expectedFirstSeq uint64
	for idx, segID := range segIDs {
		isLast := idx == len(segIDs)-1
		segPath := filepath.Join(segDir, fmt.Sprintf("seg-%020d.jnl", segID))
		scanned, scanErr := scanSegmentFile(segPath, segID, expectedFirstSeq, durableFloorSeq, isLast, limits)
		if scanErr != nil {
			return report, scanErr
		}
		seg := scanned.state
		report.SegmentsVerified++
		report.RecordsVerified += seg.recordCount
		report.TotalBytes += seg.byteSize
		if seg.recordCount > 0 {
			if report.FirstSeq == 0 {
				report.FirstSeq = seg.baseSeq
			}
			report.LastSeq = seg.lastSeq
			expectedFirstSeq = seg.lastSeq + 1
		} else {
			if !isLast {
				return report, &CorruptionError{
					SegmentID: segID,
					Offset:    SegmentHeaderSize,
					Seq:       seg.baseSeq,
					Reason:    fmt.Sprintf("non-final sealed segment %d contains 0 records", segID),
					Err:       ErrCorruptJournal,
				}
			}
			expectedFirstSeq = seg.baseSeq
		}

		idxPath := filepath.Join(segDir, fmt.Sprintf("seg-%020d.idx", segID))
		if !validateSegmentIndexFile(idxPath, seg) {
			report.StaleOrMissingIndexes++
		}

		if scanned.hasIncompleteTail {
			report.HasIncompleteTail = true
			report.IncompleteTailSegmentID = segID
			report.IncompleteTailOffset = scanned.incompleteTailOffset
			report.IncompleteTailBytes = scanned.incompleteTailBytes
			return report, &CorruptionError{
				SegmentID: segID,
				Offset:    scanned.incompleteTailOffset,
				Seq:       scanned.incompleteTailFirstSeq,
				Reason:    scanned.incompleteTailReason,
				Err:       ErrIncompleteTail,
			}
		}
	}

	if hasManifest && manifest != nil && manifest.DurableSeq > 0 && report.LastSeq < manifest.DurableSeq {
		return report, &CorruptionError{
			Seq:    report.LastSeq + 1,
			Reason: fmt.Sprintf("acknowledged durable records missing: verified last_seq=%d, MANIFEST durable_seq=%d", report.LastSeq, manifest.DurableSeq),
			Err:    ErrCorruptJournal,
		}
	}

	report.Valid = true
	return report, nil
}

// RepairUncommittedTail explicitly repairs an uncommitted torn frame or incomplete atomic
// batch at the tail of the active segment (when StrictRejectIncompleteTail was used or when
// invoked by an operator tool), rebuilds any stale derived index files, and updates MANIFEST.
//
// RepairUncommittedTail never discards acknowledged durable records or interior corruption.
func RepairUncommittedTail(dir string, opts ...Options) (RepairReport, error) {
	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	rawOpts.StrictRejectIncompleteTail = false
	rawOpts.AutoSyncInterval = 0

	j, err := Open(dir, rawOpts)
	if err != nil {
		return RepairReport{}, err
	}
	rec := j.Stats().LastRecovery
	closeErr := j.Close()
	if closeErr != nil {
		return RepairReport{}, closeErr
	}
	return RepairReport{
		SegmentID:       rec.TruncatedSegmentID,
		TruncatedOffset: rec.TruncatedFromOffset,
		BytesRemoved:    rec.TruncatedBytes,
		RecordsRemoved:  rec.TruncatedFrames,
		SegmentsRemoved: rec.OrphanSegmentsRemoved,
		NewLastSeq:      rec.LastSeq,
		NewDurableSeq:   rec.DurableSeq,
		IndexesRebuilt:  rec.IndexesRebuilt,
	}, nil
}

// TruncateAfter is an explicit, operator-invoked destructive repair operation that truncates
// the journal to retain only records with Seq <= targetSeq, discarding all records and segments
// after targetSeq, rebuilding derived indexes, and reconciling MANIFEST and checkpoints.
//
// WARNING: TruncateAfter permanently discards all data with Seq > targetSeq, including
// records that were previously acknowledged as durable. Use only when recovering from
// unrecoverable media corruption after targetSeq.
func TruncateAfter(dir string, targetSeq uint64, opts ...Options) (RepairReport, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return RepairReport{}, fmt.Errorf("%w: directory cannot be empty", ErrInvalidArgument)
	}
	cleanDir = filepath.Clean(cleanDir)

	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	normOpts, err := normalizeOptions(rawOpts)
	if err != nil {
		return RepairReport{}, err
	}
	limits := frameLimits{
		maxRecordBytes:  normOpts.MaxRecordBytes,
		maxKeyBytes:     normOpts.MaxKeyBytes,
		maxKindBytes:    normOpts.MaxKindBytes,
		maxHeadersBytes: normOpts.MaxHeadersBytes,
		maxHeaderCount:  normOpts.MaxHeaderCount,
	}

	segDir := filepath.Join(cleanDir, "segments")
	j := &Journal{
		dir:         cleanDir,
		segmentsDir: segDir,
		opts:        normOpts,
		checkpoints: make(map[string]Checkpoint),
	}
	if err := j.acquireLock(); err != nil {
		return RepairReport{}, err
	}
	defer j.releaseLock()

	_ = cleanTempFilesInDir(cleanDir)
	_ = cleanTempFilesInDir(segDir)

	if cps, err := readAndValidateCheckpoints(cleanDir); err == nil {
		j.checkpoints = cps
	}

	segIDs, err := discoverSegmentIDs(segDir)
	if err != nil {
		return RepairReport{}, err
	}

	var report RepairReport
	var keptSegments []*segmentState
	var expectedFirstSeq uint64

	for _, segID := range segIDs {
		segPath := j.segmentFilePath(segID)
		idxPath := j.indexFilePath(segID)
		info, statErr := os.Stat(segPath)
		var origSize int64
		if statErr == nil {
			origSize = info.Size()
		}

		// Scan prefix of segment up to targetSeq.
		segState, stoppedAtTarget, removedRecs, scanErr := scanSegmentUpToSeq(segPath, segID, expectedFirstSeq, targetSeq, limits)
		if scanErr != nil {
			return report, scanErr
		}

		if targetSeq == 0 || (segState.recordCount == 0 && segState.baseSeq > targetSeq) {
			// Entire segment is beyond targetSeq; remove it.
			_ = os.Remove(segPath)
			_ = os.Remove(idxPath)
			report.SegmentsRemoved++
			report.BytesRemoved += origSize
			report.RecordsRemoved += removedRecs
			continue
		}

		if stoppedAtTarget || segState.byteSize < origSize {
			wf, err := os.OpenFile(segPath, os.O_RDWR, 0o600)
			if err != nil {
				return report, fmt.Errorf("journal: open segment %d for truncation: %w", segID, err)
			}
			if err := wf.Truncate(segState.byteSize); err != nil {
				_ = wf.Close()
				return report, fmt.Errorf("journal: truncate segment %d: %w", segID, err)
			}
			_ = wf.Sync()
			_ = wf.Close()
			report.SegmentID = segID
			report.TruncatedOffset = segState.byteSize
			report.BytesRemoved += origSize - segState.byteSize
			report.RecordsRemoved += removedRecs
		}

		if err := writeSegmentIndexFile(idxPath, segState); err != nil {
			return report, fmt.Errorf("journal: rebuild index for segment %d: %w", segID, err)
		}
		report.IndexesRebuilt++
		keptSegments = append(keptSegments, segState)
		expectedFirstSeq = segState.lastSeq + 1

		if segState.lastSeq == targetSeq {
			// Remove all subsequent segments without needing to parse them.
			for _, remID := range segIDs {
				if remID <= segID {
					continue
				}
				remPath := j.segmentFilePath(remID)
				if st, err := os.Stat(remPath); err == nil {
					report.BytesRemoved += st.Size()
				}
				_ = os.Remove(remPath)
				_ = os.Remove(j.indexFilePath(remID))
				report.SegmentsRemoved++
			}
			break
		}
	}

	if len(keptSegments) == 0 {
		j.segments = nil
		j.firstSeq = 0
		j.minRetainedSeq = 0
		j.acceptedSeq = 0
		j.visibleSeq = 0
		j.durableSeq = 0
		if err := j.openNewActiveSegmentLocked(1); err != nil {
			return report, err
		}
		if j.activeFile != nil {
			_ = j.activeFile.Close()
			j.activeFile = nil
		}
		if j.activeIdxFile != nil {
			_ = j.activeIdxFile.Close()
			j.activeIdxFile = nil
		}
		report.SegmentID = j.activeSeg.id
		report.TruncatedOffset = SegmentHeaderSize
		report.IndexesRebuilt++
	} else {
		for i := range keptSegments {
			keptSegments[i].sealed = i < len(keptSegments)-1
		}
		j.segments = keptSegments
		j.activeSeg = keptSegments[len(keptSegments)-1]
		j.firstSeq = keptSegments[0].baseSeq
		j.minRetainedSeq = j.firstSeq
		j.acceptedSeq = j.activeSeg.lastSeq
		j.visibleSeq = j.activeSeg.lastSeq
		j.durableSeq = j.activeSeg.lastSeq
	}

	// Clamp any consumer checkpoints beyond NewDurableSeq.
	checkpointChanged := false
	for cid, cp := range j.checkpoints {
		if cp.Seq > j.durableSeq {
			cp.Seq = j.durableSeq
			cp.UpdatedAt = time.Now().UTC()
			j.checkpoints[cid] = cp
			checkpointChanged = true
		}
	}
	if checkpointChanged {
		_ = j.saveCheckpointsLocked()
	}

	if err := j.writeManifestLocked(); err != nil {
		return report, err
	}

	report.NewLastSeq = j.durableSeq
	report.NewDurableSeq = j.durableSeq
	return report, nil
}

func scanSegmentUpToSeq(
	segPath string,
	expectedSegID uint64,
	expectedFirstSeq uint64,
	targetSeq uint64,
	limits frameLimits,
) (*segmentState, bool, int, error) {
	f, err := os.Open(segPath)
	if err != nil {
		return nil, false, 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, 0, err
	}
	fileSize := info.Size()
	if fileSize < SegmentHeaderSize {
		if targetSeq == 0 {
			return &segmentState{id: expectedSegID, baseSeq: 1, byteSize: SegmentHeaderSize}, true, 0, nil
		}
		return nil, false, 0, &CorruptionError{
			SegmentID: expectedSegID,
			Offset:    0,
			Reason:    "segment header truncated",
			Err:       ErrCorruptJournal,
		}
	}

	var segHdrBuf [SegmentHeaderSize]byte
	if _, err := io.ReadFull(f, segHdrBuf[:]); err != nil {
		return nil, false, 0, err
	}
	_, hdrSegID, baseSeq, err := decodeSegmentHeader(segHdrBuf[:])
	if err != nil {
		return nil, false, 0, err
	}
	if hdrSegID != expectedSegID {
		return nil, false, 0, &CorruptionError{
			SegmentID: expectedSegID,
			Reason:    "segment header ID mismatch",
			Err:       ErrCorruptJournal,
		}
	}
	if expectedFirstSeq > 0 && baseSeq != expectedFirstSeq {
		return nil, false, 0, &CorruptionError{
			SegmentID: expectedSegID,
			Seq:       baseSeq,
			Reason:    fmt.Sprintf("segment base_seq %d != expected %d", baseSeq, expectedFirstSeq),
			Err:       ErrCorruptJournal,
		}
	}

	segState := &segmentState{
		id:          expectedSegID,
		baseSeq:     baseSeq,
		lastSeq:     baseSeq - 1,
		recordCount: 0,
		byteSize:    SegmentHeaderSize,
	}
	if targetSeq < baseSeq {
		return segState, true, 0, nil
	}

	var (
		offset      int64 = SegmentHeaderSize
		expectedSeq       = baseSeq
		hdrBuf      [FrameHeaderSize]byte
		removedRecs int
	)

	for offset < fileSize {
		if expectedSeq > targetSeq {
			// Count remaining valid frames if possible for reporting, then stop.
			remOffset := offset
			for remOffset+FrameHeaderSize <= fileSize {
				if _, err := f.ReadAt(hdrBuf[:], remOffset); err != nil {
					break
				}
				h, _, hErr := parseAndValidateFrameHeader(hdrBuf[:], expectedSegID, remOffset, limits)
				if hErr != nil || remOffset+h.totalFrameSize() > fileSize {
					break
				}
				removedRecs++
				remOffset += h.totalFrameSize()
			}
			return segState, true, removedRecs, nil
		}

		if offset+FrameHeaderSize > fileSize {
			return nil, false, 0, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    offset,
				Seq:       expectedSeq,
				Reason:    fmt.Sprintf("corrupt or truncated frame at seq %d <= targetSeq %d", expectedSeq, targetSeq),
				Err:       ErrCorruptJournal,
			}
		}
		if _, err := f.ReadAt(hdrBuf[:], offset); err != nil {
			return nil, false, 0, err
		}
		hdr, _, hdrErr := parseAndValidateFrameHeader(hdrBuf[:], expectedSegID, offset, limits)
		if hdrErr != nil {
			return nil, false, 0, hdrErr
		}
		if hdr.seq != expectedSeq {
			return nil, false, 0, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    fmt.Sprintf("sequence discontinuity at seq %d (expected %d)", hdr.seq, expectedSeq),
				Err:       ErrCorruptJournal,
			}
		}
		totalFrameBytes := hdr.totalFrameSize()
		if offset+totalFrameBytes > fileSize {
			return nil, false, 0, &CorruptionError{
				SegmentID: expectedSegID,
				Offset:    offset,
				Seq:       hdr.seq,
				Reason:    fmt.Sprintf("truncated frame body at seq %d <= targetSeq %d", hdr.seq, targetSeq),
				Err:       ErrCorruptJournal,
			}
		}
		bodyAndTrailer := make([]byte, int(hdr.bodyAndTrailerSize()))
		if _, err := f.ReadAt(bodyAndTrailer, offset+FrameHeaderSize); err != nil {
			return nil, false, 0, err
		}
		rec, decErr := decodeRecordFromFrame(hdrBuf[:], hdr, bodyAndTrailer, expectedSegID, offset, limits.maxHeaderCount, true)
		if decErr != nil {
			return nil, false, 0, decErr
		}

		segState.index = append(segState.index, indexEntry{
			seq:    hdr.seq,
			offset: offset,
			length: int(totalFrameBytes),
		})
		segState.lastSeq = hdr.seq
		segState.recordCount++
		if segState.firstTime.IsZero() {
			segState.firstTime = rec.Timestamp
		}
		segState.lastTime = rec.Timestamp
		offset += totalFrameBytes
		segState.byteSize = offset
		expectedSeq++
	}

	return segState, false, 0, nil
}
