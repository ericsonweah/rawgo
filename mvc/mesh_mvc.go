package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// MeshManager integrates primitives/mesh (WireGuard-style Noise protocol handshake,
// ChaCha20-Poly1305 multiprotocol packet framing, 64-bit sliding replay window,
// automatic peer session rotation, and mTLS 1.3 config) with app.Cluster, app.Raft, and app.UnifiedServer.
type MeshManager struct {
	mu        sync.RWMutex
	app       *App
	LocalNode *mesh.Node
	PeerNodes map[string]*mesh.Node
}

func (app *App) configureMeshIntegration() error {
	localID, err := mesh.GeneratePeerIdentity("mesh-node-1", "127.0.0.1:9601")
	if err != nil {
		return err
	}
	localNode, err := mesh.NewNode(mesh.Config{
		Identity:           localID,
		RekeyAfterMessages: 64,
	})
	if err != nil {
		return err
	}

	peerNodes := make(map[string]*mesh.Node)
	for i, peerName := range []string{"raft-peer-2", "raft-peer-3"} {
		pid, err := mesh.GeneratePeerIdentity(peerName, fmt.Sprintf("127.0.0.1:%d", 9602+i))
		if err != nil {
			return err
		}
		pNode, err := mesh.NewNode(mesh.Config{
			Identity:           pid,
			RekeyAfterMessages: 64,
		})
		if err != nil {
			return err
		}
		_ = localNode.RegisterPeer(pid.PublicPeerInfo())
		_ = pNode.RegisterPeer(localID.PublicPeerInfo())
		peerNodes[peerName] = pNode
	}

	mm := &MeshManager{
		app:       app,
		LocalNode: localNode,
		PeerNodes: peerNodes,
	}
	// Establish default zero-trust Noise tunnels with the cluster/raft peers
	for peerName := range peerNodes {
		_, _ = mm.EstablishPeerTunnel(peerName)
	}

	app.Mesh = mm
	app.registerMeshRoutes()
	return nil
}

// RegisterPeerNode registers an in-process or remote peer identity and optional peer Node.
func (mm *MeshManager) RegisterPeerNode(peerIdentity mesh.PeerIdentity, peerNode *mesh.Node) error {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	if err := mm.LocalNode.RegisterPeer(peerIdentity.PublicPeerInfo()); err != nil {
		return err
	}
	if peerNode != nil {
		_ = peerNode.RegisterPeer(mm.LocalNode.Identity())
		mm.PeerNodes[peerIdentity.NodeID] = peerNode
	}
	return nil
}

// EstablishPeerTunnel executes a full mutual Noise-IK handshake between LocalNode and peerID.
func (mm *MeshManager) EstablishPeerTunnel(peerID string) (*mesh.PeerSession, error) {
	mm.mu.RLock()
	peerNode, ok := mm.PeerNodes[peerID]
	mm.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", mesh.ErrUnknownPeer, peerID)
	}

	initMsg, err := mm.LocalNode.InitiateHandshake(peerID)
	if err != nil {
		return nil, err
	}
	respMsg, _, err := peerNode.RespondHandshake(initMsg)
	if err != nil {
		return nil, err
	}
	sess, err := mm.LocalNode.FinalizeHandshake(respMsg)
	if err != nil {
		return nil, err
	}
	mm.broadcastLive("mesh.handshake_completed", map[string]any{
		"session_id": sess.SessionID,
		"local_id":   sess.LocalID,
		"peer_id":    sess.PeerID,
		"key_epoch":  sess.KeyEpoch,
	})
	return sess, nil
}

// SendEncryptedEnvelope seals payload inside a ChaCha20-Poly1305 mesh Packet for peerID under protocol,
// transmits the binary RGMS wire frame, and opens/verifies it at the destination peer (checking the 64-bit replay bitmap).
func (mm *MeshManager) SendEncryptedEnvelope(peerID, protocol string, payload []byte) (mesh.Packet, []byte, error) {
	mm.mu.RLock()
	peerNode, hasPeer := mm.PeerNodes[peerID]
	mm.mu.RUnlock()

	pkt, err := mm.LocalNode.SealPacket(peerID, protocol, payload)
	if err != nil {
		return mesh.Packet{}, nil, err
	}
	wire := mesh.EncodePacket(pkt)
	decoded, err := mesh.DecodePacket(wire)
	if err != nil {
		return mesh.Packet{}, nil, err
	}
	if !hasPeer {
		return decoded, nil, nil
	}
	opened, err := peerNode.OpenPacket(decoded)
	if err != nil {
		return decoded, nil, err
	}
	return decoded, opened, nil
}

// ProposeEncryptedRaftKV encrypts a Raft KV command over the zero-trust Noise mesh tunnel to peerID
// and commits it through app.Raft.
func (mm *MeshManager) ProposeEncryptedRaftKV(ctx context.Context, peerID, key string, value []byte) (mesh.Packet, any, error) {
	frame, err := json.Marshal(map[string]string{
		"op":    "raft.propose",
		"key":   key,
		"value": string(value),
	})
	if err != nil {
		return mesh.Packet{}, nil, err
	}
	pkt, opened, err := mm.SendEncryptedEnvelope(peerID, "raft", frame)
	if err != nil {
		return mesh.Packet{}, nil, err
	}
	var cmd map[string]string
	if err := json.Unmarshal(opened, &cmd); err != nil {
		return pkt, nil, err
	}
	if mm.app != nil && mm.app.Raft != nil {
		res, err := mm.app.Raft.ProposeKV(ctx, cmd["key"], []byte(cmd["value"]))
		return pkt, res, err
	}
	return pkt, cmd, nil
}

// RotateSessionKeys rotates the directional ChaCha20-Poly1305 session keys for peerID to the next epoch.
func (mm *MeshManager) RotateSessionKeys(peerID string) (uint32, error) {
	epoch, err := mm.LocalNode.RotateSessionKeys(peerID)
	if err != nil {
		return 0, err
	}
	mm.broadcastLive("mesh.session_rotated", map[string]any{
		"peer_id":   peerID,
		"key_epoch": epoch,
	})
	return epoch, nil
}

// Status returns the local mesh identity, registered peers, and active session diagnostics.
func (mm *MeshManager) Status() map[string]any {
	return map[string]any{
		"identity": mm.LocalNode.Identity(),
		"peers":    mm.LocalNode.Peers(),
		"sessions": mm.LocalNode.Sessions(),
	}
}

func (mm *MeshManager) broadcastLive(eventName string, payload any) {
	if mm.app == nil {
		return
	}
	ctx := context.Background()
	if mm.app.Events != nil {
		_ = mm.app.Events.Publish(ctx, event.Event{
			Name:    eventName,
			Payload: payload,
		})
	}
	mm.app.PublishLiveEnvelope(ctx, "mesh", eventName, "mesh", payload)
}

func (app *App) registerMeshRoutes() {
	if app == nil || app.Router == nil || app.Mesh == nil {
		return
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"status": app.Mesh.Status(),
		})
	}
	handshakeHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID string `json:"peer_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		sess, err := app.Mesh.EstablishPeerTunnel(req.PeerID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"session_id": sess.SessionID,
			"peer_id":    sess.PeerID,
			"key_epoch":  sess.KeyEpoch,
		})
	}
	sendHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID   string `json:"peer_id"`
			Protocol string `json:"protocol"`
			Payload  string `json:"payload"`
			Key      string `json:"key,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if req.Protocol == "" {
			req.Protocol = "cluster"
		}
		if req.Protocol == "raft" && req.Key != "" {
			pkt, res, err := app.Mesh.ProposeEncryptedRaftKV(r.Context(), req.PeerID, req.Key, []byte(req.Payload))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"session_id":  pkt.SessionID,
				"key_epoch":   pkt.KeyEpoch,
				"counter":     pkt.Counter,
				"raft_result": res,
			})
			return
		}
		pkt, opened, err := app.Mesh.SendEncryptedEnvelope(req.PeerID, req.Protocol, []byte(req.Payload))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"session_id": pkt.SessionID,
			"key_epoch":  pkt.KeyEpoch,
			"counter":    pkt.Counter,
			"decrypted":  string(opened),
		})
	}
	rekeyHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerID string `json:"peer_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		epoch, err := app.Mesh.RotateSessionKeys(req.PeerID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"peer_id":   req.PeerID,
			"key_epoch": epoch,
		})
	}

	for _, prefix := range []string{"/_rawgo/mesh", "/api/mesh"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Post(prefix+"/handshake", handshakeHandler)
		app.Router.Post(prefix+"/send", sendHandler)
		app.Router.Post(prefix+"/rekey", rekeyHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("mesh.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{"ok": true, "status": app.Mesh.Status()})
		})
		app.UnifiedServer.TCP().Route("MESH.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{"ok": true, "status": app.Mesh.Status()})
		})
		app.UnifiedServer.UDP().Route("MESH.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "status": app.Mesh.Status()})
		})
	}
}
