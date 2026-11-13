package mvc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

// ServiceMeshManager integrates the standalone xDS-Style Control Plane and P2C/Peak-EWMA
// Sidecar Proxy (`primitives/servicemesh`) with `app.Proxy` and `app.Mesh` zero-trust mTLS identity.
type ServiceMeshManager struct {
	app          *App
	mu           sync.RWMutex
	ControlPlane *servicemesh.ControlPlane
	Sidecar      *servicemesh.SidecarProxy
	SyncTracker  *proxy.XDSSnapshotSyncTracker
	clusterSpecs map[string][]proxy.XDSEndpointEntry
}

func (a *App) configureServiceMeshIntegration() error {
	nodeID := "sidecar-local"
	if a.Mesh != nil && a.Mesh.LocalNode != nil {
		if id := strings.TrimSpace(a.Mesh.LocalNode.Identity().NodeID); id != "" {
			nodeID = id
		}
	}
	cp := servicemesh.NewControlPlane()
	sc := servicemesh.NewSidecarProxy(nodeID)
	cp.RegisterSidecar(sc)

	mgr := &ServiceMeshManager{
		app:          a,
		ControlPlane: cp,
		Sidecar:      sc,
		SyncTracker:  proxy.NewXDSSnapshotSyncTracker(),
		clusterSpecs: make(map[string][]proxy.XDSEndpointEntry),
	}
	a.ServiceMesh = mgr
	mgr.registerRoutes()
	return nil
}

// PublishSnapshot pushes a versioned xDS ResourceSnapshot to the ControlPlane and local Sidecar,
// records sync telemetry in `proxy.XDSSnapshotSyncTracker`, and converts healthy endpoints for `app.Proxy`.
func (m *ServiceMeshManager) PublishSnapshot(snap servicemesh.ResourceSnapshot) []servicemesh.DiscoveryResponse {
	resps := m.ControlPlane.PublishSnapshot(snap)
	allAck := len(resps) > 0
	for _, r := range resps {
		if !r.ACK {
			allAck = false
		}
	}
	if allAck {
		m.mu.Lock()
		for _, cl := range snap.Clusters {
			entries := make([]proxy.XDSEndpointEntry, 0, len(cl.Endpoints))
			for _, ep := range cl.Endpoints {
				entries = append(entries, proxy.XDSEndpointEntry{
					ID:      ep.ID,
					Address: ep.Address,
					Weight:  ep.Weight,
					Zone:    ep.Zone,
					Labels:  ep.Labels,
				})
			}
			m.clusterSpecs[cl.Name] = entries
			m.SyncTracker.RecordSync(snap.Version, cl.Name, len(entries))
		}
		m.mu.Unlock()
	}
	return resps
}

// ProxyBackendsForCluster returns `proxy.BackendConfig` entries converted from the active xDS cluster.
func (m *ServiceMeshManager) ProxyBackendsForCluster(clusterName string) []proxy.BackendConfig {
	m.mu.RLock()
	entries := m.clusterSpecs[strings.TrimSpace(clusterName)]
	m.mu.RUnlock()
	return proxy.ConvertXDSEndpointsToBackends(entries)
}

func (m *ServiceMeshManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/servicemesh/snapshot", func(w http.ResponseWriter, r *http.Request) {
		var snap servicemesh.ResourceSnapshot
		if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		resps := m.PublishSnapshot(snap)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"responses":      resps,
			"active_version": m.Sidecar.ActiveVersion(),
			"sync_history":   m.SyncTracker.History(),
		})
	})

	m.app.Router.Post("/api/servicemesh/route", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path    string            `json:"path"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.Path == "" {
			req.Path = "/"
		}
		probeReq := httptest.NewRequest(http.MethodGet, req.Path, nil)
		for k, v := range req.Headers {
			probeReq.Header.Set(k, v)
		}
		dec, err := m.Sidecar.RouteRequest(probeReq, time.Now().UTC())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		mTLSNode := ""
		if m.app != nil && m.app.Mesh != nil && m.app.Mesh.LocalNode != nil {
			mTLSNode = m.app.Mesh.LocalNode.Identity().NodeID
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"decision":        dec,
			"mtls_node_id":    mTLSNode,
			"mirrored_events": m.Sidecar.MirroredEvents(),
		})
	})

	m.app.Router.Get("/_rawgo/servicemesh/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"active_version":  m.Sidecar.ActiveVersion(),
			"sync_history":    m.SyncTracker.History(),
			"mirrored_events": m.Sidecar.MirroredEvents(),
			"history":         m.ControlPlane.DiscoveryHistory(),
		})
	})
}
