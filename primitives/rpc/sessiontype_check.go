// Origin: github.com/ericsonweah/rawgo/primitives/sessiontype (Session-Type Endpoint Duality Verifier for Bidirectional RPC Streams)
package rpc

import "fmt"

// RPCSessionStep describes a single send ("!") or receive ("?") message step on an RPC stream.
type RPCSessionStep struct {
	Direction   string `json:"direction"` // "!" (send) or "?" (recv)
	MethodLabel string `json:"method_label"`
	PayloadType string `json:"payload_type"`
}

// RPCDualityReport reports whether client and server RPC stream session protocols are deadlock-free duals.
type RPCDualityReport struct {
	IsDual           bool   `json:"is_dual"`
	StepsVerified    int    `json:"steps_verified"`
	MismatchReason   string `json:"mismatch_reason,omitempty"`
	ClientTranscript string `json:"client_transcript"`
	ServerTranscript string `json:"server_transcript"`
}

// VerifyRPCSessionDuality checks that clientSteps and serverSteps form exact dual session types.
func VerifyRPCSessionDuality(clientSteps, serverSteps []RPCSessionStep) RPCDualityReport {
	fmtSteps := func(steps []RPCSessionStep) string {
		s := ""
		for _, st := range steps {
			s += fmt.Sprintf("%s%s<%s>.", st.Direction, st.MethodLabel, st.PayloadType)
		}
		return s + "end"
	}
	cTrans := fmtSteps(clientSteps)
	sTrans := fmtSteps(serverSteps)

	if len(clientSteps) != len(serverSteps) {
		return RPCDualityReport{
			IsDual:           false,
			MismatchReason:   "protocol length mismatch",
			ClientTranscript: cTrans,
			ServerTranscript: sTrans,
		}
	}

	for i := range clientSteps {
		c := clientSteps[i]
		s := serverSteps[i]
		dualDir := (c.Direction == "!" && s.Direction == "?") || (c.Direction == "?" && s.Direction == "!")
		if !dualDir || c.MethodLabel != s.MethodLabel || c.PayloadType != s.PayloadType {
			return RPCDualityReport{
				IsDual:           false,
				StepsVerified:    i,
				MismatchReason:   fmt.Sprintf("step %d duality mismatch (%s%s vs %s%s)", i, c.Direction, c.MethodLabel, s.Direction, s.MethodLabel),
				ClientTranscript: cTrans,
				ServerTranscript: sTrans,
			}
		}
	}

	return RPCDualityReport{
		IsDual:           true,
		StepsVerified:    len(clientSteps),
		ClientTranscript: cTrans,
		ServerTranscript: sTrans,
	}
}
