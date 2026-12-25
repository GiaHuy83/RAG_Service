package claude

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
	BaseURL   string
	APIKey    string
	ChatModel string
}

// Adapter implements domain.AIProvider for Anthropic Claude Messages API.
type Adapter struct {
	cfg        Config
	httpClient *http.Client
}

func New(cfg Config, httpClient *http.Client) *Adapter {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.ChatModel == "" {
		cfg.ChatModel = "claude-3-5-sonnet-latest"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 45 * time.Second}
	}
	return &Adapter{cfg: cfg, httpClient: httpClient}
}

func (a *Adapter) Name() string        { return "claude" }
func (a *Adapter) SupportsEmbed() bool { return false }
func (a *Adapter) SupportsOCR() bool   { return strings.TrimSpace(a.cfg.APIKey) != "" }

func (a *Adapter) Chat(ctx context.Context, req domain.ChatRequest) (*domain.ChatResult, error) {
	model := req.Model
	if model == "" {
		model = a.cfg.ChatModel
	}

	msgs := make([]map[string]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := "user"
		if strings.EqualFold(m.Role, "assistant") {
			role = "assistant"
		}
		msgs = append(msgs, map[string]string{"role": role, "content": m.Content})
	}

	payload := map[string]any{
		"model":       model,
		"max_tokens":  2048,
		"temperature": req.Temperature,
		"messages":    msgs,
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		payload["system"] = req.SystemPrompt
	}

	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", a.cfg.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: claude network error: %v", domain.ErrProviderFailure, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: claude HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Content) == 0 {
		return nil, fmt.Errorf("%w: claude returned empty content", domain.ErrProviderFailure)
	}

	var sb strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return &domain.ChatResult{Content: sb.String(), Model: model}, nil
}

func (a *Adapter) Embed(_ context.Context, _ string) ([]float32, error) {
	return nil, domain.ErrEmbeddingNotReady
}

func (a *Adapter) ExtractDocumentMarkdown(ctx context.Context, req domain.OCRRequest) (*domain.OCRResult, error) {
	model := req.Model
	if model == "" {
		model = a.cfg.ChatModel
	}
	blockType := "image"
	if strings.EqualFold(req.MIMEType, "application/pdf") {
		blockType = "document"
	}
	encoded := base64.StdEncoding.EncodeToString(req.Data)
	payload := map[string]any{
		"model":       model,
		"max_tokens":  8192,
		"temperature": 0.1,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []any{
					map[string]any{
						"type": blockType,
						"source": map[string]string{
							"type":       "base64",
							"media_type": req.MIMEType,
							"data":       encoded,
						},
					},
					map[string]any{
						"type": "text",
						"text": req.Prompt,
					},
				},
			},
		},
	}

	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", a.cfg.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: claude ocr network error: %v", domain.ErrProviderFailure, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: claude ocr HTTP %d: %s", domain.ErrProviderFailure, resp.StatusCode, string(respBytes))
	}

	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Content) == 0 {
		return nil, fmt.Errorf("%w: claude ocr returned empty content", domain.ErrProviderFailure)
	}
	var sb strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return &domain.OCRResult{Markdown: sb.String(), Model: model}, nil
}
