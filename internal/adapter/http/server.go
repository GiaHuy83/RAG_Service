package httpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"rag-service/internal/domain"
	"rag-service/internal/service"
)

const maxBodyBytes = 10 << 20 // 10 MiB for document ingestion

type ctxKey string

const (
	ctxScopeKey   ctxKey = "rag_scope"
	ctxLockedNS   ctxKey = "rag_locked_ns"
	ctxScopeToken ctxKey = "rag_is_scope_token"
)

type rateWindow struct {
	count     int
	expiresAt time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]*rateWindow
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string]*rateWindow),
	}
}

func (rl *rateLimiter) setLimit(limit int) {
	if rl == nil || limit <= 0 {
		return
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.limit = limit
	rl.entries = make(map[string]*rateWindow)
}

func (rl *rateLimiter) allow(key string) bool {
	if rl == nil || rl.limit <= 0 {
		return true
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.entries) > 2000 {
		for k, v := range rl.entries {
			if now.After(v.expiresAt) {
				delete(rl.entries, k)
			}
		}
	}
	cur, ok := rl.entries[key]
	if !ok || now.After(cur.expiresAt) {
		rl.entries[key] = &rateWindow{count: 1, expiresAt: now.Add(rl.window)}
		return true
	}
	cur.count++
	return cur.count <= rl.limit
}

type Server struct {
	svc           *service.RAGService
	apiKeys       []string
	scopeSecret   string
	logger        *slog.Logger
	mux           *http.ServeMux
	queryLimiter  *rateLimiter
	uploadLimiter *rateLimiter
}

func New(svc *service.RAGService, apiKeys []string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	secret := ""
	if len(apiKeys) > 0 {
		secret = apiKeys[0]
	}
	s := &Server{
		svc:           svc,
		apiKeys:       apiKeys,
		scopeSecret:   secret,
		logger:        logger,
		mux:           http.NewServeMux(),
		queryLimiter:  newRateLimiter(60, time.Minute),
		uploadLimiter: newRateLimiter(20, time.Minute),
	}

	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.Handle("POST /api/v1/documents", s.requireAPIKey(http.HandlerFunc(s.handleIngestDocument)))
	s.mux.Handle("POST /api/v1/documents/upload", s.requireAPIKey(s.withRateLimit(s.uploadLimiter, http.HandlerFunc(s.handleUploadDocument))))
	s.mux.Handle("POST /api/v1/documents/from-file", s.requireAPIKey(s.withRateLimit(s.uploadLimiter, http.HandlerFunc(s.handleIngestFromFileService))))
	s.mux.Handle("POST /api/v1/documents/sync", s.requireAPIKey(http.HandlerFunc(s.handleSyncCodeFiles)))
	s.mux.Handle("POST /api/v1/documents/ocr-preview", s.requireAPIKey(s.withRateLimit(s.uploadLimiter, http.HandlerFunc(s.handleOCRPreview))))
	s.mux.Handle("PATCH /api/v1/documents/{id}/permissions", s.requireAPIKey(http.HandlerFunc(s.handleUpdateDocumentPermissions)))
	s.mux.Handle("PUT /api/v1/documents/{id}/permissions", s.requireAPIKey(http.HandlerFunc(s.handleUpdateDocumentPermissions)))
	s.mux.Handle("GET /api/v1/documents/{id}/original", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleGetOriginalFileURL)))
	s.mux.Handle("DELETE /api/v1/documents/{id}", s.requireAPIKey(http.HandlerFunc(s.handleDeleteDocument)))

	s.mux.Handle("POST /api/v1/auth/scope-token", s.requireAPIKey(http.HandlerFunc(s.handleIssueScopeToken)))
	s.mux.Handle("GET /api/v1/rbac/policies", s.requireAPIKey(http.HandlerFunc(s.handleListRolePolicies)))
	s.mux.Handle("PUT /api/v1/rbac/policies", s.requireAPIKey(http.HandlerFunc(s.handleUpsertRolePolicy)))
	s.mux.Handle("DELETE /api/v1/rbac/policies/{namespace}/{role}", s.requireAPIKey(http.HandlerFunc(s.handleDeleteRolePolicy)))

	s.mux.Handle("GET /api/v1/documents", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleListDocuments)))
	s.mux.Handle("GET /api/v1/documents/{id}/chunks", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleListChunks)))
	s.mux.Handle("GET /api/v1/documents/{id}/sections", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleListSections)))
	s.mux.Handle("GET /api/v1/kb/toc", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleKBTOC)))
	s.mux.Handle("GET /api/v1/kb/index-search", s.requireAPIKeyOrScope(http.HandlerFunc(s.handleKBIndexSearch)))
	s.mux.Handle("POST /api/v1/rag/search", s.requireAPIKeyOrScope(s.withRateLimit(s.queryLimiter, http.HandlerFunc(s.handleSearch))))
	s.mux.Handle("POST /api/v1/rag/query", s.requireAPIKeyOrScope(s.withRateLimit(s.queryLimiter, http.HandlerFunc(s.handleQuery))))

	return s
}

// SetRateLimits overrides default per-minute rate limits (useful for tests or custom deployment quotas).
func (s *Server) SetRateLimits(queryPerMin, uploadPerMin int) {
	if queryPerMin > 0 {
		s.queryLimiter.setLimit(queryPerMin)
	}
	if uploadPerMin > 0 {
		s.uploadLimiter.setLimit(uploadPerMin)
	}
}

func (s *Server) SetScopeSecret(secret string) {
	if strings.TrimSpace(secret) != "" {
		s.scopeSecret = strings.TrimSpace(secret)
	}
}

func (s *Server) MountMCP(handler http.Handler) {
	if handler != nil {
		s.mux.Handle("/mcp", handler)
	}
}

func (s *Server) MountConsole(handler http.Handler) {
	if handler != nil {
		s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/console", http.StatusFound)
		})
		s.mux.Handle("/console", handler)
		s.mux.Handle("/console/", handler)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) withRateLimit(rl *rateLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := clientRateKey(r)
		if !rl.allow(key) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, please retry later")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func clientRateKey(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-RAG-Scope-Token")); tok != "" {
		sum := sha256.Sum256([]byte(tok))
		return "scope:" + hex.EncodeToString(sum[:8])
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer rscope_") {
		sum := sha256.Sum256([]byte(auth))
		return "scope:" + hex.EncodeToString(sum[:8])
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		return "ip:" + strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return "ip:" + host
	}
	return "ip:" + r.RemoteAddr
}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if provided == "" || !s.validAPIKey(provided) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid X-API-Key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAPIKeyOrScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if provided := strings.TrimSpace(r.Header.Get("X-API-Key")); provided != "" && s.validAPIKey(provided) {
			var scope domain.AccessScope
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-RAG-Admin")), "true") {
				scope.BypassRBAC = true
			} else if rawRoles := strings.TrimSpace(r.Header.Get("X-RAG-Roles")); rawRoles != "" {
				for _, p := range strings.Split(rawRoles, ",") {
					if tp := strings.TrimSpace(p); tp != "" {
						scope.CallerRoles = append(scope.CallerRoles, tp)
					}
				}
			}
			ctx := context.WithValue(r.Context(), ctxScopeKey, scope)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		scopeTok := strings.TrimSpace(r.Header.Get("X-RAG-Scope-Token"))
		if scopeTok == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer rscope_") {
				scopeTok = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			}
		}
		if scopeTok != "" {
			sc, ns, err := service.VerifyScopeToken(scopeTok, s.scopeSecret)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
				return
			}
			ctx := context.WithValue(r.Context(), ctxScopeKey, *sc)
			ctx = context.WithValue(ctx, ctxLockedNS, ns)
			ctx = context.WithValue(ctx, ctxScopeToken, true)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid X-API-Key or scope token")
	})
}

func scopeFromRequest(r *http.Request) (domain.AccessScope, string, bool) {
	sc, _ := r.Context().Value(ctxScopeKey).(domain.AccessScope)
	lockedNS, _ := r.Context().Value(ctxLockedNS).(string)
	isToken, _ := r.Context().Value(ctxScopeToken).(bool)
	return sc, lockedNS, isToken
}

func (s *Server) validAPIKey(provided string) bool {
	pb := []byte(provided)
	for _, k := range s.apiKeys {
		if subtle.ConstantTimeCompare(pb, []byte(k)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.HealthCheck(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unhealthy", "error": err.Error()})
		return
	}
	defChat, defEmbed := s.svc.Defaults()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"providers":     s.svc.ActiveProviders(),
		"default_chat":  defChat,
		"default_embed": defEmbed,
		"web_search":    s.svc.ActiveWebSearchEngine(),
		"file_storage":  s.svc.FileStorageEnabled(),
	})
}

func (s *Server) handleIngestDocument(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	var req domain.IngestDocumentRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON payload")
		return
	}
	doc, err := s.svc.IngestDocument(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, doc)
}

func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	req, err := s.parseFileRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_upload", err.Error())
		return
	}
	res, err := s.svc.IngestFile(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleIngestFromFileService(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	var req domain.IngestFromFileRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON payload")
		return
	}
	res, err := s.svc.IngestFromFileService(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func splitCSVParam(raw string) []string {
	var out []string
	for _, p := range strings.Split(strings.TrimSpace(raw), ",") {
		if tp := strings.TrimSpace(p); tp != "" {
			out = append(out, tp)
		}
	}
	return out
}

func (s *Server) handleGetOriginalFileURL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sc, _, isToken := scopeFromRequest(r)
	var overrideScope *domain.AccessScope
	var callerRoles []string
	if isToken || sc.BypassRBAC || len(sc.CallerRoles) > 0 {
		overrideScope = &sc
	} else {
		callerRoles = splitCSVParam(r.URL.Query().Get("caller_roles"))
	}
	ref, err := s.svc.GetOriginalFileURL(r.Context(), id, callerRoles, overrideScope)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) handleOCRPreview(w http.ResponseWriter, r *http.Request) {
	req, err := s.parseFileRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_upload", err.Error())
		return
	}
	data := req.Data
	if len(data) == 0 && strings.TrimSpace(req.DataBase64) != "" {
		res, err := s.svc.IngestFilePreviewOnly(r.Context(), req)
		if err != nil {
			s.mapError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, err := s.svc.ExtractFileMarkdown(r.Context(), req.Filename, req.ContentType, data, req.OCRMode, req.OCRProvider)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) parseFileRequest(w http.ResponseWriter, r *http.Request) (domain.IngestFileRequest, error) {
	const maxUploadBytes = 16 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
			return domain.IngestFileRequest{}, err
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			return domain.IngestFileRequest{}, errors.New("missing multipart form field 'file'")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 15<<20+1))
		if err != nil {
			return domain.IngestFileRequest{}, err
		}

		var cross []string
		if rawCross := strings.TrimSpace(r.FormValue("cross_paths")); rawCross != "" {
			for _, p := range strings.Split(rawCross, ",") {
				if tp := strings.TrimSpace(p); tp != "" {
					cross = append(cross, tp)
				}
			}
		}
		chunkSize, _ := strconv.Atoi(r.FormValue("chunk_size"))
		var chunkOverlap *int
		if rawOverlap := strings.TrimSpace(r.FormValue("chunk_overlap")); rawOverlap != "" {
			if v, err := strconv.Atoi(rawOverlap); err == nil {
				chunkOverlap = &v
			}
		}
		autoClassify := strings.EqualFold(strings.TrimSpace(r.FormValue("auto_classify")), "true") ||
			strings.TrimSpace(r.FormValue("auto_classify")) == "1"
		upsertBySource := strings.EqualFold(strings.TrimSpace(r.FormValue("upsert_by_source")), "true") ||
			strings.TrimSpace(r.FormValue("upsert_by_source")) == "1"
		var allowedRoles []string
		if rawRoles := strings.TrimSpace(r.FormValue("allowed_roles")); rawRoles != "" {
			for _, p := range strings.Split(rawRoles, ",") {
				if tp := strings.TrimSpace(p); tp != "" {
					allowedRoles = append(allowedRoles, tp)
				}
			}
		}

		return domain.IngestFileRequest{
			Filename:       hdr.Filename,
			ContentType:    hdr.Header.Get("Content-Type"),
			Data:           data,
			Namespace:      r.FormValue("namespace"),
			Title:          r.FormValue("title"),
			Source:         r.FormValue("source"),
			CategoryPath:   r.FormValue("category_path"),
			CrossPaths:     cross,
			Summary:        r.FormValue("summary"),
			AutoClassify:   autoClassify,
			UpsertBySource: upsertBySource,
			AllowedRoles:   allowedRoles,
			OCRMode:        r.FormValue("ocr_mode"),
			OCRProvider:   r.FormValue("ocr_provider"),
			ChatProvider:  r.FormValue("chat_provider"),
			EmbedProvider: r.FormValue("embed_provider"),
			ChunkSize:     chunkSize,
			ChunkOverlap:  chunkOverlap,
		}, nil
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return domain.IngestFileRequest{}, err
	}
	var req domain.IngestFileRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return domain.IngestFileRequest{}, errors.New("malformed JSON payload")
	}
	return req, nil
}

func (s *Server) handleSyncCodeFiles(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	var req domain.SyncCodeFilesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON payload")
		return
	}
	res, err := s.svc.SyncCodeFiles(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleIssueScopeToken(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.ScopeTokenRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	res, err := service.IssueScopeToken(req, s.scopeSecret)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListRolePolicies(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListRolePolicies(r.Context(), r.URL.Query().Get("namespace"))
	if err != nil {
		s.mapError(w, err)
		return
	}
	if items == nil {
		items = []domain.RolePolicy{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUpsertRolePolicy(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var policy domain.RolePolicy
	if err := json.Unmarshal(body, &policy); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	if err := s.svc.UpsertRolePolicy(r.Context(), policy); err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

func (s *Server) handleDeleteRolePolicy(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("namespace")
	role := r.PathValue("role")
	if err := s.svc.DeleteRolePolicy(r.Context(), ns, role); err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	sc, lockedNS, isToken := scopeFromRequest(r)
	ns := q.Get("namespace")
	if isToken && lockedNS != "" {
		ns = lockedNS
	}
	effScope, err := s.svc.ResolveEffectiveScope(r.Context(), ns, nil, &sc)
	if err != nil {
		s.mapError(w, err)
		return
	}
	items, total, err := s.svc.ListDocumentsScoped(r.Context(), ns, q.Get("search"), limit, offset, effScope)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if items == nil {
		items = []*domain.Document{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Server) handleListChunks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sc, _, isToken := scopeFromRequest(r)
	if !isToken && !sc.BypassRBAC && len(sc.CallerRoles) == 0 {
		sc.CallerRoles = splitCSVParam(r.URL.Query().Get("caller_roles"))
	}
	chunks, err := s.svc.ListDocumentChunksScoped(r.Context(), id, sc)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if chunks == nil {
		chunks = []domain.Chunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": chunks})
}

func (s *Server) handleListSections(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	heading := r.URL.Query().Get("heading")
	sc, _, isToken := scopeFromRequest(r)
	if !isToken && !sc.BypassRBAC && len(sc.CallerRoles) == 0 {
		sc.CallerRoles = splitCSVParam(r.URL.Query().Get("caller_roles"))
	}
	resp, err := s.svc.ReadDocumentSectionsScoped(r.Context(), id, heading, sc)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleKBTOC(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	sc, lockedNS, isToken := scopeFromRequest(r)
	ns := q.Get("namespace")
	if isToken && lockedNS != "" {
		ns = lockedNS
	}
	effScope, err := s.svc.ResolveEffectiveScope(r.Context(), ns, nil, &sc)
	if err != nil {
		s.mapError(w, err)
		return
	}
	node, err := s.svc.GetKnowledgeTOCScoped(r.Context(), ns, q.Get("path"), limit, effScope)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleKBIndexSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	sc, lockedNS, isToken := scopeFromRequest(r)
	ns := q.Get("namespace")
	if isToken && lockedNS != "" {
		ns = lockedNS
	}
	effScope, err := s.svc.ResolveEffectiveScope(r.Context(), ns, nil, &sc)
	if err != nil {
		s.mapError(w, err)
		return
	}
	items, err := s.svc.SearchKnowledgeIndexScoped(r.Context(), ns, q.Get("q"), limit, effScope)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if items == nil {
		items = []domain.DocumentIndexEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUpdateDocumentPermissions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.UpdateDocumentPermissionsRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	doc, err := s.svc.UpdateDocumentPermissions(r.Context(), id, req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.svc.DeleteDocument(r.Context(), id); err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.SearchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	sc, lockedNS, isToken := scopeFromRequest(r)
	if isToken {
		req.Namespace = lockedNS
		req.CallerRoles = nil
		req.Scope = &sc
	} else if sc.BypassRBAC || len(sc.CallerRoles) > 0 {
		req.Scope = &sc
	}
	hits, mode, embedProv, err := s.svc.Search(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if hits == nil {
		hits = []domain.RetrievedChunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"retrieval_mode": mode,
		"embed_provider": embedProv,
		"items":          hits,
	})
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.QueryRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	sc, lockedNS, isToken := scopeFromRequest(r)
	if isToken {
		req.Namespace = lockedNS
		req.CallerRoles = nil
		req.SystemPrompt = "" // Untrusted frontend scope tokens may never override SystemPrompt
		req.Scope = &sc
	} else if sc.BypassRBAC || len(sc.CallerRoles) > 0 {
		req.Scope = &sc
	}
	resp, err := s.svc.Query(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) mapError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, domain.ErrPromptInjection):
		writeError(w, http.StatusBadRequest, "prompt_injection_blocked", err.Error())
	case errors.Is(err, domain.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
	case errors.Is(err, domain.ErrForbiddenScope):
		writeError(w, http.StatusForbidden, "forbidden_scope", err.Error())
	case errors.Is(err, domain.ErrDocumentNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, domain.ErrProviderNotFound), errors.Is(err, domain.ErrEmbeddingNotReady):
		writeError(w, http.StatusBadRequest, "provider_not_configured", err.Error())
	case errors.Is(err, domain.ErrProviderFailure):
		writeError(w, http.StatusBadGateway, "provider_error", err.Error())
	default:
		s.logger.Error("unhandled server error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
