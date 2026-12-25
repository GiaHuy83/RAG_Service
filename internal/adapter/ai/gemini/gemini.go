package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"rag-service/internal/domain"
)

type Config struct {
	BaseURL    string
	APIKey     string
	ChatModel  string
	EmbedModel string
}

// Adapter implements domain.AIProvider for Google Gemini REST API
// (generateContent + embedContent with 768-dim output for pgvector).
type Adapter struct {
	cfg        Config
	httpClient *http.Client
}

func New(cfg Config, httpClient *http.Client) *Adapter {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://generativelanguage.googleapis.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.ChatModel == "" {
		cfg.ChatModel = "gemini-3.5-flash-lite"
	}
	if cfg.EmbedModel == "" {
		cfg.EmbedModel = "gemini-embedding-001"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 45 * time.Second}
	}
	return &Adapter{cfg: cfg, httpClient: httpClient}
}

func (a *Adapter) Name() string        { return "gemini" }
func (a *Adapter) SupportsEmbed() bool { return a.cfg.EmbedModel != "" && a.cfg.APIKey != "" }
func (a *Adapter) SupportsOCR() bool   { return strings.TrimSpace(a.cfg.APIKey) != "" }

func (a *Adapter) Chat(ctx context.Context, req domain.ChatRequest) (*domain.ChatResult, error) {
	model := req.Model
	if model == "" {
		model = a.cfg.ChatModel
	}

	contents := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := "user"
		if strings.EqualFold(m.Role, "assistant") || strings.EqualFold(m.Role, "model") {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]string{{"text": m.Content}},
		})
	}

	genCfg := map[string]any{
		"temperature": req.Temperature,
	}
	if req.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = req.MaxTokens
	}
	payload := map[string]any{
		"contents":         contents,
		"generationConfig": genCfg,
	}
	if req.EnableWebGrounding {
		payload["tools"] = []map[string]any{{"google_search": map[string]any{}}}
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]string{{"text": req.SystemPrompt}},
		}
	}

	raw, _ := json.Marshal(payload)
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent?key=%s", a.cfg.BaseURL, model, a.cfg.APIKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: gemini chat network error: %v", domain.ErrProviderFailure, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: gemini HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			GroundingMetadata *struct {
				GroundingChunks []struct {
					Web *struct {
						URI   string `json:"uri"`
						Title string `json:"title"`
					} `json:"web"`
				} `json:"groundingChunks"`
			} `json:"groundingMetadata"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("%w: gemini decode error: %v", domain.ErrProviderFailure, err)
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("%w: gemini returned empty candidates", domain.ErrProviderFailure)
	}

	var sb strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		sb.WriteString(p.Text)
	}
	var webCites []domain.WebCitation
	if gm := parsed.Candidates[0].GroundingMetadata; gm != nil {
		for _, gc := range gm.GroundingChunks {
			if gc.Web != nil && gc.Web.URI != "" {
				webCites = append(webCites, domain.WebCitation{
					Title:  gc.Web.Title,
					URL:    gc.Web.URI,
					Engine: "gemini_google_search",
				})
			}
		}
	}
	return &domain.ChatResult{Content: sb.String(), Model: model, WebCitations: webCites}, nil
}

func (a *Adapter) Embed(ctx context.Context, text string) ([]float32, error) {
	payload := map[string]any{
		"model": "models/" + a.cfg.EmbedModel,
		"content": map[string]any{
			"parts": []map[string]string{{"text": text}},
		},
		"outputDimensionality": domain.EmbeddingDimension,
	}
	raw, _ := json.Marshal(payload)
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:embedContent?key=%s", a.cfg.BaseURL, a.cfg.EmbedModel, a.cfg.APIKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: gemini embed error: %v", domain.ErrProviderFailure, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: gemini embed HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Embedding struct {
			Values []float32 `json:"values"`
		} `json:"embedding"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Embedding.Values) == 0 {
		return nil, fmt.Errorf("%w: gemini embed returned invalid vector", domain.ErrProviderFailure)
	}
	return parsed.Embedding.Values, nil
}

// EmbedBatch implements domain.BatchEmbedder using Gemini :batchEmbedContents (up to 32 items per HTTP call).
func (a *Adapter) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	const batchSize = 32
	out := make([][]float32, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := start + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		reqs := make([]map[string]any, 0, end-start)
		for _, t := range texts[start:end] {
			reqs = append(reqs, map[string]any{
				"model": "models/" + a.cfg.EmbedModel,
				"content": map[string]any{
					"parts": []map[string]string{{"text": t}},
				},
				"outputDimensionality": domain.EmbeddingDimension,
			})
		}
		raw, _ := json.Marshal(map[string]any{"requests": reqs})
		endpoint := fmt.Sprintf("%s/v1beta/models/%s:batchEmbedContents?key=%s", a.cfg.BaseURL, a.cfg.EmbedModel, a.cfg.APIKey)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := a.httpClient.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("%w: gemini batch embed error: %v", domain.ErrProviderFailure, err)
		}
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("%w: gemini batch embed HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
		}
		var parsed struct {
			Embeddings []struct {
				Values []float32 `json:"values"`
			} `json:"embeddings"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Embeddings) != end-start {
			return nil, fmt.Errorf("%w: gemini batch embed returned mismatched vectors", domain.ErrProviderFailure)
		}
		for i, emb := range parsed.Embeddings {
			out[start+i] = emb.Values
		}
	}
	return out, nil
}

func (a *Adapter) ExtractDocumentMarkdown(ctx context.Context, req domain.OCRRequest) (*domain.OCRResult, error) {
	model := req.Model
	if model == "" {
		model = a.cfg.ChatModel
	}
	encoded := base64.StdEncoding.EncodeToString(req.Data)
	payload := map[string]any{
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{
						"inline_data": map[string]string{
							"mime_type": req.MIMEType,
							"data":      encoded,
						},
					},
					{
						"text": req.Prompt,
					},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature":     0.1,
			"maxOutputTokens": 8192,
		},
	}

	raw, _ := json.Marshal(payload)
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent?key=%s", a.cfg.BaseURL, model, a.cfg.APIKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: gemini ocr network error: %v", domain.ErrProviderFailure, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: gemini ocr HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("%w: gemini ocr decode error: %v", domain.ErrProviderFailure, err)
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("%w: gemini ocr returned empty candidates", domain.ErrProviderFailure)
	}
	var sb strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		sb.WriteString(p.Text)
	}
	return &domain.OCRResult{Markdown: sb.String(), Model: model}, nil
}
