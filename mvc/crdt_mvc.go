package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// CRDTManager integrates primitives/crdt v0.2.0 (O(log N_r + Delta) per-node causal log indexing,
// incremental dirty-tracked SHA-256 Merkle digests, tombstone-free CausalContext AWSet, RGAText
// InsertText/DeleteText, RCRD1 framed TCP/HTTP wire sync, and optional RWCRDWL1 durable DocumentStore)
// with app.Mesh and real-time /ws/live state convergence via primitives/live.
type CRDTManager struct {
	mu          sync.RWMutex
	app         *App
	NodeID      string
	StoreDir    string
	Store       *crdt.DocumentStore
	SyncNode    *crdt.SyncNode
	docs        map[string]*crdt.Document
	LiveTracker *live.CRDTLiveChannelTracker
}

func (app *App) configureCRDTIntegration(opts Options) error {
	nodeID := "mesh-node-1"
	if app.Config != nil {
		if cfgNode := strings.TrimSpace(app.Config.String("CRDT_NODE_ID", "")); cfgNode != "" {
			nodeID = cfgNode
		}
	}

	persistent := opts.EnablePersistentCRDT ||
		(app.Config != nil && strings.EqualFold(app.Config.String("CRDT_PERSISTENT", ""), "true"))

	var store *crdt.DocumentStore
	var storeDir string
	if persistent && strings.TrimSpace(app.DataDir) != "" {
		storeDir = filepath.Join(app.DataDir, "crdt")
		opened, err := crdt.OpenDocumentStoreWithOptions(storeDir, crdt.StoreOptions{
			NodeID:     nodeID,
			SyncWrites: true,
		})
		if err != nil {
			return err
		}
		store = opened
	}

	secret := ""
	if app.Config != nil {
		secret = strings.TrimSpace(app.Config.String("CRDT_CLUSTER_SECRET", ""))
	}

	syncNode := crdt.NewSyncNode(crdt.SyncNodeConfig{
		NodeID:        nodeID,
		ClusterSecret: secret,
		Store:         store,
	})

	docs := make(map[string]*crdt.Document)
	for _, id := range syncNode.DocumentIDs() {
		if doc, ok := syncNode.GetDocument(id); ok {
			docs[id] = doc
		}
	}

	cm := &CRDTManager{
		app:         app,
		NodeID:      nodeID,
		StoreDir:    storeDir,
		Store:       store,
		SyncNode:    syncNode,
		docs:        docs,
		LiveTracker: live.NewCRDTLiveChannelTracker(),
	}
	app.CRDT = cm
	app.registerCRDTRoutes()
	return nil
}

// StartSyncNode starts serving the RCRD1 framed TCP anti-entropy sync protocol on addr
// (e.g. "127.0.0.1:0") and returns the bound listener address.
func (cm *CRDTManager) StartSyncNode(addr, secret string) (string, error) {
	if cm == nil {
		return "", errors.New("crdt: manager is nil")
	}
	cm.mu.Lock()
	if strings.TrimSpace(secret) != "" && cm.SyncNode.Addr() == "" {
		existingDocs := make([]*crdt.Document, 0, len(cm.docs))
		for _, doc := range cm.docs {
			existingDocs = append(existingDocs, doc)
		}
		cm.SyncNode = crdt.NewSyncNode(crdt.SyncNodeConfig{
			NodeID:        cm.NodeID,
			ListenAddr:    addr,
			ClusterSecret: secret,
			Store:         cm.Store,
		})
		for _, doc := range existingDocs {
			cm.SyncNode.PutDocument(doc)
		}
	}
	sn := cm.SyncNode
	cm.mu.Unlock()
	return sn.StartTCP(addr)
}

// SyncTCPWithPeer executes a bidirectional RCRD1 framed TCP anti-entropy & delta sync with peerAddr
// for docID, persists any updates to DocumentStore when enabled, and broadcasts convergence over /ws/live.
func (cm *CRDTManager) SyncTCPWithPeer(ctx context.Context, peerAddr, docID string) (crdt.SyncReport, error) {
	if cm == nil || cm.SyncNode == nil {
		return crdt.SyncReport{}, errors.New("crdt: sync node is not initialized")
	}
	doc := cm.Document(docID)
	cm.SyncNode.PutDocument(doc)
	rep, err := cm.SyncNode.SyncDocumentTCP(ctx, peerAddr, doc.DocID)
	if err != nil {
		return rep, err
	}
	if syncedDoc, ok := cm.SyncNode.GetDocument(doc.DocID); ok {
		cm.mu.Lock()
		cm.docs[doc.DocID] = syncedDoc
		cm.mu.Unlock()
		if cm.Store != nil {
			_ = cm.Store.SaveDocument(syncedDoc)
		}
	}
	cm.BroadcastConvergence(doc.DocID)
	return rep, nil
}

// PersistDocument explicitly saves docID into the underlying durable RWCRDWL1 DocumentStore when enabled.
func (cm *CRDTManager) PersistDocument(docID string) error {
	if cm == nil || cm.Store == nil {
		return nil
	}
	doc := cm.Document(docID)
	return cm.Store.SaveDocument(doc)
}

// Close gracefully shuts down any active RCRD1 TCP listener and closes the durable DocumentStore (releasing LOCK).
func (cm *CRDTManager) Close() error {
	if cm == nil {
		return nil
	}
	var errs []error
	if cm.SyncNode != nil {
		if err := cm.SyncNode.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if cm.Store != nil {
		if err := cm.Store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Document returns or creates a multi-master CRDT Document for docID on the local replica.
func (cm *CRDTManager) Document(docID string) *crdt.Document {
	docID = strings.TrimSpace(docID)
	if docID == "" {
		docID = "doc:default"
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if doc, ok := cm.docs[docID]; ok {
		return doc
	}
	if cm.SyncNode != nil {
		doc := cm.SyncNode.GetOrCreateDocument(docID)
		cm.docs[docID] = doc
		return doc
	}
	doc := crdt.NewDocument(docID, cm.NodeID)
	cm.docs[docID] = doc
	return doc
}

// BroadcastConvergence publishes the converged document state and Merkle digest to LiveTracker and /ws/live.
func (cm *CRDTManager) BroadcastConvergence(docID string) live.CRDTLiveEnvelope {
	doc := cm.Document(docID)
	delta := doc.ExportDeltaSince(nil)
	opsBytes, _ := json.Marshal(delta.Ops)
	env := cm.LiveTracker.PublishConvergenceFrame(live.CRDTLiveEnvelope{
		Type:         "crdt.convergence",
		Channel:      "crdt:" + doc.DocID,
		DocID:        doc.DocID,
		FromNodeID:   doc.NodeID,
		VectorClock:  delta.Clock,
		MerkleDigest: delta.MerkleDigest,
		State:        doc.SnapshotMap(),
		OpsJSON:      opsBytes,
	})
	if cm.app != nil {
		ctx := context.Background()
		if cm.app.Events != nil {
			_ = cm.app.Events.Publish(ctx, event.Event{
				Name:    "crdt.converged",
				Payload: env,
			})
		}
		cm.app.PublishLiveEnvelope(ctx, env.Channel, "crdt.convergence", "crdt", env)
	}
	return env
}

// SyncDeltaOverMesh exports delta operations from localDocID unseen by peerDoc, seals and transmits them
// over the zero-trust ChaCha20-Poly1305 Noise tunnel (app.Mesh) to peerID, applies the decrypted delta
// to peerDoc (if provided), and broadcasts the converged state over /ws/live.
func (cm *CRDTManager) SyncDeltaOverMesh(peerID string, docID string, peerDoc *crdt.Document) (mesh.Packet, crdt.DeltaBatch, int, error) {
	localDoc := cm.Document(docID)
	var peerClock crdt.VectorClock
	if peerDoc != nil {
		peerClock = peerDoc.VClock
	}
	batch := localDoc.ExportDeltaSince(peerClock)
	payload, err := json.Marshal(batch)
	if err != nil {
		return mesh.Packet{}, crdt.DeltaBatch{}, 0, err
	}

	var pkt mesh.Packet
	decrypted := payload
	if cm.app != nil && cm.app.Mesh != nil {
		p, opened, err := cm.app.Mesh.SendEncryptedEnvelope(peerID, "crdt", payload)
		if err != nil {
			return mesh.Packet{}, crdt.DeltaBatch{}, 0, err
		}
		pkt = p
		if len(opened) > 0 {
			decrypted = opened
		}
	}

	var decodedBatch crdt.DeltaBatch
	if err := json.Unmarshal(decrypted, &decodedBatch); err != nil {
		return pkt, crdt.DeltaBatch{}, 0, err
	}
	applied := 0
	if peerDoc != nil {
		applied = peerDoc.ApplyDelta(decodedBatch)
		// Also pull back any unseen delta from peerDoc to localDoc so both sides converge symmetrically
		reverseDelta := peerDoc.ExportDeltaSince(localDoc.VClock)
		if len(reverseDelta.Ops) > 0 {
			applied += localDoc.ApplyDelta(reverseDelta)
		}
	}
	if cm.Store != nil {
		_ = cm.Store.SaveDocument(localDoc)
	}
	cm.BroadcastConvergence(docID)
	return pkt, decodedBatch, applied, nil
}

func (app *App) registerCRDTRoutes() {
	if app == nil || app.Router == nil || app.CRDT == nil {
		return
	}
	mutateHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DocID         string `json:"doc_id"`
			Register      string `json:"register,omitempty"`
			Value         any    `json:"value,omitempty"`
			Counter       string `json:"counter,omitempty"`
			Delta         int64  `json:"delta,omitempty"`
			SetKey        string `json:"set_key,omitempty"`
			Element       string `json:"element,omitempty"`
			AWSetKey      string `json:"awset_key,omitempty"`
			AWSetAdd      string `json:"awset_add,omitempty"`
			AWSetRemove   string `json:"awset_remove,omitempty"`
			TextKey       string `json:"text_key,omitempty"`
			TextIdx       int    `json:"text_index,omitempty"`
			TextVal       string `json:"text_val,omitempty"`
			TextDeleteLen int    `json:"text_delete_len,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		doc := app.CRDT.Document(req.DocID)
		if req.Register != "" {
			doc.SetRegister(req.Register, req.Value)
		}
		if req.Counter != "" {
			doc.AddCounter(req.Counter, req.Delta)
		}
		if req.SetKey != "" && req.Element != "" {
			doc.AddSetElement(req.SetKey, req.Element)
		}
		if req.AWSetKey != "" && req.AWSetAdd != "" {
			doc.AddAWSetElement(req.AWSetKey, req.AWSetAdd)
		}
		if req.AWSetKey != "" && req.AWSetRemove != "" {
			doc.RemoveAWSetElement(req.AWSetKey, req.AWSetRemove)
		}
		if req.TextKey != "" && req.TextVal != "" {
			_, _ = doc.InsertText(req.TextKey, req.TextIdx, req.TextVal)
		}
		if req.TextKey != "" && req.TextDeleteLen > 0 {
			_, _ = doc.DeleteText(req.TextKey, req.TextIdx, req.TextDeleteLen)
		}
		_ = app.CRDT.PersistDocument(doc.DocID)
		env := app.CRDT.BroadcastConvergence(req.DocID)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"doc_id":        doc.DocID,
			"merkle_digest": env.MerkleDigest,
			"state":         env.State,
		})
	}
	stateHandler := func(w http.ResponseWriter, r *http.Request) {
		docID := r.URL.Query().Get("doc_id")
		doc := app.CRDT.Document(docID)
		var syncStats crdt.SyncStats
		if app.CRDT.SyncNode != nil {
			syncStats = app.CRDT.SyncNode.Stats()
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"doc_id":        doc.DocID,
			"merkle_digest": doc.MerkleDigest(),
			"vclock":        doc.VClock,
			"state":         doc.SnapshotMap(),
			"sync_stats":    syncStats,
		})
	}
	syncTCPHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerAddr string `json:"peer_addr"`
			DocID    string `json:"doc_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		rep, err := app.CRDT.SyncTCPWithPeer(r.Context(), req.PeerAddr, req.DocID)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, crdt.ErrAuthFailed) {
				status = http.StatusUnauthorized
			}
			_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "report": rep})
	}

	for _, prefix := range []string{"/_rawgo/crdt", "/api/crdt"} {
		app.Router.Post(prefix+"/mutate", mutateHandler)
		app.Router.Get(prefix+"/state", stateHandler)
		app.Router.Post(prefix+"/sync-tcp", syncTCPHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("crdt.state", func(c *rawunified.WSContext) error {
			var req struct {
				DocID string `json:"doc_id"`
			}
			_ = c.Bind(&req)
			doc := app.CRDT.Document(req.DocID)
			return c.Reply(200, map[string]any{
				"ok":            true,
				"doc_id":        doc.DocID,
				"merkle_digest": doc.MerkleDigest(),
				"state":         doc.SnapshotMap(),
			})
		})
	}
}
