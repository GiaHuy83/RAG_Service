package httpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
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

	// 6. Test multipart/form-data upload + OCR preview + MCP ocr_preview_file (text/native PDF, no live key)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "guide.md")
	_, _ = fw.Write([]byte("# Hướng dẫn Upload\nHỗ trợ PDF và ảnh qua 2-Tier OCR."))
	_ = mw.WriteField("namespace", "default")
	_ = mw.WriteField("category_path", "guides/upload")
	_ = mw.WriteField("embed_provider", "none")
	_ = mw.Close()

	req = httptest.NewRequest(http.MethodPost, "/api/v1/documents/upload", &mpBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "plain_text") {
		t.Fatalf("POST /api/v1/documents/upload = %d: %s", rec.Code, rec.Body.String())
	}

	// Test JSON base64 OCR preview via MCP
	b64 := base64.StdEncoding.EncodeToString([]byte("# Preview\nNội dung kiểm tra OCR preview."))
	ocrCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "ocr_preview_file", "arguments": map[string]any{"filename": "note.md", "data_base64": b64}},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(ocrCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "plain_text") {
		t.Fatalf("MCP ocr_preview_file = %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Test POST /api/v1/documents/sync + RBAC Signed Scope Token enforcement (403 on restricted doc)
	syncBody := `{"namespace":"app","embed_provider":"none","allowed_roles":["admin"],"files":[{"path":"cmd/main.go","content":"package main\nfunc StartServer() {}\n"}]}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/documents/sync", bytes.NewBufferString(syncBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ingested":1`) {
		t.Fatalf("POST /api/v1/documents/sync = %d: %s", rec.Code, rec.Body.String())
	}
	var syncRes domain.SyncCodeFilesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &syncRes)

	// Issue customer scope token
	tokReq := `{"namespace":"app","roles":["customer"]}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/scope-token", bytes.NewBufferString(tokReq))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/scope-token = %d: %s", rec.Code, rec.Body.String())
	}
	var tokRes domain.ScopeTokenResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &tokRes)

	// Customer scope token MUST get 403 Forbidden when reading admin-only synced file sections
	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+syncRes.DocumentIDs[0]+"/sections", nil)
	req.Header.Set("Authorization", "Bearer "+tokRes.Token)
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for customer reading admin doc, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Test PATCH /api/v1/documents/{id}/permissions + MCP initialize instructions + MCP RBAC tools
	pubDoc, err := svc.IngestDocument(context.Background(), domain.IngestDocumentRequest{
		Title:         "Chính sách Nội bộ",
		Namespace:     "app",
		EmbedProvider: "none",
		Content:       "# Nội quy\nTài liệu ban đầu công khai.",
	})
	if err != nil {
		t.Fatalf("public doc ingest failed: %v", err)
	}
	// Customer can read initially
	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+pubDoc.ID+"/sections", nil)
	req.Header.Set("Authorization", "Bearer "+tokRes.Token)
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK before restricting, got %d", rec.Code)
	}

	// Restrict via MCP update_document_permissions
	permCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_document_permissions",
			"arguments": map[string]any{
				"document_id":   pubDoc.ID,
				"allowed_roles": []string{"admin", "finance"},
			},
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(permCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "finance") {
		t.Fatalf("MCP update_document_permissions = %d: %s", rec.Code, rec.Body.String())
	}

	// Customer is now immediately blocked (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+pubDoc.ID+"/sections", nil)
	req.Header.Set("Authorization", "Bearer "+tokRes.Token)
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden after restricting permissions, got %d", rec.Code)
	}

	// MCP initialize must include MANDATORY DOCUMENT PERMISSION & RBAC PROTOCOL instructions
	initCall := `{"jsonrpc":"2.0","id":6,"method":"initialize","params":{}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(initCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "MANDATORY DOCUMENT PERMISSION") {
		t.Fatalf("MCP initialize missing RBAC instructions: %d %s", rec.Code, rec.Body.String())
	}

	// MCP browse_knowledge_toc with caller_roles=["guest"] hides restricted doc, ["admin"] shows [roles: admin, finance]
	guestTocCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "browse_knowledge_toc",
			"arguments": map[string]any{"namespace": "app", "caller_roles": []string{"guest"}},
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(guestTocCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), pubDoc.ID) {
		t.Fatalf("MCP guest TOC leaked restricted doc: %s", rec.Body.String())
	}

	adminTocCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "browse_knowledge_toc",
			"arguments": map[string]any{"namespace": "app", "path": "general", "caller_roles": []string{"admin"}},
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(adminTocCall))
	req.Header.Set("X-API-Key", "rag-key")
	rec = httptest.NewRecorder()
	apiSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "[roles: admin, finance]") {
		t.Fatalf("MCP admin TOC missing [roles: admin, finance] badge: %s", rec.Body.String())
	}
}
