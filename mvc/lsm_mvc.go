package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/lsm"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// LSMManager integrates primitives/lsm v0.2.0 (RGLSMWL2 Castagnoli CRC32C WAL, single-writer LOCK fencing,
// crash-safe MANIFEST, block-indexed v2 SSTables with sharded LRU decoded-block cache, 64-bit Kirsch-Mitzenmacher
// Bloom filters, streaming k-way merge iterators, and MVCC point-in-time Snapshots) with store.DB and app.Cache.
type LSMManager struct {
	mu      sync.RWMutex
	app     *App
	Engine  *lsm.Engine
	Dir     string
	tempDir string
}

func (app *App) configureLSMIntegration() error {
	ctx := context.Background()
	if app.DB != nil {
		_ = app.DB.EnsureLSMTables(ctx)
	}
	dir := ""
	tempDir := ""
	if strings.TrimSpace(app.DataDir) != "" {
		dir = filepath.Join(app.DataDir, "lsm")
	} else {
		tmp, err := os.MkdirTemp("", "rawgo-lsm-*")
		if err != nil {
			return err
		}
		dir = tmp
		tempDir = tmp
	}
	eng, err := lsm.Open(lsm.Options{
		Dir:                    dir,
		MemTableFlushThreshold: 64 * 1024,
		BlockKeys:              16,
		L0CompactionTrigger:    4,
		MaxLevels:              4,
		LevelMultiplier:        4,
		BloomBitsPerKey:        10,
	})
	if err != nil {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
		return err
	}
	mgr := &LSMManager{
		app:     app,
		Engine:  eng,
		Dir:     dir,
		tempDir: tempDir,
	}
	app.LSM = mgr
	app.registerLSMRoutes()
	return nil
}

// Close flushes and closes the underlying LSM Engine (releasing the directory LOCK)
// and removes any ephemeral temporary directory created when app.DataDir was empty.
func (m *LSMManager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var firstErr error
	if m.Engine != nil {
		firstErr = m.Engine.Close()
	}
	if m.tempDir != "" {
		_ = os.RemoveAll(m.tempDir)
		m.tempDir = ""
	}
	return firstErr
}

// NewSnapshot captures a consistent point-in-time MVCC read snapshot of the LSM Engine.
func (m *LSMManager) NewSnapshot() *lsm.Snapshot {
	if m == nil || m.Engine == nil {
		return nil
	}
	return m.Engine.NewSnapshot()
}

// Inspect performs a non-mutating diagnostic verification of MANIFEST, SSTable CRCs, and WAL state.
func (m *LSMManager) Inspect() (lsm.DirInspection, error) {
	if m == nil || strings.TrimSpace(m.Dir) == "" {
		return lsm.DirInspection{}, errors.New("lsm: manager directory is not configured")
	}
	return lsm.InspectDir(m.Dir)
}

// Put writes a key-value pair into the LSM-Tree, mirrors the key into store.DB's _rawgo_lsm_kv table,
// and updates app.Cache for read-through acceleration.
func (m *LSMManager) Put(ctx context.Context, key string, value []byte) error {
	if err := m.Engine.Put([]byte(key), value); err != nil {
		return err
	}
	st := m.Engine.Stats()
	if m.app != nil && m.app.DB != nil {
		_ = m.app.DB.PutLSMKeyValue(ctx, store.LSMKVRecord{
			Key:       key,
			Value:     string(value),
			SeqNum:    st.SeqNum,
			UpdatedAt: time.Now().UTC(),
		})
	}
	if m.app != nil && m.app.Cache != nil {
		_ = m.app.Cache.Set(ctx, "lsm:"+key, string(value), 10*time.Minute)
	}
	return nil
}

// PutWithTTL writes a key-value pair with a TTL into the LSM-Tree and mirrors to store.DB and app.Cache.
func (m *LSMManager) PutWithTTL(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := m.Engine.PutWithTTL([]byte(key), value, ttl); err != nil {
		return err
	}
	st := m.Engine.Stats()
	if m.app != nil && m.app.DB != nil {
		_ = m.app.DB.PutLSMKeyValue(ctx, store.LSMKVRecord{
			Key:       key,
			Value:     string(value),
			SeqNum:    st.SeqNum,
			UpdatedAt: time.Now().UTC(),
		})
	}
	if m.app != nil && m.app.Cache != nil && ttl > 0 {
		_ = m.app.Cache.Set(ctx, "lsm:"+key, string(value), ttl)
	}
	return nil
}

// Delete writes a tombstone into the LSM-Tree and invalidates app.Cache.
func (m *LSMManager) Delete(ctx context.Context, key string) error {
	if err := m.Engine.Delete([]byte(key)); err != nil {
		return err
	}
	st := m.Engine.Stats()
	if m.app != nil && m.app.DB != nil {
		_ = m.app.DB.PutLSMKeyValue(ctx, store.LSMKVRecord{
			Key:       key,
			Value:     "",
			SeqNum:    st.SeqNum,
			UpdatedAt: time.Now().UTC(),
		})
	}
	if m.app != nil && m.app.Cache != nil {
		_ = m.app.Cache.Delete(ctx, "lsm:"+key)
	}
	return nil
}

// Get retrieves the latest visible value for key from the LSM-Tree (checking MemTable then SSTables with Bloom filters).
func (m *LSMManager) Get(ctx context.Context, key string) ([]byte, bool, error) {
	val, ok, err := m.Engine.Get([]byte(key))
	if err != nil {
		return nil, false, err
	}
	if ok && m.app != nil && m.app.Cache != nil {
		_ = m.app.Cache.Set(ctx, "lsm:"+key, string(val), 10*time.Minute)
	}
	return val, ok, nil
}

// Flush flushes the active MemTable to an L0 SSTable and records the SSTable manifest in store.DB.
func (m *LSMManager) Flush(ctx context.Context) error {
	if err := m.Engine.Flush(); err != nil {
		return err
	}
	m.syncManifestToStore(ctx)
	m.broadcastLive("lsm.flushed", m.Engine.Stats())
	return nil
}

// CompactAll triggers leveled compaction across L0..Ln and records updated SSTable manifests in store.DB.
func (m *LSMManager) CompactAll(ctx context.Context) error {
	if err := m.Engine.CompactAll(); err != nil {
		return err
	}
	m.syncManifestToStore(ctx)
	m.broadcastLive("lsm.compacted", m.Engine.Stats())
	return nil
}

// Scan returns ordered entries in [startKey, endKey).
func (m *LSMManager) Scan(startKey, endKey string, limit int) ([]lsm.Entry, error) {
	return m.Engine.Scan([]byte(startKey), []byte(endKey), limit)
}

// ScanPrefix returns ordered entries matching prefix.
func (m *LSMManager) ScanPrefix(prefix string, limit int) ([]lsm.Entry, error) {
	return m.Engine.ScanPrefix([]byte(prefix), limit)
}

// Stats returns live LSM-Tree engine telemetry including Bloom filter, block cache, and compaction counters.
func (m *LSMManager) Stats() lsm.Stats {
	return m.Engine.Stats()
}

func (m *LSMManager) syncManifestToStore(ctx context.Context) {
	if m.app == nil || m.app.DB == nil {
		return
	}
	st := m.Engine.Stats()
	for _, lvl := range st.Levels {
		for _, meta := range lvl {
			_ = m.app.DB.SaveLSMManifestEntry(ctx, store.LSMManifestRecord{
				SSTableID:  meta.ID,
				Level:      meta.Level,
				MinKey:     meta.MinKey,
				MaxKey:     meta.MaxKey,
				MaxSeq:     meta.MaxSeq,
				EntryCount: meta.EntryCount,
				ByteSize:   meta.ByteSize,
				CreatedAt:  time.Now().UTC(),
			})
		}
	}
}

func (m *LSMManager) broadcastLive(eventName string, payload any) {
	if m.app == nil {
		return
	}
	ctx := context.Background()
	if m.app.Events != nil {
		_ = m.app.Events.Publish(ctx, event.Event{
			Name:    eventName,
			Payload: payload,
		})
	}
	m.app.PublishLiveEnvelope(ctx, "lsm", eventName, "lsm", payload)
}

func mapLSMErrStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, lsm.ErrPayloadTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, lsm.ErrEngineClosed):
		return http.StatusServiceUnavailable
	default:
		return fallback
	}
}

func (app *App) registerLSMRoutes() {
	if app == nil || app.Router == nil || app.LSM == nil {
		return
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"stats": app.LSM.Stats(),
		})
	}
	inspectHandler := func(w http.ResponseWriter, r *http.Request) {
		insp, err := app.LSM.Inspect()
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"inspection": insp,
		})
	}
	putHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key   string `json:"key"`
			Value string `json:"value"`
			TTLMs int64  `json:"ttl_ms"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		var err error
		if req.TTLMs > 0 {
			err = app.LSM.PutWithTTL(r.Context(), req.Key, []byte(req.Value), time.Duration(req.TTLMs)*time.Millisecond)
		} else {
			err = app.LSM.Put(r.Context(), req.Key, []byte(req.Value))
		}
		if err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusBadRequest), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "key": req.Key, "stats": app.LSM.Stats()})
	}
	getHandler := func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.URL.Query().Get("key"))
		val, found, err := app.LSM.Get(r.Context(), key)
		if err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusInternalServerError), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"key":   key,
			"found": found,
			"value": string(val),
			"stats": app.LSM.Stats(),
		})
	}
	deleteHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key string `json:"key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := app.LSM.Delete(r.Context(), req.Key); err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusBadRequest), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": req.Key})
	}
	flushHandler := func(w http.ResponseWriter, r *http.Request) {
		if err := app.LSM.Flush(r.Context()); err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusInternalServerError), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": app.LSM.Stats()})
	}
	compactHandler := func(w http.ResponseWriter, r *http.Request) {
		if err := app.LSM.CompactAll(r.Context()); err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusInternalServerError), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": app.LSM.Stats()})
	}
	scanHandler := func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		startKey := r.URL.Query().Get("start")
		endKey := r.URL.Query().Get("end")
		var items []lsm.Entry
		var err error
		if prefix != "" {
			items, err = app.LSM.ScanPrefix(prefix, 100)
		} else {
			items, err = app.LSM.Scan(startKey, endKey, 100)
		}
		if err != nil {
			_ = rawhttp.JSON(w, mapLSMErrStatus(err, http.StatusInternalServerError), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		out := make([]map[string]string, len(items))
		for i, kv := range items {
			out[i] = map[string]string{"key": string(kv.Key), "value": string(kv.Value)}
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"count": len(out),
			"items": out,
		})
	}

	for _, prefix := range []string{"/_rawgo/lsm", "/api/lsm"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Get(prefix+"/inspect", inspectHandler)
		app.Router.Post(prefix+"/put", putHandler)
		app.Router.Get(prefix+"/get", getHandler)
		app.Router.Post(prefix+"/delete", deleteHandler)
		app.Router.Post(prefix+"/flush", flushHandler)
		app.Router.Post(prefix+"/compact", compactHandler)
		app.Router.Get(prefix+"/scan", scanHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("lsm.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{"ok": true, "stats": app.LSM.Stats()})
		})
		app.UnifiedServer.TCP().Route("LSM.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{"ok": true, "stats": app.LSM.Stats()})
		})
		app.UnifiedServer.UDP().Route("LSM.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "stats": app.LSM.Stats()})
		})
	}
}
