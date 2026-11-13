package tsdb

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// TSDBWALMagic is the 8-byte file header for RawGo TSDB Write-Ahead Logs.
	TSDBWALMagic = "RWTSWAL1"
	// TSDBSnapMagic is the 8-byte file header for RawGo TSDB Gorilla block checkpoints.
	TSDBSnapMagic = "RWTSSNP1"

	walRecSeriesDef uint8 = 1
	walRecSample    uint8 = 2
	walRecRetention uint8 = 3

	maxWALFrameBytes = 16 << 20 // 16 MiB
)

var (
	crc32cTable      = crc32.MakeTable(crc32.Castagnoli)
	activeTSDBDirsMu sync.Mutex
	activeTSDBDirs   = make(map[string]struct{})
)

// WALInspectionReport summarizes offline verification of a TSDB WAL & checkpoint directory.
type WALInspectionReport struct {
	Dir                  string `json:"dir"`
	WALExists            bool   `json:"wal_exists"`
	WALBytes             int64  `json:"wal_bytes"`
	WALValidRecords      int    `json:"wal_valid_records"`
	WALSeriesDefs        int    `json:"wal_series_defs"`
	WALSampleRecords     int    `json:"wal_sample_records"`
	WALRetentionRecords  int    `json:"wal_retention_records"`
	WALTornTailBytes     int64  `json:"wal_torn_tail_bytes"`
	SnapshotExists       bool   `json:"snapshot_exists"`
	SnapshotBytes        int64  `json:"snapshot_bytes"`
	SnapshotSeriesCount  int    `json:"snapshot_series_count"`
	SnapshotChunkCount   int    `json:"snapshot_chunk_count"`
	SnapshotSamplesTotal int    `json:"snapshot_samples_total"`
	CRC32CValid          bool   `json:"crc32c_valid"`
}

type walStore struct {
	dir        string
	cleanDir   string
	policy     SyncPolicy
	batchDur   time.Duration
	lockFile   *os.File
	walFile    *os.File
	bw         *bufio.Writer
	mu         sync.Mutex
	dirtySync  atomic.Bool
	stopCh     chan struct{}
	wg         sync.WaitGroup
	frameScratch []byte

	recordsWritten   atomic.Uint64
	bytesWritten     atomic.Uint64
	checkpoints      atomic.Uint64
	tornBytesTrimmed atomic.Int64
}

func (e *Engine) openWAL(dir string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	cleanDir := filepath.Clean(absDir)
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return err
	}

	activeTSDBDirsMu.Lock()
	if _, busy := activeTSDBDirs[cleanDir]; busy {
		activeTSDBDirsMu.Unlock()
		return ErrWALDirLocked
	}
	lockPath := filepath.Join(cleanDir, "LOCK")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		activeTSDBDirsMu.Unlock()
		return err
	}
	if err := tryLockFile(lf); err != nil {
		_ = lf.Close()
		activeTSDBDirsMu.Unlock()
		return ErrWALDirLocked
	}
	activeTSDBDirs[cleanDir] = struct{}{}
	activeTSDBDirsMu.Unlock()

	releaseLock := func() {
		_ = unlockFile(lf)
		_ = lf.Close()
		activeTSDBDirsMu.Lock()
		delete(activeTSDBDirs, cleanDir)
		activeTSDBDirsMu.Unlock()
	}

	// 1. Load atomic checkpoint.tssnap if present
	snapPath := filepath.Join(cleanDir, "checkpoint.tssnap")
	if _, statErr := os.Stat(snapPath); statErr == nil {
		if err := e.loadSnapshotFile(snapPath); err != nil {
			releaseLock()
			return err
		}
	}

	// 2. Open and replay tsdb.wal (truncating any torn tail record cleanly)
	walPath := filepath.Join(cleanDir, "tsdb.wal")
	var tornTrimmed int64
	if st, statErr := os.Stat(walPath); statErr == nil && st.Size() > 0 {
		trimmed, rErr := e.replayWALFile(walPath)
		if rErr != nil {
			releaseLock()
			return rErr
		}
		tornTrimmed = trimmed
	}

	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		releaseLock()
		return err
	}
	st, err := wf.Stat()
	if err != nil {
		_ = wf.Close()
		releaseLock()
		return err
	}
	if st.Size() == 0 {
		if _, err := wf.Write([]byte(TSDBWALMagic)); err != nil {
			_ = wf.Close()
			releaseLock()
			return err
		}
		if e.opts.SyncPolicy != SyncNone {
			_ = wf.Sync()
		}
	} else {
		if _, err := wf.Seek(0, 2); err != nil {
			_ = wf.Close()
			releaseLock()
			return err
		}
	}

	ws := &walStore{
		dir:      cleanDir,
		cleanDir: cleanDir,
		policy:   e.opts.SyncPolicy,
		batchDur: e.opts.SyncBatchInterval,
		lockFile: lf,
		walFile:  wf,
		bw:       bufio.NewWriterSize(wf, 64<<10),
		stopCh:   make(chan struct{}),
	}
	ws.tornBytesTrimmed.Store(tornTrimmed)

	if ws.policy == SyncBatch {
		ws.wg.Add(1)
		go ws.batchSyncLoop()
	}

	e.wal = ws
	return nil
}

func (w *walStore) batchSyncLoop() {
	defer w.wg.Done()
	ticker := time.NewTicker(w.batchDur)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			if w.dirtySync.Swap(false) {
				w.mu.Lock()
				if w.bw != nil && w.walFile != nil {
					_ = w.bw.Flush()
					_ = w.walFile.Sync()
				}
				w.mu.Unlock()
			}
		}
	}
}

func (w *walStore) close() error {
	close(w.stopCh)
	w.wg.Wait()

	w.mu.Lock()
	var firstErr error
	if w.bw != nil {
		if err := w.bw.Flush(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if w.walFile != nil {
		if w.policy != SyncNone {
			_ = w.walFile.Sync()
		}
		if err := w.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		w.walFile = nil
	}
	if w.lockFile != nil {
		_ = unlockFile(w.lockFile)
		_ = w.lockFile.Close()
		w.lockFile = nil
	}
	w.mu.Unlock()

	activeTSDBDirsMu.Lock()
	delete(activeTSDBDirs, w.cleanDir)
	activeTSDBDirsMu.Unlock()
	return firstErr
}

func encodeSeriesDefPayload(seriesID uint32, metric string, labels map[string]string) []byte {
	keys := make([]string, 0, len(labels))
	size := 1 + 4 + 2 + len(metric) + 2
	for k, v := range labels {
		keys = append(keys, k)
		size += 4 + len(k) + len(v)
	}
	sort.Strings(keys)

	buf := make([]byte, 0, size)
	buf = append(buf, walRecSeriesDef)
	buf = binary.BigEndian.AppendUint32(buf, seriesID)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(metric)))
	buf = append(buf, metric...)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(keys)))
	for _, k := range keys {
		v := labels[k]
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(k)))
		buf = append(buf, k...)
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(v)))
		buf = append(buf, v...)
	}
	return buf
}

func (w *walStore) writePayloadLocked(payload []byte) error {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	binary.BigEndian.PutUint32(hdr[4:8], crc32.Checksum(payload, crc32cTable))
	if _, err := w.bw.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.bw.Write(payload); err != nil {
		return err
	}
	w.recordsWritten.Add(1)
	w.bytesWritten.Add(uint64(8 + len(payload)))
	return nil
}

func (w *walStore) flushLocked() error {
	if err := w.bw.Flush(); err != nil {
		return err
	}
	switch w.policy {
	case SyncAlways:
		return w.walFile.Sync()
	case SyncBatch:
		w.dirtySync.Store(true)
	}
	return nil
}

func (w *walStore) flushAfterWrite() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushLocked()
}

func (w *walStore) appendSeriesDefNoSync(seriesID uint32, metric string, labels map[string]string) error {
	payload := encodeSeriesDefPayload(seriesID, metric, labels)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writePayloadLocked(payload)
}

func (w *walStore) appendSeriesDef(seriesID uint32, metric string, labels map[string]string) error {
	payload := encodeSeriesDefPayload(seriesID, metric, labels)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.writePayloadLocked(payload); err != nil {
		return err
	}
	return w.flushLocked()
}

func (w *walStore) appendSampleNoSync(seriesID uint32, timestampMs int64, value float64) error {
	var payload [21]byte
	payload[0] = walRecSample
	binary.BigEndian.PutUint32(payload[1:5], seriesID)
	binary.BigEndian.PutUint64(payload[5:13], uint64(timestampMs))
	binary.BigEndian.PutUint64(payload[13:21], math.Float64bits(value))
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writePayloadLocked(payload[:])
}

func (w *walStore) appendSample(seriesID uint32, timestampMs int64, value float64) error {
	var payload [21]byte
	payload[0] = walRecSample
	binary.BigEndian.PutUint32(payload[1:5], seriesID)
	binary.BigEndian.PutUint64(payload[5:13], uint64(timestampMs))
	binary.BigEndian.PutUint64(payload[13:21], math.Float64bits(value))
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.writePayloadLocked(payload[:]); err != nil {
		return err
	}
	return w.flushLocked()
}

func (w *walStore) appendRetention(cutoffMs int64) error {
	var payload [9]byte
	payload[0] = walRecRetention
	binary.BigEndian.PutUint64(payload[1:9], uint64(cutoffMs))
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.writePayloadLocked(payload[:]); err != nil {
		return err
	}
	return w.flushLocked()
}

func decodeSeriesDefPayload(payload []byte) (uint32, string, map[string]string, error) {
	if len(payload) < 9 {
		return 0, "", nil, ErrCorruptWAL
	}
	seriesID := binary.BigEndian.Uint32(payload[1:5])
	mLen := int(binary.BigEndian.Uint16(payload[5:7]))
	pos := 7
	if pos+mLen+2 > len(payload) {
		return 0, "", nil, ErrCorruptWAL
	}
	metric := string(payload[pos : pos+mLen])
	pos += mLen
	lblCount := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
	pos += 2
	labels := make(map[string]string, lblCount)
	for i := 0; i < lblCount; i++ {
		if pos+2 > len(payload) {
			return 0, "", nil, ErrCorruptWAL
		}
		kLen := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
		pos += 2
		if pos+kLen+2 > len(payload) {
			return 0, "", nil, ErrCorruptWAL
		}
		k := string(payload[pos : pos+kLen])
		pos += kLen
		vLen := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
		pos += 2
		if pos+vLen > len(payload) {
			return 0, "", nil, ErrCorruptWAL
		}
		v := string(payload[pos : pos+vLen])
		pos += vLen
		labels[k] = v
	}
	if pos != len(payload) {
		return 0, "", nil, ErrCorruptWAL
	}
	return seriesID, metric, labels, nil
}

func (e *Engine) replayWALFile(walPath string) (int64, error) {
	data, err := os.ReadFile(walPath)
	if err != nil {
		return 0, err
	}
	if len(data) < len(TSDBWALMagic) || string(data[:len(TSDBWALMagic)]) != TSDBWALMagic {
		return 0, ErrCorruptWAL
	}

	byID := make(map[uint32]*timeSeries, len(e.seriesByKey))
	for _, ts := range e.seriesByKey {
		byID[ts.SeriesID] = ts
	}

	offset := len(TSDBWALMagic)
	var tornBytes int64

	for offset < len(data) {
		if offset+8 > len(data) {
			tornBytes = int64(len(data) - offset)
			break
		}
		pLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		expCRC := binary.BigEndian.Uint32(data[offset+4 : offset+8])
		if pLen <= 0 || pLen > maxWALFrameBytes {
			if offset+8+pLen > len(data) || pLen < 0 {
				tornBytes = int64(len(data) - offset)
				break
			}
			return 0, ErrCorruptWAL
		}
		if offset+8+pLen > len(data) {
			tornBytes = int64(len(data) - offset)
			break
		}
		payload := data[offset+8 : offset+8+pLen]
		actCRC := crc32.Checksum(payload, crc32cTable)
		if actCRC != expCRC {
			// If this is the final record at EOF, treat as a crash-interrupted torn tail;
			// if more bytes follow mid-log, report corrupt WAL rather than masking bitrot.
			if offset+8+pLen == len(data) {
				tornBytes = int64(len(data) - offset)
				break
			}
			return 0, ErrCorruptWAL
		}

		switch payload[0] {
		case walRecSeriesDef:
			sid, metric, lbls, dErr := decodeSeriesDefPayload(payload)
			if dErr != nil {
				return 0, dErr
			}
			sKey, normLabels := canonicalSeriesKey(metric, lbls)
			// Bypass MaxSeries cap only if series already existed; enforce if configured
			ts, _, rErr := e.registerSeriesLocked(sKey, metric, normLabels, sid)
			if rErr != nil {
				return 0, rErr
			}
			byID[ts.SeriesID] = ts

		case walRecSample:
			if len(payload) != 21 {
				return 0, ErrCorruptWAL
			}
			sid := binary.BigEndian.Uint32(payload[1:5])
			tsMs := int64(binary.BigEndian.Uint64(payload[5:13]))
			val := math.Float64frombits(binary.BigEndian.Uint64(payload[13:21]))
			ts := byID[sid]
			if ts == nil {
				return 0, fmt.Errorf("%w: sample references unknown seriesID %d", ErrCorruptWAL, sid)
			}
			e.appendSampleToSeriesLocked(ts, tsMs, val)
			e.samplesIngested.Add(1)

		case walRecRetention:
			if len(payload) != 9 {
				return 0, ErrCorruptWAL
			}
			cutoffMs := int64(binary.BigEndian.Uint64(payload[1:9]))
			e.applyRetentionLocked(cutoffMs)

		default:
			return 0, ErrCorruptWAL
		}

		offset += 8 + pLen
	}

	if tornBytes > 0 {
		if tErr := os.Truncate(walPath, int64(offset)); tErr != nil {
			return 0, tErr
		}
	}
	return tornBytes, nil
}

// Checkpoint seals active buffers into GorillaChunks, writes an atomic CRC32C-verified checkpoint.tssnap,
// and compacts tsdb.wal so subsequent recoveries start from compressed blocks.
func (e *Engine) Checkpoint() error {
	if e.closed.Load() {
		return ErrEngineClosed
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wal == nil {
		return errors.New("tsdb: Checkpoint requires an Engine opened with Options.WALDir")
	}

	// Seal active in-memory samples into compressed GorillaChunks
	for _, ts := range e.seriesByKey {
		if len(ts.Samples) > 0 {
			ts.Chunks = append(ts.Chunks, EncodeGorillaChunk(ts.Samples))
			ts.Samples = nil
		}
	}
	if e.keysDirty {
		sort.Strings(e.sortedSeriesKeys)
		e.keysDirty = false
	}

	// Serialize RWTSSNP1 binary image
	buf := make([]byte, 0, 4096)
	buf = append(buf, TSDBSnapMagic...)
	buf = binary.BigEndian.AppendUint32(buf, 1) // schema v1
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(e.sortedSeriesKeys)))

	for _, sKey := range e.sortedSeriesKeys {
		ts := e.seriesByKey[sKey]
		buf = binary.BigEndian.AppendUint32(buf, ts.SeriesID)
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(ts.MetricName)))
		buf = append(buf, ts.MetricName...)

		lKeys := make([]string, 0, len(ts.Labels))
		for k := range ts.Labels {
			lKeys = append(lKeys, k)
		}
		sort.Strings(lKeys)
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(lKeys)))
		for _, k := range lKeys {
			v := ts.Labels[k]
			buf = binary.BigEndian.AppendUint16(buf, uint16(len(k)))
			buf = append(buf, k...)
			buf = binary.BigEndian.AppendUint16(buf, uint16(len(v)))
			buf = append(buf, v...)
		}

		if ts.hasLast {
			buf = append(buf, 1)
			buf = binary.BigEndian.AppendUint64(buf, uint64(ts.lastSample.TimestampMs))
			buf = binary.BigEndian.AppendUint64(buf, math.Float64bits(ts.lastSample.Value))
		} else {
			buf = append(buf, 0)
			buf = binary.BigEndian.AppendUint64(buf, 0)
			buf = binary.BigEndian.AppendUint64(buf, 0)
		}

		buf = binary.BigEndian.AppendUint32(buf, uint32(len(ts.Chunks)))
		for _, ch := range ts.Chunks {
			buf = binary.BigEndian.AppendUint32(buf, uint32(ch.Count))
			buf = binary.BigEndian.AppendUint64(buf, uint64(ch.MinTimestamp))
			buf = binary.BigEndian.AppendUint64(buf, uint64(ch.MaxTimestamp))
			buf = binary.BigEndian.AppendUint32(buf, uint32(len(ch.Data)))
			buf = append(buf, ch.Data...)
		}
	}
	snapCRC := crc32.Checksum(buf, crc32cTable)
	buf = binary.BigEndian.AppendUint32(buf, snapCRC)

	tmpPath := filepath.Join(e.wal.dir, "checkpoint.tssnap.tmp")
	finalPath := filepath.Join(e.wal.dir, "checkpoint.tssnap")
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := tf.Write(buf); err != nil {
		_ = tf.Close()
		return err
	}
	if e.wal.policy != SyncNone {
		if err := tf.Sync(); err != nil {
			_ = tf.Close()
			return err
		}
	}
	if err := tf.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}

	// Reset tsdb.wal to header + compact series dictionary so post-checkpoint samples remain 29B frames
	e.wal.mu.Lock()
	defer e.wal.mu.Unlock()
	_ = e.wal.bw.Flush()
	if err := e.wal.walFile.Truncate(0); err != nil {
		return err
	}
	if _, err := e.wal.walFile.Seek(0, 0); err != nil {
		return err
	}
	e.wal.bw.Reset(e.wal.walFile)
	if _, err := e.wal.bw.Write([]byte(TSDBWALMagic)); err != nil {
		return err
	}
	for _, sKey := range e.sortedSeriesKeys {
		ts := e.seriesByKey[sKey]
		payload := encodeSeriesDefPayload(ts.SeriesID, ts.MetricName, ts.Labels)
		if err := e.wal.writePayloadLocked(payload); err != nil {
			return err
		}
	}
	if err := e.wal.bw.Flush(); err != nil {
		return err
	}
	if e.wal.policy != SyncNone {
		if err := e.wal.walFile.Sync(); err != nil {
			return err
		}
	}
	e.wal.checkpoints.Add(1)
	return nil
}

func (e *Engine) loadSnapshotFile(snapPath string) error {
	data, err := os.ReadFile(snapPath)
	if err != nil {
		return err
	}
	if len(data) < 20 || string(data[0:8]) != TSDBSnapMagic {
		return ErrCorruptSnapshot
	}
	ver := binary.BigEndian.Uint32(data[8:12])
	if ver != 1 {
		return ErrCorruptSnapshot
	}
	expCRC := binary.BigEndian.Uint32(data[len(data)-4:])
	actCRC := crc32.Checksum(data[:len(data)-4], crc32cTable)
	if actCRC != expCRC {
		return ErrCorruptSnapshot
	}

	body := data[:len(data)-4]
	seriesCount := int(binary.BigEndian.Uint32(body[12:16]))
	pos := 16

	for i := 0; i < seriesCount; i++ {
		if pos+6 > len(body) {
			return ErrCorruptSnapshot
		}
		sid := binary.BigEndian.Uint32(body[pos : pos+4])
		mLen := int(binary.BigEndian.Uint16(body[pos+4 : pos+6]))
		pos += 6
		if pos+mLen+2 > len(body) {
			return ErrCorruptSnapshot
		}
		metric := string(body[pos : pos+mLen])
		pos += mLen
		lCount := int(binary.BigEndian.Uint16(body[pos : pos+2]))
		pos += 2
		lbls := make(map[string]string, lCount)
		for j := 0; j < lCount; j++ {
			if pos+2 > len(body) {
				return ErrCorruptSnapshot
			}
			kLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
			pos += 2
			if pos+kLen+2 > len(body) {
				return ErrCorruptSnapshot
			}
			k := string(body[pos : pos+kLen])
			pos += kLen
			vLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
			pos += 2
			if pos+vLen > len(body) {
				return ErrCorruptSnapshot
			}
			v := string(body[pos : pos+vLen])
			pos += vLen
			lbls[k] = v
		}

		if pos+21 > len(body) {
			return ErrCorruptSnapshot
		}
		hasLast := body[pos] == 1
		lastTS := int64(binary.BigEndian.Uint64(body[pos+1 : pos+9]))
		lastVal := math.Float64frombits(binary.BigEndian.Uint64(body[pos+9 : pos+17]))
		chCount := int(binary.BigEndian.Uint32(body[pos+17 : pos+21]))
		pos += 21

		sKey, normLabels := canonicalSeriesKey(metric, lbls)
		ts, _, rErr := e.registerSeriesLocked(sKey, metric, normLabels, sid)
		if rErr != nil {
			return rErr
		}
		ts.hasLast = hasLast
		if hasLast {
			ts.lastSample = Sample{TimestampMs: lastTS, Value: lastVal}
		}

		chunks := make([]GorillaChunk, 0, chCount)
		for c := 0; c < chCount; c++ {
			if pos+24 > len(body) {
				return ErrCorruptSnapshot
			}
			cnt := int(binary.BigEndian.Uint32(body[pos : pos+4]))
			minT := int64(binary.BigEndian.Uint64(body[pos+4 : pos+12]))
			maxT := int64(binary.BigEndian.Uint64(body[pos+12 : pos+20]))
			dLen := int(binary.BigEndian.Uint32(body[pos+20 : pos+24]))
			pos += 24
			if dLen < 0 || pos+dLen > len(body) {
				return ErrCorruptSnapshot
			}
			cData := make([]byte, dLen)
			copy(cData, body[pos:pos+dLen])
			pos += dLen
			chunks = append(chunks, GorillaChunk{
				Count:        cnt,
				MinTimestamp: minT,
				MaxTimestamp: maxT,
				Data:         cData,
			})
			e.samplesIngested.Add(uint64(cnt))
		}
		ts.Chunks = chunks
	}
	if pos != len(body) {
		return ErrCorruptSnapshot
	}
	return nil
}

// InspectWALDir performs a non-mutating, lock-free offline integrity check of a TSDB WAL & snapshot directory.
func InspectWALDir(dir string) (WALInspectionReport, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return WALInspectionReport{}, err
	}
	cleanDir := filepath.Clean(absDir)
	rep := WALInspectionReport{
		Dir:         cleanDir,
		CRC32CValid: true,
	}

	snapPath := filepath.Join(cleanDir, "checkpoint.tssnap")
	if st, sErr := os.Stat(snapPath); sErr == nil {
		rep.SnapshotExists = true
		rep.SnapshotBytes = st.Size()
		tmpEng := NewEngine()
		if lErr := tmpEng.loadSnapshotFile(snapPath); lErr != nil {
			rep.CRC32CValid = false
			return rep, lErr
		}
		rep.SnapshotSeriesCount = len(tmpEng.seriesByKey)
		for _, ts := range tmpEng.seriesByKey {
			rep.SnapshotChunkCount += len(ts.Chunks)
			for _, ch := range ts.Chunks {
				rep.SnapshotSamplesTotal += ch.Count
			}
		}
	}

	walPath := filepath.Join(cleanDir, "tsdb.wal")
	if st, wErr := os.Stat(walPath); wErr == nil {
		rep.WALExists = true
		rep.WALBytes = st.Size()
		data, rErr := os.ReadFile(walPath)
		if rErr != nil {
			return rep, rErr
		}
		if len(data) < len(TSDBWALMagic) || string(data[:len(TSDBWALMagic)]) != TSDBWALMagic {
			rep.CRC32CValid = false
			return rep, ErrCorruptWAL
		}
		offset := len(TSDBWALMagic)
		for offset < len(data) {
			if offset+8 > len(data) {
				rep.WALTornTailBytes = int64(len(data) - offset)
				break
			}
			pLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
			expCRC := binary.BigEndian.Uint32(data[offset+4 : offset+8])
			if pLen <= 0 || pLen > maxWALFrameBytes {
				if offset+8+pLen > len(data) || pLen < 0 {
					rep.WALTornTailBytes = int64(len(data) - offset)
					break
				}
				rep.CRC32CValid = false
				return rep, ErrCorruptWAL
			}
			if offset+8+pLen > len(data) {
				rep.WALTornTailBytes = int64(len(data) - offset)
				break
			}
			payload := data[offset+8 : offset+8+pLen]
			if crc32.Checksum(payload, crc32cTable) != expCRC {
				if offset+8+pLen == len(data) {
					rep.WALTornTailBytes = int64(len(data) - offset)
					break
				}
				rep.CRC32CValid = false
				return rep, ErrCorruptWAL
			}
			rep.WALValidRecords++
			switch payload[0] {
			case walRecSeriesDef:
				rep.WALSeriesDefs++
			case walRecSample:
				rep.WALSampleRecords++
			case walRecRetention:
				rep.WALRetentionRecords++
			default:
				rep.CRC32CValid = false
				return rep, ErrCorruptWAL
			}
			offset += 8 + pLen
		}
	}
	return rep, nil
}
