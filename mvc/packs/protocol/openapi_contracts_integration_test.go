package protocol_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

type createBookingInput struct {
	RoomID string `path:"room_id" minLength:"3" maxLength:"24" doc:"Target room code"`
	Notify bool   `query:"notify" default:"true"`
	Body   struct {
		GuestEmail string `json:"guest_email" required:"true" format:"email"`
		Seats      int    `json:"seats" required:"true" min:"1" max:"50"`
	}
}

type createBookingOutput struct {
	BookingID  string `json:"booking_id"`
	RoomID     string `json:"room_id"`
	GuestEmail string `json:"guest_email"`
	Seats      int    `json:"seats"`
	Notified   bool   `json:"notified"`
}

func TestProtocolPackOpenAPIContractsEndToEnd(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "protocol-openapi-test")
	cfg.Set("APP_SECRET", "protocol-openapi-secret-key-0123456789")

	pack := protocol.New(protocol.Options{
		ContractConfig: &rawhttp.ContractConfig{
			Title:   "Protocol Booking API",
			Version: "1.0.0",
		},
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()
	app.DelegateCSRFForPrefix("/api/")
	app.DelegateCSRFForPrefix("/_packs/protocol/openapi/")

	protocol.RegisterTyped(pack, rawhttp.OperationSpec{
		OperationID:   "createRoomBooking",
		Method:        http.MethodPost,
		Pattern:       "/api/v1/rooms/{room_id}/bookings",
		Summary:       "Reserve seats in a room",
		Tags:          []string{"bookings"},
		SuccessStatus: http.StatusCreated,
	}, func(_ context.Context, in createBookingInput) (createBookingOutput, error) {
		return createBookingOutput{
			BookingID:  "bkg_" + in.RoomID,
			RoomID:     in.RoomID,
			GuestEmail: in.Body.GuestEmail,
			Seats:      in.Body.Seats,
			Notified:   in.Notify,
		}, nil
	})

	h := app.Handler()

	// 1. Verify /_packs/protocol/openapi.json & conditional 304
	recSpec := httptest.NewRecorder()
	h.ServeHTTP(recSpec, httptest.NewRequest(http.MethodGet, "/_packs/protocol/openapi.json", nil))
	if recSpec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /_packs/protocol/openapi.json, got %d", recSpec.Code)
	}
	etag := recSpec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("missing ETag header on openapi.json")
	}

	reqCond := httptest.NewRequest(http.MethodGet, "/_packs/protocol/openapi.json", nil)
	reqCond.Header.Set("If-None-Match", etag)
	recCond := httptest.NewRecorder()
	h.ServeHTTP(recCond, reqCond)
	if recCond.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", recCond.Code)
	}

	// 2. Verify Strict-CSP Explorer mount at /_packs/protocol/docs and /_packs/protocol/docs/explorer.js
	recDocs := httptest.NewRecorder()
	h.ServeHTTP(recDocs, httptest.NewRequest(http.MethodGet, "/_packs/protocol/docs", nil))
	if recDocs.Code != http.StatusOK || !strings.Contains(recDocs.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("unexpected explorer HTML response: code=%d csp=%q", recDocs.Code, recDocs.Header().Get("Content-Security-Policy"))
	}
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/_packs/protocol/docs/explorer.js", nil))
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("unexpected explorer.js response: code=%d ct=%q", recJS.Code, recJS.Header().Get("Content-Type"))
	}

	// 3. Verify transport-agnostic core.App operations
	mcpOut, err := app.ExecuteOperation(ctx, "protocol.openapi.mcp_tools", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(mcp_tools): %v", err)
	}
	tools, ok := mcpOut.([]rawhttp.MCPToolDefinition)
	if !ok || len(tools) < 2 {
		t.Fatalf("expected >=2 MCP tools (built-in diff + createRoomBooking), got %#v", mcpOut)
	}

	esmOut, err := app.ExecuteOperation(ctx, "protocol.openapi.client_esm", map[string]any{
		"class_name": "BookingSDK",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(client_esm): %v", err)
	}
	esmMap := esmOut.(map[string]any)
	esmCode := esmMap["code"].(string)
	if !strings.Contains(esmCode, "export class BookingSDK") || !strings.Contains(esmCode, "async createRoomBooking(") {
		t.Fatalf("generated ESM SDK missing expected symbols:\n%s", esmCode)
	}

	// 4. Verify semantic diff endpoint POST /_packs/protocol/openapi/diff
	emptySpec := `{"openapi":"3.1.0","info":{"title":"Protocol Booking API","version":"0.9.0"},"paths":{}}`
	diffPayload, _ := json.Marshal(map[string]any{
		"old_spec": json.RawMessage(emptySpec),
	})
	reqDiff := httptest.NewRequest(http.MethodPost, "/_packs/protocol/openapi/diff", bytes.NewReader(diffPayload))
	reqDiff.Header.Set("Content-Type", "application/json")
	recDiff := httptest.NewRecorder()
	h.ServeHTTP(recDiff, reqDiff)
	if recDiff.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_packs/protocol/openapi/diff, got %d: %s", recDiff.Code, recDiff.Body.String())
	}
	var diffRep rawhttp.OpenAPIDiffReport
	if err := json.Unmarshal(recDiff.Body.Bytes(), &diffRep); err != nil {
		t.Fatal(err)
	}
	if diffRep.HasBreakingChanges || diffRep.RecommendedBump != "minor" {
		t.Fatalf("expected minor additive bump from empty 0.9.0 to 1.0.0, got %+v", diffRep)
	}

	// 5. Full-stack Vanilla ESM -> Go HTTP live wire interoperability check via Node (when available)
	if nodeBin, lookErr := exec.LookPath("node"); lookErr == nil {
		srv := httptest.NewServer(h)
		defer srv.Close()

		tmpDir := t.TempDir()
		sdkPath := filepath.Join(tmpDir, "sdk.mjs")
		runnerPath := filepath.Join(tmpDir, "verify.mjs")
		if err := os.WriteFile(sdkPath, []byte(esmCode), 0o644); err != nil {
			t.Fatal(err)
		}

		runnerScript := fmt.Sprintf(`import { BookingSDK, ProblemDetailsError } from "./sdk.mjs";
const sdk = new BookingSDK({ baseUrl: %q });

// Valid call
const created = await sdk.createRoomBooking({
  room_id: "atlas-101",
  body: { guest_email: "alice@example.com", seats: 4 }
});
if (created.booking_id !== "bkg_atlas-101" || created.seats !== 4 || created.notified !== true) {
  throw new Error("unexpected created response: " + JSON.stringify(created));
}

// Invalid call -> must throw ProblemDetailsError with status 422 and field errors
let caught = null;
try {
  await sdk.createRoomBooking({
    room_id: "x",
    body: { guest_email: "invalid-email", seats: 0 }
  });
} catch (err) {
  caught = err;
}
if (!(caught instanceof ProblemDetailsError) || caught.status !== 422 || !caught.errors["path.room_id"]) {
  throw new Error("expected ProblemDetailsError 422, got: " + String(caught));
}
`, srv.URL)
		if err := os.WriteFile(runnerPath, []byte(runnerScript), 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command(nodeBin, runnerPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Node Vanilla ESM live wire test failed: %v\n%s", err, string(out))
		}
	}
}
