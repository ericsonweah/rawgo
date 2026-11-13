package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/ode"
)

func newODEShowcaseMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"primitive": "github.com/ericsonweah/rawgo/primitives/ode",
		})
	})
	mux.HandleFunc("/simulate", func(w http.ResponseWriter, r *http.Request) {
		ham := ode.HarmonicOscillatorSystem(1.0, 4.0)
		symp := ode.IntegrateSymplecticVerlet(ham, []float64{1.0}, []float64{0.0}, 0.02, 500)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"initial_energy":   symp.InitialEnergy,
			"final_energy":     symp.FinalEnergy,
			"max_energy_drift": symp.MaxEnergyDrift,
			"steps":            len(symp.Times) - 1,
		})
	})
	return mux
}

func main() {
	ham := ode.HarmonicOscillatorSystem(1.0, 4.0)
	symp := ode.IntegrateSymplecticVerlet(ham, []float64{1.0}, []float64{0.0}, 0.02, 500)
	fmt.Printf("ode-showcase: E0=%.6f Ef=%.6f max_drift=%.6f\n", symp.InitialEnergy, symp.FinalEnergy, symp.MaxEnergyDrift)
}
