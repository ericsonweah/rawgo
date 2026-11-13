package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// CRDTManager integrates primitives/crdt (PNCounter, LWWElementSet, ORSet, RGAText,
// Hybrid Logical Clocks, VectorClocks, and Merkle anti-entropy digests) with app.Mesh
// and real-time /ws/live state convergence via primitives/live.
type CRDTManager struct {
	mu          sync.RWMutex
	app         *App
	NodeID      string
	docs        map[string]*crdt.Document
	LiveTracker *live.CRDTLiveChannelTracker
}

func (app *App) configureCRDTIntegration() error {
	cm := &CRDTManager{
		app:         app,
		NodeID:      "mesh-node-1",
		docs:        make(map[string]*crdt.Document),
		LiveTracker: live.NewCRDTLiveChannelTracker(),
	}
	app.CRDT = cm
	app.registerCRDTRoutes()
	return nil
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
	cm.BroadcastConvergence(docID)
	return pkt, decodedBatch, applied, nil
}

func (app *App) registerCRDTRoutes() {
	if app == nil || app.Router == nil || app.CRDT == nil {
		return
	}
	mutateHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DocID    string `json:"doc_id"`
			Register string `json:"register,omitempty"`
			Value    any    `json:"value,omitempty"`
			Counter  string `json:"counter,omitempty"`
			Delta    int64  `json:"delta,omitempty"`
			SetKey   string `json:"set_key,omitempty"`
			Element  string `json:"element,omitempty"`
			TextKey  string `json:"text_key,omitempty"`
			TextIdx  int    `json:"text_index,omitempty"`
			TextVal  string `json:"text_val,omitempty"`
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
		if req.TextKey != "" && req.TextVal != "" {
			_, _ = doc.InsertText(req.TextKey, req.TextIdx, req.TextVal)
		}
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
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"doc_id":        doc.DocID,
			"merkle_digest": doc.MerkleDigest(),
			"vclock":        doc.VClock,
			"state":         doc.SnapshotMap(),
		})
	}

	for _, prefix := range []string{"/_rawgo/crdt", "/api/crdt"} {
		app.Router.Post(prefix+"/mutate", mutateHandler)
		app.Router.Get(prefix+"/state", stateHandler)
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
