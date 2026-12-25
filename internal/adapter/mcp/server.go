package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const protocolVersion = "2024-11-05"

type Config struct {
	BaseURL      string
	APIKey       string
	APIKeys      []string
	GuidePath    string
	MCPGuidePath string
	SchemaPath   string
}

type Server struct {
	cfg        Config
	httpClient *http.Client
}

func NewServer(cfg Config, httpClient *http.Client) *Server {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://127.0.0.1:8083"
	}
	if cfg.GuidePath == "" {
		cfg.GuidePath = "AI_GUIDE.md"
	}
	if cfg.MCPGuidePath == "" {
		cfg.MCPGuidePath = "MCP_GUIDE.md"
	}
	if cfg.SchemaPath == "" {
		cfg.SchemaPath = "migrations/001_init_rag_schema.sql"
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	return &Server{cfg: cfg, httpClient: httpClient}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func NewInProcessClient(handler http.Handler) *http.Client {
	return &http.Client{Transport: inProcessRoundTripper{handler: handler}}
}

type inProcessRoundTripper struct{ handler http.Handler }

func (rt inProcessRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := &inMemResponseWriter{header: make(http.Header), code: http.StatusOK}
	r2 := req.Clone(req.Context())
	r2.RequestURI = req.URL.RequestURI()
	rt.handler.ServeHTTP(rec, r2)
	return &http.Response{
		StatusCode: rec.code,
		Status:     fmt.Sprintf("%d %s", rec.code, http.StatusText(rec.code)),
		Header:     rec.header,
		Body:       io.NopCloser(bytes.NewReader(rec.body.Bytes())),
		Request:    req,
	}, nil
}

type inMemResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (w *inMemResponseWriter) Header() http.Header         { return w.header }
func (w *inMemResponseWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *inMemResponseWriter) Write(b []byte) (int, error) { return w.body.Write(b) }

func (s *Server) validToken(provided string) bool {
	if provided == "" {
		return false
	}
	candidates := s.cfg.APIKeys
	if len(candidates) == 0 && s.cfg.APIKey != "" {
		candidates = []string{s.cfg.APIKey}
	}
	if len(candidates) == 0 {
		return true
	}
	pb := []byte(provided)
	for _, k := range candidates {
		if subtle.ConstantTimeCompare(pb, []byte(k)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if token == "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if !s.validToken(token) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":            "rag-service-mcp",
			"protocolVersion": protocolVersion,
			"transport":       "streamable-http",
			"endpoint":        s.cfg.BaseURL + "/mcp",
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var req rpcRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(s.HandleRequest(r.Context(), req))
}

func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		if err := enc.Encode(s.HandleRequest(ctx, req)); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) HandleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
				"serverInfo":      map[string]any{"name": "rag-service-mcp", "version": "2.0.0"},
				"instructions": "MANDATORY DOCUMENT PERMISSION & RBAC PROTOCOL:\n" +
					"1. Every knowledge document has `allowed_roles` permissions (e.g. [\"*\"] for public, or restricted roles like [\"admin\", \"finance\", \"staff\"]).\n" +
					"2. BEFORE INGESTING (`ingest_document`, `ingest_file_ocr`, `sync_code_files`): Carefully evaluate document sensitivity! Never leave confidential, internal, HR, finance, or private source-code documents at default [\"*\"] without confirming with the user — set `allowed_roles` explicitly (or update existing docs via `update_document_permissions`).\n" +
					"3. BEFORE BROWSING OR QUERYING (`browse_knowledge_toc`, `search_knowledge_index`, `read_document_sections`, `search_chunks`, `rag_query`): Inspect the `[roles: ...]` badge on documents and ALWAYS pass `caller_roles` matching the authenticated user's actual role! Never expose, quote, or summarize restricted documents to unauthorized roles.\n" +
					"4. FRONTEND / APP INTEGRATION: Never expose `X-API-Key` in browser code. Always mint a role-locked `rscope_...` token on the backend via `issue_scope_token` (`POST /api/v1/auth/scope-token`) and send `Authorization: Bearer rscope_...`.",
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}}
	case "tools/call":
		return s.handleToolCall(ctx, req)
	case "resources/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": resourceDefinitions()}}
	case "resources/read":
		return s.handleResourceRead(ctx, req)
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}}
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "check_health",
			"description": "Check RAG Service health, pgvector DB status, and configured AI providers.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "ingest_document",
			"description": "Chunk (heading-aware recursive with overlap), optionally classify into a hierarchical category_path/cross_paths, embed (768d pgvector), and store a document.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":            map[string]any{"type": "string"},
					"content":          map[string]any{"type": "string"},
					"source":           map[string]any{"type": "string", "description": "File path or logical source ID for upsert"},
					"namespace":        map[string]any{"type": "string"},
					"category_path":    map[string]any{"type": "string", "description": "Hierarchical path e.g. commerce/payments/refunds"},
					"cross_paths":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional cross-category symlink paths"},
					"summary":          map[string]any{"type": "string"},
					"auto_classify":    map[string]any{"type": "boolean", "description": "Auto-assign category_path, cross_paths and summary using AI"},
					"upsert_by_source": map[string]any{"type": "boolean", "description": "Skip unchanged content_hash or replace existing doc with same source"},
					"allowed_roles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "CRITICAL RBAC PERMISSION: Roles allowed to read/query this doc (default ['*']). Set explicitly (e.g. ['admin','finance']) for sensitive docs!"},
					"chunk_size":       map[string]any{"type": "integer"},
					"chunk_overlap":    map[string]any{"type": "integer"},
				},
				"required": []string{"title", "content"},
			},
		},
		{
			"name":        "sync_code_files",
			"description": "Incrementally sync source code files (.go, .ts, .py, .cs, .sql) for Coding Agents. Uses symbol-aware chunking with LineStart/LineEnd and skips unchanged content_hash.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace":      map[string]any{"type": "string"},
					"embed_provider": map[string]any{"type": "string"},
					"allowed_roles":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"delete_missing": map[string]any{"type": "boolean"},
					"files": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"path":          map[string]any{"type": "string"},
								"content":       map[string]any{"type": "string"},
								"content_type":  map[string]any{"type": "string"},
								"category_path": map[string]any{"type": "string"},
							},
							"required": []string{"path", "content"},
						},
					},
				},
				"required": []string{"files"},
			},
		},
		{
			"name":        "ingest_file_ocr",
			"description": "Ingest a PDF, PNG, JPEG, WEBP, or text file (base64) using 2-tier extraction (pure-Go native PDF text + Vision AI OCR-to-Markdown), then chunk, classify into Tree TOC, and store.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filename":         map[string]any{"type": "string"},
					"data_base64":      map[string]any{"type": "string"},
					"title":            map[string]any{"type": "string"},
					"source":           map[string]any{"type": "string"},
					"namespace":        map[string]any{"type": "string"},
					"category_path":    map[string]any{"type": "string"},
					"cross_paths":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"allowed_roles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "CRITICAL RBAC PERMISSION: Roles allowed to read/query this uploaded file (default ['*']). Set explicitly for sensitive PDFs/images!"},
					"upsert_by_source": map[string]any{"type": "boolean"},
					"auto_classify":    map[string]any{"type": "boolean"},
					"ocr_mode":         map[string]any{"type": "string", "description": "auto | force_ocr | native_only"},
					"ocr_provider":     map[string]any{"type": "string", "description": "gemini | openai | claude | openai_compat"},
					"embed_provider":   map[string]any{"type": "string"},
				},
				"required": []string{"filename", "data_base64"},
			},
		},
		{
			"name":        "ocr_preview_file",
			"description": "Extract clean Markdown from a PDF or image (base64) using 2-tier OCR without saving to the database.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"filename":     map[string]any{"type": "string"},
					"data_base64":  map[string]any{"type": "string"},
					"ocr_mode":     map[string]any{"type": "string", "description": "auto | force_ocr | native_only"},
					"ocr_provider": map[string]any{"type": "string"},
				},
				"required": []string{"filename", "data_base64"},
			},
		},
		{
			"name":        "browse_knowledge_toc",
			"description": "Entry-point Hierarchical Table of Contents (Tree TOC) browser. Shows `[roles: ...]` on every doc. Pass `caller_roles` to filter strictly by end-user role.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace":    map[string]any{"type": "string"},
					"path":         map[string]any{"type": "string", "description": "Category path prefix (empty for root entry point)"},
					"caller_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Caller roles for RBAC filtering (omit for admin/full view)"},
					"limit":        map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "search_knowledge_index",
			"description": "Fast keyword search across document titles, category paths, summaries, and headings without reading chunk contents. Respects `caller_roles` RBAC.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":        map[string]any{"type": "string"},
					"namespace":    map[string]any{"type": "string"},
					"caller_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"limit":        map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "read_document_sections",
			"description": "Read clean, de-overlapped logical # Heading sections of a target document directly (returns allowed_roles & enforces caller_roles -> 403 if unauthorized).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"document_id":  map[string]any{"type": "string"},
					"heading":      map[string]any{"type": "string", "description": "Optional heading substring filter"},
					"caller_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"document_id"},
			},
		},
		{
			"name":        "list_documents",
			"description": "List ingested knowledge base documents with their `allowed_roles` permissions.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace":    map[string]any{"type": "string"},
					"caller_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			"name":        "update_document_permissions",
			"description": "Update RBAC `allowed_roles` (and optional `category_path`) on an existing document immediately without re-chunking or re-embedding.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"document_id":   map[string]any{"type": "string"},
					"allowed_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "e.g. ['*'] for public or ['admin', 'finance'] for restricted"},
					"category_path": map[string]any{"type": "string"},
				},
				"required": []string{"document_id", "allowed_roles"},
			},
		},
		{
			"name":        "manage_role_policy",
			"description": "List, upsert, or delete namespace RBAC role policies (allowed_prefixes, denied_prefixes, allow_web_search, max_context_tokens).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":             map[string]any{"type": "string", "description": "list | upsert | delete"},
					"namespace":          map[string]any{"type": "string"},
					"role":               map[string]any{"type": "string"},
					"allowed_prefixes":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"denied_prefixes":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"allow_web_search":   map[string]any{"type": "boolean"},
					"max_context_tokens": map[string]any{"type": "integer"},
				},
				"required": []string{"action"},
			},
		},
		{
			"name":        "issue_scope_token",
			"description": "Mint an HMAC-signed `rscope_...` token locked to a namespace and caller roles for untrusted browser/frontend clients.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace":        map[string]any{"type": "string"},
					"roles":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"allowed_prefixes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"denied_prefixes":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"ttl_seconds":      map[string]any{"type": "integer"},
				},
				"required": []string{"roles"},
			},
		},
		{
			"name":        "delete_document",
			"description": "Delete a document and its chunks by ID.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"document_id": map[string]any{"type": "string"}},
				"required":   []string{"document_id"},
			},
		},
		{
			"name":        "search_chunks",
			"description": "Run RBAC-scoped Hybrid Retrieval (pgvector Cosine + PostgreSQL FTS RRF) without LLM generation.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":        map[string]any{"type": "string"},
					"namespace":    map[string]any{"type": "string"},
					"caller_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"top_k":        map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "rag_query",
			"description": "Ask a question using Hybrid RAG or Hierarchical Tree-Index RAG (retrieval_strategy: 'hybrid' | 'tree_index' | 'auto'), optional web_search_mode ('off' | 'fallback' | 'always'), and RBAC caller_roles.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":              map[string]any{"type": "string"},
					"provider":           map[string]any{"type": "string", "description": "gemini | openai | claude | openai_compat"},
					"router_model":       map[string]any{"type": "string", "description": "Optional lightweight model for tree routing"},
					"namespace":          map[string]any{"type": "string"},
					"retrieval_strategy": map[string]any{"type": "string", "description": "hybrid | tree_index | auto"},
					"web_search_mode":    map[string]any{"type": "string", "description": "off | fallback | always"},
					"caller_roles":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"max_context_tokens": map[string]any{"type": "integer"},
					"top_k":              map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "ingest_from_file_service",
			"description": "Download an original file (PDF/image/Markdown) from Core Platform File Service by file_id via API Gateway, run 2-Tier OCR & chunking, and tag RBAC allowed_roles.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_id":       map[string]any{"type": "string", "description": "File ID returned by File Service"},
					"namespace":     map[string]any{"type": "string"},
					"title":         map[string]any{"type": "string"},
					"category_path": map[string]any{"type": "string"},
					"allowed_roles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"ocr_mode":      map[string]any{"type": "string", "description": "auto | force_ocr | native_only"},
				},
				"required": []string{"file_id"},
			},
		},
		{
			"name":        "get_integration_guide",
			"description": "Return AI_GUIDE.md for integrating with the RAG Service.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func resourceDefinitions() []map[string]any {
	return []map[string]any{
		{"uri": "rag://kb/entry-point", "name": "Knowledge Base Root Entry-Point TOC", "mimeType": "application/json"},
		{"uri": "rag://guide/rbac", "name": "Document Permissions & RBAC Enforcement Guide", "mimeType": "text/markdown"},
		{"uri": "rag://guide/ai", "name": "RAG Service AI Guide", "mimeType": "text/markdown"},
		{"uri": "rag://guide/mcp", "name": "RAG Service MCP Guide", "mimeType": "text/markdown"},
		{"uri": "rag://schema/sql", "name": "Supabase pgvector Schema (rag)", "mimeType": "text/sql"},
	}
}

func (s *Server) handleResourceRead(ctx context.Context, req rpcRequest) rpcResponse {
	var params struct{ URI string `json:"uri"` }
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
	}
	if params.URI == "rag://guide/rbac" {
		guide := "# Document Permissions & RBAC Guide\n\n" +
			"1. **Set `allowed_roles` on every sensitive document** (`ingest_document`, `ingest_file_ocr`, `sync_code_files`, or `update_document_permissions`). Default is `[\"*\"]` (public).\n" +
			"2. **Always enforce `caller_roles`** when browsing TOC, searching index, reading sections, or calling `rag_query` on behalf of an end-user.\n" +
			"3. **Use `manage_role_policy`** to restrict category branches (`allowed_prefixes` / `denied_prefixes`) and `allow_web_search` per role.\n" +
			"4. **Use `issue_scope_token`** on your backend to mint `rscope_...` tokens for browser/mobile clients so users cannot spoof `caller_roles: [\"admin\"]`."
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"contents": []map[string]any{{"uri": params.URI, "mimeType": "text/markdown", "text": guide}}},
		}
	}
	if params.URI == "rag://kb/entry-point" {
		text, isErr := s.callAPI(ctx, http.MethodGet, "/api/v1/kb/toc?namespace=default", nil)
		if isErr {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32603, Message: text}}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"contents": []map[string]any{{"uri": params.URI, "mimeType": "application/json", "text": text}}},
		}
	}
	var path, mime string
	switch params.URI {
	case "rag://guide/ai":
		path, mime = s.cfg.GuidePath, "text/markdown"
	case "rag://guide/mcp":
		path, mime = s.cfg.MCPGuidePath, "text/markdown"
	case "rag://schema/sql":
		path, mime = s.cfg.SchemaPath, "text/sql"
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown URI"}}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32603, Message: err.Error()}}
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  map[string]any{"contents": []map[string]any{{"uri": params.URI, "mimeType": mime, "text": string(data)}}},
	}
}

func (s *Server) handleToolCall(ctx context.Context, req rpcRequest) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid tool call"}}
	}

	var text string
	var isErr bool

	switch params.Name {
	case "check_health":
		text, isErr = s.callAPI(ctx, http.MethodGet, "/health", nil)
	case "ingest_document":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/documents", args)
	case "sync_code_files":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/documents/sync", args)
	case "ingest_file_ocr":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/documents/upload", args)
	case "ocr_preview_file":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/documents/ocr-preview", args)
	case "list_documents":
		var args struct {
			Namespace   string   `json:"namespace"`
			CallerRoles []string `json:"caller_roles"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		path := "/api/v1/documents"
		if args.Namespace != "" {
			path += "?namespace=" + url.QueryEscape(args.Namespace)
		}
		text, isErr = s.callAPIWithRoles(ctx, http.MethodGet, path, nil, args.CallerRoles)
	case "update_document_permissions":
		var args struct {
			DocumentID   string   `json:"document_id"`
			AllowedRoles []string `json:"allowed_roles"`
			CategoryPath *string  `json:"category_path"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPatch, "/api/v1/documents/"+url.PathEscape(args.DocumentID)+"/permissions", map[string]any{
			"allowed_roles": args.AllowedRoles,
			"category_path": args.CategoryPath,
		})
	case "manage_role_policy":
		var args struct {
			Action           string   `json:"action"`
			Namespace        string   `json:"namespace"`
			Role             string   `json:"role"`
			AllowedPrefixes  []string `json:"allowed_prefixes"`
			DeniedPrefixes   []string `json:"denied_prefixes"`
			AllowWebSearch   *bool    `json:"allow_web_search"`
			MaxContextTokens int      `json:"max_context_tokens"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		switch strings.ToLower(strings.TrimSpace(args.Action)) {
		case "list":
			p := "/api/v1/rbac/policies"
			if args.Namespace != "" {
				p += "?namespace=" + url.QueryEscape(args.Namespace)
			}
			text, isErr = s.callAPI(ctx, http.MethodGet, p, nil)
		case "delete":
			ns := args.Namespace
			if ns == "" {
				ns = "default"
			}
			text, isErr = s.callAPI(ctx, http.MethodDelete, "/api/v1/rbac/policies/"+url.PathEscape(ns)+"/"+url.PathEscape(args.Role), nil)
		default:
			allowWeb := true
			if args.AllowWebSearch != nil {
				allowWeb = *args.AllowWebSearch
			}
			text, isErr = s.callAPI(ctx, http.MethodPut, "/api/v1/rbac/policies", map[string]any{
				"namespace":          args.Namespace,
				"role":               args.Role,
				"allowed_prefixes":   args.AllowedPrefixes,
				"denied_prefixes":    args.DeniedPrefixes,
				"allow_web_search":   allowWeb,
				"max_context_tokens": args.MaxContextTokens,
			})
		}
	case "ingest_from_file_service":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/documents/from-file", args)
	case "issue_scope_token":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/auth/scope-token", args)
	case "delete_document":
		var args struct{ DocumentID string `json:"document_id"` }
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodDelete, "/api/v1/documents/"+url.PathEscape(args.DocumentID), nil)
	case "browse_knowledge_toc":
		var args struct {
			Namespace   string   `json:"namespace"`
			Path        string   `json:"path"`
			CallerRoles []string `json:"caller_roles"`
			Limit       int      `json:"limit"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		q := url.Values{}
		if args.Namespace != "" {
			q.Set("namespace", args.Namespace)
		}
		if args.Path != "" {
			q.Set("path", args.Path)
		}
		if args.Limit > 0 {
			q.Set("limit", fmt.Sprintf("%d", args.Limit))
		}
		path := "/api/v1/kb/toc"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		text, isErr = s.callAPIWithRoles(ctx, http.MethodGet, path, nil, args.CallerRoles)
	case "search_knowledge_index":
		var args struct {
			Query       string   `json:"query"`
			Namespace   string   `json:"namespace"`
			CallerRoles []string `json:"caller_roles"`
			Limit       int      `json:"limit"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		q := url.Values{}
		q.Set("q", args.Query)
		if args.Namespace != "" {
			q.Set("namespace", args.Namespace)
		}
		if args.Limit > 0 {
			q.Set("limit", fmt.Sprintf("%d", args.Limit))
		}
		text, isErr = s.callAPIWithRoles(ctx, http.MethodGet, "/api/v1/kb/index-search?"+q.Encode(), nil, args.CallerRoles)
	case "read_document_sections":
		var args struct {
			DocumentID  string   `json:"document_id"`
			Heading     string   `json:"heading"`
			CallerRoles []string `json:"caller_roles"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		path := "/api/v1/documents/" + url.PathEscape(args.DocumentID) + "/sections"
		if args.Heading != "" {
			path += "?heading=" + url.QueryEscape(args.Heading)
		}
		text, isErr = s.callAPIWithRoles(ctx, http.MethodGet, path, nil, args.CallerRoles)
	case "search_chunks":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPIWithRoles(ctx, http.MethodPost, "/api/v1/rag/search", args, extractStringSlice(args["caller_roles"]))
	case "rag_query":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPIWithRoles(ctx, http.MethodPost, "/api/v1/rag/query", args, extractStringSlice(args["caller_roles"]))
	case "get_integration_guide":
		data, err := os.ReadFile(s.cfg.GuidePath)
		if err != nil {
			text, isErr = err.Error(), true
		} else {
			text = string(data)
		}
	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool: " + params.Name}}
	}

	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr},
	}
}

func extractStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func (s *Server) callAPI(ctx context.Context, method, path string, body any) (string, bool) {
	return s.callAPIWithRoles(ctx, method, path, body, nil)
}

func (s *Server) callAPIWithRoles(ctx context.Context, method, path string, body any, callerRoles []string) (string, bool) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err.Error(), true
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.BaseURL+path, bodyReader)
	if err != nil {
		return err.Error(), true
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	apiKey := s.cfg.APIKey
	if apiKey == "" && len(s.cfg.APIKeys) > 0 {
		apiKey = s.cfg.APIKeys[0]
	}
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	if len(callerRoles) > 0 {
		req.Header.Set("X-RAG-Roles", strings.Join(callerRoles, ","))
	} else {
		req.Header.Set("X-RAG-Admin", "true")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err.Error(), true
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), resp.StatusCode >= 400
}
