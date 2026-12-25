package laya

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"rag-service/internal/domain"
)

// Client is an optional HTTP adapter for an external Laya System-1 Decision Classifier sidecar
// (recommended only on VPS >= 2-4GB RAM; Render Free defaults to the zero-RAM deterministic gate).
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func New(baseURL, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2500 * time.Millisecond}
	}
	return &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: httpClient,
	}
}

func (c *Client) Name() string { return "laya" }

func (c *Client) SelectDocuments(ctx context.Context, query string, entries []domain.DocumentIndexEntry, topK int) ([]string, float64, error) {
	if c.baseURL == "" || len(entries) == 0 {
		return nil, 0, fmt.Errorf("laya sidecar not configured")
	}
	if topK <= 0 {
		topK = 3
	}
	choices := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		choices = append(choices, map[string]string{
			"id":      e.ID,
			"title":   e.Title,
			"summary": e.Summary,
			"path":    e.CategoryPath,
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"query":   query,
		"top_k":   topK,
		"choices": choices,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/decide", bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if resp.StatusCode >= 400 {
		return nil, 0, fmt.Errorf("laya HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		SelectedIDs []string `json:"selected_ids"`
		Confidence  float64  `json:"confidence"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, err
	}
	return parsed.SelectedIDs, parsed.Confidence, nil
}
