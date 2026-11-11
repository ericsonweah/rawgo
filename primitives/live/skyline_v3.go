package live

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ============================================================================
// Frontier 1A: Memory-Bounded LiveStream[T] (O(1) Server Memory Retention)
// ============================================================================

// StreamInsertOptions configures a keyed stream insertion or update.
type StreamInsertOptions struct {
	// Prepend inserts the item at the beginning of the stream container instead of appending.
	Prepend bool
	// Limit bounds the maximum number of DOM children retained inside the stream container
	// in the browser (pruning oldest items from the opposite end when > 0).
	Limit int
}

// LiveStream manages a server-memory-bounded collection stream (inspired by Phoenix LiveView Streams).
// Items inserted into a LiveStream are rendered immediately into transient StreamEffect operations
// and drained at the end of the turn, retaining zero item slices in component state or snapshots.
type LiveStream[T any] struct {
	targetSelector string
	idFn           func(T) string
	renderFn       func(T) HTML
	defaultLimit   int
}

// NewLiveStream constructs a memory-bounded LiveStream targeting targetSelector (e.g. "#audit-feed").
func NewLiveStream[T any](targetSelector string, idFn func(T) string, renderFn func(T) HTML, defaultLimit int) *LiveStream[T] {
	return &LiveStream[T]{
		targetSelector: targetSelector,
		idFn:           idFn,
		renderFn:       renderFn,
		defaultLimit:   defaultLimit,
	}
}

// Insert renders item and queues an O(1) keyed upsert/append/prepend StreamEffect on base.
func (s *LiveStream[T]) Insert(base *ComponentBase, item T, opts ...StreamInsertOptions) {
	if s == nil || base == nil || s.idFn == nil || s.renderFn == nil {
		return
	}
	var opt StreamInsertOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	limit := opt.Limit
	if limit <= 0 {
		limit = s.defaultLimit
	}
	itemID := s.idFn(item)
	rendered := s.renderFn(item)
	base.StreamInsert(s.targetSelector, itemID, rendered, opt.Prepend, limit)
}

// InsertBatch renders multiple items in order and queues O(1) StreamEffects on base.
func (s *LiveStream[T]) InsertBatch(base *ComponentBase, items []T, opts ...StreamInsertOptions) {
	for _, it := range items {
		s.Insert(base, it, opts...)
	}
}

// Delete removes the DOM node matching itemID from the browser stream container.
func (s *LiveStream[T]) Delete(base *ComponentBase, itemID string) {
	if s == nil || base == nil {
		return
	}
	base.StreamDelete(s.targetSelector, itemID)
}

// Reset clears the stream container and optionally populates it with initial items.
func (s *LiveStream[T]) Reset(base *ComponentBase, items []T, limit int) {
	if s == nil || base == nil {
		return
	}
	if limit <= 0 {
		limit = s.defaultLimit
	}
	var buf strings.Builder
	if s.renderFn != nil {
		for _, it := range items {
			buf.WriteString(string(s.renderFn(it)))
		}
	}
	base.StreamReset(s.targetSelector, HTML(buf.String()), limit)
}

// StreamInsert queues a keyed stream item insertion or in-place update inside targetSelector
// without retaining the item in component state. If an element with id/data-stream-id matching
// itemID already exists inside targetSelector, the client morphs it in place; otherwise it
// appends or prepends it and enforces limit (if > 0).
func (b *ComponentBase) StreamInsert(targetSelector, itemID string, itemHTML HTML, prepend bool, limit int) {
	if targetSelector == "" {
		return
	}
	mode := "append"
	if prepend {
		mode = "prepend"
	}
	b.mu.Lock()
	b.effects.Streams = append(b.effects.Streams, StreamEffect{
		Target: targetSelector,
		HTML:   string(itemHTML),
		Mode:   mode,
		ItemID: sanitizeDOMID(itemID),
		Limit:  limit,
	})
	b.mu.Unlock()
}

// StreamDelete queues removal of a keyed item inside targetSelector by its itemID.
func (b *ComponentBase) StreamDelete(targetSelector, itemID string) {
	if targetSelector == "" || itemID == "" {
		return
	}
	b.mu.Lock()
	b.effects.Streams = append(b.effects.Streams, StreamEffect{
		Target: targetSelector,
		Mode:   "delete",
		ItemID: sanitizeDOMID(itemID),
	})
	b.mu.Unlock()
}

// StreamReset replaces all children of targetSelector with itemsHTML and enforces limit (if > 0).
func (b *ComponentBase) StreamReset(targetSelector string, itemsHTML HTML, limit int) {
	if targetSelector == "" {
		return
	}
	b.mu.Lock()
	b.effects.Streams = append(b.effects.Streams, StreamEffect{
		Target: targetSelector,
		HTML:   string(itemsHTML),
		Mode:   "replace",
		Limit:  limit,
	})
	b.mu.Unlock()
}

// ============================================================================
// Frontier 1B: Chunked & Resumable Live Uploads (SHA-256 Verified)
// ============================================================================

// ChunkedUploadStatus reports the resumable progress of an in-flight chunked upload.
type ChunkedUploadStatus struct {
	UploadID       string        `json:"uploadId"`
	FileName       string        `json:"fileName"`
	ContentType    string        `json:"contentType"`
	TotalBytes     int64         `json:"totalBytes"`
	ReceivedBytes  int64         `json:"receivedBytes"`
	NextChunkIndex int           `json:"nextChunkIndex"`
	ProgressPct    float64       `json:"progressPct"`
	Completed      bool          `json:"completed"`
	File           *UploadedFile `json:"file,omitempty"`
}

type chunkedUploadSession struct {
	uploadID       string
	sessionID      string
	fileName       string
	contentType    string
	totalBytes     int64
	nextChunkIndex int
	buf            bytes.Buffer
	createdAt      time.Time
	updatedAt      time.Time
	expiresAt      time.Time
}

// ChunkedUploadRegistry coordinates bounded, resumable multi-chunk uploads per session.
type ChunkedUploadRegistry struct {
	mu            sync.Mutex
	maxFileSize   int64
	maxTotalBytes int64
	allowedMIMEs  []string
	activeBytes   int64
	sessions      map[string]*chunkedUploadSession // uploadID -> session
}

// NewChunkedUploadRegistry constructs a bounded ChunkedUploadRegistry from UploadConfig.
func NewChunkedUploadRegistry(cfg UploadConfig) *ChunkedUploadRegistry {
	maxFile := cfg.MaxFileSize
	if maxFile <= 0 {
		maxFile = 5 << 20
	}
	maxTotal := cfg.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = 32 << 20
	}
	return &ChunkedUploadRegistry{
		maxFileSize:   maxFile,
		maxTotalBytes: maxTotal,
		allowedMIMEs:  cfg.AllowedMIMEs,
		sessions:      make(map[string]*chunkedUploadSession),
	}
}

// InitSession starts a resumable chunked upload session bound to sessionID.
func (r *ChunkedUploadRegistry) InitSession(sessionID, fileName, contentType string, totalBytes int64, ttl time.Duration, now time.Time) (ChunkedUploadStatus, error) {
	if totalBytes <= 0 {
		return ChunkedUploadStatus{}, NewPublicError("Upload file size must be greater than zero.")
	}
	if totalBytes > r.maxFileSize {
		return ChunkedUploadStatus{}, ErrPayloadTooLarge
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}

	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	uploadID := "cu-" + hex.EncodeToString(rnd[:])

	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweepLocked(now)

	if r.activeBytes+totalBytes > r.maxTotalBytes {
		return ChunkedUploadStatus{}, ErrPayloadTooLarge
	}

	sess := &chunkedUploadSession{
		uploadID:    uploadID,
		sessionID:   sessionID,
		fileName:    fileName,
		contentType: contentType,
		totalBytes:  totalBytes,
		createdAt:   now,
		updatedAt:   now,
		expiresAt:   now.Add(ttl),
	}
	r.sessions[uploadID] = sess
	return r.statusLocked(sess, nil), nil
}

// AppendChunk appends the next ordered chunk (or returns current status if chunkIndex < nextChunkIndex for idempotent retry).
func (r *ChunkedUploadRegistry) AppendChunk(sessionID, uploadID string, chunkIndex int, chunk []byte, expectedSHA256 string, now time.Time) (ChunkedUploadStatus, error) {
	if expectedSHA256 != "" {
		sum := sha256.Sum256(chunk)
		actualHex := hex.EncodeToString(sum[:])
		if !strings.EqualFold(actualHex, strings.TrimSpace(expectedSHA256)) {
			return ChunkedUploadStatus{}, NewPublicError("Upload chunk SHA-256 checksum mismatch.")
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweepLocked(now)

	sess, ok := r.sessions[uploadID]
	if !ok || (sess.sessionID != "" && sessionID != "" && sess.sessionID != sessionID) {
		return ChunkedUploadStatus{}, NewPublicError("Chunked upload session not found or expired.")
	}
	// Replay-safe idempotent retry of an already-received chunk index
	if chunkIndex < sess.nextChunkIndex {
		return r.statusLocked(sess, nil), nil
	}
	if chunkIndex > sess.nextChunkIndex {
		return r.statusLocked(sess, nil), NewPublicError(fmt.Sprintf("Out-of-order upload chunk: got %d, expected %d.", chunkIndex, sess.nextChunkIndex))
	}
	newLen := int64(sess.buf.Len()) + int64(len(chunk))
	if newLen > sess.totalBytes || newLen > r.maxFileSize {
		return ChunkedUploadStatus{}, ErrPayloadTooLarge
	}
	if r.activeBytes+int64(len(chunk)) > r.maxTotalBytes {
		return ChunkedUploadStatus{}, ErrPayloadTooLarge
	}
	_, _ = sess.buf.Write(chunk)
	r.activeBytes += int64(len(chunk))
	sess.nextChunkIndex++
	sess.updatedAt = now
	return r.statusLocked(sess, nil), nil
}

// Status returns the current offset and progress of uploadID so a disconnected client can resume.
func (r *ChunkedUploadRegistry) Status(sessionID, uploadID string, now time.Time) (ChunkedUploadStatus, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweepLocked(now)
	sess, ok := r.sessions[uploadID]
	if !ok || (sess.sessionID != "" && sessionID != "" && sess.sessionID != sessionID) {
		return ChunkedUploadStatus{}, false
	}
	return r.statusLocked(sess, nil), true
}

// Complete finalizes the chunked upload, verifies total byte length and MIME policy, and registers
// the assembled file in targetRegistry so ComponentBase.ConsumeUpload(ref) works identically.
func (r *ChunkedUploadRegistry) Complete(sessionID, uploadID string, targetRegistry *UploadRegistry, ttl time.Duration, now time.Time) (ChunkedUploadStatus, error) {
	r.mu.Lock()
	r.sweepLocked(now)
	sess, ok := r.sessions[uploadID]
	if !ok || (sess.sessionID != "" && sessionID != "" && sess.sessionID != sessionID) {
		r.mu.Unlock()
		return ChunkedUploadStatus{}, NewPublicError("Chunked upload session not found or expired.")
	}
	if int64(sess.buf.Len()) != sess.totalBytes {
		st := r.statusLocked(sess, nil)
		r.mu.Unlock()
		return st, NewPublicError(fmt.Sprintf("Incomplete upload: received %d of %d bytes.", sess.buf.Len(), sess.totalBytes))
	}
	data := make([]byte, sess.buf.Len())
	copy(data, sess.buf.Bytes())
	fileName := sess.fileName
	r.activeBytes -= int64(sess.buf.Len())
	delete(r.sessions, uploadID)
	r.mu.Unlock()

	uf, err := targetRegistry.IngestBytes(sessionID, fileName, data, ttl, now)
	if err != nil {
		return ChunkedUploadStatus{}, err
	}
	return ChunkedUploadStatus{
		UploadID:       uploadID,
		FileName:       uf.OriginalName,
		ContentType:    uf.ContentType,
		TotalBytes:     uf.Size,
		ReceivedBytes:  uf.Size,
		NextChunkIndex: sess.nextChunkIndex,
		ProgressPct:    100.0,
		Completed:      true,
		File:           &uf,
	}, nil
}

func (r *ChunkedUploadRegistry) statusLocked(sess *chunkedUploadSession, uf *UploadedFile) ChunkedUploadStatus {
	rec := int64(sess.buf.Len())
	pct := 0.0
	if sess.totalBytes > 0 {
		pct = (float64(rec) / float64(sess.totalBytes)) * 100.0
	}
	return ChunkedUploadStatus{
		UploadID:       sess.uploadID,
		FileName:       sess.fileName,
		ContentType:    sess.contentType,
		TotalBytes:     sess.totalBytes,
		ReceivedBytes:  rec,
		NextChunkIndex: sess.nextChunkIndex,
		ProgressPct:    pct,
		Completed:      uf != nil,
		File:           uf,
	}
}

func (r *ChunkedUploadRegistry) sweepLocked(now time.Time) {
	for id, s := range r.sessions {
		if now.After(s.expiresAt) {
			r.activeBytes -= int64(s.buf.Len())
			delete(r.sessions, id)
		}
	}
}

// IngestBytes validates and registers an in-memory file payload in UploadRegistry.
func (u *UploadRegistry) IngestBytes(sessionID, filename string, buf []byte, ttl time.Duration, now time.Time) (UploadedFile, error) {
	if int64(len(buf)) > u.maxFileSize {
		return UploadedFile{}, ErrPayloadTooLarge
	}
	sniffed := http.DetectContentType(buf)
	if mediaBase := strings.Split(sniffed, ";")[0]; mediaBase != "" {
		sniffed = strings.TrimSpace(mediaBase)
	}
	if sniffed == "application/octet-stream" || strings.HasPrefix(sniffed, "text/plain") {
		if extMime := mimeByExtension(filename); extMime != "" {
			sniffed = extMime
		}
	}
	if len(u.allowedMIMEs) > 0 && !mimeAllowed(sniffed, u.allowedMIMEs) {
		return UploadedFile{}, NewPublicError(fmt.Sprintf("File type %q is not permitted.", sniffed))
	}

	sum := sha256.Sum256(buf)
	safe := sanitizeUploadFilename(filename)
	ref := hex.EncodeToString(sum[:16]) + "-" + fmt.Sprintf("%d", now.UnixNano())
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}

	cp := make([]byte, len(buf))
	copy(cp, buf)
	uf := UploadedFile{
		Ref:          ref,
		OriginalName: filename,
		SafeName:     safe,
		ContentType:  sniffed,
		Size:         int64(len(cp)),
		SHA256:       hex.EncodeToString(sum[:]),
		UploadedAt:   now,
		data:         cp,
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	u.sweepLocked(now)

	sessionCount := 0
	for _, e := range u.entries {
		if e.sessionID == sessionID {
			sessionCount++
		}
	}
	if sessionCount >= u.maxFiles {
		return UploadedFile{}, NewPublicError(fmt.Sprintf("Maximum of %d uploaded files reached.", u.maxFiles))
	}
	if u.totalBytes+uf.Size > u.maxTotalBytes {
		return UploadedFile{}, ErrPayloadTooLarge
	}
	u.entries[ref] = sessionUploadEntry{
		sessionID: sessionID,
		file:      uf,
		expiresAt: now.Add(ttl),
	}
	u.totalBytes += uf.Size
	return uf, nil
}

// ChunkedUploads returns the Engine's ChunkedUploadRegistry.
func (e *Engine) ChunkedUploads() *ChunkedUploadRegistry { return e.chunkUploads }

type chunkedUploadRequest struct {
	Op          string `json:"op"` // "init", "append", "status", "complete"
	UploadID    string `json:"uploadId,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	TotalBytes  int64  `json:"totalBytes,omitempty"`
	ChunkIndex  int    `json:"chunkIndex,omitempty"`
	ChunkBase64 string `json:"chunkBase64,omitempty"`
	ChunkSHA256 string `json:"chunkSha256,omitempty"`
	CSRF        string `json:"csrf,omitempty"`
}

func (e *Engine) handleHTTPChunkedUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
		e.recordSecurityReject("chunk_upload_origin", ErrOriginRejected, r)
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	p := e.ResolvePrincipal(w, r)
	r.Body = http.MaxBytesReader(w, r.Body, e.cfg.MaxMessageBytes*4)
	var req chunkedUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Invalid chunk upload JSON."})
		return
	}
	if !e.verifyRequestCSRF(r, p, req.CSRF) {
		e.recordSecurityReject("chunk_upload_csrf", ErrCSRFRejected, r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "CSRF verification failed."})
		return
	}

	now := e.now()
	var status ChunkedUploadStatus
	var err error

	switch req.Op {
	case "init":
		status, err = e.chunkUploads.InitSession(p.SessionID, req.FileName, req.ContentType, req.TotalBytes, e.cfg.SessionIdleTTL, now)
	case "append":
		var rawChunk []byte
		rawChunk, err = base64.StdEncoding.DecodeString(req.ChunkBase64)
		if err != nil {
			err = NewPublicError("Invalid base64 chunk data.")
		} else {
			status, err = e.chunkUploads.AppendChunk(p.SessionID, req.UploadID, req.ChunkIndex, rawChunk, req.ChunkSHA256, now)
		}
	case "status":
		var ok bool
		status, ok = e.chunkUploads.Status(p.SessionID, req.UploadID, now)
		if !ok {
			err = NewPublicError("Chunked upload session not found.")
		}
	case "complete":
		status, err = e.chunkUploads.Complete(p.SessionID, req.UploadID, e.uploads, e.cfg.SessionIdleTTL, now)
	default:
		err = NewPublicError("Unsupported chunked upload op.")
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrPayloadTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		_, msg := SanitizeError(err)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg, "status": status})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "status": status})
}

// ============================================================================
// Frontier 2: Multi-Node Active-Active Live Cluster & Failover Mesh
// ============================================================================

// ClusterPacket represents an HMAC-SHA256 authenticated inter-node broadcast frame.
type ClusterPacket struct {
	NodeID    string `json:"nodeId"`
	Channel   string `json:"channel"`
	Timestamp int64  `json:"ts"`
	Payload   []byte `json:"payload"`
	Signature string `json:"sig"`
}

// ClusterMesh coordinates active-active multi-node PubSub fan-out, component StateStore
// replication, document replication, and replay-safe ActionOutcome deduplication across independent Engine instances.
type ClusterMesh struct {
	mu       sync.RWMutex
	secret   []byte
	subs     map[string]func(channel string, payload []byte) // nodeID -> subscriber
	states   map[string]SnapshotPayload                      // componentID -> latest SnapshotPayload
	outcomes map[string]ActionOutcome                        // scopeKey + "|" + actionID -> ActionOutcome
	docs     map[string]WorkspaceDocument                    // tenantID + "::" + docID -> WorkspaceDocument
	packets  atomic.Uint64
}

// NewClusterMesh creates a shared active-active cluster mesh authenticated with secret.
func NewClusterMesh(secret []byte) *ClusterMesh {
	return &ClusterMesh{
		secret:   append([]byte(nil), secret...),
		subs:     make(map[string]func(channel string, payload []byte)),
		states:   make(map[string]SnapshotPayload),
		outcomes: make(map[string]ActionOutcome),
		docs:     make(map[string]WorkspaceDocument),
	}
}

// NodeAdapter returns a node-scoped adapter implementing PubSubAdapter, StateStore, and ActionRecordStore.
func (m *ClusterMesh) NodeAdapter(nodeID string) *ClusterNodeAdapter {
	return &ClusterNodeAdapter{
		mesh:   m,
		nodeID: nodeID,
	}
}

// PacketsExchanged returns the total number of authenticated inter-node PubSub packets delivered.
func (m *ClusterMesh) PacketsExchanged() uint64 {
	return m.packets.Load()
}

func (m *ClusterMesh) signPacket(nodeID, channel string, ts int64, payload []byte) string {
	mac := hmac.New(sha256.New, m.secret)
	fmt.Fprintf(mac, "%s|%s|%d|", nodeID, channel, ts)
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *ClusterMesh) verifyPacket(pkt ClusterPacket) bool {
	want := m.signPacket(pkt.NodeID, pkt.Channel, pkt.Timestamp, pkt.Payload)
	return subtle.ConstantTimeCompare([]byte(want), []byte(pkt.Signature)) == 1
}

// ClusterNodeAdapter binds a single live.Engine node to a ClusterMesh.
type ClusterNodeAdapter struct {
	mesh        *ClusterMesh
	nodeID      string
	localStates StateStore
	localActs   ActionRecordStore
}

// WithLocalStores chains a node-local StateStore and ActionRecordStore with the ClusterMesh
// so writes are persisted locally and replicated across the cluster, and reads return the freshest state.
func (n *ClusterNodeAdapter) WithLocalStores(stateStore StateStore, actionStore ActionRecordStore) *ClusterNodeAdapter {
	if n == nil {
		return nil
	}
	if stateStore != nil && stateStore != StateStore(n) {
		n.localStates = stateStore
	}
	if actionStore != nil && actionStore != ActionRecordStore(n) {
		n.localActs = actionStore
	}
	return n
}

// ReplicateDocument stores a committed WorkspaceDocument in the cluster mesh if its Version >= existing.
func (n *ClusterNodeAdapter) ReplicateDocument(doc WorkspaceDocument) {
	if n == nil || n.mesh == nil || doc.ID == "" {
		return
	}
	key := docCompositeKey(doc.TenantID, doc.ID)
	n.mesh.mu.Lock()
	if cur, ok := n.mesh.docs[key]; !ok || doc.Version >= cur.Version {
		n.mesh.docs[key] = doc
	}
	n.mesh.mu.Unlock()
}

// LoadReplicatedDocument retrieves the latest cluster-replicated WorkspaceDocument for (tenantID, docID).
func (n *ClusterNodeAdapter) LoadReplicatedDocument(tenantID, docID string) (WorkspaceDocument, bool) {
	if n == nil || n.mesh == nil || docID == "" {
		return WorkspaceDocument{}, false
	}
	key := docCompositeKey(tenantID, docID)
	n.mesh.mu.RLock()
	doc, ok := n.mesh.docs[key]
	n.mesh.mu.RUnlock()
	return doc, ok
}

// BindClusterNode attaches an existing Engine to a ClusterNodeAdapter, chaining any existing
// local StateStore and ActionRecordStore with the cluster mesh and subscribing to inter-node PubSub.
func (e *Engine) BindClusterNode(node *ClusterNodeAdapter) error {
	if e == nil || node == nil {
		return errors.New("live: engine and cluster node adapter are required")
	}
	node.WithLocalStores(e.cfg.StateStore, e.cfg.ActionStore)
	if e.pubsubClose != nil {
		_ = e.pubsubClose()
	}
	unsub, err := node.Subscribe(context.Background(), e.handlePubSubMessage)
	if err != nil {
		return err
	}
	e.pubsubClose = unsub
	e.cfg.PubSub = node
	e.cfg.StateStore = node
	e.cfg.ActionStore = node
	return nil
}

// Publish signs and broadcasts a message to all peer Engine nodes in the ClusterMesh (excluding sender).
func (n *ClusterNodeAdapter) Publish(_ context.Context, channel string, payload []byte) error {
	if n == nil || n.mesh == nil {
		return nil
	}
	ts := time.Now().UnixMilli()
	pkt := ClusterPacket{
		NodeID:    n.nodeID,
		Channel:   channel,
		Timestamp: ts,
		Payload:   append([]byte(nil), payload...),
		Signature: n.mesh.signPacket(n.nodeID, channel, ts, payload),
	}
	if !n.mesh.verifyPacket(pkt) {
		return errors.New("live: cluster packet signature verification failed")
	}

	n.mesh.mu.RLock()
	peers := make([]func(string, []byte), 0, len(n.mesh.subs))
	for peerID, fn := range n.mesh.subs {
		if peerID != n.nodeID && fn != nil {
			peers = append(peers, fn)
		}
	}
	n.mesh.mu.RUnlock()

	for _, fn := range peers {
		n.mesh.packets.Add(1)
		fn(pkt.Channel, pkt.Payload)
	}
	return nil
}

// Subscribe registers this node's inbound PubSub handler on the ClusterMesh.
func (n *ClusterNodeAdapter) Subscribe(_ context.Context, handler func(channel string, payload []byte)) (func() error, error) {
	if n == nil || n.mesh == nil {
		return func() error { return nil }, nil
	}
	n.mesh.mu.Lock()
	n.mesh.subs[n.nodeID] = handler
	n.mesh.mu.Unlock()
	return func() error {
		n.mesh.mu.Lock()
		delete(n.mesh.subs, n.nodeID)
		n.mesh.mu.Unlock()
		return nil
	}, nil
}

// Save replicates the latest component SnapshotPayload into both the local StateStore (if configured)
// and the cluster store if revision >= existing.
func (n *ClusterNodeAdapter) Save(ctx context.Context, componentID string, payload SnapshotPayload, ttl time.Duration) error {
	if n == nil || n.mesh == nil || componentID == "" {
		return nil
	}
	if n.localStates != nil {
		_ = n.localStates.Save(ctx, componentID, payload, ttl)
	}
	n.mesh.mu.Lock()
	defer n.mesh.mu.Unlock()
	if cur, ok := n.mesh.states[componentID]; ok && cur.Revision > payload.Revision {
		return nil
	}
	n.mesh.states[componentID] = cloneSnapshotPayload(payload)
	return nil
}

// Load retrieves the latest cluster-wide or node-local SnapshotPayload for componentID (enabling seamless node failover).
func (n *ClusterNodeAdapter) Load(ctx context.Context, componentID string) (SnapshotPayload, bool, error) {
	if n == nil || n.mesh == nil || componentID == "" {
		return SnapshotPayload{}, false, nil
	}
	var localSnap SnapshotPayload
	var hasLocal bool
	if n.localStates != nil {
		if s, ok, err := n.localStates.Load(ctx, componentID); err == nil && ok {
			localSnap = s
			hasLocal = true
		}
	}
	n.mesh.mu.RLock()
	st, hasMesh := n.mesh.states[componentID]
	if hasMesh {
		st = cloneSnapshotPayload(st)
	}
	n.mesh.mu.RUnlock()

	if hasMesh && (!hasLocal || st.Revision >= localSnap.Revision) {
		return st, true, nil
	}
	if hasLocal {
		return localSnap, true, nil
	}
	return SnapshotPayload{}, false, nil
}

// Delete removes componentID from the local and cluster state store.
func (n *ClusterNodeAdapter) Delete(ctx context.Context, componentID string) error {
	if n == nil || n.mesh == nil {
		return nil
	}
	if n.localStates != nil {
		_ = n.localStates.Delete(ctx, componentID)
	}
	n.mesh.mu.Lock()
	delete(n.mesh.states, componentID)
	n.mesh.mu.Unlock()
	return nil
}

// LookupActionOutcome checks node-local and cluster-wide replay-safe deduplication records across nodes.
func (n *ClusterNodeAdapter) LookupActionOutcome(ctx context.Context, scopeKey, actionID string) (*ActionOutcome, bool, error) {
	if n == nil || n.mesh == nil || actionID == "" {
		return nil, false, nil
	}
	if n.localActs != nil {
		if out, ok, err := n.localActs.LookupActionOutcome(ctx, scopeKey, actionID); err == nil && ok && out != nil {
			return out, true, nil
		}
	}
	key := scopeKey + "|" + actionID
	n.mesh.mu.RLock()
	out, ok := n.mesh.outcomes[key]
	n.mesh.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	cp := out
	return &cp, true, nil
}

// SaveActionOutcome commits a replay-safe ActionOutcome to both the local ActionRecordStore and the cluster store.
func (n *ClusterNodeAdapter) SaveActionOutcome(ctx context.Context, scopeKey string, outcome ActionOutcome, ttl time.Duration) error {
	if n == nil || n.mesh == nil || outcome.ActionID == "" {
		return nil
	}
	if n.localActs != nil {
		_ = n.localActs.SaveActionOutcome(ctx, scopeKey, outcome, ttl)
	}
	key := scopeKey + "|" + outcome.ActionID
	n.mesh.mu.Lock()
	n.mesh.outcomes[key] = outcome
	n.mesh.mu.Unlock()
	return nil
}

func cloneSnapshotPayload(in SnapshotPayload) SnapshotPayload {
	out := in
	if in.State != nil {
		raw, err := json.Marshal(in.State)
		if err == nil {
			var cp map[string]any
			if json.Unmarshal(raw, &cp) == nil {
				out.State = cp
			}
		}
	}
	if in.Props != nil {
		cp := make(Params, len(in.Props))
		for k, v := range in.Props {
			cp[k] = v
		}
		out.Props = cp
	}
	if in.Children != nil {
		cp := make(map[string]string, len(in.Children))
		for k, v := range in.Children {
			cp[k] = v
		}
		out.Children = cp
	}
	return out
}

// ============================================================================
// Frontier 3: Live Time-Travel DevTools & Flight Recorder (/_live/devtools)
// ============================================================================

// DefaultFlightRecorderCapacity is the default bounded ring capacity of Engine's FlightRecorder.
const DefaultFlightRecorderCapacity = 256

// FlightRecord captures a single immutable point-in-time transition in a component's lifecycle.
type FlightRecord struct {
	Seq               uint64         `json:"seq"`
	Timestamp         time.Time      `json:"timestamp"`
	Kind              string         `json:"kind"` // "mount", "action", "time_travel"
	ComponentID       string         `json:"componentId"`
	Component         string         `json:"component"`
	Action            string         `json:"action,omitempty"`
	ActionID          string         `json:"actionId,omitempty"`
	UserID            string         `json:"userId,omitempty"`
	SessionIDPrefix   string         `json:"sessionIdPrefix,omitempty"`
	Revision          uint64         `json:"revision"`
	DurationNs        int64          `json:"durationNs"`
	StateDigestSHA256 string         `json:"stateDigestSha256"`
	RedactedState     map[string]any `json:"redactedState"`
	rawState          map[string]any
	Snapshot          string `json:"snapshot,omitempty"`
	HTML              string `json:"html,omitempty"`
}

// FlightRecorder is a concurrency-safe bounded ring buffer recording component state transitions
// and enabling deterministic time-travel debugging.
type FlightRecorder struct {
	mu       sync.RWMutex
	capacity int
	seq      uint64
	records  []FlightRecord
}

// NewFlightRecorder allocates a bounded FlightRecorder with capacity entries.
func NewFlightRecorder(capacity int) *FlightRecorder {
	if capacity <= 0 {
		capacity = DefaultFlightRecorderCapacity
	}
	return &FlightRecorder{
		capacity: capacity,
		records:  make([]FlightRecord, 0, capacity),
	}
}

// RecordMount appends a mount transition to the FlightRecorder.
func (fr *FlightRecorder) RecordMount(compID, compName string, p Principal, rev uint64, state map[string]any, snap, htmlStr string, dur time.Duration) {
	fr.appendRecord("mount", compID, compName, "Mount", "", p, rev, state, snap, htmlStr, dur)
}

// RecordAction appends an action transition to the FlightRecorder.
func (fr *FlightRecorder) RecordAction(compID, compName, action, actionID string, p Principal, rev uint64, state map[string]any, snap, htmlStr string, dur time.Duration) {
	fr.appendRecord("action", compID, compName, action, actionID, p, rev, state, snap, htmlStr, dur)
}

// RecordTimeTravel appends a time-travel transition to the FlightRecorder.
func (fr *FlightRecorder) RecordTimeTravel(compID, compName string, targetRev, newRev uint64, state map[string]any, snap, htmlStr string) {
	fr.appendRecord("time_travel", compID, compName, fmt.Sprintf("TimeTravel(rev=%d)", targetRev), "", Principal{}, newRev, state, snap, htmlStr, 0)
}

func (fr *FlightRecorder) appendRecord(kind, compID, compName, action, actionID string, p Principal, rev uint64, state map[string]any, snap, htmlStr string, dur time.Duration) {
	if fr == nil {
		return
	}
	rawCopy := cloneStateMap(state)
	redacted := redactStateMap(rawCopy)
	digest := computeStateDigest(redacted)

	sidPrefix := p.SessionID
	if len(sidPrefix) > 8 {
		sidPrefix = sidPrefix[:8]
	}

	fr.mu.Lock()
	defer fr.mu.Unlock()
	fr.seq++
	rec := FlightRecord{
		Seq:               fr.seq,
		Timestamp:         time.Now().UTC(),
		Kind:              kind,
		ComponentID:       compID,
		Component:         compName,
		Action:            action,
		ActionID:          actionID,
		UserID:            p.UserID,
		SessionIDPrefix:   sidPrefix,
		Revision:          rev,
		DurationNs:        dur.Nanoseconds(),
		StateDigestSHA256: digest,
		RedactedState:     redacted,
		rawState:          rawCopy,
		Snapshot:          snap,
		HTML:              htmlStr,
	}
	if len(fr.records) >= fr.capacity {
		copy(fr.records, fr.records[1:])
		fr.records[len(fr.records)-1] = rec
	} else {
		fr.records = append(fr.records, rec)
	}
}

// Entries returns a chronological copy of all recorded FlightRecords (or filtered by componentID if non-empty).
func (fr *FlightRecorder) Entries(componentID string) []FlightRecord {
	if fr == nil {
		return nil
	}
	fr.mu.RLock()
	defer fr.mu.RUnlock()
	out := make([]FlightRecord, 0, len(fr.records))
	for _, r := range fr.records {
		if componentID == "" || r.ComponentID == componentID {
			out = append(out, r)
		}
	}
	return out
}

// FindRevision locates the most recent FlightRecord for componentID matching targetRevision.
func (fr *FlightRecorder) FindRevision(componentID string, targetRevision uint64) (FlightRecord, bool) {
	if fr == nil {
		return FlightRecord{}, false
	}
	fr.mu.RLock()
	defer fr.mu.RUnlock()
	for i := len(fr.records) - 1; i >= 0; i-- {
		r := fr.records[i]
		if r.ComponentID == componentID && r.Revision == targetRevision {
			return r, true
		}
	}
	return FlightRecord{}, false
}

// FlightRecorder returns the Engine's FlightRecorder for time-travel inspection.
func (e *Engine) FlightRecorder() *FlightRecorder {
	return e.flightRecorder
}

// TimeTravel restores every mounted instance of componentID across active sessions (and StateStore)
// to the historical state captured at targetRevision in the FlightRecorder, increments the monotonic
// revision so clients accept the update, and pushes live DOM patches to all connected sessions.
func (e *Engine) TimeTravel(ctx context.Context, componentID string, targetRevision uint64) (FlightRecord, int, error) {
	if e.flightRecorder == nil {
		return FlightRecord{}, 0, errors.New("live: flight recorder is not initialized")
	}
	targetRec, ok := e.flightRecorder.FindRevision(componentID, targetRevision)
	if !ok {
		return FlightRecord{}, 0, fmt.Errorf("live: revision %d for component %q not found in flight recorder", targetRevision, componentID)
	}

	e.sessMu.RLock()
	sessions := make([]*clientSession, 0, len(e.sessions))
	for _, s := range e.sessions {
		sessions = append(sessions, s)
	}
	e.sessMu.RUnlock()

	patchedCount := 0
	var latestRev uint64
	var latestSnap string
	var latestHTML string

	for _, s := range sessions {
		s.mu.RLock()
		inst := s.components[componentID]
		s.mu.RUnlock()
		if inst == nil {
			continue
		}

		if patch, err := s.renderTimeTraveledInstance(ctx, inst, targetRec.rawState); err == nil {
			latestRev = patch.Revision
			latestSnap = patch.Snapshot
			latestHTML = patch.HTML
			if s.enqueue(patch) {
				patchedCount++
			}
		}
	}

	if patchedCount == 0 {
		// Even if no active socket has componentID mounted right now, update StateStore if configured
		latestRev = targetRec.Revision + 1
		latestSnap = targetRec.Snapshot
		latestHTML = targetRec.HTML
		if e.cfg.StateStore != nil {
			_ = e.cfg.StateStore.Save(ctx, componentID, SnapshotPayload{
				ID:       componentID,
				Name:     targetRec.Component,
				Revision: latestRev,
				State:    cloneStateMap(targetRec.rawState),
			}, e.cfg.SessionIdleTTL)
		}
	}

	e.flightRecorder.RecordTimeTravel(componentID, targetRec.Component, targetRevision, latestRev, targetRec.rawState, latestSnap, latestHTML)
	LatestRec, _ := e.flightRecorder.FindRevision(componentID, latestRev)
	return LatestRec, patchedCount, nil
}

func (s *clientSession) renderTimeTraveledInstance(ctx context.Context, inst *mountedInstance, rawState map[string]any) (Envelope, error) {
	inst.mu.Lock()
	defer inst.mu.Unlock()

	_ = restoreStateMap(inst.comp, rawState)
	if acc, ok := inst.comp.(baseAccessor); ok {
		acc.liveBase().bindRuntime(s.engine, s, inst.comp, inst.id, inst.revision+1, s.principal, inst.props, nil)
	}
	rendered, err := inst.comp.Render(ctx)
	if err != nil {
		return Envelope{}, err
	}
	if d, ok := inst.comp.(Dehydrater); ok {
		if err := d.Dehydrate(ctx); err != nil {
			return Envelope{}, err
		}
	}
	inst.revision++
	var children map[string]string
	var effects SideEffects
	if acc, ok := inst.comp.(baseAccessor); ok {
		children = acc.liveBase().copyChildren()
		effects = acc.liveBase().drainEffects()
	}
	snapPayload := SnapshotPayload{
		ID:       inst.id,
		Name:     inst.name,
		Revision: inst.revision,
		State:    extractStateMap(inst.comp),
		Props:    inst.props,
		Children: children,
	}
	snap, err := s.engine.codec.Seal(snapPayload, s.principal)
	if err != nil {
		return Envelope{}, err
	}
	inst.lastSnap = snap
	if s.engine.cfg.StateStore != nil {
		_ = s.engine.cfg.StateStore.Save(ctx, inst.id, snapPayload, s.engine.cfg.SessionIdleTTL)
	}
	wrapped := s.engine.wrapComponentContainer(inst.name, inst.id, snap, inst.revision, rendered)
	inst.lastHTML = string(wrapped)
	seq := s.engine.seqCounter.Add(1)
	s.engine.patchesSent.Add(1)
	env := Envelope{
		Type:      "patch",
		ID:        inst.id,
		Component: inst.name,
		Revision:  inst.revision,
		Sequence:  seq,
		Snapshot:  snap,
		HTML:      string(wrapped),
		Targets:   effects.Targets,
	}
	if hasVisibleEffects(effects) {
		env.Effects = &effects
	}
	return env, nil
}

func (e *Engine) handleHTTPDevTools(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		compID := strings.TrimSpace(r.URL.Query().Get("componentId"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"stats":    e.Stats(),
			"timeline": e.flightRecorder.Entries(compID),
		})
	case http.MethodPost:
		if !ValidateOrigin(r, e.cfg.AllowedOrigins) {
			e.recordSecurityReject("devtools_origin", ErrOriginRejected, r)
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		p := e.ResolvePrincipal(w, r)
		var req struct {
			ComponentID    string `json:"componentId"`
			TargetRevision uint64 `json:"targetRevision"`
			CSRF           string `json:"csrf,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if !e.verifyRequestCSRF(r, p, req.CSRF) {
			e.recordSecurityReject("devtools_csrf", ErrCSRFRejected, r)
			http.Error(w, "CSRF verification failed", http.StatusForbidden)
			return
		}
		rec, patched, err := e.TimeTravel(r.Context(), req.ComponentID, req.TargetRevision)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":              true,
			"patchedSessions": patched,
			"record":          rec,
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func cloneStateMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func redactStateMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token") || strings.Contains(lower, "key") {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = v
	}
	return out
}

func computeStateDigest(in map[string]any) string {
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ============================================================================
// Frontier 4: 60fps Token-by-Token Streaming AI & RAG Live Components
// ============================================================================

// PushTokenDelta queues an incremental token delta StreamEffect (`mode: "delta"`) inside the
// current component turn or background StartTask. The browser appends the escaped tokenText
// directly to targetSelector (or `[data-live-stream-id="<streamID>"]`) in O(1) without a full re-render.
func (b *ComponentBase) PushTokenDelta(targetSelector, streamID, tokenText string, done bool, meta map[string]any) {
	if targetSelector == "" && streamID == "" {
		return
	}
	b.mu.Lock()
	b.effects.Streams = append(b.effects.Streams, StreamEffect{
		Target:   targetSelector,
		StreamID: streamID,
		HTML:     Escape(tokenText),
		Mode:     "delta",
		Done:     done,
		Meta:     meta,
	})
	b.mu.Unlock()
}

// BroadcastTokenDelta streams an immediate token delta frame over WebSocket/SSE to all sessions
// mounted on componentID (or subscribed to room) without re-rendering the full component tree.
func (e *Engine) BroadcastTokenDelta(_ context.Context, room, componentID, targetSelector, streamID, tokenText string, done bool, meta map[string]any) int {
	seq := e.seqCounter.Add(1)
	eff := SideEffects{
		Streams: []StreamEffect{{
			Target:   targetSelector,
			StreamID: streamID,
			HTML:     Escape(tokenText),
			Mode:     "delta",
			Done:     done,
			Meta:     meta,
		}},
	}
	env := Envelope{
		Version:  ProtocolVersion,
		Type:     "patch",
		ID:       componentID,
		Room:     room,
		Sequence: seq,
		Effects:  &eff,
	}

	e.sessMu.RLock()
	targets := make([]*clientSession, 0, len(e.sessions))
	for _, s := range e.sessions {
		match := false
		s.mu.RLock()
		if componentID != "" {
			if _, ok := s.components[componentID]; ok {
				match = true
			}
		}
		if !match && room != "" && s.rooms[room] {
			match = true
		}
		s.mu.RUnlock()
		if match {
			targets = append(targets, s)
		}
	}
	e.sessMu.RUnlock()

	sent := 0
	for _, s := range targets {
		if s.enqueue(env) {
			sent++
		}
	}
	e.patchesSent.Add(uint64(sent))
	return sent
}
