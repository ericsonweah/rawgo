package ai

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
	"sync/atomic"
)

// DeterministicProvider is a zero-network, deterministic local AI Provider suitable for
// offline development, CLI self-tests, and deterministic integration tests.
type DeterministicProvider struct {
	ProviderName string
	DefaultModel string
	Responder    func(ctx context.Context, req *Request) (*Response, error)
	seq          atomic.Int64
}

// NewDeterministicProvider creates a local DeterministicProvider (default name "mock").
func NewDeterministicProvider(name string) *DeterministicProvider {
	clean := strings.ToLower(strings.TrimSpace(name))
	if clean == "" {
		clean = "mock"
	}
	return &DeterministicProvider{
		ProviderName: clean,
		DefaultModel: DefaultGeminiModel,
	}
}

func (p *DeterministicProvider) Name() string {
	return p.ProviderName
}

func (p *DeterministicProvider) Generate(ctx context.Context, req *Request) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Responder != nil {
		return p.Responder(ctx, req)
	}
	id := fmt.Sprintf("int_mock_%d", p.seq.Add(1))
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.DefaultModel
	}
	steps := req.EffectiveSteps()
	lastUser := ""
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Type == StepUserInput {
			lastUser = steps[i].Text
			break
		}
	}
	reply := "Deterministic AI response: " + strings.TrimSpace(lastUser)
	inTok := int64(len(lastUser)/4 + 1)
	outTok := int64(len(reply)/4 + 1)
	return &Response{
		ID:       id,
		Provider: p.ProviderName,
		Model:    model,
		Text:     reply,
		Steps:    []Step{{Type: StepModelOutput, Text: reply}},
		Usage: Usage{
			InputTokens:  inTok,
			OutputTokens: outTok,
			TotalTokens:  inTok + outTok,
		},
		FinishReason: "STOP",
	}, nil
}

func (p *DeterministicProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	resp, err := p.Generate(ctx, req)
	if err != nil {
		return nil, err
	}
	words := strings.Fields(resp.Text)
	events := make([]StreamEvent, 0, len(words)+len(resp.Thoughts)+len(resp.ToolCalls)+2)
	events = append(events, StreamEvent{
		Type:          EventCreated,
		InteractionID: resp.ID,
		Model:         resp.Model,
	})
	for i, th := range resp.Thoughts {
		if strings.TrimSpace(th) != "" {
			events = append(events, StreamEvent{
				Type:          EventThoughtDelta,
				InteractionID: resp.ID,
				Model:         resp.Model,
				Delta:         th,
			})
		}
		if i < len(resp.ThoughtSignatures) && resp.ThoughtSignatures[i] != "" {
			events = append(events, StreamEvent{
				Type:          EventThoughtSignature,
				InteractionID: resp.ID,
				Model:         resp.Model,
				Signature:     resp.ThoughtSignatures[i],
			})
		}
	}
	for _, st := range resp.Steps {
		if st.Type == StepThought && len(resp.Thoughts) == 0 {
			if st.ThoughtSummary != "" {
				events = append(events, StreamEvent{
					Type:          EventThoughtDelta,
					InteractionID: resp.ID,
					Model:         resp.Model,
					Delta:         st.ThoughtSummary,
				})
			}
			if st.Signature != "" {
				events = append(events, StreamEvent{
					Type:          EventThoughtSignature,
					InteractionID: resp.ID,
					Model:         resp.Model,
					Signature:     st.Signature,
				})
			}
		}
	}
	for _, tc := range resp.ToolCalls {
		tcCopy := tc
		events = append(events, StreamEvent{
			Type:          EventToolCall,
			InteractionID: resp.ID,
			Model:         resp.Model,
			ToolCall:      &tcCopy,
		})
	}
	if len(resp.ToolCalls) == 0 {
		for _, st := range resp.Steps {
			if st.Type == StepFunctionCall && st.FunctionCall != nil {
				tcCopy := *st.FunctionCall
				events = append(events, StreamEvent{
					Type:          EventToolCall,
					InteractionID: resp.ID,
					Model:         resp.Model,
					ToolCall:      &tcCopy,
				})
			}
		}
	}
	for i, w := range words {
		chunk := w
		if i > 0 {
			chunk = " " + w
		}
		events = append(events, StreamEvent{
			Type:          EventTextDelta,
			InteractionID: resp.ID,
			Model:         resp.Model,
			Delta:         chunk,
		})
	}
	usageCopy := resp.Usage
	events = append(events, StreamEvent{
		Type:          EventCompleted,
		InteractionID: resp.ID,
		Model:         resp.Model,
		Usage:         &usageCopy,
	})
	return &sliceStream{events: events}, nil
}

type sliceStream struct {
	events []StreamEvent
	idx    int
	closed bool
}

func (s *sliceStream) Next() (StreamEvent, error) {
	if s.closed || s.idx >= len(s.events) {
		return StreamEvent{}, io.EOF
	}
	ev := s.events[s.idx]
	s.idx++
	return ev, nil
}

func (s *sliceStream) Close() error {
	s.closed = true
	return nil
}

// Embed computes deterministic unit-normalized SHA-256 derived vectors for offline similarity tests.
func (p *DeterministicProvider) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dim := req.OutputDimensionality
	if dim <= 0 {
		dim = 8
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultGeminiEmbeddingModel
	}
	out := make([][]float64, 0, len(req.Inputs))
	var tok int64
	for _, text := range req.Inputs {
		tok += int64(len(text)/4 + 1)
		vec := make([]float64, dim)
		var normSq float64
		for d := 0; d < dim; d++ {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", d, strings.ToLower(strings.TrimSpace(text)))))
			u := binary.BigEndian.Uint32(sum[:4])
			val := (float64(u)/float64(math.MaxUint32))*2.0 - 1.0
			vec[d] = val
			normSq += val * val
		}
		norm := math.Sqrt(normSq)
		if norm > 0 {
			for d := range vec {
				vec[d] /= norm
			}
		}
		out = append(out, vec)
	}
	return &EmbedResponse{
		Provider:   p.ProviderName,
		Model:      model,
		Embeddings: out,
		Usage:      Usage{InputTokens: tok, TotalTokens: tok},
	}, nil
}
