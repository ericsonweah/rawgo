package quic

import "errors"

// QUICNetworkCalculusSpec describes a token-bucket paced QUIC stream traversing tandem bottlenecks.
type QUICNetworkCalculusSpec struct {
	BurstBytes        float64   `json:"burst_bytes"`
	PacingBytesPerSec float64   `json:"pacing_bytes_per_sec"`
	HopRatesBytesSec  []float64 `json:"hop_rates_bytes_sec"`
	HopLatenciesSec   []float64 `json:"hop_latencies_sec"`
}

// QUICDelayBacklogBound reports the deterministic min-plus end-to-end delay and receive-buffer requirement.
type QUICDelayBacklogBound struct {
	BottleneckRateBytesSec float64 `json:"bottleneck_rate_bytes_sec"`
	TotalPropagationSec    float64 `json:"total_propagation_sec"`
	PBOOMaxDelaySec        float64 `json:"pboo_max_delay_sec"`
	HopByHopDelaySec       float64 `json:"hop_by_hop_delay_sec"`
	RequiredRecvBufferBytes float64 `json:"required_recv_buffer_bytes"`
}

// ComputeQUICPacingAndDelayBound uses min-plus network calculus to derive the Pay-Bursts-Only-Once
// end-to-end queueing delay and required QUIC stream receive buffer size.
func ComputeQUICPacingAndDelayBound(spec QUICNetworkCalculusSpec) (QUICDelayBacklogBound, error) {
	if len(spec.HopRatesBytesSec) == 0 || len(spec.HopRatesBytesSec) != len(spec.HopLatenciesSec) {
		return QUICDelayBacklogBound{}, errors.New("quic: mismatched or empty hop service curves")
	}
	minR := spec.HopRatesBytesSec[0]
	sumT := 0.0
	for i, r := range spec.HopRatesBytesSec {
		if r <= 0 || spec.PacingBytesPerSec > r {
			return QUICDelayBacklogBound{}, errors.New("quic: pacing rate exceeds bottleneck service rate")
		}
		if r < minR {
			minR = r
		}
		sumT += spec.HopLatenciesSec[i]
	}

	pbooDelay := sumT + spec.BurstBytes/minR
	maxBacklog := spec.BurstBytes + spec.PacingBytesPerSec*sumT

	curSigma := spec.BurstBytes
	hopDelay := 0.0
	for i, r := range spec.HopRatesBytesSec {
		t := spec.HopLatenciesSec[i]
		hopDelay += t + curSigma/r
		curSigma = curSigma + spec.PacingBytesPerSec*t
	}

	return QUICDelayBacklogBound{
		BottleneckRateBytesSec:  minR,
		TotalPropagationSec:     sumT,
		PBOOMaxDelaySec:         pbooDelay,
		HopByHopDelaySec:        hopDelay,
		RequiredRecvBufferBytes: maxBacklog,
	}, nil
}
