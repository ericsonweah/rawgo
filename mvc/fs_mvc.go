package mvc

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"rawgo.local/primitives/event"
	"rawgo.local/primitives/storage"
)

func (a *App) configureStorageIntegration() {
	if a == nil || a.Storage == nil {
		return
	}
	mounts := a.Storage.Mounts()
	if mounts == nil {
		return
	}

	// Wrap default "local" disk with ObservedDisk so every operation emits MVC metrics and events
	if localDisk, err := mounts.Disk("local"); err == nil {
		if obsLocal, err := a.ObservedDisk("local", localDisk); err == nil {
			mounts.Mount("local", obsLocal)
		}
	}

	// Mount a "versioned" disk (5 retained versions per path) backed by a MemoryDisk + ObservedDisk
	if obsVer, err := a.ObservedDisk("versioned", storage.NewMemoryDisk()); err == nil {
		if vd, err := storage.NewVersionedDisk(obsVer, 5); err == nil {
			mounts.Mount("versioned", vd)
		}
	}

	// Register storage health check on a.Health
	if a.Health != nil {
		a.Health.Register("storage", func(ctx context.Context) error {
			d, err := mounts.Disk("local")
			if err != nil {
				return err
			}
			hs := storage.HealthCheck(ctx, d)
			if !hs.Healthy {
				return errors.New(hs.Message)
			}
			return nil
		})
	}
}

// ObservedDisk wraps inner in a storage.ObservedDisk that increments MVC Prometheus-compatible counters
// and publishes structured `storage.operation.<op>` events on `a.Events`.
func (a *App) ObservedDisk(diskName string, inner storage.Disk) (*storage.ObservedDisk, error) {
	return storage.NewObservedDisk(inner, diskName, func(ev storage.OperationEvent) {
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_storage_operations_total").Inc()
			if ev.Err != nil {
				a.Metrics.Counter("rawgo_storage_errors_total").Inc()
			}
		}
		if a.Events != nil {
			meta := map[string]any{
				"disk":        ev.DiskName,
				"operation":   ev.Operation,
				"path":        ev.Path,
				"bytes":       ev.Bytes,
				"duration_ms": float64(ev.Duration.Microseconds()) / 1000.0,
			}
			if ev.Err != nil {
				meta["error"] = ev.Err.Error()
			}
			_ = a.Events.Publish(context.Background(), event.Event{
				Name:     "storage.operation." + ev.Operation,
				Source:   "storage",
				Payload:  ev,
				Metadata: meta,
			})
		}
	})
}

// MountQuotaDisk wraps inner in a storage.QuotaDisk + storage.ObservedDisk and mounts it under name.
func (a *App) MountQuotaDisk(name string, inner storage.Disk, limits storage.QuotaLimits) (*storage.QuotaDisk, error) {
	obs, err := a.ObservedDisk(name, inner)
	if err != nil {
		return nil, err
	}
	qd, err := storage.NewQuotaDisk(obs, limits)
	if err != nil {
		return nil, err
	}
	a.Storage.Mounts().Mount(name, qd)
	return qd, nil
}

// MountVersionedDisk wraps inner in a storage.VersionedDisk + storage.ObservedDisk and mounts it under name.
func (a *App) MountVersionedDisk(name string, inner storage.Disk, maxVersions int) (*storage.VersionedDisk, error) {
	obs, err := a.ObservedDisk(name, inner)
	if err != nil {
		return nil, err
	}
	vd, err := storage.NewVersionedDisk(obs, maxVersions)
	if err != nil {
		return nil, err
	}
	a.Storage.Mounts().Mount(name, vd)
	return vd, nil
}

// SyncDisks synchronizes objects incrementally from srcDisk/srcPrefix to dstDisk/dstPrefix using
// the named disks registered in `a.Storage.Mounts()`.
func (a *App) SyncDisks(ctx context.Context, srcDisk, srcPrefix, dstDisk, dstPrefix string, opts storage.SyncOptions) (storage.SyncReport, error) {
	sd, err := a.Storage.Mounts().Disk(srcDisk)
	if err != nil {
		return storage.SyncReport{}, err
	}
	dd, err := a.Storage.Mounts().Disk(dstDisk)
	if err != nil {
		return storage.SyncReport{}, err
	}
	return storage.SyncDisk(ctx, sd, srcPrefix, dd, dstPrefix, opts)
}

// ServeStorageDiskRange returns an http.HandlerFunc that streams the virtual path extracted from
// the URL query parameter `path` (or trailing path) with RFC 9110 HTTP 206 Partial Content support.
func (a *App) ServeStorageDiskRange(diskName string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		disk, err := a.Storage.Mounts().Disk(diskName)
		if err != nil {
			http.Error(w, "Disk not found", http.StatusNotFound)
			return
		}
		vpath := strings.TrimSpace(r.URL.Query().Get("path"))
		if vpath == "" {
			vpath = strings.TrimPrefix(r.URL.Path, "/")
		}
		if err := storage.ServeDiskRange(w, r, disk, vpath); err != nil {
			switch {
			case errors.Is(err, storage.ErrPathTraversal):
				http.Error(w, "Invalid path", http.StatusBadRequest)
			case errors.Is(err, storage.ErrFileNotFound):
				http.NotFound(w, r)
			case errors.Is(err, storage.ErrInvalidRange):
				// Content-Range and 416 already written by ServeDiskRange
				return
			default:
				http.Error(w, "Storage error", http.StatusInternalServerError)
			}
		}
	}
}
