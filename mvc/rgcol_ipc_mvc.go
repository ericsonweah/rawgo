package mvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/storage"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func (app *App) configureRGColAndIPCIntegration() {
	if app == nil || app.Router == nil {
		return
	}
	registerHTTP := func(prefix string) {
		app.Router.Post(prefix+"/rgcol/export", app.handleAnalyticsRGColExportHTTP).Name(prefix + ".rgcol.export")
		app.Router.Post(prefix+"/rgcol/import", app.handleAnalyticsRGColImportHTTP).Name(prefix + ".rgcol.import")
		app.Router.Post(prefix+"/rgcol/query", app.handleAnalyticsRGColQueryHTTP).Name(prefix + ".rgcol.query")
		app.Router.Get(prefix+"/ipc/stream", app.handleAnalyticsIPCExportHTTP).Name(prefix + ".ipc.stream.get")
		app.Router.Post(prefix+"/ipc/stream", app.handleAnalyticsIPCExportHTTP).Name(prefix + ".ipc.stream.post")
		app.Router.Post(prefix+"/ipc/ingest", app.handleAnalyticsIPCImportHTTP).Name(prefix + ".ipc.ingest")
	}
	registerHTTP("/api/analytics")
	registerHTTP("/_rawgo/analytics")

	if app.UnifiedServer != nil {
		app.registerUnifiedRGColAndIPCRoutes(app.UnifiedServer)
	}
}

// ExportAnalyticsRGColToStorage exports a columnar table from app.Analytics into the .rgcol binary format
// and persists it directly into app.Storage's local virtual disk at storagePath.
func (app *App) ExportAnalyticsRGColToStorage(ctx context.Context, tableName, storagePath string, opts ...analytics.RGColWriteOptions) (*analytics.RGColStats, storage.ObjectInfo, error) {
	if app == nil || app.Analytics == nil || app.Storage == nil {
		return nil, storage.ObjectInfo{}, errors.New("mvc: Analytics and Storage must be initialized")
	}
	var buf bytes.Buffer
	stats, err := app.Analytics.ExportRGCol(tableName, &buf, opts...)
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	cleanPath := strings.TrimSpace(storagePath)
	if cleanPath == "" {
		cleanPath = "analytics/" + strings.TrimSpace(tableName) + ".rgcol"
	}
	disk, err := app.Storage.Disk("local")
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	meta, err := disk.Put(ctx, cleanPath, buf.Bytes())
	if err != nil {
		return nil, storage.ObjectInfo{}, err
	}
	return stats, meta, nil
}

// QueryAnalyticsRGColFromStorage reads a .rgcol binary file from app.Storage at storagePath and executes
// a columnar query with RowGroup zone-map predicate pushdown, column projection, and schema evolution.
func (app *App) QueryAnalyticsRGColFromStorage(ctx context.Context, storagePath string, opts analytics.RGColReadOptions) (analytics.QueryResult, *analytics.RGColStats, error) {
	if app == nil || app.Storage == nil {
		return analytics.QueryResult{}, nil, errors.New("mvc: Storage is not initialized")
	}
	disk, err := app.Storage.Disk("local")
	if err != nil {
		return analytics.QueryResult{}, nil, err
	}
	raw, err := disk.Get(ctx, strings.TrimSpace(storagePath))
	if err != nil {
		return analytics.QueryResult{}, nil, err
	}
	return analytics.QueryRGCol(bytes.NewReader(raw), opts)
}

// ImportAnalyticsRGColFromStorage imports a .rgcol binary file from app.Storage into targetTable on app.Analytics,
// applying any predicate pushdown or schema evolution in opts.
func (app *App) ImportAnalyticsRGColFromStorage(ctx context.Context, storagePath, targetTable string, opts ...analytics.RGColReadOptions) (*analytics.RGColStats, error) {
	if app == nil || app.Analytics == nil || app.Storage == nil {
		return nil, errors.New("mvc: Analytics and Storage must be initialized")
	}
	disk, err := app.Storage.Disk("local")
	if err != nil {
		return nil, err
	}
	raw, err := disk.Get(ctx, strings.TrimSpace(storagePath))
	if err != nil {
		return nil, err
	}
	return app.Analytics.ImportRGCol(targetTable, bytes.NewReader(raw), opts...)
}

func (app *App) handleAnalyticsRGColExportHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Table        string                      `json:"table"`
		StoragePath  string                      `json:"storage_path,omitempty"`
		RowGroupSize int                         `json:"row_group_size,omitempty"`
		Schema       []analytics.RGColColumnSchema `json:"schema,omitempty"`
		Format       string                      `json:"format,omitempty"` // "binary" or "json"
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.Table == "" {
		req.Table = r.URL.Query().Get("table")
	}
	if req.StoragePath == "" {
		req.StoragePath = r.URL.Query().Get("storage_path")
	}
	opts := analytics.RGColWriteOptions{
		RowGroupSize: req.RowGroupSize,
		Schema:       req.Schema,
	}

	if strings.TrimSpace(req.StoragePath) != "" {
		stats, meta, err := app.ExportAnalyticsRGColToStorage(r.Context(), req.Table, req.StoragePath, opts)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"stats":        stats,
			"storage_meta": meta,
		})
		return
	}

	var buf bytes.Buffer
	stats, err := app.Analytics.ExportRGCol(req.Table, &buf, opts)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if strings.EqualFold(req.Format, "json") || strings.EqualFold(r.URL.Query().Get("format"), "json") {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"stats":       stats,
			"rgcol_base64": base64.StdEncoding.EncodeToString(buf.Bytes()),
		})
		return
	}
	w.Header().Set("Content-Type", "application/x-rawgo-rgcol")
	w.Header().Set("X-RawGo-RGCol-Rows", strconv.Itoa(stats.TotalRows))
	w.Header().Set("X-RawGo-RGCol-RowGroups", strconv.Itoa(stats.RowGroupsTotal))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (app *App) handleAnalyticsRGColImportHTTP(w http.ResponseWriter, r *http.Request) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.Contains(ct, "application/x-rawgo-rgcol") || strings.Contains(ct, "application/octet-stream") {
		target := strings.TrimSpace(r.URL.Query().Get("table"))
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		stats, err := app.Analytics.ImportRGCol(target, bytes.NewReader(raw))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": stats})
		return
	}

	var req struct {
		Table       string                     `json:"table"`
		StoragePath string                     `json:"storage_path,omitempty"`
		RGColBase64 string                     `json:"rgcol_base64,omitempty"`
		Options     analytics.RGColReadOptions `json:"options,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var stats *analytics.RGColStats
	var err error
	if strings.TrimSpace(req.StoragePath) != "" {
		stats, err = app.ImportAnalyticsRGColFromStorage(r.Context(), req.StoragePath, req.Table, req.Options)
	} else {
		raw, decErr := base64.StdEncoding.DecodeString(req.RGColBase64)
		if decErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": decErr.Error()})
			return
		}
		stats, err = app.Analytics.ImportRGCol(req.Table, bytes.NewReader(raw), req.Options)
	}
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": stats})
}

func (app *App) handleAnalyticsRGColQueryHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StoragePath string                     `json:"storage_path,omitempty"`
		RGColBase64 string                     `json:"rgcol_base64,omitempty"`
		Options     analytics.RGColReadOptions `json:"options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var res analytics.QueryResult
	var stats *analytics.RGColStats
	var err error
	if strings.TrimSpace(req.StoragePath) != "" {
		res, stats, err = app.QueryAnalyticsRGColFromStorage(r.Context(), req.StoragePath, req.Options)
	} else {
		raw, decErr := base64.StdEncoding.DecodeString(req.RGColBase64)
		if decErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": decErr.Error()})
			return
		}
		res, stats, err = analytics.QueryRGCol(bytes.NewReader(raw), req.Options)
	}
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
		"stats":  stats,
	})
}

func (app *App) handleAnalyticsIPCExportHTTP(w http.ResponseWriter, r *http.Request) {
	table := strings.TrimSpace(r.URL.Query().Get("table"))
	batchSize, _ := strconv.Atoi(r.URL.Query().Get("batch_size"))
	if table == "" && r.Body != nil {
		var req struct {
			Table     string `json:"table"`
			BatchSize int    `json:"batch_size,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		table = req.Table
		if req.BatchSize > 0 {
			batchSize = req.BatchSize
		}
	}
	var buf bytes.Buffer
	stats, err := app.Analytics.ExportIPCStream(table, &buf, batchSize)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/x-rawgo-ipc")
	w.Header().Set("X-RawGo-IPC-Batches", strconv.Itoa(stats.RowGroupsTotal))
	w.Header().Set("X-RawGo-IPC-Rows", strconv.Itoa(stats.TotalRows))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (app *App) handleAnalyticsIPCImportHTTP(w http.ResponseWriter, r *http.Request) {
	table := strings.TrimSpace(r.URL.Query().Get("table"))
	stats, err := app.Analytics.ImportIPCStream(table, r.Body)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": stats})
}

func (app *App) registerUnifiedRGColAndIPCRoutes(srv *rawunified.Server) {
	if srv == nil || app.Analytics == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("analytics.rgcol.query", func(c *rawunified.WSContext) error {
		var req struct {
			StoragePath string                     `json:"storage_path"`
			Options     analytics.RGColReadOptions `json:"options"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, stats, err := app.QueryAnalyticsRGColFromStorage(c.Context(), req.StoragePath, req.Options)
		if err != nil {
			return c.ReplyError(400, "RGCOL_QUERY_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "result": res, "stats": stats})
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("ANALYTICS.RGCOL.EXPORT", func(c *rawunified.TCPContext) error {
		var req struct {
			Table        string `json:"table"`
			StoragePath  string `json:"storage_path,omitempty"`
			RowGroupSize int    `json:"row_group_size,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if strings.TrimSpace(req.StoragePath) != "" {
			stats, meta, err := app.ExportAnalyticsRGColToStorage(c.Context(), req.Table, req.StoragePath, analytics.RGColWriteOptions{RowGroupSize: req.RowGroupSize})
			if err != nil {
				return c.ReplyString(400, err.Error())
			}
			return c.ReplyJSON(200, map[string]any{"ok": true, "stats": stats, "storage_meta": meta})
		}
		var buf bytes.Buffer
		stats, err := app.Analytics.ExportRGCol(req.Table, &buf, analytics.RGColWriteOptions{RowGroupSize: req.RowGroupSize})
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"ok":           true,
			"stats":        stats,
			"rgcol_base64": base64.StdEncoding.EncodeToString(buf.Bytes()),
		})
	})

	srv.TCP().Route("ANALYTICS.RGCOL.QUERY", func(c *rawunified.TCPContext) error {
		var req struct {
			StoragePath string                     `json:"storage_path"`
			Options     analytics.RGColReadOptions `json:"options"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, stats, err := app.QueryAnalyticsRGColFromStorage(c.Context(), req.StoragePath, req.Options)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "result": res, "stats": stats})
	})

	srv.TCP().Route("ANALYTICS.IPC.STREAM", func(c *rawunified.TCPContext) error {
		var req struct {
			Table     string `json:"table"`
			BatchSize int    `json:"batch_size,omitempty"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		var buf bytes.Buffer
		stats, err := app.Analytics.ExportIPCStream(req.Table, &buf, req.BatchSize)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"ok":         true,
			"stats":      stats,
			"ipc_base64": base64.StdEncoding.EncodeToString(buf.Bytes()),
		})
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("ANALYTICS.RGCOL.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req struct {
			StoragePath string                     `json:"storage_path"`
			Options     analytics.RGColReadOptions `json:"options"`
		}
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, stats, err := app.QueryAnalyticsRGColFromStorage(c.Context(), req.StoragePath, req.Options)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "result": res, "stats": stats})
	})
}
