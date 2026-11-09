package ai

import "sync"

// LocalTensorInferenceFunc evaluates a named local neural/tensor model over a float64 feature vector.
type LocalTensorInferenceFunc func(modelName string, features []float64) ([]float64, error)

var (
	tensorHookMu sync.RWMutex
	tensorHookFn LocalTensorInferenceFunc
)

// RegisterLocalTensorInferenceHook registers a process-wide local tensor inference callback
// so `ai.EvaluateLocalTensorModel` can invoke local `primitives/tensor` models without a sibling import.
func RegisterLocalTensorInferenceHook(fn LocalTensorInferenceFunc) {
	tensorHookMu.Lock()
	tensorHookFn = fn
	tensorHookMu.Unlock()
}

// EvaluateLocalTensorModel runs the registered local tensor inference callback if present.
func EvaluateLocalTensorModel(modelName string, features []float64) ([]float64, bool, error) {
	tensorHookMu.RLock()
	fn := tensorHookFn
	tensorHookMu.RUnlock()
	if fn == nil {
		return nil, false, nil
	}
	out, err := fn(modelName, features)
	return out, true, err
}
