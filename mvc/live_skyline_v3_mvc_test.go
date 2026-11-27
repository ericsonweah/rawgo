package mvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestMVCLiveSkylineV3ClusterFailoverTimeTravelChunkedUploadAndTokenStreaming(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create two independent MVC App instances (Node A and Node B) bound to an active-active ClusterMesh
	sharedSessions, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	appNodeA := newLiveTestMVCApp(t, t.TempDir(), nil, sharedSessions)
	defer func() { _ = appNodeA.Shutdown(context.Background()) }()
	appNodeB := newLiveTestMVCApp(t, t.TempDir(), nil, sharedSessions)
	defer func() { _ = appNodeB.Shutdown(context.Background()) }()

	mesh := live.NewClusterMesh([]byte("mvc-skyline-cluster-secret-key-32b!!"))
	if _, err := appNodeA.BindLiveClusterMesh(mesh, "mvc-node-a"); err != nil {
		t.Fatalf("appNodeA.BindLiveClusterMesh: %v", err)
	}
	if _, err := appNodeB.BindLiveClusterMesh(mesh, "mvc-node-b"); err != nil {
		t.Fatalf("appNodeB.BindLiveClusterMesh: %v", err)
	}

	if err := appNodeA.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("appNodeA UnifiedServer.Start: %v", err)
	}
	if err := appNodeB.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("appNodeB UnifiedServer.Start: %v", err)
	}

	addrA := appNodeA.UnifiedServer.TCPAddr().String()
	baseURLA := "http://" + addrA
	wsURLA := "ws://" + addrA + "/_live"

	addrB := appNodeB.UnifiedServer.TCPAddr().String()
	baseURLB := "http://" + addrB
	wsURLB := "ws://" + addrB + "/_live"

	if err := appNodeA.LiveStore.SeedDocument(ctx, live.WorkspaceDocument{
		ID:        "doc-skyline-mvc",
		TenantID:  "acme",
		OwnerID:   "user-alice",
		Title:     "Skyline Initial Spec v1",
		Status:    "in_review",
		Severity:  "high",
		Summary:   "Initial multi-node Skyline specification before active-active cluster test.",
		Version:   1,
		UpdatedBy: "user-alice",
	}); err != nil {
		t.Fatalf("SeedDocument on Node A: %v", err)
	}

	aliceA := signInMVCProfile(t, baseURLA, wsURLA, "user-alice", "acme")
	bobB := signInMVCProfile(t, baseURLB, wsURLB, "user-bob", "acme")

	pageA, compID, snapA1 := aliceA.loadWorkspaceHTML(t, "doc-skyline-mvc")
	var csrfToken string
	reCSRF := regexp.MustCompile(`<meta\s+name="live-csrf"\s+content="([^"]+)"`)
	if m := reCSRF.FindStringSubmatch(pageA); len(m) >= 2 {
		csrfToken = m[1]
	}
	_, _, snapBob1 := bobB.loadWorkspaceHTML(t, "doc-skyline-mvc")

	wsA := aliceA.connectLiveWS(t)
	defer wsA.Close()
	wsB := bobB.connectLiveWS(t)
	defer wsB.Close()

	// Mount Alice on Node A and Bob on Node B
	for _, item := range []struct {
		conn *live.WSConn
		snap string
	}{
		{wsA, snapA1},
		{wsB, snapBob1},
	} {
		if err := item.conn.WriteJSON(live.Envelope{
			Version:   live.ProtocolVersion,
			Type:      "mount",
			ID:        compID,
			Component: "workspace-editor",
			Snapshot:  item.snap,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		ack := readUntilMVCEnvelope(t, item.conn, func(e live.Envelope) bool {
			return e.Type == "ack" && e.ID == compID
		})
		if ack.Status != "mounted" {
			t.Fatalf("expected mounted, got %+v", ack)
		}
	}

	// Frontier 1: Chunked & Resumable Upload over /_live/upload/chunk + LiveStream[T] O(1) audit entry
	chunk0 := []byte("RAWGO-SKYLINE-EVIDENCE-PART-0-")
	chunk1 := []byte("VERIFIED-SHA256-FINAL-PART-1")
	totalBytes := int64(len(chunk0) + len(chunk1))

	postChunkOp := func(body map[string]any) map[string]any {
		body["csrf"] = csrfToken
		rawReq, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, baseURLA+"/_live/upload/chunk", bytes.NewReader(rawReq))
		req.Header.Set("Origin", baseURLA)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrfToken)
		req.Header.Set("X-Tenant-ID", "acme")
		resp, err := aliceA.client.Do(req)
		if err != nil {
			t.Fatalf("POST /_live/upload/chunk: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chunk op %v failed (%d): %v", body["op"], resp.StatusCode, out)
		}
		return out
	}

	initRes := postChunkOp(map[string]any{
		"op":          "init",
		"fileName":    "architecture-proof.txt",
		"contentType": "text/plain",
		"totalBytes":  totalBytes,
	})
	uploadID := initRes["status"].(map[string]any)["uploadId"].(string)

	h0 := sha256.Sum256(chunk0)
	_ = postChunkOp(map[string]any{
		"op":          "append",
		"uploadId":    uploadID,
		"chunkIndex":  0,
		"chunkBase64": base64.StdEncoding.EncodeToString(chunk0),
		"chunkSha256": hex.EncodeToString(h0[:]),
	})
	h1 := sha256.Sum256(chunk1)
	_ = postChunkOp(map[string]any{
		"op":          "append",
		"uploadId":    uploadID,
		"chunkIndex":  1,
		"chunkBase64": base64.StdEncoding.EncodeToString(chunk1),
		"chunkSha256": hex.EncodeToString(h1[:]),
	})
	compRes := postChunkOp(map[string]any{
		"op":       "complete",
		"uploadId": uploadID,
	})
	finalRef := compRes["status"].(map[string]any)["file"].(map[string]any)["ref"].(string)
	if finalRef == "" {
		t.Fatalf("expected non-empty finalRef after chunk completion")
	}

	if err := wsA.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "AttachChunkedEvidence",
		ActionID: "mvc-act-chunk-1",
		Revision: 1,
		Params:   map[string]any{"value": finalRef},
	}); err != nil {
		t.Fatalf("AttachChunkedEvidence: %v", err)
	}
	chunkPatch := readUntilMVCEnvelope(t, wsA, func(e live.Envelope) bool {
		return e.Type == "patch" && e.ActionID == "mvc-act-chunk-1"
	})
	if chunkPatch.Effects == nil || len(chunkPatch.Effects.Streams) == 0 || chunkPatch.Effects.Streams[0].Target != "#audit-log-stream" || chunkPatch.Effects.Streams[0].Limit != 50 {
		t.Fatalf("expected LiveStream effect on #audit-log-stream with Limit=50, got %+v", chunkPatch.Effects)
	}
	if !strings.Contains(chunkPatch.HTML, "architecture-proof.txt") {
		t.Fatalf("expected FlashNotice to include architecture-proof.txt, got %s", chunkPatch.HTML)
	}

	// Frontier 2: Multi-Node Active-Active Save on Node A -> Broadcast to Bob on Node B -> Failover Alice to Node B
	if err := wsA.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-cluster-save-1",
		Revision: chunkPatch.Revision,
		Params: map[string]any{
			"title":            "Skyline Multi-Node Spec v2",
			"status":           "published",
			"severity":         "critical",
			"summary":          "Committed on Node A and replicated across active-active ClusterMesh to Node B.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("Save on Node A: %v", err)
	}
	savePatchA := readUntilMVCEnvelope(t, wsA, func(e live.Envelope) bool {
		return e.Type == "patch" && e.ActionID == "mvc-cluster-save-1"
	})
	if !strings.Contains(savePatchA.HTML, `data-committed-version="2"`) {
		t.Fatalf("expected v2 on Node A, got %s", savePatchA.HTML)
	}

	// Verify Bob on Node B receives the real-time broadcast patch across the ClusterMesh
	bobBroadcast := readUntilMVCEnvelope(t, wsB, func(e live.Envelope) bool {
		return e.Type == "patch" && strings.Contains(e.HTML, "Skyline Multi-Node Spec v2")
	})
	if !strings.Contains(bobBroadcast.HTML, `data-committed-version="2"`) {
		t.Fatalf("expected Bob on Node B to receive v2 broadcast patch, got %s", bobBroadcast.HTML)
	}
	if mesh.PacketsExchanged() == 0 {
		t.Fatalf("expected authenticated ClusterMesh packets > 0")
	}

	// Failover Alice to Node B using her session ID and verify cross-node replay deduplication
	// Both nodes share the authenticated session store and cookie keys. Live
	// state replication alone does not authenticate a failover connection.
	headersFailover := http.Header{}
	headersFailover.Set("Origin", baseURLB)
	headersFailover.Set("Cookie", aliceA.cookieHdr)
	headersFailover.Set("X-Tenant-ID", "acme")
	wsFailover, err := live.DialWebSocketWithOptions(wsURLB, live.DialWebSocketOptions{
		Headers:     headersFailover,
		ReadTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket failover to Node B: %v", err)
	}
	defer wsFailover.Close()

	// Mount on Node B with stale snapA1 (Revision 1) -> Node B recovers latest Revision from ClusterMesh
	if err := wsFailover.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        compID,
		Component: "workspace-editor",
		Snapshot:  snapA1,
	}); err != nil {
		t.Fatalf("mount on Node B: %v", err)
	}
	failoverAck := readUntilMVCEnvelope(t, wsFailover, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ID == compID
	})
	if failoverAck.Revision != savePatchA.Revision {
		t.Fatalf("expected Node B failover mount to recover revision %d, got %d", savePatchA.Revision, failoverAck.Revision)
	}

	// Replay mvc-cluster-save-1 on Node B -> must be deduplicated across nodes
	if err := wsFailover.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "Save",
		ActionID: "mvc-cluster-save-1",
		Revision: savePatchA.Revision,
		Params: map[string]any{
			"title":            "Skyline Multi-Node Spec v2",
			"status":           "published",
			"severity":         "critical",
			"summary":          "Committed on Node A and replicated across active-active ClusterMesh to Node B.",
			"expected_version": "1",
		},
	}); err != nil {
		t.Fatalf("replay action on Node B: %v", err)
	}
	dupAckB := readUntilMVCEnvelope(t, wsFailover, func(e live.Envelope) bool {
		return e.Type == "ack" && e.ActionID == "mvc-cluster-save-1"
	})
	if dupAckB.Status != "duplicate_ignored" {
		t.Fatalf("expected cross-node duplicate_ignored on Node B, got %+v", dupAckB)
	}

	// Frontier 3: Time-Travel DevTools & Flight Recorder over /_live/devtools
	devReq, _ := http.NewRequest(http.MethodGet, baseURLA+"/_live/devtools?componentId="+compID, nil)
	devResp, err := aliceA.client.Do(devReq)
	if err != nil {
		t.Fatalf("GET /_live/devtools: %v", err)
	}
	defer devResp.Body.Close()
	var devTimeline struct {
		OK       bool                `json:"ok"`
		Timeline []live.FlightRecord `json:"timeline"`
	}
	_ = json.NewDecoder(devResp.Body).Decode(&devTimeline)
	if !devTimeline.OK || len(devTimeline.Timeline) < 3 {
		t.Fatalf("expected >= 3 flight records in timeline, got %+v", devTimeline)
	}

	// Time-travel component back to Revision 1 via POST /_live/devtools
	ttBody, _ := json.Marshal(map[string]any{
		"componentId":    compID,
		"targetRevision": 1,
		"csrf":           csrfToken,
	})
	ttReq, _ := http.NewRequest(http.MethodPost, baseURLA+"/_live/devtools", bytes.NewReader(ttBody))
	ttReq.Header.Set("Origin", baseURLA)
	ttReq.Header.Set("Content-Type", "application/json")
	ttReq.Header.Set("X-CSRF-Token", csrfToken)
	ttResp, err := aliceA.client.Do(ttReq)
	if err != nil {
		t.Fatalf("POST /_live/devtools time-travel: %v", err)
	}
	defer ttResp.Body.Close()
	if ttResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(ttResp.Body)
		t.Fatalf("POST /_live/devtools status=%d body=%s", ttResp.StatusCode, string(raw))
	}
	ttPatch := readUntilMVCEnvelope(t, wsA, func(e live.Envelope) bool {
		return e.Type == "patch" && strings.Contains(e.HTML, "Skyline Initial Spec v1")
	})
	if !strings.Contains(ttPatch.HTML, "Skyline Initial Spec v1") {
		t.Fatalf("expected time-traveled patch to restore Skyline Initial Spec v1, got %s", ttPatch.HTML)
	}

	// Frontier 4: 60fps Token-by-Token AI Summary Delta Streaming
	if err := wsA.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       compID,
		Action:   "StreamAISummary",
		ActionID: "mvc-act-ai-stream-1",
		Revision: ttPatch.Revision,
		Params:   map[string]any{"value": "Zero-Dependency Full-Stack Architecture"},
	}); err != nil {
		t.Fatalf("StreamAISummary: %v", err)
	}

	var assembled strings.Builder
	var sawDone bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var env live.Envelope
		if err := wsA.ReadJSON(&env); err != nil {
			t.Fatalf("ReadJSON during token stream: %v", err)
		}
		if env.Type == "stream" && env.Stream != nil && env.Stream.Mode == "delta" && env.Stream.StreamID == "ai-summary-stream" {
			if !sawDone {
				assembled.WriteString(env.Stream.HTML)
				if env.Stream.Done {
					sawDone = true
				}
			}
		}
		if env.Type == "patch" && env.ActionID == "mvc-act-ai-stream-1" {
			if !sawDone && env.Effects != nil {
				for _, st := range env.Effects.Streams {
					if st.Mode == "delta" && st.StreamID == "ai-summary-stream" {
						assembled.WriteString(st.HTML)
						if st.Done {
							sawDone = true
						}
					}
				}
			}
			break
		}
	}
	if !sawDone || !strings.Contains(assembled.String(), "Executive synthesis: Zero-Dependency Full-Stack Architecture verified.") {
		t.Fatalf("expected assembled AI token stream, got done=%v text=%q", sawDone, assembled.String())
	}
}
