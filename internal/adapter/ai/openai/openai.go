package openai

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
	ProviderName string // "openai" or "openai_compat" (OpenRouter / Groq / DeepSeek / Ollama)
	BaseURL      string
	APIKey       string
	ChatModel    string
	EmbedModel   string
}

// Adapter implements domain.AIProvider for OpenAI and OpenAI-Compatible APIs.
type Adapter struct {
	cfg        Config
	httpClient *http.Client
}

func New(cfg Config, httpClient *http.Client) *Adapter {
	if cfg.ProviderName == "" {
		cfg.ProviderName = "openai"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.ChatModel == "" {
		cfg.ChatModel = "gpt-4o-mini"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 45 * time.Second}
	}
	return &Adapter{cfg: cfg, httpClient: httpClient}
}

func (a *Adapter) Name() string { return a.cfg.ProviderName }
func (a *Adapter) SupportsEmbed() bool {
	if strings.TrimSpace(a.cfg.EmbedModel) == "" {
		return false
	}
	return strings.TrimSpace(a.cfg.APIKey) != "" || a.cfg.ProviderName == "openai_compat"
}
func (a *Adapter) SupportsOCR() bool {
	return strings.TrimSpace(a.cfg.APIKey) != "" || a.cfg.ProviderName == "openai_compat"
}

func (a *Adapter) Chat(ctx context.Context, req domain.ChatRequest) (*domain.ChatResult, error) {
	model := req.Model
	if model == "" {
		model = a.cfg.ChatModel
	}

	msgs := make([]map[string]string, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": req.SystemPrompt})
	}
	for _, m := range req.Messages {
		role := "user"
		if strings.EqualFold(m.Role, "assistant") {
			role = "assistant"
		}
		msgs = append(msgs, map[string]string{"role": role, "content": m.Content})
	}

	payload := map[string]any{
		"model":       model,
		"messages":    msgs,
		"temperature": req.Temperature,
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}

	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(a.cfg.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %s chat error: %v", domain.ErrProviderFailure, a.cfg.ProviderName, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: %s HTTP %d: %s", domain.ErrProviderFailure, a.cfg.ProviderName, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("%w: %s returned empty choices", domain.ErrProviderFailure, a.cfg.ProviderName)
	}
	return &domain.ChatResult{Content: parsed.Choices[0].Message.Content, Model: model}, nil
}

func (a *Adapter) Embed(ctx context.Context, text string) ([]float32, error) {
	if !a.SupportsEmbed() {
		return nil, domain.ErrEmbeddingNotReady
	}
	payload := map[string]any{
		"model":      a.cfg.EmbedModel,
		"input":      text,
		"dimensions": domain.EmbeddingDimension,
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/embeddings", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(a.cfg.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %s embed error: %v", domain.ErrProviderFailure, a.cfg.ProviderName, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: %s embed HTTP %d: %s", domain.ErrProviderFailure, a.cfg.ProviderName, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Data) == 0 {
		return nil, fmt.Errorf("%w: %s embed returned empty vector", domain.ErrProviderFailure, a.cfg.ProviderName)
	}
	return parsed.Data[0].Embedding, nil
}

// EmbedBatch implements domain.BatchEmbedder using OpenAI's array input (up to 64 items per HTTP call).
func (a *Adapter) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if !a.SupportsEmbed() {
		return nil, domain.ErrEmbeddingNotReady
	}
	if len(texts) == 0 {
		return nil, nil
	}
	const batchSize = 64
	out := make([][]float32, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := start + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		payload := map[string]any{
			"model":      a.cfg.EmbedModel,
			"input":      texts[start:end],
			"dimensions": domain.EmbeddingDimension,
		}
		raw, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/embeddings", bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if strings.TrimSpace(a.cfg.APIKey) != "" {
			httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
		}

		resp, err := a.httpClient.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("%w: %s batch embed error: %v", domain.ErrProviderFailure, a.cfg.ProviderName, err)
		}
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("%w: %s batch embed HTTP %d: %s", domain.ErrProviderFailure, a.cfg.ProviderName, resp.StatusCode, string(respBytes))
		}
		var parsed struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Data) != end-start {
			return nil, fmt.Errorf("%w: %s batch embed returned mismatched vectors", domain.ErrProviderFailure, a.cfg.ProviderName)
		}
		for i, item := range parsed.Data {
			idx := item.Index
			if idx < 0 || idx >= end-start {
				idx = i
			}
			out[start+idx] = item.Embedding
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
	var mediaPart map[string]any
	if strings.EqualFold(req.MIMEType, "application/pdf") {
		fname := strings.TrimSpace(req.Filename)
		if fname == "" {
			fname = "document.pdf"
		}
		mediaPart = map[string]any{
			"type": "file",
			"file": map[string]string{
				"filename":  fname,
				"file_data": "data:application/pdf;base64," + encoded,
			},
		}
	} else {
		mediaPart = map[string]any{
			"type": "image_url",
			"image_url": map[string]string{
				"url": "data:" + req.MIMEType + ";base64," + encoded,
			},
		}
	}

	payload := map[string]any{
		"model":       model,
		"temperature": 0.1,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []any{
					mediaPart,
					map[string]any{"type": "text", "text": req.Prompt},
				},
			},
		},
	}

	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(a.cfg.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %s ocr error: %v", domain.ErrProviderFailure, a.cfg.ProviderName, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: %s ocr HTTP %d: %s", domain.ErrProviderFailure, a.cfg.ProviderName, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("%w: %s ocr returned empty choices", domain.ErrProviderFailure, a.cfg.ProviderName)
	}
	return &domain.OCRResult{Markdown: parsed.Choices[0].Message.Content, Model: model}, nil
}
