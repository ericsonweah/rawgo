package mvc

import (
	"context"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

// MountACMEHTTP01ChallengeRoute mounts an RFC 8555 Section 8.3 HTTP-01 challenge responder
// (`/.well-known/acme-challenge/{token}`) on the MVC application's router using primitives/acme.
func (a *App) MountACMEHTTP01ChallengeRoute(mgr *acme.Manager) {
	if a == nil || a.Router == nil || mgr == nil {
		return
	}
	a.Router.Mount("/.well-known/acme-challenge", mgr.HTTP01Handler(http.NotFoundHandler()))
}

// RegisterS3VerifiedBackupOperations wires reusable AWS SigV4 S3 backup verification, replication,
// and SHA-256-verified retrieval operations onto App using primitives/storage.S3Disk.
func (a *App) RegisterS3VerifiedBackupOperations(name string, disk *storage.S3Disk) {
	if a == nil || disk == nil {
		return
	}
	if name == "" {
		name = "s3_backups"
	}
	if a.Health != nil {
		a.Health.Register(name, func(ctx context.Context) error {
			return disk.VerifyBucketAccess(ctx, "health-probes")
		})
	}
	a.RegisterOperation(name+".verify", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		pref, _ := input["probe_prefix"].(string)
		if pref == "" {
			pref = "probes"
		}
		if err := disk.VerifyBucketAccess(ctx, pref); err != nil {
			return nil, err
		}
		return map[string]any{"verified": true}, nil
	})
	a.RegisterOperation(name+".replicate", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		vpath, _ := input["path"].(string)
		data, _ := input["data"].([]byte)
		shaHex, _ := input["sha256"].(string)
		info, err := disk.PutVerified(ctx, vpath, data, shaHex)
		if err != nil {
			return nil, err
		}
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:    name + ".replicated",
				Source:  "storage",
				Payload: info,
			})
		}
		return info, nil
	})
	a.RegisterOperation(name+".fetch_verified", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		vpath, _ := input["path"].(string)
		shaHex, _ := input["sha256"].(string)
		raw, info, err := disk.GetVerified(ctx, vpath, shaHex)
		if err != nil {
			return nil, err
		}
		return map[string]any{"bytes": raw, "info": info}, nil
	})
}
