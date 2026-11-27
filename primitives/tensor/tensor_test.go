package tensor

import (
	"math"
	"testing"
)

func TestAutogradNeuralTrainingAttentionAndInt8Quantization(t *testing.T) {
	// 1. Reverse-mode Autograd verification on 2-layer MLP with AdamW
	l1, err := NewLinearLayer(2, 4)
	if err != nil {
		t.Fatalf("NewLinearLayer l1: %v", err)
	}
	l2, err := NewLinearLayer(4, 1)
	if err != nil {
		t.Fatalf("NewLinearLayer l2: %v", err)
	}

	x, _ := New([]int{4, 2}, []float64{
		1, 0,
		0, 1,
		1, 1,
		2, 1,
	}, false)
	yTarget, _ := New([]int{4, 1}, []float64{
		2.0,
		3.0,
		5.0,
		7.0,
	}, false)

	params := append(l1.Parameters(), l2.Parameters()...)
	opt := NewAdamW(params, 0.05, 1e-4)

	var initialLoss, finalLoss float64
	for step := 0; step < 80; step++ {
		opt.ZeroGrad()
		h, err := l1.Forward(x)
		if err != nil {
			t.Fatalf("l1.Forward: %v", err)
		}
		hAct := ReLU(h)
		pred, err := l2.Forward(hAct)
		if err != nil {
			t.Fatalf("l2.Forward: %v", err)
		}
		loss, err := MSELoss(pred, yTarget)
		if err != nil {
			t.Fatalf("MSELoss: %v", err)
		}
		if step == 0 {
			initialLoss = loss.Data[0]
		}
		finalLoss = loss.Data[0]
		loss.Backward()
		opt.Step()
	}

	if finalLoss >= initialLoss*0.15 {
		t.Fatalf("expected AdamW + Autograd to reduce MSE loss significantly: initial=%.4f final=%.4f", initialLoss, finalLoss)
	}

	// 2. Scaled Dot-Product Self-Attention
	q, _ := New([]int{2, 2}, []float64{1, 0, 0, 1}, false)
	k, _ := New([]int{2, 2}, []float64{1, 0, 0, 1}, false)
	v, _ := New([]int{2, 2}, []float64{10, 20, 30, 40}, false)
	attnOut, err := ScaledDotProductAttention(q, k, v)
	if err != nil || len(attnOut.Data) != 4 {
		t.Fatalf("ScaledDotProductAttention failed: %v", err)
	}

	// 3. Symmetric INT8 Quantization & QuantizedMatMul
	exactProd, err := MatMul(x, l1.Weights)
	if err != nil {
		t.Fatalf("exact MatMul: %v", err)
	}
	qx := QuantizeInt8(x)
	qw := QuantizeInt8(l1.Weights)
	qProd, err := QuantizedMatMul(qx, qw)
	if err != nil {
		t.Fatalf("QuantizedMatMul: %v", err)
	}
	for i := range exactProd.Data {
		if math.Abs(exactProd.Data[i]-qProd.Data[i]) > 0.15 {
			t.Fatalf("INT8 QuantizedMatMul mismatch at %d: exact=%.4f quant=%.4f", i, exactProd.Data[i], qProd.Data[i])
		}
	}

	// 4. ONNX-style JSON artifact serialization round-trip
	raw, err := MarshalModelJSON(ModelArtifact{
		Name:   "regression-mlp",
		Layers: []LinearLayer{*l1, *l2},
	})
	if err != nil {
		t.Fatalf("MarshalModelJSON: %v", err)
	}
	restored, err := UnmarshalModelJSON(raw)
	if err != nil || len(restored.Layers) != 2 {
		t.Fatalf("UnmarshalModelJSON: %v", err)
	}
}
