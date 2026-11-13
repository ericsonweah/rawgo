package mvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/parquet"
)

// ParquetManager integrates the standalone Columnar RGPQ File Format Engine
// (`primitives/parquet`) with `app.Storage` (`primitives/storage`).
type ParquetManager struct {
	app *App
}

func (a *App) configureParquetIntegration() error {
	mgr := &ParquetManager{app: a}
	a.Parquet = mgr
	mgr.registerRoutes()
	return nil
}

// ArchiveAndStore encodes a single RowGroup into an RGPQ columnar file and persists it via `app.Storage`.
func (m *ParquetManager) ArchiveAndStore(ctx context.Context, ownerID, filename string, schema []parquet.ColumnSchema, intCols map[string][]int64, strCols map[string][]string, numRows int) ([]byte, error) {
	w := parquet.NewWriter(schema)
	if err := w.WriteRowGroup(intCols, strCols, numRows); err != nil {
		return nil, err
	}
	raw, err := w.Bytes()
	if err != nil {
		return nil, err
	}
	if m.app != nil && m.app.Storage != nil {
		_, _ = m.app.Storage.StoreColumnarArchive(ctx, ownerID, filename, raw)
	}
	return raw, nil
}

func (m *ParquetManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/parquet/scan", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			FileBase64 string             `json:"file_base64"`
			Predicate  *parquet.Predicate `json:"predicate"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(req.FileBase64)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := parquet.ScanWithFilter(raw, req.Predicate)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	m.app.Router.Get("/_rawgo/parquet/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-rgpq-columnar-parquet",
			"ready":  true,
		})
	})
}
