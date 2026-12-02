package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// IdempotencyMiddleware returns an HTTP middleware backed by the Protocol pack's durable WAL IdempotencyStore.
func (p *Pack) IdempotencyMiddleware(requireKey bool) func(http.Handler) http.Handler {
	var store rawhttp.IdempotencyStore
	if p != nil {
		store = p.IdempotencyStore
	}
	return rawhttp.IdempotencyMiddleware(rawhttp.IdempotencyConfig{
		Store:      store,
		RequireKey: requireKey,
	})
}

func (p *Pack) attachReliableHTTP(app *core.App) error {
	dataDir := strings.TrimSpace(app.DataDir)
	if dataDir != "" {
		walPath := filepath.Join(dataDir, "protocol_idempotency.wal")
		walStore, err := rawhttp.OpenWALIdempotencyStore(walPath, rawhttp.WALIdempotencyConfig{
			MaxEntries: 16384,
		})
		if err != nil {
			return err
		}
		p.walIdemStore = walStore
		p.IdempotencyStore = walStore
	} else {
		p.IdempotencyStore = rawhttp.NewMemoryIdempotencyStore(16384)
	}

	secrets := p.opts.WebhookSecrets
	if len(secrets) == 0 {
		appSec := "rawgo-protocol-default-webhook-key"
		if app.Config != nil {
			if configured := app.Config.String("APP_SECRET", ""); configured != "" {
				appSec = configured
			}
		}
		derived := sha256.Sum256([]byte("rawgo-standard-webhooks:" + appSec))
		secrets = []string{"whsec_" + base64.StdEncoding.EncodeToString(derived[:])}
	}
	signer, err := rawhttp.NewWebhookSigner(secrets...)
	if err != nil {
		return err
	}
	p.WebhookSigner = signer

	disp, err := rawhttp.NewWebhookDispatcher(rawhttp.WebhookDispatcherConfig{
		Signer:        signer,
		AllowLoopback: p.opts.WebhookAllowLoopback,
	})
	if err != nil {
		return err
	}
	p.WebhookDispatcher = disp

	uploadsDir := strings.TrimSpace(p.opts.UploadsDir)
	if uploadsDir == "" {
		if dataDir != "" {
			uploadsDir = filepath.Join(dataDir, "protocol_tus_uploads")
		} else {
			uploadsDir = filepath.Join(os.TempDir(), "rawgo_protocol_tus_uploads")
		}
	}
	tusSrv, err := rawhttp.NewResumableUploadServer(rawhttp.ResumableUploadConfig{
		StorageDir: uploadsDir,
		BasePath:   "/_packs/protocol/uploads",
		SyncChunks: true,
		OnComplete: p.opts.OnUploadComplete,
	})
	if err != nil {
		return err
	}
	p.Uploads = tusSrv

	// TUS 1.0.0 requires non-CORS-safelisted Tus-Resumable: 1.0.0 & application/offset+octet-stream headers,
	// preventing cross-origin HTML form CSRF while serving native TUS clients cleanly.
	app.DelegateCSRFForPrefix("/_packs/protocol/uploads")
	app.Router.Mount("/_packs/protocol/uploads", tusSrv)

	// Transport-agnostic core.App operations for Standard Webhooks & DLQ management
	app.RegisterOperation("protocol.webhooks.sign", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		if id == "" {
			id = rawhttp.GenerateWebhookID()
		}
		payloadStr, _ := input["payload"].(string)
		ts := time.Now().UTC()
		sig, err := p.WebhookSigner.Sign(id, ts, []byte(payloadStr))
		if err != nil {
			return nil, err
		}
		return map[string]string{
			rawhttp.HeaderWebhookID:        id,
			rawhttp.HeaderWebhookTimestamp: strconv.FormatInt(ts.Unix(), 10),
			rawhttp.HeaderWebhookSignature: sig,
		}, nil
	})

	app.RegisterOperation("protocol.webhooks.deliver", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		targetURL, _ := input["target_url"].(string)
		if targetURL == "" {
			return nil, fmt.Errorf("protocol.webhooks.deliver: target_url is required")
		}
		id, _ := input["id"].(string)
		eventType, _ := input["event_type"].(string)
		payloadStr, _ := input["payload"].(string)
		return p.WebhookDispatcher.Deliver(ctx, rawhttp.OutboundWebhook{
			ID:        id,
			TargetURL: targetURL,
			EventType: eventType,
			Payload:   []byte(payloadStr),
		}), nil
	})

	app.RegisterOperation("protocol.webhooks.dead_letters", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.WebhookDispatcher.DeadLetters(), nil
	})

	app.RegisterOperation("protocol.webhooks.replay", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		id, _ := input["id"].(string)
		if id == "" {
			return nil, fmt.Errorf("protocol.webhooks.replay: id is required")
		}
		return p.WebhookDispatcher.ReplayDeadLetter(ctx, id)
	})

	return nil
}
