package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func RunShowcase() (string, error) {
	eng := tsdb.NewEngine()
	base := int64(1700000000000)
	for i := int64(0); i <= 6; i++ {
		ts := base + i*10_000
		if err := eng.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "checkout"}, ts, float64(i*120)); err != nil {
			return "", err
		}
	}
	eng.FlushChunks()
	vec, err := eng.QueryInstant(`rate(http_requests_total{env="prod"}[1m])`, base+60_000)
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
