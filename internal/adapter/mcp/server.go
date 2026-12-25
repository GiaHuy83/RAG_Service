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
				"serverInfo":      map[string]any{"name": "rag-service-mcp", "version": "1.0.0"},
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
					"allowed_roles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "RBAC roles permitted to query this doc (default ['*'])"},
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
					"filename":       map[string]any{"type": "string"},
					"data_base64":    map[string]any{"type": "string"},
					"title":          map[string]any{"type": "string"},
					"namespace":      map[string]any{"type": "string"},
					"category_path":  map[string]any{"type": "string"},
					"cross_paths":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"auto_classify":  map[string]any{"type": "boolean"},
					"ocr_mode":       map[string]any{"type": "string", "description": "auto | force_ocr | native_only"},
					"ocr_provider":   map[string]any{"type": "string", "description": "gemini | openai | claude | openai_compat"},
					"embed_provider": map[string]any{"type": "string"},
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
			"description": "Entry-point Hierarchical Table of Contents (Tree TOC) browser. Start with empty path '' to see top branches, then drill down to specific category paths (O(log N) navigation for 10,000+ docs).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace": map[string]any{"type": "string"},
					"path":      map[string]any{"type": "string", "description": "Category path prefix (empty for root entry point)"},
					"limit":     map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "search_knowledge_index",
			"description": "Fast keyword search across document titles, category paths, summaries, and headings without reading chunk contents.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":     map[string]any{"type": "string"},
					"namespace": map[string]any{"type": "string"},
					"limit":     map[string]any{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "read_document_sections",
			"description": "Read clean, de-overlapped logical # Heading sections of a target document directly (no fragmented chunks).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"document_id": map[string]any{"type": "string"},
					"heading":     map[string]any{"type": "string", "description": "Optional heading substring filter"},
				},
				"required": []string{"document_id"},
			},
		},
		{
			"name":        "list_documents",
			"description": "List ingested knowledge base documents.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"namespace": map[string]any{"type": "string"}},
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
			"description": "Run Hybrid Retrieval (pgvector Cosine + PostgreSQL FTS RRF) without LLM generation.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":     map[string]any{"type": "string"},
					"namespace": map[string]any{"type": "string"},
					"top_k":     map[string]any{"type": "integer"},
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
			"name":        "get_integration_guide",
			"description": "Return AI_GUIDE.md for integrating with the RAG Service.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func resourceDefinitions() []map[string]any {
	return []map[string]any{
		{"uri": "rag://kb/entry-point", "name": "Knowledge Base Root Entry-Point TOC", "mimeType": "application/json"},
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
		var args struct{ Namespace string `json:"namespace"` }
		_ = json.Unmarshal(params.Arguments, &args)
		path := "/api/v1/documents"
		if args.Namespace != "" {
			path += "?namespace=" + url.QueryEscape(args.Namespace)
		}
		text, isErr = s.callAPI(ctx, http.MethodGet, path, nil)
	case "delete_document":
		var args struct{ DocumentID string `json:"document_id"` }
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodDelete, "/api/v1/documents/"+url.PathEscape(args.DocumentID), nil)
	case "browse_knowledge_toc":
		var args struct {
			Namespace string `json:"namespace"`
			Path      string `json:"path"`
			Limit     int    `json:"limit"`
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
		text, isErr = s.callAPI(ctx, http.MethodGet, path, nil)
	case "search_knowledge_index":
		var args struct {
			Query     string `json:"query"`
			Namespace string `json:"namespace"`
			Limit     int    `json:"limit"`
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
		text, isErr = s.callAPI(ctx, http.MethodGet, "/api/v1/kb/index-search?"+q.Encode(), nil)
	case "read_document_sections":
		var args struct {
			DocumentID string `json:"document_id"`
			Heading    string `json:"heading"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		path := "/api/v1/documents/" + url.PathEscape(args.DocumentID) + "/sections"
		if args.Heading != "" {
			path += "?heading=" + url.QueryEscape(args.Heading)
		}
		text, isErr = s.callAPI(ctx, http.MethodGet, path, nil)
	case "search_chunks":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/rag/search", args)
	case "rag_query":
		var args map[string]any
		_ = json.Unmarshal(params.Arguments, &args)
		text, isErr = s.callAPI(ctx, http.MethodPost, "/api/v1/rag/query", args)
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

func (s *Server) callAPI(ctx context.Context, method, path string, body any) (string, bool) {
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
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err.Error(), true
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), resp.StatusCode >= 400
}
