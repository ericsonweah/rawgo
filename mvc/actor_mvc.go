package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mesh"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// ActorManager integrates primitives/actor (Erlang/Akka-style PIDs, bounded/priority mailboxes,
// OneForOne/AllForOne supervision trees, dead-letter office, and virtual grains) with app.Mesh
// for location-transparent ChaCha20-Poly1305 encrypted remote actor messaging.
type ActorManager struct {
	app         *App
	System      *actor.System
	mu          sync.RWMutex
	sentPackets []mesh.Packet
}

func (app *App) configureActorIntegration() error {
	nodeName := "mesh-node-1"
	if app.Mesh != nil && app.Mesh.LocalNode != nil && strings.TrimSpace(app.Mesh.LocalNode.Identity().NodeID) != "" {
		nodeName = app.Mesh.LocalNode.Identity().NodeID
	}
	sys := actor.NewSystem(nodeName)
	am := &ActorManager{
		app:    app,
		System: sys,
	}

	// Register location-transparent remote transport over app.Mesh
	sys.SetRemoteTransport(func(env actor.RemoteEnvelope) error {
		if app.Mesh == nil || app.Mesh.LocalNode == nil {
			return actor.ErrNoRemoteTransport
		}
		meshEnv := mesh.ActorMeshEnvelope{
			TargetNode: env.Target.Node,
			TargetID:   env.Target.ID,
			SenderNode: env.Sender.Node,
			SenderID:   env.Sender.ID,
			HighPri:    env.HighPri,
			Payload:    env.Payload,
		}
		pkt, err := app.Mesh.LocalNode.SealActorEnvelope(env.Target.Node, meshEnv)
		if err != nil {
			return err
		}
		am.mu.Lock()
		am.sentPackets = append(am.sentPackets, pkt)
		am.mu.Unlock()
		return nil
	})

	app.Actors = am
	app.registerActorRoutes()
	return nil
}

// ReceiveMeshActorPacket decrypts an incoming ChaCha20-Poly1305 mesh packet (`protocol = "actor"`)
// using the target peer's mesh.Node (or LocalNode) and delivers the message into the Actor System.
func (am *ActorManager) ReceiveMeshActorPacket(pkt mesh.Packet) error {
	if am.app == nil || am.app.Mesh == nil || am.app.Mesh.LocalNode == nil {
		return actor.ErrNoRemoteTransport
	}
	openNode := am.app.Mesh.LocalNode
	if peerNode, ok := am.app.Mesh.PeerNodes[pkt.ReceiverID]; ok && peerNode != nil {
		openNode = peerNode
	}
	meshEnv, err := openNode.OpenActorEnvelope(pkt)
	if err != nil {
		return err
	}
	return am.System.DeliverRemote(actor.RemoteEnvelope{
		Target:  actor.PID{Node: meshEnv.TargetNode, ID: meshEnv.TargetID},
		Sender:  actor.PID{Node: meshEnv.SenderNode, ID: meshEnv.SenderID},
		HighPri: meshEnv.HighPri,
		Payload: meshEnv.Payload,
	})
}

// SentMeshPackets returns a copy of encrypted mesh actor packets sealed by this node's remote transport.
func (am *ActorManager) SentMeshPackets() []mesh.Packet {
	am.mu.RLock()
	defer am.mu.RUnlock()
	out := make([]mesh.Packet, len(am.sentPackets))
	copy(out, am.sentPackets)
	return out
}

func (app *App) registerActorRoutes() {
	if app == nil || app.Router == nil || app.Actors == nil {
		return
	}

	sendHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Node    string `json:"node"`
			ID      string `json:"id"`
			Message any    `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		target := actor.PID{Node: req.Node, ID: req.ID}
		if target.Node == "" {
			target.Node = app.Actors.System.NodeName()
		}
		if err := app.Actors.System.Send(target, req.Message); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ctx := context.Background()
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:    "actor.message_sent",
				Payload: map[string]any{"target": target.URI()},
			})
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "target": target.URI()})
	}

	deadLettersHandler := func(w http.ResponseWriter, _ *http.Request) {
		dls := app.Actors.System.DeadLetters()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"dead_letters": dls,
			"count":        len(dls),
		})
	}

	for _, prefix := range []string{"/_rawgo/actor", "/api/actor"} {
		app.Router.Post(prefix+"/send", sendHandler)
		app.Router.Get(prefix+"/deadletters", deadLettersHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("actor.send", func(c *rawunified.WSContext) error {
			var req struct {
				Node    string `json:"node"`
				ID      string `json:"id"`
				Message any    `json:"message"`
			}
			_ = c.Bind(&req)
			target := actor.PID{Node: req.Node, ID: req.ID}
			if target.Node == "" {
				target.Node = app.Actors.System.NodeName()
			}
			if err := app.Actors.System.Send(target, req.Message); err != nil {
				return c.Reply(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.Reply(200, map[string]any{"ok": true, "target": target.URI()})
		})
	}
}
