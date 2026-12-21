package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/ai/gemini"
	"rag-service/internal/adapter/storage/memory"
	"rag-service/internal/domain"
	"rag-service/internal/service"
)

func TestRAGService_IngestHybridSearchAndGroundedQuery(t *testing.T) {
	// Simulate real Gemini REST API (embedContent + generateContent)
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ":embedContent") {
			var body struct {
				Content struct {
					Parts []struct{ Text string `json:"text"` } `json:"parts"`
				} `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			text := ""
			if len(body.Content.Parts) > 0 {
				text = strings.ToLower(body.Content.Parts[0].Text)
			}
			vec := make([]float32, domain.EmbeddingDimension)
			if strings.Contains(text, "đổi trả") || strings.Contains(text, "30 ngày") {
				vec[0] = 0.98
				vec[1] = 0.1
			} else {
				vec[0] = 0.1
				vec[1] = 0.98
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"embedding": map[string]any{"values": vec}})
			return
		}
		if strings.Contains(r.URL.Path, ":generateContent") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"parts": []map[string]string{{"text": "Bạn có thể đổi trả trong vòng 30 ngày [1]."}},
						},
					},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer geminiSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	reg.Register(gemini.New(gemini.Config{
		BaseURL:    geminiSrv.URL,
		APIKey:     "test-gemini-key",
		ChatModel:  "gemini-2.5-flash",
		EmbedModel: "text-embedding-004",
	}, geminiSrv.Client()), true, true)

	svc := service.NewRAGService(repo, reg, 200, 40, 3, nil)
	ctx := context.Background()

	// 1. Ingest Markdown document
	doc, err := svc.IngestDocument(ctx, domain.IngestDocumentRequest{
		Title:     "FAQ Cửa hàng",
		Namespace: "shop",
		Content:   "# Đổi trả\nKhách hàng được đổi trả trong 30 ngày nếu còn tem.\n\n# Vận chuyển\nGiao hàng toàn quốc trong 2-4 ngày.",
	})
	if err != nil {
		t.Fatalf("IngestDocument failed: %v", err)
	}
	if doc.ChunkCount != 2 || doc.EmbedProvider != "gemini" {
		t.Fatalf("unexpected doc metadata: chunks=%d embed=%s", doc.ChunkCount, doc.EmbedProvider)
	}

	// 2. Full RAG Query -> must retrieve "Đổi trả" chunk #1 and return grounded answer with citations
	resp, err := svc.Query(ctx, domain.QueryRequest{
		Query:     "Chính sách đổi trả bao nhiêu ngày?",
		Namespace: "shop",
		Provider:  "gemini",
		TopK:      2,
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if resp.RetrievalMode != "hybrid_rrf" {
		t.Fatalf("expected hybrid_rrf mode, got %s", resp.RetrievalMode)
	}
	if len(resp.Citations) == 0 || resp.Citations[0].Heading != "Đổi trả" {
		t.Fatalf("expected top citation to be 'Đổi trả', got %+v", resp.Citations)
	}
	if !strings.Contains(resp.Answer, "30 ngày") {
		t.Fatalf("unexpected answer: %s", resp.Answer)
	}
}
