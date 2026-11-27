package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/feature"
)

func NewShowcaseHandler() http.Handler {
	eng := feature.NewMemory()
	_ = eng.Upsert(feature.Flag{
		Key:                "ai-streaming-toolbar",
		Enabled:            true,
		Salt:               "showcase-2026",
		RolloutBasisPoints: 5000,
		Rules: []feature.TargetingRule{
			{
				ID:           "vip-plan",
				ServeEnabled: true,
				ServeVariant: "vip-gold",
				Conditions: []feature.Condition{
					{Attribute: "plan", Operator: feature.OpIn, Values: []string{"enterprise", "vip"}},
				},
			},
		},
		Variants: []feature.Variant{
			{Name: "standard", Weight: 5000},
			{Name: "compact", Weight: 5000},
		},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /evaluate", func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("flag")
		if key == "" {
			key = "ai-streaming-toolbar"
		}
		res := eng.Evaluate(key, feature.EvalContext{
			SubjectKey: r.URL.Query().Get("subject"),
			Attributes: map[string]string{
				"plan": r.URL.Query().Get("plan"),
			},
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})
	return mux
}

func main() {
	addr := "127.0.0.1:8097"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("feature-showcase listening on http://%s\n", addr)
	_ = http.ListenAndServe(addr, NewShowcaseHandler())
}
