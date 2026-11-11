package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type skylineStreamItem struct {
	ID    string
	Title string
}

type skylineWorkbenchComponent struct {
	ComponentBase `live:"-"`
	Title         string
	Count         int
	APISecretKey  string
	UploadedName  string
	UploadedSHA   string
	stream        *LiveStream[skylineStreamItem]
}

func newSkylineWorkbenchComponent() *skylineWorkbenchComponent {
	c := &skylineWorkbenchComponent{
		Title:        "Initial Skyline Title",
		Count:        10,
		APISecretKey: "super-secret-token-value",
	}
	c.stream = NewLiveStream(
		"#activity-stream",
		func(it skylineStreamItem) string { return "item-" + it.ID },
		func(it skylineStreamItem) HTML {
			return HTML(fmt.Sprintf(`<li id="item-%s" data-stream-id="item-%s">%s</li>`, Escape(it.ID), Escape(it.ID), Escape(it.Title)))
		},
		5,
	)
	return c
}

func (c *skylineWorkbenchComponent) Name() string { return "skyline-workbench" }

func (c *skylineWorkbenchComponent) Increment(ctx context.Context, params map[string]any) error {
	c.Count++
	if title, ok := params["title"].(string); ok && title != "" {
		c.Title = title
	}
	if room := strings.TrimSpace( fmt.Sprint(params["room"]) ); room != "" && room != "<nil>" && c.engine != nil {
		c.engine.BroadcastRoom(ctx, room, "skyline:updated", map[string]any{
			"count": c.Count,
			"title": c.Title,
		})
	}
	return nil
}

func (c *skylineWorkbenchComponent) PushStreamBatch(_ context.Context, params map[string]any) error {
	n := 100
	switch v := params["count"].(type) {
	case int:
		if v > 0 {
			n = v
		}
	case float64:
		if int(v) > 0 {
			n = int(v)
		}
	}
	for i := 1; i <= n; i++ {
		c.stream.Insert(&c.ComponentBase, skylineStreamItem{
			ID:    fmt.Sprintf("%d", i),
			Title: fmt.Sprintf("Event #%d", i),
		}, StreamInsertOptions{Prepend: false, Limit: 5})
	}
	c.stream.Delete(&c.ComponentBase, "item-1")
	return nil
}

func (c *skylineWorkbenchComponent) AttachUpload(_ context.Context, params map[string]any) error {
	ref, _ := params["ref"].(string)
	uf, ok := c.ConsumeUpload(ref)
	if !ok {
		return NewPublicError("Uploaded file ref not found.")
	}
	c.UploadedName = uf.OriginalName
	c.UploadedSHA = uf.SHA256
	return nil
}

func (c *skylineWorkbenchComponent) StreamTokens(_ context.Context, _ map[string]any) error {
	tokens := []string{"RawGo ", "Live ", "streams ", "AI ", "tokens ", "at 60fps."}
	for i, tok := range tokens {
		done := i == len(tokens)-1
		var meta map[string]any
		if done {
			meta = map[string]any{"citations": []string{"doc:architecture#v3"}}
		}
		c.PushTokenDelta("#ai-output", "ai-stream-1", tok, done, meta)
	}
	c.SkipRender()
	return nil
}

func (c *skylineWorkbenchComponent) Render(_ context.Context) (HTML, error) {
	return RenderTemplate("skyline-workbench", `<section data-testid="skyline-root">
		<h2>{{.Title}}</h2>
		<output data-testid="count">{{.Count}}</output>
		<span data-testid="uploaded">{{.UploadedName}}:{{.UploadedSHA}}</span>
		<ul id="activity-stream"></ul>
		<div id="ai-output" data-live-stream-id="ai-stream-1"></div>
	</section>`, c)
}

func TestSkylineFrontier1LiveStreamAndChunkedUpload(t *testing.T) {
	secret := []byte("rawgo-live-skyline-frontier-1-secret-32b")
	eng, err := NewEngine(Config{
		Secret:   secret,
		Endpoint: "/_live",
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	eng.Register("skyline-workbench", func() Component {
		return newSkylineWorkbenchComponent()
	})

	mux := http.NewServeMux()
	mux.Handle("/_live/", eng.Handler())
	mux.Handle("/_live", eng.Handler())
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// 1. Mount component and verify O(1) server snapshot state even after streaming 250 items
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mounted, err := eng.Mount(context.Background(), rec, req, "skyline-workbench", "sw-1", nil)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}
	cookieHeader := rec.Header().Get("Set-Cookie")
	p := eng.ResolvePrincipal(nil, &http.Request{Header: http.Header{"Cookie": []string{cookieHeader}}})

	envs := eng.executeStatelessHTTPAction(context.Background(), p, Envelope{
		Type:      "action",
		ID:        "sw-1",
		Component: "skyline-workbench",
		Action:    "PushStreamBatch",
		Snapshot:  mounted.Snapshot,
		Params:    map[string]any{"count": 250},
	})
	if len(envs) == 0 || envs[0].Effects == nil {
		t.Fatalf("expected patch with stream effects, got %+v", envs)
	}
	streams := envs[0].Effects.Streams
	if len(streams) != 251 {
		t.Fatalf("expected 250 inserts + 1 delete = 251 stream ops, got %d", len(streams))
	}
	if streams[0].ItemID != "item-1" || streams[0].Limit != 5 {
		t.Fatalf("unexpected first stream op: %+v", streams[0])
	}
	if streams[len(streams)-1].Mode != "delete" || streams[len(streams)-1].ItemID != "item-1" {
		t.Fatalf("expected final stream op to be delete item-1, got %+v", streams[len(streams)-1])
	}
	// Verify snapshot state size did NOT grow with the 250 streamed items (O(1) server state retention)
	if len(envs[0].Snapshot) > len(mounted.Snapshot)+64 {
		t.Fatalf("expected O(1) snapshot size after streaming 250 items: before=%d after=%d", len(mounted.Snapshot), len(envs[0].Snapshot))
	}

	// 2. Resumable Chunked Upload workflow over HTTP (/upload/chunk)
	payloadBytes := bytes.Repeat([]byte("RawGo-Skyline-Chunked-Upload-Payload-2026\n"), 128)
	fullSum := sha256.Sum256(payloadBytes)
	fullSHA := hex.EncodeToString(fullSum[:])
	chunk0 := payloadBytes[:2048]
	chunk1 := payloadBytes[2048:]
	c0Sum := sha256.Sum256(chunk0)
	c1Sum := sha256.Sum256(chunk1)

	postChunkOp := func(body chunkedUploadRequest) (int, map[string]any) {
		body.CSRF = mounted.CSRF
		raw, _ := json.Marshal(body)
		httpReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/upload/chunk", bytes.NewReader(raw))
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Cookie", cookieHeader)
		resp, err := http.DefaultClient.Do(httpReq)
		if err != nil {
			t.Fatalf("chunk request failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, initRes := postChunkOp(chunkedUploadRequest{
		Op:          "init",
		FileName:    "skyline-report.txt",
		ContentType: "text/plain",
		TotalBytes:  int64(len(payloadBytes)),
	})
	if code != http.StatusOK || initRes["ok"] != true {
		t.Fatalf("chunk init failed (%d): %+v", code, initRes)
	}
	uploadID := initRes["status"].(map[string]any)["uploadId"].(string)

	// Append chunk 0
	code, c0Res := postChunkOp(chunkedUploadRequest{
		Op:          "append",
		UploadID:    uploadID,
		ChunkIndex:  0,
		ChunkBase64: base64.StdEncoding.EncodeToString(chunk0),
		ChunkSHA256: hex.EncodeToString(c0Sum[:]),
	})
	if code != http.StatusOK {
		t.Fatalf("chunk 0 append failed: %+v", c0Res)
	}

	// Idempotent retry of chunk 0 after simulated disconnect
	code, retryRes := postChunkOp(chunkedUploadRequest{
		Op:          "append",
		UploadID:    uploadID,
		ChunkIndex:  0,
		ChunkBase64: base64.StdEncoding.EncodeToString(chunk0),
		ChunkSHA256: hex.EncodeToString(c0Sum[:]),
	})
	if code != http.StatusOK || int(retryRes["status"].(map[string]any)["nextChunkIndex"].(float64)) != 1 {
		t.Fatalf("chunk 0 idempotent retry failed: %+v", retryRes)
	}

	// Corrupted SHA-256 on chunk 1 must be rejected
	code, badRes := postChunkOp(chunkedUploadRequest{
		Op:          "append",
		UploadID:    uploadID,
		ChunkIndex:  1,
		ChunkBase64: base64.StdEncoding.EncodeToString(chunk1),
		ChunkSHA256: strings.Repeat("0", 64),
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad chunk SHA-256, got %d (%+v)", code, badRes)
	}

	// Valid append of chunk 1 + complete
	code, c1Res := postChunkOp(chunkedUploadRequest{
		Op:          "append",
		UploadID:    uploadID,
		ChunkIndex:  1,
		ChunkBase64: base64.StdEncoding.EncodeToString(chunk1),
		ChunkSHA256: hex.EncodeToString(c1Sum[:]),
	})
	if code != http.StatusOK {
		t.Fatalf("chunk 1 append failed: %+v", c1Res)
	}

	code, compRes := postChunkOp(chunkedUploadRequest{
		Op:       "complete",
		UploadID: uploadID,
	})
	if code != http.StatusOK || compRes["ok"] != true {
		t.Fatalf("chunk complete failed (%d): %+v", code, compRes)
	}
	fileObj := compRes["status"].(map[string]any)["file"].(map[string]any)
	fileRef := fileObj["ref"].(string)

	// Consume the chunk-uploaded file inside a Live component action
	attachEnvs := eng.executeStatelessHTTPAction(context.Background(), p, Envelope{
		Type:      "action",
		ID:        "sw-1",
		Component: "skyline-workbench",
		Action:    "AttachUpload",
		Snapshot:  envs[0].Snapshot,
		Params:    map[string]any{"ref": fileRef},
	})
	if len(attachEnvs) == 0 || !strings.Contains(attachEnvs[0].HTML, "skyline-report.txt:"+fullSHA) {
		t.Fatalf("expected component to consume assembled chunked upload with matching SHA-256, got: %+v", attachEnvs)
	}
}

func TestSkylineFrontier2MultiNodeActiveActiveClusterAndFailover(t *testing.T) {
	secret := []byte("rawgo-live-skyline-cluster-secret-key-32b")
	mesh := NewClusterMesh(secret)

	makeNode := func(nodeID string) *Engine {
		adapter := mesh.NodeAdapter(nodeID)
		eng, err := NewEngine(Config{
			Secret:      secret,
			Endpoint:    "/_live",
			PubSub:      adapter,
			StateStore:  adapter,
			ActionStore: adapter,
			PrincipalExtractor: func(r *http.Request) Principal {
				return Principal{
					UserID:    "user-cluster-1",
					SessionID: "sess-cluster-1",
					TenantID:  "tenant-a",
				}
			},
		})
		if err != nil {
			t.Fatalf("NewEngine(%s) failed: %v", nodeID, err)
		}
		eng.Register("skyline-workbench", func() Component {
			return newSkylineWorkbenchComponent()
		})
		return eng
	}

	nodeA := makeNode("node-a")
	nodeB := makeNode("node-b")
	defer func() { _ = nodeA.Shutdown(context.Background()) }()
	defer func() { _ = nodeB.Shutdown(context.Background()) }()

	srvA := httptest.NewServer(nodeA.Handler())
	defer srvA.Close()
	srvB := httptest.NewServer(nodeB.Handler())
	defer srvB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Mount initial component on Node A
	mountReq := httptest.NewRequest(http.MethodGet, "/", nil)
	mountRec := httptest.NewRecorder()
	mounted, err := nodeA.Mount(ctx, mountRec, mountReq, "skyline-workbench", "cluster-comp-1", nil)
	if err != nil {
		t.Fatalf("Mount on Node A failed: %v", err)
	}

	// Connect Client 1 to Node A and Client 2 to Node B via Native TCP
	tcpLnA, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen A: %v", err)
	}
	defer tcpLnA.Close()
	go func() { _ = nodeA.ServeNativeTCP(ctx, tcpLnA, NativeTCPConfig{}) }()

	tcpLnB, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen B: %v", err)
	}
	defer tcpLnB.Close()
	go func() { _ = nodeB.ServeNativeTCP(ctx, tcpLnB, NativeTCPConfig{}) }()

	p := Principal{UserID: "user-cluster-1", SessionID: "sess-cluster-1", TenantID: "tenant-a"}
	tokA, err := IssueHMACNativeTCPToken(secret, p, 10*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("IssueHMACNativeTCPToken A: %v", err)
	}
	tokB, err := IssueHMACNativeTCPToken(secret, p, 10*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("IssueHMACNativeTCPToken B: %v", err)
	}

	clientA, err := DialNativeTCP(ctx, tcpLnA.Addr().String(), tokA, 64<<10)
	if err != nil {
		t.Fatalf("DialNativeTCP A: %v", err)
	}
	defer clientA.Close()

	clientB, err := DialNativeTCP(ctx, tcpLnB.Addr().String(), tokB, 64<<10)
	if err != nil {
		t.Fatalf("DialNativeTCP B: %v", err)
	}
	defer clientB.Close()

	// Client B joins room "public:cluster" on Node B
	if err := clientB.Send(Envelope{Type: "join", Room: "public:cluster"}); err != nil {
		t.Fatalf("clientB join: %v", err)
	}
	_, _ = clientB.ReadEnvelope(2 * time.Second) // presence_diff / ack

	// Client A mounts component and executes state-changing action on Node A
	if err := clientA.Send(Envelope{
		Type:      "mount",
		ID:        "cluster-comp-1",
		Component: "skyline-workbench",
		Snapshot:  mounted.Snapshot,
	}); err != nil {
		t.Fatalf("clientA mount: %v", err)
	}
	_, _ = clientA.ReadEnvelope(2 * time.Second) // mount ack

	if err := clientA.Send(Envelope{
		Type:      "action",
		ID:        "cluster-comp-1",
		Component: "skyline-workbench",
		Action:    "Increment",
		ActionID:  "act-cluster-failover-1",
		Params: map[string]any{
			"title": "Committed on Node A",
			"room":  "public:cluster",
		},
	}); err != nil {
		t.Fatalf("clientA action: %v", err)
	}

	// Read patch + ack on Client A
	var patchA Envelope
	for range 3 {
		env, err := clientA.ReadEnvelope(2 * time.Second)
		if err != nil {
			t.Fatalf("clientA receive: %v", err)
		}
		if env.Type == "patch" {
			patchA = env
		}
		if env.Type == "ack" && env.ActionID == "act-cluster-failover-1" {
			break
		}
	}
	if patchA.Revision != 2 || !strings.Contains(patchA.HTML, "Committed on Node A") {
		t.Fatalf("expected revision 2 on Node A, got rev=%d html=%s", patchA.Revision, patchA.HTML)
	}

	// Verify Client B on Node B received the cross-node room broadcast from Node A!
	gotCrossNodeBroadcast := false
	for range 3 {
		env, err := clientB.ReadEnvelope(2 * time.Second)
		if err != nil {
			break
		}
		if env.Type == "event" && env.Event == "skyline:updated" {
			gotCrossNodeBroadcast = true
			break
		}
	}
	if !gotCrossNodeBroadcast || mesh.PacketsExchanged() == 0 {
		t.Fatalf("expected cross-node broadcast on Node B (packets=%d)", mesh.PacketsExchanged())
	}

	// Now kill Node A and fail over Client A to Node B!
	_ = clientA.Close()
	_ = nodeA.Shutdown(ctx)

	clientFailover, err := DialNativeTCP(ctx, tcpLnB.Addr().String(), tokB, 64<<10)
	if err != nil {
		t.Fatalf("DialNativeTCP failover to Node B: %v", err)
	}
	defer clientFailover.Close()

	// 1) Retry the same actionID "act-cluster-failover-1" against Node B -> must be deduplicated across the cluster!
	if err := clientFailover.Send(Envelope{
		Type:      "action",
		ID:        "cluster-comp-1",
		Component: "skyline-workbench",
		Action:    "Increment",
		ActionID:  "act-cluster-failover-1",
		Snapshot:  mounted.Snapshot, // even with stale pre-commit snapshot!
	}); err != nil {
		t.Fatalf("failover retry send: %v", err)
	}
	dupAck, err := clientFailover.ReadEnvelope(2 * time.Second)
	if err != nil {
		t.Fatalf("failover retry receive: %v", err)
	}
	if dupAck.Status != "duplicate_ignored" || dupAck.Revision != 2 || !strings.Contains(dupAck.HTML, "Committed on Node A") {
		t.Fatalf("expected cross-node duplicate_ignored at rev 2 with Node A state, got: %+v", dupAck)
	}

	// 2) Dispatch a new action on Node B -> must advance from Revision 2 to Revision 3 seamlessly!
	if err := clientFailover.Send(Envelope{
		Type:      "action",
		ID:        "cluster-comp-1",
		Component: "skyline-workbench",
		Action:    "Increment",
		ActionID:  "act-cluster-node-b-2",
		Params:    map[string]any{"title": "Advanced on Node B"},
	}); err != nil {
		t.Fatalf("node B new action send: %v", err)
	}
	var patchB Envelope
	for range 3 {
		env, err := clientFailover.ReadEnvelope(2 * time.Second)
		if err != nil {
			t.Fatalf("node B receive: %v", err)
		}
		if env.Type == "patch" {
			patchB = env
		}
		if env.Type == "ack" && env.ActionID == "act-cluster-node-b-2" {
			break
		}
	}
	if patchB.Revision != 3 || !strings.Contains(patchB.HTML, "Advanced on Node B") || !strings.Contains(patchB.HTML, ">12<") {
		t.Fatalf("expected seamless continuation on Node B at rev 3 with Count=12, got rev=%d html=%s", patchB.Revision, patchB.HTML)
	}
}

func TestSkylineFrontier3And4TimeTravelDevToolsAndTokenStreaming(t *testing.T) {
	secret := []byte("rawgo-live-skyline-devtools-secret-32b")
	eng, err := NewEngine(Config{
		Secret:   secret,
		Endpoint: "/_live",
		PrincipalExtractor: func(r *http.Request) Principal {
			return Principal{UserID: "dev-1", SessionID: "sess-dev-1"}
		},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	eng.Register("skyline-workbench", func() Component {
		return newSkylineWorkbenchComponent()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() { _ = eng.Shutdown(ctx) }()

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer tcpLn.Close()
	go func() { _ = eng.ServeNativeTCP(ctx, tcpLn, NativeTCPConfig{}) }()

	p := Principal{UserID: "dev-1", SessionID: "sess-dev-1"}
	mounted, err := eng.Mount(ContextWithPrincipal(ctx, p), nil, nil, "skyline-workbench", "tt-comp-1", nil)
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}

	tok, err := IssueHMACNativeTCPToken(secret, p, 10*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("IssueHMACNativeTCPToken: %v", err)
	}
	client, err := DialNativeTCP(ctx, tcpLn.Addr().String(), tok, 64<<10)
	if err != nil {
		t.Fatalf("DialNativeTCP: %v", err)
	}
	defer client.Close()

	if err := client.Send(Envelope{
		Type:      "mount",
		ID:        "tt-comp-1",
		Component: "skyline-workbench",
		Snapshot:  mounted.Snapshot,
	}); err != nil {
		t.Fatalf("mount send: %v", err)
	}
	_, _ = client.ReadEnvelope(2 * time.Second) // mount ack

	// Dispatch 2 Increment actions (rev 1 -> rev 2 -> rev 3)
	for i, title := range []string{"Step Two State", "Step Three State"} {
		actID := fmt.Sprintf("tt-act-%d", i+1)
		if err := client.Send(Envelope{
			Type:      "action",
			ID:        "tt-comp-1",
			Component: "skyline-workbench",
			Action:    "Increment",
			ActionID:  actID,
			Params:    map[string]any{"title": title},
		}); err != nil {
			t.Fatalf("action %d send: %v", i+1, err)
		}
		for range 2 {
			env, err := client.ReadEnvelope(2 * time.Second)
			if err != nil {
				t.Fatalf("action %d receive: %v", i+1, err)
			}
			if env.Type == "ack" && env.ActionID == actID {
				break
			}
		}
	}

	// Inspect FlightRecorder timeline via GET /_live/devtools
	devReq := httptest.NewRequest(http.MethodGet, "/_live/devtools?componentId=tt-comp-1", nil)
	devRec := httptest.NewRecorder()
	eng.ServeHTTP(devRec, devReq)
	if devRec.Code != http.StatusOK {
		t.Fatalf("GET /_live/devtools failed: %d", devRec.Code)
	}
	var devPayload struct {
		OK       bool           `json:"ok"`
		Timeline []FlightRecord `json:"timeline"`
	}
	if err := json.Unmarshal(devRec.Body.Bytes(), &devPayload); err != nil {
		t.Fatalf("decode devtools JSON: %v", err)
	}
	if len(devPayload.Timeline) < 3 {
		t.Fatalf("expected at least 3 flight records (mount + 2 actions), got %d", len(devPayload.Timeline))
	}
	// Verify secret fields in component state are redacted in FlightRecorder
	if devPayload.Timeline[1].RedactedState["aPISecretKey"] != "[REDACTED]" {
		t.Fatalf("expected aPISecretKey to be [REDACTED] in FlightRecord, got %+v", devPayload.Timeline[1].RedactedState)
	}

	// Time-travel back to Revision 2 ("Step Two State", Count=11)
	ttRec, patched, err := eng.TimeTravel(ctx, "tt-comp-1", 2)
	if err != nil {
		t.Fatalf("TimeTravel to rev 2 failed: %v", err)
	}
	if patched != 1 || ttRec.Revision != 4 {
		t.Fatalf("expected 1 patched session at monotonic rev 4, got patched=%d rev=%d", patched, ttRec.Revision)
	}
	ttPatch, err := client.ReadEnvelope(2 * time.Second)
	if err != nil {
		t.Fatalf("receive time-travel patch: %v", err)
	}
	if ttPatch.Type != "patch" || ttPatch.Revision != 4 || !strings.Contains(ttPatch.HTML, "Step Two State") || !strings.Contains(ttPatch.HTML, ">11<") {
		t.Fatalf("expected time-traveled DOM patch with 'Step Two State' and Count=11, got: %+v", ttPatch)
	}

	// Frontier 4: 60fps Token-by-Token Streaming AI Deltas (both action-driven and engine-broadcast)
	if err := client.Send(Envelope{
		Type:      "action",
		ID:        "tt-comp-1",
		Component: "skyline-workbench",
		Action:    "StreamTokens",
		ActionID:  "act-stream-tokens-1",
	}); err != nil {
		t.Fatalf("StreamTokens send: %v", err)
	}
	streamAck, err := client.ReadEnvelope(2 * time.Second)
	if err != nil {
		t.Fatalf("StreamTokens receive: %v", err)
	}
	if streamAck.Effects == nil || len(streamAck.Effects.Streams) != 6 {
		t.Fatalf("expected 6 token delta stream ops in side-effect-only turn, got %+v", streamAck)
	}
	lastDelta := streamAck.Effects.Streams[5]
	if lastDelta.Mode != "delta" || !lastDelta.Done || lastDelta.StreamID != "ai-stream-1" {
		t.Fatalf("expected final delta op with done=true and streamId='ai-stream-1', got %+v", lastDelta)
	}

	// Also verify Engine.BroadcastTokenDelta pushes immediate token delta frame
	sent := eng.BroadcastTokenDelta(ctx, "", "tt-comp-1", "#ai-output", "ai-stream-1", " [BroadcastToken]", true, map[string]any{"model": "rawgo-ai"})
	if sent != 1 {
		t.Fatalf("expected BroadcastTokenDelta sent=1, got %d", sent)
	}
	bcastDelta, err := client.ReadEnvelope(2 * time.Second)
	if err != nil {
		t.Fatalf("receive BroadcastTokenDelta: %v", err)
	}
	if bcastDelta.Effects == nil || len(bcastDelta.Effects.Streams) != 1 || bcastDelta.Effects.Streams[0].Mode != "delta" {
		t.Fatalf("unexpected BroadcastTokenDelta envelope: %+v", bcastDelta)
	}
}
