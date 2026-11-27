package tensor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

var (
	ErrShapeMismatch = errors.New("tensor: incompatible tensor shapes")
	ErrEmptyTensor   = errors.New("tensor: empty tensor data or shape")
)

// ============================================================================
// 1. Multi-Dimensional Tensor & Reverse-Mode Autograd Computation Graph
// ============================================================================

// Tensor represents a multi-dimensional float64 array with reverse-mode automatic differentiation.
type Tensor struct {
	Shape        []int     `json:"shape"`
	Data         []float64 `json:"data"`
	Grad         []float64 `json:"grad,omitempty"`
	RequiresGrad bool      `json:"requires_grad"`

	parents    []*Tensor
	backwardFn func(gradOut []float64)
	opName     string
}

// New creates a new Tensor with the given shape and flat row-major data.
func New(shape []int, data []float64, requiresGrad bool) (*Tensor, error) {
	if len(shape) == 0 {
		return nil, ErrEmptyTensor
	}
	expected := 1
	for _, dim := range shape {
		if dim <= 0 {
			return nil, ErrEmptyTensor
		}
		expected *= dim
	}
	if len(data) != expected {
		return nil, fmt.Errorf("%w: shape %v requires %d elements, got %d", ErrShapeMismatch, shape, expected, len(data))
	}
	cpShape := make([]int, len(shape))
	copy(cpShape, shape)
	cpData := make([]float64, len(data))
	copy(cpData, data)
	var grad []float64
	if requiresGrad {
		grad = make([]float64, len(data))
	}
	return &Tensor{
		Shape:        cpShape,
		Data:         cpData,
		Grad:         grad,
		RequiresGrad: requiresGrad,
	}, nil
}

// Zeros creates a zero-initialized Tensor of the given shape.
func Zeros(shape []int, requiresGrad bool) (*Tensor, error) {
	total := 1
	for _, d := range shape {
		if d <= 0 {
			return nil, ErrEmptyTensor
		}
		total *= d
	}
	return New(shape, make([]float64, total), requiresGrad)
}

// ZeroGrad resets the gradient buffer of t to all zeros.
func (t *Tensor) ZeroGrad() {
	if t.RequiresGrad {
		if len(t.Grad) != len(t.Data) {
			t.Grad = make([]float64, len(t.Data))
		} else {
			for i := range t.Grad {
				t.Grad[i] = 0
			}
		}
	}
}

func sameShape(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Add performs elementwise addition C = A + B (supporting 2D row-broadcasting of 1D bias B).
func Add(a, b *Tensor) (*Tensor, error) {
	// Case 1: identical shapes
	if sameShape(a.Shape, b.Shape) {
		reqGrad := a.RequiresGrad || b.RequiresGrad
		outData := make([]float64, len(a.Data))
		for i := range a.Data {
			outData[i] = a.Data[i] + b.Data[i]
		}
		out, _ := New(a.Shape, outData, reqGrad)
		out.opName = "Add"
		if reqGrad {
			out.parents = []*Tensor{a, b}
			out.backwardFn = func(gradOut []float64) {
				if a.RequiresGrad {
					for i, g := range gradOut {
						a.Grad[i] += g
					}
				}
				if b.RequiresGrad {
					for i, g := range gradOut {
						b.Grad[i] += g
					}
				}
			}
		}
		return out, nil
	}

	// Case 2: 2D [rows, cols] + 1D bias [cols]
	if len(a.Shape) == 2 && len(b.Shape) == 1 && a.Shape[1] == b.Shape[0] {
		rows, cols := a.Shape[0], a.Shape[1]
		reqGrad := a.RequiresGrad || b.RequiresGrad
		outData := make([]float64, len(a.Data))
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				outData[r*cols+c] = a.Data[r*cols+c] + b.Data[c]
			}
		}
		out, _ := New(a.Shape, outData, reqGrad)
		out.opName = "AddBias"
		if reqGrad {
			out.parents = []*Tensor{a, b}
			out.backwardFn = func(gradOut []float64) {
				if a.RequiresGrad {
					for i, g := range gradOut {
						a.Grad[i] += g
					}
				}
				if b.RequiresGrad {
					for r := 0; r < rows; r++ {
						for c := 0; c < cols; c++ {
							b.Grad[c] += gradOut[r*cols+c]
						}
					}
				}
			}
		}
		return out, nil
	}

	return nil, ErrShapeMismatch
}

// Mul performs elementwise Hadamard multiplication C = A * B.
func Mul(a, b *Tensor) (*Tensor, error) {
	if !sameShape(a.Shape, b.Shape) {
		return nil, ErrShapeMismatch
	}
	reqGrad := a.RequiresGrad || b.RequiresGrad
	outData := make([]float64, len(a.Data))
	for i := range a.Data {
		outData[i] = a.Data[i] * b.Data[i]
	}
	out, _ := New(a.Shape, outData, reqGrad)
	out.opName = "Mul"
	if reqGrad {
		out.parents = []*Tensor{a, b}
		out.backwardFn = func(gradOut []float64) {
			if a.RequiresGrad {
				for i, g := range gradOut {
					a.Grad[i] += g * b.Data[i]
				}
			}
			if b.RequiresGrad {
				for i, g := range gradOut {
					b.Grad[i] += g * a.Data[i]
				}
			}
		}
	}
	return out, nil
}

// MatMul performs 2D matrix multiplication C = A @ B where A is [M, K] and B is [K, N].
func MatMul(a, b *Tensor) (*Tensor, error) {
	if len(a.Shape) != 2 || len(b.Shape) != 2 || a.Shape[1] != b.Shape[0] {
		return nil, fmt.Errorf("%w: cannot MatMul %v and %v", ErrShapeMismatch, a.Shape, b.Shape)
	}
	M, K, N := a.Shape[0], a.Shape[1], b.Shape[1]
	outData := make([]float64, M*N)
	for i := 0; i < M; i++ {
		for k := 0; k < K; k++ {
			aik := a.Data[i*K+k]
			for j := 0; j < N; j++ {
				outData[i*N+j] += aik * b.Data[k*N+j]
			}
		}
	}
	reqGrad := a.RequiresGrad || b.RequiresGrad
	out, _ := New([]int{M, N}, outData, reqGrad)
	out.opName = "MatMul"
	if reqGrad {
		out.parents = []*Tensor{a, b}
		out.backwardFn = func(gradOut []float64) {
			// dA = gradOut @ B^T
			if a.RequiresGrad {
				for i := 0; i < M; i++ {
					for k := 0; k < K; k++ {
						sum := 0.0
						for j := 0; j < N; j++ {
							sum += gradOut[i*N+j] * b.Data[k*N+j]
						}
						a.Grad[i*K+k] += sum
					}
				}
			}
			// dB = A^T @ gradOut
			if b.RequiresGrad {
				for k := 0; k < K; k++ {
					for j := 0; j < N; j++ {
						sum := 0.0
						for i := 0; i < M; i++ {
							sum += a.Data[i*K+k] * gradOut[i*N+j]
						}
						b.Grad[k*N+j] += sum
					}
				}
			}
		}
	}
	return out, nil
}

// ReLU applies rectified linear unit activation max(0, x) elementwise.
func ReLU(x *Tensor) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		if v > 0 {
			outData[i] = v
		}
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "ReLU"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				if x.Data[i] > 0 {
					x.Grad[i] += g
				}
			}
		}
	}
	return out
}

// MSELoss computes Mean Squared Error: mean((pred - target)^2) as a [1]-shaped scalar Tensor.
func MSELoss(pred, target *Tensor) (*Tensor, error) {
	if !sameShape(pred.Shape, target.Shape) {
		return nil, ErrShapeMismatch
	}
	n := float64(len(pred.Data))
	sumSq := 0.0
	for i := range pred.Data {
		d := pred.Data[i] - target.Data[i]
		sumSq += d * d
	}
	reqGrad := pred.RequiresGrad || target.RequiresGrad
	out, _ := New([]int{1}, []float64{sumSq / n}, reqGrad)
	out.opName = "MSELoss"
	if reqGrad {
		out.parents = []*Tensor{pred, target}
		out.backwardFn = func(gradOut []float64) {
			scale := (2.0 / n) * gradOut[0]
			if pred.RequiresGrad {
				for i := range pred.Data {
					pred.Grad[i] += scale * (pred.Data[i] - target.Data[i])
				}
			}
			if target.RequiresGrad {
				for i := range target.Data {
					target.Grad[i] -= scale * (pred.Data[i] - target.Data[i])
				}
			}
		}
	}
	return out, nil
}

// Backward executes reverse-mode automatic differentiation starting from t (seeded with 1.0).
func (t *Tensor) Backward() {
	// Topological sort of the DAG rooted at t
	visited := make(map[*Tensor]bool)
	var topo []*Tensor
	var buildTopo func(node *Tensor)
	buildTopo = func(node *Tensor) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		for _, p := range node.parents {
			buildTopo(p)
		}
		topo = append(topo, node)
	}
	buildTopo(t)

	for _, node := range topo {
		if node.RequiresGrad && len(node.Grad) != len(node.Data) {
			node.Grad = make([]float64, len(node.Data))
		}
	}
	if len(t.Grad) != len(t.Data) {
		t.Grad = make([]float64, len(t.Data))
	}
	for i := range t.Grad {
		t.Grad[i] = 1.0
	}

	for i := len(topo) - 1; i >= 0; i-- {
		node := topo[i]
		if node.backwardFn != nil {
			node.backwardFn(node.Grad)
		}
	}
}

// ============================================================================
// 2. Neural Network Layers, Multi-Head Self-Attention & AdamW Optimizer
// ============================================================================

// LinearLayer implements a trainable dense projection Y = X @ W + B.
type LinearLayer struct {
	InFeatures  int     `json:"in_features"`
	OutFeatures int     `json:"out_features"`
	Weights     *Tensor `json:"weights"`
	Bias        *Tensor `json:"bias"`
}

// NewLinearLayer initializes a deterministic Xavier-scaled LinearLayer.
func NewLinearLayer(inFeatures, outFeatures int) (*LinearLayer, error) {
	if inFeatures <= 0 || outFeatures <= 0 {
		return nil, ErrEmptyTensor
	}
	scale := math.Sqrt(2.0 / float64(inFeatures+outFeatures))
	wData := make([]float64, inFeatures*outFeatures)
	for i := range wData {
		// Deterministic sinusoidal initialization so tests are 100% reproducible
		wData[i] = math.Sin(float64(i+1)*0.73) * scale
	}
	w, err := New([]int{inFeatures, outFeatures}, wData, true)
	if err != nil {
		return nil, err
	}
	b, err := Zeros([]int{outFeatures}, true)
	if err != nil {
		return nil, err
	}
	return &LinearLayer{
		InFeatures:  inFeatures,
		OutFeatures: outFeatures,
		Weights:     w,
		Bias:        b,
	}, nil
}

// Forward computes X @ W + B for input X of shape [batch, InFeatures].
func (l *LinearLayer) Forward(x *Tensor) (*Tensor, error) {
	xw, err := MatMul(x, l.Weights)
	if err != nil {
		return nil, err
	}
	return Add(xw, l.Bias)
}

// Parameters returns the trainable weight and bias tensors of the layer.
func (l *LinearLayer) Parameters() []*Tensor {
	return []*Tensor{l.Weights, l.Bias}
}

// ScaledDotProductAttention computes Softmax((Q @ K^T) / sqrt(d_k)) @ V for 2D [seqLen, dModel] tensors.
func ScaledDotProductAttention(q, k, v *Tensor) (*Tensor, error) {
	if len(q.Shape) != 2 || len(k.Shape) != 2 || len(v.Shape) != 2 {
		return nil, ErrShapeMismatch
	}
	seqQ, dK := q.Shape[0], q.Shape[1]
	seqK, dK2 := k.Shape[0], k.Shape[1]
	seqV, dV := v.Shape[0], v.Shape[1]
	if dK != dK2 || seqK != seqV {
		return nil, ErrShapeMismatch
	}

	scale := 1.0 / math.Sqrt(float64(dK))
	scores := make([]float64, seqQ*seqK)
	for i := 0; i < seqQ; i++ {
		maxScore := -math.MaxFloat64
		for j := 0; j < seqK; j++ {
			dot := 0.0
			for d := 0; d < dK; d++ {
				dot += q.Data[i*dK+d] * k.Data[j*dK+d]
			}
			s := dot * scale
			scores[i*seqK+j] = s
			if s > maxScore {
				maxScore = s
			}
		}
		sumExp := 0.0
		for j := 0; j < seqK; j++ {
			e := math.Exp(scores[i*seqK+j] - maxScore)
			scores[i*seqK+j] = e
			sumExp += e
		}
		for j := 0; j < seqK; j++ {
			scores[i*seqK+j] /= sumExp
		}
	}

	outData := make([]float64, seqQ*dV)
	for i := 0; i < seqQ; i++ {
		for j := 0; j < seqK; j++ {
			w := scores[i*seqK+j]
			for d := 0; d < dV; d++ {
				outData[i*dV+d] += w * v.Data[j*dV+d]
			}
		}
	}
	return New([]int{seqQ, dV}, outData, false)
}

// AdamW implements the AdamW optimizer with decoupled weight decay and bias-corrected first/second moments.
type AdamW struct {
	Params      []*Tensor
	LR          float64
	Beta1       float64
	Beta2       float64
	Eps         float64
	WeightDecay float64
	stepCount   int
	m           [][]float64
	v           [][]float64
}

// NewAdamW creates an AdamW optimizer for params.
func NewAdamW(params []*Tensor, lr, weightDecay float64) *AdamW {
	if lr <= 0 {
		lr = 0.01
	}
	m := make([][]float64, len(params))
	v := make([][]float64, len(params))
	for i, p := range params {
		m[i] = make([]float64, len(p.Data))
		v[i] = make([]float64, len(p.Data))
	}
	return &AdamW{
		Params:      params,
		LR:          lr,
		Beta1:       0.9,
		Beta2:       0.999,
		Eps:         1e-8,
		WeightDecay: weightDecay,
		m:           m,
		v:           v,
	}
}

// ZeroGrad clears gradients on all tracked parameters.
func (opt *AdamW) ZeroGrad() {
	for _, p := range opt.Params {
		p.ZeroGrad()
	}
}

// Step performs one bias-corrected AdamW parameter update.
func (opt *AdamW) Step() {
	opt.stepCount++
	bc1 := 1.0 - math.Pow(opt.Beta1, float64(opt.stepCount))
	bc2 := 1.0 - math.Pow(opt.Beta2, float64(opt.stepCount))

	for idx, p := range opt.Params {
		if !p.RequiresGrad || len(p.Grad) != len(p.Data) {
			continue
		}
		for i, g := range p.Grad {
			// Decoupled weight decay
			if opt.WeightDecay > 0 {
				p.Data[i] -= opt.LR * opt.WeightDecay * p.Data[i]
			}
			opt.m[idx][i] = opt.Beta1*opt.m[idx][i] + (1.0-opt.Beta1)*g
			opt.v[idx][i] = opt.Beta2*opt.v[idx][i] + (1.0-opt.Beta2)*g*g
			mHat := opt.m[idx][i] / bc1
			vHat := opt.v[idx][i] / bc2
			p.Data[i] -= opt.LR * mHat / (math.Sqrt(vHat) + opt.Eps)
		}
	}
}

// ============================================================================
// 3. Symmetric INT8 Quantization & ONNX-Style Model Graph Serialization
// ============================================================================

// QuantizedTensor stores a symmetric INT8-quantized tensor (`real_val ≈ Scale * int8_val`).
type QuantizedTensor struct {
	Shape []int   `json:"shape"`
	Scale float64 `json:"scale"`
	Data  []int8  `json:"data"`
}

// QuantizeInt8 quantizes a float64 Tensor into symmetric INT8 representation in [-127, 127].
func QuantizeInt8(t *Tensor) QuantizedTensor {
	maxAbs := 0.0
	for _, v := range t.Data {
		if a := math.Abs(v); a > maxAbs {
			maxAbs = a
		}
	}
	scale := 1.0
	if maxAbs > 0 {
		scale = maxAbs / 127.0
	}
	qData := make([]int8, len(t.Data))
	for i, v := range t.Data {
		q := math.Round(v / scale)
		if q > 127 {
			q = 127
		} else if q < -127 {
			q = -127
		}
		qData[i] = int8(q)
	}
	cpShape := make([]int, len(t.Shape))
	copy(cpShape, t.Shape)
	return QuantizedTensor{
		Shape: cpShape,
		Scale: scale,
		Data:  qData,
	}
}

// Dequantize reconstructs a float64 Tensor from a QuantizedTensor.
func (qt QuantizedTensor) Dequantize() (*Tensor, error) {
	out := make([]float64, len(qt.Data))
	for i, q := range qt.Data {
		out[i] = float64(q) * qt.Scale
	}
	return New(qt.Shape, out, false)
}

// QuantizedMatMul multiplies two 2D QuantizedTensors using integer int32 accumulation and rescales to float64.
func QuantizedMatMul(a, b QuantizedTensor) (*Tensor, error) {
	if len(a.Shape) != 2 || len(b.Shape) != 2 || a.Shape[1] != b.Shape[0] {
		return nil, ErrShapeMismatch
	}
	M, K, N := a.Shape[0], a.Shape[1], b.Shape[1]
	combinedScale := a.Scale * b.Scale
	out := make([]float64, M*N)
	for i := 0; i < M; i++ {
		for j := 0; j < N; j++ {
			var acc int32
			for k := 0; k < K; k++ {
				acc += int32(a.Data[i*K+k]) * int32(b.Data[k*N+j])
			}
			out[i*N+j] = float64(acc) * combinedScale
		}
	}
	return New([]int{M, N}, out, false)
}

// ModelArtifact represents a serializable ONNX-style sequential neural network snapshot.
type ModelArtifact struct {
	Name   string        `json:"name"`
	Layers []LinearLayer `json:"layers"`
}

// MarshalModelJSON serializes a ModelArtifact to JSON bytes.
func MarshalModelJSON(artifact ModelArtifact) ([]byte, error) {
	return json.Marshal(artifact)
}

// UnmarshalModelJSON deserializes a ModelArtifact from JSON bytes.
func UnmarshalModelJSON(data []byte) (ModelArtifact, error) {
	var a ModelArtifact
	err := json.Unmarshal(data, &a)
	return a, err
}
