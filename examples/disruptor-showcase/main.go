package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/disruptor"
)

func buildDisruptorShowcaseHandler() (http.Handler, *disruptor.DisruptorMatchingEngine, error) {
	eng, err := disruptor.NewDisruptorMatchingEngine("BTC-USD", 1024, disruptor.ProducerSingle)
	if err != nil {
		return nil, nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var cmd disruptor.OrderCommand
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if cmd.Command == 0 {
			cmd.Command = disruptor.CmdPlaceOrder
		}
		seq := eng.PublishCommand(cmd)
		results, _ := eng.DrainAvailable()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sequence": seq,
			"results":  results,
		})
	})

	mux.HandleFunc("GET /book", func(w http.ResponseWriter, r *http.Request) {
		snap := eng.Book.SnapshotL2(10)
		vwapBuy, filledBuy := eng.Book.ComputeVWAP(disruptor.SideBuy, 5)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"snapshot":       snap,
			"vwap_buy_5_lots": vwapBuy,
			"filled_buy_lots": filledBuy,
			"total_fills":    len(eng.Fills),
		})
	})

	return mux, eng, nil
}

func main() {
	h, _, err := buildDisruptorShowcaseHandler()
	if err != nil {
		panic(err)
	}
	fmt.Println("Disruptor LOB Showcase listening on :8095")
	_ = http.ListenAndServe(":8095", h)
}
