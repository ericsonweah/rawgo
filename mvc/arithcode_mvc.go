package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/arithcode"
)

// ArithCodeManager exposes Witten-Neal-Cleary adaptive Fenwick-tree integer arithmetic coding,
// static empirical arithmetic coding, and Jarek Duda rANS verification to RawGo MVC.
type ArithCodeManager struct {
	runs       atomic.Uint64
	lastBPBBit atomic.Uint64
}

func (a *App) configureArithCodeIntegration() error {
	m := &ArithCodeManager{}
	a.ArithCode = m

	a.Router.Post("/api/arithcode/compress", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req arithcode.CompressRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Payload) == 0 && req.Text == "" {
			req = arithcode.BuildSkewedSourceArithmeticBenchmark()
		}
		res, err := arithcode.Compress(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastBPBBit.Store(math.Float64bits(res.StaticPayloadBitsPerByte))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/arithcode/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := arithcode.Compress(arithcode.BuildSkewedSourceArithmeticBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                  "github.com/ericsonweah/rawgo/primitives/arithcode",
			"runs_served":                m.runs.Load(),
			"last_static_bits_per_byte":  math.Float64frombits(m.lastBPBBit.Load()),
			"sub_bit_per_symbol_verified": err == nil && bench.SubBitPerSymbolVerified,
			"shannon_bound_verified":     err == nil && bench.ShannonBoundVerified,
		})
	}))
	return nil
}
