package ai

import "testing"

func TestRegisterAndEvaluateLocalTensorModel(t *testing.T) {
	defer RegisterLocalTensorInferenceHook(nil)
	RegisterLocalTensorInferenceHook(func(modelName string, features []float64) ([]float64, error) {
		sum := 0.0
		for _, f := range features {
			sum += f * 2.0
		}
		return []float64{sum}, nil
	})
	out, ok, err := EvaluateLocalTensorModel("scorer-v1", []float64{1.5, 2.5})
	if err != nil || !ok || len(out) != 1 || out[0] != 8.0 {
		t.Fatalf("unexpected EvaluateLocalTensorModel result: out=%v ok=%v err=%v", out, ok, err)
	}
}
