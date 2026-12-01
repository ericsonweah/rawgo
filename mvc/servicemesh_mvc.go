package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/discovery"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

// ServiceMeshManager integrates the standalone xDS-Style Control Plane and P2C/Peak-EWMA
// Sidecar Proxy (`primitives/servicemesh` v0.2.0) with `app.Discovery`, `app.Proxy`, and `app.Mesh`.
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

// Shutdown cancels active health probers and hanging shadow mirror requests within ctx's deadline
// and closes pooled sidecar upstream transports.
func (m *ServiceMeshManager) Shutdown(ctx context.Context) error {
	if m == nil || m.Sidecar == nil {
		return nil
	}
	return m.Sidecar.Shutdown(ctx)
}

// Close drains background shadow-mirroring workers and closes pooled sidecar upstream transports.
func (m *ServiceMeshManager) Close() error {
	if m == nil || m.Sidecar == nil {
		return nil
	}
	return m.Sidecar.Close()
}

// ProxyHandler returns a live L7 HTTP reverse proxy handler backed by SidecarProxy v0.2.0.
func (m *ServiceMeshManager) ProxyHandler(opts servicemesh.ProxyOptions) http.Handler {
	return m.Sidecar.ProxyHandler(opts)
}

// SyncClusterFromDiscovery resolves eligible instances from app.Discovery and publishes a live
// xDS ResourceSnapshot onto m.ControlPlane and m.Sidecar through their public APIs.
func (m *ServiceMeshManager) SyncClusterFromDiscovery(ctx context.Context, namespace, service, routePrefix string) ([]servicemesh.DiscoveryResponse, error) {
	if m == nil || m.app == nil || m.app.Discovery == nil {
		return nil, fmt.Errorf("mvc/servicemesh: discovery registry not configured")
	}
	res, err := m.app.Discovery.Resolve(ctx, discovery.ResolveQuery{
		Namespace: namespace,
		Service:   service,
	})
	if err != nil {
		return nil, err
	}
	eps := make([]servicemesh.EndpointSpec, 0, len(res.Instances))
	for _, inst := range res.Instances {
		if len(inst.Endpoints) == 0 {
			continue
		}
		addr := strings.TrimPrefix(strings.TrimPrefix(inst.Endpoints[0].Address, "http://"), "https://")
		w := inst.Weight
		if w <= 0 {
			w = 100
		}
		eps = append(eps, servicemesh.EndpointSpec{
			ID:      inst.InstanceID,
			Address: addr,
			Weight:  w,
			Zone:    inst.Zone,
			Labels:  inst.Metadata,
		})
	}
	snap := servicemesh.ResourceSnapshot{
		Version: fmt.Sprintf("disc-%s-%d", service, res.Revision),
		Clusters: []servicemesh.ClusterSpec{
			{
				Name:      service,
				Endpoints: eps,
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:       service + "-route",
				PathPrefix: routePrefix,
				Targets:    []servicemesh.WeightedClusterTarget{{Cluster: service, Weight: 100}},
				MaxRetries: 1,
				Timeout:    5 * time.Second,
			},
		},
	}
	return m.PublishSnapshot(snap), nil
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

	m.app.Router.Get("/api/servicemesh/stats", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"sidecar":       m.Sidecar.Stats(),
			"control_plane": m.ControlPlane.Stats(),
		})
	})

	m.app.Router.Get("/_rawgo/servicemesh/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"active_version":  m.Sidecar.ActiveVersion(),
			"sidecar_stats":   m.Sidecar.Stats(),
			"sync_history":    m.SyncTracker.History(),
			"mirrored_events": m.Sidecar.MirroredEvents(),
			"history":         m.ControlPlane.DiscoveryHistory(),
		})
	})
}
