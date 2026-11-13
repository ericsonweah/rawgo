package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func RunShowcase() (string, error) {
	tmpDir, err := os.MkdirTemp("", "rawgo-tsdb-showcase-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	eng, err := tsdb.OpenEngine(tsdb.Options{
		ChunkSize:  16,
		WALDir:     tmpDir,
		SyncPolicy: tsdb.SyncAlways,
	})
	if err != nil {
		return "", err
	}
	base := int64(1700000000000)
	for i := int64(0); i <= 6; i++ {
		ts := base + i*10_000
		if err := eng.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "checkout"}, ts, float64(i*120)); err != nil {
			_ = eng.Close()
			return "", err
		}
	}
	if err := eng.Checkpoint(); err != nil {
		_ = eng.Close()
		return "", err
	}
	if err := eng.Close(); err != nil {
		return "", err
	}

	reopened, err := tsdb.OpenEngine(tsdb.Options{
		ChunkSize:  16,
		WALDir:     tmpDir,
		SyncPolicy: tsdb.SyncAlways,
	})
	if err != nil {
		return "", err
	}
	defer reopened.Close()

	vec, err := reopened.QueryInstant(`rate(http_requests_total{env="prod",service="checkout"}[1m])`, base+60_000)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("series=%d rate=%.1f", len(vec), vec[0].Value), nil
}

func main() {
	out, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
