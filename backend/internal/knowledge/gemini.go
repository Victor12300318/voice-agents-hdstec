package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// GeminiEmbedder usa a API de embeddings do Google (mesma chave do Gemini Live).
type GeminiEmbedder struct {
	HTTPClient *http.Client
	APIKey     string
	Model      string // padrão: gemini-embedding-2
}

const (
	defaultEmbeddingModel = "gemini-embedding-2"
	embeddingDimensions   = 768
	embeddingBatchSize    = 100
)

func (g *GeminiEmbedder) Embed(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	model := g.Model
	if model == "" {
		model = defaultEmbeddingModel
	}
	taskType := "RETRIEVAL_DOCUMENT"
	if query {
		taskType = "RETRIEVAL_QUERY"
	}
	client := g.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += embeddingBatchSize {
		batch := texts[start:min(start+embeddingBatchSize, len(texts))]
		reqs := make([]map[string]any, len(batch))
		for i, t := range batch {
			reqs[i] = map[string]any{
				"model":                "models/" + model,
				"content":              map[string]any{"parts": []map[string]string{{"text": t}}},
				"taskType":             taskType,
				"outputDimensionality": embeddingDimensions,
			}
		}
		body, _ := json.Marshal(map[string]any{"requests": reqs})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			"https://generativelanguage.googleapis.com/v1beta/models/"+model+":batchEmbedContents", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", g.APIKey)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("embeddings: HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))
		}
		var parsed struct {
			Embeddings []struct {
				Values []float32 `json:"values"`
			} `json:"embeddings"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		if len(parsed.Embeddings) != len(batch) {
			return nil, fmt.Errorf("embeddings: esperados %d vetores, vieram %d", len(batch), len(parsed.Embeddings))
		}
		for _, e := range parsed.Embeddings {
			out = append(out, e.Values)
		}
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
