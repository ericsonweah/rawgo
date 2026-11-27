package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ai"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

// TensorManager integrates the standalone Tensor Autograd, Neural Network Training,
// and INT8 Quantized Inference Engine (`primitives/tensor`) with `app.AI` (`primitives/ai`).
type TensorManager struct {
	app    *App
	mu     sync.RWMutex
	models map[string]*tensor.LinearLayer
}

func (a *App) configureTensorIntegration() error {
	mgr := &TensorManager{
		app:    a,
		models: make(map[string]*tensor.LinearLayer),
	}
	ai.RegisterLocalTensorInferenceHook(func(modelName string, features []float64) ([]float64, error) {
		return mgr.Predict(modelName, features)
	})
	a.Tensor = mgr
	mgr.registerRoutes()
	return nil
}

// TrainLinearModel trains a LinearLayer using reverse-mode Autograd and the AdamW optimizer.
func (m *TensorManager) TrainLinearModel(name string, inFeatures, outFeatures int, xData, yData []float64, epochs int, lr float64) (float64, float64, error) {
	return m.TrainLinearModelContext(context.Background(), name, inFeatures, outFeatures, xData, yData, epochs, lr)
}

// TrainLinearModelContext trains a LinearLayer with cooperative per-epoch context cancellation.
func (m *TensorManager) TrainLinearModelContext(ctx context.Context, name string, inFeatures, outFeatures int, xData, yData []float64, epochs int, lr float64) (float64, float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if epochs <= 0 {
		epochs = 50
	} else if epochs > 5000 {
		epochs = 5000
	}
	if lr <= 0 {
		lr = 0.05
	}
	if inFeatures <= 0 || outFeatures <= 0 || len(xData) < inFeatures {
		return 0, 0, fmt.Errorf("tensor: invalid feature dimensions (%d -> %d)", inFeatures, outFeatures)
	}
	batch := len(xData) / inFeatures
	x, err := tensor.New([]int{batch, inFeatures}, xData, false)
	if err != nil {
		return 0, 0, err
	}
	y, err := tensor.New([]int{batch, outFeatures}, yData, false)
	if err != nil {
		return 0, 0, err
	}
	layer, err := tensor.NewLinearLayer(inFeatures, outFeatures)
	if err != nil {
		return 0, 0, err
	}
	opt := tensor.NewAdamW(layer.Parameters(), lr, 1e-4)

	var initialLoss, finalLoss float64
	for i := 0; i < epochs; i++ {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		opt.ZeroGrad()
		pred, err := layer.Forward(x)
		if err != nil {
			return 0, 0, err
		}
		loss, err := tensor.MSELoss(pred, y)
		if err != nil {
			return 0, 0, err
		}
		if i == 0 {
			initialLoss = loss.Data[0]
		}
		finalLoss = loss.Data[0]
		loss.Backward()
		opt.Step()
	}

	m.mu.Lock()
	m.models[strings.TrimSpace(name)] = layer
	m.mu.Unlock()
	return initialLoss, finalLoss, nil
}

// Predict evaluates a trained model on a single input feature vector.
func (m *TensorManager) Predict(name string, features []float64) ([]float64, error) {
	m.mu.RLock()
	layer, ok := m.models[strings.TrimSpace(name)]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("tensor: model %q not found", name)
	}
	x, err := tensor.New([]int{1, len(features)}, features, false)
	if err != nil {
		return nil, err
	}
	out, err := layer.Forward(x)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}

func (m *TensorManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/tensor/train", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name        string    `json:"name"`
			InFeatures  int       `json:"in_features"`
			OutFeatures int       `json:"out_features"`
			XData       []float64 `json:"x_data"`
			YData       []float64 `json:"y_data"`
			Epochs      int       `json:"epochs"`
			LR          float64   `json:"lr"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var initLoss, finalLoss float64
		err := m.app.ExecuteCPUBounded(r.Context(), func(ctx context.Context) error {
			var tErr error
			initLoss, finalLoss, tErr = m.TrainLinearModelContext(ctx, req.Name, req.InFeatures, req.OutFeatures, req.XData, req.YData, req.Epochs, req.LR)
			return tErr
		})
		if err != nil {
			writeCPUExecutionError(w, err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"model":        req.Name,
			"initial_loss": initLoss,
			"final_loss":   finalLoss,
		})
	})

	m.app.Router.Post("/api/tensor/predict", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name     string    `json:"name"`
			Features []float64 `json:"features"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		out, ok, err := ai.EvaluateLocalTensorModel(req.Name, req.Features)
		if err != nil || !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("%v", err)})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"prediction": out,
		})
	})

	m.app.Router.Get("/_rawgo/tensor/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		names := make([]string, 0, len(m.models))
		for k := range m.models {
			names = append(names, k)
		}
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"engine": "rawgo-tensor-autograd-int8",
			"models": names,
		})
	})
}
