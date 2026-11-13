package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/wasi"
)

func runDemo() (map[string]any, error) {
	sb := wasi.NewSandbox(wasi.Config{
		Args: []string{"guest.wasm"},
		Env:  map[string]string{"TENANT": "acme"},
		Mounts: []wasi.PreopenMount{
			{
				GuestPath: "/sandbox",
				Rights:    wasi.RightAll,
			},
		},
	})
	_, escapeErrno := sb.PathOpen(3, "../secret.key", wasi.RightFDRead, false)
	fd, errno := sb.PathOpen(3, "output.txt", wasi.RightFDRead|wasi.RightFDWrite|wasi.RightFDSeek, true)
	if errno != wasi.ErrnoSuccess {
		return nil, fmt.Errorf("PathOpen failed: %d", errno)
	}
	_, _ = sb.FDWrite(fd, []byte("sandboxed-wasi-payload"))
	_ = sb.FDSeek(fd, 0)
	data, _ := sb.FDRead(fd, 64)

	return map[string]any{
		"escape_blocked": escapeErrno == wasi.ErrnoNotcapable,
		"file_readback":  string(data),
		"clock_t0":       sb.ClockTimeGet(),
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wasi-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
