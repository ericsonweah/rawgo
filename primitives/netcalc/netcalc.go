package netcalc

import (
	"errors"
	"math"
)

var (
	// ErrUnstableUtilization is returned when the arrival rate rho exceeds the service rate R.
	ErrUnstableUtilization = errors.New("netcalc: arrival rate exceeds service curve rate (unbounded backlog/delay)")
	// ErrEmptyServiceHops is returned when no service curves are provided.
	ErrEmptyServiceHops = errors.New("netcalc: at least one service curve is required")
)

// ArrivalCurve represents a leaky-bucket / token-bucket affine arrival curve alpha(t) = BurstSigma + RateRho * t.
type ArrivalCurve struct {
	BurstSigma float64 `json:"burst_sigma"` // maximum burst size sigma (bytes or bits)
	RateRho    float64 `json:"rate_rho"`    // sustainable arrival rate rho (units/sec)
}

// Eval evaluates alpha(t) for t >= 0.
func (a ArrivalCurve) Eval(t float64) float64 {
	if t <= 0 {
		return 0
	}
	return a.BurstSigma + a.RateRho*t
}

// ServiceCurve represents a rate-latency service curve beta(t) = RateR * max(0, t - LatencyT).
type ServiceCurve struct {
	RateR    float64 `json:"rate_r"`    // guaranteed service rate R (units/sec)
	LatencyT float64 `json:"latency_t"` // worst-case scheduling/propagation latency T (sec)
}

// Eval evaluates beta(t) for t >= 0.
func (s ServiceCurve) Eval(t float64) float64 {
	if t <= s.LatencyT {
		return 0
	}
	return s.RateR * (t - s.LatencyT)
}

// CalculusBounds reports deterministic worst-case delay, backlog, and output burstiness bounds.
type CalculusBounds struct {
	MaxDelaySec      float64      `json:"max_delay_sec"`
	MaxBacklogUnits  float64      `json:"max_backlog_units"`
	OutputArrival    ArrivalCurve `json:"output_arrival"`
	UtilizationRatio float64      `json:"utilization_ratio"`
}

// ComputeBounds derives the deterministic worst-case horizontal deviation (delay bound)
// and vertical deviation (backlog bound) between an affine arrival curve and a rate-latency service curve.
func ComputeBounds(arrival ArrivalCurve, service ServiceCurve) (CalculusBounds, error) {
	if service.RateR <= 0 || arrival.RateRho > service.RateR {
		return CalculusBounds{}, ErrUnstableUtilization
	}
	// Horizontal deviation: D_max = T + sigma / R
	maxDelay := service.LatencyT + arrival.BurstSigma/service.RateR
	// Vertical deviation at t = T: B_max = sigma + rho * T
	maxBacklog := arrival.BurstSigma + arrival.RateRho*service.LatencyT
	// Min-plus deconvolution output arrival curve: alpha*(t) = (sigma + rho * T) + rho * t
	outCurve := ArrivalCurve{
		BurstSigma: maxBacklog,
		RateRho:    arrival.RateRho,
	}
	return CalculusBounds{
		MaxDelaySec:      maxDelay,
		MaxBacklogUnits:  maxBacklog,
		OutputArrival:    outCurve,
		UtilizationRatio: arrival.RateRho / service.RateR,
	}, nil
}

// ConvolveServiceCurves computes the min-plus convolution (beta_1 ⊗ beta_2 ⊗ ... ⊗ beta_k)
// of a tandem sequence of rate-latency service curves: R_net = min_i R_i, T_net = sum_i T_i.
func ConvolveServiceCurves(hops []ServiceCurve) (ServiceCurve, error) {
	if len(hops) == 0 {
		return ServiceCurve{}, ErrEmptyServiceHops
	}
	minR := hops[0].RateR
	sumT := 0.0
	for _, h := range hops {
		if h.RateR < minR {
			minR = h.RateR
		}
		sumT += h.LatencyT
	}
	return ServiceCurve{
		RateR:    minR,
		LatencyT: sumT,
	}, nil
}

// LeftoverServiceCurve computes the residual rate-latency service curve available to a flow
// sharing an aggregate server with cross-traffic constrained by crossTraffic.
func LeftoverServiceCurve(aggregate ServiceCurve, crossTraffic ArrivalCurve) (ServiceCurve, error) {
	remRate := aggregate.RateR - crossTraffic.RateRho
	if remRate <= 0 {
		return ServiceCurve{}, ErrUnstableUtilization
	}
	remLatency := aggregate.LatencyT + (crossTraffic.BurstSigma / remRate)
	return ServiceCurve{
		RateR:    remRate,
		LatencyT: remLatency,
	}, nil
}

// PBOOComparison compares naive hop-by-hop delay summation against Le Boudec & Thiran's
// Pay-Bursts-Only-Once (PBOO) min-plus convolution bound.
type PBOOComparison struct {
	HopCount          int     `json:"hop_count"`
	HopByHopDelaySec  float64 `json:"hop_by_hop_delay_sec"`
	PBOOEndToEndDelay float64 `json:"pboo_end_to_end_delay"`
	DelayReductionPct float64 `json:"delay_reduction_pct"`
	MaxEndToEndBacklog float64 `json:"max_end_to_end_backlog"`
}

// ComparePayBurstsOnlyOnce evaluates both hop-by-hop iterative output-burst propagation
// and end-to-end min-plus convolution across a tandem of switches.
func ComparePayBurstsOnlyOnce(arrival ArrivalCurve, hops []ServiceCurve) (PBOOComparison, error) {
	netCurve, err := ConvolveServiceCurves(hops)
	if err != nil {
		return PBOOComparison{}, err
	}
	pbooBounds, err := ComputeBounds(arrival, netCurve)
	if err != nil {
		return PBOOComparison{}, err
	}

	curArrival := arrival
	hopByHopDelay := 0.0
	for _, hop := range hops {
		b, err := ComputeBounds(curArrival, hop)
		if err != nil {
			return PBOOComparison{}, err
		}
		hopByHopDelay += b.MaxDelaySec
		curArrival = b.OutputArrival
	}

	reduction := 0.0
	if hopByHopDelay > 0 {
		reduction = 100.0 * (hopByHopDelay - pbooBounds.MaxDelaySec) / hopByHopDelay
	}
	return PBOOComparison{
		HopCount:           len(hops),
		HopByHopDelaySec:   hopByHopDelay,
		PBOOEndToEndDelay:  pbooBounds.MaxDelaySec,
		DelayReductionPct:  reduction,
		MaxEndToEndBacklog: pbooBounds.MaxBacklogUnits,
	}, nil
}

// WFQPacket represents a packet queued in a Weighted Fair Queueing (WFQ) scheduler.
type WFQPacket struct {
	PacketID     string  `json:"packet_id"`
	FlowID       string  `json:"flow_id"`
	LengthBytes  float64 `json:"length_bytes"`
	ArrivalSec   float64 `json:"arrival_sec"`
	VirtualStart float64 `json:"virtual_start"`
	VirtualFinish float64 `json:"virtual_finish"`
}

// WFQScheduler implements Parekh-Gallager Packet-by-Packet Generalized Processor Sharing (PGPS / WFQ).
type WFQScheduler struct {
	weights       map[string]float64
	lastFinish    map[string]float64
	virtualTime   float64
	lastRealTime  float64
	queue         []WFQPacket
}

// NewWFQScheduler constructs a virtual-time Weighted Fair Queueing packet scheduler.
func NewWFQScheduler() *WFQScheduler {
	return &WFQScheduler{
		weights:    make(map[string]float64),
		lastFinish: make(map[string]float64),
	}
}

// RegisterFlow sets the positive GPS weight w_i for flowID.
func (s *WFQScheduler) RegisterFlow(flowID string, weight float64) {
	if weight <= 0 {
		weight = 1.0
	}
	s.weights[flowID] = weight
}

// Enqueue stamps a packet with its Parekh-Gallager virtual start and finish times:
// S_i^k = max(F_i^{k-1}, V(a_i^k)), F_i^k = S_i^k + L_i^k / w_i.
func (s *WFQScheduler) Enqueue(packetID, flowID string, lengthBytes, arrivalSec float64) WFQPacket {
	w, ok := s.weights[flowID]
	if !ok || w <= 0 {
		w = 1.0
		s.weights[flowID] = w
	}
	if arrivalSec > s.lastRealTime {
		dt := arrivalSec - s.lastRealTime
		activeWeight := s.activeWeightSum()
		if activeWeight > 0 {
			s.virtualTime += dt / activeWeight
		}
		s.lastRealTime = arrivalSec
	}
	prevF := s.lastFinish[flowID]
	vStart := math.Max(prevF, s.virtualTime)
	vFinish := vStart + (lengthBytes / w)
	s.lastFinish[flowID] = vFinish

	pkt := WFQPacket{
		PacketID:      packetID,
		FlowID:        flowID,
		LengthBytes:   lengthBytes,
		ArrivalSec:    arrivalSec,
		VirtualStart:  vStart,
		VirtualFinish: vFinish,
	}
	s.queue = append(s.queue, pkt)
	return pkt
}

func (s *WFQScheduler) activeWeightSum() float64 {
	active := make(map[string]bool)
	for _, pkt := range s.queue {
		active[pkt.FlowID] = true
	}
	sum := 0.0
	for f := range active {
		sum += s.weights[f]
	}
	return sum
}

// Dequeue selects and removes the packet with the smallest virtual finish time F_i^k.
func (s *WFQScheduler) Dequeue() (WFQPacket, bool) {
	if len(s.queue) == 0 {
		return WFQPacket{}, false
	}
	bestIdx := 0
	for i := 1; i < len(s.queue); i++ {
		if s.queue[i].VirtualFinish < s.queue[bestIdx].VirtualFinish-1e-12 ||
			(math.Abs(s.queue[i].VirtualFinish-s.queue[bestIdx].VirtualFinish) <= 1e-12 && s.queue[i].PacketID < s.queue[bestIdx].PacketID) {
			bestIdx = i
		}
	}
	pkt := s.queue[bestIdx]
	s.queue = append(s.queue[:bestIdx], s.queue[bestIdx+1:]...)
	if pkt.VirtualFinish > s.virtualTime {
		s.virtualTime = pkt.VirtualFinish
	}
	return pkt, true
}
