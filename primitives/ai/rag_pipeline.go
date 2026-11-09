package ai

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// ChunkConfig configures sliding-window word/paragraph chunking for RAG document ingestion.
type ChunkConfig struct {
	ChunkSizeWords int `json:"chunk_size_words"`
	OverlapWords   int `json:"overlap_words"`
}

func (c ChunkConfig) withDefaults() ChunkConfig {
	if c.ChunkSizeWords <= 0 {
		c.ChunkSizeWords = 64
	}
	if c.OverlapWords < 0 {
		c.OverlapWords = 0
	}
	if c.OverlapWords >= c.ChunkSizeWords {
		c.OverlapWords = c.ChunkSizeWords / 4
	}
	return c
}

// RAGChunk represents an indexed document segment with lexical tokens and dense vector embedding.
type RAGChunk struct {
	ID         string            `json:"id"`
	DocID      string            `json:"doc_id"`
	Title      string            `json:"title,omitempty"`
	ChunkIndex int               `json:"chunk_index"`
	Text       string            `json:"text"`
	Embedding  []float64         `json:"embedding,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// RAGRetrievedChunk represents a hybrid-ranked chunk returned by Reciprocal Rank Fusion (RRF).
type RAGRetrievedChunk struct {
	Chunk         RAGChunk `json:"chunk"`
	RRFScore      float64  `json:"rrf_score"`
	LexicalScore  float64  `json:"lexical_score"`
	LexicalRank   int      `json:"lexical_rank"`
	VectorScore   float64  `json:"vector_score"`
	VectorRank    int      `json:"vector_rank"`
	PhraseMatched bool     `json:"phrase_matched"`
}

// RAGCitation links a grounded answer reference `[1]` back to its source RAGChunk.
type RAGCitation struct {
	Index    int     `json:"index"`
	ChunkID  string  `json:"chunk_id"`
	DocID    string  `json:"doc_id"`
	Title    string  `json:"title,omitempty"`
	Snippet  string  `json:"snippet"`
	RRFScore float64 `json:"rrf_score"`
}

// RAGQueryRequest specifies a hybrid retrieval-augmented generation query.
type RAGQueryRequest struct {
	Query             string            `json:"query"`
	TopK              int               `json:"top_k,omitempty"`
	RRFK              float64           `json:"rrf_k,omitempty"`
	LexicalWeight     float64           `json:"lexical_weight,omitempty"`
	VectorWeight      float64           `json:"vector_weight,omitempty"`
	Filter            map[string]string `json:"filter,omitempty"`
	Provider          string            `json:"provider,omitempty"`
	Model             string            `json:"model,omitempty"`
	SystemInstruction string            `json:"system_instruction,omitempty"`
}

// RAGQueryResponse holds the grounded answer, retrieved hybrid chunks, citations, and LLM usage.
type RAGQueryResponse struct {
	Query     string              `json:"query"`
	Answer    string              `json:"answer"`
	Prompt    string              `json:"prompt"`
	Retrieved []RAGRetrievedChunk `json:"retrieved"`
	Citations []RAGCitation       `json:"citations"`
	Provider  string              `json:"provider,omitempty"`
	Model     string              `json:"model,omitempty"`
	Usage     Usage               `json:"usage"`
}

// ChunkDocument splits text into overlapping word chunks with deterministic IDs (`<docID>#chunk_<i_0>`).
func ChunkDocument(docID, title, text string, metadata map[string]string, cfg ChunkConfig) []RAGChunk {
	cfg = cfg.withDefaults()
	words := strings.Fields(strings.TrimSpace(text))
	if len(words) == 0 {
		return nil
	}
	step := cfg.ChunkSizeWords - cfg.OverlapWords
	if step <= 0 {
		step = cfg.ChunkSizeWords
	}
	var chunks []RAGChunk
	chunkIdx := 0
	for start := 0; start < len(words); start += step {
		end := min(len(words), start+cfg.ChunkSizeWords)
		segment := strings.Join(words[start:end], " ")
		metaCopy := make(map[string]string, len(metadata))
		for k, v := range metadata {
			metaCopy[k] = v
		}
		chunks = append(chunks, RAGChunk{
			ID:         fmt.Sprintf("%s#chunk_%d", docID, chunkIdx),
			DocID:      docID,
			Title:      title,
			ChunkIndex: chunkIdx,
			Text:       segment,
			Metadata:   metaCopy,
		})
		chunkIdx++
		if end == len(words) {
			break
		}
	}
	return chunks
}

// RAGRetrieverFunc is an optional external hybrid retriever callback (e.g. bridging primitives/search + primitives/vector in MVC).
type RAGRetrieverFunc func(ctx context.Context, req RAGQueryRequest, queryEmbedding []float64) ([]RAGRetrievedChunk, error)

// RAGPipeline orchestrates document chunking, embedding, BM25F + Vector RRF hybrid retrieval,
// grounded prompt construction, and citation-verified answer generation.
type RAGPipeline struct {
	mu           sync.RWMutex
	provider     Provider
	chunkCfg     ChunkConfig
	embedDim     int
	chunks       map[string]RAGChunk
	chunkOrder   []string
	externalRetr RAGRetrieverFunc
}

// NewRAGPipeline creates a new RAGPipeline.
func NewRAGPipeline(provider Provider, chunkCfg ChunkConfig, embedDim int) *RAGPipeline {
	if embedDim <= 0 {
		embedDim = 64
	}
	return &RAGPipeline{
		provider: provider,
		chunkCfg: chunkCfg.withDefaults(),
		embedDim: embedDim,
		chunks:   make(map[string]RAGChunk),
	}
}

// SetProvider binds a direct Provider to the RAGPipeline.
func (p *RAGPipeline) SetProvider(prov Provider) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.provider = prov
}

// SetExternalRetriever registers an external hybrid retriever (such as MVC's Search + HNSW Vector engine).
func (p *RAGPipeline) SetExternalRetriever(fn RAGRetrieverFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.externalRetr = fn
}

// EmbedText computes a dense float64 embedding vector for text using the configured Provider or deterministic semantic hashing.
func (p *RAGPipeline) EmbedText(ctx context.Context, text string) ([]float64, error) {
	p.mu.RLock()
	prov := p.provider
	dim := p.embedDim
	p.mu.RUnlock()

	if prov != nil {
		if resp, err := prov.Embed(ctx, &EmbedRequest{
			Inputs:               []string{text},
			OutputDimensionality: dim,
		}); err == nil && resp != nil && len(resp.Embeddings) > 0 && len(resp.Embeddings[0]) > 0 {
			return resp.Embeddings[0], nil
		}
	}
	return DeterministicSemanticEmbedding(text, dim), nil
}

// IngestDocument chunks a document, computes embeddings for each chunk, and stores them in the pipeline.
func (p *RAGPipeline) IngestDocument(ctx context.Context, docID, title, text string, metadata map[string]string) ([]RAGChunk, error) {
	chunks := ChunkDocument(docID, title, text, metadata, p.chunkCfg)
	for i := range chunks {
		emb, err := p.EmbedText(ctx, chunks[i].Title+" "+chunks[i].Text)
		if err != nil {
			return nil, err
		}
		chunks[i].Embedding = emb
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ch := range chunks {
		if _, exists := p.chunks[ch.ID]; !exists {
			p.chunkOrder = append(p.chunkOrder, ch.ID)
		}
		p.chunks[ch.ID] = ch
	}
	return chunks, nil
}

// RetrieveHybrid performs hybrid BM25F + positional phrase + vector cosine retrieval fused with Reciprocal Rank Fusion (RRF).
func (p *RAGPipeline) RetrieveHybrid(ctx context.Context, req RAGQueryRequest) ([]RAGRetrievedChunk, error) {
	qEmb, err := p.EmbedText(ctx, req.Query)
	if err != nil {
		return nil, err
	}
	p.mu.RLock()
	ext := p.externalRetr
	p.mu.RUnlock()

	if ext != nil {
		res, err := ext(ctx, req, qEmb)
		if err == nil && len(res) > 0 {
			return res, nil
		}
	}

	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}
	rrfK := req.RRFK
	if rrfK <= 0 {
		rrfK = 60.0
	}
	lexW := req.LexicalWeight
	vecW := req.VectorWeight
	if lexW <= 0 && vecW <= 0 {
		lexW = 1.0
		vecW = 1.0
	}

	p.mu.RLock()
	candidates := make([]RAGChunk, 0, len(p.chunkOrder))
	for _, id := range p.chunkOrder {
		ch := p.chunks[id]
		if !ragMatchesFilter(ch.Metadata, req.Filter) {
			continue
		}
		candidates = append(candidates, ch)
	}
	p.mu.RUnlock()

	if len(candidates) == 0 {
		return nil, nil
	}

	qTokens := tokenizeRAGText(req.Query)
	type docInfo struct {
		titleToks []string
		bodyToks  []string
		titlePos  map[string][]int
		bodyPos   map[string][]int
	}
	infos := make([]docInfo, len(candidates))
	df := make(map[string]int)
	var sumTitleLen, sumBodyLen int

	for i, ch := range candidates {
		tToks := tokenizeRAGText(ch.Title)
		bToks := tokenizeRAGText(ch.Text)
		sumTitleLen += len(tToks)
		sumBodyLen += len(bToks)
		tPos := make(map[string][]int)
		bPos := make(map[string][]int)
		seen := make(map[string]bool)
		for idx, t := range tToks {
			tPos[t] = append(tPos[t], idx)
			seen[t] = true
		}
		for idx, t := range bToks {
			bPos[t] = append(bPos[t], idx)
			seen[t] = true
		}
		for t := range seen {
			df[t]++
		}
		infos[i] = docInfo{
			titleToks: tToks,
			bodyToks:  bToks,
			titlePos:  tPos,
			bodyPos:   bPos,
		}
	}

	avgTitle := max(1.0, float64(sumTitleLen)/float64(len(candidates)))
	avgBody := max(1.0, float64(sumBodyLen)/float64(len(candidates)))
	nDocs := float64(len(candidates))
	const k1 = 1.2
	const b = 0.75

	lexScores := make([]float64, len(candidates))
	phraseMatched := make([]bool, len(candidates))
	vecScores := make([]float64, len(candidates))

	for i, ch := range candidates {
		var sc float64
		for _, qt := range qTokens {
			docFreq := float64(df[qt])
			if docFreq == 0 {
				continue
			}
			idf := math.Log(1.0 + (nDocs-docFreq+0.5)/(docFreq+0.5))
			if tf := float64(len(infos[i].titlePos[qt])); tf > 0 {
				dl := float64(len(infos[i].titleToks))
				sc += idf * 3.0 * ((tf * (k1 + 1.0)) / (tf + k1*(1.0-b+b*(dl/avgTitle))))
			}
			if tf := float64(len(infos[i].bodyPos[qt])); tf > 0 {
				dl := float64(len(infos[i].bodyToks))
				sc += idf * 1.0 * ((tf * (k1 + 1.0)) / (tf + k1*(1.0-b+b*(dl/avgBody))))
			}
		}
		if len(qTokens) >= 2 {
			if ragHasAdjacentPhrase(infos[i].titlePos, qTokens) || ragHasAdjacentPhrase(infos[i].bodyPos, qTokens) {
				phraseMatched[i] = true
				sc += 2.5
			}
		}
		lexScores[i] = sc
		vecScores[i] = ragCosineFloat64(qEmb, ch.Embedding)
	}

	lexOrder := make([]int, 0, len(candidates))
	vecOrder := make([]int, 0, len(candidates))
	for i := range candidates {
		if lexScores[i] > 0 {
			lexOrder = append(lexOrder, i)
		}
		if vecScores[i] > 0 {
			vecOrder = append(vecOrder, i)
		}
	}
	slices.SortFunc(lexOrder, func(a, b int) int {
		if lexScores[a] != lexScores[b] {
			if lexScores[a] > lexScores[b] {
				return -1
			}
			return 1
		}
		return cmp.Compare(candidates[a].ID, candidates[b].ID)
	})
	slices.SortFunc(vecOrder, func(a, b int) int {
		if vecScores[a] != vecScores[b] {
			if vecScores[a] > vecScores[b] {
				return -1
			}
			return 1
		}
		return cmp.Compare(candidates[a].ID, candidates[b].ID)
	})

	lexRank := make(map[int]int, len(lexOrder))
	for idx, ci := range lexOrder {
		lexRank[ci] = idx + 1
	}
	vecRank := make(map[int]int, len(vecOrder))
	for idx, ci := range vecOrder {
		vecRank[ci] = idx + 1
	}

	var out []RAGRetrievedChunk
	for i, ch := range candidates {
		lr := lexRank[i]
		vr := vecRank[i]
		if lr == 0 && vr == 0 {
			continue
		}
		var rrf float64
		if lr > 0 && lexW > 0 {
			rrf += lexW * (1.0 / (rrfK + float64(lr)))
		}
		if vr > 0 && vecW > 0 {
			rrf += vecW * (1.0 / (rrfK + float64(vr)))
		}
		rrf += 1e-4*lexScores[i] + 1e-4*vecScores[i]
		out = append(out, RAGRetrievedChunk{
			Chunk:         ch,
			RRFScore:      math.Round(rrf*1e6) / 1e6,
			LexicalScore:  math.Round(lexScores[i]*1e6) / 1e6,
			LexicalRank:   lr,
			VectorScore:   math.Round(vecScores[i]*1e6) / 1e6,
			VectorRank:    vr,
			PhraseMatched: phraseMatched[i],
		})
	}
	slices.SortFunc(out, func(a, b RAGRetrievedChunk) int {
		if a.RRFScore != b.RRFScore {
			if a.RRFScore > b.RRFScore {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Chunk.ID, b.Chunk.ID)
	})
	if topK > 0 && len(out) > topK {
		out = out[:topK]
	}
	return out, nil
}

// BuildGroundedPrompt constructs a citation-grounded prompt from the user query and retrieved chunks.
func BuildGroundedPrompt(query string, retrieved []RAGRetrievedChunk) string {
	var sb strings.Builder
	sb.WriteString("Use the following retrieved context passages to answer the question accurately. Cite sources inline using [1], [2], etc.\n\n")
	for i, item := range retrieved {
		citeNum := i + 1
		sb.WriteString(fmt.Sprintf("[%d] Source: %s", citeNum, item.Chunk.ID))
		if item.Chunk.Title != "" {
			sb.WriteString(fmt.Sprintf(" (%s)", item.Chunk.Title))
		}
		sb.WriteString("\n")
		sb.WriteString(item.Chunk.Text)
		sb.WriteString("\n\n")
	}
	sb.WriteString("Question: ")
	sb.WriteString(strings.TrimSpace(query))
	sb.WriteString("\nAnswer:")
	return sb.String()
}

// Query executes the end-to-end RAG pipeline: hybrid BM25F + Vector RRF retrieval, prompt grounding,
// LLM generation (or deterministic grounded synthesis), and citation verification.
func (p *RAGPipeline) Query(ctx context.Context, req RAGQueryRequest) (*RAGQueryResponse, error) {
	retrieved, err := p.RetrieveHybrid(ctx, req)
	if err != nil {
		return nil, err
	}
	prompt := BuildGroundedPrompt(req.Query, retrieved)

	p.mu.RLock()
	prov := p.provider
	p.mu.RUnlock()

	var answer, providerName, modelName string
	var usage Usage

	genReq := &Request{
		Provider:          req.Provider,
		Model:             req.Model,
		SystemInstruction: req.SystemInstruction,
		Prompt:            prompt,
	}
	if prov != nil {
		if resp, err := prov.Generate(ctx, genReq); err == nil && resp != nil && strings.TrimSpace(resp.Text) != "" {
			answer = resp.Text
			providerName = resp.Provider
			modelName = resp.Model
			usage = resp.Usage
		}
	}
	if answer == "" {
		providerName = "rawgo-rag-grounded"
		modelName = "deterministic-synthesizer"
		if len(retrieved) == 0 {
			answer = "No relevant documents matched the query."
		} else {
			var parts []string
			for i, r := range retrieved {
				if i >= 2 {
					break
				}
				parts = append(parts, fmt.Sprintf("%s [%d]", strings.TrimSpace(r.Chunk.Text), i+1))
			}
			answer = strings.Join(parts, " ")
		}
	}

	citations := make([]RAGCitation, 0, len(retrieved))
	for i, r := range retrieved {
		citeMarker := fmt.Sprintf("[%d]", i+1)
		if strings.Contains(answer, citeMarker) || i == 0 {
			snippet := r.Chunk.Text
			if len(snippet) > 160 {
				snippet = snippet[:160] + "..."
			}
			citations = append(citations, RAGCitation{
				Index:    i + 1,
				ChunkID:  r.Chunk.ID,
				DocID:    r.Chunk.DocID,
				Title:    r.Chunk.Title,
				Snippet:  snippet,
				RRFScore: r.RRFScore,
			})
		}
	}

	return &RAGQueryResponse{
		Query:     req.Query,
		Answer:    answer,
		Prompt:    prompt,
		Retrieved: retrieved,
		Citations: citations,
		Provider:  providerName,
		Model:     modelName,
		Usage:     usage,
	}, nil
}

// DeterministicSemanticEmbedding generates an L2-normalized float64 feature-hash vector of dimension dim.
func DeterministicSemanticEmbedding(text string, dim int) []float64 {
	if dim <= 0 {
		dim = 64
	}
	vec := make([]float64, dim)
	tokens := tokenizeRAGText(text)
	if len(tokens) == 0 {
		return vec
	}
	addFeature := func(feat string, weight float64) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(feat))
		sum := h.Sum64()
		idx := int(sum % uint64(dim))
		sign := 1.0
		if (sum>>32)&1 == 1 {
			sign = -1.0
		}
		vec[idx] += sign * weight
	}
	for i, tok := range tokens {
		addFeature("tok:"+tok, 2.0)
		if i+1 < len(tokens) {
			addFeature("bi:"+tok+"_"+tokens[i+1], 2.5)
		}
		for j := 0; j+3 <= len(tok); j++ {
			addFeature("tri:"+tok[j:j+3], 0.75)
		}
	}
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	if norm > 0 {
		inv := 1.0 / math.Sqrt(norm)
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec
}

func ragMatchesFilter(meta, filter map[string]string) bool {
	if len(filter) == 0 {
		return true
	}
	for k, want := range filter {
		if meta[k] != want {
			return false
		}
	}
	return true
}

func tokenizeRAGText(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := stemRAGToken(cur.String())
			if len(tok) >= 2 {
				out = append(out, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := stemRAGToken(cur.String())
		if len(tok) >= 2 {
			out = append(out, tok)
		}
	}
	return out
}

func stemRAGToken(tok string) string {
	if len(tok) <= 3 {
		return tok
	}
	for _, suf := range []string{"ing", "ers", "ies", "ed", "es", "er", "ly", "s"} {
		if strings.HasSuffix(tok, suf) && len(tok)-len(suf) >= 3 {
			if suf == "ies" {
				return tok[:len(tok)-3] + "y"
			}
			return tok[:len(tok)-len(suf)]
		}
	}
	return tok
}

func ragHasAdjacentPhrase(posMap map[string][]int, phrase []string) bool {
	if len(phrase) < 2 {
		return false
	}
	starts := posMap[phrase[0]]
	for _, s := range starts {
		cur := s
		ok := true
		for i := 1; i < len(phrase); i++ {
			found := false
			for _, np := range posMap[phrase[i]] {
				if np == cur+1 || np == cur+2 {
					cur = np
					found = true
					break
				}
			}
			if !found {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func ragCosineFloat64(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na <= 0 || nb <= 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
