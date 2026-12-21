package httpserver_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/console"
	httpserver "rag-service/internal/adapter/http"
	"rag-service/internal/adapter/mcp"
	"rag-service/internal/adapter/storage/memory"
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
}
