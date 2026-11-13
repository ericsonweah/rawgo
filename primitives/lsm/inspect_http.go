package lsm

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SSTableInspection reports offline metadata and block-CRC verification status for an SSTable file.
type SSTableInspection struct {
	ID            string `json:"id"`
	Path          string `json:"path"`
	FormatVersion int    `json:"format_version"`
	Level         int    `json:"level"`
	ByteSize      int64  `json:"byte_size"`
	EntryCount    int    `json:"entry_count"`
	BlockCount    int    `json:"block_count"`
	MinKey        string `json:"min_key"`
	MaxKey        string `json:"max_key"`
	MinSeq        uint64 `json:"min_seq"`
	MaxSeq        uint64 `json:"max_seq"`
	InManifest    bool   `json:"in_manifest"`
	CRCValid      bool   `json:"crc_valid"`
	Error         string `json:"error,omitempty"`
}

// DirInspection reports offline diagnostic state for an LSM storage directory without acquiring the writer lock.
type DirInspection struct {
	Dir                 string              `json:"dir"`
	LockFilePresent     bool                `json:"lock_file_present"`
	ManifestPresent     bool                `json:"manifest_present"`
	ManifestValid       bool                `json:"manifest_valid"`
	ManifestGeneration  uint64              `json:"manifest_generation"`
	ManifestNextSSTSeq  uint64              `json:"manifest_next_sst_seq"`
	ManifestMaxSeq      uint64              `json:"manifest_max_seq"`
	ManifestError       string              `json:"manifest_error,omitempty"`
	SSTableCount        int                 `json:"sstable_count"`
	ActiveSSTableCount  int                 `json:"active_sstable_count"`
	OrphanedSSTables    []string            `json:"orphaned_sstables,omitempty"`
	OrphanedTempFiles   []string            `json:"orphaned_temp_files,omitempty"`
	LevelCounts         map[int]int         `json:"level_counts"`
	AllSSTablesCRCValid bool                `json:"all_sstables_crc_valid"`
	SSTables            []SSTableInspection `json:"sstables"`
	WALPresent          bool                `json:"wal_present"`
	WALFormatVersion    int                 `json:"wal_format_version"`
	WALBytes            int64               `json:"wal_bytes"`
	WALValidRecords     int                 `json:"wal_valid_records"`
	WALMaxSeq           uint64              `json:"wal_max_seq"`
	WALTornTailBytes    int64               `json:"wal_torn_tail_bytes"`
	WALCorrupt          bool                `json:"wal_corrupt"`
	WALError            string              `json:"wal_error,omitempty"`
}

// InspectDir performs a non-mutating offline inspection of dir, validating MANIFEST, SSTable block CRCs,
// orphaned files, and WAL records/torn tails without acquiring the directory writer lock.
func InspectDir(dir string) (DirInspection, error) {
	if strings.TrimSpace(dir) == "" {
		return DirInspection{}, errors.New("lsm: directory path is required")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return DirInspection{}, err
	}

	out := DirInspection{
		Dir:                 dir,
		LevelCounts:         make(map[int]int),
		AllSSTablesCRCValid: true,
	}

	var sstNames []string
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		switch {
		case name == "LOCK":
			out.LockFilePresent = true
		case name == "MANIFEST":
			out.ManifestPresent = true
		case name == "wal.log":
			out.WALPresent = true
		case strings.HasSuffix(name, ".tmp"):
			out.OrphanedTempFiles = append(out.OrphanedTempFiles, name)
		case strings.HasSuffix(name, ".sst"):
			sstNames = append(sstNames, name)
		}
	}
	sort.Strings(sstNames)
	sort.Strings(out.OrphanedTempFiles)

	manifestLevels := make(map[string]int)
	if out.ManifestPresent {
		mf, err := readManifestFile(filepath.Join(dir, "MANIFEST"))
		if err != nil {
			out.ManifestValid = false
			out.ManifestError = err.Error()
		} else {
			out.ManifestValid = true
			out.ManifestGeneration = mf.Generation
			out.ManifestNextSSTSeq = mf.NextSSTSeq
			out.ManifestMaxSeq = mf.MaxSeq
			for _, te := range mf.Tables {
				manifestLevels[te.ID] = te.Level
			}
		}
	}

	out.SSTableCount = len(sstNames)
	seenManifestIDs := make(map[string]struct{}, len(manifestLevels))

	for _, name := range sstNames {
		fullPath := filepath.Join(dir, name)
		id := strings.TrimSuffix(name, ".sst")
		inManifest := !out.ManifestPresent
		manifestLvl := 0
		if out.ManifestPresent && out.ManifestValid {
			lvl, ok := manifestLevels[id]
			inManifest = ok
			manifestLvl = lvl
			if ok {
				seenManifestIDs[id] = struct{}{}
			} else {
				out.OrphanedSSTables = append(out.OrphanedSSTables, name)
			}
		}

		sst, err := openSSTable(fullPath, id, nil)
		if err != nil {
			var sz int64
			if st, serr := os.Stat(fullPath); serr == nil {
				sz = st.Size()
			}
			out.AllSSTablesCRCValid = false
			out.SSTables = append(out.SSTables, SSTableInspection{
				ID:         id,
				Path:       fullPath,
				ByteSize:   sz,
				InManifest: inManifest,
				CRCValid:   false,
				Error:      err.Error(),
			})
			continue
		}

		lvl := sst.meta.Level
		if out.ManifestPresent && out.ManifestValid && inManifest {
			lvl = manifestLvl
		}
		crcErr := sst.verifyAllBlocks()
		crcOK := crcErr == nil
		if !crcOK {
			out.AllSSTablesCRCValid = false
		}
		if inManifest {
			out.ActiveSSTableCount++
			out.LevelCounts[lvl]++
		}

		insp := SSTableInspection{
			ID:            id,
			Path:          fullPath,
			FormatVersion: sst.formatVersion,
			Level:         lvl,
			ByteSize:      sst.meta.ByteSize,
			EntryCount:    sst.meta.EntryCount,
			BlockCount:    sst.meta.BlockCount,
			MinKey:        sst.meta.MinKey,
			MaxKey:        sst.meta.MaxKey,
			MinSeq:        sst.meta.MinSeq,
			MaxSeq:        sst.meta.MaxSeq,
			InManifest:    inManifest,
			CRCValid:      crcOK,
		}
		if crcErr != nil {
			insp.Error = crcErr.Error()
		}
		out.SSTables = append(out.SSTables, insp)
		sst.forceCleanup()
	}

	// Detect missing SSTables referenced by MANIFEST
	if out.ManifestPresent && out.ManifestValid {
		for id := range manifestLevels {
			if _, ok := seenManifestIDs[id]; !ok {
				out.ManifestValid = false
				out.ManifestError = "lsm: manifest references missing sstable " + id + ".sst"
				break
			}
		}
	}

	if out.WALPresent {
		walPath := filepath.Join(dir, "wal.log")
		if st, err := os.Stat(walPath); err == nil {
			out.WALBytes = st.Size()
		}
		walRes, err := inspectOrReplayWAL(walPath, true, false)
		out.WALFormatVersion = walRes.formatVersion
		out.WALValidRecords = len(walRes.entries)
		out.WALMaxSeq = walRes.maxSeq
		out.WALTornTailBytes = int64(walRes.tornBytesTrimmed)
		if err != nil {
			out.WALCorrupt = true
			out.WALError = err.Error()
		}
	}

	return out, nil
}

// =============================================================================
// Standalone Engine HTTP Handler
// =============================================================================

type httpPutPayload struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	TTL   string `json:"ttl,omitempty"`
	TTLMs int64  `json:"ttl_ms,omitempty"`
}

type httpScanEntry struct {
	Key               string `json:"key"`
	Value             string `json:"value"`
	SeqNum            uint64 `json:"seq_num"`
	ExpiresAtUnixNano int64  `json:"expires_at_unix_nano,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeHTTPError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrKeyNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrPayloadTooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrEmptyKey):
		status = http.StatusBadRequest
	case errors.Is(err, ErrEngineClosed):
		status = http.StatusServiceUnavailable
	case errors.Is(err, ErrDirLocked):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{
		"error": err.Error(),
	})
}

func parseOptionalTTL(r *http.Request) (time.Duration, error) {
	q := r.URL.Query()
	if rawDur := strings.TrimSpace(q.Get("ttl")); rawDur != "" {
		d, err := time.ParseDuration(rawDur)
		if err != nil || d < 0 {
			return 0, errors.New("lsm: invalid ttl duration")
		}
		return d, nil
	}
	if rawMs := strings.TrimSpace(q.Get("ttl_ms")); rawMs != "" {
		ms, err := strconv.ParseInt(rawMs, 10, 64)
		if err != nil || ms < 0 {
			return 0, errors.New("lsm: invalid ttl_ms parameter")
		}
		return time.Duration(ms) * time.Millisecond, nil
	}
	return 0, nil
}

// HTTPHandler returns a standalone net/http Handler exposing key-value, range scan,
// flush/compaction management, and telemetry endpoints directly from the Engine.
//
// Supported endpoints:
//   - GET    /get?key=...[&raw=1]
//   - PUT    /put?key=...[&ttl=...] (raw body) or JSON {"key":"...","value":"...","ttl_ms":...}
//   - POST   /put?key=...[&ttl=...] (raw body) or JSON {"key":"...","value":"...","ttl_ms":...}
//   - DELETE /delete?key=...
//   - GET    /scan?[prefix=...|start=...&end=...]&limit=...
//   - POST   /flush
//   - POST   /compact
//   - GET    /stats
func (e *Engine) HTTPHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/get", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		key := r.URL.Query().Get("key")
		if err := e.validateMutation([]byte(key), nil, true); err != nil {
			writeHTTPError(w, err)
			return
		}
		val, found, err := e.Get([]byte(key))
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		if !found {
			writeHTTPError(w, ErrKeyNotFound)
			return
		}
		if r.URL.Query().Get("raw") == "1" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(val)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"key":   key,
			"value": string(val),
			"found": true,
		})
	})

	mux.HandleFunc("/put", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			w.Header().Set("Allow", "PUT, POST")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		defer func() { _ = r.Body.Close() }()

		ttl, err := parseOptionalTTL(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		queryKey := r.URL.Query().Get("key")
		if queryKey != "" || r.URL.Query().Has("key") {
			if err := e.validateMutation([]byte(queryKey), nil, true); err != nil {
				writeHTTPError(w, err)
				return
			}
			maxVal := int64(e.opts.MaxValueBytes)
			if maxVal <= 0 {
				maxVal = defaultMaxValueBytes
			}
			val, err := io.ReadAll(io.LimitReader(r.Body, maxVal+1))
			if err != nil {
				writeHTTPError(w, err)
				return
			}
			if int64(len(val)) > maxVal {
				writeHTTPError(w, ErrPayloadTooLarge)
				return
			}
			if err := e.PutWithTTL([]byte(queryKey), val, ttl); err != nil {
				writeHTTPError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":  true,
				"key": queryKey,
			})
			return
		}

		// JSON body mode when ?key= is not in query string
		maxBody := int64(e.opts.MaxKeyBytes+e.opts.MaxValueBytes)*2 + 4096
		if maxBody < 8192 {
			maxBody = 8192
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		if int64(len(rawBody)) > maxBody {
			writeHTTPError(w, ErrPayloadTooLarge)
			return
		}
		trimmed := bytes.TrimSpace(rawBody)
		if len(trimmed) == 0 {
			writeHTTPError(w, ErrEmptyKey)
			return
		}
		var payload httpPutPayload
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "lsm: invalid JSON payload"})
			return
		}
		if payload.TTL != "" {
			d, err := time.ParseDuration(payload.TTL)
			if err != nil || d < 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "lsm: invalid ttl duration"})
				return
			}
			ttl = d
		} else if payload.TTLMs > 0 {
			ttl = time.Duration(payload.TTLMs) * time.Millisecond
		}
		if err := e.PutWithTTL([]byte(payload.Key), []byte(payload.Value), ttl); err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":  true,
			"key": payload.Key,
		})
	})

	mux.HandleFunc("/delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete && r.Method != http.MethodPost {
			w.Header().Set("Allow", "DELETE, POST")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		key := r.URL.Query().Get("key")
		if err := e.Delete([]byte(key)); err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted": true,
			"key":     key,
		})
	})

	mux.HandleFunc("/scan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		q := r.URL.Query()
		limit := 0
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed < 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "lsm: invalid limit parameter"})
				return
			}
			limit = parsed
		}

		var (
			entries []Entry
			err     error
		)
		if prefix := q.Get("prefix"); prefix != "" {
			entries, err = e.ScanPrefix([]byte(prefix), limit)
		} else {
			var startB, endB []byte
			if s := q.Get("start"); s != "" {
				startB = []byte(s)
			}
			if end := q.Get("end"); end != "" {
				endB = []byte(end)
			}
			entries, err = e.Scan(startB, endB, limit)
		}
		if err != nil {
			writeHTTPError(w, err)
			return
		}

		items := make([]httpScanEntry, len(entries))
		for i, ent := range entries {
			items[i] = httpScanEntry{
				Key:               string(ent.Key),
				Value:             string(ent.Value),
				SeqNum:            ent.SeqNum,
				ExpiresAtUnixNano: ent.ExpiresAtUnixNano,
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"count":   len(items),
			"entries": items,
		})
	})

	mux.HandleFunc("/flush", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if err := e.Flush(); err != nil {
			writeHTTPError(w, err)
			return
		}
		st := e.Stats()
		writeJSON(w, http.StatusOK, map[string]any{
			"flushed":       true,
			"flushes_total": st.FlushesTotal,
		})
	})

	mux.HandleFunc("/compact", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if err := e.CompactAll(); err != nil {
			writeHTTPError(w, err)
			return
		}
		st := e.Stats()
		writeJSON(w, http.StatusOK, map[string]any{
			"compacted":         true,
			"compactions_total": st.CompactionsTotal,
		})
	})

	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		writeJSON(w, http.StatusOK, e.Stats())
	})

	return mux
}
