package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sessiontype"
)

type verifyRequest struct {
	Steps []sessiontype.GlobalInteraction `json:"steps"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/sessiontype/verify", func(w http.ResponseWriter, r *http.Request) {
		var req verifyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Steps) == 0 {
			req.Steps = []sessiontype.GlobalInteraction{
				{From: "Client", To: "Server", Label: "Handshake", Payload: "Hello"},
				{From: "Server", To: "Client", Label: "Ack", Payload: "SessionKey"},
			}
		}
		cType, err := sessiontype.ProjectGlobalProtocol(req.Steps, "Client")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sType, err := sessiontype.ProjectGlobalProtocol(req.Steps, "Server")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_type": cType.Format(),
			"server_type": sType.Format(),
			"are_dual":    sessiontype.AreDual(cType, sType),
		})
	})
	return mux
}

func main() {
	steps := []sessiontype.GlobalInteraction{
		{From: "Client", To: "Server", Label: "Ping", Payload: "Uint64"},
		{From: "Server", To: "Client", Label: "Pong", Payload: "Uint64"},
	}
	c, _ := sessiontype.ProjectGlobalProtocol(steps, "Client")
	s, _ := sessiontype.ProjectGlobalProtocol(steps, "Server")
	fmt.Fprintf(os.Stdout, "Client=%s Server=%s Dual=%v\n", c.Format(), s.Format(), sessiontype.AreDual(c, s))
}
