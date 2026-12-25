package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/console"
	httpserver "rag-service/internal/adapter/http"
	"rag-service/internal/adapter/mcp"
	"rag-service/internal/adapter/storage/memory"
	"rag-service/internal/domain"
	"rag-service/internal/service"
)

func TestHTTP_ConsoleHotReloadAndMCP(t *testing.T) {
	repo := memory.New()
	reg := ai.NewRegistry()
	svc := service.NewRAGService(repo, reg, 800, 150, 5, nil)

	apiSrv := httpserver.New(svc, []string{"rag-key"}, nil)
	apiSrv.MountConsole(console.NewHandler(svc, []string{"rag-key"}, "http://localhost:8083", "rag"))
	apiSrv.MountMCP(mcp.NewServer(mcp.Config{
		BaseURL: "http://localhost:8083",
		APIKey:  "rag-key",
		APIKeys: []string{"rag-key"},
	}, mcp.NewInProcessClient(apiSrv)))

	// 1. GET /health -> 200
	rec := httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health = %d, want 200", rec.Code)
	}

	// 2. GET /console -> 200
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /console = %d, want 200", rec.Code)
	}

	// 3. Hot-reload Gemini AI key via Console API -> 200
	saveBody := `{"enabled":true,"is_default_chat":true,"is_default_embed":true,"config":{"api_key":"AIzaTestKey123","chat_model":"gemini-2.5-flash","embed_model":"text-embedding-004"}}`
	req := httptest.NewRequest(http.MethodPut, "/console/api/providers/gemini", bytes.NewBufferString(saveBody))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /console/api/providers/gemini = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 4. MCP tools/call check_health -> 200
	mcpBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"check_health","arguments":{}}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(mcpBody))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /mcp = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 5. Ingest categorized doc & test /api/v1/kb/toc, /api/v1/kb/index-search, /sections & MCP tools
	doc, err := svc.IngestDocument(context.Background(), domain.IngestDocumentRequest{
		Title:         "Hướng dẫn API Gateway",
		Namespace:     "default",
		CategoryPath:  "platform/gateway",
		CrossPaths:    []string{"architecture"},
		EmbedProvider: "none",
		Summary:       "Tổng quan định tuyến Single Gateway.",
		Content:       "# Định tuyến\nMọi request đi qua Caddy.\n\n# Bảo mật\nXác thực bằng X-API-Key.",
	})
	if err != nil {
		t.Fatalf("IngestDocument failed: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/kb/toc?namespace=default&path=platform", nil)
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "platform/gateway") {
		t.Fatalf("GET /api/v1/kb/toc = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/kb/index-search?namespace=default&q=Gateway", nil)
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), doc.ID) {
		t.Fatalf("GET /api/v1/kb/index-search = %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+doc.ID+"/sections?heading=Bảo%20mật", nil)
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "X-API-Key") {
		t.Fatalf("GET /sections = %d: %s", rec.Code, rec.Body.String())
	}

	tocCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "browse_knowledge_toc", "arguments": map[string]any{"namespace": "default", "path": "architecture"}},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(tocCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), doc.ID) {
		t.Fatalf("MCP browse_knowledge_toc = %d: %s", rec.Code, rec.Body.String())
	}

	secCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "read_document_sections", "arguments": map[string]any{"document_id": doc.ID}},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(secCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Caddy") {
		t.Fatalf("MCP read_document_sections = %d: %s", rec.Code, rec.Body.String())
	}
}
