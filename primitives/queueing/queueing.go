package queueing

import (
	"errors"
	"math"
)

var (
	// ErrInvalidParameters indicates non-positive service rate, invalid server count, or negative load.
	ErrInvalidParameters = errors.New("queueing: invalid queueing parameters")
	// ErrUnstableQueue indicates server utilization rho >= 1.0 in an infinite-buffer queue.
	ErrUnstableQueue = errors.New("queueing: unstable queue (utilization rho >= 1)")
	// ErrSingularRoutingMatrix indicates an absorbing or invalid open routing matrix (I - P^T).
	ErrSingularRoutingMatrix = errors.New("queueing: singular traffic equation matrix (I - P^T)")
)

// MMcMetrics holds steady-state performance metrics for an M/M/c queue.
type MMcMetrics struct {
	ArrivalRate     float64 `json:"arrival_rate"`
	ServiceRate     float64 `json:"service_rate"`
	Servers         int     `json:"servers"`
	OfferedLoad     float64 `json:"offered_load"`
	Utilization     float64 `json:"utilization"`
	ErlangB         float64 `json:"erlang_b"`
	ErlangC         float64 `json:"erlang_c"`
	MeanQueueLength float64 `json:"mean_queue_length"`
	MeanSystemSize  float64 `json:"mean_system_size"`
	MeanWaitTime    float64 `json:"mean_wait_time"`
	MeanResponse    float64 `json:"mean_response"`
	LittlesLawError float64 `json:"littles_law_error"`
}

// JacksonNodeSpec specifies one station in an Open Jackson queueing network.
type JacksonNodeSpec struct {
	Name        string  `json:"name"`
	ExternalArr float64 `json:"external_arrival"`
	ServiceRate float64 `json:"service_rate"`
	Servers     int     `json:"servers"`
}

// JacksonNodeResult holds steady-state metrics for one station in an Open Jackson network.
type JacksonNodeResult struct {
	Name            string  `json:"name"`
	EffectiveLambda float64 `json:"effective_lambda"`
	VisitRatio      float64 `json:"visit_ratio"`
	Utilization     float64 `json:"utilization"`
	ErlangC         float64 `json:"erlang_c"`
	MeanQueueLength float64 `json:"mean_queue_length"`
	MeanSystemSize  float64 `json:"mean_system_size"`
	MeanResponse    float64 `json:"mean_response"`
}

// OpenJacksonResult holds the complete product-form solution for an Open Jackson network.
type OpenJacksonResult struct {
	Stable              bool                `json:"stable"`
	ExternalThroughput  float64             `json:"external_throughput"`
	TotalMeanJobs       float64             `json:"total_mean_jobs"`
	NetworkResponseTime float64             `json:"network_response_time"`
	BottleneckNode      string              `json:"bottleneck_node"`
	MaxUtilization      float64             `json:"max_utilization"`
	Nodes               []JacksonNodeResult `json:"nodes"`
}

// ClosedMVAResult holds the exact Mean Value Analysis and Buzen convolution solution for a closed network.
type ClosedMVAResult struct {
	Population           int       `json:"population"`
	ThinkTime            float64   `json:"think_time"`
	Throughput           float64   `json:"throughput"`
	SystemResponseTime   float64   `json:"system_response_time"`
	ResidenceTimes       []float64 `json:"residence_times"`
	QueueLengths         []float64 `json:"queue_lengths"`
	Utilizations         []float64 `json:"utilizations"`
	BottleneckIndex      int       `json:"bottleneck_index"`
	AsymptoticThroughput float64   `json:"asymptotic_throughput"`
	BuzenG               []float64 `json:"buzen_g,omitempty"`
	BuzenThroughput      float64   `json:"buzen_throughput,omitempty"`
}

// ErlangB computes the exact blocking probability B(c, A) for an M/M/c/c loss system
// using the numerically stable recurrence B(k, A) = (A * B(k-1, A)) / (k + A * B(k-1, A)).
func ErlangB(servers int, offeredLoad float64) (float64, error) {
	if servers < 0 || offeredLoad < 0 || math.IsNaN(offeredLoad) {
		return 0, ErrInvalidParameters
	}
	if offeredLoad == 0 {
		return 0, nil
	}
	b := 1.0
	for k := 1; k <= servers; k++ {
		b = (offeredLoad * b) / (float64(k) + offeredLoad*b)
	}
	return b, nil
}

// ErlangC computes the steady-state probability C(c, A) that an arriving customer must wait
// in an M/M/c queue with infinite buffer, requiring rho = A / c < 1.
func ErlangC(servers int, offeredLoad float64) (float64, error) {
	if servers <= 0 || offeredLoad < 0 || math.IsNaN(offeredLoad) {
		return 0, ErrInvalidParameters
	}
	rho := offeredLoad / float64(servers)
	if rho >= 1.0 {
		return 0, ErrUnstableQueue
	}
	if offeredLoad == 0 {
		return 0, nil
	}
	eb, err := ErlangB(servers, offeredLoad)
	if err != nil {
		return 0, err
	}
	c := float64(servers)
	denom := c - offeredLoad*(1.0-eb)
	if denom <= 0 {
		return 0, ErrUnstableQueue
	}
	return (c * eb) / denom, nil
}

// EvaluateMMcQueue computes steady-state metrics for an M/M/c queue with arrival rate lambda,
// per-server service rate mu, and c servers.
func EvaluateMMcQueue(lambda, mu float64, servers int) (*MMcMetrics, error) {
	if lambda < 0 || mu <= 0 || servers <= 0 {
		return nil, ErrInvalidParameters
	}
	offered := lambda / mu
	rho := offered / float64(servers)
	if rho >= 1.0 {
		return nil, ErrUnstableQueue
	}
	eb, err := ErlangB(servers, offered)
	if err != nil {
		return nil, err
	}
	ec, err := ErlangC(servers, offered)
	if err != nil {
		return nil, err
	}

	lq := 0.0
	wq := 0.0
	if lambda > 0 {
		lq = ec * rho / (1.0 - rho)
		wq = lq / lambda
	}
	w := wq + 1.0/mu
	l := lq + offered
	littlesErr := math.Abs(l - lambda*w)

	return &MMcMetrics{
		ArrivalRate:     lambda,
		ServiceRate:     mu,
		Servers:         servers,
		OfferedLoad:     offered,
		Utilization:     rho,
		ErlangB:         eb,
		ErlangC:         ec,
		MeanQueueLength: lq,
		MeanSystemSize:  l,
		MeanWaitTime:    wq,
		MeanResponse:    w,
		LittlesLawError: littlesErr,
	}, nil
}

func solveLinearSystem(A [][]float64, b []float64) ([]float64, error) {
	n := len(b)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i], A[i])
		aug[i][n] = b[i]
	}

	for col := 0; col < n; col++ {
		pivot := col
		maxVal := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(aug[row][col]); v > maxVal {
				maxVal = v
				pivot = row
			}
		}
		if maxVal < 1e-12 {
			return nil, ErrSingularRoutingMatrix
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]

		for row := col + 1; row < n; row++ {
			factor := aug[row][col] / aug[col][col]
			for k := col; k <= n; k++ {
				aug[row][k] -= factor * aug[col][k]
			}
		}
	}

	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		sum := aug[i][n]
		for j := i + 1; j < n; j++ {
			sum -= aug[i][j] * x[j]
		}
		x[i] = sum / aug[i][i]
	}
	return x, nil
}

// SolveOpenJacksonNetwork solves an M-station Open Jackson product-form queueing network
// with routing matrix routing[i][j] = P(job leaving i routes to j).
func SolveOpenJacksonNetwork(nodes []JacksonNodeSpec, routing [][]float64) (*OpenJacksonResult, error) {
	m := len(nodes)
	if m == 0 || len(routing) != m {
		return nil, ErrInvalidParameters
	}
	A := make([][]float64, m)
	gamma := make([]float64, m)
	var totalExternal float64

	for i := 0; i < m; i++ {
		if len(routing[i]) != m || nodes[i].ExternalArr < 0 || nodes[i].ServiceRate <= 0 || nodes[i].Servers <= 0 {
			return nil, ErrInvalidParameters
		}
		var rowSum float64
		for j := 0; j < m; j++ {
			if routing[i][j] < 0 {
				return nil, ErrInvalidParameters
			}
			rowSum += routing[i][j]
		}
		if rowSum > 1.0+1e-9 {
			return nil, ErrInvalidParameters
		}
		A[i] = make([]float64, m)
		gamma[i] = nodes[i].ExternalArr
		totalExternal += nodes[i].ExternalArr
	}

	// (I - P^T) * lambda = gamma
	for i := 0; i < m; i++ {
		for j := 0; j < m; j++ {
			if i == j {
				A[i][j] = 1.0 - routing[j][i]
			} else {
				A[i][j] = -routing[j][i]
			}
		}
	}

	lambdas, err := solveLinearSystem(A, gamma)
	if err != nil {
		return nil, err
	}

	nodeResults := make([]JacksonNodeResult, m)
	var totalJobs float64
	var maxRho float64
	var bottleneck string

	for i := 0; i < m; i++ {
		lam := lambdas[i]
		if lam < 0 && lam > -1e-12 {
			lam = 0
		}
		metrics, err := EvaluateMMcQueue(lam, nodes[i].ServiceRate, nodes[i].Servers)
		if err != nil {
			return nil, err
		}
		visitRatio := 0.0
		if totalExternal > 0 {
			visitRatio = lam / totalExternal
		}
		nodeResults[i] = JacksonNodeResult{
			Name:            nodes[i].Name,
			EffectiveLambda: lam,
			VisitRatio:      visitRatio,
			Utilization:     metrics.Utilization,
			ErlangC:         metrics.ErlangC,
			MeanQueueLength: metrics.MeanQueueLength,
			MeanSystemSize:  metrics.MeanSystemSize,
			MeanResponse:    metrics.MeanResponse,
		}
		totalJobs += metrics.MeanSystemSize
		if metrics.Utilization > maxRho {
			maxRho = metrics.Utilization
			bottleneck = nodes[i].Name
		}
	}

	netResp := 0.0
	if totalExternal > 0 {
		netResp = totalJobs / totalExternal
	}

	return &OpenJacksonResult{
		Stable:              true,
		ExternalThroughput:  totalExternal,
		TotalMeanJobs:       totalJobs,
		NetworkResponseTime: netResp,
		BottleneckNode:      bottleneck,
		MaxUtilization:      maxRho,
		Nodes:               nodeResults,
	}, nil
}

// BuzenNormalizingConstants computes Buzen's convolution normalizing constants G(0..N)
// for a closed queueing network with single-server service demands demands[0..M-1].
func BuzenNormalizingConstants(demands []float64, population int) ([]float64, error) {
	if len(demands) == 0 || population < 0 {
		return nil, ErrInvalidParameters
	}
	for _, d := range demands {
		if d < 0 || math.IsNaN(d) {
			return nil, ErrInvalidParameters
		}
	}
	G := make([]float64, population+1)
	G[0] = 1.0
	for _, d := range demands {
		for n := 1; n <= population; n++ {
			G[n] += d * G[n-1]
		}
	}
	return G, nil
}

// SolveClosedMVA solves a closed product-form queueing network with M single-server stations
// having service demands demands[i] = V_i * S_i, population N circulating jobs, and client think time Z >= 0.
func SolveClosedMVA(demands []float64, population int, thinkTime float64) (*ClosedMVAResult, error) {
	m := len(demands)
	if m == 0 || population <= 0 || thinkTime < 0 {
		return nil, ErrInvalidParameters
	}
	var maxD float64
	bottleneckIdx := 0
	for i, d := range demands {
		if d <= 0 || math.IsNaN(d) {
			return nil, ErrInvalidParameters
		}
		if d > maxD {
			maxD = d
			bottleneckIdx = i
		}
	}

	L := make([]float64, m)
	R := make([]float64, m)
	var X float64
	var sysResp float64

	for n := 1; n <= population; n++ {
		var sumR float64
		for i := 0; i < m; i++ {
			R[i] = demands[i] * (1.0 + L[i])
			sumR += R[i]
		}
		sysResp = sumR
		X = float64(n) / (thinkTime + sumR)
		for i := 0; i < m; i++ {
			L[i] = X * R[i]
		}
	}

	U := make([]float64, m)
	for i := 0; i < m; i++ {
		U[i] = X * demands[i]
	}

	res := &ClosedMVAResult{
		Population:           population,
		ThinkTime:            thinkTime,
		Throughput:           X,
		SystemResponseTime:   sysResp,
		ResidenceTimes:       R,
		QueueLengths:         L,
		Utilizations:         U,
		BottleneckIndex:      bottleneckIdx,
		AsymptoticThroughput: 1.0 / maxD,
	}

	if thinkTime == 0 {
		g, err := BuzenNormalizingConstants(demands, population)
		if err == nil && g[population] > 0 {
			res.BuzenG = g
			res.BuzenThroughput = g[population-1] / g[population]
		}
	}

	return res, nil
}
