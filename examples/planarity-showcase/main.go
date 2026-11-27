package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/planarity"
)

func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		ico, err1 := planarity.Solve(planarity.BuildPlanarIcosahedronBenchmark())
		pet, err2 := planarity.Solve(planarity.BuildPetersenNonPlanarK33Benchmark())
		k5, err3 := planarity.Solve(planarity.BuildK5SubdivisionBenchmark())
		if err1 != nil || err2 != nil || err3 != nil {
			http.Error(w, "benchmark failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":               "ok",
			"icosahedron_faces":    ico.NumFaces,
			"icosahedron_euler_ok": ico.EulerFormulaVerified,
			"petersen_obstruction": pet.Kuratowski.Type,
			"k5_obstruction":       k5.Kuratowski.Type,
			"kuratowski_verified":  pet.KuratowskiCertificateVerified && k5.KuratowskiCertificateVerified,
		})
	})
	return mux
}

func main() {
	addr := ":8191"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("planarity-showcase listening on %s\n", addr)
	_ = http.ListenAndServe(addr, NewHandler())
}
