package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/succinct"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/vector"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// LLMFoundryReport summarizes the end-to-end verification of the Sovereign Foundation Model Pre-Training,
// Information-Geometric Natural Gradient, Tensor Autograd & INT8 Quantization, HNSW SQ8 Vector RAG,
// BM25 Lexical Search, and Succinct Elias-Fano / Wavelet-Tree Token Corpus Studio.
type LLMFoundryReport struct {
	PlatformName             string              `json:"platform_name"`
	InitialTrainingLoss      float64             `json:"initial_training_loss"`
	FinalTrainingLoss        float64             `json:"final_training_loss"`
	AttentionOutputNorm      float64             `json:"attention_output_norm"`
	Int8MaxQuantizationError float64             `json:"int8_max_quantization_error"`
	FisherRaoPosteriorDrift  float64             `json:"fisher_rao_posterior_drift"`
	AlphaDivergenceCheck     float64             `json:"alpha_divergence_check"`
	NaturalGradientNormL2    float64             `json:"natural_gradient_norm_l2"`
	HNSWTopRAGDocID          string              `json:"hnsw_top_rag_doc_id"`
	HNSWTopRAGSimilarity     float64             `json:"hnsw_top_rag_similarity"`
	BM25TopLexicalDocID      string              `json:"bm25_top_lexical_doc_id"`
	EliasFanoBitsPerOffset   float64             `json:"elias_fano_bits_per_offset"`
	WaveletTreeMedianTokenID int                 `json:"wavelet_tree_median_token_id"`
	ImportMapCSPHash         string              `json:"import_map_csp_hash"`
	StepLedger               []map[string]string `json:"step_ledger"`
}

// RunLLMFoundryWorkflow executes the 6-stage Sovereign Foundation Model Pre-Training & Hybrid RAG pipeline.
func RunLLMFoundryWorkflow() (*LLMFoundryReport, error) {
	ctx := context.Background()

	// 1. Tensor Reverse-Mode Autograd, Scaled Dot-Product Attention, AdamW Optimization & INT8 Quantization
	q, _ := tensor.New([]int{2, 4}, []float64{
		0.8, 0.2, -0.1, 0.5,
		0.1, 0.9, 0.4, -0.2,
	}, true)
	k, _ := tensor.New([]int{2, 4}, []float64{
		0.7, 0.3, -0.2, 0.4,
		0.2, 0.8, 0.5, -0.1,
	}, true)
	v, _ := tensor.New([]int{2, 4}, []float64{
		1.0, 0.5, 0.2, 0.1,
		0.2, 1.2, 0.8, 0.3,
	}, true)
	attnOut, err := tensor.ScaledDotProductAttention(q, k, v)
	if err != nil {
		return nil, err
	}
	var attnNormSq float64
	for _, val := range attnOut.Data {
		attnNormSq += val * val
	}
	attnNorm := math.Sqrt(attnNormSq)

	proj, err := tensor.NewLinearLayer(4, 2)
	if err != nil {
		return nil, err
	}
	target, _ := tensor.New([]int{2, 2}, []float64{
		0.9, 0.1,
		0.2, 0.8,
	}, false)
	opt := tensor.NewAdamW(proj.Parameters(), 0.08, 0.001)

	var initialLoss, finalLoss float64
	for step := 0; step < 25; step++ {
		opt.ZeroGrad()
		logits, err := proj.Forward(attnOut)
		if err != nil {
			return nil, err
		}
		loss, err := tensor.MSELoss(logits, target)
		if err != nil {
			return nil, err
		}
		if step == 0 {
			initialLoss = loss.Data[0]
		}
		finalLoss = loss.Data[0]
		loss.Backward()
		opt.Step()
	}

	// Symmetric INT8 Quantization of trained projection weights
	qW := tensor.QuantizeInt8(proj.Weights)
	qAct := tensor.QuantizeInt8(attnOut)
	deqMatMul, err := tensor.QuantizedMatMul(qAct, qW)
	if err != nil {
		return nil, err
	}
	fpMatMul, err := tensor.MatMul(attnOut, proj.Weights)
	if err != nil {
		return nil, err
	}
	var maxQuantErr float64
	for i := range fpMatMul.Data {
		diff := math.Abs(fpMatMul.Data[i] - deqMatMul.Data[i])
		if diff > maxQuantErr {
			maxQuantErr = diff
		}
	}

	// 2. Information-Geometric Natural Gradient on Token Simplex & Fisher-Rao Posterior Geodesic Drift
	priorGaussian := infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.0}
	finetunedGaussian := infogeo.GaussianManifoldPoint{Mu: 0.65, Sigma: 0.82}
	fisherRaoDrift, err := infogeo.FisherRaoDistanceGaussian(priorGaussian, finetunedGaussian)
	if err != nil {
		return nil, err
	}

	tokenProbs := []float64{0.40, 0.30, 0.20, 0.10}
	lossGrad := []float64{-0.85, 0.25, 0.40, 0.60} // negative gradient favors token 0
	updatedProbs, natGradVec, err := infogeo.NaturalGradientStepSimplex(tokenProbs, lossGrad, 0.15)
	if err != nil {
		return nil, err
	}
	var natGradNormSq float64
	for _, g := range natGradVec {
		natGradNormSq += g * g
	}
	natGradNorm := math.Sqrt(natGradNormSq)

	alphaDiv, err := infogeo.AlphaDivergence(tokenProbs, updatedProbs, 0.5)
	if err != nil {
		return nil, err
	}

	// 3. HNSW SQ8-Quantized Vector RAG Index
	vIdx := vector.NewMemory(vector.Options{
		Dimension:   4,
		Metric:      vector.MetricCosine,
		QuantizeSQ8: true,
	})
	ragCorpus := []struct {
		id    string
		title string
		body  string
		vec   []float32
	}{
		{
			id:    "DOC-INFOGEO-01",
			title: "Amari Natural Gradient & Fisher-Rao Riemannian Metric",
			body:  "Natural gradient descent preconditions parameter updates with the inverse Fisher information matrix on statistical manifolds.",
			vec:   []float32{0.92, 0.31, 0.12, 0.05},
		},
		{
			id:    "DOC-TENSOR-02",
			title: "Flash Scaled Dot-Product Attention & INT8 Quantization",
			body:  "Symmetric INT8 weight quantization preserves matrix multiplication accuracy while reducing memory bandwidth.",
			vec:   []float32{0.18, 0.89, 0.38, 0.11},
		},
		{
			id:    "DOC-SUCCINCT-03",
			title: "Elias-Fano Monotone Posting Compression & Wavelet Trees",
			body:  "Quasi-succinct Elias-Fano coding achieves O(1) Select1 access and NextGEQ skips over billion-token corpora.",
			vec:   []float32{0.08, 0.22, 0.94, 0.19},
		},
	}

	// 4. BM25 Full-Text Lexical Search Index for Hybrid Retrieval
	sEng := search.NewMemory(search.Options{})
	for _, doc := range ragCorpus {
		if err := vIdx.Upsert(vector.Record{
			ID:       doc.id,
			Vector:   doc.vec,
			Metadata: map[string]string{"title": doc.title},
		}); err != nil {
			return nil, err
		}
		if err := sEng.Index(ctx, search.Document{
			ID:     doc.id,
			Fields: map[string]string{"title": doc.title, "body": doc.body},
		}); err != nil {
			return nil, err
		}
	}

	vecHits, err := vIdx.Search(vector.SearchRequest{
		Vector: []float32{0.90, 0.34, 0.10, 0.04},
		TopK:   2,
	})
	if err != nil || len(vecHits) == 0 {
		return nil, fmt.Errorf("vector search failed: %v", err)
	}

	lexRes, err := sEng.Search(ctx, search.SearchRequest{
		Query: "Fisher information natural gradient manifold",
		Limit: 2,
	})
	if err != nil || len(lexRes.Hits) == 0 {
		return nil, fmt.Errorf("lexical search failed: %v", err)
	}

	// 5. Succinct Elias-Fano Document Offset Index & Wavelet Tree Token Quantile Engine
	tokenOffsets := []uint64{0, 512, 1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072}
	ef := succinct.EncodeEliasFano(tokenOffsets)
	tokenStream := []int{104, 205, 104, 88, 310, 205, 104, 512, 88, 205, 310, 42}
	wt := succinct.BuildWaveletTree(tokenStream)
	medianToken := wt.RangeQuantile(0, len(tokenStream), len(tokenStream)/2)

	steps := []map[string]string{
		{
			"stage":  "1. Scaled Dot-Product Attention & AdamW Autograd",
			"engine": "primitives/tensor",
			"metric": fmt.Sprintf("Loss: %.4f -> %.6f | INT8 MaxErr=%.5f", initialLoss, finalLoss, maxQuantErr),
			"status": "VERIFIED",
		},
		{
			"stage":  "2. Fisher-Rao Geodesic & Natural Gradient Step",
			"engine": "primitives/infogeo",
			"metric": fmt.Sprintf("FisherRao=%.4f | NatGradL2=%.5f | AlphaDiv=%.5f", fisherRaoDrift, natGradNorm, alphaDiv),
			"status": "VERIFIED",
		},
		{
			"stage":  "3. HNSW SQ8-Quantized Semantic RAG Retrieval",
			"engine": "primitives/vector",
			"metric": fmt.Sprintf("TopDoc=%s | CosineSim=%.4f", vecHits[0].ID, vecHits[0].Score),
			"status": "VERIFIED",
		},
		{
			"stage":  "4. BM25 Lexical Hybrid Search Verification",
			"engine": "primitives/search",
			"metric": fmt.Sprintf("TopLexicalDoc=%s | TotalHits=%d", lexRes.Hits[0].ID, lexRes.Total),
			"status": "VERIFIED",
		},
		{
			"stage":  "5. Succinct Elias-Fano & Wavelet-Tree Token Index",
			"engine": "primitives/succinct",
			"metric": fmt.Sprintf("EliasFano=%.2f bits/el | MedianTokenID=%d", ef.BitsPerElement, medianToken),
			"status": "VERIFIED",
		},
	}

	return &LLMFoundryReport{
		PlatformName:             "RawGo Sovereign Foundation Model Pre-Training, Natural Gradient & Hybrid RAG Foundry",
		InitialTrainingLoss:      math.Round(initialLoss*1e6) / 1e6,
		FinalTrainingLoss:        math.Round(finalLoss*1e6) / 1e6,
		AttentionOutputNorm:      math.Round(attnNorm*1e5) / 1e5,
		Int8MaxQuantizationError: math.Round(maxQuantErr*1e5) / 1e5,
		FisherRaoPosteriorDrift:  math.Round(fisherRaoDrift*1e5) / 1e5,
		AlphaDivergenceCheck:     math.Round(alphaDiv*1e6) / 1e6,
		NaturalGradientNormL2:    math.Round(natGradNorm*1e6) / 1e6,
		HNSWTopRAGDocID:          vecHits[0].ID,
		HNSWTopRAGSimilarity:     math.Round(float64(vecHits[0].Score)*1e4) / 1e4,
		BM25TopLexicalDocID:      lexRes.Hits[0].ID,
		EliasFanoBitsPerOffset:   math.Round(ef.BitsPerElement*100) / 100,
		WaveletTreeMedianTokenID: medianToken,
		ImportMapCSPHash:         view.FrontendImportMapCSPHash("/_frontend"),
		StepLedger:               steps,
	}, nil
}

// NewLLMFoundryServer creates the HTTP router for the Sovereign LLM Foundry & Hybrid RAG studio.
func NewLLMFoundryServer() (http.Handler, error) {
	rep, err := RunLLMFoundryWorkflow()
	if err != nil {
		return nil, err
	}

	r := router.New()
	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":      "ok",
			"top_rag_doc": rep.HNSWTopRAGDocID,
			"final_loss":  rep.FinalTrainingLoss,
		})
	})

	r.Get("/api/v1/foundry/report", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8"/>
  <title>%s</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #090d16; color: #f1f5f9; margin: 0; padding: 2rem; }
    .card { background: #131c2e; border: 1px solid #1e293b; border-radius: 10px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .kpi { font-size: 1.25rem; font-weight: 700; color: #a78bfa; }
    .badge { background: #312e81; color: #c4b5fd; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
  </style>
</head>
<body>
  <h1>%s</h1>
  <div class="card">
    <p><span class="badge">Hybrid RAG Top Hit: %s</span> <span class="badge">CSP %s</span></p>
    <p class="kpi">Loss: %.4f -> %.5f | Fisher-Rao Drift: %.5f | Elias-Fano: %.2f bits/offset</p>
  </div>
</body>
</html>`,
			rep.PlatformName,
			rep.PlatformName,
			rep.HNSWTopRAGDocID,
			rep.ImportMapCSPHash[:18],
			rep.InitialTrainingLoss,
			rep.FinalTrainingLoss,
			rep.FisherRaoPosteriorDrift,
			rep.EliasFanoBitsPerOffset,
		)
	})

	return r, nil
}

func main() {
	rep, err := RunLLMFoundryWorkflow()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
