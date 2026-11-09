package sim

import "math"

// FluidQueueODEParams configures a Pointwise Stationary Fluid Approximation (PSFA)
// transient queue ODE: dq/dt = lambda(t) - c * mu * (q / (q + 1)).
type FluidQueueODEParams struct {
	Servers          int     `json:"servers"`
	ServiceRatePerServer float64 `json:"service_rate_per_server"`
	BaseArrivalRate  float64 `json:"base_arrival_rate"`
	SurgeArrivalRate float64 `json:"surge_arrival_rate"`
	SurgeStartSec    float64 `json:"surge_start_sec"`
	SurgeEndSec      float64 `json:"surge_end_sec"`
	HorizonSec       float64 `json:"horizon_sec"`
	StepSec          float64 `json:"step_sec"`
	InitialBacklog   float64 `json:"initial_backlog"`
}

// FluidQueueODEResult reports the RK4-integrated transient queue backlog profile.
type FluidQueueODEResult struct {
	PeakBacklog      float64   `json:"peak_backlog"`
	PeakTimeSec      float64   `json:"peak_time_sec"`
	FinalBacklog     float64   `json:"final_backlog"`
	RecoverySlope    float64   `json:"recovery_slope"`
	BacklogSamples   []float64 `json:"backlog_samples"`
}

// SimulateFluidQueueTransientODE integrates the PSFA transient fluid queue differential equation
// using 4th-order Runge-Kutta to capture burst buildup and post-surge drainage.
func SimulateFluidQueueTransientODE(p FluidQueueODEParams) FluidQueueODEResult {
	capRate := float64(p.Servers) * p.ServiceRatePerServer
	dt := p.StepSec
	if dt <= 0 {
		dt = 0.05
	}
	rhs := func(t, q float64) float64 {
		if q < 0 {
			q = 0
		}
		lam := p.BaseArrivalRate
		if t >= p.SurgeStartSec && t <= p.SurgeEndSec {
			lam = p.SurgeArrivalRate
		}
		util := q / (q + 1.0)
		return lam - capRate*util
	}

	q := p.InitialBacklog
	t := 0.0
	peakQ := q
	peakT := 0.0
	samples := []float64{q}

	for t < p.HorizonSec-1e-9 {
		h := dt
		if t+h > p.HorizonSec {
			h = p.HorizonSec - t
		}
		k1 := rhs(t, q)
		k2 := rhs(t+0.5*h, math.Max(0, q+0.5*h*k1))
		k3 := rhs(t+0.5*h, math.Max(0, q+0.5*h*k2))
		k4 := rhs(t+h, math.Max(0, q+h*k3))
		q = math.Max(0, q+(h/6.0)*(k1+2*k2+2*k3+k4))
		t += h
		if q > peakQ {
			peakQ = q
			peakT = t
		}
		samples = append(samples, q)
	}

	slope := 0.0
	if p.HorizonSec > p.SurgeEndSec {
		slope = (q - peakQ) / (p.HorizonSec - peakT + 1e-9)
	}
	return FluidQueueODEResult{
		PeakBacklog:    peakQ,
		PeakTimeSec:    peakT,
		FinalBacklog:   q,
		RecoverySlope:  slope,
		BacklogSamples: samples,
	}
}
