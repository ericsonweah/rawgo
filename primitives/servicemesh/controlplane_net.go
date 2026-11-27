package servicemesh

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const maxControlPlaneBodyBytes = 4 << 20 // 4 MiB

// ComputeMeshSignature computes a hex-encoded HMAC-SHA256 signature for an xDS HTTP request.
func ComputeMeshSignature(secret []byte, method, path string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(strings.ToUpper(method)))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(path))
	mac.Write([]byte{'\n'})
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyMeshSignature(secret []byte, method, path string, body []byte, headerSig string) bool {
	if len(secret) == 0 {
		return true
	}
	sigHex := strings.TrimSpace(headerSig)
	sigHex = strings.TrimPrefix(sigHex, "sha256=")
	provided, err := hex.DecodeString(sigHex)
	if err != nil || len(provided) != sha256.Size {
		return false
	}

	// Primary canonical signature over method + "\n" + path + "\n" + body
	macCanonical := hmac.New(sha256.New, secret)
	macCanonical.Write([]byte(strings.ToUpper(method)))
	macCanonical.Write([]byte{'\n'})
	macCanonical.Write([]byte(path))
	macCanonical.Write([]byte{'\n'})
	macCanonical.Write(body)
	if hmac.Equal(provided, macCanonical.Sum(nil)) {
		return true
	}

	// Also accept direct HMAC-SHA256 over raw body bytes for external HTTP clients
	macBody := hmac.New(sha256.New, secret)
	macBody.Write(body)
	return hmac.Equal(provided, macBody.Sum(nil))
}

// HTTPHandler exposes the xDS ControlPlane over HTTP/1.1 & HTTP/2:
//   - GET  /xds/v1/snapshot (returns latest ResourceSnapshot JSON, ETag / 304 If-None-Match)
//   - POST /xds/v1/publish  (publishes a ResourceSnapshot)
//   - POST /xds/v1/ack      (records remote sidecar DiscoveryResponse ACK/NACK)
//   - GET  /xds/v1/watch    (SSE push stream or long-poll notification when snapshot changes)
//   - GET  /xds/v1/history  (returns DiscoveryResponse ACK/NACK history)
//   - GET  /xds/v1/stats    (returns ControlPlaneStats)
//
// When len(secret) > 0, requests must present a valid constant-time HMAC-SHA256 X-Mesh-Signature header.
func (cp *ControlPlane) HTTPHandler(secret []byte) http.Handler {
	secretCopy := append([]byte(nil), secret...)
	mux := http.NewServeMux()

	readAndAuth := func(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
		var body []byte
		if r.Body != nil && r.Body != http.NoBody {
			limited := http.MaxBytesReader(w, r.Body, maxControlPlaneBodyBytes)
			b, err := io.ReadAll(limited)
			if err != nil {
				http.Error(w, "servicemesh: invalid or oversized request body", http.StatusBadRequest)
				return nil, false
			}
			body = b
		}
		if len(secretCopy) > 0 {
			if !verifyMeshSignature(secretCopy, r.Method, r.URL.Path, body, r.Header.Get("X-Mesh-Signature")) {
				http.Error(w, "servicemesh: invalid or missing X-Mesh-Signature", http.StatusUnauthorized)
				return nil, false
			}
		}
		return body, true
	}

	mux.HandleFunc("/xds/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := readAndAuth(w, r); !ok {
			return
		}

		snap, hasSnap := cp.LatestSnapshot()
		if !hasSnap {
			http.Error(w, "servicemesh: no snapshot published", http.StatusNotFound)
			return
		}

		etag := fmt.Sprintf("%q", snap.Version)
		w.Header().Set("ETag", etag)
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
			if inm == etag || strings.Trim(inm, "\"") == snap.Version {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}

		writeJSON(w, http.StatusOK, snap)
	})

	mux.HandleFunc("/xds/v1/publish", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, ok := readAndAuth(w, r)
		if !ok {
			return
		}
		var snap ResourceSnapshot
		if err := json.Unmarshal(body, &snap); err != nil {
			http.Error(w, fmt.Sprintf("servicemesh: invalid snapshot JSON: %v", err), http.StatusBadRequest)
			return
		}
		resps := cp.PublishSnapshot(snap)
		writeJSON(w, http.StatusOK, map[string]any{
			"version":   snap.Version,
			"responses": resps,
		})
	})

	mux.HandleFunc("/xds/v1/ack", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, ok := readAndAuth(w, r)
		if !ok {
			return
		}
		var dresp DiscoveryResponse
		if err := json.Unmarshal(body, &dresp); err != nil {
			http.Error(w, fmt.Sprintf("servicemesh: invalid DiscoveryResponse JSON: %v", err), http.StatusBadRequest)
			return
		}
		cp.RecordDiscoveryResponse(dresp)
		writeJSON(w, http.StatusOK, map[string]any{"recorded": true})
	})

	mux.HandleFunc("/xds/v1/watch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := readAndAuth(w, r); !ok {
			return
		}

		sinceVer := strings.Trim(strings.TrimSpace(r.URL.Query().Get("since_version")), "\"")
		if sinceVer == "" {
			sinceVer = strings.Trim(strings.TrimSpace(r.Header.Get("If-None-Match")), "\"")
		}
		isSSE := strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
			strings.EqualFold(r.URL.Query().Get("stream"), "sse")

		if isSSE {
			flusher, canFlush := w.(http.Flusher)
			if !canFlush {
				http.Error(w, "streaming unsupported", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()

			lastSent := sinceVer
			for {
				snap, hasSnap, waitCh := cp.snapshotAndWatchChan()
				if hasSnap && snap.Version != lastSent {
					payload, _ := json.Marshal(snap)
					_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload)
					flusher.Flush()
					lastSent = snap.Version
					continue
				}
				select {
				case <-r.Context().Done():
					return
				case <-waitCh:
				}
			}
		}

		// Long-poll JSON watch: return immediately if a newer version already exists, else wait for publish or ctx cancel.
		for {
			snap, hasSnap, waitCh := cp.snapshotAndWatchChan()
			if hasSnap && snap.Version != sinceVer {
				w.Header().Set("ETag", fmt.Sprintf("%q", snap.Version))
				writeJSON(w, http.StatusOK, snap)
				return
			}
			select {
			case <-r.Context().Done():
				w.WriteHeader(http.StatusRequestTimeout)
				return
			case <-waitCh:
			}
		}
	})

	mux.HandleFunc("/xds/v1/history", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := readAndAuth(w, r); !ok {
			return
		}
		writeJSON(w, http.StatusOK, cp.DiscoveryHistory())
	})

	mux.HandleFunc("/xds/v1/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if _, ok := readAndAuth(w, r); !ok {
			return
		}
		writeJSON(w, http.StatusOK, cp.Stats())
	})

	return mux
}

func (cp *ControlPlane) snapshotAndWatchChan() (ResourceSnapshot, bool, chan struct{}) {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	ch := cp.notifyCh
	if cp.latestVer == "" {
		return ResourceSnapshot{}, false, ch
	}
	snap, ok := cp.snapshots[cp.latestVer]
	return snap, ok, ch
}

func writeJSON(w http.ResponseWriter, statusCode int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(v)
}

// SyncOnceHTTP pulls the latest ResourceSnapshot from controlPlaneURL/xds/v1/snapshot,
// runs ApplySnapshot (retaining last-known-good state on NACK), and reports the ACK/NACK
// DiscoveryResponse back to controlPlaneURL/xds/v1/ack.
func (sp *SidecarProxy) SyncOnceHTTP(ctx context.Context, controlPlaneURL string, secret []byte) (DiscoveryResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseURL := strings.TrimRight(strings.TrimSpace(controlPlaneURL), "/")
	if baseURL == "" {
		return DiscoveryResponse{}, fmt.Errorf("servicemesh: controlPlaneURL is required")
	}

	client := &http.Client{
		Transport: sp.sharedTransport(),
		Timeout:   10 * time.Second,
	}

	snapPath := "/xds/v1/snapshot"
	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+snapPath, nil)
	if err != nil {
		return DiscoveryResponse{}, err
	}
	activeVer := sp.ActiveVersion()
	if activeVer != "" {
		getReq.Header.Set("If-None-Match", fmt.Sprintf("%q", activeVer))
	}
	if len(secret) > 0 {
		getReq.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodGet, snapPath, nil))
	}

	resp, err := client.Do(getReq)
	if err != nil {
		return DiscoveryResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return DiscoveryResponse{
			NodeID:        sp.nodeID,
			Version:       activeVer,
			ACK:           true,
			ActiveVersion: activeVer,
			Timestamp:     time.Now().UTC(),
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return DiscoveryResponse{}, fmt.Errorf("servicemesh: GET %s returned HTTP %d: %s", snapPath, resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var snap ResourceSnapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxControlPlaneBodyBytes)).Decode(&snap); err != nil {
		return DiscoveryResponse{}, fmt.Errorf("servicemesh: decode snapshot JSON: %w", err)
	}

	dresp := sp.ApplySnapshot(snap)

	ackPath := "/xds/v1/ack"
	ackPayload, err := json.Marshal(dresp)
	if err != nil {
		return dresp, err
	}
	ackReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+ackPath, bytes.NewReader(ackPayload))
	if err != nil {
		return dresp, err
	}
	ackReq.Header.Set("Content-Type", "application/json")
	if len(secret) > 0 {
		ackReq.Header.Set("X-Mesh-Signature", ComputeMeshSignature(secret, http.MethodPost, ackPath, ackPayload))
	}

	ackHTTPResp, err := client.Do(ackReq)
	if err != nil {
		return dresp, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(ackHTTPResp.Body, 4096))
	_ = ackHTTPResp.Body.Close()
	if ackHTTPResp.StatusCode != http.StatusOK {
		return dresp, fmt.Errorf("servicemesh: POST %s returned HTTP %d", ackPath, ackHTTPResp.StatusCode)
	}

	return dresp, nil
}

// StartActiveHealthProber launches a background goroutine that actively probes cluster endpoints
// at interval (with per-probe timeout) via HTTP GET /healthz or TCP dial, ejecting unhealthy
// endpoints and recovering previously ejected endpoints once healthy.
//
// Probing stops cleanly when ctx is canceled or SidecarProxy.Close() is called.
func (sp *SidecarProxy) StartActiveHealthProber(ctx context.Context, interval, timeout time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	sp.closeMu.Lock()
	if sp.closed {
		sp.closeMu.Unlock()
		return
	}
	if sp.proberCancel != nil {
		sp.proberCancel()
	}
	pCtx, cancel := context.WithCancel(ctx)
	sp.proberCancel = cancel
	sp.bgWg.Add(1)
	sp.closeMu.Unlock()

	go func() {
		defer sp.bgWg.Done()
		sp.ProbeEndpointsOnce(pCtx, timeout)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-pCtx.Done():
				return
			case <-ticker.C:
				sp.ProbeEndpointsOnce(pCtx, timeout)
			}
		}
	}()
}

// ProbeEndpointsOnce executes one active health check sweep across all configured clusters and endpoints.
func (sp *SidecarProxy) ProbeEndpointsOnce(ctx context.Context, timeout time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	st := sp.state.Load()
	if st == nil || len(st.clusters) == 0 {
		return
	}

	httpClient := &http.Client{
		Transport: sp.sharedTransport(),
		Timeout:   timeout,
	}

	for _, cl := range st.clusters {
		for _, ep := range cl.endpoints {
			if ctx.Err() != nil {
				return
			}
			spec := *ep.specPtr.Load()
			healthy := probeSingleEndpoint(ctx, httpClient, spec, timeout)
			now := time.Now()
			nowNano := now.UnixNano()

			if healthy {
				if !ep.isHealthyNano(nowNano) {
					ep.ejectedUntilNano.Store(0)
					ep.consecutive5xx.Store(0)
				}
			} else {
				wasHealthy := ep.isHealthyNano(nowNano)
				ejectDur := cl.outlierPolicy.BaseEjectionTime
				if ejectDur <= 0 {
					ejectDur = 30 * time.Second
				}
				ep.ejectedUntilNano.Store(now.Add(ejectDur).UnixNano())
				if wasHealthy {
					ep.ejectionCount.Add(1)
					sp.outlierEjectionsTotal.Add(1)
				}
			}
		}
	}
}

func probeSingleEndpoint(ctx context.Context, client *http.Client, spec EndpointSpec, timeout time.Duration) bool {
	probeMode := ""
	healthPath := "/healthz"
	if spec.Labels != nil {
		probeMode = strings.ToLower(strings.TrimSpace(spec.Labels["probe"]))
		if p := strings.TrimSpace(spec.Labels["health_path"]); p != "" {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			healthPath = p
		}
	}
	if probeMode == "none" {
		return true
	}

	scheme, host, basePath, err := resolveUpstreamBaseURL("http", spec.Address)
	if err != nil || host == "" {
		return false
	}

	if probeMode == "tcp" {
		d := net.Dialer{Timeout: timeout}
		conn, dialErr := d.DialContext(ctx, "tcp", host)
		if dialErr != nil {
			return false
		}
		_ = conn.Close()
		return true
	}

	probeURL := fmt.Sprintf("%s://%s%s%s", scheme, host, basePath, healthPath)
	pCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}
