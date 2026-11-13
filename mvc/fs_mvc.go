package mvc

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/storage"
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

	// Register reusable MVC storage operations
	a.RegisterOperation("storage.put", func(ctx context.Context, _ *App, m map[string]any) (any, error) {
		diskName, _ := m["disk"].(string)
		if diskName == "" {
			diskName = "local"
		}
		vpath, _ := m["path"].(string)
		content, _ := m["content"].(string)
		d, err := mounts.Disk(diskName)
		if err != nil {
			return nil, err
		}
		return d.Put(ctx, vpath, []byte(content))
	})

	a.RegisterOperation("storage.get", func(ctx context.Context, _ *App, m map[string]any) (any, error) {
		diskName, _ := m["disk"].(string)
		if diskName == "" {
			diskName = "local"
		}
		vpath, _ := m["path"].(string)
		d, err := mounts.Disk(diskName)
		if err != nil {
			return nil, err
		}
		data, err := d.Get(ctx, vpath)
		if err != nil {
			return nil, err
		}
		info, _ := d.Stat(ctx, vpath)
		return map[string]any{
			"content": string(data),
			"info":    info,
		}, nil
	})

	a.RegisterOperation("storage.list", func(ctx context.Context, _ *App, m map[string]any) (any, error) {
		diskName, _ := m["disk"].(string)
		if diskName == "" {
			diskName = "local"
		}
		prefix, _ := m["prefix"].(string)
		recursive, _ := m["recursive"].(bool)
		d, err := mounts.Disk(diskName)
		if err != nil {
			return nil, err
		}
		return d.ListContents(ctx, prefix, recursive)
	})

	a.RegisterOperation("storage.sync", func(ctx context.Context, _ *App, m map[string]any) (any, error) {
		srcDisk, _ := m["src_disk"].(string)
		srcPrefix, _ := m["src_prefix"].(string)
		dstDisk, _ := m["dst_disk"].(string)
		dstPrefix, _ := m["dst_prefix"].(string)
		delExtra, _ := m["delete_extraneous"].(bool)
		return a.SyncDisks(ctx, srcDisk, srcPrefix, dstDisk, dstPrefix, storage.SyncOptions{
			DeleteExtraneous: delExtra,
		})
	})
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

// MountWebDAVServer exposes the named storage Disk on `a.Router` at `prefix` (e.g. "/dav")
// as an RFC 4918 Class 1 & Class 2 WebDAV server.
func (a *App) MountWebDAVServer(prefix, diskName string, opts ...storage.WebDAVServerOptions) (*storage.WebDAVServer, error) {
	disk, err := a.Storage.Mounts().Disk(diskName)
	if err != nil {
		return nil, err
	}
	var cfg storage.WebDAVServerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.Prefix == "" {
		cfg.Prefix = prefix
	}
	srv, err := storage.NewWebDAVServer(disk, cfg)
	if err != nil {
		return nil, err
	}
	if a.Router != nil && prefix != "" {
		a.Router.Mount(prefix, srv)
	}
	return srv, nil
}

// MountWebDAVDisk constructs a remote RFC 4918 WebDAVDisk wrapped in ObservedDisk and mounts it under name.
func (a *App) MountWebDAVDisk(name string, cfg storage.WebDAVConfig) (*storage.WebDAVDisk, error) {
	wd, err := storage.NewWebDAVDisk(cfg)
	if err != nil {
		return nil, err
	}
	if obs, err := a.ObservedDisk(name, wd); err == nil {
		a.Storage.Mounts().Mount(name, obs)
	} else {
		a.Storage.Mounts().Mount(name, wd)
	}
	return wd, nil
}

// MountS3Disk constructs an AWS SigV4 S3Disk wrapped in ObservedDisk and mounts it under name.
func (a *App) MountS3Disk(name string, cfg storage.S3Config) (*storage.S3Disk, error) {
	sd, err := storage.NewS3Disk(cfg)
	if err != nil {
		return nil, err
	}
	if obs, err := a.ObservedDisk(name, sd); err == nil {
		a.Storage.Mounts().Mount(name, obs)
	} else {
		a.Storage.Mounts().Mount(name, sd)
	}
	return sd, nil
}

// MountPrefixDisk wraps baseDiskName in a chrooted storage.PrefixDisk + ObservedDisk and mounts it under name.
func (a *App) MountPrefixDisk(name, baseDiskName, prefix string) (*storage.PrefixDisk, error) {
	base, err := a.Storage.Mounts().Disk(baseDiskName)
	if err != nil {
		return nil, err
	}
	pd, err := storage.NewPrefixDisk(base, prefix)
	if err != nil {
		return nil, err
	}
	if obs, err := a.ObservedDisk(name, pd); err == nil {
		a.Storage.Mounts().Mount(name, obs)
	} else {
		a.Storage.Mounts().Mount(name, pd)
	}
	return pd, nil
}

// MountReadOnlyDisk wraps baseDiskName in an immutable storage.ReadOnlyDisk and mounts it under name.
func (a *App) MountReadOnlyDisk(name, baseDiskName string) (*storage.ReadOnlyDisk, error) {
	base, err := a.Storage.Mounts().Disk(baseDiskName)
	if err != nil {
		return nil, err
	}
	ro, err := storage.NewReadOnlyDisk(base)
	if err != nil {
		return nil, err
	}
	a.Storage.Mounts().Mount(name, ro)
	return ro, nil
}

// MountTieredDisk mounts a two-tier L1 hot cache + L2 cold origin TieredDisk under name.
func (a *App) MountTieredDisk(name, hotDiskName, coldDiskName string, opts storage.TieredOptions) (*storage.TieredDisk, error) {
	hot, err := a.Storage.Mounts().Disk(hotDiskName)
	if err != nil {
		return nil, err
	}
	cold, err := a.Storage.Mounts().Disk(coldDiskName)
	if err != nil {
		return nil, err
	}
	td, err := storage.NewTieredDisk(hot, cold, opts)
	if err != nil {
		return nil, err
	}
	a.Storage.Mounts().Mount(name, td)
	return td, nil
}

// MountReplicatedDisk mounts a primary + multi-replica ReplicatedDisk under name.
func (a *App) MountReplicatedDisk(name, primaryDiskName string, replicaDiskNames []string, opts storage.ReplicatedOptions) (*storage.ReplicatedDisk, error) {
	pri, err := a.Storage.Mounts().Disk(primaryDiskName)
	if err != nil {
		return nil, err
	}
	var reps []storage.Disk
	for _, rn := range replicaDiskNames {
		r, err := a.Storage.Mounts().Disk(rn)
		if err != nil {
			return nil, err
		}
		reps = append(reps, r)
	}
	rd, err := storage.NewReplicatedDisk(pri, reps, opts)
	if err != nil {
		return nil, err
	}
	a.Storage.Mounts().Mount(name, rd)
	return rd, nil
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
